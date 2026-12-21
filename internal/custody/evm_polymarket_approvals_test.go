package custody

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestPolymarketApprovalCalldataEncoding(t *testing.T) {
	maxU256 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	cd, err := EncodeERC20Approve(polymarketPolygonCTFExchange, maxU256)
	if err != nil {
		t.Fatalf("EncodeERC20Approve: %v", err)
	}
	if len(cd) != 68 {
		t.Fatalf("expected 68 bytes, got %d", len(cd))
	}
	if got := hex.EncodeToString(cd[:4]); got != "095ea7b3" {
		t.Fatalf("unexpected ERC20 approve selector: %s", got)
	}
	wantSpender := strings.ToLower(strings.TrimPrefix(polymarketPolygonCTFExchange, "0x"))
	if got := hex.EncodeToString(cd[16:36]); got != wantSpender {
		t.Fatalf("spender mismatch: got %s want %s", got, wantSpender)
	}
	if got := hex.EncodeToString(cd[36:68]); got != strings.Repeat("ff", 32) {
		t.Fatalf("maxUint256 amount mismatch: %s", got)
	}

	// Reject negative & overflow amounts.
	if _, err := EncodeERC20Approve(polymarketPolygonCTFExchange, big.NewInt(-1)); err == nil {
		t.Fatal("expected error for negative approval amount")
	}
	overflow := new(big.Int).Lsh(big.NewInt(1), 256)
	if _, err := EncodeERC20Approve(polymarketPolygonCTFExchange, overflow); err == nil {
		t.Fatal("expected error for uint256 overflow")
	}

	cd1155, err := EncodeERC1155SetApprovalForAll(polymarketPolygonNegRiskExch, true)
	if err != nil {
		t.Fatalf("EncodeERC1155SetApprovalForAll: %v", err)
	}
	if len(cd1155) != 68 {
		t.Fatalf("expected 68 bytes, got %d", len(cd1155))
	}
	if got := hex.EncodeToString(cd1155[:4]); got != "a22cb465" {
		t.Fatalf("unexpected setApprovalForAll selector: %s", got)
	}
	if cd1155[67] != 1 {
		t.Fatalf("expected bool=true (1), got %d", cd1155[67])
	}
	cdRevoke, err := EncodeERC1155SetApprovalForAll(polymarketPolygonNegRiskExch, false)
	if err != nil || cdRevoke[67] != 0 {
		t.Fatalf("expected bool=false (0), got err=%v byte=%d", err, cdRevoke[67])
	}
}

func mockPolygonApprovalRPC(t *testing.T, balWei **big.Int, approvedSpenders map[string]bool) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var broadcasted []string
	var startNonce uint64 = 7

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			JSONRPC string            `json:"jsonrpc"`
			ID      any               `json:"id"`
			Method  string            `json:"method"`
			Params  []json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var result any
		switch req.Method {
		case "eth_chainId":
			result = "0x89" // 137 Polygon Mainnet
		case "eth_getBalance":
			mu.Lock()
			b := *balWei
			mu.Unlock()
			if b == nil {
				b = big.NewInt(0)
			}
			result = "0x" + b.Text(16)
		case "eth_getTransactionCount":
			result = "0x" + big.NewInt(int64(startNonce)).Text(16)
		case "eth_maxPriorityFeePerGas":
			result = "0x3b9aca00" // 1 gwei (code must bump to 30 gwei Polygon floor)
		case "eth_getBlockByNumber":
			result = map[string]string{"baseFeePerGas": "0x5f5e100"} // 0.1 gwei
		case "eth_estimateGas":
			result = "0xea60" // 60,000 gas
		case "eth_call":
			var callObj struct {
				To   string `json:"to"`
				Data string `json:"data"`
			}
			_ = json.Unmarshal(req.Params[0], &callObj)
			dataHex := strings.ToLower(strings.TrimPrefix(callObj.Data, "0x"))
			isApproved := false
			if len(dataHex) == 136 {
				spender := "0x" + dataHex[96:136]
				key := strings.ToLower(callObj.To) + ":" + spender
				mu.Lock()
				isApproved = approvedSpenders[key]
				mu.Unlock()
			}
			if isApproved {
				if strings.HasPrefix(dataHex, "dd62ed3e") {
					// MaxUint256 allowance
					result = "0x" + strings.Repeat("ff", 32)
				} else {
					// bool true
					result = "0x" + strings.Repeat("00", 31) + "01"
				}
			} else {
				result = "0x" + strings.Repeat("00", 32)
			}
		case "eth_sendRawTransaction":
			var rawHex string
			_ = json.Unmarshal(req.Params[0], &rawHex)
			rawBytes, _ := hex.DecodeString(strings.TrimPrefix(rawHex, "0x"))
			txHash := venuecrypto.Keccak256(rawBytes)
			mu.Lock()
			broadcasted = append(broadcasted, rawHex)
			mu.Unlock()
			result = "0x" + hex.EncodeToString(txHash[:])
		case "eth_getTransactionReceipt":
			var hash string
			_ = json.Unmarshal(req.Params[0], &hash)
			if approvedSpenders["wrong_receipt"] {
				hash = "0x" + strings.Repeat("e", 64)
			}
			result = map[string]string{"status": "0x1", "transactionHash": hash}
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32601, "message": "method not found"},
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  result,
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &broadcasted
}

func TestApprovePolymarketContractsPolygonEndToEnd(t *testing.T) {
	ctx := context.Background()
	bal := big.NewInt(100_000_000_000_000) // 0.0001 POL (insufficient)
	approved := map[string]bool{
		strings.ToLower(polymarketPolygonUSDCE) + ":" + strings.ToLower(polymarketPolygonCTFExchange): true,
		strings.ToLower(polymarketPolygonCTF) + ":" + strings.ToLower(polymarketPolygonCTFExchange):   true,
	}
	rpcSrv, broadcasted := mockPolygonApprovalRPC(t, &bal, approved)

	svc, err := NewService(Config{
		DataDir:             t.TempDir(),
		FastKDF:             true,
		AllowLoopbackRPC:    true,
		AllowMainnetCustody: false, // verify fail-closed first
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if err := svc.ConfigureOwnerAuth(ctx, "PolyApprovePass!2026"); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}
	if _, err := svc.SetDefaultEVMRPC(ctx, rpcSrv.URL, "", "owner"); err != nil {
		t.Fatalf("SetDefaultEVMRPC: %v", err)
	}
	trader, err := svc.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{
		Name: "Poly Trader",
		Role: EVMRoleTrading,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet trading: %v", err)
	}
	vaultW, err := svc.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{
		Name: "Poly Vault",
		Role: EVMRoleVault,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet vault: %v", err)
	}

	// 1. Mainnet custody disabled => fails closed with ErrPolicyDenied.
	if _, err := svc.ApprovePolymarketContracts(ctx, trader.ID, PolymarketApprovalRequest{Network: "polygon"}, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied when Mainnet custody disabled, got %v", err)
	}

	// 2. DryRun works even before enabling Mainnet and skips the 2 already-approved pairs.
	dryRes, err := svc.ApprovePolymarketContracts(ctx, trader.ID, PolymarketApprovalRequest{Network: "polygon", DryRun: true}, "owner")
	if err != nil {
		t.Fatalf("DryRun ApprovePolymarketContracts: %v", err)
	}
	if dryRes.Skipped != 2 || dryRes.Submitted != 0 || len(dryRes.Results) != 6 {
		t.Fatalf("unexpected dryRun result: %+v", dryRes)
	}

	// Enable Mainnet live trading.
	if _, err := svc.SetMainnetLiveEnabled(ctx, true, "owner"); err != nil {
		t.Fatalf("SetMainnetLiveEnabled: %v", err)
	}

	// 3. Vault wallet must be denied with ErrRoleDenied.
	if _, err := svc.ApprovePolymarketContracts(ctx, vaultW.ID, PolymarketApprovalRequest{Network: "polygon"}, "owner"); !errors.Is(err, ErrRoleDenied) {
		t.Fatalf("expected ErrRoleDenied for vault wallet, got %v", err)
	}

	// 4. Insufficient POL balance must fail closed BEFORE broadcasting any tx.
	if _, err := svc.ApprovePolymarketContracts(ctx, trader.ID, PolymarketApprovalRequest{Network: "polygon"}, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied for low POL gas, got %v", err)
	}
	if len(*broadcasted) != 0 {
		t.Fatalf("expected 0 broadcasted txs on insufficient POL, got %d", len(*broadcasted))
	}

	// 5. Fund 5 POL and execute real approvals -> 2 skipped, 4 submitted & confirmed.
	bal = new(big.Int).Mul(big.NewInt(5), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	res, err := svc.ApprovePolymarketContracts(ctx, trader.ID, PolymarketApprovalRequest{Network: "polygon"}, "owner")
	if err != nil {
		t.Fatalf("ApprovePolymarketContracts live: %v", err)
	}
	if res.ChainID != 137 || res.Network != "polygon" || res.Skipped != 2 || res.Submitted != 4 || len(res.Results) != 6 {
		t.Fatalf("unexpected live approval result: %+v", res)
	}
	if len(*broadcasted) != 4 {
		t.Fatalf("expected 4 broadcasted txs, got %d", len(*broadcasted))
	}
	for i, rawHex := range *broadcasted {
		if !strings.HasPrefix(rawHex, "0x02") {
			t.Fatalf("tx %d is not EIP-1559 Type-2: %s", i, rawHex[:10])
		}
	}
	confirmedCount := 0
	for _, r := range res.Results {
		if r.State == "confirmed" {
			confirmedCount++
		}
	}
	if confirmedCount != 4 {
		t.Fatalf("expected 4 confirmed results, got %d (%+v)", confirmedCount, res.Results)
	}

	// Verify evm_ledger recorded all 4 polymarket_approval entries.
	ledger, err := svc.ListEVMLedger(ctx, trader.ID, 20)
	if err != nil {
		t.Fatalf("ListEVMLedger: %v", err)
	}
	if len(ledger) != 4 {
		t.Fatalf("expected 4 evm_ledger entries, got %d", len(ledger))
	}
	for _, e := range ledger {
		if e.Kind != "polymarket_approval" || e.ChainID != 137 || e.State != "confirmed" {
			t.Fatalf("unexpected ledger entry: %+v", e)
		}
	}

	// 6. Mark remaining 4 approved and re-run -> 6 skipped, 0 broadcast.
	for _, spec := range []struct{ c, s string }{
		{polymarketPolygonUSDCE, polymarketPolygonNegRiskExch},
		{polymarketPolygonUSDCE, polymarketPolygonNegRiskAdapter},
		{polymarketPolygonCTF, polymarketPolygonNegRiskExch},
		{polymarketPolygonCTF, polymarketPolygonNegRiskAdapter},
	} {
		approved[strings.ToLower(spec.c)+":"+strings.ToLower(spec.s)] = true
	}
	res2, err := svc.ApprovePolymarketContracts(ctx, trader.ID, PolymarketApprovalRequest{Network: "polygon"}, "owner")
	if err != nil {
		t.Fatalf("ApprovePolymarketContracts idempotent: %v", err)
	}
	if res2.Skipped != 6 || res2.Submitted != 0 || len(*broadcasted) != 4 {
		t.Fatalf("expected 6 skipped & 0 new broadcasts, got %+v (total=%d)", res2, len(*broadcasted))
	}
}

func TestPolymarketRedeemEncodingAndEndToEnd(t *testing.T) {
	const condID = "0x1111111111111111111111111111111111111111111111111111111111111111"

	ctfData, err := EncodeCTFRedeemPositions(polymarketPolygonUSDCE, condID)
	if err != nil {
		t.Fatalf("EncodeCTFRedeemPositions: %v", err)
	}
	if len(ctfData) != 228 || hex.EncodeToString(ctfData[:4]) != "01b7037c" {
		t.Fatalf("unexpected CTF redeem calldata len=%d sel=%s", len(ctfData), hex.EncodeToString(ctfData[:4]))
	}
	if ctfData[131] != 0x80 || ctfData[163] != 2 || ctfData[195] != 1 || ctfData[227] != 2 {
		t.Fatalf("unexpected CTF indexSets encoding")
	}

	negData, err := EncodeNegRiskRedeemPositions(condID, big.NewInt(50_000_000), big.NewInt(0))
	if err != nil {
		t.Fatalf("EncodeNegRiskRedeemPositions: %v", err)
	}
	if len(negData) != 164 || hex.EncodeToString(negData[:4]) != "dbeccb23" {
		t.Fatalf("unexpected NegRisk redeem calldata len=%d sel=%s", len(negData), hex.EncodeToString(negData[:4]))
	}
	if _, err := EncodeNegRiskRedeemPositions(condID, big.NewInt(0), big.NewInt(0)); err == nil {
		t.Fatal("expected zero amounts to fail closed for NegRisk redeem")
	}

	ctx := context.Background()
	bal := new(big.Int).Mul(big.NewInt(2), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	rpcSrv, broadcasted := mockPolygonApprovalRPC(t, &bal, map[string]bool{})

	svc, err := NewService(Config{
		DataDir:             t.TempDir(),
		FastKDF:             true,
		AllowLoopbackRPC:    true,
		AllowMainnetCustody: false,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if err := svc.ConfigureOwnerAuth(ctx, "PolyRedeemPass!2026"); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}
	if _, err := svc.SetDefaultEVMRPC(ctx, rpcSrv.URL, "", "owner"); err != nil {
		t.Fatalf("SetDefaultEVMRPC: %v", err)
	}
	trader, err := svc.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{
		Name: "Poly Redeemer",
		Role: EVMRoleTrading,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet: %v", err)
	}

	// Mainnet disabled fails closed.
	if _, err := svc.RedeemPolymarketPosition(ctx, trader.ID, PolymarketRedeemRequest{
		Network:     "polygon",
		ConditionID: condID,
	}, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied when Mainnet disabled, got %v", err)
	}
	if _, err := svc.SetMainnetLiveEnabled(ctx, true, "owner"); err != nil {
		t.Fatalf("SetMainnetLiveEnabled: %v", err)
	}

	// Standard CTF redeem succeeds and logs polymarket_redeem in evm_ledger.
	res, err := svc.RedeemPolymarketPosition(ctx, trader.ID, PolymarketRedeemRequest{
		Network:     "polygon",
		ConditionID: condID,
	}, "owner")
	if err != nil {
		t.Fatalf("RedeemPolymarketPosition CTF: %v", err)
	}
	if res.State != "confirmed" || res.Contract != polymarketPolygonCTF || len(*broadcasted) != 1 {
		t.Fatalf("unexpected CTF redeem result: %+v broadcasts=%d", res, len(*broadcasted))
	}

	// NegRisk redeem targets pinned NegRiskAdapter.
	resNeg, err := svc.RedeemPolymarketPosition(ctx, trader.ID, PolymarketRedeemRequest{
		Network:        "polygon",
		ConditionID:    condID,
		NegRisk:        true,
		YesAmountAtoms: "80000000",
	}, "owner")
	if err != nil {
		t.Fatalf("RedeemPolymarketPosition NegRisk: %v", err)
	}
	if resNeg.State != "confirmed" || resNeg.Contract != polymarketPolygonNegRiskAdapter || len(*broadcasted) != 2 {
		t.Fatalf("unexpected NegRisk redeem result: %+v broadcasts=%d", resNeg, len(*broadcasted))
	}
	ledger, err := svc.ListEVMLedger(ctx, trader.ID, 10)
	if err != nil || len(ledger) != 2 || ledger[0].Kind != "polymarket_redeem" {
		t.Fatalf("expected 2 polymarket_redeem ledger entries, got %+v err=%v", ledger, err)
	}
}

func TestPolymarketReceiptIdentityRestart(t *testing.T) {
	ctx := t.Context()
	bal := big.NewInt(2000000000000000000)
	rpc, sent := mockPolygonApprovalRPC(t, &bal, map[string]bool{"wrong_receipt": true})
	cfg := Config{DataDir: t.TempDir(), FastKDF: true, AllowLoopbackRPC: true, AllowMainnetCustody: true}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.SetDefaultEVMRPC(ctx, rpc.URL, "", "owner"); err != nil {
		t.Fatal(err)
	}
	w, err := s.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "Test", Role: EVMRoleTrading})
	if err != nil {
		t.Fatal(err)
	}
	req := PolymarketRedeemRequest{Network: "polygon", ConditionID: "0x" + strings.Repeat("1", 64)}
	result, err := s.RedeemPolymarketPosition(ctx, w.ID, req, "owner")
	if len(*sent) != 1 {
		t.Fatalf("expected initial dispatch, got %d %v", len(*sent), err)
	}
	if result.State == "confirmed" || result.State == "failed" {
		t.Errorf("unrelated receipt treated as terminal: %s", result.State)
	}
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.RedeemPolymarketPosition(ctx, w.ID, req, "owner"); err == nil || len(*sent) != 1 {
		t.Errorf("unresolved redemption repeated: %d %v", len(*sent), err)
	}
	rows, err := s.ListEVMLedger(ctx, w.ID, 10)
	if err != nil || len(rows) != 1 || rows[0].TxHash != result.TxHash || rows[0].State != "broadcast" {
		t.Errorf("missing durable pending receipt: %+v %v", rows, err)
	}
}
