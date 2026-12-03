package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	fasedapp "github.com/fased-ai/fased-app"
	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/localinstall"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
	"golang.org/x/term"
)

func main() {
	applyRestrictiveUmask()
	err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fased-app:", err)
		if errors.Is(err, core.ErrCoreUnavailable) {
			os.Exit(75)
		}
		if errors.Is(err, core.ErrUnauthorized) {
			os.Exit(77)
		}
		os.Exit(1)
	}
}
func printCLIHelp(out io.Writer) {
	fmt.Fprint(out, `Fased Unified Trading OS

Usage:
  fased <command> [options]

Core commands:
  serve       Run the local Fased Core server in the foreground
  service     Manage the background service (install|start|stop|restart|status|uninstall)
  update      Check for and apply verified updates (including 'update self')
  uninstall   Remove the Fased service and binaries (--purge deletes state)
  version     Print installed Fased version (--json)

Additional commands:
  open, status, doctor, pair, connect, server, backup, restore, wallet, tasks, signer-daemon
`)
}

func run(args []string, in *os.File, out, errOut io.Writer) error {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		printCLIHelp(out)
		return nil
	}
	if len(args) > 0 && (args[0] == "private-ingress-capability" || args[0] == "private-ingress-check") {
		return privateIngressCommand(args, out)
	}
	if len(args) > 0 && args[0] == "update" {
		return ordinaryUpdateCommand(args[1:], in, out, errOut)
	}
	if len(args) > 0 && args[0] == "connect" {
		return connectCommand(args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "pair" {
		return pairCommand(args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "server" {
		return serverCommand(args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "doctor" {
		return doctorCommand(args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "backup" || args[0] == "restore") {
		return stateBackupCommand(args[0], args[1:], out, errOut)
	}
	if len(args) > 1 && args[0] == "updates" && args[1] == "preferences" {
		return updatePreferencesCommand(args[2:], in, out, errOut)
	}
	if len(args) > 0 && args[0] == "update-preferences" {
		return updatePreferencesCommand(args[1:], in, out, errOut)
	}
	if len(args) > 0 && args[0] == "update-status" {
		return updateStatusCommand(args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "updates" {
		return updatesCommand(args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "ai-connection" {
		return aiConnectionCommand(args[1:], in, out, errOut)
	}
	if len(args) > 0 && args[0] == "tasks" {
		return tasksCommand(args[1:], in, out, errOut)
	}
	if len(args) > 0 && args[0] == "wallet" {
		return walletCommand(args[1:], in, out, errOut)
	}
	if len(args) > 0 && args[0] == "signer-daemon" {
		return signerDaemonCommand(args[1:], out, errOut)
	}
	if len(args) == 0 {
		return errors.New("usage: fased-app serve|service|update|uninstall|version [options]")
	}
	if args[0] == "install" || args[0] == "uninstall" || args[0] == "service" || args[0] == "open" {
		return hostCommand(args, out, errOut)
	}
	if args[0] == "access" {
		return accessCommand(args[1:], out, errOut)
	}
	if args[0] == "recover" {
		return recoverCommand(args[1:], in, out, errOut)
	}
	if args[0] == "version" {
		if len(args) == 2 && args[1] == "--json" {
			return json.NewEncoder(out).Encode(map[string]any{"version": core.Version, "stateSchema": core.StateSchema, "maintenanceProtocol": 1})
		}
		if len(args) != 1 {
			return errors.New("usage: fased-app version [--json]")
		}
		fmt.Fprintln(out, core.Version)
		return nil
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(errOut)
	dirDefault, err := defaultDir()
	if err != nil {
		return err
	}
	dir := flags.String("data-dir", dirDefault, "private instance state directory")
	instanceLocation := flags.String("instance-location", "local", "runtime host profile set by installation: local or remote")
	listen := flags.String("listen", "127.0.0.1:7331", "loopback listener")
	researchOrigin := flags.String("wen-research-origin", "", "optional local read-only Kraken research service")
	publicOrigin := flags.String("public-origin", "", "exact private HTTPS origin behind a trusted local proxy")
	remoteTransport := flags.String("remote-transport", "", "remote ingress transport: tailscale, cloudflare, domain, proxy, or ssh")
	requireSandbox := flags.Bool("require-sandbox", false, "require installed Linux mount isolation before starting")
	requirePassword := flags.Bool("require-password", false, "require explicit owner password instead of instant Local browser entry")
	installationRoot := flags.String("installation-root", "", "immutable installed application directory")
	custodySocket := flags.String("custody-socket", "", "Unix socket path of isolated out-of-process fased-signer daemon")
	custodyOwnerSocket := flags.String("custody-owner-socket", "", "optional Local-only owner Unix socket path of fased-signer for initial local owner auth enrollment")
	allowLiveCustody := flags.Bool("allow-live-custody", false, "explicitly enable Mainnet-Beta native Custody V2 signing & broadcast (default false)")
	allowLoopbackRPC := flags.Bool("allow-loopback-rpc", strings.TrimSpace(os.Getenv("FASED_ALLOW_LOOPBACK_RPC")) == "1", "development/CI-only flag allowing loopback http://127.0.0.1 Solana RPC URLs")
	allowInsecureDevKEK := flags.Bool("allow-insecure-dev-kek", strings.TrimSpace(os.Getenv("FASED_ALLOW_INSECURE_DEV_KEK")) == "1", "development/CI-only flag allowing local signer-daemon plaintext KEK fallback when OS keychain is unavailable")
	passwordStdin := flags.Bool("password-stdin", false, "read password from stdin instead of a terminal")
	privateProofStdin := flags.Bool("private-proof-stdin", false, "verify a private Tailscale connection through owner IPC")
	aiFixture := flags.Bool("ai-fixture", false, "development-only in-process provider fixtures; test credentials only, no live API")
	sessionFixture := flags.Bool("session-fixture", false, "development-only bounded shadow session fixtures; no model, market or wallet")
	interactive := flags.Bool("interactive", false, "walk through setup in the terminal")
	host := flags.String("host", "", "setup deployment preference: local or vps")
	wallet := flags.String("wallet-mode", "", "setup wallet preference: skip, watch, external, automation")
	provider := flags.String("provider", "", "setup AI preference: none, openai, anthropic, xai")
	executionProfile := flags.String("execution-profile", venuecrypto.ExecutionProfileOff, "Stage 4 non-WEN execution profile: off, testnet, or mainnet-capped")
	agentVaultID := flags.String("agent-vault-id", "", "optional typed AgentVault ID for Stage 4 testnet or mainnet-capped execution")
	solanaDevnetRPC := flags.String("solana-devnet-rpc", "", "optional HTTPS Solana Devnet JSON-RPC endpoint for Stage 4 rehearsal")
	solanaMainnetRPC := flags.String("solana-mainnet-rpc", "", "optional HTTPS Solana Mainnet-Beta JSON-RPC endpoint for Stage 4 mainnet-capped execution")
	confirmMainnetCapped := flags.Bool("confirm-mainnet-capped", false, "explicit owner confirmation required for --execution-profile=mainnet-capped")
	mainnetMaxOrderMicroUSD := flags.Uint64("mainnet-max-order-micro-usd", 0, "per-order ceiling in micro-USD (<= 250000000 = $250) for mainnet-capped")
	mainnetMaxDailyMicroUSD := flags.Uint64("mainnet-max-daily-micro-usd", 0, "daily spend ceiling in micro-USD (<= 1000000000 = $1000) for mainnet-capped")
	if err = flags.Parse(args[1:]); err != nil {
		return err
	}
	if *executionProfile != venuecrypto.ExecutionProfileOff && *executionProfile != venuecrypto.ExecutionProfileTestnet && *executionProfile != venuecrypto.ExecutionProfileMainnetCapped {
		return errors.New("execution profile must be off, testnet, or mainnet-capped")
	}
	if *executionProfile != venuecrypto.ExecutionProfileMainnetCapped && (*confirmMainnetCapped || *mainnetMaxOrderMicroUSD != 0 || *mainnetMaxDailyMicroUSD != 0) {
		return errors.New("--confirm-mainnet-capped and --mainnet-max-*-micro-usd require --execution-profile=mainnet-capped")
	}
	if *agentVaultID != "" && *executionProfile == venuecrypto.ExecutionProfileOff {
		return errors.New("--agent-vault-id requires --execution-profile=testnet or mainnet-capped")
	}
	if *solanaDevnetRPC != "" && *executionProfile != venuecrypto.ExecutionProfileTestnet {
		return errors.New("--solana-devnet-rpc requires --execution-profile=testnet")
	}
	if *solanaMainnetRPC != "" && *executionProfile != venuecrypto.ExecutionProfileMainnetCapped {
		return errors.New("--solana-mainnet-rpc requires --execution-profile=mainnet-capped")
	}
	if *executionProfile == venuecrypto.ExecutionProfileTestnet && (args[0] != "serve" || *sessionFixture || *aiFixture) {
		return errors.New("--execution-profile=testnet requires serve with no development fixture modes")
	}
	var mainnetPolicy venuecrypto.MainnetCappedPolicy
	if *executionProfile == venuecrypto.ExecutionProfileMainnetCapped {
		if args[0] != "serve" || *sessionFixture || *aiFixture {
			return errors.New("--execution-profile=mainnet-capped requires serve with no development fixture modes")
		}
		if *agentVaultID == "" {
			return errors.New("--execution-profile=mainnet-capped requires --agent-vault-id")
		}
		mainnetPolicy = venuecrypto.MainnetCappedPolicy{
			Confirmed:        *confirmMainnetCapped,
			MaxOrderMicroUSD: *mainnetMaxOrderMicroUSD,
			MaxDailyMicroUSD: *mainnetMaxDailyMicroUSD,
		}
		if err = mainnetPolicy.Validate(); err != nil {
			return err
		}
	}
	if *instanceLocation != "local" && *instanceLocation != "remote" {
		return errors.New("instance location must be local or remote")
	}
	if strings.TrimSpace(*custodyOwnerSocket) != "" && *instanceLocation != "local" {
		return errors.New("--custody-owner-socket is only allowed when --instance-location=local")
	}
	if *remoteTransport != "" {
		if args[0] != "serve" || *instanceLocation != "remote" {
			return errors.New("--remote-transport requires serve --instance-location remote")
		}
		switch *remoteTransport {
		case "tailscale", "cloudflare", "domain", "proxy", "ssh":
		default:
			return errors.New("--remote-transport must be tailscale, cloudflare, domain, proxy, or ssh")
		}
	}
	if *privateProofStdin && args[0] != "status" {
		return errors.New("private access proof requires status")
	}
	installedProviderFixture := *aiFixture && *requireSandbox && *installationRoot != "" && *researchOrigin == "" && *instanceLocation == "local" && *publicOrigin == ""
	if (*aiFixture && !installedProviderFixture || *sessionFixture) && *instanceLocation != "local" {
		return errors.New("development fixtures are local-only")
	}
	if *sessionFixture && (args[0] != "serve" || *aiFixture || *requireSandbox || *publicOrigin != "" || *researchOrigin != "") {
		return errors.New("session fixture is a standalone serve-only option; no AI, signer or external research")
	}
	if *researchOrigin != "" && (args[0] != "serve" || *aiFixture || *requireSandbox) {
		return errors.New("research service is a standalone serve-only read option")
	}
	if *aiFixture && args[0] != "serve" {
		return errors.New("AI fixture is a serve-only development option")
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *interactive && (*host != "" || *wallet != "" || *provider != "") {
		return errors.New("choose interactive setup or explicit preference flags so every saved choice is reviewed")
	}
	// Interactive owner input has no expiry. Each API request has its own bounded timeout.
	ctx := context.Background()
	switch args[0] {
	case "serve":
		ownerUID := 0
		if runtime.GOOS != "windows" {
			if err = validateRuntimeUID(os.Getuid(), os.Geteuid()); err != nil {
				return err
			}
		}
		if *requireSandbox {
			if err = localinstall.CheckSandbox(*installationRoot, *dir); err != nil {
				return err
			}
		}
		if *requireSandbox && *installationRoot != "" {
			if err = localinstall.CheckProviderFixture(localinstall.Paths{Root: *installationRoot, Data: *dir}, installedProviderFixture); err != nil {
				return err
			}
		}
		if *sessionFixture {
			server, e := core.StartSessionFixture(context.Background(), *dir, *listen, fasedapp.UI())
			if e != nil {
				return e
			}
			server.ConfigureRequirePassword(*requirePassword)
			return serveStarted(server, out)
		}
		if *aiFixture && !installedProviderFixture {
			if *requireSandbox || *publicOrigin != "" {
				return errors.New("AI fixture requires a standalone local development core")
			}
			return serveAgentFixture(*dir, *listen, *requirePassword, *custodySocket, out)
		}
		source := ""
		if *requireSandbox && *installationRoot != "" {
			source = "local"
		}
		return serveInstalledRuntimeWithStage4(*installationRoot, *dir, *listen, *publicOrigin, *researchOrigin, *instanceLocation, *remoteTransport, source, ownerUID, installedProviderFixture, *requirePassword, *allowLiveCustody, *allowLoopbackRPC, *allowInsecureDevKEK, *custodySocket, *custodyOwnerSocket, out, core.TestnetExecutionConfig{
			Profile:          *executionProfile,
			MainnetPolicy:    mainnetPolicy,
			AgentVaultID:     *agentVaultID,
			SolanaDevnetRPC:  *solanaDevnetRPC,
			SolanaMainnetRPC: *solanaMainnetRPC,
		})
	case "setup-link":
		return ownerSetupLink(ctx, *dir, *publicOrigin, out)
	case "claim-code":
		setupLock, err := core.LockOwnerSetup(*dir)
		if err != nil {
			return err
		}
		defer setupLock.Close()
		store, err := core.OpenStore(*dir)
		if err != nil {
			return err
		}
		defer store.Close()
		code, err := store.IssueClaimCode(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, code.Code)
		fmt.Fprintln(errOut, "One-use owner claim code; expires in 15 minutes. Enter it only in this instance's private UI.")
		return nil
	case "status", "claim", "login", "logout", "setup":
	default:
		return errors.New("unknown command")
	}
	client, err := core.NewClient(ctx, *dir)
	if err != nil {
		return err
	}
	defer client.Close()
	switch args[0] {
	case "status":
		if *privateProofStdin {
			if in == nil {
				return errors.New("private access proof input required")
			}
			data, readErr := io.ReadAll(io.LimitReader(in, 1025))
			if readErr != nil || len(data) > 1024 {
				return errors.New("bounded private access proof required")
			}
			var request core.PrivateAccessProofRequest
			decoder := json.NewDecoder(strings.NewReader(string(data)))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF || request.Validate() != nil {
				return errors.New("one private access proof request required")
			}
			var proof core.PrivateAccessProof
			if err = client.Do(ctx, http.MethodPost, "/api/v1/private-access/control", request, &proof); err != nil {
				return err
			}
			return json.NewEncoder(out).Encode(proof)
		}
		var health core.Health
		if err = client.Do(ctx, http.MethodGet, "/api/v1/health", nil, &health); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(health)
	case "claim", "login":
		code := ""
		if args[0] == "claim" {
			if *passwordStdin || !term.IsTerminal(int(in.Fd())) {
				return errors.New("owner claim requires a terminal; use the private UI for browser setup")
			}
			fmt.Fprint(errOut, "One-use claim code: ")
			secret, err := term.ReadPassword(int(in.Fd()))
			fmt.Fprintln(errOut)
			if err != nil {
				return errors.New("cannot read claim code")
			}
			code = strings.TrimSpace(string(secret))
		}
		var password string
		if *passwordStdin {
			line, err := bufio.NewReader(io.LimitReader(in, 1026)).ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				return errors.New("cannot read password")
			}
			password = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		} else {
			if !term.IsTerminal(int(in.Fd())) {
				return errors.New("use a terminal or explicit --password-stdin; passwords are never accepted as arguments")
			}
			fmt.Fprint(errOut, "Owner password: ")
			data, err := term.ReadPassword(int(in.Fd()))
			fmt.Fprintln(errOut)
			if err != nil {
				return errors.New("cannot read terminal password")
			}
			password = string(data)
		}
		if args[0] == "claim" {
			fmt.Fprint(errOut, "Confirm owner password: ")
			confirmation, err := term.ReadPassword(int(in.Fd()))
			fmt.Fprintln(errOut)
			if err != nil || string(confirmation) != password {
				return errors.New("password confirmation does not match")
			}
			err = client.Claim(ctx, code, password)
		} else {
			err = client.Login(ctx, password)
		}
		if err != nil {
			return err
		}
		if err = client.SaveSession(*dir); err != nil {
			return err
		}
		fmt.Fprintln(out, "CLI authenticated. No wallet authority was granted.")
		return nil
	}
	if err = client.LoadSession(ctx, *dir); err != nil {
		return err
	}
	if args[0] == "logout" {
		if err = client.Do(ctx, http.MethodPost, "/api/v1/auth/logout", struct{}{}, nil); err != nil {
			return err
		}
		_ = os.Remove(filepath.Join(*dir, "cli-session.json"))
		fmt.Fprintln(out, "CLI logged out.")
		return nil
	}
	var setup core.SetupRecord
	if err = client.Do(ctx, http.MethodGet, "/api/v1/setup", nil, &setup); err != nil {
		return err
	}
	if *interactive {
		if !term.IsTerminal(int(in.Fd())) {
			return errors.New("interactive setup requires a terminal")
		}
		if err = setupWizard(bufio.NewReader(in), errOut, &setup.Settings); err != nil {
			return err
		}
	}
	if *host != "" {
		setup.Settings.Host = *host
	}
	if *wallet != "" {
		setup.Settings.WalletMode = *wallet
	}
	if *provider != "" {
		setup.Settings.Provider = *provider
	}
	if *interactive || *host != "" || *wallet != "" || *provider != "" {
		if err = setup.Settings.Validate(); err != nil {
			return err
		}
		var updated core.SetupRecord
		if err = client.Do(ctx, http.MethodPut, "/api/v1/setup", setup, &updated); err != nil {
			return err
		}
		setup = updated
	}
	return json.NewEncoder(out).Encode(setup)
}
func defaultDir() (string, error) {
	return core.DefaultDataDir()
}
func validateRuntimeUID(uid, euid int) error {
	if uid == 0 || euid == 0 || uid != euid {
		return errors.New("fased-app serve must run as an unprivileged user")
	}
	return nil
}
func serve(dir, listen, publicOrigin string, out io.Writer) error {
	return serveWithResearch(dir, listen, publicOrigin, "", out)
}
func serveWithResearch(dir, listen, publicOrigin, researchOrigin string, out io.Writer) error {
	return serveRuntime(dir, listen, publicOrigin, researchOrigin, "local", 0, out)
}
func serveRuntime(dir, listen, publicOrigin, researchOrigin, location string, ownerUID int, out io.Writer) error {
	return serveInstalledRuntime(dir, listen, publicOrigin, researchOrigin, location, "", ownerUID, out)
}

func serveInstalledRuntime(dir, listen, publicOrigin, researchOrigin, location, source string, ownerUID int, out io.Writer) error {
	return serveInstalledRuntimeAt("", dir, listen, publicOrigin, researchOrigin, location, source, ownerUID, out)
}
func serveInstalledRuntimeAt(installationRoot, dir, listen, publicOrigin, researchOrigin, location, source string, ownerUID int, out io.Writer) error {
	return serveInstalledRuntimeWithProviderFixture(installationRoot, dir, listen, publicOrigin, researchOrigin, location, source, ownerUID, false, out)
}
func serveInstalledRuntimeWithProviderFixture(installationRoot, dir, listen, publicOrigin, researchOrigin, location, source string, ownerUID int, fixture bool, out io.Writer) error {
	return serveInstalledRuntimeWithOptions(installationRoot, dir, listen, publicOrigin, researchOrigin, location, source, ownerUID, fixture, false, out)
}
func serveInstalledRuntimeWithOptions(installationRoot, dir, listen, publicOrigin, researchOrigin, location, source string, ownerUID int, fixture, requirePassword bool, out io.Writer) error {
	return serveInstalledRuntimeWithTransport(installationRoot, dir, listen, publicOrigin, researchOrigin, location, "", source, ownerUID, fixture, requirePassword, out)
}
func serveInstalledRuntimeWithTransport(installationRoot, dir, listen, publicOrigin, researchOrigin, location, remoteTransport, source string, ownerUID int, fixture, requirePassword bool, out io.Writer) error {
	return serveInstalledRuntimeWithStage4(installationRoot, dir, listen, publicOrigin, researchOrigin, location, remoteTransport, source, ownerUID, fixture, requirePassword, false, false, false, "", "", out, core.TestnetExecutionConfig{})
}

func serveInstalledRuntimeWithStage4(installationRoot, dir, listen, publicOrigin, researchOrigin, location, remoteTransport, source string, ownerUID int, fixture, requirePassword, allowLiveCustody, allowLoopbackRPC, allowInsecureDevKEK bool, custodySocket, custodyOwnerSocket string, out io.Writer, stage4Cfg core.TestnetExecutionConfig) error {
	start := core.Start
	if fixture {
		if installationRoot == "" || source != location || (source != "local" && source != "remote") || researchOrigin != "" {
			return errors.New("provider fixture requires its validated app-only installation")
		}
		start = core.StartInstalledProviderFixture
	}
	server, err := start(context.Background(), dir, listen, publicOrigin, fasedapp.UI())
	if err != nil {
		return err
	}
	var localSigner *localSignerSupervisor
	cleanupSigner := func() {
		if localSigner != nil {
			_ = localSigner.Close()
			localSigner = nil
		}
	}
	if strings.TrimSpace(custodySocket) != "" {
		server.ConfigureCustodySocket(custodySocket)
		if location == "local" && strings.TrimSpace(custodyOwnerSocket) != "" {
			server.ConfigureCustodyOwnerSocket(custodyOwnerSocket)
		}
	} else if location == "local" && !fixture {
		supCtx, supCancel := context.WithTimeout(context.Background(), 10*time.Second)
		sup, sErr := startLocalSignerSupervisor(supCtx, dir, localSignerOptions{
			AllowInsecureDevKEK: allowInsecureDevKEK,
			AllowLoopbackRPC:    allowLoopbackRPC,
			AllowMainnetCustody: allowLiveCustody || stage4Cfg.Profile == venuecrypto.ExecutionProfileMainnetCapped,
		})
		supCancel()
		if sErr != nil {
			if errors.Is(sErr, custody.ErrProtectedKEKUnavailable) {
				// Keep core health, chat, updates, and recovery available while custody fails closed.
				server.ConfigureCustodyUnavailable(sErr.Error())
			} else {
				_ = server.Close(context.Background())
				return sErr
			}
		} else {
			localSigner = sup
			server.ConfigureCustodySocket(sup.AppEndpoint())
			server.ConfigureCustodyOwnerSocket(sup.OwnerEndpoint())
		}
	}
	if allowLiveCustody || stage4Cfg.Profile == venuecrypto.ExecutionProfileMainnetCapped {
		server.Store.ConfigureLiveCustody(true)
	}
	if err = server.ConfigureConnectionWithTransport(location, remoteTransport, ownerUID); err == nil {
		server.ConfigureRequirePassword(requirePassword)
		err = server.ConfigureInstallationSource(source)
	}
	if err == nil && researchOrigin != "" {
		err = errors.New("legacy WEN research service is retired")
	}
	if err == nil && (stage4Cfg.Profile == venuecrypto.ExecutionProfileTestnet || stage4Cfg.Profile == venuecrypto.ExecutionProfileMainnetCapped) {
		err = server.ConfigureTestnetExecution(context.Background(), stage4Cfg)
	}
	if err != nil {
		cleanupSigner()
		_ = server.Close(context.Background())
		return err
	}
	defer cleanupSigner()
	return serveStarted(server, out)
}
func serveAgentFixture(dir, listen string, requirePassword bool, custodySocket string, out io.Writer) error {
	server, err := core.StartAgentFixture(context.Background(), dir, listen, "", fasedapp.UI())
	if err != nil {
		return err
	}
	if strings.TrimSpace(custodySocket) != "" {
		server.ConfigureCustodySocket(custodySocket)
	}
	server.ConfigureRequirePassword(requirePassword)
	return serveStarted(server, out)
}
func serveStarted(server *core.Server, out io.Writer) error {
	stopCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Closing a client window does not reach this process or its shutdown signal.
	failures := make(chan error, 1)
	go func() { failures <- server.Serve() }()
	_ = json.NewEncoder(out).Encode(map[string]string{"event": "listening", "url": server.URL, "version": core.Version})
	var result error
	select {
	case <-stopCtx.Done():
	case result = <-failures:
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return errors.Join(result, server.Close(ctx))
}
