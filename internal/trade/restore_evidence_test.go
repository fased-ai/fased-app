package trade

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func restorePair(t *testing.T, setup, staged string) *sql.Conn {
	t.Helper()
	ctx := t.Context()
	db, e := sql.Open("sqlite", filepath.Join(t.TempDir(), "current.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	c, e := db.Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { c.Close() })
	if _, e = c.ExecContext(ctx, "ATTACH DATABASE ? AS restored", filepath.Join(t.TempDir(), "staged.sqlite")); e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{setup, staged, "PRAGMA query_only=ON"} {
		if _, e = c.ExecContext(ctx, q); e != nil {
			t.Fatal(e)
		}
	}
	return c
}

func TestTradeRestoreEvidence(t *testing.T) {
	const current = `
 CREATE TABLE trade_kill(id INTEGER PRIMARY KEY,active INTEGER,reason TEXT,resume_pending INTEGER);
 INSERT INTO trade_kill VALUES(1,1,'emergency',1);
 CREATE TABLE trade_plans(id TEXT PRIMARY KEY,status TEXT,payload_json TEXT);
 INSERT INTO trade_plans VALUES('halt','killed','{"stopOpen":true,"stopLegs":{"1":"pending","2":"cancelled"}}'),
 ('open','active','{"pendingQty":1}'),('armed','triggered','{}'),('old','completed','{}');
 CREATE TABLE trade_reservations(id TEXT PRIMARY KEY,amount REAL,attempt TEXT,receipt TEXT);
 INSERT INTO trade_reservations VALUES('dispatch',12.5,'{"client":"a"}',''),('received',1,'{}','{"order":"b"}');
 CREATE TABLE trade_effects(effect_id TEXT PRIMARY KEY,delivered INTEGER,payload_json TEXT);
 INSERT INTO trade_effects VALUES('fill',0,'{}');
 CREATE TABLE paper_fills(id TEXT PRIMARY KEY,task_pending INTEGER,pending_close TEXT);
 INSERT INTO paper_fills VALUES('paper',1,'{"position":"p"}');`
	const staged = `
 CREATE TABLE restored.trade_kill AS SELECT * FROM main.trade_kill;
 CREATE TABLE restored.trade_plans AS SELECT * FROM main.trade_plans WHERE id!='old';
 CREATE TABLE restored.trade_reservations AS SELECT * FROM main.trade_reservations;
 CREATE TABLE restored.trade_effects AS SELECT * FROM main.trade_effects;
 CREATE TABLE restored.paper_fills AS SELECT * FROM main.paper_fills;`
	for name, mutation := range map[string]string{
		"equal":                 "",
		"latch":                 "UPDATE restored.trade_kill SET active=0",
		"resume":                "UPDATE restored.trade_kill SET resume_pending=0",
		"lost latch":            "DROP TABLE restored.trade_kill",
		"unknown":               "DELETE FROM restored.trade_reservations WHERE id='dispatch'",
		"amount":                "UPDATE restored.trade_reservations SET amount=12.50000001 WHERE id='dispatch'",
		"attempt":               "UPDATE restored.trade_reservations SET attempt='{}'",
		"receipt":               "UPDATE restored.trade_reservations SET receipt='' WHERE id='received'",
		"legs":                  "UPDATE restored.trade_plans SET payload_json='{}' WHERE id='halt'",
		"active":                "DELETE FROM restored.trade_plans WHERE id='open'",
		"triggered":             "DELETE FROM restored.trade_plans WHERE id='armed'",
		"fill":                  "UPDATE restored.trade_effects SET delivered=1",
		"paper":                 "UPDATE restored.paper_fills SET pending_close=''",
		"conflicting duplicate": "INSERT INTO restored.trade_reservations VALUES('dispatch',1,'','')",
	} {
		t.Run(name, func(t *testing.T) {
			c := restorePair(t, current, staged+mutation)
			err := CheckRestoreEvidence(t.Context(), c)
			if (err == nil) != (mutation == "") {
				t.Fatalf("check: %v", err)
			}
		})
	}
}
func TestTradeRestoreLegacy(t *testing.T) {
	c := restorePair(t, `CREATE TABLE trade_kill(id INTEGER PRIMARY KEY,active INTEGER);INSERT INTO trade_kill VALUES(1,0);
 CREATE TABLE paper_fills(id TEXT);INSERT INTO paper_fills VALUES('old');
 CREATE TABLE trade_plans(id TEXT,status TEXT,payload_json TEXT);INSERT INTO trade_plans VALUES('old','killed','{"stopLegs":{"1":"cancelled"}}');`, "")
	if err := CheckRestoreEvidence(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if CheckRestoreEvidence(ctx, c) == nil {
		t.Fatal("cancelled check succeeded")
	}
}

func TestTradeRestoreColdSnapshot(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st, err := openStore(dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	snapshot := filepath.Join(dir, "snapshot.sqlite")
	if _, err = st.db.ExecContext(ctx, `INSERT INTO trade_reservations(id,account,network,symbol,story,cluster,amount,kind,created_at,attempt)
 VALUES('a','wallet','testnet','BTC','','',25,'plan',1,'{"id":"a"}')`); err != nil {
		t.Fatal(err)
	}
	if _, err = st.db.ExecContext(ctx, "VACUUM INTO ?", snapshot); err != nil {
		t.Fatal(err)
	}
	if err = st.close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, tradeDirName, tradeDBName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.ExecContext(ctx, "ATTACH DATABASE ? AS restored", snapshot); err != nil {
		t.Fatal(err)
	}
	if err = CheckRestoreEvidence(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err = c.ExecContext(ctx, "UPDATE main.trade_reservations SET receipt='accepted'"); err != nil {
		t.Fatal(err)
	}
	if CheckRestoreEvidence(ctx, c) == nil {
		t.Fatal("lost newer receipt")
	}
}

func TestTradeRestorePendingOnly(t *testing.T) {
	for _, q := range []string{
		`CREATE TABLE trade_kill(id INTEGER PRIMARY KEY,active INTEGER,resume_pending INTEGER); INSERT INTO trade_kill VALUES(1,0,1)`,
		`CREATE TABLE trade_plans(id TEXT,status TEXT,payload_json TEXT); INSERT INTO trade_plans VALUES('a','killed','{"stopLegs":{"1":"queued"}}')`,
		`CREATE TABLE trade_plans(id TEXT,status TEXT,payload_json TEXT); INSERT INTO trade_plans VALUES('a','killed','{"stopOpen":true}')`,
	} {
		if CheckRestoreEvidence(t.Context(), restorePair(t, q, "")) == nil {
			t.Fatal("lost outstanding obligation")
		}
	}
}

func TestTradeRestoreReplayAndLoss(t *testing.T) {
	for _, tc := range []struct{ name, ddl, row string }{
		{"trade_client_ids", "account TEXT,network TEXT,client TEXT", "'a','n','id'"},
		{"trade_loss_receipts", "venue TEXT,network TEXT,account TEXT,market TEXT,fill_id INTEGER,loss_e8 INTEGER", "'v','n','a','m',1,2"},
		{"trade_loss_state", "id INTEGER,carry_e8 INTEGER", "1,42"},
		{"trade_loss_accounts", "local_account TEXT,network TEXT,venue TEXT,account TEXT", "'l','n','v','a'"},
		{"paper_predictions", "id TEXT,receipt TEXT", "'id','receipt'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sql := "CREATE TABLE " + tc.name + "(" + tc.ddl + "); INSERT INTO " + tc.name + " VALUES(" + tc.row + ")"
			staged := "CREATE TABLE restored." + tc.name + " AS SELECT * FROM main." + tc.name
			if err := CheckRestoreEvidence(t.Context(), restorePair(t, sql, staged)); err != nil {
				t.Fatal(err)
			}
			if CheckRestoreEvidence(t.Context(), restorePair(t, sql, staged+";DELETE FROM restored."+tc.name)) == nil {
				t.Error("lost financial history")
			}
		})
	}
}
