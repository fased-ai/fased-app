package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/fased-ai/fased-app/internal/bundle"
	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/localinstall"
)

func shortFixtureDir(t *testing.T, prefix string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

func installationBundleFixture(t *testing.T, desktop bool) (string, bundle.Manifest, string) {
	t.Helper()
	dir := t.TempDir()
	m := bundle.Manifest{Schema: 1, Platform: runtime.GOOS, Arch: runtime.GOARCH, Version: core.Version, UnsignedEngineering: true, Desktop: desktop, Files: map[string]bundle.File{}}
	names := []string{localinstall.EngineName(), "LICENSE", "NOTICE"}
	for name := range bundle.PlatformFiles() {
		names = append(names, name)
	}
	if desktop {
		names = append(names, localinstall.DesktopName())
	}
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("disposable "+name), 0700); err != nil {
			t.Fatal(err)
		}
		var err error
		m.Files[name], err = bundle.Inspect(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	return dir, m, saveInstallationBundle(t, dir, m)
}

func saveInstallationBundle(t *testing.T, dir string, m bundle.Manifest) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "bundle.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
