package core

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestPaperCrashDrill(t *testing.T) {
	root := t.TempDir()
	s := &Store{dir: root, paperGeneration: 4}
	t.Setenv("FASED_PAPER_DRILL_GENERATION", "4")
	s.configurePaperDrill("")
	if s.paperDrill != nil {
		t.Fatal("unpaired")
	}
	s.pairedPaper = true
	s.configurePaperDrill("")
	if s.paperDrill == nil {
		t.Fatal("not armed")
	}
	dir := filepath.Join(root, ".paper-drill-4")
	count := 0
	run := func() error { return runPaperDrill(t.Context(), dir, 4, func() { count++ }) }
	if e := run(); count != 1 {
		t.Fatal(e, count)
	}
	if run() == nil || count != 1 {
		t.Fatal("replayed")
	}
	check := func(want int) {
		d, e := sql.Open("sqlite", filepath.Join(dir, "trade/trade.sqlite"))
		if e != nil {
			t.Fatal(e)
		}
		defer d.Close()
		var fills, pending int
		if e = d.QueryRow("select count(*),sum(task_pending) from paper_fills").Scan(&fills, &pending); e != nil || fills != 2 || pending != want {
			t.Fatal(e, fills, pending)
		}
	}
	check(1)
	link := filepath.Join(dir, "redirect")
	if e := os.Symlink(root, link); e != nil {
		t.Fatal(e)
	}
	if recoverPaperDrill(t.Context(), dir, 5) == nil {
		t.Fatal("link accepted")
	}
	if e := os.Remove(link); e != nil {
		t.Fatal(e)
	}
	if e := recoverPaperDrill(t.Context(), dir, 5); e != nil {
		t.Fatal(e)
	}
	check(0)
	if recoverPaperDrill(t.Context(), dir, 5) == nil {
		t.Fatal("second recovery")
	}
	check(0)
}

func TestPaperDrillShortIndex(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "drill")
	called := false
	_ = runPaperDrill(t.Context(), dir, 4, func() { called = true })
	if !called {
		t.Fatal("missing pending close")
	}
	db := filepath.Join(dir, "trade", "trade.sqlite")
	for suffix, raw := range map[string]string{"-wal": "", "-shm": "abc"} {
		if err := os.WriteFile(db+suffix, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := recoverPaperDrill(t.Context(), dir, 5); err == nil {
		t.Fatal("accepted incomplete index")
	}
	if b, err := os.ReadFile(db + "-shm"); err != nil || string(b) != "abc" {
		t.Fatal("index changed", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending")); err != nil {
		t.Fatal("lost marker", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "desk")); !os.IsNotExist(err) {
		t.Fatal("journal opened")
	}
}
