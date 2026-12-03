//go:build !windows

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func legacyTestWrapper(corePath string) []byte {
	return []byte("#!/bin/sh\n# Fased App installed command v1\nset -eu\ncore='" + corePath + "'\nexec \"$core\" \"$@\"\n")
}

func TestInstallCommandPreservesExistingFasedOnPath(t *testing.T) {
	home := t.TempDir()
	oldBin := t.TempDir()
	old := filepath.Join(oldBin, "fased")
	contents := []byte("#!/bin/sh\nexit 0\n")
	if err := os.WriteFile(old, contents, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Join(home, ".local", "bin")+string(os.PathListSeparator)+oldBin)
	var out bytes.Buffer
	if err := installCommand("/verified/fased-app", "/installed/fased-app", "/private/fased-app", false, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".local", "bin", "fased")); !os.IsNotExist(err) {
		t.Fatal("new command would shadow the existing Fased command", err)
	}
	linkPath := filepath.Join(home, ".local", "bin", "fased-app")
	info, err := os.Lstat(linkPath)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("distinct Fased App symlink is missing", err)
	}
	if target, err := os.Readlink(linkPath); err != nil || target != "/verified/fased-app" {
		t.Fatalf("unexpected symlink target %q: %v", target, err)
	}
	if got, err := os.ReadFile(old); err != nil || !bytes.Equal(got, contents) {
		t.Fatal("existing Fased command changed", err)
	}
}

func TestInstalledCommandUpgradesManagedV1ScriptToUnifiedSymlink(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	corePath := filepath.Join(home, "fased-app")
	if err := os.WriteFile(corePath, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fased")
	if err := os.WriteFile(path, legacyTestWrapper(corePath), 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := verifiedInstalledCommand(home, corePath, "/fixed/root", "/fixed/data", false); err != nil || got != path {
		t.Fatal("known legacy v1 wrapper rejected before upgrade", got, err)
	}
	got, err := installCommandAt(home, corePath, "/fixed/root", "/fixed/data", false)
	if err != nil || got != path {
		t.Fatal(got, err)
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink after upgrade, got mode=%v err=%v", info.Mode(), err)
	}
	if target, err := os.Readlink(path); err != nil || target != corePath {
		t.Fatalf("unexpected symlink target %q want %q (%v)", target, corePath, err)
	}

	// Verify full pass-through across all CLI subcommands without shell case limits.
	for _, tc := range [][]string{
		{"version", "--json"},
		{"wallet", "list"},
		{"tasks", "list"},
		{"doctor"},
		{"server", "status"},
		{"service", "restart"},
		{"update", "self", "--check"},
		{"status"},
	} {
		out, err := exec.Command(path, tc...).CombinedOutput()
		if err != nil || string(out) != string(bytes.Join(func() [][]byte {
			var b [][]byte
			for _, s := range tc {
				b = append(b, []byte(s))
			}
			return b
		}(), []byte("\n")))+"\n" {
			t.Fatalf("pass-through %v failed: got=%q err=%v", tc, string(out), err)
		}
	}

	// Preserve an owner-edited custom file instead of overwriting it.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	custom := []byte("#!/bin/sh\nexit 77\n")
	if err := os.WriteFile(path, custom, 0700); err != nil {
		t.Fatal(err)
	}
	gotAlt, err := installCommandAt(home, corePath, "/fixed/root", "/fixed/data", false)
	if err != nil || filepath.Base(gotAlt) != "fased-app" {
		t.Fatalf("expected fallback to fased-app when fased is foreign, got (%q, %v)", gotAlt, err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(after, custom) {
		t.Fatal("owner command overwritten")
	}
}
