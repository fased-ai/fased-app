package worldintel

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type stubRoundTripper func(*http.Request) (*http.Response, error)

func (f stubRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestEmbeddedWorldMonitorDirectoryIntegrityAndFilters(t *testing.T) {
	dir := loadDirectory()
	if dir.parseErr != nil {
		t.Fatalf("failed to load embedded directory: %v", dir.parseErr)
	}
	if len(dir.entries) < 1400 {
		t.Fatalf("expected >= 1400 directory feeds, got %d", len(dir.entries))
	}
	if len(dir.langs) < 40 {
		t.Fatalf("expected >= 40 languages in directory, got %d", len(dir.langs))
	}

	seenID := make(map[string]struct{}, len(dir.entries))
	seenURL := make(map[string]struct{}, len(dir.entries))
	for _, item := range dir.entries {
		if !safeIDPattern.MatchString(item.ID) {
			t.Fatalf("invalid directory id %q", item.ID)
		}
		if !strings.HasPrefix(item.URL, "https://") {
			t.Fatalf("non-HTTPS directory url %q", item.URL)
		}
		if _, dup := seenID[item.ID]; dup {
			t.Fatalf("duplicate directory id %q", item.ID)
		}
		seenID[item.ID] = struct{}{}
		canon := canonicalDirectoryURL(item.URL)
		if _, dup := seenURL[canon]; dup {
			t.Fatalf("duplicate directory url %q", canon)
		}
		seenURL[canon] = struct{}{}
	}

	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	ctx := context.Background()

	// Language filter (Spanish)
	esRes, err := svc.ListDirectory(ctx, DirectoryFilter{Lang: "es", Limit: 50})
	if err != nil {
		t.Fatalf("ListDirectory es: %v", err)
	}
	if esRes.Filtered == 0 {
		t.Fatalf("expected Spanish feeds in directory")
	}
	for _, item := range esRes.Items {
		if item.Lang != "es" {
			t.Fatalf("expected lang=es, got %q", item.Lang)
		}
	}

	// Telegram method filter
	tgRes, err := svc.ListDirectory(ctx, DirectoryFilter{Method: "telegram", Limit: 100})
	if err != nil {
		t.Fatalf("ListDirectory telegram: %v", err)
	}
	if tgRes.Filtered < 60 {
		t.Fatalf("expected >= 60 Telegram channels in directory, got %d", tgRes.Filtered)
	}

	// Enable a non-built-in directory feed and verify no duplicates on second enable.
	target := esRes.Items[0]
	saved, entry, err := svc.ToggleDirectoryEntry(ctx, target.ID, true)
	if err != nil {
		t.Fatalf("ToggleDirectoryEntry enable: %v", err)
	}
	if !saved.Enabled || !entry.Enabled {
		t.Fatalf("expected enabled=true, got saved=%v entry=%v", saved.Enabled, entry.Enabled)
	}
	beforeCount, _ := svc.ListSources(ctx)
	if _, _, err := svc.ToggleDirectoryEntry(ctx, target.ID, true); err != nil {
		t.Fatalf("second enable: %v", err)
	}
	afterCount, _ := svc.ListSources(ctx)
	if len(beforeCount) != len(afterCount) {
		t.Fatalf("expected zero duplicate sources, before=%d after=%d", len(beforeCount), len(afterCount))
	}

	// Bulk cap > 25 must fail cleanly.
	tooMany := make([]string, 26)
	for i := range tooMany {
		tooMany[i] = dir.entries[i].ID
	}
	if _, err := svc.BulkToggleDirectory(ctx, tooMany, true); err == nil {
		t.Fatalf("expected error for >25 bulk toggle")
	}
}

func TestResolveLiveVideoExtractionAndValidation(t *testing.T) {
	liveHTML := `<html><head><link rel="canonical" href="https://www.youtube.com/watch?v=gCNeDWCI0vo"></head><body>{"isLive":true,"videoId":"gCNeDWCI0vo"}</body></html>`
	hits := 0
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
			hits++
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(liveHTML)),
				Header:     make(http.Header),
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// Reset cache before test.
	liveVideoCacheMu.Lock()
	liveVideoCache = make(map[string]cachedLiveVideo)
	liveVideoCacheMu.Unlock()

	if _, err := svc.ResolveLiveVideo(context.Background(), "not-a-channel"); err == nil {
		t.Fatalf("expected invalid channel id error")
	}

	res1, err := svc.ResolveLiveVideo(context.Background(), "UCNye-wNBqNL5ZzHSJj3l8Bg")
	if err != nil {
		t.Fatalf("ResolveLiveVideo: %v", err)
	}
	if !res1.Live || res1.VideoID != "gCNeDWCI0vo" || !strings.HasPrefix(res1.EmbedURL, "https://www.youtube-nocookie.com/embed/gCNeDWCI0vo") {
		t.Fatalf("unexpected live video resolution: %+v", res1)
	}
	// Second call must hit in-memory cache.
	res2, err := svc.ResolveLiveVideo(context.Background(), "UCNye-wNBqNL5ZzHSJj3l8Bg")
	if err != nil || res2.VideoID != "gCNeDWCI0vo" || hits != 1 {
		t.Fatalf("expected cached hit count=1, got hits=%d res=%+v err=%v", hits, res2, err)
	}

	if _, ok := ExtractLiveYouTubeVideoID(`<html><link rel="canonical" href="https://www.youtube.com/watch?v=abc12345678"></html>`); ok {
		t.Fatalf("expected non-live HTML to return ok=false")
	}

	// Regression: YouTube /live pages place canonical/isLive around ~900 KiB; verify 2 MiB reader captures it.
	if liveVideoMaxBytes < 2*1024*1024 {
		t.Fatalf("expected liveVideoMaxBytes >= 2 MiB, got %d", liveVideoMaxBytes)
	}
	bigHTML := strings.Repeat("x", 920*1024) + liveHTML
	if vid, ok := ExtractLiveYouTubeVideoID(bigHTML); !ok || vid != "gCNeDWCI0vo" {
		t.Fatalf("expected >900 KiB YouTube live HTML to extract videoId, got ok=%v vid=%q", ok, vid)
	}
}
