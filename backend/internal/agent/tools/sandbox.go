// 本文件登记启动个人电脑的常驻入口 launch_sandbox、固定版本 AIO 提供的工具以及聊天与 /mnt/workspace 的双向文件流转工具；仅在启动成功时下发沙箱工具定义。

package tools

import (
	"context"
	_ "embed"
	"encoding/json"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/prompts"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// LaunchSandboxName 是启动或重连个人 Linux 电脑并在成功后返回全部沙箱/浏览器工具定义的常驻工具名。
const LaunchSandboxName = "launch_sandbox"

// sandboxCatalog 来自 aiod 0.9.2+51c1e169d797 的核心 MCP 工具精简子集，数组元素类型补齐为供应商要求的 JSON Schema。
//
//go:embed sandbox_tools.json
var sandboxCatalog []byte

// launchSandboxTool 在 Main 需要操作个人 Linux 电脑或桌面时先启动/复用实例，仅在就绪后返回全部沙箱工具 Schema 与操作守则。
var launchSandboxTool = Tool{
	Name:               LaunchSandboxName,
	Definition:         json.RawMessage(`{"type":"function","function":{"name":"launch_sandbox","description":"Start or reconnect your personal Linux computer and desktop. On success, returns workspace status together with the full JSON parameter schemas and usage rules for all sandbox_* and computer_use tools (which you then invoke via call_tool). Safe to call again after context compaction to reload schemas.","parameters":{"type":"object","additionalProperties":false,"properties":{}}}}`),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, _ string) (string, error) {
		if err := deps.Sandbox.Launch(ctx, userID); err != nil {
			return "", err
		}
		return launchSandboxPayload(), nil
	},
}

// launchSandboxPayload 组装电脑就绪后一次性下发给 Main 的沙箱与桌面工具 Schema 与操作守则。
func launchSandboxPayload() string {
	matched := make([]deferredToolMeta, 0, len(sandboxDeferredTools))
	for _, tool := range sandboxDeferredTools {
		matched = append(matched, extractToolMeta(tool.Definition))
	}
	encoded, _ := json.Marshal(map[string]any{
		"status":     "ready",
		"workspace":  "/mnt/workspace",
		"usage":      "Invoke any sandbox or computer_use tool below via call_tool with {\"name\": \"<tool_name>\", \"arguments\": { ... }}.",
		"tools":      matched,
		"guidelines": prompts.SandboxGuidelines,
	})
	return string(encoded)
}

// sandboxImportFileTool 按需把用户聊天附件从私有 OSS 流式放入 /mnt/workspace。
var sandboxImportFileTool = Tool{
	Name:               "sandbox_import_file",
	Definition:         json.RawMessage(`{"type":"function","function":{"name":"sandbox_import_file","description":"Copy a user-attached file or image from chat (identified by its oss:// source URL) into /mnt/workspace on your Linux computer, creating parent directories if needed. Wait for this call to finish before running subsequent commands that read the imported file.","parameters":{"type":"object","additionalProperties":false,"properties":{"source":{"type":"string","description":"The attachment's oss:// storage URL shown in the chat message"},"path":{"type":"string","description":"Absolute destination file path inside /mnt/workspace, for example /mnt/workspace/uploads/report.csv"}},"required":["source","path"]}}}`),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		var parsed struct {
			Source string `json:"source"`
			Path   string `json:"path"`
		}
		if err := json.Unmarshal([]byte(arguments), &parsed); err != nil {
			return "Error: arguments must be JSON", nil
		}
		if strings.TrimSpace(parsed.Source) == "" || strings.TrimSpace(parsed.Path) == "" {
			return "Error: source and path are required", nil
		}
		return deps.Sandbox.ImportFile(ctx, userID, parsed.Source, parsed.Path)
	},
}

// sandboxSendFileTool 把 /mnt/workspace 中的最终文件作为独立聊天气泡发送给用户。
var sandboxSendFileTool = Tool{
	Name:               "sandbox_send_file",
	Definition:         json.RawMessage(`{"type":"function","function":{"name":"sandbox_send_file","description":"Send a finished file from /mnt/workspace to the user in chat as a standalone downloadable file card (or an inline image preview when the file is a PNG, JPEG, GIF or WebP up to 20 MiB). Maximum file size is 50 MiB; archive directories first.","parameters":{"type":"object","additionalProperties":false,"properties":{"path":{"type":"string","description":"Absolute path of an existing non-empty file inside /mnt/workspace, for example /mnt/workspace/report.pdf"}},"required":["path"]}}}`),
	OutsideTransaction: true,
	UserVisibleParts:   true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		var parsed struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(arguments), &parsed); err != nil {
			return "Error: arguments must be JSON", nil
		}
		if strings.TrimSpace(parsed.Path) == "" {
			return "Error: path is required", nil
		}
		summary, parts, err := deps.Sandbox.SendFile(ctx, userID, parsed.Path)
		if err != nil || len(parts) == 0 {
			return summary, err
		}
		encoded, err := json.Marshal(map[string]any{"content": summary, "parts": parts})
		return string(encoded), err
	},
}

// sandboxTools 将精简后的 MCP 定义转换为应用已有的 function 结构，并附加通用桌面控制与双向文件传输工具。
func sandboxTools() []Tool {
	var catalog []struct {
		Name        string          `json:"name"`
		MCPName     string          `json:"mcp_name"`
		Description string          `json:"description"`
		InputSchema json.RawMessage `json:"inputSchema"`
	}
	if err := json.Unmarshal(sandboxCatalog, &catalog); err != nil {
		panic(err)
	}
	registered := make([]Tool, 0, len(catalog)+4)
	for _, entry := range catalog {
		mcpName := entry.MCPName
		if mcpName == "" {
			mcpName = entry.Name
		}
		definition, err := json.Marshal(map[string]any{"type": "function", "function": map[string]any{"name": entry.Name, "description": entry.Description, "parameters": entry.InputSchema}})
		if err != nil {
			panic(err)
		}
		registered = append(registered, Tool{Name: entry.Name, Definition: definition, OutsideTransaction: true, ContentArray: true,
			Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, arguments string) (string, error) {
				if !json.Valid([]byte(arguments)) {
					return "Error: arguments must be JSON", nil
				}
				return deps.Sandbox.Call(ctx, userID, mcpName, arguments)
			}})
	}
	registered = append(registered, computerUseTool, sandboxFillCredentialTool, sandboxImportFileTool, sandboxSendFileTool)
	return registered
}
