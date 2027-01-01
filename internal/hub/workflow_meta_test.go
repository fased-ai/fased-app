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

func TestPaperDraftMarketOverrides(t *testing.T) {
	flow := TaskFlowPayload{Name: "BTC", GoalDomain: "trading", Venue: "hyperliquid", Symbol: "BTC", ExecMode: "standalone",
		WorkflowGraph: &tasks.WorkflowGraph{Nodes: []tasks.WorkflowNode{
			{ID: "data", Kind: tasks.NodeKindData, Subtype: "market_candle", Config: map[string]any{"venue": "hyperliquid", "symbol": "BTC"}},
			{ID: "action", Kind: tasks.NodeKindAction, Subtype: "trade_order", Config: map[string]any{"venue": "hyperliquid", "symbol": "BTC", "side": "buy", "notionalUsd": 10.0}},
		}}}
	raw, err := json.Marshal(flow)
	if err != nil {
		t.Fatal(err)
	}
	pkg := Package{ID: "test-flow", Kind: KindTaskFlow, Payload: string(raw)}
	draft, err := taskFlowDraft(pkg, &InstallBindings{Venue: "lighter", Symbol: "eth"})
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range draft.WorkflowGraph.Nodes {
		if node.Config["venue"] != "lighter" || node.Config["symbol"] != "ETH" {
			t.Error("node no longer matches reviewed market", node.ID)
		}
	}
	if draft.Status != tasks.StatusDraft || draft.ApprovalPolicy != tasks.ApprovalManual || !draft.Tainted || draft.HasLiveWalletBinding() {
		t.Fatal("binding granted execution")
	}
	flow.WorkflowGraph.Nodes[0].Config["symbol"] = "SOL"
	raw, err = json.Marshal(flow)
	if err != nil {
		t.Fatal(err)
	}
	pkg.Payload = string(raw)
	if _, err := taskFlowDraft(pkg, &InstallBindings{Symbol: "ETH"}); err == nil {
		t.Error("silently rebound a distinct market")
	}
}

func TestCatalogPaperCompatibility(t *testing.T) {
	flow := TaskFlowPayload{Name: "Synthetic", ExecMode: "standalone", Venue: "lighter", Symbol: "BTC",
		WorkflowGraph: &tasks.WorkflowGraph{Nodes: []tasks.WorkflowNode{{ID: "clock", Kind: tasks.NodeKindTrigger, Subtype: "interval"}}}}
	check := func(want string) {
		t.Helper()
		raw, err := json.Marshal(flow)
		if err != nil {
			t.Fatal(err)
		}
		pkg := Package{ID: "test", Kind: KindTaskFlow, Verified: true, Payload: string(raw), PayloadSHA256: HashPayload(string(raw))}
		if got := replayCompatibility(pkg, nil); got == nil || got.Status != want || got.Reason == "" {
			t.Fatalf("want %s, got %+v", want, got)
		}
		pkg.Payload += " "
		if got := replayCompatibility(pkg, nil); got.Status != "unsupported" {
			t.Fatal("stale content hash", got)
		}
	}
	check("ready_for_review")
	flow.Symbol = ""
	check("setup_required")
	flow.Symbol = "BTC"
	flow.WorkflowGraph.Nodes = append(flow.WorkflowGraph.Nodes, tasks.WorkflowNode{ID: "script", Kind: tasks.NodeKindCondition, Subtype: "fasedscript", Config: map[string]any{"scriptId": "local"}})
	check("setup_required")
	flow.WorkflowGraph.Nodes = append(flow.WorkflowGraph.Nodes, tasks.WorkflowNode{ID: "private", Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval"})
	check("unsupported")
}

func TestVerifiedCatalogDoesNotGrantPaperAccess(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	list, err := s.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range list.Packages {
		if pkg.Kind != KindTaskFlow && pkg.PaperReplay != nil {
			t.Fatal("assigned replay to a non-workflow")
		}
		if pkg.ID != "hub-hl-breakout-flow" {
			continue
		}
		if !pkg.Verified || pkg.PaperReplay == nil || pkg.PaperReplay.Status != "unsupported" {
			t.Fatal("hybrid package presented as Paper ready", pkg.PaperReplay)
		}
		pin, err := s.GetVersion(t.Context(), pkg.ID, pkg.Version)
		if err != nil || pin.PaperReplay == nil || *pin.PaperReplay != *pkg.PaperReplay || pin.Installed {
			t.Fatal("pinned review disagrees with catalog", err)
		}
		return
	}
	t.Fatal("missing fixture workflow")
}
