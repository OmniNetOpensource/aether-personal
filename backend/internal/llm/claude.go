// 本文件实现 Claude 原生 Messages 协议：保留原生内容与思考签名、转换工具调用、解码流式用量并读取 /v1/models 目录。

package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrClaudeEmptyMaxTokens 标记以 max_tokens 结束但没有正文或工具调用的回复，供请求后阶段决定是否补试。
var ErrClaudeEmptyMaxTokens = errors.New("Claude response did not complete (stop reason: max_tokens, no text or tool calls)")

// claudeMessage 保留消息顺序，工具回执按 Claude 协议放入 user 的 tool_result 块。
type claudeMessage struct {
	Role    string            `json:"role"`
	Content []json.RawMessage `json:"content"`
}

// prepareClaudeRequest 转换共用消息与工具定义；同模型的原生内容完整回传，只有压缩请求禁用工具。
func prepareClaudeRequest(ctx context.Context, config Config, prepared Request) (OutgoingRequest, error) {
	messages := []claudeMessage{}
	for _, raw := range prepared.Messages {
		var message struct {
			Role          string            `json:"role"`
			Content       json.RawMessage   `json:"content"`
			ToolCalls     []historyToolCall `json:"tool_calls"`
			ToolCallID    string            `json:"tool_call_id"`
			ClaudeContent []json.RawMessage `json:"claude_content"`
			ClaudeModel   string            `json:"claude_model"`
		}
		if err := json.Unmarshal(raw, &message); err != nil {
			return OutgoingRequest{}, fmt.Errorf("decode message for Claude: %w", err)
		}
		// 同一模型直接回传原生块，保住思考签名和正文、工具的交错顺序；其他模型的历史只转换共用字段。
		if message.Role == "assistant" && message.ClaudeModel == prepared.Model && len(message.ClaudeContent) > 0 {
			messages = append(messages, claudeMessage{Role: "assistant", Content: message.ClaudeContent})
			continue
		}
		content := claudeMessage{Role: message.Role, Content: []json.RawMessage{}}
		var text string
		if json.Unmarshal(message.Content, &text) == nil {
			if text != "" {
				block, _ := json.Marshal(map[string]string{"type": "text", "text": text})
				content.Content = append(content.Content, block)
			}
		} else if len(message.Content) > 0 && message.Content[0] == '[' {
			var blocks []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				ImageURL struct {
					URL string `json:"url"`
				} `json:"image_url"`
			}
			if err := json.Unmarshal(message.Content, &blocks); err != nil {
				return OutgoingRequest{}, err
			}
			for _, block := range blocks {
				var encoded []byte
				switch block.Type {
				case "text":
					encoded, _ = json.Marshal(map[string]string{"type": "text", "text": block.Text})
				case "image_url":
					mime, data, ok := strings.Cut(strings.TrimPrefix(block.ImageURL.URL, "data:"), ";base64,")
					if !ok || !strings.HasPrefix(mime, "image/") {
						return OutgoingRequest{}, fmt.Errorf("Claude history requires base64 image data URLs")
					}
					encoded, _ = json.Marshal(map[string]any{"type": "image", "source": map[string]string{"type": "base64", "media_type": mime, "data": data}})
				default:
					return OutgoingRequest{}, fmt.Errorf("unsupported Claude history content: %s", block.Type)
				}
				content.Content = append(content.Content, encoded)
			}
		}
		switch message.Role {
		case "tool":
			block, _ := json.Marshal(map[string]any{"type": "tool_result", "tool_use_id": message.ToolCallID, "content": content.Content})
			content.Role, content.Content = "user", []json.RawMessage{block}
		case "assistant":
			for _, call := range message.ToolCalls {
				block, err := json.Marshal(map[string]any{"type": "tool_use", "id": call.ID, "name": call.Function.Name, "input": json.RawMessage(call.Function.Arguments)})
				if err != nil {
					return OutgoingRequest{}, fmt.Errorf("encode Claude tool history: %w", err)
				}
				content.Content = append(content.Content, block)
			}
		case "user":
		default:
			return OutgoingRequest{}, fmt.Errorf("unsupported Claude history role: %s", message.Role)
		}
		if len(content.Content) == 0 {
			continue
		}
		// 并行工具回执合为同一 user turn，确保它们全部紧跟发起调用的 assistant。
		if message.Role == "tool" && len(messages) > 0 && messages[len(messages)-1].Role == "user" {
			messages[len(messages)-1].Content = append(messages[len(messages)-1].Content, content.Content...)
		} else {
			messages = append(messages, content)
		}
	}
	tools := []json.RawMessage{}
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
		encoded, err := json.Marshal(map[string]any{"name": tool.Function.Name, "description": tool.Function.Description, "input_schema": tool.Function.Parameters})
		if err != nil {
			return OutgoingRequest{}, err
		}
		tools = append(tools, encoded)
	}
	// 省略 max_tokens 由上游决定输出额度；普通对话允许工具，压缩请求按 ToolChoice 禁用。
	bodyFields := map[string]any{
		"model":    prepared.Model,
		"messages": messages,
		"stream":   true,
	}
	if prepared.System != "" {
		bodyFields["system"] = prepared.System
	}
	if len(tools) > 0 {
		choice := "auto"
		if string(prepared.ToolChoice) == `"none"` {
			choice = "none"
		}
		bodyFields["tools"] = tools
		bodyFields["tool_choice"] = map[string]string{"type": choice}
	}
	if effort, ok := prepared.Reasoning["effort"].(string); ok {
		bodyFields["output_config"] = map[string]string{"effort": effort}
	}
	body, err := json.Marshal(bodyFields)
	if err != nil {
		return OutgoingRequest{}, err
	}
	endpoint := strings.TrimRight(config.BaseURL, "/") + "/v1/messages"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return OutgoingRequest{}, err
	}
	request.Header.Set("x-api-key", config.APIKey)
	request.Header.Set("anthropic-version", "2023-06-01")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "aether")
	return OutgoingRequest{Request: request, Body: body, PreventRedirect: true}, nil
}

// claudeStreamBlock 累积一个内容块；原始字段保留上游元数据，四个 Builder 分别承接对应的流式增量。
type claudeStreamBlock struct {
	fields                           map[string]json.RawMessage
	text, thinking, signature, input strings.Builder
}

// decodeClaudeStream 按内容块拼回正文、思考签名与工具参数，原生块用于下一轮完整续接，共用字段供运行时与看板读取。
func decodeClaudeStream(payloads [][]byte, prepared Request) (Response, bool, error) {
	var response Response
	var blocks []*claudeStreamBlock
	var stopReason string
	var stopped bool
	for _, payload := range payloads {
		var event struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage struct {
					Input         *int32 `json:"input_tokens"`
					CacheRead     *int32 `json:"cache_read_input_tokens"`
					CacheCreation int32  `json:"cache_creation_input_tokens"`
					Output        *int32 `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
			ContentBlock map[string]json.RawMessage `json:"content_block"`
			Delta        struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Thinking    string `json:"thinking"`
				Signature   string `json:"signature"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Usage struct {
				Output *int32 `json:"output_tokens"`
			} `json:"usage"`
			Error struct {
				Type string `json:"type"`
			} `json:"error"`
		}
		if err := json.Unmarshal(payload, &event); err != nil {
			return response, false, fmt.Errorf("decode Claude stream event: %w", err)
		}
		switch event.Type {
		case "message_start":
			response.ID, response.Model = event.Message.ID, event.Message.Model
			response.Usage.CachedTokens = event.Message.Usage.CacheRead
			response.Usage.CompletionTokens = event.Message.Usage.Output
			if usage := event.Message.Usage; usage.Input != nil {
				var cacheRead int64
				if usage.CacheRead != nil {
					cacheRead = int64(*usage.CacheRead)
				}
				total := int64(*usage.Input) + cacheRead + int64(usage.CacheCreation)
				if total < 0 || total > 2147483647 {
					return response, false, fmt.Errorf("Claude returned invalid input usage")
				}
				value := int32(total)
				response.Usage.PromptTokens = &value
			}
		case "content_block_start":
			if event.Index != len(blocks) || event.ContentBlock == nil {
				return response, false, fmt.Errorf("Claude returned an invalid content block index")
			}
			blocks = append(blocks, &claudeStreamBlock{fields: event.ContentBlock})
			block := blocks[event.Index]
			for field, builder := range map[string]*strings.Builder{"text": &block.text, "thinking": &block.thinking, "signature": &block.signature} {
				if raw, ok := block.fields[field]; ok {
					var value string
					if err := json.Unmarshal(raw, &value); err != nil {
						return response, false, err
					}
					builder.WriteString(value)
				}
			}
		case "content_block_delta":
			if event.Index < 0 || event.Index >= len(blocks) {
				return response, false, fmt.Errorf("Claude delta has no content block")
			}
			block := blocks[event.Index]
			switch event.Delta.Type {
			case "text_delta":
				block.text.WriteString(event.Delta.Text)
			case "thinking_delta":
				block.thinking.WriteString(event.Delta.Thinking)
			case "signature_delta":
				block.signature.WriteString(event.Delta.Signature)
			case "input_json_delta":
				block.input.WriteString(event.Delta.PartialJSON)
			}
		case "message_delta":
			if event.Delta.StopReason != "" {
				stopReason = event.Delta.StopReason
			}
			if event.Usage.Output != nil {
				response.Usage.CompletionTokens = event.Usage.Output
			}
		case "message_stop":
			stopped = true
		case "error":
			return response, event.Error.Type == "overloaded_error" || event.Error.Type == "rate_limit_error" || event.Error.Type == "api_error", fmt.Errorf("Claude stream error: %s", event.Error.Type)
		}
	}
	if !stopped {
		return response, true, fmt.Errorf("Claude stream ended before completion")
	}
	// 只有未产出正文或工具块的 max_tokens 才能补试；思考与纯空白不算正文，未拼完的工具块也算工具调用。
	if stopReason == "max_tokens" {
		hasTextOrToolCall := false
		for _, block := range blocks {
			var blockType string
			if err := json.Unmarshal(block.fields["type"], &blockType); err != nil {
				return response, false, fmt.Errorf("decode Claude content block type: %w", err)
			}
			if blockType == "tool_use" || (blockType == "text" && strings.TrimSpace(block.text.String()) != "") {
				hasTextOrToolCall = true
				break
			}
		}
		if !hasTextOrToolCall {
			return response, false, ErrClaudeEmptyMaxTokens
		}
	}
	if stopReason != "end_turn" && stopReason != "stop_sequence" && stopReason != "tool_use" && stopReason != "refusal" {
		return response, false, fmt.Errorf("Claude response did not complete (stop reason: %s)", stopReason)
	}
	// 原生块和共用字段来自同一份完整响应；部分生成的工具参数不能进入执行阶段。
	var text, reasoning strings.Builder
	nativeContent := []json.RawMessage{}
	toolCalls := []map[string]any{}
	for index := range blocks {
		block := blocks[index]
		for field, builder := range map[string]*strings.Builder{"text": &block.text, "thinking": &block.thinking, "signature": &block.signature} {
			if _, ok := block.fields[field]; ok || builder.Len() > 0 {
				block.fields[field], _ = json.Marshal(builder.String())
			}
		}
		if block.input.Len() > 0 {
			block.fields["input"] = json.RawMessage(block.input.String())
		}
		raw, err := json.Marshal(block.fields)
		if err != nil {
			return response, false, fmt.Errorf("encode Claude content block: %w", err)
		}
		nativeContent = append(nativeContent, raw)
		var content struct {
			Type  string          `json:"type"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(raw, &content); err != nil {
			return response, false, err
		}
		switch content.Type {
		case "text":
			text.WriteString(block.text.String())
		case "thinking":
			reasoning.WriteString(block.thinking.String())
		case "tool_use":
			if string(prepared.ToolChoice) == `"none"` {
				return response, false, fmt.Errorf("Claude returned a tool call while compaction tools are disabled")
			}
			var arguments map[string]json.RawMessage
			if err := json.Unmarshal(content.Input, &arguments); err != nil || arguments == nil || content.ID == "" || content.Name == "" {
				return response, false, fmt.Errorf("Claude returned an invalid tool call")
			}
			toolCalls = append(toolCalls, map[string]any{
				"id": content.ID, "type": "function",
				"function": map[string]string{"name": content.Name, "arguments": string(content.Input)},
			})
		}
	}
	if string(prepared.ToolChoice) == `"none"` && strings.TrimSpace(text.String()) == "" {
		return response, false, fmt.Errorf("Claude returned no summary text")
	}
	messageFields := map[string]any{
		"role": "assistant", "content": text.String(), "tool_calls": toolCalls,
		"claude_content": nativeContent, "claude_model": prepared.Model,
	}
	if reasoning.Len() > 0 {
		messageFields["reasoning"] = reasoning.String()
	}
	message, err := json.Marshal(messageFields)
	if err != nil {
		return response, false, err
	}
	finishReason := "stop"
	if stopReason == "tool_use" {
		finishReason = "tool_calls"
	}
	response.Choices = append(response.Choices, struct {
		Message      json.RawMessage `json:"message"`
		FinishReason string          `json:"finish_reason"`
	}{message, finishReason})
	return response, false, nil
}

// listClaudeModels 分页读取 Claude /v1/models 目录，返回不含渠道前缀的原生模型 ID 与已知输入容量。
func listClaudeModels(ctx context.Context, client *http.Client, config Config) ([]CatalogModel, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	baseURL := strings.TrimRight(config.BaseURL, "/")
	httpClient := noRedirectClient(client)
	models := []CatalogModel{}
	seen := map[string]bool{}
	after := ""
	for {
		endpoint := baseURL + "/v1/models?limit=1000"
		if after != "" {
			endpoint += "&after_id=" + url.QueryEscape(after)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		request.Header.Set("x-api-key", config.APIKey)
		request.Header.Set("anthropic-version", "2023-06-01")
		request.Header.Set("User-Agent", "aether")
		response, err := httpClient.Do(request)
		if err != nil {
			return nil, err
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, (16<<20)+1))
		response.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if response.StatusCode != http.StatusOK || len(body) > 16<<20 {
			return nil, fmt.Errorf("Claude model catalog unavailable (HTTP %d)", response.StatusCode)
		}
		var page struct {
			Data []struct {
				ID          string `json:"id"`
				Name        string `json:"display_name"`
				InputTokens int64  `json:"max_input_tokens"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("decode Claude model catalog: %w", err)
		}
		for _, entry := range page.Data {
			if !strings.HasPrefix(entry.ID, "claude-") || len(entry.ID) > 155 || strings.ContainsAny(entry.ID, "/?#:") || seen[entry.ID] {
				continue
			}
			seen[entry.ID] = true
			// 部分中转目录只列模型 ID；这些型号的 1M 输入容量来自 Anthropic 官方模型说明。
			// https://platform.claude.com/docs/en/build-with-claude/context-windows
			switch entry.ID {
			case "claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8", "claude-opus-5", "claude-opus-5-5":
				if entry.InputTokens == 0 {
					entry.InputTokens = 1000000
				}
			}
			name := entry.Name
			if name == "" {
				name = entry.ID
			}
			model := CatalogModel{ID: entry.ID, Name: name}
			if entry.InputTokens > 0 {
				tokens := entry.InputTokens
				model.ContextLength = &tokens
			}
			models = append(models, model)
		}
		if !page.HasMore {
			break
		}
		if page.LastID == "" || page.LastID == after {
			return nil, fmt.Errorf("Claude model catalog did not advance its cursor")
		}
		after = page.LastID
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("Claude model catalog has no agent model candidates")
	}
	return models, nil
}
