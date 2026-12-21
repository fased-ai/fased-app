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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPushEngineSyncSourcesHotReload(t *testing.T) {
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: false})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	var dialed sync.Map
	dialer := func(ctx context.Context, src SourceConfig) (PushFrameReader, error) {
		dialed.Store(src.ID, true)
		return &blockingPushReader{}, nil
	}
	eng := svc.NewPushEngine(dialer, nil)
	defer eng.Stop()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	srcA := SourceConfig{ID: "treeofalpha-ws", Kind: KindTreeOfAlphaWS, Endpoint: "wss://news.treeofalpha.com/ws", Enabled: true}
	srcB := SourceConfig{ID: "bluesky-jetstream", Kind: KindBlueskyJetstream, Endpoint: "wss://jetstream2.us-east.bsky.network/subscribe", Enabled: false}
	eng.SyncSources(ctx, []SourceConfig{srcA, srcB})
	if eng.ActiveStreamCount() != 1 {
		t.Fatalf("expected 1 active WS stream, got %d", eng.ActiveStreamCount())
	}

	// Hot-enable srcB and disable srcA.
	srcA.Enabled = false
	srcB.Enabled = true
	eng.SyncSources(ctx, []SourceConfig{srcA, srcB})
	if eng.ActiveStreamCount() != 1 {
		t.Fatalf("expected 1 active WS stream after hot-swap, got %d", eng.ActiveStreamCount())
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := dialed.Load("bluesky-jetstream"); ok {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, ok := dialed.Load("bluesky-jetstream"); !ok {
		t.Fatalf("expected bluesky-jetstream dialer to be invoked on SyncSources")
	}

	// Disable all -> 0 active streams.
	srcB.Enabled = false
	eng.SyncSources(ctx, []SourceConfig{srcA, srcB})
	if eng.ActiveStreamCount() != 0 {
		t.Fatalf("expected 0 active WS streams after disabling all, got %d", eng.ActiveStreamCount())
	}
}

type blockingPushReader struct{}

func (b *blockingPushReader) ReadFrame(ctx context.Context) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (b *blockingPushReader) Close() error { return nil }

func TestSyncFastLaneBYOKAuthAndBurst(t *testing.T) {
	now := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	var sawToken, configured atomic.Bool
	var sawFedPoll atomic.Bool

	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "cryptopanic.com" && r.URL.Query().Get("auth_token") == "fixture-key" {
			sawToken.Store(true)
			body := `{"results":[{"id":101,"title":"Bitcoin ETF reports inflows","url":"https://cryptopanic.com/news/101","published_at":"2026-12-10T14:00:00Z","source":{"title":"CryptoPanic"}}]}`
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		if r.URL.Host == "www.federalreserve.gov" {
			sawFedPoll.Store(true)
			rss := `<?xml version="1.0"?><rss><channel><item><title>Federal Reserve cuts rates by 25 bps</title><link>https://www.federalreserve.gov/newsevents/pressreleases/monetary20261210a.htm</link><pubDate>Thu, 10 Dec 2026 14:00:00 GMT</pubDate></item></channel></rss>`
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/xml"}}, Body: io.NopCloser(strings.NewReader(rss))}, nil
		}
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("not found"))}, nil
	})

	svc, err := NewService(Config{
		DataDir:       t.TempDir(),
		FixtureMode:   false,
		Now:           func() time.Time { return now },
		HTTPTransport: transport,
		BYOKCredentials: func(provider string) (string, string, bool) {
			if provider == "cryptopanic" && configured.Load() {
				return "fixture-key", "", true
			}
			return "", "", false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Exercise both states of the supported keyed source, with a separate macro burst.
	enTrue := true
	for _, id := range []string{"cryptopanic", "fed-press"} {
		src, gErr := svc.store.getSource(t.Context(), id)
		if gErr != nil {
			t.Fatalf("missing default source %s: %v", id, gErr)
		}
		if _, err := svc.SaveSource(t.Context(), SourceInput{
			ID:             src.ID,
			Name:           src.Name,
			Kind:           src.Kind,
			Endpoint:       src.Endpoint,
			Category:       src.Category,
			Region:         src.Region,
			AllowLocalhost: src.AllowLocalhost,
			Enabled:        &enTrue,
		}); err != nil {
			t.Fatalf("enable %s: %v", id, err)
		}
	}

	if r, e := svc.SyncFastLane(t.Context(), nil); e != nil || len(r.Errors) != 0 || sawToken.Load() || r.EventCount != 0 {
		t.Fatalf("unconfigured source: %+v %v", r, e)
	}
	configured.Store(true)
	releaseUnix := []int64{now.Add(30 * time.Second).Unix()} // Inside ±2m central-bank burst window!
	res, err := svc.SyncFastLane(t.Context(), releaseUnix)
	if err != nil {
		t.Fatalf("SyncFastLane: %v", err)
	}
	if !sawToken.Load() {
		t.Fatalf("expected configured CryptoPanic authentication")
	}
	if !sawFedPoll.Load() {
		t.Fatalf("expected fed-press polled during ±2m central-bank burst window")
	}
	if len(res.Errors) > 0 {
		t.Fatalf("configured fast lane failed, got errors=%v", res.Errors)
	}
	if res.EventCount < 2 {
		t.Fatalf("expected >= 2 fast-lane events ingested, got %+v", res)
	}
}

func TestDelayedOutcomeCheckpointsUpdateScorecard(t *testing.T) {
	baseTime := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	curTime := baseTime
	var mu sync.Mutex
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return curTime
	}

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         nowFn,
		MarketSnapshot: func(_ context.Context, symbols []string) map[string]TickerMarketSnap {
			return map[string]TickerMarketSnap{"BTC": {Symbol: "BTC", LastPrice: 100000}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	src := SourceConfig{ID: "sec-8k-filings", Name: "SEC 8-K", Kind: KindSEC8K, Category: CategoryCrypto, Lane: LaneFast, Tier: TierWire, PropagandaRisk: RiskLow, BuiltIn: true}
	_, _, err = svc.scoreAndStoreEventsWithSource(t.Context(), src, []IntelEvent{{
		ID:          "ev-btc-etf",
		SourceID:    src.ID,
		SourceName:  src.Name,
		Category:    CategoryCrypto,
		Title:       "URGENT SEC approves spot BTC ETF expansion with sovereign allocation",
		Summary:     "Breaking official filing confirms immediate approval for BTC.",
		Tickers:     []string{"BTC"},
		PublishedAt: baseTime.Unix(),
		IngestedAt:  baseTime.Unix(),
		Urgency:     0.95,
		Sentiment:   "bullish",
		Lane:        LaneFast,
	}}, true, "", baseTime.UnixMilli())
	if err != nil {
		t.Fatalf("scoreAndStoreEventsWithSource: %v", err)
	}

	// Explicitly enqueue a checkpoint (in case deterministic score was < 65) and verify idempotency.
	stories, _ := svc.ListStories(t.Context(), StoryFilter{Limit: 5})
	if len(stories) == 0 {
		t.Fatalf("expected 1 canonical story")
	}
	_ = svc.EnqueueOutcomeCheckpoint(t.Context(), OutcomeCheckpointInput{
		StoryID:      stories[0].StoryID,
		SourceID:     src.ID,
		Symbol:       "BTC",
		Venue:        "hyperliquid",
		Direction:    1,
		EntryPrice:   100000,
		EntryYesProb: 0.70,
		EntryAt:      baseTime.Unix(),
	})

	// Advance +20m -> +15m window resolves (+150 bps) and updates news_source_stats.avg_post_15m_move_bps!
	mu.Lock()
	curTime = baseTime.Add(20 * time.Minute)
	mu.Unlock()
	n, err := svc.ProcessDueOutcomeCheckpoints(t.Context(), func(_ context.Context, _, _ string) (float64, bool) {
		return 101500, true // +150 bps
	})
	if err != nil || n != 1 {
		t.Fatalf("expected 1 checkpoint processed at +20m, got n=%d err=%v", n, err)
	}
	cards, err := svc.ListSourceScorecards(t.Context())
	if err != nil || len(cards) == 0 {
		t.Fatalf("ListSourceScorecards: %v", err)
	}
	if cards[0].AvgPost15mMoveBps != 150 {
		t.Fatalf("expected avg_post_15m_move_bps=150, got %.2f", cards[0].AvgPost15mMoveBps)
	}

	// Advance +25h -> +4h and +24h windows resolve (+250 bps) + Brier score computed ((0.7 - 1.0)^2 = 0.09).
	mu.Lock()
	curTime = baseTime.Add(25 * time.Hour)
	mu.Unlock()
	n, err = svc.ProcessDueOutcomeCheckpoints(t.Context(), func(_ context.Context, _, _ string) (float64, bool) {
		return 102500, true
	})
	if err != nil || n != 1 {
		t.Fatalf("expected 1 checkpoint processed at +25h, got n=%d err=%v", n, err)
	}
	cps, err := svc.ListOutcomeCheckpoints(t.Context(), 10)
	if err != nil || len(cps) != 1 {
		t.Fatalf("ListOutcomeCheckpoints: %+v err=%v", cps, err)
	}
	if !cps[0].Eval15mDone || !cps[0].Eval4hDone || !cps[0].Eval24hDone {
		t.Fatalf("expected all 3 horizons complete, got %+v", cps[0])
	}
	if cps[0].BrierScore == nil || *cps[0].BrierScore != 0.09 {
		t.Fatalf("expected brierScore=0.09, got %+v", cps[0].BrierScore)
	}
}

func TestAutoTriageWorkerRunsAndClosesCleanly(t *testing.T) {
	now := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	localWire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp := `{"choices":[{"message":{"content":"{\"materiality\":82,\"surprise\":74,\"horizon\":\"1h\",\"thesis\":\"ETF expansion drives spot inflows\",\"invalidation\":\"Reversal below 98k\",\"action\":\"trade\",\"assetImpacts\":[{\"symbol\":\"BTC\",\"direction\":0.8,\"conviction\":0.85}]}"}}]}`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(resp))}, nil
	})
	svc, err := NewService(Config{
		DataDir:         t.TempDir(),
		FixtureMode:     false,
		Now:             func() time.Time { return now },
		LocalTriageWire: localWire,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	cfg := DefaultStage2Config()
	cfg.Enabled = true
	cfg.AutoTriage = true
	cfg.LocalEnabled = true
	cfg.Stage1MinImportance = 10
	cfg.Stage1MinCredibility = 10
	if _, err := svc.SaveStage2Config(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}

	ch, unsub := svc.Subscribe(StreamFilter{})
	defer unsub()

	src := SourceConfig{ID: "treeofalpha-ws", Name: "Tree of Alpha", Kind: KindTreeOfAlphaWS, Category: CategoryCrypto, Lane: LaneFast, Tier: TierWire, PropagandaRisk: RiskLow, BuiltIn: true}
	_, err = svc.IngestFastLaneEvents(t.Context(), src, []IntelEvent{{
		ID:          "ev-auto-1",
		SourceID:    src.ID,
		SourceName:  src.Name,
		Category:    CategoryCrypto,
		Title:       "Breaking exploit alert detected on major bridge protocol",
		Summary:     "Protocol pauses contracts immediately.",
		Tickers:     []string{"ETH"},
		Catalyst:    CatalystExploit,
		PublishedAt: now.Unix(),
		IngestedAt:  now.Unix(),
		Lane:        LaneFast,
	}}, now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}

	gotAnalysis := false
	deadline := time.After(3 * time.Second)
	for !gotAnalysis {
		select {
		case ev := <-ch:
			if ev.Type == "analysis" && ev.Story != nil {
				gotAnalysis = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for auto-triage analysis StreamEvent")
		}
	}
}
