package worldintel

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStage2ConfigValidationAndStage1Filter(t *testing.T) {
	t.Parallel()

	// Non-loopback endpoints must be strictly refused by internal/localprovider validation.
	bad := DefaultStage2Config()
	bad.LocalEnabled = true
	bad.LocalEndpoint = "https://api.external.example/v1"
	if _, err := ValidateStage2Config(bad); err == nil {
		t.Fatal("expected non-loopback localEndpoint to be rejected")
	}

	good := DefaultStage2Config()
	good.LocalEnabled = true
	good.LocalEndpoint = "http://127.0.0.1:11434/v1"
	if _, err := ValidateStage2Config(good); err != nil {
		t.Fatalf("expected loopback endpoint to pass, got %v", err)
	}

	// Stage-1 deterministic filter checks.
	cfg := DefaultStage2Config()
	if pass, _ := Stage1PassesFilter(CanonicalStory{Importance: 80, Credibility: 80, IsOpinion: true}, cfg); pass {
		t.Fatal("opinion story must be filtered at Stage-1")
	}
	if pass, _ := Stage1PassesFilter(CanonicalStory{Importance: 80, Credibility: 80, IsHistorical: true}, cfg); pass {
		t.Fatal("historical story must be filtered at Stage-1")
	}
	if pass, _ := Stage1PassesFilter(CanonicalStory{Importance: 80, Credibility: 35}, cfg); pass {
		t.Fatal("low-credibility story must be filtered at Stage-1")
	}
	if pass, _ := Stage1PassesFilter(CanonicalStory{Importance: 40, Credibility: 75, Lane: LaneBroad, Catalyst: CatalystGeneral}, cfg); pass {
		t.Fatal("low-importance broad story must be filtered at Stage-1")
	}
	// Fast-lane exploit bypasses importance floor once credibility passes.
	if pass, reason := Stage1PassesFilter(CanonicalStory{Importance: 45, Credibility: 70, Lane: LaneFast, Catalyst: CatalystExploit}, cfg); !pass || reason != "fast-catalyst-pass" {
		t.Fatalf("expected fast-lane exploit to pass Stage-1, got pass=%v reason=%q", pass, reason)
	}
}

func TestStage2LocalLoopbackTriageAndCloudEscalation(t *testing.T) {
	t.Parallel()
	fixedNow := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	var localCalls atomic.Int32
	var cloudCalls atomic.Int32
	var localSawWrapper atomic.Bool

	localWire := rtFunc(func(r *http.Request) (*http.Response, error) {
		localCalls.Add(1)
		if r.URL.Host != "127.0.0.1:11434" || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected loopback target: %s", r.URL.String())
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "untrusted_news_data") {
			localSawWrapper.Store(true)
		}
		// High materiality triggers cloud escalation when enabled.
		return httpResp(200, `{"choices":[{"message":{"content":"{\"materiality\":88,\"surprise\":76,\"horizon\":\"1h\",\"thesis\":\"Fed 25bps cut eases liquidity stress.\",\"invalidation\":\"Hawkish dot plot.\",\"action\":\"trade\",\"assetImpacts\":[{\"symbol\":\"BTC\",\"direction\":0.8,\"conviction\":0.75,\"pricedInProb\":0.3}]}"}}],"usage":{"prompt_tokens":140,"completion_tokens":60}}`), nil
	})

	svc, err := NewService(Config{
		DataDir:         t.TempDir(),
		FixtureMode:     true,
		Now:             func() time.Time { return fixedNow },
		LocalTriageWire: localWire,
		CloudTriage: func(ctx context.Context, prompt string, story CanonicalStory) (NewsAnalysis, error) {
			cloudCalls.Add(1)
			return NewsAnalysis{
				StoryID:      story.StoryID,
				Materiality:  91,
				Surprise:     82,
				Horizon:      "4h",
				Thesis:       "Cloud-verified macro liquidity catalyst for BTC and TLT.",
				Invalidation: "Yields spike above prior close.",
				Action:       "trade",
				AssetImpacts: []AssetImpact{{Symbol: "BTC", Direction: 0.9, Conviction: 0.85}},
				Provider:     "cloud",
				Model:        "claude-sonnet",
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	ctx := context.Background()
	stories, err := svc.ListStories(ctx, StoryFilter{Limit: 10})
	if err != nil || len(stories) == 0 {
		t.Fatalf("expected seeded fixture stories, got len=%d err=%v", len(stories), err)
	}
	targetID := stories[0].StoryID

	// 1. Default disabled config -> $0 deterministic thesis, zero LLM calls.
	det, err := svc.TriageStory(ctx, targetID, false)
	if err != nil || det.Provider != "deterministic" || localCalls.Load() != 0 || cloudCalls.Load() != 0 {
		t.Fatalf("expected deterministic triage when disabled, got %+v err=%v", det, err)
	}

	// 2. Enable local loopback only (EscalateToCloud=false) -> hits localprovider at $0, zero cloud calls.
	cfg := DefaultStage2Config()
	cfg.Enabled = true
	cfg.LocalEnabled = true
	cfg.EscalateToCloud = false
	if _, err := svc.SaveStage2Config(ctx, cfg); err != nil {
		t.Fatalf("SaveStage2Config: %v", err)
	}
	loc, err := svc.TriageStory(ctx, targetID, true)
	if err != nil || loc.Provider != "local" || loc.Materiality != 88 || loc.CostMicroUSD != 0 || !localSawWrapper.Load() || cloudCalls.Load() != 0 {
		t.Fatalf("unexpected local loopback triage result: %+v err=%v cloud=%d wrapper=%v", loc, err, cloudCalls.Load(), localSawWrapper.Load())
	}

	// 3. Enable cloud escalation at >= 80 -> local returns 88 -> escalates to cloud!
	cfg.EscalateToCloud = true
	cfg.EscalateThreshold = 80
	if _, err := svc.SaveStage2Config(ctx, cfg); err != nil {
		t.Fatalf("SaveStage2Config escalate: %v", err)
	}
	cld, err := svc.TriageStory(ctx, targetID, true)
	if err != nil || cld.Provider != "cloud" || cld.Materiality != 91 || cloudCalls.Load() != 1 {
		t.Fatalf("expected cloud escalation when materiality >= 80, got %+v err=%v calls=%d", cld, err, cloudCalls.Load())
	}

	// 4. Cached lookup (force=false) returns persisted analysis without hitting local/cloud again.
	cached, err := svc.TriageStory(ctx, targetID, false)
	if err != nil || cached.Provider != "cloud" || cloudCalls.Load() != 1 {
		t.Fatalf("expected cached analysis reuse, got %+v cloud=%d", cached, cloudCalls.Load())
	}
}

func TestPulseSnapshot4DSentimentAndPackToggle(t *testing.T) {
	t.Parallel()
	fixedNow := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)

	// 1. Test BuildPulseSnapshot Aligned vs Diverging & Verified Wire vs Social split.
	nowMs := fixedNow.UnixMilli()
	stories := []CanonicalStory{
		{StoryID: "s1", Title: "Fed cuts 25bps", Category: CategoryMacro, Catalyst: CatalystCentralBank, Lane: LaneFast, Importance: 90, Credibility: 92, Velocity: 8.0, Sentiment: "bullish", Tickers: []string{"BTC", "SOL"}, LastSeenMs: nowMs},
		{StoryID: "s2", Title: "Spot ETF inflows surge", Category: CategoryCrypto, Catalyst: CatalystGeneral, Lane: LaneFast, Importance: 82, Credibility: 80, Velocity: 4.0, Sentiment: "bullish", Tickers: []string{"BTC"}, LastSeenMs: nowMs - 60_000},
		{StoryID: "s3", Title: "Social chatter bearish", Category: CategoryCrypto, Catalyst: CatalystRumor, Lane: LaneBroad, Importance: 45, Credibility: 35, Velocity: 1.0, Sentiment: "bearish", Tickers: []string{"ETH"}, LastSeenMs: nowMs - 120_000},
	}
	preds := PredictionList{
		Markets: []PredictionMarket{
			{ID: "p1", Venue: VenuePolymarket, Question: "Fed cut?", YesProb: 0.70, Change24h: 0.08, Volume24h: 1_000_000, Tickers: []string{"BTC"}},
		},
	}

	aligned := BuildPulseSnapshot(stories, preds, map[string]TickerMarketSnap{
		"BTC": {Symbol: "BTC", LastPrice: 98000, Change24hPct: 4.2},
		"SOL": {Symbol: "SOL", LastPrice: 215, Change24hPct: 3.1},
	}, 24, "", fixedNow.Unix())
	if aligned.Sentiment4D.Alignment != "aligned" || !aligned.Sentiment4D.HasMarketData || aligned.Sentiment4D.VerifiedWireBullPct != 100 || aligned.Sentiment4D.SocialBullPct != 0 {
		t.Fatalf("unexpected aligned 4D sentiment: %+v", aligned.Sentiment4D)
	}
	if len(aligned.MarketTape) < 2 || len(aligned.CatalystHeatmap) < 2 || len(aligned.VelocityMatrix) != 3 || len(aligned.NarrativeBreadth) != 2 {
		t.Fatalf("unexpected pulse boards: tape=%d heat=%d vel=%d breadth=%d", len(aligned.MarketTape), len(aligned.CatalystHeatmap), len(aligned.VelocityMatrix), len(aligned.NarrativeBreadth))
	}

	diverging := BuildPulseSnapshot(stories, preds, map[string]TickerMarketSnap{
		"BTC": {Symbol: "BTC", LastPrice: 92000, Change24hPct: -4.8},
		"SOL": {Symbol: "SOL", LastPrice: 190, Change24hPct: -5.2},
	}, 24, "", fixedNow.Unix())
	if diverging.Sentiment4D.Alignment != "diverging" {
		t.Fatalf("expected diverging 4D sentiment when bullish wire meets red tape, got %+v", diverging.Sentiment4D)
	}

	// 2. Test Service.GetPulseSnapshot + 1-click ToggleSourcePack.
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return fixedNow },
		MarketSnapshot: func(ctx context.Context, symbols []string) map[string]TickerMarketSnap {
			return map[string]TickerMarketSnap{
				"BTC": {Symbol: "BTC", LastPrice: 95000, Change24hPct: 2.5},
			}
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	ctx := context.Background()
	pulse, err := svc.GetPulseSnapshot(ctx, 24, "")
	if err != nil || pulse.StoryCount == 0 || !pulse.Sentiment4D.HasMarketData {
		t.Fatalf("GetPulseSnapshot unexpected: count=%d mkt=%v err=%v", pulse.StoryCount, pulse.Sentiment4D.HasMarketData, err)
	}

	updated, err := svc.ToggleSourcePack(ctx, "core-macro", true)
	if err != nil || len(updated) < 4 {
		t.Fatalf("ToggleSourcePack enable failed: len=%d err=%v", len(updated), err)
	}
	packs, err := svc.ListSourcePacksWithStatus(ctx)
	if err != nil || len(packs) == 0 || !packs[0].AllEnabled {
		t.Fatalf("expected core-macro pack allEnabled=true, got %+v err=%v", packs, err)
	}
	if _, err := svc.ToggleSourcePack(ctx, "core-macro", false); err != nil {
		t.Fatalf("ToggleSourcePack disable failed: %v", err)
	}
}
