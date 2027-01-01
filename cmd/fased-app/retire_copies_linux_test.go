package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
)

func paperRoots(t *testing.T) (string, string) {
	t.Helper()
	base := t.TempDir()
	app, signer := filepath.Join(base, "app"), filepath.Join(base, "signer")
	st, e := core.OpenStore(app)
	if e != nil {
		t.Fatal(e)
	}
	if e = st.Close(); e != nil {
		t.Fatal(e)
	}
	v, e := custody.NewService(custody.Config{DataDir: signer, KEKSource: backupTestKeyring{}, RequireOSKEK: true})
	if e != nil {
		t.Fatal(e)
	}
	if e = v.Close(); e != nil {
		t.Fatal(e)
	}
	return app, signer
}

func TestRetirementOutstandingHandles(t *testing.T) {
	app, signer := paperRoots(t)
	vault := filepath.Join(signer, "signer-vault")
	for _, path := range []string{filepath.Join(app, "instance.lock"), filepath.Join(vault, "signer.lock"), filepath.Join(app, "core.sqlite"), filepath.Join(vault, "custody.sqlite")} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			handle, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
			if e != nil {
				t.Fatal(e)
			}
			defer handle.Close()
			if e = core.RetireSourcePair(app, signer); e == nil {
				t.Fatal("retired with an outstanding handle before flock")
			}
			for _, root := range []string{app, vault} {
				if _, e = os.Lstat(filepath.Join(root, "executor.retired")); !os.IsNotExist(e) {
					t.Fatal("mutated before preflight")
				}
			}
		})
	}
	if e := core.RetireSourcePair(app, signer); e != nil {
		t.Fatal(e)
	}
}

func TestRetirementLocalCopies(t *testing.T) {
	app, signer := paperRoots(t)
	other, foreignSigner := paperRoots(t)
	base := t.TempDir()
	clone, sv := filepath.Join(base, "app"), filepath.Join(base, "signer")
	copyDB := func(src, dst string) {
		t.Helper()
		if e := os.MkdirAll(filepath.Dir(dst), 0700); e != nil {
			t.Fatal(e)
		}
		b, e := os.ReadFile(src)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(dst, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	copyDB(filepath.Join(app, "core.sqlite"), filepath.Join(clone, "core.sqlite"))
	copyDB(filepath.Join(signer, "signer-vault/custody.sqlite"), filepath.Join(sv, "signer-vault/custody.sqlite"))
	call := func(a, s string) error {
		return run([]string{"backup", "retire-source", "--data-dir", app, "--signer-data-dir", signer, "--copy-data-dir", a, "--copy-signer-data-dir", s}, nil, io.Discard, io.Discard)
	}
	if run([]string{"backup", "retire-source", "--data-dir", app, "--data-dir", clone}, nil, io.Discard, io.Discard) == nil {
		t.Fatal("duplicate primary root accepted")
	}
	if call(other, sv) == nil || call(clone, foreignSigner) == nil || call(app, sv) == nil {
		t.Fatal("unrelated or duplicate target accepted")
	}
	f, e := os.OpenFile(filepath.Join(sv, "signer-vault/signer.lock"), os.O_RDWR|os.O_CREATE, 0600)
	if e != nil {
		t.Fatal(e)
	}
	e = call(clone, sv)
	f.Close()
	if e == nil {
		t.Fatal("preopened signer copy ignored")
	}
	paths := []string{app, clone, filepath.Join(signer, "signer-vault"), filepath.Join(sv, "signer-vault"), other, filepath.Join(foreignSigner, "signer-vault")}
	for _, p := range paths {
		if _, e = os.Lstat(filepath.Join(p, "executor.retired")); !os.IsNotExist(e) {
			t.Fatal("partial retirement")
		}
	}
	for range 2 {
		if e = call(clone, sv); e != nil {
			t.Fatal(e)
		}
	}
	for _, p := range paths[:4] {
		name := "instance.lock"
		if filepath.Base(p) == "signer-vault" {
			name = "signer.lock"
		}
		if st, e := os.Lstat(filepath.Join(p, name)); e != nil || !st.IsDir() {
			t.Fatal("missing barrier", e)
		}
	}
	for _, p := range paths[4:] {
		if e := core.CheckSourceActive(p); e != nil {
			t.Fatal("unrelated profile retired")
		}
	}
}
