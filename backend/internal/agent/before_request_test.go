// 本文件验证请求前阶段的请求组装：固定系统指令放入 Request.System，不混入对话消息流。

package agent

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// TestBuildAgentRequestSeparatesSystemPromptFromMessages 确认 Main 与 Subagent 的固定指令都写入 Request.System，Messages 只保留对话消息。
func TestBuildAgentRequestSeparatesSystemPromptFromMessages(t *testing.T) {
	sender := "user"
	rows := []database.ListAgentContextRowsRow{
		{
			ID:        uuid.New(),
			Sequence:  10,
			Sender:    &sender,
			Content:   json.RawMessage(`{"role":"user","content":"你好"}`),
			CreatedAt: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC),
		},
	}

	mainRunner := &Runner{userID: uuid.New()}
	mainReq := mainRunner.buildAgentRequest(rows, "gemini:gemini-4-neon")
	if mainReq.System != MainInstructions {
		t.Fatal("expected Main request System to equal MainInstructions")
	}
	if len(mainReq.Messages) != 2 {
		t.Fatalf("Main messages len = %d, want 2 (user message + current_time)", len(mainReq.Messages))
	}
	first := parseContextMessage(mainReq.Messages[0])
	if first.Role != "user" || first.Name == "instructions" {
		t.Fatalf("unexpected first message in Main request: %+v", first)
	}

	subagentID := uuid.New()
	subRunner := &Runner{userID: mainRunner.userID, subagentID: &subagentID}
	subReq := subRunner.buildAgentRequest(rows, "gemini:gemini-4-neon")
	if subReq.System != SubagentInstructions {
		t.Fatal("expected Subagent request System to equal SubagentInstructions")
	}
	if len(subReq.Messages) != 2 {
		t.Fatalf("Subagent messages len = %d, want 2 (user message + current_time)", len(subReq.Messages))
	}
}
