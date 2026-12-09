package trade

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPR5A1LiveLimitNotFilledByCandleOHLC(t *testing.T) {
	candle := marketdata.Candle{Time: 1000, Open: 100, High: 105, Low: 90, Close: 99, Volume: 10}
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return []marketdata.Candle{candle}, nil
		},
		LiveExecutor: func(_ context.Context, _ OrderRequest, _ float64) (LiveExecReceipt, error) {
			return LiveExecReceipt{VenueOrderID: "hl-lmt-1", Immediate: false}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	plan, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "BTC",
		Mode:          ModeManual,
		ExecutionMode: ExecutionModeLive,
		AccountID:     "venue:ven_test",
		Strategy:      StrategyLimit,
		Side:          SideBuy,
		Quantity:      0.5,
		EntryPrice:    95,
	})
	if err != nil || plan.Status != StatusActive || plan.Simulated {
		t.Fatalf("expected active live limit plan, got %+v err=%v", plan, err)
	}
	if _, err := svc.EvaluateActive(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.store.getPlan(t.Context(), plan.ID)
	if got.Status != StatusActive || got.FilledQty != 0 {
		t.Fatalf("live StrategyLimit must never self-fill from candle OHLC, got %+v", got)
	}
}

func TestPR5A1StrategyGridAlternatingLevelsNoFlatDump(t *testing.T) {
	curCandle := marketdata.Candle{Time: 1000, Open: 100, High: 101, Low: 99, Close: 100, Volume: 10}
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return []marketdata.Candle{curCandle}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	grid, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:      marketdata.VenueHyperliquid,
		Symbol:     "SOL",
		Mode:       ModeBot,
		Strategy:   StrategyGrid,
		Side:       SideBuy,
		Quantity:   3,
		GridLower:  90,
		GridUpper:  110,
		GridLevels: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Three evaluations at flat price 100 [99, 101] must fill rung 100 ONCE only.
	for i := 0; i < 3; i++ {
		if _, err := svc.EvaluateActive(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	afterFlat, _ := svc.store.getPlan(t.Context(), grid.ID)
	if afterFlat.GridFills != 1 || afterFlat.FilledQty != 1 {
		t.Fatalf("expected 1 grid fill at flat price across 3 evals, got %+v", afterFlat)
	}

	// Dip touches lower rung 90 -> second buy fill.
	curCandle = marketdata.Candle{Time: 1060, Open: 99, High: 100, Low: 89, Close: 91, Volume: 15}
	if _, err := svc.EvaluateActive(t.Context()); err != nil {
		t.Fatal(err)
	}
	afterDip, _ := svc.store.getPlan(t.Context(), grid.ID)
	if afterDip.GridFills != 2 || afterDip.FilledQty != 2 {
		t.Fatalf("expected 2 grid buys after dip to 90, got %+v", afterDip)
	}

	// Rally back across rung 100 (re-armed as Sell after rung 90 filled) or 110 -> sells reduce-only with profit and completes 3/3.
	curCandle = marketdata.Candle{Time: 1120, Open: 91, High: 112, Low: 91, Close: 111, Volume: 20}
	if _, err := svc.EvaluateActive(t.Context()); err != nil {
		t.Fatal(err)
	}
	doneGrid, _ := svc.store.getPlan(t.Context(), grid.ID)
	if doneGrid.GridFills != 3 || doneGrid.Status != StatusCompleted || doneGrid.RealizedPnLUSD <= 0 {
		t.Fatalf("expected completed grid with positive realized PnL on alternating sell rung, got %+v", doneGrid)
	}
}

func TestPR5A1MidFlightKillAndMultiLegCancel(t *testing.T) {
	var (
		mu        sync.Mutex
		cancelled []string
		svc       *Service
	)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return time.Unix(1796000000, 0) },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return makeTestCandles(100, []float64{100, 100}), nil
		},
		LiveExecutor: func(ctx context.Context, req OrderRequest, _ float64) (LiveExecReceipt, error) {
			if req.AgentNote == "flip-kill" {
				_, _ = svc.SetKillSwitch(ctx, true, "panic mid-flight", "owner")
			}
			return LiveExecReceipt{VenueOrderID: "oid-" + req.Symbol, Immediate: false}, nil
		},
		LiveCanceler: func(_ context.Context, plan OrderPlan) error {
			mu.Lock()
			cancelled = append(cancelled, plan.VenueOrderID)
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	// 1. Mid-flight kill switch flips during LiveExecutor -> commitSubmittedOrder cancels orphan order.
	killedPlan, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "BTC",
		Mode:          ModeManual,
		ExecutionMode: ExecutionModeLive,
		AccountID:     "venue:ven_test",
		Strategy:      StrategyLimit,
		Side:          SideBuy,
		Quantity:      0.1,
		EntryPrice:    95,
		AgentNote:     "flip-kill",
	})
	if err != nil || killedPlan.Status != StatusKilled {
		t.Fatalf("expected StatusKilled on mid-flight kill switch, got %+v err=%v", killedPlan, err)
	}
	mu.Lock()
	gotMid := append([]string(nil), cancelled...)
	cancelled = nil
	mu.Unlock()
	if len(gotMid) != 1 || gotMid[0] != "oid-BTC" {
		t.Fatalf("expected LiveCanceler invoked for mid-flight orphan oid-BTC, got %+v", gotMid)
	}

	// 2. Unkill, create multi-leg plan with 2 distinct VenueOrderIDs, then kill -> cancels BOTH.
	if _, err := svc.SetKillSwitch(t.Context(), false, "reset", "owner"); err != nil {
		t.Fatal(err)
	}
	multi, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "ETH",
		Mode:          ModeManual,
		ExecutionMode: ExecutionModeLive,
		AccountID:     "venue:ven_test",
		Strategy:      StrategyLimit,
		Side:          SideBuy,
		Quantity:      1,
		EntryPrice:    95,
	})
	if err != nil {
		t.Fatal(err)
	}
	recordVenueOrderID(&multi, "oid-ETH-leg2")
	if err := svc.store.savePlan(t.Context(), multi); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetKillSwitch(t.Context(), true, "kill all legs", "owner"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotMulti := append([]string(nil), cancelled...)
	mu.Unlock()
	if len(gotMulti) != 2 {
		t.Fatalf("expected 2 legs cancelled by SetKillSwitch, got %+v", gotMulti)
	}
}
