package core

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/providers"
)

func admissionReply(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func modelRows(ids ...string) map[string]any {
	rows := []map[string]any{}
	for _, id := range ids {
		rows = append(rows, map[string]any{"id": id, "object": "model", "owned_by": "openai", "created": 1744588800})
	}
	return map[string]any{"object": "list", "data": rows}
}
func modelChoice(v AIConnectionView, id string) ProviderModel {
	for _, m := range v.Catalog.Models {
		if m.ID == id {
			return m
		}
	}
	return ProviderModel{}
}
func TestProviderModelsAccountIsolationFreshnessAndFailure(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	a := saveTestConnection(t, s)
	const secondKey = "fased-test-discovery-second-account"
	b, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "add", Name: "Other", Key: secondKey, Passphrase: testVaultPassword})
	if err != nil {
		t.Fatal(err)
	}
	transport := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/models" {
			t.Error("discovery did more than list", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") == "Bearer "+testAPIKey {
			admissionReply(w, modelRows(providers.AdmittedOpenAIModel, "gpt-6.2-sol"))
		} else if r.Header.Get("Authorization") == "Bearer "+secondKey {
			admissionReply(w, modelRows("gpt-6.2-astra", providers.LegacyOpenAIModel))
		} else {
			t.Error("wrong credential")
		}
	})
	av, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, transport)
	if err != nil {
		t.Fatal(err)
	}
	bv, err := s.AI.RefreshProviderModels(t.Context(), b.Ref, transport)
	if err != nil {
		t.Fatal(err)
	}
	if !modelChoice(av, providers.AdmittedOpenAIModel).Selectable || modelChoice(av, "gpt-6.2-astra").Selectable || !modelChoice(bv, "gpt-6.2-astra").Selectable || modelChoice(bv, providers.AdmittedOpenAIModel).Selectable || modelChoice(bv, providers.LegacyOpenAIModel).Selectable {
		t.Fatal("account catalogues crossed")
	}
	if av.Catalog.SHA256 == "" || av.Catalog.SHA256 == bv.Catalog.SHA256 || av.Catalog.Source != "https://api.openai.com/v1/models" {
		t.Fatal("missing provenance")
	}
	failed := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) })
	av, err = s.AI.RefreshProviderModels(t.Context(), a.Ref, failed)
	if err != nil || av.Catalog.State != "failed" || modelChoice(av, providers.AdmittedOpenAIModel).Selectable {
		t.Fatal("failure reused cache", err)
	}
	bv, _ = s.AI.AIConnection(b.Ref)
	if !modelChoice(bv, "gpt-6.2-astra").Selectable {
		t.Fatal("other account invalidated")
	}
	// Keep interactive access while expiring only the account-list evidence.
	s.AI.State.Mu.Lock()
	s.AI.State.Accounts[b.Ref].Expires += int64(providers.ProviderModelCacheTTL/time.Second) + 3600
	s.AI.State.Mu.Unlock()
	later := s.now().Add(providers.ProviderModelCacheTTL + time.Minute)
	s.now = func() time.Time { return later }
	bv, _ = s.AI.AIConnection(b.Ref)
	if modelChoice(bv, "gpt-6.2-astra").Availability != "stale" {
		t.Fatal("stale list selectable")
	}
}
func TestProviderModelsLateRefreshCannotResurrectAccount(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	a := saveTestConnection(t, s)
	started, release := make(chan struct{}), make(chan struct{})
	rt := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		close(started)
		<-release
		return providers.FixtureAdmissionResponse(r, modelRows(providers.AdmittedOpenAIModel)), nil
	})
	done := make(chan error, 1)
	go func() { _, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, rt); done <- err }()
	<-started
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "lock", Ref: a.Ref}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if !errors.Is(<-done, ErrConflict) {
		t.Fatal("late refresh accepted")
	}
	v, _ := s.AI.AIConnection(a.Ref)
	if !v.Locked || modelChoice(v, providers.AdmittedOpenAIModel).Selectable {
		t.Fatal("locked account resurrected")
	}
}
func TestProviderModelsMalformedAndForeignEvidenceRefused(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"duplicate", "wrong-object", "retired", "foreign-owner", "redirect", "secret"} {
		t.Run(kind, func(t *testing.T) {
			s := fixtureStore(t)
			a := saveTestConnection(t, s)
			rt := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if kind == "redirect" {
					http.Redirect(w, r, "https://foreign.invalid", 302)
					return
				}
				if kind == "secret" {
					admissionReply(w, map[string]any{"secret": testAPIKey})
					return
				}
				body := modelRows(providers.AdmittedOpenAIModel)
				rows := body["data"].([]map[string]any)
				switch kind {
				case "duplicate":
					body["data"] = append(rows, rows[0])
				case "wrong-object":
					body["object"] = "response"
				case "retired":
					rows[0]["shutdown_date"] = "2026-10-23"
				case "foreign-owner":
					rows[0]["owned_by"] = "foreign"
				}
				admissionReply(w, body)
			})
			v, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, rt)
			if err != nil {
				t.Fatal(err)
			}
			if modelChoice(v, providers.AdmittedOpenAIModel).Selectable {
				t.Fatal("untrusted catalogue selected")
			}
		})
	}
}
func TestProviderModelsLatestPolicyGuard(t *testing.T) {
	t.Parallel()
	if providers.DynamicModelPolicy("openai", providers.LegacyOpenAIModel, "api-key") != nil {
		t.Fatal("legacy OpenAI model admitted into active chat policy")
	}
	if _, ok := providers.CurrentProviderModel(providers.LegacyOpenAIModel); ok {
		t.Fatal("legacy OpenAI model present in current models")
	}
	if current := providers.ModelPolicy("gpt-6.2-sol"); current.Model == "" || current.CacheMode != "explicit" {
		t.Fatal("current OpenAI policy mismatch", current)
	}
}

func TestProviderModelsReasoningStreamAndEveryCurrentModel(t *testing.T) {
	t.Parallel()
	for _, model := range providers.CurrentModels.Models {
		t.Run(model.ID, func(t *testing.T) {
			s := fixtureStore(t)
			a := saveTestConnection(t, s)
			res, err := runV2TestTurn(t, s, a.Ref, model.ID, "Compare the supplied note", providers.FixtureAITransport{})
			if err != nil || res.LastMessage == nil || strings.TrimSpace(res.LastMessage.Content) == "" {
				t.Fatal("current model V2 turn failed", err, res.LastMessage)
			}
		})
	}
	const model = "gpt-6.2-sol"
	text := "Fixture answer"
	frame := func(kind string, seq int, extra map[string]any) string {
		m := map[string]any{"type": kind, "sequence_number": seq}
		for k, v := range extra {
			m[k] = v
		}
		b, _ := json.Marshal(m)
		return "event: " + kind + "\ndata: " + string(b) + "\n\n"
	}
	final := map[string]any{"id": "r", "model": model, "status": "completed", "output": []any{map[string]any{"type": "reasoning"}, map[string]any{"type": "message", "content": []any{map[string]any{"text": text}}}}}
	stream := frame("response.created", 0, map[string]any{"response": map[string]string{"id": "r", "model": model}}) + frame("response.output_text.delta", 1, map[string]any{"output_index": 1, "content_index": 0, "delta": text}) + frame("response.output_text.done", 2, map[string]any{"output_index": 1, "content_index": 0, "text": text}) + frame("response.completed", 3, map[string]any{"response": final})
	res, err := providers.ParseResponsesV2SSE(strings.NewReader(stream), agents.Callbacks{})
	if err != nil || res.Text != text {
		t.Fatal("reasoning companion rejected", err, res.Text)
	}
}
func TestProviderModelsNewGenerationRemovesOldSelection(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	a := saveTestConnection(t, s)
	rt := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		body := modelRows(providers.AdmittedOpenAIModel, "gpt-7-terra", "gpt-retired-1")
		rows := body["data"].([]map[string]any)
		rows[2]["shutdown_date"] = "2026-10-23"
		admissionReply(w, body)
	})
	v, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, rt)
	if err != nil {
		t.Fatal(err)
	}
	if m := modelChoice(v, providers.AdmittedOpenAIModel); !m.Selectable || m.Availability != "fixture" {
		t.Fatal("curated model became unselectable", m)
	}
	if m := modelChoice(v, "gpt-7-terra"); !m.Selectable || m.Policy == nil || !providers.IsDiscoveredPolicy(m.Policy) {
		t.Fatal("discovered newer generation not selectable", m)
	}
	if m := modelChoice(v, "gpt-retired-1"); m.Selectable || m.Availability != "retired" {
		t.Fatal("retired model became selectable", m)
	}
	if !providers.NewerProviderGeneration("gpt-6.10-sol", "gpt-6.2-sol") || providers.NewerProviderGeneration("gpt-7-sol", "gpt-6.2-astra") {
		t.Fatal("generation comparison")
	}
}

func TestProviderModelsSupersessionSurvivesFailedRefreshAndUnlock(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	a := saveTestConnection(t, s)
	newer := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		admissionReply(w, modelRows(providers.AdmittedOpenAIModel, "gpt-7-terra"))
	})
	v, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, newer)
	if err != nil || !modelChoice(v, "gpt-7-terra").Selectable {
		t.Fatal("discovered model missing", err, v.Catalog)
	}
	failed := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) })
	v, err = s.AI.RefreshProviderModels(t.Context(), a.Ref, failed)
	if err != nil || v.Catalog.State != "failed" || modelChoice(v, providers.AdmittedOpenAIModel).Selectable || modelChoice(v, "gpt-7-terra").ID != "" {
		t.Fatal("failed refresh left models selectable", err, v.Catalog)
	}
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "lock", Ref: a.Ref}); err != nil {
		t.Fatal(err)
	}
	v, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: a.Ref, Passphrase: testVaultPassword})
	if err != nil {
		t.Fatal(err)
	}
	if modelChoice(v, "gpt-7-terra").Selectable || modelChoice(v, "gpt-7-terra").ID != "" {
		t.Fatal("unlock restored stale discovered model", v.Catalog)
	}
}
