package desk

import (
	"context"
	"testing"
	"time"
)

func TestJournalCSVImportDeduplicationAndAnnotationPersistence(t *testing.T) {
	t.Parallel()
	now := time.Unix(1796000000, 0)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// 1. Import mixed Hyperliquid + broker CSV rows cleanly.
	csvBody := `time,coin,dir,px,sz,closedPnl,fee,setup,tags,notes
2026-12-01 10:00:00,BTC-USDC,Close Long,48200.5,0.5,420.25,4.10,VWAP Breakout,"breakout, momentum","Strong open drive"
2026-12-02 14:30:00,SOL,Close Short,192.0,10,-115.50,1.20,Mean Reversion,mean-rev,"Stopped above VWAP"
2026-12-03 09:15:00,ETH,Open Long,3100,1,0,0.80,,scalp,`

	res, err := svc.ImportJournalCSV(context.Background(), JournalImportInput{
		CSV:      csvBody,
		Venue:    "hyperliquid",
		SetupTag: "default-setup",
		Tags:     []string{"pr4e"},
	})
	if err != nil {
		t.Fatalf("ImportJournalCSV failed: %v", err)
	}
	if res.Imported != 3 || res.Skipped != 0 || len(res.Entries) != 3 {
		t.Fatalf("unexpected CSV import result: %+v", res)
	}
	if res.Entries[0].Outcome != OutcomeClosedWin || res.Entries[0].Symbol != "BTC" || res.Entries[0].SetupTag != "vwap-breakout" {
		t.Fatalf("unexpected row 0 entry: %+v", res.Entries[0])
	}
	if res.Entries[1].Outcome != OutcomeClosedLoss || res.Entries[1].Side != "SELL" {
		t.Fatalf("unexpected row 1 entry: %+v", res.Entries[1])
	}
	if res.Entries[2].SetupTag != "default-setup" || res.Entries[2].Outcome != OutcomeClosedFlat {
		t.Fatalf("unexpected row 2 fallback setup/outcome: %+v", res.Entries[2])
	}

	// 2. Annotate row 0 with custom setup/tags/notes.
	setupTag := "A+ Opening Drive"
	tags := []string{"trend", "High Vol", "trend"}
	notes := "Held through pullback cleanly"
	annotated, err := svc.AnnotateJournalEntry(context.Background(), res.Entries[0].ID, JournalAnnotateInput{
		SetupTag: &setupTag,
		Tags:     &tags,
		Notes:    &notes,
	})
	if err != nil {
		t.Fatalf("AnnotateJournalEntry failed: %v", err)
	}
	if annotated.SetupTag != "a-opening-drive" || len(annotated.Tags) != 2 || annotated.Notes != "Held through pullback cleanly" {
		t.Fatalf("unexpected annotated entry: %+v", annotated)
	}

	// 3. Re-importing same CSV deduplicates and preserves user-edited setup/tags/notes.
	reimport, err := svc.ImportJournalCSV(context.Background(), JournalImportInput{
		CSV:   csvBody,
		Venue: "hyperliquid",
	})
	if err != nil {
		t.Fatalf("re-import failed: %v", err)
	}
	if reimport.Imported != 0 || reimport.Skipped != 3 {
		t.Fatalf("expected 0 imported / 3 skipped on duplicate CSV, got %+v", reimport)
	}
	filtered, err := svc.ListJournalFiltered(context.Background(), JournalFilter{
		Source: "csv",
		Tag:    "high-vol",
		Limit:  50,
	})
	if err != nil || len(filtered) != 1 || filtered[0].ID != res.Entries[0].ID || filtered[0].Notes != "Held through pullback cleanly" {
		t.Fatalf("expected annotated entry preserved across re-import, got %+v err=%v", filtered, err)
	}
}
