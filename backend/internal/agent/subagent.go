// 本文件承载同步只读调研子助手（delegate_research）的运行时逻辑：工具边界隔离、单用户与容器两级并发排队、
// 按 (parent_step_id, tool_call_id) 幂等创建与断点续跑，以及完成/失败/孤儿清理落库。

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	subagentRunTimeout            = 5 * time.Minute
	maxConcurrentSubagentsPerUser = 5
)

// errSubagentRunTimeout 标明同步只读子助手从最初创建时间起算已满 5 分钟上限，需标为 failed 并将原因返给 Main。
var errSubagentRunTimeout = errors.New("research assistant exceeded 5 minute execution limit")

// delegateResearchResult 是 delegate_research 返给 Main 的结构化工具结果，保留 subagent_id 供管理看板跳转查看轨迹。
type delegateResearchResult struct {
	SubagentID uuid.UUID `json:"subagent_id"`
	Answer     string    `json:"answer,omitempty"`
	Error      string    `json:"error,omitempty"`
}

// preparedResearch 描述一次 delegate_research 在 1ms 短事务内查表/建行后的状态：若 done 为真则直接复用已落库结果。
type preparedResearch struct {
	subagentID uuid.UUID
	leaseEpoch int64
	startedAt  time.Time
	done       bool
	result     delegateResearchResult
}

// toolDefinitions 按当前 Runner 身份返回 Main 全量工具或子助手只读工具定义。
func (r *Runner) toolDefinitions() []json.RawMessage {
	if r.subagentID != nil {
		return tools.SubagentDefinitions()
	}
	return tools.Definitions()
}

// lookupTool 按当前 Runner 身份查找允许调用的工具，物理阻止子助手调用越权工具。
func (r *Runner) lookupTool(name string) (tools.Tool, bool) {
	if r.subagentID != nil {
		return tools.SubagentByName(name)
	}
	return tools.ByName(name)
}

// acquireSlot 占用一个并发名额，名额满时在队列中阻塞等待；外层上下文取消（停机或丢租约）时立即返回原因。
func acquireSlot(ctx context.Context, slots chan struct{}) error {
	if slots == nil {
		return nil
	}
	select {
	case slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// releaseSlot 归还先前占用的并发名额。
func releaseSlot(slots chan struct{}) {
	if slots != nil {
		<-slots
	}
}

// executeDelegateResearch 在事务外同步执行或断点续跑一次 delegate_research：先按单用户 5 并发与容器子助手池排队，
// 再按 (parentStepID, toolCallID) 查找/创建记录并原地运行只读子助手；外层停机或失租约时静默返回让接管实例续跑。
func (r *Runner) executeDelegateResearch(ctx context.Context, parentStepID uuid.UUID, toolCallID, rawArguments string, userSlots chan struct{}) (string, error) {
	question, title, err := tools.ParseDelegateResearch(rawArguments)
	if err != nil {
		return "Error: " + err.Error(), nil
	}
	if err := acquireSlot(ctx, userSlots); err != nil {
		return "", err
	}
	defer releaseSlot(userSlots)

	var containerSlots chan struct{}
	if r.manager != nil {
		containerSlots = r.manager.helperSlots
	}
	if err := acquireSlot(ctx, containerSlots); err != nil {
		return "", err
	}
	defer releaseSlot(containerSlots)

	prepared, err := r.prepareDelegateResearch(ctx, parentStepID, toolCallID, title, question)
	if err != nil {
		return "", err
	}
	if prepared.done {
		return encodeDelegateResearchResult(prepared.result)
	}

	subID := prepared.subagentID
	child := &Runner{
		manager:      r.manager,
		databasePool: r.databasePool,
		redisClient:  r.redisClient,
		modelClient:  r.modelClient,
		toolDeps:     r.toolDeps,
		services:     r.services,
		userID:       r.userID,
		subagentID:   &subID,
		startedAt:    prepared.startedAt,
		leaseEpoch:   prepared.leaseEpoch,
	}
	runErr := child.run(ctx)
	if ctx.Err() != nil {
		return "", context.Cause(ctx)
	}
	if errors.Is(runErr, errLostLease) {
		return "", errLostLease
	}
	if runErr != nil {
		return "", runErr
	}

	final, err := database.New(r.databasePool).GetSubagentForUser(ctx, database.GetSubagentForUserParams{
		UserID: r.userID,
		ID:     subID,
	})
	if err != nil {
		return "", err
	}
	switch final.Status {
	case "completed":
		return encodeDelegateResearchResult(delegateResearchResult{
			SubagentID: subID,
			Answer:     derefString(final.Output),
		})
	case "failed", "cancelled":
		return encodeDelegateResearchResult(delegateResearchResult{
			SubagentID: subID,
			Error:      nonEmptyString(final.Error, "research assistant failed"),
		})
	default:
		// 子助手正常返回但状态仍为 running，说明执行期间被新实例递增代数取代，当前 Main 也应静默退出。
		return "", errLostLease
	}
}

// prepareDelegateResearch 在短事务内校验 Main 租约并按 (parentStepID, toolCallID) 幂等查表或建行：
// 已终态直接复用结果，running 状态则按固定锁序（先用户锁、后子助手锁）递增代数准备断点续跑。
func (r *Runner) prepareDelegateResearch(ctx context.Context, parentStepID uuid.UUID, toolCallID, title, question string) (preparedResearch, error) {
	var prepared preparedResearch
	err := pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		existing, err := queries.GetSubagentByToolCall(ctx, database.GetSubagentByToolCallParams{
			UserID:       r.userID,
			ParentStepID: &parentStepID,
			ToolCallID:   &toolCallID,
		})
		if err == nil {
			switch existing.Status {
			case "completed":
				prepared = preparedResearch{
					subagentID: existing.ID,
					done:       true,
					result: delegateResearchResult{
						SubagentID: existing.ID,
						Answer:     derefString(existing.Output),
					},
				}
				return nil
			case "failed", "cancelled":
				prepared = preparedResearch{
					subagentID: existing.ID,
					done:       true,
					result: delegateResearchResult{
						SubagentID: existing.ID,
						Error:      nonEmptyString(existing.Error, "research assistant failed"),
					},
				}
				return nil
			default:
				if err := queries.LockSubagent(ctx, existing.ID); err != nil {
					return err
				}
				claimed, err := queries.ClaimSubagentLeaseEpoch(ctx, existing.ID)
				if err != nil {
					return err
				}
				prepared = preparedResearch{
					subagentID: existing.ID,
					leaseEpoch: claimed.LeaseEpoch,
					startedAt:  claimed.StartedAt,
				}
				return nil
			}
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		created, err := queries.CreateSubagent(ctx, database.CreateSubagentParams{
			UserID:       r.userID,
			Title:        title,
			ParentStepID: &parentStepID,
			ToolCallID:   &toolCallID,
		})
		if err != nil {
			return err
		}
		initialContent, err := json.Marshal(map[string]string{"role": "user", "content": question})
		if err != nil {
			return err
		}
		sender := "main"
		if err := queries.InsertAgentMessage(ctx, database.InsertAgentMessageParams{
			UserID:     r.userID,
			SubagentID: &created.ID,
			Role:       "user",
			Content:    initialContent,
			Sender:     &sender,
			Visible:    false,
		}); err != nil {
			return err
		}
		prepared = preparedResearch{
			subagentID: created.ID,
			leaseEpoch: created.LeaseEpoch,
			startedAt:  created.StartedAt,
		}
		return nil
	})
	return prepared, err
}

// cleanupOrphanSubagents 在 Main 请求前清理不再属于本轮待补跑列表的残留 running 子助手（含升级前遗留的后台任务）。
func (r *Runner) cleanupOrphanSubagents(ctx context.Context, pendingStepID uuid.UUID, pendingCalls []toolCall) error {
	keepCallIDs := []string{}
	for _, call := range pendingCalls {
		resolved := r.resolveToolCall(call)
		if resolved.ok && resolved.name == tools.DelegateResearchName && call.ID != "" {
			keepCallIDs = append(keepCallIDs, call.ID)
		}
	}
	var keepStepID *uuid.UUID
	if len(keepCallIDs) > 0 && pendingStepID != uuid.Nil {
		keepStepID = &pendingStepID
	}

	const orphanReason = "interrupted before completion"
	return pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		orphanIDs, err := queries.FailOrphanRunningSubagents(ctx, database.FailOrphanRunningSubagentsParams{
			UserID:          r.userID,
			Error:           orphanReason,
			KeepStepID:      keepStepID,
			KeepToolCallIds: keepCallIDs,
		})
		if err != nil {
			return fmt.Errorf("clean up orphan subagents: %w", err)
		}
		reason := orphanReason
		for _, orphanID := range orphanIDs {
			id := orphanID
			if err := queries.LockSubagent(ctx, id); err != nil {
				return err
			}
			if err := queries.DiscardGeneratingReply(ctx, database.DiscardGeneratingReplyParams{UserID: r.userID, SubagentID: &id}); err != nil {
				return err
			}
			if err := queries.FailUnfinishedSteps(ctx, database.FailUnfinishedStepsParams{UserID: r.userID, SubagentID: &id, Error: &reason}); err != nil {
				return err
			}
		}
		return nil
	})
}

// completeSubagent 在单一事务内仅锁自身记录，保存最终回复、结束步骤并将子助手标为 completed。
func (r *Runner) completeSubagent(ctx context.Context, stepID, replyID uuid.UUID, response chatResponse, outputText string) error {
	return pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, queries); err != nil {
			return err
		}
		if err := queries.CompleteMainReply(ctx, database.CompleteMainReplyParams{
			ID:      replyID,
			Content: response.Choices[0].Message,
			Visible: false,
		}); err != nil {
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
		affected, err := queries.CompleteSubagent(ctx, database.CompleteSubagentParams{
			SubagentID: *r.subagentID,
			Output:     outputText,
		})
		if err != nil {
			return err
		}
		if affected != 1 {
			return errLostLease
		}
		return nil
	})
}

// failSubagent 在子助手耗尽重试、遇到不可重试错误或达到 5 分钟上限时，仅锁自身记录落库失败原因供 Main 读取。
func (r *Runner) failSubagent(cause error) (roundEnd, error) {
	cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := pgx.BeginFunc(cleanup, r.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := r.lockAndVerifyLease(cleanup, queries); err != nil {
			return err
		}
		if err := queries.DiscardGeneratingReply(cleanup, database.DiscardGeneratingReplyParams{UserID: r.userID, SubagentID: r.subagentID}); err != nil {
			return err
		}
		rows, err := queries.ListAgentContextRows(cleanup, database.ListAgentContextRowsParams{UserID: r.userID, SubagentID: r.subagentID})
		if err != nil {
			return err
		}
		calls, stepID := pendingToolCalls(rows)
		for _, call := range calls {
			content, _, _, err := r.toolResultContent(call, r.resolveToolCall(call), "Error: execution was interrupted before this tool call completed.")
			if err != nil {
				return err
			}
			if err := queries.InsertAgentMessage(cleanup, database.InsertAgentMessageParams{
				UserID:     r.userID,
				SubagentID: r.subagentID,
				Role:       "tool",
				Content:    content,
				StepID:     &stepID,
			}); err != nil {
				return err
			}
		}
		errorText := cause.Error()
		if err := queries.FailUnfinishedSteps(cleanup, database.FailUnfinishedStepsParams{
			UserID:     r.userID,
			SubagentID: r.subagentID,
			Error:      &errorText,
		}); err != nil {
			return err
		}
		affected, err := queries.FailSubagent(cleanup, database.FailSubagentParams{
			SubagentID: *r.subagentID,
			Error:      errorText,
		})
		if err != nil {
			return err
		}
		if affected != 1 {
			return errLostLease
		}
		return nil
	})
	if errors.Is(err, errLostLease) {
		return roundStop, nil
	}
	slog.Error("subagent run failed", "user_id", r.userID, "subagent_id", *r.subagentID, "error", cause)
	if err != nil {
		return roundStop, fmt.Errorf("save subagent failure: %w", err)
	}
	return roundStop, nil
}

// encodeDelegateResearchResult 将子助手最终结果编码为返给 Main 的 JSON 工具回执。
func encodeDelegateResearchResult(result delegateResearchResult) (string, error) {
	encoded, err := json.Marshal(result)
	return string(encoded), err
}

// derefString 将可空字符串指针转为普通字符串。
func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// nonEmptyString 返回去空白后的非空字符串指针内容，空时回退到给定默认值。
func nonEmptyString(value *string, fallback string) string {
	if value != nil && strings.TrimSpace(*value) != "" {
		return *value
	}
	return fallback
}
