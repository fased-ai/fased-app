package trade

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func newStoryRiskTestService(t *testing.T, price float64) *Service {
	t.Helper()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	candles := makeTestCandlesAt(now, price, []float64{price, price, price, price, price})
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return candles, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	zero := 0.0
	if _, err := svc.UpdatePaperAccount(t.Context(), PaperAccountUpdate{
		MakerFeeBps: &zero,
		TakerFeeBps: &zero,
		SlippageBps: &zero,
	}); err != nil {
		t.Fatalf("UpdatePaperAccount: %v", err)
	}
	return svc
}

func TestStoryAndClusterRiskCapsWithReduceOnlyBypass(t *testing.T) {
	svc := newStoryRiskTestService(t, 100)
	pol := DefaultRiskPolicy()
	pol.MaxNotionalPerStoryUSD = 1500
	pol.MaxCorrelatedClusterExposureUSD = 2500
	if _, err := svc.UpdatePolicy(t.Context(), pol); err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// Order 1 on story_cpi ($1,000) succeeds.
	p1, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:      marketdata.VenueHyperliquid,
		Symbol:     "BTC",
		Mode:       ModeBot,
		Strategy:   StrategyMarket,
		Side:       SideBuy,
		Quantity:   10, // $1,000
		BotID:      "task_macro_1",
		StoryID:    "story_cpi",
		ClusterKey: "macro:inflation",
	})
	if err != nil {
		t.Fatalf("order 1 expected pass, got %v", err)
	}
	if p1.StoryID != "story_cpi" || p1.ClusterKey != "macro:inflation" {
		t.Fatalf("plan missing story metadata: %+v", p1)
	}

	// Order 2 on same story_cpi ($600 -> $1,600 > $1,500) must fail with ErrStoryRiskRejected.
	_, err = svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:      marketdata.VenueHyperliquid,
		Symbol:     "ETH",
		Mode:       ModeBot,
		Strategy:   StrategyMarket,
		Side:       SideBuy,
		Quantity:   6, // $600
		BotID:      "task_macro_2",
		StoryID:    "story_cpi",
		ClusterKey: "macro:inflation",
	})
	if !errors.Is(err, ErrStoryRiskRejected) || !errors.Is(err, ErrRiskRejected) {
		t.Fatalf("expected ErrStoryRiskRejected for same story, got: %v", err)
	}

	// Order 3 on different story_ppi ($1,200) in same cluster macro:inflation ($1,000 + $1,200 = $2,200 <= $2,500) succeeds.
	if _, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:      marketdata.VenueHyperliquid,
		Symbol:     "SOL",
		Mode:       ModeBot,
		Strategy:   StrategyMarket,
		Side:       SideBuy,
		Quantity:   12, // $1,200
		BotID:      "task_macro_3",
		StoryID:    "story_ppi",
		ClusterKey: "macro:inflation",
	}); err != nil {
		t.Fatalf("order 3 expected pass within cluster cap, got: %v", err)
	}

	// Order 4 on third story_jobs ($400) in same cluster macro:inflation ($2,200 + $400 = $2,600 > $2,500) must fail.
	_, err = svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:      marketdata.VenueHyperliquid,
		Symbol:     "AVAX",
		Mode:       ModeBot,
		Strategy:   StrategyMarket,
		Side:       SideBuy,
		Quantity:   4, // $400
		BotID:      "task_macro_4",
		StoryID:    "story_jobs",
		ClusterKey: "macro:inflation",
	})
	if !errors.Is(err, ErrStoryRiskRejected) {
		t.Fatalf("expected ErrStoryRiskRejected for correlated cluster cap, got: %v", err)
	}

	// Defensive ReduceOnly flatten on exhausted story & cluster MUST bypass both caps and succeed!
	closePlan, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:      marketdata.VenueHyperliquid,
		Symbol:     "BTC",
		Mode:       ModeBot,
		Strategy:   StrategyMarket,
		Side:       SideSell,
		Quantity:   10, // $1,000 reduce-only
		ReduceOnly: true,
		BotID:      "task_risk_guard",
		StoryID:    "story_cpi",
		ClusterKey: "macro:inflation",
	})
	if err != nil {
		t.Fatalf("reduce-only order must bypass story/cluster caps, got: %v", err)
	}
	if !closePlan.ReduceOnly {
		t.Fatalf("expected ReduceOnly=true on close plan")
	}

	allocs, err := svc.ListStoryAllocations(t.Context(), "", "macro:inflation", 20)
	if err != nil {
		t.Fatalf("ListStoryAllocations: %v", err)
	}
	if len(allocs) != 2 {
		t.Fatalf("expected exactly 2 recorded entry allocations (reduce-only excluded), got %d: %+v", len(allocs), allocs)
	}
}

func TestStoryRiskLockConcurrentRaceSafety(t *testing.T) {
	svc := newStoryRiskTestService(t, 100)
	pol := DefaultRiskPolicy()
	pol.MaxNotionalPerStoryUSD = 1000 // allows at most 2 orders of $400 each ($800 <= $1000, 3rd = $1200 > $1000)
	if _, err := svc.UpdatePolicy(t.Context(), pol); err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	const workers = 8
	var okCount atomic.Int32
	var rejectCount atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			_, err := svc.SubmitOrder(t.Context(), OrderRequest{
				Venue:      marketdata.VenueHyperliquid,
				Symbol:     "BTC",
				Mode:       ModeBot,
				Strategy:   StrategyMarket,
				Side:       SideBuy,
				Quantity:   4, // $400
				StoryID:    "story_concurrent_exploit",
				ClusterKey: "crypto:exploits",
			})
			if err == nil {
				okCount.Add(1)
			} else if errors.Is(err, ErrStoryRiskRejected) {
				rejectCount.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()

	if okCount.Load() != 2 || rejectCount.Load() != workers-2 {
		t.Fatalf("expected exactly 2 succeeded and %d rejected, got ok=%d reject=%d", workers-2, okCount.Load(), rejectCount.Load())
	}
}

func TestDrawdownFlattenContinuesPastRejectedPage(t *testing.T) {
	svc := newStoryRiskTestService(t, 100)
	ctx := t.Context()
	for i := range 201 {
		pos := PaperPosition{ID: fmt.Sprintf("position_%03d", i), Venue: "unsupported", Symbol: "BTC", Side: SideBuy, Status: "open", Quantity: 1, EntryPrice: 100, MarkPrice: 100, Leverage: 1}
		if i == 200 {
			pos.Venue = marketdata.VenueHyperliquid
		}
		if err := svc.store.savePaperPosition(ctx, pos); err != nil {
			t.Fatal(err)
		}
	}
	count, err := svc.FlattenAllPaperPositions(ctx, "fixture breaker")
	if count != 1 || err == nil {
		t.Errorf("want one close and reported rejections, got %d %v", count, err)
	}
	if pos, ok, err := svc.store.getPaperPosition(ctx, "position_200"); err != nil || !ok || pos.Status != "closed" {
		t.Fatalf("last position status %q: %v", pos.Status, err)
	}
}
