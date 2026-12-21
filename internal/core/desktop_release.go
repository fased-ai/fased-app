package core

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/news"
	"github.com/fased-ai/fased-app/internal/update"
)

const (
	defaultDesktopReleasesLatestURL   = "https://github.com/fased-ai/fased-app/releases/latest"
	defaultDesktopReleaseDownloadBase = "https://github.com/fased-ai/fased-app/releases/download/"
	defaultDesktopReleaseTagURLBase   = "https://github.com/fased-ai/fased-app/releases/tag/"
	desktopReleaseLatestPathPrefix    = "/fased-ai/fased-app/releases/tag/"
	desktopReleaseCacheTTL            = 60 * time.Second
	desktopReleaseRequestTimeout      = 12 * time.Second
	desktopReleaseMaxURLBytes         = 4096
)

var errDesktopManifestNotPublished = errors.New("desktop release manifest not published")

type DesktopReleaseAssetView struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type DesktopReleaseCheckView struct {
	InstalledVersion string                    `json:"installedVersion"`
	LatestVersion    string                    `json:"latestVersion"`
	ReleaseTag       string                    `json:"releaseTag"`
	ReleaseURL       string                    `json:"releaseUrl"`
	UpdateAvailable  bool                      `json:"updateAvailable"`
	Signed           bool                      `json:"signed"`
	ManifestVerified bool                      `json:"manifestVerified,omitempty"`
	Platform         string                    `json:"platform"`
	Arch             string                    `json:"arch"`
	Assets           []DesktopReleaseAssetView `json:"assets"`
	CheckedAt        int64                     `json:"checkedAt"`
}

type desktopReleaseCache struct {
	mu           sync.Mutex
	cached       *DesktopReleaseCheckView
	cachedAt     time.Time
	lastErrAt    time.Time
	now          func() time.Time
	transport    http.RoundTripper
	latestURL    string
	downloadBase string
	fetcher      func(context.Context) (DesktopReleaseCheckView, error)
}

// UpdateSummaryView is the lightweight, always-200 status summary used by the
// persistent bottom status bar across every Fased workspace.
type UpdateSummaryView struct {
	Available        bool   `json:"available"`
	CanApply         bool   `json:"canApply"`
	InstalledVersion string `json:"installedVersion"`
	LatestVersion    string `json:"latestVersion,omitempty"`
	Source           string `json:"source"`
}

const desktopReleaseSummaryErrorCooldown = 5 * time.Minute

func (h *HTTPHandler) updateSummaryAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	if len(r.URL.Query()) != 0 {
		writeError(w, 400, "unexpected query parameters")
		return
	}
	out := UpdateSummaryView{
		CanApply:         h.selfUpdate.Load().CanApply(),
		InstalledVersion: Version,
		Source:           "none",
	}
	controllerManaged := false
	_ = controllerManaged
	if controllerManaged {
		out.Source = "controller"
		writeJSON(w, 200, out)
		return
	}
	if (h.store != nil && h.store.providerFixture && h.desktopRelease.fetcher == nil) || os.Getenv("FASED_DISABLE_UPDATE_CHECK") == "1" {
		writeJSON(w, 200, out)
		return
	}
	now := h.desktopRelease.clockNow()
	h.desktopRelease.mu.Lock()
	recentErr := !h.desktopRelease.lastErrAt.IsZero() && now.Sub(h.desktopRelease.lastErrAt) < desktopReleaseSummaryErrorCooldown
	h.desktopRelease.mu.Unlock()
	if recentErr {
		writeJSON(w, 200, out)
		return
	}
	checkCtx, cancel := context.WithTimeout(r.Context(), 3500*time.Millisecond)
	defer cancel()
	view, err := h.checkDesktopRelease(checkCtx)
	if err != nil {
		h.desktopRelease.mu.Lock()
		h.desktopRelease.lastErrAt = h.desktopRelease.clockNow()
		h.desktopRelease.mu.Unlock()
		writeJSON(w, 200, out)
		return
	}
	out.Source = "desktop-release"
	if view.UpdateAvailable {
		out.Available = true
		out.LatestVersion = view.LatestVersion
	}
	writeJSON(w, 200, out)
}

func (c *desktopReleaseCache) clockNow() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *desktopReleaseCache) invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.cached = nil
	c.cachedAt = time.Time{}
	c.lastErrAt = time.Time{}
	c.mu.Unlock()
}

func (h *HTTPHandler) desktopReleaseAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	if len(r.URL.Query()) != 0 {
		writeError(w, 400, "unexpected query parameters")
		return
	}
	view, err := h.checkDesktopRelease(r.Context())
	if errors.Is(err, errDesktopManifestNotPublished) {
		writeError(w, 404, "Desktop release manifest is not published yet.")
		return
	}
	if err != nil {
		writeError(w, 502, "Could not check desktop release feed.")
		return
	}
	writeJSON(w, 200, view)
}

func (h *HTTPHandler) checkDesktopRelease(ctx context.Context) (DesktopReleaseCheckView, error) {
	now := h.desktopRelease.clockNow()
	h.desktopRelease.mu.Lock()
	if h.desktopRelease.cached != nil && now.Sub(h.desktopRelease.cachedAt) < desktopReleaseCacheTTL {
		out := *h.desktopRelease.cached
		out.Assets = append([]DesktopReleaseAssetView(nil), h.desktopRelease.cached.Assets...)
		h.desktopRelease.mu.Unlock()
		return out, nil
	}
	fetcher := h.desktopRelease.fetcher
	rt := h.desktopRelease.transport
	latestURL := h.desktopRelease.latestURL
	downloadBase := h.desktopRelease.downloadBase
	h.desktopRelease.mu.Unlock()

	var (
		view DesktopReleaseCheckView
		err  error
	)
	if fetcher != nil {
		view, err = fetcher(ctx)
	} else {
		view, err = fetchPublicDesktopRelease(ctx, rt, latestURL, downloadBase, Version, runtime.GOOS, runtime.GOARCH, now)
	}
	if err != nil {
		return DesktopReleaseCheckView{}, err
	}
	h.desktopRelease.mu.Lock()
	copyView := view
	copyView.Assets = append([]DesktopReleaseAssetView(nil), view.Assets...)
	h.desktopRelease.cached = &copyView
	h.desktopRelease.cachedAt = h.desktopRelease.clockNow()
	h.desktopRelease.mu.Unlock()
	return view, nil
}

func fetchPublicDesktopRelease(
	ctx context.Context,
	rt http.RoundTripper,
	latestURL, downloadBase, installedVersion, targetOS, targetArch string,
	checkedAt time.Time,
) (DesktopReleaseCheckView, error) {
	if rt == nil {
		drt := newDesktopReleaseTransport()
		defer drt.transport.CloseIdleConnections()
		rt = drt
	}
	if latestURL == "" {
		latestURL = defaultDesktopReleasesLatestURL
	}
	if downloadBase == "" {
		downloadBase = defaultDesktopReleaseDownloadBase
	}
	baseParsed, err := url.Parse(latestURL)
	if err != nil || baseParsed.Scheme == "" || baseParsed.Host == "" {
		return DesktopReleaseCheckView{}, errors.New("invalid desktop latest URL")
	}

	reqCtx, cancel := context.WithTimeout(ctx, desktopReleaseRequestTimeout)
	defer cancel()

	noRedirectClient := &http.Client{
		Transport: rt,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, latestURL, nil)
	if err != nil {
		return DesktopReleaseCheckView{}, err
	}
	req.Header.Set("User-Agent", "fased-app")
	resp, err := noRedirectClient.Do(req)
	if err != nil {
		return DesktopReleaseCheckView{}, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()

	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return DesktopReleaseCheckView{}, errors.New("unexpected latest release redirect status")
	}
	_, latestVersion, err := latestTagFromRedirectURL(baseParsed, resp.Header.Get("Location"))
	if err != nil {
		return DesktopReleaseCheckView{}, err
	}
	releaseTag := "v" + latestVersion
	manifestURL := strings.TrimRight(downloadBase, "/") + "/" + releaseTag + "/desktop-release-manifest.json"

	downloadClient := &http.Client{
		Transport: rt,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			if !allowedDesktopDownloadURL(next.URL, baseParsed) {
				return errors.New("untrusted desktop manifest redirect target")
			}
			return nil
		},
	}
	doManifestGet := func(targetURL string) (*http.Response, error) {
		mReq, rErr := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
		if rErr != nil {
			return nil, rErr
		}
		mReq.Header.Set("User-Agent", "fased-app")
		mReq.Header.Set("Accept", "application/json")
		return downloadClient.Do(mReq)
	}
	mResp, err := doManifestGet(manifestURL)
	if err != nil {
		return DesktopReleaseCheckView{}, err
	}
	if mResp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(mResp.Body, 4096))
		_ = mResp.Body.Close()
		releaseTag = "v" + latestVersion + "-desktop"
		manifestURL = strings.TrimRight(downloadBase, "/") + "/" + releaseTag + "/desktop-release-manifest.json"
		mResp, err = doManifestGet(manifestURL)
		if err != nil {
			return DesktopReleaseCheckView{}, err
		}
	}
	defer mResp.Body.Close()

	if mResp.StatusCode == http.StatusNotFound {
		return DesktopReleaseCheckView{}, errDesktopManifestNotPublished
	}
	if mResp.StatusCode != http.StatusOK {
		return DesktopReleaseCheckView{}, errors.New("unexpected desktop manifest HTTP status")
	}
	raw, err := io.ReadAll(io.LimitReader(mResp.Body, update.MaxDesktopDocument+1))
	if err != nil {
		return DesktopReleaseCheckView{}, err
	}
	if len(raw) > update.MaxDesktopDocument {
		return DesktopReleaseCheckView{}, errors.New("desktop manifest exceeds size limit")
	}
	manifest, err := update.ParseDesktopManifest(raw)
	if err != nil {
		return DesktopReleaseCheckView{}, err
	}
	pubKey, kErr := update.DefaultManifestPubKey()
	if kErr != nil {
		return DesktopReleaseCheckView{}, kErr
	}
	if update.RequireManifestSignature() && len(pubKey) == 0 {
		return DesktopReleaseCheckView{}, errors.New("desktop manifest Ed25519 public key not configured for release build")
	}
	manifestVerified := false
	if len(pubKey) > 0 {
		sigReq, sReqErr := http.NewRequestWithContext(reqCtx, http.MethodGet, manifestURL+".sig", nil)
		if sReqErr != nil {
			return DesktopReleaseCheckView{}, sReqErr
		}
		sigReq.Header.Set("User-Agent", "fased-app")
		sigResp, sDoErr := downloadClient.Do(sigReq)
		if sDoErr != nil {
			return DesktopReleaseCheckView{}, sDoErr
		}
		sigRaw, sReadErr := io.ReadAll(io.LimitReader(sigResp.Body, update.MaxDesktopDocument+1))
		_ = sigResp.Body.Close()
		if sigResp.StatusCode != http.StatusOK {
			return DesktopReleaseCheckView{}, fmt.Errorf("unexpected desktop manifest signature status %d", sigResp.StatusCode)
		}
		if sReadErr != nil {
			return DesktopReleaseCheckView{}, sReadErr
		}
		if len(sigRaw) > update.MaxDesktopDocument {
			return DesktopReleaseCheckView{}, errors.New("desktop manifest signature exceeds size limit")
		}
		if vErr := update.VerifyDesktopManifestSignature(raw, sigRaw, pubKey); vErr != nil {
			return DesktopReleaseCheckView{}, vErr
		}
		manifestVerified = true
	}
	if manifest.Version != latestVersion || manifest.ReleaseTag != releaseTag {
		return DesktopReleaseCheckView{}, errors.New("desktop manifest version mismatch")
	}
	updateAvailable, err := compareInstalledDesktopVersion(installedVersion, manifest)
	if err != nil {
		return DesktopReleaseCheckView{}, err
	}
	assets := selectDesktopReleaseAssets(manifest, targetOS, targetArch)
	// The aggregate flag only covers macOS and Windows in legacy manifests.
	signedForPlatform := manifest.Signed && (targetOS == "darwin" || targetOS == "windows")
	if ps, ok := manifest.SigningByPlatform[targetOS]; ok {
		signedForPlatform = ps.Signed
	}
	return DesktopReleaseCheckView{
		InstalledVersion: installedVersion,
		LatestVersion:    manifest.Version,
		ReleaseTag:       manifest.ReleaseTag,
		ReleaseURL:       defaultDesktopReleaseTagURLBase + manifest.ReleaseTag,
		UpdateAvailable:  updateAvailable,
		Signed:           signedForPlatform,
		ManifestVerified: manifestVerified,
		Platform:         targetOS,
		Arch:             targetArch,
		Assets:           assets,
		CheckedAt:        checkedAt.Unix(),
	}, nil
}

func latestTagFromRedirectURL(base *url.URL, location string) (string, string, error) {
	trimmed := strings.TrimSpace(location)
	if trimmed == "" || len(trimmed) > 1024 {
		return "", "", errors.New("missing redirect location")
	}
	loc, err := url.Parse(trimmed)
	if err != nil {
		return "", "", err
	}
	resolved := base.ResolveReference(loc)
	if resolved.Scheme != base.Scheme || !strings.EqualFold(resolved.Host, base.Host) || resolved.User != nil {
		return "", "", errors.New("untrusted latest release redirect origin")
	}
	if !strings.HasPrefix(resolved.Path, desktopReleaseLatestPathPrefix) {
		return "", "", errors.New("unexpected latest release tag path")
	}
	tag := strings.TrimPrefix(resolved.Path, desktopReleaseLatestPathPrefix)
	if !strings.HasPrefix(tag, "v") {
		return "", "", errors.New("canonical vX.Y.Z release tag required")
	}
	ver := strings.TrimPrefix(tag, "v")
	if !canonicalSemverTriplet(ver) {
		return "", "", errors.New("canonical vX.Y.Z release tag required")
	}
	return tag, ver, nil
}

func canonicalSemverTriplet(raw string) bool {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		v, err := strconv.ParseUint(part, 10, 20)
		if err != nil || v >= 1000000 || strconv.FormatUint(v, 10) != part {
			return false
		}
	}
	return true
}

func allowedDesktopReleaseHost(rawHost string) bool {
	if rawHost == "" || strings.HasSuffix(rawHost, ".") || len(rawHost) > 253 {
		return false
	}
	host := strings.ToLower(rawHost)
	if net.ParseIP(host) != nil {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return host == "github.com" || host == "githubusercontent.com" || strings.HasSuffix(host, ".githubusercontent.com")
}

func validateDesktopReleaseRequestURL(u *url.URL) error {
	if u == nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Fragment != "" || u.RawFragment != "" {
		return errors.New("desktop release HTTPS URL required")
	}
	if p := u.Port(); p != "" && p != "443" {
		return errors.New("desktop release port refused")
	}
	raw := u.String()
	if raw == "" || len(raw) > desktopReleaseMaxURLBytes || strings.ContainsAny(raw, " \t\r\n") {
		return errors.New("desktop release URL refused")
	}
	if !allowedDesktopReleaseHost(u.Hostname()) {
		return errors.New("desktop release host refused")
	}
	return nil
}

func dialPublicDesktopRelease(ctx context.Context, network, address string, lookup rpcLookup, dial rpcDial) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" || network != "tcp" || !allowedDesktopReleaseHost(host) {
		return nil, errors.New("desktop release destination refused")
	}
	ips, err := lookup(ctx, "ip", host)
	if err != nil || len(ips) == 0 || len(ips) > 32 {
		return nil, errors.New("desktop release DNS unavailable")
	}
	for _, ip := range ips {
		if !news.PublicIP(ip) {
			return nil, errors.New("desktop release destination refused")
		}
	}
	targets := orderPublicRPCTargets(ips)
	for _, ip := range targets {
		if ctx.Err() != nil {
			break
		}
		attemptCtx := ctx
		var cancel context.CancelFunc
		if len(targets) > 1 {
			attemptCtx, cancel = context.WithTimeout(ctx, 2*time.Second)
		}
		conn, dialErr := dial(attemptCtx, network, net.JoinHostPort(ip.String(), port))
		if cancel != nil {
			cancel()
		}
		if dialErr == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, errors.New("desktop release connection failed")
}

type desktopReleaseTransport struct {
	transport *http.Transport
}

func newDesktopReleaseTransport() *desktopReleaseTransport {
	d := &net.Dialer{Timeout: 5 * time.Second}
	return &desktopReleaseTransport{
		transport: &http.Transport{
			Proxy:                  nil,
			DisableKeepAlives:      true,
			DisableCompression:     false,
			MaxResponseHeaderBytes: 32 << 10,
			TLSClientConfig: &tls.Config{
				MinVersion:       tls.VersionTLS12,
				CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384},
			},
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 8 * time.Second,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				return dialPublicDesktopRelease(ctx, network, address, net.DefaultResolver.LookupNetIP, d.DialContext)
			},
		},
	}
}

func (t *desktopReleaseTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r == nil || r.Method != http.MethodGet || validateDesktopReleaseRequestURL(r.URL) != nil || (r.Host != "" && !strings.EqualFold(r.Host, r.URL.Host)) || len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values("Cookie")) != 0 {
		return nil, errors.New("desktop release request refused")
	}
	return t.transport.RoundTrip(r)
}

func allowedDesktopDownloadURL(u, base *url.URL) bool {
	if u == nil || u.User != nil {
		return false
	}
	if u.Scheme == base.Scheme && strings.EqualFold(u.Host, base.Host) {
		return true
	}
	if u.Scheme != "https" {
		return false
	}
	if p := u.Port(); p != "" && p != "443" {
		return false
	}
	return allowedDesktopReleaseHost(u.Hostname())
}

func compareInstalledDesktopVersion(installedVersion string, manifest update.DesktopManifest) (bool, error) {
	avail, err := update.DesktopUpdateAvailable(installedVersion, manifest)
	if err == nil {
		return avail, nil
	}
	trimmed := strings.TrimPrefix(strings.TrimSpace(installedVersion), "v")
	if base, _, ok := strings.Cut(trimmed, "-"); ok && canonicalSemverTriplet(base) {
		return update.DesktopUpdateAvailable(base, manifest)
	}
	return false, err
}

func desktopAssetKindPriority(kind string) int {
	switch kind {
	case "desktop":
		return 0
	case "cli":
		return 1
	case "installer":
		return 2
	case "checksums":
		return 3
	default:
		return 4
	}
}

func selectDesktopReleaseAssets(manifest update.DesktopManifest, targetOS, targetArch string) []DesktopReleaseAssetView {
	out := make([]DesktopReleaseAssetView, 0, len(manifest.Assets))
	for name, asset := range manifest.Assets {
		if (asset.OS == targetOS || asset.OS == "all") && (asset.Arch == targetArch || asset.Arch == "all") {
			out = append(out, DesktopReleaseAssetView{
				Name:   name,
				Kind:   asset.Kind,
				OS:     asset.OS,
				Arch:   asset.Arch,
				URL:    asset.URL,
				SHA256: asset.SHA256,
				Bytes:  asset.Bytes,
			})
		}
	}
	slices.SortFunc(out, func(a, b DesktopReleaseAssetView) int {
		pa, pb := desktopAssetKindPriority(a.Kind), desktopAssetKindPriority(b.Kind)
		if pa != pb {
			return pa - pb
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}
