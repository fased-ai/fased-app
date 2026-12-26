package providers

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/auth"
)

// HostCLIStatus describes whether a supported official vendor CLI is installed
// and already signed in under the OS account running Fased Core. Fased never
// reads or scrapes raw CLI token files; authentication stays owned by each CLI.
type HostCLIStatus struct {
	Provider       string   `json:"provider"`
	Binary         string   `json:"binary"`
	Label          string   `json:"label"`
	Transport      string   `json:"transport,omitempty"`
	Version        string   `json:"version,omitempty"`
	BinaryPath     string   `json:"binaryPath,omitempty"`
	Installed      bool     `json:"installed"`
	Authenticated  bool     `json:"authenticated"`
	Account        string   `json:"account,omitempty"`
	SupportsDevice bool     `json:"supportsDevice"`
	Problem        string   `json:"problem,omitempty"`
	Managed        bool     `json:"managed,omitempty"`
	CanAutoInstall bool     `json:"canAutoInstall,omitempty"`
	LoginCommand   string   `json:"loginCommand"`
	InstallHint    string   `json:"installHint"`
	Models         []string `json:"models,omitempty"`
}

// CLIAuthView exposes an active or recently finished headless CLI login attempt
// so web and remote UIs can show a device verification URL and short code.
type CLIAuthView struct {
	Ref             string `json:"ref,omitempty"`
	ID              string `json:"id"`
	Provider        string `json:"provider"`
	Binary          string `json:"binary"`
	State           string `json:"state"`
	VerificationURL string `json:"verificationUrl,omitempty"`
	UserCode        string `json:"userCode,omitempty"`
	Message         string `json:"message,omitempty"`
	ExpiresAt       int64  `json:"expiresAt"`
}

type cliProviderSpec struct {
	Provider       string
	Binary         string
	Label          string
	Transport      string
	SupportsDevice bool
	LoginCommand   string
	InstallHint    string
	Models         []string
}

var supportedCLIProviders = []cliProviderSpec{
	{
		Provider:       "openai",
		Binary:         "codex",
		Label:          "Codex CLI",
		Transport:      "cli",
		SupportsDevice: true,
		LoginCommand:   "codex login --device-auth",
		InstallHint:    "https://github.com/openai/codex/releases/tag/rust-v" + codexVersion,
		Models:         []string{"gpt-5.4", "gpt-5.4-mini", "gpt-5.3-codex"},
	},
	{
		Provider:       "anthropic",
		Binary:         "claude",
		Label:          "Claude Code",
		Transport:      "cli",
		SupportsDevice: false,
		LoginCommand:   "claude auth login",
		InstallHint:    "Independent client only. Subscription setup is on hold.",
		Models:         []string{"claude-sonnet-4-6", "claude-opus-4-6", "claude-haiku-4-5"},
	},
	{
		Provider:       "google",
		Binary:         "antigravity",
		Label:          "Antigravity ACP",
		Transport:      "acp",
		SupportsDevice: false,
		LoginCommand:   antigravityLoginCommand,
		InstallHint:    antigravityInstallHint,
	},
	{
		Provider:       "google",
		Binary:         "gemini",
		Label:          "Gemini CLI",
		Transport:      "cli",
		SupportsDevice: false,
		LoginCommand:   "gemini",
		InstallHint:    "Gemini CLI installation is on hold.",
		Models:         []string{"gemini-2.5-pro", "gemini-2.5-flash"},
	},
	{
		Provider:       "xai",
		Binary:         "grok",
		Label:          "Grok CLI",
		Transport:      "cli",
		SupportsDevice: true,
		LoginCommand:   "grok login --device-auth",
		InstallHint:    "Grok CLI installation is on hold.",
		Models:         []string{"grok-4.7", "grok-4-fast"},
	},
}

func cliSpecsForProvider(provider string) []cliProviderSpec {
	var out []cliProviderSpec
	for _, spec := range supportedCLIProviders {
		if spec.Provider == provider {
			out = append(out, spec)
		}
	}
	return out
}

func cliSpecForTarget(provider, binary string) (cliProviderSpec, bool) {
	if binary == "" {
		return cliSpecForProvider(provider)
	}
	for _, spec := range supportedCLIProviders {
		if spec.Provider == provider && spec.Binary == binary {
			return spec, true
		}
	}
	return cliProviderSpec{}, false
}

func cliSpecForProvider(provider string) (cliProviderSpec, bool) {
	for _, spec := range supportedCLIProviders {
		if spec.Provider == provider {
			return spec, true
		}
	}
	return cliProviderSpec{}, false
}

func validCLIProvider(provider string) bool {
	_, ok := cliSpecForProvider(provider)
	return ok
}

type cliProviderCredential struct {
	Identity   string `json:"identity,omitempty"`
	Version    int    `json:"version"`
	Provider   string `json:"provider"`
	Binary     string `json:"binary"`
	BinaryPath string `json:"binaryPath,omitempty"`
	ConfigDir  string `json:"configDir,omitempty"`
	ShadowHome string `json:"shadowHome,omitempty"`
	LaunchArgs string `json:"launchArgs,omitempty"`
}

func ParseCLIProviderCredential(raw []byte) (cliProviderCredential, bool) {
	var c cliProviderCredential
	if len(raw) == 0 || len(raw) > 2048 || !UniqueJSON(raw, 2048) || json.Unmarshal(raw, &c) != nil {
		return cliProviderCredential{}, false
	}
	spec, ok := cliSpecForTarget(c.Provider, c.Binary)
	if !ok || c.Version != 1 || c.Binary != spec.Binary {
		return cliProviderCredential{}, false
	}
	c.BinaryPath = strings.TrimSpace(c.BinaryPath)
	c.ConfigDir = strings.TrimSpace(c.ConfigDir)
	c.ShadowHome = strings.TrimSpace(c.ShadowHome)
	c.LaunchArgs = strings.TrimSpace(c.LaunchArgs)
	if c.BinaryPath != "" && !ValidCustomCLIBinaryPathForVendor(c.BinaryPath, spec.Binary) {
		return cliProviderCredential{}, false
	}
	if c.ConfigDir != "" && !ValidCLIConfigDir(c.ConfigDir) {
		return cliProviderCredential{}, false
	}
	if c.ShadowHome != "" && (spec.Binary != "codex" || !ValidCLIConfigDir(c.ShadowHome)) {
		return cliProviderCredential{}, false
	}
	if c.LaunchArgs != "" {
		if _, err := ParseSafeCLILaunchArgs(c.LaunchArgs); err != nil {
			return cliProviderCredential{}, false
		}
	}
	return c, true
}

func encodeCLIProviderCredentialFull(provider, binary, binaryPath, configDir, shadowHome, launchArgs string) ([]byte, error) {
	spec, ok := cliSpecForTarget(provider, binary)
	if !ok {
		return nil, errors.New("unsupported CLI subscription provider")
	}
	binaryPath = strings.TrimSpace(binaryPath)
	configDir = strings.TrimSpace(configDir)
	shadowHome = strings.TrimSpace(shadowHome)
	launchArgs = strings.TrimSpace(launchArgs)
	if binaryPath != "" && !ValidCustomCLIBinaryPath(binaryPath) {
		return nil, errors.New("invalid CLI binary path")
	}
	if configDir != "" && !ValidCLIConfigDir(configDir) {
		return nil, errors.New("invalid CLI config directory")
	}
	if shadowHome != "" {
		if spec.Binary != "codex" {
			return nil, errors.New("shadow home is only supported for Codex CLI")
		}
		if !ValidCLIConfigDir(shadowHome) {
			return nil, errors.New("invalid CLI shadow home path")
		}
	}
	if launchArgs != "" {
		if !utf8.ValidString(launchArgs) {
			return nil, errors.New("invalid launch arguments")
		}
		if _, err := ParseSafeCLILaunchArgs(launchArgs); err != nil {
			return nil, err
		}
	}
	return json.Marshal(cliProviderCredential{
		Version:    1,
		Provider:   spec.Provider,
		Binary:     spec.Binary,
		BinaryPath: binaryPath,
		ConfigDir:  configDir,
		ShadowHome: shadowHome,
		LaunchArgs: launchArgs,
	})
}

type CLIRunner interface {
	LookPath(binary string) (string, error)
	Run(ctx context.Context, binary string, args []string, stdin string) (stdout []byte, stderr []byte, exitCode int, err error)
	Start(ctx context.Context, binary string, args []string, stdin string) (stdout io.ReadCloser, stderr io.ReadCloser, wait func() error, kill func(), err error)
	FileExistsNonEmpty(path string) bool
}

type envCLIRunner interface {
	StartWithEnv(ctx context.Context, binary string, args []string, stdin string, extraEnv []string) (stdout io.ReadCloser, stderr io.ReadCloser, wait func() error, kill func(), err error)
}

type OsCLIRunner struct{}

func SanitizedCLIEnv() []string {
	return safeCLIEnv("NO_COLOR=1")
}

func (OsCLIRunner) LookPath(binary string) (string, error) {
	// Keep embedded subscription mediation disabled even for saved host paths.
	if strings.TrimSuffix(strings.ToLower(filepath.Base(binary)), ".exe") == "claude" {
		return "", errors.New("embedded Claude subscription access is unavailable")
	}
	if p, err := exec.LookPath(binary); err == nil && p != "" {
		return p, nil
	}
	if !strings.ContainsAny(binary, "/\\") {
		if p := FindCLIInManagedDirs(binary); p != "" {
			return p, nil
		}
	}
	return "", exec.ErrNotFound
}

func (OsCLIRunner) Run(ctx context.Context, binary string, args []string, stdin string) ([]byte, []byte, int, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	configureSubprocessGroup(cmd)
	cmd.Env = managedCLIEnv(binary, SanitizedCLIEnv())
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &outBuf, max: 128 * 1024}
	cmd.Stderr = &limitedWriter{w: &errBuf, max: 32 * 1024}
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	return outBuf.Bytes(), errBuf.Bytes(), code, err
}

func (OsCLIRunner) Start(ctx context.Context, binary string, args []string, stdin string) (io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	return OsCLIRunner{}.StartWithEnv(ctx, binary, args, stdin, nil)
}

func (OsCLIRunner) StartWithEnv(ctx context.Context, binary string, args []string, stdin string, extraEnv []string) (io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	configureSubprocessGroup(cmd)
	cmd.Env = managedCLIEnv(binary, mergeCLIEnv(SanitizedCLIEnv(), extraEnv))
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdout.Close()
		return nil, nil, nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, nil, nil, nil, err
	}
	kill := func() {
		killSubprocessGroup(cmd)
	}
	return stdout, stderr, cmd.Wait, kill, nil
}

func (OsCLIRunner) StartInteractive(ctx context.Context, binary string, args []string, env []string) (io.WriteCloser, io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	configureSubprocessGroup(cmd)
	if len(env) > 0 {
		cmd.Env = env
	} else {
		cmd.Env = safeCLIEnv()
	}
	cmd.Env = managedCLIEnv(binary, cmd.Env)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, nil, nil, nil, nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, nil, nil, nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, nil, nil, nil, nil, err
	}
	kill := func() {
		killSubprocessGroup(cmd)
	}
	return stdin, stdout, stderr, cmd.Wait, kill, nil
}

func (OsCLIRunner) FileExistsNonEmpty(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

type limitedWriter struct {
	w   io.Writer
	n   int
	max int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n >= l.max {
		return len(p), nil
	}
	take := p
	if l.n+len(take) > l.max {
		take = p[:l.max-l.n]
	}
	n, err := l.w.Write(take)
	l.n += n
	if err != nil {
		return n, err
	}
	return len(p), nil
}

func (s *Connections) cliRunner() CLIRunner {
	if s != nil && s.State.CliRunner != nil {
		return s.State.CliRunner
	}
	return OsCLIRunner{}
}

func extractJSONObject(raw []byte) []byte {
	start := bytes.IndexByte(raw, '{')
	end := bytes.LastIndexByte(raw, '}')
	if start < 0 || end <= start {
		return nil
	}
	return raw[start : end+1]
}

func firstStatusLine(raw string) string {
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r", "\n"), "\n") {
		trimmed := SanitizeDiagValue(stripANSI(line), 80)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func extractCLIVersion(raw string) string {
	cleaned := stripANSI(raw)
	for _, field := range strings.Fields(cleaned) {
		token := strings.Trim(field, "(),:;[]\"'")
		token = strings.TrimPrefix(token, "v")
		if len(token) < 3 || token[0] < '0' || token[0] > '9' || !strings.Contains(token, ".") {
			continue
		}
		return SanitizeDiagValue(token, 32)
	}
	return ""
}

func probeCLIVersion(ctx context.Context, runner CLIRunner, binPath string) string {
	vctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	out, errOut, code, runErr := runner.Run(vctx, binPath, []string{"--version"}, "")
	cancel()
	if code != 0 || runErr != nil {
		return ""
	}
	return extractCLIVersion(string(out) + "\n" + string(errOut))
}

func probeSingleCLI(ctx context.Context, runner CLIRunner, spec cliProviderSpec) HostCLIStatus {
	return probeSingleCLIWithConfig(ctx, runner, spec, "", "")
}

type runEnvCLIRunner interface {
	RunWithEnv(ctx context.Context, binary string, args []string, stdin string, extraEnv []string) (stdout []byte, stderr []byte, exitCode int, err error)
}

func runCLIWithOptionalEnv(ctx context.Context, runner CLIRunner, binary string, args []string, stdin string, extraEnv []string) ([]byte, []byte, int, error) {
	if len(extraEnv) > 0 {
		if er, ok := runner.(runEnvCLIRunner); ok {
			return er.RunWithEnv(ctx, binary, args, stdin, extraEnv)
		}
	}
	return runner.Run(ctx, binary, args, stdin)
}

func probeSingleCLIWithConfig(ctx context.Context, runner CLIRunner, spec cliProviderSpec, customBinaryPath, configDir string) HostCLIStatus {
	return probeSingleCLIWithShadow(ctx, runner, spec, customBinaryPath, configDir, "")
}

func probeSingleCLIWithShadow(ctx context.Context, runner CLIRunner, spec cliProviderSpec, customBinaryPath, configDir, shadowHome string) HostCLIStatus {
	if _, live := runner.(OsCLIRunner); live && spec.Provider == "anthropic" {
		return HostCLIStatus{Provider: spec.Provider, Binary: spec.Binary, Label: spec.Label}
	}
	if spec.Binary == "antigravity" {
		return probeAntigravityACPWithConfig(ctx, runner, spec, customBinaryPath, configDir)
	}
	transport := spec.Transport
	if transport == "" {
		transport = "cli"
	}
	status := HostCLIStatus{
		Provider:       spec.Provider,
		Binary:         spec.Binary,
		Label:          spec.Label,
		Transport:      transport,
		SupportsDevice: spec.SupportsDevice,
		LoginCommand:   spec.LoginCommand,
		InstallHint:    spec.InstallHint,
		Models:         append([]string(nil), spec.Models...),
	}

	lookupTarget := spec.Binary
	if customBinaryPath != "" {
		if !ValidCustomCLIBinaryPathForVendor(customBinaryPath, spec.Binary) {
			return status
		}
		lookupTarget = ExpandCLIUserPath(customBinaryPath)
	}
	binPath, err := runner.LookPath(lookupTarget)
	if err != nil || binPath == "" {
		if customBinaryPath == "" && canInstallCodex(spec.Binary) {
			status.CanAutoInstall = true
		}
		return status
	}
	status.Installed = true
	status.BinaryPath = binPath
	status.Version = probeCLIVersion(ctx, runner, binPath)
	if spec.Binary == "codex" {
		status.Managed = binPath == managedCodexPath()
		if status.Version == "" || status.Managed && status.Version != codexVersion {
			status.Problem = "Codex version could not be verified. Select a compatible installation or repair the managed copy."
			status.CanAutoInstall = status.Managed && canInstallCodex(spec.Binary)
			return status
		}
	}
	if spec.Binary == "codex" && strings.TrimSpace(shadowHome) != "" {
		if _, isOS := runner.(OsCLIRunner); isOS {
			if _, prepErr := PrepareCodexShadowHome(configDir, shadowHome); prepErr != nil {
				return status
			}
		}
	}
	extraEnv := cliConfigEnvWithShadow(spec.Provider, spec.Binary, configDir, shadowHome)

	if _, native := runner.(OsCLIRunner); native && spec.Binary == "codex" && !status.Managed {
		check, cancel := context.WithTimeout(ctx, 4*time.Second)
		out, diag, code, err := runCLIWithOptionalEnv(check, runner, binPath, []string{"login", "--help"}, "", extraEnv)
		cancel()
		if err != nil || code != 0 || !strings.Contains(string(out)+string(diag), "--device-auth") {
			status.Problem = "This installation does not report Codex device sign-in support. Update it on the execution host and check again."
			status.SupportsDevice = false
			return status
		}
	}
	switch spec.Provider {
	case "anthropic":
		pctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		out, _, _, runErr := runCLIWithOptionalEnv(pctx, runner, binPath, []string{"auth", "status", "--json"}, "", extraEnv)
		cancel()
		if obj := extractJSONObject(out); len(obj) > 0 {
			var parsed struct {
				LoggedIn bool   `json:"loggedIn"`
				Email    string `json:"email"`
				Method   string `json:"authMethod"`
				Sub      string `json:"subscriptionType"`
			}
			if json.Unmarshal(obj, &parsed) == nil && parsed.LoggedIn {
				status.Authenticated = true
				switch {
				case parsed.Email != "":
					status.Account = SanitizeDiagValue(parsed.Email, 80)
				case parsed.Sub != "":
					status.Account = SanitizeDiagValue(parsed.Sub, 64)
				case parsed.Method != "":
					status.Account = SanitizeDiagValue(parsed.Method, 64)
				}
			}
		} else if runErr == nil && strings.Contains(strings.ToLower(string(out)), `"loggedin":true`) {
			status.Authenticated = true
		}

	case "openai":
		if codexSignedIn(ctx, runner, binPath, extraEnv) {
			status.Authenticated = true
			status.Account = "Logged in using ChatGPT"
		}

	case "google":
		home, _ := os.UserHomeDir()
		if configDir != "" && ValidCLIConfigDir(configDir) {
			home = ExpandCLIUserPath(configDir)
		}
		if home != "" && (runner.FileExistsNonEmpty(filepath.Join(home, ".gemini", "oauth_creds.json")) || runner.FileExistsNonEmpty(filepath.Join(home, ".gemini", "google_accounts.json")) || runner.FileExistsNonEmpty(filepath.Join(home, "oauth_creds.json"))) {
			status.Authenticated = true
			status.Account = "Google CLI"
		} else if os.Getenv("GEMINI_API_KEY") != "" {
			status.Authenticated = true
			status.Account = "GEMINI_API_KEY"
		}

	case "xai":
		pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		out, errOut, code, runErr := runCLIWithOptionalEnv(pctx, runner, binPath, []string{"auth", "status"}, "", extraEnv)
		cancel()
		if code != 0 || runErr != nil {
			pctx2, cancel2 := context.WithTimeout(ctx, 4*time.Second)
			out, errOut, code, runErr = runCLIWithOptionalEnv(pctx2, runner, binPath, []string{"login", "status"}, "", extraEnv)
			cancel2()
		}
		combined := string(out) + "\n" + string(errOut)
		lower := strings.ToLower(stripANSI(combined))
		if code == 0 && runErr == nil && (strings.Contains(lower, "logged in") || strings.Contains(lower, "authenticated")) {
			status.Authenticated = true
			status.Account = firstStatusLine(combined)
		}
	}
	return status
}

func codexSignedIn(ctx context.Context, runner CLIRunner, binPath string, extraEnv []string) bool {
	pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	out, errOut, code, runErr := runCLIWithOptionalEnv(pctx, runner, binPath, []string{"login", "status"}, "", extraEnv)
	cancel()
	combined := string(out) + "\n" + string(errOut)
	lower := strings.ToLower(stripANSI(combined))
	return code == 0 && runErr == nil && strings.EqualFold(firstStatusLine(lower), "logged in using chatgpt")
}

func runParallelCLIProbe(ctx context.Context, runner CLIRunner) []HostCLIStatus {
	results := make([]HostCLIStatus, len(supportedCLIProviders))
	var wg sync.WaitGroup
	for i, spec := range supportedCLIProviders {
		wg.Add(1)
		go func(idx int, s cliProviderSpec) {
			defer wg.Done()
			results[idx] = probeSingleCLI(ctx, runner, s)
		}(i, spec)
	}
	wg.Wait()
	return results
}

func fastInitialCLIStatuses(runner CLIRunner) []HostCLIStatus {
	out := make([]HostCLIStatus, len(supportedCLIProviders))

	for i, spec := range supportedCLIProviders {
		transport := spec.Transport
		if transport == "" {
			transport = "cli"
		}
		st := HostCLIStatus{
			Provider:       spec.Provider,
			Binary:         spec.Binary,
			Label:          spec.Label,
			Transport:      transport,
			SupportsDevice: spec.SupportsDevice,
			LoginCommand:   spec.LoginCommand,
			InstallHint:    spec.InstallHint,
			Models:         append([]string(nil), spec.Models...),
		}
		if spec.Binary == "antigravity" {
			if p, err := DiscoverAntigravityACP(runner, ""); err == nil && p != "" {
				st.Installed = true
				st.BinaryPath = p
			}
		} else if p, err := runner.LookPath(spec.Binary); err == nil && p != "" {
			st.Installed = true
			st.BinaryPath = p
		}
		if !st.Installed && canInstallCodex(spec.Binary) {
			st.CanAutoInstall = true
		}
		out[i] = st
	}
	return out
}

func cloneHostCLIStatuses(items []HostCLIStatus) []HostCLIStatus {
	if len(items) == 0 {
		return nil
	}
	out := make([]HostCLIStatus, len(items))
	for i, item := range items {
		item.Models = append([]string(nil), item.Models...)
		out[i] = item
	}
	return out
}

// Caller holds s.provider.mu.
func (s *Connections) hostCLIStatusesLocked() []HostCLIStatus {
	if s.State.CliRunner == nil && (s.ProviderFixture() || !s.State.ApiCredentials) {
		return nil
	}
	runner := s.cliRunner()
	if s.State.CliRunner != nil && s.State.cliCacheAt.IsZero() {
		s.State.cliCache = runParallelCLIProbe(context.Background(), runner)
		s.State.cliCacheAt = time.Now()
		return cloneHostCLIStatuses(s.State.cliCache)
	}
	if !s.State.cliProbing && (s.State.cliCacheAt.IsZero() || time.Since(s.State.cliCacheAt) > 60*time.Second) {
		s.State.cliProbing = true
		go s.refreshHostCLICache(runner)
	}
	if len(s.State.cliCache) > 0 {
		return cloneHostCLIStatuses(s.State.cliCache)
	}
	return fastInitialCLIStatuses(runner)
}

func (s *Connections) refreshHostCLICache(runner CLIRunner) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	results := runParallelCLIProbe(ctx, runner)
	s.State.Mu.Lock()
	if s.State.cliCacheAt.After(started) {
		s.State.cliProbing = false
		s.State.Mu.Unlock()
		return
	}
	s.State.cliCache = results
	s.State.cliCacheAt = time.Now()
	s.State.cliProbing = false
	s.State.Mu.Unlock()

}

func (s *Connections) probeHostCLIs(ctx context.Context, force bool) []HostCLIStatus {
	s.State.Mu.Lock()
	if s.State.CliRunner == nil && (s.ProviderFixture() || !s.State.ApiCredentials) {
		s.State.Mu.Unlock()
		return nil
	}
	if !force && len(s.State.cliCache) > 0 && time.Since(s.State.cliCacheAt) <= 15*time.Second {
		cached := cloneHostCLIStatuses(s.State.cliCache)
		s.State.Mu.Unlock()
		return cached
	}
	runner := s.cliRunner()
	s.State.Mu.Unlock()

	results := runParallelCLIProbe(ctx, runner)
	s.State.Mu.Lock()
	s.State.cliCache = results
	s.State.cliCacheAt = time.Now()
	s.State.cliProbing = false
	out := cloneHostCLIStatuses(results)
	s.State.Mu.Unlock()
	return out
}

func validHexAccentColor(s string) bool {
	if s == "" {
		return true
	}
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func cliConfigEnvWithShadow(provider, binary, configDir, shadowHome string) []string {
	shadowHome = strings.TrimSpace(shadowHome)
	if binary == "codex" && shadowHome != "" && ValidCLIConfigDir(shadowHome) {
		return []string{"CODEX_HOME=" + ExpandCLIUserPath(shadowHome)}
	}
	configDir = strings.TrimSpace(configDir)
	if configDir == "" || !ValidCLIConfigDir(configDir) {
		return nil
	}
	expanded := ExpandCLIUserPath(configDir)
	switch {
	case binary == "antigravity":
		return []string{
			"ANTIGRAVITY_HOME=" + expanded,
			"ANTIGRAVITY_CONFIG_DIR=" + expanded,
			"XDG_CONFIG_HOME=" + filepath.Join(expanded, "config"),
			"XDG_DATA_HOME=" + filepath.Join(expanded, "data"),
		}
	case provider == "anthropic":
		return []string{"CLAUDE_CONFIG_DIR=" + expanded}
	case provider == "openai":
		return []string{"CODEX_HOME=" + expanded}
	case provider == "google":
		return []string{"GEMINI_CLI_HOME=" + expanded}
	default:
		return nil
	}
}

func (OsCLIRunner) RunWithEnv(ctx context.Context, binary string, args []string, stdin string, extraEnv []string) ([]byte, []byte, int, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	configureSubprocessGroup(cmd)
	cmd.Env = managedCLIEnv(binary, mergeCLIEnv(SanitizedCLIEnv(), extraEnv))
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &outBuf, max: 128 * 1024}
	cmd.Stderr = &limitedWriter{w: &errBuf, max: 32 * 1024}
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	return outBuf.Bytes(), errBuf.Bytes(), code, err
}

func mergeCLIEnv(base, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	overridden := map[string]bool{}
	var validExtra []string
	for _, entry := range extra {
		if k, _, ok := strings.Cut(entry, "="); ok && k != "" {
			overridden[k] = true
			validExtra = append(validExtra, entry)
		}
	}
	dedup := make([]string, 0, len(base)+len(validExtra))
	for _, entry := range base {
		if k, _, ok := strings.Cut(entry, "="); ok && overridden[k] {
			continue
		}
		dedup = append(dedup, entry)
	}
	return append(dedup, validExtra...)
}

func resolveCLIConnectTarget(ctx context.Context, runner CLIRunner, provider, binary, binaryPath, configDir string) (cliProviderSpec, HostCLIStatus, bool) {
	return resolveCLIConnectTargetWithShadow(ctx, runner, provider, binary, binaryPath, configDir, "")
}

func resolveCLIConnectTargetWithShadow(ctx context.Context, runner CLIRunner, provider, binary, binaryPath, configDir, shadowHome string) (cliProviderSpec, HostCLIStatus, bool) {
	if binary != "" {
		spec, ok := cliSpecForTarget(provider, binary)
		if !ok {
			return cliProviderSpec{}, HostCLIStatus{}, false
		}
		return spec, probeSingleCLIWithShadow(ctx, runner, spec, binaryPath, configDir, shadowHome), true
	}
	specs := cliSpecsForProvider(provider)
	if len(specs) == 0 {
		return cliProviderSpec{}, HostCLIStatus{}, false
	}
	var installedSpec *cliProviderSpec
	var installedStatus HostCLIStatus
	firstSpec := specs[0]
	var firstStatus HostCLIStatus
	for i, sp := range specs {
		st := probeSingleCLIWithShadow(ctx, runner, sp, binaryPath, configDir, shadowHome)
		if i == 0 {
			firstStatus = st
		}
		if st.Installed && st.Authenticated {
			return sp, st, true
		}
		if st.Installed && installedSpec == nil {
			copySpec := sp
			installedSpec = &copySpec
			installedStatus = st
		}
	}
	if installedSpec != nil {
		return *installedSpec, installedStatus, true
	}
	return firstSpec, firstStatus, true
}

func (s *Connections) changeProviderCLI(ctx context.Context, c AIConnectionCommand) (AIConnectionView, error) {
	if c.Key != "" || c.CredentialMode != "" || c.GoogleProject != "" || c.Disabled != nil {
		return AIConnectionView{}, errors.New("CLI subscription operation accepts no API key")
	}
	var phase string
	if err := s.Db.QueryRowContext(ctx, "SELECT phase FROM update_pause WHERE id=1").Scan(&phase); err != nil {
		return AIConnectionView{}, err
	}
	if phase == "paused" {
		return AIConnectionView{}, platform.Paused
	}

	if (c.Action == "cli-probe" || c.Action == "cli-connect") && c.Provider == "openai" {
		for _, path := range []string{c.BinaryPath, c.ConfigDir, c.ShadowHome} {
			if path != "" && !filepath.IsAbs(ExpandCLIUserPath(path)) {
				return AIConnectionView{}, errors.New("use absolute paths for Codex setup")
			}
		}
	}
	switch c.Action {
	case "cli-probe":
		if !s.cliSubscriptionsAvailable() {
			return AIConnectionView{}, errors.New("CLI subscriptions are held in this build")
		}
		if c.BinaryPath != "" || c.ConfigDir != "" {
			if c.Provider != "openai" || c.Binary != "" && c.Binary != "codex" || c.ConfigDir != "" && !ValidCLIConfigDir(c.ConfigDir) || c.BinaryPath != "" && !ValidCustomCLIBinaryPathForVendor(c.BinaryPath, "codex") {
				return AIConnectionView{}, errors.New("invalid Codex path or account directory")
			}
			_, st, _ := resolveCLIConnectTarget(ctx, s.cliRunner(), "openai", "codex", c.BinaryPath, c.ConfigDir)
			if !st.Installed {
				return AIConnectionView{}, errors.New("Codex was not found at this path")
			}
			view, err := s.AIConnection(c.Ref)
			for i := range view.HostCLIs {
				if view.HostCLIs[i].Binary == "codex" {
					view.HostCLIs[i] = st
				}
			}
			return view, err
		}
		s.probeHostCLIs(ctx, true)
		return s.AIConnection(c.Ref)

	case "cli-auth-start":
		if !s.cliSubscriptionsAvailable() {
			return AIConnectionView{}, errors.New("CLI subscriptions are held in this build")
		}
		return s.startProviderCLIAuth(ctx, c)

	case "cli-auth-cancel":
		return s.cancelProviderCLIAuth(c)

	case "cli-install":
		return s.installCLI(ctx, c)

	case "cli-connect":
		if c.Provider == "anthropic" && !s.ProviderFixture() {
			return AIConnectionView{}, errors.New("use an Anthropic API key for Fased Chat; Claude Code signs in separately")
		}
		if c.SignInID != "" {
			s.State.Mu.Lock()
			grant := s.cliAuthViewLocked()
			if grant == nil || grant.ID != c.SignInID || grant.State != "authenticated" || grant.Provider != c.Provider || grant.Binary != c.Binary || grant.Ref != c.Ref || c.ConfigDir != "" || c.BinaryPath != "" || c.ShadowHome != "" || c.LaunchArgs != "" {
				s.State.Mu.Unlock()
				return AIConnectionView{}, platform.Conflict
			}
			c.ConfigDir = s.State.cliAuth.home
			s.State.Mu.Unlock()
		}
		if !s.cliSubscriptionsAvailable() {
			return AIConnectionView{}, errors.New("CLI subscriptions are held in this build")
		}
		if !agents.ValidText(c.Name, 80, false) || !s.validPassphraseOrOS(ctx, c.Passphrase) || !validHexAccentColor(c.AccentColor) {
			return AIConnectionView{}, errors.New("select a supported CLI subscription provider and vault passphrase")
		}
		if c.BinaryPath != "" && !ValidCustomCLIBinaryPath(c.BinaryPath) {
			return AIConnectionView{}, errors.New("invalid CLI binary path")
		}
		if c.ConfigDir != "" && !ValidCLIConfigDir(c.ConfigDir) {
			return AIConnectionView{}, errors.New("invalid CLI config directory")
		}
		if c.ShadowHome != "" && !ValidCLIConfigDir(c.ShadowHome) {
			return AIConnectionView{}, errors.New("invalid CLI shadow home path")
		}
		if strings.TrimSpace(c.LaunchArgs) != "" {
			if _, err := ParseSafeCLILaunchArgs(c.LaunchArgs); err != nil {
				return AIConnectionView{}, err
			}
		}
		if s.pilotBindingActive() {
			return AIConnectionView{}, errors.New("pilot permits one initial OpenAI account; preserve the existing vault")
		}
		// Validate custom binary vendor basename BEFORE probing/invoking any binary!
		if preSpec, okSpec := cliSpecForTarget(c.Provider, c.Binary); okSpec && c.BinaryPath != "" {
			if !ValidCustomCLIBinaryPathForVendor(c.BinaryPath, preSpec.Binary) {
				return AIConnectionView{}, errors.New("custom CLI binary path must match the selected vendor binary")
			}
		}
		spec, status, ok := resolveCLIConnectTargetWithShadow(ctx, s.cliRunner(), c.Provider, c.Binary, c.BinaryPath, c.ConfigDir, c.ShadowHome)
		if !ok {
			return AIConnectionView{}, errors.New("select a supported CLI subscription provider and vault passphrase")
		}
		if c.BinaryPath != "" && !ValidCustomCLIBinaryPathForVendor(c.BinaryPath, spec.Binary) {
			return AIConnectionView{}, errors.New("custom CLI binary path must match the selected vendor binary")
		}
		if c.ShadowHome != "" && spec.Binary != "codex" {
			return AIConnectionView{}, errors.New("shadow home is only supported for Codex CLI")
		}
		if !status.Installed {
			return AIConnectionView{}, errors.New(spec.Label + " is not installed on this host")
		}
		if status.Problem != "" {
			return AIConnectionView{}, errors.New(status.Problem)
		}
		if !status.Authenticated {
			return AIConnectionView{}, errors.New("sign in to " + spec.Label + " first")
		}
		if status.Managed {
			c.BinaryPath = status.BinaryPath
		}
		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = spec.Label
		}
		v, err := s.persistCLIConnectionFull(ctx, spec.Provider, spec.Binary, c.BinaryPath, c.ConfigDir, c.ShadowHome, c.LaunchArgs, name, c.AccentColor, c.Ref, c.Passphrase, c.SignInID)
		if err != nil {
			return AIConnectionView{}, err
		}
		if c.Ref != "" {
			EvictCodexAppServerSessions()
		}
		if _, ok := s.cliRunner().(interactiveCLIRunner); ok && (spec.Binary == "codex" || spec.Binary == "antigravity") && v.Ref != "" {
			return s.RefreshProviderModels(ctx, v.Ref, nil)
		}
		return v, nil

	default:
		return AIConnectionView{}, errors.New("unknown CLI operation")
	}
}

func (s *Connections) cliSubscriptionsAvailable() bool {
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	return s.State.ApiCredentials || s.ProviderFixture() || s.State.CliRunner != nil
}

func (s *Connections) pilotBindingActive() bool { return false }

func (s *Connections) persistCLIConnectionFull(ctx context.Context, provider, binary, binaryPath, configDir, shadowHome, launchArgs, name, accentColor, existingRef, passphrase, grantID string) (AIConnectionView, error) {
	spec, ok := cliSpecForTarget(provider, binary)
	if !ok {
		return AIConnectionView{}, errors.New("unsupported CLI subscription provider")
	}
	if !agents.ValidText(name, 80, false) || !validHexAccentColor(accentColor) {
		return AIConnectionView{}, errors.New("invalid connection name")
	}
	plain, err := encodeCLIProviderCredentialFull(spec.Provider, spec.Binary, binaryPath, configDir, shadowHome, launchArgs)
	if err != nil {
		return AIConnectionView{}, err
	}
	defer clear(plain)

	var identity string
	var bindings map[string]loginBinding
	if spec.Binary == "codex" {
		cred, ok := ParseCLIProviderCredential(plain)
		if !ok {
			return AIConnectionView{}, errIdentityUnknown
		}
		identity = s.codexIdentity(ctx, cred)
		// A completed device login may precede workspace metadata. Retry only
		// the read, never login, credential storage, or a model request.
		if grantID != "" && identity == "" {
			select {
			case <-ctx.Done():
				return AIConnectionView{}, ctx.Err()
			case <-time.After(750 * time.Millisecond):
				identity = s.codexIdentity(ctx, cred)
			}
		}
		if identity != "" {
			bindings = s.codexBindings(ctx, existingRef)
			cred.Identity = identity
			plain, _ = json.Marshal(cred)
			defer clear(plain)
			if len(plain) > 2048 {
				return AIConnectionView{}, errIdentityUnknown
			}
		} else if grantID != "" {
			return AIConnectionView{}, errIdentityUnknown
		}
	}
	var preSeal PreDerivedKDF
	defer preSeal.Clear()
	if passphrase != "" && auth.ValidPassword(passphrase) {
		if preSeal, err = DeriveNewPasswordKey(passphrase); err != nil {
			return AIConnectionView{}, err
		}
	}

	tx, err := s.Db.BeginTx(ctx, nil)
	if err != nil {
		return AIConnectionView{}, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE instance SET revision=revision WHERE id=1"); err != nil {
		return AIConnectionView{}, s.MetadataError(err)
	}

	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	if grantID != "" {
		grant := s.cliAuthViewLocked()
		if grant == nil || grant.ID != grantID || grant.State != "authenticated" || grant.Ref != existingRef || s.State.cliAuth.home != configDir {
			return AIConnectionView{}, platform.Conflict
		}
		if existingRef != "" {
			st := s.State.Accounts[existingRef]
			if st == nil || st.Epoch != s.State.cliAuth.epoch || st.digest != s.State.cliAuth.digest {
				return AIConnectionView{}, platform.Conflict
			}
		}
	}
	col, err := s.ReadAIVaultCollection()
	if errors.Is(err, os.ErrNotExist) {
		col = AiVaultCollection{Version: 3}
	} else if err != nil {
		return AIConnectionView{}, err
	}
	// Only reuse the exact unlocked runtime configuration. Labels and
	// login status text do not identify a person or authorize a new binding.
	if identity != "" {
		match, err := s.matchCodex(col, bindings, identity, existingRef)
		if err != nil {
			return AIConnectionView{}, err
		}
		if match != "" {
			if existingRef == "" {
				v, err := s.aiConnectionLocked(match)
				if err != nil {
					return AIConnectionView{}, err
				}
				if grantID != "" {
					s.cancelCLIAuthLocked()
					v.CLIAuth = nil
				}
				return s.withCLIAccountsLocked(v, col), nil
			}
			prev, err := col.account(match)
			if err != nil {
				return AIConnectionView{}, err
			}
			name, accentColor = prev.Name, prev.AccentColor
			if !prev.OSProtected {
				old, err := s.OpenAIVaultWithContext(ctx, prev, passphrase)
				clear(old)
				if err != nil {
					return AIConnectionView{}, err
				}
			} else if passphrase != "" {
				return AIConnectionView{}, platform.Conflict
			}
		}
	} else if (spec.Binary == "codex" || spec.Binary == "antigravity") && grantID == "" {
		var match string
		for _, a := range col.Accounts {
			if a.Provider != spec.Provider || a.Mode != "cli" || (existingRef != "" && a.Ref != existingRef) {
				continue
			}
			state := s.State.Accounts[a.Ref]
			if state == nil || len(state.Key) == 0 || (!state.osProtected && state.Expires <= s.Now().Unix()) {
				return AIConnectionView{}, errors.New("unlock saved accounts before connecting this runtime")
			}
			if bytes.Equal(state.Key, plain) {
				if match != "" {
					return AIConnectionView{}, errors.New("select the saved account to reconnect")
				}
				match = a.Ref
			}
		}
		if match != "" {
			v, err := s.aiConnectionLocked(match)
			if err != nil || v.Locked || v.Disabled || v.PlanPaused {
				return AIConnectionView{}, platform.Conflict
			}
			return s.withCLIAccountsLocked(v, col), nil
		}
		if existingRef != "" {
			return AIConnectionView{}, errors.New("different runtime requires a separate connection")
		}
	}
	if existingRef == "" && len(col.Accounts) >= aiMaxAccounts {
		return AIConnectionView{}, errors.New("connection limit reached")
	}

	env := AiVaultEnvelope{
		Provider:    spec.Provider,
		Name:        strings.TrimSpace(name),
		AccentColor: accentColor,
		Mode:        "cli",
		Version:     8,
		TestOnly:    s.ProviderFixture() && !s.State.ApiCredentials,
		Salt:        make([]byte, 16),
		Nonce:       make([]byte, 12),
	}
	if existingRef != "" && identity != "" {
		env.Ref = existingRef
	} else if env.Ref, err = auth.RandomToken(); err != nil {
		return AIConnectionView{}, err
	}
	var key []byte
	var osProtected bool
	if passphrase != "" && len(preSeal.Key) == 32 && len(preSeal.Salt) == 16 {
		copy(env.Salt, preSeal.Salt)
		key, osProtected = preSeal.KeyFor(passphrase, env.Salt), false
	} else {
		if _, err = rand.Read(env.Salt); err != nil {
			return AIConnectionView{}, err
		}
		key, osProtected, err = s.vaultSealKey(ctx, passphrase, env.Salt, true)
		if err != nil {
			return AIConnectionView{}, err
		}
	}
	if _, err = rand.Read(env.Nonce); err != nil {
		clear(key)
		return AIConnectionView{}, err
	}
	env.OSProtected = osProtected
	block, _ := aes.NewCipher(key)
	clear(key)
	gcm, _ := cipher.NewGCM(block)
	env.Ciphertext = gcm.Seal(nil, env.Nonce, plain, s.AiVaultAAD(env))

	replaced := false
	for i, a := range col.Accounts {
		if existingRef != "" && a.Ref == existingRef {
			if a.Mode != "cli" || a.Provider != spec.Provider {
				return AIConnectionView{}, platform.Conflict
			}
			col.Accounts[i] = env
			replaced = true
		}
	}
	if existingRef != "" && !replaced {
		return AIConnectionView{}, platform.Conflict
	}
	if !replaced {
		col.Accounts = append(col.Accounts, env)
	}
	if col.Default == "" || col.Default == existingRef {
		col.Default = env.Ref
	}
	if err = s.WriteAIVaultCollection(col); err != nil {
		return AIConnectionView{}, errors.New("credential storage failed; inspect vault before retry")
	}
	if existingRef != "" {
		s.clearAIConnectionLocked(existingRef)
		if existingRef != env.Ref {
			delete(s.State.Accounts, existingRef)
		}
	}
	state := s.CredentialLocked(env.Ref)
	encoded, _ := json.Marshal(env)
	state.digest = sha256.Sum256(encoded)
	state.ref, state.Key = env.Ref, append([]byte(nil), plain...)
	state.osProtected = env.OSProtected
	state.manuallyLocked = false
	if env.OSProtected {
		state.Expires = 0
	} else {
		state.Expires = s.Now().Add(15 * time.Minute).Unix()
	}
	if grantID != "" {
		s.cancelCLIAuthLocked()
	}
	out, err := s.aiConnectionLocked(env.Ref)
	if err != nil {
		return AIConnectionView{}, err
	}
	return s.withCLIAccountsLocked(out, col), nil
}
func (s *Connections) withCLIAccountsLocked(out AIConnectionView, col AiVaultCollection) AIConnectionView {
	for _, acc := range col.Accounts {
		a, err := s.aiConnectionLocked(acc.Ref)
		if err == nil {
			out.Connections = append(out.Connections, a)
		}
	}
	return out
}
