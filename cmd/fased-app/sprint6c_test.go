package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSprint6CServerControlSignerIsolationLaunchdFallbackAndHelp(t *testing.T) {
	// 1. --help prints canonical 5-verb CLI overview cleanly.
	var helpOut bytes.Buffer
	if err := run([]string{"--help"}, nil, &helpOut, io.Discard); err != nil {
		t.Fatalf("--help failed: %v", err)
	}
	for _, verb := range []string{"serve", "service", "update", "uninstall", "version"} {
		if !strings.Contains(helpOut.String(), verb) {
			t.Fatalf("--help output missing canonical verb %q:\n%s", verb, helpOut.String())
		}
	}

	// 2. server install writes isolated fased-server-signer.service + --custody-socket on systemd user install,
	//    server start|stop|restart dispatch cleanly, and server uninstall removes both units.
	prevCtl := serverSystemctl
	prevLaunch := serverLaunchctl
	prevTimeout := serverReadyTimeout
	prevCred := serverCredentialProvision
	t.Cleanup(func() {
		serverSystemctl = prevCtl
		serverLaunchctl = prevLaunch
		serverReadyTimeout = prevTimeout
		serverCredentialProvision = prevCred
	})

	var sysCalls [][]string
	serverSystemctl = func(_ context.Context, args ...string) error {
		sysCalls = append(sysCalls, append([]string(nil), args...))
		return nil
	}
	serverCredentialProvision = nil
	serverReadyTimeout = 10 * time.Millisecond

	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	systemdDir := filepath.Join(tmp, "systemd-user")

	if err := run([]string{
		"server", "install",
		"--transport", "ssh",
		"--listen", "127.0.0.1:7348",
		"--data-dir", dataDir,
		"--systemd-dir", systemdDir,
		"--binary", "/usr/local/bin/fased-app",
		"--start=false",
	}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("server install: %v", err)
	}
	appUnit, err := os.ReadFile(filepath.Join(systemdDir, "fased-server.service"))
	if err != nil {
		t.Fatalf("read fased-server.service: %v", err)
	}
	if !strings.Contains(string(appUnit), "--custody-socket") || !strings.Contains(string(appUnit), "Requires=fased-server-signer.service") {
		t.Fatalf("expected isolated signer socket in fased-server.service:\n%s", string(appUnit))
	}
	signerUnit, err := os.ReadFile(filepath.Join(systemdDir, "fased-server-signer.service"))
	if err != nil || !strings.Contains(string(signerUnit), "signer-daemon") {
		t.Fatalf("expected companion fased-server-signer.service, err=%v:\n%s", err, string(signerUnit))
	}

	// server start / stop / restart
	for _, verb := range []string{"start", "restart", "stop"} {
		if err := run([]string{"server", verb, "--data-dir", dataDir, "--service-manager", "systemd"}, nil, io.Discard, io.Discard); err != nil {
			t.Fatalf("server %s failed: %v", verb, err)
		}
	}
	if len(sysCalls) != 3 || sysCalls[0][0] != "start" || sysCalls[1][0] != "restart" || sysCalls[2][0] != "stop" {
		t.Fatalf("unexpected systemctl control calls: %+v", sysCalls)
	}

	// server uninstall cleans up companion signer unit too.
	if err := run([]string{"server", "uninstall", "--data-dir", dataDir, "--systemd-dir", systemdDir}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("server uninstall: %v", err)
	}
	if _, err := os.Stat(filepath.Join(systemdDir, "fased-server-signer.service")); !os.IsNotExist(err) {
		t.Fatalf("companion fased-server-signer.service was not removed on uninstall: %v", err)
	}

	// 3. Headless macOS launchd fallback: gui/<uid> bootstrap error falls back cleanly to user/<uid>.
	var launchCalls [][]string
	serverLaunchctl = func(_ context.Context, args ...string) error {
		launchCalls = append(launchCalls, append([]string(nil), args...))
		if len(args) >= 2 && args[0] == "bootstrap" && strings.HasPrefix(args[1], "gui/") {
			return errors.New("Bootstrap failed: 5: Input/output error")
		}
		return nil
	}
	if err := enableAndStartServerService(context.Background(), "launchd", "/tmp/com.fased.server.plist"); err != nil {
		t.Fatalf("expected headless launchd fallback to user/<uid> to succeed, got %v", err)
	}
	sawUserFallback := false
	for _, c := range launchCalls {
		if len(c) >= 2 && c[0] == "bootstrap" && strings.HasPrefix(c[1], "user/") {
			sawUserFallback = true
		}
	}
	if !sawUserFallback {
		t.Fatalf("expected user/<uid> fallback bootstrap call, got %+v", launchCalls)
	}
}
