package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func wsURLFromHTTP(srv *httptest.Server) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func startMockWSServer(t *testing.T, handler func(ctx context.Context, conn *websocket.Conn)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		handler(r.Context(), conn)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFeedHubMockExchangeWebSocketsAndLazyLifecycle(t *testing.T) {
	nowMs := int64(1760003600000)

	var hlSubs []string
	var hlMu sync.Mutex
	hlSrv := startMockWSServer(t, func(ctx context.Context, conn *websocket.Conn) {
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var msg struct {
				Method       string `json:"method"`
				Subscription struct {
					Type string `json:"type"`
					Coin string `json:"coin"`
				} `json:"subscription"`
			}
			if json.Unmarshal(raw, &msg) != nil || msg.Method != "subscribe" {
				continue
			}
			hlMu.Lock()
			hlSubs = append(hlSubs, msg.Subscription.Type+":"+msg.Subscription.Coin)
			hlMu.Unlock()
			if msg.Subscription.Type == "trades" {
				payload, _ := json.Marshal(map[string]any{
					"channel": "trades",
					"data": []map[string]any{
						{"coin": msg.Subscription.Coin, "side": "B", "px": "94525.5", "sz": "0.5", "time": nowMs + 100, "tid": 901},
						{"coin": msg.Subscription.Coin, "side": "A", "px": "94530.0", "sz": "0.2", "time": nowMs + 200, "tid": 902},
					},
				})
				_ = conn.Write(ctx, websocket.MessageText, payload)
			} else if msg.Subscription.Type == "l2Book" {
				payload, _ := json.Marshal(map[string]any{
					"channel": "l2Book",
					"data": map[string]any{
						"coin": msg.Subscription.Coin,
						"time": nowMs + 150,
						"levels": [][]map[string]string{
							{{"px": "94520", "sz": "2.0"}},
							{{"px": "94535", "sz": "1.5"}},
						},
					},
				})
				_ = conn.Write(ctx, websocket.MessageText, payload)
			}
		}
	})

	binSrv := startMockWSServer(t, func(ctx context.Context, conn *websocket.Conn) {
		_, _, err := conn.Read(ctx)
		if err != nil {
			return
		}
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"stream":"btcusdt@trade","data":{"e":"trade","s":"BTCUSDT","t":71,"p":"94510.25","q":"0.4","T":1760003600100,"m":false}}`))
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"stream":"btcusdt@depth20@100ms","data":{"bids":[["94500","1.0"]],"asks":[["94515","2.0"]]}}`))
		<-ctx.Done()
	})

	bybitSrv := startMockWSServer(t, func(ctx context.Context, conn *websocket.Conn) {
		_, _, err := conn.Read(ctx)
		if err != nil {
			return
		}
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"topic":"orderbook.50.BTCUSDT","type":"snapshot","ts":1760003600100,"data":{"s":"BTCUSDT","b":[["94490","3.0"],["94480","1.0"]],"a":[["94510","2.0"],["94520","4.0"]]}}`))
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"topic":"orderbook.50.BTCUSDT","type":"delta","ts":1760003600200,"data":{"s":"BTCUSDT","b":[["94490","0"]],"a":[["94525","1.5"]]}}`))
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"topic":"publicTrade.BTCUSDT","type":"snapshot","data":[{"i":"by-1","T":1760003600300,"p":"94505","v":"0.75","S":"Buy"}]}`))
		<-ctx.Done()
	})

	krakenSrv := startMockWSServer(t, func(ctx context.Context, conn *websocket.Conn) {
		for i := 0; i < 2; i++ {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"channel":"book","type":"snapshot","data":[{"symbol":"BTC/USD","bids":[{"price":94400,"qty":1.2},{"price":94390,"qty":2.0}],"asks":[{"price":94410,"qty":1.5}],"timestamp":"2025-10-09T09:53:20.100Z"}]}`))
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"channel":"book","type":"update","data":[{"symbol":"BTC/USD","bids":[{"price":94400,"qty":0}],"asks":[{"price":94415,"qty":0.8}],"timestamp":"2025-10-09T09:53:20.200Z"}]}`))
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"channel":"trade","type":"update","data":[{"symbol":"BTC/USD","side":"buy","qty":0.25,"price":94405,"trade_id":88,"timestamp":"2025-10-09T09:53:20.300Z"}]}`))
		<-ctx.Done()
	})

	// Seed HTTP responses for candle backfill test while WS provides live ticks.
	mockHTTP := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Hostname() {
		case "api.hyperliquid.xyz":
			return jsonResponse(200, `[{"t":1760003600000,"o":"94500","h":"94520","l":"94490","c":"94510","v":"0.6","n":3}]`), nil
		default:
			return jsonResponse(404, "not found"), nil
		}
	})

	svc, err := NewService(Config{
		DataDir:       t.TempDir(),
		FixtureMode:   false,
		Now:           func() time.Time { return time.UnixMilli(nowMs + 300).UTC() },
		HTTPTransport: mockHTTP,
		WSEndpoints: map[string]string{
			VenueHyperliquid: wsURLFromHTTP(hlSrv),
			VenueBinance:     wsURLFromHTTP(binSrv),
			VenueBybit:       wsURLFromHTTP(bybitSrv),
			VenueKraken:      wsURLFromHTTP(krakenSrv),
		},
		FeedIdleGrace: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// Must remain 100% lazy at cold start (0 active WS workers).
	if n := svc.ActiveFeedConnections(); n != 0 {
		t.Fatalf("expected 0 active WS connections before AcquireFeed, got %d", n)
	}

	busCh, cancelBus := svc.Subscribe(Filter{Type: "trade"})
	defer cancelBus()

	relHLBTC := svc.AcquireFeed(VenueHyperliquid, "BTC")
	relHLETH := svc.AcquireFeed(VenueHyperliquid, "ETH")
	relBIN := svc.AcquireFeed(VenueBinance, "BTCUSDT")
	relBYB := svc.AcquireFeed(VenueBybit, "BTCUSDT")
	relKRK := svc.AcquireFeed(VenueKraken, "XBTUSD")

	waitFeed(t, func() bool { return svc.ActiveFeedConnections() == 4 })
	// Wait until all 4 venues report trades into FeedCache.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		tHL, _, okHL := svc.cache.RecentTrades(VenueHyperliquid, "BTC", 10)
		tBIN, _, okBIN := svc.cache.RecentTrades(VenueBinance, "BTCUSDT", 10)
		tBYB, _, okBYB := svc.cache.RecentTrades(VenueBybit, "BTCUSDT", 10)
		tKRK, _, okKRK := svc.cache.RecentTrades(VenueKraken, "XBTUSD", 10)
		bBYB, _, hasBookBYB := svc.cache.GetOrderBook(VenueBybit, "BTCUSDT", 10)
		bKRK, _, hasBookKRK := svc.cache.GetOrderBook(VenueKraken, "XBTUSD", 10)
		if okHL && okBIN && okBYB && okKRK && len(tHL) >= 2 && len(tBIN) >= 1 && len(tBYB) >= 1 && len(tKRK) >= 1 && hasBookBYB && len(bBYB.Bids) == 1 && len(bBYB.Asks) == 3 && hasBookKRK && len(bKRK.Bids) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Verify Bus received trade event.
	select {
	case <-busCh:
	case <-time.After(time.Second):
		t.Fatal("expected trade event published on Bus from WS adapter")
	}

	// Verify Bybit delta deleted bid 94490 cleanly (leaving 94480).
	bybitBook, err := svc.GetOrderBook(context.Background(), VenueBybit, "BTCUSDT", 10)
	if err != nil || len(bybitBook.Bids) != 1 || bybitBook.Bids[0].Price != 94480 {
		t.Fatalf("expected Bybit L2 delta deletion to leave bid 94480, got %+v err=%v", bybitBook, err)
	}

	// Verify Kraken delta deleted bid 94400 cleanly (leaving 94390).
	krkBook, _, okKrk := svc.cache.GetOrderBook(VenueKraken, "XBTUSD", 10)
	if !okKrk || len(krkBook.Bids) != 1 || krkBook.Bids[0].Price != 94390 || len(krkBook.Asks) != 2 {
		t.Fatalf("expected Kraken L2 delta deletion + add, got %+v", krkBook)
	}

	// Verify Hyperliquid live WS trades enrich GetFootprint as SourceKind="ticks".
	fp, err := svc.GetFootprint(context.Background(), VenueHyperliquid, "BTC", "1m", 0, 5)
	if err != nil || len(fp.Bars) == 0 {
		t.Fatalf("GetFootprint failed: %+v err=%v", fp, err)
	}
	lastFP := fp.Bars[len(fp.Bars)-1]
	if lastFP.SourceKind != "ticks" || lastFP.Delta <= 0 {
		t.Fatalf("expected live WS ticks footprint with SourceKind=ticks, got %+v", lastFP)
	}

	// Release all feeds and verify idle wind-down closes all workers cleanly.
	relHLBTC()
	relHLETH()
	relBIN()
	relBYB()
	relKRK()

	stopDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(stopDeadline) && svc.ActiveFeedConnections() > 0 {
		time.Sleep(15 * time.Millisecond)
	}
	if n := svc.ActiveFeedConnections(); n != 0 {
		t.Fatalf("expected 0 active WS connections after idle grace, got %d", n)
	}

	// FixtureMode must make zero WS dials even if AcquireFeed is invoked.
	var fixDials atomic.Int32
	fixWSSrv := startMockWSServer(t, func(ctx context.Context, conn *websocket.Conn) {
		fixDials.Add(1)
	})
	fixSvc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		WSEndpoints: map[string]string{VenueHyperliquid: wsURLFromHTTP(fixWSSrv)},
	})
	if err != nil {
		t.Fatalf("NewService(FixtureMode) failed: %v", err)
	}
	defer func() { _ = fixSvc.Close() }()
	relFix := fixSvc.AcquireFeed(VenueHyperliquid, "BTC")
	defer relFix()
	time.Sleep(30 * time.Millisecond)
	if fixDials.Load() != 0 || fixSvc.ActiveFeedConnections() != 0 {
		t.Fatalf("expected zero WS dials in FixtureMode, got dials=%d conns=%d", fixDials.Load(), fixSvc.ActiveFeedConnections())
	}
}

func TestSingleFlightCoalescingAndSolanaPoolCache(t *testing.T) {
	nowSec := int64(1760003600)
	var mu sync.Mutex
	curTime := time.Unix(nowSec, 0).UTC()
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return curTime
	}

	var hlCandleCalls atomic.Int32
	var dexCalls atomic.Int32
	var geckoCalls atomic.Int32

	barrier := make(chan struct{})
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         nowFn,
		HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Hostname() {
			case "api.hyperliquid.xyz":
				if hlCandleCalls.Add(1) == 1 {
					<-barrier
				}
				return jsonResponse(200, `[{"t":1760000000000,"o":"94000","h":"94100","l":"93900","c":"94050","v":"12.5","n":40}]`), nil
			case "api.dexscreener.com":
				dexCalls.Add(1)
				return jsonResponse(200, `{"pairs":[{"chainId":"solana","pairAddress":"PoolAddr12345678901234567890123456"}]}`), nil
			case "api.geckoterminal.com":
				geckoCalls.Add(1)
				return jsonResponse(200, `{"data":{"attributes":{"ohlcv_list":[[1760000000,210.0,215.0,209.0,214.0,1500.0]]}}}`), nil
			default:
				return nil, errors.New("unexpected host: " + r.URL.Hostname())
			}
		}),
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// 10 concurrent identical candle fetches must coalesce into 1 upstream request.
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cs, err := svc.GetCandles(context.Background(), VenueHyperliquid, "BTC", "1h", TransformOptions{Style: StyleStandard}, 50)
			if err != nil {
				errs <- err
				return
			}
			if len(cs.Candles) == 0 {
				errs <- errors.New("empty candles")
			}
		}()
	}
	time.Sleep(25 * time.Millisecond)
	close(barrier)
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent GetCandles failed: %v", e)
	}
	if n := hlCandleCalls.Load(); n != 1 {
		t.Fatalf("expected 1 coalesced Hyperliquid candle request across 10 callers, got %d", n)
	}

	// 5 sequential Solana candle calls across advancing 25s steps (past 20s GeckoTerminal candle TTL)
	// must hit DexScreener only once thanks to 15m Solana pool cache.
	mint := "So11111111111111111111111111111111111111112"
	for i := 0; i < 5; i++ {
		if _, err := svc.GetCandles(context.Background(), VenueSolana, mint, "1h", TransformOptions{Style: StyleStandard}, 20); err != nil {
			t.Fatalf("Solana GetCandles step %d failed: %v", i, err)
		}
		mu.Lock()
		curTime = curTime.Add(25 * time.Second)
		mu.Unlock()
	}
	if d := dexCalls.Load(); d != 1 {
		t.Fatalf("expected 1 DexScreener lookup across 5 sequential Solana requests, got %d", d)
	}
	if g := geckoCalls.Load(); g != 5 {
		t.Fatalf("expected 5 GeckoTerminal OHLCV fetches after candle TTL expiry, got %d", g)
	}
}

func TestLiveTickAndVolumeStylesAndCohortWindowSorting(t *testing.T) {
	nowSec := int64(1760003600)
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { return time.Unix(nowSec, 0).UTC() },
		HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Hostname() {
			case "data-api.binance.vision":
				if r.URL.Path == "/api/v3/klines" {
					return jsonResponse(200, `[[1760000000000,"100","105","99","104","50",1760003599999,"0",20,"30"]]`), nil
				}
				if r.URL.Path == "/api/v3/trades" {
					return jsonResponse(200, `[
						{"id":1,"price":"100.0","qty":"4.0","time":1760000001000,"isBuyerMaker":false},
						{"id":2,"price":"101.0","qty":"6.0","time":1760000002000,"isBuyerMaker":false},
						{"id":3,"price":"102.0","qty":"5.0","time":1760000003000,"isBuyerMaker":true},
						{"id":4,"price":"103.0","qty":"5.0","time":1760000004000,"isBuyerMaker":false}
					]`), nil
				}
			case "stats-data.hyperliquid.xyz":
				return jsonResponse(200, `{"leaderboardRows":[
					{"ethAddress":"0x1111111111111111111111111111111111111111","displayName":"week-king","accountValue":"100000","windowPerformances":[["day",{"roi":"0.01"}],["week",{"roi":"0.55"}],["month",{"roi":"0.20"}]]},
					{"ethAddress":"0x2222222222222222222222222222222222222222","displayName":"day-sprinter","accountValue":"100000","windowPerformances":[["day",{"roi":"0.35"}],["week",{"roi":"0.10"}],["month",{"roi":"0.05"}]]}
				]}`), nil
			}
			return jsonResponse(404, "not found"), nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tickSeries, err := svc.GetCandles(context.Background(), VenueBinance, "BTCUSDT", "1m", TransformOptions{Style: StyleTick, TickCount: 2}, 10)
	if err != nil {
		t.Fatalf("live StyleTick failed: %v", err)
	}
	if len(tickSeries.Candles) != 2 || tickSeries.Candles[0].Trades != 2 || tickSeries.Candles[1].Close != 103.0 {
		t.Fatalf("expected 2 tick bars from live REST trades, got %+v", tickSeries.Candles)
	}

	volSeries, err := svc.GetCandles(context.Background(), VenueBinance, "BTCUSDT", "1m", TransformOptions{Style: StyleVolume, VolumeThreshold: 10.0}, 10)
	if err != nil {
		t.Fatalf("live StyleVolume failed: %v", err)
	}
	if len(volSeries.Candles) != 2 || volSeries.Candles[0].Volume != 10.0 || volSeries.Candles[1].Volume != 10.0 {
		t.Fatalf("expected 2 volume bars (10.0 each) from live trades, got %+v", volSeries.Candles)
	}

	dayCohorts, err := svc.GetCohorts(context.Background(), "day")
	if err != nil || len(dayCohorts.Entries) != 2 || dayCohorts.Entries[0].DisplayName != "day-sprinter" || dayCohorts.Entries[0].Rank != 1 {
		t.Fatalf("expected day window sorted with day-sprinter #1, got %+v err=%v", dayCohorts, err)
	}
	weekCohorts, err := svc.GetCohorts(context.Background(), "week")
	if err != nil || len(weekCohorts.Entries) != 2 || weekCohorts.Entries[0].DisplayName != "week-king" || weekCohorts.Entries[0].Rank != 1 {
		t.Fatalf("expected week window sorted with week-king #1, got %+v err=%v", weekCohorts, err)
	}
	if _, err := svc.GetCohorts(context.Background(), "decade"); err == nil {
		t.Fatal("expected invalid cohort window rejection")
	}
}

func TestFeedHubGenerationPreventsRunningClobberOnStopRestart(t *testing.T) {
	wsSrv := startMockWSServer(t, func(ctx context.Context, conn *websocket.Conn) {
		<-ctx.Done()
	})
	hub := newFeedHub(hubOptions{
		cache:        newFeedCache(time.Now),
		bus:          NewBus(),
		wsEndpoints:  map[string]string{VenueHyperliquid: wsURLFromHTTP(wsSrv)},
		idleGrace:    30 * time.Millisecond,
		emitInterval: 10 * time.Millisecond,
	})
	defer hub.Close()

	rel1 := hub.Acquire(VenueHyperliquid, "BTC")
	waitFeed(t, func() bool { return hub.ActiveConnections() == 1 })
	rel1()
	// Exercise rapid stop/re-acquire across idle grace window under -race.
	for i := 0; i < 4; i++ {
		time.Sleep(15 * time.Millisecond)
		rel := hub.Acquire(VenueHyperliquid, "BTC")
		if n := hub.ActiveConnections(); n != 1 {
			t.Fatalf("iter %d: expected 1 active connection after re-acquire, got %d", i, n)
		}
		rel()
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && hub.ActiveConnections() > 0 {
		time.Sleep(15 * time.Millisecond)
	}
	if n := hub.ActiveConnections(); n != 0 {
		t.Fatalf("expected 0 active connections after idle settle, got %d", n)
	}
}

func TestFeedHubOptionsIsolation(t *testing.T) {
	endpoints := map[string]string{"  HYPERLIQUID  ": " ws://localhost/fixture "}
	hub := newFeedHub(hubOptions{wsEndpoints: endpoints})
	defer hub.Close()
	endpoints["  HYPERLIQUID  "] = "replaced"
	if hub.wsEndpoints[VenueHyperliquid] != "ws://localhost/fixture" || hub.emitInterval != 0 || hub.midsFlushWindow != 0 || hub.idleGrace != defaultFeedIdleGrace || hub.solanaPollFreq != defaultSolanaPricePollFreq {
		t.Fatal("lost explicit feed or timing defaults")
	}
	plain := newFeedHub(hubOptions{})
	defer plain.Close()
	if plain.emitInterval != defaultFeedEmitInterval || plain.bookEmitWindow != defaultBookEmitInterval || plain.midsFlushWindow != defaultAllMidsFlushWindow {
		t.Fatal("live defaults changed")
	}
}

func waitFeed(t *testing.T, check func() bool) {
	t.Helper()
	for until := time.Now().Add(4 * time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
		if check() {
			return
		}
	}
	t.Fatal("feed transition timed out")
}

func TestFeedSocketHealthAndExactGap(t *testing.T) {
	const v = VenueHyperliquidTestnet
	var clock atomic.Int64
	clock.Store(1800000059000)
	var sockets, opened atomic.Int32
	conns := make(chan *websocket.Conn, 4)
	ws := startMockWSServer(t, func(ctx context.Context, c *websocket.Conn) {
		opened.Add(1)
		sockets.Add(1)
		defer sockets.Add(-1)
		if _, _, err := c.Read(ctx); err != nil {
			return
		}
		conns <- c
		for {
			if _, _, e := c.Read(ctx); e != nil {
				return
			}
		}
	})
	var candles, extras atomic.Int32
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.UnixMilli(clock.Load()) }, FeedIdleGrace: 50 * time.Millisecond, WSEndpoints: map[string]string{v: wsURLFromHTTP(ws)}, HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Type string
			Req  struct{ StartTime, EndTime int64 }
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Type != "candleSnapshot" {
			extras.Add(1)
			return nil, errors.New("unexpected recovery request")
		}
		if req.Req.StartTime != 1800000000000 || req.Req.EndTime != 1800000059000 {
			t.Errorf("wrong window %+v", req.Req)
		}
		candles.Add(1)
		return pr5f2JSONResp(200, `[{"t":1800000000000,"o":"10","h":"11","l":"9","c":"10","v":"2"}]`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := s.hub
	h.hlCoinFn = nil
	status := func() string { return s.GetVenueTelemetry()[VenueHyperliquid].WSState }
	var release []func()
	for range 12 {
		release = append(release, h.Acquire(v, "BTC"))
	}
	payload, _ := json.Marshal(s.GetVenueTelemetry()[VenueHyperliquid])
	if !strings.Contains(string(payload), `"wsConsumers":12`) {
		t.Errorf("missing consumer count: %s", payload)
	}
	conn := func() *websocket.Conn {
		select {
		case c := <-conns:
			return c
		case <-time.After(3 * time.Second):
			t.Fatal("no upstream socket")
		}
		return nil
	}
	c := conn()
	send := func(msg string) {
		if err := c.Write(t.Context(), websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
	}
	book := func() {
		raw, _ := json.Marshal(map[string]any{"channel": "l2Book", "data": map[string]any{"coin": "BTC", "time": clock.Load(), "levels": [][]map[string]string{{{"px": "10", "sz": "1"}}, {{"px": "11", "sz": "1"}}}}})
		send(string(raw))
	}
	send(`{"channel":"pong"}`)
	if status() == "live" || status() == "connected" {
		t.Errorf("heartbeat promoted socket: %s", status())
	}
	book()
	waitFeed(t, func() bool { _, _, ok := s.cache.GetOrderBook(v, "BTC", 1); return ok })
	if sockets.Load() != 1 || opened.Load() != 1 || status() != "live" {
		t.Errorf("shared socket count %d state %s", sockets.Load(), status())
	}
	c.CloseNow()
	waitFeed(t, func() bool { return sockets.Load() == 0 })
	waitFeed(t, func() bool { return status() == "reconnecting" })
	if status() != "reconnecting" || h.ActiveConnections() != 0 {
		t.Errorf("after loss: %s sockets %d", status(), h.ActiveConnections())
	}
	if _, _, ok := s.cache.GetOrderBook(v, "BTC", 1); ok {
		t.Error("old book survived disconnect")
	}
	clock.Store(1800000060100)
	c = conn()
	send(`{"channel":"pong"}`)
	send(`{"channel":"l2Book","data":{"coin":"ETH","time":1800000060100,"levels":[[{"px":"10","sz":"1"}],[{"px":"11","sz":"1"}]]}}`)
	waitFeed(t, func() bool { return s.GetVenueTelemetry()[VenueHyperliquid].WSStreams[vKey(v, "BTC")].RecoveredMs > 0 })
	if st := status(); st == "connected" || st == "live" {
		t.Errorf("wrong symbol or REST promoted stream: %s", st)
	}
	book()
	waitFeed(t, func() bool { return candles.Load() > 0 })
	if extras.Load() != 0 {
		t.Errorf("unexpected REST calls %d", extras.Load())
	}
	waitFeed(t, func() bool { return status() == "live" })
	clock.Add(6000)
	send(`{"channel":"pong"}`)
	if status() != "stale" {
		t.Errorf("stale feed: %s", status())
	}
	for _, f := range release {
		f()
	}
	waitFeed(t, func() bool { return sockets.Load() == 0 && status() == "idle" && h.ActiveConnections() == 0 })
}

func TestFeedSocketBufferedSequenceGap(t *testing.T) {
	for _, tc := range []struct {
		name   string
		deltas []binanceDepthDelta
		want   int64
	}{
		{"snapshot alone", []binanceDepthDelta{{FirstID: 91, FinalID: 99}}, 0},
		{"broken chain", []binanceDepthDelta{{FirstID: 100, FinalID: 101}, {FirstID: 104, FinalID: 105, PrevFinalID: 103}}, -1},
		{"continuous", []binanceDepthDelta{{FirstID: 100, FinalID: 101}, {FirstID: 102, FinalID: 104, PrevFinalID: 101, EventTimeMs: 1800000000555}}, 1800000000555},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &binanceWSAdapter{books: map[string]*binanceDiffBookState{"BTCUSDT": {book: newL2BookState(), pending: tc.deltas}}, depthFn: func(context.Context, string, string, bool) (OrderBookSnapshot, int64, error) {
				return OrderBookSnapshot{Time: 1800000000000, Bids: []OrderBookLevel{{Price: 9, Size: 1}}, Asks: []OrderBookLevel{{Price: 10, Size: 1}}}, 100, nil
			}}
			var got int64
			a.ensureSnapshotAsync("BTCUSDT", true, func(_ string, s OrderBookSnapshot) {
				got = s.Time
				if s.Source == "sequence-gap" {
					got = -1
				}
			})
			a.wait()
			if got != tc.want {
				t.Fatalf("published timestamp %d, want %d", got, tc.want)
			}
		})
	}
}

func TestFeedSocketUnrecoveredAndSameMinute(t *testing.T) {
	const v = VenueLighterTestnet
	now := time.Unix(1800000001, 0)
	st := &StreamHealth{}
	vr := &venueRunner{venue: v, ready: true, running: true, socket: true, streams: map[string]*StreamHealth{"BTC": st}}
	var requests atomic.Int32
	h := newFeedHub(hubOptions{now: func() time.Time { return now }, cache: newFeedCache(func() time.Time { return now }), onReconnect: func(_ context.Context, venue, sym string, from, until int64) bool {
		requests.Add(1)
		if venue != v || sym != "BTC" || from != 1800000000 || until != 1800000120 {
			t.Errorf("incorrect history window %s %s %d %d", venue, sym, from, until)
		}
		return false
	}})
	defer h.Close()
	h.venues[v] = vr
	status := func() StreamHealth { return h.VenueWSStates()[VenueLighter].Streams[vKey(v, "BTC")] }
	h.dropped(vr, 0)
	vr.socket = true
	h.subscribed(t.Context(), vr, 0)
	if requests.Load() != 0 || status().State != "subscribed" {
		t.Fatal("same minute required REST or promoted stream")
	}
	h.ingestOrderBook(v, "BTC", OrderBookSnapshot{Source: "sequence-gap"})
	h.observe(vr, "BTC", now.UnixMilli())
	if got := status(); got.State != "gap" || got.SequenceGaps != 1 {
		t.Fatalf("trade hid depth gap %+v", got)
	}
	h.dropped(vr, 0)
	now = now.Add(time.Minute)
	h.dropped(vr, 0)
	now = now.Add(time.Minute)
	vr.socket = true
	h.subscribed(t.Context(), vr, 0)
	h.ingestOrderBook(v, "BTC", buildOrderBookSnapshot(v, "BTC", now.UnixMilli(), []OrderBookLevel{{Price: 1, Size: 1}}, []OrderBookLevel{{Price: 2, Size: 1}}, v))
	h.wg.Wait()
	if got := status(); requests.Load() != 1 || got.State != "gap" || got.MissingFrom != 1800000000 || got.LastSnapshotMs != now.UnixMilli() || got.RecoveredMs != 0 {
		t.Fatalf("incomplete recovery %+v", got)
	}
}

func TestFeedSocketOtherSymbolCannotAuthorizeTradeCache(t *testing.T) {
	now := time.Now()
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) { return nil, errors.New("no REST") })})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const v = VenueHyperliquidTestnet
	s.hub.venues[v] = &venueRunner{venue: v, socket: true, ready: true, running: true, streams: map[string]*StreamHealth{"BTC": {fresh: true, LastEventMs: now.UnixMilli()}}}
	for _, sym := range []string{"BTC", "ETH"} {
		s.cache.AppendTrade(v, sym, TradeTick{Time: now.UnixMilli(), Price: 10, Size: 1})
		trades, err := s.GetTrades(t.Context(), v, sym, 1)
		if (err == nil && len(trades) > 0) != (sym == "BTC") {
			t.Errorf("%s served from unrelated stream or lost live ticks, err=%v", sym, err)
		}
	}
}

func TestFeedSocketLighterTestnetMicrosecondBook(t *testing.T) {
	const venue = VenueLighterTestnet
	a := lighterWSAdapter{venue: venue, idToSym: map[int]string{4096: "BTC"}}
	var book OrderBookSnapshot
	recv := func(_ string, b OrderBookSnapshot) { book = b }
	a.handleFrame([]byte(`{"channel":"order_book:4096","type":"subscribed/order_book","timestamp":1798587770176,"order_book":{"last_updated_at":1798587769732918,"nonce":10589814,"begin_nonce":0,"bids":[{"price":"10","size":"1"}],"asks":[{"price":"11","size":"1"}]}}`), nil, recv, nil)
	if book.Time != 1798587769732 || book.Quality != "sampled" {
		t.Errorf("snapshot %+v", book)
	}
	a.handleFrame([]byte(`{"channel":"order_book:4096","type":"update/order_book","timestamp":1798587770473,"order_book":{"last_updated_at":1798587770454821,"nonce":10589819,"begin_nonce":10589814,"bids":[{"price":"10","size":"2"}]}}`), nil, recv, nil)
	if book.Time != 1798587770454 || book.Sequence != 10589819 || !book.streamObservation(venue, "BTC") {
		t.Errorf("delta %+v", book)
	}
	for _, ts := range []int64{1798587770, 1798587770000, 1798587770000999} {
		if n := normalizeLighterTimestampMs(ts, nil); n != 1798587770000 {
			t.Errorf("timestamp %d became %d", ts, n)
		}
	}
}

func TestDeferredInvalidDepthClearsBook(t *testing.T) {
	clock := func() time.Time { return time.Unix(1800000000, 0) }
	const v = VenueLighter
	cache := newFeedCache(clock)
	h := newFeedHub(hubOptions{cache: cache, now: clock})
	defer h.Close()
	a := lighterWSAdapter{now: clock, idToSym: map[int]string{1: "BTC"}}
	a.setLazyBookEmitter(func(sym string, build func() OrderBookSnapshot) { h.ingestOrderBookLazy(v, sym, build) })
	for _, tc := range []struct {
		bids  string
		stamp int64
	}{
		{`[]`, 1800000000000},
		{`[{"price":"10","size":"1e308"},{"price":"9","size":"1e308"}]`, 1800000000000},
		{`[{"price":"10","size":"1"}]`, 1800000000001},
	} {
		cache.SetOrderBook(v, "BTC", buildOrderBookSnapshot(v, "BTC", clock().UnixMilli(), []OrderBookLevel{{Price: 10, Size: 1}}, []OrderBookLevel{{Price: 11, Size: 1}}, v))
		epoch := cache.bookEpoch(v, "BTC")
		raw := fmt.Sprintf(`{"channel":"order_book:1","type":"subscribed/order_book","timestamp":%d,"order_book":{"nonce":1,"bids":%s,"asks":[{"price":"11","size":"1"}]}}`, tc.stamp, tc.bids)
		a.handleFrame([]byte(raw), nil, func(sym string, snap OrderBookSnapshot) { h.ingestOrderBook(v, sym, snap) }, nil)
		if _, _, ok := cache.GetOrderBook(v, "BTC", 1); ok || cache.bookEpoch(v, "BTC") != epoch+1 {
			t.Fatalf("invalid depth failed to clear cache: %s", raw)
		}
	}
}

func TestExecutableDepthRecovery(t *testing.T) {
	const sym = "BTC"
	const stamp = int64(1800000000000)
	for _, tc := range []string{"replayed after drop", "replayed after eviction", "resubscribe", "regressed time", "conflicting sample", "future", "stale", "wrong symbol", "incomplete", "late HTTP", "sequence rollback", "conflicting sequence"} {
		t.Run(tc, func(t *testing.T) {
			v, base := VenueHyperliquidTestnet, VenueHyperliquid
			if strings.Contains(tc, "sequence") {
				v, base = VenueLighterTestnet, VenueLighter
			}
			var reply string
			now := time.UnixMilli(stamp + 100)
			s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) {
				if reply != "" {
					return jsonResponse(200, reply), nil
				}
				return nil, errors.New("offline")
			})})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			s.hlCatalogCache.set(hlCatalogCacheKey(v), hlCatalog{items: []Instrument{{Venue: v, Symbol: sym, CoinID: sym, LotSize: .001, SzDecimals: 3}}}, time.Minute)
			s.lighterCatalogCache.set(v, []Instrument{{Venue: v, Symbol: sym, TickSize: 1, LotSize: .001}}, time.Minute)
			h := s.hub
			h.bookEmitWindow = 0
			vr := &venueRunner{venue: v, running: true, ready: true, socket: true, streams: map[string]*StreamHealth{sym: {}}}
			h.venues[v] = vr
			book := func(ts int64, bid float64) OrderBookSnapshot {
				return buildOrderBookSnapshot(v, sym, ts, []OrderBookLevel{{Price: bid, Size: 1}}, []OrderBookLevel{{Price: 105, Size: 2}}, v)
			}
			loaded := LoadedFeed(func() *Service { return s })
			open := HistoryReader(func() (*Service, error) { return s, nil })
			ctx := WithTradeMarketVenue(t.Context(), v)
			initial := book(stamp, 100)
			if strings.Contains(tc, "sequence") {
				initial.Quality = "sequence-verified"
				initial.Sequence = 11
			}
			h.ingestOrderBook(v, sym, initial)
			if bid, _, ok := loaded.Top(ctx, base, sym); !ok || bid != 100 {
				t.Fatal("no initial quote")
			}
			bad := book(stamp, 99)
			switch tc {
			case "resubscribe":
				vr.refs = map[string]int{}
				vr.coinAliases = map[string]map[string]int{}
				release1 := h.retain(v, sym, sym)
				release2 := h.retain(v, sym, sym)
				release1()
				if _, _, ok := loaded.Top(ctx, base, sym); !ok {
					t.Fatal("first unsubscribe invalidated a shared book")
				}
				release2()
				defer h.retain(v, sym, sym)()
				bad = initial
			case "replayed after drop", "replayed after eviction", "late HTTP":
				h.dropped(vr, 0)
				if tc == "replayed after eviction" {
					now = now.Add(10 * time.Millisecond)
					if s.cache.EvictIdleShards(time.Millisecond) != 1 {
						t.Fatal("expected eviction")
					}
				}
				vr.socket = true
				h.subscribed(ctx, vr, 0)
				bad = initial
			case "future":
				bad.Time = now.UnixMilli() + 1
			case "stale":
				bad.Time = now.UnixMilli() - 3001
			case "regressed time":
				bad.Time--
			case "wrong symbol":
				bad.Symbol = "ETH"
				bad.Time++
			case "incomplete":
				bad.Quality = "incomplete"
				bad.Time++
			case "sequence rollback":
				bad.Time++
				bad.Quality = "sequence-verified"
				bad.Sequence = 10
			case "conflicting sequence":
				bad.Time++
				bad.Quality = "sequence-verified"
				bad.Sequence = 11
			}
			if tc == "late HTTP" {
				reply = `{"coin":"BTC","time":1800000000000,"levels":[[{"px":"100","sz":"1"}],[{"px":"105","sz":"1"}]]}`
			} else {
				h.ingestOrderBook(v, sym, bad)
			}
			if bid, ask, ok := loaded.Top(ctx, base, sym); ok {
				t.Errorf("unsafe top %g/%g", bid, ask)
			}
			if _, _, err := open.Depth(ctx, base, sym); err == nil {
				t.Error("unsafe depth accepted")
			}
			reply = ""
			fresh := book(stamp+200, 102)
			now = time.UnixMilli(fresh.Time)
			h.ingestOrderBook(v, sym, fresh)
			if bid, _, ok := loaded.Top(ctx, base, sym); !ok || bid != 102 {
				t.Fatalf("fresh recovery bid=%g ok=%v", bid, ok)
			}
		})
	}
}

func TestMarketReconnectChurn(t *testing.T) {
	const v = VenueHyperliquidTestnet
	var opened, active atomic.Int32
	type request struct {
		op, coin string
		conn     *websocket.Conn
	}
	requests := make(chan request, 8)
	server := startMockWSServer(t, func(ctx context.Context, c *websocket.Conn) {
		opened.Add(1)
		active.Add(1)
		defer active.Add(-1)
		for {
			_, raw, err := c.Read(ctx)
			if err != nil {
				return
			}
			var msg struct {
				Method       string
				Subscription struct{ Type, Coin string }
			}
			if json.Unmarshal(raw, &msg) == nil && msg.Subscription.Type == "trades" {
				select {
				case requests <- request{msg.Method, msg.Subscription.Coin, c}:
				case <-ctx.Done():
					return
				}
			}
		}
	})
	var clock atomic.Int64
	clock.Store(1800000000000)
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.UnixMilli(clock.Load()) }, WSEndpoints: map[string]string{v: wsURLFromHTTP(server)}, FeedIdleGrace: 20 * time.Millisecond, HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.hub.hlCoinFn = nil
	expect := func(op, coin string) *websocket.Conn {
		t.Helper()
		select {
		case r := <-requests:
			if r.op != op || r.coin != coin {
				t.Fatalf("expected %s %s, got %s %s", op, coin, r.op, r.coin)
			}
			return r.conn
		case <-time.After(7 * time.Second):
			t.Fatalf("missing %s %s", op, coin)
		}
		return nil
	}
	tab := func(coin string) (<-chan string, func()) {
		t.Helper()
		ids := make(chan string, 8)
		f := Filter{Type: "trade", Venue: v, Symbol: coin}
		stop, e := s.SubscribeTopic(t.Context(), "trade:"+v+":"+coin, f, func(_ string, e Event) ([]byte, error) {
			if e.Gap {
				return []byte("gap"), nil
			}
			return []byte(e.Payload.(TradeTick).ID), nil
		}, func(data []byte) {
			select {
			case ids <- string(data):
			default:
				t.Error("tab overflow")
			}
		})
		if e != nil {
			t.Fatal(e)
		}
		return ids, stop
	}
	heap := func() runtime.MemStats { runtime.GC(); var m runtime.MemStats; runtime.ReadMemStats(&m); return m }
	started := time.Now()
	before := heap()
	g := runtime.NumGoroutine()
	slow, off := s.Subscribe(Filter{Type: "trade", Venue: v, Symbol: "BTC"})
	late, unsub := s.Subscribe(Filter{Type: "trade", Venue: v, Symbol: "ETH"})
	ids, stop := tab("BTC")
	c := expect("subscribe", "BTC")
	for i := range 32 {
		if i > 0 && i%8 == 0 {
			if i == 8 {
				// An active symbol's gap still requires recovery.
				if err := c.Write(t.Context(), websocket.MessageText, []byte(`{"channel":"l2Book","data":{"coin":"BTC","levels":[[],[]]}}`)); err != nil {
					t.Fatal(err)
				}
			} else {
				c.CloseNow()
			}
			c = expect("subscribe", "BTC")
		}
		next, done := tab("BTC")
		stop()
		stop()
		ids, stop = next, done
		_, closeETH := tab("ETH")
		if expect("subscribe", "ETH") != c {
			t.Fatal("duplicate upstream")
		}
		closeETH()
		expect("unsubscribe", "ETH")
		// A late invalid book for the retired symbol must not reconnect BTC.
		if err := c.Write(t.Context(), websocket.MessageText, []byte(`{"channel":"l2Book","data":{"coin":"ETH","levels":[[],[]]}}`)); err != nil {
			t.Fatal(err)
		}
		payload := `{"channel":"trades","data":[`
		for j, coin := range []string{"ETH", "BTC", "BTC", "BTC"} {
			if j != 0 {
				payload += ","
			}
			payload += fmt.Sprintf(`{"coin":"%s","px":"10","sz":"1","side":"B","time":%d,"tid":%d}`, coin, clock.Add(1), 1000+i*4+j)
		}
		if err := c.Write(t.Context(), websocket.MessageText, []byte(payload+"]}")); err != nil {
			t.Fatal(err)
		}
		for j := 1; j <= 3; j++ {
			select {
			case got := <-ids:
				if got != fmt.Sprint(1000+i*4+j) {
					t.Fatalf("cycle %d received %s", i, got)
				}
			case <-time.After(time.Second):
				t.Fatal("missing live trade", i)
			}
		}
	}
	if len(late) != 0 || s.cache.shard(v, "ETH", false) != nil {
		t.Errorf("retired symbol received %d trades, shards=%d", len(late), s.cache.ShardCount())
	}
	if len(slow) != subscriberBufferSize {
		t.Fatal("slow queue was not bounded")
	}
	for i := uint64(33); i <= 96; i++ {
		ev := <-slow
		if ev.Delivery != i || ev.Gap != (i > 64) {
			t.Fatalf("delivery=%d gap=%v", ev.Delivery, ev.Gap)
		}
	}
	stop()
	off()
	unsub()
	waitFeed(t, func() bool { return active.Load() == 0 && s.hub.ActiveConnections() == 0 })
	clock.Add((defaultShardIdleMaxAge + time.Second).Milliseconds())
	if err := s.MaintainHistory(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.hub.mu.Lock()
	vr := s.hub.venues[v]
	retained := len(vr.refs) + len(vr.streams) + len(vr.coinAliases) + len(s.hub.bookPending)
	idle := vr.idleTimer == nil && !vr.running
	s.hub.mu.Unlock()
	s.topics.mu.Lock()
	topics := len(s.topics.active)
	s.topics.mu.Unlock()
	after := heap()
	t.Logf("elapsed=%v opened=%d active=%d topics=%d listeners=%d shards=%d refs/pending=%d heap change=%d objects change=%d goroutines=%d->%d", time.Since(started), opened.Load(), active.Load(), topics, s.bus.SubscriberCount(), s.cache.ShardCount(), retained, int64(after.HeapAlloc)-int64(before.HeapAlloc), int64(after.HeapObjects)-int64(before.HeapObjects), g, runtime.NumGoroutine())
	if opened.Load() != 4 || !idle || retained+topics+s.bus.SubscriberCount()+s.cache.ShardCount() != 0 {
		t.Fatal("unexpected reconnect or incomplete drain")
	}
}

func TestExecutableStreamRecovery(t *testing.T) {
	for _, mode := range []string{"reconnect", "invalidation", "during lookup", "idle eviction"} {
		t.Run(mode, func(t *testing.T) {
			const v = VenueLighterTestnet
			const sym = "BTC"
			now := time.Unix(1800000000, 0)
			s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			s.lighterCatalogCache.set(v, []Instrument{{Venue: v, Symbol: sym, TickSize: 1, LotSize: .001}}, time.Minute)
			h := s.hub
			h.bookEmitWindow = 0
			vr := &venueRunner{venue: v, running: true, socket: true, streams: map[string]*StreamHealth{sym: {}}}
			h.venues[v] = vr
			adapter := func() *lighterWSAdapter {
				a := &lighterWSAdapter{venue: v, now: h.now, idToSym: map[int]string{1: sym}}
				a.setLazyBookEmitter(func(symbol string, build func() OrderBookSnapshot) { h.ingestOrderBookLazy(v, symbol, build) })
				return a
			}
			a := adapter()
			frame := func(kind string, stamp, seq int64, levels string) {
				raw := fmt.Sprintf(`{"channel":"order_book:1","type":"%s/order_book","timestamp":%d,"order_book":{"nonce":%d,"begin_nonce":%d,%s}}`, kind, stamp, seq, seq-1, levels)
				a.handleFrame([]byte(raw), nil, func(symbol string, b OrderBookSnapshot) { h.ingestOrderBook(v, symbol, b) }, nil)
			}
			seed := func(stamp, seq int64, bid int) {
				frame("subscribed", stamp, seq, fmt.Sprintf(`"bids":[{"price":"%d","size":"1"}],"asks":[{"price":"105","size":"1"}]`, bid))
			}
			top := func() float64 {
				bid, _, _ := LoadedFeed(func() *Service { return s }).Top(WithTradeMarketVenue(t.Context(), v), VenueLighter, sym)
				return bid
			}
			start := now.UnixMilli()
			seed(start-1, 9, 100)
			frame("update", start, 10, `"asks":[{"price":"105","size":"1"}]`)
			if top() != 100 {
				t.Fatal("no initial streaming quote")
			}
			now = now.Add(50 * time.Millisecond)
			events, stop := s.Subscribe(Filter{Type: "orderbook", Venue: v, Symbol: sym})
			defer stop()
			switch mode {
			case "reconnect":
				h.dropped(vr, 0)
				vr.socket = true
				h.subscribed(t.Context(), vr, 0)
				a = adapter()
				seed(start, 10, 100)
			case "invalidation", "idle eviction":
				h.ingestOrderBook(v, sym, OrderBookSnapshot{Source: "sequence-gap"})
			case "during lookup":
				// Invalidate after the cached stream read, at its age check.
				reads := 0
				s.now = func() time.Time {
					reads++
					if reads == 2 {
						h.dropped(vr, 0)
					}
					return now
				}
				if bid := top(); bid != 0 || vr.socket {
					t.Errorf("quote survived disconnect: %g", bid)
				}
				vr.socket = true
				h.subscribed(t.Context(), vr, 0)
				a = adapter()
			}
			now = now.Add(50 * time.Millisecond)
			if mode == "idle eviction" && s.cache.EvictIdleShards(time.Millisecond) != 1 {
				t.Fatal("expected eviction")
			}
			frame("update", now.UnixMilli(), 11, `"asks":[{"price":"105","size":"2"}]`)
			if bid := top(); bid != 0 {
				t.Errorf("delta revived prior bid %g", bid)
			}
			now = now.Add(50 * time.Millisecond)
			if len(events) != 1 || !(<-events).Gap {
				t.Errorf("expected a single loss notification, queued=%d", len(events))
			}
			seed(now.UnixMilli(), 20, 102)
			now = now.Add(time.Millisecond)
			frame("update", now.UnixMilli(), 21, `"asks":[{"price":"105","size":"3"}]`)
			if bid := top(); bid != 102 {
				t.Errorf("fresh bid=%g", bid)
			}
		})
	}
}
