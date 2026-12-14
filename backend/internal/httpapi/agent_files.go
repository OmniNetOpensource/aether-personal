// 本文件实现沙箱 aether file 的 R2 直传与按需下载签名接口：通过 5 分钟预签名链接绕开网关体积限制，并在上传完成时以 HeadObject 核验后登记工作区文件元数据。

package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	agentFilePresignTTL      = 5 * time.Minute
	agentFilePendingTTL      = 6 * time.Minute
	agentFileHeadMaxBytes    = 512
	agentFileUploadKeyPrefix = "file_upload:"
)

// pendingAgentUpload 保存在 Redis 中等待 CLI 直传 R2 后核验入库的文件元数据，防止客户端在完成阶段伪造路径或体积。
type pendingAgentUpload struct {
	UserID    uuid.UUID `json:"user_id"`
	Source    string    `json:"source"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	MIMEType  string    `json:"mime_type"`
	Component string    `json:"component"`
}

// handleAgentFileDownloadURL 核对附件引用属于当前用户后，签发 5 分钟只读 R2 预签名 GET 链接供 CLI 流式下载。
func (s *server) handleAgentFileDownloadURL(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	rawBody, ok := readAgentBody(w, r, agentBodyMaxBytes)
	if !ok {
		return
	}
	var input struct {
		Source string `json:"source"`
	}
	if err := json.Unmarshal(rawBody, &input); err != nil {
		writeAgentError(w, http.StatusBadRequest, "request body must be valid JSON")
		return
	}
	source := strings.TrimSpace(input.Source)
	if !storage.OwnedFileReference(source, grant.UserID) && !storage.OwnedReference(source, grant.UserID) {
		writeAgentError(w, http.StatusForbidden, "source must be an oss:// attachment reference belonging to this user")
		return
	}
	downloadURL, err := s.storage.PresignObjectRead(r.Context(), source, agentFilePresignTTL)
	if err != nil {
		slog.Error("presign agent file download failed", "user_id", grant.UserID, "error", err)
		writeAgentError(w, http.StatusServiceUnavailable, "failed to presign file download")
		return
	}
	writeAgentJSON(w, http.StatusOK, map[string]any{
		"download_url": downloadURL,
		"expires_in":   int(agentFilePresignTTL.Seconds()),
	})
}

// handleAgentFileUploadURL 根据文件体积与头部魔数分流图片或普通文件，签发 R2 预签名 PUT 链接并在 Redis 登记待核验单号。
func (s *server) handleAgentFileUploadURL(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	rawBody, ok := readAgentBody(w, r, agentBodyMaxBytes)
	if !ok {
		return
	}
	var input struct {
		Name    string `json:"name"`
		Size    int64  `json:"size"`
		HeadB64 string `json:"head_b64"`
	}
	if err := json.Unmarshal(rawBody, &input); err != nil {
		writeAgentError(w, http.StatusBadRequest, "request body must be valid JSON")
		return
	}
	if input.Size <= 0 {
		writeAgentError(w, http.StatusBadRequest, "file is empty")
		return
	}
	if input.Size > storage.MaxFileBytes {
		writeAgentError(w, http.StatusBadRequest, "file exceeds the 50 MiB limit")
		return
	}
	head, err := base64.StdEncoding.DecodeString(input.HeadB64)
	if err != nil || len(head) == 0 || len(head) > agentFileHeadMaxBytes {
		writeAgentError(w, http.StatusBadRequest, "head_b64 must encode 1 to 512 header bytes")
		return
	}

	fileName := storage.CleanFileName(input.Name)
	sniffed := http.DetectContentType(head)
	detectedMIME := mime.TypeByExtension(strings.ToLower(filepath.Ext(fileName)))
	isImage := strings.HasPrefix(sniffed, "image/") || strings.HasPrefix(detectedMIME, "image/")

	var presigned storage.PresignedUpload
	component := "File"
	if isImage {
		if _, ok := storage.ImageExtension(sniffed); !ok || input.Size > storage.MaxImageBytes {
			writeAgentError(w, http.StatusBadRequest, "images must be PNG, JPEG, GIF or WebP up to 20 MiB")
			return
		}
		component = "Image"
		presigned, err = s.storage.PresignImageUpload(r.Context(), grant.UserID, fileName, sniffed, input.Size)
	} else {
		if detectedMIME == "" {
			detectedMIME = sniffed
		}
		presigned, err = s.storage.PresignFileUpload(r.Context(), grant.UserID, fileName, detectedMIME, input.Size)
	}
	if err != nil {
		slog.Error("presign agent file upload failed", "user_id", grant.UserID, "error", err)
		writeAgentError(w, http.StatusServiceUnavailable, "failed to presign file upload")
		return
	}

	uploadID := uuid.NewString()
	pending := pendingAgentUpload{
		UserID:    grant.UserID,
		Source:    presigned.Attachment.StorageURL,
		Name:      presigned.Attachment.Name,
		Size:      presigned.Attachment.Size,
		MIMEType:  presigned.Attachment.MIMEType,
		Component: component,
	}
	encoded, _ := json.Marshal(pending)
	if err := s.redisClient.Set(r.Context(), agentFileUploadKeyPrefix+uploadID, encoded, agentFilePendingTTL).Err(); err != nil {
		slog.Error("store pending agent upload failed", "user_id", grant.UserID, "error", err)
		writeAgentError(w, http.StatusServiceUnavailable, "upload state store unavailable")
		return
	}

	writeAgentJSON(w, http.StatusOK, map[string]any{
		"upload_id":      uploadID,
		"upload_url":     presigned.UploadURL,
		"upload_headers": presigned.UploadHeaders,
		"expires_in":     int(agentFilePresignTTL.Seconds()),
	})
}

// handleAgentFileComplete 在 CLI 直传 R2 成功后核验对象真实存在与体积，消费待完成单号并登记非图片元数据。
func (s *server) handleAgentFileComplete(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	rawBody, ok := readAgentBody(w, r, agentBodyMaxBytes)
	if !ok {
		return
	}
	var input struct {
		UploadID string `json:"upload_id"`
	}
	if err := json.Unmarshal(rawBody, &input); err != nil {
		writeAgentError(w, http.StatusBadRequest, "request body must be valid JSON")
		return
	}
	uploadID := strings.TrimSpace(input.UploadID)
	if _, err := uuid.Parse(uploadID); err != nil {
		writeAgentError(w, http.StatusBadRequest, "upload_id must be a valid UUID")
		return
	}

	redisKey := agentFileUploadKeyPrefix + uploadID
	payload, err := s.redisClient.Get(r.Context(), redisKey).Bytes()
	if errors.Is(err, redis.Nil) {
		writeAgentError(w, http.StatusNotFound, "upload_id not found or expired")
		return
	}
	if err != nil {
		slog.Error("load pending agent upload failed", "user_id", grant.UserID, "error", err)
		writeAgentError(w, http.StatusServiceUnavailable, "upload state store unavailable")
		return
	}
	var pending pendingAgentUpload
	if err := json.Unmarshal(payload, &pending); err != nil {
		writeAgentError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if pending.UserID != grant.UserID {
		writeAgentError(w, http.StatusForbidden, "upload_id does not belong to this user")
		return
	}

	actualSize, err := s.storage.HeadObjectSize(r.Context(), pending.Source)
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, "uploaded object not found in storage")
		return
	}
	if actualSize != pending.Size {
		writeAgentError(w, http.StatusBadRequest, "uploaded object size mismatch")
		return
	}

	if pending.Component != "Image" {
		if err := s.queries.SaveWorkspaceUpload(r.Context(), database.SaveWorkspaceUploadParams{
			UserID:   grant.UserID,
			Source:   pending.Source,
			Name:     pending.Name,
			Size:     pending.Size,
			MimeType: pending.MIMEType,
		}); err != nil {
			if isUniqueViolation(err) {
				writeAgentError(w, http.StatusConflict, "upload_id already completed")
				return
			}
			slog.Error("save workspace upload metadata failed", "user_id", grant.UserID, "error", err)
			writeAgentError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		if err := s.redisClient.Del(r.Context(), redisKey).Err(); err != nil {
			slog.Warn("cleanup completed agent upload key failed", "user_id", grant.UserID, "error", err)
		}
	} else {
		// 图片不落 workspace_uploads，通过原子删除待完成单号防止并发重复完成。
		deleted, err := s.redisClient.Del(r.Context(), redisKey).Result()
		if err != nil {
			slog.Error("consume pending agent upload failed", "user_id", grant.UserID, "error", err)
			writeAgentError(w, http.StatusServiceUnavailable, "upload state store unavailable")
			return
		}
		if deleted == 0 {
			writeAgentError(w, http.StatusConflict, "upload_id already completed")
			return
		}
	}

	writeAgentJSON(w, http.StatusOK, map[string]any{
		"source":    pending.Source,
		"name":      pending.Name,
		"size":      pending.Size,
		"component": pending.Component,
	})
}
