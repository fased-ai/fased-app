package core

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/fased-ai/fased-app/internal/providers"
)

func TestOllamaCloudSupportedAccountContract(t *testing.T) {
	t.Parallel()
	p, ok := providers.ProviderDefinitionFor("ollama-cloud")
	if !ok || p.Host != "ollama.com" {
		t.Fatal("documented direct Ollama Cloud key route is missing")
	}
	policy := providers.ModelPolicy("ollama-cloud/gemma4:31b")
	if !providers.UnmeteredPolicy(&policy) || policy.InputMicrousdPerMillion != 0 || policy.OutputMicrousdPerMillion != 0 {
		t.Fatal("cloud quota cannot become an invented API tariff")
	}
}

func TestOllamaCloudAccountChatTasksMemoryAndRestart(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"ollama-cloud"} {
		t.Run(provider, func(t *testing.T) {
			s := fixtureStore(t)
			old := saveTestConnection(t, s)
			a := addNativeAccount(t, s, provider, true)
			calls := 0
			transport := nativeHTTPSFixture(t, provider, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method == "POST" {
					raw, _ := io.ReadAll(r.Body)
					var body map[string]any
					json.Unmarshal(raw, &body)
					if _, ok := body["response_format"]; ok {
						t.Error("unsupported cloud structured-output option")
					}
					r.Body = io.NopCloser(bytes.NewReader(raw))
				}
				p, _ := providers.ProviderDefinitionFor(provider)
				if r.Host != p.Host {
					t.Error("wrong Host")
				}
				if provider == "anthropic" {
					if r.Header.Get("X-Api-Key") != disposableAPIInput || r.Header.Get("Anthropic-Version") != p.Version || r.Header.Get("Authorization") != "" {
						t.Error("wrong Messages credentials")
					}
				} else if r.Header.Get("Authorization") != "Bearer "+disposableAPIInput || r.Header.Get("X-Api-Key") != "" {
					t.Error("wrong Bearer credentials")
				}
				copy := r.Clone(r.Context())
				u := *r.URL
				u.Scheme, u.Host = "https", p.Host
				copy.URL = &u
				var res *http.Response
				var err error
				if providers.CompatibleProvider(provider) {
					res, err = providers.CompatibleFixtureResponse(copy, provider)
				} else {
					res, err = providers.NativeFixtureResponse(copy, provider)
				}
				if err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				defer res.Body.Close()
				w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
				io.Copy(w, res.Body)
			})
			if _, err := s.AI.RefreshProviderModels(t.Context(), a.Ref, transport); err != nil {
				t.Fatal(err)
			}
			a, _ = s.AI.AIConnection(a.Ref)
			model := providers.RegistryForProvider(provider).Models[0].ID
			approvePrivacy(t, s, providers.Disclosure{Ref: a.Ref, Model: model, Mode: "redacted", Purpose: "chat"})
			checkMembershipUsage(t, s)
			res, err := runV2TestTurn(t, s, a.Ref, model, "Native HTTPS fixture", transport)
			if err != nil || res.LastMessage == nil || calls < 2 {
				t.Fatal("controlled ollama-cloud V2 completion failed", calls, err)
			}
			_ = old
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
			locked, _ := reopened.AI.AIConnection(a.Ref)
			after, _ := ReadPrivateFile(reopened.AI.AiVaultPath())
			if !locked.Locked || !bytes.Equal(vault, after) {
				t.Fatal("restart lost ollama-cloud account vault", locked)
			}
		})
	}
}

func TestOllamaServerCloudRefusesLocalRoute(t *testing.T) {
	t.Parallel()
	localProviderJoinedJourney(t, "ollama", "gemma4:cloud")
	p := providers.LocalModelPolicy("gemma4:cloud")
	if !providers.OllamaRelayPolicy(&p) {
		t.Fatal("server cloud relay policy mismatch")
	}
	if !providers.NewerProviderRecordForID(p.Model, providers.DiscoveredModel{ID: "gemma5:cloud"}, nil) {
		t.Fatal("server cloud alias bypassed latest family")
	}
}

func checkMembershipUsage(t *testing.T, s *Store) {
	t.Helper()
	s.AI.RecordServiceUsage = func(_ context.Context, id string, usd float64, tokens int64) {
		if usd != 0 || tokens <= 0 {
			t.Errorf("membership %s metered %v USD, %d tokens", id, usd, tokens)
		}
	}
}
