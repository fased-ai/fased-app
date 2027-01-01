package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
)

func TestRetireLegacyPair(t *testing.T) {
	root := t.TempDir()
	app, signer := filepath.Join(root, "app"), filepath.Join(root, "independent")
	vault := filepath.Join(signer, "signer-vault")
	st, err := core.OpenStore(app)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := custody.Config{DataDir: signer, KEKSource: backupTestKeyring{}, RequireOSKEK: true}
	service, err := custody.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = service.Close(); err != nil {
		t.Fatal(err)
	}
	if run([]string{"backup", "retire-source", "--data-dir", app, "--signer-data-dir", ""}, nil, io.Discard, io.Discard) == nil {
		t.Fatal("empty signer silently omitted")
	}
	if err = os.WriteFile(filepath.Join(app, serverConfigFile), []byte(`{"signerDataDir":"`+signer+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if run([]string{"backup", "retire-source", "--data-dir", app}, nil, io.Discard, io.Discard) == nil {
		t.Fatal("configured signer silently omitted")
	}
	locks := []string{filepath.Join(app, "instance.lock"), filepath.Join(vault, "signer.lock")}
	read := func(p string) []byte {
		t.Helper()
		b, e := os.ReadFile(p)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	db := filepath.Join(vault, "custody.sqlite")
	before := read(db)
	retire := func() error {
		return run([]string{"backup", "retire-source", "--data-dir", app, "--signer-data-dir", signer}, nil, io.Discard, io.Discard)
	}
	for _, path := range locks {
		l, e := core.LockInstance(path)
		if e != nil {
			t.Fatal(e)
		}
		e = retire()
		l.Close()
		if e == nil {
			t.Fatalf("accepted active %s", path)
		}
		for _, dir := range []string{app, vault} {
			if _, e := os.Lstat(filepath.Join(dir, "executor.retired")); !os.IsNotExist(e) {
				t.Fatal("partial retirement on busy lock")
			}
		}
	}
	for range 2 {
		if err = retire(); err != nil {
			t.Fatal(err)
		}
		for _, p := range locks {
			// Legacy Core and signer both open the existing lock read/write.
			if f, e := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0600); e == nil {
				f.Close()
				t.Fatal("legacy restart accepted")
			}
			if st, e := os.Lstat(filepath.Join(filepath.Dir(p), "executor.retired", filepath.Base(p))); e != nil || !st.Mode().IsRegular() {
				t.Fatal("missing original lock", e)
			}
		}
		if svc, e := custody.NewService(cfg); e == nil {
			svc.Close()
			t.Fatal("independent signer restarted")
		}
		if !bytes.Equal(read(db), before) {
			t.Fatal("custody data changed")
		}
	}
}

func TestRetirementRetryAfterSignerExchange(t *testing.T) {
	root := t.TempDir()
	signer := filepath.Join(root, "signer")
	vault := filepath.Join(signer, "signer-vault")
	app := filepath.Join(root, "app")
	for _, dir := range []string{vault, app} {
		if err := os.MkdirAll(filepath.Join(dir, "executor.retired"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p string) {
		t.Helper()
		if err := os.WriteFile(p, []byte("retained"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(app, "core.sqlite"))
	write(filepath.Join(vault, "custody.sqlite"))
	write(filepath.Join(app, "instance.lock"))
	// Crash after the signer exchange, with the Core staging directory ready.
	write(filepath.Join(vault, "executor.retired", "signer.lock"))
	for _, dir := range []string{filepath.Join(vault, "signer.lock"), filepath.Join(app, "executor.retired", "instance.lock")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := core.RetireSourcePair(app, signer); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(app, "instance.lock"), filepath.Join(vault, "signer.lock")} {
		st, e := os.Lstat(p)
		if e != nil || !st.IsDir() {
			t.Fatal("missing barrier", e)
		}
		b, e := os.ReadFile(filepath.Join(filepath.Dir(p), "executor.retired", filepath.Base(p)))
		if e != nil || string(b) != "retained" {
			t.Fatal("lock changed", e)
		}
	}
}

func TestRetirementSelection(t *testing.T) {
	root := t.TempDir()
	vault := filepath.Join(root, "signer-vault")
	if err := os.Mkdir(vault, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"core.sqlite", "signer-vault/custody.sqlite"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := core.RetireSource(root); err == nil {
		t.Fatal("co-located signer silently omitted")
	}
	if err := os.Symlink(filepath.Join(root, "core.sqlite"), filepath.Join(vault, "signer.lock")); err != nil {
		t.Fatal(err)
	}
	if err := core.RetireSourcePair(root, root); err == nil {
		t.Fatal("symlink accepted")
	}
	if err := core.CheckSourceActive(root); err != nil {
		t.Fatal(err)
	}
}
