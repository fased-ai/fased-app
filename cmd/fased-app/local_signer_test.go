package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestMain(m *testing.M) {
	if os.Getenv("FASED_TEST_SIGNER_HELPER") == "1" {
		args := os.Args[1:]
		for i, a := range args {
			if a == "--" && i+1 < len(args) {
				if err := custody.RunDaemon(args[i+1:], "", os.Stdout, os.Stderr); err != nil {
					_, _ = os.Stderr.WriteString(err.Error() + "\n")
					os.Exit(1)
				}
				os.Exit(0)
			}
		}
		os.Exit(2)
	}
	os.Exit(m.Run())
}

func TestLocalSignerSupervisorSpawnsAndStopsCleanly(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping subprocess signer-daemon test in short mode")
	}
	dataDir := t.TempDir()
	t.Setenv("FASED_TEST_SIGNER_HELPER", "1")

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	sup, err := startLocalSignerSupervisor(ctx, dataDir, localSignerOptions{
		AllowInsecureDevKEK: true,
		ArgsPrefix:          []string{"--"},
		StartupTimeout:      8 * time.Second,
	})
	if err != nil {
		t.Fatalf("startLocalSignerSupervisor: %v", err)
	}
	t.Cleanup(func() { _ = sup.Close() })

	cli, err := custody.NewSocketClient(sup.AppEndpoint())
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}
	defer cli.Close()

	sec, err := cli.SecurityStatus(ctx)
	if err != nil {
		t.Fatalf("SecurityStatus: %v", err)
	}
	if !sec.ProcessIsolated {
		t.Fatalf("expected ProcessIsolated=true from supervised local signer-daemon")
	}

	if err := sup.Close(); err != nil {
		t.Logf("sup.Close exit info: %v", err)
	}
	if ok, _ := custody.ProbeSocketAt(ctx, sup.AppEndpoint()); ok {
		t.Fatalf("expected custody endpoint %s to be unreachable after Close()", sup.AppEndpoint())
	}

	// Re-spawning immediately against the same dataDir must succeed cleanly without lock conflicts.
	sup2, err := startLocalSignerSupervisor(ctx, dataDir, localSignerOptions{
		AllowInsecureDevKEK: true,
		ArgsPrefix:          []string{"--"},
		StartupTimeout:      8 * time.Second,
	})
	if err != nil {
		t.Fatalf("second startLocalSignerSupervisor after Close(): %v", err)
	}
	_ = sup2.Close()
}

func TestLocalSignerSupervisorFailsClosedWithoutOSKEK(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows DPAPI is always available for the active desktop user")
	}
	if runtime.GOOS == "darwin" {
		t.Skip("macOS login keychain may be unlocked on developer hosts")
	}
	dataDir := t.TempDir()
	t.Setenv("FASED_TEST_SIGNER_HELPER", "1")
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(t.TempDir(), "absent-dbus.sock"))

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := startLocalSignerSupervisor(ctx, dataDir, localSignerOptions{
		AllowInsecureDevKEK: false,
		ArgsPrefix:          []string{"--"},
		StartupTimeout:      5 * time.Second,
	})
	if !errors.Is(err, custody.ErrProtectedKEKUnavailable) {
		t.Fatalf("expected ErrProtectedKEKUnavailable without OS KEK, got %v", err)
	}
	if _, stErr := os.Stat(filepath.Join(dataDir, "signer-vault", "signer-master.key")); !errors.Is(stErr, os.ErrNotExist) {
		t.Fatalf("expected no plaintext dev master key created, got err=%v", stErr)
	}
}
