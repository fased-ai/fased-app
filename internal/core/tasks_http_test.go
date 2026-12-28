package core

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestTaskCommandBoundaries(t *testing.T) {
	s := fixtureStore(t)
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	create := func(name string) tasks.Task {
		t.Helper()
		task, err := e.Store().CreateTask(ctx, tasks.Task{Name: name, GoalDomain: tasks.GoalNews})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	parent, child, other := create("Parent"), create("Child"), create("Other")
	server, token, csrf := startV2HTTPTestServer(t, s)
	check := func(method, path, body string, status int) {
		t.Helper()
		resp := stage4Req(server.Config.Handler, method, server.URL, "/api/v1/tasks/"+path, body, token, server.URL, csrf)
		if resp.Code != status || !json.Valid(resp.Body.Bytes()) {
			t.Errorf("%s %s: want one JSON response with %d, got %d %s", method, path, status, resp.Code, resp.Body.String())
		}
	}
	check(http.MethodPost, parent.ID+"/worker-setup", "{}", 404)
	for _, action := range []string{"activate", "pause", "stop", "run", "reflect", "revisions/rev/approve", "edges/link"} {
		check(http.MethodGet, parent.ID+"/"+action, "", 405)
	}
	check(http.MethodPatch, parent.ID+"/edges", "{}", 405)
	check(http.MethodPost, parent.ID+"/run/extra", "{}", 404)
	check(http.MethodPost, parent.ID+"/pause", `{"unexpected":true}`, 400)
	if task, err := e.Store().GetTask(ctx, parent.ID); err != nil || task.Status != parent.Status {
		t.Errorf("invalid pause changed status from %s to %s (%v)", parent.Status, task.Status, err)
	}
	if _, err := toolTasksList(ctx, s, "", json.RawMessage(`{"status":7}`)); err == nil {
		t.Error("invalid tool filter was ignored")
	}
	if _, err := registeredTaskTool(t, "tasks_runs").execute(ctx, s, "", json.RawMessage(`{"taskId":"`+parent.ID+`","limit":"bad"}`)); err == nil {
		t.Error("invalid tool limit was ignored")
	}
	rev, err := e.Store().CreateRevision(ctx, tasks.TaskRevision{TaskID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	reject := "/revisions/" + rev.ID + "/reject"
	check(http.MethodPost, other.ID+reject, "{}", 400)
	check(http.MethodPost, parent.ID+reject, "{}", 200)
	history, err := e.ReadRevisionHistory(ctx, parent.ID)
	if err != nil || len(history.Revisions) != 1 || history.Revisions[0].Status != "rejected" {
		t.Fatalf("unexpected revision history after rejection (%v)", err)
	}
	for _, id := range []string{parent.ID, child.ID} {
		edge, err := e.Store().AddEdge(ctx, tasks.TaskEdge{ParentTaskID: parent.ID, ChildTaskID: child.ID, Condition: tasks.EdgeOnSuccess})
		if err != nil {
			t.Fatal(err)
		}
		suffix := "/edges/" + edge.ID
		check(http.MethodDelete, other.ID+suffix, "{}", 404)
		if edges, err := e.Store().ListEdges(ctx, parent.ID); err != nil || len(edges) != 1 {
			t.Errorf("unrelated task removed link (%v)", err)
		}
		check(http.MethodDelete, id+suffix, "{}", 200)
		check(http.MethodDelete, id+suffix, "{}", 404)
	}
}

func TestTaskDetailReadFailures(t *testing.T) {
	s := fixtureStore(t)
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	task, err := e.Store().CreateTask(ctx, tasks.Task{Name: "News review", GoalDomain: tasks.GoalNews})
	if err != nil {
		t.Fatal(err)
	}
	server, token, csrf := startV2HTTPTestServer(t, s)
	get := func(t *testing.T, id string, status int) map[string]json.RawMessage {
		t.Helper()
		resp := stage4Req(server.Config.Handler, http.MethodGet, server.URL, "/api/v1/tasks/"+id, "", token, "", "")
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(resp.Body.Bytes(), &fields); err != nil || resp.Code != status {
			t.Errorf("GET %s: got %d, want %d (decode %v)", id, resp.Code, status, err)
		} else if status >= 400 && (len(fields) != 1 || len(fields["error"]) == 0 || strings.Contains(resp.Body.String(), "SQL") || strings.Contains(resp.Body.String(), "task_")) {
			t.Errorf("partial response or exposed internal error for %s", id)
		}
		return fields
	}
	checkLookup := func(t *testing.T, id string, status int) {
		t.Helper()
		get(t, id, status)
		get(t, id+"/graph", status)
		for _, action := range []string{"activate", "replay", "paper", "revisions/unknown/approve"} {
			resp := stage4Req(server.Config.Handler, http.MethodPost, server.URL, "/api/v1/tasks/"+id+"/"+action, "{}", token, server.URL, csrf)
			if resp.Code != status || strings.Contains(resp.Body.String(), "SQL") {
				t.Errorf("%s lookup: status %d, want %d", action, resp.Code, status)
			}
		}
	}
	checkLookup(t, "absent", 404)
	if graph := get(t, task.ID+"/graph", 200); len(graph["graph"]) == 0 || string(graph["taskId"]) != strconv.Quote(task.ID) {
		t.Fatal("missing default workflow graph")
	}
	empty := get(t, task.ID, 200)
	for _, key := range []string{"edges", "logs", "lessons", "runs", "reflections", "revisions"} {
		if got := string(empty[key]); got != "[]" {
			t.Errorf("%s: expected empty array, got %s", key, got)
		}
	}
	for i := 1; i <= 32; i++ {
		if _, err := e.Store().CreateRevision(ctx, tasks.TaskRevision{TaskID: task.ID, Version: i}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Store().RecordReflection(ctx, tasks.TaskReflection{TaskID: task.ID, RevisionVersion: i}); err != nil {
			t.Fatal(err)
		}
	}
	history := task.ID + "/revisions"
	check := func(t *testing.T, id string, fields, revisions int) {
		t.Helper()
		body := get(t, id, 200)
		var revs []tasks.TaskRevision
		var refs []tasks.TaskReflection
		if len(body) != fields || json.Unmarshal(body["revisions"], &revs) != nil || len(revs) != revisions || revs[0].Version != 32 || json.Unmarshal(body["reflections"], &refs) != nil || len(refs) != 20 {
			t.Errorf("%s: wrong shape, order or limits (%d fields, %d revisions, %d reflections)", id, len(body), len(revs), len(refs))
		}
	}
	db, err := sql.Open("sqlite", sqliteDSN(filepath.Join(s.dir, "tasks", "tasks.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, table := range []string{"tasks", "task_edges", "task_runs", "task_logs", "task_revisions", "task_reflections", "task_lessons"} {
		t.Run(table, func(t *testing.T) {
			if _, err := db.ExecContext(ctx, "ALTER TABLE "+table+" RENAME TO unavailable"); err != nil {
				t.Fatal(err)
			}
			if table == "tasks" {
				checkLookup(t, task.ID, 500)
			} else {
				get(t, task.ID, 500)
			}
			if table == "task_revisions" || table == "task_reflections" {
				get(t, history, 500)
			}
			if _, err := db.ExecContext(ctx, "ALTER TABLE unavailable RENAME TO "+table); err != nil {
				t.Fatal(err)
			}
			check(t, task.ID, 7, 20)
			check(t, history, 2, 30)
		})
	}
}

func TestUniversalTaskEngineCoreRoutesWSKillAndAgentDraft(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Close(ctx)
		<-serveDone
	})

	// Activation reads both stop controls and fails closed while either store
	// is unavailable. Finish opening them before testing the approval path.
	if _, err := srv.Store.tradeService(); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Store.automationService(); err != nil {
		t.Fatal(err)
	}
	if srv.Store.isGlobalKillActive(t.Context()) {
		t.Fatal("fixture stop controls not ready for activation")
	}

	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)
	csrf := csrfToken(token)

	// 1. Optional SQLite path registration preserves clean backup/migration detection.
	if !slices.Contains(OptionalStateSQLitePaths(), "tasks/tasks.sqlite") {
		t.Fatalf("missing tasks/tasks.sqlite in OptionalStateSQLitePaths(): %v", OptionalStateSQLitePaths())
	}

	// 2. Libraries endpoint exposes seeded personas, skills, and ready-made templates.
	libResp := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/tasks/libraries", "", token, "", "")
	if libResp.Code != http.StatusOK || !strings.Contains(libResp.Body.String(), "tpl-contrarian-ev-miner") {
		t.Fatalf("GET /api/v1/tasks/libraries failed (%d): %s", libResp.Code, libResp.Body.String())
	}

	// 3. Instantiate a draft task, execute run-now, and verify runs + logs endpoints.
	instResp := stage4Req(
		h, http.MethodPost, srv.URL,
		"/api/v1/tasks/from-template",
		`{"templateId":"tpl-news-sentinel","overrides":{"name":"Live Macro Scan","status":"draft"}}`,
		token, srv.URL, csrf,
	)
	if instResp.Code != http.StatusCreated {
		t.Fatalf("instantiate failed (%d): %s", instResp.Code, instResp.Body.String())
	}
	var instWrap struct {
		Task tasks.Task `json:"task"`
	}
	if err := json.Unmarshal(instResp.Body.Bytes(), &instWrap); err != nil || instWrap.Task.ID == "" {
		t.Fatalf("decode instantiated task: %v body=%s", err, instResp.Body.String())
	}
	created := instWrap.Task

	runResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/tasks/"+created.ID+"/run", `{}`, token, srv.URL, csrf)
	if runResp.Code != http.StatusOK {
		t.Fatalf("run failed (%d): %s", runResp.Code, runResp.Body.String())
	}
	runsResp := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/tasks/"+created.ID+"/runs?limit=5", "", token, "", "")
	if runsResp.Code != http.StatusOK || !strings.Contains(runsResp.Body.String(), created.ID) {
		t.Fatalf("GET runs failed (%d): %s", runsResp.Code, runsResp.Body.String())
	}
	var manual struct{ Run tasks.TaskRun }
	if err := json.Unmarshal(runResp.Body.Bytes(), &manual); err != nil || manual.Run.ID == "" {
		t.Fatalf("missing manual run (%v)", err)
	}
	report, err := registeredTaskTool(t, "tasks_runs").execute(t.Context(), srv.Store, "", json.RawMessage(`{"taskId":"`+created.ID+`","limit":1}`))
	if err != nil {
		t.Fatal(err)
	}
	runs := report.(map[string]any)["runs"].([]tasks.TaskRun)
	if len(runs) != 1 || runs[0].ID != manual.Run.ID || runs[0].TriggerSource != "manual" {
		t.Error("task tool did not return the same manual run as HTTP")
	}
	logsResp := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/tasks/"+created.ID+"/logs?limit=10", "", token, "", "")
	if logsResp.Code != http.StatusOK {
		t.Fatalf("GET logs failed (%d): %s", logsResp.Code, logsResp.Body.String())
	}

	// 4. Workflow creation builds parent->child edge.
	workflowResp := stage4Req(
		h, http.MethodPost, srv.URL,
		"/api/v1/tasks/workflow",
		`{
			"name":"News Macro Trigger",
			"goalDomain":"news",
			"goalObjective":"Monitor macro catalysts and notify downstream",
			"scheduleKind":"interval",
			"scheduleSpec":{"intervalSec":300},
			"approvalPolicy":"manual",
			"children":[{"name":"Downstream Notify","goalDomain":"notifications","execMode":"standalone","condition":"on_signal"}]
		}`,
		token, srv.URL, csrf,
	)
	if workflowResp.Code != http.StatusCreated || !strings.Contains(workflowResp.Body.String(), "Downstream Notify") {
		t.Fatalf("POST /api/v1/tasks/workflow failed (%d): %s", workflowResp.Code, workflowResp.Body.String())
	}
	edgesResp := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/tasks/edges", "", token, "", "")
	if edgesResp.Code != http.StatusOK || !strings.Contains(edgesResp.Body.String(), `"condition":"on_signal"`) {
		t.Fatalf("GET /api/v1/tasks/edges failed (%d): %s", edgesResp.Code, edgesResp.Body.String())
	}

	// 4b. PATCH updates task fields while preserving templateId & run counts.
	patchResp := stage4Req(
		h, http.MethodPatch, srv.URL,
		"/api/v1/tasks/"+created.ID,
		`{"name":"Live Macro Scan Updated","goalDomain":"news","goalObjective":"Updated objective","scheduleKind":"interval","scheduleSpec":{"intervalSec":120},"execMode":"hybrid","approvalPolicy":"manual"}`,
		token, srv.URL, csrf,
	)
	if patchResp.Code != http.StatusOK || !strings.Contains(patchResp.Body.String(), `"name":"Live Macro Scan Updated"`) || !strings.Contains(patchResp.Body.String(), `"templateId":"tpl-news-sentinel"`) {
		t.Fatalf("PATCH /api/v1/tasks/%s failed (%d): %s", created.ID, patchResp.Code, patchResp.Body.String())
	}

	// 5. Step-up gate enforced when activating auto+wallet task.
	autoTaskResp := stage4Req(
		h, http.MethodPost, srv.URL,
		"/api/v1/tasks",
		`{"name":"WEN EV Miner","goalDomain":"mining","scheduleKind":"interval","scheduleSpec":{"intervalSec":60},"execMode":"standalone","approvalPolicy":"auto","executionBinding":{"walletHandle":"@wallet:wal-mining-1"},"status":"draft"}`,
		token, srv.URL, csrf,
	)
	if autoTaskResp.Code != http.StatusCreated {
		t.Fatalf("create auto draft failed (%d): %s", autoTaskResp.Code, autoTaskResp.Body.String())
	}
	var autoWrap struct {
		Task tasks.Task `json:"task"`
	}
	_ = json.Unmarshal(autoTaskResp.Body.Bytes(), &autoWrap)
	autoTask := autoWrap.Task

	unstepped := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/tasks/"+autoTask.ID+"/activate", `{}`, token, srv.URL, csrf)
	if unstepped.Code == http.StatusOK {
		t.Fatalf("expected step-up rejection activating auto+wallet task, got 200: %s", unstepped.Body.String())
	}

	stepBody, _ := json.Marshal(map[string]string{
		"password": testPassword,
		"action":   "task-activate",
		"walletId": autoTask.ID,
	})
	stepResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/auth/step-up", string(stepBody), token, srv.URL, csrf)
	if stepResp.Code != http.StatusOK {
		t.Fatalf("step-up failed (%d): %s", stepResp.Code, stepResp.Body.String())
	}
	var stepOut struct {
		StepUpToken string `json:"stepUpToken"`
	}
	_ = json.Unmarshal(stepResp.Body.Bytes(), &stepOut)
	stepped := stage4ReqWithStepUp(h, http.MethodPost, srv.URL, "/api/v1/tasks/"+autoTask.ID+"/activate", `{}`, token, srv.URL, csrf, stepOut.StepUpToken)
	if stepped.Code != http.StatusOK || !strings.Contains(stepped.Body.String(), `"status":"active"`) {
		t.Fatalf("step-up task activation failed (%d): %s", stepped.Code, stepped.Body.String())
	}

	// 6. Stream WS topics "tasks" & "task:<id>" parse and live WS receives task mutations.
	if p, err := parseStreamTopic("tasks"); err != nil || p.kind != "tasks" {
		t.Fatalf("parseStreamTopic(tasks): %+v err=%v", p, err)
	}
	if p, err := parseStreamTopic("task:" + autoTask.ID); err != nil || p.kind != "task" || p.symbol != autoTask.ID {
		t.Fatalf("parseStreamTopic(task:id): %+v err=%v", p, err)
	}

	ticketResp := doV2JSONRequest(t, http.MethodPost, srv.URL+"/api/v1/stream/ticket", srv.URL, token, csrf, `{}`, "application/json")
	var ticketPayload struct {
		Ticket string `json:"ticket"`
	}
	if ticketResp.StatusCode != http.StatusOK || json.NewDecoder(ticketResp.Body).Decode(&ticketPayload) != nil || ticketPayload.Ticket == "" {
		ticketResp.Body.Close()
		t.Fatalf("expected 200 stream ticket, got %d", ticketResp.StatusCode)
	}
	ticketResp.Body.Close()

	conn, _, err := websocket.Dial(t.Context(), httpToWSURL(srv.URL)+"/api/v1/stream", &websocket.DialOptions{
		Subprotocols: []string{"fased.stream.v1", "fased.ticket." + ticketPayload.Ticket},
		HTTPHeader:   http.Header{"Origin": []string{srv.URL}},
	})
	if err != nil {
		t.Fatalf("WS Dial failed: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	readFrame := func() streamOutboundFrame {
		t.Helper()
		rCtx, rCancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer rCancel()
		_, raw, rErr := conn.Read(rCtx)
		if rErr != nil {
			t.Fatalf("WS Read failed: %v", rErr)
		}
		var out streamOutboundFrame
		_ = json.Unmarshal(raw, &out)
		return out
	}

	if ready := readFrame(); ready.Type != "ready" {
		t.Fatalf("expected ready frame, got %+v", ready)
	}
	if err := conn.Write(t.Context(), websocket.MessageText, []byte(`{"op":"sub","topics":["tasks"]}`)); err != nil {
		t.Fatalf("write sub failed: %v", err)
	}
	if ack := readFrame(); ack.Type != "ack" || ack.Event != "sub" {
		t.Fatalf("expected sub ack, got %+v", ack)
	}

	// Trigger pause and confirm WS pushes task event.
	pauseResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/tasks/"+autoTask.ID+"/pause", `{"reason":"manual check"}`, token, srv.URL, csrf)
	if pauseResp.Code != http.StatusOK || !strings.Contains(pauseResp.Body.String(), `"status":"paused"`) {
		t.Fatalf("pause failed (%d): %s", pauseResp.Code, pauseResp.Body.String())
	}
	foundTaskEvent := false
	for range 6 {
		f := readFrame()
		if f.Topic == "tasks" {
			foundTaskEvent = true
			break
		}
	}
	if !foundTaskEvent {
		t.Fatal("expected WS tasks notification on pause mutation")
	}

	// 7. Global kill switch halts active tasks cleanly.
	actCreated := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/tasks/"+created.ID+"/activate", `{}`, token, srv.URL, csrf)
	if actCreated.Code != http.StatusBadRequest || !strings.Contains(actCreated.Body.String(), "specific AI account and model") {
		t.Fatalf("unbound hybrid approval: %d %s", actCreated.Code, actCreated.Body.String())
	}
	// Exercise the kill switch on a separate deterministic draft without granting AI.
	det := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/tasks", `{"name":"Deterministic scan","goalDomain":"news","goalObjective":"Monitor","scheduleKind":"interval","scheduleSpec":{"intervalSec":120},"execMode":"standalone","approvalPolicy":"manual","status":"draft"}`, token, srv.URL, csrf)
	var scan struct{ Task tasks.Task }
	if det.Code != http.StatusCreated || json.Unmarshal(det.Body.Bytes(), &scan) != nil || scan.Task.ID == "" {
		t.Fatal(det.Body.String())
	}
	actCreated = stage4Req(h, http.MethodPost, srv.URL, "/api/v1/tasks/"+scan.Task.ID+"/activate", `{}`, token, srv.URL, csrf)
	if actCreated.Code != http.StatusOK {
		t.Fatalf("activate created task failed (%d): %s", actCreated.Code, actCreated.Body.String())
	}
	if _, err := srv.Store.syncGlobalKill(t.Context(), true, "emergency test", "tester"); err != nil {
		t.Fatal(err)
	}
	eng, tErr := srv.Store.tasksEngine()
	if tErr != nil {
		t.Fatalf("tasksEngine: %v", tErr)
	}
	gotAfterKill, _ := eng.Store().GetTask(t.Context(), scan.Task.ID)
	if gotAfterKill.Status != tasks.StatusKilled {
		t.Fatalf("expected task killed on global kill switch, got %s", gotAfterKill.Status)
	}
	if _, err := srv.Store.syncGlobalKill(t.Context(), false, "clear", "tester"); err != nil {
		t.Fatal(err)
	}

	// 8. Agent V2 draft_task_v2 preserves taint and always saves in draft status.
	taintedCtx := agents.WithTaintState(t.Context(), true)
	res, err := executeDraftTaskV2(taintedCtx, srv.Store, "thread-1", json.RawMessage(`{"name":"Agent Drafted Scan","goalDomain":"news","scheduleKind":"interval","intervalSec":300,"execMode":"ai","approvalPolicy":"auto"}`))
	if err != nil {
		t.Fatalf("executeDraftTaskV2: %v", err)
	}
	outMap := res.(map[string]any)
	drafted := outMap["task"].(tasks.Task)
	if drafted.Status != tasks.StatusDraft || !drafted.Tainted {
		t.Fatalf("expected tainted draft status from agent tool, got status=%s tainted=%v", drafted.Status, drafted.Tainted)
	}
}

func TestPhase5TasksAutoSweepAndDefaultMiningWallet(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// This test drives the workflow directly. Starting the server would also
	// schedule the active sweep as soon as it is created.
	store := fixtureStore(t)
	svc, err := store.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	wVault, err := svc.CreateNativeWallet(ctx, "Vault Cold", custody.RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(vault): %v", err)
	}
	wTrade, err := svc.CreateNativeWallet(ctx, "Hot Trader", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(trade): %v", err)
	}
	pol := wTrade.Policy
	pol.ApprovalMode = custody.ApprovalBoundedAuto
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked"}
	pol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram}
	pol.Destinations = []string{wVault.PublicKey}
	pol.SOLCap = custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 2_000_000_000, MaxDailyRaw: 5_000_000_000}
	pol.Sweep = &custody.SweepPolicy{
		Enabled:              true,
		Destination:          wVault.Handle,
		TriggerAboveLamports: 1_000_000_000,
		KeepReserveLamports:  500_000_000,
		SweepPercent:         50,
	}
	wTrade, err = svc.UpdatePolicy(ctx, wTrade.ID, pol, true, wTrade.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// 1. Portfolio auto-sweep task in manual mode returns preview without executing.
	previewOut, err := store.workflows().Run(ctx, tasks.Task{
		ID:             "tsk-sweep-preview",
		Name:           "Sweep Preview",
		GoalDomain:     tasks.GoalPortfolio,
		ApprovalPolicy: tasks.ApprovalManual,
		ExecutionBinding: tasks.ExecutionBinding{
			WalletHandle: wTrade.Handle,
		},
		Attachments: tasks.TaskAttachments{StrategyID: "auto-sweep"},
	}, tasks.RunInput{TriggerSource: "manual"})
	if err != nil || previewOut.ActionTaken != "wallet_auto_sweep_preview" {
		t.Fatalf("expected wallet_auto_sweep_preview, got out=%+v err=%v", previewOut, err)
	}

	// 2. Portfolio auto-sweep task in auto mode executes SOL sweep to configured Vault.
	sweepEngine, err := store.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	sweep, err := sweepEngine.CreateTask(ctx, tasks.Task{Constraints: tasks.TaskConstraints{MaxRuns: 1, MaxSpendUSD: 300}, Status: tasks.StatusDraft,
		ID:             "tsk-sweep-auto",
		Name:           "Vault Profit Sweep",
		GoalDomain:     tasks.GoalPortfolio,
		ApprovalPolicy: tasks.ApprovalAuto,
		ExecutionBinding: tasks.ExecutionBinding{
			WalletHandle: wTrade.Handle,
		},
		Attachments: tasks.TaskAttachments{StrategyID: "auto-sweep"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sweep = activateFinancialFixture(t, sweepEngine, sweep.ID)
	autoOut, err := store.workflows().Run(ctx, sweep, tasks.RunInput{TriggerSource: "schedule"})
	if err != nil || autoOut.ActionTaken != "wallet_auto_sweep" || !autoOut.SignalEmitted {
		t.Fatalf("expected wallet_auto_sweep execution, got out=%+v err=%v", autoOut, err)
	}
	_, ledger, _, err := svc.ListActivity(ctx, wTrade.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger) != 1 || ledger[0].Destination != wVault.PublicKey {
		t.Fatal("expected exactly one sweep to the configured vault")
	}

	// 3. GoalMining with empty WalletHandle resolves default devnet mining wallet cleanly.
	wMine, err := svc.CreateNativeWallet(ctx, "Default Dev Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(mining): %v", err)
	}
	mEng, err := store.wenMiningEngine()
	if err != nil {
		t.Fatalf("wenMiningEngine: %v", err)
	}
	if gotID := mEng.ResolveDefaultMiningWalletID(ctx, "devnet"); gotID != wMine.ID {
		t.Fatalf("expected ResolveDefaultMiningWalletID=%s, got %q", wMine.ID, gotID)
	}
}

func TestTasksStreamSSEEmitsReadyEvent(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Close(ctx)
		<-serveDone
	})

	token := claimFixture(t, srv.Store)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/v1/tasks/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")

	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("GET /api/v1/tasks/stream failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE status=%d content-type=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	reader := bufio.NewReader(resp.Body)
	var eventName, dataLine string
	for {
		line, readErr := reader.ReadString('\n')
		if readErr != nil {
			t.Fatalf("read SSE stream failed: %v", readErr)
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
		} else if strings.HasPrefix(trimmed, "data:") {
			dataLine = strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
			break
		}
	}
	if eventName != "ready" || !strings.Contains(dataLine, `"ok":true`) {
		t.Fatalf("expected ready event with ok:true, got event=%q data=%q", eventName, dataLine)
	}
}

func TestStopColdTasks(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	st, err := tasks.NewStore(s.dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(ctx, tasks.Task{Name: "cold", GoalDomain: tasks.GoalNews})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetTaskStatus(ctx, task.ID, tasks.StatusActive, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if s.loadedTasksEngine() != nil {
		t.Fatal("expected cold engine")
	}
	if _, err := s.syncGlobalKill(ctx, true, "stop", "owner"); err != nil {
		t.Fatal(err)
	}
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Store().GetTask(ctx, task.ID)
	if err != nil || got.Status != tasks.StatusKilled {
		t.Errorf("cold task: %s %v", got.Status, err)
	}
}

func TestStopDraftCannotResume(t *testing.T) {
	s := fixtureStore(t)
	if _, err := s.syncGlobalKill(t.Context(), true, "stop", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := executeDraftKillSwitch(t.Context(), s, "", json.RawMessage(`{"engaged":false}`)); err == nil || !s.isGlobalKillActive(t.Context()) {
		t.Error("agent draft bypassed owner resume")
	}
}

func TestStopPartialTaskHTTP(t *testing.T) {
	s := fixtureStore(t)
	s.custodyUnavailableReason = "offline"
	server, token, csrf := startV2HTTPTestServer(t, s)
	resp := doV2JSONRequest(t, http.MethodPost, server.URL+"/api/v1/tasks/kill-all", server.URL, token, csrf, `{"reason":"stop"}`, "application/json")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || !s.isGlobalKillActive(t.Context()) {
		t.Errorf("partial task stop status %d", resp.StatusCode)
	}
}

func TestStopTaskSurvivorBlocksResume(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	task, err := e.Store().CreateTask(ctx, tasks.Task{Name: "racing task", GoalDomain: tasks.GoalNews})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.syncGlobalKill(ctx, true, "stop", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store().SetTaskStatus(ctx, task.ID, tasks.StatusActive, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.syncGlobalKill(ctx, false, "resume", "owner"); err == nil || !s.isGlobalKillActive(ctx) {
		t.Error("resumed before local task reconciliation")
	}
	if _, err = s.syncGlobalKill(ctx, true, "reconcile", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.syncGlobalKill(ctx, false, "resume", "owner"); err != nil || s.isGlobalKillActive(ctx) {
		t.Fatalf("reconciled resume: %v", err)
	}

}

type failedStreamWriter struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
	failed    bool
}

func (w *failedStreamWriter) SetWriteDeadline(d time.Time) error {
	w.deadlines = append(w.deadlines, d)
	return nil
}
func (w *failedStreamWriter) FlushError() error { w.failed = true; return http.ErrAbortHandler }

func TestSSEModuleStreamsBoundWritesAndReleaseOnFlushFailure(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	h := &HTTPHandler{store: s}
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	intel, err := s.worldIntelService()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, event string
		serve       func(http.ResponseWriter, *http.Request)
	}{
		{"tasks", "ready", func(w http.ResponseWriter, r *http.Request) { h.tasksStreamSSE(w, r, "fixture", eng) }},
		{"automation", "ready", func(w http.ResponseWriter, r *http.Request) { h.automationStreamSSE(w, r, "fixture", a) }},
		{"intel", "snapshot", func(w http.ResponseWriter, r *http.Request) { h.worldIntelStreamSSE(w, r, "fixture", intel) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			w := &failedStreamWriter{ResponseRecorder: httptest.NewRecorder()}
			tc.serve(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil))
			if !strings.HasPrefix(w.Body.String(), "event: "+tc.event+"\n") || !w.failed || len(w.deadlines) != 2 || w.deadlines[0].IsZero() || !w.deadlines[1].IsZero() || ctx.Err() != nil || h.activeSSEConns.Load() != 0 || len(h.activeStreams) != 0 {
				t.Errorf("status=%d deadlines=%v flush failure observed=%t ctx=%v active=%d", w.Code, w.deadlines, w.failed, ctx.Err(), h.activeSSEConns.Load())
			}
		})
	}
}

func TestC2AbsentStopAndBridgeRestart(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	for _, active := range []bool{true, false} {
		if ids, err := s.syncTasksKill(ctx, active, "test", "owner"); err != nil || len(ids) != 0 || s.loadedTasksEngine() != nil {
			t.Fatalf("absent engine: %v %v", ids, err)
		}
	}
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s.startTaskEventBridge(ctx, e)
		s.busNotifyMu.Lock()
		first := s.taskBridge
		s.busNotifyMu.Unlock()
		s.startTaskEventBridge(ctx, e)
		s.busNotifyMu.Lock()
		same := s.taskBridge == first
		s.busNotifyMu.Unlock()
		if first == nil || !same {
			t.Fatal("expected one active bridge")
		}
		s.stopTaskEventBridge()
		select {
		case <-first.done:
		default:
			t.Fatal("bridge not drained")
		}
	}
}

func TestC3TaskDraftContract(t *testing.T) {
	ctx, s := t.Context(), fixtureStore(t)
	tool, ok := lookupAgentV2Tool("draft_task_v2")
	if !ok {
		t.Fatal("missing task draft")
	}
	for name, raw := range map[string]string{
		"unknown":  `{"name":"Injected","goalDomain":"news","status":"active"}`,
		"oversize": `{"name":"Large","goalDomain":"news","goalObjective":"` + strings.Repeat("x", 32768) + `"}`,
		"trailing": `{"name":"Two","goalDomain":"news"} {}`,
	} {
		if _, err := tool.preview(ctx, s, "", json.RawMessage(raw)); err == nil {
			t.Errorf("preview accepted %s", name)
		}
		if _, err := tool.execute(ctx, s, "", json.RawMessage(raw)); err == nil {
			t.Errorf("commit accepted %s", name)
		}
	}
	if s.loadedTasksEngine() != nil {
		t.Error("invalid draft opened Tasks")
	}
	draft, err := tool.preview(ctx, s, "", json.RawMessage(`{"name":"  proposal  ","goalDomain":"news","approvalPolicy":"auto"}`))
	if err != nil || draft.Title != "Draft Task: proposal" {
		t.Fatal(draft.Title, err)
	}
	if s.loadedTasksEngine() != nil {
		t.Error("preview opened Tasks")
	}
	out, err := tool.execute(ctx, s, "", json.RawMessage(draft.PayloadJSON))
	if err != nil {
		t.Fatal(err)
	}
	a := out.(map[string]any)["task"].(tasks.Task)
	if a.Name != "proposal" || a.Status != tasks.StatusDraft || a.ApprovalPolicy != tasks.ApprovalManual {
		t.Error("draft identity or authority changed")
	}
}

func TestC3ControlTaintAfterPreview(t *testing.T) {
	ctx, s := t.Context(), fixtureStore(t)
	th, err := s.History.CreateThread(ctx, "trading-analyst", "control", "", "")
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.CreateTask(ctx, tasks.Task{Name: "control", GoalDomain: tasks.GoalTrading, Status: tasks.StatusDraft, ApprovalPolicy: tasks.ApprovalManual})
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := lookupAgentV2Tool("draft_task_control")
	if !ok {
		t.Fatal("missing task control")
	}
	d, err := tool.preview(ctx, s, th.ID, json.RawMessage(`{"taskId":"`+a.ID+`","action":"activate"}`))
	if err != nil {
		t.Fatal(err)
	}
	s.History.MarkThreadTainted(ctx, th.ID, "external read")
	if _, err = tool.execute(ctx, s, th.ID, json.RawMessage(d.PayloadJSON)); err == nil {
		t.Error("activated after thread taint changed")
	}
	if cur, err := e.GetTask(ctx, a.ID); err != nil || cur.Status != tasks.StatusDraft {
		t.Fatal("changed reviewed draft", err)
	}
}

func registeredTaskTool(t *testing.T, name string) agentToolEntry {
	t.Helper()
	tool, ok := lookupAgentV2Tool(name)
	if !ok || tool.execute == nil {
		t.Fatalf("missing tool %s", name)
	}
	return tool
}

func TestC3PreviewPayloadFitsCommit(t *testing.T) {
	s := fixtureStore(t)
	tool := registeredTaskTool(t, "draft_task_v2")
	raw, _ := json.Marshal(map[string]string{"name": "near limit", "goalDomain": "news", "goalObjective": strings.Repeat("a", 32600)})
	d, err := tool.preview(t.Context(), s, "", raw)
	if err == nil {
		var a tasks.DraftInput
		if err := decodeToolArgs(json.RawMessage(d.PayloadJSON), &a); err != nil {
			t.Fatalf("preview yielded uncommittable arguments: %v", err)
		}
	}
}

func TestC3ReportsAndStop(t *testing.T) {
	ctx, s := t.Context(), fixtureStore(t)
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.CreateTask(ctx, tasks.Task{Name: "Report", GoalDomain: tasks.GoalNews, Status: tasks.StatusDraft})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 51; i++ {
		if _, err := e.Store().RecordRun(ctx, tasks.TaskRun{ID: "report" + strconv.Itoa(i), TaskID: a.ID, Status: "completed", StartedAt: int64(i), FinishedAt: int64(i)}, 0); err != nil {
			t.Fatal(err)
		}
	}
	runs := registeredTaskTool(t, "tasks_runs")
	for limit, want := range map[int]int{0: 20, 1: 1, 51: 50} {
		args, _ := json.Marshal(map[string]any{"taskId": " " + a.ID + " ", "limit": limit})
		got, err := runs.execute(ctx, s, "", args)
		if err != nil {
			t.Fatal(err)
		}
		r := got.(map[string]any)
		if r["count"] != want || len(r["runs"].([]tasks.TaskRun)) != want || r["taskId"] != a.ID {
			t.Errorf("incorrect scoped result for limit %d", limit)
		}
	}
	list, err := registeredTaskTool(t, "tasks_list").execute(ctx, s, "", json.RawMessage(`{"goal":" news ","status":" draft "}`))
	if err != nil {
		t.Fatal(err)
	}
	rows := list.(map[string]any)["tasks"].([]tasks.Task)
	if len(rows) != 1 || rows[0].ID != a.ID {
		t.Fatal("filtered task mismatch")
	}
	stop := registeredTaskTool(t, "draft_kill_switch")
	for _, raw := range []string{`{}`, `{"engaged":false}`, `{"engaged":true,"extra":1}`} {
		if _, err := stop.preview(ctx, s, "", json.RawMessage(raw)); err == nil {
			t.Error("invalid stop preview")
		}
		if _, err := stop.execute(ctx, s, "", json.RawMessage(raw)); err == nil {
			t.Error("invalid stop commit")
		}
	}
	d, err := stop.preview(ctx, s, "", json.RawMessage(`{"engaged":true,"reason":"  hold  "}`))
	if err != nil || s.isGlobalKillActive(ctx) {
		t.Fatal("stop preview changed state", err)
	}
	if _, err := stop.execute(ctx, s, "", json.RawMessage(d.PayloadJSON)); err != nil || !s.isGlobalKillActive(ctx) {
		t.Fatal("approved stop not applied", err)
	}
}

func TestTaskConfirmationPreference(t *testing.T) {
	s := fixtureStore(t)
	server, token, csrf := startV2HTTPTestServer(t, s)
	call := func(method, body string, want int, contains string) {
		t.Helper()
		r := stage4Req(server.Config.Handler, method, server.URL, "/api/v1/tasks/confirmation", body, token, server.URL, csrf)
		if r.Code != want || !strings.Contains(r.Body.String(), contains) {
			t.Errorf("want %d %s, got %d %s", want, contains, r.Code, r.Body.String())
		}
	}
	call("GET", "", 200, `"mode":"standard"`)
	call("PUT", `{"mode":"invalid"}`, 400, "")
	call("PUT", `{"mode":"strict"}`, 200, `"mode":"strict"`)
	call("PUT", `{"mode":"standard"}`, 403, "")
	call("GET", "", 200, `"mode":"strict"`)
}

func TestTaskStandardAndStrictOwnerFlow(t *testing.T) {
	s := fixtureStore(t)
	claimFixture(t, s)
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	server, token, csrf := startV2HTTPTestServer(t, s)
	h := server.Config.Handler
	step := func(id, policy string) string {
		body, _ := json.Marshal(map[string]string{"password": testPassword, "action": "task-activate", "walletId": id, "bindingDigest": policy})
		resp := stage4Req(h, "POST", server.URL, "/api/v1/auth/step-up", string(body), token, server.URL, csrf)
		var out struct {
			StepUpToken string `json:"stepUpToken"`
		}
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &out) != nil || out.StepUpToken == "" {
			t.Fatalf("no owner step-up %d", resp.Code)
		}
		return out.StepUpToken
	}
	draft := tasks.Task{Name: "Bot", GoalDomain: tasks.GoalTrading, ExecMode: tasks.ExecStandalone, Status: tasks.StatusDraft, ApprovalPolicy: tasks.ApprovalAuto, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 3600}}
	call := func(job tasks.Task, query, proof string, code int, want string) {
		t.Helper()
		wrap := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("If-Match", strconv.Quote(job.PolicyHash))
			h.ServeHTTP(w, r)
		})
		r := stage4ReqWithStepUp(wrap, "POST", server.URL, "/api/v1/tasks/"+job.ID+"/activate?"+query, "{}", token, server.URL, csrf, proof)
		if r.Code != code || !strings.Contains(r.Body.String(), want) {
			t.Fatalf("want %d %s, got %d %s", code, want, r.Code, r.Body.String())
		}
	}
	create := func() tasks.Task {
		v, e := eng.CreateTask(ctx, draft)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	call(create(), "quick=1", "", 200, `"status":"active"`)
	if err = eng.SetConfirmation(ctx, "strict"); err != nil {
		t.Fatal(err)
	}
	call(create(), "quick=1", "", 200, `"strict":true`)
	r := stage4ReqWithStepUp(h, "PUT", server.URL, "/api/v1/tasks/confirmation", `{"mode":"standard"}`, token, server.URL, csrf, step("confirmation-standard", ""))
	if r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	draft.ExecutionBinding = tasks.ExecutionBinding{AccountID: "venue:test", Venue: "hyperliquid", Symbol: "ETH"}
	draft.Constraints = tasks.TaskConstraints{MaxRuns: 2, MaxSpendUSD: 10, ExpiresAt: s.now().Add(time.Hour).Unix()}
	bot := create()
	call(bot, "quick=1", "", 200, `"review":true`)
	call(bot, "preapprove=1", "", 403, "step_up_required")
	call(bot, "preapprove=1", step(bot.ID, bot.PolicyHash), 200, `"approved":true`)
	revoked := stage4Req(h, "DELETE", server.URL, "/api/v1/tasks/"+bot.ID+"/preapproval", "{}", token, server.URL, csrf)
	if revoked.Code != 200 {
		t.Fatal(revoked.Body.String())
	}
	call(bot, "quick=1", "", 200, `"review":true`)
	call(bot, "preapprove=1", step(bot.ID, bot.PolicyHash), 200, `"approved":true`)
	call(bot, "quick=1", "", 200, `"status":"active"`)
}
