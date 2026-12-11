package core

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestPR6C1PolymarketPositionsRedeemSearchWalletConfigAndJournalSync(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)
	const ownerPass = "PR6C1-Owner-Pass!2026"
	if code, data := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": ownerPass}); code != 200 {
		t.Fatalf("POST /api/v1/auth/password: %d %s", code, data)
	}

	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	ew, err := cs.CreateNativeEVMWallet(t.Context(), custody.EVMCreateWalletRequest{
		Name: "Poly Trader 6C1",
		Role: custody.EVMRoleTrading,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet: %v", err)
	}

	// 1. GET positions -> 200 with 2 fixture positions (1 redeemable winner) & totalValueUsd=142.
	code, posBody := doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/predictions/polymarket/positions?walletId="+ew.ID, ts.URL, token, csrf, "", nil)
	if code != 200 || !strings.Contains(string(posBody), `"redeemableCount":1`) || !strings.Contains(string(posBody), `"totalValueUsd":142`) {
		t.Fatalf("expected 200 positions with redeemableCount=1 totalValueUsd=142, got %d %s", code, posBody)
	}

	// 2. POST redeem WITHOUT step-up -> 403 with bindingDigest challenge.
	const winCond = "0x2222222222222222222222222222222222222222222222222222222222222222"
	code, redChalBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/redeem", ts.URL, token, csrf, "", map[string]any{
		"walletId":    ew.ID,
		"network":     "polygon",
		"conditionId": winCond,
	})
	if code != 403 {
		t.Fatalf("expected 403 on redeem without step-up, got %d", code)
	}
	var redChal struct {
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(redChalBody, &redChal); err != nil || redChal.BindingDigest == "" {
		t.Fatalf("expected bindingDigest on redeem step-up challenge, got %s", redChalBody)
	}

	// 3. POST redeem WITH digest-bound "polymarket-redeem" step-up -> 200 confirmed + drops redeemableCount to 0.
	suTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "polymarket-redeem", ew.ID, redChal.BindingDigest)
	code, redBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/redeem", ts.URL, token, csrf, suTok, map[string]any{
		"walletId":    ew.ID,
		"network":     "polygon",
		"conditionId": winCond,
	})
	if code != 200 || !strings.Contains(string(redBody), `"state":"confirmed"`) || !strings.Contains(string(redBody), `"redeemableCount":0`) {
		t.Fatalf("expected 200 confirmed & redeemableCount=0, got %d %s", code, redBody)
	}

	// 4. GET search -> 200 matching fixture market.
	code, searchBody := doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/predictions/polymarket/search?q=fed&limit=10", ts.URL, token, csrf, "", nil)
	if code != 200 || !strings.Contains(string(searchBody), `"poly_fed_cut"`) {
		t.Fatalf("expected 200 search with poly_fed_cut, got %d %s", code, searchBody)
	}

	// 5. PUT/GET wallet-config (Gnosis Safe signatureType=2 + funderAddress) persists & reflects in readiness.
	const safeAddr = "0x1234567890abcdef1234567890abcdef12345678"
	code, badCfg := doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/predictions/polymarket/wallet-config", ts.URL, token, csrf, "", map[string]any{
		"walletId":      ew.ID,
		"signatureType": 2,
	})
	if code != 400 {
		t.Fatalf("expected 400 when funderAddress missing for Safe mode, got %d %s", code, badCfg)
	}
	code, cfgBody := doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/predictions/polymarket/wallet-config", ts.URL, token, csrf, "", map[string]any{
		"walletId":      ew.ID,
		"signatureType": 2,
		"funderAddress": safeAddr,
	})
	if code != 200 || !strings.Contains(string(cfgBody), `"signatureType":2`) {
		t.Fatalf("PUT wallet-config failed: %d %s", code, cfgBody)
	}
	code, getCfg := doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/predictions/polymarket/wallet-config?walletId="+ew.ID, ts.URL, token, csrf, "", nil)
	if code != 200 || !strings.Contains(strings.ToLower(string(getCfg)), safeAddr) {
		t.Fatalf("GET wallet-config failed: %d %s", code, getCfg)
	}
	code, readyBody := doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/predictions/polymarket/readiness?walletId="+ew.ID+"&network=polygon&force=1", ts.URL, token, csrf, "", nil)
	if code != 200 || !strings.Contains(strings.ToLower(string(readyBody)), `"funderaddress":"`+safeAddr) {
		t.Fatalf("expected readiness to reflect funderAddress, got %d %s", code, readyBody)
	}

	// 6. POST polymarket/journal/sync imports 1 closed FIFO trade (buy 0.55 -> sell 0.72 = +$17) and deduplicates on 2nd sync.
	code, jSync1 := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/journal/sync", ts.URL, token, csrf, "", map[string]any{})
	if code != 200 || !strings.Contains(string(jSync1), `"synced":1`) || !strings.Contains(string(jSync1), `"source":"polymarket"`) {
		t.Fatalf("expected 1 synced polymarket journal entry, got %d %s", code, jSync1)
	}
	var js1 map[string]any
	_ = json.Unmarshal(jSync1, &js1)
	code, jSync2 := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/journal/sync", ts.URL, token, csrf, "", map[string]any{})
	if code != 200 || !strings.Contains(string(jSync2), `"synced":0`) || !strings.Contains(string(jSync2), `"skipped":1`) {
		t.Fatalf("expected idempotent 2nd journal sync (synced=0, skipped=1), got %d %s", code, jSync2)
	}
}
