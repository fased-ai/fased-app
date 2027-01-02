package custody

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestLegacyUsageMigrationPreservesEvidence(t *testing.T) {
	for _, table := range []string{"daily_usage", "daily_asset_usage"} {
		t.Run(table, func(t *testing.T) {
			db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "legacy.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			exec := func(q string) {
				t.Helper()
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			exec(`CREATE TABLE wallets(id TEXT PRIMARY KEY, rpc_status_json TEXT);
				INSERT INTO wallets VALUES ('w','{"cluster":"devnet"}');
				CREATE TABLE daily_usage(wallet_id TEXT,day_utc TEXT,spent_raw INTEGER,reserved_raw INTEGER);
				CREATE TABLE daily_asset_usage(wallet_id TEXT,day_utc TEXT,spent_raw INTEGER,reserved_raw INTEGER,asset_key TEXT DEFAULT 'token')`)
			exec("INSERT INTO " + table + "(wallet_id,day_utc,spent_raw,reserved_raw) VALUES ('w','2025-01-01',11,3),('w','2025-01-02',7,'broken')")
			s := Service{db: db}
			ctx := t.Context()
			if err := s.migrateDailyUsageClusterLocked(ctx); err == nil {
				t.Fatal("accepted unreadable reservation")
			}
			for _, name := range []string{"daily_usage", "daily_asset_usage"} {
				if has, err := s.tableHasColumnLocked(ctx, name, "cluster"); err != nil || has {
					t.Fatalf("replaced original table: %v", err)
				}
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM " + table + " WHERE (spent_raw=11 AND reserved_raw=3) OR (spent_raw=7 AND reserved_raw='broken')").Scan(&n); err != nil || n != 2 {
				t.Fatalf("retained %d rows: %v", n, err)
			}
			exec("UPDATE " + table + " SET reserved_raw=2 WHERE reserved_raw='broken'")
			// A key collision must not silently replace an earlier spend.
			exec("INSERT INTO " + table + " SELECT * FROM " + table + " WHERE spent_raw=11")
			if err := s.migrateDailyUsageClusterLocked(ctx); err == nil {
				t.Fatal("accepted duplicate usage key")
			}
			if err := db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != 3 {
				t.Fatalf("lost duplicate evidence: %d rows, %v", n, err)
			}
			exec("DELETE FROM " + table + " WHERE rowid=3")
			for range 2 {
				if err := s.migrateDailyUsageClusterLocked(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.QueryRow("SELECT count(*) FROM " + table + " WHERE cluster='devnet' AND ((spent_raw=11 AND reserved_raw=3) OR (spent_raw=7 AND reserved_raw=2))").Scan(&n); err != nil || n != 2 {
				t.Fatalf("migrated %d rows: %v", n, err)
			}
		})
	}
}
