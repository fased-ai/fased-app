package tasks

import "testing"

func TestScopeRetirementWorkflowTargets(t *testing.T) {
	task := Task{GoalDomain: GoalTrading, ExecutionBinding: ExecutionBinding{Venue: "hyperliquid"}, WorkflowGraph: &WorkflowGraph{Nodes: []WorkflowNode{
		{ID: "quotes", Kind: NodeKindData, Subtype: "market_candle", Config: map[string]any{"venue": "binance"}},
		{ID: "order", Kind: NodeKindAction, Subtype: "trade_order", Config: map[string]any{"venue": "hyperliquid"}},
	}}}
	if err := task.validateExecutionTarget(); err != nil {
		t.Fatal(err)
	}
	n := &task.WorkflowGraph.Nodes[1]
	for _, action := range []string{"trade_order", "twap_order", "grid_ladder", "dca_buy", SubtypePolymarketOrder} {
		n.Subtype = action
		n.Config["venue"] = "kraken"
		if task.validateExecutionTarget() == nil {
			t.Errorf("accepted retired nested %s target", action)
		}
	}
	task.WorkflowGraph = nil
	task.ExecutionBinding.WalletHandle = "@plugin:kraken"
	if task.validateExecutionTarget() == nil {
		t.Error("accepted legacy plugin handle")
	}
}

func TestPublicScopeSkills(t *testing.T) {
	for _, skill := range BuiltInSkills() {
		if skill.ID == "sec-form4-cluster" || skill.ID == "prediction-odds-divergence" {
			t.Errorf("retired skill %s", skill.ID)
		}
	}
}
