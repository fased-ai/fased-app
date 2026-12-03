package core

// Local model connections share provider accounts and permissions. Their endpoint
// and optional key are encrypted together; a local server grants no wallet access.
import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

const localWire = "local-responses-v1"
const localUsageCostBasis = "local-reported-usage"
const cliWire = "cli-subscription-v1"
const cliUsageCostBasis = "cli-reported-usage"

func cliPolicy(p *OpenAIModelPolicy) bool {
	return p != nil && p.WireVersion == cliWire
}
func localPolicy(p *OpenAIModelPolicy) bool {
	return p != nil && p.Provider == "local" && p.WireVersion == localWire
}
func unmeteredPolicy(p *OpenAIModelPolicy) bool {
	return localPolicy(p) || planSignInPolicy(p) || kimiCodePolicy(p) || ollamaCloudPolicy(p) || cliPolicy(p)
}

//go:embed provider_local.json
var localProviderSource []byte

var currentLocalModels = func() modelRegistry {
	var r modelRegistry
	if json.Unmarshal(localProviderSource, &r) != nil || r.Version != 1 || r.Provider != "local" || r.Policy != "latest-only" || r.ExpiresAt <= r.ReviewedAt || len(r.Models) < 1 || len(r.Models) > 16 {
		panic("invalid local model registry")
	}
	seen := map[string]bool{}
	for _, m := range r.Models {
		if !validProviderModelID(m.ID) || seen[m.ID] || m.Provider != "local" || m.Input != 0 || m.Output != 0 || m.Cached != 0 || m.ContextTokens < 32000 || m.OutputTokens < 1024 || m.Reasoning != "none" {
			panic("invalid local model policy")
		}
		seen[m.ID] = true
	}
	return r
}()

// Presets are setup defaults, not vendor attestation or additional authority.
// All saved endpoints/keys use the same v6 loopback-only encrypted connector.
type LocalServerPreset struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
}

func localServerPresets() []LocalServerPreset {
	return []LocalServerPreset{
		{"ollama", "Ollama", "http://127.0.0.1:11434/v1"},
		{"lmstudio", "LM Studio", "http://127.0.0.1:1234/v1"},
		{"vllm", "vLLM", "http://127.0.0.1:8000/v1"},
	}
}
func localServerPreset(id string) (LocalServerPreset, bool) {
	for _, p := range localServerPresets() {
		if p.ID == id {
			return p, true
		}
	}
	return LocalServerPreset{}, false
}

func localRegistry() modelRegistry { return currentLocalModels }
func localModelPolicy(model string) OpenAIModelPolicy {
	r := localRegistry()
	for _, m := range r.Models {
		if m.ID == model {
			contract, pricing := r.Sources["discovery"], r.Sources["pricing"]
			if m.Contract != "" {
				contract, pricing = m.Contract, m.Contract
			}
			return OpenAIModelPolicy{Provider: "local", WireVersion: localWire, ID: "local-current-v1:" + model, Model: model, ReviewedAt: r.ReviewedAt, ExpiresAt: r.ExpiresAt, ContextTokens: m.ContextTokens, OutputTokens: m.OutputTokens, ModelSource: m.Source, TariffSource: pricing, TokenSource: contract, Reasoning: "none"}
		}
	}
	return OpenAIModelPolicy{}
}
func localFixtureResponse(r *http.Request) (*http.Response, error) {
	if r.Method == "GET" && r.URL.Path == "/v1/models" {
		rows := []map[string]any{}
		for _, m := range localRegistry().Models {
			rows = append(rows, map[string]any{"id": m.ID, "object": "model", "owned_by": "local", "created": int64(1)})
		}
		return fixtureAdmissionResponse(r, map[string]any{"object": "list", "data": rows}), nil
	}
	if r.Method != "POST" || r.URL.Path != "/v1/responses" {
		return nil, errors.New("local fixture route refused")
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, 65537))
	if err != nil || len(b) > 65536 {
		return nil, errors.New("local fixture wire bound")
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(b, &body) != nil {
		return nil, errors.New("local fixture wire")
	}
	var model string
	json.Unmarshal(body["model"], &model)
	if localModelPolicy(model).Model == "" {
		return nil, errors.New("local fixture model refused")
	}
	// Reuse the existing stateless Responses fixture without adding another worker.
	copy := r.Clone(r.Context())
	u := *r.URL
	u.Host = "api.openai.com"
	copy.URL = &u
	copy.Body = io.NopCloser(bytes.NewReader(b))
	return (fixtureAITransport{}).RoundTrip(copy)
}
func migrateLocalProviders(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var phase string
	if err = tx.QueryRowContext(ctx, "SELECT phase FROM update_pause WHERE id=1").Scan(&phase); err != nil {
		return err
	}
	if phase == "paused" {
		return errors.New("finish schema26 recovery before local provider migration")
	}
	if _, _, err = readAgents(ctx, tx); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "PRAGMA user_version=27"); err != nil {
		return err
	}
	return tx.Commit()
}
