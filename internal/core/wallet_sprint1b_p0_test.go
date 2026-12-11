package core

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

type bridgeQuoteMockTransport struct {
	depositAddr string
}

func (m bridgeQuoteMockTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	body := fmt.Sprintf(`{
		"steps":[{"items":[{"data":{"depositAddress":%q}}]}],
		"details":{"currencyOut":{"amountFormatted":"24.75"},"timeEstimate":15},
		"fees":{"relayer":{"amountUsd":"0.20"},"gas":{"amountUsd":"0.05"}}
	}`, m.depositAddr)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func TestSprint1BBridgeQuoteVerificationAndMainnetCoreGuards(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	s := fixtureStore(t)
	s.allowLiveCustody = false

	svc, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	s.providerFixture = false

	devTrader, err := svc.CreateNativeWallet(ctx, "Dev Trader", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	devVault, err := svc.CreateNativeWallet(ctx, "Dev Vault", custody.RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	mainTrader, err := svc.CreateNativeWallet(ctx, "Main Trader", custody.RoleTrading, custody.OfficialMainnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	mainPeer, err := svc.CreateNativeWallet(ctx, "Main Peer", custody.RoleTrading, custody.OfficialMainnetRPC)
	if err != nil {
		t.Fatal(err)
	}

	pol := devTrader.Policy
	pol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram}
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked"}
	pol.AllowAnySwapToken = true
	pol.AllowBridgeDeposits = true
	pol.MaxDailyUSD = 10_000
	pol.SOLCap.MaxPerTxRaw = 5_000_000_000
	pol.SOLCap.MaxDailyRaw = 10_000_000_000
	if _, err := svc.UpdatePolicy(ctx, devTrader.ID, pol, true, devTrader.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	// 1. P0 #2: In non-fixture mode, PrepareHyperliquidBridgeDeposit MUST reject arbitrary unquoted depositAddress.
	attPub, _, _ := ed25519.GenerateKey(rand.Reader)
	attackerAddr := custody.Base58Encode(attPub)
	quotedPub, _, _ := ed25519.GenerateKey(rand.Reader)
	quotedAddr := custody.Base58Encode(quotedPub)
	destEVM := "0x2222222222222222222222222222222222222222"

	if _, err := s.PrepareHyperliquidBridgeDeposit(ctx, HyperliquidBridgePrepareRequest{
		SourceWalletID:     devTrader.ID,
		SourceAsset:        "USDC",
		AmountHuman:        "25",
		Destination:        "hypercore",
		DestinationAddress: destEVM,
		DepositAddress:     attackerAddr,
		Provider:           "relay",
	}); !errors.Is(err, custody.ErrPolicyDenied) {
		t.Fatalf("expected unquoted bridge depositAddress rejected with ErrPolicyDenied, got %v", err)
	}

	// Vault MUST ALWAYS be rejected for bridge deposits.
	if _, err := s.PrepareHyperliquidBridgeDeposit(ctx, HyperliquidBridgePrepareRequest{
		SourceWalletID:     devVault.ID,
		SourceAsset:        "SOL",
		AmountHuman:        "0.1",
		Destination:        "hypercore",
		DestinationAddress: destEVM,
		DepositAddress:     quotedAddr,
		Provider:           "relay",
	}); !errors.Is(err, custody.ErrRoleDenied) {
		t.Fatalf("expected Vault bridge deposit rejected with ErrRoleDenied, got %v", err)
	}

	// Once QuoteHyperliquidBridge returns quotedAddr from Relay, PrepareHyperliquidBridgeDeposit accepts it!
	s.marketDataTransport = bridgeQuoteMockTransport{depositAddr: quotedAddr}
	qRes, err := s.QuoteHyperliquidBridge(ctx, HyperliquidBridgeQuoteRequest{
		SourceWalletID:     devTrader.ID,
		SourceAsset:        "USDC",
		AmountHuman:        "25",
		Destination:        "hypercore",
		DestinationAddress: destEVM,
		Provider:           "relay",
	})
	if err != nil || qRes.DepositAddress != quotedAddr {
		t.Fatalf("QuoteHyperliquidBridge failed: res=%+v err=%v", qRes, err)
	}
	bRev, err := s.PrepareHyperliquidBridgeDeposit(ctx, HyperliquidBridgePrepareRequest{
		SourceWalletID:     devTrader.ID,
		SourceAsset:        "USDC",
		AmountHuman:        "25",
		Destination:        "hypercore",
		DestinationAddress: destEVM,
		DepositAddress:     quotedAddr,
		Provider:           "relay",
	})
	if err != nil || !bRev.AllowBridgeDeposit {
		t.Fatalf("expected quoted bridge deposit prepare to succeed with AllowBridgeDeposit=true, rev=%+v err=%v", bRev, err)
	}

	// 2. P0 #8: ALL previously missing Core write paths MUST enforce checkMainnetCustodyAllowed on Mainnet!
	if _, err := s.RunBatchDisperse(ctx, BatchDisperseRequest{
		SourceWalletID:  mainTrader.ID,
		TargetWalletIDs: []string{mainPeer.ID},
		Mode:            "equal",
		TotalSol:        "0.1",
		DryRun:          false,
	}); !errors.Is(err, custody.ErrPolicyDenied) {
		t.Fatalf("expected RunBatchDisperse blocked on Mainnet without --allow-live-custody, got %v", err)
	}
	if _, err := s.RunBatchConsolidate(ctx, BatchConsolidateRequest{
		SourceWalletIDs:  []string{mainTrader.ID},
		DestinationVault: mainPeer.PublicKey,
		DryRun:           false,
	}); !errors.Is(err, custody.ErrPolicyDenied) {
		t.Fatalf("expected RunBatchConsolidate blocked on Mainnet without --allow-live-custody, got %v", err)
	}
	if _, err := s.ScanReclaimRent(ctx, RentReclaimRequest{
		WalletIDs: []string{mainTrader.ID},
		Execute:   true,
	}); !errors.Is(err, custody.ErrPolicyDenied) {
		t.Fatalf("expected ScanReclaimRent(Execute:true) blocked on Mainnet without --allow-live-custody, got %v", err)
	}
	if _, err := s.PrepareSolanaDeFiAction(ctx, SolanaDeFiActionPrepareRequest{
		WalletID:    mainTrader.ID,
		PoolID:      "meteora-sol-usdc-dlmm",
		Action:      "deposit_lp",
		AmountHuman: "0.1",
	}); !errors.Is(err, custody.ErrPolicyDenied) {
		t.Fatalf("expected PrepareSolanaDeFiAction blocked on Mainnet without --allow-live-custody, got %v", err)
	}
	if _, err := s.PrepareHyperliquidBridgeDeposit(ctx, HyperliquidBridgePrepareRequest{
		SourceWalletID:     mainTrader.ID,
		SourceAsset:        "SOL",
		AmountHuman:        "0.1",
		Destination:        "hypercore",
		DestinationAddress: destEVM,
		DepositAddress:     quotedAddr,
		Provider:           "relay",
	}); !errors.Is(err, custody.ErrPolicyDenied) {
		t.Fatalf("expected PrepareHyperliquidBridgeDeposit blocked on Mainnet without --allow-live-custody, got %v", err)
	}
	if _, err := s.createJupiterTriggerV1Order(ctx, mainTrader, onchain.SOL, onchain.USDC, 9, 6, "0.1", 200, 150, 0); !errors.Is(err, custody.ErrPolicyDenied) {
		t.Fatalf("expected createJupiterTriggerV1Order blocked on Mainnet without --allow-live-custody, got %v", err)
	}
}

func TestSprint1BHTTPStepUpAuthCtxPropagationOverOwnerAuthenticatedSigner(t *testing.T) {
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

	const ownerPass = "Sprint1B-HTTP-Pass!2026"
	if err := signerSvc.ConfigureOwnerAuth(ctx, ownerPass); err != nil {
		t.Fatal(err)
	}

	appSockPath := filepath.Join(dir, "app.sock")
	ownerSockPath := filepath.Join(dir, "owner.sock")
	appSock, err := custody.StartSocketServerAt(signerSvc, appSockPath, os.Getuid(), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = appSock.Close(context.Background()) })
	ownerSock, err := custody.StartOwnerSocketServerAt(signerSvc, ownerSockPath, os.Getuid(), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ownerSock.Close(context.Background()) })

	s := fixtureStore(t)
	s.ConfigureCustodySocket(appSockPath)
	s.ConfigureCustodyOwnerSocket(ownerSockPath)
	s.providerFixture = true

	if err := s.setLocalOwnerPasswordKeeping(ctx, ownerPass, ""); err != nil {
		t.Fatal(err)
	}
	sessTok, err := s.Login(ctx, ownerPass)
	if err != nil {
		t.Fatal(err)
	}

	h, err := NewHTTPHandler(s, "http://127.0.0.1:7332", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	h.instanceLocation = "local"

	// Create 2 hot trading wallets and 1 vault via direct signer service.
	hot1, err := signerSvc.CreateNativeWallet(ctx, "Hot 1", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	hot2, err := signerSvc.CreateNativeWallet(ctx, "Hot 2", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	vault, err := signerSvc.CreateNativeWallet(ctx, "Vault", custody.RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []custody.WalletPublic{hot1, hot2} {
		pol := w.Policy
		pol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram}
		pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked"}
		pol.AllowAnySwapToken = true
		pol.MaxDailyUSD = 10_000
		pol.SOLCap.MaxPerTxRaw = 5_000_000_000
		pol.SOLCap.MaxDailyRaw = 10_000_000_000
		if _, err := signerSvc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
			t.Fatal(err)
		}
	}

	doReq := func(method, path, body, stepUpTok string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1:7332"+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set("Origin", "http://127.0.0.1:7332")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+sessTok)
		req.Header.Set("X-CSRF-Token", csrfToken(sessTok))
		if stepUpTok != "" {
			req.Header.Set("X-Fased-Step-Up", stepUpTok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	getStepUpBound := func(action, walletID, bindingDigest string) string {
		t.Helper()
		bodyObj := map[string]string{
			"password": ownerPass,
			"action":   action,
			"walletId": walletID,
		}
		if bindingDigest != "" {
			bodyObj["bindingDigest"] = bindingDigest
		}
		rawBody, _ := json.Marshal(bodyObj)
		rec := doReq(http.MethodPost, "/api/v1/auth/step-up", string(rawBody), "")
		if rec.Code != 200 {
			t.Fatalf("step-up(%s/%s) failed (%d): %s", action, walletID, rec.Code, rec.Body.String())
		}
		var out struct {
			StepUpToken string `json:"stepUpToken"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.StepUpToken == "" {
			t.Fatalf("step-up(%s/%s) empty token: %s", action, walletID, rec.Body.String())
		}
		return out.StepUpToken
	}
	getStepUp := func(action, walletID string) string {
		return getStepUpBound(action, walletID, "")
	}

	// 1. P0 #6: export-raw-key via HTTP step-up succeeds over owner.sock!
	exportStepUp := getStepUp("export-raw-key", hot1.ID)
	expRec := doReq(http.MethodPost, "/api/v1/wallets/"+hot1.ID+"/export-key", `{"acknowledgeRisk":true}`, exportStepUp)
	if expRec.Code != 200 || !strings.Contains(expRec.Body.String(), "base58PrivateKey") {
		t.Fatalf("expected export-raw-key 200 with base58PrivateKey, got %d: %s", expRec.Code, expRec.Body.String())
	}

	// 2. P0 #4 + PR S1a: batch/disperse via HTTP step-up requires manifest-bound "execute-batch" digest!
	dispBody := fmt.Sprintf(
		`{"sourceWalletId":%q,"targetWalletIds":[%q,%q],"mode":"equal","totalSol":"0.2","dryRun":false}`,
		hot1.ID, hot2.ID, vault.ID,
	)
	unboundDispStepUp := getStepUp("execute-batch", "*")
	dispChallenge := doReq(http.MethodPost, "/api/v1/wallets/batch/disperse", dispBody, unboundDispStepUp)
	if dispChallenge.Code != 403 {
		t.Fatalf("expected unbound execute-batch to return 403 step_up_required challenge, got %d: %s", dispChallenge.Code, dispChallenge.Body.String())
	}
	var dispChal struct {
		Action        string `json:"action"`
		WalletID      string `json:"walletId"`
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(dispChallenge.Body.Bytes(), &dispChal); err != nil || dispChal.Action != "execute-batch" || dispChal.BindingDigest == "" {
		t.Fatalf("expected execute-batch bindingDigest challenge, got %s", dispChallenge.Body.String())
	}
	dispStepUp := getStepUpBound(dispChal.Action, dispChal.WalletID, dispChal.BindingDigest)
	dispRec := doReq(http.MethodPost, "/api/v1/wallets/batch/disperse", dispBody, dispStepUp)
	if dispRec.Code != 200 {
		t.Fatalf("batch/disperse failed (%d): %s", dispRec.Code, dispRec.Body.String())
	}
	var dispOut BatchDisperseResponse
	_ = json.Unmarshal(dispRec.Body.Bytes(), &dispOut)
	if dispOut.ExecutedCount != 2 {
		t.Fatalf("expected batch/disperse ExecutedCount=2 under RequireOwnerAuth, got %+v", dispOut)
	}

	// 3. P0 #4 + PR S1a: batch/consolidate via HTTP step-up uses manifest-bound "execute-batch" across hot1 + hot2!
	consBody := fmt.Sprintf(
		`{"sourceWalletIds":[%q,%q],"destinationVault":%q,"dryRun":false}`,
		hot1.ID, hot2.ID, vault.Handle,
	)
	consChallenge := doReq(http.MethodPost, "/api/v1/wallets/batch/consolidate", consBody, "")
	if consChallenge.Code != 403 {
		t.Fatalf("expected batch/consolidate challenge 403, got %d: %s", consChallenge.Code, consChallenge.Body.String())
	}
	var consChal struct {
		Action        string `json:"action"`
		WalletID      string `json:"walletId"`
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(consChallenge.Body.Bytes(), &consChal); err != nil || consChal.Action != "execute-batch" || consChal.BindingDigest == "" {
		t.Fatalf("expected consolidate execute-batch bindingDigest challenge, got %s", consChallenge.Body.String())
	}
	consStepUp := getStepUpBound(consChal.Action, consChal.WalletID, consChal.BindingDigest)
	consRec := doReq(http.MethodPost, "/api/v1/wallets/batch/consolidate", consBody, consStepUp)
	if consRec.Code != 200 {
		t.Fatalf("batch/consolidate failed (%d): %s", consRec.Code, consRec.Body.String())
	}
	var consOut BatchConsolidateResponse
	_ = json.Unmarshal(consRec.Body.Bytes(), &consOut)
	if consOut.ExecutedCount != 2 {
		t.Fatalf("expected batch/consolidate ExecutedCount=2 under RequireOwnerAuth, got %+v", consOut)
	}

	// 4. P0 #4: panic-evacuate via HTTP step-up ("panic-evacuate", "*") passes authCtx across hot1 + hot2!
	panicStepUp := getStepUp("panic-evacuate", "*")
	panicRec := doReq(http.MethodPost, "/api/v1/wallets/panic-evacuate", fmt.Sprintf(
		`{"destinationVault":%q,"dryRun":false,"reason":"sprint1b-test"}`,
		vault.Handle,
	), panicStepUp)
	if panicRec.Code != 200 {
		t.Fatalf("panic-evacuate failed (%d): %s", panicRec.Code, panicRec.Body.String())
	}
	var panicOut PanicEvacuateResponse
	_ = json.Unmarshal(panicRec.Body.Bytes(), &panicOut)
	if panicOut.EvacuatedWallets != 2 || !panicOut.GlobalKillActive {
		t.Fatalf("expected panic-evacuate EvacuatedWallets=2 + GlobalKillActive under RequireOwnerAuth, got %+v", panicOut)
	}
}
