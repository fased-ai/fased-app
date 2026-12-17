package core

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestClientAvailabilityIsNotAuthenticationOrUnsafeFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := NewClient(t.Context(), dir); !errors.Is(e, ErrCoreUnavailable) {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "endpoint.json")
	if e := os.WriteFile(path, []byte("{}"), 0644); e != nil {
		t.Fatal(e)
	}
	if _, e := NewClient(t.Context(), dir); e == nil || errors.Is(e, ErrCoreUnavailable) {
		t.Fatal("unsafe file classified as availability", e)
	}
	for _, e := range []error{ErrUnauthorized, context.Canceled, errors.New("instance mismatch"), errors.New("redirects are not allowed")} {
		if errors.Is(clientTransportError(e), ErrCoreUnavailable) {
			t.Fatal("terminal error became retryable", e)
		}
	}
	for _, e := range []error{syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.ENOENT} {
		if !errors.Is(clientTransportError(e), ErrCoreUnavailable) {
			t.Fatal(e)
		}
	}
}

func TestMiningStatusResponseLimit(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		size := 48 << 10
		if r.URL.Query().Get("oversize") == "1" {
			size = 2 << 20
		}
		_, _ = w.Write([]byte(`{"sessions":["` + strings.Repeat("s", size) + `"]}`))
	}))
	defer srv.Close()
	c := Client{Endpoint: Endpoint{URL: srv.URL}, HTTP: srv.Client()}
	for _, tc := range []struct {
		route string
		ok    bool
	}{
		{"/api/v1/mining/status?cluster=devnet", true}, {"/api/v1/mining/status", true},
		{"/api/v1/mining/status?oversize=1", false}, {"/api/v1/mining/status-extra", false}, {"/api/v1/mining/self-keeper", false},
	} {
		var got struct{ Sessions []string }
		err := c.Do(t.Context(), http.MethodGet, tc.route, nil, &got)
		if (err == nil) != tc.ok || (tc.ok && (len(got.Sessions) != 1 || len(got.Sessions[0]) != 48<<10)) {
			t.Errorf("%s success=%v err=%v", tc.route, tc.ok, err)
		}
	}
}
