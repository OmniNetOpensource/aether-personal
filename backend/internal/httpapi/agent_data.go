// 本文件提供沙箱直接调用的个人记忆（Personal Wiki）读写接口，以及归档历史、收藏架与外部采集事件的只读 HTTP 接口：固定按当前令牌归属用户执行参数化 sqlc 查询。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/memory"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	agentHistoryDefaultLimit         = 20
	agentHistoryMaxLimit             = 50
	agentHistoryMaxContext           = 20
	agentHistoryMaxConcurrent        = 2
	agentHistoryKeywordMaxRunes      = 200
	agentHistoryToolInlineMaxRunes   = 1200
	agentHistoryToolPreviewHeadRunes = 600
	agentHistoryToolPreviewTailRunes = 400
	agentHistoryToolCommandMaxRunes  = 1000
	agentHistoryToolReadDefaultLimit = 8000
	agentHistoryToolReadMaxLimit     = 24000
	agentHistoryProcessMaxRunes      = 24000
	agentCollectorDefaultLimit       = 20
	agentCollectorMaxLimit           = 50
	agentCollectorFilterMaxRunes     = 200
	agentCollectorOutputMaxRunes     = 24000
	agentCollectorBodyMaxRunes       = 4000
	agentBookmarkDefaultLimit        = 20
	agentBookmarkMaxLimit            = 50
	agentBookmarkOutputMaxRunes      = 24000
	agentBookmarkReadMaxRunes        = 24000
	agentMemoryWriteBodyMaxBytes     = 128 << 10
	agentReadonlyQueryTimeout        = 6 * time.Second
)

// agentMemoryFileItem 描述记忆清单中的单个虚拟文件路径、字符数、字节大小与更新时间。
type agentMemoryFileItem struct {
	Path      string    `json:"path"`
	Chars     int64     `json:"chars"`
	Bytes     int64     `json:"bytes"`
	UpdatedAt time.Time `json:"updated_at"`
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

// agentHistoryToolCall 描述归档中间步骤中的单次工具调用摘要。
type agentHistoryToolCall struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Command string `json:"command,omitempty"`
}

// agentHistoryMessageItem 描述归档历史原文读取中的单条对话或中间过程记录。
type agentHistoryMessageItem struct {
	ID          uuid.UUID                `json:"id"`
	Sequence    int64                    `json:"sequence"`
	Speaker     string                   `json:"speaker"`
	CreatedAt   time.Time                `json:"created_at"`
	Content     string                   `json:"content,omitempty"`
	ToolCalls   []agentHistoryToolCall   `json:"tool_calls,omitempty"`
	ToolCallID  string                   `json:"tool_call_id,omitempty"`
	TotalChars  *int                     `json:"total_chars,omitempty"`
	Truncated   bool                     `json:"truncated,omitempty"`
	Attachments []agentHistoryAttachment `json:"attachments,omitempty"`
}

// agentHistoryToolDetail 描述按 sequence 精准分页精读的单条归档工具回执。
type agentHistoryToolDetail struct {
	ID          uuid.UUID                `json:"id"`
	Sequence    int64                    `json:"sequence"`
	CreatedAt   time.Time                `json:"created_at"`
	ToolCallID  string                   `json:"tool_call_id,omitempty"`
	Content     string                   `json:"content"`
	Offset      int                      `json:"offset"`
	TotalChars  int                      `json:"total_chars"`
	HasMore     bool                     `json:"has_more"`
	NextOffset  *int                     `json:"next_offset,omitempty"`
	Attachments []agentHistoryAttachment `json:"attachments,omitempty"`
}

// agentCollectorEventItem 描述外部采集事件检索结果中的单条消息记录。
type agentCollectorEventItem struct {
	ID         uuid.UUID `json:"id"`
	Source     string    `json:"source"`
	App        string    `json:"app,omitempty"`
	Channel    string    `json:"channel,omitempty"`
	Sender     string    `json:"sender,omitempty"`
	Body       string    `json:"body,omitempty"`
	OccurredAt time.Time `json:"occurred_at"`
	Status     string    `json:"status"`
}

// agentBookmarkItem 描述 Agent 收藏架检索结果中的单条收藏摘录。
type agentBookmarkItem struct {
	ID           uuid.UUID `json:"id"`
	MessageID    uuid.UUID `json:"message_id"`
	Sequence     int64     `json:"sequence"`
	BookmarkedAt time.Time `json:"bookmarked_at"`
	CreatedAt    time.Time `json:"created_at"`
	Excerpt      string    `json:"excerpt"`
	KeywordHits  *int64    `json:"keyword_hits,omitempty"`
}

// handleAgentMemories 处理 GET /api/agent/v1/memories：不传 path（或传 /memories）时列出全部记忆路径与字符占用，传文件路径时读取全文。
func (s *server) handleAgentMemories(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	queryCtx, cancel := context.WithTimeout(r.Context(), agentReadonlyQueryTimeout)
	defer cancel()

	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	targetPath := ""
	if rawPath != "" {
		cleaned, err := memory.NormalizePath(rawPath)
		if err != nil {
			writeAgentError(w, http.StatusBadRequest, err.Error())
			return
		}
		if cleaned != memory.Directory {
			targetPath = cleaned
		}
	}
	if targetPath == "" {
		rows, err := s.queries.ListMemoryFiles(queryCtx, grant.UserID)
		if err != nil {
			s.writeAgentReadonlyError(w, "memories.list", grant.UserID, err)
			return
		}
		files := make([]agentMemoryFileItem, 0, len(rows))
		for _, row := range rows {
			files = append(files, agentMemoryFileItem{
				Path:      row.Path,
				Chars:     row.Chars,
				Bytes:     row.Bytes,
				UpdatedAt: row.UpdatedAt,
			})
		}
		writeAgentJSON(w, http.StatusOK, map[string]any{
			"max_file_chars":  memory.MaxFileCharacters,
			"warn_file_chars": memory.WarnFileCharacters,
			"files":           files,
		})
		return
	}

	content, err := s.queries.GetMemoryFile(queryCtx, database.GetMemoryFileParams{
		UserID: grant.UserID,
		Path:   targetPath,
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
		"path":    targetPath,
		"chars":   utf8.RuneCountInString(content),
		"content": content,
	})
}

// handleAgentMemoriesWrite 处理 POST /api/agent/v1/memories 的 write/edit/rename/delete 写操作，支持可选 Idempotency-Key 并在用户记忆事务锁内串行落库。
func (s *server) handleAgentMemoriesWrite(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	rawBody, ok := readAgentBody(w, r, agentMemoryWriteBodyMaxBytes)
	if !ok {
		return
	}
	s.runAgentIdempotent(w, r, grant, "memories", rawBody, func() (int, []byte, agentOpOutcome) {
		var result string
		err := pgx.BeginFunc(r.Context(), s.databasePool, func(tx pgx.Tx) error {
			var txErr error
			result, txErr = memory.ExecuteWriteInTx(r.Context(), database.New(tx), grant.UserID, rawBody)
			return txErr
		})
		if err != nil {
			slog.Error("agent memories write failed", "user_id", grant.UserID, "error", err)
			return marshalAgentError(http.StatusInternalServerError, "internal server error", agentOpUnknown)
		}
		return formatAgentToolResult(result)
	})
}

// handleAgentHistorySearch 处理 GET /api/agent/v1/history：按关键词、发言方或时间窗口检索/浏览已归档可见对话。
func (s *server) handleAgentHistorySearch(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	// 容器级并发上限保护共用 PostgreSQL 连接池，避免慢检索并发打满聊天请求。
	select {
	case s.agentHistorySem <- struct{}{}:
		defer func() { <-s.agentHistorySem }()
	default:
		writeAgentError(w, http.StatusTooManyRequests, "too many concurrent history queries")
		return
	}

	q := r.URL.Query()
	keyword := strings.TrimSpace(q.Get("keyword"))
	if utf8.RuneCountInString(keyword) > agentHistoryKeywordMaxRunes {
		writeAgentError(w, http.StatusBadRequest, "keyword must be at most 200 characters")
		return
	}
	speaker := strings.ToLower(strings.TrimSpace(q.Get("speaker")))
	if speaker == "" {
		speaker = "any"
	}
	if speaker != "any" && speaker != "user" && speaker != "main" {
		writeAgentError(w, http.StatusBadRequest, "speaker must be any, user, or main")
		return
	}
	since, err := parseAgentTimestamp(q.Get("since"), "since", false)
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}
	until, err := parseAgentTimestamp(q.Get("until"), "until", true)
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}
	if since != nil && until != nil && since.After(*until) {
		writeAgentError(w, http.StatusBadRequest, "since must not be after until")
		return
	}
	limit, err := parseAgentQueryInt(q.Get("limit"), agentHistoryDefaultLimit, 1, agentHistoryMaxLimit, "limit")
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}

	queryCtx, cancel := context.WithTimeout(r.Context(), agentReadonlyQueryTimeout)
	defer cancel()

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
}

// handleAgentHistoryRead 处理 GET /api/agent/v1/history/read：按 id 或 sequence 读回归档原文、附件与邻近上下文；
// 可选 include_process=true 展开对应轮次的工具调用与输出预览；当 sequence 指向单条工具回执时支持按 offset/limit 分页精读全文。
func (s *server) handleAgentHistoryRead(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	select {
	case s.agentHistorySem <- struct{}{}:
		defer func() { <-s.agentHistorySem }()
	default:
		writeAgentError(w, http.StatusTooManyRequests, "too many concurrent history queries")
		return
	}

	q := r.URL.Query()
	rawID := strings.TrimSpace(q.Get("id"))
	rawSeq := strings.TrimSpace(q.Get("sequence"))
	hasID := rawID != ""
	hasSeq := rawSeq != ""
	if hasID == hasSeq {
		writeAgentError(w, http.StatusBadRequest, "provide exactly one of id or sequence")
		return
	}
	before, err := parseAgentQueryInt(q.Get("before"), 0, 0, agentHistoryMaxContext, "before")
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}
	after, err := parseAgentQueryInt(q.Get("after"), 0, 0, agentHistoryMaxContext, "after")
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}
	includeProcess, err := parseAgentQueryBool(q.Get("include_process"), "include_process")
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}
	toolOffset, err := parseAgentQueryInt(q.Get("offset"), 0, 0, 1<<30, "offset")
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}
	toolLimit, err := parseAgentQueryInt(q.Get("limit"), agentHistoryToolReadDefaultLimit, 1, agentHistoryToolReadMaxLimit, "limit")
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}

	queryCtx, cancel := context.WithTimeout(r.Context(), agentReadonlyQueryTimeout)
	defer cancel()

	var anchor agentHistoryMessageItem
	if hasID {
		messageID, parseErr := uuid.Parse(rawID)
		if parseErr != nil || messageID == uuid.Nil {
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
		seq, parseErr := strconv.ParseInt(rawSeq, 10, 64)
		if parseErr != nil || seq <= 0 {
			writeAgentError(w, http.StatusBadRequest, "sequence must be a positive integer")
			return
		}
		row, err := s.queries.GetArchivedMessageBySequence(queryCtx, database.GetArchivedMessageBySequenceParams{
			UserID:   grant.UserID,
			Sequence: seq,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			toolRow, toolErr := s.queries.GetArchivedToolMessageBySequence(queryCtx, database.GetArchivedToolMessageBySequenceParams{
				UserID:   grant.UserID,
				Sequence: seq,
			})
			if errors.Is(toolErr, pgx.ErrNoRows) {
				writeAgentError(w, http.StatusNotFound, "archived message not found")
				return
			}
			if toolErr != nil {
				s.writeAgentReadonlyError(w, "history.read_tool", grant.UserID, toolErr)
				return
			}
			toolDetail := buildArchivedToolDetail(toolRow, toolOffset, toolLimit)
			writeAgentJSON(w, http.StatusOK, map[string]any{
				"anchor_id":       toolRow.ID,
				"anchor_sequence": toolRow.Sequence,
				"tool_result":     toolDetail,
			})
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
	messages := make([]agentHistoryMessageItem, 0, before+1+after)
	if before > 0 {
		beforeRows, err := s.queries.ListArchivedContextBefore(queryCtx, database.ListArchivedContextBeforeParams{
			UserID:         grant.UserID,
			AnchorSequence: anchor.Sequence,
			LimitCount:     int32(before),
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
	if after > 0 {
		afterRows, err := s.queries.ListArchivedContextAfter(queryCtx, database.ListArchivedContextAfterParams{
			UserID:         grant.UserID,
			AnchorSequence: anchor.Sequence,
			LimitCount:     int32(after),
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

	var note string
	if includeProcess {
		var afterSeq int64
		prevSeq, prevErr := s.queries.GetArchivedPrevVisibleSequence(queryCtx, database.GetArchivedPrevVisibleSequenceParams{
			UserID:         grant.UserID,
			BeforeSequence: messages[0].Sequence,
		})
		if prevErr == nil {
			afterSeq = prevSeq
		} else if !errors.Is(prevErr, pgx.ErrNoRows) {
			s.writeAgentReadonlyError(w, "history.read_prev_visible", grant.UserID, prevErr)
			return
		}
		processRows, procErr := s.queries.ListArchivedProcessInRange(queryCtx, database.ListArchivedProcessInRangeParams{
			UserID:          grant.UserID,
			AfterSequence:   afterSeq,
			ThroughSequence: messages[len(messages)-1].Sequence,
		})
		if procErr != nil {
			s.writeAgentReadonlyError(w, "history.read_process", grant.UserID, procErr)
			return
		}
		var hasTruncated bool
		messages, hasTruncated = mergeArchivedProcess(messages, processRows)
		if hasTruncated {
			note = "truncated tool outputs can be read in full via GET /api/agent/v1/history/read?sequence=<seq>&offset=0&limit=8000"
		}
	}

	payload := map[string]any{
		"anchor_id":       anchor.ID,
		"anchor_sequence": anchor.Sequence,
		"messages":        messages,
	}
	if note != "" {
		payload["note"] = note
	}
	writeAgentJSON(w, http.StatusOK, payload)
}

// handleAgentCollectorEvents 处理 GET /api/agent/v1/collector/events：按来源、应用、群名、关键词或时间窗口检索当前用户已采集的外部事件。
func (s *server) handleAgentCollectorEvents(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	// 与归档检索共用只读查询并发上限，防止模糊匹配并发打满 PostgreSQL 连接池。
	select {
	case s.agentHistorySem <- struct{}{}:
		defer func() { <-s.agentHistorySem }()
	default:
		writeAgentError(w, http.StatusTooManyRequests, "too many concurrent collector queries")
		return
	}

	q := r.URL.Query()
	keyword := strings.TrimSpace(q.Get("keyword"))
	source := strings.TrimSpace(q.Get("source"))
	app := strings.TrimSpace(q.Get("app"))
	channel := strings.TrimSpace(q.Get("channel"))
	for _, pair := range []struct {
		name  string
		value string
	}{
		{"keyword", keyword},
		{"source", source},
		{"app", app},
		{"channel", channel},
	} {
		if utf8.RuneCountInString(pair.value) > agentCollectorFilterMaxRunes {
			writeAgentError(w, http.StatusBadRequest, pair.name+" must be at most 200 characters")
			return
		}
	}
	since, err := parseAgentTimestamp(q.Get("since"), "since", false)
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}
	until, err := parseAgentTimestamp(q.Get("until"), "until", true)
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}
	if since != nil && until != nil && since.After(*until) {
		writeAgentError(w, http.StatusBadRequest, "since must not be after until")
		return
	}
	limit, err := parseAgentQueryInt(q.Get("limit"), agentCollectorDefaultLimit, 1, agentCollectorMaxLimit, "limit")
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}

	queryCtx, cancel := context.WithTimeout(r.Context(), agentReadonlyQueryTimeout)
	defer cancel()

	rows, err := s.queries.SearchCollectorEvents(queryCtx, database.SearchCollectorEventsParams{
		UserID:     grant.UserID,
		Source:     source,
		App:        app,
		Channel:    channel,
		Keyword:    keyword,
		Since:      since,
		Until:      until,
		LimitCount: int32(limit),
	})
	if err != nil {
		s.writeAgentReadonlyError(w, "collector.events", grant.UserID, err)
		return
	}

	events := make([]agentCollectorEventItem, 0, len(rows))
	usedRunes := 0
	truncated := false
	for _, row := range rows {
		body := trimCollectorEventBody(row.Body)
		rowCost := utf8.RuneCountInString(body) + utf8.RuneCountInString(row.Channel) + utf8.RuneCountInString(row.Sender) + 120
		if len(events) > 0 && usedRunes+rowCost > agentCollectorOutputMaxRunes {
			truncated = true
			break
		}
		usedRunes += rowCost
		events = append(events, agentCollectorEventItem{
			ID:         row.ID,
			Source:     row.Source,
			App:        row.App,
			Channel:    row.Channel,
			Sender:     row.Sender,
			Body:       body,
			OccurredAt: row.OccurredAt,
			Status:     row.Status,
		})
	}
	response := struct {
		Events    []agentCollectorEventItem `json:"events"`
		Truncated bool                      `json:"truncated,omitempty"`
		Note      string                    `json:"note,omitempty"`
	}{Events: events, Truncated: truncated}
	if len(events) == 0 {
		response.Note = "no matching collected events found"
	} else if truncated {
		oldest := events[len(events)-1].OccurredAt.UTC().Format(time.RFC3339Nano)
		response.Note = fmt.Sprintf("returned %d of %d matched events within output budget; paginate earlier items with until=%s or narrow with keyword/channel/since", len(events), len(rows), oldest)
	}
	writeAgentJSON(w, http.StatusOK, response)
}

// handleAgentBookmarks 处理 GET /api/agent/v1/bookmarks：按关键词或收藏时间窗口检索/浏览当前用户收藏架中的助手回答。
func (s *server) handleAgentBookmarks(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	select {
	case s.agentHistorySem <- struct{}{}:
		defer func() { <-s.agentHistorySem }()
	default:
		writeAgentError(w, http.StatusTooManyRequests, "too many concurrent bookmark queries")
		return
	}

	q := r.URL.Query()
	keyword := strings.TrimSpace(q.Get("keyword"))
	if utf8.RuneCountInString(keyword) > agentHistoryKeywordMaxRunes {
		writeAgentError(w, http.StatusBadRequest, "keyword must be at most 200 characters")
		return
	}
	since, err := parseAgentTimestamp(q.Get("since"), "since", false)
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}
	until, err := parseAgentTimestamp(q.Get("until"), "until", true)
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}
	if since != nil && until != nil && since.After(*until) {
		writeAgentError(w, http.StatusBadRequest, "since must not be after until")
		return
	}
	limit, err := parseAgentQueryInt(q.Get("limit"), agentBookmarkDefaultLimit, 1, agentBookmarkMaxLimit, "limit")
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}
	rawCursor := strings.TrimSpace(q.Get("cursor"))
	var cursorID *uuid.UUID
	var cursorHits *int64
	if rawCursor != "" {
		if keyword != "" {
			hitsPart, idPart, ok := strings.Cut(rawCursor, ":")
			parsedHits, hitsErr := strconv.ParseInt(hitsPart, 10, 64)
			parsedID, idErr := uuid.Parse(idPart)
			if !ok || hitsErr != nil || parsedHits < 1 || idErr != nil || parsedID == uuid.Nil {
				writeAgentError(w, http.StatusBadRequest, "invalid search cursor")
				return
			}
			cursorHits = &parsedHits
			cursorID = &parsedID
		} else {
			parsedID, idErr := uuid.Parse(rawCursor)
			if idErr != nil || parsedID == uuid.Nil {
				writeAgentError(w, http.StatusBadRequest, "invalid cursor")
				return
			}
			cursorID = &parsedID
		}
	}

	queryCtx, cancel := context.WithTimeout(r.Context(), agentReadonlyQueryTimeout)
	defer cancel()

	// 多取一条探路判断是否存在下一页，并与排序一致的游标衔接避免遗漏或重复。
	var allItems []agentBookmarkItem
	if keyword != "" {
		rows, err := s.queries.SearchAgentBookmarks(queryCtx, database.SearchAgentBookmarksParams{
			UserID:     grant.UserID,
			Keyword:    keyword,
			Pattern:    escapeLikePattern(keyword),
			Since:      since,
			Until:      until,
			CursorHits: cursorHits,
			CursorID:   cursorID,
			LimitCount: int32(limit + 1),
		})
		if err != nil {
			s.writeAgentReadonlyError(w, "bookmarks.search", grant.UserID, err)
			return
		}
		allItems = make([]agentBookmarkItem, 0, len(rows))
		for _, row := range rows {
			hits := row.KeywordHits
			allItems = append(allItems, agentBookmarkItem{
				ID:           row.ID,
				MessageID:    row.MessageID,
				Sequence:     row.Sequence,
				BookmarkedAt: row.BookmarkedAt,
				CreatedAt:    row.MessageCreatedAt,
				Excerpt:      row.Excerpt,
				KeywordHits:  &hits,
			})
		}
	} else {
		rows, err := s.queries.ListAgentBookmarks(queryCtx, database.ListAgentBookmarksParams{
			UserID:     grant.UserID,
			Since:      since,
			Until:      until,
			CursorID:   cursorID,
			LimitCount: int32(limit + 1),
		})
		if err != nil {
			s.writeAgentReadonlyError(w, "bookmarks.list", grant.UserID, err)
			return
		}
		allItems = make([]agentBookmarkItem, 0, len(rows))
		for _, row := range rows {
			allItems = append(allItems, agentBookmarkItem{
				ID:           row.ID,
				MessageID:    row.MessageID,
				Sequence:     row.Sequence,
				BookmarkedAt: row.BookmarkedAt,
				CreatedAt:    row.MessageCreatedAt,
				Excerpt:      row.Excerpt,
			})
		}
	}

	hasMore := len(allItems) > limit
	if hasMore {
		allItems = allItems[:limit]
	}

	bookmarks := make([]agentBookmarkItem, 0, len(allItems))
	usedRunes := 0
	budgetTruncated := false
	for _, item := range allItems {
		rowCost := utf8.RuneCountInString(item.Excerpt) + 160
		if len(bookmarks) > 0 && usedRunes+rowCost > agentBookmarkOutputMaxRunes {
			budgetTruncated = true
			break
		}
		usedRunes += rowCost
		bookmarks = append(bookmarks, item)
	}
	response := struct {
		Bookmarks  []agentBookmarkItem `json:"bookmarks"`
		NextCursor string              `json:"next_cursor,omitempty"`
		Truncated  bool                `json:"truncated,omitempty"`
		Note       string              `json:"note,omitempty"`
	}{Bookmarks: bookmarks, Truncated: budgetTruncated}
	if len(bookmarks) > 0 && (hasMore || budgetTruncated) {
		last := bookmarks[len(bookmarks)-1]
		if keyword != "" && last.KeywordHits != nil {
			response.NextCursor = fmt.Sprintf("%d:%s", *last.KeywordHits, last.ID.String())
		} else {
			response.NextCursor = last.ID.String()
		}
	}
	if len(bookmarks) == 0 {
		response.Note = "no matching bookmarks found"
	} else if budgetTruncated {
		response.Note = fmt.Sprintf("returned %d of %d matched bookmarks within output budget; paginate with cursor=%s", len(bookmarks), len(allItems), response.NextCursor)
	} else if hasMore {
		response.Note = fmt.Sprintf("more bookmarks available; paginate with cursor=%s", response.NextCursor)
	}
	writeAgentJSON(w, http.StatusOK, response)
}

// handleAgentBookmarkRead 处理 GET /api/agent/v1/bookmarks/read：按收藏 id 或原消息 message_id 读回完整正文、附件与可选前后可见上下文。
func (s *server) handleAgentBookmarkRead(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	select {
	case s.agentHistorySem <- struct{}{}:
		defer func() { <-s.agentHistorySem }()
	default:
		writeAgentError(w, http.StatusTooManyRequests, "too many concurrent bookmark queries")
		return
	}

	q := r.URL.Query()
	rawID := strings.TrimSpace(q.Get("id"))
	rawMessageID := strings.TrimSpace(q.Get("message_id"))
	hasID := rawID != ""
	hasMessageID := rawMessageID != ""
	if hasID == hasMessageID {
		writeAgentError(w, http.StatusBadRequest, "provide exactly one of id or message_id")
		return
	}
	before, err := parseAgentQueryInt(q.Get("before"), 0, 0, agentHistoryMaxContext, "before")
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}
	after, err := parseAgentQueryInt(q.Get("after"), 0, 0, agentHistoryMaxContext, "after")
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, err.Error())
		return
	}

	queryCtx, cancel := context.WithTimeout(r.Context(), agentReadonlyQueryTimeout)
	defer cancel()

	var bookmarkID uuid.UUID
	var bookmarkedAt time.Time
	var anchor agentHistoryMessageItem
	if hasID {
		parsedID, parseErr := uuid.Parse(rawID)
		if parseErr != nil || parsedID == uuid.Nil {
			writeAgentError(w, http.StatusBadRequest, "invalid bookmark id")
			return
		}
		row, err := s.queries.GetAgentBookmarkByID(queryCtx, database.GetAgentBookmarkByIDParams{
			UserID:     grant.UserID,
			BookmarkID: parsedID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			writeAgentError(w, http.StatusNotFound, "bookmarked message not found")
			return
		}
		if err != nil {
			s.writeAgentReadonlyError(w, "bookmarks.read", grant.UserID, err)
			return
		}
		bookmarkID = row.ID
		bookmarkedAt = row.BookmarkedAt
		anchor = agentHistoryMessageItem{
			ID:          row.MessageID,
			Sequence:    row.Sequence,
			Speaker:     historySpeakerLabel(row.Role),
			CreatedAt:   row.MessageCreatedAt,
			Content:     row.Body,
			Attachments: extractArchivedAttachments(row.Parts),
		}
	} else {
		parsedMessageID, parseErr := uuid.Parse(rawMessageID)
		if parseErr != nil || parsedMessageID == uuid.Nil {
			writeAgentError(w, http.StatusBadRequest, "invalid message_id")
			return
		}
		row, err := s.queries.GetAgentBookmarkByMessageID(queryCtx, database.GetAgentBookmarkByMessageIDParams{
			UserID:    grant.UserID,
			MessageID: parsedMessageID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			writeAgentError(w, http.StatusNotFound, "bookmarked message not found")
			return
		}
		if err != nil {
			s.writeAgentReadonlyError(w, "bookmarks.read", grant.UserID, err)
			return
		}
		bookmarkID = row.ID
		bookmarkedAt = row.BookmarkedAt
		anchor = agentHistoryMessageItem{
			ID:          row.MessageID,
			Sequence:    row.Sequence,
			Speaker:     historySpeakerLabel(row.Role),
			CreatedAt:   row.MessageCreatedAt,
			Content:     row.Body,
			Attachments: extractArchivedAttachments(row.Parts),
		}
	}

	// 优先保证锚点收藏正文，再按距锚点由近到远的顺序在总字符预算内纳入上下文消息，防止连续长回答撑爆输出。
	var beforeItems []agentHistoryMessageItem
	if before > 0 {
		beforeRows, err := s.queries.ListVisibleContextBefore(queryCtx, database.ListVisibleContextBeforeParams{
			UserID:         grant.UserID,
			AnchorSequence: anchor.Sequence,
			LimitCount:     int32(before),
		})
		if err != nil {
			s.writeAgentReadonlyError(w, "bookmarks.read_before", grant.UserID, err)
			return
		}
		beforeItems = make([]agentHistoryMessageItem, 0, len(beforeRows))
		for _, row := range beforeRows {
			beforeItems = append(beforeItems, agentHistoryMessageItem{
				ID:          row.ID,
				Sequence:    row.Sequence,
				Speaker:     historySpeakerLabel(row.Role),
				CreatedAt:   row.CreatedAt,
				Content:     row.Body,
				Attachments: extractArchivedAttachments(row.Parts),
			})
		}
	}
	var afterItems []agentHistoryMessageItem
	if after > 0 {
		afterRows, err := s.queries.ListVisibleContextAfter(queryCtx, database.ListVisibleContextAfterParams{
			UserID:         grant.UserID,
			AnchorSequence: anchor.Sequence,
			LimitCount:     int32(after),
		})
		if err != nil {
			s.writeAgentReadonlyError(w, "bookmarks.read_after", grant.UserID, err)
			return
		}
		afterItems = make([]agentHistoryMessageItem, 0, len(afterRows))
		for _, row := range afterRows {
			afterItems = append(afterItems, agentHistoryMessageItem{
				ID:          row.ID,
				Sequence:    row.Sequence,
				Speaker:     historySpeakerLabel(row.Role),
				CreatedAt:   row.CreatedAt,
				Content:     row.Body,
				Attachments: extractArchivedAttachments(row.Parts),
			})
		}
	}

	anchorTruncated := false
	if anchorRunes := []rune(anchor.Content); len(anchorRunes) > agentBookmarkReadMaxRunes {
		anchor.Content = fmt.Sprintf("%s... [truncated, %d chars total]", string(anchorRunes[:agentBookmarkReadMaxRunes]), len(anchorRunes))
		anchorTruncated = true
	}
	usedRunes := bookmarkMessageRuneCost(anchor)

	selectedBefore := make([]agentHistoryMessageItem, 0, len(beforeItems))
	selectedAfter := make([]agentHistoryMessageItem, 0, len(afterItems))
	beforeIdx, afterIdx := 0, 0
	beforeDone := len(beforeItems) == 0
	afterDone := len(afterItems) == 0
	for !beforeDone || !afterDone {
		if !beforeDone {
			cost := bookmarkMessageRuneCost(beforeItems[beforeIdx])
			if usedRunes+cost <= agentBookmarkReadMaxRunes {
				selectedBefore = append(selectedBefore, beforeItems[beforeIdx])
				usedRunes += cost
				beforeIdx++
				if beforeIdx >= len(beforeItems) {
					beforeDone = true
				}
			} else {
				beforeDone = true
			}
		}
		if !afterDone {
			cost := bookmarkMessageRuneCost(afterItems[afterIdx])
			if usedRunes+cost <= agentBookmarkReadMaxRunes {
				selectedAfter = append(selectedAfter, afterItems[afterIdx])
				usedRunes += cost
				afterIdx++
				if afterIdx >= len(afterItems) {
					afterDone = true
				}
			} else {
				afterDone = true
			}
		}
	}
	slices.Reverse(selectedBefore)

	messages := make([]agentHistoryMessageItem, 0, len(selectedBefore)+1+len(selectedAfter))
	messages = append(messages, selectedBefore...)
	messages = append(messages, anchor)
	messages = append(messages, selectedAfter...)

	omittedBefore := len(beforeItems) - len(selectedBefore)
	omittedAfter := len(afterItems) - len(selectedAfter)
	truncated := anchorTruncated || omittedBefore > 0 || omittedAfter > 0
	response := struct {
		BookmarkID     uuid.UUID                 `json:"bookmark_id"`
		MessageID      uuid.UUID                 `json:"message_id"`
		AnchorSequence int64                     `json:"anchor_sequence"`
		BookmarkedAt   time.Time                 `json:"bookmarked_at"`
		Messages       []agentHistoryMessageItem `json:"messages"`
		Truncated      bool                      `json:"truncated,omitempty"`
		Note           string                    `json:"note,omitempty"`
	}{
		BookmarkID:     bookmarkID,
		MessageID:      anchor.ID,
		AnchorSequence: anchor.Sequence,
		BookmarkedAt:   bookmarkedAt,
		Messages:       messages,
		Truncated:      truncated,
	}
	if truncated {
		response.Note = fmt.Sprintf("output budget reached (omitted %d earlier and %d later context messages); reduce before/after if needed", omittedBefore, omittedAfter)
	}
	writeAgentJSON(w, http.StatusOK, response)
}

// bookmarkMessageRuneCost 估算单条收藏或其上下文消息序列化后的字符预算，含正文与附件元数据开销。
func bookmarkMessageRuneCost(item agentHistoryMessageItem) int {
	cost := utf8.RuneCountInString(item.Content) + 120
	for _, att := range item.Attachments {
		cost += utf8.RuneCountInString(att.Source) + utf8.RuneCountInString(att.Name) + 48
	}
	return cost
}

// trimCollectorEventBody 对超长单条外部采集正文做安全 UTF-8 截断，避免单条推送耗尽整批预算。
func trimCollectorEventBody(body string) string {
	runes := []rune(body)
	if len(runes) <= agentCollectorBodyMaxRunes {
		return body
	}
	return fmt.Sprintf("%s... [truncated, %d chars total]", string(runes[:agentCollectorBodyMaxRunes]), len(runes))
}

// historySpeakerLabel 将数据库消息角色映射为面向模型统一的发言方标识（user 或 main）。
func historySpeakerLabel(role string) string {
	if role == "user" {
		return "user"
	}
	return "main"
}

// parseAgentQueryBool 解析可选布尔 query 参数（空或 false 返回 false，true 返回 true）。
func parseAgentQueryBool(raw, field string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, errors.New(field + " must be true or false")
	}
}

// extractArchivedToolCalls 从归档 assistant 消息中提取工具调用列表；bash 优先还原 command 字段并对超长命令截断。
func extractArchivedToolCalls(raw []byte) []agentHistoryToolCall {
	var msg struct {
		ToolCalls []struct {
			ID       string `json:"id"`
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	}
	if json.Unmarshal(raw, &msg) != nil || len(msg.ToolCalls) == 0 {
		return nil
	}
	calls := make([]agentHistoryToolCall, 0, len(msg.ToolCalls))
	for _, call := range msg.ToolCalls {
		command := call.Function.Arguments
		if call.Function.Name == "bash" {
			var args struct {
				Command string `json:"command"`
			}
			if json.Unmarshal([]byte(call.Function.Arguments), &args) == nil && args.Command != "" {
				command = args.Command
			}
		}
		runes := []rune(command)
		if len(runes) > agentHistoryToolCommandMaxRunes {
			command = fmt.Sprintf("%s... [truncated, %d chars total]", string(runes[:agentHistoryToolCommandMaxRunes]), len(runes))
		}
		calls = append(calls, agentHistoryToolCall{
			ID:      call.ID,
			Name:    call.Function.Name,
			Command: command,
		})
	}
	return calls
}

// extractArchivedToolResult 从归档 tool 消息中提取回执纯文本与多模态块里的持久 oss:// 图片引用。
func extractArchivedToolResult(raw []byte) (toolCallID, text string, attachments []agentHistoryAttachment) {
	var msg struct {
		ToolCallID string          `json:"tool_call_id"`
		Content    json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return "", "", nil
	}
	toolCallID = msg.ToolCallID
	var plain string
	if json.Unmarshal(msg.Content, &plain) == nil {
		return toolCallID, plain, nil
	}
	var blocks []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if json.Unmarshal(msg.Content, &blocks) != nil {
		return toolCallID, strings.TrimSpace(string(msg.Content)), nil
	}
	var parts []string
	for _, block := range blocks {
		switch block.Type {
		case "text":
			if block.Text != "" {
				parts = append(parts, block.Text)
			}
		case "image_url":
			if strings.HasPrefix(block.ImageURL.URL, "oss://") {
				attachments = append(attachments, agentHistoryAttachment{Source: block.ImageURL.URL})
			}
		}
	}
	return toolCallID, strings.Join(parts, "\n"), attachments
}

// buildArchivedToolDetail 按字符 offset 与 limit 对单条归档工具回执做 UTF-8 安全分页切片。
func buildArchivedToolDetail(row database.GetArchivedToolMessageBySequenceRow, offset, limit int) agentHistoryToolDetail {
	toolCallID, text, attachments := extractArchivedToolResult(row.Content)
	runes := []rune(text)
	total := len(runes)
	start := min(offset, total)
	end := min(start+limit, total)
	hasMore := end < total
	detail := agentHistoryToolDetail{
		ID:          row.ID,
		Sequence:    row.Sequence,
		CreatedAt:   row.CreatedAt,
		ToolCallID:  toolCallID,
		Content:     string(runes[start:end]),
		Offset:      start,
		TotalChars:  total,
		HasMore:     hasMore,
		Attachments: attachments,
	}
	if hasMore {
		next := end
		detail.NextOffset = &next
	}
	return detail
}

// formatArchivedToolPreview 在总字符预算内格式化归档工具回执：小输出直接返回全文，大输出返回头尾预览并标明截断。
func formatArchivedToolPreview(text string, remainingRunes int) (content string, totalChars int, truncated bool) {
	runes := []rune(text)
	totalChars = len(runes)
	if remainingRunes <= 0 {
		return "", totalChars, totalChars > 0
	}
	if totalChars <= agentHistoryToolInlineMaxRunes && totalChars <= remainingRunes {
		return text, totalChars, false
	}
	head := agentHistoryToolPreviewHeadRunes
	tail := agentHistoryToolPreviewTailRunes
	if remainingRunes < head+tail+64 {
		if remainingRunes <= 120 {
			return "", totalChars, true
		}
		head = remainingRunes * 3 / 5
		tail = remainingRunes - head - 64
	}
	if head+tail >= totalChars {
		return text, totalChars, false
	}
	preview := fmt.Sprintf("%s\n... [truncated, %d chars total] ...\n%s", string(runes[:head]), totalChars, string(runes[totalChars-tail:]))
	return preview, totalChars, true
}

// mergeArchivedProcess 将归档可见消息与同区间的中间工具步骤按 sequence 正序合并，并对工具输出施加总字符预算保护。
func mergeArchivedProcess(visible []agentHistoryMessageItem, processRows []database.ListArchivedProcessInRangeRow) ([]agentHistoryMessageItem, bool) {
	if len(processRows) == 0 {
		return visible, false
	}
	visibleIndexBySeq := make(map[int64]int, len(visible))
	merged := make([]agentHistoryMessageItem, len(visible), len(visible)+len(processRows))
	copy(merged, visible)
	for index, item := range merged {
		visibleIndexBySeq[item.Sequence] = index
	}

	remainingRunes := agentHistoryProcessMaxRunes
	hasTruncated := false
	for _, row := range processRows {
		switch row.Role {
		case "assistant":
			calls := extractArchivedToolCalls(row.Content)
			if len(calls) == 0 {
				continue
			}
			if idx, exists := visibleIndexBySeq[row.Sequence]; exists {
				merged[idx].ToolCalls = calls
				continue
			}
			merged = append(merged, agentHistoryMessageItem{
				ID:        row.ID,
				Sequence:  row.Sequence,
				Speaker:   "main_tool_call",
				CreatedAt: row.CreatedAt,
				ToolCalls: calls,
			})
		case "tool":
			toolCallID, text, attachments := extractArchivedToolResult(row.Content)
			preview, totalChars, truncated := formatArchivedToolPreview(text, remainingRunes)
			remainingRunes -= utf8.RuneCountInString(preview)
			if truncated {
				hasTruncated = true
			}
			total := totalChars
			merged = append(merged, agentHistoryMessageItem{
				ID:          row.ID,
				Sequence:    row.Sequence,
				Speaker:     "tool",
				CreatedAt:   row.CreatedAt,
				Content:     preview,
				ToolCallID:  toolCallID,
				TotalChars:  &total,
				Truncated:   truncated,
				Attachments: attachments,
			})
		}
	}
	slices.SortFunc(merged, func(a, b agentHistoryMessageItem) int {
		if a.Sequence < b.Sequence {
			return -1
		}
		if a.Sequence > b.Sequence {
			return 1
		}
		return 0
	})
	return merged, hasTruncated
}

// parseAgentQueryInt 解析可选整数 query 参数并校验闭区间范围。
func parseAgentQueryInt(raw string, defaultVal, minVal, maxVal int, field string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultVal, nil
	}
	val, err := strconv.Atoi(trimmed)
	if err != nil || val < minVal || val > maxVal {
		return 0, errors.New(field + " must be between " + strconv.Itoa(minVal) + " and " + strconv.Itoa(maxVal))
	}
	return val, nil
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
