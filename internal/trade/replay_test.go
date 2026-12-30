package trade

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestReplayPaperDecisionClock(t *testing.T) {
	const start = 1800000000
	now := time.Unix(start, 0)
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now },
		MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
			return []marketdata.Candle{{Time: start - 60, Open: 100, High: 100, Low: 100, Close: 100}, {Time: start + 60, Open: 900, High: 900, Low: 900, Close: 900}}, nil
		},
		LiveExecutor: func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
			t.Fatal("paper reached live dispatch")
			return LiveExecReceipt{}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, e := s.SubmitOrder(t.Context(), OrderRequest{Venue: "hyperliquid", AccountID: "paper", Symbol: "BTC", Interval: "1m", ExecutionMode: "paper", Strategy: StrategyMarket, Side: SideBuy, Quantity: 0.1})
	if e != nil || p.MarkPrice != 100 {
		t.Fatalf("paper used %.2f, want 100: %v", p.MarkPrice, e)
	}
	if _, e = s.ProcessTick(t.Context(), "hyperliquid", "BTC", 999, start+60); e == nil {
		t.Error("future tick admitted")
	}
}

func TestReplayDepthModelGuard(t *testing.T) {
	for _, mode := range []string{"live", "paper"} {
		var r OrderRequest
		if e := json.Unmarshal([]byte(`{"venue":"hyperliquid","accountId":"abc","side":"buy","symbol":"BTC","quantity":1,"paperModel":"depth"}`), &r); e != nil {
			t.Fatal(e)
		}
		r.ExecutionMode = mode
		if mode == "paper" {
			r.AccountID = "paper"
			r.Strategy = StrategyTrailingATR
			r.ATRMultiplier = 2
		}
		if _, e := NormalizeOrderRequest(r); e == nil {
			t.Errorf("model accepted for %s %s", mode, r.Strategy)
		}
	}
}

func TestReplayDepthPaperFills(t *testing.T) {
	now := time.Unix(1800000000, 0)
	const venue = "lighter_testnet"
	instrument := marketdata.Instrument{Venue: venue, Symbol: "BTC", TickSize: .5, LotSize: .1}
	book := marketdata.OrderBookSnapshot{Venue: venue, Symbol: "BTC", Source: venue, Quality: "sampled", Time: now.UnixMilli(), Bids: []marketdata.OrderBookLevel{{Price: 99, Size: 1}}, Asks: []marketdata.OrderBookLevel{{Price: 100, Size: .2}, {Price: 101, Size: .3}}}
	config := Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, DepthReader: func(_ context.Context, v, sym string) (marketdata.Instrument, marketdata.OrderBookSnapshot, error) {
		if v != venue || sym != "BTC" {
			t.Fatal("depth routed to wrong market")
		}
		return instrument, book, nil
	}, LiveExecutor: func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		t.Fatal("live execution")
		return LiveExecReceipt{}, nil
	}}
	open := func() *Service {
		svc, e := NewService(config)
		if e != nil {
			t.Fatal(e)
		}
		return svc
	}
	svc := open()
	r := OrderRequest{PaperModel: "depth", ExecutionMode: "paper", Venue: venue, Symbol: "BTC", Side: "buy", Quantity: 1, Strategy: "market"}
	submit := func() (OrderPlan, error) { return svc.SubmitOrder(t.Context(), r) }
	saved := book
	for _, mutate := range []func(){
		func() { book.AvailableAtMs = now.UnixMilli() + 1 },
		func() { book.AvailableAtMs = book.Time - 1 },
		func() { book.Quality = "sequence-verified"; book.Sequence = 0 },
		func() { book.Time++ }, func() { book.Time -= 3001 }, func() { book.Source = "sequence-gap" }, func() { book.Symbol = "ETH" }, func() { book.Venue = "lighter" }, func() { book.Asks = nil }, func() { book.Bids = []marketdata.OrderBookLevel{{Price: 100, Size: 1}} }, func() { book.Asks = []marketdata.OrderBookLevel{{Price: 100.01, Size: 1}} }, func() { book.Asks = []marketdata.OrderBookLevel{{Price: 101, Size: 1}, {Price: 100, Size: 1}} }} {
		mutate()
		if _, e := submit(); e == nil {
			t.Errorf("accepted invalid book: %+v", book)
		}
		book = saved
	}
	r.Quantity = .31
	if _, e := submit(); e == nil {
		t.Fatal("allowed fractional lot")
	}
	r.Quantity = 1
	r.TimeInForce = "fok"
	if p, e := submit(); e != nil || p.Status != StatusCancelled || p.FilledQty != 0 {
		t.Fatalf("FOK %+v %v", p, e)
	}
	r.TimeInForce = "ioc"
	p, e := submit()
	if e != nil || p.FilledQty != .5 || p.AvgFillPrice != 100.6 || p.Depth == nil || p.Depth.AvailableAtMs != now.UnixMilli() || p.Status != StatusCancelled || p.FeeUSD <= 0 {
		t.Fatalf("partial %+v %v", p, e)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	svc = open()
	defer svc.Close()
	snap, e := svc.GetSnapshot(t.Context())
	if e != nil || len(snap.PaperPositions) != 1 || len(snap.PaperFills) != 1 || snap.Policy.Simulation.Paper.DailyNotionalUSD != 50.3 {
		t.Fatalf("recovery/accounting error %v", e)
	}
	r.Strategy = "limit"
	r.EntryPrice = 100
	r.Quantity = .4
	if p, e := submit(); e != nil || p.FilledQty != .2 || p.AvgFillPrice != 100 {
		t.Fatalf("limit depth %+v %v", p, e)
	}
	r.Side = "sell"
	r.EntryPrice = 99
	r.Quantity = .2
	r.ReduceOnly = true
	if p, e := submit(); e != nil || p.AvgFillPrice != 99 || p.Status != StatusFilled {
		t.Fatalf("bid fill %+v %v", p, e)
	}
	r.Side, r.ReduceOnly, r.Quantity, r.Strategy, r.EntryPrice = "buy", false, .5, "market", 0
	if e = json.Unmarshal([]byte("{\"paperAheadQty\":0.2,\"paperDelayMs\":10}"), &r); e != nil {
		t.Fatal(e)
	}
	start := time.Now()
	if p, e := submit(); e != nil || p.FilledQty < .299999999 || p.FilledQty > .300000001 || p.AvgFillPrice != 101 || time.Since(start) < 10*time.Millisecond {
		t.Errorf("depth stress filled=%v price=%v err=%v", p.FilledQty, p.AvgFillPrice, e)
	}

}

func TestReplayForwardPaperCausality(t *testing.T) {
	for _, path := range []string{"prior wick", "late tick", "late mids", "late mark", "late stop"} {
		t.Run(path, func(t *testing.T) {
			const start = int64(1800000030)
			now := time.Unix(start, 0)
			ctx := t.Context()
			s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
				return []marketdata.Candle{{Time: start - 30, AvailableAt: start, Open: 100, High: 105, Low: 90, Close: 100}}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			req := OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Interval: "1m", Mode: ModeManual, AccountID: "paper", ExecutionMode: "paper", Side: SideBuy, Quantity: 1, Strategy: StrategyLimit, EntryPrice: 95}
			position := path == "late mark" || path == "late stop"
			if position {
				req.Strategy = StrategyMarket
				req.EntryPrice = 0
				req.StopPrice = 92
			}
			plan, e := s.SubmitOrder(ctx, req)
			if e != nil || !position && plan.Status != StatusActive {
				t.Fatalf("submit: %v %v", plan.Status, e)
			}
			now = now.Add(3 * time.Second)
			if position {
				if _, e = s.ProcessTick(ctx, req.Venue, req.Symbol, 103, start+2); e != nil {
					t.Fatal(e)
				}
			}
			switch path {
			case "prior wick":
				_, e = s.EvaluateActive(ctx)
			case "late tick":
				_, e = s.ProcessTick(ctx, req.Venue, req.Symbol, 93, start-1)
			case "late mids":
				_, e = s.ProcessAllMids(ctx, req.Venue, map[string]float64{"BTC": 93}, start-1)
			case "late mark":
				_, e = s.ProcessAllMids(ctx, req.Venue, map[string]float64{"BTC": 101}, start+1)
			case "late stop":
				_, e = s.ProcessTick(ctx, req.Venue, req.Symbol, 90, start+1)
			}
			if e != nil {
				t.Fatal(e)
			}
			rows, e := s.ListPaperPositions(ctx, "open", 10)
			if e != nil {
				t.Fatal(e)
			}
			if position {
				if len(rows) != 1 || rows[0].MarkPrice != 103 || rows[0].UpdatedAt != start+2 {
					t.Fatalf("out-of-order tick changed position: %v", len(rows))
				}
			} else {
				if len(rows) != 0 {
					t.Fatalf("filled from before order creation at %v", rows[0].OpenedAt)
				}
				if n, e := s.ProcessTick(ctx, req.Venue, req.Symbol, 93, start+3); e != nil || n == 0 {
					t.Fatalf("fresh crossing: %d %v", n, e)
				}
			}
		})
	}
}

func TestTradingFreshnessBeforeDispatch(t *testing.T) {
	const now = 1800000000
	bar := func(age int64) marketdata.Candle {
		return marketdata.Candle{Time: now - age, Open: 101, High: 102, Low: 100, Close: 101}
	}
	for _, tc := range []struct {
		name string
		rows []marketdata.Candle
	}{
		{"outage", []marketdata.Candle{bar(960)}},
		{"gap", []marketdata.Candle{bar(180), bar(60)}},
		{"future", []marketdata.Candle{bar(-60)}},
		{"unknown", []marketdata.Candle{bar(now)}},
		{"empty", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			var evals, dispatch int
			s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(now, 0) },
				MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) { return tc.rows, nil },
				ScriptEvaluator: func(context.Context, TradeBot, []marketdata.Candle) (string, string, string, error) {
					evals++
					return "buy", "buy", "", nil
				},
				LiveExecutor: func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
					dispatch++
					return LiveExecReceipt{}, context.Canceled
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			_, _, _, _, err = s.StrategySignal(ctx, TradeBot{Venue: "hyperliquid", Symbol: "BTC", Interval: "1m"}, "testnet")
			if evals != 0 || err == nil && len(tc.rows) > 0 {
				t.Errorf("invalid history reached strategy: %d %v", evals, err)
			}
			req := OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Interval: "1m", AccountID: "paper", ExecutionMode: "paper", Strategy: StrategyMarket, Side: SideBuy, Quantity: .1, EntryPrice: 101}
			if _, e := s.SubmitOrder(ctx, req); e == nil {
				t.Error("invalid price accepted for Paper")
			} else if !strings.Contains(e.Error(), "BTC") || !strings.Contains(e.Error(), "hyperliquid") || !strings.Contains(e.Error(), "Data Health") {
				t.Errorf("no recovery action: %v", e)
			}
			req.AccountID, req.ExecutionMode = "venue:hl_1", "live"
			if _, e := s.SubmitOrder(ctx, req); e == nil || dispatch != 0 {
				t.Errorf("invalid price reached executor: %d %v", dispatch, e)
			}
		})
	}
}

func TestTradingOutageKeepsExits(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1800000000, 0)
	var outage bool
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now },
		MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
			if outage {
				return nil, context.DeadlineExceeded
			}
			return []marketdata.Candle{{Time: now.Unix(), Open: 101, High: 102, Low: 100, Close: 101}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Interval: "1m", AccountID: "paper", ExecutionMode: "paper", Strategy: StrategyMarket, Side: SideBuy, Quantity: .1}
	if _, err = s.SubmitOrder(ctx, r); err != nil {
		t.Fatal(err)
	}
	r.Strategy, r.EntryPrice = StrategyLimit, 50
	p, err := s.SubmitOrder(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	outage = true
	if _, err = s.CancelPlan(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ReversePaperPosition(ctx, "BTC"); err == nil {
		t.Fatal("outage opened a reverse position")
	}
	if n, e := s.FlattenAllPaperPositions(ctx, "outage"); n != 1 || e != nil {
		t.Fatalf("flatten: %d %v", n, e)
	}
}
