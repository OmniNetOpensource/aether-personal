// 本文件验证请求后阶段的延迟工具解包、回执编码与 delegate_research 并发排队、参数校验及越权隔离。

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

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
	if !resolved.tool.OutsideTransaction || !resolved.tool.UserVisibleParts {
		t.Fatalf("expected OutsideTransaction and UserVisibleParts flags preserved: %+v", resolved.tool)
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

	recursive := toolCall{ID: "call_sub_2"}
	recursive.Function.Name = "delegate_research"
	recursive.Function.Arguments = `{"question":"nested"}`
	if subagentRunner.resolveToolCall(recursive).ok {
		t.Fatal("expected subagent delegate_research to be rejected")
	}
}

// TestDelegateResearchInvalidArgumentsReturnToolError 确认参数非法时直接返回工具错误且不触碰数据库。
func TestDelegateResearchInvalidArgumentsReturnToolError(t *testing.T) {
	mainRunner := &Runner{}
	result, err := mainRunner.executeDelegateResearch(context.Background(), uuid.New(), "call_1", `{"question":"   "}`, make(chan struct{}, maxConcurrentSubagentsPerUser))
	if err != nil {
		t.Fatalf("expected nil error for invalid args, got %v", err)
	}
	if !strings.HasPrefix(result, "Error:") {
		t.Fatalf("result = %q, want Error: prefix", result)
	}
}

// TestAcquireSlotQueuesAndRespectsCancel 确认超出单用户并发上限时进入排队并在空位释放后继续，外层取消时立刻退出。
func TestAcquireSlotQueuesAndRespectsCancel(t *testing.T) {
	slots := make(chan struct{}, maxConcurrentSubagentsPerUser)
	for range maxConcurrentSubagentsPerUser {
		if err := acquireSlot(context.Background(), slots); err != nil {
			t.Fatalf("initial acquire failed: %v", err)
		}
	}

	acquired := make(chan error, 1)
	go func() {
		acquired <- acquireSlot(context.Background(), slots)
	}()

	select {
	case err := <-acquired:
		t.Fatalf("6th caller should queue while 5 slots are full, got early return %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	releaseSlot(slots)
	select {
	case err := <-acquired:
		if err != nil {
			t.Fatalf("queued caller should succeed after release, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("queued caller did not wake after slot release")
	}

	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errLostLease)
	if err := acquireSlot(ctx, slots); !errors.Is(err, errLostLease) {
		t.Fatalf("cancelled acquire got %v, want errLostLease", err)
	}
}
