// 本文件实现沙箱 aether file 的 R2 直传与按需下载签名接口：通过预签名链接绕开网关体积限制，上传完成时对图片以 Range GET 验魔数、对普通文件以 HeadObject 验大小，并短期缓存回执支持重试重放。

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
	agentFileDownloadPresignTTL = 5 * time.Minute
	agentFilePendingTTL         = storage.UploadPresignTTL + 2*time.Minute
	agentFileDoneTTL            = 10 * time.Minute
	agentFileHeadMaxBytes       = 512
	agentFileUploadKeyPrefix    = "file_upload:"
)

// pendingAgentUpload 保存在 Redis 中等待 CLI 直传 R2 后核验入库的文件状态；完成后转为 done 短期保留以支持重放。
type pendingAgentUpload struct {
	State     string    `json:"state"`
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
	downloadURL, err := s.storage.PresignObjectRead(r.Context(), source, agentFileDownloadPresignTTL)
	if errors.Is(err, storage.ErrInvalidReference) {
		writeAgentError(w, http.StatusForbidden, "invalid attachment bucket or reference")
		return
	}
	if err != nil {
		slog.Error("presign agent file download failed", "user_id", grant.UserID, "error", err)
		writeAgentError(w, http.StatusServiceUnavailable, "failed to presign file download")
		return
	}
	writeAgentJSON(w, http.StatusOK, map[string]any{
		"download_url": downloadURL,
		"expires_in":   int(agentFileDownloadPresignTTL.Seconds()),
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
	expectedHeadBytes := int(min(input.Size, agentFileHeadMaxBytes))
	head, err := base64.StdEncoding.DecodeString(input.HeadB64)
	if err != nil || len(head) == 0 || len(head) > expectedHeadBytes {
		writeAgentError(w, http.StatusBadRequest, "head_b64 length does not match file size")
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
		State:     "pending",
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
		"expires_in":     int(storage.UploadPresignTTL.Seconds()),
	})
}

// handleAgentFileComplete 在 CLI 直传 R2 后校验对象真实内容与大小，登记非图片元数据并将单号转为 done 短期缓存以支持重放。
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
	if pending.State == "done" {
		writeAgentUploadReceipt(w, pending)
		return
	}

	// 图片用 Range GET 核对真实前 512 字节魔数与体积，普通文件用 HeadObject 核对体积；R2 故障返回 503 并保留待完成状态。
	if pending.Component == "Image" {
		actualSize, actualMIME, inspectErr := s.storage.Inspect(r.Context(), pending.Source)
		if errors.Is(inspectErr, storage.ErrObjectNotFound) {
			writeAgentError(w, http.StatusBadRequest, "uploaded image not found in storage")
			return
		}
		if errors.Is(inspectErr, storage.ErrInvalidImage) {
			writeAgentError(w, http.StatusBadRequest, "uploaded object is not a valid image")
			return
		}
		if inspectErr != nil {
			slog.Error("inspect uploaded agent image failed", "user_id", grant.UserID, "error", inspectErr)
			writeAgentError(w, http.StatusServiceUnavailable, "failed to verify uploaded image")
			return
		}
		if int64(actualSize) != pending.Size || actualMIME != pending.MIMEType {
			writeAgentError(w, http.StatusBadRequest, "uploaded image metadata mismatch")
			return
		}
	} else {
		actualSize, headErr := s.storage.HeadObjectSize(r.Context(), pending.Source)
		if errors.Is(headErr, storage.ErrObjectNotFound) {
			writeAgentError(w, http.StatusBadRequest, "uploaded object not found in storage")
			return
		}
		if headErr != nil {
			slog.Error("verify uploaded agent file failed", "user_id", grant.UserID, "error", headErr)
			writeAgentError(w, http.StatusServiceUnavailable, "failed to verify uploaded file")
			return
		}
		if actualSize != pending.Size {
			writeAgentError(w, http.StatusBadRequest, "uploaded object size mismatch")
			return
		}
	}

	// 非图片登记 workspace_uploads，主键冲突视为并发已完成；随后把 Redis 记录转为 done 短期缓存支持重试重放。
	if pending.Component != "Image" {
		if err := s.queries.SaveWorkspaceUpload(r.Context(), database.SaveWorkspaceUploadParams{
			UserID:   grant.UserID,
			Source:   pending.Source,
			Name:     pending.Name,
			Size:     pending.Size,
			MimeType: pending.MIMEType,
		}); err != nil && !isUniqueViolation(err) {
			slog.Error("save workspace upload metadata failed", "user_id", grant.UserID, "error", err)
			writeAgentError(w, http.StatusInternalServerError, "internal server error")
			return
		}
	}

	done := pending
	done.State = "done"
	donePayload, _ := json.Marshal(done)
	if err := s.redisClient.Eval(r.Context(), agentOpUpdateLua, []string{redisKey}, payload, donePayload, agentFileDoneTTL.Milliseconds()).Err(); err != nil {
		slog.Warn("mark agent upload completed failed", "user_id", grant.UserID, "error", err)
	}
	writeAgentUploadReceipt(w, done)
}

// writeAgentUploadReceipt 输出与 upload_file 工具一致的 OpenUI 引用回执。
func writeAgentUploadReceipt(w http.ResponseWriter, item pendingAgentUpload) {
	writeAgentJSON(w, http.StatusOK, map[string]any{
		"source":    item.Source,
		"name":      item.Name,
		"size":      item.Size,
		"component": item.Component,
	})
}
