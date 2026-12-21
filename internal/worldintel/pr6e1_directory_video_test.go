package worldintel

import (
	"context"
	"strings"
	"testing"
)

func TestEmbeddedFeedDirectoryIntegrityAndFilters(t *testing.T) {
	dir := loadDirectory()
	if dir.parseErr != nil {
		t.Fatalf("failed to load embedded directory: %v", dir.parseErr)
	}
	if len(dir.entries) != 1256 {
		t.Fatalf("expected 1256 approved directory feeds, got %d", len(dir.entries))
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
