package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func TestD4RejectedDraftStaysCold(t *testing.T) {
	s := fixtureStore(t)
	for _, raw := range []json.RawMessage{
		json.RawMessage(`{"venue":"hyperliquid","symbol":"BTC","side":"buy","quantity":-1}`),
		json.RawMessage(`{"venue":"lighter","symbol":"ETH","side":"sell","quantity":1,"executionMode":"live"}`),
	} {
		if _, err := previewDraftTradeOrder(t.Context(), s, "", raw); err == nil {
			t.Fatal("preview accepted invalid draft")
		}
		if _, err := executeDraftTradeOrder(t.Context(), s, "", raw); err == nil {
			t.Fatal("execution accepted invalid draft")
		}
	}
	if _, err := os.Stat(filepath.Join(s.dir, "trade", "trade.sqlite")); !os.IsNotExist(err) {
		t.Fatal("invalid agent draft opened the ledger")
	}
}

func TestTradeControllerColdRejections(t *testing.T) {
	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	for _, tc := range []struct {
		method, path, csrf string
		status             int
	}{
		{http.MethodPost, "state", csrf, 405},
		{http.MethodPost, "drawdown", csrf, 405},
		{http.MethodGet, "drawdown/reset", csrf, 405},
		{http.MethodPost, "drawdown/reset", "", 403},
		{http.MethodGet, "orders", csrf, 405},
		{http.MethodPost, "orders", "", 403},
		{http.MethodPost, "orders/id/extra/cancel", csrf, 404},
		{http.MethodPost, "orders//cancel", csrf, 404},
		{http.MethodPost, "bots/id/start/extra", csrf, 404},
		{http.MethodGet, "unknown", csrf, 404},
	} {
		resp := stage4Req(ts.Config.Handler, tc.method, ts.URL, "/api/v1/trade/"+tc.path, "{}", token, ts.URL, tc.csrf)
		if resp.Code != tc.status || !json.Valid(resp.Body.Bytes()) {
			t.Errorf("%s %s: got %d, want %d and one JSON response", tc.method, tc.path, resp.Code, tc.status)
		}
	}
	if _, err := os.Stat(filepath.Join(s.dir, "trade", "trade.sqlite")); !os.IsNotExist(err) {
		t.Error("rejected routes opened the trade ledger")
	}
}

func TestTradeControllerBotStartReview(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	// No executor or scheduler. Only the selected bot's saved identity is needed.
	svc, err := trade.NewService(trade.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	s.tradeSlot.current.Store(svc)
	bot, err := svc.CreateBot(ctx, trade.CreateBotRequest{Name: "Review", Kind: trade.BotKindAIAgent, AgentID: "test", Venue: "lighter", Symbol: "ETH", AccountID: "venue:example", ExecutionMode: trade.ExecutionModeLive, MaxNotionalUSD: 10})
	if err != nil {
		t.Fatal(err)
	}
	ts, token, csrf := startV2HTTPTestServer(t, s)
	for _, action := range []string{"start", trade.BotStatusRunning} {
		resp := stage4Req(ts.Config.Handler, http.MethodPost, ts.URL, "/api/v1/trade/bots/"+bot.ID+"/"+action, "{}", token, ts.URL, csrf)
		if resp.Code != 403 {
			t.Errorf("unapproved %s returned %d", action, resp.Code)
		}
	}
	bots, err := svc.ListBots(ctx)
	if err != nil || len(bots) != 1 || bots[0].Status != trade.BotStatusPaused || bots[0].DeploymentID != "" {
		t.Error("unapproved bot changed deployment")
	}
}

func TestTradeControllerExplicitStop(t *testing.T) {
	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	ctx := t.Context()
	if _, err := s.syncGlobalKill(ctx, true, "hold", "owner"); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{}`, `{"reason":"missing decision"}`, `{"active":null}`} {
		resp := stage4Req(ts.Config.Handler, http.MethodPost, ts.URL, "/api/v1/trade/kill", body, token, ts.URL, csrf)
		if resp.Code != 400 || !s.isGlobalKillActive(ctx) {
			t.Errorf("ambiguous stop request %s returned %d, active=%v", body, resp.Code, s.isGlobalKillActive(ctx))
		}
	}
}

func TestTradeControllerFreezeParity(t *testing.T) {
	s := fixtureStore(t)
	ts, token, _ := startV2HTTPTestServer(t, s)
	ctx := t.Context()
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cs.SetGlobalFreeze(ctx, true, "hold", "vault-owner"); err != nil {
		t.Fatal(err)
	}
	resp := stage4Req(ts.Config.Handler, http.MethodGet, ts.URL, "/api/v1/trade/state", "", token, "", "")
	var state trade.Snapshot
	if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &state) != nil || !state.KillSwitchActive || state.SignerFreeze != "independent" {
		t.Fatal("HTTP lost independent freeze")
	}
	v, err := s.mcpHost().ReadToolResource(ctx, "fased://trade/state")
	if err != nil {
		t.Fatal(err)
	}
	snap, ok := v.(trade.Snapshot)
	if !ok || snap.SignerFreeze != state.SignerFreeze || !snap.KillSwitchActive {
		t.Errorf("MCP signer freeze %q, active=%v", snap.SignerFreeze, snap.KillSwitchActive)
	}
}

func TestUnifiedTradeEngineHTTPKillPropagationAndMCP(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	// Keep the paper quote and order on the same fixture clock during slow race runs.
	now := time.Now().UTC().Truncate(time.Hour)
	s.now = func() time.Time { return now }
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

	// Editing a simulated plan preserves its identity and never adds a fill.
	patch := stage4Req(ts.Config.Handler, http.MethodPatch, ts.URL, "/api/v1/trade/orders/"+trPlan.ID, `{"trailingStopPrice":1}`, token, ts.URL, csrf)
	var changed trade.OrderPlan
	if patch.Code != 200 || json.Unmarshal(patch.Body.Bytes(), &changed) != nil || changed.ID != trPlan.ID || !changed.Simulated || changed.FilledQty != trPlan.FilledQty || changed.TrailingStopPrice != 1 {
		t.Errorf("paper price edit did not preserve order and fills (HTTP %d)", patch.Code)
	}
	for _, path := range []string{"orders/missing", "orders/missing/cancel"} {
		method, body := http.MethodPatch, `{"entryPrice":2}`
		if strings.HasSuffix(path, "/cancel") {
			method, body = http.MethodPost, "{}"
		}
		if got := stage4Req(ts.Config.Handler, method, ts.URL, "/api/v1/trade/"+path, body, token, ts.URL, csrf); got.Code != 404 {
			t.Errorf("%s: %d", path, got.Code)
		}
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
	if cexBlocked.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on /api/v1/cex/orders while global kill active, got %d", cexBlocked.StatusCode)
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
	if _, err := s.mcpHost().ReadToolResource(t.Context(), "fased://trade/state"); err != nil {
		t.Fatalf("ReadToolResource fased://trade/state: %v", err)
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
	if _, err := executeDraftTradeOrder(t.Context(), s, "", []byte(`{"venue":"hyperliquid","symbol":"BTC","strategy":"market","side":"buy","quantity":0.01}`)); err == nil {
		t.Fatal("unreviewed paper order accepted")
	}
	execRes, err := executeDraftTradeOrder(t.Context(), s, "", []byte(draft.PayloadJSON))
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
	if err := s.setLocalOwnerPasswordKeeping(t.Context(), "strong-owner-pass-123", ""); err != nil {
		t.Fatalf("setLocalOwnerPasswordKeeping: %v", err)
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
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	if freeze, err := cs.GetGlobalFreeze(t.Context()); err != nil || freeze.Active {
		t.Fatalf("owned freeze retained: %+v %v", freeze, err)
	}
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

func TestBoundVenueOrderStream(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	svc, err := trade.NewService(trade.Config{DataDir: t.TempDir(), LiveExecutor: func(_ context.Context, req trade.OrderRequest, _ float64) (trade.LiveExecReceipt, error) {
		return trade.LiveExecReceipt{ExecutionNetwork: "testnet", VenueOrderID: "42", VaultAddress: req.VaultAddress}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	s.tradeSlot.current.Store(svc)
	const main = "0x1111111111111111111111111111111111111111"
	const vault = "0x2222222222222222222222222222222222222222"
	for _, p := range []struct{ id, vault string }{{"A", ""}, {"A", vault}, {"B", vault}} {
		_, err := svc.SubmitOrder(ctx, trade.OrderRequest{Venue: "hyperliquid", Symbol: "BTC", AccountID: "venue:" + p.id, VaultAddress: p.vault, Side: trade.SideBuy, Strategy: trade.StrategyLimit, EntryPrice: 100, Quantity: 1, ExecutionMode: trade.ExecutionModeLive})
		if err != nil {
			t.Fatal(err)
		}
	}
	event := hyperliquid.UserStreamEvent{Channel: "orderUpdates", Network: "testnet", User: vault, Data: json.RawMessage(`[{"order":{"coin":"BTC","oid":42},"status":"canceled"}]`)}
	rec := venueAccountRecord{VenueAccountPublic: VenueAccountPublic{ID: "A", Network: "testnet", MainAddress: main, AccountType: "hyperliquid_api"}}
	check := func(cancelled bool) {
		t.Helper()
		snap, err := svc.GetSnapshot(ctx)
		if err != nil || len(snap.Plans) != 3 {
			t.Fatalf("snapshot: %v, count %d", err, len(snap.Plans))
		}
		for _, p := range snap.Plans {
			want := trade.StatusActive
			if cancelled && p.AccountID == "venue:A" && p.VaultAddress == vault {
				want = trade.StatusCancelled
			}
			if p.Status != want {
				t.Fatalf("account %s vault %s got %s want %s", p.AccountID, p.VaultAddress, p.Status, want)
			}
		}
	}
	for _, v := range []struct{ network, user string }{{"mainnet", vault}, {"testnet", main}, {"testnet", ""}} {
		bad := event
		bad.Network = v.network
		bad.User = v.user
		s.hl.HandleBoundHLNotifications(bad, tradeexec.HLStreamOrderBinding(rec, vault, bad))
		check(false)
	}
	for range 2 {
		s.hl.HandleBoundHLNotifications(event, tradeexec.HLStreamOrderBinding(rec, vault, event))
		check(true)
	}
}

func TestStopUnverifiedRoute(t *testing.T) {
	s := fixtureStore(t)
	for _, p := range []trade.OrderPlan{{Simulated: true, VenueOrderID: "123"}, {}} {
		if err := s.orderChanges().Cancel(t.Context(), p); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []string{"unknown", "binance", "hyperliquid", "lighter"} {
		p := trade.OrderPlan{Venue: v, VenueOrderID: "bad", ExecutionMode: trade.ExecutionModeLive}
		if err := s.orderChanges().Cancel(t.Context(), p); err == nil {
			t.Errorf("%s: unverified cancellation reported success", v)
		}
	}
}

func TestStopIndependentFreeze(t *testing.T) {
	for _, when := range []string{"before", "after"} {
		t.Run(when, func(t *testing.T) {
			ctx := t.Context()
			s := fixtureStore(t)
			cs, err := s.custodyBackend()
			if err != nil {
				t.Fatal(err)
			}
			freeze := func() {
				if _, err := cs.SetGlobalFreeze(ctx, true, "independent", "vault-owner"); err != nil {
					t.Fatal(err)
				}
			}
			if when == "before" {
				freeze()
			}
			if _, err := s.syncGlobalKill(ctx, true, "stop", "owner"); err != nil {
				t.Fatal(err)
			}
			if when == "after" {
				freeze()
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = reopenFixtureStore(t, s.dir)
			s.providerFixture = true
			if !s.isCustodyGlobalFrozen(ctx) {
				t.Fatal("cold independent freeze missing")
			}
			cs, err = s.custodyBackend()
			if err != nil {
				t.Fatal(err)
			}
			_, _ = s.syncGlobalKill(ctx, false, "resume", "owner")
			state, err := cs.GetGlobalFreeze(ctx)
			if err != nil || !state.Active || state.Reason != "independent" || state.UpdatedBy != "vault-owner" {
				t.Fatalf("independent freeze lost: %+v %v", state, err)
			}
		})
	}
}

func TestStopSignerUnavailable(t *testing.T) {
	s := fixtureStore(t)
	s.custodyUnavailableReason = "offline"
	k, err := s.syncGlobalKill(t.Context(), true, "stop", "owner")
	if err == nil || !k.Active || !s.isGlobalKillActive(t.Context()) || len(k.FailedControls) != 1 || k.FailedControls[0] != "signer" {
		t.Errorf("missing partial error or local stop: %+v %v", k, err)
	}
	if _, err := s.syncGlobalKill(t.Context(), false, "resume", "owner"); err == nil {
		t.Error("resume allowed while signer unavailable")
	}
}

func TestStopLighterTerminalReceipt(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	svc, err := trade.NewService(trade.Config{DataDir: t.TempDir(), LiveExecutor: func(context.Context, trade.OrderRequest, float64) (trade.LiveExecReceipt, error) {
		return trade.LiveExecReceipt{ExecutionNetwork: "testnet", VenueAccountIndex: 5, VenueOrderID: "42"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	s.tradeSlot.current.Store(svc)
	if _, err := svc.SubmitOrder(ctx, trade.OrderRequest{Venue: "lighter", Symbol: "BTC", AccountID: "venue:A", Side: trade.SideBuy, Strategy: trade.StrategyLimit, EntryPrice: 100, Quantity: 1, ExecutionMode: trade.ExecutionModeLive}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetKillSwitch(ctx, true, "stop", "owner"); err == nil {
		t.Fatal("expected pending venue")
	}
	ev := lighter.UserWSEvent{Kind: "orders", Network: "testnet", AccountIndex: 5, Orders: []lighter.ActiveOrder{{Status: "canceled", OrderIndex: 42, Symbol: "BTC"}}}
	s.lt.HandleLighterUserStreamNotifications("B", ev)
	ev.AccountIndex = 6
	s.lt.HandleLighterUserStreamNotifications("A", ev)
	ev.AccountIndex = 5
	ev.Orders[0].Status = "cancel_pending"
	s.lt.HandleLighterUserStreamNotifications("A", ev)
	if _, err := svc.SetKillSwitch(ctx, false, "resume", "owner"); err == nil {
		t.Fatal("unconfirmed event cleared stop")
	}
	ev.Orders[0].Status = "canceled"
	s.lt.HandleLighterUserStreamNotifications("A", ev)
	if _, err := svc.SetKillSwitch(ctx, false, "resume", "owner"); err != nil {
		t.Fatal(err)
	}
}

func TestStopSignerOwnershipAtWrite(t *testing.T) {
	s := fixtureStore(t)
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err = cs.SetGlobalFreeze(ctx, true, "independent", "vault-owner"); err != nil {
		t.Fatal(err)
	}
	// Simulate a stale Core decision after an independent signer mutation.
	st, err := cs.SetGlobalFreeze(ctx, true, "stop", "trade-stop")
	if err != nil || st.UpdatedBy != "vault-owner" {
		t.Fatalf("ownership changed: %+v %v", st, err)
	}
	if _, err := cs.SetGlobalFreeze(ctx, false, "resume", "trade-stop"); err == nil {
		t.Fatal("stale unfreeze accepted")
	}
	if st, err := cs.GetGlobalFreeze(ctx); err != nil || !st.Active || st.Reason != "independent" {
		t.Errorf("lost independent freeze: %+v %v", st, err)
	}
}

func TestOrderBoundaryDirectCancel(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	rec := venueAccountRecord{VenueAccountPublic: VenueAccountPublic{ID: "one", AccountType: "hyperliquid_api", CustodyV2Managed: true, Network: "testnet", Venue: "hyperliquid"}}
	if err := s.writeVenueFixture([]venueAccountRecord{rec}); err != nil {
		t.Fatal(err)
	}
	if err := s.orderChanges().CancelAccount(t.Context(), &s.hl, &s.lt, "one", "ETH", "12", ""); err != nil {
		t.Fatal(err)
	}
	mixed := []byte(`{"accountId":"one","symbol":"ETH","orderId":"12","planId":"other"}`)
	if _, err := previewDraftTradeCancel(t.Context(), s, "", mixed); err == nil {
		t.Fatal("preview accepted mixed targets")
	}
	if _, err := executeDraftTradeCancel(t.Context(), s, "", mixed); err == nil {
		t.Fatal("dispatch accepted mixed targets")
	}
	draft, err := previewDraftTradeCancel(t.Context(), s, "", []byte(`{"accountId":"venue:one","symbol":"ETH","orderId":"12"}`))
	if err != nil || draft.Summary != "Cancel one:ETH #12" {
		t.Fatal(draft.Summary, err)
	}
	result, err := executeDraftTradeCancel(t.Context(), s, "", []byte(draft.PayloadJSON))
	if err != nil {
		t.Fatal(err)
	}
	receipt, ok := result.(map[string]any)
	if !ok || receipt["status"] != "canceled" || receipt["accountId"] != "one" || receipt["symbol"] != "ETH" || receipt["orderId"] != "12" {
		t.Fatal(result)
	}
	for _, v := range [][2]string{{"ETH", "0"}, {"ETH", "bad"}, {"", "12"}} {
		if err := s.orderChanges().CancelAccount(t.Context(), &s.hl, &s.lt, "one", v[0], v[1], ""); err == nil {
			t.Errorf("accepted unbound cancellation %q", v)
		}
	}
}

func TestOrderBoundaryLighterTrigger(t *testing.T) {
	m := lighter.MarketMeta{Symbol: "ETH", SizeDecimals: 3, PriceDecimals: 2, MarkPrice: 100}
	req := tradeexec.OrderTerms{Side: "sell", Quantity: 1, OrderType: "trigger", TriggerPrice: 90, TriggerIsMarket: true, TPSL: "tp"}
	if _, err := tradeexec.ResolveLighterOrder(m, req, 100, 0); err != nil {
		t.Fatal(err)
	}
	req.TPSL = "typo"
	if _, err := tradeexec.ResolveLighterOrder(m, req, 100, 0); err == nil {
		t.Fatal("unknown protection silently became a stop-loss")
	}
}

func TestOrderBoundaryPreparedChange(t *testing.T) {
	s := fixtureStore(t)
	prep := &tradeexec.LighterAction{ID: "prepare", SessionHash: "session", AccountID: "one", Network: "testnet", Kind: tradeexec.LTPrepKindModify, RequestFingerprint: "original", BindingDigest: "digest", ExpiresAt: s.now().Add(time.Minute)}
	s.reviews.KeepLighter(s.now(), prep)
	for _, via := range [][2]string{{"prepare", ""}, {"", "digest"}} {
		if _, ok := s.reviews.Lighter(s.now(), "session", "one", tradeexec.LTPrepKindModify, via[0], via[1], "different-order"); ok {
			t.Errorf("accepted a different modification via %v", via)
		}
		if _, ok := s.reviews.Lighter(s.now(), "session", "one", tradeexec.LTPrepKindModify, via[0], via[1], "original"); !ok {
			t.Fatal("lost original review")
		}
	}
}

func TestVenuePreparedReviewLifetime(t *testing.T) {
	s := fixtureStore(t)
	expiry := s.now().Add(time.Minute)
	s.reviews.KeepHL(s.now(), &tradeexec.HyperliquidAction{ID: "hl", SessionHash: "session", AccountID: "one", Kind: tradeexec.HLPrepKindOrder, BindingDigest: "original", RequestFingerprint: "order", ExpiresAt: expiry})
	s.reviews.KeepLighter(s.now(), &tradeexec.LighterAction{ID: "lt", SessionHash: "session", AccountID: "one", Kind: tradeexec.LTPrepKindModify, BindingDigest: "original", RequestFingerprint: "order", ExpiresAt: expiry})
	for _, digest := range []string{"original", "changed"} {
		_, hl := s.reviews.HL(s.now(), "session", "one", tradeexec.HLPrepKindOrder, "hl", digest, "order")
		_, lt := s.reviews.Lighter(s.now(), "session", "one", tradeexec.LTPrepKindModify, "lt", digest, "order")
		if hl != (digest == "original") || lt != (digest == "original") {
			t.Error("prepare ID overrode mismatched approval digest")
		}
	}
	if err := s.closeWorkspaceServices(); err != nil {
		t.Fatal(err)
	}
	_, hl := s.reviews.HL(s.now(), "session", "one", tradeexec.HLPrepKindOrder, "hl", "original", "order")
	_, lt := s.reviews.Lighter(s.now(), "session", "one", tradeexec.LTPrepKindModify, "lt", "original", "order")
	if hl || lt {
		t.Error("prepared action survived workspace detach")
	}
}

func TestK2DrawdownHTTP(t *testing.T) {
	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	request := func(method, path string, status int) trade.PortfolioDrawdownStatus {
		t.Helper()
		r := stage4Req(ts.Config.Handler, method, ts.URL, "/api/v1/trade/"+path, "{}", token, ts.URL, csrf)
		if r.Code != status || strings.Contains(r.Body.String(), "venue-accounts.json") || strings.Contains(r.Body.String(), s.dir) {
			t.Errorf("%s status %d or internal error detail exposed", path, r.Code)
		}
		var got trade.PortfolioDrawdownStatus
		if status == 200 {
			if err := json.Unmarshal(r.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
		}
		return got
	}
	cold := func() {
		t.Helper()
		if _, err := os.Stat(filepath.Join(s.dir, "trade", "trade.sqlite")); !os.IsNotExist(err) || s.tradeSlot.published() != nil {
			t.Error("read or rejected valuation initialized trading")
		}
	}
	if got := request("GET", "drawdown", 200); got.TotalEquityUSD != 0 || got.Tripped || len(got.Venues) != 0 || got.SizingScale != 1 {
		t.Fatal("invalid empty portfolio")
	}
	cold()
	if err := s.writeVenueFixture([]venueAccountRecord{{VenueAccountPublic: VenueAccountPublic{ID: "b", Venue: "lighter", AccountType: "lighter_api", Network: "mainnet", LighterAccountIndex: 7, HasCredentials: true}}}); err != nil {
		t.Fatal(err)
	}
	request("GET", "drawdown", 500)
	request("POST", "drawdown/reset", 500)
	cold()
	if err := os.WriteFile(s.venueFixturePath(), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	request("GET", "drawdown", 500)
	request("POST", "drawdown/reset", 500)
	if err := s.writeVenueFixture(nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.portfolioDrawdown(ctx, trade.DrawdownReset, nil); err == nil {
		t.Error("cancelled reset succeeded")
	}
	cold()
}

func TestK2DrawdownExistingLedger(t *testing.T) {
	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	svc, err := trade.NewService(trade.Config{DataDir: s.dir, Now: s.now})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = svc.EvaluateDrawdown(t.Context(), 100, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err = svc.Close(); err != nil {
		t.Fatal(err)
	}
	r := stage4Req(ts.Config.Handler, "GET", ts.URL, "/api/v1/trade/drawdown", "", token, ts.URL, csrf)
	var v trade.PortfolioDrawdownStatus
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &v) != nil || v.DailyPeakEquityUSD != 100 || v.DrawdownUSD != 100 {
		t.Fatalf("missing persisted valuation: %+v", v)
	}
	if s.tradeSlot.published() != nil {
		t.Error("GET started recovery on an unopened ledger")
	}
	db, err := sql.Open("sqlite", filepath.Join(s.dir, "trade", "trade.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("UPDATE trade_policy SET payload_json='{' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	failed := stage4Req(ts.Config.Handler, "GET", ts.URL, "/api/v1/trade/drawdown", "", token, ts.URL, csrf)
	if failed.Code != 500 || strings.Contains(failed.Body.String(), "unexpected end") || strings.Contains(failed.Body.String(), "read trade risk policy") {
		t.Fatalf("unsafe policy failure: %d %s", failed.Code, failed.Body)
	}
}

func TestTradeSnapshotPollingLeavesControlsAvailable(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	const origin = "http://127.0.0.1:7331"
	h, err := NewHTTPHandler(s, origin, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	token := claimFixture(t, s)
	get := func(path string, want int) {
		t.Helper()
		r := stage4Req(h, http.MethodGet, origin, "/api/v1/trade/"+path, "", token, origin, csrfToken(token))
		if r.Code != want {
			t.Fatalf("GET %s = %d, want %d", path, r.Code, want)
		}
	}
	for range 90 {
		get("accounts", http.StatusOK)
		get("state", http.StatusOK)
	}
	get("accounts", http.StatusTooManyRequests)
	get("state", http.StatusTooManyRequests)
	get("bots", http.StatusOK)
	// A malformed stop must reach method validation without changing trade state.
	get("kill", http.StatusMethodNotAllowed)
}

func TestBlock3GapJournalRestart(t *testing.T) {
	ctx := t.Context()
	dir := fixtureDir(t)
	now := time.Unix(1800000000, 0).UTC()
	for pass := range 2 {
		s, err := openStoreWithTaskSecrets(dir, fixtureTaskSecrets{})
		if err != nil {
			t.Fatal(err)
		}
		s.providerFixture = true
		svc, err := trade.NewService(trade.Config{
			DataDir: dir, Now: func() time.Time { return now },
			MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
				return []marketdata.Candle{{Time: now.Unix(), Open: 100, High: 100, Low: 100, Close: 100}}, nil
			},
			OnPaperPositionClosed: func(ctx context.Context, pos trade.PaperPosition, price float64, why string) error {
				return s.journalSources().RecordPaperClose(ctx, pos, price, why, nil)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if pass == 0 {
			start, zero := 1000., 0.
			if _, err = svc.UpdatePaperAccount(ctx, trade.PaperAccountUpdate{InitialCapitalUSD: &start, TakerFeeBps: &zero, MakerFeeBps: &zero, SlippageBps: &zero}); err != nil {
				t.Fatal(err)
			}
			if _, err = svc.SubmitOrder(ctx, trade.OrderRequest{ExecutionMode: trade.ExecutionModePaper, AccountID: "paper", Venue: "hyperliquid", Symbol: "ETH", Strategy: trade.StrategyMarket, Side: trade.SideBuy, Quantity: 50, Leverage: 10, MarginMode: "isolated", StopPrice: 97}); err != nil {
				t.Fatal(err)
			}
			now = now.Add(time.Second)
			if _, err = svc.ProcessTick(ctx, "hyperliquid", "ETH", 70, now.Unix()); err != nil {
				t.Fatal(err)
			}
		}
		snap, err := svc.GetSnapshot(ctx)
		if err != nil || snap.PaperAccount == nil || snap.PaperAccount.CashUSD != 500 || snap.PaperAccount.OpenPositionsCount != 0 || len(snap.PaperFills) != 2 || snap.Policy.Simulation.Paper.DailyLossUSD != 500 {
			t.Fatalf("pass=%d account=%+v fills=%d loss=%v err=%v", pass, snap.PaperAccount, len(snap.PaperFills), snap.Policy.Simulation.Paper.DailyLossUSD, err)
		}
		d, err := s.deskService()
		if err != nil {
			t.Fatal(err)
		}
		entries, err := d.ListJournalFiltered(ctx, desk.JournalFilter{Source: "paper", Limit: 10})
		if err != nil || len(entries) != 1 || entries[0].PnLUSD != -500 || entries[0].ExitPrice != 70 {
			t.Fatalf("pass=%d journal=%+v err=%v", pass, entries, err)
		}
		if err = svc.Close(); err != nil {
			t.Fatal(err)
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTradeEmergencyCapacity(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	now := time.Now().UTC().Truncate(time.Hour)
	s.now = func() time.Time { return now }
	ts, token, csrf := startV2HTTPTestServer(t, s)
	post := func(path, body string, want int) []byte {
		t.Helper()
		r := stage4Req(ts.Config.Handler, http.MethodPost, ts.URL, "/api/v1/trade/"+path, body, token, ts.URL, csrf)
		if r.Code != want {
			t.Fatalf("%s: got %d, want %d", path, r.Code, want)
		}
		return r.Body.Bytes()
	}
	var plan trade.OrderPlan
	if err := json.Unmarshal(post("orders", `{"venue":"binance","symbol":"BTCUSDT","mode":"bot","strategy":"dca","side":"buy","quantity":0.02,"slices":4,"intervalSeconds":60}`, 200), &plan); err != nil || plan.ID == "" {
		t.Fatal("missing fixture plan", err)
	}
	for range 179 {
		post("state", "{}", 405)
	}
	post("orders", "{}", 429)
	post("orders/"+plan.ID+"/cancel", "{}", 200)
	for range 179 {
		post("orders/missing/cancel", "{}", 404)
	}
	post("orders/missing/cancel", "{}", 429)
	post("kill", `{"active":true,"reason":"test stop"}`, 200)
}

func TestTradeCancelRevision(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)
	call := func(method, path, body string) (int, []byte) {
		rec := stage4Req(ts.Config.Handler, method, ts.URL, "/api/v1/trade/"+path, body, token, ts.URL, csrf)
		return rec.Code, rec.Body.Bytes()
	}
	status, data := call("POST", "orders", `{"venue":"hyperliquid","symbol":"ETH","interval":"1h","mode":"manual","strategy":"limit","side":"buy","quantity":1,"entryPrice":1}`)
	var p trade.OrderPlan
	if status != 200 || json.Unmarshal(data, &p) != nil || p.Status != trade.StatusActive {
		t.Fatalf("fixture %d %s", status, data)
	}
	path := "orders/" + p.ID + "/cancel"
	for _, body := range []string{`null`, `{"cancelRevision":null}`, `{"cancelRevision":""}`, `{"cancelRevision":" "}`, `{"cancelRevision":3}`, `{"cancelRevision":"stale"}`, `{"cancelRevision":`, `{"wrong":true}`} {
		if code, _ := call("POST", path, body); code != 400 {
			t.Fatalf("unsafe cancel %s returned %d", body, code)
		}
	}
	revision := func() string {
		status, data := call("GET", "state", "")
		var state struct {
			Plans []struct{ ID, CancelRevision string }
		}
		if status != 200 || json.Unmarshal(data, &state) != nil {
			t.Fatalf("snapshot %d", status)
		}
		for _, plan := range state.Plans {
			if plan.ID == p.ID && plan.CancelRevision != "" {
				return `{"cancelRevision":"` + plan.CancelRevision + `"}`
			}
		}
		t.Fatal("missing active revision")
		return ""
	}
	old := revision()
	if status, _ = call("PATCH", "orders/"+p.ID, `{"entryPrice":2}`); status != 200 {
		t.Fatalf("edit %d", status)
	}
	if status, _ = call("POST", path, old); status != 400 {
		t.Fatalf("stale cancellation %d", status)
	}
	if status, _ = call("POST", path, revision()); status != 200 {
		t.Fatalf("current cancellation %d", status)
	}
}

func TestStopFailedResumeKeepsPeers(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	if _, err := s.custodyBackend(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.tasksEngine(); err != nil {
		t.Fatal(err)
	}
	if k, err := s.syncGlobalKill(ctx, true, "fixture stop", "owner"); err != nil || !k.Active {
		t.Fatal("fixture stop", err)
	}
	db, err := sql.Open("sqlite", filepath.Join(s.dir, "trade", "trade.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TRIGGER reject_resume BEFORE UPDATE ON trade_kill WHEN NEW.active=0 BEGIN SELECT RAISE(ABORT,'test resume failure'); END"); err != nil {
		t.Fatal(err)
	}
	if k, err := s.syncGlobalKill(ctx, false, "fixture resume", "owner"); err == nil || !k.Active {
		t.Fatal("failed resume lost local latch", err)
	}
	check := func(s *Store) {
		t.Helper()
		cs, st, err := s.stopSigner(ctx)
		if err != nil || cs == nil || !st.Active || st.UpdatedBy != "trade-stop" {
			t.Error("signer was released", err)
		}
		auto, err := s.automationService()
		if err != nil || !auto.IsKillSwitchActive(ctx) {
			t.Error("automation was released", err)
		}
		if ts, err := s.tradeService(); err != nil || !ts.IsKillSwitchActive(ctx) {
			t.Error("local stop lost", err)
		}
	}
	check(s)
	if _, err = db.Exec("DROP TRIGGER reject_resume"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = reopenFixtureStore(t, s.dir)
	s.providerFixture = true
	check(s)
	if k, err := s.syncGlobalKill(ctx, false, "explicit retry", "owner"); err != nil || k.Active || s.isGlobalKillActive(ctx) {
		t.Fatal("explicit resume failed", err)
	}
}

func TestStopInterruptedResumeColdRecovery(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	if err := s.recoverInterruptedResume(ctx); err != nil || s.tradeSlot.published() != nil {
		t.Fatal("empty startup opened Trade", err)
	}
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.syncGlobalKill(ctx, true, "original stop", "owner"); err != nil {
		t.Fatal(err)
	}
	ts, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	// Exit the resume path after a peer has released but before local commit.
	func() {
		defer func() {
			if p := recover(); p != "interrupt" {
				t.Fatalf("expected fixture interruption, got %v", p)
			}
		}()
		_, _ = ts.ChangeStop(ctx, false, "resume", "owner", trade.StopControl{Name: "peer", Apply: func(c context.Context, active bool, reason string) error {
			if _, err := cs.SetGlobalFreeze(c, false, "resume", "trade-stop"); err != nil {
				t.Fatal(err)
			}
			panic("interrupt")
		}})
	}()
	if st, err := cs.GetGlobalFreeze(ctx); err != nil || st.Active {
		t.Fatal("interruption missed release", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = reopenFixtureStore(t, s.dir)
	s.providerFixture = true
	if err := s.recoverInterruptedResume(ctx); err != nil {
		t.Fatal(err)
	}
	_, st, err := s.stopSigner(ctx)
	if err != nil || !st.Active || st.Reason != "original stop" || !s.isGlobalKillActive(ctx) {
		t.Fatal("cold recovery failed", st, err)
	}
	// Once acknowledged, another startup check must not repeat the recovery.
	db, err := sql.Open("sqlite", filepath.Join(s.dir, "trade", "trade.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var pending bool
	if err = db.QueryRow("SELECT resume_pending FROM trade_kill WHERE id=1").Scan(&pending); err != nil || pending {
		t.Fatal("recovery not acknowledged", err)
	}
	if err := s.recoverInterruptedResume(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s.syncGlobalKill(ctx, false, "explicit retry", "owner"); err != nil || s.isGlobalKillActive(ctx) {
		t.Fatal("retry failed", err)
	}
}
