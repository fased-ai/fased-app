package trade

import (
	"context"
	"database/sql"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// CheckRestoreEvidence compares the current Trade database (main) with the
// attached candidate (restored). A snapshot is not a reconciliation source.
// It cannot resolve a dispatch, acknowledge a fill or authorize a resume.
func CheckRestoreEvidence(ctx context.Context, conn *sql.Conn) error {
	for _, rule := range []struct{ table, key, predicate, optional, extra string }{
		{"trade_kill", "id", "m.active<>0", "resume_pending", "m.resume_pending<>0"},
		{"trade_reservations", "id", "1", "", ""},
		{"trade_client_ids", "account network client", "1", "", ""},
		{"trade_loss_receipts", "venue network account market fill_id", "1", "", ""},
		{"trade_loss_accounts", "local_account network venue account", "1", "", ""},
		{"trade_loss_state", "id", "m.carry_e8<>0", "", ""},
		{"paper_predictions", "id", "1", "", ""},
		{"trade_plans", "id", `m.status IN ('active','triggered') OR json_extract(m.payload_json,'$.stopOpen')=1
 OR EXISTS (SELECT 1 FROM json_each(m.payload_json,'$.stopLegs') l WHERE l.value IS NULL OR l.value NOT IN ('filled','cancelled','replaced'))`, "", ""},
		{"trade_effects", "effect_id", "m.delivered=0", "", ""},
		{"paper_fills", "id", "0", "task_pending", "m.task_pending<>0"},
	} {
		cols, err := sqliteutil.RestoreColumns(ctx, conn, "main", rule.table)
		if err != nil {
			return err
		}
		if len(cols) == 0 {
			continue
		}
		where := rule.predicate
		if cols[rule.optional] {
			where += " OR " + rule.extra
		}
		check := sqliteutil.RestoreRule{Table: rule.table, Keys: rule.key, Where: where}
		if err := check.Check(ctx, conn, cols); err != nil {
			return err
		}
	}
	return nil
}
