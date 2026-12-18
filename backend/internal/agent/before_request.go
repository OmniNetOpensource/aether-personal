// 本文件是 agent loop 的请求前阶段：收拾上次中断残留、为未完成 bash 补写 interrupted 回执（绝不重跑）、按需在发请求前执行
// 上下文自动压缩（200k 运行中硬兜底 / 80k 且距上轮 ≥25m 压旧留新），再读账号个人模型设置、开步骤，并组装这一次的模型请求。

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"
	_ "time/tzdata"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/modelsettings"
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
	// 进程中断时可能停在工具执行中间：未完成调用绝不盲目重跑，统一补写中断回执让模型先核对现场状态。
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
		if err := r.writeInterruptedToolReceipts(ctx, stepID, calls); err != nil {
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
	// 发主请求前统一检查是否达到自动压缩条件：200k 运行中硬兜底，或 80k 且距上一轮结束已满 25 分钟时压旧留新。
	compacted, err := r.maybeCompactBeforeRequest(ctx, rows)
	if err != nil {
		return modelRequest{}, uuid.Nil, err
	}
	if compacted {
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
	memoryRoot, err := loadMemoryRoot(retry.budget, queries, r.userID)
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
	request := r.buildAgentRequest(rows, model, hasCollector, memoryRoot)
	*through = request.InputSequence
	return request, stepID, nil
}

// loadMemoryRoot 读取当前用户的根记忆文件 /memories/memory.md；尚未生成记忆文件时返回空串，其余查询错误向上抛出。
func loadMemoryRoot(ctx context.Context, queries *database.Queries, userID uuid.UUID) (string, error) {
	content, err := queries.GetMemoryFile(ctx, database.GetMemoryFileParams{
		UserID: userID,
		Path:   MemoryRootPath,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("load root memory: %w", err)
	}
	return content, nil
}

// writeInterruptedToolReceipts 在校验租约的单一事务内为上次中断残留的工具调用补写中断回执，防止崩溃重启后误重跑有副作用命令。
func (r *Runner) writeInterruptedToolReceipts(ctx context.Context, stepID uuid.UUID, calls []toolCall) error {
	err := pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		txQueries := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, txQueries); err != nil {
			return err
		}
		for _, call := range calls {
			receipt := "Error: execution was interrupted before this tool call completed."
			if call.Function.Name == bashToolName {
				receipt = interruptedBashReceipt
			}
			content, err := encodeToolResultMessage(call.ID, receipt, false)
			if err != nil {
				return err
			}
			if err := txQueries.InsertAgentMessage(ctx, database.InsertAgentMessageParams{
				UserID:  r.userID,
				Role:    "tool",
				Content: content,
				StepID:  &stepID,
				Visible: false,
			}); err != nil {
				return err
			}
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
// 每个工具调用的回执紧跟在它的 assistant 之后；用户本人消息后附时间。
func assembleMessages(rows []database.ListAgentContextRowsRow) []json.RawMessage {
	results := map[string]json.RawMessage{}
	for _, row := range rows {
		if message := parseContextMessage(row.Content); message.Role == "tool" {
			results[message.ToolCallID] = requestMessage(row)
		}
	}
	messages := []json.RawMessage{}
	for _, row := range rows {
		message := parseContextMessage(row.Content)
		switch message.Role {
		case "tool":
			continue
		case "user":
			messages = append(messages, requestMessage(row))
			if row.Sender != nil && *row.Sender == "user" {
				messages = append(messages, runtimeMessage(currentTimeMessageName, formatCurrentTime(row.CreatedAt, message.Timezone)))
			}
		case "assistant":
			messages = append(messages, requestMessage(row))
			for _, call := range message.ToolCalls {
				messages = append(messages, results[call.ID])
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

// buildAgentRequest 填充 Main 系统提示词、对话历史与工具定义，打包成完整请求；
// 按当前生效模型解析 $DISPLAY_DIR 能力清单并将根记忆追加在末尾，保证常规请求与压缩请求的前缀完全一致。
func (r *Runner) buildAgentRequest(rows []database.ListAgentContextRowsRow, model string, hasCollector bool, memoryRoot string) modelRequest {
	var inputSequence int64
	for _, row := range rows {
		inputSequence = max(inputSequence, row.Sequence)
	}
	hasArchivedHistory := contextGeneration(rows) > 0
	displayCaps := DisplayCapabilitiesFor(model)
	return modelRequest{
		InputSequence: inputSequence,
		System:        MainInstructionsFor(hasCollector, hasArchivedHistory, displayCaps, memoryRoot),
		SessionID:     r.requestSessionID(rows),
		Model:         model,
		Messages:      assembleMessages(rows),
		Tools:         bashToolDefinitions,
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

const (
	// idleCompactAtTokens 与 idleCompactAfter 控制空闲回归时的自动压缩条件：上一步输入达 80k 且距上一轮结束满 25 分钟时压旧留新。
	idleCompactAtTokens int32 = 80000
	idleCompactAfter          = 25 * time.Minute
	// runtimeCompactAtTokens 是连续对话或长工具链的运行中硬兜底压缩线，防止上下文无限膨胀。
	runtimeCompactAtTokens int32 = 200000
	// idleCompactKeepMaxTurns 与 idleCompactKeepMaxBytes 控制空闲压旧留新时保留尾部原文的轮次与字节上限，
	// 既避免刚聊完就断片，也防止留尾过大导致下一轮立刻再次撞上 80k 触发线。
	idleCompactKeepMaxTurns = 2
	idleCompactKeepMaxBytes = 40 * 1024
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

// selectIdleCompactionCut 为空闲回归压缩选择“压旧留新”的严格前缀切分点：
// 优先保留上一轮历史尾部最近 2 轮完整原文（其次退到 1 轮），前提是待压缩段包含非摘要消息、尾段不超过 40 KiB 且不超过整代一半、
// 且切分边界不拆散任何工具调用对；不满足时回退为压缩整个上一轮历史前缀。
func selectIdleCompactionCut(rows []database.ListAgentContextRowsRow) (cutIndex int, keptTail bool) {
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
		if message.Role == "user" {
			turnStarts = append(turnStarts, index)
		}
	}
	if len(turnStarts) <= 1 {
		return fullCut, false
	}
	totalBytes := sumContextRowBytes(rows)
	maxKeep := min(idleCompactKeepMaxTurns, len(turnStarts)-1)
	for keepTurns := maxKeep; keepTurns >= 1; keepTurns-- {
		tailStart := turnStarts[len(turnStarts)-keepTurns]
		candidate := tailStart - 1
		if candidate < firstNonSummary {
			continue
		}
		tailBytes := sumContextRowBytes(rows[tailStart:])
		if tailBytes > idleCompactKeepMaxBytes || tailBytes*2 > totalBytes {
			continue
		}
		if !isCleanCompactionBoundary(rows, candidate) {
			continue
		}
		return candidate, true
	}
	return fullCut, false
}

// maybeCompactBeforeRequest 在请求前统一检查当前世代是否满足压缩条件：
// 1）上一步输入 ≥ 200k：硬兜底全压到上一轮末尾（含连续工具回执），保护本次新输入原文；
// 2）上一步输入 ≥ 80k 且距上一轮结束 ≥ 25 分钟：压旧留新（保留最近 1–2 轮旧原文与本次新输入）。
// 仅在上下文取消或租约失效时返回错误中止本轮，其余失败记日志后沿用原上下文继续。
func (r *Runner) maybeCompactBeforeRequest(ctx context.Context, rows []database.ListAgentContextRowsRow) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	assistantIndex := -1
	var lastAssistant parsedContextMessage
	for index := len(rows) - 1; index >= 0; index-- {
		message := parseContextMessage(rows[index].Content)
		if message.Role == "assistant" && rows[index].StepID != nil {
			assistantIndex = index
			lastAssistant = message
			break
		}
	}
	if assistantIndex < 0 {
		return false, nil
	}
	stepID := *rows[assistantIndex].StepID

	compactEndIndex := assistantIndex
	if len(lastAssistant.ToolCalls) > 0 {
		lastToolIndex := assistantIndex
		for index := assistantIndex + 1; index < len(rows); index++ {
			if rows[index].StepID != nil && *rows[index].StepID == stepID {
				lastToolIndex = index
			}
		}
		if lastToolIndex == assistantIndex {
			return false, nil
		}
		// 若并发写回执期间夹进了其他消息（如用户新输入），本轮跳过压缩以免将未读原文或图片吞进摘要。
		for index := assistantIndex + 1; index < lastToolIndex; index++ {
			if rows[index].StepID == nil || *rows[index].StepID != stepID {
				return false, nil
			}
		}
		compactEndIndex = lastToolIndex
	}

	compactCtx, cancel := context.WithTimeout(ctx, modelRequestTimeout)
	defer cancel()
	usage, err := database.New(r.databasePool).GetStepUsage(compactCtx, stepID)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		slog.Error("load step usage for compaction failed", "user_id", r.userID, "step_id", stepID, "error", err)
		return false, nil
	}
	if usage.InputTokens == nil {
		return false, nil
	}
	runtimeDue := *usage.InputTokens >= runtimeCompactAtTokens
	idleDue := !runtimeDue && *usage.InputTokens >= idleCompactAtTokens && time.Since(rows[compactEndIndex].CreatedAt) >= idleCompactAfter
	if !runtimeDue && !idleDue {
		return false, nil
	}

	historyRows := rows[:compactEndIndex+1]
	targetRows := historyRows
	through := rows[compactEndIndex].Sequence
	prompt := runtimeCompactPrompt
	summaryPrefix := runtimeContextSummaryPrompt
	if idleDue {
		cutIndex, keptTail := selectIdleCompactionCut(historyRows)
		targetRows = historyRows[:cutIndex+1]
		through = historyRows[cutIndex].Sequence
		prompt = idleCompactPrompt
		if keptTail {
			prompt += "\n\n" + idleCompactPartialTailNote
		}
		summaryPrefix = idleContextSummaryPrompt
	}

	// 上一轮流式输出可能将租约状态留在“正在回复”，压缩前切回默认思考文案避免前端误展示。
	r.setStatus(DefaultThinkingStatus)
	if err := r.compactContext(compactCtx, targetRows, through, usage.Model, prompt, summaryPrefix); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if errors.Is(err, errLostLease) {
			return false, err
		}
		slog.Error("before-request compaction failed", "user_id", r.userID, "step_id", stepID, "idle_due", idleDue, "error", err)
		return false, nil
	}
	return true, nil
}

// compactContext 在当前 Main 租约保护下复用旧世代前缀生成压缩摘要，并以 purpose="compact" 与步骤用量原子提交。
func (r *Runner) compactContext(ctx context.Context, rows []database.ListAgentContextRowsRow, through int64, model, prompt, summaryPrefix string) error {
	queries := database.New(r.databasePool)
	hasCollector, err := queries.HasCollectorAccess(ctx, r.userID)
	if err != nil {
		return err
	}
	memoryRoot, err := loadMemoryRoot(ctx, queries, r.userID)
	if err != nil {
		return err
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
			Purpose: "compact",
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
