package trade

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPR5G3PaperSpotHoldingsBlockShortAndSyncBalances(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	price := 200.0
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return makeTestCandlesAt(now, price, []float64{price, price}), nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	zero := 0.0
	if _, err := svc.UpdatePaperAccount(t.Context(), PaperAccountUpdate{
		MakerFeeBps: &zero,
		TakerFeeBps: &zero,
		SlippageBps: &zero,
	}); err != nil {
		t.Fatalf("UpdatePaperAccount: %v", err)
	}

	// Spot markets (yahoo, alpaca, coinbase, solana, HL Spot) must be classified as Spot.
	for _, tc := range []struct {
		venue  string
		symbol string
		want   bool
	}{
		{"yahoo", "AAPL", true},
		{"alpaca", "NVDA", true},
		{"coinbase", "BTC-USD", true},
		{"solana", "SOL", true},
		{"hyperliquid", "HYPE/USDC", true},
		{"hyperliquid", "@107", true},
		{"binance", "BTC-SPOT", true},
		{"hyperliquid", "BTC", false},
		{"binance", "BTCUSDT", false},
	} {
		if got := isSpotPaperMarket(tc.venue, tc.symbol); got != tc.want {
			t.Fatalf("isSpotPaperMarket(%q, %q) = %v, want %v", tc.venue, tc.symbol, got, tc.want)
		}
	}

	// Shorting an unheld spot market must be rejected.
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:    "yahoo",
		Symbol:   "AAPL",
		Strategy: StrategyMarket,
		Side:     SideSell,
		Quantity: 10,
	}); !errors.Is(err, ErrRiskRejected) {
		t.Fatalf("expected ErrRiskRejected when shorting spot AAPL, got %v", err)
	}

	// Buy 10 AAPL @ $200 -> creates spot balance + open 1x position.
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:    "yahoo",
		Symbol:   "AAPL",
		Strategy: StrategyMarket,
		Side:     SideBuy,
		Quantity: 10,
	}); err != nil {
		t.Fatalf("spot buy AAPL failed: %v", err)
	}

	// Selling more than held spot balance must be rejected.
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:    "yahoo",
		Symbol:   "AAPL",
		Strategy: StrategyMarket,
		Side:     SideSell,
		Quantity: 15,
	}); !errors.Is(err, ErrRiskRejected) {
		t.Fatalf("expected ErrRiskRejected when overselling spot AAPL, got %v", err)
	}

	// Mark tick to $220 -> spot balance updates MarketValueUSD & uPnL.
	now = now.Add(time.Minute)
	if _, err := svc.ProcessTick(t.Context(), "yahoo", "AAPL", 220, now.Unix()); err != nil {
		t.Fatalf("ProcessTick: %v", err)
	}
	snap, err := svc.GetSnapshot(t.Context())
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	if len(snap.PaperSpotBalances) != 1 {
		t.Fatalf("expected 1 paper spot balance, got %+v", snap.PaperSpotBalances)
	}
	sb := snap.PaperSpotBalances[0]
	if sb.Asset != "AAPL" || math.Abs(sb.Quantity-10) > 1e-6 || math.Abs(sb.MarketValueUSD-2200) > 1e-2 || math.Abs(sb.UnrealizedPnLUSD-200) > 1e-2 {
		t.Fatalf("unexpected spot balance after mark: %+v", sb)
	}

	// Reversing a spot holding must be rejected (no spot shorting).
	if _, err := svc.ReversePaperPosition(t.Context(), snap.PaperPositions[0].ID); !errors.Is(err, ErrRiskRejected) {
		t.Fatalf("expected ErrRiskRejected reversing spot holding, got %v", err)
	}

	// Sell 4 AAPL -> 6 remaining in spot balance; sell remaining 6 -> spot balance cleared.
	price = 220
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:    "yahoo",
		Symbol:   "AAPL",
		Strategy: StrategyMarket,
		Side:     SideSell,
		Quantity: 4,
	}); err != nil {
		t.Fatalf("partial spot sell failed: %v", err)
	}
	snap2, _ := svc.GetSnapshot(t.Context())
	if len(snap2.PaperSpotBalances) != 1 || math.Abs(snap2.PaperSpotBalances[0].Quantity-6) > 1e-6 {
		t.Fatalf("expected 6 AAPL remaining, got %+v", snap2.PaperSpotBalances)
	}
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:    "yahoo",
		Symbol:   "AAPL",
		Strategy: StrategyMarket,
		Side:     SideSell,
		Quantity: 6,
	}); err != nil {
		t.Fatalf("final spot sell failed: %v", err)
	}
	snap3, _ := svc.GetSnapshot(t.Context())
	if len(snap3.PaperSpotBalances) != 0 {
		t.Fatalf("expected spot balances empty after full sell, got %+v", snap3.PaperSpotBalances)
	}
}

func TestPR5G3PaperProcessAllMidsAliasAndGridTickCrossing(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, _, sym, _ string, _ int) ([]marketdata.Candle, error) {
			if sym == "HYPE/USDC" || sym == "@107" {
				return makeTestCandlesAt(now, 25, []float64{25, 25}), nil
			}
			return makeTestCandlesAt(now, 100, []float64{100, 100}), nil
		},
		SymbolAliasResolver: func(_ string, sym string) []string {
			if sym == "HYPE/USDC" || sym == "@107" {
				return []string{"HYPE/USDC", "@107"}
			}
			return []string{sym}
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	zero := 0.0
	_, _ = svc.UpdatePaperAccount(t.Context(), PaperAccountUpdate{
		MakerFeeBps: &zero,
		TakerFeeBps: &zero,
		SlippageBps: &zero,
	})

	// 1. Open HL Spot HYPE/USDC buy, then push allMids keyed by "@107" -> must mark HYPE/USDC!
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:    marketdata.VenueHyperliquid,
		Symbol:   "HYPE/USDC",
		Strategy: StrategyMarket,
		Side:     SideBuy,
		Quantity: 10,
	}); err != nil {
		t.Fatalf("buy HYPE/USDC: %v", err)
	}
	// 2. Place a 3-rung Grid (90, 100, 110) on BTCUSDT (Hyperliquid) and drive it purely with point ticks via ProcessAllMids("BTC")!
	grid, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:      marketdata.VenueHyperliquid,
		Symbol:     "BTCUSDT",
		Strategy:   StrategyGrid,
		Side:       SideBuy,
		Quantity:   3,
		GridLower:  90,
		GridUpper:  110,
		GridLevels: 3,
	})
	if err != nil {
		t.Fatalf("submit grid: %v", err)
	}

	// Point tick @ 99.5 crosses Buy rung 100 (even though 99.5 != 100!), and @107 marks HYPE/USDC to $30.
	now = now.Add(time.Minute)
	if _, err := svc.ProcessAllMids(t.Context(), marketdata.VenueHyperliquid, map[string]float64{
		"@107": 30.0,
		"BTC":  99.5,
	}, now.Unix()); err != nil {
		t.Fatalf("ProcessAllMids 1: %v", err)
	}
	// Point tick @ 89.2 crosses Buy rung 90 -> fills 2nd buy and re-arms rung 100 as Sell.
	now = now.Add(time.Minute)
	if _, err := svc.ProcessAllMids(t.Context(), marketdata.VenueHyperliquid, map[string]float64{
		"BTC": 89.2,
	}, now.Unix()); err != nil {
		t.Fatalf("ProcessAllMids 2: %v", err)
	}
	// Point tick @ 100.8 crosses Sell rung 100 -> completes 3/3 with positive realized PnL!
	now = now.Add(time.Minute)
	if _, err := svc.ProcessAllMids(t.Context(), marketdata.VenueHyperliquid, map[string]float64{
		"BTC": 100.8,
	}, now.Unix()); err != nil {
		t.Fatalf("ProcessAllMids 3: %v", err)
	}

	snap, _ := svc.GetSnapshot(t.Context())
	if len(snap.PaperSpotBalances) != 1 || math.Abs(snap.PaperSpotBalances[0].MarkPrice-30.0) > 1e-6 {
		t.Fatalf("expected HYPE/USDC spot balance marked to 30 via @107 allMids, got %+v", snap.PaperSpotBalances)
	}
	gotGrid, err := svc.store.getPlan(t.Context(), grid.ID)
	if err != nil {
		t.Fatalf("getPlan grid: %v", err)
	}
	if gotGrid.Status != StatusCompleted || gotGrid.GridFills != 3 || gotGrid.RealizedPnLUSD <= 0 {
		t.Fatalf("expected grid completed 3/3 via point ticks with profit, got %+v", gotGrid)
	}
}

func TestPR5G3PaperPerPositionFunding1xShortLiqAndIsolatedCap(t *testing.T) {
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return makeTestCandlesAt(now, 100, []float64{100, 100}), nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	zero := 0.0
	capUSD := 1000.0
	fr := 10.0 // 10 bps / 8h
	_, _ = svc.UpdatePaperAccount(t.Context(), PaperAccountUpdate{
		InitialCapitalUSD: &capUSD,
		MakerFeeBps:       &zero,
		TakerFeeBps:       &zero,
		SlippageBps:       &zero,
		FundingRate8hBps:  &fr,
	})

	// Open position A at t=0 ($500 notional, 5x isolated -> $100 isolated margin).
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue: marketdata.VenueHyperliquid, Symbol: "ETH", Strategy: StrategyMarket, Side: SideBuy, Quantity: 5, Leverage: 5, MarginMode: "isolated",
	}); err != nil {
		t.Fatalf("open ETH: %v", err)
	}

	// Advance 4h, then open position B at t=4h -> position B must NOT accrue 4h of retroactive funding!
	now = now.Add(4 * time.Hour)
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue: marketdata.VenueHyperliquid, Symbol: "SOL", Strategy: StrategyMarket, Side: SideSell, Quantity: 2, Leverage: 1, MarginMode: "isolated",
	}); err != nil {
		t.Fatalf("open 1x short SOL: %v", err)
	}
	if _, err := svc.MarkPaperPositions(t.Context()); err != nil {
		t.Fatalf("MarkPaperPositions: %v", err)
	}
	snap, _ := svc.GetSnapshot(t.Context())
	if len(snap.PaperFunding) != 1 || snap.PaperFunding[0].Symbol != "ETH" {
		t.Fatalf("expected exactly 1 funding ledger entry for ETH only, got %+v", snap.PaperFunding)
	}

	// Verify 1x short perp has a valid non-zero LiquidationPrice and liquidates if price rallies to $200!
	var solPos PaperPosition
	for _, p := range snap.PaperPositions {
		if p.Symbol == "SOL" {
			solPos = p
		}
	}
	if solPos.LiquidationPrice <= 100 {
		t.Fatalf("expected 1x short SOL to have LiquidationPrice > 100, got %+v", solPos)
	}
	now = now.Add(time.Minute)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "SOL", 200, now.Unix()); err != nil {
		t.Fatalf("ProcessTick 1x short liq: %v", err)
	}
	solAfter, ok, _ := svc.store.getPaperPosition(t.Context(), solPos.ID)
	if !ok || solAfter.Status != "liquidated" {
		t.Fatalf("expected 1x short SOL liquidated at $200, got %+v", solAfter)
	}

	// Gap-tick isolated ETH from $100 to $1 (raw loss -$495 > $100 isolated margin):
	// Isolated liquidation must cap loss at isolated margin (~$100), preserving remaining cross cash (~$700)!
	now = now.Add(time.Minute)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "ETH", 1, now.Unix()); err != nil {
		t.Fatalf("ProcessTick gap iso liq: %v", err)
	}
	snapEnd, _ := svc.GetSnapshot(t.Context())
	if snapEnd.PaperAccount.CashUSD < 690 {
		t.Fatalf("expected isolated liquidation cap to preserve cross cash >= $690, got $%.2f", snapEnd.PaperAccount.CashUSD)
	}
}

func TestPR5G3PaperPositionTPSLResetTxAndFillEvent(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var emittedFills []PaperFill
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return makeTestCandlesAt(now, 100, []float64{100, 100}), nil
		},
		OnPaperFill: func(_ context.Context, fill PaperFill) error {
			mu.Lock()
			emittedFills = append(emittedFills, fill)
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// Verify aligned TWAP/DCA bounds (slices=50, intervalSeconds=5 accepted).
	twap, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:           marketdata.VenueHyperliquid,
		Symbol:          "BTC",
		Strategy:        StrategyTWAP,
		Side:            SideBuy,
		Quantity:        1,
		Slices:          50,
		IntervalSeconds: 5,
	})
	if err != nil || twap.Slices != 50 || twap.IntervalSeconds != 5 {
		t.Fatalf("expected aligned TWAP bounds 50 slices / 5s accepted, got plan=%+v err=%v", twap, err)
	}

	snap, _ := svc.GetSnapshot(t.Context())
	if len(snap.PaperPositions) != 1 {
		t.Fatalf("expected 1 open paper position, got %+v", snap.PaperPositions)
	}
	posID := snap.PaperPositions[0].ID

	// Reject invalid long TP <= mark.
	badTP := 95.0
	if _, err := svc.UpdatePaperPositionTPSL(t.Context(), posID, PaperPositionTPSLUpdate{TargetPrice: &badTP}); !errors.Is(err, ErrRiskRejected) {
		t.Fatalf("expected ErrRiskRejected for long TP <= mark, got %v", err)
	}

	// Update valid SL=92 & TP=115 directly on the open position.
	sl, tp := 92.0, 115.0
	updated, err := svc.UpdatePaperPositionTPSL(t.Context(), posID, PaperPositionTPSLUpdate{StopPrice: &sl, TargetPrice: &tp})
	if err != nil || updated.StopPrice != 92 || updated.TargetPrice != 115 {
		t.Fatalf("UpdatePaperPositionTPSL failed: %+v err=%v", updated, err)
	}

	// Tick to 116 -> triggers attached OCO Take Profit and emits OnPaperFill!
	now = now.Add(time.Minute)
	if _, err := svc.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "BTC", 116, now.Unix()); err != nil {
		t.Fatalf("ProcessTick TP: %v", err)
	}
	mu.Lock()
	fillCount := len(emittedFills)
	mu.Unlock()
	if fillCount < 2 {
		t.Fatalf("expected OnPaperFill for open + TP close, got %d fills", fillCount)
	}

	// Atomic ResetPaperAccount wipes all positions (open & closed), fills, funding, spot balances, and cancels active plans.
	if _, err := svc.ResetPaperAccount(t.Context(), 50000); err != nil {
		t.Fatalf("ResetPaperAccount: %v", err)
	}
	snapReset, _ := svc.GetSnapshot(t.Context())
	if len(snapReset.PaperPositions) != 0 || len(snapReset.PaperFills) != 0 || len(snapReset.PaperFunding) != 0 || len(snapReset.PaperSpotBalances) != 0 || snapReset.ActiveCount != 0 || snapReset.PaperAccount.CashUSD != 50000 {
		t.Fatalf("expected clean atomic paper reset, got %+v", snapReset)
	}
}
