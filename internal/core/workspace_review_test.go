package core

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestStep6AgentDraft(t *testing.T) {
	s := fixtureStore(t)
	v, err := executeDraftTaskV2(t.Context(), s, "", json.RawMessage(`{"name":"Advice","goalDomain":"trading","goalObjective":"check","scheduleKind":"interval","intervalSec":300,"execMode":"standalone","approvalPolicy":"auto","accountId":"venue:other","venue":"lighter"}`))
	if err != nil {
		t.Fatal(err)
	}
	a := v.(map[string]any)["task"].(tasks.Task)
	if a.Status != tasks.StatusDraft || a.HasLiveWalletBinding() || a.ApprovalPolicy != tasks.ApprovalManual {
		t.Error("agent draft supplied live authority")
	}
}
func TestStep6HubReview(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	s.providerFixture = true
	if _, err := s.deployment.Install(ctx, hub.InstallRequest{ID: "hub-hl-breakout-flow"}); err != nil {
		t.Fatal(err)
	}
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	list, err := e.Store().ListTasks(ctx, tasks.TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		if a.TemplateID == "hub-hl-breakout-flow" {
			if _, err = e.RunTaskNow(ctx, a.ID, tasks.RunInput{TriggerSource: "manual"}); err == nil {
				t.Error("import ran without review")
			}
			if _, err = e.Activate(ctx, a.ID); err == nil {
				t.Error("import activated without review")
			}
			return
		}
	}
	t.Fatal("missing imported task")
}

func TestStep6HubReplayPaper(t *testing.T) {
	ctx := t.Context()
	dir := fixtureDir(t)
	srv, err := StartAgentFixture(ctx, dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(ctx)
	s := srv.Store
	token := claimFixture(t, s)
	h := srv.HTTP.Handler.(*HTTPHandler)
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.CreateTask(ctx, tasks.Task{Name: "Review BTC", GoalDomain: tasks.GoalTrading, GoalObjective: "BTC simulation", ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300}, ExecMode: tasks.ExecStandalone, ExecutionBinding: tasks.ExecutionBinding{Venue: "hyperliquid", Symbol: "BTC", NotificationChannels: []string{"telegram"}}, WorkflowGraph: &tasks.WorkflowGraph{Nodes: []tasks.WorkflowNode{
		{ID: "t", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Clock"},
		{ID: "d", Kind: tasks.NodeKindData, Subtype: "market_candle", Label: "BTC"},
		{ID: "a", Kind: tasks.NodeKindAction, Subtype: "trade_order", Label: "Buy", Config: map[string]any{"side": "buy", "notionalUsd": 100.0}},
	}, Edges: []tasks.WorkflowEdge{{ID: "1", Source: "t", Target: "d", Condition: tasks.EdgeAlways}, {ID: "2", Source: "d", Target: "a", Condition: tasks.EdgeOnSuccess}}}})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := s.deployment.ExportTask(ctx, task.ID, "Test", "Paper only", "1.0.0", 0, 0, nil, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.deployment.Install(ctx, hub.InstallRequest{ID: pkg.ID}); err != nil {
		t.Fatal(err)
	}
	list, _ := eng.Store().ListTasks(ctx, tasks.TaskFilter{})
	var draft tasks.Task
	for _, a := range list {
		if a.TemplateID == pkg.ID {
			draft = a
		}
	}
	if draft.ID == "" {
		t.Fatal("no draft")
	}
	if len(draft.ExecutionBinding.NotificationChannels) > 0 {
		t.Error("inherited author's delivery grant")
	}
	path := "/api/v1/tasks/" + draft.ID
	post := func(action, body string, want bool) string {
		r := stage4Req(h, "POST", srv.URL, path+action, body, token, srv.URL, csrfToken(token))
		if (r.Code == 200) != want {
			t.Fatalf("%s status %d %s", action, r.Code, r.Body.String())
		}
		return r.Body.String()
	}
	review := func() string {
		b := post("/replay", `{"policyHash":"`+draft.PolicyHash+`"}`, true)
		var v struct {
			ReviewID string
			Bars     int
			Mode     string
			Summary  string
		}
		if json.Unmarshal([]byte(b), &v) != nil || v.Mode != "replay" || v.Bars < 1 || v.ReviewID == "" || v.Summary == "" {
			t.Fatalf("no replay evidence: %s", b)
		}
		return `{"reviewId":"` + v.ReviewID + `"}`
	}
	post("/replay", `{"policyHash":"stale"}`, false)
	body := review()
	ts, _ := s.tradeService()
	snap, _ := ts.GetSnapshot(ctx)
	if len(snap.Plans) != 0 {
		t.Fatal("replay placed an order")
	}
	draft.WorkflowGraph.Nodes[2].Config["notionalUsd"] = 90.0
	draft, err = eng.Store().UpdateTask(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	post("/paper", body, false)
	body = review()
	post("/paper", body, true)
	post("/paper", body, false)
	snap, _ = ts.GetSnapshot(ctx)
	if len(snap.Plans) != 1 || !snap.Plans[0].Simulated || snap.Plans[0].BotID != draft.ID {
		t.Fatalf("expected a single Paper order, got %d plans", len(snap.Plans))
	}
	runs, err := eng.Store().ListRuns(ctx, draft.ID, 10)
	if err != nil || len(runs) != 1 || runs[0].ParentRunID == "" || runs[0].Status != "completed" {
		t.Fatal("missing committed Paper run", runs, err)
	}
	// A delayed callback must not turn a completed run into a second submission.
	_, _, _, err = s.workflows().RouteOrder(ctx, draft, runs[0].ID, "a", trade.OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Interval: "15m", Strategy: trade.StrategyMarket, Side: trade.SideBuy, Quantity: 0.001})
	if err == nil {
		t.Error("completed Paper run still routed an order")
	}
	if snap, err = ts.GetSnapshot(ctx); err != nil || len(snap.Plans) != 1 {
		t.Errorf("duplicate Paper effect: %d plans, %v", len(snap.Plans), err)
	}

	if len(snap.PaperPositions) != 1 || len(snap.PaperFills) != 1 {
		t.Fatalf("Paper entry: %d positions and %d fills", len(snap.PaperPositions), len(snap.PaperFills))
	}
	position := snap.PaperPositions[0].ID
	closePath := "/api/v1/trade/paper/positions/" + position + "/close"
	closePosition := func() int {
		return stage4Req(h, "POST", srv.URL, closePath, `{"quantity":0}`, token, srv.URL, csrfToken(token)).Code
	}
	if code := closePosition(); code != http.StatusOK {
		t.Fatalf("close: %d", code)
	}
	// Use the same authenticated read models as Overview and Journal.
	read := func(path string, out any) {
		t.Helper()
		r := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/"+path, "", token, srv.URL, "")
		if err := json.Unmarshal(r.Body.Bytes(), out); r.Code != http.StatusOK || err != nil {
			t.Fatalf("%s: status %d, decode %v", path, r.Code, err)
		}
	}
	checkSettlement := func() float64 {
		t.Helper()
		var state trade.Snapshot
		read("trade/state", &state)
		a := state.PaperAccount
		if a == nil || len(state.PaperFills) != 2 || a.OpenPositionsCount != 0 {
			t.Fatalf("expected a flat Paper account and two fills, got %d fills", len(state.PaperFills))
		}
		var page struct{ Journal []desk.JournalEntry }
		read("desk/journal?source=paper", &page)
		if len(page.Journal) != 1 || page.Journal[0].TicketID != position {
			t.Fatalf("expected one matching Paper journal entry, got %d", len(page.Journal))
		}
		net := page.Journal[0].PnLUSD
		if math.Abs(a.CashUSD-a.InitialCapitalUSD-net) >= 0.0000005 || a.CashUSD != a.EquityUSD {
			t.Fatalf("Paper cash change %.6f, journal %.6f, equity %.6f", a.CashUSD-a.InitialCapitalUSD, net, a.EquityUSD)
		}
		var statement trade.PaperStatement
		read("trade/paper/statement", &statement)
		if statement.Calculated != a.CashUSD || statement.Closing != a.CashUSD || len(statement.Issues) != 0 || len(statement.Rows) != 2 || statement.Rows[1].Position != position || statement.Rows[1].Remaining != 0 {
			t.Fatalf("statement mismatch: %+v", statement)
		}
		// The close is a separate P&L record, never a second workflow dispatch.
		engine, err := srv.Store.tasksEngine()
		if err != nil {
			t.Fatal(err)
		}
		history, err := engine.Store().ListRuns(ctx, draft.ID, 10)
		if err != nil || len(history) != 2 {
			t.Fatalf("expected a run and settlement, got %d rows: %v", len(history), err)
		}
		var approved, settled bool
		for _, run := range history {
			if run.Status != "completed" {
				t.Fatalf("unexpected status %s", run.Status)
			}
			switch run.TriggerSource {
			case "paper_review":
				approved = run.ID == runs[0].ID && run.ParentRunID == runs[0].ParentRunID
			case "pnl_settlement":
				settled = run.ID == "pnl_paper_"+position && run.PnLMicroUSD == int64(math.Round(net*1e6))
			}
		}
		if !approved || !settled {
			t.Fatalf("matching approved run=%t, matching settlement=%t", approved, settled)
		}
		return a.CashUSD
	}
	cash := checkSettlement()
	if err = srv.Close(ctx); err != nil {
		t.Fatal(err)
	}
	srv, err = StartAgentFixture(ctx, dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(ctx)
	h = srv.HTTP.Handler.(*HTTPHandler)
	token, err = srv.Store.Login(ctx, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	post("/paper", body, false)
	if code := closePosition(); code >= 500 {
		t.Fatalf("retry close: %d", code)
	}
	if checkSettlement() != cash {
		t.Fatal("retry changed settled cash")
	}
}

func TestStep6NewsScope(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.CreateTask(ctx, tasks.Task{Name: "Bound", GoalDomain: tasks.GoalTrading, Status: tasks.StatusDraft, Constraints: tasks.TaskConstraints{MaxSpendUSD: 50, MaxRuns: 1}, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300}, ExecMode: tasks.ExecStandalone, ApprovalPolicy: tasks.ApprovalManual, ExecutionBinding: tasks.ExecutionBinding{AccountID: "venue:a", Venue: "hyperliquid", Symbol: "SOL"}})
	if err != nil {
		t.Fatal(err)
	}
	a = activateFinancialFixture(t, e, a.ID)
	_, _, _, err = s.workflows().NewsRiskAction(ctx, tasks.WorkflowNode{}, map[string]any{"riskMode": "pause_bots", "symbol": "SOL"}, tasks.Task{}, tasks.RunInput{}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"tighten_stops", "flatten_symbol"} {
		_, reject, _, err := s.workflows().NewsRiskAction(ctx, tasks.WorkflowNode{}, map[string]any{"riskMode": mode}, a, tasks.RunInput{}, map[string]any{})
		if err != nil || reject != tasks.RejectRuleAudit {
			t.Errorf("%s allowed live action from Paper snapshot", mode)
		}
	}
	got, err := e.Store().GetTask(ctx, a.ID)
	if err != nil || got.Status != tasks.StatusActive {
		t.Error("paper rule affected bound bot", err, got.Status)
	}
}

func TestStep6PinnedStrategy(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	s.providerFixture = true
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.CreateTask(ctx, tasks.Task{Name: "Bound strategy", GoalDomain: tasks.GoalTrading, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300}, ExecMode: tasks.ExecStandalone, ApprovalPolicy: tasks.ApprovalManual, ExecutionBinding: tasks.ExecutionBinding{Venue: "hyperliquid", Symbol: "SOL"}})
	if err != nil {
		t.Fatal(err)
	}
	a.Constraints.MaxSpendUSD = 50
	a, err = e.Store().UpdateTask(ctx, a)
	if err != nil || a.ActiveRevision < 2 {
		t.Fatal(err, a.ActiveRevision)
	}
	if _, err = e.Activate(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err = e.Store().RecordRun(ctx, tasks.TaskRun{TaskID: a.ID, Status: "completed", OutcomeKind: "loss", PnLMicroUSD: -100}, 0); err != nil {
			t.Fatal(err)
		}
	}
	v, err := s.workflows().Reflect(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.RolledBack || v.Task.ActiveRevision != a.ActiveRevision || v.Task.Status != tasks.StatusPaused {
		t.Error("strategy must pause for review on degradation", v.RolledBack, v.Task.ActiveRevision, v.Task.Status)
	}
}
func TestStep6InvalidReviewPrice(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	s.providerFixture = true
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	for _, config := range []map[string]any{{"orderType": "unexpected"}, {"entryPrice": 0.00001}, {"orderType": "limit"}} {
		config["notionalUsd"] = 10.0
		config["side"] = "buy"
		a := tasks.Task{ID: "local", CreatedVia: "hub", GoalDomain: tasks.GoalTrading, Status: tasks.StatusDraft, ExecMode: tasks.ExecStandalone, ApprovalPolicy: tasks.ApprovalManual, ExecutionBinding: tasks.ExecutionBinding{Venue: "hyperliquid", Symbol: "SOL"}, WorkflowGraph: &tasks.WorkflowGraph{Nodes: []tasks.WorkflowNode{{ID: "a", Kind: tasks.NodeKindAction, Subtype: "trade_order", Config: config}}}}
		if _, err = s.workflows().ReviewHubTask(ctx, e, a, true, tasks.ComputeTaskPolicyHash(a), ""); err == nil || err.Error() != "review a market order at the current price or specify a positive limit price" {
			t.Errorf("invalid pricing was not rejected before evaluation: %v", err)
		}
	}
}

func TestStep6PrivateRoute(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	remote := addNativeAccount(t, s, "openai", false)
	calls := 0
	s.agentV2TransportOverride = aiTestTransport(func(*http.Request) (*http.Response, error) { calls++; return nil, errors.New("unexpected disclosure") })
	if _, err := providers.Resolve(ctx, s.AI, "", strings.Repeat("A", 43), "", "", ""); err == nil {
		t.Error("missing thread route fell back")
	}
	if v, err := providers.Resolve(ctx, s.AI, "", "", "", "", ""); err == nil && v.Provider != "local" {
		t.Error("unbound conversation used remote")
	}
	if v, err := providers.Resolve(ctx, s.AI, remote.Ref, "", "", "", ""); err != nil || v.Ref != remote.Ref {
		t.Fatal("explicit choice", err)
	}
	if _, err := s.Quotas.UpsertServiceQuota(ctx, ServiceQuotaRule{ServiceID: "anthropic", Category: "ai_provider", Label: "Anthropic", Paused: true, FailClosed: true, FailoverService: "openai"}); err != nil {
		t.Fatal(err)
	}
	_, err := providers.Stream(ctx, s.AI, providers.Route{Provider: "anthropic", Model: "private"}, agents.Prompt{}, agents.Callbacks{})
	if calls != 0 || err == nil || !strings.Contains(err.Error(), "quota") {
		t.Errorf("quota transferred private prompt, calls=%d, err=%v", calls, err)
	}
}

func TestStep6RunNoticeAuthority(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	auto, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	auto.SetNotifyHook(func(context.Context, automation.Notification) string { calls++; return "sent" })
	for _, id := range []string{"inbox", "uncommitted", "tainted", "recovery", "imported"} {
		a := tasks.Task{ID: "task", Name: "Draft", ExecutionBinding: tasks.ExecutionBinding{NotificationChannels: []string{"telegram"}}}
		r := tasks.TaskRun{TaskID: a.ID, ID: id, Status: "failed", Tainted: id == "tainted"}
		if id == "inbox" {
			a.ExecutionBinding.NotificationChannels = []string{"inbox"}
		}
		if id == "imported" {
			a.CreatedVia = "hub"
		}
		ev := tasks.TaskEvent{Task: &a, Run: &r}
		if err = s.workflows().ProjectRunNotice(ctx, ev, id == "recovery"); err != nil {
			t.Fatal(err)
		}
		if calls != 0 {
			t.Errorf("%s sent without a committed authorized run", id)
			calls = 0
		}
	}
	list, err := auto.ListNotifications(ctx, automation.NotificationFilter{Source: automation.SourceTasks})
	if err != nil || list.Total != 5 {
		t.Fatalf("inbox count %d %v", list.Total, err)
	}
}

func TestStep6CommittedRunChannels(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	auto, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	auto.SetNotifyHook(func(context.Context, automation.Notification) string { calls++; return "sent" })
	cases := []string{"inbox", "draft", "telegram", "changed", "tainted", "recovered"}
	for _, id := range cases {
		status := tasks.StatusActive
		if id == "draft" {
			status = tasks.StatusDraft
		}
		channel := "telegram"
		if id == "inbox" {
			channel = id
		}
		a, err := e.CreateTask(ctx, tasks.Task{Name: id, Status: status, GoalDomain: tasks.GoalNews, ScheduleKind: tasks.ScheduleEvent, ScheduleSpec: tasks.ScheduleSpec{EventFilter: "world.*"}, ExecutionBinding: tasks.ExecutionBinding{NotificationChannels: []string{channel}}})
		if err != nil {
			t.Fatal(err)
		}
		r := tasks.TaskRun{ID: id, TaskID: a.ID, Status: "failed", RevisionVersion: a.ActiveRevision, Tainted: id == "tainted", Error: "test"}
		if _, err = e.Store().RecordRun(ctx, r, 0); err != nil {
			t.Fatal(err)
		}
		if id == "changed" {
			a.ExecutionBinding.NotificationChannels = []string{"inbox"}
			if _, err = e.Store().UpdateTask(ctx, a); err != nil {
				t.Fatal(err)
			}
		}
		hint := &tasks.TaskEvent{Event: tasks.RunCompleted, TaskID: a.ID, Task: &a, Run: &r}
		if id == "recovered" {
			hint = nil
		}
		calls = 0
		if id == "telegram" {
			forged := r
			forged.Error = "uncommitted summary"
			s.workflows().Notify(ctx, a, forged)
		}
		if err = e.DeliverNotices(ctx, hint, s.workflows().ProjectRunNotice); err != nil {
			t.Fatal(err)
		}
		s.workflows().Notify(ctx, a, r)
		if calls > 1 || (calls == 1) != (id == "telegram") {
			t.Errorf("%s sent %d times", id, calls)
		}
	}
	list, err := auto.ListNotifications(ctx, automation.NotificationFilter{Source: automation.SourceTasks})
	if err != nil || list.Total != len(cases) {
		t.Fatalf("inbox count %d %v", list.Total, err)
	}
	for _, n := range list.Notifications {
		if n.Body != "test" {
			t.Errorf("unexpected incident content %q", n.Body)
		}
	}
}

func TestStep6RunHintRequiresCommit(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	if _, err := s.tasksEngine(); err != nil {
		t.Fatal(err)
	}
	auto, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	a := tasks.Task{ID: "task", ExecutionBinding: tasks.ExecutionBinding{NotificationChannels: []string{"inbox"}}}
	s.workflows().Notify(ctx, a, tasks.TaskRun{ID: "missing", TaskID: a.ID, Status: "failed"})
	list, err := auto.ListNotifications(ctx, automation.NotificationFilter{Source: automation.SourceTasks})
	if err != nil || list.Total != 0 {
		t.Fatalf("inbox accepted an uncommitted hint: %d %v", list.Total, err)
	}
}

func TestModelSwitchIsolatesThreadRoute(t *testing.T) {
	s := fixtureStore(t)
	remote := addNativeAccount(t, s, "openai", false)
	ctx := t.Context()
	v, err := providers.Resolve(ctx, s.AI, remote.Ref, strings.Repeat("A", 43), "", "old-private-model", "")
	if err != nil || v.Model == "old-private-model" {
		t.Errorf("cross-connection model inherited: %q %v", v.Model, err)
	}
	if _, err = providers.Resolve(ctx, s.AI, remote.Ref, "", "bad model id", "", ""); err == nil {
		t.Error("malformed explicit model silently replaced")
	}
}

func TestMCPApprovalTaintIsAtomic(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	a, err := s.ensureAgentV2(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.DB.ExecContext(ctx, "CREATE TRIGGER reject_taint BEFORE INSERT ON approval_taint BEGIN SELECT RAISE(ABORT,'taint unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	_, _, err = s.History.QueueMCPReview(ctx, "trading-analyst", "draft_swap", json.RawMessage("{}"), agents.Draft{Title: "test", PayloadJSON: "{}"})
	if err == nil || !strings.Contains(err.Error(), "taint unavailable") {
		t.Errorf("expected taint failure, got %v", err)
	}
	if _, err = s.queueTaskReview(ctx, tasks.Task{ID: "review", Tainted: true}, "order", "summary", json.RawMessage("{}")); err == nil || !strings.Contains(err.Error(), "taint unavailable") {
		t.Fatalf("expected workflow write failure, got %v", err)
	}
	for _, table := range []string{"messages", "tool_calls"} {
		var orphans int
		if err = a.DB.QueryRowContext(ctx, "SELECT count(*) FROM "+table+" WHERE status='awaiting_approval'").Scan(&orphans); err != nil || orphans != 0 {
			t.Errorf("orphan %s=%d err=%v", table, orphans, err)
		}
	}
	var n int
	if err = a.DB.QueryRowContext(ctx, "SELECT count(*) FROM approvals WHERE tool_name='draft_swap'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("pending drafts=%d err=%v", n, err)
	}
}

func TestApprovalThreadCreationIsAtomic(t *testing.T) {
	s := fixtureStore(t)
	db, err := s.ensureAgentV2(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"INSERT", "UPDATE"} {
		if _, err := db.DB.ExecContext(t.Context(), "CREATE TRIGGER reject_source_"+op+" BEFORE "+op+" ON threads WHEN NEW.source_kind='mcp' BEGIN SELECT RAISE(ABORT,'fixture rejected binding'); END"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.History.SourceThread(t.Context(), "", "mcp", "mcp-approvals", "MCP Approvals"); err == nil {
		t.Fatal("missing source write error")
	}
	var count int
	if err := db.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM threads WHERE title='MCP Approvals'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("orphan approval threads: %d (%v)", count, err)
	}
}

func TestApprovalThreadConcurrentRecovery(t *testing.T) {
	s := fixtureStore(t)
	ids := make(chan string, 8)
	for range cap(ids) {
		go func() {
			th, err := s.History.SourceThread(t.Context(), "", "task", "task-1", "Review")
			if err != nil {
				t.Error(err)
			}
			ids <- th.ID
		}()
	}
	first := <-ids
	for i := 1; i < cap(ids); i++ {
		if <-ids != first {
			t.Error("duplicate approval threads")
		}
	}
	other, err := s.History.SourceThread(t.Context(), "", "task", "task-2", "Review")
	if err != nil || other.ID == first || other.SourceRef != "task-2" {
		t.Fatal("incorrect approval scope", err)
	}
}

func TestEightAgentReadContracts(t *testing.T) {
	opened := false
	if _, _, err := openToolService[struct{}](func() (*Store, error) { opened = true; return nil, nil }, json.RawMessage(`{"unknown":true}`)); err == nil || opened {
		t.Fatal("service opened before argument validation")
	}
	s := fixtureStore(t)
	status, err := toolWorkspaceStatus(t.Context(), s, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range status.(map[string]any)["profiles"].([]map[string]string) {
		if len(p) != 2 || p["id"] == "" || p["name"] == "" {
			t.Fatal("profile exposed more than its display identity")
		}
	}
	for _, a := range status.(map[string]any)["providers"].([]map[string]any) {
		if len(a) != 7 || a["ref"] == nil || a["model"] == nil {
			t.Fatal("unexpected provider summary")
		}
	}
	list, err := toolListStrategies(t.Context(), s, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	items := list.(map[string]any)["strategies"].([]map[string]any)
	if len(items) == 0 {
		t.Fatal("missing built-in strategies")
	}
	for _, item := range items {
		if len(item) != 4 || item["id"] == nil || item["name"] == nil || item["category"] == nil || item["updatedAt"] == nil {
			t.Fatal("strategy index should only contain display metadata")
		}
	}
}
