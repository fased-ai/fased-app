package trade

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
)

// Compare equal exposure at an hourly settlement. OHLC cannot reveal the
// order of the two extremes. The simulator chooses the stop when both hit.
func TestPaperDepthFundingAndIntrabarOrder(t *testing.T) {
	const venue = "hyperliquid"
	const settlement int64 = 1800003600
	for _, side := range []string{"buy", "sell"} {
		for _, path := range []string{"stop-first", "target-first", "thin-book", "quarter-hour", "gap-open", "gap-intrabar"} {
			t.Run(side+"/"+path, func(t *testing.T) {
				ctx := t.Context()
				step := int64(3600)
				if path == "quarter-hour" {
					step = 900
				}
				start := settlement - step
				now := time.Unix(start, 0)
				long := side == "buy"
				qty, stop, target := 10.0, 95.0, 105.0
				bids := []marketdata.OrderBookLevel{{Price: 99, Size: 10}}
				asks := []marketdata.OrderBookLevel{{Price: 101, Size: 10}}
				if path == "thin-book" {
					qty = 5
				}
				if long {
					asks = []marketdata.OrderBookLevel{{Price: 99.5, Size: qty / 2}, {Price: 100.5, Size: qty / 2}}
				} else {
					stop, target = target, stop
					bids = []marketdata.OrderBookLevel{{Price: 100.5, Size: qty / 2}, {Price: 99.5, Size: qty / 2}}
				}
				cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, DepthReader: func(context.Context, string, string) (marketdata.Instrument, marketdata.OrderBookSnapshot, error) {
					return marketdata.Instrument{Venue: venue, Symbol: "BTC", TickSize: .5, LotSize: .5}, marketdata.OrderBookSnapshot{Venue: venue, Symbol: "BTC", Source: venue, Quality: "sampled", Time: now.UnixMilli(), Bids: bids, Asks: asks}, nil
				}, LiveExecutor: func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
					t.Fatal("unexpected live execution")
					return LiveExecReceipt{}, nil
				}}
				open := func() *Service {
					s, err := NewService(cfg)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { s.Close() })
					return s
				}
				s := open()
				zero, rate, fee := 0.0, 8.0, 5.0
				if _, err := s.UpdatePaperAccount(ctx, PaperAccountUpdate{FundingRate8hBps: &rate, SlippageBps: &zero, TakerFeeBps: &fee, MakerFeeBps: &fee}); err != nil {
					t.Fatal(err)
				}
				plan, err := s.SubmitOrder(ctx, OrderRequest{Venue: venue, Symbol: "BTC", ExecutionMode: "paper", PaperModel: "depth", Side: side, Quantity: 10, Strategy: "market", TimeInForce: "ioc", StopPrice: stop, TargetPrice: target})
				if err != nil || plan.Depth == nil || plan.FilledQty != qty || plan.AvgFillPrice != 100 {
					t.Fatalf("entry qty=%v price=%v err=%v", plan.FilledQty, plan.AvgFillPrice, err)
				}
				now = time.Unix(settlement, 0)
				if _, err = s.MarkPaperPositions(ctx); err != nil {
					t.Fatal(err)
				}
				first, second := stop, target
				// A gap visible at open can be priced from candles. A jump
				// later in the same bar has no observable intermediate trade.
				barOpen, simExit := 100., stop
				if path == "gap-open" || path == "gap-intrabar" {
					first = 93
					if !long {
						first = 107
					}
					if path == "gap-open" {
						barOpen, simExit = first, first
					}
				}
				if path == "target-first" {
					first, second = target, stop
				}
				prices := []float64{first, second}
				if path == "gap-intrabar" {
					prices = append([]float64{100}, prices...)
				}
				for i, price := range prices {
					if i > 0 || path != "gap-open" {
						now = now.Add(time.Second)
					}
					if _, err = s.ProcessTick(ctx, venue, "BTC", price, now.Unix()); err != nil {
						t.Fatal(err)
					}
				}
				if err = s.Close(); err != nil {
					t.Fatal(err)
				}
				s = open()
				statement, err := s.PaperStatement(ctx)
				if err != nil || len(statement.Issues) > 0 || len(statement.Rows) != 3 || statement.Closing != statement.Calculated {
					t.Fatalf("ledger %+v err=%v", statement, err)
				}
				bars := []marketdata.Candle{{Time: start - step, Open: 100, High: 100, Low: 100, Close: 100}, {Time: start, Open: 100, High: 100, Low: 100, Close: 100}, {Time: settlement, Open: barOpen, High: max(105, first), Low: min(95, first), Close: 100}}
				_, fills, _ := quantlab.Simulate(bars, fasedscript.StrategySpec{Long: []bool{long}, Short: []bool{!long}, StopLossPct: 5, TakeProfitPct: 5}, quantlab.BacktestConfig{Venue: venue, Symbol: "BTC", InitialCapital: 1000, FeeBps: fee, FundingBps8h: rate})
				if len(fills) != 1 || fills[0].ExitReason != "stop_loss" || fills[0].ExitPrice != simExit || fills[0].Qty != 10 {
					t.Fatalf("unexpected backtest %+v", fills)
				}
				funding := .01 * qty
				if !long {
					funding = -funding
				}
				net := func(exit float64) float64 {
					gross := (exit - 100) * qty
					if !long {
						gross = -gross
					}
					return gross - (100+exit)*qty*fee/10000 - funding
				}
				near := func(a, b float64) bool { return math.Abs(a-b) < .000001 }
				f := fills[0]
				// A close and settlement at the same second sort by movement kind.
				payment, exit := statement.Rows[1], statement.Rows[2]
				if payment.Kind == "close" {
					payment, exit = exit, payment
				}
				entry := statement.Rows[0]
				if entry.Kind != "open" || payment.Kind != "funding" || payment.Time != settlement || exit.Kind != "close" || exit.Time != now.Unix()-1 || payment.Position != entry.Position || exit.Position != entry.Position || exit.Quantity != qty || exit.Price != first || exit.Remaining != 0 {
					t.Fatalf("unexpected movements %+v", statement.Rows)
				}
				if !near(statement.Closing-statement.Opening, net(first)) || !near(f.PnLUSD*qty/10, net(simExit)) || !near(f.FundingUSD*qty/10, funding) || !near(payment.Cash, -funding) {
					t.Fatalf("funding cost (equal exposure) simulator=%g Paper=%g, net simulator=%g Paper=%g", f.FundingUSD*qty/10, -payment.Cash, f.PnLUSD*qty/10, statement.Closing-statement.Opening)
				}
			})
		}
	}
}

// The ordered path explicitly submits reduce-only IOC orders at the first
// threshold and again on fresh depth. Attached stops use ticks, not this book.
func TestPaperOrderedExitDepth(t *testing.T) {
	for _, venue := range []string{"hyperliquid", "lighter"} {
		for _, side := range []string{"buy", "sell"} {
			for _, first := range []string{"stop", "target"} {
				t.Run(venue+"/"+side+"/"+first, func(t *testing.T) {
					comparePaperExit(t, venue, side, first)
				})
			}
		}
	}
}

func comparePaperExit(t *testing.T, venue, side, first string) {
	const hour int64 = 1800003600

	ctx := t.Context()
	now := time.Unix(hour-900, 0)
	sign := 1.
	if side == "sell" {
		sign = -1
	}
	trigger := 100 - 5*sign
	if first == "target" {
		trigger = 100 + 5*sign
	}
	book := marketdata.OrderBookSnapshot{Venue: venue, Symbol: "BTC", Source: venue, Quality: "sampled"}
	inst := marketdata.Instrument{Venue: venue, Symbol: "BTC", TickSize: .5, LotSize: .5}
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now },
		PaperInstrument: func(context.Context, string, string) marketdata.Instrument { return inst },
		DepthReader: func(context.Context, string, string) (marketdata.Instrument, marketdata.OrderBookSnapshot, error) {
			return inst, book, nil
		},
		LiveExecutor: func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
			t.Fatal("live dispatch")
			return LiveExecReceipt{}, nil
		}}
	open := func() *Service {
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	defer func() { s.Close() }()
	zero, fee, rate := 0., 5., 8.
	if _, err := s.UpdatePaperAccount(ctx, PaperAccountUpdate{FundingRate8hBps: &rate, SlippageBps: &zero, TakerFeeBps: &fee}); err != nil {
		t.Fatal(err)
	}
	fill := func(reduce bool, requested, available, vwap float64) {
		t.Helper()
		direction := side
		if reduce {
			direction = oppositeSide(side)
		}
		book.Time = now.UnixMilli()
		if direction == "buy" {
			book.Bids = []marketdata.OrderBookLevel{{Price: vwap - 1, Size: 10}}
			book.Asks = []marketdata.OrderBookLevel{{Price: vwap - .5, Size: available / 2}, {Price: vwap + .5, Size: available / 2}}
		} else {
			book.Bids = []marketdata.OrderBookLevel{{Price: vwap + .5, Size: available / 2}, {Price: vwap - .5, Size: available / 2}}
			book.Asks = []marketdata.OrderBookLevel{{Price: vwap + 1, Size: 10}}
		}
		p, err := s.SubmitOrder(ctx, OrderRequest{Venue: venue, Symbol: "BTC", ExecutionMode: "paper", PaperModel: "depth", Side: direction, Strategy: "market", TimeInForce: "ioc", Quantity: requested, ReduceOnly: reduce})
		if err != nil || p.Depth == nil || p.FilledQty != available || p.AvgFillPrice != vwap {
			t.Fatalf("qty=%g vwap=%g err=%v", p.FilledQty, p.AvgFillPrice, err)
		}
	}
	fill(false, 10, 10, 100)
	// The two observed rates change sign. Hyperliquid settles on oracle,
	// Lighter on mark. Neither can be inferred from flat candles.
	inst.FundingKnown = true
	for i, r := range []float64{.0002, -.0001} {
		now = time.Unix(hour+int64(i)*3600, 0)
		inst.FundingRate, inst.UpdatedAt = r, now.Unix()
		inst.OraclePrice, inst.MarkPrice = 101-2*float64(i), 102-4*float64(i)
		if _, err := s.MarkPaperPositions(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// Derive the last candle from the same ordered ticks Paper sees.
	last := marketdata.Candle{Time: hour + 3600, Open: 100, High: 100, Low: 100, Close: 100}
	tick := func(price float64) {
		t.Helper()
		now = now.Add(time.Second)
		last.Close, last.High, last.Low = price, max(last.High, price), min(last.Low, price)
		if _, err := s.ProcessTick(ctx, venue, "BTC", price, now.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	tick(100)
	tick(trigger)
	fill(true, 10, 4, trigger-sign*.5)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	now = now.Add(time.Second)
	if _, err := s.MarkPaperPositions(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := s.PaperStatement(ctx)
	if err != nil || len(st.Issues) != 0 || len(st.Rows) != 4 || st.Rows[3].Remaining != 6 || st.Closing != st.Calculated {
		t.Fatalf("partial %+v err=%v", st, err)
	}
	fill(true, 6, 6, trigger-sign*1.5)
	if trigger < 100 {
		tick(93)
		tick(107)
	} else {
		tick(107)
		tick(93)
	}
	tick(100)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	ledger, err := s.PaperStatement(ctx)
	if err != nil || len(ledger.Issues) != 0 || len(ledger.Rows) != 5 || ledger.Closing != ledger.Calculated {
		t.Fatalf("ledger %+v err=%v", ledger, err)
	}
	for i, row := range ledger.Rows {
		if row.Kind != []string{"open", "funding", "funding", "reduce", "close"}[i] || row.Position != ledger.Rows[0].Position || row.Remaining != []float64{10, 10, 10, 6, 0}[i] || i < 4 && row.ID != st.Rows[i].ID {
			t.Fatalf("movement %d %+v", i, row)
		}
	}
	bars := []marketdata.Candle{}
	for ts := hour - 1800; ts <= hour+3600; ts += 900 {
		bar := marketdata.Candle{Time: ts, Open: 100, High: 100, Low: 100, Close: 100}
		if ts == hour+3600 {
			bar = last
		}
		bars = append(bars, bar)
	}
	_, trades, _ := quantlab.Simulate(bars, fasedscript.StrategySpec{Long: []bool{sign > 0}, Short: []bool{sign < 0}, StopLossPct: 5, TakeProfitPct: 5}, quantlab.BacktestConfig{Venue: venue, Symbol: "BTC", InitialCapital: 1000, FeeBps: fee, FundingBps8h: rate})
	if len(trades) != 1 || trades[0].Qty != 10 || trades[0].ExitReason != "stop_loss" || trades[0].ExitTime != hour+3600 {
		t.Fatalf("backtest %+v", trades)
	}
	check := func(label string, got, want float64) {
		t.Helper()
		if !(math.Abs(got-want) < 1e-6) {
			t.Errorf("%s got %g want %g", label, got, want)
		}
	}
	px1, px2 := 101., 99.
	if venue == "lighter" {
		px1, px2 = 102, 98
	}
	if ledger.Rows[1].Time != hour || ledger.Rows[2].Time != hour+3600 || trades[0].EntryTime != hour-900 {
		t.Fatal("funding or entry clock drift")
	}
	check("first settlement", ledger.Rows[1].Cash, -sign*10*px1*.0002)
	check("second settlement", ledger.Rows[2].Cash, sign*10*px2*.0001)
	carry := sign * 10 * (px1*.0002 - px2*.0001)
	exit := trigger - sign*1.1 // four at half a point worse, six at one and a half
	fees := (100 + exit) * 10 * .0005
	check("depth VWAP", (ledger.Rows[3].Price*4+ledger.Rows[4].Price*6)/10, exit)
	check("fees", ledger.Rows[0].Fee+ledger.Rows[3].Fee+ledger.Rows[4].Fee, fees)
	net := ledger.Closing - ledger.Opening
	check("Paper net", net, sign*(exit-100)*10-fees-carry)
	bt := trades[0]
	check("stop", bt.ExitPrice, 100-5*sign)
	check("static carry", bt.FundingUSD, sign*.2)
	check("backtest net", bt.PnLUSD, -50-(100+bt.ExitPrice)*10*.0005-sign*.2)
	check("difference", net-bt.PnLUSD, sign*(trigger-bt.ExitPrice)*10-11+bt.FeeUSD-fees+bt.FundingUSD-carry)
	t.Logf("net backtest %.4f Paper %.4f exit %.2f fees %.4f funding cost %.4f", bt.PnLUSD, net, exit, fees, carry)
}
