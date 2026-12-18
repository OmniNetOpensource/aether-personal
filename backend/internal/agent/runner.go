// 本文件是 Main 的 agent loop 主体：每一轮依次走请求前、请求、请求后三个阶段，主体自己只判断还有没有活。
// 三个阶段分别在 before_request.go、request.go、after_request.go，阶段之间只通过 modelRequest 与 chatResponse 交接。

package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// 模型单次 HTTP 请求与包含全部重试的调用共用十分钟上限，联网工具另用自己的客户端。
const modelRequestTimeout = 10 * time.Minute

// errModelRetryTimeout 区分模型调用预算耗尽与进程退出等外部中断。
var errModelRetryTimeout = errors.New("model request and retries exceeded 10 minute budget")

// errLostLease 表示当前 Agent 的执行租约已被新实例接管或已被取消，本 Runner 应立即静默停止且不记为运行失败。
var errLostLease = errors.New("agent execution lease was superseded")

// Runner 是单个用户 Main 在本进程内的一次执行者：每次写库校验 leaseEpoch、写状态校验 leasePrefix 防止跨实例覆盖。
type Runner struct {
	drainCtx     context.Context
	databasePool *pgxpool.Pool
	redisClient  *redis.Client
	modelClient  *http.Client
	storage      *storage.Store
	sandbox      *sandbox.Store
	services     *services.Store
	push         *push.Service
	userID       uuid.UUID
	leaseEpoch   int64
	leasePrefix  string
}

// isDraining 判断本实例是否已收到停机排空信号：为真时当前 step 跑完即停，不再开启下一步或重试。
func (r *Runner) isDraining() bool {
	return r.drainCtx != nil && r.drainCtx.Err() != nil
}

// drainDone 返回软停机信号通道，用于打断重试退避等待。
func (r *Runner) drainDone() <-chan struct{} {
	if r.drainCtx == nil {
		return nil
	}
	return r.drainCtx.Done()
}

// lockAndVerifyLease 获取用户消息事务锁并核对 main_lease_epoch 未被新实例递增取代。
func (r *Runner) lockAndVerifyLease(ctx context.Context, queries *database.Queries) error {
	if err := queries.LockUserMessages(ctx, r.userID); err != nil {
		return err
	}
	epoch, err := queries.GetUserLeaseEpoch(ctx, r.userID)
	if err != nil {
		return err
	}
	if epoch != r.leaseEpoch {
		return errLostLease
	}
	return nil
}

// hasWork 判断当前用户的 Main 是否还有待处理工作。
func (r *Runner) hasWork(ctx context.Context) (bool, error) {
	return database.New(r.databasePool).HasPendingWork(ctx, r.userID)
}

// notifyChat 使用独立短超时向 Redis 广播聊天状态更新，唤醒持有该用户 WebSocket 的实例查表推送。
func (r *Runner) notifyChat() {
	notifyCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := NotifyChat(notifyCtx, r.redisClient, r.userID); err != nil {
		slog.Error("notify agent activity failed", "user_id", r.userID, "error", err)
	}
}

// setStatus 在当前租约前缀校验下原地更新用户当前状态文案，写入生效后立即广播聊天刷新。
func (r *Runner) setStatus(status string) {
	if r.redisClient == nil || r.leasePrefix == "" {
		return
	}
	updateCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	updated, err := r.redisClient.Eval(updateCtx, setLeaseStatusLua, []string{leaseKey(r.userID)}, r.leasePrefix, status).Int64()
	if err != nil {
		slog.Error("update agent status failed", "user_id", r.userID, "status", status, "error", err)
		return
	}
	if updated > 0 {
		r.notifyChat()
	}
}

// errNewInput 表示发请求前占位时发现更新的输入，应重新组装上下文。
var errNewInput = errors.New("superseded by new input")

// modelRetry 是同一次回复跨轮共享的重试与兜底状态：十分钟预算从第一次尝试开始计时，覆盖上下文准备、请求与退避；
// 主模型重试耗尽或遇到 402 额度不足时仅在当前这一步切换到 backupModel，回复成功或被新输入取代后清零。
type modelRetry struct {
	budget      context.Context
	cancel      context.CancelFunc
	retries     int
	usingBackup bool
	mainModel   string
	backupModel string
}

// reset 结束这次回复的预算，下一轮开始时重新计时。
func (retry *modelRetry) reset() {
	retry.cancel()
	*retry = modelRetry{}
}

// roundEnd 是请求后阶段对本轮结局的处理结果，循环主体据此决定下一步。
type roundEnd int

const (
	// roundDone 表示本轮已完成（回复已保存，或被新输入取代），按消息尾部判断还有没有活。
	roundDone roundEnd = iota
	// roundRetry 表示临时故障的退避已结束，原样再走一轮，不重新判断有没有活。
	roundRetry
	// roundStop 表示已完成交付、失败已收尾或进程正在退出，结束本次运行。
	roundStop
)

// run 是 agent loop：一轮轮执行三个阶段，直到当前 Agent 没有活、租约失效或进程收到停机取消信号。
// 每一步的结果都先落库，下一轮再从数据库读，所以进程中断或重启交棒后从任何一步都能接着走。
// Main 启动与结束时的聊天通知由 Executor 在租约生效后与释放后统一触发。
func (r *Runner) run(ctx context.Context) error {
	hasWork, err := r.hasWork(ctx)
	if err != nil {
		return fmt.Errorf("check agent work: %w", err)
	}
	if !hasWork {
		return nil
	}
	// through 是 Main 失败时停住的边界，由请求前阶段按本轮实际读到的消息更新。
	var through int64
	var retry modelRetry
	defer func() {
		if retry.cancel != nil {
			retry.cancel()
		}
	}()
	for {
		if ctx.Err() != nil || r.isDraining() {
			return nil
		}
		if retry.budget == nil {
			retry.budget, retry.cancel = context.WithDeadlineCause(ctx, time.Now().Add(modelRequestTimeout), errModelRetryTimeout)
		}
		request, stepID, err := r.beforeRequest(ctx, &retry, &through)
		var replyID uuid.UUID
		var response chatResponse
		retryable := false
		if err == nil {
			replyID, response, retryable, err = r.sendRequest(ctx, retry.budget, stepID, request)
		}
		end, err := r.afterRequest(ctx, &retry, through, stepID, replyID, response, retryable, err)
		if err != nil {
			return err
		}
		if end == roundStop {
			return nil
		}
		if end == roundRetry {
			continue
		}
		if ctx.Err() != nil || r.isDraining() {
			return nil
		}
		hasWork, err := r.hasWork(ctx)
		if err != nil {
			return fmt.Errorf("check agent work: %w", err)
		}
		if !hasWork {
			return nil
		}
	}
}
