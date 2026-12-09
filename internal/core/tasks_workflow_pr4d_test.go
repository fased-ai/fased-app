package core

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/hub"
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

	out1, err := s.executeTaskWorkflowGraph(ctx, gridTask, tasks.RunInput{TriggerSource: "scheduler"})
	if err != nil || out1.ActionTaken != "grid_ladder_routed" {
		t.Fatalf("first grid run expected grid_ladder_routed, got %+v err=%v", out1, err)
	}
	snap1, err := ts.GetSnapshot(ctx)
	if err != nil || len(snap1.Plans) != 1 || snap1.Plans[0].BotID != gridTask.ID {
		t.Fatalf("expected 1 grid order plan bound to %s, got %+v err=%v", gridTask.ID, snap1.Plans, err)
	}

	out2, err := s.executeTaskWorkflowGraph(ctx, gridTask, tasks.RunInput{TriggerSource: "scheduler"})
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
	dcaOut, err := s.executeTaskWorkflowGraph(ctx, dcaTask, tasks.RunInput{TriggerSource: "manual"})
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
	scOut, err := s.executeTaskWorkflowGraph(ctx, scriptTask, tasks.RunInput{TriggerSource: "manual"})
	if err != nil || scOut.ActionTaken != "trade_order_routed" || !scOut.SignalEmitted {
		t.Fatalf("expected fasedscript -> trade_order_routed, got %+v err=%v", scOut, err)
	}

	// 4. Live wallet/venue account + ApprovalSemiAuto fails closed into pending_approval without live submission.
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
	gateOut, err := s.executeTaskWorkflowGraph(ctx, liveGateTask, tasks.RunInput{TriggerSource: "manual"})
	if err != nil || gateOut.Status != "pending_approval" || gateOut.ActionTaken != "twap_order_pending_approval" {
		t.Fatalf("expected pending_approval gate on live semi_auto task, got %+v err=%v", gateOut, err)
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
}
