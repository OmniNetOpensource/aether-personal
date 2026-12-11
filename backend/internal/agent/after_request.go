// 本文件是 agent loop 的请求后阶段：处理本轮的结局。成功就保存回复、必要时登记回复后延迟热压缩
// 或执行工具回执后的运行中自动压缩；到期热压缩也在本文件复用热前缀完成；被新输入取代或遇到临时故障就安排下一轮；其余失败在这里统一收尾。

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/errorcollector"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/skills"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	// mainMaxRetries 是主模型遇到可重试错误时的最大重试次数（含首次共 4 次尝试）。
	mainMaxRetries = 3
	// backupMaxRetries 是单步切到备用模型后的最大重试次数（含首次共 3 次尝试）。
	backupMaxRetries = 2
)

// retryBackoff 计算带 ±25% 随机抖动的指数退避时长（基数 2s、4s、8s...），避免重试同频撞击拥堵上游。
func retryBackoff(attempt int) time.Duration {
	base := (2 * time.Second) << attempt
	jitter := 0.75 + rand.Float64()*0.5
	return time.Duration(float64(base) * jitter)
}

// afterRequest 是请求后阶段的入口：err 是本轮在请求前或请求阶段遇到的错误，为空表示拿到了完整回复。
// 返回值告诉循环主体下一步：本轮完成、原样重来一轮，或结束本次运行；只有失败收尾本身出错才返回错误。
func (r *Runner) afterRequest(ctx context.Context, retry *modelRetry, through int64, stepID, replyID uuid.UUID, response chatResponse, retryable bool, err error) (roundEnd, error) {
	if err == nil {
		retry.reset()
		var message assistantMessage
		_ = json.Unmarshal(response.Choices[0].Message, &message)
		replyText := AssistantTextToUser(response.Choices[0].Message)
		visible := replyText != ""
		scheduleHotCompact := len(message.ToolCalls) == 0 && visible && response.Usage.PromptTokens != nil && *response.Usage.PromptTokens >= hotCompactAtTokens
		if err := r.saveReply(ctx, stepID, replyID, response, visible, scheduleHotCompact); err != nil {
			return r.failRun(ctx, through, err)
		}
		// 最终回复已落库并推送聊天：延迟热压缩待办已在同事务登记，先异步触发离线设备 Web Push 后直接结束本轮。
		if len(message.ToolCalls) == 0 {
			if visible {
				r.notifyPushFinalReply(replyText)
			}
			return roundDone, nil
		}
		if err := r.executeToolCalls(ctx, stepID, message.ToolCalls); err != nil {
			return r.failRun(ctx, through, err)
		}
		// 本轮工具回执全部落库后，若上下文已达运行中压缩线则立刻复用热前缀压缩，避免长工具链持续膨胀。
		if response.Usage.PromptTokens != nil && r.maybeRuntimeCompact(ctx, stepID, *response.Usage.PromptTokens) {
			return roundStop, nil
		}
		return roundDone, nil
	}
	if ctx.Err() != nil || errors.Is(err, errLostLease) {
		return roundStop, nil
	}
	if errors.Is(err, errNewInput) {
		if err := r.abandonAttempt(ctx, stepID, errNewInput.Error()); err != nil {
			return r.failRun(ctx, through, err)
		}
		retry.reset()
		return roundDone, nil
	}
	if retry.budget.Err() != nil {
		err = fmt.Errorf("%w: %w", context.Cause(retry.budget), err)
		return r.failRun(ctx, through, err)
	}
	maxRetries := mainMaxRetries
	if retry.usingBackup {
		maxRetries = backupMaxRetries
	}
	var quotaErr providerQuotaError
	isQuotaErr := errors.As(err, &quotaErr)
	canSwitchBackup := !retry.usingBackup && retry.backupModel != "" && retry.backupModel != retry.mainModel
	shouldRetry := retryable && retry.retries < maxRetries
	shouldFallback := canSwitchBackup && (isQuotaErr || (retryable && retry.retries >= maxRetries))
	if !shouldRetry && !shouldFallback {
		return r.failRun(ctx, through, err)
	}
	if shouldFallback {
		slog.Warn("switching to backup model", "user_id", r.userID, "main_model", retry.mainModel, "backup_model", retry.backupModel, "error", err)
		if err := r.abandonAttempt(ctx, stepID, err.Error()); err != nil {
			return r.failRun(ctx, through, err)
		}
		retry.usingBackup = true
		retry.retries = 0
		return roundRetry, nil
	}
	slog.Error("model request failed", "user_id", r.userID, "attempt", retry.retries+1, "using_backup", retry.usingBackup, "error", err)
	if err := r.abandonAttempt(ctx, stepID, err.Error()); err != nil {
		return r.failRun(ctx, through, err)
	}
	delay := retryBackoff(retry.retries)
	retry.retries++
	select {
	case <-ctx.Done():
		return roundStop, nil
	case <-retry.budget.Done():
		return r.failRun(ctx, through, context.Cause(retry.budget))
	case <-time.After(delay):
		return roundRetry, nil
	}
}

// abandonAttempt 在租约校验下放弃这一次尝试：撤销未发布的占位，以原因结束这一步；下一轮的尝试会重新开一步。
func (r *Runner) abandonAttempt(ctx context.Context, stepID uuid.UUID, reason string) error {
	if err := pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		if err := queries.DiscardGeneratingReply(ctx, r.userID); err != nil {
			return err
		}
		return queries.FinishStep(ctx, database.FinishStepParams{ID: stepID, Error: &reason})
	}); err != nil {
		return err
	}
	r.resetStream(uuid.Nil)
	r.setStatus(DefaultThinkingStatus)
	return nil
}

// saveReply 在一个校验租约的事务里完成助手记录、步骤记账与可选的延迟热压缩登记；非空回复对用户聊天可见并触发实时推送。
func (r *Runner) saveReply(ctx context.Context, stepID, replyID uuid.UUID, response chatResponse, visible, scheduleHotCompact bool) error {
	err := pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		if err := queries.CompleteMainReply(ctx, database.CompleteMainReplyParams{ID: replyID, Content: response.Choices[0].Message, Visible: visible}); err != nil {
			return err
		}
		if err := queries.FinishStep(ctx, database.FinishStepParams{
			ID:                stepID,
			InputTokens:       response.Usage.PromptTokens,
			CachedInputTokens: response.Usage.CachedTokens,
			OutputTokens:      response.Usage.CompletionTokens,
			Cost:              response.Usage.Cost,
		}); err != nil {
			return err
		}
		if scheduleHotCompact {
			return queries.UpsertPendingHotCompaction(ctx, database.UpsertPendingHotCompactionParams{
				UserID:  r.userID,
				StepID:  stepID,
				ReplyID: replyID,
				DueAt:   time.Now().UTC().Add(hotCompactDelay),
			})
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.clearStreamDraft()
	r.notifyChat()
	return nil
}

// notifyPushFinalReply 在一轮最终回复落库后异步投递离线设备通知，正文为清理 Markdown 标记后的纯文本预览。
func (r *Runner) notifyPushFinalReply(replyText string) {
	if r.manager == nil || r.manager.push == nil {
		return
	}
	r.manager.push.SendAsync(r.userID, push.Payload{
		Title:   "aether",
		Body:    push.ReplyPreview(replyText, push.DefaultReplyPreviewRunes),
		URL:     "/",
		Tag:     "aether-reply",
		Urgency: "normal",
	})
}

const (
	// hotCompactAtTokens 是最终回复后登记延迟热压缩的输入 Token 阈值；属于 Agent 运行时策略常量，不经环境变量配置。
	hotCompactAtTokens int32 = 35000
	// hotCompactDelay 是最终回复后等待用户追问的空闲时长；15 分钟处于实测 ~30 分钟缓存窗口的安全区内，既能覆盖多数同场追问又能复用热前缀。
	hotCompactDelay = 15 * time.Minute
	// hotCompactMaxOverrun 限制到期后仍允许执行热压缩的最大延迟宽限；超过此值说明经历长停机、上游缓存大概率已失效，直接放弃避免冷压缩。
	hotCompactMaxOverrun = 10 * time.Minute
	// runtimeCompactAtTokens 是多轮工具执行期间触发自动运行中压缩的输入 Token 阈值，防止长工具链无限膨胀。
	runtimeCompactAtTokens int32 = 200000
)

// runDueHotCompaction 在当前 Main 租约保护下执行已到期的延迟热压缩：
// 执行前在消息锁内复核无新待办、未超缓存宽限期且目标回复仍在上下文末尾；成功或业务失败后清理待办行，停机取消与失租约则留给存活实例接管。
func (r *Runner) runDueHotCompaction(ctx context.Context) error {
	compactCtx, cancel := context.WithTimeout(ctx, modelRequestTimeout)
	defer cancel()

	var pending database.GetDueHotCompactionRow
	var rows []database.ListAgentContextRowsRow
	var shouldRun bool
	err := pgx.BeginFunc(compactCtx, r.databasePool, func(tx pgx.Tx) error {
		q := database.New(tx)
		if err := r.lockAndVerifyLease(compactCtx, q); err != nil {
			return err
		}
		hasWork, err := q.HasMainWork(compactCtx, r.userID)
		if err != nil {
			return err
		}
		if hasWork {
			return q.DeletePendingHotCompaction(compactCtx, r.userID)
		}
		item, err := q.GetDueHotCompaction(compactCtx, r.userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// 长时间停机恢复后若已远超预定到期时间，上游缓存大概率失效，直接放弃本次延迟热压缩以免白付冷输入费。
		if time.Since(item.DueAt) > hotCompactMaxOverrun {
			slog.Info("discard expired pending hot compaction", "user_id", r.userID, "reply_id", item.ReplyID, "due_at", item.DueAt)
			return q.DeletePendingHotCompactionByReply(compactCtx, database.DeletePendingHotCompactionByReplyParams{
				UserID:  r.userID,
				ReplyID: item.ReplyID,
			})
		}
		contextRows, err := q.ListAgentContextRows(compactCtx, r.userID)
		if err != nil {
			return err
		}
		if len(contextRows) == 0 || contextRows[len(contextRows)-1].ID != item.ReplyID {
			return q.DeletePendingHotCompactionByReply(compactCtx, database.DeletePendingHotCompactionByReplyParams{
				UserID:  r.userID,
				ReplyID: item.ReplyID,
			})
		}
		// 清理先前可能因进程异常退出遗留的未结束步骤，避免管理看板出现悬挂步骤。
		interrupted := "interrupted before the step finished"
		if err := q.FailUnfinishedSteps(compactCtx, database.FailUnfinishedStepsParams{UserID: r.userID, Error: &interrupted}); err != nil {
			return err
		}
		pending = item
		rows = contextRows
		shouldRun = true
		return nil
	})
	if err != nil || !shouldRun {
		return err
	}
	if err := r.compactContext(compactCtx, rows, rows[len(rows)-1].Sequence, pending.Model, "hot_compact"); err != nil {
		if ctx.Err() != nil || errors.Is(err, errLostLease) {
			return err
		}
		slog.Error("hot compaction failed", "user_id", r.userID, "reply_id", pending.ReplyID, "error", err)
		// 失败后按 reply_id 清除本次待办，避免周期扫描每 5 秒无限重试同一失败回复。
		cleanup, cancelCleanup := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancelCleanup()
		if clearErr := pgx.BeginFunc(cleanup, r.databasePool, func(tx pgx.Tx) error {
			q := database.New(tx)
			if err := r.lockAndVerifyLease(cleanup, q); err != nil {
				return err
			}
			return q.DeletePendingHotCompactionByReply(cleanup, database.DeletePendingHotCompactionByReplyParams{
				UserID:  r.userID,
				ReplyID: pending.ReplyID,
			})
		}); clearErr != nil && !errors.Is(clearErr, errLostLease) {
			slog.Error("clear failed pending hot compaction failed", "user_id", r.userID, "reply_id", pending.ReplyID, "error", clearErr)
		}
	}
	return nil
}

// maybeRuntimeCompact 在本轮工具回执全部落库后检查是否达到运行中压缩阈值；
// 若工具并发执行期间没有夹入新用户输入，则在当前租约内复用热前缀生成 purpose="compact" 摘要，
// 由 main_work 自动驱动下一轮从摘要续跑。返回 true 表示租约已失效或上下文已取消，调用方应立刻停止运行。
func (r *Runner) maybeRuntimeCompact(ctx context.Context, stepID uuid.UUID, inputTokens int32) bool {
	if ctx.Err() != nil {
		return true
	}
	if inputTokens < runtimeCompactAtTokens {
		return false
	}
	compactCtx, cancel := context.WithTimeout(ctx, modelRequestTimeout)
	defer cancel()
	q := database.New(r.databasePool)
	model, err := q.GetStepModel(compactCtx, stepID)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("load step model for runtime compaction failed", "user_id", r.userID, "step_id", stepID, "error", err)
		}
		return ctx.Err() != nil
	}
	rows, err := q.ListAgentContextRows(compactCtx, r.userID)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("load context for runtime compaction failed", "user_id", r.userID, "step_id", stepID, "error", err)
		}
		return ctx.Err() != nil
	}
	// 定位本步 assistant 与最后一条工具回执的区间；若并发写回执期间夹进了其他消息（如用户新输入），
	// 本轮跳过压缩以免将未读原文或图片吞进摘要，留待下一轮先完整处理新输入。
	assistantIndex := slices.IndexFunc(rows, func(row database.ListAgentContextRowsRow) bool {
		return row.StepID != nil && *row.StepID == stepID
	})
	if assistantIndex < 0 {
		return false
	}
	lastToolIndex := assistantIndex
	for i := assistantIndex + 1; i < len(rows); i++ {
		if rows[i].StepID != nil && *rows[i].StepID == stepID {
			lastToolIndex = i
		}
	}
	if lastToolIndex == assistantIndex {
		return false
	}
	for i := assistantIndex + 1; i < lastToolIndex; i++ {
		if rows[i].StepID == nil || *rows[i].StepID != stepID {
			return false
		}
	}
	rows = rows[:lastToolIndex+1]
	if err := r.compactContext(compactCtx, rows, rows[lastToolIndex].Sequence, model, "compact"); err != nil {
		if ctx.Err() != nil || errors.Is(err, errLostLease) {
			return true
		}
		slog.Error("runtime compaction failed", "user_id", r.userID, "step_id", stepID, "error", err)
	}
	return false
}

// compactContext 在当前 Main 租约保护下复用旧世代前缀生成压缩摘要，并按 purpose（hot_compact/compact）与步骤用量原子提交。
func (r *Runner) compactContext(ctx context.Context, rows []database.ListAgentContextRowsRow, through int64, model, purpose string) error {
	queries := database.New(r.databasePool)
	hasCollector, err := queries.HasCollectorAccess(ctx, r.userID)
	if err != nil {
		return err
	}
	skillIndex, err := skills.ListEffectiveIndex(ctx, queries, r.userID)
	if err != nil {
		return err
	}
	prompt := runtimeCompactPrompt
	summaryPrefix := runtimeContextSummaryPrompt
	if purpose == "hot_compact" {
		prompt = hotCompactPrompt
		summaryPrefix = hotContextSummaryPrompt
	}
	request := r.buildAgentRequest(rows, model, hasCollector, skillIndex)
	request.Messages = append(request.Messages, runtimeMessage("compaction", compactInstructions+"\n\n"+prompt))
	var compactStepID uuid.UUID
	err = pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		txQueries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, txQueries); err != nil {
			return err
		}
		var err error
		compactStepID, err = txQueries.StartCompactStep(ctx, database.StartCompactStepParams{
			UserID:  r.userID,
			Model:   model,
			Purpose: purpose,
		})
		return err
	})
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		failure := "compaction did not commit; original context preserved"
		_ = queries.FinishStep(cleanup, database.FinishStepParams{ID: compactStepID, Error: &failure})
	}()
	result, _, err := r.sendModelRequest(ctx, request)
	if err != nil {
		return fmt.Errorf("compact context: %w", err)
	}
	message := result.Choices[0].Message
	summary := AssistantTextToUser(message)
	if summary == "" || len(parseContextMessage(message).ToolCalls) > 0 {
		return errors.New("compact response must contain summary text without tool calls")
	}
	summaryJSON, _ := json.Marshal(map[string]any{"role": "user", "name": "context_summary", "content": summaryPrefix + "\n\n" + summary})
	err = pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		q := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, q); err != nil {
			return err
		}
		if err := q.InsertContextSummary(ctx, database.InsertContextSummaryParams{
			UserID:                 r.userID,
			Content:                summaryJSON,
			StepID:                 &compactStepID,
			SummaryThroughSequence: &through,
		}); err != nil {
			return err
		}
		if purpose == "hot_compact" {
			if err := q.DeletePendingHotCompaction(ctx, r.userID); err != nil {
				return err
			}
		}
		return q.FinishStep(ctx, database.FinishStepParams{
			ID:                compactStepID,
			InputTokens:       result.Usage.PromptTokens,
			CachedInputTokens: result.Usage.CachedTokens,
			OutputTokens:      result.Usage.CompletionTokens,
			Cost:              result.Usage.Cost,
		})
	})
	if err != nil {
		return err
	}
	committed = true
	return nil
}

// resolvedToolCall 描述一条工具调用解包后的真实目标；当 Main 经 call_tool 调用延迟工具时，
// 保留外层 call.ID 关联回执，但沿用目标工具的事务、多模态图文与聊天可见气泡属性。
type resolvedToolCall struct {
	tool      tools.Tool
	name      string
	arguments string
	errText   string
	ok        bool
}

// resolveToolCall 解析一条模型工具调用；经 call_tool 发起的延迟调用会在此解包成真实目标工具。
func (r *Runner) resolveToolCall(call toolCall) resolvedToolCall {
	name := call.Function.Name
	arguments := call.Function.Arguments
	if name == tools.CallToolName {
		targetName, targetArgs, err := tools.ParseDeferredCall(arguments)
		if err != nil {
			return resolvedToolCall{name: name, errText: "Error: " + err.Error()}
		}
		name, arguments = targetName, targetArgs
	}
	tool, ok := tools.ByName(name)
	if !ok {
		return resolvedToolCall{name: name, errText: "Error: tool not available: " + name}
	}
	return resolvedToolCall{tool: tool, name: name, arguments: arguments, ok: true}
}

// turnStatusTracker 在单轮并发工具执行期间汇总在飞工具的状态文案，仅在派生结果变化时更新 Redis 租约状态并广播聊天刷新。
// run_code 外层脚本与内部子工具分开计数：当某个 run_code 正有子工具在飞时，其外层占位暂时让位，避免把单步子调用误判为异类并发。
type turnStatusTracker struct {
	runner        *Runner
	ctx           context.Context
	mu            sync.Mutex
	active        map[string]int
	idleCodeModes int
	codeModeLabel string
	lastPublished string
}

// newTurnStatusTracker 创建单轮工具执行的状态追踪器；lastPublished 置空以确保即使上一阶段停留在思考短标题或正在回复，进入与退出工具时仍能准确同步状态。
func newTurnStatusTracker(ctx context.Context, runner *Runner) *turnStatusTracker {
	return &turnStatusTracker{
		runner:        runner,
		ctx:           ctx,
		active:        map[string]int{},
		lastPublished: "",
	}
}

// deriveLocked 在持锁状态下根据当前在飞工具种类派生单一维度的展示文案。
func (t *turnStatusTracker) deriveLocked() string {
	var single string
	distinct := 0
	for label := range t.active {
		single = label
		distinct++
		if distinct > 1 {
			return MultiToolStatus
		}
	}
	if t.idleCodeModes > 0 && t.codeModeLabel != "" && t.codeModeLabel != single {
		single = t.codeModeLabel
		distinct++
		if distinct > 1 {
			return MultiToolStatus
		}
	}
	if distinct == 0 {
		return DefaultThinkingStatus
	}
	return single
}

// syncLocked 仅在派生文案变化且上下文未取消时写入 Redis 并广播，避免同类并发引起多余推送。
func (t *turnStatusTracker) syncLocked() {
	next := t.deriveLocked()
	if next == t.lastPublished {
		return
	}
	t.lastPublished = next
	if t.ctx.Err() != nil {
		return
	}
	t.runner.setStatus(next)
}

// enter 登记一个普通工具的开始，返回结束时须调用的释放函数；无文案的工具保持当前状态不变。
func (t *turnStatusTracker) enter(label string) func() {
	if label == "" {
		return func() {}
	}
	t.mu.Lock()
	t.active[label]++
	t.syncLocked()
	t.mu.Unlock()
	return func() {
		t.mu.Lock()
		if count := t.active[label] - 1; count <= 0 {
			delete(t.active, label)
		} else {
			t.active[label] = count
		}
		t.syncLocked()
		t.mu.Unlock()
	}
}

// enterCodeMode 登记一次 run_code 执行，返回子工具登记函数与外层脚本结束释放函数。
func (t *turnStatusTracker) enterCodeMode(label string) (func(string) func(), func()) {
	subInFlight := 0
	t.mu.Lock()
	if label != "" {
		t.codeModeLabel = label
	}
	t.idleCodeModes++
	t.syncLocked()
	t.mu.Unlock()

	enterSubTool := func(subLabel string) func() {
		if subLabel == "" {
			return func() {}
		}
		t.mu.Lock()
		if subInFlight == 0 {
			t.idleCodeModes--
		}
		subInFlight++
		t.active[subLabel]++
		t.syncLocked()
		t.mu.Unlock()
		return func() {
			t.mu.Lock()
			if count := t.active[subLabel] - 1; count <= 0 {
				delete(t.active, subLabel)
			} else {
				t.active[subLabel] = count
			}
			subInFlight--
			if subInFlight == 0 {
				t.idleCodeModes++
			}
			t.syncLocked()
			t.mu.Unlock()
		}
	}

	leaveCodeMode := func() {
		t.mu.Lock()
		if subInFlight == 0 {
			t.idleCodeModes--
		}
		t.syncLocked()
		t.mu.Unlock()
	}
	return enterSubTool, leaveCodeMode
}

// executeToolCalls 并发执行同轮所有工具调用，全部工具默认无序；有先后依赖或循环过滤的步骤可经 run_code 在单轮内显式编排。
// 本轮共享一个内联字符预算，单条或同轮累计超限时自动将完整原文落库 tool_outputs 并写入冻结预览。
func (r *Runner) executeToolCalls(ctx context.Context, stepID uuid.UUID, calls []toolCall) error {
	if len(calls) == 0 {
		return nil
	}
	resolvedCalls := make([]resolvedToolCall, len(calls))
	for index, call := range calls {
		resolvedCalls[index] = r.resolveToolCall(call)
	}
	budget := &turnOutputBudget{}
	tracker := newTurnStatusTracker(ctx, r)
	toolErrors := make([]error, len(calls))
	execute := func(index int) {
		call := calls[index]
		resolved := resolvedCalls[index]
		if resolved.ok && resolved.name == tools.RunCodeName {
			enterSubTool, leaveCodeMode := tracker.enterCodeMode(resolved.tool.StatusText)
			defer leaveCodeMode()
			result, err := r.executeCodeMode(ctx, stepID, resolved.arguments, enterSubTool)
			if err != nil {
				toolErrors[index] = err
				return
			}
			toolErrors[index] = r.saveToolResult(ctx, stepID, call, resolved, result, budget)
			return
		}
		if resolved.ok {
			leave := tracker.enter(resolved.tool.StatusText)
			defer leave()
		}
		if resolved.ok && resolved.tool.OutsideTransaction {
			result, err := resolved.tool.Execute(ctx, r.toolDeps, nil, r.userID, resolved.arguments)
			if err != nil {
				if ctx.Err() != nil {
					toolErrors[index] = err
					return
				}
				slog.Error("tool execution failed: "+resolved.name,
					"user_id", r.userID,
					"step_id", stepID,
					"tool", resolved.name,
					errorcollector.IncludeSelf(),
					"error", err,
				)
				result = "Error: " + err.Error()
			}
			toolErrors[index] = r.saveToolResult(ctx, stepID, call, resolved, result, budget)
			return
		}
		toolErrors[index] = r.executeDatabaseToolAndSaveResult(ctx, stepID, call, resolved, budget)
	}
	var waitGroup sync.WaitGroup
	for index := range resolvedCalls {
		waitGroup.Go(func() { execute(index) })
	}
	waitGroup.Wait()
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if tracker.lastPublished != DefaultThinkingStatus {
		r.setStatus(DefaultThinkingStatus)
	}
	for _, err := range toolErrors {
		if err != nil {
			return err
		}
	}
	return nil
}

// executeCodeMode 运行 JavaScript 编排脚本：外部工具在事务外执行，数据库工具在校验租约的短事务内提交。
func (r *Runner) executeCodeMode(ctx context.Context, stepID uuid.UUID, arguments string, enterSubTool func(string) func()) (string, error) {
	return tools.ExecuteCodeMode(ctx, arguments, func(subCtx context.Context, tool tools.Tool, args string) (string, error) {
		leave := enterSubTool(tool.StatusText)
		defer leave()
		if tool.OutsideTransaction {
			output, err := tool.Execute(subCtx, r.toolDeps, nil, r.userID, args)
			if err != nil {
				if subCtx.Err() != nil {
					return "", err
				}
				slog.Error("tool execution failed: "+tool.Name,
					"user_id", r.userID,
					"step_id", stepID,
					"tool", tool.Name,
					"via", tools.RunCodeName,
					errorcollector.IncludeSelf(),
					"error", err,
				)
				return "Error: " + err.Error(), nil
			}
			return output, nil
		}
		var output string
		err := pgx.BeginFunc(subCtx, r.databasePool, func(tx pgx.Tx) error {
			queries := database.New(tx)
			if err := r.lockAndVerifyLease(subCtx, queries); err != nil {
				return err
			}
			var execErr error
			output, execErr = tool.Execute(subCtx, r.toolDeps, queries, r.userID, args)
			return execErr
		})
		if err != nil {
			if errors.Is(err, errLostLease) || subCtx.Err() != nil {
				return "", err
			}
			slog.Error("tool execution failed: "+tool.Name,
				"user_id", r.userID,
				"step_id", stepID,
				"tool", tool.Name,
				"via", tools.RunCodeName,
				errorcollector.IncludeSelf(),
				"error", err,
			)
			return "Error: " + err.Error(), nil
		}
		return output, nil
	})
}

// saveToolResult 在校验租约后保存单个工具的回执并通知聊天刷新；超限时与 tool_outputs 同事务原子提交。
func (r *Runner) saveToolResult(ctx context.Context, stepID uuid.UUID, call toolCall, resolved resolvedToolCall, result string, budget *turnOutputBudget) error {
	err := pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		content, sender, visible, err := r.prepareToolResultMessage(ctx, queries, stepID, call, resolved, result, budget)
		if err != nil {
			return err
		}
		return queries.InsertAgentMessage(ctx, database.InsertAgentMessageParams{
			UserID:  r.userID,
			Role:    "tool",
			Content: content,
			StepID:  &stepID,
			Sender:  sender,
			Visible: visible,
		})
	})
	if err != nil {
		return err
	}
	r.clearStreamDraft()
	r.notifyChat()
	return nil
}

// executeDatabaseTool 执行与回执同一事务的工具；未登记或参数非法的调用返回工具错误，让模型可以改口。
func (r *Runner) executeDatabaseTool(ctx context.Context, queries *database.Queries, resolved resolvedToolCall) (string, error) {
	if !resolved.ok {
		return resolved.errText, nil
	}
	return resolved.tool.Execute(ctx, r.toolDeps, queries, r.userID, resolved.arguments)
}

// executeDatabaseToolAndSaveResult 在一个校验租约的事务里执行单个数据库工具并保存它的回执，提交后发出聊天通知。
func (r *Runner) executeDatabaseToolAndSaveResult(ctx context.Context, stepID uuid.UUID, call toolCall, resolved resolvedToolCall, budget *turnOutputBudget) error {
	var result string
	err := pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		var err error
		result, err = r.executeDatabaseTool(ctx, queries, resolved)
		if err != nil {
			return err
		}
		content, sender, visible, err := r.prepareToolResultMessage(ctx, queries, stepID, call, resolved, result, budget)
		if err != nil {
			return err
		}
		return queries.InsertAgentMessage(ctx, database.InsertAgentMessageParams{
			UserID:  r.userID,
			Role:    "tool",
			Content: content,
			StepID:  &stepID,
			Sender:  sender,
			Visible: visible,
		})
	})
	if err != nil {
		return err
	}
	r.clearStreamDraft()
	r.notifyChat()
	return nil
}

// failRun 是失败的统一出口：清理残留占位与未完步骤，在没有更新输入时记下失败边界停住重试。
func (r *Runner) failRun(ctx context.Context, through int64, cause error) (roundEnd, error) {
	if ctx.Err() != nil || errors.Is(cause, errLostLease) {
		return roundStop, nil
	}
	cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := pgx.BeginFunc(cleanup, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(cleanup, queries); err != nil {
			return err
		}
		if err := queries.DiscardGeneratingReply(cleanup, r.userID); err != nil {
			return err
		}
		rows, err := queries.ListAgentContextRows(cleanup, r.userID)
		if err != nil {
			return err
		}
		calls, stepID := pendingToolCalls(rows)
		for _, call := range calls {
			content, _, _, err := r.prepareToolResultMessage(cleanup, queries, stepID, call, r.resolveToolCall(call), "Error: execution was interrupted before this tool call completed.", nil)
			if err != nil {
				return err
			}
			if err := queries.InsertAgentMessage(cleanup, database.InsertAgentMessageParams{UserID: r.userID, Role: "tool", Content: content, StepID: &stepID}); err != nil {
				return err
			}
		}
		errorText := cause.Error()
		if err := queries.FailUnfinishedSteps(cleanup, database.FailUnfinishedStepsParams{UserID: r.userID, Error: &errorText}); err != nil {
			return err
		}
		newer, err := queries.HasNewMainInput(cleanup, database.HasNewMainInputParams{UserID: r.userID, Through: through})
		if err != nil {
			return err
		}
		if !newer {
			if err := queries.MarkMainFailed(cleanup, r.userID); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, errLostLease) {
		return roundStop, nil
	}
	slog.Error("agent run failed", "user_id", r.userID, "error", cause)
	if err != nil {
		return roundStop, fmt.Errorf("save agent failure: %w", err)
	}
	r.resetStream(uuid.Nil)
	r.notifyChat()
	return roundStop, nil
}
