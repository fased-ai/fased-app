package core

import (
	"context"
	"net/http"
	"testing"

	"github.com/fased-ai/fased-app/internal/providersecrets"
)

type aiTestTransport func(*http.Request) (*http.Response, error)

func (f aiTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type testTaskSecrets struct {
	key         []byte
	unavailable bool
}

func (k *testTaskSecrets) Key(_ context.Context, _ string, _ bool) ([]byte, error) {
	if k == nil || k.unavailable || len(k.key) != 32 {
		return nil, providersecrets.ErrUnavailable
	}
	return append([]byte(nil), k.key...), nil
}

func runV2TestTurn(t *testing.T, s *Store, ref, model, prompt string, transport http.RoundTripper) (AgentV2RunResult, error) {
	t.Helper()
	prev := s.agentV2TransportOverride
	if transport != nil {
		s.agentV2TransportOverride = transport
		defer func() { s.agentV2TransportOverride = prev }()
	}
	th, err := s.History.CreateThread(t.Context(), "news-researcher", "V2 test thread", ref, model)
	if err != nil {
		return AgentV2RunResult{}, err
	}
	toolsDisabled := false
	return s.Turns.Run(t.Context(), th.ID, AgentV2PromptInput{
		Content:       prompt,
		ConnectionRef: ref,
		Model:         model,
		ToolsEnabled:  &toolsDisabled,
	}, nil)
}
