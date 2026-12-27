package update

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
)

const (
	MaxDesktopDocument         = 64 << 10
	MaxDesktopAssets           = 32
	desktopReleaseDownloadBase = "https://github.com/fased-ai/fased-app/releases/download/"
)

// DesktopAsset describes one downloadable binary, installer, or checksum file
// listed in desktop-release-manifest.json on a vX.Y.Z-desktop companion release.
type DesktopAsset struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	Kind   string `json:"kind"`
}

// PlatformSigningStatus tracks per-OS code signing, notarization, and provenance attestation.
type PlatformSigningStatus struct {
	RPMSigner *string `json:"rpmSigner,omitempty"`
	Signed    bool    `json:"signed"`
	Notarized *bool   `json:"notarized,omitempty"`
	Attested  *bool   `json:"attested,omitempty"`
}

// DesktopManifest binds the companion desktop and multi-OS CLI release inventory
// to an exact semver product version and immutable release tag.
type DesktopManifest struct {
	IssuedAt          int64                            `json:"issuedAt,omitempty"`
	ExpiresAt         int64                            `json:"expiresAt,omitempty"`
	SchemaVersion     int                              `json:"schemaVersion"`
	Version           string                           `json:"version"`
	ReleaseTag        string                           `json:"releaseTag"`
	Source            string                           `json:"source"`
	Signed            bool                             `json:"signed"`
	SigningByPlatform map[string]PlatformSigningStatus `json:"signingByPlatform,omitempty"`
	Assets            map[string]DesktopAsset          `json:"assets"`
}

type semverTriplet struct {
	major, minor, patch uint64
}

func parseSemverTriplet(raw string) (semverTriplet, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return semverTriplet{}, errors.New("canonical X.Y.Z semver version required")
	}
	var vals [3]uint64
	for i, part := range parts {
		v, err := strconv.ParseUint(part, 10, 20)
		if err != nil || v >= 1000000 || strconv.FormatUint(v, 10) != part {
			return semverTriplet{}, errors.New("canonical bounded semver component required")
		}
		vals[i] = v
	}
	return semverTriplet{vals[0], vals[1], vals[2]}, nil
}

func (a semverTriplet) compare(b semverTriplet) int {
	for _, pair := range [][2]uint64{{a.major, b.major}, {a.minor, b.minor}, {a.patch, b.patch}} {
		if pair[0] < pair[1] {
			return -1
		}
		if pair[0] > pair[1] {
			return 1
		}
	}
	return 0
}

func canonicalHex40(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 20 && hex.EncodeToString(b) == s
}

func desktopAssetNameOK(name string) bool {
	if len(name) == 0 || len(name) > 128 || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, "/\\\x00 \r\n\t") || path.Base(name) != name {
		return false
	}
	return true
}

func validDesktopOS(os string) bool {
	return os == "linux" || os == "darwin" || os == "windows" || os == "all"
}

func validDesktopArch(arch string) bool {
	return arch == "amd64" || arch == "arm64" || arch == "all"
}

func validDesktopKind(kind string) bool {
	return kind == "cli" || kind == "desktop" || kind == "installer" || kind == "checksums"
}

func validDesktopReleaseTag(tag, version string) bool {
	return tag == "v"+version || tag == "v"+version+"-desktop"
}

// ParseDesktopManifest validates a serialized desktop-release-manifest.json
// using bounded strict JSON decoding and exact URL, digest, and version bindings.
func ParseDesktopManifest(raw []byte) (DesktopManifest, error) {
	var m DesktopManifest
	if err := StrictJSONBounded(raw, &m, MaxDesktopDocument); err != nil {
		return DesktopManifest{}, err
	}
	if m.SchemaVersion != 1 {
		return DesktopManifest{}, errors.New("unsupported desktop manifest schema version")
	}
	if _, err := parseSemverTriplet(m.Version); err != nil {
		return DesktopManifest{}, err
	}
	if !validDesktopReleaseTag(m.ReleaseTag, m.Version) {
		return DesktopManifest{}, errors.New("desktop manifest releaseTag mismatch")
	}
	if !canonicalHex40(m.Source) {
		return DesktopManifest{}, errors.New("canonical 40-hex source commit required")
	}
	if len(m.Assets) == 0 || len(m.Assets) > MaxDesktopAssets {
		return DesktopManifest{}, errors.New("desktop manifest requires 1..32 assets")
	}
	const certificate = "fased-rpm-signing-key.asc"
	key, hasKey := m.Assets[certificate]
	if hasKey && (key.Kind != "signing-key" || key.OS != "linux" || key.Arch != "all") {
		return DesktopManifest{}, errors.New("invalid RPM certificate asset")
	}
	if hasKey != (m.SigningByPlatform["linux"].RPMSigner != nil) {
		return DesktopManifest{}, errors.New("incomplete RPM certificate inventory")
	}
	for platform, status := range m.SigningByPlatform {
		if status.RPMSigner != nil && (platform != "linux" || !canonicalHex40(strings.ToLower(*status.RPMSigner))) {
			return DesktopManifest{}, errors.New("invalid RPM signer fingerprint")
		}
	}
	wantPrefix := desktopReleaseDownloadBase + m.ReleaseTag + "/"
	for filename, asset := range m.Assets {
		if !desktopAssetNameOK(filename) {
			return DesktopManifest{}, errors.New("invalid desktop manifest asset name")
		}
		if asset.URL != wantPrefix+filename {
			return DesktopManifest{}, errors.New("desktop manifest asset URL mismatch")
		}
		if !hashOK(asset.SHA256) || asset.Bytes <= 0 || asset.Bytes > MaxArtifact {
			return DesktopManifest{}, errors.New("invalid desktop manifest asset checksum or byte size")
		}
		if !validDesktopOS(asset.OS) || !validDesktopArch(asset.Arch) || (filename != certificate && !validDesktopKind(asset.Kind)) {
			return DesktopManifest{}, errors.New("invalid desktop manifest asset metadata")
		}
	}
	return m, nil
}

// DesktopUpdateAvailable reports whether a validated desktop manifest offers
// a strictly newer X.Y.Z product version than currentVersion.
func DesktopUpdateAvailable(currentVersion string, m DesktopManifest) (bool, error) {
	rawManifest, err := parseSemverTriplet(m.Version)
	if err != nil {
		return false, err
	}
	if m.SchemaVersion != 1 || !validDesktopReleaseTag(m.ReleaseTag, m.Version) || len(m.Assets) == 0 {
		return false, errors.New("validated desktop manifest required")
	}
	trimmed := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(currentVersion), "-desktop"), "v")
	cur, err := parseSemverTriplet(trimmed)
	if err != nil {
		return false, err
	}
	return rawManifest.compare(cur) > 0, nil
}

// VerifyDesktopManifestSignature verifies a detached Ed25519 signature (raw 64 bytes,
// 128-char hex, or standard/raw base64) over rawManifest using pubKey.
func VerifyDesktopManifestSignature(rawManifest, sigRaw []byte, pubKey ed25519.PublicKey) error {
	if len(pubKey) != ed25519.PublicKeySize {
		return errors.New("invalid Ed25519 manifest public key length")
	}
	if len(rawManifest) == 0 || len(rawManifest) > MaxDesktopDocument {
		return errors.New("invalid manifest payload size")
	}
	var sig []byte
	trimmed := strings.TrimSpace(string(sigRaw))
	switch {
	case len(sigRaw) == ed25519.SignatureSize:
		sig = sigRaw
	case len(trimmed) == ed25519.SignatureSize*2:
		if b, err := hex.DecodeString(trimmed); err == nil && len(b) == ed25519.SignatureSize {
			sig = b
		}
	default:
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			if b, err := enc.DecodeString(trimmed); err == nil && len(b) == ed25519.SignatureSize {
				sig = b
				break
			}
		}
	}
	if len(sig) != ed25519.SignatureSize {
		return errors.New("invalid Ed25519 manifest signature encoding")
	}
	if !ed25519.Verify(pubKey, rawManifest, sig) {
		return errors.New("desktop manifest Ed25519 signature verification failed")
	}
	return nil
}

// RequireManifestSignature reports whether Ed25519 manifest signature
// verification must fail closed (always true in official release builds or when
// FASED_REQUIRE_MANIFEST_SIG=1).
func RequireManifestSignature() bool {
	return onchain.IsReleaseBuild() || strings.TrimSpace(os.Getenv("FASED_REQUIRE_MANIFEST_SIG")) == "1"
}

// ParseVerifiedDesktopManifest parses desktop-release-manifest.json and enforces Ed25519
// signature verification whenever sigRaw is non-empty, pubKey is configured, or RequireManifestSignature() is true.
func ParseVerifiedDesktopManifest(rawManifest, sigRaw []byte, pubKey ed25519.PublicKey) (DesktopManifest, error) {
	verified := RequireManifestSignature() || len(pubKey) > 0 || len(sigRaw) > 0
	if verified {
		if len(pubKey) != ed25519.PublicKeySize {
			return DesktopManifest{}, errors.New("Ed25519 manifest signature requires a configured 32-byte public key")
		}
		if len(sigRaw) == 0 {
			return DesktopManifest{}, errors.New("missing desktop manifest Ed25519 signature")
		}
		if err := VerifyDesktopManifestSignature(rawManifest, sigRaw, pubKey); err != nil {
			return DesktopManifest{}, err
		}
	}
	m, err := ParseDesktopManifest(rawManifest)
	if err != nil {
		return DesktopManifest{}, err
	}
	if verified || m.IssuedAt != 0 || m.ExpiresAt != 0 {
		if err := m.checkFresh(time.Now()); err != nil {
			return DesktopManifest{}, err
		}
	}
	return m, nil
}

// The publisher selects the validity interval. A first install has no local
// release history, so even a correctly signed offer must carry both bounds.
func (m DesktopManifest) checkFresh(now time.Time) error {
	if m.IssuedAt <= 0 || m.IssuedAt > now.Unix() || now.Unix() >= m.ExpiresAt {
		return errors.New("release manifest outside its signed validity interval")
	}
	return nil
}

// SelectCLIAsset finds the matching OS/arch CLI archive in a validated DesktopManifest.
func SelectCLIAsset(m DesktopManifest, goos, goarch string) (string, DesktopAsset, error) {
	wantOS := strings.ToLower(strings.TrimSpace(goos))
	wantArch := strings.ToLower(strings.TrimSpace(goarch))
	// Darwin publishes both formats. Match the bootstrap installer's ZIP preference.
	var fallback string
	for _, name := range m.AssetsFor(wantOS, wantArch) {
		asset := m.Assets[name]
		if asset.Kind == "cli" && asset.OS == wantOS && asset.Arch == wantArch {
			if wantOS != "darwin" || strings.HasSuffix(name, ".zip") {
				return name, asset, nil
			}
			fallback = name
		}
	}
	if fallback != "" {
		return fallback, m.Assets[fallback], nil
	}
	return "", DesktopAsset{}, fmt.Errorf("no CLI release archive in %s for %s/%s", m.ReleaseTag, wantOS, wantArch)
}

// DesktopReleaseVersion accepts only a canonical product tag from the same repository.
func DesktopReleaseVersion(base *url.URL, location string) (string, error) {
	location = strings.TrimSpace(location)
	if location == "" || len(location) > 1024 {
		return "", errors.New("missing redirect location")
	}
	tag, err := base.Parse(location)
	if err != nil || tag.Scheme != base.Scheme || !strings.EqualFold(tag.Host, base.Host) || tag.User != nil {
		return "", errors.New("untrusted latest release redirect origin")
	}
	version, ok := strings.CutPrefix(tag.Path, "/fased-ai/fased-app/releases/tag/v")
	if !ok {
		return "", errors.New("unexpected latest release tag path")
	}
	_, err = parseSemverTriplet(version)
	return version, err
}

func (m DesktopManifest) AssetsFor(targetOS, arch string) []string {
	var names []string
	for name, a := range m.Assets {
		if a.Kind != "signing-key" && (a.OS == targetOS || a.OS == "all") && (a.Arch == arch || a.Arch == "all") {
			names = append(names, name)
		}
	}
	kinds := []string{"desktop", "cli", "installer", "checksums"}
	slices.SortFunc(names, func(a, b string) int {
		if diff := slices.Index(kinds, m.Assets[a].Kind) - slices.Index(kinds, m.Assets[b].Kind); diff != 0 {
			return diff
		}
		return strings.Compare(a, b)
	})
	return names
}

// Accept DNS labels only, including signed asset redirects on GitHub's CDN.
var desktopHost = regexp.MustCompile(`(?i)^(github[.]com|([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?[.])*githubusercontent[.]com)$`)

func ValidateDesktopReleaseURL(u *url.URL) error {
	if u == nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Fragment != "" || u.RawFragment != "" {
		return errors.New("desktop release HTTPS URL required")
	}
	if u.Port() != "" && u.Port() != "443" || len(u.Hostname()) > 253 || !desktopHost.MatchString(u.Hostname()) {
		return errors.New("desktop release destination refused")
	}
	if raw := u.String(); len(raw) > 4096 || strings.ContainsAny(raw, " \t\r\n") {
		return errors.New("desktop release URL refused")
	}
	return nil
}

// ResolveDesktopRelease checks the whole answer before Core attempts any connection.
func ResolveDesktopRelease(ctx context.Context, network, address string, lookup func(context.Context, string, string) ([]netip.Addr, error)) ([]netip.Addr, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" || network != "tcp" || len(host) > 253 || !desktopHost.MatchString(host) {
		return nil, errors.New("desktop release destination refused")
	}
	ips, err := lookup(ctx, "ip", host)
	if err != nil || len(ips) == 0 || len(ips) > 32 {
		return nil, errors.New("desktop release DNS unavailable")
	}
	for _, ip := range ips {
		if !netguard.IsPublicDownloadIP(ip) {
			return nil, errors.New("desktop release destination refused")
		}
	}
	return ips, nil
}

// ReadDesktopManifest reads metadata only. Fall back to the companion tag
// exclusively when the canonical manifest is absent.
func ReadDesktopManifest(ctx context.Context, rt http.RoundTripper, base, version string) (DesktopManifest, bool, error) {
	if rt == nil {
		return DesktopManifest{}, false, errors.New("desktop release transport required")
	}
	if _, err := parseSemverTriplet(version); err != nil {
		return DesktopManifest{}, false, err
	}
	if base == "" {
		base = desktopReleaseDownloadBase
	}
	origin, err := url.Parse(base)
	if err != nil || origin.User != nil || origin.RawQuery != "" || origin.Fragment != "" {
		return DesktopManifest{}, false, errors.New("invalid desktop download base")
	}
	// The only custom origin is a loopback fixture. The production transport
	// independently requires HTTPS, a trusted release host and public addresses.
	local := origin.Scheme == "http" && netguard.IsLoopbackHostname(origin.Hostname())
	if !local && ValidateDesktopReleaseURL(origin) != nil {
		return DesktopManifest{}, false, errors.New("untrusted desktop download base")
	}
	client := &http.Client{Transport: rt, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		if local && next.URL.Scheme == origin.Scheme && next.URL.Host == origin.Host && next.URL.User == nil {
			return nil
		}
		return ValidateDesktopReleaseURL(next.URL)
	}}
	tag := "v" + version
	read := func(suffix string) ([]byte, int, error) {
		target := strings.TrimRight(base, "/") + "/" + tag + "/desktop-release-manifest.json" + suffix
		return safeDownloadBytes(ctx, client, target, MaxDesktopDocument, local, false)
	}
	raw, status, err := read("")
	if status == http.StatusNotFound {
		tag += "-desktop"
		raw, status, err = read("")
	}
	if status == http.StatusNotFound {
		return DesktopManifest{}, false, ErrDesktopManifestNotPublished
	}
	if err != nil {
		return DesktopManifest{}, false, err
	}
	key, err := DefaultManifestPubKey()
	if err != nil {
		return DesktopManifest{}, false, err
	}
	if RequireManifestSignature() && len(key) == 0 {
		return DesktopManifest{}, false, errors.New("desktop manifest Ed25519 public key not configured for release build")
	}
	var sig []byte
	if len(key) > 0 {
		sig, _, err = read(".sig")
		if err != nil {
			return DesktopManifest{}, false, err
		}
	}
	m, err := ParseVerifiedDesktopManifest(raw, sig, key)
	if err != nil {
		return DesktopManifest{}, false, err
	}
	if m.Version != version || m.ReleaseTag != tag {
		return DesktopManifest{}, false, errors.New("desktop manifest version mismatch")
	}
	return m, len(key) > 0, nil
}

var ErrDesktopManifestNotPublished = errors.New("desktop release manifest not published")
