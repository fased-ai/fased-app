package workflows

import (
	"context"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"testing"
	"time"
)

func TestStrategyPinnedWindow(t *testing.T) {
	now := func() time.Time { return time.Unix(1800000012, 0) }
	ctx := t.Context()
	md, err := marketdata.NewService(marketdata.Config{DataDir: t.TempDir(), FixtureMode: true, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	defer md.Close()
	lab, err := quantlab.NewService(quantlab.Config{DataDir: t.TempDir(), Now: now, CandleReader: func(ctx context.Context, q marketdata.CandleQuery) ([]marketdata.Candle, error) {
		page, e := md.GetCandlesWithOptions(ctx, q)
		return page.Candles, e
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	rt := Runtime{Now: now, Market: func() (*marketdata.Service, error) { return md, nil }, Lab: func() (*quantlab.Service, error) { return lab, nil }}
	script, ok, err := lab.GetScript(ctx, "vwap-mean-reversion")
	if err != nil || !ok {
		t.Fatal(err)
	}
	for _, n := range []int{120, 240} {
		bars, err := md.ClosedWindow(ctx, "hyperliquid", "BTC", "5m", now().Unix(), n)
		if err != nil || len(bars) != n {
			t.Fatal(err, len(bars))
		}
		bt, err := lab.RunBacktest(ctx, quantlab.BacktestRequest{ScriptID: script.ID, Config: quantlab.BacktestConfig{Venue: "hyperliquid", Symbol: "BTC", Interval: "5m", Limit: n}})
		if err != nil {
			t.Fatal(err)
		}
		signal := ""
		for _, d := range bt.Decisions {
			if d.At == bt.DecisionTime {
				signal = d.Signal
			}
		}
		frame := &reviewFrame{bars: bars, replay: true, scripts: map[string]quantlab.ScriptRecord{script.ID: script}}
		for _, c := range []context.Context{ctx, context.WithValue(ctx, reviewFrameKey{}, frame)} {
			output := map[string]any{}
			_, _, _, err := rt.evalWorkflowFasedScriptCondition(c, tasks.Task{}, "signal", map[string]any{"interval": "5m", "limit": float64(n)}, script.ID, false, output)
			if err != nil || output["strategySignal"] != signal || output["candleCount"] != n || output["barTime"] != bt.DecisionTime-300 || output["scriptDigest"] != bt.StrategyID {
				t.Fatal(err, n, signal, bt.DecisionTime, output)
			}
		}
	}
}
