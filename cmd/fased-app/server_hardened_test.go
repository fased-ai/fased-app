package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHardenedSystemdUnitsMatchDeployGoldenFiles(t *testing.T) {
	t.Parallel()
	spec := hardenedUnitSpec{
		Transport:     "ssh",
		Listen:        "127.0.0.1:7331",
		AppDataDir:    hardenedDefaultAppDataDir,
		SignerDataDir: hardenedDefaultSignerDataDir,
		BinaryPath:    hardenedDefaultBinary,
		CredDir:       hardenedDefaultCredDir,
	}

	gotSigner := buildHardenedSignerUnit(spec)
	goldenSigner, err := os.ReadFile(filepath.Join("..", "..", "deploy", "systemd", "fased-signer.service"))
	if err != nil {
		t.Fatalf("read golden signer unit: %v", err)
	}
	if gotSigner != string(goldenSigner) {
		t.Fatalf("hardened signer unit drifted from deploy/systemd/fased-signer.service:\nGOT:\n%s\nWANT:\n%s", gotSigner, string(goldenSigner))
	}

	gotApp := buildHardenedAppUnit(spec)
	goldenApp, err := os.ReadFile(filepath.Join("..", "..", "deploy", "systemd", "fased-app.service"))
	if err != nil {
		t.Fatalf("read golden app unit: %v", err)
	}
	if gotApp != string(goldenApp) {
		t.Fatalf("hardened app unit drifted from deploy/systemd/fased-app.service:\nGOT:\n%s\nWANT:\n%s", gotApp, string(goldenApp))
	}

	for _, tc := range []struct {
		file string
		got  string
	}{
		{"fased-updater.service", buildHardenedUpdaterServiceUnit(spec)},
		{"fased-updater.path", buildHardenedUpdaterPathUnit(spec)},
		{"fased-updater.timer", buildHardenedUpdaterTimerUnit()},
	} {
		golden, gErr := os.ReadFile(filepath.Join("..", "..", "deploy", "systemd", tc.file))
		if gErr != nil {
			t.Fatalf("read golden %s: %v", tc.file, gErr)
		}
		if tc.got != string(golden) {
			t.Fatalf("%s drifted from deploy/systemd/%s:\nGOT:\n%s\nWANT:\n%s", tc.file, tc.file, tc.got, string(golden))
		}
	}
}

func TestHardenedServerInitAllTransportsAndValidation(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		transport, domain string
		wantArgs          string
		wantOrigin        string
		wantComp          string
	}{
		{"ssh", "", "--listen 127.0.0.1:7331 --instance-location remote --remote-transport ssh", "", ""},
		{"tailscale", "vps.tail123.ts.net", "--listen 127.0.0.1:7331 --instance-location remote --remote-transport tailscale --public-origin https://vps.tail123.ts.net", "https://vps.tail123.ts.net", ""},
		{"cloudflare", "bot.example.com", "--listen 127.0.0.1:7331 --instance-location remote --remote-transport cloudflare --public-origin https://bot.example.com", "https://bot.example.com", "cloudflared.yml"},
		{"domain", "app.example.org", "--listen 127.0.0.1:7331 --instance-location remote --remote-transport domain --public-origin https://app.example.org", "https://app.example.org", "Caddyfile"},
	} {
		t.Run(tc.transport, func(t *testing.T) {
			outDir := t.TempDir()
			appDir := filepath.Join(t.TempDir(), "app")
			signerDir := filepath.Join(t.TempDir(), "signer")
			credDir := filepath.Join(t.TempDir(), "creds")
			args := []string{
				"server", "init", "--hardened",
				"--service-manager", "systemd",
				"--transport", tc.transport,
				"--listen", "127.0.0.1:7331",
				"--data-dir", appDir,
				"--signer-data-dir", signerDir,
				"--cred-dir", credDir,
				"--output-dir", outDir,
				"--json",
			}
			if tc.domain != "" {
				args = append(args, "--domain", tc.domain)
			}
			var out bytes.Buffer
			if err := run(args, nil, &out, io.Discard); err != nil {
				t.Fatalf("server init --hardened (%s): %v", tc.transport, err)
			}
			var plan serverInitPlan
			if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
				t.Fatal(err)
			}
			if !plan.Hardened || plan.SignerServiceFile != hardenedSignerUnitName || plan.ServiceFile != hardenedAppUnitName {
				t.Fatalf("unexpected hardened plan: %+v", plan)
			}
			if !strings.Contains(plan.ServiceUnit, tc.wantArgs) || !strings.Contains(plan.SignerServiceUnit, "--require-os-kek --require-owner-auth") {
				t.Fatalf("missing expected flags:\napp:\n%s\nsigner:\n%s", plan.ServiceUnit, plan.SignerServiceUnit)
			}
			if plan.PublicOrigin != tc.wantOrigin {
				t.Fatalf("publicOrigin = %q, want %q", plan.PublicOrigin, tc.wantOrigin)
			}
			if _, err := os.Stat(filepath.Join(outDir, hardenedSignerUnitName)); err != nil {
				t.Fatalf("missing written signer unit: %v", err)
			}
			if _, err := os.Stat(filepath.Join(outDir, hardenedAppUnitName)); err != nil {
				t.Fatalf("missing written app unit: %v", err)
			}
			if tc.wantComp != "" {
				if _, err := os.Stat(filepath.Join(outDir, tc.wantComp)); err != nil {
					t.Fatalf("missing companion %s: %v", tc.wantComp, err)
				}
			}
		})
	}

	for _, bad := range [][]string{
		{"server", "init", "--hardened", "--service-manager", "launchd", "--transport", "ssh"},
		{"server", "init", "--hardened", "--service-manager", "windows", "--transport", "ssh"},
		{"server", "init", "--hardened", "--service-manager", "systemd", "--transport", "tailscale"},
		{"server", "init", "--hardened", "--service-manager", "systemd", "--transport", "ssh", "--domain", "bad.example.com"},
	} {
		if err := run(bad, nil, io.Discard, io.Discard); err == nil {
			t.Fatalf("expected validation failure for %v", bad)
		}
	}
}

func TestHardenedServerLifecycleAndUpgradeRollback(t *testing.T) {
	prevCtl := serverSystemctlSystem
	prevProv := serverHardenedProvisionOS
	prevProbe := serverHardenedHealthProbe
	prevBinInst := serverBinaryInstaller
	t.Cleanup(func() {
		serverSystemctlSystem = prevCtl
		serverHardenedProvisionOS = prevProv
		serverHardenedHealthProbe = prevProbe
		serverBinaryInstaller = prevBinInst
	})

	var sysCalls [][]string
	serverSystemctlSystem = func(_ context.Context, args ...string) error {
		sysCalls = append(sysCalls, append([]string(nil), args...))
		return nil
	}
	provCount := 0
	serverHardenedProvisionOS = func(_ context.Context, spec hardenedUnitSpec) error {
		provCount++
		return os.MkdirAll(spec.SignerDataDir, 0o700)
	}
	serverHardenedHealthProbe = func(ctx context.Context, _ string, timeout time.Duration) error {
		deadline, ok := ctx.Deadline()
		if timeout < 30*time.Second || !ok || time.Until(deadline) < timeout+15*time.Second {
			t.Errorf("cold install needs time for health and remaining updater units, got probe %s, remaining %s", timeout, time.Until(deadline))
		}
		return nil
	}

	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	serviceDir := filepath.Join(root, "systemd")
	appData := filepath.Join(root, "app-data")
	signerData := filepath.Join(root, "signer-data")
	credDir := filepath.Join(root, "creds")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}

	binPayload := []byte("fased-app-v1")
	serverBinaryInstaller = func(target string) (string, error) {
		if err := os.WriteFile(target, binPayload, 0o700); err != nil {
			return "", err
		}
		return target, nil
	}

	// 1. Fresh install starts signer + app and records server-config.json.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("restart") != "check" && r.URL.Query().Get("restart") != "hold" {
			t.Error("missing restart probe")
		}
		if r.Method == http.MethodPost {
			w.Header().Set("X-Fased-Drain", "held")
		}
		io.WriteString(w, `{"status":"ok","version":"0.6.0","instanceId":"server","capabilities":{"restartReady":true,"protectedSigner":true}}`)
	}))
	defer srv.Close()
	var installOut bytes.Buffer
	if err := run([]string{
		"server", "install", "--hardened",
		"--service-manager", "systemd",
		"--transport", "cloudflare",
		"--domain", "node.example.com",
		"--listen", strings.TrimPrefix(srv.URL, "http://"),
		"--prefix", binDir,
		"--data-dir", appData,
		"--signer-data-dir", signerData,
		"--service-dir", serviceDir,
		"--cred-dir", credDir,
		"--json",
	}, nil, &installOut, io.Discard); err != nil {
		t.Fatalf("hardened install: %v", err)
	}
	if provCount != 1 {
		t.Fatalf("expected 1 OS provision call, got %d", provCount)
	}
	var instRes map[string]any
	if err := json.Unmarshal(installOut.Bytes(), &instRes); err != nil || instRes["hardened"] != true || instRes["started"] != true {
		t.Fatalf("unexpected install output: err=%v out=%s", err, installOut.String())
	}

	binPath := filepath.Join(binDir, serverBinaryName("linux"))
	if st, statErr := os.Stat(binPath); statErr != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("hardened install binary mode = %v (err=%v), want 0755", st, statErr)
	}
	appUnitPath := filepath.Join(serviceDir, hardenedAppUnitName)
	signerUnitPath := filepath.Join(serviceDir, hardenedSignerUnitName)
	v1AppUnit, _ := os.ReadFile(appUnitPath)

	serverHardenedHealthProbe = func(context.Context, string, time.Duration) error { return nil }

	// Verify hardened buildSelfUpdateLifecycleHooks integrates cleanly with server-config.json.
	beforeHook, afterHook, rollbackHook := buildSelfUpdateLifecycleHooks(appData, binDir, false)
	if beforeHook == nil || afterHook == nil || rollbackHook == nil {
		t.Fatal("expected hardened lifecycle hooks for self-update")
	}
	if running, err := beforeHook(t.Context()); err != nil || !running {
		t.Fatalf("pre-stop failed: %v", err)
	}
	sysCalls = nil
	if err := afterHook(context.Background(), true, "0.6.0", nil); err != nil {
		t.Fatalf("hardened afterHook failed: %v", err)
	}
	if len(sysCalls) != 2 || sysCalls[0][0] != "start" || sysCalls[0][1] != hardenedSignerUnitName || sysCalls[1][1] != hardenedAppUnitName {
		t.Fatalf("unexpected hardened afterHook systemctl calls: %+v", sysCalls)
	}

	// 2. Control verbs stop/start/restart both units cleanly.
	sysCalls = nil
	for _, verb := range []string{"stop", "start", "restart"} {
		if err := run([]string{"server", verb, "--hardened", "--data-dir", appData}, nil, io.Discard, io.Discard); err != nil {
			t.Fatalf("server %s --hardened: %v", verb, err)
		}
	}
	if len(sysCalls) != 6 {
		t.Fatalf("expected 6 systemctl calls across stop/start/restart, got %d: %+v", len(sysCalls), sysCalls)
	}

	// A failed installer upgrade must leave the updater's own rollback copy
	// untouched and restore even units that changed or did not exist before.
	retained := binPath + ".prev"
	if err := os.WriteFile(retained, []byte("retained generation"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{hardenedUpdaterServiceUnit, hardenedUpdaterTimerUnit} {
		if err := os.WriteFile(filepath.Join(serviceDir, name), []byte("prior "+name), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(serviceDir, hardenedUpdaterPathUnit)); err != nil {
		t.Fatal(err)
	}

	binPayload = []byte("fased-app-v2-broken")
	var probes []string
	serverHardenedHealthProbe = func(_ context.Context, listen string, _ time.Duration) error {
		probes = append(probes, listen)
		if listen == "127.0.0.1:7342" {
			return errors.New("health endpoint 503")
		}
		return nil
	}
	sysCalls = nil
	ownershipCalls := 0
	prevOwn := serverHardenedOwnershipFix
	serverHardenedOwnershipFix = func(_ context.Context, cfgP, _ string) error {
		ownershipCalls++
		if cfgP == "" || !strings.HasSuffix(cfgP, serverConfigFile) {
			t.Fatalf("unexpected ownership fix cfg arg: %q", cfgP)
		}
		return nil
	}
	defer func() { serverHardenedOwnershipFix = prevOwn }()
	err := run([]string{
		"server", "install", "--hardened",
		"--service-manager", "systemd",
		"--transport", "ssh",
		"--listen", "127.0.0.1:7342",
		"--prefix", binDir,
		"--data-dir", appData,
		"--signer-data-dir", signerData,
		"--service-dir", serviceDir,
		"--cred-dir", credDir,
	}, nil, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("expected hardened upgrade rollback error, got %v", err)
	}
	if len(probes) != 2 || probes[0] != "127.0.0.1:7342" || probes[1] != strings.TrimPrefix(srv.URL, "http://") {
		t.Errorf("missing restored service health check: %v", probes)
	}
	if ownershipCalls != 2 {
		t.Fatalf("expected 2 ownership fix calls (install + rollback), got %d", ownershipCalls)
	}
	// Rollback MUST stop services before restoring/restarting!
	if len(sysCalls) < 9 || sysCalls[5][0] != "stop" || sysCalls[8][0] != "start" {
		t.Fatalf("expected rollback to stop services before binary restore/start, sysCalls=%+v", sysCalls)
	}
	gotBin, _ := os.ReadFile(binPath)
	if string(gotBin) != "fased-app-v1" {
		t.Fatalf("binary not rolled back cleanly: got=%q", gotBin)
	}
	gotAppUnit, _ := os.ReadFile(appUnitPath)
	if !bytes.Equal(gotAppUnit, v1AppUnit) {
		t.Fatalf("app unit not rolled back cleanly:\ngot:\n%s\nwant:\n%s", gotAppUnit, v1AppUnit)
	}

	for path, want := range map[string]string{
		retained: "retained generation",
		filepath.Join(serviceDir, hardenedUpdaterServiceUnit): "prior " + hardenedUpdaterServiceUnit,
		filepath.Join(serviceDir, hardenedUpdaterTimerUnit):   "prior " + hardenedUpdaterTimerUnit,
	} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("rollback failed to preserve %s: %v", filepath.Base(path), err)
		}
	}
	if _, err := os.Stat(filepath.Join(serviceDir, hardenedUpdaterPathUnit)); !os.IsNotExist(err) {
		t.Error("new updater path unit survived rollback")
	}

	// 4. Uninstall disables units and preserves state unless --purge is passed.
	if err := run([]string{
		"server", "uninstall", "--hardened",
		"--data-dir", appData,
		"--signer-data-dir", signerData,
		"--service-dir", serviceDir,
		"--cred-dir", credDir,
	}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("hardened uninstall: %v", err)
	}
	if _, err := os.Stat(appUnitPath); !os.IsNotExist(err) {
		t.Fatalf("app unit was not removed: %v", err)
	}
	if _, err := os.Stat(signerUnitPath); !os.IsNotExist(err) {
		t.Fatalf("signer unit was not removed: %v", err)
	}
	if _, err := os.Stat(appData); err != nil {
		t.Fatalf("state dir should be preserved without --purge: %v", err)
	}
}

func TestHardenedRootPrivateHelpers(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	privDir := filepath.Join(base, "priv")
	cfgPath := filepath.Join(privDir, serverConfigFile)
	if err := writeHardenedPrivateJSONMode(cfgPath, map[string]any{"hardened": true}, true); err != nil {
		t.Fatalf("writeHardenedPrivateJSONMode: %v", err)
	}
	info, err := os.Lstat(cfgPath)
	if err != nil {
		t.Fatalf("lstat cfgPath: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 mode, got %o", info.Mode().Perm())
	}

	broadDir := filepath.Join(base, "broad")
	if err := os.MkdirAll(broadDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(broadDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := ensureHardenedPrivateDirMode(broadDir, true); err == nil {
		t.Fatal("expected broad 0755 dir to be rejected")
	}

	linkTarget := filepath.Join(base, "real")
	if err := os.MkdirAll(linkTarget, 0700); err != nil {
		t.Fatal(err)
	}
	symDir := filepath.Join(base, "symdir")
	if err := os.Symlink(linkTarget, symDir); err != nil {
		t.Fatal(err)
	}
	if err := ensureHardenedPrivateDirMode(symDir, true); err == nil {
		t.Fatal("expected symlink dir to be rejected")
	}

	symFile := filepath.Join(privDir, "sym.json")
	if err := os.Symlink(cfgPath, symFile); err != nil {
		t.Fatal(err)
	}
	if err := writeHardenedPrivateJSONMode(symFile, map[string]any{"ok": false}, true); err == nil {
		t.Fatal("expected symlink target file to be rejected")
	}
}

func TestHardenedActivationRequiresHealthyCore(t *testing.T) {
	for _, body := range []string{"ok", "redirect", `{"status":"error"}`, `{"status":"ok","version":"0.7.7","instanceId":"fixture"}`} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if body == "redirect" {
					if r.URL.Path == "/api/v1/health" {
						http.Redirect(w, r, "/other", 302)
						return
					}
					io.WriteString(w, `{"status":"ok","version":"0.7.7","instanceId":"fixture"}`)
					return
				}
				io.WriteString(w, body)
			}))
			defer server.Close()
			err := waitForHardenedHealth(t.Context(), server.Listener.Addr().String(), 200*time.Millisecond)
			if (err == nil) != strings.Contains(body, "instanceId") {
				t.Errorf("unexpected health result: %v", err)
			}
		})
	}
}
