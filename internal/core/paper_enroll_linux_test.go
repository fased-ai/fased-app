package core

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestPaperEnrollment(t *testing.T) {
	t.Run("strict", func(t *testing.T) { testEnrollment(t, false) })
	t.Run("reviewed", func(t *testing.T) { testEnrollment(t, true) })
}
func testEnrollment(t *testing.T, reviewed bool) {
	base := fixtureDir(t)
	core, signer, path := base+"/core", base+"/signer", base+"/authority/current"
	vault := signer + "/signer-vault"
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	sqlRun := func(p, q string) {
		t.Helper()
		must(os.MkdirAll(filepath.Dir(p), 0700))
		db, e := sql.Open("sqlite", p)
		must(e)
		_, e = db.Exec(q)
		must(e)
		must(db.Close())
		must(os.Chmod(p, 0600))
	}
	tables := map[string]string{
		core + "/core.sqlite":                   "CREATE TABLE instance(id,instance_id);INSERT INTO instance VALUES(1,'synthetic')",
		vault + "/custody.sqlite":               "CREATE TABLE ledger(state);CREATE TABLE evm_ledger(id,chain_id,state,kind,error_msg);CREATE TABLE evm_transfer_intents(ledger_id,chain_id);CREATE TABLE signer_meta(id,audit_hmac_nonce,audit_hmac_ciphertext);INSERT INTO signer_meta VALUES(1,zeroblob(12),zeroblob(48))",
		core + "/trade/trade.sqlite":            `CREATE TABLE trade_kill(id,active,resume_pending);INSERT INTO trade_kill VALUES(1,1,0);CREATE TABLE trade_bots(status,payload_json);CREATE TABLE trade_effects(delivered);CREATE TABLE trade_plans(status,payload_json);CREATE TABLE trade_reservations(id);CREATE TABLE paper_fills(task_pending)`,
		core + "/tasks/tasks.sqlite":            `CREATE TABLE tasks(id,status,next_run_at,attachments_json);CREATE TABLE task_runs(id,task_id,status,cost_microusd)`,
		core + "/automation/automation.sqlite":  `CREATE TABLE control_state(id,paused);INSERT INTO control_state VALUES(1,1);CREATE TABLE triggers(enabled)`,
		core + "/agents.sqlite":                 `CREATE TABLE approvals(status,tool_call_id,thread_id,message_id,tool_name,created_at,decided_at);CREATE TABLE tool_calls(status,id,tier,thread_id,message_id,tool_name,completed_at)`,
		core + "/predictions/polymarket.sqlite": `CREATE TABLE polygon_holds(id);CREATE TABLE polygon_fills(id);CREATE TABLE polymarket_redemptions(id);CREATE TABLE polymarket_orders(execution_mode)`,
	}
	for p, q := range tables {
		sqlRun(p, q)
	}
	must(os.Mkdir(filepath.Dir(path), 0700))
	quota := core + "/service-quotas.json"
	clean := []byte(`[{"serviceId":"demo"}]`)
	must(os.WriteFile(quota, clean, 0600))
	locks := []string{core + "/instance.lock", vault + "/signer.lock"}
	for _, p := range locks {
		must(os.WriteFile(p, []byte("retained"), 0600))
	}
	id, e := backup.RetirementIdentity(core + "/core.sqlite")
	must(e)
	sid, e := backup.RetirementIdentity(vault + "/custody.sqlite")
	must(e)
	var review string
	enroll := func() error {
		if review != "" {
			return enrollReviewedPair(t.Context(), core, signer, path, id, sid, review)
		}
		return enrollPaperPair(t.Context(), core, signer, path, id, sid)
	}
	refuse := func() {
		t.Helper()
		if e := enroll(); e == nil {
			t.Fatal("unexpected enrollment")
		}
		for _, p := range locks {
			b, e := os.ReadFile(p)
			must(e)
			if string(b) != "retained" {
				t.Fatal("changed old lock")
			}
		}
		for _, p := range []string{core + "/paper.authority", vault + "/paper.authority", path} {
			if _, e := os.Lstat(p); !os.IsNotExist(e) {
				t.Fatal("partial publication")
			}
		}
	}
	must(checkReviewedHandoff(t.Context(), core, "", &trade.PaperHistory{}))
	for _, p := range locks {
		held, e := LockInstance(p)
		must(e)
		refuse()
		must(held.Close())
	}
	sqlRun(vault+"/custody.sqlite", "INSERT INTO ledger VALUES('unknown')")
	refuse()
	sqlRun(vault+"/custody.sqlite", "DELETE FROM ledger")
	sid = "wrong"
	refuse()
	sid, e = backup.RetirementIdentity(vault + "/custody.sqlite")
	must(e)
	must(os.WriteFile(quota, []byte(`[{"serviceId":"demo","heldRequestsMonth":1,"dayUtc":"2026-01-02","monthUtc":"2026-01"}]`), 0600))
	refuse()
	must(os.WriteFile(quota, clean, 0600))
	for _, v := range []struct{ db, insert, undo string }{
		{"trade/trade", "INSERT INTO trade_effects VALUES(0)", "DELETE FROM trade_effects"},
		{"trade/trade", "INSERT INTO paper_fills VALUES(1)", "DELETE FROM paper_fills"},
		{"trade/trade", "UPDATE trade_kill SET active=0", "UPDATE trade_kill SET active=1"},
		{"tasks/tasks", `INSERT INTO tasks VALUES('t','paused',0,'{"grantId":"saved"}')`, "DELETE FROM tasks"},
		{"tasks/tasks", "INSERT INTO task_runs VALUES('id','t','uncertain',0)", "DELETE FROM task_runs"},
		{"predictions/polymarket", "INSERT INTO polygon_holds VALUES(1)", "DELETE FROM polygon_holds"},
		{"agents", "INSERT INTO approvals(status) VALUES('pending')", "DELETE FROM approvals"},
		{"automation/automation", "UPDATE control_state SET paused=0", "UPDATE control_state SET paused=1"},
	} {
		p := core + "/" + v.db + ".sqlite"
		sqlRun(p, v.insert)
		refuse()
		sqlRun(p, v.undo)
	}
	agents := core + "/agents.sqlite"
	sqlRun(agents, `INSERT INTO tool_calls VALUES('awaiting_approval','call','action','thread','msg','tool',0)`)
	refuse()
	sqlRun(agents, `INSERT INTO approvals VALUES('rejected','call','thread','other','tool',1,2)`)
	refuse()
	sqlRun(agents, "UPDATE approvals SET message_id='msg';INSERT INTO approvals SELECT * FROM approvals")
	refuse()
	sqlRun(agents, "DELETE FROM approvals WHERE rowid=2;UPDATE tool_calls SET status='running'")
	refuse()
	sqlRun(agents, "UPDATE tool_calls SET status='awaiting_approval'")
	must(checkReviewedHandoff(t.Context(), core, "", &trade.PaperHistory{}))
	if reviewed {
		effect := trade.Effect{Ref: trade.VenueOrderRef{AccountID: "venue:local", Venue: "hyperliquid", Network: "testnet", Symbol: "BTC", OrderID: "123456"}, ID: "55", AtMS: 10001, Price: "1", Quantity: "1", Side: "buy"}
		key, e := json.Marshal(effect.Ref)
		must(e)
		raw, e := json.Marshal(effect)
		must(e)
		db := core + "/trade/trade.sqlite"
		sqlRun(db, fmt.Sprintf(`ALTER TABLE trade_effects ADD effect_id TEXT;ALTER TABLE trade_effects ADD order_key TEXT;ALTER TABLE trade_effects ADD payload_json TEXT;ALTER TABLE trade_effects ADD occurred_ms INTEGER;INSERT INTO trade_effects VALUES(0,'%s','%s','%s',10001)`, effect.Key(), key, raw))
		task := core + "/tasks/tasks.sqlite"
		sqlRun(task, "ALTER TABLE tasks ADD created_at;INSERT INTO tasks VALUES('old','stopped',0,'{}',10)")
		refuse()
		sum := sha256.New()
		fmt.Fprintln(sum, "Fased Paper unbound HL Testnet v1")
		for _, val := range []string{effect.Key(), string(key), string(raw), "10001"} {
			fmt.Fprintf(sum, "%d:%s", len(val), val)
		}
		review = fmt.Sprintf("%x", sum.Sum(nil))
		refuse()
		sqlRun(task, "UPDATE tasks SET created_at=11")
		must(checkReviewedHandoff(t.Context(), core, review, &trade.PaperHistory{}))
		sqlRun(db, `INSERT INTO trade_plans VALUES('completed','{"settledLegs":{"123456":{}}}')`)
		refuse()
		sqlRun(db, "DELETE FROM trade_plans;UPDATE trade_effects SET payload_json=payload_json||' '")
		refuse()
		sqlRun(db, "UPDATE trade_effects SET payload_json=rtrim(payload_json), delivered=1")
		refuse()
		sqlRun(db, "UPDATE trade_effects SET delivered=0")
	}
	sums := map[string][32]byte{}
	for p := range tables {
		b, e := os.ReadFile(p)
		must(e)
		sums[p] = sha256.Sum256(b)
	}
	must(enroll())
	for p, sum := range sums {
		b, e := os.ReadFile(p)
		must(e)
		if sha256.Sum256(b) != sum {
			t.Fatal("database changed", filepath.Base(p))
		}
	}
	for _, p := range locks {
		if f, e := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0600); e == nil {
			f.Close()
			t.Fatal("legacy open succeeded")
		}
		f, e := sqliteutil.PairedExecutorFile(filepath.Dir(p), filepath.Base(p))
		must(e)
		must(f.Close())
		b, e := os.ReadFile(filepath.Join(filepath.Dir(p), ".paper-locks", filepath.Base(p)))
		must(e)
		if !bytes.Equal(b, []byte("retained")) {
			t.Fatal("original lost")
		}
	}
	if _, e := PrepareInstalled(t.Context(), core, "127.0.0.1:0", "", nil); e == nil {
		t.Fatal("unbound startup after enrollment")
	}
	before, e := os.ReadFile(path)
	must(e)
	if reviewed && !bytes.Contains(before, []byte("\n"+review+"\n")) {
		t.Fatal("missing review")
	}
	if enroll() == nil {
		t.Fatal("enrollment replay")
	}
	after, e := os.ReadFile(path)
	must(e)
	if !bytes.Equal(before, after) {
		t.Fatal("overwritten authority")
	}
}

func TestPaperEnrollmentRestoreFence(t *testing.T) {
	dir := fixtureDir(t)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	s, e := OpenStore(dir)
	must(e)
	defer s.Close()
	must(os.WriteFile(filepath.Join(dir, "paper.authority"), []byte("/offline/authority\n"), 0600))
	in := bytes.NewReader([]byte("never extract"))
	_, e = s.restoreExclusive(t.Context(), in, "unused", "test", "")
	if e == nil || in.Len() != len("never extract") {
		t.Fatal("restore consumed input on enrolled profile")
	}
}
