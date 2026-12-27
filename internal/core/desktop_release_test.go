package core

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/update"
)

func sampleDesktopManifestJSONWithTag(t *testing.T, version, tag string, signed bool) []byte {
	t.Helper()
	base := "https://github.com/fased-ai/fased-app/releases/download/" + tag + "/"
	m := update.DesktopManifest{
		SchemaVersion: 1,
		IssuedAt:      time.Now().Add(-time.Minute).Unix(),
		ExpiresAt:     time.Now().Add(time.Hour).Unix(),
		Version:       version,
		ReleaseTag:    tag,
		Source:        strings.Repeat("a", 40),
		Signed:        signed,
		Assets: map[string]update.DesktopAsset{
			"fased-app-" + version + "-darwin-arm64.dmg": {
				URL:    base + "fased-app-" + version + "-darwin-arm64.dmg",
				SHA256: strings.Repeat("b", 64),
				Bytes:  42000000,
				OS:     "darwin",
				Arch:   "arm64",
				Kind:   "desktop",
			},
			"fased-cli-" + version + "-darwin-arm64.tar.gz": {
				URL:    base + "fased-cli-" + version + "-darwin-arm64.tar.gz",
				SHA256: strings.Repeat("c", 64),
				Bytes:  21000000,
				OS:     "darwin",
				Arch:   "arm64",
				Kind:   "cli",
			},
			"fased-app-" + version + "-linux-amd64.deb": {
				URL:    base + "fased-app-" + version + "-linux-amd64.deb",
				SHA256: strings.Repeat("d", 64),
				Bytes:  51000000,
				OS:     "linux",
				Arch:   "amd64",
				Kind:   "desktop",
			},
			"install.sh": {
				URL:    base + "install.sh",
				SHA256: strings.Repeat("e", 64),
				Bytes:  10779,
				OS:     "all",
				Arch:   "all",
				Kind:   "installer",
			},
			"SHA256SUMS.txt": {
				URL:    base + "SHA256SUMS.txt",
				SHA256: strings.Repeat("f", 64),
				Bytes:  1200,
				OS:     "all",
				Arch:   "all",
				Kind:   "checksums",
			},
		},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func sampleDesktopManifestJSON(t *testing.T, version string, signed bool) []byte {
	t.Helper()
	return sampleDesktopManifestJSONWithTag(t, version, "v"+version+"-desktop", signed)
}

func TestFetchPublicDesktopReleaseAndFiltering(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/fased-ai/fased-app/releases/latest":
			http.Redirect(w, r, "/fased-ai/fased-app/releases/tag/v0.1.37", http.StatusFound)
		case "/fased-ai/fased-app/releases/download/v0.1.37-desktop/desktop-release-manifest.json":
			presignedQuery := "?sp=r&sv=2018-11-09&sr=b&sig=" + strings.Repeat("a", 256) + "&jwt=" + strings.Repeat("b", 400)
			http.Redirect(w, r, "/cdn/v0.1.37-desktop/desktop-release-manifest.json"+presignedQuery, http.StatusFound)
		case "/cdn/v0.1.37-desktop/desktop-release-manifest.json":
			if !strings.Contains(r.URL.RawQuery, "jwt=") || len(r.URL.RawQuery) < 650 {
				http.Error(w, "missing presigned query", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(sampleDesktopManifestJSON(t, "0.1.37", false))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Unix(1795400000, 0)
	latestURL := srv.URL + "/fased-ai/fased-app/releases/latest"
	downloadBase := srv.URL + "/fased-ai/fased-app/releases/download/"

	view, err := fetchPublicDesktopRelease(t.Context(), srv.Client().Transport, latestURL, downloadBase, "0.1.36", "darwin", "arm64", now)
	if err != nil {
		t.Fatalf("fetchPublicDesktopRelease: %v", err)
	}
	if !view.UpdateAvailable || view.LatestVersion != "0.1.37" || view.ReleaseTag != "v0.1.37-desktop" || view.Signed {
		t.Fatalf("unexpected view: %+v", view)
	}
	if view.ReleaseURL != "https://github.com/fased-ai/fased-app/releases/tag/v0.1.37-desktop" {
		t.Fatalf("unexpected release URL: %q", view.ReleaseURL)
	}
	if len(view.Assets) != 4 {
		t.Fatalf("expected 4 darwin/arm64+all assets, got %d: %+v", len(view.Assets), view.Assets)
	}
	if view.Assets[0].Kind != "desktop" || view.Assets[1].Kind != "cli" || view.Assets[2].Kind != "installer" || view.Assets[3].Kind != "checksums" {
		t.Fatalf("unexpected asset sort order: %+v", view.Assets)
	}

	same, err := fetchPublicDesktopRelease(t.Context(), srv.Client().Transport, latestURL, downloadBase, "0.1.37", "linux", "amd64", now)
	if err != nil {
		t.Fatalf("same-version check: %v", err)
	}
	if same.UpdateAvailable {
		t.Fatalf("expected updateAvailable=false when installed equals latest: %+v", same)
	}

	devView, err := fetchPublicDesktopRelease(t.Context(), srv.Client().Transport, latestURL, downloadBase, "0.0.0-core.1", "linux", "amd64", now)
	if err != nil || !devView.UpdateAvailable {
		t.Fatalf("expected dev build to treat 0.1.37 as newer, got view=%+v err=%v", devView, err)
	}

	stampedSameDev, err := fetchPublicDesktopRelease(t.Context(), srv.Client().Transport, latestURL, downloadBase, "0.1.37-dev+2011276", "linux", "amd64", now)
	if err != nil || stampedSameDev.UpdateAvailable {
		t.Fatalf("expected 0.1.37-dev+<sha> to treat 0.1.37 as up-to-date, got view=%+v err=%v", stampedSameDev, err)
	}

	stampedOlderDev, err := fetchPublicDesktopRelease(t.Context(), srv.Client().Transport, latestURL, downloadBase, "0.1.36-dev+2011276", "linux", "amd64", now)
	if err != nil || !stampedOlderDev.UpdateAvailable {
		t.Fatalf("expected 0.1.36-dev+<sha> to treat 0.1.37 as newer, got view=%+v err=%v", stampedOlderDev, err)
	}
}

func TestFetchPublicDesktopReleaseRejectsUntrustedRedirectAndOversize(t *testing.T) {
	t.Parallel()
	untrustedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://attacker.example/evil", http.StatusFound)
	}))
	defer untrustedSrv.Close()
	if _, err := fetchPublicDesktopRelease(t.Context(), untrustedSrv.Client().Transport, untrustedSrv.URL+"/fased-ai/fased-app/releases/latest", untrustedSrv.URL+"/dl/", "0.1.36", "linux", "amd64", time.Now()); err == nil {
		t.Fatal("expected untrusted latest redirect origin to fail")
	}

	untrustedDownloadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fased-ai/fased-app/releases/latest":
			http.Redirect(w, r, "/fased-ai/fased-app/releases/tag/v0.1.37", http.StatusFound)
		default:
			http.Redirect(w, r, "https://attacker.example/manifest.json", http.StatusFound)
		}
	}))
	defer untrustedDownloadSrv.Close()
	if _, err := fetchPublicDesktopRelease(t.Context(), untrustedDownloadSrv.Client().Transport, untrustedDownloadSrv.URL+"/fased-ai/fased-app/releases/latest", untrustedDownloadSrv.URL+"/dl/", "0.1.36", "linux", "amd64", time.Now()); err == nil {
		t.Fatal("expected untrusted manifest redirect host to fail")
	}

	oversizeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fased-ai/fased-app/releases/latest":
			http.Redirect(w, r, "/fased-ai/fased-app/releases/tag/v0.1.37", http.StatusFound)
		default:
			_, _ = w.Write([]byte(strings.Repeat("a", update.MaxDesktopDocument+32)))
		}
	}))
	defer oversizeSrv.Close()
	if _, err := fetchPublicDesktopRelease(t.Context(), oversizeSrv.Client().Transport, oversizeSrv.URL+"/fased-ai/fased-app/releases/latest", oversizeSrv.URL+"/dl/", "0.1.36", "linux", "amd64", time.Now()); err == nil {
		t.Fatal("expected oversized manifest to fail")
	}
}

func TestDesktopReleaseHTTPEndpointAuthAndCache(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	token := claimFixture(t, s)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fased-ai/fased-app/releases/latest":
			calls.Add(1)
			http.Redirect(w, r, "/fased-ai/fased-app/releases/tag/v0.1.37", http.StatusFound)
		case "/dl/v0.1.37-desktop/desktop-release-manifest.json":
			_, _ = w.Write(sampleDesktopManifestJSON(t, "0.1.37", false))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Unix(1795400000, 0)
	h.desktopRelease.transport = srv.Client().Transport
	h.desktopRelease.latestURL = srv.URL + "/fased-ai/fased-app/releases/latest"
	h.desktopRelease.downloadBase = srv.URL + "/dl/"
	h.desktopRelease.now = func() time.Time { return now }

	unauth := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/updates/desktop-release", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, unauth)
	if w.Code != 401 {
		t.Fatalf("expected 401 unauthenticated, got %d", w.Code)
	}

	postReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/api/v1/updates/desktop-release", nil)
	postReq.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, postReq)
	if w.Code != 405 {
		t.Fatalf("expected 405 POST, got %d", w.Code)
	}

	queryReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/updates/desktop-release?foo=1", nil)
	queryReq.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, queryReq)
	if w.Code != 400 {
		t.Fatalf("expected 400 query param, got %d", w.Code)
	}

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/updates/desktop-release", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("request %d failed: %d %s", i, w.Code, w.Body.String())
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 60s cache to collapse second request, got %d fetches", calls.Load())
	}

	// Verify 404 when manifest is missing does not get cached and returns 404.
	h2, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	h2.desktopRelease.fetcher = func(context.Context) (DesktopReleaseCheckView, error) {
		return DesktopReleaseCheckView{}, update.ErrDesktopManifestNotPublished
	}
	req404 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/updates/desktop-release", nil)
	req404.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	h2.ServeHTTP(w, req404)
	if w.Code != 404 {
		t.Fatalf("expected 404 when manifest unpublished, got %d", w.Code)
	}
}

func TestDesktopReleaseTransportPresignedRedirectAndSSRF(t *testing.T) {
	t.Parallel()

	presignedRaw := "https://release-assets.githubusercontent.com/github-production-release-asset/1426211857/file?sp=r&sv=2018-11-09&sr=b&rscd=attachment&sig=" +
		strings.Repeat("a", 256) + "&jwt=" + strings.Repeat("b", 400)
	if len(presignedRaw) <= 750 {
		t.Fatalf("expected presigned URL >750 bytes, got %d", len(presignedRaw))
	}
	presignedURL, err := url.Parse(presignedRaw)
	if err != nil {
		t.Fatal(err)
	}
	if err := update.ValidateDesktopReleaseURL(presignedURL); err != nil {
		t.Fatalf("expected valid presigned GitHub asset redirect URL, got error: %v", err)
	}

	rejectedURLs := []string{
		"http://github.com/fased-ai/fased-app/releases/latest",
		"https://github.com:8443/fased-ai/fased-app/releases/latest",
		"https://user:pass@github.com/fased-ai/fased-app/releases/latest",
		"https://github.com/fased-ai/fased-app/releases/latest#frag",
		"https://github.com./fased-ai/fased-app/releases/latest",
		"https://127.0.0.1/fased-ai/fased-app/releases/latest",
		"https://[::1]/fased-ai/fased-app/releases/latest",
		"https://evil.example/manifest.json",
		"https://github.com.evil.example/manifest.json",
		"https://github.com.invalid/manifest.json",
		"https://release-assets.githubusercontent.com/" + strings.Repeat("a", 4096),
	}
	for _, raw := range rejectedURLs {
		u, parseErr := url.Parse(raw)
		if parseErr != nil {
			continue
		}
		if err := update.ValidateDesktopReleaseURL(u); err == nil {
			t.Fatalf("expected %q to be rejected by update.ValidateDesktopReleaseURL", raw)
		}
	}

	drt := newDesktopReleaseTransport()
	defer drt.transport.CloseIdleConnections()

	postReq := httptest.NewRequest(http.MethodPost, presignedRaw, nil)
	if _, err := drt.RoundTrip(postReq); err == nil {
		t.Fatal("expected POST request to be refused")
	}
	authReq := httptest.NewRequest(http.MethodGet, presignedRaw, nil)
	authReq.Header.Set("Authorization", "Bearer secret")
	if _, err := drt.RoundTrip(authReq); err == nil {
		t.Fatal("expected Authorization header to be refused")
	}
	cookieReq := httptest.NewRequest(http.MethodGet, presignedRaw, nil)
	cookieReq.Header.Set("Cookie", "sid=secret")
	if _, err := drt.RoundTrip(cookieReq); err == nil {
		t.Fatal("expected Cookie header to be refused")
	}

	neverDial := func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("dial should not be called for refused destination")
		return nil, nil
	}
	if _, err := dialPublicDesktopRelease(t.Context(), "tcp", "github.com:8443", nil, neverDial); err == nil {
		t.Fatal("expected non-443 port to be refused")
	}
	if _, err := dialPublicDesktopRelease(t.Context(), "tcp", "evil.example:443", nil, neverDial); err == nil {
		t.Fatal("expected untrusted host to be refused")
	}

	disallowedIPs := []string{
		"2001:2::1", "2001:2:0:ffff::1", "2001:10::1", "2001:1f::1", "2001:20::1", "2001:2f::1", "::ffff:192.0.2.10",
		"127.0.0.1",
		"10.0.0.1",
		"100.64.0.1",
		"169.254.169.254",
		"::1",
		"fd00::1",
	}
	pubIP := netip.MustParseAddr("140.82.112.4")
	for _, rawIP := range disallowedIPs {
		badIP := netip.MustParseAddr(rawIP)
		lookupMixed := func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{pubIP, badIP}, nil
		}
		if _, err := dialPublicDesktopRelease(t.Context(), "tcp", "release-assets.githubusercontent.com:443", lookupMixed, neverDial); err == nil {
			t.Fatalf("expected DNS answer containing non-public IP %s to fail", rawIP)
		}
	}

	var dialed []string
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	lookupPublic := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("185.199.108.133"), netip.MustParseAddr("2606:50c0:8000::154")}, nil
	}
	dialOK := func(_ context.Context, _ string, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		return c1, nil
	}
	conn, err := dialPublicDesktopRelease(t.Context(), "tcp", "release-assets.githubusercontent.com:443", lookupPublic, dialOK)
	if err != nil {
		t.Fatalf("expected public IPv4/IPv6 dial to succeed, got %v", err)
	}
	if conn != c1 || len(dialed) != 1 || dialed[0] != "185.199.108.133:443" {
		t.Fatalf("unexpected dial result: conn=%v dialed=%v", conn != nil, dialed)
	}
}

func TestUpdateSummaryAPIAlways200AndDetectsNewRelease(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	token := claimFixture(t, s)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Upstream release available -> 200 OK with available=true and latestVersion.
	h.desktopRelease.fetcher = func(context.Context) (DesktopReleaseCheckView, error) {
		return DesktopReleaseCheckView{
			InstalledVersion: Version,
			LatestVersion:    "9.9.9",
			UpdateAvailable:  true,
		}, nil
	}
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/updates/summary", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var sum UpdateSummaryView
	if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil {
		t.Fatal(err)
	}
	if !sum.Available || sum.LatestVersion != "9.9.9" || sum.Source != "desktop-release" {
		t.Fatalf("unexpected update summary: %+v", sum)
	}

	// 2. Upstream offline/error -> STILL 200 OK (never 502) with available=false.
	h2, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	h2.desktopRelease.fetcher = func(context.Context) (DesktopReleaseCheckView, error) {
		return DesktopReleaseCheckView{}, update.ErrDesktopManifestNotPublished
	}
	rec2 := httptest.NewRecorder()
	h2.ServeHTTP(rec2, req)
	if rec2.Code != 200 {
		t.Fatalf("expected 200 OK on offline upstream, got %d", rec2.Code)
	}
	var sum2 UpdateSummaryView
	if err := json.Unmarshal(rec2.Body.Bytes(), &sum2); err != nil {
		t.Fatal(err)
	}
	if sum2.Available || sum2.Source != "none" {
		t.Fatalf("expected available=false on offline upstream, got %+v", sum2)
	}
}

func TestFetchPublicDesktopReleaseVerifiesDetachedSignatureWhenConfigured(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	prevKey := update.ManifestPubKeyHex
	update.ManifestPubKeyHex = hex.EncodeToString(pub)
	t.Cleanup(func() { update.ManifestPubKeyHex = prevKey })

	// The legacy aggregate flag covers macOS and Windows, not Linux installers.
	manifestBytes := sampleDesktopManifestJSON(t, "0.7.0", true)
	goodSig := []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, manifestBytes)) + "\n")

	var serveMissingSig atomic.Bool
	var serveBadSig atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fased-ai/fased-app/releases/latest":
			http.Redirect(w, r, "/fased-ai/fased-app/releases/tag/v0.7.0", http.StatusFound)
		case "/fased-ai/fased-app/releases/download/v0.7.0-desktop/desktop-release-manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(manifestBytes)
		case "/fased-ai/fased-app/releases/download/v0.7.0-desktop/desktop-release-manifest.json.sig":
			if serveMissingSig.Load() {
				http.NotFound(w, r)
				return
			}
			if serveBadSig.Load() {
				_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)) + "\n"))
				return
			}
			_, _ = w.Write(goodSig)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Unix(1795400000, 0)
	latestURL := srv.URL + "/fased-ai/fased-app/releases/latest"
	downloadBase := srv.URL + "/fased-ai/fased-app/releases/download/"

	view, err := fetchPublicDesktopRelease(t.Context(), srv.Client().Transport, latestURL, downloadBase, "0.6.0", "linux", "amd64", now)
	if err != nil || !view.UpdateAvailable || view.LatestVersion != "0.7.0" {
		t.Fatalf("expected valid signed manifest to pass, view=%+v err=%v", view, err)
	}

	if !view.ManifestVerified || view.Signed {
		t.Fatalf("expected verified manifest without Linux signing evidence: %+v", view)
	}

	serveBadSig.Store(true)
	if _, err := fetchPublicDesktopRelease(t.Context(), srv.Client().Transport, latestURL, downloadBase, "0.6.0", "linux", "amd64", now); err == nil {
		t.Fatal("expected invalid .sig signature to fail closed")
	}
	serveBadSig.Store(false)

	serveMissingSig.Store(true)
	if _, err := fetchPublicDesktopRelease(t.Context(), srv.Client().Transport, latestURL, downloadBase, "0.6.0", "linux", "amd64", now); err == nil {
		t.Fatal("expected missing .sig signature to fail closed")
	}
}

func TestFetchPublicDesktopReleaseRequiresPubKeyInReleaseBuild(t *testing.T) {
	origRel := onchain.FasedReleaseBuild
	origKey := update.ManifestPubKeyHex
	onchain.FasedReleaseBuild = "true"
	update.ManifestPubKeyHex = ""
	t.Cleanup(func() {
		onchain.FasedReleaseBuild = origRel
		update.ManifestPubKeyHex = origKey
	})

	manifestBytes := sampleDesktopManifestJSON(t, "0.7.0", false)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fased-ai/fased-app/releases/latest":
			http.Redirect(w, r, "/fased-ai/fased-app/releases/tag/v0.7.0", http.StatusFound)
		case "/fased-ai/fased-app/releases/download/v0.7.0-desktop/desktop-release-manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(manifestBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_, err := fetchPublicDesktopRelease(t.Context(), srv.Client().Transport, srv.URL+"/fased-ai/fased-app/releases/latest", srv.URL+"/fased-ai/fased-app/releases/download/", "0.6.0", "linux", "amd64", time.Unix(1795400000, 0))
	if err == nil || !strings.Contains(err.Error(), "public key not configured") {
		t.Fatalf("expected missing release pubkey to fail closed, got err=%v", err)
	}
}

func TestFetchPublicDesktopReleaseCanonicalSingleTag(t *testing.T) {
	t.Parallel()
	manifestBytes := sampleDesktopManifestJSONWithTag(t, "0.8.0", "v0.8.0", false)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fased-ai/fased-app/releases/latest":
			http.Redirect(w, r, "/fased-ai/fased-app/releases/tag/v0.8.0", http.StatusFound)
		case "/fased-ai/fased-app/releases/download/v0.8.0/desktop-release-manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(manifestBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	view, err := fetchPublicDesktopRelease(t.Context(), srv.Client().Transport, srv.URL+"/fased-ai/fased-app/releases/latest", srv.URL+"/fased-ai/fased-app/releases/download/", "0.7.0", "linux", "amd64", time.Unix(1795400000, 0))
	if err != nil {
		t.Fatalf("fetchPublicDesktopRelease canonical tag: %v", err)
	}
	if !view.UpdateAvailable || view.LatestVersion != "0.8.0" || view.ReleaseTag != "v0.8.0" {
		t.Fatalf("unexpected canonical view: %+v", view)
	}
	if view.ReleaseURL != "https://github.com/fased-ai/fased-app/releases/tag/v0.8.0" {
		t.Fatalf("unexpected canonical releaseURL: %q", view.ReleaseURL)
	}
}

func TestF7DesktopInvalidation(t *testing.T) {
	h := &HTTPHandler{}
	var calls atomic.Int32
	started, finish := make(chan struct{}), make(chan struct{})
	h.desktopRelease.fetcher = func(context.Context) (DesktopReleaseCheckView, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-finish
			return DesktopReleaseCheckView{LatestVersion: "old"}, nil
		}
		return DesktopReleaseCheckView{LatestVersion: "new", Assets: []DesktopReleaseAssetView{}}, nil
	}
	done := make(chan error, 1)
	go func() { _, err := h.checkDesktopRelease(t.Context()); done <- err }()
	<-started
	h.desktopRelease.invalidate()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	fresh, err := h.checkDesktopRelease(ctx)
	close(finish)
	if err != nil || fresh.LatestVersion != "new" {
		t.Error("replacement blocked", err)
	}
	if <-done == nil {
		t.Error("invalidated refresh returned stale result")
	}
	got, err := h.checkDesktopRelease(t.Context())
	if err != nil || got.LatestVersion != "new" || calls.Load() != 2 {
		t.Error("old refresh replaced current cache", got.LatestVersion, err)
	}
}

func TestF7DesktopRefreshWaiter(t *testing.T) {
	h := &HTTPHandler{}
	var calls atomic.Int32
	started, finish := make(chan struct{}), make(chan struct{})
	h.desktopRelease.fetcher = func(ctx context.Context) (DesktopReleaseCheckView, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-finish
		}
		return DesktopReleaseCheckView{Assets: []DesktopReleaseAssetView{}}, nil
	}
	done := make(chan error, 1)
	go func() { _, err := h.checkDesktopRelease(t.Context()); done <- err }()
	<-started
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	_, err := h.checkDesktopRelease(ctx)
	close(finish)
	if err != context.DeadlineExceeded || calls.Load() != 1 {
		t.Error("waiting reader started another refresh or ignored timeout", err, calls.Load())
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got, err := h.checkDesktopRelease(t.Context())
	if err != nil || got.Assets == nil {
		t.Error("cached empty assets must encode as []", err)
	}
}

func TestF7CanceledDesktopRead(t *testing.T) {
	h := &HTTPHandler{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.desktopRelease.fetcher = func(context.Context) (DesktopReleaseCheckView, error) {
		cancel()
		return DesktopReleaseCheckView{LatestVersion: "canceled"}, nil
	}
	if _, err := h.checkDesktopRelease(ctx); err != context.Canceled || h.desktopRelease.cached != nil {
		t.Fatal("canceled response published", err)
	}
}

func TestF7DesktopConcurrentReaders(t *testing.T) {
	h := &HTTPHandler{}
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	h.desktopRelease.fetcher = func(context.Context) (DesktopReleaseCheckView, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return DesktopReleaseCheckView{Assets: []DesktopReleaseAssetView{{Name: "original"}}}, nil
	}
	results := make(chan error, 12)
	for range cap(results) {
		go func() {
			view, err := h.checkDesktopRelease(t.Context())
			if err == nil {
				view.Assets[0].Name = "caller copy"
			}
			results <- err
		}()
	}
	<-started
	close(release)
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	got, err := h.checkDesktopRelease(t.Context())
	if err != nil || calls.Load() != 1 || got.Assets[0].Name != "original" {
		t.Fatal("concurrent refresh duplicated work or shared mutable assets", calls.Load(), err)
	}
}

func TestF7DesktopWrongPlatform(t *testing.T) {
	var m update.DesktopManifest
	if err := json.Unmarshal(sampleDesktopManifestJSON(t, "0.8.0", true), &m); err != nil {
		t.Fatal(err)
	}
	for _, target := range []update.Target{{OS: "windows", Arch: "amd64"}, {OS: "linux", Arch: "arm64"}} {
		names := m.AssetsFor(target.OS, target.Arch)
		if len(names) != 2 || names[0] != "install.sh" || names[1] != "SHA256SUMS.txt" {
			t.Fatalf("wrong-platform assets %v for %v", names, target)
		}
	}
}

func TestDesktopReleaseCacheStopsAtSignedExpiry(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h := new(HTTPHandler)
	h.desktopRelease.now = func() time.Time { return now }
	calls := 0
	h.desktopRelease.fetcher = func(context.Context) (DesktopReleaseCheckView, error) {
		calls++
		return DesktopReleaseCheckView{expiresAt: now.Unix() + 2, LatestVersion: "0.7.7"}, nil
	}
	for _, tick := range []int64{0, 1, 2} {
		now = time.Unix(1_800_000_000+tick, 0)
		if _, err := h.checkDesktopRelease(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatal("expired manifest remained cached", calls)
	}
}
