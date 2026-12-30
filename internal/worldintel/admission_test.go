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
