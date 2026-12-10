// 本文件将记忆文件引擎登记为 Main 的常驻 memory 工具：沿用 Runner 事务与用户记忆锁，并豁免大输出截断以保证完整读出记忆正文。

package tools

import (
	"context"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/memory"
	"github.com/google/uuid"
)

// memoryTool 向 Main 暴露六个记忆文件命令，沿用 Runner 的事务并叠加用户记忆锁，避免并发写覆盖。
var memoryTool = Tool{
	Name:       memory.ToolName,
	StatusText: "正在查看记忆",
	Definition: functionDefinition(
		memory.ToolName,
		memory.ToolDescription,
		toolParams{
			Properties: map[string]toolParam{
				"command": {
					Type: "string",
					Enum: []string{"view", "create", "str_replace", "insert", "delete", "rename"},
				},
				"path": {
					Type: "string",
				},
				"file_text": {
					Type: "string",
				},
				"old_str": {
					Type: "string",
				},
				"new_str": {
					Type: "string",
				},
				"insert_line": {
					Type:    "integer",
					Minimum: 0,
				},
				"insert_text": {
					Type: "string",
				},
				"old_path": {
					Type: "string",
				},
				"new_path": {
					Type: "string",
				},
			},
			Required: []string{"command"},
		},
	),
	NoSpill: true,
	Execute: func(ctx context.Context, _ Dependencies, queries *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		return memory.ExecuteInTx(ctx, queries, userID, arguments)
	},
}
