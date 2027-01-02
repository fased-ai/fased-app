package localinstall

import (
	"context"
	"errors"
	"fmt"
	"github.com/fased-ai/fased-app/internal/hostplatform"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const unitName = "fased-app.service"
const userUpdaterServiceUnit = "fased-app-updater.service"
const userUpdaterPathUnit = "fased-app-updater.path"
const userUpdaterTimerUnit = "fased-app-updater.timer"
const engineName = "fased-app"
const desktopName = "fased-desktop"
const definitionName = unitName

func defaultRoot(home string) string { return filepath.Join(home, ".local", "share", "fased-app") }

func supported() error {
	if os.Geteuid() == 0 {
		return errors.New("run Fased App as an ordinary OS user")
	}
	return nil
}
func quote(value string) string {
	value = strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "%", "%%", "$", "$$").Replace(value)
	return "\"" + value + "\""
}
func definition(p Paths, o Options) ([]byte, error) {
	return linuxDefinition(p, o, RequiresBubblewrap())
}

// Ubuntu 24.04's restricted unprivileged user namespaces can cause systemd
// to skip its filesystem sandbox. Use the distribution's profiled helper;
// never relax AppArmor globally or start an unsandboxed fallback.
func RequiresBubblewrap() bool {
	p, err := hostplatform.Current()
	// A failed platform/capability probe must not select the weaker sandbox.
	return err != nil || p.RestrictedNamespaces
}
func ubuntu2404(release string) bool { return hostplatform.RestrictedUbuntu(release) }
func CheckHostRuntime() error {
	if err := CheckHostTools(); err != nil {
		return err
	}
	if !RequiresBubblewrap() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "/usr/bin/bwrap", "--unshare-user", "--disable-userns", "--cap-drop", "ALL", "--ro-bind", "/", "/", "--", "/usr/bin/true").Run(); err != nil {
		return errors.New("Ubuntu sandbox prerequisite failed: rerun the verified package installer with --prepare-host or choose automatic host preparation in the terminal wizard; Fased will not start unprotected")
	}
	return nil
}
func CheckHostTools() error {
	if !RequiresBubblewrap() {
		return nil
	}
	info, err := os.Stat("/usr/bin/bwrap")
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return errors.New("This Ubuntu release requires the OS bubblewrap package; rerun install --install-runtime or ask the administrator to install it")
	}
	if owner, ok := info.Sys().(*syscall.Stat_t); !ok || owner.Uid != 0 || info.Mode().Perm()&0111 == 0 || info.Mode()&os.ModeSetuid != 0 {
		return errors.New("/usr/bin/bwrap must be the ordinary, root-owned non-setuid OS executable")
	}
	return nil
}
func bubblewrapArgs(p Paths) []string {
	return []string{"/usr/bin/bwrap", "--unshare-user", "--disable-userns", "--cap-drop", "ALL", "--unshare-pid", "--ro-bind", "/", "/", "--bind", quote(p.Data), quote(p.Data), "--proc", "/proc", "--remount-ro", "/proc", "--dev", "/dev", "--new-session", "--"}
}

func linuxDefinition(p Paths, o Options, bubblewrap bool) ([]byte, error) {
	if _, err := validateDefinition(p, o); err != nil {
		return nil, err
	}
	args := []string{quote(filepath.Join(p.Root, "fased-app")), "serve", "--data-dir", quote(p.Data), "--listen", quote(o.Listen), "--require-sandbox", "--installation-root", quote(p.Root)}
	if o.ProviderFixture {
		args = append(args, "--ai-fixture")
	}
	if o.Location != "" {
		args = append(args, "--instance-location", quote(o.Location))
	}
	if o.PublicOrigin != "" {
		args = append(args, "--public-origin", quote(o.PublicOrigin))
	}
	protection := "PrivateUsers=yes\nPrivateTmp=yes\nProtectSystem=strict\nProtectHome=read-only\nReadOnlyPaths=" + quote(p.Root) + "\nReadWritePaths=" + quote(p.Data) + "\nProtectControlGroups=yes\nProtectKernelTunables=yes\n"
	if bubblewrap {
		// All host mounts are read-only; only private state is writable. The
		// payload has no capabilities and cannot create nested user namespaces.
		args = append(bubblewrapArgs(p), args...)
		// Do not create an AppArmor-restricted parent namespace in systemd
		// before the OS helper can enter its distribution-supplied profile.
		protection = ""
	}
	unit := "[Unit]\nDescription=Fased App private core\nAfter=network.target\n\n[Service]\nType=simple\nExecStart=" + strings.Join(args, " ") + "\nRestart=on-failure\nRestartSec=3\nTimeoutStopSec=15\nUMask=0077\nLimitCORE=0\nNoNewPrivileges=yes\n" + protection + "RestrictSUIDSGID=yes\nLockPersonality=yes\n\n[Install]\nWantedBy=default.target\n"
	return []byte(unit), nil
}
func systemctl(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	if err != nil {
		return string(output), fmt.Errorf("user service manager refused %s: %s", args[0], strings.TrimSpace(string(output)))
	}
	return string(output), nil
}
func serviceProperties(ctx context.Context) (map[string]string, error) {
	output, err := systemctl(ctx, "show", unitName, "--property=LoadState,ActiveState,MainPID,FragmentPath,UnitFileState,CanStart,RefuseManualStart,NeedDaemonReload")
	p := map[string]string{}
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			p[key] = value
		}
	}
	if p["LoadState"] == "not-found" {
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}
func properties(ctx context.Context, m Manifest) (map[string]string, error) {
	p, err := serviceProperties(ctx)
	if err != nil || p["LoadState"] == "not-found" {
		return p, err
	}
	actual, err := filepath.EvalSymlinks(p["FragmentPath"])
	if err != nil || actual != filepath.Join(m.Root, unitName) {
		return nil, errors.New("another service uses the Fased App name; refusing to modify it")
	}
	return p, nil
}

// A disabled unit can be manually started. Never swap during a transition.
func validateUpdateService(p map[string]string, m Manifest) error {
	if p["ActiveState"] != "active" && p["ActiveState"] != "inactive" {
		return errors.New("Fased service is not in a stable state")
	}
	if p["LoadState"] != "loaded" || p["CanStart"] != "yes" || p["RefuseManualStart"] != "no" || p["NeedDaemonReload"] != "no" || p["UnitFileState"] == "masked" || p["UnitFileState"] == "masked-runtime" {
		return errors.New("Fased service is not ready to restart; the installation is preserved")
	}
	if m.Files[engineName] == released076 {
		_, _, err := planSwapUnit(m)
		return err
	}
	return nil
}
func userSystemdDir() (string, error) {
	if cfg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); cfg != "" {
		return filepath.Join(cfg, "systemd", "user"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", errors.New("cannot determine user systemd directory")
	}
	return filepath.Join(home, ".config", "systemd", "user"), nil
}

// UserUpdaterPathUnit returns the user-level systemd .path unit file for local Linux self-updates.
func UserUpdaterPathUnit() (string, error) {
	dir, err := userSystemdDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, userUpdaterPathUnit), nil
}

func linuxUpdaterServiceUnit(m Manifest) string {
	execArgs := []string{
		quote(filepath.Join(m.Root, engineName)),
		"update", "self",
		"--respect-policy",
		"--data-dir", quote(m.Data),
		"--target-dir", quote(m.Root),
		"--trigger-file", quote(filepath.Join(m.Data, "update-request.json")),
		"--status-file", quote(filepath.Join(m.Data, "update-status.json")),
		"--json",
	}
	return "[Unit]\nDescription=Fased App private core self-updater\nAfter=network-online.target\nWants=network-online.target\nStartLimitIntervalSec=60\nStartLimitBurst=3\n\n[Service]\nType=oneshot\nTimeoutStartSec=4min\nExecStart=" + strings.Join(execArgs, " ") + "\n"
}

func linuxUpdaterPathUnit(m Manifest) string {
	return "[Unit]\nDescription=Watch Fased App UI update trigger\n\n[Path]\nPathChanged=" + filepath.Join(m.Data, "update-request.json") + "\nTriggerLimitIntervalSec=60s\nTriggerLimitBurst=3\n\n[Install]\nWantedBy=default.target\n"
}

func linuxUpdaterTimerUnit() string {
	return "[Unit]\nDescription=Periodic Fased App Self-Update Check\n\n[Timer]\nOnBootSec=5min\nOnUnitActiveSec=1h\nRandomizedDelaySec=5min\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n"
}

func ensureUserUpdaterUnits(m Manifest) {
	dir, err := userSystemdDir()
	if err != nil || strings.TrimSpace(m.Root) == "" || strings.TrimSpace(m.Data) == "" {
		return
	}
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	units := map[string]string{
		userUpdaterServiceUnit: linuxUpdaterServiceUnit(m),
		userUpdaterPathUnit:    linuxUpdaterPathUnit(m),
		userUpdaterTimerUnit:   linuxUpdaterTimerUnit(),
	}
	for name, body := range units {
		_ = os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)
	}
}

func removeUserUpdaterUnits(ctx context.Context) {
	_, _ = systemctl(ctx, "disable", "--now", userUpdaterPathUnit, userUpdaterTimerUnit)
	dir, err := userSystemdDir()
	if err != nil {
		return
	}
	for _, name := range []string{userUpdaterServiceUnit, userUpdaterPathUnit, userUpdaterTimerUnit} {
		_ = os.Remove(filepath.Join(dir, name))
	}
}

func register(ctx context.Context, m Manifest) error {
	if err := supported(); err != nil {
		return err
	}
	if err := CheckHostRuntime(); err != nil {
		return err
	}
	p, err := properties(ctx, m)
	if err != nil {
		return err
	}
	if p["LoadState"] == "not-found" {
		if _, err = systemctl(ctx, "link", filepath.Join(m.Root, unitName)); err != nil {
			return err
		}
	}
	ensureUserUpdaterUnits(m)
	if _, err = systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	_, _ = systemctl(ctx, "enable", userUpdaterPathUnit, userUpdaterTimerUnit)
	return nil
}
func enable(ctx context.Context, m Manifest) error {
	if _, err := properties(ctx, m); err != nil {
		return err
	}
	_, err := systemctl(ctx, "enable", unitName)
	return err
}
func start(ctx context.Context, m Manifest) error {
	if err := CheckHostRuntime(); err != nil {
		return err
	}
	if _, err := properties(ctx, m); err != nil {
		return err
	}
	if _, err := systemctl(ctx, "start", unitName); err != nil {
		return err
	}
	_, _ = systemctl(ctx, "start", userUpdaterPathUnit, userUpdaterTimerUnit)
	return nil
}
func stop(ctx context.Context, m Manifest) error {
	p, err := properties(ctx, m)
	if err != nil {
		return err
	}
	if p["LoadState"] == "not-found" {
		return nil
	}
	_, err = systemctl(ctx, "stop", unitName)
	return err
}
func status(ctx context.Context, m Manifest) (State, error) {
	p, err := properties(ctx, m)
	if err != nil {
		return State{}, err
	}
	return State{Installed: true, Active: p["ActiveState"] == "active", Autostart: p["UnitFileState"] == "enabled", UpdateBlocked: validateUpdateService(p, m) != nil}, nil
}
func unregister(ctx context.Context, m Manifest) error {
	p, err := properties(ctx, m)
	if err != nil {
		return err
	}
	if p["LoadState"] == "not-found" {
		return nil
	}
	if err = stop(ctx, m); err != nil {
		return err
	}
	// Updater units are shared by name. Only the verified service owner
	// may remove them, after its engine has stopped.
	removeUserUpdaterUnits(ctx)
	if _, err = systemctl(ctx, "disable", unitName); err != nil {
		return err
	}
	_, err = systemctl(ctx, "daemon-reload")
	return err
}
