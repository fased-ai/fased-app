package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/trade"
)

// TestLegacyRestoreDecisionStore models a schema 1 backup from v0.7.6.
// The retired database belongs in the original archive only.
func TestLegacyRestoreDecisionStore(t *testing.T) {
	const retired = "integrations/decision.sqlite"
	const tradeDB = "trade/trade.sqlite"
	if core.IsAllowedBackupStatePath(retired) || core.IsAllowedOptionalStateSQLitePath(retired) {
		t.Fatal("retired store must stay outside current backup and SQLite allowlists")
	}
	checkFor := func(t *testing.T) func(error) {
		return func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	check := checkFor(t)
	src := filepath.Join(t.TempDir(), "source")
	st, err := core.OpenStore(src)
	check(err)
	thread, err := st.History.CreateThread(t.Context(), "wen-operator", "legacy recovery", "", "")
	check(errors.Join(err, st.Close()))
	svc, err := trade.NewService(trade.Config{DataDir: src})
	check(err)
	_, err = svc.SetKillSwitch(t.Context(), true, "preserve halt", "owner")
	check(errors.Join(err, svc.Close()))
	old := filepath.Join(src, retired)
	check(os.MkdirAll(filepath.Dir(old), 0o700))
	db, err := sql.Open("sqlite", old)
	check(err)
	_, err = db.Exec("CREATE TABLE jev_config(id INTEGER PRIMARY KEY, model TEXT NOT NULL, key_ciphertext BLOB NOT NULL, updated_at INTEGER NOT NULL)")
	check(errors.Join(err, db.Close()))

	for _, tc := range []struct {
		name, entry, wantErr string
	}{
		{"with retired store", retired, ""},
		{"without retired store", "", ""},
		{"unknown", "integrations/other.sqlite", "unexpected archive entry"},
		{"noncanonical", "integrations/./decision.sqlite", "unexpected archive entry"},
		{"backslash", `integrations\decision.sqlite`, "unexpected archive entry"},
		{"unlisted", retired, "missing from backup manifest"},
		{"unlisted app state", "", "missing from backup manifest"},
		{"partial gzip", "", "corrupt"},
		{"missing", retired, "checksum mismatch"},
		{"corrupt digest", retired, "checksum mismatch"},
		{"invalid SQLite", retired, "decision.sqlite failed reference check"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := checkFor(t)
			dir := t.TempDir()
			archive := filepath.Join(dir, "legacy.tar.gz")
			f, err := os.Create(archive)
			check(err)
			gz := gzip.NewWriter(f)
			tw := tar.NewWriter(gz)
			m := backup.ManifestV1{Schema: 1, Version: "0.7.6", Files: map[string]string{}}
			for _, name := range []string{"core.sqlite", "agents.sqlite", tradeDB, tc.entry} {
				if name == "" {
					continue
				}
				srcPath := filepath.Join(src, name)
				if name == tc.entry {
					srcPath = old
					if tc.name == "invalid SQLite" {
						srcPath = filepath.Join(dir, "broken")
						check(os.WriteFile(srcPath, []byte("invalid SQLite"), 0o600))
					}
				}
				sum, _, err := backup.FileSHA256(srcPath)
				check(err)
				m.Files[name] = sum
				if name == retired {
					switch tc.name {
					case "unlisted":
						delete(m.Files, name)
					case "missing":
						continue
					case "corrupt digest":
						m.Files[name] = strings.Repeat("0", 64)
					}
				}
				check(writeTarFile(tw, name, srcPath))
			}
			if tc.name == "unlisted app state" {
				delete(m.Files, "agents.sqlite")
			}
			raw, err := json.Marshal(m)
			check(err)
			manifest := filepath.Join(dir, "backup-manifest.json")
			check(os.WriteFile(manifest, raw, 0o600))
			check(writeTarFile(tw, "backup-manifest.json", manifest))
			check(errors.Join(tw.Close(), gz.Close(), f.Close()))
			if tc.name == "partial gzip" {
				info, err := os.Stat(archive)
				check(err)
				check(os.Truncate(archive, info.Size()-4))
			}
			before, _, err := backup.FileSHA256(archive)
			check(err)

			dst := filepath.Join(dir, "target")
			check(os.MkdirAll(filepath.Join(dst, "integrations"), 0o700))
			for _, suffix := range []string{"-wal", "-shm"} {
				check(os.WriteFile(filepath.Join(dst, retired)+suffix, []byte("keep"), 0o600))
			}
			args := []string{"restore", "--from", archive, "--data-dir", dst}
			if tc.name == "without retired store" {
				// A later invalid destination must leave the earlier database and sidecars intact.
				blocked := filepath.Join(dir, "blocked")
				check(os.MkdirAll(filepath.Join(blocked, tradeDB), 0700))
				for _, suffix := range []string{"", "-wal", "-shm"} {
					check(os.WriteFile(filepath.Join(blocked, "core.sqlite")+suffix, []byte("prior"), 0600))
				}
				if err := run([]string{"restore", "--from", archive, "--data-dir", blocked, "--force"}, nil, io.Discard, io.Discard); err == nil {
					t.Fatal("accepted a directory as a database")
				}
				for _, suffix := range []string{"", "-wal", "-shm"} {
					data, err := os.ReadFile(filepath.Join(blocked, "core.sqlite") + suffix)
					if err != nil || string(data) != "prior" {
						t.Errorf("failed restore changed core.sqlite%s: %v", suffix, err)
					}
				}
			}
			var out bytes.Buffer
			restoreErr := run(append(args, "--json"), nil, &out, io.Discard)
			after, _, err := backup.FileSHA256(archive)
			check(err)
			if before != after {
				t.Fatal("original archive changed")
			}
			for _, suffix := range []string{"-wal", "-shm"} {
				got, err := os.ReadFile(filepath.Join(dst, retired) + suffix)
				check(err)
				if string(got) != "keep" {
					t.Fatal("retired sidecar changed")
				}
			}
			if _, err := os.Lstat(filepath.Join(dst, retired)); !os.IsNotExist(err) {
				t.Fatalf("retired database installed or inaccessible: %v", err)
			}
			if tc.wantErr != "" {
				if restoreErr == nil || !strings.Contains(restoreErr.Error(), tc.wantErr) {
					t.Fatalf("expected %q, got %v", tc.wantErr, restoreErr)
				}
				for _, name := range []string{"core.sqlite", "agents.sqlite", tradeDB} {
					if _, err := os.Lstat(filepath.Join(dst, name)); !os.IsNotExist(err) {
						t.Fatalf("partial restore of %s: %v", name, err)
					}
				}
				return
			}
			check(restoreErr)
			var result struct {
				Files, SkippedFiles []string
			}
			check(json.Unmarshal(out.Bytes(), &result))
			var wantSkipped []string
			if tc.entry != "" {
				wantSkipped = []string{tc.entry}
			}
			if !slices.Equal(result.Files, []string{"agents.sqlite", "core.sqlite", tradeDB}) ||
				!slices.Equal(result.SkippedFiles, wantSkipped) {
				t.Fatalf("unexpected restore report: %s", out.String())
			}
			if err := run(args, nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "already contains core.sqlite") {
				t.Fatalf("overwrite protection: %v", err)
			}
			restored, err := core.OpenStore(dst)
			check(err)
			got, err := restored.History.GetThread(t.Context(), thread.ID)
			check(errors.Join(err, restored.Close()))
			trader, err := trade.NewService(trade.Config{DataDir: dst})
			check(err)
			snapshot, err := trader.GetSnapshot(t.Context())
			check(errors.Join(err, trader.Close()))
			if got.Thread.Title != "legacy recovery" || !snapshot.KillSwitchActive || snapshot.KillReason != "preserve halt" {
				t.Fatal("lost Core thread or trade halt")
			}
			if tc.entry == retired {
				out.Reset()
				check(run(append(args, "--force"), nil, &out, io.Discard))
				if !strings.Contains(out.String(), retired) {
					t.Fatalf("missing retired database notice: %s", out.String())
				}
			}
		})
	}
}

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
	th, err := store.History.CreateThread(t.Context(), "wen-operator", "Backup Continuity Thread", "", "")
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

	if err := os.WriteFile(filepath.Join(srcDir, serverConfigFile), []byte(`{"signerDataDir":"/source-only"}`), 0600); err != nil {
		t.Fatal(err)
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
	if _, err := os.Stat(filepath.Join(dstDir, serverConfigFile)); !os.IsNotExist(err) {
		t.Error("restored host configuration on a fresh destination")
	}
	restored, err := core.OpenStore(dstDir)
	if err != nil {
		t.Fatalf("OpenStore on restored dir failed: %v", err)
	}
	detail, err := restored.History.GetThread(t.Context(), th.ID)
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

// Build historical fixtures independently of the current archive writer.
func writeTarFile(tw *tar.Writer, name, src string) error {
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(raw))}); err != nil {
		return err
	}
	_, err = tw.Write(raw)
	return err
}

func TestD2PublishBackupFailure(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "archive")
	if err := os.WriteFile(dst, []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, cancelled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		err := publishBackup(ctx, dst, func(w io.Writer) error {
			if _, err := io.WriteString(w, "partial"); err != nil {
				return err
			}
			if cancelled {
				cancel()
				return nil
			}
			return io.ErrShortWrite
		})
		cancel()
		if err == nil {
			t.Fatal("published incomplete output")
		}
		if data, err := os.ReadFile(dst); err != nil || string(data) != "prior" {
			t.Fatal("prior archive changed", err)
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
			t.Fatal("temporary file leaked", err)
		}
	}
}

func TestDoctorInterruptedSigner(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "signer-vault", "custody.sqlite")
	if err := os.MkdirAll(path+".restoring", 0700); err != nil {
		t.Fatal(err)
	}
	for _, present := range []bool{false, true} {
		if present {
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		var out bytes.Buffer
		if err := run([]string{"doctor", "--data-dir", dir, "--json"}, nil, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		var doc doctorReport
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil || doc.Healthy || !bytes.Contains(out.Bytes(), []byte("interrupted-restore")) {
			t.Fatal("missing signer recovery diagnostic", err)
		}
		if _, err := locateCustodySQLite(dir, ""); err == nil {
			t.Fatal("selected interrupted signer")
		}
		if present {
			dst := filepath.Join(t.TempDir(), "copy")
			if err := core.SnapshotSQLite(t.Context(), path, dst); err == nil || !strings.Contains(err.Error(), "interrupted restore") {
				t.Fatal("snapshot admitted incomplete signer", err)
			}
			if _, err := os.Stat(dst); !os.IsNotExist(err) {
				t.Fatal("published interrupted signer copy")
			}
		} else if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("doctor created missing signer")
		}
	}
}
