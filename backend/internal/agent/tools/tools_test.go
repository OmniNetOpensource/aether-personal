// 本文件验证 Main 与 Subagent 的工具登记表边界、延迟工具检索与代理调用参数解包，确保常驻前缀精简且不暴露已移除工具。

package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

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

// TestEagerAndDeferredMainTools 确认常驻前缀含核心工具、launch_sandbox 与 tool_search/call_tool，低频及沙箱工具走延迟加载但仍可按名执行，已精简/合并的旧工具彻底移除。
func TestEagerAndDeferredMainTools(t *testing.T) {
	eagerNames := map[string]bool{}
	for _, raw := range Definitions() {
		meta := extractToolMeta(raw)
		eagerNames[meta.Name] = true
	}
	for _, wantEager := range []string{DelegateResearchName, "memory", "search", "fetch_url", "read_image", LaunchSandboxName, ToolSearchName, CallToolName} {
		if !eagerNames[wantEager] {
			t.Fatalf("expected %q in eager Definitions()", wantEager)
		}
	}
	delegateTool, ok := ByName(DelegateResearchName)
	if !ok || !delegateTool.OutsideTransaction {
		t.Fatalf("expected %q to be OutsideTransaction, got ok=%v tool=%+v", DelegateResearchName, ok, delegateTool)
	}
	launchTool, ok := ByName(LaunchSandboxName)
	if !ok || !launchTool.OutsideTransaction {
		t.Fatalf("expected %q to be OutsideTransaction, got ok=%v tool=%+v", LaunchSandboxName, ok, launchTool)
	}
	for _, wantDeferred := range []string{"schedule", "search_twitter", "search_collector_events", "sandbox_execute_bash", "sandbox_edit_file", ComputerUseName, "sandbox_import_file", "sandbox_send_file"} {
		if eagerNames[wantDeferred] {
			t.Fatalf("expected %q to be deferred, not in eager Definitions()", wantDeferred)
		}
		if _, ok := ByName(wantDeferred); !ok {
			t.Fatalf("expected deferred tool %q to remain resolvable via ByName()", wantDeferred)
		}
	}
	for _, removed := range []string{
		"spawn_subagent",
		"forward_subagent",
		"cancel_subagent",
		"list_subagents",
		"sandbox_get_packages",
		"sandbox_get_context",
		"sandbox_load_skill",
		"sandbox_file_operations",
		"sandbox_execute_code",
		"sandbox_str_replace_editor",
		"sandbox_read_image",
		"browser_get_info",
		"browser_gui_screenshot",
		"browser_gui_execute_action",
	} {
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
	if _, ok := SubagentByName("read_image"); !ok {
		t.Fatal("expected Subagent to share unified read_image")
	}
	for _, forbiddenSubagent := range []string{DelegateResearchName, LaunchSandboxName, ToolSearchName, CallToolName, ComputerUseName, "sandbox_edit_file"} {
		if _, ok := SubagentByName(forbiddenSubagent); ok {
			t.Fatalf("expected Subagent tools to exclude %q", forbiddenSubagent)
		}
	}
}

// TestToolSearchExcludesSandboxAndGuidesLaunch 确认 tool_search 仅检索非电脑低频工具，遇到电脑或桌面关键词时明确引导调用 launch_sandbox。
func TestToolSearchExcludesSandboxAndGuidesLaunch(t *testing.T) {
	for _, q := range []string{`{"query":"sandbox bash"}`, `{"query":"computer_use screenshot"}`} {
		out, err := toolSearchTool.Execute(context.Background(), Dependencies{}, nil, uuid.Nil, q)
		if err != nil {
			t.Fatalf("tool_search %s error = %v", q, err)
		}
		if strings.Contains(out, `"sandbox_execute_bash"`) || !strings.Contains(out, LaunchSandboxName) {
			t.Fatalf("expected launch_sandbox guidance for %s, got: %s", q, out)
		}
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
	if !strings.Contains(allOut, `"deferred_tools"`) || !strings.Contains(allOut, `"search_twitter"`) || strings.Contains(allOut, `"cancel_subagent"`) || strings.Contains(allOut, `"sandbox_execute_bash"`) || !strings.Contains(allOut, LaunchSandboxName) {
		t.Fatalf("expected non-sandbox catalog summary with launch_sandbox hint, got: %s", allOut)
	}
}

// TestLaunchSandboxPayload 确认 launch_sandbox 就绪载荷仅包含 5 个正交沙箱/桌面工具 Schema 与操作守则。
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
	if !strings.Contains(parsed.Guidelines, "/mnt/workspace") || !strings.Contains(parsed.Guidelines, "1024x768") || !strings.Contains(parsed.Usage, CallToolName) {
		t.Fatalf("expected sandbox guidelines and call_tool usage, got: %+v", parsed)
	}
	if len(parsed.Tools) != 5 {
		t.Fatalf("payload tool count = %d, want 5", len(parsed.Tools))
	}
	names := map[string]bool{}
	for _, tool := range parsed.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"sandbox_execute_bash", "sandbox_edit_file", ComputerUseName, "sandbox_import_file", "sandbox_send_file"} {
		if !names[want] {
			t.Fatalf("expected %q in launch_sandbox payload", want)
		}
	}
}

// TestTranslateComputerUseCall 确认 computer_use 动作能准确翻译为 aiod MCP 调用，并在缺参或越界时返回清晰错误。
func TestTranslateComputerUseCall(t *testing.T) {
	mcpTool, mcpArgs, err := translateComputerUseCall(`{"action":"screenshot"}`)
	if err != nil || mcpTool != "browser_gui_screenshot" || mcpArgs != "{}" {
		t.Fatalf("screenshot got (%q, %q, %v)", mcpTool, mcpArgs, err)
	}

	mcpTool, mcpArgs, err = translateComputerUseCall(`{"action":"click","x":512,"y":384,"button":"left","num_clicks":2}`)
	if err != nil || mcpTool != "browser_gui_execute_action" {
		t.Fatalf("click got (%q, %q, %v)", mcpTool, mcpArgs, err)
	}
	if !strings.Contains(mcpArgs, `"action_type":"CLICK"`) || !strings.Contains(mcpArgs, `"x":512`) || !strings.Contains(mcpArgs, `"num_clicks":2`) {
		t.Fatalf("unexpected click payload: %s", mcpArgs)
	}

	mcpTool, mcpArgs, err = translateComputerUseCall(`{"action":"wait","duration":2.5}`)
	if err != nil || mcpTool != "browser_gui_execute_action" || !strings.Contains(mcpArgs, `"action_type":"WAIT"`) || !strings.Contains(mcpArgs, `"duration":2.5`) {
		t.Fatalf("wait got (%q, %q, %v)", mcpTool, mcpArgs, err)
	}

	mcpTool, mcpArgs, err = translateComputerUseCall(`{"action":"hotkey","keys":["ctrl","l"]}`)
	if err != nil || mcpTool != "browser_gui_execute_action" || !strings.Contains(mcpArgs, `"action_type":"HOTKEY"`) || !strings.Contains(mcpArgs, `["ctrl","l"]`) {
		t.Fatalf("hotkey got (%q, %q, %v)", mcpTool, mcpArgs, err)
	}

	mcpTool, mcpArgs, err = translateComputerUseCall(`{"action":"scroll","dy":-3}`)
	if err != nil || mcpTool != "browser_gui_execute_action" || !strings.Contains(mcpArgs, `"action_type":"SCROLL"`) || !strings.Contains(mcpArgs, `"dy":-3`) {
		t.Fatalf("scroll got (%q, %q, %v)", mcpTool, mcpArgs, err)
	}

	for _, bad := range []string{
		`{}`,
		`{"action":"unknown"}`,
		`{"action":"move","x":10}`,
		`{"action":"click","x":10}`,
		`{"action":"click","button":"invalid"}`,
		`{"action":"scroll"}`,
		`{"action":"type","text":""}`,
		`{"action":"hotkey","keys":[]}`,
		`{"action":"wait","duration":0}`,
		`{"action":"wait","duration":90}`,
	} {
		if _, _, err := translateComputerUseCall(bad); err == nil {
			t.Fatalf("expected error for invalid computer_use input %s", bad)
		}
	}
}

// TestParseDeferredCall 确认 call_tool 参数解包兼容对象、JSON 字符串与空参数，并拒绝递归调用自身。
func TestParseDeferredCall(t *testing.T) {
	name, args, err := ParseDeferredCall(`{"name":"sandbox_execute_bash","arguments":{"command":"ls"}}`)
	if err != nil || name != "sandbox_execute_bash" || args != `{"command":"ls"}` {
		t.Fatalf("object args: got (%q, %q, %v)", name, args, err)
	}

	name, args, err = ParseDeferredCall(`{"name":"search_twitter","arguments":"{}"}`)
	if err != nil || name != "search_twitter" || args != `{}` {
		t.Fatalf("string args: got (%q, %q, %v)", name, args, err)
	}

	name, args, err = ParseDeferredCall(`{"name":"search_twitter"}`)
	if err != nil || name != "search_twitter" || args != `{}` {
		t.Fatalf("omitted args: got (%q, %q, %v)", name, args, err)
	}

	if _, _, err := ParseDeferredCall(`{"name":"call_tool","arguments":{}}`); err == nil {
		t.Fatal("expected recursive call_tool to fail")
	}
}

// TestParseDelegateResearch 确认 delegate_research 参数校验、首行标题提取与超长截断均满足数据库约束。
func TestParseDelegateResearch(t *testing.T) {
	question, title, err := ParseDelegateResearch(`{"question":"\n  对比 Go 1.27 与   1.26 的主要变化 \n补充性能数据"}`)
	if err != nil {
		t.Fatalf("ParseDelegateResearch error = %v", err)
	}
	if question != "对比 Go 1.27 与   1.26 的主要变化 \n补充性能数据" {
		t.Fatalf("unexpected question = %q", question)
	}
	if title != "对比 Go 1.27 与 1.26 的主要变化" {
		t.Fatalf("title = %q, want collapsed first line", title)
	}

	longQuestion := strings.Repeat("调", 150)
	_, longTitle, err := ParseDelegateResearch(`{"question":"` + longQuestion + `"}`)
	if err != nil {
		t.Fatalf("long question error = %v", err)
	}
	if utf8.RuneCountInString(longTitle) != maxDelegateResearchTitleRunes || !strings.HasSuffix(longTitle, "…") {
		t.Fatalf("longTitle = %q (runes=%d), want %d runes ending with ellipsis", longTitle, utf8.RuneCountInString(longTitle), maxDelegateResearchTitleRunes)
	}

	tooLong := strings.Repeat("a", maxDelegateResearchQuestionRunes+1)
	for _, bad := range []string{
		`not json`,
		`{}`,
		`{"question":"   \n\t  "}`,
		`{"question":"` + tooLong + `"}`,
	} {
		if _, _, err := ParseDelegateResearch(bad); err == nil {
			t.Fatalf("expected error for invalid input len=%d", len(bad))
		}
	}
}
