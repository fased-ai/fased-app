package core

import (
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestPR5A3WorkflowRefPriceFailClosedNo100USDAndRealCalendarBlackout(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := fixtureStore(t)
	s.providerFixture = false
	s.marketDataTransport = pr5a2RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return pr5a2JSONResponse(http.StatusBadGateway, `{"error":"upstream down"}`), nil
	})

	// 1. Live mode with unavailable candle feed: twap_order, dca_buy, grid_ladder (without bounds),
	//    and trade_order MUST fail closed instead of sizing with hardcoded $100 reference price!
	checkFailClosed := func(subtype string, cfg map[string]any) {
		t.Helper()
		tsk := tasks.Task{
			ID:           "tsk_pr5a3_" + subtype,
			Name:         "No $100 Fallback " + subtype,
			GoalDomain:   tasks.GoalTrading,
			ScheduleKind: tasks.ScheduleInterval,
			ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300},
			ExecMode:     tasks.ExecStandalone,
			ExecutionBinding: tasks.ExecutionBinding{
				Venue:  "hyperliquid",
				Symbol: "BTC",
			},
			WorkflowGraph: &tasks.WorkflowGraph{
				Version: 1,
				Nodes: []tasks.WorkflowNode{
					{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Tick", X: 40, Y: 60},
					{ID: "a1", Kind: tasks.NodeKindAction, Subtype: subtype, Label: subtype, X: 260, Y: 60, Config: cfg},
				},
				Edges: []tasks.WorkflowEdge{
					{ID: "e1", Source: "t1", Target: "a1", Condition: tasks.EdgeAlways},
				},
			},
		}
		out, err := s.executeTaskWorkflowGraph(ctx, tsk, tasks.RunInput{TriggerSource: "manual"})
		if err == nil || out.Status != "failed" || !strings.Contains(err.Error(), "missing reference price") {
			t.Fatalf("%s expected fail-closed missing reference price error, got out=%+v err=%v", subtype, out, err)
		}
	}

	checkFailClosed("twap_order", map[string]any{"side": "buy", "totalUsd": 600.0, "slices": 6})
	checkFailClosed("dca_buy", map[string]any{"amountUsd": 100.0, "maxOrders": 5})
	checkFailClosed("grid_ladder", map[string]any{"levels": 4, "totalUsd": 500.0})
	checkFailClosed("trade_order", map[string]any{"side": "buy", "notionalUsd": 250.0})

	// 2. Verify Tasks Engine MacroBlackout hook uses real calendar service (fails open when feed is down, never fake CPI blackout).
	md, err := s.marketDataService()
	if err != nil || md == nil {
		t.Fatal(err)
	}
	if blocked, _ := md.ActiveMacroBlackout(ctx, 1440); blocked {
		t.Fatal("expected live ActiveMacroBlackout with failing upstream not to trip fake daily CPI blackout")
	}
}
