package providers

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"github.com/fased-ai/fased-app/internal/agents"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/news"
)

type providerDefinition struct{ ID, Name, Host, Version string }

func ProviderDefinitionFor(id string) (providerDefinition, bool) {
	switch id {
	case "", "openai":
		return providerDefinition{"openai", "OpenAI", "api.openai.com", ""}, true
	case "anthropic":
		return providerDefinition{"anthropic", "Anthropic", "api.anthropic.com", "2026-10-21"}, true
	case "local":
		return providerDefinition{"local", "Local server", "local.fased.invalid", ""}, true
	case "xai":
		return providerDefinition{"xai", "xAI", "api.x.ai", ""}, true
	case "ollama-cloud":
		return providerDefinition{"ollama-cloud", "Ollama Cloud", "ollama.com", ""}, true
	case "kimi-code":
		return providerDefinition{"kimi-code", "Kimi Code", "api.kimi.ai", ""}, true
	case "moonshot-intl":
		return providerDefinition{"moonshot-intl", "Kimi International", "api.moonshot.ai", ""}, true
	case "moonshot":
		return providerDefinition{"moonshot", "Moonshot / Kimi", "api.moonshot.cn", ""}, true
	case "google":
		return providerDefinition{"google", "Google", "generativelanguage.googleapis.com", ""}, true
	case "openrouter":
		return providerDefinition{"openrouter", "OpenRouter", "openrouter.ai", ""}, true
	case "qwen":
		return providerDefinition{"qwen", "Qwen", "dashscope-intl.aliyuncs.com", ""}, true
	case "opencode":
		return providerDefinition{"opencode", "OpenCode Zen", "opencode.ai", ""}, true
	}
	return providerDefinition{}, false
}
func modelProvider(m CurrentModel) string {
	if m.Provider == "" {
		return "openai"
	}
	return m.Provider
}
func PolicyProvider(p *OpenAIModelPolicy) string {
	if p == nil || p.Provider == "" {
		return "openai"
	}
	return p.Provider
}

var CanonicalProviderOrder = []string{
	"openai",
	"anthropic",
	"google",
	"xai",
	"openrouter",
	"moonshot",
	"moonshot-intl",
	"kimi-code",
	"qwen",
	"opencode",
	"ollama-cloud",
	"local",
}

func providerEntries() []ProviderEntry {
	out := []ProviderEntry{}
	for _, id := range CanonicalProviderOrder {
		p, _ := ProviderDefinitionFor(id)
		methods := []ProviderMethod{{ID: "api-key", Name: "API key"}}
		if id == "local" {
			methods = []ProviderMethod{{ID: "local", Name: "Local server"}}
		}
		if id == "openai" || id == "openrouter" || id == "google" {
			label := "Sign in"
			if id == "openai" {
				label = "Continue with ChatGPT"
			}
			methods = append(methods, ProviderMethod{ID: "sign-in", Name: label})
		}
		entry := ProviderEntry{ID: id, Name: p.Name, Methods: methods}
		if id == "local" {
			entry.Servers = LocalServerPresets()
		}
		if id == "moonshot" {
			entry.Name, entry.Family, entry.Route = "Kimi", "moonshot", "China · CNY"
		}
		if id == "moonshot-intl" {
			entry.Family, entry.Route = "moonshot", "International · USD"
		}
		if id == "kimi-code" {
			entry.Family, entry.Route = "moonshot", "Code · Interactive"
		}
		if id == "qwen" {
			entry.Route = "ModelStudio · Singapore"
		}
		out = append(out, entry)
	}
	return out
}
func ProviderOrigin(id string) string {
	p, ok := ProviderDefinitionFor(id)
	if !ok {
		return ""
	}
	return "https://" + p.Host
}
func ProviderRequestAllowed(id string, r *http.Request) bool {
	p, ok := ProviderDefinitionFor(id)
	if !ok || r == nil || r.URL == nil || r.URL.Scheme != "https" || r.URL.Host != p.Host || r.URL.User != nil || r.URL.Opaque != "" || r.URL.RawPath != "" || r.URL.Fragment != "" || r.URL.ForceQuery || (r.Host != "" && r.Host != p.Host) {
		return false
	}
	if CompatibleProvider(id) {
		return compatibleRequestAllowed(id, r)
	}
	q := r.URL.Query()
	if len(q) > 0 {
		if id != "anthropic" || r.Method != "GET" || r.URL.Path != "/v1/models" || q.Get("limit") != "100" || len(q["limit"]) != 1 || len(q) > 2 || r.URL.RawQuery != q.Encode() {
			return false
		}
		if _, exists := q["after_id"]; exists && (len(q["after_id"]) != 1 || !ValidProviderModelID(q.Get("after_id"))) {
			return false
		}
	}
	path := r.URL.Path
	if r.Method == "GET" {
		if path == "/v1/models" {
			return true
		}
		if strings.HasPrefix(path, "/v1/models/") {
			id := strings.TrimPrefix(path, "/v1/models/")
			return ValidProviderModelID(id) && !strings.Contains(id, "/") && !strings.Contains(id, "..")
		}
		return false
	}
	if r.Method != "POST" || len(q) > 0 {
		return false
	}
	if p.ID == "anthropic" {
		return path == "/v1/messages" || path == "/v1/messages/count_tokens"
	}
	if p.ID == "local" {
		return path == "/v1/responses" || path == "/v1/chat/completions"
	}
	if p.ID == "xai" {
		return path == "/v1/responses" || path == "/v1/tokenize-text"
	}
	return path == "/v1/responses" || path == "/v1/responses/input_tokens"
}
func ProviderGenerationURL(p *OpenAIModelPolicy) string {
	id := PolicyProvider(p)
	if CompatibleProvider(id) {
		return ProviderOrigin(id) + ProviderBasePath(id) + "/chat/completions"
	}
	path := "/v1/responses"
	if id == "anthropic" {
		path = "/v1/messages"
	}
	return ProviderOrigin(id) + path
}

func ProviderJSON(ctx context.Context, rt http.RoundTripper, provider, method, path string, body []byte, target any, bound int64) (string, error) {
	if rt == nil {
		return "", errors.New("provider transport unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, method, ProviderOrigin(provider)+path, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Transport: rt, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("provider redirect refused") }}
	res, err := client.Do(req)
	if err != nil {
		return "", errors.New("provider request unavailable")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, bound+1))
	kind, _, mediaErr := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || int64(len(raw)) > bound || res.StatusCode != 200 || mediaErr != nil || kind != "application/json" || res.Header.Get("Content-Encoding") != "" || !UniqueJSON(raw, providerJSONNodes(provider)) {
		return "", errors.New("provider JSON refused")
	}
	if json.Unmarshal(raw, target) != nil {
		return "", errors.New("provider JSON malformed")
	}
	return news.Hash(raw), nil
}
func NativeFixtureResponse(r *http.Request, provider string) (*http.Response, error) {
	if r.Method == "GET" {
		id := strings.TrimPrefix(r.URL.Path, "/v1/models/")
		rows := []map[string]any{}
		for _, m := range allProviderModels() {
			if modelProvider(m) != provider {
				continue
			}
			if r.URL.Path != "/v1/models" && m.ID != id {
				continue
			}
			row := map[string]any{"id": m.ID, "object": "model", "owned_by": provider, "created": 1744588800}
			if provider == "anthropic" {
				row = map[string]any{"id": m.ID, "type": "model", "created_at": "2026-10-07T00:00:00Z", "lifecycle": "active", "line": m.Line, "display_name": m.Name, "max_input_tokens": m.ContextTokens, "max_tokens": m.OutputTokens, "capabilities": map[string]any{"structured_outputs": map[string]bool{"supported": true}, "effort": map[string]any{"low": map[string]bool{"supported": true}}, "thinking": map[string]any{"types": map[string]any{"adaptive": map[string]bool{"supported": true}}}}}
			}
			rows = append(rows, row)
		}
		if r.URL.Path != "/v1/models" {
			if len(rows) != 1 {
				return nil, errors.New("fixture model unavailable")
			}
			return FixtureAdmissionResponse(r, rows[0]), nil
		}
		if provider == "anthropic" {
			return FixtureAdmissionResponse(r, map[string]any{"data": rows, "has_more": false, "first_id": nil, "last_id": nil}), nil
		}
		return FixtureAdmissionResponse(r, map[string]any{"object": "list", "data": rows}), nil
	}
	if provider == "anthropic" && r.URL.Path == "/v1/messages/count_tokens" {
		return FixtureAdmissionResponse(r, map[string]int{"input_tokens": 256}), nil
	}
	if provider == "xai" && r.URL.Path == "/v1/tokenize-text" {
		tokens := []map[string]int{}
		for i := 0; i < 256; i++ {
			tokens = append(tokens, map[string]int{"token_id": i})
		}
		return FixtureAdmissionResponse(r, map[string]any{"token_ids": tokens}), nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 65537))
	if err != nil || len(raw) > 65536 {
		return nil, errors.New("fixture body bound")
	}
	var request struct {
		Model  string
		Stream bool
	}
	if json.Unmarshal(raw, &request) != nil {
		return nil, errors.New("fixture request")
	}
	m, ok := CurrentProviderModel(request.Model)
	if !ok || modelProvider(m) != provider {
		return nil, errors.New("fixture provider/model mismatch")
	}
	answer := `{"answer":"Development fixture response. No provider or wallet was contacted.","cards":[]}`
	if provider == "xai" {
		output := map[string]any{"id": "fixture-xai", "model": request.Model, "status": "completed", "service_tier": "default", "usage": map[string]any{"input_tokens": 256, "output_tokens": 128, "total_tokens": 400, "input_tokens_details": map[string]int{"cached_tokens": 0}, "output_tokens_details": map[string]int{"reasoning_tokens": 16}, "num_server_side_tools_used": 0}, "output": []any{map[string]any{"type": "reasoning", "encrypted_content": "opaque-fixture"}, map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]string{"type": "output_text", "text": answer}}}}}
		body, _ := json.Marshal(output)
		if request.Stream {
			return FixtureAIStream(r, body, []byte(answer)), nil
		}
		return FixtureAdmissionResponse(r, output), nil
	}
	msg := map[string]any{"id": "fixture-anthropic", "type": "message", "role": "assistant", "model": request.Model, "stop_reason": "end_turn", "content": []any{map[string]string{"type": "text", "text": answer}}, "usage": map[string]any{"input_tokens": 256, "output_tokens": 128, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0, "service_tier": "standard"}}
	if !request.Stream {
		return FixtureAdmissionResponse(r, msg), nil
	}
	frame := func(kind string, value any) string {
		raw, _ := json.Marshal(value)
		return "event: " + kind + "\ndata: " + string(raw) + "\n\n"
	}
	start := map[string]any{}
	for k, v := range msg {
		start[k] = v
	}
	start["stop_reason"] = nil
	start["content"] = []any{}
	start["usage"] = map[string]any{"input_tokens": 256, "output_tokens": 0, "service_tier": "standard"}
	stream := frame("message_start", map[string]any{"type": "message_start", "message": start}) + frame("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]string{"type": "text", "text": ""}})
	for _, part := range []string{answer[:24], answer[24:]} {
		stream += frame("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{"type": "text_delta", "text": part}})
	}
	stream += frame("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}) + frame("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn", "container": nil, "stop_details": nil}, "usage": map[string]any{"output_tokens": 128, "input_tokens": nil, "cache_read_input_tokens": nil, "cache_creation_input_tokens": nil}}) + frame("message_stop", map[string]string{"type": "message_stop"})
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream)), Request: r}, nil
}

//go:embed provider_anthropic.json
var anthropicModelSource []byte

//go:embed provider_xai.json
var xaiModelSource []byte

//go:embed provider_moonshot.json
var moonshotModelSource []byte

//go:embed provider_moonshot_intl.json
var moonshotIntlModelSource []byte

//go:embed provider_google.json
var googleModelSource []byte

//go:embed provider_openrouter.json
var openrouterModelSource []byte

//go:embed provider_qwen.json
var qwenModelSource []byte

//go:embed provider_opencode.json
var opencodeModelSource []byte

var nativeRegistries = func() map[string]modelRegistry {
	out := map[string]modelRegistry{}
	for id, raw := range map[string][]byte{"anthropic": anthropicModelSource, "xai": xaiModelSource, "moonshot": moonshotModelSource, "moonshot-intl": moonshotIntlModelSource, "google": googleModelSource, "openrouter": openrouterModelSource, "qwen": qwenModelSource, "opencode": opencodeModelSource} {
		var r modelRegistry
		if json.Unmarshal(raw, &r) != nil || r.Version != 1 || r.Provider != id || r.Policy != "latest-only" || len(r.Models) == 0 || len(r.Models) > 16 || r.ExpiresAt <= r.ReviewedAt {
			panic("invalid native registry")
		}
		for _, m := range r.Models {
			if id == "moonshot-intl" && (m.Currency != "USD" || m.CacheWrite != m.Input || !strings.HasPrefix(m.ID, "moonshot-intl/")) {
				panic("invalid Kimi region/cache policy")
			}
			if modelProvider(m) != id || !ValidProviderModelID(m.ID) || m.Input <= 0 || m.Output <= 0 || m.Cached < 0 || m.Cached > m.Input || m.ContextTokens < 32000 || m.OutputTokens < 1024 || m.BillableOutputTokens > m.ContextTokens || CompatibleProvider(id) && (m.Currency != "USD" && m.Currency != "CNY") || id == "opencode" && !strings.HasPrefix(m.ID, "opencode/") {
				panic("invalid native model policy")
			}
		}
		out[id] = r
	}
	return out
}()

func RegistryForProvider(id string) modelRegistry {
	if id == "ollama-cloud" {
		return currentOllamaCloudModels
	}
	if id == "kimi-code" {
		return currentKimiCodeModels
	}
	if id == "local" {
		return localRegistry()
	}
	if id == "" || id == "openai" {
		return CurrentModels
	}
	return nativeRegistries[id]
}
func allProviderModels() []CurrentModel {
	out := append([]CurrentModel(nil), CurrentModels.Models...)
	for _, id := range CanonicalProviderOrder {
		if id == "openai" || id == "local" {
			continue
		}
		out = append(out, RegistryForProvider(id).Models...)
	}
	out = append(out, localRegistry().Models...)
	return out
}
func sanitizeModelDisplayName(raw string) string {
	return SanitizeDiagValue(strings.TrimSpace(raw), 128)
}

func parseProviderModelList(provider string, raw []byte, object *string, rows *[]DiscoveredModel) error {
	if CompatibleProvider(provider) {
		return parseCompatibleModels(provider, raw, object, rows)
	}
	if provider == "local" {
		var v struct {
			Object string `json:"object"`
			Data   []struct {
				DiscoveredModel
				DisplayName string `json:"display_name"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &v) != nil || v.Data == nil {
			return errors.New("list refused")
		}
		if v.Object == "" {
			*object = "list"
		} else {
			*object = v.Object
		}
		out := make([]DiscoveredModel, 0, len(v.Data))
		for _, item := range v.Data {
			row := item.DiscoveredModel
			if row.OwnedBy != "system" && row.OwnedBy != "foreign" {
				row.OwnedBy = "local"
			}
			display := sanitizeModelDisplayName(item.DisplayName)
			if display == "" {
				display = sanitizeModelDisplayName(row.Name)
			}
			row.Name = display
			out = append(out, row)
		}
		*rows = out
		return nil
	}
	if provider == "openai" {
		var v struct {
			Object string
			Data   []DiscoveredModel
		}
		if json.Unmarshal(raw, &v) != nil {
			return errors.New("list refused")
		}
		*object = v.Object
		*rows = v.Data
		return nil
	}
	if provider == "xai" {
		var v struct{ Data []DiscoveredModel }
		if json.Unmarshal(raw, &v) != nil || v.Data == nil {
			return errors.New("list refused")
		}
		for i := range v.Data {
			if v.Data[i].Object != "" && v.Data[i].Object != "model" {
				return errors.New("list type refused")
			}
			v.Data[i].Object = "model"
			v.Data[i].OwnedBy = "xai"
		}
		*object = "list"
		*rows = v.Data
		return nil
	}
	page, cursor, err := ParseAnthropicModelPage(raw)
	if err != nil || cursor != "" {
		return errors.New("model list incomplete")
	}
	*object, *rows = "list", page
	return nil
}
func ParseAnthropicModelPage(raw []byte) ([]DiscoveredModel, string, error) {
	var native struct {
		Data []struct {
			ID          string `json:"id"`
			Type        string `json:"type"`
			Created     string `json:"created_at"`
			Lifecycle   string `json:"lifecycle"`
			Line        string `json:"line"`
			DisplayName string `json:"display_name"`
		}
		More *bool  `json:"has_more"`
		Last string `json:"last_id"`
	}
	if json.Unmarshal(raw, &native) != nil || native.Data == nil || native.More == nil {
		return nil, "", errors.New("model list incomplete")
	}
	out := []DiscoveredModel{}
	for _, m := range native.Data {
		stamp, err := time.Parse(time.RFC3339, m.Created)
		if err != nil || m.Type != "model" || m.Lifecycle != "active" && m.Lifecycle != "deprecated" && m.Lifecycle != "retired" {
			return nil, "", errors.New("model record refused")
		}
		r := DiscoveredModel{ID: m.ID, Name: sanitizeModelDisplayName(m.DisplayName), Object: "model", Created: stamp.Unix(), OwnedBy: "anthropic", Line: m.Line}
		if m.Lifecycle != "active" {
			retired := m.Lifecycle
			r.Shutdown = &retired
		}
		out = append(out, r)
	}
	cursor := ""
	if *native.More {
		if len(out) == 0 || !ValidProviderModelID(native.Last) || native.Last != out[len(out)-1].ID {
			return nil, "", errors.New("model cursor refused")
		}
		cursor = native.Last
	}
	return out, cursor, nil
}

func NewerProviderRecordForID(id string, r DiscoveredModel, all []DiscoveredModel) bool {
	m, ok := CurrentProviderModel(id)
	return ok && NewerProviderRecord(m, r, all)
}
func NewerProviderRecord(m CurrentModel, r DiscoveredModel, all []DiscoveredModel) bool {
	if CompatibleProvider(modelProvider(m)) {
		return NewerCompatibleGeneration(r.ID, m.ID)
	}
	switch modelProvider(m) {
	case "local":
		// Same local Gemma family across documented Ollama/LM Studio/HF IDs.
		family := func(id string) string {
			id = strings.ToLower(strings.TrimPrefix(id, "google/"))
			id = strings.ReplaceAll(id, "gemma-", "gemma")
			end := strings.IndexAny(strings.TrimPrefix(id, "gemma"), "-:")
			if !strings.HasPrefix(id, "gemma") || end < 1 {
				return ""
			}
			return "gpt-" + strings.TrimPrefix(id, "gemma")[:end] + "-gemma"
		}
		x, y := family(r.ID), family(m.ID)
		return x != "" && y != "" && NewerProviderGeneration(x, y)
	case "anthropic":
		if r.Line == "" || r.Line != m.Line || r.ID == m.ID {
			return false
		}
		for _, old := range all {
			if old.ID == m.ID {
				return r.Created > old.Created
			}
		}
		return false
	case "xai":
		if r.ID == "grok-4.20" {
			return false
		}
		a, b := strings.TrimPrefix(r.ID, "grok-"), strings.TrimPrefix(m.ID, "grok-")
		// Only stable numeric releases supersede; preview/vision variants do not.
		return NewerProviderGeneration("gpt-"+a+"-grok", "gpt-"+b+"-grok")
	default:
		return NewerProviderGeneration(r.ID, m.ID)
	}
}
func maxModelBudget(id string) int64 {
	if m, ok := CurrentProviderModel(id); ok && modelProvider(m) == "xai" {
		return 10000000
	}
	return 1000000
}

func SecretCardProvider(raw string) (string, string, bool) {
	id := strings.ToLower(strings.TrimSpace(raw))
	if id == "" || id == "local" || id == "test" {
		return "", "", false
	}
	def, ok := ProviderDefinitionFor(id)
	if !ok {
		return "", "", false
	}
	return id, def.Name, true
}

const secretCardKindProviderAPIKey = "provider_api_key"

type requestSecretArgs struct {
	Kind     string `json:"kind"`
	Provider string `json:"provider"`
	Label    string `json:"label"`
	Reason   string `json:"reason"`
}

type requestSecretPayload struct {
	Kind             string `json:"kind"`
	Provider         string `json:"provider,omitempty"`
	Label            string `json:"label"`
	Reason           string `json:"reason,omitempty"`
	OSVaultAvailable bool   `json:"osVaultAvailable"`
}

func (s *Connections) PreviewSecret(ctx context.Context, rawArgs json.RawMessage) (agents.Draft, error) {
	var a requestSecretArgs
	if err := agents.DecodeToolArgs(rawArgs, &a); err != nil {
		return agents.Draft{}, err
	}
	if agents.ContainsCredential(a.Label, a.Reason) {
		return agents.Draft{}, errors.New("credentials cannot be included in a secret request")
	}
	kind := strings.TrimSpace(a.Kind)
	reason := strings.TrimSpace(a.Reason)
	if len(reason) > 280 {
		reason = agents.MemorySnippet(reason, 280)
	}
	osVault := s != nil && s.OsVaultSecretsAvailable(ctx)

	switch kind {
	case secretCardKindProviderAPIKey:
		providerID, displayName, ok := SecretCardProvider(a.Provider)
		if !ok {
			return agents.Draft{}, errors.New("request_secret provider_api_key requires a supported cloud provider")
		}
		label := strings.TrimSpace(a.Label)
		if label == "" {
			label = displayName + " API key"
		}
		if len(label) > 80 {
			label = agents.SanitizeTitle(label, displayName+" API key")
		}
		summary := "Enter " + displayName + " API key to save encrypted in vault"
		if reason != "" {
			summary = reason
		}
		payload, _ := json.Marshal(requestSecretPayload{
			Kind:             kind,
			Provider:         providerID,
			Label:            label,
			Reason:           reason,
			OSVaultAvailable: osVault,
		})
		return agents.Draft{
			Title:       "Secret request: " + displayName + " API key",
			Summary:     agents.SanitizeTitle(summary, displayName+" API key"),
			PayloadJSON: string(payload),
		}, nil

	default:
		return agents.Draft{}, errors.New("request_secret kind must be provider_api_key")
	}
}

func (s *Connections) SubmitSecret(ctx context.Context, ap agents.AgentApproval, secret *agents.AgentV2SecretSubmission, claim func() error) (map[string]any, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	if claim == nil {
		return nil, errors.New("approval required")
	}
	if secret == nil {
		return nil, errors.New("secret input required")
	}
	valBytes := []byte(strings.TrimSpace(secret.Value))
	passBytes := []byte(secret.Passphrase)
	defer func() {
		clear(valBytes)
		clear(passBytes)
	}()

	val := string(valBytes)
	if val == "" || len(val) > 512 || strings.ContainsAny(val, "\r\n\x00") {
		return nil, errors.New("invalid secret input")
	}

	var payload requestSecretPayload
	if err := json.Unmarshal([]byte(ap.PayloadJSON), &payload); err != nil {
		return nil, errors.New("invalid secret request payload")
	}

	switch payload.Kind {
	case secretCardKindProviderAPIKey:
		providerID, displayName, ok := SecretCardProvider(payload.Provider)
		if !ok {
			return nil, errors.New("unsupported provider for secret request")
		}
		apiCreds := s.Available()
		fixture := s.ProviderFixture()
		mode := providerID
		if !apiCreds || (fixture && TestAICredential(val)) {
			mode = "test"
		}
		name := strings.TrimSpace(secret.Name)
		if name == "" {
			name = displayName
		}
		if len(name) > 80 {
			name = agents.SanitizeTitle(name, displayName)
		}
		view, err := s.ChangeAIConnection(ctx, AIConnectionCommand{
			claimApproval:  claim,
			Action:         "add",
			Provider:       providerID,
			CredentialMode: mode,
			Name:           name,
			Key:            val,
			Passphrase:     string(passBytes),
		})
		if err != nil {
			// Guard against any downstream error accidentally reflecting user secret bytes.
			if strings.Contains(err.Error(), val) || len(passBytes) > 0 && strings.Contains(err.Error(), string(passBytes)) {
				return nil, errors.New("failed to save provider credential securely")
			}
			return nil, err
		}
		return map[string]any{
			"status":      "saved",
			"kind":        payload.Kind,
			"provider":    view.Provider,
			"ref":         view.Ref,
			"name":        view.Name,
			"osProtected": view.OSProtected,
		}, nil

	default:
		return nil, errors.New("unsupported secret request kind")
	}
}
