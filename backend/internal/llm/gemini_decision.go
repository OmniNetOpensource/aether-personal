// 本文件实现 Google Gemini Decisions API（gemini-decision-1）调用：在单次前向评估中对共享文本输入并行回答结构化决策问题，零输出 Token 并返回校准概率与置信度。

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
	// GeminiDecisionModel 是 Google 官方专用决策模型标识，走 v1beta/decisions 端点且输出 Token 为 0。
	GeminiDecisionModel = "gemini-decision-1"
	// maxDecisionResponseBytes 限制单次决策接口响应体的最大读取字节数。
	maxDecisionResponseBytes = 1 << 20
)

// geminiDecisionInputRatePerMillion 是 gemini-decision-1 每百万输入 Token 的美元单价（输出不计费）。
var geminiDecisionInputRatePerMillion = decimal.RequireFromString("0.10")

// DecisionQuestion 描述提交给 Gemini Decisions API 的单个评估问题（支持 noul 是/否与 choice 多选）。
type DecisionQuestion struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria,omitempty"`
}

// DecisionAnswer 描述 Gemini Decisions API 返回的单个问题结果，包含校准概率与置信度。
type DecisionAnswer struct {
	Type          string             `json:"type"`
	Noul          *float64           `json:"noul,omitempty"`
	Choice        string             `json:"choice,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Confidence    float64            `json:"confidence"`
}

// DecisionUsage 记录单次决策调用的输入 Token 消耗与估算费用。
type DecisionUsage struct {
	InputTokens int32
	Cost        *decimal.Decimal
}

// DecisionResult 保存单次 Decisions API 调用的完整结构化结果。
type DecisionResult struct {
	ID      string
	Model   string
	Answers map[string]DecisionAnswer
	Usage   DecisionUsage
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
	return fmt.Sprintf("gemini decisions api failed with status %d", e.StatusCode)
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

// EvaluateGeminiDecision 向 Gemini v1beta/decisions 发送一次单轮评估请求，并返回各问题的概率与置信度。
func EvaluateGeminiDecision(
	ctx context.Context,
	httpClient *http.Client,
	config Config,
	input string,
	questions map[string]DecisionQuestion,
) (DecisionResult, error) {
	if config.Protocol != ProtocolGemini || config.APIKey == "" {
		return DecisionResult{}, fmt.Errorf("gemini decision requires Gemini API config")
	}
	if len(questions) == 0 {
		return DecisionResult{}, fmt.Errorf("gemini decision requires at least one question")
	}

	payload, err := json.Marshal(struct {
		Model     string                      `json:"model"`
		Input     string                      `json:"input"`
		Questions map[string]DecisionQuestion `json:"questions"`
	}{
		Model:     GeminiDecisionModel,
		Input:     input,
		Questions: questions,
	})
	if err != nil {
		return DecisionResult{}, fmt.Errorf("marshal gemini decision request: %w", err)
	}

	endpoint := strings.TrimRight(config.BaseURL, "/") + "/v1beta/decisions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return DecisionResult{}, fmt.Errorf("build gemini decision request: %w", err)
	}
	req.Header.Set("x-goog-api-key", config.APIKey)
	req.Header.Set("User-Agent", "aether")
	req.Header.Set("Content-Type", "application/json")

	// 禁止自动跟随重定向，防止自定义 API Key 请求头泄露到其他主机。
	client := *httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	resp, err := client.Do(req)
	if err != nil {
		return DecisionResult{}, &DecisionError{
			Message:   fmt.Sprintf("call gemini decisions api: %v", err),
			Retryable: true,
			Err:       err,
		}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDecisionResponseBytes+1))
	if err != nil {
		return DecisionResult{}, &DecisionError{
			Message:   fmt.Sprintf("read gemini decisions response: %v", err),
			Retryable: true,
			Err:       err,
		}
	}
	if len(body) > maxDecisionResponseBytes {
		return DecisionResult{}, fmt.Errorf("gemini decisions response exceeds %d bytes", maxDecisionResponseBytes)
	}
	if resp.StatusCode != http.StatusOK {
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError
		return DecisionResult{}, &DecisionError{
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("gemini decisions api returned %d: %.500s", resp.StatusCode, body),
			Retryable:  retryable,
		}
	}

	var wire struct {
		ID      string                    `json:"id"`
		Model   string                    `json:"model"`
		Answers map[string]DecisionAnswer `json:"answers"`
		Usage   struct {
			TotalInputTokens *int32 `json:"total_input_tokens"`
			PromptTokens     *int32 `json:"prompt_tokens"`
			TotalTokens      *int32 `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return DecisionResult{}, fmt.Errorf("decode gemini decisions response: %w", err)
	}
	if len(wire.Answers) == 0 {
		return DecisionResult{}, fmt.Errorf("gemini decisions api returned no answers")
	}

	inputTokens := firstPositiveInt32(wire.Usage.TotalInputTokens, wire.Usage.PromptTokens, wire.Usage.TotalTokens)
	var cost *decimal.Decimal
	if inputTokens > 0 {
		estimated := decimal.NewFromInt32(inputTokens).Mul(geminiDecisionInputRatePerMillion).Div(decimal.NewFromInt(1_000_000))
		cost = &estimated
	}

	return DecisionResult{
		ID:      wire.ID,
		Model:   wire.Model,
		Answers: wire.Answers,
		Usage: DecisionUsage{
			InputTokens: inputTokens,
			Cost:        cost,
		},
	}, nil
}

// firstPositiveInt32 按优先级挑出第一个正的 Token 计数，兼容 v1beta 响应中不同命名字段。
func firstPositiveInt32(candidates ...*int32) int32 {
	for _, value := range candidates {
		if value != nil && *value > 0 {
			return *value
		}
	}
	return 0
}
