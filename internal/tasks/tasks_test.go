package tasks

import (
	"context"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

func TestTasksCRUDLibrariesDAGAndPrivilegeGuards(t *testing.T) {
	ctx := context.Background()
	eng, err := NewEngine(Config{DataDir: t.TempDir(), Now: time.Now})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	defer func() { _ = eng.Close() }()

	libs, err := eng.Store().ListLibraries(ctx)
	if err != nil {
		t.Fatalf("ListLibraries: %v", err)
	}
	if len(libs.Personas) < 7 || len(libs.Skills) < 14 || len(libs.Templates) < 14 {
		t.Fatalf("expected seeded builtins (>=7 personas, >=14 skills, >=14 templates), got %d/%d/%d",
			len(libs.Personas), len(libs.Skills), len(libs.Templates))
	}

	// Instantiate from Mining template
	root, err := eng.InstantiateTemplate(ctx, "tpl-det-band-miner", Task{
		Name:             "Band Miner Root",
		ApprovalPolicy:   ApprovalSemiAuto,
		ExecutionBinding: ExecutionBinding{WalletHandle: "@wallet:miner1"},
		Constraints:      TaskConstraints{MaxSpendUSD: 50, MaxSpendLamports: 100000000},
		CreatedVia:       "ui",
	})
	if err != nil {
		t.Fatalf("InstantiateTemplate: %v", err)
	}
	if root.PolicyHash == "" || len(root.PolicyHash) != 64 {
		t.Fatalf("expected 64-hex policyHash, got %q", root.PolicyHash)
	}

	// External chat/mcp task creation is forced to Draft status.
	chatDraft, err := eng.CreateTask(ctx, Task{
		Name:             "Chat Miner Draft",
		GoalDomain:       GoalMining,
		ScheduleKind:     ScheduleOnce,
		ExecMode:         ExecStandalone,
		ApprovalPolicy:   ApprovalAuto,
		ExecutionBinding: ExecutionBinding{WalletHandle: "@wallet:miner1"},
		Status:           StatusActive,
		CreatedVia:       "chat",
	})
	if err != nil {
		t.Fatalf("CreateTask chat draft: %v", err)
	}
	if chatDraft.Status != StatusDraft {
		t.Fatalf("expected chat-created task to force draft, got %s", chatDraft.Status)
	}

	// Child cannot loosen ApprovalPolicy or switch live wallet handle.
	_, err = eng.CreateTask(ctx, Task{
		Name:             "Escalated Child",
		ParentTaskID:     root.ID,
		GoalDomain:       GoalMining,
		ScheduleKind:     ScheduleOnce,
		ExecMode:         ExecStandalone,
		ApprovalPolicy:   ApprovalAuto, // looser than root ApprovalSemiAuto
		ExecutionBinding: ExecutionBinding{WalletHandle: "@wallet:miner1"},
		Constraints:      TaskConstraints{MaxSpendUSD: 10, MaxSpendLamports: 1000},
	})
	if err == nil {
		t.Fatal("expected child approval escalation to fail")
	}

	_, err = eng.CreateTask(ctx, Task{
		Name:             "Wallet Hopping Child",
		ParentTaskID:     root.ID,
		GoalDomain:       GoalMining,
		ScheduleKind:     ScheduleOnce,
		ExecMode:         ExecStandalone,
		ApprovalPolicy:   ApprovalManual,
		ExecutionBinding: ExecutionBinding{WalletHandle: "@wallet:other"},
		Constraints:      TaskConstraints{MaxSpendUSD: 10, MaxSpendLamports: 1000},
	})
	if err == nil {
		t.Fatal("expected child wallet switching to fail")
	}

	// Build a valid 3-node DAG and verify cycle + depth bounds.
	c1, err := eng.CreateTask(ctx, Task{
		Name:           "Child 1",
		ParentTaskID:   root.ID,
		GoalDomain:     GoalNotifications,
		ScheduleKind:   ScheduleEvent,
		ExecMode:       ExecStandalone,
		ApprovalPolicy: ApprovalManual,
		Constraints:    TaskConstraints{MaxSpendUSD: 5, MaxSpendLamports: 500},
	})
	if err != nil {
		t.Fatalf("create child 1: %v", err)
	}
	if _, err := eng.Store().AddEdge(ctx, TaskEdge{ParentTaskID: root.ID, ChildTaskID: c1.ID, Condition: EdgeOnSuccess}); err != nil {
		t.Fatalf("AddEdge root->c1: %v", err)
	}
	if _, err := eng.Store().AddEdge(ctx, TaskEdge{ParentTaskID: c1.ID, ChildTaskID: root.ID, Condition: EdgeAlways}); err == nil {
		t.Fatal("expected DAG cycle check to reject c1->root")
	}
}

func TestRunReceiptIncludesResultAtCommit(t *testing.T) {
	ctx := context.Background()
	var e *Engine
	var err error
	e, err = NewEngine(Config{
		ReadPaperExposure: flatPaperExposure(time.Now), DataDir: t.TempDir(),
		DomainRunner: func(ctx context.Context, task Task, input RunInput) (RunOutput, error) {
			logs, err := e.Store().ListLogs(ctx, task.ID, 2)
			if err != nil || len(logs) != 0 {
				t.Errorf("observation wrote a separate start before the receipt: %d logs, err=%v", len(logs), err)
			}
			return RunOutput{Status: "completed", DecisionSummary: "observed"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.InstantiateTemplate(ctx, "orderflow-liquidation-sentinel", Task{Status: StatusDraft, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.db.ExecContext(ctx, `CREATE TRIGGER guard_draft_schedule
BEFORE UPDATE OF status, next_run_at, last_hybrid_at, error_count, last_error ON tasks WHEN OLD.status = 'draft'
BEGIN SELECT RAISE(ABORT, 'unexpected draft control or error update'); END`); err != nil {
		t.Fatal(err)
	}
	var syncMode int
	if err := e.store.db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&syncMode); err != nil || syncMode != 2 {
		t.Fatalf("receipt durability: synchronous=%d err=%v", syncMode, err)
	}
	var result TaskLog
	e.store.SetMutationHook(func(string, bool) {
		logs, err := e.store.ListLogs(ctx, task.ID, 2)
		if err != nil {
			t.Error(err)
			return
		}
		if len(logs) == 2 && logs[0].Seq == 1 {
			result = logs[1]
		}
	})
	run, err := e.RunTaskNow(ctx, task.ID, RunInput{TriggerSource: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	if result.ID == 0 || result.RunID != run.ID || result.Stage != "result" || result.Message != "observed" {
		t.Fatalf("missing result when receipt became visible: %+v", result)
	}
}

func TestDraftReceiptDoesNotWakeScheduler(t *testing.T) {
	ctx := context.Background()
	e, err := NewEngine(Config{DataDir: t.TempDir(), ReadPaperExposure: flatPaperExposure(time.Now)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.InstantiateTemplate(ctx, "orderflow-liquidation-sentinel", Task{Status: StatusDraft, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	if e.HasActiveTasks(ctx) || e.activeCacheDirty.Load() {
		t.Fatal("expected a clean idle scheduler")
	}
	seq := e.mutationSeq.Load()
	if _, err = e.RunTaskNow(ctx, task.ID, RunInput{TriggerSource: "manual"}); err != nil {
		t.Fatal(err)
	}
	if e.activeCacheDirty.Load() || e.mutationSeq.Load() != seq {
		t.Fatal("draft receipt invalidated the schedule")
	}
	if err = e.store.DeleteTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if !e.activeCacheDirty.Load() || e.mutationSeq.Load() == seq {
		t.Fatal("deletion must still wake the scheduler")
	}
}

func TestObservationStartBoundaries(t *testing.T) {
	ctx := context.Background()
	var e *Engine
	var err error
	called := false
	e, err = NewEngine(Config{
		ReadPaperExposure: flatPaperExposure(time.Now), DataDir: t.TempDir(),
		DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
			return RunOutput{RequestGovernor: true}, nil
		},
		AIGovernor: func(ctx context.Context, task Task, _ []TaskPersona, _ []TaskSkill, _ RunOutput, input RunInput) (RunOutput, error) {
			called = true
			logs, err := e.Store().ListLogs(ctx, task.ID, 2)
			if err != nil || len(logs) != 1 || logs[0].RunID != input.RunID || logs[0].Seq != 1 {
				t.Errorf("missing durable start before governor: %+v %v", logs, err)
			}
			return RunOutput{Status: "completed"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.InstantiateTemplate(ctx, "orderflow-liquidation-sentinel", Task{Status: StatusDraft})
	if err != nil {
		t.Fatal(err)
	}
	if !task.manualObservation("manual") || task.manualObservation("scheduler") {
		t.Fatal("only a manual observation can coalesce telemetry")
	}
	if _, err := e.RunTaskNow(ctx, task.ID, RunInput{TriggerSource: "manual"}); err != nil || !called {
		t.Fatalf("governor not reached: %v", err)
	}
	logs, err := e.Store().ListLogs(ctx, task.ID, 3)
	if err != nil || len(logs) != 2 || logs[0].Seq != 1 || logs[1].Seq != 2 {
		t.Fatal("expected one start and one result", err)
	}
	for _, kind := range []WorkflowNodeKind{NodeKindAction, NodeKindReflect, NodeKindAIGovernor, "unknown"} {
		other := task
		other.WorkflowGraph = &WorkflowGraph{Nodes: []WorkflowNode{{Kind: kind}}}
		if other.manualObservation("manual") {
			t.Errorf("unexpected batching for %s", kind)
		}
	}
	task.Status = StatusActive
	if task.manualObservation("manual") {
		t.Fatal("active run requires a durable start")
	}
}

func TestObservationLogRetention(t *testing.T) {
	ctx := context.Background()
	e, err := NewEngine(Config{ReadPaperExposure: flatPaperExposure(time.Now), DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	newDraft := func() Task {
		task, err := e.InstantiateTemplate(ctx, "orderflow-liquidation-sentinel", Task{Status: StatusDraft, ExecMode: ExecStandalone})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	a, b := newDraft(), newDraft()
	if _, err = e.store.AppendLog(ctx, TaskLog{TaskID: b.ID, Message: "other"}); err != nil {
		t.Fatal(err)
	}
	_, err = e.store.db.ExecContext(ctx, `WITH RECURSIVE l(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM l WHERE n<?)
	INSERT INTO task_logs(task_id,ts,level,stage,message) SELECT ?,n,'info','check',n FROM l`, maxLogsPerTask, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.RunTaskNow(ctx, a.ID, RunInput{}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = e.store.db.QueryRowContext(ctx, "SELECT count(*) FROM task_logs").Scan(&count); err != nil || count != maxLogsPerTask+1 {
		t.Fatalf("total %d: %v", count, err)
	}
	logs, err := e.store.ListLogs(ctx, a.ID, maxLogsPerTask)
	if err != nil || len(logs) != maxLogsPerTask || logs[0].Message != "3" || logs[len(logs)-1].Seq != 2 {
		t.Fatal("wrong history after batch", err)
	}
	if _, err = e.store.AppendLog(ctx, TaskLog{TaskID: a.ID, Message: "single"}); err != nil {
		t.Fatal(err)
	}
	logs, err = e.store.ListLogs(ctx, a.ID, maxLogsPerTask)
	if err != nil || len(logs) != maxLogsPerTask || logs[0].Message != "4" || logs[len(logs)-1].Message != "single" {
		t.Fatal("wrong history after single write", err)
	}
}

func TestTasksStandaloneHybridKillAndWorkflow(t *testing.T) {
	ctx := context.Background()
	var aiCalls atomic.Int64
	var domainCalls atomic.Int64

	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
		Now:     time.Now,
		DomainRunner: func(ctx context.Context, task Task, input RunInput) (RunOutput, error) {
			domainCalls.Add(1)
			return RunOutput{
				Status:          "completed",
				SignalEmitted:   true,
				ThresholdHit:    true,
				ActionTaken:     "checked",
				DecisionSummary: "domain ok for " + task.Name,
			}, nil
		},
		AIGovernor: func(ctx context.Context, task Task, personas []TaskPersona, skills []TaskSkill, domainOutput RunOutput, input RunInput) (RunOutput, error) {
			aiCalls.Add(1)
			return RunOutput{
				Status:          "completed",
				ActionTaken:     "pause_reversal",
				DecisionSummary: "trend reversed",
				RecommendPause:  true,
				PauseReason:     "BTC trend reversed",
				TokensIn:        120,
				TokensOut:       45,
				CostMicroUSD:    500,
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer func() { _ = eng.Close() }()

	// Standalone task must execute DomainRunner ONLY and never call AIGovernor.
	standaloneTask, err := eng.InstantiateTemplate(ctx, "tpl-auto-claim", Task{Status: StatusActive})
	if err != nil {
		t.Fatalf("InstantiateTemplate standalone: %v", err)
	}
	if _, err := eng.RunTaskNow(ctx, standaloneTask.ID, RunInput{TriggerSource: "test"}); err != nil {
		t.Fatalf("RunTaskNow standalone: %v", err)
	}
	if domainCalls.Load() != 1 || aiCalls.Load() != 0 {
		t.Fatalf("expected domainCalls=1 aiCalls=0, got %d/%d", domainCalls.Load(), aiCalls.Load())
	}

	// Hybrid task with StopOnReversal pauses automatically when AIGovernor recommends pause.
	hybridTask, err := eng.InstantiateTemplate(ctx, "tpl-ai-trend-miner", Task{Status: StatusActive})
	if err != nil {
		t.Fatalf("InstantiateTemplate hybrid: %v", err)
	}
	if _, err := eng.RunTaskNow(ctx, hybridTask.ID, RunInput{TriggerSource: "test"}); err != nil {
		t.Fatalf("RunTaskNow hybrid: %v", err)
	}
	if aiCalls.Load() != 1 {
		t.Fatalf("expected aiCalls=1, got %d", aiCalls.Load())
	}
	reloaded, err := eng.Store().GetTask(ctx, hybridTask.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if reloaded.Status != StatusPaused {
		t.Fatalf("expected hybrid task paused on trend reversal, got %s", reloaded.Status)
	}

	// Swarm creation + DAG chaining + KillAll.
	workflow, err := eng.CreateWorkflow(ctx, WorkflowRequest{
		Name:          "Research Swarm",
		GoalDomain:    GoalResearch,
		GoalObjective: "Analyze SOL catalyst",
		ScheduleKind:  ScheduleOnce,
		Children: []WorkflowChildSpec{
			{Name: "News Scout", PersonaID: "news_sentinel", ExecMode: ExecAI},
			{Name: "Skeptic Review", PersonaID: "skeptic", ExecMode: ExecAI, DependsOn: []int{0}},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}
	if len(workflow.Children) != 2 || len(workflow.Edges) != 2 {
		t.Fatalf("expected 2 children & 2 edges, got %d/%d", len(workflow.Children), len(workflow.Edges))
	}

	if _, err := eng.Activate(ctx, workflow.RootTask.ID); err != nil {
		t.Fatalf("Activate workflow root: %v", err)
	}
	killed, err := eng.KillAll(ctx, "test emergency stop", "owner")
	if err != nil {
		t.Fatalf("KillAll: %v", err)
	}
	if len(killed) == 0 {
		t.Fatal("expected at least 1 active/paused task killed")
	}
	if _, err := eng.Activate(ctx, workflow.RootTask.ID); err == nil {
		t.Fatal("expected Activate to fail while kill switch active")
	}
}

func TestEmitEventSubSecondPushCooldownAndKillSwitch(t *testing.T) {
	ctx := context.Background()
	var triggered atomic.Int64
	doneCh := make(chan string, 8)
	eng, err := NewEngine(Config{
		ReadPaperExposure: flatPaperExposure(time.Now), DataDir: t.TempDir(),
		Now: time.Now,
		DomainRunner: func(_ context.Context, tk Task, in RunInput) (RunOutput, error) {
			triggered.Add(1)
			select {
			case doneCh <- tk.ID + ":" + in.TriggerSource:
			default:
			}
			return RunOutput{Status: "completed", ActionTaken: "push_eval", DecisionSummary: "ok"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer func() { _ = eng.Close() }()

	eventTask, err := eng.CreateTask(ctx, Task{
		Name:           "Round Opened Listener",
		GoalDomain:     GoalMining,
		GoalObjective:  "React immediately to WEN mining round transitions",
		ScheduleKind:   ScheduleEvent,
		ScheduleSpec:   ScheduleSpec{EventFilter: "mining.round.opened"},
		ExecMode:       ExecStandalone,
		ApprovalPolicy: ApprovalSemiAuto,
		Constraints:    TaskConstraints{CooldownSec: 30},
		Status:         StatusActive,
	})
	if err != nil {
		t.Fatalf("CreateTask event: %v", err)
	}

	contTask, err := eng.CreateTask(ctx, Task{
		Name:           "Continuous Multi-Topic Listener",
		GoalDomain:     GoalTrading,
		GoalObjective:  "React to market ticks and live fills",
		ScheduleKind:   ScheduleContinuous,
		ScheduleSpec:   ScheduleSpec{IntervalSec: 15, EventFilter: "market.tick,trade.fill"},
		ExecMode:       ExecStandalone,
		ApprovalPolicy: ApprovalSemiAuto,
		Constraints:    TaskConstraints{CooldownSec: 15},
		Status:         StatusActive,
	})
	if err != nil {
		t.Fatalf("CreateTask continuous: %v", err)
	}

	// Sub-second dispatch for ScheduleEvent
	if n := eng.EmitEvent(ctx, "mining.round.opened", `{"roundSlot":37}`); n != 1 {
		t.Fatalf("expected 1 dispatched task for mining.round.opened, got %d", n)
	}
	select {
	case msg := <-doneCh:
		if msg != eventTask.ID+":event:mining.round.opened" {
			t.Fatalf("unexpected trigger message %q", msg)
		}
	case <-time.After(250 * time.Millisecond):
		t.Fatal("expected event-triggered run within 250ms")
	}

	// Cooldown deduplication prevents duplicate bursts within CooldownSec
	if n := eng.EmitEvent(ctx, "mining.round.opened", `{"roundSlot":37}`); n != 0 {
		t.Fatalf("expected 0 dispatched during cooldown, got %d", n)
	}

	// Sub-second dispatch for ScheduleContinuous with EventFilter
	if n, err := eng.AcceptFill(ctx, verifiedReceipt("fixture", time.Now().UnixMilli())); err != nil || n != 1 {
		t.Fatalf("expected 1 dispatched continuous task for trade.fill, got %d", n)
	}
	select {
	case msg := <-doneCh:
		if msg != contTask.ID+":event:trade.fill" {
			t.Fatalf("unexpected continuous trigger message %q", msg)
		}
	case <-time.After(250 * time.Millisecond):
		t.Fatal("expected continuous-filtered run within 250ms")
	}

	// KillAll blocks further push dispatches until ClearKill
	if _, err := eng.KillAll(ctx, "stop push", "owner"); err != nil {
		t.Fatalf("KillAll: %v", err)
	}
	if n := eng.Observe(ctx, Observation{Topic: "market.tick", Source: "market:fixture", Timestamp: 100, Payload: []byte("{}")}); n != 0 {
		t.Fatalf("expected 0 dispatches while killed, got %d", n)
	}
	if err := eng.ClearKill(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestTasksSQLiteFileURIAndSpecialCharDataDir(t *testing.T) {
	cases := []struct {
		slashPath string
		rawQuery  string
		want      string
	}{
		{
			slashPath: "/var/lib/fased/data #1/tasks?x=y/tasks.sqlite",
			rawQuery:  "_pragma=journal_mode(WAL)",
			want:      "file:///var/lib/fased/data%20%231/tasks%3Fx=y/tasks.sqlite?_pragma=journal_mode(WAL)",
		},
		{
			slashPath: "C:/Users/Test #1/100%/tasks.sqlite",
			rawQuery:  "_pragma=busy_timeout(5000)",
			want:      "file:///C:/Users/Test%20%231/100%25/tasks.sqlite?_pragma=busy_timeout(5000)",
		},
	}
	for _, tc := range cases {
		if got := sqliteutil.FileURI(tc.slashPath, tc.rawQuery); got != tc.want {
			t.Fatalf("sqliteutil.FileURI(%q, %q) = %q, want %q", tc.slashPath, tc.rawQuery, got, tc.want)
		}
	}

	specialDir := filepath.Join(t.TempDir(), "tasks#1 50%")
	st, err := NewStore(specialDir, time.Now)
	if err != nil {
		t.Fatalf("NewStore with special characters failed: %v", err)
	}
	defer func() { _ = st.Close() }()
}

func TestTasksIdleTickAndEmitEventSkipKillProbeAndReactivateOnStoreMutation(t *testing.T) {
	ctx := context.Background()
	var killCalls atomic.Int32
	var runs atomic.Int32
	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
		Now:     time.Now,
		IsKillActive: func(context.Context) bool {
			killCalls.Add(1)
			return false
		},
		DomainRunner: func(_ context.Context, _ Task, _ RunInput) (RunOutput, error) {
			runs.Add(1)
			return RunOutput{Status: "completed"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer func() { _ = eng.Close() }()

	eng.Tick(ctx)
	if n := testing.AllocsPerRun(100, func() { eng.Tick(ctx) }); n != 0 {
		t.Errorf("idle tick allocated %.0f objects", n)
	}
	if n := eng.Observe(ctx, Observation{Topic: "market.tick", Source: "market:fixture", Timestamp: 100, Payload: []byte("{}")}); n != 0 {
		t.Fatalf("expected 0 dispatches with 0 tasks, got %d", n)
	}
	if got := killCalls.Load(); got != 0 {
		t.Fatalf("expected 0 IsKillActive calls when 0 active tasks exist, got %d", got)
	}

	// Creating a draft task must not wake Tick/EmitEvent kill probes.
	intervalTask, err := eng.Store().CreateTask(ctx, Task{
		Name:         "Interval Draft",
		GoalDomain:   GoalMonitoring,
		ScheduleKind: ScheduleInterval,
		ScheduleSpec: ScheduleSpec{IntervalSec: 60},
		Status:       StatusDraft,
	})
	if err != nil {
		t.Fatalf("CreateTask draft: %v", err)
	}
	eng.Tick(ctx)
	eng.Observe(ctx, Observation{Topic: "market.tick", Source: "market:fixture", Timestamp: 100, Payload: []byte("{}")})
	if got := killCalls.Load(); got != 0 {
		t.Fatalf("expected 0 IsKillActive calls for draft task, got %d", got)
	}

	// Activating an interval task wakes Tick() without activating EmitEvent().
	if _, err := eng.Store().SetTaskStatus(ctx, intervalTask.ID, StatusActive, ""); err != nil {
		t.Fatalf("SetTaskStatus active: %v", err)
	}
	if !eng.HasActiveTasks(ctx) || eng.HasActiveEventTasks(ctx) {
		t.Fatalf("expected HasActiveTasks=true, HasActiveEventTasks=false")
	}
	eng.Observe(ctx, Observation{Topic: "market.tick", Source: "market:fixture", Timestamp: 100, Payload: []byte("{}")})
	if got := killCalls.Load(); got != 0 {
		t.Fatalf("expected EmitEvent to skip kill probe with 0 event tasks, got %d", got)
	}
	eng.Tick(ctx)
	if got := killCalls.Load(); got == 0 {
		t.Fatal("expected Tick to check IsKillActive once interval task became active")
	}

	// Creating an active event task directly via Store wakes HasActiveEventTasks immediately.
	beforeKill := killCalls.Load()
	evtTask, err := eng.Store().CreateTask(ctx, Task{
		Name:         "Market Watcher",
		GoalDomain:   GoalMonitoring,
		ScheduleKind: ScheduleEvent,
		ScheduleSpec: ScheduleSpec{EventFilter: "market.*"},
		Status:       StatusActive,
	})
	if err != nil {
		t.Fatalf("CreateTask event: %v", err)
	}
	if !eng.HasActiveEventTasks(ctx) {
		t.Fatal("expected HasActiveEventTasks=true after direct Store.CreateTask")
	}
	if n := eng.Observe(ctx, Observation{Topic: "market.candle", Source: "market:fixture", Timestamp: 100, Payload: []byte("{}")}); n != 1 {
		t.Fatalf("expected EmitEvent dispatch=1, got %d", n)
	}
	if killCalls.Load() <= beforeKill {
		t.Fatal("expected EmitEvent to check IsKillActive when active event task exists")
	}
	eng.Stop()

	// Deleting both tasks returns idle flags to false.
	if err := eng.Store().DeleteTask(ctx, intervalTask.ID); err != nil {
		t.Fatalf("DeleteTask interval: %v", err)
	}
	if err := eng.Store().DeleteTask(ctx, evtTask.ID); err != nil {
		t.Fatalf("DeleteTask event: %v", err)
	}
	killAfterDelete := killCalls.Load()
	eng.Tick(ctx)
	eng.Observe(ctx, Observation{Topic: "market.tick", Source: "market:fixture", Timestamp: 100, Payload: []byte("{}")})
	if killCalls.Load() != killAfterDelete {
		t.Fatalf("expected 0 IsKillActive calls after deleting tasks, got %d vs %d", killCalls.Load(), killAfterDelete)
	}
}

func TestEngineWakesImmediatelyFromIdleOnActiveTask(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	executed := make(chan string, 1)
	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
		Now:     time.Now,
		DomainRunner: func(_ context.Context, task Task, _ RunInput) (RunOutput, error) {
			select {
			case executed <- task.ID:
			default:
			}
			return RunOutput{Status: "completed"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer func() { _ = eng.Close() }()

	// Start engine with zero active tasks so it enters idle wakeCh wait.
	eng.Start(ctx)
	time.Sleep(30 * time.Millisecond)

	created, err := eng.CreateTask(ctx, Task{
		Name:         "Wake Immediate Due",
		GoalDomain:   GoalMonitoring,
		ScheduleKind: ScheduleOnce,
		ScheduleSpec: ScheduleSpec{RunAt: time.Now().Add(-2 * time.Second).Unix()},
		NextRunAt:    time.Now().Add(-2 * time.Second).Unix(),
		Status:       StatusActive,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	// Must run in well under the 1s active ticker interval, proving wakeCh woke the idle loop.
	select {
	case gotID := <-executed:
		if gotID != created.ID {
			t.Fatalf("executed task %q, want %q", gotID, created.ID)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for idle Engine to wake immediately on active due task")
	}
}

func TestMacroBlackoutRiskGateSkipsTradingTask(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	blackoutActive := true
	now := time.Unix(1900000000, 0)
	clock := func() time.Time { return now }
	var domainCalls int
	eng, err := NewEngine(Config{
		DataDir:           t.TempDir(),
		Now:               clock,
		ReadPaperExposure: flatPaperExposure(clock),
		IsMacroWindow: func(_ context.Context, windowMin int, _ int, _ []string) (bool, string) {
			if blackoutActive && windowMin >= 30 {
				return true, "US CPI at 18:00 UTC"
			}
			return false, ""
		},
		DomainRunner: func(_ context.Context, _ Task, _ RunInput) (RunOutput, error) {
			domainCalls++
			return RunOutput{Status: "completed", ActionTaken: "executed"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer func() { _ = eng.Close() }()

	task, err := eng.CreateTask(ctx, Task{
		Name:         "BTC Macro Gated",
		GoalDomain:   GoalTrading,
		ScheduleKind: ScheduleInterval,
		ScheduleSpec: ScheduleSpec{IntervalSec: 60},
		ExecMode:     ExecStandalone,
		Constraints:  TaskConstraints{MacroBlackoutMin: 30},
		Status:       StatusActive,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	now = time.Unix(task.NextRunAt, 0)
	slot := RunInput{TriggerSource: "scheduler", queuedAt: task.NextRunAt, queuedPolicy: task.PolicyHash}
	if _, err := eng.RunTaskNow(ctx, task.ID, RunInput{TriggerSource: "scheduler"}); err == nil {
		t.Error("scheduler bypassed grant and due slot")
	}
	run, err := eng.RunTaskNow(ctx, task.ID, slot)
	if err != nil {
		t.Fatalf("RunTaskNow during blackout returned err: %v", err)
	}
	if run.Status != "skipped" || run.ActionTaken != "macro_risk_gate" {
		t.Fatalf("expected skipped/macro_risk_gate run, got %+v", run)
	}
	if domainCalls != 0 {
		t.Fatalf("expected DomainRunner skipped during macro blackout, got %d calls", domainCalls)
	}

	blackoutActive = false
	if _, err := eng.RunTaskNow(ctx, task.ID, slot); err == nil {
		t.Error("skipped slot replayed")
	}
	updated, err := eng.Store().GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	now = time.Unix(updated.NextRunAt, 0)
	slot.queuedAt = updated.NextRunAt
	run2, err := eng.RunTaskNow(ctx, task.ID, slot)
	if err != nil || run2.Status != "completed" || domainCalls != 1 {
		t.Fatalf("expected normal execution after blackout cleared, got run=%+v domainCalls=%d err=%v", run2, domainCalls, err)
	}
}

func TestActiveMiningTasksBeyondRecentWindow(t *testing.T) {
	eng, err := NewEngine(Config{DataDir: t.TempDir(), Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	ctx := t.Context()
	store := eng.Store()
	for _, id := range []string{"one", "two"} {
		_, err := eng.InstantiateTemplate(ctx, "tpl-det-band-miner", Task{Name: "Mining " + id, ApprovalPolicy: ApprovalSemiAuto, ExecutionBinding: ExecutionBinding{WalletHandle: "@wallet:" + id}, CreatedVia: "ui"})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE tasks SET status='active', updated_at=1 WHERE goal_domain='mining'"); err != nil {
		t.Fatal(err)
	}
	// Newer drafts fill the dashboard but cannot hide either wallet's work.
	for i := 0; i < 201; i++ {
		if _, err := store.CreateTask(ctx, Task{Name: "Draft", GoalDomain: GoalMining, ScheduleKind: ScheduleOnce, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalSemiAuto, ExecutionBinding: ExecutionBinding{WalletHandle: "@wallet:two"}, Status: StatusDraft, CreatedVia: "ui"}); err != nil {
			t.Fatal(err)
		}
	}
	recent, err := store.ListTasks(ctx, TaskFilter{GoalDomain: GoalMining, Status: StatusActive, Limit: 200})
	if err != nil || len(recent) != 2 {
		t.Fatalf("active mining tasks hidden behind drafts: %d %v", len(recent), err)
	}
	active, err := store.ActiveMiningTasks(ctx)
	if err != nil || len(active) != 2 || active[0].ExecutionBinding.WalletHandle == active[1].ExecutionBinding.WalletHandle {
		t.Fatalf("lost distinct mining tasks: %d %v", len(active), err)
	}
}

func TestMiningAllocationPolicyRoundTrip(t *testing.T) {
	eng, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	s := eng.Store()
	original, err := s.CreateTask(t.Context(), Task{Name: "Pinned", GoalDomain: GoalMining, ScheduleKind: ScheduleOnce, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalSemiAuto, ExecutionBinding: ExecutionBinding{WalletHandle: "@wallet:one", Cluster: "devnet"}, Attachments: TaskAttachments{StrategyID: "custom", MiningMode: "fixed", MiningWeights: []uint16{0, 1000, 6000, 3000, 0}}, Constraints: TaskConstraints{MaxSpendLamports: 100000000}, Status: StatusDraft, CreatedVia: "ui"})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.GetTask(t.Context(), original.ID)
	if err != nil || saved.PolicyHash != ComputeTaskPolicyHash(saved) || len(saved.Attachments.MiningWeights) != 5 || saved.Attachments.MiningWeights[3] != 3000 {
		t.Fatal("allocation not preserved", err)
	}
	saved.Attachments.MiningWeights[1]++
	saved.Attachments.MiningWeights[3]--
	if saved.PolicyHash == ComputeTaskPolicyHash(saved) {
		t.Fatal("allocation not bound to approval")
	}
}

func TestRecoveryTaskOverflowAndClose(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	e, err := NewEngine(Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	sub, off := e.Subscribe()
	defer off()
	tk, err := e.CreateTask(ctx, Task{Name: "history", GoalDomain: GoalTrading, GoalObjective: "observe", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.tick"}, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalSemiAuto, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < cap(sub); i++ {
		e.PublishEvent(TaskEvent{Event: "task.log"})
	}
	run := TaskRun{ID: "kept", TaskID: tk.ID, Status: "failed", StartedAt: time.Now().Unix(), FinishedAt: time.Now().Unix()}
	if _, err = e.Store().RecordRun(ctx, run, 0); err != nil {
		t.Fatal(err)
	}
	e.PublishEvent(TaskEvent{Event: "task.run.completed", TaskID: tk.ID, Run: &run})
	saw := false
	for len(sub) > 0 {
		ev := <-sub
		if ev.Event == "task.run.completed" || ev.Event == "tasks.resync" {
			saw = true
		}
	}
	if !saw {
		t.Error("full queue lost final run without rescan")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	checkClosed := func(ch <-chan TaskEvent) {
		select {
		case _, ok := <-ch:
			if ok {
				t.Error("event after close")
			}
		default:
			t.Error("subscriber left open")
		}
	}
	checkClosed(sub)
	late, stop := e.Subscribe()
	defer stop()
	checkClosed(late)
	again, err := NewEngine(Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	runs, err := again.Store().ListRuns(ctx, tk.ID, 10)
	if err != nil || len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatalf("run recovery %v %v", runs, err)
	}
}

func TestRecoveryRoundIdentity(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	var calls atomic.Int32
	cfg := Config{DataDir: dir, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls.Add(1)
		return RunOutput{Status: "completed"}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := e.CreateTask(ctx, Task{Name: "open observer", GoalDomain: GoalMining, GoalObjective: "observe", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "mining.round.opened"}, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalSemiAuto, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	const raw = `{"event":"round.opened","cluster":"devnet","roundSlot":91}`
	if e.EmitEvent(ctx, "mining.round.opened", raw) != 1 {
		t.Fatal("missing initial opening")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		runs, _ := e.Store().ListRuns(ctx, tk.ID, 2)
		if len(runs) == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal("missing action")
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if e.EmitEvent(ctx, "mining.round.opened", raw) != 0 {
		t.Error("replayed opening dispatched after restart")
	}
	if e.EmitEvent(ctx, "mining.round.opened", `{"event":"round.updated","cluster":"devnet","roundSlot":92}`) != 0 {
		t.Error("generic update accepted as opening")
	}
}

func TestRecoveryInboxTransactionAndPages(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	e, err := NewEngine(Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	tk, err := e.CreateTask(ctx, Task{Name: "observer", GoalDomain: GoalTrading, GoalObjective: "observe", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.tick"}, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalSemiAuto, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	s := e.Store()
	if _, err = s.db.Exec("CREATE TRIGGER reject_notice BEFORE INSERT ON task_signal_dedupe BEGIN SELECT RAISE(ABORT,'reject inbox'); END"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	run := TaskRun{ID: "atomic", TaskID: tk.ID, Status: "failed", StartedAt: now, FinishedAt: now, RevisionVersion: 2, Error: "failure"}
	if _, err = s.RecordRun(ctx, run, 0); err == nil {
		t.Fatal("failed inbox insert allowed partial run")
	}
	current, err := s.GetTask(ctx, tk.ID)
	if err != nil || current.RunCount != 0 {
		t.Fatal("task counters escaped rollback")
	}
	if _, err = s.db.Exec("DROP TRIGGER reject_notice"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 67; i++ {
		run.ID = "atomic" + strconv.Itoa(i)
		if _, err = s.RecordRun(ctx, run, 0); err != nil {
			t.Fatal(err)
		}
	}
	if pruned, err := s.PruneRetention(ctx, 1, 0); err != nil || pruned != 0 {
		t.Fatalf("pruned a pending notice: %d %v", pruned, err)
	}
	// A delivery failure must leave the whole unread page for the next attachment.
	if err = e.DeliverNotices(ctx, nil, func(_ context.Context, ev TaskEvent, recovery bool) error {
		if !recovery || ev.Event != RunCompleted {
			t.Fatal("not a recovered completion")
		}
		return context.Canceled
	}); err != context.Canceled {
		t.Fatal("failed projection acknowledged", err)
	}
	seen := map[string]bool{}
	for _, want := range []int{64, 3, 0} {
		page, err := s.pendingNotices(ctx, "", "")
		if err != nil || len(page) != want {
			t.Fatalf("pending page %d want %d %v", len(page), want, err)
		}
		for _, ev := range page {
			if seen[ev.Run.ID] || ev.Run.Error != run.Error || ev.Run.RevisionVersion != 2 || ev.Task.ID != tk.ID {
				t.Fatal("lost or duplicated decision")
			}
			seen[ev.Run.ID] = true
			if err = s.acknowledgeNotice(ctx, ev.TaskID, ev.Run.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if pruned, err := s.PruneRetention(ctx, 1, 0); err != nil || pruned != 66 {
		t.Fatalf("acknowledged history was not pruned: %d %v", pruned, err)
	}
	if len(seen) != 67 {
		t.Fatal("missing run")
	}
}

func TestRecoverySourceAliases(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	var calls atomic.Int32
	cfg := Config{ReadPaperExposure: flatPaperExposure(time.Now), DataDir: dir, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls.Add(1)
		return RunOutput{Status: "completed"}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := e.CreateTask(ctx, Task{Name: "source", GoalDomain: GoalTrading, GoalObjective: "observe", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.trade,market.tick"}, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalSemiAuto, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	if e.Observe(ctx, Observation{Topic: "market.tick", Payload: []byte("{}"), Source: "market:a", Timestamp: 100}) != 1 {
		t.Fatal("fresh event refused")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		runs, _ := e.Store().ListRuns(ctx, tk.ID, 2)
		if len(runs) == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal("missing action")
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if e.Observe(ctx, Observation{Topic: "market.trade", Payload: []byte("{}"), Source: "market:a", Timestamp: 100}) != 0 {
		t.Error("alias bypassed claim")
	}
	if e.Observe(ctx, Observation{Topic: "market.trade", Payload: []byte("{}"), Source: "market:b", Timestamp: 100}) != 1 {
		t.Error("distinct source collapsed")
	}
}

func flatPaperExposure(now func() time.Time) ExposureReader {
	return func(_ context.Context, id string) (PaperExposure, error) {
		return PaperExposure{TaskID: id, AsOf: now(), InitialCapitalUSD: 100000}, nil
	}
}

func TestStopNoticeRecovery(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	open := func() *Engine {
		e, err := NewEngine(Config{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	for _, reason := range []string{"first", "second"} {
		if _, err := e.KillAll(ctx, reason, "owner"); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open()
	defer e.Close()
	if err := e.DeliverNotices(ctx, nil, func(context.Context, TaskEvent, bool) error { return context.DeadlineExceeded }); err != context.DeadlineExceeded {
		t.Fatalf("failed inbox write lost: %v", err)
	}
	count := 0
	for range 2 {
		if err := e.DeliverNotices(ctx, nil, func(_ context.Context, ev TaskEvent, recovery bool) error {
			if !recovery || ev.Event != TasksKilled || count >= 2 || ev.Reason != []string{"first", "second"}[count] {
				t.Fatalf("wrong stop notice %+v", ev)
			}
			count++
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if count != 2 {
		t.Fatalf("recovered %d stop incidents", count)
	}
}

func TestStopSurvivesNoticeFailure(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(ctx, Task{Name: "halt", GoalDomain: GoalTrading, GoalObjective: "observe", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.tick"}, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalSemiAuto, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.Exec("CREATE TRIGGER deny_stop_alert BEFORE INSERT ON pending_stop_notices BEGIN SELECT RAISE(ABORT,'denied'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.KillAll(ctx, "halt", "owner"); err == nil {
		t.Fatal("hidden alert failure")
	}
	stored, err := e.store.GetTask(ctx, task.ID)
	if err != nil || stored.Status != StatusKilled {
		t.Fatal("emergency stop was undone", err)
	}
}

func TestMutedObservationPreservesFailureAndScheduledNotices(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	e, err := NewEngine(Config{DataDir: dir, RoutineRunsMuted: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.InstantiateTemplate(ctx, "orderflow-liquidation-sentinel", Task{Status: StatusDraft, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range []TaskRun{
		{ID: "manual-error", TriggerSource: "manual", Status: "failed"},
		{ID: "unknown", TriggerSource: "manual", Status: "uncertain"},
		{ID: "scheduled", TriggerSource: "scheduler", Status: "completed"},
	} {
		run.TaskID = task.ID
		if _, err = e.store.RecordRun(ctx, run, 0); err != nil {
			t.Fatal(err)
		}
		pending, err := e.store.pendingNotices(ctx, task.ID, run.ID)
		if err != nil || len(pending) != 1 {
			t.Fatalf("%s lost its notice: %v", run.ID, err)
		}
	}
}

func TestUpdateMaintenanceFencesManualAndScheduledWork(t *testing.T) {
	var gate sync.RWMutex
	e, err := NewEngine(Config{DataDir: t.TempDir(), Maintenance: &gate})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	_, done, err := e.workContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if gate.TryLock() {
		gate.Unlock()
		done()
		t.Fatal("drained with manual work open")
	}
	done()
	if !gate.TryLock() {
		t.Fatal("manual work leaked the maintenance reader")
	}
	admitted := e.spawnTracked(func(context.Context) { t.Error("ran scheduled work during maintenance") })
	_, finish, err := e.workContext(t.Context())
	gate.Unlock()
	if finish != nil {
		finish()
	}
	if admitted || err == nil {
		t.Fatal("admitted work during maintenance")
	}
	started := make(chan struct{})
	release := make(chan struct{})
	if !e.spawnTracked(func(context.Context) { close(started); <-release }) {
		t.Fatal("did not recover after release")
	}
	<-started
	held := gate.TryLock()
	close(release)
	if held {
		gate.Unlock()
		t.Fatal("drained before scheduled work returned")
	}
	e.wg.Wait()
	if !gate.TryLock() {
		t.Fatal("scheduled work leaked the maintenance reader")
	}
	gate.Unlock()
}

func TestReceiptCheckpointKeepsForegroundWALBounded(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	e, err := NewEngine(Config{DataDir: dir, ReadPaperExposure: flatPaperExposure(time.Now), RoutineRunsMuted: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.InstantiateTemplate(ctx, "orderflow-liquidation-sentinel", Task{Status: StatusDraft, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	for range 65 {
		if _, err = e.RunTaskNow(ctx, task.ID, RunInput{TriggerSource: "manual"}); err != nil {
			t.Fatal(err)
		}
		// Simulate the idle gap between requests without sleeping.
		e.wg.Wait()
	}
	var busy, pages, copied, synchronous, auto int
	if err = e.store.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &pages, &copied); err != nil {
		t.Fatal(err)
	}
	if pages >= 100 || busy != 0 || pages != copied {
		t.Fatalf("WAL still holds %d frames after 65 receipts, busy=%d copied=%d", pages, busy, copied)
	}
	if err = e.store.db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous); err != nil || synchronous != 2 {
		t.Fatal("expected FULL synchronization", synchronous, err)
	}
	if err = e.store.db.QueryRowContext(ctx, "PRAGMA wal_autocheckpoint").Scan(&auto); err != nil || auto != 1000 {
		t.Fatal("automatic checkpoint safety net changed", auto, err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := NewStore(dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	saved, err := st.GetTask(ctx, task.ID)
	if err != nil || saved.RunCount != 65 {
		t.Fatal("receipt count after reopen", saved.RunCount, err)
	}
	var receipts, logs int
	if err = st.db.QueryRowContext(ctx, "SELECT COUNT(*),(SELECT COUNT(*) FROM task_logs) FROM task_runs").Scan(&receipts, &logs); err != nil || receipts != 65 || logs != 130 {
		t.Fatal("receipt history after reopen", receipts, logs, err)
	}
}
