package worldintel

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func httpResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewBufferString(body)),
	}
}

func TestValidateSourceEndpointSSRF(t *testing.T) {
	t.Parallel()

	bad := []SourceInput{
		{ID: "bad-priv", Name: "Priv", Kind: KindRSS, Endpoint: "https://10.0.0.1/feed.xml", Category: CategoryMacro, Region: RegionNA},
		{ID: "bad-cgnat", Name: "CGNAT", Kind: KindRSS, Endpoint: "https://100.64.1.2/feed.xml", Category: CategoryMacro, Region: RegionNA},
		{ID: "bad-loop", Name: "Loop", Kind: KindRSS, Endpoint: "http://127.0.0.1:8080/feed.xml", Category: CategoryMacro, Region: RegionNA, AllowLocalhost: true},
		{ID: "bad-cred", Name: "Cred", Kind: KindRSS, Endpoint: "https://user:pass@example.com/feed.xml", Category: CategoryMacro, Region: RegionNA},
		{ID: "bad-http-sidecar", Name: "RemoteHTTP", Kind: KindSidecar, Endpoint: "http://example.com/api/events", Category: CategorySidecar, Region: RegionGlobal, AllowLocalhost: true},
		{ID: "bad-local-off", Name: "LocalOff", Kind: KindSidecar, Endpoint: "http://127.0.0.1:3000/api/events", Category: CategorySidecar, Region: RegionGlobal, AllowLocalhost: false},
	}
	for _, in := range bad {
		if _, err := ValidateSourceInput(in); err == nil {
			t.Fatalf("expected SSRF/validation error for %+v", in)
		}
	}

	good := []SourceInput{
		{ID: "good-rss", Name: "Good", Kind: KindRSS, Endpoint: "https://example.org/rss.xml?tag=macro", Category: CategoryMacro, Region: RegionEU},
		{ID: "good-sidecar", Name: "Sidecar", Kind: KindSidecar, Endpoint: "http://127.0.0.1:3000/api/events", Category: CategorySidecar, Region: RegionGlobal, AllowLocalhost: true},
	}
	for _, in := range good {
		if _, err := ValidateSourceInput(in); err != nil {
			t.Fatalf("unexpected error for %+v: %v", in, err)
		}
	}
}

func TestAllConnectorsAndParsers(t *testing.T) {
	t.Parallel()
	now := int64(1760000000)

	gdeltRaw := []byte(`{"articles":[{"url":"https://news.example.org/oil","title":"Urgent Brent crude surge near Strait of Hormuz","seendate":"20261124T010000Z","domain":"news.example.org","sourcecountry":"Oman"}]}`)
	gdeltEvents, err := ParseGDELTJSON(gdeltRaw, DefaultSources()[0], now)
	if err != nil || len(gdeltEvents) != 1 || gdeltEvents[0].Region != RegionMENA || !gdeltEvents[0].Untrusted {
		t.Fatalf("unexpected GDELT parse result: len=%d err=%v ev=%+v", len(gdeltEvents), err, gdeltEvents)
	}

	usgsRaw := []byte(`{"features":[{"id":"us7000abc","properties":{"mag":5.4,"place":"50 km E of Tokyo, Japan","title":"M 5.4 - Tokyo, Japan","time":1759999000000,"url":"https://earthquake.usgs.gov/earthquakes/eventpage/us7000abc"},"geometry":{"coordinates":[140.2,35.6,12.0]}}]}`)
	usgsEvents, err := ParseUSGSGeoJSON(usgsRaw, DefaultSources()[1], now)
	if err != nil || len(usgsEvents) != 1 || usgsEvents[0].Lat != 35.6 || usgsEvents[0].Category != CategorySeismic {
		t.Fatalf("unexpected USGS parse result: %+v err=%v", usgsEvents, err)
	}

	polyRaw := []byte(`[{"id":"p1","slug":"fed-cut-2027","question":"Will Fed cut rates 25bps in Washington?","outcomePrices":"[\"0.64\",\"0.36\"]","volume24hr":150000,"liquidity":"45000","oneDayPriceChange":0.05}]`)
	polyMkts, err := ParsePolymarketJSON(polyRaw, now)
	if err != nil || len(polyMkts) != 1 || polyMkts[0].YesProb != 0.64 || polyMkts[0].Venue != VenuePolymarket {
		t.Fatalf("unexpected Polymarket parse result: %+v err=%v", polyMkts, err)
	}

	kalshiRaw := []byte(`{"markets":[{"ticker":"KXFED-CUT","title":"Will Fed cut rates 25bps in Washington?","yes_bid":49,"yes_ask":51,"volume_24h":90000,"liquidity":20000}]}`)
	kalshiMkts, err := ParseKalshiJSON(kalshiRaw, now)
	if err != nil || len(kalshiMkts) != 1 || kalshiMkts[0].YesProb != 0.5 || kalshiMkts[0].Venue != VenueKalshi {
		t.Fatalf("unexpected Kalshi parse result: %+v err=%v", kalshiMkts, err)
	}

	arbs := FindPredictionArbitrage(append(polyMkts, kalshiMkts...))
	if len(arbs) != 1 || arbs[0].SpreadPct != 14 {
		t.Fatalf("expected 14%% arbitrage spread, got %+v", arbs)
	}

	rssRaw := []byte(`<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>Fed</title><item><title>Federal Reserve updates Bitcoin and Treasury collateral note</title><link>https://www.federalreserve.gov/press/2026.htm?src=rss</link><pubDate>Tue, 24 Nov 2026 01:00:00 GMT</pubDate></item></channel></rss>`)
	rssEvents, err := ParseRSSOrAtom(rssRaw, DefaultSources()[4], now)
	if err != nil || len(rssEvents) != 1 || len(rssEvents[0].Tickers) == 0 {
		t.Fatalf("unexpected RSS parse result: %+v err=%v", rssEvents, err)
	}

	// DTD/XXE directives must strictly fail.
	xxeRaw := []byte(`<?xml version="1.0"?><!DOCTYPE foo [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><rss version="2.0"><channel><item><title>&xxe;</title></item></channel></rss>`)
	if _, err := ParseRSSOrAtom(xxeRaw, DefaultSources()[4], now); err == nil {
		t.Fatalf("expected DTD/XXE XML rejection")
	}

	customSrc := SourceConfig{ID: "custom-json-test", Name: "Custom JSON Feed", Kind: KindSidecar, Category: CategoryMacro, Region: RegionGlobal}
	sidecarRaw := []byte(`{"events":[{"id":"sc1","title":"Beijing semiconductor tariff alert","summary":"NVDA impact","url":"https://example.com/sc1","region":"apac","lat":39.9,"lon":116.4,"publishedAt":1759990000,"tickers":["$SOL"]}]}`)
	sidecarEvents, err := ParseCustomJSONFeed(sidecarRaw, customSrc, now)
	if err != nil || len(sidecarEvents) != 1 || len(sidecarEvents[0].Tickers) != 2 {
		t.Fatalf("unexpected sidecar parse result: %+v err=%v", sidecarEvents, err)
	}
}

func TestServiceFixtureModeAndMockSyncAndBus(t *testing.T) {
	t.Parallel()
	fixedNow := time.Unix(1760000000, 0).UTC()

	// 1. FixtureMode: zero outbound HTTP calls, rich map + arbitrage + sources CRUD.
	called := false
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return fixedNow },
		HTTPTransport: rtFunc(func(r *http.Request) (*http.Response, error) {
			called = true
			return httpResp(500, "{}"), nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService fixture: %v", err)
	}
	defer func() { _ = svc.Close() }()

	summary, err := svc.GetMapSummary(context.Background(), "", 0, 0)
	if err != nil || len(summary.Events) < 5 || len(summary.Clusters) == 0 {
		t.Fatalf("unexpected map summary: len=%d clusters=%d err=%v", len(summary.Events), len(summary.Clusters), err)
	}
	preds, err := svc.ListPredictions(context.Background(), PredictionFilter{})
	if err != nil || len(preds.Markets) < 3 {
		t.Fatalf("unexpected predictions: %+v err=%v", preds, err)
	}
	for _, m := range preds.Markets {
		if m.Venue == VenueKalshi {
			t.Fatalf("expected retired Kalshi venue omitted from fixtures, got %+v", m)
		}
	}
	if called {
		t.Fatalf("FixtureMode must not dial network")
	}

	// Custom source save -> delete -> 404; built-in delete refused.
	if _, err := svc.DeleteSource(context.Background(), "gdelt-global"); err == nil {
		t.Fatalf("expected error deleting built-in source")
	}
	_, err = svc.SaveSource(context.Background(), SourceInput{
		ID:       "custom-feed",
		Name:     "Custom Feed",
		Kind:     KindRSS,
		Endpoint: "https://feed.intel.invalid/rss.xml",
		Category: CategoryCrypto,
		Region:   RegionGlobal,
	})
	if err != nil {
		t.Fatalf("SaveSource custom: %v", err)
	}
	syncRes, err := svc.Sync(context.Background(), "custom-feed")
	if err != nil || syncRes.SyncedSources != 1 || syncRes.EventCount != 1 {
		t.Fatalf("Sync custom-feed unexpected: %+v err=%v", syncRes, err)
	}
	deleted, err := svc.DeleteSource(context.Background(), "custom-feed")
	if err != nil || !deleted {
		t.Fatalf("DeleteSource custom failed: deleted=%v err=%v", deleted, err)
	}
	if _, err := svc.Sync(context.Background(), "missing-source"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing source sync, got %v", err)
	}

	// 2. Non-fixture mocked sync + Bus pub/sub.
	liveSvc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { return fixedNow },
		HTTPTransport: rtFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Host, "polymarket.com"):
				return httpResp(200, `[{"id":"p-live","slug":"btc-q4","question":"Will BTC break $200k?","outcomePrices":"[\"0.55\",\"0.45\"]","volume24hr":300000}]`), nil
			case strings.Contains(r.URL.Host, "gdeltproject.org"):
				return httpResp(200, `{"articles":[{"url":"https://example.com/btc-live","title":"Tokyo BTC ETF inflow milestone","seendate":"20261124T010000Z","domain":"example.com"}]}`), nil
			default:
				return httpResp(200, `{}`), nil
			}
		}),
	})
	if err != nil {
		t.Fatalf("NewService live mock: %v", err)
	}
	defer func() { _ = liveSvc.Close() }()

	ch, unsub := liveSvc.Subscribe(StreamFilter{Region: RegionAPAC})
	defer unsub()

	enabled := true
	gdeltSrc := DefaultSources()[0]
	if _, err := liveSvc.SaveSource(context.Background(), SourceInput{
		ID: gdeltSrc.ID, Name: gdeltSrc.Name, Kind: gdeltSrc.Kind, Endpoint: gdeltSrc.Endpoint, Category: gdeltSrc.Category, Region: gdeltSrc.Region, Enabled: &enabled,
	}); err != nil {
		t.Fatalf("enable gdelt-global: %v", err)
	}

	liveSync, err := liveSvc.Sync(context.Background(), "gdelt-global")
	if err != nil || liveSync.EventCount != 1 {
		t.Fatalf("live mock gdelt sync failed: %+v err=%v", liveSync, err)
	}
	select {
	case msg := <-ch:
		if msg.Event == nil || !msg.Event.Untrusted || msg.Event.Region != RegionAPAC {
			t.Fatalf("unexpected bus event: %+v", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for filtered WorldIntel bus event")
	}

	// Verify Kalshi 1-cent probability parsing, sidecar ms scaling, InferLocation word boundaries, and sync_complete event.
	kalshiOneCent, err := ParseKalshiJSON([]byte(`{"markets":[{"ticker":"KX-1C","title":"Tail risk","yes_bid":1,"yes_ask":1,"last_price":1}]}`), 1760000000)
	if err != nil || len(kalshiOneCent) != 1 || kalshiOneCent[0].YesProb != 0.01 {
		t.Fatalf("expected Kalshi 1c -> 0.01 prob, got %+v err=%v", kalshiOneCent, err)
	}
	customSrcMs := SourceConfig{ID: "custom-json-ms", Name: "Custom JSON Feed", Kind: KindSidecar, Category: CategoryMacro, Region: RegionGlobal}
	sidecarMs, err := ParseCustomJSONFeed([]byte(`{"events":[{"id":"ms1","title":"Indiana factory update and aspirant policy","publishedAt":1759990000000}]}`), customSrcMs, 1760000000)
	if err != nil || len(sidecarMs) != 1 || sidecarMs[0].PublishedAt != 1759990000 {
		t.Fatalf("expected sidecar ms scaling to 1759990000, got %+v err=%v", sidecarMs, err)
	}
	if reg, _, _, _ := InferLocation("Indiana per sec", RegionNA); reg != RegionNA {
		t.Fatalf("InferLocation false substring match on Indiana/sec -> %q, want %q", reg, RegionNA)
	}
	if reg, _, _, _ := InferLocation("SEC announces enforcement action", RegionGlobal); reg != RegionNA {
		t.Fatalf("InferLocation missed SEC word match -> %q, want %q", reg, RegionNA)
	}

	syncCh, unsubAll := liveSvc.Subscribe(StreamFilter{})
	defer unsubAll()
	if _, err := liveSvc.Sync(context.Background(), "gdelt-global"); err != nil {
		t.Fatalf("Sync #2: %v", err)
	}
	var seenComplete bool
	timeout := time.After(time.Second)
	for !seenComplete {
		select {
		case evt := <-syncCh:
			if evt.Type == "sync_complete" {
				seenComplete = true
			}
		case <-timeout:
			t.Fatal("timed out waiting for sync_complete bus event")
		}
	}
}

func TestWorldBankConflictAndSECForm4ParsersAndFreshnessSLO(t *testing.T) {
	t.Parallel()
	now := int64(1760000000)

	findDefault := func(id string) SourceConfig {
		for _, s := range DefaultSources() {
			if s.ID == id {
				return s
			}
		}
		t.Fatalf("default source %q not found", id)
		return SourceConfig{}
	}

	wbRaw := []byte(`[{"page":1},[{"indicator":{"id":"FP.CPI.TOTL.ZG","value":"Inflation CPI"},"country":{"id":"US","value":"United States"},"countryiso3code":"USA","date":"2026","value":2.75}]]`)
	wbSrc := findDefault("worldbank-gdp")
	wbEvents, err := ParseWorldBankJSON(wbRaw, wbSrc, now)
	if err != nil || len(wbEvents) != 1 || wbEvents[0].Category != CategoryMacro || !wbEvents[0].Untrusted {
		t.Fatalf("ParseWorldBankJSON failed: %+v err=%v", wbEvents, err)
	}

	ucdpRaw := []byte(`{"Result":[{"id":1,"country":"Ukraine","region":"Europe","side_a":"SideA","side_b":"SideB","date_start":"2026-11-20","best":12,"latitude":48.5,"longitude":37.5,"where_description":"Donetsk"}]}`)
	acledRaw := []byte(`{"data":[{"event_id_cnty":"SYR1","event_date":"2026-11-21","event_type":"Armed clash","country":"Syria","region":"Middle East","location":"Aleppo","notes":"Shelling near highway","fatalities":"3","latitude":"36.2","longitude":"37.16"}]}`)
	confSrc := findDefault("ucdp-conflict")
	ucdpEvents, err := ParseConflictJSON(ucdpRaw, confSrc, now)
	if err != nil || len(ucdpEvents) != 1 || ucdpEvents[0].Urgency < 0.85 {
		t.Fatalf("ParseConflictJSON(UCDP) failed: %+v err=%v", ucdpEvents, err)
	}
	acledEvents, err := ParseConflictJSON(acledRaw, confSrc, now)
	if err != nil || len(acledEvents) != 1 || acledEvents[0].Category != CategoryConflict {
		t.Fatalf("ParseConflictJSON(ACLED) failed: %+v err=%v", acledEvents, err)
	}

	form4Raw := []byte(`<?xml version="1.0"?><ownershipDocument><issuer><issuerName>Coinbase Global</issuerName><issuerTradingSymbol>COIN</issuerTradingSymbol></issuer><reportingOwner><reportingOwnerId><rptOwnerName>Armstrong Brian</rptOwnerName></reportingOwnerId></reportingOwner><nonDerivativeTable><nonDerivativeTransaction><transactionDate><value>2026-11-20</value></transactionDate><transactionCoding><transactionCode>S</transactionCode></transactionCoding><transactionAmounts><transactionShares><value>2500</value></transactionShares><transactionPricePerShare><value>310</value></transactionPricePerShare></transactionAmounts></nonDerivativeTransaction></nonDerivativeTable></ownershipDocument>`)
	f4Src := findDefault("sec-form4-insiders")
	f4Events, err := ParseSECForm4Feed(form4Raw, f4Src, now)
	if err != nil || len(f4Events) != 1 || len(f4Events[0].Tickers) == 0 || f4Events[0].Tickers[0] != "COIN" {
		t.Fatalf("ParseSECForm4Feed failed: %+v err=%v", f4Events, err)
	}

	cur := time.Unix(now, 0)
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return cur }})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	wbEnabled := true
	if _, err := svc.SaveSource(context.Background(), SourceInput{
		ID: wbSrc.ID, Name: wbSrc.Name, Kind: wbSrc.Kind, Endpoint: wbSrc.Endpoint, Category: wbSrc.Category, Region: wbSrc.Region, Enabled: &wbEnabled,
	}); err != nil {
		t.Fatalf("enable worldbank-gdp: %v", err)
	}
	if _, err := svc.Sync(context.Background(), "worldbank-gdp"); err != nil {
		t.Fatalf("Sync worldbank-gdp: %v", err)
	}
	list1, err := svc.ListSources(context.Background())
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	var gotFresh, gotDisabled bool
	for _, item := range list1 {
		if item.ID == "worldbank-gdp" && item.FreshnessStatus == "fresh" {
			gotFresh = true
		}
		if item.ID == "sec-form4-insiders" && item.FreshnessStatus == "disabled" {
			gotDisabled = true
		}
	}
	if !gotFresh || !gotDisabled {
		t.Fatalf("expected fresh worldbank-gdp and disabled sec-form4-insiders, got %+v", list1)
	}
	cur = cur.Add(2 * time.Hour)
	list2, _ := svc.ListSources(context.Background())
	for _, item := range list2 {
		if item.ID == "worldbank-gdp" && item.FreshnessStatus != "stale" {
			t.Fatalf("expected stale SLO after 2h, got %q", item.FreshnessStatus)
		}
	}
}

func TestWave11BExpandedTickersCashtagsConflictUrgencyAndPredictionDeltas(t *testing.T) {
	t.Parallel()
	// 1. Expanded aliases + explicit $CASHTAG extraction (ignoring $100K / $USD stopwords).
	tickers := ExtractTickers("Hyperliquid $HYPE surges with $JUP, Satcoin WENSAT, MicroStrategy $MSTR and $CUSTOMX after $100K volume ($USD)")
	want := map[string]bool{"HYPE": true, "JUP": true, "WENSAT": true, "MSTR": true, "CUSTOMX": true}
	got := map[string]bool{}
	for _, tk := range tickers {
		got[tk] = true
	}
	for k := range want {
		if !got[k] {
			t.Fatalf("expected ticker %q in %v", k, tickers)
		}
	}
	if got["100K"] {
		t.Fatalf("unexpected numeric cashtag in %v", tickers)
	}

	// 2. ScoreEvent preserves fatality-weighted conflict urgency even if fallback scorer returns lower urgency.
	conflictEvt := IntelEvent{
		ID:       "ucdp-1",
		Category: CategoryConflict,
		Title:    "Routine border update",
		Urgency:  0.90,
	}
	scored := ScoreEvent(context.Background(), nil, conflictEvt)
	if scored.Urgency < 0.90 {
		t.Fatalf("expected pre-computed conflict urgency >= 0.90 to be preserved, got %v", scored.Urgency)
	}

	// 3. Kalshi previous_price computes immediate Change24h AND SQLite baseline_prob tracks multi-poll deltas.
	kalshiRaw := []byte(`{"markets":[{"ticker":"FED-2026","title":"Will Fed cut rates?","yes_bid":62,"yes_ask":66,"previous_price":58,"volume_24h":50000},{"ticker":"BTC-150K","title":"Bitcoin above 150k?","last_price":40,"volume_24h":90000}]}`)
	parsed, err := ParseKalshiJSON(kalshiRaw, 1700000000)
	if err != nil || len(parsed) != 2 {
		t.Fatalf("ParseKalshiJSON: len=%d err=%v", len(parsed), err)
	}
	if parsed[0].Change24h <= 0.05 || parsed[0].Change24h >= 0.07 {
		t.Fatalf("expected Kalshi previous_price delta ~0.06, got %v", parsed[0].Change24h)
	}

	st, err := openStore(t.TempDir())
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.close()
	if err := st.upsertPredictions(context.Background(), parsed); err != nil {
		t.Fatalf("upsertPredictions(1): %v", err)
	}
	// Second poll 1h later: BTC-150K rises from 0.40 -> 0.48 with no upstream change_24h.
	poll2 := []PredictionMarket{parsed[1]}
	poll2[0].YesProb = 0.48
	poll2[0].NoProb = 0.52
	poll2[0].Change24h = 0
	poll2[0].UpdatedAt = 1700003600
	if err := st.upsertPredictions(context.Background(), poll2); err != nil {
		t.Fatalf("upsertPredictions(2): %v", err)
	}
	listed, err := st.listPredictions(context.Background(), PredictionFilter{Venue: VenueKalshi, Limit: 10})
	if err != nil {
		t.Fatalf("listPredictions: %v", err)
	}
	var btcDelta float64
	for _, m := range listed {
		if m.Slug == "BTC-150K" {
			btcDelta = m.Change24h
		}
	}
	if btcDelta < 0.079 || btcDelta > 0.081 {
		t.Fatalf("expected SQLite baseline delta ~+0.08, got %v", btcDelta)
	}
}

func TestFasedCuratedNewsOptInParser(t *testing.T) {
	found := false
	for _, s := range DefaultSources() {
		if s.ID == "fased-curated-news" {
			found = true
			if s.Enabled {
				t.Fatal("fased-curated-news must default to disabled (opt-in)")
			}
			if s.Kind != KindFasedCloudNews {
				t.Fatalf("unexpected kind %q", s.Kind)
			}
		}
	}
	if !found {
		t.Fatal("missing built-in fased-curated-news source")
	}
	raw := []byte(`{"service":"fased-curated-news","count":1,"items":[{"id":"fed_123","source":"Federal Reserve","category":"central_bank","title":"FOMC holds benchmark rate steady","url":"https://www.federalreserve.gov/newsevents/pressreleases/monetary2026.htm","tickers":["FED","BTC"],"urgency":0.92,"sentiment":"neutral","publishedAt":1760000000}]}`)
	events, err := ParseFasedCloudNewsJSON(raw, SourceConfig{ID: "fased-curated-news", Name: "Fased Curated News", Region: RegionGlobal}, 1760000100)
	if err != nil || len(events) != 1 {
		t.Fatalf("ParseFasedCloudNewsJSON: len=%d err=%v", len(events), err)
	}
	if events[0].Category != CategoryPolicy || !events[0].Untrusted || events[0].Urgency < 0.9 {
		t.Fatalf("unexpected parsed event: %+v", events[0])
	}
}

func TestParseKalshiV2EventsDollarsAndMVEFilter(t *testing.T) {
	raw := []byte(`{
		"events": [
			{
				"event_ticker": "KXFED-27JAN",
				"title": "Fed January 2027 rate decision",
				"category": "Economics",
				"markets": [
					{
						"ticker": "KXFED-27JAN-HOLD",
						"title": "Will the Fed hold rates unchanged in Jan 2027?",
						"yes_bid_dollars": "0.3100",
						"yes_ask_dollars": "0.3300",
						"previous_price_dollars": "0.3000",
						"volume_24h_fp": "185400.50",
						"open_interest_fp": "512000.00",
						"close_time": "2027-01-28T04:59:00Z"
					},
					{
						"ticker": "KXMVECROSSCATEGORY-SKIP",
						"title": "Zero-vol sports parlay",
						"mve_collection_ticker": "KXMVECROSSCATEGORY-R",
						"yes_bid_dollars": "0.1000",
						"yes_ask_dollars": "0.9000",
						"volume_24h_fp": "0.00"
					}
				]
			}
		]
	}`)
	mkts, err := ParseKalshiJSON(raw, 1796900000)
	if err != nil {
		t.Fatalf("ParseKalshiJSON v2 events: %v", err)
	}
	if len(mkts) != 1 {
		t.Fatalf("expected 1 non-MVE Kalshi market, got %d: %+v", len(mkts), mkts)
	}
	m := mkts[0]
	if m.Venue != VenueKalshi || m.YesProb != 0.32 || m.Volume24h != 185400.5 || m.Liquidity != 512000 || m.Change24h != 0.02 {
		t.Fatalf("unexpected Kalshi v2 parsed market: %+v", m)
	}
}

func TestParseSEC8KISO88591AndBISRDF10(t *testing.T) {
	now := int64(1797015000)

	secRaw := []byte("<?xml version=\"1.0\" encoding=\"ISO-8859-1\" ?>\n" +
		"<feed xmlns=\"http://www.w3.org/2005/Atom\">\n" +
		"<title>Latest Filings</title>\n" +
		"<entry>\n" +
		"<title>8-K - ACME CORP (0001234567) (Filer)</title>\n" +
		"<link rel=\"alternate\" type=\"text/html\" href=\"https://www.sec.gov/Archives/edgar/data/1234567/index.htm\"/>\n" +
		"<summary type=\"html\">&lt;b&gt;Filed:&lt;/b&gt; 2026-12-11 Item 2.02 Results of Operations (ACME) caf\xe9</summary>\n" +
		"<updated>2026-12-11T13:20:00-05:00</updated>\n" +
		"<category scheme=\"https://www.sec.gov/\" label=\"form type\" term=\"8-K\"/>\n" +
		"<id>urn:tag:sec.gov,2008:accession-number=0001234567-26-000001</id>\n" +
		"</entry>\n" +
		"</feed>")
	secSrc := SourceConfig{
		ID:       "sec-8k-filings",
		Name:     "SEC EDGAR Form 8-K",
		Endpoint: "https://www.sec.gov/cgi-bin/browse-edgar?action=getcurrent&type=8-K&count=40&output=atom",
		Category: CategoryEquities,
		Region:   RegionNA,
	}
	secEvents, err := ParseSEC8KFeed(secRaw, secSrc, now)
	if err != nil {
		t.Fatalf("ParseSEC8KFeed ISO-8859-1 failed: %v", err)
	}
	if len(secEvents) != 1 {
		t.Fatalf("expected 1 SEC 8-K event, got %d", len(secEvents))
	}
	if secEvents[0].Catalyst != CatalystEarnings || secEvents[0].Urgency < 0.80 {
		t.Fatalf("unexpected SEC 8-K catalyst/urgency: %+v", secEvents[0])
	}

	bisRaw := []byte(`<?xml version="1.0" encoding="utf-8"?>
<rdf:RDF xmlns="http://purl.org/rss/1.0/" xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" xmlns:dc="http://purl.org/dc/elements/1.1/">
  <channel rdf:about="https://www.bis.org/doclist/cbspeeches.rss">
    <title>Central bankers' speeches</title>
  </channel>
  <item rdf:about="https://www.bis.org/speeches/20261211-innovation-payments">
    <title>Innovation in payments and finance</title>
    <link>https://www.bis.org/speeches/20261211-innovation-payments</link>
    <description>Speech by First Deputy Governor on central bank payment rails.</description>
    <dc:date>2026-12-11T00:00:00Z</dc:date>
  </item>
</rdf:RDF>`)
	bisSrc := SourceConfig{
		ID:       "bis-speeches",
		Name:     "BIS Central Bank Speeches",
		Endpoint: "https://www.bis.org/doclist/cbspeeches.rss",
		Category: CategoryMacro,
		Region:   RegionGlobal,
	}
	bisEvents, err := ParseRSSOrAtom(bisRaw, bisSrc, now)
	if err != nil {
		t.Fatalf("ParseRSSOrAtom RDF 1.0 failed: %v", err)
	}
	if len(bisEvents) != 1 {
		t.Fatalf("expected 1 BIS RDF event, got %d", len(bisEvents))
	}
	if bisEvents[0].Title != "Innovation in payments and finance" || bisEvents[0].URL != "https://www.bis.org/speeches/20261211-innovation-payments" {
		t.Fatalf("unexpected BIS RDF event: %+v", bisEvents[0])
	}
}

func TestSelfHealingAdaptiveBackoffAndRetrySource(t *testing.T) {
	t.Parallel()
	now := time.Unix(1797020000, 0).UTC()
	var failMode bool = true
	var calls int
	rssBody := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>Test</title><item><title>Bitcoin rallies on ETF inflows</title><link>https://example.com/btc</link></item></channel></rss>`

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { return now },
		HTTPTransport: rtFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if failMode {
				return httpResp(429, "rate limited"), nil
			}
			return httpResp(200, rssBody), nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if _, err := svc.ToggleSourceEnabled(context.Background(), "coindesk-rss", true); err != nil {
		t.Fatalf("enable coindesk-rss: %v", err)
	}

	// Failure 1 -> cooldown (self-healing, NOT hard error)
	_, _ = svc.Sync(context.Background(), "coindesk-rss")
	sources, err := svc.ListSources(context.Background())
	if err != nil {
		t.Fatalf("ListSources #1: %v", err)
	}
	var src SourceConfig
	for _, s := range sources {
		if s.ID == "coindesk-rss" {
			src = s
		}
	}
	if src.HealthState != "cooldown" || src.ConsecutiveFailures != 1 || src.NextRetryAt <= now.Unix() {
		t.Fatalf("expected cooldown on transient 429 #1, got state=%q fails=%d next=%d", src.HealthState, src.ConsecutiveFailures, src.NextRetryAt)
	}

	// SyncDue respects NextRetryAt backoff and does NOT hammer the 429 host.
	callsBefore := calls
	_, _ = svc.SyncDue(context.Background())
	if calls != callsBefore {
		t.Fatalf("SyncDue hammered cooling-down source: calls %d -> %d", callsBefore, calls)
	}

	// Failure 2 & 3 -> escalates to hard "error" at >= 3 consecutive failures.
	now = now.Add(2 * time.Hour)
	_, _ = svc.Sync(context.Background(), "coindesk-rss")
	now = now.Add(2 * time.Hour)
	_, _ = svc.Sync(context.Background(), "coindesk-rss")
	sources, _ = svc.ListSources(context.Background())
	for _, s := range sources {
		if s.ID == "coindesk-rss" {
			src = s
		}
	}
	if src.HealthState != "error" || src.ConsecutiveFailures < 3 {
		t.Fatalf("expected error after 3 consecutive 429s, got state=%q fails=%d", src.HealthState, src.ConsecutiveFailures)
	}

	// Manual RetrySource resets breaker + backoff and self-heals to "healthy".
	failMode = false
	recovered, _, rErr := svc.RetrySource(context.Background(), "coindesk-rss")
	if rErr != nil {
		t.Fatalf("RetrySource: %v", rErr)
	}
	if recovered.HealthState != "healthy" || recovered.ConsecutiveFailures != 0 || recovered.LastError != "" || recovered.NextRetryAt != 0 {
		t.Fatalf("expected healthy recovery after RetrySource, got %+v", recovered)
	}
}
