package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/connection"
	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/tailnet"
)

type serverInitPlan struct {
	Hardened          bool              `json:"hardened,omitempty"`
	ServiceManager    string            `json:"serviceManager,omitempty"`
	ServiceFile       string            `json:"serviceFile,omitempty"`
	SignerServiceFile string            `json:"signerServiceFile,omitempty"`
	Transport         string            `json:"transport"`
	Listen            string            `json:"listen"`
	DataDir           string            `json:"dataDir"`
	SignerDataDir     string            `json:"signerDataDir,omitempty"`
	SocketPath        string            `json:"socketPath,omitempty"`
	PublicOrigin      string            `json:"publicOrigin,omitempty"`
	ServiceUnit       string            `json:"serviceUnit"`
	SignerServiceUnit string            `json:"signerServiceUnit,omitempty"`
	CompanionFile     string            `json:"companionFile,omitempty"`
	CompanionBody     string            `json:"companionBody,omitempty"`
	ProxySecretFile   string            `json:"proxySecretFile,omitempty"`
	Commands          []string          `json:"commands"`
	WrittenFiles      map[string]string `json:"writtenFiles,omitempty"`
}

type serverConfig struct {
	Version         int    `json:"version"`
	Hardened        bool   `json:"hardened,omitempty"`
	ServiceManager  string `json:"serviceManager,omitempty"`
	Transport       string `json:"transport"`
	Listen          string `json:"listen"`
	PublicOrigin    string `json:"publicOrigin,omitempty"`
	DataDir         string `json:"dataDir"`
	SignerDataDir   string `json:"signerDataDir,omitempty"`
	BinaryPath      string `json:"binaryPath"`
	UnitPath        string `json:"unitPath"`
	SignerUnitPath  string `json:"signerUnitPath,omitempty"`
	SocketPath      string `json:"socketPath,omitempty"`
	CredDir         string `json:"credDir,omitempty"`
	CompanionPath   string `json:"companionPath,omitempty"`
	ProxySecretFile string `json:"proxySecretFile,omitempty"`
}

const (
	serverConfigFile       = "server-config.json"
	serverProxySecretFile  = "proxy-secret"
	proxySecretPlaceholder = "<FASED_PROXY_SECRET>"
)

func transportUsesReverseProxy(transport string) bool {
	return transport == "domain" || transport == "cloudflare"
}

func ensureServerProxySecretFile(path string, uid, gid int) (string, error) {
	if existing, err := loadProxySharedSecretFile(path); err == nil && len(existing) >= 16 {
		return existing, nil
	}
	raw := make([]byte, 32)
	if _, err := randReadProxySecret(raw); err != nil {
		return "", err
	}
	defer clear(raw)
	secret := fmt.Sprintf("%x", raw)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := writeHardenedFileAtomic(path, []byte(secret+"\n"), 0o600, uid, gid); err != nil {
		return "", err
	}
	return secret, nil
}

var (
	serverSystemctl           = runSystemctlUser
	serverBinaryInstaller     = installServerBinary
	serverCredentialProvision = provisionServerUserCredential
	serverReadyTimeout        = 6 * time.Second
)

func runSystemctlUser(ctx context.Context, args ...string) error {
	full := append([]string{"--user"}, args...)
	cmd := exec.CommandContext(ctx, "systemctl", full...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("systemctl --user %s: %s: %w", strings.Join(args, " "), msg, err)
		}
		return fmt.Errorf("systemctl --user %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

func defaultUserSystemdDir() (string, error) {
	return defaultServerServiceDirForOS("linux")
}

func defaultServerPrefix() (string, error) {
	return defaultServerPrefixForOS(runtime.GOOS)
}

func installServerBinary(targetPath string) (string, error) {
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return "", err
	}
	exePath, exeErr := os.Executable()
	if exeErr == nil && exePath != "" {
		if targetStat, tErr := os.Stat(absTarget); tErr == nil {
			normTarget := filepath.ToSlash(absTarget)
			if exeStat, eErr := os.Stat(exePath); eErr == nil && os.SameFile(targetStat, exeStat) &&
				!strings.HasPrefix(normTarget, "/tmp/") && !strings.Contains(normTarget, "/.cache/fased-install/") {
				return absTarget, nil
			}
		}
	}
	if err = os.MkdirAll(filepath.Dir(absTarget), 0700); err != nil {
		return "", err
	}
	var src *os.File
	if runtime.GOOS == "linux" {
		src, err = os.Open("/proc/self/exe")
	} else {
		err = os.ErrNotExist
	}
	if err != nil {
		if exePath == "" {
			return "", err
		}
		src, err = os.Open(exePath)
		if err != nil {
			return "", err
		}
	}
	defer src.Close()

	tmp, err := os.CreateTemp(filepath.Dir(absTarget), ".fased-app-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err = io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err = tmp.Chmod(0700); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err = tmp.Close(); err != nil {
		return "", err
	}
	if err = os.Rename(tmpPath, absTarget); err != nil {
		if runtime.GOOS == "windows" {
			backupPath := absTarget + ".old"
			_ = os.Remove(backupPath)
			if _, statErr := os.Stat(absTarget); statErr == nil {
				if mvErr := os.Rename(absTarget, backupPath); mvErr == nil {
					if err = os.Rename(tmpPath, absTarget); err != nil {
						_ = os.Rename(backupPath, absTarget)
					} else {
						_ = os.Remove(backupPath)
					}
				}
			}
		}
		if err != nil {
			return "", err
		}
	}
	cleanup = false

	// Offer user CLI shim / symlink if unoccupied.
	if runtime.GOOS == "windows" {
		base := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
		if base == "" {
			if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
				base = filepath.Join(home, "AppData", "Local")
			}
		}
		if base != "" {
			binDir := filepath.Join(base, "Fased App", "bin")
			if os.MkdirAll(binDir, 0700) == nil {
				shimPath := filepath.Join(binDir, "fased.cmd")
				shimBody := fmt.Sprintf("@echo off\r\n\"%s\" %%*\r\n", absTarget)
				writeShim := false
				if info, lErr := os.Lstat(shimPath); errors.Is(lErr, os.ErrNotExist) {
					writeShim = true
				} else if lErr == nil && info.Mode().IsRegular() && info.Size() <= 4096 {
					if prev, rErr := os.ReadFile(shimPath); rErr == nil && isFasedWindowsShim(prev) {
						writeShim = !bytes.Equal(prev, []byte(shimBody))
					}
				}
				if writeShim {
					_ = os.WriteFile(shimPath, []byte(shimBody), 0700)
				}
			}
		}
	} else if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
		binDir := filepath.Join(home, ".local", "bin")
		if os.MkdirAll(binDir, 0755) == nil {
			linkPath := filepath.Join(binDir, "fased")
			if _, lErr := os.Lstat(linkPath); errors.Is(lErr, os.ErrNotExist) {
				_ = os.Symlink(absTarget, linkPath)
			}
		}
	}
	return absTarget, nil
}

func serverCommand(args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: fased-app server init|install|start|stop|restart|uninstall|status|tailscale|firewall [options]")
	}
	base, err := defaultDir()
	if err != nil {
		return err
	}
	switch args[0] {
	case "init":
		return serverInitCommand(args[1:], base, out, errOut)
	case "install":
		return serverInstallCommand(args[1:], base, out, errOut)
	case "start", "stop", "restart":
		return serverControlCommand(args[0], args[1:], base, out, errOut)
	case "uninstall":
		return serverUninstallCommand(args[1:], base, out, errOut)
	case "status":
		return serverStatusCommand(args[1:], base, out, errOut)
	case "tailscale":
		return serverTailscaleCommand(args[1:], out, errOut)
	case "firewall":
		return serverFirewallCommand(args[1:], out, errOut)
	default:
		return errors.New("usage: fased-app server init|install|start|stop|restart|uninstall|status|tailscale|firewall [options]")
	}
}

func validateLoopbackListen(listen string) (string, int, error) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(listen))
	if err != nil {
		return "", 0, errors.New("listen must be host:port on loopback")
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", 0, errors.New("listen address must stay on loopback (127.0.0.1 or ::1)")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || strconv.Itoa(port) != portStr || port < 1024 || port > 65535 {
		return "", 0, errors.New("listen port must be between 1024 and 65535")
	}
	return net.JoinHostPort(ip.String(), portStr), port, nil
}

func buildServerInitPlan(transport, domain, listen, dataDir, binPath string) (serverInitPlan, error) {
	return buildServerInitPlanForManager(transport, domain, listen, dataDir, binPath, defaultServerServiceManager())
}

func buildServerInitPlanForManager(transport, domain, listen, dataDir, binPath, serviceManager string) (serverInitPlan, error) {
	manager, err := normalizeServerServiceManager(serviceManager)
	if err != nil {
		return serverInitPlan{}, err
	}
	transport = strings.ToLower(strings.TrimSpace(transport))
	domain = strings.TrimSpace(domain)
	domain = strings.TrimPrefix(strings.TrimPrefix(domain, "https://"), "http://")
	domain = strings.TrimSuffix(domain, "/")

	normListen, port, err := validateLoopbackListen(listen)
	if err != nil {
		return serverInitPlan{}, err
	}
	if dataDir == "" {
		return serverInitPlan{}, errors.New("data-dir required")
	}
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return serverInitPlan{}, err
	}
	if strings.ContainsAny(absData, "\r\n\t\"'") {
		return serverInitPlan{}, errors.New("invalid data-dir path")
	}
	if binPath == "" {
		binPath = "/usr/local/bin/fased-app"
	}

	var publicOrigin string
	var companionFile string
	var companionBody string
	var proxySecretPath string
	var commands []string

	switch transport {
	case "tailscale":
		if domain == "" {
			return serverInitPlan{}, errors.New("Tailscale transport requires --domain <host>.ts.net (check tailscale status --json)")
		}
		if _, _, tErr := tailnet.Origin("https://" + domain); tErr != nil {
			return serverInitPlan{}, errors.New("Tailscale --domain must be your MagicDNS hostname (e.g. box.tailnet.ts.net)")
		}
		publicOrigin = "https://" + domain
		commands = append(commands, fmt.Sprintf("sudo tailscale serve --bg --https=443 unix:%s", filepath.Join(absData, "tailscale.sock")))
	case "cloudflare":
		if domain == "" {
			return serverInitPlan{}, errors.New("cloudflare transport requires --domain (e.g. fased.example.com)")
		}
		origin, oErr := connection.RemoteHTTPSOrigin("https://" + domain)
		if oErr != nil {
			return serverInitPlan{}, oErr
		}
		publicOrigin = origin
		proxySecretPath = filepath.Join(absData, serverProxySecretFile)
		companionFile = "cloudflared.yml"
		companionBody = fmt.Sprintf(
			"# Fased requires X-Fased-Proxy-Secret on proxied requests (secret file: %s).\n"+
				"# In Cloudflare Dashboard -> Rules -> Transform Rules -> Modify Request Header,\n"+
				"# add static header: X-Fased-Proxy-Secret = %s\n"+
				"ingress:\n  - hostname: %s\n    service: http://%s\n  - service: http_status:404\n",
			proxySecretPath,
			proxySecretPlaceholder,
			strings.TrimPrefix(origin, "https://"),
			normListen,
		)
		commands = append(commands,
			"cloudflared tunnel create fased",
			fmt.Sprintf("cloudflared tunnel route dns fased %s", strings.TrimPrefix(origin, "https://")),
			"cloudflared tunnel --config cloudflared.yml run fased",
		)
	case "domain":
		if domain == "" {
			return serverInitPlan{}, errors.New("domain transport requires --domain (e.g. fased.example.com)")
		}
		origin, oErr := connection.RemoteHTTPSOrigin("https://" + domain)
		if oErr != nil {
			return serverInitPlan{}, oErr
		}
		publicOrigin = origin
		proxySecretPath = filepath.Join(absData, serverProxySecretFile)
		companionFile = "Caddyfile"
		companionBody = fmt.Sprintf(
			"%s {\n\treverse_proxy %s {\n\t\theader_up X-Fased-Proxy-Secret %s\n\t}\n}\n",
			strings.TrimPrefix(origin, "https://"),
			normListen,
			proxySecretPlaceholder,
		)
		if manager == "systemd" {
			commands = append(commands,
				"sudo install -m 0640 -o root -g caddy Caddyfile /etc/caddy/Caddyfile",
				"sudo systemctl reload caddy",
			)
		} else {
			commands = append(commands, "caddy run --config Caddyfile")
		}
	case "ssh":
		if domain != "" {
			return serverInitPlan{}, errors.New("ssh transport runs on loopback only; omit --domain")
		}
		commands = append(commands, fmt.Sprintf("ssh -N -L %d:%s <user>@<server-ip>", port, normListen))
	default:
		return serverInitPlan{}, errors.New("transport must be tailscale, cloudflare, domain, or ssh")
	}

	serveArgs := []string{
		"serve",
		"--instance-location", "remote",
		"--remote-transport", transport,
		"--listen", normListen,
		"--data-dir", absData,
	}
	if publicOrigin != "" {
		serveArgs = append(serveArgs, "--public-origin", publicOrigin)
	}
	if proxySecretPath != "" {
		serveArgs = append(serveArgs, "--proxy-secret-file", proxySecretPath)
	}
	execArgs := append([]string{binPath}, serveArgs...)
	serviceFile := serverServiceFileName(manager)
	var serviceUnit string
	switch manager {
	case "launchd":
		serviceUnit = formatLaunchdServerPlist(execArgs)
	case "windows":
		serviceUnit = formatWindowsServerTaskXML(serverWindowsTaskUserID(), binPath, serveArgs)
	default:
		serviceUnit = formatServerUnit(transport, quoteSystemdArgs(execArgs), absData, true, "multi-user.target", "")
	}

	commands = append(commands, fmt.Sprintf("%s pair --data-dir %s", binPath, absData))
	return serverInitPlan{
		ServiceManager:  manager,
		ServiceFile:     serviceFile,
		Transport:       transport,
		Listen:          normListen,
		DataDir:         absData,
		PublicOrigin:    publicOrigin,
		ServiceUnit:     serviceUnit,
		CompanionFile:   companionFile,
		CompanionBody:   companionBody,
		ProxySecretFile: proxySecretPath,
		Commands:        commands,
	}, nil
}

func quoteSystemdArgs(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "" || strings.ContainsAny(arg, " \t\n\r\"'\\$%") {
			esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `$$`, `%`, `%%`).Replace(arg)
			quoted = append(quoted, `"`+esc+`"`)
		} else {
			quoted = append(quoted, arg)
		}
	}
	return strings.Join(quoted, " ")
}

func isFasedWindowsShim(b []byte) bool {
	s := strings.TrimSpace(string(b))
	return strings.HasPrefix(s, "@echo off\r\n\"") && strings.HasSuffix(s, "\" %*") && strings.Contains(strings.ToLower(s), "fased-app")
}

func formatServerUnit(transport, execLine, absData string, protectHome bool, wantedBy string, encryptedCredPath string) string {
	extra := "UMask=0077\nLimitCORE=0\nLockPersonality=yes\nRestrictSUIDSGID=yes\n"
	if protectHome {
		extra += "ProtectHome=read-only\n"
	}
	if encryptedCredPath != "" {
		extra += fmt.Sprintf("LoadCredentialEncrypted=%s:%s\n", providersecrets.CredentialName, encryptedCredPath)
	}
	if wantedBy == "multi-user.target" {
		extra += "PrivateDevices=yes\nDevicePolicy=closed\nProtectKernelTunables=yes\nProtectKernelModules=yes\nProtectKernelLogs=yes\nProtectControlGroups=yes\nProtectClock=yes\nProtectHostname=yes\nProtectProc=invisible\nRemoveIPC=yes\nKeyringMode=private\nSystemCallArchitectures=native\nSystemCallFilter=@system-service\nSystemCallFilter=~@privileged @resources @obsolete @debug @mount @reboot @swap @cpu-emulation @raw-io\nCapabilityBoundingSet=\nAmbientCapabilities=\n"
	}
	return fmt.Sprintf(`[Unit]
Description=Fased Remote Server (%s)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%s
Restart=on-failure
RestartSec=3
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
%sReadWritePaths=%s

[Install]
WantedBy=%s
`, transport, execLine, extra, absData, wantedBy)
}

func buildUserServiceUnit(plan serverInitPlan, binPath, encryptedCredPath string) string {
	sockPath := filepath.Join(plan.DataDir, "signer-vault", "app.sock")
	execArgs := []string{
		binPath,
		"serve",
		"--instance-location", "remote",
		"--remote-transport", plan.Transport,
		"--listen", plan.Listen,
		"--data-dir", plan.DataDir,
		"--custody-socket", sockPath,
	}
	if plan.PublicOrigin != "" {
		execArgs = append(execArgs, "--public-origin", plan.PublicOrigin)
	}
	if plan.ProxySecretFile != "" {
		execArgs = append(execArgs, "--proxy-secret-file", plan.ProxySecretFile)
	}
	home, _ := os.UserHomeDir()
	inHome := home != "" && (strings.HasPrefix(plan.DataDir, home+string(os.PathSeparator)) || strings.HasPrefix(binPath, home+string(os.PathSeparator)))
	unit := formatServerUnit(plan.Transport, quoteSystemdArgs(execArgs), plan.DataDir, !inHome, "default.target", encryptedCredPath)
	unit = strings.Replace(unit, "After=network-online.target\n", "After=network-online.target fased-server-signer.service\nRequires=fased-server-signer.service\n", 1)
	return unit
}

func buildUserSignerServiceUnit(dataDir, binPath string) string {
	vaultDir := filepath.Join(dataDir, "signer-vault")
	sockPath := filepath.Join(vaultDir, "app.sock")
	execArgs := []string{
		binPath,
		"signer-daemon",
		"--data-dir", dataDir,
		"--socket", sockPath,
	}
	return fmt.Sprintf(`[Unit]
Description=Fased Custody Signer Daemon (Isolated)
PartOf=fased-server.service

[Service]
Type=simple
ExecStart=%s
Restart=on-failure
RestartSec=2
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
UMask=0077
LimitCORE=0
LockPersonality=yes
RestrictSUIDSGID=yes
ReadWritePaths=%s

[Install]
WantedBy=default.target
`, quoteSystemdArgs(execArgs), vaultDir)
}

func serverInitCommand(args []string, defaultDataDir string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("server init", flag.ContinueOnError)
	f.SetOutput(errOut)
	hardened := f.Bool("hardened", false, "generate hardened separate-UID systemd units (fased-signer + fased-app) with systemd-creds")
	transport := f.String("transport", "tailscale", "remote ingress: tailscale, cloudflare, domain, or ssh")
	domain := f.String("domain", "", "HTTPS domain (required for tailscale *.ts.net, cloudflare, or domain)")
	listen := f.String("listen", "127.0.0.1:7331", "loopback listener")
	dataDir := f.String("data-dir", defaultDataDir, "private instance state directory")
	signerDataDir := f.String("signer-data-dir", hardenedDefaultSignerDataDir, "isolated signer state directory (with --hardened)")
	credDir := f.String("cred-dir", hardenedDefaultCredDir, "encrypted systemd-creds directory (with --hardened)")
	serviceManager := f.String("service-manager", "auto", "service manager: auto, systemd, launchd, or windows")
	outputDir := f.String("output-dir", "", "optional directory to write service unit and proxy config")
	binPath := f.String("binary", "", "path to fased-app binary for service definition")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	visited := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { visited[fl.Name] = true })

	if *hardened && !visited["data-dir"] {
		*dataDir = hardenedDefaultAppDataDir
	}
	resolvedBin := strings.TrimSpace(*binPath)
	if resolvedBin == "" {
		if *hardened {
			resolvedBin = hardenedDefaultBinary
		} else if exe, err := os.Executable(); err == nil && exe != "" {
			resolvedBin = exe
		} else {
			resolvedBin = "fased-app"
		}
	}

	var (
		plan serverInitPlan
		err  error
	)
	if *hardened {
		mgr, mErr := normalizeServerServiceManager(*serviceManager)
		if mErr != nil {
			return mErr
		}
		plan, err = buildHardenedServerInitPlan(*transport, *domain, *listen, *dataDir, *signerDataDir, resolvedBin, *credDir, mgr)
	} else {
		plan, err = buildServerInitPlanForManager(*transport, *domain, *listen, *dataDir, resolvedBin, *serviceManager)
	}
	if err != nil {
		return err
	}

	if *outputDir != "" {
		outAbs, err := filepath.Abs(*outputDir)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(outAbs, 0700); err != nil {
			return err
		}
		written := map[string]string{}
		if plan.SignerServiceFile != "" && plan.SignerServiceUnit != "" {
			signerPath := filepath.Join(outAbs, plan.SignerServiceFile)
			if err := os.WriteFile(signerPath, []byte(plan.SignerServiceUnit), 0644); err != nil {
				return err
			}
			written["signerServiceUnit"] = signerPath
		}
		unitPath := filepath.Join(outAbs, plan.ServiceFile)
		if err := os.WriteFile(unitPath, []byte(plan.ServiceUnit), 0600); err != nil {
			return err
		}
		written["serviceUnit"] = unitPath
		if plan.CompanionFile != "" && plan.CompanionBody != "" {
			compPath := filepath.Join(outAbs, plan.CompanionFile)
			if err := os.WriteFile(compPath, []byte(plan.CompanionBody), 0600); err != nil {
				return err
			}
			written["companion"] = compPath
		}
		plan.WrittenFiles = written
	}

	if *jsonOut {
		return json.NewEncoder(out).Encode(plan)
	}

	fmt.Fprintf(out, "Transport: %s\nListen:    %s\n", plan.Transport, plan.Listen)
	if plan.PublicOrigin != "" {
		fmt.Fprintf(out, "Origin:    %s\n", plan.PublicOrigin)
	}
	if len(plan.WrittenFiles) > 0 {
		for k, p := range plan.WrittenFiles {
			fmt.Fprintf(out, "Wrote %s: %s\n", k, p)
		}
	} else {
		if plan.SignerServiceUnit != "" {
			fmt.Fprintf(out, "\n--- %s ---\n%s", plan.SignerServiceFile, plan.SignerServiceUnit)
		}
		fmt.Fprintf(out, "\n--- %s ---\n%s", plan.ServiceFile, plan.ServiceUnit)
		if plan.CompanionFile != "" {
			fmt.Fprintf(out, "\n--- %s ---\n%s", plan.CompanionFile, plan.CompanionBody)
		}
	}
	fmt.Fprintln(out, "\nNext:")
	for _, cmd := range plan.Commands {
		fmt.Fprintf(out, "  %s\n", cmd)
	}
	return nil
}

func resolveServerServiceDir(manager, serviceDirFlag, systemdDirFlag string) (string, error) {
	s1 := strings.TrimSpace(serviceDirFlag)
	s2 := strings.TrimSpace(systemdDirFlag)
	if s1 != "" && s2 != "" && s1 != s2 {
		return "", errors.New("specify at most one of --service-dir or --systemd-dir")
	}
	if s1 != "" {
		return s1, nil
	}
	if s2 != "" {
		return s2, nil
	}
	return defaultServerServiceDirForManager(manager)
}

func serverInstallCommand(args []string, defaultDataDir string, out, errOut io.Writer) error {
	prefixDefault, prefixErr := defaultServerPrefix()
	if prefixErr != nil {
		prefixDefault = filepath.Join(defaultDataDir, "bin")
	}

	f := flag.NewFlagSet("server install", flag.ContinueOnError)
	f.SetOutput(errOut)
	hardened := f.Bool("hardened", false, "install canonical hardened separate-UID Linux systemd Custody V2 topology (fased-signer + fased-app)")
	transport := f.String("transport", "", "remote ingress: tailscale, cloudflare, domain, or ssh (default ssh)")
	domain := f.String("domain", "", "HTTPS domain (required for tailscale *.ts.net, cloudflare, or domain)")
	listen := f.String("listen", "127.0.0.1:7331", "loopback listener")
	dataDir := f.String("data-dir", defaultDataDir, "private instance state directory")
	signerDataDir := f.String("signer-data-dir", hardenedDefaultSignerDataDir, "isolated signer state directory (with --hardened)")
	credDir := f.String("cred-dir", hardenedDefaultCredDir, "encrypted systemd-creds directory (with --hardened)")
	prefix := f.String("prefix", prefixDefault, "server binary installation directory")
	serviceManager := f.String("service-manager", "auto", "service manager: auto, systemd, launchd, or windows")
	serviceDir := f.String("service-dir", "", "service unit/plist/task directory")
	systemdDir := f.String("systemd-dir", "", "systemd unit directory (alias for --service-dir)")
	binPath := f.String("binary", "", "explicit fased-app binary path (skips copying current binary)")
	start := f.Bool("start", true, "enable and start Fased server service")
	noQR := f.Bool("no-qr", false, "omit terminal QR code when auto-pairing")
	quiet := f.Bool("quiet", false, "suppress non-JSON human summary output")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	visited := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { visited[fl.Name] = true })

	manager, err := normalizeServerServiceManager(*serviceManager)
	if err != nil {
		return err
	}

	chosenTransport := strings.ToLower(strings.TrimSpace(*transport))
	if chosenTransport == "" {
		if strings.TrimSpace(*domain) != "" {
			return errors.New("--transport is required when --domain is set")
		}
		chosenTransport = "ssh"
	}

	if *hardened {
		if !visited["data-dir"] {
			*dataDir = hardenedDefaultAppDataDir
		}
		if !visited["prefix"] {
			*prefix = filepath.Dir(hardenedDefaultBinary)
		}
		resolvedServiceDir := hardenedDefaultSystemdDir
		if visited["service-dir"] || visited["systemd-dir"] {
			resolvedServiceDir, err = resolveServerServiceDir(manager, *serviceDir, *systemdDir)
			if err != nil {
				return err
			}
		}
		renderOut := out
		if *quiet {
			renderOut = io.Discard
		}
		return installHardenedServer(manager, chosenTransport, *domain, *listen, *dataDir, *signerDataDir, *prefix, resolvedServiceDir, *credDir, *binPath, *start, *noQR, *jsonOut, renderOut)
	}

	resolvedServiceDir, err := resolveServerServiceDir(manager, *serviceDir, *systemdDir)
	if err != nil {
		return err
	}
	if resolvedServiceDir == "" {
		return errors.New("service directory required")
	}

	absData, err := filepath.Abs(*dataDir)
	if err != nil {
		return err
	}
	absServiceDir, err := filepath.Abs(resolvedServiceDir)
	if err != nil {
		return err
	}

	resolvedBin := strings.TrimSpace(*binPath)
	if resolvedBin == "" {
		absPrefix, pErr := filepath.Abs(*prefix)
		if pErr != nil {
			return pErr
		}
		if manager == "windows" {
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = serverSchtasks(stopCtx, "/End", "/TN", serverWindowsTaskName())
			stopCancel()
		}
		resolvedBin, err = serverBinaryInstaller(filepath.Join(absPrefix, serverBinaryName(runtime.GOOS)))
		if err != nil {
			return err
		}
	}

	if err = core.EnsurePrivateDirectory(absData); err != nil {
		return err
	}
	encryptedCredPath := ""
	if manager == "systemd" && absServiceDir != "/etc/systemd/system" && serverCredentialProvision != nil {
		credCtx, credCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if p, cErr := serverCredentialProvision(credCtx, absData); cErr == nil {
			encryptedCredPath = p
		}
		credCancel()
	}

	plan, err := buildServerInitPlanForManager(chosenTransport, *domain, *listen, absData, resolvedBin, manager)
	if err != nil {
		return err
	}
	if manager == "systemd" && absServiceDir != "/etc/systemd/system" {
		plan.ServiceUnit = buildUserServiceUnit(plan, resolvedBin, encryptedCredPath)
	}

	if err = os.MkdirAll(absServiceDir, 0700); err != nil {
		return err
	}
	if manager == "systemd" && absServiceDir != "/etc/systemd/system" {
		if err = core.EnsurePrivateDirectory(filepath.Join(absData, "signer-vault")); err != nil {
			return err
		}
		signerUnitPath := filepath.Join(absServiceDir, "fased-server-signer.service")
		if err = os.WriteFile(signerUnitPath, []byte(buildUserSignerServiceUnit(absData, resolvedBin)), 0600); err != nil {
			return err
		}
	}
	unitPath := filepath.Join(absServiceDir, plan.ServiceFile)
	unitBytes := []byte(plan.ServiceUnit)
	if manager == "windows" {
		unitBytes = encodeWindowsTaskXMLUTF16(plan.ServiceUnit)
	}
	if err = os.WriteFile(unitPath, unitBytes, 0600); err != nil {
		return err
	}

	if transportUsesReverseProxy(plan.Transport) && plan.ProxySecretFile != "" {
		secret, sErr := ensureServerProxySecretFile(plan.ProxySecretFile, -1, -1)
		if sErr != nil {
			return sErr
		}
		plan.CompanionBody = strings.ReplaceAll(plan.CompanionBody, proxySecretPlaceholder, secret)
	}

	companionPath := ""
	if plan.CompanionFile != "" && plan.CompanionBody != "" {
		serverSubdir := filepath.Join(absData, "server")
		if err = core.EnsurePrivateDirectory(serverSubdir); err != nil {
			return err
		}
		companionPath = filepath.Join(serverSubdir, plan.CompanionFile)
		if err = os.WriteFile(companionPath, []byte(plan.CompanionBody), 0600); err != nil {
			return err
		}
		for i, c := range plan.Commands {
			switch plan.CompanionFile {
			case "cloudflared.yml":
				plan.Commands[i] = strings.ReplaceAll(c, "cloudflared.yml", companionPath)
			case "Caddyfile":
				updated := strings.ReplaceAll(c, "install -m 0640 -o root -g caddy Caddyfile ", "install -m 0640 -o root -g caddy "+companionPath+" ")
				updated = strings.ReplaceAll(updated, "install -m 0644 Caddyfile ", "install -m 0644 "+companionPath+" ")
				updated = strings.ReplaceAll(updated, "--config Caddyfile", "--config "+companionPath)
				plan.Commands[i] = updated
			}
		}
	}

	cfg := serverConfig{
		Version:         1,
		ServiceManager:  manager,
		Transport:       plan.Transport,
		Listen:          plan.Listen,
		PublicOrigin:    plan.PublicOrigin,
		DataDir:         absData,
		BinaryPath:      resolvedBin,
		UnitPath:        unitPath,
		CompanionPath:   companionPath,
		ProxySecretFile: plan.ProxySecretFile,
	}
	if err = core.WritePrivateJSON(filepath.Join(absData, serverConfigFile), cfg); err != nil {
		return err
	}

	var (
		started    bool
		pairURL    string
		pairCode   string
		sshCommand string
	)
	if *start {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err = enableAndStartServerService(ctx, manager, unitPath); err != nil {
			return err
		}
		started = true

		deadline := time.Now().Add(serverReadyTimeout)
		for time.Now().Before(deadline) {
			client, cErr := core.NewClient(ctx, absData)
			if cErr == nil {
				var res struct {
					Code         string `json:"code"`
					InstanceID   string `json:"instanceId"`
					PublicOrigin string `json:"publicOrigin"`
				}
				issueErr := client.Do(ctx, http.MethodPost, "/api/v1/auth/pair/issue", struct {
					Label string `json:"label,omitempty"`
				}{}, &res)
				epURL := client.Endpoint.URL
				client.Close()
				if issueErr == nil && res.Code != "" {
					useOrigin := res.PublicOrigin
					if useOrigin == "" {
						useOrigin = epURL
					}
					if u, uErr := connection.OwnerPairURL(useOrigin, res.InstanceID, res.Code); uErr == nil {
						pairURL = u
						pairCode = res.Code
						if plan.Transport == "ssh" {
							sshCommand = sshTunnelCommand(epURL)
						}
					}
				}
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	if *jsonOut {
		payload := map[string]any{
			"installed":      true,
			"started":        started,
			"serviceManager": manager,
			"transport":      cfg.Transport,
			"listen":         cfg.Listen,
			"dataDir":        cfg.DataDir,
			"binaryPath":     cfg.BinaryPath,
			"unitPath":       cfg.UnitPath,
			"publicOrigin":   cfg.PublicOrigin,
			"commands":       plan.Commands,
		}
		if cfg.CompanionPath != "" {
			payload["companionPath"] = cfg.CompanionPath
		}
		if pairURL != "" {
			payload["pairUrl"] = pairURL
			payload["pairCode"] = pairCode
		}
		if sshCommand != "" {
			payload["sshCommand"] = sshCommand
		}
		return json.NewEncoder(out).Encode(payload)
	}

	if *quiet {
		return nil
	}

	fmt.Fprintf(out, "Installed %s (%s on %s)\n", plan.ServiceFile, cfg.Transport, cfg.Listen)
	if cfg.PublicOrigin != "" {
		fmt.Fprintf(out, "Origin:  %s\n", cfg.PublicOrigin)
	}
	if cfg.CompanionPath != "" {
		fmt.Fprintf(out, "Config:  %s\n", cfg.CompanionPath)
	}
	if pairURL != "" {
		fmt.Fprintln(out)
		if !*noQR {
			if qr, qrErr := RenderQR(pairURL); qrErr == nil {
				fmt.Fprintln(out, qr)
			}
		}
		if sshCommand != "" {
			fmt.Fprintf(out, "SSH:   %s\n", sshCommand)
		}
		fmt.Fprintf(out, "Pair:  %s\n", pairURL)
	}
	fmt.Fprintln(out, "\nNext:")
	for _, cmd := range plan.Commands {
		fmt.Fprintf(out, "  %s\n", cmd)
	}
	return nil
}

func serverControlCommand(action string, args []string, defaultDataDir string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("server "+action, flag.ContinueOnError)
	f.SetOutput(errOut)
	hardened := f.Bool("hardened", false, "manage canonical hardened system systemd units")
	dataDir := f.String("data-dir", defaultDataDir, "private instance state directory")
	serviceManager := f.String("service-manager", "auto", "service manager: auto, systemd, launchd, or windows")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	visited := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { visited[fl.Name] = true })
	if *hardened && !visited["data-dir"] {
		*dataDir = hardenedDefaultAppDataDir
	}
	absData, err := filepath.Abs(*dataDir)
	if err != nil {
		return err
	}
	manager, err := normalizeServerServiceManager(*serviceManager)
	if err != nil {
		return err
	}
	unitPath := ""
	useHardened := *hardened
	cfgCandidates := []string{}
	if rootCfg := hardenedConfigPath(absData); rootCfg != filepath.Join(absData, serverConfigFile) {
		cfgCandidates = append(cfgCandidates, rootCfg)
	}
	if !(runtime.GOOS == "linux" && os.Geteuid() == 0 && filepath.Clean(absData) == filepath.Clean(hardenedDefaultAppDataDir)) {
		cfgCandidates = append(cfgCandidates, filepath.Join(absData, serverConfigFile))
	}
	for _, cp := range cfgCandidates {
		if raw, rErr := readServerConfigBytes(cp); rErr == nil {
			var cfg serverConfig
			if json.Unmarshal(raw, &cfg) == nil {
				unitPath = cfg.UnitPath
				if cfg.Hardened {
					useHardened = true
				}
				if (strings.TrimSpace(*serviceManager) == "" || strings.EqualFold(*serviceManager, "auto")) && cfg.ServiceManager != "" {
					if norm, nErr := normalizeServerServiceManager(cfg.ServiceManager); nErr == nil {
						manager = norm
					}
				}
				break
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if useHardened {
		if err := controlHardenedServerService(ctx, action); err != nil {
			return err
		}
		if *jsonOut {
			return json.NewEncoder(out).Encode(map[string]any{"action": action, "hardened": true, "serviceManager": "systemd", "ok": true})
		}
		fmt.Fprintf(out, "Hardened server %s completed (systemd)\n", action)
		return nil
	}
	if err := controlServerService(ctx, manager, unitPath, action); err != nil {
		return err
	}
	if *jsonOut {
		return json.NewEncoder(out).Encode(map[string]any{"action": action, "serviceManager": manager, "ok": true})
	}
	fmt.Fprintf(out, "Server %s completed (%s)\n", action, manager)
	return nil
}

func serverUninstallCommand(args []string, defaultDataDir string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("server uninstall", flag.ContinueOnError)
	f.SetOutput(errOut)
	hardened := f.Bool("hardened", false, "uninstall canonical hardened system systemd units")
	dataDir := f.String("data-dir", defaultDataDir, "private instance state directory")
	signerDataDir := f.String("signer-data-dir", hardenedDefaultSignerDataDir, "isolated signer state directory (with --hardened)")
	credDir := f.String("cred-dir", hardenedDefaultCredDir, "encrypted systemd-creds directory (with --hardened)")
	serviceManager := f.String("service-manager", "auto", "service manager: auto, systemd, launchd, or windows")
	serviceDir := f.String("service-dir", "", "service unit/plist/task directory")
	systemdDir := f.String("systemd-dir", "", "systemd unit directory (alias for --service-dir)")
	purge := f.Bool("purge", false, "delete all instance state including keys and database")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	visited := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { visited[fl.Name] = true })
	if *hardened && !visited["data-dir"] {
		*dataDir = hardenedDefaultAppDataDir
	}
	absData, err := filepath.Abs(*dataDir)
	if err != nil {
		return err
	}

	manager, err := normalizeServerServiceManager(*serviceManager)
	if err != nil {
		return err
	}
	rawManager := strings.ToLower(strings.TrimSpace(*serviceManager))

	unitPath := ""
	cfgCandidates := []string{}
	if rootCfg := hardenedConfigPath(absData); rootCfg != filepath.Join(absData, serverConfigFile) {
		cfgCandidates = append(cfgCandidates, rootCfg)
	}
	if !(runtime.GOOS == "linux" && os.Geteuid() == 0 && filepath.Clean(absData) == filepath.Clean(hardenedDefaultAppDataDir)) {
		cfgCandidates = append(cfgCandidates, filepath.Join(absData, serverConfigFile))
	}
	cfgPath := filepath.Join(absData, serverConfigFile)
	var cfg serverConfig
	hasCfg := false
	for _, cp := range cfgCandidates {
		if raw, rErr := readServerConfigBytes(cp); rErr == nil {
			if json.Unmarshal(raw, &cfg) == nil {
				hasCfg = true
				if cfg.UnitPath != "" {
					unitPath = cfg.UnitPath
				}
				if (rawManager == "" || rawManager == "auto") && cfg.ServiceManager != "" {
					if norm, nErr := normalizeServerServiceManager(cfg.ServiceManager); nErr == nil {
						manager = norm
					}
				}
				break
			}
		}
	}
	useHardened := *hardened || (hasCfg && cfg.Hardened)
	if useHardened {
		appUnitPath := unitPath
		if appUnitPath == "" {
			resolvedDir := hardenedDefaultSystemdDir
			if visited["service-dir"] || visited["systemd-dir"] {
				if d, dErr := resolveServerServiceDir("systemd", *serviceDir, *systemdDir); dErr == nil && d != "" {
					resolvedDir = d
				}
			}
			appUnitPath = filepath.Join(resolvedDir, hardenedAppUnitName)
		}
		signerUnitPath := cfg.SignerUnitPath
		if signerUnitPath == "" {
			signerUnitPath = filepath.Join(filepath.Dir(appUnitPath), hardenedSignerUnitName)
		}
		effSignerData := *signerDataDir
		if !visited["signer-data-dir"] && cfg.SignerDataDir != "" {
			effSignerData = cfg.SignerDataDir
		}
		absSignerData, sErr := filepath.Abs(effSignerData)
		if sErr != nil {
			return sErr
		}
		effCredDir := *credDir
		if !visited["cred-dir"] && cfg.CredDir != "" {
			effCredDir = cfg.CredDir
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return uninstallHardenedServer(ctx, &cfg, absData, absSignerData, appUnitPath, signerUnitPath, effCredDir, *purge, *jsonOut, out)
	}
	if unitPath == "" {
		if resolvedDir, dErr := resolveServerServiceDir(manager, *serviceDir, *systemdDir); dErr == nil && resolvedDir != "" {
			unitPath = filepath.Join(resolvedDir, serverServiceFileName(manager))
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = stopAndDisableServerService(ctx, manager)

	removedUnit := false
	if unitPath != "" {
		expectedBase := serverServiceFileName(manager)
		cleanUnit := filepath.Clean(unitPath)
		if expectedBase == "" || filepath.Base(cleanUnit) != expectedBase {
			return fmt.Errorf("refusing to remove unexpected service unit path %q", unitPath)
		}
		if fi, statErr := os.Lstat(cleanUnit); statErr == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("refusing to remove symlinked service unit path %q", cleanUnit)
			}
			if err = os.Remove(cleanUnit); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			removedUnit = true
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
		if manager == "systemd" {
			signerUnit := filepath.Join(filepath.Dir(cleanUnit), "fased-server-signer.service")
			if sfi, sErr := os.Lstat(signerUnit); sErr == nil && sfi.Mode()&os.ModeSymlink == 0 {
				_ = os.Remove(signerUnit)
			}
		}
	}
	_ = os.RemoveAll(filepath.Join(absData, "server"))
	_ = os.Remove(cfgPath)

	purged := false
	if *purge {
		home, _ := os.UserHomeDir()
		cleanData := filepath.Clean(absData)
		if cleanData == string(filepath.Separator) || (home != "" && cleanData == filepath.Clean(home)) || len(cleanData) < 5 {
			return fmt.Errorf("refusing to purge unsafe data directory %q", cleanData)
		}
		if err = os.RemoveAll(cleanData); err != nil {
			return err
		}
		cleanupPurgedServerArtifacts(cfg.BinaryPath)
		purged = true
	}

	if *jsonOut {
		return json.NewEncoder(out).Encode(map[string]any{
			"uninstalled": true,
			"unitRemoved": removedUnit,
			"purged":      purged,
			"dataDir":     absData,
		})
	}
	if purged {
		fmt.Fprintf(out, "Uninstalled Fased server and purged %s\n", absData)
	} else {
		fmt.Fprintf(out, "Uninstalled Fased server service. Instance state preserved at %s\n", absData)
	}
	return nil
}

func serverStatusCommand(args []string, defaultDataDir string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("server status", flag.ContinueOnError)
	f.SetOutput(errOut)
	hardened := f.Bool("hardened", false, "inspect canonical hardened system systemd server")
	dir := f.String("data-dir", defaultDataDir, "private instance state directory")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	visited := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { visited[fl.Name] = true })
	if *hardened && !visited["data-dir"] {
		*dir = hardenedDefaultAppDataDir
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var cfg serverConfig
	hasCfg := false
	cfgCandidates := []string{}
	if rootCfg := hardenedConfigPath(*dir); rootCfg != filepath.Join(*dir, serverConfigFile) {
		cfgCandidates = append(cfgCandidates, rootCfg)
	}
	if !(runtime.GOOS == "linux" && os.Geteuid() == 0 && filepath.Clean(*dir) == filepath.Clean(hardenedDefaultAppDataDir)) {
		cfgCandidates = append(cfgCandidates, filepath.Join(*dir, serverConfigFile))
	}
	for _, cp := range cfgCandidates {
		if raw, rErr := readServerConfigBytes(cp); rErr == nil {
			if json.Unmarshal(raw, &cfg) == nil {
				hasCfg = true
				break
			}
		}
	}

	client, err := core.NewClient(ctx, *dir)
	if err != nil {
		if hasCfg && (errors.Is(err, core.ErrCoreUnavailable) || (cfg.Hardened && runtime.GOOS == "linux" && os.Geteuid() == 0)) {
			if cfg.Hardened && probeHardenedHealth(ctx, cfg.Listen) {
				req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+cfg.Listen+"/api/v1/health", nil)
				if reqErr == nil {
					resp, dErr := (&http.Client{Timeout: 3 * time.Second}).Do(req)
					if dErr == nil {
						var health core.Health
						decErr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&health)
						_ = resp.Body.Close()
						if resp.StatusCode == http.StatusOK && decErr == nil {
							status := map[string]any{
								"running":        true,
								"hardened":       true,
								"instanceId":     health.InstanceID,
								"version":        health.Version,
								"transport":      cfg.Transport,
								"listen":         cfg.Listen,
								"publicOrigin":   cfg.PublicOrigin,
								"unitPath":       cfg.UnitPath,
								"signerUnitPath": cfg.SignerUnitPath,
								"socketPath":     cfg.SocketPath,
							}
							if *jsonOut {
								return json.NewEncoder(out).Encode(status)
							}
							fmt.Fprintf(out, "Status:    running (%s, hardened)\nTransport: %s\nListen:    %s\n", health.Version, cfg.Transport, cfg.Listen)
							if cfg.PublicOrigin != "" {
								fmt.Fprintf(out, "Origin:    %s\n", cfg.PublicOrigin)
							}
							fmt.Fprintf(out, "Socket:    %s\n", cfg.SocketPath)
							return nil
						}
					}
				}
			}
			_, unitErr := os.Stat(cfg.UnitPath)
			status := map[string]any{
				"running":       false,
				"hardened":      cfg.Hardened,
				"transport":     cfg.Transport,
				"listen":        cfg.Listen,
				"publicOrigin":  cfg.PublicOrigin,
				"unitPath":      cfg.UnitPath,
				"unitInstalled": unitErr == nil,
				"pairedDevices": 0,
			}
			if cfg.Hardened {
				status["signerUnitPath"] = cfg.SignerUnitPath
				status["socketPath"] = cfg.SocketPath
			}
			if *jsonOut {
				return json.NewEncoder(out).Encode(status)
			}
			fmt.Fprintf(out, "Status:    stopped\nTransport: %s\nListen:    %s\n", cfg.Transport, cfg.Listen)
			if cfg.PublicOrigin != "" {
				fmt.Fprintf(out, "Origin:    %s\n", cfg.PublicOrigin)
			}
			fmt.Fprintf(out, "Unit:      %s (present: %v)\n", cfg.UnitPath, unitErr == nil)
			return nil
		}
		return err
	}
	defer client.Close()

	var health core.Health
	if err = client.Do(ctx, http.MethodGet, "/api/v1/health", nil, &health); err != nil {
		return err
	}
	var managed struct {
		Devices []core.PairedDevice `json:"devices"`
	}
	if err = client.Do(ctx, http.MethodGet, "/api/v1/auth/pair/manage", nil, &managed); err != nil {
		return err
	}
	location := ""
	transport := ""
	if health.Connection != nil {
		location = health.Connection.Location
		transport = health.Connection.RemoteTransport
		if transport == "" {
			transport = health.Connection.Transport
		}
	}
	status := map[string]any{
		"running":       true,
		"instanceId":    health.InstanceID,
		"version":       health.Version,
		"location":      location,
		"transport":     transport,
		"listenUrl":     client.Endpoint.URL,
		"publicOrigin":  client.Endpoint.PublicOrigin,
		"pairedDevices": len(managed.Devices),
	}
	if *jsonOut {
		return json.NewEncoder(out).Encode(status)
	}
	fmt.Fprintf(out, "Status:    running (%s)\n", health.Version)
	fmt.Fprintf(out, "Location:  %s (%s)\n", location, transport)
	fmt.Fprintf(out, "Listen:    %s\n", client.Endpoint.URL)
	if client.Endpoint.PublicOrigin != "" {
		fmt.Fprintf(out, "Origin:    %s\n", client.Endpoint.PublicOrigin)
	}
	fmt.Fprintf(out, "Devices:   %d paired\n", len(managed.Devices))
	return nil
}

func cleanupPurgedServerArtifacts(binPath string) {
	home, _ := os.UserHomeDir()
	xdgData := strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
	localAppData := strings.TrimSpace(os.Getenv("LocalAppData"))

	if binPath != "" {
		cleanBin := filepath.Clean(binPath)
		absBin, absErr := filepath.Abs(binPath)
		matchesBin := func(candidate string) bool {
			clean := filepath.Clean(candidate)
			return clean == cleanBin || (absErr == nil && clean == filepath.Clean(absBin))
		}

		if home != "" {
			for _, name := range []string{"fased", "fased-app"} {
				link := filepath.Join(home, ".local", "bin", name)
				info, err := os.Lstat(link)
				if err != nil || info.Mode()&os.ModeSymlink == 0 {
					continue
				}
				target, err := os.Readlink(link)
				if err != nil {
					continue
				}
				if !filepath.IsAbs(target) {
					target = filepath.Join(filepath.Dir(link), target)
				}
				if matchesBin(target) {
					_ = os.Remove(link)
				}
			}
		}

		if localAppData != "" {
			shimPath := filepath.Join(localAppData, "Fased App", "bin", "fased.cmd")
			if info, err := os.Lstat(shimPath); err == nil && info.Mode().IsRegular() && info.Size() <= 4096 {
				if body, rErr := os.ReadFile(shimPath); rErr == nil {
					want := []byte(fmt.Sprintf("@echo off\r\n\"%s\" %%*\r\n", binPath))
					wantAbs := []byte(fmt.Sprintf("@echo off\r\n\"%s\" %%*\r\n", absBin))
					if bytes.Equal(body, want) || (absErr == nil && bytes.Equal(body, wantAbs)) {
						_ = os.Remove(shimPath)
						_ = os.Remove(filepath.Dir(shimPath))
					}
				}
			}
		}

		var managedDirs []string
		if home != "" {
			managedDirs = append(managedDirs, filepath.Join(home, ".local", "share", "fased-app"))
		}
		if xdgData != "" {
			managedDirs = append(managedDirs, filepath.Join(xdgData, "fased-app"))
		}
		if localAppData != "" {
			managedDirs = append(managedDirs, filepath.Join(localAppData, "Fased App"))
		}
		for _, dir := range managedDirs {
			cleanDir := filepath.Clean(dir)
			if filepath.Dir(cleanBin) == cleanDir || (absErr == nil && filepath.Dir(filepath.Clean(absBin)) == cleanDir) {
				_ = os.Remove(binPath)
				_ = os.Remove(cleanDir)
				break
			}
		}
	}
}
