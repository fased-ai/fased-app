package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRecoverSignerSelection(t *testing.T) {
	root := t.TempDir()
	signer := filepath.Join(root, "fased-signer")
	custom := filepath.Join(root, "fased-app-staging")
	if got := resolveRecoverSignerDirs(custom, ""); len(got) != 1 || got[0] != custom {
		t.Fatalf("unrelated signer selected: %v", got)
	}
	if got := resolveRecoverSignerDirs(custom, filepath.Join(signer, "signer-vault")); len(got) != 1 || got[0] != signer {
		t.Fatalf("explicit vault was not normalized: %v", got)
	}
	profile := filepath.Join(root, "fased-app-v2")
	if got := resolveRecoverSignerDirs(profile, ""); len(got) != 2 || got[1] != signer {
		t.Fatalf("missing paired signer: %v", got)
	}
	for _, dir := range []string{signer, profile} {
		p := filepath.Join(dir, "signer-vault")
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "custody.sqlite"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got := resolveRecoverSignerDirs(profile, ""); len(got) != 0 {
		t.Fatal("ambiguous signer selected")
	}
}
