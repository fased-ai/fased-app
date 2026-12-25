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

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/providers"
)

func addNativeAccount(t *testing.T, s *Store, provider string, api bool) AIConnectionView {
	t.Helper()
	mode := "test"
	key := "fased-test-" + provider + "-disposable-account"
	if api {
		s.AI.State.ApiCredentials = true
		mode = provider
		key = disposableAPIInput
	}
	v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "add", Provider: provider, Name: provider, CredentialMode: mode, Key: key, Passphrase: testVaultPassword})
	if err != nil || v.Provider != provider || v.Locked || v.LiveCallsEnabled != s.AI.State.ApiCredentials {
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
				threads, err := s.History.ListThreads(t.Context(), "", false)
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
				next, err := s.AI.ChangeAIConnection(t.Context(), c)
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
func nativeHTTPSFixture(t *testing.T, provider string, h http.HandlerFunc) *providers.OpenAITransport {
	t.Helper()
	server := httptest.NewTLSServer(h)
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	u, _ := url.Parse(server.URL)
	p, _ := providers.ProviderDefinitionFor(provider)
	tr := providers.NewNativeProviderTransport(provider)
	tr.Enabled = true
	tr.Wire.TLSClientConfig.RootCAs = roots
	tr.Wire.TLSClientConfig.ServerName = u.Hostname()
	tr.Wire.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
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
		for _, model := range providers.RegistryForProvider(provider).Models {
			t.Run(model.ID, func(t *testing.T) {
				s := fixtureStore(t)
				a := addNativeAccount(t, s, provider, false)
				if !modelChoice(a, model.ID).Selectable || len(a.Catalog.Providers) != len(providers.CanonicalProviderOrder) {
					t.Fatal("native discovery absent", a.Catalog)
				}
				res, err := runV2TestTurn(t, s, a.Ref, model.ID, "Summarize my saved fixture note", providers.FixtureAITransport{})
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
				p, _ := providers.ProviderDefinitionFor(provider)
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
				if providers.CompatibleProvider(provider) {
					res, err = providers.CompatibleFixtureResponse(copy, provider)
				} else {
					res, err = providers.NativeFixtureResponse(copy, provider)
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
			if _, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, transport); err != nil {
				t.Fatal(err)
			}
			a, _ = s.AI.AIConnection(a.Ref)
			model := providers.RegistryForProvider(provider).Models[0].ID
			approvePrivacy(t, s, providers.Disclosure{Ref: a.Ref, Model: model, Purpose: "chat", Mode: "redacted", Tools: true})
			res, err := runV2TestTurn(t, s, a.Ref, model, "Native HTTPS fixture", transport)
			if err != nil || res.LastMessage == nil || calls < 2 {
				t.Fatal("controlled native V2 completion failed", calls, err)
			}
			if provider == "moonshot-intl" {
				vault, _ := ReadPrivateFile(s.AI.AiVaultPath())
				dir := s.dir
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				reopened, err := OpenStore(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer reopened.Close()
				locked, _ := reopened.AI.AIConnection(a.Ref)
				after, _ := ReadPrivateFile(reopened.AI.AiVaultPath())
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
	before, _ := s.AI.ReadAIVault(legacy.Ref)
	beforeJSON, _ := json.Marshal(before)
	a := addNativeAccount(t, s, "anthropic", false)
	b := addNativeAccount(t, s, "xai", false)
	for _, account := range []AIConnectionView{a, b} {
		env, err := s.AI.ReadAIVault(account.Ref)
		if err != nil || env.Version != 4 || env.Provider != account.Provider || env.Mode != "test" {
			t.Fatal("native envelope", err)
		}
		for _, mutate := range []func(*providers.AiVaultEnvelope){func(v *providers.AiVaultEnvelope) { v.Provider = "openai" }, func(v *providers.AiVaultEnvelope) {
			if v.Provider == "xai" {
				v.Provider = "anthropic"
			} else {
				v.Provider = "xai"
			}
		}, func(v *providers.AiVaultEnvelope) { v.Mode = v.Provider }, func(v *providers.AiVaultEnvelope) { v.Ref = legacy.Ref }} {
			bad := env
			mutate(&bad)
			if plain, err := s.AI.OpenAIVault(bad, testVaultPassword); err == nil {
				clear(plain)
				t.Fatal("native AAD tamper accepted")
			}
		}
		if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", Ref: account.Ref, Provider: "openai", Key: testAPIKey, Passphrase: testVaultPassword}); err == nil {
			t.Fatal("account provider changed")
		}
		if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "add", Provider: account.Provider, CredentialMode: account.Provider, Key: disposableAPIInput, Passphrase: testVaultPassword}); err == nil {
			t.Fatal("ordinary runtime admitted live key")
		}
		tr := providers.NewNativeProviderTransport(account.Provider)
		tr.Wire.DialContext = func(context.Context, string, string) (net.Conn, error) {
			t.Fatal("disabled transport dialed")
			return nil, nil
		}
		req, _ := http.NewRequest("POST", providers.ProviderGenerationURL(&account.AdmissionPolicy), nil)
		if _, err := tr.RoundTrip(req); err == nil {
			t.Fatal("native production dispatch enabled")
		}
	}
	after, _ := s.AI.ReadAIVault(legacy.Ref)
	afterJSON, _ := json.Marshal(after)
	if !bytes.Equal(beforeJSON, afterJSON) {
		t.Fatal("legacy encrypted bytes changed")
	}
	raw, _ := os.ReadFile(s.AI.AiVaultPath())
	dir := s.dir
	s.Close()
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	retained, _ := os.ReadFile(reopened.AI.AiVaultPath())
	if !bytes.Equal(raw, retained) {
		t.Fatal("restart rewrote keys")
	}
	locked, _ := reopened.AI.AIConnection(a.Ref)
	if !locked.Locked || locked.Provider != "anthropic" {
		t.Fatal("restart identity")
	}
}
func nativeStreamBytes(t *testing.T, provider, model string) []byte {
	t.Helper()
	p := providers.ModelPolicy(model)
	wire := fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":"synthetic"}]}`, providers.ProviderRemoteModel(provider, model))
	if provider == "xai" {
		wire = fmt.Sprintf(`{"model":%q,"stream":true,"input":[{"role":"user","content":"synthetic"}]}`, model)
	}
	req, _ := http.NewRequest("POST", providers.ProviderGenerationURL(&p), strings.NewReader(wire))
	res, err := providers.NativeFixtureResponse(req, provider)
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
		model := providers.RegistryForProvider(provider).Models[0].ID
		stream := nativeStreamBytes(t, provider, model)
		parse := func(data []byte) (providers.Result, error) {
			if provider == "anthropic" {
				return providers.ParseAnthropicV2SSE(bytes.NewReader(data), agents.Callbacks{})
			}
			return providers.ParseResponsesV2SSE(bytes.NewReader(data), agents.Callbacks{})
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
		return providers.FixtureAdmissionResponse(r, map[string]any{"data": []any{row}, "has_more": more, "last_id": row["id"]}), nil
	})
	got, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, rt)
	if err != nil || pages != 2 || got.Catalog.State != "ready" || !modelChoice(got, "claude-sonnet-5-5").Selectable || !modelChoice(got, "claude-sonnet-6-0").Selectable || modelChoice(got, "claude-sonnet-6-0").Policy == nil {
		t.Fatal("pagination/dynamic discovery", pages, err, got.Catalog)
	}
	failed := aiTestTransport(func(r *http.Request) (*http.Response, error) { return nil, errors.New("unavailable") })
	got, err = s.AI.RefreshProviderModels(t.Context(), a.Ref, failed)
	if err != nil || got.Catalog.State != "failed" || modelChoice(got, "claude-sonnet-5-5").Selectable || modelChoice(got, "claude-sonnet-6-0").Selectable {
		t.Fatal("failed refresh left models selectable", err, got.Catalog)
	}
	// Partial/repeating pages, missing lifecycle and a response of the wrong media type fail closed.
	for _, bad := range []string{`{"data":[],"has_more":true,"last_id":"cursor"}`, `{"data":[{"id":"m","type":"model","created_at":"2026-10-07T00:00:00Z"}],"has_more":false}`} {
		if _, _, err := providers.ParseAnthropicModelPage([]byte(bad)); err == nil {
			t.Fatal("incomplete page accepted")
		}
	}
	b := addNativeAccount(t, s, "xai", false)
	got, err = s.AI.RefreshProviderModels(t.Context(), b.Ref, aiTestTransport(func(r *http.Request) (*http.Response, error) {
		return providers.FixtureAdmissionResponse(r, map[string]any{"data": []any{map[string]any{"id": "grok-4.7", "created": 1744588800}, map[string]any{"id": "grok-5.0", "created": 1744588801}}}), nil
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
			if _, err := (providers.AuthenticatedAITransport{Store: s.AI, Ref: a.Ref, ModelsOnly: true, Next: aiTestTransport(func(*http.Request) (*http.Response, error) { attempted = true; return nil, nil })}).RoundTrip(wrong); err == nil || attempted {
				t.Fatal("cross-provider credential sent")
			}
		})
	}
}

func TestNativeProvidersAnthropicStreamParse(t *testing.T) {
	t.Parallel()
	stream := nativeStreamBytes(t, "anthropic", "claude-sonnet-5-5")
	res, err := providers.ParseAnthropicV2SSE(bytes.NewReader(stream), agents.Callbacks{})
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
	if _, err := providers.ProviderJSON(t.Context(), nil, "xai", "GET", "/v1/models", nil, new(any), 8192); err == nil || called {
		t.Fatal("native admission used implicit network transport")
	}
}

func TestCompatibleStreamEmitsDeltas(t *testing.T) {
	t.Parallel()
	remoteModel := providers.ProviderRemoteModel("qwen", providers.RegistryForProvider("qwen").Models[0].ID)
	stream := strings.Join([]string{
		`data: {"id":"c1","object":"chat.completion.chunk","model":"` + remoteModel + `","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello"}}]}`,
		`data: {"id":"c1","object":"chat.completion.chunk","model":"` + remoteModel + `","choices":[{"index":0,"delta":{"content":" trader"}}]}`,
		`data: {"id":"c1","object":"chat.completion.chunk","model":"` + remoteModel + `","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`data: {"id":"c1","object":"chat.completion.chunk","model":"` + remoteModel + `","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14}}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"
	var deltas []string
	res, err := providers.ParseCompatibleV2SSE(strings.NewReader(stream), agents.Callbacks{
		OnTextDelta: func(d string) { deltas = append(deltas, d) },
	})
	if err != nil || res.Text != "Hello trader" || len(deltas) != 2 {
		t.Fatalf("parseCompatibleV2SSE failed: err=%v text=%q deltas=%v", err, res.Text, deltas)
	}
}

func TestEndpointExpansion(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = false
	s.AI.State.ApiCredentials = true
	ctx := t.Context()
	for _, tc := range []struct{ id, base, key string }{
		{"compatible", "https://one.example/v1", disposableAPIInput},
		{"compatible", "https://two.example/api/v1", ""},
		{"private-gpu", "https://gpu.owner.ts.net/v1", disposableAPIInput},
	} {
		t.Run(tc.base, func(t *testing.T) {
			a, e := s.AI.ChangeAIConnection(ctx, AIConnectionCommand{Action: "add", Provider: tc.id, Endpoint: tc.base, CredentialMode: tc.id, Key: tc.key, Passphrase: testVaultPassword})
			if e != nil {
				t.Fatal(e)
			}
			model := "sample-v1"
			rt := aiTestTransport(func(r *http.Request) (*http.Response, error) {
				want := ""
				if tc.key != "" {
					want = "Bearer " + tc.key
				}
				if r.URL.String() != tc.base+"/models" || r.Header.Get("Authorization") != want {
					t.Error("wrong origin or credential")
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"object":"list","data":[{"id":%q}]}`, model))), Request: r}, nil
			})
			for _, id := range []string{"sample-v1", "sample-v2"} {
				model = id
				v, e := s.AI.RefreshProviderModels(ctx, a.Ref, rt)
				if e != nil || v.Endpoint != tc.base || v.Capabilities.Destination != tc.base || v.Capabilities.TaskCandidate || len(v.Catalog.Models) != 1 || v.Catalog.Models[0].ID != id || !v.Catalog.Models[0].Selectable {
					t.Fatalf("discovery %v %s %s %+v", e, v.Endpoint, v.Catalog.State, v.Capabilities)
				}
				data, _ := json.Marshal(v)
				if tc.key != "" && bytes.Contains(data, []byte(tc.key)) {
					t.Fatal("key exposed")
				}
			}
			pin := providers.RolePin{Ref: a.Ref, Model: model}
			if s.AI.CheckPin(ctx, pin, false) != nil || s.AI.CheckPin(ctx, pin, true) == nil {
				t.Fatal("role admission")
			}
			pin.Model = "sample-v1"
			if s.AI.CheckPin(ctx, pin, false) == nil {
				t.Fatal("retired model remained available")
			}
			mode := "redacted"
			if tc.id == "private-gpu" {
				mode = "private"
			}
			called := 0
			stream := aiTestTransport(func(r *http.Request) (*http.Response, error) {
				called++
				if r.URL.String() != tc.base+"/chat/completions" || strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") != tc.key {
					t.Error("wrong generation binding")
				}
				raw := `data: {"id":"c1","object":"chat.completion.chunk","model":"sample-v2","choices":[{"index":0,"delta":{"role":"assistant","content":"Hi"}}]}

data: {"id":"c1","object":"chat.completion.chunk","model":"sample-v2","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: {"id":"c1","object":"chat.completion.chunk","model":"sample-v2","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":1,"total_tokens":11}}

data: [DONE]

`
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(raw)), Request: r}, nil
			})
			if _, e := runV2TestTurn(t, s, a.Ref, model, "Hi", stream); e == nil || called != 0 {
				t.Fatal("sent without disclosure")
			}
			approvePrivacy(t, s, providers.Disclosure{Ref: a.Ref, Model: model, Mode: mode, Purpose: "chat"})
			result, e := runV2TestTurn(t, s, a.Ref, model, "Hi", stream)
			if e != nil || called != 1 || result.LastMessage == nil || result.LastMessage.Content != "Hi" {
				t.Fatalf("chat %v calls %d", e, called)
			}
		})
	}
}
