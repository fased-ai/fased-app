package workflows

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

// A scheduled strategy can see only the 120 closed bars. QuantLab alone
// gets the following complete bar. Paper sees its opening quote, unchanged
// through the simulated scheduler delay, with no additional bid/ask spread.
func TestScheduledStrategyPaperFill(t *testing.T) {
	for _, tc := range []struct {
		signal, side string
		delay        int64
		price        float64
	}{
		{"long", trade.SideBuy, 0, 100100}, {"short", trade.SideSell, 12, 99900},
	} {
		t.Run(tc.signal, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			const cutoff int64 = 1800000000
			const quote, qty = 100000.0, 0.01
			now := func() time.Time { return time.Unix(cutoff+tc.delay, 0) }
			dir := t.TempDir()
			md, err := marketdata.NewService(marketdata.Config{DataDir: dir, FixtureMode: true, Now: now})
			if err != nil {
				t.Fatal(err)
			}
			defer md.Close()
			bars, err := md.ClosedWindow(ctx, "hyperliquid", "BTC", "5m", cutoff, 120)
			if err != nil || len(bars) != 120 || bars[119].Time != cutoff-300 {
				t.Fatal("decision window", len(bars), err)
			}
			next := marketdata.Candle{Time: cutoff, Open: quote, High: quote, Low: quote, Close: quote, Volume: 5}
			data := append(bars[:len(bars):len(bars)], next)
			lab, err := quantlab.NewService(quantlab.Config{DataDir: dir, Now: func() time.Time { return time.Unix(cutoff+300, 0) }, CandleReader: func(context.Context, marketdata.CandleQuery) ([]marketdata.Candle, error) { return data, nil }})
			if err != nil {
				t.Fatal(err)
			}
			defer lab.Close()
			rec, err := lab.SaveScript(ctx, quantlab.ScriptInput{ID: "scheduled", Name: "Scheduled", Source: fmt.Sprintf("strategy({%s: time == %d, sizePct: 100});", tc.signal, cutoff-300)})
			if err != nil {
				t.Fatal(err)
			}
			// Compare a fixed quantity: simulator capital sizes at slipped entry;
			// the workflow sizes its USD request at the prior decision close.
			fee, slip, zero := 5.0, 10.0, 0.0
			cfg := quantlab.BacktestConfig{Venue: "hyperliquid", Symbol: "BTC", Interval: "5m", Limit: 121, ToSec: cutoff + 300, InitialCapital: qty * tc.price, Leverage: 1, Pyramiding: 1}
			cfg.SetCostOverrides(&fee, &slip, &zero)
			bt, err := lab.RunBacktest(ctx, quantlab.BacktestRequest{Config: cfg, ScriptID: rec.ID})
			const dataset = "e3501e31b9b7aa749b87388a7064437c9bebf94b8041acb6e4b222e15eb274ce"
			if err != nil || bt.DatasetID != dataset || bt.StrategyID != rec.SourceDigest ||
				bt.BarCount != 121 || len(bt.Decisions) != 1 || bt.Decisions[0].At != cutoff || bt.Decisions[0].Signal != tc.signal || len(bt.Trades) != 1 {
				t.Fatal("backtest", err, bt.DatasetID, bt.StrategyID, bt.BarCount, bt.Decisions, bt.Trades)
			}
			svc, err := trade.NewService(trade.Config{DataDir: dir, Now: now, MarketReader: func(_ context.Context, venue, symbol, iv string, _ int) ([]marketdata.Candle, error) {
				if venue != "hyperliquid" || symbol != "BTC" || iv != "5m" {
					return nil, fmt.Errorf("unexpected market %s %s %s", venue, symbol, iv)
				}
				return []marketdata.Candle{next}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			if _, err = svc.UpdatePaperAccount(ctx, trade.PaperAccountUpdate{TakerFeeBps: &fee, SlippageBps: &slip, FundingRate8hBps: &zero}); err != nil {
				t.Fatal(err)
			}
			var eng *tasks.Engine
			rt := Runtime{
				Now:    now,
				Market: func() (*marketdata.Service, error) { return md, nil },
				Lab:    func() (*quantlab.Service, error) { return lab, nil },
				Trade:  func() (*trade.Service, error) { return svc, nil },
				Tasks:  func() (*tasks.Engine, error) { return eng, nil },
				Review: func(_ context.Context, r trade.OrderRequest) (string, error) {
					if r.ExecutionMode != trade.ExecutionModePaper || r.AccountID != "paper" || r.Side != tc.side || r.Strategy != trade.StrategyMarket {
						return "", errors.New("unexpected order scope")
					}
					return "", nil
				}}
			conf := tasks.Config{Now: func() time.Time { return time.Unix(cutoff, 0) }, DataDir: dir, ScriptSource: rt.ScriptSource, ReadPaperExposure: reviewExposure(now), DomainRunner: rt.Run}
			eng, err = tasks.NewEngine(conf)
			if err != nil {
				t.Fatal(err)
			}
			defer eng.Close()
			job, err := eng.CreateTask(ctx, tasks.Task{
				Name: "Scheduled Paper", Status: tasks.StatusActive, GoalDomain: tasks.GoalTrading, ScheduleKind: tasks.ScheduleOnce, ExecMode: tasks.ExecStandalone,
				ExecutionBinding: tasks.ExecutionBinding{Venue: "hyperliquid", Symbol: "BTC", AccountID: "paper"},
				WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{
					{ID: "start", Kind: tasks.NodeKindTrigger, Subtype: "interval"},
					{ID: "rule", Kind: tasks.NodeKindCondition, Subtype: "fasedscript", Config: map[string]any{"scriptId": rec.ID, "scriptDigest": rec.SourceDigest, "limit": 120.0, "interval": "5m"}},
					{ID: "order", Kind: tasks.NodeKindAction, Subtype: "trade_order", Config: map[string]any{"notionalUsd": qty * bars[119].Close, "interval": "5m", "orderType": "market"}},
				}, Edges: []tasks.WorkflowEdge{{ID: "evaluate", Source: "start", Target: "rule", Condition: tasks.EdgeAlways}, {ID: "route", Source: "rule", Target: "order", Condition: tasks.EdgeOnSignal}}}})
			if err != nil {
				t.Fatal(err)
			}
			if err = eng.Close(); err != nil {
				t.Fatal(err)
			}
			conf.Now = now
			eng, err = tasks.NewEngine(conf)
			if err != nil {
				t.Fatal(err)
			}
			defer eng.Close()
			events, stop := eng.Subscribe()
			defer stop()
			eng.Tick(ctx)
		wait:
			for {
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case ev := <-events:
					if ev.TaskID == job.ID && ev.Event == tasks.RunCompleted {
						if ev.Run == nil || ev.Run.TriggerSource != "scheduler" || ev.Run.Status != "completed" || ev.Run.ActionTaken != "trade_order_routed" {
							t.Fatal("scheduled receipt", ev.Run)
						}
						break wait
					}
				}
			}
			eng.Tick(ctx)
			if err = eng.Close(); err != nil {
				t.Fatal(err)
			}
			st, err := svc.PaperStatement(ctx)
			if err != nil || len(st.Rows) != 1 || len(st.Issues) != 0 {
				t.Fatal("statement", st, err)
			}
			fill, sim := st.Rows[0], bt.Trades[0]
			// QuantLab also closes at the final bar. Remove only that exit fee.
			entryFee := sim.FeeUSD - sim.ExitPrice*sim.Qty*fee/10000
			if fill.Kind != "open" || fill.Side != tc.side || sim.Side != tc.signal ||
				sim.EntryTime != cutoff || fill.Time != sim.EntryTime+tc.delay ||
				math.Abs(fill.Price-tc.price) > 1e-6 || math.Abs(fill.Price-sim.EntryPrice) > 1e-6 ||
				math.Abs(fill.Quantity-qty) > 1e-9 || math.Abs(fill.Quantity-sim.Qty) > 1e-9 ||
				math.Abs(fill.Fee-tc.price*qty*fee/10000) > 1e-6 || math.Abs(fill.Fee-entryFee) > 1e-6 ||
				math.Abs(fill.Cash+fill.Fee) > 1e-6 || sim.FundingUSD != 0 {
				t.Fatal("fill mismatch", fill, sim)
			}
			t.Logf("dataset=%s signal=%d fill=%d quantity=%g price=%g fee=%g", bt.DatasetID, sim.EntryTime, fill.Time, fill.Quantity, fill.Price, fill.Fee)
		})
	}
}

// A quote moves 10 USD against each market order in the 12 seconds
// between the bar boundary and dispatch. No additional spread or funding.
func TestScheduledStrategyPaperExit(t *testing.T) {
	checkScheduledPaperExit(t, false)
}

// The candle model consumes one executable quote per order. Supply the
// ask on entry and bid on exit around a moving midpoint ($4 full spread).
// This exercises real Paper fees and slippage, not order book depth.
func TestScheduledPaperPartialExitRecovery(t *testing.T) {
	checkScheduledPaperExit(t, true)
}

func checkScheduledPaperExit(t *testing.T, interrupted bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	start := int64(1800000600)
	halfSpread := 0.0
	if interrupted {
		start = 1800000000
		halfSpread = 2
	}
	const qty = 0.01
	dir := t.TempDir()
	var clock atomic.Int64
	clock.Store(start + 600)
	now := func() time.Time { return time.Unix(clock.Load(), 0) }
	md, err := marketdata.NewService(marketdata.Config{DataDir: dir, FixtureMode: true, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	defer md.Close()
	bars, err := md.ClosedWindow(ctx, "hyperliquid", "BTC", "5m", start+600, 122)
	if err != nil || len(bars) != 122 || bars[120].Time != start {
		t.Fatal(len(bars), err)
	}
	lab, err := quantlab.NewService(quantlab.Config{DataDir: dir, Now: now, CandleReader: func(context.Context, marketdata.CandleQuery) ([]marketdata.Candle, error) { return bars, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	rec, err := lab.SaveScript(ctx, quantlab.ScriptInput{ID: "roundtrip", Name: "Roundtrip", Source: fmt.Sprintf("strategy({long: time == %d, exitLong: time == %d, sizePct: 100});", start-300, start)})
	if err != nil {
		t.Fatal(err)
	}
	fee, slip, zero := 5.0, 10.0, 0.0
	cfg := quantlab.BacktestConfig{Venue: "hyperliquid", Symbol: "BTC", Interval: "5m", Limit: 122, ToSec: start + 600, InitialCapital: qty * bars[120].Open * 1.001, Leverage: 1, Pyramiding: 1}
	cfg.SetCostOverrides(&fee, &slip, &zero)
	bt, err := lab.RunBacktest(ctx, quantlab.BacktestRequest{Config: cfg, ScriptID: rec.ID})
	if err != nil || len(bt.Trades) != 1 || len(bt.Decisions) != 2 || bt.Decisions[0].Signal != "long" || bt.Decisions[1].Signal != "exit_long" || bt.Trades[0].ExitReason != "signal" {
		t.Fatal(err, bt.Decisions, bt.Trades)
	}
	sim := bt.Trades[0]
	dataset, pnl, fees := "89f17d6e40aa9765b98b1ccd2294ff4d1dfcfdf63931f1967ed2c5e749e4d83f", -17.2128, 0.9259
	if interrupted {
		dataset, pnl, fees = "26e7c2b8f9be2a0971ef432dd9bddd982036d871c3e58046dd8b4c58b67a0d82", 10.8404, 0.9237
	}
	if bt.DatasetID != dataset ||
		bt.StrategyID != rec.SourceDigest || bt.Decisions[0].At != start || bt.Decisions[1].At != start+300 ||
		sim.EntryTime != start || sim.ExitTime != start+300 || sim.PnLUSD != pnl || sim.FeeUSD != fees {
		t.Fatal(bt.DatasetID, sim, bt.Decisions)
	}
	clock.Store(start)
	tradeCfg := trade.Config{DataDir: dir, Now: now, MarketReader: func(_ context.Context, venue, symbol, iv string, _ int) ([]marketdata.Candle, error) {
		i, move := 120, 10.0+halfSpread
		if clock.Load() >= start+300 {
			i, move = 121, -10-halfSpread
		}
		b := bars[i]
		price := b.Open + move
		if price > b.High || price < b.Low || venue != "hyperliquid" || symbol != "BTC" || iv != "5m" {
			return nil, errors.New("invalid quote")
		}
		return []marketdata.Candle{{Time: b.Time, Open: b.Open, High: math.Max(price, b.Open), Low: math.Min(price, b.Open), Close: price}}, nil
	}}
	svc, err := trade.NewService(tradeCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if _, err = svc.UpdatePaperAccount(ctx, trade.PaperAccountUpdate{TakerFeeBps: &fee, SlippageBps: &slip, FundingRate8hBps: &zero}); err != nil {
		t.Fatal(err)
	}
	var eng *tasks.Engine
	rt := Runtime{Now: now, Market: func() (*marketdata.Service, error) { return md, nil }, Lab: func() (*quantlab.Service, error) { return lab, nil }, Trade: func() (*trade.Service, error) { return svc, nil }, Tasks: func() (*tasks.Engine, error) { return eng, nil },
		Review: func(_ context.Context, r trade.OrderRequest) (string, error) {
			if r.ExecutionMode != "paper" || r.AccountID != "paper" || r.Strategy != trade.StrategyMarket {
				return "", errors.New("unexpected order")
			}
			if r.ReduceOnly != (clock.Load() >= start+300) {
				t.Errorf("side=%s reduceOnly=%v", r.Side, r.ReduceOnly)
			}
			return "", nil
		}}
	var calls atomic.Int32
	taskCfg := tasks.Config{DataDir: dir, Now: now, ScriptSource: rt.ScriptSource, ReadPaperExposure: reviewExposure(now),
		DomainRunner: func(ctx context.Context, task tasks.Task, in tasks.RunInput) (tasks.RunOutput, error) {
			calls.Add(1)
			out, err := rt.Run(ctx, task, in)
			if interrupted && clock.Load() == start+312 && err == nil && out.ActionTaken == "trade_order_routed" {
				panic("after Paper commit before task receipt")
			}
			return out, err
		}}
	eng, err = tasks.NewEngine(taskCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	job, err := eng.CreateTask(ctx, tasks.Task{Name: "Round trip", Status: tasks.StatusActive, GoalDomain: tasks.GoalTrading, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300}, ExecMode: tasks.ExecStandalone,
		ExecutionBinding: tasks.ExecutionBinding{Venue: "hyperliquid", Symbol: "BTC", AccountID: "paper"},
		WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{
			{ID: "start", Kind: tasks.NodeKindTrigger, Subtype: "interval"},
			{ID: "rule", Kind: tasks.NodeKindCondition, Subtype: "fasedscript", Config: map[string]any{"scriptId": rec.ID, "scriptDigest": rec.SourceDigest, "limit": 120.0, "interval": "5m"}},
			{ID: "order", Kind: tasks.NodeKindAction, Subtype: "trade_order", Config: map[string]any{"notionalUsd": qty * bars[119].Close, "interval": "5m", "orderType": "market"}},
		}, Edges: []tasks.WorkflowEdge{{ID: "evaluate", Source: "start", Target: "rule", Condition: tasks.EdgeAlways}, {ID: "route", Source: "rule", Target: "order", Condition: tasks.EdgeOnSignal}}}})
	if err != nil {
		t.Fatal(err)
	}
	events, stop := eng.Subscribe()
	defer stop()
	for _, at := range []int64{start + 12, start + 312} {
		clock.Store(at)
		eng.Tick(ctx)
	wait:
		for {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case ev := <-events:
				if ev.TaskID == job.ID && ev.Event == tasks.RunCompleted {
					if interrupted && at == start+312 {
						if ev.Run == nil || ev.Run.Status != "uncertain" {
							t.Fatal(ev.Run)
						}
					} else if ev.Run == nil || ev.Run.Status != "completed" || ev.Run.ActionTaken != "trade_order_routed" {
						t.Fatal(ev.Run)
					}
					break wait
				}
			}
		}
		// RunCompleted precedes the scheduler's deferred in-flight cleanup.
		// Let the worker finish before advancing the clock to the next tick.
		for {
			if _, active := eng.WorkerStatus(); active == 0 {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("scheduler still busy after %d: %v", at, ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
	}
	if interrupted {
		stop()
		if err = eng.Close(); err != nil {
			t.Fatal(err)
		}
		if err = svc.Close(); err != nil {
			t.Fatal(err)
		}
		svc, err = trade.NewService(tradeCfg)
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Close()
		eng, err = tasks.NewEngine(taskCfg)
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		saved, err := eng.Store().GetTask(ctx, job.ID)
		if err != nil || saved.Status != tasks.StatusPaused || saved.NextRunAt != 0 {
			t.Fatal(saved.Status, saved.NextRunAt, err)
		}
		if _, err = eng.RunTaskNow(ctx, job.ID, tasks.RunInput{TriggerSource: "manual"}); err == nil {
			t.Fatal("unresolved exit admitted again")
		}
		clock.Store(start + 612)
		eng.Tick(ctx)
		runs, err := eng.Store().ListRuns(ctx, job.ID, 10)
		if err != nil || len(runs) != 2 || runs[0].Status != "uncertain" || runs[1].Status != "completed" {
			t.Fatal(runs, err)
		}
		if err = eng.Close(); err != nil {
			t.Fatal(err)
		}
		if calls.Load() != 2 {
			t.Fatal("runner calls", calls.Load())
		}
	}
	st, err := svc.PaperStatement(ctx)
	if err != nil || len(st.Rows) != 2 || len(st.Issues) != 0 {
		t.Fatal(err, st)
	}
	open, close := st.Rows[0], st.Rows[1]
	if interrupted {
		// The USD budget buys less BTC after the price rises. No retry
		// or automatic top-up may flatten the unrequested remainder.
		if open.Kind != "open" || close.Kind != "reduce" || open.Position != close.Position || open.Quantity != qty ||
			open.Time != sim.EntryTime+12 || close.Time != sim.ExitTime+12 ||
			math.Abs(open.Price-sim.EntryPrice-12.012) > 1e-5 || math.Abs(close.Price-sim.ExitPrice+11.988) > 1e-5 ||
			math.Abs(close.Quantity-0.00985371428620559) > 1e-10 || math.Abs(close.Remaining-0.00014628571379441) > 1e-10 ||
			open.Fee != 0.458946 || close.Fee != 0.457910 || close.Gross != 11.355497 || math.Abs(open.Cash+close.Cash-10.438641) > 1e-6 {
			t.Fatal(open, close, sim)
		}
		return
	}
	// The decline sizes a fixed USD sale above the position. Only the
	// original lot may close. A second sell fill would open a short.
	if open.Position != close.Position || close.Remaining != 0 || open.Quantity != qty || close.Quantity != qty ||
		open.Fee != 0.467064 || close.Fee != 0.458820 || close.Gross != -16.486953 {
		t.Fatal(open, close)
	}
	if open.Kind != "open" || close.Kind != "close" ||
		open.Time != sim.EntryTime+12 || close.Time != sim.ExitTime+12 ||
		math.Abs(open.Price-sim.EntryPrice-10.01) > 1e-5 || math.Abs(close.Price-sim.ExitPrice+9.99) > 1e-5 ||
		math.Abs(open.Cash+close.Cash-sim.PnLUSD+0.20) > 0.0001 {
		t.Fatal(open, close, sim)
	}
}
