package core

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/custody"
)

func TestWave3SolanaBridgeAndPrivateSendFixtureAndGuards(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	st.providerFixture = true
	ctx := context.Background()

	svc, err := st.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	trader, err := svc.CreateNativeWallet(ctx, "Wave3 Trader", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatalf("CreateNativeWallet trader: %v", err)
	}
	vault, err := svc.CreateNativeWallet(ctx, "Wave3 Vault", custody.RoleVault, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatalf("CreateNativeWallet vault: %v", err)
	}

	bQuote, err := st.QuoteSolanaBridge(ctx, SolanaBridgeQuoteRequest{
		SourceWalletID:     trader.ID,
		SourceAsset:        "SOL",
		AmountHuman:        "0.5",
		DestinationChain:   "base",
		DestinationAddress: "0x1111111111111111111111111111111111111111",
		Provider:           "relay",
	})
	if err != nil {
		t.Fatalf("QuoteSolanaBridge: %v", err)
	}
	if !bQuote.DepositReady || bQuote.DestinationChain != "base" || bQuote.DepositAddress == "" {
		t.Fatalf("unexpected bridge quote: %+v", bQuote)
	}

	if _, err := st.PrepareSolanaBridge(ctx, SolanaBridgePrepareRequest{
		SourceWalletID:     vault.ID,
		SourceAsset:        "SOL",
		AmountHuman:        "0.5",
		DestinationChain:   "base",
		DestinationAddress: bQuote.DestinationAddress,
		DepositAddress:     bQuote.DepositAddress,
	}); err == nil {
		t.Fatalf("expected vault wallet to be denied for bridge deposit")
	}

	if _, err := st.QuoteSolanaBridge(ctx, SolanaBridgeQuoteRequest{
		SourceWalletID:     trader.ID,
		SourceAsset:        "SOL",
		AmountHuman:        "0.5",
		DestinationChain:   "unknown-chain",
		DestinationAddress: "0x1111111111111111111111111111111111111111",
	}); err == nil {
		t.Fatalf("expected invalid destinationChain to fail")
	}

	zecQuote, err := st.QuoteSolanaBridge(ctx, SolanaBridgeQuoteRequest{
		SourceWalletID:     trader.ID,
		SourceAsset:        "SOL",
		AmountHuman:        "0.5",
		DestinationChain:   "zcash",
		DestinationAddress: "t1Rv4exT7bqhZqi2j7xz8bUHDMxwosrjADU",
		Provider:           "near_intents",
	})
	if err != nil {
		t.Fatalf("QuoteSolanaBridge(zcash): %v", err)
	}
	if !zecQuote.DepositReady || zecQuote.Provider != "near_intents" || zecQuote.ReceiveSymbol != "ZEC" {
		t.Fatalf("unexpected zcash bridge quote: %+v", zecQuote)
	}

	btcQuote, err := st.QuoteSolanaBridge(ctx, SolanaBridgeQuoteRequest{
		SourceWalletID:     trader.ID,
		SourceAsset:        "USDC",
		AmountHuman:        "25",
		DestinationChain:   "bitcoin",
		DestinationAddress: "bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4",
	})
	if err != nil {
		t.Fatalf("QuoteSolanaBridge(bitcoin): %v", err)
	}
	if !btcQuote.DepositReady || btcQuote.Provider != "near_intents" || btcQuote.ReceiveSymbol != "BTC" {
		t.Fatalf("unexpected bitcoin bridge quote: %+v", btcQuote)
	}

	pQuote, err := st.QuotePrivateSend(ctx, PrivateSendQuoteRequest{
		SourceWalletID:   trader.ID,
		Asset:            "SOL",
		AmountHuman:      "0.5",
		RecipientAddress: trader.PublicKey,
		Provider:         "near_intents",
	})
	if err != nil {
		t.Fatalf("QuotePrivateSend: %v", err)
	}
	if pQuote.Provider != "near_intents" || pQuote.Layer != "1Click" || !pQuote.DepositReady || pQuote.DepositAddress == "" || pQuote.PlatformFeeBps != 35 || pQuote.NeedsAPIKey {
		t.Fatalf("unexpected private send quote: %+v", pQuote)
	}

	if _, err := st.PreparePrivateSend(ctx, PrivateSendPrepareRequest{
		SourceWalletID:   vault.ID,
		Asset:            "SOL",
		AmountHuman:      "0.5",
		RecipientAddress: trader.PublicKey,
		DepositAddress:   pQuote.DepositAddress,
	}); err == nil {
		t.Fatalf("expected vault wallet to be denied for Private Send")
	}

	quotas, err := st.ListServiceQuotas(ctx)
	if err != nil {
		t.Fatalf("ListServiceQuotas: %v", err)
	}
	foundNearIntents := false
	for _, q := range quotas {
		if q.ServiceID == "near_intents" {
			foundNearIntents = true
			if q.CreditsToday < 1 || q.BySource["private-send"] < 1 {
				t.Fatalf("expected near_intents private-send usage >= 1, got %+v", q)
			}
		}
	}
	if !foundNearIntents {
		t.Fatalf("near_intents rule missing from service quotas")
	}

	// Private Deposit fixture quote + HTTP status route.
	depQuote, err := st.QuotePrivateDeposit(ctx, PrivateDepositQuoteRequest{
		TargetChain:   "solana",
		TargetAsset:   "SOL",
		TargetAddress: trader.PublicKey,
		SourceChain:   "zcash",
		SourceAsset:   "ZEC",
		AmountHuman:   "0.25",
		RefundAddress: "t1Rv4exT7bqhZqi2j7xz8bUHDMxwosrjADU",
	})
	if err != nil {
		t.Fatalf("QuotePrivateDeposit(zec->sol): %v", err)
	}
	if depQuote.Provider != "near_intents" || !strings.HasPrefix(depQuote.DepositAddress, "t1") || depQuote.PlatformFeeBps != 35 {
		t.Fatalf("unexpected private deposit quote: %+v", depQuote)
	}
	if _, err := st.QuotePrivateDeposit(ctx, PrivateDepositQuoteRequest{
		TargetChain:   "solana",
		TargetAsset:   "SOL",
		TargetAddress: trader.PublicKey,
		SourceChain:   "zcash",
		SourceAsset:   "ZEC",
		AmountHuman:   "0.25",
	}); err == nil {
		t.Fatalf("expected missing Zcash refundAddress to fail for cross-chain private deposit")
	}
	depSt, err := st.FetchNearIntentsStatus(ctx, depQuote.DepositAddress)
	if err != nil || depSt.Status != "PENDING_DEPOSIT" {
		t.Fatalf("FetchNearIntentsStatus fixture: st=%+v err=%v", depSt, err)
	}

	// Verify non-fixture deposit binding enforcement rejects unverified deposit address.
	st.providerFixture = false
	if _, err := st.PrepareSolanaBridge(ctx, SolanaBridgePrepareRequest{
		SourceWalletID:     trader.ID,
		SourceAsset:        "SOL",
		AmountHuman:        "0.5",
		DestinationChain:   "base",
		DestinationAddress: "0x1111111111111111111111111111111111111111",
		DepositAddress:     "11111111111111111111111111111111",
	}); err == nil {
		t.Fatalf("expected unverified bridge depositAddress to be rejected in non-fixture mode")
	}
	if _, err := st.PreparePrivateSend(ctx, PrivateSendPrepareRequest{
		SourceWalletID:   trader.ID,
		Asset:            "SOL",
		AmountHuman:      "0.5",
		RecipientAddress: trader.PublicKey,
		DepositAddress:   "11111111111111111111111111111111",
	}); err == nil {
		t.Fatalf("expected unverified PAL depositAddress to be rejected in non-fixture mode")
	}
}

func TestWave3WatchlistBatchImportAndCheckAlerts(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	st.providerFixture = true
	ctx := context.Background()

	autoSvc, err := st.automationService()
	if err != nil {
		t.Fatalf("automationService: %v", err)
	}

	batchRaw := `
# comment line should be ignored
7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp, Alpha Miner
0x1111111111111111111111111111111111111111 # Main EVM Treasury
evm,0x1111111111111111111111111111111111111111,Duplicate EVM
bad-address-line
`
	res, err := st.BatchImportWatchedWallets(ctx, WatchedWalletBatchRequest{RawText: batchRaw})
	if err != nil {
		t.Fatalf("BatchImportWatchedWallets: %v", err)
	}
	if res.Added != 2 || res.Skipped != 1 || len(res.Errors) != 1 || len(res.Items) != 2 {
		t.Fatalf("unexpected batch result: added=%d skipped=%d errs=%v len=%d", res.Added, res.Skipped, res.Errors, len(res.Items))
	}

	chk, err := st.CheckWatchedWallets(ctx, nil)
	if err != nil {
		t.Fatalf("CheckWatchedWallets: %v", err)
	}
	if chk.Checked != 2 || len(chk.Events) != 2 {
		t.Fatalf("expected 2 checked & 2 fixture watch events, got %+v", chk)
	}

	ntfPage, err := autoSvc.ListNotifications(ctx, automation.NotificationFilter{Source: automation.SourceWallets, Limit: 20})
	if err != nil {
		t.Fatalf("ListNotifications: %v", err)
	}
	watchAlerts := 0
	for _, n := range ntfPage.Notifications {
		if n.Source == automation.SourceWallets && n.EventKey == "watch" {
			watchAlerts++
		}
	}
	if watchAlerts < 2 {
		t.Fatalf("expected >= 2 wallet watch notifications, got %d", watchAlerts)
	}

	ts, token, csrf := startV2HTTPTestServer(t, st)
	targetID := res.Items[0].ID

	patchBody, _ := json.Marshal(map[string]any{"alertsEnabled": false, "label": "Renamed Watch"})
	patchResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/wallets/watch/"+targetID, ts.URL, token, csrf, string(patchBody), "application/json")
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH watch status %d", patchResp.StatusCode)
	}

	delResp := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/wallets/watch/"+targetID, ts.URL, token, csrf, "", "application/json")
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE watch status %d", delResp.StatusCode)
	}

	rem, err := st.ListWatchedWallets(ctx)
	if err != nil || len(rem) != 1 {
		t.Fatalf("expected 1 watched wallet remaining, got len=%d err=%v", len(rem), err)
	}
}

func TestWave4RenameRocketXConfigAndHyperliquidWatch(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	st.providerFixture = true
	ctx := context.Background()

	svc, err := st.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	solW, err := svc.CreateNativeWallet(ctx, "Orig Sol", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	evmW, err := svc.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{
		Name: "Orig EVM",
		Role: custody.EVMRoleTrading,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet: %v", err)
	}

	ts, token, csrf := startV2HTTPTestServer(t, st)

	// 1. Solana wallet rename via PATCH
	solPatchBody, _ := json.Marshal(map[string]any{"name": "Desk Alpha"})
	solResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/wallets/"+solW.ID, ts.URL, token, csrf, string(solPatchBody), "application/json")
	if solResp.StatusCode != http.StatusOK {
		solResp.Body.Close()
		t.Fatalf("PATCH /api/v1/wallets/%s status %d", solW.ID, solResp.StatusCode)
	}
	var solOut struct {
		Wallet custody.WalletPublic `json:"wallet"`
	}
	_ = json.NewDecoder(solResp.Body).Decode(&solOut)
	solResp.Body.Close()
	if solOut.Wallet.Name != "Desk Alpha" || solOut.Wallet.Handle != solW.Handle || solOut.Wallet.Policy.PolicyHash != solW.Policy.PolicyHash {
		t.Fatalf("unexpected Solana rename result: %+v", solOut.Wallet)
	}

	// Empty name rejected
	badSolBody, _ := json.Marshal(map[string]any{"name": "   "})
	badSolResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/wallets/"+solW.ID, ts.URL, token, csrf, string(badSolBody), "application/json")
	badSolResp.Body.Close()
	if badSolResp.StatusCode == http.StatusOK {
		t.Fatalf("expected non-200 for blank Solana rename")
	}

	// 2. EVM wallet rename via PATCH
	evmPatchBody, _ := json.Marshal(map[string]any{"name": "Arbitrum Desk"})
	evmResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/evm/wallets/"+evmW.ID, ts.URL, token, csrf, string(evmPatchBody), "application/json")
	if evmResp.StatusCode != http.StatusOK {
		evmResp.Body.Close()
		t.Fatalf("PATCH /api/v1/evm/wallets/%s status %d", evmW.ID, evmResp.StatusCode)
	}
	var evmOut struct {
		Wallet custody.EVMWalletPublic `json:"wallet"`
	}
	_ = json.NewDecoder(evmResp.Body).Decode(&evmOut)
	evmResp.Body.Close()
	if evmOut.Wallet.Name != "Arbitrum Desk" || evmOut.Wallet.Address != evmW.Address {
		t.Fatalf("unexpected EVM rename result: %+v", evmOut.Wallet)
	}

	// 3. RocketX Private Send config GET / PUT + clean warning without raw env var
	cfgGet := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/private-send/config", ts.URL, token, csrf, "", "application/json")
	if cfgGet.StatusCode != http.StatusOK {
		cfgGet.Body.Close()
		t.Fatalf("GET private-send/config status %d", cfgGet.StatusCode)
	}
	var cfgResp PrivateSendConfigResponse
	_ = json.NewDecoder(cfgGet.Body).Decode(&cfgResp)
	cfgGet.Body.Close()
	if cfgResp.HasAPIKey {
		t.Fatalf("expected HasAPIKey=false initially, got %+v", cfgResp)
	}

	saveKeyBody, _ := json.Marshal(map[string]any{"apiKey": "rkx_live_secret_123456"})
	cfgPut := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/wallets/private-send/config", ts.URL, token, csrf, string(saveKeyBody), "application/json")
	if cfgPut.StatusCode != http.StatusOK {
		cfgPut.Body.Close()
		t.Fatalf("PUT private-send/config status %d", cfgPut.StatusCode)
	}
	_ = json.NewDecoder(cfgPut.Body).Decode(&cfgResp)
	cfgPut.Body.Close()
	if !cfgResp.HasAPIKey || cfgResp.Source != "user" || cfgResp.MaskedAPIKey == "" || strings.Contains(cfgResp.MaskedAPIKey, "secret_123456") {
		t.Fatalf("unexpected saved RocketX config: %+v", cfgResp)
	}
	fi, statErr := os.Stat(st.rocketxConfigPath())
	if statErr != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0o600 rocketx-config.json, got err=%v mode=%v", statErr, fi.Mode().Perm())
	}

	// Verify non-fixture QuotePrivateSend warning does not prompt for user API key or leak env var
	noFixture := fixtureStore(t)
	noFixture.providerFixture = false
	pq, pErr := noFixture.QuotePrivateSend(ctx, PrivateSendQuoteRequest{
		Asset:            "SOL",
		AmountHuman:      "1.5",
		RecipientAddress: solW.PublicKey,
		Provider:         "near_intents",
	})
	if pErr != nil {
		t.Fatalf("QuotePrivateSend non-fixture: %v", pErr)
	}
	if pq.DepositReady || pq.NeedsAPIKey || strings.Contains(pq.Warning, "FASED_ROCKETX_API_KEY") || strings.Contains(pq.Warning, "RocketX API key") || !strings.Contains(pq.Warning, "Private Send routing is temporarily unavailable") {
		t.Fatalf("unexpected warning string: %q", pq.Warning)
	}

	// Verify HTTP routes for private-deposit/quote and private-deposit/status.
	pdBody, _ := json.Marshal(PrivateDepositQuoteRequest{
		TargetChain:   "solana",
		TargetAsset:   "USDC",
		TargetAddress: solW.PublicKey,
		SourceChain:   "solana",
		SourceAsset:   "SOL",
		AmountHuman:   "0.5",
	})
	pdResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/private-deposit/quote", ts.URL, token, csrf, string(pdBody), "application/json")
	if pdResp.StatusCode != http.StatusOK {
		pdResp.Body.Close()
		t.Fatalf("POST private-deposit/quote status %d", pdResp.StatusCode)
	}
	var pdOut PrivateDepositQuoteResponse
	_ = json.NewDecoder(pdResp.Body).Decode(&pdOut)
	pdResp.Body.Close()
	if pdOut.DepositAddress == "" || pdOut.Provider != "near_intents" {
		t.Fatalf("unexpected private-deposit/quote response: %+v", pdOut)
	}
	stResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/private-deposit/status?depositAddress="+pdOut.DepositAddress, ts.URL, token, csrf, "", "application/json")
	if stResp.StatusCode != http.StatusOK {
		stResp.Body.Close()
		t.Fatalf("GET private-deposit/status status %d", stResp.StatusCode)
	}
	var stOut NearIntentsStatusResponse
	_ = json.NewDecoder(stResp.Body).Decode(&stOut)
	stResp.Body.Close()
	if stOut.Status != "PENDING_DEPOSIT" || stOut.DepositAddress != pdOut.DepositAddress {
		t.Fatalf("unexpected private-deposit/status response: %+v", stOut)
	}

	// Clear saved key
	clearBody, _ := json.Marshal(map[string]any{"apiKey": ""})
	cfgClr := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/wallets/private-send/config", ts.URL, token, csrf, string(clearBody), "application/json")
	_ = json.NewDecoder(cfgClr.Body).Decode(&cfgResp)
	cfgClr.Body.Close()
	if cfgResp.HasAPIKey {
		t.Fatalf("expected HasAPIKey=false after clear, got %+v", cfgResp)
	}

	// 4. Hyperliquid Watch support + batch import + CheckWatchedWallets
	hlBatch, bErr := st.BatchImportWatchedWallets(ctx, WatchedWalletBatchRequest{
		RawText: "hyperliquid,0x2222222222222222222222222222222222222222,HL Whale\n",
	})
	if bErr != nil || hlBatch.Added != 1 || hlBatch.Items[0].Chain != "hyperliquid" {
		t.Fatalf("Hyperliquid batch import failed: res=%+v err=%v", hlBatch, bErr)
	}
	chk, cErr := st.CheckWatchedWallets(ctx, []string{hlBatch.Items[0].ID})
	if cErr != nil || chk.Checked != 1 {
		t.Fatalf("CheckWatchedWallets(hyperliquid): chk=%+v err=%v", chk, cErr)
	}
	list, _ := st.ListWatchedWallets(ctx)
	if len(list) != 1 || !strings.Contains(list[0].LastEventSummary, "BTC") || list[0].LastBalanceNative != "12500.00" {
		t.Fatalf("expected Hyperliquid summary/balance updated, got %+v", list)
	}
}

func TestWave5ClusterRenameEngineQuotasAndJupiterConfig(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	ctx := context.Background()
	ts, token, csrf := startV2HTTPTestServer(t, st)

	// 1. Create Cluster + Rename via PATCH /api/v1/wallets/clusters/:id
	createReq, _ := json.Marshal(map[string]any{
		"name":   "Swarm Alpha",
		"role":   custody.RoleTrading,
		"count":  2,
		"rpcUrl": custody.OfficialDevnetRPC,
	})
	cResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/clusters/create", ts.URL, token, csrf, string(createReq), "application/json")
	if cResp.StatusCode != http.StatusCreated {
		cResp.Body.Close()
		t.Fatalf("POST clusters/create status %d", cResp.StatusCode)
	}
	var cData struct {
		Cluster WalletCluster `json:"cluster"`
	}
	_ = json.NewDecoder(cResp.Body).Decode(&cData)
	cResp.Body.Close()
	if cData.Cluster.ID == "" || cData.Cluster.Name != "Swarm Alpha" {
		t.Fatalf("unexpected cluster: %+v", cData.Cluster)
	}

	patchReq, _ := json.Marshal(map[string]any{"name": "Alpha Prime"})
	pResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/wallets/clusters/"+cData.Cluster.ID, ts.URL, token, csrf, string(patchReq), "application/json")
	if pResp.StatusCode != http.StatusOK {
		pResp.Body.Close()
		t.Fatalf("PATCH clusters rename status %d", pResp.StatusCode)
	}
	var pData struct {
		Cluster WalletCluster `json:"cluster"`
	}
	_ = json.NewDecoder(pResp.Body).Decode(&pData)
	pResp.Body.Close()
	if pData.Cluster.Name != "Alpha Prime" {
		t.Fatalf("expected renamed cluster 'Alpha Prime', got %q", pData.Cluster.Name)
	}

	// 2. Per-engine quota caps and paused engines
	if _, err := st.UpsertServiceQuota(ctx, ServiceQuotaRule{
		ServiceID:     "helius",
		Category:      "data_api",
		Label:         "Helius",
		PausedEngines: []string{"watch"},
		EngineLimits:  map[string]int64{"wallets": 2},
	}); err != nil {
		t.Fatalf("UpsertServiceQuota: %v", err)
	}
	if err := st.checkSolanaRPCQuota("mainnet.helius-rpc.com", "watch"); err == nil {
		t.Fatalf("expected paused watch engine to be blocked")
	}
	if err := st.checkSolanaRPCQuota("mainnet.helius-rpc.com", "getBalance"); err != nil {
		t.Fatalf("expected wallets/balance under cap to pass, got %v", err)
	}
	st.recordSolanaRPCUsage("mainnet.helius-rpc.com", "getBalance", 2)
	if err := st.checkSolanaRPCQuota("mainnet.helius-rpc.com", "getBalance"); err == nil {
		t.Fatalf("expected wallets engine cap (2/2) to block next balance call")
	}
	if err := st.checkSolanaRPCQuota("mainnet.helius-rpc.com", "wenMining"); err != nil {
		t.Fatalf("expected uncapped mine engine to stay allowed, got %v", err)
	}

	// 3. Jupiter API key GET / PUT (0o600 sealed)
	jGet := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/jupiter/config", ts.URL, token, csrf, "", "")
	var jCfg JupiterConfigResponse
	_ = json.NewDecoder(jGet.Body).Decode(&jCfg)
	jGet.Body.Close()
	if jCfg.HasAPIKey {
		t.Fatalf("expected empty jupiter config initially, got %+v", jCfg)
	}

	jPutBody, _ := json.Marshal(map[string]any{"apiKey": "jup_live_secret_987654"})
	jPut := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/wallets/jupiter/config", ts.URL, token, csrf, string(jPutBody), "application/json")
	if jPut.StatusCode != http.StatusOK {
		jPut.Body.Close()
		t.Fatalf("PUT jupiter/config status %d", jPut.StatusCode)
	}
	_ = json.NewDecoder(jPut.Body).Decode(&jCfg)
	jPut.Body.Close()
	if !jCfg.HasAPIKey || jCfg.Source != "user" || jCfg.MaskedAPIKey == "" || strings.Contains(jCfg.MaskedAPIKey, "secret_987654") {
		t.Fatalf("unexpected saved Jupiter config: %+v", jCfg)
	}
	jfi, jStatErr := os.Stat(st.jupiterConfigPath())
	if jStatErr != nil || jfi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0o600 jupiter-config.json, got err=%v mode=%v", jStatErr, jfi.Mode().Perm())
	}

	// Clear Jupiter API key
	jClrBody, _ := json.Marshal(map[string]any{"apiKey": ""})
	jClr := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/wallets/jupiter/config", ts.URL, token, csrf, string(jClrBody), "application/json")
	_ = json.NewDecoder(jClr.Body).Decode(&jCfg)
	jClr.Body.Close()
	if jCfg.HasAPIKey {
		t.Fatalf("expected HasAPIKey=false after Jupiter clear, got %+v", jCfg)
	}
}

func TestP0BridgePALNaNAndSingleUseGuards(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	st.providerFixture = true
	ctx := context.Background()

	svc, err := st.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	trader, err := svc.CreateNativeWallet(ctx, "Bridge Trader", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}

	// 1. NaN/Inf amounts rejected across Bridge & Private Send.
	for _, badAmt := range []string{"NaN", "Inf", "+Inf", "-1", "0"} {
		if _, qErr := st.QuoteSolanaBridge(ctx, SolanaBridgeQuoteRequest{
			SourceWalletID:     trader.ID,
			SourceAsset:        "SOL",
			AmountHuman:        badAmt,
			DestinationChain:   "base",
			DestinationAddress: "0x1111111111111111111111111111111111111111",
		}); qErr == nil {
			t.Fatalf("expected QuoteSolanaBridge to reject %q", badAmt)
		}
		if _, pErr := st.QuotePrivateSend(ctx, PrivateSendQuoteRequest{
			SourceWalletID:   trader.ID,
			Asset:            "SOL",
			AmountHuman:      badAmt,
			RecipientAddress: trader.PublicKey,
		}); pErr == nil {
			t.Fatalf("expected QuotePrivateSend to reject %q", badAmt)
		}
	}

	// 2. HyperCore / HyperEVM reject LI.FI (no silent ARB fallback), and HyperEVM native symbol is HYPE.
	for _, slug := range []string{"hypercore", "hyperevm"} {
		if _, lErr := st.QuoteSolanaBridge(ctx, SolanaBridgeQuoteRequest{
			SourceWalletID:     trader.ID,
			SourceAsset:        "SOL",
			AmountHuman:        "0.5",
			DestinationChain:   slug,
			DestinationAddress: "0x1111111111111111111111111111111111111111",
			Provider:           "lifi",
		}); lErr == nil {
			t.Fatalf("expected LI.FI rejection on %s", slug)
		}
	}
	hypeQuote, hErr := st.QuoteSolanaBridge(ctx, SolanaBridgeQuoteRequest{
		SourceWalletID:     trader.ID,
		SourceAsset:        "SOL",
		AmountHuman:        "0.5",
		DestinationChain:   "hyperevm",
		DestinationAddress: "0x1111111111111111111111111111111111111111",
		Provider:           "relay",
	})
	if hErr != nil || hypeQuote.ReceiveSymbol != "HYPE" {
		t.Fatalf("expected hyperevm HYPE symbol, got %+v err=%v", hypeQuote, hErr)
	}

	// 3. Non-fixture NEAR Intents 1Click Private Send works with zero API key, sends appFees + User-Agent, and deposit is single-use.
	stLive := fixtureStore(t)
	stLive.providerFixture = false
	depWallet := "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin"
	var sawQuote bool
	var sawBridgeQuote bool
	var expectedRecipient string
	stLive.marketDataTransport = roundTripFuncCore(func(r *http.Request) (*http.Response, error) {
		u := r.URL.String()
		if strings.Contains(u, "mainnet-beta.solana.com") {
			body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": custody.SolanaMainnetGenesis})
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}, nil
		}
		if r.URL.Hostname() == "1click.chaindefuser.com" && r.URL.Path == "/v0/quote" {
			if r.Header.Get("User-Agent") != nearIntentsUserAgent {
				t.Fatalf("expected User-Agent=%q, got %q", nearIntentsUserAgent, r.Header.Get("User-Agent"))
			}
			raw, _ := io.ReadAll(r.Body)
			var reqBody map[string]any
			_ = json.Unmarshal(raw, &reqBody)
			if reqBody["destinationAsset"] == "nep141:zec.omft.near" {
				sawBridgeQuote = true
				body, _ := json.Marshal(map[string]any{
					"quote": map[string]any{
						"depositAddress":     depWallet,
						"amountInFormatted":  "0.5",
						"amountOutFormatted": "0.149",
						"amountInUsd":        "75.00",
						"amountOutUsd":       "74.60",
						"timeEstimate":       24,
					},
				})
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}, nil
			}
			if reqBody["recipient"] != expectedRecipient {
				t.Fatalf("expected /v0/quote recipient=%s, got %s", expectedRecipient, raw)
			}
			sawQuote = true
			body, _ := json.Marshal(map[string]any{
				"quote": map[string]any{
					"depositAddress":     depWallet,
					"amountInFormatted":  "0.5",
					"amountOutFormatted": "0.4978",
					"amountInUsd":        "75.00",
					"amountOutUsd":       "74.67",
					"timeEstimate":       18,
				},
			})
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}, nil
		}
		return &http.Response{StatusCode: 404, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})
	liveSvc, err := stLive.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	liveTrader, err := liveSvc.CreateNativeWallet(ctx, "Live NI Trader", custody.RoleTrading, custody.OfficialMainnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	expectedRecipient = liveTrader.PublicKey
	pq, pqErr := stLive.QuotePrivateSend(ctx, PrivateSendQuoteRequest{
		SourceWalletID:   liveTrader.ID,
		Asset:            "SOL",
		AmountHuman:      "0.5",
		RecipientAddress: liveTrader.PublicKey,
		Provider:         "near_intents",
	})
	if pqErr != nil || !pq.DepositReady || pq.DepositAddress != depWallet || !sawQuote || pq.NeedsAPIKey || pq.Provider != "near_intents" {
		t.Fatalf("expected recipient-bound NEAR Intents /v0/quote, got %+v err=%v sawQuote=%v", pq, pqErr, sawQuote)
	}
	// Mismatched amount rejected:
	if consumeVerifiedPrivateSendDeposit(liveTrader.PublicKey, "SOL|0.9", liveTrader.PublicKey, depWallet) {
		t.Fatalf("expected mismatched amount deposit check to fail")
	}
	// Exact single-use succeeds once, replay fails:
	if !consumeVerifiedPrivateSendDeposit(liveTrader.PublicKey, "SOL|0.5", liveTrader.PublicKey, depWallet) {
		t.Fatalf("expected first single-use consumption to succeed")
	}
	if consumeVerifiedPrivateSendDeposit(liveTrader.PublicKey, "SOL|0.5", liveTrader.PublicKey, depWallet) {
		t.Fatalf("expected replay consumption to fail")
	}

	// Non-fixture Solana -> Zcash bridge quote via NEAR Intents binds single-use deposit address too.
	zecLive, zErr := stLive.QuoteSolanaBridge(ctx, SolanaBridgeQuoteRequest{
		SourceWalletID:     liveTrader.ID,
		SourceAsset:        "SOL",
		AmountHuman:        "0.5",
		DestinationChain:   "zcash",
		DestinationAddress: "t1Rv4exT7bqhZqi2j7xz8bUHDMxwosrjADU",
		Provider:           "near_intents",
	})
	if zErr != nil || !zecLive.DepositReady || zecLive.DepositAddress != depWallet || !sawBridgeQuote {
		t.Fatalf("expected NEAR Intents Zcash bridge quote, got %+v err=%v sawBridge=%v", zecLive, zErr, sawBridgeQuote)
	}
	if !consumeVerifiedBridgeDeposit(liveTrader.PublicKey, "SOL|near_intents|0.5", "zcash:t1Rv4exT7bqhZqi2j7xz8bUHDMxwosrjADU", depWallet) {
		t.Fatalf("expected verified NEAR Intents bridge deposit to consume once")
	}
	if consumeVerifiedBridgeDeposit(liveTrader.PublicKey, "SOL|near_intents|0.5", "zcash:t1Rv4exT7bqhZqi2j7xz8bUHDMxwosrjADU", depWallet) {
		t.Fatalf("expected verified NEAR Intents bridge deposit replay to fail")
	}
}

func TestP2WatchlistBigIntEthQuotaNoAmplifyAndConcurrentSave(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := fixtureStore(t)
	st.providerFixture = false

	var individualFallbacks int
	st.marketDataTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var raw []byte
		if r.Body != nil {
			raw, _ = io.ReadAll(r.Body)
		}
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		switch req.Method {
		case "eth_getBalance":
			// 500 ETH = 500 * 1e18 wei = 0x1b1ae4d6e2ef500000 (exceeds uint64 max ~18.44 ETH)
			body := `{"jsonrpc":"2.0","id":1,"result":"0x1b1ae4d6e2ef500000"}`
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		case "getMultipleAccounts":
			return &http.Response{StatusCode: 429, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"error":"rate limited"}`))}, nil
		case "getBalance", "getSignaturesForAddress":
			individualFallbacks++
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"value":0}}`))}, nil
		default:
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
	})

	bal, _, pErr := st.probeEVMWatchState(ctx, "0x1111111111111111111111111111111111111111")
	if pErr != nil || bal != "500.0000" {
		t.Fatalf("expected big.Int EVM balance 500.0000, got bal=%q err=%v", bal, pErr)
	}

	if _, err := st.AddWatchedWallet(ctx, WatchedWalletInput{
		Chain:   "solana",
		Address: "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp",
		Label:   "Watch Whale",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CheckWatchedWallets(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if individualFallbacks != 0 {
		t.Fatalf("expected 0 individual getBalance/getSignaturesForAddress fallbacks on 429 batch failure, got %d", individualFallbacks)
	}
}

func TestP4ResolveTargetWalletsEmptyFilterNeverSelectsVaults(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := fixtureStore(t)
	svc, err := st.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	trader, err := svc.CreateNativeWallet(ctx, "P4 Trader", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	vault, err := svc.CreateNativeWallet(ctx, "P4 Vault", custody.RoleVault, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	_ = vault
	emptyCluster := WalletCluster{
		ID:        "cl-empty",
		Name:      "Empty Cluster",
		Role:      custody.RoleTrading,
		WalletIDs: []string{},
		CreatedAt: 1,
		UpdatedAt: 1,
	}
	walletClustersMu.Lock()
	_ = st.saveWalletClustersLocked([]WalletCluster{emptyCluster})
	walletClustersMu.Unlock()

	allW, err := svc.ListWallets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := st.resolveTargetWallets(ctx, "", []string{""}, allW); err != nil || len(res) != 0 {
		t.Fatalf("expected 0 wallets for explicitIDs=[\"\"], got %d (err=%v)", len(res), err)
	}
	if res, err := st.resolveTargetWallets(ctx, emptyCluster.ID, nil, allW); err != nil || len(res) != 0 {
		t.Fatalf("expected 0 wallets for empty cluster, got %d (err=%v)", len(res), err)
	}
	if res, err := st.resolveTargetWallets(ctx, "", nil, allW); err != nil || len(res) != 1 || res[0].ID != trader.ID {
		t.Fatalf("expected implicitAll to select only non-vault trader %q, got %+v (err=%v)", trader.ID, res, err)
	}
}

func TestP4HeliusAdminProjectsConcurrentAndPausedQuotaBlocks(t *testing.T) {
	ctx := context.Background()
	st := fixtureStore(t)
	st.providerFixture = true

	// 1. Two projects sharing identical masked prefix/suffix MUST both persist concurrently without collision.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := st.UpsertHeliusProject("proj-a", "Node A", "abcd-1111-wxyz", "helius-key-aaaa1111", 20); err != nil {
				t.Errorf("UpsertHeliusProject A: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := st.UpsertHeliusProject("proj-b", "Node B", "abcd-2222-wxyz", "helius-key-bbbb2222", 20); err != nil {
				t.Errorf("UpsertHeliusProject B: %v", err)
			}
		}()
		_ = st.FetchHeliusAdminUsage(ctx)
	}
	wg.Wait()
	rep := st.FetchHeliusAdminUsage(ctx)
	if len(rep.Projects) != 2 {
		t.Fatalf("expected 2 distinct Helius projects sharing mask, got %+v", rep.Projects)
	}

	// 2. Paused=true with FailClosed=false MUST block checkSolanaRPCQuota.
	if _, err := st.UpsertServiceQuota(ctx, ServiceQuotaRule{
		ServiceID:  "helius",
		Paused:     true,
		FailClosed: false,
	}); err != nil {
		t.Fatalf("UpsertServiceQuota: %v", err)
	}
	if qErr := st.checkSolanaRPCQuota("https://mainnet.helius-rpc.com", "getAssetsByOwner"); qErr == nil || !strings.Contains(strings.ToLower(qErr.Error()), "paused") {
		t.Fatalf("expected paused Helius quota to block even with FailClosed=false, got %v", qErr)
	}
}
