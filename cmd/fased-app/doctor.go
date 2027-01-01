package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/localinstall"
	"github.com/fased-ai/fased-app/internal/providersecrets"
)

type installationIdentity struct {
	Engine             string `json:"engine"`
	CLI                string `json:"cli,omitempty"`
	RunningEngineMatch bool   `json:"runningEngineMatch"`
	CLIConflict        bool   `json:"cliConflict"`
	DesktopLaunchers   int    `json:"desktopLaunchers"`
	UpdateOwner        string `json:"updateOwner"`
	RunningVersion     string `json:"runningVersion,omitempty"`
	Signer             string `json:"signer"`
	Recovery           string `json:"recovery"`
}

func identifyInstallation(engine string) installationIdentity {
	i := installationIdentity{Engine: engine, UpdateOwner: "unverified", Signer: "unverified", Recovery: "verification required"}
	if cmd, err := exec.LookPath("fased"); err == nil || cmd != "" {
		i.CLI = cmd
		a, e := os.Stat(engine)
		b, f := os.Stat(cmd)
		i.CLIConflict = e != nil || f != nil || !os.SameFile(a, b)
	}
	if home, err := os.UserHomeDir(); err == nil && runtime.GOOS == "linux" {
		for _, dir := range []string{filepath.Join(home, ".local", "share", "applications"), "/usr/local/share/applications", "/usr/share/applications"} {
			entries, _ := os.ReadDir(dir)
			for _, entry := range entries {
				name := entry.Name()
				if !entry.IsDir() && strings.HasSuffix(name, ".desktop") && (strings.HasPrefix(name, "org.fased.") || name == "fased.desktop" || name == "fased-app.desktop") {
					i.DesktopLaunchers++
				}
			}
		}
	}
	return i
}

func (i installationIdentity) print(out io.Writer) {
	fmt.Fprintf(out, "  Invoked:      %q (running version: %s)\n  Update owner: %s\n  Signer:       %s\n  Recovery:     %s\n", i.Engine, i.RunningVersion, i.UpdateOwner, i.Signer, i.Recovery)
	if i.RunningEngineMatch {
		fmt.Fprintln(out, "  Core:         same executable as running instance")
	}
	if i.CLIConflict {
		fmt.Fprintf(out, "  CLI conflict: %q resolves to a different file. Use the verified engine path.\n", i.CLI)
	}
	if i.DesktopLaunchers > 1 {
		fmt.Fprintf(out, "  Desktop:      %d launchers found. Check their targets before updating.\n", i.DesktopLaunchers)
	}
}

type doctorReport struct {
	Installation   installationIdentity      `json:"installation"`
	Version        string                    `json:"version"`
	OS             string                    `json:"os"`
	Arch           string                    `json:"arch"`
	DataDir        string                    `json:"dataDir"`
	DataDirExists  bool                      `json:"dataDirExists"`
	DataDirPrivate bool                      `json:"dataDirPrivate"`
	Hardened       bool                      `json:"hardened,omitempty"`
	SignerDataDir  string                    `json:"signerDataDir,omitempty"`
	DiskFreeBytes  uint64                    `json:"diskFreeBytes,omitempty"`
	DaemonRunning  bool                      `json:"daemonRunning"`
	DaemonURL      string                    `json:"daemonUrl,omitempty"`
	OSVaultKind    string                    `json:"osVaultKind"`
	OSVaultReady   bool                      `json:"osVaultReady"`
	InstallFound   bool                      `json:"installFound"`
	ServerConfig   bool                      `json:"serverConfig"`
	Databases      []core.SQLiteHealthReport `json:"databases"`
	Tools          map[string]bool           `json:"tools"`
	Healthy        bool                      `json:"healthy"`
	Warnings       []string                  `json:"warnings,omitempty"`
}

func probeOSVaultReadOnly() (string, bool) {
	switch runtime.GOOS {
	case "linux":
		if os.Getenv("CREDENTIALS_DIRECTORY") != "" {
			if _, err := os.Stat(filepath.Join(os.Getenv("CREDENTIALS_DIRECTORY"), providersecrets.CredentialName)); err == nil {
				return "systemd-creds", true
			}
		}
		for _, credName := range []string{providersecrets.CredentialName, hardenedSignerCredName} {
			if info, err := os.Stat(filepath.Join(hardenedDefaultCredDir, credName)); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
				return "systemd-creds-encrypted", true
			}
		}
		if _, err := exec.LookPath("secret-tool"); err == nil {
			return "secret-service", true
		}
		if _, err := exec.LookPath("systemd-creds"); err == nil {
			return "systemd-creds-available", true
		}
		return "none", false
	case "darwin":
		if _, err := os.Stat("/usr/bin/security"); err == nil {
			return "macos-keychain", true
		}
		return "none", false
	case "windows":
		return "windows-dpapi", true
	default:
		return "none", false
	}
}

func loadDoctorServerConfig(absData string) (*serverConfig, bool) {
	candidates := []string{filepath.Join(absData, serverConfigFile)}
	if hPath := hardenedConfigPath(absData); hPath != candidates[0] {
		candidates = append([]string{hPath}, candidates...)
	}
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var cfg serverConfig
		if json.Unmarshal(raw, &cfg) == nil {
			return &cfg, true
		}
	}
	return nil, false
}

func doctorCommand(args []string, out, errOut io.Writer) error {
	defaultData, err := defaultDir()
	if err != nil {
		return err
	}
	f := flag.NewFlagSet("doctor", flag.ContinueOnError)
	f.SetOutput(errOut)
	dataDir := f.String("data-dir", defaultData, "private instance state directory")
	required := f.Bool("require-running", false, "check local Core and supervised workers only, returning an error unless healthy")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	visited := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { visited[fl.Name] = true })
	if !visited["data-dir"] && runtime.GOOS == "linux" && os.Geteuid() == 0 {
		if hCfg, ok := loadDoctorServerConfig(hardenedDefaultAppDataDir); ok && hCfg.Hardened && strings.TrimSpace(hCfg.DataDir) != "" {
			*dataDir = hCfg.DataDir
		} else if _, err := os.Stat(hardenedDefaultAppDataDir); err == nil {
			*dataDir = hardenedDefaultAppDataDir
		}
	}
	absData, err := filepath.Abs(*dataDir)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if *required {
		return workerDoctor(ctx, absData, *jsonOut, out)
	}
	srvCfg, hasServerCfg := loadDoctorServerConfig(absData)
	vaultKind, vaultReady := probeOSVaultReadOnly()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	rep := doctorReport{
		Installation: identifyInstallation(exe),
		Version:      core.Version,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		DataDir:      absData,
		Hardened:     hasServerCfg && srvCfg.Hardened,
		OSVaultKind:  vaultKind,
		OSVaultReady: vaultReady,
		ServerConfig: hasServerCfg,
		Tools:        map[string]bool{},
		Healthy:      true,
	}
	if hasServerCfg && strings.TrimSpace(srvCfg.SignerDataDir) != "" {
		rep.SignerDataDir = srvCfg.SignerDataDir
	}

	rep.Databases = core.InspectStateSQLiteHealth(ctx, absData)
	custodyCandidates := []struct {
		label string
		path  string
	}{
		{"signer-vault/custody.sqlite", filepath.Join(absData, "signer-vault", "custody.sqlite")},
	}
	if rep.SignerDataDir != "" {
		custodyCandidates = append(custodyCandidates,
			struct{ label, path string }{"custody.sqlite", filepath.Join(rep.SignerDataDir, "custody.sqlite")},
			struct{ label, path string }{"signer-vault/custody.sqlite", filepath.Join(rep.SignerDataDir, "signer-vault", "custody.sqlite")},
		)
	}
	seenCustody := map[string]bool{}
	for _, cand := range custodyCandidates {
		clean := filepath.Clean(cand.path)
		if seenCustody[clean] {
			continue
		}
		seenCustody[clean] = true
		db := core.InspectSQLiteHealth(ctx, clean)
		if db.QuickCheck == "missing" {
			continue
		}
		db.Name = cand.label
		rep.Databases = append(rep.Databases, db)
	}

	if paths, pErr := localinstall.DefaultPaths(); pErr == nil {
		if m, lErr := localinstall.Load(paths); lErr == nil && filepath.Clean(m.Data) == absData {
			rep.InstallFound = true
			rep.Installation.UpdateOwner = "managed Local"
		}
	}

	if hasServerCfg && filepath.Clean(srvCfg.DataDir) == absData {
		rep.Installation.UpdateOwner = "server"
	}
	if c, cErr := core.NewClient(ctx, absData); cErr == nil {
		var health core.Health
		var same bool
		probe := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
			same = core.SameIPCExecutable(info.Conn)
		}})
		route := core.RestartProbePath
		for _, db := range rep.Databases {
			if db.QuickCheck == "unverified-wal" && strings.HasPrefix(db.Name, "marketdata/") {
				route += "&partitions=check"
				break
			}
		}
		if hErr := c.Do(probe, http.MethodGet, route, nil, &health); hErr == nil && health.Status == "ok" && health.InstanceID == c.Endpoint.InstanceID {
			if same {
				applyPartitionChecks(rep.Databases, health.MarketPartitions)
			}
			if ok, reported := health.Capabilities["workersHealthy"]; reported && !ok {
				rep.Healthy = false
				rep.Warnings = append(rep.Warnings, "Core workers need attention. Check System Doctor before restarting.")
			}
			rep.Installation.RunningVersion = health.Version
			rep.Installation.RunningEngineMatch = same
			if same && !hasServerCfg && !rep.InstallFound && !health.Capabilities["updater"] {
				rep.Installation.UpdateOwner = "private Local (manual, no managed updater)"
			}
			if health.Capabilities["protectedSigner"] {
				rep.Installation.Signer = "protected and responding"
			}
			if rep.Installation.UpdateOwner == "unverified" && health.Capabilities["updater"] {
				rep.Installation.UpdateOwner = "running updater (installation unverified)"
			}
			rep.DaemonRunning = true
			rep.DaemonURL = c.Endpoint.URL
		}
		c.Close()
	} else if hasServerCfg && strings.TrimSpace(srvCfg.Listen) != "" {
		if h, err := readServerHealth(ctx, srvCfg.Listen, core.RestartProbePath); err == nil {
			rep.Installation.RunningVersion = h.Version
			if h.Capabilities["protectedSigner"] {
				rep.Installation.Signer = "protected and responding"
			}
			rep.DaemonRunning = true
			rep.DaemonURL = "http://" + strings.TrimSpace(srvCfg.Listen)
		}
	}

	storage := core.InspectStorage(absData, rep.Databases)
	rep.DataDirExists, rep.DataDirPrivate, rep.DiskFreeBytes = storage.Exists, storage.Private, storage.FreeBytes
	rep.Warnings = append(rep.Warnings, storage.Warnings...)
	rep.Healthy = rep.Healthy && len(storage.Warnings) == 0

	if !rep.DaemonRunning {
		if _, err := os.Lstat(filepath.Join(absData, "endpoint.json")); !errors.Is(err, os.ErrNotExist) {
			rep.Healthy = false
			rep.Warnings = append(rep.Warnings, "Core endpoint present but process health could not be verified.")
		}
	}
	for _, bin := range []string{"codex", "claude", "gemini", "grok", "antigravity", "tailscale", "bwrap"} {
		_, lookErr := exec.LookPath(bin)
		rep.Tools[bin] = lookErr == nil
	}
	if !rep.OSVaultReady {
		rep.Warnings = append(rep.Warnings, "native OS secret vault unavailable; background tasks require passphrase unlock")
	}

	if *jsonOut {
		return json.NewEncoder(out).Encode(rep)
	}
	fmt.Fprintf(out, "Fased Doctor (%s %s/%s)\n", rep.Version, rep.OS, rep.Arch)
	rep.Installation.print(out)
	fmt.Fprintf(out, "  Data dir:     %s (exists=%v private=%v)\n", rep.DataDir, rep.DataDirExists, rep.DataDirPrivate)
	if rep.DiskFreeBytes > 0 {
		fmt.Fprintf(out, "  Disk free:    %d MiB\n", rep.DiskFreeBytes/(1024*1024))
	}
	fmt.Fprintf(out, "  Daemon:       running=%v", rep.DaemonRunning)
	if rep.DaemonURL != "" {
		fmt.Fprintf(out, " (%s)", rep.DaemonURL)
	}
	fmt.Fprintln(out)
	fmt.Fprintf(out, "  OS vault:     %s (ready=%v)\n", rep.OSVaultKind, rep.OSVaultReady)
	for _, db := range rep.Databases {
		fmt.Fprintf(out, "  Database:     %s exists=%v bytes=%d wal=%d check=%s\n", db.Name, db.Exists, db.Bytes, db.WALBytes, db.QuickCheck)
	}
	for _, w := range rep.Warnings {
		fmt.Fprintf(out, "  Warning:      %s\n", w)
	}
	return nil
}

// A supervisor must not open offline databases, start an engine or interpret
// readiness to restart as worker health. Require a local instance match.
func probeWorkers(ctx context.Context, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := os.Lstat(filepath.Join(dir, "endpoint.json")); errors.Is(err, os.ErrNotExist) {
		return "offline"
	}
	c, err := core.NewClient(ctx, dir)
	if err == nil {
		defer c.Close()
		var health core.Health
		err = c.Do(ctx, http.MethodGet, core.WorkerProbePath, nil, &health)
		if err == nil {
			ready, ok := health.Capabilities["workersHealthy"]
			if !ok || health.Status != "ok" || health.InstanceID == "" || health.InstanceID != c.Endpoint.InstanceID || health.APIVersion != core.APIVersion {
				return "unverified"
			}
			if !ready || health.MiningStartupIssue != "" {
				return "degraded"
			}
			return "running"
		}
	}
	if ctx.Err() != nil || errors.Is(err, core.ErrCoreUnavailable) {
		return "unresponsive"
	}
	return "unverified"
}

func workerDoctor(ctx context.Context, dir string, jsonOut bool, out io.Writer) error {
	state := probeWorkers(ctx, dir)
	healthy := state == "running"
	if jsonOut {
		if err := json.NewEncoder(out).Encode(struct {
			State   string `json:"state"`
			Healthy bool   `json:"healthy"`
		}{state, healthy}); err != nil {
			return err
		}
	} else if _, err := fmt.Fprintln(out, "Core workers:", state); err != nil {
		return err
	}
	if !healthy {
		return errors.New("Core worker health not confirmed")
	}
	return nil
}

// Replace only an inconclusive offline check with a unique successful read
// from the same executable and instance. Preserve all other local findings.
func applyPartitionChecks(local, checked []core.SQLiteHealthReport) {
	byName := make(map[string]core.SQLiteHealthReport, len(checked))
	for _, r := range checked {
		if _, dup := byName[r.Name]; dup {
			return
		}
		byName[r.Name] = r
	}
	for i, r := range local {
		if r.QuickCheck != "unverified-wal" || !strings.HasPrefix(r.Name, "marketdata/") {
			continue
		}
		if v, ok := byName[r.Name]; ok && v.Exists && v.Healthy && v.QuickCheck == "ok" {
			local[i] = v
		}
	}
}
