package desk

import (
	"testing"
	"time"
)

func TestReceiptHistory(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), Now: time.Now}
	open := func() *Service {
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	j := JournalEntry{ID: "lt-1", CycleID: "lighter_sync", TicketID: "t1", Seat: "lighter", Source: "lighter", Venue: "lighter", Mode: "testnet", Symbol: "ETH", Side: "long", Quantity: 1.123456789, FeeUSD: 0.00000123, PnLUSD: -0.00998876, CreatedAt: 1, UpdatedAt: 2}
	if _, err := s.UpsertExternalJournalEntry(ctx, j); err != nil {
		t.Fatal(err)
	}
	// Simulate opening a database written before receipt revision history.
	if _, err := s.store.db.ExecContext(ctx, "DROP TRIGGER desk_journal_correct_v2; DROP TABLE desk_journal_revisions"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open()
	defer s.Close()
	note := "private annotation"
	got, err := s.AnnotateJournalEntry(ctx, j.ID, JournalAnnotateInput{Notes: &note, FeeUSD: &j.FeeUSD, Quantity: &j.Quantity, PnLUSD: &j.PnLUSD})
	if err != nil || got.FeeUSD != j.FeeUSD || got.PnLUSD != j.PnLUSD || got.Quantity != j.Quantity || got.Notes != note {
		t.Errorf("annotation changed receipt: fee %.10f PnL %.10f quantity %.10f %v", got.FeeUSD, got.PnLUSD, got.Quantity, err)
	}
	if _, err := s.UpsertExternalJournalEntry(ctx, j); err != nil {
		t.Fatal(err)
	}
	correction := j
	correction.PnLUSD = -0.002712
	correction.UpdatedAt = 3
	if _, err := s.store.db.ExecContext(ctx, "CREATE TRIGGER fail_history BEFORE INSERT ON desk_journal_revisions BEGIN SELECT RAISE(ABORT,'history failed'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpsertExternalJournalEntry(ctx, correction); err == nil {
		t.Fatal("correction committed without history")
	}
	var pnl float64
	if err = s.store.db.QueryRowContext(ctx, "SELECT pnl_usd FROM desk_journal WHERE id=?", j.ID).Scan(&pnl); err != nil || pnl != j.PnLUSD {
		t.Fatal("lost original", pnl, err)
	}
	if _, err = s.store.db.ExecContext(ctx, "DROP TRIGGER fail_history"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = s.UpsertExternalJournalEntry(ctx, correction); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err = s.store.db.QueryRowContext(ctx, "SELECT count(*),min(pnl_usd) FROM desk_journal_revisions WHERE journal_id=?", j.ID).Scan(&count, &pnl); err != nil || count != 1 || pnl != j.PnLUSD {
		t.Fatalf("revision count %d PnL %.10f %v", count, pnl, err)
	}
	if err = s.DeleteJournalEntry(ctx, j.ID); err == nil {
		t.Fatal("receipt deletion allowed")
	}
	correction.Seat = "csv"
	correction.CycleID = "csv_import"
	if _, err = s.UpsertExternalJournalEntry(ctx, correction); err == nil {
		t.Fatal("CSV overwrote receipt")
	}
}

func TestReceiptSurvivesPaperVolume(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	j := JournalEntry{ID: "live", Source: "hyperliquid", Mode: "live", Venue: "hyperliquid", CreatedAt: 1}
	if _, err = s.UpsertExternalJournalEntry(ctx, j); err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.db.ExecContext(ctx, `WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<?)
	INSERT INTO desk_journal(`+selectJournalColumns+`) SELECT 'paper-'||i,cycle_id,ticket_id,seat,'paper',venue,symbol,script_id,side,'paper',outcome,score,entry_price,stop_price,target_price,exit_price,quantity,initial_risk_usd,risk_usd,fee_usd,pnl_usd,pnl_r,mae_usd,mfe_usd,expected_avg_r,risk_check,skeptic_verdict,setup_tag,tags_json,reason,notes,lesson,screenshots_json,10+i,closed_at,updated_at FROM desk_journal,seq WHERE id='live'`, maxJournalRetained); err != nil {
		t.Fatal(err)
	}
	j.ID, j.Source, j.Mode, j.CreatedAt = "last", "paper", "paper", 9000
	if _, err = s.UpsertExternalJournalEntry(ctx, j); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.ListJournalFiltered(ctx, JournalFilter{Mode: "live"}); err != nil || len(rows) != 1 {
		t.Fatalf("lost live row after Paper activity %v", err)
	}
}

func TestReceiptCorrectionSilentLoss(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	j := JournalEntry{ID: "receipt", Source: "lighter", Mode: "testnet", Venue: "lighter", FeeUSD: .000001, Quantity: 1, CreatedAt: 1, UpdatedAt: 1}
	if _, err = s.UpsertExternalJournalEntry(ctx, j); err != nil {
		t.Fatal(err)
	}
	db := s.store.db
	if _, err = db.Exec("CREATE TRIGGER skip_history BEFORE INSERT ON desk_journal_revisions BEGIN SELECT RAISE(IGNORE); END"); err != nil {
		t.Fatal(err)
	}
	j.FeeUSD = .2
	if _, err = s.UpsertExternalJournalEntry(ctx, j); err == nil {
		t.Error("correction lost history")
	}
	if _, err = db.Exec("DROP TRIGGER skip_history"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE desk_journal SET fee_usd=0.1 WHERE id='receipt'"); err != nil {
		t.Fatal(err)
	}
	var fee float64
	if err = db.QueryRow("SELECT fee_usd FROM desk_journal_revisions WHERE journal_id='receipt'").Scan(&fee); err != nil || fee != .000001 {
		t.Fatal("lost fee-only revision", fee, err)
	}
	for _, stmt := range []string{"DELETE FROM desk_journal_revisions", "UPDATE desk_journal_revisions SET fee_usd=0", "DELETE FROM desk_journal WHERE id='receipt'"} {
		if _, err = db.Exec(stmt); err == nil {
			t.Error("rewrote evidence", stmt)
		}
	}
}
