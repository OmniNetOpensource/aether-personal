// 本文件验证四大模型协议对 Request.System 的原生槽位序列化，确保系统指令与对话消息严格分离。

package llm

import (
	"context"
	"encoding/json"
	"testing"
)

// TestPrepareRequestMapsSystemAcrossProtocols 确认四大协议把 System 写入各自的原生系统槽位，且不混入对话消息流。
func TestPrepareRequestMapsSystemAcrossProtocols(t *testing.T) {
	baseRequest := Request{
		Model:  "test-model",
		System: "You are aether.",
		Messages: []json.RawMessage{
			json.RawMessage(`{"role":"user","name":"context_summary","content":"Previous summary"}`),
			json.RawMessage(`{"role":"user","content":"Hello"}`),
		},
	}

	t.Run("openai", func(t *testing.T) {
		outgoing, err := PrepareRequest(context.Background(), Config{
			Protocol: ProtocolOpenAI,
			BaseURL:  "https://example.com/v1",
			APIKey:   "key",
		}, baseRequest)
		if err != nil {
			t.Fatalf("PrepareRequest(openai) error = %v", err)
		}
		var body struct {
			System   string `json:"system"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(outgoing.Body, &body); err != nil {
			t.Fatalf("unmarshal openai body: %v", err)
		}
		if body.System != "" {
			t.Fatalf("unexpected top-level system field: %q", body.System)
		}
		if len(body.Messages) != 3 {
			t.Fatalf("messages len = %d, want 3", len(body.Messages))
		}
		if body.Messages[0].Role != "system" || body.Messages[0].Content != baseRequest.System {
			t.Fatalf("messages[0] = %+v, want system prompt", body.Messages[0])
		}
		if body.Messages[1].Role != "user" || body.Messages[1].Content != "Previous summary" {
			t.Fatalf("messages[1] = %+v, want Previous summary", body.Messages[1])
		}
	})

	t.Run("openai_responses", func(t *testing.T) {
		outgoing, err := PrepareRequest(context.Background(), Config{
			Protocol: ProtocolOpenAIResponses,
			BaseURL:  "https://example.com/v1",
			APIKey:   "key",
		}, baseRequest)
		if err != nil {
			t.Fatalf("PrepareRequest(openai_responses) error = %v", err)
		}
		var body struct {
			Instructions string `json:"instructions"`
			Input        []struct {
				Role string `json:"role"`
			} `json:"input"`
		}
		if err := json.Unmarshal(outgoing.Body, &body); err != nil {
			t.Fatalf("unmarshal openai_responses body: %v", err)
		}
		if body.Instructions != baseRequest.System {
			t.Fatalf("instructions = %q, want %q", body.Instructions, baseRequest.System)
		}
		if len(body.Input) != 2 {
			t.Fatalf("input len = %d, want 2 (only conversation messages)", len(body.Input))
		}
	})

	t.Run("gemini", func(t *testing.T) {
		outgoing, err := PrepareRequest(context.Background(), Config{
			Protocol: ProtocolGemini,
			BaseURL:  "https://example.com",
			APIKey:   "key",
		}, baseRequest)
		if err != nil {
			t.Fatalf("PrepareRequest(gemini) error = %v", err)
		}
		var body struct {
			SystemInstruction struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"systemInstruction"`
			Contents []struct {
				Role  string `json:"role"`
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"contents"`
		}
		if err := json.Unmarshal(outgoing.Body, &body); err != nil {
			t.Fatalf("unmarshal gemini body: %v", err)
		}
		if len(body.SystemInstruction.Parts) != 1 || body.SystemInstruction.Parts[0].Text != baseRequest.System {
			t.Fatalf("systemInstruction = %+v, want %q", body.SystemInstruction, baseRequest.System)
		}
		// 两条相邻 user 对话消息在 contents[0] 中，但不应再包含系统提示词分片。
		if len(body.Contents) != 1 || len(body.Contents[0].Parts) != 2 {
			t.Fatalf("contents = %+v, want 1 user turn with 2 conversation parts", body.Contents)
		}
		if body.Contents[0].Parts[0].Text != "Previous summary" || body.Contents[0].Parts[1].Text != "Hello" {
			t.Fatalf("unexpected gemini contents parts: %+v", body.Contents[0].Parts)
		}
	})

	t.Run("claude", func(t *testing.T) {
		outgoing, err := PrepareRequest(context.Background(), Config{
			Protocol: ProtocolClaude,
			BaseURL:  "https://example.com",
			APIKey:   "key",
		}, baseRequest)
		if err != nil {
			t.Fatalf("PrepareRequest(claude) error = %v", err)
		}
		var body struct {
			System   string `json:"system"`
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(outgoing.Body, &body); err != nil {
			t.Fatalf("unmarshal claude body: %v", err)
		}
		if body.System != baseRequest.System {
			t.Fatalf("system = %q, want %q", body.System, baseRequest.System)
		}
		if len(body.Messages) != 2 {
			t.Fatalf("messages len = %d, want 2 (only conversation messages)", len(body.Messages))
		}
	})
}

// TestPrepareRequestOmitsEmptySystem 确认未提供 System 时各协议不生成空的系统指令字段或消息。
func TestPrepareRequestOmitsEmptySystem(t *testing.T) {
	request := Request{
		Model:    "test-model",
		Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":"Hello"}`)},
	}
	for _, protocol := range []Protocol{ProtocolOpenAI, ProtocolOpenAIResponses, ProtocolGemini, ProtocolClaude} {
		outgoing, err := PrepareRequest(context.Background(), Config{
			Protocol: protocol,
			BaseURL:  "https://example.com",
			APIKey:   "key",
		}, request)
		if err != nil {
			t.Fatalf("PrepareRequest(%s) error = %v", protocol, err)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(outgoing.Body, &raw); err != nil {
			t.Fatalf("unmarshal %s body: %v", protocol, err)
		}
		if _, ok := raw["system"]; ok {
			t.Fatalf("%s unexpectedly included system field", protocol)
		}
		if _, ok := raw["systemInstruction"]; ok {
			t.Fatalf("%s unexpectedly included systemInstruction field", protocol)
		}
		if _, ok := raw["instructions"]; ok {
			t.Fatalf("%s unexpectedly included instructions field", protocol)
		}
		if protocol == ProtocolOpenAI {
			var messages []json.RawMessage
			if err := json.Unmarshal(raw["messages"], &messages); err != nil {
				t.Fatalf("unmarshal openai messages: %v", err)
			}
			if len(messages) != 1 {
				t.Fatalf("openai messages len = %d, want 1", len(messages))
			}
		}
	}
}
