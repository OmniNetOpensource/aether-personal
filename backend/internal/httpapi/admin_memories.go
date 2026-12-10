// 本文件实现管理看板的只读记忆观测接口：按用户查询 /memories 文件清单与容量指标，以及读取单个记忆文件完整正文。

package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/memory"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// adminMemoryFileSummary 是管理看板记忆目录树中单个文件的元信息摘要。
type adminMemoryFileSummary struct {
	Path      string    `json:"path"`
	Chars     int64     `json:"chars"`
	Bytes     int64     `json:"bytes"`
	UpdatedAt time.Time `json:"updated_at"`
}

// adminMemoryListResponse 返回指定用户的记忆文件清单与当前单文件字符上限策略。
type adminMemoryListResponse struct {
	UserID         uuid.UUID                `json:"user_id"`
	MaxFileChars   int                      `json:"max_file_chars"`
	WarnFileChars  int                      `json:"warn_file_chars"`
	Files          []adminMemoryFileSummary `json:"files"`
}

// adminMemoryFileResponse 返回单个记忆文件的完整正文与元信息。
type adminMemoryFileResponse struct {
	UserID    uuid.UUID `json:"user_id"`
	Path      string    `json:"path"`
	Content   string    `json:"content"`
	Chars     int64     `json:"chars"`
	Bytes     int64     `json:"bytes"`
	UpdatedAt time.Time `json:"updated_at"`
}

// adminMemories 处理 GET /admin/memories?user_id=<uuid>，返回该用户全部记忆文件清单与字符/字节统计。
func (s *server) adminMemories(w http.ResponseWriter, r *http.Request) {
	userID, err := uuid.Parse(r.URL.Query().Get("user_id"))
	if err != nil {
		http.Error(w, "user_id must be a valid UUID", http.StatusBadRequest)
		return
	}
	tx, err := s.beginAdminRead(r.Context())
	if err != nil {
		internalError(w, r, "begin admin memories read", err)
		return
	}
	defer tx.Rollback(r.Context())
	rows, err := database.New(tx).ListAdminMemoryFiles(r.Context(), userID)
	if err != nil {
		internalError(w, r, "list admin memory files", err)
		return
	}
	files := make([]adminMemoryFileSummary, 0, len(rows))
	for _, row := range rows {
		files = append(files, adminMemoryFileSummary{
			Path:      row.Path,
			Chars:     row.Chars,
			Bytes:     row.Bytes,
			UpdatedAt: row.UpdatedAt,
		})
	}
	writeAdminJSON(w, adminMemoryListResponse{
		UserID:        userID,
		MaxFileChars:  memory.MaxFileCharacters,
		WarnFileChars: memory.WarnFileCharacters,
		Files:         files,
	})
}

// adminMemoryFile 处理 GET /admin/memories/file?user_id=<uuid>&path=/memories/...，只读返回单个记忆文件正文。
func (s *server) adminMemoryFile(w http.ResponseWriter, r *http.Request) {
	userID, err := uuid.Parse(r.URL.Query().Get("user_id"))
	if err != nil {
		http.Error(w, "user_id must be a valid UUID", http.StatusBadRequest)
		return
	}
	filePath := r.URL.Query().Get("path")
	if !strings.HasPrefix(filePath, "/memories/") || filePath == "/memories/" {
		http.Error(w, "path must stay under /memories/", http.StatusBadRequest)
		return
	}
	tx, err := s.beginAdminRead(r.Context())
	if err != nil {
		internalError(w, r, "begin admin memory file read", err)
		return
	}
	defer tx.Rollback(r.Context())
	row, err := database.New(tx).GetAdminMemoryFile(r.Context(), database.GetAdminMemoryFileParams{
		UserID: userID,
		Path:   filePath,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "memory file not found", http.StatusNotFound)
		return
	}
	if err != nil {
		internalError(w, r, "get admin memory file", err)
		return
	}
	writeAdminJSON(w, adminMemoryFileResponse{
		UserID:    userID,
		Path:      row.Path,
		Content:   row.Content,
		Chars:     row.Chars,
		Bytes:     row.Bytes,
		UpdatedAt: row.UpdatedAt,
	})
}
