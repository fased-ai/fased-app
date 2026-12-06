package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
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
	case "status", "check", "self":
	default:
		return errors.New("usage: fased update [status|check|self]")
	}
	if action == "self" {
		return selfUpdateCLICommand(args, out, errOut)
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

func verifySwappedBinaryVersion(ctx context.Context, binaryPath string) error {
	vctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(vctx, binaryPath, "version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s version check failed: %w (%s)", filepath.Base(binaryPath), err, strings.TrimSpace(string(out)))
	}
	if strings.TrimSpace(string(out)) == "" {
		return fmt.Errorf("%s version output was empty", filepath.Base(binaryPath))
	}
	return nil
}

func waitForHealthyCore(ctx context.Context, dataDir string, timeout time.Duration) error {
	deadline, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		c, err := core.NewClient(deadline, dataDir)
		if err == nil {
			var health core.Health
			hErr := c.Do(deadline, http.MethodGet, "/api/v1/health", nil, &health)
			c.Close()
			if hErr == nil {
				return nil
			}
		}
		select {
		case <-deadline.Done():
			return fmt.Errorf("restarted core at %s did not become healthy within %s", dataDir, timeout)
		case <-ticker.C:
		}
	}
}

func probeCoreHealthy(ctx context.Context, dataDir string) bool {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c, err := core.NewClient(pctx, dataDir)
	if err != nil {
		return false
	}
	defer c.Close()
	var health core.Health
	return c.Do(pctx, http.MethodGet, "/api/v1/health", nil, &health) == nil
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

func readServerConfigBytes(cfgPath string) ([]byte, error) {
	raw, err := core.ReadPrivateFile(cfgPath)
	if err == nil || runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return raw, err
	}
	dirInfo, dErr := os.Lstat(filepath.Dir(cfgPath))
	fileInfo, fErr := os.Lstat(cfgPath)
	if dErr != nil || fErr != nil || !validHardenedConfigStats(dirInfo, fileInfo) {
		return nil, err
	}
	return os.ReadFile(cfgPath)
}

func findHardenedServerConfig(resolvedData, absTarget string) (serverConfig, bool) {
	candidates := []string{filepath.Join(resolvedData, serverConfigFile)}
	if runtime.GOOS == "linux" && hardenedServerFallbackDir != "" &&
		filepath.Clean(resolvedData) != filepath.Clean(hardenedServerFallbackDir) {
		candidates = append(candidates, filepath.Join(hardenedServerFallbackDir, serverConfigFile))
	}
	resolvedTarget := filepath.Clean(absTarget)
	if rt, err := filepath.EvalSymlinks(resolvedTarget); err == nil {
		resolvedTarget = filepath.Clean(rt)
	}
	for _, cfgPath := range candidates {
		raw, err := readServerConfigBytes(cfgPath)
		if err != nil {
			continue
		}
		var cfg serverConfig
		if json.Unmarshal(raw, &cfg) != nil || cfg.BinaryPath == "" {
			continue
		}
		binPath := cfg.BinaryPath
		if rb, rErr := filepath.EvalSymlinks(binPath); rErr == nil {
			binPath = rb
		}
		if filepath.Clean(filepath.Dir(binPath)) == resolvedTarget {
			return cfg, true
		}
	}
	return serverConfig{}, false
}

func buildSelfUpdateLifecycleHooks(dataDir, targetDir string) (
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

	paths := localinstall.Paths{Root: absTarget, Data: resolvedData}
	if m, loadErr := localinstall.Load(paths); loadErr == nil && filepath.Clean(m.Root) == filepath.Clean(absTarget) {
		priorVersion := m.Version
		engineKey := localinstall.EngineName()
		priorSHA := m.Files[engineKey]
		before = func(ctx context.Context) (bool, error) {
			st, stErr := localinstall.Status(ctx, paths)
			if stErr != nil || !st.Active {
				return false, nil
			}
			if stopErr := localinstall.Stop(ctx, paths); stopErr != nil {
				return true, stopErr
			}
			return true, nil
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
			return waitForHealthyCore(ctx, resolvedData, 15*time.Second)
		}
		rollback = func(ctx context.Context, wasRunning bool) error {
			var errs []error
			if priorSHA != "" {
				if _, recErr := localinstall.RecordEngineSwap(paths, priorVersion, priorSHA); recErr != nil {
					errs = append(errs, recErr)
				}
			}
			if wasRunning {
				if startErr := localinstall.Start(ctx, paths); startErr != nil {
					errs = append(errs, startErr)
				} else if hErr := waitForHealthyCore(ctx, resolvedData, 15*time.Second); hErr != nil {
					errs = append(errs, hErr)
				}
			}
			return errors.Join(errs...)
		}
		return before, after, rollback
	}

	if cfg, ok := findHardenedServerConfig(resolvedData, absTarget); ok {
		if cfg.Hardened {
			listen := cfg.Listen
			before = func(ctx context.Context) (bool, error) {
				wasRunning := probeHardenedHealth(ctx, listen) || probeCoreHealthy(ctx, resolvedData)
				if !wasRunning {
					return false, nil
				}
				if stopErr := controlHardenedServerService(ctx, "stop"); stopErr != nil {
					return true, stopErr
				}
				return true, nil
			}
			after = func(ctx context.Context, wasRunning bool, _ string, _ map[string]string) error {
				if !wasRunning {
					return nil
				}
				if startErr := controlHardenedServerService(ctx, "start"); startErr != nil {
					return startErr
				}
				return serverHardenedHealthProbe(ctx, listen, serverHardenedHealthTimeout)
			}
			rollback = func(ctx context.Context, wasRunning bool) error {
				if !wasRunning {
					return nil
				}
				if startErr := controlHardenedServerService(ctx, "start"); startErr != nil {
					return startErr
				}
				return serverHardenedHealthProbe(ctx, listen, serverHardenedHealthTimeout)
			}
			return before, after, rollback
		}
		manager := cfg.ServiceManager
		if norm, nErr := normalizeServerServiceManager(manager); nErr == nil {
			manager = norm
		}
		unitPath := cfg.UnitPath
		before = func(ctx context.Context) (bool, error) {
			wasRunning := probeCoreHealthy(ctx, resolvedData)
			if !wasRunning {
				return false, nil
			}
			if stopErr := controlServerService(ctx, manager, unitPath, "stop"); stopErr != nil {
				return true, stopErr
			}
			return true, nil
		}
		after = func(ctx context.Context, wasRunning bool, _ string, _ map[string]string) error {
			if !wasRunning {
				return nil
			}
			if startErr := controlServerService(ctx, manager, unitPath, "start"); startErr != nil {
				return startErr
			}
			return waitForHealthyCore(ctx, resolvedData, 15*time.Second)
		}
		rollback = func(ctx context.Context, wasRunning bool) error {
			if !wasRunning {
				return nil
			}
			if startErr := controlServerService(ctx, manager, unitPath, "start"); startErr != nil {
				return startErr
			}
			return waitForHealthyCore(ctx, resolvedData, 15*time.Second)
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

	triggered := false
	if trigPath := strings.TrimSpace(*triggerFile); trigPath != "" {
		if info, statErr := os.Lstat(trigPath); statErr == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				return fmt.Errorf("refusing non-regular trigger file %s", trigPath)
			}
			if rmErr := os.Remove(trigPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return fmt.Errorf("consume trigger file: %w", rmErr)
			}
			triggered = true
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
	}

	if *respectPolicy && !triggered && !*checkOnly {
		if !externalUpdatePolicyAllows(*dataDir, time.Now()) {
			if *jsonOut {
				_ = json.NewEncoder(out).Encode(map[string]any{"skipped": true, "reason": "policy_not_automatic"})
			}
			return nil
		}
	}

	opts := update.CLISelfUpdateOptions{
		CurrentVersion:      core.Version,
		TargetDir:           dir,
		ManifestURL:         rawManifestURL,
		ManifestPubKey:      pubKey,
		CheckOnly:           *checkOnly,
		AllowLoopbackMirror: *allowLoopbackMirror,
		CACertPEM:           caPEM,
		VerifyNew:           verifySwappedBinaryVersion,
	}
	if !*noRestart && !*checkOnly {
		opts.BeforeSwap, opts.AfterSwap, opts.AfterRollback = buildSelfUpdateLifecycleHooks(*dataDir, dir)
	}

	attemptMs := time.Now().UTC().UnixMilli()
	extStatusPath := strings.TrimSpace(*statusFile)
	if extStatusPath != "" && !*checkOnly {
		writeExternalUpdateStatus(extStatusPath, core.SelfUpdateStatusView{
			CanApply:       true,
			Phase:          "applying",
			CurrentVersion: core.Version,
			LastAttemptAt:  attemptMs,
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := update.SelfUpdateCLI(ctx, opts)
	doneMs := time.Now().UTC().UnixMilli()
	if extStatusPath != "" && !*checkOnly {
		view := core.SelfUpdateStatusView{
			CanApply:          true,
			CurrentVersion:    core.Version,
			TargetVersion:     res.LatestVersion,
			LastCheckedAt:     doneMs,
			LastAttemptAt:     attemptMs,
			RolledBack:        res.RolledBack,
			SignatureVerified: res.SignatureOK,
		}
		switch {
		case err != nil:
			view.Phase = "error"
			view.LastError = err.Error()
		case !res.UpdateAvailable || !res.Applied:
			view.Phase = "up_to_date"
		default:
			view.Phase = "up_to_date"
			view.CurrentVersion = res.LatestVersion
			view.LastAppliedAt = doneMs
		}
		writeExternalUpdateStatus(extStatusPath, view)
	}
	if err != nil {
		if *jsonOut && res.RolledBack {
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

func externalUpdatePolicyAllows(dataDir string, now time.Time) bool {
	policyPath := filepath.Join(strings.TrimSpace(dataDir), "update-policy.json")
	raw, err := readServerConfigBytes(policyPath)
	if err != nil {
		return false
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

func writeExternalUpdateStatus(statusPath string, view core.SelfUpdateStatusView) {
	if err := writeHardenedPrivateJSON(statusPath, view); err != nil {
		return
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = serverHardenedOwnershipFix(ctx, statusPath, "")
	}
}
