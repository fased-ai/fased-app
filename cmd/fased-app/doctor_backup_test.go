package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
)

func TestDoctorAndBackupRestoreLifecycle(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src-data")
	if err := os.MkdirAll(srcDir, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := core.OpenStore(srcDir)
	if err != nil {
		t.Fatalf("OpenStore failed: %v", err)
	}
	th, err := store.CreateThread(t.Context(), "wen-operator", "Backup Continuity Thread", "", "")
	if err != nil {
		t.Fatalf("CreateThread failed: %v", err)
	}

	// 1. fased doctor --json works cleanly against populated dataDir.
	var docOut bytes.Buffer
	if err := run([]string{"doctor", "--data-dir", srcDir, "--json"}, nil, &docOut, io.Discard); err != nil {
		t.Fatalf("doctor failed: %v", err)
	}
	var doc doctorReport
	if err := json.Unmarshal(docOut.Bytes(), &doc); err != nil {
		t.Fatalf("invalid doctor json: %v\n%s", err, docOut.String())
	}
	if !doc.Healthy || !doc.DataDirExists || !doc.DataDirPrivate || len(doc.Databases) != 2 {
		t.Fatalf("unexpected doctor report: %+v", doc)
	}
	for _, db := range doc.Databases {
		if !db.Exists || !db.Healthy || db.QuickCheck != "ok" {
			t.Fatalf("expected healthy database %s, got %+v", db.Name, db)
		}
	}

	// 2. Hot backup succeeds while store is open (VACUUM INTO).
	archivePath := filepath.Join(tmp, "fased-backup.tar.gz")
	var bkOut bytes.Buffer
	if err := run([]string{"backup", "--data-dir", srcDir, "--out", archivePath, "--json"}, nil, &bkOut, io.Discard); err != nil {
		t.Fatalf("backup failed: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// 3. Restore into a fresh directory reproduces both core.sqlite & agents.sqlite cleanly.
	dstDir := filepath.Join(tmp, "dst-data")
	var rsOut bytes.Buffer
	if err := run([]string{"restore", "--from", archivePath, "--data-dir", dstDir, "--json"}, nil, &rsOut, io.Discard); err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	restored, err := core.OpenStore(dstDir)
	if err != nil {
		t.Fatalf("OpenStore on restored dir failed: %v", err)
	}
	detail, err := restored.GetThread(t.Context(), th.ID)
	if err != nil || detail.Thread.Title != "Backup Continuity Thread" {
		t.Fatalf("restored thread mismatch: detail=%+v err=%v", detail, err)
	}
	_ = restored.Close()

	// 4. Restore refuses overwriting existing state without --force, succeeds with --force.
	if err := run([]string{"restore", "--from", archivePath, "--data-dir", dstDir}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("restore without --force unexpectedly overwrote existing core.sqlite")
	}
	if err := run([]string{"restore", "--from", archivePath, "--data-dir", dstDir, "--force"}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("restore --force failed: %v", err)
	}

	// 5. Restore refuses overwriting a locked/running instance even with --force.
	lock, err := core.LockInstance(filepath.Join(dstDir, "instance.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := run([]string{"restore", "--from", archivePath, "--data-dir", dstDir, "--force"}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("restore unexpectedly ran while instance.lock was held")
	}
}

func TestBackupRestoreOptionalStage1To3SQLiteAndNoRawKey(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src-stage1to3")
	if err := os.MkdirAll(srcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := core.OpenStore(srcDir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	labFile := filepath.Join(srcDir, "quantlab", "lab.sqlite")
	if err := os.MkdirAll(filepath.Dir(labFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcDir, "integrations"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "integrations", "integrations.key"), make([]byte, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = core.SnapshotSQLite(t.Context(), filepath.Join(srcDir, "core.sqlite"), labFile)
	_ = store.Close()

	archivePath := filepath.Join(tmp, "stage1to3-backup.tar.gz")
	var bkOut bytes.Buffer
	if err := run([]string{"backup", "--data-dir", srcDir, "--out", archivePath, "--json"}, nil, &bkOut, io.Discard); err != nil {
		t.Fatalf("backup failed: %v", err)
	}
	var bkManifest struct {
		Files map[string]string `json:"files"`
	}
	if err := json.Unmarshal(bkOut.Bytes(), &bkManifest); err != nil {
		t.Fatalf("invalid backup json: %v", err)
	}
	if bkManifest.Files["quantlab/lab.sqlite"] == "" {
		t.Fatalf("expected quantlab/lab.sqlite in backup manifest, got %+v", bkManifest.Files)
	}
	if bkManifest.Files["integrations/integrations.key"] != "" {
		t.Fatal("backup unexpectedly included raw integrations.key")
	}

	dstDir := filepath.Join(tmp, "dst-stage1to3")
	if err := run([]string{"restore", "--from", archivePath, "--data-dir", dstDir, "--json"}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	rep := core.InspectSQLiteHealth(t.Context(), filepath.Join(dstDir, "quantlab", "lab.sqlite"))
	if !rep.Exists || !rep.Healthy {
		t.Fatalf("expected healthy restored quantlab/lab.sqlite, got %+v", rep)
	}
}

func TestSprint4ABackupRestoreDynamicMarketDataAndSolTokensSQLite(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src-dyn")
	store, err := core.OpenStore(srcDir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	mdDir := filepath.Join(srcDir, "marketdata")
	if err := os.MkdirAll(mdDir, 0o700); err != nil {
		t.Fatal(err)
	}
	solTokensFile := filepath.Join(srcDir, "solana-tokens.sqlite")
	candlesFile := filepath.Join(mdDir, "candles_2026_12.sqlite")
	recorderFile := filepath.Join(mdDir, "recorder_2026_12_02.sqlite")
	for _, dst := range []string{solTokensFile, candlesFile, recorderFile} {
		if err := core.SnapshotSQLite(t.Context(), filepath.Join(srcDir, "core.sqlite"), dst); err != nil {
			t.Fatalf("seed %s: %v", dst, err)
		}
	}
	_ = store.Close()

	archivePath := filepath.Join(tmp, "sprint4a-dyn.tar.gz")
	var bkOut bytes.Buffer
	if err := run([]string{"backup", "--data-dir", srcDir, "--out", archivePath, "--json"}, nil, &bkOut, io.Discard); err != nil {
		t.Fatalf("backup failed: %v", err)
	}
	var bkManifest struct {
		Files map[string]string `json:"files"`
	}
	if err := json.Unmarshal(bkOut.Bytes(), &bkManifest); err != nil {
		t.Fatalf("invalid backup json: %v", err)
	}
	for _, want := range []string{"solana-tokens.sqlite", "marketdata/candles_2026_12.sqlite", "marketdata/recorder_2026_12_02.sqlite"} {
		if bkManifest.Files[want] == "" {
			t.Fatalf("missing %s in backup manifest: %+v", want, bkManifest.Files)
		}
	}

	dstDir := filepath.Join(tmp, "dst-dyn")
	if err := run([]string{"restore", "--from", archivePath, "--data-dir", dstDir, "--json"}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	for _, want := range []string{"solana-tokens.sqlite", "marketdata/candles_2026_12.sqlite", "marketdata/recorder_2026_12_02.sqlite"} {
		rep := core.InspectSQLiteHealth(t.Context(), filepath.Join(dstDir, filepath.FromSlash(want)))
		if !rep.Exists || !rep.Healthy {
			t.Fatalf("expected healthy restored %s, got %+v", want, rep)
		}
	}
}

func TestDoctorInspectsOptionalEngineSQLiteAndDetectsCorruption(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "doctor-opt")
	store, err := core.OpenStore(dataDir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	tasksFile := filepath.Join(dataDir, "tasks", "tasks.sqlite")
	if err := os.MkdirAll(filepath.Dir(tasksFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := core.SnapshotSQLite(t.Context(), filepath.Join(dataDir, "core.sqlite"), tasksFile); err != nil {
		t.Fatalf("seed tasks.sqlite: %v", err)
	}
	deskFile := filepath.Join(dataDir, "desk", "desk.sqlite")
	if err := os.MkdirAll(filepath.Dir(deskFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(deskFile, []byte("not-a-valid-sqlite-header"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	var docOut bytes.Buffer
	if err := run([]string{"doctor", "--data-dir", dataDir, "--json"}, nil, &docOut, io.Discard); err != nil {
		t.Fatalf("doctor failed: %v", err)
	}
	var doc doctorReport
	if err := json.Unmarshal(docOut.Bytes(), &doc); err != nil {
		t.Fatalf("invalid doctor json: %v\n%s", err, docOut.String())
	}
	if doc.Healthy {
		t.Fatalf("expected doc.Healthy=false with corrupted desk/desk.sqlite, got %+v", doc)
	}
	byName := make(map[string]core.SQLiteHealthReport, len(doc.Databases))
	for _, db := range doc.Databases {
		byName[db.Name] = db
	}
	if got := byName["tasks/tasks.sqlite"]; !got.Exists || !got.Healthy {
		t.Fatalf("expected healthy tasks/tasks.sqlite in doctor report, got %+v", got)
	}
	if got := byName["desk/desk.sqlite"]; !got.Exists || got.Healthy {
		t.Fatalf("expected unhealthy desk/desk.sqlite in doctor report, got %+v", got)
	}
}
