package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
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
		ReadPaperExposure: func(_ context.Context, id string) (tasks.PaperExposure, error) {
			return tasks.PaperExposure{TaskID: id, AsOf: time.Date(2026, 6, 15, 12, 20, 0, 0, time.UTC), InitialCapitalUSD: 100000}, nil
		},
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

	// 3. Check live-only equity via GET /api/v1/trade/drawdown.
	dd1Resp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/drawdown", ts.URL, token, "", "", "")
	defer dd1Resp.Body.Close()
	if dd1Resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/trade/drawdown status = %d", dd1Resp.StatusCode)
	}
	var dd1 trade.PortfolioDrawdownStatus
	if err := json.NewDecoder(dd1Resp.Body).Decode(&dd1); err != nil {
		t.Fatalf("decode dd1: %v", err)
	}
	if !dd1.Enabled || dd1.Tripped || dd1.DailyPeakEquityUSD != 0 {
		t.Fatalf("expected enabled breaker with no live equity from Paper, got %+v", dd1)
	}

	// 4. Accrue external live realized loss breaching $400 USD drawdown cap (and verify dedupe!).
	event := trade.ExternalLoss{Venue: "hyperliquid", Network: "mainnet", Account: "fixture", Market: "BTC", FillID: 99001, OccurredMS: s.now().UnixMilli(), LossE8: 600 * 100_000_000}
	for range 2 {
		if err := s.execution.RecordExternalFillLossOnce(t.Context(), event); err != nil {
			t.Fatal(err)
		}
	}

	dd2Resp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/drawdown", ts.URL, token, "", "", "")
	defer dd2Resp.Body.Close()
	var dd2 trade.PortfolioDrawdownStatus
	if err := json.NewDecoder(dd2Resp.Body).Decode(&dd2); err != nil {
		t.Fatalf("decode dd2: %v", err)
	}
	if dd2.Tripped || dd2.DrawdownUSD != 600 {
		t.Fatalf("GET must report the breach without applying it: %+v", dd2)
	}
	dd2, evalErr := s.EvaluatePortfolioDrawdown(t.Context())
	if evalErr != nil {
		t.Fatal(evalErr)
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

var lossTestTime = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

func lossFixture(t *testing.T, dir string, now time.Time) *Store {
	t.Helper()
	s := reopenFixtureStore(t, dir)
	s.providerFixture = true
	s.now = func() time.Time { return now }
	return s
}

func checkLoss(t *testing.T, s *Store, want float64) {
	t.Helper()
	ts, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	snap, err := ts.GetSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// The receipt tests count all verified losses, including fixtures on
	// independent Testnets. Only production loss can affect live headroom.
	total := snap.Policy.DailyLossUSD + snap.Policy.Simulation.Hyperliquid.DailyLossUSD + snap.Policy.Simulation.Lighter.DailyLossUSD
	if total != want {
		t.Errorf("daily loss got %v want %v", total, want)
	}
}

func lossFill(t *testing.T, s *Store, account, network string, oid, tid int64, at time.Time, loss float64, snapshot bool) error {
	t.Helper()
	addr := "0x1111111111111111111111111111111111111111"
	if account == "B" {
		addr = "0x2222222222222222222222222222222222222222"
	}
	data, err := json.Marshal(map[string]any{"isSnapshot": snapshot, "fills": []hyperliquid.UserFill{{Coin: "BTC", Px: "60000", Sz: "0.01", ClosedPnl: fmt.Sprint(-loss), Time: at.UnixMilli(), Oid: uint64(oid), Tid: tid, Side: "A"}}})
	if err != nil {
		t.Fatal(err)
	}
	ev := hyperliquid.UserStreamEvent{Channel: "userEvents", Network: network, User: addr, Data: data}
	rec := venueAccountRecord{VenueAccountPublic: VenueAccountPublic{ID: account, MainAddress: addr, Network: network, AccountType: "hyperliquid_api"}}
	return s.hl.HandleBoundHLNotifications(ev, tradeexec.HLStreamOrderBinding(rec, addr, ev))
}

func TestExternalLossSplitReplay(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	replay := func() {
		if err := lossFill(t, s, "A", "testnet", 77, 12, lossTestTime, 3, false); err != nil {
			t.Fatal(err)
		}
		if err := lossFill(t, s, "A", "testnet", 77, 11, lossTestTime.Add(-time.Second), 2, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := lossFill(t, s, "A", "testnet", 77, 11, lossTestTime.Add(-time.Second), 2, true); err != nil {
		t.Fatal(err)
	}
	checkLoss(t, s, 2)
	replay()
	checkLoss(t, s, 5)
	replay()
	checkLoss(t, s, 5)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = lossFixture(t, s.dir, lossTestTime)
	replay()
	checkLoss(t, s, 5)
}

func TestExternalLossRestartAndDay(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	send := func() { lossFill(t, s, "A", "testnet", 88, 20, lossTestTime, 2, false) }
	send()
	checkLoss(t, s, 2)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = lossFixture(t, s.dir, lossTestTime)
	send()
	checkLoss(t, s, 2)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	next := lossTestTime.Add(24 * time.Hour)
	s = lossFixture(t, s.dir, next)
	send()
	lossFill(t, s, "A", "testnet", 89, 21, lossTestTime, 4, false)
	checkLoss(t, s, 0)
	lossFill(t, s, "A", "testnet", 90, 22, next, 3, false)
	checkLoss(t, s, 3)
}

func TestExternalLossAccountAndNetwork(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	for _, id := range []string{"A", "B"} {
		for _, net := range []string{"mainnet", "testnet"} {
			lossFill(t, s, id, net, 77, 11, lossTestTime, 2, false)
		}
	}
	checkLoss(t, s, 8)
}

func TestExternalLossUnknownIdentity(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	lossFill(t, s, "A", "testnet", 77, 0, lossTestTime, 12, false)
	lossFill(t, s, "", "testnet", 78, 4, lossTestTime, 7, false)
	lossFill(t, s, "A", "testnet", 79, 5, time.UnixMilli(0), 9, false)
	checkLoss(t, s, 0)
}

func TestExternalLossRollback(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	checkLoss(t, s, 0)
	db, err := sql.Open("sqlite", filepath.Join(s.dir, "trade", "trade.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TRIGGER fail_loss BEFORE UPDATE ON trade_policy BEGIN SELECT RAISE(ABORT,'injected failure'); END"); err != nil {
		t.Fatal(err)
	}
	send := func() error { return lossFill(t, s, "A", "testnet", 83, 11, lossTestTime, 3, false) }
	if err := send(); err == nil || !strings.Contains(err.Error(), "injected failure") {
		t.Fatalf("missing SQLite error: %v", err)
	}
	checkLoss(t, s, 0)
	var n int
	if err := db.QueryRow("SELECT count(*) FROM trade_loss_receipts").Scan(&n); err != nil || n != 0 {
		t.Fatalf("orphan receipts=%d err=%v", n, err)
	}
	if _, err = db.Exec("DROP TRIGGER fail_loss"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := send(); err != nil {
			t.Fatal(err)
		}
	}
	checkLoss(t, s, 3)
}

func TestExternalLossLighterPositionIsNotFill(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	ev := lighter.UserWSEvent{Kind: "positions", Network: "testnet", AccountIndex: 5, IsSnapshot: true, Timestamp: 100, Positions: []lighter.AccountPosition{{MarketID: 1, RealizedPnL: -2}}}
	s.lt.HandleLighterUserStreamNotifications("A", ev)
	checkLoss(t, s, 0)
	ev.IsSnapshot = false
	for _, stamp := range []int64{101, 102, 100} {
		ev.Timestamp = stamp
		if err := s.lt.HandleLighterUserStreamNotifications("A", ev); !errors.Is(err, trade.ErrLossReconciliation) {
			t.Fatalf("unproven position update: %v", err)
		}
	}
	checkLoss(t, s, 0)
}

func TestExternalLossLegacyOpeningTotal(t *testing.T) {
	dir := fixtureDir(t)
	path := filepath.Join(dir, "trade")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(path, "trade.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	policy := trade.DefaultRiskPolicy()
	policy.DailyLossDay = lossTestTime.Format(time.DateOnly)
	policy.DailyLossUSD = 8
	policy.DailyNotionalUSD = 1234
	raw, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE trade_policy(id INTEGER PRIMARY KEY,payload_json TEXT NOT NULL,updated_at INTEGER NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO trade_policy VALUES(1,?,?)", string(raw), lossTestTime.Add(-time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	s := lossFixture(t, dir, lossTestTime)
	checkLoss(t, s, 8)
	// A legacy total has no per-fill receipts. Never add an older replay to it.
	if err := lossFill(t, s, "A", "testnet", 42, 1, lossTestTime.Add(-time.Hour), 2, false); !errors.Is(err, trade.ErrLossReconciliation) {
		t.Errorf("missing cutover warning: %v", err)
	}
	checkLoss(t, s, 8)
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = lossFixture(t, dir, lossTestTime.Add(time.Minute))
	lossFill(t, s, "A", "testnet", 42, 2, lossTestTime.Add(time.Second), 3, false)
	checkLoss(t, s, 11)
	ts, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	snap, err := ts.GetSnapshot(t.Context())
	if err != nil || snap.Policy.DailyNotionalUSD != 1234 {
		t.Errorf("opening notional changed: %+v %v", snap.Policy, err)
	}
}

func TestExternalLossAccountAlias(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	lossFill(t, s, "A", "testnet", 1, 123, lossTestTime, 3, false)
	lossFill(t, s, "alias", "testnet", 1, 123, lossTestTime, 3, false)
	checkLoss(t, s, 3)
}

func TestExternalLossSmallFills(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	for id := int64(1); id <= 3; id++ {
		lossFill(t, s, "A", "testnet", id, id, lossTestTime, 0.004, false)
	}
	checkLoss(t, s, 0.012)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = lossFixture(t, s.dir, lossTestTime)
	lossFill(t, s, "A", "testnet", 4, 4, lossTestTime, 0.004, false)
	checkLoss(t, s, 0.016)
}

func TestExternalLossVenueAndConcurrentReplay(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	// Exercise the receipt boundary with verified deltas. Position samples
	// cannot supply a Lighter execution loss and are checked separately.
	e := trade.ExternalLoss{Venue: "hyperliquid", Network: "testnet", Account: "5", Market: "BTC", FillID: 55, OccurredMS: lossTestTime.UnixMilli(), LossE8: 200_000_000}
	ctx := t.Context()
	errs := make(chan error, 16)
	for range cap(errs) {
		go func(ev trade.ExternalLoss) { errs <- s.execution.RecordExternalFillLossOnce(ctx, ev) }(e)
	}
	for range cap(errs) {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	checkLoss(t, s, 2)
	e.LossE8 = 300_000_000
	if err := s.execution.RecordExternalFillLossOnce(ctx, e); !errors.Is(err, trade.ErrLossReconciliation) {
		t.Fatalf("conflicting evidence: %v", err)
	}
	e.Venue = "lighter"
	for range 2 {
		if err := s.execution.RecordExternalFillLossOnce(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	checkLoss(t, s, 5)
}

func TestExternalLossRolloverWriteFailure(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	if err := lossFill(t, s, "A", "mainnet", 1, 12, lossTestTime, 5, false); err != nil {
		t.Fatal(err)
	}
	checkLoss(t, s, 5)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	next := lossTestTime.AddDate(0, 0, 1)
	s = lossFixture(t, s.dir, next)
	db, err := sql.Open("sqlite", filepath.Join(s.dir, "trade", "trade.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TRIGGER fail_carry BEFORE UPDATE ON trade_loss_state BEGIN SELECT RAISE(ABORT,'carry rejected'); END"); err != nil {
		t.Fatal(err)
	}
	send := func() error { return lossFill(t, s, "A", "mainnet", 2, 13, next, 2, false) }
	if err := send(); err == nil || !strings.Contains(err.Error(), "carry rejected") {
		t.Fatalf("expected rollback: %v", err)
	}
	var day string
	var amount float64
	if err = db.QueryRow("SELECT json_extract(payload_json,'$.dailyLossDay'),json_extract(payload_json,'$.dailyLossUsd') FROM trade_policy WHERE id=1").Scan(&day, &amount); err != nil || amount != 5 || day != lossTestTime.Format(time.DateOnly) {
		t.Fatalf("rollover leaked %s %v %v", day, amount, err)
	}
	if _, err = db.Exec("DROP TRIGGER fail_carry"); err != nil {
		t.Fatal(err)
	}
	if err := send(); err != nil {
		t.Fatal(err)
	}
	checkLoss(t, s, 2)
}

func TestExternalLossMixedBatchAndVault(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	const main = "0x1111111111111111111111111111111111111111"
	const vault = "0x2222222222222222222222222222222222222222"
	rec := venueAccountRecord{VenueAccountPublic: VenueAccountPublic{ID: "A", AccountType: "hyperliquid_api", Network: "testnet", MainAddress: main}}
	raw := json.RawMessage(fmt.Sprintf(`{"fills":[{"coin":"BTC","tid":0,"oid":1,"time":%d,"closedPnl":"-12"},{"coin":"BTC","tid":9,"oid":1,"time":%d,"closedPnl":"-2.00"},{"coin":"BTC","tid":10,"oid":1,"time":%d,"closedPnl":"3.00"}]}`, lossTestTime.UnixMilli(), lossTestTime.UnixMilli(), lossTestTime.UnixMilli()))
	for _, target := range []string{main, vault, main} {
		ev := hyperliquid.UserStreamEvent{Network: "testnet", User: target, Channel: "userEvents", Data: raw}
		if err := s.hl.HandleBoundHLNotifications(ev, tradeexec.HLStreamOrderBinding(rec, target, ev)); !errors.Is(err, trade.ErrLossReconciliation) {
			t.Fatalf("missing unbound fill error: %v", err)
		}
	}
	checkLoss(t, s, 4)
}

func TestDrawdownPauseRecoveryBeyondDashboard(t *testing.T) {
	ctx, dir := t.Context(), fixtureDir(t)
	s := lossFixture(t, dir, lossTestTime)
	svc, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	policy := trade.DefaultRiskPolicy()
	policy.DrawdownBreakerEnabled, policy.MaxDailyDrawdownUSD = true, 10
	if _, err = svc.UpdatePolicy(ctx, policy); err != nil {
		t.Fatal(err)
	}
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	create := func(id string, domain tasks.GoalDomain) {
		t.Helper()
		_, err := eng.Store().CreateTask(ctx, tasks.Task{ID: id, Name: id, GoalDomain: domain, GoalObjective: "Test drawdown", Status: tasks.StatusActive, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300}})
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := range 201 {
		create(fmt.Sprintf("trade_%03d", i), tasks.GoalTrading)
	}
	create("news", tasks.GoalNews)
	db, err := sql.Open("sqlite", filepath.Join(dir, "tasks", "tasks.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.ExecContext(ctx, `CREATE TRIGGER deny_pause BEFORE UPDATE OF status ON tasks
 WHEN OLD.id='trade_000' AND NEW.status='paused' BEGIN SELECT RAISE(FAIL,'pause unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if err = s.execution.RecordExternalFillLossOnce(ctx, trade.ExternalLoss{Venue: "hyperliquid", Network: "mainnet", Account: "fixture", Market: "BTC", FillID: 99002, OccurredMS: lossTestTime.UnixMilli(), LossE8: 20 * 100_000_000}); err != nil {
		t.Fatal(err)
	}
	status, err := s.EvaluatePortfolioDrawdown(ctx)
	if !status.Tripped || err == nil {
		t.Errorf("expected reported partial pause, tripped=%t err=%v", status.Tripped, err)
	}
	check := func(want int) {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM tasks WHERE status='paused'").Scan(&n); err != nil || n != want {
			t.Errorf("paused %d, want %d: %v", n, want, err)
		}
	}
	check(200)
	if lessons, err := eng.Store().ListLessons(ctx, "trade_000", 10); err != nil || len(lessons) != 0 {
		t.Errorf("failed pause lessons=%d: %v", len(lessons), err)
	}
	if _, err = db.ExecContext(ctx, "DROP TRIGGER deny_pause"); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = lossFixture(t, dir, lossTestTime.Add(time.Minute))
	for range 2 {
		if status, err = s.EvaluatePortfolioDrawdown(ctx); err != nil || !status.Tripped {
			t.Fatalf("recovery tripped=%t err=%v", status.Tripped, err)
		}
	}
	check(201)
	eng, err = s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"trade_000", "trade_200"} {
		if lessons, err := eng.Store().ListLessons(ctx, id, 10); err != nil || len(lessons) != 1 {
			t.Errorf("%s lessons=%d: %v", id, len(lessons), err)
		}
	}
	if news, err := eng.Store().GetTask(ctx, "news"); err != nil || news.Status != tasks.StatusActive {
		t.Errorf("news changed: %s %v", news.Status, err)
	}
}

func TestK3DrawdownMonitor(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	start := func(s *Store) {
		wg.Go(func() { s.runPortfolioDrawdownMonitor(ctx) })
	}
	var snapshots, alerts, pauses atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	retried := make(chan struct{})
	pauseFailed := errors.New("pause failed")
	setup := func(enabled bool) *Store {
		s := lossFixture(t, fixtureDir(t), lossTestTime)
		now := lossTestTime
		svc, err := trade.NewService(trade.Config{
			DataDir: s.dir, Now: func() time.Time { return now },
			ExternalKillActive: func(context.Context) bool { snapshots.Add(1); return false },
			OnTradeNotification: func(ctx context.Context, n trade.TradeNotification) {
				if n.EventKey != "drawdown" || alerts.Add(1) != 1 {
					return
				}
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 5*time.Second {
					t.Error("monitor evaluation missing five-second budget")
				}
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					t.Error("workflow blocked behind alert")
				}
			},
			PauseTrading: func(context.Context, string) error {
				switch pauses.Add(1) {
				case 1:
					return pauseFailed
				case 2:
					close(retried)
				}
				return nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		s.tradeSlot.current.Store(svc)
		pol := trade.DefaultRiskPolicy()
		pol.DrawdownBreakerEnabled, pol.MaxDailyDrawdownUSD = enabled, 10
		if _, err := svc.UpdatePolicy(ctx, pol); err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.EvaluateDrawdown(ctx, 100, 0, nil); err != nil {
			t.Fatal(err)
		}
		if !enabled {
			now = now.Add(24 * time.Hour)
		}
		return s
	}
	disabled, enabled := setup(false), setup(true)
	cold := fixtureStore(t)
	db, err := sql.Open("sqlite", filepath.Join(disabled.dir, "trade", "trade.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	policy := func() string {
		var raw string
		if err := db.QueryRow("SELECT payload_json FROM trade_policy WHERE id=1").Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	before := policy()
	start(cold)
	start(disabled)
	start(enabled)
	select {
	case <-entered:
	case <-time.After(14 * time.Second):
		t.Fatal("enabled tick did not trip")
	}
	status, err := enabled.workflows().Drawdown(ctx)
	close(release)
	if !errors.Is(err, pauseFailed) || !status.Tripped {
		t.Fatalf("workflow: %+v %v", status, err)
	}
	select {
	case <-retried:
	case <-time.After(3 * time.Second):
		t.Fatal("monitor did not retry pause")
	}
	cancel()
	wg.Wait()
	if _, err := enabled.tradeSlot.published().DrawdownEnabled(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("policy read ignored cancellation: %v", err)
	}
	if alerts.Load() != 1 || pauses.Load() != 2 {
		t.Errorf("alerts=%d pauses=%d", alerts.Load(), pauses.Load())
	}
	if snapshots.Load() != 0 {
		t.Errorf("full snapshot kill checks=%d", snapshots.Load())
	}
	if policy() != before {
		t.Error("disabled monitor rewrote the policy after UTC rollover")
	}
	if cold.tradeSlot.published() != nil {
		t.Error("monitor initialized cold Trade")
	}
}

func TestExternalLossLighterReceipts(t *testing.T) {
	now := time.UnixMilli(1798554600000)
	s := lossFixture(t, fixtureDir(t), now)
	ts, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	if err := lossFill(t, s, "A", "testnet", 1, 488931008665658, now, -0.0054, false); err != nil {
		t.Fatal(err)
	}
	open := lighter.AccountTrade{TradeID: 1000024500, MarketID: 4096, Symbol: "BTC", AskAccountID: 530, AskOrderID: 562949956091592, BidAccountPnL: "-9", Price: 48325.10, Size: 0.0003, TimestampMs: 1798554471755}
	closeFill := lighter.AccountTrade{TradeID: 1000024508, MarketID: 4096, Symbol: "BTC", BidAccountID: 530, BidOrderID: 844424927457356, BidAccountPnL: "-0.008700", Price: 48354.10, Size: 0.0003, TimestampMs: 1798554511755}
	old := closeFill
	old.TradeID--
	old.TimestampMs -= 86400000
	history := func(rows ...lighter.AccountTrade) error {
		return tradeexec.ReconcileLighterFills(t.Context(), ts, "LT", "testnet", 530, rows, map[int64]string{4096: "BTC"})
	}
	check := func(want float64) {
		t.Helper()
		snap, err := ts.GetSnapshot(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		p := snap.Policy
		if p.Simulation.Lighter.DailyLossUSD != want || p.Simulation.Lighter.CarryE8 != 0 || p.Simulation.Hyperliquid.DailyLossUSD != 0 || p.DailyLossUSD != 0 {
			t.Fatalf("wrong daily loss: %+v, want %.8f", p.Simulation, want)
		}
	}
	if err := history(old, open, closeFill); err != nil {
		t.Fatal(err)
	}
	check(.0087)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = lossFixture(t, s.dir, now)
	ts, err = s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	ev := lighter.UserWSEvent{Kind: "trades", Network: "testnet", AccountIndex: 530, IsSnapshot: true, Trades: []lighter.AccountTrade{closeFill}}
	if err := s.lt.HandleLighterUserStreamNotifications("alias", ev); err != nil {
		t.Fatal(err)
	}
	check(.0087)
	for _, name := range []string{"venue:LT", "venue:alias"} {
		if _, loss, err := ts.VenueUsage(t.Context(), name, "testnet"); err != nil || loss != 0.0087 {
			t.Fatalf("receipt missing for %s: %v %v", name, loss, err)
		}
	}
	closeFill.BidAccountPnL = "-0.009"
	if err := history(closeFill); !errors.Is(err, trade.ErrLossReconciliation) {
		t.Fatalf("changed receipt accepted: %v", err)
	}
	sell := open
	sell.TradeID++
	sell.AskAccountPnL = "-0.001301"
	if err := history(sell); err != nil {
		t.Fatal(err)
	}
	check(.010001)
}

func TestExternalLossAccountLimitUsesBoundReceipt(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	ts, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"A", "alias"} {
		if err := lossFill(t, s, name, "testnet", 5, 9, lossTestTime, .003, false); err != nil {
			t.Fatal(err)
		}
	}
	for account, want := range map[string]float64{"venue:A": .003, "venue:alias": .003, "venue:B": 0} {
		if _, loss, err := ts.VenueUsage(t.Context(), account, "testnet"); err != nil || loss != want {
			t.Errorf("%s loss %v want %v: %v", account, loss, want, err)
		}
	}
}

func TestExternalLossHyperliquidNetOfBothFees(t *testing.T) {
	now := time.UnixMilli(1798554600000)
	s := lossFixture(t, fixtureDir(t), now)
	const addr = "0x1111111111111111111111111111111111111111"
	ref := trade.VenueOrderRef{Venue: "hyperliquid", Network: "testnet", AccountID: "venue:hl"}
	send := func(f hyperliquid.UserFill) {
		t.Helper()
		data, _ := json.Marshal(map[string]any{"fills": []hyperliquid.UserFill{f}})
		if err := s.hl.HandleBoundHLNotifications(hyperliquid.UserStreamEvent{Network: "testnet", User: addr, Channel: "userEvents", Data: data}, ref); err != nil {
			t.Fatal(err)
		}
	}
	open := hyperliquid.UserFill{Coin: "BTC", Time: 1798553910922, Tid: 407194906736973, Oid: 1, Side: "A", Dir: "Open Short", Sz: "0.0003", Px: "48235", FeeToken: "USDC", Fee: "0.006511", ClosedPnl: "0"}
	closeFill := hyperliquid.UserFill{Coin: "BTC", Time: 1798553995599, Tid: 488931008665658, Oid: 2, Side: "B", Dir: "Close Short", Sz: "0.0003", Px: "48217", FeeToken: "USDC", Fee: "0.006509", ClosedPnl: "0.0054"}
	send(open)
	checkLoss(t, s, 0)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = lossFixture(t, s.dir, now)
	send(closeFill)
	send(closeFill)
	checkLoss(t, s, .00762)
	ts, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	if _, loss, err := ts.VenueUsage(t.Context(), ref.AccountID, ref.Network); err != nil || loss != .00762 {
		t.Fatalf("net loss %v: %v", loss, err)
	}
}

func TestBlock3SnapshotRestoresLoss(t *testing.T) {
	s := lossFixture(t, fixtureDir(t), lossTestTime)
	for _, snapshot := range []bool{true, false} {
		if err := lossFill(t, s, "A", "testnet", 77, 11, lossTestTime, 12, snapshot); err != nil {
			t.Fatal(err)
		}
		checkLoss(t, s, 12)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s = lossFixture(t, s.dir, lossTestTime)
		ts, e := s.tradeService()
		if e != nil {
			t.Fatal(e)
		}
		if _, loss, e := ts.VenueUsage(t.Context(), "venue:A", "testnet"); e != nil || loss != 12 {
			t.Errorf("after restart account loss %v %v", loss, e)
		}
	}
	s.Close()
}
