package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type phase1cCoreMockHLRT struct{ nextOrder atomic.Uint64 }

func (*phase1cCoreMockHLRT) ControlledFixture() bool { return true }

func (rt *phase1cCoreMockHLRT) RoundTrip(r *http.Request) (*http.Response, error) {
	bodyBytes, _ := io.ReadAll(r.Body)
	switch r.URL.Path {
	case "/info":
		var q map[string]any
		_ = json.Unmarshal(bodyBytes, &q)
		if q["type"] == "spotMetaAndAssetCtxs" {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`[{"tokens":[{"name":"USDC","szDecimals":6,"weiDecimals":6,"index":0},{"name":"HYPE","szDecimals":2,"weiDecimals":8,"index":2}],"universe":[{"name":"@107","tokens":[2,0],"index":107}]},[{"coin":"@107","markPx":"26.4"}]]`)),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`[{"universe":[{"name":"BTC","szDecimals":5,"maxLeverage":40},{"name":"ETH","szDecimals":4,"maxLeverage":25}]},[{"markPx":"60450"},{"markPx":"3420.5"}]]`)),
		}, nil
	case "/exchange":
		var q map[string]any
		_ = json.Unmarshal(bodyBytes, &q)
		act, _ := q["action"].(map[string]any)
		// Each distinct exchange receipt needs its own identity, including
		// the trigger after a modification and both legs of a reversal.
		oid := 9190 + rt.nextOrder.Add(1)
		respJSON := fmt.Sprintf(`{"status":"ok","response":{"type":"order","data":{"statuses":[{"resting":{"oid":%d}}]}}}`, oid)
		// IOC execution must have explicit size and price evidence. Leave limit orders resting.
		if orders, ok := act["orders"].([]any); ok && len(orders) == 1 {
			order, _ := orders[0].(map[string]any)
			typ, _ := order["t"].(map[string]any)
			limit, _ := typ["limit"].(map[string]any)
			if limit["tif"] == "Ioc" {
				b, _ := json.Marshal(map[string]any{"status": "ok", "response": map[string]any{"type": "order", "data": map[string]any{"statuses": []any{map[string]any{"filled": map[string]any{"oid": oid, "totalSz": order["s"], "avgPx": order["p"]}}}}}})
				respJSON = string(b)
			}
		}
		if act["type"] == "updateLeverage" {
			respJSON = `{"status":"ok","response":{"type":"default"}}`
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(respJSON)),
		}, nil
	default:
		return &http.Response{StatusCode: 404, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}"))}, nil
	}
}

func setupPhase1CHyperliquidHTTPTest(t *testing.T, approvalMode string) (*Store, *HTTPHandler, *httptest.Server, string, string, string) {
	t.Helper()
	st, h, ts, token, csrf, id := setupUnapprovedHyperliquidHTTPTest(t, approvalMode)
	approveFixtureAPIWallet(t, st, id)
	return st, h, ts, token, csrf, id
}

func setupUnapprovedHyperliquidHTTPTest(t *testing.T, approvalMode string) (*Store, *HTTPHandler, *httptest.Server, string, string, string) {
	t.Helper()
	ctx := t.Context()
	signerDir := t.TempDir()
	signerSvc, err := custody.NewService(custody.Config{
		DataDir:           signerDir,
		FixtureMode:       true,
		FastKDF:           true,
		RequireOwnerAuth:  true,
		MinOwnerPassChars: 6,
	})
	if err != nil {
		t.Fatalf("custody.NewService: %v", err)
	}
	t.Cleanup(func() { _ = signerSvc.Close() })

	appSock := filepath.Join(signerDir, "app.sock")
	ownerSock := filepath.Join(signerDir, "owner.sock")
	appSrv, err := custody.StartSocketServerAt(signerSvc, appSock, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = appSrv.Close(ctx) })
	ownerSrv, err := custody.StartOwnerSocketServerAt(signerSvc, ownerSock, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartOwnerSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = ownerSrv.Close(ctx) })

	st, err := OpenStore(fixtureDir(t))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	st.providerFixture = true
	st.ConfigureCustodySocket(appSock)
	st.ConfigureCustodyOwnerSocket(ownerSock)
	hlCli, err := hyperliquid.NewControlledClient("testnet", &phase1cCoreMockHLRT{})
	if err != nil {
		t.Fatalf("NewControlledClient: %v", err)
	}
	if err := st.ConfigureTestnetExecution(ctx, TestnetExecutionConfig{
		Profile:           venuecrypto.ExecutionProfileTestnet,
		AgentVaultID:      "0123456789abcdef0123456789abcdef",
		HyperliquidClient: hlCli,
	}); err != nil {
		t.Fatalf("ConfigureTestnetExecution: %v", err)
	}
	t.Cleanup(st.clearStage4Runtime)

	const ownerPass = "phase1c-pass"
	if err := st.setLocalOwnerPasswordKeeping(ctx, ownerPass, ""); err != nil {
		t.Fatalf("setLocalOwnerPasswordKeeping: %v", err)
	}
	if err := signerSvc.ConfigureOwnerAuth(ctx, ownerPass); err != nil {
		t.Fatalf("signerSvc.ConfigureOwnerAuth: %v", err)
	}
	cs, err := st.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	regProof, _, err := cs.AuthorizeOwnerAction(ctx, ownerPass, "hyperliquid-key", "register:testnet")
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction: %v", err)
	}
	acct, err := tradeexec.EnrollAccount(custody.WithOwnerProof(ctx, regProof), &st.hl, &st.lt, tradeexec.CreateVenueAccountRequest{
		Name:            "HL Phase 1C Desk",
		AccountType:     "hyperliquid_api",
		Venue:           "hyperliquid",
		Network:         "testnet",
		MainAddress:     "0x1111111111111111111111111111111111111111",
		AgentPrivateKey: "0x2222222222222222222222222222222222222222222222222222222222222222",
		Policy: VenueAccountPolicy{
			ApprovalMode:      approvalMode,
			MaxOrderUSD:       5000,
			MaxDailyVolumeUSD: 25000,
			MaxDailyLossUSD:   2000,
			MaxLeverage:       10,
			AllowedPairs:      []string{"BTC", "HYPE/USDC"},
		},
	})
	if err != nil {
		t.Fatalf("CreateVenueAccount: %v", err)
	}

	token, err := st.Login(ctx, ownerPass)
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	ts := httptest.NewUnstartedServer(nil)
	h, err := NewHTTPHandler(st, "http://"+ts.Listener.Addr().String(), "", nil)
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	h.loopbackPeerUID = func(_, _ *net.TCPAddr) (int, bool, error) { return os.Getuid(), true, nil }
	ts.Config.Handler = h
	ts.Start()
	t.Cleanup(ts.Close)
	csrf := st.CSRFToken(token)
	return st, h, ts, token, csrf, acct.ID
}

func phase1CStepUpToken(t *testing.T, tsURL, token, csrf, ownerPass, action, walletID, bindingDigest string) string {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{
		"password":      ownerPass,
		"action":        action,
		"walletId":      walletID,
		"bindingDigest": bindingDigest,
	})
	resp := doV2JSONRequest(t, http.MethodPost, tsURL+"/api/v1/auth/step-up", tsURL, token, csrf, string(payload), "application/json")
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("step-up(%s/%s) failed status=%d", action, walletID, resp.StatusCode)
	}
	var out struct {
		StepUpToken string `json:"stepUpToken"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.StepUpToken == "" {
		t.Fatalf("step-up decode failed: %+v err=%v", out, err)
	}
	return out.StepUpToken
}

func TestPhase1CHyperliquidLeveragePrepareModifySpotAndReverse(t *testing.T) {
	_, _, ts, token, csrf, acctID := setupPhase1CHyperliquidHTTPTest(t, "manual_review")
	const ownerPass = "phase1c-pass"

	// 1. /leverage returns 403 step_up_required with bindingDigest, then succeeds when confirmed with bound step-up.
	levResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/leverage", ts.URL, token, csrf,
		`{"symbol":"BTC","leverage":4,"marginMode":"isolated"}`, "application/json")
	var levChallenge struct {
		Code          string `json:"code"`
		BindingDigest string `json:"bindingDigest"`
		PrepareID     string `json:"prepareId"`
	}
	_ = json.NewDecoder(levResp.Body).Decode(&levChallenge)
	levResp.Body.Close()
	if levResp.StatusCode != 403 || levChallenge.Code != "step_up_required" || levChallenge.BindingDigest == "" || levChallenge.PrepareID == "" {
		t.Fatalf("expected 403 step_up_required on /leverage, got status=%d body=%+v", levResp.StatusCode, levChallenge)
	}

	levStepTok := phase1CStepUpToken(t, ts.URL, token, csrf, ownerPass, "hyperliquid-sign", acctID, levChallenge.BindingDigest)
	levRetry := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/leverage", ts.URL, token, csrf, levStepTok,
		`{"symbol":"BTC","leverage":4,"marginMode":"isolated","prepareId":"`+levChallenge.PrepareID+`"}`)
	levRetry.Body.Close()
	if levRetry.StatusCode != 200 {
		t.Fatalf("expected 200 on confirmed /leverage, got status=%d", levRetry.StatusCode)
	}

	// Spot symbol on /leverage must be rejected cleanly.
	spotLevResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/leverage", ts.URL, token, csrf,
		`{"symbol":"HYPE/USDC","leverage":2,"marginMode":"isolated"}`, "application/json")
	spotLevResp.Body.Close()
	if spotLevResp.StatusCode != 403 {
		t.Fatalf("expected 403 policy rejection on spot /leverage, got status=%d", spotLevResp.StatusCode)
	}

	// 2. /orders/prepare + /orders/confirm with Spot HYPE/USDC + wrong digest rejection.
	prepResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/orders/prepare", ts.URL, token, csrf,
		`{"symbol":"HYPE/USDC","side":"buy","quantity":2,"price":26.4,"orderType":"limit","leverage":1,"timeInForce":"Gtc"}`, "application/json")
	var prepOut struct {
		PrepareID      string `json:"prepareId"`
		BindingDigest  string `json:"bindingDigest"`
		RequiresStepUp bool   `json:"requiresStepUp"`
	}
	_ = json.NewDecoder(prepResp.Body).Decode(&prepOut)
	prepResp.Body.Close()
	if prepResp.StatusCode != 200 || prepOut.PrepareID == "" || prepOut.BindingDigest == "" {
		t.Fatalf("expected 200 /orders/prepare, got status=%d out=%+v", prepResp.StatusCode, prepOut)
	}

	// Stale/wrong digest fails closed on confirm.
	wrongTok := phase1CStepUpToken(t, ts.URL, token, csrf, ownerPass, "hyperliquid-sign", acctID, strings.Repeat("ab", 32))
	badConfirm := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/orders/confirm", ts.URL, token, csrf, wrongTok,
		`{"prepareId":"`+prepOut.PrepareID+`"}`)
	badConfirm.Body.Close()
	if badConfirm.StatusCode != 403 {
		t.Fatalf("expected 403 when bindingDigest mismatches prepared order, got %d", badConfirm.StatusCode)
	}

	ordTok := phase1CStepUpToken(t, ts.URL, token, csrf, ownerPass, "hyperliquid-sign", acctID, prepOut.BindingDigest)
	okConfirm := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/orders/confirm", ts.URL, token, csrf, ordTok,
		`{"prepareId":"`+prepOut.PrepareID+`"}`)
	okConfirm.Body.Close()
	if okConfirm.StatusCode != 200 {
		t.Fatalf("expected 200 on bound spot /orders/confirm, got %d", okConfirm.StatusCode)
	}

	// Single-use consume: reusing consumed prepareId must return 400 (never re-execute).
	reuseConfirm := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/orders/confirm", ts.URL, token, csrf, ordTok,
		`{"prepareId":"`+prepOut.PrepareID+`"}`)
	reuseConfirm.Body.Close()
	if reuseConfirm.StatusCode != 400 {
		t.Fatalf("expected 400 when reusing consumed prepareId, got %d", reuseConfirm.StatusCode)
	}

	// 3. Native modify challenge + bound confirm + unknown prepareId fail-closed 400.
	modChallengeResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/orders/88001/modify", ts.URL, token, csrf,
		`{"symbol":"BTC","side":"buy","price":60200,"size":0.02,"leverage":4,"timeInForce":"Gtc"}`, "application/json")
	var modChallenge struct {
		BindingDigest string `json:"bindingDigest"`
		PrepareID     string `json:"prepareId"`
	}
	_ = json.NewDecoder(modChallengeResp.Body).Decode(&modChallenge)
	modChallengeResp.Body.Close()
	if modChallengeResp.StatusCode != 403 || modChallenge.BindingDigest == "" || modChallenge.PrepareID == "" {
		t.Fatalf("expected 403 step_up_required on /orders/{oid}/modify, got status=%d out=%+v", modChallengeResp.StatusCode, modChallenge)
	}
	modTok := phase1CStepUpToken(t, ts.URL, token, csrf, ownerPass, "hyperliquid-sign", acctID, modChallenge.BindingDigest)
	modOK := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/orders/88001/modify", ts.URL, token, csrf, modTok,
		`{"symbol":"BTC","side":"buy","price":60200,"size":0.02,"leverage":4,"timeInForce":"Gtc","prepareId":"`+modChallenge.PrepareID+`"}`)
	modOK.Body.Close()
	if modOK.StatusCode != 200 {
		t.Fatalf("expected 200 on bound /orders/{oid}/modify, got %d", modOK.StatusCode)
	}
	badMod := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/orders/88001/modify", ts.URL, token, csrf,
		`{"symbol":"BTC","side":"buy","price":60200,"size":0.02,"leverage":4,"timeInForce":"Gtc","prepareId":"hlp_missing"}`, "application/json")
	badMod.Body.Close()
	if badMod.StatusCode != 400 {
		t.Fatalf("expected 400 on missing modify prepareId, got %d", badMod.StatusCode)
	}

	// 4. Live POST /api/v1/trade/orders with trigger TP/SL also honors bound "hyperliquid-sign" challenge/confirm.
	tradeBody := `{"venue":"hyperliquid","accountId":"venue:` + acctID + `","symbol":"BTC-PERP","side":"sell","quantity":0.005,"entryPrice":65000,"strategy":"market","executionMode":"live","leverage":3,"reduceOnly":true,"triggerPrice":65000,"triggerIsMarket":true,"tpsl":"tp","grouping":"positionTpsl"}`
	tradeChallengeResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, tradeBody, "application/json")
	var tradeChallenge struct {
		BindingDigest string `json:"bindingDigest"`
		PrepareID     string `json:"prepareId"`
	}
	_ = json.NewDecoder(tradeChallengeResp.Body).Decode(&tradeChallenge)
	tradeChallengeResp.Body.Close()
	if tradeChallengeResp.StatusCode != 403 || tradeChallenge.BindingDigest == "" || tradeChallenge.PrepareID == "" {
		t.Fatalf("expected 403 step_up_required on live HL /api/v1/trade/orders, got status=%d out=%+v", tradeChallengeResp.StatusCode, tradeChallenge)
	}
	tradeTok := phase1CStepUpToken(t, ts.URL, token, csrf, ownerPass, "hyperliquid-sign", acctID, tradeChallenge.BindingDigest)
	tradeRetry := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, tradeTok,
		`{"venue":"hyperliquid","accountId":"venue:`+acctID+`","symbol":"BTC-PERP","side":"sell","quantity":0.005,"entryPrice":65000,"strategy":"market","executionMode":"live","leverage":3,"reduceOnly":true,"triggerPrice":65000,"triggerIsMarket":true,"tpsl":"tp","grouping":"positionTpsl","prepareId":"`+tradeChallenge.PrepareID+`"}`)
	if tradeRetry.StatusCode != 200 {
		bodyBytes, _ := io.ReadAll(tradeRetry.Body)
		tradeRetry.Body.Close()
		t.Fatalf("expected 200 on confirmed trigger order via /api/v1/trade/orders, got %d: %s", tradeRetry.StatusCode, string(bodyBytes))
	}
	tradeRetry.Body.Close()

	// 5. Two-leg /positions/reverse: Leg 1 close returns 202 nextStepUp, Leg 2 open completes 200 reversed=true.
	revLeg1ChallengeResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/positions/reverse", ts.URL, token, csrf,
		`{"symbol":"BTC"}`, "application/json")
	revRaw1, _ := io.ReadAll(revLeg1ChallengeResp.Body)
	revLeg1ChallengeResp.Body.Close()
	var revLeg1Challenge struct {
		BindingDigest string `json:"bindingDigest"`
		PrepareID     string `json:"prepareId"`
	}
	_ = json.Unmarshal(revRaw1, &revLeg1Challenge)
	if revLeg1ChallengeResp.StatusCode != 403 || revLeg1Challenge.BindingDigest == "" {
		t.Fatalf("expected 403 step_up_required on /positions/reverse leg 1, got status=%d raw=%s", revLeg1ChallengeResp.StatusCode, string(revRaw1))
	}
	// A cached close ID cannot authorize a different second leg.
	changed := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/positions/reverse", ts.URL, token, csrf,
		`{"symbol":"BTC","quantity":0.003,"prepareId":"`+revLeg1Challenge.PrepareID+`"}`, "application/json")
	changed.Body.Close()
	if changed.StatusCode != http.StatusBadRequest {
		t.Errorf("changed reverse quantity reused approval: %d", changed.StatusCode)
	}
	leg1Tok := phase1CStepUpToken(t, ts.URL, token, csrf, ownerPass, "hyperliquid-sign", acctID, revLeg1Challenge.BindingDigest)
	revLeg1Confirm := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/positions/reverse", ts.URL, token, csrf, leg1Tok,
		`{"symbol":"BTC","prepareId":"`+revLeg1Challenge.PrepareID+`"}`)
	var leg2Out struct {
		Reversed   bool `json:"reversed"`
		Closed     bool `json:"closed"`
		NextStepUp struct {
			Action        string `json:"action"`
			WalletID      string `json:"walletId"`
			BindingDigest string `json:"bindingDigest"`
			PrepareID     string `json:"prepareId"`
		} `json:"nextStepUp"`
	}
	_ = json.NewDecoder(revLeg1Confirm.Body).Decode(&leg2Out)
	revLeg1Confirm.Body.Close()
	if revLeg1Confirm.StatusCode != 202 || leg2Out.Reversed || !leg2Out.Closed || leg2Out.NextStepUp.BindingDigest == "" || leg2Out.NextStepUp.PrepareID == "" {
		t.Fatalf("expected 202 nextStepUp after /positions/reverse leg 1, got status=%d out=%+v", revLeg1Confirm.StatusCode, leg2Out)
	}
	leg2Tok := phase1CStepUpToken(t, ts.URL, token, csrf, ownerPass, "hyperliquid-sign", acctID, leg2Out.NextStepUp.BindingDigest)
	revLeg2Confirm := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/positions/reverse", ts.URL, token, csrf, leg2Tok,
		`{"symbol":"BTC","prepareId":"`+leg2Out.NextStepUp.PrepareID+`"}`)
	var finalRev struct {
		Reversed bool `json:"reversed"`
		Closed   bool `json:"closed"`
	}
	_ = json.NewDecoder(revLeg2Confirm.Body).Decode(&finalRev)
	revLeg2Confirm.Body.Close()
	if revLeg2Confirm.StatusCode != 200 || !finalRev.Reversed || !finalRev.Closed {
		t.Fatalf("expected 200 reversed=true on /positions/reverse leg 2, got status=%d out=%+v", revLeg2Confirm.StatusCode, finalRev)
	}
}

func TestPhase1CHyperliquidAutoApproveConfirmWithoutStepUp(t *testing.T) {
	_, _, ts, token, csrf, acctID := setupPhase1CHyperliquidHTTPTest(t, "bounded_auto")

	prepResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/orders/prepare", ts.URL, token, csrf,
		`{"symbol":"HYPE/USDC","side":"buy","quantity":2,"price":26.4,"orderType":"limit","leverage":1,"timeInForce":"Gtc"}`, "application/json")
	var prepOut struct {
		PrepareID      string `json:"prepareId"`
		BindingDigest  string `json:"bindingDigest"`
		RequiresStepUp bool   `json:"requiresStepUp"`
	}
	_ = json.NewDecoder(prepResp.Body).Decode(&prepOut)
	prepResp.Body.Close()
	if prepResp.StatusCode != 200 || prepOut.PrepareID == "" || prepOut.RequiresStepUp {
		t.Fatalf("expected 200 requiresStepUp=false on bounded_auto testnet small order, got status=%d out=%+v", prepResp.StatusCode, prepOut)
	}

	okConfirm := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/orders/confirm", ts.URL, token, csrf,
		`{"prepareId":"`+prepOut.PrepareID+`"}`, "application/json")
	okConfirm.Body.Close()
	if okConfirm.StatusCode != 200 {
		t.Fatalf("expected 200 on auto-approved /orders/confirm without X-Fased-Step-Up, got %d", okConfirm.StatusCode)
	}
}
