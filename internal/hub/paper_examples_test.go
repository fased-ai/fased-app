package hub

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestPaperExamplesImport(t *testing.T) {
	examples := paperExamples()
	want := map[string][3]string{"hub-paper-btc-buy": {"hyperliquid", "BTC", "buy"}, "hub-paper-eth-sell": {"lighter", "ETH", "sell"}}
	if len(examples) != len(want) {
		t.Fatalf("got %d examples", len(examples))
	}
	for _, pkg := range examples {
		terms, ok := want[pkg.ID]
		if !ok || pkg.Version != "1.0.0" || pkg.Kind != KindTaskFlow || pkg.SignatureHex != "" || pkg.Verified || pkg.Verified4Gate {
			t.Fatalf("unexpected package %q", pkg.ID)
		}
		delete(want, pkg.ID)
		t.Run(pkg.ID, func(t *testing.T) {
			draft, err := taskFlowDraft(pkg, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := tasks.NormalizeAndValidate(&draft); err != nil {
				t.Fatal(err)
			}
			if !draft.Imported() || !draft.Tainted || draft.Status != tasks.StatusDraft || draft.ApprovalPolicy != tasks.ApprovalManual || draft.HasLiveWalletBinding() {
				t.Fatal("unexpected draft authority")
			}
			if draft.ExecMode != tasks.ExecStandalone || draft.GoalDomain != tasks.GoalTrading || draft.ScheduleKind != tasks.ScheduleInterval || draft.ScheduleSpec.IntervalSec != 300 {
				t.Fatal("unexpected schedule or execution mode")
			}
			if draft.Constraints.MaxSpendUSD != 25 || draft.ExecutionBinding.Venue != terms[0] || draft.ExecutionBinding.Symbol != terms[1] {
				t.Fatal("unexpected binding or limits")
			}
			g := draft.WorkflowGraph
			if g == nil || len(g.Nodes) != 3 || len(g.Edges) != 2 {
				t.Fatal("unexpected graph")
			}
			for i, sub := range []string{"interval", "market_candle", "trade_order"} {
				n := g.Nodes[i]
				if n.Subtype != sub || n.Config["accountId"] != nil || n.Config["walletHandle"] != nil {
					t.Fatalf("unexpected node %+v", n)
				}
				if i == 0 {
					continue
				}
				e := g.Edges[i-1]
				if e.Source != g.Nodes[i-1].ID || e.Target != n.ID || e.Condition != "on_success" || len(e.PayloadMap) != 0 {
					t.Fatalf("unexpected edge %+v", e)
				}
				if n.Config["venue"] != terms[0] || n.Config["symbol"] != terms[1] || n.Config["interval"] != "5m" {
					t.Fatalf("unexpected routing %+v %+v", e, n)
				}
			}
			a := g.Nodes[2].Config
			if a["executionMode"] != "paper" || a["orderType"] != "market" || a["side"] != terms[2] || a["notionalUsd"] != float64(25) {
				t.Fatalf("ambiguous order %v", a)
			}
		})
	}
}
