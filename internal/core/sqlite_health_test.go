package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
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

func TestColdFinancialWALBeforeStartup(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source.sqlite")
	db, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE receipts(cost INTEGER); PRAGMA wal_checkpoint(TRUNCATE); INSERT INTO receipts VALUES(70)"); err != nil {
		t.Fatal(err)
	}
	read := func(path string) []byte {
		t.Helper()
		b, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	for _, rel := range []string{"tasks/tasks.sqlite", "desk/desk.sqlite", "trade/trade.sqlite", "predictions/polymarket.sqlite", "automation/automation.sqlite", "agents.sqlite", "hyperliquid/orders.sqlite"} {
		t.Run(rel, func(t *testing.T) {
			dir := fixtureDir(t)
			path := filepath.Join(dir, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			write := func(suffix string, b []byte) {
				t.Helper()
				if e := os.WriteFile(path+suffix, b, 0600); e != nil {
					t.Fatal(e)
				}
			}
			wal, shm := read(source+"-wal"), read(source+"-shm")
			write("", read(source))
			write("-wal", wal[:len(wal)-1])
			write("-shm", shm)
			// The retired option stops a successful preflight before listener creation.
			start := func() error {
				_, err := prepareServer(t.Context(), dir, "127.0.0.1:0", "", nil, true, fixtureTaskSecrets{}, false, true, "retired")
				return err
			}
			if err := start(); err == nil || !strings.Contains(err.Error(), "unverified SQLite WAL") || strings.Contains(err.Error(), dir) {
				t.Fatalf("damaged evidence passed startup: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "core.sqlite")); !os.IsNotExist(err) {
				t.Fatal("opened workspace before verification")
			}
			if !bytes.Equal(read(path+"-wal"), wal[:len(wal)-1]) || !bytes.Equal(read(path+"-shm"), shm) {
				t.Fatal("changed evidence")
			}
			write("-wal", wal)
			if err := os.Rename(path, path+".saved"); err != nil {
				t.Fatal(err)
			}
			if err := start(); err == nil || !strings.Contains(err.Error(), "incomplete financial database") {
				t.Fatal("orphan sidecars", err)
			}
			if err := os.Rename(path+".saved", path); err != nil {
				t.Fatal(err)
			}
			if err := start(); err == nil || !strings.Contains(err.Error(), "legacy --custody-config") {
				t.Fatal("retry failed", err)
			}
		})
	}
}

func TestBackupColdFinancialWAL(t *testing.T) {
	ctx := t.Context()
	dir := fixtureDir(t)
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "charges.sqlite")
	db, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE charges(amount); INSERT INTO charges VALUES(23); PRAGMA wal_checkpoint(TRUNCATE); INSERT INTO charges VALUES(70)"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "tasks", "tasks.sqlite")
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	read := func(p string) []byte {
		t.Helper()
		b, e := os.ReadFile(p)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	write := func(suffix string, b []byte) {
		t.Helper()
		if e := os.WriteFile(path+suffix, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	wal, shm := read(source+"-wal"), read(source+"-shm")
	write("", read(source))
	write("-shm", shm)
	write("-wal", wal[:len(wal)-1])
	checkDoctor := func(want string) {
		t.Helper()
		for _, report := range InspectStateSQLiteHealth(ctx, dir) {
			if report.Name == "tasks/tasks.sqlite" {
				if report.QuickCheck != want || report.Healthy != (want == "ok") {
					t.Fatalf("doctor: %+v, want %s", report, want)
				}
				return
			}
		}
		t.Fatal("missing Tasks check")
	}
	checkDoctor("unverified-wal")
	if _, err := os.Stat(filepath.Join(dir, "instance.lock")); !os.IsNotExist(err) {
		t.Fatal("created diagnostic lock", err)
	}
	if err := privateFile(filepath.Join(dir, "instance.lock")); err != nil {
		t.Fatal(err)
	}
	checkDoctor("unverified-wal")
	if !bytes.Equal(read(path+"-wal"), wal[:len(wal)-1]) || !bytes.Equal(read(path+"-shm"), shm) {
		t.Fatal("doctor changed evidence")
	}
	for _, action := range []string{"doctor", "snapshot"} {
		t.Run(action, func(t *testing.T) {
			vault := t.TempDir()
			target := filepath.Join(vault, "custody.sqlite")
			if err := privateFile(filepath.Join(vault, "signer.lock")); err != nil {
				t.Fatal(err)
			}
			for _, suffix := range []string{"", "-shm", "-wal"} {
				if err := os.WriteFile(target+suffix, read(path+suffix), 0600); err != nil {
					t.Fatal(err)
				}
			}
			dst := filepath.Join(t.TempDir(), "stage.sqlite")
			if action == "doctor" {
				if report := InspectSQLiteHealth(ctx, target); report.Healthy || report.QuickCheck != "unverified-wal" {
					t.Fatalf("signer doctor: %+v", report)
				}
			} else if err := SnapshotSQLite(ctx, target, dst); err == nil || !strings.Contains(err.Error(), "unverified SQLite WAL") {
				t.Fatalf("signer snapshot: %v", err)
			}
			if _, err := os.Stat(dst); !os.IsNotExist(err) {
				t.Fatal("published damaged snapshot")
			}
			for _, suffix := range []string{"", "-shm", "-wal"} {
				if !bytes.Equal(read(target+suffix), read(path+suffix)) {
					t.Fatal("changed signer evidence", suffix)
				}
			}
			if err := os.WriteFile(target+"-wal", wal, 0600); err != nil {
				t.Fatal(err)
			}
			if report := InspectSQLiteHealth(ctx, target); !report.Healthy {
				t.Fatal(report)
			}
			if err := SnapshotSQLite(ctx, target, dst); err != nil {
				t.Fatal(err)
			}
		})
	}
	stage := t.TempDir()
	if _, err = StageStateFilesForBackup(ctx, dir, stage, false, true, ""); err == nil || !strings.Contains(err.Error(), "unverified SQLite WAL") {
		t.Fatalf("staged damaged charge evidence: %v", err)
	}
	if !bytes.Equal(read(path+"-wal"), wal[:len(wal)-1]) || !bytes.Equal(read(path+"-shm"), shm) {
		t.Fatal("changed cold evidence")
	}
	if entries, e := os.ReadDir(stage); e != nil || len(entries) != 0 {
		t.Fatal("partial staging", e)
	}
	write("-wal", wal)
	checkDoctor("ok")
	if _, err = StageStateFilesForBackup(ctx, dir, stage, false, true, ""); err != nil {
		t.Fatal(err)
	}
	snapshot, err := sql.Open("sqlite", filepath.Join(stage, "tasks", "tasks.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	var amount int
	if err = snapshot.QueryRow("SELECT sum(amount) FROM charges").Scan(&amount); err != nil || amount != 93 {
		t.Fatal("charge omitted", amount, err)
	}
	for _, rel := range []string{"marketdata/recorder_2026_12_29.sqlite", "marketdata/candles_2026_12.sqlite"} {
		t.Run(rel, func(t *testing.T) {
			target := filepath.Join(dir, rel)
			if e := os.MkdirAll(filepath.Dir(target), 0700); e != nil {
				t.Fatal(e)
			}
			for suffix, b := range map[string][]byte{"": read(source), "-wal": wal[:len(wal)-1], "-shm": shm} {
				if e := os.WriteFile(target+suffix, b, 0600); e != nil {
					t.Fatal(e)
				}
			}
			func() {
				lock, e := LockInstance(filepath.Join(dir, "instance.lock"))
				if e != nil {
					t.Fatal(e)
				}
				defer lock.Close()
				for _, r := range InspectStateSQLiteHealth(ctx, dir) {
					if r.Name == rel && (r.Healthy || r.QuickCheck != "unverified-wal") {
						t.Errorf("busy doctor: %+v", r)
					}
				}
				if _, e := StageStateFilesForBackup(ctx, dir, t.TempDir(), true, true, ""); e == nil {
					t.Error("busy backup accepted torn partition")
				}
				if !bytes.Equal(read(target+"-shm"), shm) {
					t.Fatal("busy inspection changed WAL index")
				}
			}()
			if _, e := StageStateFilesForBackup(ctx, dir, t.TempDir(), false, true, ""); e != nil {
				t.Fatal("excluded partition", e)
			}
			stage := t.TempDir()
			if _, e := StageStateFilesForBackup(ctx, dir, stage, true, true, ""); e == nil || !strings.Contains(e.Error(), "unverified SQLite WAL") {
				t.Errorf("snapshot accepted damaged partition: %v", e)
			}
			if entries, e := os.ReadDir(stage); e != nil || len(entries) != 0 {
				t.Error("partial stage", e)
			}
			check := func(owner *Store, want string) {
				t.Helper()
				for _, r := range inspectStateSQLiteHealth(ctx, dir, owner) {
					if r.Name == rel {
						if r.QuickCheck != want || r.Healthy != (want == "ok") {
							t.Errorf("doctor: %+v want %s", r, want)
						}
						return
					}
				}
				t.Error("omitted partition")
			}
			check(nil, "unverified-wal")
			owner := reopenFixtureStore(t, dir)
			owner.providerFixture = true
			check(owner, "unverified-wal")
			if owner.marketData.current.Load() != nil {
				t.Fatal("doctor initialized market service")
			}
			if _, e := owner.marketDataService(); e != nil {
				t.Fatal(e)
			}
			check(owner, "unverified-wal")
			const origin = "http://127.0.0.1:7331"
			h, e := NewHTTPHandler(owner, origin, "", nil)
			if e != nil {
				t.Fatal(e)
			}
			probe := func(private bool, query, want string) {
				t.Helper()
				req := httptest.NewRequest("GET", origin+"/api/v1/health"+query, nil)
				rec := httptest.NewRecorder()
				if private {
					privateIPCHandler(h).ServeHTTP(rec, req)
				} else {
					h.ServeHTTP(rec, req)
				}
				var result struct {
					MarketPartitions []SQLiteHealthReport `json:"marketPartitions"`
				}
				if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
					t.Fatal("probe", rec.Code)
				}
				if want == "" {
					if result.MarketPartitions != nil {
						t.Fatal("partition disclosure")
					}
					return
				}
				for _, v := range result.MarketPartitions {
					if v.Name == rel {
						if v.QuickCheck != want || v.Healthy != (want == "ok") {
							t.Fatal(v)
						}
						return
					}
				}
				t.Fatal("missing partition report", rel)
			}
			probe(false, "?partitions=check", "")
			probe(true, "?restart=check", "")
			probe(true, "?partitions=check", "unverified-wal")
			if _, e := stageStateFilesForBackup(ctx, dir, t.TempDir(), true, true, "", owner); e == nil {
				t.Fatal("owner copied damaged partition")
			}
			if !bytes.Equal(read(target), read(source)) || !bytes.Equal(read(target+"-wal"), wal[:len(wal)-1]) || !bytes.Equal(read(target+"-shm"), shm) {
				t.Fatal("evidence changed")
			}
			if e := os.WriteFile(target+"-wal", wal, 0600); e != nil {
				t.Fatal(e)
			}
			check(owner, "ok")
			probe(true, "?partitions=check", "ok")
			if _, e := stageStateFilesForBackup(ctx, dir, t.TempDir(), true, true, "", owner); e != nil {
				t.Fatal(e)
			}
			if e := owner.Close(); e != nil {
				t.Fatal(e)
			}
			check(nil, "ok")
			if _, e := StageStateFilesForBackup(ctx, dir, t.TempDir(), true, true, ""); e != nil {
				t.Fatal(e)
			}
		})
	}
}
