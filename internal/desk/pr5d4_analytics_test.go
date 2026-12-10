package desk

import (
	"testing"
	"time"
)

func TestPR5D4JournalAnalyticsCRUDAndScreenshots(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 14, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	shot := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	e1, err := svc.CreateJournalEntry(t.Context(), JournalCreateInput{
		ID:          "pr5d4-win-1",
		Source:      "hyperliquid",
		Venue:       "hyperliquid",
		Symbol:      "BTC",
		Side:        "long",
		EntryPrice:  50000,
		ExitPrice:   51000,
		StopPrice:   49500,
		TargetPrice: 51500,
		Quantity:    0.5,
		FeeUSD:      4.5,
		PnLUSD:      495.5,
		PnLR:        2.0,
		MAEUSD:      40,
		MFEUSD:      610,
		SetupTag:    "breakout",
		Tags:        []string{"btc", "trend"},
		Lesson:      "Hold winners through 2R target.",
		Screenshots: []string{shot},
		CreatedAt:   now.Add(-2 * time.Hour).UnixMilli(),
		ClosedAt:    now.Add(-1 * time.Hour).UnixMilli(),
	})
	if err != nil || e1.ClosedAt == 0 || len(e1.Screenshots) != 1 || e1.MFEUSD != 610 {
		t.Fatalf("CreateJournalEntry failed: %+v err=%v", e1, err)
	}

	_, err = svc.CreateJournalEntry(t.Context(), JournalCreateInput{
		ID:         "pr5d4-loss-1",
		Source:     "paper",
		Venue:      "paper",
		Symbol:     "BONK",
		Side:       "short",
		EntryPrice: 0.000042,
		ExitPrice:  0.000046,
		Quantity:   1000000,
		FeeUSD:     1.2,
		PnLUSD:     -5.2,
		PnLR:       -1.0,
		MAEUSD:     6.5,
		MFEUSD:     1.0,
		SetupTag:   "fade",
		CreatedAt:  now.Add(-30 * time.Minute).UnixMilli(),
		ClosedAt:   now.UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Patch lesson, notes, and screenshots on existing row cleanly.
	updatedLesson := "Wait for 15m close confirmation"
	setupV2 := "breakout-v2"
	tagsV2 := []string{"btc", "a-plus"}
	notesV2 := "Clean execution"
	patched, err := svc.AnnotateJournalEntry(t.Context(), e1.ID, JournalAnnotateInput{
		SetupTag: &setupV2,
		Tags:     &tagsV2,
		Notes:    &notesV2,
		Lesson:   &updatedLesson,
	})
	if err != nil || patched.Lesson != updatedLesson || patched.SetupTag != "breakout-v2" || len(patched.Screenshots) != 1 {
		t.Fatalf("AnnotateJournalEntry failed: %+v err=%v", patched, err)
	}

	// Reject malformed screenshot payloads.
	badShot := []string{"https://evil.example.com/pic.png"}
	if _, err := svc.AnnotateJournalEntry(t.Context(), e1.ID, JournalAnnotateInput{
		Screenshots: &badShot,
	}); err == nil {
		t.Fatal("expected non-data-URL screenshot to be rejected")
	}

	// Aggregate analytics.
	analysis, err := svc.AnalyzeJournal(t.Context(), JournalFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if analysis.TotalTrades != 2 || analysis.Wins != 1 || analysis.Losses != 1 || analysis.MaxDrawdownPct >= 10 {
		t.Fatalf("unexpected analysis: %+v", analysis)
	}
	if len(analysis.BySetup) != 2 || len(analysis.BySide) != 2 || len(analysis.ByHourUTC) != 2 {
		t.Fatalf("expected setup/side/hour buckets, got %+v", analysis)
	}

	// Delete entry and confirm removal.
	if err := svc.DeleteJournalEntry(t.Context(), "pr5d4-loss-1"); err != nil {
		t.Fatalf("DeleteJournalEntry failed: %v", err)
	}
	if err := svc.DeleteJournalEntry(t.Context(), "pr5d4-loss-1"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound on double delete, got %v", err)
	}
}
