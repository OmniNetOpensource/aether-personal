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

// TestEagerAndDeferredMainTools 确认常驻前缀含核心工具、launch_sandbox 与 tool_search/call_tool，低频及沙箱工具走延迟加载但仍可按名执行，冗余探测工具已移除。
func TestEagerAndDeferredMainTools(t *testing.T) {
	eagerNames := map[string]bool{}
	for _, raw := range Definitions() {
		meta := extractToolMeta(raw)
		eagerNames[meta.Name] = true
	}
	for _, wantEager := range []string{"spawn_subagent", "forward_subagent", "memory", "search", "fetch_url", LaunchSandboxName, ToolSearchName, CallToolName} {
		if !eagerNames[wantEager] {
			t.Fatalf("expected %q in eager Definitions()", wantEager)
		}
	}
	launchTool, ok := ByName(LaunchSandboxName)
	if !ok || !launchTool.OutsideTransaction || !launchTool.Ordered {
		t.Fatalf("expected %q to be OutsideTransaction and Ordered, got ok=%v tool=%+v", LaunchSandboxName, ok, launchTool)
	}
	for _, wantDeferred := range []string{"schedule", "search_twitter", "cancel_subagent", "list_subagents", "sandbox_execute_bash", "sandbox_send_file", "browser_gui_screenshot"} {
		if eagerNames[wantDeferred] {
			t.Fatalf("expected %q to be deferred, not in eager Definitions()", wantDeferred)
		}
		if _, ok := ByName(wantDeferred); !ok {
			t.Fatalf("expected deferred tool %q to remain resolvable via ByName()", wantDeferred)
		}
	}
	for _, removed := range []string{"sandbox_get_packages", "sandbox_get_context"} {
		if eagerNames[removed] {
			t.Fatalf("expected removed tool %q absent from Definitions()", removed)
		}
		if _, ok := ByName(removed); ok {
			t.Fatalf("expected removed tool %q absent from ByName()", removed)
		}
		if got := RecordedName(removed); got != "other" {
			t.Fatalf("RecordedName(%q) = %q, want %q", removed, got, "other")
		}
	}
	for _, forbiddenSubagent := range []string{LaunchSandboxName, ToolSearchName, CallToolName} {
		if _, ok := SubagentByName(forbiddenSubagent); ok {
			t.Fatalf("expected Subagent tools to exclude %q", forbiddenSubagent)
		}
	}
}

// TestToolSearchExcludesSandboxAndGuidesLaunch 确认 tool_search 仅检索非电脑低频工具，遇到电脑关键词时明确引导调用 launch_sandbox。
func TestToolSearchExcludesSandboxAndGuidesLaunch(t *testing.T) {
	sandboxOut, err := toolSearchTool.Execute(context.Background(), Dependencies{}, nil, uuid.Nil, `{"query":"sandbox bash"}`)
	if err != nil {
		t.Fatalf("tool_search sandbox error = %v", err)
	}
	if strings.Contains(sandboxOut, `"sandbox_execute_bash"`) || !strings.Contains(sandboxOut, LaunchSandboxName) {
		t.Fatalf("expected launch_sandbox guidance without sandbox schemas, got: %s", sandboxOut)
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
	if !strings.Contains(allOut, `"deferred_tools"`) || !strings.Contains(allOut, `"cancel_subagent"`) || strings.Contains(allOut, `"sandbox_execute_bash"`) || !strings.Contains(allOut, LaunchSandboxName) {
		t.Fatalf("expected non-sandbox catalog summary with launch_sandbox hint, got: %s", allOut)
	}
}

// TestLaunchSandboxPayload 确认 launch_sandbox 就绪载荷包含全部保留沙箱/浏览器工具 Schema 与操作守则，不含已移除工具。
func TestLaunchSandboxPayload(t *testing.T) {
	raw := launchSandboxPayload()
	var parsed struct {
		Status     string             `json:"status"`
		Workspace  string             `json:"workspace"`
		Usage      string             `json:"usage"`
		Tools      []deferredToolMeta `json:"tools"`
		Guidelines string             `json:"guidelines"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("unmarshal launchSandboxPayload: %v", err)
	}
	if parsed.Status != "ready" || parsed.Workspace != "/mnt/workspace" {
		t.Fatalf("unexpected status/workspace: %+v", parsed)
	}
	if !strings.Contains(parsed.Guidelines, "/mnt/workspace") || !strings.Contains(parsed.Usage, CallToolName) {
		t.Fatalf("expected sandbox guidelines and call_tool usage, got: %+v", parsed)
	}
	if len(parsed.Tools) != len(sandboxDeferredTools) {
		t.Fatalf("payload tool count = %d, want %d", len(parsed.Tools), len(sandboxDeferredTools))
	}
	names := map[string]bool{}
	for _, tool := range parsed.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"sandbox_execute_bash", "sandbox_import_file", "sandbox_read_image", "sandbox_send_file", "browser_gui_screenshot"} {
		if !names[want] {
			t.Fatalf("expected %q in launch_sandbox payload", want)
		}
	}
	for _, unwanted := range []string{"sandbox_get_packages", "sandbox_get_context"} {
		if names[unwanted] {
			t.Fatalf("unexpected removed tool %q in launch_sandbox payload", unwanted)
		}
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
