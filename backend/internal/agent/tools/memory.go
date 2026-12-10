// 本文件将只读记忆查询引擎登记为 Main 的常驻 memory 工具，并豁免大输出截断以保证完整读出记忆正文。

package tools

import (
	"context"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/memory"
	"github.com/google/uuid"
)

// memoryTool 向 Main 暴露只读记忆文件查询能力：省略 path 默认读取 /memories/memory.md。
var memoryTool = Tool{
	Name:       memory.ToolName,
	StatusText: "正在查看记忆",
	Definition: functionDefinition(
		memory.ToolName,
		memory.ToolDescription,
		toolParams{
			Properties: map[string]toolParam{
				"path": {
					Type:        "string",
					Description: "Path under /memories to read or list; defaults to /memories/memory.md.",
				},
			},
		},
	),
	NoSpill: true,
	Execute: func(ctx context.Context, _ Dependencies, queries *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		return memory.ReadInTx(ctx, queries, userID, arguments)
	},
}
