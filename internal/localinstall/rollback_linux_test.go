package localinstall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSignerFirstUnit(t *testing.T) {
	m := Manifest{Root: "/home/example/app name", Data: "/home/example/profile", Location: "local", Files: map[string]string{engineName: released076}}
	plain := "ExecStart=" + quote(m.Root+"/fased-app") + " serve --data-dir " + quote(m.Data) + " --listen 127.0.0.1:7331 --require-sandbox\nPrivateUsers=yes\n"
	wrapped, err := rollbackUnit(m, plain, true)
	if err != nil || !strings.Contains(wrapped, "signer-daemon") || !strings.HasSuffix(wrapped, strings.TrimPrefix(plain, "ExecStart=")) {
		t.Fatal(wrapped, err)
	}
	if again, err := rollbackUnit(m, wrapped, true); err != nil || again != wrapped {
		t.Fatal("duplicate wrapper", err)
	}
	if _, err := rollbackUnit(m, "ExecStart=other", true); err == nil {
		t.Fatal("accepted other launcher")
	}
	m.Files[engineName] = "new"
	if restored, err := rollbackUnit(m, wrapped, true); err != nil || restored != plain {
		t.Fatal("upgrade kept legacy launcher", err)
	}
}

func TestSwapReceiptRejectsChangedUnit(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, definitionName)
	original := "ExecStart=" + quote(filepath.Join(dir, engineName)) + " serve --data-dir " + quote(dir) + " --listen 127.0.0.1:7331\n"
	m := Manifest{Root: dir, Data: dir, Location: "local", Files: map[string]string{engineName: released076, definitionName: bytesDigest([]byte(original))}}
	if err := os.Mkdir(filepath.Join(dir, "signer-vault"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "signer-vault", "signer-master.key.sealed"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	changed := original + "# changed after verification\n"
	if err := os.WriteFile(path, []byte(changed), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeSwapReceipt(m); err == nil {
		t.Fatal("accepted modified service in the rollback receipt")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != changed {
		t.Fatal("modified service was overwritten", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "install.json")); !os.IsNotExist(err) {
		t.Fatal("unexpected receipt", err)
	}
	// Restoring the verified bytes must allow the original recovery path.
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeSwapReceipt(m); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || !strings.Contains(string(got), "signer-daemon") || bytesDigest(got) != m.Files[definitionName] {
		t.Fatal("recovery launcher and receipt disagree", err)
	}
}
