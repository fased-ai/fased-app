package localinstall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
)

func installFixture(t *testing.T) (Paths, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "li-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	engine := filepath.Join(dir, "source-core")
	if err = os.WriteFile(engine, []byte("reconstructible binary fixture, never executed"), 0700); err != nil {
		t.Fatal(err)
	}
	return Paths{Root: filepath.Join(dir, "app"), Data: filepath.Join(dir, "state")}, engine
}
func TestInstallRetryIdentityAndData(t *testing.T) {
	p, engine := installFixture(t)
	m, err := Install(t.Context(), p, Options{Engine: engine})
	if err != nil {
		t.Fatal(err)
	}
	if m.Phase != "ready" || m.Autostart {
		t.Fatal("unexpected install state")
	}
	keep := filepath.Join(p.Data, "owner-state")
	if err = os.WriteFile(keep, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(filepath.Join(p.Root, "fased-app"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Install(t.Context(), p, Options{Engine: engine}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(filepath.Join(p.Root, "fased-app"))
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("same identity was rewritten")
	}
	if err = os.WriteFile(engine, []byte("different source"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = Install(t.Context(), p, Options{Engine: engine}); err == nil {
		t.Fatal("unverified update was accepted")
	}
	data, err := os.ReadFile(keep)
	if err != nil || string(data) != "preserve" {
		t.Fatal("app data changed")
	}
	if err = os.WriteFile(filepath.Join(p.Root, "fased-app"), []byte("tampered"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = verify(m); err == nil {
		t.Fatal("tampered executable accepted")
	}
}

func TestVerifiedInstallRefusesChangedInputBeforeMutation(t *testing.T) {
	for _, kind := range []string{"engine", "desktop", "malformed", "uppercase", "missing-desktop"} {
		t.Run(kind, func(t *testing.T) {
			p, engine := installFixture(t)
			want, err := digest(engine)
			if err != nil {
				t.Fatal(err)
			}
			o := Options{Engine: engine, EngineSHA256: want}
			switch kind {
			case "engine":
				if err = os.WriteFile(engine, []byte("changed after bundle verification"), 0700); err != nil {
					t.Fatal(err)
				}
			case "desktop":
				o.Desktop = engine
				o.DesktopSHA256 = strings.Repeat("0", 64)
			case "malformed":
				o.EngineSHA256 = "not-a-digest"
			case "uppercase":
				o.EngineSHA256 = strings.ToUpper(want)
			case "missing-desktop":
				o.DesktopSHA256 = want
			}
			if _, err = Install(t.Context(), p, o); err == nil {
				t.Fatal("verified source mismatch accepted", kind)
			}
			for _, path := range []string{p.Root, p.Data} {
				if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("invalid source touched installation/state", path, err)
				}
			}
		})
	}
}

func TestVerifiedStagingRejectsChangedCopyAndAllowsRetry(t *testing.T) {
	p, engine := installFixture(t)
	want, err := digest(engine)
	if err != nil {
		t.Fatal(err)
	}
	if err = core.EnsurePrivateDirectory(p.Root); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(p.Root, engineName)
	if err = writeNew(target, strings.NewReader("changed while source was copied"), 0700, want); err == nil {
		t.Fatal("changed copy published as verified application")
	}
	for _, path := range []string{target, filepath.Join(p.Root, ".staging-"+engineName)} {
		if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("rejected copy left an owned file", path, err)
		}
	}
	// An interrupted preparing receipt may retry the same verified source; bad
	// staged bytes must not poison its final target or affect the state directory.
	input, err := os.Open(engine)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if err = writeNew(target, input, 0700, want); err != nil {
		t.Fatal("verified source could not retry", err)
	}
	if got, err := digest(target); err != nil || got != want {
		t.Fatal("restored source identity changed", got, err)
	}
}

func TestVerifiedInstallRetryPreservesExistingState(t *testing.T) {
	p, engine := installFixture(t)
	want, err := digest(engine)
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Engine: engine, EngineSHA256: want}
	if _, err = Install(t.Context(), p, o); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(p.Data, "retained-owner-record")
	if err = os.WriteFile(state, []byte("disposable preserved record"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(p.Root, "install.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Install(t.Context(), p, o); err != nil {
		t.Fatal("identical verified retry failed", err)
	}
	if err = os.WriteFile(engine, []byte("substituted after bundle verification"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = Install(t.Context(), p, o); err == nil {
		t.Fatal("verified retry accepted substituted source")
	}
	after, err := os.ReadFile(filepath.Join(p.Root, "install.json"))
	if err != nil || string(before) != string(after) {
		t.Fatal("refused retry changed installation identity", err)
	}
	if data, err := os.ReadFile(state); err != nil || string(data) != "disposable preserved record" {
		t.Fatal("verified retry changed owner state", err)
	}
	if got, err := digest(filepath.Join(p.Root, engineName)); err != nil || got != want {
		t.Fatal("verified retry replaced installed bytes", got, err)
	}
}
func TestInterruptedFirstInstallResumesWithoutAdoptingUnknownFiles(t *testing.T) {
	p, engine := installFixture(t)
	m, err := Install(t.Context(), p, Options{Engine: engine})
	if err != nil {
		t.Fatal(err)
	}
	m.Phase = "preparing"
	if err = core.WritePrivateJSON(filepath.Join(p.Root, "install.json"), m); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(p.Root, "fased-app")); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(p.Root, ".staging-fased-app"), []byte("partial copy"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = Install(t.Context(), p, Options{Engine: engine}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(p.Root, ".staging-fased-app")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("staging copy remains")
	}
	other, source := installFixture(t)
	if err = os.MkdirAll(other.Root, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(other.Root, "unknown"), []byte("user file"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Install(context.Background(), other, Options{Engine: source}); err == nil {
		t.Fatal("unknown directory was adopted")
	}
}
func TestDefinitionRejectsExposureAndEscapesPaths(t *testing.T) {
	p, _ := installFixture(t)
	if _, err := definition(p, Options{Listen: "0.0.0.0:7331"}); err == nil {
		t.Fatal("public listener allowed")
	}
	if _, err := definition(p, Options{Listen: "127.0.0.1:7331", PublicOrigin: "http://public.example"}); err == nil {
		t.Fatal("insecure proxy origin allowed")
	}
	p.Root += " space%$\""
	unit, err := linuxDefinition(p, Options{Listen: "127.0.0.1:7331"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(unit), "space%%$$\\\"") || !strings.Contains(string(unit), "NoNewPrivileges=yes") || !strings.Contains(string(unit), "ProtectHome=read-only") || !strings.Contains(string(unit), "ReadWritePaths=") {
		t.Fatal("service quoting or hardening absent")
	}
	if !strings.Contains(string(unit), "PrivateUsers=yes") || !strings.Contains(string(unit), "--require-sandbox") {
		t.Fatal("user namespace or enforcement check missing")
	}
	unit, err = linuxDefinition(p, Options{Listen: "127.0.0.1:7331"}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"ExecStart=/usr/bin/bwrap --unshare-user --disable-userns --cap-drop ALL", "--ro-bind / / --bind " + quote(p.Data) + " " + quote(p.Data), "--unshare-pid", "--require-sandbox", "space%%$$\\\"", "NoNewPrivileges=yes"} {
		if !strings.Contains(string(unit), required) {
			t.Fatalf("Ubuntu sandbox lacks %q", required)
		}
	}
	for _, forbidden := range []string{"PrivateUsers=", "PrivateTmp=", "ProtectSystem=", "ProtectHome=", "ProtectKernelTunables=", "ProtectControlGroups=", "ReadOnlyPaths=", "ReadWritePaths="} {
		if strings.Contains(string(unit), forbidden) {
			t.Fatalf("systemd would create a restricted parent namespace: %s", forbidden)
		}
	}
}

func TestUbuntuSandboxSelection(t *testing.T) {
	for _, release := range []string{"ID=ubuntu\nVERSION_ID=24.04\n", "ID=\"ubuntu\"\nVERSION_ID=\"24.04\"\n", "ID=linuxmint\nID_LIKE=\"ubuntu debian\"\nVERSION_ID=22\n"} {
		if !ubuntu2404(release) {
			t.Fatal("Ubuntu 24.04 did not select its profiled helper")
		}
	}
	for _, release := range []string{"ID=fedora\nVERSION_ID=44\n", "ID=ubuntu\nVERSION_ID=22.04\n", "ID_LIKE=ubuntu\nVERSION_ID=24.04\n", ""} {
		if ubuntu2404(release) {
			t.Fatal("unsupported OS selected Ubuntu prerequisites")
		}
	}
}

func TestNestedPathsAndInterruptedRemoval(t *testing.T) {
	p, engine := installFixture(t)
	for _, bad := range []Paths{{Root: filepath.Join(p.Data, "app"), Data: p.Data}, {Root: p.Root, Data: filepath.Join(p.Root, "state")}} {
		if _, e := Install(t.Context(), bad, Options{Engine: engine}); e == nil {
			t.Fatal("code/state containment accepted")
		}
	}
	m, e := Install(t.Context(), p, Options{Engine: engine})
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(p.Data, "keep"), []byte("preserve owner data"), 0600); e != nil {
		t.Fatal(e)
	}
	// Unit fixture represents the durable point after external unregistration;
	// it is not evidence of killing a real service transaction.
	m.Phase = "removing"
	if e = core.WritePrivateJSON(filepath.Join(p.Root, "install.json"), m); e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(filepath.Join(p.Root, engineName)); e != nil {
		t.Fatal(e)
	}
	if e = Uninstall(t.Context(), p); e != nil {
		t.Fatal(e)
	}
	if b, e := os.ReadFile(filepath.Join(p.Data, "keep")); e != nil || string(b) != "preserve owner data" {
		t.Fatal("state was removed")
	}
}

func TestInstalledSandboxRefusesOrdinaryWritableProcess(t *testing.T) {
	p, _ := installFixture(t)
	for _, dir := range []string{p.Root, p.Data} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := CheckSandbox(p.Root, p.Data); err == nil {
		t.Fatal("writable ordinary process passed installed enforcement")
	}
}

func TestUpgradeReplacesVerifiedFilesAndPreservesState(t *testing.T) {
	p, engine := installFixture(t)
	desktopPath := filepath.Join(filepath.Dir(engine), desktopName)
	if err := os.WriteFile(desktopPath, []byte("desktop-v1"), 0700); err != nil {
		t.Fatal(err)
	}
	v1EngineHash, err := digest(engine)
	if err != nil {
		t.Fatal(err)
	}
	v1DesktopHash, err := digest(desktopPath)
	if err != nil {
		t.Fatal(err)
	}
	m1, err := Install(t.Context(), p, Options{
		Engine:        engine,
		EngineSHA256:  v1EngineHash,
		Desktop:       desktopPath,
		DesktopSHA256: v1DesktopHash,
		Location:      "local",
	})
	if err != nil {
		t.Fatalf("initial install failed: %v", err)
	}
	stateFile := filepath.Join(p.Data, "core.sqlite")
	if err = os.WriteFile(stateFile, []byte("owner-wallet-state"), 0600); err != nil {
		t.Fatal(err)
	}

	// Prepare v2 engine and omit desktop to verify obsolete optional file removal too.
	if err = os.WriteFile(engine, []byte("engine-v2-binary"), 0700); err != nil {
		t.Fatal(err)
	}
	v2EngineHash, err := digest(engine)
	if err != nil {
		t.Fatal(err)
	}

	// Default Upgrade: false must still refuse differing bundle.
	if _, err = Install(t.Context(), p, Options{Engine: engine, EngineSHA256: v2EngineHash, Location: "local"}); err == nil {
		t.Fatal("default Upgrade=false unexpectedly allowed in-place replacement")
	}

	// Same inventory, different bytes must point to the verified upgrade path.
	if _, err = Install(t.Context(), p, Options{Engine: engine, EngineSHA256: v2EngineHash, Desktop: desktopPath, DesktopSHA256: v1DesktopHash, Location: "local"}); err == nil || !strings.Contains(err.Error(), "--upgrade") {
		t.Fatalf("expected verified upgrade guidance for changed binaries, got %v", err)
	}

	// Mismatched location must be refused even with Upgrade=true.
	if _, err = Install(t.Context(), p, Options{Engine: engine, EngineSHA256: v2EngineHash, Location: "remote", Upgrade: true}); err == nil {
		t.Fatal("Upgrade=true allowed location switch")
	}

	// Verified Upgrade=true replaces engine, removes obsolete desktop, and preserves data.
	m2, err := Install(t.Context(), p, Options{Engine: engine, EngineSHA256: v2EngineHash, Location: "local", Upgrade: true})
	if err != nil {
		t.Fatalf("verified Upgrade=true failed: %v", err)
	}
	if m2.Phase != "ready" || m2.Files[engineName] != v2EngineHash || m2.Files[desktopName] != "" {
		t.Fatalf("unexpected upgraded manifest: %+v", m2)
	}
	if m1.Files[engineName] == m2.Files[engineName] {
		t.Fatal("engine digest did not change after upgrade")
	}
	if got, err := digest(filepath.Join(p.Root, engineName)); err != nil || got != v2EngineHash {
		t.Fatalf("upgraded binary mismatch: got=%s err=%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(p.Root, desktopName)); !os.IsNotExist(err) {
		t.Fatalf("obsolete desktop binary was not removed on upgrade: %v", err)
	}
	if state, err := os.ReadFile(stateFile); err != nil || string(state) != "owner-wallet-state" {
		t.Fatalf("instance data was altered during upgrade: %q err=%v", string(state), err)
	}

	// Resuming an interrupted preparing upgrade succeeds with Upgrade=true.
	m2.Phase = "preparing"
	if err = core.WritePrivateJSON(filepath.Join(p.Root, "install.json"), m2); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(p.Root, engineName), []byte("old-before-crash"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = Install(t.Context(), p, Options{Engine: engine, EngineSHA256: v2EngineHash, Location: "local", Upgrade: true}); err != nil {
		t.Fatalf("resuming interrupted upgrade failed: %v", err)
	}
	if got, err := digest(filepath.Join(p.Root, engineName)); err != nil || got != v2EngineHash {
		t.Fatalf("resumed upgrade binary mismatch: got=%s err=%v", got, err)
	}

	// Tampered installed binary must refuse subsequent upgrade.
	if err = os.WriteFile(filepath.Join(p.Root, engineName), []byte("tampered-on-disk"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(engine, []byte("engine-v3-binary"), 0700); err != nil {
		t.Fatal(err)
	}
	v3Hash, err := digest(engine)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Install(t.Context(), p, Options{Engine: engine, EngineSHA256: v3Hash, Location: "local", Upgrade: true}); err == nil {
		t.Fatal("Upgrade=true accepted tampered existing installation")
	}
}

func TestUserSystemdUpdaterUnitsGeneration(t *testing.T) {
	xdgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdgDir)

	p, _ := installFixture(t)
	m := Manifest{Root: p.Root, Data: p.Data}
	ensureUserUpdaterUnits(m)

	pathUnit, err := UserUpdaterPathUnit()
	if err != nil {
		t.Fatalf("UserUpdaterPathUnit: %v", err)
	}
	if !strings.HasPrefix(pathUnit, filepath.Join(xdgDir, "systemd", "user")) {
		t.Fatalf("unexpected UserUpdaterPathUnit path: %q", pathUnit)
	}
	svcRaw, err := os.ReadFile(filepath.Join(filepath.Dir(pathUnit), userUpdaterServiceUnit))
	if err != nil {
		t.Fatalf("missing user updater service unit: %v", err)
	}
	for _, want := range []string{"Type=oneshot", "TimeoutStartSec=4min", "update", "self", "--respect-policy", "--trigger-file"} {
		if !strings.Contains(string(svcRaw), want) {
			t.Fatalf("user updater service unit missing %q:\n%s", want, string(svcRaw))
		}
	}
	pathRaw, err := os.ReadFile(pathUnit)
	if err != nil {
		t.Fatalf("missing user updater path unit: %v", err)
	}
	if !strings.Contains(string(pathRaw), "PathChanged="+filepath.Join(p.Data, "update-request.json")) || !strings.Contains(string(pathRaw), "TriggerLimitBurst=3") {
		t.Fatalf("unexpected user updater path unit:\n%s", string(pathRaw))
	}
	timerRaw, err := os.ReadFile(filepath.Join(filepath.Dir(pathUnit), userUpdaterTimerUnit))
	if err != nil {
		t.Fatalf("missing user updater timer unit: %v", err)
	}
	if !strings.Contains(string(timerRaw), "OnUnitActiveSec=1h") {
		t.Fatalf("unexpected user updater timer unit:\n%s", string(timerRaw))
	}
}

func TestSystemdUpdateRequiresStableService(t *testing.T) {
	props := map[string]string{"LoadState": "loaded", "CanStart": "yes", "RefuseManualStart": "no", "NeedDaemonReload": "no", "UnitFileState": "disabled"}
	for _, state := range []string{"active", "inactive", "activating", "deactivating", "reloading", "failed", ""} {
		props["ActiveState"] = state
		if got := validateUpdateService(props, Manifest{}) == nil; got != (state == "active" || state == "inactive") {
			t.Errorf("state %q accepted=%v", state, got)
		}
	}
	props["ActiveState"] = "active"
	props["NeedDaemonReload"] = "yes"
	if validateUpdateService(props, Manifest{}) == nil {
		t.Error("pending daemon reload permitted")
	}
}

func TestReinstallWithRetainedAccessLock(t *testing.T) {
	p, engine := installFixture(t)
	if err := core.EnsurePrivateDirectory(p.Root); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(p.Root, "access.lock")
	lock, err := core.LockInstance(path)
	if err != nil {
		t.Fatal(err)
	}
	install := func() error { _, err := Install(t.Context(), p, Options{Engine: engine}); return err }
	if err := install(); err == nil {
		t.Error("adopted directory with active access operation")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("unknown"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := install(); err == nil {
		t.Fatal("adopted nonempty lock")
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if err := install(); err != nil {
		t.Fatalf("idle access lock blocked reinstall: %v", err)
	}
}

func TestUnregisterPreservesUpdatersWithoutServiceOwnership(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(dir, "missing"))
	owner := Manifest{Root: filepath.Join(dir, "owner"), Data: filepath.Join(dir, "state")}
	ensureUserUpdaterUnits(owner)
	if err := unregister(t.Context(), Manifest{Root: filepath.Join(dir, "other")}); err == nil {
		t.Fatal("missing service manager accepted")
	}
	for name, want := range map[string]string{userUpdaterServiceUnit: linuxUpdaterServiceUnit(owner), userUpdaterPathUnit: linuxUpdaterPathUnit(owner), userUpdaterTimerUnit: linuxUpdaterTimerUnit()} {
		got, err := os.ReadFile(filepath.Join(dir, "systemd", "user", name))
		if err != nil || string(got) != want {
			t.Errorf("changed %s without confirming ownership: %v", name, err)
		}
	}
}

func TestLegacySignerReceiptReadOnly(t *testing.T) {
	p, engine := installFixture(t)
	m, err := Install(t.Context(), p, Options{Engine: engine, Location: "local"})
	if err != nil {
		t.Fatal(err)
	}
	m.Version = "0.1.10"
	signer := filepath.Join(p.Root, "fased-signer")
	if err = os.WriteFile(signer, []byte("old"), 0700); err != nil {
		t.Fatal(err)
	}
	m.Files["fased-signer"] = bytesDigest([]byte("old"))
	check := func(recognized bool) {
		t.Helper()
		if err := core.WritePrivateJSON(filepath.Join(p.Root, "install.json"), m); err != nil {
			t.Fatal(err)
		}
		_, err := Load(p)
		if err == nil || strings.Contains(err.Error(), "0.1.10") != recognized {
			t.Fatalf("legacy recognition = %v, got %v", recognized, err)
		}
		if _, err := Status(t.Context(), p); err == nil {
			t.Fatal("legacy admitted to updater")
		}
		if _, err := RecordEngineSwap(p, "0.7.7", m.Files[engineName]); err == nil {
			t.Fatal("legacy admitted to mutation")
		}
	}
	check(true)
	m.ApplicationSequence = 8
	m.ApplicationReleaseSHA256 = bytesDigest([]byte("release"))
	check(true)
	m.Files["other"] = m.Files["fased-signer"]
	check(false)
	delete(m.Files, "other")
	m.Version = "0.7.7"
	check(false)
	m.Version = "0.1.10"
	m.Files["fased-signer"] = bytesDigest([]byte("changed"))
	check(false)
}

func TestLocalServiceArgs(t *testing.T) {
	base := []string{"fased-app", "serve", "--data-dir", "/tmp/home", "--listen", "127.0.0.1:7332", "--instance-location", "local"}
	if d, l := localServiceArgs(base); d != base[3] || l != base[5] {
		t.Fatal("missed active service")
	}
	for _, args := range [][]string{base[:7], append(base, "--data-dir", "/other"), append(base, "--instance-location=remote"), append(base, "--public-origin", "https://remote"), base[1:]} {
		if d, _ := localServiceArgs(args); d != "" {
			t.Fatal("accepted ambiguous or remote service")
		}
	}
}

func TestPairedInstallRefusesReplacement(t *testing.T) {
	p, engine := installFixture(t)
	opts := Options{Engine: engine, Location: "local"}
	if _, err := Install(t.Context(), p, opts); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(p.Root, "install.json")
	before, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Data, "paper.authority"), []byte("/controlled/epoch\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(engine, []byte("different engine"), 0700); err != nil {
		t.Fatal(err)
	}
	opts.Upgrade = true
	if _, err := Install(t.Context(), p, opts); err == nil || !strings.Contains(err.Error(), "paired Paper") {
		t.Errorf("ordinary upgrade returned %v", err)
	}
	if got, err := os.ReadFile(receipt); err != nil || string(got) != string(before) {
		t.Fatal("installation receipt changed")
	}
}
