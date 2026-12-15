package core

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestSolanaWalletAtomicActivationAndBoundedAutoTriggerV1(t *testing.T) {
	t.Parallel()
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
