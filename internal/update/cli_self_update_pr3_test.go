package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func buildTestTarGzArchive(t *testing.T, binName string, content []byte) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name: "fased-app-test/" + binName,
		Mode: 0o755,
		Size: int64(len(content)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "fased-app-test.tar.gz")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return p, hex.EncodeToString(sum[:])
}

func TestSelfUpdateOfflineArchiveKeepPrevAndRollback(t *testing.T) {
	t.Parallel()
	targetDir := t.TempDir()
	binName := cliBinaryName("fased-app", runtime.GOOS)
	dst := filepath.Join(targetDir, binName)
	oldBytes := []byte("#!/bin/sh\necho old-0.7.5\n")
	newBytes := []byte("#!/bin/sh\necho new-0.7.7\n")
	if err := os.WriteFile(dst, oldBytes, 0o755); err != nil {
		t.Fatal(err)
	}

	archive := func(content []byte) (string, string) {
		t.Helper()
		if runtime.GOOS != "windows" {
			return buildTestTarGzArchive(t, binName, content)
		}
		data := buildTestZip(t, map[string][]byte{"fased-app-windows-" + runtime.GOARCH + "/" + binName: content})
		path := filepath.Join(t.TempDir(), "fased-app-windows-"+runtime.GOARCH+".zip")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path, shaHex(data)
	}
	archivePath, archiveSHA := archive(newBytes)

	if runtime.GOOS == "linux" {
		orphan := t.TempDir()
		prior := filepath.Join(orphan, binName+".prev")
		if err := os.WriteFile(prior, oldBytes, 0600); err != nil {
			t.Fatal(err)
		}
		_, err := SelfUpdateCLI(t.Context(), CLISelfUpdateOptions{CurrentVersion: "0.7.5", TargetDir: orphan, FromArchivePath: archivePath, FromArchiveSHA256: archiveSHA, BeforeSwap: func(context.Context) (bool, error) { t.Fatal("stopped despite orphaned backup"); return false, nil }})
		if got, e := os.ReadFile(prior); err == nil || e != nil || !bytes.Equal(got, oldBytes) {
			t.Fatal("orphaned backup was not preserved")
		}
	}
	// 1. Wrong checksum fails closed without modifying binary.
	if _, err := SelfUpdateCLI(context.Background(), CLISelfUpdateOptions{
		CurrentVersion:    "0.7.5",
		TargetDir:         targetDir,
		FromArchivePath:   archivePath,
		FromArchiveSHA256: "0000000000000000000000000000000000000000000000000000000000000000",
	}); err == nil {
		t.Fatal("expected mismatched SHA-256 to fail closed")
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, oldBytes) {
		t.Fatalf("binary modified despite SHA-256 failure")
	}

	// 2. Valid offline archive with KeepPrevBackup retains .prev and updates binary.
	res, err := SelfUpdateCLI(context.Background(), CLISelfUpdateOptions{
		CurrentVersion:    "0.7.5",
		TargetDir:         targetDir,
		FromArchivePath:   archivePath,
		FromArchiveSHA256: archiveSHA,
		KeepPrevBackup:    true,
	})
	if err != nil {
		t.Fatalf("SelfUpdateCLI offline: %v", err)
	}
	if !res.Applied {
		t.Fatalf("expected Applied=true, got %+v", res)
	}
	got, _ = os.ReadFile(dst)
	if !bytes.Equal(got, newBytes) {
		t.Fatalf("expected new binary after swap")
	}
	if _, err := os.Stat(dst + ".prev"); err != nil {
		t.Fatalf("expected retained .prev backup when KeepPrevBackup=true: %v", err)
	}

	if runtime.GOOS == "linux" {
		prev, err := os.Stat(dst + ".prev")
		if err != nil || prev.Mode().Perm() != 0600 {
			t.Fatalf("executable or missing backup: %v %v", prev, err)
		}
	}
	// A repeat must not stop the running app or overwrite the last good generation.
	original, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []bool{true, false} {
		res, err = SelfUpdateCLI(context.Background(), CLISelfUpdateOptions{
			CurrentVersion: "0.7.7", TargetDir: targetDir, CheckOnly: check,
			FromArchivePath: archivePath, FromArchiveSHA256: archiveSHA,
			BeforeSwap: func(context.Context) (bool, error) {
				t.Fatal("repeat stopped the running app")
				return false, nil
			},
		})
		current, statErr := os.Stat(dst)
		if err != nil || statErr != nil || res.UpdateAvailable || res.Applied || !os.SameFile(original, current) {
			t.Errorf("repeat check=%v: %+v, %v, %v", check, res, err, statErr)
		}
	}

	// A different archive must not overwrite an unresolved in-app rollback.
	data := t.TempDir()
	if err := os.WriteFile(filepath.Join(data, "update-pending.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	next, digest := archive([]byte("other candidate"))
	if _, err := SelfUpdateCLI(t.Context(), CLISelfUpdateOptions{CurrentVersion: "0.7.7", TargetDir: targetDir, DataDir: data, FromArchivePath: next, FromArchiveSHA256: digest,
		BeforeSwap: func(context.Context) (bool, error) {
			t.Fatal("stopped service with rollback pending")
			return false, nil
		},
	}); err == nil {
		t.Fatal("update overwrote a pending rollback")
	}

	// 3. RollbackCLIBinaries restores the previous binary cleanly.
	expected, err := PreviousMiningPair(targetDir, runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := RollbackCLIBinaries(targetDir, runtime.GOOS, expected)
	if err != nil {
		t.Fatalf("RollbackCLIBinaries: %v", err)
	}
	if len(restored) != 1 || restored[0] != dst {
		t.Fatalf("unexpected restored list: %v", restored)
	}
	got, _ = os.ReadFile(dst)
	if !bytes.Equal(got, oldBytes) {
		t.Fatalf("expected old binary after rollback, got %q", string(got))
	}
	if runtime.GOOS == "linux" {
		fi, err := os.Stat(dst)
		if err != nil || fi.Mode().Perm()&0100 == 0 {
			t.Fatalf("rollback not executable: %v %v", fi, err)
		}
	}
	if _, err := os.Stat(dst + ".prev"); !os.IsNotExist(err) {
		t.Fatalf("expected .prev removed after rollback")
	}
}

func TestInertLinuxBackup(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	for _, name := range []string{"fased-app", "fased-signer"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			live := filepath.Join(dir, name)
			prev := live + ".prev"
			if err := os.WriteFile(live, []byte("previous"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := backupBinary(live, prev); err != nil {
				t.Fatal(err)
			}
			a, _ := os.Stat(live)
			b, _ := os.Stat(prev)
			if os.SameFile(a, b) || a.Mode().Perm() != 0700 || b.Mode().Perm() != 0600 {
				t.Fatal("live and rollback modes")
			}
			if err := os.WriteFile(live, []byte("new"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := restoreBackedUpBinary(prev, dir, false); err == nil {
				t.Fatal("invalid target accepted")
			}
			if st, err := os.Stat(prev); err != nil || st.Mode().Perm() != 0600 {
				t.Fatal("lost private backup")
			}
			if err := restoreBackedUpBinary(prev, live, false); err != nil {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(live)
			st, _ := os.Stat(live)
			if string(got) != "previous" || st.Mode().Perm() != 0700 {
				t.Fatal("wrong rollback bytes or mode")
			}
		})
	}
}

func TestLinuxRollbackPairPreflight(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	for _, fault := range []string{"invalid signer destination", "empty signer backup", "missing signer backup", "changed signer bytes", "second rename fails", "valid pair"} {
		t.Run(fault, func(t *testing.T) {
			dir := t.TempDir()
			names := []string{"fased-app", "fased-signer"}
			for _, name := range names {
				dst := filepath.Join(dir, name)
				if name == "fased-signer" && fault == "invalid signer destination" {
					if err := os.Mkdir(dst, 0700); err != nil {
						t.Fatal(err)
					}
				} else if err := os.WriteFile(dst, []byte("current "+name), 0700); err != nil {
					t.Fatal(err)
				}
				if name == "fased-signer" && fault == "missing signer backup" {
					continue
				}
				prev := []byte("previous " + name)
				if name == "fased-signer" && fault == "empty signer backup" {
					prev = nil
				}
				if err := os.WriteFile(dst+".prev", prev, 0600); err != nil {
					t.Fatal(err)
				}
			}
			expected := map[string]string{}
			for _, name := range names {
				digest := sha256.Sum256([]byte("previous " + name))
				expected[name] = hex.EncodeToString(digest[:])
			}
			if fault == "changed signer bytes" {
				if err := os.WriteFile(filepath.Join(dir, "fased-signer.prev"), []byte("modified"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if fault == "second rename fails" {
				applied, err := rollbackLinuxPair(dir, expected, func(src, dst string) error {
					if filepath.Base(dst) == "fased-signer" {
						return os.ErrPermission
					}
					return os.Rename(src, dst)
				})
				if err != os.ErrPermission || len(applied) != 1 || filepath.Base(applied[0]) != "fased-app" {
					t.Fatalf("partial publication not reported: %v %v", applied, err)
				}
				for _, name := range names {
					b, e := os.ReadFile(filepath.Join(dir, name+".prev"))
					if e != nil || string(b) != "previous "+name {
						t.Fatalf("lost retry source for %s", name)
					}
				}
			}
			restored, err := RollbackCLIBinaries(dir, "linux", expected)
			if fault != "valid pair" && fault != "second rename fails" {
				if err == nil || len(restored) != 0 {
					t.Fatalf("invalid pair changed installation: %v %v", restored, err)
				}
				for suffix, want := range map[string]string{"": "current fased-app", ".prev": "previous fased-app"} {
					got, e := os.ReadFile(filepath.Join(dir, "fased-app"+suffix))
					if e != nil || string(got) != want {
						t.Fatalf("lost engine%s: %v", suffix, e)
					}
				}
				return
			}
			if err != nil || len(restored) != 2 {
				t.Fatalf("restore: %v %v", restored, err)
			}
			for _, name := range names {
				dst := filepath.Join(dir, name)
				got, e := os.ReadFile(dst)
				if e != nil || string(got) != "previous "+name {
					t.Fatalf("incorrect %s", name)
				}
				if st, e := os.Stat(dst); e != nil || st.Mode().Perm() != 0700 {
					t.Fatalf("wrong mode for %s", name)
				}
				if _, e := os.Lstat(dst + ".prev"); !os.IsNotExist(e) {
					t.Fatalf("unconsumed backup for %s", name)
				}
			}
		})
	}
}

func TestPairedArchiveBeforeStop(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux Paper pair")
	}
	for _, name := range []string{"paper.authority", "signer-vault/paper.authority"} {
		t.Run(name, func(t *testing.T) {
			data, dir := t.TempDir(), t.TempDir()
			marker := filepath.Join(data, name)
			if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(marker, []byte("/controlled/epoch\n"), 0600); err != nil {
				t.Fatal(err)
			}
			path, sum := buildTestTarGzArchive(t, "fased-app", []byte("candidate"))
			dst := filepath.Join(dir, "fased-app")
			if err := os.WriteFile(dst, []byte("current"), 0700); err != nil {
				t.Fatal(err)
			}
			_, err := SelfUpdateCLI(t.Context(), CLISelfUpdateOptions{DataDir: data, TargetDir: dir, CurrentVersion: "0.7.5", FromArchivePath: path, FromArchiveSHA256: sum, BeforeSwap: func(context.Context) (bool, error) { t.Fatal("attempted stop of enrolled pair"); return false, nil }})
			if got, e := os.ReadFile(dst); err == nil || e != nil || string(got) != "current" {
				t.Fatalf("paired archive swap: %v %v", err, e)
			}
		})
	}
}
