package core

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/providers"
)

func TestQwenRetiredPortalSignInPreservesAccountsAndWork(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	account := addNativeAccount(t, s, "qwen", false)
	vaultBefore, _ := ReadPrivateFile(s.AI.AiVaultPath())
	// Refusal happens before the browser/code-exchange controller and never turns
	// an API account into legacy unmetered portal access.
	s.AI.State.SignInTransport = aiTestTransport(func(*http.Request) (*http.Response, error) {
		t.Error("retired sign-in performed network exchange")
		return nil, errors.New("no exchange")
	})
	for _, remote := range []bool{false, true} {
		_, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "qwen", Ref: account.Ref, Name: "Qwen", Remote: remote})
		if err == nil || !strings.Contains(err.Error(), "discontinued") || !strings.Contains(err.Error(), "API key") {
			t.Fatalf("retired portal needs a precise supported alternative: %v", err)
		}
		if s.AI.State.SignIn != nil {
			t.Fatal("retired portal created an attempt")
		}
	}
	vaultAfter, _ := ReadPrivateFile(s.AI.AiVaultPath())
	if !bytes.Equal(vaultBefore, vaultAfter) {
		t.Fatal("refused sign-in altered credentials")
	}
	current, err := s.AI.AIConnection(account.Ref)
	if err != nil || current.AuthMethod != "api-key" || current.PlanUse || current.Ref != account.Ref {
		t.Fatal("Qwen account switched auth route", err)
	}
	for _, provider := range current.Catalog.Providers {
		if provider.ID == "qwen" {
			if len(provider.Methods) != 1 || provider.Methods[0].ID != "api-key" {
				t.Fatal("retired sign-in exposed in Providers")
			}
		}
	}
	if threads, err := s.History.ListThreads(t.Context(), "", false); err != nil || len(threads) != 0 {
		t.Fatal("sign-in setup created unexpected threads", len(threads), err)
	}

	pending := &providers.ProviderSignInAttempt{View: ProviderSignInView{ID: "another-pending-login", Provider: "openrouter", ExpiresAt: s.now().Unix() + 60}}
	s.AI.State.SignIn = pending
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "qwen"}); err == nil || s.AI.State.SignIn != pending {
		t.Fatal("Qwen refusal affected another pending login")
	}
	s.AI.State.Mu.Lock()
	s.AI.CancelProviderSignInLocked()
	s.AI.State.Mu.Unlock()
}
