package localinstall

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/hostplatform"
)

func TestLocalProtectionBoundary(t *testing.T) {
	p, engine := installFixture(t)
	for _, dir := range []string{p.Data, p.Root} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	folder := t.TempDir()
	if err := os.Chmod(folder, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(folder, "new.key")
	var saved int

	save := func(_ context.Context, root, to string) error {
		if root != p.Data || to != path {
			t.Fatal("unexpected recovery target")
		}
		if lock, err := core.LockInstance(filepath.Join(root, "instance.lock")); err == nil {
			lock.Close()
			t.Fatal("instance not fenced")
		}
		saved++
		return nil
	}
	ctx := t.Context()
	for _, bad := range []string{engine, "relative", filepath.Join(p.Data, "key"), filepath.Join(p.Root, "key")} {
		if prepareProtection(ctx, p, bad, save) == nil {
			t.Fatal("unsafe destination accepted")
		}
	}
	owned, err := core.LockInstance(filepath.Join(p.Data, "instance.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if prepareProtection(ctx, p, path, save) == nil {
		t.Fatal("running profile accepted")
	}
	owned.Close()
	if saved != 0 {
		t.Fatal("setup ran before checks")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if prepareProtection(cancelled, p, path, save) == nil || saved != 0 {
		t.Fatal("decline ignored")
	}
	if err := prepareProtection(ctx, p, path, save); err != nil || saved != 1 {
		t.Fatalf("setup %d: %v", saved, err)
	}
	file := filepath.Join(p.Data, "core.sqlite")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if prepareProtection(ctx, p, path, save) == nil || saved != 1 {
		t.Fatal("existing profile adopted")
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "original" {
		t.Fatal("owner evidence changed")
	}
}

func TestProtectionBeforePublication(t *testing.T) {
	platform, err := hostplatform.Current()
	if err != nil || platform.ID != "fedora" {
		t.Skip("Fedora installer")
	}
	p, engine := installFixture(t)
	expected, _ := digest(engine)
	calls := 0
	opts := Options{Engine: engine, EngineSHA256: expected, Location: "local", Start: true, SetupProtection: func(context.Context, Paths) error { calls++; return context.Canceled }}
	bad := opts
	bad.EngineSHA256 = bytesDigest(nil)
	if _, err := Install(t.Context(), p, bad); err == nil || calls != 0 {
		t.Fatal("setup before input validation")
	}
	if _, err := Install(t.Context(), p, opts); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("refusal %v calls %d", err, calls)
	}
	for _, name := range []string{engineName, "install.json", definitionName} {
		if _, err := os.Lstat(filepath.Join(p.Root, name)); !os.IsNotExist(err) {
			t.Fatal("published after refusal", name)
		}
	}
}

func TestUpgradeBackupRequirements(t *testing.T) {
	flags := map[string]bool{"workersHealthy": true, "restartReady": true, "protectedSigner": true, "recoveryVerified": true, "walletSigner": false, "financialExecution": false}
	h := core.Health{InstanceID: "local", Status: "ok", Capabilities: flags}
	if !upgradeReady("local", h) || upgradeReady("other", h) {
		t.Fatal("identity")
	}
	h.InFlightMining = true
	if paperProtectionReady("local", h) {
		t.Fatal("accepted active mining")
	}
	h.InFlightMining = false
	for key, v := range flags {
		flags[key] = !v
		if upgradeReady("local", h) {
			t.Fatal("wrong", key)
		}
		delete(flags, key)
		if upgradeReady("local", h) {
			t.Fatal("missing", key)
		}
		flags[key] = v
	}
}

func TestUpgradeArchiveBeforeSwap(t *testing.T) {
	platform, err := hostplatform.Current()
	if err != nil || platform.ID != "fedora" {
		t.Skip("Fedora installer")
	}
	p, engine := installFixture(t)
	o := Options{Location: "local", Engine: engine}
	m, err := Install(t.Context(), p, o)
	if err != nil {
		t.Fatal(err)
	}
	addr := filepath.Join(p.Data, "core.sock")
	sock, err := net.Listen("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	ep := core.Endpoint{Network: "unix", Address: addr, InstanceID: "example", URL: "http://127.0.0.1:7331"}
	if err = core.WritePrivateJSON(filepath.Join(p.Data, "endpoint.json"), ep); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "archive")
	original := []byte("verified synthetic bytes")
	if err = os.WriteFile(file, original, 0600); err != nil {
		t.Fatal(err)
	}
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		matched := r.URL.RequestURI() == core.RestartProbePath && r.Header.Get("X-Fased-Archive-SHA256") == bytesDigest(original) && r.Header.Get("X-Fased-Instance") == ep.InstanceID
		_ = json.NewEncoder(w).Encode(core.Health{InstanceID: ep.InstanceID, APIVersion: core.APIVersion, Status: "ok", Capabilities: map[string]bool{"workersHealthy": true, "restartReady": true, "protectedSigner": true, "recoveryVerified": matched, "walletSigner": false, "financialExecution": false}})
	})}
	go srv.Serve(sock)
	defer srv.Close()
	o.Upgrade = true
	o.SelectBackup = func(context.Context) (string, error) { return file, nil }
	if err = checkUpgradeBackup(t.Context(), p, o.SelectBackup); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(engine, []byte("new package"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, []byte("changed synthetic bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, choose := range []func(context.Context) (string, error){o.SelectBackup, func(context.Context) (string, error) { return "", context.Canceled }} {
		o.SelectBackup = choose
		if _, err = Install(t.Context(), p, o); !errors.Is(err, ErrRecoveryRequired) {
			t.Fatalf("refusal: %v", err)
		}
		current, err := Load(p)
		if err != nil || current.Phase != "ready" || !sameFiles(m.Files, current.Files) || verify(m) != nil {
			t.Fatal("prior installation changed")
		}
	}
}

// Only run on the identified owner host. No GUI, admin commands, service
// mutations, data migrations or test replacements are permitted here.
func TestDeviceOwnerReadiness(t *testing.T) {
	if os.Getenv("FASED_CHECK_OWNER_PAPER") != "1" {
		t.Skip("explicit owner acceptance only")
	}
	if err := protectionPreflight(true)(); err != nil {
		t.Fatal(err)
	}
}
