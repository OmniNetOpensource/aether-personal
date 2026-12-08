// 本文件将共享记忆引擎登记为 Main 的 memory 工具，与外部 MCP 复用同一套逻辑与事务锁。

package tools

import (
	"context"
	"encoding/json"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/memory"
	"github.com/google/uuid"
)

// memoryTool 向 Main 暴露六个记忆文件命令，沿用 Runner 的事务并叠加用户记忆锁，与外部 MCP 并发写入互斥。
var memoryTool = Tool{
	Name:       memory.ToolName,
	StatusText: "正在查看记忆",
	Definition: buildMemoryToolDefinition(),
	Execute: func(ctx context.Context, _ Dependencies, queries *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		output, _, err := memory.ExecuteInTx(ctx, queries, userID, arguments)
		return output, err
	},
}

// buildMemoryToolDefinition 从共享 memory 包的元数据生成 OpenAI 函数工具定义，确保与 MCP 暴露的 Schema 始终一致。
func buildMemoryToolDefinition() json.RawMessage {
	encoded, err := json.Marshal(struct {
		Type     string `json:"type"`
		Function struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"function"`
	}{
		Type: "function",
		Function: struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		}{
			Name:        memory.ToolName,
			Description: memory.ToolDescription,
			Parameters:  memory.InputSchema,
		},
	})
	if err != nil {
		panic(err)
	}
	return encoded
}
