// 本文件验证 OpenAI 兼容流式解码对 reasoning_details 的合并行为：相邻同元信息 reasoning.text 合并为单块，
// 不误合并不同 index/format、已有签名的块或 reasoning.encrypted/reasoning.summary 分片。

package llm

import (
	"encoding/json"
	"testing"
)

func TestDecodeOpenAIStreamMergesReasoningTextDetails(t *testing.T) {
	payloads := [][]byte{
		[]byte(`{"id":"chatcmpl-1","model":"openrouter/free","choices":[{"delta":{"reasoning":"We","reasoning_details":[{"type":"reasoning.text","text":"We","index":0,"format":"unknown"}]}}]}`),
		[]byte(`{"id":"chatcmpl-1","model":"openrouter/free","choices":[{"delta":{"reasoning":" need","reasoning_details":[{"type":"reasoning.text","text":" need","index":0,"format":"unknown"}]}}]}`),
		[]byte(`{"id":"chatcmpl-1","model":"openrouter/free","choices":[{"delta":{"reasoning":" math.","reasoning_details":[{"type":"reasoning.text","text":" math.","index":0,"format":"unknown","signature":"sig-0"}]}}]}`),
		// 签名之后同 index 的新 reasoning.text 不得继续并入已签名块。
		[]byte(`{"id":"chatcmpl-1","model":"openrouter/free","choices":[{"delta":{"reasoning":" Next","reasoning_details":[{"type":"reasoning.text","text":" Next","index":0,"format":"unknown"}]}}]}`),
		// 加密块必须原样按顺序保留，并打断前后的文本合并。
		[]byte(`{"id":"chatcmpl-1","model":"openrouter/free","choices":[{"delta":{"reasoning_details":[{"type":"reasoning.encrypted","data":"ciphertext","index":0,"format":"anthropic-claude-v1"}]}}]}`),
		// 不同 index 的 reasoning.text 各自独立合并。
		[]byte(`{"id":"chatcmpl-1","model":"openrouter/free","choices":[{"delta":{"reasoning":" Step2","reasoning_details":[{"type":"reasoning.text","text":" Step","index":1,"format":"unknown"},{"type":"reasoning.text","text":"2","index":1,"format":"unknown"}]}}]}`),
		[]byte(`{"id":"chatcmpl-1","model":"openrouter/free","choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`),
		[]byte(`[DONE]`),
	}

	resp, retryable, err := decodeOpenAIStream(payloads)
	if err != nil || retryable {
		t.Fatalf("decodeOpenAIStream failed: retryable=%v err=%v", retryable, err)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("expected 1 choice, got %d", len(resp.Choices))
	}

	var msg struct {
		Content          string `json:"content"`
		Reasoning        string `json:"reasoning"`
		ReasoningDetails []struct {
			Type      string `json:"type"`
			Text      string `json:"text"`
			Data      string `json:"data"`
			Signature string `json:"signature"`
			Index     int    `json:"index"`
			Format    string `json:"format"`
		} `json:"reasoning_details"`
	}
	if err := json.Unmarshal(resp.Choices[0].Message, &msg); err != nil {
		t.Fatalf("unmarshal assistant message: %v", err)
	}
	if msg.Content != "done" {
		t.Fatalf("content = %q, want %q", msg.Content, "done")
	}
	if len(msg.ReasoningDetails) != 4 {
		t.Fatalf("expected 4 merged reasoning_details items, got %d: %+v", len(msg.ReasoningDetails), msg.ReasoningDetails)
	}
	if msg.ReasoningDetails[0].Type != "reasoning.text" || msg.ReasoningDetails[0].Text != "We need math." || msg.ReasoningDetails[0].Signature != "sig-0" || msg.ReasoningDetails[0].Index != 0 {
		t.Fatalf("item[0] = %+v, unexpected", msg.ReasoningDetails[0])
	}
	if msg.ReasoningDetails[1].Type != "reasoning.text" || msg.ReasoningDetails[1].Text != " Next" || msg.ReasoningDetails[1].Signature != "" {
		t.Fatalf("item[1] = %+v, unexpected", msg.ReasoningDetails[1])
	}
	if msg.ReasoningDetails[2].Type != "reasoning.encrypted" || msg.ReasoningDetails[2].Data != "ciphertext" {
		t.Fatalf("item[2] = %+v, unexpected", msg.ReasoningDetails[2])
	}
	if msg.ReasoningDetails[3].Type != "reasoning.text" || msg.ReasoningDetails[3].Text != " Step2" || msg.ReasoningDetails[3].Index != 1 {
		t.Fatalf("item[3] = %+v, unexpected", msg.ReasoningDetails[3])
	}
}
