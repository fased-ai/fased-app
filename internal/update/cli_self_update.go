package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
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

// CLISelfUpdateOptions configures verified cross-platform in-place CLI self-update.
type CLISelfUpdateOptions struct {
	CurrentVersion   string
	TargetDir        string // directory containing fased-app(.exe) and optional fased-signer(.exe)
	GOOS             string // defaults to runtime.GOOS
	GOARCH           string // defaults to runtime.GOARCH
	ManifestURL      string // defaults to DefaultDesktopManifestURL
	SignatureURL     string // optional detached .sig URL (defaults to ManifestURL + ".sig" when ManifestPubKey is set or FASED_REQUIRE_MANIFEST_SIG=1)
	ManifestPubKey   ed25519.PublicKey
	CheckOnly        bool
	HTTPClient       *http.Client // optional injected client for deterministic tests
	AllowCustomHosts bool         // test-only override for httptest URLs
}

// CLISelfUpdateResult reports the outcome of a verified CLI self-update check or apply.
type CLISelfUpdateResult struct {
	CurrentVersion  string   `json:"currentVersion"`
	LatestVersion   string   `json:"latestVersion"`
	ReleaseTag      string   `json:"releaseTag"`
	UpdateAvailable bool     `json:"updateAvailable"`
	Applied         bool     `json:"applied"`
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

func defaultCLISelfUpdateClient(allowCustomHosts bool) *http.Client {
	cli := netguard.NewSafeClient(60*time.Second, netguard.Options{})
	cli.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 4 {
			return errors.New("too many update redirects")
		}
		if !allowCustomHosts && !trustedGitHubReleaseURL(next.URL.String()) {
			return fmt.Errorf("refusing untrusted update redirect target %q", next.URL.Hostname())
		}
		next.Header.Del("Authorization")
		next.Header.Del("Cookie")
		return nil
	}
	return cli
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
	return desktopReleaseDownloadBase + "v" + ver + "-desktop/desktop-release-manifest.json", nil
}

func safeDownloadBytes(ctx context.Context, cli *http.Client, rawURL string, maxBytes int64, allowCustomHosts bool) ([]byte, int, error) {
	if !allowCustomHosts && !trustedGitHubReleaseURL(rawURL) {
		return nil, 0, fmt.Errorf("refusing untrusted update URL %q", rawURL)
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

// SelfUpdateCLI fetches and verifies desktop-release-manifest.json (with optional/required
// Ed25519 signature), checks semver, downloads the matching OS/arch CLI archive, verifies
// SHA-256 (plus SHA256SUMS.txt if present), extracts fased-app and fased-signer safely,
// and atomically swaps them in TargetDir.
func SelfUpdateCLI(ctx context.Context, opts CLISelfUpdateOptions) (CLISelfUpdateResult, error) {
	goos := strings.ToLower(strings.TrimSpace(opts.GOOS))
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.ToLower(strings.TrimSpace(opts.GOARCH))
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	cli := opts.HTTPClient
	if cli == nil {
		cli = defaultCLISelfUpdateClient(opts.AllowCustomHosts)
	}
	manifestURL := strings.TrimSpace(opts.ManifestURL)
	if manifestURL == "" || manifestURL == DefaultDesktopManifestURL {
		resolved, err := resolveLatestDesktopManifestURL(ctx, cli, DefaultLatestReleaseURL)
		if err != nil {
			return CLISelfUpdateResult{}, fmt.Errorf("resolve latest desktop release: %w", err)
		}
		manifestURL = resolved
	}

	rawManifest, _, err := safeDownloadBytes(ctx, cli, manifestURL, MaxDesktopDocument, opts.AllowCustomHosts)
	if err != nil {
		return CLISelfUpdateResult{}, fmt.Errorf("fetch release manifest: %w", err)
	}
	var sigRaw []byte
	requireSig := strings.TrimSpace(os.Getenv("FASED_REQUIRE_MANIFEST_SIG")) == "1"
	if requireSig || len(opts.ManifestPubKey) == ed25519.PublicKeySize || strings.TrimSpace(opts.SignatureURL) != "" {
		sigURL := strings.TrimSpace(opts.SignatureURL)
		if sigURL == "" {
			sigURL = manifestURL + ".sig"
		}
		if sBytes, status, sErr := safeDownloadBytes(ctx, cli, sigURL, 1024, opts.AllowCustomHosts); sErr == nil {
			sigRaw = sBytes
		} else if requireSig || status != http.StatusNotFound {
			return CLISelfUpdateResult{}, fmt.Errorf("fetch manifest signature: %w", sErr)
		}
	}

	manifest, err := ParseVerifiedDesktopManifest(rawManifest, sigRaw, opts.ManifestPubKey)
	if err != nil {
		return CLISelfUpdateResult{}, err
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
	res := CLISelfUpdateResult{
		CurrentVersion:  strings.TrimSpace(opts.CurrentVersion),
		LatestVersion:   manifest.Version,
		ReleaseTag:      manifest.ReleaseTag,
		UpdateAvailable: avail,
		SignatureOK:     len(sigRaw) > 0 && len(opts.ManifestPubKey) == ed25519.PublicKeySize,
	}
	assetName, asset, err := SelectCLIAsset(manifest, goos, goarch)
	if err != nil {
		return res, err
	}
	res.AssetName = assetName
	res.AssetSHA256 = asset.SHA256
	if !avail || opts.CheckOnly {
		return res, nil
	}
	targetDir := strings.TrimSpace(opts.TargetDir)
	if targetDir == "" {
		return res, errors.New("target directory is required for CLI self-update")
	}

	// Cross-check SHA256SUMS.txt if present in manifest.
	if sumsAsset, ok := manifest.Assets["SHA256SUMS.txt"]; ok {
		sumsURL := sumsAsset.URL
		if opts.AllowCustomHosts {
			sumsURL = rewriteAssetURLToBase(manifestURL, "SHA256SUMS.txt")
		}
		sumsRaw, _, sErr := safeDownloadBytes(ctx, cli, sumsURL, MaxDesktopDocument, opts.AllowCustomHosts)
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

	assetURL := asset.URL
	if opts.AllowCustomHosts {
		assetURL = rewriteAssetURLToBase(manifestURL, assetName)
	}
	archiveBytes, _, err := safeDownloadBytes(ctx, cli, assetURL, MaxArtifact, opts.AllowCustomHosts)
	if err != nil {
		return res, fmt.Errorf("download CLI archive %s: %w", assetName, err)
	}
	if int64(len(archiveBytes)) != asset.Bytes {
		return res, fmt.Errorf("archive size mismatch: got %d want %d", len(archiveBytes), asset.Bytes)
	}
	if !sha256HexEqual(archiveBytes, asset.SHA256) {
		return res, errors.New("CLI archive SHA-256 verification failed; aborting update")
	}

	wantBins := map[string]bool{
		cliBinaryName("fased-app", goos):    true,
		cliBinaryName("fased-signer", goos): true,
	}
	var extracted map[string][]byte
	switch {
	case strings.HasSuffix(strings.ToLower(assetName), ".zip"):
		extracted, err = extractBinariesFromZip(archiveBytes, wantBins)
	case strings.HasSuffix(strings.ToLower(assetName), ".tar.gz"), strings.HasSuffix(strings.ToLower(assetName), ".tgz"):
		extracted, err = extractBinariesFromTarGz(archiveBytes, wantBins)
	default:
		return res, fmt.Errorf("unsupported CLI archive format %q", assetName)
	}
	if err != nil {
		return res, err
	}
	mainBin := cliBinaryName("fased-app", goos)
	if len(extracted[mainBin]) == 0 {
		return res, fmt.Errorf("archive %s missing %s binary", assetName, mainBin)
	}

	updated := make([]string, 0, len(extracted))
	for _, binName := range []string{mainBin, cliBinaryName("fased-signer", goos)} {
		rawBin, ok := extracted[binName]
		if !ok || len(rawBin) == 0 {
			continue
		}
		dst := filepath.Join(targetDir, binName)
		if err := atomicSwapBinary(dst, rawBin, goos == "windows"); err != nil {
			return res, fmt.Errorf("replace %s: %w", binName, err)
		}
		updated = append(updated, dst)
	}
	res.Applied = true
	res.UpdatedBinaries = updated
	return res, nil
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

func extractBinariesFromTarGz(raw []byte, want map[string]bool) (map[string][]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid gzip archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	out := make(map[string][]byte)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("corrupt tar archive: %w", err)
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return nil, fmt.Errorf("refusing symlink entry %q in release archive", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base, err := safeArchiveBaseName(hdr.Name)
		if err != nil {
			return nil, err
		}
		if !want[base] {
			continue
		}
		if hdr.Size <= 0 || hdr.Size > MaxArtifact {
			return nil, fmt.Errorf("archive binary %s size out of bounds", base)
		}
		data, err := io.ReadAll(io.LimitReader(tr, MaxArtifact+1))
		if err != nil || int64(len(data)) > MaxArtifact {
			return nil, fmt.Errorf("read binary %s: %w", base, err)
		}
		out[base] = data
	}
	return out, nil
}

func extractBinariesFromZip(raw []byte, want map[string]bool) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("invalid zip archive: %w", err)
	}
	out := make(map[string][]byte)
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("refusing symlink entry %q in release archive", f.Name)
		}
		base, err := safeArchiveBaseName(f.Name)
		if err != nil {
			return nil, err
		}
		if !want[base] {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, rErr := io.ReadAll(io.LimitReader(rc, MaxArtifact+1))
		_ = rc.Close()
		if rErr != nil || int64(len(data)) > MaxArtifact {
			return nil, fmt.Errorf("read binary %s: %w", base, rErr)
		}
		out[base] = data
	}
	return out, nil
}

func atomicSwapBinary(dstPath string, data []byte, isWindows bool) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpPath := dstPath + ".new"
	_ = os.Remove(tmpPath)
	if err := os.WriteFile(tmpPath, data, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if isWindows {
		oldPath := dstPath + ".old"
		_ = os.Remove(oldPath)
		if _, statErr := os.Stat(dstPath); statErr == nil {
			if err := os.Rename(dstPath, oldPath); err != nil {
				_ = os.Remove(tmpPath)
				return err
			}
		}
		if err := os.Rename(tmpPath, dstPath); err != nil {
			_ = os.Rename(oldPath, dstPath)
			_ = os.Remove(tmpPath)
			return err
		}
		_ = os.Remove(oldPath)
		return nil
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
