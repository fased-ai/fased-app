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
	dataDir := f.String("data-dir", hardenedDefaultAppDataDir, "hardened Fased data directory")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("usage: fased-app server tailscale [--hostname NAME] [--no-serve]")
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
		hCtx, hCancel := context.WithTimeout(ctx, 12*time.Second)
		defer hCancel()
		req, _ := http.NewRequestWithContext(hCtx, http.MethodGet, probeURL, nil)
		if resp, dErr := (&http.Client{Timeout: 8 * time.Second}).Do(req); dErr == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}
	}

	fmt.Fprintf(out, "\nFased is ready!\n  Open: https://%s\n", st.Self.DNSName)
	fmt.Fprintln(out, "  Lock public ports (optional, recommended): sudo fased server firewall --lock-public")
	return nil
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
		if err := runRootCmd(ctx, "nft", "-f", "/etc/nftables.conf"); err != nil {
			return err
		}
		_ = serverSystemctlSystem(ctx, "enable", "--now", "nftables")
		fmt.Fprintln(out, "Public inbound TCP/UDP ports are now locked down (tailscale0 + loopback allowed).")
		return nil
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
