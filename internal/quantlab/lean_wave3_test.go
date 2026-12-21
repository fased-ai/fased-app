package quantlab

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func wave3SyntheticCandles(n int) []marketdata.Candle {
	out := make([]marketdata.Candle, n)
	base := int64(1795000000)
	price := 100.0
	for i := 0; i < n; i++ {
		delta := 0.35
		if i%9 == 0 {
			delta = -1.1
		} else if i%5 == 0 {
			delta = 0.9
		}
		open := price
		closeP := price + delta
		high := max(open, closeP) + 0.6
		low := min(open, closeP) - 0.5
		out[i] = marketdata.Candle{
			Time:   base + int64(i)*3600,
			Open:   open,
			High:   high,
			Low:    low,
			Close:  closeP,
			Volume: 120 + float64(i%10)*15,
		}
		price = closeP
	}
	return out
}

func TestWave3GetScriptResolveProgramAndEvalGuards(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	candles := wave3SyntheticCandles(120)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return time.Unix(candles[len(candles)-1].Time+3600, 0).UTC() },
		MarketReader: func(_ context.Context, _, _, _ string, limit int) ([]marketdata.Candle, error) {
			if limit < len(candles) {
				return candles[:limit], nil
			}
			return candles, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// Seeded built-in scripts are retrievable via GetScript.
	scripts, err := svc.ListScripts(ctx)
	if err != nil || len(scripts) == 0 {
		t.Fatalf("expected seeded scripts, got %d (err=%v)", len(scripts), err)
	}
	got, found, err := svc.GetScript(ctx, scripts[0].ID)
	if err != nil || !found || got.ID != scripts[0].ID {
		t.Fatalf("GetScript(%s) = (%+v, %v, %v)", scripts[0].ID, got, found, err)
	}
	if _, foundMissing, err := svc.GetScript(ctx, "does-not-exist-script"); err != nil || foundMissing {
		t.Fatalf("expected missing script (found=false, err=nil), got found=%v err=%v", foundMissing, err)
	}

	// resolveProgram rejects path traversal IDs and missing IDs fail-closed.
	if _, _, _, err := svc.resolveProgram(ctx, "../escape", ""); err == nil {
		t.Fatal("expected ValidateSafeID error for path traversal scriptID")
	}
	if _, _, _, err := svc.resolveProgram(ctx, "missing-id-123", ""); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing script, got %v", err)
	}
	// Inline source compiles directly without DB lookup.
	id, _, prog, err := svc.resolveProgram(ctx, "", `const m = ema(close, 5); plot("m", m);`)
	if err != nil || id != "inline" || prog == nil {
		t.Fatalf("resolveProgram inline failed: id=%q prog=%v err=%v", id, prog, err)
	}
	// Inline invalid syntax surfaces compile error cleanly.
	if _, _, _, err := svc.resolveProgram(ctx, "", `import fs from "fs";`); err == nil {
		t.Fatal("expected sandbox compile rejection on inline import")
	}

	// EvaluateIndicator succeeds on inline source and rejects <30 candles cleanly.
	res, err := svc.EvaluateIndicator(ctx, EvalIndicatorRequest{
		Source:   `const m = ema(close, 5); plot("m", m);`,
		Venue:    marketdata.VenueHyperliquid,
		Symbol:   "BTC",
		Interval: "1h",
		Limit:    80,
	})
	if err != nil || res.BarCount != 80 || len(res.Plots) != 1 {
		t.Fatalf("EvaluateIndicator inline failed: bars=%d plots=%d err=%v", res.BarCount, len(res.Plots), err)
	}

	// Service with nil MarketReader fails closed.
	nilSvc, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewService(nil reader): %v", err)
	}
	defer nilSvc.Close()
	if _, err := nilSvc.EvaluateIndicator(ctx, EvalIndicatorRequest{
		Source:   `plot("c", close);`,
		Venue:    marketdata.VenueHyperliquid,
		Symbol:   "BTC",
		Interval: "1h",
	}); err == nil {
		t.Fatal("expected nil MarketReader error")
	}

	// Service returning < 30 candles fails closed.
	shortSvc, err := NewService(Config{
		DataDir: t.TempDir(),
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return candles[:12], nil
		},
	})
	if err != nil {
		t.Fatalf("NewService(short): %v", err)
	}
	defer shortSvc.Close()
	if _, err := shortSvc.EvaluateIndicator(ctx, EvalIndicatorRequest{
		Source:   `plot("c", close);`,
		Venue:    marketdata.VenueHyperliquid,
		Symbol:   "BTC",
		Interval: "1h",
	}); err == nil {
		t.Fatal("expected <30 candles error")
	}
}

func TestIndicatorChartBarsNeverFallback(t *testing.T) {
	svc, err := NewService(Config{DataDir: t.TempDir(), MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
		t.Fatal("chart evaluation requested a separate feed")
		return nil, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	bars := make([]marketdata.Candle, 40)
	for i := range bars {
		bars[i] = marketdata.Candle{Time: int64(i+1) * 60, Open: 100, High: 105, Low: 95, Close: 102, Volume: 3}
	}
	req := EvalIndicatorRequest{Source: `plot("c", close);`, Symbol: "BTC", Interval: "1m", ChartBars: bars}
	res, err := svc.EvaluateIndicator(t.Context(), req)
	if err != nil || res.BarCount != 40 || res.Times[39] != 2400 || res.Venue != "chart" {
		t.Fatalf("did not evaluate chart series: %+v %v", res, err)
	}
	for _, bad := range [][]marketdata.Candle{{}, bars[:29], append(bars, bars[0]), make([]marketdata.Candle, 321)} {
		req.ChartBars = bad
		if _, err := svc.EvaluateIndicator(t.Context(), req); err == nil {
			t.Fatal("invalid chart data accepted")
		}
	}
	bars[1].High = 99
	req.ChartBars = bars
	if _, err := svc.EvaluateIndicator(t.Context(), req); err == nil {
		t.Fatal("invalid OHLC accepted")
	}
}
