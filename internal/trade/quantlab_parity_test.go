package trade_test

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/trade"
)

// Match only next-open market fills. No funding interval, depth, maker
// pricing or intrabar stops. The fixed amounts fit both engines' precision.
func TestE4QuantLabPaperParity(t *testing.T) {
	for _, tc := range []struct {
		direction, open, close                   string
		pct, entry, exit, entryFee, exitFee, net float64
	}{
		// At 1x the slipped entry notional determines the percentage for 10 units.
		{"long", trade.SideBuy, trade.SideSell, 10.01, 100.10, 119.88, .5005, .5994, 196.7001},
		{"short", trade.SideSell, trade.SideBuy, 9.99, 99.90, 120.12, .4995, .6006, -203.3001},
	} {
		t.Run(tc.direction, func(t *testing.T) {
			ctx := t.Context()
			now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
			var bars []marketdata.Candle
			for i, px := range []float64{98, 100, 120} {
				bars = append(bars, marketdata.Candle{Time: now.Unix() + int64(i)*60, Open: px, High: px, Low: px, Close: px, Volume: 100})
			}
			capital, slip, taker := 10000.0, 10.0, 5.0
			long := tc.direction == "long"
			spec := fasedscript.StrategySpec{
				SizePct: tc.pct, Long: []bool{long}, Short: []bool{!long},
				ExitLong: []bool{false, long}, ExitShort: []bool{false, !long},
			}
			metrics, trades, _ := quantlab.Simulate(bars, spec, quantlab.BacktestConfig{
				InitialCapital: capital, Leverage: 1, SlippageBps: slip, TakerFeeBps: taker,
			})
			if len(trades) != 1 || trades[0].Side != tc.direction || trades[0].ExitReason != "signal" {
				t.Fatalf("unexpected simulation: %+v", trades)
			}
			q := trades[0]
			bar := 1
			s, err := trade.NewService(trade.Config{
				DataDir: t.TempDir(), Now: func() time.Time { return now },
				MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
					return bars[:bar+1], nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err = s.UpdatePaperAccount(ctx, trade.PaperAccountUpdate{InitialCapitalUSD: &capital, SlippageBps: &slip, TakerFeeBps: &taker}); err != nil {
				t.Fatal(err)
			}
			for i, side := range []string{tc.open, tc.close} {
				bar = i + 1
				now = time.Unix(bars[bar].Time, 0).UTC()
				p, e := s.SubmitOrder(ctx, trade.OrderRequest{
					Venue: marketdata.VenueHyperliquid, Symbol: "BTC", ExecutionMode: "paper",
					Strategy: trade.StrategyMarket, Side: side, Quantity: 10,
					Leverage: 1, MarginMode: "isolated", ReduceOnly: i == 1,
				})
				if e != nil || !p.Simulated || p.Status != trade.StatusFilled {
					t.Fatalf("leg %d: %s %v", i, p.Status, e)
				}
			}
			snap, err := s.GetSnapshot(ctx)
			if err != nil || snap.PaperAccount == nil || len(snap.PaperFills) != 2 ||
				len(snap.PaperPositions) != 1 || snap.PaperPositions[0].Status != "closed" || snap.PaperAccount.OpenPositionsCount != 0 {
				t.Fatalf("paper close: fills=%d positions=%d err=%v", len(snap.PaperFills), len(snap.PaperPositions), err)
			}
			entry, exit := snap.PaperFills[0], snap.PaperFills[1]
			if entry.ReduceOnly {
				entry, exit = exit, entry
			}
			if entry.Side != tc.open || exit.Side != tc.close || entry.ReduceOnly || !exit.ReduceOnly ||
				entry.Liquidity != "taker" || exit.Liquidity != "taker" ||
				entry.CreatedAt != q.EntryTime || exit.CreatedAt != q.ExitTime {
				t.Fatalf("different execution: %+v %+v %+v", entry, exit, q)
			}
			check := func(name string, want float64, values ...float64) {
				t.Helper()
				for _, v := range values {
					if math.IsNaN(v) || math.Abs(v-want) > 1e-8 {
						t.Errorf("%s want %.9f got %v", name, want, values)
						return
					}
				}
			}
			a := snap.PaperAccount
			check("quantity", 10, q.Qty, entry.Quantity, exit.Quantity)
			check("entry", tc.entry, q.EntryPrice, entry.Price)
			check("exit", tc.exit, q.ExitPrice, exit.Price)
			check("entry fee", tc.entryFee, entry.FeeUSD)
			check("exit fee", tc.exitFee, exit.FeeUSD)
			check("fees", tc.entryFee+tc.exitFee, q.FeeUSD, metrics.TotalFeesUSD, a.TotalFeesUSD)
			check("funding", 0, q.FundingUSD, metrics.TotalFundingUSD, a.TotalFundingUSD)
			check("net", tc.net, q.PnLUSD, metrics.FinalEquity-capital, a.CashUSD-capital, a.EquityUSD-capital)
		})
	}
}
