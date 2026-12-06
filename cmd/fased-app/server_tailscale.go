package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type tailscaleCLIStatus struct {
	BackendState string `json:"BackendState"`
	AuthURL      string `json:"AuthURL"`
	Self         struct {
		DNSName      string   `json:"DNSName"`
		TailscaleIPs []string `json:"TailscaleIPs"`
	} `json:"Self"`
}

func parseTailscaleStatusJSON(raw []byte) (tailscaleCLIStatus, error) {
	var st tailscaleCLIStatus
	if err := json.Unmarshal(raw, &st); err != nil {
		return tailscaleCLIStatus{}, fmt.Errorf("parse tailscale status: %w", err)
	}
	st.Self.DNSName = strings.TrimSuffix(strings.TrimSpace(st.Self.DNSName), ".")
	return st, nil
}

func serverTailscaleCommand(args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("server tailscale", flag.ContinueOnError)
	f.SetOutput(errOut)
	hostname := f.String("hostname", "", "optional Tailscale node name")
	noServe := f.Bool("no-serve", false, "skip configuring tailscale serve HTTPS :443")
	keepPublicSSH := f.Bool("keep-public-ssh", false, "keep public inbound ports and public SSH passwords open instead of locking down to Tailscale only")
	noOSUpdates := f.Bool("no-os-updates", false, "skip enabling automatic OS security patches")
	dataDir := f.String("data-dir", hardenedDefaultAppDataDir, "hardened Fased data directory")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("usage: fased-app server tailscale [--hostname NAME] [--no-serve] [--keep-public-ssh] [--no-os-updates]")
	}
	if runtime.GOOS != "linux" {
		return errors.New("server tailscale is supported on Linux servers")
	}
	if os.Geteuid() != 0 {
		return errors.New("run with sudo: sudo fased-app server tailscale")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	if _, err := exec.LookPath("tailscale"); err != nil {
		fmt.Fprintln(out, "Installing Tailscale...")
		cmd := exec.CommandContext(ctx, "bash", "-c", "curl -fsSL https://tailscale.com/install.sh | sh")
		cmd.Stdout = out
		cmd.Stderr = errOut
		if runErr := cmd.Run(); runErr != nil {
			return fmt.Errorf("install tailscale: %w", runErr)
		}
	}
	if err := serverSystemctlSystem(ctx, "enable", "--now", "tailscaled"); err != nil {
		return fmt.Errorf("start tailscaled: %w", err)
	}

	st, stErr := readLocalTailscaleStatus(ctx)
	if stErr != nil || st.BackendState != "Running" || st.Self.DNSName == "" {
		upArgs := []string{"up"}
		if h := strings.TrimSpace(*hostname); h != "" {
			upArgs = append(upArgs, "--hostname="+h)
		}
		fmt.Fprintln(out, "Connecting to Tailscale (open the login link below in your browser)...")
		upCmd := exec.CommandContext(ctx, "tailscale", upArgs...)
		upCmd.Stdout = out
		upCmd.Stderr = errOut
		upCmd.Stdin = os.Stdin
		if runErr := upCmd.Run(); runErr != nil {
			return fmt.Errorf("tailscale up: %w", runErr)
		}
		st, stErr = readLocalTailscaleStatus(ctx)
		if stErr != nil {
			return stErr
		}
	}
	if st.BackendState != "Running" || !strings.Contains(st.Self.DNSName, ".") {
		return fmt.Errorf("tailscale is not connected yet (state=%s, dns=%q)", st.BackendState, st.Self.DNSName)
	}

	absData, err := filepath.Abs(*dataDir)
	if err != nil {
		return err
	}
	listen := "127.0.0.1:7331"
	signerDir := hardenedDefaultSignerDataDir
	serviceDir := hardenedDefaultSystemdDir
	credDir := hardenedDefaultCredDir
	binPath := hardenedDefaultBinary
	if rawCfg, rErr := readServerConfigBytes(filepath.Join(absData, serverConfigFile)); rErr == nil {
		var existing serverConfig
		if json.Unmarshal(rawCfg, &existing) == nil {
			if existing.Listen != "" {
				listen = existing.Listen
			}
			if existing.SignerDataDir != "" {
				signerDir = existing.SignerDataDir
			}
			if existing.UnitPath != "" {
				serviceDir = filepath.Dir(existing.UnitPath)
			}
			if existing.CredDir != "" {
				credDir = existing.CredDir
			}
			if existing.BinaryPath != "" {
				binPath = existing.BinaryPath
			}
		}
	}

	fmt.Fprintf(out, "Configuring Fased for https://%s...\n", st.Self.DNSName)
	if err := installHardenedServer(
		"systemd",
		"tailscale",
		st.Self.DNSName,
		listen,
		absData,
		signerDir,
		"",
		serviceDir,
		credDir,
		binPath,
		true,
		true,
		false,
		io.Discard,
	); err != nil {
		return fmt.Errorf("reconfigure hardened server for tailscale: %w", err)
	}

	if !*noServe {
		fmt.Fprintln(out, "Enabling Tailscale private HTTPS (:443)...")
		sockTarget := "unix:" + filepath.Join(absData, "tailscale.sock")
		serveCmd := exec.CommandContext(ctx, "tailscale", "serve", "--bg", "--https=443", sockTarget)
		serveCmd.Stdout = out
		serveCmd.Stderr = errOut
		serveCmd.Stdin = os.Stdin
		if runErr := serveCmd.Run(); runErr != nil {
			return fmt.Errorf("tailscale serve: %w", runErr)
		}
		probeURL := "https://" + st.Self.DNSName + "/api/v1/health"
		httpClient := &http.Client{Timeout: 12 * time.Second}
		for attempt := 0; attempt < 3; attempt++ {
			hCtx, hCancel := context.WithTimeout(ctx, 12*time.Second)
			req, _ := http.NewRequestWithContext(hCtx, http.MethodGet, probeURL, nil)
			resp, dErr := httpClient.Do(req)
			hCancel()
			if dErr == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					break
				}
			}
			if attempt < 2 {
				time.Sleep(2 * time.Second)
			}
		}
	}

	if !*noOSUpdates {
		if uErr := enableOSSecurityUpdates(ctx, out, errOut); uErr != nil {
			fmt.Fprintf(errOut, "Warning: could not enable automatic OS security patches automatically: %v\n", uErr)
		}
	}

	lockedDown := false
	if !*keepPublicSSH && !*noServe {
		if sErr := hardenSSHForTailscale(ctx, out, errOut); sErr != nil {
			fmt.Fprintf(errOut, "Warning: SSH public-password hardening skipped: %v\n", sErr)
		}
		if fErr := applyTailscaleOnlyFirewall(ctx, out, errOut); fErr != nil {
			return fErr
		}
		lockedDown = true
	}

	openURL := "https://" + st.Self.DNSName
	if !*noServe {
		if pairURL := issueHardenedFirstRunPairURL(ctx, binPath, absData); pairURL != "" {
			openURL = pairURL
		}
	}
	if lockedDown {
		fmt.Fprintf(out, "\nFased is ready and locked down!\n")
		if strings.Contains(openURL, "#pair=") {
			fmt.Fprintf(out, "  Open (1-click setup link, valid 30m): %s\n", openURL)
		} else {
			fmt.Fprintf(out, "  Open: %s\n", openURL)
		}
		fmt.Fprintln(out, "  All unsolicited public inbound ports (including public SSH port 22) are now closed; only your Tailscale devices can connect.")
		fmt.Fprintln(out, "  Open that link on any device signed into your Tailscale account to pair and set your owner password and passkey (your VPS provider web console stays available as an emergency fallback).")
	} else {
		fmt.Fprintf(out, "\nFased is ready!\n")
		if strings.Contains(openURL, "#pair=") {
			fmt.Fprintf(out, "  Open (1-click setup link, valid 30m): %s\n", openURL)
		} else {
			fmt.Fprintf(out, "  Open: %s\n", openURL)
		}
		if *keepPublicSSH {
			fmt.Fprintln(out, "  Public SSH was kept open (--keep-public-ssh). Lock public ports anytime with: sudo fased server firewall --lock-public")
		} else {
			fmt.Fprintln(out, "  Lock public ports anytime with: sudo fased server firewall --lock-public")
		}
	}
	return nil
}

func parseIssuedPairURL(raw []byte) string {
	var parsed struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return ""
	}
	u := strings.TrimSpace(parsed.URL)
	if !strings.HasPrefix(u, "https://") || !strings.Contains(u, "#pair=") {
		return ""
	}
	return u
}

func issueHardenedFirstRunPairURL(ctx context.Context, binPath, dataDir string) string {
	pairArgs := []string{binPath, "pair", "--data-dir", dataDir, "--no-qr", "--ttl", "30m", "--json"}
	var cmd *exec.Cmd
	if runuser := resolveSystemTool("runuser"); filepath.IsAbs(runuser) {
		if _, err := os.Stat(runuser); err == nil {
			args := append([]string{"-u", "fased-app", "--"}, pairArgs...)
			cmd = exec.CommandContext(ctx, runuser, args...)
		}
	}
	if cmd == nil {
		args := append([]string{"-u", "fased-app"}, pairArgs...)
		cmd = exec.CommandContext(ctx, resolveSystemTool("sudo"), args...)
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return parseIssuedPairURL(out)
}

func readLocalTailscaleStatus(ctx context.Context) (tailscaleCLIStatus, error) {
	raw, err := exec.CommandContext(ctx, "tailscale", "status", "--json").Output()
	if err != nil {
		return tailscaleCLIStatus{}, fmt.Errorf("tailscale status: %w", err)
	}
	return parseTailscaleStatusJSON(raw)
}

func buildTailscaleOnlyNftablesConf() string {
	return `#!/usr/sbin/nft -f
flush ruleset

table inet fased_filter {
  chain input {
    type filter hook input priority filter; policy drop;
    iif "lo" accept
    ct state established,related accept
    iifname "tailscale0" accept
    udp dport 41641 accept
    ip6 nexthdr icmpv6 icmpv6 type { nd-neighbor-solicit, nd-neighbor-advert, nd-router-advert } accept
    ip protocol icmp icmp type echo-request limit rate 5/second accept
  }
  chain forward {
    type filter hook forward priority filter; policy drop;
  }
  chain output {
    type filter hook output priority filter; policy accept;
  }
}
`
}

func buildSSHTailscaleHardeningConf() string {
	return `# Managed by Fased hardened server setup
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitRootLogin prohibit-password
Match Address 100.64.0.0/10,fd7a:115c:a1e0::/48,127.0.0.1,::1
    PasswordAuthentication yes
    PermitRootLogin yes
`
}

func hardenSSHForTailscale(ctx context.Context, out, errOut io.Writer) error {
	if _, err := os.Stat("/etc/ssh/sshd_config.d"); err != nil {
		return nil
	}
	sshdBin := resolveSystemTool("sshd")
	if _, err := os.Stat(sshdBin); err != nil {
		if p, pErr := exec.LookPath("sshd"); pErr == nil {
			sshdBin = p
		} else {
			return nil
		}
	}
	confPath := "/etc/ssh/sshd_config.d/99-fased-hardening.conf"
	if err := os.WriteFile(confPath, []byte(buildSSHTailscaleHardeningConf()), 0644); err != nil {
		return err
	}
	if err := exec.CommandContext(ctx, sshdBin, "-t").Run(); err != nil {
		_ = os.Remove(confPath)
		return fmt.Errorf("sshd config validation failed: %w", err)
	}
	if err := serverSystemctlSystem(ctx, "reload", "ssh"); err != nil {
		_ = serverSystemctlSystem(ctx, "reload", "sshd")
	}
	fmt.Fprintln(out, "Hardened SSH: public password authentication disabled (key-only / Tailscale access).")
	_ = errOut
	return nil
}

func enableOSSecurityUpdates(ctx context.Context, out, errOut io.Writer) error {
	if _, err := exec.LookPath("apt-get"); err == nil {
		_ = exec.CommandContext(ctx, "apt-get", "update", "-qq").Run()
		cmd := exec.CommandContext(ctx, "apt-get", "install", "-y", "-qq", "unattended-upgrades")
		cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive")
		cmd.Stdout = out
		cmd.Stderr = errOut
		if err := cmd.Run(); err != nil {
			return err
		}
		autoConf := "APT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"1\";\n"
		if err := os.WriteFile("/etc/apt/apt.conf.d/20auto-upgrades", []byte(autoConf), 0644); err != nil {
			return err
		}
		_ = serverSystemctlSystem(ctx, "enable", "--now", "unattended-upgrades")
		fmt.Fprintln(out, "Enabled automatic OS security updates (unattended-upgrades).")
		return nil
	}
	if _, err := exec.LookPath("dnf"); err == nil {
		cmd := exec.CommandContext(ctx, "dnf", "install", "-y", "-q", "dnf-automatic")
		cmd.Stdout = out
		cmd.Stderr = errOut
		if err := cmd.Run(); err != nil {
			return err
		}
		_ = serverSystemctlSystem(ctx, "enable", "--now", "dnf-automatic.timer")
		fmt.Fprintln(out, "Enabled automatic OS security updates (dnf-automatic).")
		return nil
	}
	return nil
}

func applyTailscaleOnlyFirewall(ctx context.Context, out, errOut io.Writer) error {
	st, err := readLocalTailscaleStatus(ctx)
	if err != nil || st.BackendState != "Running" {
		return errors.New("refusing to lock public ports: Tailscale is not connected yet (run 'sudo fased server tailscale' first)")
	}
	if exec.CommandContext(ctx, "ip", "link", "show", "tailscale0").Run() != nil {
		return errors.New("refusing to lock public ports: tailscale0 interface is down")
	}
	if _, err := exec.LookPath("nft"); err != nil {
		if err := installNftablesPackage(ctx, out, errOut); err != nil {
			return err
		}
	}
	if err := os.WriteFile("/etc/nftables.conf", []byte(buildTailscaleOnlyNftablesConf()), 0644); err != nil {
		return err
	}
	if err := runRootCmd(ctx, resolveSystemTool("nft"), "-f", "/etc/nftables.conf"); err != nil {
		return err
	}
	_ = serverSystemctlSystem(ctx, "enable", "--now", "nftables")
	fmt.Fprintln(out, "Public inbound TCP/UDP ports are now locked down (tailscale0 + loopback allowed).")
	return nil
}

func serverFirewallCommand(args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("server firewall", flag.ContinueOnError)
	f.SetOutput(errOut)
	lockPublic := f.Bool("lock-public", false, "drop unsolicited public inbound traffic and allow tailscale0 + loopback only")
	showStatus := f.Bool("status", false, "print current nftables ruleset")
	reset := f.Bool("reset", false, "remove the Fased nftables table and restore default open rules")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("usage: fased-app server firewall [--lock-public|--status|--reset]")
	}
	if runtime.GOOS != "linux" {
		return errors.New("server firewall is supported on Linux servers")
	}
	if os.Geteuid() != 0 {
		return errors.New("run with sudo: sudo fased-app server firewall")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	switch {
	case *lockPublic:
		return applyTailscaleOnlyFirewall(ctx, out, errOut)
	case *reset:
		if _, err := exec.LookPath("nft"); err != nil {
			return nil
		}
		_ = exec.CommandContext(ctx, resolveSystemTool("nft"), "delete", "table", "inet", "fased_filter").Run()
		fmt.Fprintln(out, "Removed Fased firewall rules.")
		return nil
	case *showStatus:
		cmd := exec.CommandContext(ctx, resolveSystemTool("nft"), "list", "ruleset")
		cmd.Stdout = out
		cmd.Stderr = errOut
		return cmd.Run()
	default:
		return errors.New("usage: fased-app server firewall [--lock-public|--status|--reset]")
	}
}

func installNftablesPackage(ctx context.Context, out, errOut io.Writer) error {
	if _, err := exec.LookPath("apt-get"); err == nil {
		_ = exec.CommandContext(ctx, "apt-get", "update", "-qq").Run()
		cmd := exec.CommandContext(ctx, "apt-get", "install", "-y", "-qq", "nftables")
		cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive")
		cmd.Stdout = out
		cmd.Stderr = errOut
		return cmd.Run()
	}
	if _, err := exec.LookPath("dnf"); err == nil {
		cmd := exec.CommandContext(ctx, "dnf", "install", "-y", "-q", "nftables")
		cmd.Stdout = out
		cmd.Stderr = errOut
		return cmd.Run()
	}
	return errors.New("nftables is not installed and no supported package manager (apt-get/dnf) was found")
}
