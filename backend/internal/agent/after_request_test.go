// 本文件验证请求后阶段的延迟工具解包与回执编码：Main 经 call_tool 调用延迟工具时保留其串行、事务外、多模态与聊天可见属性，Subagent 无法越权调用。

package agent

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

// TestResolveDeferredToolCallPreservesRuntimeFlags 确认 Main 经 call_tool 调用延迟工具时完整继承目标工具的运行时属性。
func TestResolveDeferredToolCallPreservesRuntimeFlags(t *testing.T) {
	mainRunner := &Runner{}

	call := toolCall{
		ID: "call_send_1",
	}
	call.Function.Name = "call_tool"
	call.Function.Arguments = `{"name":"sandbox_send_file","arguments":{"path":"/mnt/workspace/report.pdf"}}`

	resolved := mainRunner.resolveToolCall(call)
	if !resolved.ok {
		t.Fatalf("expected call_tool resolution to succeed, errText=%q", resolved.errText)
	}
	if resolved.name != "sandbox_send_file" {
		t.Fatalf("resolved.name = %q, want sandbox_send_file", resolved.name)
	}
	if !resolved.tool.Ordered || !resolved.tool.OutsideTransaction || !resolved.tool.UserVisibleParts {
		t.Fatalf("expected Ordered, OutsideTransaction, UserVisibleParts flags preserved: %+v", resolved.tool)
	}

	encoded, sender, visible, err := mainRunner.toolResultContent(call, resolved, `{"content":"Sent file","parts":[{"type":"file","name":"report.pdf"}]}`)
	if err != nil {
		t.Fatalf("toolResultContent error = %v", err)
	}
	if !visible || sender == nil || *sender != "main" {
		t.Fatalf("expected visible main bubble, got visible=%v sender=%v", visible, sender)
	}
	var payload map[string]any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("unmarshal encoded tool result: %v", err)
	}
	if payload["tool_call_id"] != "call_send_1" {
		t.Fatalf("tool_call_id = %v, want call_send_1", payload["tool_call_id"])
	}
}

// TestSubagentCannotInvokeCallTool 确认 Subagent 不能通过 call_tool 越权访问 Main 的写工具或电脑工具。
func TestSubagentCannotInvokeCallTool(t *testing.T) {
	subagentID := uuid.New()
	subagentRunner := &Runner{subagentID: &subagentID}

	call := toolCall{ID: "call_sub_1"}
	call.Function.Name = "call_tool"
	call.Function.Arguments = `{"name":"sandbox_execute_bash","arguments":{"command":"ls"}}`

	resolved := subagentRunner.resolveToolCall(call)
	if resolved.ok {
		t.Fatal("expected subagent call_tool to be rejected")
	}
}
