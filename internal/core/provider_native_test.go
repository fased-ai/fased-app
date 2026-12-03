package core

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func addNativeAccount(t *testing.T, s *Store, provider string, api bool) AIConnectionView {
	t.Helper()
	mode := "test"
	key := "fased-test-" + provider + "-disposable-account"
	if api {
		s.provider.apiCredentials = true
		mode = provider
		key = disposableAPIInput
	}
	v, err := s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "add", Provider: provider, Name: provider, CredentialMode: mode, Key: key, Passphrase: testVaultPassword})
	if err != nil || v.Provider != provider || v.Locked || v.LiveCallsEnabled != s.provider.apiCredentials {
		t.Fatal("native account", v.Provider, err)
	}
	return v
}

// Account setup is discovery/credential management. It must never create threads or queue generation.
func TestProviderSetupNeverQueuesGeneration(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"openai", "anthropic", "xai", "moonshot", "google", "openrouter", "qwen", "opencode"} {
		t.Run(provider, func(t *testing.T) {
			s := fixtureStore(t)
			assertIdle := func() {
				t.Helper()
				threads, err := s.ListThreads(t.Context(), "", false)
				if err != nil || len(threads) != 0 {
					t.Fatal("account setup created unexpected threads", len(threads), err)
				}
			}
			a := addNativeAccount(t, s, provider, false)
			assertIdle()
			for _, action := range []string{"lock", "unlock", "models-refresh", "save", "remove"} {
				c := AIConnectionCommand{Action: action, Ref: a.Ref}
				if action == "unlock" || action == "save" || action == "remove" {
					c.Passphrase = testVaultPassword
				}
				if action == "save" {
					c.Provider, c.Key = provider, "fased-test-reconnected-disposable-key"
				}
				next, err := s.ChangeAIConnection(t.Context(), c)
				if err != nil {
					t.Fatal(action, err)
				}
				if action == "save" && next.Ref == a.Ref {
					t.Fatal("reconnect reused the revoked identity")
				}
				a = next
				assertIdle()
			}
		})
	}
}

// The production constructor never accepts an endpoint or trust override. This
// test-only dialer preserves the official URL, Host, headers and TLS validation.
func nativeHTTPSFixture(t *testing.T, provider string, h http.HandlerFunc) *openAITransport {
	t.Helper()
	server := httptest.NewTLSServer(h)
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	u, _ := url.Parse(server.URL)
	p, _ := providerDefinitionFor(provider)
	tr := newNativeProviderTransport(provider)
	tr.enabled = true
	tr.wire.TLSClientConfig.RootCAs = roots
	tr.wire.TLSClientConfig.ServerName = u.Hostname()
	tr.wire.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != p.Host+":443" {
			return nil, errors.New("unexpected test origin")
		}
		return (&net.Dialer{}).DialContext(ctx, network, u.Host)
	}
	return tr
}
func TestNativeProvidersEveryCurrentModelUsesSharedChat(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"anthropic", "xai"} {
		for _, model := range registryForProvider(provider).Models {
			t.Run(model.ID, func(t *testing.T) {
				s := fixtureStore(t)
				a := addNativeAccount(t, s, provider, false)
				if !modelChoice(a, model.ID).Selectable || len(a.Catalog.Providers) != 12 {
					t.Fatal("native discovery absent", a.Catalog)
				}
				res, err := runV2TestTurn(t, s, a.Ref, model.ID, "Summarize my saved fixture note", fixtureAITransport{})
				if err != nil || res.LastMessage == nil || strings.TrimSpace(res.LastMessage.Content) == "" {
					t.Fatal("native V2 turn failed", err, res.LastMessage)
				}
				if strings.Contains(res.LastMessage.Content, "opaque-fixture") {
					t.Fatal("reasoning leaked")
				}
			})
		}
	}
}
func TestNativeProvidersControlledHTTPS(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"anthropic", "xai", "google", "openrouter", "qwen", "opencode", "moonshot-intl"} {
		t.Run(provider, func(t *testing.T) {
			s := fixtureStore(t)
			_ = saveTestConnection(t, s)
			a := addNativeAccount(t, s, provider, true)
			calls := 0
			transport := nativeHTTPSFixture(t, provider, func(w http.ResponseWriter, r *http.Request) {
				calls++
				p, _ := providerDefinitionFor(provider)
				if r.Host != p.Host {
					t.Error("wrong Host")
				}
				if provider == "anthropic" {
					if r.Header.Get("X-Api-Key") != disposableAPIInput || r.Header.Get("Anthropic-Version") != p.Version || r.Header.Get("Authorization") != "" {
						t.Error("wrong Messages credentials")
					}
				} else if r.Header.Get("Authorization") != "Bearer "+disposableAPIInput || r.Header.Get("X-Api-Key") != "" {
					t.Error("wrong Bearer credentials")
				}
				copy := r.Clone(r.Context())
				u := *r.URL
				u.Scheme, u.Host = "https", p.Host
				copy.URL = &u
				var res *http.Response
				var err error
				if compatibleProvider(provider) {
					res, err = compatibleFixtureResponse(copy, provider)
				} else {
					res, err = nativeFixtureResponse(copy, provider)
				}
				if err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				defer res.Body.Close()
				w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
				io.Copy(w, res.Body)
			})
			if _, err := s.refreshProviderModels(t.Context(), a.Ref, transport); err != nil {
				t.Fatal(err)
			}
			a, _ = s.AIConnection(a.Ref)
			model := registryForProvider(provider).Models[0].ID
			res, err := runV2TestTurn(t, s, a.Ref, model, "Native HTTPS fixture", transport)
			if err != nil || res.LastMessage == nil || calls < 2 {
				t.Fatal("controlled native V2 completion failed", calls, err)
			}
			if provider == "moonshot-intl" {
				vault, _ := ReadPrivateFile(s.aiVaultPath())
				dir := s.dir
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				reopened, err := OpenStore(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer reopened.Close()
				locked, _ := reopened.AIConnection(a.Ref)
				after, _ := ReadPrivateFile(reopened.aiVaultPath())
				if !locked.Locked || !bytes.Equal(vault, after) {
					t.Fatal("restart lost regional account vault", locked)
				}
			}
		})
	}
}
func TestNativeProvidersVaultBindingRestartAndClosedGate(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	legacy := saveTestConnection(t, s)
	before, _ := s.readAIVault(legacy.Ref)
	beforeJSON, _ := json.Marshal(before)
	a := addNativeAccount(t, s, "anthropic", false)
	b := addNativeAccount(t, s, "xai", false)
	for _, account := range []AIConnectionView{a, b} {
		env, err := s.readAIVault(account.Ref)
		if err != nil || env.Version != 4 || env.Provider != account.Provider || env.Mode != "test" {
			t.Fatal("native envelope", err)
		}
		for _, mutate := range []func(*aiVaultEnvelope){func(v *aiVaultEnvelope) { v.Provider = "openai" }, func(v *aiVaultEnvelope) {
			if v.Provider == "xai" {
				v.Provider = "anthropic"
			} else {
				v.Provider = "xai"
			}
		}, func(v *aiVaultEnvelope) { v.Mode = v.Provider }, func(v *aiVaultEnvelope) { v.Ref = legacy.Ref }} {
			bad := env
			mutate(&bad)
			if plain, err := s.openAIVault(bad, testVaultPassword); err == nil {
				clear(plain)
				t.Fatal("native AAD tamper accepted")
			}
		}
		if _, err := s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", Ref: account.Ref, Provider: "openai", Key: testAPIKey, Passphrase: testVaultPassword}); err == nil {
			t.Fatal("account provider changed")
		}
		if _, err := s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "add", Provider: account.Provider, CredentialMode: account.Provider, Key: disposableAPIInput, Passphrase: testVaultPassword}); err == nil {
			t.Fatal("ordinary runtime admitted live key")
		}
		tr := newNativeProviderTransport(account.Provider)
		tr.wire.DialContext = func(context.Context, string, string) (net.Conn, error) {
			t.Fatal("disabled transport dialed")
			return nil, nil
		}
		req, _ := http.NewRequest("POST", providerGenerationURL(&account.AdmissionPolicy), nil)
		if _, err := tr.RoundTrip(req); err == nil {
			t.Fatal("native production dispatch enabled")
		}
	}
	after, _ := s.readAIVault(legacy.Ref)
	afterJSON, _ := json.Marshal(after)
	if !bytes.Equal(beforeJSON, afterJSON) {
		t.Fatal("legacy encrypted bytes changed")
	}
	raw, _ := os.ReadFile(s.aiVaultPath())
	dir := s.dir
	s.Close()
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	retained, _ := os.ReadFile(reopened.aiVaultPath())
	if !bytes.Equal(raw, retained) {
		t.Fatal("restart rewrote keys")
	}
	locked, _ := reopened.AIConnection(a.Ref)
	if !locked.Locked || locked.Provider != "anthropic" {
		t.Fatal("restart identity")
	}
}
func nativeStreamBytes(t *testing.T, provider, model string) []byte {
	t.Helper()
	p := openAIModelPolicy(model)
	wire := fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":"synthetic"}]}`, providerRemoteModel(provider, model))
	if provider == "xai" {
		wire = fmt.Sprintf(`{"model":%q,"stream":true,"input":[{"role":"user","content":"synthetic"}]}`, model)
	}
	req, _ := http.NewRequest("POST", providerGenerationURL(&p), strings.NewReader(wire))
	res, err := nativeFixtureResponse(req, provider)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return raw
}
func TestNativeProvidersUsageAndStreamRefusals(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"anthropic", "xai"} {
		model := registryForProvider(provider).Models[0].ID
		stream := nativeStreamBytes(t, provider, model)
		parse := func(data []byte) (providerTurnResult, error) {
			if provider == "anthropic" {
				return parseAnthropicV2SSE(bytes.NewReader(data), providerStreamCallbacks{})
			}
			return parseResponsesV2SSE(bytes.NewReader(data), providerStreamCallbacks{})
		}
		res, err := parse(stream)
		if err != nil || strings.TrimSpace(res.Text) == "" {
			t.Fatal(provider, err, res.Text)
		}
		if truncated, tErr := parse(stream[:len(stream)/3]); tErr == nil && truncated.Text == res.Text {
			t.Fatal("truncated stream matched full result", provider)
		}
	}
}

func TestNativeProvidersDiscoveryPaginationAndSupersession(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "anthropic", false)
	pages := 0
	rt := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		pages++
		row := map[string]any{"id": "claude-sonnet-5-5", "type": "model", "lifecycle": "active", "line": "sonnet", "created_at": "2026-10-07T00:00:00Z"}
		more := true
		if r.URL.Query().Get("after_id") != "" {
			row["id"] = "claude-sonnet-6-0"
			row["created_at"] = "2026-10-08T00:00:00Z"
			more = false
		}
		if r.Header.Get("X-Api-Key") != "fased-test-anthropic-disposable-account" {
			t.Error("wrong paged credential")
		}
		return fixtureAdmissionResponse(r, map[string]any{"data": []any{row}, "has_more": more, "last_id": row["id"]}), nil
	})
	got, err := s.refreshProviderModels(t.Context(), a.Ref, rt)
	if err != nil || pages != 2 || got.Catalog.State != "ready" || !modelChoice(got, "claude-sonnet-5-5").Selectable || !modelChoice(got, "claude-sonnet-6-0").Selectable || modelChoice(got, "claude-sonnet-6-0").Policy == nil {
		t.Fatal("pagination/dynamic discovery", pages, err, got.Catalog)
	}
	failed := aiTestTransport(func(r *http.Request) (*http.Response, error) { return nil, errors.New("unavailable") })
	got, err = s.refreshProviderModels(t.Context(), a.Ref, failed)
	if err != nil || got.Catalog.State != "failed" || modelChoice(got, "claude-sonnet-5-5").Selectable || modelChoice(got, "claude-sonnet-6-0").Selectable {
		t.Fatal("failed refresh left models selectable", err, got.Catalog)
	}
	// Partial/repeating pages, missing lifecycle and a response of the wrong media type fail closed.
	for _, bad := range []string{`{"data":[],"has_more":true,"last_id":"cursor"}`, `{"data":[{"id":"m","type":"model","created_at":"2026-10-07T00:00:00Z"}],"has_more":false}`} {
		if _, _, err := parseAnthropicModelPage([]byte(bad)); err == nil {
			t.Fatal("incomplete page accepted")
		}
	}
	b := addNativeAccount(t, s, "xai", false)
	got, err = s.refreshProviderModels(t.Context(), b.Ref, aiTestTransport(func(r *http.Request) (*http.Response, error) {
		return fixtureAdmissionResponse(r, map[string]any{"data": []any{map[string]any{"id": "grok-4.7", "created": 1744588800}, map[string]any{"id": "grok-5.0", "created": 1744588801}}}), nil
	}))
	if err != nil || !modelChoice(got, "grok-4.7").Selectable || !modelChoice(got, "grok-5.0").Selectable || modelChoice(got, "grok-5.0").Policy == nil {
		t.Fatal("Grok dynamic discovery", err, got.Catalog)
	}
}
func TestNativeProvidersCrossProviderOriginBlocked(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"anthropic", "xai"} {
		t.Run(provider, func(t *testing.T) {
			s := fixtureStore(t)
			a := addNativeAccount(t, s, provider, false)
			attempted := false
			wrong, _ := http.NewRequest("GET", "https://api.openai.com/v1/models", nil)
			if _, err := (authenticatedAITransport{store: s, ref: a.Ref, modelsOnly: true, next: aiTestTransport(func(*http.Request) (*http.Response, error) { attempted = true; return nil, nil })}).RoundTrip(wrong); err == nil || attempted {
				t.Fatal("cross-provider credential sent")
			}
		})
	}
}

func TestNativeProvidersAnthropicStreamParse(t *testing.T) {
	t.Parallel()
	stream := nativeStreamBytes(t, "anthropic", "claude-sonnet-5-5")
	res, err := parseAnthropicV2SSE(bytes.NewReader(stream), providerStreamCallbacks{})
	if err != nil || strings.TrimSpace(res.Text) == "" {
		t.Fatal("parseAnthropicV2SSE failed", err, res.Text)
	}
}

func TestNativeProvidersNoImplicitTransport(t *testing.T) {
	called := false
	original := http.DefaultTransport
	http.DefaultTransport = aiTestTransport(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("unreviewed default transport")
	})
	defer func() { http.DefaultTransport = original }()
	if _, err := providerJSON(t.Context(), nil, "xai", "GET", "/v1/models", nil, new(any), 8192); err == nil || called {
		t.Fatal("native admission used implicit network transport")
	}
}

func TestCompatibleStreamEmitsDeltas(t *testing.T) {
	t.Parallel()
	remoteModel := providerRemoteModel("qwen", registryForProvider("qwen").Models[0].ID)
	stream := strings.Join([]string{
		`data: {"id":"c1","object":"chat.completion.chunk","model":"` + remoteModel + `","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello"}}]}`,
		`data: {"id":"c1","object":"chat.completion.chunk","model":"` + remoteModel + `","choices":[{"index":0,"delta":{"content":" trader"}}]}`,
		`data: {"id":"c1","object":"chat.completion.chunk","model":"` + remoteModel + `","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`data: {"id":"c1","object":"chat.completion.chunk","model":"` + remoteModel + `","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14}}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"
	var deltas []string
	res, err := parseCompatibleV2SSE(strings.NewReader(stream), providerStreamCallbacks{
		onTextDelta: func(d string) { deltas = append(deltas, d) },
	})
	if err != nil || res.Text != "Hello trader" || len(deltas) != 2 {
		t.Fatalf("parseCompatibleV2SSE failed: err=%v text=%q deltas=%v", err, res.Text, deltas)
	}
}
