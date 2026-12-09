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

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/localinstall"
	"github.com/fased-ai/fased-app/internal/providersecrets"
)

const doctorLowDiskBytes = 512 * 1024 * 1024

type doctorReport struct {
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

	srvCfg, hasServerCfg := loadDoctorServerConfig(absData)
	vaultKind, vaultReady := probeOSVaultReadOnly()
	rep := doctorReport{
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

	if info, statErr := os.Lstat(absData); statErr == nil && info.IsDir() {
		rep.DataDirExists = true
		if runtime.GOOS == "windows" || info.Mode().Perm()&0077 == 0 {
			rep.DataDirPrivate = true
		} else {
			rep.Warnings = append(rep.Warnings, "data directory permissions are wider than 0700")
			rep.Healthy = false
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		rep.Warnings = append(rep.Warnings, "data directory is not accessible")
		rep.Healthy = false
	}

	diskProbePath := absData
	if !rep.DataDirExists {
		diskProbePath = filepath.Dir(absData)
	}
	if freeBytes, ok := diskFreeBytes(diskProbePath); ok {
		rep.DiskFreeBytes = freeBytes
		if freeBytes < doctorLowDiskBytes {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("low free disk space (%d MiB available; recommend >= 512 MiB)", freeBytes/(1024*1024)))
			rep.Healthy = false
		}
	}

	coreDB := core.InspectSQLiteHealth(ctx, filepath.Join(absData, "core.sqlite"))
	agentsDB := core.InspectSQLiteHealth(ctx, filepath.Join(absData, "agents.sqlite"))
	rep.Databases = []core.SQLiteHealthReport{coreDB, agentsDB}
	for _, rel := range core.DiscoverOptionalStateSQLitePaths(absData) {
		p := filepath.Join(absData, filepath.FromSlash(rel))
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		db := core.InspectSQLiteHealth(ctx, p)
		db.Name = rel
		rep.Databases = append(rep.Databases, db)
	}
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
		if _, statErr := os.Lstat(clean); statErr != nil {
			continue
		}
		seenCustody[clean] = true
		db := core.InspectSQLiteHealth(ctx, clean)
		db.Name = cand.label
		rep.Databases = append(rep.Databases, db)
	}
	for _, db := range rep.Databases {
		if db.Exists && !db.Healthy {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s integrity check failed (%s)", db.Name, db.QuickCheck))
			rep.Healthy = false
		}
	}

	if paths, pErr := localinstall.DefaultPaths(); pErr == nil {
		if _, lErr := localinstall.Load(paths); lErr == nil {
			rep.InstallFound = true
		}
	}

	if c, cErr := core.NewClient(ctx, absData); cErr == nil {
		var health map[string]any
		if hErr := c.Do(ctx, http.MethodGet, "/api/v1/health", nil, &health); hErr == nil {
			rep.DaemonRunning = true
			rep.DaemonURL = c.Endpoint.URL
		}
		c.Close()
	} else if hasServerCfg && strings.TrimSpace(srvCfg.Listen) != "" {
		if probeHardenedHealth(ctx, srvCfg.Listen) {
			rep.DaemonRunning = true
			rep.DaemonURL = "http://" + strings.TrimSpace(srvCfg.Listen)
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
