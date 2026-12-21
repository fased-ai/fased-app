package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/providers"
)

func TestRouterSignInLocalRemoteUsesExistingAPIAccounts(t *testing.T) {
	t.Parallel()
	for _, remote := range []bool{false, true} {
		t.Run(map[bool]string{false: "Local", true: "Remote"}[remote], func(t *testing.T) {
			s := fixtureStore(t)
			old := saveTestConnection(t, s)
			retained, _ := s.AI.ReadAIVault(old.Ref)
			before, _ := json.Marshal(retained)
			v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openrouter", Name: "Router login", Remote: remote})
			if err != nil || v.SignIn == nil || v.SignIn.Provider != "openrouter" {
				t.Fatal("start", err)
			}
			command := AIConnectionCommand{Action: "sign-in-complete", SignInID: v.SignIn.ID, Passphrase: testVaultPassword}
			if remote {
				command.Callback = "fixture-router-code"
			} else {
				res, err := http.Get(v.SignIn.URL)
				if err != nil {
					t.Fatal(err)
				}
				res.Body.Close()
				if res.StatusCode != 200 {
					t.Fatal("callback", res.StatusCode)
				}
			}
			account, err := s.AI.ChangeAIConnection(t.Context(), command)
			if err != nil || account.Provider != "openrouter" || account.AuthMethod != "api-key" || account.PlanUse || account.LiveCallsEnabled || account.Ref == old.Ref || account.Locked || account.Catalog.State != "ready" {
				t.Fatal("complete", err, account)
			}
			if threads, err := s.History.ListThreads(t.Context(), "", false); err != nil || len(threads) != 0 {
				t.Fatal("sign-in generated a reply", err, len(threads))
			}
			raw, _ := ReadPrivateFile(s.AI.AiVaultPath())
			if bytes.Contains(raw, []byte("fased-test-router-oauth")) {
				t.Fatal("plaintext key persisted")
			}
			original, _ := s.AI.ReadAIVault(old.Ref)
			after, _ := json.Marshal(original)
			if !bytes.Equal(before, after) {
				t.Fatal("prior account changed")
			}
			if _, err = s.AI.ChangeAIConnection(t.Context(), command); err == nil {
				t.Fatal("sign-in replay accepted")
			}
			res, err := runV2TestTurn(t, s, account.Ref, "google/gemini-3.8-flash", "Synthetic router note", providers.FixtureAITransport{})
			if err != nil || res.LastMessage == nil {
				t.Fatal("sign-in account not shared with V2 Chat", err)
			}
			if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "remove", Ref: account.Ref, Passphrase: testVaultPassword}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestRouterSignInPKCECancelExpiryAndCallbackIsolation(t *testing.T) {
	t.Parallel()
	for _, remote := range []bool{false, true} {
		s := fixtureStore(t)
		s.providerFixture = false
		s.AI.State.SignInTransport = aiTestTransport(func(*http.Request) (*http.Response, error) {
			t.Error("setup performed token exchange")
			return nil, errors.New("no exchange")
		})
		v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openrouter", Remote: remote})
		if err != nil {
			t.Fatal(err)
		}
		a := s.AI.State.SignIn
		u, _ := url.Parse(v.SignIn.URL)
		q := u.Query()
		challenge := sha256.Sum256([]byte(a.Verifier))
		if u.Scheme != "https" || u.Host != "openrouter.ai" || u.Path != "/auth" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(challenge[:]) || q.Get("key_label") != "Fased" {
			t.Fatal("PKCE changed", u)
		}
		if remote {
			if q.Get("callback_url") != "" || q.Get("state") != "" || a.Server != nil {
				t.Fatal("Remote requires a reachable callback")
			}
		} else {
			if q.Get("callback_url") != a.Redirect || q.Get("state") != a.State {
				t.Fatal("callback not bound")
			}
			for _, callback := range []string{a.Redirect + "?code=ok&state=wrong", a.Redirect + "?code=ok&code=again&state=" + a.State, "http://foreign.invalid/auth/callback?code=ok&state=" + a.State} {
				if _, _, err = providers.ProviderSignInCallback(a, callback); err == nil {
					t.Fatal("cross-attempt callback accepted")
				}
			}
		}
		if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-cancel", SignInID: v.SignIn.ID}); err != nil {
			t.Fatal(err)
		}
		if s.AI.State.SignIn != nil || a.Verifier != "" {
			t.Fatal("cancel retained secret")
		}
		v, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openrouter", Remote: remote})
		if err != nil {
			t.Fatal(err)
		}
		future := s.now().Add(6 * time.Minute)
		s.now = func() time.Time { return future }
		if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: v.SignIn.ID, Callback: "fixture-router-code", Passphrase: testVaultPassword}); err == nil {
			t.Fatal("expired attempt accepted")
		}
		s.AI.State.Mu.Lock()
		s.AI.CancelProviderSignInLocked()
		s.AI.State.Mu.Unlock()
	}
}

func TestRouterSignInHardeningWhitespaceFullURLAndNoCancelOnTypo(t *testing.T) {
	t.Parallel()
	// Remote mode: typo preserves pending attempt, whitespace + full callback URL both succeed.
	for _, validInput := range []string{
		"  fixture-router-code \n",
		"http://127.0.0.1:43210/auth/callback?code=fixture-router-code&extra=ignored#frag",
	} {
		s := fixtureStore(t)
		start, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openrouter", Remote: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
			Action:     "sign-in-complete",
			SignInID:   start.SignIn.ID,
			Callback:   "bad?code=x",
			Passphrase: testVaultPassword,
		}); err == nil {
			t.Fatal("invalid remote router callback accepted")
		}
		if s.AI.State.SignIn == nil || s.AI.State.SignIn.View.ID != start.SignIn.ID {
			t.Fatal("remote typo cancelled pending OpenRouter sign-in attempt")
		}
		acc, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
			Action:     "sign-in-complete",
			SignInID:   start.SignIn.ID,
			Callback:   validInput,
			Passphrase: testVaultPassword,
		})
		if err != nil || acc.Provider != "openrouter" || acc.Catalog.State != "ready" {
			t.Fatalf("remote router retry failed for %q: err=%v acc=%+v", validInput, err, acc)
		}
	}

	// Local mode: accepts harmless extra query param + fragment, rejects wrong state or duplicate code.
	s := fixtureStore(t)
	start, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openrouter", Remote: false})
	if err != nil || start.SignIn == nil {
		t.Fatal(err)
	}
	a := s.AI.State.SignIn
	if _, _, err := providers.ProviderSignInCallback(a, a.Redirect+"?code=fixture-router-code&state="+a.State+"&iss=https://openrouter.ai#done"); err != nil {
		t.Fatalf("local router callback with extra param + fragment refused: %v", err)
	}
	for _, bad := range []string{
		a.Redirect + "?code=fixture-router-code&state=wrong",
		a.Redirect + "?code=a&code=b&state=" + a.State,
		"https://evil.invalid/auth/callback?code=fixture-router-code&state=" + a.State,
	} {
		if _, _, err := providers.ProviderSignInCallback(a, bad); err == nil || !strings.Contains(err.Error(), "sign-in") && !strings.Contains(err.Error(), "callback") {
			t.Fatalf("unsafe local router callback accepted: %s", bad)
		}
	}
}
