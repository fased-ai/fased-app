package core

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestKimiCodeInteractiveContract(t *testing.T) {
	t.Parallel()
	p, ok := providerDefinitionFor("kimi-code")
	if !ok || p.Host != "api.kimi.ai" {
		t.Fatal("missing distinct Kimi Code membership connector")
	}
	for _, id := range []string{"kimi-code/k3.1-pro", "kimi-code/k3.1-pro-highspeed"} {
		policy := openAIModelPolicy(id)
		if policy.Model != id || !unmeteredPolicy(&policy) || policy.InputMicrousdPerMillion != 0 || policy.OutputMicrousdPerMillion != 0 {
			t.Fatal("membership quota must not be treated as an API dollar tariff")
		}
	}
	if validAICredential("kimi-code", disposableAPIInput) || !validAICredential("kimi-code", "sk-kimi-disposable-fixture-key-only") || validAICredential("moonshot-intl", "sk-kimi-disposable-fixture-key-only") {
		t.Fatal("membership and platform keys must remain separate")
	}
}

func TestKimiCodeAccountChatAndRestart(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	old := addNativeAccount(t, s, "moonshot-intl", false)
	before, _ := s.readAIVault(old.Ref)
	preserved, _ := json.Marshal(before)
	s.provider.apiCredentials = true
	key := "sk-kimi-disposable-fixture-key-only"
	account, err := s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "add", Provider: "kimi-code", Name: "Personal Kimi Code", CredentialMode: "kimi-code", Key: key, Passphrase: testVaultPassword})
	if err != nil || account.Locked || !account.LiveCallsEnabled || account.AuthMethod != "api-key" || len(account.Catalog.Models) != 2 {
		t.Fatal("membership account", account, err)
	}
	for _, m := range account.Catalog.Models {
		if !m.Selectable || m.Policy == nil || !unmeteredPolicy(m.Policy) {
			t.Fatal("account discovery/policy missing", m)
		}
	}
	model := "kimi-code/k3.1-pro"
	posts := 0
	rt := nativeHTTPSFixture(t, "kimi-code", func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "api.kimi.ai" || r.Header.Get("Authorization") != "Bearer "+key || r.UserAgent() != "Fased" {
			t.Error("membership route or true client identity changed")
		}
		if r.Method == "POST" {
			posts++
			raw, _ := io.ReadAll(r.Body)
			var wire map[string]any
			json.Unmarshal(raw, &wire)
			if wire["model"] != "k3.1-pro" || wire["stream"] != true {
				t.Error("wrong model or streaming disabled", string(raw))
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		response, e := compatibleFixtureResponse(r, "kimi-code")
		if e != nil {
			t.Error(e)
			w.WriteHeader(400)
			return
		}
		defer response.Body.Close()
		w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
		io.Copy(w, response.Body)
	})
	res, err := runV2TestTurn(t, s, account.Ref, model, "Summarize this synthetic note", rt)
	if err != nil || res.LastMessage == nil || posts != 1 {
		t.Fatal("shared V2 Chat completion failed", err, posts)
	}
	afterOld, _ := s.readAIVault(old.Ref)
	retained, _ := json.Marshal(afterOld)
	if !bytes.Equal(preserved, retained) {
		t.Fatal("platform account changed")
	}
	vault, _ := ReadPrivateFile(s.aiVaultPath())
	if bytes.Contains(vault, []byte(key)) {
		t.Fatal("key stored as plaintext")
	}
	dir := s.dir
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatal("restart", err)
	}
	defer reopened.Close()
	locked, _ := reopened.AIConnection(account.Ref)
	if !locked.Locked {
		t.Fatal("restart retained authority")
	}
	reopened.providerFixture = true
	reopened.provider.apiCredentials = true
	unlocked, err := reopened.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: account.Ref, Passphrase: testVaultPassword})
	if err != nil || unlocked.Locked || !modelChoice(unlocked, model).Selectable {
		t.Fatal("reconnect", err)
	}
	_, err = reopened.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", Ref: account.Ref, Provider: "moonshot-intl", CredentialMode: "moonshot-intl", Key: disposableAPIInput, Passphrase: testVaultPassword})
	if err == nil {
		t.Fatal("membership silently migrated to metered API")
	}
}

func TestKimiCodeReceiptAndDispatchRefusals(t *testing.T) {
	t.Parallel()
	policy := openAIModelPolicy("kimi-code/k3.1-pro")
	s := fixtureStore(t)
	s.provider.apiCredentials = true
	account, err := s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "add", Provider: "kimi-code", CredentialMode: "kimi-code", Key: "sk-kimi-disposable-fixture-key-only", Passphrase: testVaultPassword})
	if err != nil {
		t.Fatal(err)
	}
	posts := 0
	rt := nativeHTTPSFixture(t, "kimi-code", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts++
			w.WriteHeader(429)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"error":{"type":"rate_limit_error","message":"quota reached"}}`)
			return
		}
		res, e := compatibleFixtureResponse(r, "kimi-code")
		if e != nil {
			w.WriteHeader(400)
			return
		}
		defer res.Body.Close()
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		io.Copy(w, res.Body)
	})
	if _, err = runV2TestTurn(t, s, account.Ref, policy.Model, "synthetic", rt); err == nil || posts != 1 {
		t.Fatal("quota HTTP 429 did not fail closed", posts, err)
	}
	if !newerCompatibleGeneration("kimi-code/k3.2-pro", policy.Model) || newerCompatibleGeneration("kimi-code/k3-pro", policy.Model) {
		t.Fatal("latest model guard lost namespace")
	}
	_ = strings.TrimSpace
}
