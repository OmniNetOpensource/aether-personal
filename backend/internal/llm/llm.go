// 本文件定义与具体供应商无关的模型协议接口与配置：调用方只需按供应商传入不同 Config，即可统一构造请求并解码流式响应。

package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/shopspring/decimal"
)

// Protocol 标识模型接口使用的底层协议族，不绑定任何具体供应商。
type Protocol string

const (
	ProtocolOpenAI          Protocol = "openai"
	ProtocolOpenAIResponses Protocol = "openai_responses"
	ProtocolGemini          Protocol = "gemini"
)

// ValidProtocol 检查协议名是否属于已实现的协议族。
func ValidProtocol(protocol Protocol) bool {
	switch protocol {
	case ProtocolOpenAI, ProtocolOpenAIResponses, ProtocolGemini:
		return true
	default:
		return false
	}
}

// Config 是调用任意模型端点所需的连接与协议参数；不同供应商只是传入不同的 Config。
type Config struct {
	Protocol        Protocol
	BaseURL         string
	APIKey          string
	SendSessionID   bool
	EnableReasoning bool
}

// Request 是上层发给任意模型协议的统一请求：Model 为上游真实模型名，System 为固定系统指令，消息与工具保留原始 JSON，由各协议自行转换。
type Request struct {
	// InputSequence 是本次上下文快照的最大序号，运行时用它识别更新的输入。
	InputSequence int64 `json:"-"`
	// System 是每次请求注入的固定系统指令，不落库；各协议在序列化时放入对应的原生系统槽位。
	System string `json:"-"`
	// SessionID 标识当前 Agent 身份与上下文世代，仅在支持粘性路由的 OpenAI 兼容配置上序列化。
	SessionID     string            `json:"session_id,omitempty"`
	Reasoning     map[string]any    `json:"reasoning,omitempty"`
	Model         string            `json:"model"`
	Messages      []json.RawMessage `json:"messages"`
	Tools         []json.RawMessage `json:"tools,omitempty"`
	ToolChoice    json.RawMessage   `json:"tool_choice,omitempty"`
	Stream        bool              `json:"stream,omitempty"`
	StreamOptions map[string]bool   `json:"stream_options,omitempty"`
}

// Response 是任意协议交回上层的统一响应：正文、工具调用与用量都已整理成与协议无关的形状。
// Messages 按上游输出顺序保存本次响应拆出的助手消息（多数协议为 1 条，Responses API 多条正文时为多条，所有工具调用统一挂在最后一条）。
type Response struct {
	ID           string            `json:"id"`
	Model        string            `json:"model"`
	Messages     []json.RawMessage `json:"messages"`
	FinishReason string            `json:"finish_reason"`
	Usage        struct {
		PromptTokens     *int32           `json:"prompt_tokens"`
		CachedTokens     *int32           `json:"cached_tokens"`
		CompletionTokens *int32           `json:"completion_tokens"`
		Cost             *decimal.Decimal `json:"cost"`
	} `json:"usage"`
}

// StreamDelta 表示从单条 SSE 载荷中提取出的实时增量；MessageIndex 标识本次响应中非空可见消息的 0-based 序号。
type StreamDelta struct {
	MessageIndex int
	Text         string
	Thought      string
}

// StreamExtractor 在单次流式请求内按协议有状态地解析 SSE 分片，识别思考增量、正文增量与多条消息切换。
type StreamExtractor struct {
	protocol         Protocol
	responsesTracker openAIResponsesStreamTracker
}

// NewStreamExtractor 创建绑定协议的流式增量提取器，每次模型流式请求独立创建一个实例。
func NewStreamExtractor(protocol Protocol) *StreamExtractor {
	return &StreamExtractor{
		protocol:         protocol,
		responsesTracker: newOpenAIResponsesStreamTracker(),
	}
}

// Extract 从单条 SSE 载荷中提取实时增量；非正文与思考事件返回零值。
func (e *StreamExtractor) Extract(payload []byte) StreamDelta {
	switch e.protocol {
	case ProtocolOpenAI:
		return StreamDelta{
			Text:    extractOpenAIStreamTextDelta(payload),
			Thought: extractOpenAIStreamThoughtDelta(payload),
		}
	case ProtocolOpenAIResponses:
		return e.responsesTracker.extract(payload)
	case ProtocolGemini:
		return StreamDelta{
			Text:    extractGeminiStreamTextDelta(payload),
			Thought: extractGeminiStreamThoughtDelta(payload),
		}
	default:
		return StreamDelta{}
	}
}

// MergeAssistantMessages 将一次响应拆出的多条助手消息无损合并回单条（供并发插话回退与上下文压缩复用）：
// 正文按段落拼接，原生输出项与工具调用按原顺序合并以完整保留加密推理与缓存前缀。
func MergeAssistantMessages(messages []json.RawMessage) (json.RawMessage, error) {
	if len(messages) == 0 {
		return nil, fmt.Errorf("cannot merge empty assistant messages")
	}
	if len(messages) == 1 {
		return messages[0], nil
	}
	var texts []string
	var reasonings []string
	toolCalls := []json.RawMessage{}
	var responsesOutput []json.RawMessage
	var responsesModel string
	for _, raw := range messages {
		var item struct {
			Content               json.RawMessage   `json:"content"`
			Reasoning             string            `json:"reasoning"`
			ToolCalls             []json.RawMessage `json:"tool_calls"`
			OpenAIResponsesOutput []json.RawMessage `json:"openai_responses_output"`
			OpenAIResponsesModel  string            `json:"openai_responses_model"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, fmt.Errorf("decode assistant message for merge: %w", err)
		}
		text, err := decodePlainTextContent(item.Content)
		if err != nil {
			return nil, err
		}
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			texts = append(texts, trimmed)
		}
		if item.Reasoning != "" {
			reasonings = append(reasonings, item.Reasoning)
		}
		toolCalls = append(toolCalls, item.ToolCalls...)
		responsesOutput = append(responsesOutput, item.OpenAIResponsesOutput...)
		if responsesModel == "" && item.OpenAIResponsesModel != "" {
			responsesModel = item.OpenAIResponsesModel
		}
	}
	merged := map[string]any{
		"role":       "assistant",
		"content":    strings.Join(texts, "\n\n"),
		"tool_calls": toolCalls,
	}
	if len(reasonings) > 0 {
		merged["reasoning"] = strings.Join(reasonings, "\n")
	}
	if len(responsesOutput) > 0 {
		merged["openai_responses_output"] = responsesOutput
	}
	if responsesModel != "" {
		merged["openai_responses_model"] = responsesModel
	}
	return json.Marshal(merged)
}

// OutgoingRequest 是按协议构造好的 HTTP 请求；PreventRedirect 防止自定义密钥头在重定向时泄露给其他主机。
type OutgoingRequest struct {
	Request         *http.Request
	Body            []byte
	PreventRedirect bool
}

// historyToolCall 是从历史消息中读出的共用工具调用形状，Gemini 转换工具历史时使用。
type historyToolCall struct {
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// PrepareRequest 按 Config.Protocol 将统一请求转为对应协议的流式 HTTP 请求。
func PrepareRequest(ctx context.Context, config Config, request Request) (OutgoingRequest, error) {
	switch config.Protocol {
	case ProtocolOpenAI:
		return prepareOpenAIRequest(ctx, config, request)
	case ProtocolOpenAIResponses:
		return prepareOpenAIResponsesRequest(ctx, config, request)
	case ProtocolGemini:
		return prepareGeminiRequest(ctx, config, request)
	default:
		return OutgoingRequest{}, fmt.Errorf("unsupported model protocol: %s", config.Protocol)
	}
}

// DecodeStream 按协议将完整接收的 SSE 分片拼回统一响应；incomplete 为真表示流在完成前断开，可重试。
func DecodeStream(protocol Protocol, payloads [][]byte, request Request) (Response, bool, error) {
	switch protocol {
	case ProtocolOpenAI:
		return decodeOpenAIStream(payloads)
	case ProtocolOpenAIResponses:
		return decodeOpenAIResponsesStream(payloads, request)
	case ProtocolGemini:
		return decodeGeminiStream(payloads, request)
	default:
		return Response{}, false, fmt.Errorf("unsupported model protocol: %s", protocol)
	}
}
