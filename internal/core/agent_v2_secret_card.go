package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/providers"
)

const (
	secretCardKindProviderAPIKey = "provider_api_key"
	secretCardKindRPCAPIKey      = "rpc_api_key"
)

// AgentV2SecretSubmission carries an owner-entered secret only across the HTTP approval request
// to the encrypted vault layer. It must never be persisted to agents.sqlite or logged.
type AgentV2SecretSubmission struct {
	Value      string `json:"value"`
	Passphrase string `json:"passphrase,omitempty"`
	Name       string `json:"name,omitempty"`
}

type requestSecretArgs struct {
	Kind      string `json:"kind"`
	Provider  string `json:"provider"`
	AccountID string `json:"accountId"`
	Ref       string `json:"ref"`
	Label     string `json:"label"`
	Reason    string `json:"reason"`
}

type requestSecretPayload struct {
	Kind             string `json:"kind"`
	Provider         string `json:"provider,omitempty"`
	AccountID        string `json:"accountId,omitempty"`
	AccountName      string `json:"accountName,omitempty"`
	Ref              string `json:"ref,omitempty"`
	Network          string `json:"network,omitempty"`
	RPCEndpoint      string `json:"rpcEndpoint,omitempty"`
	Label            string `json:"label"`
	Reason           string `json:"reason,omitempty"`
	OSVaultAvailable bool   `json:"osVaultAvailable"`
}

func supportedSecretCardProvider(raw string) (string, string, bool) {
	id := strings.ToLower(strings.TrimSpace(raw))
	if id == "" || id == "local" || id == "test" {
		return "", "", false
	}
	def, ok := providers.ProviderDefinitionFor(id)
	if !ok {
		return "", "", false
	}
	return id, def.Name, true
}

func previewRequestSecret(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	var a requestSecretArgs
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return agents.Draft{}, err
	}
	kind := strings.TrimSpace(a.Kind)
	reason := strings.TrimSpace(a.Reason)
	if len(reason) > 280 {
		reason = agents.MemorySnippet(reason, 280)
	}
	osVault := s != nil && s.AI.OsVaultSecretsAvailable(ctx)

	switch kind {
	case secretCardKindProviderAPIKey:
		providerID, displayName, ok := supportedSecretCardProvider(a.Provider)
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

func executeRequestSecretMissingInput(_ context.Context, _ *Store, _ string, _ json.RawMessage) (any, error) {
	return nil, errors.New("request_secret requires an encrypted owner secret submission via the secret-card approval dialog")
}

func executeRequestSecretWithInput(ctx context.Context, s *Store, ap AgentApproval, secret *AgentV2SecretSubmission) (map[string]any, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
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
		providerID, displayName, ok := supportedSecretCardProvider(payload.Provider)
		if !ok {
			return nil, errors.New("unsupported provider for secret request")
		}
		apiCreds := s.AI.Available()
		fixture := s.providerFixture
		mode := providerID
		if !apiCreds || (fixture && providers.TestAICredential(val)) {
			mode = "test"
		}
		name := strings.TrimSpace(secret.Name)
		if name == "" {
			name = displayName
		}
		if len(name) > 80 {
			name = agents.SanitizeTitle(name, displayName)
		}
		view, err := s.AI.ChangeAIConnection(ctx, AIConnectionCommand{
			Action:         "add",
			Provider:       providerID,
			CredentialMode: mode,
			Name:           name,
			Key:            val,
			Passphrase:     string(passBytes),
		})
		if err != nil {
			// Guard against any downstream error accidentally reflecting user secret bytes.
			if strings.Contains(err.Error(), val) {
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
