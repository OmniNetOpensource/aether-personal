// 本文件负责聊天共享文件与图片列表 HTTP 接口：支持按类型筛选、文件名搜索与复合游标分页，并生成站内预览与下载地址。

package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
)

// chatFilesPageSize 是单页返回的共享附件条数，查询多取一条用于判断是否存在下一页。
const chatFilesPageSize = 30

// chatSharedFile 描述聊天中双向收发的单个文件或图片附件，供共享文件浮层渲染、预览、下载与回溯原消息。
type chatSharedFile struct {
	MessageID   uuid.UUID `json:"message_id"`
	PartIndex   int32     `json:"part_index"`
	Kind        string    `json:"kind"`
	Sender      string    `json:"sender"`
	Name        string    `json:"name"`
	Size        int64     `json:"size"`
	MIMEType    string    `json:"mime_type"`
	StorageURL  string    `json:"storage_url"`
	URL         string    `json:"url"`
	DownloadURL string    `json:"download_url"`
	CreatedAt   time.Time `json:"created_at"`
}

// chatSharedFilesResponse 返回一页共享附件与下一页复合游标，不影响主聊天流的翻页与推送游标。
type chatSharedFilesResponse struct {
	Files      []chatSharedFile `json:"files"`
	NextBefore *string          `json:"next_before,omitempty"`
}

// escapeLikePattern 转义 PostgreSQL LIKE/ILIKE 通配符，使百分号、下划线与反斜线按字面字符匹配。
func escapeLikePattern(keyword string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(keyword) + "%"
}

// parseChatFilesCursor 解析共享文件分页游标（格式 <message_uuid>:<part_index>）；留空时返回首页起始边界。
func parseChatFilesCursor(raw string) (uuid.UUID, int32, bool) {
	if raw == "" {
		return uuid.Max, 0, true
	}
	rawID, rawIndex, ok := strings.Cut(raw, ":")
	if !ok {
		return uuid.Nil, 0, false
	}
	messageID, err := uuid.Parse(rawID)
	if err != nil || messageID == uuid.Nil {
		return uuid.Nil, 0, false
	}
	partIndex, err := strconv.ParseInt(rawIndex, 10, 32)
	if err != nil || partIndex < 1 {
		return uuid.Nil, 0, false
	}
	return messageID, int32(partIndex), true
}

// formatChatFilesCursor 将本页最后一条附件的复合位置编码为下一页游标。
func formatChatFilesCursor(messageID uuid.UUID, partIndex int32) string {
	return fmt.Sprintf("%s:%d", messageID.String(), partIndex)
}

// listChatFilesHandler 处理 GET /api/messages/files：返回当前用户主对话中所有可见文件与图片的倒序分页列表。
func (s *server) listChatFilesHandler(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	if kind == "" {
		kind = "all"
	}
	if kind != "all" && kind != "file" && kind != "image" {
		http.Error(w, "附件类型筛选参数无效", http.StatusBadRequest)
		return
	}

	keyword := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(keyword) > 200 {
		http.Error(w, "搜索词不能超过 200 个字符", http.StatusBadRequest)
		return
	}
	pattern := ""
	if keyword != "" {
		pattern = escapeLikePattern(keyword)
	}

	beforeMessageID, beforePartIndex, ok := parseChatFilesCursor(strings.TrimSpace(r.URL.Query().Get("before")))
	if !ok {
		http.Error(w, "分页游标无效", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	rows, err := s.queries.ListChatFiles(ctx, database.ListChatFilesParams{
		UserID:          userID,
		Kind:            kind,
		BeforeMessageID: beforeMessageID,
		BeforePartIndex: beforePartIndex,
		Pattern:         pattern,
	})
	if err != nil {
		internalError(w, r, "list chat shared files", err)
		return
	}

	response := chatSharedFilesPage(rows, func(itemKind, storageURL, name string) (string, string) {
		preview := ""
		if itemKind == "image" {
			preview = mediaURL(storageURL, "")
		}
		return preview, mediaURL(storageURL, name)
	})
	writeAdminJSON(w, response)
}

// signSharedFileURLs 仅为独立鉴权的管理看板附件签发 R2 预览和下载链接；单条签名失败时置空链接而不阻断整页展示。
func (s *server) signSharedFileURLs(ctx context.Context, kind, storageURL, name string) (previewURL string, downloadURL string) {
	if s.storage == nil || storageURL == "" {
		return "", ""
	}
	switch kind {
	case "image":
		if preview, err := s.storage.Preview(ctx, storageURL); err == nil {
			previewURL = preview
		}
		if download, err := s.storage.DownloadImageURL(ctx, storageURL, name); err == nil {
			downloadURL = download
		}
	case "file":
		if download, err := s.storage.DownloadURL(ctx, storageURL, name); err == nil {
			downloadURL = download
		}
	}
	return previewURL, downloadURL
}

// chatSharedFilesPage 截断多取的探路行、生成下一页复合游标，并把数据库行转换为前端展示结构。
func chatSharedFilesPage(rows []database.ListChatFilesRow, sign func(kind, storageURL, name string) (string, string)) chatSharedFilesResponse {
	response := chatSharedFilesResponse{Files: []chatSharedFile{}}
	if len(rows) > chatFilesPageSize {
		rows = rows[:chatFilesPageSize]
		last := rows[len(rows)-1]
		cursor := formatChatFilesCursor(last.MessageID, last.PartIndex)
		response.NextBefore = &cursor
	}
	for _, row := range rows {
		sender := "main"
		if row.Role == "user" {
			sender = "user"
		}
		previewURL, downloadURL := sign(row.Kind, row.StorageUrl, row.Name)
		response.Files = append(response.Files, chatSharedFile{
			MessageID:   row.MessageID,
			PartIndex:   row.PartIndex,
			Kind:        row.Kind,
			Sender:      sender,
			Name:        row.Name,
			Size:        row.Size,
			MIMEType:    row.MimeType,
			StorageURL:  row.StorageUrl,
			URL:         previewURL,
			DownloadURL: downloadURL,
			CreatedAt:   row.CreatedAt,
		})
	}
	return response
}

// resolveFiles 批量解析当前用户的工作区上传记录，名称、大小和下载地址均由服务端提供。
func (s *server) resolveFiles(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	var input struct {
		Sources []string `json:"sources"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&input); err != nil || len(input.Sources) == 0 {
		http.Error(w, "文件引用无效", http.StatusBadRequest)
		return
	}
	rows, err := s.queries.ResolveWorkspaceFiles(r.Context(), database.ResolveWorkspaceFilesParams{UserID: userID, Sources: input.Sources})
	if err != nil {
		internalError(w, r, "resolve workspace files", err)
		return
	}
	files := make([]storage.File, 0, len(rows))
	for _, row := range rows {
		files = append(files, storage.File{Name: row.Name, StorageURL: row.Source, Size: row.Size, MIMEType: row.MimeType, URL: mediaURL(row.Source, row.Name)})
	}
	writeAdminJSON(w, files)
}
