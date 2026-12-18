// 本文件跨后端实例对等调度 Main：收到唤醒时由当前实例直接抢占 Redis 临时租约执行，PostgreSQL 保存全部持久状态并由周期巡检兜底。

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

// Manager 在对等实例内管理 Main 的并发名额池与本机活跃执行循环。
// active 以用户为键记录本机在飞循环，值为 true 表示运行期间本机又收到过新唤醒，退出前须复查以免错过同机临界区新输入。
type Manager struct {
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
	active       map[uuid.UUID]bool
	stopping     bool
	running      sync.WaitGroup
}

// NewManager 创建对等实例内的调度器，并绑定进程级 runCtx 用于控制异步启动的 Runner 生命周期。
func NewManager(runCtx context.Context, pool *pgxpool.Pool, redisClient *redis.Client, settings config.Config, serviceSettings *services.Store, objectStore *storage.Store, pushService *push.Service) *Manager {
	capacity := int(settings.AgentCapacity)
	if capacity == 0 {
		capacity = max(1, int(pool.Config().MaxConns)-4)
	}
	return &Manager{
		runCtx:       runCtx,
		databasePool: pool,
		redisClient:  redisClient,
		storage:      objectStore,
		sandbox:      sandbox.New(pool, redisClient, serviceSettings, objectStore, settings.Sandbox),
		services:     serviceSettings,
		push:         pushService,
		modelClient:  &http.Client{Timeout: modelRequestTimeout},
		slots:        make(chan struct{}, capacity),
		active:       map[uuid.UUID]bool{},
	}
}

// Wake 在新输入或定时触发提交后尝试在本机直接抢占租约并启动 Runner；不绑定调用方请求上下文，避免客户端断连中断后台执行。
func (m *Manager) Wake(_ context.Context, userID uuid.UUID) {
	m.tryStart(userID)
}

// Start 启动恢复持久待办并定期巡检兜底；收到停机上下文取消时立刻打断所有在飞 Main，待其释放租约后退出。
func (m *Manager) Start(ctx context.Context) error {
	if err := m.recoverPending(ctx); err != nil {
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
			m.mutex.Lock()
			m.stopping = true
			m.mutex.Unlock()
			m.running.Wait()
			return nil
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

// recoverPending 对照数据库恢复无活跃租约的 Main 待办与已到期的延迟热压缩，兜底停机交棒、进程崩溃、满槽与 Redis 重启。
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
		_, runningLocally := m.active[userID]
		m.mutex.Unlock()
		if runningLocally {
			continue
		}
		exists, err := m.redisClient.Exists(ctx, leaseKey(userID)).Result()
		if err != nil {
			return err
		}
		if exists == 0 {
			m.tryStart(userID)
		}
	}
	return nil
}

// tryStart 在本机未停机、未运行该用户且尚有并发槽位时，启动一个后台协程直接抢锁执行。
// 若该用户正在本机运行，仅置脏标记让原协程在退出临界区复查，避免多余占槽与重复抢锁。
func (m *Manager) tryStart(userID uuid.UUID) {
	if m.runCtx.Err() != nil {
		return
	}
	m.mutex.Lock()
	if m.stopping {
		m.mutex.Unlock()
		return
	}
	if _, exists := m.active[userID]; exists {
		m.active[userID] = true
		m.mutex.Unlock()
		return
	}
	select {
	case m.slots <- struct{}{}:
	default:
		m.mutex.Unlock()
		return
	}
	m.active[userID] = false
	m.running.Add(1)
	m.mutex.Unlock()

	go func() {
		defer func() {
			m.mutex.Lock()
			delete(m.active, userID)
			m.mutex.Unlock()
			<-m.slots
			m.running.Done()
		}()
		m.runUserLoop(userID)
	}()
}

// runUserLoop 持有一个本机并发槽位循环尝试抢锁并消费该用户的全部待办：
// 正常释放租约后复查本机脏标记与数据库持久待办，有新活则原地再抢锁继续消费，彻底堵住退出临界区竞态。
func (m *Manager) runUserLoop(userID uuid.UUID) {
	for {
		if !m.runOnce(userID) {
			return
		}
		// 先清本机脏标记再查数据库，确保查库期间新到达的同机 Wake 会重新把脏标记置为 true。
		m.mutex.Lock()
		dirty := m.active[userID]
		m.active[userID] = false
		stopping := m.stopping
		m.mutex.Unlock()
		if stopping || m.runCtx.Err() != nil {
			return
		}
		if dirty || m.hasPendingWork(userID) {
			continue
		}
		// 退出前在锁内再次确认查库窗口内未到达新唤醒，无新唤醒则原子移除活跃记录后结束。
		m.mutex.Lock()
		if m.active[userID] && !m.stopping && m.runCtx.Err() == nil {
			m.active[userID] = false
			m.mutex.Unlock()
			continue
		}
		delete(m.active, userID)
		m.mutex.Unlock()
		return
	}
}

// runOnce 执行一轮完整的“抢 Redis 租约 → 校验 PG 待办并递增代数 → 运行 Runner → 释放租约”；
// 仅当正常跑完并释放自身租约时返回 true，通知外层复查退出临界区是否到达新工作。
func (m *Manager) runOnce(userID uuid.UUID) bool {
	if m.runCtx.Err() != nil {
		return false
	}
	key := leaseKey(userID)
	leasePrefix := rand.Text() + leaseValueSeparator
	acquired, err := m.redisClient.SetNX(m.runCtx, key, leasePrefix+DefaultThinkingStatus, leaseTTL).Result()
	if err != nil {
		if m.runCtx.Err() == nil {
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
	err = pgx.BeginFunc(m.runCtx, m.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(m.runCtx, userID); err != nil {
			return err
		}
		var err error
		hasWork, err = queries.HasMainWork(m.runCtx, userID)
		if err != nil {
			return err
		}
		if !hasWork {
			hasDueHotCompact, err = queries.HasDueHotCompaction(m.runCtx, userID)
			if err != nil || !hasDueHotCompact {
				return err
			}
		}
		leaseEpoch, err = queries.ClaimUserLeaseEpoch(m.runCtx, userID)
		return err
	})
	if err != nil || (!hasWork && !hasDueHotCompact) {
		if err != nil && m.runCtx.Err() == nil {
			slog.Error("claim user lease epoch failed", "user_id", userID, "error", err)
		}
		m.releaseKeyLease(userID, key, leasePrefix)
		return err == nil && m.runCtx.Err() == nil
	}

	runnerCtx, cancelRunner := context.WithCancelCause(m.runCtx)
	runner := &Runner{
		manager:      m,
		databasePool: m.databasePool,
		redisClient:  m.redisClient,
		modelClient:  m.modelClient,
		storage:      m.storage,
		sandbox:      m.sandbox,
		services:     m.services,
		userID:       userID,
		leaseEpoch:   leaseEpoch,
		leasePrefix:  leasePrefix,
	}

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

	m.releaseKeyLease(userID, key, leasePrefix)
	runner.notifyChat()

	lostLease := errors.Is(runErr, errLostLease) || errors.Is(context.Cause(runnerCtx), errLostLease)
	if runErr != nil && m.runCtx.Err() == nil && !lostLease {
		slog.Error("agent run stopped", "user_id", userID, "error", runErr)
	}
	return runErr == nil && !lostLease && m.runCtx.Err() == nil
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

// hasPendingWork 在释放 Main 租约后复查数据库持久待办与到期热压缩，判断退出临界区内是否已有新工作到达。
func (m *Manager) hasPendingWork(userID uuid.UUID) bool {
	checkCtx, cancel := context.WithTimeout(m.runCtx, 3*time.Second)
	defer cancel()
	queries := database.New(m.databasePool)
	hasWork, err := queries.HasMainWork(checkCtx, userID)
	if err != nil {
		if m.runCtx.Err() == nil {
			slog.Error("recheck Main work after release failed", "user_id", userID, "error", err)
		}
		return false
	}
	if hasWork {
		return true
	}
	hasDueHotCompact, err := queries.HasDueHotCompaction(checkCtx, userID)
	if err != nil {
		if m.runCtx.Err() == nil {
			slog.Error("recheck due hot compaction after release failed", "user_id", userID, "error", err)
		}
		return false
	}
	return hasDueHotCompact
}
