package core

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
)

func genSolanaPubBase58(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return onchain.Base58(pub)
}

func TestWave7AddressBookAndAntiPoisoningSpoofDetection(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. Add verified Solana vault & EVM Hyperliquid addresses.
	solAddr := "So11111111111111111111111111111111111111112"
	evmAddr := "0xabcd1234567890abcdef1234567890abcd1234ef"

	resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/address-book", ts.URL, token, csrf,
		`{"label":"@ledger-vault","address":"`+solAddr+`","chain":"solana","category":"vault","verified":true}`,
		"application/json",
	)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST address-book solana failed: %d %s", resp.StatusCode, raw)
	}
	var saved struct {
		Entry AddressBookEntry `json:"entry"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil || saved.Entry.ID == "" {
		t.Fatalf("unexpected address-book response: %s", raw)
	}

	respEVM := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/address-book", ts.URL, token, csrf,
		`{"label":"@hl-main","address":"`+evmAddr+`","chain":"hyperliquid","category":"exchange","verified":true}`,
		"application/json",
	)
	rawEVM, _ := io.ReadAll(respEVM.Body)
	respEVM.Body.Close()
	if respEVM.StatusCode != http.StatusCreated {
		t.Fatalf("POST address-book evm failed: %d %s", respEVM.StatusCode, rawEVM)
	}

	// 2. Exact match check -> Known = true, IsSpoof = false.
	checkKnown := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/address-book/check", ts.URL, token, csrf,
		`{"address":"`+solAddr+`"}`, "application/json",
	)
	rawCK, _ := io.ReadAll(checkKnown.Body)
	checkKnown.Body.Close()
	var ck AddressPoisoningCheck
	if err := json.Unmarshal(rawCK, &ck); err != nil || !ck.Known || ck.KnownLabel != "@ledger-vault" || ck.IsSpoof {
		t.Fatalf("expected known match, got %+v (%s)", ck, rawCK)
	}

	// 3. Lookalike spoof (same first 4 & last 4 chars, different middle) -> IsSpoof = true!
	solSpoof := "So11999999999999999999999999999999999991112"
	checkSpoof := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/address-book/check", ts.URL, token, csrf,
		`{"address":"`+solSpoof+`"}`, "application/json",
	)
	rawCS, _ := io.ReadAll(checkSpoof.Body)
	checkSpoof.Body.Close()
	var cs AddressPoisoningCheck
	if err := json.Unmarshal(rawCS, &cs); err != nil || !cs.IsSpoof || cs.SpoofMatchedLabel != "@ledger-vault" || cs.Warning == "" {
		t.Fatalf("expected Solana address-poisoning spoof detection, got %+v (%s)", cs, rawCS)
	}

	evmSpoof := "0xabcd0000000000000000000000000000000034ef"
	checkEVMSpoof := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/address-book/check", ts.URL, token, csrf,
		`{"address":"`+evmSpoof+`"}`, "application/json",
	)
	rawES, _ := io.ReadAll(checkEVMSpoof.Body)
	checkEVMSpoof.Body.Close()
	var es AddressPoisoningCheck
	if err := json.Unmarshal(rawES, &es); err != nil || !es.IsSpoof || es.SpoofMatchedLabel != "@hl-main" {
		t.Fatalf("expected EVM address-poisoning spoof detection, got %+v (%s)", es, rawES)
	}

	// 4. First-time external address (non-spoof) -> FirstTimeExternal = true, IsSpoof = false.
	fresh := genSolanaPubBase58(t)
	checkFresh := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/address-book/check", ts.URL, token, csrf,
		`{"address":"`+fresh+`"}`, "application/json",
	)
	rawCF, _ := io.ReadAll(checkFresh.Body)
	checkFresh.Body.Close()
	var cf AddressPoisoningCheck
	if err := json.Unmarshal(rawCF, &cf); err != nil || cf.Known || !cf.FirstTimeExternal || cf.IsSpoof {
		t.Fatalf("expected clean first-time external result, got %+v (%s)", cf, rawCF)
	}

	// 5. Delete entry & confirm removed.
	delResp := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/wallets/address-book/"+saved.Entry.ID, ts.URL, token, csrf, "", "application/json")
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE address-book failed: %d", delResp.StatusCode)
	}
}

func TestWave7MultiVenueAccountsWithdrawalGuardAndHyperliquidBridge(t *testing.T) {
	t.Setenv("FASED_HL_BUILDER_ADDRESS", "0x1111111111111111111111111111111111111111")
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. Create Hyperliquid API Wallet -> builder fee payload included, agent private key NEVER leaked.
	hlResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, `{
		"name": "HL Perps Desk",
		"accountType": "hyperliquid_api",
		"venue": "hyperliquid",
		"network": "mainnet",
		"mainAddress": "0x2222222222222222222222222222222222222222",
		"agentAddress": "0xC96aAa54E2d44c299564da76e1cD3184A2386B8D",
		"agentPrivateKey": "0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef",
		"policy": {"approvalMode":"semi_auto","maxOrderUsd":1000,"maxDailyVolumeUsd":5000,"maxDailyLossUsd":250,"maxLeverage":5,"marginMode":"isolated","allowTasks":true}
	}`, "application/json")
	rawHL, _ := io.ReadAll(hlResp.Body)
	hlResp.Body.Close()
	if hlResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST hyperliquid venue failed: %d %s", hlResp.StatusCode, rawHL)
	}
	if strings.Contains(string(rawHL), "deadbeef") {
		t.Fatalf("SECURITY FAILURE: raw Hyperliquid agent private key leaked: %s", rawHL)
	}
	var hlOut struct {
		Account                  VenueAccountPublic `json:"account"`
		ApproveBuilderFeePayload map[string]any     `json:"approveBuilderFeePayload"`
	}
	if err := json.Unmarshal(rawHL, &hlOut); err != nil {
		t.Fatalf("decode HL account: %v", err)
	}
	if hlOut.Account.BuilderFeeRatePct != "0.03%" || hlOut.ApproveBuilderFeePayload == nil {
		t.Fatalf("expected 0.03%% builder fee and approve payload, got %+v", hlOut)
	}

	// 2. Hard security guard: CEX API key with withdrawalsEnabled=true MUST BE REJECTED for autonomous tasks!
	badCEX := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, `{
		"name": "Unsafe Binance",
		"accountType": "cex_api",
        "network": "mainnet",
		"venue": "binance",
		"apiKey": "bn_live_key_1234567890",
		"apiSecret": "bn_super_secret_0987654321",
		"withdrawalsEnabled": true,
		"policy": {"approvalMode":"bounded_auto","allowTasks":true}
	}`, "application/json")
	rawBad, _ := io.ReadAll(badCEX.Body)
	badCEX.Body.Close()
	if badCEX.StatusCode != http.StatusBadRequest || !strings.Contains(string(rawBad), "withdrawals") {
		t.Fatalf("expected 400 rejecting withdrawals-enabled autonomous CEX key, got %d %s", badCEX.StatusCode, rawBad)
	}

	// 3. Safe CEX API key (withdrawalsEnabled=false) succeeds and seals secrets cleanly.
	goodCEX := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, `{
		"name": "Kraken Spot",
		"accountType": "cex_api",
        "network": "mainnet",
		"venue": "kraken",
		"apiKey": "krk_public_abcd9876",
		"apiSecret": "krk_super_secret_never_return",
		"withdrawalsEnabled": false,
		"policy": {"approvalMode":"semi_auto","spotOnly":true,"maxOrderUsd":400,"allowTasks":true}
	}`, "application/json")
	rawGood, _ := io.ReadAll(goodCEX.Body)
	goodCEX.Body.Close()
	if goodCEX.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for safe CEX account, got %d %s", goodCEX.StatusCode, rawGood)
	}
	if strings.Contains(string(rawGood), "krk_super_secret_never_return") || strings.Contains(string(rawGood), "krk_public_abcd9876") {
		t.Fatalf("SECURITY FAILURE: raw CEX credentials leaked in response: %s", rawGood)
	}

	// 4. Patch venue policy + builderFeeApproved.
	patchResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/wallets/venues/"+hlOut.Account.ID, ts.URL, token, csrf, `{
		"policy": {"approvalMode":"semi_auto","maxOrderUsd":1500,"maxDailyVolumeUsd":8000,"maxDailyLossUsd":300,"maxLeverage":10,"marginMode":"isolated","allowTasks":true,"frozen":false},
		"builderFeeApproved": true
	}`, "application/json")
	rawPatch, _ := io.ReadAll(patchResp.Body)
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK || !strings.Contains(string(rawPatch), `"builderFeeApproved":true`) {
		t.Fatalf("PATCH venue policy failed: %d %s", patchResp.StatusCode, rawPatch)
	}

	// 5. Solana -> Hyperliquid USDC/SOL Funding Bridge Quote: rejects <$5, quotes 250 USDC cleanly.
	minErr := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/bridge/hyperliquid/quote", ts.URL, token, csrf, `{
		"sourceAsset":"USDC","amountHuman":"3.50","destination":"hypercore","destinationAddress":"0x2222222222222222222222222222222222222222"
	}`, "application/json")
	minErr.Body.Close()
	if minErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 below $5 minimum bridge deposit, got %d", minErr.StatusCode)
	}

	bridgeOK := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/bridge/hyperliquid/quote", ts.URL, token, csrf, `{
		"sourceAsset":"USDC","amountHuman":"250","destination":"hypercore","destinationAddress":"0x2222222222222222222222222222222222222222","provider":"relay"
	}`, "application/json")
	rawBridge, _ := io.ReadAll(bridgeOK.Body)
	bridgeOK.Body.Close()
	if bridgeOK.StatusCode != http.StatusOK {
		t.Fatalf("POST bridge quote failed: %d %s", bridgeOK.StatusCode, rawBridge)
	}
	var bq HyperliquidBridgeQuoteResponse
	if err := json.Unmarshal(rawBridge, &bq); err != nil || bq.ReceiveUSDC == "" || bq.MinDepositUSDC != 5.0 || bq.BuilderFeeRatePct != "0.03%" {
		t.Fatalf("unexpected bridge quote response: %+v (%s)", bq, rawBridge)
	}
}

func TestWave7ServiceQuotasRolloverAndEnforcement(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. Default quotas list includes AI providers and Data/RPC APIs.
	getResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/settings/service-quotas", ts.URL, token, csrf, "", "application/json")
	rawGet, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK || !strings.Contains(string(rawGet), `"openai"`) || !strings.Contains(string(rawGet), `"helius"`) {
		t.Fatalf("GET service-quotas failed: %d %s", getResp.StatusCode, rawGet)
	}

	// 2. Update OpenAI quota cap to $10/day with failover to Anthropic.
	putResp := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/settings/service-quotas", ts.URL, token, csrf, `{
		"serviceId":"openai","category":"ai_provider","label":"OpenAI","maxDailyUsd":10,"maxMonthlyUsd":100,"maxRequestsPerMin":30,"failoverService":"anthropic","failClosed":true,"paused":false
	}`, "application/json")
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT service-quotas failed: %d", putResp.StatusCode)
	}

	// 3. Spend $8.50 -> allowed, 80% warning active.
	rule, err := s.RecordServiceUsage(t.Context(), "openai", 8.50, 0)
	if err != nil || !rule.Warning80Pct {
		t.Fatalf("expected 80%% warning at $8.50/$10, got %+v err=%v", rule, err)
	}
	dec, err := s.CheckServiceQuota(t.Context(), "openai")
	if err != nil || !dec.Allowed || !dec.Warning80Pct {
		t.Fatalf("expected allowed with warning80Pct, got %+v err=%v", dec, err)
	}

	// 4. Spend $2.00 more ($10.50 total) -> blocked with failover recommendation!
	_, _ = s.RecordServiceUsage(t.Context(), "openai", 2.00, 0)
	dec2, err := s.CheckServiceQuota(t.Context(), "openai")
	if err != nil || dec2.Allowed || dec2.FailoverService != "anthropic" {
		t.Fatalf("expected denial with anthropic failover at $10.50/$10, got %+v err=%v", dec2, err)
	}

	// 5. Paused toggle blocks Helius immediately.
	_, err = s.UpsertServiceQuota(t.Context(), ServiceQuotaRule{
		ServiceID: "helius", Category: "data_api", Label: "Helius", DailyCreditBudget: 100000, Paused: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	decHelius, _ := s.CheckServiceQuota(t.Context(), "helius")
	if decHelius.Allowed {
		t.Fatalf("expected paused Helius quota to block calls, got %+v", decHelius)
	}
}

func TestWave7TaxExportCSVAndPanicEvacuate(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// Setup Vault + Hot Trading wallet + Venue account + Active Solana Trigger.
	vaultResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Hardware Vault","role":"vault","rpcUrl":"https://mainnet.helius-rpc.com/?api-key=test"}`, "application/json",
	)
	rawVault, _ := io.ReadAll(vaultResp.Body)
	vaultResp.Body.Close()
	var vaultWrap struct {
		Wallet struct {
			ID        string `json:"id"`
			PublicKey string `json:"publicKey"`
		} `json:"wallet"`
	}
	_ = json.Unmarshal(rawVault, &vaultWrap)

	hotResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Hot Trader","role":"trading","rpcUrl":"https://mainnet.helius-rpc.com/?api-key=test"}`, "application/json",
	)
	rawHot, _ := io.ReadAll(hotResp.Body)
	hotResp.Body.Close()
	var hotWrap struct {
		Wallet struct {
			ID string `json:"id"`
		} `json:"wallet"`
	}
	_ = json.Unmarshal(rawHot, &hotWrap)

	_, err := s.CreateVenueAccount(t.Context(), CreateVenueAccountRequest{
		Name: "Binance Active", AccountType: "cex_api", Venue: "binance", Network: "mainnet",
		APIKey: "bn_key_1234567890", APISecret: "bn_secret_1234567890",
		Policy: VenueAccountPolicy{ApprovalMode: "semi_auto", MaxOrderUSD: 500, AllowTasks: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	trSvc, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	_, err = trSvc.CreateSolanaTrigger(t.Context(), trade.CreateSolanaTriggerRequest{
		WalletID: hotWrap.Wallet.ID, Kind: trade.TriggerKindLimit,
		InputMint: onchain.SOL, InputSymbol: "SOL", OutputMint: onchain.USDC, OutputSymbol: "USDC",
		AmountHuman: "0.1", TargetPriceUSD: 200, Direction: "above",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Tax CSV Export across standard, cointracker, and koinly formats.
	for _, tc := range []struct {
		format string
		header string
	}{
		{"standard", "TimestampUTC,Source,WalletOrAccount,Operation,Asset,Amount,Destination,Status,TxSignature"},
		{"cointracker", "Date,Received Quantity,Received Currency,Sent Quantity,Sent Currency,Fee Amount,Fee Currency,Tag"},
		{"koinly", "Date,Sent Amount,Sent Currency,Received Amount,Received Currency,Fee Amount,Fee Currency,Label,Description,TxHash"},
	} {
		csvResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/export/tax-csv?format="+tc.format, ts.URL, token, csrf, "", "application/json")
		rawCSV, _ := io.ReadAll(csvResp.Body)
		csvResp.Body.Close()
		if csvResp.StatusCode != http.StatusOK || !strings.Contains(csvResp.Header.Get("Content-Type"), "text/csv") {
			t.Fatalf("tax-csv %s failed: %d ct=%s", tc.format, csvResp.StatusCode, csvResp.Header.Get("Content-Type"))
		}
		if !strings.HasPrefix(string(rawCSV), tc.header) {
			t.Fatalf("tax-csv %s header mismatch: got %q", tc.format, string(rawCSV))
		}
	}

	// 2. Panic Evacuate DRY RUN previews freezes without activating global kill switch.
	dryResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/panic-evacuate", ts.URL, token, csrf,
		`{"destinationVault":"@wallet:`+vaultWrap.Wallet.ID+`","dryRun":true,"reason":"drill"}`, "application/json",
	)
	rawDry, _ := io.ReadAll(dryResp.Body)
	dryResp.Body.Close()
	if dryResp.StatusCode != http.StatusOK {
		t.Fatalf("panic-evacuate dryRun failed: %d %s", dryResp.StatusCode, rawDry)
	}
	var dryOut PanicEvacuateResponse
	if err := json.Unmarshal(rawDry, &dryOut); err != nil || !dryOut.DryRun || dryOut.GlobalKillActive || dryOut.PausedTriggers < 1 || dryOut.FrozenVenues < 1 {
		t.Fatalf("unexpected dryRun panic response: %+v (%s)", dryOut, rawDry)
	}

	// 3. Panic Evacuate LIVE freezes global kill switch, venues, and active Solana triggers!
	liveResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/panic-evacuate", ts.URL, token, csrf,
		`{"destinationVault":"@wallet:`+vaultWrap.Wallet.ID+`","dryRun":false,"reason":"emergency"}`, "application/json",
	)
	rawLive, _ := io.ReadAll(liveResp.Body)
	liveResp.Body.Close()
	if liveResp.StatusCode != http.StatusOK {
		t.Fatalf("panic-evacuate live failed: %d %s", liveResp.StatusCode, rawLive)
	}
	var liveOut PanicEvacuateResponse
	if err := json.Unmarshal(rawLive, &liveOut); err != nil || liveOut.DryRun || !liveOut.GlobalKillActive || liveOut.PausedTriggers < 1 || liveOut.FrozenVenues < 1 {
		t.Fatalf("unexpected live panic response: %+v (%s)", liveOut, rawLive)
	}

	// Verify venues are actually frozen and trigger is paused.
	venues, _ := s.ListVenueAccounts(t.Context())
	if len(venues) == 0 || !venues[0].Policy.Frozen {
		t.Fatalf("expected venue frozen after panic evacuate, got %+v", venues)
	}
	trigs, _ := trSvc.ListSolanaTriggers(t.Context(), hotWrap.Wallet.ID, "")
	if len(trigs) == 0 || trigs[0].Status != "paused" {
		t.Fatalf("expected Solana trigger paused after panic evacuate, got %+v", trigs)
	}
}
