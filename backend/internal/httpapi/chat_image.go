// 本文件负责图片专用会话 Cookie、消息附件授权与本地开发环境的图片转发。

package httpapi

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const imageCookie = "aether_image_session"

// setImageSession 让 img 请求沿用当前登录会话，其他接口仍只接受 Bearer。
func (s *server) setImageSession(w http.ResponseWriter, token string) {
	maxAge := 30 * 24 * 60 * 60
	if token == "" {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{
		Name: imageCookie, Value: token, Path: "/api/images/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.appConfig.AppEnv == "prod", SameSite: http.SameSiteStrictMode,
	})
}

// chatImageURL 与共享文件列表使用相同的消息 ID 和从 1 开始的附件序号。
func chatImageURL(id uuid.UUID, part int32) string {
	return fmt.Sprintf("/api/images/%s/%d", id, part)
}

// chatImage 只读取当前会话可见的图片，不因加载缩略图续期会话。
func (s *server) chatImage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	// 生产由 Worker 在回源前检查请求来源，本地开发直接检查浏览器请求。
	if s.appConfig.AppEnv == "dev" && (r.Header.Get("Sec-Fetch-Site") != "same-origin" || r.Header.Get("Sec-Fetch-Dest") != "image") {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	cookie, err := r.Cookie(imageCookie)
	if err != nil || cookie.Value == "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	part, partErr := strconv.ParseInt(r.PathValue("part"), 10, 32)
	if err != nil || partErr != nil || part < 1 {
		http.NotFound(w, r)
		return
	}

	// 会话失效返回 401，其余不可见或无效附件统一返回 404。
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	hash := sha256.Sum256([]byte(cookie.Value))
	image, err := s.queries.GetSessionImage(ctx, database.GetSessionImageParams{
		TokenHash: hash[:], MessageID: id, PartOffset: int32(part - 1),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if err != nil {
		internalError(w, r, "authorize chat image", err)
		return
	}
	key, err := s.storage.ImageKey(image.StorageUrl, image.UserID)
	if _, ok := storage.ImageExtension(image.MimeType); err != nil || !ok {
		http.NotFound(w, r)
		return
	}
	if s.appConfig.AppEnv == "prod" {
		writeAdminJSON(w, map[string]string{"key": key, "mime_type": image.MimeType})
		return
	}

	// 本地没有 R2 Binding，直接使用现有 S3 客户端并把取消信号传给读取请求。
	body, err := s.storage.OpenImage(r.Context(), key)
	if _, missing := errors.AsType[*types.NoSuchKey](err); missing {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer body.Close()
	w.Header().Set("Content-Type", image.MimeType)
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err := io.Copy(w, body); err != nil {
		panic(http.ErrAbortHandler)
	}
}
