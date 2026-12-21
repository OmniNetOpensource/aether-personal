// 本文件是 agent loop 的请求阶段：先在用户消息锁内核对租约与新输入并插入占位，再发出请求前阶段组装好的请求并收回完整回复；
// 请求一旦发出不再被新输入打断，完整回复由请求后阶段保存。

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/llm"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// chatResponse 与 modelRequest 是 llm 统一响应与请求的别名：Agent 内部沿用这两个名字，协议差异不进本包。
type chatResponse = llm.Response

// modelRequest 见 chatResponse 的说明。
type modelRequest = llm.Request

// providerQuotaError 标识上游模型渠道返回 HTTP 402（余额或额度不足）：不在当前模型重复重试，由请求后阶段决定是否切换备用模型。
type providerQuotaError struct {
	message string
}

// Error 返回原始供应商错误文案，保持日志与步骤错误记录格式一致。
func (e providerQuotaError) Error() string {
	return e.message
}

// sendRequest 是请求阶段的入口：发请求前先校验租约与是否有更新的 Main 输入，再插入占位；
// 请求一旦发出不再因新输入中途取消，期间到达的新消息排在占位之后留给下一轮处理。
func (r *Runner) sendRequest(ctx, budget context.Context, stepID uuid.UUID, request modelRequest) (uuid.UUID, chatResponse, bool, error) {
	var replyID uuid.UUID
	err := pgx.BeginFunc(ctx, r.databasePool, func(tx pgx.Tx) error {
		q := database.New(tx)
		if err := r.lockAndVerifyLease(ctx, q); err != nil {
			return err
		}
		newer, err := q.HasNewMainInput(ctx, database.HasNewMainInputParams{UserID: r.userID, Through: request.InputSequence})
		if err != nil {
			return err
		}
		if newer {
			return errNewInput
		}
		replyID, err = q.ReserveMainReply(ctx, database.ReserveMainReplyParams{
			UserID: r.userID,
			StepID: &stepID,
		})
		return err
	})
	if err != nil {
		return uuid.Nil, chatResponse{}, false, err
	}
	broadcaster := newStreamBroadcaster(r.redisClient, r.userID, replyID)
	statusUpdated := false
	replyingAnnounced := false
	thoughts := newThoughtHeadingExtractor(func(title string) {
		if replyingAnnounced {
			return
		}
		statusUpdated = true
		r.setStatus(title)
	})
	onThoughtDelta := func(delta string) {
		// 多条消息之间再次进入推理时，先刷出上一段正文缓冲并把状态条切回思考态，便于前端展示新阶段标题。
		if replyingAnnounced {
			broadcaster.flush()
			replyingAnnounced = false
			statusUpdated = true
			r.setStatus(DefaultThinkingStatus)
		}
		thoughts.push(delta)
	}
	onTextDelta := func(index int, delta string) {
		if !replyingAnnounced && strings.TrimSpace(delta) != "" {
			thoughts.flush()
			replyingAnnounced = true
			statusUpdated = true
			r.setStatus(ReplyingStatus)
		}
		broadcaster.push(index, delta)
	}
	response, retryable, err := r.sendModelRequestWithStream(budget, request, onTextDelta, onThoughtDelta)
	if err != nil {
		r.resetStream(replyID)
		if statusUpdated {
			r.setStatus(DefaultThinkingStatus)
		}
		return uuid.Nil, response, retryable, err
	}
	thoughts.flush()
	broadcaster.flush()
	return replyID, response, false, nil
}

// sendModelRequest 发送一次不需要向前端流式推送正文的模型请求（如上下文压缩）。
func (r *Runner) sendModelRequest(ctx context.Context, prepared modelRequest) (response chatResponse, retryable bool, err error) {
	return r.sendModelRequestWithStream(ctx, prepared, nil, nil)
}

// sendModelRequestWithStream 发送一次已组装好的模型请求：按当前模型能力降级不兼容的历史图片引用，再展开图片并解析供应商配置，边读 SSE 边回调可见正文与思考摘要增量，流结束后统一解码。
func (r *Runner) sendModelRequestWithStream(ctx context.Context, prepared modelRequest, onTextDelta func(int, string), onThoughtDelta func(string)) (response chatResponse, retryable bool, err error) {
	if !DisplayCapabilitiesFor(prepared.Model).Image {
		prepared.Messages = degradeImageBlocks(prepared.Messages)
	}
	resolved, err := r.storage.ResolveMessages(ctx, prepared.Messages)
	if err != nil {
		return response, false, err
	}
	prepared.Messages = resolved
	llmConfig, upstreamModel, err := r.services.ResolveModelConfig(ctx, prepared.Model)
	if err != nil {
		return response, false, err
	}
	prepared.Model = upstreamModel
	outgoing, err := llm.PrepareRequest(ctx, llmConfig, prepared)
	if err != nil {
		return response, false, err
	}
	request := outgoing.Request

	client := *r.modelClient
	if outgoing.PreventRedirect {
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	httpResponse, err := client.Do(request)
	if err != nil {
		return response, true, err
	}
	defer httpResponse.Body.Close()
	if httpResponse.StatusCode != http.StatusOK {
		responseBody, err := io.ReadAll(io.LimitReader(httpResponse.Body, llm.MaxResponseBytes+1))
		if len(responseBody) > llm.MaxResponseBytes {
			responseBody = responseBody[:llm.MaxResponseBytes]
		}
		if err != nil {
			return response, true, err
		}
		message := fmt.Sprintf("model provider returned %d: %.500s", httpResponse.StatusCode, responseBody)
		if httpResponse.StatusCode == http.StatusPaymentRequired {
			return response, false, providerQuotaError{message: message}
		}
		retryable := httpResponse.StatusCode == http.StatusTooManyRequests || httpResponse.StatusCode >= 500
		return response, retryable, errors.New(message)
	}
	var onPayload func([]byte)
	if onTextDelta != nil || onThoughtDelta != nil {
		extractor := llm.NewStreamExtractor(llmConfig.Protocol)
		onPayload = func(payload []byte) {
			delta := extractor.Extract(payload)
			if onThoughtDelta != nil && delta.Thought != "" {
				onThoughtDelta(delta.Thought)
			}
			if onTextDelta != nil && delta.Text != "" {
				onTextDelta(delta.MessageIndex, delta.Text)
			}
		}
	}
	payloads, _, truncated, readErr := llm.ReadSSEStream(httpResponse.Body, onPayload)
	if truncated {
		return response, false, fmt.Errorf("model response exceeds 8 MiB")
	}
	if readErr != nil {
		return response, true, readErr
	}
	var incomplete bool
	var decodeErr error
	response, incomplete, decodeErr = llm.DecodeStream(llmConfig.Protocol, payloads, prepared)
	if response.Usage.PromptTokens != nil && *response.Usage.PromptTokens < 0 {
		response.Usage.PromptTokens = nil
	}
	if response.Usage.CachedTokens != nil && *response.Usage.CachedTokens < 0 {
		response.Usage.CachedTokens = nil
	}
	if response.Usage.CompletionTokens != nil && *response.Usage.CompletionTokens < 0 {
		response.Usage.CompletionTokens = nil
	}
	if response.Usage.Cost != nil && response.Usage.Cost.IsNegative() {
		response.Usage.Cost = nil
	}
	if decodeErr != nil {
		return response, incomplete, decodeErr
	}
	// 记录 OpenAI Responses 的缓存命中与路由响应头摘要，用于线上观测粘性路由与上游是否下发 turn-state 等路由头。
	if llmConfig.Protocol == llm.ProtocolOpenAIResponses {
		var inputTokens, cachedTokens int32
		if response.Usage.PromptTokens != nil {
			inputTokens = *response.Usage.PromptTokens
		}
		if response.Usage.CachedTokens != nil {
			cachedTokens = *response.Usage.CachedTokens
		}
		var routingHeaders []string
		for name := range httpResponse.Header {
			lower := strings.ToLower(name)
			if strings.HasPrefix(lower, "x-codex-") || strings.Contains(lower, "session") || strings.Contains(lower, "affinity") || strings.Contains(lower, "cache") {
				routingHeaders = append(routingHeaders, lower)
			}
		}
		slices.Sort(routingHeaders)
		slog.Info("openai responses completed",
			"user_id", r.userID.String(),
			"model", prepared.Model,
			"session_id", prepared.SessionID,
			"response_id", response.ID,
			"input_tokens", inputTokens,
			"cached_tokens", cachedTokens,
			"x_request_id", httpResponse.Header.Get("X-Request-Id"),
			"openai_processing_ms", httpResponse.Header.Get("Openai-Processing-Ms"),
			"turn_state_present", httpResponse.Header.Get("X-Codex-Turn-State") != "",
			"routing_headers", routingHeaders,
		)
	}
	if len(response.Messages) == 0 {
		return response, false, fmt.Errorf("model provider returned no messages")
	}
	for _, raw := range response.Messages {
		var message struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(raw, &message) != nil || message.Role != "assistant" {
			return response, false, fmt.Errorf("model provider returned invalid assistant message")
		}
	}
	return response, false, nil
}

// degradeImageBlocks 在当前生效模型不支持视觉输入时，将发往上游的消息副本里的 image_url 块降级为不可读取说明文本，数据库原始记录保持不变。
func degradeImageBlocks(messages []json.RawMessage) []json.RawMessage {
	out := make([]json.RawMessage, len(messages))
	copy(out, messages)
	for index, raw := range messages {
		var message map[string]json.RawMessage
		if json.Unmarshal(raw, &message) != nil {
			continue
		}
		var blocks []map[string]json.RawMessage
		if json.Unmarshal(message["content"], &blocks) != nil {
			continue
		}
		changed := false
		for blockIndex, block := range blocks {
			var kind string
			_ = json.Unmarshal(block["type"], &kind)
			if kind != "image_url" {
				continue
			}
			var image struct {
				URL string `json:"url"`
			}
			_ = json.Unmarshal(block["image_url"], &image)
			note := "[image omitted: active model/channel does not support image input]"
			if image.URL != "" {
				note = fmt.Sprintf("[image omitted: active model/channel does not support image input; source: %s]", image.URL)
			}
			blocks[blockIndex] = map[string]json.RawMessage{
				"type": json.RawMessage(`"text"`),
			}
			blocks[blockIndex]["text"], _ = json.Marshal(note)
			changed = true
		}
		if !changed {
			continue
		}
		message["content"], _ = json.Marshal(blocks)
		out[index], _ = json.Marshal(message)
	}
	return out
}
