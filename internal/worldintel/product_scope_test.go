package worldintel

import "testing"

// Historical wire values used only by compatibility and rejection fixtures.
const (
	KindKalshi         = "kalshi"
	KindSECForm4       = "sec_form4"
	KindSEC8K          = "sec_8k"
	KindNASDAQHalts    = "nasdaq_halts"
	KindFasedCloudNews = "fased_cloud_news"
	KindAlpacaNewsWS   = "alpaca_news_ws"
	KindKalshiWS       = "kalshi_ws"
	KindXList          = "x_list"
	VenueKalshi        = "kalshi"
)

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
	markets, err := svc.store.listPredictions(ctx, PredictionFilter{}, nil)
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

func TestPublicScopeOfflineSourceRecovery(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	open := func() *Service {
		s, err := NewService(Config{DataDir: dir, FixtureMode: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	s := open()
	for id, kind := range map[string]string{"kalshi-open": "kalshi", "worldmonitor-local": KindSidecar, "saved-retired": "x_list"} {
		_, err := s.store.db.ExecContext(ctx, `INSERT INTO intel_sources
			(id,name,kind,endpoint,category,region,enabled,allow_localhost,built_in,last_sync_at,last_error)
			VALUES (?,?,?,'https://old.invalid',?,?,1,0,1,123,'offline')`, id, id, kind, CategoryMacro, RegionGlobal)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	for _, id := range []string{"kalshi-open", "worldmonitor-local", "saved-retired"} {
		if _, err := s.store.getSource(ctx, id); err == nil {
			t.Errorf("recovered retired source %s", id)
		}
		if _, err := s.ToggleSourceEnabled(ctx, id, true); err == nil {
			t.Errorf("activated %s", id)
		}
		if _, err := s.SaveSource(ctx, SourceInput{ID: id, Name: "Replacement", Kind: KindRSS, Endpoint: "https://example.org/feed", Category: CategoryMacro, Region: RegionGlobal}); err == nil {
			t.Errorf("replaced %s", id)
		}
		var n int
		if err := s.store.db.QueryRowContext(ctx, "SELECT count(*) FROM intel_sources WHERE id=? AND name=? AND last_sync_at=123 AND last_error='offline'", id, id).Scan(&n); err != nil || n != 1 {
			t.Errorf("lost historical record %s: count=%d err=%v", id, n, err)
		}
	}
	rows, err := s.store.listSources(ctx)
	if err != nil || len(rows) == 0 {
		t.Fatal("lost public sources", err)
	}
	for _, row := range rows {
		if row.ID == "worldmonitor-local" {
			t.Fatal("retired sidecar visible")
		}
	}
}

func TestPredictionCoverageBeforeLimit(t *testing.T) {
	svc, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	now := svc.now().Unix()
	var rows []PredictionMarket
	for i, stamp := range []int64{now + 3600, 0, now - 90000, now - 91000, now - 92000, now - 10} {
		id := string(rune('a' + i))
		rows = append(rows, PredictionMarket{ID: id, Venue: VenuePolymarket, Slug: id, Question: "Will inflation rise in Europe?", YesProb: .5, Volume24h: float64(100 - i), UpdatedAt: stamp})
	}
	if err := svc.store.upsertPredictions(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	for _, sports := range []bool{false, true} {
		got, err := svc.ListPredictions(t.Context(), PredictionFilter{Limit: 1, IncludeSports: sports})
		if err != nil || len(got.Markets) != 1 || got.Markets[0].ID != "f" {
			t.Errorf("current prediction displaced: %+v %v", got, err)
		}
	}
}
