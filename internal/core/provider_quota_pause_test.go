package core

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

// A provider rejection or uncertain use must stop the shared account, including
// permissions held by another profile. No monetary hold is required for quota.
func TestQuotaAPIFailurePausesSharedAccount(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"kimi-code", "ollama-cloud"} {
		for _, native := range []bool{false, true} {
			for _, outcome := range []string{"quota", "unknown"} {
				name := provider + "/fixture/" + outcome
				if native {
					name = provider + "/native/" + outcome
				}
				t.Run(name, func(t *testing.T) {
					s := fixtureStore(t)
					var account AIConnectionView
					var err error
					if native {
						s.provider.apiCredentials = true
						key := disposableAPIInput
						if provider == "kimi-code" {
							key = "sk-kimi-disposable-pause-regression-key"
						}
						account, err = s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "add", Provider: provider, CredentialMode: provider, Key: key, Passphrase: testVaultPassword})
					} else {
						account = addNativeAccount(t, s, provider, false)
					}
					if err != nil {
						t.Fatal(err)
					}
					before, _ := ReadPrivateFile(s.aiVaultPath())
					model := registryForProvider(provider).Models[0].ID
					view, first := nativePermission(t, s, account, model)
					other := agentApply(t, s, AgentCommand{Action: "session-create", ProfileID: "news-researcher", Name: "Shared quota account"})
					other = agentApply(t, s, AgentCommand{Action: "profile-update", ProfileID: other.ProfileID, Name: "Researcher", Provider: provider, Model: model, AccountRef: &account.Ref})
					other = agentApply(t, s, AgentCommand{Action: "chat-review", ProfileID: other.ProfileID, ID: other.Sessions[len(other.Sessions)-1].ID, UseAgentDefaults: true, Limits: &first.Limits, MemorySelection: &AIMemorySelection{Mode: "relevant"}, MaxRuns: 2, AuthorizationSeconds: 900})
					second := *other.ChatReview
					other = agentApply(t, s, AgentCommand{Action: "chat-allow", ProfileID: other.ProfileID, ID: second.SessionID, ChatPermission: &second, ConsentDigest: second.ID})
					if provider == "ollama-cloud" {
						view = agentApply(t, s, AgentCommand{Action: "task-ai-prepare", ProfileID: view.ProfileID, ID: first.SessionID, UseAgentDefaults: true, Name: "Bounded quota task", Text: "Synthetic", IntervalSeconds: 3600, MaxRuns: 1, Limits: &first.Limits, AuthorizationSeconds: 7200})
						task := view.Tasks[len(view.Tasks)-1]
						view = taskAIAuthorize(t, s, view)
						grant, e := s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "task-access-review", Ref: account.Ref, ProfileID: view.ProfileID, Revision: view.Revision, TaskIDs: []string{task.ID}, AuthorizationSeconds: 3600})
						if e != nil {
							t.Fatal(e)
						}
						if _, e = s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "task-access-allow", Ref: account.Ref, Allowance: grant.AccessReview, ConsentDigest: grant.AccessReview.ID, Passphrase: testVaultPassword}); e != nil {
							t.Fatal(e)
						}
					}
					view, _ = s.Agents(t.Context(), view.ProfileID, "")
					view = chatSend(t, s, view, first, "Synthetic provider failure")
					epoch := s.credentialLocked(account.Ref).epoch
					posts := 0
					transport := aiTestTransport(func(r *http.Request) (*http.Response, error) {
						if r.Method != "POST" {
							return (fixtureAITransport{}).RoundTrip(r)
						}
						posts++
						if outcome == "unknown" {
							return nil, errors.New("disposable interrupted transport")
						}
						return &http.Response{StatusCode: 429, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"rate_limit_exceeded","message":"Synthetic quota limit"}}`))}, nil
					})
					if err = s.advanceAgentAI(t.Context(), transport, true); err != nil {
						t.Fatal(err)
					}
					status, _ := s.AIConnection(account.Ref)
					state := s.credentialLocked(account.Ref)
					if !status.PlanPaused || state.epoch <= epoch || state.taskAccess != nil || state.taskAccessLast != 0 || s.aiConnectionValid(account.Ref) || posts != 1 {
						t.Fatal("failed quota account retained shared authority", status.PlanPaused, state.taskAccess != nil, posts)
					}
					for _, permission := range []ChatPermission{first, second} {
						current, _ := s.Agents(t.Context(), permission.ProfileID, "")
						if _, e := s.changeAgents(t.Context(), AgentCommand{Action: "chat-send", ProfileID: permission.ProfileID, ID: permission.SessionID, Revision: current.Revision, Text: "Must not run", ConsentDigest: permission.ID}, true); e == nil {
							t.Fatal("paused account accepted an existing profile permission")
						}
					}
					if _, err = s.refreshProviderModels(t.Context(), account.Ref, fixtureAITransport{}); err != nil {
						t.Fatal(err)
					}
					status, _ = s.AIConnection(account.Ref)
					if !status.PlanPaused {
						t.Fatal("model refresh silently resumed quota account")
					}
					status, err = s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: account.Ref, Passphrase: testVaultPassword})
					if err != nil || status.PlanPaused || status.Locked || s.credentialLocked(account.Ref).taskAccess != nil {
						t.Fatal("explicit unlock did not require new task authority", err)
					}
					after, _ := ReadPrivateFile(s.aiVaultPath())
					if !bytes.Equal(before, after) {
						t.Fatal("failure recovery rewrote credentials")
					}
					view, _ = s.Agents(t.Context(), first.ProfileID, "")
					q := view.AIRequests[len(view.AIRequests)-1]
					if (outcome == "unknown") != aiHasUsageHold(q) {
						t.Fatal("recovery changed uncertain/known usage disposition", q.State, q.CostBasis)
					}
				})
			}
		}
	}
}

// Stage 3 RPC Regression Guard (fased-rpc-testing-and-overuse-guide.md):
// 1. MaxRequestsPerMin is enforced inside CheckServiceQuota.
// 2. custody + wenmining Helius RPC calls automatically increment "helius" CreditsToday & RequestsToday.
func TestHeliusServiceQuotaRPMAndUsageWiring(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := fixtureStore(t)

	// 1. Verify MaxRequestsPerMin enforcement.
	if _, err := s.UpsertServiceQuota(ctx, ServiceQuotaRule{
		ServiceID:         "helius",
		Category:          "data_api",
		Label:             "Helius Solana RPC & DAS",
		DailyCreditBudget: 100_000,
		MaxRequestsPerMin: 2,
		FailClosed:        true,
	}); err != nil {
		t.Fatal(err)
	}
	if dec, err := s.CheckServiceQuota(ctx, "helius"); err != nil || !dec.Allowed {
		t.Fatalf("expected 1st RPM check allowed, got %+v err=%v", dec, err)
	}
	_, _ = s.RecordServiceUsage(ctx, "helius", 0, 1)
	_, _ = s.RecordServiceUsage(ctx, "helius", 0, 1)
	if dec, err := s.CheckServiceQuota(ctx, "helius"); err != nil || dec.Allowed || !strings.Contains(dec.Reason, "RPM limit") {
		t.Fatalf("expected 3rd request blocked by MaxRequestsPerMin=2, got %+v err=%v", dec, err)
	}

	// 2. Raise RPM cap and verify real custody FetchBalance (DAS 10 cr) + ReadWalletAccountsRPC (1 cr) increment Helius credits!
	if _, err := s.UpsertServiceQuota(ctx, ServiceQuotaRule{
		ServiceID:         "helius",
		Category:          "data_api",
		Label:             "Helius Solana RPC & DAS",
		DailyCreditBudget: 100_000,
		MaxRequestsPerMin: 120,
		FailClosed:        true,
	}); err != nil {
		t.Fatal(err)
	}
	s.marketDataTransport = aiTestTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var body string
		switch {
		case strings.Contains(string(raw), `"getGenesisHash"`):
			body = `{"jsonrpc":"2.0","id":1,"result":"` + custody.SolanaDevnetGenesis + `"}`
		case strings.Contains(string(raw), `"getSlot"`):
			body = `{"jsonrpc":"2.0","id":1,"result":12345}`
		case strings.Contains(string(raw), `"getAssetsByOwner"`):
			body = `{"jsonrpc":"2.0","id":1,"result":{"nativeBalance":{"lamports":500000000,"price_per_sol":150,"total_price":75},"items":[]}}`
		default:
			body = `{"jsonrpc":"2.0","id":1,"result":{"value":[null]}}`
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})
	svc, err := s.custodyService()
	if err != nil {
		t.Fatal(err)
	}
	w, err := svc.CreateNativeWallet(ctx, "Metered Helius", custody.RoleMining, "https://devnet.helius-rpc.com/?api-key=test-quota")
	if err != nil {
		t.Fatal(err)
	}
	beforeRules, _ := s.ListServiceQuotas(ctx)
	var beforeCredits int64
	for _, r := range beforeRules {
		if r.ServiceID == "helius" {
			beforeCredits = r.CreditsToday
		}
	}
	if _, err := svc.FetchBalance(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReadWalletAccountsRPC(ctx, w.ID, []string{w.PublicKey}); err != nil {
		t.Fatal(err)
	}
	afterRules, _ := s.ListServiceQuotas(ctx)
	var afterCredits int64
	for _, r := range afterRules {
		if r.ServiceID == "helius" {
			afterCredits = r.CreditsToday
		}
	}
	// Expect +10 (getAssetsByOwner) + 1 (getMultipleAccounts) = +11 credits!
	if delta := afterCredits - beforeCredits; delta != 11 {
		t.Fatalf("expected custody DAS(10)+getMultipleAccounts(1) = +11 Helius credits, got delta=%d (before=%d after=%d)", delta, beforeCredits, afterCredits)
	}
}
