package core

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
)

const disposableAPIInput = "disposable-api-input-not-issued-by-any-provider"

// Only test code sets admission. No CLI, environment or IPC sets this field.
func admitDisposableAPI(t *testing.T, s *Store, ref string) AIConnectionView {
	t.Helper()
	s.provider.apiCredentials = true
	v, e := s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", CredentialMode: "openai", Ref: ref, Key: disposableAPIInput, Passphrase: testVaultPassword})
	if e != nil || v.CredentialMode != "openai" || v.TestOnly || v.Locked || !v.LiveCallsEnabled {
		t.Fatal("API fixture save", e)
	}
	return v
}
func TestAPICredentialVaultLifecycleAndClosedRestart(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	if _, e := s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", CredentialMode: "openai", Key: disposableAPIInput, Passphrase: testVaultPassword}); e == nil {
		t.Fatal("ordinary runtime admitted API mode")
	}
	if _, e := os.Stat(s.aiVaultPath()); !os.IsNotExist(e) {
		t.Fatal("refused save wrote vault")
	}
	v := admitDisposableAPI(t, s, "")
	original, e := os.ReadFile(s.aiVaultPath())
	if e != nil || bytes.Contains(original, []byte(disposableAPIInput)) {
		t.Fatal("plaintext", e)
	}
	var env aiVaultEnvelope
	if json.Unmarshal(original, &env) != nil || env.Version != 2 || env.Mode != "openai" {
		t.Fatal("mode-bound envelope")
	}
	for _, mutate := range []func(*aiVaultEnvelope){func(v *aiVaultEnvelope) { v.Mode = "test" }, func(v *aiVaultEnvelope) { v.Version = 1; v.Mode = "" }, func(v *aiVaultEnvelope) { v.Ref = "changed" }, func(v *aiVaultEnvelope) { v.Ciphertext = append([]byte(nil), v.Ciphertext...); v.Ciphertext[0] ^= 1 }} {
		bad := env
		mutate(&bad)
		if plain, err := s.openAIVault(bad, testVaultPassword); err == nil {
			clear(plain)
			t.Fatal("tamper accepted")
		}
	}
	originalID := s.instanceID
	s.instanceID = "foreign-instance"
	if plain, err := s.openAIVault(env, testVaultPassword); err == nil {
		clear(plain)
		t.Fatal("foreign vault accepted")
	}
	s.instanceID = originalID
	s.lockAIConnection()
	if _, e = s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: v.Ref, Passphrase: "wrong-password"}); e == nil {
		t.Fatal("wrong password")
	}
	if _, e = s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: v.Ref, Passphrase: testVaultPassword}); e != nil {
		t.Fatal(e)
	}
	rotated := admitDisposableAPI(t, s, v.Ref)
	if rotated.Ref == v.Ref || s.aiConnectionValid(v.Ref) {
		t.Fatal("rotation retained authority")
	}
	dir := s.dir
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	restarted, e := OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer restarted.Close()
	restarted.provider.apiCredentials = false
	locked, e := restarted.AIConnection()
	if e != nil || !locked.Locked || locked.TestOnly || locked.CredentialMode != "openai" || locked.Ref != rotated.Ref {
		t.Fatal("restart state", e)
	}
	before, _ := os.ReadFile(restarted.aiVaultPath())
	for _, action := range []string{"unlock", "task-access-review"} {
		if _, e = restarted.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: action, Ref: rotated.Ref, Passphrase: testVaultPassword}); e == nil {
			t.Fatal("inactive mode admitted", action)
		}
	}
	after, _ := os.ReadFile(restarted.aiVaultPath())
	if !bytes.Equal(before, after) {
		t.Fatal("blocked operation altered vault")
	}
	called := false
	rt := authenticatedAITransport{store: restarted, ref: rotated.Ref, next: aiTestTransport(func(*http.Request) (*http.Response, error) { called = true; return nil, nil })}
	req, _ := http.NewRequest("POST", "https://api.openai.com/v1/responses", nil)
	if _, e = rt.RoundTrip(req); e == nil || called {
		t.Fatal("inactive credential dispatched")
	}
	if _, e = restarted.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "remove", Ref: rotated.Ref, Passphrase: "wrong-password"}); e == nil {
		t.Fatal("unauthorized removal")
	}
	if _, e = restarted.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "remove", Ref: rotated.Ref, Passphrase: testVaultPassword}); e != nil {
		t.Fatal("inactive removal", e)
	}
}
func TestAPICredentialExplicitReplacementPreservesLegacy(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	legacy := saveTestConnection(t, s)
	before, _ := os.ReadFile(s.aiVaultPath())
	s.lockAIConnection()
	if _, e := s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: legacy.Ref, Passphrase: testVaultPassword}); e != nil {
		t.Fatal(e)
	}
	after, _ := os.ReadFile(s.aiVaultPath())
	if !bytes.Equal(before, after) {
		t.Fatal("implicit legacy rewrite")
	}
	v := admitDisposableAPI(t, s, legacy.Ref)
	s.provider.apiCredentials = false
	if _, e := s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", CredentialMode: "test", Ref: v.Ref, Key: testAPIKey, Passphrase: testVaultPassword}); e != nil {
		t.Fatal("inactive replacement", e)
	}
	env, e := s.readAIVault()
	if e != nil || env.Version != 1 || env.Mode != "" {
		t.Fatal("legacy test replacement", e)
	}
}
func TestAPICredentialControlledHTTPSChat(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	connection := admitDisposableAPI(t, s, "")
	calls := 0
	fixture := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer "+disposableAPIInput {
			t.Error("wrong credential")
		}
		copy := r.Clone(r.Context())
		u := *r.URL
		u.Scheme, u.Host = "https", "api.openai.com"
		copy.URL = &u
		res, err := (fixtureAITransport{}).RoundTrip(copy)
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		defer res.Body.Close()
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		_, _ = io.Copy(w, res.Body)
	}).(testOpenAITransport)
	res, err := runV2TestTurn(t, s, connection.Ref, admittedOpenAIModel, "Review saved sources", fixture.next)
	if err != nil || res.LastMessage == nil || calls < 1 {
		t.Fatalf("API-mode HTTPS V2 turn failed: err=%v calls=%d", err, calls)
	}
	s.provider.apiCredentials = false
	view, err := s.AIConnection()
	if err != nil || !view.Locked || len(s.provider.accounts[view.Ref].key) != 0 {
		t.Fatal("closed policy retained credential", err)
	}
}
