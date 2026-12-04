// 本文件验证管理看板时间线的 delegate_research 子助手步骤收集、按调用精确挂载与费用摘要口径。

package httpapi

import (
	"testing"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// TestCollectAndAttachDelegateSubagents 确认同一步骤并行发起多个 delegate_research 时步骤去重、按 (step_id, tool_call_id) 精确匹配且不影响其余工具。
func TestCollectAndAttachDelegateSubagents(t *testing.T) {
	stepA := uuid.New()
	stepB := uuid.New()
	stepOther := uuid.New()
	subA1 := uuid.New()
	subA2 := uuid.New()

	items := []timelineItem{
		{Role: "user", Text: "check both angles"},
		{
			Role: "assistant",
			ToolCalls: []timelineToolCall{
				{ID: "call_1", Name: tools.DelegateResearchName, Arguments: `{"question":"q1"}`},
				{ID: "call_2", Name: tools.DelegateResearchName, Arguments: `{"question":"q2"}`},
				{ID: "call_3", Name: "fetch_url", Arguments: `{"url":"https://example.com"}`},
			},
		},
		{
			Role: "assistant",
			ToolCalls: []timelineToolCall{
				{ID: "call_4", Name: "fetch_url", Arguments: `{"url":"https://example.org"}`},
			},
		},
		{
			Role: "assistant",
			ToolCalls: []timelineToolCall{
				{ID: "call_5", Name: tools.DelegateResearchName, Arguments: `{"question":"queued"}`},
			},
		},
	}
	stepIDs := []*uuid.UUID{nil, &stepA, &stepOther, &stepB}

	collected := collectDelegateResearchSteps(items, stepIDs)
	if len(collected) != 2 || collected[0] != stepA || collected[1] != stepB {
		t.Fatalf("collectDelegateResearchSteps = %v, want [%s %s]", collected, stepA, stepB)
	}

	now := time.Now().UTC()
	summaryA1 := buildAdminSubagent(subA1, "q1", "running", nil, now, nil, 1, 1200, 150, decimal.Zero, 0)
	summaryA2 := buildAdminSubagent(subA2, "q2", "completed", nil, now, &now, 3, 5000, 800, decimal.RequireFromString("0.0125"), 3)
	attachDelegateSubagents(items, stepIDs, map[subagentCallKey]*adminSubagent{
		{stepID: stepA, toolCallID: "call_1"}: &summaryA1,
		{stepID: stepA, toolCallID: "call_2"}: &summaryA2,
	})

	if got := items[1].ToolCalls[0].Subagent; got == nil || got.ID != subA1 || got.Status != "running" || got.Cost != nil {
		t.Fatalf("call_1 subagent = %+v, want id=%s running cost=nil", got, subA1)
	}
	if got := items[1].ToolCalls[1].Subagent; got == nil || got.ID != subA2 || got.Cost == nil || got.Cost.String() != "0.0125" {
		t.Fatalf("call_2 subagent = %+v, want id=%s cost=0.0125", got, subA2)
	}
	if got := items[1].ToolCalls[2].Subagent; got != nil {
		t.Fatalf("non-delegate tool unexpectedly got subagent: %+v", got)
	}
	if got := items[3].ToolCalls[0].Subagent; got != nil {
		t.Fatalf("queued delegate_research without db row unexpectedly got subagent: %+v", got)
	}
}
