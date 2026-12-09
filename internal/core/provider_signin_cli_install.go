package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var allowedCLINpmPackages = map[string]string{
	"codex":  "@openai/codex",
	"claude": "@anthropic-ai/claude-code",
	"gemini": "@google/gemini-cli",
	"grok":   "@xai-org/grok-cli",
}

func cliInstallNPMPackage(binary string) string {
	return allowedCLINpmPackages[strings.TrimSpace(binary)]
}

func managedCLINpmPrefix() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".fased", "tools", "cli-npm")
}

func managedCLIBinDirs() []string {
	var dirs []string
	if prefix := managedCLINpmPrefix(); prefix != "" {
		dirs = append(dirs,
			filepath.Join(prefix, "node_modules", ".bin"),
			filepath.Join(prefix, "bin"),
		)
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		dirs = append(dirs,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".npm-global", "bin"),
		)
	}
	if runtime.GOOS != "windows" {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	return dirs
}

func findCLIInManagedDirs(binary string) string {
	clean := strings.TrimSpace(binary)
	if clean == "" || strings.ContainsAny(clean, "/\\") {
		return ""
	}
	candidates := []string{clean}
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(clean), ".exe") && !strings.HasSuffix(strings.ToLower(clean), ".cmd") {
		candidates = []string{clean + ".cmd", clean + ".exe", clean}
	}
	for _, dir := range managedCLIBinDirs() {
		for _, name := range candidates {
			cand := filepath.Join(dir, name)
			if regularExecutableFile(cand) {
				return cand
			}
		}
	}
	return ""
}

func resolveNPMBinary(runner providerCLIRunner) string {
	if runner == nil {
		return ""
	}
	if p, err := runner.LookPath("npm"); err == nil && p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		if p, err := runner.LookPath("npm.cmd"); err == nil && p != "" {
			return p
		}
	}
	return ""
}

func npmAvailable(runner providerCLIRunner) bool {
	return resolveNPMBinary(runner) != ""
}

func (s *Store) installCLIViaNPM(ctx context.Context, c AIConnectionCommand) (AIConnectionView, error) {
	if !s.cliSubscriptionsAvailable() {
		return AIConnectionView{}, errors.New("CLI subscriptions are held in this build")
	}
	runner := s.cliRunner()
	spec, status, ok := resolveCLIConnectTargetWithShadow(ctx, runner, c.Provider, c.Binary, "", "", "")
	if !ok {
		return AIConnectionView{}, errors.New("select a supported CLI subscription provider")
	}
	if spec.Binary == "antigravity" {
		return AIConnectionView{}, errors.New("Antigravity ACP requires desktop installation; run antigravity acp and click Check again")
	}
	pkg := cliInstallNPMPackage(spec.Binary)
	if pkg == "" {
		return AIConnectionView{}, errors.New(spec.Label + " does not support automated npm installation")
	}
	if status.Installed {
		s.probeHostCLIs(ctx, true)
		return s.AIConnection(c.Ref)
	}
	npmPath := resolveNPMBinary(runner)
	if npmPath == "" {
		return AIConnectionView{}, errors.New("Node.js (npm) is required to auto-install " + spec.Label + "; install Node.js or run: " + spec.InstallHint)
	}
	prefix := managedCLINpmPrefix()
	if prefix == "" {
		return AIConnectionView{}, errors.New("cannot resolve user home directory for managed CLI install")
	}

	s.provider.mu.Lock()
	if s.provider.cliInstalling {
		s.provider.mu.Unlock()
		return AIConnectionView{}, ErrConflict
	}
	s.provider.cliInstalling = true
	s.provider.mu.Unlock()
	defer func() {
		s.provider.mu.Lock()
		s.provider.cliInstalling = false
		s.provider.mu.Unlock()
	}()

	if _, isOS := runner.(osCLIRunner); isOS {
		if err := os.MkdirAll(prefix, 0o700); err != nil {
			return AIConnectionView{}, errors.New("cannot create managed CLI tools directory")
		}
	}

	installCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	args := []string{"install", "--prefix", prefix, "--no-fund", "--no-audit", pkg}
	_, errOut, code, runErr := runner.Run(installCtx, npmPath, args, "")
	if code != 0 || runErr != nil {
		msg := sanitizeDiagValue(stripANSI(string(errOut)), 200)
		if msg != "" {
			return AIConnectionView{}, errors.New("failed to install " + spec.Label + ": " + msg)
		}
		return AIConnectionView{}, errors.New("failed to install " + spec.Label + "; run: " + spec.InstallHint)
	}

	s.probeHostCLIs(ctx, true)
	signalStoreChange(s)
	return s.AIConnection(c.Ref)
}
