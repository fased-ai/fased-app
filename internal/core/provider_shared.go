package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/news"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/providersecrets"
)

const (
	providerActivationEnabled = true
	admittedOpenAIModel       = "gpt-6.1-terra"
	legacyOpenAIModel         = "gpt-4.1-mini-2025-04-14"
	fixtureAIModel            = "fixture-openai-v1"
	planSignInWire            = "openai-signin-v2"
)

func planSignInPolicy(policy *OpenAIModelPolicy) bool {
	return policy != nil && policyProvider(policy) == "openai" && policy.WireVersion == planSignInWire
}

type OpenAIModelPolicy struct {
	Provider                 string `json:"provider,omitempty"`
	WireVersion              string `json:"wireVersion,omitempty"`
	APIVersion               string `json:"apiVersion,omitempty"`
	BillableOutputTokens     int64  `json:"billableOutputTokens,omitempty"`
	MaxRequestBudgetMicrousd int64  `json:"maxRequestBudgetMicrousd,omitempty"`
	Reasoning                string `json:"reasoning,omitempty"`
	CacheMode                string `json:"cacheMode,omitempty"`
	ID                       string `json:"id"`
	Model                    string `json:"model"`
	ReviewedAt               int64  `json:"reviewedAt"`
	ExpiresAt                int64  `json:"expiresAt"`
	ContextTokens            int64  `json:"contextTokens"`
	OutputTokens             int64  `json:"outputTokens"`
	InputMicrousdPerMillion  int64  `json:"inputMicrousdPerMillion"`
	CachedMicrousdPerMillion int64  `json:"cachedMicrousdPerMillion"`
	OutputMicrousdPerMillion int64  `json:"outputMicrousdPerMillion"`
	ModelSource              string `json:"modelSource"`
	TariffSource             string `json:"tariffSource"`
	TokenSource              string `json:"tokenSource"`
}

type OpenAIAdmission struct {
	State               string `json:"state"`
	WireSHA256          string `json:"wireSha256"`
	AccessAt            int64  `json:"accessAt"`
	ModelRecordSHA256   string `json:"modelRecordSha256"`
	CountedAt           int64  `json:"countedAt"`
	InputTokens         int64  `json:"inputTokens"`
	CountPayloadSHA256  string `json:"countPayloadSha256"`
	CountResponseSHA256 string `json:"countResponseSha256"`
	GenerationAttempted bool   `json:"generationAttempted"`
}

func uniqueAIJSON(raw []byte, budgets ...int) bool {
	return providers.UniqueJSON(raw, budgets...)
}

func openAIRequestAllowed(r *http.Request) bool {
	if r.URL.Scheme != "https" || r.URL.Host != "api.openai.com" || r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.Fragment != "" || r.URL.User != nil {
		return false
	}
	modelID := strings.TrimPrefix(r.URL.Path, "/v1/models/")
	known := validProviderModelID(modelID) && !strings.Contains(modelID, "/") && !strings.Contains(modelID, "..")
	return (r.Method == "GET" && (r.URL.Path == "/v1/models" || strings.HasPrefix(r.URL.Path, "/v1/models/") && known)) ||
		(r.Method == "POST" && (r.URL.Path == "/v1/responses" || r.URL.Path == "/v1/responses/input_tokens"))
}

func openAIModelPolicy(ids ...string) OpenAIModelPolicy {
	id := admittedOpenAIModel
	if len(ids) > 0 {
		id = ids[0]
	}
	if id == legacyOpenAIModel {
		reviewed := time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC).Unix()
		return OpenAIModelPolicy{
			ID: "openai-text-standard-2026-10-21-v1", Model: legacyOpenAIModel,
			ReviewedAt: reviewed, ExpiresAt: reviewed + 30*86400, ContextTokens: 1047576, OutputTokens: 32768,
			InputMicrousdPerMillion: 400000, CachedMicrousdPerMillion: 100000, OutputMicrousdPerMillion: 1600000,
			ModelSource:  "https://developers.openai.com/api/docs/models/gpt-4.1-mini",
			TariffSource: "https://developers.openai.com/api/docs/pricing",
			TokenSource:  "https://developers.openai.com/api/reference/resources/responses/subresources/input_tokens/methods/count",
		}
	}
	if m, ok := currentProviderModel(id); ok && modelProvider(m) == "local" {
		return localModelPolicy(id)
	}
	m, ok := currentProviderModel(id)
	if !ok || m.Currency != "" && m.Currency != "USD" {
		return OpenAIModelPolicy{}
	}
	reg := registryForProvider(modelProvider(m))
	p := OpenAIModelPolicy{
		ID: fmt.Sprintf("%s-latest-v%d-%d:%s", modelProvider(m), reg.Version, reg.ReviewedAt, id), Model: id,
		Reasoning: m.Reasoning, ReviewedAt: reg.ReviewedAt, ExpiresAt: reg.ExpiresAt,
		ContextTokens: m.ContextTokens, OutputTokens: m.OutputTokens,
		InputMicrousdPerMillion: m.Input, CachedMicrousdPerMillion: m.Cached, OutputMicrousdPerMillion: m.Output,
		ModelSource: m.Source, TariffSource: reg.Sources["pricing"],
	}
	if modelProvider(m) == "openai" {
		p.CacheMode = "explicit"
		p.TokenSource = "https://developers.openai.com/api/reference/resources/responses/subresources/input_tokens/methods/count"
	} else {
		p.Provider = modelProvider(m)
		p.MaxRequestBudgetMicrousd = maxModelBudget(id)
		p.WireVersion = p.Provider + "-responses-v1"
		if compatibleProvider(p.Provider) {
			if p.Provider == "moonshot-intl" {
				p.CacheMode = "kimi-implicit-5m"
			}
			p.WireVersion = p.Provider + "-chat-v1"
			if p.Provider == "openrouter" {
				p.CachedMicrousdPerMillion = p.InputMicrousdPerMillion
			}
			p.TokenSource = reg.Sources["contract"]
			return p
		}
		if p.Provider == "anthropic" {
			p.WireVersion = "anthropic-messages-v1"
			p.APIVersion = "2026-10-21"
			p.TokenSource = "https://platform.claude.com/docs/en/api/messages/count_tokens"
		} else {
			p.BillableOutputTokens = m.BillableOutputTokens
			p.TokenSource = "https://docs.x.ai/developers/rest-api-reference/inference/other"
		}
	}
	return p
}

func (s *Store) aiExecutionAvailable(fixture bool) bool {
	s.provider.mu.Lock()
	defer s.provider.mu.Unlock()
	return fixture || s.provider.apiCredentials
}

func newsHash(b []byte) string       { return news.Hash(b) }
func newsPublicIP(a netip.Addr) bool { return news.PublicIP(a) }

func validAgentText(v string, max int, required bool) bool {
	return (!required || strings.TrimSpace(v) != "") && len(v) <= max && !strings.ContainsRune(v, 0)
}

// ProviderCatalog describes selection, not authority.
type ProviderMethod struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type ProviderEntry struct {
	Family  string              `json:"family,omitempty"`
	Route   string              `json:"route,omitempty"`
	ID      string              `json:"id"`
	Name    string              `json:"name"`
	Methods []ProviderMethod    `json:"methods"`
	Servers []LocalServerPreset `json:"servers,omitempty"`
}
type ProviderModel struct {
	Tier          string             `json:"tier,omitempty"`
	Policy        *OpenAIModelPolicy `json:"policy,omitempty"`
	ID            string             `json:"id"`
	Name          string             `json:"name"`
	Provider      string             `json:"provider"`
	Method        string             `json:"method"`
	ConnectionRef string             `json:"connectionRef"`
	Recommended   bool               `json:"recommended"`
	Selectable    bool               `json:"selectable"`
	Availability  string             `json:"availability"`
}
type ProviderCatalog struct {
	Policy      string          `json:"policy"`
	State       string          `json:"state"`
	FetchedAt   int64           `json:"fetchedAt,omitempty"`
	ExpiresAt   int64           `json:"expiresAt,omitempty"`
	ReviewStale bool            `json:"reviewStale,omitempty"`
	SHA256      string          `json:"sha256,omitempty"`
	Source      string          `json:"source,omitempty"`
	Version     int             `json:"version"`
	Providers   []ProviderEntry `json:"providers"`
	Models      []ProviderModel `json:"models"`
}

func providerCatalog(v AIConnectionView, now int64) ProviderCatalog {
	return discoveredProviderCatalog(v, modelDiscovery{}, now)
}

// Withhold a key-length suffix across reads so a credential split across chunks
// cannot escape redaction. This guard never buffers a completed stream first.
type guardedAIBody struct {
	body                io.ReadCloser
	key, pending, ready []byte
	total               int
	eof                 bool
}

func (b *guardedAIBody) Read(dst []byte) (int, error) {
	for len(b.ready) == 0 {
		if b.eof {
			return 0, io.EOF
		}
		chunk := make([]byte, 4096)
		n, e := b.body.Read(chunk)
		b.total += n
		b.pending = append(b.pending, chunk[:n]...)
		if b.total > 2*1024*1024 || bytes.Contains(b.pending, b.key) {
			clear(b.pending)
			return 0, errors.New("provider response refused")
		}
		safe := len(b.pending) - len(b.key) + 1
		if e == io.EOF {
			safe = len(b.pending)
			b.eof = true
		} else if e != nil {
			return 0, errors.New("provider response unavailable")
		}
		if safe > 0 {
			b.ready = append(b.ready, b.pending[:safe]...)
			b.pending = append(b.pending[:0], b.pending[safe:]...)
		}
	}
	n := copy(dst, b.ready)
	b.ready = b.ready[n:]
	return n, nil
}
func (b *guardedAIBody) Close() error {
	clear(b.key)
	clear(b.pending)
	clear(b.ready)
	return b.body.Close()
}

func fixtureAdmissionResponse(r *http.Request, value any) *http.Response {
	b, _ := json.Marshal(value)
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(b)), Request: r}
}

func isDiscoveredPolicy(p *OpenAIModelPolicy) bool {
	if p == nil || !validProviderModelID(p.Model) || p.Model == fixtureAIModel || p.Model == legacyOpenAIModel {
		return false
	}
	prov := policyProvider(p)
	return p.ID == fmt.Sprintf("%s-discovered-v1:%s", prov, p.Model) ||
		(prov == "openai" && p.ID == fmt.Sprintf("openai-discovered-v1:%s:sign-in-plan-v2", p.Model)) ||
		(cliPolicy(p) && validCLIProvider(prov) && p.ID == fmt.Sprintf("%s-discovered-v1:%s:cli-v1", prov, p.Model))
}

func registryCeilingPricing(reg modelRegistry) (input, cached, output int64, ok bool) {
	for _, m := range reg.Models {
		if (m.Currency != "" && m.Currency != "USD") || m.Input <= 0 || m.Output <= 0 {
			continue
		}
		if !ok || m.Input > input {
			input = m.Input
		}
		if m.Cached > cached {
			cached = m.Cached
		}
		if m.Output > output {
			output = m.Output
		}
		ok = true
	}
	return input, cached, output, ok
}

func dynamicModelPolicy(provider, model, method string) *OpenAIModelPolicy {
	if m, ok := currentProviderModel(model); ok && modelProvider(m) == provider {
		return chatModelPolicyForMethod(model, method)
	}
	if !validProviderModelID(model) || model == legacyOpenAIModel || model == fixtureAIModel || provider == "" || provider == "none" {
		return nil
	}
	if provider != "local" {
		if _, ok := providerDefinitionFor(provider); !ok {
			return nil
		}
	}
	reg := registryForProvider(provider)
	reviewedAt := reg.ReviewedAt
	if reviewedAt <= 0 {
		reviewedAt = 1
	}
	p := OpenAIModelPolicy{
		ID:            fmt.Sprintf("%s-discovered-v1:%s", provider, model),
		Model:         model,
		ReviewedAt:    reviewedAt,
		ExpiresAt:     0,
		ContextTokens: 128000,
		OutputTokens:  16384,
		Reasoning:     "none",
		ModelSource:   providerOrigin(provider) + providerModelsPath(provider),
		TariffSource:  reg.Sources["pricing"],
		TokenSource:   reg.Sources["contract"],
	}
	switch {
	case provider == "local":
		p.Provider = "local"
		p.WireVersion = localWire
		p.ModelSource = reg.Sources["discovery"]
		p.TokenSource = reg.Sources["discovery"]
		return &p
	case method == "cli" && validCLIProvider(provider):
		p.ID += ":cli-v1"
		p.Provider = provider
		p.WireVersion = cliWire
		p.Reasoning = ""
		p.TariffSource = "local:cli-subscription"
		p.TokenSource = "local:cli-reported-usage"
		return &p
	case provider == "openai" && method == "sign-in":
		p.ID += ":sign-in-plan-v2"
		p.WireVersion = planSignInWire
		p.Reasoning = ""
		p.TariffSource = "https://developers.openai.com/siwc/token-sharing-open-source/models-and-inference"
		p.TokenSource = "https://developers.openai.com/siwc/token-sharing-open-source/preview-limitations"
		return &p
	case provider == "openai":
		in, cached, out, ok := registryCeilingPricing(reg)
		if !ok {
			return nil
		}
		p.Reasoning = ""
		p.InputMicrousdPerMillion, p.CachedMicrousdPerMillion, p.OutputMicrousdPerMillion = in, cached, out
		p.TokenSource = "https://developers.openai.com/api/reference/resources/responses/subresources/input_tokens/methods/count"
		return &p
	case provider == "kimi-code":
		p.Provider = "kimi-code"
		p.WireVersion = "kimi-code-chat-v1"
		p.Reasoning = "low"
		return &p
	case provider == "ollama-cloud":
		p.Provider = "ollama-cloud"
		p.WireVersion = "ollama-cloud-chat-v1"
		return &p
	case compatibleProvider(provider):
		in, cached, out, ok := registryCeilingPricing(reg)
		if !ok {
			return nil
		}
		p.Provider = provider
		p.WireVersion = provider + "-chat-v1"
		p.MaxRequestBudgetMicrousd = maxModelBudget(model)
		p.InputMicrousdPerMillion, p.CachedMicrousdPerMillion, p.OutputMicrousdPerMillion = in, cached, out
		if provider == "moonshot-intl" {
			p.CacheMode = "kimi-implicit-5m"
		}
		if provider == "openrouter" {
			p.CachedMicrousdPerMillion = in
		}
		return &p
	case provider == "anthropic":
		in, cached, out, ok := registryCeilingPricing(reg)
		if !ok {
			return nil
		}
		p.Provider = "anthropic"
		p.WireVersion = "anthropic-messages-v1"
		p.APIVersion = "2026-10-21"
		p.Reasoning = "low"
		p.MaxRequestBudgetMicrousd = maxModelBudget(model)
		p.InputMicrousdPerMillion, p.CachedMicrousdPerMillion, p.OutputMicrousdPerMillion = in, cached, out
		p.TokenSource = "https://platform.claude.com/docs/en/api/messages/count_tokens"
		return &p
	case provider == "xai":
		in, cached, out, ok := registryCeilingPricing(reg)
		if !ok {
			return nil
		}
		p.Provider = "xai"
		p.WireVersion = "xai-responses-v1"
		p.Reasoning = "low"
		p.MaxRequestBudgetMicrousd = maxModelBudget(model)
		p.InputMicrousdPerMillion, p.CachedMicrousdPerMillion, p.OutputMicrousdPerMillion = in, cached, out
		p.TokenSource = "https://docs.x.ai/developers/rest-api-reference/inference/other"
		return &p
	default:
		return nil
	}
}

func chatModelPolicy(model string) *OpenAIModelPolicy {
	if _, ok := currentProviderModel(model); ok || model == legacyOpenAIModel {
		p := openAIModelPolicy(model)
		return &p
	}
	return nil
}

func chatModelPolicyForMethod(model, method string) *OpenAIModelPolicy {
	p := chatModelPolicy(model)
	if method == "oauth" && p != nil && policyProvider(p) == "google" {
		return p
	}
	if method == "" || method == "api-key" || method == "local" && localPolicy(p) {
		return p
	}
	if method == "cli" && p != nil && validCLIProvider(policyProvider(p)) {
		copy := *p
		copy.ID += ":cli-v1"
		copy.Provider = policyProvider(p)
		copy.WireVersion = cliWire
		copy.CacheMode = ""
		copy.BillableOutputTokens = 0
		copy.MaxRequestBudgetMicrousd = 0
		copy.InputMicrousdPerMillion, copy.CachedMicrousdPerMillion, copy.OutputMicrousdPerMillion = 0, 0, 0
		copy.TariffSource = "local:cli-subscription"
		copy.TokenSource = "local:cli-reported-usage"
		return &copy
	}
	m, current := currentProviderModel(model)
	if method != "sign-in" || p == nil || !current || modelProvider(m) != "openai" {
		return nil
	}
	copy := *p
	copy.ID += ":sign-in-plan-v2"
	copy.WireVersion = planSignInWire
	copy.CacheMode = ""
	copy.InputMicrousdPerMillion, copy.CachedMicrousdPerMillion, copy.OutputMicrousdPerMillion = 0, 0, 0
	copy.TariffSource = "https://developers.openai.com/siwc/token-sharing-open-source/models-and-inference"
	copy.TokenSource = "https://developers.openai.com/siwc/token-sharing-open-source/preview-limitations"
	return &copy
}

func legacySignInModelPolicy(model string) *OpenAIModelPolicy {
	p := chatModelPolicy(model)
	m, current := currentProviderModel(model)
	if p == nil || !current || modelProvider(m) != "openai" {
		return nil
	}
	copy := *p
	copy.ID += ":sign-in-fixture"
	copy.WireVersion = "openai-signin-v1"
	copy.CacheMode = ""
	copy.TariffSource = "local:synthetic-fixture-allocation"
	copy.TokenSource = "local:conservative-signin-fixture-bound"
	return &copy
}

const aiVaultKeyPurpose = "fased-ai-credentials-key:v1"

func (s *Store) taskSecretSource() providersecrets.Source {
	if s.taskSecrets != nil {
		return s.taskSecrets
	}
	return providersecrets.Native{}
}

func (s *Store) taskSecretKey(ctx context.Context, create bool) ([]byte, error) {
	return providersecrets.ResolveAppMasterKey(ctx, s.taskSecretSource(), create)
}

func (s *Store) legacyTaskSecretKey(ctx context.Context) ([]byte, error) {
	return s.taskSecretSource().Key(ctx, s.instanceID, false)
}

func (s *Store) aiVaultDEKPath() string {
	return filepath.Join(s.dir, "ai-vault.key")
}

// aiVaultDEK returns the portable 32-byte data encryption key for OS-protected
// ai-credentials.json entries, sealed under fased-app-master-key via HKDF.
func (s *Store) aiVaultDEK(ctx context.Context, create bool) ([]byte, error) {
	src := s.taskSecretSource()
	keyPath := s.aiVaultDEKPath()
	if !create {
		key, _, err := providersecrets.LoadExistingSealedKeyWithLegacy(ctx, src, keyPath, aiVaultKeyPurpose, nil)
		return key, err
	}
	if err := privateDir(s.dir); err != nil {
		return nil, err
	}
	key, _, err := providersecrets.LoadOrCreateSealedKey(ctx, src, keyPath, aiVaultKeyPurpose, true)
	return key, err
}

func (s *Store) probeTaskSecrets(ctx context.Context) bool {
	key, err := s.taskSecretKey(ctx, false)
	defer clear(key)
	s.persistentTaskAccessAvailable = (err == nil && len(key) == 32) || errors.Is(err, providersecrets.ErrMissing)
	return s.persistentTaskAccessAvailable
}

// Logout removes all interactive provider credentials from memory.
func (s *Store) logoutAIConnections() {
	s.chatEpoch.Add(1)
	s.provider.mu.Lock()
	defer s.provider.mu.Unlock()
	s.cancelProviderSignInLocked()
	for ref, state := range s.provider.accounts {
		s.clearAIConnectionLocked(ref)
		state.manuallyLocked = false
	}
}

func (s *Store) providerRuntimeTransport() http.RoundTripper {
	return nativeProviderRouter{}
}

func (s *Store) providerLiveEnabled() bool {
	s.provider.mu.Lock()
	defer s.provider.mu.Unlock()
	return providerActivationEnabled && s.provider.apiCredentials
}

func (s *Store) deferPilotDiscovery() bool { return false }

func fixtureAIStream(r *http.Request, body, output []byte) *http.Response {
	outputIndex := 0
	var response struct {
		ID     string
		Output []struct{ Type string }
	}
	json.Unmarshal(body, &response)
	for i, item := range response.Output {
		if item.Type == "message" {
			outputIndex = i
			break
		}
	}
	reader, writer := io.Pipe()
	go func() {
		defer writer.Close()
		sequence := 0
		send := func(kind string, fields map[string]any) bool {
			fields["type"] = kind
			fields["sequence_number"] = sequence
			sequence++
			b, _ := json.Marshal(fields)
			_, e := writer.Write(append(append([]byte("event: "+kind+"\ndata: "), b...), []byte("\n\n")...))
			return e == nil
		}
		var model struct{ Model string }
		_ = json.Unmarshal(body, &model)
		if !send("response.created", map[string]any{"response": map[string]any{"id": response.ID, "model": model.Model}}) {
			return
		}
		for start := 0; start < len(output); {
			end := start + 12
			if end > len(output) {
				end = len(output)
			}
			for end < len(output) && !utf8.RuneStart(output[end]) {
				end++
			}
			select {
			case <-r.Context().Done():
				writer.CloseWithError(r.Context().Err())
				return
			case <-time.After(15 * time.Millisecond):
			}
			if !send("response.output_text.delta", map[string]any{"delta": string(output[start:end]), "output_index": outputIndex, "content_index": 0}) {
				return
			}
			start = end
		}
		if !send("response.output_text.done", map[string]any{"text": string(output), "output_index": outputIndex, "content_index": 0}) {
			return
		}
		send("response.completed", map[string]any{"response": json.RawMessage(body)})
	}()
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: reader, Request: r}
}

type fixtureAITransport struct{}

func (fixtureAITransport) RoundTrip(r *http.Request) (*http.Response, error) {
	for _, id := range []string{"moonshot", "moonshot-intl", "kimi-code", "ollama-cloud", "google", "openrouter", "qwen", "opencode"} {
		p, _ := providerDefinitionFor(id)
		if r.URL.Host == p.Host {
			return compatibleFixtureResponse(r, id)
		}
	}
	if r.URL.Host == "local.fased.invalid" {
		return localFixtureResponse(r)
	}
	if r.URL.Host == "api.anthropic.com" {
		return nativeFixtureResponse(r, "anthropic")
	}
	if r.URL.Host == "api.x.ai" {
		return nativeFixtureResponse(r, "xai")
	}
	if e := r.Context().Err(); e != nil {
		return nil, e
	}
	if r.Method == "GET" && r.URL.String() == "https://api.openai.com/v1/models" {
		if r.Context().Value(providerMethodContextKey{}) == "sign-in" {
			return fixtureSignInModelRoundTrip(r)
		}
		rows := []map[string]any{}
		for _, m := range currentModels.Models {
			rows = append(rows, map[string]any{"id": m.ID, "object": "model", "owned_by": "openai", "created": 1744588800})
		}
		return fixtureAdmissionResponse(r, map[string]any{"object": "list", "data": rows}), nil
	}
	if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1/models/") {
		id := strings.TrimPrefix(r.URL.Path, "/v1/models/")
		if _, ok := currentProviderModel(id); !ok {
			return nil, errors.New("fixture model unavailable")
		}
		return fixtureAdmissionResponse(r, map[string]any{"id": id, "object": "model", "owned_by": "openai", "created": 1744588800}), nil
	}
	b, e := io.ReadAll(io.LimitReader(r.Body, 65537))
	if e != nil || len(b) > 65536 {
		return nil, errors.New("fixture input bound")
	}
	var request struct {
		Model  string          `json:"model"`
		Input  json.RawMessage `json:"input"`
		Stream bool            `json:"stream"`
	}
	if json.Unmarshal(b, &request) != nil || !openAIRequestAllowed(r) || (request.Model != fixtureAIModel && chatModelPolicy(request.Model) == nil) {
		return nil, errors.New("compiled fixture request refused")
	}
	if r.URL.Path == "/v1/responses/input_tokens" {
		return fixtureAdmissionResponse(r, map[string]any{"object": "response.input_tokens", "input_tokens": 256}), nil
	}
	inputTokens := len(b)
	if _, ok := currentProviderModel(request.Model); ok {
		inputTokens = 256
	}
	output, _ := json.Marshal(map[string]any{"answer": "Development fixture response. No model, market feed or wallet was contacted.", "cards": []any{}})
	body, _ := json.Marshal(map[string]any{
		"id": "fixture-response", "model": request.Model, "status": "completed", "service_tier": "default",
		"usage":  map[string]int{"input_tokens": inputTokens, "output_tokens": 128, "total_tokens": inputTokens + 128},
		"output": []any{map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]string{"type": "output_text", "text": string(output)}}}},
	})
	if request.Stream {
		return fixtureAIStream(r, body, output), nil
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
}

func signalStoreChange(*Store) {}
func clearStoreSignal(*Store)  {}
