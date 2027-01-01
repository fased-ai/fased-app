package worldintel

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewsSharedRetry(t *testing.T) {
	ctx := t.Context()
	base := time.Unix(1800000000, 0)
	now := base
	dir := t.TempDir()
	var calls atomic.Int32
	start := func() *Service {
		s, err := NewService(Config{DataDir: dir, Now: func() time.Time { return now }, HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if calls.Add(1) == 1 {
				return httpResp(503, "unavailable"), nil
			}
			return httpResp(304, ""), nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := start()
	if _, err := s.ToggleSourceEnabled(ctx, "fed-press", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SyncDue(ctx); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = start()
	defer s.Close()
	for _, sec := range []int64{20, 65, 338, 339} {
		now = base.Add(time.Duration(sec) * time.Second)
		if _, err := s.SyncFastLane(ctx, []int64{now.Unix()}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SyncDue(ctx); err != nil {
			t.Fatal(err)
		}
		src, err := s.store.getSource(ctx, "fed-press")
		if err != nil {
			t.Fatal(err)
		}
		if sec < 339 && (calls.Load() != 1 || src.NextRetryAt != base.Unix()+339 || src.ConsecutiveFailures != 1) {
			t.Errorf("at %ds: %d calls, delay %d", sec, calls.Load(), src.NextRetryAt-base.Unix())
		}
		if sec == 339 && (calls.Load() != 2 || src.NextRetryAt != 0 || src.ConsecutiveFailures != 0) {
			t.Errorf("recovery %d calls, failures %d", calls.Load(), src.ConsecutiveFailures)
		}
	}
}

func TestNewsOverlappingPollers(t *testing.T) {
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return httpResp(503, ""), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.ToggleSourceEnabled(t.Context(), "fed-press", true); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); s.SyncDue(t.Context()) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("not started")
	}
	_, err = s.SyncFastLane(t.Context(), []int64{time.Now().Unix()})
	close(release)
	<-done
	if err != nil || calls.Load() != 1 {
		t.Errorf("overlap: %d calls, %v", calls.Load(), err)
	}
}

func TestNewsCorrection(t *testing.T) {
	now := time.Now().UTC()
	dir := t.TempDir()
	s, err := NewService(Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	src := SourceConfig{ID: "headline-wire", Name: "First wire", Kind: KindRSS, Endpoint: "https://one.example/news", Category: CategoryMacro, Tier: TierWire}
	ev := IntelEvent{ID: "stable", SourceID: src.ID, SourceName: src.Name, Title: "Federal Reserve confirms updated policy rate decision", Summary: "Rate increases by 25 basis points.", PublishedAt: now.Unix() - 300, URL: "https://one.example/rates", Category: CategoryMacro}
	for i, want := range []int{1, 1, 0, 1, 0} {
		if i > 0 {
			s.Close()
			s, err = NewService(Config{DataDir: dir})
			if err != nil {
				t.Fatal(err)
			}
		}
		if i == 1 {
			ev.PublishedAt = now.Unix()
			ev.Summary = "Correction: rate unchanged."
		}
		if i == 3 {
			ev.Title += " after review"
			ev.ID = makeEventID(src.ID, ev.URL, ev.Title)
			ev.Summary = "Revised statement on the policy rate."
		}
		n, _, e := s.scoreAndStoreEventsWithSource(t.Context(), src, []IntelEvent{ev}, true, "", now.UnixMilli()+int64(i)*1000)
		if n != want || e != nil {
			t.Errorf("revision %d: got %d want %d, %v", i, n, want, e)
		}
	}
	out, e := s.ListEvents(t.Context(), EventFilter{Limit: 10})
	if e != nil || len(out) != 3 {
		t.Fatalf("events=%d %v", len(out), e)
	}
	if out[0].ID == out[1].ID || out[0].StoryID == out[1].StoryID || out[0].StoryID == out[2].StoryID || out[1].StoryID == out[2].StoryID || out[0].Summary == out[1].Summary {
		t.Error("original or its correction lost")
	}
	for _, v := range out {
		if v.PublishedAt != now.Unix()-300 || v.SourceID != src.ID || !v.Untrusted {
			t.Error("revision lost time or attribution")
		}
	}
}

func TestNewsAIAdmission(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	s, err := NewService(Config{DataDir: t.TempDir(), LocalTriageWire: roundTripFunc(func(*http.Request) (*http.Response, error) { calls.Add(1); return httpResp(503, ""), nil }), AIComplete: func(_ context.Context, req AICompleteRequest) (AICompleteResult, error) {
		calls.Add(1)
		time.Sleep(10 * time.Millisecond)
		if req.MaxTokens == 350 {
			return AICompleteResult{}, errors.New("failed")
		}
		return AICompleteResult{Text: `{"title":"Noticia de la Reserva Federal","summary":"Resumen."}`}, nil
	}, CloudTriage: func(context.Context, string, CanonicalStory) (NewsAnalysis, error) {
		calls.Add(1)
		return NewsAnalysis{}, errors.New("unavailable")
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.SaveStage2Config(ctx, Stage2Config{Enabled: true, Provider: "openai", LocalEnabled: true, LocalEndpoint: "http://127.0.0.1:11434/v1", LocalModel: "test", AutoTriage: true, MaxAutoTriagePerHour: 1, EscalateToCloud: true, EscalateThreshold: 50})
	if err != nil {
		t.Fatal(err)
	}
	id := "story-one"
	s.ring.seed([]CanonicalStory{{StoryID: id, Title: "Federal Reserve announces economic policy changes", LastSeenMs: time.Now().UnixMilli(), Credibility: 99, Importance: 99}})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			_, e := s.TranslateItem(ctx, TranslateRequest{StoryID: id, TargetLang: "es"})
			if e != nil {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	if n := calls.Swap(0); n != 1 {
		t.Errorf("translations %d", n)
	}
	jobs := make(chan string)
	worker, cancel := context.WithCancel(ctx)
	wg.Go(func() { s.runAutoTriageLoop(worker, jobs) })
	jobs <- id
	s.ring.seed([]CanonicalStory{{StoryID: "another", Title: "Federal Reserve publishes report on economic activity", LastSeenMs: time.Now().UnixMilli(), Credibility: 99, Importance: 99}})
	jobs <- "another"
	cancel()
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Errorf("one allowed attempt made %d calls", n)
	}
}

func TestNewsRetryAfter(t *testing.T) {
	now := time.Unix(1800000000, 0)
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, HTTPTransport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		resp := httpResp(503, "")
		resp.Header.Set("Retry-After", "3601")
		return resp, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	if _, err = s.ToggleSourceEnabled(ctx, "fed-press", true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SyncFastLane(ctx, []int64{now.Unix()}); err != nil {
		t.Fatal(err)
	}
	src, err := s.store.getSource(ctx, "fed-press")
	if err != nil || src.NextRetryAt != now.Unix()+3601 {
		t.Fatalf("deadline %d %v", src.NextRetryAt, err)
	}
}

func TestNewsBudgetAndCachedSummary(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	s, err := NewService(Config{DataDir: t.TempDir(), AIComplete: func(_ context.Context, req AICompleteRequest) (AICompleteResult, error) {
		calls.Add(1)
		time.Sleep(5 * time.Millisecond)
		return AICompleteResult{Text: `{"thesis":"Rates changed","materiality":80,"surprise":65,"horizon":"1h","invalidation":"revision","action":"watch"}`, Provider: "local"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.SaveStage2Config(ctx, Stage2Config{Enabled: true, Provider: "local", AutoTriage: true, MaxAutoTriagePerHour: 1}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second"} {
		s.ring.seed([]CanonicalStory{{StoryID: id, Title: "Federal Reserve announces updated policy rate", LastSeenMs: time.Now().UnixMilli(), Credibility: 99, Importance: 99}})
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if a, e := s.TriageStory(ctx, "first", false); e != nil || a.Thesis != "Rates changed" {
				t.Errorf("summary %v %v", a.Provider, e)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Error("duplicate summaries", calls.Load())
	}
	var budget attemptBudget
	_, err = s.triageStory(ctx, "first", false, &budget)
	if err != nil || budget.used != 0 {
		t.Error("cached story charged")
	}
	if !budget.take(s.now(), 1) {
		t.Fatal("no allowance")
	}
	if _, err = s.triageStory(ctx, "second", false, &budget); err == nil {
		t.Error("exhausted budget recorded a result")
	}
	if _, ok, _ := s.GetAnalysis(ctx, "second"); ok {
		t.Error("skipped analysis cached")
	}
	if !budget.take(s.now().Add(time.Hour), 1) {
		t.Error("no hourly reset")
	}
}

func TestNewsOriginsAfterRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := NewService(Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	for i, name := range []string{"Reuters", "Bloomberg", "BBC", "Financial Times"} {
		if i == 2 {
			s.Close()
			s, err = NewService(Config{DataDir: dir})
			if err != nil {
				t.Fatal(err)
			}
		}
		src := SourceConfig{ID: name, Name: name, Kind: KindRSS, Category: CategoryMacro, Tier: TierWire}
		ev := IntelEvent{ID: name, SourceID: name, SourceName: name, Title: "Federal Reserve releases interest rate policy statement", Summary: "Wire coverage", URL: "https://example.org/first"}
		if i > 0 {
			ev.Summary = "Our own report"
			ev.URL = "https://example.org/second"
		}
		if i == 2 {
			ev.URL = "https://example.org/copy"
		}
		if i == 3 {
			ev.Summary = "Same link, different lead"
			ev.URL += "?utm_source=other"
		}
		if _, _, err = s.scoreAndStoreEventsWithSource(t.Context(), src, []IntelEvent{ev}, true, "", time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	cards, err := s.ListSourceScorecards(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cards {
		if (c.SourceID == "BBC" || c.SourceID == "Financial Times") && c.CorroborationRate != 0 {
			t.Error("copy credited to", c.SourceID)
		}
	}
	st, err := s.ListStories(t.Context(), StoryFilter{})
	if err != nil || len(st) != 1 || st[0].UniquePublishers != 2 || st[0].MentionCount != 4 {
		t.Fatalf("corroboration %v %v", st, err)
	}
}

func TestNewsFailedCommitRetry(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		r := httpResp(200, `<rss version="2.0"><channel><title>News</title><item><title>Federal Reserve confirms updated policy rate decision</title><link>https://example.org/decision</link><description>Policy rate increases by 25 basis points</description></item></channel></rss>`)
		r.Header.Set("ETag", "revision-one")
		return r, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.ToggleSourceEnabled(ctx, "fed-press", true); err != nil {
		t.Fatal(err)
	}
	ch, stop := s.Subscribe(StreamFilter{})
	defer stop()
	exec := func(q string) {
		t.Helper()
		if _, err := s.store.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for _, failure := range []struct{ target, action string }{
		{"BEFORE INSERT ON news_raw_items", "ABORT,'test rollback'"},
		{"BEFORE UPDATE OF etag ON intel_sources", "ABORT,'test rollback'"},
		{"BEFORE INSERT ON news_raw_items", "IGNORE"},
		{"BEFORE INSERT ON news_stories", "IGNORE"},
		{"BEFORE INSERT ON intel_events", "IGNORE"},
		{"BEFORE INSERT ON news_source_stats", "IGNORE"},
		{"BEFORE UPDATE OF etag ON intel_sources", "IGNORE"},
	} {
		exec("CREATE TRIGGER fail_ingest " + failure.target + " BEGIN SELECT RAISE(" + failure.action + "); END")
		_, res, err := s.RetrySource(ctx, "fed-press")
		exec("DROP TRIGGER fail_ingest")
		if err != nil || len(res.Errors) != 1 {
			t.Fatalf("expected injected write failure for %v: %+v %v", failure, res, err)
		}
		var n int
		if err = s.store.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM news_raw_items) + (SELECT count(*) FROM news_stories)
			+ (SELECT count(*) FROM intel_events) + (SELECT count(*) FROM news_source_stats)`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		src, err := s.store.getSource(ctx, "fed-press")
		if err != nil || src.ETag != "" || n != 0 || len(ch) != 0 || len(s.ring.query(StoryFilter{}, s.now().UnixMilli())) != 0 {
			t.Errorf("uncommitted state after %v: rows=%d events=%d tag=%q error=%v", failure, n, len(ch), src.ETag, err)
		}
	}
	src, res, err := s.RetrySource(ctx, "fed-press")
	if err != nil || res.EventCount != 1 || src.ETag != "revision-one" {
		t.Fatalf("lost retry: %+v %v tag=%q", res, err, src.ETag)
	}
	if _, res, err = s.RetrySource(ctx, "fed-press"); err != nil || res.EventCount != 0 || len(res.Errors) > 0 {
		t.Fatalf("duplicate retry: %+v %v", res, err)
	}
	// The raw layer deliberately allows exact replays but not another receipt
	// reusing the same ID. Neither can replace the original.
	var original RawNewsItem
	if err := s.store.db.QueryRowContext(ctx, "SELECT id,source_id,body_sha256 FROM news_raw_items").Scan(&original.ID, &original.SourceID, &original.BodySHA256); err != nil {
		t.Fatal(err)
	}
	replay := func(item RawNewsItem) error {
		return s.store.upsertRawItems(ctx, []RawNewsItem{item}, s.now().UnixMilli())
	}
	if err := replay(original); err != nil {
		t.Fatal(err)
	}
	conflict := original
	conflict.BodySHA256 += "-changed"
	if err := replay(conflict); err == nil {
		t.Fatal("accepted a different body under the original receipt")
	}
	conflict = original
	conflict.SourceID = "different-source"
	if err := replay(conflict); err == nil {
		t.Fatal("accepted another source under the original receipt")
	}
	// A failed syndicated copy must not mutate the already committed lead.
	stories := s.ring.query(StoryFilter{}, s.now().UnixMilli())
	if len(stories) != 1 {
		t.Fatalf("expected a single lead, got %d", len(stories))
	}
	lead := stories[0]
	copySrc := SourceConfig{ID: "second", Name: "Second wire", Kind: KindRSS, Endpoint: "https://second.example/rss", Tier: TierWire}
	item := IntelEvent{ID: "copy", SourceID: copySrc.ID, SourceName: copySrc.Name, Title: lead.Title, Summary: lead.Summary, URL: "https://second.example/copy", PublishedAt: lead.PublishedAt, Category: CategoryMacro}
	ingest := func() (int, error) {
		n, _, err := s.scoreAndStoreEventsWithSource(ctx, copySrc, []IntelEvent{item}, true, "", s.now().UnixMilli())
		return n, err
	}
	exec("CREATE TRIGGER fail_copy BEFORE INSERT ON news_raw_items BEGIN SELECT RAISE(ABORT,'test rollback'); END")
	if _, err := ingest(); err == nil {
		t.Fatal("expected rejected copy")
	}
	exec("DROP TRIGGER fail_copy")
	if got, ok := s.ring.get(lead.StoryID, s.now().UnixMilli()); !ok || got.MentionCount != 1 || len(got.EventIDs) != 1 {
		t.Fatalf("tentative copy leaked: %+v", got)
	}
	if n, err := ingest(); n != 1 || err != nil {
		t.Fatalf("retry copy: %d %v", n, err)
	}
	if got, ok := s.ring.get(lead.StoryID, s.now().UnixMilli()); !ok || got.MentionCount != 2 || got.UniquePublishers != 1 {
		t.Fatalf("copy counted as independent: %+v", got)
	}

}

func TestNewsRetractionRecovery(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	now := time.Unix(1800000000, 0)
	open := func() *Service {
		s, e := NewService(Config{DataDir: dir, Now: func() time.Time { return now }})
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	s := open()
	defer func() { s.Close() }()
	src := SourceConfig{ID: "wire", Name: "Central bank", Kind: KindRSS, Endpoint: "https://wire.example/feed", Category: CategoryMacro, Tier: TierWire, Lane: LaneFast}
	ch, stop := s.Subscribe(StreamFilter{})
	defer stop()
	ingest := func(title string) (int, error) {
		now = now.Add(time.Second)
		events, e := ParseRSSOrAtom([]byte(`<rss version="2.0"><channel><title>Wire</title><item><title>`+title+`</title><link>https://wire.example/policy</link></item></channel></rss>`), src, now.Unix())
		if e != nil || len(events) != 1 {
			t.Fatalf("feed %v: %v", events, e)
		}
		n, _, e := s.scoreAndStoreEventsWithSource(ctx, src, events, true, "", now.UnixMilli())
		return n, e
	}
	original := "Federal Reserve announces policy rate increase on Wednesday"
	correction := "Correction: Federal Reserve announces no policy rate increase on Wednesday"
	withdrawn := "Retraction: Federal Reserve policy rate report withdrawn by publisher"
	receive := func(title string) StreamEvent {
		t.Helper()
		if n, e := ingest(title); e != nil || n != 1 || len(ch) != 1 {
			t.Fatalf("ingest %q count=%d published=%d error=%v", title, n, len(ch), e)
		}
		return <-ch
	}
	first := receive(original)
	checkpoint := OutcomeCheckpointInput{StoryID: first.Story.StoryID, SourceID: src.ID, Symbol: "BTC", EntryPrice: 100, EntryAt: now.Unix()}
	if err := s.EnqueueOutcomeCheckpoint(ctx, checkpoint); err != nil {
		t.Fatal(err)
	}
	second := receive(correction)
	if second.Event.Urgency != 0 || second.Event.Phase != PhaseCorrected || second.Event.RevisionNumber() != 1 || second.Event.RootEventID() != first.Event.ID || second.Story.RootStoryID() != first.Story.StoryID {
		t.Fatal("unstable correction identity")
	}
	if err := s.EnqueueOutcomeCheckpoint(ctx, checkpoint); err != nil {
		t.Fatal(err)
	}
	if list, err := s.ListOutcomeCheckpoints(ctx, 5); err != nil || len(list) != 0 {
		t.Fatal("stale outcome available", list, err)
	}
	stop()
	s.Close()
	s = open()
	ch, stop = s.Subscribe(StreamFilter{})
	defer stop()
	if err := s.SaveAnalysis(ctx, NewsAnalysis{StoryID: second.Story.StoryID, Thesis: "superseded"}); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string) {
		if _, e := s.store.db.ExecContext(ctx, sql); e != nil {
			t.Fatal(e)
		}
	}
	exec("CREATE TRIGGER reject_withdrawal AFTER INSERT ON news_revisions BEGIN SELECT RAISE(ABORT,'retry'); END")
	if n, e := ingest(withdrawn); n != 0 || e == nil || len(ch) != 0 {
		t.Fatal("published despite rollback")
	}
	exec("DROP TRIGGER reject_withdrawal")
	if _, ok, e := s.GetAnalysis(ctx, second.Story.StoryID); !ok || e != nil {
		t.Fatal("rollback lost valid analysis")
	}
	final := receive(withdrawn)
	if final.Type != "event" || final.Event.RevisionNumber() != 2 || final.Event.RootEventID() != first.Event.ID || final.Story.RootStoryID() != first.Story.StoryID {
		t.Fatal("retry or restart changed root/version")
	}
	if e := s.SaveAnalysis(ctx, NewsAnalysis{StoryID: second.Story.StoryID, Thesis: "delayed"}); e == nil {
		t.Fatal("late thesis committed")
	}
	if final.Story.Phase != "retracted" || !final.Story.IsHistorical || !final.Event.IsHistorical || final.Event.Urgency != 0 {
		t.Errorf("actionable retraction: phase=%s urgency=%v", final.Story.Phase, final.Event.Urgency)
	}
	for pass := 0; pass < 2; pass++ {
		if pass == 1 {
			s.Close()
			s = open()
		}
		for _, title := range []string{withdrawn, original, correction} {
			if n, e := ingest(title); e != nil || n != 0 {
				t.Fatal("redelivered revision", n, e)
			}
		}
		stories, e := s.ListStories(ctx, StoryFilter{})
		if e != nil || len(stories) != 1 || stories[0].RootStoryID() != first.Story.StoryID || stories[0].Phase != "retracted" {
			t.Errorf("pass %d: %d visible stories, expected one withdrawal, %v", pass, len(stories), e)
		}
		all, e := s.ListEvents(ctx, EventFilter{})
		if e != nil || len(all) != 3 {
			t.Fatal("lost evidence", len(all), e)
		}
		for _, v := range all {
			if !v.IsHistorical || v.RootEventID() != first.Event.ID || v.RevisionNumber() != map[string]int64{original: 0, correction: 1, withdrawn: 2}[v.Title] || v.PublishedAt != first.Event.PublishedAt {
				t.Errorf("live or misdated: %s %s", v.ID, v.Phase)
			}
		}
		active, e := s.ListEvents(ctx, EventFilter{SignalOnly: true})
		if e != nil || len(active) != 0 {
			t.Errorf("found %d withdrawn signals: %v", len(active), e)
		}
		if _, ok, e := s.GetAnalysis(ctx, second.Story.StoryID); ok || e != nil {
			t.Error("stale thesis still available")
		}
		if _, e := s.TriageStory(ctx, final.Story.StoryID, true); e == nil {
			t.Error("forced triage bypassed withdrawal")
		}
	}
	// A delayed copy from another source and an unseen stale edition cannot
	// restore the signal. A report about a withdrawal isn't itself one.
	late, unsub := s.Subscribe(StreamFilter{})
	defer unsub()
	copySrc := SourceConfig{ID: "secondary", Name: "Second publisher", Kind: KindRSS, Endpoint: "https://other.example/rss", Lane: LaneFast}
	copyEv := IntelEvent{ID: "copy", SourceID: copySrc.ID, SourceName: copySrc.Name, Title: original, URL: "https://other.example/copy", Lane: LaneFast}
	if _, _, err := s.scoreAndStoreEventsWithSource(ctx, copySrc, []IntelEvent{copyEv}, true, "", now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := ingest(original + " in Washington"); err != nil {
		t.Fatal(err)
	}
	active, err := s.ListEvents(ctx, EventFilter{SignalOnly: true})
	if err != nil || len(active) != 0 || len(late) != 0 {
		t.Fatalf("late evidence restored signals=%d deliveries=%d err=%v", len(active), len(late), err)
	}
	if isWithdrawal("Regulator denies retraction: policy unchanged") {
		t.Fatal("misclassified report about withdrawal")
	}
}

func TestNewsSummaryWithdrawal(t *testing.T) {
	src := SourceConfig{ID: "wire", Name: "Wire", Kind: KindRSS, Endpoint: "https://www.federalreserve.gov/feed"}
	events, err := ParseRSSOrAtom([]byte(`<rss version="2.0"><channel><title>Wire</title><item><title>Federal Reserve policy decision</title><link>https://www.federalreserve.gov/a</link><pubDate>2026-11-20T09:00:00Z</pubDate><description>Retraction: original report withdrawn</description></item></channel></rss>`), src, time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC).Unix())
	if err != nil || len(events) != 1 || !isWithdrawal(events[0].Summary) {
		t.Fatalf("lost withdrawal in short RSS feed: %v %v", events, err)
	}
}
