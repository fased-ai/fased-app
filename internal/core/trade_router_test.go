package core

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestTradeRouterAccountsBotsDeskUnificationAndKillSwitch(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. Default /api/v1/trade/accounts includes Paper.
	accResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/accounts", "", token, "", "", "application/json")
	rawAcc, _ := io.ReadAll(accResp.Body)
	accResp.Body.Close()
	if accResp.StatusCode != http.StatusOK || !strings.Contains(string(rawAcc), `"id":"paper"`) {
		t.Fatalf("GET /api/v1/trade/accounts failed: code=%d body=%s", accResp.StatusCode, rawAcc)
	}

	// 2. Create Solana trading wallet (via custody) + enable a feed. Only the wallet is an account.
	wResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf, `{"name":"Desk Hot SOL","role":"trading","rpcUrl":"https://api.mainnet-beta.solana.com"}`, "application/json")
	wResp.Body.Close()
	if wResp.StatusCode != http.StatusOK {
		t.Fatalf("create wallet failed: %d", wResp.StatusCode)
	}
	hlResp := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/data-plugins/hyperliquid", ts.URL, token, csrf, `{"enabled":true,"dataFeedEnabled":true,"tradingEnabled":true}`, "application/json")
	hlResp.Body.Close()
	if hlResp.StatusCode != http.StatusOK {
		t.Fatalf("enable hyperliquid plugin failed: %d", hlResp.StatusCode)
	}

	// An unconnected wallet starts with zero authority. Grant manual access
	// explicitly in this test-owned store before using it as a positive control.
	if opts := s.tradeAccounts().List(t.Context()); len(opts) != 1 || opts[0].ID != "paper" {
		t.Fatalf("unconnected wallet or feed listed: %+v", opts)
	}
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	wallets, err := cs.ListWallets(t.Context())
	if err != nil || len(wallets) != 1 {
		t.Fatalf("wallet fixture: %d %v", len(wallets), err)
	}
	if _, err = cs.UpdateConnections(t.Context(), wallets[0].ID, custody.ReadyConnectionsForRole(custody.RoleTrading), "owner"); err != nil {
		t.Fatal(err)
	}
	s.ConfigureLiveCustody(true)
	accResp2 := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/accounts", "", token, "", "", "application/json")
	rawAcc2, _ := io.ReadAll(accResp2.Body)
	accResp2.Body.Close()
	if !strings.Contains(string(rawAcc2), `"kind":"solana"`) || strings.Contains(string(rawAcc2), `"id":"plugin:hyperliquid"`) {
		t.Fatalf("expected trading wallet without a feed-only exchange in trade/accounts: %s", rawAcc2)
	}

	s.ConfigureLiveCustody(false)
	// 3. Live order when --execution-profile=off MUST return an explicit error (no fake paper fill).
	liveResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{
		"venue":"hyperliquid","symbol":"BTC","side":"buy","quantity":0.1,"strategy":"market","mode":"manual","accountId":"plugin:hyperliquid","executionMode":"live"
	}`, "application/json")
	rawLive, _ := io.ReadAll(liveResp.Body)
	liveResp.Body.Close()
	if liveResp.StatusCode == http.StatusOK {
		t.Fatalf("expected live order rejection when execution-profile=off, got 200: %s", rawLive)
	}

	// 4. Save a FasedScript signal -> create bot -> start bot -> evaluate -> check unified trade/state.
	ql, err := s.quantLabService()
	if err != nil {
		t.Fatalf("quantLabService: %v", err)
	}
	scriptRec, err := ql.SaveScript(t.Context(), quantlab.ScriptInput{
		ID:     "always-long-test",
		Name:   "Always Long Test",
		Source: "strategy({ long: close > 0 });",
	})
	if err != nil {
		t.Fatalf("SaveScript: %v", err)
	}

	botResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/bots", ts.URL, token, csrf, `{
		"name":"Test Script Bot","kind":"fasedscript","accountId":"paper","venue":"hyperliquid","symbol":"BTC","interval":"1h","scriptId":"`+scriptRec.ID+`","maxNotionalUsd":100
	}`, "application/json")
	rawBot, _ := io.ReadAll(botResp.Body)
	botResp.Body.Close()
	if botResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/trade/bots failed: code=%d body=%s", botResp.StatusCode, rawBot)
	}
	var createdBot struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rawBot, &createdBot); err != nil || createdBot.ID == "" {
		t.Fatalf("decode bot failed: %v body=%s", err, rawBot)
	}

	startResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/bots/"+createdBot.ID+"/start", ts.URL, token, csrf, `{}`, "application/json")
	startResp.Body.Close()
	if startResp.StatusCode != http.StatusOK {
		t.Fatalf("start bot failed: %d", startResp.StatusCode)
	}

	tradeSvc, err := s.tradeService()
	if err != nil {
		t.Fatalf("tradeService: %v", err)
	}
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	saved, err := eng.Store().GetTask(t.Context(), createdBot.ID)
	if err != nil || saved.Status != tasks.StatusActive || saved.Attachments.GrantID == "" || saved.Attachments.ScriptDigests[scriptRec.ID] == "" {
		t.Fatalf("missing active pinned strategy Task: %v %v", saved.Status, err)
	}
	eng.Tick(t.Context())
	deadline := time.Now().Add(5 * time.Second)
	for {
		runs, err := eng.Store().ListRuns(t.Context(), createdBot.ID, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) == 1 && runs[0].Status == "completed" && runs[0].TriggerSource == "scheduler" && runs[0].ActionTaken == "trade_order_routed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected one scheduled strategy order: %+v", runs)
		}
		time.Sleep(10 * time.Millisecond)
	}
	again, err := eng.RunTaskNow(t.Context(), createdBot.ID, tasks.RunInput{TriggerSource: "manual"})
	if err != nil || again.ActionTaken != "strategy_hold" {
		t.Fatalf("same-bar replay: %+v %v", again, err)
	}

	// 5. Submit leveraged Paper order directly into unified trade.sqlite ledger and verify in trade/state.
	paperOrd := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{"venue":"hyperliquid","symbol":"ETH","strategy":"market","side":"buy","quantity":0.5,"leverage":5}`, "application/json")
	paperOrdRaw, _ := io.ReadAll(paperOrd.Body)
	paperOrd.Body.Close()
	if paperOrd.StatusCode != http.StatusOK && paperOrd.StatusCode != http.StatusCreated {
		t.Fatalf("POST paper trade order failed (%d): %s", paperOrd.StatusCode, paperOrdRaw)
	}

	stResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/state", "", token, "", "", "application/json")
	rawSt, _ := io.ReadAll(stResp.Body)
	stResp.Body.Close()
	if stResp.StatusCode != http.StatusOK || !strings.Contains(string(rawSt), `"botId":"`+createdBot.ID+`"`) {
		t.Fatalf("expected bot order in trade/state: %s", rawSt)
	}
	if !strings.Contains(string(rawSt), `"paperAccount"`) || !strings.Contains(string(rawSt), `"paperPositions"`) || !strings.Contains(string(rawSt), `"ETH"`) {
		t.Fatalf("expected unified Paper account & position in trade/state: %s", rawSt)
	}

	// 6. Global kill switch immediately pauses running bots and revokes Task authority.
	killResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/kill", ts.URL, token, csrf, `{"active":true,"reason":"emergency stop"}`, "application/json")
	killResp.Body.Close()
	if killResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/trade/kill failed: %d", killResp.StatusCode)
	}
	botsAfterKill, _ := tradeSvc.ListBots(t.Context())
	if len(botsAfterKill) != 1 || botsAfterKill[0].Status != "paused" {
		t.Fatalf("expected kill switch to immediately pause running bot, got %+v", botsAfterKill)
	}
	saved, err = eng.Store().GetTask(t.Context(), createdBot.ID)
	if err != nil || saved.Status == tasks.StatusActive || saved.NextRunAt != 0 {
		t.Fatal("kill did not revoke strategy Task", err)
	}
	if _, err := eng.ActiveGrant(t.Context(), saved.ID, saved.PolicyHash); err == nil {
		t.Fatal("old strategy grant usable after kill")
	}
}
