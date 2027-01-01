package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestChartSharing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls, weight atomic.Int64
		s, err := NewService(Config{DataDir: t.TempDir(), AdmitAttempt: func(id, src, host string, n int64) error { weight.Add(n); return nil }, HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			var body struct {
				Req struct {
					StartTime, EndTime int64
					Interval           string
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				return nil, err
			}
			step, _ := IntervalSeconds(body.Req.Interval)
			var rows []string
			for ts := body.Req.StartTime; ts < body.Req.EndTime && step > 0; ts += step * 1000 {
				rows = append(rows, fmt.Sprintf(`{"t":%d,"o":"1","h":"2","l":"1","c":"2","v":"1"}`, ts))
			}
			return jsonResponse(200, "["+strings.Join(rows, ",")+"]"), nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		query := CandleQuery{Venue: VenueHyperliquidTestnet, Symbol: "BTC", Interval: "5m"}
		read := func(q CandleQuery) []Candle {
			series, err := s.GetCandlesWithOptions(t.Context(), q)
			if err != nil || len(series.Candles) != q.Limit {
				t.Errorf("limit %d got %d %v", q.Limit, len(series.Candles), err)
			}
			return series.Candles
		}
		batch := func(ns ...int) {
			got := make([][]Candle, len(ns))
			var wg sync.WaitGroup
			for i, n := range ns {
				wg.Go(func() { q := query; q.Limit = n; got[i] = read(q) })
			}
			wg.Wait()
			full := got[len(ns)-1]
			for i, rows := range got {
				if len(rows) > len(full) || !slices.Equal(rows, full[len(full)-len(rows):]) {
					t.Errorf("wrong page %d", i)
				}
			}
		}
		identical := make([]int, 32)
		for i := range identical {
			identical[i] = 120
		}
		batch(identical...)
		if calls.Load() != 1 || weight.Load() != 22 {
			t.Errorf("32 reads: %d calls %d weight", calls.Load(), weight.Load())
		}
		time.Sleep(15 * time.Second)
		calls.Store(0)
		weight.Store(0)
		for range 4 {
			batch(64, 120, 200)
			time.Sleep(15 * time.Second)
		}
		t.Logf("mixed requests: %d calls, %d weight", calls.Load(), weight.Load())
		if calls.Load() != 4 || weight.Load() != 92 {
			t.Error("compatible consumers did not share the largest request")
		}
		calls.Store(0)
		weight.Store(0)
		batch(64)
		if calls.Load() != 1 || weight.Load() != 21 {
			t.Fatal("small initial view fetched excess history")
		}
		batch(200)
		batch(100)
		payload, _ := json.Marshal(s.GetVenueTelemetry()[VenueHyperliquid])
		if !strings.Contains(string(payload), `"chartHits":1`) || !strings.Contains(string(payload), `"chartReads":47`) {
			t.Errorf("wrong logical read or hit count: %s", payload)
		}
		if calls.Load() != 2 || weight.Load() != 44 {
			t.Error("larger view not reused")
		}
		for _, q := range []CandleQuery{
			{Venue: query.Venue, Symbol: "ETH", Interval: "5m", Limit: 100},
			{Venue: VenueHyperliquid, Symbol: "BTC", Interval: "5m", Limit: 100},
			{Venue: query.Venue, Symbol: "BTC", Interval: "1h", Limit: 100},
			{Venue: query.Venue, Symbol: "BTC", Interval: "5m", Limit: 100, trading: true},
		} {
			read(q)
		}
		if calls.Load() != 6 {
			t.Errorf("crossed instrument, network, interval or decision boundary: %d", calls.Load())
		}
	})
}

func TestChartSharingInstrument(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
		price := 10
		if r.URL.Hostname() == "fapi.binance.com" {
			price = 11
		}
		return jsonResponse(200, fmt.Sprintf(`[[1800000000000,10,12,9,%d,%d]]`, price, 12-price)), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, symbol := range []string{"BTCUSDT", "BTCUSDT-PERP"} {
		page, err := s.GetCandles(t.Context(), VenueBinance, symbol, "1m", TransformOptions{}, 1)
		if err != nil || len(page.Candles) != 1 || page.Candles[0].Close != float64(10+i) {
			t.Errorf("incorrect reference data for %s: %v %v", symbol, page.Candles, err)
		}
	}
}

func TestChartSharingExplicitDeep(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	req := SyncTriggerRequest{Venue: VenueHyperliquidTestnet, Symbol: "BTC", Mode: "watchlist", DeepDays: 30}
	if _, n, e := s.TriggerSync(t.Context(), req); n != 0 || e == nil {
		t.Errorf("implicit deep download: %d %v", n, e)
	}
	req.Mode = "deep"
	req.Symbol = ""
	if _, n, e := s.TriggerSync(t.Context(), req); n != 0 || e == nil {
		t.Errorf("deep without explicit target: %d %v", n, e)
	}
	req.Targets = []BackfillTarget{{Venue: req.Venue, Symbol: "ETH"}}
	req.Intervals = []string{"5m"}
	if _, n, e := s.TriggerSync(t.Context(), req); n != 1 || e != nil {
		t.Errorf("explicit deep target: %d %v", n, e)
	}
}

func TestChartSharingPerpUnavailable(t *testing.T) {
	calls := 0
	s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Hostname() == "fapi.binance.com" {
			return jsonResponse(503, ""), nil
		}
		return jsonResponse(200, `[[1800000000000,10,12,9,10,1]]`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.GetCandles(t.Context(), VenueBinance, "BTCUSDT-PERP", "1m", TransformOptions{}, 1); err == nil || calls != 1 {
		t.Errorf("unavailable perpetual fell back to spot: %d calls %v", calls, err)
	}
}

func TestChartSharingBoundaries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := NewService(Config{DataDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		count := 0
		q := CandleQuery{Provider: "jupiter"}
		read := func(q CandleQuery, clock int64) {
			_, err := s.chartPage(t.Context(), q, VenueSolana, "mint", "1m", clock, 64, time.Minute, func(context.Context) (chartPage, error) {
				count++
				return chartPage{bars: []Candle{{Time: clock}}}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		read(q, 120)
		read(q, 120)
		read(q, 180)
		q.ToSec = 180
		read(q, 180)
		q.FromSec = 60
		read(q, 180)
		q.Provider = "geckoterminal"
		read(q, 180)
		q.Pool = "other"
		read(q, 180)
		if count != 6 {
			t.Fatalf("clock or source mixed: %d", count)
		}
	})
}

func TestChartSharingLateAndCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newCallGroup()
		defer g.close()
		first := make(chan struct{})
		release := make(chan struct{})
		go func() {
			_, _ = g.do(t.Context(), "chart", 64, func(context.Context) (any, error) { close(first); <-release; return 64, nil })
		}()
		<-first
		var got any
		go func() {
			got, _ = g.do(t.Context(), "chart", 200, func(context.Context) (any, error) { return 200, nil })
		}()
		synctest.Wait()
		close(release)
		time.Sleep(time.Second)
		synctest.Wait()
		if got != 200 {
			t.Errorf("late request truncated: %v", got)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		_, err := g.do(ctx, "chart", 120, func(context.Context) (any, error) { t.Error("sent cancelled batch"); return nil, nil })
		if err != context.DeadlineExceeded {
			t.Fatal(err)
		}
	})
}

func TestBlock2RecentPrintLimit(t *testing.T) {
	var calls atomic.Int64
	s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
		var req struct{ Type string }
		if r.Body == nil || json.NewDecoder(r.Body).Decode(&req) != nil || req.Type != "recentTrades" {
			return jsonResponse(200, "[]"), nil
		}
		calls.Add(1)
		return jsonResponse(200, `[{"px":"10","sz":"1","time":300,"tid":3},{"px":"10","sz":"1","time":100,"tid":1},{"px":"10","sz":"1","time":200,"tid":2}]`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < 2; i++ {
		got, err := s.GetTrades(t.Context(), VenueHyperliquidTestnet, "BTC", 2)
		if err != nil || len(got) != 2 || got[0].ID != "2" || got[1].ID != "3" || calls.Load() != 1 {
			t.Fatalf("read %d, recent trades %v, error %v, requests %d", i, got, err, calls.Load())
		}
	}
	if full, _, ok := s.cache.RecentTrades(VenueHyperliquidTestnet, "BTC", 3); !ok || len(full) != 3 {
		t.Fatalf("full tape lost: %v", full)
	}
}

func TestTradeOrderAndTimeFence(t *testing.T) {
	const base = 1800000000000
	clock := func() time.Time { return time.UnixMilli(base + 120000) }
	for _, reverse := range []bool{false, true} {
		fc := newFeedCache(clock)
		ticks := make([]TradeTick, 48)
		for i := range ticks {
			ticks[i] = TradeTick{ID: fmt.Sprintf("%02d", i), Time: base + int64(i/2), Price: float64(i + 1), Size: 1, Side: "buy"}
		}
		duplicate := ticks[0]
		if reverse {
			slices.Reverse(ticks)
			duplicate = ticks[0]
		}
		for _, tick := range ticks {
			fc.AppendTradeInto(VenueHyperliquid, "BTC", tick, nil)
		}
		if _, ok := fc.AppendTrade(VenueHyperliquid, "BTC", duplicate); ok {
			t.Error("accepted delayed duplicate")
		}
		fc.AppendTrade(VenueHyperliquid, "BTC", TradeTick{Time: base + 60001, Price: 71, Size: 1})
		fc.AppendTrade(VenueHyperliquid, "BTC", TradeTick{Time: base + 59999, Price: 60, Size: 1})
		tape, _, _ := fc.RecentTrades(VenueHyperliquid, "BTC", 100)
		bars, _, _ := fc.GetCandles(VenueHyperliquid, "BTC", "1m", 10)
		if len(tape) != 50 || tape[0].ID != "00" || tape[47].ID != "47" || len(bars) != 2 || bars[0].Open != 1 || bars[0].Close != 60 || bars[0].Volume != 49 || bars[0].Trades != 49 || bars[0].AvailableAt != clock().Unix() {
			t.Errorf("reverse=%v, tape=%d bars=%+v", reverse, len(tape), bars)
		}
		for _, ts := range []int64{0, -1, clock().UnixMilli() + 1} {
			if _, ok := fc.AppendTrade(VenueHyperliquid, "ETH", TradeTick{Time: ts, Price: 3, Size: 1}); ok {
				t.Errorf("accepted invalid time %d", ts)
			}
		}
		if fc.ShardCount() != 1 {
			t.Error("invalid data allocated a symbol")
		}
	}
}

func TestChartInvalidationDuringFetch(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	calls := 0
	read := func() (chartPage, error) {
		return s.chartPage(t.Context(), CandleQuery{}, VenueHyperliquid, "BTC", "1m", 123, 1, time.Minute, func(ctx context.Context) (chartPage, error) {
			calls++
			if calls == 1 {
				s.invalidateCharts("candles:" + VenueHyperliquid + ":")
			}
			return chartPage{bars: []Candle{{Close: float64(calls)}}}, nil
		})
	}
	if _, err := read(); err == nil {
		t.Error("returned invalidated page")
	}
	got, err := read()
	if err != nil || len(got.bars) != 1 || got.bars[0].Close != 2 || calls != 2 {
		t.Fatalf("stale page repopulated cache: calls=%d page=%v error=%v", calls, got, err)
	}
}

func BenchmarkFeedTradeOrder(b *testing.B) {
	const base = 1800000000000
	fc := newFeedCache(func() time.Time { return time.UnixMilli(base + 86400000) })
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		fc.AppendTradeInto(VenueHyperliquid, "BTC", TradeTick{Time: base + int64(i), Price: 1, Size: 1}, nil)
	}
}

func TestIdleMarketMaintenance(t *testing.T) {
	now := time.Unix(1800000000, 0)
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	release := s.cache.acquireInterval(VenueHyperliquid, "BTC", "1m")
	s.cache.shard(VenueHyperliquid, "ETH", true)
	s.client.poolCache.set("expired", "pool", time.Minute)
	s.tradeCache.set("expired", []TradeTick{{ID: "old"}}, time.Minute)
	for i := range 120 {
		bars := make([]Candle, 5000)
		bars[0].Time = now.Unix()
		s.candleCache.set(fmt.Sprint(i), chartPage{bars: bars}, time.Minute)
	}
	n := len(s.candleCache.items)
	if n == 0 || n > 25 {
		t.Errorf("retained %d full pages", n)
	}
	measure := func() runtime.MemStats { runtime.GC(); var m runtime.MemStats; runtime.ReadMemStats(&m); return m }
	start := measure()
	g := runtime.NumGoroutine()
	now = now.Add(defaultShardIdleMaxAge + time.Minute)
	s.candleCache.set("current", chartPage{bars: []Candle{{Time: now.Unix()}}}, time.Minute)
	begin := time.Now()
	if err := s.MaintainHistory(t.Context()); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(begin)
	end := measure()
	t.Logf("full pages %d, after sweep %d total, heap %.2f -> %.2f MiB, goroutines %d -> %d, sweep %v, GC pause %v", n, len(s.candleCache.items), float64(start.HeapAlloc)/(1<<20), float64(end.HeapAlloc)/(1<<20), g, runtime.NumGoroutine(), elapsed, time.Duration(end.PauseTotalNs-start.PauseTotalNs))
	if len(s.candleCache.items) != 1 || len(s.candleCache.items["current"].value.bars) != 1 || len(s.tradeCache.items)+len(s.client.poolCache.items) != 0 {
		t.Error("maintenance retained expired data or evicted a live page")
	}
	if s.cache.ShardCount() != 1 || s.cache.shard(VenueHyperliquid, "BTC", false) == nil {
		t.Error("expected only the leased minute shard")
	}
	release()
	now = now.Add(defaultShardIdleMaxAge + time.Minute)
	if err := s.MaintainHistory(t.Context()); err != nil || s.cache.ShardCount() != 0 || len(s.candleCache.items) != 0 {
		t.Errorf("released market data retained: %v", err)
	}
}

func TestSharedRecentTradeWindows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls, weight atomic.Int64
		release := make(chan struct{})
		s, err := NewService(Config{DataDir: t.TempDir(),
			AdmitAttempt: func(_, _, _ string, n int64) error { weight.Add(n); return nil },
			HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				<-release
				return jsonResponse(200, `[{"px":"10","sz":"1","time":300,"tid":3},{"px":"10","sz":"1","time":100,"tid":1},{"px":"10","sz":"1","time":200,"tid":2}]`), nil
			}),
		})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		read := func(v, symbol string, n int) []TradeTick {
			got, err := s.GetTrades(t.Context(), v, symbol, n)
			if err != nil || len(got) != min(n, 3) || got[len(got)-1].ID != "3" {
				t.Errorf("%s %s limit %d got %+v err=%v", v, symbol, n, got, err)
				return nil
			}
			return got
		}
		var wg sync.WaitGroup
		var views [4][]TradeTick
		for i, n := range []int{1, 2, 3, 200} {
			wg.Go(func() { views[i] = read(VenueHyperliquidTestnet, "BTC", n) })
		}
		synctest.Wait()
		close(release)
		wg.Wait()
		t.Logf("four windows: %d attempts, weight %d", calls.Load(), weight.Load())
		if calls.Load() != 1 || weight.Load() != 120 {
			t.Error("unexpected cost for identical provider payloads")
		}
		for _, rows := range views {
			if rows == nil {
				t.FailNow()
			}
		}
		views[0][0].ID = "changed"
		if views[3][2].ID != "3" {
			t.Error("display windows alias")
		}
		read(VenueHyperliquidTestnet, "BTC", 1)
		read(VenueHyperliquidTestnet, "ETH", 1)
		read(VenueHyperliquid, "BTC", 1)
		time.Sleep(1500 * time.Millisecond)
		read(VenueHyperliquidTestnet, "BTC", 2)
		if calls.Load() != 4 {
			t.Errorf("market separation or expiry: %d attempts", calls.Load())
		}
	})
}

func TestConflictingRecentTradePage(t *testing.T) {
	var calls atomic.Int64
	s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			return jsonResponse(200, `[{"px":"10","sz":"1","time":100,"tid":1},{"px":"10","sz":"1","time":200,"tid":2},{"px":"10","sz":"2","time":100,"tid":1}]`), nil
		}
		return jsonResponse(200, `[{"px":"10","sz":"1","time":100,"tid":1},{"px":"10","sz":"1","time":100,"tid":1}]`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const v = VenueHyperliquidTestnet
	if _, err := s.GetTrades(t.Context(), v, "BTC", 1); err == nil {
		t.Error("accepted conflicting identity outside the requested tail")
	}
	if _, _, ok := s.cache.RecentTrades(v, "BTC", 3); ok {
		t.Error("disputed page warmed the tape")
	}
	rows, err := s.GetTrades(t.Context(), v, "BTC", 3)
	if err != nil || len(rows) != 1 || calls.Load() != 2 {
		t.Fatalf("corrected response: %v rows %v attempts %d", err, rows, calls.Load())
	}
}

func TestSharedDepthWindows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const v = VenueHyperliquidTestnet
		var calls, weight atomic.Int64
		release := make(chan struct{})
		s, err := NewService(Config{DataDir: t.TempDir(), AdmitAttempt: func(_, _, _ string, n int64) error { weight.Add(n); return nil },
			HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				<-release
				return jsonResponse(200, fmt.Sprintf(`{"coin":"BTC","time":%d,"levels":[[{"px":"100","sz":"1"},{"px":"99","sz":"2"},{"px":"98","sz":"3"}],[{"px":"101","sz":"1"},{"px":"102","sz":"2"},{"px":"103","sz":"3"}]]}`, time.Now().UnixMilli())), nil
			})})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.hlCatalogCache.set(hlCatalogCacheKey(v), hlCatalog{items: []Instrument{{Venue: v, Symbol: "BTC", CoinID: "BTC", LotSize: .001, SzDecimals: 3}}}, time.Minute)
		events, unsub := s.Subscribe(Filter{Type: "orderbook", Venue: v, Symbol: "BTC"})
		defer unsub()
		display := context.WithValue(t.Context(), displayRead{}, true)
		var wg sync.WaitGroup
		var views [4]OrderBookSnapshot
		for i, n := range []int{1, 2, 5, 25} {
			wg.Go(func() {
				b, e := s.GetOrderBook(display, v, "BTC", n)
				if e != nil || len(b.Bids) != min(n, 3) || len(b.Asks) != min(n, 3) {
					t.Errorf("depth %d: %+v %v", n, b, e)
				}
				views[i] = b
			})
		}
		synctest.Wait()
		close(release)
		wg.Wait()
		t.Logf("four windows: attempts=%d weight=%d events=%d", calls.Load(), weight.Load(), len(events))
		if calls.Load() != 1 || weight.Load() != 2 || len(events) != 1 {
			t.Error("redundant depth reads or broadcasts")
		}
		if t.Failed() {
			return
		}
		check := func() {
			t.Helper()
			_, book, e := s.DepthObservation(t.Context(), v, "BTC")
			if e != nil || len(book.Bids) != 3 || len(book.Asks) != 3 || book.Bids[0].Price != 100 || book.Asks[0].Price != 101 {
				t.Errorf("display changed executable levels %+v %v", book, e)
			}
		}
		check()
		view, e := s.GetOrderBook(display, v, "BTC", 1)
		if e != nil || len(view.Bids) == 0 {
			t.Fatal(e)
		}
		view.Bids[0].Price = 99.5
		check()
		for len(events) > 0 {
			ev := <-events
			ev.Payload.(OrderBookSnapshot).Asks[0].Price = 101.5
		}
		check()
		if len(views[0].Bids) != 1 || views[0].Bids[0].Price != 100 || views[3].Asks[0].Price != 101 {
			t.Error("shared mutable display window")
		}
		time.Sleep(3 * time.Second)
		check()
		if calls.Load() != 2 {
			t.Errorf("expiry requests=%d", calls.Load())
		}
	})
}

func TestDepthPriorityAcrossGap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const v = VenueHyperliquidTestnet
		start := time.Now().UnixMilli()
		release := make(chan struct{})
		var calls atomic.Int64
		s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
			if calls.Add(1) == 1 {
				<-release
			}
			return jsonResponse(200, fmt.Sprintf(`{"coin":"BTC","time":%d,"levels":[[{"px":"100","sz":"1"}],[{"px":"101","sz":"1"}]]}`, start)), nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		display := context.WithValue(t.Context(), displayRead{}, true)
		done := make(chan error, 1)
		go func() { _, e := s.GetOrderBook(display, v, "BTC", 25); done <- e }()
		synctest.Wait()
		decision := make(chan error, 1)
		go func() { _, e := s.GetOrderBook(t.Context(), v, "BTC", 25); decision <- e }()
		synctest.Wait()
		select {
		case e := <-decision:
			if e != nil {
				t.Error(e)
			}
		default:
			t.Error("slow display request blocked independent decision read")
		}
		s.hub.ingestOrderBook(v, "BTC", OrderBookSnapshot{Source: "sequence-gap"})
		time.Sleep(time.Millisecond)
		ch, stop := s.Subscribe(Filter{Type: "orderbook", Venue: v, Symbol: "BTC"})
		defer stop()
		fresh := buildOrderBookSnapshot(v, "BTC", time.Now().UnixMilli(), []OrderBookLevel{{Price: 103, Size: 1}}, []OrderBookLevel{{Price: 104, Size: 1}}, v)
		s.hub.ingestOrderBook(v, "BTC", fresh)
		close(release)
		if e := <-done; e == nil {
			t.Error("pre-gap response accepted")
		}
		if len(ch) != 1 {
			t.Fatalf("wanted exactly one recovery update, got %d", len(ch))
		}
		ev := <-ch
		ev.Payload.(OrderBookSnapshot).Bids[0].Price = 90
		b, e := s.GetOrderBook(display, v, "BTC", 1)
		if e != nil || len(b.Bids) != 1 || b.Bids[0].Price != 103 || calls.Load() != 2 {
			t.Fatalf("recovered book %+v calls=%d err=%v", b, calls.Load(), e)
		}
	})
}

func TestIdleChartIntervals(t *testing.T) {
	now := time.Unix(1800000000, 0)
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const v = VenueHyperliquid
	open := func(sym, iv string) *ChartStream {
		t.Helper()
		c, e := s.OpenChart(t.Context(), []Filter{{Venue: v, Symbol: sym, Type: "candle", Interval: iv}})
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	sweep := func() {
		t.Helper()
		if e := s.MaintainHistory(t.Context()); e != nil {
			t.Fatal(e)
		}
	}
	heap := func() uint64 { runtime.GC(); var m runtime.MemStats; runtime.ReadMemStats(&m); return m.HeapAlloc }
	var anchors []*ChartStream
	var shards []*symbolBuffer
	for i := range 8 {
		sym := fmt.Sprintf("TEST%d", i)
		anchors = append(anchors, open(sym, "1m"))
		s.cache.UpsertCandles(v, sym, "1m", []Candle{{Time: now.Unix(), Close: 123}})
		shards = append(shards, s.cache.shard(v, sym, false))
	}
	other := open("TEST0", "1h")
	bars := make([]Candle, 2048)
	start := heap()
	g := runtime.NumGoroutine()
	for cycle, iv := range []string{"1h", "3m", "5m", "15m", "30m", "2h", "4h", "8h"} {
		for j := range bars {
			bars[j].Time = now.Unix() - int64(len(bars)-j)*validIntervals[iv]
		}
		for i := range shards {
			sym := fmt.Sprintf("TEST%d", i)
			chart := open(sym, iv)
			s.cache.UpsertCandles(v, sym, iv, bars)
			chart.Close()
			chart.Close()
		}
		now = now.Add(defaultShardIdleMaxAge + time.Second)
		s.cache.UpsertCandles(v, "TEST1", "1d", []Candle{{Time: 1799971200, Close: 124}})
		sweep()
		retained := 0
		for i, sb := range shards {
			sb.mu.RLock()
			retained += len(sb.candles) - 1
			if sb.candles["1m"].len() != 1 || i == 0 && sb.candles["1h"].len() != len(bars) || i == 1 && sb.candles["1d"].len() != 1 || len(sb.candles) != len(sb.candlesUpdatedMs) {
				t.Error("lost leased or fresh candles, or stale timestamps")
			}
			sb.mu.RUnlock()
		}
		t.Logf("cycle=%d non-minute rings=%d live heap delta=%d KiB goroutines=%d -> %d", cycle+1, retained, (int64(heap())-int64(start))/1024, g, runtime.NumGoroutine())
		if retained != 2 || s.bus.SubscriberCount() != 9 {
			t.Errorf("idle rings or leaked listeners at cycle %d", cycle+1)
		}
	}
	other.Close()
	for _, c := range anchors {
		c.Close()
	}
	now = now.Add(defaultShardIdleMaxAge + time.Second)
	sweep()
	if s.cache.ShardCount() != 0 || s.bus.SubscriberCount() != 0 {
		t.Error("retained idle chart state")
	}
}

func TestChartMergeOwnership(t *testing.T) {
	fc := newFeedCache(time.Now)
	for _, n := range []int{2048, maxCandlesLimit + 1} {
		bars := make([]Candle, n)
		for i := range bars {
			bars[i] = Candle{Time: int64(i+1) * 60, Close: 100}
		}
		merged := fc.UpsertCandles(VenueHyperliquid, "BTC", "1m", bars)
		if len(merged) != min(n, maxCandlesLimit) || cap(merged) != len(merged) || merged[len(merged)-1].Time != int64(n)*60 {
			t.Fatal("wrong merged window")
		}
		merged[len(merged)-1].Close = 1
		bars[n-1].Close = 2
		got, _, ok := fc.GetCandles(VenueHyperliquid, "BTC", "1m", 1)
		if !ok || len(got) != 1 || got[0].Close != 100 {
			t.Fatal("mutation reached ring")
		}
	}
}

func BenchmarkChartMerge(b *testing.B) {
	fc := newFeedCache(time.Now)
	bars := make([]Candle, 2048)
	for i := range bars {
		bars[i].Time = int64(i+1) * 60
	}
	fc.UpsertCandles(VenueHyperliquid, "BTC", "1h", bars)
	b.ReportAllocs()
	for b.Loop() {
		fc.UpsertCandles(VenueHyperliquid, "BTC", "1h", bars)
	}
}

func TestExecutableDepthRepeatedOutage(t *testing.T) {
	t.Run("disconnect", func(t *testing.T) { testDepthRejoin(t, true) })
	t.Run("last listener", func(t *testing.T) { testDepthRejoin(t, false) })
}

func testDepthRejoin(t *testing.T, disconnect bool) {
	synctest.Test(t, func(t *testing.T) {
		const v = VenueHyperliquidTestnet
		const sym = "BTC"
		var calls atomic.Int32
		late := make(chan struct{})
		var prior int64
		s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
			ts := prior
			switch calls.Add(1) {
			case 1:
				return nil, fmt.Errorf("outage")
			case 2:
				<-late
			}
			return jsonResponse(200, fmt.Sprintf(`{"coin":"BTC","time":%d,"levels":[[{"px":"100","sz":"1"}],[{"px":"101","sz":"1"}]]}`, ts)), nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.hlCatalogCache.set(hlCatalogCacheKey(v), hlCatalog{items: []Instrument{{Venue: v, Symbol: sym, CoinID: sym, LotSize: .001, SzDecimals: 3}}}, time.Minute)
		h := s.hub
		h.bookEmitWindow = 0
		vr := &venueRunner{venue: v, running: true, socket: true, streams: map[string]*StreamHealth{}, refs: map[string]int{}, coinAliases: map[string]map[string]int{}}
		h.venues[v] = vr
		leave := h.retain(v, sym, sym)
		ctx := WithTradeMarketVenue(t.Context(), v)
		open := HistoryReader(func() (*Service, error) { return s, nil })
		top := func() bool { _, _, ok := open.Top(ctx, VenueHyperliquid, sym); return ok }
		h.dropped(vr, 0)
		if top() {
			t.Fatal("quote during outage")
		}
		vr.socket = true
		h.subscribed(ctx, vr, 0)
		time.Sleep(100 * time.Millisecond)
		prior = time.Now().UnixMilli()
		done := make(chan bool, 1)
		go func() { done <- top() }()
		synctest.Wait()
		time.Sleep(100 * time.Millisecond)
		if disconnect {
			h.dropped(vr, 0)
			defer leave()
		} else {
			leave()
			defer h.retain(v, sym, sym)()
		}
		vr.socket = true
		h.subscribed(ctx, vr, 0)
		events, stop := s.Subscribe(Filter{Type: "orderbook", Venue: v, Symbol: sym})
		defer stop()
		go func() { done <- top() }()
		synctest.Wait()
		if len(done) != 1 {
			t.Error("new subscription joined the previous request")
		}
		close(late)
		for range 2 {
			if <-done {
				t.Error("pre-disconnect observation became executable")
			}
		}
		if _, _, err := open.Depth(ctx, VenueHyperliquid, sym); err == nil {
			t.Error("pre-gap depth returned")
		}
		if _, _, ok := s.cache.GetOrderBook(v, sym, 1); ok || len(events) != 0 {
			t.Errorf("retired price cached=%t events=%d", ok, len(events))
		}
		time.Sleep(time.Millisecond)
		fresh := buildOrderBookSnapshot(v, sym, time.Now().UnixMilli(), []OrderBookLevel{{Price: 102, Size: 1}}, []OrderBookLevel{{Price: 103, Size: 1}}, v)
		h.ingestOrderBook(v, sym, fresh)
		if bid, _, ok := open.Top(ctx, VenueHyperliquid, sym); !ok || bid != 102 || len(events) != 1 {
			t.Fatalf("recovery bid=%g ok=%v events=%d", bid, ok, len(events))
		}
	})
}

func TestExecutableDepthGapAtValidation(t *testing.T) {
	const v = VenueHyperliquidTestnet
	const sym = "BTC"
	now := time.Unix(1800000000, 0)
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) {
		return jsonResponse(200, `{"coin":"BTC","time":1800000000000,"levels":[[{"px":"100","sz":"1"}],[{"px":"101","sz":"1"}]]}`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.hlCatalogCache.set(hlCatalogCacheKey(v), hlCatalog{items: []Instrument{{Venue: v, Symbol: sym, CoinID: sym, LotSize: .001, SzDecimals: 3}}}, time.Minute)
	events, stop := s.Subscribe(Filter{Type: "orderbook", Venue: v, Symbol: sym})
	defer stop()
	// Inject a gap after the REST worker publishes and before quote validation.
	var dropped atomic.Bool
	s.now = func() time.Time {
		if len(events) > 0 && dropped.CompareAndSwap(false, true) {
			s.hub.ingestOrderBook(v, sym, OrderBookSnapshot{Source: "sequence-gap"})
		}
		return now
	}
	_, _, err = s.DepthObservation(t.Context(), v, sym)
	if !dropped.Load() || err == nil {
		t.Fatalf("gap during validation: dropped=%t err=%v", dropped.Load(), err)
	}
}

func TestExecutableDepthLifetime(t *testing.T) {
	for _, mode := range []string{"evict", "evict idle", "shutdown", "cached", "expiry"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const v = VenueHyperliquidTestnet
				const sym = "BTC"
				var calls atomic.Int32
				gate := make(chan struct{})
				dir := t.TempDir()
				start := time.Now().UnixMilli()
				open := func() *Service {
					s, err := NewService(Config{DataDir: dir, HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) {
						n := calls.Add(1)
						if n == 1 {
							<-gate
						}
						stamp := start
						if n > 1 {
							stamp = time.Now().UnixMilli()
						}
						return jsonResponse(200, fmt.Sprintf(`{"coin":"BTC","time":%d,"levels":[[{"px":"%d","sz":"1"}],[{"px":"105","sz":"1"}]]}`, stamp, 99+n)), nil
					})})
					if err != nil {
						t.Fatal(err)
					}
					s.hlCatalogCache.set(hlCatalogCacheKey(v), hlCatalog{items: []Instrument{{Venue: v, Symbol: sym, CoinID: sym, LotSize: .001, SzDecimals: 3}}}, time.Minute)
					return s
				}
				s := open()
				ctx := WithTradeMarketVenue(t.Context(), v)
				top := func(s *Service) float64 {
					bid, _, _ := LoadedFeed(func() *Service { return s }).Top(ctx, VenueHyperliquid, sym)
					return bid
				}
				pending := make(chan float64, 1)
				go func() { pending <- top(s) }()
				synctest.Wait()
				time.Sleep(time.Millisecond)
				if mode == "expiry" {
					defer s.Close()
					time.Sleep(3 * time.Second)
					close(gate)
					if bid := <-pending; bid != 0 {
						t.Errorf("expired bid=%g", bid)
					}
					if bid := top(s); bid != 101 || calls.Load() != 2 {
						t.Errorf("stale response prevented recovery bid=%g attempts=%d", bid, calls.Load())
					}
					return
				}
				if mode == "evict" || mode == "evict idle" {
					defer s.Close()
					s.hub.ingestOrderBook(v, sym, OrderBookSnapshot{Source: "sequence-gap"})
					time.Sleep(2 * time.Millisecond)
					if s.cache.EvictIdleShards(time.Millisecond) != 1 {
						t.Fatal("expected symbol eviction")
					}
					if mode == "evict idle" {
						close(gate)
						if bid := <-pending; bid != 0 || s.cache.ShardCount() != 0 {
							t.Errorf("late response recreated retired book bid=%g shards=%d", bid, s.cache.ShardCount())
						}
						return
					}
					next := make(chan float64, 1)
					go func() { next <- top(s) }()
					synctest.Wait()
					if len(next) != 1 {
						t.Error("rejoin waited for retired HTTP worker")
					}
					close(gate)
					if bid := <-next; bid != 101 {
						t.Errorf("rejoin bid=%g", bid)
					}
					if bid := <-pending; bid != 0 {
						t.Errorf("retired bid=%g", bid)
					}
					if bid := top(s); bid != 101 || calls.Load() != 2 {
						t.Errorf("cache bid=%g attempts=%d", bid, calls.Load())
					}
					return
				}
				if mode == "cached" {
					close(gate)
					if bid := <-pending; bid != 100 {
						t.Fatal("initial quote unavailable", bid)
					}
				}
				closed := make(chan error, 1)
				go func() { closed <- s.Close() }()
				synctest.Wait()
				if mode == "shutdown" {
					close(gate)
					if bid := <-pending; bid != 0 {
						t.Errorf("late shutdown bid=%g", bid)
					}
				}
				if err := <-closed; err != nil {
					t.Fatal(err)
				}
				fresh := open()
				defer fresh.Close()
				if bid := top(fresh); bid != 101 {
					t.Errorf("restart bid=%g", bid)
				}
				if bid := top(s); bid != 0 {
					t.Errorf("closed service bid=%g", bid)
				}
			})
		})
	}
}
