package core

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUpdateStatusObservationsNeverGrantAuthority(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	view := s.ReadUpdateStatus(t.Context())
	if view.State != "not-configured" || view.Core.Phase != "idle" || view.Signer.State != "not-configured" || view.Signer.Locked != nil {
		t.Fatal(view)
	}
}

func TestUpdateStatusHTTPAuthenticatedReadOnlyAndRedacted(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	token := claimFixture(t, s)
	h, e := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		method, token string
		code          int
	}{{"GET", "", 401}, {"GET", token, 200}, {"POST", token, 405}, {"PUT", token, 405}, {"DELETE", token, 405}} {
		r := httptest.NewRequest(tc.method, "http://127.0.0.1:7331/api/v1/updates/status", nil)
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatal(tc.method, w.Code, w.Body.String())
		}
		if tc.code == 200 {
			for _, secret := range []string{"password", "sessionToken", "anchor", "authority", "manifestSha256", "snapshot", "publicKey", "reservedSequenceFloor", "installedSequence"} {
				if strings.Contains(w.Body.String(), secret) {
					t.Fatal("status leaked", secret, w.Body.String())
				}
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("cacheable status")
			}
		}
	}
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/updates/status", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Origin", "https://foreign.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}
