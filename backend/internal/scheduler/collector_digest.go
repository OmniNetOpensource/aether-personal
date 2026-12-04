// 本文件实现采集事件的定时汇总投递：每天 10:00、13:00、16:00、19:00、22:00（Asia/Shanghai）将各用户截止该时刻尚未处理的外部事件打包成一条不可见系统触发消息并唤醒 Main。

package scheduler

import (
	"context"
	"encoding/json"
	"log/slog"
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
	// collectorDigestInterval 是扫描到期外部消息汇总的周期；触发时间固定为每日 10:00/13:00/16:00/19:00/22:00，30 秒精度足够且对库压力极小。
	collectorDigestInterval = 30 * time.Second
	// maxDigestInlineEvents 限制单条汇总触发消息内联展示的最大事件条数，超量部分仍可通过 search_collector_events 检索。
	maxDigestInlineEvents = 200
	// maxDigestInlineRunes 限制单条汇总触发消息内联事件的总字符预算，避免超长群聊刷屏塞满主对话上下文。
	maxDigestInlineRunes = 24000
	// maxDigestItemBodyRunes 限制内联预览中单条消息正文的展示长度。
	maxDigestItemBodyRunes = 600
)

// collectorDigestHours 是每日固定汇总时刻列表（Asia/Shanghai 10:00、13:00、16:00、19:00、22:00），按升序排列。
var collectorDigestHours = [...]int{10, 13, 16, 19, 22}

// collectorDigestLocation 固定为东八区上海时区，与用户约定的「每天 10/13/16/19/22 点」保持一致。
var collectorDigestLocation = mustLoadShanghaiLocation()

// collectorDigestItem 是写入触发消息 JSON 的单条外部事件摘要。
type collectorDigestItem struct {
	Source     string `json:"source"`
	App        string `json:"app,omitempty"`
	Channel    string `json:"channel,omitempty"`
	Sender     string `json:"sender,omitempty"`
	Body       string `json:"body,omitempty"`
	OccurredAt string `json:"occurred_at"`
}

// mustLoadShanghaiLocation 加载内嵌 tzdata 中的 Asia/Shanghai 时区。
func mustLoadShanghaiLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("Asia/Shanghai", 8*3600)
	}
	return loc
}

// latestCollectorDigestCutoff 计算当前时刻之前最近一个「东八区 10:00 / 13:00 / 16:00 / 19:00 / 22:00」截点（返回 UTC）。
// 任何 received_at <= 该截点的 pending 事件都会在对应批次内一次性打包投递，之后入库的自动归入下一个定点批次。
func latestCollectorDigestCutoff(now time.Time) time.Time {
	localNow := now.In(collectorDigestLocation)
	for i := len(collectorDigestHours) - 1; i >= 0; i-- {
		candidate := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), collectorDigestHours[i], 0, 0, 0, collectorDigestLocation)
		if !localNow.Before(candidate) {
			return candidate.UTC()
		}
	}
	yesterdayLastHour := collectorDigestHours[len(collectorDigestHours)-1]
	yesterdayCutoff := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), yesterdayLastHour, 0, 0, 0, collectorDigestLocation).AddDate(0, 0, -1)
	return yesterdayCutoff.UTC()
}

// scanCollectorDigests 查找所有在最近一次 10:00/13:00/16:00/19:00/22:00 截点前存在未处理采集事件的用户并逐个投递。
func scanCollectorDigests(ctx context.Context, pool *pgxpool.Pool, manager *agent.Manager, now time.Time) {
	cutoff := latestCollectorDigestCutoff(now)
	queries := database.New(pool)
	userIDs, err := queries.ListUsersWithDueCollectorEvents(ctx, cutoff)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("scan due collector events failed", "error", err)
		}
		return
	}
	for _, userID := range userIDs {
		if err := deliverCollectorDigest(ctx, pool, manager, userID, cutoff); err != nil && ctx.Err() == nil {
			slog.Error("deliver collector digest failed", "user_id", userID, "error", err)
		}
	}
}

// deliverCollectorDigest 在同一事务内取用户消息锁、锁定该用户到期未处理事件、写入一条不可见汇总触发消息并全部标记已投递。
// 多容器并发扫描时由 LockUserMessages 串行化，后拿到锁的实例查到 0 条到期事件即安全退出，不会重复唤醒。
func deliverCollectorDigest(ctx context.Context, pool *pgxpool.Pool, manager *agent.Manager, userID uuid.UUID, cutoff time.Time) error {
	var sequence int64
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		events, err := queries.LockDueCollectorEventsForUser(ctx, database.LockDueCollectorEventsForUserParams{
			UserID:     userID,
			ReceivedAt: cutoff,
		})
		if err != nil || len(events) == 0 {
			return err
		}

		deliveredAt := time.Now().UTC()
		payloadBytes, err := marshalCollectorDigestPayload(events, cutoff, deliveredAt)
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
			Ids:             ids,
		})
	})
	if err != nil || sequence == 0 {
		return err
	}
	manager.Wake(ctx, userID)
	return nil
}

// marshalCollectorDigestPayload 将本次批次事件组装为有界 JSON：超量时优先保留最新事件并标明省略数量，提示模型按需查库。
func marshalCollectorDigestPayload(events []database.LockDueCollectorEventsForUserRow, cutoff, deliveredAt time.Time) ([]byte, error) {
	selectedReversed := make([]collectorDigestItem, 0, min(len(events), maxDigestInlineEvents))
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
		selectedReversed = append(selectedReversed, collectorDigestItem{
			Source:     event.Source,
			App:        event.App,
			Channel:    event.Channel,
			Sender:     event.Sender,
			Body:       body,
			OccurredAt: event.OccurredAt.In(collectorDigestLocation).Format(time.RFC3339),
		})
	}

	// 倒序挑选最新事件后翻回正序，便于模型按时间线顺读群聊上下文。
	included := make([]collectorDigestItem, len(selectedReversed))
	for i := range selectedReversed {
		included[i] = selectedReversed[len(selectedReversed)-1-i]
	}

	return json.Marshal(struct {
		WindowCutoff  string                `json:"window_cutoff"`
		DeliveredAt   string                `json:"delivered_at"`
		TotalCount    int                   `json:"total_count"`
		IncludedCount int                   `json:"included_count"`
		OmittedCount  int                   `json:"omitted_count"`
		Events        []collectorDigestItem `json:"events"`
	}{
		WindowCutoff:  cutoff.In(collectorDigestLocation).Format(time.RFC3339),
		DeliveredAt:   deliveredAt.In(collectorDigestLocation).Format(time.RFC3339),
		TotalCount:    len(events),
		IncludedCount: len(included),
		OmittedCount:  len(events) - len(included),
		Events:        included,
	})
}

// truncateRunes 按 Unicode 字符数截断过长正文，避免把 UTF-8 多字节字符切碎。
func truncateRunes(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return string(runes[:limit]) + "…"
}
