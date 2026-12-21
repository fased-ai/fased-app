package providers

// Compatible providers share the existing vault, finite grants and worker. Only
// reviewed model IDs and these fixed HTTPS routes are allowed. No tools, router
// fallback, endpoint override or automatic generation is introduced here.
import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

func CompatibleProvider(id string) bool {
	switch id {
	case "moonshot", "moonshot-intl", "kimi-code", "ollama-cloud", "google", "openrouter", "qwen", "opencode":
		return true
	}
	return false
}
func ProviderBasePath(id string) string {
	switch id {
	case "kimi-code":
		return "/coding/v1"
	case "google":
		return "/v1beta/openai"
	case "openrouter":
		return "/api/v1"
	case "qwen":
		return "/compatible-mode/v1"
	case "opencode":
		return "/inference/openai/v1"
	}
	return "/v1"
}
func ProviderModelsPath(id string) string {
	if id == "qwen" {
		return "/api/v1/models"
	}
	if id == "openrouter" {
		return ProviderBasePath(id) + "/models/user"
	}
	if id == "opencode" {
		return "/inference/v1/models"
	}
	return ProviderBasePath(id) + "/models"
}
func providerModelBodyLimit(id string) int64 {
	return 4 * 1024 * 1024
}
func providerJSONNodes(id string) int {
	return 524288
}
func compatibleRequestAllowed(id string, r *http.Request) bool {
	if id == "qwen" && r.Method == http.MethodGet {
		q := r.URL.Query()
		return r.URL.Path == ProviderModelsPath(id) && len(q) == 3 && len(q["page_no"]) == 1 && len(q["page_size"]) == 1 && len(q["providers"]) == 1 && q.Get("page_size") == "100" && q.Get("providers") == "qwen" && q.Encode() == r.URL.RawQuery && (q.Get("page_no") == "1" || q.Get("page_no") == "2" || q.Get("page_no") == "3" || q.Get("page_no") == "4")
	}
	if r.URL.RawQuery != "" {
		if id != "openrouter" || r.Method != "GET" || r.URL.Path != ProviderModelsPath(id) {
			return false
		}
		q := r.URL.Query()
		if len(q) != 2 || len(q["limit"]) != 1 || q.Get("limit") != "500" || len(q["offset"]) != 1 || q.Encode() != r.URL.RawQuery {
			return false
		}
		switch q.Get("offset") {
		case "0", "500", "1000", "1500":
		default:
			return false
		}
	}
	if r.Method == http.MethodGet {
		return r.URL.Path == ProviderModelsPath(id)
	}
	return r.Method == http.MethodPost && (r.URL.Path == ProviderBasePath(id)+"/chat/completions" || id == "moonshot" && r.URL.Path == "/v1/tokenizers/estimate-token-count")
}
func ProviderRemoteModel(id, model string) string {
	if id == "ollama-cloud" {
		return strings.TrimPrefix(model, "ollama-cloud/")
	}
	if id == "kimi-code" {
		return strings.TrimPrefix(model, "kimi-code/")
	}
	if id == "moonshot-intl" {
		if !strings.HasPrefix(model, "moonshot-intl/") {
			return ""
		}
		return strings.TrimPrefix(model, "moonshot-intl/")
	}
	if id == "opencode" {
		if !strings.HasPrefix(model, "opencode/") {
			return ""
		}
		return strings.TrimPrefix(model, "opencode/")
	}
	return model
}

// Native Qwen discovery is paginated and is deliberately not accepted as an
// OpenAI-shaped list. Both account refresh and generation admission use it.
func QwenModelsPagePath(page int) string {
	return ProviderModelsPath("qwen") + "?page_no=" + strconv.Itoa(page) + "&page_size=100&providers=qwen"
}
func parseQwenModelPage(raw []byte, page int) ([]DiscoveredModel, int, error) {
	var response struct {
		Success bool    `json:"success"`
		Code    *string `json:"code"`
		Output  *struct {
			Total  *int `json:"total"`
			Page   int  `json:"page_no"`
			Size   int  `json:"page_size"`
			Models []struct {
				ID       string          `json:"model"`
				Provider string          `json:"provider"`
				Offline  json.RawMessage `json:"inference_offline_info"`
			} `json:"models"`
		} `json:"output"`
	}
	if !UniqueJSON(raw, 32768) || json.Unmarshal(raw, &response) != nil || !response.Success || response.Code != nil && *response.Code != "" || response.Output == nil || response.Output.Total == nil {
		return nil, 0, errors.New("Qwen model discovery refused")
	}
	o := response.Output
	if page < 1 || page > 4 || o.Page != page || o.Size != 100 || *o.Total < 0 || *o.Total > 400 || o.Models == nil || len(o.Models) != min(100, max(0, *o.Total-(page-1)*100)) || page > 1 && *o.Total <= (page-1)*100 {
		return nil, 0, errors.New("Qwen model page incomplete")
	}
	rows := []DiscoveredModel{}
	for _, m := range o.Models {
		if !strings.HasPrefix(m.ID, "qwen") || m.Provider != "" && m.Provider != "qwen" {
			return nil, 0, errors.New("Qwen model identity refused")
		}
		row := DiscoveredModel{ID: m.ID, Object: "model", OwnedBy: "qwen"}
		if len(m.Offline) > 0 && string(m.Offline) != "null" {
			shutdown := "offline-notice"
			row.Shutdown = &shutdown
		}
		rows = append(rows, row)
	}
	return rows, *o.Total, nil
}
func parseCompatibleModels(provider string, raw []byte, object *string, rows *[]DiscoveredModel) error {
	if provider == "qwen" {
		return errors.New("Qwen requires native model discovery")
	}
	var list struct {
		Object string `json:"object"`
		Data   []struct {
			ID          string  `json:"id"`
			Name        string  `json:"name"`
			DisplayName string  `json:"display_name"`
			Created     int64   `json:"created"`
			Shutdown    *string `json:"shutdown_date"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &list) != nil || list.Data == nil || len(list.Data) > 2048 || list.Object != "" && list.Object != "list" {
		return errors.New("provider model list refused")
	}
	*object = "list"
	*rows = []DiscoveredModel{}
	for _, m := range list.Data {
		id := m.ID
		if provider == "google" {
			id = strings.TrimPrefix(id, "models/")
		}
		if provider == "opencode" {
			id = "opencode/" + id
		}
		if provider == "ollama-cloud" {
			id = "ollama-cloud/" + id
		}
		if provider == "kimi-code" {
			id = "kimi-code/" + id
		}
		if provider == "moonshot-intl" {
			id = "moonshot-intl/" + id
		}
		display := sanitizeModelDisplayName(m.DisplayName)
		if display == "" {
			display = sanitizeModelDisplayName(m.Name)
		}
		*rows = append(*rows, DiscoveredModel{ID: id, Name: display, Object: "model", Created: m.Created, OwnedBy: provider, Shutdown: m.Shutdown})
	}
	return nil
}

type compatibleUsage struct {
	Prompt        *int64 `json:"prompt_tokens"`
	Completion    *int64 `json:"completion_tokens"`
	Total         *int64 `json:"total_tokens"`
	PromptDetails struct {
		Cached *int64 `json:"cached_tokens"`
		Write  *int64 `json:"cache_write_tokens,omitempty"`
	} `json:"prompt_tokens_details"`
	CompletionDetails struct {
		Reasoning *int64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}
type compatibleMessage struct {
	Role          string          `json:"role"`
	Content       *string         `json:"content"`
	Reasoning     *string         `json:"reasoning_content"`
	ReasoningText *string         `json:"reasoning"`
	Tools         json.RawMessage `json:"tool_calls"`
	Function      json.RawMessage `json:"function_call"`
	Refusal       json.RawMessage `json:"refusal"`
}
type compatibleCompletion struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Model   string `json:"model"`
	Choices []struct {
		Index   int               `json:"index"`
		Message compatibleMessage `json:"message"`
		Finish  string            `json:"finish_reason"`
	} `json:"choices"`
	Usage *compatibleUsage `json:"usage"`
}

func CompatibleFixtureResponse(r *http.Request, provider string) (*http.Response, error) {
	if r.Method == "GET" && r.URL.Path == ProviderModelsPath(provider) {
		if provider == "qwen" {
			if !ProviderRequestAllowed(provider, r) || r.URL.Query().Get("page_no") != "1" {
				return nil, errors.New("Qwen fixture page refused")
			}
			rows := []map[string]any{}
			for _, m := range RegistryForProvider(provider).Models {
				rows = append(rows, map[string]any{"model": m.ID, "provider": "qwen"})
			}
			return FixtureAdmissionResponse(r, map[string]any{"success": true, "code": nil, "output": map[string]any{"total": len(rows), "page_no": 1, "page_size": 100, "models": rows}}), nil
		}
		rows := []map[string]any{}
		for _, m := range RegistryForProvider(provider).Models {
			rows = append(rows, map[string]any{"id": ProviderRemoteModel(provider, m.ID), "object": "model", "created": int64(1), "owned_by": provider})
		}
		return FixtureAdmissionResponse(r, map[string]any{"object": "list", "data": rows}), nil
	}
	if r.Method != "POST" || r.URL.Path != ProviderBasePath(provider)+"/chat/completions" {
		return nil, errors.New("compatible fixture route refused")
	}
	b, e := io.ReadAll(io.LimitReader(r.Body, 65537))
	if e != nil || len(b) > 65536 {
		return nil, errors.New("compatible fixture wire bound")
	}
	var request struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if json.Unmarshal(b, &request) != nil {
		return nil, errors.New("compatible fixture wire refused")
	}
	found := false
	for _, m := range RegistryForProvider(provider).Models {
		if ProviderRemoteModel(provider, m.ID) == request.Model {
			found = true
		}
	}
	if !found {
		return nil, errors.New("compatible fixture model refused")
	}
	answer := `{"answer":"Controlled provider response. No real AI or wallet was used.","cards":[]}`
	u := &compatibleUsage{}
	if provider == "moonshot-intl" {
		zero := int64(0)
		u.PromptDetails.Cached, u.PromptDetails.Write = &zero, &zero
	}
	input, output, total := int64(256), int64(128), int64(384)
	u.Prompt, u.Completion, u.Total = &input, &output, &total
	var c compatibleCompletion
	c.ID, c.Object, c.Model, c.Usage = "fixture-compatible", "chat.completion", request.Model, u
	c.Choices = make([]struct {
		Index   int               `json:"index"`
		Message compatibleMessage `json:"message"`
		Finish  string            `json:"finish_reason"`
	}, 1)
	c.Choices[0].Message = compatibleMessage{Role: "assistant", Content: &answer}
	c.Choices[0].Finish = "stop"
	if !request.Stream {
		return FixtureAdmissionResponse(r, c), nil
	}
	frame := func(v any) string { b, _ := json.Marshal(v); return "data: " + string(b) + "\n\n" }
	event := func(delta map[string]any, finish any, usage any) map[string]any {
		choices := []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}
		if usage != nil {
			choices = []any{}
		}
		return map[string]any{"id": c.ID, "object": "chat.completion.chunk", "model": c.Model, "choices": choices, "usage": usage}
	}
	data := frame(event(map[string]any{"role": "assistant"}, nil, nil)) + frame(event(map[string]any{"content": answer[:20]}, nil, nil)) + frame(event(map[string]any{"content": answer[20:]}, "stop", nil)) + frame(event(nil, nil, u)) + "data: [DONE]\n\n"
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(bytes.NewBufferString(data)), Request: r}, nil
}

// Stable model families supersede only the same family; previews and different
// tiers do not revoke a reviewed model or silently change its binding.
func NewerCompatibleGeneration(candidate, current string) bool {
	normalize := func(id string) string {
		for _, prefix := range []string{"google/", "opencode/", "moonshot-intl/", "kimi-code/", "ollama-cloud/"} {
			id = strings.TrimPrefix(id, prefix)
		}
		if strings.HasPrefix(id, "gemma") {
			parts := strings.Split(strings.TrimPrefix(id, "gemma"), ":")
			if len(parts) == 2 {
				return "gpt-" + parts[0] + "-gemma" + parts[1]
			}
		}
		for _, prefix := range []string{"gemini-", "kimi-k", "qwen", "deepseek-v", "k"} {
			if strings.HasPrefix(id, prefix) {
				s := strings.TrimPrefix(id, prefix)
				i := strings.IndexByte(s, '-')
				if i > 0 {
					return "gpt-" + s[:i] + "-" + strings.ReplaceAll(prefix+s[i+1:], "-", "")
				}
			}
		}
		return ""
	}
	a, b := normalize(candidate), normalize(current)
	return a != "" && b != "" && NewerProviderGeneration(a, b)
}
