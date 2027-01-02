package trade

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPaperCopyCannotBecomeOrdinaryTrade(t *testing.T) {
	a, err := NewPaperAuthority(t.Context(), t.TempDir(), fixedPaperBars())
	if err != nil {
		t.Fatal(err)
	}
	root := a.svc.cfg.DataDir
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, tradeDirName, tradeDBName))
	if err != nil {
		t.Fatal(err)
	}
	copyRoot := t.TempDir()
	dir := filepath.Join(copyRoot, tradeDirName)
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, tradeDBName), b, 0600); err != nil {
		t.Fatal(err)
	}
	// v0.7.6 and pre-standby 0.7.7 both require this policy seed at startup.
	db, err := sql.Open("sqlite", filepath.Join(dir, tradeDBName))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT OR IGNORE INTO trade_policy(id, payload_json, updated_at) VALUES(1, ?, ?)`, "{}", 1)
	db.Close()
	if err == nil || !strings.Contains(err.Error(), "supervised Paper ledger") {
		t.Errorf("legacy startup accepted copy: %v", err)
	}
	for _, name := range []string{"instance.lock", filepath.Join("signer-vault", "signer.lock")} {
		f, e := os.OpenFile(filepath.Join(root, name), os.O_CREATE|os.O_RDWR, 0600)
		if e == nil {
			f.Close()
			t.Fatal("legacy lock opened")
		}
	}
	for _, p := range []string{copyRoot, root} {
		s, e := NewService(Config{DataDir: p})
		if s != nil {
			s.Close()
		}
		if !errors.Is(e, errPaperFence) {
			t.Errorf("ordinary service adopted dedicated ledger: %v", e)
		}
	}
}
