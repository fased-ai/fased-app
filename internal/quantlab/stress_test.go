package quantlab

import (
	"context"
	"math"
	"testing"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func makeTrendAndCycleCandles(n int) []marketdata.Candle {
	out := make([]marketdata.Candle, n)
	px := 100.0
	baseTime := int64(1700000000)
	for i := 0; i < n; i++ {
		wave := math.Sin(float64(i)*0.22)*2.4 + math.Cos(float64(i)*0.07)*1.1
		drift := 0.14
		open := px
		closePx := math.Max(10.0, open+drift+wave*0.35)
		high := math.Max(open, closePx) + 0.6
		low := math.Max(5.0, math.Min(open, closePx)-0.6)
		out[i] = marketdata.Candle{
			Time:   baseTime + int64(i)*3600,
			Open:   open,
			High:   high,
			Low:    low,
			Close:  closePx,
			Volume: 1000 + float64(i%25)*40,
		}
		px = closePx
	}
	return out
}

const stressTestScript = `
const fast = input("fast", 5, 3, 12, 3);
const slow = input("slow", 18, 12, 30, 6);
const ef = ema(close, fast);
const es = ema(close, slow);
strategy({ long: crossover(ef, es), exitLong: crossunder(ef, es), stopLossPct: 6, takeProfitPct: 12 });
`

func TestPR6F2_RunWalkForward_ExpandingAndRolling(t *testing.T) {
	candles := makeTrendAndCycleCandles(360)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		MarketReader: func(ctx context.Context, venue, symbol, interval string, limit int) ([]marketdata.Candle, error) {
			return candles, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	ctx := context.Background()
	expRes, err := svc.RunWalkForward(ctx, WalkForwardRequest{
		Source:     stressTestScript,
		Folds:      4,
		TrainRatio: 0.60,
		Mode:       "expanding",
		Objective:  "sharpe",
		Config: BacktestConfig{
			Venue:          "hyperliquid",
			Symbol:         "BTC",
			Interval:       "1h",
			InitialCapital: 10000,
			FeeBps:         5,
			SlippageBps:    2,
		},
	})
	if err != nil {
		t.Fatalf("RunWalkForward expanding failed: %v", err)
	}
	if len(expRes.Folds) != 4 {
		t.Fatalf("expected 4 folds, got %d", len(expRes.Folds))
	}
	if len(expRes.StitchedEquity) < 20 {
		t.Fatalf("expected stitched equity curve, got %d pts", len(expRes.StitchedEquity))
	}
	if expRes.StabilityScore < 0 || expRes.StabilityScore > 100 {
		t.Fatalf("stability score out of range: %v", expRes.StabilityScore)
	}
	// Verify strictly chronological non-overlapping OOS folds & expanding train sizes.
	for i := 1; i < len(expRes.Folds); i++ {
		if expRes.Folds[i].TestStartSec <= expRes.Folds[i-1].TestEndSec {
			t.Fatalf("fold %d overlaps previous OOS window", i+1)
		}
		if expRes.Folds[i].TrainBars <= expRes.Folds[i-1].TrainBars {
			t.Fatalf("expanding train bars did not grow: fold %d (%d) <= fold %d (%d)", i+1, expRes.Folds[i].TrainBars, i, expRes.Folds[i-1].TrainBars)
		}
	}

	rollRes, err := svc.RunWalkForward(ctx, WalkForwardRequest{
		Source:     stressTestScript,
		Folds:      4,
		TrainRatio: 0.60,
		Mode:       "rolling",
		Objective:  "calmar",
		Config: BacktestConfig{
			Venue:          "hyperliquid",
			Symbol:         "BTC",
			Interval:       "1h",
			InitialCapital: 10000,
		},
	})
	if err != nil {
		t.Fatalf("RunWalkForward rolling failed: %v", err)
	}
	if rollRes.Mode != "rolling" || len(rollRes.Folds) != 4 {
		t.Fatalf("unexpected rolling result: mode=%s folds=%d", rollRes.Mode, len(rollRes.Folds))
	}
	if rollRes.Folds[1].TrainBars != rollRes.Folds[0].TrainBars {
		t.Fatalf("rolling train window should remain fixed width: %d vs %d", rollRes.Folds[0].TrainBars, rollRes.Folds[1].TrainBars)
	}
}

func TestPR6F2_RunMonteCarlo_MethodsAndDeterminism(t *testing.T) {
	candles := makeTrendAndCycleCandles(420)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		MarketReader: func(ctx context.Context, venue, symbol, interval string, limit int) ([]marketdata.Candle, error) {
			return candles, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	ctx := context.Background()
	req := MonteCarloRequest{
		Source:           stressTestScript,
		Iterations:       300,
		Method:           "iid_bootstrap",
		RuinThresholdPct: 40,
		Seed:             777,
		Config: BacktestConfig{
			Venue:          "hyperliquid",
			Symbol:         "BTC",
			Interval:       "1h",
			InitialCapital: 10000,
		},
	}
	res1, err := svc.RunMonteCarlo(ctx, req)
	if err != nil {
		t.Fatalf("RunMonteCarlo iid_bootstrap failed: %v", err)
	}
	res2, err := svc.RunMonteCarlo(ctx, req)
	if err != nil {
		t.Fatalf("RunMonteCarlo repeat failed: %v", err)
	}
	if res1.FinalEquity.P50 != res2.FinalEquity.P50 || res1.MaxDrawdownPct.P95 != res2.MaxDrawdownPct.P95 {
		t.Fatalf("Monte Carlo not deterministic for identical seed: %+v vs %+v", res1.FinalEquity, res2.FinalEquity)
	}
	if res1.FinalEquity.P5 > res1.FinalEquity.P50 || res1.FinalEquity.P50 > res1.FinalEquity.P95 {
		t.Fatalf("invalid percentile ordering: %+v", res1.FinalEquity)
	}
	if len(res1.EquityBands) < 3 || len(res1.DrawdownBreaches) != 5 || len(res1.ReturnHistogram) == 0 {
		t.Fatalf("incomplete Monte Carlo output: bands=%d breaches=%d hist=%d", len(res1.EquityBands), len(res1.DrawdownBreaches), len(res1.ReturnHistogram))
	}

	// Shuffle preserves exact final equity across all paths while varying drawdown path.
	req.Method = "shuffle"
	shuf, err := svc.RunMonteCarlo(ctx, req)
	if err != nil {
		t.Fatalf("RunMonteCarlo shuffle failed: %v", err)
	}
	if math.Abs(shuf.FinalEquity.P5-shuf.FinalEquity.P95) > 0.05 {
		t.Fatalf("shuffle should preserve commutative final equity: p5=%v p95=%v", shuf.FinalEquity.P5, shuf.FinalEquity.P95)
	}

	// Block bootstrap should also run cleanly.
	req.Method = "block_bootstrap"
	req.BlockSize = 3
	blk, err := svc.RunMonteCarlo(ctx, req)
	if err != nil {
		t.Fatalf("RunMonteCarlo block_bootstrap failed: %v", err)
	}
	if blk.Method != "block_bootstrap" || blk.Iterations != 300 {
		t.Fatalf("unexpected block_bootstrap metadata: %+v", blk)
	}
}
