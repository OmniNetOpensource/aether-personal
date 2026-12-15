// 本文件实现单工具架构的唯一模型工具 bash：提供工具声明、参数严格解码、沙箱命令执行、同轮输出预算裁剪与多模态回执块校验。

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/google/uuid"
)

const (
	// BashToolName 是暴露给 Main 模型的统一命令执行工具名。
	BashToolName = "bash"

	// InterruptedBashReceipt 在进程重启恢复或运行失败收尾遇到未完成 bash 调用时写入，明确告知模型严禁盲目重跑并先核对现场状态。
	InterruptedBashReceipt = `{"status":"interrupted","message":"未能确认执行结果。命令可能尚未启动、仍在运行或已经完成。请先检查进程、文件或业务记录，避免重复执行。"}`

	// maxSingleBashOutputRunes 是单次 bash 回执保留 stdout/stderr 正文的字符上限，防止单条大输出撑爆模型上下文。
	maxSingleBashOutputRunes = 24000
	// maxTurnBashOutputRunes 是同一轮并行多个 bash 调用共享的 stdout/stderr 字符总预算。
	maxTurnBashOutputRunes = 40000
	// minCompactBashOutputRunes 在同轮预算耗尽时仍为每条调用保留的最小头尾预览字符数。
	minCompactBashOutputRunes = 4000
	// maxBashStatusRunes 限制模型通过 bash.status 传入的前端实时状态文案长度，兼顾自然表达与界面单行展示。
	maxBashStatusRunes = 60
)

// Tool 描述暴露给 Main 模型的工具声明与前端兜底状态文案。
type Tool struct {
	Name string
	// StatusText 是模型未填写有效 status 时在聊天界面展示的兜底状态文案。
	StatusText string
	Definition json.RawMessage
}

// BashTool 声明暴露给 Main 的唯一命令执行工具；实际执行由请求后阶段传入沙箱客户端、模型能力清单与预算后调用 ExecuteBash。
var BashTool = Tool{
	Name:       BashToolName,
	StatusText: "正在电脑上操作",
	Definition: functionDefinition(
		BashToolName,
		"Run a non-interactive Bash command (bash -lc) in your dedicated Linux sandbox with persistent /mnt/workspace. Use it for shell scripts, Python/Node, file operations, reading skills in /opt/aether/skills and /mnt/workspace/.agents/skills, driving Chrome via agent-browser, and calling platform HTTP APIs at $AETHER_API_URL with $AETHER_EXEC_TOKEN. Save preview images to $DISPLAY_DIR (when supported) so they are fed back to you after exit 0.",
		toolParams{
			Properties: map[string]toolParam{
				"command": {
					Type:        "string",
					Description: "Bash command or multi-line script to run via bash -lc.",
					MinLength:   1,
				},
				"status": {
					Type:        "string",
					Description: "A brief, natural, slightly playful user-facing progress note in the user's language telling them what you're up to right now (for example '翻翻下周去东京的直飞航班' or 'Digging into the report numbers'; single-line plain text, lively and conversational rather than robotic, no shell commands, file paths, or internal jargon).",
					MinLength:   2,
					MaxLength:   maxBashStatusRunes,
				},
				"cwd": {
					Type:        "string",
					Description: "Optional absolute working directory inside /mnt/workspace (default /mnt/workspace).",
				},
				"timeout_seconds": {
					Type:        "integer",
					Description: "Optional timeout in seconds (1 to 240, default 120).",
					Minimum:     1,
					Maximum:     240,
					Default:     120,
				},
			},
			Required: []string{"command", "status"},
		},
	),
}

// Definitions 返回暴露给 Main 模型的工具定义列表（始终仅包含单个 bash 工具）。
func Definitions() []json.RawMessage {
	return []json.RawMessage{BashTool.Definition}
}

// BashOutputBudget 协调同轮并发 bash 调用的回执文本预算，避免多路并发输出叠加击穿上下文窗口。
type BashOutputBudget struct {
	mu   sync.Mutex
	used int
}

// NewBashOutputBudget 创建单轮 bash 调用共享的输出字符预算。
func NewBashOutputBudget() *BashOutputBudget {
	return &BashOutputBudget{}
}

// allocate 为当前 bash 调用分配可用的 stdout/stderr 字符预算；未传预算时按单条上限返回。
func (b *BashOutputBudget) allocate(want int) int {
	if want <= 0 {
		return 0
	}
	if b == nil {
		return min(want, maxSingleBashOutputRunes)
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	remaining := maxTurnBashOutputRunes - b.used
	if remaining < minCompactBashOutputRunes {
		return min(want, minCompactBashOutputRunes)
	}
	granted := min(want, maxSingleBashOutputRunes, remaining)
	b.used += granted
	return granted
}

// BashStatusText 从单次 bash 参数中提取并清洗模型填写的前端实时状态文案；缺失或空白时回落默认文案，不阻断命令执行。
func BashStatusText(arguments string) string {
	var parsed struct {
		Status string `json:"status"`
	}
	if json.Unmarshal([]byte(arguments), &parsed) != nil {
		return BashTool.StatusText
	}
	cleaned := strings.Join(strings.Fields(parsed.Status), " ")
	if cleaned == "" {
		return BashTool.StatusText
	}
	runes := []rune(cleaned)
	if len(runes) > maxBashStatusRunes {
		return string(runes[:maxBashStatusRunes])
	}
	return cleaned
}

// ExecuteBash 校验参数并经沙箱原生通道运行单次 Bash 命令；参数错误返回给模型改口，其余系统错误向上抛出由外层记日志。
func ExecuteBash(ctx context.Context, sandboxStore *sandbox.Store, userID uuid.UUID, callID string, displayCaps sandbox.DisplayCapabilities, budget *BashOutputBudget, arguments string) (string, error) {
	if sandboxStore == nil {
		return "", errors.New("sandbox is not configured")
	}
	var input struct {
		Command        string `json:"command"`
		Status         string `json:"status"`
		Cwd            string `json:"cwd"`
		TimeoutSeconds *int   `json:"timeout_seconds"`
	}
	if err := decodeArguments(json.RawMessage(arguments), &input); err != nil {
		return "Error: " + err.Error(), nil
	}
	var timeout time.Duration
	if input.TimeoutSeconds != nil {
		if *input.TimeoutSeconds < 1 || *input.TimeoutSeconds > 240 {
			return "Error: timeout_seconds must be between 1 and 240", nil
		}
		timeout = time.Duration(*input.TimeoutSeconds) * time.Second
	}

	result, err := sandboxStore.RunBash(ctx, userID, sandbox.BashRequest{
		Command: input.Command,
		Cwd:     input.Cwd,
		Timeout: timeout,
		CallID:  callID,
		Display: displayCaps,
	})
	if err != nil {
		if errors.Is(err, sandbox.ErrInvalidBashRequest) {
			return "Error: " + err.Error(), nil
		}
		return "", err
	}
	return formatBashResult(result, budget)
}

// ParseContentBlocks 校验并拆出工具返回的多模态内容块数组；
// 仅当非空且每一项都是合法的 text 或 image_url 对象时返回 ok=true，避免把普通 JSON 数组文本误判为多模态块。
func ParseContentBlocks(raw []byte) ([]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, false
	}
	var items []json.RawMessage
	if json.Unmarshal(trimmed, &items) != nil || len(items) == 0 {
		return nil, false
	}
	for _, item := range items {
		var block struct {
			Type     string  `json:"type"`
			Text     *string `json:"text"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
		}
		if json.Unmarshal(item, &block) != nil {
			return nil, false
		}
		switch block.Type {
		case "text":
			if block.Text == nil {
				return nil, false
			}
		case "image_url":
			if block.ImageURL == nil || block.ImageURL.URL == "" {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return items, true
}

// formatBashResult 把沙箱执行结果组装为模型回执：转义 NUL 字节以免 PostgreSQL jsonb 拒收，按预算裁剪正文但始终保留退出状态、溢出日志路径与 $DISPLAY_DIR 引用。
func formatBashResult(res sandbox.BashResult, budget *BashOutputBudget) (string, error) {
	stdout := strings.ReplaceAll(res.Stdout, "\x00", `\x00`)
	stderr := strings.ReplaceAll(res.Stderr, "\x00", `\x00`)

	stdoutRunes := utf8.RuneCountInString(stdout)
	stderrRunes := utf8.RuneCountInString(stderr)
	if total := stdoutRunes + stderrRunes; total > 0 {
		allowed := budget.allocate(total)
		if total > allowed {
			stdoutBudget, stderrBudget := splitOutputBudget(stdoutRunes, stderrRunes, allowed)
			stdout = trimBashStream(stdout, stdoutBudget, res.StdoutSpillPath)
			stderr = trimBashStream(stderr, stderrBudget, res.StderrSpillPath)
		}
	}

	var b strings.Builder
	if res.TimedOut {
		b.WriteString("Command timed out (exit status unknown; child or background processes may still be running). Check processes, files, or business records before retrying.")
	} else {
		fmt.Fprintf(&b, "exit_code: %d", res.ExitCode)
	}
	if stdout != "" {
		b.WriteString("\n\n[stdout]\n")
		b.WriteString(stdout)
		if res.StdoutSpillPath != "" {
			fmt.Fprintf(&b, "\nstdout_log: %s", res.StdoutSpillPath)
		}
	}
	if stderr != "" {
		b.WriteString("\n\n[stderr]\n")
		b.WriteString(stderr)
		if res.StderrSpillPath != "" {
			fmt.Fprintf(&b, "\nstderr_log: %s", res.StderrSpillPath)
		}
	}
	if len(res.Display) > 0 || len(res.DisplayNotes) > 0 {
		b.WriteString("\n\n[display]")
		for _, item := range res.Display {
			fmt.Fprintf(&b, "\n- %s (%s, %d bytes) — OpenUI source: %s", item.Name, item.MIMEType, item.Size, item.StorageURL)
		}
		for _, note := range res.DisplayNotes {
			fmt.Fprintf(&b, "\n- %s", note)
		}
	}
	text := b.String()
	if len(res.Display) == 0 {
		return text, nil
	}

	blocks := make([]any, 0, len(res.Display)+1)
	blocks = append(blocks, map[string]string{"type": "text", "text": text})
	for _, item := range res.Display {
		blocks = append(blocks, map[string]any{
			"type":      "image_url",
			"image_url": map[string]string{"url": item.StorageURL},
		})
	}
	encoded, err := json.Marshal(blocks)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// splitOutputBudget 将可用字符预算按比例分摊给 stdout 与 stderr，避免较短的错误输出被完全挤掉。
func splitOutputBudget(stdoutRunes, stderrRunes, budget int) (int, int) {
	if stderrRunes == 0 {
		return budget, 0
	}
	if stdoutRunes == 0 {
		return 0, budget
	}
	stderrShare := min(stderrRunes, max(budget/3, budget*stderrRunes/(stdoutRunes+stderrRunes)))
	stdoutShare := min(stdoutRunes, budget-stderrShare)
	if leftover := budget - stdoutShare - stderrShare; leftover > 0 {
		if stdoutRunes > stdoutShare {
			stdoutShare += min(leftover, stdoutRunes-stdoutShare)
		} else {
			stderrShare += min(leftover, stderrRunes-stderrShare)
		}
	}
	return stdoutShare, stderrShare
}

// trimBashStream 按字符预算保留流的头尾预览，并提示查看沙箱溢出日志或用 shell 过滤缩小输出。
func trimBashStream(text string, limit int, spillPath string) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	headLen := (limit * 2) / 3
	tailLen := limit - headLen
	hint := "narrow output with grep/sed/head/tail in bash"
	if spillPath != "" {
		hint = "full output saved in sandbox at " + spillPath
	}
	return fmt.Sprintf("%s\n... [trimmed to %d chars for turn context budget (%d chars total); %s] ...\n%s",
		string(runes[:headLen]), limit, len(runes), hint, string(runes[len(runes)-tailLen:]))
}

// decodeArguments 严格解码 bash 参数：必须是单个 JSON 对象且不含未知字段，参数拼错时尽早报错。
func decodeArguments(args json.RawMessage, result any) error {
	args = bytes.TrimSpace(args)
	if len(args) == 0 || args[0] != '{' {
		return errors.New("tool arguments must be a JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(result); err != nil {
		return fmt.Errorf("invalid tool arguments: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("tool arguments must contain one JSON object")
	}
	return nil
}

// toolParam 描述工具单个参数的 JSON Schema 约束；可能取 0 或 false 的字段用 any，防止 omitempty 吞掉有效零值。
type toolParam struct {
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	Default     any    `json:"default,omitempty"`
	MinLength   int    `json:"minLength,omitempty"`
	MaxLength   int    `json:"maxLength,omitempty"`
	Minimum     any    `json:"minimum,omitempty"`
	Maximum     any    `json:"maximum,omitempty"`
}

// toolParams 描述函数工具的顶层参数表与必填项；由 functionDefinition 自动补齐 type="object" 与 additionalProperties=false。
type toolParams struct {
	Properties map[string]toolParam
	Required   []string
}

// functionDefinition 将声明式的工具定义编码为紧凑且顺序确定的 JSON，避免手写单行原始 JSON 字符串。
func functionDefinition(name, description string, params toolParams) json.RawMessage {
	type parametersSchema struct {
		Type                 string               `json:"type"`
		AdditionalProperties bool                 `json:"additionalProperties"`
		Properties           map[string]toolParam `json:"properties"`
		Required             []string             `json:"required,omitempty"`
	}
	type functionSchema struct {
		Name        string           `json:"name"`
		Description string           `json:"description"`
		Parameters  parametersSchema `json:"parameters"`
	}
	properties := params.Properties
	if properties == nil {
		properties = map[string]toolParam{}
	}
	encoded, err := json.Marshal(struct {
		Type     string         `json:"type"`
		Function functionSchema `json:"function"`
	}{
		Type: "function",
		Function: functionSchema{
			Name:        name,
			Description: description,
			Parameters: parametersSchema{
				Type:                 "object",
				AdditionalProperties: false,
				Properties:           properties,
				Required:             params.Required,
			},
		},
	})
	if err != nil {
		panic(err)
	}
	return encoded
}
