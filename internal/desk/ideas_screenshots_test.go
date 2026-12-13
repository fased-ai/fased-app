package desk

import (
	"context"
	"strings"
	"testing"
)

func TestDeskIdeasScreenshotsPersistenceAndBounds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := openStore(dir, nil)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	t.Cleanup(func() { _ = st.close() })

	validShot := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	rec, err := st.saveIdea(context.Background(), IdeaInput{
		Venue:       "hyperliquid",
		Symbol:      "BTC",
		Bias:        "long",
		Status:      "watching",
		Title:       "BTC 1h Snapshot Setup",
		Thesis:      "Captured from chart snapshot compositor",
		EntryPrice:  48250,
		Timeframe:   "1h",
		Tags:        []string{"snapshot", "chart"},
		Screenshots: []string{validShot},
	}, 1_765_000_000)
	if err != nil {
		t.Fatalf("saveIdea valid screenshot: %v", err)
	}
	if len(rec.Screenshots) != 1 || rec.Screenshots[0] != validShot {
		t.Fatalf("unexpected saved screenshots: %+v", rec.Screenshots)
	}

	list, err := st.listIdeas(context.Background(), "all", "BTC", 10)
	if err != nil {
		t.Fatalf("listIdeas: %v", err)
	}
	if len(list) != 1 || len(list[0].Screenshots) != 1 || list[0].Screenshots[0] != validShot {
		t.Fatalf("expected persisted screenshot in listIdeas, got %+v", list)
	}

	if _, err := st.saveIdea(context.Background(), IdeaInput{
		Symbol:      "BTC",
		Title:       "Invalid SVG",
		Screenshots: []string{"data:image/svg+xml;base64,PHN2Zz4="},
	}, 1_765_000_010); err == nil {
		t.Fatalf("expected SVG data URL screenshot to be rejected")
	}

	oversized := "data:image/png;base64," + strings.Repeat("A", maxJournalScreenshotBytes+10)
	if _, err := st.saveIdea(context.Background(), IdeaInput{
		Symbol:      "BTC",
		Title:       "Oversized",
		Screenshots: []string{oversized},
	}, 1_765_000_020); err == nil {
		t.Fatalf("expected oversized screenshot to be rejected")
	}
}
