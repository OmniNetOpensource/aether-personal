// 本文件提供已登录用户的附件预签名直传入口：签发私有 R2 预签名 PUT 地址、为 OpenUI 和历史消息签发预览或下载链接，并在入库前校验附件真实大小与图片魔数。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
)

// presignUploadRequest 描述浏览器请求直传 OSS 预签名链接时提交的附件元数据。
type presignUploadRequest struct {
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	MIMEType string `json:"mime_type"`
}

// presignUpload 为已登录用户签发私有 OSS 的预签名 PUT 直传地址，上传字节由浏览器直接送往 OSS，不经由网关和后端容器。
func (s *server) presignUpload(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	var input presignUploadRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&input); err != nil {
		http.Error(w, "上传请求格式无效", http.StatusBadRequest)
		return
	}
	if len(input.Name) > 1024 {
		http.Error(w, "文件名过长", http.StatusBadRequest)
		return
	}

	var (
		presigned storage.PresignedUpload
		err       error
	)
	switch input.Kind {
	case "image":
		if input.Size <= 0 || input.Size > storage.MaxImageBytes {
			http.Error(w, "图片必须非空且不超过 20 MB", http.StatusBadRequest)
			return
		}
		if _, ok := storage.ImageExtension(input.MIMEType); !ok {
			http.Error(w, "仅支持 PNG、JPEG、GIF 和 WebP 图片", http.StatusBadRequest)
			return
		}
		presigned, err = s.storage.PresignImageUpload(ctx, userID, input.Name, input.MIMEType, input.Size)
	case "file":
		available, checkErr := s.sandbox.Available(ctx, userID)
		if checkErr != nil {
			slog.Error("check workspace before file presign failed", "user_id", userID, "error", checkErr)
			http.Error(w, "服务暂时不可用，请稍后重试", http.StatusInternalServerError)
			return
		}
		if !available {
			http.Error(w, "当前账号尚未配置长期电脑工作区，仅支持发送 20 MB 以内的图片", http.StatusForbidden)
			return
		}
		if input.Size <= 0 {
			http.Error(w, "文件不能为空", http.StatusBadRequest)
			return
		}
		if input.Size > storage.MaxFileBytes {
			http.Error(w, "单个文件不能超过 50 MB", http.StatusBadRequest)
			return
		}
		presigned, err = s.storage.PresignFileUpload(ctx, userID, input.Name, input.MIMEType, input.Size)
	default:
		http.Error(w, "不支持的上传类型", http.StatusBadRequest)
		return
	}

	if err != nil {
		if errors.Is(err, storage.ErrNotConfigured) {
			http.Error(w, "服务端尚未配置 Cloudflare R2", http.StatusServiceUnavailable)
			return
		}
		slog.Error("presign upload failed", "user_id", userID, "kind", input.Kind, "error", err)
		http.Error(w, "上传签名生成失败，请稍后重试", http.StatusBadGateway)
		return
	}
	writeAdminJSON(w, presigned)
}

// previewImage 为 OpenUI 中的持久引用签发短期预览链接。模型输出不可信，先核对用户前缀，再由存储层核对桶名。
func (s *server) previewImage(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	var input struct {
		Source string `json:"source"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&input); err != nil || !storage.OwnedReference(input.Source, userID) {
		http.Error(w, "无效的图片引用", http.StatusBadRequest)
		return
	}
	preview, err := s.storage.Preview(r.Context(), input.Source)
	if err != nil {
		slog.Error("sign image preview failed", "user_id", userID, "error", err)
		http.Error(w, "图片预览不可用", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeAdminJSON(w, map[string]string{"url": preview})
}

// chatMessagesWithPreviews 为历史与实时推送本地签发 OSS 图片预览链接与文件下载链接，签名不回写 messages。
func (s *server) chatMessagesWithPreviews(ctx context.Context, rows []database.ListChatRowsAfterRow) []chatMessage {
	messages := chatMessagesFromRows(rows)
	for index := range messages {
		for partIndex, part := range messages[index].Parts {
			if part.Image != nil {
				image := *part.Image
				preview, err := s.storage.Preview(ctx, image.StorageURL)
				if err == nil {
					image.URL = preview
				} else {
					image.URL = ""
				}
				messages[index].Parts[partIndex].Image = &image
			}
			if part.File != nil {
				file := *part.File
				download, err := s.storage.DownloadURL(ctx, file.StorageURL, file.Name)
				if err == nil {
					file.URL = download
				} else {
					file.URL = ""
				}
				messages[index].Parts[partIndex].File = &file
			}
		}
	}
	return messages
}

const (
	// maxInlineTextFileBytes 是单个 UTF-8 纯文本附件直接内联到用户消息中的体积上限（32 KiB）。
	maxInlineTextFileBytes = 32 << 10
	// maxInlineTextTotalBytes 是单条用户消息内联纯文本附件的合计体积上限（48 KiB），防止多文件撑爆首轮上下文。
	maxInlineTextTotalBytes = 48 << 10
)

// checkMessageAttachments 在写入前并行核对图片与工作区文件的真实大小与图片魔数，并顺手内联小体积 UTF-8 纯文本附件；网络请求发生在数据库事务之外。
func (s *server) checkMessageAttachments(ctx context.Context, userID uuid.UUID, input *sendMessageRequest) bool {
	if len(input.Files) > 0 {
		available, err := s.sandbox.Available(ctx, userID)
		if err != nil || !available {
			return false
		}
	}
	sizes := make([]int64, len(input.Parts))
	inlineCandidates := make([]string, len(input.Parts))
	hasInlineCandidate := make([]bool, len(input.Parts))
	group, checkCtx := errgroup.WithContext(ctx)
	for index, part := range input.Parts {
		switch {
		case part.Image != nil:
			image := *part.Image
			group.Go(func() error {
				size, mime, err := s.storage.Inspect(checkCtx, image.StorageURL)
				if err != nil || size != image.Size {
					return errors.New("invalid message image")
				}
				// 用服务端魔数检测出的真实类型覆盖客户端声明，防止伪装文件入库并兼容后缀不符的合法图片。
				image.MIMEType = mime
				input.Parts[index].Image = &image
				sizes[index] = int64(size)
				return nil
			})
		case part.File != nil:
			file := *part.File
			group.Go(func() error {
				if file.Size <= maxInlineTextFileBytes {
					size, text, isText, err := s.storage.ReadTextFile(checkCtx, file.StorageURL, maxInlineTextFileBytes)
					if err != nil || size != file.Size {
						return errors.New("invalid message file")
					}
					sizes[index] = size
					if isText {
						inlineCandidates[index] = text
						hasInlineCandidate[index] = true
					}
					return nil
				}
				size, _, err := s.storage.InspectFile(checkCtx, file.StorageURL)
				if err != nil || size != file.Size {
					return errors.New("invalid message file")
				}
				sizes[index] = size
				return nil
			})
		}
	}
	if group.Wait() != nil {
		return false
	}
	var total int64
	for _, size := range sizes {
		total += size
	}
	if total > storage.MaxFileBytes {
		return false
	}
	var inlineTotal int64
	for index, ok := range hasInlineCandidate {
		if !ok {
			continue
		}
		textSize := int64(len(inlineCandidates[index]))
		if inlineTotal+textSize > maxInlineTextTotalBytes {
			continue
		}
		if input.InlineTexts == nil {
			input.InlineTexts = make(map[int]string)
		}
		input.InlineTexts[index] = inlineCandidates[index]
		inlineTotal += textSize
	}
	return true
}
