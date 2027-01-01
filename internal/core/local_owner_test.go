package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/tailnet"
)

func TestLocalOwnerLaunchIsPrivateSingleUseAndPreservesPassword(t *testing.T) {
	t.Parallel()
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "new", true: "existing"}[existing], func(t *testing.T) {
			s, err := OpenStore(filepath.Join(t.TempDir(), "state"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if existing {
				code, e := s.IssueClaimCode(t.Context())
				if e != nil {
					t.Fatal(e)
				}
				if _, e = s.Claim(t.Context(), code.Code, "preserved-owner-password"); e != nil {
					t.Fatal(e)
				}
			}
			h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			call := func(private bool, action, code string) *httptest.ResponseRecorder {
				b, _ := json.Marshal(map[string]string{"action": action, "code": code})
				r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/api/v1/auth/local", bytes.NewReader(b))
				r.Header.Set("Origin", "http://127.0.0.1:7331")
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				if private {
					privateIPCHandler(h).ServeHTTP(w, r)
				} else {
					h.ServeHTTP(w, r)
				}
				return w
			}
			for _, action := range []string{"launch", "session"} {
				if w := call(false, action, ""); w.Code != http.StatusForbidden {
					t.Fatalf("HTTP acquired OS authority: %d", w.Code)
				}
			}
			w := call(true, "launch", "")
			if w.Code != 200 {
				t.Fatalf("OS launch: %d %s", w.Code, w.Body)
			}
			var grant struct {
				Code string `json:"code"`
			}
			if json.Unmarshal(w.Body.Bytes(), &grant) != nil || len(grant.Code) != 43 {
				t.Fatal("missing private grant")
			}
			if w = call(false, "exchange", "wrong"); w.Code != 401 {
				t.Fatal("invalid grant admitted", w.Code)
			}
			w = call(false, "exchange", grant.Code)
			if w.Code != 200 {
				t.Fatal("launch exchange", w.Code, w.Body)
			}
			var session struct {
				SessionToken string `json:"sessionToken"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &session)
			if !s.Session(t.Context(), session.SessionToken) {
				t.Fatal("no ordinary authenticated session")
			}
			if w = call(false, "exchange", grant.Code); w.Code != 401 {
				t.Fatal("grant replayed")
			}
			if _, e := s.Login(t.Context(), "preserved-owner-password"); (e == nil) != existing {
				t.Fatal("password identity changed", e)
			}
			h.instanceLocation = "remote"
			if w = call(true, "session", ""); w.Code != 403 {
				t.Fatal("Remote acquired Local identity")
			}
			h.instanceLocation = "local"
		})
	}
}

func TestLocalOwnerLaunchExpiresAndDoesNotCrossRestart(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "state")
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	code, err := s.issueLocalLaunch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.exchangeLocalLaunch(t.Context(), code); err != nil {
		t.Fatal(err)
	}
	if _, err = s.exchangeLocalLaunch(t.Context(), code); err == nil {
		t.Fatal("replay accepted")
	}
	code, err = s.issueLocalLaunch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	now := s.now()
	s.now = func() time.Time { return now.Add(2 * time.Minute) }
	if _, err = s.exchangeLocalLaunch(t.Context(), code); err == nil {
		t.Fatal("expired proof admitted")
	}
	s.now = time.Now
	code, err = s.issueLocalLaunch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if _, err = restarted.exchangeLocalLaunch(t.Context(), code); err == nil {
		t.Fatal("proof survived restart")
	}
}

func TestLocalBrowserAutoEnterSecurity(t *testing.T) {
	t.Parallel()
	newHandler := func(t *testing.T) (*Store, *HTTPHandler) {
		t.Helper()
		s, err := OpenStore(filepath.Join(t.TempDir(), "state"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		return s, h
	}
	readAuthState := func(t *testing.T, h *HTTPHandler) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/auth/state", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("auth/state status=%d body=%s", w.Code, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	callBrowser := func(h *HTTPHandler, origin, localHdr, secFetchSite string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/api/v1/auth/local", bytes.NewBufferString(`{"action":"browser"}`))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		r.Header.Set("Content-Type", "application/json")
		if localHdr != "" {
			r.Header.Set("X-Fased-Local", localHdr)
		}
		if secFetchSite != "" {
			r.Header.Set("Sec-Fetch-Site", secFetchSite)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	s, h := newHandler(t)
	if state := readAuthState(t, h); state["localAutoEnter"] != true || state["passwordAvailable"] != false {
		t.Fatalf("expected default Local auto-enter state, got %#v", state)
	}
	if w := callBrowser(h, "http://127.0.0.1:7331", "", "same-origin"); w.Code != http.StatusForbidden {
		t.Fatalf("missing X-Fased-Local status=%d", w.Code)
	}
	if w := callBrowser(h, "http://127.0.0.1:7331", "1", "cross-site"); w.Code != http.StatusForbidden {
		t.Fatalf("cross-site Sec-Fetch-Site status=%d", w.Code)
	}
	if w := callBrowser(h, "http://127.0.0.1:7331", "1", "same-site"); w.Code != http.StatusForbidden {
		t.Fatalf("same-site Sec-Fetch-Site status=%d", w.Code)
	}
	if w := callBrowser(h, "https://evil.example", "1", "same-origin"); w.Code != http.StatusForbidden {
		t.Fatalf("foreign origin status=%d", w.Code)
	}
	w := callBrowser(h, "http://127.0.0.1:7331", "1", "same-origin")
	if w.Code != http.StatusOK {
		t.Fatalf("same-origin browser entry failed: %d %s", w.Code, w.Body.String())
	}
	var session struct {
		SessionToken string `json:"sessionToken"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil || !s.Session(t.Context(), session.SessionToken) {
		t.Fatalf("invalid browser auto-enter session: %v %q", err, w.Body.String())
	}
	if state := readAuthState(t, h); state["localAutoEnter"] != true || state["passwordAvailable"] != false {
		t.Fatalf("passwordless claim should preserve localAutoEnter, got %#v", state)
	}
	if w = callBrowser(h, "http://127.0.0.1:7331", "1", ""); w.Code != http.StatusOK {
		t.Fatalf("empty Sec-Fetch-Site on same-origin loopback failed: %d %s", w.Code, w.Body.String())
	}

	h.SetRequirePassword(true)
	if state := readAuthState(t, h); state["localAutoEnter"] != false {
		t.Fatalf("expected localAutoEnter=false when requirePassword=true, got %#v", state)
	}
	if w = callBrowser(h, "http://127.0.0.1:7331", "1", "same-origin"); w.Code != http.StatusForbidden {
		t.Fatalf("requirePassword=true admitted browser action: %d", w.Code)
	}
	h.SetRequirePassword(false)

	h.instanceLocation = "remote"
	if w = callBrowser(h, "http://127.0.0.1:7331", "1", "same-origin"); w.Code != http.StatusForbidden {
		t.Fatalf("remote admitted browser action: %d", w.Code)
	}
	h.instanceLocation = "local"

	ps, ph := newHandler(t)
	code, err := ps.IssueClaimCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ps.Claim(t.Context(), code.Code, "owner-password-configured"); err != nil {
		t.Fatal(err)
	}
	if state := readAuthState(t, ph); state["localAutoEnter"] != false || state["passwordAvailable"] != true {
		t.Fatalf("password-claimed instance should disable localAutoEnter, got %#v", state)
	}
	if w = callBrowser(ph, "http://127.0.0.1:7331", "1", "same-origin"); w.Code != http.StatusForbidden {
		t.Fatalf("password-claimed instance admitted passwordless browser action: %d", w.Code)
	}
}

func TestRemoteProxyTrustAndLocalNonceHardening(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "https://proxy.example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	h.instanceLocation = "remote"
	h.remoteProxyTrust = true
	h.remoteTransport = "cloudflare"

	// Ambiguous multi-header X-Forwarded-Proto over plain loopback proxy HTTP must be refused.
	ambig := httptest.NewRequest(http.MethodGet, "http://proxy.example.com/api/v1/health", nil)
	ambig.Host = "proxy.example.com"
	ambig.Header.Add("X-Forwarded-Proto", "http")
	ambig.Header.Add("X-Forwarded-Proto", "https")
	wa := httptest.NewRecorder()
	h.ServeHTTP(wa, ambig)
	if wa.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on multi-value X-Forwarded-Proto, got %d", wa.Code)
	}

	// Non-loopback TCP peer must be refused when LocalAddrContextKey is set (real socket).
	nonLoop := httptest.NewRequest(http.MethodGet, "http://proxy.example.com/api/v1/health", nil)
	nonLoop.Host = "proxy.example.com"
	nonLoop.RemoteAddr = "203.0.113.55:4444"
	nonLoop.Header.Set("X-Forwarded-Proto", "https")
	nonLoop = nonLoop.WithContext(context.WithValue(nonLoop.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 7331}))
	wn := httptest.NewRecorder()
	h.ServeHTTP(wn, nonLoop)
	if wn.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on non-loopback proxy peer, got %d", wn.Code)
	}

	// Nonce initialization writes a 0600 file and validates matching headers only.
	nonceDir := filepath.Join(t.TempDir(), "nonce-state")
	if err := h.initLocalBootstrapNonce(nonceDir); err != nil {
		t.Fatalf("initLocalBootstrapNonce failed: %v", err)
	}
	if h.localNonce == "" {
		t.Fatal("expected non-empty local bootstrap nonce")
	}
	goodReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/api/v1/auth/local", nil)
	goodReq.Header.Set("X-Fased-Local-Nonce", h.localNonce)
	if !h.validLocalNonce(goodReq) {
		t.Fatal("valid local bootstrap nonce was rejected")
	}
	badReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/api/v1/auth/local", nil)
	badReq.Header.Set("X-Fased-Local-Nonce", "wrong-nonce")
	if h.validLocalNonce(badReq) {
		t.Fatal("wrong local bootstrap nonce was accepted")
	}
}

func TestLocalWalletUnlockPasswordFlow(t *testing.T) {
	t.Parallel()
	newUnlockHandler := func(t *testing.T) (*Store, *HTTPHandler, custody.Backend) {
		t.Helper()
		dir := fixtureDir(t)
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		s.marketDataTransport = devnetRPCTestTransport()
		cust, err := s.custodyBackend()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cust.CreateNativeWallet(t.Context(), "Miner", custody.RoleMining, "https://api.devnet.solana.com"); err != nil {
			t.Fatal(err)
		}
		// Mark instance claimed with localOwnerSalt (matching desktop/local launch with native wallet).
		if _, err := s.localOwnerSession(t.Context()); err != nil {
			t.Fatal(err)
		}
		h, err := NewHTTPHandler(s, "http://127.0.0.1:7332", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		h.loopbackPeerUID = func(_, _ *net.TCPAddr) (int, bool, error) { return os.Getuid(), true, nil }
		return s, h, cust
	}
	readAuthState := func(t *testing.T, h *HTTPHandler) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7332/api/v1/auth/state", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("auth/state status=%d body=%s", w.Code, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	callUnlock := func(h *HTTPHandler, password string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"action": "unlock-password", "password": password})
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7332/api/v1/auth/local", bytes.NewReader(body))
		r.Host = "127.0.0.1:7332"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://127.0.0.1:7332")
		r.Header.Set("X-Fased-Local", "1")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Case 1: Native wallet present, neither core nor signer has password yet -> first unlock sets both & returns session.
	s1, h1, cust1 := newUnlockHandler(t)
	st1 := readAuthState(t, h1)
	if st1["localAutoEnter"] != false || st1["localPasswordRequired"] != true || st1["signerPasswordConfigured"] != false {
		t.Fatalf("unexpected auth state before unlock: %#v", st1)
	}
	if w := callUnlock(h1, "short"); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for short password, got %d: %s", w.Code, w.Body.String())
	}
	w1 := callUnlock(h1, "correct-horse-battery-staple")
	if w1.Code != http.StatusOK {
		t.Fatalf("unlock-password setup failed: %d %s", w1.Code, w1.Body.String())
	}
	if has, _ := cust1.HasOwnerAuth(t.Context()); !has {
		t.Fatal("expected signer owner auth to be enrolled after first unlock")
	}
	if hasPW, _ := s1.hasPassword(t.Context()); !hasPW {
		t.Fatal("expected core owner password to be set after first unlock")
	}
	if wDup := callUnlock(h1, "correct-horse-battery-staple"); wDup.Code != http.StatusConflict {
		t.Fatalf("expected 409 once password is already configured, got %d", wDup.Code)
	}

	// Case 2: Signer already has an owner password, core does not -> wrong password rejected (401), matching password unlocks.
	s2, h2, cust2 := newUnlockHandler(t)
	if err := cust2.ConfigureOwnerAuth(t.Context(), "existing-signer-secret-99"); err != nil {
		t.Fatal(err)
	}
	st2 := readAuthState(t, h2)
	if st2["localPasswordRequired"] != true || st2["signerPasswordConfigured"] != true {
		t.Fatalf("expected signerPasswordConfigured=true, got %#v", st2)
	}
	if wBad := callUnlock(h2, "wrong-password-1234"); wBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong signer password, got %d: %s", wBad.Code, wBad.Body.String())
	}
	wGood := callUnlock(h2, "existing-signer-secret-99")
	if wGood.Code != http.StatusOK || !strings.Contains(wGood.Body.String(), "sessionToken") {
		t.Fatalf("expected 200 session on matching signer password, got %d: %s", wGood.Code, wGood.Body.String())
	}
	if _, err := s2.Login(t.Context(), "existing-signer-secret-99"); err != nil {
		t.Fatalf("expected normal Login to succeed after sync: %v", err)
	}

	// Case 3: Out-of-process fased-signer running with --require-owner-auth and no signer owner password yet
	// returns ErrOwnerAuthRequired over app.sock; unlock-password must tolerate it and enroll the Core password cleanly.
	signerDir := t.TempDir()
	signerSvc, err := custody.NewService(custody.Config{
		DataDir:          signerDir,
		FixtureMode:      true,
		FastKDF:          true,
		RequireOwnerAuth: true,
	})
	if err != nil {
		t.Fatalf("custody.NewService: %v", err)
	}
	t.Cleanup(func() { _ = signerSvc.Close() })
	sockPath := filepath.Join(signerDir, "app.sock")
	sockSrv, err := custody.StartSocketServerAt(signerSvc, sockPath, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = sockSrv.Close(t.Context()) })
	s3, err := OpenStore(fixtureDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s3.Close() })
	s3.ConfigureCustodySocket(sockPath)
	cust3, err := s3.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cust3.CreateNativeWallet(t.Context(), "Miner", custody.RoleMining, "https://api.devnet.solana.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := s3.localOwnerSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	h3, err := NewHTTPHandler(s3, "http://127.0.0.1:7332", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	h3.loopbackPeerUID = func(_, _ *net.TCPAddr) (int, bool, error) { return os.Getuid(), true, nil }
	w3 := callUnlock(h3, "abc123")
	if w3.Code != http.StatusOK || !strings.Contains(w3.Body.String(), "sessionToken") {
		t.Fatalf("expected 200 session with 6-char Local password under --require-owner-auth, got %d: %s", w3.Code, w3.Body.String())
	}
	if hasPW, _ := s3.hasPassword(t.Context()); !hasPW {
		t.Fatal("expected core owner password to be set after unlock-password")
	}
	if _, err := s3.Login(t.Context(), "abc123"); err != nil {
		t.Fatalf("expected normal Login to succeed after 6-char Case 3 unlock: %v", err)
	}

	// Case 4: When fased-signer enforces --require-owner-auth WITHOUT an owner socket configured,
	// POST /api/v1/auth/step-up for a signer-gated action ("rpc") MUST fail-closed with 409
	// signer_owner_auth_unenrolled rather than returning 200 with an empty signerProof (which
	// previously caused an infinite password modal loop on PUT /rpc).
	var sess3 struct {
		SessionToken string `json:"sessionToken"`
		CSRFToken    string `json:"csrfToken"`
	}
	if err := json.Unmarshal(w3.Body.Bytes(), &sess3); err != nil {
		t.Fatalf("decode unlock session: %v", err)
	}
	wallets3, err := cust3.ListWallets(t.Context())
	if err != nil || len(wallets3) != 1 {
		t.Fatalf("ListWallets: %v (len=%d)", err, len(wallets3))
	}
	stepReq4 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7332/api/v1/auth/step-up", strings.NewReader(
		fmt.Sprintf(`{"password":"abc123","action":"rpc","walletId":%q}`, wallets3[0].ID),
	))
	stepReq4.RemoteAddr = "127.0.0.1:52346"
	stepReq4.Header.Set("Origin", "http://127.0.0.1:7332")
	stepReq4.Header.Set("Content-Type", "application/json")
	stepReq4.Header.Set("Authorization", "Bearer "+sess3.SessionToken)
	stepReq4.Header.Set("X-CSRF-Token", sess3.CSRFToken)
	w4 := httptest.NewRecorder()
	h3.ServeHTTP(w4, stepReq4)
	if w4.Code != http.StatusConflict || !strings.Contains(w4.Body.String(), "signer_owner_auth_unenrolled") {
		t.Fatalf("expected 409 signer_owner_auth_unenrolled when signer enforces owner auth without enrollment, got %d: %s", w4.Code, w4.Body.String())
	}

	// Case 5: Local workstation with --owner-socket + --min-owner-password 6 + --require-owner-auth
	// self-heals signer owner enrollment on first step-up (even for a 6-char Local password), mints
	// a valid signerProof, and succeeds on PUT /api/v1/wallets/{id}/rpc.
	signerDir5 := t.TempDir()
	signerSvc5, err := custody.NewService(custody.Config{
		DataDir:           signerDir5,
		FixtureMode:       true,
		FastKDF:           true,
		RequireOwnerAuth:  true,
		MinOwnerPassChars: 6,
	})
	if err != nil {
		t.Fatalf("custody.NewService(5): %v", err)
	}
	t.Cleanup(func() { _ = signerSvc5.Close() })
	appSock5 := filepath.Join(signerDir5, "app.sock")
	ownerSock5 := filepath.Join(signerDir5, "owner.sock")
	appSrv5, err := custody.StartSocketServerAt(signerSvc5, appSock5, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt(5): %v", err)
	}
	t.Cleanup(func() { _ = appSrv5.Close(t.Context()) })
	ownerSrv5, err := custody.StartOwnerSocketServerAt(signerSvc5, ownerSock5, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartOwnerSocketServerAt(5): %v", err)
	}
	t.Cleanup(func() { _ = ownerSrv5.Close(t.Context()) })

	s5, err := OpenStore(fixtureDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s5.Close() })
	s5.ConfigureCustodySocket(appSock5)
	s5.ConfigureCustodyOwnerSocket(ownerSock5)
	cust5, err := s5.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w5Wallet, err := cust5.CreateNativeWallet(t.Context(), "Devnet Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s5.localOwnerSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Simulate an existing Core owner password already configured before fased-signer enrolled owner auth.
	if err := s5.setLocalOwnerPasswordKeeping(t.Context(), "abc123", ""); err != nil {
		t.Fatal(err)
	}
	if has, _ := cust5.HasOwnerAuth(t.Context()); has {
		t.Fatal("expected signer owner auth to start unenrolled before self-healing step-up")
	}
	sessTok5, err := s5.Login(t.Context(), "abc123")
	if err != nil {
		t.Fatal(err)
	}
	h5, err := NewHTTPHandler(s5, "http://127.0.0.1:7332", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	h5.loopbackPeerUID = func(_, _ *net.TCPAddr) (int, bool, error) { return os.Getuid(), true, nil }

	stepReq5 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7332/api/v1/auth/step-up", strings.NewReader(
		fmt.Sprintf(`{"password":"abc123","action":"rpc","walletId":%q}`, w5Wallet.ID),
	))
	stepReq5.RemoteAddr = "127.0.0.1:52347"
	stepReq5.Header.Set("Origin", "http://127.0.0.1:7332")
	stepReq5.Header.Set("Content-Type", "application/json")
	stepReq5.Header.Set("Authorization", "Bearer "+sessTok5)
	stepReq5.Header.Set("X-CSRF-Token", s5.CSRFToken(sessTok5))
	w5Step := httptest.NewRecorder()
	h5.ServeHTTP(w5Step, stepReq5)
	if w5Step.Code != http.StatusOK {
		t.Fatalf("expected 200 self-healed step-up with Local owner socket, got %d: %s", w5Step.Code, w5Step.Body.String())
	}
	if has, _ := cust5.HasOwnerAuth(t.Context()); !has {
		t.Fatal("expected fased-signer owner auth to be enrolled after Local self-healing step-up")
	}
	var stepRes5 struct {
		StepUpToken string `json:"stepUpToken"`
	}
	if err := json.Unmarshal(w5Step.Body.Bytes(), &stepRes5); err != nil || stepRes5.StepUpToken == "" {
		t.Fatalf("expected non-empty stepUpToken, got %q (err=%v)", stepRes5.StepUpToken, err)
	}
	rpcReq5 := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:7332/api/v1/wallets/"+w5Wallet.ID+"/rpc", strings.NewReader(
		`{"primaryRpcUrl":"https://devnet.helius-rpc.com/?api-key=fixture-key"}`,
	))
	rpcReq5.RemoteAddr = "127.0.0.1:52347"
	rpcReq5.Header.Set("Origin", "http://127.0.0.1:7332")
	rpcReq5.Header.Set("Content-Type", "application/json")
	rpcReq5.Header.Set("Authorization", "Bearer "+sessTok5)
	rpcReq5.Header.Set("X-CSRF-Token", s5.CSRFToken(sessTok5))
	rpcReq5.Header.Set("X-Fased-Step-Up", stepRes5.StepUpToken)
	w5RPC := httptest.NewRecorder()
	h5.ServeHTTP(w5RPC, rpcReq5)
	if w5RPC.Code != http.StatusOK || !strings.Contains(w5RPC.Body.String(), "devnet.helius-rpc.com") {
		t.Fatalf("expected 200 Helius RPC update with self-healed signer proof, got %d: %s", w5RPC.Code, w5RPC.Body.String())
	}
}

func TestRemoteOwnerPasswordRequires12CharsAndBootstrapToken(t *testing.T) {
	signerDir := t.TempDir()
	signerTokPath := filepath.Join(signerDir, "owner-bootstrap.token")
	secret := strings.Repeat("f0", 32)
	if err := os.WriteFile(signerTokPath, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	signerSvc, err := custody.NewService(custody.Config{
		DataDir:                 signerDir,
		DaemonMode:              true,
		FixtureMode:             true,
		FastKDF:                 true,
		RequireOwnerAuth:        true,
		OwnerBootstrapTokenFile: signerTokPath,
	})
	if err != nil {
		t.Fatalf("custody.NewService: %v", err)
	}
	t.Cleanup(func() { _ = signerSvc.Close() })
	appSock := filepath.Join(signerDir, "app.sock")
	srv, err := custody.StartSocketServerAt(signerSvc, appSock, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close(t.Context()) })

	s, err := OpenStore(fixtureDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	appTokPath := filepath.Join(s.dir, "signer-bootstrap.token")
	s.ConfigureCustodySocket(appSock)

	cust, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	wallet, err := cust.CreateNativeWallet(t.Context(), "VPS Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}

	pairIssued, err := s.IssuePairingCode(t.Context(), "Browser", DefaultPairingLifetime)
	if err != nil {
		t.Fatal(err)
	}
	pairTok, _, err := s.ExchangePairingCode(t.Context(), pairIssued.Code, "Browser", "", "tailscale", "node-1")
	if err != nil {
		t.Fatal(err)
	}

	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "https://vps.tailnet.ts.net", nil)
	if err != nil {
		t.Fatal(err)
	}
	h.instanceLocation = "remote"
	h.remoteProxyTrust = true
	h.remoteTransport = "tailscale"

	setPassword := func(pw string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "https://vps.tailnet.ts.net/api/v1/auth/password", strings.NewReader(
			fmt.Sprintf(`{"password":%q}`, pw),
		))
		req.Host = "vps.tailnet.ts.net"
		req.Header.Set("Origin", "https://vps.tailnet.ts.net")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", s.CSRFToken(pairTok))
		req.AddCookie(&http.Cookie{Name: hostSessionCookie, Value: pairTok})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// 1. Remote owner password rejects short (< 8 char) passwords cleanly.
	if w := setPassword("abc123"); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for 6-char remote password, got %d: %s", w.Code, w.Body.String())
	}

	// 2. Without app bootstrap token configured, remote /api/v1/auth/password fails closed (409 signer_owner_auth_unenrolled)
	// and does NOT claim Core password half-way.
	wMissing := setPassword("StrongRemote-2026!")
	if wMissing.Code != http.StatusConflict || !strings.Contains(wMissing.Body.String(), "signer_owner_auth_unenrolled") {
		t.Fatalf("expected 409 signer_owner_auth_unenrolled without bootstrap token, got %d: %s", wMissing.Code, wMissing.Body.String())
	}
	if hasPW, _ := s.hasPassword(t.Context()); hasPW {
		t.Fatal("Core password must not be committed when signer enrollment failed")
	}

	// 3. Configure one-time app bootstrap token: /api/v1/auth/password succeeds 1-click, deletes both tokens,
	// and immediate step-up succeeds with valid signer proof.
	if err := os.WriteFile(appTokPath, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.ConfigureCustodyBootstrapTokenFile(appTokPath)
	wOK := setPassword("StrongRemote-2026!")
	if wOK.Code != http.StatusOK || !strings.Contains(wOK.Body.String(), `"hasPassword":true`) {
		t.Fatalf("expected 200 with valid remote password + bootstrap token, got %d: %s", wOK.Code, wOK.Body.String())
	}
	if _, statErr := os.Stat(appTokPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected app bootstrap token deleted after use, got %v", statErr)
	}
	if _, statErr := os.Stat(signerTokPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected signer bootstrap token deleted after use, got %v", statErr)
	}

	stepReq := httptest.NewRequest(http.MethodPost, "https://vps.tailnet.ts.net/api/v1/auth/step-up", strings.NewReader(
		fmt.Sprintf(`{"password":"StrongRemote-2026!","action":"rpc","walletId":%q}`, wallet.ID),
	))
	stepReq.Host = "vps.tailnet.ts.net"
	stepReq.Header.Set("Origin", "https://vps.tailnet.ts.net")
	stepReq.Header.Set("X-Forwarded-Proto", "https")
	stepReq.Header.Set("Content-Type", "application/json")
	stepReq.Header.Set("X-CSRF-Token", s.CSRFToken(pairTok))
	stepReq.AddCookie(&http.Cookie{Name: hostSessionCookie, Value: pairTok})
	wStep := httptest.NewRecorder()
	h.ServeHTTP(wStep, stepReq)
	if wStep.Code != http.StatusOK || !strings.Contains(wStep.Body.String(), `"stepUpToken"`) {
		t.Fatalf("expected 200 stepUpToken immediately after remote owner password enrollment, got %d: %s", wStep.Code, wStep.Body.String())
	}
}

func TestF3LaunchCancellationRollbackAndSingleUse(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	issue := func() string {
		t.Helper()
		code, err := s.issueLocalLaunch(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return code
	}
	old, code := issue(), issue()
	if _, err := s.exchangeLocalLaunch(ctx, old); err == nil {
		t.Fatal("superseded launch accepted")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if got, err := s.issueLocalLaunch(canceled); err != context.Canceled || got != "" {
		t.Fatal("canceled launch replaced an active proof", err)
	}
	if _, err := s.exchangeLocalLaunch(canceled, code); err != context.Canceled {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("CREATE TRIGGER pause_local BEFORE INSERT ON session_activity BEGIN SELECT RAISE(ABORT,'fixture'); END"); err != nil {
		t.Fatal(err)
	}
	if tok, err := s.exchangeLocalLaunch(ctx, code); err == nil || tok != "" {
		t.Fatal("published failed session")
	}
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM sessions").Scan(&count); err != nil || count != 0 {
		t.Fatal("partial session", count, err)
	}
	if claimed, err := s.Claimed(ctx); err != nil || claimed {
		t.Fatal("partial owner", err)
	}
	if _, err := s.db.Exec("DROP TRIGGER pause_local"); err != nil {
		t.Fatal(err)
	}
	results := make(chan string, 8)
	for range cap(results) {
		go func() {
			token, err := s.exchangeLocalLaunch(ctx, code)
			if err != nil && err != ErrUnauthorized {
				t.Error(err)
			}
			results <- token
		}()
	}
	winners := 0
	for range cap(results) {
		if tok := <-results; tok != "" && s.Session(ctx, tok) {
			winners++
		}
	}
	if winners != 1 {
		t.Fatal("launch winners", winners)
	}
}

func TestF3LocalBoundaryAndLockedSigner(t *testing.T) {
	s := fixtureStore(t)
	const origin = "http://127.0.0.1:7331"
	h, err := NewHTTPHandler(s, origin, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	h.loopbackPeerUID = func(_, _ *net.TCPAddr) (int, bool, error) { return os.Getuid(), true, nil }
	post := func(ctx context.Context, body string) int {
		r := httptest.NewRequestWithContext(ctx, "POST", origin+"/api/v1/auth/local", strings.NewReader(body))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Fased-Local", "1")
		w := httptest.NewRecorder()
		h.localOwnerAPI(w, r)
		return w.Code
	}
	code, err := s.issueLocalLaunch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	remote := context.WithValue(t.Context(), remoteIdentityKey{}, tailnet.Identity{UserID: 7, NodeID: "remote", Login: "fixture@test"})
	if status := post(remote, `{"action":"exchange","code":"`+code+`"}`); status != 403 {
		t.Error("remote identity used local grant", status)
	}
	s.ConfigureCustodyUnavailable("locked fixture")
	if status := post(t.Context(), `{"action":"browser"}`); status != 403 {
		t.Error("locked signer browser", status)
	}
	if status := post(t.Context(), `{"action":"unlock-password","password":"fixture-only"}`); status != 503 {
		t.Error("locked signer unlock", status)
	}
	if claimed, err := s.Claimed(t.Context()); err != nil || claimed {
		t.Fatal("failed admission changed workspace", err)
	}
}
