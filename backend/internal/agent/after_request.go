// 本文件是 agent loop 的请求后阶段：处理本轮的结局。成功就保存回复、登记 OpenUI 交互和必要的回复后延迟热压缩
// 或执行工具；到期热压缩与共享的上下文压缩提交也位于本文件；被新输入取代或遇到临时故障就安排下一轮；其余失败在这里统一收尾。

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/errorcollector"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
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
func (r *Runner) afterRequest(ctx context.Context, retry *modelRetry, through int64, request modelRequest, stepID, replyID uuid.UUID, response chatResponse, retryable bool, err error) (roundEnd, error) {
	if err == nil {
		activeModel := retry.mainModel
		if retry.usingBackup && retry.backupModel != "" {
			activeModel = retry.backupModel
		}
		retry.reset()
		var message assistantMessage
		_ = json.Unmarshal(response.Choices[0].Message, &message)
		replyText := AssistantTextToUser(response.Choices[0].Message)
		final := len(message.ToolCalls) == 0
		if final && replyText != "" {
			review, reviewErr := r.reviewFinalReply(ctx, request, replyText)
			if reviewErr != nil {
				return roundStop, nil
			}
			if review.rejected {
				if err := r.rejectReply(ctx, stepID, replyID, response, through, review.feedback); err != nil {
					return r.failRun(ctx, through, err)
				}
				return roundDone, nil
			}
		}
		if err := r.saveReply(ctx, stepID, replyID, response, replyText, through, final); err != nil {
			return r.failRun(ctx, through, err)
		}
		// 最终回复已落库，推送已发起，延迟热压缩待办已在同事务登记。
		if final {
			return roundDone, nil
		}
		if err := r.executeToolCalls(ctx, stepID, message.ToolCalls, DisplayCapabilitiesFor(activeModel)); err != nil {
			return r.failRun(ctx, through, err)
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
	r.setStatus(DefaultThinkingStatus)
	return nil
}

// rejectReply 在租约锁事务内处理决策模型打回的候选最终回复：
// 若审稿期间已有用户新输入，则丢弃未发出的废稿且不插入过时返工提示，让下一轮直接响应新输入；
// 否则将废稿以不可见消息落库并紧跟写入 review_event，同时完成本步记账，由 main_work 驱动主模型继续重做。
func (r *Runner) rejectReply(ctx context.Context, stepID, replyID uuid.UUID, response chatResponse, through int64, feedback string) error {
	reviewContent, err := json.Marshal(map[string]string{
		"role":    "user",
		"name":    ReviewEventMessageName,
		"content": feedback,
	})
	if err != nil {
		return err
	}
	systemSender := "system"
	err = pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		newer, err := queries.HasNewMainInput(ctx, database.HasNewMainInputParams{UserID: r.userID, Through: through})
		if err != nil {
			return err
		}
		if newer {
			if err := queries.DiscardGeneratingReply(ctx, r.userID); err != nil {
				return err
			}
		} else {
			if err := queries.CompleteMainReply(ctx, database.CompleteMainReplyParams{
				ID:      replyID,
				Content: response.Choices[0].Message,
				Visible: false,
				Sources: []string{},
			}); err != nil {
				return err
			}
			if err := queries.InsertAgentMessage(ctx, database.InsertAgentMessageParams{
				UserID:  r.userID,
				Role:    "user",
				Content: reviewContent,
				Sender:  &systemSender,
				Visible: false,
			}); err != nil {
				return err
			}
		}
		return queries.FinishStep(ctx, database.FinishStepParams{
			ID:                stepID,
			InputTokens:       response.Usage.PromptTokens,
			CachedInputTokens: response.Usage.CachedTokens,
			OutputTokens:      response.Usage.CompletionTokens,
			Cost:              response.Usage.Cost,
		})
	})
	if err != nil {
		return err
	}
	r.setStatus(DefaultThinkingStatus)
	return nil
}

// saveReply 在同一租约事务内发布助手消息、交互请求、步骤记账和延迟热压缩登记。
func (r *Runner) saveReply(ctx context.Context, stepID, replyID uuid.UUID, response chatResponse, replyText string, through int64, final bool) error {
	// 在用户消息锁外处理模型输出。交互声明不合法时只展示正文，不让错误定义覆盖已有请求。
	sources := inlineFileSources(replyText)
	var pushText string
	var interaction *inlineRequest
	if final {
		var err error
		interaction, err = inlineInteraction(replyText, r.userID, replyID)
		if err != nil {
			slog.Warn("invalid OpenUI interaction", "reply_id", replyID, "error", err)
		} else if interaction == nil {
			pushText = replyText
		} else if interaction.credential != nil {
			// 声明登录不再需要先执行沙箱命令。没有浏览器可供代填时只展示回复，不创建凭据请求。
			available, err := r.sandbox.Available(ctx, r.userID)
			if err != nil {
				return err
			}
			if !available {
				interaction = nil
			}
		}
	}
	scheduleHotCompact := final && replyText != "" && response.Usage.PromptTokens != nil && *response.Usage.PromptTokens >= hotCompactAtTokens
	err := pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		if err := queries.CompleteMainReply(ctx, database.CompleteMainReplyParams{ID: replyID, Content: response.Choices[0].Message, Visible: replyText != "", Sources: sources}); err != nil {
			return err
		}
		// 模型请求发出后不会中断。若已有更新输入，保留原回复但不开放过时的按钮。
		if interaction != nil {
			newer, err := queries.HasNewMainInput(ctx, database.HasNewMainInputParams{UserID: r.userID, Through: through})
			if err != nil {
				return err
			}
			if !newer {
				if err := queries.SupersedePendingInteractions(ctx, r.userID); err != nil {
					return err
				}
				// 登录通知只展示登记的域名，普通交互只展示问题，避免把声明或默认值发到锁屏。
				if login := interaction.credential; login != nil {
					if err := queries.InsertCredentialRequest(ctx, *login); err != nil {
						return err
					}
					pushText = "请确认登录 " + login.Site
				} else {
					if _, err := queries.InsertFormRequest(ctx, *interaction.form); err != nil {
						return err
					}
					pushText = interaction.form.Title
				}
			}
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
	r.notifyChat()
	if pushText != "" {
		r.notifyPushFinalReply(pushText)
	}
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
	hotCompactAtTokens int32 = 80000
	// hotCompactDelay 是最终回复后等待用户追问的空闲时长；25 分钟覆盖多数离场追问，同时尽量在缓存失效前完成压缩。
	hotCompactDelay = 25 * time.Minute
	// runtimeCompactAtTokens 是请求前阶段触发自动运行中压缩的输入 Token 阈值，防止连续对话或长工具链无限膨胀。
	runtimeCompactAtTokens int32 = 200000
	// hotCompactKeepMaxTurns 与 hotCompactKeepMaxBytes 控制热压缩“压旧留新”时保留尾部原文的轮次与字节上限，
	// 既避免刚聊完就断片，也防止留尾过大导致下一轮立刻再次撞上 80k 触发线。
	hotCompactKeepMaxTurns = 2
	hotCompactKeepMaxBytes = 40 * 1024
)

// sumContextRowBytes 统计给定消息切片原始 JSON 内容的总字节数，用作压旧留新切分时的轻量体量估算。
func sumContextRowBytes(rows []database.ListAgentContextRowsRow) int {
	total := 0
	for _, row := range rows {
		total += len(row.Content)
	}
	return total
}

// isCleanCompactionBoundary 检查在 cutIndex 处切分时，左右两侧的工具调用与工具回执是否各自完全闭合，
// 防止并发插话把同一组 assistant(tool_calls) 与 tool 回执拆散到摘要前后。
func isCleanCompactionBoundary(rows []database.ListAgentContextRowsRow, cutIndex int) bool {
	leftCalls := map[string]bool{}
	leftResults := map[string]bool{}
	for _, row := range rows[:cutIndex+1] {
		message := parseContextMessage(row.Content)
		switch message.Role {
		case "assistant":
			for _, call := range message.ToolCalls {
				leftCalls[call.ID] = true
			}
		case "tool":
			leftResults[message.ToolCallID] = true
		}
	}
	if len(leftCalls) != len(leftResults) {
		return false
	}
	for callID := range leftCalls {
		if !leftResults[callID] {
			return false
		}
	}
	rightCalls := map[string]bool{}
	for _, row := range rows[cutIndex+1:] {
		message := parseContextMessage(row.Content)
		if message.Role == "assistant" {
			for _, call := range message.ToolCalls {
				rightCalls[call.ID] = true
			}
		}
	}
	for _, row := range rows[cutIndex+1:] {
		message := parseContextMessage(row.Content)
		if message.Role == "tool" && !rightCalls[message.ToolCallID] {
			return false
		}
	}
	return true
}

// selectHotCompactionCut 为热压缩选择“压旧留新”的严格前缀切分点：
// 优先保留尾部最近 2 轮完整原文（其次退到 1 轮），前提是待压缩段包含非摘要消息、尾段不超过 40 KiB 且不超过整代一半、
// 且切分边界不拆散任何工具调用对；不满足时回退为全量压缩。
func selectHotCompactionCut(rows []database.ListAgentContextRowsRow) (cutIndex int, keptTail bool) {
	fullCut := len(rows) - 1
	if len(rows) == 0 {
		return -1, false
	}
	firstNonSummary := 0
	if rows[0].IsSummary {
		firstNonSummary = 1
	}
	var turnStarts []int
	for index := firstNonSummary; index < len(rows); index++ {
		message := parseContextMessage(rows[index].Content)
		if message.Role == "user" && message.Name != ReviewEventMessageName {
			turnStarts = append(turnStarts, index)
		}
	}
	if len(turnStarts) <= 1 {
		return fullCut, false
	}
	totalBytes := sumContextRowBytes(rows)
	maxKeep := min(hotCompactKeepMaxTurns, len(turnStarts)-1)
	for keepTurns := maxKeep; keepTurns >= 1; keepTurns-- {
		tailStart := turnStarts[len(turnStarts)-keepTurns]
		candidate := tailStart - 1
		if candidate < firstNonSummary {
			continue
		}
		tailBytes := sumContextRowBytes(rows[tailStart:])
		if tailBytes > hotCompactKeepMaxBytes || tailBytes*2 > totalBytes {
			continue
		}
		if !isCleanCompactionBoundary(rows, candidate) {
			continue
		}
		return candidate, true
	}
	return fullCut, false
}

// runDueHotCompaction 在当前 Main 租约保护下执行已到期的延迟热压缩：
// 执行前在消息锁内复核无新待办且目标回复仍在上下文末尾；成功或业务失败后清理待办行，停机取消与失租约则留给存活实例接管。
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
	cutIndex, keptTail := selectHotCompactionCut(rows)
	if err := r.compactContext(compactCtx, rows[:cutIndex+1], rows[cutIndex].Sequence, pending.Model, "hot_compact", keptTail); err != nil {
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

// compactContext 在当前 Main 租约保护下复用旧世代前缀生成压缩摘要，并按 purpose（hot_compact/compact）与步骤用量原子提交。
func (r *Runner) compactContext(ctx context.Context, rows []database.ListAgentContextRowsRow, through int64, model, purpose string, keptTail bool) error {
	queries := database.New(r.databasePool)
	hasCollector, err := queries.HasCollectorAccess(ctx, r.userID)
	if err != nil {
		return err
	}
	memoryRoot, err := loadMemoryRoot(ctx, queries, r.userID)
	if err != nil {
		return err
	}
	prompt := runtimeCompactPrompt
	summaryPrefix := runtimeContextSummaryPrompt
	if purpose == "hot_compact" {
		prompt = hotCompactPrompt
		if keptTail {
			prompt += "\n\n" + hotCompactPartialTailNote
		}
		summaryPrefix = hotContextSummaryPrompt
	}
	request := r.buildAgentRequest(rows, model, hasCollector, memoryRoot)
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

// turnStatusTracker 在单轮并发工具执行期间汇总在飞工具的状态文案，仅在派生结果变化时更新 Redis 租约状态并广播聊天刷新。
type turnStatusTracker struct {
	runner        *Runner
	ctx           context.Context
	mu            sync.Mutex
	active        map[string]int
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

// enter 登记一个工具的开始，返回结束时须调用的释放函数；无文案的工具保持当前状态不变。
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

// encodeToolResultMessage 组装单条 role="tool" 回执消息；bash 允许返回校验通过的多模态图文数组，其余回执按纯文本写入。
func encodeToolResultMessage(callID, result string, allowContentArray bool) ([]byte, error) {
	if allowContentArray {
		trimmed := strings.TrimSpace(result)
		if isValidContentBlocks([]byte(trimmed)) {
			return json.Marshal(map[string]any{"role": "tool", "tool_call_id": callID, "content": json.RawMessage(trimmed)})
		}
	}
	return json.Marshal(map[string]any{"role": "tool", "tool_call_id": callID, "content": result})
}

// executeToolCalls 并发执行同轮所有 bash 工具调用，全部在事务外执行后各自在短事务内落库回执。
func (r *Runner) executeToolCalls(ctx context.Context, stepID uuid.UUID, calls []toolCall, displayCaps sandbox.DisplayCapabilities) error {
	if len(calls) == 0 {
		return nil
	}
	bashBudget := &bashOutputBudget{}
	tracker := newTurnStatusTracker(ctx, r)
	toolErrors := make([]error, len(calls))
	execute := func(index int) {
		call := calls[index]
		var (
			result            string
			err               error
			allowContentArray bool
		)
		switch call.Function.Name {
		case bashToolName:
			leave := tracker.enter(bashStatusText(call.Function.Arguments))
			defer leave()
			allowContentArray = true
			result, err = r.executeBash(ctx, call.ID, displayCaps, bashBudget, call.Function.Arguments)
		default:
			result = "Error: tool not available: " + call.Function.Name
		}
		if err != nil {
			if ctx.Err() != nil {
				toolErrors[index] = err
				return
			}
			slog.Error("tool execution failed: "+call.Function.Name,
				"user_id", r.userID,
				"step_id", stepID,
				"tool", call.Function.Name,
				errorcollector.IncludeSelf(),
				"error", err,
			)
			result = "Error: " + err.Error()
		}
		toolErrors[index] = r.saveToolResult(ctx, stepID, call.ID, result, allowContentArray)
	}
	var waitGroup sync.WaitGroup
	for index := range calls {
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

// saveToolResult 在校验租约后保存单个工具回执并通知聊天刷新。
func (r *Runner) saveToolResult(ctx context.Context, stepID uuid.UUID, callID, result string, allowContentArray bool) error {
	content, err := encodeToolResultMessage(callID, result, allowContentArray)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		return queries.InsertAgentMessage(ctx, database.InsertAgentMessageParams{
			UserID:  r.userID,
			Role:    "tool",
			Content: content,
			StepID:  &stepID,
			Visible: false,
		})
	})
	if err != nil {
		return err
	}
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
			fallback := "Error: execution was interrupted before this tool call completed."
			if call.Function.Name == bashToolName {
				fallback = interruptedBashReceipt
			}
			content, err := encodeToolResultMessage(call.ID, fallback, false)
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
	r.notifyChat()
	return roundStop, nil
}
