package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestTransportAllowlistIncludesBitstampGeminiCoinbaseWS(t *testing.T) {
	t.Parallel()
	for _, u := range []string{
		"https://api.kraken.com/0/public/OHLC?pair=XBTUSD&interval=1",
		"https://api.exchange.coinbase.com/products/BTC-USD/candles?granularity=60",
		"https://www.bitstamp.net/api/v2/ohlc/btcusd/?step=60&limit=720",
		"https://www.bitstamp.net/api/v2/ticker/btcusd/",
		"https://api.gemini.com/v1/pubticker/btcusd",
	} {
		if _, err := validateUpstreamURL(u); err != nil {
			t.Fatalf("expected allowlisted REST URL %q to pass, got %v", u, err)
		}
	}
	for _, ws := range []string{
		"wss://ws.kraken.com/v2",
		"wss://ws-feed.exchange.coinbase.com",
	} {
		if _, err := validateUpstreamWSURL(ws); err != nil {
			t.Fatalf("expected allowlisted WS URL %q to pass, got %v", ws, err)
		}
	}
}

func TestSelectAgreeingExchangeMedianAndMidpoint(t *testing.T) {
	t.Parallel()

	p2, err := MidpointFromBidAskP2(95000.10, 95000.30)
	if err != nil || p2 != 9500020 {
		t.Fatalf("MidpointFromBidAskP2 unexpected: p2=%d err=%v", p2, err)
	}
	if _, err := MidpointFromBidAskP2(95001, 95000); err == nil {
		t.Fatal("expected error for crossed book")
	}
	if _, err := MidpointFromBidAskP2(95000, 96500); err == nil {
		t.Fatal("expected error for >100 bps spread")
	}

	// 3 exchanges agree tightly + 1 outlier > 25 bps off -> outlier excluded!
	q, err := SelectAgreeingExchangeMedian([]SpotExchangeSample{
		{Exchange: VenueKraken, PriceP2: 9500000},
		{Exchange: VenueCoinbase, PriceP2: 9501000},
		{Exchange: VenueBitstamp, PriceP2: 9500500},
		{Exchange: VenueGemini, PriceP2: 9580000}, // +84 bps outlier
	}, 25, 2)
	if err != nil {
		t.Fatalf("SelectAgreeingExchangeMedian failed: %v", err)
	}
	if q.Agreeing != 3 || q.PriceP2 != 9500500 {
		t.Fatalf("expected 3 agreeing median 9500500, got %+v", q)
	}

	// All divergent (>25 bps apart) -> fail closed.
	if _, err := SelectAgreeingExchangeMedian([]SpotExchangeSample{
		{Exchange: VenueKraken, PriceP2: 9500000},
		{Exchange: VenueCoinbase, PriceP2: 9600000},
	}, 25, 2); err == nil {
		t.Fatal("expected error when no 2 exchanges agree within 25 bps")
	}
}

func TestBTCUSDFeedKrakenPrimaryFailoverCoinbaseAndFailback(t *testing.T) {
	t.Parallel()

	var krakenAllow atomic.Bool
	krakenAllow.Store(true)

	krakenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !krakenAllow.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		_, _, _ = conn.Read(r.Context()) // read subscribe frame
		for i := 0; i < 6 && krakenAllow.Load(); i++ {
			msg := fmt.Sprintf(
				`{"channel":"ticker","type":"update","data":[{"symbol":"BTC/USD","bid":%.2f,"ask":%.2f,"last":%.2f,"volume":%.2f,"change_pct":1.25,"high":96000,"low":93000,"timestamp":"%s"}]}`,
				95000.0+float64(i), 95000.20+float64(i), 95000.10+float64(i), 1200.0+float64(i)*0.5,
				time.Now().UTC().Format(time.RFC3339Nano),
			)
			if err := conn.Write(r.Context(), websocket.MessageText, []byte(msg)); err != nil {
				return
			}
			time.Sleep(35 * time.Millisecond)
		}
		<-r.Context().Done()
	}))
	defer krakenSrv.Close()

	coinbaseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		_, _, _ = conn.Read(r.Context()) // read subscribe frame
		for i := 0; i < 20; i++ {
			msg := fmt.Sprintf(
				`{"type":"ticker","product_id":"BTC-USD","price":"%.2f","best_bid":"%.2f","best_ask":"%.2f","open_24h":"94000.00","volume_24h":"%.2f","high_24h":"96100.00","low_24h":"93100.00","time":"%s"}`,
				95050.0+float64(i), 95049.90+float64(i), 95050.10+float64(i), 9500.0+float64(i)*0.25,
				time.Now().UTC().Format(time.RFC3339Nano),
			)
			if err := conn.Write(r.Context(), websocket.MessageText, []byte(msg)); err != nil {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		<-r.Context().Done()
	}))
	defer coinbaseSrv.Close()

	// Mock REST OHLC returning Bitstamp fallback only (Kraken & Coinbase REST return 503).
	nowSlot := (time.Now().UTC().Unix() / 60) * 60
	restSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v2/ohlc/btcusd/"):
			rows := make([]map[string]string, 0, 20)
			for i := 19; i >= 0; i-- {
				ts := nowSlot - int64(i*60)
				rows = append(rows, map[string]string{
					"timestamp": fmt.Sprintf("%d", ts),
					"open":      "94950.00",
					"high":      "95080.00",
					"low":       "94900.00",
					"close":     "95010.00",
					"volume":    "2.50",
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"ohlc": rows}})
		case strings.HasPrefix(r.URL.Path, "/0/public/Ticker"):
			_ = json.NewEncoder(w).Encode(map[string]any{"error": []string{}, "result": map[string]any{"XXBTZUSD": map[string]any{"b": []string{"95000.00"}, "a": []string{"95000.20"}}}})
		case strings.HasPrefix(r.URL.Path, "/products/BTC-USD/ticker"):
			_ = json.NewEncoder(w).Encode(map[string]any{"bid": "95001.00", "ask": "95001.40", "price": "95001.20", "volume": "9500"})
		case strings.HasPrefix(r.URL.Path, "/api/v2/ticker/btcusd/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"bid": "95000.50", "ask": "95000.90", "last": "95000.70", "volume": "1800"})
		case strings.HasPrefix(r.URL.Path, "/v1/pubticker/btcusd"):
			_ = json.NewEncoder(w).Encode(map[string]any{"bid": "95000.80", "ask": "95001.20", "last": "95001.00"})
		default:
			http.Error(w, "fallback", http.StatusServiceUnavailable)
		}
	}))
	defer restSrv.Close()

	var (
		persistedMu sync.Mutex
		persisted   = map[string][]Candle{}
	)

	feed := NewBTCUSDFeed(BTCUSDFeedConfig{
		Transport:           restSrv.Client().Transport,
		WSHTTP:              krakenSrv.Client(),
		KrakenWSURL:         "ws" + strings.TrimPrefix(krakenSrv.URL, "http"),
		CoinbaseWSURL:       "ws" + strings.TrimPrefix(coinbaseSrv.URL, "http"),
		KrakenRESTBaseURL:   restSrv.URL,
		CoinbaseRESTBaseURL: restSrv.URL,
		BitstampRESTBaseURL: restSrv.URL,
		GeminiRESTBaseURL:   restSrv.URL,
		FailoverSilence:     250 * time.Millisecond,
		KrakenStall:         400 * time.Millisecond,
		RESTPollInterval:    200 * time.Millisecond,
		BackfillInterval:    10 * time.Minute,
		ConsensusInterval:   10 * time.Minute,
		EmitMinInterval:     25 * time.Millisecond,
		FlushInterval:       150 * time.Millisecond,
		WSFreshnessWindow:   2 * time.Second,
		UpsertBars: func(_ context.Context, interval string, bars []Candle, _ string) error {
			persistedMu.Lock()
			persisted[interval] = append(persisted[interval], bars...)
			persistedMu.Unlock()
			return nil
		},
	})
	defer feed.Close()

	subCh, unsub := feed.Subscribe()
	defer unsub()

	// 1. Wait for Kraken primary tick.
	deadline := time.After(4 * time.Second)
	gotKraken := false
	for !gotKraken {
		select {
		case tk := <-subCh:
			if tk.ActiveFeed == VenueKraken && !tk.Stale && tk.Quote >= 95000 {
				gotKraken = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for Kraken primary tick; snap=%+v", feed.Snapshot())
		}
	}

	// Verify 10s real bars built and Bitstamp OHLC fallback hydrated 1m/10m bars.
	bars10s, snap := feed.GetBars(context.Background(), "10s", 50)
	if len(bars10s) == 0 || snap.Stale {
		t.Fatalf("expected live 10s bars, got len=%d snap=%+v", len(bars10s), snap)
	}
	bars10m, _ := feed.GetBars(context.Background(), "10m", 50)
	if len(bars10m) == 0 {
		t.Fatal("expected Bitstamp OHLC fallback to populate 10m bars")
	}

	// 2. Drop Kraken WS -> verify automatic failover to Coinbase WS without volume spike.
	dropAt := time.Now()
	krakenAllow.Store(false)
	deadline2 := time.After(5 * time.Second)
	gotCoinbase := false
	for !gotCoinbase {
		select {
		case tk := <-subCh:
			if tk.ActiveFeed == VenueCoinbase && !tk.Stale && tk.Connection == "degraded" {
				gotCoinbase = true
				if tk.Bar10s != nil && tk.Bar10s.Volume > 100 {
					t.Fatalf("volume spike detected across Kraken->Coinbase failover: %+v", tk.Bar10s)
				}
			}
		case <-deadline2:
			t.Fatalf("timed out waiting for Coinbase WS failover; snap=%+v", feed.Snapshot())
		}
	}

	t.Logf("simulated Kraken silence to Coinbase: %v", time.Since(dropAt))
	// Require a tick from a new primary connection, not a cached Kraken frame.
	restoreAt := time.Now()
	krakenAllow.Store(true)
	restored := time.NewTimer(6 * time.Second)
	defer restored.Stop()
recoverPrimary:
	for {
		select {
		case tk, ok := <-subCh:
			if !ok {
				t.Fatal("feed closed during recovery")
			}
			if tk.ActiveFeed == VenueKraken && !tk.Stale && tk.QuoteAtMs >= restoreAt.UnixMilli() {
				if tk.Bar10s != nil && tk.Bar10s.Volume > 100 {
					t.Fatal("volume spike on return to primary")
				}
				t.Logf("simulated primary restoration to fresh Kraken tick: %v", time.Since(restoreAt))
				break recoverPrimary
			}
		case <-restored.C:
			t.Fatal("did not return to a fresh Kraken quote")
		}
	}

	// 3. Verify 4-exchange consensus check works cleanly.
	cons, err := feed.FetchConsensus(context.Background())
	if err != nil || cons.Agreeing != 4 || cons.PriceUSD < 95000 || cons.PriceUSD > 95002 {
		t.Fatalf("FetchConsensus unexpected: cons=%+v err=%v", cons, err)
	}

	// 4. Verify persistence callback received bars.
	time.Sleep(220 * time.Millisecond)
	persistedMu.Lock()
	has10s := len(persisted["10s"]) > 0
	has1m := len(persisted["1m"]) > 0
	persistedMu.Unlock()
	if !has10s || !has1m {
		t.Fatalf("expected persisted 10s (%v) and 1m (%v) bars", has10s, has1m)
	}
}

func TestBTCUSDFeedFailClosedStaleAndFixtureMode(t *testing.T) {
	t.Parallel()

	var dialed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dialed.Add(1)
		http.Error(w, "should not be called in fixture mode", http.StatusInternalServerError)
	}))
	defer srv.Close()

	fixFeed := NewBTCUSDFeed(BTCUSDFeedConfig{
		FixtureMode:         true,
		KrakenWSURL:         "ws" + strings.TrimPrefix(srv.URL, "http"),
		KrakenRESTBaseURL:   srv.URL,
		CoinbaseRESTBaseURL: srv.URL,
		BitstampRESTBaseURL: srv.URL,
	})
	defer fixFeed.Close()
	bars, snap := fixFeed.GetBars(context.Background(), "10m", 30)
	if dialed.Load() != 0 || len(bars) != 0 || !snap.Fixture {
		t.Fatalf("fixture mode must not dial upstream: dialed=%d len=%d snap=%+v", dialed.Load(), len(bars), snap)
	}

	// Fail-closed staleness test with controllable clock.
	nowMu := sync.Mutex{}
	nowTime := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	liveFeed := NewBTCUSDFeed(BTCUSDFeedConfig{
		Now: func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return nowTime
		},
		WSFreshnessWindow: 5 * time.Second,
	})
	liveFeed.ingestTick(usdTickInput{
		feed:  VenueKraken,
		bid:   95000,
		ask:   95001,
		price: 95000.5,
		tsMs:  nowTime.UnixMilli(),
	})
	if s := liveFeed.buildSnapshotLocked(); s.Stale || s.LivePrice != 95000.5 {
		t.Fatalf("expected fresh tick, got %+v", s)
	}
	nowMu.Lock()
	nowTime = nowTime.Add(6 * time.Second)
	nowMu.Unlock()
	if s := liveFeed.buildSnapshotLocked(); !s.Stale || s.Connection != "disconnected" {
		t.Fatalf("expected fail-closed stale after >5s silence, got %+v", s)
	}
}

func TestPRS3bBTCUSDFeedBackfillSingleWriteAnd48hRetention(t *testing.T) {
	t.Parallel()

	nowTime := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	nowSec := nowTime.Unix()
	barT := (nowSec/60)*60 - 120

	// Serve a single 1m candle from mocked Kraken OHLC REST endpoint.
	krakenREST := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"error":[],"result":{"XXBTZUSD":[[%d,"95000.0","95100.0","94950.0","95050.0","95020.0","12.5",42]]}}`, barT)
	}))
	defer krakenREST.Close()

	var persistCalls atomic.Int32
	var pruneCalls atomic.Int32
	var pruned10sCutoff atomic.Int64
	feed := NewBTCUSDFeed(BTCUSDFeedConfig{
		KrakenRESTBaseURL:   krakenREST.URL,
		CoinbaseRESTBaseURL: krakenREST.URL,
		BitstampRESTBaseURL: krakenREST.URL,
		Transport:           krakenREST.Client().Transport,
		Now:                 func() time.Time { return nowTime },
		UpsertBars: func(ctx context.Context, interval string, bars []Candle, source string) error {
			if interval == "1m" && len(bars) > 0 {
				persistCalls.Add(1)
			}
			return nil
		},
		PruneBars: func(ctx context.Context, interval string, cutoffSec int64) error {
			pruneCalls.Add(1)
			if interval == "10s" {
				pruned10sCutoff.Store(cutoffSec)
			}
			return nil
		},
	})
	defer feed.Close()

	// 1. backfillInterval writes once and does NOT re-dirty the bar for a duplicate flushDirtyBars write.
	feed.backfillInterval(context.Background(), "1m")
	if got := persistCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 PersistBars call from backfillInterval, got %d", got)
	}
	// Second immediate backfill of identical OHLCV must produce 0 duplicate writes.
	feed.backfillInterval(context.Background(), "1m")
	if got := persistCalls.Load(); got != 1 {
		t.Fatalf("expected identical backfill to skip duplicate PersistBars write, got %d", got)
	}
	// flushDirtyBars must not double-write the already-persisted backfill bar.
	feed.flushDirtyBars(context.Background())
	if got := persistCalls.Load(); got != 1 {
		t.Fatalf("expected flushDirtyBars not to double-write backfilled bar, got %d", got)
	}

	// 2. DB 10s prune uses 48h retention (NOT 2h clobber) and is gated to once per hour.
	if got := pruned10sCutoff.Load(); got != nowSec-48*3600 {
		t.Fatalf("expected 48h DB 10s prune cutoff %d, got %d", nowSec-48*3600, got)
	}
	firstPrunes := pruneCalls.Load()
	feed.flushDirtyBars(context.Background())
	if pruneCalls.Load() != firstPrunes {
		t.Fatalf("expected hourly DB prune gate to suppress repeat PruneBefore calls (%d -> %d)", firstPrunes, pruneCalls.Load())
	}
}

func TestBTCUSDRejectsLateFailoverAndInvalidBooks(t *testing.T) {
	now := time.Unix(1800000000, 0)
	feed := NewBTCUSDFeed(BTCUSDFeedConfig{Now: func() time.Time { return now }, WSFreshnessWindow: 5 * time.Second, RESTFreshnessWin: 10 * time.Second})
	defer feed.Close()
	at := now.UnixMilli()
	if !feed.ingestTick(usdTickInput{feed: VenueCoinbase, bid: 99999, ask: 100001, tsMs: at}) {
		t.Fatal("valid quote rejected")
	}
	now = now.Add(6 * time.Second)
	for _, in := range []usdTickInput{
		{feed: VenueKraken, price: 90000, tsMs: at},
		{feed: "bitstamp-rest", price: 90000, tsMs: at - 1000},
		{feed: VenueKraken, price: 90000, bid: 91000, ask: 89000, tsMs: now.UnixMilli()},
		{feed: VenueKraken, price: 90000, bid: 89000, ask: 91000, tsMs: now.UnixMilli()},
		{feed: VenueKraken, price: 90000, tsMs: now.Add(time.Minute).UnixMilli()},
	} {
		if feed.ingestTick(in) {
			t.Errorf("accepted bad or delayed tick %+v", in)
		}
	}
	if feed.liveQuote != 100000 || feed.krakenLastTickMs != 0 || feed.quoteAtMs != at {
		t.Fatal("late frame replaced market or refreshed watchdog")
	}
	if stale, _ := feed.freshnessLocked(); !stale {
		t.Fatal("old quote restored as live")
	}
	if !feed.ingestTick(usdTickInput{feed: VenueKraken, price: 100010, tsMs: now.UnixMilli()}) {
		t.Fatal("failed to recover on valid frame")
	}
}
