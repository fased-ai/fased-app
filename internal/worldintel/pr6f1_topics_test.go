package worldintel

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestPR6F1ClassifyEventTopicsAndPredictions(t *testing.T) {
	// General macro wire breaking Bitcoin ETF news must carry crypto + macro + policy tags.
	btcTopics := ClassifyEventTopics(
		"Reuters: SEC approves Bitcoin spot ETF options trading on Nasdaq",
		"Federal Reserve policy backdrop supports crypto institutional inflows",
		CategoryMacro,
		CatalystPolicy,
		[]string{"BTC"},
	)
	for _, want := range []string{CategoryCrypto, CategoryMacro, CategoryPolicy} {
		if !slices.Contains(btcTopics, want) {
			t.Fatalf("expected topic %q in %v", want, btcTopics)
		}
	}

	// Maritime conflict & energy headline must carry conflict + geopolitics + commodities + energy.
	geoTopics := ClassifyEventTopics(
		"Drone strike targets crude oil tanker near Strait of Hormuz",
		"Naval forces raise alert level as Brent prices jump",
		CategoryGeopolitics,
		CatalystGeopolitics,
		[]string{"CL"},
	)
	for _, want := range []string{CategoryConflict, CategoryGeopolitics, CategoryEnergy, "commodities"} {
		if !slices.Contains(geoTopics, want) {
			t.Fatalf("expected topic %q in %v", want, geoTopics)
		}
	}

	// Prediction category upgrade from generic "prediction" to domain-specific categories.
	if got := ClassifyPredictionCategory("Will the Federal Reserve cut interest rates in June?", "fed-rate-cut", CategoryPrediction, nil); got != CategoryMacro {
		t.Fatalf("expected macro prediction category, got %q", got)
	}
	if got := ClassifyPredictionCategory("Will Bitcoin exceed $120,000 by December?", "btc-120k", "", []string{"BTC"}); got != CategoryCrypto {
		t.Fatalf("expected crypto prediction category, got %q", got)
	}
}

func TestPR6F1NoisySportsAndMicroMarketFiltering(t *testing.T) {
	noisyCases := []struct {
		q    string
		slug string
		cat  string
	}{
		{"Vikings vs. Patriots", "nfl-vikings-patriots", "prediction"},
		{"Pistons vs. 76ers", "nba-pistons-76ers", "prediction"},
		{"Spread: Vikings (-4.5)", "nfl-spread-vikings", "prediction"},
		{"Dota 2: Natus Vincere vs Team Liquid (BO3) - DreamLeague Playoffs", "dota2-navi-liquid", "prediction"},
		{"Bitcoin Up or Down 15m", "btc-up-or-down-15m", "crypto"},
		{"Will Real Sociedad de Fútbol win on 2026-12-10?", "real-sociedad-win-2026-12-10", "prediction"},
		{"Will Bayer 04 Leverkusen win on 2026-12-10?", "bayer-leverkusen-win-2026-12-10", "prediction"},
		{"Will AC Milan win on 2026-12-10?", "ac-milan-win-2026-12-10", "prediction"},
	}
	// Stop-word false-positive tickers from breaking wires (e.g., Tree of Alpha "THE") are stripped.
	if got := filterNoisyTickers([]string{"BTC", "THE", "FOR", "ETH"}); !slices.Equal(got, []string{"BTC", "ETH"}) {
		t.Fatalf("expected noisy English tickers stripped, got %v", got)
	}
	tracker := NewOddsVelocityTracker(0, 0.10)
	for _, tc := range noisyCases {
		if !IsNoisySportsOrMicroMarket(tc.q, tc.slug, tc.cat) {
			t.Fatalf("expected noisy sports/micro market to be filtered: %q", tc.q)
		}
		m := PredictionMarket{ID: tc.slug, Venue: VenuePolymarket, Slug: tc.slug, Question: tc.q, Category: tc.cat, YesProb: 0.90}
		tracker.Observe(m, 1_000_000)
		m.YesProb = 0.05
		if ev, ok := tracker.Observe(m, 1_060_000); ok || ev != nil {
			t.Fatalf("expected OddsVelocityTracker to suppress noisy sports shift for %q", tc.q)
		}
	}

	// Legitimate macro/crypto/geo markets must pass cleanly.
	keepCases := []struct {
		q    string
		slug string
		cat  string
	}{
		{"Will the Federal Reserve cut rates at the next FOMC meeting?", "fed-cut-fomc", "macro"},
		{"Will Bitcoin reach $150,000 in 2026?", "btc-150k-2026", "crypto"},
		{"Will Strait of Hormuz oil transit face a blockade?", "hormuz-blockade", "geopolitics"},
	}
	for _, tc := range keepCases {
		if IsNoisySportsOrMicroMarket(tc.q, tc.slug, tc.cat) {
			t.Fatalf("legitimate market falsely filtered as sports noise: %q", tc.q)
		}
	}
}

func TestPR6F1ActivateSourcePacksIdempotent(t *testing.T) {
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	updated, activated, already, err := svc.ActivateSourcePacks(context.Background(), []string{"core-macro", "crypto-fast-lane"})
	if err != nil {
		t.Fatalf("ActivateSourcePacks: %v", err)
	}
	if len(activated) != 2 {
		t.Fatalf("expected 2 activated packs, got %v", activated)
	}
	if len(updated) == 0 {
		t.Fatalf("expected sources enabled on first activation (already=%d)", already)
	}

	// Second call must be idempotent (0 newly enabled, >0 already active).
	updated2, _, already2, err := svc.ActivateSourcePacks(context.Background(), []string{"core-macro", "crypto-fast-lane"})
	if err != nil {
		t.Fatalf("second ActivateSourcePacks: %v", err)
	}
	if len(updated2) != 0 || already2 == 0 {
		t.Fatalf("expected idempotent second call: updated=%d already=%d", len(updated2), already2)
	}

	if _, _, _, err := svc.ActivateSourcePacks(context.Background(), []string{"nonexistent-pack"}); err == nil {
		t.Fatalf("expected error for unknown pack")
	}
}

func TestPR6G1ExpiredAndResolvedPredictionsFiltered(t *testing.T) {
	now := time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC)
	if !IsExpiredOrResolvedPrediction(PredictionMarket{EndDate: "2026-12-10", YesProb: 0.55}, now) {
		t.Fatal("expected past endDate prediction to be filtered as expired")
	}
	if !IsExpiredOrResolvedPrediction(PredictionMarket{EndDate: "2027-01-30", YesProb: 0.999}, now) {
		t.Fatal("expected >=99.5% resolved prediction to be filtered")
	}
	if !IsExpiredOrResolvedPrediction(PredictionMarket{EndDate: "2027-01-30", YesProb: 0.002}, now) {
		t.Fatal("expected <=0.5% resolved prediction to be filtered")
	}
	if IsExpiredOrResolvedPrediction(PredictionMarket{EndDate: "2027-01-30", YesProb: 0.42}, now) {
		t.Fatal("expected live unresolved future prediction to remain active")
	}
}

func TestPackAtomicRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	const id = "core-macro"
	sources, err := s.ToggleSourcePack(ctx, id, false)
	if err != nil || len(sources) < 2 {
		t.Fatal(err, len(sources))
	}
	check := func() {
		for _, src := range sources {
			got, err := s.store.getSource(ctx, src.ID)
			if err != nil || got.Enabled {
				t.Fatalf("partial pack visible for %s: %v", src.ID, err)
			}
		}
	}
	if _, _, _, err = s.ActivateSourcePacks(ctx, []string{id, "absent"}); err == nil {
		t.Fatal("accepted unknown pack")
	}
	check()
	if _, err = s.store.db.ExecContext(ctx, `CREATE TRIGGER stop_pack BEFORE UPDATE OF enabled ON intel_sources WHEN OLD.id='`+sources[1].ID+`' BEGIN SELECT RAISE(ABORT,'interrupted'); END`); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = s.ActivateSourcePacks(ctx, []string{id}); err == nil {
		t.Fatal("missed write failure")
	}
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	check()
	if _, err = s.store.db.ExecContext(ctx, "DROP TRIGGER stop_pack"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{len(sources), 0} {
		got, _, _, err := s.ActivateSourcePacks(ctx, []string{id, id})
		if err != nil || len(got) != want {
			t.Fatalf("retry %d, want %d: %v", len(got), want, err)
		}
	}
}

func TestPackProjectionAfterRestart(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	first, _, _, err := s.ActivateSourcePacks(ctx, []string{"core-macro"})
	s.Close()
	if err != nil || len(first) == 0 {
		t.Fatal("initial pack", err)
	}
	var projected int
	cfg.SourcesChanged = func(rows []SourceConfig) error { projected += len(rows); return nil }
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	changed, _, active, err := s.ActivateSourcePacks(ctx, []string{"core-macro"})
	if err != nil || len(changed) != 0 || active == 0 || projected != active {
		t.Errorf("retry missed committed sources: changed=%d active=%d projected=%d err=%v", len(changed), active, projected, err)
	}
}
