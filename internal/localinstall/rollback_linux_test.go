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
	m := protected076Fixture(t)
	path := filepath.Join(m.Root, definitionName)
	original := "ExecStart=" + quote(filepath.Join(m.Root, engineName)) + " serve --data-dir " + quote(m.Data) + " --listen 127.0.0.1:7331\n"
	m.Files[definitionName] = bytesDigest([]byte(original))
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
	if _, err := os.Stat(filepath.Join(m.Root, "install.json")); !os.IsNotExist(err) {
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

func protected076Fixture(t *testing.T) Manifest {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	m := Manifest{Root: dir, Data: dir, Location: "local", Files: map[string]string{engineName: released076}}
	if err := os.Mkdir(filepath.Join(dir, "signer-vault"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "signer-vault", "signer-master.key.sealed"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestProtectedUpdateRequiresRecoverableLauncher(t *testing.T) {
	m := protected076Fixture(t)
	dir := m.Root
	m.Listen = "127.0.0.1:7331"
	props := map[string]string{"LoadState": "loaded", "CanStart": "yes", "ActiveState": "active", "RefuseManualStart": "no", "NeedDaemonReload": "no"}
	path := filepath.Join(dir, definitionName)
	for _, wrapped := range []bool{true, false} {
		b, err := linuxDefinition(Paths{Root: dir, Data: dir}, Options{Listen: "127.0.0.1:7331", Location: "local"}, wrapped)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		m.Files[definitionName] = bytesDigest(b)
		if err = validateUpdateService(props, m); err != nil {
			t.Errorf("bubblewrap=%v preflight error=%v", wrapped, err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != string(b) {
			t.Fatal("preflight changed unit", err)
		}
	}
}

func TestUbuntuRollbackSandbox(t *testing.T) {
	m := protected076Fixture(t)
	m.Listen = "127.0.0.1:7331"
	b, err := linuxDefinition(Paths{Root: m.Root, Data: m.Data}, Options{Listen: m.Listen, Location: m.Location}, true)
	if err != nil {
		t.Fatal(err)
	}
	unit := string(b)
	got, err := rollbackUnit(m, unit, true)
	if err != nil || !strings.Contains(got, "--new-session -- /bin/sh -ec '") || strings.Count(got, "signer-daemon") != 1 {
		t.Fatal("signer must launch inside bwrap", err)
	}
	if twice, e := rollbackUnit(m, got, true); e != nil || twice != got {
		t.Fatal("duplicate signer launcher")
	}
	for _, bad := range []string{
		strings.Replace(unit, "--disable-userns ", "", 1),
		strings.Replace(unit, "--bind ", "--bind / / --bind ", 1),
		unit + "ExecStart=/bin/true\n", strings.Replace(unit, "--require-sandbox", "", 1),
	} {
		if _, e := rollbackUnit(m, bad, true); e == nil {
			t.Fatal("accepted altered sandbox")
		}
	}
	m.Files[engineName] = "next"
	if clean, e := rollbackUnit(m, got, true); e != nil || clean != unit {
		t.Fatal("did not remove legacy wrapper")
	}
}
