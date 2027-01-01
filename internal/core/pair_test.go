package core

import (
	"bytes"
	"context"
	"encoding/json"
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

func TestPairingLifecycleSecurityAndCookieMode(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "fased")
	now := time.Unix(1_760_000_000, 0).UTC()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.now = func() time.Time { return now }

	if _, err := s.IssueClaimCode(t.Context()); err != nil {
		t.Fatal(err)
	}
	issued, err := s.IssuePairingCode(t.Context(), "MacBook Safari", 10*time.Minute)
	if err != nil || len(issued.Code) != 43 {
		t.Fatal(issued, err)
	}

	// Plaintext pairing code must never appear on disk in pairing.json.
	raw, err := os.ReadFile(filepath.Join(dir, pairingStateFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), issued.Code) {
		t.Fatal("plaintext pairing code leaked to disk")
	}

	// Setup HTTP handler configured as a remote Cloudflare proxy origin.
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "https://fased.example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	h.instanceLocation = "remote"
	h.remoteProxyTrust = true
	h.remoteTransport = "cloudflare"

	// Non-IPC HTTP cannot issue pairing codes or manage paired devices.
	for _, route := range []string{"/api/v1/auth/pair/issue", "/api/v1/auth/pair/manage"} {
		req := httptest.NewRequest(http.MethodPost, "https://fased.example.com"+route, strings.NewReader(`{}`))
		req.Host = "fased.example.com"
		req.Header.Set("Origin", "https://fased.example.com")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s admitted non-IPC caller: %d %s", route, w.Code, w.Body.String())
		}
	}

	// Plain HTTP proxy forwarding on publicHost is rejected.
	downgrade := httptest.NewRequest(http.MethodGet, "http://fased.example.com/api/v1/health", nil)
	downgrade.Host = "fased.example.com"
	wDown := httptest.NewRecorder()
	h.ServeHTTP(wDown, downgrade)
	if wDown.Code != http.StatusForbidden {
		t.Fatalf("proxy HTTP downgrade admitted: %d", wDown.Code)
	}

	// Auth state advertises pairingAvailable and passwordAvailable=false when unclaimed.
	stateReq := httptest.NewRequest(http.MethodGet, "https://fased.example.com/api/v1/auth/state", nil)
	stateReq.Host = "fased.example.com"
	stateReq.Header.Set("X-Forwarded-Proto", "https")
	wState := httptest.NewRecorder()
	h.ServeHTTP(wState, stateReq)
	if wState.Code != http.StatusOK || !strings.Contains(wState.Body.String(), `"pairingAvailable":true`) || !strings.Contains(wState.Body.String(), `"remoteTransport":"cloudflare"`) || !strings.Contains(wState.Body.String(), `"passwordAvailable":false`) {
		t.Fatalf("unexpected auth state: %d %s", wState.Code, wState.Body.String())
	}

	// Missing X-Fased-Pair header or cross-site Sec-Fetch-Site must fail.
	pairBody, _ := json.Marshal(map[string]string{"code": issued.Code})
	noHeader := httptest.NewRequest(http.MethodPost, "https://fased.example.com/api/v1/auth/pair", bytes.NewReader(pairBody))
	noHeader.Host = "fased.example.com"
	noHeader.Header.Set("Origin", "https://fased.example.com")
	noHeader.Header.Set("Content-Type", "application/json")
	noHeader.Header.Set("X-Forwarded-Proto", "https")
	wNoHdr := httptest.NewRecorder()
	h.ServeHTTP(wNoHdr, noHeader)
	if wNoHdr.Code != http.StatusForbidden {
		t.Fatalf("missing X-Fased-Pair admitted: %d", wNoHdr.Code)
	}

	crossSite := httptest.NewRequest(http.MethodPost, "https://fased.example.com/api/v1/auth/pair", bytes.NewReader(pairBody))
	crossSite.Host = "fased.example.com"
	crossSite.Header.Set("Origin", "https://fased.example.com")
	crossSite.Header.Set("Content-Type", "application/json")
	crossSite.Header.Set("X-Forwarded-Proto", "https")
	crossSite.Header.Set("X-Fased-Pair", "1")
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	wCross := httptest.NewRecorder()
	h.ServeHTTP(wCross, crossSite)
	if wCross.Code != http.StatusForbidden {
		t.Fatalf("cross-site pair admitted: %d", wCross.Code)
	}

	// Valid pairing exchange on proxy HTTPS must use cookie-only mode without leaking sessionToken.
	pairReq := httptest.NewRequest(http.MethodPost, "https://fased.example.com/api/v1/auth/pair", bytes.NewReader(pairBody))
	pairReq.Host = "fased.example.com"
	pairReq.Header.Set("Origin", "https://fased.example.com")
	pairReq.Header.Set("Content-Type", "application/json")
	pairReq.Header.Set("X-Forwarded-Proto", "https")
	pairReq.Header.Set("X-Fased-Pair", "1")
	pairReq.Header.Set("Sec-Fetch-Site", "same-origin")
	wPair := httptest.NewRecorder()
	h.ServeHTTP(wPair, pairReq)
	if wPair.Code != http.StatusOK {
		t.Fatalf("valid pair failed: %d %s", wPair.Code, wPair.Body.String())
	}
	var sessionResp struct {
		Authenticated bool   `json:"authenticated"`
		CSRFToken     string `json:"csrfToken"`
		SessionToken  string `json:"sessionToken"`
		SessionMode   string `json:"sessionMode"`
	}
	if err = json.Unmarshal(wPair.Body.Bytes(), &sessionResp); err != nil {
		t.Fatal(err)
	}
	if !sessionResp.Authenticated || sessionResp.CSRFToken == "" || sessionResp.SessionMode != "cookie" || sessionResp.SessionToken != "" {
		t.Fatalf("cookie-mode leaked sessionToken or invalid response: %+v", sessionResp)
	}
	var cookie1 *http.Cookie
	for _, ck := range wPair.Result().Cookies() {
		if ck.Name == hostSessionCookie {
			cookie1 = ck
			break
		}
	}
	if cookie1 == nil || !cookie1.HttpOnly || !cookie1.Secure || cookie1.SameSite != http.SameSiteStrictMode {
		t.Fatalf("expected HttpOnly; Secure; SameSite=Strict cookie, got %+v", cookie1)
	}

	// Single-use: replay of the exact same code fails even immediately.
	wReplay := httptest.NewRecorder()
	replayReq := httptest.NewRequest(http.MethodPost, "https://fased.example.com/api/v1/auth/pair", bytes.NewReader(pairBody))
	replayReq.Host = "fased.example.com"
	replayReq.Header.Set("Origin", "https://fased.example.com")
	replayReq.Header.Set("Content-Type", "application/json")
	replayReq.Header.Set("X-Forwarded-Proto", "https")
	replayReq.Header.Set("X-Fased-Pair", "1")
	h.ServeHTTP(wReplay, replayReq)
	if wReplay.Code != http.StatusUnauthorized {
		t.Fatalf("replayed code succeeded: %d", wReplay.Code)
	}

	// Unclaimed instance is now claimed with pairedOwnerSalt, keeping PRAGMA user_version == StateSchema and disabling password login.
	var schema int
	var salt []byte
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&schema); err != nil || schema != StateSchema {
		t.Fatalf("expected user_version %d, got %d (err=%v)", StateSchema, schema, err)
	}
	if err = s.db.QueryRow("SELECT password_salt FROM instance WHERE id=1").Scan(&salt); err != nil || !bytes.Equal(salt, pairedOwnerSalt) {
		t.Fatalf("unexpected salt after pair claim: %x %v", salt, err)
	}
	if _, err = s.Login(t.Context(), "anything-at-all"); err == nil {
		t.Fatal("password login allowed after pairing-only claim")
	}

	// Issue a second pairing code from the authenticated browser device.
	issueReq := httptest.NewRequest(http.MethodPost, "https://fased.example.com/api/v1/auth/pair/devices", strings.NewReader(`{"action":"issue","label":"Phone Browser"}`))
	issueReq.Host = "fased.example.com"
	issueReq.Header.Set("Origin", "https://fased.example.com")
	issueReq.Header.Set("Content-Type", "application/json")
	issueReq.Header.Set("X-Forwarded-Proto", "https")
	issueReq.Header.Set("X-CSRF-Token", sessionResp.CSRFToken)
	issueReq.AddCookie(cookie1)
	wIssue := httptest.NewRecorder()
	h.ServeHTTP(wIssue, issueReq)
	if wIssue.Code != http.StatusOK {
		t.Fatalf("authenticated device issue failed: %d %s", wIssue.Code, wIssue.Body.String())
	}
	var issued2 struct {
		ID   string `json:"id"`
		Code string `json:"code"`
		URL  string `json:"url"`
	}
	if err = json.Unmarshal(wIssue.Body.Bytes(), &issued2); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(issued2.URL, "https://fased.example.com/?instance="+s.instanceID+"#pair=") {
		t.Fatalf("unexpected pairing URL: %s", issued2.URL)
	}

	// Exchange second code from second browser.
	pair2Body, _ := json.Marshal(map[string]string{"code": issued2.Code})
	pair2Req := httptest.NewRequest(http.MethodPost, "https://fased.example.com/api/v1/auth/pair", bytes.NewReader(pair2Body))
	pair2Req.Host = "fased.example.com"
	pair2Req.Header.Set("Origin", "https://fased.example.com")
	pair2Req.Header.Set("Content-Type", "application/json")
	pair2Req.Header.Set("X-Forwarded-Proto", "https")
	pair2Req.Header.Set("X-Fased-Pair", "1")
	wPair2 := httptest.NewRecorder()
	h.ServeHTTP(wPair2, pair2Req)
	if wPair2.Code != http.StatusOK {
		t.Fatalf("second pair failed: %d %s", wPair2.Code, wPair2.Body.String())
	}
	var cookie2 *http.Cookie
	for _, ck := range wPair2.Result().Cookies() {
		if ck.Name == hostSessionCookie {
			cookie2 = ck
			break
		}
	}
	if cookie2 == nil {
		t.Fatal("missing cookie2")
	}

	// List devices as device 1 and verify both devices show up, with device 1 marked Current.
	listReq := httptest.NewRequest(http.MethodGet, "https://fased.example.com/api/v1/auth/pair/devices", nil)
	listReq.Host = "fased.example.com"
	listReq.Header.Set("X-Forwarded-Proto", "https")
	listReq.AddCookie(cookie1)
	wList := httptest.NewRecorder()
	h.ServeHTTP(wList, listReq)
	if wList.Code != http.StatusOK {
		t.Fatalf("list devices failed: %d %s", wList.Code, wList.Body.String())
	}
	var listResp struct {
		Devices []PairedDevice `json:"devices"`
		Current string         `json:"current"`
	}
	if err = json.Unmarshal(wList.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Devices) != 2 || listResp.Current == "" {
		t.Fatalf("expected 2 devices, got %+v", listResp)
	}
	var dev2ID string
	for _, d := range listResp.Devices {
		if d.ID != listResp.Current {
			dev2ID = d.ID
		}
	}
	if dev2ID == "" {
		t.Fatal("missing second device ID")
	}

	// Cannot revoke own current device via revoke; use sign out instead.
	selfRevoke := httptest.NewRequest(http.MethodPost, "https://fased.example.com/api/v1/auth/pair/devices", strings.NewReader(`{"action":"revoke","deviceId":"`+listResp.Current+`"}`))
	selfRevoke.Host = "fased.example.com"
	selfRevoke.Header.Set("Origin", "https://fased.example.com")
	selfRevoke.Header.Set("Content-Type", "application/json")
	selfRevoke.Header.Set("X-Forwarded-Proto", "https")
	selfRevoke.Header.Set("X-CSRF-Token", sessionResp.CSRFToken)
	selfRevoke.AddCookie(cookie1)
	wSelf := httptest.NewRecorder()
	h.ServeHTTP(wSelf, selfRevoke)
	if wSelf.Code != http.StatusBadRequest {
		t.Fatalf("self revoke should fail: %d", wSelf.Code)
	}

	// Revoke device 2; device 2 session immediately stops authenticating.
	revReq := httptest.NewRequest(http.MethodPost, "https://fased.example.com/api/v1/auth/pair/devices", strings.NewReader(`{"action":"revoke","deviceId":"`+dev2ID+`"}`))
	revReq.Host = "fased.example.com"
	revReq.Header.Set("Origin", "https://fased.example.com")
	revReq.Header.Set("Content-Type", "application/json")
	revReq.Header.Set("X-Forwarded-Proto", "https")
	revReq.Header.Set("X-CSRF-Token", sessionResp.CSRFToken)
	revReq.AddCookie(cookie1)
	wRev := httptest.NewRecorder()
	h.ServeHTTP(wRev, revReq)
	if wRev.Code != http.StatusOK {
		t.Fatalf("revoke failed: %d %s", wRev.Code, wRev.Body.String())
	}

	check2 := httptest.NewRequest(http.MethodGet, "https://fased.example.com/api/v1/setup", nil)
	check2.Host = "fased.example.com"
	check2.Header.Set("X-Forwarded-Proto", "https")
	check2.AddCookie(cookie2)
	wCheck2 := httptest.NewRecorder()
	h.ServeHTTP(wCheck2, check2)
	if wCheck2.Code != http.StatusUnauthorized {
		t.Fatalf("revoked device session remained active: %d", wCheck2.Code)
	}

	// Sign out device 1 removes its paired device record and invalidates cookie1.
	logoutReq := httptest.NewRequest(http.MethodPost, "https://fased.example.com/api/v1/auth/logout", strings.NewReader(`{}`))
	logoutReq.Host = "fased.example.com"
	logoutReq.Header.Set("Origin", "https://fased.example.com")
	logoutReq.Header.Set("Content-Type", "application/json")
	logoutReq.Header.Set("X-Forwarded-Proto", "https")
	logoutReq.Header.Set("X-CSRF-Token", sessionResp.CSRFToken)
	logoutReq.AddCookie(cookie1)
	wLogout := httptest.NewRecorder()
	h.ServeHTTP(wLogout, logoutReq)
	if wLogout.Code != http.StatusOK {
		t.Fatalf("logout failed: %d", wLogout.Code)
	}
	devicesAfter, _, err := s.ListPairedDevices(t.Context(), "")
	if err != nil || len(devicesAfter) != 0 {
		t.Fatalf("expected 0 devices after revoke+logout, got %+v (%v)", devicesAfter, err)
	}

	// Expired pairing code must be rejected cleanly.
	expired, err := s.IssuePairingCode(t.Context(), "Old", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	if _, _, err = s.ExchangePairingCode(t.Context(), expired.Code, "", "Browser", "cloudflare", ""); err == nil {
		t.Fatal("expired pairing code accepted")
	}
}

func TestPairingRateLimitAndPasswordPreservationAndTailscaleBinding(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "fased")
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Claim instance with an owner password first; pairing must preserve it.
	claim, err := s.IssueClaimCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Claim(t.Context(), claim.Code, "existing-owner-password-12"); err != nil {
		t.Fatal(err)
	}
	issued, err := s.IssuePairingCode(t.Context(), "Backup", 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "https://node.tail-test.ts.net", nil)
	if err != nil {
		t.Fatal(err)
	}
	h.instanceLocation = "remote"
	h.remoteIngress = true
	h.remoteTransport = "tailscale"

	// Over Tailscale, pair binds to NodeID and denies replay from a different NodeID.
	idA := tailnet.Identity{UserID: 99, NodeID: "node-alpha", Login: "owner@test"}
	idB := tailnet.Identity{UserID: 99, NodeID: "node-beta", Login: "owner@test"}
	tok, _, err := s.ExchangePairingCode(t.Context(), issued.Code, "Phone", "", "tailscale", idA.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	reqA := httptest.NewRequest("GET", "https://node.tail-test.ts.net/api/v1/setup", nil).WithContext(context.WithValue(t.Context(), remoteIdentityKey{}, idA))
	if !h.ownerSession(reqA, tok) {
		t.Fatal("Tailscale paired node denied")
	}
	reqB := httptest.NewRequest("GET", "https://node.tail-test.ts.net/api/v1/setup", nil).WithContext(context.WithValue(t.Context(), remoteIdentityKey{}, idB))
	if h.ownerSession(reqB, tok) {
		t.Fatal("Tailscale paired token accepted from wrong node")
	}

	// Original owner password remains fully functional after pairing.
	if _, err = s.Login(t.Context(), "existing-owner-password-12"); err != nil {
		t.Fatalf("existing password broken by pairing: %v", err)
	}

	// Rate limit check on /api/v1/auth/pair (8 attempts per minute per peer).
	sshH, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	sshH.instanceLocation = "remote"
	sshH.remoteTransport = "ssh"
	for i := 0; i < 8; i++ {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/api/v1/auth/pair", strings.NewReader(`{"code":"bad"}`))
		r.Host = "127.0.0.1:7331"
		r.RemoteAddr = "127.0.0.1:51000"
		r.Header.Set("Origin", "http://127.0.0.1:7331")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Fased-Pair", "1")
		w := httptest.NewRecorder()
		sshH.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d returned %d", i, w.Code)
		}
	}
	r9 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/api/v1/auth/pair", strings.NewReader(`{"code":"bad"}`))
	r9.Host = "127.0.0.1:7331"
	r9.RemoteAddr = "127.0.0.1:51000"
	r9.Header.Set("Origin", "http://127.0.0.1:7331")
	r9.Header.Set("Content-Type", "application/json")
	r9.Header.Set("X-Fased-Pair", "1")
	w9 := httptest.NewRecorder()
	sshH.ServeHTTP(w9, r9)
	if w9.Code != http.StatusTooManyRequests {
		t.Fatalf("9th attempt was not rate-limited: %d", w9.Code)
	}
}

func TestConfigureConnectionWithTransportModes(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "https://fased.example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())

	if err = srv.ConfigureConnectionWithTransport("remote", "tailscale"); err == nil {
		t.Fatal("non-.ts.net origin accepted for tailscale transport")
	}
	if err = srv.ConfigureConnectionWithTransport("remote", "ssh"); err == nil {
		t.Fatal("--public-origin accepted with ssh transport")
	}
	if err = srv.ConfigureConnectionWithTransport("remote", "cloudflare"); err != nil {
		t.Fatalf("cloudflare transport rejected: %v", err)
	}
	data, err := ReadPrivateFile(filepath.Join(dir, "endpoint.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ep Endpoint
	if err = json.Unmarshal(data, &ep); err != nil {
		t.Fatal(err)
	}
	if ep.PublicOrigin != "https://fased.example.com" || ep.RemoteTransport != "cloudflare" {
		t.Fatalf("endpoint.json missing remote transport metadata: %+v", ep)
	}

	sshDir := fixtureDir(t)
	sshSrv, err := Start(t.Context(), sshDir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sshSrv.Close(context.Background())
	if err = sshSrv.ConfigureConnectionWithTransport("remote", "cloudflare"); err == nil {
		t.Fatal("cloudflare accepted without public-origin")
	}
	if err = sshSrv.ConfigureConnectionWithTransport("remote", "ssh"); err != nil {
		t.Fatalf("ssh transport failed: %v", err)
	}
}

func TestFirstTailscalePairDevices(t *testing.T) {
	ctx := t.Context()
	dir := fixtureDir(t)
	open := func() (*Store, *HTTPHandler) {
		t.Helper()
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "https://vps.tail-test.ts.net", nil)
		if err != nil {
			t.Fatal(err)
		}
		h.instanceLocation, h.remoteIngress, h.remoteTransport = "remote", true, "tailscale"
		return s, h
	}
	s, h := open()
	restart := func() {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s, h = open()
	}
	id := tailnet.Identity{UserID: 99, NodeID: "first", Login: "owner@test"}
	ctx = context.WithValue(ctx, remoteIdentityKey{}, id)
	code, err := s.IssuePairingCode(ctx, "Browser", DefaultPairingLifetime)
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := s.ExchangePairingCode(ctx, code.Code, "Browser", "", "tailscale", id.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	devices := func(want int) {
		req := httptest.NewRequestWithContext(ctx, "GET", "https://vps.tail-test.ts.net/api/v1/auth/devices", nil)
		req.AddCookie(&http.Cookie{Name: hostSessionCookie, Value: tok})
		w := httptest.NewRecorder()
		h.remoteDevicesAPI(w, req)
		var out struct {
			Devices []tailnet.Identity
			Current string
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Devices == nil || len(out.Devices) != want || out.Current != id.NodeID || (want == 1 && out.Devices[0].NodeID != id.NodeID) {
			t.Errorf("expected array with %d current devices, status %d, got %s", want, w.Code, w.Body)
		}
	}
	devices(0)
	other := id
	other.NodeID = "different"
	if err = s.setLocalOwnerPasswordKeeping(context.WithValue(ctx, remoteIdentityKey{}, other), "first-password-123", tokenHash(tok)); err != ErrUnauthorized {
		t.Fatal("unpaired node must not enroll")
	}
	devices(0)
	if err = s.setLocalOwnerPasswordKeeping(ctx, "first-password-123", tokenHash(tok)); err != nil {
		t.Fatal(err)
	}
	devices(1)
	invite, _, err := s.changeRemoteDevicesWithRevoked(ctx, id, "invite", "")
	if err != nil {
		t.Fatal(err)
	}
	secondCtx := context.WithValue(t.Context(), remoteIdentityKey{}, other)
	second, err := s.remoteSession(secondCtx, other, invite, "")
	if err != nil {
		t.Fatal(err)
	}
	devices(2)
	restart()
	devices(2)
	reconnected, err := s.remoteSession(secondCtx, other, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.changeRemoteDevicesWithRevoked(ctx, id, "revoke", other.NodeID); err != nil {
		t.Fatal(err)
	}
	devices(1)
	if s.Session(secondCtx, second) || s.Session(secondCtx, reconnected) {
		t.Fatal("removed device retained a session")
	}
	restart()
	devices(1)
	if _, err := s.remoteSession(secondCtx, other, "", ""); err != ErrUnauthorized {
		t.Fatal("removed device reconnected without a new invitation")
	}
	fresh, _, err := s.changeRemoteDevicesWithRevoked(ctx, id, "invite", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.remoteSession(secondCtx, other, fresh, ""); err != nil {
		t.Fatal(err)
	}
	devices(2)
}

func TestSignerEnrollmentRecovery(t *testing.T) {
	ctx := context.WithValue(t.Context(), remoteIdentityKey{}, tailnet.Identity{UserID: 19, NodeID: "first", Login: "owner@test"})
	dir := fixtureDir(t)
	signerDir := t.TempDir()
	sock := filepath.Join(signerDir, "s")
	cfg := custody.Config{DataDir: signerDir, DaemonMode: true, FixtureMode: true, FastKDF: true, RequireOwnerAuth: true, OwnerBootstrapTokenFile: filepath.Join(signerDir, "owner-bootstrap.token")}
	bootstrap := filepath.Join(dir, "signer-bootstrap.token")
	start := func() (*Store, *HTTPHandler, func()) {
		svc, err := custody.NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		server, err := custody.StartSocketServerAt(svc, sock, os.Getuid(), 0600)
		if err != nil {
			t.Fatal(err)
		}
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		s.ConfigureCustodySocket(sock)
		s.ConfigureCustodyBootstrapTokenFile(bootstrap)
		h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "https://vps.tail-test.ts.net", nil)
		if err != nil {
			t.Fatal(err)
		}
		h.instanceLocation = "remote"
		h.remoteTransport = "tailscale"
		h.remoteIngress = true
		return s, h, func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
			if err := server.Close(ctx); err != nil {
				t.Error(err)
			}
			if err := svc.Close(); err != nil {
				t.Error(err)
			}
		}
	}
	if err := os.WriteFile(cfg.OwnerBootstrapTokenFile, []byte(strings.Repeat("ab", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	s, h, stop := start()
	defer func() { stop() }()
	if err := os.WriteFile(bootstrap, []byte(strings.Repeat("ab", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	issued, err := s.IssuePairingCode(ctx, "Browser", DefaultPairingLifetime)
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := s.ExchangePairingCode(ctx, issued.Code, "Browser", "", "tailscale", "first")
	if err != nil {
		t.Fatal(err)
	}
	set := func(pw string) int {
		req := httptest.NewRequestWithContext(ctx, "POST", "https://vps.tail-test.ts.net/api/v1/auth/password", strings.NewReader(`{"password":"`+pw+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://vps.tail-test.ts.net")
		req.Header.Set("X-CSRF-Token", s.CSRFToken(tok))
		req.AddCookie(&http.Cookie{Name: hostSessionCookie, Value: tok})
		w := httptest.NewRecorder()
		h.ownerPasswordAPI(w, req)
		return w.Code
	}
	const original = "fixture-original-password"
	if _, err = s.db.ExecContext(ctx, "CREATE TEMP TRIGGER fail_setup BEFORE UPDATE OF password_hash ON instance BEGIN SELECT RAISE(ABORT,'interrupted setup'); END"); err != nil {
		t.Fatal(err)
	}
	if code := set(original); code != http.StatusServiceUnavailable {
		t.Fatalf("interrupted setup: want 503, got %d", code)
	}
	pending := func() {
		c, e := s.custodyBackend()
		if e != nil {
			t.Fatal(e)
		}
		if has, e := c.HasOwnerAuth(ctx); e != nil || !has {
			t.Fatalf("expected enrolled signer: %v", e)
		}
		if has, e := s.hasPassword(ctx); e != nil || has {
			t.Fatal("Core password must remain unset")
		}
		if o, e := readRemoteOwner(ctx, s.db); e != nil || o.UserID != 0 {
			t.Fatal("device registration not rolled back")
		}
		for _, path := range []string{bootstrap, cfg.OwnerBootstrapTokenFile} {
			if _, e := os.Stat(path); !os.IsNotExist(e) {
				t.Fatal("bootstrap should be consumed")
			}
		}
	}
	pending()
	stop()
	s, h, stop = start()
	pending()
	if code := set("different-fixture-password"); code != http.StatusForbidden {
		t.Fatalf("different retry password: want 403, got %d", code)
	}
	pending()
	if code := set(original); code != 200 {
		t.Fatalf("matching retry: %d", code)
	}
	stop()
	s, h, stop = start()
	if err = s.VerifyOwnerPassword(ctx, original); err != nil {
		t.Fatal(err)
	}
	if owner, e := readRemoteOwner(ctx, s.db); e != nil || len(owner.Devices) != 1 || owner.Devices[0].NodeID != "first" {
		t.Fatal("first device did not persist")
	}
	if code := set(original); code != 409 {
		t.Fatalf("duplicate enrollment: %d", code)
	}
}

func TestStageCAuditPairingActivity(t *testing.T) {
	ctx := t.Context()
	s, err := OpenStore(filepath.Join(t.TempDir(), "fased"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Unix(1760000000, 0)
	s.now = func() time.Time { return now }
	exchange := func() (string, error) {
		code, err := s.IssuePairingCode(ctx, "Browser", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		token, _, err := s.ExchangePairingCode(ctx, code.Code, "Browser", "", "cloudflare", "")
		return token, err
	}
	token, err := exchange()
	if err != nil {
		t.Fatal(err)
	}
	var seen int64
	if err = s.db.QueryRowContext(ctx, "SELECT last_seen_at FROM session_activity WHERE token_hash=?", tokenHash(token)).Scan(&seen); err != nil || seen != now.Unix() {
		t.Errorf("activity at issuance = %d, %v", seen, err)
	}
	if _, err = s.db.ExecContext(ctx, "CREATE TRIGGER deny_activity BEFORE INSERT ON session_activity BEGIN SELECT RAISE(ABORT,'activity unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	if tok, err := exchange(); err == nil || tok != "" {
		t.Error("session issued without activity")
	}
	var count int
	if err = s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions").Scan(&count); err != nil || count != 1 {
		t.Errorf("sessions after failed issuance = %d, %v", count, err)
	}
}

func TestStageCAuditPairingPublishFailure(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "fased")
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	issue := func() string {
		code, err := s.IssuePairingCode(ctx, "Browser", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return code.Code
	}
	exchange := func(code string) error {
		_, _, err := s.ExchangePairingCode(ctx, code, "Browser", "", "cloudflare", "")
		return err
	}
	code := issue()
	path := filepath.Join(dir, pairingStateFile)
	// Replace the destination only after the single-use code has been consumed.
	now := s.now
	blocked := false
	s.now = func() time.Time {
		if !blocked {
			st, err := s.loadPairingStateLocked()
			if err != nil {
				t.Fatal(err)
			}
			if len(st.Codes) == 0 {
				if err = os.Rename(path, path+".consumed"); err != nil {
					t.Fatal(err)
				}
				if err = os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
				blocked = true
			}
		}
		return now()
	}
	err = exchange(code)
	s.now = now
	if !blocked || err == nil {
		t.Fatal("device publication failure not observed")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path+".consumed", path); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions").Scan(&n); err != nil || n != 0 {
		t.Errorf("sessions after failure = %d, %v", n, err)
	}
	if exchange(code) == nil {
		t.Fatal("consumed code accepted")
	}
	if err = exchange(issue()); err != nil {
		t.Fatal(err)
	}
}

func TestD5PairedDeviceRemovalRetry(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	code, err := s.IssuePairingCode(ctx, "test", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	tok, device, err := s.ExchangePairingCode(ctx, code.Code, "test", "", "cloudflare", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("CREATE TRIGGER hold_revoke BEFORE DELETE ON session_activity BEGIN SELECT RAISE(ABORT,'fixture'); END"); err != nil {
		t.Fatal(err)
	}
	if err = s.RevokePairedDevice(ctx, device.ID); err == nil || !s.Session(ctx, tok) {
		t.Fatal("partial device removal", err)
	}
	if _, err = s.db.Exec("DROP TRIGGER hold_revoke"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"sessions", "session_activity"} {
		if _, err = s.db.Exec("CREATE TRIGGER hold_revoke BEFORE DELETE ON " + table + " BEGIN SELECT RAISE(IGNORE); END"); err != nil {
			t.Fatal(err)
		}
		if err = s.RevokePairedDevice(ctx, device.ID); err == nil || !s.Session(ctx, tok) {
			t.Fatalf("reported or committed partial revocation on %s: %v", table, err)
		}
		if _, err = s.db.Exec("DROP TRIGGER hold_revoke"); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.RevokePairedDevice(ctx, device.ID); err != nil || s.Session(ctx, tok) {
		t.Fatal("device removal retry", err)
	}
	var n int
	if err = s.db.QueryRow("SELECT COUNT(*) FROM session_activity WHERE token_hash=?", tokenHash(tok)).Scan(&n); err != nil || n != 0 {
		t.Fatal("orphaned activity", err)
	}
}

func issueF1(t *testing.T, s *Store) string {
	t.Helper()
	c, err := s.IssuePairingCode(t.Context(), " Work\t laptop ", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return c.Code
}

func TestF1CanceledPairing(t *testing.T) {
	s := fixtureStore(t)
	code := issueF1(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.IssuePairingCode(ctx, "", 0); err != context.Canceled {
		t.Error("canceled issue", err)
	}
	if _, _, err := s.ExchangePairingCode(ctx, code, "", "", "ssh", ""); err != context.Canceled {
		t.Error("canceled exchange", err)
	}
	if _, _, err := s.ExchangePairingCode(t.Context(), code, "", "", "ssh", ""); err != nil {
		t.Fatal("cancellation consumed grant", err)
	}
}

func TestF1PairingReadFailure(t *testing.T) {
	s := fixtureStore(t)
	token, device, err := s.ExchangePairingCode(t.Context(), issueF1(t, s), "", "", "ssh", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err = s.ListPairedDevices(ctx, token); err != context.Canceled {
		t.Error("canceled list", err)
	}
	if _, err = s.db.Exec("ALTER TABLE session_activity RENAME TO unavailable_activity"); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.ListPairedDevices(t.Context(), token); err == nil {
		t.Error("activity read error hidden")
	}
	if _, err = s.db.Exec("ALTER TABLE unavailable_activity RENAME TO session_activity"); err != nil {
		t.Fatal(err)
	}
	if list, id, err := s.ListPairedDevices(t.Context(), token); err != nil || len(list) != 1 || id != device.ID {
		t.Fatal("lost device after read failure", err)
	}
}

func TestF1ConcurrentPairingRestart(t *testing.T) {
	s := fixtureStore(t)
	code := issueF1(t, s)
	results := make(chan string, 6)
	for range cap(results) {
		go func() {
			token, _, err := s.ExchangePairingCode(t.Context(), code, "\n", "Fallback", "tailscale", "node")
			if err != nil && err != ErrUnauthorized {
				t.Error(err)
			}
			results <- token
		}()
	}
	winner := ""
	for range cap(results) {
		if tok := <-results; tok != "" {
			if winner != "" {
				t.Error("multiple winners")
			}
			winner = tok
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = reopenFixtureStore(t, s.dir)
	if _, _, err := s.ExchangePairingCode(t.Context(), code, "", "", "tailscale", "node"); err != ErrUnauthorized {
		t.Fatal("grant replayed", err)
	}
	hash := tokenHash(winner)
	if !s.matchPairedSessionNode(hash, "node") || s.matchPairedSessionNode(hash, "other") {
		t.Fatal("wrong binding after restart")
	}
	if list, _, err := s.ListPairedDevices(t.Context(), winner); err != nil || len(list) != 1 || !list[0].Current || list[0].Label != "Work laptop" {
		t.Fatal("invalid device", err)
	}
}

func TestF1PairingCapacityAndScopedRevocation(t *testing.T) {
	s := fixtureStore(t)
	var first, last string
	for i := range 33 {
		token, _, err := s.ExchangePairingCode(t.Context(), issueF1(t, s), "", "", "ssh", "")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = token
		}
		last = token
	}
	if list, _, err := s.ListPairedDevices(t.Context(), last); err != nil || len(list) != 32 || s.Session(t.Context(), first) {
		t.Fatal("capacity eviction", err)
	}
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	paired, end := context.WithCancel(t.Context())
	defer end()
	other, stop := context.WithCancel(t.Context())
	defer stop()
	defer h.registerSessionStream(tokenHash(last), end)()
	defer h.registerSessionStream("unrelated", stop)()
	r := httptest.NewRequest("POST", "http://127.0.0.1:7331/api/v1/auth/pair/manage", strings.NewReader(`{"action":"revoke-all"}`))
	r.Header.Set("Origin", "http://127.0.0.1:7331")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.pairManageAPI(w, r.WithContext(context.WithValue(r.Context(), privateIPCKey{}, true)))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"revoked":32`) || s.Session(t.Context(), last) || paired.Err() == nil {
		t.Fatal("revoke-all", w.Code, w.Body.String())
	}
	if other.Err() != nil {
		t.Fatal("unrelated stream disconnected")
	}
}
