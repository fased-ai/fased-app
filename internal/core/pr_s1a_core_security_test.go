package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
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

func buildValidAnchorTriggerOrderB64(t *testing.T, ownerPubB58, inMint, outMint string, makingAmt, takingAmt uint64, isCancel bool) string {
	t.Helper()
	_, ownerPK, err := custody.ValidateSolanaPublicAddress(ownerPubB58)
	if err != nil {
		t.Fatal(err)
	}
	trigKey, _ := onchain.Key(onchain.JupiterTriggerV1)
	inKey, _ := onchain.Key(inMint)
	outKey, _ := onchain.Key(outMint)
	var bh [32]byte
	bh[0] = 0x42
	bh[31] = 0x24

	var ixData []byte
	if isCancel {
		ixData = append([]byte{}, onchain.DiscJupiterTriggerCancelOrder[:]...)
	} else {
		ixData = make([]byte, 33)
		copy(ixData[:8], onchain.DiscJupiterTriggerInitOrder[:])
		binary.LittleEndian.PutUint64(ixData[8:16], 99)
		binary.LittleEndian.PutUint64(ixData[16:24], makingAmt)
		binary.LittleEndian.PutUint64(ixData[24:32], takingAmt)
	}
	msg := make([]byte, 0, 200)
	msg = append(msg, 1, 0, 3, 4)
	msg = append(msg, ownerPK[:]...)
	msg = append(msg, inKey...)
	msg = append(msg, outKey...)
	msg = append(msg, trigKey...)
	msg = append(msg, bh[:]...)
	msg = append(msg, 1) // 1 ix
	msg = append(msg, 3, 3, 0, 1, 2, byte(len(ixData)))
	msg = append(msg, ixData...)
	pkt := append([]byte{1}, make([]byte, 64)...)
	pkt = append(pkt, msg...)
	return base64.StdEncoding.EncodeToString(pkt)
}

func TestPRS1AOutOfProcessSignerStepUpCSRFEVMTriggerAndCustomCluster(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()

	// Start real out-of-process fased-signer SocketServer (app.sock + owner.sock) with RequireOwnerAuth=true.
	signerSvc, err := custody.NewService(custody.Config{
		DataDir:          filepath.Join(dir, "signer"),
		FixtureMode:      true,
		FastKDF:          true,
		RequireOwnerAuth: true,
		RPCTransport:     custodyNetworkFixture(),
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
	const ownerPass = "PRS1A-E2E-OwnerPass!2026"
	if code, body := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": ownerPass}); code != 200 {
		t.Fatalf("POST /api/v1/auth/password: %d %s", code, body)
	}

	// 1. Predictions POST/PUT routes MUST enforce CSRF (missing X-Fased-CSRF header -> 403).
	rawReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/redeem", strings.NewReader(`{"walletId":"x","conditionId":"0x11"}`))
	rawReq.Header.Set("Authorization", "Bearer "+token)
	rawReq.Header.Set("Content-Type", "application/json")
	rawResp, err := http.DefaultClient.Do(rawReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawResp.Body.Close()
	if rawResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF rejection on /api/v1/predictions/polymarket/redeem without CSRF header, got %d", rawResp.StatusCode)
	}

	// 2. Empty walletId on Polymarket redeem/approve/l2-derive MUST fail closed with 400 before step-up.
	for _, path := range []string{
		"/api/v1/predictions/polymarket/redeem",
		"/api/v1/predictions/polymarket/approve",
		"/api/v1/predictions/polymarket/l2-derive",
	} {
		code, body := doPR5G1Req(t, http.MethodPost, ts.URL+path, ts.URL, token, csrf, "", map[string]any{"network": "polygon"})
		if code != http.StatusBadRequest {
			t.Fatalf("expected 400 on %s with empty walletId, got %d %s", path, code, body)
		}
	}

	// 3. Mainnet toggle requires "custody-mainnet-toggle" step-up (403 without step-up, 200 with step-up).
	code, body := doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/security/mainnet-live", ts.URL, token, csrf, "", map[string]any{"enabled": true})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 on mainnet-live toggle without step-up, got %d %s", code, body)
	}
	toggleSU := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "custody-mainnet-toggle", "*", "")
	code, body = doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/security/mainnet-live", ts.URL, token, csrf, toggleSU, map[string]any{"enabled": true})
	if code != http.StatusOK {
		t.Fatalf("expected 200 on mainnet-live toggle with step-up, got %d %s", code, body)
	}

	// 4. Default Solana RPC ("rpc"/"default") AND Default EVM RPC ("default-rpc"/"*") both require step-up!
	code, body = doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/wallets/rpc/default", ts.URL, token, csrf, "", map[string]any{"primaryRpcUrl": custody.OfficialDevnetRPC})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 on PUT /api/v1/wallets/rpc/default without step-up, got %d %s", code, body)
	}
	rpcSU := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "rpc", "default", "")
	code, body = doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/wallets/rpc/default", ts.URL, token, csrf, rpcSU, map[string]any{"primaryRpcUrl": custody.OfficialDevnetRPC})
	if code != http.StatusOK {
		t.Fatalf("expected 200 on PUT /api/v1/wallets/rpc/default with step-up, got %d %s", code, body)
	}
	code, body = doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/evm/rpc/default", ts.URL, token, csrf, "", map[string]any{"primaryUrl": "https://mainnet.base.org"})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 on PUT /api/v1/evm/rpc/default without step-up, got %d %s", code, body)
	}
	evmRPCSU := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "default-rpc", "*", "")
	code, body = doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/evm/rpc/default", ts.URL, token, csrf, evmRPCSU, map[string]any{"primaryUrl": "https://mainnet.base.org"})
	if code != http.StatusOK {
		t.Fatalf("expected 200 on PUT /api/v1/evm/rpc/default with step-up, got %d %s", code, body)
	}

	// 5. On-chain Jupiter Trigger V1 create & cancel over HTTP MUST enforce txDigest-bound "trigger-order" step-up!
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	solW, err := cs.CreateNativeWallet(ctx, "Trigger Bound Trader", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	pol := solW.Policy
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked", "jupiter.swap", "jupiter.triggerV1"}
	pol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, custody.SolanaJupiterV6Program}
	pol.AllowAnySwapToken = true
	pol.MaxDailyUSD = 5000
	pol.SOLCap.MaxPerTxRaw = 2_000_000_000
	pol.SOLCap.MaxDailyRaw = 5_000_000_000
	polHash := pol
	polHash.Role = solW.Role
	polHash.Version = solW.Policy.Version + 1
	pProof, _, err := signerSvc.AuthorizeOwnerActionBound(ctx, ownerPass, "policy", solW.ID, custody.ComputePolicyHash(polHash))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.UpdatePolicy(custody.WithOwnerProof(ctx, pProof), solW.ID, pol, true, solW.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	createTxB64 := buildValidAnchorTriggerOrderB64(t, solW.PublicKey, onchain.USDC, onchain.SOL, 100_000_000, 1_000_000_000, false)
	cancelTxB64 := buildValidAnchorTriggerOrderB64(t, solW.PublicKey, onchain.USDC, onchain.SOL, 0, 0, true)
	s.marketDataTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(r.URL.String(), "/trigger/v1/createOrder"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"order":"JupOrderPub1111111111111111111111111111111","transaction":"` + createTxB64 + `"}`)),
			}, nil
		case strings.Contains(r.URL.String(), "/trigger/v1/cancelOrder"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"transaction":"` + cancelTxB64 + `"}`)),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{}`)),
			}, nil
		}
	})

	createPayload := map[string]any{
		"walletId":       solW.ID,
		"engine":         trade.TriggerEngineOnchainJupV1,
		"kind":           trade.TriggerKindLimit,
		"inputMint":      onchain.USDC,
		"outputMint":     onchain.SOL,
		"inputDecimals":  6,
		"outputDecimals": 9,
		"amountHuman":    "100",
		"targetPriceUsd": 100.0,
	}
	// Unbound trigger-order step-up MUST be rejected with 403 + bindingDigest!
	unboundTrigSU := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "trigger-order", solW.ID, "")
	code, chalBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/trade/solana/triggers", ts.URL, token, csrf, unboundTrigSU, createPayload)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 bindingDigest challenge on unbound trigger-order, got %d %s", code, chalBody)
	}
	var trigChal struct {
		Action        string `json:"action"`
		WalletID      string `json:"walletId"`
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(chalBody, &trigChal); err != nil || trigChal.Action != "trigger-order" || trigChal.WalletID != solW.ID || trigChal.BindingDigest == "" {
		t.Fatalf("expected trigger-order bindingDigest challenge, got %s", chalBody)
	}
	boundTrigSU := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, trigChal.Action, trigChal.WalletID, trigChal.BindingDigest)
	code, createRespBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/trade/solana/triggers", ts.URL, token, csrf, boundTrigSU, createPayload)
	if code != http.StatusOK {
		t.Fatalf("expected 200 on bound Jupiter Trigger V1 create, got %d %s", code, createRespBody)
	}
	var createdTr trade.SolanaTrigger
	if err := json.Unmarshal(createRespBody, &createdTr); err != nil || createdTr.ID == "" || createdTr.OnchainOrderPubkey == "" {
		t.Fatalf("unexpected created trigger: %s", createRespBody)
	}

	// An acknowledged broadcast alone cannot authorize cancellation. Supply
	// matching synthetic order readback through the normal reconciliation path.
	if createdTr.PendingAction != "create" {
		t.Fatal("expected a pending create before signature confirmation")
	}
	{
		path := ts.URL + "/api/v1/trade/solana/triggers/" + createdTr.ID + "/cancel"
		if code, _ := doPR5G1Req(t, http.MethodPost, path, ts.URL, token, csrf, "", nil); code != http.StatusConflict {
			t.Fatalf("unconfirmed create accepted cancel: %d", code)
		}
		entries, err := signerSvc.ReconcileWalletPending(ctx, solW.ID)
		if err != nil || len(entries) != 1 || entries[0].State != custody.LedgerConfirmed || entries[0].TxSignature != createdTr.LastTxSignature {
			t.Fatalf("expected one matching confirmed signer receipt: %d, %v", len(entries), err)
		}
		tsvc, err := s.tradeService()
		if err != nil {
			t.Fatal(err)
		}
		n, err := tsvc.ReconcileOnchainSolanaTriggers(ctx, func(_ context.Context, tr trade.SolanaTrigger) (string, string, string, error) {
			if tr.ID != createdTr.ID || tr.WalletID != solW.ID || tr.OnchainOrderPubkey != "JupOrderPub1111111111111111111111111111111" || tr.LastTxSignature == "" {
				return "", "", "", errors.New("unexpected synthetic escrow receipt")
			}
			return trade.TriggerStatusActive, tr.LastTxSignature, "", nil
		})
		if err != nil || n != 1 {
			t.Fatalf("order readback: %d %v", n, err)
		}
	}
	// Cancel also requires txDigest-bound "trigger-order" step-up.
	code, cancelChalBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/trade/solana/triggers/"+createdTr.ID+"/cancel", ts.URL, token, csrf, "", nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 step-up challenge on Trigger V1 cancel, got %d %s", code, cancelChalBody)
	}
	var cancelChal struct {
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(cancelChalBody, &cancelChal); err != nil || cancelChal.BindingDigest == "" {
		t.Fatalf("expected bindingDigest on Trigger V1 cancel challenge, got %s", cancelChalBody)
	}
	cancelSU := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "trigger-order", solW.ID, cancelChal.BindingDigest)
	code, cancelResp := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/trade/solana/triggers/"+createdTr.ID+"/cancel", ts.URL, token, csrf, cancelSU, nil)
	if code != http.StatusOK {
		t.Fatalf("expected 200 on bound Trigger V1 cancel, got %d %s", code, cancelResp)
	}

	// 6. Core checkMainnetCustodyAllowed blocks "custom" genesis wallets when mainnet custody is locked.
	lockedStore := fixtureStore(t)
	lockedStore.providerFixture = false
	lockedStore.forbidLiveCustody = true
	customBackend := &mockCustomClusterBackend{
		w: custody.WalletPublic{
			ID:      "custom-wallet",
			Custody: custody.CustodyNativeSigner,
			RPC:     custody.WalletRPCStatus{Cluster: "custom"},
		},
	}
	if err := lockedStore.funds.CheckMainnetCustodyAllowed(ctx, customBackend, "custom-wallet"); !errors.Is(err, custody.ErrPolicyDenied) {
		t.Fatalf("expected custom cluster wallet blocked by checkMainnetCustodyAllowed, got %v", err)
	}
}

type mockCustomClusterBackend struct {
	custody.Backend
	w custody.WalletPublic
}

func (m *mockCustomClusterBackend) GetWallet(_ context.Context, _ string) (custody.WalletPublic, error) {
	return m.w, nil
}
