package core

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func doPR5G1Req(t *testing.T, method, url, origin, token, csrf, stepUp string, body any) (int, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if stepUp != "" {
		req.Header.Set("X-Fased-Step-Up", stepUp)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

func mintPR5G1StepUp(t *testing.T, baseURL, token, csrf, password, action, walletID, bindingDigest string) string {
	t.Helper()
	code, data := doPR5G1Req(t, http.MethodPost, baseURL+"/api/v1/auth/step-up", baseURL, token, csrf, "", map[string]any{
		"password":      password,
		"action":        action,
		"walletId":      walletID,
		"bindingDigest": bindingDigest,
	})
	if code != 200 {
		t.Fatalf("step-up (%s/%s) failed: %d %s", action, walletID, code, data)
	}
	var out struct {
		StepUpToken string `json:"stepUpToken"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.StepUpToken == "" {
		t.Fatalf("decode step-up token failed: %s", data)
	}
	return out.StepUpToken
}

// TestPR5G1SignerBackedMainnetLiveToggleAndForbidFlag verifies the owner-step-up-protected
// signer vault Mainnet toggle (GET/PUT /api/v1/security/mainnet-live) and --forbid-live-custody override.
func TestPR5G1SignerBackedMainnetLiveToggleAndForbidFlag(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = false
	ownerPass := "PR5G1-Owner-Pass!2026"
	ts, token, csrf := startV2HTTPTestServer(t, s)
	if code, data := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": ownerPass}); code != 200 {
		t.Fatalf("POST /api/v1/auth/password: %d %s", code, data)
	}

	// 1. Default state: Mainnet live custody MUST be locked.
	code, data := doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/security/mainnet-live", ts.URL, token, csrf, "", nil)
	if code != 200 {
		t.Fatalf("GET /security/mainnet-live: %d %s", code, data)
	}
	var st struct {
		MainnetLiveEnabled   bool   `json:"mainnetLiveEnabled"`
		MainnetLiveSource    string `json:"mainnetLiveSource"`
		MainnetLiveForbidden bool   `json:"mainnetLiveForbidden"`
	}
	_ = json.Unmarshal(data, &st)
	if st.MainnetLiveEnabled || st.MainnetLiveSource != "disabled" {
		t.Fatalf("expected disabled by default, got %+v", st)
	}

	// 2. PUT without step-up MUST be rejected (403 step_up_required).
	code, data = doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/security/mainnet-live", ts.URL, token, csrf, "", map[string]any{"enabled": true})
	if code != 403 {
		t.Fatalf("expected 403 without step-up, got %d %s", code, data)
	}

	// 3. PUT with valid Owner Password step-up unlocks Mainnet in vault.sqlite & updates health immediately.
	tok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "custody-mainnet-toggle", "*", "")
	code, data = doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/security/mainnet-live", ts.URL, token, csrf, tok, map[string]any{"enabled": true})
	if code != 200 {
		t.Fatalf("PUT /security/mainnet-live enable failed: %d %s", code, data)
	}
	_ = json.Unmarshal(data, &st)
	if !st.MainnetLiveEnabled || st.MainnetLiveSource != "vault" {
		t.Fatalf("expected vault-enabled Mainnet live, got %+v", st)
	}

	// Verify /api/v1/health now reports walletSigner=true and financialExecution=true.
	code, data = doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/health", ts.URL, token, csrf, "", nil)
	if code != 200 || !strings.Contains(string(data), `"walletSigner":true`) || !strings.Contains(string(data), `"financialExecution":true`) {
		t.Fatalf("expected health capabilities unlocked after vault toggle, got %d %s", code, data)
	}

	// 4. Re-locking with step-up restores locked state.
	tokOff := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "custody-mainnet-toggle", "*", "")
	code, data = doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/security/mainnet-live", ts.URL, token, csrf, tokOff, map[string]any{"enabled": false})
	if code != 200 {
		t.Fatalf("PUT /security/mainnet-live disable failed: %d %s", code, data)
	}
	_ = json.Unmarshal(data, &st)
	if st.MainnetLiveEnabled {
		t.Fatalf("expected disabled after lock, got %+v", st)
	}

	// 5. Hard CLI lockdown (--forbid-live-custody) MUST reject enabling even with valid step-up.
	s.ConfigureForbidLiveCustody(true)
	tokForbid := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "custody-mainnet-toggle", "*", "")
	code, data = doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/security/mainnet-live", ts.URL, token, csrf, tokForbid, map[string]any{"enabled": true})
	if code != 403 {
		t.Fatalf("expected 403 under forbidLiveCustody, got %d %s", code, data)
	}
}

// TestPR5G1FiveEndpointHyperliquidStepUpDigestRetryAndBundledLeverage verifies that ALL 5 previously
// broken Hyperliquid endpoints succeed on step-up retry WITHOUT resending prepareId, that bundled
// pre-order leverage sync fires cleanly, that resting Limits/Scaled ladders allow >5% collar, that
// Stop-Market/TP-SL market triggers include ±1.5% slippage, that native normalTpsl Brackets do NOT
// double-close on EvaluateActive, and that @venue:<id> resolves cleanly.
func TestPR5G1FiveEndpointHyperliquidStepUpDigestRetryAndBundledLeverage(t *testing.T) {
	s := soakHLStore(t)
	// Pin each decision and its mock candle to the same clock, but
	// still advance the signing timestamp between challenge and retry.
	start := s.now().Truncate(time.Second)
	var elapsed atomic.Int64
	s.now = func() time.Time { return start.Add(time.Duration(elapsed.Load())) }
	ownerPass := "PR5G1-StepUp-Pass!2026"
	rt := &soakHLTransport{nextOID: 7000}
	s.marketDataTransport = rt
	tnCli, err := hyperliquid.NewControlledClient("testnet", rt)
	if err != nil {
		t.Fatalf("NewControlledClient(testnet): %v", err)
	}
	if err := s.setStage4Runtime(t.Context(), &stage4Runtime{
		profile:           venuecrypto.ExecutionProfileOff,
		hyperliquidClient: tnCli,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.clearStage4Runtime() })

	ts, token, csrf := startV2HTTPTestServer(t, s)
	if code, data := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": ownerPass}); code != 200 {
		t.Fatalf("POST /api/v1/auth/password: %d %s", code, data)
	}

	// Create Testnet HL Custody V2 account with manual_review (forces step-up on EVERY order!).
	agentPriv := "1111111111111111111111111111111111111111111111111111111111111111"
	regTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "hyperliquid-key", "register:testnet", "")
	code, data := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, regTok, map[string]any{
		"name":            "HL Testnet StepUp",
		"venue":           "hyperliquid",
		"accountType":     "hyperliquid_api",
		"network":         "testnet",
		"mainAddress":     "0x2222222222222222222222222222222222222222",
		"agentPrivateKey": agentPriv,
		"policy": map[string]any{
			"approvalMode":    "manual_review",
			"maxOrderUsd":     25000,
			"maxDailyLossUsd": 5000,
			"maxLeverage":     20,
			"marginMode":      "isolated",
		},
	})
	if code != 200 && code != 201 {
		t.Fatalf("create venue account: %d %s", code, data)
	}
	var created struct {
		Account VenueAccountPublic `json:"account"`
	}
	_ = json.Unmarshal(data, &created)
	acctID := created.Account.ID
	if acctID == "" {
		t.Fatalf("empty account id: %s", data)
	}
	approveFixtureAPIWallet(t, s, acctID)

	// Verify @venue:<id> resolves cleanly (Tasks Composer binding parity).
	if rec, _, ok := s.hl.ResolveHyperliquidCustodyV2Account(context.Background(), "@venue:"+acctID); !ok || rec == nil || rec.ID != acctID {
		t.Fatalf("expected @venue:%s to resolve cleanly", acctID)
	}

	// Helper: POST endpoint, expect 403 step_up_required with bindingDigest, mint bound step-up,
	// and retry the EXACT same body WITHOUT prepareId (matching frontend useWalletStepUp.ts).
	runDigestRetry := func(name, path string, body any) []byte {
		t.Helper()
		firstCode, firstData := doPR5G1Req(t, http.MethodPost, ts.URL+path, ts.URL, token, csrf, "", body)
		if firstCode != 403 {
			t.Fatalf("%s: expected 403 step_up_required, got %d %s", name, firstCode, firstData)
		}
		var prompt struct {
			Code          string `json:"code"`
			BindingDigest string `json:"bindingDigest"`
		}
		_ = json.Unmarshal(firstData, &prompt)
		if prompt.Code != "step_up_required" || prompt.BindingDigest == "" {
			t.Fatalf("%s: expected step_up_required + bindingDigest, got %s", name, firstData)
		}
		tok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "hyperliquid-sign", acctID, prompt.BindingDigest)
		elapsed.Add(int64(2 * time.Millisecond))
		time.Sleep(2 * time.Millisecond)
		secondCode, secondData := doPR5G1Req(t, http.MethodPost, ts.URL+path, ts.URL, token, csrf, tok, body)
		if secondCode != 200 && secondCode != 201 {
			t.Fatalf("%s: step-up retry WITHOUT prepareId failed: %d %s", name, secondCode, secondData)
		}
		return secondData
	}

	// Endpoint 1a: POST /api/v1/trade/orders (normalTpsl Bracket with EntryPrice == 0)
	bracketData := runDigestRetry("1a-market-bracket-normalTpsl", "/api/v1/trade/orders", map[string]any{
		"venue":         "hyperliquid",
		"symbol":        "BTC",
		"interval":      "1h",
		"strategy":      "bracket",
		"side":          "buy",
		"quantity":      0.01,
		"stopPrice":     92000,
		"targetPrice":   102000,
		"leverage":      10,
		"marginMode":    "cross",
		"mode":          "manual",
		"accountId":     "venue:" + acctID,
		"executionMode": "live",
	})
	var bracketPlan trade.OrderPlan
	_ = json.Unmarshal(bracketData, &bracketPlan)
	if !bracketPlan.ExchangeManaged {
		t.Fatalf("expected native normalTpsl bracket to set ExchangeManaged=true, got %+v", bracketPlan)
	}
	if bracketPlan.MarketVenue != "hyperliquid_testnet" {
		t.Fatalf("expected testnet plan MarketVenue=hyperliquid_testnet, got %q", bracketPlan.MarketVenue)
	}

	// Endpoint 1b: Limit Bracket (EntryPrice > 0) at >5% below mark (90000 vs 96420 = ~6.66% away)
	_ = runDigestRetry("1b-limit-bracket-wide-collar", "/api/v1/trade/orders", map[string]any{
		"venue":         "hyperliquid",
		"symbol":        "BTC",
		"interval":      "1h",
		"strategy":      "bracket",
		"side":          "buy",
		"quantity":      0.01,
		"entryPrice":    90000,
		"stopPrice":     86000,
		"targetPrice":   105000,
		"leverage":      10,
		"marginMode":    "cross",
		"mode":          "manual",
		"accountId":     "venue:" + acctID,
		"executionMode": "live",
	})

	// Endpoint 2: POST /api/v1/wallets/venues/{id}/orders/batch (Scaled 3-leg ladder >5% away from mark)
	_ = runDigestRetry("2-batch-scaled-wide", "/api/v1/wallets/venues/"+acctID+"/orders/batch", map[string]any{
		"grouping": "na",
		"orders": []map[string]any{
			{"symbol": "ETH", "side": "buy", "quantity": 0.1, "price": 3100, "orderType": "limit", "leverage": 5, "marginMode": "isolated", "timeInForce": "Gtc"},
			{"symbol": "ETH", "side": "buy", "quantity": 0.1, "price": 2950, "orderType": "limit", "leverage": 5, "marginMode": "isolated", "timeInForce": "Gtc"},
			{"symbol": "ETH", "side": "buy", "quantity": 0.1, "price": 2800, "orderType": "limit", "leverage": 5, "marginMode": "isolated", "timeInForce": "Gtc"},
		},
	})

	// Endpoint 3: POST /api/v1/wallets/venues/{id}/orders/batch-modify
	_ = runDigestRetry("3-batch-modify", "/api/v1/wallets/venues/"+acctID+"/orders/batch-modify", map[string]any{
		"modifies": []map[string]any{
			{"orderId": 7001, "order": map[string]any{"symbol": "ETH", "side": "buy", "price": 3050, "size": 0.1, "timeInForce": "Gtc", "leverage": 5}},
		},
	})

	// Endpoint 4: POST /api/v1/wallets/venues/{id}/isolated-margin
	_ = runDigestRetry("4-isolated-margin", "/api/v1/wallets/venues/"+acctID+"/isolated-margin", map[string]any{
		"symbol":   "ETH",
		"side":     "long",
		"deltaUsd": 25.0,
	})

	// Endpoint 5: POST /api/v1/wallets/venues/{id}/twap (bundled leverage sync on SOL!)
	_ = runDigestRetry("5-native-twap", "/api/v1/wallets/venues/"+acctID+"/twap", map[string]any{
		"symbol":     "SOL",
		"side":       "buy",
		"quantity":   1.0,
		"minutes":    10,
		"randomize":  true,
		"leverage":   5,
		"marginMode": "isolated",
	})

	// Inspect captured Hyperliquid /exchange submissions.
	subs := rt.recorded()
	levCount := 0
	foundSlippedTrigger := false
	for _, sub := range subs {
		act, _ := sub["action"].(map[string]any)
		actType, _ := act["type"].(string)
		if actType == "updateLeverage" {
			levCount++
		}
		if actType == "order" {
			orders, _ := act["orders"].([]any)
			for _, rawO := range orders {
				om, _ := rawO.(map[string]any)
				tMap, _ := om["t"].(map[string]any)
				if trig, ok := tMap["trigger"].(map[string]any); ok {
					if isMkt, _ := trig["isMarket"].(bool); isMkt {
						pStr, _ := om["p"].(string)
						trigStr, _ := trig["triggerPx"].(string)
						if pStr != "" && trigStr != "" && pStr != trigStr {
							foundSlippedTrigger = true
						}
					}
				}
			}
		}
	}
	if levCount < 3 {
		t.Fatalf("expected >= 3 bundled updateLeverage submissions (BTC, ETH, SOL), got %d", levCount)
	}
	if !foundSlippedTrigger {
		t.Fatalf("expected market trigger legs to apply ±1.5%% slippage cushion (limitPx != triggerPx)")
	}

	// Verify EvaluateActive skips ExchangeManaged normalTpsl brackets (zero duplicate close!).
	beforeEval := len(subs)
	tradeSvc, err := s.tradeService()
	if err != nil {
		t.Fatalf("tradeService: %v", err)
	}
	if _, err := tradeSvc.EvaluateActive(context.Background()); err != nil {
		t.Fatalf("EvaluateActive: %v", err)
	}
	if afterEval := len(rt.recorded()); afterEval != beforeEval {
		t.Fatalf("expected zero duplicate live closes from EvaluateActive on ExchangeManaged bracket, got +%d submissions", afterEval-beforeEval)
	}

	// Verify Market/IOC collar STILL strictly rejects >5% off mark (500 bps fat-finger protection intact!).
	badIOC := venuecrypto.HyperliquidOrderIntent{
		Network:            "testnet",
		Asset:              "BTC",
		AssetIndex:         0,
		IsBuy:              true,
		LimitPrice:         "80000",
		Size:               "0.01",
		ReferenceMarkPrice: "96420",
		TimeInForce:        "Ioc",
		Leverage:           5,
		ExpiresAt:          time.Now().Unix() + 60,
	}
	badPol := venuecrypto.HyperliquidPolicy{
		Version:                   1,
		Network:                   "testnet",
		AllowedAssets:             []string{"BTC"},
		MaxLeverage:               20,
		MaxNotionalMicroUSD:       10_000_000_000,
		MaxOrderPriceBpsDeviation: 500,
		ExpiresAt:                 time.Now().Unix() + 60,
	}
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	if _, err := svc.SignHyperliquidOrder(context.Background(), acctID, badIOC, badPol); err == nil {
		t.Fatalf("expected Market/IOC >5%% deviation to fail collar")
	}
	_ = custody.ErrPolicyDenied
}
