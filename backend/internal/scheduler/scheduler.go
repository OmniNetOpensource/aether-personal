// 本文件实现定时安排（schedule）后台调度器：每 5 秒扫描并投递到期的定时提醒、周期安排、每日晨报与每日 Wiki 整理。

package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// scanInterval 是定时安排扫描间隔，触发精度就在这个量级。
const scanInterval = 5 * time.Second

// Run 启动定时安排扫描主循环；收到停机上下文取消后退出。
func Run(ctx context.Context, pool *pgxpool.Pool, manager *agent.Manager) {
	ticker := time.NewTicker(scanInterval)
	defer ticker.Stop()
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
		eventPayload := map[string]any{
			"schedule_id":   item.ID,
			"title":         item.Title,
			"scheduled_for": item.NextRunAt,
			"delivered_at":  deliveredAt,
			"cron":          item.Cron,
			"timezone":      item.Timezone,
			"context":       item.Context,
		}
		if item.SystemKey != nil {
			eventPayload["system_key"] = *item.SystemKey
		}
		// 每日晨报触发前检查昨日消息、昨日外部采集与今日其他安排；三项全无时静默跳过并仅推进下一次触发时间。
		if item.SystemKey != nil && *item.SystemKey == SystemScheduleDailyMorningBrief {
			loc, err := time.LoadLocation(*item.Timezone)
			if err != nil {
				return err
			}
			localNow := deliveredAt.In(loc)
			todayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
			yesterdayStart := todayStart.AddDate(0, 0, -1)
			tomorrowStart := todayStart.AddDate(0, 0, 1)
			activity, err := queries.CheckDailyMorningBriefActivity(ctx, database.CheckDailyMorningBriefActivityParams{
				UserID:         userID,
				YesterdayStart: yesterdayStart.UTC(),
				DeliveredAt:    deliveredAt,
				ScheduleID:     item.ID,
				TodayStart:     todayStart.UTC(),
				TomorrowStart:  tomorrowStart.UTC(),
			})
			if err != nil {
				return err
			}
			if !activity.HasRecentMessages && !activity.HasRecentCollectorEvents && !activity.HasTodaySchedules {
				next, err := NextCronTime(*item.Cron, *item.Timezone, deliveredAt)
				if err != nil {
					return err
				}
				if err := queries.AdvanceSchedule(ctx, database.AdvanceScheduleParams{ID: item.ID, NextRunAt: next}); err != nil {
					return err
				}
				slog.Info("skip inactive daily morning brief", "user_id", userID, "schedule_id", item.ID, "next_run_at", next)
				return nil
			}
			eventPayload["yesterday_start"] = yesterdayStart.Format(time.RFC3339)
			eventPayload["today_start"] = todayStart.Format(time.RFC3339)
			eventPayload["tomorrow_start"] = tomorrowStart.Format(time.RFC3339)
			eventPayload["has_recent_messages"] = activity.HasRecentMessages
			eventPayload["has_recent_collector_events"] = activity.HasRecentCollectorEvents
			eventPayload["has_today_schedules"] = activity.HasTodaySchedules
		}
		// 每日 Wiki 静默整理触发前检查过去 24 小时是否有新对话或外部采集动态；两项皆无时静默跳过并推进下一次触发时间。
		if item.SystemKey != nil && *item.SystemKey == SystemScheduleDailyWikiMaintenance {
			loc, err := time.LoadLocation(*item.Timezone)
			if err != nil {
				return err
			}
			since := deliveredAt.Add(-24 * time.Hour)
			activity, err := queries.CheckDailyWikiMaintenanceActivity(ctx, database.CheckDailyWikiMaintenanceActivityParams{
				UserID:      userID,
				Since:       since,
				DeliveredAt: deliveredAt,
			})
			if err != nil {
				return err
			}
			if !activity.HasRecentMessages && !activity.HasRecentCollectorEvents {
				next, err := NextCronTime(*item.Cron, *item.Timezone, deliveredAt)
				if err != nil {
					return err
				}
				if err := queries.AdvanceSchedule(ctx, database.AdvanceScheduleParams{ID: item.ID, NextRunAt: next}); err != nil {
					return err
				}
				slog.Info("skip inactive daily wiki maintenance", "user_id", userID, "schedule_id", item.ID, "next_run_at", next)
				return nil
			}
			eventPayload["since"] = since.In(loc).Format(time.RFC3339)
			eventPayload["has_recent_messages"] = activity.HasRecentMessages
			eventPayload["has_recent_collector_events"] = activity.HasRecentCollectorEvents
		}
		event, err := json.Marshal(eventPayload)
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
		next, err := NextCronTime(*item.Cron, *item.Timezone, deliveredAt)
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
