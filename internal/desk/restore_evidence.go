package desk

import (
	"context"
	"database/sql"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// CheckRestoreEvidence retains financial receipts, including cycle-only
// corrections, and their revisions. Only manual entries may be omitted.
func CheckRestoreEvidence(ctx context.Context, conn *sql.Conn) error {
	for _, rule := range []sqliteutil.RestoreRule{
		{Table: "desk_journal", Keys: "id", Where: "(m.seat='USER' AND m.cycle_id=m.id AND m.ticket_id='') IS NOT TRUE"},
		{Table: "desk_journal_revisions", Keys: "revision", Where: "1"},
	} {
		cols, err := sqliteutil.RestoreColumns(ctx, conn, "main", rule.Table)
		if err != nil {
			return err
		}
		if rule.Table == "desk_journal" {
			// Re-saving identical annotations changes only this timestamp.
			delete(cols, "updated_at")
		}
		if err := rule.Check(ctx, conn, cols); err != nil {
			return err
		}
	}
	return nil
}
