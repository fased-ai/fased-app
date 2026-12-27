package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManifestCannotGrantModels(t *testing.T) {
	old := platform.ReadPrivateFile
	platform.ReadPrivateFile = os.ReadFile
	defer func() { platform.ReadPrivateFile = old }()
	dir := t.TempDir()
	raw := []byte(`{"version":1,"updatedAt":1795000000,"models":[{"provider":"openai","id":"gpt-unlisted"}]}`)
	if err := os.WriteFile(filepath.Join(dir, modelManifestFileName), raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"api-key", "cli"} {
		c := ProviderCatalog{State: "ready"}
		enrichCatalogFromDirManifest(dir, AIConnectionView{Provider: "openai", Ref: "acct", AuthMethod: method, LiveCallsEnabled: true}, &c)
		for _, m := range c.Models {
			if m.Selectable {
				t.Errorf("%s metadata granted an unlisted model", method)
			}
		}
	}
}
func TestEveryProviderReportsCapabilityContract(t *testing.T) {
	for _, p := range providerEntries() {
		b, _ := json.Marshal(p)
		var row map[string]any
		json.Unmarshal(b, &row)
		if row["capabilities"] == nil {
			t.Errorf("%s missing capabilities", p.ID)
		}
	}
}

func TestRegistrySingleRegistration(t *testing.T) {
	const sample = `{"version":1,"providers":{"sample":{"Name":"Sample","Order":1,"Host":"models.example.invalid","Protocol":"chat-completions","DiscoveryOnly":true}}}`
	defs, err := decodeDefinitions([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	original := definitions
	definitions = append(append([]providerDefinition(nil), original...), defs[0])
	defer func() { definitions = original }()
	rows := providerEntries()
	entry := rows[len(rows)-1]
	if entry.ID != "sample" || !CompatibleProvider(entry.ID) || ProviderModelsPath("sample") != "/v1/models" || ProviderOrigin("sample") != "https://models.example.invalid" || entry.Capabilities.TaskMethod != "" || len(loadNativeRegistries(definitions)) != len(nativeRegistries) {
		t.Fatal("descriptor did not reach the adapter and catalog")
	}
	for _, bad := range []string{strings.Replace(sample, "true", `true,"TaskMethod":"cli"`, 1), strings.Replace(sample, "models.example.invalid", "host/extra", 1), strings.Replace(sample, "chat-completions", "shell", 1), strings.Replace(sample, "Order", "Unknown", 1), strings.Replace(sample, "version\":1", "version\":0", 1)} {
		if _, err := decodeDefinitions([]byte(bad)); err == nil {
			t.Error("accepted invalid descriptor")
		}
	}
	for _, p := range rows {
		if p.Capabilities.Version != 1 || p.Capabilities.Protocol == "" || p.Capabilities.Destination == "" || p.Capabilities.Platform == "" || len(p.Methods) == 0 {
			t.Errorf("%s incomplete", p.ID)
		}
		for _, method := range []string{"local", "api-key", "sign-in", "cli", "oauth"} {
			v := AIConnectionView{Provider: p.ID, Ref: "one", AuthMethod: method, LiveCallsEnabled: true, PlanUse: true, Catalog: ProviderCatalog{State: "ready", Models: []ProviderModel{{ID: "m", Provider: p.ID, ConnectionRef: "one", Method: method, Selectable: true, Availability: "available"}}}}
			if c := accountCapabilities(v); c.TaskCandidate != (method == p.Capabilities.TaskMethod) {
				t.Errorf("eligibility mismatch %s %s", p.ID, method)
			}
			v.Locked = true
			if c := accountCapabilities(v); c.Chat || c.TaskCandidate || c.Reason == "" {
				t.Fatal("locked capability leak")
			}
			v.Locked = false
			v.Catalog.Models[0].ConnectionRef = "another"
			if accountCapabilities(v).Chat {
				t.Fatal("foreign account model enabled")
			}
		}
	}
}

func TestEndpointPricingIsProviderScoped(t *testing.T) {
	s := &Connections{}
	id := RegistryForProvider("openai").Models[0].ID
	if _, known := s.EstimateCost("openai", id, 1000, 0, 10); !known {
		t.Fatal("lost native price")
	}
	for _, provider := range []string{"compatible", "private-gpu"} {
		if _, known := s.EstimateCost(provider, id, 1000, 0, 10); known {
			t.Errorf("%s inherited another provider's price", provider)
		}
	}
}

func TestLocalTaskModelEligibility(t *testing.T) {
	m := ProviderModel{Provider: "local", ConnectionRef: "one", Method: "local", ID: "remote:CLOUD", Selectable: true, Availability: "available"}
	v := AIConnectionView{Provider: "local", Ref: "one", AuthMethod: "local", LiveCallsEnabled: true, Catalog: ProviderCatalog{State: "ready", Models: []ProviderModel{m}}}
	if c := accountCapabilities(v); c.TaskCandidate || c.TaskReason == "" {
		t.Error("cloud-only catalog offered local scheduling")
	}
	m.ID = "qwen"
	v.Catalog.Models = append(v.Catalog.Models, m)
	if !accountCapabilities(v).TaskCandidate {
		t.Error("local model unavailable")
	}
}

func TestResearchEligibilityByConnection(t *testing.T) {
	for _, tc := range []struct {
		provider, method, binary string
		task, research           bool
	}{
		{"openai", "cli", "codex", false, false}, {"google", "cli", "antigravity", false, false}, {"openai", "api-key", "", true, false}, {"local", "local", "", true, true},
	} {
		v := AIConnectionView{Provider: tc.provider, Ref: "one", AuthMethod: tc.method, Binary: tc.binary, Endpoint: "http://127.0.0.1:11434/v1", LiveCallsEnabled: true, Catalog: ProviderCatalog{State: "ready", Models: []ProviderModel{{ID: "m", Provider: tc.provider, ConnectionRef: "one", Method: tc.method, Selectable: true, Availability: "available"}}}}
		c := accountCapabilities(v)
		raw, _ := json.Marshal(c)
		if !c.Chat || c.TaskCandidate != tc.task || c.ResearchCandidate != tc.research {
			t.Errorf("%s/%s: %s", tc.provider, tc.method, raw)
		}
	}
}

func TestConnectionLockOwnsRuntime(t *testing.T) {
	var a, b Connections
	ended := make(chan struct{})
	close(ended)
	stops := 0
	session := func() *codexAppServerSession {
		return &codexAppServerSession{closedCh: make(chan struct{}), readerDone: ended, stderrDone: ended, killFn: func() { stops++ }}
	}
	idle, busy, other := session(), session(), session()
	busy.inUse = true
	a.codex.sessions = []*codexAppServerSession{idle, busy}
	b.codex.sessions = []*codexAppServerSession{other}
	a.LockAIConnection()
	if stops != 1 || len(a.codex.sessions) != 1 || a.codex.sessions[0] != busy || b.codex.gen != 0 {
		t.Fatal("lock must stop only the owner's idle session")
	}
	a.codex.release(busy, true)
	a.LockAIConnection()
	if stops != 2 || len(a.codex.sessions) != 0 || len(b.codex.sessions) != 1 {
		t.Fatal("stale turn returned to pool or another owner was stopped")
	}
	b.LockAIConnection()
	if stops != 3 {
		t.Fatal("each runtime must close exactly once")
	}
}
