package providers

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// Reviewed at build time. A model manifest cannot install a transport or change a destination.
type providerDefinition struct {
	DiscoveryOnly                                                             bool
	SpendLimits                                                               bool
	Order                                                                     int
	ID                                                                        string `json:"-"`
	Name, Host, Version, Protocol, BasePath, ModelsPath, Login, Family, Route string
	TaskMethod, DisplayName                                                   string
}

//go:embed capabilities.json
var descriptorData []byte

func decodeDefinitions(raw []byte) ([]providerDefinition, error) {
	var doc struct {
		Version   int
		Providers map[string]providerDefinition
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !UniqueJSON(raw, 2048) || dec.Decode(&doc) != nil || doc.Version != 1 || len(doc.Providers) == 0 {
		return nil, errors.New("invalid provider directory")
	}
	out := make([]providerDefinition, len(doc.Providers))
	for id, p := range doc.Providers {
		if !validProviderID.MatchString(id) || p.Order < 1 || p.Order > len(out) || out[p.Order-1].ID != "" || p.Name == "" || !validHost.MatchString(p.Host) {
			return nil, errors.New("invalid provider identity or order")
		}
		for _, path := range []string{p.BasePath, p.ModelsPath} {
			if path != "" && (!strings.HasPrefix(path, "/") || strings.ContainsAny(path, " ?#@:\\") || strings.Contains(path, "..")) {
				return nil, errors.New("invalid provider path")
			}
		}
		if p.DiscoveryOnly && (p.Protocol != "chat-completions" || p.Login != "" || p.TaskMethod != "") {
			return nil, errors.New("invalid discovery-only provider")
		}
		switch p.Protocol {
		case "responses", "loopback", "chat-completions", "messages":
		default:
			return nil, errors.New("invalid provider adapter")
		}
		if p.TaskMethod != "" && (p.TaskMethod != "local" && p.TaskMethod != "api-key" || (p.TaskMethod == "local") != (p.Protocol == "loopback")) {
			return nil, errors.New("unsupported scheduled method")
		}
		if p.Family != "" && doc.Providers[p.Family].Name == "" {
			return nil, errors.New("unknown family")
		}
		p.ID = id
		out[p.Order-1] = p
	}
	return out, nil
}

var validProviderID = regexp.MustCompile("^[a-z][a-z0-9-]{0,39}$")
var validHost = regexp.MustCompile("^[a-z0-9-]+([.][a-z0-9-]+)+$")
var definitions = func() []providerDefinition {
	d, err := decodeDefinitions(descriptorData)
	if err != nil {
		panic(err)
	}
	return d
}()
var CanonicalProviderOrder = func() []string {
	ids := make([]string, 0, len(definitions))
	for _, p := range definitions {
		ids = append(ids, p.ID)
	}
	return ids
}()

func ProviderDefinitionFor(id string) (providerDefinition, bool) {
	if id == "" {
		id = "openai"
	}
	for _, p := range definitions {
		if id == p.ID {
			return p, true
		}
	}
	return providerDefinition{}, false
}

// QuotaDefault is a meter, never a grant to use a model or spend money.
type QuotaDefault struct {
	ID, Label, Unit      string
	DailyUSD, MonthlyUSD float64
	RPM                  int
}

func QuotaDefaults() []QuotaDefault {
	// Preserve historical limits and the DeepSeek meter even without a native route.
	priced := [...]QuotaDefault{
		{"openai", "OpenAI", "usd", 20, 250, 60},
		{"anthropic", "Anthropic", "usd", 20, 250, 60},
		{"google", "Google Gemini", "usd", 15, 200, 60},
		{"deepseek", "DeepSeek", "usd", 15, 200, 60},
		{"xai", "xAI (Grok)", "usd", 15, 200, 60},
		{"openrouter", "OpenRouter", "usd", 15, 200, 60},
	}
	out := make([]QuotaDefault, len(priced), len(priced)+len(definitions))
	copy(out, priced[:])
	for _, p := range definitions {
		if !slices.ContainsFunc(priced[:], func(q QuotaDefault) bool { return q.ID == p.ID }) {
			out = append(out, QuotaDefault{ID: p.ID, Label: p.Name, Unit: "credits"})
		}
	}
	return out
}

type ProviderCapabilities struct {
	SpendLimits  bool     `json:"spendLimits,omitempty"`
	Health       string   `json:"health"`
	Tools        string   `json:"tools"`
	Installation string   `json:"installation"`
	Policy       string   `json:"policy"`
	Version      int      `json:"version"`
	Protocol     string   `json:"protocol"`
	Destination  string   `json:"destination"`
	Platform     string   `json:"platform"`
	Runtimes     []string `json:"runtimes,omitempty"`
	Discovery    string   `json:"discovery"`
	ReviewedAt   int64    `json:"reviewedAt"`
	Provenance   string   `json:"provenance"`
	Retention    string   `json:"retention"`
	TaskMethod   string   `json:"taskMethod,omitempty"`
}

func (p providerDefinition) entry() ProviderEntry {
	reg := RegistryForProvider(p.ID)
	c := ProviderCapabilities{SpendLimits: p.SpendLimits, Health: "explicit probe", Tools: "separate grant", Installation: "manual", Policy: "bundled-v1", Version: 1, Protocol: p.Protocol, Destination: p.Host, Platform: runtime.GOOS + "/" + runtime.GOARCH, Discovery: ProviderModelsPath(p.ID), ReviewedAt: reg.ReviewedAt, Provenance: reg.Sources["contract"], Retention: "unverified", TaskMethod: p.TaskMethod}
	if endpointProvider(p.ID) {
		c.Destination = "Owner-selected HTTPS endpoint"
	}
	if c.Provenance == "" {
		c.Provenance = "bundled/" + p.ID
	}
	for _, spec := range cliSpecsForProvider(p.ID) {
		c.Runtimes = append(c.Runtimes, spec.Binary)
		if spec.Binary == "codex" {
			c.Installation = "verified Codex or manual"
		}
	}
	entry := ProviderEntry{ID: p.ID, Name: p.Name, Family: p.Family, Route: p.Route, Capabilities: c, Methods: []ProviderMethod{{ID: "api-key", Name: "API key"}}}
	if p.ID == "moonshot" {
		entry.Name = "Kimi"
	}
	if p.Protocol == "loopback" {
		entry.Capabilities.Destination = "loopback"
		entry.Methods = []ProviderMethod{{ID: "local", Name: "Local server"}}
		entry.Servers = LocalServerPresets()
	}
	if p.Login != "" {
		entry.Methods = append(entry.Methods, ProviderMethod{ID: "sign-in", Name: p.Login})
	}
	return entry
}
func providerEntries() []ProviderEntry {
	entries := make([]ProviderEntry, 0, len(definitions))
	for _, p := range definitions {
		entries = append(entries, p.entry())
	}
	return entries
}

type AccountCapabilities struct {
	Runtime           string `json:"runtime"`
	Discovery         string `json:"discovery"`
	Expiry            string `json:"expiry"`
	Destination       string `json:"destination"`
	Chat              bool   `json:"chat"`
	TaskCandidate     bool   `json:"taskCandidate"`
	ResearchCandidate bool   `json:"researchCandidate"`
	Reason            string `json:"reason,omitempty"`
	TaskReason        string `json:"taskReason,omitempty"`
	Pricing           string `json:"pricing"`
	Usage             string `json:"usage"`
}

// These memberships use API-key transport but have no per-token tariff.
func membershipQuota(provider string) bool {
	return provider == "kimi-code" || provider == "ollama-cloud"
}

func taskModelAllowed(id, method, model string) bool {
	p, ok := ProviderDefinitionFor(id)
	return id != "" && ok && method != "" && method == p.TaskMethod && model != "" &&
		(method != "local" || !strings.Contains(strings.ToLower(model), "cloud"))
}

func (p providerDefinition) supportsAccount(v AIConnectionView) bool {
	switch v.AuthMethod {
	case "api-key":
		return p.Protocol != "loopback"
	case "local":
		return p.Protocol == "loopback"
	case "sign-in":
		return p.ID == "openai" && p.Login != ""
	case "oauth":
		return p.ID == "google" && p.Login != ""
	case "cli":
		_, ok := cliSpecForTarget(p.ID, v.Binary)
		return v.Binary != "" && ok
	}
	return false
}

const scheduledUnavailable = "This connection does not support scheduled Tasks. Choose a local model or another eligible connection."

func scheduledReason(v AIConnectionView) string {
	if v.AuthMethod == "cli" {
		return "Chat available. Fased cannot verify runtime isolation and prevent paid overage for scheduled Tasks. Choose a local model."
	}
	return scheduledUnavailable
}

func accountCapabilities(v AIConnectionView) AccountCapabilities {
	p, ok := ProviderDefinitionFor(v.Provider)
	c := AccountCapabilities{Runtime: p.Protocol, Discovery: "account list", Expiry: "unreported", Destination: p.Host, Pricing: "unknown", Usage: "unreported"}
	if endpointProvider(v.Provider) {
		c.Destination = v.Endpoint
	}
	switch v.AuthMethod {
	case "local":
		c.Destination = v.Endpoint
		c.Pricing = "local resources"
	case "sign-in", "cli":
		c.Destination = p.Name
		if v.AuthMethod == "cli" {
			c.Runtime = v.Binary
			c.Discovery = "runtime presets"
			if v.Binary == "codex" || v.Binary == "antigravity" {
				c.Discovery = "account list"
			}
		} else {
			c.Runtime = "sign-in"
		}
		c.Pricing = "plan terms"
	case "oauth":
		c.Pricing = "project billing"
	}
	if membershipQuota(v.Provider) {
		c.Pricing = "plan terms"
	}
	if len(v.Catalog.RateWindows) > 0 {
		c.Usage = "quota reported"
	}
	switch {
	case !ok || v.Provider == "" || v.Ref == "":
		c.Reason = "Connect an account"
	case !p.supportsAccount(v):
		c.Reason = "Unsupported account method"
	case v.Disabled:
		c.Reason = "Enable this account"
	case v.Locked:
		c.Reason = "Unlock this account"
	case v.PlanPaused:
		c.Reason = "Review account access"
	case v.AuthMethod == "sign-in" && !v.PlanUse:
		c.Reason = "Approve plan access"
	case v.TestOnly:
		c.Reason = "Test account"
	case v.Catalog.State == "failed":
		c.Reason = "Discovery failed. Check the connection and retry"
	case v.Catalog.State == "loading":
		c.Reason = "Checking models"
	case !v.LiveCallsEnabled:
		c.Reason = "Live inference disabled"
	default:
		for _, m := range v.Catalog.Models {
			if m.ConnectionRef != v.Ref || m.Provider != v.Provider || m.Method != v.AuthMethod || !m.Selectable || m.Availability != "available" {
				continue
			}
			c.Chat = true
			c.TaskCandidate = c.TaskCandidate || taskModelAllowed(v.Provider, v.AuthMethod, m.ID)
			if m.ID == v.Model && m.Policy != nil && m.Policy.InputMicrousdPerMillion > 0 && m.Policy.OutputMicrousdPerMillion > 0 && v.AuthMethod == "api-key" {
				c.Pricing = "estimated rates"
			}
		}
		if !c.Chat {
			c.Reason = "Refresh available models"
			for _, m := range v.Catalog.Models {
				if m.Availability == "stale" {
					c.Reason = "Model list expired. Refresh models"
					break
				}
			}
		}
	}
	c.ResearchCandidate = c.TaskCandidate && researchConnection(v)
	if !c.TaskCandidate {
		c.TaskReason = c.Reason
		if c.TaskReason == "" {
			c.TaskReason = scheduledReason(v)
		}
	}
	return c
}

// Account operations are built from reviewed code only. Neither a descriptor
// nor an imported model can supply a transport, executable or health callback.
type accountAdapter interface {
	discover(context.Context, AIConnectionView, http.RoundTripper) ModelDiscovery
	Probe(context.Context, string, string, string) (string, error)
}

var _ accountAdapter = (*Connections)(nil)

func (s *Connections) discover(ctx context.Context, v AIConnectionView, rt http.RoundTripper) ModelDiscovery {
	p, ok := ProviderDefinitionFor(v.Provider)
	if !ok || v.Provider == "" {
		return ModelDiscovery{State: "failed"}
	}
	if v.AuthMethod == "cli" {
		if p.ID == "google" && v.Binary == "antigravity" {
			spec, _ := cliSpecForTarget(p.ID, v.Binary)
			st := probeAntigravityACPWithConfig(ctx, s.cliRunner(), spec, v.BinaryPath, v.ConfigDir)
			if !st.Authenticated || len(st.Models) == 0 {
				return ModelDiscovery{State: "failed"}
			}
			now := s.Now()
			d := ModelDiscovery{State: "ready", Source: "acp:session/new", FetchedAt: now.Unix(), ExpiresAt: now.Add(ProviderModelCacheTTL).Unix()}
			for _, id := range st.Models {
				d.Models = append(d.Models, DiscoveredModel{ID: id, OwnedBy: p.ID})
			}
			return d
		}
		if p.ID != "openai" || v.Binary != "codex" {
			return ModelDiscovery{State: "unverified"}
		}
		d := codexModels(ctx, s.cliRunner(), v, s.Now())
		d.Source = "codex:model/list"
		return d
	}
	client := http.Client{Transport: AuthenticatedAITransport{Store: s, Ref: v.Ref, Next: rt, ModelsOnly: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("provider redirect refused") }}
	return FetchProviderModelList(ctx, &client, p.ID, s.Now(), v.AuthMethod)
}
