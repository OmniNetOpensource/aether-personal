// 本文件跨后端实例对等调度 Main：Redis 传递去重唤醒队列与临时租约，PostgreSQL 保存全部持久状态。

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

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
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

	agentWakeQueueKey   = "agent:wake_queue"
	leaseValueSeparator = "\t"
	leaseTTL            = 30 * time.Second
	leaseRenewInterval  = 10 * time.Second
	recoveryInterval    = 5 * time.Second
)

// enqueueWakeLua 在队列中尚无该标识时追加到队尾，避免高频输入或双实例补偿扫描重复入队。
const enqueueWakeLua = `
if redis.call("LPOS", KEYS[1], ARGV[1]) == false then
	return redis.call("RPUSH", KEYS[1], ARGV[1])
end
return 0
`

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
func (m *Manager) ActiveStatus(ctx context.Context, userID uuid.UUID) (bool, string) {
	if m == nil || m.redisClient == nil {
		return false, ""
	}
	raw, err := m.redisClient.Get(ctx, leaseKey(userID)).Result()
	if err != nil {
		return false, ""
	}
	_, status, hasSeparator := strings.Cut(raw, leaseValueSeparator)
	if !hasSeparator || status == "" {
		return true, DefaultThinkingStatus
	}
	return true, status
}

// Manager 在对等实例内管理 Main 的并发名额池以及本机活跃的 Runner。
type Manager struct {
	databasePool *pgxpool.Pool
	redisClient  *redis.Client
	modelClient  *http.Client
	toolDeps     tools.Dependencies
	services     *services.Store
	push         *push.Service
	slots        chan struct{}
	mutex        sync.Mutex
	runners      map[uuid.UUID]*Runner
	running      sync.WaitGroup
}

// NewManager 创建对等实例内的调度器。
func NewManager(pool *pgxpool.Pool, redisClient *redis.Client, settings config.Config, serviceSettings *services.Store, objectStore *storage.Store, pushService *push.Service) *Manager {
	capacity := int(settings.AgentCapacity)
	if capacity == 0 {
		capacity = max(1, int(pool.Config().MaxConns)-4)
	}
	notifyChat := func(ctx context.Context, userID uuid.UUID) {
		notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := NotifyChat(notifyCtx, redisClient, userID); err != nil {
			slog.Error("notify chat failed", "user_id", userID, "error", err)
		}
	}
	var notifyPush func(userID uuid.UUID, payload push.Payload)
	if pushService != nil {
		notifyPush = pushService.SendAsync
	}
	return &Manager{
		databasePool: pool,
		redisClient:  redisClient,
		services:     serviceSettings,
		push:         pushService,
		modelClient:  &http.Client{Timeout: modelRequestTimeout},
		toolDeps: tools.Dependencies{
			DatabasePool: pool,
			Services:     serviceSettings,
			Storage:      objectStore,
			HTTPClient:   &http.Client{Timeout: 120 * time.Second},
			Sandbox:      sandbox.New(pool, redisClient, serviceSettings, objectStore, settings.Sandbox),
			NotifyChat:   notifyChat,
			NotifyPush:   notifyPush,
		},
		slots:   make(chan struct{}, capacity),
		runners: map[uuid.UUID]*Runner{},
	}
}

// Wake 在新输入或定时触发提交后将用户推入去重唤醒队列；使用独立超时避免客户端断线截断信号。
func (m *Manager) Wake(ctx context.Context, userID uuid.UUID) {
	wakeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := m.enqueueWake(wakeCtx, userID); err != nil {
		slog.Error("publish agent wake signal failed", "user_id", userID, "error", err)
	}
}

// Start 启动恢复持久待办并并行运行周期补偿与 Main 队列消费；
// 收到停机上下文取消时立刻打断所有在飞 Main，待其释放租约并重入队交棒后退出。
func (m *Manager) Start(ctx context.Context) error {
	if err := m.recoverPending(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("recover pending agents: %w", err)
	}

	var workers sync.WaitGroup
	workers.Go(func() { m.periodicRecovery(ctx) })

	for {
		select {
		case <-ctx.Done():
			m.running.Wait()
			workers.Wait()
			return nil
		case m.slots <- struct{}{}:
		}

		popped, err := m.redisClient.BLPop(ctx, 5*time.Second, agentWakeQueueKey).Result()
		if err != nil {
			<-m.slots
			if errors.Is(err, redis.Nil) || ctx.Err() != nil {
				continue
			}
			slog.Error("pop agent wake queue failed", "error", err)
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
			continue
		}
		userID, err := uuid.Parse(popped[1])
		if err != nil {
			<-m.slots
			continue
		}
		m.tryStartRunner(ctx, userID)
	}
}

// periodicRecovery 定期扫描数据库持久待办，兜底 Redis 重启清空或瞬时网络抖动导致的唤醒遗漏。
func (m *Manager) periodicRecovery(ctx context.Context) {
	ticker := time.NewTicker(recoveryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			scanCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			err := m.recoverPending(scanCtx)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Error("periodic agent recovery failed", "error", err)
			}
		}
	}
}

// recoverPending 对照数据库恢复无活跃租约的 Main 待办与已到期的延迟热压缩。
func (m *Manager) recoverPending(ctx context.Context) error {
	queries := database.New(m.databasePool)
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
		m.mutex.Lock()
		runner := m.runners[userID]
		m.mutex.Unlock()
		if runner != nil {
			continue
		}
		exists, err := m.redisClient.Exists(ctx, leaseKey(userID)).Result()
		if err != nil {
			return err
		}
		if exists == 0 {
			if err := m.enqueueWake(ctx, userID); err != nil {
				return err
			}
		}
	}
	return nil
}

// enqueueWake 将待处理 Main 用户去重推入 Redis 唤醒列表。
func (m *Manager) enqueueWake(ctx context.Context, userID uuid.UUID) error {
	return m.redisClient.Eval(ctx, enqueueWakeLua, []string{agentWakeQueueKey}, userID.String()).Err()
}

// tryStartRunner 为已占用本机并发槽位的 Main 用户抢占 Redis 租约并递增数据库代数，成功后启动独占 Runner 与租约续期协程。
// 若抢占期间进程开始停机，立即将用户放回唤醒队列供存活实例接手。
func (m *Manager) tryStartRunner(ctx context.Context, userID uuid.UUID) {
	if ctx.Err() != nil {
		m.requeueIfHasWork(userID)
		<-m.slots
		return
	}
	key := leaseKey(userID)
	leasePrefix := rand.Text() + leaseValueSeparator
	acquired, err := m.redisClient.SetNX(ctx, key, leasePrefix+DefaultThinkingStatus, leaseTTL).Result()
	if err != nil {
		if ctx.Err() != nil {
			m.requeueIfHasWork(userID)
		} else {
			slog.Error("acquire agent lease failed", "user_id", userID, "error", err)
		}
		<-m.slots
		return
	}
	if !acquired {
		<-m.slots
		return
	}

	var leaseEpoch int64
	var hasWork bool
	var hasDueHotCompact bool
	err = pgx.BeginFunc(ctx, m.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		var err error
		hasWork, err = queries.HasMainWork(ctx, userID)
		if err != nil {
			return err
		}
		if !hasWork {
			hasDueHotCompact, err = queries.HasDueHotCompaction(ctx, userID)
			if err != nil || !hasDueHotCompact {
				return err
			}
		}
		leaseEpoch, err = queries.ClaimUserLeaseEpoch(ctx, userID)
		return err
	})
	if err != nil || (!hasWork && !hasDueHotCompact) {
		if err != nil && ctx.Err() == nil {
			slog.Error("claim user lease epoch failed", "user_id", userID, "error", err)
		}
		m.releaseKeyLease(userID, key, leasePrefix)
		if err == nil || ctx.Err() != nil {
			m.requeueIfHasWork(userID)
		}
		<-m.slots
		return
	}

	runnerCtx, cancelRunner := context.WithCancelCause(ctx)
	runner := &Runner{
		manager:      m,
		databasePool: m.databasePool,
		redisClient:  m.redisClient,
		modelClient:  m.modelClient,
		toolDeps:     m.toolDeps,
		services:     m.services,
		userID:       userID,
		leaseEpoch:   leaseEpoch,
		leasePrefix:  leasePrefix,
	}
	m.mutex.Lock()
	m.runners[userID] = runner
	m.mutex.Unlock()
	m.running.Add(1)

	go func() {
		defer func() {
			<-m.slots
			m.running.Done()
		}()
		renewCtx, stopRenew := context.WithCancel(runnerCtx)
		renewDone := make(chan struct{})
		go func() {
			defer close(renewDone)
			m.keepKeyLeaseAlive(renewCtx, key, leasePrefix, cancelRunner)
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

		m.mutex.Lock()
		delete(m.runners, userID)
		m.mutex.Unlock()
		m.releaseKeyLease(userID, key, leasePrefix)

		runner.notifyChat()

		lostLease := errors.Is(runErr, errLostLease) || errors.Is(context.Cause(runnerCtx), errLostLease)
		if !lostLease {
			m.requeueIfHasWork(userID)
		}
		if runErr != nil && ctx.Err() == nil && !lostLease {
			slog.Error("agent run stopped", "user_id", userID, "error", runErr)
		}
	}()
}

// keepKeyLeaseAlive 在 Runner 运行期间定时续期 Redis 租约；租约被取代或超期无法续上时立即中止本机执行。
func (m *Manager) keepKeyLeaseAlive(ctx context.Context, key, leasePrefix string, cancelRunner context.CancelCauseFunc) {
	ticker := time.NewTicker(leaseRenewInterval)
	defer ticker.Stop()
	lastRenewed := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			renewed, err := m.redisClient.Eval(ctx, renewLeaseLua, []string{key}, leasePrefix, leaseTTL.Milliseconds()).Int64()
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
func (m *Manager) releaseKeyLease(userID uuid.UUID, key, leasePrefix string) {
	cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := m.redisClient.Eval(cleanup, releaseLeaseLua, []string{key}, leasePrefix).Err(); err != nil {
		slog.Error("release agent lease failed", "user_id", userID, "lease_key", key, "error", err)
	}
}

// requeueIfHasWork 在释放 Main 租约后复查数据库持久待办与到期热压缩：有未完工作（含停机打断或退出临界区到达的新输入）时立即重新入队。
func (m *Manager) requeueIfHasWork(userID uuid.UUID) {
	cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	queries := database.New(m.databasePool)
	hasWork, err := queries.HasMainWork(cleanup, userID)
	if err != nil {
		slog.Error("recheck Main work after release failed", "user_id", userID, "error", err)
		return
	}
	if !hasWork {
		hasWork, err = queries.HasDueHotCompaction(cleanup, userID)
		if err != nil {
			slog.Error("recheck due hot compaction after release failed", "user_id", userID, "error", err)
			return
		}
	}
	if hasWork {
		if err := m.enqueueWake(cleanup, userID); err != nil {
			slog.Error("requeue pending user failed", "user_id", userID, "error", err)
		}
	}
}
