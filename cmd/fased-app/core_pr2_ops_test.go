package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
)

func TestCorePR2ReverseProxySecretWiringAndPersistence(t *testing.T) {
	prevCtl := serverSystemctlSystem
	prevProv := serverHardenedProvisionOS
	prevProbe := serverHardenedHealthProbe
	prevBinInst := serverBinaryInstaller
	prevOwn := serverHardenedOwnershipFix
	prevCfgDir := hardenedServerConfigDir
	t.Cleanup(func() {
		serverSystemctlSystem = prevCtl
		serverHardenedProvisionOS = prevProv
		serverHardenedHealthProbe = prevProbe
		serverBinaryInstaller = prevBinInst
		serverHardenedOwnershipFix = prevOwn
		hardenedServerConfigDir = prevCfgDir
	})

	serverSystemctlSystem = func(context.Context, ...string) error { return nil }
	serverHardenedProvisionOS = func(context.Context, hardenedUnitSpec) error { return nil }
	serverHardenedHealthProbe = func(context.Context, string, time.Duration) error { return nil }
	serverHardenedOwnershipFix = func(context.Context, string, string) error { return nil }
	hardenedServerConfigDir = ""

	tmp := t.TempDir()
	appDir := filepath.Join(tmp, "app")
	signerDir := filepath.Join(tmp, "signer")
	svcDir := filepath.Join(tmp, "systemd")
	credDir := filepath.Join(tmp, "creds")
	fakeBin := filepath.Join(tmp, "fased-app")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	serverBinaryInstaller = func(string) (string, error) { return fakeBin, nil }

	var out bytes.Buffer
	if err := installHardenedServer(
		"systemd", "domain", "app.example.org", "127.0.0.1:7331",
		appDir, signerDir, filepath.Dir(fakeBin), svcDir, credDir, fakeBin,
		false, true, true, &out,
	); err != nil {
		t.Fatalf("installHardenedServer(domain): %v", err)
	}

	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("decode install output: %v", err)
	}
	secretPath, _ := payload["proxySecretFile"].(string)
	if secretPath == "" {
		t.Fatalf("expected proxySecretFile in output, got %v", payload)
	}
	secret, err := loadProxySharedSecretFile(secretPath)
	if err != nil {
		t.Fatalf("load generated proxy secret: %v", err)
	}
	if len(secret) != 64 {
		t.Fatalf("expected 64-char hex proxy secret, got len=%d", len(secret))
	}

	unitRaw, err := os.ReadFile(filepath.Join(svcDir, hardenedAppUnitName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(unitRaw), "--proxy-secret-file "+secretPath) {
		t.Fatalf("expected --proxy-secret-file in unit:\n%s", string(unitRaw))
	}

	caddyRaw, err := os.ReadFile(filepath.Join(appDir, "server", "Caddyfile"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(caddyRaw), proxySecretPlaceholder) {
		t.Fatalf("placeholder leaked into Caddyfile:\n%s", string(caddyRaw))
	}
	if !strings.Contains(string(caddyRaw), "header_up X-Fased-Proxy-Secret "+secret) {
		t.Fatalf("missing X-Fased-Proxy-Secret header in Caddyfile:\n%s", string(caddyRaw))
	}

	// Re-running install must preserve the existing proxy secret so reverse proxy config stays valid.
	out.Reset()
	if err := installHardenedServer(
		"systemd", "domain", "app.example.org", "127.0.0.1:7331",
		appDir, signerDir, filepath.Dir(fakeBin), svcDir, credDir, fakeBin,
		false, true, true, &out,
	); err != nil {
		t.Fatalf("upgrade installHardenedServer(domain): %v", err)
	}
	secretAfter, err := loadProxySharedSecretFile(secretPath)
	if err != nil || secretAfter != secret {
		t.Fatalf("expected proxy secret to persist across upgrade: before=%q after=%q err=%v", secret, secretAfter, err)
	}
}

func TestCorePR2DoctorCustodyDiskAndFallbackHealth(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "state")
	if err := core.EnsurePrivateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	store, err := core.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	// Create a valid custody.sqlite inside signer-vault.
	cs, err := custody.NewService(custody.Config{DataDir: dir, AllowInsecureDevKEK: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = cs.Close()

	// Spin up a loopback health endpoint and reference it in server-config.json so fallback probe works.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok","version":"0.7.7","instanceId":"doctor"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	listenAddr := strings.TrimPrefix(srv.URL, "http://")
	cfg := serverConfig{
		Version:   1,
		Transport: "ssh",
		Listen:    listenAddr,
		DataDir:   dir,
	}
	if err := core.WritePrivateJSON(filepath.Join(dir, serverConfigFile), cfg); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := doctorCommand([]string{"--data-dir", dir, "--json"}, &out, io.Discard); err != nil {
		t.Fatalf("doctorCommand: %v", err)
	}
	var rep doctorReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode doctor report: %v", err)
	}
	if !rep.ServerConfig {
		t.Fatalf("expected ServerConfig=true")
	}
	if !rep.DaemonRunning || rep.DaemonURL != "http://"+listenAddr || rep.Installation.RunningVersion != "0.7.7" {
		t.Fatalf("expected fallback DaemonRunning=true at %s, got running=%v url=%q", listenAddr, rep.DaemonRunning, rep.DaemonURL)
	}
	if rep.DiskFreeBytes == 0 {
		t.Fatalf("expected DiskFreeBytes > 0")
	}
	foundCustody := false
	for _, db := range rep.Databases {
		if db.Name == "signer-vault/custody.sqlite" && db.Exists && db.Healthy {
			foundCustody = true
		}
	}
	if !foundCustody {
		t.Fatalf("expected healthy signer-vault/custody.sqlite in doctor report, got %+v", rep.Databases)
	}
}

func TestCorePR2BackupCustodyNoticeAndIncludeCustodyRestore(t *testing.T) {
	t.Parallel()
	srcDir := filepath.Join(t.TempDir(), "src")
	if err := core.EnsurePrivateDirectory(srcDir); err != nil {
		t.Fatal(err)
	}
	store, err := core.OpenStore(srcDir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	cfg := custody.Config{DataDir: srcDir, KEKSource: backupTestKeyring{}, RequireOSKEK: true}
	cs, err := custody.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_ = cs.Close()

	// 1. Default backup warns that custody.sqlite is excluded.
	defaultArchive := filepath.Join(t.TempDir(), "default.tar.gz")
	var out, errOut bytes.Buffer
	if err := (backupCLI{}).runStateBackup([]string{"--data-dir", srcDir, "--out", defaultArchive, "--json"}, srcDir, &out, &errOut); err != nil {
		t.Fatalf("default backup: %v", err)
	}
	var defRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &defRes); err != nil {
		t.Fatal(err)
	}
	if included, _ := defRes["custodyVaultIncluded"].(bool); included {
		t.Fatalf("expected custodyVaultIncluded=false by default")
	}
	if note, _ := defRes["custodyVaultNote"].(string); !strings.Contains(note, "custody.sqlite") {
		t.Fatalf("expected custodyVaultNote explaining exclusion, got %q", note)
	}

	// 2. --include-custody snapshots and restores custody.sqlite cleanly (including custom --signer-data-dir).
	fullArchive := filepath.Join(t.TempDir(), "full.tar.gz")
	out.Reset()
	errOut.Reset()
	if err := (backupCLI{}).runStateBackup([]string{"--data-dir", srcDir, "--out", fullArchive, "--include-custody", "--json"}, srcDir, &out, &errOut); err != nil {
		t.Fatalf("full backup: %v", err)
	}
	var fullRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &fullRes); err != nil {
		t.Fatal(err)
	}
	if included, _ := fullRes["custodyVaultIncluded"].(bool); !included {
		t.Fatalf("expected custodyVaultIncluded=true with --include-custody")
	}

	dstDir := filepath.Join(t.TempDir(), "dst")
	dstSignerDir := filepath.Join(t.TempDir(), "dst-signer")
	out.Reset()
	cli := backupCLI{signer: cfg}
	restore := func() error {
		out.Reset()
		return cli.runStateRestore([]string{"--data-dir", dstDir, "--signer-data-dir", dstSignerDir, "--from", fullArchive, "--json"}, dstDir, &out, &errOut)
	}
	// Plain legacy archives require the original, separately retained seal.
	if err := restore(); err == nil || !strings.Contains(err.Error(), "existing signer master key missing") {
		t.Fatalf("missing seal: %v", err)
	}
	seal := filepath.Join("signer-vault", "signer-master.key.sealed")
	data, err := os.ReadFile(filepath.Join(srcDir, seal))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dstSignerDir, seal), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := restore(); err != nil {
		t.Fatalf("full restore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "core.sqlite")); err != nil {
		t.Fatalf("missing restored core.sqlite: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstSignerDir, "signer-vault", "custody.sqlite")); err != nil {
		t.Fatalf("missing restored signer-vault/custody.sqlite in --signer-data-dir: %v", err)
	}
}

func TestCorePR2HostPurgeFlagValidation(t *testing.T) {
	t.Parallel()
	if err := hostCommand([]string{"service", "status", "--purge"}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "--purge is only supported with uninstall") {
		t.Fatalf("expected --purge rejection on service status, got %v", err)
	}
}
