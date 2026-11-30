// 本文件提供已登录用户的附件预签名直传入口：签发私有 OSS 预签名 PUT 地址、为历史消息签发预览或下载链接，并在入库前校验附件真实大小与图片魔数。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/images"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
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
		presigned images.PresignedUpload
		err       error
	)
	switch input.Kind {
	case "image":
		if input.Size <= 0 || input.Size > images.MaxImageBytes {
			http.Error(w, "图片必须非空且不超过 4 MB", http.StatusBadRequest)
			return
		}
		if _, ok := images.ImageExtension(input.MIMEType); !ok {
			http.Error(w, "仅支持 PNG、JPEG、GIF 和 WebP 图片", http.StatusBadRequest)
			return
		}
		presigned, err = s.images.PresignImageUpload(ctx, userID, input.Name, input.MIMEType, input.Size)
	case "file":
		available, checkErr := s.sandbox.Available(ctx, userID)
		if checkErr != nil {
			slog.Error("check workspace before file presign failed", "user_id", userID, "error", checkErr)
			http.Error(w, "服务暂时不可用，请稍后重试", http.StatusInternalServerError)
			return
		}
		if !available {
			http.Error(w, "当前账号尚未配置长期电脑工作区，仅支持发送 4 MB 以内的图片", http.StatusForbidden)
			return
		}
		if input.Size <= 0 {
			http.Error(w, "文件不能为空", http.StatusBadRequest)
			return
		}
		if input.Size > images.MaxFileBytes {
			http.Error(w, "单个文件不能超过 50 MB", http.StatusBadRequest)
			return
		}
		presigned, err = s.images.PresignFileUpload(ctx, userID, input.Name, input.MIMEType, input.Size)
	default:
		http.Error(w, "不支持的上传类型", http.StatusBadRequest)
		return
	}

	if err != nil {
		if errors.Is(err, services.ErrNotConfigured) {
			http.Error(w, "请先在管理看板配置Cloudflare R2", http.StatusServiceUnavailable)
			return
		}
		slog.Error("presign upload failed", "user_id", userID, "kind", input.Kind, "error", err)
		http.Error(w, "上传签名生成失败，请稍后重试", http.StatusBadGateway)
		return
	}
	writeAdminJSON(w, presigned)
}

// chatMessagesWithPreviews 为历史与实时推送本地签发 OSS 图片预览链接与文件下载链接，签名不回写 messages。
func (s *server) chatMessagesWithPreviews(ctx context.Context, rows []database.ListChatRowsAfterRow) []chatMessage {
	messages := chatMessagesFromRows(rows)
	for index := range messages {
		for partIndex, part := range messages[index].Parts {
			if part.Image != nil {
				image := *part.Image
				preview, err := s.images.Preview(ctx, image.StorageURL)
				if err == nil {
					image.URL = preview
				} else {
					image.URL = ""
				}
				messages[index].Parts[partIndex].Image = &image
			}
			if part.File != nil {
				file := *part.File
				download, err := s.images.DownloadURL(ctx, file.StorageURL, file.Name)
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

// checkMessageAttachments 在写入前并行核对图片与工作区文件的真实大小与图片魔数，网络请求发生在数据库事务之外。
func (s *server) checkMessageAttachments(ctx context.Context, userID uuid.UUID, input *sendMessageRequest) bool {
	if len(input.Files) > 0 {
		available, err := s.sandbox.Available(ctx, userID)
		if err != nil || !available {
			return false
		}
	}
	sizes := make([]int64, len(input.Parts))
	imageSizes := make([]int, len(input.Parts))
	group, checkCtx := errgroup.WithContext(ctx)
	for index, part := range input.Parts {
		switch {
		case part.Image != nil:
			image := *part.Image
			group.Go(func() error {
				size, mime, err := s.images.Inspect(checkCtx, image.StorageURL)
				if err != nil || size != image.Size {
					return errors.New("invalid message image")
				}
				// 用服务端魔数检测出的真实类型覆盖客户端声明，防止伪装文件入库并兼容后缀不符的合法图片。
				image.MIMEType = mime
				input.Parts[index].Image = &image
				imageSizes[index] = size
				sizes[index] = int64(size)
				return nil
			})
		case part.File != nil:
			file := *part.File
			group.Go(func() error {
				size, _, err := s.images.InspectFile(checkCtx, file.StorageURL)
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
	imageTotal := 0
	var total int64
	for index, size := range sizes {
		imageTotal += imageSizes[index]
		total += size
	}
	return imageTotal <= images.MaxMessageImageBytes && total <= images.MaxFileBytes
}
