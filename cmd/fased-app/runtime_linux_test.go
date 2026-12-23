//go:build linux

package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fased-ai/fased-app/internal/bundle"
	"github.com/fased-ai/fased-app/internal/localinstall"
)

func TestLinuxCoreReadinessDeadline(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		os, command string
		want        time.Duration
	}{
		{"linux", "install", time.Minute},
		{"linux", "service", 20 * time.Second},
		{"linux", "open", 20 * time.Second},
		{"darwin", "install", 15 * time.Second},
		{"windows", "install", 20 * time.Second},
	} {
		t.Run(tc.os+"/"+tc.command, func(t *testing.T) {
			for _, limit := range []time.Duration{time.Second, 2 * time.Minute} {
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), limit)
					defer cancel()
					start := time.Now()
					if _, err := waitForCore(ctx, dir, coreReadyTimeout(tc.os, tc.command)); err == nil {
						t.Fatal("missing endpoint reported ready")
					}
					if got := time.Since(start); got != min(limit, tc.want) {
						t.Fatalf("readiness waited %s, want %s", got, min(limit, tc.want))
					}
				})
			}
		})
	}
}

func TestBrowserInstallDoesNotRequireWalletWindowRuntime(t *testing.T) {
	missingWindow := filepath.Join(t.TempDir(), "missing-wallet-window")
	if err := checkDesktopRuntime(missingWindow); err == nil {
		t.Fatal("missing native window was not detected")
	}
	// Browser setup must still enforce the operating system's core sandbox.
	want := localinstall.CheckHostRuntime()
	got := desktopRuntime(context.Background(), missingWindow, "", t.TempDir(), false, false, nil, io.Discard)
	if (got == nil) != (want == nil) || got != nil && got.Error() != want.Error() {
		t.Fatalf("browser installation depended on the wallet window: got %v, host prerequisite %v", got, want)
	}
}

// This invokes the actual install command with a sealed, matching core and an
// inert native file. It never starts a service or changes the real home.
func TestBrowserInstallEntryDoesNotRequireWalletWindowRuntime(t *testing.T) {
	if os.Getenv("FASED_TEST_BROWSER_INSTALL") == "1" {
		dir, pin := os.Getenv("FASED_TEST_BUNDLE"), os.Getenv("FASED_TEST_PIN")
		root, data := os.Getenv("FASED_TEST_ROOT"), os.Getenv("FASED_TEST_DATA")
		// A desktop user's existing ~/.local may allow group writes. Refuse
		// before copying the engine or changing the managed service.
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
		local := filepath.Join(home, ".local")
		if err := os.MkdirAll(local, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(local, 0775); err != nil {
			t.Fatal(err)
		}
		defaults, err := localinstall.DefaultPaths()
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"install", "--bundle", dir, "--bundle-sha256", pin, "--start=false", "--autostart=false"}
		for _, opts := range [][]string{nil, {"--prefix", defaults.Root + "/."}} {
			err = hostCommand(append(args, opts...), io.Discard, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "owner-controlled") {
				t.Fatalf("unsafe command directory: %v", err)
			}
			if _, err := os.Stat(filepath.Join(defaults.Root, localinstall.EngineName())); !os.IsNotExist(err) {
				t.Fatalf("engine installed before launcher check: %v", err)
			}
		}
		if err := hostCommand([]string{"install", "--bundle", dir, "--bundle-sha256", pin, "--prefix", root, "--data-dir", data, "--start=false"}, io.Discard, io.Discard); err != nil {
			t.Fatal("browser installation failed before Wallets was opened:", err)
		}
		m, err := localinstall.Load(localinstall.Paths{Root: root, Data: data})
		if err != nil || m.Files[localinstall.DesktopName()] == "" {
			t.Fatal("the verified optional Wallets file was not preserved", err)
		}
		return
	}
	if os.Getuid() == 0 || localinstall.CheckHostRuntime() != nil {
		t.Skip("an ordinary user with the core sandbox prerequisite is required")
	}
	dir, manifest, _ := installationBundleFixture(t, true)
	source, err := os.Open("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	engine, err := os.OpenFile(filepath.Join(dir, localinstall.EngineName()), os.O_WRONLY|os.O_TRUNC, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(engine, source)
	if closeErr := engine.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	manifest.Files[localinstall.EngineName()], err = bundle.Inspect(filepath.Join(dir, localinstall.EngineName()))
	if err != nil {
		t.Fatal(err)
	}
	pin := saveInstallationBundle(t, dir, manifest)
	home := t.TempDir()
	command := exec.CommandContext(t.Context(), filepath.Join(dir, localinstall.EngineName()), "-test.run=^TestBrowserInstallEntryDoesNotRequireWalletWindowRuntime$")
	command.Env = append(os.Environ(), "HOME="+home, "FASED_TEST_BROWSER_INSTALL=1", "FASED_TEST_BUNDLE="+dir, "FASED_TEST_PIN="+pin,
		"FASED_TEST_ROOT="+filepath.Join(home, "app"), "FASED_TEST_DATA="+filepath.Join(home, "data"))
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("actual installer entry failed: %v %s", err, strings.TrimSpace(string(output)))
	}
}
