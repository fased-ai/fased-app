package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/providersecrets"
)

const (
	hardenedDefaultBinary            = "/usr/local/bin/fased-app"
	hardenedDefaultAppDataDir        = "/var/lib/fased-app"
	hardenedDefaultSignerDataDir     = "/var/lib/fased-signer"
	hardenedDefaultSystemdDir        = "/etc/systemd/system"
	hardenedDefaultCredDir           = "/etc/credstore.encrypted"
	hardenedDefaultConfigDir         = "/etc/fased"
	hardenedAppSocket                = "/run/fased-signer/app.sock"
	hardenedOwnerSocket              = "/run/fased-signer/owner.sock"
	hardenedAppUnitName              = "fased-app.service"
	hardenedSignerUnitName           = "fased-signer.service"
	hardenedUpdaterServiceUnit       = "fased-updater.service"
	hardenedUpdaterPathUnit          = "fased-updater.path"
	hardenedUpdaterTimerUnit         = "fased-updater.timer"
	hardenedSignerCredName           = "fased-signer-kek"
	hardenedSignerBootstrapTokenFile = "owner-bootstrap.token"
	hardenedAppBootstrapTokenFile    = "signer-bootstrap.token"
)

type hardenedUnitSpec struct {
	Transport       string
	Listen          string
	AppDataDir      string
	SignerDataDir   string
	PublicOrigin    string
	BinaryPath      string
	CredDir         string
	ProxySecretFile string
}

var randReadProxySecret = rand.Read

var (
	serverSystemctlSystem       = runSystemctlSystem
	serverHardenedProvisionOS   = provisionHardenedLinuxOS
	serverHardenedHealthProbe   = waitForHardenedHealth
	serverHardenedOwnershipFix  = applyHardenedLinuxOwnership
	serverHardenedHealthTimeout = 15 * time.Second
	hardenedServerConfigDir     = hardenedDefaultConfigDir
)

func hardenedConfigPath(absData string) string {
	if runtime.GOOS == "linux" && hardenedServerConfigDir != "" &&
		(os.Geteuid() == 0 || filepath.Clean(absData) == filepath.Clean(hardenedDefaultAppDataDir)) {
		return filepath.Join(hardenedServerConfigDir, serverConfigFile)
	}
	return filepath.Join(absData, serverConfigFile)
}

func writeHardenedFileAtomic(path string, raw []byte, mode os.FileMode, uid, gid int) error {
	dir := filepath.Dir(path)
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("target file must be a regular non-symlink file: %s", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".fased-atomic-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if uid >= 0 && gid >= 0 {
		if err := tmp.Chown(uid, gid); err != nil {
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	keep = true
	return nil
}

func resolveSystemTool(name string) string {
	for _, dir := range []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"} {
		cand := filepath.Join(dir, name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return name
}

func applyHardenedLinuxOwnership(ctx context.Context, cfgPath, companionPath string) error {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return nil
	}
	var targets []string
	if cfgPath != "" && filepath.Clean(filepath.Dir(cfgPath)) != filepath.Clean(hardenedServerConfigDir) {
		targets = append(targets, cfgPath)
	}
	if companionPath != "" {
		targets = append(targets, filepath.Dir(companionPath), companionPath)
	}
	if len(targets) == 0 {
		return nil
	}
	args := append([]string{"-h", "fased-app:fased-app"}, targets...)
	return runRootCmd(ctx, "chown", args...)
}

func runSystemctlSystem(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, resolveSystemTool("systemctl"), args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("systemctl %s: %s: %w", strings.Join(args, " "), msg, err)
		}
		return fmt.Errorf("systemctl %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

func runRootCmd(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, resolveSystemTool(name), args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%s %s: %s: %w", name, strings.Join(args, " "), msg, err)
		}
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

func ensureSystemGroup(ctx context.Context, group string) error {
	if exec.CommandContext(ctx, resolveSystemTool("getent"), "group", group).Run() == nil {
		return nil
	}
	return runRootCmd(ctx, "groupadd", "--system", group)
}

func ensureSystemUser(ctx context.Context, userName, homeDir, primaryGroup, suppGroup string) error {
	if exec.CommandContext(ctx, resolveSystemTool("id"), "-u", userName).Run() == nil {
		return runRootCmd(ctx, "usermod", "--gid", primaryGroup, "--append", "--groups", suppGroup, userName)
	}
	return runRootCmd(ctx, "useradd", "--system", "--home", homeDir, "--shell", "/usr/sbin/nologin", "--gid", primaryGroup, "--groups", suppGroup, userName)
}

func provisionHardenedSealedCred(ctx context.Context, credDir, name string) error {
	dest := filepath.Join(credDir, name)
	if info, err := os.Lstat(dest); err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Mode().Perm()&0077 == 0 {
		return nil
	}
	credsBin := resolveSystemTool("systemd-creds")
	if !filepath.IsAbs(credsBin) {
		if _, err := exec.LookPath(credsBin); err != nil {
			return fmt.Errorf("systemd-creds required for hardened credential provisioning: %w", err)
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	defer clear(key)
	tmp, err := os.CreateTemp(credDir, ".cred-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Chmod(tmpPath, 0600)
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()
	cmd := exec.CommandContext(ctx, credsBin, "encrypt", "--with-key=host", "--name="+name, "-", tmpPath)
	cmd.Stdin = bytes.NewReader(key)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		return fmt.Errorf("systemd-creds encrypt %s: %s: %w", name, strings.TrimSpace(string(out)), runErr)
	}
	if err = os.Chmod(tmpPath, 0400); err != nil {
		return err
	}
	if err = os.Rename(tmpPath, dest); err != nil {
		return err
	}
	tmpPath = ""
	return nil
}

func provisionHardenedLinuxOS(ctx context.Context, spec hardenedUnitSpec) error {
	if runtime.GOOS != "linux" {
		return errors.New("hardened systemd server topology requires Linux")
	}
	if os.Geteuid() != 0 {
		return errors.New("hardened server install requires root privileges (run via sudo or as root)")
	}
	for _, g := range []string{"fased-ipc", "fased-signer", "fased-app"} {
		if err := ensureSystemGroup(ctx, g); err != nil {
			return err
		}
	}
	if err := ensureSystemUser(ctx, "fased-signer", spec.SignerDataDir, "fased-signer", "fased-ipc"); err != nil {
		return err
	}
	if err := ensureSystemUser(ctx, "fased-app", spec.AppDataDir, "fased-app", "fased-ipc"); err != nil {
		return err
	}
	if err := runRootCmd(ctx, "install", "-d", "-m", "0700", "-o", "fased-signer", "-g", "fased-signer", spec.SignerDataDir); err != nil {
		return err
	}
	if err := runRootCmd(ctx, "install", "-d", "-m", "0700", "-o", "fased-app", "-g", "fased-app", spec.AppDataDir); err != nil {
		return err
	}
	if err := runRootCmd(ctx, "install", "-d", "-m", "0750", "-o", "root", "-g", "root", spec.CredDir); err != nil {
		return err
	}
	if err := runRootCmd(ctx, "install", "-d", "-m", "0755", "-o", "root", "-g", "root", hardenedServerConfigDir); err != nil {
		return err
	}
	if err := provisionHardenedSealedCred(ctx, spec.CredDir, hardenedSignerCredName); err != nil {
		return err
	}
	if err := provisionHardenedSealedCred(ctx, spec.CredDir, providersecrets.CredentialName); err != nil {
		return err
	}
	if err := provisionHardenedOwnerBootstrapToken(ctx, spec); err != nil {
		return err
	}
	linkPath := filepath.Join(filepath.Dir(spec.BinaryPath), "fased")
	if _, err := os.Lstat(linkPath); errors.Is(err, os.ErrNotExist) {
		_ = os.Symlink(spec.BinaryPath, linkPath)
	}
	ensureHardenedSwap(ctx)
	return nil
}

func provisionHardenedOwnerBootstrapToken(ctx context.Context, spec hardenedUnitSpec) error {
	_ = ctx
	signerTokPath := filepath.Join(spec.SignerDataDir, hardenedSignerBootstrapTokenFile)
	appTokPath := filepath.Join(spec.AppDataDir, hardenedAppBootstrapTokenFile)

	// Avoid dialing owner.sock from root because SO_PEERCRED requires UID == fased-signer.
	// fased-signer removes owner-bootstrap.token at startup and rejects enrollment whenever owner auth is already configured.
	if sRaw, _, sErr := readRegularNoFollowBounded(signerTokPath, 256); sErr == nil {
		if aRaw, _, aErr := readRegularNoFollowBounded(appTokPath, 256); aErr == nil {
			sTok := strings.TrimSpace(string(sRaw))
			aTok := strings.TrimSpace(string(aRaw))
			if len(sTok) >= 32 && sTok == aTok {
				return nil
			}
		}
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	defer clear(raw)
	tok := fmt.Sprintf("%x\n", raw)

	signerUID, signerGID, err := lookupLinuxUserGroup("fased-signer")
	if err != nil {
		return err
	}
	appUID, appGID, err := lookupLinuxUserGroup("fased-app")
	if err != nil {
		return err
	}
	if err := writeHardenedFileAtomic(signerTokPath, []byte(tok), 0o600, signerUID, signerGID); err != nil {
		return err
	}
	if err := writeHardenedFileAtomic(appTokPath, []byte(tok), 0o600, appUID, appGID); err != nil {
		_ = os.Remove(signerTokPath)
		return err
	}
	return nil
}

// ensureHardenedSwap provisions a best-effort 1 GiB swapfile on small-RAM (<1.5 GiB) Linux VPS hosts.
func ensureHardenedSwap(ctx context.Context) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return
	}
	memRaw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return
	}
	var memKB, swapKB uint64
	for _, line := range strings.Split(string(memRaw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			_, _ = fmt.Sscanf(fields[1], "%d", &memKB)
		case "SwapTotal:":
			_, _ = fmt.Sscanf(fields[1], "%d", &swapKB)
		}
	}
	if memKB == 0 || memKB >= 1536*1024 || swapKB > 0 {
		return
	}
	if _, err := os.Lstat("/swapfile"); err == nil {
		return
	}
	if runRootCmd(ctx, "fallocate", "-l", "1G", "/swapfile") != nil {
		_ = os.Remove("/swapfile")
		return
	}
	if os.Chmod("/swapfile", 0600) != nil ||
		runRootCmd(ctx, "mkswap", "/swapfile") != nil ||
		runRootCmd(ctx, "swapon", "/swapfile") != nil {
		_ = os.Remove("/swapfile")
		return
	}
	if fstab, err := os.ReadFile("/etc/fstab"); err == nil && !strings.Contains(string(fstab), "/swapfile") {
		if f, err := os.OpenFile("/etc/fstab", os.O_WRONLY|os.O_APPEND, 0644); err == nil {
			_, _ = f.WriteString("/swapfile none swap sw 0 0\n")
			_ = f.Close()
		}
	}
}

func buildHardenedSignerUnit(spec hardenedUnitSpec) string {
	execArgs := []string{
		spec.BinaryPath,
		"signer-daemon",
		"--data-dir", spec.SignerDataDir,
		"--socket", hardenedAppSocket,
		"--socket-mode", "0660",
		"--socket-group", "fased-ipc",
		"--allowed-app-user", "fased-app",
		"--owner-socket", hardenedOwnerSocket,
		"--owner-bootstrap-token-file", filepath.Join(spec.SignerDataDir, hardenedSignerBootstrapTokenFile),
		"--require-os-kek",
		"--require-owner-auth",
	}
	credPath := filepath.Join(spec.CredDir, hardenedSignerCredName)
	return fmt.Sprintf(`[Unit]
Description=Fased Custody Signer Daemon (Isolated Private Key & Policy Authority)
After=network-online.target
Wants=network-online.target

[Service]
Type=notify
NotifyAccess=main
User=fased-signer
Group=fased-signer
SupplementaryGroups=fased-ipc
UMask=0077
RuntimeDirectory=fased-signer
RuntimeDirectoryMode=0750
StateDirectory=fased-signer
StateDirectoryMode=0700
LoadCredentialEncrypted=%s:%s
ExecStart=%s
Restart=on-failure
RestartSec=3

NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
DevicePolicy=closed
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
ProtectProc=invisible
ProcSubset=pid
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
RemoveIPC=yes
KeyringMode=private
LimitCORE=0
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@privileged @resources @obsolete @debug @mount @reboot @swap @cpu-emulation @raw-io
SystemCallFilter=chown fchown fchownat lchown
CapabilityBoundingSet=
AmbientCapabilities=
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
IPAddressDeny=10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 169.254.0.0/16 100.64.0.0/10 127.0.0.0/8 ::1/128 fc00::/7 fe80::/10
IPAddressAllow=127.0.0.53/32 127.0.0.54/32
ReadWritePaths=%s /run/fased-signer

[Install]
WantedBy=multi-user.target
`, hardenedSignerCredName, credPath, quoteSystemdArgs(execArgs), spec.SignerDataDir)
}

func buildHardenedAppUnit(spec hardenedUnitSpec) string {
	execArgs := []string{
		spec.BinaryPath,
		"serve",
		"--data-dir", spec.AppDataDir,
		"--listen", spec.Listen,
		"--instance-location", "remote",
		"--remote-transport", spec.Transport,
	}
	if spec.PublicOrigin != "" {
		execArgs = append(execArgs, "--public-origin", spec.PublicOrigin)
	}
	if spec.ProxySecretFile != "" {
		execArgs = append(execArgs, "--proxy-secret-file", spec.ProxySecretFile)
	}
	execArgs = append(execArgs, "--require-password", "--custody-socket", hardenedAppSocket, "--custody-bootstrap-token-file", filepath.Join(spec.AppDataDir, hardenedAppBootstrapTokenFile))
	credPath := filepath.Join(spec.CredDir, providersecrets.CredentialName)
	return fmt.Sprintf(`[Unit]
Description=Fased Unified Trading OS Core Application (No Signer Key Access)
After=network-online.target fased-signer.service
Requires=fased-signer.service

[Service]
Type=simple
User=fased-app
Group=fased-app
SupplementaryGroups=fased-ipc
UMask=0077
StateDirectory=fased-app
StateDirectoryMode=0700
LoadCredentialEncrypted=%s:%s
EnvironmentFile=-/etc/fased/app.env
ExecStart=%s
Restart=on-failure
RestartSec=3

NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
DevicePolicy=closed
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
ProtectProc=invisible
# Keep /proc/net/tcp readable for loopback peer-UID auth checks; fased-signer.service retains ProcSubset=pid.
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
RemoveIPC=yes
KeyringMode=private
LimitCORE=0
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@privileged @resources @obsolete @debug @mount @reboot @swap @cpu-emulation @raw-io
CapabilityBoundingSet=
AmbientCapabilities=
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
ReadWritePaths=%s

[Install]
WantedBy=multi-user.target
`, providersecrets.CredentialName, credPath, quoteSystemdArgs(execArgs), spec.AppDataDir)
}

func buildHardenedUpdaterServiceUnit(spec hardenedUnitSpec) string {
	triggerPath := filepath.Join(spec.AppDataDir, "update-request.json")
	statusPath := filepath.Join(spec.AppDataDir, "update-status.json")
	binDir := filepath.Dir(spec.BinaryPath)
	execArgs := []string{
		spec.BinaryPath,
		"update", "self",
		"--respect-policy",
		"--data-dir", spec.AppDataDir,
		"--target-dir", binDir,
		"--trigger-file", triggerPath,
		"--status-file", statusPath,
		"--json",
	}
	return fmt.Sprintf(`[Unit]
Description=Fased Unified Trading OS Self-Updater
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=60
StartLimitBurst=3

[Service]
Type=oneshot
TimeoutStartSec=4min
UMask=0022
ExecStart=%s

NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
LimitCORE=0
SystemCallArchitectures=native
CapabilityBoundingSet=CAP_DAC_OVERRIDE CAP_FOWNER CAP_CHOWN
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
ReadWritePaths=%s
`, quoteSystemdArgs(execArgs), quoteSystemdArgs([]string{binDir, spec.AppDataDir}))
}

func buildHardenedUpdaterPathUnit(spec hardenedUnitSpec) string {
	triggerPath := filepath.Join(spec.AppDataDir, "update-request.json")
	return fmt.Sprintf(`[Unit]
Description=Watch Fased UI Update Trigger

[Path]
PathChanged=%s
TriggerLimitIntervalSec=60s
TriggerLimitBurst=3

[Install]
WantedBy=multi-user.target
`, triggerPath)
}

func buildHardenedUpdaterTimerUnit() string {
	return `[Unit]
Description=Periodic Fased Self-Update Check

[Timer]
OnBootSec=5min
OnUnitActiveSec=1h
RandomizedDelaySec=5min
Persistent=true

[Install]
WantedBy=timers.target
`
}

func ensureHardenedUpdaterUnits(ctx context.Context, cfg serverConfig) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || !cfg.Hardened {
		return
	}
	serviceDir := "/etc/systemd/system"
	if strings.TrimSpace(cfg.UnitPath) != "" {
		serviceDir = filepath.Dir(cfg.UnitPath)
	}
	appData := strings.TrimSpace(cfg.DataDir)
	if appData == "" {
		appData = hardenedDefaultAppDataDir
	}
	binPath := strings.TrimSpace(cfg.BinaryPath)
	if binPath == "" {
		binPath = "/usr/local/bin/fased-app"
	}
	unitSpec := hardenedUnitSpec{
		Transport:     cfg.Transport,
		Listen:        cfg.Listen,
		AppDataDir:    appData,
		SignerDataDir: cfg.SignerDataDir,
		PublicOrigin:  cfg.PublicOrigin,
		BinaryPath:    binPath,
		CredDir:       cfg.CredDir,
	}
	units := []struct {
		name string
		body string
	}{
		{hardenedUpdaterServiceUnit, buildHardenedUpdaterServiceUnit(unitSpec)},
		{hardenedUpdaterPathUnit, buildHardenedUpdaterPathUnit(unitSpec)},
		{hardenedUpdaterTimerUnit, buildHardenedUpdaterTimerUnit()},
	}
	changed := false
	for _, u := range units {
		p := filepath.Join(serviceDir, u.name)
		if cur, err := os.ReadFile(p); err == nil && string(cur) == u.body {
			continue
		}
		if err := os.WriteFile(p, []byte(u.body), 0644); err == nil {
			changed = true
		}
	}
	if changed {
		_ = serverSystemctlSystem(ctx, "daemon-reload")
		_ = serverSystemctlSystem(ctx, "enable", "--now", hardenedUpdaterPathUnit, hardenedUpdaterTimerUnit)
	}
}

func buildHardenedServerInitPlan(transport, domain, listen, appDataDir, signerDataDir, binPath, credDir, manager string) (serverInitPlan, error) {
	if manager != "systemd" {
		return serverInitPlan{}, errors.New("--hardened is supported only with systemd on Linux")
	}
	basePlan, err := buildServerInitPlanForManager(transport, domain, listen, appDataDir, binPath, "systemd")
	if err != nil {
		return serverInitPlan{}, err
	}
	absSigner, err := filepath.Abs(signerDataDir)
	if err != nil {
		return serverInitPlan{}, err
	}
	if strings.ContainsAny(absSigner, "\r\n\t\"'") {
		return serverInitPlan{}, errors.New("invalid signer-data-dir path")
	}
	absCred, err := filepath.Abs(credDir)
	if err != nil {
		return serverInitPlan{}, err
	}
	if strings.ContainsAny(absCred, "\r\n\t\"'") {
		return serverInitPlan{}, errors.New("invalid cred-dir path")
	}
	if binPath == "" {
		binPath = hardenedDefaultBinary
	}
	spec := hardenedUnitSpec{
		Transport:       basePlan.Transport,
		Listen:          basePlan.Listen,
		AppDataDir:      basePlan.DataDir,
		SignerDataDir:   absSigner,
		PublicOrigin:    basePlan.PublicOrigin,
		BinaryPath:      binPath,
		CredDir:         absCred,
		ProxySecretFile: basePlan.ProxySecretFile,
	}
	basePlan.Hardened = true
	basePlan.ServiceFile = hardenedAppUnitName
	basePlan.SignerServiceFile = hardenedSignerUnitName
	basePlan.SignerDataDir = absSigner
	basePlan.SocketPath = hardenedAppSocket
	basePlan.SignerServiceUnit = buildHardenedSignerUnit(spec)
	basePlan.ServiceUnit = buildHardenedAppUnit(spec)
	if basePlan.Transport == "ssh" {
		basePlan.Commands = []string{"On the VPS, run in a private terminal: " + installationCommand("sudo", binPath, "pair", "--data-dir", basePlan.DataDir),
			"On your computer, verify the login and server address, then leave this tunnel open:",
			sshTunnelCommand("http://" + basePlan.Listen),
			"Open the one-time link there and confirm your Owner Password. Bookmark only http://" + basePlan.Listen + "/"}
	}
	if basePlan.Transport == "domain" && basePlan.PublicOrigin != "" {
		companionTarget := filepath.Join(basePlan.DataDir, "server", "Caddyfile")
		basePlan.Commands = []string{
			fmt.Sprintf("sudo install -m 0640 -o root -g caddy %s /etc/caddy/Caddyfile", companionTarget),
			"sudo systemctl reload caddy",
			fmt.Sprintf("sudo -u fased-app HOME=%s %s pair --data-dir %s", basePlan.DataDir, binPath, basePlan.DataDir),
		}
	}
	if basePlan.Transport == "cloudflare" && basePlan.PublicOrigin != "" {
		companionTarget := filepath.Join(basePlan.DataDir, "server", "cloudflared.yml")
		basePlan.Commands = []string{
			"cloudflared tunnel create fased",
			fmt.Sprintf("cloudflared tunnel route dns fased %s", strings.TrimPrefix(basePlan.PublicOrigin, "https://")),
			fmt.Sprintf("cloudflared tunnel --config %s run fased", companionTarget),
			fmt.Sprintf("sudo -u fased-app HOME=%s %s pair --data-dir %s", basePlan.DataDir, binPath, basePlan.DataDir),
		}
	}
	return basePlan, nil
}

func waitForHardenedHealth(ctx context.Context, listen string, timeout time.Duration) error {
	normListen, _, err := validateLoopbackListen(listen)
	if err != nil {
		return err
	}
	deadline, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := &http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	healthURL := "http://" + normListen + "/api/v1/health"
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		req, err := http.NewRequestWithContext(deadline, http.MethodGet, healthURL, nil)
		if err == nil {
			resp, dErr := client.Do(req)
			if dErr == nil {
				raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
				_ = resp.Body.Close()
				var health core.Health
				if resp.StatusCode == http.StatusOK && readErr == nil && json.Unmarshal(raw, &health) == nil &&
					health.Status == "ok" && health.Version != "" && health.InstanceID != "" {
					return nil
				}
			}
		}
		select {
		case <-deadline.Done():
			return fmt.Errorf("hardened server health check at %s timed out after %s", healthURL, timeout)
		case <-ticker.C:
		}
	}
}

func probeHardenedHealth(ctx context.Context, listen string) bool {
	normListen, _, err := validateLoopbackListen(listen)
	if err != nil {
		return false
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 2 * time.Second}
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, "http://"+normListen+"/api/v1/health", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func controlHardenedServerService(ctx context.Context, action string) error {
	switch action {
	case "start":
		if err := serverSystemctlSystem(ctx, "start", hardenedSignerUnitName); err != nil {
			return err
		}
		return serverSystemctlSystem(ctx, "start", hardenedAppUnitName)
	case "stop":
		errApp := serverSystemctlSystem(ctx, "stop", hardenedAppUnitName)
		errSig := serverSystemctlSystem(ctx, "stop", hardenedSignerUnitName)
		return errors.Join(errApp, errSig)
	case "restart":
		if err := serverSystemctlSystem(ctx, "restart", hardenedSignerUnitName); err != nil {
			return err
		}
		return serverSystemctlSystem(ctx, "restart", hardenedAppUnitName)
	default:
		return fmt.Errorf("unsupported hardened service action %q", action)
	}
}

func readFileIfExists(path string) ([]byte, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

func restoreOrRemoveFile(path string, content []byte, existed bool, mode os.FileMode) error {
	if !existed {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeHardenedFileAtomic(path, content, mode, -1, -1)
}

func installHardenedServer(
	manager, chosenTransport, domain, listen, dataDir, signerDataDir, prefix, serviceDir, credDir, explicitBin string,
	shouldStart, noQR, jsonOut bool,
	out io.Writer,
) error {
	if manager != "systemd" {
		return errors.New("--hardened requires --service-manager=systemd on Linux")
	}
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	absSignerData, err := filepath.Abs(signerDataDir)
	if err != nil {
		return err
	}
	absServiceDir, err := filepath.Abs(serviceDir)
	if err != nil {
		return err
	}
	absCredDir, err := filepath.Abs(credDir)
	if err != nil {
		return err
	}
	resolvedBin := strings.TrimSpace(explicitBin)
	installBinary := resolvedBin == ""
	if installBinary {
		absPrefix, pErr := filepath.Abs(prefix)
		if pErr != nil {
			return pErr
		}
		resolvedBin = filepath.Join(absPrefix, serverBinaryName(runtime.GOOS))
	}

	plan, err := buildHardenedServerInitPlan(chosenTransport, domain, listen, absData, absSignerData, resolvedBin, absCredDir, manager)
	if err != nil {
		return err
	}

	signerUnitPath := filepath.Join(absServiceDir, hardenedSignerUnitName)
	appUnitPath := filepath.Join(absServiceDir, hardenedAppUnitName)
	updaterSvcPath := filepath.Join(absServiceDir, hardenedUpdaterServiceUnit)
	updaterPathUnitPath := filepath.Join(absServiceDir, hardenedUpdaterPathUnit)
	updaterTimerPath := filepath.Join(absServiceDir, hardenedUpdaterTimerUnit)
	cfgPath := hardenedConfigPath(absData)
	legacyCfgPath := filepath.Join(absData, serverConfigFile)

	unitSpec := hardenedUnitSpec{
		Transport:       plan.Transport,
		Listen:          plan.Listen,
		AppDataDir:      absData,
		SignerDataDir:   absSignerData,
		PublicOrigin:    plan.PublicOrigin,
		BinaryPath:      resolvedBin,
		CredDir:         absCredDir,
		ProxySecretFile: plan.ProxySecretFile,
	}

	// Keep the app, signer and all updater definitions in one rollback set.
	units := []struct {
		path, body string
		prior      []byte
		existed    bool
	}{
		{path: signerUnitPath, body: plan.SignerServiceUnit},
		{path: appUnitPath, body: plan.ServiceUnit},
		{path: updaterSvcPath, body: buildHardenedUpdaterServiceUnit(unitSpec)},
		{path: updaterPathUnitPath, body: buildHardenedUpdaterPathUnit(unitSpec)},
		{path: updaterTimerPath, body: buildHardenedUpdaterTimerUnit()},
	}
	isUpgrade := false
	for i := range units {
		u := &units[i]
		u.prior, u.existed, err = readFileIfExists(u.path)
		if err != nil {
			return err
		}
		isUpgrade = isUpgrade || u.existed
	}
	prevCfg, hadCfg, err := readFileIfExists(cfgPath)
	if err != nil {
		return err
	}
	// The updater owns .prev. Installer recovery must not overwrite it.
	var prevBinBackup string
	if installBinary {
		if _, statErr := os.Stat(resolvedBin); statErr == nil {
			prevBinBackup, err = saveHardenedBinary(resolvedBin)
			if err != nil {
				return err
			}
			isUpgrade = true
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
	}

	rollbackUpgrade := func(cause error) error {
		if !isUpgrade {
			return cause
		}
		var rbErrs []error
		rbCtx, rbCancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer rbCancel()
		if shouldStart {
			if sErr := controlHardenedServerService(rbCtx, "stop"); sErr != nil {
				rbErrs = append(rbErrs, sErr)
			}
		}
		if prevBinBackup != "" {
			if rErr := os.Rename(prevBinBackup, resolvedBin); rErr != nil {
				rbErrs = append(rbErrs, fmt.Errorf("restore binary (saved at %s): %w", prevBinBackup, rErr))
			}
		}
		for _, u := range units {
			if rErr := restoreOrRemoveFile(u.path, u.prior, u.existed, 0644); rErr != nil {
				rbErrs = append(rbErrs, rErr)
			}
		}
		cfgMode := os.FileMode(0600)
		if cfgPath != legacyCfgPath {
			cfgMode = 0644
		}
		if rErr := restoreOrRemoveFile(cfgPath, prevCfg, hadCfg, cfgMode); rErr != nil {
			rbErrs = append(rbErrs, rErr)
		} else if hadCfg {
			if oErr := serverHardenedOwnershipFix(rbCtx, cfgPath, ""); oErr != nil {
				rbErrs = append(rbErrs, oErr)
			}
		}
		if shouldStart && len(rbErrs) == 0 {
			if dErr := serverSystemctlSystem(rbCtx, "daemon-reload"); dErr != nil {
				rbErrs = append(rbErrs, dErr)
			} else if cErr := controlHardenedServerService(rbCtx, "start"); cErr != nil {
				rbErrs = append(rbErrs, cErr)
			} else {
				var prior serverConfig
				if !hadCfg || json.Unmarshal(prevCfg, &prior) != nil || prior.Listen == "" {
					rbErrs = append(rbErrs, errors.New("cannot verify restored server without prior listener"))
				} else if probeErr := serverHardenedHealthProbe(rbCtx, prior.Listen, serverHardenedHealthTimeout); probeErr != nil {
					rbErrs = append(rbErrs, fmt.Errorf("restored server health: %w", probeErr))
				}
			}
		}
		if len(rbErrs) > 0 {
			return fmt.Errorf("hardened upgrade failed (%w) and rollback encountered errors: %v", cause, errors.Join(rbErrs...))
		}
		return fmt.Errorf("hardened upgrade rolled back: %w", cause)
	}

	if installBinary {
		installedPath, iErr := serverBinaryInstaller(resolvedBin)
		if iErr != nil {
			return rollbackUpgrade(iErr)
		}
		if chErr := os.Chmod(installedPath, 0755); chErr != nil {
			return rollbackUpgrade(chErr)
		}
		resolvedBin = installedPath
	}

	osCtx, osCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer osCancel()
	if err = serverHardenedProvisionOS(osCtx, hardenedUnitSpec{
		Transport:     plan.Transport,
		Listen:        plan.Listen,
		AppDataDir:    absData,
		SignerDataDir: absSignerData,
		PublicOrigin:  plan.PublicOrigin,
		BinaryPath:    resolvedBin,
		CredDir:       absCredDir,
	}); err != nil {
		return rollbackUpgrade(err)
	}

	if err = os.MkdirAll(absServiceDir, 0755); err != nil {
		return rollbackUpgrade(err)
	}
	if err = ensureHardenedPrivateDir(absData); err != nil {
		return rollbackUpgrade(err)
	}
	if transportUsesReverseProxy(plan.Transport) && plan.ProxySecretFile != "" {
		appUID, appGID := -1, -1
		if runtime.GOOS == "linux" && os.Geteuid() == 0 {
			if u, g, lErr := lookupLinuxUserGroup("fased-app"); lErr == nil {
				appUID, appGID = u, g
			}
		}
		secret, sErr := ensureServerProxySecretFile(plan.ProxySecretFile, appUID, appGID)
		if sErr != nil {
			return rollbackUpgrade(sErr)
		}
		plan.CompanionBody = strings.ReplaceAll(plan.CompanionBody, proxySecretPlaceholder, secret)
	}
	for _, u := range units {
		if err = writeHardenedFileAtomic(u.path, []byte(u.body), 0644, -1, -1); err != nil {
			return rollbackUpgrade(err)
		}
	}

	companionPath := ""
	if plan.CompanionFile != "" && plan.CompanionBody != "" {
		serverSubdir := filepath.Join(absData, "server")
		if err = ensureHardenedPrivateDir(serverSubdir); err != nil {
			return rollbackUpgrade(err)
		}
		companionPath = filepath.Join(serverSubdir, plan.CompanionFile)
		if err = os.WriteFile(companionPath, []byte(plan.CompanionBody), 0600); err != nil {
			return rollbackUpgrade(err)
		}
	}

	cfg := serverConfig{
		Version:         1,
		Hardened:        true,
		ServiceManager:  manager,
		Transport:       plan.Transport,
		Listen:          plan.Listen,
		PublicOrigin:    plan.PublicOrigin,
		DataDir:         absData,
		SignerDataDir:   absSignerData,
		BinaryPath:      resolvedBin,
		UnitPath:        appUnitPath,
		SignerUnitPath:  signerUnitPath,
		SocketPath:      hardenedAppSocket,
		CredDir:         absCredDir,
		CompanionPath:   companionPath,
		ProxySecretFile: plan.ProxySecretFile,
	}
	if cfgPath != legacyCfgPath {
		if err = os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
			return rollbackUpgrade(err)
		}
		rawCfg, jErr := json.MarshalIndent(cfg, "", "  ")
		if jErr != nil {
			return rollbackUpgrade(jErr)
		}
		rawCfg = append(rawCfg, '\n')
		if err = writeHardenedFileAtomic(cfgPath, rawCfg, 0o644, 0, 0); err != nil {
			return rollbackUpgrade(err)
		}
		if err = serverHardenedOwnershipFix(osCtx, cfgPath, companionPath); err != nil {
			return rollbackUpgrade(err)
		}
	} else {
		if err = writeHardenedPrivateJSON(cfgPath, cfg); err != nil {
			return rollbackUpgrade(err)
		}
		if err = serverHardenedOwnershipFix(osCtx, cfgPath, companionPath); err != nil {
			return rollbackUpgrade(err)
		}
	}

	started := false
	if shouldStart {
		// First boot may initialize a new database and protected signer. Reserve
		// separate time for systemd setup and enabling updater triggers.
		const installHealthTimeout = time.Minute
		sCtx, sCancel := context.WithTimeout(context.Background(), installHealthTimeout+35*time.Second)
		defer sCancel()
		if err = serverSystemctlSystem(sCtx, "daemon-reload"); err != nil {
			return rollbackUpgrade(err)
		}
		if isUpgrade {
			if err = serverSystemctlSystem(sCtx, "enable", hardenedSignerUnitName); err != nil {
				return rollbackUpgrade(err)
			}
			if err = serverSystemctlSystem(sCtx, "enable", hardenedAppUnitName); err != nil {
				return rollbackUpgrade(err)
			}
			if err = controlHardenedServerService(sCtx, "restart"); err != nil {
				return rollbackUpgrade(err)
			}
		} else {
			if err = serverSystemctlSystem(sCtx, "enable", "--now", hardenedSignerUnitName); err != nil {
				return rollbackUpgrade(err)
			}
			if err = serverSystemctlSystem(sCtx, "enable", "--now", hardenedAppUnitName); err != nil {
				return rollbackUpgrade(err)
			}
		}
		if err = serverHardenedHealthProbe(sCtx, plan.Listen, installHealthTimeout); err != nil {
			return rollbackUpgrade(err)
		}
		if err = serverSystemctlSystem(sCtx, "enable", "--now", hardenedUpdaterPathUnit); err != nil {
			return rollbackUpgrade(err)
		}
		if err = serverSystemctlSystem(sCtx, "enable", "--now", hardenedUpdaterTimerUnit); err != nil {
			return rollbackUpgrade(err)
		}
		started = true
	}

	if cfgPath != legacyCfgPath {
		_ = os.Remove(legacyCfgPath)
	}
	if prevBinBackup != "" {
		_ = os.Remove(prevBinBackup)
	}
	_ = noQR

	if jsonOut {
		payload := map[string]any{
			"installed":      true,
			"hardened":       true,
			"started":        started,
			"serviceManager": manager,
			"transport":      cfg.Transport,
			"listen":         cfg.Listen,
			"dataDir":        cfg.DataDir,
			"signerDataDir":  cfg.SignerDataDir,
			"binaryPath":     cfg.BinaryPath,
			"unitPath":       cfg.UnitPath,
			"signerUnitPath": cfg.SignerUnitPath,
			"socketPath":     cfg.SocketPath,
			"credDir":        cfg.CredDir,
			"publicOrigin":   cfg.PublicOrigin,
			"commands":       plan.Commands,
		}
		if cfg.CompanionPath != "" {
			payload["companionPath"] = cfg.CompanionPath
		}
		if cfg.ProxySecretFile != "" {
			payload["proxySecretFile"] = cfg.ProxySecretFile
		}
		return json.NewEncoder(out).Encode(payload)
	}

	fmt.Fprintf(out, "Installed hardened %s + %s (%s on %s)\n", hardenedSignerUnitName, hardenedAppUnitName, cfg.Transport, cfg.Listen)
	if cfg.PublicOrigin != "" {
		fmt.Fprintf(out, "Origin:  %s\n", cfg.PublicOrigin)
	}
	if cfg.CompanionPath != "" {
		fmt.Fprintf(out, "Config:  %s\n", cfg.CompanionPath)
	}
	fmt.Fprintln(out, "\nNext:")
	for _, cmd := range plan.Commands {
		fmt.Fprintf(out, "  %s\n", cmd)
	}
	return nil
}

func uninstallHardenedServer(ctx context.Context, cfg *serverConfig, absData, absSignerData, appUnitPath, signerUnitPath, credDir string, purge bool, jsonOut bool, out io.Writer) error {
	_ = serverSystemctlSystem(ctx, "disable", "--now", hardenedUpdaterPathUnit)
	_ = serverSystemctlSystem(ctx, "disable", "--now", hardenedUpdaterTimerUnit)
	_ = serverSystemctlSystem(ctx, "disable", "--now", hardenedAppUnitName)
	_ = serverSystemctlSystem(ctx, "disable", "--now", hardenedSignerUnitName)
	_ = serverSystemctlSystem(ctx, "daemon-reload")

	serviceDir := filepath.Dir(appUnitPath)
	for _, u := range []string{hardenedUpdaterServiceUnit, hardenedUpdaterPathUnit, hardenedUpdaterTimerUnit} {
		_ = os.Remove(filepath.Join(serviceDir, u))
	}

	removedApp, removedSigner := false, false
	for _, item := range []struct {
		path string
		flag *bool
	}{
		{appUnitPath, &removedApp},
		{signerUnitPath, &removedSigner},
	} {
		clean := filepath.Clean(item.path)
		if fi, err := os.Lstat(clean); err == nil && fi.Mode()&os.ModeSymlink == 0 {
			if rmErr := os.Remove(clean); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return rmErr
			}
			*item.flag = true
		}
	}

	_ = os.RemoveAll(filepath.Join(absData, "server"))
	_ = os.Remove(filepath.Join(absData, serverConfigFile))
	if cfgPath := hardenedConfigPath(absData); cfgPath != filepath.Join(absData, serverConfigFile) {
		_ = os.Remove(cfgPath)
	}

	purged := false
	if purge {
		for _, target := range []string{absData, absSignerData} {
			clean := filepath.Clean(target)
			if len(clean) >= 5 && clean != string(filepath.Separator) {
				if err := os.RemoveAll(clean); err != nil {
					return err
				}
			}
		}
		for _, credName := range []string{hardenedSignerCredName, providersecrets.CredentialName} {
			_ = os.Remove(filepath.Join(credDir, credName))
		}
		if cfg != nil && cfg.BinaryPath != "" {
			cleanupPurgedServerArtifacts(cfg.BinaryPath)
		}
		if runtime.GOOS == "linux" && os.Geteuid() == 0 {
			if tsBin, tsErr := exec.LookPath("tailscale"); tsErr == nil {
				_ = exec.CommandContext(ctx, tsBin, "serve", "--https=443", "off").Run()
			}
			_ = resetHardenedFirewallAndSSH(ctx)
			for _, etcFile := range []string{
				filepath.Join(hardenedServerConfigDir, serverConfigFile),
				filepath.Join(hardenedServerConfigDir, "app.env"),
				filepath.Join(hardenedServerConfigDir, serverProxySecretFile),
				hardenedFasedNftablesPath,
				hardenedNftablesBackupPath,
			} {
				_ = os.Remove(etcFile)
			}
			_ = os.Remove(hardenedServerConfigDir)
			_ = os.Remove(hardenedInstallLogPath)
			binPath := hardenedDefaultBinary
			if cfg != nil && strings.TrimSpace(cfg.BinaryPath) != "" {
				binPath = cfg.BinaryPath
			}
			cleanBin := filepath.Clean(binPath)
			if cleanBin == hardenedDefaultBinary || strings.HasPrefix(cleanBin, "/usr/local/bin/") {
				fasedLink := filepath.Join(filepath.Dir(cleanBin), "fased")
				if fi, lErr := os.Lstat(fasedLink); lErr == nil && fi.Mode()&os.ModeSymlink != 0 {
					if target, rErr := os.Readlink(fasedLink); rErr == nil {
						if !filepath.IsAbs(target) {
							target = filepath.Join(filepath.Dir(fasedLink), target)
						}
						if filepath.Clean(target) == cleanBin {
							_ = os.Remove(fasedLink)
						}
					}
				}
				_ = os.Remove(cleanBin)
			}
			_ = serverSystemctlSystem(ctx, "daemon-reload")
		}
		purged = true
	}

	if jsonOut {
		return json.NewEncoder(out).Encode(map[string]any{
			"uninstalled":       true,
			"hardened":          true,
			"unitRemoved":       removedApp,
			"signerUnitRemoved": removedSigner,
			"purged":            purged,
			"dataDir":           absData,
			"signerDataDir":     absSignerData,
		})
	}
	if purged {
		fmt.Fprintf(out, "Uninstalled hardened Fased server and purged %s and %s\n", absData, absSignerData)
	} else {
		fmt.Fprintf(out, "Uninstalled hardened Fased server units. State preserved at %s and %s\n", absData, absSignerData)
	}
	return nil
}

func saveHardenedBinary(path string) (string, error) {
	src, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer src.Close()
	f, err := os.CreateTemp(filepath.Dir(path), ".fased-rollback-*")
	if err != nil {
		return "", err
	}
	if _, err = io.Copy(f, src); err == nil {
		err = f.Chmod(0755)
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// ensureHardenedPrivateDir checks private directory invariants without requiring root to own service-user state.
func ensureHardenedPrivateDir(dir string) error {
	return ensureHardenedPrivateDirMode(dir, runtime.GOOS == "linux" && os.Geteuid() == 0)
}

func ensureHardenedPrivateDirMode(dir string, asRoot bool) error {
	if !asRoot {
		return core.EnsurePrivateDirectory(dir)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("private state directory must be a non-symlink directory: %s", dir)
	}
	if info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("private state permissions are too broad: %s", dir)
	}
	return nil
}

// writeHardenedPrivateJSON atomically writes 0600 JSON config when root provisions state owned by fased-app.
func writeHardenedPrivateJSON(path string, value any) error {
	return writeHardenedPrivateJSONMode(path, value, runtime.GOOS == "linux" && os.Geteuid() == 0)
}

func writeHardenedPrivateJSONMode(path string, value any, asRoot bool) error {
	if !asRoot {
		return core.WritePrivateJSON(path, value)
	}
	dir := filepath.Dir(path)
	if err := ensureHardenedPrivateDirMode(dir, true); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("private state file must be a regular non-symlink file: %s", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, ".fased-cfg-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Chmod(0600); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	keep = true
	return nil
}
