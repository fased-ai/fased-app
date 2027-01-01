package trade

import (
	"context"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPR6BChaseLimitPaperRepriceAndMakerFill(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	curPx := 100.0
	var bidPx, askPx float64 = 99.9, 100.1

	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return []marketdata.Candle{{Time: now.Unix(), Open: curPx, High: curPx, Low: curPx, Close: curPx}}, nil
		},
		BookReader: func(_ context.Context, _, _ string) (float64, float64, bool) {
			return bidPx, askPx, true
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// Buy chase_limit with 10 bps offset inside bestBid (99.9) and hard cap at 101.0.
	plan, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:          marketdata.VenueHyperliquid,
		Symbol:         "SOL",
		Strategy:       StrategyChaseLimit,
		Side:           SideBuy,
		Quantity:       5,
		ChaseOffsetBps: 10,
		ChaseMaxPrice:  101.0,
		Leverage:       5,
	})
	if err != nil {
		t.Fatalf("SubmitOrder chase_limit: %v", err)
	}
	if plan.Status != StatusActive || plan.TimeInForce != "alo" {
		t.Fatalf("expected active Alo chase plan, got %+v", plan)
	}
	wantInit := 99.9 * (1 - 0.001)
	if math.Abs(plan.EntryPrice-wantInit) > 1e-6 {
		t.Fatalf("expected initial chase price %.6f, got %.6f", wantInit, plan.EntryPrice)
	}

	bidPx, askPx = 101, 100
	now = now.Add(4 * time.Second)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "SOL", 105, now.Unix()); err != nil {
		t.Fatal(err)
	}
	if p, err := svc.store.getPlan(t.Context(), plan.ID); err != nil || p.ChaseReprices != 0 || p.EntryPrice != plan.EntryPrice {
		t.Fatalf("crossed book repriced Paper: %v %v", p.EntryPrice, err)
	}
	bidPx, askPx = 104.9, 105.1
	// Price rallies to 105 -> chase price must reprice upward but NEVER exceed ChaseMaxPrice (101.0).
	now = now.Add(5 * time.Second)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "SOL", 105.0, now.Unix()); err != nil {
		t.Fatalf("ProcessTick rally: %v", err)
	}
	snap, err := svc.GetSnapshot(t.Context())
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	if snap.Plans[0].Status != StatusActive || math.Abs(snap.Plans[0].EntryPrice-101.0) > 1e-6 || snap.Plans[0].ChaseReprices < 1 {
		t.Fatalf("expected chase plan repriced and clamped at cap 101.0, got %+v", snap.Plans[0])
	}

	bidPx, askPx = 100.7, 100.9
	// Pullback to 100.8 crosses resting maker bid at 101.0 -> fills as Maker!
	now = now.Add(5 * time.Second)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "SOL", 100.8, now.Unix()); err != nil {
		t.Fatalf("ProcessTick fill: %v", err)
	}
	snap, err = svc.GetSnapshot(t.Context())
	if err != nil {
		t.Fatalf("GetSnapshot after fill: %v", err)
	}
	if snap.Plans[0].Status != StatusFilled || math.Abs(snap.Plans[0].AvgFillPrice-101.0) > 1e-6 {
		t.Fatalf("expected chase_limit filled @ 101.0, got %+v", snap.Plans[0])
	}
	if len(snap.PaperFills) == 0 || snap.PaperFills[0].Liquidity != "maker" {
		t.Fatalf("expected maker liquidity on chase_limit fill, got %+v", snap.PaperFills)
	}
}

func TestPR6BIcebergPaperClipSequencing(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	curPx := 105.0

	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return []marketdata.Candle{{Time: now.Unix(), Open: curPx, High: curPx, Low: curPx, Close: curPx}}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	plan, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:      marketdata.VenueHyperliquid,
		Symbol:     "ETH",
		Strategy:   StrategyIceberg,
		Side:       SideBuy,
		Quantity:   6,
		EntryPrice: 100,
		ClipSize:   2,
		Leverage:   5,
	})
	if err != nil {
		t.Fatalf("SubmitOrder iceberg: %v", err)
	}
	if plan.Status != StatusActive || plan.Slices != 3 || math.Abs(plan.ActiveClipQty-2) > 1e-6 {
		t.Fatalf("unexpected initial iceberg plan: %+v", plan)
	}

	// Each tick at 99.5 fills 1 visible clip (2 ETH) until all 3 clips (6 ETH) complete.
	for clip := 1; clip <= 3; clip++ {
		now = now.Add(3 * time.Second)
		if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "ETH", 99.5, now.Unix()); err != nil {
			t.Fatalf("ProcessTick clip %d: %v", clip, err)
		}
		snap, err := svc.GetSnapshot(t.Context())
		if err != nil {
			t.Fatalf("GetSnapshot clip %d: %v", clip, err)
		}
		got := snap.Plans[0]
		if got.ClipsFilled != clip || math.Abs(got.FilledQty-float64(clip*2)) > 1e-6 {
			t.Fatalf("clip %d mismatch: %+v", clip, got)
		}
		if clip < 3 && got.Status != StatusActive {
			t.Fatalf("expected active after clip %d, got %s", clip, got.Status)
		}
		if clip == 3 && got.Status != StatusCompleted {
			t.Fatalf("expected completed after final clip, got %s", got.Status)
		}
	}
}

func TestPR6BMultiTPAutoBreakevenAndTrailingStopPaper(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	curPx := 100.0
	var mu sync.Mutex
	var notes []TradeNotification

	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return []marketdata.Candle{{Time: now.Unix(), Open: curPx, High: curPx, Low: curPx, Close: curPx}}, nil
		},
		OnTradeNotification: func(_ context.Context, n TradeNotification) {
			mu.Lock()
			notes = append(notes, n)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// Zero slippage so entry price is exactly 100.0 for deterministic breakeven math.
	zero := 0.0
	if _, err := svc.UpdatePaperAccount(t.Context(), PaperAccountUpdate{SlippageBps: &zero}); err != nil {
		t.Fatalf("UpdatePaperAccount: %v", err)
	}

	// 1. Open Long 10 SOL @ 100 with Multi-TP (40% @ 110, 60% @ 125) + SL @ 95 + Auto-Breakeven on TP1.
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:          marketdata.VenueHyperliquid,
		Symbol:         "SOL",
		Strategy:       StrategyMarket,
		Side:           SideBuy,
		Quantity:       10,
		StopPrice:      95,
		TakeProfitLegs: []TakeProfitLeg{{Price: 125, SizePct: 60}, {Price: 110, SizePct: 40}}, // intentionally unsorted
		BreakevenOnTP1: true,
		Leverage:       5,
	}); err != nil {
		t.Fatalf("SubmitOrder multi-TP: %v", err)
	}

	// Tick to 110 -> TP1 (40% = 4 SOL) fills, 6 SOL remains open, SL automatically moves 95 -> 100!
	now = now.Add(5 * time.Second)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "SOL", 110.0, now.Unix()); err != nil {
		t.Fatalf("ProcessTick TP1: %v", err)
	}
	openPos, err := svc.ListPaperPositions(t.Context(), "open", 10)
	if err != nil || len(openPos) != 1 {
		t.Fatalf("expected 1 open position after TP1, got %+v err=%v", openPos, err)
	}
	if math.Abs(openPos[0].Quantity-6.0) > 1e-6 {
		t.Fatalf("expected 6.0 SOL remaining after 40%% TP1, got %.6f", openPos[0].Quantity)
	}
	if !openPos[0].BreakevenMoved || math.Abs(openPos[0].StopPrice-100.0) > 1e-6 {
		t.Fatalf("expected SL auto-moved to breakeven 100.0, got stop=%.4f moved=%v", openPos[0].StopPrice, openPos[0].BreakevenMoved)
	}

	// Pullback to 99.9 hits breakeven SL @ 100 -> remaining 6 SOL exits flat at breakeven!
	now = now.Add(5 * time.Second)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "SOL", 99.9, now.Unix()); err != nil {
		t.Fatalf("ProcessTick breakeven stop: %v", err)
	}
	openPos, err = svc.ListPaperPositions(t.Context(), "open", 10)
	if err != nil || len(openPos) != 0 {
		t.Fatalf("expected position flat after breakeven stop, got %+v err=%v", openPos, err)
	}
	mu.Lock()
	foundBENote := false
	for _, n := range notes {
		if strings.Contains(n.Title, "Auto-breakeven") {
			foundBENote = true
			break
		}
	}
	mu.Unlock()
	if !foundBENote {
		t.Fatalf("expected Auto-breakeven notification, got %+v", notes)
	}

	// 2. Open Long 5 ETH @ 100 with attached 5% Trailing Stop -> rally to 120 moves stop to 114 -> pullback to 113.9 closes!
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:        marketdata.VenueHyperliquid,
		Symbol:       "ETH",
		Strategy:     StrategyMarket,
		Side:         SideBuy,
		Quantity:     5,
		TrailPercent: 5.0,
		Leverage:     5,
	}); err != nil {
		t.Fatalf("SubmitOrder trailing stop: %v", err)
	}
	now = now.Add(5 * time.Second)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "ETH", 120.0, now.Unix()); err != nil {
		t.Fatalf("ProcessTick rally 120: %v", err)
	}
	openPos, err = svc.ListPaperPositions(t.Context(), "open", 10)
	if err != nil || len(openPos) != 1 {
		t.Fatalf("expected 1 open ETH position at rally peak, got %+v", openPos)
	}
	if math.Abs(openPos[0].StopPrice-114.0) > 1e-6 || math.Abs(openPos[0].TrailPeakPrice-120.0) > 1e-6 {
		t.Fatalf("expected trailing stop ratcheted to 114.0 (peak 120.0), got stop=%.4f peak=%.4f", openPos[0].StopPrice, openPos[0].TrailPeakPrice)
	}
	now = now.Add(5 * time.Second)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "ETH", 113.9, now.Unix()); err != nil {
		t.Fatalf("ProcessTick trail hit: %v", err)
	}
	openPos, err = svc.ListPaperPositions(t.Context(), "open", 10)
	if err != nil || len(openPos) != 0 {
		t.Fatalf("expected ETH position closed on trailing stop, got %+v", openPos)
	}
}

func TestPR6BLiveChaseLimitIcebergAndAutoBreakeven(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	var bid, ask float64 = 100.0, 100.2
	bookOK := true
	var mu sync.Mutex
	var execCalls []OrderRequest
	var modCalls []struct {
		oid   string
		price float64
		qty   float64
		tpsl  string
	}
	nextOID := 1000

	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return []marketdata.Candle{{Time: now.Unix(), Open: bid, High: ask, Low: bid, Close: (bid + ask) / 2}}, nil
		},
		BookReader: func(_ context.Context, _, _ string) (float64, float64, bool) {
			return bid, ask, bookOK
		},
		FastLaneReader: func() *FastLaneTelemetry {
			return &FastLaneTelemetry{Enabled: true, Connected: true, LastTransport: "ws", LastLatencyMs: 42, WSRequests: 3}
		},
		LiveExecutor: func(_ context.Context, req OrderRequest, refPrice float64) (LiveExecReceipt, error) {
			mu.Lock()
			execCalls = append(execCalls, req)
			nextOID++
			oid := nextOID
			mu.Unlock()
			if len(req.TakeProfitLegs) > 0 {
				return LiveExecReceipt{
					ExecutionNetwork: "mainnet",
					VenueOrderID:     "5000",
					TPOrderIDs:       []string{"5001", "5002"},
					StopOrderID:      "5003",
					FilledPrice:      refPrice,
					Immediate:        true,
					ExchangeManaged:  true,
					ExecTransport:    "ws",
					ExecLatencyMs:    38,
				}, nil
			}
			return LiveExecReceipt{
				ExecutionNetwork: "mainnet",
				VenueOrderID:     string(rune('0')) + "9" + strings.Repeat("1", oid-1000),
				FilledPrice:      refPrice,
				Immediate:        false,
				ExecTransport:    "ws",
				ExecLatencyMs:    41,
			}, nil
		},
		LiveModifier: func(_ context.Context, plan OrderPlan, newPrice, newQty float64) (LiveExecReceipt, error) {
			mu.Lock()
			modCalls = append(modCalls, struct {
				oid   string
				price float64
				qty   float64
				tpsl  string
			}{oid: plan.VenueOrderID, price: newPrice, qty: newQty, tpsl: plan.TPSL})
			mu.Unlock()
			return LiveExecReceipt{
				ExecutionNetwork: "mainnet",
				VenueOrderID:     plan.VenueOrderID + "-m",
				FilledPrice:      newPrice,
				ExecTransport:    "ws",
				ExecLatencyMs:    35,
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// 1. Live Chase Limit submits Alo order and reprices via LiveModifier when BBO moves > 5 bps.
	chasePlan, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:          marketdata.VenueHyperliquid,
		Symbol:         "SOL",
		AccountID:      "venue:hl_1",
		ExecutionMode:  ExecutionModeLive,
		Strategy:       StrategyChaseLimit,
		Side:           SideBuy,
		Quantity:       2,
		ChaseOffsetBps: 5,
	})
	if err != nil {
		t.Fatalf("live chase_limit submit: %v", err)
	}
	if chasePlan.Status != StatusActive || chasePlan.ExecTransport != "ws" {
		t.Fatalf("unexpected live chase plan: %+v", chasePlan)
	}
	bookOK = false
	bid, ask = 101, 101.2
	now = now.Add(5 * time.Second)
	if _, err := svc.EvaluateActive(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(modCalls) != 0 {
		t.Fatal("unavailable book reached live modifier")
	}
	bookOK = true
	bid, ask = 102.0, 102.2
	now = now.Add(5 * time.Second)
	if _, err := svc.EvaluateActive(t.Context()); err != nil {
		t.Fatalf("EvaluateActive chase reprice: %v", err)
	}
	mu.Lock()
	if len(modCalls) != 1 || modCalls[0].price <= chasePlan.EntryPrice {
		t.Fatalf("expected live chase modify upward, got %+v", modCalls)
	}
	mu.Unlock()

	latest, err := svc.store.getPlan(t.Context(), chasePlan.ID)
	if err != nil || latest.ReplacedOrderIDs[chasePlan.VenueOrderID] != latest.VenueOrderID || len(uniquePlanVenueOrderIDs(latest)) != 1 {
		t.Fatalf("chase replacement left stale order active: %v %v", latest.VenueOrderIDs, err)
	}

	// 2. Live Iceberg submits Clip 1 (1 ETH), advances when Clip 1 fills via MarkVenueOrderTerminal, and submits Clip 2!
	icePlan, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "ETH",
		AccountID:     "venue:hl_1",
		ExecutionMode: ExecutionModeLive,
		Strategy:      StrategyIceberg,
		Side:          SideBuy,
		Quantity:      2,
		EntryPrice:    100,
		ClipSize:      1,
	})
	if err != nil {
		t.Fatalf("live iceberg submit: %v", err)
	}
	if n := svc.MarkVenueOrderTerminal(t.Context(), icePlan.VenueOrderRef(icePlan.VenueOrderID), StatusFilled); n != 1 {
		t.Fatalf("expected iceberg clip 1 reconciled, got %d", n)
	}
	now = now.Add(5 * time.Second)
	if _, err := svc.EvaluateActive(t.Context()); err != nil {
		t.Fatalf("EvaluateActive iceberg clip 2: %v", err)
	}
	mu.Lock()
	iceCount := 0
	for _, c := range execCalls {
		if c.Symbol == "ETH" && c.Quantity == 1 {
			iceCount++
		}
	}
	mu.Unlock()
	if iceCount != 2 {
		t.Fatalf("expected 2 live iceberg clip submissions of qty=1, got %d", iceCount)
	}

	// 3. Live Multi-TP + Auto-Breakeven: filling TP1 ("5001") automatically modifies SL ("5003") to entry price!
	mtPlan, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:          marketdata.VenueHyperliquid,
		Symbol:         "BTC",
		AccountID:      "venue:hl_1",
		ExecutionMode:  ExecutionModeLive,
		Strategy:       StrategyMarket,
		Side:           SideBuy,
		Quantity:       0.1,
		StopPrice:      95,
		TakeProfitLegs: []TakeProfitLeg{{Price: 110, SizePct: 50}, {Price: 120, SizePct: 50}},
		BreakevenOnTP1: true,
	})
	if err != nil {
		t.Fatalf("live multi-TP submit: %v", err)
	}
	if mtPlan.Status != StatusActive || mtPlan.StopOrderID != "5003" {
		t.Fatalf("expected active breakeven watch plan, got %+v", mtPlan)
	}
	if n := svc.MarkVenueOrderTerminal(t.Context(), mtPlan.VenueOrderRef("5001"), StatusFilled); n != 1 {
		t.Fatalf("expected TP1 fill reconciled, got %d", n)
	}
	mu.Lock()
	foundSLMove := false
	for _, m := range modCalls {
		if m.oid == "5003" && m.tpsl == "sl" && math.Abs(m.price-mtPlan.EntryPrice) < 1e-6 && math.Abs(m.qty-0.05) < 1e-6 {
			foundSLMove = true
		}
	}
	mu.Unlock()
	if !foundSLMove {
		t.Fatalf("expected LiveModifier to move SL 5003 to entry %.4f with remaining qty 0.05, got %+v", mtPlan.EntryPrice, modCalls)
	}

	// Verify FastLane telemetry surfaces in GetSnapshot.
	snap, err := svc.GetSnapshot(t.Context())
	if err != nil || snap.FastLane == nil || !snap.FastLane.Enabled || snap.FastLane.LastTransport != "ws" || snap.FastLane.LastLatencyMs != 42 {
		t.Fatalf("unexpected FastLane snapshot: %+v err=%v", snap.FastLane, err)
	}
}

func TestChaseRejectsInvalidBookBeforeDispatch(t *testing.T) {
	for _, mode := range []string{ExecutionModePaper, ExecutionModeLive} {
		for _, tc := range []struct {
			name     string
			bid, ask float64
			ok       bool
		}{{"offline", 0, 0, false}, {"crossed", 101, 100, true}, {"locked", 100, 100, true}, {"empty", 100, 0, true}, {"invalid", math.NaN(), 101, true}} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				var dispatched bool
				svc, err := NewService(Config{DataDir: t.TempDir(), BookReader: func(context.Context, string, string) (float64, float64, bool) { return tc.bid, tc.ask, tc.ok }, LiveExecutor: func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
					dispatched = true
					return LiveExecReceipt{}, nil
				}})
				if err != nil {
					t.Fatal(err)
				}
				defer svc.Close()
				_, err = svc.SubmitOrder(t.Context(), OrderRequest{Venue: marketdata.VenueHyperliquid, Symbol: "BTC", AccountID: map[string]string{ExecutionModeLive: "venue:hl_1"}[mode], ExecutionMode: mode, Strategy: StrategyChaseLimit, Side: SideBuy, Quantity: 1, EntryPrice: 100})
				if dispatched || err == nil || !strings.Contains(err.Error(), "book") {
					t.Fatalf("dispatch=%v rejection=%v", dispatched, err)
				}
			})
		}
	}
}
