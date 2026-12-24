package worldintel

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestPRS3bPolymarketNoiseFilterDeadbandAndBusThrottle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	nowMs := time.Now().UTC().UnixMilli()
	// Seed macro, crypto, sports, esports, and short-horizon 5m/15m markets.
	if err := svc.store.upsertPredictions(ctx, []PredictionMarket{
		{
			ID:         "poly-fed",
			Venue:      VenuePolymarket,
			Question:   "Will the Federal Reserve cut rates at the next FOMC meeting?",
			Slug:       "fed-rate-cut-fomc",
			Category:   CategoryMacro,
			YesProb:    0.45,
			NoProb:     0.55,
			Volume24h:  2_500_000,
			YesTokenID: "tok-fed-yes",
			NoTokenID:  "tok-fed-no",
			UpdatedAt:  nowMs,
		},
		{
			ID:         "poly-nba",
			Venue:      VenuePolymarket,
			Question:   "NBA: Lakers vs Celtics game winner tonight?",
			Slug:       "nba-lakers-vs-celtics",
			Category:   CategoryMacro,
			YesProb:    0.50,
			NoProb:     0.50,
			Volume24h:  9_000_000,
			YesTokenID: "tok-nba-yes",
			NoTokenID:  "tok-nba-no",
			UpdatedAt:  nowMs,
		},
		{
			ID:         "poly-btc-5m",
			Venue:      VenuePolymarket,
			Question:   "BTC Up or Down - 5m candle close higher?",
			Slug:       "btc-updown-5m-1765",
			Category:   CategoryCrypto,
			YesProb:    0.50,
			NoProb:     0.50,
			Volume24h:  8_000_000,
			YesTokenID: "tok-5m-yes",
			NoTokenID:  "tok-5m-no",
			UpdatedAt:  nowMs,
		},
	}); err != nil {
		t.Fatalf("seed predictions: %v", err)
	}

	// 1. ActivePolymarketTokenIDs excludes sports and 5m up/down noise while retaining macro FOMC market.
	tokens := svc.ActivePolymarketTokenIDs(ctx, 20)
	if len(tokens) != 1 || tokens[0] != "tok-fed-yes" {
		t.Fatalf("expected only [tok-fed-yes] after noise filter, got %v", tokens)
	}

	// Subscribe to bus to verify deadband, ordinary throttle, and immediate odds-shift wakeup.
	subCh, unsub := svc.Subscribe(StreamFilter{})
	var predEvents atomic.Int32
	var shiftEvents atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev := range subCh {
			if ev.Type == "prediction" {
				predEvents.Add(1)
			}
			if ev.Type == "event" {
				shiftEvents.Add(1)
			}
		}
	}()

	// 2. Sub-20bps jitter (+0.001) must be dropped by deadband (0 updates, 0 bus emits).
	n, err := svc.IngestPolymarketWSUpdates(ctx, []PolymarketWSPriceUpdate{
		{AssetID: "tok-fed-yes", Price: 0.451},
	}, nowMs+1000)
	if err != nil || n != 0 {
		t.Fatalf("expected sub-20bps jitter dropped (n=0), got n=%d err=%v", n, err)
	}

	// 3. Ordinary move (+0.005 / 50bps -> 0.455) passes deadband and emits 1 prediction bus frame;
	// an immediate second ordinary move (+0.005 -> 0.460) 500ms later updates RAM/dirty batch but is bus-throttled (<2.5s).
	n, err = svc.IngestPolymarketWSUpdates(ctx, []PolymarketWSPriceUpdate{
		{AssetID: "tok-fed-yes", Price: 0.455},
	}, nowMs+2000)
	if err != nil || n != 1 {
		t.Fatalf("expected first 50bps move accepted, got n=%d err=%v", n, err)
	}
	n, err = svc.IngestPolymarketWSUpdates(ctx, []PolymarketWSPriceUpdate{
		{AssetID: "tok-fed-yes", Price: 0.460},
	}, nowMs+2500)
	if err != nil || n != 1 {
		t.Fatalf("expected second 50bps move accepted into batch, got n=%d err=%v", n, err)
	}

	// 4. Large odds-velocity jump (0.45 -> 0.62, +17%) flushes SQLite immediately BEFORE emitting odds_shift!
	n, err = svc.IngestPolymarketWSUpdates(ctx, []PolymarketWSPriceUpdate{
		{AssetID: "tok-fed-yes", Price: 0.62},
	}, nowMs+65_000)
	if err != nil || n != 1 {
		t.Fatalf("expected odds-shift jump accepted, got n=%d err=%v", n, err)
	}

	// Verify SQLite already has 0.62 persisted immediately without waiting for the 2s ticker.
	preds, err := svc.store.listPredictions(ctx, PredictionFilter{Limit: 10}, nil)
	if err != nil {
		t.Fatalf("listPredictions: %v", err)
	}
	var fedProb float64
	for _, p := range preds {
		if p.ID == "poly-fed" {
			fedProb = p.YesProb
		}
	}
	if fedProb < 0.619 || fedProb > 0.621 {
		t.Fatalf("expected immediate SQLite flush of 0.62 on odds shift, got %.4f", fedProb)
	}

	time.Sleep(50 * time.Millisecond)
	unsub()
	<-done

	if predEvents.Load() > 2 {
		t.Fatalf("expected ordinary prediction bus throttle to coalesce rapid ticks (<=2 emits), got %d", predEvents.Load())
	}
	if shiftEvents.Load() < 1 {
		t.Fatalf("expected >=1 fast-lane odds_shift event on +17%% jump, got %d", shiftEvents.Load())
	}
}
