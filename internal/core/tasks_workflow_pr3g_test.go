package core

import (
	"encoding/json"
	"testing"

	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestPR3GWorkflowGridDCATWAPAndGrokNodes(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	ctx := t.Context()

	// 1. Grid Ladder node generates structured rungs in ResultJSON context.
	gridTask := tasks.Task{
		ID:           "tsk_grid_test",
		Name:         "BTC Grid Range",
		GoalDomain:   tasks.GoalTrading,
		ScheduleKind: tasks.ScheduleInterval,
		ExecMode:     tasks.ExecStandalone,
		ExecutionBinding: tasks.ExecutionBinding{
			Venue:  "hyperliquid",
			Symbol: "BTC",
		},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Trigger", X: 40, Y: 60},
				{ID: "d1", Kind: tasks.NodeKindData, Subtype: "market_candle", Label: "Candles", X: 260, Y: 60, Config: map[string]any{"venue": "hyperliquid", "symbol": "BTC"}},
				{ID: "a1", Kind: tasks.NodeKindAction, Subtype: "grid_ladder", Label: "Grid Ladder", X: 480, Y: 60, Config: map[string]any{"lowerPrice": 40000.0, "upperPrice": 50000.0, "levels": 5, "totalUsd": 2000.0, "side": "neutral"}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "t1", Target: "d1", Condition: tasks.EdgeAlways},
				{ID: "e2", Source: "d1", Target: "a1", Condition: tasks.EdgeOnSuccess},
			},
		},
	}

	out, err := s.executeTaskWorkflowGraph(ctx, gridTask, tasks.RunInput{TriggerSource: "manual"})
	if err != nil {
		t.Fatalf("executeTaskWorkflowGraph(grid_ladder) failed: %v", err)
	}
	if (out.ActionTaken != "grid_ladder_routed" && out.ActionTaken != "grid_ladder_evaluated") || !out.SignalEmitted {
		t.Fatalf("unexpected grid output: %+v", out)
	}
	ts, tsErr := s.tradeService()
	if tsErr != nil {
		t.Fatal(tsErr)
	}
	snap, snapErr := ts.GetSnapshot(ctx)
	if snapErr != nil || len(snap.Plans) == 0 || snap.Plans[0].Strategy != "grid" {
		t.Fatalf("expected routed grid order plan in trade snapshot, got %+v err=%v", snap.Plans, snapErr)
	}
	var parsed struct {
		Context struct {
			GridLevels []struct {
				Price       float64 `json:"price"`
				Side        string  `json:"side"`
				NotionalUSD float64 `json:"notionalUsd"`
			} `json:"gridLevels"`
		} `json:"context"`
	}
	if err := json.Unmarshal([]byte(out.ResultJSON), &parsed); err != nil {
		t.Fatalf("decode ResultJSON: %v", err)
	}
	if len(parsed.Context.GridLevels) != 5 || parsed.Context.GridLevels[0].Price != 40000 || parsed.Context.GridLevels[4].Price != 50000 {
		t.Fatalf("unexpected grid levels: %+v", parsed.Context.GridLevels)
	}

	// 2. DCA & TWAP + Grok AI Governor override nodes execute cleanly.
	multiTask := tasks.Task{
		ID:           "tsk_dca_twap_grok",
		Name:         "Grok DCA + TWAP Flow",
		GoalDomain:   tasks.GoalTrading,
		ScheduleKind: tasks.ScheduleInterval,
		ExecMode:     tasks.ExecStandalone,
		ExecutionBinding: tasks.ExecutionBinding{
			Venue:  "hyperliquid",
			Symbol: "SOL",
		},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Trigger", X: 40, Y: 60},
				{ID: "g1", Kind: tasks.NodeKindAIGovernor, Subtype: "grok_sentiment", Label: "Grok Signal", X: 260, Y: 60, Config: map[string]any{"provider": "xai", "model": "grok-3", "prompt": "Check SOL trend"}},
				{ID: "a1", Kind: tasks.NodeKindAction, Subtype: "dca_buy", Label: "DCA Buy", X: 480, Y: 60, Config: map[string]any{"amountUsd": 150.0, "dipPct": 2.5}},
				{ID: "a2", Kind: tasks.NodeKindAction, Subtype: "twap_order", Label: "TWAP Slice", X: 700, Y: 60, Config: map[string]any{"side": "buy", "totalUsd": 600.0, "slices": 4, "durationMin": 20}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "t1", Target: "g1", Condition: tasks.EdgeAlways},
				{ID: "e2", Source: "g1", Target: "a1", Condition: tasks.EdgeOnSuccess},
				{ID: "e3", Source: "a1", Target: "a2", Condition: tasks.EdgeOnSuccess},
			},
		},
	}
	multiOut, err := s.executeTaskWorkflowGraph(ctx, multiTask, tasks.RunInput{TriggerSource: "manual"})
	if err != nil {
		t.Fatalf("executeTaskWorkflowGraph(multi) failed: %v", err)
	}
	if (multiOut.ActionTaken != "twap_order_routed" && multiOut.ActionTaken != "twap_order_evaluated") || !multiOut.SignalEmitted {
		t.Fatalf("unexpected multi action output: %+v", multiOut)
	}
}
