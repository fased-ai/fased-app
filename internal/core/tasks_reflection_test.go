package core

import (
	"context"
	"encoding/json"
	"github.com/fased-ai/fased-app/internal/workflows"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestWave12AVisualGraphRealAIGovernor4GateReflectionAndWENReplay(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := fixtureStore(t)
	s.providerFixture = true
	token := claimFixture(t, s)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", fstest.MapFS{"index.html": {Data: []byte("fixture")}})
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:7331"+path, strings.NewReader(body))
		r.Header.Set("Origin", "http://127.0.0.1:7331")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-CSRF-Token", csrfToken(token))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatalf("tasksEngine: %v", err)
	}

	// 1. Create a Hybrid Trading task with Reflection enabled + NotificationChannels.
	tradeTask, err := eng.CreateTask(ctx, tasks.Task{
		Name:           "Self-Learning BTC Momentum",
		GoalDomain:     tasks.GoalTrading,
		GoalObjective:  "Evaluate BTC 15m momentum and tune parameters safely",
		ScheduleKind:   tasks.ScheduleInterval,
		ScheduleSpec:   tasks.ScheduleSpec{IntervalSec: 300},
		ExecMode:       tasks.ExecHybrid,
		ApprovalPolicy: tasks.ApprovalSemiAuto,
		ExecutionBinding: tasks.ExecutionBinding{
			Venue:                "hyperliquid",
			Symbol:               "BTC",
			NotificationChannels: []string{"inbox"},
		},
		Constraints: tasks.TaskConstraints{
			MaxSpendUSD:     50,
			DailyLossCapUSD: 100,
			CooldownSec:     15,
		},
		ReflectionPolicy: tasks.ReflectionPolicy{
			Enabled:        true,
			CadenceRuns:    3,
			MinRunsForEval: 1,
			AutoPromote:    false,
		},
		Status: tasks.StatusDraft,
	})
	if err != nil {
		t.Fatalf("CreateTask(trade): %v", err)
	}

	// 2. GET /graph returns default starter graph; PUT /graph saves a custom multi-node DAG.
	wGetGraph := call(http.MethodGet, "/api/v1/tasks/"+tradeTask.ID+"/graph", "")
	if wGetGraph.Code != http.StatusOK || !strings.Contains(wGetGraph.Body.String(), "n_trigger") {
		t.Fatalf("GET /graph: %d %s", wGetGraph.Code, wGetGraph.Body.String())
	}

	customGraph := tasks.WorkflowGraph{
		Version: 1,
		Nodes: []tasks.WorkflowNode{
			{ID: "n_trig", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Every 5m", X: 40, Y: 120},
			{ID: "n_data", Kind: tasks.NodeKindData, Subtype: "market_candle", Label: "BTC Candles", X: 260, Y: 120, Config: map[string]any{"venue": "hyperliquid", "symbol": "BTC", "interval": "15m"}},
			{ID: "n_cond", Kind: tasks.NodeKindCondition, Subtype: "threshold", Label: "Signal Filter", X: 480, Y: 120},
			{ID: "n_ai", Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval", Label: "AI Risk Desk", X: 700, Y: 120},
			{ID: "n_act", Kind: tasks.NodeKindAction, Subtype: "trade_order", Label: "Execute Strategy", X: 920, Y: 120},
			{ID: "n_not", Kind: tasks.NodeKindNotify, Subtype: "notify_alert", Label: "Inbox Alert", X: 1140, Y: 120},
		},
		Edges: []tasks.WorkflowEdge{
			{ID: "e1", Source: "n_trig", Target: "n_data", Condition: tasks.EdgeAlways},
			{ID: "e2", Source: "n_data", Target: "n_cond", Condition: tasks.EdgeOnSuccess},
			{ID: "e3", Source: "n_cond", Target: "n_ai", Condition: tasks.EdgeOnSignal},
			{ID: "e4", Source: "n_ai", Target: "n_act", Condition: tasks.EdgeOnSuccess},
			{ID: "e5", Source: "n_act", Target: "n_not", Condition: tasks.EdgeOnSuccess},
		},
		Viewport: tasks.WorkflowViewport{X: 0, Y: 0, Zoom: 1},
	}
	graphBody, _ := json.Marshal(map[string]any{"graph": customGraph})
	wPutGraph := call(http.MethodPut, "/api/v1/tasks/"+tradeTask.ID+"/graph", string(graphBody))
	if wPutGraph.Code != http.StatusOK {
		t.Fatalf("PUT /graph: %d %s", wPutGraph.Code, wPutGraph.Body.String())
	}

	// 3. Run task -> executes all 6 DAG nodes with real fixture Agent V2 LLM tokens > 0 and nodeTraces.
	wRun := call(http.MethodPost, "/api/v1/tasks/"+tradeTask.ID+"/run", `{}`)
	if wRun.Code != http.StatusOK {
		t.Fatalf("POST /run: %d %s", wRun.Code, wRun.Body.String())
	}
	var runResp struct {
		Run tasks.TaskRun `json:"run"`
	}
	if err := json.Unmarshal(wRun.Body.Bytes(), &runResp); err != nil {
		t.Fatalf("unmarshal run: %v", err)
	}
	if !strings.Contains(runResp.Run.ResultJSON, "nodeTraces") {
		t.Fatalf("expected nodeTraces in visual graph run resultJson, got %s", runResp.Run.ResultJSON)
	}
	if runResp.Run.TokensIn <= 0 && runResp.Run.TokensOut <= 0 {
		t.Fatalf("expected live fixture Agent V2 governor to record non-zero tokens, got in=%d out=%d", runResp.Run.TokensIn, runResp.Run.TokensOut)
	}

	// 4. POST /reflect -> runs real QuantLab 4-Gate validation, records reflection + proposed revision.
	wReflect := call(http.MethodPost, "/api/v1/tasks/"+tradeTask.ID+"/reflect", `{}`)
	if wReflect.Code != http.StatusOK {
		t.Fatalf("POST /reflect: %d %s", wReflect.Code, wReflect.Body.String())
	}
	var refResp workflows.ReflectionEvalResponse
	if err := json.Unmarshal(wReflect.Body.Bytes(), &refResp); err != nil {
		t.Fatalf("unmarshal reflect: %v", err)
	}
	if refResp.Revision == nil || refResp.Revision.ValidationKind != "quantlab_4gate" {
		t.Fatalf("expected quantlab_4gate revision from trading reflection, got %+v", refResp.Revision)
	}
	if refResp.Reflection.AutoPromoted {
		t.Fatalf("expected semi_auto task NOT to auto-promote revision")
	}

	// 5. Approve revision -> promotes to v2; rollback -> restores v1 and records rollback lesson.
	wApprove := call(http.MethodPost, "/api/v1/tasks/"+tradeTask.ID+"/revisions/"+refResp.Revision.ID+"/approve", `{}`)
	if wApprove.Code != http.StatusOK {
		t.Fatalf("POST /revisions/approve: %d %s", wApprove.Code, wApprove.Body.String())
	}
	wRollback := call(http.MethodPost, "/api/v1/tasks/"+tradeTask.ID+"/revisions/"+refResp.Revision.ID+"/rollback", `{}`)
	if wRollback.Code != http.StatusOK {
		t.Fatalf("POST /revisions/rollback: %d %s", wRollback.Code, wRollback.Body.String())
	}
	wLessons := call(http.MethodGet, "/api/v1/tasks/"+tradeTask.ID+"/lessons", "")
	if wLessons.Code != http.StatusOK || !strings.Contains(wLessons.Body.String(), "rolled back") {
		t.Fatalf("GET /lessons: %d %s", wLessons.Code, wLessons.Body.String())
	}
	wDetail := call(http.MethodGet, "/api/v1/tasks/"+tradeTask.ID, "")
	if wDetail.Code != http.StatusOK || !strings.Contains(wDetail.Body.String(), "revisions") || !strings.Contains(wDetail.Body.String(), "reflections") {
		t.Fatalf("GET /tasks/{id} missing reflection fields: %d %s", wDetail.Code, wDetail.Body.String())
	}

	// 6. WEN Mining task reflection runs real chronological IS+OOS replay via SimulateStrategy.
	mineTask, err := eng.CreateTask(ctx, tasks.Task{
		Name:           "Self-Learning WEN Miner",
		GoalDomain:     tasks.GoalMining,
		GoalObjective:  "Optimize WEN 10m range allocation",
		ScheduleKind:   tasks.ScheduleInterval,
		ScheduleSpec:   tasks.ScheduleSpec{IntervalSec: 600},
		ExecMode:       tasks.ExecStandalone,
		ApprovalPolicy: tasks.ApprovalSemiAuto,
		Attachments:    tasks.TaskAttachments{StrategyID: "wide"},
		Status:         tasks.StatusDraft,
	})
	if err != nil {
		t.Fatalf("CreateTask(mining): %v", err)
	}
	mineRef, err := s.workflows().Reflect(ctx, mineTask.ID)
	if err != nil {
		t.Fatalf("EvaluateTaskReflection(mining): %v", err)
	}
	if mineRef.Revision == nil || mineRef.Revision.ValidationKind != "wen_oos_replay" {
		t.Fatalf("expected wen_oos_replay validation for mining task, got %+v", mineRef.Revision)
	}

	// 7. Read-only Agent V2 / MCP tools return structured reflections & lessons cleanly.
	if _, err := registeredTaskTool(t, "tasks_reflections").execute(ctx, s, "", json.RawMessage(`{"taskId":"`+tradeTask.ID+`"}`)); err != nil {
		t.Fatalf("tasks_reflections: %v", err)
	}
	if _, err := registeredTaskTool(t, "tasks_lessons").execute(ctx, s, "", json.RawMessage(`{"taskId":"`+tradeTask.ID+`"}`)); err != nil {
		t.Fatalf("tasks_lessons: %v", err)
	}
}
