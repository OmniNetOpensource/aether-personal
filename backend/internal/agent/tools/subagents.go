// 本文件定义 Main 的同步通用子代理工具 subagent 及其参数校验与看板短标题提取；实际执行与断点续跑由 agent 包在请求后阶段分发。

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

// SubagentToolName 是 Main 同步委派通用子代理执行调研、分析或电脑任务的常驻工具名。
const SubagentToolName = "subagent"

const (
	maxSubagentTaskRunes  = 32000
	maxSubagentTitleRunes = 120
)

// subagentTool 声明同步通用子代理工具定义；真正执行与续跑由 agent 运行时在事务外分发。
var subagentTool = Tool{
	Name:               SubagentToolName,
	Definition:         json.RawMessage(`{"type":"function","function":{"name":"subagent","description":"Delegate a focused research, analysis, coding, file-processing, or browser/desktop task to a general-purpose subagent running in its own isolated context window, and receive its final answer directly as the tool result. Call subagent multiple times in parallel in the same turn for independent research angles or non-conflicting work to keep heavy reading, command output, and screenshots out of your main context. The subagent has read/search tools (search, search_twitter, fetch_url, read_image, search_message, read_message, search_collector_events, read-only memory view) AND on-demand personal Linux computer read/write tools via launch_sandbox (sandbox_execute_bash, sandbox_edit_file, computer_use, sandbox_fill_credential, sandbox_import_file), with a 15-minute execution limit. It does NOT see your conversation automatically, CANNOT send files directly to chat (sandbox_send_file), CANNOT write /memories or schedules, CANNOT open the user credential drawer (credentials), and CANNOT spawn nested subagents. Include every objective, constraint, URL, oss:// image/file reference, /mnt/workspace path, known credential_id, and expected deliverable inside task.","parameters":{"type":"object","additionalProperties":false,"properties":{"task":{"type":"string","maxLength":32000,"description":"Complete, self-contained task brief: exact goal, constraints, URLs, oss:// references, /mnt/workspace paths, any relevant credential_id, background from the conversation, and expected deliverable."}},"required":["task"]}}}`),
	OutsideTransaction: true,
	Execute: func(_ context.Context, _ Dependencies, _ *database.Queries, _ uuid.UUID, _ string) (string, error) {
		return "Error: subagent must be dispatched through the agent runner", nil
	},
}

// ParseSubagentTask 解析并校验 subagent 参数，返回规范化的任务正文与供看板展示的短标题。
func ParseSubagentTask(rawArguments string) (string, string, error) {
	var input struct {
		Task string `json:"task"`
	}
	if err := json.Unmarshal([]byte(rawArguments), &input); err != nil {
		return "", "", errors.New("arguments must be JSON with a task string")
	}
	task := strings.TrimSpace(input.Task)
	if task == "" || utf8.RuneCountInString(task) > maxSubagentTaskRunes {
		return "", "", errors.New("task (1 to 32000 characters) is required")
	}
	return task, deriveSubagentTitle(task), nil
}

// deriveSubagentTitle 从任务首行截取可读短标题，满足 subagents.title 长度约束并便于看板检索。
func deriveSubagentTitle(task string) string {
	firstLine := task
	for line := range strings.SplitSeq(task, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			firstLine = trimmed
			break
		}
	}
	collapsed := strings.Join(strings.Fields(firstLine), " ")
	runes := []rune(collapsed)
	if len(runes) <= maxSubagentTitleRunes {
		return collapsed
	}
	return strings.TrimSpace(string(runes[:maxSubagentTitleRunes-1])) + "…"
}
