// 本文件提供对等后端实例的 Main 执行器：收到唤醒时直接起协程抢占 Redis 租约并拉起 Runner，PostgreSQL 保存全部持久状态并由周期巡检兜底。

package agent

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	mathrand "math/rand/v2"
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
	recoveryJitter      = time.Second
	// gracefulStopTimeout 是收到停机信号后等待在飞 step 收尾并落库的硬上限，必须留足余量小于 Docker 的 stop_grace_period。
	gracefulStopTimeout = 60 * time.Second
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
func (e *Executor) ActiveStatus(ctx context.Context, userID uuid.UUID) (bool, string) {
	if e == nil || e.redisClient == nil {
		return false, ""
	}
	raw, err := e.redisClient.Get(ctx, leaseKey(userID)).Result()
	if err != nil {
		return false, ""
	}
	_, status, hasSeparator := strings.Cut(raw, leaseValueSeparator)
	if !hasSeparator || status == "" {
		return true, DefaultThinkingStatus
	}
	return true, status
}

// Executor 聚合单实例运行 Main 所需的共享依赖，并负责并发槽位限制、优雅停机等待与定时兜底恢复。
// drainCtx 收到停机信号后立刻取消以拒接新活并通知在飞 Runner 跑完当前 step 即停；hardCtx 延迟至 gracefulStopTimeout 后才取消，保护收尾落库与租约续期。
type Executor struct {
	drainCtx     context.Context
	hardCtx      context.Context
	cancelHard   context.CancelFunc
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

// NewExecutor 创建单实例 Agent 执行器，并绑定进程级 drainCtx 控制软停机收尾。
func NewExecutor(drainCtx context.Context, pool *pgxpool.Pool, redisClient *redis.Client, settings config.Config, serviceSettings *services.Store, objectStore *storage.Store, pushService *push.Service) *Executor {
	capacity := int(settings.AgentCapacity)
	if capacity == 0 {
		capacity = max(1, int(pool.Config().MaxConns)-4)
	}
	hardCtx, cancelHard := context.WithCancel(context.Background())
	return &Executor{
		drainCtx:     drainCtx,
		hardCtx:      hardCtx,
		cancelHard:   cancelHard,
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

// Wake 在新输入或定时触发提交后直接起协程抢占 Redis 租约并执行；停机排空期间静默忽略，仅由 HTTP 层落库待健康实例接手。
func (e *Executor) Wake(_ context.Context, userID uuid.UUID) {
	e.tryStart(userID)
}

// Start 启动恢复持久待办并定期巡检兜底；收到停机信号后停止接新活，最多等待 gracefulStopTimeout 让在飞 step 完成落库并释放租约后再退出。
func (e *Executor) Start(ctx context.Context) error {
	defer e.cancelHard()
	if err := e.recoverPending(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("recover pending agents: %w", err)
	}

	// 每次巡检在 [4s, 6s) 之间加入随机抖动，错开多实例扫库节拍，减少同毫秒撞锁。
	nextRecoveryDelay := func() time.Duration {
		return recoveryInterval - recoveryJitter + mathrand.N(2*recoveryJitter)
	}
	timer := time.NewTimer(nextRecoveryDelay())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			e.mutex.Lock()
			e.stopping = true
			e.mutex.Unlock()
			hardStopTimer := time.AfterFunc(gracefulStopTimeout, e.cancelHard)
			e.running.Wait()
			hardStopTimer.Stop()
			return nil
		case <-timer.C:
			scanCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			err := e.recoverPending(scanCtx)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Error("periodic agent recovery failed", "error", err)
			}
			timer.Reset(nextRecoveryDelay())
		}
	}
}

// recoverPending 对照数据库批量排查无活跃租约的 Main 待办，并打散限量认领，避免多实例惊群撞锁与单机吞活。
func (e *Executor) recoverPending(ctx context.Context) error {
	freeSlots := cap(e.slots) - len(e.slots)
	if freeSlots <= 0 {
		return nil
	}
	users, err := database.New(e.databasePool).ListPendingUsers(ctx)
	if err != nil || len(users) == 0 {
		return err
	}
	keys := make([]string, len(users))
	for i, userID := range users {
		keys[i] = leaseKey(userID)
	}
	leases, err := e.redisClient.MGet(ctx, keys...).Result()
	if err != nil {
		return err
	}
	unclaimed := make([]uuid.UUID, 0, len(users))
	for i, lease := range leases {
		if lease == nil {
			unclaimed = append(unclaimed, users[i])
		}
	}
	if len(unclaimed) == 0 {
		return nil
	}
	mathrand.Shuffle(len(unclaimed), func(i, j int) {
		unclaimed[i], unclaimed[j] = unclaimed[j], unclaimed[i]
	})
	claimLimit := min(len(unclaimed), max(1, freeSlots/2))
	for _, userID := range unclaimed[:claimLimit] {
		e.tryStart(userID)
	}
	return nil
}

// tryStart 在本机未停机且尚有并发槽位时，起一个后台协程去抢 Redis 租约并消费该用户的待办；
// 正常释放租约后复查数据库，若退出临界区内有新工作到达则原地再抢锁继续消费。
func (e *Executor) tryStart(userID uuid.UUID) {
	if e.drainCtx.Err() != nil {
		return
	}
	select {
	case e.slots <- struct{}{}:
	default:
		return
	}
	e.mutex.Lock()
	if e.stopping {
		e.mutex.Unlock()
		<-e.slots
		return
	}
	e.running.Add(1)
	e.mutex.Unlock()

	go func() {
		defer func() {
			<-e.slots
			e.running.Done()
		}()
		for e.runOnce(userID) && e.hasPendingWork(userID) {
		}
	}()
}

// runOnce 执行一轮完整的“抢 Redis 租约 → 校验 PG 待办并递增代数 → 运行 Runner → 释放租约”；
// 仅当正常跑完、释放自身租约且本机未进入停机排空时返回 true，通知外层复查退出临界区是否到达新工作。
func (e *Executor) runOnce(userID uuid.UUID) bool {
	if e.drainCtx.Err() != nil {
		return false
	}
	key := leaseKey(userID)
	leasePrefix := rand.Text() + leaseValueSeparator
	acquired, err := e.redisClient.SetNX(e.drainCtx, key, leasePrefix+DefaultThinkingStatus, leaseTTL).Result()
	if err != nil {
		if e.drainCtx.Err() == nil {
			slog.Error("acquire agent lease failed", "user_id", userID, "error", err)
		}
		return false
	}
	if !acquired {
		return false
	}

	var leaseEpoch int64
	var hasWork bool
	err = pgx.BeginFunc(e.drainCtx, e.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(e.drainCtx, userID); err != nil {
			return err
		}
		var err error
		hasWork, err = queries.HasPendingWork(e.drainCtx, userID)
		if err != nil || !hasWork {
			return err
		}
		leaseEpoch, err = queries.ClaimUserLeaseEpoch(e.drainCtx, userID)
		return err
	})
	if err != nil || !hasWork {
		if err != nil && e.drainCtx.Err() == nil {
			slog.Error("claim user lease epoch failed", "user_id", userID, "error", err)
		}
		e.releaseKeyLease(userID, key, leasePrefix)
		return err == nil && e.drainCtx.Err() == nil
	}

	// Runner 与续期协程绑定 hardCtx，确保软停机期间当前 step 能继续续锁并完成落库，直到硬超时才强断。
	runnerCtx, cancelRunner := context.WithCancelCause(e.hardCtx)
	runner := &Runner{
		drainCtx:     e.drainCtx,
		databasePool: e.databasePool,
		redisClient:  e.redisClient,
		modelClient:  e.modelClient,
		storage:      e.storage,
		sandbox:      e.sandbox,
		services:     e.services,
		push:         e.push,
		userID:       userID,
		leaseEpoch:   leaseEpoch,
		leasePrefix:  leasePrefix,
	}

	renewCtx, stopRenew := context.WithCancel(runnerCtx)
	renewDone := make(chan struct{})
	go func() {
		defer close(renewDone)
		e.keepKeyLeaseAlive(renewCtx, key, leasePrefix, cancelRunner)
	}()

	runner.notifyChat()
	runErr := runner.run(runnerCtx)
	stopRenew()
	<-renewDone
	cancelRunner(nil)

	e.releaseKeyLease(userID, key, leasePrefix)
	runner.notifyChat()

	lostLease := errors.Is(runErr, errLostLease) || errors.Is(context.Cause(runnerCtx), errLostLease)
	if runErr != nil && e.hardCtx.Err() == nil && !lostLease {
		slog.Error("agent run stopped", "user_id", userID, "error", runErr)
	}
	return runErr == nil && !lostLease && e.drainCtx.Err() == nil
}

// keepKeyLeaseAlive 在 Runner 运行期间定时续期 Redis 租约；租约被取代或超期无法续上时立即中止本机执行。
func (e *Executor) keepKeyLeaseAlive(ctx context.Context, key, leasePrefix string, cancelRunner context.CancelCauseFunc) {
	ticker := time.NewTicker(leaseRenewInterval)
	defer ticker.Stop()
	lastRenewed := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			renewed, err := e.redisClient.Eval(ctx, renewLeaseLua, []string{key}, leasePrefix, leaseTTL.Milliseconds()).Int64()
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
func (e *Executor) releaseKeyLease(userID uuid.UUID, key, leasePrefix string) {
	cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := e.redisClient.Eval(cleanup, releaseLeaseLua, []string{key}, leasePrefix).Err(); err != nil {
		slog.Error("release agent lease failed", "user_id", userID, "lease_key", key, "error", err)
	}
}

// hasPendingWork 在释放 Main 租约后复查数据库持久待办，判断退出临界区内是否已有新工作到达。
func (e *Executor) hasPendingWork(userID uuid.UUID) bool {
	checkCtx, cancel := context.WithTimeout(e.drainCtx, 3*time.Second)
	defer cancel()
	hasWork, err := database.New(e.databasePool).HasPendingWork(checkCtx, userID)
	if err != nil {
		if e.drainCtx.Err() == nil {
			slog.Error("recheck Main work after release failed", "user_id", userID, "error", err)
		}
		return false
	}
	return hasWork
}
