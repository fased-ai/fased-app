package agents

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestFinancialApprovalRetention(t *testing.T) {
	for _, mode := range []string{"delete", "prune", "existing", "migration", "lost-result", "failed", "reject", "unrelated"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			now := time.Unix(2000000, 0)
			path := filepath.Join(t.TempDir(), "agents.sqlite")
			var db *Database
			reopen := func() {
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
				var err error
				db, err = OpenDatabase(ctx, path, path, now, func(context.Context, *sql.DB, string) error { return nil })
				if err != nil {
					t.Fatal(err)
				}
			}
			reopen()
			defer func() { db.Close() }()
			h := History{Open: func(context.Context) (*Database, error) { return db, nil }, Loaded: func() *Database { return db }, Now: func() time.Time { return now }}
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := db.DB.Exec(q, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO profiles(id,name,history_days) VALUES('test-user','test',7);
 INSERT INTO threads(id,profile_id,title,created_at,updated_at) VALUES('thread1','test-user','private',1,1);
 INSERT INTO messages(id,thread_id,seq,role,content,created_at) VALUES('message1','thread1',1,'assistant','private',1)`)
			tool := "draft_trade_order"
			if mode == "unrelated" {
				tool = "save_memory"
			}
			exec(`INSERT INTO tool_calls(id,thread_id,message_id,call_id,tool_name,tier,args_json,status,created_at) VALUES('toolid1','thread1','message1','callid1',?,'action','{}','awaiting_approval',1)`, tool)
			exec(`INSERT INTO approvals VALUES('approve1','thread1','message1','toolid1',?,'private','private','{}','pending','',1,0)`, tool)
			if mode == "existing" || mode == "migration" {
				exec("DROP TRIGGER IF EXISTS financial_decision")
			}
			if mode == "failed" {
				exec("CREATE TRIGGER skip_receipt BEFORE INSERT ON financial_approval_receipts BEGIN SELECT RAISE(IGNORE); END")
			}
			decision := "approved"
			if mode == "reject" {
				decision = "rejected"
			}
			_, err := h.DecideApproval(ctx, "approve1", decision, "private")
			if mode == "failed" {
				if err == nil {
					t.Fatal("claimed without evidence")
				}
				var state string
				if e := db.DB.QueryRow("SELECT status FROM approvals").Scan(&state); e != nil || state != "pending" {
					t.Fatal(state, e)
				}
				if n, e := h.PruneAgentHistoryByProfile(ctx); n != 0 || e != nil {
					t.Fatal(n, e)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if decision == "approved" && mode != "lost-result" {
				exec(`UPDATE tool_calls SET result_json='{"id":"tr-0123456789abcdef","note":"private"}',status='completed'`)
			}
			if mode == "migration" {
				exec("CREATE TRIGGER skip_history BEFORE INSERT ON financial_approval_receipts BEGIN SELECT RAISE(IGNORE); END")
				if installFinancialReceipts(ctx, db.DB) == nil {
					t.Fatal("silent migration loss")
				}
				var n int
				if err := db.DB.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='financial_decision'").Scan(&n); err != nil || n != 0 {
					t.Fatal("partial upgrade", n, err)
				}
				exec("DROP TRIGGER skip_history")
			}
			if mode == "existing" || mode == "migration" {
				reopen()
			}
			if mode == "prune" {
				if n, e := h.PruneAgentHistoryByProfile(ctx); n != 1 || e != nil {
					t.Fatal(n, e)
				}
			} else if err := h.DeleteThread(ctx, "thread1"); err != nil {
				t.Fatal(err)
			}
			reopen()
			for _, tbl := range []string{"messages", "threads", "approvals", "tool_calls"} {
				var n int
				if err := db.DB.QueryRow("SELECT count(*) FROM " + tbl).Scan(&n); err != nil || n != 0 {
					t.Fatal(tbl, n, err)
				}
			}
			if _, e := h.DecideApproval(ctx, "approve1", "approved", ""); e == nil {
				t.Fatal("replay")
			}
			var status, plan string
			err = db.DB.QueryRow("SELECT status,plan_id FROM financial_approval_receipts WHERE approval_id='approve1' AND decided_at=? AND tool_name=?", now.Unix(), tool).Scan(&status, &plan)
			if mode == "unrelated" {
				if err != sql.ErrNoRows {
					t.Fatal(err)
				}
				return
			}
			want := "tr-0123456789abcdef"
			if decision == "rejected" || mode == "lost-result" {
				want = ""
			}
			if err != nil || status != decision || plan != want {
				t.Fatal(status, plan, err)
			}
			for _, q := range []string{"DELETE FROM financial_approval_receipts", "UPDATE financial_approval_receipts SET status='expired'", "UPDATE financial_approval_receipts SET plan_id='tr-ffffffffffffffff'"} {
				if _, e := db.DB.Exec(q); e == nil {
					t.Fatal(q)
				}
			}
		})
	}
}
