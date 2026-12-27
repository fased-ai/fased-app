package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/providers"
)

func addLocalFixtureAccount(t *testing.T, s *Store) AIConnectionView {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"action": "add", "provider": "local", "credentialMode": "local", "name": "Local research", "endpoint": "http://127.0.0.1:11434/v1", "passphrase": testVaultPassword})
	var command AIConnectionCommand
	if err := json.Unmarshal(raw, &command); err != nil {
		t.Fatal(err)
	}
	account, err := s.AI.ChangeAIConnection(t.Context(), command)
	if err != nil {
		t.Fatal("local provider cannot complete connection", err)
	}
	return account
}

func TestLocalProviderConnectionAndAssignment(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	account := addLocalFixtureAccount(t, s)
	if account.Provider != "local" || account.Ref == "" || account.Locked || account.AuthMethod != "local" {
		t.Fatal("local connection not ready")
	}
	model := "gemma4:e2b"
	found := false
	for _, m := range account.Catalog.Models {
		if m.ID == model && m.Selectable {
			found = true
		}
	}
	if !found {
		t.Fatal("local current model not discovered")
	}
	p, err := s.Profiles.CreateAgentProfile(t.Context(), AgentProfileInput{Name: "Local analyst", Persona: "Local test persona", Provider: "local", ConnectionRef: &account.Ref, Model: model})
	if err != nil || p.ConnectionRef != account.Ref || p.Model != model {
		t.Fatal("local profile creation failed", err, p)
	}
	target, err := providers.Resolve(t.Context(), s.AI, "", "", "", "", p.ID)
	if err != nil || target.Ref != account.Ref || target.Model != model {
		t.Fatal("local profile resolution disconnected", err, target)
	}
	if threads, err := s.History.ListThreads(t.Context(), "", false); err != nil || len(threads) != 0 {
		t.Fatal("setup dispatched work", len(threads), err)
	}
}

func TestLocalProviderChatAndRestart(t *testing.T) {
	t.Parallel()
	for server, model := range map[string]string{"ollama": "gemma4:e2b", "lmstudio": "google/gemma-4-e2b", "vllm": "google/gemma-4-E2B-it"} {
		t.Run(server, func(t *testing.T) { localProviderJoinedJourney(t, server, model) })
	}
}
func localProviderJoinedJourney(t *testing.T, server, model string) {
	s := fixtureStore(t)
	existing := addNativeAccount(t, s, "openai", false)
	oldVault, err := s.AI.ReadAIVault(existing.Ref)
	if err != nil {
		t.Fatal(err)
	}
	account, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "add", Provider: "local", Server: server, Passphrase: testVaultPassword})
	if err != nil {
		t.Fatal(err)
	}
	current, err := s.AI.ReadAIVault(existing.Ref)
	if err != nil || !reflect.DeepEqual(current, oldVault) {
		t.Fatal("adding local replaced existing account", err)
	}
	paths := []string{}
	transport := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.Method+" "+r.URL.Host+r.URL.Path)
		return (providers.FixtureAITransport{}).RoundTrip(r)
	})
	res, err := runV2TestTurn(t, s, account.Ref, model, "Summarize this fictional market note.", transport)
	if strings.HasSuffix(model, ":cloud") {
		if err == nil || len(paths) != 0 {
			t.Fatal("local account relayed to cloud", err, paths)
		}
		if _, e := s.AI.ReviewDisclosure(providers.Disclosure{Ref: account.Ref, Model: model, Purpose: "chat", Mode: "redacted"}); e == nil {
			t.Fatal("cloud relay admitted as local")
		}
	} else if err != nil || res.LastMessage == nil || strings.TrimSpace(res.LastMessage.Content) == "" {
		t.Fatal("local V2 Chat incomplete", err, res.LastMessage)
	}
	for _, p := range paths {
		if !strings.Contains(p, "local.fased.invalid") || strings.Contains(p, "input_tokens") {
			t.Fatal("local request reached cloud/count route", p)
		}
	}
	vault, err := os.ReadFile(s.AI.AiVaultPath())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(vault, []byte("127.0.0.1")) {
		t.Fatal("local endpoint stored outside encryption")
	}
	dir := s.dir
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	locked, err := reopened.AI.AIConnection(account.Ref)
	if err != nil || !locked.Locked {
		t.Fatal("restart unlocked local credentials", err)
	}
	if _, err = reopened.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: account.Ref, Passphrase: testVaultPassword}); err == nil {
		t.Fatal("ordinary build unlocked fixture local account")
	}
	after, err := os.ReadFile(reopened.AI.AiVaultPath())
	if err != nil || !bytes.Equal(vault, after) {
		t.Fatal("restart rewrote encrypted accounts", err)
	}
}

func TestLocalProviderReplacementRequiresExplicitBinding(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	account := addLocalFixtureAccount(t, s)
	raw, _ := json.Marshal(map[string]any{"version": 1, "endpoint": "http://127.0.0.1:11434/v1", "apiKey": "real-looking-key-must-never-enter-fixtures"})
	before, _ := os.ReadFile(s.AI.AiVaultPath())
	_, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", Ref: account.Ref, CredentialMode: "local", Key: string(raw), Passphrase: testVaultPassword})
	if err == nil {
		t.Fatal("serialized local credential bypassed provider/key validation")
	}
	after, _ := os.ReadFile(s.AI.AiVaultPath())
	if !bytes.Equal(before, after) {
		t.Fatal("refused replacement changed encrypted accounts")
	}
}

func TestLocalProviderSupersededModelStaysRefused(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	account := addLocalFixtureAccount(t, s)
	rt := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		return providers.FixtureAdmissionResponse(r, map[string]any{"object": "list", "data": []map[string]any{{"id": "gemma4:e2b", "object": "model", "owned_by": "local", "created": 1}, {"id": "gemma5:e2b", "object": "model", "owned_by": "local", "created": 1}, {"id": "gemma-retired", "object": "model", "owned_by": "local", "created": 1, "shutdown_date": "2026-10-01"}}}), nil
	})
	v, err := s.AI.RefreshProviderModels(t.Context(), account.Ref, rt)
	if err != nil {
		t.Fatal(err)
	}
	if !modelChoice(v, "gemma4:e2b").Selectable || !modelChoice(v, "gemma5:e2b").Selectable || modelChoice(v, "gemma-retired").Selectable || modelChoice(v, "gemma-retired").Availability != "retired" {
		t.Fatal("dynamic local selection mismatch", v.Catalog.Models)
	}
	fail := aiTestTransport(func(*http.Request) (*http.Response, error) { return nil, fmt.Errorf("controlled failure") })
	v, _ = s.AI.RefreshProviderModels(t.Context(), account.Ref, fail)
	if v.Model != "" || v.AdmissionPolicy.Model != "" || modelChoice(v, "gemma4:e2b").Selectable || modelChoice(v, "gemma5:e2b").Selectable {
		t.Fatal("failed refresh left local models selectable")
	}
}

func TestLocalProviderFailurePausesAndRevokesAccess(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	account := addLocalFixtureAccount(t, s)
	before, err := s.AI.ReadAIVault(account.Ref)
	if err != nil {
		t.Fatal(err)
	}
	state := s.AI.CredentialLocked(account.Ref)
	epoch := state.Epoch
	s.AI.PauseSignInAccount(account.Ref, strings.Repeat("x", 2049))
	view, err := s.AI.AIConnection(account.Ref)
	if err != nil || !view.PlanPaused || state.Epoch <= epoch || s.AI.AiConnectionValid(account.Ref) || !strings.HasPrefix(view.PlanFailure, "Local model") {
		t.Fatal("local failure retained access", view.PlanPaused, view.PlanFailure, err)
	}
	if _, err = s.AI.RefreshProviderModels(t.Context(), account.Ref, providers.FixtureAITransport{}); err == nil || !strings.Contains(err.Error(), "unlock") {
		t.Fatal("paused account must reject refresh", err)
	}
	view, _ = s.AI.AIConnection(account.Ref)
	if !view.PlanPaused {
		t.Fatal("refresh cleared failure pause")
	}
	view, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: account.Ref, Passphrase: testVaultPassword})
	if err != nil || view.PlanPaused || view.Locked {
		t.Fatal("explicit unlock did not clear pause", err)
	}
	after, err := s.AI.ReadAIVault(account.Ref)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("pause/unlock rewrote credentials", err)
	}
}
