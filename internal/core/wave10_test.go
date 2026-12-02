package core

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestWave10SolanaDeFiPoolsFilteringActionPreviewAndWalletPositions(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. GET all Solana DeFi pools -> includes WENSAT/SOL, FCODE/SOL, Meteora, Raydium, Orca, Kamino, LSTs.
	allResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/solana/defi/pools", ts.URL, token, csrf, "", "application/json")
	rawAll, _ := io.ReadAll(allResp.Body)
	allResp.Body.Close()
	if allResp.StatusCode != http.StatusOK {
		t.Fatalf("GET solana/defi/pools failed: %d %s", allResp.StatusCode, rawAll)
	}
	var listAll struct {
		Pools []SolanaDeFiPool `json:"pools"`
		Count int              `json:"count"`
	}
	if err := json.Unmarshal(rawAll, &listAll); err != nil || listAll.Count < 8 {
		t.Fatalf("expected >= 8 curated pools, got %+v (%s)", listAll, rawAll)
	}

	// 2. Category filter -> wen_fcode returns WENSAT/SOL and FCODE/SOL.
	wfResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/solana/defi/pools?category=wen_fcode", ts.URL, token, csrf, "", "application/json")
	rawWF, _ := io.ReadAll(wfResp.Body)
	wfResp.Body.Close()
	var listWF struct {
		Pools []SolanaDeFiPool `json:"pools"`
	}
	if err := json.Unmarshal(rawWF, &listWF); err != nil || len(listWF.Pools) != 2 {
		t.Fatalf("expected 2 WEN/FCODE pools, got %+v (%s)", listWF, rawWF)
	}

	// 3. Search filter -> "xstocks" finds Kamino RWA Collateral vault.
	qResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/solana/defi/pools?q=xstocks", ts.URL, token, csrf, "", "application/json")
	rawQ, _ := io.ReadAll(qResp.Body)
	qResp.Body.Close()
	var listQ struct {
		Pools []SolanaDeFiPool `json:"pools"`
	}
	if err := json.Unmarshal(rawQ, &listQ); err != nil || len(listQ.Pools) != 1 || listQ.Pools[0].ID != "kamino-rwa-xstocks-vault" {
		t.Fatalf("expected kamino-rwa-xstocks-vault search match, got %+v (%s)", listQ, rawQ)
	}

	// Create native trading wallet for preview & positions tests.
	wResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"DeFi LP Desk","role":"trading","rpcUrl":"https://mainnet.helius-rpc.com/?api-key=test"}`, "application/json",
	)
	rawW, _ := io.ReadAll(wResp.Body)
	wResp.Body.Close()
	var wWrap struct {
		Wallet custody.WalletPublic `json:"wallet"`
	}
	_ = json.Unmarshal(rawW, &wWrap)

	// 4. Preview LP deposit + lp-auto-compound autopilot draft on live Mainnet-pinned SOL/USDC DLMM pool.
	prevResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/solana/defi/action/preview", ts.URL, token, csrf, `{
		"walletId": "`+wWrap.Wallet.ID+`",
		"poolId": "meteora-sol-usdc-dlmm",
		"action": "deposit_lp",
		"amountHuman": "500",
		"rangeWidthPct": 15,
		"autopilotStrategy": "lp-auto-compound"
	}`, "application/json")
	rawPrev, _ := io.ReadAll(prevResp.Body)
	prevResp.Body.Close()
	if prevResp.StatusCode != http.StatusOK {
		t.Fatalf("POST defi/action/preview failed: %d %s", prevResp.StatusCode, rawPrev)
	}
	var prev SolanaDeFiActionPreview
	if err := json.Unmarshal(rawPrev, &prev); err != nil || !prev.Ready || prev.EstAnnualYieldUSD <= 0 || prev.AutopilotDraft == nil || prev.AutopilotDraft.Strategy != "lp-auto-compound" {
		t.Fatalf("unexpected DeFi preview response: %+v (%s)", prev, rawPrev)
	}

	// 4b. Pre-launch WENSAT/SOL pool must be honestly marked previewOnly with zero fabricated APY.
	preLaunchResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/solana/defi/action/preview", ts.URL, token, csrf, `{
		"walletId": "`+wWrap.Wallet.ID+`",
		"poolId": "meteora-wensat-sol",
		"action": "deposit_lp",
		"amountHuman": "500"
	}`, "application/json")
	rawPreLaunch, _ := io.ReadAll(preLaunchResp.Body)
	preLaunchResp.Body.Close()
	if preLaunchResp.StatusCode != http.StatusOK {
		t.Fatalf("POST defi/action/preview (pre-launch) failed: %d %s", preLaunchResp.StatusCode, rawPreLaunch)
	}
	var preLaunchPrev SolanaDeFiActionPreview
	if err := json.Unmarshal(rawPreLaunch, &preLaunchPrev); err != nil || !preLaunchPrev.Pool.PreviewOnly || preLaunchPrev.Pool.APY != 0 {
		t.Fatalf("expected previewOnly=true and APY=0 for pre-launch meteora-wensat-sol, got %+v", preLaunchPrev)
	}

	// 5. GET wallet DeFi positions succeeds cleanly.
	posResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/"+wWrap.Wallet.ID+"/defi/positions", ts.URL, token, csrf, "", "application/json")
	rawPos, _ := io.ReadAll(posResp.Body)
	posResp.Body.Close()
	if posResp.StatusCode != http.StatusOK {
		t.Fatalf("GET wallets/:id/defi/positions failed: %d %s", posResp.StatusCode, rawPos)
	}

	// 6. Frozen wallet MUST block DeFi action preview.
	svc, _ := s.custodyBackend()
	_, _ = svc.SetFreeze(t.Context(), wWrap.Wallet.ID, true, "frozen test", "owner")
	frozenResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/solana/defi/action/preview", ts.URL, token, csrf, `{
		"walletId": "`+wWrap.Wallet.ID+`",
		"poolId": "jito-jitosol-lst",
		"action": "stake_lst",
		"amountHuman": "2.0"
	}`, "application/json")
	frozenResp.Body.Close()
	if frozenResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when previewing DeFi action on frozen wallet, got %d", frozenResp.StatusCode)
	}
}
