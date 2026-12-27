package core

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/update"
)

const (
	defaultDesktopReleaseTagURLBase = "https://github.com/fased-ai/fased-app/releases/tag/"
	desktopReleaseCacheTTL          = 60 * time.Second
	desktopReleaseRequestTimeout    = 12 * time.Second
)

type desktopRefresh struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

type DesktopReleaseAssetView struct {
	Name string `json:"name"`
	update.DesktopAsset
}

type DesktopReleaseCheckView struct {
	expiresAt        int64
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
	refresh      *desktopRefresh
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
	out := UpdateSummaryView{
		CanApply:         h.selfUpdate.Load().CanApply(),
		InstalledVersion: Version,
		Source:           "none",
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
	if c.refresh != nil {
		c.refresh.cancel()
		c.refresh.err = context.Canceled
		close(c.refresh.done)
		c.refresh = nil
	}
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
	if r.URL.RawQuery != "" {
		writeError(w, 400, "unexpected query parameters")
		return
	}
	if r.URL.Path == "/api/v1/updates/summary" {
		h.updateSummaryAPI(w, r)
		return
	}
	view, err := h.checkDesktopRelease(r.Context())
	if errors.Is(err, update.ErrDesktopManifestNotPublished) {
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
	c := &h.desktopRelease
	c.mu.Lock()
	for {
		if err := ctx.Err(); err != nil {
			c.mu.Unlock()
			return DesktopReleaseCheckView{}, err
		}
		now := c.clockNow()
		if c.cached != nil && !now.Before(c.cachedAt) && now.Sub(c.cachedAt) < desktopReleaseCacheTTL && (c.cached.expiresAt == 0 || now.Unix() < c.cached.expiresAt) {
			out := *c.cached
			out.Assets = slices.Clone(out.Assets)
			c.mu.Unlock()
			return out, nil
		}
		flight := c.refresh
		if flight == nil {
			break
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return DesktopReleaseCheckView{}, ctx.Err()
		case <-flight.done:
			if flight.err != nil {
				return DesktopReleaseCheckView{}, flight.err
			}
		}
		c.mu.Lock()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	flight := &desktopRefresh{done: make(chan struct{}), cancel: cancel}
	c.refresh = flight
	fetcher, rt, latest, base := c.fetcher, c.transport, c.latestURL, c.downloadBase
	c.mu.Unlock()

	var view DesktopReleaseCheckView
	var err error
	if fetcher != nil {
		view, err = fetcher(ctx)
	} else {
		view, err = fetchPublicDesktopRelease(ctx, rt, latest, base, Version, runtime.GOOS, runtime.GOARCH, c.clockNow())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refresh != flight {
		return DesktopReleaseCheckView{}, context.Canceled
	}
	c.refresh = nil
	defer close(flight.done)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		// A waiting reader can retry under its own deadline if the leader left.
		if ctx.Err() == nil {
			flight.err = err
		}
		if !errors.Is(err, context.Canceled) {
			c.lastErrAt = c.clockNow()
		}
		return DesktopReleaseCheckView{}, err
	}
	c.lastErrAt = time.Time{}
	c.cachedAt = c.clockNow()
	snapshot := view
	snapshot.Assets = slices.Clone(view.Assets)
	c.cached = &snapshot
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
		latestURL = update.DefaultLatestReleaseURL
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
	latestVersion, err := update.DesktopReleaseVersion(baseParsed, resp.Header.Get("Location"))
	if err != nil {
		return DesktopReleaseCheckView{}, err
	}
	manifest, manifestVerified, err := update.ReadDesktopManifest(reqCtx, rt, downloadBase, latestVersion)
	if err != nil {
		return DesktopReleaseCheckView{}, err
	}
	current, _, _ := strings.Cut(strings.TrimSpace(installedVersion), "-")
	updateAvailable, err := update.DesktopUpdateAvailable(current, manifest)
	if err != nil {
		return DesktopReleaseCheckView{}, err
	}
	names := manifest.AssetsFor(targetOS, targetArch)
	assets := make([]DesktopReleaseAssetView, 0, len(names))
	for _, name := range names {
		assets = append(assets, DesktopReleaseAssetView{Name: name, DesktopAsset: manifest.Assets[name]})
	}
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
		expiresAt:        manifest.ExpiresAt,
		Platform:         targetOS,
		Arch:             targetArch,
		Assets:           assets,
		CheckedAt:        checkedAt.Unix(),
	}, nil
}

func dialPublicDesktopRelease(ctx context.Context, network, address string, lookup rpcLookup, dial rpcDial) (net.Conn, error) {
	ips, err := update.ResolveDesktopRelease(ctx, network, address, lookup)
	if err != nil {
		return nil, err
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
		conn, dialErr := dial(attemptCtx, network, net.JoinHostPort(ip.String(), "443"))
		if cancel != nil {
			cancel()
		}
		if dialErr == nil {
			return conn, nil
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
	if r == nil || r.Method != http.MethodGet || update.ValidateDesktopReleaseURL(r.URL) != nil || (r.Host != "" && !strings.EqualFold(r.Host, r.URL.Host)) || len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values("Cookie")) != 0 {
		return nil, errors.New("desktop release request refused")
	}
	return t.transport.RoundTrip(r)
}
