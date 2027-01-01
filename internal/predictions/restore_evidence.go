package predictions

import (
	"context"
	"database/sql"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// CheckRestoreEvidence retains live orders and their settlement evidence,
// including holds left without an order projection after a lost reply.
func CheckRestoreEvidence(ctx context.Context, conn *sql.Conn) error {
	for _, rule := range []sqliteutil.RestoreRule{
		{Table: "polygon_holds", Keys: "id", Where: "1"},
		{Table: "polygon_fills", Keys: "tx idx", Where: "1"},
		{Table: "polymarket_orders", Keys: "id", Where: "m.execution_mode='live'"},
		{Table: "polymarket_redemptions", Keys: "address network condition entry", Where: "1"},
	} {
		cols, err := sqliteutil.RestoreColumns(ctx, conn, "main", rule.Table)
		if err != nil {
			return err
		}
		if err := rule.Check(ctx, conn, cols); err != nil {
			return err
		}
	}
	return nil
}
