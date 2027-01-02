package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/fased-ai/fased-app/internal/miningcompat"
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
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/qa8"
	"github.com/fased-ai/fased-app/internal/update"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
	"golang.org/x/term"
)

func main() {
	applyRestrictiveUmask()
	err := entry()
	if err != nil {
		if errors.Is(err, errProcessRestartRequested) {
			os.Exit(75)
		}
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
  paper-failover-check
              Exercise local Paper takeover with synthetic quotes and no owner profile
  version     Print installed Fased version (--json)
  backup retirement-policy --keep-engine <path> --deny-engine <sha256>=<path>
              Print draft Linux fapolicyd rules only. Repeat flags for each engine.
  backup retire-binary --binary <absolute-path> --expect-sha256 <trusted-digest>
              Remove execute permission from one stopped older Fased engine (Linux)
  backup reserve-copy --data-dir <new-absolute-path>
              Create an empty offline copy destination with both startup paths blocked (Linux)
  backup retire-source --data-dir <absolute-path> [--signer-data-dir <absolute-root>]
              [--copy-data-dir <path>] [--copy-signer-data-dir <root>]
              Alternative to copy flags: --scan-dir <private-tree> [--expect-inventory <sha256>]
              Scan alone previews. Approval permanently blocks selected stopped sources.

Additional commands:
  open, status, doctor, pair, connect, server, backup, restore, wallet, tasks, mining, signer-daemon
`)
}

func run(args []string, in *os.File, out, errOut io.Writer) error {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		printCLIHelp(out)
		return nil
	}
	if len(args) > 0 && args[0] == "paper-failover-check" {
		return paperFailoverCheck(args[1:], in, out)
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
		return (backupCLI{}).command(args[0], args[1:], out, errOut)
	}
	if len(args) > 1 && args[0] == "updates" && args[1] == "preferences" {
		return updatePreferencesCommand(args[2:], in, out, errOut)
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
	if len(args) > 0 && args[0] == "mining" {
		return miningCommand(args[1:], in, out, errOut)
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
			return json.NewEncoder(out).Encode(map[string]any{"version": core.Version, "stateSchema": core.StateSchema, "maintenanceProtocol": 1, "maxStateSchema": core.RemoteOwnerStateSchema, "miningCompatibility": miningcompat.Current()})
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
	publicOrigin := flags.String("public-origin", "", "exact private HTTPS origin behind a trusted local proxy")
	remoteTransport := flags.String("remote-transport", "", "remote ingress transport: tailscale, cloudflare, domain, proxy, or ssh")
	requireSandbox := flags.Bool("require-sandbox", false, "require installed Linux mount isolation before starting")
	requirePassword := flags.Bool("require-password", false, "require explicit owner password instead of instant Local browser entry")
	installationRoot := flags.String("installation-root", "", "immutable installed application directory")
	custodySocket := flags.String("custody-socket", "", "Unix socket path of isolated out-of-process fased-signer daemon")
	custodyOwnerSocket := flags.String("custody-owner-socket", "", "optional Local-only owner Unix socket path of fased-signer for initial local owner auth enrollment")
	custodyBootstrapTokenFile := flags.String("custody-bootstrap-token-file", "", "optional 0600 one-time bootstrap token file for initial remote signer owner auth enrollment")
	proxySecretFile := flags.String("proxy-secret-file", strings.TrimSpace(os.Getenv("FASED_PROXY_SECRET_FILE")), "optional file containing shared X-Fased-Proxy-Secret for trusted loopback reverse proxy")
	allowLiveCustody := flags.Bool("allow-live-custody", false, "opt in to Mainnet-Beta native custody signing and broadcast (overridden by --forbid-live-custody)")
	forbidLiveCustody := flags.Bool("forbid-live-custody", false, "hard-lock Mainnet native Custody V2 signing off (overrides vault toggle and --allow-live-custody)")
	allowLoopbackRPC := flags.Bool("allow-loopback-rpc", !onchain.IsReleaseBuild() && strings.TrimSpace(os.Getenv("FASED_ALLOW_LOOPBACK_RPC")) == "1", "development/CI-only flag allowing loopback http://127.0.0.1 Solana RPC URLs")
	defaultInsecureDevKEK := !onchain.IsReleaseBuild() && strings.TrimSpace(os.Getenv("FASED_ALLOW_INSECURE_DEV_KEK")) == "1"
	allowInsecureDevKEK := flags.Bool("allow-insecure-dev-kek", defaultInsecureDevKEK, "development/CI-only flag allowing local signer-daemon plaintext KEK fallback when OS keychain is unavailable")
	passwordStdin := flags.Bool("password-stdin", false, "read password from stdin instead of a terminal")
	aiFixture := flags.Bool("ai-fixture", false, "development-only in-process provider fixtures; test credentials only, no live API")
	interactive := flags.Bool("interactive", false, "walk through setup in the terminal")
	host := flags.String("host", "", "setup deployment preference: local or vps")
	wallet := flags.String("wallet-mode", "", "setup wallet preference: skip, watch, external, automation")
	provider := flags.String("provider", "", "setup AI preference: "+strings.Join(core.SetupProviders(), ", "))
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
	if onchain.IsReleaseBuild() && *allowLoopbackRPC {
		return errors.New("--allow-loopback-rpc is disabled in release builds")
	}
	if onchain.IsReleaseBuild() && *aiFixture {
		return errors.New("--ai-fixture is disabled in release builds")
	}
	if onchain.IsReleaseBuild() && *allowInsecureDevKEK {
		return errors.New("--allow-insecure-dev-kek is disabled in release builds")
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
	if *executionProfile == venuecrypto.ExecutionProfileTestnet && (args[0] != "serve" || *aiFixture) {
		return errors.New("--execution-profile=testnet requires serve with no development fixture modes")
	}
	var mainnetPolicy venuecrypto.MainnetCappedPolicy
	if *executionProfile == venuecrypto.ExecutionProfileMainnetCapped {
		if args[0] != "serve" || *aiFixture {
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
	if strings.TrimSpace(*custodyBootstrapTokenFile) != "" && (*instanceLocation != "remote" || args[0] != "serve") {
		return errors.New("--custody-bootstrap-token-file requires serve --instance-location=remote")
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
	installedProviderFixture := *aiFixture && *requireSandbox && *installationRoot != "" && *instanceLocation == "local" && *publicOrigin == ""
	if *aiFixture && !installedProviderFixture && *instanceLocation != "local" {
		return errors.New("development fixtures are local-only")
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
	if strings.TrimSpace(*proxySecretFile) != "" && args[0] != "serve" {
		return errors.New("--proxy-secret-file is a serve-only option")
	}
	var proxySecret string
	if strings.TrimSpace(*proxySecretFile) != "" {
		proxySecret, err = loadProxySharedSecretFile(*proxySecretFile)
		if err != nil {
			return err
		}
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
		return serveInstalledRuntimeWithStage4(*installationRoot, *dir, *listen, *publicOrigin, *instanceLocation, *remoteTransport, source, ownerUID, installedProviderFixture, *requirePassword, *allowLiveCustody, *forbidLiveCustody, *allowLoopbackRPC, *allowInsecureDevKEK, *custodySocket, *custodyOwnerSocket, *custodyBootstrapTokenFile, proxySecret, out, nil, core.TestnetExecutionConfig{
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
func loadProxySharedSecretFile(path string) (string, error) {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return "", nil
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return "", fmt.Errorf("proxy secret file unavailable: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", errors.New("proxy secret file must be a regular non-symlink file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("proxy secret file permissions are too broad; run chmod 600 first")
	}
	if info.Size() <= 0 || info.Size() > 4096 {
		return "", errors.New("proxy secret file must be 1..4096 bytes")
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		return "", fmt.Errorf("read proxy secret file: %w", err)
	}
	defer clear(raw)
	secret := strings.TrimSpace(string(raw))
	if len(secret) < 16 {
		return "", errors.New("proxy shared secret must be at least 16 characters")
	}
	return secret, nil
}

func serveInstalledRuntimeWithStage4(installationRoot, dir, listen, publicOrigin, location, remoteTransport, source string, ownerUID int, fixture, requirePassword, allowLiveCustody, forbidLiveCustody, allowLoopbackRPC, allowInsecureDevKEK bool, custodySocket, custodyOwnerSocket, custodyBootstrapTokenFile, proxySecret string, out io.Writer, after *uint64, stage4Cfg core.TestnetExecutionConfig) error {
	start := core.PrepareInstalled
	if fixture {
		if installationRoot == "" || source != location || (source != "local" && source != "remote") {
			return errors.New("provider fixture requires its validated app-only installation")
		}
		start = core.StartInstalledProviderFixture
	}
	ctx := context.Background()
	authority, err := custody.PaperAuthorityPath(dir)
	if err != nil {
		return err
	}
	if (after != nil) != (authority != "") {
		return errors.New("paired Paper startup requires enrollment and an exact prior generation")
	}
	if after != nil {
		if fixture || location != "local" || !forbidLiveCustody || allowLiveCustody || allowInsecureDevKEK || stage4Cfg.Profile != venuecrypto.ExecutionProfileOff {
			return errors.New("paired Paper startup requires isolated local Paper mode")
		}
		var lease io.Closer
		ctx, lease, err = custody.BindPaperCoreAfter(ctx, dir, custodySocket, custodyOwnerSocket, *after)
		if err != nil {
			return err
		}
		defer lease.Close()
	}
	server, err := start(ctx, dir, listen, publicOrigin, fasedapp.UI())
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
	custodyConfigured := false
	if strings.TrimSpace(custodySocket) != "" {
		server.ConfigureCustodySocket(custodySocket)
		custodyConfigured = true
		if location == "local" && strings.TrimSpace(custodyOwnerSocket) != "" {
			server.ConfigureCustodyOwnerSocket(custodyOwnerSocket)
		}
		if location == "remote" && strings.TrimSpace(custodyBootstrapTokenFile) != "" {
			server.ConfigureCustodyBootstrapTokenFile(custodyBootstrapTokenFile)
		}
	} else if location == "local" && !fixture {
		supCtx, supCancel := context.WithTimeout(context.Background(), 10*time.Second)
		sup, sErr := startLocalSignerSupervisor(supCtx, dir, localSignerOptions{
			AllowInsecureDevKEK:  allowInsecureDevKEK,
			AllowLoopbackRPC:     allowLoopbackRPC,
			AllowMainnetCustody:  !forbidLiveCustody && (allowLiveCustody || stage4Cfg.Profile == venuecrypto.ExecutionProfileMainnetCapped),
			ForbidMainnetCustody: forbidLiveCustody,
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
			custodyConfigured = true
		}
	} else if location == "remote" && !fixture {
		server.ConfigureCustodyUnavailable("remote server mode requires isolated --custody-socket")
	}
	if strings.TrimSpace(proxySecret) != "" {
		server.ConfigureProxySharedSecret(proxySecret)
	}
	if forbidLiveCustody {
		server.Store.ConfigureForbidLiveCustody(true)
	} else if custodyConfigured && !fixture && (allowLiveCustody || stage4Cfg.Profile == venuecrypto.ExecutionProfileMainnetCapped) {
		server.Store.ConfigureLiveCustody(true)
	}
	if err = server.ConfigureConnectionWithTransport(location, remoteTransport, ownerUID); err == nil {
		server.ConfigureRequirePassword(requirePassword)
		err = server.ConfigureInstallationSource(source)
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
	if authority != "" {
		if err = server.CheckPaperHandoff(ctx, dir, custodySocket, custodyOwnerSocket); err != nil {
			_ = server.Close(context.Background())
			return err
		}
	}
	server.StartBackground()
	restartCh := make(chan string, 1)
	if !fixture && !qa8.Enabled && authority == "" {
		configureServerSelfUpdate(server, dir, restartCh, strings.TrimSpace(custodySocket) != "")
	}
	return serveStartedWithRestart(server, restartCh, cleanupSigner, out)
}

func configureServerSelfUpdate(server *core.Server, dataDir string, restartCh chan<- string, separateSigner bool) {
	exePath, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, rErr := filepath.EvalSymlinks(exePath); rErr == nil {
		exePath = resolved
	}
	targetDir := filepath.Dir(exePath)
	resolvedData := strings.TrimSpace(dataDir)
	if resolvedData != "" {
		if abs, aErr := filepath.Abs(resolvedData); aErr == nil {
			resolvedData = abs
		}
	}
	pubKey, _ := update.DefaultManifestPubKey()
	extTrigger, extStatus, policySync := "", "", ""
	if runtime.GOOS == "linux" && resolvedData != "" && probeDirReadOnly(targetDir) {
		wireExternal := false
		if isHardenedServerDataDir(resolvedData, targetDir) {
			if _, statErr := os.Stat("/etc/systemd/system/fased-updater.path"); statErr == nil {
				wireExternal = true
			}
		} else if userUpdaterPath, uErr := localinstall.UserUpdaterPathUnit(); uErr == nil {
			if _, statErr := os.Stat(userUpdaterPath); statErr == nil {
				wireExternal = true
			}
		}
		if wireExternal {
			extTrigger = filepath.Join(resolvedData, "update-request.json")
			extStatus = filepath.Join(resolvedData, "update-status.json")
			policySync = filepath.Join(resolvedData, "update-policy.json")
		}
	}
	server.ConfigureSelfUpdate(core.SelfUpdateConfig{
		SeparateSigner:      separateSigner,
		ExecutablePath:      exePath,
		TargetDir:           targetDir,
		DataDir:             resolvedData,
		ManifestPubKey:      pubKey,
		ExternalTriggerPath: extTrigger,
		ExternalStatusPath:  extStatus,
		PolicySyncPath:      policySync,
		AfterSwap: func(_ context.Context, newVersion string, digests map[string]string) error {
			if resolvedData != "" {
				paths := localinstall.Paths{Root: targetDir, Data: resolvedData}
				if m, loadErr := localinstall.Load(paths); loadErr == nil && filepath.Clean(m.Root) == filepath.Clean(targetDir) {
					engineKey := localinstall.EngineName()
					if digest := digests[engineKey]; digest != "" {
						if _, recErr := localinstall.RecordEngineSwap(paths, newVersion, digest); recErr != nil {
							return recErr
						}
					}
				}
			}
			syncSiblingLibexecBinCopy(exePath, targetDir)
			return nil
		},
		OnRestart: func(nextExe string) {
			select {
			case restartCh <- nextExe:
			default:
			}
		},
	})
}

func syncSiblingLibexecBinCopy(exePath, targetDir string) {
	if filepath.Base(targetDir) != "libexec" {
		return
	}
	sibling := filepath.Join(filepath.Dir(targetDir), "bin", filepath.Base(exePath))
	info, err := os.Lstat(sibling)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	src, err := os.Open(exePath)
	if err != nil {
		return
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(sibling), ".fased-bin-sync-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, src); err != nil {
		return
	}
	if err := tmp.Chmod(0o755); err != nil {
		return
	}
	if err := tmp.Sync(); err != nil {
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	if err := os.Rename(tmpName, sibling); err != nil {
		return
	}
	keep = true
}

func probeDirReadOnly(dir string) bool {
	f, err := os.CreateTemp(dir, ".fased-ro-*")
	if err != nil {
		return true
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return false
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
	return serveStartedWithRestart(server, nil, nil, out)
}
func serveStartedWithRestart(server *core.Server, restartCh <-chan string, onShutdown func(), out io.Writer) error {
	stopCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Closing a client window does not reach this process or its shutdown signal.
	failures := make(chan error, 1)
	go func() { failures <- server.Serve() }()
	_ = json.NewEncoder(out).Encode(map[string]string{"event": "listening", "url": server.URL, "version": core.Version})
	var (
		result     error
		restartExe string
	)
	select {
	case <-stopCtx.Done():
	case result = <-failures:
	case restartExe = <-restartCh:
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	closeErr := errors.Join(result, server.Close(ctx))
	if onShutdown != nil {
		onShutdown()
	}
	if closeErr != nil {
		return closeErr
	}
	if restartExe != "" {
		return restartProcessInPlace(restartExe, os.Args, os.Environ())
	}
	return nil
}
