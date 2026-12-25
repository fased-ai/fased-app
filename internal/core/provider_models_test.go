package core

import (
	"context"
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
	if err := s.AI.CheckPin(t.Context(), providers.RolePin{Ref: b.Ref, Model: "gpt-6.2-astra"}, false); err == nil {
		t.Fatal("role allowed expired model")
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

func TestRegistryLifecycleAndRollback(t *testing.T) {
	s := fixtureStore(t)
	a := saveTestConnection(t, s)
	old := []byte(`{"version":1,"updatedAt":1700000000,"models":[{"provider":"openai","id":"gpt-alpha","name":"First"}]}`)
	next := []byte(`{"version":1,"updatedAt":1700000001,"models":[{"provider":"openai","id":"gpt-alpha","status":"renamed","replacement":"gpt-beta"},{"provider":"openai","id":"gpt-beta","name":"New label"},{"provider":"openai","id":"gpt-secret","status":"hidden"},{"provider":"openai","id":"gpt-discontinued","status":"withdrawn"}]}`)
	save := func(raw []byte) providers.ModelManifestStatus {
		st, err := s.AI.SaveModelManifest(t.Context(), raw, "local")
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	initial := save(old)
	start, release := make(chan struct{}), make(chan struct{})
	slow := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		close(start)
		<-release
		admissionReply(w, modelRows("gpt-alpha"))
	})
	done := make(chan error, 1)
	go func() { _, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, slow); done <- err }()
	<-start
	updated := save(next)
	close(release)
	if !errors.Is(<-done, ErrConflict) {
		t.Fatal("accepted pre-update response")
	}
	if _, err := s.AI.SaveModelManifest(t.Context(), old, "local"); err == nil {
		t.Fatal("accepted stale version")
	}
	if _, err := s.AI.RollbackModelManifest(t.Context(), initial.SHA256); err == nil {
		t.Fatal("stale rollback")
	}
	if _, err := s.AI.SaveModelManifest(t.Context(), []byte(strings.Replace(string(next), "gpt-beta", "missing", 1)), "local"); err == nil {
		t.Fatal("dangling replacement")
	}
	rt := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		admissionReply(w, modelRows("gpt-alpha", "gpt-beta", "gpt-secret", "gpt-discontinued", "gpt-fresh"))
	})
	v, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, rt)
	if err != nil {
		t.Fatal(err)
	}
	for id, status := range map[string]string{"gpt-alpha": "renamed", "gpt-secret": "hidden", "gpt-discontinued": "withdrawn"} {
		if m := modelChoice(v, id); m.Selectable || m.Availability != status {
			t.Errorf("%s: %s selectable=%v", id, m.Availability, m.Selectable)
		}
	}
	if modelChoice(v, "gpt-alpha").Replacement != "gpt-beta" || modelChoice(v, "gpt-beta").Name != "New label" || !modelChoice(v, "gpt-fresh").Selectable {
		t.Fatal("discovery did not reconcile IDs")
	}
	if _, err := s.AI.RollbackModelManifest(t.Context(), updated.SHA256); err != nil {
		t.Fatal(err)
	}
	v, _ = s.AI.AIConnection(a.Ref)
	if modelChoice(v, "gpt-beta").Selectable || modelChoice(v, "gpt-alpha").Selectable {
		t.Fatal("rollback replayed stale permissions")
	}
	v, err = s.AI.RefreshProviderModels(t.Context(), a.Ref, rt)
	if err != nil || modelChoice(v, "gpt-alpha").Selectable || modelChoice(v, "gpt-discontinued").Selectable || !modelChoice(v, "gpt-beta").Selectable {
		t.Fatal("rollback reactivated withdrawn model or lost live discovery")
	}
}

func TestRegistryCoalescesAndCancelsDiscovery(t *testing.T) {
	s := fixtureStore(t)
	a := saveTestConnection(t, s)
	started, release := make(chan struct{}), make(chan struct{})
	rt := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		admissionReply(w, modelRows("gpt-new"))
	})
	done := make(chan error, 1)
	go func() { _, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, rt); done <- err }()
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := s.AI.RefreshProviderModels(ctx, a.Ref, rt)
	close(release)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled waiter: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	v, _ := s.AI.AIConnection(a.Ref)
	if !modelChoice(v, "gpt-new").Selectable {
		t.Fatal("waiter cancelled shared discovery")
	}
}

func TestAIRoleRejectsMissingTurnAccount(t *testing.T) {
	s := fixtureStore(t)
	a := saveTestConnection(t, s)
	missing := strings.Repeat("z", len(a.Ref))
	if _, err := providers.Resolve(t.Context(), s.AI, missing, a.Ref, "", providers.AdmittedOpenAIModel, ""); err == nil {
		t.Fatal("missing account became a fallback route")
	}
}

func TestAIRoleRestartAndPrecedence(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	a := saveTestConnection(t, s)
	rt := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		admissionReply(w, modelRows("gpt-first", "gpt-second", "gpt-third"))
	})
	if _, err := s.AI.RefreshProviderModels(ctx, a.Ref, rt); err != nil {
		t.Fatal(err)
	}
	roles := providers.Roles{}
	for i, name := range []string{"chat", "fast", "deep"} {
		roles[name] = providers.RolePin{Ref: a.Ref, Model: []string{"gpt-first", "gpt-second", "gpt-third"}[i]}
	}
	if err := s.AI.SaveRoles(ctx, roles); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][3]string{{"", "", "gpt-first"}, {"", "gpt-second", "gpt-second"}, {"gpt-third", "gpt-second", "gpt-third"}} {
		ref, prev := "", ""
		if pair[0] != "" {
			ref = a.Ref
		}
		if pair[1] != "" {
			prev = a.Ref
		}
		r, err := providers.Resolve(ctx, s.AI, ref, prev, pair[0], pair[1], "")
		if err != nil || r.Model != pair[2] || r.Ref != a.Ref {
			t.Fatalf("route %v: %s %v", pair, r.Model, err)
		}
	}
	threads := map[string]string{}
	for _, model := range []string{"gpt-second", "gpt-third"} {
		thread, err := s.History.CreateThread(ctx, "", "test", a.Ref, model)
		if err != nil {
			t.Fatal(err)
		}
		threads[thread.ID] = model
	}
	other := reopenFixtureStore(t, s.dir)
	other.providerFixture = true
	got, err := other.AI.Roles()
	if err != nil || len(got) != 3 {
		t.Fatalf("restart: %v", err)
	}
	for k, v := range roles {
		if got[k] != v {
			t.Fatal(k)
		}
	}
	if _, err = other.AI.ChangeAIConnection(ctx, AIConnectionCommand{Action: "unlock", Ref: a.Ref, Passphrase: testVaultPassword}); err != nil {
		t.Fatal(err)
	}
	rt = httpsFixture(t, func(w http.ResponseWriter, r *http.Request) { admissionReply(w, modelRows("gpt-second", "gpt-third")) })
	if _, err = other.AI.RefreshProviderModels(ctx, a.Ref, rt); err != nil {
		t.Fatal(err)
	}
	for id, model := range threads {
		d, err := other.History.GetThread(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		route, err := providers.Resolve(ctx, other.AI, "", d.Thread.ConnectionRef, "", d.Thread.Model, d.Thread.ProfileID)
		if err != nil || route.Model != model || route.Ref != a.Ref {
			t.Fatalf("wrong restored thread route: %v", err)
		}
	}
	if _, err = providers.Resolve(ctx, other.AI, "", "", "", "", ""); err == nil {
		t.Fatal("lost entitlement selected another model")
	}
	roles["chat"] = providers.RolePin{Ask: true}
	if err = other.AI.SaveRoles(ctx, roles); err != nil {
		t.Fatal(err)
	}
	if _, err = providers.Resolve(ctx, other.AI, "", "", "", "", ""); err == nil {
		t.Fatal("ask each time bypassed")
	}
}

func TestProviderModelsDisableDuringRefresh(t *testing.T) {
	s := fixtureStore(t)
	a := saveTestConnection(t, s)
	toggle := func(disabled bool) {
		if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "set-enabled", Ref: a.Ref, Disabled: &disabled}); err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, aiTestTransport(func(r *http.Request) (*http.Response, error) {
		toggle(true)
		return providers.FixtureAdmissionResponse(r, modelRows(providers.AdmittedOpenAIModel)), nil
	}))
	if !errors.Is(err, ErrConflict) {
		t.Fatal("late discovery accepted", err)
	}
	wake := s.AI.ModelRestores()
	toggle(false)
	select {
	case <-wake:
	default:
		t.Fatal("re-enabled provider waits for periodic sweep")
	}

	next, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, providers.FixtureAITransport{})
	if err != nil || next.Catalog.State != "ready" {
		t.Fatal("refresh stuck after re-enable", next.Catalog.State, err)
	}
}

func TestAccountModelPreference(t *testing.T) {
	s := fixtureStore(t)
	a := saveTestConnection(t, s)
	ctx := t.Context()
	change := func(id string, off bool) error {
		var c AIConnectionCommand
		raw, _ := json.Marshal(map[string]any{"action": "set-model-enabled", "ref": a.Ref, "modelId": id, "disabled": off})
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		_, err := s.AI.ChangeAIConnection(ctx, c)
		return err
	}
	id := providers.AdmittedOpenAIModel
	if err := change("not-issued", true); err == nil {
		t.Fatal("unknown model")
	}
	if err := change(id, true); err != nil {
		t.Fatal(err)
	}
	check := func(s *Store, off bool) {
		v, err := s.AI.RefreshProviderModels(ctx, a.Ref, providers.FixtureAITransport{})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range v.Catalog.Models {
			if m.ID == id {
				if m.Selectable == off || v.Disabled || v.Locked {
					t.Fatalf("unexpected state: %v %v %v", m.Selectable, v.Disabled, v.Locked)
				}
				return
			}
		}
		t.Fatal("missing model")
	}
	check(s, true)
	if _, err := providers.Resolve(ctx, s.AI, a.Ref, "", id, "", ""); err == nil {
		t.Fatal("disabled model admitted for explicit Chat")
	}
	if err := s.AI.CheckPin(ctx, providers.RolePin{Ref: a.Ref, Model: id}, false); err == nil {
		t.Fatal("disabled role admitted")
	}
	other := reopenFixtureStore(t, s.dir)
	if _, err := other.AI.ChangeAIConnection(ctx, AIConnectionCommand{Action: "unlock", Ref: a.Ref, Passphrase: testVaultPassword}); err != nil {
		t.Fatal(err)
	}
	check(other, true)
	if err := change(id, false); err != nil {
		t.Fatal(err)
	}
	check(s, false)
}
