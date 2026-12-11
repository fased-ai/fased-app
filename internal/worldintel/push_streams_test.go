package worldintel

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPushStreamFrameParsers(t *testing.T) {
	t.Parallel()
	nowMs := time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC).UnixMilli()

	// 1. Tree of Alpha breaking crypto frame + heartbeat ignore.
	toaSrc := SourceConfig{ID: "treeofalpha-ws", Name: "Tree of Alpha", Kind: KindTreeOfAlphaWS, Category: CategoryCrypto}
	if evs, err := ParseTreeOfAlphaFrame([]byte(`{"ping":true}`), toaSrc, nowMs); err != nil || len(evs) != 0 {
		t.Fatalf("expected heartbeat frame ignored, got len=%d err=%v", len(evs), err)
	}
	toaEvs, err := ParseTreeOfAlphaFrame([]byte(`{"_id":"toa1","title":"<script>x</script>Binance will list HYPE perpetual contract","coin":"HYPE","symbols":["HYPE_USDT"],"source":"Binance","url":"https://www.binance.com/en/support/announcement/1","time":1765386000000}`), toaSrc, nowMs)
	if err != nil || len(toaEvs) != 1 || toaEvs[0].Lane != LaneFast || toaEvs[0].Catalyst != CatalystListing || !containsString(toaEvs[0].Tickers, "HYPE") || strings.Contains(toaEvs[0].Title, "<script>") {
		t.Fatalf("ParseTreeOfAlphaFrame unexpected: %+v err=%v", toaEvs, err)
	}

	// 2. Alpaca News WS array (skips auth/subscription frames, keeps "n").
	alpSrc := SourceConfig{ID: "alpaca-ws", Name: "Alpaca Benzinga", Kind: KindAlpacaNewsWS, Category: CategoryEquities}
	alpRaw := []byte(`[
		{"T":"success","msg":"authenticated"},
		{"T":"n","id":5001,"headline":"NVIDIA raises Q4 revenue guidance above Street estimates","summary":"Data center demand surges","source":"Benzinga","url":"https://www.benzinga.com/news/nvda","symbols":["NVDA"],"created_at":"2026-12-10T16:59:58Z"}
	]`)
	alpEvs, err := ParseAlpacaNewsFrame(alpRaw, alpSrc, nowMs)
	if err != nil || len(alpEvs) != 1 || alpEvs[0].Lane != LaneFast || alpEvs[0].Catalyst != CatalystEarnings || !containsString(alpEvs[0].Tickers, "NVDA") {
		t.Fatalf("ParseAlpacaNewsFrame unexpected: %+v err=%v", alpEvs, err)
	}

	// 3. Bluesky Jetstream DID allowlist filtering (must fail closed when wantedDIDs is empty/nil).
	bskySrc := SourceConfig{ID: "bluesky-jetstream", Name: "Bluesky", Kind: KindBlueskyJetstream, Category: CategoryMacro}
	if emptyEvs, err := ParseBlueskyJetstreamFrame([]byte(`{"did":"did:plc:randomuser","kind":"commit","commit":{"operation":"create","collection":"app.bsky.feed.post","rkey":"0","record":{"text":"random unfiltered firehose post"}}}`), bskySrc, nil, nowMs); err != nil || len(emptyEvs) != 0 {
		t.Fatalf("expected nil wantedDIDs to fail closed, got %+v err=%v", emptyEvs, err)
	}
	if gotDIDs := ExtractBlueskyWantedDIDs("wss://jetstream2.us-east.bsky.network/subscribe?wantedCollections=app.bsky.feed.post&wantedDids=did:plc:abc,did:plc:def"); !gotDIDs["did:plc:abc"] || !gotDIDs["did:plc:def"] || len(gotDIDs) != 2 {
		t.Fatalf("ExtractBlueskyWantedDIDs unexpected: %+v", gotDIDs)
	}
	if gotEmpty := ExtractBlueskyWantedDIDs("wss://jetstream2.us-east.bsky.network/subscribe?wantedCollections=app.bsky.feed.post"); len(gotEmpty) != 0 {
		t.Fatalf("expected empty wantedDids for unfiltered endpoint, got %+v", gotEmpty)
	}
	wanted := map[string]bool{"did:plc:nicktimiraos": true}
	ignored, err := ParseBlueskyJetstreamFrame([]byte(`{"did":"did:plc:randomuser","kind":"commit","commit":{"operation":"create","collection":"app.bsky.feed.post","rkey":"1","record":{"text":"hello"}}}`), bskySrc, wanted, nowMs)
	if err != nil || len(ignored) != 0 {
		t.Fatalf("expected non-allowlisted DID to be filtered, got %+v err=%v", ignored, err)
	}
	kept, err := ParseBlueskyJetstreamFrame([]byte(`{"did":"did:plc:nicktimiraos","time_us":1765385990000000,"kind":"commit","commit":{"operation":"create","collection":"app.bsky.feed.post","rkey":"abc123","record":{"text":"Fed officials signal 25 bps rate cut likely at December FOMC","createdAt":"2026-12-10T16:59:50Z"}}}`), bskySrc, wanted, nowMs)
	if err != nil || len(kept) != 1 || kept[0].Lane != LaneFast || kept[0].Catalyst != CatalystCentralBank {
		t.Fatalf("ParseBlueskyJetstreamFrame unexpected: %+v err=%v", kept, err)
	}
}

func TestOddsVelocityTrackerAndCentralBankBurst(t *testing.T) {
	t.Parallel()

	// 1. Central bank ±2m burst polling schedule.
	releaseTs := time.Date(2026, 12, 10, 19, 0, 0, 0, time.UTC)
	if got := NextCentralBankPollInterval(releaseTs.Add(-90*time.Second), []int64{releaseTs.Unix()}); got != defaultBurstInterval {
		t.Fatalf("expected 3s burst inside -2m window, got %s", got)
	}
	if got := NextCentralBankPollInterval(releaseTs.Add(2*time.Minute), []int64{releaseTs.Unix()}); got != defaultBurstInterval {
		t.Fatalf("expected 3s burst at +2m boundary, got %s", got)
	}
	if got := NextCentralBankPollInterval(releaseTs.Add(10*time.Minute), []int64{releaseTs.Unix()}); got != defaultBaselineInterval {
		t.Fatalf("expected 5m baseline outside ±2m window, got %s", got)
	}

	// 2. OddsVelocityTracker triggers on >= 10% move in 15m and enforces cooldown.
	tracker := NewOddsVelocityTracker(15*time.Minute, 0.10)
	t0 := releaseTs.UnixMilli()
	m := PredictionMarket{ID: "poly-fomc", Venue: VenuePolymarket, Question: "Will Fed cut 25bps?", YesProb: 0.45, Volume24h: 1_200_000, Tickers: []string{"DXY"}}
	if _, ok := tracker.Observe(m, t0); ok {
		t.Fatal("first observation should not trigger shift")
	}
	m.YesProb = 0.50 // +5% < 10%
	if _, ok := tracker.Observe(m, t0+60_000); ok {
		t.Fatal("5% move should not trigger 10% threshold")
	}
	m.YesProb = 0.62 // +17% vs baseline 0.45
	shiftEv, ok := tracker.Observe(m, t0+120_000)
	if !ok || shiftEv == nil || shiftEv.Lane != LaneFast || shiftEv.Sentiment != "bullish" {
		t.Fatalf("expected fast-lane bullish odds shift event, got ok=%v ev=%+v", ok, shiftEv)
	}
	// Cooldown suppresses immediate duplicate fire.
	m.YesProb = 0.78
	if _, ok := tracker.Observe(m, t0+180_000); ok {
		t.Fatal("expected cooldown to suppress duplicate odds-shift alert within window")
	}

	// 3. End-to-end Service.Sync Polymarket odds velocity emits fast-lane event + story.
	var pollIdx atomic.Int32
	var clockMu sync.Mutex
	cur := releaseTs
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return cur
		},
		HTTPTransport: rtFunc(func(r *http.Request) (*http.Response, error) {
			if pollIdx.Add(1) == 1 {
				return httpResp(200, `[{"id":"p-shift","slug":"fed-cut","question":"Will Fed cut rates 25bps?","outcomePrices":"[\"0.40\",\"0.60\"]","volume24hr":900000}]`), nil
			}
			return httpResp(200, `[{"id":"p-shift","slug":"fed-cut","question":"Will Fed cut rates 25bps?","outcomePrices":"[\"0.58\",\"0.42\"]","volume24hr":950000}]`), nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	en := true
	polySrc := DefaultSources()[2]
	if _, err := svc.SaveSource(context.Background(), SourceInput{
		ID: polySrc.ID, Name: polySrc.Name, Kind: polySrc.Kind, Endpoint: polySrc.Endpoint, Category: polySrc.Category, Region: polySrc.Region, Enabled: &en,
	}); err != nil {
		t.Fatalf("enable polymarket-top: %v", err)
	}

	res1, err := svc.Sync(context.Background(), polySrc.ID)
	if err != nil || res1.PredictionCount != 1 || res1.EventCount != 0 {
		t.Fatalf("poll #1 unexpected: %+v err=%v", res1, err)
	}
	clockMu.Lock()
	cur = cur.Add(2 * time.Minute)
	clockMu.Unlock()
	res2, err := svc.Sync(context.Background(), polySrc.ID)
	if err != nil || res2.PredictionCount != 1 || res2.EventCount != 1 {
		t.Fatalf("poll #2 expected 1 synthetic odds-shift event, got %+v err=%v", res2, err)
	}
}

type mockPushReader struct {
	mu     sync.Mutex
	frames [][]byte
	idx    int
	closed bool
}

func (m *mockPushReader) ReadFrame(ctx context.Context) ([]byte, error) {
	m.mu.Lock()
	if m.closed || m.idx >= len(m.frames) {
		m.mu.Unlock()
		return nil, io.EOF
	}
	f := m.frames[m.idx]
	m.idx++
	m.mu.Unlock()
	return f, nil
}

func (m *mockPushReader) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return nil
}

func TestPushEngineLifecycleReconnectAndRace(t *testing.T) {
	t.Parallel()
	fixedNow := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	fastCh, unsub := svc.Subscribe(StreamFilter{Lane: LaneFast})
	defer unsub()

	var dialCount atomic.Int32
	dialer := func(ctx context.Context, src SourceConfig) (PushFrameReader, error) {
		n := dialCount.Add(1)
		if n == 1 {
			return &mockPushReader{frames: [][]byte{
				[]byte(`{"_id":"f1","title":"Coinbase will list SOL ecosystem token JUP","coin":"JUP","source":"Coinbase","url":"https://www.coinbase.com/blog/jup","time":1765389600000}`),
			}}, nil
		}
		// Block until context cancellation after first reconnect so Stop() cleanly exits.
		<-ctx.Done()
		return nil, ctx.Err()
	}

	eng := svc.NewPushEngine(dialer, nil)
	src := SourceConfig{
		ID:             "treeofalpha-ws",
		Name:           "Tree of Alpha WS",
		Kind:           KindTreeOfAlphaWS,
		Endpoint:       "wss://news.treeofalpha.com/ws",
		Category:       CategoryCrypto,
		Lane:           LaneFast,
		Tier:           TierWire,
		PropagandaRisk: RiskLow,
		Enabled:        true,
		BuiltIn:        true,
	}
	if err := eng.Start(context.Background(), []SourceConfig{src}); err != nil {
		t.Fatalf("PushEngine.Start: %v", err)
	}
	defer eng.Stop()

	select {
	case msg := <-fastCh:
		if msg.Lane != LaneFast || msg.Event == nil || msg.Story == nil || !containsString(msg.Event.Tickers, "JUP") {
			t.Fatalf("unexpected fast-lane stream event: %+v", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for fast-lane PushEngine bus event")
	}

	stories, err := svc.ListStories(context.Background(), StoryFilter{Lane: LaneFast})
	if err != nil || len(stories) != 1 || stories[0].Catalyst != CatalystListing {
		t.Fatalf("expected 1 fast-lane listing story in hot ring, got %+v err=%v", stories, err)
	}

	eng.Stop()
	if dialCount.Load() < 1 {
		t.Fatalf("expected at least 1 dial attempt, got %d", dialCount.Load())
	}
}

func TestPolymarketCLOBWSFrameParsingAndLiveOddsShiftWakeup(t *testing.T) {
	t.Parallel()
	// 1. Verify all 3 official Polymarket CLOB WS frame shapes + heartbeat ignore.
	if up, err := ParsePolymarketCLOBWSFrame([]byte(`PONG`)); err != nil || len(up) != 0 {
		t.Fatalf("expected heartbeat PONG ignored, got up=%+v err=%v", up, err)
	}
	up1, err := ParsePolymarketCLOBWSFrame([]byte(`{"event_type":"last_trade_price","asset_id":"tok_yes_1","price":"0.63"}`))
	if err != nil || len(up1) != 1 || up1[0].AssetID != "tok_yes_1" || up1[0].Price != 0.63 {
		t.Fatalf("last_trade_price parse failed: %+v err=%v", up1, err)
	}
	up2, err := ParsePolymarketCLOBWSFrame([]byte(`{"event_type":"price_change","price_changes":[{"asset_id":"tok_yes_1","best_bid":"0.64","best_ask":"0.66","price":"0.65"}]}`))
	if err != nil || len(up2) != 1 || up2[0].Price != 0.65 {
		t.Fatalf("price_change parse failed: %+v err=%v", up2, err)
	}
	up3, err := ParsePolymarketCLOBWSFrame([]byte(`[{"event_type":"book","asset_id":"tok_yes_1","bids":[{"price":"0.70"}],"asks":[{"price":"0.74"}]}]`))
	if err != nil || len(up3) != 1 || up3[0].Price != 0.72 {
		t.Fatalf("book midpoint parse failed: %+v err=%v", up3, err)
	}

	// 2. End-to-end PushEngine with KindPolymarketWS updates SQLite odds & publishes fast-lane odds_shift on bus!
	fixedNow := time.Date(2026, 12, 10, 19, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// Seed a Polymarket market with clobTokenIds via ParsePolymarketJSON.
	rawGamma := []byte(`[{"id":"m-ws-1","slug":"fed-live","question":"Will Fed cut 25bps?","outcomePrices":"[\"0.40\",\"0.60\"]","clobTokenIds":"[\"tok_yes_1\",\"tok_no_1\"]","volume24hr":1500000}]`)
	if _, nPred, err := svc.ingestPayloadAt(context.Background(), SourceConfig{ID: "polymarket-top", Kind: KindPolymarket}, rawGamma, fixedNow.Unix(), fixedNow.UnixMilli()); err != nil || nPred != 1 {
		t.Fatalf("seed gamma market failed: nPred=%d err=%v", nPred, err)
	}
	toks := svc.ActivePolymarketTokenIDs(context.Background(), 10)
	if len(toks) != 1 || toks[0] != "tok_yes_1" {
		t.Fatalf("expected ActivePolymarketTokenIDs=[tok_yes_1], got %+v", toks)
	}

	shiftCh, unsub := svc.Subscribe(StreamFilter{Lane: LaneFast})
	defer unsub()

	var dialN atomic.Int32
	dialer := func(ctx context.Context, src SourceConfig) (PushFrameReader, error) {
		if dialN.Add(1) == 1 {
			return &mockPushReader{frames: [][]byte{
				[]byte(`{"event_type":"last_trade_price","asset_id":"tok_yes_1","price":"0.56"}`),
			}}, nil
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}

	eng := svc.NewPushEngine(dialer, nil)
	wsSrc := SourceConfig{
		ID:       "polymarket-clob-ws",
		Name:     "Polymarket Live Odds WS",
		Kind:     KindPolymarketWS,
		Endpoint: "wss://ws-subscriptions-clob.polymarket.com/ws/market",
		Category: CategoryPrediction,
		Lane:     LaneFast,
		Enabled:  true,
		BuiltIn:  true,
	}
	if err := eng.Start(context.Background(), []SourceConfig{wsSrc}); err != nil {
		t.Fatalf("PushEngine.Start: %v", err)
	}
	defer eng.Stop()

	deadline := time.After(3 * time.Second)
	var sawShift bool
	for !sawShift {
		select {
		case msg := <-shiftCh:
			if msg.Type == "odds_shift" {
				if msg.Prediction == nil || msg.Prediction.YesProb != 0.56 {
					t.Fatalf("expected odds_shift with YesProb=0.56, got %+v", msg)
				}
				sawShift = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for Polymarket WS odds_shift event")
		}
	}

	eng.Stop()

	stories, err := svc.ListStories(context.Background(), StoryFilter{Lane: LaneFast, Category: CategoryPrediction})
	if err != nil || len(stories) == 0 {
		t.Fatalf("expected fast-lane prediction odds-shift story persisted, got %+v err=%v", stories, err)
	}
	preds, err := svc.ListPredictions(context.Background(), PredictionFilter{Venue: VenuePolymarket, Limit: 5})
	if err != nil || len(preds.Markets) != 1 || preds.Markets[0].YesProb != 0.56 {
		t.Fatalf("expected SQLite prediction updated to 0.56, got %+v err=%v", preds, err)
	}
}
