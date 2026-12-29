package workflows

import (
	"context"
	"errors"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"testing"
)

func TestWorkflowWalletScope(t *testing.T) {
	stop := errors.New("checked")
	var got trade.OrderRequest
	s := Runtime{Trade: func() (*trade.Service, error) { return nil, nil }, Review: func(_ context.Context, r trade.OrderRequest) (string, error) { got = r; return "", stop }}
	task := tasks.Task{ID: "task", ApprovalPolicy: tasks.ApprovalAuto, ExecutionBinding: tasks.ExecutionBinding{AccountID: "venue:one", Venue: "hyperliquid", Symbol: "BTC", Cluster: "testnet"}}
	task.Constraints.MaxSpendUSD = 100
	q := trade.OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Quantity: 2, EntryPrice: 50}
	_, _, _, err := s.RouteOrder(t.Context(), task, "run", "node", q)
	if !errors.Is(err, stop) || got.ExpectedNetwork != "testnet" || got.BotID != "task" || got.Quantity != 2 {
		t.Error("missing reviewed binding", err)
	}
	for _, change := range []func(*trade.OrderRequest){func(r *trade.OrderRequest) { r.Symbol = "ETH" }, func(r *trade.OrderRequest) { r.EntryPrice = 51 }, func(r *trade.OrderRequest) { r.AgentID = "agent" }, func(r *trade.OrderRequest) { r.ExpectedNetwork = "mainnet" }, func(r *trade.OrderRequest) { r.BotID = "other" }} {
		r := q
		change(&r)
		_, _, _, err = s.RouteOrder(t.Context(), task, "run", "node", r)
		if err == nil || errors.Is(err, stop) {
			t.Error("unreviewed request reached account check")
		}
	}
	_, _, _, err = s.RouteOrder(withMacroSizeScale(t.Context(), 0.5), task, "run", "node", q)
	if err == nil || errors.Is(err, stop) {
		t.Error("live request silently resized")
	}
}
func TestWorkflowWalletSweepLimit(t *testing.T) {
	task := tasks.Task{ID: "t", GoalDomain: tasks.GoalPortfolio, ApprovalPolicy: tasks.ApprovalAuto, ExecutionBinding: tasks.ExecutionBinding{WalletHandle: "@wallet:a"}}
	task.Constraints.MaxSpendLamports = 9
	reached := errors.New("grant check")
	r := Runtime{Killed: func(context.Context) bool { return false }, PlanSweep: func(context.Context, string) (custody.SweepPlan, error) {
		return custody.SweepPlan{WalletID: "a", Enabled: true, Eligible: true, Destination: "vault", SweepLamports: 10}, nil
	}, Tasks: func() (*tasks.Engine, error) { return nil, reached }}
	_, err := r.Sweep(t.Context(), "a", task)
	if err == nil || errors.Is(err, reached) {
		t.Fatal("sweep beyond reviewed limit reached dispatch")
	}
}

// 400/11 rounds up when multiplied back. Exact prices must keep their quantity.
func TestWorkflowQuantityWithinApproval(t *testing.T) {
	for _, price := range []float64{11, 25, 12345.67} {
		q := boundedQuantity(400, price)
		if q*price > 400 || q <= 0 || price == 25 && q != 16 {
			t.Fatalf("quantity %v at price %v", q, price)
		}
	}
}

func TestEvidenceOrderCannotSkipReview(t *testing.T) {
	for _, venue := range []string{"hyperliquid", "lighter"} {
		task := tasks.Task{ID: "trade", GoalDomain: tasks.GoalTrading, ApprovalPolicy: tasks.ApprovalAuto, ScheduleKind: tasks.ScheduleOnce, ExecMode: tasks.ExecStandalone, ExecutionBinding: tasks.ExecutionBinding{AccountID: "venue:one", Venue: venue, Symbol: "BTC", Cluster: "testnet"}, Constraints: tasks.TaskConstraints{MaxRuns: 1, MaxSpendUSD: 15, DailyLossCapUSD: 25}, WorkflowGraph: &tasks.WorkflowGraph{Nodes: []tasks.WorkflowNode{{ID: "action", Kind: tasks.NodeKindAction, Subtype: "trade_order", Config: map[string]any{"evidenceTask": "research", "side": "buy", "orderType": "limit", "entryPrice": 45500.0, "notionalUsd": 13.65}}}}}
		r := Runtime{Trade: func() (*trade.Service, error) { return nil, nil }, Review: func(context.Context, trade.OrderRequest) (string, error) {
			t.Error("unreviewed evidence reached order route", venue)
			return "", errors.New("stop")
		}}
		q := trade.OrderRequest{Venue: venue, Symbol: "BTC", Quantity: 0.0003, EntryPrice: 45500, Side: trade.SideBuy, Strategy: trade.StrategyLimit}
		if _, _, _, err := r.RouteOrder(t.Context(), task, "run", "action", q); err == nil {
			t.Fatal("accepted automatic routing")
		}
		task.ApprovalPolicy = tasks.ApprovalSemiAuto
		q.AccountID, q.ExecutionMode = "venue:one", trade.ExecutionModeLive
		if id, err := evidenceSource(task, "action", q); err != nil || id != "research" {
			t.Fatal(id, err)
		}
		for _, bad := range []string{"mainnet", ""} {
			task.ExecutionBinding.Cluster = bad
			if _, err := evidenceSource(task, "action", q); err == nil {
				t.Error("accepted", bad)
			}
		}
		sig := trade.PaperSignal{Direction: "positive", Confidence: 0.8, Symbol: "BTC", Venue: venue + "_testnet", Citations: []trade.PaperCitation{{Source: "FasedScript"}}}
		if matchEvidence(sig, q) != nil {
			t.Error("matching result blocked")
		}
		for _, change := range []func(*trade.PaperSignal){func(v *trade.PaperSignal) { v.Venue = venue }, func(v *trade.PaperSignal) { v.Symbol = "ETH" }, func(v *trade.PaperSignal) { v.Confidence = 0.59 }, func(v *trade.PaperSignal) { v.Direction = "negative" }, func(v *trade.PaperSignal) { v.Citations = nil }} {
			bad := sig
			change(&bad)
			if matchEvidence(bad, q) == nil {
				t.Error("mismatched evidence")
			}
		}

	}
}
