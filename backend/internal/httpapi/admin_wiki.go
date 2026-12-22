// 本文件实现管理看板的只读 Wiki 观测接口：按用户查询 /wiki 页面清单与容量指标，以及读取单个 Wiki 页面完整正文。

package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/wiki"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// adminWikiPageSummary 是管理看板 Wiki 目录树中单个页面的元信息摘要。
type adminWikiPageSummary struct {
	Path      string    `json:"path"`
	Chars     int64     `json:"chars"`
	Bytes     int64     `json:"bytes"`
	UpdatedAt time.Time `json:"updated_at"`
}

// adminWikiListResponse 返回指定用户的 Wiki 页面清单与当前单页字符上限策略。
type adminWikiListResponse struct {
	UserID        uuid.UUID              `json:"user_id"`
	MaxPageChars  int                    `json:"max_page_chars"`
	WarnPageChars int                    `json:"warn_page_chars"`
	Pages         []adminWikiPageSummary `json:"pages"`
}

// adminWikiPageResponse 返回单个 Wiki 页面的完整正文与元信息。
type adminWikiPageResponse struct {
	UserID    uuid.UUID `json:"user_id"`
	Path      string    `json:"path"`
	Content   string    `json:"content"`
	Chars     int64     `json:"chars"`
	Bytes     int64     `json:"bytes"`
	UpdatedAt time.Time `json:"updated_at"`
}

// adminWiki 处理 GET /admin/wiki?user_id=<uuid>，返回该用户全部 Wiki 页面清单与字符/字节统计。
func (s *server) adminWiki(w http.ResponseWriter, r *http.Request) {
	userID, err := uuid.Parse(r.URL.Query().Get("user_id"))
	if err != nil {
		http.Error(w, "user_id must be a valid UUID", http.StatusBadRequest)
		return
	}
	tx, err := s.beginAdminRead(r.Context())
	if err != nil {
		internalError(w, r, "begin admin wiki read", err)
		return
	}
	defer tx.Rollback(r.Context())
	rows, err := database.New(tx).ListAdminWikiPages(r.Context(), userID)
	if err != nil {
		internalError(w, r, "list admin wiki pages", err)
		return
	}
	pages := make([]adminWikiPageSummary, 0, len(rows))
	for _, row := range rows {
		pages = append(pages, adminWikiPageSummary{
			Path:      row.Path,
			Chars:     row.Chars,
			Bytes:     row.Bytes,
			UpdatedAt: row.UpdatedAt,
		})
	}
	writeAdminJSON(w, adminWikiListResponse{
		UserID:        userID,
		MaxPageChars:  wiki.MaxPageCharacters,
		WarnPageChars: wiki.WarnPageCharacters,
		Pages:         pages,
	})
}

// adminWikiPage 处理 GET /admin/wiki/page?user_id=<uuid>&path=/wiki/...，只读返回单个 Wiki 页面正文。
func (s *server) adminWikiPage(w http.ResponseWriter, r *http.Request) {
	userID, err := uuid.Parse(r.URL.Query().Get("user_id"))
	if err != nil {
		http.Error(w, "user_id must be a valid UUID", http.StatusBadRequest)
		return
	}
	pagePath := r.URL.Query().Get("path")
	if !strings.HasPrefix(pagePath, "/wiki/") || pagePath == "/wiki/" {
		http.Error(w, "path must stay under /wiki/", http.StatusBadRequest)
		return
	}
	tx, err := s.beginAdminRead(r.Context())
	if err != nil {
		internalError(w, r, "begin admin wiki page read", err)
		return
	}
	defer tx.Rollback(r.Context())
	row, err := database.New(tx).GetAdminWikiPage(r.Context(), database.GetAdminWikiPageParams{
		UserID: userID,
		Path:   pagePath,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "wiki page not found", http.StatusNotFound)
		return
	}
	if err != nil {
		internalError(w, r, "get admin wiki page", err)
		return
	}
	writeAdminJSON(w, adminWikiPageResponse{
		UserID:    userID,
		Path:      row.Path,
		Content:   row.Content,
		Chars:     row.Chars,
		Bytes:     row.Bytes,
		UpdatedAt: row.UpdatedAt,
	})
}
