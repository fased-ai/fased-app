package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
