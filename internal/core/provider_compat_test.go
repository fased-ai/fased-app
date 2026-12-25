package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/providers"
)

func TestCompatibleProviderDefinitions(t *testing.T) {
	t.Parallel()
	for id, name := range map[string]string{"moonshot": "Moonshot / Kimi", "google": "Google", "openrouter": "OpenRouter", "qwen": "Qwen", "opencode": "OpenCode Zen"} {
		t.Run(id, func(t *testing.T) {
			p, ok := providers.ProviderDefinitionFor(id)
			if !ok || p.ID != id || p.Name != name {
				t.Fatalf("missing provider definition %s: %+v", id, p)
			}
		})
	}
}

func TestCompatibleAccountsUseReviewedModelsAndSharedChat(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"moonshot", "google", "openrouter", "qwen", "opencode"} {
		t.Run(provider, func(t *testing.T) {
			s := fixtureStore(t)
			a := addNativeAccount(t, s, provider, false)
			if len(a.Catalog.Models) != 1 || a.Provider != provider {
				t.Fatal("account catalog", a.Catalog)
			}
			m := a.Catalog.Models[0]
			if provider == "moonshot" {
				if m.Selectable || m.Policy != nil || m.Availability != "currency-unsupported" {
					t.Fatal("CNY tariff was presented as USD", m)
				}
				return
			}
			if !m.Selectable || m.Policy == nil {
				t.Fatal("model unavailable", m)
			}
			res, err := runV2TestTurn(t, s, a.Ref, m.ID, "Summarize this synthetic note", providers.FixtureAITransport{})
			if err != nil || res.LastMessage == nil || strings.TrimSpace(res.LastMessage.Content) == "" {
				t.Fatalf("shared V2 completion failed: err=%v msg=%+v", err, res.LastMessage)
			}
		})
	}
}

func TestCompatibleRoutesAreFixedAndAccountScoped(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"moonshot", "google", "openrouter", "qwen", "opencode"} {
		p, _ := providers.ProviderDefinitionFor(id)
		for _, path := range []string{providers.ProviderModelsPath(id), providers.ProviderBasePath(id) + "/chat/completions"} {
			method := "POST"
			if path == providers.ProviderModelsPath(id) {
				method = "GET"
			}
			target := path
			if id == "qwen" && method == "GET" {
				target = providers.QwenModelsPagePath(1)
			}
			r, _ := http.NewRequest(method, "https://"+p.Host+target, nil)
			if !providers.ProviderRequestAllowed(id, r) {
				t.Fatal("reviewed route rejected", id, path)
			}
			for _, target := range []string{"http://" + p.Host + path, "https://foreign.invalid" + path, "https://" + p.Host + path + "?forward=true", "https://" + p.Host + "/v1/responses", "https://" + p.Host + path + "/extra"} {
				bad, _ := http.NewRequest(method, target, nil)
				if providers.ProviderRequestAllowed(id, bad) {
					t.Fatal("unreviewed route accepted", id, target)
				}
			}
		}
	}
	if providers.ProviderModelsPath("opencode") != "/inference/v1/models" || providers.ProviderModelsPath("openrouter") != "/api/v1/models/user" {
		t.Fatal("discovery drift")
	}
}

func TestCompatibleUsageStreamAndRoutingRefuseAmbiguity(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"google", "openrouter", "qwen", "opencode"} {
		t.Run(id, func(t *testing.T) {
			m := providers.RegistryForProvider(id).Models[0]
			policy := providers.ModelPolicy(m.ID)
			wire := fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":"synthetic"}]}`, providers.ProviderRemoteModel(id, m.ID))
			r, _ := http.NewRequest("POST", providers.ProviderGenerationURL(&policy), strings.NewReader(wire))
			res, err := providers.CompatibleFixtureResponse(r, id)
			if err != nil {
				t.Fatal(err)
			}
			stream, _ := io.ReadAll(res.Body)
			res.Body.Close()
			parsed, err := providers.ParseCompatibleV2SSE(bytes.NewReader(stream), agents.Callbacks{})
			if err != nil || strings.TrimSpace(parsed.Text) == "" {
				t.Fatal("compatible SSE parse failed", err, parsed.Text)
			}
			// Truncated SSE stream missing [DONE] must fail cleanly or return incomplete stream.
			half := stream[:len(stream)/3]
			if truncated, tErr := providers.ParseCompatibleV2SSE(bytes.NewReader(half), agents.Callbacks{}); tErr == nil && truncated.Text == parsed.Text {
				t.Fatal("truncated stream matched complete output")
			}
		})
	}
}

func TestCompatibleVaultCapacityRestartAndBinding(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	original := saveTestConnection(t, s)
	originalEnvelope, _ := s.AI.ReadAIVault(original.Ref)
	originalBytes, _ := json.Marshal(originalEnvelope)
	accounts := []AIConnectionView{original}
	for i := 0; i < 15; i++ {
		id := []string{"moonshot", "google", "openrouter", "qwen", "opencode"}[i%5]
		accounts = append(accounts, addNativeAccount(t, s, id, false))
	}
	before, err := ReadPrivateFile(s.AI.AiVaultPath())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(before, []byte("fased-test-")) {
		t.Fatal("plaintext credential persisted")
	}
	if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "add", Provider: "google", Key: "fased-test-rejected-capacity-key", Passphrase: testVaultPassword}); err == nil {
		t.Fatal("capacity exceeded")
	}
	after, _ := ReadPrivateFile(s.AI.AiVaultPath())
	if !bytes.Equal(before, after) {
		t.Fatal("failed addition changed vault")
	}
	env, _ := s.AI.ReadAIVault(accounts[1].Ref)
	env.Provider = "google"
	if raw, err := s.AI.OpenAIVault(env, testVaultPassword); err == nil {
		clear(raw)
		t.Fatal("provider AAD tamper accepted")
	}
	dir := s.dir
	s.Close()
	next, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	next.providerFixture = true
	next.AI.State.ApiCredentials = false
	view, err := next.AI.AIConnection()
	if err != nil || len(view.Connections) != 16 {
		t.Fatal("restart lost accounts", err)
	}
	for _, a := range accounts {
		v, err := next.AI.AIConnection(a.Ref)
		if err != nil || v.Ref != a.Ref || !v.Locked || v.Provider != a.Provider || v.LiveCallsEnabled {
			t.Fatal("restart identity", v.Ref, err)
		}
	}
	restored, _ := next.AI.ReadAIVault(original.Ref)
	retained, _ := json.Marshal(restored)
	if !bytes.Equal(originalBytes, retained) {
		t.Fatal("old envelope changed")
	}
	if _, err = next.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: accounts[2].Ref, Passphrase: testVaultPassword}); err != nil {
		t.Fatal(err)
	}
}

func TestCompatibleDynamicModelDiscovery(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "google", false)
	discovery := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		return providers.FixtureAdmissionResponse(r, map[string]any{"data": []map[string]string{{"id": "gemini-3.8-flash"}, {"id": "gemini-3.9-flash"}}}), nil
	})
	a, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, discovery)
	if err != nil {
		t.Fatal(err)
	}
	if !modelChoice(a, "gemini-3.8-flash").Selectable || !modelChoice(a, "gemini-3.9-flash").Selectable || modelChoice(a, "gemini-3.9-flash").Policy == nil {
		t.Fatal("discovered Google models not selectable", a.Catalog)
	}
}

func TestCompatibleRouterDiscoveryPaginationIsFiniteAndComplete(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "openrouter", false)
	calls := 0
	rt := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if !providers.ProviderRequestAllowed("openrouter", r) {
			t.Fatal("unbounded route", r.URL)
		}
		rows := []map[string]any{}
		if r.URL.Query().Get("offset") == "0" {
			for i := 0; i < 500; i++ {
				rows = append(rows, map[string]any{"id": fmt.Sprintf("fixture/model-%d", i)})
			}
			rows[0]["id"] = "~vendor/model-latest"
		} else if r.URL.Query().Get("offset") == "500" {
			rows = append(rows, map[string]any{"id": "google/gemini-3.8-flash"})
		} else {
			t.Fatal("unexpected offset", r.URL)
		}
		return providers.FixtureAdmissionResponse(r, map[string]any{"data": rows}), nil
	})
	a, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, rt)
	if err != nil || calls != 2 || modelChoice(a, "~vendor/model-latest").Selectable || !modelChoice(a, "google/gemini-3.8-flash").Selectable {
		t.Fatal("later page unavailable", calls, err)
	}
	for _, query := range []string{"?limit=501&offset=0", "?limit=500&offset=2000", "?limit=500&offset=0&offset=500", "?offset=0&limit=500"} {
		req, _ := http.NewRequest("GET", providers.ProviderOrigin("openrouter")+providers.ProviderModelsPath("openrouter")+query, nil)
		if providers.ProviderRequestAllowed("openrouter", req) {
			t.Fatal("unbounded cursor accepted", query)
		}
	}
}
