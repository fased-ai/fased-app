package desk

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"time"

	"github.com/fased-ai/fased-app/internal/trade"
)

// ReconcileManualClose is a startup-only projection under the Core lock.
// Trade may roll back independently. A retry must only read an exact match,
// never upsert over conflicting history or modify an owner's annotations.
func ReconcileManualClose(ctx context.Context, dir string, pos trade.PaperPosition, price float64) error {
	if pos.TaskID != "" || pos.ID == "" || pos.OpenedAt <= 0 || pos.ClosedAt < pos.OpenedAt {
		return trade.ErrExecutionUncertain
	}
	want := PaperEntry(pos, price, "manual_close", 0)
	st, err := openStore(dir, time.Now)
	if err != nil {
		return err
	}
	defer st.close()
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	read := func() (JournalEntry, error) {
		return scanJournalRow(tx.QueryRowContext(ctx, "SELECT "+selectJournalColumns+" FROM desk_journal WHERE id=?", want.ID).Scan)
	}
	got, err := read()
	if errors.Is(err, sql.ErrNoRows) {
		var prior bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM desk_journal_revisions WHERE journal_id=?)
 OR EXISTS(SELECT 1 FROM desk_journal WHERE CAST(id AS TEXT)=? OR (source='paper' AND ticket_id=?))`, want.ID, want.ID, want.TicketID).Scan(&prior)
		if err != nil {
			return err
		}
		if prior {
			return trade.ErrExecutionUncertain
		}
		if err = insertJournal(ctx, tx, want, "null", "null"); err != nil {
			return err
		}
		got, err = read()
	}
	if err != nil {
		return err
	}
	// Exclude only user annotations and their edit time from the comparison.
	want.Tags, want.Screenshots, want.SetupTag, want.Notes, want.Lesson, want.UpdatedAt = got.Tags, got.Screenshots, got.SetupTag, got.Notes, got.Lesson, got.UpdatedAt
	if !reflect.DeepEqual(got, want) {
		return trade.ErrExecutionUncertain
	}
	return tx.Commit()
}
