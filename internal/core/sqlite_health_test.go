package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

func TestSQLiteQuickCheckAndWALCheckpoint(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore failed: %v", err)
	}
	defer s.Close()

	if err := sqliteQuickCheck(context.Background(), s.db, "core.sqlite"); err != nil {
		t.Fatalf("quick_check on healthy core.sqlite failed: %v", err)
	}

	// Initialize agents.sqlite too and verify WAL checkpoint covers both DBs cleanly.
	if _, err := s.History.CreateThread(context.Background(), "wen-operator", "Checkpoint check", "", ""); err != nil {
		t.Fatalf("CreateThread failed: %v", err)
	}
	if err := s.CheckpointWAL(context.Background()); err != nil {
		t.Fatalf("CheckpointWAL failed: %v", err)
	}

	// Reopening an existing store passes startup quick_check cleanly.
	if err := s.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("reopen OpenStore failed: %v", err)
	}
	_ = reopened.Close()

	// Corrupted core.sqlite must be rejected at startup.
	corruptDir := t.TempDir()
	if err := os.Chmod(corruptDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corruptDir, "core.sqlite"), []byte("not-a-valid-sqlite-database-file"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(corruptDir); err == nil {
		t.Fatal("OpenStore unexpectedly opened corrupted core.sqlite")
	}
}

func TestF4SnapshotPublication(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "source #1.sqlite"), filepath.Join(dir, "previous.sqlite")
	db, err := sqliteutil.Open(src, sqliteutil.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE sample(id); INSERT INTO sample VALUES(7)"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	bad := filepath.Join(dir, "bad.sqlite")
	if err = os.WriteFile(bad, []byte("bad sqlite"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path string
		ctx        context.Context
	}{{"cancel", src, canceled}, {"corrupt", bad, ctx}} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(dst, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := SnapshotSQLite(tc.ctx, tc.path, dst); err == nil {
				t.Fatal("published failed snapshot")
			}
			if b, err := os.ReadFile(dst); err != nil || string(b) != "keep" {
				t.Fatal("lost prior snapshot", err)
			}
		})
	}
	if err = SnapshotSQLite(ctx, src, dst); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dst); err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatal("snapshot permissions", err)
	}
	if err = SnapshotSQLite(ctx, src, src+"-wal"); err == nil {
		t.Error("accepted WAL destination")
	}
	if err = SnapshotSQLite(ctx, src, src); err == nil {
		t.Error("accepted same-file snapshot")
	}
	for _, path := range []string{src, dst} {
		reader, err := sqliteutil.Open(path, sqliteutil.OpenOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		var id int
		err = reader.QueryRow("SELECT id FROM sample").Scan(&id)
		reader.Close()
		if err != nil || id != 7 {
			t.Error("snapshot or original changed", err)
		}
	}
}

func TestF4Inventory(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	missing := filepath.Join(dir, "missing.sqlite")
	if report := InspectSQLiteHealth(ctx, missing); report.Exists || report.QuickCheck != "missing" {
		t.Fatal(report)
	}
	if err := (&Store{dir: dir}).CheckpointWAL(ctx); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("inspection created files", err)
	}
	if !IsAllowedOptionalStateSQLitePath("marketdata/recorder_2024_02_29.sqlite") {
		t.Fatal("valid leap day excluded")
	}
	for _, bad := range []string{"marketdata/candles_2025_13.sqlite", "marketdata/recorder_2025_02_29.sqlite", "marketdata/../core.sqlite", "marketdata/recorder_2024_02_29.sqlite-wal"} {
		if IsAllowedOptionalStateSQLitePath(bad) {
			t.Error("unexpected partition", bad)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := (&Store{dir: dir}).CheckpointWALOnShutdown(canceled); !errors.Is(err, context.Canceled) {
		t.Error("cancellation hidden", err)
	}
}

func TestF4CheckpointContinues(t *testing.T) {
	dir := t.TempDir()
	open := func(name string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		db, err := sqliteutil.Open(path, sqliteutil.OpenOptions{RegisterForMaintenance: true, BusyTimeoutMs: 25})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { sqliteutil.UnregisterDB(db); db.Close() })
		if _, err = db.Exec("CREATE TABLE live(id); INSERT INTO live VALUES(1)"); err != nil {
			t.Fatal(err)
		}
		return path
	}
	first := sqliteutil.LookupRegisteredDB(open("core.sqlite"))
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	// A second error must not mask the first or stop the next live handle.
	if err := os.Mkdir(filepath.Join(dir, "solana-tokens.sqlite"), 0700); err != nil {
		t.Fatal(err)
	}
	last := open("tasks/tasks.sqlite")
	s := &Store{db: first, dir: dir}
	if err := s.CheckpointWALOnShutdown(t.Context()); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatal("lost first error", err)
	}
	if wal, err := os.Stat(last + "-wal"); err != nil || wal.Size() != 0 {
		t.Fatal("later WAL not truncated", err)
	}
	if err := sqliteutil.LookupRegisteredDB(last).Ping(); err != nil {
		t.Fatal("borrowed handle closed", err)
	}
}
