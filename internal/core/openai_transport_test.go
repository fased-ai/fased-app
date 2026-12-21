package core

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/providers"
)

// Only test binaries contain endpoint/CA injection. The actual request keeps
// its official URL and Host; only its TCP destination and test certificate name
// are replaced. No production constructor or configuration accepts these values.
func newOpenAIHTTPSFixture(endpoint string, roots *x509.CertPool) (http.RoundTripper, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || roots == nil || net.ParseIP(u.Hostname()) == nil || !net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" {
		return nil, errors.New("explicit trusted loopback HTTPS fixture required")
	}
	tr := providers.NewOpenAITransport()
	tr.Enabled = true
	tr.Wire.TLSClientConfig.RootCAs = roots.Clone()
	tr.Wire.TLSClientConfig.ServerName = u.Hostname()
	tr.Wire.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "api.openai.com:443" {
			return nil, errors.New("unexpected origin")
		}
		return (&net.Dialer{}).DialContext(ctx, network, u.Host)
	}
	return testOpenAITransport{tr}, nil
}

type testOpenAITransport struct{ next *providers.OpenAITransport }

func (t testOpenAITransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer fased-test-") {
		return nil, errors.New("test credential required")
	}
	return t.next.RoundTrip(r)
}

func TestOpenAIProductionTransportDisabled(t *testing.T) {
	t.Parallel()
	tr := providers.NewOpenAITransport()
	if tr.Enabled != providers.ActivationEnabled {
		t.Fatal("transport activation mismatch")
	}
	if tr.Wire.Proxy != nil || !tr.Wire.ForceAttemptHTTP2 || tr.Wire.TLSClientConfig.MinVersion != tls.VersionTLS12 ||
		!reflect.DeepEqual(tr.Wire.TLSClientConfig.CurvePreferences, []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384}) ||
		tr.Wire.DisableKeepAlives || tr.Wire.MaxIdleConns < 1 || tr.Wire.DisableCompression || tr.Wire.ResponseHeaderTimeout < 60*time.Second {
		t.Fatal("unsafe transport defaults")
	}
	tr.Enabled = false
	tr.Wire.DialContext = func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("disabled transport dialed")
		return nil, nil
	}
	req, _ := http.NewRequest("POST", "https://api.openai.com/v1/responses", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	if _, err := tr.RoundTrip(req); err == nil {
		t.Fatal("disabled transport dispatched")
	}
}

func TestOpenAITransportRejectsBeforeDial(t *testing.T) {
	t.Parallel()
	tr := providers.NewOpenAITransport()
	tr.Enabled = true
	tr.Wire.DialContext = func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("rejected request dialed")
		return nil, nil
	}
	for _, target := range []string{"http://api.openai.com/v1/responses", "https://elsewhere.invalid/v1/responses", "https://api.openai.com/v1/responses?secret=x", "https://api.openai.com/v1/files", "https://api.openai.com/v1/%72esponses"} {
		r, _ := http.NewRequest("POST", target, nil)
		r.Header.Set("Authorization", "Bearer "+testAPIKey)
		if _, err := tr.RoundTrip(r); err == nil {
			t.Fatal("accepted", target)
		}
	}
	r, _ := http.NewRequest("POST", "https://api.openai.com/v1/responses", nil)
	if _, err := tr.RoundTrip(r); err == nil {
		t.Fatal("missing auth accepted")
	}
	r.Header.Set("Authorization", "Bearer "+testAPIKey)
	r.Host = "elsewhere.invalid"
	if _, err := tr.RoundTrip(r); err == nil {
		t.Fatal("host override accepted")
	}
}

func TestOpenAITransportChatCompletion(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	connection := saveTestConnection(t, s)
	calls := 0
	rt := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Host != "api.openai.com" || r.Header.Get("Authorization") != "Bearer "+testAPIKey {
			t.Error("origin or credential changed")
		}
		canonical := r.Clone(r.Context())
		u := *r.URL
		u.Scheme, u.Host = "https", "api.openai.com"
		canonical.URL = &u
		response, err := (providers.FixtureAITransport{}).RoundTrip(canonical)
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		defer response.Body.Close()
		w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
		_, _ = io.Copy(w, response.Body)
	})
	res, err := runV2TestTurn(t, s, connection.Ref, providers.AdmittedOpenAIModel, "Summarize my reminder", rt)
	if err != nil || res.LastMessage == nil || strings.TrimSpace(res.LastMessage.Content) == "" || calls != 1 {
		t.Fatalf("chat completion missing: err=%v calls=%d msg=%+v", err, calls, res.LastMessage)
	}
	s.AI.LockAIConnection()
	if s.AI.AiConnectionValid(connection.Ref) {
		t.Fatal("lock did not revoke")
	}
}

func TestOpenAITransportLargeBearerAndGzipDecoding(t *testing.T) {
	t.Parallel()
	var seenUA string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUA = r.Header.Get("User-Agent")
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		_, _ = gz.Write([]byte(`{"ok":true}`))
		_ = gz.Close()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(buf.Bytes())
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	tr := providers.NewOpenAITransport()
	tr.Enabled = true
	target, _ := url.Parse(server.URL)
	tr.Wire.TLSClientConfig.RootCAs = roots
	tr.Wire.TLSClientConfig.ServerName = target.Hostname()
	tr.Wire.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, target.Host)
	}
	for _, length := range []int{4096, 8192} {
		req, _ := http.NewRequest("GET", "https://api.openai.com/v1/models", nil)
		req.Header.Set("Authorization", "Bearer "+strings.Repeat("t", length))
		res, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatalf("bearer length %d rejected: %v", length, err)
		}
		raw, readErr := io.ReadAll(res.Body)
		res.Body.Close()
		if readErr != nil || res.Header.Get("Content-Encoding") != "" || string(raw) != `{"ok":true}` {
			t.Fatalf("gzip transparent decode failed: err=%v enc=%q body=%q", readErr, res.Header.Get("Content-Encoding"), raw)
		}
		if !strings.HasPrefix(seenUA, "Fased/") {
			t.Fatalf("expected Fased User-Agent, got %q", seenUA)
		}
	}
	bad, _ := http.NewRequest("GET", "https://api.openai.com/v1/models", nil)
	bad.Header.Set("Authorization", "Bearer "+strings.Repeat("t", 8193))
	if _, err := tr.RoundTrip(bad); err == nil {
		t.Fatal("oversized bearer token accepted")
	}
}

func TestNativeProviderRouterReusesTransportPerProvider(t *testing.T) {
	t.Parallel()
	router := providers.NewNativeProviderRouter()
	oa1 := router.TransportFor("openai")
	oa2 := router.TransportFor("openai")
	def := router.TransportFor("")
	if oa1 == nil || oa1 != oa2 || oa1 != def {
		t.Fatalf("expected openai and default empty provider to share cached transport, got %p, %p, %p", oa1, oa2, def)
	}
	anth := router.TransportFor("anthropic")
	if anth == nil || anth == oa1 {
		t.Fatalf("expected distinct cached transport for anthropic, got %p vs %p", anth, oa1)
	}
}
