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
	th, err := s.CreateThread(t.Context(), "news-researcher", "V2 test thread", ref, model)
	if err != nil {
		return AgentV2RunResult{}, err
	}
	toolsDisabled := false
	return s.RunAgentV2Turn(t.Context(), th.ID, AgentV2PromptInput{
		Content:       prompt,
		ConnectionRef: ref,
		Model:         model,
		ToolsEnabled:  &toolsDisabled,
	}, nil)
}

func dropEmptyHistoryFixture(t *testing.T, s *Store) {
	t.Helper()
	var exists, n int
	if e := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='agent_history'").Scan(&exists); e != nil {
		t.Fatal(e)
	}
	if exists == 0 {
		return
	}
	if e := s.db.QueryRow("SELECT count(*) FROM agent_history").Scan(&n); e != nil {
		t.Fatal(e)
	}
	if n != 0 {
		t.Fatal("unexpected non-empty history")
	}
	if _, e := s.db.Exec("DROP TRIGGER task_history_pause; DROP TRIGGER task_history_immutable_update; DROP TRIGGER task_history_immutable_delete; DROP TABLE agent_history;"); e != nil {
		t.Fatal(e)
	}
}
