// 本文件实现单工具架构的核心 bash 工具：经沙箱原生通道执行单次 Bash 命令，并在成功退出时把 $DISPLAY_DIR 预览图封装为多模态回执。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/google/uuid"
)

const (
	// BashToolName 是暴露给 Main 模型的统一命令执行工具名。
	BashToolName = "bash"

	// InterruptedBashReceipt 在进程重启恢复或运行失败收尾遇到未完成 bash 调用时写入，明确告知模型严禁盲目重跑并先核对现场状态。
	InterruptedBashReceipt = `{"status":"interrupted","message":"未能确认执行结果。命令可能尚未启动、仍在运行或已经完成。请先检查进程、文件或业务记录，避免重复执行。"}`
)

// BashTool 声明暴露给 Main 的单命令执行工具；实际执行由请求后阶段传入当前模型能力清单后调用 ExecuteBash。
var BashTool = Tool{
	Name:       BashToolName,
	StatusText: "正在电脑上操作",
	Definition: functionDefinition(
		BashToolName,
		"Run a non-interactive Bash command (bash -lc) in your dedicated Linux sandbox with persistent /mnt/workspace. Use it for shell scripts, Python/Node, file operations, reading skills in /opt/aether/skills and /mnt/workspace/.agents/skills, driving Chrome via agent-browser, and calling the aether CLI (aether --help). Save preview images to $DISPLAY_DIR (when supported) so they are fed back to you after exit 0.",
		toolParams{
			Properties: map[string]toolParam{
				"command": {
					Type:        "string",
					Description: "Bash command or multi-line script to run via bash -lc.",
					MinLength:   1,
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
			Required: []string{"command"},
		},
	),
	OutsideTransaction: true,
	ContentArray:       true,
	NoSpill:            true,
	Execute: func(_ context.Context, _ Dependencies, _ *database.Queries, _ uuid.UUID, _ string) (string, error) {
		return "Error: bash must be dispatched through the agent runner", nil
	},
}

// ExecuteBash 校验参数并经沙箱原生通道运行单次 Bash 命令；参数错误返回给模型改口，其余系统错误向上抛出由外层记日志。
func ExecuteBash(ctx context.Context, deps Dependencies, userID uuid.UUID, callID string, displayCaps sandbox.DisplayCapabilities, arguments string) (string, error) {
	if deps.Sandbox == nil {
		return "", errors.New("sandbox is not configured")
	}
	var input struct {
		Command        string `json:"command"`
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

	result, err := deps.Sandbox.RunBash(ctx, userID, sandbox.BashRequest{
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
	return formatBashResult(result)
}

// formatBashResult 把沙箱执行结果组装为模型回执：有 $DISPLAY_DIR 预览图时输出多模态内容数组，否则输出紧凑纯文本。
func formatBashResult(res sandbox.BashResult) (string, error) {
	var b strings.Builder
	if res.TimedOut {
		b.WriteString("Command timed out and the process group was terminated.")
	} else {
		fmt.Fprintf(&b, "exit_code: %d", res.ExitCode)
	}
	if res.Stdout != "" {
		b.WriteString("\n\n[stdout]\n")
		b.WriteString(res.Stdout)
		if res.StdoutSpillPath != "" {
			fmt.Fprintf(&b, "\nstdout_log: %s", res.StdoutSpillPath)
		}
	}
	if res.Stderr != "" {
		b.WriteString("\n\n[stderr]\n")
		b.WriteString(res.Stderr)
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
