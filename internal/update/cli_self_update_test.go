package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func buildTestTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		hdr := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestSprint6CSelfUpdateCLIEd25519TarGzAndWindowsZip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	tarPayload := buildTestTarGz(t, map[string][]byte{
		"fased-app-linux-amd64/fased-app":    []byte("new-linux-app-v0.6.0"),
		"fased-app-linux-amd64/fased-signer": []byte("new-linux-signer-v0.6.0"),
	})
	zipPayload := buildTestZip(t, map[string][]byte{
		"fased-app-windows-amd64/fased-app.exe":    []byte("new-win-app-v0.6.0"),
		"fased-app-windows-amd64/fased-signer.exe": []byte("new-win-signer-v0.6.0"),
	})
	tarAsset := "fased-cli-0.6.0-linux-amd64.tar.gz"
	zipAsset := "fased-cli-0.6.0-windows-amd64.zip"
	sums := []byte(fmt.Sprintf("%s  %s\n%s  %s\n", shaHex(tarPayload), tarAsset, shaHex(zipPayload), zipAsset))
	tag := "v0.6.0-desktop"
	baseURL := desktopReleaseDownloadBase + tag + "/"
	manifest := DesktopManifest{
		SchemaVersion: 1,
		IssuedAt:      time.Now().Add(-time.Minute).Unix(),
		ExpiresAt:     time.Now().Add(time.Hour).Unix(),
		Version:       "0.6.0",
		ReleaseTag:    tag,
		Source:        strings.Repeat("a", 40),
		Signed:        true,
		Assets: map[string]DesktopAsset{
			tarAsset: {
				URL: baseURL + tarAsset, SHA256: shaHex(tarPayload), Bytes: int64(len(tarPayload)), OS: "linux", Arch: "amd64", Kind: "cli",
			},
			zipAsset: {
				URL: baseURL + zipAsset, SHA256: shaHex(zipPayload), Bytes: int64(len(zipPayload)), OS: "windows", Arch: "amd64", Kind: "cli",
			},
			"SHA256SUMS.txt": {
				URL: baseURL + "SHA256SUMS.txt", SHA256: shaHex(sums), Bytes: int64(len(sums)), OS: "all", Arch: "all", Kind: "checksums",
			},
		},
	}
	rawManifest, _ := json.Marshal(manifest)
	sigB64 := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, rawManifest))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/desktop-release-manifest.json":
			_, _ = w.Write(rawManifest)
		case "/desktop-release-manifest.json.sig":
			_, _ = w.Write([]byte(sigB64))
		case "/SHA256SUMS.txt":
			_, _ = w.Write(sums)
		case "/" + tarAsset:
			_, _ = w.Write(tarPayload)
		case "/" + zipAsset:
			_, _ = w.Write(zipPayload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1. Linux tar.gz self-update with valid Ed25519 signature swaps both fased-app and fased-signer
	// and preserves existing file mode (e.g. 0700).
	linuxDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(linuxDir, "fased-app"), []byte("old-app"), 0o700)
	res, err := SelfUpdateCLI(ctx, CLISelfUpdateOptions{
		CurrentVersion:   "0.5.1",
		TargetDir:        linuxDir,
		GOOS:             "linux",
		GOARCH:           "amd64",
		ManifestURL:      srv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:   pub,
		HTTPClient:       srv.Client(),
		AllowCustomHosts: true,
	})
	if err != nil {
		t.Fatalf("SelfUpdateCLI(linux): %v", err)
	}
	if !res.Applied || !res.SignatureOK || res.LatestVersion != "0.6.0" || len(res.UpdatedBinaries) != 2 {
		t.Fatalf("unexpected linux self-update result: %+v", res)
	}
	if st, statErr := os.Stat(filepath.Join(linuxDir, "fased-app")); statErr != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("expected preserved 0700 mode on existing fased-app, got %v (err=%v)", st, statErr)
	}
	gotApp, _ := os.ReadFile(filepath.Join(linuxDir, "fased-app"))
	gotSig, _ := os.ReadFile(filepath.Join(linuxDir, "fased-signer"))
	if string(gotApp) != "new-linux-app-v0.6.0" || string(gotSig) != "new-linux-signer-v0.6.0" {
		t.Fatalf("unexpected swapped binaries: app=%q signer=%q", gotApp, gotSig)
	}

	// 2. Windows zip self-update swaps fased-app.exe and fased-signer.exe via .old rename pattern.
	winDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(winDir, "fased-app.exe"), []byte("old-win-app"), 0o755)
	winRes, err := SelfUpdateCLI(ctx, CLISelfUpdateOptions{
		CurrentVersion:   "0.5.1",
		TargetDir:        winDir,
		GOOS:             "windows",
		GOARCH:           "amd64",
		ManifestURL:      srv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:   pub,
		HTTPClient:       srv.Client(),
		AllowCustomHosts: true,
	})
	if err != nil || !winRes.Applied || len(winRes.UpdatedBinaries) != 2 {
		t.Fatalf("SelfUpdateCLI(windows): res=%+v err=%v", winRes, err)
	}
	gotWinApp, _ := os.ReadFile(filepath.Join(winDir, "fased-app.exe"))
	if string(gotWinApp) != "new-win-app-v0.6.0" {
		t.Fatalf("unexpected swapped windows binary: %q", gotWinApp)
	}

	// 3. Wrong Ed25519 key MUST fail closed!
	wrongPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := SelfUpdateCLI(ctx, CLISelfUpdateOptions{
		CurrentVersion:   "0.5.1",
		TargetDir:        t.TempDir(),
		GOOS:             "linux",
		GOARCH:           "amd64",
		ManifestURL:      srv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:   wrongPub,
		HTTPClient:       srv.Client(),
		AllowCustomHosts: true,
	}); err == nil || !strings.Contains(err.Error(), "Ed25519 signature verification failed") {
		t.Fatalf("expected Ed25519 signature rejection, got %v", err)
	}

	// 4. Path traversal archive MUST fail closed without staging anything!
	evilTar := buildTestTarGz(t, map[string][]byte{"../../evil/fased-app": []byte("pwn")})
	evilPath := filepath.Join(t.TempDir(), "evil.tar.gz")
	if err := os.WriteFile(evilPath, evilTar, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := streamExtractBinariesFromTarGz(evilPath, t.TempDir(), map[string]bool{"fased-app": true}); err == nil || !strings.Contains(err.Error(), "path traversal") {
		t.Fatalf("expected tar-slip rejection, got %v", err)
	}

	// 5. Dev prerelease currentVersion (e.g. 0.0.0-core.1) cleanly evaluates updateAvailable.
	devCheck, err := SelfUpdateCLI(ctx, CLISelfUpdateOptions{
		CurrentVersion:   "0.0.0-core.1",
		GOOS:             "linux",
		GOARCH:           "amd64",
		ManifestURL:      srv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:   pub,
		CheckOnly:        true,
		HTTPClient:       srv.Client(),
		AllowCustomHosts: true,
	})
	if err != nil || !devCheck.UpdateAvailable || devCheck.Applied || devCheck.LatestVersion != "0.6.0" {
		t.Fatalf("dev check failed: res=%+v err=%v", devCheck, err)
	}
}

func TestSprint6CSelfUpdateRedirectGuardAndLatestResolution(t *testing.T) {
	t.Parallel()
	for _, good := range []string{
		"https://github.com/fased-ai/fased-app/releases/latest",
		"https://github.com/fased-ai/fased-app/releases/download/v0.5.1-desktop/desktop-release-manifest.json",
		"https://objects.githubusercontent.com/github-production-release-asset/abc",
		"https://release-assets.githubusercontent.com/github-production-release-asset/xyz?jwt=123",
	} {
		if !trustedGitHubReleaseURL(good) {
			t.Fatalf("expected trusted GitHub release URL: %s", good)
		}
	}
	for _, bad := range []string{
		"http://github.com/fased-ai/fased-app/releases/latest",
		"https://github.com/other-org/fased-app/releases/latest",
		"https://evil.example/desktop-release-manifest.json",
		"https://user:pass@github.com/fased-ai/fased-app/releases/latest",
		"https://release-assets.githubusercontent.com:8443/asset",
	} {
		if trustedGitHubReleaseURL(bad) {
			t.Fatalf("expected untrusted URL rejection: %s", bad)
		}
	}

	// Verify resolveLatestDesktopManifestURL maps /releases/latest -> canonical vX.Y.Z manifest URL.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest" {
			http.Redirect(w, r, "https://github.com/fased-ai/fased-app/releases/tag/v0.5.1", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	gotURL, err := resolveLatestDesktopManifestURL(context.Background(), srv.Client(), srv.URL+"/latest")
	wantURL := desktopReleaseDownloadBase + "v0.5.1/desktop-release-manifest.json"
	if err != nil || gotURL != wantURL {
		t.Fatalf("resolveLatestDesktopManifestURL() = (%q, %v), want (%q, nil)", gotURL, err, wantURL)
	}

	// Verify default redirect policy rejects untrusted hosts.
	defaultCli := defaultCLISelfUpdateClient(false)
	badReq, _ := http.NewRequest(http.MethodGet, "https://evil.example/payload", nil)
	if err := defaultCli.CheckRedirect(badReq, []*http.Request{badReq}); err == nil {
		t.Fatal("expected CheckRedirect to reject untrusted redirect target")
	}
}

func TestSelfUpdateFailClosedSignatureAndAutomaticRollback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	tarPayload := buildTestTarGz(t, map[string][]byte{
		"fased-app-linux-amd64/fased-app":    []byte("new-broken-app-v0.6.1"),
		"fased-app-linux-amd64/fased-signer": []byte("new-broken-signer-v0.6.1"),
	})
	tarAsset := "fased-app-linux-amd64.tar.gz"
	sums := []byte(fmt.Sprintf("%s  %s\n", shaHex(tarPayload), tarAsset))
	tag := "v0.6.1-desktop"
	baseURL := desktopReleaseDownloadBase + tag + "/"
	manifest := DesktopManifest{
		SchemaVersion: 1,
		IssuedAt:      time.Now().Add(-time.Minute).Unix(),
		ExpiresAt:     time.Now().Add(time.Hour).Unix(),
		Version:       "0.6.1",
		ReleaseTag:    tag,
		Source:        strings.Repeat("b", 40),
		Signed:        true,
		Assets: map[string]DesktopAsset{
			tarAsset: {
				URL: baseURL + tarAsset, SHA256: shaHex(tarPayload), Bytes: int64(len(tarPayload)), OS: "linux", Arch: "amd64", Kind: "cli",
			},
			"SHA256SUMS.txt": {
				URL: baseURL + "SHA256SUMS.txt", SHA256: shaHex(sums), Bytes: int64(len(sums)), OS: "all", Arch: "all", Kind: "checksums",
			},
		},
	}
	rawManifest, _ := json.Marshal(manifest)
	sigB64 := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, rawManifest))

	// 1. Fail-closed on 404 .sig when ManifestPubKey is configured.
	noSigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/desktop-release-manifest.json":
			_, _ = w.Write(rawManifest)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer noSigSrv.Close()

	if _, err := SelfUpdateCLI(ctx, CLISelfUpdateOptions{
		CurrentVersion:   "0.6.0",
		GOOS:             "linux",
		GOARCH:           "amd64",
		ManifestURL:      noSigSrv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:   pub,
		CheckOnly:        true,
		HTTPClient:       noSigSrv.Client(),
		AllowCustomHosts: true,
	}); err == nil || !strings.Contains(err.Error(), "fetch manifest signature") {
		t.Fatalf("expected fail-closed missing signature error, got %v", err)
	}

	// 2. Rollback on VerifyNew and AfterSwap failures restores exact prior binaries + removes newly added binary.
	signedSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/desktop-release-manifest.json":
			_, _ = w.Write(rawManifest)
		case "/desktop-release-manifest.json.sig":
			_, _ = w.Write([]byte(sigB64))
		case "/SHA256SUMS.txt":
			_, _ = w.Write(sums)
		case "/" + tarAsset:
			_, _ = w.Write(tarPayload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer signedSrv.Close()

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: signedSrv.Certificate().Raw})

	targetDir := t.TempDir()
	priorApp := []byte("old-healthy-app-v0.6.0")
	appPath := filepath.Join(targetDir, "fased-app")
	if err := os.WriteFile(appPath, priorApp, 0o755); err != nil {
		t.Fatal(err)
	}

	var rollbackRunning bool
	rollbackCalled := false
	res, err := SelfUpdateCLI(ctx, CLISelfUpdateOptions{
		CurrentVersion:      "0.6.0",
		TargetDir:           targetDir,
		GOOS:                "linux",
		GOARCH:              "amd64",
		ManifestURL:         signedSrv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:      pub,
		AllowLoopbackMirror: true,
		CACertPEM:           caPEM,
		BeforeSwap: func(context.Context) (bool, error) {
			return true, nil
		},
		VerifyNew: func(context.Context, string) error {
			return errors.New("binary exited 2 on version check")
		},
		AfterRollback: func(_ context.Context, wasRunning bool) error {
			rollbackCalled = true
			rollbackRunning = wasRunning
			return nil
		},
	})
	if err == nil || !res.RolledBack || res.Applied || !rollbackCalled || !rollbackRunning {
		t.Fatalf("expected VerifyNew rollback, res=%+v err=%v called=%v running=%v", res, err, rollbackCalled, rollbackRunning)
	}
	gotApp, _ := os.ReadFile(appPath)
	if !bytes.Equal(gotApp, priorApp) {
		t.Fatalf("prior app binary not restored: got=%q want=%q", gotApp, priorApp)
	}
	if _, statErr := os.Stat(filepath.Join(targetDir, "fased-signer")); !os.IsNotExist(statErr) {
		t.Fatalf("newly added binary without predecessor should be removed on rollback: %v", statErr)
	}

	// AfterSwap failure also rolls back cleanly.
	afterRollbackCalled := false
	failureOpts := CLISelfUpdateOptions{
		CurrentVersion:      "0.6.0",
		TargetDir:           targetDir,
		GOOS:                "linux",
		GOARCH:              "amd64",
		ManifestURL:         signedSrv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:      pub,
		AllowLoopbackMirror: true,
		CACertPEM:           caPEM,
		VerifyNew:           func(context.Context, string) error { return nil },
		AfterSwap: func(context.Context, bool, string, map[string]string) error {
			return errors.New("health check timed out")
		},
		AfterRollback: func(context.Context, bool) error {
			afterRollbackCalled = true
			return nil
		},
	}
	res2, err2 := SelfUpdateCLI(ctx, failureOpts)
	if err2 == nil || !res2.RolledBack || !afterRollbackCalled || !strings.Contains(res2.RollbackReason, "health check timed out") {
		t.Fatalf("expected AfterSwap rollback, res=%+v err=%v", res2, err2)
	}
	gotApp2, _ := os.ReadFile(appPath)
	if !bytes.Equal(gotApp2, priorApp) {
		t.Fatalf("prior app binary not restored after AfterSwap failure: %q", gotApp2)
	}

	failureOpts.AfterRollback = func(context.Context, bool) error { return errors.New("restored signer failed") }
	res3, err3 := SelfUpdateCLI(ctx, failureOpts)
	if err3 == nil || !strings.Contains(err3.Error(), "restored signer failed") || res3.RolledBack || res3.Applied {
		t.Fatalf("failed recovery reported as successful: %+v %v", res3, err3)
	}

	t.Run("recheck staged set after shutdown", func(t *testing.T) {
		opts := failureOpts
		opts.TargetDir, opts.DataDir = t.TempDir(), t.TempDir()
		app := filepath.Join(opts.TargetDir, "fased-app")
		for _, path := range []string{app, app + ".prev"} {
			if err := os.WriteFile(path, priorApp, 0700); err != nil {
				t.Fatal(err)
			}
		}
		var staged string
		opts.VerifyStaged = func(_ context.Context, path string) error {
			if filepath.Base(path) == "fased-signer.new" {
				staged = path
			}
			return nil
		}
		opts.BeforeSwap = func(context.Context) (bool, error) {
			return true, os.Truncate(staged, 1)
		}
		var resumed bool
		opts.AfterRollback = func(_ context.Context, running bool) error {
			resumed = running
			return nil
		}
		opts.VerifyNew, opts.AfterSwap = nil, nil
		result, err := SelfUpdateCLI(ctx, opts)
		if err == nil || !strings.Contains(err.Error(), "staged") || result.Applied || !resumed {
			t.Fatalf("changed staging must resume the original service: %+v %v", result, err)
		}
		for _, path := range []string{app, app + ".prev"} {
			if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, priorApp) {
				t.Fatalf("changed prior generation %s: %v", path, err)
			}
		}
	})

	// AllowLoopbackMirror rejects non-loopback hosts and mismatched CA certs.
	if _, badHostErr := SelfUpdateCLI(ctx, CLISelfUpdateOptions{
		CurrentVersion:      "0.6.0",
		GOOS:                "linux",
		GOARCH:              "amd64",
		ManifestURL:         "https://github.com/fased-ai/fased-app/releases/download/v0.6.1-desktop/desktop-release-manifest.json",
		ManifestPubKey:      pub,
		AllowLoopbackMirror: true,
		CACertPEM:           caPEM,
		CheckOnly:           true,
	}); badHostErr == nil || !strings.Contains(badHostErr.Error(), "refusing non-loopback") {
		t.Fatalf("expected non-loopback rejection, got %v", badHostErr)
	}
	if _, badCAErr := SelfUpdateCLI(ctx, CLISelfUpdateOptions{
		CurrentVersion:      "0.6.0",
		GOOS:                "linux",
		GOARCH:              "amd64",
		ManifestURL:         signedSrv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:      pub,
		AllowLoopbackMirror: true,
		CACertPEM:           []byte("not-a-cert"),
		CheckOnly:           true,
	}); badCAErr == nil {
		t.Fatal("expected invalid CACertPEM rejection")
	}
}

func TestStreamExtractZipTraversalAndAtomicPrevCopy(t *testing.T) {
	t.Parallel()
	stageDir := t.TempDir()
	evilZip := buildTestZip(t, map[string][]byte{"../evil/fased-app.exe": []byte("pwn")})
	evilZipPath := filepath.Join(t.TempDir(), "evil.zip")
	if err := os.WriteFile(evilZipPath, evilZip, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := streamExtractBinariesFromZip(evilZipPath, stageDir, map[string]bool{"fased-app.exe": true}); err == nil || !strings.Contains(err.Error(), "path traversal") {
		t.Fatalf("expected zip-slip rejection, got %v", err)
	}
	entries, _ := os.ReadDir(stageDir)
	if len(entries) != 0 {
		t.Fatalf("expected clean stageDir after failed zip extraction, got %v", entries)
	}

	binDir := t.TempDir()
	orig := filepath.Join(binDir, "fased-app")
	prev := orig + ".prev"
	payload := bytes.Repeat([]byte("FASED"), 10000)
	if err := os.WriteFile(orig, payload, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := copyExecutableFileSynced(orig, prev); err != nil {
		t.Fatalf("copyExecutableFileSynced: %v", err)
	}
	if err := os.WriteFile(orig, []byte("new-broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := restoreBackedUpBinary(prev, orig, false); err != nil {
		t.Fatalf("restoreBackedUpBinary: %v", err)
	}
	got, err := os.ReadFile(orig)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("restored binary mismatch: err=%v len=%d want=%d", err, len(got), len(payload))
	}
}

func TestResolveLatestDesktopManifestURLCanonicalAndLegacyFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fased-ai/fased-app/releases/latest":
			http.Redirect(w, r, "/fased-ai/fased-app/releases/tag/v0.9.0", http.StatusFound)
		case "/fased-ai/fased-app/releases/download/v0.9.0/desktop-release-manifest.json":
			http.NotFound(w, r)
		case "/fased-ai/fased-app/releases/download/v0.9.0-desktop/desktop-release-manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"schemaVersion":1,"version":"0.9.0","releaseTag":"v0.9.0-desktop","source":%q,"signed":false,"assets":{"fased-app-linux-amd64.tar.gz":{"url":"https://github.com/fased-ai/fased-app/releases/download/v0.9.0-desktop/fased-app-linux-amd64.tar.gz","sha256":%q,"bytes":1234,"os":"linux","arch":"amd64","kind":"cli"}}}`,
				strings.Repeat("a", 40), strings.Repeat("b", 64))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	resolved, err := resolveLatestDesktopManifestURL(ctx, srv.Client(), srv.URL+"/fased-ai/fased-app/releases/latest")
	if err != nil {
		t.Fatalf("resolveLatestDesktopManifestURL: %v", err)
	}
	wantCanonical := desktopReleaseDownloadBase + "v0.9.0/desktop-release-manifest.json"
	if resolved != wantCanonical {
		t.Fatalf("got %q, want canonical %q", resolved, wantCanonical)
	}

	// Verify SelfUpdateCLI legacy fallback path converts 404 vX.Y.Z URL -> vX.Y.Z-desktop and parses manifest cleanly.
	canonicalURL := srv.URL + "/fased-ai/fased-app/releases/download/v0.9.0/desktop-release-manifest.json"
	_, st, firstErr := safeDownloadBytes(ctx, srv.Client(), canonicalURL, MaxDesktopDocument, true, false)
	if firstErr == nil || st != http.StatusNotFound {
		t.Fatalf("expected 404 on canonical probe, got status=%d err=%v", st, firstErr)
	}
	legacyURL := strings.TrimSuffix(canonicalURL, "/desktop-release-manifest.json") + "-desktop/desktop-release-manifest.json"
	raw, _, legErr := safeDownloadBytes(ctx, srv.Client(), legacyURL, MaxDesktopDocument, true, false)
	if legErr != nil {
		t.Fatalf("legacy fallback fetch failed: %v", legErr)
	}
	m, pErr := ParseDesktopManifest(raw)
	if pErr != nil || m.ReleaseTag != "v0.9.0-desktop" || m.Version != "0.9.0" {
		t.Fatalf("ParseDesktopManifest failed on legacy fallback: m=%+v err=%v", m, pErr)
	}
}

func TestOnlineUpdateRequiresPinBeforeDownload(t *testing.T) {
	old := ManifestPubKeyHex
	ManifestPubKeyHex = ""
	defer func() { ManifestPubKeyHex = old }()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("contacted mirror without a trusted publisher")
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	_, err := SelfUpdateCLI(t.Context(), CLISelfUpdateOptions{
		CurrentVersion: "0.7.7", ManifestURL: srv.URL + "/desktop-release-manifest.json",
		HTTPClient: srv.Client(), AllowCustomHosts: true, TargetDir: t.TempDir(),
	})
	if err == nil || !strings.Contains(err.Error(), "manifest public key") {
		t.Fatalf("publisher guard: %v", err)
	}
}
