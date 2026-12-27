package core

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/providers"
)

func dynamicSSEEvent(w http.ResponseWriter, event string, payload any) {
	raw, _ := json.Marshal(payload)
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw)
}

func TestDynamicDiscoveryOpenAISignInFormatsAndChatAdmission(t *testing.T) {
	t.Parallel()
	const discoveredModelID = "gpt-5.4"

	t.Run("chatgpt-models-shape-end-to-end", func(t *testing.T) {
		t.Parallel()
		s := fixtureStore(t)
		account := completeSignInFixture(t, s, true)
		rt := nativeHTTPSFixture(t, "openai", func(w http.ResponseWriter, r *http.Request) {
			if r.Host != "api.openai.com" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer fased-test-signin-access-") {
				t.Error("unexpected origin or auth")
				w.WriteHeader(400)
				return
			}
			if r.Method == "GET" && r.URL.Path == "/v1/models" {
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{
					"models": []any{
						map[string]any{"slug": discoveredModelID, "display_name": "GPT-5.4", "visibility": "list"},
						map[string]any{"slug": "hidden-internal", "display_name": "Hidden", "visibility": "hide"},
					},
				})
				return
			}
			if r.Method != "POST" || r.URL.Path != "/v1/responses" {
				t.Error("unexpected plan route", r.Method, r.URL.Path)
				w.WriteHeader(400)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Request-Id", "req_dynamic_signin")
			text := "GPT-5.4 live discovered reply."
			dynamicSSEEvent(w, "response.created", map[string]any{"type": "response.created", "sequence_number": 0, "response": map[string]any{"id": "resp_dyn", "model": discoveredModelID}})
			dynamicSSEEvent(w, "response.output_text.delta", map[string]any{"type": "response.output_text.delta", "sequence_number": 1, "output_index": 0, "content_index": 0, "delta": text})
			dynamicSSEEvent(w, "response.output_text.done", map[string]any{"type": "response.output_text.done", "sequence_number": 2, "output_index": 0, "content_index": 0, "text": text})
			dynamicSSEEvent(w, "response.completed", map[string]any{
				"type":            "response.completed",
				"sequence_number": 3,
				"response": map[string]any{
					"id":     "resp_dyn",
					"model":  discoveredModelID,
					"status": "completed",
					"usage":  map[string]any{"input_tokens": 120, "output_tokens": 18, "total_tokens": 138, "input_tokens_details": map[string]any{"cached_tokens": 0}},
					"output": []any{map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": text}}}},
				},
			})
		})
		v, err := s.AI.RefreshProviderModels(t.Context(), account.Ref, rt)
		if err != nil {
			t.Fatal(err)
		}
		if v.Catalog.State != "ready" {
			t.Fatalf("catalog not ready: %+v", v.Catalog)
		}
		m := modelChoice(v, discoveredModelID)
		if !m.Selectable || m.Name != "GPT-5.4" || m.Policy == nil || m.Policy.WireVersion != providers.PlanSignInWire || m.Policy.ExpiresAt != 0 || !providers.IsDiscoveredPolicy(m.Policy) {
			t.Fatalf("discovered sign-in model metadata mismatch: %+v", m)
		}
		if hidden := modelChoice(v, "hidden-internal"); hidden.ID != "" {
			t.Fatalf("hidden model exposed in catalog: %+v", hidden)
		}
		if _, err := s.Profiles.UpdateAgentProfile(t.Context(), "news-researcher", AgentProfileInput{Name: "Researcher", Persona: "Research persona", Provider: "openai", ConnectionRef: &account.Ref, Model: discoveredModelID}); err != nil {
			t.Fatal("failed updating V2 profile to discovered model:", err)
		}
		done, err := runV2TestTurn(t, s, account.Ref, discoveredModelID, "Ping dynamic model", rt)
		if err != nil || done.LastMessage == nil || done.LastMessage.Content != "GPT-5.4 live discovered reply." {
			t.Fatalf("dynamic sign-in V2 chat failed: err=%v msg=%+v", err, done.LastMessage)
		}
	})

	t.Run("openai-data-list-fallback-and-cny-isolation", func(t *testing.T) {
		t.Parallel()
		s := fixtureStore(t)
		account := completeSignInFixture(t, s, true)
		rt := nativeHTTPSFixture(t, "openai", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"object": "list",
				"data": []any{
					map[string]any{"id": discoveredModelID, "object": "model", "created": 1740000000, "owned_by": "openai"},
				},
			})
		})
		v, err := s.AI.RefreshProviderModels(t.Context(), account.Ref, rt)
		if err != nil || v.Catalog.State != "ready" {
			t.Fatal("sign-in data[] fallback failed", err, v.Catalog)
		}
		m := modelChoice(v, discoveredModelID)
		if !m.Selectable || m.Policy == nil || m.Policy.WireVersion != providers.PlanSignInWire || m.Policy.ExpiresAt != 0 {
			t.Fatalf("sign-in data[] model not selectable: %+v", m)
		}

		moonshot := addNativeAccount(t, s, "moonshot", false)
		moonshotRT := aiTestTransport(func(r *http.Request) (*http.Response, error) {
			return providers.FixtureAdmissionResponse(r, map[string]any{"data": []map[string]any{{"id": "kimi-k9-cny", "created": 1740000000}}}), nil
		})
		mv, err := s.AI.RefreshProviderModels(t.Context(), moonshot.Ref, moonshotRT)
		if err != nil {
			t.Fatal(err)
		}
		if dm := modelChoice(mv, "kimi-k9-cny"); dm.Selectable || dm.Availability != "currency-unsupported" || dm.Policy != nil {
			t.Fatalf("moonshot CNY model became selectable: %+v", dm)
		}
	})
}

func TestDynamicDiscoveryOpenRouterAndLocalNewModels(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)

	// OpenRouter discovering an arbitrary new model + refusing retired/unlisted IDs.
	router := addNativeAccount(t, s, "openrouter", false)
	const routerModel = "anthropic/claude-9-opus"
	const retiredModel = "anthropic/claude-1-retired"
	routerRT := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == "GET" {
			return providers.FixtureAdmissionResponse(r, map[string]any{
				"data": []map[string]any{
					{"id": routerModel, "created": 1740000000},
					{"id": retiredModel, "created": 1740000000, "shutdown_date": "2026-10-01"},
				},
			}), nil
		}
		return (providers.FixtureAITransport{}).RoundTrip(r)
	})
	rv, err := s.AI.RefreshProviderModels(t.Context(), router.Ref, routerRT)
	if err != nil || rv.Catalog.State != "ready" {
		t.Fatal("openrouter discovery failed", err, rv.Catalog)
	}
	if m := modelChoice(rv, routerModel); !m.Selectable || m.Policy == nil || !providers.IsDiscoveredPolicy(m.Policy) {
		t.Fatalf("openrouter dynamic model not selectable: %+v", m)
	}
	if m := modelChoice(rv, retiredModel); m.Selectable || m.Availability != "retired" {
		t.Fatalf("openrouter retired model selectable: %+v", m)
	}
	if _, err := s.Profiles.UpdateAgentProfile(t.Context(), "news-researcher", AgentProfileInput{Name: "Researcher", Persona: "Research persona", Provider: "openrouter", ConnectionRef: &router.Ref, Model: routerModel}); err != nil {
		t.Fatal("failed updating profile with discovered OpenRouter model:", err)
	}

	// Local discovering an arbitrary new Ollama model and admitting chat through execution.
	localAcc := addLocalFixtureAccount(t, s)
	const localNewModel = "qwen3:32b"
	localRT := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == "GET" && r.URL.Path == "/v1/models" {
			return providers.FixtureAdmissionResponse(r, map[string]any{
				"object": "list",
				"data": []map[string]any{
					{"id": localNewModel, "object": "model", "owned_by": "library", "created": 1},
				},
			}), nil
		}
		if r.Method == "POST" && r.URL.Path == "/v1/responses" {
			answer := "Local dynamic qwen3 ready."
			body, _ := json.Marshal(map[string]any{
				"id":           "resp_local_dyn",
				"model":        localNewModel,
				"status":       "completed",
				"service_tier": "default",
				"usage":        map[string]any{"input_tokens": 90, "output_tokens": 12, "total_tokens": 102},
				"output": []any{map[string]any{
					"type":    "message",
					"role":    "assistant",
					"status":  "completed",
					"content": []any{map[string]any{"type": "output_text", "text": answer}},
				}},
			})
			return providers.FixtureAIStream(r, body, []byte(answer)), nil
		}
		return nil, http.ErrNotSupported
	})
	lv, err := s.AI.RefreshProviderModels(t.Context(), localAcc.Ref, localRT)
	if err != nil || !modelChoice(lv, localNewModel).Selectable {
		t.Fatalf("local dynamic model not selectable: %v %+v", err, lv.Catalog)
	}
	if lv.Model != localNewModel || lv.AdmissionPolicy.Model != localNewModel {
		t.Errorf("local default %q differs from the sole installed model", lv.Model)
	}
	done, err := runV2TestTurn(t, s, localAcc.Ref, localNewModel, "Hello local model", localRT)
	if err != nil || done.LastMessage == nil || done.LastMessage.Content != "Local dynamic qwen3 ready." {
		t.Fatalf("local dynamic V2 chat failed: err=%v msg=%+v", err, done.LastMessage)
	}
	disabled := true
	lv, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "set-model-enabled", Ref: localAcc.Ref, ModelID: localNewModel, Disabled: &disabled})
	if err != nil || lv.Model != "" || lv.AdmissionPolicy.Model != "" {
		t.Fatal("disabled local model left a default", err, lv.Model)
	}
	if _, err = providers.Resolve(t.Context(), s.AI, localAcc.Ref, "", localNewModel, "", ""); err == nil {
		t.Fatal("explicit disabled model silently switched")
	}
}

func TestDynamicDiscoveryAnthropicGoogleOpenRouterAndLocalNames(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)

	// 1. Anthropic pagination preserves display_name on dynamically discovered models.
	ant := addNativeAccount(t, s, "anthropic", false)
	antRT := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		return providers.FixtureAdmissionResponse(r, map[string]any{
			"data": []map[string]any{
				{
					"id":           "claude-sonnet-6-0",
					"type":         "model",
					"lifecycle":    "active",
					"line":         "sonnet",
					"display_name": "Claude Sonnet 6.0",
					"created_at":   "2026-10-08T00:00:00Z",
				},
			},
			"has_more": false,
			"last_id":  "claude-sonnet-6-0",
		}), nil
	})
	antView, err := s.AI.RefreshProviderModels(t.Context(), ant.Ref, antRT)
	if err != nil {
		t.Fatal(err)
	}
	if m := modelChoice(antView, "claude-sonnet-6-0"); !m.Selectable || m.Name != "Claude Sonnet 6.0" || !providers.IsDiscoveredPolicy(m.Policy) {
		t.Fatalf("anthropic display_name discovery mismatch: %+v", m)
	}

	// 2. Google strips models/ prefix and preserves display_name / name.
	goo := addNativeAccount(t, s, "google", false)
	gooRT := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		return providers.FixtureAdmissionResponse(r, map[string]any{
			"object": "list",
			"data": []map[string]any{
				{"id": "models/gemini-4.0-pro", "display_name": "Gemini 4.0 Pro", "created": 1744588800},
			},
		}), nil
	})
	gooView, err := s.AI.RefreshProviderModels(t.Context(), goo.Ref, gooRT)
	if err != nil {
		t.Fatal(err)
	}
	if m := modelChoice(gooView, "gemini-4.0-pro"); !m.Selectable || m.Name != "Gemini 4.0 Pro" || !providers.IsDiscoveredPolicy(m.Policy) {
		t.Fatalf("google display_name discovery mismatch: %+v", m)
	}

	// 3. OpenRouter preserves model name.
	or := addNativeAccount(t, s, "openrouter", false)
	orRT := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		return providers.FixtureAdmissionResponse(r, map[string]any{
			"data": []map[string]any{
				{"id": "anthropic/claude-9-opus", "name": "Anthropic: Claude 9 Opus", "created": 1744588800},
			},
		}), nil
	})
	orView, err := s.AI.RefreshProviderModels(t.Context(), or.Ref, orRT)
	if err != nil {
		t.Fatal(err)
	}
	if m := modelChoice(orView, "anthropic/claude-9-opus"); !m.Selectable || m.Name != "Anthropic: Claude 9 Opus" || !providers.IsDiscoveredPolicy(m.Policy) {
		t.Fatalf("openrouter name discovery mismatch: %+v", m)
	}

	// 4. Local Ollama accepts omitted "object" field and preserves display name, while rejecting invalid "object".
	loc := addLocalFixtureAccount(t, s)
	locRT := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		return providers.FixtureAdmissionResponse(r, map[string]any{
			"data": []map[string]any{
				{"id": "qwen3:32b", "name": "Qwen 3 32B", "owned_by": "library", "created": 1},
			},
		}), nil
	})
	locView, err := s.AI.RefreshProviderModels(t.Context(), loc.Ref, locRT)
	if err != nil {
		t.Fatal(err)
	}
	if m := modelChoice(locView, "qwen3:32b"); !m.Selectable || m.Name != "Qwen 3 32B" {
		t.Fatalf("local omitted-object discovery mismatch: %+v", m)
	}

	badLocRT := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		return providers.FixtureAdmissionResponse(r, map[string]any{
			"object": "response",
			"data":   []map[string]any{{"id": "qwen3:32b", "object": "model", "owned_by": "local"}},
		}), nil
	})
	badLocView, err := s.AI.RefreshProviderModels(t.Context(), loc.Ref, badLocRT)
	if err != nil || badLocView.Catalog.State != "failed" || modelChoice(badLocView, "qwen3:32b").Selectable {
		t.Fatalf("invalid local object field accepted: err=%v catalog=%+v", err, badLocView.Catalog)
	}
}

func TestCanonicalProviderOrderPlacesTopFourFirstAndLocalLast(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.AI.State.ApiCredentials = true
	v, err := s.AI.AIConnection()
	if err != nil {
		t.Fatal(err)
	}
	wantPrefix := []string{"openai", "anthropic", "google", "xai", "openrouter"}
	if len(v.Catalog.Providers) != len(providers.CanonicalProviderOrder) {
		t.Fatalf("provider count = %d, want %d", len(v.Catalog.Providers), len(providers.CanonicalProviderOrder))
	}
	for i, id := range wantPrefix {
		if v.Catalog.Providers[i].ID != id {
			t.Fatalf("provider[%d] = %q, want %q", i, v.Catalog.Providers[i].ID, id)
		}
	}
	last := v.Catalog.Providers[len(v.Catalog.Providers)-1]
	if last.ID != "local" {
		t.Fatalf("last provider = %q, want local", last.ID)
	}
	for i, id := range providers.CanonicalProviderOrder {
		if v.Catalog.Providers[i].ID != id || v.CredentialModes[i] != id {
			t.Fatalf("order mismatch at %d: catalog=%q mode=%q want=%q", i, v.Catalog.Providers[i].ID, v.CredentialModes[i], id)
		}
	}
}

func TestPersistentProviderModelCacheSurvivesRestart(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	dir := s.dir
	acc := addNativeAccount(t, s, "anthropic", true)
	rt := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		return providers.FixtureAdmissionResponse(r, map[string]any{
			"data": []map[string]any{
				{
					"id":           "claude-sonnet-6-5",
					"type":         "model",
					"lifecycle":    "active",
					"line":         "sonnet",
					"display_name": "Claude Sonnet 6.5",
					"created_at":   "2026-11-01T00:00:00Z",
				},
			},
			"has_more": false,
			"last_id":  "claude-sonnet-6-5",
		}), nil
	})
	refreshed, err := s.AI.RefreshProviderModels(t.Context(), acc.Ref, rt)
	if err != nil {
		t.Fatal(err)
	}
	if m := modelChoice(refreshed, "claude-sonnet-6-5"); !m.Selectable || m.Name != "Claude Sonnet 6.5" {
		t.Fatalf("refreshed dynamic model missing: %+v", m)
	}
	if _, err := s.ensureAgentV2(t.Context()); err != nil {
		t.Fatalf("ensureAgentV2 after cache write: %v", err)
	}

	reopened := reopenFixtureStore(t, dir)
	reopened.AI.State.ApiCredentials = true
	unlocked, err := reopened.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "unlock",
		Ref:        acc.Ref,
		Passphrase: testVaultPassword,
	})
	if err != nil || unlocked.Locked {
		t.Fatalf("unlock reopened store failed: view=%+v err=%v", unlocked, err)
	}
	afterRestart, err := reopened.AI.AIConnection(acc.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if afterRestart.Catalog.State != "ready" {
		t.Fatalf("cached catalog state = %q, want ready", afterRestart.Catalog.State)
	}
	if m := modelChoice(afterRestart, "claude-sonnet-6-5"); !m.Selectable || m.Name != "Claude Sonnet 6.5" {
		t.Fatalf("cached dynamic model did not survive restart: %+v", m)
	}

	// A replacement credential rotates the ref. Retire its previous cache entry.
	replaced, err := reopened.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action: "save", Ref: acc.Ref, Provider: "anthropic", Name: "anthropic", CredentialMode: "anthropic", Key: disposableAPIInput, Passphrase: testVaultPassword,
	})
	if err != nil || replaced.Ref == "" || replaced.Ref == acc.Ref || modelChoice(replaced, "claude-sonnet-6-5").Selectable {
		t.Fatalf("invalid replacement: %v", err)
	}
	if _, found := reopened.AI.LoadProviderModelCacheMap(t.Context())[acc.Ref]; found {
		t.Fatal("replaced credential retained stale model cache")
	}
	acc = replaced
	if _, err := reopened.AI.RefreshProviderModels(t.Context(), acc.Ref, rt); err != nil {
		t.Fatal(err)
	}

	if _, err := reopened.AI.SaveModelManifest(t.Context(), []byte(`{"version":1,"updatedAt":1700000000,"models":[{"provider":"anthropic","id":"claude-sonnet-6-5","status":"withdrawn"}]}`), "local"); err != nil {
		t.Fatal(err)
	}
	if len(reopened.AI.LoadProviderModelCacheMap(t.Context())) != 0 {
		t.Fatal("offline cache trusted across a policy revision")
	}
	offline, err := reopened.AI.AIConnection(acc.Ref)
	if err != nil || modelChoice(offline, "claude-sonnet-6-5").Selectable {
		t.Fatalf("withdrawn cached model after update: %v", err)
	}

	if _, err := reopened.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "remove",
		Ref:        acc.Ref,
		Passphrase: testVaultPassword,
	}); err != nil {
		t.Fatalf("remove account failed: %v", err)
	}
	if cacheMap := reopened.AI.LoadProviderModelCacheMap(t.Context()); len(cacheMap) != 0 {
		t.Fatalf("cache entry survived remove: %+v", cacheMap)
	}
}

func TestDynamicDiscoveryFiltersNonChatModelsAndRoutesGoogleSignIn(t *testing.T) {
	t.Parallel()
	now := time.Unix(1774000000, 0)
	openaiDisc := providers.ModelDiscovery{
		State:     "ready",
		FetchedAt: now.Unix(),
		ExpiresAt: now.Add(providers.ProviderModelCacheTTL).Unix(),
		Models: []providers.DiscoveredModel{
			{ID: "gpt-5.4", Object: "model", OwnedBy: "openai", Created: now.Unix()},
			{ID: "gpt-5.4-chat", Name: "GPT-5.4 Chat", Object: "model", OwnedBy: "openai", Created: now.Unix()},
			{ID: "text-embedding-3-large", Object: "model", OwnedBy: "openai", Created: now.Unix()},
			{ID: "whisper-1", Object: "model", OwnedBy: "openai", Created: now.Unix()},
			{ID: "tts-1", Object: "model", OwnedBy: "openai", Created: now.Unix()},
			{ID: "dall-e-3", Object: "model", OwnedBy: "openai", Created: now.Unix()},
			{ID: "gpt-image-1", Object: "model", OwnedBy: "openai", Created: now.Unix()},
			{ID: "sora-2", Object: "model", OwnedBy: "openai", Created: now.Unix()},
			{ID: "omni-moderation-latest", Object: "model", OwnedBy: "openai", Created: now.Unix()},
			{ID: "gpt-realtime-mini", Object: "model", OwnedBy: "openai", Created: now.Unix()},
		},
	}
	openAIView := AIConnectionView{Ref: "acc_openai", Provider: "openai", AuthMethod: "api-key"}
	cat := providers.DiscoveredProviderCatalog(openAIView, openaiDisc, now.Unix())
	seen := map[string]bool{}
	for _, m := range cat.Models {
		seen[m.ID] = true
	}
	if !seen["gpt-5.4-chat"] {
		t.Fatalf("expected chat model gpt-5.4-chat in catalog: %+v", cat.Models)
	}
	for _, excluded := range []string{"text-embedding-3-large", "whisper-1", "tts-1", "dall-e-3", "gpt-image-1", "sora-2", "omni-moderation-latest", "gpt-realtime-mini"} {
		if seen[excluded] {
			t.Fatalf("non-chat model %q leaked into discovered catalog", excluded)
		}
	}

	googleDisc := providers.ModelDiscovery{
		State:     "ready",
		FetchedAt: now.Unix(),
		ExpiresAt: now.Add(providers.ProviderModelCacheTTL).Unix(),
		Models: []providers.DiscoveredModel{
			{ID: "gemini-4.0-pro", Name: "Gemini 4.0 Pro", Object: "model", OwnedBy: "google", Created: now.Unix()},
			{ID: "imagen-4", Object: "model", OwnedBy: "google", Created: now.Unix()},
			{ID: "veo-3", Object: "model", OwnedBy: "google", Created: now.Unix()},
			{ID: "gemini-embedding-001", Object: "model", OwnedBy: "google", Created: now.Unix()},
		},
	}
	googleView := AIConnectionView{Ref: "acc_google", Provider: "google", AuthMethod: "oauth"}
	gCat := providers.DiscoveredProviderCatalog(googleView, googleDisc, now.Unix())
	gSeen := map[string]bool{}
	for _, m := range gCat.Models {
		gSeen[m.ID] = true
	}
	if !gSeen["gemini-4.0-pro"] {
		t.Fatalf("expected gemini-4.0-pro in google catalog: %+v", gCat.Models)
	}
	for _, excluded := range []string{"imagen-4", "veo-3", "gemini-embedding-001"} {
		if gSeen[excluded] {
			t.Fatalf("non-chat google model %q leaked into catalog", excluded)
		}
	}

	googleSignInRT := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		return providers.FixtureAdmissionResponse(r, map[string]any{
			"object": "list",
			"data": []map[string]any{
				{"id": "models/gemini-4.0-pro", "display_name": "Gemini 4.0 Pro", "created": 1744588800},
			},
		}), nil
	})
	disc := providers.FetchProviderModelList(t.Context(), &http.Client{Transport: googleSignInRT}, "google", now, "sign-in")
	if disc.State != "ready" || len(disc.Models) != 1 || disc.Models[0].ID != "gemini-4.0-pro" {
		t.Fatalf("google sign-in model discovery routed incorrectly: %+v", disc)
	}
}

func TestPlanCatalogAndTaskBoundary(t *testing.T) {
	s := fixtureStore(t)
	a := completeSignInFixture(t, s, true)
	rt := nativeHTTPSFixture(t, "openai", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("unexpected inference")
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"models":[{"slug":"gpt-6.3-astra","display_name":"Astra account","visibility":"list"},{"slug":"gpt-6.2-sol","display_name":"Sol account","visibility":"list"},{"slug":"gpt-6.1-terra","visibility":"hide"},{"slug":"unpublished"}]}`)
	})
	v, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, rt)
	if err != nil {
		t.Fatal(err)
	}
	models := v.Catalog.Models
	if len(models) != 2 || models[0].ID != "gpt-6.3-astra" || !models[0].Selectable || !models[0].Recommended || models[1].Name != "Sol account" || models[1].Recommended || v.Model != models[0].ID {
		t.Errorf("plan list must use visible account defaults, got %d choices, default %s", len(models), v.Model)
	}
	if _, err := providers.Resolve(t.Context(), s.AI, a.Ref, "", "gpt-6.1-terra", "", ""); err == nil {
		t.Fatal("hidden model remained selectable by ID")
	}
	if err := s.AI.SaveRoles(t.Context(), providers.Roles{"fast": {Ref: a.Ref, Model: models[0].ID}, "chat": {Ask: true}, "deep": {Ask: true}}); err != nil {
		t.Errorf("saving Fast should not need an unattended grant: %v", err)
	}
	if err := s.AI.CheckPin(t.Context(), providers.RolePin{Ref: a.Ref, Model: models[0].ID}, true); err == nil || !strings.Contains(err.Error(), "scheduled") || strings.Contains(err.Error(), "refresh") {
		t.Errorf("wrong guidance for interactive account: %v", err)
	}
	if _, err = s.AI.EvaluateWorkflow(t.Context(), a.Ref, "gpt-6.3-astra", "test", "synthetic"); err == nil || !strings.Contains(err.Error(), "unattended") {
		t.Errorf("interactive sign-in accepted for Tasks or wrong error: %v", err)
	}
}

func TestWorkflowMustPinAPIAccountAndModel(t *testing.T) {
	s := fixtureStore(t)
	a := saveTestConnection(t, s)
	for _, route := range [][2]string{{"openai", providers.AdmittedOpenAIModel}, {a.Ref, ""}, {a.Ref, "missing-model"}} {
		if _, err := s.AI.EvaluateWorkflow(t.Context(), route[0], route[1], "test", "synthetic"); err == nil || !strings.Contains(err.Error(), "unattended") {
			t.Errorf("unbound workflow was not denied before inference: %v", err)
		}
	}
	rt := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		admissionReply(w, modelRows(providers.AdmittedOpenAIModel))
	})
	if _, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, rt); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AI.EvaluateWorkflow(t.Context(), a.Ref, providers.AdmittedOpenAIModel, "test", "synthetic"); err != nil {
		t.Fatalf("pinned account and current model should work: %v", err)
	}
}
