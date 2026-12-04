package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

type recordedMiningCall struct {
	method  string
	path    string
	headers map[string]string
	in      any
}

type mockMiningClient struct {
	calls []recordedMiningCall
}

func (m *mockMiningClient) Do(ctx context.Context, method, path string, in, out any) error {
	return m.DoWithHeaders(ctx, method, path, nil, in, out)
}

func (m *mockMiningClient) DoWithHeaders(_ context.Context, method, path string, headers map[string]string, in, out any) error {
	m.calls = append(m.calls, recordedMiningCall{method: method, path: path, headers: headers, in: in})
	if ptr, ok := out.(*map[string]any); ok {
		*ptr = map[string]any{"ok": true, "path": path, "method": method}
	} else if ptr, ok := out.(*struct {
		StepUpToken string `json:"stepUpToken"`
	}); ok {
		ptr.StepUpToken = "stepup-tok-123"
	}
	return nil
}

func TestMiningCLIValidationAndDispatch(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer

	if err := miningCommand(nil, nil, &out, &errOut); err == nil || !strings.Contains(err.Error(), "usage:") {
		t.Fatalf("expected usage error, got %v", err)
	}
	if err := miningCommand([]string{"bogus"}, nil, &out, &errOut); err == nil || !strings.Contains(err.Error(), "unknown mining subcommand") {
		t.Fatalf("expected unknown subcommand error, got %v", err)
	}

	mc := &mockMiningClient{}
	ctx := context.Background()

	// 1. status
	out.Reset()
	if err := executeMiningCLI(ctx, mc, "status", miningCLIOptions{Cluster: "devnet", WalletID: "w1"}, &out); err != nil {
		t.Fatalf("status failed: %v", err)
	}
	// 2. oracle
	out.Reset()
	if err := executeMiningCLI(ctx, mc, "oracle", miningCLIOptions{Cluster: "devnet"}, &out); err != nil {
		t.Fatalf("oracle failed: %v", err)
	}
	// 3. self-keeper status + toggle + sweep
	if err := executeMiningCLI(ctx, mc, "self-keeper", miningCLIOptions{}, &out); err != nil {
		t.Fatalf("self-keeper get failed: %v", err)
	}
	if err := executeMiningCLI(ctx, mc, "self-keeper", miningCLIOptions{Toggle: "on"}, &out); err != nil {
		t.Fatalf("self-keeper toggle failed: %v", err)
	}
	if err := executeMiningCLI(ctx, mc, "self-keeper", miningCLIOptions{Toggle: "maybe"}, &out); err == nil {
		t.Fatalf("expected invalid --toggle error")
	}
	if err := executeMiningCLI(ctx, mc, "self-keeper", miningCLIOptions{Sweep: true}, &out); err != nil {
		t.Fatalf("self-keeper sweep failed: %v", err)
	}
	// 4. claim-all (requires wallet)
	if err := executeMiningCLI(ctx, mc, "claim-all", miningCLIOptions{Cluster: "devnet"}, &out); err == nil || !strings.Contains(err.Error(), "--wallet") {
		t.Fatalf("expected missing --wallet error, got %v", err)
	}
	out.Reset()
	if err := executeMiningCLI(ctx, mc, "claim-all", miningCLIOptions{Cluster: "devnet", WalletID: "w1"}, &out); err != nil {
		t.Fatalf("claim-all failed: %v", err)
	}
	// 5. manifest-sync
	out.Reset()
	if err := executeMiningCLI(ctx, mc, "manifest-sync", miningCLIOptions{}, &out); err != nil {
		t.Fatalf("manifest-sync failed: %v", err)
	}

	if len(mc.calls) != 7 {
		t.Fatalf("expected 7 HTTP calls, got %d: %+v", len(mc.calls), mc.calls)
	}
	if mc.calls[0].method != http.MethodGet || !strings.HasPrefix(mc.calls[0].path, "/api/v1/mining/status?") {
		t.Fatalf("unexpected call 0: %+v", mc.calls[0])
	}
	if mc.calls[1].path != "/api/v1/mining/oracle?cluster=devnet" {
		t.Fatalf("unexpected call 1: %+v", mc.calls[1])
	}
	if mc.calls[3].method != http.MethodPost || mc.calls[3].path != "/api/v1/mining/self-keeper/toggle" {
		t.Fatalf("unexpected call 3: %+v", mc.calls[3])
	}
	if mc.calls[5].method != http.MethodPost || mc.calls[5].path != "/api/v1/mining/claim-all" {
		t.Fatalf("unexpected call 5: %+v", mc.calls[5])
	}
	if mc.calls[6].method != http.MethodPost || mc.calls[6].path != "/api/v1/mining/manifest/sync" {
		t.Fatalf("unexpected call 6: %+v", mc.calls[6])
	}

	var decoded map[string]any
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || decoded["ok"] != true {
		t.Fatalf("expected valid JSON output from CLI, got %q err=%v", out.String(), err)
	}

	// 6. claim-all with --step-up issues /api/v1/auth/step-up and attaches X-Fased-Step-Up header.
	mcStep := &mockMiningClient{}
	out.Reset()
	if err := executeMiningCLI(ctx, mcStep, "claim-all", miningCLIOptions{
		Cluster:        "devnet",
		WalletID:       "w1",
		StepUp:         true,
		StepUpPassword: "owner-secret-password",
	}, &out); err != nil {
		t.Fatalf("claim-all --step-up failed: %v", err)
	}
	if len(mcStep.calls) != 2 {
		t.Fatalf("expected 2 calls for --step-up claim-all, got %d", len(mcStep.calls))
	}
	if mcStep.calls[0].path != "/api/v1/auth/step-up" {
		t.Fatalf("expected step-up token request first, got %+v", mcStep.calls[0])
	}
	if mcStep.calls[1].path != "/api/v1/mining/claim-all" || mcStep.calls[1].headers["X-Fased-Step-Up"] != "stepup-tok-123" {
		t.Fatalf("expected X-Fased-Step-Up header on claim-all, got %+v", mcStep.calls[1])
	}
	if miningCommandTimeout("claim-all") != 120*time.Second || miningCommandTimeout("status") != 30*time.Second {
		t.Fatalf("unexpected CLI command timeouts: claim-all=%s status=%s", miningCommandTimeout("claim-all"), miningCommandTimeout("status"))
	}
}
