package core

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

func TestOllamaCloudSupportedAccountContract(t *testing.T) {
	t.Parallel()
	p, ok := providerDefinitionFor("ollama-cloud")
	if !ok || p.Host != "ollama.com" {
		t.Fatal("documented direct Ollama Cloud key route is missing")
	}
	policy := openAIModelPolicy("ollama-cloud/gemma4:31b")
	if !unmeteredPolicy(&policy) || policy.InputMicrousdPerMillion != 0 || policy.OutputMicrousdPerMillion != 0 {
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
				p, _ := providerDefinitionFor(provider)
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
				if compatibleProvider(provider) {
					res, err = compatibleFixtureResponse(copy, provider)
				} else {
					res, err = nativeFixtureResponse(copy, provider)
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
			if _, err := s.refreshProviderModels(t.Context(), a.Ref, transport); err != nil {
				t.Fatal(err)
			}
			a, _ = s.AIConnection(a.Ref)
			model := registryForProvider(provider).Models[0].ID
			res, err := runV2TestTurn(t, s, a.Ref, model, "Native HTTPS fixture", transport)
			if err != nil || res.LastMessage == nil || calls < 2 {
				t.Fatal("controlled ollama-cloud V2 completion failed", calls, err)
			}
			_ = old
			vault, _ := ReadPrivateFile(s.aiVaultPath())
			dir := s.dir
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			locked, _ := reopened.AIConnection(a.Ref)
			after, _ := ReadPrivateFile(reopened.aiVaultPath())
			if !locked.Locked || !bytes.Equal(vault, after) {
				t.Fatal("restart lost ollama-cloud account vault", locked)
			}
		})
	}
}

func TestOllamaServerCloudReusesLocalEngine(t *testing.T) {
	t.Parallel()
	localProviderJoinedJourney(t, "ollama", "gemma4:cloud")
	p := localModelPolicy("gemma4:cloud")
	if !ollamaRelayPolicy(&p) {
		t.Fatal("server cloud relay policy mismatch")
	}
	if !newerProviderRecordForID(p.Model, discoveredModel{ID: "gemma5:cloud"}, nil) {
		t.Fatal("server cloud alias bypassed latest family")
	}
}
