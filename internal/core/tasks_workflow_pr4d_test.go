package core

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestPR4DWorkflowRealOrderRoutingIdempotencyAndLiveApprovalGate(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()

	ts, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Grid workflow creates real paper OrderPlan and idempotently re-evaluates on second tick.
	gridTask := tasks.Task{
		ID:           "tsk_pr4d_grid",
		Name:         "BTC Grid Runner",
		GoalDomain:   tasks.GoalTrading,
		ScheduleKind: tasks.ScheduleInterval,
		ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300},
		ExecMode:     tasks.ExecStandalone,
		ExecutionBinding: tasks.ExecutionBinding{
			Venue:  "hyperliquid",
			Symbol: "BTC",
		},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Tick", X: 40, Y: 60},
				{ID: "d1", Kind: tasks.NodeKindData, Subtype: "market_candle", Label: "Candles", X: 260, Y: 60, Config: map[string]any{"venue": "hyperliquid", "symbol": "BTC"}},
				{ID: "a1", Kind: tasks.NodeKindAction, Subtype: "grid_ladder", Label: "Grid", X: 480, Y: 60, Config: map[string]any{"lowerPrice": 40000.0, "upperPrice": 50000.0, "levels": 5, "totalUsd": 2500.0, "side": "neutral"}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "t1", Target: "d1", Condition: tasks.EdgeAlways},
				{ID: "e2", Source: "d1", Target: "a1", Condition: tasks.EdgeOnSuccess},
			},
		},
	}

	out1, err := s.workflows().RunGraph(ctx, gridTask, tasks.RunInput{TriggerSource: "scheduler"})
	if err != nil || out1.ActionTaken != "grid_ladder_routed" {
		t.Fatalf("first grid run expected grid_ladder_routed, got %+v err=%v", out1, err)
	}
	snap1, err := ts.GetSnapshot(ctx)
	if err != nil || len(snap1.Plans) != 1 || snap1.Plans[0].BotID != gridTask.ID {
		t.Fatalf("expected 1 grid order plan bound to %s, got %+v err=%v", gridTask.ID, snap1.Plans, err)
	}

	out2, err := s.workflows().RunGraph(ctx, gridTask, tasks.RunInput{TriggerSource: "scheduler"})
	if err != nil || out2.ActionTaken != "grid_ladder_evaluated" {
		t.Fatalf("second grid run expected idempotent grid_ladder_evaluated, got %+v err=%v", out2, err)
	}
	snap2, _ := ts.GetSnapshot(ctx)
	if len(snap2.Plans) != 1 {
		t.Fatalf("expected idempotent reuse of single grid plan, got %d plans", len(snap2.Plans))
	}

	// 2. DCA workflow routes real DCA OrderPlan cleanly.
	dcaTask := tasks.Task{
		ID:           "tsk_pr4d_dca",
		Name:         "SOL Smart DCA",
		GoalDomain:   tasks.GoalTrading,
		ScheduleKind: tasks.ScheduleInterval,
		ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300},
		ExecMode:     tasks.ExecStandalone,
		ExecutionBinding: tasks.ExecutionBinding{
			Venue:  "hyperliquid",
			Symbol: "SOL",
		},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Tick", X: 40, Y: 60},
				{ID: "d1", Kind: tasks.NodeKindData, Subtype: "market_candle", Label: "Candles", X: 260, Y: 60},
				{ID: "a1", Kind: tasks.NodeKindAction, Subtype: "dca_buy", Label: "DCA", X: 480, Y: 60, Config: map[string]any{"amountUsd": 150.0, "dipPct": 2.0, "maxOrders": 4}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "t1", Target: "d1", Condition: tasks.EdgeAlways},
				{ID: "e2", Source: "d1", Target: "a1", Condition: tasks.EdgeOnSuccess},
			},
		},
	}
	dcaOut, err := s.workflows().RunGraph(ctx, dcaTask, tasks.RunInput{TriggerSource: "manual"})
	if err != nil || dcaOut.ActionTaken != "dca_order_routed" {
		t.Fatalf("expected dca_order_routed, got %+v err=%v", dcaOut, err)
	}

	// 3. FasedScript condition node triggers real trade_order routing.
	ql, err := s.quantLabService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ql.SaveScript(ctx, quantlab.ScriptInput{
		ID:       "pr4d-always-long",
		Name:     "PR4D Always Long",
		Category: "trend",
		Source:   `signal("long", close > 0);`,
	}); err != nil {
		t.Fatal(err)
	}
	scriptTask := tasks.Task{
		ID:           "tsk_pr4d_script",
		Name:         "FasedScript Live Bot",
		GoalDomain:   tasks.GoalTrading,
		ScheduleKind: tasks.ScheduleInterval,
		ExecMode:     tasks.ExecStandalone,
		ExecutionBinding: tasks.ExecutionBinding{
			Venue:  "hyperliquid",
			Symbol: "ETH",
		},
		Attachments: tasks.TaskAttachments{ScriptID: "pr4d-always-long"},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Tick", X: 40, Y: 60},
				{ID: "c1", Kind: tasks.NodeKindCondition, Subtype: "fasedscript", Label: "Signal", X: 260, Y: 60, Config: map[string]any{"scriptId": "pr4d-always-long"}},
				{ID: "a1", Kind: tasks.NodeKindAction, Subtype: "trade_order", Label: "Order", X: 480, Y: 60, Config: map[string]any{"notionalUsd": 200.0, "orderType": "market"}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "t1", Target: "c1", Condition: tasks.EdgeAlways},
				{ID: "e2", Source: "c1", Target: "a1", Condition: tasks.EdgeOnSignal},
			},
		},
	}
	scOut, err := s.workflows().RunGraph(ctx, scriptTask, tasks.RunInput{TriggerSource: "manual"})
	if err != nil || scOut.ActionTaken != "trade_order_routed" || !scOut.SignalEmitted {
		t.Fatalf("expected fasedscript -> trade_order_routed, got %+v err=%v", scOut, err)
	}

	// 4. Live wallet/venue account + ApprovalSemiAuto fails closed into pending_approval without live submission.
	eligibilityFeed(t, s, true)
	eligibilityVenue(t, s, true)
	liveGateTask := tasks.Task{
		ID:             "tsk_pr4d_live_gate",
		Name:           "Live Venue Approval Gate",
		GoalDomain:     tasks.GoalTrading,
		ScheduleKind:   tasks.ScheduleInterval,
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
				{ID: "t1", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Tick", X: 40, Y: 60},
				{ID: "a1", Kind: tasks.NodeKindAction, Subtype: "twap_order", Label: "TWAP", X: 260, Y: 60, Config: map[string]any{"side": "buy", "totalUsd": 400.0, "slices": 4, "durationMin": 20}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "t1", Target: "a1", Condition: tasks.EdgeAlways},
			},
		},
	}
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	liveGateTask.Status = tasks.StatusDraft
	liveGateTask.Constraints = tasks.TaskConstraints{MaxRuns: 5, MaxSpendUSD: 400}
	liveGateTask.ScheduleSpec.IntervalSec = 300
	liveGateTask, err = eng.CreateTask(ctx, liveGateTask)
	if err != nil {
		t.Fatal(err)
	}
	liveGateTask = activateFinancialFixture(t, eng, liveGateTask.ID)
	gateOut, err := eng.RunTaskNow(ctx, liveGateTask.ID, tasks.RunInput{TriggerSource: "manual"})
	if err != nil || gateOut.Status != "pending_approval" || gateOut.ActionTaken != "twap_order_pending_approval" {
		t.Fatalf("expected pending_approval gate on live semi_auto task, got %+v err=%v", gateOut, err)
	}

	logs, err := eng.Store().ListLogs(ctx, liveGateTask.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	saved := false
	for _, l := range logs {
		if l.RunID == gateOut.ID && l.Stage == "workflow.action" && strings.Contains(l.MetaJSON, "approvalId") {
			saved = true
		}
	}
	if !saved {
		t.Error("no durable approval reference for the waiting run")
	}
	// Confirm trade snapshot never received any live-account plan for tsk_pr4d_live_gate.
	snapFinal, _ := ts.GetSnapshot(ctx)
	for _, p := range snapFinal.Plans {
		if p.BotID == liveGateTask.ID || p.ExecutionMode == trade.ExecutionModeLive {
			t.Fatalf("unexpected live plan bypassed semi_auto approval gate: %+v", p)
		}
	}
}

func TestPR4DDraftTaskV2WorkflowGraphAndGitHubHubRoutes(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	srv.Store.providerFixture = true
	token := claimFixture(t, srv.Store)
	csrf := csrfToken(token)
	h := srv.HTTP.Handler.(*HTTPHandler)

	// 1. draft_task_v2 accepts full workflowGraph + scriptId + venue/symbol and stays StatusDraft.
	draftArgs := json.RawMessage(`{
		"name": "Chat Drafted Workflow",
		"goalDomain": "trading",
		"goalObjective": "Run drafted FasedScript workflow",
		"venue": "hyperliquid",
		"symbol": "SOL",
		"scriptId": "ema-rsi-trend",
		"workflowGraph": {
			"version": 1,
			"nodes": [
				{"id": "t1", "kind": "trigger", "subtype": "interval", "label": "5m Tick", "x": 40, "y": 60},
				{"id": "c1", "kind": "condition", "subtype": "fasedscript", "label": "EMA Filter", "x": 260, "y": 60, "config": {"scriptId": "ema-rsi-trend"}},
				{"id": "a1", "kind": "action", "subtype": "dca_buy", "label": "DCA", "x": 480, "y": 60, "config": {"amountUsd": 100, "dipPct": 2, "maxOrders": 3}}
			],
			"edges": [
				{"id": "e1", "source": "t1", "target": "c1", "condition": "always"},
				{"id": "e2", "source": "c1", "target": "a1", "condition": "on_signal"}
			],
			"viewport": {"x": 0, "y": 0, "zoom": 1}
		}
	}`)
	res, err := executeDraftTaskV2(t.Context(), srv.Store, "", draftArgs)
	if err != nil {
		t.Fatalf("executeDraftTaskV2 with workflowGraph failed: %v", err)
	}
	resMap := res.(map[string]any)
	tk := resMap["task"].(tasks.Task)
	if tk.Status != tasks.StatusDraft || tk.ExecutionBinding.Symbol != "SOL" || tk.WorkflowGraph == nil || len(tk.WorkflowGraph.Nodes) != 3 {
		t.Fatalf("unexpected drafted workflow task: %+v", tk)
	}

	// 2. Signed GitHub Hub index sync + sources HTTP API.
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	ghPkg := hub.Package{
		ID:          "gh-breakout-wf",
		Name:        "GitHub Breakout Strategy",
		Kind:        hub.KindFasedScript,
		Version:     "1.0.0",
		AuthorName:  "Hub Contributor",
		Description: "Signed community strategy from GitHub index",
		Category:    "breakout",
		Payload: `const h = highest(high, 10);
strategy({ long: close > h, stopLossPct: 2.0 });`,
	}
	if err := hub.SignPackage(priv, &ghPkg); err != nil {
		t.Fatal(err)
	}
	idxDoc := hub.GitHubIndexDocument{
		Schema: "fased-hub-index/1",
		Name:   "Community GitHub Hub",
		Packages: []hub.PublishRequest{{
			ID:              ghPkg.ID,
			Name:            ghPkg.Name,
			Kind:            ghPkg.Kind,
			Version:         ghPkg.Version,
			AuthorPubKeyHex: ghPkg.AuthorPubKeyHex,
			AuthorName:      ghPkg.AuthorName,
			Description:     ghPkg.Description,
			Category:        ghPkg.Category,
			Payload:         ghPkg.Payload,
			SignatureHex:    ghPkg.SignatureHex,
		}},
	}
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(idxDoc)
	}))
	defer ghSrv.Close()

	// Disable fixture cloud override only for this sync test by calling POST /api/v1/hub/sync with sourceUrl.
	addSrc := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/hub/sources", `{"name":"Custom GH","indexUrl":"`+ghSrv.URL+`/index.json","enabled":true}`, token, srv.URL, csrf)
	if addSrc.Code != 200 || !strings.Contains(addSrc.Body.String(), `"Custom GH"`) {
		t.Fatalf("POST /api/v1/hub/sources failed (%d): %s", addSrc.Code, addSrc.Body.String())
	}
	listSrc := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/hub/sources", "", token, "", "")
	if listSrc.Code != 200 || !strings.Contains(listSrc.Body.String(), "fased-ai/fased-hub") {
		t.Fatalf("GET /api/v1/hub/sources failed (%d): %s", listSrc.Code, listSrc.Body.String())
	}
	syncGH := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/hub/sync", `{"sourceUrl":"`+ghSrv.URL+`/index.json"}`, token, srv.URL, csrf)
	if syncGH.Code != 200 {
		t.Fatalf("POST /api/v1/hub/sync github failed (%d): %s", syncGH.Code, syncGH.Body.String())
	}
	var syncOut HubSyncResult
	if err := json.Unmarshal(syncGH.Body.Bytes(), &syncOut); err != nil || syncOut.Mode != "github" || syncOut.Synced != 1 {
		t.Fatalf("expected mode=github synced=1, got %+v err=%v", syncOut, err)
	}
	if !strings.Contains(syncGH.Body.String(), "gh-breakout-wf") {
		t.Fatalf("expected gh-breakout-wf in synced packages: %s", syncGH.Body.String())
	}
	for want := 1; want >= 0; want-- {
		if want == 0 {
			syncGH = stage4Req(h, http.MethodPost, srv.URL, "/api/v1/hub/sync", `{"sourceUrl":"`+ghSrv.URL+`/index.json"}`, token, srv.URL, csrf)
		}
		var counts struct {
			Added  *int
			Synced int
		}
		if err := json.Unmarshal(syncGH.Body.Bytes(), &counts); err != nil || counts.Added == nil || *counts.Added != want || counts.Synced != 1 {
			t.Errorf("expected %d added and one accepted, got %+v err=%v", want, counts, err)
		}
	}

}

func TestEligibilityWorkflowMissingAccount(t *testing.T) {
	s := fixtureStore(t)
	task := tasks.Task{ID: "old-task", Name: "Old", GoalDomain: tasks.GoalTrading, ApprovalPolicy: tasks.ApprovalSemiAuto, ExecutionBinding: tasks.ExecutionBinding{AccountID: "plugin:hyperliquid", Venue: "hyperliquid", Symbol: "BTC"}}
	req := trade.OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Side: "buy", Strategy: trade.StrategyLimit, Quantity: 1, EntryPrice: 100}
	plan, id, _, err := s.workflows().RouteOrder(t.Context(), task, "run", "node", req)
	if err == nil || plan != nil || id != "" {
		t.Errorf("unavailable approval created: %s %v", id, err)
	}
	task.ExecutionBinding.AccountID = ""
	req.AccountID = "venue:old"
	req.ExecutionMode = "live"
	if plan, _, _, e := s.workflows().RouteOrder(t.Context(), task, "run", "node", req); e == nil || plan != nil {
		t.Error("missing live binding executed as paper")
	}
}

func TestEligibilityStaleApproval(t *testing.T) {
	s := fixtureStore(t)
	raw := json.RawMessage(`{"taskId":"removed","accountId":"plugin:hyperliquid","venue":"hyperliquid","symbol":"BTC","side":"buy","strategy":"grid","quantity":1,"entryPrice":100,"gridLower":95,"gridUpper":105,"gridLevels":3}`)
	if _, err := s.workflows().ExecuteApproval(t.Context(), "obsolete", raw); err == nil {
		t.Error("stale approval accepted")
	}
}

func TestEligibilitySavedApproval(t *testing.T) {
	for _, change := range []string{"expired", "task-expired", "rebound", "disabled", "disconnected", "changed-policy", "missing-run", "other-approval", "resume", "unchanged", "last-valid-second", "at-deadline", "future"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			s := fixtureStore(t)
			var now atomic.Int64
			now.Store(s.now().Unix())
			s.now = func() time.Time { return time.Unix(now.Load(), 0) }
			eligibilityFeed(t, s, true)
			eligibilityVenue(t, s, true)
			eng, err := s.tasksEngine()
			if err != nil {
				t.Fatal(err)
			}
			var expiresAt int64
			if change == "task-expired" {
				expiresAt = s.now().Unix() + 30
			}
			task, err := eng.Store().CreateTask(ctx, tasks.Task{Name: "Bound", Constraints: tasks.TaskConstraints{MaxRuns: 5, MaxSpendUSD: 100, ExpiresAt: expiresAt}, Status: tasks.StatusDraft, GoalDomain: tasks.GoalTrading, ApprovalPolicy: tasks.ApprovalSemiAuto, ExecutionBinding: tasks.ExecutionBinding{AccountID: "venue:hl-main", Venue: "hyperliquid", Symbol: "BTC"}})
			if err != nil {
				t.Fatal(err)
			}
			task = activateFinancialFixture(t, eng, task.ID)
			req := trade.OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Strategy: trade.StrategyGrid, Side: "buy", EntryPrice: 100, Quantity: 0.001, GridLower: 95, GridUpper: 105, GridLevels: 3}
			_, id, _, err := s.workflows().RouteOrder(ctx, task, "run", "node", req)
			if err != nil || id == "" {
				t.Fatalf("approval missing: %v", err)
			}
			if change != "missing-run" {
				ref := id
				if change == "other-approval" {
					ref = "different"
				}
				raw, _ := json.Marshal(map[string]any{"context": map[string]any{"pendingOrder": map[string]any{"approvalId": ref}}})
				if _, err = eng.Store().RecordRun(ctx, tasks.TaskRun{ID: "run", TaskID: task.ID, Status: "pending_approval", ResultJSON: string(raw)}, 0); err != nil {
					t.Fatal(err)
				}
			}
			switch change {
			case "last-valid-second", "at-deadline", "future":
				saved, err := s.History.GetApproval(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				age := map[string]int64{"last-valid-second": 299, "at-deadline": 300, "future": -1}
				now.Store(saved.CreatedAt + age[change])
			case "task-expired":
				now.Store(expiresAt)
				if plan, newID, _, e := s.workflows().RouteOrder(ctx, task, "run", "node", req); e == nil || plan != nil || newID != "" {
					t.Error("expired task queued a new order")
				}
			case "expired":
				v2, e := s.ensureAgentV2(ctx)
				if e != nil {
					t.Fatal(e)
				}
				if _, e = v2.DB.ExecContext(ctx, "UPDATE approvals SET created_at=created_at-86400 WHERE id=?", id); e != nil {
					t.Fatal(e)
				}
			case "resume":
				if _, err = eng.Pause(ctx, task.ID, "revoked"); err != nil {
					t.Fatal(err)
				}
				activateFinancialFixture(t, eng, task.ID)
			case "rebound":
				task.ExecutionBinding.AccountID = "paper"
				if _, err = eng.Store().UpdateTask(ctx, task); err != nil {
					t.Fatal(err)
				}
			case "disabled":
				eligibilityFeed(t, s, false)
			case "changed-policy":

				records, e := s.readVenueFixture()
				if e == nil && len(records) > 0 {
					records[0].Policy.MaxOrderUSD = 999
					e = s.writeVenueFixture(records)
				}

				if e != nil {
					t.Fatal(e)
				}
			case "disconnected":
				eligibilityVenue(t, s, false)
			}
			_, decisionErr := s.Turns.ResolveApproval(ctx, id, "approve", "checked", nil, false, nil)
			ap, err := s.History.GetApproval(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if change == "unchanged" || change == "last-valid-second" {
				if decisionErr != nil || ap.Status != "approved" {
					t.Fatalf("valid review rejected: %v %s", decisionErr, ap.Status)
				}
				if _, e := s.Turns.ResolveApproval(ctx, id, "approve", "", nil, false, nil); e == nil {
					t.Error("replay accepted")
				}
				if _, e := s.workflows().ExecuteApproval(ctx, id, json.RawMessage(ap.PayloadJSON)); e == nil {
					t.Error("duplicate dispatch accepted after decision")
				}
				ts, e := s.tradeService()
				if e != nil {
					t.Fatal(e)
				}
				snap, e := ts.GetSnapshot(ctx)
				if e != nil || len(snap.Plans) != 1 || snap.Plans[0].AccountID != "venue:hl-main" || snap.Plans[0].ExecutionMode != "live" || snap.Plans[0].BotID != task.ID {
					t.Fatalf("expected exactly one bound deferred plan, got %d: %v", len(snap.Plans), e)
				}
				return
			}
			if decisionErr == nil || ap.Status != "pending" {
				t.Errorf("stale request consumed: %v %s", decisionErr, ap.Status)
			}
			ts, err := s.tradeService()
			if err != nil {
				t.Fatal(err)
			}
			snap, err := ts.GetSnapshot(ctx)
			if err != nil || len(snap.Plans) != 0 {
				t.Errorf("unexpected plan after stale approval: %d %v", len(snap.Plans), err)
			}
		})
	}
}

func TestTaskControlPinsReview(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	a, err := eng.CreateTask(ctx, tasks.Task{Name: "review", GoalDomain: tasks.GoalTrading, Status: tasks.StatusDraft, ApprovalPolicy: tasks.ApprovalManual})
	if err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`{"taskId":"` + a.ID + `","action":"activate"}`)
	preview, err := previewDraftTaskControl(ctx, s, "", raw)
	if err != nil {
		t.Fatal(err)
	}
	a.GoalObjective = "replaced after review"
	if _, err = eng.Store().UpdateTask(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err = executeDraftTaskControl(ctx, s, "", json.RawMessage(preview.PayloadJSON)); err == nil {
		t.Error("activated replacement draft")
	}
	fresh, err := previewDraftTaskControl(ctx, s, "", raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = executeDraftTaskControl(ctx, s, "", json.RawMessage(fresh.PayloadJSON)); err != nil {
		t.Fatal(err)
	}
	run, err := previewDraftTaskControl(ctx, s, "", json.RawMessage(`{"taskId":"`+a.ID+`","action":"run_now"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.Pause(ctx, a.ID, "revoke"); err != nil {
		t.Fatal(err)
	}
	if _, err = eng.Activate(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = executeDraftTaskControl(ctx, s, "", json.RawMessage(run.PayloadJSON)); err == nil {
		t.Error("ran replacement deployment")
	}
}

func TestStrategyBotSourcePin(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	lab, err := s.quantLabService()
	if err != nil {
		t.Fatal(err)
	}
	script := quantlab.ScriptInput{ID: "pin-script", Name: "Pin Script", Category: "trend", Source: `signal("long", close > 0);`}
	if _, err = lab.SaveScript(ctx, script); err != nil {
		t.Fatal(err)
	}
	svc, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	bot, err := svc.CreateBot(ctx, trade.CreateBotRequest{Name: "Pinned", Kind: trade.BotKindFasedScript, AccountID: "paper", Venue: "hyperliquid", Symbol: "BTC", Interval: "1h", ScriptID: script.ID, MaxNotionalUSD: 10})
	if err != nil {
		t.Fatal(err)
	}
	bot, err = svc.SetBotStatus(ctx, bot.ID, "start", nil)
	if err != nil {
		t.Fatal(err)
	}
	bars := []marketdata.Candle{{Time: 3600, Open: 1, High: 1, Low: 1, Close: 1}}
	if _, _, _, err = s.workflows().ScriptBot(ctx, bot, bars); err != nil {
		t.Fatal(err)
	}
	script.Source = `signal("short", close > 0);`
	if _, err = lab.SaveScript(ctx, script); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = s.workflows().ScriptBot(ctx, bot, bars); err == nil {
		t.Error("running bot evaluated edited source")
	}
}

func TestTaskControlSavedReview(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	a, err := eng.CreateTask(ctx, tasks.Task{Name: "review", GoalDomain: tasks.GoalNews, Status: tasks.StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	queue := func() string {
		raw := json.RawMessage(`{"taskId":"` + a.ID + `","action":"pause"}`)
		draft, err := previewDraftTaskControl(ctx, s, "", raw)
		if err != nil {
			t.Fatal(err)
		}
		ap, _, err := s.History.QueueMCPReview(ctx, "trading-analyst", "draft_task_control", raw, draft)
		if err != nil {
			t.Fatal(err)
		}
		return ap.ID
	}
	old := queue()
	if _, err = eng.Pause(ctx, a.ID, "withdraw"); err != nil {
		t.Fatal(err)
	}
	if _, err = eng.Activate(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Turns.ResolveApproval(ctx, old, "approve", "", nil, false, nil); err == nil {
		t.Fatal("stale approval accepted")
	}
	if ap, err := s.History.GetApproval(ctx, old); err != nil || ap.Status != "pending" {
		t.Fatal("invalid approval consumed", err)
	}
	fresh := queue()
	if _, err = s.Turns.ResolveApproval(ctx, fresh, "approve", "", nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := eng.Store().GetTask(ctx, a.ID); err != nil || got.Status != tasks.StatusPaused {
		t.Fatal("reviewed pause failed", err)
	}
	if _, err = s.Turns.ResolveApproval(ctx, fresh, "approve", "", nil, false, nil); err == nil {
		t.Fatal("approval replayed")
	}
}

func TestWorkflowGraphSavedReview(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.CreateTask(ctx, tasks.Task{Name: "review", GoalDomain: tasks.GoalNews, Status: tasks.StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`{"taskId":"` + task.ID + `","graph":{"version":1,"nodes":[{"id":"n","kind":"trigger","subtype":"manual","label":"Start"}]}}`)
	queue := func() string {
		draft, err := previewEditWorkflowGraph(ctx, s, "", raw)
		if err != nil {
			t.Fatal(err)
		}
		ap, _, err := s.History.QueueMCPReview(ctx, "trading-analyst", "edit_workflow_graph", raw, draft)
		if err != nil {
			t.Fatal(err)
		}
		return ap.ID
	}
	denied := queue()
	if _, err = s.Turns.ResolveApproval(ctx, denied, "reject", "", nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Turns.ResolveApproval(ctx, denied, "approve", "", nil, false, nil); err == nil {
		t.Fatal("reused rejected graph approval")
	}
	if got, err := eng.Store().GetTask(ctx, task.ID); err != nil || got.ActiveRevision != task.ActiveRevision || got.WorkflowGraph != nil || got.Status != task.Status {
		t.Fatal("rejection changed task", err)
	}
	old := queue()
	if _, err = eng.Pause(ctx, task.ID, "revoke"); err != nil {
		t.Fatal(err)
	}
	if _, err = eng.Activate(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Turns.ResolveApproval(ctx, old, "approve", "", nil, false, nil); err == nil {
		t.Fatal("applied edit after grant replacement")
	}
	if ap, err := s.History.GetApproval(ctx, old); err != nil || ap.Status != "pending" {
		t.Fatal("consumed expired binding", err)
	}
	stale := queue()
	task, err = eng.Store().GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	task.GoalObjective = "replacement revision"
	task, err = eng.SaveEdit(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Turns.ResolveApproval(ctx, stale, "approve", "", nil, false, nil); err == nil {
		t.Fatal("overwrote replacement revision")
	}
	if _, err = executeEditWorkflowGraph(ctx, s, "", raw); err == nil {
		t.Fatal("unreviewed edit applied")
	}
	fresh := queue()
	if _, err = s.Turns.ResolveApproval(ctx, fresh, "approve", "", nil, false, nil); err != nil {
		t.Fatal(err)
	}
	got, err := eng.Store().GetTask(ctx, task.ID)
	if err != nil || got.Status != tasks.StatusDraft || got.WorkflowGraph == nil || got.ActiveRevision != task.ActiveRevision+1 || got.Attachments.GrantID != "" {
		t.Fatalf("reviewed edit %+v %v", got, err)
	}
	if _, err = s.Turns.ResolveApproval(ctx, fresh, "approve", "", nil, false, nil); err == nil {
		t.Fatal("replayed edit")
	}
}

func TestWorkflowTriggerPinsReviewedScript(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	lab, err := s.quantLabService()
	if err != nil {
		t.Fatal(err)
	}
	script := quantlab.ScriptInput{ID: "approval-script", Name: "Approval Script", Category: "trend", Source: `signal("long", close > 0);`}
	if _, err = lab.SaveScript(ctx, script); err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`{"id":"alert","name":"Alert","kind":"fasedscript","condition":{"scriptId":"approval-script","venue":"hyperliquid","symbol":"BTC","interval":"1h"},"action":{"type":"notify"}}`)
	queue := func() string {
		draft, err := previewDraftEventTrigger(ctx, s, "", raw)
		if err != nil {
			t.Fatal(err)
		}
		ap, _, err := s.History.QueueMCPReview(ctx, "trading-analyst", "draft_event_trigger", raw, draft)
		if err != nil {
			t.Fatal(err)
		}
		return ap.ID
	}
	stale := queue()
	old, err := s.History.GetApproval(ctx, stale)
	if err != nil {
		t.Fatal(err)
	}
	script.Source = `signal("short", close > 0);`
	if _, err = lab.SaveScript(ctx, script); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Turns.ResolveApproval(ctx, stale, "approve", "", nil, false, nil); err == nil {
		t.Error("edited trigger approved")
	}
	if a, err := s.History.GetApproval(ctx, stale); err != nil || a.Status != "pending" {
		t.Error("changed trigger consumed", a.Status, err)
	}
	if _, err = executeDraftEventTrigger(ctx, s, "", json.RawMessage(old.PayloadJSON)); err == nil {
		t.Error("stale script saved at execution")
	}
	svc, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	if list, err := svc.ListTriggers(ctx); err != nil || len(list) != 0 {
		t.Error("trigger written before review", err)
	}
	if _, err = s.Turns.ResolveApproval(ctx, queue(), "approve", "", nil, false, nil); err != nil {
		t.Fatal(err)
	}
	list, err := svc.ListTriggers(ctx)
	if err != nil || len(list) != 1 || list[0].Condition.ScriptDigest == "" {
		t.Fatal("fresh approval not pinned", err)
	}
}

func TestAIRoleActivationRechecksPins(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	a := saveTestConnection(t, s)
	rt := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		admissionReply(w, modelRows("gpt-reviewed", "gpt-spare"))
	})
	if _, err := s.AI.RefreshProviderModels(ctx, a.Ref, rt); err != nil {
		t.Fatal(err)
	}
	engine, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	draft, err := engine.CreateTask(ctx, tasks.Task{Name: "AI review", GoalDomain: tasks.GoalResearch, ExecMode: tasks.ExecAI, Status: tasks.StatusDraft, ApprovalPolicy: tasks.ApprovalManual, Attachments: tasks.TaskAttachments{AIProvider: a.Ref, AIModel: "gpt-reviewed"}})
	if err != nil {
		t.Fatal(err)
	}
	review, _, err := engine.ReviewControl(ctx, tasks.Control{Action: "activate", TaskID: draft.ID})
	if err != nil {
		t.Fatal(err)
	}
	rt = httpsFixture(t, func(w http.ResponseWriter, r *http.Request) { admissionReply(w, modelRows("gpt-spare")) })
	if _, err = s.AI.RefreshProviderModels(ctx, a.Ref, rt); err != nil {
		t.Fatal(err)
	}
	if _, err = engine.ActivateReviewed(ctx, review); err == nil {
		t.Fatal("activated after losing entitlement")
	}
}

func activateFinancialFixture(t *testing.T, e *tasks.Engine, id string) tasks.Task {
	t.Helper()
	review, _, err := e.ReviewControl(t.Context(), tasks.Control{TaskID: id, Action: "activate"})
	if err != nil {
		t.Fatal(err)
	}
	active, err := e.ActivateReviewed(t.Context(), review)
	if err != nil {
		t.Fatal(err)
	}
	return active
}
