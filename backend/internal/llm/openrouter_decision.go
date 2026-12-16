// 本文件实现 OpenRouter Decisions API（POST /api/alpha/decisions）调用：使用专属决策模型对文本或多模态状态并行回答结构化决策问题，并返回校准概率、置信度与上游精确费用。

package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/shopspring/decimal"
)

const (
	// OpenRouterDecisionModel 是外部采集分流默认使用的专属 System One 决策模型。
	OpenRouterDecisionModel = "liquid/d1.3-ultra"
	// GeminiDecisionModel 是 OpenRouter Decisions API 提供的 Google 最新多模态决策模型别名，用于主回复质检。
	GeminiDecisionModel = "~google/gemini-decision-latest"
	// maxDecisionResponseBytes 限制单次决策接口响应体的最大读取字节数。
	maxDecisionResponseBytes = 1 << 20
)

// DecisionQuestion 描述提交给 OpenRouter Decisions API 的单个评估问题（支持 noul 是/否与 choice 多选）。
type DecisionQuestion struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria,omitempty"`
}

// DecisionAnswer 描述 OpenRouter Decisions API 返回的单个问题结果；生产代码须先检查 Type 再读取概率字段（拒答时为 refusal）。
type DecisionAnswer struct {
	Type          string             `json:"type"`
	Noul          *float64           `json:"noul,omitempty"`
	Choice        string             `json:"choice,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Confidence    *float64           `json:"confidence,omitempty"`
}

// DecisionUsage 记录单次决策调用的输入 Token 消耗与上游实际计费。
type DecisionUsage struct {
	InputTokens int32
	Cost        *decimal.Decimal
}

// DecisionResult 保存单次 Decisions API 调用的完整结构化结果。
type DecisionResult struct {
	ID       string
	Model    string
	Provider string
	Answers  map[string]DecisionAnswer
	Usage    DecisionUsage
}

// DecisionError 区分上游 Decisions API 的可重试临时故障（超时/网络/429/5xx）与不可重试请求错误（其余 4xx）。
type DecisionError struct {
	StatusCode int
	Message    string
	Retryable  bool
	Err        error
}

// Error 返回易读的决策接口错误描述。
func (e *DecisionError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("openrouter decisions api failed with status %d", e.StatusCode)
}

// Unwrap 暴露底层网络或读写错误，支持 errors.Is / errors.As 判断。
func (e *DecisionError) Unwrap() error {
	return e.Err
}

// IsRetryableDecisionError 判断一次决策调用失败是否属于适合退避重试的临时故障。
func IsRetryableDecisionError(err error) bool {
	var decisionErr *DecisionError
	return errors.As(err, &decisionErr) && decisionErr.Retryable
}

// openRouterDecisionsEndpoint 将 OpenRouter 的 /api/v1 根地址转换为 /api/alpha/decisions 端点。
func openRouterDecisionsEndpoint(baseURL string) string {
	base := strings.TrimRight(baseURL, "/")
	if trimmed, ok := strings.CutSuffix(base, "/v1"); ok {
		return trimmed + "/alpha/decisions"
	}
	return base + "/alpha/decisions"
}

// EvaluateOpenRouterDecision 向 OpenRouter /api/alpha/decisions 发送一次单轮评估请求（state 支持字符串、对象或含顶层 image_url 的多模态数组），并返回各问题的概率、置信度与上游计费。
func EvaluateOpenRouterDecision(
	ctx context.Context,
	httpClient *http.Client,
	config Config,
	model string,
	state any,
	questions map[string]DecisionQuestion,
) (DecisionResult, error) {
	if config.APIKey == "" || config.BaseURL == "" {
		return DecisionResult{}, fmt.Errorf("openrouter decision requires OpenRouter API config")
	}
	if strings.TrimSpace(model) == "" {
		return DecisionResult{}, fmt.Errorf("openrouter decision requires model")
	}
	if len(questions) == 0 {
		return DecisionResult{}, fmt.Errorf("openrouter decision requires at least one question")
	}

	payload, err := json.Marshal(struct {
		Model     string                      `json:"model"`
		State     any                         `json:"state"`
		Questions map[string]DecisionQuestion `json:"questions"`
	}{
		Model:     model,
		State:     state,
		Questions: questions,
	})
	if err != nil {
		return DecisionResult{}, fmt.Errorf("marshal openrouter decision request: %w", err)
	}

	endpoint := openRouterDecisionsEndpoint(config.BaseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return DecisionResult{}, fmt.Errorf("build openrouter decision request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+config.APIKey)
	req.Header.Set("User-Agent", "aether")
	req.Header.Set("Content-Type", "application/json")

	// 禁止自动跟随重定向，防止 Authorization 请求头泄露到其他主机。
	client := *httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	resp, err := client.Do(req)
	if err != nil {
		return DecisionResult{}, &DecisionError{
			Message:   fmt.Sprintf("call openrouter decisions api: %v", err),
			Retryable: true,
			Err:       err,
		}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDecisionResponseBytes+1))
	if err != nil {
		return DecisionResult{}, &DecisionError{
			Message:   fmt.Sprintf("read openrouter decisions response: %v", err),
			Retryable: true,
			Err:       err,
		}
	}
	if len(body) > maxDecisionResponseBytes {
		return DecisionResult{}, fmt.Errorf("openrouter decisions response exceeds %d bytes", maxDecisionResponseBytes)
	}
	if resp.StatusCode != http.StatusOK {
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError
		return DecisionResult{}, &DecisionError{
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("openrouter decisions api returned %d: %.500s", resp.StatusCode, body),
			Retryable:  retryable,
		}
	}

	var wire struct {
		ID       string                    `json:"id"`
		Model    string                    `json:"model"`
		Provider string                    `json:"provider"`
		Answers  map[string]DecisionAnswer `json:"answers"`
		Usage    struct {
			InputTokens int32            `json:"input_tokens"`
			Cost        *decimal.Decimal `json:"cost"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return DecisionResult{}, fmt.Errorf("decode openrouter decisions response: %w", err)
	}
	if len(wire.Answers) == 0 {
		return DecisionResult{}, fmt.Errorf("openrouter decisions api returned no answers")
	}

	resolvedModel := wire.Model
	if resolvedModel == "" {
		resolvedModel = model
	}

	return DecisionResult{
		ID:       wire.ID,
		Model:    resolvedModel,
		Provider: wire.Provider,
		Answers:  wire.Answers,
		Usage: DecisionUsage{
			InputTokens: wire.Usage.InputTokens,
			Cost:        wire.Usage.Cost,
		},
	}, nil
}
