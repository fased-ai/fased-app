package worldintel

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/decision"
)

func TestPRS3ADedupeBeforeScoreAndBodySHACache(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	var scorerCalls atomic.Int32
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { return now },
		Scorer: func(_ context.Context, req decision.EvaluateRequest) (decision.EvaluateResponse, error) {
			scorerCalls.Add(1)
			return decision.EvaluateFallback(req, now)
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	srcA := SourceConfig{ID: "wire-alpha", Name: "Wire Alpha", Kind: KindRSS, Endpoint: "https://alpha.example/rss", Category: CategoryMacro, Lane: LaneFast, Tier: TierWire, PropagandaRisk: RiskLow}
	srcB := SourceConfig{ID: "wire-beta", Name: "Wire Beta", Kind: KindRSS, Endpoint: "https://beta.example/rss", Category: CategoryMacro, Lane: LaneFast, Tier: TierEstablished, PropagandaRisk: RiskLow}

	evCh, unsub := svc.Subscribe(StreamFilter{})
	defer unsub()

	item := IntelEvent{
		ID:          "alpha-ev-1",
		SourceID:    srcA.ID,
		SourceName:  srcA.Name,
		Category:    CategoryMacro,
		Title:       "Federal Reserve announces surprise emergency liquidity facility for Treasury dealers",
		Summary:     "Central bank launches immediate repo backstop amid bond market volatility.",
		PublishedAt: now.Unix(),
		IngestedAt:  now.Unix(),
	}

	// 1. First ingest calls scorer once and publishes 1 bus event.
	n1, _, err := svc.scoreAndStoreEventsWithSource(ctx, srcA, []IntelEvent{item}, true, "", now.UnixMilli())
	if err != nil || n1 != 1 {
		t.Fatalf("ingest #1: n=%d err=%v", n1, err)
	}
	if scorerCalls.Load() != 1 {
		t.Fatalf("expected 1 scorer call after ingest #1, got %d", scorerCalls.Load())
	}
	select {
	case <-evCh:
	case <-time.After(time.Second):
		t.Fatal("expected initial bus event")
	}

	// 2. Duplicate re-ingest of same item from same source must be suppressed BEFORE ScoreEvent and BEFORE bus Publish.
	n2, _, err := svc.scoreAndStoreEventsWithSource(ctx, srcA, []IntelEvent{item}, true, "", now.Add(5*time.Second).UnixMilli())
	if err != nil || n2 != 0 {
		t.Fatalf("duplicate ingest #2 expected n=0, got n=%d err=%v", n2, err)
	}
	if scorerCalls.Load() != 1 {
		t.Fatalf("expected scorer NOT called on duplicate item, got %d calls", scorerCalls.Load())
	}
	select {
	case dup := <-evCh:
		t.Fatalf("expected 0 bus events on duplicate ingest, got %+v", dup)
	case <-time.After(50 * time.Millisecond):
	}

	// 3. A syndicated copy keeps both raw records but has one independent origin
	// while hitting the BodySHA256 score cache (still only 1 scorer call total!).
	syndicated := item
	syndicated.ID = "beta-ev-1"
	syndicated.SourceID = srcB.ID
	syndicated.SourceName = srcB.Name
	n3, _, err := svc.scoreAndStoreEventsWithSource(ctx, srcB, []IntelEvent{syndicated}, true, "", now.Add(15*time.Second).UnixMilli())
	if err != nil || n3 != 1 {
		t.Fatalf("syndicated publisher ingest #3: n=%d err=%v", n3, err)
	}
	if scorerCalls.Load() != 1 {
		t.Fatalf("expected BodySHA256 score cache hit for syndicated copy (1 scorer call), got %d", scorerCalls.Load())
	}
	stories, err := svc.ListStories(ctx, StoryFilter{Category: CategoryMacro, Limit: 10})
	if err != nil || len(stories) != 1 || stories[0].UniquePublishers != 1 || stories[0].MentionCount != 2 {
		t.Fatalf("expected 2 mentions from 1 independent origin, got %+v err=%v", stories, err)
	}
}

func TestPRS3AStoryRingInvertedIndexParityAndEviction(t *testing.T) {
	ring := newStoryRing()
	baseMs := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	src1 := SourceConfig{ID: "src-1", Name: "Reuters", Endpoint: "https://reuters.com/rss", Tier: TierWire, PropagandaRisk: RiskLow}
	src2 := SourceConfig{ID: "src-2", Name: "Bloomberg", Endpoint: "https://bloomberg.com/rss", Tier: TierEstablished, PropagandaRisk: RiskLow}

	// Populate 300 unrelated noise stories.
	for i := 0; i < 300; i++ {
		ring.clusterEvent(IntelEvent{
			ID:          fmt.Sprintf("noise-%d", i),
			SourceID:    src1.ID,
			SourceName:  src1.Name,
			Category:    CategoryMacro,
			Title:       fmt.Sprintf("Regional municipal infrastructure bond issuance #%d scheduled for province %d", i, i*7),
			PublishedAt: baseMs / 1000,
		}, src1, NoiseFlags{}, baseMs+int64(i)*100)
	}

	// Insert target story and corroborate with reworded headline from second publisher.
	st1, ftb1, _ := ring.clusterEvent(IntelEvent{
		ID:          "target-1",
		SourceID:    src1.ID,
		SourceName:  src1.Name,
		Category:    CategoryEnergy,
		Title:       "OPEC alliance approves unexpected crude oil production cut of 1.2 million barrels",
		PublishedAt: baseMs / 1000,
	}, src1, NoiseFlags{}, baseMs+50_000)
	st2, ftb2, _ := ring.clusterEvent(IntelEvent{
		ID:          "target-2",
		SourceID:    src2.ID,
		SourceName:  src2.Name,
		Category:    CategoryEnergy,
		Title:       "OPEC alliance approves surprise crude oil production cut totaling 1.2 million barrels",
		PublishedAt: baseMs/1000 + 20,
	}, src2, NoiseFlags{}, baseMs+70_000)

	if !ftb1 || ftb2 || st1.StoryID != st2.StoryID || st2.UniquePublishers != 2 {
		t.Fatalf("inverted index clustering mismatch: st1=%s st2=%s ftb1=%v ftb2=%v pubs=%d",
			st1.StoryID, st2.StoryID, ftb1, ftb2, st2.UniquePublishers)
	}

	// Advance >96h so all old entries evict cleanly and tokenIndex leaks 0 orphan buckets.
	futureMs := baseMs + hotRingWindowMs + 120_000
	ring.clusterEvent(IntelEvent{
		ID:          "fresh-1",
		SourceID:    src1.ID,
		SourceName:  src1.Name,
		Category:    CategoryMacro,
		Title:       "Fresh macro CPI release beats consensus forecast",
		PublishedAt: futureMs / 1000,
	}, src1, NoiseFlags{}, futureMs)

	ring.mu.RLock()
	entryCount := len(ring.entries)
	for tok, bucket := range ring.tokenIndex {
		for id := range bucket {
			if _, ok := ring.entries[id]; !ok {
				ring.mu.RUnlock()
				t.Fatalf("orphan storyID %q leaked in tokenIndex[%q] after 96h eviction", id, tok)
			}
		}
	}
	ring.mu.RUnlock()
	if entryCount != 1 {
		t.Fatalf("expected 1 fresh story remaining after 96h eviction, got %d", entryCount)
	}
}

func TestPRS3AOddsVelocityTrackerStaleEviction(t *testing.T) {
	tr := NewOddsVelocityTracker(15*time.Minute, 0.10)
	baseMs := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	for i := 0; i < 10; i++ {
		tr.Observe(PredictionMarket{
			ID:      fmt.Sprintf("mkt-%d", i),
			Venue:   VenuePolymarket,
			YesProb: 0.40,
		}, baseMs)
	}
	if tr.TrackedMarkets() != 10 {
		t.Fatalf("expected 10 tracked markets, got %d", tr.TrackedMarkets())
	}
	tr.EvictMarket("mkt-0")
	if tr.TrackedMarkets() != 9 {
		t.Fatalf("expected 9 tracked markets after EvictMarket, got %d", tr.TrackedMarkets())
	}
	// Advance 2 hours -> all stale markets pruned.
	evicted := tr.PruneStale(baseMs + int64(2*time.Hour/time.Millisecond))
	if evicted != 9 || tr.TrackedMarkets() != 0 {
		t.Fatalf("expected 9 stale markets evicted, got evicted=%d remaining=%d", evicted, tr.TrackedMarkets())
	}
}

func TestPRS3AConcurrentDecisionFallbackAndParser(t *testing.T) {
	req := decision.EvaluateRequest{
		State: "Fed cuts 25bps on cooling inflation",
		Questions: map[string]decision.QuestionSpec{
			"urgency": {Type: decision.TypeNoul, Instructions: "Rate market urgency."},
			"bias":    {Type: decision.TypeChoice, Choices: []string{"bullish", "bearish", "neutral"}},
		},
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if _, err := decision.EvaluateFallback(req, time.Now()); err != nil {
					t.Errorf("EvaluateFallback failed: %v", err)
					return
				}
				if _, err := decision.ParseClassifyJSON(`{"answers":{"urgency":{"noul":0.82,"confidence":0.9},"bias":{"choice":"bullish","confidence":0.8}}}`, req, "openai", "gpt-4o-mini", time.Now()); err != nil {
					t.Errorf("ParseClassifyJSON failed: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestD7EventClockAndReplay(t *testing.T) {
	ctx := t.Context()
	ev := IntelEvent{Title: "Federal Reserve announces emergency rate cut", Category: CategoryMacro}
	for _, mode := range []string{"default", "failed", "custom"} {
		t.Run(mode, func(t *testing.T) {
			reads, calls := 0, 0
			s := &Service{now: func() time.Time { reads++; return time.Unix(123, 0) }}
			if mode != "default" {
				s.scorer = func(got context.Context, req decision.EvaluateRequest) (decision.EvaluateResponse, error) {
					calls++
					if got != ctx {
						t.Fatal("scorer lost context")
					}
					if mode == "failed" {
						return decision.EvaluateResponse{}, fmt.Errorf("offline")
					}
					resp, err := decision.EvaluateFallback(req, time.Now())
					resp.Provider = "custom"
					return resp, err
				}
			}
			first := s.scoreEventCached(ctx, ev, "same")
			if mode == "custom" {
				if first.ScoreProvider != "custom" || reads != 0 {
					t.Error("custom scorer displaced")
				}
			} else if reads == 0 || first.ScoreProvider != "deterministic-fallback" {
				t.Error("fallback bypassed service clock")
			}
			before := reads
			warm := s.scoreEventCached(ctx, ev, "same")
			if !reflect.DeepEqual(first, warm) || reads != before {
				t.Error("cached replay differs or rescored")
			}
			cold := s.scoreEventCached(ctx, ev, "")
			if !reflect.DeepEqual(first, cold) || mode != "default" && calls != 2 {
				t.Error("cold replay or custom call count differs")
			}
			high := ev
			high.Urgency = 1
			s.scoreEventCached(ctx, high, "other")
			if got := s.scoreEventCached(ctx, ev, "other"); !reflect.DeepEqual(got, cold) {
				t.Error("cached domain urgency leaked to another source")
			}
		})
	}
}
