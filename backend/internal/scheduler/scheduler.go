// 本文件是定时安排调度器：定期扫描并投递 Agent 通过 schedule 工具创建的到期定时安排，把保存的上下文作为不可见触发消息投进该用户的对话，再唤醒 Main。

package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// scanInterval 是扫描间隔，定时安排的触发精度就在这个量级。
const scanInterval = 5 * time.Second

// Run 每隔 scanInterval 扫一次到期安排并逐条投递，同时定期触发每日 10:00/13:00/16:00/19:00/22:00 的采集事件汇总，直到进程退出。
// 它是调度器的最外层：失败在这里记录，没投递成功的安排或汇总批次下一次扫描会再试。
func Run(ctx context.Context, pool *pgxpool.Pool, manager *agent.Manager) {
	ticker := time.NewTicker(scanInterval)
	defer ticker.Stop()
	lastDigestScan := time.Time{}
	for {
		queries := database.New(pool)
		due, err := queries.ListDueSchedules(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("scan schedules failed", "error", err)
		}
		for _, schedule := range due {
			if err := deliverSchedule(ctx, pool, manager, schedule.UserID, schedule.ID); err != nil && ctx.Err() == nil {
				slog.Error("deliver schedule failed", "user_id", schedule.UserID, "schedule_id", schedule.ID, "error", err)
			}
		}
		now := time.Now()
		if lastDigestScan.IsZero() || now.Sub(lastDigestScan) >= collectorDigestInterval {
			scanCollectorDigests(ctx, pool, manager, now)
			lastDigestScan = now
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// deliverSchedule 在一个事务里投递一条到期安排：插入触发消息，再删掉一次性安排或把周期安排推进到下一次。
// 两步同时提交，所以不会出现消息投了、安排却没推进而被下次扫描重复投递；提交后唤醒该用户的 Main。
func deliverSchedule(ctx context.Context, pool *pgxpool.Pool, manager *agent.Manager, userID, scheduleID uuid.UUID) error {
	var sequence int64
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		// 扫描之后模型或用户可能已把它暂停、改到未来或删除，这时不再投递。
		item, err := queries.LockDueSchedule(ctx, scheduleID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		deliveredAt := time.Now().UTC()
		event, err := json.Marshal(map[string]any{"schedule_id": item.ID, "title": item.Title, "scheduled_for": item.NextRunAt,
			"delivered_at": deliveredAt, "cron": item.Cron, "timezone": item.Timezone, "context": item.Context})
		if err != nil {
			return err
		}
		content, err := json.Marshal(map[string]string{"role": "user", "name": agent.ScheduleEventMessageName, "content": agent.ScheduleEventPrompt + "\n" + string(event)})
		if err != nil {
			return err
		}
		sequence, err = queries.InsertTriggerMessage(ctx, database.InsertTriggerMessageParams{UserID: userID, Content: content})
		if err != nil {
			return err
		}
		// 周期安排从投递时刻往后算下一次，停机期间错过的多次触发因此合并成这一次投递。
		if item.Cron == nil {
			_, err := queries.DeleteSchedule(ctx, database.DeleteScheduleParams{UserID: userID, ID: item.ID})
			return err
		}
		next, err := tools.NextCronTime(*item.Cron, *item.Timezone, deliveredAt)
		if err != nil {
			return err
		}
		return queries.AdvanceSchedule(ctx, database.AdvanceScheduleParams{ID: item.ID, NextRunAt: next})
	})
	if err != nil || sequence == 0 {
		return err
	}
	manager.Wake(ctx, userID)
	return nil
}
