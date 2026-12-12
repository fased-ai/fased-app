package core

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestPR6F2_WalkForwardAndMonteCarloHTTPAndMCP(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. POST /api/v1/lab/walk-forward
	wfResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/lab/walk-forward", ts.URL, token, csrf, `{
		"scriptId": "ema-rsi-trend",
		"folds": 4,
		"trainRatio": 0.60,
		"mode": "expanding",
		"objective": "sharpe",
		"config": {"venue":"hyperliquid","symbol":"BTC","interval":"1h","limit":320,"initialCapital":10000}
	}`, "application/json")
	defer wfResp.Body.Close()
	if wfResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/lab/walk-forward status = %d", wfResp.StatusCode)
	}
	var wf quantlab.WalkForwardResult
	if err := json.NewDecoder(wfResp.Body).Decode(&wf); err != nil {
		t.Fatalf("decode walk-forward: %v", err)
	}
	if len(wf.Folds) != 4 || wf.Verdict == "" {
		t.Fatalf("unexpected walk-forward result: folds=%d verdict=%q", len(wf.Folds), wf.Verdict)
	}

	// 2. POST /api/v1/lab/monte-carlo
	mcResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/lab/monte-carlo", ts.URL, token, csrf, `{
		"scriptId": "ema-rsi-trend",
		"iterations": 250,
		"method": "iid_bootstrap",
		"ruinThresholdPct": 45,
		"seed": 99,
		"config": {"venue":"hyperliquid","symbol":"BTC","interval":"1h","limit":360,"initialCapital":10000}
	}`, "application/json")
	defer mcResp.Body.Close()
	if mcResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/lab/monte-carlo status = %d", mcResp.StatusCode)
	}
	var mc quantlab.MonteCarloResult
	if err := json.NewDecoder(mcResp.Body).Decode(&mc); err != nil {
		t.Fatalf("decode monte-carlo: %v", err)
	}
	if mc.Iterations != 250 || len(mc.EquityBands) < 2 || len(mc.DrawdownBreaches) != 5 {
		t.Fatalf("unexpected monte-carlo result: iters=%d bands=%d breaches=%d", mc.Iterations, len(mc.EquityBands), len(mc.DrawdownBreaches))
	}

	// 3. Read-only MCP tools run_walk_forward & run_monte_carlo
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "run_walk_forward",
			body: `{"jsonrpc":"2.0","id":701,"method":"tools/call","params":{"name":"run_walk_forward","arguments":{"scriptId":"ema-rsi-trend","venue":"hyperliquid","symbol":"BTC","interval":"1h","limit":320,"folds":3}}}`,
		},
		{
			name: "run_monte_carlo",
			body: `{"jsonrpc":"2.0","id":702,"method":"tools/call","params":{"name":"run_monte_carlo","arguments":{"scriptId":"ema-rsi-trend","venue":"hyperliquid","symbol":"BTC","interval":"1h","limit":360,"iterations":150,"method":"shuffle"}}}`,
		},
	} {
		resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp", ts.URL, token, csrf, tc.body, "application/json")
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("MCP %s status = %d", tc.name, resp.StatusCode)
		}
		var rpc struct {
			Error  any `json:"error"`
			Result struct {
				IsError bool `json:"isError"`
			} `json:"result"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&rpc); err != nil {
			t.Fatalf("decode MCP %s: %v", tc.name, err)
		}
		if rpc.Error != nil || rpc.Result.IsError {
			t.Fatalf("MCP %s returned error: err=%+v isError=%v", tc.name, rpc.Error, rpc.Result.IsError)
		}
	}
}

func TestPR6F2_MacroAutoGuard_TradingAndNewsActions(t *testing.T) {
	var seenInput tasks.RunInput
	eng, err := tasks.NewEngine(tasks.Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return time.Date(2026, 6, 15, 12, 20, 0, 0, time.UTC) },
		IsMacroWindow: func(ctx context.Context, preMin, postMin int, impacts []string) (bool, string) {
			if preMin >= 15 {
				return true, "US CPI YoY (CPI, T-10m) at 12:30 UTC"
			}
			return false, ""
		},
		DomainRunner: func(ctx context.Context, task tasks.Task, input tasks.RunInput) (tasks.RunOutput, error) {
			seenInput = input
			return tasks.RunOutput{Status: "completed", ActionTaken: "ran", DecisionSummary: "ok"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	// 1. News-domain task with MacroBlackoutMin=30 (seeded by #news/calendar) MUST be paused.
	newsTask, err := eng.CreateTask(t.Context(), tasks.Task{
		Name:          "CPI Guard News Task",
		GoalDomain:    tasks.GoalNews,
		GoalObjective: "Pause around CPI",
		ScheduleKind:  tasks.ScheduleInterval,
		ScheduleSpec:  tasks.ScheduleSpec{IntervalSec: 300},
		Status:        tasks.StatusActive,
		Constraints:   tasks.TaskConstraints{MacroBlackoutMin: 30},
	})
	if err != nil {
		t.Fatalf("CreateTask news: %v", err)
	}
	runNews, err := eng.RunTaskNow(t.Context(), newsTask.ID, tasks.RunInput{TriggerSource: "manual"})
	if err != nil {
		t.Fatalf("RunTaskNow news: %v", err)
	}
	if runNews.Status != "skipped" || runNews.ActionTaken != "macro_risk_gate" {
		t.Fatalf("expected news macro auto-guard skip, got status=%s action=%s", runNews.Status, runNews.ActionTaken)
	}

	// 2. Trading-domain task with action=reduce_size passes MacroSizeMultiplier=0.5 cleanly.
	reduceTask, err := eng.CreateTask(t.Context(), tasks.Task{
		Name:          "Halve Size on CPI",
		GoalDomain:    tasks.GoalTrading,
		GoalObjective: "Halve size during macro window",
		ScheduleKind:  tasks.ScheduleInterval,
		ScheduleSpec:  tasks.ScheduleSpec{IntervalSec: 300},
		Status:        tasks.StatusActive,
		Constraints: tasks.TaskConstraints{
			MacroGuard: &tasks.MacroGuardConfig{
				Enabled:        true,
				PreEventMin:    15,
				PostEventMin:   15,
				Impacts:        []string{"high"},
				Action:         "reduce_size",
				SizeMultiplier: 0.5,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask reduce: %v", err)
	}
	runRed, err := eng.RunTaskNow(t.Context(), reduceTask.ID, tasks.RunInput{TriggerSource: "manual"})
	if err != nil {
		t.Fatalf("RunTaskNow reduce: %v", err)
	}
	if runRed.Status != "completed" || !seenInput.MacroGuardActive || seenInput.MacroGuardAction != "reduce_size" || seenInput.MacroSizeMultiplier != 0.5 {
		t.Fatalf("expected reduce_size macro guard context, got run=%+v input=%+v", runRed, seenInput)
	}

	// 3. Trading-domain task with action=switch_regime passes MacroRegimeOverride="trend".
	regimeTask, err := eng.CreateTask(t.Context(), tasks.Task{
		Name:          "Regime Switch on FOMC",
		GoalDomain:    tasks.GoalTrading,
		GoalObjective: "Switch grid to trend",
		ScheduleKind:  tasks.ScheduleInterval,
		ScheduleSpec:  tasks.ScheduleSpec{IntervalSec: 300},
		Status:        tasks.StatusActive,
		Constraints: tasks.TaskConstraints{
			MacroGuard: &tasks.MacroGuardConfig{
				Enabled:      true,
				PreEventMin:  20,
				PostEventMin: 15,
				Impacts:      []string{"high"},
				Action:       "switch_regime",
				RegimeTarget: "trend",
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask regime: %v", err)
	}
	runReg, err := eng.RunTaskNow(t.Context(), regimeTask.ID, tasks.RunInput{TriggerSource: "manual"})
	if err != nil {
		t.Fatalf("RunTask regime: %v", err)
	}
	if runReg.Status != "completed" || !seenInput.MacroGuardActive || seenInput.MacroGuardAction != "switch_regime" || seenInput.MacroRegimeOverride != "trend" {
		t.Fatalf("expected switch_regime macro guard context, got run=%+v input=%+v", runReg, seenInput)
	}

	// 4. Verify ActiveMacroWindowFromEvents supports asymmetric pre/post & impact filtering.
	now := time.Date(2026, 6, 15, 12, 20, 0, 0, time.UTC)
	events := []marketdata.EconomicCalendarEvent{
		{ID: "e1", Title: "US Core CPI", ShortLabel: "CPI", Impact: "medium", Time: now.Add(10 * time.Minute).Unix()},
	}
	if ok, _, _ := marketdata.ActiveMacroWindowFromEvents(now, events, 15, 15, []string{"high"}); ok {
		t.Fatal("high-only filter should not trigger on medium-impact event")
	}
	if ok, ev, minTo := marketdata.ActiveMacroWindowFromEvents(now, events, 15, 15, []string{"high", "medium"}); !ok || ev.ID != "e1" || minTo != 10 {
		t.Fatalf("expected medium filter match at T-10m, got ok=%v ev=%+v minTo=%d", ok, ev, minTo)
	}
}

func TestPR6F2_PortfolioDrawdownBreaker_AndReduceOnlyExemption(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. Enable Portfolio Drawdown Circuit Breaker via PUT /api/v1/trade/policy (5% cap, pause_all).
	polResp := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/trade/policy", ts.URL, token, csrf, `{
		"maxOrderNotionalUsd": 25000,
		"maxDailyNotionalUsd": 100000,
		"maxDailyLossUsd": 500,
		"maxOpenPlans": 25,
		"drawdownBreakerEnabled": true,
		"maxDailyDrawdownPct": 5.0,
		"maxDailyDrawdownUsd": 400,
		"drawdownAction": "pause_all",
		"drawdownIncludeUnrealized": true
	}`, "application/json")
	defer polResp.Body.Close()
	if polResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/trade/policy status = %d", polResp.StatusCode)
	}

	// 2. Open a small paper BTC position so we can verify ReduceOnly close STILL succeeds after trip.
	openResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{
		"venue": "hyperliquid",
		"symbol": "BTC",
		"strategy": "market",
		"side": "buy",
		"quantity": 0.05,
		"leverage": 5
	}`, "application/json")
	defer openResp.Body.Close()
	if openResp.StatusCode != http.StatusOK {
		t.Fatalf("open paper position status = %d", openResp.StatusCode)
	}

	// 3. Seed peak equity via GET /api/v1/trade/drawdown.
	dd1Resp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/drawdown", ts.URL, token, "", "", "")
	defer dd1Resp.Body.Close()
	if dd1Resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/trade/drawdown status = %d", dd1Resp.StatusCode)
	}
	var dd1 trade.PortfolioDrawdownStatus
	if err := json.NewDecoder(dd1Resp.Body).Decode(&dd1); err != nil {
		t.Fatalf("decode dd1: %v", err)
	}
	if !dd1.Enabled || dd1.Tripped || dd1.DailyPeakEquityUSD <= 0 {
		t.Fatalf("expected enabled non-tripped breaker with peak equity, got %+v", dd1)
	}

	// 4. Accrue external live realized loss breaching $400 USD drawdown cap (and verify dedupe!).
	s.recordExternalFillLossOnce(t.Context(), "hl-fill:99001", 600.0)
	s.recordExternalFillLossOnce(t.Context(), "hl-fill:99001", 600.0) // duplicate must be ignored

	dd2Resp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/drawdown", ts.URL, token, "", "", "")
	defer dd2Resp.Body.Close()
	var dd2 trade.PortfolioDrawdownStatus
	if err := json.NewDecoder(dd2Resp.Body).Decode(&dd2); err != nil {
		t.Fatalf("decode dd2: %v", err)
	}
	if !dd2.Tripped || dd2.DailyRealizedLoss < 600.0 || dd2.DailyRealizedLoss > 601.0 {
		t.Fatalf("expected tripped breaker with single deduplicated $600 loss, got %+v", dd2)
	}

	// 5. New non-ReduceOnly entry MUST be rejected while tripped.
	blkResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{
		"venue": "hyperliquid",
		"symbol": "BTC",
		"strategy": "market",
		"side": "buy",
		"quantity": 0.01
	}`, "application/json")
	defer blkResp.Body.Close()
	if blkResp.StatusCode == http.StatusOK {
		t.Fatal("expected new non-reduceOnly order to be rejected while drawdown breaker is tripped")
	}

	// 6. ReduceOnly close MUST STILL SUCCEED even while breaker & MaxDailyLossUSD are breached!
	closeResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{
		"venue": "hyperliquid",
		"symbol": "BTC",
		"strategy": "market",
		"side": "sell",
		"quantity": 0.05,
		"reduceOnly": true
	}`, "application/json")
	defer closeResp.Body.Close()
	if closeResp.StatusCode != http.StatusOK {
		t.Fatalf("expected reduceOnly close to succeed while tripped, got %d", closeResp.StatusCode)
	}

	// 7. POST /api/v1/trade/drawdown/reset clears tripped state cleanly.
	rstResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/drawdown/reset", ts.URL, token, csrf, `{}`, "application/json")
	defer rstResp.Body.Close()
	if rstResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/trade/drawdown/reset status = %d", rstResp.StatusCode)
	}
	var dd3 trade.PortfolioDrawdownStatus
	if err := json.NewDecoder(rstResp.Body).Decode(&dd3); err != nil {
		t.Fatalf("decode dd3: %v", err)
	}
	if dd3.Tripped || dd3.SizingScale != 1.0 {
		t.Fatalf("expected reset breaker to clear tripped state, got %+v", dd3)
	}
}
