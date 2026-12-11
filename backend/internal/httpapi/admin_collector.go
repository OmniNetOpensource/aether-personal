// 本文件实现管理看板 Collector 只读观测接口：在单一一致性只读事务中汇总待处理队列、近 24 小时吞吐、来源分布、采集令牌活跃度及可筛选分页的事件明细。

package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/scheduler"
	"github.com/google/uuid"
)

const (
	adminCollectorPageSize       = 50
	adminCollectorSourceLookback = 30 * 24 * time.Hour
	adminCollectorRecentWindow   = 24 * time.Hour
	adminCollectorMaxKeyword     = 120
)

// adminCollectorCursor 指向当前页最后一条采集事件，用于按 (occurred_at, id) 稳定向后翻页。
type adminCollectorCursor struct {
	OccurredAt time.Time `json:"occurred_at"`
	ID         uuid.UUID `json:"id"`
}

// adminCollectorSummary 汇总当前队列积压状态与近 24 小时分流投递指标。
type adminCollectorSummary struct {
	PendingCount    int64      `json:"pending_count"`
	UntriagedCount  int64      `json:"untriaged_count"`
	DeferredCount   int64      `json:"deferred_count"`
	RetryingCount   int64      `json:"retrying_count"`
	PendingRunes    int64      `json:"pending_runes"`
	OldestPendingAt *time.Time `json:"oldest_pending_at"`
	Events24h       int64      `json:"events_24h"`
	Delivered24h    int64      `json:"delivered_24h"`
	Urgent24h       int64      `json:"urgent_24h"`
	Fallback24h     int64      `json:"fallback_24h"`
}

// adminCollectorSource 描述近 30 天内单个外部采集来源的事件量与当前待处理数。
type adminCollectorSource struct {
	Source         string    `json:"source"`
	TotalCount     int64     `json:"total_count"`
	PendingCount   int64     `json:"pending_count"`
	LastOccurredAt time.Time `json:"last_occurred_at"`
}

// adminCollectorToken 只读展示采集令牌的归属账号与最近活跃时间，不含密钥哈希。
type adminCollectorToken struct {
	ID         uuid.UUID  `json:"id"`
	UserID     uuid.UUID  `json:"user_id"`
	Username   string     `json:"username"`
	Name       string     `json:"name"`
	LastUsedAt *time.Time `json:"last_used_at"`
	CreatedAt  time.Time  `json:"created_at"`
}

// adminCollectorEvent 是管理看板展示的单条采集事件与决策审计明细。
type adminCollectorEvent struct {
	ID               uuid.UUID       `json:"id"`
	UserID           uuid.UUID       `json:"user_id"`
	Username         string          `json:"username"`
	Source           string          `json:"source"`
	App              string          `json:"app"`
	Channel          string          `json:"channel"`
	Sender           string          `json:"sender"`
	Body             string          `json:"body"`
	Metadata         json.RawMessage `json:"metadata"`
	ExternalID       string          `json:"external_id"`
	OccurredAt       time.Time       `json:"occurred_at"`
	ReceivedAt       time.Time       `json:"received_at"`
	Status           string          `json:"status"`
	TriagedAt        *time.Time      `json:"triaged_at"`
	TriageAttempts   int16           `json:"triage_attempts"`
	TriageRetryAt    *time.Time      `json:"triage_retry_at"`
	TriageModel      *string         `json:"triage_model"`
	TriageDecision   *string         `json:"triage_decision"`
	TriageCategory   *string         `json:"triage_category"`
	TriageScore      *float64        `json:"triage_score"`
	TriageConfidence *float64        `json:"triage_confidence"`
	DeliveredAt      *time.Time      `json:"delivered_at"`
	TriggerSequence  *int64          `json:"trigger_sequence"`
	DeliveryReason   *string         `json:"delivery_reason"`
}

// adminCollectorResponse 是 GET /admin/collector 返回的完整只读视图数据。
type adminCollectorResponse struct {
	GeneratedAt time.Time                     `json:"generated_at"`
	Policy      scheduler.CollectorPolicyInfo `json:"policy"`
	Summary     adminCollectorSummary         `json:"summary"`
	Sources     []adminCollectorSource        `json:"sources"`
	Tokens      []adminCollectorToken         `json:"tokens"`
	Items       []adminCollectorEvent         `json:"items"`
	NextCursor  *string                       `json:"next_cursor"`
}

// parseAdminCollectorCursor 解码 base64url 编码的事件分页游标。
func parseAdminCollectorCursor(raw string) (*adminCollectorCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, err
	}
	var cursor adminCollectorCursor
	if err := json.Unmarshal(decoded, &cursor); err != nil {
		return nil, err
	}
	if cursor.OccurredAt.IsZero() || cursor.ID == uuid.Nil {
		return nil, http.ErrNoCookie
	}
	cursor.OccurredAt = cursor.OccurredAt.UTC()
	return &cursor, nil
}

// encodeAdminCollectorCursor 将最后一条事件的 (occurred_at, id) 编码为不透明游标字符串。
func encodeAdminCollectorCursor(occurredAt time.Time, id uuid.UUID) string {
	payload, _ := json.Marshal(adminCollectorCursor{
		OccurredAt: occurredAt.UTC(),
		ID:         id,
	})
	return base64.RawURLEncoding.EncodeToString(payload)
}

// adminCollector 处理 GET /admin/collector，支持按 user_id、status、source、q 筛选并以 before 游标翻页。
func (s *server) adminCollector(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()

	var userID *uuid.UUID
	if rawUserID := strings.TrimSpace(values.Get("user_id")); rawUserID != "" {
		parsed, err := uuid.Parse(rawUserID)
		if err != nil {
			http.Error(w, "invalid user_id", http.StatusBadRequest)
			return
		}
		userID = &parsed
	}

	statusFilter := strings.TrimSpace(values.Get("status"))
	switch statusFilter {
	case "", "all":
		statusFilter = ""
	case "pending", "untriaged", "deferred", "delivered":
	default:
		http.Error(w, "invalid status filter", http.StatusBadRequest)
		return
	}

	sourceFilter := strings.TrimSpace(values.Get("source"))
	if utf8.RuneCountInString(sourceFilter) > collectorMaxSourceRunes {
		http.Error(w, "source filter too long", http.StatusBadRequest)
		return
	}

	keyword := strings.TrimSpace(values.Get("q"))
	if utf8.RuneCountInString(keyword) > adminCollectorMaxKeyword {
		http.Error(w, "search query too long", http.StatusBadRequest)
		return
	}

	var cursorAt *time.Time
	var cursorID *uuid.UUID
	if rawCursor := strings.TrimSpace(values.Get("before")); rawCursor != "" {
		cursor, err := parseAdminCollectorCursor(rawCursor)
		if err != nil {
			http.Error(w, "invalid before cursor", http.StatusBadRequest)
			return
		}
		cursorAt = &cursor.OccurredAt
		cursorID = &cursor.ID
	}

	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	tx, err := s.beginAdminRead(ctx)
	if err != nil {
		internalError(w, r, "begin admin collector read", err)
		return
	}
	defer tx.Rollback(ctx)

	now := time.Now().UTC()
	queries := s.queries.WithTx(tx)

	pendingRow, err := queries.GetAdminCollectorPendingSummary(ctx, userID)
	if err != nil {
		internalError(w, r, "read admin collector pending summary", err)
		return
	}
	recentRow, err := queries.GetAdminCollectorRecentSummary(ctx, database.GetAdminCollectorRecentSummaryParams{
		SinceAt: now.Add(-adminCollectorRecentWindow),
		UserID:  userID,
	})
	if err != nil {
		internalError(w, r, "read admin collector recent summary", err)
		return
	}
	sourceRows, err := queries.ListAdminCollectorSources(ctx, database.ListAdminCollectorSourcesParams{
		SinceAt: now.Add(-adminCollectorSourceLookback),
		UserID:  userID,
	})
	if err != nil {
		internalError(w, r, "list admin collector sources", err)
		return
	}
	tokenRows, err := queries.ListAdminCollectorTokens(ctx, userID)
	if err != nil {
		internalError(w, r, "list admin collector tokens", err)
		return
	}
	eventRows, err := queries.ListAdminCollectorEvents(ctx, database.ListAdminCollectorEventsParams{
		UserID:       userID,
		StatusFilter: statusFilter,
		SourceFilter: sourceFilter,
		Keyword:      keyword,
		CursorAt:     cursorAt,
		CursorID:     cursorID,
		PageLimit:    adminCollectorPageSize + 1,
	})
	if err != nil {
		internalError(w, r, "list admin collector events", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		internalError(w, r, "commit admin collector read", err)
		return
	}

	var oldestPendingAt *time.Time
	if pendingRow.PendingCount > 0 {
		t := pendingRow.OldestPendingAt
		oldestPendingAt = &t
	}

	sources := make([]adminCollectorSource, 0, len(sourceRows))
	for _, row := range sourceRows {
		sources = append(sources, adminCollectorSource{
			Source:         row.Source,
			TotalCount:     row.TotalCount,
			PendingCount:   row.PendingCount,
			LastOccurredAt: row.LastOccurredAt,
		})
	}

	tokens := make([]adminCollectorToken, 0, len(tokenRows))
	for _, row := range tokenRows {
		tokens = append(tokens, adminCollectorToken{
			ID:         row.ID,
			UserID:     row.UserID,
			Username:   row.Username,
			Name:       row.Name,
			LastUsedAt: row.LastUsedAt,
			CreatedAt:  row.CreatedAt,
		})
	}

	var nextCursor *string
	if len(eventRows) > adminCollectorPageSize {
		eventRows = eventRows[:adminCollectorPageSize]
		last := eventRows[len(eventRows)-1]
		encoded := encodeAdminCollectorCursor(last.OccurredAt, last.ID)
		nextCursor = &encoded
	}

	items := make([]adminCollectorEvent, 0, len(eventRows))
	for _, row := range eventRows {
		metadata := json.RawMessage(row.Metadata)
		if len(metadata) == 0 {
			metadata = json.RawMessage("{}")
		}
		items = append(items, adminCollectorEvent{
			ID:               row.ID,
			UserID:           row.UserID,
			Username:         row.Username,
			Source:           row.Source,
			App:              row.App,
			Channel:          row.Channel,
			Sender:           row.Sender,
			Body:             row.Body,
			Metadata:         metadata,
			ExternalID:       row.ExternalID,
			OccurredAt:       row.OccurredAt,
			ReceivedAt:       row.ReceivedAt,
			Status:           row.Status,
			TriagedAt:        row.TriagedAt,
			TriageAttempts:   row.TriageAttempts,
			TriageRetryAt:    row.TriageRetryAt,
			TriageModel:      row.TriageModel,
			TriageDecision:   row.TriageDecision,
			TriageCategory:   row.TriageCategory,
			TriageScore:      row.TriageScore,
			TriageConfidence: row.TriageConfidence,
			DeliveredAt:      row.DeliveredAt,
			TriggerSequence:  row.TriggerSequence,
			DeliveryReason:   row.DeliveryReason,
		})
	}

	writeAdminJSON(w, adminCollectorResponse{
		GeneratedAt: now,
		Policy:      scheduler.CollectorPolicy(),
		Summary: adminCollectorSummary{
			PendingCount:    pendingRow.PendingCount,
			UntriagedCount:  pendingRow.UntriagedCount,
			DeferredCount:   pendingRow.DeferredCount,
			RetryingCount:   pendingRow.RetryingCount,
			PendingRunes:    pendingRow.PendingRunes,
			OldestPendingAt: oldestPendingAt,
			Events24h:       recentRow.Events24h,
			Delivered24h:    recentRow.Delivered24h,
			Urgent24h:       recentRow.Urgent24h,
			Fallback24h:     recentRow.Fallback24h,
		},
		Sources:    sources,
		Tokens:     tokens,
		Items:      items,
		NextCursor: nextCursor,
	})
}
