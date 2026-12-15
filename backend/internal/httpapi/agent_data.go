// 本文件提供沙箱 aether memory 与 aether history 的只读业务接口：固定按当前令牌归属用户与归档水位线执行参数化 sqlc 查询。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	agentHistoryDefaultLimit    = 20
	agentHistoryMaxLimit        = 50
	agentHistoryMaxContext      = 20
	agentHistoryMaxConcurrent   = 2
	agentHistoryKeywordMaxRunes = 200
	agentReadonlyQueryTimeout   = 6 * time.Second
)

// agentMemoryFileItem 描述记忆清单中的单个虚拟文件路径与字节大小。
type agentMemoryFileItem struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

// agentHistorySearchItem 描述归档历史检索结果中的单条命中摘录。
type agentHistorySearchItem struct {
	ID          uuid.UUID `json:"id"`
	Sequence    int64     `json:"sequence"`
	Speaker     string    `json:"speaker"`
	CreatedAt   time.Time `json:"created_at"`
	Excerpt     string    `json:"excerpt"`
	KeywordHits *int64    `json:"keyword_hits,omitempty"`
}

// agentHistoryAttachment 描述归档消息中可再次下载或展示的 R2 附件元数据。
type agentHistoryAttachment struct {
	Source string `json:"source"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
}

// agentHistoryMessageItem 描述归档历史原文读取中的单条完整可见消息。
type agentHistoryMessageItem struct {
	ID          uuid.UUID                `json:"id"`
	Sequence    int64                    `json:"sequence"`
	Speaker     string                   `json:"speaker"`
	CreatedAt   time.Time                `json:"created_at"`
	Content     string                   `json:"content"`
	Attachments []agentHistoryAttachment `json:"attachments,omitempty"`
}

// handleAgentMemories 处理 aether memory 的 list 与 read 只读请求，严格限定在当前用户的 memory_files 范围内。
func (s *server) handleAgentMemories(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	rawBody, ok := readAgentBody(w, r, agentBodyMaxBytes)
	if !ok {
		return
	}
	var input struct {
		Action string `json:"action"`
		Path   string `json:"path"`
	}
	if err := json.Unmarshal(rawBody, &input); err != nil {
		writeAgentError(w, http.StatusBadRequest, "request body must be valid JSON")
		return
	}

	// 容器级并发上限保护共用 PostgreSQL 连接池，避免慢检索并发打满聊天请求。
	select {
	case s.agentHistorySem <- struct{}{}:
		defer func() { <-s.agentHistorySem }()
	default:
		writeAgentError(w, http.StatusTooManyRequests, "too many concurrent history queries")
		return
	}

	queryCtx, cancel := context.WithTimeout(r.Context(), agentReadonlyQueryTimeout)
	defer cancel()

	switch strings.TrimSpace(input.Action) {
	case "list":
		rows, err := s.queries.ListMemoryFiles(queryCtx, grant.UserID)
		if err != nil {
			s.writeAgentReadonlyError(w, "memories.list", grant.UserID, err)
			return
		}
		files := make([]agentMemoryFileItem, 0, len(rows))
		for _, row := range rows {
			files = append(files, agentMemoryFileItem{Path: row.Path, Bytes: row.Bytes})
		}
		writeAgentJSON(w, http.StatusOK, map[string]any{"files": files})

	case "read":
		path := strings.TrimSpace(input.Path)
		if path == "" {
			writeAgentError(w, http.StatusBadRequest, "path is required")
			return
		}
		content, err := s.queries.GetMemoryFile(queryCtx, database.GetMemoryFileParams{
			UserID: grant.UserID,
			Path:   path,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			writeAgentError(w, http.StatusNotFound, "memory file not found")
			return
		}
		if err != nil {
			s.writeAgentReadonlyError(w, "memories.read", grant.UserID, err)
			return
		}
		writeAgentJSON(w, http.StatusOK, map[string]any{
			"path":    path,
			"content": content,
		})

	default:
		writeAgentError(w, http.StatusBadRequest, "action must be list or read")
	}
}

// handleAgentHistory 处理 aether history 的 search 与 read 只读请求，仅查询当前用户已压缩归档的可见对话。
func (s *server) handleAgentHistory(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	rawBody, ok := readAgentBody(w, r, agentBodyMaxBytes)
	if !ok {
		return
	}
	var input struct {
		Action   string `json:"action"`
		Keyword  string `json:"keyword"`
		Speaker  string `json:"speaker"`
		Since    string `json:"since"`
		Until    string `json:"until"`
		Limit    *int   `json:"limit"`
		ID       string `json:"id"`
		Sequence *int64 `json:"sequence"`
		Before   int    `json:"before"`
		After    int    `json:"after"`
	}
	if err := json.Unmarshal(rawBody, &input); err != nil {
		writeAgentError(w, http.StatusBadRequest, "request body must be valid JSON")
		return
	}

	// 容器级并发上限保护共用 PostgreSQL 连接池，避免慢检索并发打满聊天请求。
	select {
	case s.agentHistorySem <- struct{}{}:
		defer func() { <-s.agentHistorySem }()
	default:
		writeAgentError(w, http.StatusTooManyRequests, "too many concurrent history queries")
		return
	}

	queryCtx, cancel := context.WithTimeout(r.Context(), agentReadonlyQueryTimeout)
	defer cancel()

	switch strings.TrimSpace(input.Action) {
	case "search":
		keyword := strings.TrimSpace(input.Keyword)
		if utf8.RuneCountInString(keyword) > agentHistoryKeywordMaxRunes {
			writeAgentError(w, http.StatusBadRequest, "keyword must be at most 200 characters")
			return
		}
		speaker := strings.ToLower(strings.TrimSpace(input.Speaker))
		if speaker == "" {
			speaker = "any"
		}
		if speaker != "any" && speaker != "user" && speaker != "main" {
			writeAgentError(w, http.StatusBadRequest, "speaker must be any, user, or main")
			return
		}
		since, err := parseAgentTimestamp(input.Since, "since", false)
		if err != nil {
			writeAgentError(w, http.StatusBadRequest, err.Error())
			return
		}
		until, err := parseAgentTimestamp(input.Until, "until", true)
		if err != nil {
			writeAgentError(w, http.StatusBadRequest, err.Error())
			return
		}
		if since != nil && until != nil && since.After(*until) {
			writeAgentError(w, http.StatusBadRequest, "since must not be after until")
			return
		}
		limit := agentHistoryDefaultLimit
		if input.Limit != nil {
			limit = *input.Limit
			if limit < 1 || limit > agentHistoryMaxLimit {
				writeAgentError(w, http.StatusBadRequest, "limit must be between 1 and 50")
				return
			}
		}

		// 有关键词走三元组索引检索并按命中次数排序，无关键词按 sequence 倒序浏览时间窗口。
		if keyword != "" {
			rows, err := s.queries.SearchArchivedMessages(queryCtx, database.SearchArchivedMessagesParams{
				UserID:     grant.UserID,
				Keyword:    keyword,
				Pattern:    escapeLikePattern(keyword),
				Speaker:    speaker,
				Since:      since,
				Until:      until,
				LimitCount: int32(limit),
			})
			if err != nil {
				s.writeAgentReadonlyError(w, "history.search", grant.UserID, err)
				return
			}
			messages := make([]agentHistorySearchItem, 0, len(rows))
			for _, row := range rows {
				hits := row.KeywordHits
				messages = append(messages, agentHistorySearchItem{
					ID:          row.ID,
					Sequence:    row.Sequence,
					Speaker:     historySpeakerLabel(row.Role),
					CreatedAt:   row.CreatedAt,
					Excerpt:     row.Excerpt,
					KeywordHits: &hits,
				})
			}
			writeAgentJSON(w, http.StatusOK, map[string]any{"messages": messages})
			return
		}

		rows, err := s.queries.ListArchivedMessages(queryCtx, database.ListArchivedMessagesParams{
			UserID:     grant.UserID,
			Speaker:    speaker,
			Since:      since,
			Until:      until,
			LimitCount: int32(limit),
		})
		if err != nil {
			s.writeAgentReadonlyError(w, "history.list", grant.UserID, err)
			return
		}
		messages := make([]agentHistorySearchItem, 0, len(rows))
		for _, row := range rows {
			messages = append(messages, agentHistorySearchItem{
				ID:        row.ID,
				Sequence:  row.Sequence,
				Speaker:   historySpeakerLabel(row.Role),
				CreatedAt: row.CreatedAt,
				Excerpt:   row.Excerpt,
			})
		}
		writeAgentJSON(w, http.StatusOK, map[string]any{"messages": messages})

	case "read":
		rawID := strings.TrimSpace(input.ID)
		hasID := rawID != ""
		hasSeq := input.Sequence != nil
		if hasID == hasSeq {
			writeAgentError(w, http.StatusBadRequest, "provide exactly one of id or sequence")
			return
		}
		if input.Before < 0 || input.Before > agentHistoryMaxContext {
			writeAgentError(w, http.StatusBadRequest, "before must be between 0 and 20")
			return
		}
		if input.After < 0 || input.After > agentHistoryMaxContext {
			writeAgentError(w, http.StatusBadRequest, "after must be between 0 and 20")
			return
		}

		var anchor agentHistoryMessageItem
		if hasID {
			messageID, err := uuid.Parse(rawID)
			if err != nil || messageID == uuid.Nil {
				writeAgentError(w, http.StatusBadRequest, "invalid message id")
				return
			}
			row, err := s.queries.GetArchivedMessage(queryCtx, database.GetArchivedMessageParams{
				UserID:    grant.UserID,
				MessageID: messageID,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				writeAgentError(w, http.StatusNotFound, "archived message not found")
				return
			}
			if err != nil {
				s.writeAgentReadonlyError(w, "history.read", grant.UserID, err)
				return
			}
			anchor = agentHistoryMessageItem{
				ID:          row.ID,
				Sequence:    row.Sequence,
				Speaker:     historySpeakerLabel(row.Role),
				CreatedAt:   row.CreatedAt,
				Content:     row.Body,
				Attachments: extractArchivedAttachments(row.Parts),
			}
		} else {
			if *input.Sequence <= 0 {
				writeAgentError(w, http.StatusBadRequest, "sequence must be positive")
				return
			}
			row, err := s.queries.GetArchivedMessageBySequence(queryCtx, database.GetArchivedMessageBySequenceParams{
				UserID:   grant.UserID,
				Sequence: *input.Sequence,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				writeAgentError(w, http.StatusNotFound, "archived message not found")
				return
			}
			if err != nil {
				s.writeAgentReadonlyError(w, "history.read", grant.UserID, err)
				return
			}
			anchor = agentHistoryMessageItem{
				ID:          row.ID,
				Sequence:    row.Sequence,
				Speaker:     historySpeakerLabel(row.Role),
				CreatedAt:   row.CreatedAt,
				Content:     row.Body,
				Attachments: extractArchivedAttachments(row.Parts),
			}
		}

		// 按时间正序拼装锚点前文、锚点本身与锚点后文。
		messages := make([]agentHistoryMessageItem, 0, input.Before+1+input.After)
		if input.Before > 0 {
			beforeRows, err := s.queries.ListArchivedContextBefore(queryCtx, database.ListArchivedContextBeforeParams{
				UserID:         grant.UserID,
				AnchorSequence: anchor.Sequence,
				LimitCount:     int32(input.Before),
			})
			if err != nil {
				s.writeAgentReadonlyError(w, "history.read_before", grant.UserID, err)
				return
			}
			slices.Reverse(beforeRows)
			for _, row := range beforeRows {
				messages = append(messages, agentHistoryMessageItem{
					ID:          row.ID,
					Sequence:    row.Sequence,
					Speaker:     historySpeakerLabel(row.Role),
					CreatedAt:   row.CreatedAt,
					Content:     row.Body,
					Attachments: extractArchivedAttachments(row.Parts),
				})
			}
		}
		messages = append(messages, anchor)
		if input.After > 0 {
			afterRows, err := s.queries.ListArchivedContextAfter(queryCtx, database.ListArchivedContextAfterParams{
				UserID:         grant.UserID,
				AnchorSequence: anchor.Sequence,
				LimitCount:     int32(input.After),
			})
			if err != nil {
				s.writeAgentReadonlyError(w, "history.read_after", grant.UserID, err)
				return
			}
			for _, row := range afterRows {
				messages = append(messages, agentHistoryMessageItem{
					ID:          row.ID,
					Sequence:    row.Sequence,
					Speaker:     historySpeakerLabel(row.Role),
					CreatedAt:   row.CreatedAt,
					Content:     row.Body,
					Attachments: extractArchivedAttachments(row.Parts),
				})
			}
		}

		writeAgentJSON(w, http.StatusOK, map[string]any{
			"anchor_id":       anchor.ID,
			"anchor_sequence": anchor.Sequence,
			"messages":        messages,
		})

	default:
		writeAgentError(w, http.StatusBadRequest, "action must be search or read")
	}
}

// historySpeakerLabel 将数据库消息角色映射为面向模型统一的发言方标识（user 或 main）。
func historySpeakerLabel(role string) string {
	if role == "user" {
		return "user"
	}
	return "main"
}

// extractArchivedAttachments 从消息 parts JSON 数组提取可复用的文件/图片附件元数据。
func extractArchivedAttachments(partsJSON []byte) []agentHistoryAttachment {
	type attachmentPayload struct {
		StorageURL string `json:"storage_url"`
		Name       string `json:"name"`
		Size       int64  `json:"size"`
	}
	var parts []struct {
		Type  string             `json:"type"`
		File  *attachmentPayload `json:"file"`
		Image *attachmentPayload `json:"image"`
	}
	if len(partsJSON) == 0 || json.Unmarshal(partsJSON, &parts) != nil {
		return nil
	}
	var attachments []agentHistoryAttachment
	for _, part := range parts {
		var payload *attachmentPayload
		switch part.Type {
		case "file":
			payload = part.File
		case "image":
			payload = part.Image
		}
		if payload == nil || payload.StorageURL == "" {
			continue
		}
		attachments = append(attachments, agentHistoryAttachment{
			Source: payload.StorageURL,
			Name:   payload.Name,
			Size:   payload.Size,
		})
	}
	return attachments
}

// parseAgentTimestamp 解析 RFC3339 或 YYYY-MM-DD（UTC 整天：since 取 00:00:00Z，until 取 23:59:59.999999Z）时间边界。
func parseAgentTimestamp(raw, field string, endOfDay bool) (*time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return &parsed, nil
	}
	if parsed, err := time.Parse("2006-01-02", trimmed); err == nil {
		utc := parsed.UTC()
		if endOfDay {
			utc = utc.Add(24*time.Hour - time.Microsecond)
		}
		return &utc, nil
	}
	return nil, errors.New(field + " must be RFC3339 or YYYY-MM-DD")
}

// writeAgentReadonlyError 统一记录只读接口故障并返回脱敏状态码，不向沙箱暴露底层数据库细节。
func (s *server) writeAgentReadonlyError(w http.ResponseWriter, action string, userID uuid.UUID, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		slog.Warn("agent readonly api timed out", "action", action, "user_id", userID)
		writeAgentError(w, http.StatusGatewayTimeout, "query timed out")
		return
	}
	slog.Error("agent readonly api failed", "action", action, "user_id", userID, "error", err)
	writeAgentError(w, http.StatusInternalServerError, "internal server error")
}
