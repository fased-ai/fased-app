package trade

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPR5B1UnifiedPaperAccountLifecycleAndPersistence(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	markBTC := 100000.0
	var mu sync.Mutex
	closedEvents := make([]string, 0)

	dir := t.TempDir()
	newTestSvc := func() *Service {
		svc, err := NewService(Config{
			DataDir: dir,
			Now:     func() time.Time { return now },
			MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
				return makeTestCandlesAt(now, markBTC, []float64{markBTC, markBTC}), nil
			},
			OnPaperPositionClosed: func(_ context.Context, pos PaperPosition, _ float64, reason string) error {
				mu.Lock()
				closedEvents = append(closedEvents, pos.Symbol+":"+pos.Status+":"+reason)
				mu.Unlock()
				return nil
			},
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		return svc
	}

	svc := newTestSvc()
	defer func() { _ = svc.Close() }()

	// Update paper account config to $50,000, maker 2 bps, taker 5 bps, slippage 5 bps, 5x cross.
	capUSD := 50000.0
	mkBps := 2.0
	tkBps := 5.0
	slBps := 5.0
	defLev := uint32(5)
	defMM := "cross"
	acc, err := svc.UpdatePaperAccount(t.Context(), PaperAccountUpdate{
		InitialCapitalUSD: &capUSD,
		MakerFeeBps:       &mkBps,
		TakerFeeBps:       &tkBps,
		SlippageBps:       &slBps,
		DefaultLeverage:   &defLev,
		DefaultMarginMode: &defMM,
	})
	if err != nil || acc.CashUSD != 50000 || acc.DefaultLeverage != 5 {
		t.Fatalf("UpdatePaperAccount unexpected: %+v err=%v", acc, err)
	}

	// Raise risk policy notional cap so 0.5 BTC ($50k notional) is allowed.
	if _, err := svc.UpdatePolicy(t.Context(), RiskPolicy{
		MaxOrderNotionalUSD: 250000,
		MaxDailyNotionalUSD: 1000000,
		MaxDailyLossUSD:     50000,
		MaxOpenPlans:        25,
	}); err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// 1. Open 0.5 BTC Long @ 10x Isolated -> slippage +5bps -> 100,050, fee ~$25.0125, margin ~$5,002.50.
	openPlan, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:      marketdata.VenueHyperliquid,
		Symbol:     "BTC",
		Strategy:   StrategyMarket,
		Side:       SideBuy,
		Quantity:   0.5,
		Leverage:   10,
		MarginMode: "isolated",
	})
	if err != nil || openPlan.Status != StatusFilled || math.Abs(openPlan.AvgFillPrice-100050) > 1e-6 {
		t.Fatalf("market open unexpected: %+v err=%v", openPlan, err)
	}

	snap, err := svc.GetSnapshot(t.Context())
	if err != nil || snap.PaperAccount == nil || len(snap.PaperPositions) != 1 || len(snap.PaperFills) != 1 {
		t.Fatalf("snapshot after open unexpected: %+v err=%v", snap, err)
	}
	pos := snap.PaperPositions[0]
	if pos.Side != SideBuy || pos.Leverage != 10 || pos.MarginMode != "isolated" || pos.LiquidationPrice <= 0 || pos.LiquidationPrice >= pos.EntryPrice {
		t.Fatalf("open position unexpected: %+v", pos)
	}

	// 2. Restart persistence check: close and reopen SQLite store, then mark higher at $105,000.
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	svc = newTestSvc()
	defer func() { _ = svc.Close() }()

	markBTC = 105000.0
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "BTC", markBTC, now.Unix()); err != nil {
		t.Fatalf("ProcessTick: %v", err)
	}
	snap2, err := svc.GetSnapshot(t.Context())
	if err != nil || len(snap2.PaperPositions) != 1 {
		t.Fatalf("snapshot after reopen unexpected: %+v err=%v", snap2, err)
	}
	pos2 := snap2.PaperPositions[0]
	if pos2.MarkPrice != 105000 || pos2.UnrealizedPnLUSD <= 2400 {
		t.Fatalf("expected positive uPnL after $5k BTC move, got %+v", pos2)
	}
	if snap2.PaperAccount.EquityUSD <= 52000 {
		t.Fatalf("expected equity > $52,000, got %+v", snap2.PaperAccount)
	}

	// 3. Reduce-only limit partial close (0.2 BTC @ 106,000 maker).
	limClose, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:       marketdata.VenueHyperliquid,
		Symbol:      "BTC",
		Strategy:    StrategyLimit,
		Side:        SideSell,
		Quantity:    0.2,
		EntryPrice:  106000,
		ReduceOnly:  true,
		TimeInForce: "Gtc",
	})
	if err != nil || limClose.Status != StatusActive {
		t.Fatalf("limit close submit failed: %+v err=%v", limClose, err)
	}
	now = now.Add(time.Minute)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "BTC", 106000, now.Unix()); err != nil {
		t.Fatalf("ProcessTick partial close: %v", err)
	}
	snap3, _ := svc.GetSnapshot(t.Context())
	if len(snap3.PaperPositions) != 1 || math.Abs(snap3.PaperPositions[0].Quantity-0.3) > 1e-6 || snap3.PaperAccount.RealizedPnLUSD <= 1100 {
		t.Fatalf("partial close unexpected: pos=%+v acc=%+v", snap3.PaperPositions, snap3.PaperAccount)
	}

	// Reduce-only reject on same side as existing long.
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:      marketdata.VenueHyperliquid,
		Symbol:     "BTC",
		Strategy:   StrategyMarket,
		Side:       SideBuy,
		Quantity:   0.1,
		ReduceOnly: true,
	}); !errors.Is(err, ErrRiskRejected) {
		t.Fatalf("expected ErrRiskRejected on same-side reduceOnly, got %v", err)
	}

	// 4. Reverse remaining 0.3 BTC Long -> Short 0.3 BTC.
	revPos, err := svc.ReversePaperPosition(t.Context(), pos2.ID)
	if err != nil || revPos.Side != SideSell || math.Abs(revPos.Quantity-0.3) > 1e-6 {
		t.Fatalf("ReversePaperPosition failed: %+v err=%v", revPos, err)
	}
	mu.Lock()
	gotClosed := append([]string(nil), closedEvents...)
	mu.Unlock()
	if len(gotClosed) != 2 || gotClosed[0] != "BTC:partial:limit" || gotClosed[1] != "BTC:closed:manual_reverse" {
		t.Fatalf("expected partial + final close callbacks, got %v", gotClosed)
	}

	// 5. Reset paper account.
	resetAcc, err := svc.ResetPaperAccount(t.Context(), 25000)
	if err != nil || resetAcc.CashUSD != 25000 || resetAcc.EquityUSD != 25000 || resetAcc.OpenPositionsCount != 0 {
		t.Fatalf("ResetPaperAccount unexpected: %+v err=%v", resetAcc, err)
	}
}

func TestPR5B1IsolatedAndCrossLiquidations(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	var alerts []string
	var closed []PaperPosition
	var mu sync.Mutex

	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return makeTestCandlesAt(now, 1000, []float64{1000, 1000}), nil
		},
		OnTradeNotification: func(_ context.Context, n TradeNotification) {
			mu.Lock()
			alerts = append(alerts, n.Title)
			mu.Unlock()
		},
		OnPaperPositionClosed: func(_ context.Context, pos PaperPosition, _ float64, _ string) error {
			mu.Lock()
			closed = append(closed, pos)
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	zero := 0.0
	capUSD := 1000.0
	if _, err := svc.UpdatePaperAccount(t.Context(), PaperAccountUpdate{
		InitialCapitalUSD: &capUSD,
		MakerFeeBps:       &zero,
		TakerFeeBps:       &zero,
		SlippageBps:       &zero,
	}); err != nil {
		t.Fatalf("UpdatePaperAccount: %v", err)
	}

	// Isolated liquidation: 5 ETH @ $1,000 ($5,000 notional, 10x -> $500 isolated margin, $250 MM).
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:      marketdata.VenueHyperliquid,
		Symbol:     "ETH",
		Strategy:   StrategyMarket,
		Side:       SideBuy,
		Quantity:   5,
		StopPrice:  980, // A gap through the stop and maintenance margin cannot fill at 980.
		Leverage:   10,
		MarginMode: "isolated",
	}); err != nil {
		t.Fatalf("isolated open failed: %v", err)
	}
	// Drop price to $945 (-55 * 5 = -$275 uPnL -> $500 - $275 = $225 <= $250 MM).
	now = now.Add(time.Minute)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "ETH", 945, now.Unix()); err != nil {
		t.Fatalf("ProcessTick iso liq: %v", err)
	}
	snap, _ := svc.GetSnapshot(t.Context())
	if snap.PaperAccount.OpenPositionsCount != 0 || snap.PaperPositions[0].Status != "liquidated" {
		t.Errorf("expected isolated liquidation, got %+v", snap.PaperPositions)
	}

	// A gap that stays outside liquidation fills at the first observed mark.
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{Venue: marketdata.VenueHyperliquid, Symbol: "ETH", Strategy: StrategyMarket, Side: SideBuy, Quantity: 1, StopPrice: 980, Leverage: 5, MarginMode: "isolated"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "ETH", 970, now.Unix()); err != nil {
		t.Fatal(err)
	}
	gap, err := svc.GetSnapshot(t.Context())
	if err != nil || len(gap.PaperFills) == 0 || gap.PaperFills[0].Price != 970 {
		t.Errorf("stop gap fills = %+v, err=%v", gap.PaperFills, err)
	}

	// Reset and test Cross liquidation: Short 8 SOL @ $100 with 10x cross on $200 capital ($800 notional, $40 MM).
	if _, err := svc.ResetPaperAccount(t.Context(), 200); err != nil {
		t.Fatalf("reset: %v", err)
	}
	svc.cfg.MarketReader = func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
		return makeTestCandlesAt(now, 100, []float64{100, 100}), nil
	}
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:      marketdata.VenueBinance,
		Symbol:     "SOLUSDT",
		Strategy:   StrategyMarket,
		Side:       SideSell,
		Quantity:   8,
		StopPrice:  110,
		Leverage:   10,
		MarginMode: "cross",
	}); err != nil {
		t.Fatalf("cross open failed: %v", err)
	}
	// Rally SOL to $121: uPnL = -$168 -> crossEquity = 200 - 168 = $32 <= $40 MM.
	now = now.Add(time.Minute)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueBinance, "SOLUSDT", 121, now.Unix()); err != nil {
		t.Fatalf("ProcessTick cross liq: %v", err)
	}
	snap2, _ := svc.GetSnapshot(t.Context())
	if snap2.PaperAccount.OpenPositionsCount != 0 || len(snap2.PaperPositions) != 1 || snap2.PaperPositions[0].Status != "liquidated" {
		t.Fatalf("expected cross liquidation to clear open positions, got %d", snap2.PaperAccount.OpenPositionsCount)
	}
	mu.Lock()
	if len(alerts) < 2 || len(closed) < 2 {
		t.Fatalf("expected alerts & closes on liquidations, alerts=%v closed=%d", alerts, len(closed))
	}
	mu.Unlock()
}

func TestPR5B1FundingAccrualAndSpotExemption(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, venue, symbol, _ string, _ int) ([]marketdata.Candle, error) {
			if venue == marketdata.VenueSolana {
				return makeTestCandlesAt(now, 10, []float64{10, 10}), nil
			}
			return makeTestCandlesAt(now, 1000, []float64{1000, 1000}), nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	zero := 0.0
	fr := 10.0 // 10 bps per 8h -> 5 bps per 4h = $5 on $10,000 notional
	if _, err := svc.UpdatePaperAccount(t.Context(), PaperAccountUpdate{
		MakerFeeBps:      &zero,
		TakerFeeBps:      &zero,
		SlippageBps:      &zero,
		FundingRate8hBps: &fr,
	}); err != nil {
		t.Fatalf("UpdatePaperAccount: %v", err)
	}

	// Open $10,000 perp long + $1,000 Solana spot long.
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue: marketdata.VenueHyperliquid, Symbol: "ETH", Strategy: StrategyMarket, Side: SideBuy, Quantity: 10, Leverage: 5,
	}); err != nil {
		t.Fatalf("perp open: %v", err)
	}
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue: marketdata.VenueSolana, Symbol: "SOL", Strategy: StrategyMarket, Side: SideBuy, Quantity: 100,
	}); err != nil {
		t.Fatalf("solana spot open: %v", err)
	}

	now = now.Add(4 * time.Hour)
	ctx := t.Context()
	if _, err := svc.store.db.Exec("CREATE TRIGGER unavailable BEFORE INSERT ON paper_funding BEGIN SELECT RAISE(ABORT,'unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.MarkPaperPositions(ctx); err == nil {
		t.Error("missing payment receipt went unnoticed")
	}
	before, err := svc.GetSnapshot(ctx)
	if err != nil || before.PaperAccount.TotalFundingUSD != 0 {
		t.Fatalf("charged without receipt %v %v", before.PaperAccount.TotalFundingUSD, err)
	}
	if _, err = svc.store.db.Exec("DROP TRIGGER unavailable"); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.MarkPaperPositions(t.Context()); err != nil {
		t.Fatalf("MarkPaperPositions: %v", err)
	}
	snap, _ := svc.GetSnapshot(t.Context())
	if math.Abs(snap.PaperAccount.TotalFundingUSD-(-5.0)) > 1e-4 {
		t.Fatalf("expected -$5.00 funding accrued on $10k long over 4h @ 10bps/8h, got %.6f", snap.PaperAccount.TotalFundingUSD)
	}
	if _, err = svc.MarkPaperPositions(ctx); err != nil {
		t.Fatal(err)
	}
	payments, err := svc.ListPaperFunding(ctx, 20)
	if err != nil || len(payments) != 1 || payments[0].PaymentUSD != -5 {
		t.Fatal("payment replay", payments, err)
	}
	for _, p := range snap.PaperPositions {
		if p.Venue == marketdata.VenueSolana && p.FundingUSD != 0 {
			t.Fatalf("expected Solana spot position exempt from funding, got %+v", p)
		}
	}
}

func TestPR5B1PaperTIFSemanticsAndNewStrategies(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	mark := 100.0
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return makeTestCandlesAt(now, mark, []float64{mark, mark}), nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// 1. TIF semantics: Alo crossing rejects; IOC non-crossing cancels; FOK crossing fills.
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue: marketdata.VenueHyperliquid, Symbol: "SOL", Strategy: StrategyLimit, Side: SideBuy,
		Quantity: 1, EntryPrice: 101, TimeInForce: "Alo",
	}); !errors.Is(err, ErrRiskRejected) {
		t.Fatalf("expected Alo crossing rejection, got %v", err)
	}
	iocMiss, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue: marketdata.VenueHyperliquid, Symbol: "SOL", Strategy: StrategyLimit, Side: SideBuy,
		Quantity: 1, EntryPrice: 95, TimeInForce: "Ioc",
	})
	if err != nil || iocMiss.Status != StatusCancelled {
		t.Fatalf("expected IOC non-crossing cancel, got %+v err=%v", iocMiss, err)
	}
	fokHit, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue: marketdata.VenueHyperliquid, Symbol: "SOL", Strategy: StrategyLimit, Side: SideBuy,
		Quantity: 1, EntryPrice: 101, TimeInForce: "Fok",
	})
	if err != nil || fokHit.Status != StatusFilled {
		t.Fatalf("expected FOK crossing fill, got %+v err=%v", fokHit, err)
	}

	// 2. Stop-Market (Buy above @ 105).
	sm, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue: marketdata.VenueHyperliquid, Symbol: "SOL", Strategy: StrategyStopMarket, Side: SideBuy,
		Quantity: 1, TriggerPrice: 105,
	})
	if err != nil || sm.Status != StatusActive {
		t.Fatalf("stop_market submit: %+v err=%v", sm, err)
	}

	// 3. Stop-Limit (Buy trigger @ 105, limit @ 104).
	sl, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue: marketdata.VenueHyperliquid, Symbol: "SOL", Strategy: StrategyStopLimit, Side: SideBuy,
		Quantity: 1, TriggerPrice: 105, EntryPrice: 104,
	})
	if err != nil || sl.Status != StatusActive {
		t.Fatalf("stop_limit submit: %+v err=%v", sl, err)
	}
	now = now.Add(time.Minute)
	_, _ = svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "SOL", 106, now.Unix())
	smGot, _ := svc.store.getPlan(t.Context(), sm.ID)
	if smGot.AvgFillPrice < 106 {
		t.Errorf("gap buy filled at %v below first executable tick", smGot.AvgFillPrice)
	}
	slArmed, _ := svc.store.getPlan(t.Context(), sl.ID)
	if smGot.Status != StatusTriggered || !slArmed.StopTriggered || slArmed.Status != StatusActive {
		t.Fatalf("expected stop_market triggered and stop_limit armed, got sm=%s sl=(trig=%v,%s)", smGot.Status, slArmed.StopTriggered, slArmed.Status)
	}
	now = now.Add(time.Minute)
	_, _ = svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "SOL", 103.5, now.Unix())
	slFilled, _ := svc.store.getPlan(t.Context(), sl.ID)
	if slFilled.Status != StatusFilled {
		t.Fatalf("expected stop_limit fill at 103.5, got %+v", slFilled)
	}

	// 4. OCO (Sell Target 115 vs Stop 92).
	oco, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue: marketdata.VenueHyperliquid, Symbol: "SOL", Strategy: StrategyOCO, Side: SideSell,
		Quantity: 1, StopPrice: 92, TargetPrice: 115,
	})
	if err != nil || oco.Status != StatusActive {
		t.Fatalf("oco submit: %+v err=%v", oco, err)
	}
	now = now.Add(time.Minute)
	_, _ = svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "SOL", 116, now.Unix())
	ocoGot, _ := svc.store.getPlan(t.Context(), oco.ID)
	if ocoGot.Status != StatusTriggered || ocoGot.AvgFillPrice != 115 {
		t.Fatalf("expected OCO target @ 115, got %+v", ocoGot)
	}

	// 5. Scaled (3 buys across 80..90).
	sc, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue: marketdata.VenueBinance, Symbol: "ETHUSDT", Strategy: StrategyScaled, Side: SideBuy,
		Quantity: 3, GridLower: 80, GridUpper: 90, GridLevels: 3,
	})
	if err != nil || sc.Status != StatusActive {
		t.Fatalf("scaled submit: %+v err=%v", sc, err)
	}
	now = now.Add(time.Minute)
	_, _ = svc.ProcessTick(t.Context(), marketdata.VenueBinance, "ETHUSDT", 84, now.Unix()) // fills 90 & 85
	now = now.Add(time.Minute)
	_, _ = svc.ProcessTick(t.Context(), marketdata.VenueBinance, "ETHUSDT", 79, now.Unix()) // fills 80
	scDone, _ := svc.store.getPlan(t.Context(), sc.ID)
	if scDone.Status != StatusCompleted || scDone.GridFills != 3 || math.Abs(scDone.FilledQty-3) > 1e-6 {
		t.Fatalf("expected scaled completion (3 fills), got %+v", scDone)
	}

	// 6. Trailing % (Sell 5% from high).
	tr, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue: marketdata.VenueBinance, Symbol: "ETHUSDT", Strategy: StrategyTrailingPct, Side: SideSell,
		Quantity: 1, TrailPercent: 5.0,
	})
	if err != nil || tr.Status != StatusActive {
		t.Fatalf("trailing_pct submit: %+v err=%v", tr, err)
	}
	now = now.Add(time.Minute)
	_, _ = svc.ProcessTick(t.Context(), marketdata.VenueBinance, "ETHUSDT", 120, now.Unix()) // watermark 120 -> stop 114
	now = now.Add(time.Minute)
	_, _ = svc.ProcessTick(t.Context(), marketdata.VenueBinance, "ETHUSDT", 113, now.Unix()) // triggers sell @ 114
	trDone, _ := svc.store.getPlan(t.Context(), tr.ID)
	if trDone.Status != StatusTriggered {
		t.Fatalf("expected trailing_pct trigger on pullback below 114, got %+v", trDone)
	}
}

func TestPR5B1MultiVenuePaperAndLiveFailClosed(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return makeTestCandlesAt(now, 100, []float64{100, 100}), nil
		},
		LiveExecutor: func(_ context.Context, _ OrderRequest, _ float64) (LiveExecReceipt, error) {
			return LiveExecReceipt{VenueOrderID: "should-not-run"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// Multi-venue paper works on HL, Binance, Solana, and FRED.
	for _, tc := range []struct{ venue, sym string }{
		{marketdata.VenueHyperliquid, "BTC"},
		{marketdata.VenueBinance, "SOLUSDT"},
		{marketdata.VenueSolana, "BONK"},
		{marketdata.VenueFRED, "DGS10"},
	} {
		if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
			Venue: tc.venue, Symbol: tc.sym, Strategy: StrategyMarket, Side: SideBuy, Quantity: 1,
		}); err != nil {
			t.Fatalf("expected paper order on %s:%s to succeed, got %v", tc.venue, tc.sym, err)
		}
	}

	// Live Hyperliquid unlocks native Stop Market & Stop Limit trigger orders.
	for _, tc := range []struct {
		req          OrderRequest
		wantIsMarket bool
	}{
		{
			req:          OrderRequest{Venue: marketdata.VenueHyperliquid, Symbol: "BTC", ExecutionMode: ExecutionModeLive, AccountID: "venue:hl_1", Strategy: StrategyStopMarket, Side: SideBuy, Quantity: 1, TriggerPrice: 105},
			wantIsMarket: true,
		},
		{
			req:          OrderRequest{Venue: marketdata.VenueHyperliquid, Symbol: "BTC", ExecutionMode: ExecutionModeLive, AccountID: "venue:hl_1", Strategy: StrategyStopLimit, Side: SideBuy, Quantity: 1, TriggerPrice: 105, EntryPrice: 104},
			wantIsMarket: false,
		},
	} {
		plan, err := svc.SubmitOrder(t.Context(), tc.req)
		if err != nil {
			t.Fatalf("expected live Hyperliquid %s to succeed, got %v", tc.req.Strategy, err)
		}
		if plan.TriggerPrice != 105 || plan.TriggerIsMarket != tc.wantIsMarket || plan.TPSL != "sl" {
			t.Fatalf("unexpected live HL trigger plan for %s: %+v", tc.req.Strategy, plan)
		}
	}

	// Live fails closed for non-HL stop orders, paper-only strategies & FOK.
	for _, req := range []OrderRequest{
		{Venue: marketdata.VenueBinance, Symbol: "BTCUSDT", ExecutionMode: ExecutionModeLive, AccountID: "venue:bn_1", Strategy: StrategyStopMarket, Side: SideBuy, Quantity: 1, TriggerPrice: 105},
		{Venue: marketdata.VenueBinance, Symbol: "BTCUSDT", ExecutionMode: ExecutionModeLive, AccountID: "venue:bn_1", Strategy: StrategyStopLimit, Side: SideBuy, Quantity: 1, TriggerPrice: 105, EntryPrice: 104},
		{Venue: marketdata.VenueHyperliquid, Symbol: "BTC", ExecutionMode: ExecutionModeLive, AccountID: "venue:hl_1", Strategy: StrategyOCO, Side: SideSell, Quantity: 1, StopPrice: 95, TargetPrice: 110},
		{Venue: marketdata.VenueHyperliquid, Symbol: "BTC", ExecutionMode: ExecutionModeLive, AccountID: "venue:hl_1", Strategy: StrategyScaled, Side: SideBuy, Quantity: 1, GridLower: 90, GridUpper: 95},
		{Venue: marketdata.VenueHyperliquid, Symbol: "BTC", ExecutionMode: ExecutionModeLive, AccountID: "venue:hl_1", Strategy: StrategyTrailingPct, Side: SideSell, Quantity: 1, TrailPercent: 2},
		{Venue: marketdata.VenueHyperliquid, Symbol: "BTC", ExecutionMode: ExecutionModeLive, AccountID: "venue:hl_1", Strategy: StrategyLimit, Side: SideBuy, Quantity: 1, EntryPrice: 95, TimeInForce: "Fok"},
	} {
		if _, err := svc.SubmitOrder(t.Context(), req); err == nil {
			t.Fatalf("expected fail-closed live rejection for %s:%s / %s", req.Venue, req.Strategy, req.TimeInForce)
		}
	}
}

func TestPaperCrossingLimitCapsSlippage(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
		return makeTestCandles(100, []float64{100, 100}), nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	slip := 100.0
	if _, err = s.UpdatePaperAccount(t.Context(), PaperAccountUpdate{SlippageBps: &slip}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []OrderRequest{
		{Venue: "hyperliquid", Symbol: "SOL", Strategy: StrategyLimit, Side: SideBuy, EntryPrice: 100.1, Quantity: 1, TimeInForce: "ioc"},
		{Venue: "hyperliquid", Symbol: "ETH", Strategy: StrategyLimit, Side: SideSell, EntryPrice: 99.9, Quantity: 1, TimeInForce: "fok"},
	} {
		p, err := s.SubmitOrder(t.Context(), q)
		if err != nil || p.Status != StatusFilled || p.AvgFillPrice != q.EntryPrice || p.FeeUSD <= 0 {
			t.Errorf("%s at %v outside limit %v: %v", q.Side, p.AvgFillPrice, q.EntryPrice, err)
		}
	}
}

func TestStep6PaperResults(t *testing.T) {
	svc, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	for _, pos := range []PaperPosition{
		{ID: "included", TaskID: "target", Status: "closed", UpdatedAt: 100, RealizedPnLUSD: 4},
		{ID: "old", TaskID: "target", Status: "closed", ClosedAt: 99, UpdatedAt: 102, RealizedPnLUSD: 1},
		{ID: "other", TaskID: "other", Status: "closed", ClosedAt: 101, RealizedPnLUSD: 2},
		{ID: "open", TaskID: "target", Status: "open", UpdatedAt: 101, RealizedPnLUSD: 3},
	} {
		if err := svc.store.savePaperPosition(t.Context(), pos); err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.ClosedPaperPnL(t.Context(), "target", 100)
	if err != nil || len(got) != 1 || got[0] != 4 {
		t.Fatalf("results %v, err %v", got, err)
	}
}

func TestCopilotReviewedPaper(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1800000000, 0)
	price := 100.0
	stale := false
	svc, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
		bars := makeTestCandles(price, []float64{price, price})
		for i := range bars {
			bars[i].Time = now.Unix() - int64(2-i)*60
			if stale {
				bars[i].Time -= 3600
			}
		}
		return bars, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	req := OrderRequest{AccountID: "paper", ExecutionMode: "paper", Mode: ModeAIAgent, Source: SourceAIAgent, Venue: "hyperliquid", Symbol: "BTC", Strategy: "market", Interval: "1m", Side: "buy", Quantity: 2}
	stale = true
	if _, err = svc.ReviewPaper(ctx, req); err == nil {
		t.Fatal("accepted stale quote")
	}
	stale = false
	submit := func() {
		t.Helper()
		review, e := svc.ReviewPaper(ctx, req)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = svc.SubmitReviewedPaper(ctx, req, review); e != nil {
			t.Fatal(e)
		}
	}
	review, err := svc.ReviewPaper(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	price = 101
	if _, err = svc.SubmitReviewedPaper(ctx, req, review); err == nil {
		t.Fatal("accepted changed quote")
	}
	submit()
	check := func(q float64) {
		t.Helper()
		ps, e := svc.store.openPaperPositions(ctx)
		if e != nil || q == 0 && len(ps) != 0 || q > 0 && (len(ps) != 1 || ps[0].Quantity != q) {
			t.Fatalf("wanted %v got %+v %v", q, ps, e)
		}
	}
	check(2)
	req.Side = "sell"
	req.ReduceOnly = true
	req.Quantity = 1
	req.Strategy = "limit"
	req.EntryPrice = 110
	submit()
	check(2)
	now = now.Add(time.Minute)
	price = 112
	if _, err = svc.EvaluateActive(ctx); err != nil {
		t.Fatal(err)
	}
	check(1)
	req.Strategy = "market"
	req.EntryPrice = 0
	submit()
	check(0)
	fills, e := svc.store.listPaperFills(ctx, 10)
	if e != nil || len(fills) != 3 {
		t.Fatal("expected three Paper receipts", len(fills), e)
	}
	if _, err = svc.ReviewPaper(ctx, req); err == nil {
		t.Fatal("close with no position")
	}
}

func TestPaperSmallPartialReconciliation(t *testing.T) {
	ctx := t.Context()
	price := 49232.
	now := time.Now().UTC().Truncate(time.Second)
	var closes []PaperPosition
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
		return []marketdata.Candle{{Time: now.Unix() - 60, Open: price, High: price, Low: price, Close: price, Volume: 100}}, nil
	}, OnPaperPositionClosed: func(_ context.Context, p PaperPosition, _ float64, _ string) error {
		closes = append(closes, p)
		return nil
	}}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { svc.Close() }()
	capital := 100020.000001
	if _, err = svc.UpdatePaperAccount(ctx, PaperAccountUpdate{InitialCapitalUSD: &capital}); err != nil {
		t.Fatal(err)
	}
	capital = 100015
	if _, err = svc.UpdatePaperAccount(ctx, PaperAccountUpdate{InitialCapitalUSD: &capital}); err != nil {
		t.Fatal(err)
	}
	order := OrderRequest{AccountID: "paper", ExecutionMode: "paper", Venue: "hyperliquid", Symbol: "BTC", Strategy: StrategyMarket, Side: SideSell, Quantity: .0002}
	if _, err = svc.SubmitOrder(ctx, order); err != nil {
		t.Fatal(err)
	}
	open, err := svc.store.openPaperPositions(ctx)
	if err != nil || len(open) != 1 {
		t.Fatal(err)
	}
	for n := range 2 {
		if n == 1 {
			if err = svc.Close(); err != nil {
				t.Fatal(err)
			}
			svc, err = NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
		}
		if _, err = svc.ClosePaperPosition(ctx, open[0].ID, .0001); err != nil {
			t.Fatal(err)
		}
	}
	if len(closes) != 2 {
		t.Fatal(len(closes))
	}
	snap, err := svc.GetSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	acc := snap.PaperAccount
	gross := 2 * roundUSD6((open[0].EntryPrice-price*1.0005)*.0001)
	if gross == 0 || math.Abs(acc.RealizedPnLUSD-gross) > 1e-9 || acc.EquityUSD != acc.CashUSD {
		t.Errorf("realized %.6f want %.6f, cash %.6f equity %.6f", acc.RealizedPnLUSD, gross, acc.CashUSD, acc.EquityUSD)
	}
	var fees, pnl float64
	for _, p := range closes {
		fees += p.FeesUSD
		pnl += p.RealizedPnLUSD + p.FundingUSD - p.FeesUSD
	}
	if roundUSD6(fees) != acc.TotalFeesUSD || roundUSD6(acc.InitialCapitalUSD+pnl) != acc.CashUSD {
		t.Errorf("Journal fees %.6f want %.6f, net %.6f", fees, acc.TotalFeesUSD, pnl)
	}
	for _, f := range snap.PaperFills {
		if f.NotionalUSD != roundUSD6(f.Price*f.Quantity) {
			t.Errorf("notional %.6f want %.6f", f.NotionalUSD, roundUSD6(f.Price*f.Quantity))
		}
	}

	a, err := svc.PaperStatement(ctx)
	if err != nil || a.Opening != 100000 || a.Closing != acc.CashUSD || a.Calculated != a.Closing || len(a.Issues) != 0 || len(a.Rows) != 5 {
		t.Fatalf("statement: %+v %v", a, err)
	}
	for i, kind := range []string{"capital", "capital", "open", "reduce", "close"} {
		r := a.Rows[i]
		if r.Kind != kind || r.Issue != "" || r.Difference != 0 {
			t.Fatal(r)
		}
	}
	for _, row := range a.Rows[2:] {
		if row.Basis != a.Rows[2].Price {
			t.Errorf("single opening fill at %v changed basis to %v on %s", a.Rows[2].Price, row.Basis, row.Kind)
		}
	}
	if a.Rows[3].Remaining != .0001 || a.Rows[4].Remaining != 0 {
		t.Fatal(a.Rows)
	}
	history, ok, err := svc.store.getPaperPosition(ctx, open[0].ID)
	if err != nil || !ok || history.JournalSlice().FeesUSD != closes[1].FeesUSD || history.JournalSlice().RealizedPnLUSD != closes[1].RealizedPnLUSD {
		t.Fatal("resync double-counted earlier slice", err)
	}
	if _, err = svc.store.db.ExecContext(ctx, "UPDATE paper_fills SET realized_pnl_usd=0 WHERE id=?", a.Rows[3].ID); err != nil {
		t.Fatal(err)
	}
	bad, err := svc.PaperStatement(ctx)
	if err != nil || len(bad.Issues) == 0 || bad.Rows[3].Difference == 0 || bad.Closing != a.Closing {
		t.Fatal("did not report discrepancy", bad, err)
	}
	if _, err = svc.ResetPaperAccount(ctx, 20000); err != nil {
		t.Fatal(err)
	}
	after, err := svc.PaperStatement(ctx)
	if err != nil || len(after.Rows) != 0 || after.Opening != 20000 {
		t.Fatal(after, err)
	}
}

func TestBlock3PaperDeficit(t *testing.T) {
	cfg := reservationConfig(t)
	cfg.BindAccount = nil
	now := time.Now()
	reservationClock(&cfg, func() time.Time { return now })
	ctx := t.Context()
	s, e := NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	zero, capUSD := 0., 200.
	if _, e = s.UpdatePaperAccount(ctx, PaperAccountUpdate{InitialCapitalUSD: &capUSD, MakerFeeBps: &zero, TakerFeeBps: &zero, SlippageBps: &zero}); e != nil {
		t.Fatal(e)
	}
	q := OrderRequest{Venue: "binance", Symbol: "SOLUSDT", Strategy: StrategyMarket, Side: SideSell, Quantity: 8, Leverage: 10, MarginMode: "cross"}
	if _, e = s.SubmitOrder(ctx, q); e != nil {
		t.Fatal(e)
	}
	now = now.Add(time.Minute)
	if _, e = s.ProcessTick(ctx, q.Venue, q.Symbol, 160, now.Unix()); e != nil {
		t.Fatal(e)
	}
	s.Close()
	s, e = NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	snap, e := s.GetSnapshot(ctx)
	if e != nil {
		t.Fatal(e)
	}
	a := snap.PaperAccount
	data, _ := json.Marshal(a)
	var d struct{ DeficitUSD float64 }
	if json.Unmarshal(data, &d) != nil || a.EquityUSD != -280 || a.FreeMarginUSD != 0 || d.DeficitUSD != 280 {
		t.Errorf("equity %v free %v deficit %v", a.EquityUSD, a.FreeMarginUSD, d)
	}
	if _, e = s.SubmitOrder(ctx, q); e == nil {
		t.Error("opened with deficit")
	}
}

func TestBlock3HourlyFunding(t *testing.T) {
	now := time.Date(2026, 12, 10, 11, 59, 30, 0, time.UTC)
	cfg := reservationConfig(t)
	cfg.BindAccount = nil
	reservationClock(&cfg, func() time.Time { return now })
	ctx := t.Context()
	s, e := NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { s.Close() }()
	zero, rate := 0., 8.
	_, e = s.UpdatePaperAccount(ctx, PaperAccountUpdate{FundingRate8hBps: &rate, TakerFeeBps: &zero, SlippageBps: &zero})
	if e != nil {
		t.Fatal(e)
	}
	q := OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Side: SideBuy, Strategy: StrategyMarket, Quantity: 10, Leverage: 5}
	if _, e = s.SubmitOrder(ctx, q); e != nil {
		t.Fatal(e)
	}
	mark := func(want float64) {
		t.Helper()
		if _, e = s.MarkPaperPositions(ctx); e != nil {
			t.Fatal(e)
		}
		snap, e := s.GetSnapshot(ctx)
		if e != nil || snap.PaperAccount.TotalFundingUSD != want {
			t.Errorf("funding %v want %v err=%v", snap.PaperAccount.TotalFundingUSD, want, e)
		}
	}
	now = now.Add(30 * time.Second)
	mark(-.1)
	s.Close()
	s, e = NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	now = now.Add(30 * time.Minute)
	mark(-.1)
}

func TestBlock3VenueMarginAndFunding(t *testing.T) {
	for _, venue := range []string{"hyperliquid_testnet", "lighter_testnet"} {
		t.Run(venue, func(t *testing.T) {
			ctx := t.Context()
			now := time.Date(2026, 10, 1, 11, 59, 30, 0, time.UTC)
			cfg := reservationConfig(t)
			cfg.BindAccount = nil
			reservationClock(&cfg, func() time.Time { return now })
			bands := []marketdata.MarginBand{{From: 0, Rate: .025}, {From: 500, Rate: .05}}
			mm, fee := 37.5, -.095
			if venue == "lighter_testnet" {
				bands = []marketdata.MarginBand{{Rate: .012}}
				mm, fee = 12, .1
			}
			rate := .0001
			if fee > 0 {
				rate = -.0001
			}
			cfg.PaperInstrument = func(_ context.Context, v, sym string) marketdata.Instrument {
				if v != venue || sym != "BTC" {
					t.Fatalf("crossed venue: %s %s", v, sym)
				}
				return marketdata.Instrument{Venue: v, Symbol: sym, MarkPrice: 100, OraclePrice: 95, Maintenance: bands, FundingKnown: true, FundingRate: rate, UpdatedAt: now.Unix()}
			}
			s, e := NewService(cfg)
			if e != nil {
				t.Fatal(e)
			}
			defer func() { s.Close() }()
			q := OrderRequest{Venue: venue, Symbol: "BTC", Side: SideBuy, Strategy: StrategyMarket, Quantity: 10, Leverage: 5, MarginMode: "isolated"}
			if _, e = s.SubmitOrder(ctx, q); e != nil {
				t.Fatal(e)
			}
			now = now.Add(time.Minute)
			if _, e = s.MarkPaperPositions(ctx); e != nil {
				t.Fatal(e)
			}
			snap, e := s.GetSnapshot(ctx)
			if e != nil || len(snap.PaperPositions) != 1 {
				t.Fatal(e)
			}
			p := snap.PaperPositions[0]
			if p.MaintenanceMarginUSD != mm || p.FundingUSD != fee {
				t.Fatalf("margin %v funding %v", p.MaintenanceMarginUSD, p.FundingUSD)
			}
			if math.Abs(p.IsolatedMarginUSD+p.Quantity*(p.LiquidationPrice-p.EntryPrice)-p.maintenanceAt(p.LiquidationPrice)) > .00001 {
				t.Fatal("liquidation not at maintenance")
			}
			s.Close()
			cfg.PaperInstrument = nil
			s, e = NewService(cfg)
			if e != nil {
				t.Fatal(e)
			}
			now = now.Add(time.Second)
			if _, e = s.ProcessTick(ctx, venue, "BTC", 110, now.Unix()); e != nil {
				t.Fatal(e)
			}
			snap, e = s.GetSnapshot(ctx)
			if e != nil || snap.PaperPositions[0].MaintenanceMarginUSD != p.maintenanceAt(110) {
				t.Errorf("stale maintenance %v %v", snap.PaperPositions[0].MaintenanceMarginUSD, e)
			}
			rev, e := s.ReversePaperPosition(ctx, p.ID)
			if e != nil || rev.Side != SideSell || rev.MaintenanceMarginUSD != mm || !slices.Equal(rev.Maintenance, bands) {
				t.Fatalf("reverse margin %v %v", rev.MaintenanceMarginUSD, e)
			}
			if math.Abs(rev.IsolatedMarginUSD+rev.Quantity*(rev.EntryPrice-rev.LiquidationPrice)-rev.maintenanceAt(rev.LiquidationPrice)) > .00001 {
				t.Error("short liquidation not at maintenance")
			}

		})
	}
}
