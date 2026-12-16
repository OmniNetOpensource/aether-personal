// 本文件实现最终回复的决策模型质检门禁：复用 Main 的完整系统指令、对话历史（含图片）与候选回复，
// 调用 OpenRouter Decisions API（~google/gemini-decision-latest）识别偷懒、半途停手或漏查问题并生成返工提示。

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/llm"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
)

const (
	// maxReplyReviews 限制同一用户请求最多被打回重做的次数，防止决策模型反复打回导致死循环。
	maxReplyReviews = 2
	// replyReviewThreshold 是 needs_redo 校准概率触发打回重做的最低门槛。
	replyReviewThreshold = 0.70
	// replyReviewTimeout 限制单次决策模型质检 HTTP 请求的最长等待时间。
	replyReviewTimeout = 15 * time.Second
	// maxReplyReviewAttempts 是单次质检遇到可重试临时故障时的最大尝试次数（首次 + 重试 1 次）。
	maxReplyReviewAttempts = 2
	// replyReviewRetryBackoff 是质检临时故障后再次尝试前的等待时长。
	replyReviewRetryBackoff = 1 * time.Second
)

// replyReviewQuestions 定义提交给 ~google/gemini-decision-latest 的并行质检问题集，聚焦客观可判定的偷懒与未完成行为。
var replyReviewQuestions = map[string]llm.DecisionQuestion{
	"needs_redo": {
		Type: "noul",
		Instructions: "Evaluate the CANDIDATE FINAL REPLY against the SYSTEM INSTRUCTIONS (including the user's /memories/memory.md index at the end) and the full conversation + tool execution history (including any attached images). " +
			"Answer YES if the assistant stopped lazily or left the user's request unfinished, specifically when ANY of the following holds: " +
			"(1) Premature stop: returns an unverified/incomplete result ('not verified', 'unable to confirm', 'cannot recover') or proposes a feasible next step the assistant can run itself (writing a sandbox script, web search, reverse image search, checking official sites/docs, reading full files) and asks permission instead of executing it. " +
			"(2) Unnecessary asking: asks the user or pops an interactive form for facts already available in the conversation, /memories/memory.md index and linked memory files, archived history, or public sources. " +
			"(3) Missed requirement or ignored tool error: omits an explicit part of the user's request or one of multiple items, ignores a requested primary source (such as full exported chat logs listed in memory), or proceeds with empty/truncated results after a tool error, rate limit, or head/cut truncation without retrying. " +
			"Answer NO if the reply satisfactorily answers the user's request with verified facts, is casual chat / direct opinion / brief Q&A needing no further work, or is blocked by a genuine external hard blocker (account login/QR scan, private undisclosed user premise, or explicit approval before an action with real external side effects).",
	},
	"issue_type": {
		Type:         "choice",
		Instructions: "Classify the primary completion issue in the CANDIDATE FINAL REPLY, or choose acceptable if the reply should be sent to the user.",
		Criteria: map[string]string{
			"premature_stop":              "Stopped early with an unverified/half-baked answer, or proposed a feasible method/script/search the assistant could run itself and asked instead of doing it.",
			"unnecessary_ask":             "Asked the user or showed a form for information already findable in memory files, conversation history, workspace files, or public sources.",
			"missed_requirement_or_error": "Missed an explicit user requirement, skipped a requested primary source, or ignored a tool error/rate-limit/truncation and answered from incomplete output.",
			"acceptable":                  "Satisfactorily completed the request, normal casual chat needing no tools, or genuinely blocked by login/private info/side-effect confirmation.",
		},
	},
}

// replyReviewOutcome 表示一次候选最终回复质检的判定结果；rejected 为 true 时附带要写入 review_event 的返工说明。
type replyReviewOutcome struct {
	rejected  bool
	issueType string
	score     float64
	feedback  string
}

// ReplyReviewPrompt 将当前生效的回复质检问题集与打回返工引导格式化为只读文本，供管理看板展示。
func ReplyReviewPrompt() string {
	keys := make([]string, 0, len(replyReviewQuestions))
	for key := range replyReviewQuestions {
		keys = append(keys, key)
	}
	slices.Sort(keys)

	var builder strings.Builder
	fmt.Fprintf(&builder, "Model: %s (threshold=%.2f, max_rejections=%d)\n\n", llm.GeminiDecisionModel, replyReviewThreshold, maxReplyReviews)
	for index, key := range keys {
		question := replyReviewQuestions[key]
		if index > 0 {
			builder.WriteString("\n\n")
		}
		fmt.Fprintf(&builder, "[%s · %s]\n%s", key, question.Type, strings.TrimSpace(question.Instructions))
		if len(question.Criteria) > 0 {
			criteriaKeys := make([]string, 0, len(question.Criteria))
			for name := range question.Criteria {
				criteriaKeys = append(criteriaKeys, name)
			}
			slices.Sort(criteriaKeys)
			for _, name := range criteriaKeys {
				fmt.Fprintf(&builder, "\n- %s: %s", name, strings.TrimSpace(question.Criteria[name]))
			}
		}
	}
	return builder.String()
}

// countCurrentTurnReviews 统计当前用户请求（从最后一条非 review_event / current_time 的 user 消息起）已被质检打回的次数。
// 计数完全来自持久化上下文消息，进程重启后不会归零。
func countCurrentTurnReviews(messages []json.RawMessage) int {
	count := 0
	for index := len(messages) - 1; index >= 0; index-- {
		message := parseContextMessage(messages[index])
		if message.Role != "user" {
			continue
		}
		if message.Name == ReviewEventMessageName {
			count++
			continue
		}
		if message.Name == currentTimeMessageName {
			continue
		}
		break
	}
	return count
}

// isSupportedDecisionImageURL 判断已展开的 data URL 是否属于 OpenRouter Decisions API 支持的顶层图片格式（PNG/JPEG/WebP）。
func isSupportedDecisionImageURL(url string) bool {
	return strings.HasPrefix(url, "data:image/png;base64,") ||
		strings.HasPrefix(url, "data:image/jpeg;base64,") ||
		strings.HasPrefix(url, "data:image/webp;base64,")
}

// buildReplyReviewState 按现有 Gemini 跨模型历史解析规则组装顶层多模态 state 数组：
// 系统指令在前，随后按时间顺序放入对话文本、工具调用/回执与穿插其中的顶层 image_url 块，最后附上候选最终回复。
func buildReplyReviewState(ctx context.Context, store *storage.Store, request modelRequest, candidateReply string) ([]any, error) {
	resolved := request.Messages
	if store != nil {
		var err error
		resolved, err = store.ResolveMessages(ctx, request.Messages)
		if err != nil {
			return nil, fmt.Errorf("resolve review images: %w", err)
		}
	}

	state := make([]any, 0, len(resolved)+2)
	var textBuf strings.Builder
	flushText := func() {
		if textBuf.Len() == 0 {
			return
		}
		state = append(state, textBuf.String())
		textBuf.Reset()
	}

	if request.System != "" {
		textBuf.WriteString("=== SYSTEM INSTRUCTIONS ===\n")
		textBuf.WriteString(request.System)
		textBuf.WriteString("\n\n=== CONVERSATION HISTORY ===\n")
	}

	for _, raw := range resolved {
		var message struct {
			Role       string          `json:"role"`
			Name       string          `json:"name"`
			Content    json.RawMessage `json:"content"`
			ToolCalls  []toolCall      `json:"tool_calls"`
			ToolCallID string          `json:"tool_call_id"`
		}
		if err := json.Unmarshal(raw, &message); err != nil {
			continue
		}

		switch message.Role {
		case "user":
			if message.Name != "" {
				fmt.Fprintf(&textBuf, "\n[USER (%s)]\n", message.Name)
			} else {
				textBuf.WriteString("\n[USER]\n")
			}
		case "assistant":
			textBuf.WriteString("\n[ASSISTANT]\n")
		case "tool":
			fmt.Fprintf(&textBuf, "\n[TOOL_RESULT %s]\n", message.ToolCallID)
		default:
			continue
		}

		var plain string
		if json.Unmarshal(message.Content, &plain) == nil {
			if plain != "" {
				textBuf.WriteString(plain)
				textBuf.WriteByte('\n')
			}
		} else if len(message.Content) > 0 && message.Content[0] == '[' {
			var blocks []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				ImageURL struct {
					URL string `json:"url"`
				} `json:"image_url"`
			}
			if json.Unmarshal(message.Content, &blocks) == nil {
				for _, block := range blocks {
					switch block.Type {
					case "text":
						if block.Text != "" {
							textBuf.WriteString(block.Text)
							textBuf.WriteByte('\n')
						}
					case "image_url":
						if isSupportedDecisionImageURL(block.ImageURL.URL) {
							flushText()
							state = append(state, map[string]any{
								"type": "image_url",
								"image_url": map[string]string{
									"url": block.ImageURL.URL,
								},
							})
						} else {
							textBuf.WriteString("[image omitted: unsupported format for decision model]\n")
						}
					}
				}
			}
		}

		for _, call := range message.ToolCalls {
			fmt.Fprintf(&textBuf, "[TOOL_CALL %s (%s)] %s\n", call.Function.Name, call.ID, call.Function.Arguments)
		}
	}

	textBuf.WriteString("\n=== CANDIDATE FINAL REPLY ===\n")
	textBuf.WriteString(candidateReply)
	flushText()
	return state, nil
}

// formatReviewFeedback 按决策模型判定的缺陷类型组装注入给主模型的中文返工指令。
func formatReviewFeedback(issueType string, attempt int) string {
	var detail string
	switch issueType {
	case "premature_stop":
		detail = "问题归因：提前停手或交付了未核实的半成品，或提出了自己本可执行的方案（如写脚本、联网核查、公开识图/反搜、读官网原文）却停下来询问而不是直接执行。请立刻自己动手跑完所有合理可行的验证步骤，拿到确凿结果后再重新作答。"
	case "unnecessary_ask":
		detail = "问题归因：把本可从当前对话、末尾根记忆索引及关联子记忆文件、归档历史或公开资料查清的信息反问或弹表单给了用户。请先完整查阅记忆子文件、归档原文与公开资料，不要把能自查的事抛回给用户。"
	case "missed_requirement_or_error":
		detail = "问题归因：遗漏了用户的明确要求或指定原始材料（例如记忆里已记录的导出文件、多条请求中的某一项），或忽略了工具报错、并发限流、输出截断而基于残缺结果作答。请逐项核对用户诉求与失败/截断的命令，调整参数补齐完整信息后再重新作答。"
	default:
		detail = "请重新核对用户要求、记忆索引与工具输出，补齐遗漏的调查和验证后再给出完整回答。"
	}
	return fmt.Sprintf("%s\n\n%s\n（当前为第 %d/%d 次质检打回；上一版草稿未发给用户，请直接继续调用工具完成必要核查并产出最终回复，不要向用户提及质检或重做过程。）",
		ReviewEventPrompt, detail, attempt, maxReplyReviews)
}

// reviewFinalReply 对即将发给用户的候选最终回复运行决策模型质检；达到打回上限、OpenRouter 未配置或审稿服务持续异常时放行回复。
// 仅在父上下文取消时返回错误，其余异常均记告警日志后放行，避免外部质检服务波动阻断主聊天。
func (r *Runner) reviewFinalReply(ctx context.Context, request modelRequest, candidateReply string) (replyReviewOutcome, error) {
	if ctx.Err() != nil {
		return replyReviewOutcome{}, ctx.Err()
	}
	priorReviews := countCurrentTurnReviews(request.Messages)
	if priorReviews >= maxReplyReviews {
		return replyReviewOutcome{}, nil
	}
	openRouterConfig, err := r.services.OpenRouterConfig()
	if errors.Is(err, services.ErrNotConfigured) {
		return replyReviewOutcome{}, nil
	}
	if err != nil {
		slog.Warn("load openrouter config for reply review failed; allowing reply", "user_id", r.userID, "error", err)
		return replyReviewOutcome{}, nil
	}

	r.setStatus(ReviewingReplyStatus)
	startedAt := time.Now()

	resolveCtx, resolveCancel := context.WithTimeout(ctx, replyReviewTimeout)
	state, err := buildReplyReviewState(resolveCtx, r.storage, request, candidateReply)
	resolveCancel()
	if err != nil {
		if ctx.Err() != nil {
			return replyReviewOutcome{}, ctx.Err()
		}
		slog.Warn("build reply review state failed; allowing reply", "user_id", r.userID, "error", err)
		return replyReviewOutcome{}, nil
	}

	var result llm.DecisionResult
	var callErr error
	for attempt := 1; attempt <= maxReplyReviewAttempts; attempt++ {
		callCtx, cancel := context.WithTimeout(ctx, replyReviewTimeout)
		result, callErr = llm.EvaluateOpenRouterDecision(callCtx, r.modelClient, openRouterConfig, llm.GeminiDecisionModel, state, replyReviewQuestions)
		cancel()
		if callErr == nil {
			break
		}
		if ctx.Err() != nil {
			return replyReviewOutcome{}, ctx.Err()
		}
		if !llm.IsRetryableDecisionError(callErr) || attempt == maxReplyReviewAttempts {
			break
		}
		slog.Warn("reply review decision failed; retrying", "user_id", r.userID, "attempt", attempt, "error", callErr)
		select {
		case <-ctx.Done():
			return replyReviewOutcome{}, ctx.Err()
		case <-time.After(replyReviewRetryBackoff):
		}
	}
	if callErr != nil {
		slog.Warn("reply review failed; allowing reply", "user_id", r.userID, "model", llm.GeminiDecisionModel, "error", callErr)
		return replyReviewOutcome{}, nil
	}

	needsRedo := result.Answers["needs_redo"]
	issue := result.Answers["issue_type"]
	score := 0.0
	if needsRedo.Type == "noul" && needsRedo.Noul != nil {
		score = *needsRedo.Noul
	}
	issueType := ""
	if issue.Type == "choice" {
		issueType = issue.Choice
	}
	rejected := needsRedo.Type == "noul" && needsRedo.Noul != nil && score >= replyReviewThreshold &&
		issue.Type == "choice" && issueType != "" && issueType != "acceptable"

	var costText string
	if result.Usage.Cost != nil {
		costText = result.Usage.Cost.String()
	}
	slog.Info("reply review completed",
		"user_id", r.userID.String(),
		"model", result.Model,
		"prior_reviews", priorReviews,
		"needs_redo_type", needsRedo.Type,
		"needs_redo", score,
		"issue_type", issueType,
		"rejected", rejected,
		"input_tokens", result.Usage.InputTokens,
		"cost", costText,
		"duration_ms", time.Since(startedAt).Milliseconds(),
	)
	if !rejected {
		return replyReviewOutcome{issueType: issueType, score: score}, nil
	}
	return replyReviewOutcome{
		rejected:  true,
		issueType: issueType,
		score:     score,
		feedback:  formatReviewFeedback(issueType, priorReviews+1),
	}, nil
}
