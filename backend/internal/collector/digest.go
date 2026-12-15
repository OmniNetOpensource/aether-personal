// 本文件实现外部采集事件的事务汇总投递：在同一数据库事务内锁定并清空待处理队列、组装有界 JSON 触发消息、标记已投递并在提交后唤醒 Main。

package collector

import (
	"context"
	"encoding/json"
	"time"
	_ "time/tzdata"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// maxDigestInlineEvents 限制单条汇总触发消息内联展示的最大事件条数，超量部分仍可通过 GET /api/agent/v1/collector/events 检索。
	maxDigestInlineEvents = 200
	// maxDigestInlineRunes 限制单条汇总触发消息内联事件的总字符预算，避免超长群聊刷屏塞满主对话上下文。
	maxDigestInlineRunes = 24000
	// maxDigestItemBodyRunes 限制内联预览中单条消息正文的展示长度。
	maxDigestItemBodyRunes = 600
)

// displayLocation 用于把触发消息和决策输入里的事件时间格式化为东八区，便于模型直接理解日常作息与截止时间。
var displayLocation = mustLoadShanghaiLocation()

// digestItem 是写入触发消息 JSON 的单条外部事件摘要。
type digestItem struct {
	Source     string `json:"source"`
	App        string `json:"app,omitempty"`
	Channel    string `json:"channel,omitempty"`
	Sender     string `json:"sender,omitempty"`
	Body       string `json:"body,omitempty"`
	OccurredAt string `json:"occurred_at"`
}

// deliveryMeta 描述本次采集触发的原因与可选的决策模型评估元信息。
type deliveryMeta struct {
	TriggerReason  string
	TriageCategory string
	TriageScore    *float64
}

// deliverDigest 在同一事务内取用户消息锁、锁定该用户全部待处理事件、写入一条不可见汇总触发消息并全部标记已投递。
// 多容器并发时由 LockUserMessages 串行化，后拿到锁的实例查到 0 条待处理事件即安全退出，不会重复唤醒。
func deliverDigest(ctx context.Context, pool *pgxpool.Pool, manager *agent.Manager, userID uuid.UUID, meta deliveryMeta) error {
	var sequence int64
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		events, err := queries.LockAllPendingCollectorEventsForUser(ctx, userID)
		if err != nil || len(events) == 0 {
			return err
		}

		deliveredAt := time.Now().UTC()
		payloadBytes, err := marshalDigestPayload(events, meta, deliveredAt)
		if err != nil {
			return err
		}
		content, err := json.Marshal(map[string]string{
			"role":    "user",
			"name":    agent.CollectorDigestMessageName,
			"content": agent.CollectorDigestPrompt + "\n" + string(payloadBytes),
		})
		if err != nil {
			return err
		}
		sequence, err = queries.InsertTriggerMessage(ctx, database.InsertTriggerMessageParams{
			UserID:  userID,
			Content: content,
		})
		if err != nil {
			return err
		}

		ids := make([]uuid.UUID, 0, len(events))
		for _, event := range events {
			ids = append(ids, event.ID)
		}
		return queries.MarkCollectorEventsDelivered(ctx, database.MarkCollectorEventsDeliveredParams{
			TriggerSequence: &sequence,
			DeliveryReason:  meta.TriggerReason,
			Ids:             ids,
		})
	})
	if err != nil || sequence == 0 {
		return err
	}
	manager.Wake(ctx, userID)
	return nil
}

// marshalDigestPayload 将本次清空的全部待处理事件组装为有界 JSON：超量时优先保留最新事件并标明省略数量，提示模型按需查库。
func marshalDigestPayload(events []database.LockAllPendingCollectorEventsForUserRow, meta deliveryMeta, deliveredAt time.Time) ([]byte, error) {
	oldestReceivedAt := events[0].ReceivedAt
	for _, event := range events[1:] {
		if event.ReceivedAt.Before(oldestReceivedAt) {
			oldestReceivedAt = event.ReceivedAt
		}
	}

	selectedReversed := make([]digestItem, 0, min(len(events), maxDigestInlineEvents))
	usedRunes := 0
	for i := len(events) - 1; i >= 0 && len(selectedReversed) < maxDigestInlineEvents; i-- {
		event := events[i]
		body := truncateRunes(event.Body, maxDigestItemBodyRunes)
		itemRunes := utf8.RuneCountInString(event.Source) +
			utf8.RuneCountInString(event.App) +
			utf8.RuneCountInString(event.Channel) +
			utf8.RuneCountInString(event.Sender) +
			utf8.RuneCountInString(body) + 48
		if len(selectedReversed) > 0 && usedRunes+itemRunes > maxDigestInlineRunes {
			break
		}
		usedRunes += itemRunes
		selectedReversed = append(selectedReversed, digestItem{
			Source:     event.Source,
			App:        event.App,
			Channel:    event.Channel,
			Sender:     event.Sender,
			Body:       body,
			OccurredAt: event.OccurredAt.In(displayLocation).Format(time.RFC3339),
		})
	}

	// 倒序挑选最新事件后翻回正序，便于模型按时间线顺读群聊上下文。
	included := make([]digestItem, len(selectedReversed))
	for i := range selectedReversed {
		included[i] = selectedReversed[len(selectedReversed)-1-i]
	}

	return json.Marshal(struct {
		TriggerReason    string       `json:"trigger_reason"`
		TriageCategory   string       `json:"triage_category,omitempty"`
		TriageScore      *float64     `json:"triage_score,omitempty"`
		OldestReceivedAt string       `json:"oldest_received_at"`
		DeliveredAt      string       `json:"delivered_at"`
		TotalCount       int          `json:"total_count"`
		IncludedCount    int          `json:"included_count"`
		OmittedCount     int          `json:"omitted_count"`
		Events           []digestItem `json:"events"`
	}{
		TriggerReason:    meta.TriggerReason,
		TriageCategory:   meta.TriageCategory,
		TriageScore:      meta.TriageScore,
		OldestReceivedAt: oldestReceivedAt.In(displayLocation).Format(time.RFC3339),
		DeliveredAt:      deliveredAt.In(displayLocation).Format(time.RFC3339),
		TotalCount:       len(events),
		IncludedCount:    len(included),
		OmittedCount:     len(events) - len(included),
		Events:           included,
	})
}

// mustLoadShanghaiLocation 加载内嵌 tzdata 中的 Asia/Shanghai 时区。
func mustLoadShanghaiLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("Asia/Shanghai", 8*3600)
	}
	return loc
}

// truncateRunes 按 Unicode 字符数截断过长正文，避免把 UTF-8 多字节字符切碎。
func truncateRunes(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return string(runes[:limit]) + "…"
}
