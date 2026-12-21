package core

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/providers"
)

// Pausing an account revokes shared dispatch authority across models/refresh
// until explicitly unlocked.
func TestQuotaAPIFailurePausesSharedAccount(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"kimi-code", "ollama-cloud"} {
		t.Run(provider, func(t *testing.T) {
			s := fixtureStore(t)
			s.AI.State.ApiCredentials = true
			key := disposableAPIInput
			if provider == "kimi-code" {
				key = "sk-kimi-disposable-pause-regression-key"
			}
			account, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "add", Provider: provider, CredentialMode: provider, Key: key, Passphrase: testVaultPassword})
			if err != nil {
				t.Fatal(err)
			}
			before, _ := ReadPrivateFile(s.AI.AiVaultPath())
			model := providers.RegistryForProvider(provider).Models[0].ID
			epoch := s.AI.CredentialLocked(account.Ref).Epoch

			if err = s.AI.PauseSignInAccount(account.Ref, "Synthetic quota limit"); err != nil {
				t.Fatal(err)
			}
			status, _ := s.AI.AIConnection(account.Ref)
			state := s.AI.CredentialLocked(account.Ref)
			if !status.PlanPaused || state.Epoch <= epoch || s.AI.AiConnectionValid(account.Ref) {
				t.Fatal("paused account retained authority", status.PlanPaused, state.Epoch)
			}
			if _, err = s.AI.RefreshProviderModels(t.Context(), account.Ref, providers.FixtureAITransport{}); err != nil {
				t.Fatal(err)
			}
			status, _ = s.AI.AIConnection(account.Ref)
			if !status.PlanPaused {
				t.Fatal("model refresh silently resumed quota account")
			}
			if _, err = providers.Resolve(t.Context(), s.AI, account.Ref, "", model, "", ""); err == nil {
				t.Fatal("paused account resolved for V2 turn")
			}
			status, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: account.Ref, Passphrase: testVaultPassword})
			if err != nil || status.PlanPaused || status.Locked {
				t.Fatal("explicit unlock did not clear pause", err)
			}
			after, _ := ReadPrivateFile(s.AI.AiVaultPath())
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

func TestMiningQuotaReservesSignerAndDirectAttempts(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	rule := ServiceQuotaRule{ServiceID: "helius", Category: "data_api", Label: "Solana", EngineLimits: map[string]int64{"mine": 11}, PausedEngines: []string{"mine"}}
	set := func() {
		if _, err := s.UpsertServiceQuota(ctx, rule); err != nil {
			t.Fatal(err)
		}
	}
	set()
	for _, cost := range []int64{-1, 0, 1} {
		if _, _, err := s.beginMiningRPC("rpc", cost); err == nil {
			t.Fatal("paused mining admitted")
		}
	}
	rule.PausedEngines = nil
	set()
	s.recordSolanaRPCUsage("rpc", "getMultipleAccounts", 1)
	if _, _, err := s.beginMiningRPC("rpc", 1); err != nil {
		t.Fatal(err)
	}
	limit, finish, err := s.beginMiningRPC("", 0)
	if err != nil || limit.Credits != 10 {
		t.Fatalf("signer remaining %d, %v", limit.Credits, err)
	}
	if _, _, err := s.beginMiningRPC("rpc", 1); err == nil {
		t.Fatal("concurrent call exceeded remaining budget")
	}
	finish(custody.MiningRPCUsage{Credits: 1, Attempts: 1})
	if _, _, err := s.beginMiningRPC("rpc", 10); err == nil {
		t.Fatal("expensive method overshot cap")
	}
	if _, _, err := s.beginMiningRPC("rpc", 9); err != nil {
		t.Fatal(err)
	}
	for _, cost := range []int64{-1, 0, 1} {
		if _, _, err := s.beginMiningRPC("rpc", cost); err == nil {
			t.Fatal("exhausted mining admitted")
		}
	}
	list, _ := s.ListServiceQuotas(ctx)
	for _, q := range list {
		if q.ServiceID == "helius" && (q.BySource["mine"] != 11 || q.BySource["balance"] != 1 || q.CreditsToday != 12) {
			t.Fatalf("wrong allocation %v", q.BySource)
		}
	}
}

// Exercise the actual signer socket with an isolated wallet. A dead socket
// must release its reservation and a later read may only use the remaining budget.
func TestMineSignerReconnect(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	if _, err := s.UpsertServiceQuota(ctx, ServiceQuotaRule{ServiceID: "helius", Category: "data_api", Label: "Solana", MaxRequestsPerMin: 2, EngineLimits: map[string]int64{"mine": 2}}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	tr := aiTestTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var result string
		switch {
		case bytes.Contains(raw, []byte("getGenesisHash")):
			result = `"` + custody.SolanaDevnetGenesis + `"`
		case bytes.Contains(raw, []byte("getSlot")):
			result = "101"
		case bytes.Contains(raw, []byte("getMultipleAccounts")):
			calls.Add(1)
			if r.URL.Host == "devnet.helius-rpc.com" {
				return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{"10"}}, Body: http.NoBody}, nil
			}
			if r.URL.Host != "api.devnet.solana.com" {
				return nil, errors.New("unexpected RPC")
			}
			result = `{"context":{"slot":101},"value":[null]}`
		default:
			return nil, errors.New("unexpected method")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":` + result + `}`))}, nil
	})
	cfg := custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true, AllowInsecureDevKEK: true, RPCTransport: tr}
	svc, err := custody.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if svc != nil {
			svc.Close()
		}
	}()
	w, err := svc.CreateNativeWallet(ctx, "Mine", custody.RoleMining, "https://devnet.helius-rpc.com/?api-key=fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SetWalletRPC(ctx, w.ID, custody.KeepWalletPrimary, custody.OfficialDevnetRPC, "owner"); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(t.TempDir(), "s.sock")
	start := func() *custody.SocketServer {
		srv, err := custody.StartSocketServerAt(svc, socket, os.Getuid(), 0600)
		if err != nil {
			t.Fatal(err)
		}
		return srv
	}
	srv := start()
	client, err := custody.NewSocketClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err = client.GetWallet(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	if err = srv.Close(ctx); err != nil {
		t.Fatal(err)
	}
	svc.Close()
	read := func() (custody.WalletAccountsRPCResult, error) {
		return client.ReadWalletAccountsRPC(custody.WithMiningRPC(ctx, s.beginMiningRPC), w.ID, []string{custody.SolanaSystemProgram})
	}
	if _, err := read(); err == nil || calls.Load() != 0 {
		t.Fatal("offline signer served an account read")
	}
	svc, err = custody.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv = start()
	defer srv.Close(ctx)
	res, err := read()
	if err != nil || res.ContextSlot != 101 || calls.Load() != 2 {
		t.Fatalf("reconnect: calls=%d slot=%d err=%v", calls.Load(), res.ContextSlot, err)
	}
	if _, err := read(); err == nil || !strings.Contains(err.Error(), "quota") || calls.Load() != 2 {
		t.Fatalf("exhausted read: %v", err)
	}
	rules, err := s.ListServiceQuotas(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range rules {
		if q.ServiceID == "helius" {
			if q.ByHost["helius-rpc.com"] != 1 || q.ByHost["rpc"] != 1 || q.BySource["mine"] != 2 || q.RequestsToday != 2 || q.CreditsToday != 2 {
				t.Fatalf("usage mismatch: %v", q)
			}
			return
		}
	}
	t.Fatal("missing quota")
}

func TestMiningRPMReservation(t *testing.T) {
	s := fixtureStore(t)
	_, err := s.UpsertServiceQuota(t.Context(), ServiceQuotaRule{ServiceID: "helius", Category: "data_api", Label: "Solana", MaxRequestsPerMin: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.beginMiningRPC("rpc", 10); err != nil {
		t.Fatal(err)
	}
	_, finish, err := s.beginMiningRPC("", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.beginMiningRPC("rpc", 1); err == nil {
		t.Fatal("another call consumed the signer's last RPM slot")
	}
	finish(custody.MiningRPCUsage{})
	if _, _, err := s.beginMiningRPC("rpc", 1); err != nil {
		t.Fatal("unused slot not released", err)
	}
	if _, _, err := s.beginMiningRPC("rpc", 1); err == nil {
		t.Fatal("RPM cap exceeded")
	}
}

func TestMiningRPMConcurrentWalletCapacity(t *testing.T) {
	s := fixtureStore(t)
	if _, err := s.UpsertServiceQuota(t.Context(), ServiceQuotaRule{ServiceID: "helius", Category: "data_api", Label: "Solana", MaxRequestsPerMin: 20}); err != nil {
		t.Fatal(err)
	}
	a, finishA, err := s.beginMiningRPC("", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer finishA(custody.MiningRPCUsage{})
	b, finishB, err := s.beginMiningRPC("", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer finishB(custody.MiningRPCUsage{})
	if a.Attempts != 10 || b.Attempts != 10 {
		t.Fatal(a, b)
	}
	if _, _, err = s.beginMiningRPC("rpc", 1); err == nil {
		t.Fatal("overbooked")
	}
}
