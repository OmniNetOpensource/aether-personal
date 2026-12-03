// 本文件验证 Gemini 原生协议请求构造：历史回传剔除思考摘要但保留签名，以及默认思考档位配置。

package llm

import (
	"encoding/json"
	"testing"
)

// TestGeminiRequestStripsThoughtPartsAndPreservesSignatures 确认历史回传时剔除 thought: true 文本分片，同时保留或迁移 thoughtSignature。
func TestGeminiRequestStripsThoughtPartsAndPreservesSignatures(t *testing.T) {
	request := Request{
		Model: "gemini-4-neon",
		Messages: []json.RawMessage{
			json.RawMessage(`{"role":"user","content":"查一下天气"}`),
			json.RawMessage(`{
				"role":"assistant",
				"content":"",
				"tool_calls":[{"id":"call_1","type":"function","function":{"name":"search","arguments":"{\"q\":\"weather\"}"}}],
				"gemini_model":"gemini-4-neon",
				"gemini_content":{
					"role":"model",
					"parts":[
						{"thought":true,"text":"先想一下要查什么"},
						{"thought":true,"text":"再确认参数","thoughtSignature":"sig_from_thought"},
						{"functionCall":{"id":"call_1","name":"search","args":{"q":"weather"}}}
					]
				}
			}`),
			json.RawMessage(`{"role":"tool","tool_call_id":"call_1","content":"晴天"}`),
			json.RawMessage(`{
				"role":"assistant",
				"content":"今天是晴天。",
				"gemini_model":"gemini-4-neon",
				"gemini_content":{
					"role":"model",
					"parts":[
						{"thought":true,"text":"组织一下回答"},
						{"text":"今天是晴天。","thoughtSignature":"sig_text"}
					]
				}
			}`),
			json.RawMessage(`{"role":"user","content":"明天呢"}`),
		},
	}

	rawBody, err := geminiRequestBody(request)
	if err != nil {
		t.Fatalf("geminiRequestBody() error = %v", err)
	}

	var parsed struct {
		Contents []struct {
			Role  string `json:"role"`
			Parts []struct {
				Thought          bool            `json:"thought"`
				Text             string          `json:"text"`
				ThoughtSignature string          `json:"thoughtSignature"`
				FunctionCall     json.RawMessage `json:"functionCall"`
			} `json:"parts"`
		} `json:"contents"`
		GenerationConfig struct {
			ThinkingConfig struct {
				ThinkingLevel   string `json:"thinkingLevel"`
				IncludeThoughts bool   `json:"includeThoughts"`
			} `json:"thinkingConfig"`
		} `json:"generationConfig"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		t.Fatalf("unmarshal request body: %v", err)
	}

	if parsed.GenerationConfig.ThinkingConfig.ThinkingLevel != "MEDIUM" {
		t.Fatalf("thinkingLevel = %q, want MEDIUM", parsed.GenerationConfig.ThinkingConfig.ThinkingLevel)
	}
	if !parsed.GenerationConfig.ThinkingConfig.IncludeThoughts {
		t.Fatal("expected includeThoughts to remain true for timeline capture")
	}

	if len(parsed.Contents) != 5 {
		t.Fatalf("contents length = %d, want 5", len(parsed.Contents))
	}

	toolTurnParts := parsed.Contents[1].Parts
	if len(toolTurnParts) != 1 {
		t.Fatalf("tool turn parts = %d, want 1 (thought parts stripped)", len(toolTurnParts))
	}
	if toolTurnParts[0].Thought || len(toolTurnParts[0].FunctionCall) == 0 {
		t.Fatalf("unexpected tool turn part: %+v", toolTurnParts[0])
	}
	if toolTurnParts[0].ThoughtSignature != "sig_from_thought" {
		t.Fatalf("migrated signature = %q, want sig_from_thought", toolTurnParts[0].ThoughtSignature)
	}

	replyTurnParts := parsed.Contents[3].Parts
	if len(replyTurnParts) != 1 {
		t.Fatalf("reply turn parts = %d, want 1 (thought parts stripped)", len(replyTurnParts))
	}
	if replyTurnParts[0].Thought || replyTurnParts[0].Text != "今天是晴天。" || replyTurnParts[0].ThoughtSignature != "sig_text" {
		t.Fatalf("unexpected reply turn part: %+v", replyTurnParts[0])
	}
}

// TestGeminiRequestRespectsLowThinkingEffort 确认显式要求 low 时仍使用 LOW 档位。
func TestGeminiRequestRespectsLowThinkingEffort(t *testing.T) {
	rawBody, err := geminiRequestBody(Request{
		Model:     "gemini-4-neon",
		Reasoning: map[string]any{"effort": "low"},
		Messages:  []json.RawMessage{json.RawMessage(`{"role":"user","content":"hi"}`)},
	})
	if err != nil {
		t.Fatalf("geminiRequestBody() error = %v", err)
	}
	var parsed struct {
		GenerationConfig struct {
			ThinkingConfig struct {
				ThinkingLevel string `json:"thinkingLevel"`
			} `json:"thinkingConfig"`
		} `json:"generationConfig"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if parsed.GenerationConfig.ThinkingConfig.ThinkingLevel != "LOW" {
		t.Fatalf("thinkingLevel = %q, want LOW", parsed.GenerationConfig.ThinkingConfig.ThinkingLevel)
	}
}
