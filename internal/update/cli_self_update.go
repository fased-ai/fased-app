package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
)

const (
	DefaultLatestReleaseURL   = "https://github.com/fased-ai/fased-app/releases/latest"
	DefaultDesktopManifestURL = "https://github.com/fased-ai/fased-app/releases/latest/download/desktop-release-manifest.json"
)

// ManifestPubKeyHex can be injected at release build time via:
// -ldflags "-X github.com/fased-ai/fased-app/internal/update.ManifestPubKeyHex=<64-hex>"
var ManifestPubKeyHex = ""

// ParseManifestPubKeyHex decodes a 32-byte Ed25519 public key encoded as 64 hex chars.
func ParseManifestPubKeyHex(raw string) (ed25519.PublicKey, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("Ed25519 public key hex is required")
	}
	b, err := hex.DecodeString(trimmed)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("invalid Ed25519 manifest public key hex (expected 64 hex characters)")
	}
	return ed25519.PublicKey(b), nil
}

// DefaultManifestPubKey returns the compiled-in release Ed25519 public key when configured.
func DefaultManifestPubKey() (ed25519.PublicKey, error) {
	if strings.TrimSpace(ManifestPubKeyHex) == "" {
		return nil, nil
	}
	return ParseManifestPubKeyHex(ManifestPubKeyHex)
}

// CLISelfUpdateOptions configures verified cross-platform in-place CLI self-update.
type CLISelfUpdateOptions struct {
	// ReleaseHistory checks a signed offer, then serializes admission through swap.
	ReleaseHistory      func(dir string, offer DesktopManifest, sha string, apply bool) (unlock func(), err error)
	CurrentVersion      string
	TargetDir           string // directory containing fased-app(.exe) and optional fased-signer(.exe)
	GOOS                string // defaults to runtime.GOOS
	GOARCH              string // defaults to runtime.GOARCH
	ManifestURL         string // defaults to DefaultDesktopManifestURL
	SignatureURL        string // optional detached .sig URL (defaults to ManifestURL + ".sig" when ManifestPubKey is set or FASED_REQUIRE_MANIFEST_SIG=1)
	ManifestPubKey      ed25519.PublicKey
	CheckOnly           bool
	HTTPClient          *http.Client // optional injected client for deterministic tests
	AllowCustomHosts    bool         // test-only override for httptest URLs
	AllowLoopbackMirror bool         // allows https://127.0.0.1:<port>/... pinned exclusively to CACertPEM
	CACertPEM           []byte       // required TLS root CA PEM when AllowLoopbackMirror is true
	FromArchivePath     string       // optional local .tar.gz/.zip archive path for offline air-gapped updates
	FromArchiveSHA256   string       // required 64-hex SHA-256 digest when FromArchivePath is set
	DataDir             string
	VerifyStaged        func(context.Context, string) error
	KeepPrevBackup      bool // keep .prev binary backup on disk after swap for post-restart verification/rollback
	BeforeSwap          func(ctx context.Context) (wasRunning bool, err error)
	VerifyNew           func(ctx context.Context, binaryPath string) error
	AfterSwap           func(ctx context.Context, wasRunning bool, newVersion string, binaryDigests map[string]string) error
	AfterRollback       func(ctx context.Context, wasRunning bool) error
}

// CLISelfUpdateResult reports the outcome of a verified CLI self-update check or apply.
type CLISelfUpdateResult struct {
	CurrentVersion  string   `json:"currentVersion"`
	LatestVersion   string   `json:"latestVersion"`
	ReleaseTag      string   `json:"releaseTag"`
	UpdateAvailable bool     `json:"updateAvailable"`
	Applied         bool     `json:"applied"`
	RolledBack      bool     `json:"rolledBack,omitempty"`
	PreflightError  string   `json:"preflightError,omitempty"`
	RollbackReason  string   `json:"rollbackReason,omitempty"`
	AssetName       string   `json:"assetName,omitempty"`
	AssetSHA256     string   `json:"assetSha256,omitempty"`
	UpdatedBinaries []string `json:"updatedBinaries,omitempty"`
	SignatureOK     bool     `json:"signatureVerified,omitempty"`
}

func trustedGitHubReleaseURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	if p := u.Port(); p != "" && p != "443" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "github.com":
		return strings.HasPrefix(u.Path, "/fased-ai/fased-app/releases/")
	case "objects.githubusercontent.com", "release-assets.githubusercontent.com":
		return true
	default:
		return false
	}
}

func trustedLoopbackMirrorURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "127.0.0.1") && u.Port() != ""
}

func defaultCLISelfUpdateClient(allowCustomHosts bool) *http.Client {
	cli, _ := buildCLISelfUpdateClient(allowCustomHosts, false, nil)
	return cli
}

func buildCLISelfUpdateClient(allowCustomHosts, allowLoopbackMirror bool, caCertPEM []byte) (*http.Client, error) {
	opts := netguard.Options{
		ResponseHeaderTimeout: 30 * time.Second,
	}
	if allowLoopbackMirror {
		if len(bytes.TrimSpace(caCertPEM)) == 0 {
			return nil, errors.New("loopback mirror requires explicit CACertPEM")
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caCertPEM) {
			return nil, errors.New("invalid CACertPEM for loopback mirror")
		}
		opts.AllowLoopback = true
		opts.LoopbackOnly = true
		opts.TLSClientConfig = &tls.Config{
			RootCAs:    pool,
			MinVersion: tls.VersionTLS12,
		}
	}
	cli := netguard.NewSafeClient(30*time.Second, opts)
	// Per-operation deadlines are enforced via request contexts (30s for metadata, 5m for archive bodies).
	cli.Timeout = 0
	cli.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 4 {
			return errors.New("too many update redirects")
		}
		if allowLoopbackMirror {
			if !trustedLoopbackMirrorURL(next.URL.String()) {
				return fmt.Errorf("refusing non-loopback update redirect target %q", next.URL.Hostname())
			}
		} else if !allowCustomHosts && !trustedGitHubReleaseURL(next.URL.String()) {
			return fmt.Errorf("refusing untrusted update redirect target %q", next.URL.Hostname())
		}
		next.Header.Del("Authorization")
		next.Header.Del("Cookie")
		return nil
	}
	return cli, nil
}

func resolveLatestDesktopManifestURL(ctx context.Context, cli *http.Client, latestURL string) (string, error) {
	noRedirect := *cli
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Fased-CLI-Updater/1.0")
	resp, err := noRedirect.Do(req)
	if err != nil {
		return "", err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return "", fmt.Errorf("unexpected latest release redirect status %d", resp.StatusCode)
	}
	loc := strings.TrimSpace(resp.Header.Get("Location"))
	u, err := url.Parse(loc)
	if err != nil {
		return "", errors.New("invalid latest release redirect location")
	}
	const marker = "/releases/tag/v"
	idx := strings.Index(u.Path, marker)
	if idx < 0 {
		return "", fmt.Errorf("unexpected latest release redirect path %q", u.Path)
	}
	ver := strings.TrimSuffix(strings.TrimSpace(u.Path[idx+len(marker):]), "-desktop")
	if _, err := parseSemverTriplet(ver); err != nil {
		return "", fmt.Errorf("invalid latest release version %q", ver)
	}
	return desktopReleaseDownloadBase + "v" + ver + "/desktop-release-manifest.json", nil
}

func validateUpdateDownloadURL(rawURL string, allowCustomHosts, allowLoopbackMirror bool) error {
	if allowLoopbackMirror {
		if !trustedLoopbackMirrorURL(rawURL) {
			return fmt.Errorf("refusing non-loopback update URL %q", rawURL)
		}
		return nil
	}
	if !allowCustomHosts && !trustedGitHubReleaseURL(rawURL) {
		return fmt.Errorf("refusing untrusted update URL %q", rawURL)
	}
	return nil
}

func safeDownloadBytes(ctx context.Context, cli *http.Client, rawURL string, maxBytes int64, allowCustomHosts, allowLoopbackMirror bool) ([]byte, int, error) {
	if err := validateUpdateDownloadURL(rawURL, allowCustomHosts, allowLoopbackMirror); err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Fased-CLI-Updater/1.0")
	resp, err := cli.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, rawURL)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if int64(len(raw)) > maxBytes {
		return nil, resp.StatusCode, fmt.Errorf("download exceeds maximum allowed size (%d bytes)", maxBytes)
	}
	return raw, resp.StatusCode, nil
}

func safeDownloadToTempFile(ctx context.Context, cli *http.Client, rawURL, targetDir string, maxBytes int64, allowCustomHosts, allowLoopbackMirror bool) (tmpPath string, written int64, sha256Hex string, status int, err error) {
	if err := validateUpdateDownloadURL(rawURL, allowCustomHosts, allowLoopbackMirror); err != nil {
		return "", 0, "", 0, err
	}
	req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if reqErr != nil {
		return "", 0, "", 0, reqErr
	}
	req.Header.Set("User-Agent", "Fased-CLI-Updater/1.0")
	resp, doErr := cli.Do(req)
	if doErr != nil {
		return "", 0, "", 0, doErr
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, "", resp.StatusCode, fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, rawURL)
	}
	f, tErr := os.CreateTemp(targetDir, ".fased-update-dl-*")
	if tErr != nil {
		return "", 0, "", resp.StatusCode, tErr
	}
	tmpName := f.Name()
	keep := false
	defer func() {
		if !keep {
			_ = f.Close()
			_ = os.Remove(tmpName)
		}
	}()
	_ = f.Chmod(0o600)
	h := sha256.New()
	buf := make([]byte, 32*1024)
	n, cErr := io.CopyBuffer(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxBytes+1), buf)
	if cErr != nil {
		return "", n, "", resp.StatusCode, cErr
	}
	if n > maxBytes {
		return "", n, "", resp.StatusCode, fmt.Errorf("download exceeds maximum allowed size (%d bytes)", maxBytes)
	}
	if sErr := f.Sync(); sErr != nil {
		return "", n, "", resp.StatusCode, sErr
	}
	if clErr := f.Close(); clErr != nil {
		return "", n, "", resp.StatusCode, clErr
	}
	keep = true
	return tmpName, n, hex.EncodeToString(h.Sum(nil)), resp.StatusCode, nil
}

// SelfUpdateCLI fetches and verifies desktop-release-manifest.json (with Ed25519
// signature enforcement whenever a key or signature policy is configured), checks semver,
// downloads the matching OS/arch CLI archive, verifies SHA-256 (and SHA256SUMS.txt),
// extracts binaries safely, and atomically swaps them in TargetDir with automatic
// rollback on verification or restart health-check failure.
func SelfUpdateCLI(ctx context.Context, opts CLISelfUpdateOptions) (CLISelfUpdateResult, error) {
	if !opts.CheckOnly {
		if err := CheckStandaloneUpdate(opts.DataDir); err != nil {
			return CLISelfUpdateResult{}, err
		}
	}
	goos := strings.ToLower(strings.TrimSpace(opts.GOOS))
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.ToLower(strings.TrimSpace(opts.GOARCH))
	if goarch == "" {
		goarch = runtime.GOARCH
	}

	var (
		manifest       DesktopManifest
		manifestDigest string
		res            CLISelfUpdateResult
		assetName      string
		archiveTmp     string
		removeTmp      bool
		targetDir      string
	)
	localArchive := strings.TrimSpace(opts.FromArchivePath)
	if localArchive != "" {
		wantSHA := strings.ToLower(strings.TrimSpace(opts.FromArchiveSHA256))
		if len(wantSHA) != 64 {
			return CLISelfUpdateResult{}, errors.New("--from-archive requires a 64-hex --archive-sha256 checksum")
		}
		if _, err := hex.DecodeString(wantSHA); err != nil {
			return CLISelfUpdateResult{}, errors.New("--archive-sha256 must be valid 64-hex SHA-256")
		}
		gotSHA, err := boundedFileHash(localArchive)
		if err != nil {
			return res, fmt.Errorf("read local archive: %w", err)
		}
		if !strings.EqualFold(gotSHA, wantSHA) {
			return CLISelfUpdateResult{}, errors.New("local CLI archive SHA-256 verification failed; aborting update")
		}
		assetName = filepath.Base(localArchive)
		archiveTmp = localArchive
		manifest.Version = "offline-archive"
		res = CLISelfUpdateResult{
			CurrentVersion:  strings.TrimSpace(opts.CurrentVersion),
			LatestVersion:   "offline-archive",
			UpdateAvailable: true,
			AssetName:       assetName,
			AssetSHA256:     gotSHA,
		}
		targetDir = strings.TrimSpace(opts.TargetDir)
		if targetDir == "" {
			return res, errors.New("target directory is required for CLI self-update")
		}
		if !opts.CheckOnly {
			if err := os.MkdirAll(targetDir, 0o755); err != nil {
				return res, err
			}
		}
	} else {
		pubKey := opts.ManifestPubKey
		if len(pubKey) == 0 {
			defKey, keyErr := DefaultManifestPubKey()
			if keyErr != nil {
				return CLISelfUpdateResult{}, keyErr
			}
			pubKey = defKey
		}
		if len(pubKey) != ed25519.PublicKeySize {
			return res, errors.New("online updates require a trusted Ed25519 manifest public key")
		}
		cli := opts.HTTPClient
		if cli == nil {
			var cliErr error
			cli, cliErr = buildCLISelfUpdateClient(opts.AllowCustomHosts, opts.AllowLoopbackMirror, opts.CACertPEM)
			if cliErr != nil {
				return CLISelfUpdateResult{}, cliErr
			}
		}
		metaCtx, metaCancel := context.WithTimeout(ctx, 30*time.Second)
		defer metaCancel()
		manifestURL := strings.TrimSpace(opts.ManifestURL)
		autoResolved := manifestURL == "" || manifestURL == DefaultDesktopManifestURL
		if autoResolved {
			resolved, err := resolveLatestDesktopManifestURL(metaCtx, cli, DefaultLatestReleaseURL)
			if err != nil {
				return CLISelfUpdateResult{}, fmt.Errorf("resolve latest desktop release: %w", err)
			}
			manifestURL = resolved
		}

		rawManifest, status, err := safeDownloadBytes(metaCtx, cli, manifestURL, MaxDesktopDocument, opts.AllowCustomHosts, opts.AllowLoopbackMirror)
		if err != nil && status == http.StatusNotFound && autoResolved && !strings.Contains(manifestURL, "-desktop/") {
			legacyURL := strings.TrimSuffix(manifestURL, "/desktop-release-manifest.json") + "-desktop/desktop-release-manifest.json"
			if legacyRaw, _, legacyErr := safeDownloadBytes(metaCtx, cli, legacyURL, MaxDesktopDocument, opts.AllowCustomHosts, opts.AllowLoopbackMirror); legacyErr == nil {
				rawManifest = legacyRaw
				manifestURL = legacyURL
				err = nil
			}
		}
		if err != nil {
			return CLISelfUpdateResult{}, fmt.Errorf("fetch release manifest: %w", err)
		}
		sigURL := strings.TrimSpace(opts.SignatureURL)
		if sigURL == "" {
			sigURL = manifestURL + ".sig"
		}
		sigRaw, _, sigErr := safeDownloadBytes(metaCtx, cli, sigURL, 1024, opts.AllowCustomHosts, opts.AllowLoopbackMirror)
		if sigErr != nil {
			return res, fmt.Errorf("fetch manifest signature: %w", sigErr)
		}
		manifest, err = ParseVerifiedDesktopManifest(rawManifest, sigRaw, pubKey)
		if err != nil {
			return CLISelfUpdateResult{}, err
		}
		if autoResolved && manifestURL != desktopReleaseDownloadBase+manifest.ReleaseTag+"/desktop-release-manifest.json" {
			return CLISelfUpdateResult{}, errors.New("release manifest does not match resolved tag")
		}
		avail, err := DesktopUpdateAvailable(opts.CurrentVersion, manifest)
		if err != nil {
			trimmed := strings.TrimPrefix(strings.TrimSpace(opts.CurrentVersion), "v")
			if base, _, ok := strings.Cut(trimmed, "-"); ok {
				avail, err = DesktopUpdateAvailable(base, manifest)
			}
			if err != nil {
				return CLISelfUpdateResult{}, err
			}
		}
		res = CLISelfUpdateResult{
			CurrentVersion:  strings.TrimSpace(opts.CurrentVersion),
			LatestVersion:   manifest.Version,
			ReleaseTag:      manifest.ReleaseTag,
			UpdateAvailable: avail,
			SignatureOK:     len(sigRaw) > 0 && len(pubKey) == ed25519.PublicKeySize,
		}
		var asset DesktopAsset
		assetName, asset, err = SelectCLIAsset(manifest, goos, goarch)
		if err != nil {
			return res, err
		}
		res.AssetName = assetName
		res.AssetSHA256 = asset.SHA256
		if res.SignatureOK && opts.ReleaseHistory != nil {
			manifestDigest = digest(rawManifest)
			if _, err = opts.ReleaseHistory(strings.TrimSpace(opts.TargetDir), manifest, manifestDigest, false); err != nil {
				return res, err
			}
		}
		if !avail || opts.CheckOnly {
			return res, nil
		}
		targetDir = strings.TrimSpace(opts.TargetDir)
		if targetDir == "" {
			return res, errors.New("target directory is required for CLI self-update")
		}

		rewriteToBase := opts.AllowCustomHosts || opts.AllowLoopbackMirror
		// Cross-check SHA256SUMS.txt if present in manifest.
		if sumsAsset, ok := manifest.Assets["SHA256SUMS.txt"]; ok {
			sumsURL := sumsAsset.URL
			if rewriteToBase {
				sumsURL = rewriteAssetURLToBase(manifestURL, "SHA256SUMS.txt")
			}
			sumsCtx, sumsCancel := context.WithTimeout(ctx, 30*time.Second)
			sumsRaw, _, sErr := safeDownloadBytes(sumsCtx, cli, sumsURL, MaxDesktopDocument, opts.AllowCustomHosts, opts.AllowLoopbackMirror)
			sumsCancel()
			if sErr != nil {
				return res, fmt.Errorf("fetch SHA256SUMS.txt: %w", sErr)
			}
			if !sha256HexEqual(sumsRaw, sumsAsset.SHA256) {
				return res, errors.New("SHA256SUMS.txt digest mismatch against manifest")
			}
			if !checksumListContains(sumsRaw, assetName, asset.SHA256) {
				return res, fmt.Errorf("SHA256SUMS.txt does not confirm %s (%s)", assetName, asset.SHA256)
			}
		}

		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			return res, err
		}

		assetURL := asset.URL
		if rewriteToBase {
			assetURL = rewriteAssetURLToBase(manifestURL, assetName)
		}
		dlCtx, dlCancel := context.WithTimeout(ctx, 5*time.Minute)
		var gotBytes int64
		var gotSHA string
		archiveTmp, gotBytes, gotSHA, _, err = safeDownloadToTempFile(dlCtx, cli, assetURL, targetDir, MaxArtifact, opts.AllowCustomHosts, opts.AllowLoopbackMirror)
		dlCancel()
		if err != nil {
			return res, fmt.Errorf("download CLI archive %s: %w", assetName, err)
		}
		removeTmp = true
		if gotBytes != asset.Bytes {
			_ = os.Remove(archiveTmp)
			return res, fmt.Errorf("archive size mismatch: got %d want %d", gotBytes, asset.Bytes)
		}
		if !strings.EqualFold(gotSHA, strings.TrimSpace(asset.SHA256)) {
			_ = os.Remove(archiveTmp)
			return res, errors.New("CLI archive SHA-256 verification failed; aborting update")
		}
	}
	if removeTmp {
		defer func() { _ = os.Remove(archiveTmp) }()
	}
	var err error

	wantBins := map[string]bool{
		cliBinaryName("fased-app", goos):    true,
		cliBinaryName("fased-signer", goos): true,
	}
	// Isolate concurrent downloads until the release-history lock admits a swap.
	stageRoot := targetDir
	if opts.CheckOnly {
		stageRoot = "" // An offline check must not write to the installation.
	}
	stageDir, err := os.MkdirTemp(stageRoot, ".fased-update-*")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(stageDir)
	var stagedNew map[string]string
	var binaryDigests map[string]string
	switch {
	case strings.HasSuffix(strings.ToLower(assetName), ".zip"):
		stagedNew, binaryDigests, err = streamExtractBinariesFromZip(archiveTmp, stageDir, wantBins)
	case strings.HasSuffix(strings.ToLower(assetName), ".tar.gz"), strings.HasSuffix(strings.ToLower(assetName), ".tgz"):
		stagedNew, binaryDigests, err = streamExtractBinariesFromTarGz(archiveTmp, stageDir, wantBins)
	default:
		return res, fmt.Errorf("unsupported CLI archive format %q", assetName)
	}
	if err != nil {
		return res, err
	}
	mainBin := cliBinaryName("fased-app", goos)
	if stagedNew[mainBin] == "" {
		return res, fmt.Errorf("archive %s missing %s binary", assetName, mainBin)
	}
	binOrder := make([]string, 0, len(stagedNew))
	for _, binName := range []string{mainBin, cliBinaryName("fased-signer", goos)} {
		if stagedNew[binName] != "" {
			binOrder = append(binOrder, binName)
		}
	}

	// Offline archives have no trusted version. Compare every shipped executable
	// before stopping services or replacing the retained rollback generation.
	if localArchive != "" {
		res.UpdateAvailable = false
		for name, want := range binaryDigests {
			if got, err := boundedFileHash(filepath.Join(targetDir, name)); err != nil || got != want {
				res.UpdateAvailable = true
				break
			}
		}
		if !res.UpdateAvailable {
			res.LatestVersion = res.CurrentVersion
		}
		if opts.CheckOnly || !res.UpdateAvailable {
			return res, nil
		}
	}

	if err := checkMiningUpdate(ctx, opts, res.SignatureOK || localArchive != "", targetDir, goos, stagedNew); err != nil {
		res.PreflightError = err.Error()
		return res, err
	}
	// Verification may have preceded a long archive download.
	if res.SignatureOK {
		if err := manifest.checkFresh(time.Now()); err != nil {
			return res, err
		}
	}
	if manifestDigest != "" {
		unlock, err := opts.ReleaseHistory(targetDir, manifest, manifestDigest, true)
		if err != nil {
			return res, err
		}
		defer unlock()
	}
	// CLI and in-app swaps share the same retained rollback generation.
	if data := strings.TrimSpace(opts.DataDir); data != "" {
		if _, err := os.Lstat(filepath.Join(data, "update-pending.json")); !errors.Is(err, os.ErrNotExist) {
			return res, errors.New("resolve the pending update before replacing binaries")
		}
	}
	// A leftover backup without its live counterpart belongs to an
	// unresolved generation. Do not attach it to a new install or overwrite it.
	if runtime.GOOS == "linux" && goos != "windows" {
		for _, name := range binOrder {
			dst := filepath.Join(targetDir, name)
			if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
				if _, e := os.Lstat(dst + ".prev"); !errors.Is(e, os.ErrNotExist) {
					return res, fmt.Errorf("resolve orphaned backup for %s before updating", name)
				}
			}
		}
	}
	var wasRunning bool
	if err := CheckStandaloneUpdate(opts.DataDir); err != nil {
		return res, err
	}
	if opts.BeforeSwap != nil {
		var bErr error
		wasRunning, bErr = opts.BeforeSwap(ctx)
		if bErr != nil {
			return res, fmt.Errorf("before-swap lifecycle hook: %w", bErr)
		}
	}

	type swappedEntry struct {
		dst     string
		prev    string
		hadPrev bool
	}
	swapped := make([]swappedEntry, 0, len(binOrder))
	updated := make([]string, 0, len(binOrder))
	isWindows := goos == "windows"

	rollback := func(origErr error) (CLISelfUpdateResult, error) {
		var rbErrs []error
		for i := len(swapped) - 1; i >= 0; i-- {
			entry := swapped[i]
			if !entry.hadPrev {
				if rmErr := os.Remove(entry.dst); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					rbErrs = append(rbErrs, rmErr)
				}
				continue
			}
			if err := restoreBackedUpBinary(entry.prev, entry.dst, isWindows); err != nil {
				rbErrs = append(rbErrs, fmt.Errorf("restore %s: %w", filepath.Base(entry.dst), err))
			}
		}
		if len(rbErrs) == 0 && opts.AfterRollback != nil {
			if arErr := opts.AfterRollback(ctx, wasRunning); arErr != nil {
				rbErrs = append(rbErrs, fmt.Errorf("after-rollback hook: %w", arErr))
			}
		}
		res.Applied = false
		res.RolledBack = len(rbErrs) == 0
		res.RollbackReason = origErr.Error()
		res.UpdatedBinaries = nil
		if len(rbErrs) > 0 {
			return res, fmt.Errorf("self-update failed (%w) and rollback encountered errors: %v", origErr, errors.Join(rbErrs...))
		}
		return res, fmt.Errorf("self-update rolled back: %w", origErr)
	}

	// The lock and shutdown can take time. Check the complete generation
	// before displacing either the live files or their retained backups.
	for _, name := range binOrder {
		got, err := boundedFileHash(stagedNew[name])
		if err != nil {
			return rollback(fmt.Errorf("verify staged %s: %w", name, err))
		}
		if got != binaryDigests[name] {
			return rollback(fmt.Errorf("staged %s changed before replacement", name))
		}
	}
	if res.SignatureOK {
		if err := manifest.checkFresh(time.Now()); err != nil {
			return rollback(err)
		}
	}

	for _, binName := range binOrder {
		dst := filepath.Join(targetDir, binName)
		prev := dst + ".prev"
		newPath := stagedNew[binName]
		if runtime.GOOS != "linux" || isWindows {
			_ = os.Remove(prev)
		}
		hadPrev := false
		var origPerm os.FileMode
		if statInfo, statErr := os.Stat(dst); statErr == nil {
			hadPrev = true
			origPerm = statInfo.Mode().Perm()
			if isWindows {
				if err := os.Rename(dst, prev); err != nil {
					return rollback(fmt.Errorf("backup %s: %w", binName, err))
				}
			} else {
				if err := backupBinary(dst, prev); err != nil {
					return rollback(fmt.Errorf("backup %s: %w", binName, err))
				}
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return rollback(fmt.Errorf("inspect %s: %w", binName, statErr))
		}
		if !isWindows && origPerm != 0 {
			if err := os.Chmod(newPath, origPerm); err != nil {
				return rollback(fmt.Errorf("preserve permissions on %s: %w", binName, err))
			}
		}
		if err := os.Rename(newPath, dst); err != nil {
			if isWindows && hadPrev {
				_ = os.Rename(prev, dst)
				hadPrev = false
			}
			if hadPrev {
				swapped = append(swapped, swappedEntry{dst: dst, prev: prev, hadPrev: true})
			}
			return rollback(fmt.Errorf("replace %s: %w", binName, err))
		}
		swapped = append(swapped, swappedEntry{dst: dst, prev: prev, hadPrev: hadPrev})
		updated = append(updated, dst)
	}

	if err := syncDir(targetDir); err != nil {
		return rollback(fmt.Errorf("sync target directory: %w", err))
	}

	if opts.VerifyNew != nil {
		for _, binName := range binOrder {
			if err := opts.VerifyNew(ctx, filepath.Join(targetDir, binName)); err != nil {
				return rollback(fmt.Errorf("verify updated binary: %w", err))
			}
		}
	}
	if opts.AfterSwap != nil {
		if err := opts.AfterSwap(ctx, wasRunning, manifest.Version, binaryDigests); err != nil {
			return rollback(fmt.Errorf("post-swap activation: %w", err))
		}
	}

	if !opts.KeepPrevBackup {
		for _, entry := range swapped {
			if entry.hadPrev {
				_ = os.Remove(entry.prev)
			}
		}
	}
	_ = syncDir(targetDir)
	res.Applied = true
	res.UpdatedBinaries = updated
	return res, nil
}

// Stage on the destination filesystem. A full disk or an unusable signer
// must fail before replacing Core. Keep both originals until both renames
// are durable so an interrupted publication can be retried while stopped.
func rollbackLinuxPair(dir string, expected map[string]string, publish func(string, string) error) ([]string, error) {
	stage, err := os.MkdirTemp(dir, ".fased-rollback-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	var targets []string
	for _, name := range []string{"fased-app", "fased-signer"} {
		dst := filepath.Join(dir, name)
		current, liveErr := os.Lstat(dst)
		source, prevErr := os.Lstat(dst + ".prev")
		if name == "fased-signer" && os.IsNotExist(liveErr) && os.IsNotExist(prevErr) && len(expected) == 1 {
			continue
		}
		if prevErr != nil || !source.Mode().IsRegular() || expected[name] == "" {
			return nil, fmt.Errorf("missing or invalid rollback backup for %s", name)
		}
		mode := os.FileMode(0700)
		if liveErr == nil {
			if !current.Mode().IsRegular() {
				return nil, fmt.Errorf("invalid rollback destination for %s", name)
			}
			mode |= current.Mode().Perm() & 0055
		} else if !os.IsNotExist(liveErr) {
			return nil, liveErr
		}
		f, err := os.Open(dst + ".prev")
		if err != nil {
			return nil, err
		}
		if held, e := f.Stat(); e != nil || !os.SameFile(source, held) {
			f.Close()
			return nil, errors.New("rollback backup changed before staging")
		}
		_, digest, err := streamToFileAtomic(f, filepath.Join(stage, name), ".copy-*", MaxArtifact, mode)
		if err = errors.Join(err, f.Close()); err != nil {
			return nil, err
		}
		if digest != expected[name] {
			return nil, fmt.Errorf("rollback digest mismatch for %s", name)
		}
		targets = append(targets, dst)
	}
	if len(targets) != len(expected) {
		return nil, errors.New("rollback generation mismatch")
	}
	for i, dst := range targets {
		if err := publish(filepath.Join(stage, filepath.Base(dst)), dst); err != nil {
			return targets[:i], err
		}
	}
	if err := syncDir(dir); err != nil {
		return targets, err
	}
	for _, dst := range targets {
		if err := os.Remove(dst + ".prev"); err != nil {
			return targets, err
		}
	}
	return targets, syncDir(dir)
}

// RollbackCLIBinaries restores the retained generation. A nonempty result
// on error means publication started and the service must stay stopped.
func RollbackCLIBinaries(targetDir, goos string, expected map[string]string) ([]string, error) {
	dir := strings.TrimSpace(targetDir)
	if dir == "" {
		return nil, errors.New("target directory is required for rollback")
	}
	if strings.TrimSpace(goos) == "" {
		goos = runtime.GOOS
	}
	if runtime.GOOS == "linux" && goos == "linux" {
		return rollbackLinuxPair(dir, expected, os.Rename)
	}
	isWindows := strings.EqualFold(goos, "windows")
	var restored []string
	for _, base := range []string{cliBinaryName("fased-app", goos), cliBinaryName("fased-signer", goos)} {
		dst := filepath.Join(dir, base)
		prev := dst + ".prev"
		info, err := os.Lstat(prev)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return restored, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return restored, fmt.Errorf("refusing non-regular rollback backup %s", prev)
		}
		if err := restoreBackedUpBinary(prev, dst, isWindows); err != nil {
			return restored, fmt.Errorf("restore %s: %w", base, err)
		}
		restored = append(restored, dst)
	}
	if len(restored) == 0 {
		return nil, errors.New("no previous binary backup (.prev) found to roll back")
	}
	_ = syncDir(dir)
	return restored, nil
}

// HistoryFiles keeps private-file checks and cross-platform locking with the
// installation host. The updater owns version comparison and the stable record.
type HistoryFiles struct {
	EnsureDir func(string) error
	Lock      func(string) (io.Closer, error)
	Read      func(string) ([]byte, error)
	Write     func(string, any) error
}

// GuardReleaseHistory keeps the stable release floor with the installation,
// outside restorable user data. Never lower it on failed activation. An exact
// retry is allowed. The caller holds the writer lock through rollback.
func (files HistoryFiles) GuardReleaseHistory(dir string, offer DesktopManifest, sha string, apply bool) (func(), error) {
	if dir == "" {
		return nil, errors.New("release history requires installation directory")
	}
	if !hashOK(sha) {
		return nil, errors.New("invalid release history digest")
	}
	root := filepath.Join(dir, ".fased-release")
	path := filepath.Join(root, "stable.json")
	if !apply {
		if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
	}
	if err := files.EnsureDir(root); err != nil {
		return nil, err
	}
	var lock io.Closer
	if apply {
		var err error
		lock, err = files.Lock(filepath.Join(root, "apply.lock"))
		if err != nil {
			return nil, fmt.Errorf("release history lock: %w", err)
		}
		defer func() {
			if lock != nil {
				lock.Close()
			}
		}()
	}
	type floor struct {
		Version string `json:"version"`
		Digest  string `json:"sha256"`
	}
	next := floor{offer.Version, sha}
	var prev floor
	if info, err := os.Lstat(path); err == nil {
		if info.Size() > 1024 {
			return nil, errors.New("invalid release history size")
		}
		data, err := files.Read(path)
		if err != nil || StrictJSON(data, &prev) != nil || !hashOK(prev.Digest) {
			return nil, errors.New("invalid release history")
		}
		newer, err := DesktopUpdateAvailable(prev.Version, offer)
		if err != nil || (!newer && prev != next) {
			return nil, errors.New("signed update conflicts with release history")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if !apply {
		return nil, nil
	}
	if prev != next {
		if err := files.Write(path, next); err != nil {
			return nil, err
		}
	}
	// A previous attempt may have published the record but failed the directory
	// sync. Require a successful sync before allowing even an exact retry.
	if err := syncDir(root); err != nil {
		return nil, err
	}
	held := lock
	lock = nil
	return func() { held.Close() }, nil
}

func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

func streamToExecutableAtomic(src io.Reader, dstPath, tempPattern string, maxBytes int64) (int64, string, error) {
	return streamToFileAtomic(src, dstPath, tempPattern, maxBytes, 0755)
}
func streamToFileAtomic(src io.Reader, dstPath, tempPattern string, maxBytes int64, mode os.FileMode) (written int64, sha256Hex string, err error) {
	dir := filepath.Dir(dstPath)
	f, err := os.CreateTemp(dir, tempPattern)
	if err != nil {
		return 0, "", err
	}
	tmpPath := f.Name()
	keep := false
	defer func() {
		if !keep {
			_ = f.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	h := sha256.New()
	buf := make([]byte, 32*1024)
	n, cErr := io.CopyBuffer(io.MultiWriter(f, h), io.LimitReader(src, maxBytes+1), buf)
	if cErr != nil {
		return n, "", cErr
	}
	if n == 0 || n > maxBytes {
		return n, "", fmt.Errorf("binary %s size %d out of bounds", filepath.Base(dstPath), n)
	}
	if err := f.Chmod(mode); err != nil {
		return n, "", err
	}
	if err := f.Sync(); err != nil {
		return n, "", err
	}
	if err := f.Close(); err != nil {
		return n, "", err
	}
	// Replace destination via atomic rename so running/just-exited executables never raise ETXTBSY.
	if runtime.GOOS == "windows" {
		_ = os.Remove(dstPath)
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return n, "", err
	}
	if err := syncDir(dir); err != nil {
		return n, "", err
	}
	keep = true
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func backupBinary(srcPath, dstPath string) error {
	// An executable hard link is another launcher, and chmod on it would
	// change the live image and any unrelated links. Snapshot privately.
	if runtime.GOOS == "linux" {
		return copyBinarySynced(srcPath, dstPath, 0600)
	}
	if err := os.Link(srcPath, dstPath); err == nil {
		return syncDir(filepath.Dir(dstPath))
	}
	return copyBinarySynced(srcPath, dstPath, 0755)
}

func copyBinarySynced(srcPath, dstPath string, mode os.FileMode) error {
	st, err := os.Lstat(srcPath)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("not a regular binary")
	}

	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	if held, e := src.Stat(); e != nil || !os.SameFile(st, held) {
		return errors.New("binary changed before copy")
	}
	_, _, err = streamToFileAtomic(src, dstPath, ".fased-prev-*", MaxArtifact, mode)
	return err
}

func restoreBackedUpBinary(prevPath, dstPath string, isWindows bool) error {
	if isWindows {
		badPath := dstPath + ".bad"
		_ = os.Remove(badPath)
		if _, err := os.Stat(dstPath); err == nil {
			if err := os.Rename(dstPath, badPath); err != nil {
				return err
			}
		}
		if err := os.Rename(prevPath, dstPath); err != nil {
			return err
		}
		_ = os.Remove(badPath)
		return nil
	}
	if runtime.GOOS == "linux" {
		// Publish an executable only at the normal destination. Keep the
		// rollback source inert even when the restore fails.
		mode := os.FileMode(0700)
		if st, e := os.Lstat(dstPath); e == nil {
			if !st.Mode().IsRegular() {
				return errors.New("invalid rollback destination")
			}
			mode |= st.Mode().Perm() & 0055
		} else if !os.IsNotExist(e) {
			return e
		}
		if err := copyBinarySynced(prevPath, dstPath, mode); err != nil {
			return err
		}
		if err := os.Remove(prevPath); err != nil {
			return err
		}
		return syncDir(filepath.Dir(dstPath))
	}
	if err := os.Rename(prevPath, dstPath); err != nil {
		return err
	}
	return syncDir(filepath.Dir(dstPath))
}

func cliBinaryName(base, goos string) string {
	if goos == "windows" {
		return base + ".exe"
	}
	return base
}

func rewriteAssetURLToBase(manifestURL, filename string) string {
	idx := strings.LastIndexByte(manifestURL, '/')
	if idx < 0 {
		return filename
	}
	return manifestURL[:idx+1] + filename
}

func boundedFileHash(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxArtifact {
		return "", errors.New("expected bounded regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, MaxArtifact+1))
	if err != nil {
		return "", err
	}
	if n != info.Size() {
		return "", errors.New("file changed size during verification")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sha256HexEqual(raw []byte, expectedHex string) bool {
	sum := sha256.Sum256(raw)
	return strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(expectedHex))
}

func checksumListContains(raw []byte, filename, expectedSHA string) bool {
	wantSHA := strings.ToLower(strings.TrimSpace(expectedSHA))
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = path.Base(strings.ReplaceAll(name, "\\", "/"))
		if name == filename && strings.ToLower(fields[0]) == wantSHA {
			return true
		}
	}
	return false
}

func safeArchiveBaseName(entry string) (string, error) {
	norm := strings.ReplaceAll(entry, "\\", "/")
	if strings.Contains(norm, "\x00") || strings.HasPrefix(norm, "/") {
		return "", fmt.Errorf("unsafe archive entry path %q", entry)
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", fmt.Errorf("archive path traversal rejected: %q", entry)
		}
	}
	return path.Base(norm), nil
}

func streamExtractBinariesFromTarGz(archivePath, targetDir string, want map[string]bool) (map[string]string, map[string]string, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid gzip archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	staged := make(map[string]string)
	digests := make(map[string]string)
	cleanup := func() {
		for _, p := range staged {
			_ = os.Remove(p)
		}
	}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("corrupt tar archive: %w", err)
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			cleanup()
			return nil, nil, fmt.Errorf("refusing symlink entry %q in release archive", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base, err := safeArchiveBaseName(hdr.Name)
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		if !want[base] {
			continue
		}
		if _, dup := staged[base]; dup {
			cleanup()
			return nil, nil, fmt.Errorf("duplicate archive binary %s", base)
		}
		if hdr.Size <= 0 || hdr.Size > MaxArtifact {
			cleanup()
			return nil, nil, fmt.Errorf("archive binary %s size out of bounds", base)
		}
		newPath := filepath.Join(targetDir, base+".new")
		n, sumHex, sErr := streamToExecutableAtomic(tr, newPath, ".fased-stage-*", MaxArtifact)
		if sErr != nil || n != hdr.Size {
			cleanup()
			if sErr != nil {
				return nil, nil, fmt.Errorf("stage binary %s: %w", base, sErr)
			}
			return nil, nil, fmt.Errorf("archive binary %s size mismatch: got %d want %d", base, n, hdr.Size)
		}
		staged[base] = newPath
		digests[base] = sumHex
	}
	return staged, digests, nil
}

func streamExtractBinariesFromZip(archivePath, targetDir string, want map[string]bool) (map[string]string, map[string]string, error) {
	af, err := os.Open(archivePath)
	if err != nil {
		return nil, nil, err
	}
	defer af.Close()
	info, err := af.Stat()
	if err != nil {
		return nil, nil, err
	}
	zr, err := zip.NewReader(af, info.Size())
	if err != nil {
		return nil, nil, fmt.Errorf("invalid zip archive: %w", err)
	}
	staged := make(map[string]string)
	digests := make(map[string]string)
	cleanup := func() {
		for _, p := range staged {
			_ = os.Remove(p)
		}
	}
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			cleanup()
			return nil, nil, fmt.Errorf("refusing symlink entry %q in release archive", zf.Name)
		}
		base, err := safeArchiveBaseName(zf.Name)
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		if !want[base] {
			continue
		}
		if _, dup := staged[base]; dup {
			cleanup()
			return nil, nil, fmt.Errorf("duplicate archive binary %s", base)
		}
		rc, err := zf.Open()
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		newPath := filepath.Join(targetDir, base+".new")
		_, sumHex, sErr := streamToExecutableAtomic(rc, newPath, ".fased-stage-*", MaxArtifact)
		_ = rc.Close()
		if sErr != nil {
			cleanup()
			return nil, nil, fmt.Errorf("stage binary %s: %w", base, sErr)
		}
		staged[base] = newPath
		digests[base] = sumHex
	}
	return staged, digests, nil
}
