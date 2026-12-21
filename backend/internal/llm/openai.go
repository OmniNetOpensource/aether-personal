// 本文件实现 OpenAI Chat Completions 兼容协议：按传入配置组装流式请求并解码响应（含推理与费用扩展）。

package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/shopspring/decimal"
)

// prepareOpenAIRequest 将统一请求序列化为流式 Chat Completions 请求，并剥离属于其他原生协议的历史元数据。
func prepareOpenAIRequest(ctx context.Context, config Config, prepared Request) (OutgoingRequest, error) {
	prepared.Stream = true
	prepared.StreamOptions = map[string]bool{"include_usage": true}
	if !config.SendSessionID {
		prepared.SessionID = ""
	}
	if config.EnableReasoning {
		if strings.HasPrefix(prepared.Model, "google/gemini-") && prepared.Reasoning == nil {
			prepared.Reasoning = map[string]any{"effort": "high", "exclude": false}
		}
	} else {
		prepared.Reasoning = nil
	}
	// 从原生 Gemini / Claude / OpenAI Responses 切到 OpenAI Chat Completions 时不泄漏原生元数据字段；
	// 固定系统指令作为第一条 system 消息置于历史之前。
	offset := 0
	if prepared.System != "" {
		offset = 1
	}
	messages := make([]json.RawMessage, offset+len(prepared.Messages))
	if prepared.System != "" {
		systemMessage, err := json.Marshal(map[string]string{"role": "system", "content": prepared.System})
		if err != nil {
			return OutgoingRequest{}, err
		}
		messages[0] = systemMessage
	}
	copy(messages[offset:], prepared.Messages)
	for index := offset; index < len(messages); index++ {
		raw := messages[index]
		if !bytes.Contains(raw, []byte(`"gemini_content"`)) &&
			!bytes.Contains(raw, []byte(`"claude_content"`)) &&
			!bytes.Contains(raw, []byte(`"openai_responses_output"`)) {
			continue
		}
		var message map[string]json.RawMessage
		_ = json.Unmarshal(raw, &message)
		delete(message, "gemini_content")
		delete(message, "gemini_model")
		delete(message, "claude_content")
		delete(message, "claude_model")
		delete(message, "openai_responses_output")
		delete(message, "openai_responses_model")
		messages[index], _ = json.Marshal(message)
	}
	prepared.Messages = messages
	body, err := json.Marshal(prepared)
	if err != nil {
		return OutgoingRequest{}, err
	}
	endpoint := strings.TrimRight(config.BaseURL, "/") + "/chat/completions"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return OutgoingRequest{}, err
	}
	request.Header.Set("Authorization", "Bearer "+config.APIKey)
	request.Header.Set("Content-Type", "application/json")
	return OutgoingRequest{Request: request, Body: body, PreventRedirect: true}, nil
}

// openAIStreamChunk 接收正文、推理和工具调用的流式分片，用量通常只在末尾分片出现。
type openAIStreamChunk struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Delta struct {
			Content          json.RawMessage   `json:"content"`
			Reasoning        string            `json:"reasoning"`
			ReasoningDetails []json.RawMessage `json:"reasoning_details"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        *int32 `json:"prompt_tokens"`
		CompletionTokens    *int32 `json:"completion_tokens"`
		PromptTokensDetails *struct {
			CachedTokens *int32 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		Cost *decimal.Decimal `json:"cost"`
	} `json:"usage"`
}

// streamToolCall 按序号累积一条工具调用：名称与 ID 只在首个分片出现，参数靠后续分片逐段拼接。
type streamToolCall struct {
	id        string
	name      string
	arguments strings.Builder
}

// decodeOpenAIStream 把 OpenAI 兼容的 SSE 分片拼成完整响应。
// 没收到 [DONE] 或结束原因说明流被截断，按可重试失败处理；分片不是合法 JSON 时按无效响应处理。
func decodeOpenAIStream(payloads [][]byte) (Response, bool, error) {
	var response Response
	var content strings.Builder
	var reasoning strings.Builder
	var reasoningDetails reasoningDetailAccumulator
	calls := map[int]*streamToolCall{}
	finishReason := ""
	sawDone := false
	for _, payload := range payloads {
		if string(payload) == "[DONE]" {
			sawDone = true
			continue
		}
		var chunk openAIStreamChunk
		if err := json.Unmarshal(payload, &chunk); err != nil {
			return response, false, fmt.Errorf("decode model stream chunk: %w", err)
		}
		if chunk.ID != "" {
			response.ID = chunk.ID
		}
		if chunk.Model != "" {
			response.Model = chunk.Model
		}
		if chunk.Usage != nil {
			response.Usage.PromptTokens = chunk.Usage.PromptTokens
			response.Usage.CachedTokens = nil
			if chunk.Usage.PromptTokensDetails != nil {
				response.Usage.CachedTokens = chunk.Usage.PromptTokensDetails.CachedTokens
			}
			response.Usage.CompletionTokens = chunk.Usage.CompletionTokens
			response.Usage.Cost = chunk.Usage.Cost
		}
		for _, choice := range chunk.Choices {
			if choice.FinishReason != "" {
				finishReason = choice.FinishReason
			}
			content.WriteString(streamContentText(choice.Delta.Content))
			// 推理文本按流顺序拼接；相邻且元信息一致的 reasoning.text 增量合并成单块，避免逐 token 落库膨胀，同时保留加密块与不同类型分片原序。
			reasoning.WriteString(choice.Delta.Reasoning)
			for _, detail := range choice.Delta.ReasoningDetails {
				reasoningDetails.append(detail)
			}
			for _, delta := range choice.Delta.ToolCalls {
				call := calls[delta.Index]
				if call == nil {
					call = &streamToolCall{}
					calls[delta.Index] = call
				}
				if delta.ID != "" {
					call.id = delta.ID
				}
				if delta.Function.Name != "" {
					call.name = delta.Function.Name
				}
				call.arguments.WriteString(delta.Function.Arguments)
			}
		}
	}
	if !sawDone || finishReason == "" {
		return response, true, fmt.Errorf("model stream ended before completion")
	}
	// 工具调用按模型给出的序号排序，再组装成一条与非流式响应同形状的助手消息。
	indexes := make([]int, 0, len(calls))
	for index := range calls {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	toolCalls := []map[string]any{}
	for _, index := range indexes {
		call := calls[index]
		if call.name == "" {
			return response, false, fmt.Errorf("model stream returned a tool call without a name")
		}
		toolCalls = append(toolCalls, map[string]any{
			"id": call.id, "type": "function",
			"function": map[string]string{"name": call.name, "arguments": call.arguments.String()},
		})
	}
	// 推理与正文一起落进助手消息；下一轮原样回传，看板可直接读取文本或加密状态。
	messageFields := map[string]any{"role": "assistant", "content": content.String(), "tool_calls": toolCalls}
	if reasoning.Len() > 0 {
		messageFields["reasoning"] = reasoning.String()
	}
	mergedDetails := reasoningDetails.finish()
	if len(mergedDetails) > 0 {
		messageFields["reasoning_details"] = mergedDetails
	}
	message, err := json.Marshal(messageFields)
	if err != nil {
		return response, false, err
	}
	response.Choices = append(response.Choices, struct {
		Message      json.RawMessage `json:"message"`
		FinishReason string          `json:"finish_reason"`
	}{message, finishReason})
	return response, false, nil
}

// extractOpenAIStreamTextDelta 从单条 OpenAI 兼容 SSE 载荷中提取用户可见正文增量，忽略推理与工具参数分片。
func extractOpenAIStreamTextDelta(payload []byte) string {
	if string(payload) == "[DONE]" {
		return ""
	}
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content json.RawMessage `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if json.Unmarshal(payload, &chunk) != nil || len(chunk.Choices) == 0 {
		return ""
	}
	var text strings.Builder
	for _, choice := range chunk.Choices {
		text.WriteString(streamContentText(choice.Delta.Content))
	}
	return text.String()
}

// extractOpenAIStreamThoughtDelta 从单条 OpenAI 兼容 SSE 载荷中提取推理文本增量（优先 delta.reasoning，缺失时回退 reasoning_details）。
func extractOpenAIStreamThoughtDelta(payload []byte) string {
	if string(payload) == "[DONE]" {
		return ""
	}
	var chunk struct {
		Choices []struct {
			Delta struct {
				Reasoning        string            `json:"reasoning"`
				ReasoningDetails []json.RawMessage `json:"reasoning_details"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if json.Unmarshal(payload, &chunk) != nil || len(chunk.Choices) == 0 {
		return ""
	}
	var text strings.Builder
	for _, choice := range chunk.Choices {
		if choice.Delta.Reasoning != "" {
			text.WriteString(choice.Delta.Reasoning)
			continue
		}
		for _, detail := range choice.Delta.ReasoningDetails {
			if _, detailText, _, _, ok := parseReasoningTextDetail(detail); ok && detailText != "" {
				text.WriteString(detailText)
			}
		}
	}
	return text.String()
}

// streamContentText 提取一个分片的正文增量：通常是字符串，少数兼容端用分段数组时拼接其中的文本段。
func streamContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var combined strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			combined.WriteString(block.Text)
		}
	}
	return combined.String()
}

// reasoningDetailAccumulator 在流式解码期间合并相邻的同元信息 reasoning.text 分片，
// 保持 O(N) 文本拼接开销，避免把上千个单 token 分片原样存成独立 JSON 对象；加密块与其余类型原样按序保留。
type reasoningDetailAccumulator struct {
	items          []json.RawMessage
	pending        map[string]json.RawMessage
	pendingText    strings.Builder
	hasPendingText bool
	pendingSig     string
}

// append 接收一条流式 reasoning_details 分片：可合并的 reasoning.text 写入当前缓冲，其余情况先刷出缓冲再追加。
func (a *reasoningDetailAccumulator) append(raw json.RawMessage) {
	meta, text, hasText, sig, ok := parseReasoningTextDetail(raw)
	if !ok {
		a.flush()
		a.items = append(a.items, raw)
		return
	}
	if a.pending != nil && a.pendingSig == "" && sameJSONFields(a.pending, meta) {
		a.pendingText.WriteString(text)
		a.hasPendingText = a.hasPendingText || hasText
		if sig != "" {
			a.pendingSig = sig
		}
		return
	}
	a.flush()
	a.pending = meta
	a.pendingText.WriteString(text)
	a.hasPendingText = hasText
	a.pendingSig = sig
}

// flush 把当前累积中的 reasoning.text 编码回一条 JSON 对象并清空缓冲。
func (a *reasoningDetailAccumulator) flush() {
	if a.pending == nil {
		return
	}
	if a.hasPendingText || a.pendingText.Len() > 0 {
		a.pending["text"], _ = json.Marshal(a.pendingText.String())
	}
	if a.pendingSig != "" {
		a.pending["signature"], _ = json.Marshal(a.pendingSig)
	}
	encoded, err := json.Marshal(a.pending)
	if err == nil {
		a.items = append(a.items, encoded)
	}
	a.pending = nil
	a.pendingText.Reset()
	a.hasPendingText = false
	a.pendingSig = ""
}

// finish 刷出尾部缓冲并返回合并后的 reasoning_details 切片。
func (a *reasoningDetailAccumulator) finish() []json.RawMessage {
	a.flush()
	return a.items
}

// parseReasoningTextDetail 识别可合并的 reasoning.text 对象，拆分出元信息字段、文本增量与可选签名。
func parseReasoningTextDetail(raw json.RawMessage) (meta map[string]json.RawMessage, text string, hasText bool, sig string, ok bool) {
	if err := json.Unmarshal(raw, &meta); err != nil || meta == nil {
		return nil, "", false, "", false
	}
	var detailType string
	if json.Unmarshal(meta["type"], &detailType) != nil || detailType != "reasoning.text" {
		return nil, "", false, "", false
	}
	if rawText, exists := meta["text"]; exists {
		if !bytes.Equal(bytes.TrimSpace(rawText), []byte("null")) {
			if err := json.Unmarshal(rawText, &text); err != nil {
				return nil, "", false, "", false
			}
			hasText = true
		}
		delete(meta, "text")
	}
	if rawSig, exists := meta["signature"]; exists {
		if !bytes.Equal(bytes.TrimSpace(rawSig), []byte("null")) {
			if err := json.Unmarshal(rawSig, &sig); err != nil {
				return nil, "", false, "", false
			}
		}
		delete(meta, "signature")
	}
	return meta, text, hasText, sig, true
}

// sameJSONFields 判断两个推理分片除去 text 与 signature 外的全部元信息字段是否完全一致。
func sameJSONFields(a, b map[string]json.RawMessage) bool {
	if len(a) != len(b) {
		return false
	}
	for key, av := range a {
		bv, exists := b[key]
		if !exists || !bytes.Equal(bytes.TrimSpace(av), bytes.TrimSpace(bv)) {
			return false
		}
	}
	return true
}
