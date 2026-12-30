package tasks

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEvalNewsGateDeterministicRejections(t *testing.T) {
	rule := NewsGateRule{
		MinCredibility: 70,
		MinImportance:  60,
		MinPublishers:  2,
		MaxAgeSec:      300,
		RejectOpinion:  true,
		RejectHistoric: true,
	}

	if ok, code, _ := EvalNewsGate(NewsGateInput{}, rule); ok || code != RejectNewsNoStory {
		t.Fatalf("empty story expected %s, got ok=%v code=%s", RejectNewsNoStory, ok, code)
	}
	if ok, code, msg := EvalNewsGate(NewsGateInput{StoryID: "st_1", Credibility: 55, Importance: 80, UniquePublishers: 3, AgeSec: 20}, rule); ok || code != RejectNewsGateCredibility || !strings.HasPrefix(msg, "Blocked [news_gate_credibility]:") {
		t.Fatalf("low credibility unexpected: ok=%v code=%s msg=%s", ok, code, msg)
	}
	if ok, code, _ := EvalNewsGate(NewsGateInput{StoryID: "st_1", Credibility: 80, Importance: 80, UniquePublishers: 1, AgeSec: 20}, rule); ok || code != RejectNewsGatePublishers {
		t.Fatalf("low publishers unexpected: ok=%v code=%s", ok, code)
	}
	if ok, code, _ := EvalNewsGate(NewsGateInput{StoryID: "st_1", Credibility: 80, Importance: 80, UniquePublishers: 2, AgeSec: 600}, rule); ok || code != RejectNewsGateAge {
		t.Fatalf("stale story unexpected: ok=%v code=%s", ok, code)
	}
	if ok, code, _ := EvalNewsGate(NewsGateInput{StoryID: "st_1", Credibility: 90, Importance: 80, UniquePublishers: 3, AgeSec: 15, IsOpinion: true}, rule); ok || code != RejectNewsGateNoise {
		t.Fatalf("opinion story unexpected: ok=%v code=%s", ok, code)
	}
	if ok, code, _ := EvalNewsGate(NewsGateInput{StoryID: "st_1", Credibility: 85, Importance: 75, UniquePublishers: 2, AgeSec: 45}, rule); !ok || code != "" {
		t.Fatalf("valid story expected pass, got ok=%v code=%s", ok, code)
	}
}

func TestEvalPricedInAndOrderflowAndSeverityCap(t *testing.T) {
	if ok, code, _ := EvalPricedInGuard(PricedInInput{HasPrediction: true, YesProb: 0.93}, PricedInRule{MaxYesProb: 0.90}); ok || code != RejectPricedInOdds {
		t.Fatalf("expected priced_in_odds rejection, got ok=%v code=%s", ok, code)
	}
	if ok, code, _ := EvalPricedInGuard(PricedInInput{HasATR: true, PriceMoveAbs: 300, ATR: 100}, PricedInRule{MaxATRMult: 2.5}); ok || code != RejectPricedInATR {
		t.Fatalf("expected priced_in_atr rejection, got ok=%v code=%s", ok, code)
	}
	if ok, code, _ := EvalPricedInGuard(PricedInInput{HasPrediction: true, YesProb: 0.42, HasATR: true, PriceMoveAbs: 120, ATR: 100}, PricedInRule{MaxYesProb: 0.90, MaxATRMult: 2.5}); !ok || code != "" {
		t.Fatalf("expected priced-in pass, got ok=%v code=%s", ok, code)
	}

	if ok, code, _ := EvalOrderflowConfirm("buy", -50000, 10000); ok || code != RejectOrderflowDivergent {
		t.Fatalf("expected buy orderflow rejection on negative CVD, got ok=%v code=%s", ok, code)
	}
	if ok, code, _ := EvalOrderflowConfirm("sell", -75000, 10000); !ok || code != "" {
		t.Fatalf("expected sell orderflow pass on negative CVD, got ok=%v code=%s", ok, code)
	}

	if got := ClampSeverityUpgrade(50, 95); got != 70 {
		t.Fatalf("expected +2 severity upgrade cap (50 -> 70), got %d", got)
	}
	if got := ClampSeverityUpgrade(85, 92); got != 92 {
		t.Fatalf("expected uncapped materiality 92 <= 100, got %d", got)
	}
}

func TestParseRunRejectionRoundTrip(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{
		"rejection": WorkflowRejection{
			Code:      RejectStoryRiskCap,
			NodeID:    "act_1",
			NodeLabel: "Trade Order",
			Reason:    FormatRejection(RejectStoryRiskCap, "story st_1 exceeds $1000 cap"),
		},
	})
	rej := ParseRunRejection(string(raw))
	if rej == nil || rej.Code != RejectStoryRiskCap || rej.NodeID != "act_1" {
		t.Fatalf("ParseRunRejection unexpected: %+v", rej)
	}
	if ParseRunRejection(`{"nodeTraces":[]}`) != nil {
		t.Fatalf("expected nil rejection when absent")
	}
}

func TestNewsOrdersNeedReviewedMarket(t *testing.T) {
	task := Task{GoalDomain: GoalTrading, WorkflowGraph: &WorkflowGraph{Nodes: []WorkflowNode{
		{Kind: NodeKindTrigger, Subtype: SubtypeNewsEvent},
		{Kind: NodeKindAction, Subtype: "trade_order", Config: map[string]any{"side": "buy"}},
	}}}
	if task.validateExecutionTarget() == nil {
		t.Error("unbound news action accepted")
	}
	task.ExecutionBinding = ExecutionBinding{Venue: "lighter", Symbol: "ETH"}
	if err := task.validateExecutionTarget(); err != nil {
		t.Fatal(err)
	}
	act := &task.WorkflowGraph.Nodes[1]
	act.Config["symbol"] = "BTC"
	if task.validateExecutionTarget() == nil {
		t.Error("order conflicted with approved ETH")
	}
	delete(act.Config, "symbol")
	task.ExecutionBinding = ExecutionBinding{}
	act.Config["venue"] = "lighter"
	act.Config["symbol"] = "ETH"
	if task.ValidateOrderTarget(*act, map[string]any{"venue": "lighter", "symbol": "BTC"}) == nil {
		t.Error("payload rewrote approved market")
	}
	if err := task.validateExecutionTarget(); err != nil {
		t.Fatal(err)
	}
}
