package core

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func solanaOwnerFixture(t *testing.T) (*Store, *custody.Service, *httptest.Server, string, string, string) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()

	signerSvc, err := custody.NewService(custody.Config{
		DataDir:          filepath.Join(dir, "signer"),
		FixtureMode:      true,
		FastKDF:          true,
		RequireOwnerAuth: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signerSvc.Close() })

	appSrv, err := custody.StartSocketServerAt(signerSvc, filepath.Join(dir, "app.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = appSrv.Close(ctx) })
	ownerSrv, err := custody.StartOwnerSocketServerAt(signerSvc, filepath.Join(dir, "owner.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ownerSrv.Close(ctx) })

	s := fixtureStore(t)
	s.providerFixture = true
	s.ConfigureCustodySocket(appSrv.SocketPath())
	s.ConfigureCustodyOwnerSocket(ownerSrv.SocketPath())

	ts, token, csrf := startV2HTTPTestServer(t, s)
	const ownerPass = "SolanaUX-E2E-OwnerPass!2026"
	if code, body := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": ownerPass}); code != http.StatusOK {
		t.Fatalf("POST /api/v1/auth/password: %d %s", code, body)
	}

	return s, signerSvc, ts, token, csrf, ownerPass
}

func TestSolanaWalletAtomicActivationAndBoundedAutoTriggerV1(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, ts, token, csrf, ownerPass := solanaOwnerFixture(t)
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Atomic policy + connections activation on a fresh Trading wallet requires ONE bound step-up.
	tradingW, err := cs.CreateNativeWallet(ctx, "Main Trader", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	pol := tradingW.Policy
	pol.ApprovalMode = custody.ApprovalBoundedAuto
	pol.AutoConfirmManual = true
	pol.AutoApproveMaxUSD = 1000
	pol.MaxDailyUSD = 5000
	pol.AllowAnySwapToken = true
	pol.AllowBridgeDeposits = true
	pol.BlockFreezeAuthority = true
	pol.MinReserveLamports = 50_000_000
	pol.Operations = []string{
		"solana.nativeTransfer",
		"solana.splTransferChecked",
		"jupiter.swap",
		"jupiter.trigger",
		"jupiter.triggerV1",
		"jupiter.recurringV1",
		"trade.order",
	}
	pol.Programs = []string{
		custody.SolanaSystemProgram,
		custody.SolanaComputeBudget,
		custody.SolanaTokenProgram,
		custody.SolanaATAProgram,
		custody.SolanaJupiterV6Program,
	}
	pol.SOLCap.MaxPerTxRaw = 1_000_000_000
	pol.SOLCap.MaxDailyRaw = 5_000_000_000
	conns := custody.WalletConnections{
		AllowTradeManual: true,
		AllowTradeBots:   false,
		AllowedVenues:    []string{"solana"},
	}

	atomicPayload := map[string]any{
		"policy":             pol,
		"connections":        conns,
		"confirmLoosen":      true,
		"expectedPolicyHash": tradingW.Policy.PolicyHash,
	}
	// Missing step-up returns 403 with bindingDigest covering BOTH policy and connections.
	code, chalBody := doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+tradingW.ID+"/policy", ts.URL, token, csrf, "", atomicPayload)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 challenge for atomic policy+connections, got %d %s", code, chalBody)
	}
	var chal struct {
		Action        string `json:"action"`
		WalletID      string `json:"walletId"`
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(chalBody, &chal); err != nil || chal.Action != "policy" || chal.WalletID != tradingW.ID || chal.BindingDigest == "" {
		t.Fatalf("unexpected atomic policy challenge: %s", chalBody)
	}
	expectedPol := pol
	expectedPol.Role = tradingW.Role
	expectedPol.Version = tradingW.Policy.Version + 1
	if want := custody.ComputePolicyAndConnectionsDigest(expectedPol, conns); chal.BindingDigest != want {
		t.Fatalf("bindingDigest mismatch: got %s want %s", chal.BindingDigest, want)
	}
	// Policy-only digest MUST NOT unlock an atomic policy+connections update!
	policyOnlySU := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "policy", tradingW.ID, custody.ComputePolicyHash(expectedPol))
	if code, body := doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+tradingW.ID+"/policy", ts.URL, token, csrf, policyOnlySU, atomicPayload); code != http.StatusForbidden {
		t.Fatalf("expected policy-only digest rejected for policy+connections, got %d %s", code, body)
	}
	// Single bound step-up updates BOTH policy and connections in one request.
	boundSU := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, chal.Action, chal.WalletID, chal.BindingDigest)
	code, respBody := doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+tradingW.ID+"/policy", ts.URL, token, csrf, boundSU, atomicPayload)
	if code != http.StatusOK {
		t.Fatalf("expected 200 on atomic policy+connections update, got %d %s", code, respBody)
	}
	var updated struct {
		Wallet custody.WalletPublic `json:"wallet"`
	}
	if err := json.Unmarshal(respBody, &updated); err != nil {
		t.Fatalf("decode updated wallet: %v", err)
	}
	if updated.Wallet.Policy.ApprovalMode != custody.ApprovalBoundedAuto || !updated.Wallet.Policy.AutoConfirmManual || !updated.Wallet.Policy.AllowBridgeDeposits {
		t.Fatalf("expected bounded_auto + autoConfirmManual + allowBridgeDeposits, got %+v", updated.Wallet.Policy)
	}
	if !updated.Wallet.Connections.AllowTradeManual || updated.Wallet.Connections.AllowTradeBots || len(updated.Wallet.Connections.AllowedVenues) != 1 || updated.Wallet.Connections.AllowedVenues[0] != "solana" {
		t.Fatalf("expected atomic connections applied, got %+v", updated.Wallet.Connections)
	}

	// 2. Invalid role connections on atomic policy+connections reject cleanly WITHOUT mutating policy.
	vaultW, err := cs.CreateNativeWallet(ctx, "Cold Vault", custody.RoleVault, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	vPol := vaultW.Policy
	vPol.SOLCap.MaxDailyRaw = 1_000_000_000
	badConn := custody.WalletConnections{AllowTradeBots: true}
	vPayload := map[string]any{
		"policy":             vPol,
		"connections":        badConn,
		"confirmLoosen":      true,
		"expectedPolicyHash": vaultW.Policy.PolicyHash,
	}
	code, vChalBody := doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+vaultW.ID+"/policy", ts.URL, token, csrf, "", vPayload)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 challenge for vault atomic update, got %d %s", code, vChalBody)
	}
	var vChal struct {
		BindingDigest string `json:"bindingDigest"`
	}
	_ = json.Unmarshal(vChalBody, &vChal)
	vSU := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "policy", vaultW.ID, vChal.BindingDigest)
	if code, body := doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+vaultW.ID+"/policy", ts.URL, token, csrf, vSU, vPayload); code != http.StatusForbidden {
		t.Fatalf("expected 403 rejecting vault bot connections, got %d %s", code, body)
	}
	vaultAfter, err := cs.GetWallet(ctx, vaultW.ID)
	if err != nil {
		t.Fatal(err)
	}
	if vaultAfter.Policy.PolicyHash != vaultW.Policy.PolicyHash {
		t.Fatalf("vault policy mutated despite rejected connections: before=%s after=%s", vaultW.Policy.PolicyHash, vaultAfter.Policy.PolicyHash)
	}

	// 3. Bounded-auto Trading wallet executes Jupiter Trigger V1 create + cancel in 1 click (ZERO step-up) within caps!
	smallCreateTx := buildValidAnchorTriggerOrderB64(t, tradingW.PublicKey, onchain.USDC, onchain.SOL, 100_000_000, 1_000_000_000, false)
	overCapCreateTx := buildValidAnchorTriggerOrderB64(t, tradingW.PublicKey, onchain.USDC, onchain.SOL, 2_000_000_000, 20_000_000_000, false)
	cancelTx := buildValidAnchorTriggerOrderB64(t, tradingW.PublicKey, onchain.USDC, onchain.SOL, 0, 0, true)
	createCall := 0
	s.marketDataTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(r.URL.String(), "/trigger/v1/createOrder"):
			createCall++
			txB64 := smallCreateTx
			if createCall > 1 {
				txB64 = overCapCreateTx
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"order":"JupAutoOrder111111111111111111111111111111","transaction":"` + txB64 + `"}`)),
			}, nil
		case strings.Contains(r.URL.String(), "/trigger/v1/cancelOrder"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"transaction":"` + cancelTx + `"}`)),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{}`)),
			}, nil
		}
	})

	withinCapPayload := map[string]any{
		"walletId":       tradingW.ID,
		"engine":         trade.TriggerEngineOnchainJupV1,
		"kind":           trade.TriggerKindLimit,
		"inputMint":      onchain.USDC,
		"outputMint":     onchain.SOL,
		"inputDecimals":  6,
		"outputDecimals": 9,
		"amountHuman":    "100",
		"targetPriceUsd": 100.0,
	}
	code, createBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/trade/solana/triggers", ts.URL, token, csrf, "", withinCapPayload)
	if code != http.StatusOK {
		t.Fatalf("expected 1-click 200 on bounded-auto Trigger V1 create within cap, got %d %s", code, createBody)
	}
	var tr trade.SolanaTrigger
	if err := json.Unmarshal(createBody, &tr); err != nil || tr.ID == "" || tr.OnchainOrderPubkey == "" {
		t.Fatalf("unexpected 1-click Trigger V1 response: %s", createBody)
	}

	// Cancel also succeeds in 1 click (ZERO step-up) on bounded-auto wallet!
	code, cancelBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/trade/solana/triggers/"+tr.ID+"/cancel", ts.URL, token, csrf, "", nil)
	if code != http.StatusOK {
		t.Fatalf("expected 1-click 200 on bounded-auto Trigger V1 cancel, got %d %s", code, cancelBody)
	}

	// Over-cap Trigger V1 ($2000 > $1000 AutoApproveMaxUSD) STILL enforces txDigest-bound step-up!
	overCapPayload := map[string]any{
		"walletId":       tradingW.ID,
		"engine":         trade.TriggerEngineOnchainJupV1,
		"kind":           trade.TriggerKindLimit,
		"inputMint":      onchain.USDC,
		"outputMint":     onchain.SOL,
		"inputDecimals":  6,
		"outputDecimals": 9,
		"amountHuman":    "2000",
		"targetPriceUsd": 100.0,
	}
	code, overBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/trade/solana/triggers", ts.URL, token, csrf, "", overCapPayload)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 step-up on over-cap Trigger V1 ($2000 > $1000), got %d %s", code, overBody)
	}
	var overChal struct {
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(overBody, &overChal); err != nil || overChal.BindingDigest == "" {
		t.Fatalf("expected bindingDigest on over-cap Trigger V1 challenge, got %s", overBody)
	}
}

func TestSolanaWalletCleanSlateReadyDefaultsAndOwnerOverrides(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()

	signerSvc, err := custody.NewService(custody.Config{
		DataDir:             filepath.Join(dir, "signer"),
		FixtureMode:         true,
		FastKDF:             true,
		AllowMainnetCustody: true,
		RequireOwnerAuth:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signerSvc.Close() })

	appSrv, err := custody.StartSocketServerAt(signerSvc, filepath.Join(dir, "app.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = appSrv.Close(ctx) })

	s := fixtureStore(t)
	s.ConfigureCustodySocket(appSrv.SocketPath())
	s.ConfigureLiveCustody(true)
	ts, token, csrf := startV2HTTPTestServer(t, s)

	ownerPass := "CleanSlatePass!2026"
	if err := signerSvc.ConfigureOwnerAuth(ctx, ownerPass); err != nil {
		t.Fatal(err)
	}
	if code, body := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": ownerPass}); code != http.StatusOK {
		t.Fatalf("set owner password: %d %s", code, body)
	}

	// 1. 1-click readyDefaults creation works across Trading, AI & Bots, Mining, and Vault with ZERO step-up ceremony.
	createReady := func(name, role string, maxPerTx, maxDaily uint64) custody.WalletPublic {
		code, body := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf, "", map[string]any{
			"name":             name,
			"role":             role,
			"rpcUrl":           "https://api.mainnet-beta.solana.com",
			"readyDefaults":    true,
			"maxPerTxLamports": maxPerTx,
			"maxDailyLamports": maxDaily,
		})
		if code != http.StatusOK {
			t.Fatalf("create ready %s (%s): %d %s", name, role, code, body)
		}
		var out struct {
			Wallet custody.WalletPublic `json:"wallet"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode create %s: %v", name, err)
		}
		return out.Wallet
	}

	trader := createReady("Desk Trader", custody.RoleTrading, 1_000_000_000, 5_000_000_000)
	if trader.Policy.ApprovalMode != custody.ApprovalBoundedAuto ||
		!trader.Policy.AutoConfirmManual ||
		!trader.Policy.AllowOwnerAnyDestination ||
		!trader.Policy.AllowOwnerCapOverride ||
		trader.Policy.MinReserveLamports != 0 ||
		trader.Policy.MaxDailyUSD != 0 ||
		trader.Policy.BlockFreezeAuthority ||
		trader.Policy.MaxSlippageBps < 2500 ||
		!slices.Contains(trader.Policy.Operations, "jupiter.swap") ||
		!slices.Contains(trader.Policy.Operations, "jupiter.triggerV1") ||
		!slices.Contains(trader.Policy.Operations, "jupiter.recurringV1") {
		t.Fatalf("unexpected ready Trading policy: %+v", trader.Policy)
	}

	agentW := createReady("Bot Desk", custody.RoleAgent, 0, 0)
	if agentW.Policy.SOLCap.MaxPerTxRaw != 250_000_000 ||
		agentW.Policy.SOLCap.MaxDailyRaw != 1_000_000_000 ||
		slices.Contains(agentW.Policy.Operations, "solana.nativeTransfer") ||
		slices.Contains(agentW.Policy.Operations, "solana.splTransferChecked") ||
		!agentW.Connections.AllowTradeBots {
		t.Fatalf("unexpected ready Agent policy/connections: %+v %+v", agentW.Policy, agentW.Connections)
	}

	miner := createReady("Mainnet Miner", custody.RoleMining, 0, 0)
	if miner.Policy.ApprovalMode != custody.ApprovalManualReview ||
		miner.Policy.Mining == nil || miner.Policy.Mining.Cluster != "mainnet-beta" ||
		miner.Policy.Mining.AllowMainnet || miner.Policy.AutoConfirmManual || miner.MiningConfigured() ||
		slices.Contains(miner.Policy.Operations, "jupiter.swap") ||
		slices.Contains(miner.Policy.Operations, "jupiter.triggerV1") ||
		miner.Policy.AllowBridgeDeposits {
		t.Fatalf("expected a disabled Mainnet mining policy, got %+v", miner.Policy)
	}

	vaultW := createReady("Cold Vault", custody.RoleVault, 0, 0)
	if vaultW.Policy.ApprovalMode != custody.ApprovalManualReview ||
		vaultW.Policy.AutoConfirmManual ||
		!vaultW.Policy.AllowOwnerAnyDestination ||
		!vaultW.Policy.AllowOwnerCapOverride {
		t.Fatalf("unexpected ready Vault policy: %+v", vaultW.Policy)
	}

	// 2. Owner can send SOL to an arbitrary external address WITHOUT allowlist — marked IsExternalTransfer=true so it ALWAYS requires owner step-up!
	extDest := "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin"
	rev, err := signerSvc.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:    trader.ID,
		Operation:   "solana.nativeTransfer",
		Destination: extDest,
		AmountHuman: "0.2",
	})
	if err != nil {
		t.Fatalf("expected owner external send without allowlist to prepare cleanly, got %v", err)
	}
	if !rev.IsExternalTransfer {
		t.Fatalf("expected IsExternalTransfer=true on arbitrary external send, got %+v", rev)
	}
	if custody.AllowInteractiveAutoExecution(trader, rev, "owner") {
		t.Fatal("AllowInteractiveAutoExecution MUST return false on external transfers")
	}

	// 3. Autonomous bot on AI & Bots is STRICTLY BLOCKED from external transfers!
	if _, bErr := signerSvc.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:    agentW.ID,
		Operation:   "solana.nativeTransfer",
		Destination: extDest,
		AmountHuman: "0.05",
		IsBotOrAuto: true,
	}); bErr == nil {
		t.Fatal("expected autonomous bot external transfer on AI & Bots wallet to be denied")
	}
	// Human owner CAN withdraw from their own AI & Bots wallet (forcing owner step-up).
	ownerAgentRev, err := signerSvc.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:    agentW.ID,
		Operation:   "solana.nativeTransfer",
		Destination: extDest,
		AmountHuman: "0.5",
	})
	if err != nil {
		t.Fatalf("expected owner withdrawal from AI & Bots wallet to prepare, got %v", err)
	}
	if !ownerAgentRev.IsExternalTransfer || !ownerAgentRev.ExceedsAutoCap || custody.AllowInteractiveAutoExecution(agentW, ownerAgentRev, "owner") {
		t.Fatalf("expected owner AI withdrawal to require step-up, got %+v", ownerAgentRev)
	}

	// 4. Owner exceeding quick-trade cap (2 SOL > 1 SOL cap) prepares with ExceedsAutoCap=true, forces step-up (403 without token), and executes cleanly WITH owner step-up!
	overRev, err := signerSvc.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:    trader.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vaultW.Handle,
		AmountHuman: "2.0",
	})
	if err != nil {
		t.Fatalf("expected owner over-cap send to prepare cleanly, got %v", err)
	}
	if !overRev.ExceedsAutoCap || custody.AllowInteractiveAutoExecution(trader, overRev, "owner") {
		t.Fatalf("expected ExceedsAutoCap=true and AllowInteractiveAutoExecution=false, got %+v", overRev)
	}
	// Execute without step-up via HTTP MUST return 403 step-up challenge.
	code, noStepBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+trader.ID+"/reviews/"+overRev.ID+"/execute", ts.URL, token, csrf, "", map[string]any{})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 step-up on over-cap owner send, got %d %s", code, noStepBody)
	}
	stepTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "execute", trader.ID, overRev.TxDigest)
	code, okBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+trader.ID+"/reviews/"+overRev.ID+"/execute", ts.URL, token, csrf, stepTok, map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("expected 200 executing over-cap owner send with step-up, got %d %s", code, okBody)
	}

	// 5. A signer restart must not turn a manual Trading baseline into an automatic grant.
	legacyW, err := signerSvc.CreateNativeWallet(ctx, "Legacy Paralyzed", custody.RoleTrading, "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(legacyW.Policy.Operations) != 0 || legacyW.Policy.SOLCap.MaxPerTxRaw != 0 {
		t.Fatalf("expected raw CreateNativeWallet baseline to be paralyzed, got %+v", legacyW.Policy)
	}
	if err := signerSvc.UpgradeLegacyUnconfiguredWallets(ctx); err != nil {
		t.Fatalf("UpgradeLegacyUnconfiguredWallets: %v", err)
	}
	upgraded, err := signerSvc.GetWallet(ctx, legacyW.ID)
	if err != nil {
		t.Fatal(err)
	}
	if upgraded.Policy.PolicyHash != legacyW.Policy.PolicyHash ||
		custody.ComputeConnectionsHash(upgraded.Connections) != custody.ComputeConnectionsHash(legacyW.Connections) ||
		upgraded.Policy.ApprovalMode != custody.ApprovalManualReview || upgraded.Policy.SOLCap.MaxPerTxRaw != 0 {
		t.Fatal("startup migration expanded Trading wallet permissions")
	}
	// Already-configured Desk Trader (custom 1 SOL cap) MUST remain untouched.
	traderAfter, err := signerSvc.GetWallet(ctx, trader.ID)
	if err != nil {
		t.Fatal(err)
	}
	if traderAfter.Policy.SOLCap.MaxPerTxRaw != 1_000_000_000 {
		t.Fatalf("expected configured wallet cap untouched by legacy upgrade, got %d", traderAfter.Policy.SOLCap.MaxPerTxRaw)
	}
}

func TestMiningNetworkHTTP(t *testing.T) {
	for _, network := range []string{"devnet", "mainnet-beta"} {
		t.Run(network, func(t *testing.T) {
			dir := t.TempDir()
			svc, err := custody.NewService(custody.Config{DataDir: dir, FixtureMode: true, FastKDF: true})
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			srv, err := custody.StartSocketServerAt(svc, filepath.Join(dir, "app.sock"), os.Getuid(), 0o600)
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close(t.Context())
			s := fixtureStore(t)
			s.ConfigureCustodySocket(srv.SocketPath())
			ts, token, csrf := startV2HTTPTestServer(t, s)
			rpc := "https://api." + network + ".solana.com"
			if _, err := svc.SetDefaultRPC(t.Context(), rpc, "", "owner"); err != nil {
				t.Fatal(err)
			}
			for _, url := range []string{"", rpc} {
				code, body := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf, "", map[string]any{"role": "mining", "readyDefaults": true, "rpcUrl": url})
				if code != http.StatusOK {
					t.Fatalf("create returned %d", code)
				}
				var out struct {
					Wallet  custody.WalletPublic `json:"wallet"`
					Pending bool                 `json:"miningActivationPending"`
				}
				if err := json.Unmarshal(body, &out); err != nil {
					t.Fatal(err)
				}
				if out.Pending != (network == "mainnet-beta") || out.Wallet.MiningConfigured() == out.Pending || out.Wallet.RPC.UsingDefaultRPC != (url == "") {
					t.Fatal("misreported mining readiness")
				}
			}
		})
	}
}

func TestSolanaTradeOwnerReview(t *testing.T) {
	s, svc, ts, token, csrf, password := solanaOwnerFixture(t)
	ctx := t.Context()
	s.ConfigureLiveCustody(true)
	w, err := svc.CreateNativeWallet(ctx, "Desk", custody.RoleTrading, custody.OfficialMainnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	p := custody.ReadyPolicyForRole(w.Role, "mainnet-beta", 1_000_000_000, 5_000_000_000)
	p.AutoConfirmManual = false
	p.AllowAnySwapToken = true
	p.AutoApproveMaxUSD = 50
	p.ApprovalMode = custody.ApprovalBoundedAuto
	if _, err = svc.UpdatePolicy(ctx, w.ID, p, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	conns := custody.WalletConnections{AllowTradeManual: true, AllowTradeBots: true, AllowedVenues: []string{"solana"}, AgentIDs: []string{"a"}, SkillGrants: []custody.SkillGrant{{SkillID: "scheduled", Actions: []string{"jupiter.swap"}, MaxPerTxUSD: 10, ScheduledAllowed: true}}}
	if _, err = svc.UpdateConnections(ctx, w.ID, conns, "owner"); err != nil {
		t.Fatal(err)
	}
	order := trade.OrderRequest{Venue: "solana", Symbol: "SOL", Strategy: "market", Side: "sell", Quantity: 0.01, EntryPrice: 120, AccountID: w.Handle, ExecutionMode: "live", Mode: "manual"}
	submit := func(o trade.OrderRequest, proof string, want int) []byte {
		t.Helper()
		code, body := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, proof, o)
		if code != want {
			t.Fatalf("order status %d, want %d: %.240s", code, want, body)
		}
		return body
	}
	impostor := order
	impostor.Mode = " BOT "
	submit(impostor, "", 403)
	impostor = order
	impostor.AgentID = "a"
	submit(impostor, "", 403)
	impostor = order
	impostor.Source = "bot"
	submit(impostor, "", 403)
	challenge := func() string {
		t.Helper()
		body := submit(order, "", 403)
		var c struct{ Action, WalletID, BindingDigest string }
		if err := json.Unmarshal(body, &c); err != nil || c.WalletID != w.ID || c.Action != "execute" || len(c.BindingDigest) != 64 {
			t.Fatalf("missing transaction binding: %.200s", body)
		}
		return mintPR5G1StepUp(t, ts.URL, token, csrf, password, c.Action, c.WalletID, c.BindingDigest)
	}
	changed := order
	changed.Quantity *= 2
	submit(changed, challenge(), 409)
	proof := challenge()
	submit(order, proof, 200)
	submit(order, proof, 403)
	for _, mode := range []string{trade.ModeBot, trade.ModeAIAgent} {
		req := order
		req.Mode = mode
		req.Quantity = 0.012
		if mode == trade.ModeBot {
			req.BotID = "scheduled"
		} else {
			req.AgentID = "a"
			req.Quantity = 0.014
		}
		if _, err := s.liveRouter().Execute(ctx, req, 120); err != nil {
			t.Fatalf("bound %s: %v", mode, err)
		}
		req.BotID = "unbound"
		req.AgentID = ""
		if _, err := s.liveRouter().Execute(ctx, req, 120); err == nil {
			t.Fatalf("unassigned %s ran", mode)
		}
	}
}

func TestClusterRecoveryPreviewScope(t *testing.T) {
	ctx := t.Context()
	_, dst, ts, token, csrf, password := solanaOwnerFixture(t)
	source, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	id, original, err := source.CreateNativeWalletCluster(ctx, "Preview", 2, custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	const pass = "synthetic-archive-test"
	archive, _, err := source.ExportEncryptedHDRootRecovery(ctx, id, pass, "owner")
	if err != nil {
		t.Fatal(err)
	}
	post := func(route, proof string) (int, []byte) {
		return doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/clusters/"+route, ts.URL, token, csrf, proof, map[string]any{"archive": json.RawMessage(archive), "passphrase": pass, "rpcUrl": custody.OfficialDevnetRPC})
	}
	step := func() string { return mintPR5G1StepUp(t, ts.URL, token, csrf, password, "restore-preview", "*", "") }
	if code, _ := post("preview-recovery", ""); code != 403 {
		t.Fatalf("preview without owner approval returned %d", code)
	}
	restore := func() string { return mintPR5G1StepUp(t, ts.URL, token, csrf, password, "restore", "*", "") }
	if code, _ := post("import-recovery", restore()); code != 409 {
		t.Fatalf("unpreviewed restore HTTP %d", code)
	}
	proof := step()
	status, body := post("preview-recovery", proof)
	var rows []custody.HDRecoveryAddress
	if status != 200 || json.Unmarshal(body, &rows) != nil || len(rows) != len(original) {
		t.Fatalf("preview HTTP %d count %d", status, len(rows))
	}
	for i, r := range rows {
		if r.Address != original[i].PublicKey || r.Role != original[i].Role {
			t.Fatalf("wrong preview at %d", i)
		}
	}
	if code, _ := post("preview-recovery", proof); code != 403 {
		t.Fatalf("reused preview approval returned %d", code)
	}
	if code, _ := post("import-recovery", step()); code != 403 {
		t.Fatalf("preview proof on import returned %d", code)
	}
	if rows, err := dst.ListWallets(ctx); err != nil || len(rows) != 0 {
		t.Fatal("preview mutated custody", err)
	}
	if code, _ := post("import-recovery", restore()); code != 201 {
		t.Fatalf("reviewed restore HTTP %d", code)
	}
	if code, _ := post("import-recovery", restore()); code != 409 {
		t.Fatalf("replayed restore HTTP %d", code)
	}

}

func TestClusterReviewBinding(t *testing.T) {
	h := new(HTTPHandler)
	now := time.Now()
	raw := []byte("synthetic")
	consume := func(h *HTTPHandler, k string, b []byte, at time.Time) bool {
		_, ok := h.consumeClusterReview(k, b, at)
		return ok
	}
	remember := func() {
		if !h.rememberClusterReview("s", raw, now, walletsvc.RecoveryEvidence{}) {
			t.Fatal("missing preview")
		}
	}
	remember()
	if consume(h, "other", raw, now) || consume(new(HTTPHandler), "s", raw, now) {
		t.Fatal("other session or restart accepted review")
	}
	if consume(h, "s", []byte("changed"), now) || consume(h, "s", raw, now) {
		t.Fatal("changed or consumed archive accepted")
	}
	remember()
	if consume(h, "s", raw, now.Add(5*time.Minute)) {
		t.Fatal("expired review accepted")
	}
	remember()
	results := make(chan bool, 2)
	for range 2 {
		go func() { results <- consume(h, "s", raw, now) }()
	}
	if <-results == <-results {
		t.Fatal("expected exactly one consumer")
	}
}
