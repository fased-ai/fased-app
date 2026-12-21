package miningcompat

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestRequiredCapabilities(t *testing.T) {
	if err := Current().Check(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Contract){
		func(c *Contract) { c.Signer-- }, func(c *Contract) { c.Mining++ }, func(c *Contract) { c.Tasks++ },
		func(c *Contract) { c.Passwordless = false }, func(c *Contract) { c.FiniteTasks = false }, func(c *Contract) { c.Receipts = false },
	} {
		c := Current()
		change(&c)
		if c.Check() == nil {
			t.Errorf("accepted incompatible contract %+v", c)
		}
	}
}

func TestUpdateDefersOnDurableObligations(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	check := func(idle bool) {
		t.Helper()
		if err := CheckIdle(ctx, dir); (err == nil) != idle {
			t.Fatalf("expected idle=%v, got %v", idle, err)
		}
	}
	check(true)
	for _, store := range []string{"mining", "tasks"} {
		path := filepath.Join(dir, store)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", filepath.Join(path, store+".sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		exec := func(stmt string) {
			t.Helper()
			if _, err := db.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
		checkUnreadable := func() { exec("PRAGMA user_version=90"); check(false); exec("PRAGMA user_version=0") }
		if store == "mining" {
			exec("CREATE TABLE mining_sessions(status); CREATE TABLE mining_pending_commits(id); CREATE TABLE mining_entries(kind,status,revealed,sol_escape)")
			check(true)
			exec("INSERT INTO mining_sessions VALUES('active')")
			check(false)
			exec("UPDATE mining_sessions SET status='closed'; INSERT INTO mining_pending_commits VALUES(1)")
			check(false)
			exec("DELETE FROM mining_pending_commits; INSERT INTO mining_entries VALUES('commit','pending',0,0)")
			check(false)
			exec("UPDATE mining_entries SET status='confirmed'")
			check(false)
			exec("UPDATE mining_entries SET revealed=1")
			check(true)
		} else {
			exec("CREATE TABLE tasks(goal_domain,status); INSERT INTO tasks VALUES('mining','active')")
			check(false)
			exec("UPDATE tasks SET status='completed'")
			check(true)
		}
		checkUnreadable()
		if err := MarkSchema(db, 1); err != nil {
			t.Fatal(err)
		}
		check(true)
		if store == "tasks" {
			exec("CREATE TABLE mining_group_members(pending_slot); INSERT INTO mining_group_members VALUES(20)")
			if err := MarkSchema(db, TaskSchema); err != nil {
				t.Fatal(err)
			}
			if err := MarkSchema(db, 1); err == nil {
				t.Fatal("downgrade accepted")
			}
			check(false)
			exec("UPDATE mining_group_members SET pending_slot=0")
			check(true)
		}
	}
}

func TestStep8BusyUpdateAndLaterCommit(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "tasks"), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "tasks", "tasks.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("PRAGMA journal_mode=DELETE;CREATE TABLE tasks(goal_domain,status);INSERT INTO tasks VALUES ('mining','completed')"); err != nil {
		t.Fatal(err)
	}
	if err = CheckIdle(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("BEGIN EXCLUSIVE; UPDATE tasks SET status='active'"); err != nil {
		t.Fatal(err)
	}
	if err = CheckIdle(ctx, dir); err == nil {
		t.Error("busy store treated as idle")
	}
	if _, err = db.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if err = CheckIdle(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE tasks SET status='active'"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = CheckIdle(ctx, dir); err == nil {
		t.Fatal("accepted later commitment after reopening")
	}
}
