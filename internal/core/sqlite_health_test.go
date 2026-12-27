package core

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"modernc.org/sqlite"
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

func TestInstalledSQLiteCommitSurvivesExit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux data sync")
	}
	if dir := os.Getenv("FASED_TEST_SQLITE_EXIT_DIR"); dir != "" {
		srv, err := prepareServer(t.Context(), dir, "127.0.0.1:0", "", nil, true, fixtureTaskSecrets{}, false, true)
		if err != nil {
			t.Fatal(err)
		}
		if !sqlite.FdatasyncEnabled() {
			t.Fatal("installed Core still flushes nonessential timestamps")
		}
		db := srv.Store.db
		var sync int
		var journal string
		if err = db.QueryRow("pragma synchronous").Scan(&sync); err != nil || sync != 2 {
			t.Fatalf("synchronous %d: %v", sync, err)
		}
		if err = db.QueryRow("pragma journal_mode").Scan(&journal); err != nil || journal != "wal" {
			t.Fatalf("journal %s: %v", journal, err)
		}
		if _, err = db.Exec("CREATE TABLE durable_probe (n INTEGER); INSERT INTO durable_probe VALUES (42)"); err != nil {
			t.Fatal(err)
		}
		os.Exit(23) // Do not close SQLite or checkpoint its WAL.
	}
	dir := fixtureDir(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestInstalledSQLiteCommitSurvivesExit$")
	cmd.Env = append(os.Environ(), "FASED_TEST_SQLITE_EXIT_DIR="+dir)
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 23 {
		t.Fatalf("child: %v %s", err, out)
	}
	p := filepath.Join(dir, "core.sqlite")
	if st, err := os.Stat(p + "-wal"); err != nil || st.Size() == 0 {
		t.Fatal("missing WAL", err)
	}
	db, err := sql.Open("sqlite", sqliteDSN(p))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var got int
	if err = db.QueryRow("SELECT n FROM durable_probe").Scan(&got); err != nil || got != 42 {
		t.Fatalf("read back %d: %v", got, err)
	}
	if err = sqliteQuickCheck(t.Context(), db, "core.sqlite"); err != nil {
		t.Fatal(err)
	}
}
