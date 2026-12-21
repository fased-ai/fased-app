package wenmining

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestLegacyPriceMigrationPreservesBars(t *testing.T) {
	for _, scenario := range []string{"empty", "partial", "conflict", "failedWrite"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			open := func(name string) *sql.DB {
				t.Helper()
				db, err := sql.Open("sqlite", filepath.Join(dir, name))
				must(err)
				return db
			}
			run := func(db *sql.DB, cmd string) {
				t.Helper()
				_, err := db.Exec(cmd)
				must(err)
			}
			legacy, dest := open("legacy"), open("next")
			const cols = `(
 interval TEXT NOT NULL, ts_sec INTEGER NOT NULL,
 open REAL NOT NULL, high REAL NOT NULL, low REAL NOT NULL, close REAL NOT NULL,
 volume REAL NOT NULL, source TEXT NOT NULL, updated_at INTEGER NOT NULL,
 PRIMARY KEY(interval,ts_sec))`
			run(legacy, "CREATE TABLE mining_btc_bars"+cols)
			run(dest, "CREATE TABLE mining_price_bars"+cols)
			run(legacy, "INSERT INTO mining_btc_bars VALUES ('1m',60,1,2,1,2,1,'old',1),('1m',120,2,3,2,3,1,'old',2)")
			switch scenario {
			case "partial":
				run(dest, "INSERT INTO mining_price_bars VALUES ('1m',60,1,2,1,2,1,'old',1)")
			case "conflict":
				run(dest, "INSERT INTO mining_price_bars VALUES ('1m',60,3,4,3,4,1,'new',3)")
			case "failedWrite":
				run(dest, "CREATE TRIGGER fault BEFORE INSERT ON mining_price_bars WHEN new.ts_sec=120 BEGIN SELECT RAISE(ABORT,'injected'); END")
			}
			for i := 0; i < 2; i++ {
				r := &MiningPriceRecorder{db: dest}
				err := r.migrateLegacyBarsOnce(context.Background(), legacy)
				wantErr := scenario == "failedWrite" || scenario == "conflict"
				if (err != nil) != wantErr {
					t.Fatalf("attempt %d: %v, want error=%t", i, err, wantErr)
				}
				must(legacy.Close())
				must(dest.Close())
				legacy, dest = open("legacy"), open("next")
			}
			defer legacy.Close()
			defer dest.Close()
			var present int
			must(legacy.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='mining_btc_bars'").Scan(&present))
			var retained int
			for _, ts := range []int{60, 120} {
				var n int
				must(dest.QueryRow("SELECT count(*) FROM mining_price_bars WHERE ts_sec=? and source='old' and close=?", ts, ts/60+1).Scan(&n))
				if n == 0 && present == 1 {
					must(legacy.QueryRow("SELECT count(*) FROM mining_btc_bars WHERE ts_sec=? and source='old' and close=?", ts, ts/60+1).Scan(&n))
				}
				retained += n
			}
			if scenario == "conflict" {
				var n int
				must(dest.QueryRow("SELECT count(*) FROM mining_price_bars WHERE ts_sec=60 and source='new' and close=4").Scan(&n))
				if n != 1 {
					t.Error("destination conflict lost")
				}
			}
			if retained != 2 || (scenario == "empty" || scenario == "partial") != (present == 0) {
				t.Errorf("after reopen: retained %d of 2 original bars; source table present=%d", retained, present)
			}
			if scenario == "failedWrite" {
				var rows int
				must(dest.QueryRow("SELECT count(*) FROM mining_price_bars").Scan(&rows))
				if rows != 0 {
					t.Fatal("partial write survived rollback")
				}
				run(dest, "DROP TRIGGER fault")
				r := &MiningPriceRecorder{db: dest}
				must(r.migrateLegacyBarsOnce(context.Background(), legacy))
				must(legacy.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='mining_btc_bars'").Scan(&present))
				must(dest.QueryRow("SELECT count(*) FROM mining_price_bars WHERE source='old'").Scan(&rows))
				if present != 0 || rows != 2 {
					t.Fatalf("retry: source present=%d, copied=%d", present, rows)
				}
			}
		})
	}
}
