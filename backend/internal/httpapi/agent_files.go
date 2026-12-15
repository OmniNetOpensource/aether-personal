// 本文件实现沙箱文件单步下载与上传接口（GET/POST /api/agent/v1/files）：校验用户归属后流式透传 R2，并以临时文件实现 O(1) 内存魔数校验与上传登记。

package httpapi

import (
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
)

const agentFileHeadSniffBytes = 512

// handleAgentFileDownload 处理 GET /api/agent/v1/files?source=<oss://...>：核验对象归属当前用户后直接从 R2 流式写出。
func (s *server) handleAgentFileDownload(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	if !storage.OwnedFileReference(source, grant.UserID) && !storage.OwnedReference(source, grant.UserID) {
		writeAgentError(w, http.StatusForbidden, "source must be an oss:// attachment reference belonging to this user")
		return
	}

	body, size, mimeType, err := s.storage.OpenObject(r.Context(), source)
	if errors.Is(err, storage.ErrInvalidReference) {
		writeAgentError(w, http.StatusForbidden, "invalid attachment bucket or reference")
		return
	}
	if errors.Is(err, storage.ErrObjectNotFound) {
		writeAgentError(w, http.StatusNotFound, "attachment not found")
		return
	}
	if err != nil {
		slog.Error("open agent file download failed", "user_id", grant.UserID, "error", err)
		writeAgentError(w, http.StatusServiceUnavailable, "failed to read attachment from storage")
		return
	}
	defer body.Close()

	w.Header().Set("Content-Type", mimeType)
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, body); err != nil {
		slog.Warn("stream agent file download interrupted", "user_id", grant.UserID, "error", err)
	}
}

// handleAgentFileUpload 处理 POST /api/agent/v1/files（multipart/form-data 的 file 字段）：流式落盘校验魔数与体积后写入 R2 并返回 OpenUI source。
func (s *server) handleAgentFileUpload(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	reader, err := r.MultipartReader()
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, "request must be multipart/form-data with a file field")
		return
	}

	var filePart io.ReadCloser
	var rawName string
	for {
		part, nextErr := reader.NextPart()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			writeAgentError(w, http.StatusBadRequest, "failed to read multipart form")
			return
		}
		if part.FormName() == "file" {
			filePart = part
			rawName = part.FileName()
			break
		}
		_ = part.Close()
	}
	if filePart == nil {
		writeAgentError(w, http.StatusBadRequest, "multipart form field 'file' is required")
		return
	}
	defer filePart.Close()

	// 先流式写入受限临时文件，既保持 O(1) 内存又能精确获知字节数、嗅探头部魔数并提供可定位读取给 R2。
	tmpFile, err := os.CreateTemp("", "aether-agent-upload-*")
	if err != nil {
		slog.Error("create temp upload file failed", "user_id", grant.UserID, "error", err)
		writeAgentError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}()

	written, err := io.Copy(tmpFile, io.LimitReader(filePart, storage.MaxFileBytes+1))
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, "failed to read uploaded file")
		return
	}
	if written <= 0 {
		writeAgentError(w, http.StatusBadRequest, "file is empty")
		return
	}
	if written > storage.MaxFileBytes {
		writeAgentError(w, http.StatusRequestEntityTooLarge, "file exceeds the 50 MiB limit")
		return
	}

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		slog.Error("seek temp upload file failed", "user_id", grant.UserID, "error", err)
		writeAgentError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	headBuf := make([]byte, min(written, agentFileHeadSniffBytes))
	n, err := io.ReadFull(tmpFile, headBuf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		slog.Error("sniff temp upload file failed", "user_id", grant.UserID, "error", err)
		writeAgentError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		slog.Error("rewind temp upload file failed", "user_id", grant.UserID, "error", err)
		writeAgentError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	fileName := storage.CleanFileName(rawName)
	sniffed := http.DetectContentType(headBuf[:n])
	detectedMIME := mime.TypeByExtension(strings.ToLower(filepath.Ext(fileName)))
	isImage := strings.HasPrefix(sniffed, "image/") || strings.HasPrefix(detectedMIME, "image/")

	component := "File"
	targetMIME := detectedMIME
	if isImage {
		if _, ok := storage.ImageExtension(sniffed); !ok || written > storage.MaxImageBytes {
			writeAgentError(w, http.StatusBadRequest, "images must be PNG, JPEG, GIF or WebP up to 20 MiB")
			return
		}
		component = "Image"
		targetMIME = sniffed
	} else if targetMIME == "" {
		targetMIME = sniffed
	}

	stored, err := s.storage.PutObjectStream(r.Context(), grant.UserID, fileName, targetMIME, written, tmpFile, isImage)
	if err != nil {
		slog.Error("upload agent file to storage failed", "user_id", grant.UserID, "error", err)
		writeAgentError(w, http.StatusServiceUnavailable, "failed to upload file to storage")
		return
	}

	if !isImage {
		if err := s.queries.SaveWorkspaceUpload(r.Context(), database.SaveWorkspaceUploadParams{
			UserID:   grant.UserID,
			Source:   stored.StorageURL,
			Name:     stored.Name,
			Size:     stored.Size,
			MimeType: stored.MIMEType,
		}); err != nil && !isUniqueViolation(err) {
			slog.Error("save workspace upload metadata failed", "user_id", grant.UserID, "error", err)
			writeAgentError(w, http.StatusInternalServerError, "internal server error")
			return
		}
	}

	writeAgentJSON(w, http.StatusOK, map[string]any{
		"source":    stored.StorageURL,
		"name":      stored.Name,
		"size":      stored.Size,
		"component": component,
	})
}
