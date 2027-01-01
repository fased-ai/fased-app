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
