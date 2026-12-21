// 本文件负责解析助手消息：提取 Main 正文作为用户可见消息，供消息展示共用。

package agent

import (
	"encoding/json"
	"strings"
)

type toolCall struct {
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type assistantMessage struct {
	Content               json.RawMessage `json:"content"`
	ToolCalls             []toolCall      `json:"tool_calls"`
	OpenAIResponsesOutput []struct {
		Type    string `json:"type"`
		Content []struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Refusal string `json:"refusal"`
		} `json:"content"`
	} `json:"openai_responses_output"`
}

// AssistantTextsToUser 按原顺序提取一条助手消息中对用户可见的各段非空正文：
// 优先从 OpenAI Responses 原生输出项中逐条读取 message，使存量与新增的多段响应都能保持独立分段；其余协议退回读取 content。
func AssistantTextsToUser(assistantContent []byte) []string {
	var message assistantMessage
	if json.Unmarshal(assistantContent, &message) != nil {
		return nil
	}
	if len(message.OpenAIResponsesOutput) > 0 {
		var segments []string
		for _, item := range message.OpenAIResponsesOutput {
			if item.Type != "message" {
				continue
			}
			var segment strings.Builder
			for _, part := range item.Content {
				switch part.Type {
				case "output_text", "text":
					segment.WriteString(part.Text)
				case "refusal":
					segment.WriteString(part.Refusal)
				}
			}
			if trimmed := strings.TrimSpace(segment.String()); trimmed != "" {
				segments = append(segments, trimmed)
			}
		}
		if len(segments) > 0 {
			return segments
		}
	}
	var text string
	if json.Unmarshal(message.Content, &text) == nil {
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			return []string{trimmed}
		}
		return nil
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(message.Content, &blocks) != nil {
		return nil
	}
	var combined strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			combined.WriteString(block.Text)
		}
	}
	if trimmed := strings.TrimSpace(combined.String()); trimmed != "" {
		return []string{trimmed}
	}
	return nil
}

// AssistantTextToUser 提取一条助手消息的完整用户可见正文：多段 message 之间用空行分隔，正文为空则不展示。
func AssistantTextToUser(assistantContent []byte) string {
	return strings.Join(AssistantTextsToUser(assistantContent), "\n\n")
}
