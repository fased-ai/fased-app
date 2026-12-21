package core

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/providers"
)

func TestXaiSignInNeedsSupportedClientAndInferenceContract(t *testing.T) {
	s := fixtureStore(t)
	account := addNativeAccount(t, s, "xai", false)
	before, _ := ReadPrivateFile(s.AI.AiVaultPath())
	s.AI.State.SignInTransport = aiTestTransport(func(*http.Request) (*http.Response, error) {
		t.Error("unsupported sign-in contacted an authentication service")
		return nil, errors.New("no exchange allowed")
	})
	// Merely supplying a client identifier does not establish an approved Fased
	// registration, proxy/API scope, model/tariff or unattended-use contract.
	t.Setenv("FASED_XAI_OAUTH_CLIENT_ID", "disposable-unverified-client-id")
	for _, remote := range []bool{false, true} {
		_, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "xai", Ref: account.Ref, Name: "xAI", Remote: remote})
		if err == nil || !strings.Contains(err.Error(), "Fased") || !strings.Contains(err.Error(), "inference") || !strings.Contains(err.Error(), "API key") {
			t.Fatalf("missing supported-client explanation: %v", err)
		}
		if s.AI.State.SignIn != nil {
			t.Fatal("unsupported sign-in created an attempt")
		}
	}
	after, _ := ReadPrivateFile(s.AI.AiVaultPath())
	if !bytes.Equal(before, after) {
		t.Fatal("refusal altered encrypted accounts")
	}
	current, err := s.AI.AIConnection(account.Ref)
	if err != nil || current.AuthMethod != "api-key" || current.PlanUse || current.LiveCallsEnabled || !modelChoice(current, "grok-4.7").Selectable {
		t.Fatal("supported xAI API route changed", err)
	}
	for _, p := range current.Catalog.Providers {
		if p.ID == "xai" && (len(p.Methods) != 1 || p.Methods[0].ID != "api-key") {
			t.Fatal("unavailable login advertised as implemented")
		}
	}
	pending := &providers.ProviderSignInAttempt{View: ProviderSignInView{ID: "preserve-pending-google", Provider: "google", ExpiresAt: s.now().Unix() + 60}}
	s.AI.State.SignIn = pending
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "xai"}); err == nil || s.AI.State.SignIn != pending {
		t.Fatal("xAI refusal changed an unrelated pending login")
	}
	s.AI.State.Mu.Lock()
	s.AI.CancelProviderSignInLocked()
	s.AI.State.Mu.Unlock()
}
