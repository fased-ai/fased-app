package worldintel

import (
	"context"
	"strconv"
	"testing"
)

func TestPR6D1ExpandedWorldMonitorCatalogIntegrity(t *testing.T) {
	sources := DefaultSources()
	if len(sources) < 95 {
		t.Fatalf("expected >= 95 curated built-in sources, got %d", len(sources))
	}
	byID := make(map[string]SourceConfig, len(sources))
	for _, src := range sources {
		if _, dup := byID[src.ID]; dup {
			t.Fatalf("duplicate built-in source ID %q", src.ID)
		}
		if src.Enabled {
			t.Fatalf("built-in source %q must start disabled (0-by-default)", src.ID)
		}
		en := src.Enabled
		if _, err := ValidateSourceInput(SourceInput{
			ID:              src.ID,
			Name:            src.Name,
			Kind:            src.Kind,
			Endpoint:        src.Endpoint,
			Category:        src.Category,
			Region:          src.Region,
			Lane:            src.Lane,
			PackID:          src.PackID,
			Tier:            src.Tier,
			SourceType:      src.SourceType,
			PropagandaRisk:  src.PropagandaRisk,
			PollIntervalSec: src.PollIntervalSec,
			Enabled:         &en,
			AllowLocalhost:  src.AllowLocalhost,
		}); err != nil {
			t.Fatalf("built-in source %q failed validation: %v", src.ID, err)
		}
		byID[src.ID] = src
	}

	// Verify every source ID referenced in every pack resolves cleanly.
	packs := CuratedSourcePacks()
	if len(packs) < 11 {
		t.Fatalf("expected >= 11 curated packs, got %d", len(packs))
	}
	for _, pk := range packs {
		if len(pk.SourceIDs) == 0 {
			t.Fatalf("pack %q has no sources", pk.ID)
		}
		for _, sid := range pk.SourceIDs {
			if _, ok := byID[sid]; !ok {
				t.Fatalf("pack %q references unknown source ID %q", pk.ID, sid)
			}
		}
	}

	// Verify all 65 curated X accounts have unique handles & valid numeric accountIds.
	xAccounts := CuratedXAccounts()
	if len(xAccounts) != 65 {
		t.Fatalf("expected 65 curated X accounts, got %d", len(xAccounts))
	}
	seenXID := map[string]bool{}
	for _, xa := range xAccounts {
		if xa.Handle == "" || xa.AccountID == "" {
			t.Fatalf("incomplete X account entry: %+v", xa)
		}
		if _, err := strconv.ParseUint(xa.AccountID, 10, 64); err != nil {
			t.Fatalf("invalid numeric X accountId %q for @%s: %v", xa.AccountID, xa.Handle, err)
		}
		if seenXID[xa.AccountID] {
			t.Fatalf("duplicate X accountId %q", xa.AccountID)
		}
		seenXID[xa.AccountID] = true
	}

	// Verify ToggleSourceEnabled preserves metadata cleanly.
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	ctx := context.Background()
	toggled, err := svc.ToggleSourceEnabled(ctx, "oilprice-main", true)
	if err != nil {
		t.Fatalf("ToggleSourceEnabled enable: %v", err)
	}
	if !toggled.Enabled || toggled.PackID != "commodities-metals" || toggled.PollIntervalSec != 240 {
		t.Fatalf("unexpected toggled source state: %+v", toggled)
	}
	toggledOff, err := svc.ToggleSourceEnabled(ctx, "oilprice-main", false)
	if err != nil || toggledOff.Enabled {
		t.Fatalf("ToggleSourceEnabled disable failed: %+v err=%v", toggledOff, err)
	}
}
