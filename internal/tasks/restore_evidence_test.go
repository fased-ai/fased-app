package tasks

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func restoreEvidenceFixture(t testing.TB) (*sql.Conn, func(string)) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	exec := func(q string) {
		t.Helper()
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec("ATTACH DATABASE ':memory:' AS restored")
	return conn, exec
}

func TestRestoreEvidenceReceipts(t *testing.T) {
	for _, tc := range []struct {
		name, status, cost, change string
		reject                     bool
	}{
		{"settled", "completed", "17", "", false},
		{"extra", "completed", "17", "INSERT INTO restored.task_runs SELECT 'other',task_id,status,5,action_taken,deployment_policy,revision_version,result_json FROM main.task_runs", false},
		{"old", "completed", "17", "DELETE FROM restored.task_runs", true},
		{"same total", "completed", "17", "UPDATE restored.task_runs SET id='different'", true},
		{"moved", "failed", "17", "UPDATE restored.task_runs SET task_id='other'", true},
		{"refunded", "failed", "17", "UPDATE restored.task_runs SET cost_microusd=0", true},
		{"uncorroborated", "uncertain", "80", "UPDATE restored.task_runs SET cost_microusd=17,status='completed'", true},
		{"dispatch", "uncertain", "0", "DELETE FROM restored.task_runs", true},
		{"running", "running", "0", "UPDATE restored.task_runs SET revision_version=2", true},
		{"approval", "pending_approval", "0", "UPDATE restored.task_runs SET result_json='other'", true},
		{"policy", "pending_approval", "0", "UPDATE restored.task_runs SET deployment_policy='other'", true},
		{"stage", "uncertain", "0", "UPDATE restored.task_runs SET action_taken='paper_routing'", true},
		{"negative", "completed", "-1", "DELETE FROM restored.task_runs", true},
		{"fraction", "completed", "0.25", "DELETE FROM restored.task_runs", true},
		{"text", "failed", "'unknown'", "DELETE FROM restored.task_runs", true},
		{"ordinary", "completed", "0", "DELETE FROM restored.task_runs", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, exec := restoreEvidenceFixture(t)
			exec("CREATE TABLE main.task_runs(id TEXT PRIMARY KEY,task_id TEXT,status TEXT,cost_microusd INTEGER,action_taken TEXT,deployment_policy TEXT,revision_version INTEGER,result_json TEXT)")
			exec("INSERT INTO main.task_runs VALUES('private-run','job','" + tc.status + "'," + tc.cost + ",'','grant',1,'private-body')")
			if tc.status == "uncertain" {
				exec("UPDATE main.task_runs SET action_taken='run_admitted'")
			}
			exec("CREATE TABLE restored.task_runs AS SELECT * FROM main.task_runs")
			if tc.change != "" {
				exec(tc.change)
			}
			exec("PRAGMA query_only=ON")
			err := CheckRestoreEvidence(t.Context(), conn)
			if (err != nil) != tc.reject {
				t.Fatalf("reject=%v err=%v", tc.reject, err)
			}
			if err != nil && strings.Contains(err.Error(), "private") {
				t.Error("receipt leaked")
			}
		})
	}
}

func TestRestoreEvidenceLegacy(t *testing.T) {
	conn, exec := restoreEvidenceFixture(t)
	check := func(reject bool) {
		t.Helper()
		if err := CheckRestoreEvidence(t.Context(), conn); (err != nil) != reject {
			t.Fatalf("reject=%v err=%v", reject, err)
		}
	}
	check(false)
	exec("CREATE TABLE main.task_runs(id TEXT PRIMARY KEY,task_id TEXT,status TEXT)")
	exec("INSERT INTO main.task_runs VALUES('free','job','completed')")
	check(false)
	exec("INSERT INTO main.task_runs VALUES('pending','job','running')")
	check(true)
	exec("CREATE TABLE restored.task_runs AS SELECT * FROM main.task_runs")
	check(false)
	exec("INSERT INTO restored.task_runs VALUES('pending','job','completed')")
	check(true)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if CheckRestoreEvidence(ctx, conn) == nil {
		t.Error("cancelled check passed")
	}
}

func TestRestoreEvidenceOwnership(t *testing.T) {
	conn, exec := restoreEvidenceFixture(t)
	exec("CREATE TABLE main.tasks(id TEXT PRIMARY KEY)")
	exec("INSERT INTO main.tasks VALUES('job')")
	exec("CREATE TABLE main.task_runs(id TEXT PRIMARY KEY,task_id TEXT,status TEXT,cost_microusd INTEGER)")
	exec("INSERT INTO main.task_runs VALUES('pending','job','uncertain',0)")
	exec("CREATE TABLE restored.task_runs AS SELECT * FROM main.task_runs")
	exec("CREATE TABLE restored.tasks(id TEXT PRIMARY KEY)")
	if CheckRestoreEvidence(t.Context(), conn) == nil {
		t.Error("orphaned pending admission")
	}
	exec("INSERT INTO restored.tasks VALUES('job')")
	if err := CheckRestoreEvidence(t.Context(), conn); err != nil {
		t.Fatal(err)
	}
	exec("DROP TABLE restored.task_runs")
	exec("CREATE VIEW restored.task_runs AS SELECT 'pending' AS id,'job' AS task_id,'uncertain' AS status,0 AS cost_microusd")
	if CheckRestoreEvidence(t.Context(), conn) == nil {
		t.Error("view substituted for receipt")
	}
}

func TestRestoreLossEvidence(t *testing.T) {
	conn, exec := restoreEvidenceFixture(t)
	exec("CREATE TABLE main.task_runs(id TEXT PRIMARY KEY,task_id TEXT,status TEXT,cost_microusd INTEGER,pnl_microusd INTEGER)")
	exec("INSERT INTO main.task_runs VALUES('close','job','completed',0,-1)")
	exec("CREATE TABLE restored.task_runs AS SELECT * FROM main.task_runs")
	if err := CheckRestoreEvidence(t.Context(), conn); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE restored.task_runs SET pnl_microusd=0")
	if CheckRestoreEvidence(t.Context(), conn) == nil {
		t.Error("lost task loss limit evidence")
	}
}

func TestRestoreNeutralPaperReceipt(t *testing.T) {
	conn, exec := restoreEvidenceFixture(t)
	exec("CREATE TABLE main.task_runs(id TEXT PRIMARY KEY,task_id TEXT,status TEXT,cost_microusd INTEGER,pnl_microusd INTEGER,trigger_source TEXT)")
	exec("INSERT INTO main.task_runs VALUES('flat','job','completed',0,0,'pnl_settlement')")
	exec("CREATE TABLE restored.task_runs AS SELECT * FROM main.task_runs")
	if err := CheckRestoreEvidence(t.Context(), conn); err != nil {
		t.Fatal(err)
	}
	exec("DELETE FROM restored.task_runs")
	if CheckRestoreEvidence(t.Context(), conn) == nil {
		t.Fatal("lost zero-P&L close identity")
	}
}

func TestRestoreReplayClaims(t *testing.T) {
	const schema = "task_signal_dedupe(task_id TEXT,node_id TEXT,bar_time INTEGER,signal_kind TEXT,claimed_at INTEGER,PRIMARY KEY(task_id,node_id,bar_time,signal_kind))"
	for _, tc := range []struct {
		name, owner, node, kind, change string
		reject                          bool
	}{
		{"fill", "job", "@source:trade.fill:f", "event", "DELETE FROM restored.task_signal_dedupe", true},
		{"webhook", "job", "@source:webhook:tradingview:id", "event", "DROP TABLE restored.task_signal_dedupe", true},
		{"child", "job", "@source:dag:parent", "event", "UPDATE restored.task_signal_dedupe SET task_id='other'", true},
		{"schedule", "job", "@source:schedule:policy", "event", "UPDATE restored.task_signal_dedupe SET bar_time=2", true},
		{"daily", "@research", "daily", "schedule:policy:stamp", "UPDATE restored.task_signal_dedupe SET claimed_at=2", true},
		{"more", "job", "@source:trade.fill:f", "event", "INSERT INTO restored.task_signal_dedupe VALUES('job','@source:trade.fill:g',1,'event',1)", false},
		{"market delivery", "job", "@source:market:trade:venue:BTC:42", "event", "DELETE FROM restored.task_signal_dedupe", true},
		{"intel delivery", "job", "@source:intel:story:42", "event", "UPDATE restored.task_signal_dedupe SET bar_time=2", true},
		{"watch delivery", "job", "@source:watch:transfer:42", "event", "UPDATE restored.task_signal_dedupe SET task_id='other'", true},
		{"withheld missing", "@observation", "digest", "withheld", "DELETE FROM restored.task_signal_dedupe", true},
		{"withheld shifted", "@observation", "digest", "withheld", "UPDATE restored.task_signal_dedupe SET bar_time=2", true},
		{"withheld exact", "@observation", "digest", "withheld", "SELECT 1", false},
		{"indicator", "job", "indicator", "buy", "DELETE FROM restored.task_signal_dedupe", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, exec := restoreEvidenceFixture(t)
			exec("CREATE TABLE main." + schema)
			exec("CREATE TABLE restored." + schema)
			if _, err := conn.ExecContext(t.Context(), "INSERT INTO main.task_signal_dedupe VALUES(?,?,1,?,1)", tc.owner, tc.node, tc.kind); err != nil {
				t.Fatal(err)
			}
			exec("INSERT INTO restored.task_signal_dedupe SELECT * FROM main.task_signal_dedupe")
			exec(tc.change)
			if err := CheckRestoreEvidence(t.Context(), conn); (err != nil) != tc.reject {
				t.Fatalf("reject=%v got %v", tc.reject, err)
			}
		})
	}
}

func TestRestoreWebhookFallback(t *testing.T) {
	const add = "INSERT INTO restored.task_signal_dedupe VALUES('','@source:webhook:tradingview:digest',0,'binding')"
	const staged = "CREATE TABLE restored.task_signal_dedupe(task_id TEXT,node_id TEXT,bar_time INTEGER,signal_kind TEXT); "

	for _, tc := range []struct {
		name   string
		claim  bool
		change string
		reject bool
	}{
		{"same", false, "DELETE FROM restored.task_logs WHERE seq=1", false},
		{"lost", false, "DELETE FROM restored.task_logs", true},
		{"reassigned", false, "UPDATE restored.task_logs SET task_id='other'", true},
		{"changed", false, "UPDATE restored.task_logs SET meta_json='{}'", true},
		{"log gains binding", false, staged + add, true},
		{"claim gains binding", true, add, true},
		{"unrelated binding", false, staged + "INSERT INTO restored.task_signal_dedupe VALUES('','@source:webhook:tradingview:other',0,'binding')", false},
		{"original binding", true, add + "; INSERT INTO main.task_signal_dedupe SELECT * FROM restored.task_signal_dedupe WHERE task_id=''", false},
		{"second binding", true, add + "; INSERT INTO main.task_signal_dedupe SELECT * FROM restored.task_signal_dedupe WHERE task_id=''; INSERT INTO restored.task_signal_dedupe VALUES('','@source:webhook:tradingview:digest',0,'extra')", true},
		{"primary survives", true, "DELETE FROM restored.task_logs", false},
		{"different owner", true, "UPDATE main.task_signal_dedupe SET task_id='b'; UPDATE restored.task_signal_dedupe SET task_id='b'; DELETE FROM restored.task_logs", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, exec := restoreEvidenceFixture(t)
			for _, schema := range []string{"main.", "restored."} {
				exec("CREATE TABLE " + schema + "task_logs(id INTEGER PRIMARY KEY,task_id TEXT,seq INTEGER,stage TEXT,meta_json TEXT)")
				exec("INSERT INTO " + schema + `task_logs VALUES (1,'a',0,'trigger','{"source":"webhook:tradingview:digest"}'),(2,'a',1,'result','')`)
				if tc.claim {
					exec("CREATE TABLE " + schema + "task_signal_dedupe(task_id TEXT,node_id TEXT,bar_time INTEGER,signal_kind TEXT)")
					exec("INSERT INTO " + schema + "task_signal_dedupe VALUES('a','@source:webhook:tradingview:digest',1,'event')")
				}
			}
			exec(tc.change)
			if err := CheckRestoreEvidence(t.Context(), conn); (err != nil) != tc.reject {
				t.Fatalf("reject=%v got %v", tc.reject, err)
			}
		})
	}
}

func TestRestoreRunAllowance(t *testing.T) {
	for _, tc := range []struct {
		name, kind, limit, staged string
		reject                    bool
	}{
		{"one shot", "once", "{}", "0", true},
		{"limited", "interval", `{"maxRuns":3}`, "1", true},
		{"matching", "interval", `{"maxRuns":3}`, "2", false},
		{"higher", "interval", `{"maxRuns":3}`, "3", false},
		{"text", "once", "{}", "'bad'", true},
		{"fraction", "once", "{}", "2.5", true},
		{"uncapped", "interval", "{}", "1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, exec := restoreEvidenceFixture(t)
			exec("CREATE TABLE main.tasks(id TEXT PRIMARY KEY, schedule_kind TEXT, constraints_json TEXT,run_count INTEGER)")
			exec("INSERT INTO main.tasks VALUES('job','" + tc.kind + "','" + tc.limit + "',2)")
			exec("CREATE TABLE restored.tasks AS SELECT * FROM main.tasks")
			exec("UPDATE restored.tasks SET run_count=" + tc.staged)
			if err := CheckRestoreEvidence(t.Context(), conn); (err != nil) != tc.reject {
				t.Fatalf("reject %t: %v", tc.reject, err)
			}
		})
	}
}

func TestRestoreEarlierRunLimit(t *testing.T) {
	for _, tc := range []struct {
		name, kind, limit string
		count             int
		reject            bool
	}{
		{"prior one shot", "once", "{}", 0, true},
		{"prior cap", "interval", `{"maxRuns":2}`, 1, true},
		{"matching count", "interval", `{"maxRuns":2}`, 2, false},
		{"both uncapped", "interval", "{}", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, exec := restoreEvidenceFixture(t)
			exec("CREATE TABLE main.tasks(id TEXT PRIMARY KEY,schedule_kind TEXT,constraints_json TEXT,run_count INTEGER)")
			exec("INSERT INTO main.tasks VALUES('job','interval','{}',2)")
			exec("CREATE TABLE restored.tasks AS SELECT * FROM main.tasks")
			if _, err := conn.ExecContext(t.Context(), "UPDATE restored.tasks SET schedule_kind=?,constraints_json=?,run_count=?", tc.kind, tc.limit, tc.count); err != nil {
				t.Fatal(err)
			}
			if err := CheckRestoreEvidence(t.Context(), conn); (err != nil) != tc.reject {
				t.Errorf("reject=%v got %v", tc.reject, err)
			}
		})
	}
}

func TestRestoreWebhookReceipt(t *testing.T) {
	for _, trigger := range []string{"event:webhook.tradingview", "webhook:tradingview"} {
		conn, exec := restoreEvidenceFixture(t)
		for _, schema := range []string{"main.", "restored."} {
			exec("CREATE TABLE " + schema + "task_runs(id TEXT PRIMARY KEY,task_id TEXT,status TEXT,trigger_source TEXT)")
			exec("INSERT INTO " + schema + "task_runs VALUES('run_1','a','completed','" + trigger + "')")
		}
		if err := CheckRestoreEvidence(t.Context(), conn); err != nil {
			t.Fatal(err)
		}
		exec("DELETE FROM restored.task_runs")
		if CheckRestoreEvidence(t.Context(), conn) == nil {
			t.Errorf("discarded %s receipt", trigger)
		}
	}
}

func TestRestoreEvidenceStorageClasses(t *testing.T) {
	for _, tc := range []struct {
		name, change string
		reject       bool
	}{
		{"reordered plus extra", "SELECT 1", false},
		{"integer to real", "UPDATE restored.task_runs SET cost_microusd=17.0 WHERE id='paid'", true},
		{"integer to text", "UPDATE restored.task_runs SET cost_microusd='17' WHERE id='paid'", true},
		{"pending zero to real", "UPDATE restored.task_runs SET cost_microusd=0.0 WHERE id='held'", true},
		{"task identity to blob", "UPDATE restored.task_runs SET task_id=CAST(task_id AS BLOB)", true},
		{"marker timestamp to real", "UPDATE restored.task_signal_dedupe SET bar_time=42.0", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, exec := restoreEvidenceFixture(t)
			// No staged affinity: inserting integral REAL or numeric TEXT must not
			// coerce the candidate back into the original storage class.
			exec("CREATE TABLE main.task_runs(id TEXT PRIMARY KEY,task_id TEXT,status TEXT,cost_microusd INTEGER)")
			exec("INSERT INTO main.task_runs VALUES('paid','job','completed',17),('held','job','uncertain',0)")
			exec("CREATE TABLE restored.task_runs(status,extra,cost_microusd,task_id,id)")
			exec("INSERT INTO restored.task_runs SELECT status,1,cost_microusd,task_id,id FROM main.task_runs")
			exec("CREATE TABLE main.task_signal_dedupe(task_id TEXT,node_id TEXT,bar_time INTEGER,signal_kind TEXT)")
			exec("INSERT INTO main.task_signal_dedupe VALUES('@observation','digest',42,'withheld')")
			exec("CREATE TABLE restored.task_signal_dedupe(bar_time,signal_kind,node_id,task_id)")
			exec("INSERT INTO restored.task_signal_dedupe SELECT bar_time,signal_kind,node_id,task_id FROM main.task_signal_dedupe")
			exec(tc.change)
			exec("PRAGMA query_only=ON")
			if err := CheckRestoreEvidence(t.Context(), conn); (err != nil) != tc.reject {
				t.Fatalf("reject=%v got %v", tc.reject, err)
			}
		})
	}
}

func TestRestoreEvidenceParent(t *testing.T) {
	for _, tc := range []struct {
		name, change string
		reject       bool
	}{
		{"intact", "SELECT 1", false},
		{"lost claim owner", "DELETE FROM restored.tasks WHERE id='subscriber'", true},
		{"wrong claim owner", "UPDATE restored.tasks SET id='other' WHERE id='subscriber'", true},
		{"ambiguous paid owner", "INSERT INTO restored.tasks VALUES('17')", true},
		{"numeric paid owner", "UPDATE restored.tasks SET id=17 WHERE id='17'", true},
		{"lost paid owner", "DELETE FROM restored.tasks WHERE id='17'", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, exec := restoreEvidenceFixture(t)
			exec("CREATE TABLE main.tasks(id TEXT PRIMARY KEY)")
			exec("INSERT INTO main.tasks VALUES('17'),('subscriber')")
			exec("CREATE TABLE restored.tasks(id)")
			exec("INSERT INTO restored.tasks SELECT id FROM main.tasks")
			exec("CREATE TABLE main.task_runs(id TEXT PRIMARY KEY,task_id TEXT,cost_microusd INTEGER)")
			exec("INSERT INTO main.task_runs VALUES('paid','17',17)")
			exec("CREATE TABLE restored.task_runs AS SELECT * FROM main.task_runs")
			exec("CREATE TABLE main.task_signal_dedupe(task_id TEXT,node_id TEXT,bar_time INTEGER,signal_kind TEXT,claimed_at INTEGER)")
			exec(`INSERT INTO main.task_signal_dedupe VALUES('subscriber','@source:market:trade:1',1,'event',1),
 ('','@source:webhook:tradingview:digest',0,'binding',1),('@observation','digest',1,'withheld',1),
 ('@research','daily',0,'schedule:old:stamp',1)`)
			exec("CREATE TABLE restored.task_signal_dedupe AS SELECT * FROM main.task_signal_dedupe")
			exec(tc.change)
			exec("PRAGMA query_only=ON")
			if err := CheckRestoreEvidence(t.Context(), conn); (err != nil) != tc.reject {
				t.Fatalf("reject=%v got %v", tc.reject, err)
			}
		})
	}
}

func TestRestoreResearchClaimPair(t *testing.T) {
	for _, tc := range []struct {
		name, change string
		reject       bool
	}{
		{"same", "SELECT 1", false},
		{"missing daily", "DELETE FROM restored.task_signal_dedupe WHERE task_id='@research'", true},
		{"wrong task", "UPDATE restored.task_signal_dedupe SET task_id='other' WHERE task_id='job'", true},
		{"extra source", "INSERT INTO restored.task_signal_dedupe VALUES('job','@source:schedule:grant',11,'event',20)", true},
		{"extra daily", "INSERT INTO restored.task_signal_dedupe VALUES('@research','daily',0,'schedule:grant:1970-01-01T00:00:11Z',20)", true},
		{"unproven daily", "DELETE FROM main.task_signal_dedupe WHERE task_id='@research'", true},
		{"unproven source", "DELETE FROM main.task_signal_dedupe WHERE task_id='job'", true},
		{"other interval", "INSERT INTO restored.task_signal_dedupe VALUES('job','@source:schedule:grant',25,'event',30)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, exec := restoreEvidenceFixture(t)
			exec("CREATE TABLE main.task_runs(id TEXT PRIMARY KEY,task_id TEXT,status TEXT,trigger_source TEXT,action_taken TEXT,started_at INTEGER,deployment_policy TEXT,cost_microusd INTEGER)")
			exec("INSERT INTO main.task_runs VALUES('held','job','uncertain','scheduler','schedule_admitted',20,'grant',0)")
			exec("CREATE TABLE restored.task_runs AS SELECT * FROM main.task_runs")
			exec("CREATE TABLE main.task_signal_dedupe(task_id TEXT,node_id TEXT,bar_time INTEGER,signal_kind TEXT,claimed_at INTEGER)")
			exec(`INSERT INTO main.task_signal_dedupe VALUES('job','@source:schedule:grant',10,'event',20),
 ('@research','daily',0,'schedule:grant:1970-01-01T00:00:10Z',20)`)
			exec("CREATE TABLE restored.task_signal_dedupe AS SELECT * FROM main.task_signal_dedupe")
			exec(tc.change)
			exec("PRAGMA query_only=ON")
			if err := CheckRestoreEvidence(t.Context(), conn); (err != nil) != tc.reject {
				t.Fatalf("reject=%v got %v", tc.reject, err)
			}
		})
	}
}

func TestRestoreStagedIdentityAliases(t *testing.T) {
	for _, tc := range []struct {
		name, change string
		reject       bool
	}{
		{"receipt owner blob", "INSERT INTO restored.tasks VALUES(CAST('17' AS BLOB))", true},
		{"subscriber owner blob", "INSERT INTO restored.tasks VALUES(CAST('subscriber' AS BLOB))", true},
		{"receipt blob", "INSERT INTO restored.task_runs VALUES(CAST('paid' AS BLOB),'subscriber',0)", true},
		{"claim owner blob", "INSERT INTO restored.task_signal_dedupe VALUES(CAST('subscriber' AS BLOB),'@source:schedule:grant',10,'event',20)", true},
		{"claim node blob", "INSERT INTO restored.task_signal_dedupe VALUES('subscriber',CAST('@source:schedule:grant' AS BLOB),10,'event',20)", true},
		{"claim clock blob", "INSERT INTO restored.task_signal_dedupe VALUES('subscriber','@source:schedule:grant',CAST('10' AS BLOB),'event',20)", true},
		{"claim kind blob", "INSERT INTO restored.task_signal_dedupe VALUES('subscriber','@source:schedule:grant',10,CAST('event' AS BLOB),20)", true},
		{"distinct task", "INSERT INTO restored.task_signal_dedupe VALUES('17','@source:schedule:grant',10,'event',20)", false},
		{"distinct clock", "INSERT INTO restored.task_signal_dedupe VALUES('subscriber','@source:schedule:grant',11,'event',21)", false},
		{"distinct receipt", "INSERT INTO restored.task_runs VALUES('other','17',10)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, exec := restoreEvidenceFixture(t)
			for _, db := range []string{"main.", "restored."} {
				exec("CREATE TABLE " + db + "tasks(id TEXT PRIMARY KEY)")
				exec("INSERT INTO " + db + "tasks VALUES('17'),('subscriber')")
				exec("CREATE TABLE " + db + "task_runs(id TEXT PRIMARY KEY,task_id TEXT,cost_microusd INTEGER)")
				exec("INSERT INTO " + db + "task_runs VALUES('paid','17',17)")
				exec("CREATE TABLE " + db + "task_signal_dedupe(task_id TEXT,node_id TEXT,bar_time INTEGER,signal_kind TEXT,claimed_at INTEGER,PRIMARY KEY(task_id,node_id,bar_time,signal_kind))")
				exec("INSERT INTO " + db + "task_signal_dedupe VALUES('subscriber','@source:schedule:grant',10,'event',20)")
			}
			exec(tc.change)
			exec("PRAGMA query_only=ON")
			if err := CheckRestoreEvidence(t.Context(), conn); (err != nil) != tc.reject {
				t.Fatalf("reject=%v got %v", tc.reject, err)
			}
		})
	}
}

// Keep the candidate valid for every protected key. Unrelated non-text
// keys exercise the negative lookup path without an early conflict exit.
func BenchmarkRestoreClaimAliases(b *testing.B) {
	for _, tc := range []struct {
		name          string
		rows, aliases int
	}{
		{"ordinary", 4096, 0}, {"mixed", 4096, 1024}, {"large", 32768, 0},
	} {
		b.Run(tc.name, func(b *testing.B) {
			conn, exec := restoreEvidenceFixture(b)
			for _, schema := range []string{"main.", "restored."} {
				exec("CREATE TABLE " + schema + "tasks(id TEXT PRIMARY KEY)")
				exec("INSERT INTO " + schema + "tasks VALUES('job')")
				exec("CREATE TABLE " + schema + "task_signal_dedupe(task_id TEXT NOT NULL,node_id TEXT NOT NULL,bar_time INTEGER NOT NULL,signal_kind TEXT NOT NULL,claimed_at INTEGER NOT NULL,PRIMARY KEY(task_id,node_id,bar_time,signal_kind))")
			}
			insert := func(query string, n int) {
				b.Helper()
				if _, err := conn.ExecContext(b.Context(), `WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<?) `+query, n); err != nil {
					b.Fatal(err)
				}
			}
			insert("INSERT INTO main.task_signal_dedupe SELECT 'job','@source:schedule:grant',i,'event',i FROM seq", tc.rows)
			exec("INSERT INTO restored.task_signal_dedupe SELECT * FROM main.task_signal_dedupe")
			if tc.aliases != 0 {
				insert("INSERT INTO restored.task_signal_dedupe SELECT 'job','@source:schedule:grant',CAST(i+100000 AS BLOB),'event',i FROM seq", tc.aliases)
			}
			exec("PRAGMA query_only=ON")
			for b.Loop() {
				if err := CheckRestoreEvidence(b.Context(), conn); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
