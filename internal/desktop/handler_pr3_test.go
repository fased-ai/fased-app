package desktop

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDesktopProxyAllowsCorePR3SystemAdminRoutes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/system/doctor", true},
		{http.MethodPost, "http://wails.localhost/api/v1/system/doctor", false},
		{http.MethodGet, "http://wails.localhost/api/v1/system/audit-log?limit=50", true},
		{http.MethodGet, "http://wails.localhost/api/v1/system/audit-log?bad=1", false},
		{http.MethodGet, "http://wails.localhost/api/v1/system/support-bundle", true},
		{http.MethodPost, "http://wails.localhost/api/v1/system/backup", true},
		{http.MethodPost, "http://wails.localhost/api/v1/system/backup?envelope=json", true},
		{http.MethodGet, "http://wails.localhost/api/v1/system/backup", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("%s %s: PublicRequestAllowed=%v want %v", tc.method, tc.url, got, tc.want)
		}
	}
	if !allowedPassthroughContentType("/api/v1/system/backup", "application/gzip") {
		t.Fatalf("expected application/gzip passthrough for /api/v1/system/backup")
	}
	if responseLimit("/api/v1/system/backup") < 32*1024*1024 {
		t.Fatalf("expected large responseLimit for /api/v1/system/backup, got %d", responseLimit("/api/v1/system/backup"))
	}
}
