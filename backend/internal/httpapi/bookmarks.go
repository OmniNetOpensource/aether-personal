// 本文件提供用户收藏架读写接口：支持对可见助手回答幂等收藏/取消收藏，以及按收藏时间倒序的游标分页与关键词筛选。

package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const bookmarkPageSize = 30

// bookmarkItem 表示收藏架列表中的单条收藏摘要，完整原文按需经消息上下文接口读取。
type bookmarkItem struct {
	ID               uuid.UUID `json:"id"`
	MessageID        uuid.UUID `json:"message_id"`
	BookmarkedAt     time.Time `json:"bookmarked_at"`
	MessageCreatedAt time.Time `json:"message_created_at"`
	Excerpt          string    `json:"excerpt"`
}

// bookmarkListResponse 返回一页收藏列表及下一页游标。
type bookmarkListResponse struct {
	Bookmarks  []bookmarkItem `json:"bookmarks"`
	NextBefore *uuid.UUID     `json:"next_before,omitempty"`
}

// bookmarkMutationResponse 返回单条消息收藏或取消收藏后的最新状态。
type bookmarkMutationResponse struct {
	ID           *uuid.UUID `json:"id,omitempty"`
	MessageID    uuid.UUID  `json:"message_id"`
	Bookmarked   bool       `json:"bookmarked"`
	BookmarkedAt *time.Time `json:"bookmarked_at,omitempty"`
}

// bookmarkMessageHandler 处理 PUT /api/messages/{id}/bookmark：幂等收藏属于当前用户的可见助手回答。
func (s *server) bookmarkMessageHandler(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	messageID, err := uuid.Parse(r.PathValue("id"))
	if err != nil || messageID == uuid.Nil {
		http.Error(w, "消息标识无效", http.StatusBadRequest)
		return
	}
	saved, err := s.queries.CreateBookmark(r.Context(), database.CreateBookmarkParams{
		UserID:    userID,
		MessageID: messageID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "找不到可收藏的回答", http.StatusNotFound)
		return
	}
	if err != nil {
		internalError(w, r, "create message bookmark", err)
		return
	}
	writeAdminJSON(w, bookmarkMutationResponse{
		ID:           &saved.ID,
		MessageID:    saved.MessageID,
		Bookmarked:   true,
		BookmarkedAt: &saved.CreatedAt,
	})
}

// unbookmarkMessageHandler 处理 DELETE /api/messages/{id}/bookmark：幂等取消当前用户对指定回答的收藏。
func (s *server) unbookmarkMessageHandler(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	messageID, err := uuid.Parse(r.PathValue("id"))
	if err != nil || messageID == uuid.Nil {
		http.Error(w, "消息标识无效", http.StatusBadRequest)
		return
	}
	if err := s.queries.DeleteBookmark(r.Context(), database.DeleteBookmarkParams{
		UserID:    userID,
		MessageID: messageID,
	}); err != nil {
		internalError(w, r, "delete message bookmark", err)
		return
	}
	writeAdminJSON(w, bookmarkMutationResponse{
		MessageID:  messageID,
		Bookmarked: false,
	})
}

// listBookmarksHandler 处理 GET /api/bookmarks：按收藏时间倒序返回收藏架分页列表，支持可选关键词筛选。
func (s *server) listBookmarksHandler(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(keyword) > 200 {
		http.Error(w, "搜索词不能超过 200 个字符", http.StatusBadRequest)
		return
	}
	before := uuid.Max
	if rawBefore := strings.TrimSpace(r.URL.Query().Get("before")); rawBefore != "" {
		parsed, err := uuid.Parse(rawBefore)
		if err != nil {
			http.Error(w, "收藏分页游标无效", http.StatusBadRequest)
			return
		}
		before = parsed
	}

	result := bookmarkListResponse{Bookmarks: []bookmarkItem{}}
	if keyword != "" {
		rows, err := s.queries.SearchBookmarks(r.Context(), database.SearchBookmarksParams{
			UserID:   userID,
			BeforeID: before,
			Keyword:  keyword,
			Pattern:  escapeLikePattern(keyword),
		})
		if err != nil {
			internalError(w, r, "search bookmarks", err)
			return
		}
		if len(rows) > bookmarkPageSize {
			rows = rows[:bookmarkPageSize]
			result.NextBefore = &rows[len(rows)-1].ID
		}
		for _, row := range rows {
			result.Bookmarks = append(result.Bookmarks, bookmarkItem{
				ID:               row.ID,
				MessageID:        row.MessageID,
				BookmarkedAt:     row.BookmarkedAt,
				MessageCreatedAt: row.MessageCreatedAt,
				Excerpt:          row.Excerpt,
			})
		}
		writeAdminJSON(w, result)
		return
	}

	rows, err := s.queries.ListBookmarks(r.Context(), database.ListBookmarksParams{
		UserID:   userID,
		BeforeID: before,
	})
	if err != nil {
		internalError(w, r, "list bookmarks", err)
		return
	}
	if len(rows) > bookmarkPageSize {
		rows = rows[:bookmarkPageSize]
		result.NextBefore = &rows[len(rows)-1].ID
	}
	for _, row := range rows {
		result.Bookmarks = append(result.Bookmarks, bookmarkItem{
			ID:               row.ID,
			MessageID:        row.MessageID,
			BookmarkedAt:     row.BookmarkedAt,
			MessageCreatedAt: row.MessageCreatedAt,
			Excerpt:          row.Excerpt,
		})
	}
	writeAdminJSON(w, result)
}
