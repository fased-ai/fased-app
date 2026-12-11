package desktop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
)

func TestDesktopBrowserURLReturnsActiveCoreOriginForNativeOriginOnly(t *testing.T) {
	t.Parallel()

	h := NewHandler(t.TempDir(), nil)
	h.poolEnabled = false
	h.newClient = func(_ context.Context, _ string) (*core.Client, bool, json.RawMessage, error) {
		return &core.Client{
			Endpoint: core.Endpoint{
				URL:        "http://127.0.0.1:7331/",
				InstanceID: "inst-desktop-browser-url",
			},
			HTTP: &http.Client{},
		}, false, nil, nil
	}

	req := httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/installation/browser-url", nil)
	req.Host = "wails.localhost"
	req.Header.Set("Origin", "http://wails.localhost")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for native browser-url request, got %d: %s", rec.Code, rec.Body.String())
	}
	if gotCC := rec.Header().Get("Cache-Control"); gotCC != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", gotCC)
	}
	var payload struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode browser-url response: %v", err)
	}
	if payload.URL != "http://127.0.0.1:7331" {
		t.Fatalf("unexpected browser-url payload: %+v", payload)
	}

	// Non-native origin must be rejected.
	badOrigin := httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/installation/browser-url", nil)
	badOrigin.Host = "wails.localhost"
	badOrigin.Header.Set("Origin", "https://evil.example")
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, badOrigin)
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin browser-url request, got %d", recBad.Code)
	}

	// Non-GET methods must be rejected.
	postReq := httptest.NewRequest(http.MethodPost, "http://wails.localhost/api/v1/installation/browser-url", nil)
	postReq.Host = "wails.localhost"
	postReq.Header.Set("Origin", "http://wails.localhost")
	recPost := httptest.NewRecorder()
	h.ServeHTTP(recPost, postReq)
	if recPost.Code == http.StatusOK {
		t.Fatalf("expected non-200 for POST /api/v1/installation/browser-url, got 200")
	}
}
