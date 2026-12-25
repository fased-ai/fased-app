package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/connection"
	"github.com/fased-ai/fased-app/internal/core"
)

var pairHardenedReexec = execPairAsHardenedUser

func hasDataDirFlag(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--data-dir" || a == "-data-dir" {
			if i+1 < len(args) {
				return args[i+1], true
			}
			return "", true
		}
		if strings.HasPrefix(a, "--data-dir=") {
			return strings.TrimPrefix(a, "--data-dir="), true
		}
		if strings.HasPrefix(a, "-data-dir=") {
			return strings.TrimPrefix(a, "-data-dir="), true
		}
	}
	return "", false
}

func resolveHardenedPairDelegation(args []string) (dataDir string, childArgs []string, shouldDelegate bool) {
	if runtime.GOOS != "linux" {
		return "", nil, false
	}
	var cfg serverConfig
	found := false
	if hardenedServerConfigDir != "" {
		if raw, err := readRootServerConfigBytes(filepath.Join(hardenedServerConfigDir, serverConfigFile)); err == nil {
			if json.Unmarshal(raw, &cfg) == nil && cfg.Hardened && cfg.DataDir != "" {
				found = true
			}
		}
	}
	if !found {
		if _, statErr := os.Stat(filepath.Join(hardenedDefaultSystemdDir, hardenedAppUnitName)); statErr == nil {
			cfg = serverConfig{Hardened: true, DataDir: hardenedDefaultAppDataDir}
			found = true
		}
	}
	if !found {
		return "", nil, false
	}

	flagDir, hasFlag := hasDataDirFlag(args)
	if hasFlag {
		absFlag, _ := filepath.Abs(flagDir)
		absCfg, _ := filepath.Abs(cfg.DataDir)
		if absFlag != absCfg {
			return "", nil, false
		}
	}

	sub := ""
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}
	outArgs := []string{"pair"}
	if sub != "" {
		outArgs = append(outArgs, sub)
	}
	if !hasFlag {
		outArgs = append(outArgs, "--data-dir", cfg.DataDir)
	}
	outArgs = append(outArgs, rest...)
	return cfg.DataDir, outArgs, true
}

func pairCommand(args []string, out, errOut io.Writer) error {
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		if dataDir, childArgs, ok := resolveHardenedPairDelegation(args); ok {
			exePath, exeErr := os.Executable()
			if exeErr != nil {
				return exeErr
			}
			return pairHardenedReexec(exePath, dataDir, childArgs, os.Stdin, out, errOut)
		}
	}
	sub := "issue"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}
	base, err := defaultDir()
	if err != nil {
		return err
	}
	switch sub {
	case "issue":
		return pairIssueCommand(rest, base, out, errOut)
	case "list":
		return pairListCommand(rest, base, out, errOut)
	case "revoke":
		return pairRevokeCommand(rest, base, out, errOut)
	default:
		return errors.New("usage: fased-app pair [list|revoke] [options]")
	}
}

var sshLoginName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*[$]?$`)

func sshTunnelCommand(listenURL string) string {
	u, err := url.Parse(listenURL)
	if err != nil {
		return ""
	}
	target, port, err := validateLoopbackListen(u.Host)
	if err != nil {
		return ""
	}
	login := strings.TrimSpace(os.Getenv("SUDO_USER"))
	if login == "" {
		if cur, e := user.Current(); e == nil {
			login = cur.Username
		}
	}
	if !sshLoginName.MatchString(login) || login == "fased-app" || login == "fased-signer" {
		login = "ADMIN"
	}
	host, _ := os.Hostname()
	if !sshLoginName.MatchString(host) {
		host = "SERVER"
	}
	opt := ""
	if fields := strings.Fields(os.Getenv("SSH_CONNECTION")); len(fields) == 4 {
		if ip := net.ParseIP(fields[2]); ip != nil && !ip.IsUnspecified() {
			host = ip.String()
		}
		if n, e := strconv.ParseUint(fields[3], 10, 16); e == nil && n != 0 && n != 22 {
			opt = fmt.Sprintf(" -p %d", n)
		}
	}
	return fmt.Sprintf("ssh -N -L %s:%s -o ExitOnForwardFailure=yes%s %s@%s", net.JoinHostPort(u.Hostname(), strconv.Itoa(port)), target, opt, login, host)
}

func printTunnelInstructions(out io.Writer, command, origin string) {
	fmt.Fprintln(out, "On your computer, verify the SSH login, host and port against your working SSH connection. Replace ADMIN or SERVER if shown.")
	fmt.Fprintf(out, "SSH:   %s\n", command)
	fmt.Fprintln(out, "Leave the tunnel open. If the port is busy, resolve the conflict before opening Fased.")
	fmt.Fprintln(out, "Open the one-time link privately on that computer. Set and confirm your Owner Password in Fased (at least 8 characters).")
	if u, err := url.Parse(origin); err == nil && u.Scheme == "http" {
		if _, _, err := validateLoopbackListen(u.Host); err == nil {
			fmt.Fprintf(out, "Return with the tunnel open: http://%s/\n", u.Host)
		}
	}
	fmt.Fprintln(out, "Never save the setup link. For another link use Settings > Security > Devices > Add device.")
}

func pairIssueCommand(args []string, defaultDataDir string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("pair", flag.ContinueOnError)
	f.SetOutput(errOut)
	dir := f.String("data-dir", defaultDataDir, "private instance state directory")
	origin := f.String("origin", "", "optional browser origin override")
	label := f.String("label", "", "optional device label")
	ttl := f.Duration("ttl", core.DefaultPairingLifetime, "pairing code lifetime (max 30m)")
	noQR := f.Bool("no-qr", false, "omit terminal QR code")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *ttl <= 0 || *ttl > core.MaxPairingLifetime {
		return errors.New("pairing TTL must be between 1s and 30m")
	}
	if *origin != "" {
		normalized, err := connection.Origin(*origin)
		if err != nil {
			return err
		}
		*origin = normalized
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var (
		codeID          string
		code            string
		resolvedLabel   string
		expiresAt       time.Time
		instanceID      string
		publicOrigin    string
		remoteTransport string
		endpointURL     string
	)

	client, err := core.NewClient(ctx, *dir)
	if err == nil {
		defer client.Close()
		var res struct {
			ID              string    `json:"id"`
			Code            string    `json:"code"`
			Label           string    `json:"label"`
			ExpiresAt       time.Time `json:"expiresAt"`
			InstanceID      string    `json:"instanceId"`
			PublicOrigin    string    `json:"publicOrigin"`
			RemoteTransport string    `json:"remoteTransport"`
		}
		req := struct {
			Label      string `json:"label,omitempty"`
			TTLSeconds int    `json:"ttlSeconds"`
		}{
			Label:      *label,
			TTLSeconds: int(ttl.Seconds()),
		}
		if e := client.Do(ctx, http.MethodPost, "/api/v1/auth/pair/issue", req, &res); e != nil {
			return e
		}
		codeID = res.ID
		code = res.Code
		resolvedLabel = res.Label
		expiresAt = res.ExpiresAt
		instanceID = res.InstanceID
		publicOrigin = res.PublicOrigin
		remoteTransport = res.RemoteTransport
		endpointURL = client.Endpoint.URL
	} else if errors.Is(err, core.ErrCoreUnavailable) {
		setupLock, lockErr := core.LockOwnerSetup(*dir)
		if lockErr != nil {
			return lockErr
		}
		defer setupLock.Close()
		store, storeErr := core.OpenStore(*dir)
		if storeErr != nil {
			return storeErr
		}
		defer store.Close()
		issued, issueErr := store.IssuePairingCode(ctx, *label, *ttl)
		if issueErr != nil {
			return issueErr
		}
		codeID = issued.ID
		code = issued.Code
		resolvedLabel = issued.Label
		expiresAt = issued.ExpiresAt
		instanceID = store.Health().InstanceID
		endpointURL = "http://127.0.0.1:7331"
	} else {
		return err
	}

	useOrigin := *origin
	if useOrigin == "" {
		useOrigin = publicOrigin
	}
	if useOrigin == "" {
		useOrigin = endpointURL
	}
	pairURL, err := connection.OwnerPairURL(useOrigin, instanceID, code)
	if err != nil {
		return err
	}

	sshCmd := ""
	if remoteTransport == "ssh" || (publicOrigin == "" && (strings.HasPrefix(useOrigin, "http://127.0.0.1:") || strings.HasPrefix(useOrigin, "http://localhost:"))) {
		sshCmd = sshTunnelCommand(useOrigin)
	}

	if *jsonOut {
		payload := map[string]any{
			"id":         codeID,
			"code":       code,
			"url":        pairURL,
			"instanceId": instanceID,
			"expiresAt":  expiresAt,
		}
		if resolvedLabel != "" {
			payload["label"] = resolvedLabel
		}
		if remoteTransport != "" {
			payload["remoteTransport"] = remoteTransport
		}
		if sshCmd != "" {
			payload["sshCommand"] = sshCmd
		}
		return json.NewEncoder(out).Encode(payload)
	}

	if !*noQR {
		if qr, qrErr := RenderQR(pairURL); qrErr == nil {
			fmt.Fprintln(out, qr)
		}
	}
	if sshCmd != "" {
		printTunnelInstructions(out, sshCmd, useOrigin)
	}
	fmt.Fprintf(out, "Link:  %s\n", pairURL)
	fmt.Fprintf(out, "Code:  %s\n", code)
	fmt.Fprintf(out, "Valid: %s\n", expiresAt.Local().Format(time.RFC3339))
	return nil
}

func pairListCommand(args []string, defaultDataDir string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("pair list", flag.ContinueOnError)
	f.SetOutput(errOut)
	dir := f.String("data-dir", defaultDataDir, "private instance state directory")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var devices []core.PairedDevice
	client, err := core.NewClient(ctx, *dir)
	if err == nil {
		defer client.Close()
		var res struct {
			Devices []core.PairedDevice `json:"devices"`
		}
		if e := client.Do(ctx, http.MethodGet, "/api/v1/auth/pair/manage", nil, &res); e != nil {
			return e
		}
		devices = res.Devices
	} else if errors.Is(err, core.ErrCoreUnavailable) {
		setupLock, lockErr := core.LockOwnerSetup(*dir)
		if lockErr != nil {
			return lockErr
		}
		defer setupLock.Close()
		store, storeErr := core.OpenStore(*dir)
		if storeErr != nil {
			return storeErr
		}
		defer store.Close()
		devices, _, err = store.ListPairedDevices(ctx, "")
		if err != nil {
			return err
		}
	} else {
		return err
	}

	if *jsonOut {
		if devices == nil {
			devices = []core.PairedDevice{}
		}
		return json.NewEncoder(out).Encode(map[string]any{"devices": devices})
	}
	if len(devices) == 0 {
		fmt.Fprintln(out, "No active paired devices.")
		return nil
	}
	for _, d := range devices {
		transport := d.Transport
		if transport == "" {
			transport = "remote"
		}
		fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", d.ID, d.Label, transport, d.CreatedAt.Local().Format(time.RFC3339))
	}
	return nil
}

func pairRevokeCommand(args []string, defaultDataDir string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("pair revoke", flag.ContinueOnError)
	f.SetOutput(errOut)
	dir := f.String("data-dir", defaultDataDir, "private instance state directory")
	all := f.Bool("all", false, "revoke every active paired device")
	if err := f.Parse(args); err != nil {
		return err
	}
	deviceID := ""
	if !*all {
		if f.NArg() != 1 {
			return errors.New("usage: fased-app pair revoke [--data-dir DIR] [--all | DEVICE_ID]")
		}
		deviceID = strings.TrimSpace(f.Arg(0))
		if deviceID == "" {
			return errors.New("device ID required")
		}
	} else if f.NArg() != 0 {
		return errors.New("cannot pass a device ID with --all")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var revoked int
	client, err := core.NewClient(ctx, *dir)
	if err == nil {
		defer client.Close()
		action := "revoke"
		if *all {
			action = "revoke-all"
		}
		var res struct {
			Revoked int `json:"revoked"`
		}
		req := struct {
			Action   string `json:"action"`
			DeviceID string `json:"deviceId,omitempty"`
		}{Action: action, DeviceID: deviceID}
		if e := client.Do(ctx, http.MethodPost, "/api/v1/auth/pair/manage", req, &res); e != nil {
			return e
		}
		revoked = res.Revoked
	} else if errors.Is(err, core.ErrCoreUnavailable) {
		setupLock, lockErr := core.LockOwnerSetup(*dir)
		if lockErr != nil {
			return lockErr
		}
		defer setupLock.Close()
		store, storeErr := core.OpenStore(*dir)
		if storeErr != nil {
			return storeErr
		}
		defer store.Close()
		if *all {
			revoked, err = store.RevokeAllPairedDevices(ctx)
			if err != nil {
				return err
			}
		} else {
			if err = store.RevokePairedDevice(ctx, deviceID); err != nil {
				return err
			}
			revoked = 1
		}
	} else {
		return err
	}
	fmt.Fprintf(out, "Revoked %d paired device(s).\n", revoked)
	return nil
}
