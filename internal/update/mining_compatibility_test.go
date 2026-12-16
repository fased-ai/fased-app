package update

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/fased-ai/fased-app/internal/miningcompat"
	_ "modernc.org/sqlite"
)

func TestMiningStagedPairAndRollback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	dir := t.TempDir()
	bin := func(valid bool) []byte {
		c := miningcompat.Current()
		c.Receipts = valid
		raw, _ := json.Marshal(map[string]any{"version": "1.0.0", "maintenanceProtocol": 1, "miningCompatibility": c})
		return []byte("#!/bin/sh\necho '" + string(raw) + "'\n")
	}
	save := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	old := append(bin(true), []byte("# previous build\n")...)
	app := save("fased-app", old)
	signer := save("fased-signer", old)
	called := false
	opts := CLISelfUpdateOptions{DataDir: dir, TargetDir: dir, VerifyNew: VerifyMiningBinary, VerifyStaged: VerifyMiningBinary,
		BeforeSwap: func(context.Context) (bool, error) { called = true; return true, nil },
		AfterSwap: func(context.Context, bool, string, map[string]string) error {
			return errors.New("simulated startup failure")
		}}
	for _, tc := range []struct {
		name  string
		files map[string][]byte
		swap  bool
	}{
		{"old app", map[string][]byte{"fased-app": bin(false), "fased-signer": bin(true)}, false},
		{"missing signer", map[string][]byte{"fased-app": bin(true)}, false},
		{"old signer", map[string][]byte{"fased-app": bin(true), "fased-signer": bin(false)}, false},
		{"activation failure", map[string][]byte{"fased-app": bin(true), "fased-signer": bin(true)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called = false
			payload := buildTestTarGz(t, tc.files)
			opts.FromArchivePath = save("test.tar.gz", payload)
			opts.FromArchiveSHA256 = shaHex(payload)
			res, err := SelfUpdateCLI(t.Context(), opts)
			if err == nil || called != tc.swap || res.RolledBack != tc.swap || res.Applied {
				t.Fatalf("swap=%v result=%+v err=%v", called, res, err)
			}
			for _, path := range []string{app, signer} {
				if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, old) {
					t.Fatal("lost previous pair")
				}
			}
		})
	}
	probed := false
	opts.VerifyStaged = func(context.Context, string) error { probed = true; return nil }
	if err := checkMiningUpdate(t.Context(), opts, false, dir, runtime.GOOS, map[string]string{"fased-app": app, "fased-signer": signer}); err == nil || probed {
		t.Fatal("untrusted candidate was probed")
	}
}

func TestMiningRollbackRejectsUnknownOrReplacedBackup(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "mining"), 0700); err != nil {
		t.Fatal(err)
	}
	save := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save("mining/mining.sqlite", nil)
	save("fased-app.prev", []byte("previous"))
	if CheckMiningRollback(dir, dir, "linux") == nil {
		t.Fatal("accepted unknown backup")
	}
	pair, err := PreviousMiningPair(dir, "linux")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"previousMiningPair": pair, "previousMiningContract": miningcompat.Current()})
	save("update-pending.json", raw)
	if err := CheckMiningRollback(dir, dir, "linux"); err != nil {
		t.Fatal(err)
	}
	save("fased-app.prev", []byte("different"))
	if CheckMiningRollback(dir, dir, "linux") == nil {
		t.Fatal("accepted replaced backup")
	}
}
