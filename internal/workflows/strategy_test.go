package workflows

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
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
		for _, params := range []map[string]float64{nil, {"period": 14, "zEntry": 1.2}} {
			cfg := map[string]any{"interval": "5m", "limit": float64(n)}
			if params != nil {
				cfg["params"] = map[string]any{"period": params["period"], "zEntry": params["zEntry"]}
			}
			bars, err := md.ClosedWindow(ctx, "hyperliquid", "BTC", "5m", now().Unix(), n)
			if err != nil || len(bars) != n {
				t.Fatal(err, len(bars))
			}
			bt, err := lab.RunBacktest(ctx, quantlab.BacktestRequest{ScriptID: script.ID, Config: quantlab.BacktestConfig{Venue: "hyperliquid", Symbol: "BTC", Interval: "5m", Limit: n, Params: params}})
			if err != nil {
				t.Fatal(err)
			}
			signal := ""
			for _, d := range bt.Decisions {
				if d.At == bt.DecisionTime {
					signal = d.Signal
				}
			}
			evaluated, err := evaluateStrategy(ctx, script, bars, cfg)
			if err != nil {
				t.Fatal(err)
			}
			expected := map[int64]string{}
			for _, d := range bt.Decisions {
				expected[d.At] = d.Signal
			}
			for i, bar := range bars {
				if got, want := evaluated.Strategy.SignalAt(i), expected[bar.Time+300]; got != want {
					t.Fatalf("first difference at %d, workflow %q backtest %q", bar.Time, got, want)
				}
			}
			if params != nil && n == 240 {
				cfg["scriptId"] = script.ID
				checkScheduledDecision(t, rt, cfg, bt, signal)
			}
			frame := &reviewFrame{bars: bars, replay: true, scripts: map[string]quantlab.ScriptRecord{script.ID: script}}
			for _, c := range []context.Context{ctx, context.WithValue(ctx, reviewFrameKey{}, frame)} {
				output := map[string]any{}
				_, _, _, err := rt.evalWorkflowFasedScriptCondition(c, tasks.Task{}, "signal", cfg, script.ID, false, output)
				resolved, _ := output["strategyParams"].(map[string]float64)
				if err != nil || !maps.Equal(resolved, bt.Params) || output["strategySignal"] != signal || output["candleCount"] != n || output["barTime"] != bt.DecisionTime-300 || output["scriptDigest"] != bt.StrategyID {
					t.Fatal(err, n, signal, bt.DecisionTime, output)
				}
			}
		}
	}
	for _, bad := range []any{nil, "ignored", map[string]any{"period": nil}, map[string]any{"unknown": 12.0}, map[string]any{"period": 2000.0}} {
		_, _, _, err := rt.evalWorkflowFasedScriptCondition(ctx, tasks.Task{}, "signal", map[string]any{"interval": "5m", "params": bad}, script.ID, false, map[string]any{})
		if err == nil {
			t.Errorf("silently replaced invalid strategy params %v", bad)
		}
	}
}

// Run the saved graph through the scheduler after a cold reopen. The only
// output is a Paper signal. There is no order node or provider.
func checkScheduledDecision(t *testing.T, rt Runtime, cfg map[string]any, bt quantlab.BacktestResult, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var eng *tasks.Engine
	rt.Tasks = func() (*tasks.Engine, error) { return eng, nil }
	conf := tasks.Config{Now: rt.Now, DataDir: t.TempDir(), ScriptSource: rt.ScriptSource, ReadPaperExposure: reviewExposure(rt.Now), DomainRunner: rt.RunGraph}
	var err error
	eng, err = tasks.NewEngine(conf)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	job, err := eng.CreateTask(ctx, tasks.Task{Name: "Pinned Paper", GoalDomain: tasks.GoalTrading, Status: tasks.StatusActive, ScheduleKind: tasks.ScheduleOnce, ExecMode: tasks.ExecStandalone, ExecutionBinding: tasks.ExecutionBinding{Venue: "hyperliquid", Symbol: "BTC"}, WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{
		{ID: "clock", Kind: tasks.NodeKindTrigger, Subtype: "interval"},
		{ID: "rule", Kind: tasks.NodeKindCondition, Subtype: "fasedscript", Config: cfg},
	}, Edges: []tasks.WorkflowEdge{{ID: "evaluate", Source: "clock", Target: "rule", Condition: tasks.EdgeAlways}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = eng.Close(); err != nil {
		t.Fatal(err)
	}
	eng, err = tasks.NewEngine(conf)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	events, stop := eng.Subscribe()
	defer stop()
	eng.Tick(ctx)
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case ev, ok := <-events:
			if !ok {
				t.Fatal("closed before receipt")
			}
			if ev.Event != tasks.RunCompleted || ev.TaskID != job.ID {
				continue
			}
			var receipt struct {
				Context struct {
					StrategyParams               map[string]float64
					StrategySignal, ScriptDigest string
					BarTime                      int64
					CandleCount                  int
				}
			}
			if ev.Run == nil || ev.Run.Status != "completed" || ev.Run.TriggerSource != "scheduler" || json.Unmarshal([]byte(ev.Run.ResultJSON), &receipt) != nil {
				t.Fatal("missing scheduled receipt", ev.Run)
			}
			c := receipt.Context
			if c.StrategySignal != want || c.BarTime+300 != bt.DecisionTime || c.ScriptDigest != bt.StrategyID || c.CandleCount != bt.BarCount || !maps.Equal(c.StrategyParams, bt.Params) {
				t.Fatalf("scheduled observation mismatch %+v", c)
			}
			return
		}
	}
}

func TestAgentBotClassificationGuard(t *testing.T) {
	for _, tc := range []struct {
		p, c     float64
		fallback bool
		want     string
	}{
		{.97, .94, true, "hold"}, {1.1, .94, false, "hold"}, {-.1, .94, false, "hold"},
		{.97, 1.1, false, "hold"}, {.97, math.NaN(), false, "hold"}, {math.Inf(1), .9, false, "hold"},
		{.97, 0, false, "hold"}, {.97, .94, false, "ai_long"}, {.2, .7, false, "ai_short"},
	} {
		rt := Runtime{Classify: func(context.Context, string, decision.EvaluateRequest) (decision.EvaluateResponse, error) {
			return decision.EvaluateResponse{Fallback: tc.fallback, Answers: map[string]decision.Answer{"bullish": {Type: decision.TypeNoul, Noul: &tc.p, Confidence: tc.c}}}, nil
		}}
		got, side, _, err := rt.AgentBot(t.Context(), trade.TradeBot{}, []marketdata.Candle{{Close: 1}, {Close: 2}, {Close: 3}})
		if err != nil || got != tc.want || (got == "hold") != (side == "") {
			t.Errorf("%+v got %s %s %v", tc, got, side, err)
		}
	}
}

func TestStrategyDecisionIntegrity(t *testing.T) {
	ctx := t.Context()
	now := func() time.Time { return time.Unix(1800000012, 0) }
	md, err := marketdata.NewService(marketdata.Config{DataDir: t.TempDir(), FixtureMode: true, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	defer md.Close()
	bars, err := md.ClosedWindow(ctx, "hyperliquid", "BTC", "5m", now().Unix(), 120)
	if err != nil || len(bars) != 120 {
		t.Fatal(len(bars), err)
	}
	lab, err := quantlab.NewService(quantlab.Config{DataDir: t.TempDir(), Now: now, CandleReader: func(context.Context, marketdata.CandleQuery) ([]marketdata.Candle, error) { return bars, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	rt := Runtime{Now: now, Market: func() (*marketdata.Service, error) { return md, nil }, Lab: func() (*quantlab.Service, error) { return lab, nil }}
	const parameterized = `const p = input("p", 6, 2, 10, 1); strategy({long: close > ema(close, p)});`
	for _, tc := range []struct {
		id, src string
		params  map[string]float64
	}{
		{"opposed", `strategy({long: close > 0, short: close > 0});`, nil},
		{"unknown", parameterized, map[string]float64{"removed": 4}},
		{"clamped", parameterized, map[string]float64{"p": 20}},
		{"nonfinite", parameterized, map[string]float64{"p": math.NaN()}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			rec, err := lab.SaveScript(ctx, quantlab.ScriptInput{ID: tc.id, Name: tc.id, Source: tc.src})
			if err != nil {
				t.Fatal(err)
			}
			cfg := map[string]any{"limit": 120.0, "interval": "5m"}
			for k, v := range tc.params {
				cfg["params"] = map[string]any{k: v}
			}
			bt, err := lab.RunBacktest(ctx, quantlab.BacktestRequest{ScriptID: rec.ID, Config: quantlab.BacktestConfig{Interval: "5m", Limit: 120, Params: tc.params}})
			if err == nil {
				t.Errorf("backtest accepted: %d decisions, %d trades", len(bt.Decisions), len(bt.Trades))
			}
			if _, err = lab.EvaluateIndicator(ctx, quantlab.EvalIndicatorRequest{ScriptID: rec.ID, Interval: "5m", Limit: 120, Params: tc.params}); err == nil {
				t.Error("chart accepted")
			}
			frame := &reviewFrame{bars: bars, replay: true, scripts: map[string]quantlab.ScriptRecord{rec.ID: rec}}
			for _, c := range []context.Context{ctx, context.WithValue(ctx, reviewFrameKey{}, frame)} {
				side, match, _, err := rt.evalWorkflowFasedScriptCondition(c, tasks.Task{}, "rule", cfg, rec.ID, false, map[string]any{})
				if err == nil || match || side != "" {
					t.Errorf("workflow accepted: %s %t", side, match)
				}
			}
			if tc.id == "opposed" {
				kind, side, _, err := rt.ScriptBot(ctx, trade.TradeBot{ScriptID: rec.ID, ScriptDigest: rec.SourceDigest}, bars)
				if err == nil || kind != "" || side != "" {
					t.Errorf("bot accepted: %s %s", kind, side)
				}
			}
		})
	}

	// Exact ruleSource outputs from Studio's guided default and visual short edit.
	var dataset string
	for id, src := range map[string]string{
		"guided": `const ef = ema(close, 8);
const es = ema(close, 21);
plot("EF", ef, "accent", "overlay");
strategy({ long: crossover(ef, es), exitLong: crossunder(ef, es), stopLossPct: 2.0 });`,
		"visual": `const ef = ema(close, 6);
const es = ema(close, 21);
plot("EF", ef, "accent", "overlay");
strategy({ short: crossunder(ef, es), exitShort: crossover(ef, es), stopLossPct: 1.5 });`,
	} {
		rec, err := lab.SaveScript(ctx, quantlab.ScriptInput{ID: id, Name: id, Source: src})
		if err != nil {
			t.Fatal(err)
		}
		cfg := quantlab.BacktestConfig{Venue: "hyperliquid", Symbol: "BTC", Interval: "5m", Limit: 120, ToSec: bars[119].Time + 300, FeeBps: 5, SlippageBps: 10}
		zero := 0.0
		cfg.SetCostOverrides(nil, nil, &zero)
		bt, err := lab.RunBacktest(ctx, quantlab.BacktestRequest{ScriptID: rec.ID, Config: cfg})
		if err != nil || bt.DatasetID == "" || (dataset != "" && dataset != bt.DatasetID) || bt.DecisionTime != cfg.ToSec || bt.StrategyID != rec.SourceDigest || len(bt.Decisions) == 0 {
			t.Fatal(id, bt.DatasetID, bt.DecisionTime, len(bt.Decisions), err)
		}
		dataset = bt.DatasetID
		chart, err := lab.EvaluateIndicator(ctx, quantlab.EvalIndicatorRequest{Source: src, Venue: cfg.Venue, Symbol: cfg.Symbol, Interval: cfg.Interval, Limit: 120, ToSec: cfg.ToSec})
		if err != nil || !slices.Equal(chart.Decisions, bt.Decisions) {
			t.Fatal(id, "chart mismatch", err)
		}
		rule := map[string]any{"scriptId": rec.ID, "scriptDigest": rec.SourceDigest, "limit": 120.0, "interval": "5m", "params": map[string]any{}}
		result, err := evaluateStrategy(ctx, rec, bars, rule)
		if err != nil {
			t.Fatal(err)
		}
		signals := map[int64]string{}
		for _, d := range bt.Decisions {
			signals[d.At] = d.Signal
		}
		for i, bar := range bars {
			if got, want := result.Strategy.SignalAt(i), signals[bar.Time+300]; got != want {
				t.Fatalf("%s first difference at %d: %q vs %q", id, bar.Time, got, want)
			}
		}
		// Check the replay prefix ending at each actual decision, including
		// exits. The final bar alone can be a hold in both strategies.
		for _, d := range bt.Decisions {
			end := int((d.At - bars[0].Time) / 300)
			frame := &reviewFrame{bars: bars[:end], replay: true, scripts: map[string]quantlab.ScriptRecord{rec.ID: rec}}
			output := map[string]any{}
			_, matched, _, err := rt.evalWorkflowFasedScriptCondition(context.WithValue(ctx, reviewFrameKey{}, frame), tasks.Task{}, "rule", rule, rec.ID, false, output)
			if err != nil || !matched || output["strategySignal"] != d.Signal || output["barTime"] != d.At-300 {
				t.Fatalf("%s replay mismatch at %d: %v %v", id, d.At, output, err)
			}
		}
		checkScheduledDecision(t, rt, rule, bt, signals[cfg.ToSec])
		t.Log(id, dataset, cfg.ToSec, len(bt.Decisions))
	}
}
