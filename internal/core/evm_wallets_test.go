package core

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

func mockCoreEVMJSONRPC(t *testing.T, balances map[string]*big.Int) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	txs := make([]string, 0)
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
		var result any
		switch req.Method {
		case "eth_chainId":
			result = "0x2105" // Base 8453
		case "eth_getBalance":
			var addr string
			_ = json.Unmarshal(req.Params[0], &addr)
			mu.Lock()
			bal := balances[strings.ToLower(addr)]
			mu.Unlock()
			if bal == nil {
				bal = big.NewInt(0)
			}
			result = "0x" + bal.Text(16)
		case "eth_getTransactionCount":
			result = "0x0"
		case "eth_maxPriorityFeePerGas":
			result = "0x3b9aca00"
		case "eth_getBlockByNumber":
			result = map[string]string{"baseFeePerGas": "0x77359400"}
		case "eth_sendRawTransaction":
			var raw string
			_ = json.Unmarshal(req.Params[0], &raw)
			mu.Lock()
			txs = append(txs, raw)
			mu.Unlock()
			result = "0x" + strings.Repeat("ab", 32)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "not found"}})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	return srv, &txs
}

func TestEVMWalletsHTTPEndpointsAndSecurity(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	balances := make(map[string]*big.Int)
	rpcSrv, broadcasted := mockCoreEVMJSONRPC(t, balances)

	ts, token, csrf := startV2HTTPTestServer(t, s)

	// Unauthenticated requests are rejected.
	unauth := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/evm/wallets", "", "", "", "", "application/json")
	unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on GET /api/v1/evm/wallets, got %d", unauth.StatusCode)
	}

	// Set owner password for step-up actions.
	const ownerPass = "correct-owner-pass-2026"
	pwResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, `{"password":"`+ownerPass+`"}`, "application/json")
	pwResp.Body.Close()
	if pwResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/auth/password failed: %d", pwResp.StatusCode)
	}

	getStepUpBound := func(action, walletID, bindingDigest string) string {
		t.Helper()
		payload := map[string]string{
			"password": ownerPass,
			"action":   action,
			"walletId": walletID,
		}
		if bindingDigest != "" {
			payload["bindingDigest"] = bindingDigest
		}
		body, _ := json.Marshal(payload)
		resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/auth/step-up", ts.URL, token, csrf, string(body), "application/json")
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("step-up(%s/%s) failed: code=%d body=%s", action, walletID, resp.StatusCode, raw)
		}
		var out struct {
			StepUpToken string `json:"stepUpToken"`
		}
		_ = json.Unmarshal(raw, &out)
		return out.StepUpToken
	}
	getStepUp := func(action, walletID string) string {
		return getStepUpBound(action, walletID, "")
	}

	// 1. Set Default EVM RPC (probed against loopback mock RPC -> chainId 8453 Base)
	defBody, _ := json.Marshal(map[string]string{"primaryUrl": rpcSrv.URL})
	defResp := doV2JSONWithStepUp(t, http.MethodPut, ts.URL+"/api/v1/evm/rpc/default", ts.URL, token, csrf, getStepUp("default-rpc", "*"), string(defBody))
	rawDef, _ := io.ReadAll(defResp.Body)
	defResp.Body.Close()
	if defResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/evm/rpc/default failed: code=%d body=%s", defResp.StatusCode, rawDef)
	}
	var defOut struct {
		DefaultRPC custody.EVMRPCStatus `json:"defaultRpc"`
	}
	_ = json.Unmarshal(rawDef, &defOut)
	if !defOut.DefaultRPC.Configured || defOut.DefaultRPC.ChainID != 8453 || defOut.DefaultRPC.NetworkName != "Base" {
		t.Fatalf("unexpected defaultRpc: %+v", defOut.DefaultRPC)
	}

	// 2. Create Trading + Vault wallets
	trResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/evm/wallets", ts.URL, token, csrf,
		`{"mode":"create","name":"Base Alpha","role":"trading"}`, "application/json")
	rawTr, _ := io.ReadAll(trResp.Body)
	trResp.Body.Close()
	if trResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/evm/wallets trading failed: code=%d body=%s", trResp.StatusCode, rawTr)
	}
	var trOut struct {
		Wallet custody.EVMWalletPublic `json:"wallet"`
	}
	_ = json.Unmarshal(rawTr, &trOut)
	if trOut.Wallet.Handle != "@wallet:base-alpha" || trOut.Wallet.RPC.ChainID != 8453 {
		t.Fatalf("unexpected created EVM trading wallet: %+v", trOut.Wallet)
	}

	vlResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/evm/wallets", ts.URL, token, csrf,
		`{"mode":"create","name":"EVM Safe","role":"vault"}`, "application/json")
	rawVl, _ := io.ReadAll(vlResp.Body)
	vlResp.Body.Close()
	var vlOut struct {
		Wallet custody.EVMWalletPublic `json:"wallet"`
	}
	_ = json.Unmarshal(rawVl, &vlOut)

	// 3. Fetch Balance (fund 1.5 ETH on mock RPC)
	ethBal, _ := custody.ParseDecimalToBaseUnits("1.5", 18)
	balances[strings.ToLower(trOut.Wallet.Address)] = ethBal
	balResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/evm/wallets/"+trOut.Wallet.ID+"/balance", ts.URL, token, csrf, "", "application/json")
	rawBal, _ := io.ReadAll(balResp.Body)
	balResp.Body.Close()
	if balResp.StatusCode != http.StatusOK {
		t.Fatalf("GET balance failed: code=%d body=%s", balResp.StatusCode, rawBal)
	}
	var bal custody.EVMBalanceResult
	_ = json.Unmarshal(rawBal, &bal)
	if bal.BalanceETH != "1.5" || bal.NetworkName != "Base" {
		t.Fatalf("unexpected balance: %+v", bal)
	}

	// 4. Send ETH using @wallet: handle (requires digest-bound evm-send step-up!)
	sendPayload := `{"to":"` + vlOut.Wallet.Handle + `","amountEth":"0.02"}`
	sendChalResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/evm/wallets/"+trOut.Wallet.ID+"/send", ts.URL, token, csrf, sendPayload, "application/json")
	rawSendChal, _ := io.ReadAll(sendChalResp.Body)
	sendChalResp.Body.Close()
	if sendChalResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 step-up challenge on send, got %d: %s", sendChalResp.StatusCode, rawSendChal)
	}
	var sendChal struct {
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(rawSendChal, &sendChal); err != nil || sendChal.BindingDigest == "" {
		t.Fatalf("expected bindingDigest on evm-send challenge: %s", rawSendChal)
	}
	sendResp := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/evm/wallets/"+trOut.Wallet.ID+"/send", ts.URL, token, csrf,
		getStepUpBound("evm-send", trOut.Wallet.ID, sendChal.BindingDigest), sendPayload)
	rawSend, _ := io.ReadAll(sendResp.Body)
	sendResp.Body.Close()
	if sendResp.StatusCode != http.StatusOK {
		t.Fatalf("POST send failed: code=%d body=%s", sendResp.StatusCode, rawSend)
	}
	if len(*broadcasted) != 1 {
		t.Fatalf("expected 1 broadcasted tx, got %d", len(*broadcasted))
	}

	// 5. EIP-712 typed data signing: reject synthetic domain, allow pinned HyperliquidSignTransaction with digest-bound evm-sign step-up.
	zeroHash := "0x" + hex.EncodeToString(make([]byte, 32))
	badSignBody, _ := json.Marshal(map[string]any{
		"domain": map[string]any{
			"name":    "Fased",
			"version": "1",
			"chainId": 8453,
		},
		"primaryType":   "Permit",
		"structHashHex": zeroHash,
	})
	badSignChalResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/evm/wallets/"+trOut.Wallet.ID+"/sign-typed-data", ts.URL, token, csrf, string(badSignBody), "application/json")
	rawBadSignChal, _ := io.ReadAll(badSignChalResp.Body)
	badSignChalResp.Body.Close()
	if badSignChalResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on non-allowlisted EIP-712 sign-typed-data, got %d: %s", badSignChalResp.StatusCode, rawBadSignChal)
	}
	var badChal struct {
		BindingDigest string `json:"bindingDigest"`
	}
	_ = json.Unmarshal(rawBadSignChal, &badChal)
	if badChal.BindingDigest != "" {
		badSignResp := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/evm/wallets/"+trOut.Wallet.ID+"/sign-typed-data", ts.URL, token, csrf,
			getStepUpBound("evm-sign", trOut.Wallet.ID, badChal.BindingDigest), string(badSignBody))
		badSignResp.Body.Close()
		if badSignResp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected non-allowlisted EIP-712 domain rejected with 403 even with step-up, got %d", badSignResp.StatusCode)
		}
	}

	signBody, _ := json.Marshal(map[string]any{
		"domain": map[string]any{
			"name":              "HyperliquidSignTransaction",
			"version":           "1",
			"chainId":           42161,
			"verifyingContract": "0x0000000000000000000000000000000000000000",
		},
		"primaryType":   "HyperliquidTransaction:ApproveBuilderFee",
		"structHashHex": zeroHash,
	})
	signChalResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/evm/wallets/"+trOut.Wallet.ID+"/sign-typed-data", ts.URL, token, csrf, string(signBody), "application/json")
	rawSignChal, _ := io.ReadAll(signChalResp.Body)
	signChalResp.Body.Close()
	if signChalResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 step-up challenge on sign-typed-data, got %d: %s", signChalResp.StatusCode, rawSignChal)
	}
	var signChal struct {
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(rawSignChal, &signChal); err != nil || signChal.BindingDigest == "" {
		t.Fatalf("expected bindingDigest on evm-sign challenge: %s", rawSignChal)
	}
	signResp := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/evm/wallets/"+trOut.Wallet.ID+"/sign-typed-data", ts.URL, token, csrf,
		getStepUpBound("evm-sign", trOut.Wallet.ID, signChal.BindingDigest), string(signBody))
	rawSign, _ := io.ReadAll(signResp.Body)
	signResp.Body.Close()
	if signResp.StatusCode != http.StatusOK {
		t.Fatalf("POST sign-typed-data failed: code=%d body=%s", signResp.StatusCode, rawSign)
	}

	// 6. Export raw key works on local instance with step-up, blocked when remoteIngress=true
	expResp := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/evm/wallets/"+trOut.Wallet.ID+"/export-key", ts.URL, token, csrf,
		getStepUp("export-raw-key", trOut.Wallet.ID), `{"acknowledgeRisk":true}`)
	rawExp, _ := io.ReadAll(expResp.Body)
	expResp.Body.Close()
	if expResp.StatusCode != http.StatusOK {
		t.Fatalf("POST export-key local failed: code=%d body=%s", expResp.StatusCode, rawExp)
	}

	// Encrypted backup
	bakResp := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/evm/wallets/"+trOut.Wallet.ID+"/backup", ts.URL, token, csrf,
		getStepUp("backup", trOut.Wallet.ID), `{"passphrase":"StrongEvmBackupPassword2026!"}`)
	bakResp.Body.Close()
	if bakResp.StatusCode != http.StatusOK {
		t.Fatalf("POST backup failed: code=%d", bakResp.StatusCode)
	}

	// 7. Agent toolListWallets exposes EVM wallets (allowAgents status) without leaking secrets.
	toolResRaw, err := toolListWallets(t.Context(), s, "default", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("toolListWallets: %v", err)
	}
	toolJSON, _ := json.Marshal(toolResRaw)
	if strings.Contains(string(toolJSON), "PrivateKey") || strings.Contains(string(toolJSON), "privateKeyHex") {
		t.Fatalf("toolListWallets leaked private key fields: %s", toolJSON)
	}
	var toolOut struct {
		EVMAccounts []struct {
			WalletID    string `json:"walletId"`
			Handle      string `json:"handle"`
			AllowAgents bool   `json:"allowAgents"`
			ChainID     uint64 `json:"chainId"`
		} `json:"evmAccounts"`
	}
	if err := json.Unmarshal(toolJSON, &toolOut); err != nil {
		t.Fatalf("unmarshal toolListWallets: %v", err)
	}
	var foundTrading bool
	for _, ea := range toolOut.EVMAccounts {
		if ea.WalletID == trOut.Wallet.ID {
			foundTrading = true
			if !ea.AllowAgents || ea.Handle != "@wallet:base-alpha" || ea.ChainID != 8453 {
				t.Fatalf("unexpected trading EVM entry in toolListWallets: %+v", ea)
			}
		}
	}
	if !foundTrading {
		t.Fatalf("expected %s in toolListWallets evmAccounts, got %+v", trOut.Wallet.ID, toolOut.EVMAccounts)
	}
}

func TestEVMNearIntentsBridgePrivateSendAndDeposit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	balances := map[string]*big.Int{}
	rpcSrv, txs := mockCoreEVMJSONRPC(t, balances)
	defer rpcSrv.Close()

	st := fixtureStore(t)
	st.providerFixture = true
	svc, err := st.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	trader, err := svc.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{
		Name:          "Base Desk",
		Role:          custody.EVMRoleTrading,
		PrimaryRPCURL: rpcSrv.URL,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet trader: %v", err)
	}
	vault, err := svc.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{
		Name:          "Base Vault",
		Role:          custody.EVMRoleVault,
		PrimaryRPCURL: rpcSrv.URL,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet vault: %v", err)
	}
	// Switch core store to non-fixture mode so NEAR Intents 1Click HTTP & single-use deposit enforcement run live.
	st.providerFixture = false
	balances[strings.ToLower(trader.Address)] = new(big.Int).Mul(big.NewInt(5), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))

	depAddr := "0x2222222222222222222222222222222222222222"
	st.marketDataTransport = roundTripFuncCore(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == "1click.chaindefuser.com" && r.URL.Path == "/v0/quote" {
			if r.Header.Get("User-Agent") != nearIntentsUserAgent {
				t.Fatalf("expected User-Agent=%q, got %q", nearIntentsUserAgent, r.Header.Get("User-Agent"))
			}
			raw, _ := io.ReadAll(r.Body)
			var reqBody map[string]any
			_ = json.Unmarshal(raw, &reqBody)
			outFmt := "0.148"
			if reqBody["destinationAsset"] == "nep141:sol.omft.near" {
				outFmt = "0.52"
			} else if reqBody["destinationAsset"] == "nep141:base.omft.near" {
				outFmt = "0.0992"
			}
			body, _ := json.Marshal(map[string]any{
				"quote": map[string]any{
					"depositAddress":     depAddr,
					"amountInFormatted":  "0.1",
					"amountOutFormatted": outFmt,
					"amountInUsd":        "250.00",
					"amountOutUsd":       "248.50",
					"timeEstimate":       21,
				},
			})
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
		}
		return &http.Response{StatusCode: 404, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})

	// Polygon native ETH must be rejected with clear guidance to use USDC.
	if _, err := st.QuoteEVMBridge(ctx, EVMBridgeQuoteRequest{
		SourceWalletID:     trader.ID,
		SourceChain:        "polygon",
		SourceAsset:        "ETH",
		AmountHuman:        "0.1",
		DestinationChain:   "solana",
		DestinationAddress: "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp",
	}); err == nil {
		t.Fatalf("expected Polygon ETH bridge to fail cleanly")
	}

	ts, token, csrf := startV2HTTPTestServer(t, st)
	ownerPass := "EvmBridgePass!2026"
	setOwner := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf,
		`{"password":"`+ownerPass+`"}`, "application/json")
	setOwner.Body.Close()
	if setOwner.StatusCode != http.StatusOK {
		t.Fatalf("set owner password status %d", setOwner.StatusCode)
	}
	getStepUpBound := func(action, walletID, digest string) string {
		payload, _ := json.Marshal(map[string]any{"password": ownerPass, "action": action, "walletId": walletID, "bindingDigest": digest})
		r := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/auth/step-up", ts.URL, token, csrf, string(payload), "application/json")
		defer r.Body.Close()
		var out struct {
			StepUpToken string `json:"stepUpToken"`
		}
		_ = json.NewDecoder(r.Body).Decode(&out)
		if r.StatusCode != http.StatusOK || out.StepUpToken == "" {
			t.Fatalf("step-up(%s,%s) failed: status=%d", action, walletID, r.StatusCode)
		}
		return out.StepUpToken
	}

	// 1. Quote EVM Bridge Base ETH -> Zcash ZEC via HTTP route.
	bQuoteReq, _ := json.Marshal(EVMBridgeQuoteRequest{
		SourceWalletID:     trader.ID,
		SourceChain:        "base",
		SourceAsset:        "ETH",
		AmountHuman:        "0.05",
		DestinationChain:   "zcash",
		DestinationAddress: "t1KXrsHFf9RCbGbr83cN4YNKfHr3cUYfFK4",
	})
	bqResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/evm/bridge/quote", ts.URL, token, csrf, string(bQuoteReq), "application/json")
	var bq EVMBridgeQuoteResponse
	_ = json.NewDecoder(bqResp.Body).Decode(&bq)
	bqResp.Body.Close()
	if bqResp.StatusCode != http.StatusOK || !bq.DepositReady || !strings.EqualFold(bq.DepositAddress, depAddr) || bq.ReceiveSymbol != "ZEC" {
		t.Fatalf("POST /api/v1/evm/bridge/quote failed: status=%d out=%+v", bqResp.StatusCode, bq)
	}

	// Vault wallet must be denied before step-up.
	vaultSendBody, _ := json.Marshal(EVMBridgeSendRequest{
		SourceWalletID:     vault.ID,
		SourceChain:        "base",
		SourceAsset:        "ETH",
		AmountHuman:        "0.05",
		DestinationChain:   "zcash",
		DestinationAddress: "t1KXrsHFf9RCbGbr83cN4YNKfHr3cUYfFK4",
		DepositAddress:     bq.DepositAddress,
	})
	vaultResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/evm/bridge/send", ts.URL, token, csrf, string(vaultSendBody), "application/json")
	vaultResp.Body.Close()
	if vaultResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for vault EVM bridge send, got %d", vaultResp.StatusCode)
	}

	// 2. Step-up challenge (403) must NOT consume the single-use deposit binding; bound step-up succeeds once, replay fails.
	bSendBody, _ := json.Marshal(EVMBridgeSendRequest{
		SourceWalletID:     trader.ID,
		SourceChain:        "base",
		SourceAsset:        "ETH",
		AmountHuman:        "0.05",
		DestinationChain:   "zcash",
		DestinationAddress: "t1KXrsHFf9RCbGbr83cN4YNKfHr3cUYfFK4",
		DepositAddress:     bq.DepositAddress,
	})
	chalResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/evm/bridge/send", ts.URL, token, csrf, string(bSendBody), "application/json")
	var chal struct {
		BindingDigest string `json:"bindingDigest"`
	}
	_ = json.NewDecoder(chalResp.Body).Decode(&chal)
	chalResp.Body.Close()
	if chalResp.StatusCode != http.StatusForbidden || chal.BindingDigest == "" {
		t.Fatalf("expected 403 step-up challenge with bindingDigest, got status=%d digest=%q", chalResp.StatusCode, chal.BindingDigest)
	}
	sendResp := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/evm/bridge/send", ts.URL, token, csrf,
		getStepUpBound("evm-send", trader.ID, chal.BindingDigest), string(bSendBody))
	rawSend, _ := io.ReadAll(sendResp.Body)
	sendResp.Body.Close()
	if sendResp.StatusCode != http.StatusOK || len(*txs) != 1 {
		t.Fatalf("POST /api/v1/evm/bridge/send failed: status=%d txs=%d body=%s", sendResp.StatusCode, len(*txs), rawSend)
	}
	// Replay with same depositAddress must be rejected (single-use).
	replayResp := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/evm/bridge/send", ts.URL, token, csrf,
		getStepUpBound("evm-send", trader.ID, chal.BindingDigest), string(bSendBody))
	replayResp.Body.Close()
	if replayResp.StatusCode == http.StatusOK {
		t.Fatalf("expected replay of single-use EVM bridge deposit to fail")
	}

	// 3. EVM Private Send quote (@wallet: handle resolution) + bound step-up send.
	psQuoteReq, _ := json.Marshal(EVMPrivateSendQuoteRequest{
		SourceWalletID:   trader.ID,
		Chain:            "base",
		Asset:            "ETH",
		AmountHuman:      "0.05",
		RecipientAddress: vault.Handle,
	})
	psqResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/evm/private-send/quote", ts.URL, token, csrf, string(psQuoteReq), "application/json")
	var psq EVMPrivateSendQuoteResponse
	_ = json.NewDecoder(psqResp.Body).Decode(&psq)
	psqResp.Body.Close()
	if psqResp.StatusCode != http.StatusOK || !psq.DepositReady || !strings.EqualFold(psq.RecipientAddress, vault.Address) {
		t.Fatalf("POST /api/v1/evm/private-send/quote failed: status=%d out=%+v", psqResp.StatusCode, psq)
	}
	psSendBody, _ := json.Marshal(EVMPrivateSendSendRequest{
		SourceWalletID:   trader.ID,
		Chain:            "base",
		Asset:            "ETH",
		AmountHuman:      "0.05",
		RecipientAddress: vault.Handle,
		DepositAddress:   psq.DepositAddress,
	})
	psChalResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/evm/private-send/send", ts.URL, token, csrf, string(psSendBody), "application/json")
	var psChal struct {
		BindingDigest string `json:"bindingDigest"`
	}
	_ = json.NewDecoder(psChalResp.Body).Decode(&psChal)
	psChalResp.Body.Close()
	if psChalResp.StatusCode != http.StatusForbidden || psChal.BindingDigest == "" {
		t.Fatalf("expected 403 challenge on evm private-send/send, got %d", psChalResp.StatusCode)
	}
	psSendResp := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/evm/private-send/send", ts.URL, token, csrf,
		getStepUpBound("evm-send", trader.ID, psChal.BindingDigest), string(psSendBody))
	rawPS, _ := io.ReadAll(psSendResp.Body)
	psSendResp.Body.Close()
	if psSendResp.StatusCode != http.StatusOK || len(*txs) != 2 {
		t.Fatalf("POST /api/v1/evm/private-send/send failed: status=%d txs=%d body=%s", psSendResp.StatusCode, len(*txs), rawPS)
	}

	// 4. Private Deposit targeting EVM wallet (Zcash ZEC -> Arbitrum USDC) via fixture store.
	stFix := fixtureStore(t)
	stFix.providerFixture = true
	evmDep, dErr := stFix.QuotePrivateDeposit(ctx, PrivateDepositQuoteRequest{
		TargetChain:   "arbitrum",
		TargetAsset:   "USDC",
		TargetAddress: trader.Address,
		SourceChain:   "zcash",
		SourceAsset:   "ZEC",
		AmountHuman:   "0.05",
		RefundAddress: "t1KXrsHFf9RCbGbr83cN4YNKfHr3cUYfFK4",
	})
	if dErr != nil || !strings.HasPrefix(evmDep.DepositAddress, "t1") || evmDep.TargetChain != "arbitrum" {
		t.Fatalf("QuotePrivateDeposit(zec->arb) failed: res=%+v err=%v", evmDep, dErr)
	}
}
