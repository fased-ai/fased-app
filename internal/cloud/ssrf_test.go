package cloud

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestValidateCloudURLRejectsCGNATAndMetadata(t *testing.T) {
	t.Parallel()
	denied := []string{
		"https://100.64.0.1",
		"https://100.100.100.200",
		"https://169.254.169.254",
		"https://127.0.0.1",
		"https://[::ffff:127.0.0.1]",
		"https://[64:ff9b::1]",
		"https://service.local",
		"https://metadata.internal",
		"http://api.fased.ai",
	}
	for _, raw := range denied {
		if _, err := ValidateCloudURL(raw, false); err == nil {
			t.Errorf("expected ValidateCloudURL(%q, false) to fail", raw)
		}
	}
	if got, err := ValidateCloudURL("https://api.fased.ai/", false); err != nil || got != "https://api.fased.ai" {
		t.Fatalf("expected https://api.fased.ai to pass, got %q err=%v", got, err)
	}
}

func TestCloudDefaultHTTPClientBlocksLoopbackAndRedirects(t *testing.T) {
	t.Parallel()
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer target.Close()

	// Default client (client == nil) must block loopback via netguard.
	if _, err := FetchRemoteHealth(context.Background(), nil, target.URL); err == nil {
		t.Fatalf("expected default cloud HTTP client to block loopback %s", target.URL)
	}
	if _, err := PushRunnerSync(context.Background(), nil, target.URL, "tok", RegionUSEast, nil); err == nil {
		t.Fatalf("expected PushRunnerSync default client to block loopback %s", target.URL)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("expected 0 hits to loopback target, got %d", targetHits.Load())
	}

	// Even with AllowLoopback test client, 302 redirects must NEVER be followed.
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/health", http.StatusFound)
	}))
	defer redirector.Close()

	_, err := FetchRemoteHealth(context.Background(), NewHTTPClient(true), redirector.URL)
	if err == nil || !strings.Contains(err.Error(), "302") {
		t.Fatalf("expected HTTP 302 refusal without following redirect, got %v", err)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("expected redirect target to receive 0 hits, got %d", targetHits.Load())
	}
}
