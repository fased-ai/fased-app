package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
)

func TestRetirementDiscovery(t *testing.T) {
	src, signer := paperRoots(t)
	other, osigner := paperRoots(t)
	root := filepath.Join(t.TempDir(), "old")
	clone := func(from, sv, name string) string {
		t.Helper()
		dest := filepath.Join(root, name)
		for _, pair := range [][2]string{{from, "core.sqlite"}, {sv, "signer-vault/custody.sqlite"}} {
			b, e := os.ReadFile(filepath.Join(pair[0], pair[1]))
			if e != nil {
				t.Fatal(e)
			}
			p := filepath.Join(dest, pair[1])
			if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(p, b, 0600); e != nil {
				t.Fatal(e)
			}
		}
		return dest
	}
	first := clone(src, signer, "nested/unknown")
	unrelated := clone(other, osigner, "foreign")
	var out bytes.Buffer
	call := func(extra ...string) error {
		out.Reset()
		return run(append([]string{"backup", "retire-source", "--data-dir", src, "--signer-data-dir", signer, "--scan-dir", root}, extra...), nil, &out, io.Discard)
	}
	review := func() string {
		t.Helper()
		if e := call(); e != nil {
			t.Fatal(e)
		}
		var report struct {
			InventorySHA256          string
			CoreCopies, SignerCopies []string
		}
		if e := json.Unmarshal(out.Bytes(), &report); e != nil || len(report.InventorySHA256) != 64 || len(report.CoreCopies) == 0 || len(report.SignerCopies) == 0 || bytes.Contains(out.Bytes(), []byte(unrelated)) {
			t.Fatal("bad discovery report", e)
		}
		return report.InventorySHA256
	}
	unchanged := func(dir string) {
		t.Helper()
		for _, p := range []string{"instance.lock", "executor.retired", "signer-vault/signer.lock", "signer-vault/executor.retired"} {
			if _, e := os.Lstat(filepath.Join(dir, p)); !os.IsNotExist(e) {
				t.Fatal("unexpected change", dir, p)
			}
		}
	}
	for _, name := range []string{"link", "core.sqlite-wal"} {
		p := filepath.Join(first, name)
		var e error
		if name == "link" {
			e = os.Symlink(unrelated, p)
		} else {
			e = os.WriteFile(p, []byte("fixture"), 0600)
		}
		if e != nil {
			t.Fatal(e)
		}
		if call() == nil {
			t.Fatal("accepted unresolved entry", name)
		}
		unchanged(first)
		if e = os.Remove(p); e != nil {
			t.Fatal(e)
		}
	}
	old := review()
	if _, e := os.Lstat(filepath.Join(root, ".fased-retired")); !os.IsNotExist(e) {
		t.Fatal("review published index")
	}
	unchanged(first)
	unchanged(unrelated)
	second := clone(src, signer, "late")
	if e := call("--expect-inventory", old); e == nil {
		t.Fatal("stale inventory accepted")
	}
	unchanged(first)
	unchanged(second)
	token := review()
	if e := call("--expect-inventory", token); e != nil {
		t.Fatal(e)
	}
	for _, dir := range []string{first, second} {
		for _, name := range []string{"instance.lock", "signer-vault/signer.lock"} {
			info, e := os.Stat(filepath.Join(dir, name))
			if e != nil || !info.IsDir() {
				t.Fatal("missing barrier", e)
			}
		}
	}
	unchanged(unrelated)
	later := clone(src, signer, "after")
	if st, e := core.OpenStore(later); e == nil {
		st.Close()
		t.Fatal("late Core copy opened")
	}
	cfg := custody.Config{DataDir: later, KEKSource: backupTestKeyring{}, RequireOSKEK: true}
	if svc, e := custody.NewService(cfg); e == nil {
		svc.Close()
		t.Fatal("late signer opened")
	}
	unchanged(later)
	st, e := core.OpenStore(unrelated)
	if e != nil {
		t.Fatal(e)
	}
	st.Close()
}
