// 本文件验证 Main 与 Subagent 的工具登记表边界，确保已移除的进行中 compact 工具不再暴露给模型。

package tools

import (
	"encoding/json"
	"testing"
)

// TestCompactToolRemoved 确认 Main 与 Subagent 工具表及定义列表中均不再包含 compact。
func TestCompactToolRemoved(t *testing.T) {
	if _, ok := ByName("compact"); ok {
		t.Fatal("expected Main tools to exclude compact")
	}
	if _, ok := SubagentByName("compact"); ok {
		t.Fatal("expected Subagent tools to exclude compact")
	}
	if got := RecordedName("compact"); got != "other" {
		t.Fatalf("RecordedName(compact) = %q, want %q", got, "other")
	}
	for _, list := range [][]json.RawMessage{Definitions(), SubagentDefinitions()} {
		for _, raw := range list {
			var def struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			}
			if err := json.Unmarshal(raw, &def); err != nil {
				t.Fatalf("unmarshal tool definition: %v", err)
			}
			if def.Function.Name == "compact" {
				t.Fatal("found removed compact tool in definitions")
			}
		}
	}
}
