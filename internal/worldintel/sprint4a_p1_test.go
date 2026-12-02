package worldintel

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestSprint4AWorldIntelClientRefusesRedirects(t *testing.T) {
	t.Parallel()
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("secret-internal"))
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	cli := newHTTPClient(redirector.Client().Transport, KindRSS, false)
	resp, err := cli.Get(redirector.URL)
	if resp != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		// Also acceptable if CheckRedirect returns a hard error.
		if targetHits.Load() != 0 {
			t.Fatalf("redirect target was contacted %d times", targetHits.Load())
		}
		return
	}
	if resp.StatusCode != http.StatusFound || targetHits.Load() != 0 {
		t.Fatalf("expected unfollowed 302 with 0 target hits, got status=%d targetHits=%d", resp.StatusCode, targetHits.Load())
	}
}
