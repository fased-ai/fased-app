package providers

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const codexVersion = "0.180.0"

// Official openai/codex rust-v0.180.0 release digests, pinned at build time.
// Never accept an archive location, checksum, or executable name from the UI.
type codexArtifact struct{ member, digest string }

var codexArtifacts = map[string]codexArtifact{
	"linux/amd64":   {"codex-x86_64-unknown-linux-musl", "5e71d014a798f154f0bf569f7b3b580b6506ddc3981fadbe8c7947c9bb8ea008"},
	"linux/arm64":   {"codex-aarch64-unknown-linux-musl", "4ed8e88d543f90fb5d695303f739f3ec50a515cf1d8cf04f6c24e3d5c9b7409c"},
	"darwin/amd64":  {"codex-x86_64-apple-darwin", "5254d568880ea6a8d255db68bd43d8e31e92a99e8b48514e23c5f3229a8beb9b"},
	"darwin/arm64":  {"codex-aarch64-apple-darwin", "831d567bcae971710c6f8ea876dc25c386d25b1f4c9149fad421e506ab5ade8a"},
	"windows/amd64": {"codex-x86_64-pc-windows-msvc.exe", "8ca51234e167abcb26fcb94dddfef4d5a6f643d5c532aef8e395b72031f6a91e"},
	"windows/arm64": {"codex-aarch64-pc-windows-msvc.exe", "2e6360e50fdbd8f0aedf64a0e8a00f6ae3e5d4fd1dda513cdc3026aad43c36af"},
}

func managedCodexPath() string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return ""
	}
	name := "codex"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(home, ".fased", "tools", "codex", codexVersion, name)
}

func managedCLIEnv(binary string, env []string) []string {
	if binary != "" && binary == managedCodexPath() {
		// An explicitly selected account takes precedence over the managed login.
		return mergeCLIEnv([]string{"CODEX_HOME=" + filepath.Join(filepath.Dir(filepath.Dir(binary)), "account")}, env)
	}
	return env
}

func canInstallCodex(binary string) bool {
	_, ok := codexArtifacts[runtime.GOOS+"/"+runtime.GOARCH]
	return binary == "codex" && ok && managedCodexPath() != "" && os.Geteuid() != 0
}

func managedCLIBinDirs() []string {
	var dirs []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		prefix := filepath.Join(home, ".fased", "tools", "cli-npm")
		dirs = append(dirs,
			filepath.Join(prefix, "node_modules", ".bin"),
			filepath.Join(prefix, "bin"),
		)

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

// A desktop service does not source nvm.sh. Only use an explicit default
// version and the official native payload, never shell aliases or npm scripts.
var defaultNodeVersion = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+$`)

func defaultNodeCodex() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) || arch == "" {
		return ""
	}
	root := filepath.Join(home, ".nvm")
	alias := filepath.Join(root, "alias", "default")
	if info, err := os.Lstat(alias); err != nil || !info.Mode().IsRegular() || info.Size() > 64 {
		return ""
	}
	data, err := os.ReadFile(alias)
	version := strings.TrimSpace(string(data))
	if err != nil || !defaultNodeVersion.MatchString(version) {
		return ""
	}
	triple := strings.TrimPrefix(codexArtifacts["linux/"+runtime.GOARCH].member, "codex-")
	path := filepath.Join(root, "versions/node", "v"+strings.TrimPrefix(version, "v"), "lib/node_modules/@openai/codex/node_modules/@openai", "codex-linux-"+arch, "vendor", triple, "bin/codex")
	if !regularExecutableFile(path) || !ValidCustomCLIBinaryPathForVendor(path, "codex") {
		return ""
	}
	return path
}

func FindCLIInManagedDirs(binary string) string {
	clean := strings.TrimSpace(binary)
	if clean == "" || strings.ContainsAny(clean, "/\\") {
		return ""
	}
	candidates := []string{clean}
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(clean), ".exe") && !strings.HasSuffix(strings.ToLower(clean), ".cmd") {
		candidates = []string{clean + ".cmd", clean + ".exe", clean}
	}
	if clean == "codex" {
		if path := managedCodexPath(); path != "" && regularExecutableFile(path) {
			return path
		}
	}
	if clean == "codex" {
		if path := defaultNodeCodex(); path != "" {
			return path
		}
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

func (s *Connections) installCLI(ctx context.Context, c AIConnectionCommand) (AIConnectionView, error) {
	if !s.cliSubscriptionsAvailable() || c.Provider != "openai" || (c.Binary != "" && c.Binary != "codex") || !canInstallCodex("codex") || c.BinaryPath != "" || c.ConfigDir != "" || c.ShadowHome != "" || c.LaunchArgs != "" {
		return AIConnectionView{}, errors.New("verified installation is available only for Codex under a supported non-root user account")
	}
	s.State.Mu.Lock()
	if s.State.cliInstalling {
		s.State.Mu.Unlock()
		return AIConnectionView{}, platform.Conflict
	}
	s.State.cliInstalling = true
	s.State.Mu.Unlock()
	defer func() { s.State.Mu.Lock(); s.State.cliInstalling = false; s.State.Mu.Unlock() }()
	runner := s.cliRunner()
	_, status, _ := resolveCLIConnectTarget(ctx, runner, "openai", "codex", "", "")
	if status.Installed && status.Problem != "" && status.BinaryPath != managedCodexPath() {
		return AIConnectionView{}, errors.New(status.Problem)
	}
	if !status.Installed || status.Problem != "" {
		asset := codexArtifacts[runtime.GOOS+"/"+runtime.GOARCH]
		installCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		req, err := http.NewRequestWithContext(installCtx, http.MethodGet, "https://github.com/openai/codex/releases/download/rust-v"+codexVersion+"/"+asset.member+".tar.gz", nil)
		if err != nil {
			return AIConnectionView{}, err
		}
		client := http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 3 || r.URL.Scheme != "https" || r.URL.Host != "release-assets.githubusercontent.com" {
				return http.ErrUseLastResponse
			}
			return nil
		}}
		resp, err := client.Do(req)
		if err != nil {
			return AIConnectionView{}, errors.New("Codex download failed. Check server access to GitHub or use manual setup")
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return AIConnectionView{}, fmt.Errorf("Codex download returned HTTP %d", resp.StatusCode)
		}
		if err := asset.install(installCtx, runner, resp.Body, managedCodexPath()); err != nil {
			return AIConnectionView{}, err
		}
	}
	s.probeHostCLIs(ctx, true)
	return s.AIConnection(c.Ref)
}

// Verify the complete download before extraction. Publish only after the staged
// executable passes its own version check, leaving any prior copy on failure.
func (a codexArtifact) install(ctx context.Context, runner CLIRunner, body io.Reader, dest string) error {
	dir := filepath.Dir(dest)
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) || dest != managedCodexPath() {
		return errors.New("invalid managed CLI destination")
	}
	for _, part := range []string{".fased", "tools", "codex", codexVersion} {
		home = filepath.Join(home, part)
		if err := os.Mkdir(home, 0700); err != nil && !os.IsExist(err) {
			return err
		}
		st, e := os.Lstat(home)
		if e != nil || !st.IsDir() || runtime.GOOS != "windows" && st.Mode().Perm()&0022 != 0 {
			return errors.New("managed CLI directory must be private and not a symbolic link")
		}
	}
	account := filepath.Join(filepath.Dir(dir), "account")
	if err := os.Mkdir(account, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	if info, err := os.Lstat(account); err != nil || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return errors.New("managed Codex account directory is not private")
	}
	stage, err := os.MkdirTemp(dir, ".stage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	f, err := os.CreateTemp(stage, "archive-")
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	const max = 200 << 20
	n, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(body, max+1))
	if err != nil || n > max || fmt.Sprintf("%x", hash.Sum(nil)) != a.digest {
		return errors.New("Codex archive verification failed. Previous installation preserved")
	}
	if _, err = f.Seek(0, 0); err != nil {
		return err
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	h, err := tr.Next()
	if err != nil || h.Name != a.member || h.Typeflag != tar.TypeReg || h.Size < 1 || h.Size > 512<<20 {
		return errors.New("unexpected Codex archive layout")
	}
	path := filepath.Join(stage, filepath.Base(dest))
	bin, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	_, err = io.CopyN(bin, tr, h.Size)
	if closeErr := bin.Close(); err != nil || closeErr != nil {
		return errors.New("cannot write staged Codex executable")
	}
	if probeCLIVersion(ctx, runner, path) != codexVersion {
		return errors.New("Codex version check failed. Previous installation preserved")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return os.Rename(path, dest)
}
