package marketdata

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestReplayIntegrityDailyIntervals(t *testing.T) {
	end := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC).Unix()
	s, e := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return time.Unix(end, 0) }})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := t.Context()
	rows := []Candle{{Time: end - 172800, Open: 1, Low: 1, High: 2, Close: 2}, {Time: end - 86400, Open: 2, Low: 1, High: 2, Close: 1}}
	if e = s.store.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1d", rows); e != nil {
		t.Fatal(e)
	}
	q := MarketPointsQuery{Venue: VenueHyperliquid, Symbol: "BTC", Interval: "1D", To: end}
	result, err := s.QueryMarketPoints(ctx, q)
	if err != nil || result.Count != 2 || result.Interval != "1d" || result.Quality != "closed-bars" {
		t.Errorf("daily across months %d %q %v", result.Count, result.Interval, err)
	}
	q.Interval = "1M"
	if _, err = s.QueryMarketPoints(ctx, q); err == nil {
		t.Error("calendar month interpreted as minute")
	}
	if _, err = DecisionCandles(rows[:1], "1M", 0, end, 2, true); err == nil {
		t.Error("month accepted on minute clock")
	}
}

func TestReplayIntegrityRefill(t *testing.T) {
	const start int64 = 1800000000
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(start+180, 0) }, HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) {
		return jsonResponse(200, `[{"t":1800000000000,"o":"1","h":"10","l":"1","c":"10","v":"2"},{"t":1800000060000,"o":"2","h":"3","l":"2","c":"3","v":"5"}]`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	correction := Candle{Time: start, Open: 1, High: 10, Low: 1, Close: 10, AvailableAt: start + 150}
	if err = s.store.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1m", []Candle{correction}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got, e := s.ClosedWindow(ctx, VenueHyperliquid, "BTC", "1m", start+120, 2)
		if e != nil || len(got) != 1 || got[0].Time != start+60 {
			t.Fatalf("refill exposed corrected row before publication: %+v %v", got, e)
		}
	}
}

func TestReplayIntegrityGapScope(t *testing.T) {
	const start int64 = 1800000000
	ctx := t.Context()
	dir := t.TempDir()
	open := func() *Service {
		s, e := NewService(Config{DataDir: dir, FixtureMode: true, Now: func() time.Time { return time.Unix(start+30, 0) }})
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	s := open()
	defer func() { s.Close() }()
	tr := RecordedTrade{Venue: VenueHyperliquid, Symbol: "BTC", TradeID: "a", TimeMs: start * 1000, AvailableAtMs: start*1000 + 10, Price: 10, Size: 1, Side: "buy"}
	if err := s.store.InsertRecordedTrades(ctx, []RecordedTrade{tr}); err != nil {
		t.Fatal(err)
	}
	q := MarketPointsQuery{Venue: tr.Venue, Symbol: tr.Symbol, Dataset: "trades", From: start, To: start + 30}
	check := func(want string) {
		t.Helper()
		points, err := s.QueryMarketPoints(ctx, q)
		if err != nil || points.Count != 1 || points.Quality != want {
			t.Errorf("wanted %s, got %s %d %v", want, points.Quality, points.Count, err)
		}
	}
	s.noteRecordingGap(VenueLighter, "BTC", "trade", "queue overflow")
	s.noteRecordingGap(tr.Venue, "ETH", "trade", "queue overflow")
	s.noteRecordingGap(tr.Venue, "BTC", "depth", "sequence gap")
	check("recorded")
	s.noteRecordingGap(tr.Venue, "BTC", "trade", "delivery gap")
	check("partial")
	s.flushRecordingGaps()
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	s = open()
	check("partial")
	q.To = start + 29
	check("recorded")
}

func TestRecorderBurst(t *testing.T) {
	const start int64 = 1800000000
	ctx := t.Context()
	s, e := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return time.Unix(start+60, 0) }})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	cfg := RecorderConfig{Enabled: true, RecordTrades: true, Symbols: []RecorderTarget{{Venue: VenueHyperliquid, Symbol: "BTC"}}}
	if _, e := s.UpdateRecorderConfig(ctx, cfg); e != nil {
		t.Fatal(e)
	}
	ticks := make([]TradeTick, maxPendingRecTrades+70)
	for i := range ticks {
		ticks[i] = TradeTick{ID: fmt.Sprint(i + 1), Price: 100, Size: 1, Side: "buy", Time: start*1000 + int64(i)}
	}
	s.Publish(Event{Venue: VenueHyperliquid, Symbol: "BTC", Type: "trade", Payload: ticks})
	s.StopRecorder()
	st, e := s.RecorderStatus(ctx)
	if e != nil || st.TotalTrades != maxPendingRecTrades || len(st.Gaps) == 0 {
		t.Fatalf("retained %d, gaps %d, err %v", st.TotalTrades, len(st.Gaps), e)
	}
	if e = s.store.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1m", []Candle{{Time: start, Open: 100, High: 100, Low: 100, Close: 100, Volume: float64(len(ticks))}}); e != nil {
		t.Fatal(e)
	}
	fp, e := s.recordedFootprint(ctx, VenueHyperliquid, "BTC", "1m", 1, 1, 1, start, start+60)
	if e != nil || len(fp.Bars) != 1 || fp.Bars[0].Volume != maxPendingRecTrades || fp.Bars[0].SourceKind != "partial_ticks" {
		t.Errorf("silent truncation or false coverage: %+v %v", fp.Bars, e)
	}
}

func TestReplayIntegrityDepthIdentity(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(1800000010, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := buildOrderBookSnapshot(VenueLighter, "BTC", 1800000000000, []OrderBookLevel{{Price: 99, Size: 1}}, []OrderBookLevel{{Price: 101, Size: 1}}, VenueBinance)
	b.AvailableAtMs = b.Time + 10
	if err = s.store.InsertRecordedBookSnapshot(t.Context(), b); err == nil {
		t.Error("Binance liquidity recorded as Lighter")
	}
}
func TestReplayIntegrityPerBarGap(t *testing.T) {
	const start int64 = 1800000000
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return time.Unix(start+130, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	for i := range int64(2) {
		at := start + i*60
		if err = s.store.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1m", []Candle{{Time: at, Open: 1, Low: 1, High: 1, Close: 1, Volume: 1}}); err != nil {
			t.Fatal(err)
		}
		if err = s.store.InsertRecordedTrades(ctx, []RecordedTrade{{Venue: VenueHyperliquid, Symbol: "BTC", TimeMs: at*1000 + 1, AvailableAtMs: at*1000 + 2, TradeID: fmt.Sprint(i + 1), Price: 1, Size: 1, Side: "buy"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.store.saveRecorderGaps(ctx, []RecordingGap{{Stream: "trade", First: start + 100, Last: start + 100, Reason: "delivery gap"}}); err != nil {
		t.Fatal(err)
	}
	fp, err := s.recordedFootprint(ctx, VenueHyperliquid, "BTC", "1m", 1, 1, 2, start, start+120)
	if err != nil || len(fp.Bars) != 2 || fp.Bars[0].SourceKind != "ticks" || fp.Bars[1].SourceKind != "partial_ticks" {
		t.Errorf("wrong bar marked partial %v %v", fp.Bars, err)
	}
}

func TestReplayIntegrityFutureClock(t *testing.T) {
	const start int64 = 1800000000
	s, e := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(start+10, 0) }})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := t.Context()
	if e = s.store.UpsertCandles(ctx, VenueCustom, "BTC", "1m", []Candle{{Time: start, Open: 1, High: 2, Low: 1, Close: 2, AvailableAt: start + 10}}); e != nil {
		t.Fatal(e)
	}
	if rows, err := s.ClosedWindow(ctx, VenueCustom, "BTC", "1m", start+60, 1); err == nil || len(rows) > 0 {
		t.Fatal("future decision used an open observation")
	}
}

func TestAuditHistoricalProviderCutoff(t *testing.T) {
	const start int64 = 1800000000
	const mint = "So11111111111111111111111111111111111111112"
	const dex = "base:0xabc123def456"
	ctx := t.Context()
	for _, tc := range []struct{ venue, sym, key, provider string }{{VenueSolana, mint, "mint:" + mint + ":jupiter", "jupiter"}, {VenueDEX, dex, dex, ""}} {
		t.Run(tc.venue, func(t *testing.T) {
			supplyReads := 0
			s, e := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(start+360, 0) }, SolanaSupplyFunc: func(context.Context, string) (float64, float64, bool) { supplyReads++; return 500, 5000, true },
				HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
					switch r.URL.Host {
					case "datapi.jup.ag":
						return jsonResponse(200, `{"candles":[{"time":1800000000,"open":1,"high":10,"low":1,"close":10,"volume":2},{"time":1800000060,"open":2,"high":3,"low":2,"close":3,"volume":5}]}`), nil
					case "api.geckoterminal.com":
						return jsonResponse(200, `{"data":{"attributes":{"ohlcv_list":[[1800000060,2,3,2,3,5],[1800000000,1,10,1,10,2]]}}}`), nil
					default:
						return jsonResponse(200, `{"pairs":[]}`), nil
					}
				})})
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			correction := Candle{Time: start, Open: 1, High: 10, Low: 1, Close: 10, AvailableAt: start + 150}
			if e = s.store.UpsertCandles(ctx, tc.venue, tc.key, "1m", []Candle{correction}); e != nil {
				t.Fatal(e)
			}
			q := CandleQuery{Venue: tc.venue, Symbol: tc.sym, Interval: "1m", Limit: 3, ToSec: start + 120, Provider: tc.provider}
			for range 2 {
				page, e := s.GetCandlesWithOptions(ctx, q)
				if e != nil || len(page.Candles) != 1 || page.Candles[0].Time != start+60 {
					t.Errorf("before publication: %v %v", page.Candles, e)
				}
			}
			if tc.venue == VenueSolana {
				q.Mode = "mcap"
				if _, err := s.GetCandlesWithOptions(ctx, q); err == nil || supplyReads != 0 {
					t.Errorf("historical supply read live %d times, error %v", supplyReads, err)
				}
			}
		})
	}
}

func TestAuditStaleHTTP200(t *testing.T) {
	const now int64 = 1800000000
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(now, 0) }, HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) {
		return jsonResponse(200, `[{"t":1799999040000,"o":"100","h":"102","l":"99","c":"101","v":"2"}]`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	page, e := s.GetCandles(t.Context(), VenueHyperliquidTestnet, "BTC", "1m", TransformOptions{}, 1)
	if e != nil || len(page.Candles) != 1 || page.Warning == "" || page.UpdatedAt != now-960 {
		t.Errorf("old chart tip %d, warning %q: %v", page.UpdatedAt, page.Warning, e)
	}
	if _, e := HistoryReader(func() (*Service, error) { return s, nil }).Trading(t.Context(), VenueHyperliquidTestnet, "BTC", "1m", 1); e == nil {
		t.Error("stale price admitted")
	}
}

func TestAuditSolanaDecisionGap(t *testing.T) {
	const mint = "So11111111111111111111111111111111111111112"
	const now int64 = 1800000180
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(now, 0) }, HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "datapi.jup.ag" {
			return jsonResponse(200, `{"candles":[{"time":1800000000,"open":1,"high":10,"low":1,"close":10,"volume":2},{"time":1800000120,"open":2,"high":3,"low":2,"close":3,"volume":5}]}`), nil
		}
		return jsonResponse(200, `{"pairs":[]}`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	if err = s.store.UpsertCandles(ctx, VenueSolana, "mint:"+mint, "1m", []Candle{{Time: now - 120, Open: 1, Low: 1, High: 10, Close: 9, Volume: 1}}); err != nil {
		t.Fatal(err)
	}
	reader := HistoryReader(func() (*Service, error) { return s, nil })
	if page, e := s.GetCandles(ctx, VenueSolana, mint, "1m", TransformOptions{}, 3); e != nil || len(page.Candles) != 3 {
		t.Fatalf("display: %v %v", page.Candles, e)
	}
	if bars, e := reader.Trading(ctx, VenueSolana, mint, "1m", 3); e == nil {
		t.Errorf("trading filled provider gap from display cache: %v", bars)
	}
}
