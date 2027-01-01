package desk

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestDeskRestoreEvidence(t *testing.T) {
	ctx := t.Context()
	s, err := openStore(t.TempDir(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	check := func(label string, want bool) {
		t.Helper()
		if err := CheckRestoreEvidence(ctx, conn); (err == nil) != want {
			t.Fatalf("%s: want allowed=%v, got %v", label, want, err)
		}
	}
	exec("ATTACH ':memory:' AS restored")
	check("empty", true)
	exec(`INSERT INTO desk_journal(id,cycle_id,seat,venue,symbol,script_id,side,mode,outcome,created_at,updated_at)
 VALUES('u','u','USER','','','','','','',1,1)`)
	check("manual note only", true)
	exec(`INSERT INTO desk_journal(id,cycle_id,seat,venue,symbol,script_id,side,mode,outcome,created_at,updated_at)
 VALUES('p','polymarket_roundtrip','polymarket','polymarket','YES','polymarket-clob','BUY','live','CLOSED_WIN',1,2)`)
	check("missing receipt", false)
	exec("UPDATE main.desk_journal SET notes='reviewed' WHERE id='p'")
	exec("CREATE TABLE restored.desk_journal AS SELECT * FROM main.desk_journal WHERE id='p'")
	check("no legacy revision table", true)
	exec("UPDATE main.desk_journal SET notes='reviewed',updated_at=3 WHERE id='p'")
	check("no legacy revision table: identical annotation resaved", true)
	exec("UPDATE restored.desk_journal SET notes='older'")
	check("no legacy revision table: changed note", false)
	exec("UPDATE restored.desk_journal SET notes='reviewed'")
	exec("UPDATE main.desk_journal SET cycle_id='polymarket_verified_net' WHERE id='p'")
	check("cycle only", false)
	exec("UPDATE main.desk_journal SET fee_usd=.000001,pnl_usd=-.000001 WHERE id='p'")
	exec("UPDATE restored.desk_journal SET cycle_id='polymarket_verified_net',fee_usd=.000001,pnl_usd=-.000001")
	check("missing revision", false)
	exec("CREATE TABLE restored.desk_journal_revisions AS SELECT * FROM main.desk_journal_revisions")
	check("exact", true)
	exec("UPDATE main.desk_journal SET notes='reviewed',updated_at=4 WHERE id='p'")
	check("exact: identical annotation resaved", true)
	exec("UPDATE restored.desk_journal SET notes='older'")
	check("exact: changed note", false)
	exec("UPDATE restored.desk_journal SET notes='reviewed'")
	exec("UPDATE restored.desk_journal_revisions SET fee_usd=.000001")
	check("changed revision", false)
	exec("UPDATE restored.desk_journal_revisions SET fee_usd=0")
	exec("UPDATE restored.desk_journal SET fee_usd=0")
	check("lost fee", false)
	exec("UPDATE restored.desk_journal SET fee_usd=.000001")
	exec("INSERT INTO restored.desk_journal SELECT * FROM restored.desk_journal")
	check("ambiguous", false)
}

func TestDeskRevisionHistoryColdOpen(t *testing.T) {
	for _, kind := range []string{"missing", "legacy", "empty"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			s, err := openStore(dir, time.Now)
			if err != nil {
				t.Fatal(err)
			}
			exec := func(q string) {
				t.Helper()
				if _, e := s.db.Exec(q); e != nil {
					t.Fatal(e)
				}
			}
			exec(`INSERT INTO desk_journal(id,cycle_id,seat,venue,symbol,script_id,side,mode,outcome,created_at,updated_at)
 VALUES('p','polymarket_roundtrip','polymarket','polymarket','YES','polymarket-clob','BUY','live','CLOSED_WIN',1,2)`)
			if kind == "missing" {
				exec("UPDATE desk_journal SET cycle_id='polymarket_verified_net',fee_usd=.001")
				var count int
				if err = s.db.QueryRow("SELECT count(*) FROM desk_journal_revisions").Scan(&count); err != nil || count != 1 {
					t.Fatal(err, count)
				}
			}
			if kind == "legacy" {
				exec("DROP TRIGGER desk_journal_correct_v2")
			}
			if kind != "empty" {
				exec("DROP TABLE desk_journal_revisions")
			}
			if err = s.close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := openStore(dir, time.Now)
			if reopened != nil {
				defer reopened.close()
			}
			if kind == "missing" {
				if err == nil {
					t.Fatal("recreated missing correction history")
				}
				db, e := sql.Open("sqlite", filepath.Join(dir, deskDirName, deskDBName))
				if e != nil {
					t.Fatal(e)
				}
				defer db.Close()
				var count int
				if e = db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='desk_journal_revisions'").Scan(&count); e != nil || count != 0 {
					t.Fatal(e, count)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = reopened.db.Exec("UPDATE desk_journal SET fee_usd=.002"); err != nil {
				t.Fatal(err)
			}
			var count int
			if err = reopened.db.QueryRow("SELECT count(*) FROM desk_journal_revisions").Scan(&count); err != nil || count != 1 {
				t.Fatal(err, count)
			}
		})
	}
}
