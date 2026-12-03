package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
)

func TestLocalProviderCLIPrivateRoundTrip(t *testing.T) {
	for preset, model := range map[string]string{"ollama": "gemma4:e2b", "lmstudio": "google/gemma-4-e2b", "vllm": "google/gemma-4-E2B-it"} {
		t.Run(preset, func(t *testing.T) { localProviderCLIPrivateRoundTrip(t, preset, model) })
	}
}
func localProviderCLIPrivateRoundTrip(t *testing.T, preset, expectedModel string) {
	dir := shortFixtureDir(t, "fa-")
	server, err := core.StartAgentFixture(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Close(ctx); err != nil {
			t.Error(err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	claim, err := server.Store.IssueClaimCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	token, err := server.Store.Claim(t.Context(), claim.Code, "disposable-agent-cli-password")
	if err != nil {
		t.Fatal(err)
	}
	client, err := core.NewClient(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.Token = token
	if err = client.RefreshCSRF(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = client.SaveSession(dir); err != nil {
		t.Fatal(err)
	}

	connectionRaw, _ := json.Marshal(core.AIConnectionCommand{Action: "add", Provider: "local", Server: preset, Passphrase: "disposable-agent-vault-password"})
	connectionIn, connectionOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer connectionIn.Close()
	go func() { _, _ = connectionOut.Write(connectionRaw); _ = connectionOut.Close() }()
	var connectionResult bytes.Buffer
	if err = aiConnectionCommand([]string{"--data-dir", dir, "--request-stdin"}, connectionIn, &connectionResult, io.Discard); err != nil {
		t.Fatal(err)
	}
	var account core.AIConnectionView
	if err = json.Unmarshal(connectionResult.Bytes(), &account); err != nil || account.Provider != "local" || account.Locked || account.LiveCallsEnabled {
		t.Fatal("CLI account setup", err)
	}
	model := ""
	for _, m := range account.Catalog.Models {
		if m.Selectable && m.ID == expectedModel {
			model = m.ID
		}
	}
	if model == "" {
		t.Fatal("named server model missing")
	}
	var v2List struct {
		Profiles []core.AgentProfile `json:"profiles"`
	}
	if err = client.Do(t.Context(), "GET", "/api/v1/agents/v2/profiles", nil, &v2List); err != nil {
		t.Fatal(err)
	}
	var created struct {
		Profile core.AgentProfile `json:"profile"`
	}
	payload := map[string]any{
		"name":          "CLI analyst",
		"persona":       "Keep sources",
		"provider":      account.Provider,
		"connectionRef": account.Ref,
		"model":         model,
	}
	if err = client.Do(t.Context(), "POST", "/api/v1/agents/v2/profiles", payload, &created); err != nil {
		t.Fatal(err)
	}
	p := created.Profile
	if p.Name != "CLI analyst" || p.Persona != "Keep sources" || p.ConnectionRef != account.Ref || p.Provider != account.Provider || p.Model != model {
		t.Fatalf("unexpected V2 profile created: %+v", p)
	}
	var afterList struct {
		Profiles []core.AgentProfile `json:"profiles"`
	}
	if err = client.Do(t.Context(), "GET", "/api/v1/agents/v2/profiles", nil, &afterList); err != nil {
		t.Fatal(err)
	}
	if len(afterList.Profiles) != len(v2List.Profiles)+1 {
		t.Fatalf("expected %d profiles, got %d", len(v2List.Profiles)+1, len(afterList.Profiles))
	}
}
