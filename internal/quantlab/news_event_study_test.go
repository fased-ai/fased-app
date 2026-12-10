package quantlab

import (
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestRunNewsEventStudyZeroLookaheadAndBrier(t *testing.T) {
	t.Parallel()
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	// Construct 5m candles for 30 hours (360 bars) starting at t0 = 1765000000.
	// Price starts at 100, spikes pre-received_at at bar 5 (simulating lookahead trap!),
	// then trends cleanly upward after bar 10 (received_at).
	t0 := int64(1765000000)
	candles := make([]marketdata.Candle, 0, 360)
	for i := 0; i < 360; i++ {
		px := 100.0
		if i < 10 {
			// Early bar before received_at_ms — must NEVER be used as entry!
			px = 90.0
		} else {
			// Smooth post-received_at uptrend: +0.2 per 5m bar.
			px = 100.0 + float64(i-10)*0.2
		}
		candles = append(candles, marketdata.Candle{
			Time:   t0 + int64(i)*300,
			Open:   px,
			High:   px + 0.5,
			Low:    px - 0.3,
			Close:  px + 0.1,
			Volume: 1000,
		})
	}

	pYes := 0.80
	outYes := 1.0
	rep, err := svc.RunNewsEventStudy(t.Context(), NewsEventStudyRequest{
		Venue:       marketdata.VenueHyperliquid,
		Symbol:      "BTC",
		Interval:    "5m",
		SlippageBps: 5,
		FeeBps:      5,
		Candles:     candles,
		Events: []NewsStudyEvent{
			{
				StoryID:         "st_1",
				Title:           "Breaking ETF inflow",
				Catalyst:        "macro",
				Direction:       +1,
				PublishedAtSec:  t0 + 2*300,           // Published earlier at bar 2 ($90)
				ReceivedAtMs:    (t0 + 10*300) * 1000, // Received locally at bar 10 ($100)
				PredictedProb:   &pYes,
				ResolvedOutcome: &outYes,
			},
			{
				// Missing ReceivedAtMs -> MUST be skipped, never falls back to PublishedAtSec!
				StoryID:        "st_missing_recv",
				Direction:      +1,
				PublishedAtSec: t0 + 2*300,
				ReceivedAtMs:   0,
			},
		},
	})
	if err != nil {
		t.Fatalf("RunNewsEventStudy: %v", err)
	}
	if !rep.ZeroLookaheadVerified || rep.EvaluatedEvents != 1 || rep.SkippedNoTimestampCount != 1 {
		t.Fatalf("unexpected zero-lookahead counts: %+v", rep)
	}
	if rep.Samples[0].EntryPrice != 100.0 || rep.Samples[0].EntryBarTime != t0+10*300 {
		t.Fatalf("LOOKAHEAD VIOLATION: expected entry @ bar 10 ($100), got bar=%d px=%.2f", rep.Samples[0].EntryBarTime, rep.Samples[0].EntryPrice)
	}
	if rep.BrierScore == nil || *rep.BrierScore != 0.04 || rep.BrierSamples != 1 {
		t.Fatalf("expected BrierScore 0.04 (1 sample), got %v (%d)", rep.BrierScore, rep.BrierSamples)
	}
	if len(rep.Horizons) != 5 || rep.Horizons[0].Horizon != "+5m" || rep.Horizons[4].Horizon != "+24h" {
		t.Fatalf("unexpected horizons: %+v", rep.Horizons)
	}
	// At +1h (12 bars = +2.4 -> ~+250 bps gross), hit rate must be 100% and MFE > 0.
	h1 := rep.Horizons[2]
	if h1.Horizon != "+1h" || h1.Samples != 1 || h1.HitRatePct != 100 || h1.AvgNetReturnBps <= 0 || h1.AvgMFEBps <= 0 {
		t.Fatalf("unexpected +1h horizon stats: %+v", h1)
	}
}
