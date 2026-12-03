// 本文件是 agent loop 的请求后阶段：处理本轮的结局。成功就保存回复、必要时在当前租约内立刻执行热压缩并执行工具
// （子助手无工具收尾时落库完成状态供 Main 直接读取）；被新输入取代或遇到临时故障就安排下一轮；其余失败在这里统一收尾。

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/llm"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/modelsettings"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// afterRequest 是请求后阶段的入口：err 是本轮在请求前或请求阶段遇到的错误，为空表示拿到了完整回复。
// 返回值告诉循环主体下一步：本轮完成、原样重来一轮，或结束本次运行；只有失败收尾本身出错才返回错误。
func (r *Runner) afterRequest(ctx context.Context, retry *modelRetry, through int64, stepID, replyID uuid.UUID, response chatResponse, retryable bool, err error) (roundEnd, error) {
	if err == nil {
		retry.reset()
		var message assistantMessage
		_ = json.Unmarshal(response.Choices[0].Message, &message)
		// 子助手在没有后续工具调用时即完成本职工作：保存最终正文并标为 completed。
		if r.subagentID != nil && len(message.ToolCalls) == 0 {
			if err := r.completeSubagent(ctx, stepID, replyID, response, AssistantTextToUser(response.Choices[0].Message)); err != nil {
				return r.failRun(ctx, through, err)
			}
			return roundStop, nil
		}
		if err := r.saveReply(ctx, stepID, replyID, response); err != nil {
			return r.failRun(ctx, through, err)
		}
		// 最终回复已落库并推送聊天；达到热压缩阈值时直接在当前租约内立刻收尾压缩，避免缓存过期或与下轮抢跑。
		if r.subagentID == nil && len(message.ToolCalls) == 0 && response.Usage.PromptTokens != nil && AssistantTextToUser(response.Choices[0].Message) != "" {
			r.maybeHotCompact(ctx, stepID, replyID, *response.Usage.PromptTokens)
		}
		if err := r.executeToolCalls(ctx, stepID, message.ToolCalls); err != nil {
			return r.failRun(ctx, through, err)
		}
		return roundDone, nil
	}
	// 子助手达到 5 分钟上限属于业务超时而非容器停机，需落库 failed 供 Main 读取。
	if r.subagentID != nil && errors.Is(context.Cause(ctx), errSubagentRunTimeout) {
		return r.failRun(ctx, through, errSubagentRunTimeout)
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
	// 空截断仍记为无效响应，但本轮第一次遇到时可以用现有退避补试一次。
	if errors.Is(err, llm.ErrClaudeEmptyMaxTokens) {
		retryable = !retry.sawClaudeEmptyMaxTokens
		retry.sawClaudeEmptyMaxTokens = true
	}
	if retry.budget.Err() != nil {
		err = fmt.Errorf("%w: %w", context.Cause(retry.budget), err)
	}
	if !retryable || retry.retries >= 3 || retry.budget.Err() != nil {
		return r.failRun(ctx, through, err)
	}
	slog.Error("model request failed", "user_id", r.userID, "subagent_id", r.subagentID, "attempt", retry.retries+1, "error", err)
	if err := r.abandonAttempt(ctx, stepID, err.Error()); err != nil {
		return r.failRun(ctx, through, err)
	}
	delay := time.Second << retry.retries
	retry.retries++
	select {
	case <-ctx.Done():
		if r.subagentID != nil && errors.Is(context.Cause(ctx), errSubagentRunTimeout) {
			return r.failRun(ctx, through, errSubagentRunTimeout)
		}
		return roundStop, nil
	case <-retry.budget.Done():
		return r.failRun(ctx, through, context.Cause(retry.budget))
	case <-time.After(delay):
		return roundRetry, nil
	}
}

// abandonAttempt 在租约校验下放弃这一次尝试：撤销未发布的占位，以原因结束这一步；下一轮的尝试会重新开一步。
func (r *Runner) abandonAttempt(ctx context.Context, stepID uuid.UUID, reason string) error {
	return pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		if err := queries.DiscardGeneratingReply(ctx, database.DiscardGeneratingReplyParams{UserID: r.userID, SubagentID: r.subagentID}); err != nil {
			return err
		}
		return queries.FinishStep(ctx, database.FinishStepParams{ID: stepID, Error: &reason})
	})
}

// saveReply 在一个校验租约的事务里完成助手记录与步骤；仅 Main 的非空回复对用户聊天可见并触发实时推送。
func (r *Runner) saveReply(ctx context.Context, stepID, replyID uuid.UUID, response chatResponse) error {
	visible := r.subagentID == nil && AssistantTextToUser(response.Choices[0].Message) != ""
	err := pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		if err := queries.CompleteMainReply(ctx, database.CompleteMainReplyParams{ID: replyID, Content: response.Choices[0].Message, Visible: visible}); err != nil {
			return err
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
	if r.subagentID == nil {
		r.notifyChat()
	}
	return nil
}

// maybeHotCompact 在 Main 交付最终回答后检查是否达到热压缩阈值；未收到取消信号时直接在当前租约内复用热前缀生成摘要。
// 失败只记日志，不影响已交付的回复与后续新消息。
func (r *Runner) maybeHotCompact(ctx context.Context, stepID, replyID uuid.UUID, inputTokens int32) {
	if ctx.Err() != nil {
		return
	}
	compactCtx, cancel := context.WithTimeout(ctx, modelRequestTimeout)
	defer cancel()
	q := database.New(r.databasePool)
	settings, err := modelsettings.LoadRuntime(compactCtx, q)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("load runtime settings for hot compaction failed", "user_id", r.userID, "reply_id", replyID, "error", err)
		}
		return
	}
	if inputTokens < settings.HotCompactAtTokens {
		return
	}
	model, err := q.GetStepModel(compactCtx, stepID)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("load step model for hot compaction failed", "user_id", r.userID, "step_id", stepID, "error", err)
		}
		return
	}
	rows, err := q.ListAgentContextRows(compactCtx, database.ListAgentContextRowsParams{UserID: r.userID})
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("load context for hot compaction failed", "user_id", r.userID, "reply_id", replyID, "error", err)
		}
		return
	}
	// 摘要边界固定在刚交付的这条回答；压缩前或压缩期间到达的新用户消息序号更大，会自动留在新摘要之后。
	replyIndex := slices.IndexFunc(rows, func(row database.ListAgentContextRowsRow) bool { return row.ID == replyID })
	if replyIndex < 0 {
		return
	}
	rows = rows[:replyIndex+1]
	if err := r.compactContext(compactCtx, rows, rows[replyIndex].Sequence, model); err != nil && ctx.Err() == nil && !errors.Is(err, errLostLease) {
		slog.Error("hot compaction failed", "user_id", r.userID, "reply_id", replyID, "error", err)
	}
}

// compactContext 在当前 Main 租约保护下复用旧世代前缀生成热压缩摘要，并与步骤用量原子提交。
func (r *Runner) compactContext(ctx context.Context, rows []database.ListAgentContextRowsRow, through int64, model string) error {
	queries := database.New(r.databasePool)
	request := r.buildAgentRequest(rows, model)
	request.Messages = append(request.Messages, runtimeMessage("compaction", compactInstructions+"\n\n"+compactPrompt))
	var compactStepID uuid.UUID
	err := pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		txQueries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, txQueries); err != nil {
			return err
		}
		var err error
		compactStepID, err = txQueries.StartCompactStep(ctx, database.StartCompactStepParams{
			UserID: r.userID,
			Model:  model,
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
	result, _, err := r.sendModelRequest(ctx, request, "compact")
	if err != nil {
		return fmt.Errorf("compact context: %w", err)
	}
	message := result.Choices[0].Message
	summary := AssistantTextToUser(message)
	if summary == "" || len(parseContextMessage(message).ToolCalls) > 0 {
		return errors.New("compact response must contain summary text without tool calls")
	}
	summaryJSON, _ := json.Marshal(map[string]any{"role": "user", "name": "context_summary", "content": contextSummaryPrompt + summary})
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

// resolveToolCall 解析一条模型工具调用；Main 经 call_tool 发起的延迟调用会在此解包成真实目标工具。
func (r *Runner) resolveToolCall(call toolCall) resolvedToolCall {
	name := call.Function.Name
	arguments := call.Function.Arguments
	if r.subagentID == nil && name == tools.CallToolName {
		targetName, targetArgs, err := tools.ParseDeferredCall(arguments)
		if err != nil {
			return resolvedToolCall{name: name, errText: "Error: " + err.Error()}
		}
		name, arguments = targetName, targetArgs
	}
	tool, ok := r.lookupTool(name)
	if !ok {
		return resolvedToolCall{name: name, errText: "Error: tool not available: " + name}
	}
	return resolvedToolCall{tool: tool, name: name, arguments: arguments, ok: true}
}

// executeToolCalls 并发执行同轮所有工具调用，全部工具默认无序；有先后依赖的步骤由模型分轮调用或在单条命令内串联。
func (r *Runner) executeToolCalls(ctx context.Context, stepID uuid.UUID, calls []toolCall) error {
	resolvedCalls := make([]resolvedToolCall, len(calls))
	for index, call := range calls {
		resolvedCalls[index] = r.resolveToolCall(call)
	}
	var userHelperSlots chan struct{}
	if r.subagentID == nil {
		userHelperSlots = make(chan struct{}, maxConcurrentSubagentsPerUser)
	}
	toolErrors := make([]error, len(calls))
	execute := func(index int) {
		call := calls[index]
		resolved := resolvedCalls[index]
		if r.subagentID == nil && resolved.ok && resolved.name == tools.DelegateResearchName {
			result, err := r.executeDelegateResearch(ctx, stepID, call.ID, resolved.arguments, userHelperSlots)
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, errLostLease) {
					toolErrors[index] = err
					return
				}
				result = "Error: " + err.Error()
			}
			toolErrors[index] = r.saveToolResult(ctx, stepID, call, resolved, result)
			return
		}
		if resolved.ok && resolved.tool.OutsideTransaction {
			result, err := resolved.tool.Execute(ctx, r.toolDeps, nil, r.userID, resolved.arguments)
			if err != nil {
				if ctx.Err() != nil {
					toolErrors[index] = err
					return
				}
				result = "Error: " + err.Error()
			}
			toolErrors[index] = r.saveToolResult(ctx, stepID, call, resolved, result)
			return
		}
		toolErrors[index] = r.executeDatabaseToolAndSaveResult(ctx, stepID, call, resolved)
	}
	var waitGroup sync.WaitGroup
	for index := range resolvedCalls {
		waitGroup.Go(func() { execute(index) })
	}
	waitGroup.Wait()
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	for _, err := range toolErrors {
		if err != nil {
			return err
		}
	}
	return nil
}

// toolResultContent 把一个工具调用的结果写成原生 tool 消息，靠 tool_call_id 与调用对应。
// Main 的 UserVisibleParts 工具（如 sandbox_send_file）成功时附带展示用的 parts 并标为对聊天可见。
func (r *Runner) toolResultContent(call toolCall, resolved resolvedToolCall, result string) ([]byte, *string, bool, error) {
	var content any = result
	trimmed := strings.TrimSpace(result)
	if r.subagentID == nil && resolved.ok && resolved.tool.UserVisibleParts && strings.HasPrefix(trimmed, "{") {
		var visible struct {
			Content string          `json:"content"`
			Parts   json.RawMessage `json:"parts"`
		}
		if json.Unmarshal([]byte(trimmed), &visible) == nil && len(visible.Parts) > 0 {
			sender := "main"
			encoded, err := json.Marshal(map[string]any{"role": "tool", "tool_call_id": call.ID, "content": visible.Content, "parts": visible.Parts})
			return encoded, &sender, true, err
		}
	}
	if resolved.ok && resolved.tool.ContentArray && strings.HasPrefix(trimmed, "[") {
		content = json.RawMessage(trimmed)
	}
	encoded, err := json.Marshal(map[string]any{"role": "tool", "tool_call_id": call.ID, "content": content})
	return encoded, nil, false, err
}

// saveToolResult 在校验租约后保存单个工具的回执；Subagent 只锁自身记录，不阻塞用户的主聊天写入。
func (r *Runner) saveToolResult(ctx context.Context, stepID uuid.UUID, call toolCall, resolved resolvedToolCall, result string) error {
	content, sender, visible, err := r.toolResultContent(call, resolved, result)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		return queries.InsertAgentMessage(ctx, database.InsertAgentMessageParams{
			UserID:     r.userID,
			SubagentID: r.subagentID,
			Role:       "tool",
			Content:    content,
			StepID:     &stepID,
			Sender:     sender,
			Visible:    visible,
		})
	})
	if err != nil {
		return err
	}
	if r.subagentID == nil {
		r.notifyChat()
	}
	return nil
}

// executeDatabaseTool 执行与回执同一事务的工具；未登记、参数非法或当前角色无权使用的调用返回工具错误，让模型可以改口。
func (r *Runner) executeDatabaseTool(ctx context.Context, queries *database.Queries, resolved resolvedToolCall) (string, error) {
	if !resolved.ok {
		return resolved.errText, nil
	}
	return resolved.tool.Execute(ctx, r.toolDeps, queries, r.userID, resolved.arguments)
}

// executeDatabaseToolAndSaveResult 在一个校验租约的事务里执行单个数据库工具并保存它的回执，提交后发出聊天通知。
func (r *Runner) executeDatabaseToolAndSaveResult(ctx context.Context, stepID uuid.UUID, call toolCall, resolved resolvedToolCall) error {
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
		content, sender, visible, err := r.toolResultContent(call, resolved, result)
		if err != nil {
			return err
		}
		return queries.InsertAgentMessage(ctx, database.InsertAgentMessageParams{
			UserID:     r.userID,
			SubagentID: r.subagentID,
			Role:       "tool",
			Content:    content,
			StepID:     &stepID,
			Sender:     sender,
			Visible:    visible,
		})
	})
	if err != nil {
		return err
	}
	if r.subagentID == nil {
		r.notifyChat()
	}
	return nil
}

// failRun 是失败的统一出口：子助手落库失败原因供 Main 读取；Main 则在没有更新输入时记下失败边界停住重试。
func (r *Runner) failRun(ctx context.Context, through int64, cause error) (roundEnd, error) {
	if r.subagentID != nil {
		if errors.Is(cause, errLostLease) || (ctx.Err() != nil && !errors.Is(context.Cause(ctx), errSubagentRunTimeout)) {
			return roundStop, nil
		}
		return r.failSubagent(cause)
	}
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
		if err := queries.DiscardGeneratingReply(cleanup, database.DiscardGeneratingReplyParams{UserID: r.userID}); err != nil {
			return err
		}
		rows, err := queries.ListAgentContextRows(cleanup, database.ListAgentContextRowsParams{UserID: r.userID})
		if err != nil {
			return err
		}
		calls, stepID := pendingToolCalls(rows)
		for _, call := range calls {
			content, _, _, err := r.toolResultContent(call, r.resolveToolCall(call), "Error: execution was interrupted before this tool call completed.")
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
