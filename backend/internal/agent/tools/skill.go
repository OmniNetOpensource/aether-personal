// 本文件将共享 skills 领域引擎登记为 Main 的常驻 skill 工具：沿用 Runner 事务与用户咨询锁，并豁免大输出截断以保证完整读出 SKILL.md。

package tools

import (
	"context"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/skills"
	"github.com/google/uuid"
)

// skillTool 向 Main 暴露内置与个人 Skills 的读取、列举与维护命令，写操作受用户级事务咨询锁串行化保护。
var skillTool = Tool{
	Name:       skills.ToolName,
	StatusText: "正在查看技能",
	Definition: functionDefinition(
		skills.ToolName,
		skills.ToolDescription,
		toolParams{
			Properties: map[string]toolParam{
				"command": {
					Type: "string",
					Enum: []string{"read", "list", "create", "update", "set_enabled", "delete"},
				},
				"slug": {
					Type:        "string",
					Description: "Lowercase kebab-case skill identifier, e.g. slides or weekly-report",
				},
				"name": {
					Type:        "string",
					Description: "Short display title (1-80 chars)",
				},
				"description": {
					Type:        "string",
					Description: "Concise trigger description (1-300 chars) explaining when to use this skill",
				},
				"content": {
					Type:        "string",
					Description: "Full Markdown workflow instructions (1-16000 chars)",
				},
				"enabled": {
					Type:        "boolean",
					Description: "Whether the skill is active and listed in <available_skills>",
				},
			},
			Required: []string{"command"},
		},
	),
	NoSpill: true,
	Execute: func(ctx context.Context, _ Dependencies, queries *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		return skills.ExecuteInTx(ctx, queries, userID, arguments)
	},
}
