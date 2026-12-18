// 本文件提供对等后端实例的 Main 执行入口：收到唤醒时直接起协程抢占 Redis 租约执行，PostgreSQL 保存全部持久状态并由周期巡检兜底。

package agent

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/config"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// ChatNotifyChannel 是跨实例聊天新消息与思考状态变更的 Redis 广播频道，仅携带用户 UUID。
const ChatNotifyChannel = "chat:notify"

const (
	// DefaultThinkingStatus 是 Main 持有租约且无工具在飞时的默认用户可见状态文案。
	DefaultThinkingStatus = "思考中"
	// ReplyingStatus 是模型已开始向前端流式吐出正式正文时的状态文案。
	ReplyingStatus = "正在回复"
	// MultiToolStatus 是同轮存在两种及以上不同文案的工具并发执行时的汇总状态文案。
	MultiToolStatus = "正在执行多项操作"

	leaseValueSeparator = "\t"
	leaseTTL            = 30 * time.Second
	leaseRenewInterval  = 10 * time.Second
	recoveryInterval    = 5 * time.Second
)

// renewLeaseLua 仅在当前实例仍持有原租约前缀（<token>\t）时延长过期时间，防止覆盖新接管实例的租约。
const renewLeaseLua = `
local current = redis.call("GET", KEYS[1])
if current and string.sub(current, 1, #ARGV[1]) == ARGV[1] then
	return redis.call("PEXPIRE", KEYS[1], ARGV[2])
end
return 0
`

// setLeaseStatusLua 仅在当前实例仍持有原租约前缀时原地更新状态文案并保留剩余过期时间，避免失租约旧实例污染新实例状态。
const setLeaseStatusLua = `
local current = redis.call("GET", KEYS[1])
if current and string.sub(current, 1, #ARGV[1]) == ARGV[1] then
	local ttl = redis.call("PTTL", KEYS[1])
	if ttl > 0 then
		redis.call("SET", KEYS[1], ARGV[1] .. ARGV[2], "PX", ttl)
		return 1
	end
end
return 0
`

// releaseLeaseLua 仅删除当前实例自己持有的租约令牌，避免误删新实例刚抢到的租约。
const releaseLeaseLua = `
local current = redis.call("GET", KEYS[1])
if current and string.sub(current, 1, #ARGV[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`

// NotifyChat 向所有后端实例广播该用户的聊天状态已更新，唤醒持有其 WebSocket 的实例查表推送。
func NotifyChat(ctx context.Context, redisClient *redis.Client, userID uuid.UUID) error {
	return redisClient.Publish(ctx, ChatNotifyChannel, userID.String()).Err()
}

// leaseKey 生成单个用户 Main 执行租约的 Redis 键名。
func leaseKey(userID uuid.UUID) string {
	return "agent:lease:" + userID.String()
}

// ActiveStatus 检查指定用户的 Main 是否正被任一实例持有有效执行租约，并返回其当前的单维度状态文案。
// 滚动发布期间若读到旧实例写入的纯令牌值，默认回落为 DefaultThinkingStatus。
func (s *Service) ActiveStatus(ctx context.Context, userID uuid.UUID) (bool, string) {
	if s == nil || s.redisClient == nil {
		return false, ""
	}
	raw, err := s.redisClient.Get(ctx, leaseKey(userID)).Result()
	if err != nil {
		return false, ""
	}
	_, status, hasSeparator := strings.Cut(raw, leaseValueSeparator)
	if !hasSeparator || status == "" {
		return true, DefaultThinkingStatus
	}
	return true, status
}

// Service 聚合单实例运行 Main 所需的共享依赖，并负责并发槽位限制、优雅停机等待与定时兜底恢复。
type Service struct {
	runCtx       context.Context
	databasePool *pgxpool.Pool
	redisClient  *redis.Client
	modelClient  *http.Client
	storage      *storage.Store
	sandbox      *sandbox.Store
	services     *services.Store
	push         *push.Service
	slots        chan struct{}
	mutex        sync.Mutex
	stopping     bool
	running      sync.WaitGroup
}

// NewService 创建单实例 Agent 服务，并绑定进程级 runCtx 控制后台 Runner 的生命周期。
func NewService(runCtx context.Context, pool *pgxpool.Pool, redisClient *redis.Client, settings config.Config, serviceSettings *services.Store, objectStore *storage.Store, pushService *push.Service) *Service {
	capacity := int(settings.AgentCapacity)
	if capacity == 0 {
		capacity = max(1, int(pool.Config().MaxConns)-4)
	}
	return &Service{
		runCtx:       runCtx,
		databasePool: pool,
		redisClient:  redisClient,
		storage:      objectStore,
		sandbox:      sandbox.New(pool, redisClient, serviceSettings, objectStore, settings.Sandbox),
		services:     serviceSettings,
		push:         pushService,
		modelClient:  &http.Client{Timeout: modelRequestTimeout},
		slots:        make(chan struct{}, capacity),
	}
}

// Wake 在新输入或定时触发提交后直接起协程抢占 Redis 租约并执行；不绑定调用方请求上下文，避免客户端断连中断后台执行。
func (s *Service) Wake(_ context.Context, userID uuid.UUID) {
	s.tryStart(userID)
}

// Start 启动恢复持久待办并定期巡检兜底；收到停机上下文取消时立刻打断所有在飞 Main，待其释放租约后退出。
func (s *Service) Start(ctx context.Context) error {
	if err := s.recoverPending(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("recover pending agents: %w", err)
	}

	ticker := time.NewTicker(recoveryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			s.mutex.Lock()
			s.stopping = true
			s.mutex.Unlock()
			s.running.Wait()
			return nil
		case <-ticker.C:
			scanCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			err := s.recoverPending(scanCtx)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Error("periodic agent recovery failed", "error", err)
			}
		}
	}
}

// recoverPending 对照数据库恢复无活跃租约的 Main 待办与已到期的延迟热压缩，兜底停机交棒、进程崩溃、满槽与 Redis 重启。
func (s *Service) recoverPending(ctx context.Context) error {
	queries := database.New(s.databasePool)
	users, err := queries.ListMainWork(ctx)
	if err != nil {
		return err
	}
	dueCompactions, err := queries.ListDueHotCompactions(ctx)
	if err != nil {
		return err
	}
	seen := make(map[uuid.UUID]struct{}, len(users)+len(dueCompactions))
	for _, userID := range append(users, dueCompactions...) {
		if _, duplicated := seen[userID]; duplicated {
			continue
		}
		seen[userID] = struct{}{}
		exists, err := s.redisClient.Exists(ctx, leaseKey(userID)).Result()
		if err != nil {
			return err
		}
		if exists == 0 {
			s.tryStart(userID)
		}
	}
	return nil
}

// tryStart 在本机未停机且尚有并发槽位时，起一个后台协程去抢 Redis 租约并消费该用户的待办；
// 正常释放租约后复查数据库，若退出临界区内有新工作到达则原地再抢锁继续消费。
func (s *Service) tryStart(userID uuid.UUID) {
	if s.runCtx.Err() != nil {
		return
	}
	select {
	case s.slots <- struct{}{}:
	default:
		return
	}
	s.mutex.Lock()
	if s.stopping {
		s.mutex.Unlock()
		<-s.slots
		return
	}
	s.running.Add(1)
	s.mutex.Unlock()

	go func() {
		defer func() {
			<-s.slots
			s.running.Done()
		}()
		for s.runOnce(userID) && s.hasPendingWork(userID) {
		}
	}()
}

// runOnce 执行一轮完整的“抢 Redis 租约 → 校验 PG 待办并递增代数 → 运行 Runner → 释放租约”；
// 仅当正常跑完并释放自身租约时返回 true，通知外层复查退出临界区是否到达新工作。
func (s *Service) runOnce(userID uuid.UUID) bool {
	if s.runCtx.Err() != nil {
		return false
	}
	key := leaseKey(userID)
	leasePrefix := rand.Text() + leaseValueSeparator
	acquired, err := s.redisClient.SetNX(s.runCtx, key, leasePrefix+DefaultThinkingStatus, leaseTTL).Result()
	if err != nil {
		if s.runCtx.Err() == nil {
			slog.Error("acquire agent lease failed", "user_id", userID, "error", err)
		}
		return false
	}
	if !acquired {
		return false
	}

	var leaseEpoch int64
	var hasWork bool
	var hasDueHotCompact bool
	err = pgx.BeginFunc(s.runCtx, s.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(s.runCtx, userID); err != nil {
			return err
		}
		var err error
		hasWork, err = queries.HasMainWork(s.runCtx, userID)
		if err != nil {
			return err
		}
		if !hasWork {
			hasDueHotCompact, err = queries.HasDueHotCompaction(s.runCtx, userID)
			if err != nil || !hasDueHotCompact {
				return err
			}
		}
		leaseEpoch, err = queries.ClaimUserLeaseEpoch(s.runCtx, userID)
		return err
	})
	if err != nil || (!hasWork && !hasDueHotCompact) {
		if err != nil && s.runCtx.Err() == nil {
			slog.Error("claim user lease epoch failed", "user_id", userID, "error", err)
		}
		s.releaseKeyLease(userID, key, leasePrefix)
		return err == nil && s.runCtx.Err() == nil
	}

	runnerCtx, cancelRunner := context.WithCancelCause(s.runCtx)
	runner := &Runner{
		databasePool: s.databasePool,
		redisClient:  s.redisClient,
		modelClient:  s.modelClient,
		storage:      s.storage,
		sandbox:      s.sandbox,
		services:     s.services,
		push:         s.push,
		userID:       userID,
		leaseEpoch:   leaseEpoch,
		leasePrefix:  leasePrefix,
	}

	renewCtx, stopRenew := context.WithCancel(runnerCtx)
	renewDone := make(chan struct{})
	go func() {
		defer close(renewDone)
		s.keepKeyLeaseAlive(renewCtx, key, leasePrefix, cancelRunner)
	}()

	var runErr error
	if hasWork {
		runner.notifyChat()
		runErr = runner.run(runnerCtx)
	} else {
		runErr = runner.runDueHotCompaction(runnerCtx)
	}
	stopRenew()
	<-renewDone
	cancelRunner(nil)

	s.releaseKeyLease(userID, key, leasePrefix)
	runner.notifyChat()

	lostLease := errors.Is(runErr, errLostLease) || errors.Is(context.Cause(runnerCtx), errLostLease)
	if runErr != nil && s.runCtx.Err() == nil && !lostLease {
		slog.Error("agent run stopped", "user_id", userID, "error", runErr)
	}
	return runErr == nil && !lostLease && s.runCtx.Err() == nil
}

// keepKeyLeaseAlive 在 Runner 运行期间定时续期 Redis 租约；租约被取代或超期无法续上时立即中止本机执行。
func (s *Service) keepKeyLeaseAlive(ctx context.Context, key, leasePrefix string, cancelRunner context.CancelCauseFunc) {
	ticker := time.NewTicker(leaseRenewInterval)
	defer ticker.Stop()
	lastRenewed := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			renewed, err := s.redisClient.Eval(ctx, renewLeaseLua, []string{key}, leasePrefix, leaseTTL.Milliseconds()).Int64()
			if err != nil {
				if ctx.Err() == nil && time.Since(lastRenewed) >= leaseTTL {
					cancelRunner(errLostLease)
					return
				}
				continue
			}
			if renewed == 0 {
				cancelRunner(errLostLease)
				return
			}
			lastRenewed = time.Now()
		}
	}
}

// releaseKeyLease 使用独立短超时释放当前实例持有的 Redis 租约，保证停机信号到达后也能立刻让位给存活实例。
func (s *Service) releaseKeyLease(userID uuid.UUID, key, leasePrefix string) {
	cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.redisClient.Eval(cleanup, releaseLeaseLua, []string{key}, leasePrefix).Err(); err != nil {
		slog.Error("release agent lease failed", "user_id", userID, "lease_key", key, "error", err)
	}
}

// hasPendingWork 在释放 Main 租约后复查数据库持久待办与到期热压缩，判断退出临界区内是否已有新工作到达。
func (s *Service) hasPendingWork(userID uuid.UUID) bool {
	checkCtx, cancel := context.WithTimeout(s.runCtx, 3*time.Second)
	defer cancel()
	queries := database.New(s.databasePool)
	hasWork, err := queries.HasMainWork(checkCtx, userID)
	if err != nil {
		if s.runCtx.Err() == nil {
			slog.Error("recheck Main work after release failed", "user_id", userID, "error", err)
		}
		return false
	}
	if hasWork {
		return true
	}
	hasDueHotCompact, err := queries.HasDueHotCompaction(checkCtx, userID)
	if err != nil {
		if s.runCtx.Err() == nil {
			slog.Error("recheck due hot compaction after release failed", "user_id", userID, "error", err)
		}
		return false
	}
	return hasDueHotCompact
}
