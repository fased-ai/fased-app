package providers

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEndpointValidationAndTransport(t *testing.T) {
	for _, base := range []string{"http://api.example/v1", "https://127.0.0.1/v1", "https://user@api.example/v1", "https://api.example:443/v1", "https://api.example/v1?key=test", "https://api.example/../v1", "https://api.example/v1#", "https://api.example/%76%31", "https://gpu.owner.ts.net/v1"} {
		if (endpointCredential{base, "test"}).valid("compatible") {
			t.Errorf("accepted %s", base)
		}
	}
	if (endpointCredential{"https://gpu.owner.ts.net/v1", ""}).valid("private-gpu") || (endpointCredential{"https://example.com/v1", "test"}).valid("private-gpu") {
		t.Fatal("unbound private GPU")
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "example.com" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("ambient credentials or wrong host")
		}
		if r.Method == "POST" {
			http.Redirect(w, r, "https://other.example/v1", 307)
		}
	}))
	defer srv.Close()
	tr := NewNativeProviderTransport("compatible")
	tr.Enabled = true
	tr.Wire = srv.Client().Transport.(*http.Transport).Clone()
	defer tr.Wire.CloseIdleConnections()
	tr.Wire.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	const base = "https://example.com/v1"
	r, _ := http.NewRequest("GET", base+"/models", nil)
	if _, err := tr.RoundTrip(r); err == nil {
		t.Fatal("missing account binding")
	}
	ctx := context.WithValue(t.Context(), endpointBinding{}, base)
	r = r.WithContext(ctx)
	r.Header.Set("Cookie", "test=fixture")
	res, err := tr.RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	r.Host = "other.example"
	if _, err := tr.RoundTrip(r); err == nil {
		t.Fatal("changed host")
	}
	r, _ = http.NewRequestWithContext(ctx, "POST", base+"/chat/completions", nil)
	if _, err := tr.RoundTrip(r); err == nil || err.Error() != "provider redirect refused" {
		t.Fatalf("redirect %v", err)
	}
}

func TestNamedAPIBasePaths(t *testing.T) {
	for _, base := range []string{"https://api.z.ai/api/paas/v4", "https://api.deepinfra.com/v1/openai"} {
		if !(endpointCredential{base, "test"}).valid("compatible") {
			t.Errorf("unsupported provider base %s", base)
		}
	}
	for _, base := range []string{"https://other.example/api/paas/v4", "https://other.example/v1/openai"} {
		if (endpointCredential{base, "test"}).valid("compatible") {
			t.Fatal("nonstandard path accepted for unrelated host")
		}
	}
}
