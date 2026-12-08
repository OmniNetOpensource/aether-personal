// 本文件将共享 skills 领域引擎登记为 Main 的常驻 skill 工具：沿用 Runner 事务与用户咨询锁，并豁免大输出截断以保证完整读出 SKILL.md。

package tools

import (
	"context"
	"encoding/json"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/skills"
	"github.com/google/uuid"
)

// skillTool 向 Main 暴露内置与个人 Skills 的读取、列举与维护命令，与前端 HTTP 管理接口共享事务级咨询锁。
var skillTool = Tool{
	Name:       skills.ToolName,
	StatusText: "正在查看技能",
	Definition: buildSkillToolDefinition(),
	NoSpill:    true,
	Execute: func(ctx context.Context, _ Dependencies, queries *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		return skills.ExecuteInTx(ctx, queries, userID, arguments)
	},
}

// buildSkillToolDefinition 从 skills 包的元数据构建函数工具定义，确保工具描述与参数 Schema 单一定义。
func buildSkillToolDefinition() json.RawMessage {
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
			Name:        skills.ToolName,
			Description: skills.ToolDescription,
			Parameters:  skills.InputSchema,
		},
	})
	if err != nil {
		panic(err)
	}
	return encoded
}
