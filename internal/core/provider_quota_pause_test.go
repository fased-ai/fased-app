package core

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

// Pausing an account revokes shared dispatch authority across models/refresh
// until explicitly unlocked.
func TestQuotaAPIFailurePausesSharedAccount(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"kimi-code", "ollama-cloud"} {
		t.Run(provider, func(t *testing.T) {
			s := fixtureStore(t)
			s.provider.apiCredentials = true
			key := disposableAPIInput
			if provider == "kimi-code" {
				key = "sk-kimi-disposable-pause-regression-key"
			}
			account, err := s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "add", Provider: provider, CredentialMode: provider, Key: key, Passphrase: testVaultPassword})
			if err != nil {
				t.Fatal(err)
			}
			before, _ := ReadPrivateFile(s.aiVaultPath())
			model := registryForProvider(provider).Models[0].ID
			epoch := s.credentialLocked(account.Ref).epoch

			if err = s.pauseSignInAccount(account.Ref, "Synthetic quota limit"); err != nil {
				t.Fatal(err)
			}
			status, _ := s.AIConnection(account.Ref)
			state := s.credentialLocked(account.Ref)
			if !status.PlanPaused || state.epoch <= epoch || s.aiConnectionValid(account.Ref) {
				t.Fatal("paused account retained authority", status.PlanPaused, state.epoch)
			}
			if _, err = s.refreshProviderModels(t.Context(), account.Ref, fixtureAITransport{}); err != nil {
				t.Fatal(err)
			}
			status, _ = s.AIConnection(account.Ref)
			if !status.PlanPaused {
				t.Fatal("model refresh silently resumed quota account")
			}
			if _, err = resolveAgentV2Provider(t.Context(), s, account.Ref, "", model, "", ""); err == nil {
				t.Fatal("paused account resolved for V2 turn")
			}
			status, err = s.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: account.Ref, Passphrase: testVaultPassword})
			if err != nil || status.PlanPaused || status.Locked {
				t.Fatal("explicit unlock did not clear pause", err)
			}
			after, _ := ReadPrivateFile(s.aiVaultPath())
			if !bytes.Equal(before, after) {
				t.Fatal("pause recovery rewrote credentials")
			}
		})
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

func TestDataAPIQuotasDefaultUnlimitedAndMeteringBreakdown(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := fixtureStore(t)

	rules, err := s.ListServiceQuotas(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]ServiceQuotaRule{}
	for _, r := range rules {
		byID[r.ServiceID] = r
	}
	for _, sid := range []string{"helius", "evm_rpc", "jupiter"} {
		r, ok := byID[sid]
		if !ok {
			t.Fatalf("expected default quota rule %q", sid)
		}
		if r.DailyCreditBudget != 0 || r.MaxRequestsPerMin != 0 {
			t.Fatalf("expected default %q unlimited (0 budget & 0 rpm), got budget=%d rpm=%d", sid, r.DailyCreditBudget, r.MaxRequestsPerMin)
		}
	}

	s.recordSolanaRPCUsage("https://api.mainnet-beta.solana.com", "getAssetsByOwner", 10)
	s.recordEVMRPCUsage("https://ethereum-rpc.publicnode.com", "balance", 4)
	after, err := s.ListServiceQuotas(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var gotSol, gotEvm ServiceQuotaRule
	for _, r := range after {
		if r.ServiceID == "helius" {
			gotSol = r
		}
		if r.ServiceID == "evm_rpc" {
			gotEvm = r
		}
	}
	if gotSol.CreditsToday < 10 || gotSol.BySource["wallets"] < 10 {
		t.Fatalf("expected non-helius Solana RPC usage tracked cleanly, got %+v", gotSol)
	}
	if gotEvm.CreditsToday < 4 || gotEvm.BySource["balance"] < 4 {
		t.Fatalf("expected EVM RPC usage tracked cleanly, got %+v", gotEvm)
	}
}
