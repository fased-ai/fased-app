package main

import (
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
)

func TestReserveRetiredCopy(t *testing.T) {
	src, signer := paperRoots(t)
	parent := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(parent, "arrival")
	reserve := func(path string) error {
		return run([]string{"backup", "reserve-copy", "--data-dir", path}, nil, io.Discard, io.Discard)
	}
	if err := reserve(dest); err != nil {
		t.Fatal(err)
	}
	assertClosed := func() {
		t.Helper()
		for _, rel := range []string{"instance.lock", "signer-vault/signer.lock"} {
			path := filepath.Join(dest, rel)
			if f, e := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600); e == nil {
				f.Close()
				t.Fatal("legacy open succeeded", rel)
			}
			st, e := os.Lstat(path)
			if e != nil || !st.IsDir() {
				t.Fatal("missing barrier", rel, e)
			}
		}
		if st, e := core.OpenStore(dest); e == nil {
			st.Close()
			t.Fatal("core opened")
		}
		if s, e := custody.NewService(custody.Config{DataDir: dest, KEKSource: backupTestKeyring{}, RequireOSKEK: true}); e == nil {
			s.Close()
			t.Fatal("signer opened")
		}
	}
	assertClosed()
	for _, item := range [][2]string{{src, "core.sqlite"}, {signer, "signer-vault/custody.sqlite"}} {
		data, err := os.ReadFile(filepath.Join(item[0], item[1]))
		if err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dest, item[1])
		if err = os.WriteFile(target, data, 0600); err != nil {
			t.Fatal(err)
		}
		assertClosed()
		if reserve(dest) == nil {
			t.Fatal("accepted existing destination")
		}
		got, err := os.ReadFile(target)
		if err != nil || string(got) != string(data) {
			t.Fatal("copy changed", err)
		}
	}
	if err := core.RetireSourcePair(dest, dest); err != nil {
		t.Fatal("retirement retry", err)
	}
	alias := filepath.Join(parent, "alias")
	if err := os.Symlink(parent, alias); err != nil {
		t.Fatal(err)
	}
	if reserve(filepath.Join(alias, "new")) == nil || reserve("relative") == nil || reserve(src) == nil {
		t.Fatal("unsafe destination accepted")
	}
	if _, err := os.Stat(filepath.Join(src, "executor.retired")); !os.IsNotExist(err) {
		t.Fatal("original modified")
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- reserve(filepath.Join(parent, "race")) }()
	}
	wg.Wait()
	if (<-results == nil) == (<-results == nil) {
		t.Fatal("expected exactly one publisher")
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 3 {
		t.Fatal("unexpected staging residue", entries, err)
	}
}
