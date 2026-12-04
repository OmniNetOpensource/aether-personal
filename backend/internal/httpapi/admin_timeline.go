// 本文件实现管理看板的运行时间线：读取 Main 消息时间线并批量挂载 subagent（兼容历史 delegate_research）关联的子代理摘要，支持按子代理 ID 读取内嵌过程与单条消息全文。

package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

const (
	timelinePageSize         = 100
	subagentTimelinePageSize = 200
	timelineTextLimit        = 4000
)

// timelineCursor 指向当前页最早的消息节点。
type timelineCursor struct {
	Sequence int64     `json:"sequence"`
	At       time.Time `json:"at"`
	ID       uuid.UUID `json:"id"`
}

// timelineItem 是时间线上的一个消息节点。
type timelineItem struct {
	Type       string             `json:"type"`
	At         time.Time          `json:"at"`
	ID         *uuid.UUID         `json:"id,omitempty"`
	Sequence   int64              `json:"sequence,omitempty"`
	Role       string             `json:"role,omitempty"`
	Sender     *string            `json:"sender,omitempty"`
	IsSummary  bool               `json:"is_summary,omitempty"`
	Name       string             `json:"name,omitempty"`
	Text       string             `json:"text,omitempty"`
	ImageCount int                `json:"image_count,omitempty"`
	Images     []string           `json:"images,omitempty"`
	Reasoning  *timelineReasoning `json:"reasoning,omitempty"`
	ToolCalls  []timelineToolCall `json:"tool_calls,omitempty"`
	ToolCallID string             `json:"tool_call_id,omitempty"`
	Truncated  bool               `json:"truncated,omitempty"`
	Usage      *timelineStepUsage `json:"usage,omitempty"`
}

// timelineStepUsage 是模型回复或压缩摘要节点关联的单步模型、输入输出 Token、缓存命中数与费用。
type timelineStepUsage struct {
	Model             string           `json:"model"`
	Purpose           string           `json:"purpose"`
	InputTokens       *int32           `json:"input_tokens"`
	CachedInputTokens *int32           `json:"cached_input_tokens"`
	OutputTokens      *int32           `json:"output_tokens"`
	Cost              *decimal.Decimal `json:"cost"`
}

// timelineReasoning 的 state：text 有可读推理，encrypted 只返回了加密推理，none 没有返回推理。
type timelineReasoning struct {
	State string `json:"state"`
	Text  string `json:"text,omitempty"`
}

type timelineToolCall struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Arguments string         `json:"arguments"`
	Subagent  *adminSubagent `json:"subagent,omitempty"`
}

// subagentCallKey 以 Main 的步骤 ID 与工具调用 ID 唯一标识一次 subagent 派生出的子代理。
type subagentCallKey struct {
	stepID     uuid.UUID
	toolCallID string
}

// buildAdminSubagent 将数据库聚合出的子助手状态与用量整理成对外摘要，未计费步骤时不输出伪造的 0 费用。
func buildAdminSubagent(id uuid.UUID, title, status string, errText *string, startedAt time.Time, finishedAt *time.Time, stepsCount, inputTokens, outputTokens int64, cost decimal.Decimal, costSteps int64) adminSubagent {
	summary := adminSubagent{
		ID:           id,
		Title:        title,
		Status:       status,
		Error:        errText,
		StartedAt:    startedAt,
		FinishedAt:   finishedAt,
		StepsCount:   stepsCount,
		InputTokens:  inputTokens,
		OutputTokens: outputTokens,
		CostSteps:    costSteps,
	}
	if costSteps > 0 {
		value := cost
		summary.Cost = &value
	}
	return summary
}

// buildTimelineStepUsage 将消息关联的步骤用量转为时间线节点字段；没有关联步骤模型时返回 nil。
func buildTimelineStepUsage(model, purpose *string, inputTokens, cachedInputTokens, outputTokens *int32, cost *decimal.Decimal) *timelineStepUsage {
	if model == nil {
		return nil
	}
	stepPurpose := ""
	if purpose != nil {
		stepPurpose = *purpose
	}
	return &timelineStepUsage{
		Model:             *model,
		Purpose:           stepPurpose,
		InputTokens:       inputTokens,
		CachedInputTokens: cachedInputTokens,
		OutputTokens:      outputTokens,
		Cost:              cost,
	}
}

// isSubagentToolCallName 判断一次工具调用是否属于同步子代理派发（含历史 delegate_research 记录，供看板内嵌过程向后兼容）。
func isSubagentToolCallName(name string) bool {
	return name == tools.SubagentToolName || name == "delegate_research"
}

// collectSubagentSteps 从 Main 当页消息中收集含子代理调用的去重步骤 ID，供一次批量查询关联子代理。
func collectSubagentSteps(items []timelineItem, stepIDs []*uuid.UUID) []uuid.UUID {
	seen := map[uuid.UUID]struct{}{}
	result := []uuid.UUID{}
	for index, item := range items {
		if item.Role != "assistant" || index >= len(stepIDs) || stepIDs[index] == nil {
			continue
		}
		stepID := *stepIDs[index]
		if _, exists := seen[stepID]; exists {
			continue
		}
		for _, call := range item.ToolCalls {
			if isSubagentToolCallName(call.Name) && call.ID != "" {
				seen[stepID] = struct{}{}
				result = append(result, stepID)
				break
			}
		}
	}
	return result
}

// attachSubagents 按 (parent_step_id, tool_call_id) 将批量查到的子代理摘要挂载到对应的工具调用上。
func attachSubagents(items []timelineItem, stepIDs []*uuid.UUID, byCall map[subagentCallKey]*adminSubagent) {
	for index := range items {
		if items[index].Role != "assistant" || index >= len(stepIDs) || stepIDs[index] == nil {
			continue
		}
		stepID := *stepIDs[index]
		for callIndex := range items[index].ToolCalls {
			call := &items[index].ToolCalls[callIndex]
			if !isSubagentToolCallName(call.Name) || call.ID == "" {
				continue
			}
			if summary, ok := byCall[subagentCallKey{stepID: stepID, toolCallID: call.ID}]; ok {
				call.Subagent = summary
			}
		}
	}
}

// storedMessage 覆盖消息表 content 中会出现的字段：OpenRouter、Gemini 与 Claude 的消息结构及工具调用。
type storedMessage struct {
	Name             string          `json:"name"`
	Content          json.RawMessage `json:"content"`
	Reasoning        string          `json:"reasoning"`
	ReasoningDetails []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Summary string `json:"summary"`
	} `json:"reasoning_details"`
	GeminiContent struct {
		Parts []struct {
			Text    string `json:"text"`
			Thought bool   `json:"thought"`
		} `json:"parts"`
	} `json:"gemini_content"`
	ClaudeContent []struct {
		Type string `json:"type"`
	} `json:"claude_content"`
	OpenAIResponsesOutput []struct {
		Type             string `json:"type"`
		EncryptedContent string `json:"encrypted_content"`
		Summary          []struct {
			Text string `json:"text"`
		} `json:"summary"`
	} `json:"openai_responses_output"`
	ToolCalls []struct {
		ID       string `json:"id"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
	ToolCallID string `json:"tool_call_id"`
}

// timelineMessage 把一条消息整理成节点；limit 为 0 表示返回全文和图片，否则长文本截断、图片只计数。
func timelineMessage(role string, content []byte, limit int) timelineItem {
	item := timelineItem{Type: "message", Role: role}
	var message storedMessage
	_ = json.Unmarshal(content, &message)
	item.Name, item.ToolCallID = message.Name, message.ToolCallID
	clip := func(text string) string {
		characters := []rune(text)
		if limit == 0 || len(characters) <= limit {
			return text
		}
		item.Truncated = true
		return string(characters[:limit])
	}

	// content 可能是字符串，也可能是 text / image_url 片段数组（截图观察）。
	var text string
	if json.Unmarshal(message.Content, &text) != nil {
		var parts []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL struct {
				URL string `json:"url"`
			} `json:"image_url"`
		}
		_ = json.Unmarshal(message.Content, &parts)
		texts := []string{}
		for _, part := range parts {
			switch part.Type {
			case "text":
				texts = append(texts, part.Text)
			case "image_url":
				item.ImageCount++
				if limit == 0 {
					item.Images = append(item.Images, part.ImageURL.URL)
				} else {
					item.Truncated = true
				}
			}
		}
		text = strings.Join(texts, "\n")
	}
	item.Text = clip(text)

	if role == "assistant" {
		// OpenRouter 放在 reasoning / reasoning_details，Gemini 放在 thought parts，Claude 加密块为 redacted_thinking；只有加密内容时无法展示原文。
		reasoning, encrypted := message.Reasoning, false
		if reasoning == "" {
			texts := []string{}
			for _, detail := range message.ReasoningDetails {
				switch detail.Type {
				case "reasoning.text":
					texts = append(texts, detail.Text)
				case "reasoning.summary":
					texts = append(texts, detail.Summary)
				case "reasoning.encrypted":
					encrypted = true
				}
			}
			for _, part := range message.GeminiContent.Parts {
				if part.Thought && part.Text != "" {
					texts = append(texts, part.Text)
				}
			}
			for _, block := range message.ClaudeContent {
				if block.Type == "redacted_thinking" {
					encrypted = true
				}
			}
			for _, outputItem := range message.OpenAIResponsesOutput {
				if outputItem.Type != "reasoning" {
					continue
				}
				for _, summary := range outputItem.Summary {
					if summary.Text != "" {
						texts = append(texts, summary.Text)
					}
				}
				if outputItem.EncryptedContent != "" {
					encrypted = true
				}
			}
			reasoning = strings.Join(texts, "\n")
		}
		item.Reasoning = &timelineReasoning{State: "none"}
		if reasoning != "" {
			item.Reasoning = &timelineReasoning{State: "text", Text: clip(reasoning)}
		} else if encrypted {
			item.Reasoning.State = "encrypted"
		}
		for _, call := range message.ToolCalls {
			item.ToolCalls = append(item.ToolCalls, timelineToolCall{ID: call.ID, Name: call.Function.Name, Arguments: clip(call.Function.Arguments)})
		}
	}
	return item
}

// adminTimeline 读取选中用户的 Main 时间线（并批量挂载 subagent 子代理摘要），或在传入 subagent_id 时读取该子代理的内嵌过程。
func (s *server) adminTimeline(w http.ResponseWriter, r *http.Request) {
	filter, err := parseAdminFilters(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if filter.UserID == nil {
		http.Error(w, "user_id is required", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 传入 subagent_id 时直接读取该子代理的完整时间线，供 subagent 卡片内嵌展开与自动刷新。
	if filter.SubagentID != nil {
		tx, err := s.beginAdminRead(ctx)
		if err != nil {
			internalError(w, "begin admin subagent timeline failed", err)
			return
		}
		defer tx.Rollback(ctx)
		queries := s.queries.WithTx(tx)
		summaryRow, err := queries.GetAdminSubagentSummary(ctx, database.GetAdminSubagentSummaryParams{
			UserID:     *filter.UserID,
			SubagentID: *filter.SubagentID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			http.Error(w, "subagent not found", http.StatusNotFound)
			return
		}
		if err != nil {
			internalError(w, "read admin subagent summary failed", err)
			return
		}
		rows, err := queries.ListAdminSubagentTimeline(ctx, database.ListAdminSubagentTimelineParams{
			UserID:     *filter.UserID,
			SubagentID: *filter.SubagentID,
			PageLimit:  subagentTimelinePageSize,
		})
		if err != nil {
			internalError(w, "read admin subagent timeline failed", err)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			internalError(w, "commit admin subagent timeline failed", err)
			return
		}
		items := make([]timelineItem, 0, len(rows))
		for _, row := range rows {
			item := timelineMessage(row.Role, row.Content, timelineTextLimit)
			item.ID, item.Sequence, item.At = &row.ID, row.Sequence, row.At
			item.Sender, item.IsSummary = row.Sender, row.IsSummary
			item.Usage = buildTimelineStepUsage(row.StepModel, row.StepPurpose, row.StepInputTokens, row.StepCachedInputTokens, row.StepOutputTokens, row.StepCost)
			items = append(items, item)
		}
		subagentSummary := buildAdminSubagent(
			summaryRow.ID, summaryRow.Title, summaryRow.Status, summaryRow.Error,
			summaryRow.StartedAt, summaryRow.FinishedAt,
			summaryRow.StepsCount, summaryRow.InputTokens, summaryRow.OutputTokens, summaryRow.Cost, summaryRow.CostSteps,
		)
		writeAdminJSON(w, map[string]any{
			"items":         items,
			"next_cursor":   nil,
			"system_prompt": nil,
			"subagent":      subagentSummary,
		})
		return
	}

	params := database.ListAdminTimelineParams{
		UserID: *filter.UserID, FromAt: filter.From, ToAt: filter.To,
		PageLimit: timelinePageSize + 1,
	}
	// 游标只携带排序位置；时间窗口与筛选值由客户端在每一页原样传回。
	if value := r.URL.Query().Get("before"); value != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(value)
		var cursor timelineCursor
		if len(value) > 256 || err != nil || json.Unmarshal(decoded, &cursor) != nil || cursor.At.IsZero() || cursor.ID == uuid.Nil {
			http.Error(w, "invalid before cursor", http.StatusBadRequest)
			return
		}
		params.CursorAt, params.CursorID, params.CursorSequence = &cursor.At, &cursor.ID, cursor.Sequence
	}

	tx, err := s.beginAdminRead(ctx)
	if err != nil {
		internalError(w, "begin admin timeline failed", err)
		return
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)

	rows, err := queries.ListAdminTimeline(ctx, params)
	if err != nil {
		internalError(w, "read admin timeline failed", err)
		return
	}
	var nextCursor *string
	if len(rows) > timelinePageSize {
		rows = rows[:timelinePageSize]
		oldest := rows[len(rows)-1]
		data, _ := json.Marshal(timelineCursor{Sequence: oldest.Sequence, At: oldest.OrderAt, ID: oldest.ID})
		value := base64.RawURLEncoding.EncodeToString(data)
		nextCursor = &value
	}
	// API 沿用从旧到新的返回顺序；前端统一倒序显示，加载更早记录时直接追加。
	slices.Reverse(rows)
	items := make([]timelineItem, 0, len(rows))
	itemStepIDs := make([]*uuid.UUID, 0, len(rows))
	for _, row := range rows {
		item := timelineMessage(row.Role, row.Content, timelineTextLimit)
		item.ID, item.Sequence, item.At = &row.ID, row.Sequence, row.At
		item.Sender, item.IsSummary = row.Sender, row.IsSummary
		item.Usage = buildTimelineStepUsage(row.StepModel, row.StepPurpose, row.StepInputTokens, row.StepCachedInputTokens, row.StepOutputTokens, row.StepCost)
		items = append(items, item)
		itemStepIDs = append(itemStepIDs, row.StepID)
	}
	if parentStepIDs := collectSubagentSteps(items, itemStepIDs); len(parentStepIDs) > 0 {
		subagentRows, err := queries.ListAdminSubagentsByParentSteps(ctx, database.ListAdminSubagentsByParentStepsParams{
			UserID:        *filter.UserID,
			ParentStepIds: parentStepIDs,
		})
		if err != nil {
			internalError(w, "read admin subagents failed", err)
			return
		}
		byCall := make(map[subagentCallKey]*adminSubagent, len(subagentRows))
		for _, row := range subagentRows {
			if row.ParentStepID == nil || row.ToolCallID == nil {
				continue
			}
			summary := buildAdminSubagent(
				row.ID, row.Title, row.Status, row.Error,
				row.StartedAt, row.FinishedAt,
				row.StepsCount, row.InputTokens, row.OutputTokens, row.Cost, row.CostSteps,
			)
			byCall[subagentCallKey{stepID: *row.ParentStepID, toolCallID: *row.ToolCallID}] = &summary
		}
		attachSubagents(items, itemStepIDs, byCall)
	}
	if err := tx.Commit(ctx); err != nil {
		internalError(w, "commit admin timeline failed", err)
		return
	}
	// 固定指令由代码注入，首页展示 Main 的当前部署原文。
	var systemPrompt any
	if r.URL.Query().Get("before") == "" {
		systemPrompt = map[string]any{"text": agent.MainInstructions}
	}
	writeAdminJSON(w, map[string]any{
		"items":         items,
		"next_cursor":   nextCursor,
		"system_prompt": systemPrompt,
	})
}

// adminTimelineMessage 返回单条消息的全文与图片，供时间线展开被截断的节点。
func (s *server) adminTimelineMessage(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "invalid message ID", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	message, err := s.queries.GetAdminTimelineMessage(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "message not found", http.StatusNotFound)
		return
	}
	if err != nil {
		internalError(w, "read admin timeline message failed", err)
		return
	}
	item := timelineMessage(message.Role, message.Content, 0)
	// 库内图片是私有 OSS 引用；展开时重新签名，避免把过期链接持久化。
	for index, reference := range item.Images {
		if !strings.HasPrefix(reference, "oss://") {
			continue
		}
		preview, err := s.images.Preview(ctx, reference)
		if err != nil {
			internalError(w, "sign timeline image failed", err)
			return
		}
		item.Images[index] = preview
	}
	writeAdminJSON(w, item)
}
