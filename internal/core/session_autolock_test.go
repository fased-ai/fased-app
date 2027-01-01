package core

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSessionAutoLockHTTPValidationPersistenceAndNeverExpiry(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }

	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if err != nil {
		s.Close()
		t.Fatal(err)
	}

	tok, err := s.NewSession(t.Context())
	if err != nil {
		s.Close()
		t.Fatal(err)
	}
	csrf := s.CSRFToken(tok)

	// 1. Default auto-lock is 120m (2h).
	getReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/auth/session-lock", nil)
	getReq.Header.Set("Authorization", "Bearer "+tok)
	getW := httptest.NewRecorder()
	h.ServeHTTP(getW, getReq)
	if getW.Code != http.StatusOK || !strings.Contains(getW.Body.String(), `"idleMinutes":120`) {
		s.Close()
		t.Fatalf("expected default idleMinutes=120, got %d %s", getW.Code, getW.Body.String())
	}

	// 2. Reject invalid durations (< 5 non-zero, > 1440).
	for _, badBody := range []string{
		`{}`, `{"idleMinutes":15}`, `{"expectedIdleMinutes":120,"idleMinutes":null}`,
		`{"expectedIdleMinutes":120,"idleMinutes":0}`, `{"expectedIdleMinutes":null,"idleMinutes":15}`,
		`{"expectedIdleMinutes":120,"idleMinutes":15,"idleMinutes":60}`,
		`{"expectedIdleMinutes":120,"IdleMinutes":15}`,
		`{"expectedIdleMinutes":120,"idleMinutes":3}`, `{"expectedIdleMinutes":120,"idleMinutes":-1}`, `{"expectedIdleMinutes":120,"idleMinutes":1441}`,
	} {
		putReq := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:7331/api/v1/auth/session-lock", strings.NewReader(badBody))
		putReq.Header.Set("Origin", "http://127.0.0.1:7331")
		putReq.Header.Set("Content-Type", "application/json")
		putReq.Header.Set("Authorization", "Bearer "+tok)
		putReq.Header.Set("X-CSRF-Token", csrf)
		putW := httptest.NewRecorder()
		h.ServeHTTP(putW, putReq)
		if putW.Code != http.StatusBadRequest {
			s.Close()
			t.Fatalf("expected 400 for %s, got %d %s", badBody, putW.Code, putW.Body.String())
		}
	}

	// 3. Set to 15m -> verify auth/state reports 15m, and advancing +16m idle expires the session.
	put15 := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:7331/api/v1/auth/session-lock", strings.NewReader(`{"idleMinutes":15,"expectedIdleMinutes":120}`))
	put15.Header.Set("Origin", "http://127.0.0.1:7331")
	put15.Header.Set("Content-Type", "application/json")
	put15.Header.Set("Authorization", "Bearer "+tok)
	put15.Header.Set("X-CSRF-Token", csrf)
	put15W := httptest.NewRecorder()
	h.ServeHTTP(put15W, put15)
	if put15W.Code != http.StatusOK || !strings.Contains(put15W.Body.String(), `"idleMinutes":15`) {
		s.Close()
		t.Fatalf("expected 200 idleMinutes=15, got %d %s", put15W.Code, put15W.Body.String())
	}

	stale := put15.Clone(t.Context())
	stale.Body = io.NopCloser(strings.NewReader(`{"expectedIdleMinutes":120,"idleMinutes":0,"confirmNever":true}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, stale)
	if w.Code != http.StatusConflict || s.SessionAutoLockMinutes(t.Context()) != 15 {
		t.Fatal("stale session change", w.Code)
	}

	stateReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/auth/state", nil)
	stateReq.Header.Set("Authorization", "Bearer "+tok)
	stateW := httptest.NewRecorder()
	h.ServeHTTP(stateW, stateReq)
	var stateOut struct {
		SessionID               string `json:"sessionId"`
		Authenticated           bool   `json:"authenticated"`
		SessionAutoLockMinutes  int    `json:"sessionAutoLockMinutes"`
		SessionIdleRemainingSec int64  `json:"sessionIdleRemainingSec"`
	}
	if err := json.Unmarshal(stateW.Body.Bytes(), &stateOut); err != nil || !stateOut.Authenticated || stateOut.SessionID != sessionPublicID(tokenHash(tok)) || stateOut.SessionAutoLockMinutes != 15 || stateOut.SessionIdleRemainingSec <= 0 {
		s.Close()
		t.Fatalf("unexpected auth/state payload: %+v err=%v", stateOut, err)
	}

	now = now.Add(16 * time.Minute)
	if s.Session(t.Context(), tok) {
		s.Close()
		t.Fatal("expected session idle for 16m under 15m auto-lock to expire")
	}

	// 4. Mint fresh session, set auto-lock to 0 (Never), close and reopen Store, and verify 48h idle stays valid!
	tokNever, err := s.NewSession(t.Context())
	if err != nil {
		s.Close()
		t.Fatal(err)
	}
	if saved, err := s.SetSessionAutoLockMinutes(t.Context(), 0); err != nil || saved != 0 {
		s.Close()
		t.Fatalf("SetSessionAutoLockMinutes(0) failed: saved=%d err=%v", saved, err)
	}
	s.Close()

	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	now = now.Add(48 * time.Hour)
	reopened.now = func() time.Time { return now }

	if got := reopened.SessionAutoLockMinutes(t.Context()); got != 0 {
		t.Fatalf("expected persisted auto-lock 0 (Never) across restart, got %d", got)
	}
	if !reopened.Session(t.Context(), tokNever) {
		t.Fatal("expected session under Never (0) auto-lock to remain valid after 48h idle")
	}
}
