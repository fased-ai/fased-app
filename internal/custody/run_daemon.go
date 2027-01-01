package custody

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

// RunDaemon executes the unified hardened out-of-process custody signer daemon.
// Both `fased-signer daemon` and `fased-app signer-daemon` invoke this single entrypoint,
// eliminating split-brain between the standalone signer binary and app daemon subcommand.
func RunDaemon(args []string, defaultDataDir string, out, errOut io.Writer) error {
	return runDaemon(args, defaultDataDir, out, errOut, false)
}

// RunPairedDaemon never initializes a fresh vault or accepts a caller's
// additional daemon switches. The local password minimum follows the unit.
func RunPairedDaemon(dir, app, owner, minimum string, out, errOut io.Writer) error {
	if minimum != "6" && minimum != "7" && minimum != "8" {
		return errPaperPair
	}
	return runDaemon([]string{"--data-dir=" + dir, "--socket=" + app, "--owner-socket=" + owner, "--min-owner-password=" + minimum, "--require-os-kek", "--require-owner-auth", "--forbid-mainnet-custody"}, "", out, errOut, true)
}

func runDaemon(args []string, defaultDataDir string, out, errOut io.Writer, pairedOnly bool) error {
	flags := flag.NewFlagSet("signer-daemon", flag.ContinueOnError)
	flags.SetOutput(errOut)
	dataDir := flags.String("data-dir", defaultDataDir, "private custody signer vault directory")
	socketPath := flags.String("socket", "", "Unix socket or Windows Named Pipe endpoint for typed custody IPC")
	ownerSocketPath := flags.String("owner-socket", "", "optional owner-only Unix socket or Windows Named Pipe for local/admin CLI")
	allowedUID := flags.Int("allowed-app-uid", -1, "OS peer UID permitted to connect over SO_PEERCRED (default current UID)")
	allowedUser := flags.String("allowed-app-user", "", "OS username permitted to connect over SO_PEERCRED (overrides -1)")
	ownerUID := flags.Int("owner-uid", -1, "OS peer UID permitted on --owner-socket (default current UID)")
	sockModeStr := flags.String("socket-mode", "0600", "octal Unix socket file permissions (0600 or 0660)")
	sockGroup := flags.String("socket-group", "", "optional OS group name for app socket (and its runtime dir) chgrp before serving")
	requireOSKEK := flags.Bool("require-os-kek", false, "require systemd-creds or OS keychain KEK to unwrap signer master key")
	allowInsecureDevKEK := flags.Bool("allow-insecure-dev-kek", false, "explicitly allow unsealed file-dev-only master key fallback for headless dev/CI testing (forbidden with --require-os-kek)")
	idleLockMinutes := flags.Int("idle-lock-minutes", 0, "optional automatic vault idle lock timeout in minutes (0 keeps persisted setting or disabled)")
	requireOwnerAuth := flags.Bool("require-owner-auth", false, "require in-signer owner authorization proofs for all privileged IPC actions")
	ownerBootstrapTokenFile := flags.String("owner-bootstrap-token-file", "", "optional 0600 one-time bootstrap token file permitting initial owner enrollment over app.sock while unenrolled")
	minOwnerPassword := flags.Int("min-owner-password", ownerMinPassChars, "minimum owner password length (6..8 allowed in single-UID local mode; multi-UID remote always enforces 8)")
	allowLoopbackRPC := flags.Bool("allow-loopback-rpc", false, "allow loopback http://127.0.0.1 RPC endpoints for localnet development")
	allowMainnetCustody := flags.Bool("allow-mainnet-custody", false, "opt in to non-WEN Mainnet custody signing (overridden by --forbid-mainnet-custody)")
	forbidMainnetCustody := flags.Bool("forbid-mainnet-custody", false, "hard-lock non-WEN Mainnet native custody signing off inside fased-signer (overrides vault toggle)")
	fixtureRPC := flags.Bool("fixture-rpc", false, "development-only fixture RPC mode for isolated local testing")
	parentPID := flags.Int("parent-pid", 0, "optional supervising parent PID; daemon exits cleanly if parent terminates")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*dataDir) == "" {
		return errors.New("signer daemon requires --data-dir")
	}
	if *requireOSKEK && *allowInsecureDevKEK {
		return errors.New("--allow-insecure-dev-kek cannot be combined with --require-os-kek")
	}
	if *idleLockMinutes < 0 || *idleLockMinutes > 1440 {
		return errors.New("--idle-lock-minutes must be between 0 and 1440")
	}
	isRelease := onchain.IsReleaseBuild()
	if isRelease && *allowInsecureDevKEK {
		return errors.New("--allow-insecure-dev-kek is disabled in release builds")
	}
	if isRelease && *allowLoopbackRPC {
		return errors.New("--allow-loopback-rpc is disabled in release builds")
	}
	if isRelease && *fixtureRPC {
		return errors.New("--fixture-rpc is disabled in release builds")
	}
	allowDevKEK := !isRelease && !*requireOSKEK && (*allowInsecureDevKEK || strings.TrimSpace(os.Getenv("FASED_ALLOW_INSECURE_DEV_KEK")) == "1")

	// Suppress core dumps and same-UID ptrace attachment to protect in-memory keys.
	_ = HardenProcessMemory()

	peerUID := *allowedUID
	if runtime.GOOS != "windows" {
		if strings.TrimSpace(*allowedUser) != "" && peerUID < 0 {
			u, err := user.Lookup(strings.TrimSpace(*allowedUser))
			if err != nil {
				return err
			}
			parsedUID, err := strconv.Atoi(u.Uid)
			if err != nil {
				return err
			}
			peerUID = parsedUID
		}
		if peerUID < 0 {
			peerUID = os.Getuid()
		}
	}

	socketGID := -1
	if runtime.GOOS != "windows" {
		if gName := strings.TrimSpace(*sockGroup); gName != "" {
			grp, err := user.LookupGroup(gName)
			if err != nil {
				return err
			}
			parsedGID, err := strconv.Atoi(grp.Gid)
			if err != nil {
				return err
			}
			socketGID = parsedGID
		}
	}

	parsedMode, err := strconv.ParseUint(strings.TrimSpace(*sockModeStr), 8, 32)
	if err != nil || (parsedMode != 0o600 && parsedMode != 0o660) {
		return errors.New("--socket-mode must be 0600 or 0660")
	}

	cleanDataDir := strings.TrimSpace(*dataDir)
	effectiveSocketPath := strings.TrimSpace(*socketPath)
	if effectiveSocketPath == "" {
		effectiveSocketPath = DefaultAppEndpoint(cleanDataDir)
	}

	// On Windows, Unix peer-UID isolation is unavailable across local pipes, so default
	// RequireOwnerAuth to true unless explicitly running in non-release --fixture-rpc test mode.
	effectiveRequireOwnerAuth := *requireOwnerAuth || (runtime.GOOS == "windows" && !*fixtureRPC) || (runtime.GOOS != "windows" && peerUID != os.Getuid())
	effectiveMinOwnerPass := ownerMinPassChars
	if (runtime.GOOS == "windows" || peerUID == os.Getuid()) && *minOwnerPassword >= ownerMinLocalPassChars && *minOwnerPassword < ownerMinPassChars {
		effectiveMinOwnerPass = *minOwnerPassword
	}
	path, err := PaperAuthorityPath(filepath.Join(cleanDataDir, vaultDirName))
	if err != nil {
		return err
	}
	if pairedOnly != (path != "") {
		return errPaperPair
	}
	var pair paperPair
	if path != "" {
		if !*requireOSKEK || !effectiveRequireOwnerAuth || !*forbidMainnetCustody || *allowMainnetCustody || *fixtureRPC || allowDevKEK || peerUID != os.Getuid() || (*ownerUID != -1 && *ownerUID != peerUID) || strings.TrimSpace(*ownerSocketPath) == "" || strings.TrimSpace(*ownerSocketPath) == effectiveSocketPath || parsedMode != 0600 {
			return errPaperPair
		}
		pair, err = claimPaperSigner(path, cleanDataDir)
		if err != nil {
			return err
		}
		defer pair.Close()
	}
	svc, err := NewService(Config{
		paperPair:               pair,
		DataDir:                 cleanDataDir,
		DaemonMode:              true,
		RequireOSKEK:            *requireOSKEK,
		AllowInsecureDevKEK:     allowDevKEK,
		IdleLockTimeout:         time.Duration(*idleLockMinutes) * time.Minute,
		RequireOwnerAuth:        effectiveRequireOwnerAuth,
		OwnerBootstrapTokenFile: strings.TrimSpace(*ownerBootstrapTokenFile),
		MinOwnerPassChars:       effectiveMinOwnerPass,
		AllowLoopbackRPC:        *allowLoopbackRPC,
		AllowMainnetCustody:     *allowMainnetCustody && !*forbidMainnetCustody && !*fixtureRPC,
		ForbidMainnetCustody:    *forbidMainnetCustody,
		FixtureMode:             *fixtureRPC,
		FastKDF:                 *fixtureRPC,
		SocketPath:              effectiveSocketPath,
	})
	if err != nil {
		return err
	}
	defer svc.Close()

	if !*fixtureRPC {
		if err := svc.UpgradeLegacyUnconfiguredWallets(context.Background()); err != nil {
			// Keep recovery and reveal services available. The transaction
			// rolled back and no wallet received additional permissions.
			_, _ = io.WriteString(errOut, "Mining network initialization failed. Existing wallet policies are unchanged.\n")
		}
	}

	if tokFile := strings.TrimSpace(*ownerBootstrapTokenFile); tokFile != "" {
		if has, hErr := svc.HasOwnerAuth(context.Background()); hErr == nil && has {
			_ = os.Remove(tokFile)
		}
	}

	sockSrv, err := StartSocketServerAtWithGroup(svc, effectiveSocketPath, peerUID, os.FileMode(parsedMode), socketGID)
	if err != nil {
		return err
	}
	var ownerSockSrv *SocketServer
	if strings.TrimSpace(*ownerSocketPath) != "" {
		oUID := *ownerUID
		if oUID < 0 {
			oUID = os.Getuid()
		}
		ownerSockSrv, err = StartOwnerSocketServerAt(svc, strings.TrimSpace(*ownerSocketPath), oUID, 0o600)
		if err != nil {
			_ = sockSrv.Close(context.Background())
			return err
		}
	}

	// Signal systemd Type=notify readiness once sockets are bound, chowned, and serving.
	sdNotifyReady()

	sec, _ := svc.SecurityStatus(context.Background())
	_ = json.NewEncoder(out).Encode(map[string]any{
		"status":            "listening",
		"socket":            sockSrv.SocketPath(),
		"ownerSocket":       strings.TrimSpace(*ownerSocketPath),
		"allowedPeerUid":    peerUID,
		"kekProtection":     sec.KEKProtection,
		"ownerAuthEnforced": sec.OwnerAuthEnforced,
		"passkeyCount":      sec.PasskeyCount,
		"pid":               os.Getpid(),
	})

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *parentPID > 0 {
		go watchParentExit(sigCtx, *parentPID, stop)
	}
	<-sigCtx.Done()

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if ownerSockSrv != nil {
		_ = ownerSockSrv.Close(shutCtx)
	}
	_ = sockSrv.Close(shutCtx)
	return svc.Close()
}
