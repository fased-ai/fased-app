package hub

import (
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
