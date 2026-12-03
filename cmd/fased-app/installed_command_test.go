//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestInstalledCommandPassThroughAndRemove(t *testing.T) {
	home := t.TempDir()
	corePath := filepath.Join(home, "fased-app")
	if err := os.WriteFile(corePath, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(home, "data")
	path, err := installCommandAt(home, corePath, home, data, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := exec.Command(path, "wallet", "list", "--data-dir", data).CombinedOutput()
	if err != nil || string(got) != "wallet\nlist\n--data-dir\n"+data+"\n" {
		t.Fatal("pass-through invocation mismatch", err, string(got))
	}
	t.Setenv("HOME", home)
	if err := removeCommand(corePath, home, data, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected symlink removal, got err=%v", err)
	}
}

func TestLocalEnrollmentRebindsOnlyKnownCommand(t *testing.T) {
	home := t.TempDir()
	root, data := filepath.Join(home, "original"), filepath.Join(home, "data")
	oldCore, newCore := filepath.Join(root, "fased-app"), filepath.Join(home, "protected", "fased-app")
	if err := os.MkdirAll(filepath.Dir(oldCore), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(newCore), 0700); err != nil {
		t.Fatal(err)
	}
	for _, image := range []string{oldCore, newCore} {
		if err := os.WriteFile(image, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	path, err := installCommandAt(home, oldCore, root, data, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = rebindLocalInstalledCommand(home, oldCore, newCore, root, data); err != nil {
		t.Fatal(err)
	}
	if err = rebindLocalInstalledCommand(home, oldCore, newCore, root, data); err != nil {
		t.Fatal("rebind must be idempotent", err)
	}
	target, err := os.Readlink(path)
	if err != nil || target != newCore {
		t.Fatalf("expected symlink target %q got %q (err=%v)", newCore, target, err)
	}
	got, err := exec.Command(path, "update", "status").CombinedOutput()
	if err != nil || string(got) != "update\nstatus\n" {
		t.Fatal("updated command did not execute pass-through cleanly", string(got), err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	foreign := []byte("#!/bin/sh\nexit 77\n")
	if err = os.WriteFile(path, foreign, 0700); err != nil {
		t.Fatal(err)
	}
	if err = rebindLocalInstalledCommand(home, oldCore, newCore, root, data); err == nil {
		t.Fatal("foreign command accepted")
	}
	if b, _ := os.ReadFile(path); string(b) != string(foreign) {
		t.Fatal("foreign command overwritten")
	}
}

func TestLocalEnrollmentRebindsPrimaryWhenSecondaryAlreadyCurrent(t *testing.T) {
	home := t.TempDir()
	root, data := filepath.Join(home, "original"), filepath.Join(home, "data")
	oldCore, newCore := filepath.Join(root, "fased-app"), filepath.Join(home, "protected", "fased-app")
	path, err := installCommandAt(home, oldCore, root, data, false)
	if err != nil {
		t.Fatal(err)
	}
	secondary := filepath.Join(home, ".local", "bin", "fased-app")
	if err = os.Symlink(newCore, secondary); err != nil {
		t.Fatal(err)
	}
	if err = rebindLocalInstalledCommand(home, oldCore, newCore, root, data); err != nil {
		t.Fatal(err)
	}
	got, err := os.Readlink(path)
	if err != nil || got != newCore {
		t.Fatal("primary command still points at the predecessor", got, err)
	}
}

func TestLocalEnrollmentRebindsBothKnownAliases(t *testing.T) {
	home := t.TempDir()
	root, data := filepath.Join(home, "original"), filepath.Join(home, "data")
	oldCore, newCore := filepath.Join(root, "fased-app"), filepath.Join(home, "protected", "fased-app")
	primary, err := installCommandAt(home, oldCore, root, data, false)
	if err != nil {
		t.Fatal(err)
	}
	secondary := filepath.Join(home, ".local", "bin", "fased-app")
	if err = os.Symlink(oldCore, secondary); err != nil {
		t.Fatal(err)
	}
	if err = rebindLocalInstalledCommand(home, oldCore, newCore, root, data); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{primary, secondary} {
		got, err := os.Readlink(name)
		if err != nil || got != newCore {
			t.Fatal("command still points at the predecessor", name, got, err)
		}
	}
}

func TestVerifiedInstalledCommandPreservesForeignFirstName(t *testing.T) {
	home := t.TempDir()
	directory := filepath.Join(home, ".local/bin")
	if e := os.MkdirAll(directory, 0755); e != nil {
		t.Fatal(e)
	}
	foreign := []byte("#!/bin/sh\nexit 19\n")
	if e := os.WriteFile(filepath.Join(directory, "fased"), foreign, 0700); e != nil {
		t.Fatal(e)
	}
	expected, e := installCommandAt(home, "/fixed/core", "/fixed/root", "/fixed/data", true)
	if e != nil {
		t.Fatal(e)
	}
	got, e := verifiedInstalledCommand(home, "/fixed/core", "/fixed/root", "/fixed/data", true)
	if e != nil || got != expected || filepath.Base(got) != "fased-app" {
		t.Fatal(got, expected, e)
	}
	b, e := os.ReadFile(filepath.Join(directory, "fased"))
	if e != nil || string(b) != string(foreign) {
		t.Fatal("foreign launcher changed", e)
	}
}
