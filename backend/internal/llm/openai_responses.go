// 本文件实现 OpenAI 原生 Responses API 协议：构造无状态流式请求（保留同模型原生输出与加密推理续接）、解码 SSE 响应并按官方价目表估算 GPT-6 系列费用。

package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// prepareOpenAIResponsesRequest 将统一消息与工具定义转为 Responses API 的流式请求，同模型历史原样回放原生输出项以保住加密推理连续性。
func prepareOpenAIResponsesRequest(ctx context.Context, config Config, prepared Request) (OutgoingRequest, error) {
	inputItems := make([]any, 0, len(prepared.Messages)+1)
	// 系统指令放进 input 首位 developer 消息而非顶层 instructions，保证 GPT-6 系列将其纳入不可变前缀缓存。
	if prepared.System != "" {
		inputItems = append(inputItems, map[string]any{
			"type": "message",
			"role": "developer",
			"content": []map[string]string{
				{"type": "input_text", "text": prepared.System},
			},
		})
	}
	for _, raw := range prepared.Messages {
		var message struct {
			Role                  string            `json:"role"`
			Content               json.RawMessage   `json:"content"`
			ToolCalls             []historyToolCall `json:"tool_calls"`
			ToolCallID            string            `json:"tool_call_id"`
			OpenAIResponsesOutput []json.RawMessage `json:"openai_responses_output"`
			OpenAIResponsesModel  string            `json:"openai_responses_model"`
		}
		if err := json.Unmarshal(raw, &message); err != nil {
			return OutgoingRequest{}, fmt.Errorf("decode message for OpenAI Responses: %w", err)
		}
		// 同模型续接时原样回放上次返回的原生输出项（含 reasoning.encrypted_content、message 与 function_call 及原始 id）。
		if message.Role == "assistant" && message.OpenAIResponsesModel == prepared.Model && len(message.OpenAIResponsesOutput) > 0 {
			for _, item := range message.OpenAIResponsesOutput {
				inputItems = append(inputItems, item)
			}
			continue
		}
		switch message.Role {
		case "user":
			parts, err := encodeResponsesInputParts(message.Content)
			if err != nil {
				return OutgoingRequest{}, err
			}
			if len(parts) > 0 {
				inputItems = append(inputItems, map[string]any{
					"type":    "message",
					"role":    "user",
					"content": parts,
				})
			}
		case "assistant":
			text, err := decodePlainTextContent(message.Content)
			if err != nil {
				return OutgoingRequest{}, err
			}
			if text != "" {
				inputItems = append(inputItems, map[string]any{
					"type": "message",
					"role": "assistant",
					"content": []map[string]string{
						{"type": "output_text", "text": text},
					},
				})
			}
			for _, call := range message.ToolCalls {
				args := call.Function.Arguments
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				inputItems = append(inputItems, map[string]any{
					"type":      "function_call",
					"call_id":   call.ID,
					"name":      call.Function.Name,
					"arguments": args,
				})
			}
		case "tool":
			output, err := encodeResponsesToolOutput(message.Content)
			if err != nil {
				return OutgoingRequest{}, err
			}
			inputItems = append(inputItems, map[string]any{
				"type":    "function_call_output",
				"call_id": message.ToolCallID,
				"output":  output,
			})
		default:
			return OutgoingRequest{}, fmt.Errorf("unsupported OpenAI Responses history role: %s", message.Role)
		}
	}

	tools := make([]map[string]any, 0, len(prepared.Tools))
	for _, raw := range prepared.Tools {
		var tool struct {
			Function struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				Parameters  json.RawMessage `json:"parameters"`
			} `json:"function"`
		}
		if err := json.Unmarshal(raw, &tool); err != nil {
			return OutgoingRequest{}, err
		}
		tools = append(tools, map[string]any{
			"type":        "function",
			"name":        tool.Function.Name,
			"description": tool.Function.Description,
			"parameters":  tool.Function.Parameters,
		})
	}

	// store=false 保持无状态，并要求返回 reasoning.encrypted_content 供下一轮同模型无状态续接推理。
	bodyFields := map[string]any{
		"model":   prepared.Model,
		"input":   inputItems,
		"stream":  true,
		"store":   false,
		"include": []string{"reasoning.encrypted_content"},
	}
	if config.SendSessionID && prepared.SessionID != "" {
		bodyFields["prompt_cache_key"] = prepared.SessionID
	}
	if len(tools) > 0 {
		bodyFields["tools"] = tools
		if len(prepared.ToolChoice) > 0 {
			bodyFields["tool_choice"] = prepared.ToolChoice
		} else {
			bodyFields["tool_choice"] = "auto"
		}
	}
	// 启用推理时统一默认 high 档位并开启自动摘要，避免工具链与调查步骤跳过思考；普通回复与上下文压缩沿用同一配置以维持前缀缓存。
	if config.EnableReasoning {
		if prepared.Reasoning == nil {
			prepared.Reasoning = map[string]any{
				"effort":  "high",
				"summary": "auto",
			}
		}
		bodyFields["reasoning"] = prepared.Reasoning
	}

	body, err := json.Marshal(bodyFields)
	if err != nil {
		return OutgoingRequest{}, err
	}
	endpoint := strings.TrimRight(config.BaseURL, "/") + "/responses"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return OutgoingRequest{}, err
	}
	request.Header.Set("Authorization", "Bearer "+config.APIKey)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "text/event-stream")
	request.Header.Set("User-Agent", "aether")
	// 同步把会话键写入 session_id 请求头，便于 OpenAI / ChatGPT 订阅上游路由层按会话做粘性选机以提升前缀缓存命中率。
	if config.SendSessionID && prepared.SessionID != "" {
		request.Header.Set("session_id", prepared.SessionID)
	}
	return OutgoingRequest{Request: request, Body: body, PreventRedirect: true}, nil
}

// encodeResponsesInputParts 把通用用户消息 content（纯字符串或 text/image_url 数组）转为 Responses API 的输入块数组。
func encodeResponsesInputParts(raw json.RawMessage) ([]map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if text == "" {
			return nil, nil
		}
		return []map[string]any{{"type": "input_text", "text": text}}, nil
	}
	if raw[0] != '[' {
		return nil, fmt.Errorf("unsupported OpenAI Responses content payload")
	}
	var blocks []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, err
	}
	parts := make([]map[string]any, 0, len(blocks))
	for _, block := range blocks {
		switch block.Type {
		case "text":
			parts = append(parts, map[string]any{"type": "input_text", "text": block.Text})
		case "image_url":
			parts = append(parts, map[string]any{"type": "input_image", "image_url": block.ImageURL.URL})
		default:
			return nil, fmt.Errorf("unsupported OpenAI Responses content block: %s", block.Type)
		}
	}
	return parts, nil
}

// encodeResponsesToolOutput 转换工具回执内容：纯文本直接作为字符串，带截图的多模态数组转为 input_text / input_image 数组。
func encodeResponsesToolOutput(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return "", nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text, nil
	}
	return encodeResponsesInputParts(raw)
}

// decodePlainTextContent 从跨模型历史的助手消息中提取纯文本正文，用于无原生输出时的通用回放。
func decodePlainTextContent(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text, nil
	}
	if raw[0] != '[' {
		return "", nil
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return "", err
	}
	var combined strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			combined.WriteString(block.Text)
		}
	}
	return combined.String(), nil
}

// openAIResponsesUsage 接收 Responses API 完成事件里的输入、缓存读/写与输出 Token 计数。
type openAIResponsesUsage struct {
	InputTokens        *int32 `json:"input_tokens"`
	OutputTokens       *int32 `json:"output_tokens"`
	InputTokensDetails *struct {
		CachedTokens            *int32 `json:"cached_tokens"`
		CacheWriteTokens        *int32 `json:"cache_write_tokens"`
		CacheWriteTokensDetails *struct {
			TTL30mTokens *int32 `json:"ttl_30m_tokens"`
			TTL12hTokens *int32 `json:"ttl_12h_tokens"`
		} `json:"cache_write_tokens_details"`
	} `json:"input_tokens_details"`
}

// openAIResponsesError 提取 response.failed 或 error 事件中的错误码与说明，用于判断是否可重试。
type openAIResponsesError struct {
	Code    string `json:"code"`
	Type    string `json:"type"`
	Message string `json:"message"`
}

// isRetryableResponsesError 判断流内错误是否属于服务端限流或临时故障。
func isRetryableResponsesError(code, errType string) bool {
	switch code {
	case "server_error", "rate_limit_exceeded", "overloaded", "timeout":
		return true
	}
	switch errType {
	case "server_error", "rate_limit_error", "overloaded_error":
		return true
	}
	return false
}

// openAIResponsesStreamTracker 追踪 Responses API 流式响应中的多条 message 项：
// 仅在某个 item 首次出现非空白正文字符时分配递增的 0-based 消息下标，并补发此前缓冲的前导空白，避免空消息产生空白气泡。
type openAIResponsesStreamTracker struct {
	nextIndex    int
	itemIndex    map[string]int
	leadingSpace map[string]string
}

// newOpenAIResponsesStreamTracker 创建单次 Responses 流式请求使用的消息序号追踪器。
func newOpenAIResponsesStreamTracker() openAIResponsesStreamTracker {
	return openAIResponsesStreamTracker{
		itemIndex:    map[string]int{},
		leadingSpace: map[string]string{},
	}
}

// extract 从单条 Responses API SSE 事件中提取推理摘要或带消息下标的正文增量。
func (t *openAIResponsesStreamTracker) extract(payload []byte) StreamDelta {
	if string(payload) == "[DONE]" {
		return StreamDelta{}
	}
	var event struct {
		Type        string `json:"type"`
		Delta       string `json:"delta"`
		ItemID      string `json:"item_id"`
		OutputIndex int    `json:"output_index"`
	}
	if json.Unmarshal(payload, &event) != nil || event.Delta == "" {
		return StreamDelta{}
	}
	switch event.Type {
	case "response.reasoning_summary_text.delta":
		return StreamDelta{Thought: event.Delta}
	case "response.output_text.delta":
		key := event.ItemID
		if key == "" {
			key = strconv.Itoa(event.OutputIndex)
		}
		if idx, ok := t.itemIndex[key]; ok {
			return StreamDelta{MessageIndex: idx, Text: event.Delta}
		}
		pending := t.leadingSpace[key] + event.Delta
		if strings.TrimSpace(pending) == "" {
			t.leadingSpace[key] = pending
			return StreamDelta{}
		}
		delete(t.leadingSpace, key)
		idx := t.nextIndex
		t.nextIndex++
		t.itemIndex[key] = idx
		return StreamDelta{MessageIndex: idx, Text: pending}
	default:
		return StreamDelta{}
	}
}

// decodeOpenAIResponsesStream 解析 Responses API SSE 事件，拼回统一 llm.Response 并保留原生 output 项供同模型续接。
func decodeOpenAIResponsesStream(payloads [][]byte, prepared Request) (Response, bool, error) {
	var response Response
	streamTracker := newOpenAIResponsesStreamTracker()
	var deltaMessages []string
	var deltaReasoning strings.Builder
	doneItems := map[int]json.RawMessage{}
	var completedOutput []json.RawMessage
	completed := false

	for _, payload := range payloads {
		if string(payload) == "[DONE]" {
			continue
		}
		if delta := streamTracker.extract(payload); delta.Text != "" {
			for len(deltaMessages) <= delta.MessageIndex {
				deltaMessages = append(deltaMessages, "")
			}
			deltaMessages[delta.MessageIndex] += delta.Text
		}
		var event struct {
			Type        string                `json:"type"`
			Delta       string                `json:"delta"`
			OutputIndex int                   `json:"output_index"`
			Item        json.RawMessage       `json:"item"`
			Code        string                `json:"code"`
			Message     string                `json:"message"`
			Error       *openAIResponsesError `json:"error"`
			Response    *struct {
				ID                string                `json:"id"`
				Model             string                `json:"model"`
				Status            string                `json:"status"`
				Output            []json.RawMessage     `json:"output"`
				Usage             *openAIResponsesUsage `json:"usage"`
				Error             *openAIResponsesError `json:"error"`
				IncompleteDetails *struct {
					Reason string `json:"reason"`
				} `json:"incomplete_details"`
			} `json:"response"`
		}
		if err := json.Unmarshal(payload, &event); err != nil {
			return response, false, fmt.Errorf("decode OpenAI Responses stream event: %w", err)
		}
		switch event.Type {
		case "response.created", "response.in_progress":
			if event.Response != nil {
				if event.Response.ID != "" {
					response.ID = event.Response.ID
				}
				if event.Response.Model != "" {
					response.Model = event.Response.Model
				}
			}
		case "response.reasoning_summary_text.delta":
			deltaReasoning.WriteString(event.Delta)
		case "response.output_item.done":
			if len(event.Item) > 0 {
				doneItems[event.OutputIndex] = event.Item
			}
		case "response.completed":
			completed = true
			if event.Response != nil {
				if event.Response.ID != "" {
					response.ID = event.Response.ID
				}
				if event.Response.Model != "" {
					response.Model = event.Response.Model
				}
				if len(event.Response.Output) > 0 {
					completedOutput = event.Response.Output
				}
				applyResponsesUsage(&response, event.Response.Usage, prepared.Model)
			}
		case "response.incomplete":
			reason := "unknown"
			if event.Response != nil {
				applyResponsesUsage(&response, event.Response.Usage, prepared.Model)
				if event.Response.IncompleteDetails != nil && event.Response.IncompleteDetails.Reason != "" {
					reason = event.Response.IncompleteDetails.Reason
				}
			}
			return response, false, fmt.Errorf("OpenAI Responses did not complete (reason: %s)", reason)
		case "response.failed":
			code, errType, msg := "", "", "response failed"
			if event.Response != nil && event.Response.Error != nil {
				code, errType, msg = event.Response.Error.Code, event.Response.Error.Type, event.Response.Error.Message
			}
			return response, isRetryableResponsesError(code, errType), fmt.Errorf("OpenAI Responses failed (%s): %s", code, msg)
		case "error":
			code, errType, msg := event.Code, "", event.Message
			if event.Error != nil {
				if event.Error.Code != "" {
					code = event.Error.Code
				}
				errType = event.Error.Type
				if event.Error.Message != "" {
					msg = event.Error.Message
				}
			}
			return response, isRetryableResponsesError(code, errType), fmt.Errorf("OpenAI Responses stream error (%s): %s", code, msg)
		}
	}

	if !completed {
		return response, true, fmt.Errorf("OpenAI Responses stream ended before completion")
	}

	// 优先使用 response.completed 给出的权威 output 列表；部分兼容端省略时退回按序号拼出的 output_item.done。
	nativeOutput := completedOutput
	if len(nativeOutput) == 0 && len(doneItems) > 0 {
		indexes := make([]int, 0, len(doneItems))
		for index := range doneItems {
			indexes = append(indexes, index)
		}
		sort.Ints(indexes)
		nativeOutput = make([]json.RawMessage, 0, len(indexes))
		for _, index := range indexes {
			nativeOutput = append(nativeOutput, doneItems[index])
		}
	}

	// 按非空 message 切分原生输出项：每段保留自身及前置 reasoning，尾部 reasoning 与全部工具调用挂在最后一条上；
	// 下一轮请求依次展开每条的 openai_responses_output 即可无损还原原始顺序与加密推理前缀。
	type responsesSegment struct {
		text         string
		reasoning    string
		nativeOutput []json.RawMessage
		toolCalls    []map[string]any
	}
	var segments []responsesSegment
	var pendingOutput []json.RawMessage
	var pendingReasoning strings.Builder
	toolCalls := []map[string]any{}
	for _, rawItem := range nativeOutput {
		var item struct {
			Type      string `json:"type"`
			CallID    string `json:"call_id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Content   []struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			} `json:"content"`
			Summary []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"summary"`
		}
		if err := json.Unmarshal(rawItem, &item); err != nil {
			return response, false, fmt.Errorf("decode OpenAI Responses output item: %w", err)
		}
		pendingOutput = append(pendingOutput, rawItem)
		switch item.Type {
		case "message":
			var msgText strings.Builder
			for _, part := range item.Content {
				switch part.Type {
				case "output_text", "text":
					msgText.WriteString(part.Text)
				case "refusal":
					msgText.WriteString(part.Refusal)
				}
			}
			if strings.TrimSpace(msgText.String()) != "" {
				segments = append(segments, responsesSegment{
					text:         msgText.String(),
					reasoning:    pendingReasoning.String(),
					nativeOutput: pendingOutput,
				})
				pendingOutput = nil
				pendingReasoning.Reset()
			}
		case "reasoning":
			for _, part := range item.Summary {
				if part.Text != "" {
					if pendingReasoning.Len() > 0 {
						pendingReasoning.WriteString("\n")
					}
					pendingReasoning.WriteString(part.Text)
				}
			}
		case "function_call":
			if string(prepared.ToolChoice) == `"none"` {
				return response, false, fmt.Errorf("OpenAI Responses returned a tool call while tools are disabled")
			}
			args := item.Arguments
			if strings.TrimSpace(args) == "" {
				args = "{}"
			}
			if item.CallID == "" || item.Name == "" || !json.Valid([]byte(args)) {
				return response, false, fmt.Errorf("OpenAI Responses returned an invalid tool call")
			}
			toolCalls = append(toolCalls, map[string]any{
				"id":   item.CallID,
				"type": "function",
				"function": map[string]string{
					"name":      item.Name,
					"arguments": args,
				},
			})
		}
	}

	if len(segments) == 0 {
		reasoning := pendingReasoning.String()
		if reasoning == "" {
			reasoning = deltaReasoning.String()
		}
		for _, text := range deltaMessages {
			if strings.TrimSpace(text) != "" {
				segments = append(segments, responsesSegment{text: text})
			}
		}
		if len(segments) == 0 {
			segments = []responsesSegment{{text: ""}}
		}
		last := &segments[len(segments)-1]
		last.reasoning = reasoning
		last.nativeOutput = pendingOutput
		last.toolCalls = toolCalls
	} else {
		last := &segments[len(segments)-1]
		last.nativeOutput = append(last.nativeOutput, pendingOutput...)
		if trailing := pendingReasoning.String(); trailing != "" {
			if last.reasoning != "" {
				last.reasoning += "\n" + trailing
			} else {
				last.reasoning = trailing
			}
		}
		if deltaReasoning.Len() > 0 {
			hasReasoning := false
			for _, seg := range segments {
				if seg.reasoning != "" {
					hasReasoning = true
					break
				}
			}
			if !hasReasoning {
				last.reasoning = deltaReasoning.String()
			}
		}
		last.toolCalls = toolCalls
	}

	if string(prepared.ToolChoice) == `"none"` {
		hasText := false
		for _, seg := range segments {
			if strings.TrimSpace(seg.text) != "" {
				hasText = true
				break
			}
		}
		if !hasText {
			return response, false, fmt.Errorf("OpenAI Responses returned no summary text")
		}
	}

	response.Messages = make([]json.RawMessage, 0, len(segments))
	for _, seg := range segments {
		calls := seg.toolCalls
		if calls == nil {
			calls = []map[string]any{}
		}
		output := seg.nativeOutput
		if output == nil {
			output = []json.RawMessage{}
		}
		messageFields := map[string]any{
			"role":                    "assistant",
			"content":                 seg.text,
			"tool_calls":              calls,
			"openai_responses_output": output,
			"openai_responses_model":  prepared.Model,
		}
		if seg.reasoning != "" {
			messageFields["reasoning"] = seg.reasoning
		}
		message, err := json.Marshal(messageFields)
		if err != nil {
			return response, false, err
		}
		response.Messages = append(response.Messages, message)
	}
	response.FinishReason = "stop"
	if len(toolCalls) > 0 {
		response.FinishReason = "tool_calls"
	}
	return response, false, nil
}

// applyResponsesUsage 将 Responses API 的用量字段映射到统一的 llm.Response.Usage，并按官方单价表估算 GPT-6 系列等效费用。
func applyResponsesUsage(response *Response, usage *openAIResponsesUsage, model string) {
	if usage == nil {
		return
	}
	response.Usage.PromptTokens = usage.InputTokens
	response.Usage.CompletionTokens = usage.OutputTokens
	response.Usage.CachedTokens = nil
	if usage.InputTokensDetails != nil {
		response.Usage.CachedTokens = usage.InputTokensDetails.CachedTokens
	}
	response.Usage.Cost = estimateOpenAIResponsesCost(model, usage)
}

// openAIResponsesLongContextThreshold 是 OpenAI GPT-6 1M 上下文模型切换长上下文单价的输入 Token 阈值。
const openAIResponsesLongContextThreshold = 272_000

// openAIResponsesTokenRates 是单个 GPT-6 模型标准档位的每百万 Token 美元单价（输出单价已含推理 Token）。
type openAIResponsesTokenRates struct {
	inputPerMillion         decimal.Decimal
	cachedPerMillion        decimal.Decimal
	cacheWrite30mPerMillion decimal.Decimal
	cacheWrite12hPerMillion decimal.Decimal
	outputPerMillion        decimal.Decimal
}

// gpt6Rates 解析每百万 Token 的十进制单价字符串，并按官方倍率预计算 30 分钟（1.25×）与 12 小时（2.5×）缓存写入单价。
func gpt6Rates(input, cached, output string) openAIResponsesTokenRates {
	inputRate := decimal.RequireFromString(input)
	return openAIResponsesTokenRates{
		inputPerMillion:         inputRate,
		cachedPerMillion:        decimal.RequireFromString(cached),
		cacheWrite30mPerMillion: inputRate.Mul(openAIWrite30mMultiplier),
		cacheWrite12hPerMillion: inputRate.Mul(openAIWrite12hMultiplier),
		outputPerMillion:        decimal.RequireFromString(output),
	}
}

var (
	openAIWrite30mMultiplier   = decimal.RequireFromString("1.25")
	openAIWrite12hMultiplier   = decimal.RequireFromString("2.5")
	openAILongInputMultiplier  = decimal.NewFromInt(2)
	openAILongOutputMultiplier = decimal.RequireFromString("1.5")

	// openAIResponsesGPT6Pricing 对应 OpenAI 官方 API GPT-6 系列 Standard Tier 单价表（单次输入超过 272k 时整次请求输入/缓存 2×、输出 1.5×）。
	openAIResponsesGPT6Pricing = map[string]openAIResponsesTokenRates{
		"gpt-6.3-astra": gpt6Rates("8.00", "0.40", "40.00"),
		"gpt-6.2-sol":   gpt6Rates("2.00", "0.10", "10.00"),
		"gpt-6.1-sol":   gpt6Rates("2.00", "0.10", "10.00"),
		"gpt-6.1-terra": gpt6Rates("1.00", "0.05", "5.00"),
		"gpt-6-luna":    gpt6Rates("0.10", "0.01", "0.50"),
		"gpt-6-astra":   gpt6Rates("10.00", "1.00", "50.00"),
	}
)

// lookupOpenAIResponsesPricing 按上游模型名查表返回 GPT-6 官方单价；精确未命中时兼容剥离末尾 -YYYY-MM-DD 日期快照后缀再查。
func lookupOpenAIResponsesPricing(model string) (openAIResponsesTokenRates, bool) {
	if rates, ok := openAIResponsesGPT6Pricing[model]; ok {
		return rates, true
	}
	if len(model) > 11 && model[len(model)-11] == '-' {
		if _, err := time.Parse("2006-01-02", model[len(model)-10:]); err == nil {
			rates, ok := openAIResponsesGPT6Pricing[model[:len(model)-11]]
			return rates, ok
		}
	}
	return openAIResponsesTokenRates{}, false
}

// estimateOpenAIResponsesCost 按 OpenAI 官方 API Standard Tier 单价表估算 GPT-6 单次调用的等效美元费用。
// Responses API 只返回 Token 计数而不返回费用；缺少输入/输出计数、数值异常或模型不在 GPT-6 价目表时返回 nil，避免把未知误记为 0。
func estimateOpenAIResponsesCost(model string, usage *openAIResponsesUsage) *decimal.Decimal {
	if usage == nil || usage.InputTokens == nil || usage.OutputTokens == nil {
		return nil
	}
	input := int64(*usage.InputTokens)
	output := int64(*usage.OutputTokens)
	var cached, write30m, write12h int64
	if details := usage.InputTokensDetails; details != nil {
		if details.CachedTokens != nil {
			cached = int64(*details.CachedTokens)
		}
		if writeDetails := details.CacheWriteTokensDetails; writeDetails != nil {
			if writeDetails.TTL30mTokens != nil {
				write30m = int64(*writeDetails.TTL30mTokens)
			}
			if writeDetails.TTL12hTokens != nil {
				write12h = int64(*writeDetails.TTL12hTokens)
			}
			if details.CacheWriteTokens != nil && int64(*details.CacheWriteTokens) != write30m+write12h {
				return nil
			}
		} else if details.CacheWriteTokens != nil {
			write30m = int64(*details.CacheWriteTokens)
		}
	}
	if input < 0 || output < 0 || cached < 0 || write30m < 0 || write12h < 0 || cached+write30m+write12h > input {
		return nil
	}
	rates, ok := lookupOpenAIResponsesPricing(model)
	if !ok {
		return nil
	}
	// input_tokens 已包含 cached_tokens 与 cache_write_tokens，三者互不重叠，因此未命中且未写入缓存的部分按普通输入单价计费；
	// output_tokens 已包含推理 Token，直接按输出单价计费；Shift(-6) 等价于精确除以 1,000,000。
	uncached := input - cached - write30m - write12h
	inputCost := decimal.NewFromInt(uncached).Mul(rates.inputPerMillion).
		Add(decimal.NewFromInt(cached).Mul(rates.cachedPerMillion)).
		Add(decimal.NewFromInt(write30m).Mul(rates.cacheWrite30mPerMillion)).
		Add(decimal.NewFromInt(write12h).Mul(rates.cacheWrite12hPerMillion))
	outputCost := decimal.NewFromInt(output).Mul(rates.outputPerMillion)
	if input > openAIResponsesLongContextThreshold {
		inputCost = inputCost.Mul(openAILongInputMultiplier)
		outputCost = outputCost.Mul(openAILongOutputMultiplier)
	}
	cost := inputCost.Add(outputCost).Shift(-6)
	return &cost
}
