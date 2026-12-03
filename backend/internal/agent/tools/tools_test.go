// 本文件验证 Main 与 Subagent 的工具登记表边界、延迟工具检索与代理调用参数解包，确保常驻前缀精简且不暴露已移除工具。

package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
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

// TestEagerAndDeferredMainTools 确认常驻前缀只含核心工具与 tool_search/call_tool，低频及沙箱工具走延迟加载但仍可按名执行。
func TestEagerAndDeferredMainTools(t *testing.T) {
	eagerNames := map[string]bool{}
	for _, raw := range Definitions() {
		meta := extractToolMeta(raw)
		eagerNames[meta.Name] = true
	}
	for _, wantEager := range []string{"spawn_subagent", "forward_subagent", "memory", "search", "fetch_url", ToolSearchName, CallToolName} {
		if !eagerNames[wantEager] {
			t.Fatalf("expected %q in eager Definitions()", wantEager)
		}
	}
	for _, wantDeferred := range []string{"schedule", "search_twitter", "cancel_subagent", "list_subagents", "sandbox_execute_bash", "sandbox_send_file", "browser_gui_screenshot"} {
		if eagerNames[wantDeferred] {
			t.Fatalf("expected %q to be deferred, not in eager Definitions()", wantDeferred)
		}
		if _, ok := ByName(wantDeferred); !ok {
			t.Fatalf("expected deferred tool %q to remain resolvable via ByName()", wantDeferred)
		}
	}
	if _, ok := SubagentByName(ToolSearchName); ok {
		t.Fatal("expected Subagent tools to exclude tool_search")
	}
	if _, ok := SubagentByName(CallToolName); ok {
		t.Fatal("expected Subagent tools to exclude call_tool")
	}
}

// TestToolSearchReturnsSchemasAndGuidelines 确认 tool_search 返回延迟工具完整参数 Schema，并在命中沙箱/日程工具时附带对应操作规范。
func TestToolSearchReturnsSchemasAndGuidelines(t *testing.T) {
	out, err := toolSearchTool.Execute(context.Background(), Dependencies{}, nil, uuid.Nil, `{"query":"sandbox bash"}`)
	if err != nil {
		t.Fatalf("tool_search error = %v", err)
	}
	if !strings.Contains(out, `"sandbox_execute_bash"`) || !strings.Contains(out, `/mnt/workspace`) {
		t.Fatalf("expected sandbox schema and guidelines in output, got: %s", out)
	}

	schedOut, err := toolSearchTool.Execute(context.Background(), Dependencies{}, nil, uuid.Nil, `{"query":"schedule"}`)
	if err != nil {
		t.Fatalf("tool_search schedule error = %v", err)
	}
	if !strings.Contains(schedOut, `"schedule"`) || !strings.Contains(schedOut, `schedule_event`) {
		t.Fatalf("expected schedule schema and guidelines in output, got: %s", schedOut)
	}

	allOut, err := toolSearchTool.Execute(context.Background(), Dependencies{}, nil, uuid.Nil, `{"query":"*"}`)
	if err != nil {
		t.Fatalf("tool_search * error = %v", err)
	}
	if !strings.Contains(allOut, `"deferred_tools"`) || !strings.Contains(allOut, `"cancel_subagent"`) {
		t.Fatalf("expected catalog summary in output, got: %s", allOut)
	}
}

// TestParseDeferredCall 确认 call_tool 参数解包兼容对象、JSON 字符串与空参数，并拒绝递归调用自身。
func TestParseDeferredCall(t *testing.T) {
	name, args, err := ParseDeferredCall(`{"name":"sandbox_execute_bash","arguments":{"command":"ls"}}`)
	if err != nil || name != "sandbox_execute_bash" || args != `{"command":"ls"}` {
		t.Fatalf("object args: got (%q, %q, %v)", name, args, err)
	}

	name, args, err = ParseDeferredCall(`{"name":"list_subagents","arguments":"{}"}`)
	if err != nil || name != "list_subagents" || args != `{}` {
		t.Fatalf("string args: got (%q, %q, %v)", name, args, err)
	}

	name, args, err = ParseDeferredCall(`{"name":"list_subagents"}`)
	if err != nil || name != "list_subagents" || args != `{}` {
		t.Fatalf("omitted args: got (%q, %q, %v)", name, args, err)
	}

	if _, _, err := ParseDeferredCall(`{"name":"call_tool","arguments":{}}`); err == nil {
		t.Fatal("expected recursive call_tool to fail")
	}
}
