// 本文件验证归档历史检索工具的参数校验、LIKE 转义、邻近上下文字符预算截断与工具可见性开关。

package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestParseSearchMessageInput(t *testing.T) {
	// 无关键词允许按时间范围浏览归档对话，默认 who=any、limit=10。
	got, errText := parseSearchMessageInput(`{"since":"2026-12-01T00:00:00+08:00","until":"2026-12-05T23:59:59+08:00"}`)
	if errText != "" {
		t.Fatalf("unexpected error: %s", errText)
	}
	if got.Keyword != "" || got.Who != "any" || got.Limit != 10 || got.Since == nil || got.Until == nil {
		t.Fatalf("unexpected parsed input: %+v", got)
	}

	if pattern := escapeLikePattern(`100%_a\b`); pattern != `%100\%\_a\\b%` {
		t.Fatalf("escapeLikePattern = %q, want %q", pattern, `%100\%\_a\\b%`)
	}

	invalidCases := []string{
		`{bad`,
		`{"who":"system"}`,
		`{"since":"2026-12-01"}`,
		`{"until":"not-a-time"}`,
		`{"since":"2026-12-05T00:00:00Z","until":"2026-12-01T00:00:00Z"}`,
		`{"limit":21}`,
		`{"limit":-1}`,
	}
	for _, tc := range invalidCases {
		if _, errText := parseSearchMessageInput(tc); errText == "" {
			t.Fatalf("expected error for input %s", tc)
		}
	}
}

func TestParseReadMessageInput(t *testing.T) {
	id := uuid.New()
	got, errText := parseReadMessageInput(`{"message_id":"` + id.String() + `","before":2,"after":3}`)
	if errText != "" {
		t.Fatalf("unexpected error: %s", errText)
	}
	if got.MessageID != id || got.Before != 2 || got.After != 3 {
		t.Fatalf("unexpected parsed input: %+v", got)
	}

	invalidCases := []string{
		`{bad`,
		`{"message_id":"not-a-uuid"}`,
		`{"message_id":"` + id.String() + `","before":-1}`,
		`{"message_id":"` + id.String() + `","before":11}`,
		`{"message_id":"` + id.String() + `","after":11}`,
	}
	for _, tc := range invalidCases {
		if _, errText := parseReadMessageInput(tc); errText == "" {
			t.Fatalf("expected error for input %s", tc)
		}
	}
}

func TestBuildReadMessageResultBudgetAndTruncation(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	anchor := rawArchivedMessage{
		ID:        uuid.New(),
		Role:      "user",
		CreatedAt: now,
		Body:      strings.Repeat("锚", 30000),
	}
	before := []rawArchivedMessage{
		{ID: uuid.New(), Role: "assistant", CreatedAt: now.Add(-time.Minute), Body: strings.Repeat("前", 5000)},
	}
	after := []rawArchivedMessage{
		{ID: uuid.New(), Role: "tool", CreatedAt: now.Add(time.Minute), Body: strings.Repeat("后", 100)},
	}

	got := buildReadMessageResult(anchor, before, after)
	if got.Message.Speaker != "user" || got.Message.Truncated || len([]rune(got.Message.Text)) != 30000 {
		t.Fatalf("unexpected anchor result: speaker=%s truncated=%v len=%d", got.Message.Speaker, got.Message.Truncated, len([]rune(got.Message.Text)))
	}
	// 总预算 32000，锚点用掉 30000 后剩余 2000，前一条邻近消息虽上限 4000 但仍被剩余预算截断为 2000。
	if len(got.Before) != 1 || got.Before[0].Speaker != "main" || !got.Before[0].Truncated || len([]rune(got.Before[0].Text)) != 2000 {
		t.Fatalf("unexpected before neighbor: %+v", got.Before)
	}
	// 剩余预算已耗尽，后一条邻近消息标记 truncated 供模型按 ID 单独精读。
	if len(got.After) != 1 || got.After[0].Speaker != "main" || !got.After[0].Truncated || got.After[0].Text != "" {
		t.Fatalf("unexpected after neighbor: %+v", got.After)
	}

	// 单条精读时输出 JSON 不应带空的 before/after 字段。
	single := buildReadMessageResult(rawArchivedMessage{ID: anchor.ID, Role: "assistant", CreatedAt: now, Body: "正文"}, nil, nil)
	encoded, err := json.Marshal(single)
	if err != nil {
		t.Fatalf("marshal single result: %v", err)
	}
	if strings.Contains(string(encoded), `"before"`) || strings.Contains(string(encoded), `"after"`) {
		t.Fatalf("unexpected neighbor keys in single read output: %s", encoded)
	}
}

func TestHistoryToolsTransactionAndDefinitions(t *testing.T) {
	if !searchMessageTool.OutsideTransaction || !readMessageTool.OutsideTransaction {
		t.Fatalf("history tools must run outside transaction to avoid holding user advisory lock")
	}
	withoutHistory := Definitions(false, false)
	withHistory := Definitions(false, true)
	if len(withHistory)-len(withoutHistory) != 2 {
		t.Fatalf("expected exactly 2 history tools gated by hasArchivedHistory, got %d vs %d", len(withHistory), len(withoutHistory))
	}
}
