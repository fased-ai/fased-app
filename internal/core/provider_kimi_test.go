package core

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/providers"
)

func TestKimiInternationalPolicyAndRegionIsolation(t *testing.T) {
	t.Parallel()
	p, ok := providers.ProviderDefinitionFor("moonshot-intl")
	if !ok || p.Host != "api.moonshot.ai" {
		t.Fatal("missing explicit international API identity")
	}
	m := providers.RegistryForProvider(p.ID).Models[0]
	policy := providers.ModelPolicy(m.ID)
	if m.ID != "moonshot-intl/kimi-k3.1-pro" || m.Currency != "USD" || policy.Provider != p.ID || policy.InputMicrousdPerMillion != 2000000 || policy.CachedMicrousdPerMillion != 200000 || policy.OutputMicrousdPerMillion != 10000000 || policy.CacheMode != "kimi-implicit-5m" {
		t.Fatal("USD tariff/identity missing", m, policy)
	}
	if old := providers.ModelPolicy("kimi-k3.1-pro"); old.Model != "" {
		t.Fatal("mainland CNY tariff was relabelled as USD")
	}
	for _, method := range []string{"GET", "POST"} {
		path := providers.ProviderModelsPath(p.ID)
		if method == "POST" {
			path = "/v1/chat/completions"
		}
		r, _ := http.NewRequest(method, "https://api.moonshot.ai"+path, nil)
		if !providers.ProviderRequestAllowed(p.ID, r) || providers.ProviderRequestAllowed("moonshot", r) {
			t.Fatal("region route crossed account identity")
		}
	}
}

func TestKimiInternationalCatalogPreservesMainlandAccount(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	old := addNativeAccount(t, s, "moonshot", false)
	before, _ := s.AI.ReadAIVault(old.Ref)
	beforeBytes, _ := json.Marshal(before)
	current := addNativeAccount(t, s, "moonshot-intl", false)
	if len(current.Catalog.Models) != 1 || !current.Catalog.Models[0].Selectable || current.Provider == old.Provider {
		t.Fatal("international account unavailable or region conflated")
	}
	after, _ := s.AI.ReadAIVault(old.Ref)
	afterBytes, _ := json.Marshal(after)
	legacy, _ := s.AI.AIConnection(old.Ref)
	if !bytes.Equal(beforeBytes, afterBytes) || legacy.Catalog.Models[0].Selectable || legacy.Catalog.Models[0].Availability != "currency-unsupported" {
		t.Fatal("legacy CNY state changed")
	}
	seen := map[string]int{}
	for _, entry := range current.Catalog.Providers {
		seen[entry.ID]++
	}
	for _, id := range providers.CanonicalProviderOrder {
		if seen[id] != 1 {
			t.Fatalf("expected one catalog entry for %s, got %d", id, seen[id])
		}
	}
	if seen[old.Provider] != 1 || seen[current.Provider] != 1 || len(seen) != len(providers.CanonicalProviderOrder) {
		t.Fatal("regional identity missing or unexpected provider in shared catalog")
	}
	bad := before
	bad.Provider = "moonshot-intl"
	if _, err := s.AI.OpenAIVault(bad, testVaultPassword); err == nil {
		t.Fatal("region alteration bypassed encrypted account binding")
	}
	_, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", Ref: old.Ref, Provider: "moonshot-intl", Key: "fased-test-no-region-retarget", Passphrase: testVaultPassword})
	if err == nil {
		t.Fatal("existing mainland account silently changed region")
	}

}

func TestKimiLatestGenerationNamespace(t *testing.T) {
	t.Parallel()
	policy := providers.ModelPolicy("moonshot-intl/kimi-k3.1-pro")
	if !providers.NewerCompatibleGeneration("moonshot-intl/kimi-k3.2-pro", policy.Model) || providers.NewerCompatibleGeneration("moonshot-intl/kimi-k2.6", policy.Model) {
		t.Fatal("namespace bypassed latest-only check")
	}
}

func TestKimiHTTPErrorFailsClosedAndPreservesVault(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	a := addNativeAccount(t, s, "moonshot-intl", true)
	posts := 0
	rt := nativeHTTPSFixture(t, "moonshot-intl", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+disposableAPIInput {
			t.Error("credential binding changed")
		}
		if r.Method == "POST" {
			posts++
			w.WriteHeader(500)
			_, _ = io.WriteString(w, `{"error":{"message":"upstream failure"}}`)
			return
		}
		res, err := providers.CompatibleFixtureResponse(r, "moonshot-intl")
		if err != nil {
			w.WriteHeader(400)
			return
		}
		defer res.Body.Close()
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		io.Copy(w, res.Body)
	})
	approvePrivacy(t, s, providers.Disclosure{Ref: a.Ref, Model: "moonshot-intl/kimi-k3.1-pro", Purpose: "chat", Mode: "redacted"})
	if _, err := runV2TestTurn(t, s, a.Ref, "moonshot-intl/kimi-k3.1-pro", "Synthetic interrupted receipt", rt); err == nil || posts != 1 {
		t.Fatalf("expected HTTP 500 turn failure with 1 post, got posts=%d err=%v", posts, err)
	}
	vault, _ := ReadPrivateFile(s.AI.AiVaultPath())
	dir := s.dir
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after, _ := ReadPrivateFile(reopened.AI.AiVaultPath())
	if !bytes.Equal(vault, after) {
		t.Fatal("restart changed vault after failure")
	}
	_ = strings.TrimSpace
}
