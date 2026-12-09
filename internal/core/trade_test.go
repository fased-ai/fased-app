package core

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/trade"
)

func TestUnifiedTradeEngineHTTPKillPropagationAndMCP(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	// Clean boot must not eagerly initialize trade.sqlite.
	tradeDB := filepath.Join(s.dir, "trade", "trade.sqlite")
	if _, err := os.Stat(tradeDB); !os.IsNotExist(err) {
		t.Fatalf("expected lazy trade.sqlite before first /api/v1/trade request, stat=%v", err)
	}

	ts, token, csrf := startV2HTTPTestServer(t, s)

	// Unauthenticated request rejected.
	unauth := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/state", "", "", "", "", "application/json")
	unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /api/v1/trade/state, got %d", unauth.StatusCode)
	}

	// GET /api/v1/trade/state returns empty snapshot with default limits and inactive kill.
	stResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/state", "", token, "", "", "application/json")
	if stResp.StatusCode != http.StatusOK {
		stResp.Body.Close()
		t.Fatalf("GET /api/v1/trade/state got %d", stResp.StatusCode)
	}
	var snap trade.Snapshot
	if err := json.NewDecoder(stResp.Body).Decode(&snap); err != nil {
		stResp.Body.Close()
		t.Fatalf("decode trade state: %v", err)
	}
	stResp.Body.Close()
	if snap.KillSwitchActive || snap.Policy.MaxOrderNotionalUSD <= 0 {
		t.Fatalf("unexpected initial snapshot: %+v", snap)
	}

	// CSRF required on POST /api/v1/trade/orders.
	noCSRF := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, "", `{"venue":"hyperliquid","symbol":"BTC","strategy":"market","side":"buy","quantity":0.1}`, "application/json")
	noCSRF.Body.Close()
	if noCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF on POST /api/v1/trade/orders, got %d", noCSRF.StatusCode)
	}

	// Submit Trailing ATR plan & Bracket plan.
	trResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{
		"venue":"hyperliquid","symbol":"ETH","interval":"1h","mode":"bot","strategy":"trailing_atr","side":"buy","quantity":1,"atrMultiplier":1.5
	}`, "application/json")
	if trResp.StatusCode != http.StatusOK {
		trResp.Body.Close()
		t.Fatalf("POST /api/v1/trade/orders trailing_atr got %d", trResp.StatusCode)
	}
	var trPlan trade.OrderPlan
	_ = json.NewDecoder(trResp.Body).Decode(&trPlan)
	trResp.Body.Close()
	if trPlan.ID == "" || trPlan.TrailingStopPrice <= 0 || !trPlan.Simulated {
		t.Fatalf("unexpected trailing_atr plan: %+v", trPlan)
	}

	// Evaluate active plans endpoint succeeds.
	evalResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/evaluate", ts.URL, token, csrf, `{}`, "application/json")
	evalResp.Body.Close()
	if evalResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/trade/evaluate got %d", evalResp.StatusCode)
	}

	// Cancel active plan succeeds.
	canResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders/"+trPlan.ID+"/cancel", ts.URL, token, csrf, `{}`, "application/json")
	if canResp.StatusCode != http.StatusOK {
		canResp.Body.Close()
		t.Fatalf("POST cancel got %d", canResp.StatusCode)
	}
	var cancelled trade.OrderPlan
	_ = json.NewDecoder(canResp.Body).Decode(&cancelled)
	canResp.Body.Close()
	if cancelled.Status != trade.StatusCancelled {
		t.Fatalf("expected cancelled status, got %q", cancelled.Status)
	}

	// Update policy bounds cleanly.
	polResp := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/trade/policy", ts.URL, token, csrf, `{"maxOrderNotionalUsd":5000,"maxOpenPlans":8,"maxDailyLossUsd":500}`, "application/json")
	polResp.Body.Close()
	if polResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/trade/policy got %d", polResp.StatusCode)
	}

	// Submit active DCA plan, then activate Global Kill Switch via POST /api/v1/trade/kill.
	dcaResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{
		"venue":"binance","symbol":"BTCUSDT","mode":"bot","strategy":"dca","side":"buy","quantity":0.02,"slices":4,"intervalSeconds":60
	}`, "application/json")
	dcaResp.Body.Close()
	if dcaResp.StatusCode != http.StatusOK {
		t.Fatalf("POST dca plan got %d", dcaResp.StatusCode)
	}

	killResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/kill", ts.URL, token, csrf, `{"active":true,"reason":"test emergency"}`, "application/json")
	if killResp.StatusCode != http.StatusOK {
		killResp.Body.Close()
		t.Fatalf("POST /api/v1/trade/kill got %d", killResp.StatusCode)
	}
	killResp.Body.Close()

	// Verify Stage 5 CEX order is blocked by Global Kill Switch.
	cexBlocked := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/cex/orders", ts.URL, token, csrf, `{
		"venue":"binance","environment":"paper","symbol":"BTCUSDT","side":"buy","orderType":"limit","quantity":0.01,"price":50000,"simulateOnly":true
	}`, "application/json")
	cexBlocked.Body.Close()
	if cexBlocked.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on /api/v1/cex/orders while global kill active, got %d", cexBlocked.StatusCode)
	}

	// Verify /api/v1/trade/orders is blocked while global kill is active.
	ordBlocked := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{
		"venue":"hyperliquid","symbol":"BTC","strategy":"market","side":"buy","quantity":0.01
	}`, "application/json")
	ordBlocked.Body.Close()
	if ordBlocked.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on /api/v1/trade/orders while global kill active, got %d", ordBlocked.StatusCode)
	}

	// MCP tools & resource check while kill is active, then after clearing kill.
	mcpKill, err := toolGetKillSwitchStatus(t.Context(), s, "", []byte(`{}`))
	if err != nil {
		t.Fatalf("toolGetKillSwitchStatus: %v", err)
	}
	rawKill, _ := json.Marshal(mcpKill)
	if !strings.Contains(string(rawKill), `"globalKillActive":true`) {
		t.Fatalf("expected globalKillActive=true in MCP tool output, got %s", rawKill)
	}

	if _, err := toolListWatchlists(t.Context(), s, "", []byte(`{}`)); err != nil {
		t.Fatalf("toolListWatchlists: %v", err)
	}
	if _, err := readMCPResource(t.Context(), s, "fased://trade/state"); err != nil {
		t.Fatalf("readMCPResource fased://trade/state: %v", err)
	}

	// Clear global kill switch -> orders succeed again cleanly.
	unkillResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/kill", ts.URL, token, csrf, `{"active":false,"reason":"all clear"}`, "application/json")
	unkillResp.Body.Close()
	if unkillResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/trade/kill false got %d", unkillResp.StatusCode)
	}

	draft, err := previewDraftTradeOrder(t.Context(), s, "", []byte(`{"venue":"hyperliquid","symbol":"BTC","strategy":"market","side":"buy","quantity":0.01}`))
	if err != nil || draft.Title == "" {
		t.Fatalf("previewDraftTradeOrder failed: %+v err=%v", draft, err)
	}
	execRes, err := executeDraftTradeOrder(t.Context(), s, "", []byte(`{"venue":"hyperliquid","symbol":"BTC","strategy":"market","side":"buy","quantity":0.01}`))
	if err != nil || execRes == nil {
		t.Fatalf("executeDraftTradeOrder after unkill failed: %v", err)
	}
}

func TestTradeKillSwitchResumeRequiresStepUpAndClearsGlobalFreeze(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	// Enable custody + owner password so unfreeze requires real step-up authorization.
	if _, err := s.custodyBackend(); err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	if err := s.SetLocalOwnerPassword(t.Context(), "strong-owner-pass-123"); err != nil {
		t.Fatalf("SetLocalOwnerPassword: %v", err)
	}

	ts, token, csrf := startV2HTTPTestServer(t, s)

	// Activate emergency stop without step-up (halting trading is always immediate).
	killResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/kill", ts.URL, token, csrf, `{"active":true,"reason":"panic stop"}`, "application/json")
	killResp.Body.Close()
	if killResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on kill activation, got %d", killResp.StatusCode)
	}

	// GET /api/v1/trade/state reports killSwitchActive=true.
	stResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/state", "", token, "", "", "application/json")
	var snap trade.Snapshot
	_ = json.NewDecoder(stResp.Body).Decode(&snap)
	stResp.Body.Close()
	if !snap.KillSwitchActive {
		t.Fatal("expected killSwitchActive=true after kill")
	}

	// Resuming without X-Fased-Step-Up must return 403 step_up_required.
	noStep := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/kill", ts.URL, token, csrf, `{"active":false,"reason":"resume"}`, "application/json")
	if noStep.StatusCode != http.StatusForbidden {
		noStep.Body.Close()
		t.Fatalf("expected 403 step_up_required without step-up token, got %d", noStep.StatusCode)
	}
	var errBody map[string]any
	_ = json.NewDecoder(noStep.Body).Decode(&errBody)
	noStep.Body.Close()
	if code, _ := errBody["code"].(string); code != "step_up_required" {
		t.Fatalf("expected code=step_up_required, got %+v", errBody)
	}

	// Obtain scoped step-up token ("unfreeze", "global") and resume trading -> 200 OK + KillSwitchActive=false.
	stepReq := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/auth/step-up", ts.URL, token, csrf, `{"action":"unfreeze","walletId":"global","password":"strong-owner-pass-123"}`, "application/json")
	if stepReq.StatusCode != http.StatusOK {
		stepReq.Body.Close()
		t.Fatalf("step-up request failed: %d", stepReq.StatusCode)
	}
	var stepRes struct {
		StepUpToken string `json:"stepUpToken"`
	}
	_ = json.NewDecoder(stepReq.Body).Decode(&stepRes)
	stepReq.Body.Close()
	if stepRes.StepUpToken == "" {
		t.Fatal("expected non-empty stepUpToken")
	}

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/trade/kill", strings.NewReader(`{"active":false,"reason":"resume"}`))
	req.Header.Set("Origin", ts.URL)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("X-Fased-Step-Up", stepRes.StepUpToken)
	req.Header.Set("Content-Type", "application/json")
	resumeResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("resume request: %v", err)
	}
	defer resumeResp.Body.Close()
	if resumeResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 resuming with step-up token, got %d", resumeResp.StatusCode)
	}
	var ks trade.KillState
	_ = json.NewDecoder(resumeResp.Body).Decode(&ks)
	if ks.Active {
		t.Fatalf("expected active=false after step-up resume, got %+v", ks)
	}
}

func TestUnifiedPaperAccountHTTPLedgerAndJournalSync(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. Configure Paper account defaults ($50k equity, 5x default leverage).
	accPut := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/trade/paper/account", ts.URL, token, csrf, `{"initialCapitalUsd":50000,"defaultLeverage":5,"defaultMarginMode":"cross","makerFeeBps":2,"takerFeeBps":5,"slippageBps":3}`, "application/json")
	accRaw, _ := io.ReadAll(accPut.Body)
	accPut.Body.Close()
	if accPut.StatusCode != http.StatusOK || !strings.Contains(string(accRaw), `"cashUsd":50000`) {
		t.Fatalf("PUT /api/v1/trade/paper/account failed (%d): %s", accPut.StatusCode, accRaw)
	}

	// 2. Submit a leveraged BTC Paper market buy -> verify open Paper position.
	ordResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{"venue":"hyperliquid","symbol":"BTC","strategy":"market","side":"buy","quantity":0.2,"leverage":5}`, "application/json")
	ordRaw, _ := io.ReadAll(ordResp.Body)
	ordResp.Body.Close()
	if ordResp.StatusCode != http.StatusOK && ordResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/trade/orders failed (%d): %s", ordResp.StatusCode, ordRaw)
	}

	stResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/state", "", token, "", "", "application/json")
	var snap trade.Snapshot
	_ = json.NewDecoder(stResp.Body).Decode(&snap)
	stResp.Body.Close()
	if len(snap.PaperPositions) != 1 {
		t.Fatalf("expected 1 open paper position, got %+v", snap.PaperPositions)
	}
	posID := snap.PaperPositions[0].ID

	// 3. Mark paper positions and verify reverse flips side.
	markResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/paper/mark", ts.URL, token, csrf, `{}`, "application/json")
	markResp.Body.Close()
	if markResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/trade/paper/mark failed (%d)", markResp.StatusCode)
	}

	revResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/paper/positions/"+posID+"/reverse", ts.URL, token, csrf, `{}`, "application/json")
	revRaw, _ := io.ReadAll(revResp.Body)
	revResp.Body.Close()
	if revResp.StatusCode != http.StatusOK || !strings.Contains(string(revRaw), `"side":"sell"`) {
		t.Fatalf("POST reverse failed (%d): %s", revResp.StatusCode, revRaw)
	}
	var revPos trade.PaperPosition
	_ = json.Unmarshal(revRaw, &revPos)

	// 4. Close reversed position -> verify auto-synced into /api/v1/desk/journal?source=paper.
	closeResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/paper/positions/"+revPos.ID+"/close", ts.URL, token, csrf, `{"quantity":0}`, "application/json")
	closeRaw, _ := io.ReadAll(closeResp.Body)
	closeResp.Body.Close()
	if closeResp.StatusCode != http.StatusOK || !strings.Contains(string(closeRaw), `"status":"closed"`) {
		t.Fatalf("POST close failed (%d): %s", closeResp.StatusCode, closeRaw)
	}

	jResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/desk/journal?source=paper&limit=10", "", token, "", "", "application/json")
	jRaw, _ := io.ReadAll(jResp.Body)
	jResp.Body.Close()
	if jResp.StatusCode != http.StatusOK || !strings.Contains(string(jRaw), `"source":"paper"`) {
		t.Fatalf("expected closed paper position auto-synced into journal (%d): %s", jResp.StatusCode, jRaw)
	}

	// 5. Reset paper account clears fills/positions and restores equity.
	rstResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/paper/reset", ts.URL, token, csrf, `{}`, "application/json")
	rstRaw, _ := io.ReadAll(rstResp.Body)
	rstResp.Body.Close()
	if rstResp.StatusCode != http.StatusOK || !strings.Contains(string(rstRaw), `"cashUsd":50000`) {
		t.Fatalf("POST /api/v1/trade/paper/reset failed (%d): %s", rstResp.StatusCode, rstRaw)
	}
}
