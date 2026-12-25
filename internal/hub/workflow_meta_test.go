package hub

import (
	"encoding/json"
	"testing"

	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestExtractWorkflowMetadataDeterministicVsAIAndRuleAudit(t *testing.T) {
	// 1. Zero-AI circuit breaker with Polymarket hedge -> deterministicOnly=true, requiresRuleAudit=true.
	detGraph := &tasks.WorkflowGraph{
		Version: 1,
		Nodes: []tasks.WorkflowNode{
			{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: tasks.SubtypeNewsEvent, Label: "Exploit Alert"},
			{ID: "d1", Kind: tasks.NodeKindData, Subtype: tasks.SubtypePortfolioExposure, Label: "Exposure"},
			{ID: "a1", Kind: tasks.NodeKindAction, Subtype: tasks.SubtypeRiskAction, Label: "Flatten"},
			{ID: "a2", Kind: tasks.NodeKindAction, Subtype: tasks.SubtypePolymarketOrder, Label: "Depeg Hedge"},
		},
	}
	slots, caps := ExtractWorkflowMetadata(string(tasks.ExecStandalone), "hyperliquid", "", detGraph)
	if !caps.DeterministicOnly || caps.UsesAI || slots.AI != "none" {
		t.Fatalf("expected zero-AI deterministic workflow, got slots=%+v caps=%+v", slots, caps)
	}
	if !caps.RequiresRuleAudit || !caps.HasStoryRiskCap {
		t.Fatalf("expected requiresRuleAudit and hasStoryRiskCap, got %+v", caps)
	}
	if len(slots.Venues) != 2 || slots.Venues[0] != "hyperliquid" || slots.Venues[1] != "polymarket" {
		t.Fatalf("expected [hyperliquid polymarket] venues, got %+v", slots.Venues)
	}

	// 2. Hybrid AI workflow with FasedScript & Orderflow Confirm.
	aiGraph := &tasks.WorkflowGraph{
		Version: 1,
		Nodes: []tasks.WorkflowNode{
			{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: tasks.SubtypeNewsEvent, Label: "News"},
			{ID: "c1", Kind: tasks.NodeKindCondition, Subtype: tasks.SubtypeOrderflowConfirm, Label: "CVD"},
			{ID: "g1", Kind: tasks.NodeKindAIGovernor, Subtype: tasks.SubtypeNewsThesis, Label: "Thesis"},
		},
	}
	slotsAI, capsAI := ExtractWorkflowMetadata(string(tasks.ExecHybrid), "hyperliquid", "ema-rsi-trend", aiGraph)
	if !capsAI.UsesAI || capsAI.DeterministicOnly || slotsAI.AI != "optional" {
		t.Fatalf("expected hybrid AI workflow, got slots=%+v caps=%+v", slotsAI, capsAI)
	}
	if len(slotsAI.Scripts) != 1 || slotsAI.Scripts[0] != "ema-rsi-trend" {
		t.Fatalf("expected attached script slot, got %+v", slotsAI.Scripts)
	}
}

func TestPortableTaskFlow(t *testing.T) {
	a := tasks.TaskAttachments{AIProvider: "private", AIModel: "custom", GrantID: "issued", ScriptDigests: map[string]string{"script": "digest"}, PromptTemplate: "summarize"}
	g := &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{{ID: "ai", Kind: tasks.NodeKindAIGovernor, Subtype: "analysis", Config: map[string]any{"provider": "private", "model": "custom", "disclosure": "owner", "connectionRef": "account", "format": "brief"}}}}
	check := func(a *tasks.TaskAttachments, g *tasks.WorkflowGraph) {
		t.Helper()
		if a == nil || a.PromptTemplate != "summarize" || a.GrantID != "" || a.ScriptDigests != nil || a.AIProvider != "" || a.AIModel != "" {
			t.Error("account or grant crossed Hub boundary")
		}
		if cfg := g.Nodes[0].Config; len(cfg) != 1 || cfg["format"] != "brief" {
			t.Error("node carried local route")
		}
	}
	out := serializeTaskNonCustodialPayload(tasks.Task{Attachments: a, WorkflowGraph: g})
	check(out.Attachments, out.WorkflowGraph)
	raw, err := json.Marshal(TaskFlowPayload{Attachments: &a, WorkflowGraph: g})
	if err != nil {
		t.Fatal(err)
	}
	draft, err := taskFlowDraft(Package{Payload: string(raw)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	check(&draft.Attachments, draft.WorkflowGraph)
	if g.Nodes[0].Config["provider"] != "private" || a.GrantID != "issued" {
		t.Fatal("modified owner task")
	}
}
