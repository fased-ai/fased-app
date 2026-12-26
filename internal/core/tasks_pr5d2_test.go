package core

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/telegram"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestPR5D2EdgeBranchingAndPayloadMap(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()

	// Condition fails (threshold 1.0 USD is below fixture BTC price), so eTrue must skip and eFalse must run.
	task := tasks.Task{
		ID:           "tsk_pr5d2_branch",
		Name:         "Branching & PayloadMap",
		GoalDomain:   tasks.GoalTrading,
		ScheduleKind: tasks.ScheduleInterval,
		ExecMode:     tasks.ExecStandalone,
		ExecutionBinding: tasks.ExecutionBinding{
			Venue:  "hyperliquid",
			Symbol: "BTC",
		},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Tick", X: 20, Y: 40},
				{ID: "c1", Kind: tasks.NodeKindCondition, Subtype: "price_threshold", Label: "Price <= 1", X: 220, Y: 40, Config: map[string]any{"venue": "hyperliquid", "symbol": "BTC", "maxPrice": 1.0}},
				{ID: "n_true", Kind: tasks.NodeKindNotify, Subtype: "inbox", Label: "TrueBranch", X: 440, Y: 10, Config: map[string]any{"message": "true-hit"}},
				{ID: "n_false", Kind: tasks.NodeKindNotify, Subtype: "inbox", Label: "FalseBranch", X: 440, Y: 100, Config: map[string]any{"message": "false-hit"}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "t1", Target: "c1", Condition: tasks.EdgeAlways},
				{ID: "e_true", Source: "c1", Target: "n_true", Condition: tasks.EdgeOnSuccess, SourcePort: "true"},
				{
					ID:         "e_false",
					Source:     "c1",
					Target:     "n_false",
					Condition:  tasks.EdgeOnFalse,
					SourcePort: "false",
					PayloadMap: map[string]string{
						"branchFlag": "$.condPassed",
						"srcLabel":   "$.summary",
					},
				},
			},
		},
	}

	out, err := s.workflows().RunGraph(ctx, task, tasks.RunInput{TriggerSource: "manual"})
	if err != nil {
		t.Fatalf("executeTaskWorkflowGraph failed: %v", err)
	}
	var parsed struct {
		NodeTraces []tasks.NodeTrace `json:"nodeTraces"`
		Context    map[string]any    `json:"context"`
	}
	if err := json.Unmarshal([]byte(out.ResultJSON), &parsed); err != nil {
		t.Fatalf("decode ResultJSON: %v", err)
	}
	statusByNode := map[string]string{}
	for _, tr := range parsed.NodeTraces {
		statusByNode[tr.NodeID] = tr.Status
	}
	if statusByNode["n_true"] != "skipped" {
		t.Fatalf("expected true branch skipped when condition failed, got %q (%+v)", statusByNode["n_true"], parsed.NodeTraces)
	}
	if statusByNode["n_false"] != "completed" {
		t.Fatalf("expected false branch completed when condition failed, got %q (%+v)", statusByNode["n_false"], parsed.NodeTraces)
	}
	if parsed.Context["branchFlag"] != false {
		t.Fatalf("expected PayloadMap branchFlag=false in context, got %#v", parsed.Context["branchFlag"])
	}
	if srcSummary, _ := parsed.Context["srcLabel"].(string); srcSummary == "" {
		t.Fatalf("expected PayloadMap srcLabel in context, got %#v", parsed.Context["srcLabel"])
	}
}

func TestPR5D2AIGovernorContextAndFailClosed(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = false
	ctx := t.Context()

	// 1. Live non-fixture trading task WITHOUT any connected AI provider MUST fail closed inside AI Governor.
	task := tasks.Task{
		ID:           "tsk_pr5d2_gov_fail",
		Name:         "FailClosed Governor",
		GoalDomain:   tasks.GoalTrading,
		ScheduleKind: tasks.ScheduleInterval,
		ExecMode:     tasks.ExecHybrid,
		ExecutionBinding: tasks.ExecutionBinding{
			Venue:  "hyperliquid",
			Symbol: "BTC",
		},
		Attachments: tasks.TaskAttachments{
			AIProvider:     "xai",
			PromptTemplate: "Approve only safe setups",
		},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Tick", X: 20, Y: 40},
				{ID: "g1", Kind: tasks.NodeKindAIGovernor, Subtype: "risk_gate", Label: "AI Risk Gate", X: 240, Y: 40, Config: map[string]any{"failClosed": true}},
				{ID: "a1", Kind: tasks.NodeKindAction, Subtype: "dca_buy", Label: "DCA", X: 460, Y: 40, Config: map[string]any{"amountUsd": 100.0, "dipPct": 2.0}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "t1", Target: "g1", Condition: tasks.EdgeAlways},
				{ID: "e2", Source: "g1", Target: "a1", Condition: tasks.EdgeOnSuccess},
			},
		},
	}

	outFail, routeErr := s.workflows().RunGraph(ctx, task, tasks.RunInput{TriggerSource: "scheduler"})
	if routeErr == nil || outFail.Status != "failed" || !outFail.RecommendPause {
		t.Fatalf("expected failClosed AI governor without provider to set RecommendPause=true, got %+v", outFail)
	}
	if outFail.ActionTaken == "dca_order_routed" {
		t.Fatalf("action ran despite fail-closed AI governor veto")
	}

	// 2. With fixture provider active, AI governor approves and receives workflow context cleanly.
	s.providerFixture = true
	account := saveTestConnection(t, s)
	if _, err := s.AI.RefreshProviderModels(ctx, account.Ref, providers.FixtureAITransport{}); err != nil {
		t.Fatal(err)
	}
	task.Attachments.AIProvider, task.Attachments.AIModel = account.Ref, providers.AdmittedOpenAIModel
	outOK, err := s.workflows().RunGraph(ctx, task, tasks.RunInput{TriggerSource: "manual"})
	if err != nil {
		t.Fatalf("fixture governor run failed: %v", err)
	}
	if outOK.RecommendPause {
		t.Fatalf("expected fixture governor to approve, got RecommendPause reason=%s", outOK.PauseReason)
	}
	if !strings.Contains(outOK.ResultJSON, `"aiDecision":{"approved":true`) {
		t.Fatalf("expected aiDecision.approved=true in ResultJSON, got %s", outOK.ResultJSON)
	}
}

func TestPR5D2FasedScriptBarCloseAndDedupe(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()

	md, err := s.marketDataService()
	if err != nil {
		t.Fatal(err)
	}
	now := s.now().UTC().Unix()
	baseSlot := ((now - 600) / 300) * 300
	bars := []marketdata.Candle{
		{Time: baseSlot - 600, Open: 90000, High: 90200, Low: 89900, Close: 90100, Volume: 100},
		{Time: baseSlot - 300, Open: 90100, High: 90400, Low: 90000, Close: 90300, Volume: 120},
		{Time: baseSlot, Open: 90300, High: 90600, Low: 90250, Close: 90500, Volume: 140},
		// Active forming candle should be trimmed under bar_close mode:
		{Time: ((now) / 300) * 300, Open: 90500, High: 90900, Low: 90400, Close: 90800, Volume: 20},
	}
	if _, err := md.IngestCustomCandles(ctx, marketdata.IngestCandlesRequest{
		Venue:    "hyperliquid",
		Symbol:   "PR5D2BAR",
		Interval: "5m",
		Format:   "json",
		Candles:  bars,
	}); err != nil {
		t.Fatal(err)
	}

	ql, err := s.quantLabService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ql.SaveScript(ctx, quantlab.ScriptInput{
		ID:       "pr5d2-barclose-long",
		Name:     "PR5D2 BarClose Long",
		Category: "trend",
		Source:   `signal("long", close > 0);`,
	}); err != nil {
		t.Fatal(err)
	}

	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	created, err := eng.CreateTask(ctx, tasks.Task{
		Name:         "BarClose Dedupe Task",
		GoalDomain:   tasks.GoalTrading,
		ScheduleKind: tasks.ScheduleInterval,
		ExecMode:     tasks.ExecStandalone,
		ExecutionBinding: tasks.ExecutionBinding{
			Venue:  "hyperliquid",
			Symbol: "PR5D2BAR",
		},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Tick", X: 20, Y: 40},
				{ID: "c1", Kind: tasks.NodeKindCondition, Subtype: "fasedscript", Label: "Signal", X: 220, Y: 40, Config: map[string]any{"scriptId": "pr5d2-barclose-long", "interval": "5m", "evalMode": "bar_close"}},
				{ID: "n1", Kind: tasks.NodeKindNotify, Subtype: "inbox", Label: "Notify", X: 420, Y: 40, Config: map[string]any{"message": "bar signal"}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "t1", Target: "c1", Condition: tasks.EdgeAlways},
				{ID: "e2", Source: "c1", Target: "n1", Condition: tasks.EdgeOnSignal},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Scheduler tick 1 fires on the closed bar.
	out1, err := s.workflows().RunGraph(ctx, created, tasks.RunInput{TriggerSource: "scheduler"})
	if err != nil || !out1.SignalEmitted {
		t.Fatalf("first bar_close execution should emit signal, got %+v err=%v", out1, err)
	}
	// Scheduler tick 2 on the same closed bar MUST be deduped via SQLite task_signal_dedupe.
	out2, err := s.workflows().RunGraph(ctx, created, tasks.RunInput{TriggerSource: "scheduler"})
	if err != nil || out2.SignalEmitted {
		t.Fatalf("second bar_close execution on same bar must dedupe SignalEmitted=false, got %+v err=%v", out2, err)
	}
}

func TestPR5D2WorkflowPendingApprovalPulsesAndTelegramApprove(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	token := claimFixture(t, s)
	csrf := csrfToken(token)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", fstest.MapFS{"index.html": {Data: []byte("fixture")}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	eligibilityFeed(t, s, true)
	eligibilityVenue(t, s, true)
	liveTask, err := eng.CreateTask(ctx, tasks.Task{
		Name:       "Live Approval Workflow",
		GoalDomain: tasks.GoalTrading,
		Status:     tasks.StatusDraft, Constraints: tasks.TaskConstraints{MaxRuns: 5, MaxSpendUSD: 250},
		ScheduleKind:   tasks.ScheduleInterval,
		ScheduleSpec:   tasks.ScheduleSpec{IntervalSec: 300},
		ExecMode:       tasks.ExecStandalone,
		ApprovalPolicy: tasks.ApprovalSemiAuto,
		ExecutionBinding: tasks.ExecutionBinding{
			Venue:     "hyperliquid",
			Symbol:    "BTC",
			AccountID: "venue:hl-main",
		},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Tick", X: 20, Y: 40},
				{ID: "a1", Kind: tasks.NodeKindAction, Subtype: "trade_order", Label: "Order", X: 240, Y: 40, Config: map[string]any{"side": "buy", "notionalUsd": 250.0, "entryPrice": 60013.0, "orderType": "market"}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "t1", Target: "a1", Condition: tasks.EdgeAlways},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	liveTask = activateFinancialFixture(t, eng, liveTask.ID)
	run, err := eng.RunTaskNow(ctx, liveTask.ID, tasks.RunInput{TriggerSource: "manual"})
	if err != nil || run.Status != "pending_approval" {
		t.Fatalf("expected pending_approval run, got %+v err=%v", run, err)
	}

	// 1. GET /api/v1/agents/v2/approvals exposes queued workflow_trade_order.
	apResp := stage4Req(h, http.MethodGet, "http://127.0.0.1:7331", "/api/v1/agents/v2/approvals?limit=20", "", token, "", "")
	if apResp.Code != http.StatusOK {
		t.Fatalf("GET approvals failed (%d): %s", apResp.Code, apResp.Body.String())
	}
	var apWrap struct {
		Approvals []AgentApproval `json:"approvals"`
	}
	if err := json.Unmarshal(apResp.Body.Bytes(), &apWrap); err != nil || len(apWrap.Approvals) == 0 {
		t.Fatalf("expected pending workflow_trade_order approval, got %s (err=%v)", apResp.Body.String(), err)
	}
	wfAp := apWrap.Approvals[0]
	if wfAp.ToolName != "workflow_trade_order" {
		t.Fatalf("expected ToolName=workflow_trade_order, got %s", wfAp.ToolName)
	}

	// 2. GET /api/v1/tasks/pulses reports task + run pulse cleanly.
	pulsesResp := stage4Req(h, http.MethodGet, "http://127.0.0.1:7331", "/api/v1/tasks/pulses?goal=trading&limit=10", "", token, "", "")
	if pulsesResp.Code != http.StatusOK || !strings.Contains(pulsesResp.Body.String(), liveTask.ID) {
		t.Fatalf("GET /api/v1/tasks/pulses missing task (%d): %s", pulsesResp.Code, pulsesResp.Body.String())
	}

	// 3. Financial decisions stay with the authenticated owner.
	if agents.AllowTelegramButtonsForApproval("draft_trade_order", `{}`, false) {
		t.Fatalf("draft_trade_order must never allow telegram inline buttons")
	}
	tgSvc, err := s.telegramService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tgSvc.SaveConfig(ctx, telegram.ConfigInput{Enabled: true, AllowedChatIDs: []int64{88001}}); err != nil {
		t.Fatal(err)
	}
	tgAp, err := tgSvc.SimulateCommand(ctx, 88001, "/approvals")
	if err != nil || len(tgAp.Buttons) != 0 || !strings.Contains(tgAp.Text, wfAp.ID) {
		t.Fatalf("expected no telegram inline buttons for workflow_trade_order, got %+v err=%v", tgAp, err)
	}

	// 4. Reject via UI approval endpoint cleanly resolves run to skipped/rejected.
	rejResp := stage4Req(h, http.MethodPost, "http://127.0.0.1:7331", "/api/v1/agents/v2/approvals/"+wfAp.ID, `{"decision":"reject","note":"skip this bar"}`, token, "http://127.0.0.1:7331", csrf)
	if rejResp.Code != http.StatusOK || !strings.Contains(rejResp.Body.String(), `"rejected"`) {
		t.Fatalf("POST reject approval failed (%d): %s", rejResp.Code, rejResp.Body.String())
	}
	afterAp, err := s.History.ListPendingApprovals(ctx, 20)
	if err != nil || len(afterAp) != 0 {
		t.Fatalf("expected 0 pending approvals after reject, got %+v err=%v", afterAp, err)
	}
}

func TestPR5D2DailyLossCapBreakerAndPositionPnLSync(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()

	ts, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.CreateTask(ctx, tasks.Task{
		Name:         "DailyLossCap Guarded Bot",
		GoalDomain:   tasks.GoalTrading,
		Status:       tasks.StatusActive,
		ScheduleKind: tasks.ScheduleInterval,
		ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300},
		ExecMode:     tasks.ExecStandalone,
		Constraints:  tasks.TaskConstraints{DailyLossCapUSD: 1.0},
		ExecutionBinding: tasks.ExecutionBinding{
			Venue:  "hyperliquid",
			Symbol: "BTC",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Open a paper position bound to task.ID, then close it after crossing spread to realize >$1 loss.
	plan, err := ts.SubmitOrder(ctx, trade.OrderRequest{
		BotID:    task.ID,
		Venue:    "hyperliquid",
		Symbol:   "BTC",
		Interval: "1m",
		Strategy: trade.StrategyMarket,
		Side:     trade.SideBuy,
		Quantity: 0.2,
		Leverage: 5,
	})
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if plan.ID == "" {
		t.Fatalf("expected non-empty plan ID")
	}

	// Close paper position to realize spread loss (> $1 cap).
	md, err := s.marketDataService()
	if err != nil {
		t.Fatal(err)
	}
	now := s.now().UTC().Unix()
	if _, err := md.IngestCustomCandles(ctx, marketdata.IngestCandlesRequest{
		Venue:    "hyperliquid",
		Symbol:   "BTC",
		Interval: "1m",
		Format:   "json",
		Candles: []marketdata.Candle{
			{Time: (now / 60) * 60, Open: 90000, High: 90100, Low: 89900, Close: 90000, Volume: 100},
		},
	}); err != nil {
		t.Fatal(err)
	}
	closedPos, err := ts.ClosePaperPosition(ctx, "BTC", 0)
	if err != nil {
		t.Fatalf("ClosePaperPosition: %v", err)
	}
	if closedPos.TaskID != task.ID || closedPos.RealizedPnLUSD >= -1.0 {
		t.Fatalf("expected closed paper position bound to %s with <= -$1 PnL, got %+v", task.ID, closedPos)
	}

	dayStart := time.Date(time.Unix(now, 0).UTC().Year(), time.Unix(now, 0).UTC().Month(), time.Unix(now, 0).UTC().Day(), 0, 0, 0, 0, time.UTC).Unix()
	lossMicro, err := eng.Store().DailyLossMicroUSD(ctx, task.ID, dayStart)
	if err != nil || lossMicro < 1_000_000 {
		t.Fatalf("expected RecordTaskRunPnL to accrue >= $1 daily loss, got lossMicro=%d err=%v", lossMicro, err)
	}

	// Next RunTaskNow MUST hit DailyLossCapUSD breaker and auto-pause the task.
	_, runErr := eng.RunTaskNow(ctx, task.ID, tasks.RunInput{TriggerSource: "manual"})
	if runErr == nil || !strings.Contains(strings.ToLower(runErr.Error()), "loss cap") {
		t.Fatalf("expected daily loss cap error on RunTaskNow, got %v", runErr)
	}
	after, err := eng.Store().GetTask(ctx, task.ID)
	if err != nil || after.Status != tasks.StatusPaused {
		t.Fatalf("expected task status paused after loss breaker, got %+v err=%v", after, err)
	}
}

func TestPR5D2InboundTradingViewWebhook(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	token := claimFixture(t, s)
	csrf := csrfToken(token)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", fstest.MapFS{"index.html": {Data: []byte("fixture")}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	// 1. Disabled by default -> 403.
	disResp := stage4Req(h, http.MethodPost, "http://127.0.0.1:7331", "/api/v1/webhooks/tradingview", `{"symbol":"BTCUSD","action":"buy","secret":"wrong"}`, "", "", "")
	if disResp.Code != http.StatusForbidden {
		t.Fatalf("disabled inbound webhook expected 403, got %d: %s", disResp.Code, disResp.Body.String())
	}

	// 2. Enable via authenticated automation endpoint + rotate secret.
	saveResp := stage4Req(h, http.MethodPut, "http://127.0.0.1:7331", "/api/v1/automation/inbound-webhook", `{"enabled":true,"defaultVenue":"hyperliquid","allowedSymbols":["BTC"]}`, token, "http://127.0.0.1:7331", csrf)
	if saveResp.Code != http.StatusOK {
		t.Fatalf("PUT inbound-webhook failed (%d): %s", saveResp.Code, saveResp.Body.String())
	}
	rotResp := stage4Req(h, http.MethodPost, "http://127.0.0.1:7331", "/api/v1/automation/inbound-webhook/rotate", `{}`, token, "http://127.0.0.1:7331", csrf)
	if rotResp.Code != http.StatusOK {
		t.Fatalf("POST inbound-webhook/rotate failed (%d): %s", rotResp.Code, rotResp.Body.String())
	}
	var rot struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(rotResp.Body.Bytes(), &rot); err != nil || rot.Secret == "" {
		t.Fatalf("decode rotated secret failed: %v body=%s", err, rotResp.Body.String())
	}

	// 3. Create active event-driven TradingView task.
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	_, err = eng.CreateTask(ctx, tasks.Task{
		ID:           "tsk_pr5d2_tv_target",
		Name:         "TradingView Alert Runner",
		GoalDomain:   tasks.GoalTrading,
		Status:       tasks.StatusActive,
		ScheduleKind: tasks.ScheduleEvent,
		ScheduleSpec: tasks.ScheduleSpec{EventFilter: "webhook.tradingview"},
		ExecMode:     tasks.ExecStandalone,
		ExecutionBinding: tasks.ExecutionBinding{
			Venue:  "hyperliquid",
			Symbol: "BTC",
		},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: "webhook", Label: "TV Alert", X: 20, Y: 40},
				{ID: "n1", Kind: tasks.NodeKindNotify, Subtype: "inbox", Label: "Notify", X: 240, Y: 40, Config: map[string]any{"message": "tv signal handled"}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "t1", Target: "n1", Condition: tasks.EdgeAlways},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 4. Invalid secret rejected (403).
	badSec := stage4Req(h, http.MethodPost, "http://127.0.0.1:7331", "/api/v1/webhooks/tradingview", `{"symbol":"BTCUSDT","action":"buy","secret":"bad-secret"}`, "", "", "")
	if badSec.Code != http.StatusForbidden {
		t.Fatalf("bad secret expected 403, got %d", badSec.Code)
	}

	// 5. Unallowed symbol rejected (403).
	badSym := stage4Req(h, http.MethodPost, "http://127.0.0.1:7331", "/api/v1/webhooks/tradingview", `{"symbol":"DOGEUSDT","action":"buy","secret":"`+rot.Secret+`"}`, "", "", "")
	if badSym.Code != http.StatusForbidden {
		t.Fatalf("unlisted symbol expected 403, got %d", badSym.Code)
	}

	// 6. Valid body secret + explicit taskId executes cleanly and blocks duplicate alertId replay (409).
	okBody := `{"taskId":"tsk_pr5d2_tv_target","alertId":"tv-dup-1","ticker":"BTCUSDT.P","action":"enter_long","close":94500,"secret":"` + rot.Secret + `"}`
	okResp := stage4Req(h, http.MethodPost, "http://127.0.0.1:7331", "/api/v1/webhooks/tradingview", okBody, "", "", "")
	if okResp.Code != http.StatusOK || !strings.Contains(okResp.Body.String(), `"ok":true`) {
		t.Fatalf("valid webhook expected 200, got %d: %s", okResp.Code, okResp.Body.String())
	}
	dupResp := stage4Req(h, http.MethodPost, "http://127.0.0.1:7331", "/api/v1/webhooks/tradingview", okBody, "", "", "")
	if dupResp.Code != http.StatusConflict {
		t.Fatalf("duplicate alertId replay expected 409, got %d: %s", dupResp.Code, dupResp.Body.String())
	}

	// 7. Valid X-Fased-Signature-256 HMAC header dispatches cleanly without plaintext body secret.
	hmacBody := `{"alertId":"tv-hmac-2","ticker":"BTCUSD","action":"sell","price":94800}`
	mac := hmac.New(sha256.New, []byte(rot.Secret))
	_, _ = mac.Write([]byte(hmacBody))
	sigHdr := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/api/v1/webhooks/tradingview", strings.NewReader(hmacBody))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Fased-Signature-256", sigHdr)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("HMAC signed webhook expected 200, got %d: %s", w.Code, w.Body.String())
	}

	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = reopenFixtureStore(t, s.dir)
	s.providerFixture = true
	h, err = NewHTTPHandler(s, "http://127.0.0.1:7331", "", fstest.MapFS{"index.html": {Data: []byte("fixture")}})
	if err != nil {
		t.Fatal(err)
	}
	again := stage4Req(h, http.MethodPost, "http://127.0.0.1:7331", "/api/v1/webhooks/tradingview", okBody, "", "", "")
	if again.Code != http.StatusConflict {
		t.Errorf("duplicate alert after restart returned %d", again.Code)
	}
}

func TestPR5D2TelegramPnLCloseAndPositions(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()

	ts, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.SubmitOrder(ctx, trade.OrderRequest{
		Venue:    "hyperliquid",
		Symbol:   "SOL",
		Interval: "1m",
		Strategy: trade.StrategyMarket,
		Side:     trade.SideBuy,
		Quantity: 2.0,
		Leverage: 5,
	}); err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}

	tgSvc, err := s.telegramService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tgSvc.SaveConfig(ctx, telegram.ConfigInput{Enabled: true, AllowedChatIDs: []int64{99001}}); err != nil {
		t.Fatal(err)
	}

	helpReply, err := tgSvc.SimulateCommand(ctx, 99001, "/help")
	if err != nil || strings.Contains(helpReply.Text, "read-only / paper mode") || !strings.Contains(helpReply.Text, "/pnl") || !strings.Contains(helpReply.Text, "/close") {
		t.Fatalf("unexpected /help reply: %+v err=%v", helpReply, err)
	}

	pnlReply, err := tgSvc.SimulateCommand(ctx, 99001, "/pnl")
	if err != nil || !strings.Contains(pnlReply.Text, "Paper Account:") {
		t.Fatalf("unexpected /pnl reply: %+v err=%v", pnlReply, err)
	}

	posReply, err := tgSvc.SimulateCommand(ctx, 99001, "/positions")
	if err != nil || !strings.Contains(posReply.Text, "[PAPER]") || !strings.Contains(posReply.Text, "SOL") {
		t.Fatalf("unexpected /positions reply: %+v err=%v", posReply, err)
	}

	liveGuardReply, err := tgSvc.SimulateCommand(ctx, 99001, "/close all live")
	if err != nil || !strings.Contains(liveGuardReply.Text, "CONFIRM") {
		t.Fatalf("expected /close all live CONFIRM guardrail, got %+v err=%v", liveGuardReply, err)
	}

	closeReply, err := tgSvc.SimulateCommand(ctx, 99001, "/close SOL paper")
	if err != nil || !strings.Contains(closeReply.Text, "Closed paper position(s)") || !strings.Contains(closeReply.Text, "SOL") {
		t.Fatalf("unexpected /close SOL paper reply: %+v err=%v", closeReply, err)
	}
}
