// 本文件核验同源附件请求及登录会话，生产环境只向边缘返回授权后的对象键，开发环境直接转发内容。

package httpapi

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// mediaCookie 限制附件凭证的发送范围，登录令牌本身不进入 Cookie。
func (s *server) mediaCookie(w http.ResponseWriter, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: "aether_media", Value: value, Path: "/api/media/", HttpOnly: true, Secure: s.appConfig.AppEnv == "prod", SameSite: http.SameSiteStrictMode, MaxAge: age})
}

// bindMediaSession 对同一登录派生稳定的只读凭证，多标签页刷新不会相互撤销。
func (s *server) bindMediaSession(w http.ResponseWriter, r *http.Request, sessionID uuid.UUID) error {
	digest := sha256.Sum256([]byte("aether-media-v1:" + r.Header.Get("Authorization")))
	token := base64.RawURLEncoding.EncodeToString(digest[:])
	hash := sha256.Sum256([]byte(token))
	if err := s.queries.BindMediaSession(r.Context(), database.BindMediaSessionParams{ID: sessionID, Hash: hash[:]}); err != nil {
		return err
	}
	s.mediaCookie(w, token, 30*24*60*60)
	return nil
}

// mediaURL 生成无凭证的站内地址。仅预览使用 image，下载始终强制保存。
func mediaURL(source, name string) string {
	if name == "" {
		return "/api/media/image?source=" + url.QueryEscape(source)
	}
	return "/api/media/download?source=" + url.QueryEscape(source) + "&name=" + url.QueryEscape(name)
}

// readMedia 在每次读取时重新校验会话、桶、对象前缀与资源用途，禁止把普通文件作为网页或图片加载。
func (s *server) readMedia(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	preview := r.PathValue("action") == "image"
	dest := r.Header.Get("Sec-Fetch-Dest")
	if r.Header.Get("Sec-Fetch-Site") != "same-origin" || (preview && dest != "image") || (!preview && (r.PathValue("action") != "download" || (dest != "empty" && dest != "document"))) {
		http.Error(w, "禁止直接访问", http.StatusForbidden)
		return
	}
	cookie, err := r.Cookie("aether_media")
	if err != nil {
		http.Error(w, "请登录", http.StatusUnauthorized)
		return
	}
	hash := sha256.Sum256([]byte(cookie.Value))
	userID, err := s.queries.MediaSessionUser(r.Context(), hash[:])
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "请重新登录", http.StatusUnauthorized)
		return
	}
	if err != nil {
		internalError(w, r, "read media session", err)
		return
	}

	// 解析后只将当前用户的对象键交给存储，拒绝跨桶、跨用户和目录穿越。
	source := r.URL.Query().Get("source")
	parsed, err := url.Parse(source)
	if err != nil || parsed.Host != s.appConfig.R2.Bucket || !(storage.OwnedReference(source, userID) || (!preview && storage.OwnedFileReference(source, userID))) {
		http.NotFound(w, r)
		return
	}
	key := strings.TrimPrefix(parsed.Path, "/")
	contentType := "application/octet-stream"
	disposition := ""
	if preview {
		contentType = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif"}[path.Ext(key)]
		if contentType == "" {
			http.NotFound(w, r)
			return
		}
	} else {
		disposition = mime.FormatMediaType("attachment", map[string]string{"filename": storage.CleanFileName(r.URL.Query().Get("name"))})
	}
	// 生产由 Worker 直读 R2，开发时 Vite 直连 Go，没有 Worker 绑定。
	if s.appConfig.AppEnv == "prod" {
		writeAdminJSON(w, map[string]string{"key": key, "contentType": contentType, "disposition": disposition})
		return
	}
	body, err := s.storage.OpenMedia(r.Context(), key)
	if err != nil {
		internalError(w, r, "open media", err)
		return
	}
	defer body.Close()
	w.Header().Set("Content-Type", contentType)
	if disposition != "" {
		w.Header().Set("Content-Disposition", disposition)
	}
	if _, err := io.Copy(w, body); err != nil {
		panic(http.ErrAbortHandler)
	}
}
