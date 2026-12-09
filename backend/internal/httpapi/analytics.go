// 本文件实现产品使用埋点的接收与管理看板统计查询接口：前端批量上报经白名单校验后异步落库，管理看板在同一只读事务内聚合活跃概览、模型消耗、功能排行、时段/按天趋势与账号维度统计。

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/analytics"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const (
	maxAnalyticsBodyBytes       = 32 << 10
	maxAnalyticsBatchEvents     = 50
	maxAnalyticsSessionIDLength = 64
	maxAnalyticsPropertyBytes   = 1024
	maxAnalyticsFutureSkew      = 5 * time.Minute
	maxAnalyticsPastAge         = 24 * time.Hour
)

// analyticsIngestRequest 描述前端批量上报的埋点载荷。
type analyticsIngestRequest struct {
	SessionID string                   `json:"session_id"`
	Surface   string                   `json:"surface"`
	Device    string                   `json:"device"`
	Events    []analyticsIngestItemDTO `json:"events"`
}

// analyticsIngestItemDTO 描述单条前端埋点事件及其可选结构化扩展属性。
type analyticsIngestItemDTO struct {
	Name       string          `json:"name"`
	OccurredAt string          `json:"occurred_at"`
	Properties json.RawMessage `json:"properties"`
}

// adminAnalyticsSummary 汇总筛选窗口内的核心活跃指标。
type adminAnalyticsSummary struct {
	TotalEvents    int64 `json:"total_events"`
	ActiveUsers    int64 `json:"active_users"`
	TotalUsers     int64 `json:"total_users"`
	ActiveSessions int64 `json:"active_sessions"`
	PwaEvents      int64 `json:"pwa_events"`
	MobileEvents   int64 `json:"mobile_events"`
}

// adminAnalyticsFeature 表示单个功能事件的使用次数、使用人数与最近触发时间。
type adminAnalyticsFeature struct {
	EventName      string    `json:"event_name"`
	EventsCount    int64     `json:"events_count"`
	UsersCount     int64     `json:"users_count"`
	LastOccurredAt time.Time `json:"last_occurred_at"`
}

// adminAnalyticsHour 表示指定时区某个本地小时（0-23）的活跃汇总。
type adminAnalyticsHour struct {
	Hour        int32 `json:"hour"`
	EventsCount int64 `json:"events_count"`
	UsersCount  int64 `json:"users_count"`
}

// adminAnalyticsDay 表示指定时区某一本地日期的活跃汇总。
type adminAnalyticsDay struct {
	Day         string `json:"day"`
	EventsCount int64  `json:"events_count"`
	UsersCount  int64  `json:"users_count"`
}

// adminAnalyticsUsageModel 表示筛选窗口内单个模型的调用步数、Token 与费用拆解。
type adminAnalyticsUsageModel struct {
	Model                     string           `json:"model"`
	StepsCount                int64            `json:"steps_count"`
	FailedSteps               int64            `json:"failed_steps"`
	InputTokens               int64            `json:"input_tokens"`
	CachedInputTokens         int64            `json:"cached_input_tokens"`
	CachedMeasuredInputTokens int64            `json:"cached_measured_input_tokens"`
	CachedSteps               int64            `json:"cached_steps"`
	OutputTokens              int64            `json:"output_tokens"`
	Cost                      *decimal.Decimal `json:"cost"`
	CostSteps                 int64            `json:"cost_steps"`
}

// adminAnalyticsUsageDay 表示指定时区某一本地日期的模型调用步数、Token 与费用汇总。
type adminAnalyticsUsageDay struct {
	Day               string           `json:"day"`
	StepsCount        int64            `json:"steps_count"`
	InputTokens       int64            `json:"input_tokens"`
	CachedInputTokens int64            `json:"cached_input_tokens"`
	OutputTokens      int64            `json:"output_tokens"`
	Cost              *decimal.Decimal `json:"cost"`
	CostSteps         int64            `json:"cost_steps"`
}

// adminAnalyticsUser 表示全站视角下单账号的前端活跃度与模型消耗汇总。
type adminAnalyticsUser struct {
	UserID            uuid.UUID        `json:"user_id"`
	Username          string           `json:"username"`
	EventsCount       int64            `json:"events_count"`
	ActiveDays        int64            `json:"active_days"`
	TopEventName      string           `json:"top_event_name"`
	LastOccurredAt    time.Time        `json:"last_occurred_at"`
	StepsCount        int64            `json:"steps_count"`
	InputTokens       int64            `json:"input_tokens"`
	CachedInputTokens int64            `json:"cached_input_tokens"`
	OutputTokens      int64            `json:"output_tokens"`
	Cost              *decimal.Decimal `json:"cost"`
	CostSteps         int64            `json:"cost_steps"`
}

// ingestAnalyticsEvents 校验用户提交的批量埋点事件并异步入队，立即返回 204 不阻塞客户端。
func (s *server) ingestAnalyticsEvents(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	var body analyticsIngestRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAnalyticsBodyBytes)).Decode(&body); err != nil {
		http.Error(w, "invalid analytics payload", http.StatusBadRequest)
		return
	}
	sessionID := strings.TrimSpace(body.SessionID)
	if sessionID == "" || len(sessionID) > maxAnalyticsSessionIDLength {
		http.Error(w, "invalid session_id", http.StatusBadRequest)
		return
	}
	if body.Surface != "pwa" && body.Surface != "web" {
		http.Error(w, "invalid surface", http.StatusBadRequest)
		return
	}
	if body.Device != "mobile" && body.Device != "desktop" {
		http.Error(w, "invalid device", http.StatusBadRequest)
		return
	}
	if len(body.Events) == 0 || len(body.Events) > maxAnalyticsBatchEvents {
		http.Error(w, "events must contain between 1 and 50 items", http.StatusBadRequest)
		return
	}

	now := time.Now().UTC()
	accepted := make([]analytics.Event, 0, len(body.Events))
	for _, raw := range body.Events {
		if !analytics.AllowedEvent(raw.Name) {
			http.Error(w, "unknown event name", http.StatusBadRequest)
			return
		}
		props, ok := normalizeAnalyticsProperties(raw.Properties)
		if !ok {
			http.Error(w, "invalid event properties", http.StatusBadRequest)
			return
		}
		occurredAt := clampAnalyticsTime(raw.OccurredAt, now)
		accepted = append(accepted, analytics.Event{
			UserID:     userID,
			SessionID:  sessionID,
			EventName:  raw.Name,
			Surface:    body.Surface,
			Device:     body.Device,
			Properties: props,
			OccurredAt: occurredAt,
		})
	}

	s.analytics.Enqueue(accepted)
	w.WriteHeader(http.StatusNoContent)
}

// normalizeAnalyticsProperties 仅接受空值或长度受限的 JSON 对象，统一规范化为紧凑 JSON 字节。
func normalizeAnalyticsProperties(raw json.RawMessage) ([]byte, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []byte("{}"), true
	}
	if len(trimmed) > maxAnalyticsPropertyBytes || trimmed[0] != '{' {
		return nil, false
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return nil, false
	}
	return compact.Bytes(), true
}

// clampAnalyticsTime 解析客户端事件时间；缺失、格式非法或偏差超出允许区间时回落到服务端当前 UTC 时间。
func clampAnalyticsTime(value string, now time.Time) time.Time {
	if value == "" {
		return now
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return now
	}
	utc := parsed.UTC()
	if utc.After(now.Add(maxAnalyticsFutureSkew)) || utc.Before(now.Add(-maxAnalyticsPastAge)) {
		return now
	}
	return utc
}

// adminAnalytics 返回管理看板「使用统计」视图所需的活跃概览、模型消耗汇总/模型分布/每日趋势、功能排行、24 小时时段与账号维度统计。
func (s *server) adminAnalytics(w http.ResponseWriter, r *http.Request) {
	filter, err := parseAdminFilters(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	tz := strings.TrimSpace(r.URL.Query().Get("tz"))
	if tz == "" {
		tz = "UTC"
	}
	if _, err := time.LoadLocation(tz); err != nil {
		http.Error(w, "invalid timezone", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	tx, err := s.beginAdminRead(ctx)
	if err != nil {
		internalError(w, r, "begin admin analytics failed", err)
		return
	}
	defer tx.Rollback(ctx)

	queries := s.queries.WithTx(tx)
	summaryRow, err := queries.GetAdminAnalyticsSummary(ctx, database.GetAdminAnalyticsSummaryParams{
		FromAt: filter.From,
		ToAt:   filter.To,
		UserID: filter.UserID,
	})
	if err != nil {
		internalError(w, r, "read admin analytics summary failed", err)
		return
	}

	featureRows, err := queries.ListAdminAnalyticsFeatures(ctx, database.ListAdminAnalyticsFeaturesParams{
		FromAt: filter.From,
		ToAt:   filter.To,
		UserID: filter.UserID,
	})
	if err != nil {
		internalError(w, r, "read admin analytics features failed", err)
		return
	}
	features := make([]adminAnalyticsFeature, 0, len(featureRows))
	for _, row := range featureRows {
		features = append(features, adminAnalyticsFeature{
			EventName:      row.EventName,
			EventsCount:    row.EventsCount,
			UsersCount:     row.UsersCount,
			LastOccurredAt: row.LastOccurredAt,
		})
	}

	hourlyRows, err := queries.ListAdminAnalyticsHourly(ctx, database.ListAdminAnalyticsHourlyParams{
		Tz:     tz,
		FromAt: filter.From,
		ToAt:   filter.To,
		UserID: filter.UserID,
	})
	if err != nil {
		internalError(w, r, "read admin analytics hourly failed", err)
		return
	}
	hourly := make([]adminAnalyticsHour, 0, len(hourlyRows))
	for _, row := range hourlyRows {
		hourly = append(hourly, adminAnalyticsHour{
			Hour:        row.Hour,
			EventsCount: row.EventsCount,
			UsersCount:  row.UsersCount,
		})
	}

	dailyRows, err := queries.ListAdminAnalyticsDaily(ctx, database.ListAdminAnalyticsDailyParams{
		Tz:     tz,
		FromAt: filter.From,
		ToAt:   filter.To,
		UserID: filter.UserID,
	})
	if err != nil {
		internalError(w, r, "read admin analytics daily failed", err)
		return
	}
	daily := make([]adminAnalyticsDay, 0, len(dailyRows))
	for _, row := range dailyRows {
		daily = append(daily, adminAnalyticsDay{
			Day:         row.Day,
			EventsCount: row.EventsCount,
			UsersCount:  row.UsersCount,
		})
	}

	usageRow, err := queries.GetAdminStepUsage(ctx, database.GetAdminStepUsageParams{
		FromAt: filter.From,
		ToAt:   filter.To,
		UserID: filter.UserID,
	})
	if err != nil {
		internalError(w, r, "read admin analytics usage failed", err)
		return
	}

	usageModelRows, err := queries.ListAdminAnalyticsUsageModels(ctx, database.ListAdminAnalyticsUsageModelsParams{
		FromAt: filter.From,
		ToAt:   filter.To,
		UserID: filter.UserID,
	})
	if err != nil {
		internalError(w, r, "read admin analytics usage models failed", err)
		return
	}
	usageModels := make([]adminAnalyticsUsageModel, 0, len(usageModelRows))
	for _, row := range usageModelRows {
		item := adminAnalyticsUsageModel{
			Model:                     row.Model,
			StepsCount:                row.StepsCount,
			FailedSteps:               row.FailedSteps,
			InputTokens:               row.InputTokens,
			CachedInputTokens:         row.CachedInputTokens,
			CachedMeasuredInputTokens: row.CachedMeasuredInputTokens,
			CachedSteps:               row.CachedSteps,
			OutputTokens:              row.OutputTokens,
			CostSteps:                 row.CostSteps,
		}
		if row.CostSteps > 0 {
			cost := row.Cost
			item.Cost = &cost
		}
		usageModels = append(usageModels, item)
	}

	usageDailyRows, err := queries.ListAdminAnalyticsUsageDaily(ctx, database.ListAdminAnalyticsUsageDailyParams{
		Tz:     tz,
		FromAt: filter.From,
		ToAt:   filter.To,
		UserID: filter.UserID,
	})
	if err != nil {
		internalError(w, r, "read admin analytics usage daily failed", err)
		return
	}
	usageDaily := make([]adminAnalyticsUsageDay, 0, len(usageDailyRows))
	for _, row := range usageDailyRows {
		item := adminAnalyticsUsageDay{
			Day:               row.Day,
			StepsCount:        row.StepsCount,
			InputTokens:       row.InputTokens,
			CachedInputTokens: row.CachedInputTokens,
			OutputTokens:      row.OutputTokens,
			CostSteps:         row.CostSteps,
		}
		if row.CostSteps > 0 {
			cost := row.Cost
			item.Cost = &cost
		}
		usageDaily = append(usageDaily, item)
	}

	users := []adminAnalyticsUser{}
	if filter.UserID == nil {
		userRows, err := queries.ListAdminAnalyticsUsers(ctx, database.ListAdminAnalyticsUsersParams{
			Tz:     tz,
			FromAt: filter.From,
			ToAt:   filter.To,
		})
		if err != nil {
			internalError(w, r, "read admin analytics users failed", err)
			return
		}
		users = make([]adminAnalyticsUser, 0, len(userRows))
		for _, row := range userRows {
			item := adminAnalyticsUser{
				UserID:            row.UserID,
				Username:          row.Username,
				EventsCount:       row.EventsCount,
				ActiveDays:        row.ActiveDays,
				TopEventName:      row.TopEventName,
				LastOccurredAt:    row.LastOccurredAt,
				StepsCount:        row.StepsCount,
				InputTokens:       row.InputTokens,
				CachedInputTokens: row.CachedInputTokens,
				OutputTokens:      row.OutputTokens,
				CostSteps:         row.CostSteps,
			}
			if row.CostSteps > 0 {
				cost := row.Cost
				item.Cost = &cost
			}
			users = append(users, item)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		internalError(w, r, "commit admin analytics failed", err)
		return
	}

	writeAdminJSON(w, map[string]any{
		"generated_at": time.Now().UTC(),
		"from":         filter.From,
		"to":           filter.To,
		"tz":           tz,
		"summary": adminAnalyticsSummary{
			TotalEvents:    summaryRow.TotalEvents,
			ActiveUsers:    summaryRow.ActiveUsers,
			TotalUsers:     summaryRow.TotalUsers,
			ActiveSessions: summaryRow.ActiveSessions,
			PwaEvents:      summaryRow.PwaEvents,
			MobileEvents:   summaryRow.MobileEvents,
		},
		"usage":        buildAdminStepUsage(usageRow),
		"usage_models": usageModels,
		"usage_daily":  usageDaily,
		"features":     features,
		"hourly":       hourly,
		"daily":        daily,
		"users":        users,
	})
}
