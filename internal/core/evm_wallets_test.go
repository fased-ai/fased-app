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

	// A default RPC approval cannot update one wallet, or vice versa.
	item := ts.URL + "/api/v1/evm/wallets/" + vlOut.Wallet.ID
	rpcBody := `{"primaryRpcUrl":"` + rpcSrv.URL + `"}`
	for _, test := range []struct{ path, proof, body string }{
		{item + "/rpc", getStepUp("default-rpc", "*"), rpcBody},
		{ts.URL + "/api/v1/evm/rpc/default", getStepUp("rpc", vlOut.Wallet.ID), string(defBody)},
	} {
		resp := doV2JSONWithStepUp(t, http.MethodPut, test.path, ts.URL, token, csrf, test.proof, test.body)
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Fatalf("wrong RPC scope accepted: %d", resp.StatusCode)
		}
	}
	renamed := doV2JSONRequest(t, http.MethodPatch, item, ts.URL, token, csrf, `{"name":"Renamed Vault"}`, "application/json")
	var updated struct {
		Wallet custody.EVMWalletPublic `json:"wallet"`
	}
	err := json.NewDecoder(renamed.Body).Decode(&updated)
	renamed.Body.Close()
	if err != nil || renamed.StatusCode != 200 || updated.Wallet.Name != "Renamed Vault" || updated.Wallet.ID != vlOut.Wallet.ID {
		t.Fatalf("rename: %v %d", err, renamed.StatusCode)
	}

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
	if sendChalResp.StatusCode != 404 || len(*broadcasted) != 0 {
		t.Fatalf("standalone transfer %d %s", sendChalResp.StatusCode, rawSendChal)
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
	changed := strings.Replace(string(signBody), zeroHash, strings.Repeat("1", 64), 1)
	if changed == string(signBody) {
		t.Fatal("test did not alter the signed input")
	}
	rejected := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/evm/wallets/"+trOut.Wallet.ID+"/sign-typed-data", ts.URL, token, csrf, getStepUpBound("evm-sign", trOut.Wallet.ID, signChal.BindingDigest), changed)
	rejected.Body.Close()
	if rejected.StatusCode != 403 {
		t.Fatalf("changed signing payload: %d", rejected.StatusCode)
	}
	signResp := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/evm/wallets/"+trOut.Wallet.ID+"/sign-typed-data", ts.URL, token, csrf,
		getStepUpBound("evm-sign", trOut.Wallet.ID, signChal.BindingDigest), string(signBody))
	rawSign, _ := io.ReadAll(signResp.Body)
	signResp.Body.Close()
	if signResp.StatusCode != http.StatusOK {
		t.Fatalf("POST sign-typed-data failed: code=%d body=%s", signResp.StatusCode, rawSign)
	}

	// 6. Step-up cannot grant raw export
	expResp := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/evm/wallets/"+trOut.Wallet.ID+"/export-key", ts.URL, token, csrf,
		getStepUp("backup", trOut.Wallet.ID), `{"acknowledgeRisk":true}`)
	rawExp, _ := io.ReadAll(expResp.Body)
	expResp.Body.Close()
	if expResp.StatusCode != http.StatusNotFound {
		t.Fatalf("raw export unexpectedly available: code=%d body=%s", expResp.StatusCode, rawExp)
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

func TestH3EVMRouteControls(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)
	check := func(method, path, body string, want int) {
		t.Helper()
		r := doV2JSONRequest(t, method, ts.URL+"/api/v1/evm/"+path, ts.URL, token, csrf, body, "application/json")
		r.Body.Close()
		if r.StatusCode != want {
			t.Errorf("%s %s: got %d want %d", method, path, r.StatusCode, want)
		}
	}
	for _, path := range []string{"/wallets", "wallets//", "wallets//balance", "wallets/id/ledger/extra", "wallets/id/ledger//", "wallets/id/export-key"} {
		check("GET", path, "", 404)
	}
	for _, path := range []string{"wallets/id/rpc", "wallets/id/sign-typed-data", "wallets/id/backup", "wallets/id/policy", "wallets/id/freeze"} {
		check("GET", path, "", 405)
	}
	for _, tc := range []struct {
		method, path string
		kb           int
	}{{"PUT", "rpc/default", 16}, {"POST", "wallets", 64}, {"PATCH", "wallets/id", 4}, {"POST", "wallets/id/sign-typed-data", 32}} {
		for _, body := range []string{`{"extra":1}`, "{} {}", "{}" + strings.Repeat(" ", tc.kb*1024)} {
			check(tc.method, tc.path, body, 400)
		}
	}
	check("POST", "wallets", `{"mode":"restore"}`, 403)
	check("DELETE", "wallets/id", "{}", 403)
	check("PUT", "rpc/default", `{"primaryRpcUrl":"wrong"}`, 400)
	check("PUT", "wallets/id/rpc", `{"primaryUrl":"wrong"}`, 400)
	svc, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SetGlobalFreeze(t.Context(), true, "test", "owner"); err != nil {
		t.Fatal(err)
	}
	check("POST", "wallets/id/sign-typed-data", "invalid", 403)
	s.custodyMu.Lock()
	s.custodyUnavailableReason = "fixture signer offline"
	s.custodyMu.Unlock()
	check("GET", "wallets", "", 503)

}
