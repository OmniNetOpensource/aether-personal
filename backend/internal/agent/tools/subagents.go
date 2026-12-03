// 本文件定义 Main 的同步只读调研工具 delegate_research 及其参数校验与看板短标题提取；实际执行与断点续跑由 agent 包在请求后阶段分发。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// DelegateResearchName 是 Main 同步委派只读子助手完成调研与查证的常驻工具名。
const DelegateResearchName = "delegate_research"

const (
	maxDelegateResearchQuestionRunes = 32000
	maxDelegateResearchTitleRunes    = 120
)

// delegateResearchTool 声明同步只读调研工具定义；真正执行与续跑由 agent 运行时在事务外分发。
var delegateResearchTool = Tool{
	Name:               DelegateResearchName,
	Definition:         json.RawMessage(`{"type":"function","function":{"name":"delegate_research","description":"Delegate a focused, read-only research, multi-page reading, or history/memory lookup task to a dedicated research assistant running in its own clean context window, and receive its sourced answer directly as the tool result. Call delegate_research multiple times in parallel in the same turn to investigate multiple angles or keep heavy reading out of your main context. The research assistant has read-only tools (search, search_twitter, fetch_url, read_image, search_message, read_message, search_collector_events, and read-only memory view). It does NOT see your conversation automatically and has NO computer/sandbox, schedule, or memory-write tools—include every objective, user constraint, URL, oss:// image reference, and relevant background inside question.","parameters":{"type":"object","additionalProperties":false,"properties":{"question":{"type":"string","maxLength":32000,"description":"Complete, self-contained research brief or question: exact goal, constraints, URLs, oss:// image references, and all relevant background from the conversation."}},"required":["question"]}}}`),
	OutsideTransaction: true,
	Execute: func(_ context.Context, _ Dependencies, _ *database.Queries, _ uuid.UUID, _ string) (string, error) {
		return "Error: delegate_research must be dispatched through the agent runner", nil
	},
}

// ParseDelegateResearch 解析并校验 delegate_research 参数，返回规范化的问题正文与供看板展示的短标题。
func ParseDelegateResearch(rawArguments string) (string, string, error) {
	var input struct {
		Question string `json:"question"`
	}
	if err := json.Unmarshal([]byte(rawArguments), &input); err != nil {
		return "", "", errors.New("arguments must be JSON with a question string")
	}
	question := strings.TrimSpace(input.Question)
	if question == "" || utf8.RuneCountInString(question) > maxDelegateResearchQuestionRunes {
		return "", "", errors.New("question (1 to 32000 characters) is required")
	}
	return question, deriveDelegateResearchTitle(question), nil
}

// deriveDelegateResearchTitle 从问题首行截取可读短标题，满足 subagents.title 长度约束并便于看板检索。
func deriveDelegateResearchTitle(question string) string {
	firstLine := question
	for line := range strings.SplitSeq(question, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			firstLine = trimmed
			break
		}
	}
	collapsed := strings.Join(strings.Fields(firstLine), " ")
	runes := []rune(collapsed)
	if len(runes) <= maxDelegateResearchTitleRunes {
		return collapsed
	}
	return strings.TrimSpace(string(runes[:maxDelegateResearchTitleRunes-1])) + "…"
}
