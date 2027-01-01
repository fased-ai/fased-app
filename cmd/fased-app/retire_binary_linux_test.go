package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRetireBinarySelection(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "fased-app")
	data := []byte("unrelated file")
	if err := os.WriteFile(file, data, 0755); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	call := func(path, hash, want string) {
		t.Helper()
		e := run([]string{"backup", "retire-binary", "--binary", path, "--expect-sha256", hash}, nil, io.Discard, io.Discard)
		if e == nil || !strings.Contains(e.Error(), want) {
			t.Fatalf("expected %q, got %v", want, e)
		}
		st, err := os.Stat(file)
		if err != nil || st.Mode().Perm()&0100 == 0 {
			t.Fatal("lost execute bit", err)
		}
	}
	call(file, strings.Repeat("0", 64), "digest mismatch")
	call(file, digest, "Fased engine")
	alias := filepath.Join(root, "linked")
	if err := os.Symlink(file, alias); err != nil {
		t.Fatal(err)
	}
	call(alias, digest, "real absolute")
	reader, e := os.Open(file)
	if e != nil {
		t.Fatal(e)
	}
	call(file, digest, "open handles")
	reader.Close()
	if e = os.Link(file, filepath.Join(root, "hardlink")); e != nil {
		t.Fatal(e)
	}
	call(file, digest, "unshared")
}
