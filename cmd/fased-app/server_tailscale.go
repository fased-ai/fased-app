package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/connection"
	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/privateaccess"
	"golang.org/x/term"
)

const hardenedInstallLogPath = "/var/log/fased-install.log"

type installLogSink struct {
	file *os.File
	mu   sync.Mutex
	tail []string
}

func openHardenedInstallLog() (*installLogSink, func()) {
	s := &installLogSink{}
	if f, err := os.OpenFile(hardenedInstallLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		s.file = f
	}
	return s, func() {
		if s.file != nil {
			_ = s.file.Close()
		}
	}
}

func (s *installLogSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lineText := string(p)
	if strings.Contains(lineText, "login.tailscale.com/") || strings.Contains(lineText, "#pair=") || strings.Contains(lineText, "#setup=") || strings.Contains(lineText, "#local=") {
		return len(p), nil
	}
	if s.file != nil {
		_, _ = s.file.Write(p)
	}
	for _, line := range strings.Split(strings.TrimRight(lineText, "\r\n"), "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		s.tail = append(s.tail, trim)
		if len(s.tail) > 25 {
			s.tail = s.tail[len(s.tail)-25:]
		}
	}
	return len(p), nil
}

func (s *installLogSink) DumpTail(w io.Writer) {
	if s == nil || w == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tail) == 0 {
		return
	}
	fmt.Fprintf(w, "Recent install log (%s):\n", hardenedInstallLogPath)
	for _, line := range s.tail {
		fmt.Fprintf(w, "  %s\n", line)
	}
}

const (
	hardenedFasedNftablesPath   = "/etc/fased/nftables.conf"
	hardenedNftablesBackupPath  = "/etc/fased/nftables.conf.bak"
	systemNftablesConfPath      = "/etc/nftables.conf"
	fasedSSHHardeningConfPath   = "/etc/ssh/sshd_config.d/00-fased-hardening.conf"
	legacySSHHardeningConfPath  = "/etc/ssh/sshd_config.d/99-fased-hardening.conf"
	dnfAutomaticConfPath        = "/etc/dnf/automatic.conf"
	fasedNftablesIncludeComment = "# Managed include added by fased-app"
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

func installTailscaleClient(ctx context.Context, logSink io.Writer) error {
	download := exec.CommandContext(ctx, "curl", "-q", "-fsSL", "--proto", "=https", "--proto-redir", "=https", "--max-time", "60", "https://tailscale.com/install.sh")
	download.Stderr = logSink
	script, err := download.Output()
	if err != nil {
		return fmt.Errorf("download Tailscale installer: %w", err)
	}
	if len(bytes.TrimSpace(script)) == 0 {
		return errors.New("empty Tailscale installer")
	}
	cmd := exec.CommandContext(ctx, "sh")
	cmd.Stdin = bytes.NewReader(script)
	cmd.Stdout = logSink
	cmd.Stderr = logSink
	return cmd.Run()
}

func serverTailscaleCommand(args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("server tailscale", flag.ContinueOnError)
	f.SetOutput(errOut)
	hostname := f.String("hostname", "", "optional Tailscale node name")
	noServe := f.Bool("no-serve", false, "skip configuring tailscale serve HTTPS :443")
	keepPublicSSH := f.Bool("keep-public-ssh", false, "leave existing firewall and SSH authentication rules unchanged")
	noOSUpdates := f.Bool("no-os-updates", false, "skip enabling automatic OS security patches")
	fromInstaller := f.Bool("from-installer", false, "internal flag when chained from install.sh --server")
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

	wiz := newTermWizard(out)
	logSink, closeLog := openHardenedInstallLog()
	defer closeLog()

	wiz.Banner("SERVER WIZARD", "", core.Version)
	if *fromInstaller {
		wiz.StepOK(1, 6, "Verified & installed Fased Core + Isolated Signer")
	} else {
		wiz.StepOK(1, 6, "Loaded hardened Fased server configuration")
	}

	if _, err := exec.LookPath("tailscale"); err != nil {
		wiz.StepStart(2, 6, "Installing Tailscale private network client…")
		if runErr := installTailscaleClient(ctx, logSink); runErr != nil {
			logSink.DumpTail(errOut)
			fmt.Fprintln(errOut, "Private HTTPS setup is incomplete. SSH settings are unchanged. Run sudo fased pair on the server for SSH tunnel instructions, or retry with sudo fased server tailscale --keep-public-ssh after restoring internet access.")
			return fmt.Errorf("install tailscale (see %s): %w", hardenedInstallLogPath, runErr)
		}
	}
	if err := serverSystemctlSystem(ctx, "enable", "--now", "tailscaled"); err != nil {
		return fmt.Errorf("start tailscaled: %w", err)
	}
	wiz.StepOK(2, 6, "Tailscale daemon installed & running")

	st, stErr := readLocalTailscaleStatus(ctx)
	if stErr != nil || st.BackendState != "Running" || st.Self.DNSName == "" {
		upArgs := []string{"up"}
		if h := strings.TrimSpace(*hostname); h != "" {
			upArgs = append(upArgs, "--hostname="+h)
		}
		wiz.StepStart(3, 6, "Connect this server to your Tailscale account…")
		pr, pw := io.Pipe()
		upCmd := exec.CommandContext(ctx, "tailscale", upArgs...)
		upCmd.Stdout = pw
		upCmd.Stderr = pw
		upCmd.Stdin = os.Stdin
		var upWG sync.WaitGroup
		var shownAuthURL bool

		upWG.Add(1)
		go func() {
			defer upWG.Done()
			defer pr.Close()
			sc := bufio.NewScanner(pr)
			for sc.Scan() {
				line := sc.Text()

				if !shownAuthURL {
					if authURL := extractTailscaleAuthURL(line); authURL != "" {
						shownAuthURL = true
						wiz.ActionBox("ACTION REQUIRED — SIGN IN TO TAILSCALE", []string{
							"1. Open this login link in your browser:",
							authURL,
							"",
							"2. Sign in with the SAME Tailscale account installed on",
							"   your laptop or phone (free at https://tailscale.com).",
							"",
							"Waiting for browser approval…",
						})
					}
				}
			}
		}()
		runErr := upCmd.Run()
		_ = pw.Close()
		upWG.Wait()
		if runErr != nil {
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
	wiz.StepOK(3, 6, "Connected as "+st.Self.DNSName)

	absData, err := filepath.Abs(*dataDir)
	if err != nil {
		return err
	}
	listen := "127.0.0.1:7331"
	signerDir := hardenedDefaultSignerDataDir
	serviceDir := hardenedDefaultSystemdDir
	credDir := hardenedDefaultCredDir
	binPath := hardenedDefaultBinary
	cfgPath := hardenedConfigPath(absData)
	cfgCandidates := []string{cfgPath}
	if cfgPath != filepath.Join(absData, serverConfigFile) && !(runtime.GOOS == "linux" && os.Geteuid() == 0) {
		cfgCandidates = append(cfgCandidates, filepath.Join(absData, serverConfigFile))
	}
	for _, cp := range cfgCandidates {
		if rawCfg, rErr := readServerConfigBytes(cp); rErr == nil {
			var existing serverConfig
			if json.Unmarshal(rawCfg, &existing) == nil {
				if normListen, _, lErr := validateLoopbackListen(existing.Listen); lErr == nil {
					listen = normListen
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
				break
			}
		}
	}

	access := privateaccess.System()
	route := privateaccess.Plan{Mode: "tailscale", Origin: "https://" + st.Self.DNSName, Target: "unix:" + filepath.Join(absData, "tailscale.sock")}
	if !*noServe {
		if _, err := access.ServeRoute(ctx, route); err != nil {
			return fmt.Errorf("private Serve preflight failed before changing Core: %w", err)
		}
	}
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

	httpsHealthy := false
	var endpoint connection.Result
	if !*noServe {
		wiz.StepStart(4, 6, fmt.Sprintf("Enabling private Tailscale HTTPS (https://%s)…", st.Self.DNSName))
		owned, err := access.ServeRoute(ctx, route)
		if err != nil {
			return err
		}
		if !owned {
			serveCmd := exec.CommandContext(ctx, "tailscale", "serve", "--bg", "--https=443", route.Target)
			serveCmd.Stdout = out
			serveCmd.Stderr = errOut
			serveCmd.Stdin = os.Stdin
			if runErr := serveCmd.Run(); runErr != nil {
				return fmt.Errorf("tailscale serve: %w", runErr)
			}
		}
		endpoint, httpsHealthy = awaitPrivateHTTPS(ctx, route.Origin, connection.Probe)
		if httpsHealthy {
			wiz.StepOK(4, 6, "Private Tailscale HTTPS (:443) active & healthy")
		} else {
			wiz.StepWarn(4, 6, "Tailscale HTTPS (:443) enabled (health probe still warming up)")
		}
	} else {
		wiz.StepWarn(4, 6, "Skipped Tailscale HTTPS (:443) (--no-serve)")
	}

	osUpdatesOK := false
	if !*noOSUpdates {
		if uErr := enableOSSecurityUpdates(ctx, logSink, logSink); uErr != nil {
			wiz.StepWarn(5, 6, fmt.Sprintf("OS security updates skipped (%v)", uErr))
		} else {
			osUpdatesOK = true
		}
	}

	if !httpsHealthy {
		wiz.StepWarn(5, 6, "Firewall and SSH unchanged. No setup link issued.")
		if *noServe {
			return nil
		}
		return errors.New("private Fased HTTPS not verified. Check MagicDNS, HTTPS certificates and private Serve, then retry with --keep-public-ssh")
	}
	if ok, err := access.ServeRoute(ctx, route); err != nil || !ok {
		return errors.New("private Serve route unverified. Preserve SSH and check Serve/Funnel settings before pairing")
	}
	lockedDown := false
	if !*keepPublicSSH && confirmAccessChange(ctx, os.Stdin, out) {
		if ok, err := access.ServeRoute(ctx, route); err != nil || !ok {
			return errors.New("private Serve configuration changed before lockdown. SSH unchanged")
		}
		if err := hardenSSHForTailscale(ctx, logSink, logSink); err != nil {
			return fmt.Errorf("SSH hardening incomplete, firewall not applied: %w", err)
		}
		if err := applyTailscaleOnlyFirewall(ctx, logSink, logSink); err != nil {
			return fmt.Errorf("SSH configuration changed, firewall incomplete. Check current rules from the recovery console: %w", err)
		}
		lockedDown = true
	}
	securityLines := []string{"• Private HTTPS uses Tailscale Serve on port 443. Restrict access in your tailnet policy.",
		"• OS login, enrolled devices and the single Fased owner are separate. Never share the Owner Password.",
		"• Check actual host rules: sudo fased server firewall --status. Verify provider rules and SSH authentication separately."}
	if lockedDown {
		wiz.StepOK(5, 6, "Applied Fased firewall and reloaded SSH configuration")
		securityLines = append(securityLines, managedInboundSummary)
	} else {
		wiz.StepWarn(5, 6, "Firewall and SSH unchanged. Existing host and provider rules apply to all ports.")
		securityLines = append(securityLines, "• No new public port restrictions or SSH password policy applied.")
	}
	if osUpdatesOK {
		securityLines = append(securityLines, "• Automatic security update setup succeeded.")
	}
	openURL := endpoint.URL + "/"
	heading := "RETURN ON YOUR ENROLLED DEVICE:"
	if !endpoint.RemoteReady {
		openURL = issueHardenedFirstRunPairURL(ctx, binPath, absData, endpoint)
		if openURL == "" {
			return errors.New("private HTTPS verified but owner enrollment link unavailable. Verify server identity and run sudo fased pair in a private terminal")
		}
		heading = "PRIVATE OWNER SETUP · valid 30 min:"
	}
	wiz.StepOK(6, 6, "Private Fased endpoint verified")
	wiz.SummaryCard("FASED SERVER", []wizardSection{
		{Heading: heading, Lines: []string{openURL}},
		{Heading: "SAVE THESE SERVER DETAILS:", Lines: buildTailscaleServerDetails(st.Self.DNSName, st.Self.TailscaleIPs, resolveTailscaleSSHUser())},
		{Heading: "NEXT STEPS", Lines: tailscaleNextSteps(!endpoint.RemoteReady)},
		{Heading: "ACCESS AND SECURITY", Lines: securityLines},
		{Heading: "ON THE SERVER", Lines: []string{"• Expired link or new device: sudo fased pair", "• Status: sudo fased server status --hardened", "• SSH examples require a permitted OS login. Keep provider console recovery available."}},
	})
	return nil
}

const managedInboundSummary = "Fased drops unsolicited public inbound traffic except UDP 41641, DHCP and selected ICMP. Loopback, established/related and tailscale0 traffic are allowed. Output is allowed."

func confirmAccessChange(ctx context.Context, in *os.File, out io.Writer) bool {
	if in == nil || !term.IsTerminal(int(in.Fd())) {
		fmt.Fprintln(out, "Interactive confirmation required for lockdown. Existing rules retained.")
		return false
	}
	fmt.Fprintln(out, "Current host rules (provider rules are separate):")
	cmd := exec.CommandContext(ctx, resolveSystemTool("nft"), "list", "ruleset")
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(out, "Cannot verify current rules. Keeping existing access.")
		return false
	}
	fmt.Fprintln(out, "Proposed policy:", managedInboundSummary)
	fmt.Fprintln(out, "Public SSH will close. Confirm recovery console access and a second working private SSH session. Type LOCK to proceed, otherwise press Enter to keep existing access.")
	line, err := bufio.NewReader(io.LimitReader(in, 16)).ReadString('\n')
	return err == nil && strings.TrimSpace(line) == "LOCK" && ctx.Err() == nil
}

func resolveTailscaleSSHUser() string {
	sudoUser := strings.TrimSpace(os.Getenv("SUDO_USER"))
	if sshLoginName.MatchString(sudoUser) && sudoUser != "root" {
		return sudoUser
	}
	return "root"
}

func tailscaleNextSteps(first bool) []string {
	steps := []string{"1. On your computer or phone, join the same authorized tailnet as the server."}
	if first {
		steps = append(steps, "2. Open the private setup link above within 30 minutes. Do not share it.",
			"3. Create and confirm your Owner Password in Fased (8 or more characters). Use a long unique passphrase. Add a passkey in Settings > Security.")
	} else {
		steps = append(steps, "2. Open the HTTPS address on your enrolled device.",
			"3. For another device, use Settings > Security > Devices > Add device.")
	}
	return append(steps, "4. For future visits, bookmark only the Tailscale domain above. A new browser on an enrolled device can reconnect. Remove shared devices under Settings > Security > Devices.")
}

func buildTailscaleServerDetails(dnsName string, ips []string, sshUser string) []string {
	userName := strings.TrimSpace(sshUser)
	if userName == "" {
		userName = "root"
	}
	host := strings.TrimSuffix(strings.TrimSpace(dnsName), ".")
	var lines []string
	if host != "" {
		lines = append(lines,
			"• Tailscale domain:     https://"+host,
			fmt.Sprintf("• SSH via Tailscale:    ssh %s@%s", userName, host),
		)
	}
	if len(ips) > 0 {
		lines = append(lines, "• Tailnet addresses: "+strings.Join(ips, ", "))
	}
	firstIP := ""
	for _, rawIP := range ips {
		ip := strings.TrimSpace(rawIP)
		if ip == "" {
			continue
		}
		if firstIP == "" {
			firstIP = ip
		}
		if !strings.Contains(ip, ":") {
			firstIP = ip
			break
		}
	}
	if firstIP != "" {
		lines = append(lines, fmt.Sprintf("• SSH via Tailscale IP: ssh %s@%s", userName, firstIP))
	}
	return lines
}

func parseIssuedPairURL(raw []byte, endpoint connection.Result) string {
	var parsed struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return ""
	}
	u, err := url.Parse(parsed.URL)
	if err != nil || !strings.HasPrefix(u.Fragment, "pair=") {
		return ""
	}
	expected, err := connection.OwnerPairURL(endpoint.URL, endpoint.InstanceID, strings.TrimPrefix(u.Fragment, "pair="))
	if err != nil || expected != parsed.URL {
		return ""
	}
	return expected
}

func issueHardenedFirstRunPairURL(ctx context.Context, binPath, dataDir string, endpoint connection.Result) string {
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
	return parseIssuedPairURL(out, endpoint)
}

func readLocalTailscaleStatus(ctx context.Context) (tailscaleCLIStatus, error) {
	raw, err := exec.CommandContext(ctx, "tailscale", "status", "--json").Output()
	if err != nil {
		return tailscaleCLIStatus{}, fmt.Errorf("tailscale status: %w", err)
	}
	return parseTailscaleStatusJSON(raw)
}

func buildTailscaleOnlyNftablesConf() string {
	return `table inet fased_filter
delete table inet fased_filter
table inet fased_filter {
  chain input {
    type filter hook input priority filter; policy drop;
    iif "lo" accept
    ct state established,related accept
    iifname "tailscale0" accept
    udp dport 41641 accept
    udp sport 67 udp dport 68 accept
    ip6 nexthdr icmpv6 icmpv6 type { nd-neighbor-solicit, nd-neighbor-advert, nd-router-advert, packet-too-big, destination-unreachable, time-exceeded, parameter-problem } accept
    udp dport 546 ip6 saddr fe80::/10 accept
    ip protocol icmp icmp type { echo-request, destination-unreachable, time-exceeded } limit rate 10/second accept
  }
  chain output {
    type filter hook output priority filter; policy accept;
  }
}
`
}

type sshdEffectiveAuth struct {
	PasswordAuth       string
	KbdInteractiveAuth string
	PermitRootLogin    string
}

func parseSSHDEffectiveAuth(raw []byte) sshdEffectiveAuth {
	out := sshdEffectiveAuth{
		PasswordAuth:       "no",
		KbdInteractiveAuth: "no",
		PermitRootLogin:    "prohibit-password",
	}
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		val := strings.ToLower(fields[1])
		switch strings.ToLower(fields[0]) {
		case "passwordauthentication":
			if val == "yes" || val == "no" {
				out.PasswordAuth = val
			}
		case "kbdinteractiveauthentication", "challengeresponseauthentication":
			if val == "yes" || val == "no" {
				out.KbdInteractiveAuth = val
			}
		case "permitrootlogin":
			out.PermitRootLogin = val
		}
	}
	return out
}

func buildSSHTailscaleHardeningConf(existing sshdEffectiveAuth) string {
	pw := "no"
	if existing.PasswordAuth == "yes" {
		pw = "yes"
	}
	kbd := "no"
	if existing.KbdInteractiveAuth == "yes" {
		kbd = "yes"
	}
	rootLogin := strings.TrimSpace(existing.PermitRootLogin)
	if rootLogin == "" {
		rootLogin = "prohibit-password"
	}
	return fmt.Sprintf(`# Managed by Fased hardened server setup
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitRootLogin prohibit-password
Match Address 100.64.0.0/10,fd7a:115c:a1e0::/48
    PasswordAuthentication %s
    KbdInteractiveAuthentication %s
    PermitRootLogin %s
`, pw, kbd, rootLogin)
}

func hardenSSHForTailscale(ctx context.Context, out, errOut io.Writer) error {
	if _, err := os.Stat("/etc/ssh/sshd_config.d"); err != nil {
		return errors.New("SSH configuration directory or sshd unavailable")
	}
	sshdBin := resolveSystemTool("sshd")
	if _, err := os.Stat(sshdBin); err != nil {
		if p, pErr := exec.LookPath("sshd"); pErr == nil {
			sshdBin = p
		} else {
			return errors.New("SSH configuration directory or sshd unavailable")
		}
	}
	prevConf, hadPrev, _ := readFileIfExists(fasedSSHHardeningConfPath)
	_ = os.Remove(fasedSSHHardeningConfPath)
	_ = os.Remove(legacySSHHardeningConfPath)
	var existingAuth sshdEffectiveAuth
	if effectiveRaw, tErr := exec.CommandContext(ctx, sshdBin, "-T").Output(); tErr == nil {
		existingAuth = parseSSHDEffectiveAuth(effectiveRaw)
	} else {
		existingAuth = parseSSHDEffectiveAuth(nil)
	}
	if err := os.WriteFile(fasedSSHHardeningConfPath, []byte(buildSSHTailscaleHardeningConf(existingAuth)), 0644); err != nil {
		if hadPrev {
			_ = os.WriteFile(fasedSSHHardeningConfPath, prevConf, 0644)
		}
		return err
	}
	if err := exec.CommandContext(ctx, sshdBin, "-t").Run(); err != nil {
		if hadPrev {
			_ = os.WriteFile(fasedSSHHardeningConfPath, prevConf, 0644)
		} else {
			_ = os.Remove(fasedSSHHardeningConfPath)
		}
		return fmt.Errorf("sshd config validation failed: %w", err)
	}
	if err := serverSystemctlSystem(ctx, "reload", "ssh"); err != nil {
		if err := serverSystemctlSystem(ctx, "reload", "sshd"); err != nil {
			return fmt.Errorf("SSH reload failed: %w", err)
		}
	}
	fmt.Fprintln(out, "SSH configuration reloaded. Verify effective authentication separately.")
	_ = errOut
	return nil
}

func configureDnfAutomaticConf(confPath string) error {
	raw, err := os.ReadFile(confPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return os.WriteFile(confPath, []byte("[commands]\napply_updates = yes\n"), 0644)
		}
		return err
	}
	lines := strings.Split(string(raw), "\n")
	inCommands := false
	replaced := false
	commandsIdx := -1
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "[") && strings.HasSuffix(trim, "]") {
			inCommands = strings.EqualFold(trim, "[commands]")
			if inCommands {
				commandsIdx = i
			}
			continue
		}
		if inCommands && !strings.HasPrefix(trim, "#") && !strings.HasPrefix(trim, ";") {
			if k, _, ok := strings.Cut(trim, "="); ok && strings.EqualFold(strings.TrimSpace(k), "apply_updates") {
				lines[i] = "apply_updates = yes"
				replaced = true
			}
		}
	}
	if !replaced {
		if commandsIdx >= 0 {
			updated := make([]string, 0, len(lines)+1)
			updated = append(updated, lines[:commandsIdx+1]...)
			updated = append(updated, "apply_updates = yes")
			updated = append(updated, lines[commandsIdx+1:]...)
			lines = updated
		} else {
			lines = append(lines, "[commands]", "apply_updates = yes")
		}
	}
	body := strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
	return os.WriteFile(confPath, []byte(body), 0644)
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
		if err := configureDnfAutomaticConf(dnfAutomaticConfPath); err != nil {
			return fmt.Errorf("configure dnf-automatic: %w", err)
		}
		if err := serverSystemctlSystem(ctx, "enable", "--now", "dnf-automatic-install.timer"); err != nil {
			_ = serverSystemctlSystem(ctx, "enable", "--now", "dnf-automatic.timer")
		}
		fmt.Fprintln(out, "Enabled automatic OS security updates (dnf-automatic).")
		return nil
	}
	return nil
}

func ensureNftablesInclude(systemConfPath, includePath, backupPath string) error {
	includeLine := fmt.Sprintf("include %q", includePath)
	existing, existed, err := readFileIfExists(systemConfPath)
	if err != nil {
		return err
	}
	if !existed {
		body := fmt.Sprintf("#!/usr/sbin/nft -f\n%s\n%s\n", fasedNftablesIncludeComment, includeLine)
		return os.WriteFile(systemConfPath, []byte(body), 0644)
	}
	if backupPath != "" {
		if _, bErr := os.Stat(backupPath); errors.Is(bErr, os.ErrNotExist) {
			_ = os.MkdirAll(filepath.Dir(backupPath), 0755)
			_ = os.WriteFile(backupPath, existing, 0644)
		}
	}
	for _, line := range strings.Split(string(existing), "\n") {
		if strings.TrimSpace(line) == includeLine {
			return nil
		}
	}
	updated := strings.TrimRight(string(existing), "\n") + "\n" + fasedNftablesIncludeComment + "\n" + includeLine + "\n"
	return os.WriteFile(systemConfPath, []byte(updated), 0644)
}

func removeNftablesInclude(systemConfPath, includePath string) error {
	_ = os.Remove(includePath)
	existing, existed, err := readFileIfExists(systemConfPath)
	if err != nil || !existed {
		return err
	}
	includeLine := fmt.Sprintf("include %q", includePath)
	var kept []string
	var meaningful int
	for _, line := range strings.Split(string(existing), "\n") {
		trim := strings.TrimSpace(line)
		if trim == includeLine || trim == fasedNftablesIncludeComment {
			continue
		}
		kept = append(kept, line)
		if trim != "" && trim != "#!/usr/sbin/nft -f" {
			meaningful++
		}
	}
	if meaningful == 0 {
		if rmErr := os.Remove(systemConfPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return rmErr
		}
		return nil
	}
	body := strings.TrimRight(strings.Join(kept, "\n"), "\n") + "\n"
	return os.WriteFile(systemConfPath, []byte(body), 0644)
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
	if err := os.MkdirAll(filepath.Dir(hardenedFasedNftablesPath), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(hardenedFasedNftablesPath, []byte(buildTailscaleOnlyNftablesConf()), 0644); err != nil {
		return err
	}
	if err := ensureNftablesInclude(systemNftablesConfPath, hardenedFasedNftablesPath, hardenedNftablesBackupPath); err != nil {
		return err
	}
	if err := runRootCmd(ctx, resolveSystemTool("nft"), "-f", hardenedFasedNftablesPath); err != nil {
		return err
	}
	if err := serverSystemctlSystem(ctx, "enable", "--now", "nftables"); err != nil {
		return fmt.Errorf("rules applied but persistence unverified: %w", err)
	}
	fmt.Fprintln(out, managedInboundSummary)
	return nil
}

func removeSSHHardeningConfig(ctx context.Context) bool {
	removed := false
	for _, p := range []string{fasedSSHHardeningConfPath, legacySSHHardeningConfPath} {
		if err := os.Remove(p); err == nil {
			removed = true
		}
	}
	if !removed {
		return false
	}
	sshdBin := resolveSystemTool("sshd")
	if _, err := os.Stat(sshdBin); err == nil {
		if exec.CommandContext(ctx, sshdBin, "-t").Run() != nil {
			return true
		}
	}
	if err := serverSystemctlSystem(ctx, "reload", "ssh"); err != nil {
		_ = serverSystemctlSystem(ctx, "reload", "sshd")
	}
	return true
}

func resetHardenedFirewallAndSSH(ctx context.Context) error {
	if _, err := exec.LookPath("nft"); err == nil {
		_ = exec.CommandContext(ctx, resolveSystemTool("nft"), "delete", "table", "inet", "fased_filter").Run()
	}
	if err := removeNftablesInclude(systemNftablesConfPath, hardenedFasedNftablesPath); err != nil {
		return err
	}
	removeSSHHardeningConfig(ctx)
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
		if !confirmAccessChange(ctx, os.Stdin, out) {
			return errors.New("lockdown not confirmed. Existing rules retained")
		}
		return applyTailscaleOnlyFirewall(ctx, out, errOut)
	case *reset:
		if err := resetHardenedFirewallAndSSH(ctx); err != nil {
			return err
		}
		fmt.Fprintln(out, "Removed Fased firewall and SSH hardening rules (including persistent boot config).")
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

func awaitPrivateHTTPS(ctx context.Context, origin string, probe func(context.Context, string, string) (connection.Result, error)) (connection.Result, bool) {
	// First issuance can take tens of seconds even when Serve is configured.
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		result, err := probe(ctx, origin, "")
		if ctx.Err() == nil && err == nil && result.Location == "remote" && result.Transport == "private-https" {
			return result, true
		}
		select {
		case <-ctx.Done():
			return connection.Result{}, false
		case <-time.After(2 * time.Second):
		}
	}
	return connection.Result{}, false
}
