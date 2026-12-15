// 本文件实现外部采集事件的后台扫描循环：周期聚合查询待处理用户，通过有界并发与每用户 Redis 互斥锁分发累积唤醒或 1 分钟窗口决策。

package collector

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

const (
	// scanInterval 是扫描待处理采集事件的周期；10 秒精度足以配合 1 分钟决策窗口且对库压力极小。
	scanInterval = 10 * time.Second
	// maxConcurrency 限制单实例同时执行采集决策/投递的最大用户并发数，避免外部请求挤占数据库连接池。
	maxConcurrency = 4
	// maxWait 是单条未投递事件的最长等待时长，达到后不再等待决策或定点，直接打包唤醒 Main。
	maxWait = 4 * time.Hour
	// maxPendingRunes 是待投递事件正文累计字符上限，达到后提前打包唤醒 Main。
	maxPendingRunes = 8000
	// maxPendingCount 是待投递事件累计条数上限，达到后提前打包唤醒 Main。
	maxPendingCount = 50
	// lockTTL 是多实例互斥处理同一用户采集队列的 Redis 租约时长。
	lockTTL = 30 * time.Second
)

// releaseLockLua 仅在当前令牌匹配时删除 Redis 锁，防止慢请求误删其他实例刚抢到的新锁。
const releaseLockLua = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`

// Run 作为独立后台协程周期扫描待处理采集队列，并通过有界并发处理各用户的累积投递与决策评估。
func Run(ctx context.Context, pool *pgxpool.Pool, redisClient *redis.Client, serviceSettings *services.Store, manager *agent.Manager) {
	httpClient := &http.Client{Timeout: triageTimeout}
	ticker := time.NewTicker(scanInterval)
	defer ticker.Stop()

	for {
		scanPendingWork(ctx, pool, redisClient, serviceSettings, manager, httpClient, time.Now().UTC())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// scanPendingWork 单次聚合查询全部达到累积阈值或到达 1 分钟决策窗口的用户，并在本轮内有界并行处理完毕。
func scanPendingWork(
	ctx context.Context,
	pool *pgxpool.Pool,
	redisClient *redis.Client,
	serviceSettings *services.Store,
	manager *agent.Manager,
	httpClient *http.Client,
	now time.Time,
) {
	maxWaitCutoff := now.Add(-maxWait)
	queries := database.New(pool)
	users, err := queries.ListUsersWithPendingCollectorWork(ctx, database.ListUsersWithPendingCollectorWorkParams{
		TriageNow:     now,
		MaxCount:      maxPendingCount,
		MaxRunes:      maxPendingRunes,
		MaxWaitCutoff: maxWaitCutoff,
	})
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("scan pending collector work failed", "error", err)
		}
		return
	}
	if len(users) == 0 {
		return
	}

	sem := make(chan struct{}, maxConcurrency)
	var batchWG sync.WaitGroup
	for _, work := range users {
		select {
		case <-ctx.Done():
			batchWG.Wait()
			return
		case sem <- struct{}{}:
		}
		batchWG.Go(func() {
			defer func() { <-sem }()
			if err := processUser(ctx, pool, redisClient, serviceSettings, manager, httpClient, work, now, maxWaitCutoff); err != nil && ctx.Err() == nil {
				slog.Error("process collector work failed", "user_id", work.UserID, "error", err)
			}
		})
	}
	batchWG.Wait()
}

// processUser 在每用户 Redis 互斥锁保护下处理单用户的采集队列：先检查累积阈值直接清空投递，否则对满 1 分钟窗口的新消息运行决策模型。
func processUser(
	ctx context.Context,
	pool *pgxpool.Pool,
	redisClient *redis.Client,
	serviceSettings *services.Store,
	manager *agent.Manager,
	httpClient *http.Client,
	work database.ListUsersWithPendingCollectorWorkRow,
	now time.Time,
	maxWaitCutoff time.Time,
) error {
	key := lockKey(work.UserID)
	token := rand.Text()
	acquired, err := redisClient.SetNX(ctx, key, token, lockTTL).Result()
	if err != nil {
		return fmt.Errorf("acquire collector lock: %w", err)
	}
	if !acquired {
		return nil
	}
	defer releaseLock(redisClient, key, token)

	// 累积阈值优先于决策模型：达到条数、总字数或最长等待上限时直接全量清空队列唤醒 Main，省去一次决策调用。
	if reason := accumulationTriggerReason(work, maxWaitCutoff); reason != "" {
		return deliverDigest(ctx, pool, manager, work.UserID, deliveryMeta{TriggerReason: reason})
	}
	if !work.HasDueTriage {
		return nil
	}
	return triageEvents(ctx, pool, serviceSettings, manager, httpClient, work.UserID, now)
}

// accumulationTriggerReason 判断当前用户的待处理事件是否已触达条数、总字符数或最长等待时长上限。
func accumulationTriggerReason(work database.ListUsersWithPendingCollectorWorkRow, maxWaitCutoff time.Time) string {
	switch {
	case work.PendingCount >= maxPendingCount:
		return "max_count"
	case work.PendingRunes >= maxPendingRunes:
		return "max_runes"
	case !work.OldestReceivedAt.After(maxWaitCutoff):
		return "max_wait"
	default:
		return ""
	}
}

// lockKey 生成单用户采集决策与投递互斥锁的 Redis 键名。
func lockKey(userID uuid.UUID) string {
	return "collector:work:" + userID.String()
}

// releaseLock 释放本实例持有的每用户采集互斥锁；使用独立短超时确保停机信号下也能尽快交还锁。
func releaseLock(redisClient *redis.Client, key, token string) {
	releaseCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := redisClient.Eval(releaseCtx, releaseLockLua, []string{key}, token).Err(); err != nil {
		slog.Warn("release collector lock failed", "key", key, "error", err)
	}
}
