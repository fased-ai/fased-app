package quantlab

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestReplayDecisionWindow(t *testing.T) {
	const start = 1800000000
	rows := make([]marketdata.Candle, 45)
	for i := range rows {
		rows[i] = marketdata.Candle{Time: start + int64(i)*60, Open: 10, High: 10, Low: 10, Close: 10, Volume: 2}
	}
	svc := &Service{now: func() time.Time { return time.Unix(start+40*60+10, 0) }, cfg: Config{MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) { return rows, nil }}}
	read := func(end int64) ([]marketdata.Candle, error) {
		return svc.fetchCandles(t.Context(), "hyperliquid", "BTC", "1m", 100, start, end)
	}
	for _, end := range []int64{0, start + 34*60 + 45} {
		bars, e := read(end)
		want := 40
		if end != 0 {
			want = 34
		}
		if e != nil || len(bars) != want {
			t.Errorf("cutoff %d returned %d, want %d: %v", end, len(bars), want, e)
		}
	}
	if _, e := read(start + 29*60); e == nil {
		t.Error("future bars satisfied warm-up")
	}
	// Both inclusive (forming bar) and closed-only providers must return
	// the same requested window, including the minimum 30-bar warm-up.
	for _, end := range []int{40, 41} {
		svc.cfg.CandleReader = func(_ context.Context, q marketdata.CandleQuery) ([]marketdata.Candle, error) {
			return rows[max(0, end-q.Limit):end], nil
		}
		for _, from := range []int64{0, rows[10].Time} {
			got, err := svc.fetchCandles(t.Context(), "hyperliquid", "BTC", "1m", 30, from, rows[40].Time)
			if err != nil || !reflect.DeepEqual(got, rows[10:40]) {
				t.Fatalf("page from %d ending at %d returned %d closed bars: %v", from, end, len(got), err)
			}
		}
	}
	svc.cfg.CandleReader = nil
	rows = append(rows[:5], rows[6:]...)
	if _, e := read(0); e == nil {
		t.Error("gap treated as continuous history")
	}
}

func TestReplayPinnedBacktest(t *testing.T) {
	rows := syntheticCandles(100)
	cutoff := rows[80].Time
	svc, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(cutoff+7200, 0) }, CandleReader: func(_ context.Context, q marketdata.CandleQuery) ([]marketdata.Candle, error) {
		if q.ToSec > cutoff {
			t.Fatal("requested future data")
		}
		return rows, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	run := func() BacktestResult {
		r, err := svc.RunBacktest(t.Context(), BacktestRequest{Source: `const f = close[1]; strategy({ long: close > f, leverage: 2 });`, Config: BacktestConfig{Venue: "hyperliquid", Symbol: "BTC", Interval: "1h", Limit: 100, ToSec: cutoff}})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a := run()
	rows[80].Close = 1
	if a.DatasetID == "" || a.StrategyID == "" || a.DecisionTime != cutoff || a.BarCount != 80 || !reflect.DeepEqual(a, run()) {
		t.Fatal("decision output changed on future mutation")
	}
	rows[32].Volume++
	if run().DatasetID == a.DatasetID {
		t.Fatal("dataset identity did not change")
	}
	rows[25].AvailableAt = rows[26].Time + 1
	if _, e := svc.fetchCandles(t.Context(), "hyperliquid", "BTC", "1h", 100, 0, cutoff); e == nil {
		t.Fatal("late observation used at bar close")
	}
}

func TestReplayChartAndResearchUseSameClosedPrefix(t *testing.T) {
	rows := syntheticCandles(100)
	ctx := t.Context()
	svc, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(rows[95].Time, 0) }, CandleReader: func(context.Context, marketdata.CandleQuery) ([]marketdata.Candle, error) { return rows, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	const src = `const avg = ema(close, 20); plot("avg",avg); strategy({long: crossover(close,avg),exitLong: crossunder(close,avg)});`
	for _, end := range []int{30, 47, 87} {
		cfg := BacktestConfig{Venue: "hyperliquid", Symbol: "BTC", Interval: "1h", Limit: 100, ToSec: rows[end].Time}
		bt, err := svc.RunBacktest(ctx, BacktestRequest{Config: cfg, Source: src})
		if err != nil {
			t.Fatal(err)
		}
		req := EvalIndicatorRequest{Venue: cfg.Venue, Symbol: cfg.Symbol, Interval: cfg.Interval, Limit: cfg.Limit, Source: src, ToSec: cfg.ToSec}
		history, err := svc.EvaluateIndicator(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		req.ToSec = 0
		req.ChartBars = append([]marketdata.Candle(nil), rows[:end]...)
		for i := range req.ChartBars {
			b := &req.ChartBars[i]
			b.BuyVolume, b.SellVolume, b.Trades = 0, 0, 0
		}
		chart, err := svc.EvaluateIndicator(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		// Compare encoded plots, where indicator warm-up values are null.
		a, _ := json.Marshal(chart.Plots)
		b, _ := json.Marshal(bt.Plots)
		if !reflect.DeepEqual(chart.Decisions, bt.Decisions) || !reflect.DeepEqual(chart.Decisions, history.Decisions) || bt.DecisionTime != cfg.ToSec || chart.BarCount != end || len(chart.Plots) == 0 || string(a) != string(b) || !reflect.DeepEqual(chart.Signals, history.Signals) || !reflect.DeepEqual(chart.Times, history.Times) {
			t.Fatalf("chart and research differ at %d", end)
		}
	}
}

func TestReplayChartObservationClock(t *testing.T) {
	const now = 1800000000
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(now, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows := make([]marketdata.Candle, 30)
	for i := range rows {
		rows[i] = marketdata.Candle{Time: now - 30 - int64(29-i)*60, Open: 1, High: 1, Low: 1, Close: 1}
	}
	req := EvalIndicatorRequest{Source: `plot("c", close);`, Symbol: "BTC", Interval: "1m", ChartBars: rows}
	last := &rows[29]
	last.AvailableAt = now
	if _, err := s.EvaluateIndicator(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	for _, stamp := range []int64{now + 1, last.Time - 1, -1} {
		last.AvailableAt = stamp
		if _, err := s.EvaluateIndicator(t.Context(), req); err == nil {
			t.Errorf("accepted publication %d", stamp)
		}
	}
	last.Time, last.AvailableAt = now+1, 0
	if _, err := s.EvaluateIndicator(t.Context(), req); err == nil {
		t.Error("accepted future chart bar")
	}
}

func TestReplayFundingUsesLastClosedMark(t *testing.T) {
	const start = 1800000000
	bars := []marketdata.Candle{
		{Time: start, Open: 100, Low: 100, High: 100, Close: 100},
		{Time: start + 28800, Open: 100, Low: 100, High: 110, Close: 110},
		{Time: start + 57600, Open: 120, Low: 100, High: 200, Close: 120},
	}
	cfg := BacktestConfig{InitialCapital: 1000, FundingBps8h: 10}
	for _, short := range []bool{false, true} {
		strategy := fasedscript.StrategySpec{Long: []bool{!short}, Short: []bool{short}, ExitLong: []bool{false, true}, ExitShort: []bool{false, true}}
		want := 1.1 // 10 units at the last known close, 10 bps for eight hours
		if short {
			want = -want
		}
		for _, closePrice := range []float64{120, 200} {
			bars[2].Close = closePrice
			m, fills, _ := Simulate(bars, strategy, cfg)
			if len(fills) != 1 || fills[0].ExitReason != "signal" || fills[0].ExitPrice != 120 || fills[0].FundingUSD != want || m.TotalFundingUSD != want {
				t.Errorf("short=%v future close=%v: funding %v, want %v at exit open", short, closePrice, m.TotalFundingUSD, want)
			}
		}
	}
}

func TestPaperFundingBoundaries(t *testing.T) {
	const hour int64 = 1800000000
	for _, tc := range []struct {
		venue, symbol string
		from, to      int64
		want          float64
	}{
		{"hyperliquid", "BTC", -900, 0, .1},
		{"hyperliquid_testnet", "BTC", 0, 900, 0},
		{"lighter", "BTC", 1, 3599, 0},
		{"lighter_testnet", "BTC", -1, 3600, .2},
		{"hyperliquid", "@123", -900, 0, 0},
		{"coinbase", "BTC", -900, 0, 0},
		{"binance", "BTCUSDT-PERP", -900, 0, .025},
	} {
		for _, scale := range []int64{1, 1000} {
			bar := func(offset int64) marketdata.Candle {
				return marketdata.Candle{Time: (hour + offset) * scale, Open: 100, High: 100, Low: 100, Close: 100}
			}
			bars := []marketdata.Candle{bar(tc.from - 60), bar(tc.from), bar(tc.to)}
			m, fills, _ := Simulate(bars, fasedscript.StrategySpec{Long: []bool{true}, ExitLong: []bool{false, true}}, BacktestConfig{Venue: tc.venue, Symbol: tc.symbol, InitialCapital: 1000, FundingBps8h: 8})
			if len(fills) != 1 || fills[0].FundingUSD != tc.want || m.TotalFundingUSD != tc.want {
				t.Errorf("%+v scale=%d funding=%v fills=%+v", tc, scale, m.TotalFundingUSD, fills)
			}
		}
	}
}
