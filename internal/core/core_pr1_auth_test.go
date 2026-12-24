package core

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
)

func buildCOSEES256Test(pub *ecdsa.PublicKey) []byte {
	x := make([]byte, 32)
	y := make([]byte, 32)
	pub.X.FillBytes(x)
	pub.Y.FillBytes(y)
	var b []byte
	b = append(b, 0xa5)
	b = append(b, 0x01, 0x02)
	b = append(b, 0x03, 0x26)
	b = append(b, 0x20, 0x01)
	b = append(b, 0x21, 0x58, 0x20)
	b = append(b, x...)
	b = append(b, 0x22, 0x58, 0x20)
	b = append(b, y...)
	return b
}

func buildAttestationTest(rpID string, credID, cosePub []byte) string {
	rpHash := sha256.Sum256([]byte(rpID))
	var authData []byte
	authData = append(authData, rpHash[:]...)
	authData = append(authData, 0x01|0x04|0x40) // UP|UV|AT
	authData = append(authData, 0, 0, 0, 1)
	authData = append(authData, make([]byte, 16)...)
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(len(credID)))
	authData = append(authData, lenBuf[:]...)
	authData = append(authData, credID...)
	authData = append(authData, cosePub...)

	var att []byte
	att = append(att, 0xa1)
	att = append(att, 0x68)
	att = append(att, []byte("authData")...)
	if len(authData) < 256 {
		att = append(att, 0x58, byte(len(authData)))
	} else {
		att = append(att, 0x59, byte(len(authData)>>8), byte(len(authData)))
	}
	att = append(att, authData...)
	return base64.RawURLEncoding.EncodeToString(att)
}

func TestCorePR1PasswordRotateSessionsLockAndPasskeyLogin(t *testing.T) {
	t.Setenv("FASED_FAST_TEST_KDF", "1")
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "state")
	if err := EnsurePrivateDirectory(dir); err != nil {
		t.Fatalf("EnsurePrivateDirectory: %v", err)
	}
	signerDir := t.TempDir()

	svc, err := custody.NewService(custody.Config{
		DataDir:             signerDir,
		FastKDF:             true,
		AllowInsecureDevKEK: true,
		MinOwnerPassChars:   6,
	})
	if err != nil {
		t.Fatalf("custody.NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	sockPath := filepath.Join(t.TempDir(), "app.sock")
	ownerSockPath := filepath.Join(t.TempDir(), "owner.sock")
	srv, err := custody.StartSocketServerAt(svc, sockPath, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	defer func() { _ = srv.Close(ctx) }()
	ownerSrv, err := custody.StartOwnerSocketServerAt(svc, ownerSockPath, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartOwnerSocketServerAt: %v", err)
	}
	defer func() { _ = ownerSrv.Close(ctx) }()

	store, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer func() { _ = store.Close() }()
	store.ConfigureCustodySocket(sockPath)
	store.ConfigureCustodyOwnerSocket(ownerSockPath)

	h, err := NewHTTPHandler(store, "http://127.0.0.1:7331", "", nil)
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}

	const origin = "http://localhost:7331"
	const host = "localhost:7331"

	doReq := func(method, path, token, csrf string, body any, extra map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, "http://"+host+path, bytes.NewReader(raw))
		req.Host = host
		req.RemoteAddr = "127.0.0.1:45123"
		req.Header.Set("Origin", origin)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		for k, v := range extra {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Claim workspace + enroll owner password into Core and Signer via owner socket.
	cc, err := store.IssueClaimCode(ctx)
	if err != nil {
		t.Fatalf("IssueClaimCode: %v", err)
	}
	origPass := "OwnerPass-Initial-1!"
	wClaim := doReq(http.MethodPost, "/api/v1/auth/claim", "", "", map[string]string{
		"code":     cc.Code,
		"password": origPass,
	}, nil)
	if wClaim.Code != 200 {
		t.Fatalf("claim failed: %d %s", wClaim.Code, wClaim.Body.String())
	}
	var claimResp struct {
		SessionToken string `json:"sessionToken"`
		CSRFToken    string `json:"csrfToken"`
	}
	_ = json.Unmarshal(wClaim.Body.Bytes(), &claimResp)
	tok1, csrf1 := claimResp.SessionToken, claimResp.CSRFToken

	// Create a second session (simulating another browser tab/device).
	tok2, err := store.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession 2: %v", err)
	}

	// 1. Active sessions listing shows both sessions.
	wSess := doReq(http.MethodGet, "/api/v1/auth/sessions", tok1, "", nil, nil)
	if wSess.Code != 200 {
		t.Fatalf("GET sessions: %d %s", wSess.Code, wSess.Body.String())
	}
	var sessResp struct {
		Sessions []ActiveSessionView `json:"sessions"`
		Count    int                 `json:"count"`
	}
	_ = json.Unmarshal(wSess.Body.Bytes(), &sessResp)
	if sessResp.Count != 2 {
		t.Fatalf("expected 2 active sessions, got %d (%+v)", sessResp.Count, sessResp.Sessions)
	}

	// 2. Wrong current password on /auth/password/change fails with 403 and preserves password.
	wBadChange := doReq(http.MethodPost, "/api/v1/auth/password/change", tok1, csrf1, map[string]string{
		"currentPassword": "wrong-password-123",
		"newPassword":     "OwnerPass-Rotated-2!",
	}, nil)
	if wBadChange.Code != 403 {
		t.Fatalf("expected 403 on wrong current password, got %d %s", wBadChange.Code, wBadChange.Body.String())
	}

	// 3. Valid /auth/password/change rotates BOTH Core and Signer atomically and revokes tok2.
	newPass := "OwnerPass-Rotated-2!"
	wChange := doReq(http.MethodPost, "/api/v1/auth/password/change", tok1, csrf1, map[string]string{
		"currentPassword": origPass,
		"newPassword":     newPass,
	}, nil)
	if wChange.Code != 200 {
		t.Fatalf("password change failed: %d %s", wChange.Code, wChange.Body.String())
	}
	if store.Session(ctx, tok2) {
		t.Fatal("expected other session tok2 to be revoked on password change")
	}
	if !store.Session(ctx, tok1) {
		t.Fatal("expected caller session tok1 to remain valid after password change")
	}

	// Verify signer rejects old password and accepts new password.
	if _, _, err := svc.AuthorizeOwnerAction(ctx, origPass, "passkey-register", "*"); !errors.Is(err, custody.ErrWrongPassword) {
		t.Fatalf("expected signer to reject old password after rotation, got %v", err)
	}
	if _, _, err := svc.AuthorizeOwnerAction(ctx, newPass, "passkey-register", "*"); err != nil {
		t.Fatalf("expected signer to accept rotated password, got %v", err)
	}

	// 4. Single-step-up Passkey registration (no duplicate step-up needed for /register/finish!).
	wStep := doReq(http.MethodPost, "/api/v1/auth/step-up", tok1, csrf1, map[string]string{
		"password": newPass,
		"action":   "passkey-register",
		"walletId": "*",
	}, nil)
	if wStep.Code != 200 {
		t.Fatalf("step-up failed: %d %s", wStep.Code, wStep.Body.String())
	}
	var stepResp struct {
		StepUpToken string `json:"stepUpToken"`
	}
	_ = json.Unmarshal(wStep.Body.Bytes(), &stepResp)

	wRegBegin := doReq(http.MethodPost, "/api/v1/auth/passkeys/register/begin", tok1, csrf1, map[string]string{
		"label": "Test Key",
	}, map[string]string{"X-Fased-Step-Up": stepResp.StepUpToken})
	if wRegBegin.Code != 200 {
		t.Fatalf("passkey register/begin failed: %d %s", wRegBegin.Code, wRegBegin.Body.String())
	}
	var regOpts custody.PasskeyRegisterOptions
	_ = json.Unmarshal(wRegBegin.Body.Bytes(), &regOpts)

	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	credID := []byte("cred-pr1-login-0001")
	credIDB64 := base64.RawURLEncoding.EncodeToString(credID)
	cdRegRaw, _ := json.Marshal(map[string]any{
		"type":      "webauthn.create",
		"challenge": regOpts.Challenge,
		"origin":    origin,
	})
	wRegFinish := doReq(http.MethodPost, "/api/v1/auth/passkeys/register/finish", tok1, csrf1, map[string]string{
		"challenge":         regOpts.Challenge,
		"label":             "Test Key",
		"credentialId":      credIDB64,
		"clientDataJSON":    base64.RawURLEncoding.EncodeToString(cdRegRaw),
		"attestationObject": buildAttestationTest("localhost", credID, buildCOSEES256Test(&ecPriv.PublicKey)),
	}, nil)
	if wRegFinish.Code != 200 {
		t.Fatalf("single-step-up passkey register/finish failed: %d %s", wRegFinish.Code, wRegFinish.Body.String())
	}

	// 5. Lock session without unpairing + verify passkeyLoginAvailable in /auth/state.
	wLock := doReq(http.MethodPost, "/api/v1/auth/lock", tok1, csrf1, map[string]any{}, nil)
	if wLock.Code != 200 {
		t.Fatalf("POST /auth/lock failed: %d %s", wLock.Code, wLock.Body.String())
	}
	if store.Session(ctx, tok1) {
		t.Fatal("expected tok1 to be invalidated after /auth/lock")
	}

	wState := doReq(http.MethodGet, "/api/v1/auth/state", "", "", nil, nil)
	if wState.Code != 200 {
		t.Fatalf("GET /auth/state failed: %d", wState.Code)
	}
	var stateResp map[string]any
	_ = json.Unmarshal(wState.Body.Bytes(), &stateResp)
	if stateResp["passkeyLoginAvailable"] != true {
		t.Fatalf("expected passkeyLoginAvailable=true, got %+v", stateResp)
	}

	// 6. Unlock with Passkey via /api/v1/auth/passkey/login/{begin,finish}.
	wPKBegin := doReq(http.MethodPost, "/api/v1/auth/passkey/login/begin", "", "", map[string]any{}, nil)
	if wPKBegin.Code != 200 {
		t.Fatalf("passkey login/begin failed: %d %s", wPKBegin.Code, wPKBegin.Body.String())
	}
	var assertOpts custody.PasskeyAssertOptions
	_ = json.Unmarshal(wPKBegin.Body.Bytes(), &assertOpts)

	assertion := func(challenge string, count byte) map[string]string {
		t.Helper()
		cdAssertRaw, _ := json.Marshal(map[string]any{
			"type":      "webauthn.get",
			"challenge": challenge,
			"origin":    origin,
		})
		cdHash := sha256.Sum256(cdAssertRaw)
		rpHash := sha256.Sum256([]byte("localhost"))
		var authData []byte
		authData = append(authData, rpHash[:]...)
		authData = append(authData, 0x01|0x04) // UP|UV
		authData = append(authData, 0, 0, 0, count)
		signedPayload := append(append([]byte(nil), authData...), cdHash[:]...)
		digest := sha256.Sum256(signedPayload)
		sigASN1, err := ecdsa.SignASN1(rand.Reader, ecPriv, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		return map[string]string{
			"challenge":         challenge,
			"credentialId":      credIDB64,
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(cdAssertRaw),
			"authenticatorData": base64.RawURLEncoding.EncodeToString(authData),
			"signature":         base64.RawURLEncoding.EncodeToString(sigASN1),
		}
	}
	wPKFinish := doReq(http.MethodPost, "/api/v1/auth/passkey/login/finish", "", "", assertion(assertOpts.Challenge, 2), nil)
	if wPKFinish.Code != 200 {
		t.Fatalf("passkey login/finish failed: %d %s", wPKFinish.Code, wPKFinish.Body.String())
	}
	var pkLoginResp struct {
		Authenticated bool   `json:"authenticated"`
		SessionToken  string `json:"sessionToken"`
		CSRFToken     string `json:"csrfToken"`
	}
	_ = json.Unmarshal(wPKFinish.Body.Bytes(), &pkLoginResp)
	if !pkLoginResp.Authenticated || !store.Session(ctx, pkLoginResp.SessionToken) {
		t.Fatalf("expected valid owner session from passkey login, got %+v", pkLoginResp)
	}

	// 7. Revoke single session & revoke-all.
	tokExtra1, _ := store.NewSession(ctx)
	tokExtra2, _ := store.NewSession(ctx)
	wList2 := doReq(http.MethodGet, "/api/v1/auth/sessions", pkLoginResp.SessionToken, "", nil, nil)
	var list2 struct {
		Sessions []ActiveSessionView `json:"sessions"`
	}
	_ = json.Unmarshal(wList2.Body.Bytes(), &list2)
	if len(list2.Sessions) != 3 {
		t.Fatalf("expected 3 active sessions, got %d", len(list2.Sessions))
	}
	var otherID string
	for _, s := range list2.Sessions {
		if !s.Current {
			otherID = s.ID
			break
		}
	}
	wDelOne := doReq(http.MethodDelete, "/api/v1/auth/sessions/"+otherID, pkLoginResp.SessionToken, pkLoginResp.CSRFToken, nil, nil)
	if wDelOne.Code != 200 {
		t.Fatalf("DELETE session failed: %d %s", wDelOne.Code, wDelOne.Body.String())
	}
	wRevokeOthers := doReq(http.MethodPost, "/api/v1/auth/sessions/revoke-all", pkLoginResp.SessionToken, pkLoginResp.CSRFToken, map[string]bool{
		"keepCurrent": true,
	}, nil)
	if wRevokeOthers.Code != 200 {
		t.Fatalf("POST revoke-all failed: %d %s", wRevokeOthers.Code, wRevokeOthers.Body.String())
	}
	if store.Session(ctx, tokExtra1) || store.Session(ctx, tokExtra2) {
		t.Fatal("expected extra sessions to be revoked")
	}
	if !store.Session(ctx, pkLoginResp.SessionToken) {
		t.Fatal("expected current session to remain valid with keepCurrent=true")
	}

	// Passkey step-up is scoped to its initiating session, even with another
	// signed-in tab. A rejected finish must leave the original request usable.
	begin := doReq("POST", "/api/v1/auth/step-up/passkey/begin", pkLoginResp.SessionToken, pkLoginResp.CSRFToken, map[string]string{"action": "passkey-delete", "walletId": "*"}, nil)
	var challenge custody.PasskeyAssertOptions
	if begin.Code != 200 || json.Unmarshal(begin.Body.Bytes(), &challenge) != nil {
		t.Fatal("passkey step-up begin", begin.Code)
	}
	payload := assertion(challenge.Challenge, 3)
	payload["action"], payload["walletId"] = "passkey-delete", "*"
	other, err := store.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	finish := func(token string) *httptest.ResponseRecorder {
		return doReq("POST", "/api/v1/auth/step-up/passkey/finish", token, store.CSRFToken(token), payload, nil)
	}
	if resp := finish(other); resp.Code != 403 {
		t.Errorf("different session status %d", resp.Code)
	}
	step := finish(pkLoginResp.SessionToken)
	if step.Code != 200 || json.Unmarshal(step.Body.Bytes(), &stepResp) != nil {
		t.Fatal("original session step-up", step.Code)
	}
	if resp := finish(pkLoginResp.SessionToken); resp.Code != 403 {
		t.Error("reused assertion", resp.Code)
	}
	del := doReq("DELETE", "/api/v1/auth/passkeys/"+credIDB64, pkLoginResp.SessionToken, pkLoginResp.CSRFToken, nil, map[string]string{stepUpHeaderName: stepResp.StepUpToken})
	if keys, err := svc.ListOwnerPasskeys(ctx); del.Code != 200 || err != nil || len(keys) != 0 {
		t.Fatal("delete", del.Code, err)
	}

	// 8. Rate-limit Retry-After header on /auth/login.
	for i := 0; i < 9; i++ {
		wRL := doReq(http.MethodPost, "/api/v1/auth/login", "", "", map[string]string{"password": "wrong-password"}, nil)
		if i == 8 {
			if wRL.Code != 429 {
				t.Fatalf("expected 429 on 9th attempt, got %d", wRL.Code)
			}
			if wRL.Header().Get("Retry-After") == "" {
				t.Fatal("expected Retry-After header on 429 response")
			}
		}
	}

	// 9. Offline signer password recovery refuses while signer running, succeeds once closed.
	recoveredPass := "OwnerPass-Recovered-3!"
	if _, err := custody.RecoverOwnerPasswordOffline(ctx, signerDir, recoveredPass); err == nil {
		t.Fatal("expected RecoverOwnerPasswordOffline to fail while signer holds vault lock")
	}
	_ = ownerSrv.Close(ctx)
	_ = srv.Close(ctx)
	_ = svc.Close()

	updated, err := custody.RecoverOwnerPasswordOffline(ctx, signerDir, recoveredPass)
	if err != nil || !updated {
		t.Fatalf("RecoverOwnerPasswordOffline failed: updated=%v err=%v", updated, err)
	}
	svc2, err := custody.NewService(custody.Config{
		DataDir:             signerDir,
		FastKDF:             true,
		AllowInsecureDevKEK: true,
		MinOwnerPassChars:   6,
		Now:                 time.Now,
	})
	if err != nil {
		t.Fatalf("reopen custody service: %v", err)
	}
	defer func() { _ = svc2.Close() }()
	if _, _, err := svc2.AuthorizeOwnerAction(ctx, recoveredPass, "passkey-register", "*"); err != nil {
		t.Fatalf("expected reopened signer to accept recovered password, got %v", err)
	}
}

func TestC8PasswordRetry(t *testing.T) {
	s := fixtureStore(t)
	claimFixture(t, s)
	server, token, csrf := startV2HTTPTestServer(t, s)
	signer, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	if err = signer.ConfigureOwnerAuth(t.Context(), testPassword); err != nil {
		t.Fatal(err)
	}
	const next = "Fixture-Rotation-2026"
	// Signer committed, but the app write was interrupted.
	if err = signer.RotateOwnerPassword(t.Context(), testPassword, next); err != nil {
		t.Fatal(err)
	}
	change := func(p string) int {
		body, _ := json.Marshal(map[string]string{"currentPassword": testPassword, "newPassword": p})
		return stage4Req(server.Config.Handler, "POST", server.URL, "/api/v1/auth/password/change", string(body), token, server.URL, csrf).Code
	}
	if code := change("Different-Target-2026"); code != 403 {
		t.Fatal("unexpected change", code)
	}
	if code := change(next); code != 200 || s.VerifyOwnerPassword(t.Context(), next) != nil {
		t.Fatal("same change did not recover", code)
	}
}
