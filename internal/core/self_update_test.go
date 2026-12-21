package core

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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/update"
	"github.com/fased-ai/fased-app/internal/wenmining"
)

func buildSelfUpdateTestArchive(t *testing.T, assetName string, files map[string][]byte) []byte {
	t.Helper()
	if strings.HasSuffix(assetName, ".zip") {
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

func sha256HexBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func startSignedReleaseMirror(t *testing.T, newVersion string, appPayload []byte) (*httptest.Server, ed25519.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	binName := "fased-app"
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		binName = "fased-app.exe"
		ext = ".zip"
	}
	assetName := fmt.Sprintf("fased-app-%s-%s%s", runtime.GOOS, runtime.GOARCH, ext)
	archive := buildSelfUpdateTestArchive(t, assetName, map[string][]byte{
		"fased-app/" + binName: appPayload,
	})
	sums := []byte(fmt.Sprintf("%s  %s\n", sha256HexBytes(archive), assetName))
	tag := "v" + newVersion
	baseURL := "https://github.com/fased-ai/fased-app/releases/download/" + tag + "/"

	manifest := update.DesktopManifest{
		SchemaVersion: 1,
		Version:       newVersion,
		ReleaseTag:    tag,
		Source:        strings.Repeat("b", 40),
		Signed:        true,
		Assets: map[string]update.DesktopAsset{
			assetName: {
				URL: baseURL + assetName, SHA256: sha256HexBytes(archive), Bytes: int64(len(archive)), OS: runtime.GOOS, Arch: runtime.GOARCH, Kind: "cli",
			},
			"SHA256SUMS.txt": {
				URL: baseURL + "SHA256SUMS.txt", SHA256: sha256HexBytes(sums), Bytes: int64(len(sums)), OS: "all", Arch: "all", Kind: "checksums",
			},
		},
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	sigB64 := []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, rawManifest)))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/desktop-release-manifest.json":
			_, _ = w.Write(rawManifest)
		case "/desktop-release-manifest.json.sig":
			_, _ = w.Write(sigB64)
		case "/SHA256SUMS.txt":
			_, _ = w.Write(sums)
		case "/" + assetName:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	return srv, pub
}

func doSelfUpdateHTTPRequest(t *testing.T, h http.Handler, method, path, origin, token, csrf, body string) *httptest.ResponseRecorder {
	t.Helper()
	var bodyReader *bytes.Reader
	if body != "" {
		bodyReader = bytes.NewReader([]byte(body))
	} else {
		bodyReader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:7331"+path, bodyReader)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestSelfUpdateHTTPAuthCSRFValidationAndEligibility(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	token := claimFixture(t, s)
	csrf := s.CSRFToken(token)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Unauthenticated request refused.
	if w := doSelfUpdateHTTPRequest(t, h, http.MethodGet, "/api/v1/updates/apply", "", "", "", ""); w.Code != 401 {
		t.Fatalf("expected 401 unauth GET, got %d", w.Code)
	}

	// Unconfigured controller fails closed with canApply=false and POST 409.
	w := doSelfUpdateHTTPRequest(t, h, http.MethodGet, "/api/v1/updates/apply", "", token, "", "")
	if w.Code != 200 {
		t.Fatalf("expected 200 GET status, got %d: %s", w.Code, w.Body.String())
	}
	var st SelfUpdateStatusView
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.CanApply || st.AutoUpdateActive {
		t.Fatalf("expected unconfigured self-update ineligible, got %+v", st)
	}

	// Query params, unsupported methods, missing CSRF, and unknown JSON fields are rejected.
	if w := doSelfUpdateHTTPRequest(t, h, http.MethodGet, "/api/v1/updates/apply?x=1", "", token, "", ""); w.Code != 400 {
		t.Fatalf("expected 400 query param, got %d", w.Code)
	}
	if w := doSelfUpdateHTTPRequest(t, h, http.MethodDelete, "/api/v1/updates/apply", "http://127.0.0.1:7331", token, csrf, ""); w.Code != 405 {
		t.Fatalf("expected 405 DELETE, got %d", w.Code)
	}
	if w := doSelfUpdateHTTPRequest(t, h, http.MethodPost, "/api/v1/updates/apply", "http://127.0.0.1:7331", token, "", `{}`); w.Code != 403 {
		t.Fatalf("expected 403 missing CSRF, got %d", w.Code)
	}
	if w := doSelfUpdateHTTPRequest(t, h, http.MethodPost, "/api/v1/updates/apply", "http://127.0.0.1:7331", token, csrf, `{"unexpected":true}`); w.Code != 400 {
		t.Fatalf("expected 400 unknown body field, got %d", w.Code)
	}
	if w := doSelfUpdateHTTPRequest(t, h, http.MethodPost, "/api/v1/updates/apply", "http://127.0.0.1:7331", token, csrf, `{}`); w.Code != 409 {
		t.Fatalf("expected 409 when unavailable, got %d: %s", w.Code, w.Body.String())
	}

	// Unsigned build (missing ManifestPubKey) stays canApply=false.
	targetDir := t.TempDir()
	h.selfUpdate.Store(newSelfUpdateController(s, &h.desktopRelease, t.Context(), SelfUpdateConfig{
		TargetDir:      targetDir,
		ExecutablePath: filepath.Join(targetDir, "fased-app"),
	}))
	w = doSelfUpdateHTTPRequest(t, h, http.MethodGet, "/api/v1/updates/apply", "", token, "", "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &st) != nil || st.CanApply {
		t.Fatalf("expected unsigned build canApply=false, got %+v", st)
	}

	// Read-only target dir stays canApply=false.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		roDir := t.TempDir()
		if err := os.Chmod(roDir, 0o555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(roDir, 0o755)
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		h.selfUpdate.Store(newSelfUpdateController(s, &h.desktopRelease, t.Context(), SelfUpdateConfig{
			TargetDir:      roDir,
			ExecutablePath: filepath.Join(roDir, "fased-app"),
			ManifestPubKey: pub,
		}))
		w = doSelfUpdateHTTPRequest(t, h, http.MethodGet, "/api/v1/updates/apply", "", token, "", "")
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &st) != nil || st.CanApply {
			t.Fatalf("expected read-only dir canApply=false, got %+v", st)
		}
	}
}

func TestSelfUpdateHTTPApplySignedSwapAndRollback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// 1. Successful verified swap + AfterSwap + OnRestart.
	s := fixtureStore(t)
	token := claimFixture(t, s)
	csrf := s.CSRFToken(token)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if err != nil {
		t.Fatal(err)
	}

	targetDir := t.TempDir()
	binName := "fased-app"
	if runtime.GOOS == "windows" {
		binName = "fased-app.exe"
	}
	exePath := filepath.Join(targetDir, binName)
	if err := os.WriteFile(exePath, []byte("old-binary-0.7.1"), 0o755); err != nil {
		t.Fatal(err)
	}

	newPayload := []byte("new-signed-binary-0.9.0")
	srv, pub := startSignedReleaseMirror(t, "0.9.0", newPayload)
	defer srv.Close()

	var afterSwapVersion atomic.Value
	restartCh := make(chan string, 1)
	h.selfUpdate.Store(newSelfUpdateController(s, &h.desktopRelease, ctx, SelfUpdateConfig{
		ExecutablePath:   exePath,
		TargetDir:        targetDir,
		CurrentVersion:   "0.7.1",
		ManifestURL:      srv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:   pub,
		HTTPClient:       srv.Client(),
		AllowCustomHosts: true,
		VerifyNew: func(_ context.Context, path string) error {
			got, readErr := os.ReadFile(path)
			if readErr != nil || !bytes.Equal(got, newPayload) {
				return errors.New("unexpected staged payload")
			}
			return nil
		},
		AfterSwap: func(_ context.Context, newVer string, _ map[string]string) error {
			afterSwapVersion.Store(newVer)
			return nil
		},
		OnRestart: func(p string) {
			restartCh <- p
		},
		RestartDelay: 25 * time.Millisecond,
	}))

	w := doSelfUpdateHTTPRequest(t, h, http.MethodPost, "/api/v1/updates/apply", "http://127.0.0.1:7331", token, csrf, `{}`)
	if w.Code != 202 {
		t.Fatalf("expected 202 Accepted on POST apply, got %d: %s", w.Code, w.Body.String())
	}

	select {
	case gotExe := <-restartCh:
		if gotExe != exePath {
			t.Fatalf("unexpected restart path %q", gotExe)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for OnRestart callback")
	}

	gotBytes, err := os.ReadFile(exePath)
	if err != nil || !bytes.Equal(gotBytes, newPayload) {
		t.Fatalf("swapped binary mismatch: %v (%q)", err, string(gotBytes))
	}
	if v, _ := afterSwapVersion.Load().(string); v != "0.9.0" {
		t.Fatalf("expected AfterSwap version 0.9.0, got %q", v)
	}

	stW := doSelfUpdateHTTPRequest(t, h, http.MethodGet, "/api/v1/updates/apply", "", token, "", "")
	var st SelfUpdateStatusView
	if err := json.Unmarshal(stW.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Phase != "restarting" || !st.Restarting || !st.SignatureVerified || st.TargetVersion != "0.9.0" {
		t.Fatalf("unexpected final status: %+v", st)
	}

	// 2. VerifyNew failure triggers atomic rollback and never calls OnRestart.
	s2 := fixtureStore(t)
	roDir := t.TempDir()
	roExe := filepath.Join(roDir, binName)
	origBytes := []byte("orig-binary-0.7.1")
	if err := os.WriteFile(roExe, origBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	srv2, pub2 := startSignedReleaseMirror(t, "0.9.1", []byte("corrupt-candidate"))
	defer srv2.Close()

	var restarted atomic.Bool
	ctrl2 := newSelfUpdateController(s2, nil, ctx, SelfUpdateConfig{
		ExecutablePath:   roExe,
		TargetDir:        roDir,
		CurrentVersion:   "0.7.1",
		ManifestURL:      srv2.URL + "/desktop-release-manifest.json",
		ManifestPubKey:   pub2,
		HTTPClient:       srv2.Client(),
		AllowCustomHosts: true,
		VerifyNew: func(context.Context, string) error {
			return errors.New("boom version check")
		},
		OnRestart: func(string) { restarted.Store(true) },
	})
	st2, err := ctrl2.ApplySync(ctx)
	if err == nil {
		t.Fatal("expected ApplySync to fail verification")
	}
	if !st2.RolledBack || st2.Phase != "error" || restarted.Load() {
		t.Fatalf("expected rolled-back error state without restart, got %+v", st2)
	}
	afterRB, err := os.ReadFile(roExe)
	if err != nil || !bytes.Equal(afterRB, origBytes) {
		t.Fatalf("expected original binary restored on rollback, got %q (%v)", string(afterRB), err)
	}
}

func TestAutoUpdateLoopHonorsModeWindowAndSafety(t *testing.T) {
	t.Setenv("FASED_DISABLE_UPDATE_CHECK", "")
	s, err := Start(t.Context(), filepath.Join(t.TempDir(), "data"), "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Close(cctx)
	}()

	targetDir := t.TempDir()
	binName := "fased-app"
	if runtime.GOOS == "windows" {
		binName = "fased-app.exe"
	}
	exePath := filepath.Join(targetDir, binName)
	if err := os.WriteFile(exePath, []byte("v0.7.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	newPayload := []byte("v0.9.5-auto")
	srv, pub := startSignedReleaseMirror(t, "0.9.5", newPayload)
	defer srv.Close()

	var miningBusy atomic.Bool
	miningBusy.Store(true)
	restartCh := make(chan string, 1)

	s.ConfigureSelfUpdate(SelfUpdateConfig{
		ExecutablePath:    exePath,
		TargetDir:         targetDir,
		CurrentVersion:    "0.7.1",
		ManifestURL:       srv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:    pub,
		HTTPClient:        srv.Client(),
		AllowCustomHosts:  true,
		VerifyNew:         func(context.Context, string) error { return nil },
		CanRestartSafely:  func() bool { return !miningBusy.Load() },
		OnRestart:         func(p string) { restartCh <- p },
		RestartDelay:      15 * time.Millisecond,
		AutoInitialDelay:  20 * time.Millisecond,
		AutoCheckInterval: 20 * time.Millisecond,
		AutoErrorBackoff:  20 * time.Millisecond,
	})

	// While mode=manual and miningBusy=true, auto-update must NOT run.
	select {
	case <-restartCh:
		t.Fatal("auto-update fired while mode was manual")
	case <-time.After(80 * time.Millisecond):
	}

	// Enable automatic mode while maintenance window is closed -> still held.
	prefs, err := s.Store.UpdatePreferences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	nowUTC := time.Now().UTC()
	closedStart := nowUTC.Add(3 * time.Hour).Format("15:04")
	closedEnd := nowUTC.Add(4 * time.Hour).Format("15:04")
	prefs, err = s.Store.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{
		Revision: prefs.Revision,
		Action:   "policy",
		Policy: &UpdatePolicy{
			Mode:   "automatic",
			Notify: true,
			Window: &MaintenanceWindow{
				TimeZone: "UTC",
				Days:     []int{0, 1, 2, 3, 4, 5, 6},
				Start:    closedStart,
				End:      closedEnd,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-restartCh:
		t.Fatal("auto-update fired outside maintenance window")
	case <-time.After(80 * time.Millisecond):
	}

	// Open unrestricted window while miningBusy=true -> deferred until safe!
	prefs, err = s.Store.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{
		Revision: prefs.Revision,
		Action:   "policy",
		Policy:   &UpdatePolicy{Mode: "automatic", Notify: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-restartCh:
		t.Fatal("auto-update fired while mining execution busy")
	case <-time.After(80 * time.Millisecond):
	}

	// Clear miningBusy -> auto-updater applies and triggers restart.
	miningBusy.Store(false)
	select {
	case got := <-restartCh:
		if got != exePath {
			t.Fatalf("unexpected auto-update restart path %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for automatic background update")
	}
	gotBytes, err := os.ReadFile(exePath)
	if err != nil || !bytes.Equal(gotBytes, newPayload) {
		t.Fatalf("expected auto-updated binary, got %q (%v)", string(gotBytes), err)
	}
}

func TestSelfUpdateExternalTriggerAndPolicySync(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Start(t.Context(), filepath.Join(t.TempDir(), "data"), "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Close(cctx)
	}()
	h := s.HTTP.Handler.(*HTTPHandler)

	trigPath := filepath.Join(dir, "update-request.json")
	statusPath := filepath.Join(dir, "update-status.json")
	policyPath := filepath.Join(dir, "update-policy.json")

	s.ConfigureSelfUpdate(SelfUpdateConfig{
		TargetDir:           filepath.Join(dir, "read-only-missing"),
		CurrentVersion:      "0.7.3",
		ManifestPubKey:      pub,
		ExternalTriggerPath: trigPath,
		ExternalStatusPath:  statusPath,
		PolicySyncPath:      policyPath,
		AutoInitialDelay:    time.Hour,
		AutoCheckInterval:   time.Hour,
	})

	ctrl := h.selfUpdate.Load()
	st := ctrl.Status(t.Context())
	if !st.CanApply {
		t.Fatalf("expected CanApply=true with writable ExternalTriggerPath, got reason=%q", st.Reason)
	}

	if err := ctrl.SyncPolicy(t.Context()); err != nil {
		t.Fatalf("SyncPolicy failed: %v", err)
	}
	if raw, err := ReadPrivateFile(policyPath); err != nil || !strings.Contains(string(raw), `"mode"`) {
		t.Fatalf("expected synced policy file at %s, err=%v raw=%q", policyPath, err, string(raw))
	}

	applySt, err := ctrl.StartApply(t.Context())
	if err != nil {
		t.Fatalf("StartApply external trigger: %v", err)
	}
	if applySt.Phase != "applying" {
		t.Fatalf("expected phase=applying, got %q", applySt.Phase)
	}
	if _, err := ReadPrivateFile(trigPath); err != nil {
		t.Fatalf("expected trigger file %s: %v", trigPath, err)
	}

	extStatus := SelfUpdateStatusView{
		CanApply:          true,
		Phase:             "up_to_date",
		CurrentVersion:    "0.7.4",
		TargetVersion:     "0.7.4",
		LastCheckedAt:     time.Now().UTC().UnixMilli() + 1000,
		LastAppliedAt:     time.Now().UTC().UnixMilli() + 1000,
		SignatureVerified: true,
	}
	if err := WritePrivateJSON(statusPath, extStatus); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(trigPath)
	overlaid := ctrl.Status(t.Context())
	if overlaid.Phase != "up_to_date" || overlaid.TargetVersion != "0.7.4" || !overlaid.SignatureVerified {
		t.Fatalf("expected overlaid external status, got %+v", overlaid)
	}

	// Verify /api/v1/health reports capabilities.updater=true once CanApply() is true.
	req := httptest.NewRequest(http.MethodGet, s.URL+"/api/v1/health", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var health Health
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &health) != nil || !health.Capabilities["updater"] {
		t.Fatalf("expected capabilities.updater=true when CanApply=true, code=%d body=%s", w.Code, w.Body.String())
	}
}

type blockingCoreCustodyStub struct {
	*custody.Service
	entered chan struct{}
	release chan struct{}
}

func (b *blockingCoreCustodyStub) ExecuteNativeReview(ctx context.Context, walletID, reviewID, actor string) (custody.LedgerEntry, error) {
	close(b.entered)
	select {
	case <-b.release:
	case <-ctx.Done():
		return custody.LedgerEntry{}, ctx.Err()
	}
	return b.Service.ExecuteNativeReview(ctx, walletID, reviewID, actor)
}

func TestStoreHasInFlightMiningExecutionIncludesEngine(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	if s.HasInFlightMiningExecution() {
		t.Fatal("expected initial HasInFlightMiningExecution() == false")
	}
	doneHTTP := s.trackMiningExecution()
	if !s.HasInFlightMiningExecution() {
		t.Fatal("expected HasInFlightMiningExecution() == true during HTTP tracking")
	}
	doneHTTP()
	if s.HasInFlightMiningExecution() {
		t.Fatal("expected HasInFlightMiningExecution() == false after HTTP tracking")
	}

	dir := t.TempDir()
	cs, err := custody.NewService(custody.Config{DataDir: dir, FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	w, err := cs.CreateNativeWallet(t.Context(), "CoreInFlight", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := custody.WalletPolicy{
		Role:         custody.RoleMining,
		ApprovalMode: custody.ApprovalBoundedAuto,
		Operations:   custody.AllMiningOperations(),
		Programs:     []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		SOLCap:       custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 200_000_000, MaxDailyRaw: 500_000_000},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 200_000_000,
			MaxDailySOLLamports:   500_000_000,
		},
	}
	if _, err := cs.UpdatePolicy(t.Context(), w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	stub := &blockingCoreCustodyStub{
		Service: cs,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	eng, err := wenmining.NewEngine(wenmining.Config{
		DataDir:     dir,
		Custody:     stub,
		FixtureMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	wenMiningMu.Lock()
	wenMiningEngines[s] = eng
	wenMiningMu.Unlock()
	t.Cleanup(func() {
		wenMiningMu.Lock()
		delete(wenMiningEngines, s)
		wenMiningMu.Unlock()
	})

	errCh := make(chan error, 1)
	go func() {
		_, _, revealErr := eng.SubmitReveal(t.Context(), wenmining.RevealRequest{
			WalletID:   w.ID,
			Cluster:    "devnet",
			RoundSlot:  89,
			ShardID:    0,
			Page:       0,
			EntryRow:   0,
			Selection:  1,
			SaltHex:    hex.EncodeToString(make([]byte, 32)),
			Autonomous: true,
		})
		errCh <- revealErr
	}()

	select {
	case <-stub.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for autonomous execution to enter custody")
	}
	if !s.HasInFlightMiningExecution() {
		close(stub.release)
		t.Fatal("expected Store.HasInFlightMiningExecution() == true during active wenmining.Engine execution")
	}
	close(stub.release)
	if revealErr := <-errCh; revealErr != nil {
		t.Fatalf("SubmitReveal failed: %v", revealErr)
	}
	if s.HasInFlightMiningExecution() {
		t.Fatal("expected Store.HasInFlightMiningExecution() == false after engine execution completed")
	}
}

func TestAutoUpdateLoopPollsClosedWindowFasterThanCheckInterval(t *testing.T) {
	t.Setenv("FASED_DISABLE_UPDATE_CHECK", "")
	s, err := Start(t.Context(), filepath.Join(t.TempDir(), "data"), "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Close(cctx)
	}()

	targetDir := t.TempDir()
	binName := "fased-app"
	if runtime.GOOS == "windows" {
		binName = "fased-app.exe"
	}
	exePath := filepath.Join(targetDir, binName)
	if err := os.WriteFile(exePath, []byte("v0.7.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv, pub := startSignedReleaseMirror(t, "0.9.6", []byte("v0.9.6-window"))
	defer srv.Close()

	// Start with a closed maintenance window.
	prefs, err := s.Store.UpdatePreferences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	nowUTC := time.Now().UTC()
	closedStart := nowUTC.Add(3 * time.Hour).Format("15:04")
	closedEnd := nowUTC.Add(4 * time.Hour).Format("15:04")
	prefs, err = s.Store.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{
		Revision: prefs.Revision,
		Action:   "policy",
		Policy: &UpdatePolicy{
			Mode:   "automatic",
			Notify: true,
			Window: &MaintenanceWindow{TimeZone: "UTC", Days: []int{0, 1, 2, 3, 4, 5, 6}, Start: closedStart, End: closedEnd},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	restartCh := make(chan string, 1)
	s.ConfigureSelfUpdate(SelfUpdateConfig{
		ExecutablePath:         exePath,
		TargetDir:              targetDir,
		CurrentVersion:         "0.7.1",
		ManifestURL:            srv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:         pub,
		HTTPClient:             srv.Client(),
		AllowCustomHosts:       true,
		VerifyNew:              func(context.Context, string) error { return nil },
		OnRestart:              func(p string) { restartCh <- p },
		RestartDelay:           10 * time.Millisecond,
		AutoInitialDelay:       15 * time.Millisecond,
		AutoCheckInterval:      10 * time.Second,
		AutoWindowPollInterval: 20 * time.Millisecond,
		AutoErrorBackoff:       10 * time.Second,
	})

	// Wait long enough for the first closed-window tick to schedule AutoWindowPollInterval.
	time.Sleep(50 * time.Millisecond)

	// Open the maintenance window: auto-update must apply via AutoWindowPollInterval (<< 10s AutoCheckInterval).
	if _, err := s.Store.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{
		Revision: prefs.Revision,
		Action:   "policy",
		Policy:   &UpdatePolicy{Mode: "automatic", Notify: true},
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case <-restartCh:
	case <-time.After(3 * time.Second):
		t.Fatal("auto-update did not wake promptly via AutoWindowPollInterval after window opened")
	}
}

func TestSelfUpdatePendingRecovery(t *testing.T) {
	dir, data := t.TempDir(), t.TempDir()
	if err := os.Chmod(data, 0700); err != nil {
		t.Fatal(err)
	}
	name := "fased-app"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(dir, name)
	record := filepath.Join(data, "update-pending.json")
	old := []byte("old")
	if err := os.WriteFile(exe, old, 0700); err != nil {
		t.Fatal(err)
	}
	srv, pub := startSignedReleaseMirror(t, "0.7.7", []byte("new"))
	defer srv.Close()
	cfg := SelfUpdateConfig{ExecutablePath: exe, TargetDir: dir, DataDir: data, CurrentVersion: "0.7.6", ManifestURL: srv.URL + "/desktop-release-manifest.json", ManifestPubKey: pub, HTTPClient: srv.Client(), AllowCustomHosts: true,
		VerifyNew: func(context.Context, string) error { return os.Mkdir(record, 0700) },
		AfterSwap: func(context.Context, string, map[string]string) error {
			t.Error("activated without recovery record")
			return nil
		},
		OnRestart: func(string) { t.Error("unexpected restart") }}
	ctrl := newSelfUpdateController(fixtureStore(t), nil, t.Context(), cfg)
	st, err := ctrl.ApplySync(t.Context())
	if err == nil || !st.RolledBack {
		t.Errorf("record write failure must roll back: %+v %v", st, err)
	}
	if got, e := os.ReadFile(exe); e != nil || !bytes.Equal(got, old) {
		t.Error("previous executable not restored")
	}
}

func TestSelfUpdateStartupConfirmsOnlyMatchingBackup(t *testing.T) {
	dir, data := t.TempDir(), t.TempDir()
	if err := os.Chmod(data, 0700); err != nil {
		t.Fatal(err)
	}
	name := "fased-app"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(dir, name)
	record := filepath.Join(data, "update-pending.json")
	old := []byte("old")
	for _, tc := range []struct {
		version, digest string
		remove          bool
	}{
		{"0.7.8", sha256HexBytes(old), false}, {"0.7.7", sha256HexBytes([]byte("other")), false}, {"0.7.7", sha256HexBytes(old), true},
	} {
		if err := os.WriteFile(exe+".prev", old, 0700); err != nil {
			t.Fatal(err)
		}
		if err := WritePrivateJSON(record, map[string]any{"targetVersion": tc.version, "previousVersion": "0.7.6", "previousMiningPair": map[string]string{name: tc.digest}}); err != nil {
			t.Fatal(err)
		}
		newSelfUpdateController(nil, nil, t.Context(), SelfUpdateConfig{ExecutablePath: exe, TargetDir: dir, DataDir: data, CurrentVersion: "0.7.7"})
		for _, path := range []string{record, exe + ".prev"} {
			if _, err := os.Stat(path); os.IsNotExist(err) != tc.remove {
				t.Errorf("version %s digest %.6s: %s removal should be %v", tc.version, tc.digest, path, tc.remove)
			}
		}
	}
}
