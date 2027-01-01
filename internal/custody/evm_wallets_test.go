package custody

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func mockEVMJSONRPCServer(t *testing.T, initialBalances map[string]*big.Int) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	broadcasted := make([]string, 0)
	var nonce uint64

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
			result = "0xa4b1" // 42161 Arbitrum One
		case "eth_getBalance":
			var addr string
			_ = json.Unmarshal(req.Params[0], &addr)
			mu.Lock()
			bal := initialBalances[strings.ToLower(addr)]
			mu.Unlock()
			if bal == nil {
				bal = big.NewInt(0)
			}
			result = "0x" + bal.Text(16)
		case "eth_getTransactionCount":
			var addr string
			_ = json.Unmarshal(req.Params[0], &addr)
			mu.Lock()
			n := nonce
			mu.Unlock()
			result = "0x" + big.NewInt(int64(n)).Text(16)
		case "eth_maxPriorityFeePerGas":
			result = "0x3b9aca00" // 1 gwei
		case "eth_getBlockByNumber":
			result = map[string]string{"baseFeePerGas": "0x77359400"} // 2 gwei
		case "eth_call":
			// 100e18 mock ERC-20 balance
			amt := new(big.Int).Mul(big.NewInt(100), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
			var word [32]byte
			b := amt.Bytes()
			copy(word[32-len(b):], b)
			result = "0x" + hex.EncodeToString(word[:])
		case "eth_sendRawTransaction":
			var rawHex string
			_ = json.Unmarshal(req.Params[0], &rawHex)
			rawBytes, _ := hex.DecodeString(strings.TrimPrefix(rawHex, "0x"))
			txHash := venuecrypto.Keccak256(rawBytes)
			mu.Lock()
			broadcasted = append(broadcasted, rawHex)
			nonce++
			mu.Unlock()
			result = "0x" + hex.EncodeToString(txHash[:])
		case "eth_getTransactionReceipt":
			var hash string
			_ = json.Unmarshal(req.Params[0], &hash)
			result = map[string]string{"transactionHash": hash, "status": "0x1"}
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

func TestEVMType2TxSigningAndERC20ABI(t *testing.T) {
	priv, err := hex.DecodeString("4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318")
	if err != nil {
		t.Fatal(err)
	}
	toBytes, _, err := DecodeEVMAddressBytes("0x000000000000000000000000000000000000dead")
	if err != nil {
		t.Fatal(err)
	}
	rawTx, txHash, err := SignEVMType2Tx(priv, EVMType2Tx{
		ChainID:              1,
		Nonce:                7,
		MaxPriorityFeePerGas: big.NewInt(1_000_000_000),
		MaxFeePerGas:         big.NewInt(5_000_000_000),
		GasLimit:             21_000,
		To:                   toBytes,
		Value:                big.NewInt(250_000_000_000_000_000),
	})
	if err != nil {
		t.Fatalf("SignEVMType2Tx: %v", err)
	}
	if len(rawTx) < 60 || rawTx[0] != 0x02 {
		t.Fatalf("expected EIP-1559 0x02 tx envelope, got len=%d prefix=%x", len(rawTx), rawTx[:1])
	}
	if !strings.HasPrefix(txHash, "0x") || len(txHash) != 66 {
		t.Fatalf("unexpected txHash: %s", txHash)
	}

	calldata, err := EncodeERC20Transfer("0x000000000000000000000000000000000000dEaD", big.NewInt(1_000_000))
	if err != nil {
		t.Fatalf("EncodeERC20Transfer: %v", err)
	}
	if len(calldata) != 68 || hex.EncodeToString(calldata[:4]) != "a9059cbb" {
		t.Fatalf("unexpected ERC-20 transfer selector/len: %x len=%d", calldata[:4], len(calldata))
	}
}

func TestEVMWalletsCustodyLifecycleCapsAndSocket(t *testing.T) {
	ctx := context.Background()
	balances := make(map[string]*big.Int)
	rpcSrv, broadcasted := mockEVMJSONRPCServer(t, balances)

	dir := t.TempDir()
	svc, err := NewService(Config{
		DataDir:             dir,
		FastKDF:             true,
		AllowLoopbackRPC:    true,
		AllowMainnetCustody: true,
	})
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if err := svc.ConfigureOwnerAuth(ctx, "OwnerPass123456!"); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}

	// 1. Configure default EVM RPC
	defRPC, err := svc.SetDefaultEVMRPC(ctx, rpcSrv.URL, "", "owner")
	if err != nil {
		t.Fatalf("SetDefaultEVMRPC: %v", err)
	}
	if !defRPC.Configured || defRPC.ChainID != 42161 || defRPC.NetworkName != "Arbitrum One" {
		t.Fatalf("unexpected default EVM RPC: %+v", defRPC)
	}

	// 2. Create Trading + Vault + Watch wallets
	trader, err := svc.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{
		Name: "Alpha Arb",
		Role: EVMRoleTrading,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet trading: %v", err)
	}
	if trader.Handle != "@wallet:alpha-arb" || !strings.HasPrefix(trader.Address, "0x") {
		t.Fatalf("unexpected trader wallet: %+v", trader)
	}

	vaultW, err := svc.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{
		Name: "Cold EVM",
		Role: EVMRoleVault,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet vault: %v", err)
	}
	if vaultW.Policy.ApprovalMode != ApprovalManualReview || vaultW.Policy.AllowAgents {
		t.Fatalf("expected vault manual-only policy, got %+v", vaultW.Policy)
	}

	watchW, err := svc.AttachWatchEVMWallet(ctx, EVMAttachWatchRequest{
		Name:    "Whale",
		Address: "0x000000000000000000000000000000000000dEaD",
	})
	if err != nil {
		t.Fatalf("AttachWatchEVMWallet: %v", err)
	}

	// Fund trader on mock chain: 2 ETH
	twoETH, _ := ParseDecimalToBaseUnits("2", 18)
	balances[strings.ToLower(trader.Address)] = twoETH

	bal, err := svc.FetchEVMBalance(ctx, trader.ID, []string{"0x0000000000000000000000000000000000001234"})
	if err != nil {
		t.Fatalf("FetchEVMBalance: %v", err)
	}
	if bal.BalanceETH != "2" || len(bal.Tokens) != 1 || bal.Tokens[0].UI != "100" {
		t.Fatalf("unexpected balance result: %+v", bal)
	}

	// 3. Enforce per-tx cap (default 0.1 ETH)
	if _, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		To:        vaultW.Handle,
		AmountEth: "0.25",
	}, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied above maxPerTx, got %v", err)
	}

	// Watch wallet cannot sign
	if _, err := svc.SendEVMTransfer(ctx, watchW.ID, EVMSendRequest{
		To:        vaultW.Handle,
		AmountEth: "0.01",
	}, "owner"); !errors.Is(err, ErrRoleDenied) {
		t.Fatalf("expected ErrRoleDenied on watch wallet, got %v", err)
	}

	// 4. Send within limits to @wallet:cold-evm handle
	entry, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		To:        vaultW.Handle,
		AmountEth: "0.05",
	}, "owner")
	if err != nil {
		t.Fatalf("SendEVMTransfer: %v", err)
	}
	if entry.State != "confirmed" || entry.ToAddress != vaultW.Address || len(*broadcasted) != 1 {
		t.Fatalf("unexpected broadcast entry: %+v broadcasted=%d", entry, len(*broadcasted))
	}

	// 5. EIP-712 signing: reject non-allowlisted domain and allow pinned HyperliquidSignTransaction.
	var zeroStruct [32]byte
	if _, badErr := svc.SignEVMTypedData(ctx, trader.ID, EVMSignTypedDataRequest{
		Domain: venuecrypto.EIP712Domain{
			Name:              "FasedTest",
			Version:           "1",
			ChainID:           big.NewInt(42161),
			VerifyingContract: vaultW.Address,
		},
		PrimaryType:   "Permit",
		StructHashHex: "0x" + hex.EncodeToString(zeroStruct[:]),
	}, "owner"); !errors.Is(badErr, ErrPolicyDenied) {
		t.Fatalf("expected non-allowlisted EIP-712 domain rejected with ErrPolicyDenied, got %v", badErr)
	}
	approved := EVMSignTypedDataRequest{
		Domain: venuecrypto.EIP712Domain{
			Name:              "HyperliquidSignTransaction",
			Version:           "1",
			ChainID:           big.NewInt(42161),
			VerifyingContract: "0x0000000000000000000000000000000000000000",
		},
		PrimaryType:   "HyperliquidTransaction:ApproveBuilderFee",
		StructHashHex: "0x" + hex.EncodeToString(zeroStruct[:]),
	}
	if _, err := svc.SignEVMTypedData(ctx, watchW.ID, approved, "owner"); !errors.Is(err, ErrRoleDenied) {
		t.Fatalf("watch-only signing: %v", err)
	}
	sigRes, err := svc.SignEVMTypedData(ctx, trader.ID, approved, "owner")
	if err != nil {
		t.Fatalf("SignEVMTypedData: %v", err)
	}
	if sigRes.Address != trader.Address || !strings.HasPrefix(sigRes.Hex, "0x") {
		t.Fatalf("unexpected EIP-712 sig: %+v", sigRes)
	}

	// 6. Transfers must stay on the selected wallet network.
	if _, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		ChainID:   999999,
		To:        vaultW.Handle,
		AmountEth: "0.01",
	}, "owner"); !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "wallet RPC") {
		t.Fatalf("expected unsupported chainId error, got %v", err)
	}
	// When mock RPC returns Arbitrum 42161 matching wallet RPC ChainID 42161, send succeeds:
	matchedEntry, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		ChainID:   42161,
		To:        vaultW.Handle,
		AmountEth: "0.01",
	}, "owner")
	if err != nil || matchedEntry.ChainID != 42161 {
		t.Fatalf("expected Arbitrum chainId 42161 send to succeed, err=%v entry=%+v", err, matchedEntry)
	}

	// 6. Encrypted recovery archive & restore + local owner socket raw key export gate
	archive, fp, err := svc.ExportEVMEncryptedRecovery(ctx, trader.ID, "BackupPassphrase!2026", "owner")
	if err != nil || fp == "" {
		t.Fatalf("ExportEVMEncryptedRecovery: %v fp=%s", err, fp)
	}

	// Remove original so unique address constraint allows restore test
	if deleted, dErr := svc.DeleteEVMWallet(ctx, trader.ID); dErr != nil || !deleted {
		t.Fatalf("DeleteEVMWallet: %v deleted=%v", dErr, deleted)
	}
	restored, err := svc.ImportEVMEncryptedRecovery(ctx, archive, "BackupPassphrase!2026", "Alpha Restored", EVMRoleTrading, "")
	if err != nil {
		t.Fatalf("ImportEVMEncryptedRecovery: %v", err)
	}
	if restored.Address != trader.Address {
		t.Fatalf("restored address mismatch: got %s want %s", restored.Address, trader.Address)
	}

	// Socket parity check: raw key export allowed only on owner.sock with owner proof
	appSrv, err := StartSocketServerAt(svc, filepath.Join(dir, "app.sock"), -1, 0o600)
	if err != nil {
		t.Fatalf("StartAppSocketServerAt: %v", err)
	}
	defer func() { _ = appSrv.Close(ctx) }()
	ownerSrv, err := StartOwnerSocketServerAt(svc, filepath.Join(dir, "owner.sock"), -1, 0o600)
	if err != nil {
		t.Fatalf("StartOwnerSocketServerAt: %v", err)
	}
	defer func() { _ = ownerSrv.Close(ctx) }()

	appCli, _ := NewSocketClient(appSrv.SocketPath())
	ownerCli, _ := NewSocketClient(ownerSrv.SocketPath())

	proof, _, err := ownerCli.AuthorizeOwnerAction(ctx, "OwnerPass123456!", "backup", restored.ID)
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction: %v", err)
	}
	if err := appCli.do(WithOwnerProof(ctx, proof), "POST", "/v1/owner/evm-export-raw-key", map[string]any{"walletId": restored.ID, "acknowledgeCustodyReduction": true}, nil); err == nil {
		t.Fatal("expected app.sock to deny EVM raw key export")
	}
	if err := ownerCli.do(WithOwnerProof(ctx, proof), "POST", "/v1/owner/evm-export-raw-key", map[string]any{"walletId": restored.ID, "acknowledgeCustodyReduction": true}, nil); err == nil {
		t.Fatal("raw EVM export exposed")
	}
}

func abiEncodeDynamicString(s string) string {
	b := []byte(s)
	paddedLen := ((len(b) + 31) / 32) * 32
	if paddedLen == 0 {
		paddedLen = 32
	}
	out := make([]byte, 64+paddedLen)
	out[31] = 32 // offset
	out[63] = byte(len(b))
	copy(out[64:], b)
	return "0x" + hex.EncodeToString(out)
}

func abiEncodeBytes32(s string) string {
	var word [32]byte
	copy(word[:], s)
	return "0x" + hex.EncodeToString(word[:])
}

func abiEncodeUint256(v *big.Int) string {
	var word [32]byte
	b := v.Bytes()
	copy(word[32-len(b):], b)
	return "0x" + hex.EncodeToString(word[:])
}

func TestEVMBalanceAutoDecodesERC20Metadata(t *testing.T) {
	ctx := context.Background()
	const (
		usdcAddr     = "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48"
		mkrAddr      = "0x9f8F72aA9304c8B593d555F12eF6589cC3A579A2"
		fallbackAddr = "0x0000000000000000000000000000000000007777"
	)
	var drift atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "eth_chainId":
			if drift.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x89"})
				return
			}

			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x1"})
		case "eth_getBalance":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0xde0b6b3a7640000"}) // 1 ETH
		case "eth_call":
			var callObj struct {
				To   string `json:"to"`
				Data string `json:"data"`
			}
			_ = json.Unmarshal(req.Params[0], &callObj)
			toLower := strings.ToLower(callObj.To)
			dataLower := strings.ToLower(callObj.Data)
			var res string
			switch {
			case strings.HasPrefix(dataLower, "0x70a08231"): // balanceOf
				if toLower == strings.ToLower(usdcAddr) {
					res = abiEncodeUint256(big.NewInt(125_500_000)) // 125.5 USDC
				} else if toLower == strings.ToLower(mkrAddr) {
					amt, _ := ParseDecimalToBaseUnits("3.25", 18)
					res = abiEncodeUint256(amt)
				} else {
					amt, _ := ParseDecimalToBaseUnits("2", 18)
					res = abiEncodeUint256(amt)
				}
			case dataLower == "0x313ce567": // decimals()
				if toLower == strings.ToLower(usdcAddr) {
					res = abiEncodeUint256(big.NewInt(6))
				} else if toLower == strings.ToLower(mkrAddr) {
					res = abiEncodeUint256(big.NewInt(18))
				} else {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"error":   map[string]any{"code": -32000, "message": "execution reverted"},
					})
					return
				}
			case dataLower == "0x95d89b41": // symbol()
				if toLower == strings.ToLower(usdcAddr) {
					res = abiEncodeDynamicString("USDC")
				} else if toLower == strings.ToLower(mkrAddr) {
					res = abiEncodeBytes32("MKR")
				} else {
					res = "0x"
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "not found"}})
		}
	}))
	defer srv.Close()

	svc, err := NewService(Config{
		DataDir:          t.TempDir(),
		FastKDF:          true,
		AllowLoopbackRPC: true,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if _, err := svc.SetDefaultEVMRPC(ctx, srv.URL, "", "owner"); err != nil {
		t.Fatalf("SetDefaultEVMRPC: %v", err)
	}
	w, err := svc.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "Meta Wallet", Role: EVMRoleTrading})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet: %v", err)
	}

	bal, err := svc.FetchEVMBalance(ctx, w.ID, []string{usdcAddr, mkrAddr, fallbackAddr})
	if err != nil {
		t.Fatalf("FetchEVMBalance: %v", err)
	}
	if len(bal.Tokens) != 3 {
		t.Fatalf("expected 3 tokens, got %d (%+v)", len(bal.Tokens), bal.Tokens)
	}
	if bal.Tokens[0].Symbol != "USDC" || bal.Tokens[0].Decimals != 6 || bal.Tokens[0].UI != "125.5" {
		t.Fatalf("USDC decode mismatch: %+v", bal.Tokens[0])
	}
	if bal.Tokens[1].Symbol != "MKR" || bal.Tokens[1].Decimals != 18 || bal.Tokens[1].UI != "3.25" {
		t.Fatalf("MKR bytes32 decode mismatch: %+v", bal.Tokens[1])
	}
	if bal.Tokens[2].Decimals != 18 || !strings.Contains(bal.Tokens[2].Symbol, "7777") || bal.Tokens[2].UI != "2" {
		t.Fatalf("fallback token mismatch: %+v", bal.Tokens[2])
	}
	drift.Store(true)
	if got, err := svc.FetchEVMBalance(ctx, w.ID, nil); !errors.Is(err, ErrPolicyDenied) || got.BalanceWei != "" {
		t.Fatalf("RPC changed chain after enrollment: chain=%d err=%v", got.ChainID, err)
	}

}

func TestEVMMainnetGateAndFailClosedZeroCaps(t *testing.T) {
	ctx := context.Background()
	balances := make(map[string]*big.Int)
	rpcSrv, _ := mockEVMJSONRPCServer(t, balances)

	// 1. Default daemon mode (AllowMainnetCustody=false, FixtureMode=false) MUST block Mainnet EVM signing & EIP-712.
	svcBlocked, err := NewService(Config{
		DataDir:          t.TempDir(),
		FastKDF:          true,
		AllowLoopbackRPC: true,
	})
	if err != nil {
		t.Fatalf("NewService blocked: %v", err)
	}
	defer func() { _ = svcBlocked.Close() }()
	_, _ = svcBlocked.SetDefaultEVMRPC(ctx, rpcSrv.URL, "", "owner")
	trBlocked, err := svcBlocked.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "Blocked Trader", Role: EVMRoleTrading})
	if err != nil {
		t.Fatal(err)
	}
	twoETH, _ := ParseDecimalToBaseUnits("2", 18)
	balances[strings.ToLower(trBlocked.Address)] = twoETH
	if _, sErr := svcBlocked.SendEVMTransfer(ctx, trBlocked.ID, EVMSendRequest{
		To:        "0x000000000000000000000000000000000000dEaD",
		AmountEth: "0.01",
	}, "owner"); !errors.Is(sErr, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied on Mainnet EVM send when AllowMainnetCustody=false, got %v", sErr)
	}
	var zeroStruct [32]byte
	if _, eErr := svcBlocked.SignEVMTypedData(ctx, trBlocked.ID, EVMSignTypedDataRequest{
		Domain:        venuecrypto.EIP712Domain{Name: "Test", Version: "1", ChainID: big.NewInt(42161)},
		StructHashHex: "0x" + hex.EncodeToString(zeroStruct[:]),
	}, "owner"); !errors.Is(eErr, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied on Mainnet EIP-712 when AllowMainnetCustody=false, got %v", eErr)
	}

	// 2. Vault default "0" caps MUST fail-closed deny both ETH and ERC-20 transfers.
	svcAllowed, err := NewService(Config{
		DataDir:             t.TempDir(),
		FastKDF:             true,
		AllowLoopbackRPC:    true,
		AllowMainnetCustody: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svcAllowed.Close() }()
	_, _ = svcAllowed.SetDefaultEVMRPC(ctx, rpcSrv.URL, "", "owner")
	vaultW, err := svcAllowed.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "Safe Vault", Role: EVMRoleVault})
	if err != nil {
		t.Fatal(err)
	}
	balances[strings.ToLower(vaultW.Address)] = twoETH
	if _, vErr := svcAllowed.SendEVMTransfer(ctx, vaultW.ID, EVMSendRequest{
		To:        "0x000000000000000000000000000000000000dEaD",
		AmountEth: "0.01",
	}, "owner"); !errors.Is(vErr, ErrPolicyDenied) {
		t.Fatalf("expected Vault 0 cap to fail-closed deny ETH send, got %v", vErr)
	}
	if _, ercErr := svcAllowed.SendEVMTransfer(ctx, vaultW.ID, EVMSendRequest{
		To:            "0x000000000000000000000000000000000000dEaD",
		TokenContract: "0x0000000000000000000000000000000000001234",
		Decimals:      18,
		AmountEth:     "1",
	}, "owner"); !errors.Is(ercErr, ErrPolicyDenied) {
		t.Fatalf("expected Vault 0 cap to fail-closed deny ERC-20 send, got %v", ercErr)
	}
}

func TestP4EVMChainID1337BlockedWithoutMainnetFlag(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		FastKDF: true,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	trader, err := svc.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "HL Check", Role: EVMRoleTrading})
	if err != nil {
		t.Fatal(err)
	}
	var zeroStruct [32]byte
	if _, err := svc.SignEVMTypedData(ctx, trader.ID, EVMSignTypedDataRequest{
		Domain:        venuecrypto.EIP712Domain{Name: "Exchange", Version: "1", ChainID: big.NewInt(1337)},
		StructHashHex: "0x" + hex.EncodeToString(zeroStruct[:]),
	}, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected EIP-712 chainId 1337 blocked when AllowMainnetCustody=false, got %v", err)
	}
}

func TestP4EVMERC20DecimalsOnChainAndFailClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	usdcAddr := "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48"
	revertDecAddr := "0x0000000000000000000000000000000000009999"
	failBalAddr := "0x0000000000000000000000000000000000008888"

	var broadcasts int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "eth_chainId":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x1"})
		case "eth_getTransactionCount":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x0"})
		case "eth_getBalance":
			twoETH, _ := ParseDecimalToBaseUnits("2", 18)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x" + twoETH.Text(16)})
		case "eth_maxPriorityFeePerGas":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x3b9aca00"})
		case "eth_getBlockByNumber":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"baseFeePerGas": "0x3b9aca00"}})
		case "eth_estimateGas":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0xea60"})
		case "eth_sendRawTransaction":
			mu.Lock()
			broadcasts++
			mu.Unlock()
			var raw string
			_ = json.Unmarshal(req.Params[0], &raw)
			data, _ := hex.DecodeString(strings.TrimPrefix(raw, "0x"))
			hash := venuecrypto.Keccak256(data)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x" + hex.EncodeToString(hash[:])})
		case "eth_getTransactionReceipt":
			var received string
			_ = json.Unmarshal(req.Params[0], &received)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]string{"status": "0x1", "transactionHash": received}})
		case "eth_call":
			var callObj struct {
				To   string `json:"to"`
				Data string `json:"data"`
			}
			_ = json.Unmarshal(req.Params[0], &callObj)
			toLower := strings.ToLower(callObj.To)
			dataLower := strings.ToLower(callObj.Data)
			switch {
			case dataLower == "0x313ce567":
				if toLower == strings.ToLower(usdcAddr) || toLower == strings.ToLower(failBalAddr) {
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": abiEncodeUint256(big.NewInt(6))})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "decimals reverted"}})
				return
			case strings.HasPrefix(dataLower, "0x70a08231"):
				if toLower == strings.ToLower(failBalAddr) {
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "balanceOf failed"}})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": abiEncodeUint256(big.NewInt(500_000_000))})
				return
			}
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "not found"}})
		}
	}))
	defer srv.Close()

	svc, err := NewService(Config{
		DataDir:             t.TempDir(),
		FastKDF:             true,
		AllowLoopbackRPC:    true,
		AllowMainnetCustody: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	_, _ = svc.SetDefaultEVMRPC(ctx, srv.URL, "", "owner")
	trader, err := svc.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "ERC20 Trader", Role: EVMRoleTrading})
	if err != nil {
		t.Fatal(err)
	}
	// 1. Omitted decimals (Decimals: 0) MUST resolve on-chain decimals()=6 -> 1_500_000 base units for "1.5" USDC.
	entry, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		To:            "0x000000000000000000000000000000000000dEaD",
		TokenContract: usdcAddr,
		TokenSymbol:   "USDC",
		Decimals:      0,
		AmountEth:     "1.5",
	}, "owner")
	if err != nil {
		t.Fatalf("expected on-chain decimals()=6 ERC-20 send to succeed, got %v", err)
	}
	if entry.AmountRaw != "1500000" {
		t.Fatalf("expected 6-decimal AmountRaw=1500000 (not 18 decimals!), got %q", entry.AmountRaw)
	}

	// 2. Omitted decimals when decimals() reverts MUST fail closed (never silently scale 10^18).
	if _, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		To:            "0x000000000000000000000000000000000000dEaD",
		TokenContract: revertDecAddr,
		AmountEth:     "1.5",
	}, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected fail-closed ErrPolicyDenied when decimals() fails, got %v", err)
	}

	// 3. balanceOf RPC error (non--32601) MUST fail closed.
	if _, err := svc.SendEVMTransfer(ctx, trader.ID, EVMSendRequest{
		To:            "0x000000000000000000000000000000000000dEaD",
		TokenContract: failBalAddr,
		Decimals:      6,
		AmountEth:     "1",
	}, "owner"); err == nil || !strings.Contains(err.Error(), "balanceOf verification failed") {
		t.Fatalf("expected balanceOf verification failure, got %v", err)
	}

	// 4. Vault wallet with non-zero cap but empty AllowedRecipients denies ERC-20 transfers.
	vaultW, err := svc.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "ERC20 Vault", Role: EVMRoleVault})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateEVMPolicy(ctx, vaultW.ID, EVMPolicy{
		MaxPerTxWei: "100000000000000000",
		MaxDailyWei: "1000000000000000000",
	}, true, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SendEVMTransfer(ctx, vaultW.ID, EVMSendRequest{
		To:            "0x000000000000000000000000000000000000dEaD",
		TokenContract: usdcAddr,
		Decimals:      6,
		AmountEth:     "1",
	}, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected Vault ERC-20 without AllowedRecipients denied with ErrPolicyDenied, got %v", err)
	}
	if broadcasts != 1 {
		t.Fatalf("expected exactly 1 broadcast (the valid 6-decimal USDC tx), got %d", broadcasts)
	}
}

func TestH3EVMDeleteRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), FastKDF: true, AllowLoopbackRPC: true}
	open := func() *Service {
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	s := open()
	rpc, _ := mockEVMJSONRPCServer(t, map[string]*big.Int{})
	req := EVMAttachWatchRequest{Name: "Read only", Address: "0x000000000000000000000000000000000000dEaD", PrimaryRPCURL: rpc.URL}
	w, err := s.AttachWatchEVMWallet(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.ExecContext(ctx, `CREATE TEMP TRIGGER block_audit BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT,'audit offline'); END`); err != nil {
		t.Fatal(err)
	}
	other := req
	other.Address = "0x0000000000000000000000000000000000000001"
	if _, err := s.AttachWatchEVMWallet(ctx, other); err == nil {
		t.Error("enrollment accepted without audit")
	}
	if deleted, err := s.DeleteEVMWallet(ctx, w.ID); deleted || err == nil {
		t.Errorf("audit failed but delete returned %v, %v", deleted, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if deleted, err := s.DeleteEVMWallet(ctx, w.ID); deleted || err == nil {
		t.Fatal("closed signer accepted delete")
	}
	s = open()
	if rows, err := s.ListEVMWallets(ctx); err != nil || len(rows) != 1 {
		t.Errorf("wallet count after rollback: %d %v", len(rows), err)
	}
	if got, err := s.GetEVMWallet(ctx, w.ID); err != nil || got.Address != w.Address {
		t.Fatalf("lost wallet after failed delete: %v", err)
	}
	if deleted, err := s.DeleteEVMWallet(ctx, w.ID); !deleted || err != nil {
		t.Fatalf("retry: %v %v", deleted, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	replacement, err := s.AttachWatchEVMWallet(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if deleted, err := s.DeleteEVMWallet(ctx, w.ID); deleted || !errors.Is(err, ErrWalletNotFound) {
		t.Fatalf("stale retry: %v %v", deleted, err)
	}
	if got, err := s.GetEVMWallet(ctx, replacement.ID); err != nil || got.ID == w.ID {
		t.Fatal("replacement lost")
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE wallet_id=? AND json_extract(payload_json,'$.action')='evm_wallet_deleted'`, w.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("deletion receipts: %d %v", count, err)
	}
	if _, err := s.VerifyAuditChain(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestEVMActionRequiresMatchingRPC(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	s, err := NewService(Config{DataDir: t.TempDir(), FastKDF: true, RPCTransport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("unexpected endpoint")
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.ConfigureOwnerAuth(ctx, "OwnerFixture123!"); err != nil {
		t.Fatal(err)
	}
	w, err := s.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "No polygon endpoint", Role: EVMRoleTrading})
	if err != nil {
		t.Fatal(err)
	}
	neg := false
	_, approve := s.ApprovePolymarketContracts(ctx, w.ID, PolymarketApprovalRequest{Network: "polygon", Scope: PolygonSpendingScope, IncludeNegRisk: &neg, MaxApprovalUSD: 12, DryRun: true}, "owner")
	_, redeem := s.RedeemPolymarketPosition(ctx, w.ID, PolymarketRedeemRequest{Network: "polygon", ConditionID: "0x" + strings.Repeat("1", 64), DryRun: true}, "owner")
	_, send := s.SendEVMTransfer(ctx, w.ID, EVMSendRequest{To: "0x" + strings.Repeat("1", 40), ChainID: 42161, AmountEth: "0.001", DryRun: true}, "owner")
	_, unset := s.SendEVMTransfer(ctx, w.ID, EVMSendRequest{To: "0x" + strings.Repeat("1", 40), AmountEth: "0.001", DryRun: true}, "owner")
	for op, e := range map[string]error{"approve": approve, "redeem": redeem, "send": send, "unset": unset} {
		if !errors.Is(e, ErrPolicyDenied) || !strings.Contains(e.Error(), "RPC") {
			t.Errorf("%s: %v", op, e)
		}
	}
	if calls.Load() != 0 {
		t.Errorf("contacted %d unselected endpoints", calls.Load())
	}
}
