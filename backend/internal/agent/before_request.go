// 本文件是 agent loop 的请求前阶段：收拾上次中断残留、补跑缺回执的工具，
// 再读账号个人模型设置、开步骤，并组装这一次的模型请求。

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
	_ "time/tzdata"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/modelsettings"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/skills"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// beforeRequest 是请求前阶段的入口：把 Main 的数据库状态整理到可以发请求，开一条步骤，再产出这一次的请求。
// through 随本轮实际读到的消息更新，失败时由请求后阶段据此停住；准备失败时已开的步骤交给失败收尾结束。
func (r *Runner) beforeRequest(ctx context.Context, retry *modelRetry, through *int64) (modelRequest, uuid.UUID, error) {
	queries := database.New(r.databasePool)
	// 在校验本轮租约代数的短事务内收拾上次中断留下的记录，防止已失去租约的旧实例误清接管实例正在运行的步骤；
	// 必须排在开新步骤之前，否则新步骤也会被标成中断。
	err := pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		txQueries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, txQueries); err != nil {
			return err
		}
		if err := txQueries.DiscardGeneratingReply(ctx, r.userID); err != nil {
			return fmt.Errorf("recover incomplete reply: %w", err)
		}
		interrupted := "interrupted before the step finished"
		if err := txQueries.FailUnfinishedSteps(ctx, database.FailUnfinishedStepsParams{UserID: r.userID, Error: &interrupted}); err != nil {
			return fmt.Errorf("recover unfinished steps: %w", err)
		}
		return nil
	})
	if err != nil {
		return modelRequest{}, uuid.Nil, err
	}
	// 进程中断时可能停在一批工具中间：先补跑没有回执的工具，请求里才不会出现没有回执的调用。
	rows, err := queries.ListAgentContextRows(ctx, r.userID)
	if err != nil {
		return modelRequest{}, uuid.Nil, err
	}
	for _, row := range rows {
		*through = max(*through, row.Sequence)
	}
	if calls, stepID := pendingToolCalls(rows); len(calls) > 0 {
		for _, row := range rows {
			if row.StepID != nil && *row.StepID == stepID && parseContextMessage(row.Content).Role == "assistant" {
				*through = row.Sequence
				break
			}
		}
		if err := r.executeToolCalls(ctx, stepID, calls); err != nil {
			return modelRequest{}, uuid.Nil, err
		}
		rows, err = queries.ListAgentContextRows(ctx, r.userID)
		if err != nil {
			return modelRequest{}, uuid.Nil, err
		}
		for _, row := range rows {
			*through = max(*through, row.Sequence)
		}
	}
	// 在开步骤前确定本轮模型与采集能力可见性；主模型耗尽重试并切入兜底状态时，这一步改用个人备用模型。
	settings, err := modelsettings.LoadUser(retry.budget, queries, r.userID)
	if err != nil {
		return modelRequest{}, uuid.Nil, err
	}
	hasCollector, err := queries.HasCollectorAccess(retry.budget, r.userID)
	if err != nil {
		return modelRequest{}, uuid.Nil, err
	}
	skillIndex, err := skills.ListEffectiveIndex(retry.budget, queries, r.userID)
	if err != nil {
		return modelRequest{}, uuid.Nil, err
	}
	retry.mainModel = settings.MainModel
	retry.backupModel = settings.BackupModel
	model := settings.MainModel
	if retry.usingBackup && settings.BackupModel != "" {
		model = settings.BackupModel
	}
	var stepID uuid.UUID
	err = pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		txQueries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, txQueries); err != nil {
			return err
		}
		var err error
		stepID, err = txQueries.StartStep(ctx, database.StartStepParams{
			UserID: r.userID,
			Model:  model,
		})
		return err
	})
	if err != nil {
		return modelRequest{}, uuid.Nil, err
	}
	request := r.buildAgentRequest(rows, model, hasCollector, skillIndex)
	*through = request.InputSequence
	return request, stepID, nil
}

// silentToolRoundsBeforeReminder 是从最近一条用户消息或 Main 的可见正文算起，连续多少轮只调工具后插入一次进度提醒。
const silentToolRoundsBeforeReminder = 4

// parsedContextMessage 是组装上下文时从一条已存消息里读出的共用字段。
type parsedContextMessage struct {
	Name       string          `json:"name"`
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	Timezone   string          `json:"timezone"`
	ToolCalls  []toolCall      `json:"tool_calls"`
	ToolCallID string          `json:"tool_call_id"`
}

// parseContextMessage 解析一条已存消息；内容由写入方保证形状，这里只做组装所需的读取。
func parseContextMessage(raw json.RawMessage) parsedContextMessage {
	var message parsedContextMessage
	_ = json.Unmarshal(raw, &message)
	return message
}

// runtimeMessage 生成一条运行时注入的不可见 user 消息，用 name 标明用途；它只存在于请求里，不落库。
func runtimeMessage(name, content string) json.RawMessage {
	raw, _ := json.Marshal(map[string]string{"role": "user", "name": name, "content": content})
	return raw
}

// requestMessage 把一条已存消息转成请求中的原生消息：只删前端展示与时区元信息字段，正文、工具调用与渠道原生字段原样保留。
func requestMessage(row database.ListAgentContextRowsRow) json.RawMessage {
	var message map[string]json.RawMessage
	_ = json.Unmarshal(row.Content, &message)
	delete(message, "user_text")
	delete(message, "quotes")
	delete(message, "image_names")
	delete(message, "parts")
	delete(message, "timezone")
	raw, _ := json.Marshal(message)
	return raw
}

// formatCurrentTime 按消息记录时的 IANA 时区格式化当前时间标记；旧消息或无时区时保持 UTC，避免破坏存量前缀缓存。
func formatCurrentTime(createdAt time.Time, timezone string) string {
	if timezone != "" && timezone != "Local" {
		if loc, err := time.LoadLocation(timezone); err == nil {
			return fmt.Sprintf(currentLocalTimePrompt, createdAt.In(loc).Format(time.RFC3339), timezone)
		}
	}
	return fmt.Sprintf(currentTimePrompt, createdAt.UTC().Format(time.RFC3339))
}

// assembleMessages 按组装规则把当前世代的消息排成请求顺序，普通请求与压缩请求共用：
// 每个工具调用的回执紧跟在它的 assistant 之后；用户本人消息后附时间，连续 4 轮无正文工具调用后插进度提醒。
func assembleMessages(rows []database.ListAgentContextRowsRow) []json.RawMessage {
	results := map[string]json.RawMessage{}
	for _, row := range rows {
		if message := parseContextMessage(row.Content); message.Role == "tool" {
			results[message.ToolCallID] = requestMessage(row)
		}
	}
	messages := []json.RawMessage{}
	silentToolRounds := 0
	for _, row := range rows {
		message := parseContextMessage(row.Content)
		switch message.Role {
		case "tool":
			continue
		case "user":
			messages = append(messages, requestMessage(row))
			if row.Sender != nil && *row.Sender == "user" {
				messages = append(messages, runtimeMessage(currentTimeMessageName, formatCurrentTime(row.CreatedAt, message.Timezone)))
				silentToolRounds = 0
			}
		case "assistant":
			messages = append(messages, requestMessage(row))
			for _, call := range message.ToolCalls {
				messages = append(messages, results[call.ID])
			}
			if AssistantTextToUser(row.Content) != "" {
				silentToolRounds = 0
				continue
			}
			if len(message.ToolCalls) == 0 {
				continue
			}
			silentToolRounds++
			if silentToolRounds == silentToolRoundsBeforeReminder {
				messages = append(messages, runtimeMessage(progressReminderMessageName, progressReminder))
				silentToolRounds = 0
			}
		}
	}
	return messages
}

// contextGeneration 以最新摘要序号标识世代，首次压缩前使用 0。
func contextGeneration(rows []database.ListAgentContextRowsRow) int64 {
	if len(rows) > 0 && rows[0].IsSummary {
		return rows[0].Sequence
	}
	return 0
}

// requestSessionID 按用户与上下文世代生成稳定的 OpenRouter 会话 ID。
func (r *Runner) requestSessionID(rows []database.ListAgentContextRowsRow) string {
	return fmt.Sprintf("main:%s:%d", r.userID.String(), contextGeneration(rows))
}

// buildAgentRequest 填充 Main 系统提示词、对话历史与常驻工具定义，打包成完整请求；
// 是否存在归档历史直接由当前世代判定，保证首次热压缩与前序请求前缀一致。
func (r *Runner) buildAgentRequest(rows []database.ListAgentContextRowsRow, model string, hasCollector bool, skillIndex []skills.IndexEntry) modelRequest {
	var inputSequence int64
	for _, row := range rows {
		inputSequence = max(inputSequence, row.Sequence)
	}
	hasArchivedHistory := contextGeneration(rows) > 0
	return modelRequest{
		InputSequence: inputSequence,
		System:        MainInstructionsFor(hasCollector, hasArchivedHistory, skillIndex),
		SessionID:     r.requestSessionID(rows),
		Model:         model,
		Messages:      assembleMessages(rows),
		Tools:         tools.Definitions(hasCollector, hasArchivedHistory),
	}
}

// pendingToolCalls 从消息尾部找出最后一条 assistant 里还没有回执的工具调用，连同产生它的步骤一起返回。
func pendingToolCalls(rows []database.ListAgentContextRowsRow) ([]toolCall, uuid.UUID) {
	answered := map[string]bool{}
	for index := len(rows) - 1; index >= 0; index-- {
		message := parseContextMessage(rows[index].Content)
		if message.Role == "tool" {
			answered[message.ToolCallID] = true
			continue
		}
		if message.Role != "assistant" {
			continue
		}
		pending := []toolCall{}
		for _, call := range message.ToolCalls {
			if !answered[call.ID] {
				pending = append(pending, call)
			}
		}
		return pending, *rows[index].StepID
	}
	return nil, uuid.Nil
}
