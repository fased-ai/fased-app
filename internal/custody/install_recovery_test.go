package custody

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestInstallRecovery(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	root := filepath.Join(t.TempDir(), "fresh")
	dir := filepath.Join(root, vaultDirName)
	out := filepath.Join(t.TempDir(), "factor")
	if err := os.Chmod(filepath.Dir(out), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{KEKSource: m31KEKSource{key: bytes.Repeat([]byte{8}, 32)}}
	run := func() error { return prepareInstallRecovery(t.Context(), root, out, cfg) }
	if err := run(); err != nil {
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
	seal := read(filepath.Join(dir, recoveryName))
	key := read(out)
	if len(key) != 32 {
		t.Fatal("missing recovery")
	}
	if err := os.WriteFile(filepath.Join(dir, custodyDBName), []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(read(out), key) {
		t.Fatal("re-export rotated factor")
	}
	key[0] ^= 1
	if err := os.WriteFile(out, key, 0600); err != nil {
		t.Fatal(err)
	}
	if run() == nil || !bytes.Equal(read(out), key) || !bytes.Equal(read(filepath.Join(dir, recoveryName)), seal) {
		t.Fatal("conflict accepted or overwritten")
	}
}

func TestInstallRecoveryRefusals(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	for _, name := range []string{custodyDBName, "other-state", "orphan-output", "busy", "inside", "linked-vault"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			out := filepath.Join(t.TempDir(), "factor")
			if err := os.Chmod(filepath.Dir(out), 0700); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(root, vaultDirName)
			release, err := AcquireSignerLock(root)
			if err != nil {
				t.Fatal(err)
			}
			if name == "busy" {
				defer release()
			} else {
				release()
			}
			switch name {
			case "busy":
			case "inside":
				out = filepath.Join(dir, "private")
			case "linked-vault":
				if err = os.Rename(dir, dir+"-old"); err == nil {
					err = os.Symlink(dir+"-old", dir)
				}
			case "orphan-output":
				err = os.WriteFile(out, bytes.Repeat([]byte{3}, 32), 0600)
			default:
				err = os.WriteFile(filepath.Join(dir, name), []byte("existing"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if prepareInstallRecovery(t.Context(), root, out, Config{KEKSource: m31KEKSource{key: bytes.Repeat([]byte{8}, 32)}}) == nil {
				t.Fatal("unsafe initialization")
			}
			if _, err = os.Lstat(filepath.Join(dir, recoveryName)); !os.IsNotExist(err) {
				t.Fatal("unexpected sealed key")
			}
			if name != "orphan-output" {
				if _, err = os.Lstat(out); !os.IsNotExist(err) {
					t.Fatal("unexpected output")
				}
			}
		})
	}
}
