package core

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/providers"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func cassettePath(name string) string {
	return filepath.Join("testdata", "cassettes", name)
}

func TestContractCassettesPlayback(t *testing.T) {
	t.Parallel()

	t.Run("openai oidc discovery cassette", func(t *testing.T) {
		raw, err := os.ReadFile(cassettePath("openai-oidc-discovery.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !providers.UniqueJSON(raw, 65536) {
			t.Fatal("openai discovery cassette contains duplicate keys or invalid JSON")
		}
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != providers.SignInIssuer+"/.well-known/openid-configuration" || r.Method != http.MethodGet {
				t.Fatalf("unexpected discovery request: %s %s", r.Method, r.URL.String())
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json; charset=utf-8"}},
				Body:       io.NopCloser(bytes.NewReader(raw)),
				Request:    r,
			}, nil
		})
		d, err := providers.ReadSignInDiscovery(t.Context(), rt)
		if err != nil {
			t.Fatalf("readSignInDiscovery rejected cassette: %v", err)
		}
		if d.Issuer != providers.SignInIssuer || d.JWKS != "https://auth.openai.com/.well-known/jwks.json" || d.Revoke != "https://auth.openai.com/oauth/revoke" {
			t.Fatalf("unexpected discovery fields: %+v", d)
		}
	})

	t.Run("openai responses sse cassette", func(t *testing.T) {
		raw, err := os.ReadFile(cassettePath("openai-responses-sse.txt"))
		if err != nil {
			t.Fatal(err)
		}
		var deltas strings.Builder
		turn, err := providers.ParseResponsesV2SSE(bytes.NewReader(raw), agents.Callbacks{
			OnTextDelta: func(d string) {
				deltas.WriteString(d)
			},
		})
		if err != nil {
			t.Fatalf("parseResponsesV2SSE failed on cassette: %v", err)
		}
		if !strings.Contains(deltas.String(), "Verified cassette replay.") {
			t.Fatalf("unexpected delta stream from cassette: %q", deltas.String())
		}
		if turn.InputTokens != 128 || turn.OutputTokens != 14 {
			t.Fatalf("unexpected token usage from cassette: %+v", turn)
		}
	})

	t.Run("google oidc discovery cassette", func(t *testing.T) {
		raw, err := os.ReadFile(cassettePath("google-oidc-discovery.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !providers.UniqueJSON(raw, 32768) {
			t.Fatal("google discovery cassette invalid")
		}
		var doc struct {
			Issuer string `json:"issuer"`
			Token  string `json:"token_endpoint"`
			JWKS   string `json:"jwks_uri"`
			Revoke string `json:"revocation_endpoint"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Issuer != providers.GoogleIssuer || doc.Token != providers.GoogleTokenURL || doc.JWKS != providers.GoogleCertsURL || doc.Revoke != providers.GoogleRevokeURL {
			t.Fatalf("google discovery cassette drifted from runtime constants: %+v", doc)
		}
	})
}
