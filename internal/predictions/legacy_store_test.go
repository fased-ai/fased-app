package predictions

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The orders-only database predates Polygon accounting. Opening it must
// preserve the original receipts without inventing settlement evidence.
func TestA5OrdersOnlyUpgrade(t *testing.T) {
	for _, populated := range []bool{false, true} {
		name := "empty"
		if populated {
			name = "receipt"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "predictions")
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", filepath.Join(path, "polymarket.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			const legacy = `
CREATE TABLE IF NOT EXISTS polymarket_orders(
	id TEXT PRIMARY KEY,
	market_id TEXT NOT NULL,
	execution_mode TEXT NOT NULL,
	status TEXT NOT NULL,
	story_id TEXT NOT NULL DEFAULT '',
	task_id TEXT NOT NULL DEFAULT '',
	payload_json TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_polymarket_receipt ON polymarket_orders
 (json_extract(payload_json,'$.walletId'),json_extract(payload_json,'$.venueOrderId')) WHERE execution_mode='live';
CREATE INDEX IF NOT EXISTS idx_polymarket_orders_created ON polymarket_orders (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_polymarket_orders_market ON polymarket_orders (market_id, created_at DESC);
`
			if _, err = db.Exec(legacy); err != nil {
				t.Fatal(err)
			}
			r := testOrder(1, "buy")
			raw, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			if populated {
				want = 1
				if _, err = db.Exec("INSERT INTO polymarket_orders VALUES(?,?,?,?,'','',?,123)", r.ID, r.MarketID, r.ExecutionMode, r.Status, string(raw)); err != nil {
					t.Fatal(err)
				}
			}
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				s, err := OpenStore(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				var orders, evidence, indexes, violations int
				err = s.db.QueryRow(`SELECT (SELECT count(*) FROM polymarket_orders),
 (SELECT count(*) FROM polygon_holds)+(SELECT count(*) FROM polygon_fills)+(SELECT count(*) FROM polymarket_redemptions),
 (SELECT count(*) FROM sqlite_schema WHERE type='index' AND name IN ('polygon_active','polymarket_claim_pending','idx_polymarket_receipt','idx_polymarket_orders_created','idx_polymarket_orders_market')),
 (SELECT count(*) FROM pragma_foreign_key_check)`).Scan(&orders, &evidence, &indexes, &violations)
				if err != nil || orders != want || evidence != 0 || indexes != 5 || violations != 0 {
					t.Fatal(orders, evidence, indexes, violations, err)
				}
				if populated {
					var payload string
					if err = s.db.QueryRow("SELECT payload_json FROM polymarket_orders WHERE id=? AND created_at=123 AND status=?", r.ID, r.Status).Scan(&payload); err != nil || payload != string(raw) {
						t.Fatal("legacy receipt changed", err)
					}
				}
				var wantErr error
				if populated {
					wantErr = errHoldReview
				}
				if err = s.CheckVenueHolds(t.Context(), r.WalletID, testMaker, testMaker); err != wantErr {
					t.Fatalf("hold review with legacy receipt=%v: %v", populated, err)
				}
				if err = s.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
