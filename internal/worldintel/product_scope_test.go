package worldintel

import "testing"

func TestPublicScopeSources(t *testing.T) {
	for _, k := range []string{KindSECForm4, KindSEC8K, KindNASDAQHalts, KindKalshi, KindKalshiWS, KindAlpacaNewsWS, KindXList, KindFasedCloudNews} {
		if validKinds[k] {
			t.Errorf("allows source %s", k)
		}
		for _, s := range DefaultSources() {
			if s.Kind == k {
				t.Errorf("seeds %s", s.ID)
			}
		}
	}
	if !validKinds[KindPolymarket] || !validKinds[KindRSS] {
		t.Fatal("missing approved sources")
	}
}

func TestPublicScopeSavedSourcesAndMarkets(t *testing.T) {
	dir := t.TempDir()
	open := func() *Service {
		svc, err := NewService(Config{DataDir: dir, FixtureMode: true})
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	svc := open()
	ctx := t.Context()
	if _, err := svc.store.db.ExecContext(ctx, "UPDATE intel_sources SET enabled=1,kind='kalshi' WHERE id='gdelt-global'"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	svc = open()
	defer svc.Close()
	if _, err := svc.ToggleSourceEnabled(ctx, "gdelt-global", true); err == nil {
		t.Error("re-enabled saved Kalshi feed")
	}
	if err := svc.store.upsertPredictions(ctx, []PredictionMarket{{ID: "saved-other", Venue: VenueKalshi, Question: "unapproved observation", YesProb: .5, UpdatedAt: svc.now().Unix()}}); err != nil {
		t.Fatal(err)
	}
	markets, err := svc.store.listPredictions(ctx, PredictionFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range markets {
		if m.Venue != VenuePolymarket {
			t.Errorf("unexpected venue %s", m.Venue)
		}
	}
}

func TestPublicScopeDirectoryAndProbe(t *testing.T) {
	for _, item := range loadDirectory().entries {
		if item.Category == CategoryEquities {
			t.Errorf("retired directory entry %s", item.ID)
			break
		}
	}
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if svc.ProbeConnector(t.Context(), ConnectorProbeRequest{Target: "alpaca"}).OK {
		t.Error("retired probe")
	}
	if _, n, err := svc.ingestPayloadAt(t.Context(), SourceConfig{Kind: KindFasedCloudNews}, []byte("[]"), 1700000000, 1700000000000); err == nil || n != 0 {
		t.Error("hosted source dispatch remains")
	}
}
