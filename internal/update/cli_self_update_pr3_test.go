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
	restored, err := RollbackCLIBinaries(targetDir, runtime.GOOS)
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
	if _, err := os.Stat(dst + ".prev"); !os.IsNotExist(err) {
		t.Fatalf("expected .prev removed after rollback")
	}
}
