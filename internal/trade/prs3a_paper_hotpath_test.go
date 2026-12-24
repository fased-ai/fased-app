package trade

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPRS3APaperTickO1ShortCircuitAndBatchedMTM(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	cur := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return cur
	}
	advance := func(d time.Duration) {
		mu.Lock()
		cur = cur.Add(d)
		mu.Unlock()
	}

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         nowFn,
		MarketReader: func(_ context.Context, _, symbol, _ string, _ int) ([]marketdata.Candle, error) {
			px := 100.0
			if symbol == "ETH" {
				px = 2000.0
			}
			return []marketdata.Candle{{Time: nowFn().Unix(), Open: px, High: px, Low: px, Close: px, Volume: 10}}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// 1. With zero open positions and zero plans, both ProcessTick and ProcessAllMids short-circuit in O(1) RAM.
	for i := 0; i < 25; i++ {
		if n, err := svc.ProcessTick(ctx, marketdata.VenueHyperliquid, "SOL", 150.0+float64(i)*0.1, nowFn().Unix()); err != nil || n != 0 {
			t.Fatalf("idle ProcessTick(%d): n=%d err=%v", i, n, err)
		}
	}
	if n, err := svc.ProcessAllMids(ctx, marketdata.VenueHyperliquid, map[string]float64{"BTC": 100000, "ETH": 3000, "SOL": 150}, nowFn().Unix()); err != nil || n != 0 {
		t.Fatalf("idle ProcessAllMids: n=%d err=%v", n, err)
	}
	fast0, slow0, flushes0 := svc.PaperHotPathStats()
	if fast0 != 26 || slow0 != 0 || flushes0 != 0 {
		t.Fatalf("expected 26 O(1) fast short-circuits and 0 slow evals, got fast=%d slow=%d flushes=%d", fast0, slow0, flushes0)
	}

	// 2. Open a 5x LONG paper position on BTC @ $100 with SL=$90, TP=$120.
	_, err = svc.SubmitOrder(ctx, OrderRequest{
		Venue:       marketdata.VenueHyperliquid,
		Symbol:      "BTC",
		Side:        SideBuy,
		Mode:        ModeManual,
		Strategy:    StrategyMarket,
		Quantity:    10,
		Leverage:    5,
		MarginMode:  "isolated",
		StopPrice:   90,
		TargetPrice: 120,
	})
	if err != nil {
		t.Fatalf("SubmitOrder BTC long: %v", err)
	}

	// 3. Unwatched symbol ticks & safe in-band BTC ticks within <1.5s must hit fast path with 0 slow evals and 0 DB flushes yet.
	for i := 0; i < 10; i++ {
		if _, err := svc.ProcessTick(ctx, marketdata.VenueHyperliquid, "DOGE", 0.20, nowFn().Unix()); err != nil {
			t.Fatalf("unwatched DOGE tick: %v", err)
		}
		if _, err := svc.ProcessTick(ctx, marketdata.VenueHyperliquid, "BTC", 101.0+float64(i)*0.5, nowFn().Unix()); err != nil {
			t.Fatalf("in-band BTC tick: %v", err)
		}
	}
	fast1, slow1, flushes1 := svc.PaperHotPathStats()
	if slow1 != 0 {
		t.Fatalf("expected 0 slow path evals for unwatched + in-band ticks, got %d", slow1)
	}
	if fast1 < fast0+20 {
		t.Fatalf("expected >=20 additional fast hits, got fast0=%d fast1=%d", fast0, fast1)
	}
	if flushes1 != 0 {
		t.Fatalf("expected 0 MTM batch flushes before flush interval elapsed, got %d", flushes1)
	}

	// 4. Advancing clock >= 2s triggers ONE single batched MTM SQLite flush on the next in-band tick.
	advance(2 * time.Second)
	if _, err := svc.ProcessTick(ctx, marketdata.VenueHyperliquid, "BTC", 108.0, nowFn().Unix()); err != nil {
		t.Fatalf("post-interval BTC tick: %v", err)
	}
	_, slow2, flushes2 := svc.PaperHotPathStats()
	if slow2 != 0 || flushes2 != 1 {
		t.Fatalf("expected 1 batched MTM flush and 0 slow evals, got slow=%d flushes=%d", slow2, flushes2)
	}

	// 5. Immediate dirty-mark flush on read: tick to 109.5 inside flush window, then GetSnapshot sees exact 109.5 mark!
	if _, err := svc.ProcessTick(ctx, marketdata.VenueHyperliquid, "BTC", 109.5, nowFn().Unix()); err != nil {
		t.Fatalf("BTC tick 109.5: %v", err)
	}
	snap, err := svc.GetSnapshot(ctx)
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	if len(snap.PaperPositions) != 1 || snap.PaperPositions[0].MarkPrice != 109.5 {
		t.Fatalf("expected flushed mark price 109.5 in snapshot, got %+v", snap.PaperPositions)
	}

	// 6. Crossing Take Profit ($120) immediately breaks out of fast path and closes the position.
	n, err := svc.ProcessTick(ctx, marketdata.VenueHyperliquid, "BTC", 121.0, nowFn().Unix())
	if err != nil || n == 0 {
		t.Fatalf("expected TP crossing to execute slow path, got n=%d err=%v", n, err)
	}
	_, slow3, _ := svc.PaperHotPathStats()
	if slow3 == 0 {
		t.Fatalf("expected slowPath counter to increment on TP cross")
	}
	openAfter, err := svc.ListPaperPositions(ctx, "open", 10)
	if err != nil {
		t.Fatalf("ListPaperPositions: %v", err)
	}
	if len(openAfter) != 0 {
		t.Fatalf("expected 0 open positions after TP cross, got %d", len(openAfter))
	}
}

func TestPRS3APaperAllMidsLimitTriggerAndCrossLiquidation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return []marketdata.Candle{{Time: now.Unix(), Open: 100, High: 100, Low: 100, Close: 100, Volume: 10}}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// Resting limit buy at $95 should short-circuit at $98 and fill immediately on ProcessAllMids at $94.
	plan, err := svc.SubmitOrder(ctx, OrderRequest{
		Venue:      marketdata.VenueHyperliquid,
		Symbol:     "SOL",
		Side:       SideBuy,
		Mode:       ModeManual,
		Strategy:   StrategyLimit,
		Quantity:   5,
		EntryPrice: 95,
	})
	if err != nil || plan.Status != StatusActive {
		t.Fatalf("SubmitOrder limit: status=%s err=%v", plan.Status, err)
	}

	if n, err := svc.ProcessAllMids(ctx, marketdata.VenueHyperliquid, map[string]float64{"SOL": 98.0}, now.Unix()); err != nil || n != 0 {
		t.Fatalf("above-limit ProcessAllMids: n=%d err=%v", n, err)
	}
	_, slowBefore, _ := svc.PaperHotPathStats()
	if slowBefore != 0 {
		t.Fatalf("expected 0 slow evals while limit not crossed, got %d", slowBefore)
	}

	if n, err := svc.ProcessAllMids(ctx, marketdata.VenueHyperliquid, map[string]float64{"SOL": 94.0}, now.Unix()); err != nil || n == 0 {
		t.Fatalf("crossed-limit ProcessAllMids: n=%d err=%v", n, err)
	}
	openPos, err := svc.ListPaperPositions(ctx, "open", 10)
	if err != nil || len(openPos) != 1 || openPos[0].Symbol != "SOL" {
		t.Fatalf("expected filled SOL paper position after allMids cross, got %+v err=%v", openPos, err)
	}
}

func TestEvaluatorPaperTargetsCanceled(t *testing.T) {
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if targets, err := svc.ActivePaperFeedTargets(ctx); targets != nil || err == nil {
		t.Fatal("cancellation reported as successful empty targets")
	}
	if targets, err := svc.ActivePaperFeedTargets(t.Context()); err != nil || len(targets) != 0 {
		t.Fatalf("retry %v %v", targets, err)
	}
}

func TestEvaluatorActivePlanRecovery(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	for i := 0; i < 201; i++ {
		id := fmt.Sprintf("P%03d", i)
		if err := s.store.savePlan(ctx, OrderPlan{ID: id, Symbol: id, Venue: marketdata.VenueLighter, Status: StatusActive, Simulated: true, UpdatedAt: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if targets, err := reopened.ActivePaperFeedTargets(ctx); err != nil || len(targets) != 201 {
		t.Errorf("restored %d targets, err %v", len(targets), err)
	}
	if _, _, plans, err := reopened.readEvalSnapshot(ctx); err != nil || len(plans) != 201 {
		t.Errorf("restored %d active plans, err %v", len(plans), err)
	}
	if plans, err := reopened.store.listPlans(ctx, StatusActive, 200); err != nil || len(plans) != 200 {
		t.Fatal("history page changed")
	}
}
