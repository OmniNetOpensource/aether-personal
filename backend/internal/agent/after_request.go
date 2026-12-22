// 本文件是 agent loop 的请求后阶段：处理本轮的结局。成功就保存回复、登记 OpenUI 交互或执行工具；
// 被新输入取代或遇到临时故障就安排下一轮；其余失败在这里统一收尾。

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
func (r *Runner) afterRequest(ctx context.Context, retry *modelRetry, through int64, stepID, replyID uuid.UUID, response chatResponse, retryable bool, err error) (roundEnd, error) {
	if err == nil {
		activeModel := retry.mainModel
		if retry.usingBackup && retry.backupModel != "" {
			activeModel = retry.backupModel
		}
		retry.reset()
		var message assistantMessage
		_ = json.Unmarshal(response.Choices[0].Message, &message)
		replyTexts := AssistantTextsToUser(response.Choices[0].Message)
		final := len(message.ToolCalls) == 0
		if err := r.saveReply(ctx, stepID, replyID, response, replyTexts, through, final); err != nil {
			return r.failRun(ctx, through, err)
		}
		// 最终回复已落库，推送已发起。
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
		if r.isDraining() {
			return roundStop, nil
		}
		retry.usingBackup = true
		retry.retries = 0
		return roundRetry, nil
	}
	slog.Error("model request failed", "user_id", r.userID, "attempt", retry.retries+1, "using_backup", retry.usingBackup, "error", err)
	if err := r.abandonAttempt(ctx, stepID, err.Error()); err != nil {
		return r.failRun(ctx, through, err)
	}
	if r.isDraining() {
		return roundStop, nil
	}
	delay := retryBackoff(retry.retries)
	retry.retries++
	select {
	case <-ctx.Done():
		return roundStop, nil
	case <-r.drainDone():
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

// saveReply 在同一租约事务内发布助手消息、交互请求与步骤记账。
func (r *Runner) saveReply(ctx context.Context, stepID, replyID uuid.UUID, response chatResponse, replyTexts []string, through int64, final bool) error {
	// 在用户消息锁外处理模型输出。交互声明不合法时只展示正文，不让错误定义覆盖已有请求。
	replyText := strings.Join(replyTexts, "\n\n")
	lastText := ""
	if len(replyTexts) > 0 {
		lastText = replyTexts[len(replyTexts)-1]
	}
	sources := inlineFileSources(replyText)
	var pushText string
	var interaction *inlineRequest
	if final {
		var err error
		// 扫描整条可见正文以按出现顺序登记独立 Question，同时保持单槽交互必须在回复末尾的约束。
		interaction, err = inlineInteraction(replyText, r.userID, replyID)
		if err != nil {
			slog.Warn("invalid OpenUI interaction", "reply_id", replyID, "error", err)
		} else if interaction == nil {
			pushText = lastText
		} else {
			if interaction.credential != nil {
				// 声明登录不再需要先执行沙箱命令。没有浏览器可供代填时只展示回复，不创建凭据请求。
				available, err := r.sandbox.Available(ctx, r.userID)
				if err != nil {
					return err
				}
				if !available {
					interaction.credential = nil
				}
			}
			if interaction.credential == nil && interaction.form == nil && len(interaction.questions) > 0 {
				pushText = interaction.questions[0].Title
			}
		}
	}
	err := pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		if err := queries.CompleteMainReply(ctx, database.CompleteMainReplyParams{ID: replyID, Content: response.Choices[0].Message, Visible: replyText != "", Sources: sources}); err != nil {
			return err
		}
		if interaction != nil {
			// 独立 Question 各自维护生命周期，不因并发新输入跳过登记，也不覆盖其他未回答问题。
			for _, question := range interaction.questions {
				if err := queries.InsertMessageQuestion(ctx, question); err != nil {
					return err
				}
			}
			// 单槽交互（Form/Confirm/Choice/Credential）在已有更新输入时不开放过时按钮。
			if interaction.credential != nil || interaction.form != nil {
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
	r.clearStreamDraft()
	r.notifyChat()
	if pushText != "" {
		r.notifyPushFinalReply(pushText)
	}
	return nil
}

// notifyPushFinalReply 在一轮最终回复落库后异步投递离线设备通知，正文为清理 Markdown 标记后的纯文本预览。
func (r *Runner) notifyPushFinalReply(replyText string) {
	if r.push == nil {
		return
	}
	r.push.SendAsync(r.userID, push.Payload{
		Title:   "aether",
		Body:    push.ReplyPreview(replyText, push.DefaultReplyPreviewRunes),
		URL:     "/",
		Tag:     "aether-reply",
		Urgency: "normal",
	})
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
	r.resetStream(uuid.Nil)
	r.notifyChat()
	return roundStop, nil
}
