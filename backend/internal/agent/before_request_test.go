// 本文件验证请求前阶段的消息组装、时区标记以及归档历史工具与系统提示词的按需暴露逻辑。

package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

func TestAssembleMessagesCurrentTimeTimezone(t *testing.T) {
	sender := "user"
	createdAt := time.Date(2026, 12, 4, 18, 44, 33, 0, time.UTC)

	rows := []database.ListAgentContextRowsRow{
		{
			Sequence:  1,
			Sender:    &sender,
			CreatedAt: createdAt,
			Content:   json.RawMessage(`{"role":"user","content":"健身计划","user_text":"健身计划","timezone":"Asia/Shanghai"}`),
		},
		{
			Sequence:  2,
			Sender:    &sender,
			CreatedAt: createdAt,
			Content:   json.RawMessage(`{"role":"user","content":"历史消息"}`),
		},
		{
			Sequence:  3,
			Sender:    &sender,
			CreatedAt: createdAt,
			Content:   json.RawMessage(`{"role":"user","content":"异常时区","timezone":"Local"}`),
		},
	}

	got := assembleMessages(rows)
	if len(got) != 6 {
		t.Fatalf("expected 6 assembled messages, got %d", len(got))
	}

	// 验证第一条用户消息剥离了 timezone 元信息，且紧随其后的 current_time 显示北京时间次日凌晨。
	var firstUser map[string]any
	if err := json.Unmarshal(got[0], &firstUser); err != nil {
		t.Fatalf("unmarshal first user message: %v", err)
	}
	if _, leaked := firstUser["timezone"]; leaked {
		t.Fatalf("timezone metadata leaked into outgoing user message: %s", got[0])
	}

	wantTimes := []struct {
		index int
		want  string
	}{
		{index: 1, want: "Current time: 2026-12-05T02:44:33+08:00 (Asia/Shanghai)"},
		{index: 3, want: "Current time (UTC): 2026-12-04T18:44:33Z"},
		{index: 5, want: "Current time (UTC): 2026-12-04T18:44:33Z"},
	}
	for _, tc := range wantTimes {
		var marker struct {
			Role    string `json:"role"`
			Name    string `json:"name"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal(got[tc.index], &marker); err != nil {
			t.Fatalf("unmarshal current_time at %d: %v", tc.index, err)
		}
		if marker.Role != "user" || marker.Name != currentTimeMessageName || marker.Content != tc.want {
			t.Fatalf("message[%d] = %+v, want content %q", tc.index, marker, tc.want)
		}
	}
}

// extractToolNames 从工具定义列表中抽出函数名，便于校验不同世代下的工具暴露范围。
func extractToolNames(t *testing.T, defs []json.RawMessage) map[string]bool {
	t.Helper()
	names := make(map[string]bool, len(defs))
	for _, raw := range defs {
		var def struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}
		if err := json.Unmarshal(raw, &def); err != nil {
			t.Fatalf("unmarshal tool definition: %v", err)
		}
		names[def.Function.Name] = true
	}
	return names
}

func TestBuildAgentRequestHistoryVisibility(t *testing.T) {
	runner := &Runner{userID: uuid.New()}
	sender := "user"
	now := time.Date(2026, 12, 6, 4, 0, 0, 0, time.UTC)

	uncompactedRows := []database.ListAgentContextRowsRow{
		{
			Sequence:  1,
			Sender:    &sender,
			CreatedAt: now,
			Content:   json.RawMessage(`{"role":"user","content":"你好"}`),
		},
	}
	uncompactedReq := runner.buildAgentRequest(uncompactedRows, "gemini:test", false)
	if strings.Contains(uncompactedReq.System, "search_message") || strings.Contains(uncompactedReq.System, "read_message") {
		t.Fatalf("uncompacted system prompt unexpectedly exposes archived history instructions")
	}
	uncompactedTools := extractToolNames(t, uncompactedReq.Tools)
	if uncompactedTools["search_message"] || uncompactedTools["read_message"] {
		t.Fatalf("uncompacted request unexpectedly includes history tools: %+v", uncompactedTools)
	}
	// 全局注册表仍保留两个历史工具，确保异常重启补跑旧步骤回执时不会找不到实现。
	if _, ok := tools.ByName("search_message"); !ok {
		t.Fatalf("search_message missing from global registry")
	}
	if _, ok := tools.ByName("read_message"); !ok {
		t.Fatalf("read_message missing from global registry")
	}

	archivedRows := []database.ListAgentContextRowsRow{
		{
			Sequence:  20,
			IsSummary: true,
			CreatedAt: now,
			Content:   json.RawMessage(`{"role":"user","name":"context_summary","content":"summary"}`),
		},
		{
			Sequence:  21,
			Sender:    &sender,
			CreatedAt: now,
			Content:   json.RawMessage(`{"role":"user","content":"之前那个方案呢"}`),
		},
	}
	archivedReq := runner.buildAgentRequest(archivedRows, "gemini:test", false)
	if !strings.Contains(archivedReq.System, "search_message") || !strings.Contains(archivedReq.System, "read_message") {
		t.Fatalf("archived system prompt missing history instructions")
	}
	archivedTools := extractToolNames(t, archivedReq.Tools)
	if !archivedTools["search_message"] || !archivedTools["read_message"] {
		t.Fatalf("archived request missing history tools: %+v", archivedTools)
	}
}
