package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/fased-ai/fased-app/internal/miningcompat"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/localinstall"
	"github.com/fased-ai/fased-app/internal/update"
)

func formatDesktopReleaseSummary(out io.Writer, desk core.DesktopReleaseCheckView) {
	if desk.UpdateAvailable {
		fmt.Fprintf(out, "Update available: %s -> %s (%s)\nRun `fased update self` to upgrade binaries in place with SHA-256 verification.\n", desk.InstalledVersion, desk.LatestVersion, desk.ReleaseURL)
		return
	}
	fmt.Fprintf(out, "Already current (%s)\n", desk.InstalledVersion)
}

func ordinaryUpdateCommand(args []string, _ *os.File, out, errOut io.Writer) error {
	action := "check"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = args[0]
		args = args[1:]
	}
	switch action {
	case "status", "check", "self", "rollback":
	default:
		return errors.New("usage: fased update [status|check|self|rollback]")
	}
	if action == "self" {
		return selfUpdateCLICommand(args, out, errOut)
	}
	if action == "rollback" {
		return rollbackCLICommand(args, out, errOut)
	}
	f := flag.NewFlagSet("update", flag.ContinueOnError)
	f.SetOutput(errOut)
	base, e := defaultDir()
	if e != nil {
		return e
	}
	dir := f.String("data-dir", base, "existing instance")
	remote := f.Bool("remote", false, "update the connected Remote instance")
	if e = f.Parse(args); e != nil {
		return e
	}
	if f.NArg() != 0 {
		return errors.New("unexpected update arguments")
	}
	ctx := context.Background()
	var client *core.Client
	var err error
	if *remote {
		client, err = connectedRemoteClient(ctx, *dir)
	} else {
		client, err = openLocalCoreClient(ctx, *dir)
	}
	if err != nil {
		return err
	}
	defer client.Close()
	if action == "status" {
		var raw json.RawMessage
		if err = client.Do(ctx, http.MethodGet, "/api/v1/updates/status", nil, &raw); err != nil {
			return err
		}
		_, err = out.Write(append(raw, '\n'))
		return err
	}
	var desk core.DesktopReleaseCheckView
	if err = client.Do(ctx, http.MethodGet, "/api/v1/updates/desktop-release", nil, &desk); err != nil {
		return err
	}
	formatDesktopReleaseSummary(out, desk)
	return nil
}

func newLocalCoreClient(ctx context.Context, dir string) (*core.Client, bool, error) {
	c, err := core.NewClient(ctx, dir)
	if err != nil {
		return nil, false, err
	}
	return c, false, nil
}

func openLocalCoreClient(ctx context.Context, dir string) (*core.Client, error) {
	c, err := core.NewClient(ctx, dir)
	if err != nil {
		return nil, err
	}
	if err = loadUpdateSession(ctx, c, dir); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func loadUpdateSession(ctx context.Context, c *core.Client, dir string) error {
	if err := c.LoadSession(ctx, dir); err == nil {
		return nil
	}
	return c.LocalOwner(ctx)
}

var errLocalSignerOffline = errors.New("protected Local signer offline: unlock the original login keyring and restart Local")

func waitForHealthyCore(ctx context.Context, dataDir string, timeout time.Duration, version string, protected bool, expected string) error {
	deadline, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		c, err := core.NewClient(deadline, dataDir)
		if err == nil {
			var health core.Health
			hErr := c.Do(deadline, http.MethodGet, core.RestartProbePath, nil, &health)
			c.Close()
			if hErr == nil && health.Status == "ok" && health.MiningStartupIssue == "" {
				if expected != "" && health.InstanceID != expected {
					return errors.New("unexpected Core instance after restart")
				}
				if protected {
					if err := custody.VerifyLocalSignerProcess(deadline, dataDir); err != nil {
						return fmt.Errorf("%w: %w", errLocalSignerOffline, err)
					}
					client, err := custody.NewSocketClient(custody.DefaultAppEndpoint(dataDir))
					if err != nil {
						return err
					}
					defer client.Close()
					status, err := client.SecurityStatus(deadline)
					if err != nil {
						return fmt.Errorf("%w: %w", errLocalSignerOffline, err)
					}
					if !status.ProtectedProcess() || status.PendingTransactions {
						return errors.New("protected Local signer failed key protection or audit verification")
					}
				}
				return matchRestart(health, c.Endpoint.InstanceID, version, protected)
			}
		}
		select {
		case <-deadline.Done():
			return fmt.Errorf("restarted core at %s did not become healthy within %s", dataDir, timeout)
		case <-ticker.C:
		}
	}
}

func matchRestart(h core.Health, instance, version string, protected bool) error {
	if h.Status != "ok" || h.InstanceID == "" || h.Version == "" || h.MiningStartupIssue != "" || h.InFlightMining || !h.Capabilities["restartReady"] {
		return errors.New("restart deferred: active or unverified work, signer or recovery state")
	}
	if instance != "" && instance != h.InstanceID {
		return errors.New("unexpected Core instance after update")
	}
	if version != "" && version != "offline-archive" && strings.TrimPrefix(h.Version, "v") != strings.TrimPrefix(version, "v") {
		return errors.New("unexpected Core version after update")
	}
	if protected && !h.Capabilities["protectedSigner"] {
		return errors.New("protected signer readiness not verified")
	}
	return nil
}

// Keep the maintenance request open until the service stops. Aborting it
// releases admission even if the updater dies before it can stop the service.
func stopReadyCore(ctx context.Context, dir, listen string, protected bool, stop func() error) (core.Health, bool, error) {
	var h core.Health
	var base, instance string
	var client http.Client
	if listen == "" {
		c, err := core.NewClient(ctx, dir)
		if err != nil {
			return h, false, err
		}
		defer c.Close()
		base, instance = c.Endpoint.URL, c.Endpoint.InstanceID
		client.Transport = c.HTTP.Transport
	} else {
		prior, err := waitForServerRestartReady(ctx, listen, 30*time.Second)
		if err != nil {
			return h, false, err
		}
		base, instance = "http://"+listen, prior.InstanceID
		client.Transport = &http.Transport{ResponseHeaderTimeout: 6 * time.Second}
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/health?restart=hold", nil)
	if err != nil {
		return h, false, err
	}
	req.Header.Set("X-Fased-Instance", instance)
	resp, err := client.Do(req)
	if err != nil {
		return h, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("X-Fased-Drain") != "held" || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&h) != nil {
		return h, false, errors.New("restart deferred: Core did not hold admission")
	}
	if err = matchRestart(h, instance, "", protected); err != nil {
		return h, false, err
	}
	if err = ctx.Err(); err != nil {
		return h, false, err
	}
	return h, true, stop()
}

var hardenedServerFallbackDir = hardenedDefaultAppDataDir

func validHardenedConfigStats(dirInfo, fileInfo os.FileInfo) bool {
	if dirInfo == nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 || dirInfo.Mode().Perm()&0o027 != 0 {
		return false
	}
	if fileInfo == nil || !fileInfo.Mode().IsRegular() || fileInfo.Mode().Perm()&0o027 != 0 {
		return false
	}
	return true
}

func validRootConfigStats(dirInfo, fileInfo os.FileInfo) bool {
	if dirInfo == nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 || dirInfo.Mode().Perm()&0o022 != 0 {
		return false
	}
	if fileInfo == nil || !fileInfo.Mode().IsRegular() || fileInfo.Mode().Perm()&0o022 != 0 {
		return false
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		dUID, dOK := statFileOwnerUID(dirInfo)
		fUID, fOK := statFileOwnerUID(fileInfo)
		if !dOK || !fOK || dUID != 0 || fUID != 0 {
			return false
		}
	}
	return true
}

const maxHardenedConfigBytes = 64 * 1024

func readRootServerConfigBytes(cfgPath string) ([]byte, error) {
	dirInfo, dErr := os.Lstat(filepath.Dir(cfgPath))
	if dErr != nil {
		return nil, dErr
	}
	raw, fileInfo, err := readRegularNoFollowBounded(cfgPath, maxHardenedConfigBytes)
	if err != nil {
		return nil, err
	}
	if !validRootConfigStats(dirInfo, fileInfo) {
		return nil, errors.New("hardened root server config permissions or ownership invalid")
	}
	return raw, nil
}

func readServerConfigBytes(cfgPath string) ([]byte, error) {
	if hardenedServerConfigDir != "" &&
		filepath.Clean(filepath.Dir(cfgPath)) == filepath.Clean(hardenedServerConfigDir) {
		return readRootServerConfigBytes(cfgPath)
	}
	raw, err := core.ReadPrivateFile(cfgPath)
	if err == nil || runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return raw, err
	}
	dirInfo, dErr := os.Lstat(filepath.Dir(cfgPath))
	if dErr != nil {
		return nil, dErr
	}
	bRaw, fileInfo, bErr := readRegularNoFollowBounded(cfgPath, maxHardenedConfigBytes)
	if bErr != nil || !validHardenedConfigStats(dirInfo, fileInfo) {
		return nil, err
	}
	return bRaw, nil
}

func isHardenedServerDataDir(resolvedData, targetDir string) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if hardenedServerConfigDir != "" {
		if raw, err := readRootServerConfigBytes(filepath.Join(hardenedServerConfigDir, serverConfigFile)); err == nil {
			var cfg serverConfig
			if json.Unmarshal(raw, &cfg) == nil && cfg.Hardened {
				if filepath.Clean(cfg.DataDir) == filepath.Clean(resolvedData) {
					return true
				}
			}
		}
	}
	if filepath.Clean(resolvedData) == filepath.Clean(hardenedDefaultAppDataDir) {
		return true
	}
	if _, ok := findHardenedServerConfig(resolvedData, targetDir); ok {
		return true
	}
	return false
}

func findHardenedServerConfig(resolvedData, absTarget string) (serverConfig, bool) {
	resolvedTarget := filepath.Clean(absTarget)
	if rt, err := filepath.EvalSymlinks(resolvedTarget); err == nil {
		resolvedTarget = filepath.Clean(rt)
	}
	matchConfig := func(cfg serverConfig) (serverConfig, bool) {
		if cfg.BinaryPath == "" {
			return serverConfig{}, false
		}
		if cfg.Hardened && cfg.Listen != "" {
			if _, _, lErr := validateLoopbackListen(cfg.Listen); lErr != nil {
				return serverConfig{}, false
			}
		}
		binPath := cfg.BinaryPath
		if rb, rErr := filepath.EvalSymlinks(binPath); rErr == nil {
			binPath = rb
		}
		if filepath.Clean(filepath.Dir(binPath)) != resolvedTarget {
			return serverConfig{}, false
		}
		return cfg, true
	}

	if runtime.GOOS == "linux" && hardenedServerConfigDir != "" {
		rootCfgPath := filepath.Join(hardenedServerConfigDir, serverConfigFile)
		if raw, err := readRootServerConfigBytes(rootCfgPath); err == nil {
			var cfg serverConfig
			if json.Unmarshal(raw, &cfg) == nil {
				if matched, ok := matchConfig(cfg); ok {
					return matched, true
				}
			}
		}
	}

	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		// Never trust non-root-owned server-config.json in fased-app dataDir when running as root.
		// Fallback to canonical hardcoded paths only on pre-migration hosts with a root-installed systemd unit.
		defBinDir := filepath.Dir(hardenedDefaultBinary)
		if rb, err := filepath.EvalSymlinks(defBinDir); err == nil {
			defBinDir = filepath.Clean(rb)
		}
		if resolvedTarget == defBinDir {
			if _, statErr := os.Stat(filepath.Join(hardenedDefaultSystemdDir, hardenedAppUnitName)); statErr == nil {
				return serverConfig{
					Version:       1,
					Hardened:      true,
					Listen:        "127.0.0.1:7331",
					DataDir:       hardenedDefaultAppDataDir,
					SignerDataDir: hardenedDefaultSignerDataDir,
					BinaryPath:    hardenedDefaultBinary,
					UnitPath:      filepath.Join(hardenedDefaultSystemdDir, hardenedAppUnitName),
				}, true
			}
		}
		return serverConfig{}, false
	}

	candidates := []string{filepath.Join(resolvedData, serverConfigFile)}
	if runtime.GOOS == "linux" && hardenedServerFallbackDir != "" &&
		filepath.Clean(resolvedData) != filepath.Clean(hardenedServerFallbackDir) {
		candidates = append(candidates, filepath.Join(hardenedServerFallbackDir, serverConfigFile))
	}
	for _, cfgPath := range candidates {
		raw, err := readServerConfigBytes(cfgPath)
		if err != nil {
			continue
		}
		var cfg serverConfig
		if json.Unmarshal(raw, &cfg) != nil {
			continue
		}
		if matched, ok := matchConfig(cfg); ok {
			return matched, true
		}
	}
	return serverConfig{}, false
}

// A locked keyring can leave the old Core healthy without a supervised
// signer. Retry the service once, never the update or an owner operation.
func restartRestoredLocal(ctx context.Context, restart func(context.Context) error) error {
	err := restart(ctx)
	if !errors.Is(err, errLocalSignerOffline) {
		return err
	}
	select {
	case <-ctx.Done():
		return errors.Join(err, ctx.Err())
	case <-time.After(time.Second):
		return restart(ctx)
	}
}

func buildSelfUpdateLifecycleHooks(dataDir, targetDir string, noRestart bool) (
	before func(context.Context) (bool, error),
	after func(context.Context, bool, string, map[string]string) error,
	rollback func(context.Context, bool) error,
) {
	resolvedData := strings.TrimSpace(dataDir)
	if resolvedData == "" {
		return nil, nil, nil
	}
	if absData, err := filepath.Abs(resolvedData); err == nil {
		resolvedData = absData
	}
	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		absTarget = filepath.Clean(targetDir)
	}

	var prior core.Health
	paths := localinstall.Paths{Root: absTarget, Data: resolvedData}
	if _, receiptErr := os.Lstat(filepath.Join(absTarget, "install.json")); !errors.Is(receiptErr, os.ErrNotExist) {
		m, loadErr := localinstall.Load(paths)
		priorVersion := m.Version
		protected, protectErr := localinstall.ProtectedLocalSigner(resolvedData)
		engineKey := localinstall.EngineName()
		priorSHA := m.Files[engineKey]
		before = func(ctx context.Context) (bool, error) {
			if protectErr != nil {
				return false, protectErr
			}
			if loadErr != nil {
				return false, fmt.Errorf("verify installed service: %w", loadErr)
			}
			if m.Phase != "ready" {
				return false, errors.New("installed service is not ready for update")
			}
			st, stErr := localinstall.Status(ctx, paths)
			if stErr != nil {
				return false, fmt.Errorf("verify service status before update: %w", stErr)
			}
			if st.UpdateBlocked {
				return false, errors.New("service is not ready for update")
			}
			if !st.Active {
				return false, nil
			}
			if noRestart {
				return false, errors.New("stop the managed service before updating with --no-restart")
			}
			var running bool
			var err error
			prior, running, err = stopReadyCore(ctx, resolvedData, "", protected, func() error { return localinstall.Stop(ctx, paths) })
			return running, err
		}
		after = func(ctx context.Context, wasRunning bool, newVer string, digests map[string]string) error {
			newDigest := digests[engineKey]
			if newDigest == "" {
				return fmt.Errorf("missing swapped digest for %s", engineKey)
			}
			if _, recErr := localinstall.RecordEngineSwap(paths, newVer, newDigest); recErr != nil {
				return recErr
			}
			if !wasRunning {
				return nil
			}
			if startErr := localinstall.Start(ctx, paths); startErr != nil {
				return startErr
			}
			return waitForHealthyCore(ctx, resolvedData, 15*time.Second, newVer, protected || prior.Capabilities["protectedSigner"], prior.InstanceID)
		}
		rollback = func(ctx context.Context, wasRunning bool) error {
			// Activation may have exhausted its context or left the rejected
			// Core alive. Starting an active service does not reload its image.
			recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
			defer cancel()
			if _, err := localinstall.RecordEngineSwap(paths, priorVersion, priorSHA); err != nil || !wasRunning {
				return err
			}
			return restartRestoredLocal(recovery, func(ctx context.Context) error {
				if err := localinstall.Stop(ctx, paths); err != nil {
					return err
				}
				if err := localinstall.Start(ctx, paths); err != nil {
					return err
				}
				return waitForHealthyCore(ctx, resolvedData, 15*time.Second, priorVersion, protected || prior.Capabilities["protectedSigner"], prior.InstanceID)
			})
		}
		return before, after, rollback
	}

	if cfg, ok := findHardenedServerConfig(resolvedData, absTarget); ok {
		if noRestart {
			return func(context.Context) (bool, error) {
				return false, errors.New("managed server updates require verified restart")
			}, nil, nil
		}
		if cfg.Hardened {
			listen := cfg.Listen
			verify := func(ctx context.Context, version string) error {
				if err := serverHardenedHealthProbe(ctx, listen, serverHardenedHealthTimeout); err != nil {
					return err
				}
				if prior.InstanceID == "" {
					return errors.New("previous server identity unavailable")
				}
				h, err := readServerHealth(ctx, listen, core.RestartProbePath)
				if err != nil {
					return err
				}
				return matchRestart(h, prior.InstanceID, version, true)
			}
			before = func(ctx context.Context) (bool, error) {
				var running bool
				var err error
				prior, running, err = stopReadyCore(ctx, resolvedData, listen, true, func() error { return controlHardenedServerService(ctx, "stop") })
				return running, err
			}
			after = func(ctx context.Context, wasRunning bool, version string, _ map[string]string) error {
				ensureHardenedUpdaterUnits(ctx, cfg)
				if !wasRunning {
					return nil
				}
				if startErr := controlHardenedServerService(ctx, "start"); startErr != nil {
					return startErr
				}
				return verify(ctx, version)
			}
			rollback = func(ctx context.Context, wasRunning bool) error {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
				defer cancel()
				if !wasRunning {
					return nil
				}
				// Failed activation can leave the candidate signer or app running.
				// Starting an active unit would keep the rejected executable in memory.
				if err := controlHardenedServerService(ctx, "stop"); err != nil {
					return err
				}
				if startErr := controlHardenedServerService(ctx, "start"); startErr != nil {
					return startErr
				}
				return verify(ctx, prior.Version)
			}
			return before, after, rollback
		}
		manager := cfg.ServiceManager
		if norm, nErr := normalizeServerServiceManager(manager); nErr == nil {
			manager = norm
		}
		unitPath := cfg.UnitPath
		before = func(ctx context.Context) (bool, error) {
			var running bool
			var err error
			prior, running, err = stopReadyCore(ctx, resolvedData, "", false, func() error { return controlServerService(ctx, manager, unitPath, "stop") })
			return running, err
		}
		after = func(ctx context.Context, wasRunning bool, version string, _ map[string]string) error {
			if !wasRunning {
				return nil
			}
			if startErr := controlServerService(ctx, manager, unitPath, "start"); startErr != nil {
				return startErr
			}
			return waitForHealthyCore(ctx, resolvedData, 15*time.Second, version, prior.Capabilities["protectedSigner"], prior.InstanceID)
		}
		rollback = func(ctx context.Context, wasRunning bool) error {
			if !wasRunning {
				return nil
			}
			if startErr := controlServerService(ctx, manager, unitPath, "start"); startErr != nil {
				return startErr
			}
			return waitForHealthyCore(ctx, resolvedData, 15*time.Second, prior.Version, prior.Capabilities["protectedSigner"], prior.InstanceID)
		}
		return before, after, rollback
	}

	return nil, nil, nil
}

func selfUpdateCLICommand(args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("update self", flag.ContinueOnError)
	f.SetOutput(errOut)
	baseDir, _ := defaultDir()
	checkOnly := f.Bool("check", false, "check for a newer release without replacing binaries")
	manifestURL := f.String("manifest-url", update.DefaultDesktopManifestURL, "HTTPS URL to desktop-release-manifest.json")
	targetDir := f.String("target-dir", "", "directory containing fased-app binary (defaults to running executable directory)")
	dataDir := f.String("data-dir", baseDir, "instance state directory for lifecycle restart and health verification")
	noRestart := f.Bool("no-restart", false, "skip stopping and restarting any local/server service during swap")
	respectPolicy := f.Bool("respect-policy", false, "skip applying updates unless update-policy.json allows automatic mode in an open window")
	triggerFile := f.String("trigger-file", "", "consume an owner trigger file to apply immediately even when --respect-policy is set")
	statusFile := f.String("status-file", "", "optional JSON status file path updated with progress and outcome")
	pubkeyHex := f.String("pubkey-hex", "", "optional 64-hex Ed25519 manifest public key (only allowed when no compiled-in key is embedded)")
	caCertPath := f.String("ca-cert", "", "path to TLS CA PEM certificate for --allow-loopback-mirror")
	allowLoopbackMirror := f.Bool("allow-loopback-mirror", false, "allow HTTPS 127.0.0.1 release mirror pinned to --ca-cert and Ed25519 --pubkey-hex")
	fromArchive := f.String("from-archive", "", "offline local .tar.gz/.zip CLI archive path (requires --archive-sha256)")
	archiveSHA256 := f.String("archive-sha256", "", "expected 64-hex SHA-256 checksum for --from-archive")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected update self arguments")
	}

	pubKey, err := update.DefaultManifestPubKey()
	if err != nil {
		return err
	}
	if rawHex := strings.TrimSpace(*pubkeyHex); rawHex != "" {
		if strings.TrimSpace(update.ManifestPubKeyHex) != "" && !*allowLoopbackMirror {
			return errors.New("cannot override compiled-in Ed25519 manifest verification key")
		}
		pubKey, err = update.ParseManifestPubKeyHex(rawHex)
		if err != nil {
			return err
		}
	}

	rawManifestURL := strings.TrimSpace(*manifestURL)
	var caPEM []byte
	if *allowLoopbackMirror {
		if len(pubKey) != ed25519.PublicKeySize {
			return errors.New("--allow-loopback-mirror requires an Ed25519 manifest public key")
		}
		caFile := strings.TrimSpace(*caCertPath)
		if caFile == "" {
			return errors.New("--allow-loopback-mirror requires --ca-cert")
		}
		parsedURL, pErr := url.Parse(rawManifestURL)
		if pErr != nil || parsedURL.Scheme != "https" || !strings.EqualFold(parsedURL.Hostname(), "127.0.0.1") || parsedURL.Port() == "" {
			return errors.New("--allow-loopback-mirror requires an https://127.0.0.1:<port>/... --manifest-url")
		}
		caPEM, err = os.ReadFile(caFile)
		if err != nil {
			return fmt.Errorf("read --ca-cert: %w", err)
		}
	} else if strings.TrimSpace(*caCertPath) != "" {
		return errors.New("--ca-cert requires --allow-loopback-mirror")
	}

	dir := strings.TrimSpace(*targetDir)
	if dir == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		dir = filepath.Dir(exe)
	}

	trigPath, extStatusPath := strings.TrimSpace(*triggerFile), strings.TrimSpace(*statusFile)
	var request core.SelfUpdateStatusView
	triggered := false
	if trigPath != "" && !*checkOnly {
		if info, statErr := os.Lstat(trigPath); statErr == nil {
			if !info.Mode().IsRegular() {
				_ = os.Remove(trigPath)
				return fmt.Errorf("refusing non-regular trigger file %s", trigPath)
			}
			if err := os.Rename(trigPath, trigPath+".ack"); err != nil {
				return fmt.Errorf("acknowledge update: %w", err)
			}
			raw, _, err := readRegularNoFollowBounded(trigPath+".ack", maxHardenedConfigBytes)
			if err != nil || json.Unmarshal(raw, &request) != nil {
				return errors.New("invalid update request")
			}
			triggered = true
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
	}

	if *respectPolicy && !triggered && !*checkOnly {
		now := time.Now()
		if !externalUpdatePolicyAllows(*dataDir, now) {
			if *jsonOut {
				_ = json.NewEncoder(out).Encode(map[string]any{"skipped": true, "reason": "policy_not_automatic"})
			}
			return nil
		}
		if externalAutoCheckRecentlyChecked(strings.TrimSpace(*statusFile), now) {
			if *jsonOut {
				_ = json.NewEncoder(out).Encode(map[string]any{"skipped": true, "reason": "checked_recently"})
			}
			return nil
		}
	}

	opts := update.CLISelfUpdateOptions{
		ReleaseHistory:      core.GuardReleaseHistory,
		CurrentVersion:      core.Version,
		TargetDir:           dir,
		ManifestURL:         rawManifestURL,
		ManifestPubKey:      pubKey,
		CheckOnly:           *checkOnly,
		AllowLoopbackMirror: *allowLoopbackMirror,
		CACertPEM:           caPEM,
		FromArchivePath:     strings.TrimSpace(*fromArchive),
		FromArchiveSHA256:   strings.TrimSpace(*archiveSHA256),
		VerifyNew:           update.VerifyMiningBinary,
		VerifyStaged:        update.VerifyMiningBinary,
		DataDir:             *dataDir,
	}
	if !*checkOnly {
		opts.BeforeSwap, opts.AfterSwap, opts.AfterRollback = buildSelfUpdateLifecycleHooks(*dataDir, dir, *noRestart)
	}

	view := core.SelfUpdateStatusView{
		RequestID:      request.RequestID,
		CanApply:       true,
		Phase:          "applying",
		CurrentVersion: core.Version,
		LastAttemptAt:  time.Now().UnixMilli(),
	}
	if extStatusPath != "" && !*checkOnly && !triggered {
		if err := writeExternalUpdateStatus(extStatusPath, view); err != nil {
			return err
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := update.SelfUpdateCLI(ctx, opts)
	if extStatusPath != "" && !*checkOnly {
		view.LastCheckedAt = time.Now().UnixMilli()
		view.TargetVersion = res.LatestVersion
		view.RolledBack, view.SignatureVerified = res.RolledBack, res.SignatureOK
		view.Phase = "up_to_date"
		if err != nil {
			view.Phase, view.LastError = "error", err.Error()
		} else if res.UpdateAvailable && res.Applied {
			view.CurrentVersion, view.LastAppliedAt = res.LatestVersion, view.LastCheckedAt
		}
		if publishErr := writeExternalUpdateStatus(extStatusPath, view); publishErr != nil {
			return errors.Join(err, publishErr)
		}
	}
	if triggered {
		err = errors.Join(err, os.Remove(trigPath+".ack"))
	}
	if err != nil {
		if *jsonOut && (res.RolledBack || res.PreflightError != "") {
			_ = json.NewEncoder(out).Encode(res)
		}
		return err
	}
	if *jsonOut {
		return json.NewEncoder(out).Encode(res)
	}
	if !res.UpdateAvailable {
		fmt.Fprintf(out, "Already current (%s)\n", res.CurrentVersion)
		return nil
	}
	if !res.Applied {
		fmt.Fprintf(out, "Update available: %s -> %s (%s)\n", res.CurrentVersion, res.LatestVersion, res.AssetName)
		return nil
	}
	fmt.Fprintf(out, "Updated %s -> %s (%s)\n", res.CurrentVersion, res.LatestVersion, strings.Join(res.UpdatedBinaries, ", "))
	return nil
}

func rollbackCLICommand(args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("update rollback", flag.ContinueOnError)
	f.SetOutput(errOut)
	baseDir, _ := defaultDir()
	targetDir := f.String("target-dir", "", "directory containing fased-app binary (defaults to running executable directory)")
	dataDir := f.String("data-dir", baseDir, "instance state directory for lifecycle restart and health verification")
	noRestart := f.Bool("no-restart", false, "skip stopping and restarting any local/server service during rollback")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected update rollback arguments")
	}
	dir := strings.TrimSpace(*targetDir)
	if dir == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		dir = filepath.Dir(exe)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := miningcompat.CheckIdle(ctx, *dataDir); err != nil {
		return err
	}
	record := filepath.Join(strings.TrimSpace(*dataDir), "update-pending.json")
	pending, err := core.VerifiedPendingUpdate(record, dir, core.Version)
	if err != nil {
		return err
	}
	if err := localinstall.CheckRollbackState(*dataDir, pending.Previous); err != nil {
		return err
	}
	if err := update.CheckMiningRollback(*dataDir, dir, runtime.GOOS); err != nil {
		return err
	}
	before, activate, recoverCurrent := buildSelfUpdateLifecycleHooks(*dataDir, dir, *noRestart)
	wasRunning := false
	if before != nil {
		var bErr error
		wasRunning, bErr = before(ctx)
		if bErr != nil {
			return bErr
		}
	}
	restored, err := update.RollbackCLIBinaries(dir, runtime.GOOS, pending.Pair)
	if err != nil {
		if len(restored) > 0 {
			return fmt.Errorf("rollback incomplete after binary replacement, keep services stopped: %w", err)
		}
		if recoverCurrent != nil && wasRunning {
			return errors.Join(err, recoverCurrent(ctx, true))
		}
		return err
	}
	// Explicit rollback activates the verified previous generation. The failure
	// hook instead restores the generation present before a failed swap.
	if activate != nil {
		if err := activate(ctx, wasRunning, pending.Previous, pending.Pair); err != nil {
			return err
		}
	}
	if err := os.Remove(record); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if *jsonOut {
		return json.NewEncoder(out).Encode(map[string]any{
			"rolledBack": true,
			"restored":   restored,
		})
	}
	fmt.Fprintf(out, "Rolled back binaries: %s\n", strings.Join(restored, ", "))
	return nil
}

const externalAutoCheckMinInterval = 5*time.Hour + 45*time.Minute

func externalAutoCheckRecentlyChecked(statusPath string, now time.Time) bool {
	if statusPath == "" {
		return false
	}
	raw, _, err := readRegularNoFollowBounded(statusPath, maxHardenedConfigBytes)
	if err != nil {
		return false
	}
	var st core.SelfUpdateStatusView
	if json.Unmarshal(raw, &st) != nil {
		return false
	}
	if st.Phase != "up_to_date" || st.LastCheckedAt <= 0 {
		return false
	}
	elapsed := now.UTC().Sub(time.UnixMilli(st.LastCheckedAt))
	return elapsed >= 0 && elapsed < externalAutoCheckMinInterval
}

func externalUpdatePolicyAllows(dataDir string, now time.Time) bool {
	policyPath := filepath.Join(strings.TrimSpace(dataDir), "update-policy.json")
	raw, _, err := readRegularNoFollowBounded(policyPath, maxHardenedConfigBytes)
	if err != nil {
		return false
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		dirInfo, dErr := os.Lstat(filepath.Dir(policyPath))
		_, fileInfo, _ := readRegularNoFollowBounded(policyPath, maxHardenedConfigBytes)
		if dErr != nil || !validHardenedConfigStats(dirInfo, fileInfo) {
			return false
		}
	}
	var snap core.ExternalUpdatePolicySnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return false
	}
	mode := snap.Mode
	if mode == "" {
		mode = snap.Policy.Mode
	}
	if mode != "automatic" || snap.Pin != nil || snap.Policy.Pin != nil {
		return false
	}
	if snap.Policy.Window != nil && !snap.Policy.Window.Contains(now) {
		return false
	}
	return true
}

func waitForServerRestartReady(ctx context.Context, listen string, maxWait time.Duration) (core.Health, error) {
	deadline, cancel := context.WithTimeout(ctx, maxWait)
	defer cancel()
	for {
		h, err := readServerHealth(deadline, listen, core.RestartProbePath)
		if !h.InFlightMining {
			if err != nil {
				return h, err
			}
			return h, matchRestart(h, "", "", true)
		}
		select {
		case <-deadline.Done():
			return h, errors.New("mining transaction in flight; deferring update restart")
		case <-time.After(2 * time.Second):
		}
	}
}

func writeExternalUpdateStatus(statusPath string, view core.SelfUpdateStatusView) error {
	dir := filepath.Dir(statusPath)
	if err := ensureHardenedPrivateDir(dir); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(view, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	uid, gid := -1, -1
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		uid, gid, err = lookupLinuxUserGroup("fased-app")
		if err != nil {
			return err
		}
	}
	return writeHardenedFileAtomic(statusPath, raw, 0o600, uid, gid)
}
