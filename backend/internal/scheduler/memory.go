// 本文件在独立调度循环中分批整理可见对话，静默提交记忆和进度，不投递 Main 消息。

package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/memory"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// runMemoryLoop 每个实例串行处理记忆批次，跨实例由数据库领取，网络请求不阻塞提醒。
func runMemoryLoop(ctx context.Context, pool *pgxpool.Pool, settings *services.Store) {
	queries := database.New(pool)
	ticker := time.NewTicker(scanInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		item, err := queries.ClaimMemorySchedule(ctx)
		if err == nil {
			batchCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			err = processMemoryBatch(batchCtx, pool, settings, item)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Error("distill memory failed", "user_id", item.UserID, "error", err)
			}
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			slog.Error("claim memory schedule failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// processMemoryBatch 无新增时只推进日程；有积压时每次提交一个有界批次并让其他到期用户先执行。
func processMemoryBatch(ctx context.Context, pool *pgxpool.Pool, settings *services.Store, item database.Schedule) error {
	q := database.New(pool)
	messages, err := q.ListMemoryMessages(ctx, database.ListMemoryMessagesParams{UserID: item.UserID, CursorSequence: *item.MemoryCursor, MessageOffset: item.MemoryOffset})
	if err != nil {
		return err
	}
	// 查询多取一条用于判定是否追平；超过总字符预算的整条消息留给下一批。
	next, err := tools.NextCronTime(*item.Cron, *item.Timezone, time.Now())
	if err != nil {
		return err
	}
	// 游标指向下一条待处理序号；单条超过预算时保留字符偏移，下批从原消息续读。
	cursor, offset := *item.MemoryCursor, item.MemoryOffset
	remaining := 48000
	for i, message := range messages {
		// 未完成的回复占位可能排在新输入之前，留到下次一起读取。
		if message.Generating {
			messages = messages[:i]
			break
		}
		size := utf8.RuneCountInString(message.Body)
		if i == 64 || (i > 0 && size > remaining) {
			messages = messages[:i]
			next = time.Now()
			break
		}
		if size > remaining {
			messages = messages[:1]
			messages[0].Body = string([]rune(message.Body)[:remaining])
			cursor, offset = message.Sequence, offset+int32(remaining)
			next = time.Now()
			break
		}
		remaining -= size
		cursor, offset = message.Sequence+1, 0
	}

	var changes map[string]string
	if len(messages) > 0 {
		files, err := q.ReadMemoryTopics(ctx, item.UserID)
		if err != nil {
			return err
		}
		model, err := q.GetUserModelSettings(ctx, item.UserID)
		if err != nil {
			return err
		}
		changes, err = memory.Distill(ctx, settings, model.MainModel, files, messages)
		if err != nil {
			return err
		}
	}

	// 先核对领取版本再写文件，任何写入失败都会同时撤销游标推进。
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		writer := database.New(tx)
		n, err := writer.FinishMemoryBatch(ctx, database.FinishMemoryBatchParams{
			ID: item.ID, UpdatedAt: item.UpdatedAt, MemoryCursor: &cursor, MemoryOffset: offset, NextRunAt: next,
		})
		if err != nil || n == 0 {
			return err
		}
		for path, content := range changes {
			if err := writer.SaveMemoryTopic(ctx, database.SaveMemoryTopicParams{
				UserID: item.UserID, Path: path, Content: content,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}
