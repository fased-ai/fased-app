package custody

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestSignerColdWALLock(t *testing.T) {
	ctx := t.Context()
	cfg := a6Config(t)
	s := a6Open(t, cfg)
	if err := s.ConfigureOwnerAuth(ctx, a6Password); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	before, err := s.LockVault(ctx, "manual", "owner")
	if err != nil || !before.Locked {
		t.Fatal(before, err)
	}
	path := filepath.Join(cfg.DataDir, vaultDirName, custodyDBName)
	read := func(name string) []byte {
		t.Helper()
		b, e := os.ReadFile(path + name)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	write := func(name string, data []byte) {
		t.Helper()
		if e := os.WriteFile(path+name, data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	// Save a quiescent crash image before graceful close checkpoints the lock.
	db, wal, shm := read(""), read("-wal"), read("-shm")
	if len(wal) <= 32 {
		t.Fatal("no committed lock frames")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	write("", db)
	torn := wal[:32]
	write("-wal", torn)
	write("-shm", shm)
	if unsafe, e := NewService(cfg); e == nil {
		defer unsafe.Close()
		st, err := unsafe.GetVaultLockStatus(ctx)
		t.Fatalf("signer accepted torn lock commit: locked=%t err=%v", st.Locked, err)
	}
	if !bytes.Equal(read(""), db) || !bytes.Equal(read("-wal"), torn) || !bytes.Equal(read("-shm"), shm) {
		t.Fatal("damaged evidence modified")
	}
	called := false
	changed, err := RecoverOwnersOffline(ctx, []string{cfg.DataDir}, "fixture-replacement-pass", true, func() error {
		called = true
		return nil
	})
	if err == nil || changed || called {
		t.Fatalf("offline recovery accepted torn WAL: changed=%t called=%t err=%v", changed, called, err)
	}
	if !bytes.Equal(read(""), db) || !bytes.Equal(read("-wal"), torn) || !bytes.Equal(read("-shm"), shm) {
		t.Fatal("offline recovery modified damaged evidence")
	}
	write("-wal", wal)
	recovered := a6Open(t, cfg)
	st, err := recovered.GetVaultLockStatus(ctx)
	if err != nil || !st.Locked || st.LockedAt != before.LockedAt || len(recovered.masterKey) != 0 {
		t.Fatal("lock not recovered", st, err)
	}
}
