package marketdata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFeedCacheUpsertDuplicateTimesNoPanic(t *testing.T) {
	fc := newFeedCache(nil)
	bars, err := sanitizeCandles([]Candle{
		{Time: 1760000000, Open: 100, High: 105, Low: 99, Close: 102, Volume: 10},
		{Time: 1760000000, Open: 101, High: 108, Low: 98, Close: 106, Volume: 14},
	})
	if err != nil {
		t.Fatalf("sanitizeCandles failed: %v", err)
	}
	if len(bars) != 1 || bars[0].High != 108 || bars[0].Low != 98 || bars[0].Close != 106 {
		t.Fatalf("expected deduped merged bar, got %+v", bars)
	}

	// Empty cache + raw slice containing duplicate timestamps must never panic.
	dupRaw := []Candle{
		{Time: 1760000000, Open: 100, High: 105, Low: 99, Close: 102, Volume: 10},
		{Time: 1760000000, Open: 101, High: 106, Low: 98, Close: 104, Volume: 12},
	}
	out := fc.UpsertCandles(VenueHyperliquid, "BTC", "1h", dupRaw)
	if len(out) != 1 || out[0].Close != 104 {
		t.Fatalf("unexpected UpsertCandles output: %+v", out)
	}
}

func TestRecorderCanonicalTargetSetAndDerivativesGuard(t *testing.T) {
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return time.Unix(1760003600, 0).UTC() },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if _, err := svc.UpdateRecorderConfig(t.Context(), RecorderConfig{
		Enabled:           true,
		RecordTrades:      true,
		RecordDerivatives: false,
		RecordOrderbook:   false,
		Symbols: []RecorderTarget{
			{Venue: VenueHyperliquid, Symbol: "BTC-PERP", Base: "BTC"},
		},
	}); err != nil {
		t.Fatalf("UpdateRecorderConfig: %v", err)
	}
	time.Sleep(30 * time.Millisecond)

	// Publish canonical "BTC" event from WS (recorder config used "BTC-PERP").
	svc.Publish(Event{
		Type:      "trade",
		Venue:     VenueHyperliquid,
		Symbol:    "BTC",
		Timestamp: 1760003600000,
		Payload: TradeTick{
			ID:    "t1",
			Time:  1760003600000,
			Price: 95000,
			Size:  0.5,
			Side:  "buy",
		},
	})
	if svc.bus.HasSubscribers(Event{Type: "footprint", Venue: VenueHyperliquid, Symbol: "BTC", Interval: "1m"}) {
		t.Fatal("recorder must not subscribe to footprint events")
	}
	time.Sleep(30 * time.Millisecond)
	// Stop triggers flushBuffers before returning.
	svc.StopRecorder()

	rows, qErr := svc.store.QueryRecordedTrades(t.Context(), VenueHyperliquid, "BTC", "", 0, 0, 10)
	if qErr != nil || len(rows) != 1 || rows[0].Price != 95000 {
		t.Fatalf("expected canonical BTC trade recorded for BTC-PERP target, got rows=%+v err=%v", rows, qErr)
	}
}

func TestHyperliquidCatalogPerpsAndSpotParsing(t *testing.T) {
	var perpHits, spotHits atomic.Int32
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { return time.Unix(1760003600, 0).UTC() },
		HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Hostname() == "api.hyperliquid.xyz" && r.URL.Path == "/info" {
				var req struct {
					Type string `json:"type"`
					Req  struct {
						Coin string `json:"coin"`
					} `json:"req"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				switch req.Type {
				case "metaAndAssetCtxs":
					perpHits.Add(1)
					return jsonResponse(200, `[{"universe":[{"name":"BTC","szDecimals":5,"maxLeverage":40},{"name":"kPEPE","szDecimals":0,"maxLeverage":10,"onlyIsolated":true}]},[{"funding":"0.0000125","openInterest":"1000","prevDayPx":"90000","dayNtlVlm":"500000000","oraclePx":"95010","markPx":"95000"},{"funding":"0.00002","openInterest":"200000","prevDayPx":"0.02","dayNtlVlm":"12000000","oraclePx":"0.021","markPx":"0.021"}]]`), nil
				case "spotMetaAndAssetCtxs":
					spotHits.Add(1)
					return jsonResponse(200, `[{"tokens":[{"name":"USDC","szDecimals":2,"index":0},{"name":"HYPE","szDecimals":2,"index":1}],"universe":[{"name":"@107","tokens":[1,0],"index":107}]},[{"prevDayPx":"20.0","dayNtlVlm":"80000000","markPx":"25.0"}]]`), nil
				case "candleSnapshot":
					if req.Req.Coin != "@107" && req.Req.Coin != "kPEPE" {
						return jsonResponse(400, "unexpected coin "+req.Req.Coin), nil
					}
					return jsonResponse(200, `[{"t":1760000000000,"o":"10","h":"12","l":"9","c":"11","v":"100","n":5}]`), nil
				}
			}
			return jsonResponse(404, "not found"), nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	items, err := svc.ListInstruments(t.Context(), VenueHyperliquid)
	if err != nil || len(items) != 3 {
		t.Fatalf("expected 3 HL instruments (2 perp + 1 spot), got %d err=%v", len(items), err)
	}
	var btcFound, pepeFound, hypeFound bool
	for _, it := range items {
		switch it.Symbol {
		case "BTC":
			btcFound = it.OpenInterestUSD == 95_000_000 && !it.IsSpot && it.CoinID == "BTC"
		case "kPEPE":
			pepeFound = it.CoinID == "kPEPE" && it.OnlyIsolated && !it.IsSpot
		case "HYPE/USDC":
			hypeFound = it.IsSpot && it.CoinID == "@107" && it.AssetIndex == 10107 && it.Change24hPct == 25.0
		}
	}
	if !btcFound || !pepeFound || !hypeFound {
		t.Fatalf("catalog fields mismatch: %+v", items)
	}

	if gotCoin := svc.resolveHyperliquidCoinForVenue(t.Context(), VenueHyperliquid, "kpepe"); gotCoin != "kPEPE" {
		t.Fatalf("expected kpepe -> kPEPE, got %q", gotCoin)
	}
	if _, err := svc.GetCandles(t.Context(), VenueHyperliquid, "HYPE/USDC", "1h", TransformOptions{Style: StyleStandard}, 10); err != nil {
		t.Fatalf("spot candle lookup by HYPE/USDC failed: %v", err)
	}
	if perpHits.Load() != 1 || spotHits.Load() != 1 {
		t.Fatalf("expected cached HL catalog (1 perp + 1 spot hit), got perp=%d spot=%d", perpHits.Load(), spotHits.Load())
	}
}

func TestSolanaPoolsCacheRateLimitMcapAndProviders(t *testing.T) {
	var (
		mu         sync.Mutex
		now        = time.Unix(1760003600, 0).UTC()
		geckoCalls atomic.Int32
		return429  atomic.Bool
		useBirdeye atomic.Bool
	)
	mint := "MintTest11111111111111111111111111111111111"
	deepPool := "DeepPool11111111111111111111111111111111111"
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { mu.Lock(); defer mu.Unlock(); return now },
		ProviderKeyFunc: func(id string) (string, bool) {
			if id == "birdeye" && useBirdeye.Load() {
				return "birdeye-secret-test-key", true
			}
			return "", false
		},
		SolanaSupplyFunc: func(ctx context.Context, m string) (float64, float64, bool) {
			if m == mint {
				return 1_000_000, 2_000_000, true
			}
			return 0, 0, false
		},
		HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Hostname() {
			case "api.dexscreener.com":
				// First pair has lower liquidity AND our mint is quoteToken in DeepPool!
				return jsonResponse(200, `{"pairs":[
					{"chainId":"solana","dexId":"orca","pairAddress":"ShallowPool1111111111111111111111111111111","baseToken":{"address":"`+mint+`","symbol":"TKN"},"quoteToken":{"address":"USDC","symbol":"USDC"},"liquidity":{"usd":50000},"volume":{"h24":10000}},
					{"chainId":"solana","dexId":"raydium","pairAddress":"`+deepPool+`","baseToken":{"address":"USDC","symbol":"USDC"},"quoteToken":{"address":"`+mint+`","symbol":"TKN"},"liquidity":{"usd":2500000},"volume":{"h24":900000}}
				]}`), nil
			case "api.geckoterminal.com":
				if return429.Load() {
					return &http.Response{
						StatusCode: 429,
						Header:     http.Header{"Retry-After": []string{"15"}},
						Body:       httptest.NewRecorder().Result().Body,
					}, nil
				}
				geckoCalls.Add(1)
				if r.URL.Query().Get("token") != "quote" {
					return jsonResponse(400, "expected token=quote for inverted pool"), nil
				}
				return jsonResponse(200, `{"data":{"attributes":{"ohlcv_list":[[1759989600,1.2,1.4,1.1,1.3,80],[1759993200,1.5,1.8,1.4,1.7,100],[1760000400,1.7,2.1,1.6,2.0,250]]}}}`), nil
			case "public-api.birdeye.so":
				if r.Header.Get("X-API-KEY") != "birdeye-secret-test-key" {
					return jsonResponse(401, "unauthorized"), nil
				}
				return jsonResponse(200, `{"success":true,"data":{"items":[{"unixTime":1760007600,"o":2.0,"h":2.2,"l":1.9,"c":2.15,"v":500}]}}`), nil
			default:
				return jsonResponse(404, "unexpected host "+r.URL.Hostname()), nil
			}
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// 1. Pools sorted deepest liquidity first, tokenSide="quote" preserved.
	pools, err := svc.ListSolanaPools(t.Context(), mint)
	if err != nil || len(pools) != 2 || pools[0].Address != deepPool || pools[0].TokenSide != "quote" {
		t.Fatalf("unexpected pool sorting/side: %+v err=%v", pools, err)
	}

	// 2. Price candles hit GeckoTerminal once; 2nd call inside 20s TTL hits 0 upstream calls.
	s1, err := svc.GetCandlesWithOptions(t.Context(), CandleQuery{Venue: VenueSolana, Symbol: mint, Interval: "1h", Limit: 10})
	if err != nil || len(s1.Candles) != 3 || s1.Pool != deepPool || s1.Candles[2].Close != 2.0 {
		t.Fatalf("unexpected Solana price series: %+v err=%v", s1, err)
	}
	s2, err := svc.GetCandlesWithOptions(t.Context(), CandleQuery{Venue: VenueSolana, Symbol: mint, Interval: "1h", Limit: 10})
	if err != nil || len(s2.Candles) != 3 || s2.Provider != s1.Provider || s2.Source != s1.Source || geckoCalls.Load() != 1 {
		t.Fatalf("expected RAM cache hit (1 gecko call), got calls=%d err=%v", geckoCalls.Load(), err)
	}

	// 3. MCap mode multiplies OHLC by supply WITHOUT mutating cached USD price bars!
	mc, err := svc.GetCandlesWithOptions(t.Context(), CandleQuery{Venue: VenueSolana, Symbol: mint, Interval: "1h", Mode: "mcap", Limit: 10})
	if err != nil || mc.Mode != "mcap" || mc.Candles[2].Close != 2_000_000 {
		t.Fatalf("expected MCap scaled close=2000000, got %+v err=%v", mc, err)
	}
	sAfterMc, _ := svc.GetCandlesWithOptions(t.Context(), CandleQuery{Venue: VenueSolana, Symbol: mint, Interval: "1h", Mode: "price", Limit: 10})
	if sAfterMc.Candles[2].Close != 2.0 {
		t.Fatalf("raw USD cache mutated by MCap read: %+v", sAfterMc.Candles[2])
	}

	// 4. Historical page covered in SQLite hits 0 upstream calls even after advancing clock.
	mu.Lock()
	now = now.Add(30 * time.Second)
	mu.Unlock()
	hist, err := svc.GetCandlesWithOptions(t.Context(), CandleQuery{Venue: VenueSolana, Symbol: mint, Interval: "1h", FromSec: 1759989600, ToSec: 1759993200, Limit: 2})
	if err != nil || hist.Source != "sqlite-cache" || geckoCalls.Load() != 1 {
		t.Fatalf("expected SQLite cache hit for historical window, source=%s calls=%d err=%v", hist.Source, geckoCalls.Load(), err)
	}

	// 5. 429 cooldown serves cached SQLite bars cleanly with RateLimited=true.
	return429.Store(true)
	mu.Lock()
	now = now.Add(2 * time.Hour)
	mu.Unlock()
	rlSeries, err := svc.GetCandlesWithOptions(t.Context(), CandleQuery{Venue: VenueSolana, Symbol: mint, Interval: "1h", Limit: 10})
	if err != nil || !rlSeries.RateLimited || len(rlSeries.Candles) == 0 {
		t.Fatalf("expected 429 SQLite fallback with RateLimited=true, got %+v err=%v", rlSeries, err)
	}

	// 6. Configured BYOK Birdeye provider overrides GeckoTerminal cleanly.
	useBirdeye.Store(true)
	beSeries, err := svc.GetCandlesWithOptions(t.Context(), CandleQuery{Venue: VenueSolana, Symbol: mint, Interval: "1h", Provider: "birdeye", Limit: 10})
	if err != nil || beSeries.Provider != "birdeye" || len(beSeries.Candles) != 1 || beSeries.Candles[len(beSeries.Candles)-1].Close != 2.15 {
		t.Fatalf("expected Birdeye BYOK bar 2.15, got %+v err=%v", beSeries, err)
	}
}

func TestSolanaResampleCoinGeckoProMobulaAndLazyPriceFeed(t *testing.T) {
	// Resample 1m -> 3m.
	in := []Candle{
		{Time: 180, Open: 10, High: 12, Low: 9, Close: 11, Volume: 5},
		{Time: 240, Open: 11, High: 15, Low: 10, Close: 14, Volume: 7},
		{Time: 300, Open: 14, High: 16, Low: 13, Close: 15, Volume: 8},
	}
	res3 := resampleCandles(in, 180)
	if len(res3) != 1 || res3[0].Open != 10 || res3[0].High != 16 || res3[0].Low != 9 || res3[0].Close != 15 || res3[0].Volume != 20 {
		t.Fatalf("resample 3m failed: %+v", res3)
	}

	// Parsers for Mobula.
	mobBars, err := ParseMobulaOHLCV([]byte(`{"data":[{"open":1.1,"high":1.3,"low":1.0,"close":1.2,"volume":50,"time":1760000000000}]}`))
	if err != nil || len(mobBars) != 1 || mobBars[0].Time != 1760000000 {
		t.Fatalf("ParseMobulaOHLCV failed: %+v err=%v", mobBars, err)
	}

	// Lazy Solana price feed in FeedHub: starts only on Acquire, emits "candle", preserves Trades=0, stops on release.
	var priceCalls atomic.Int32
	svc, err := NewService(Config{
		DataDir:            t.TempDir(),
		FixtureMode:        false,
		FeedIdleGrace:      30 * time.Millisecond,
		SolanaPollInterval: 20 * time.Millisecond,
		Now:                func() time.Time { return time.Unix(1760003600, 0).UTC() },
		SolanaPriceFunc: func(ctx context.Context, mint string) (float64, bool) {
			priceCalls.Add(1)
			return 212.5, true
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if svc.ActiveFeedConnections() != 0 || priceCalls.Load() != 0 {
		t.Fatal("expected zero Solana polling before Acquire")
	}
	mint := "So11111111111111111111111111111111111111112"
	ch, unsub := svc.Subscribe(Filter{Type: "candle", Venue: VenueSolana, Symbol: mint, Interval: "1m"})
	defer unsub()

	rel := svc.AcquireFeed(VenueSolana, mint)
	select {
	case evt := <-ch:
		c, ok := evt.Payload.(Candle)
		if !ok || c.Close != 212.5 || c.Trades != 0 {
			t.Fatalf("unexpected Solana candle payload: %+v", evt.Payload)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("timed out waiting for lazy Solana candle event")
	}
	if svc.bus.HasSubscribers(Event{Type: "footprint", Venue: VenueSolana, Symbol: mint, Interval: "1m"}) {
		t.Fatal("footprint subscribers must stay false for price ticks")
	}
	rel()
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) && svc.ActiveFeedConnections() > 0 {
		time.Sleep(15 * time.Millisecond)
	}
	if svc.ActiveFeedConnections() != 0 {
		t.Fatalf("expected Solana feed loop to stop after idleGrace, got %d active", svc.ActiveFeedConnections())
	}
}
