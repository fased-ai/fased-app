package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestMarketAttemptWeightAndWindow(t *testing.T) {
	now := time.Unix(1800000000, 0)
	calls, credits, attempts := 0, 0, 0
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) { calls++; return pr5f2JSONResp(200, "[]"), nil }), AdmitAttempt: func(id, source, host string, w int64) error { credits += int(w); attempts++; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	fetch := func() error {
		_, e := s.client.fetchCandles(t.Context(), VenueHyperliquidTestnet, "BTC", "5m", now.Unix()-500*300, now.Unix(), 500)
		return e
	}
	for range 42 {
		if e := fetch(); e != nil {
			t.Fatal(e)
		}
	}
	if fetch() == nil || calls != 42 || credits != 1176 || attempts != 42 {
		t.Errorf("minute cap: sent %d, charged %d attempts / %d weight", calls, attempts, credits)
	}
	now = now.Add(time.Minute)
	for range 8 {
		if e := fetch(); e != nil {
			t.Fatal(e)
		}
	}
	if credits != 1400 || attempts != 50 || calls != 50 {
		t.Errorf("warmup %d attempts %d credits %d sent", attempts, credits, calls)
	}
}
func TestMarketCooldownAttemptAccounting(t *testing.T) {
	now := time.Unix(1800000000, 0)
	calls, billed := 0, 0
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			resp := pr5f2JSONResp(429, "")
			resp.Header = http.Header{"Retry-After": {"300"}}
			return resp, nil
		}
		return nil, errors.New("offline")
	}), AdmitAttempt: func(id, src, host string, n int64) error { billed++; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	get := func() { _, _ = s.client.getBinance(t.Context(), "/api/v3/klines?limit=500") }
	get()
	now = now.Add(121 * time.Second)
	get()
	if calls != 1 || billed != 1 {
		t.Errorf("429 suppressed retry and mirror: %d calls %d billed", calls, billed)
	}
	now = now.Add(179 * time.Second)
	get()
	if calls != 3 || billed != 3 {
		t.Errorf("expected 429 then two charged failures after cooldown, calls %d billed %d", calls, billed)
	}
}
func TestMarketAdmissionUnavailable(t *testing.T) {
	calls := 0
	s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) { calls++; return pr5f2JSONResp(200, "[]"), nil }), AdmitAttempt: func(id, src, host string, n int64) error { return errors.New("quota unavailable") }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, e := s.client.get(t.Context(), "https://api.testnet.lighter.xyz/api/v1/orderBookDetails")
	_, _, ce := s.getRawUpstream(t.Context(), "https://api.binance.com/api/v3/trades")
	if e == nil || ce == nil || calls != 0 {
		t.Fatalf("unmetered HTTP calls %d", calls)
	}
}
func TestProviderRetryAfter(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	for _, header := range []string{"300", now.Add(300 * time.Second).Format(http.TimeFormat)} {
		if got := parseRetryAfterHeader(header, now); got != 300*time.Second {
			t.Errorf("%s duration %v", header, got)
		}
	}
	c := newUpstreamClient(nil)
	c.now = func() time.Time { return now }
	c.recordRateLimit("a", "300")
	c.recordRateLimit("a", "10")
	now = now.Add(121 * time.Second)
	if c.checkCooldown("a") == nil {
		t.Error("late response shortened existing cooldown")
	}
	if parseRetryAfterHeader("999999999999999999999999", now) < 24*time.Hour {
		t.Error("overflow shortened cooldown")
	}
}

func TestMarketWatchlist(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		calls, charged := 0, int64(0)
		s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
			var body struct {
				Req struct {
					Interval string
					EndTime  int64
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				return nil, err
			}
			step, _ := IntervalSeconds(body.Req.Interval)
			if step == 0 {
				return nil, errors.New("expected candle interval")
			}
			calls++
			end := body.Req.EndTime / 1000 / step * step
			var rows strings.Builder
			rows.WriteString("[")
			for i := int64(499); i >= 0; i-- {
				if i < 499 {
					rows.WriteString(",")
				}
				fmt.Fprintf(&rows, `{"t":%d,"o":"10","h":"11","l":"9","c":"10","v":"1"}`, (end-step*i)*1000)
			}
			rows.WriteString("]")
			return pr5f2JSONResp(200, rows.String()), nil
		}), AdmitAttempt: func(id, src, host string, w int64) error { charged += w; return nil }})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		for _, sym := range strings.Fields("BTC ETH SOL XRP DOGE BNB LTC TRX ADA AVAX") {
			s.syncer.runJob(t.Context(), SyncJob{Venue: VenueHyperliquidTestnet, Symbol: sym})
		}
		if s.syncer.barsSynced != 25000 || calls != 50 || charged != 1400 || time.Since(started) < time.Minute || s.syncer.lastError != "" {
			t.Errorf("bars=%d calls=%d weight=%d elapsed=%s err=%s", s.syncer.barsSynced, calls, charged, time.Since(started), s.syncer.lastError)
		}
	})
}

func TestMarketAttemptEndpointWeights(t *testing.T) {
	for _, tc := range []struct {
		url, body, id    string
		weight, capacity int
	}{
		{"api.hyperliquid-testnet.xyz/info", `{"type":"l2Book"}`, "hyperliquid", 2, 1195},
		{"api.testnet.lighter.xyz/api/v1/orderBookOrders", "", "lighter", 1, 57},
		{"api.binance.com/api/v3/klines?limit=500", "", "binance", 2, 1200},
		{"fapi.binance.com/fapi/v1/klines?limit=500", "", "binance", 5, 1200},
		{"data-api.binance.vision/api/v3/trades?limit=20", "", "binance", 25, 1200},
		{"api.geckoterminal.com/api/v2/networks/solana/pools", "", "geckoterminal", 1, 10},
	} {
		u, err := url.Parse("https://" + tc.url)
		if err != nil {
			t.Fatal(err)
		}
		id, _, cost, capacity := marketCost(u, []byte(tc.body))
		if id != tc.id || cost != tc.weight || capacity != tc.capacity {
			t.Errorf("%s: %s %d/%d", tc.url, id, cost, capacity)
		}
	}
}

func TestMarketCooldownPerp(t *testing.T) {
	calls := 0
	c := newUpstreamClient(stubRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		return pr5f2JSONResp(429, ""), nil
	}))
	_, err := c.fetchCandles(t.Context(), VenueBinance, "BTCUSDT-PERP", "5m", 0, 0, 500)
	if !retryBlocked(err) || calls != 1 {
		t.Fatalf("perp retry escaped cooldown: %d %v", calls, err)
	}
}

func TestMarketAdmissionCancelWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
			t.Error("unexpected upstream attempt")
			return nil, errors.New("no capacity")
		})})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		start := time.Now()
		for range 1195 {
			s.client.charges["api.hyperliquid-testnet.xyz"] = append(s.client.charges["api.hyperliquid-testnet.xyz"], start.Add(time.Minute))
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err = s.syncer.page(ctx, CandleQuery{Venue: VenueHyperliquidTestnet, Symbol: "BTC", Interval: "5m", Limit: 500})
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Second {
			t.Fatalf("cancellation after %s: %v", time.Since(start), err)
		}
	})
}

func TestMarketHealthReportsAdmittedWeight(t *testing.T) {
	now := time.Unix(1800000000, 0)
	var charged int64
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) {
		r := pr5f2JSONResp(503, "")
		r.Header = http.Header{"Retry-After": {"300"}}
		return r, nil
	}), AdmitAttempt: func(_, _, _ string, weight int64) error { charged += weight; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for range 2 {
		_, _ = s.client.fetchCandles(t.Context(), VenueHyperliquidTestnet, "BTC", "5m", now.Unix()-500*300, now.Unix(), 500)
	}
	snapshot := func() map[string]any {
		raw, _ := json.Marshal(s.GetVenueTelemetry()["hyperliquid"])
		var data map[string]any
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	d := snapshot()
	if charged != 28 || d["weightToday"] != float64(charged) || d["requestsToday"] != 1.0 || d["lastHttpStatus"] != 503.0 || d["errorsToday"] != 1.0 || d["cooldownSec"] != 300.0 || d["observedAtMs"] != float64(now.UnixMilli()) {
		t.Errorf("charge %d, snapshot %v", charged, d)
	}
	now = now.Add(24 * time.Hour)
	if d = snapshot(); d["weightToday"] != 0.0 || d["requestsToday"] != 0.0 {
		t.Errorf("old window %v", d)
	}
}

func TestMarketHealthSharedReconnect(t *testing.T) {
	h := &FeedHub{hubOptions: hubOptions{now: time.Now}, venues: map[string]*venueRunner{
		VenueLighter:        {retries: 2, streams: map[string]*StreamHealth{"BTC": {}, "ETH": {}}},
		VenueLighterTestnet: {retries: 1, streams: map[string]*StreamHealth{"BTC": {}}},
	}}
	d := newVenueTelemetryStore(time.Now).snapshot(nil, h.VenueWSStates())
	b, _ := json.Marshal(d[VenueLighter])
	var row struct{ WSReconnects int }
	if json.Unmarshal(b, &row) != nil || row.WSReconnects != 3 {
		t.Errorf("wanted three runner retries across two networks, got %d", row.WSReconnects)
	}
}

func TestBlock2RefreshAndReserve(t *testing.T) {
	now := time.Unix(1800000000, 0)
	c := newTTLCache[int](2, func() time.Time { return now })
	c.set("a", 1, time.Minute)
	c.set("b", 2, 2*time.Minute)
	c.set("b", 3, 3*time.Minute)
	if v, ok := c.get("a"); !ok || v != 1 {
		t.Error("refresh evicted unaffected key")
	}
	for _, tc := range []struct {
		venue, host string
		used        int
	}{{VenueHyperliquidTestnet, "api.hyperliquid-testnet.xyz", 1090}, {VenueLighterTestnet, "api.testnet.lighter.xyz", 55}} {
		t.Run(tc.venue, func(t *testing.T) {
			s, e := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
				t.Error("display read used protected capacity")
				return jsonResponse(200, "[]"), nil
			})})
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			for range tc.used {
				s.client.charges[tc.host] = append(s.client.charges[tc.host], now.Add(time.Minute))
			}
			_, e = s.GetCandlesWithOptions(t.Context(), CandleQuery{Venue: tc.venue, Symbol: "BTC", Interval: "1m", Limit: 20})
			if e == nil || len(s.client.charges[tc.host]) != tc.used {
				t.Errorf("no reserve: %v", e)
			}
			for _, kind := range []string{"trades", "orderbook"} {
				_, _ = s.ChartRead(t.Context(), kind, url.Values{"venue": {tc.venue}, "symbol": {"BTC"}})
				if len(s.client.charges[tc.host]) != tc.used {
					t.Fatalf("%s bypassed quote reserve", kind)
				}
			}
			u, _ := url.Parse("https://" + tc.host + "/info")
			if _, e = s.client.admitRequest(t.Context(), u, []byte(`{"type":"candleSnapshot"}`)); e != nil {
				t.Fatal(e)
			}
			if _, e = s.client.admitRequest(t.Context(), u, []byte(`{"type":"l2Book"}`)); e != nil {
				t.Fatal(e)
			}
			if _, e = s.client.admitRequest(t.Context(), u, []byte(`{"type":"l2Book"}`)); e == nil {
				t.Error("allowed beyond limit")
			}
		})
	}
}

func TestBlock2LighterRecentTradesLimit(t *testing.T) {
	now := time.Unix(1800000000, 0)
	c := newUpstreamClient(nil)
	c.now = func() time.Time { return now }
	charged := 0
	c.admit = func(id, src, host string, n int64) error { charged += int(n); return nil }
	read := func(host, path string) error {
		u := &url.URL{Scheme: "https", Host: host, Path: "/api/v1/" + path}
		_, e := c.admitRequest(t.Context(), u, nil)
		return e
	}
	const host = "api.testnet.lighter.xyz"
	for range 40 {
		if err := read(host, "recentTrades"); err != nil {
			t.Fatal(err)
		}
	}
	out := map[string]VenueTelemetry{VenueLighter: {}}
	c.minuteUsage(out)
	if row := out[VenueLighter]; row.MinuteUsed != 40 || row.MinuteLimit != 40 {
		t.Fatal("missing endpoint pressure", row)
	}
	if !retryBlocked(read(host, "recentTrades")) || charged != 40 {
		t.Fatal("endpoint ceiling exceeded or billed locally refused call")
	}
	if read(host, "candles") != nil || read("mainnet.zklighter.elliot.ai", "recentTrades") != nil {
		t.Fatal("blocked other route or network")
	}
	now = now.Add(time.Minute)
	if read(host, "recentTrades") != nil || charged != 43 {
		t.Fatal("expired capacity not restored")
	}
}
