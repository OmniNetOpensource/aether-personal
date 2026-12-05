// 本文件验证请求前阶段的消息组装与时区标记逻辑：带合法 IANA 时区输出本地时间、无时区或非法时区回退 UTC，且不把 timezone 字段透传给模型。

package agent

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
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
