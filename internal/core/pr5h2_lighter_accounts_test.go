package core

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestPR5H2LighterAPIAccountLifecycleL1SignAndIntegrator(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = false
	ownerPass := "PR5H2-Owner-Pass!2026"

	// Mock Lighter Testnet REST API (accountsByL1Address, nextNonce, apikeys, account, sendTx).
	var (
		mockMu        sync.Mutex
		registeredPKs = map[uint8]string{}
		nextNonce     = int64(7)
		sentTxs       []struct {
			TxType string
			TxInfo string
		}
	)
	mockLighter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/accountsByL1Address":
			l1 := r.URL.Query().Get("l1_address")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":       200,
				"l1_address": l1,
				"sub_accounts": []map[string]any{{
					"index":                141,
					"account_type":         0,
					"l1_address":           l1,
					"collateral":           "12500.500000",
					"available_balance":    "11200.250000",
					"pending_order_count":  2,
					"status":               1,
					"account_trading_mode": 1,
				}},
			})
		case "/api/v1/nextNonce":
			mockMu.Lock()
			n := nextNonce
			mockMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "nonce": n})
		case "/api/v1/apikeys":
			mockMu.Lock()
			items := make([]map[string]any, 0, len(registeredPKs))
			for idx, pk := range registeredPKs {
				items = append(items, map[string]any{
					"account_index": 141,
					"api_key_index": idx,
					"nonce":         nextNonce,
					"public_key":    pk,
					"key_type":      0,
				})
			}
			mockMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "api_keys": items})
		case "/api/v1/account":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"accounts": []map[string]any{{
					"index":               141,
					"collateral":          "12500.500000",
					"available_balance":   "11200.250000",
					"total_order_count":   3,
					"pending_order_count": 2,
					"positions": []map[string]any{
						{"position": "0.25"},
						{"position": "0"},
					},
				}},
			})
		case "/api/v1/sendTx":
			if err := r.ParseForm(); err != nil {
				w.WriteHeader(400)
				return
			}
			txType := r.FormValue("tx_type")
			txInfo := r.FormValue("tx_info")
			mockMu.Lock()
			sentTxs = append(sentTxs, struct {
				TxType string
				TxInfo string
			}{TxType: txType, TxInfo: txInfo})
			if txType == strconv.Itoa(int(venuecrypto.LighterTxTypeChangePubKey)) {
				var parsed struct {
					ApiKeyIndex uint8  `json:"ApiKeyIndex"`
					PubKey      []byte `json:"PubKey"`
				}
				if err := json.Unmarshal([]byte(txInfo), &parsed); err == nil && len(parsed.PubKey) == 40 {
					registeredPKs[parsed.ApiKeyIndex] = hex.EncodeToString(parsed.PubKey)
				}
			}
			nextNonce++
			mockMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    200,
				"tx_hash": "0xlighter_tx_hash_" + txType,
			})
		default:
			w.WriteHeader(404)
		}
	}))
	defer mockLighter.Close()

	bindLighterFixture(t, s, map[string]string{
		"testnet": mockLighter.URL,
	}, mockLighter.Client())

	ts, token, csrf := startV2HTTPTestServer(t, s)
	if code, data := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": ownerPass}); code != 200 {
		t.Fatalf("POST /api/v1/auth/password: %d %s", code, data)
	}

	// Create a local Custody V2 EVM trading wallet to act as the Lighter Main 0x L1 signer.
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	evCreateCtx := ctxWithTestOwnerProof(t, cs, ownerPass, "wallet-create", "*", "")
	evmWallet, err := cs.CreateNativeEVMWallet(evCreateCtx, custody.EVMCreateWalletRequest{
		Name: "Lighter L1 Owner",
		Role: custody.EVMRoleTrading,
	})
	if err != nil {
		t.Fatalf("CreateEVMWallet: %v", err)
	}

	// 1. Lookup Lighter account indices by L1 address.
	code, data := doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/wallets/venues/lighter/lookup?network=testnet&l1Address="+evmWallet.Address, ts.URL, token, csrf, "", nil)
	if code != 200 {
		t.Fatalf("GET lighter/lookup: %d %s", code, data)
	}
	var lookup lighter.L1LookupResult
	if err := json.Unmarshal(data, &lookup); err != nil {
		t.Fatalf("decode lookup: %v", err)
	}
	if lookup.ChainID != venuecrypto.LighterTestnetChainID || len(lookup.SubAccounts) != 1 || lookup.SubAccounts[0].Index != 141 {
		t.Fatalf("unexpected lookup result: %+v", lookup)
	}

	// 2. Create Lighter Testnet API wallet with vault-generated ECgFp5 key (step-up: lighter-key / register:testnet).
	regTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "lighter-key", "register:testnet", "")
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, regTok, map[string]any{
		"name":                "Lighter Testnet Vault",
		"venue":               "lighter",
		"accountType":         "lighter_api",
		"network":             "testnet",
		"mainAddress":         evmWallet.Address,
		"lighterAccountIndex": 141,
		"lighterApiKeyIndex":  3,
		"generateAgentKey":    true,
		"policy": map[string]any{
			"approvalMode": "manual_review",
			"maxOrderUsd":  15000,
			"maxLeverage":  10,
		},
	})
	if code != 201 {
		t.Fatalf("POST /api/v1/wallets/venues (lighter_api): %d %s", code, data)
	}
	if strings.Contains(strings.ToLower(string(data)), "privatekey") {
		t.Fatalf("Lighter private key leaked in HTTP response: %s", data)
	}
	var created struct {
		Account VenueAccountPublic `json:"account"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatalf("decode created lighter account: %v", err)
	}
	acct := created.Account
	if acct.ID == "" || acct.Venue != "lighter" || acct.AccountType != "lighter_api" || !acct.CustodyV2Managed {
		t.Fatalf("unexpected lighter account: %+v", acct)
	}
	if acct.LighterAccountIndex != 141 || acct.LighterApiKeyIndex != 3 || len(acct.LighterPublicKeyHex) != 80 {
		t.Fatalf("expected accountIndex=141 apiKeyIndex=3 80-hex pubkey, got %+v", acct)
	}

	// Verify venue-accounts.json never persists a raw private key.
	rawDisk, err := os.ReadFile(filepath.Join(s.dir, "venue-accounts.json"))
	if err != nil {
		t.Fatalf("read venue-accounts.json: %v", err)
	}
	if strings.Contains(strings.ToLower(string(rawDisk)), "lighterprivatekey") {
		t.Fatalf("raw Lighter private key must never be persisted to venue-accounts.json")
	}

	// 3. Query nextNonce & registration status (unregistered initially).
	code, data = doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/lighter/nonce", ts.URL, token, csrf, "", nil)
	if code != 200 {
		t.Fatalf("GET lighter/nonce: %d %s", code, data)
	}
	var nonceStatus tradeexec.LighterNonceStatus
	_ = json.Unmarshal(data, &nonceStatus)
	if nonceStatus.NextNonce != 7 || nonceStatus.RegisteredOnchain || nonceStatus.ApiKeyIndex != 3 {
		t.Fatalf("unexpected initial nonce status: %+v", nonceStatus)
	}

	// 4. Register API Key (Tx 8) with local Custody V2 EVM wallet via 403 challenge -> digest-bound step-up retry!
	regPayload := map[string]any{"useLocalWallet": true}
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/lighter/register-key", ts.URL, token, csrf, "", regPayload)
	if code != 403 {
		t.Fatalf("expected 403 step_up_required for register-key, got %d %s", code, data)
	}
	var challenge struct {
		Code          string `json:"code"`
		Action        string `json:"action"`
		WalletID      string `json:"walletId"`
		BindingDigest string `json:"bindingDigest"`
	}
	_ = json.Unmarshal(data, &challenge)
	if challenge.Code != "step_up_required" || challenge.Action != "lighter-sign" || challenge.WalletID != acct.ID || challenge.BindingDigest == "" {
		t.Fatalf("unexpected step-up challenge: %+v", challenge)
	}
	signTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, challenge.Action, challenge.WalletID, challenge.BindingDigest)
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/lighter/register-key", ts.URL, token, csrf, signTok, regPayload)
	if code != 200 {
		t.Fatalf("POST lighter/register-key (local EVM retry): %d %s", code, data)
	}
	var regResp tradeexec.LighterRegisterKeyResponse
	_ = json.Unmarshal(data, &regResp)
	if !regResp.Submitted || !regResp.Registered || regResp.TxType != venuecrypto.LighterTxTypeChangePubKey || regResp.TxHash != "0xlighter_tx_hash_8" {
		t.Fatalf("unexpected register-key local response: %+v", regResp)
	}

	// Verify nonce status now sees registeredOnchain=true and nonce incremented to 8.
	code, data = doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/lighter/nonce", ts.URL, token, csrf, "", nil)
	if code != 200 {
		t.Fatalf("GET lighter/nonce after register: %d %s", code, data)
	}
	_ = json.Unmarshal(data, &nonceStatus)
	if !nonceStatus.RegisteredOnchain || nonceStatus.NextNonce != 8 {
		t.Fatalf("expected RegisteredOnchain=true & NextNonce=8 after Tx 8, got %+v", nonceStatus)
	}

	// 5. Approve Integrator (Tx 45) via browser 2-step personal_sign flow (prepareId + L1Sig).
	integReq := map[string]any{
		"integratorAccountIndex": 9999,
		"maxPerpsTakerFee":       300,
		"maxPerpsMakerFee":       100,
		"maxSpotTakerFee":        300,
		"maxSpotMakerFee":        100,
	}
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/lighter/approve-integrator", ts.URL, token, csrf, "", integReq)
	if code != 403 {
		t.Fatalf("expected 403 step_up_required for approve-integrator, got %d %s", code, data)
	}
	challenge = struct {
		Code          string `json:"code"`
		Action        string `json:"action"`
		WalletID      string `json:"walletId"`
		BindingDigest string `json:"bindingDigest"`
	}{}
	_ = json.Unmarshal(data, &challenge)
	signTok = mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, challenge.Action, challenge.WalletID, challenge.BindingDigest)
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/lighter/approve-integrator", ts.URL, token, csrf, signTok, integReq)
	if code != 200 {
		t.Fatalf("POST lighter/approve-integrator (step 1 prepare): %d %s", code, data)
	}
	var integPrep tradeexec.LighterApproveIntegratorResponse
	_ = json.Unmarshal(data, &integPrep)
	if integPrep.Submitted || integPrep.PrepareID == "" || !strings.Contains(integPrep.MessageToSign, "Approve Integrator") {
		t.Fatalf("expected browser personal_sign challenge, got %+v", integPrep)
	}

	// Complete step 2 with a 65-byte hex signature (and verify replay fails).
	fakeL1Sig := "0x" + strings.Repeat("ab", 64) + "1b"
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/lighter/approve-integrator", ts.URL, token, csrf, "", map[string]any{
		"prepareId": integPrep.PrepareID,
		"l1Sig":     fakeL1Sig,
	})
	if code != 200 {
		t.Fatalf("POST lighter/approve-integrator (step 2 submit): %d %s", code, data)
	}
	var integDone tradeexec.LighterApproveIntegratorResponse
	_ = json.Unmarshal(data, &integDone)
	if !integDone.Submitted || !integDone.Approved || integDone.TxType != venuecrypto.LighterTxTypeApproveInteg || !integDone.Account.IntegratorFeeApproved {
		t.Fatalf("unexpected approve-integrator step 2 result: %+v", integDone)
	}
	// Replaying the consumed prepareId must fail closed.
	if rCode, _ := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/lighter/approve-integrator", ts.URL, token, csrf, "", map[string]any{
		"prepareId": integPrep.PrepareID,
		"l1Sig":     fakeL1Sig,
	}); rCode != 400 {
		t.Fatalf("expected replayed prepareId to fail with 400, got %d", rCode)
	}

	// Verify both sent transactions carried valid ECgFp5 Sig + 65-byte L1Sig.
	mockMu.Lock()
	if len(sentTxs) != 2 {
		t.Fatalf("expected 2 sendTx submissions (Tx 8 + Tx 45), got %d", len(sentTxs))
	}
	for i, stx := range sentTxs {
		var wire map[string]any
		if err := json.Unmarshal([]byte(stx.TxInfo), &wire); err != nil {
			t.Fatalf("sentTx[%d] invalid JSON: %v", i, err)
		}
		if sig, _ := wire["Sig"].(string); sig == "" {
			t.Fatalf("sentTx[%d] missing L2 ECgFp5 Sig", i)
		}
		l1Sig, _ := wire["L1Sig"].(string)
		if !strings.HasPrefix(l1Sig, "0x") || len(l1Sig) != 132 {
			t.Fatalf("sentTx[%d] expected 65-byte 0x L1Sig, got %q", i, l1Sig)
		}
	}
	mockMu.Unlock()

	// 6. Mint private WS auth token & verify cryptographically against the public key.
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/lighter/auth-token", ts.URL, token, csrf, "", map[string]any{})
	if code != 200 {
		t.Fatalf("POST lighter/auth-token: %d %s", code, data)
	}
	var authResp custody.LighterAuthTokenResult
	_ = json.Unmarshal(data, &authResp)
	pkBytes, _ := hex.DecodeString(acct.LighterPublicKeyHex)
	if _, gotAcct, gotKey, err := venuecrypto.LighterVerifyAuthToken(pkBytes, authResp.Token); err != nil || gotAcct != 141 || gotKey != 3 {
		t.Fatalf("LighterVerifyAuthToken failed: acct=%d key=%d err=%v (token=%q)", gotAcct, gotKey, err, authResp.Token)
	}

	// 7. Test connection & refresh balance.
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/test", ts.URL, token, csrf, "", map[string]any{})
	if code != 200 {
		t.Fatalf("POST /test: %d %s", code, data)
	}
	var testResp struct {
		Account VenueAccountPublic `json:"account"`
		Probe   struct {
			OK        bool    `json:"ok"`
			EquityUSD float64 `json:"equityUsd"`
		} `json:"probe"`
	}
	_ = json.Unmarshal(data, &testResp)
	if !testResp.Probe.OK || testResp.Account.AccountValueUSD != 12500.5 || testResp.Account.OpenPositions != 1 || testResp.Account.OpenOrders != 3 {
		t.Fatalf("unexpected /test result: %+v", testResp)
	}

	// 8. Rotate L2 key via POST /generate-agent (step-up: lighter-key / acct.ID).
	rotTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "lighter-key", acct.ID, "")
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/generate-agent", ts.URL, token, csrf, rotTok, map[string]any{})
	if code != 200 {
		t.Fatalf("POST /generate-agent (Lighter rotate): %d %s", code, data)
	}
	var rotResp struct {
		Account             VenueAccountPublic `json:"account"`
		LighterPublicKeyHex string             `json:"lighterPublicKeyHex"`
	}
	_ = json.Unmarshal(data, &rotResp)
	if len(rotResp.LighterPublicKeyHex) != 80 || strings.EqualFold(rotResp.LighterPublicKeyHex, acct.LighterPublicKeyHex) || rotResp.Account.LighterKeyRegistered {
		t.Fatalf("expected fresh unregistered L2 pubkey after rotate, got %+v", rotResp)
	}

	// 9. Policy PATCH + DELETE with ("lighter-key", acct.ID) step-up.
	patchTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "lighter-key", acct.ID, "")
	code, data = doPR5G1Req(t, http.MethodPatch, ts.URL+"/api/v1/wallets/venues/"+acct.ID, ts.URL, token, csrf, patchTok, map[string]any{
		"policy": map[string]any{
			"approvalMode": "manual_review",
			"maxOrderUsd":  5000,
			"maxLeverage":  5,
			"frozen":       true,
		},
	})
	if code != 200 {
		t.Fatalf("PATCH lighter account: %d %s", code, data)
	}
	delTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "lighter-key", acct.ID, "")
	code, data = doPR5G1Req(t, http.MethodDelete, ts.URL+"/api/v1/wallets/venues/"+acct.ID, ts.URL, token, csrf, delTok, nil)
	if code != 200 {
		t.Fatalf("DELETE lighter account: %d %s", code, data)
	}
}

func ctxWithTestOwnerProof(t *testing.T, cs custody.Backend, password, action, target, digest string) context.Context {
	t.Helper()
	proof, _, err := cs.AuthorizeOwnerActionBound(context.Background(), password, action, target, digest)
	if err != nil {
		t.Fatalf("AuthorizeOwnerActionBound(%s): %v", action, err)
	}
	return custody.WithOwnerProof(context.Background(), proof)
}

func TestLighterOptionATierAndIntegratorPreflight(t *testing.T) {
	origIdx, origTaker, origMaker := onchain.FasedLighterIntegratorAccountIndex, onchain.FasedLighterIntegratorTakerFee, onchain.FasedLighterIntegratorMakerFee
	t.Cleanup(func() {
		onchain.FasedLighterIntegratorAccountIndex = origIdx
		onchain.FasedLighterIntegratorTakerFee = origTaker
		onchain.FasedLighterIntegratorMakerFee = origMaker
	})
	onchain.FasedLighterIntegratorAccountIndex = "281474976370963"
	onchain.FasedLighterIntegratorTakerFee = "300"
	onchain.FasedLighterIntegratorMakerFee = "100"

	s := fixtureStore(t)
	s.providerFixture = false
	ownerPass := "OptionA-Owner-Pass!2026"

	var (
		mockMu   sync.Mutex
		userTier = "standard"
	)
	mockLighter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/accountLimits":
			if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 20001, "message": "missing auth"})
				return
			}
			mockMu.Lock()
			tier := userTier
			mockMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":                   200,
				"user_tier":              tier,
				"user_tier_name":         tier,
				"current_maker_fee_tick": 40,
				"current_taker_fee_tick": 100,
			})
		case "/api/v1/changeAccountTier":
			if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 20001, "message": "missing auth"})
				return
			}
			_ = r.ParseForm()
			mockMu.Lock()
			if nt := strings.TrimSpace(r.FormValue("new_tier")); nt != "" {
				userTier = nt
			}
			mockMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "ok"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockLighter.Close()
	bindLighterFixture(t, s, map[string]string{
		"mainnet": mockLighter.URL,
		"testnet": mockLighter.URL,
	}, mockLighter.Client())

	ts, token, csrf := startV2HTTPTestServer(t, s)
	if code, data := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": ownerPass}); code != 200 {
		t.Fatalf("POST /api/v1/auth/password: %d %s", code, data)
	}

	// Create a Mainnet Lighter API wallet and confirm dynamic enrichment exposes integrator 281474976370963 (0.03% / 0.01%).
	regTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "lighter-key", "register:mainnet", "")
	code, data := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, regTok, map[string]any{
		"name":                "Lighter Mainnet OptionA",
		"venue":               "lighter",
		"accountType":         "lighter_api",
		"network":             "mainnet",
		"mainAddress":         "0x226bce46f56aa7ad74399555e987ec9b03057bf1",
		"lighterAccountIndex": 778602,
		"lighterApiKeyIndex":  3,
		"generateAgentKey":    true,
	})
	if code != 201 {
		t.Fatalf("create Mainnet Lighter wallet: %d %s", code, data)
	}
	var created struct {
		Account VenueAccountPublic `json:"account"`
	}
	_ = json.Unmarshal(data, &created)
	acct := created.Account
	if acct.IntegratorAccountIndex != 281474976370963 || acct.IntegratorFeeRatePct != "0.03%" || acct.IntegratorMakerFeeRatePct != "0.01%" {
		t.Fatalf("expected enriched integrator schedule 281474976370963 0.03%%/0.01%%, got %+v", acct)
	}

	// 1. GET account-limits reports "standard" and persists it.
	code, data = doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/lighter/account-limits", ts.URL, token, csrf, "", nil)
	if code != 200 {
		t.Fatalf("GET account-limits: %d %s", code, data)
	}
	var limResp tradeexec.LighterAccountLimitsResponse
	_ = json.Unmarshal(data, &limResp)
	if limResp.Limits.UserTier != "standard" || limResp.Account.LighterUserTier != "standard" {
		t.Fatalf("expected standard tier, got %+v", limResp)
	}

	// 2. Opening Mainnet order on Standard tier is blocked cleanly; ReduceOnly close is EXEMPT (0-fee, never traps positions).
	rec, err := s.accounts.Lookup(acct.ID)
	if err != nil {
		t.Fatalf("loadVenueAccountRecord: %v", err)
	}
	if _, err := s.lt.ResolveLighterOrderIntegratorAttrs(context.Background(), rec, false); err == nil || !strings.Contains(err.Error(), "Plus or Advanced tier") {
		t.Fatalf("expected Option A Standard-tier rejection on opening order, got err=%v", err)
	}
	closeAttrs, err := s.lt.ResolveLighterOrderIntegratorAttrs(context.Background(), rec, true)
	if err != nil || closeAttrs.IntegratorAccountIndex != 0 || closeAttrs.IntegratorTakerFee != 0 {
		t.Fatalf("expected ReduceOnly close exempt with 0 fee on Standard tier, got attrs=%+v err=%v", closeAttrs, err)
	}

	// 3. POST account-tier upgrades to "plus" via Lighter /api/v1/changeAccountTier.
	code, data = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acct.ID+"/lighter/account-tier", ts.URL, token, csrf, "", map[string]any{
		"tier": "plus",
	})
	if code != 200 {
		t.Fatalf("POST account-tier (plus): %d %s", code, data)
	}
	var tierResp tradeexec.LighterChangeTierResponse
	_ = json.Unmarshal(data, &tierResp)
	if tierResp.UserTier != "plus" || tierResp.Account.LighterUserTier != "plus" {
		t.Fatalf("expected plus tier after upgrade, got %+v", tierResp)
	}

	// 4. Opening Mainnet order on Plus WITHOUT Approve Integrator is blocked with actionable approval message.
	rec, _ = s.accounts.Lookup(acct.ID)
	if _, err := s.lt.ResolveLighterOrderIntegratorAttrs(context.Background(), rec, false); err == nil || !strings.Contains(err.Error(), "one-time Fased integrator approval") {
		t.Fatalf("expected Option A unapproved integrator rejection, got err=%v", err)
	}

	// 5. After Approve Integrator, opening Mainnet order attaches pinned 281474976370963 (300 taker / 100 maker).
	approved := true
	if _, err := s.accounts.LighterFlags(rec, nil, &approved, nil, nil); err != nil {
		t.Fatal(err)
	}
	rec, _ = s.accounts.Lookup(acct.ID)
	openAttrs, err := s.lt.ResolveLighterOrderIntegratorAttrs(context.Background(), rec, false)
	if err != nil || openAttrs.IntegratorAccountIndex != 281474976370963 || openAttrs.IntegratorTakerFee != 300 || openAttrs.IntegratorMakerFee != 100 {
		t.Fatalf("expected full Option A integrator attrs (281474976370963, 300, 100), got attrs=%+v err=%v", openAttrs, err)
	}

	// 6. Testnet orders remain 0-fee regardless of tier/approval.
	testnetRec := rec
	testnetRec.Network = "testnet"
	testnetRec.LighterUserTier = "standard"
	testnetRec.IntegratorFeeApproved = false
	tnAttrs, err := s.lt.ResolveLighterOrderIntegratorAttrs(context.Background(), testnetRec, false)
	if err != nil || tnAttrs.IntegratorAccountIndex != 0 || tnAttrs.IntegratorTakerFee != 0 {
		t.Fatalf("expected Testnet 0-fee bypass, got attrs=%+v err=%v", tnAttrs, err)
	}
}

type lighterTestTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (t lighterTestTransport) ControlledFixture() bool { return true }

func (t lighterTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	u := *req.URL
	u.Scheme = t.target.Scheme
	u.Host = t.target.Host
	clone.URL = &u
	clone.Host = t.target.Host
	rt := t.base
	if rt == nil {
		rt = http.DefaultTransport
	}
	return rt.RoundTrip(clone)
}

func bindLighterFixture(t *testing.T, s *Store, bases map[string]string, client *http.Client) {
	t.Helper()
	for network, base := range bases {
		target, err := url.Parse(base)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.venueClients.UseControlledLighter(network, lighterTestTransport{target: target, base: client.Transport}); err != nil {
			t.Fatal(err)
		}
	}
}
