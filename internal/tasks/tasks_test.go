package tasks

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strconv"
	"strings"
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
	select {
	case <-e.wakeCh: // discard the initial creation wakeup
	default:
	}
	if _, err = e.RunTaskNow(ctx, task.ID, RunInput{TriggerSource: "manual"}); err != nil {
		t.Fatal(err)
	}
	if e.activeCacheDirty.Load() || len(e.wakeCh) != 0 {
		t.Fatal("draft receipt invalidated the schedule")
	}
	if err = e.store.DeleteTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if !e.activeCacheDirty.Load() || len(e.wakeCh) == 0 {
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
		page, _, err := s.pendingNotices(ctx, "", "", 0, 0)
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
		if len(runs) == 1 && runs[0].Status == "completed" {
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
	for _, fault := range []string{"ABORT,'denied'", "IGNORE"} {
		t.Run(fault, func(t *testing.T) { checkStopNoticeFailure(t, fault) })
	}
}

func checkStopNoticeFailure(t *testing.T, fault string) {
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
	if _, err = e.store.db.Exec("CREATE TRIGGER deny_stop_alert BEFORE INSERT ON pending_stop_notices BEGIN SELECT RAISE(" + fault + "); END"); err != nil {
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
		pending, _, err := e.store.pendingNotices(ctx, task.ID, run.ID, 0, 0)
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
	for range 81 {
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
		t.Fatalf("WAL still holds %d frames after 81 receipts, busy=%d copied=%d", pages, busy, copied)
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
	if err != nil || saved.RunCount != 81 {
		t.Fatal("receipt count after reopen", saved.RunCount, err)
	}
	var receipts, logs int
	if err = st.db.QueryRowContext(ctx, "SELECT COUNT(*),(SELECT COUNT(*) FROM task_logs) FROM task_runs").Scan(&receipts, &logs); err != nil || receipts != 81 || logs != 162 {
		t.Fatal("receipt history after reopen", receipts, logs, err)
	}
}

func TestOneAllowanceAcrossTriggers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var calls atomic.Int32
	release := make(chan struct{})
	entered := make(chan struct{}, 100)
	e, err := NewEngine(Config{DataDir: t.TempDir(), DomainRunner: func(ctx context.Context, task Task, input RunInput) (RunOutput, error) {
		calls.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
			return RunOutput{Status: "completed"}, nil
		case <-ctx.Done():
			return RunOutput{}, ctx.Err()
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(ctx, Task{Name: "One", GoalDomain: GoalMonitoring, Status: StatusActive, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, Constraints: TaskConstraints{MaxRuns: 1}, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 100)
	for i := range 100 {
		in := RunInput{TriggerSource: "manual"}
		if i%2 == 1 {
			in = RunInput{TriggerSource: "scheduler", queuedAt: task.NextRunAt, queuedPolicy: task.PolicyHash}
		}
		go func() { _, err := e.RunTaskNow(ctx, task.ID, in); done <- err }()
	}
	// Hold every admitted caller at the effect until all others were rejected.
	rejected := 0
	for range 100 {
		select {
		case <-entered:
		case err := <-done:
			if err == nil {
				t.Error("returned before dispatch")
			}
			rejected++
		case <-ctx.Done():
			close(release)
			t.Fatal(ctx.Err())
		}
	}
	close(release)
	for i := rejected; i < 100; i++ {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	saved, err := e.store.GetTask(ctx, task.ID)
	if err != nil || calls.Load() != 1 || saved.RunCount != 1 || saved.Status != StatusCompleted {
		t.Fatalf("effects=%d runs=%d status=%s err=%v", calls.Load(), saved.RunCount, saved.Status, err)
	}
	if _, err = e.RunTaskNow(ctx, task.ID, RunInput{}); err == nil || calls.Load() != 1 {
		t.Fatal("replayed completed allowance")
	}
}

func TestManualReceiptFailureRetainsAllowance(t *testing.T) {
	t.Run("receipt", func(t *testing.T) {
		checkManualReceiptFailure(t, "CREATE TRIGGER fault BEFORE INSERT ON task_runs WHEN NEW.status='completed' BEGIN SELECT RAISE(ABORT,'fault'); END")
	})
	t.Run("notice", func(t *testing.T) {
		checkManualReceiptFailure(t, "CREATE TRIGGER fault BEFORE INSERT ON task_signal_dedupe WHEN NEW.node_id='@core:pending-inbox' BEGIN SELECT RAISE(IGNORE); END")
	})
}

func checkManualReceiptFailure(t *testing.T, fault string) {
	ctx := t.Context()
	calls := 0
	cfg := Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls++
		return RunOutput{Status: "completed"}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(ctx, Task{Name: "Receipt", GoalDomain: GoalMonitoring, Status: StatusActive, ScheduleKind: ScheduleOnce, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.Exec(fault); err != nil {
		t.Fatal(err)
	}
	run, err := e.RunTaskNow(ctx, task.ID, RunInput{})
	if err == nil || run.Status != "uncertain" || calls != 1 {
		t.Fatal(run.Status, err, calls)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	runs, err := e.store.ListRuns(ctx, task.ID, 2)
	if err != nil || len(runs) != 1 || runs[0].ID != run.ID || runs[0].Status != "uncertain" {
		t.Fatalf("lost run %s after reopen: %v, %v", run.ID, runs, err)
	}
	if _, err = e.RunTaskNow(ctx, task.ID, RunInput{}); err == nil || calls != 1 {
		t.Fatal("retried uncertain run")
	}
}

func TestEventIndexSurvivesReceiptAndTracksLifecycle(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1900000000, 0)
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		return RunOutput{Status: "completed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	create := func(filter string) Task {
		task, err := e.CreateTask(ctx, Task{Name: filter, GoalDomain: GoalMonitoring, ScheduleKind: ScheduleEvent, Status: StatusActive,
			ScheduleSpec: ScheduleSpec{EventFilter: filter}, Constraints: TaskConstraints{ExpiresAt: now.Unix() + 60}})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	target := create("market.*,news.fast")
	create("world.urgent")
	check := func(want int, count int64) {
		t.Helper()
		e.ensureActiveCounts(ctx)
		rows, err := e.eventTasks(ctx, "market.trade")
		if err != nil || len(rows) != want || want == 1 && (rows[0].ID != target.ID || int64(rows[0].RunCount) != count) {
			t.Fatalf("expected %d current matches with %d runs, got %+v %v", want, count, rows, err)
		}
	}
	check(1, 0)
	if rows, err := e.store.dueTasks(ctx, now.Unix()); err != nil || len(rows) != 0 {
		t.Fatal("loaded inactive timer", len(rows), err)
	}
	if n := e.Observe(ctx, Observation{Topic: "market.trade", Source: "market:1", Timestamp: now.UnixMilli(), Payload: []byte("{}")}); n != 1 {
		t.Fatal(n)
	}
	e.wg.Wait()
	if e.activeCacheDirty.Load() {
		t.Error("ordinary receipt invalidated subscriptions")
	}
	check(1, 1)
	if _, err := e.Pause(ctx, target.ID, "test"); err != nil {
		t.Fatal(err)
	}
	check(0, 0)
	if _, err := e.Activate(ctx, target.ID); err != nil {
		t.Fatal(err)
	}
	check(1, 1)
	now = now.Add(time.Minute)
	e.Tick(ctx)
	check(0, 0)
}

func TestEventOnlyTasksSleepUntilTimedWork(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1900000000, 0)
	probes := 0
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, IsKillActive: func(context.Context) bool { probes++; return false }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	base := Task{Name: "Event", Status: StatusActive, GoalDomain: GoalMonitoring, ExecMode: ExecStandalone, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.*"}}
	if _, err = e.CreateTask(ctx, base); err != nil {
		t.Fatal(err)
	}
	if !e.HasActiveTasks(ctx) || !e.HasActiveEventTasks(ctx) {
		t.Fatal("lost subscription")
	}
	probes = 0
	for range 100 {
		e.Tick(ctx)
	}
	if probes != 0 {
		t.Fatalf("100 idle ticks made %d kill probes", probes)
	}
	base.Name = "Expiring"
	base.Constraints.ExpiresAt = now.Unix() + 60
	expiring, err := e.CreateTask(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	e.Tick(ctx)
	expiring, err = e.GetTask(ctx, expiring.ID)
	if err != nil || expiring.Status != StatusStopped {
		t.Fatal("lost expiry", expiring.Status, err)
	}
	e.Tick(ctx)
	probes = 0
	if n := testing.AllocsPerRun(100, func() { e.Tick(ctx) }); n != 0 || probes != 0 {
		t.Fatalf("idle after expiry: %.0f allocations, %d probes", n, probes)
	}
	n := e.Observe(ctx, Observation{Topic: "market.candle", Source: "market:fixture", Timestamp: now.UnixMilli(), Payload: []byte("{}")})
	e.Stop()
	if n != 1 || probes == 0 {
		t.Fatal("event admission not guarded", n, probes)
	}
}

func TestColdEventSchedulerWakesForTimedWork(t *testing.T) {
	for _, cold := range []bool{true, false} {
		t.Run(map[bool]string{true: "persisted", false: "activated"}[cold], func(t *testing.T) {
			ctx := t.Context()
			entered := make(chan string, 2)
			cfg := Config{DataDir: t.TempDir(), DomainRunner: func(_ context.Context, task Task, _ RunInput) (RunOutput, error) {
				select {
				case entered <- task.ID:
				default:
				}
				return RunOutput{}, nil
			}}
			e, err := NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if _, err = e.CreateTask(ctx, Task{Name: "Event", Status: StatusActive, GoalDomain: GoalMonitoring, ExecMode: ExecStandalone, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.*"}}); err != nil {
				t.Fatal(err)
			}
			create := func() string {
				task, err := e.CreateTask(ctx, Task{Name: "Timed", Status: StatusActive, GoalDomain: GoalMonitoring, ExecMode: ExecStandalone, ScheduleKind: ScheduleOnce})
				if err != nil {
					t.Fatal(err)
				}
				return task.ID
			}
			var id string
			if cold {
				id = create()
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if !e.HasActiveEventTasks(ctx) || e.hasTimedTasks(ctx) != cold {
				t.Fatal("incorrect cold subscription index")
			}
			e.Start(ctx)
			if !cold {
				id = create()
			}
			select {
			case got := <-entered:
				if got != id {
					t.Fatal(got)
				}
			case <-time.After(800 * time.Millisecond):
				t.Fatal("timed work slept through wakeup")
			}
			e.Stop()
			if len(entered) != 0 {
				t.Fatal("duplicate dispatch")
			}
		})
	}
}

func TestNoticeRecoveryAdvancesPastFailedProjection(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		t.Fatal("notification recovery ran the task")
		return RunOutput{}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Notices", Status: StatusDraft, GoalDomain: GoalMonitoring, ScheduleKind: ScheduleOnce, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < noticePageSize+3; i++ {
		if _, err = e.store.RecordRun(ctx, TaskRun{ID: strconv.Itoa(i), TaskID: job.ID, Status: "failed"}, 0); err != nil {
			t.Fatal(err)
		}
	}
	for _, reason := range []string{"blocked", "healthy"} {
		if _, err = e.KillAll(ctx, reason, "owner"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = e.store.db.Exec(`CREATE TRIGGER reject_one BEFORE DELETE ON task_signal_dedupe WHEN OLD.signal_kind='1' BEGIN SELECT RAISE(ABORT,'ack fault'); END`); err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	key := func(ev TaskEvent) string {
		if ev.Run != nil {
			return ev.Run.ID
		}
		return ev.Reason
	}
	failed := errors.New("inbox unavailable for item")
	err = e.DeliverNotices(ctx, nil, func(_ context.Context, ev TaskEvent, recovery bool) error {
		if !recovery {
			t.Fatal("outbound path enabled")
		}
		id := key(ev)
		seen[id]++
		if id == "0" {
			return context.DeadlineExceeded
		}
		if id == "blocked" {
			return failed
		}
		return nil
	})
	if err != failed || len(seen) != noticePageSize+5 || seen["healthy"] != 1 || seen["0"] != 1 {
		t.Fatalf("attempted %d receipts, err %v", len(seen), err)
	}
	if _, err = e.store.db.Exec("DROP TRIGGER reject_one"); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	var retried []string
	for range 2 {
		if err = e.DeliverNotices(ctx, nil, func(_ context.Context, ev TaskEvent, _ bool) error { retried = append(retried, key(ev)); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(retried, ",") != "blocked,0,1" {
		t.Fatal("unexpected retries", retried)
	}
}

func TestNoticeRecoveryContainsCallbackPanic(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, err = e.KillAll(ctx, "fixture", "owner"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if recover() != nil {
			t.Fatal("projection panic escaped")
		}
	}()
	err = e.DeliverNotices(ctx, nil, func(context.Context, TaskEvent, bool) error { panic("private payload") })
	if err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	count := 0
	err = e.DeliverNotices(ctx, nil, func(context.Context, TaskEvent, bool) error { count++; return nil })
	if err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestSchedulerRecoversAfterMaintenanceAtStartup(t *testing.T) {
	var gate sync.RWMutex
	ctx := t.Context()
	entered := make(chan string, 2)
	cfg := Config{DataDir: t.TempDir(), Maintenance: &gate, DomainRunner: func(_ context.Context, task Task, _ RunInput) (RunOutput, error) {
		entered <- task.ID
		return RunOutput{}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	job, err := e.CreateTask(ctx, Task{Name: "After maintenance", GoalDomain: GoalMonitoring, Status: StatusActive, ScheduleKind: ScheduleOnce, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	gate.Lock()
	retry := e.hasTimedTasks(ctx)
	e.Start(ctx)
	select {
	case <-entered:
		gate.Unlock()
		t.Fatal("admitted while blocked")
	case <-time.After(75 * time.Millisecond):
	}
	gate.Unlock()
	if !retry {
		t.Error("unread schedule treated as empty")
	}
	// No mutation signals a wake when maintenance releases the lock.
	select {
	case got := <-entered:
		if got != job.ID {
			t.Fatal(got)
		}
	case <-time.After(2500 * time.Millisecond):
		t.Fatal("persisted work slept past maintenance")
	}
	e.Stop()
	if len(entered) != 0 {
		t.Fatal("duplicate dispatch")
	}
}

func TestDueTasksUseIndexedWindows(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1900000000, 0)
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now }}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	expiry := now.Unix() + 60
	create := func(name string, kind ScheduleKind, when, expires int64) string {
		t.Helper()
		spec := ScheduleSpec{RunAt: when}
		if kind == ScheduleEvent {
			spec.EventFilter = "market.*"
		}
		task, err := e.CreateTask(ctx, Task{Name: name, GoalDomain: GoalMonitoring, Status: StatusActive, ExecMode: ExecStandalone, ScheduleKind: kind, ScheduleSpec: spec, Constraints: TaskConstraints{ExpiresAt: expires}})
		if err != nil {
			t.Fatal(name, err)
		}
		return task.ID
	}
	timer := create("Timer", ScheduleOnce, expiry, 0)
	both := create("Both", ScheduleOnce, expiry-1, expiry)
	event := create("Subscription", ScheduleEvent, 0, expiry)
	create("Future", ScheduleOnce, expiry+1, 0)
	create("Idle", ScheduleEvent, 0, 0)
	paused := create("Paused", ScheduleEvent, 0, expiry)
	if _, err = e.Pause(ctx, paused, "fixture"); err != nil {
		t.Fatal(err)
	}
	// Reopen a populated fixture with the pre-index schema.
	if _, err = e.store.db.ExecContext(ctx, "DROP INDEX idx_tasks_active_expiry"); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	got, err := e.store.dueTasks(ctx, expiry)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{timer: true, both: true, event: true}
	for _, task := range got {
		if !want[task.ID] {
			t.Fatal("duplicate or ineligible task", task.Name)
		}
		delete(want, task.ID)
	}
	if len(want) != 0 {
		t.Fatal("missed due work", want)
	}
	rows, err := e.store.db.QueryContext(ctx, "EXPLAIN QUERY PLAN SELECT "+taskSelectCols+" FROM tasks WHERE 1=1"+dueTaskCondition+" ORDER BY updated_at DESC, created_at DESC, id", expiry, expiry)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan string
	for rows.Next() {
		var detail string
		var id, parent, unused int
		if err = rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	t.Log(plan)
	if !strings.Contains(plan, "next_run_at>?") || !strings.Contains(plan, "idx_tasks_active_expiry (status=? AND <expr>>?") || strings.Contains(plan, "SCAN tasks") {
		t.Fatal("scheduler did not range-search both due windows")
	}
}

func TestNoticeRecoveryBoundsConcurrentArrivals(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Backlog", Status: StatusDraft, GoalDomain: GoalMonitoring, ScheduleKind: ScheduleOnce, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	add := func(i int) {
		t.Helper()
		if _, err := e.store.RecordRun(ctx, TaskRun{ID: strconv.Itoa(i), TaskID: job.ID, Status: "failed"}, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := e.KillAll(ctx, strconv.Itoa(i), "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	for i := range noticePageSize {
		add(i)
	}
	var stops, runs int
	project := func(_ context.Context, ev TaskEvent, recovery bool) error {
		if !recovery {
			t.Fatal("live delivery during recovery")
		}
		if ev.Event == TasksKilled {
			stops++
			if stops == 1 {
				add(noticePageSize)
			}
		} else {
			runs++
			if runs == 1 {
				add(noticePageSize + 1)
			}
		}
		return nil
	}
	for _, want := range []int{noticePageSize, noticePageSize + 2, noticePageSize + 2} {
		if err = e.DeliverNotices(ctx, nil, project); err != nil {
			t.Fatal(err)
		}
		if stops != want || runs != want {
			t.Fatalf("want %d each, got %d stops and %d runs", want, stops, runs)
		}
	}
}

func TestEventIndexUnrelatedTopics(t *testing.T) {
	ctx := t.Context()
	e := &Engine{activeFilters: make(map[string][]string)}
	for i := range 512 {
		id := strconv.Itoa(i)
		e.activeFilters["news."+id] = []string{id}
	}
	n := testing.AllocsPerRun(50, func() {
		if rows, err := e.eventTasks(ctx, "market.trade"); err != nil || len(rows) != 0 {
			t.Fatal("matched unrelated filter")
		}
	})
	t.Logf("512 unrelated filters: %.0f allocations per event", n)
	if n > 1 {
		t.Fatal("unrelated subscriptions caused per-event allocation")
	}
}

func TestEventIndexPrefixParity(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	var subscriptions []Task
	for _, filter := range []string{"*", " Market.Trade , NEWS:* ", "market", "market.*", "market:*", "market.trader", "market,market.*,market.trade,market", "news.headline"} {
		job, err := e.CreateTask(ctx, Task{Name: "Subscription", GoalDomain: GoalMonitoring, ScheduleKind: ScheduleEvent, Status: StatusActive, ScheduleSpec: ScheduleSpec{EventFilter: filter}})
		if err != nil {
			t.Fatal(filter, err)
		}
		subscriptions = append(subscriptions, job)
	}
	e.ensureActiveCounts(ctx)
	for _, topic := range []string{"market", "market.trade", "market.trade:btc", "market:trade", "market.trades", "news:story", " NEWS.Headline ", "other"} {
		got, err := e.eventTasks(ctx, topic)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]int{}
		for _, job := range got {
			seen[job.ID]++
		}
		for _, job := range subscriptions {
			if seen[job.ID] > 1 || (seen[job.ID] == 1) != job.subscribesTo(topic) {
				t.Errorf("topic %q filter %q matched %d times", topic, job.ScheduleSpec.EventFilter, seen[job.ID])
			}
		}
	}
}

func TestNoticeConcurrentProjection(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Overlap", Status: StatusDraft, GoalDomain: GoalMonitoring, ScheduleKind: ScheduleOnce, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	var hint TaskEvent
	for _, id := range []string{"busy", "independent"} {
		r := TaskRun{TaskID: job.ID, ID: id, Status: "failed"}
		if _, err = e.store.RecordRun(ctx, r, 0); err != nil {
			t.Fatal(err)
		}
		if id == "busy" {
			hint = TaskEvent{Event: RunCompleted, TaskID: job.ID, Run: &r}
		}
	}
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- e.DeliverNotices(ctx, &hint, func(context.Context, TaskEvent, bool) error {
			close(started)
			<-release
			return errors.New("inbox write failed")
		})
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("missing live projection")
	}
	var seen []string
	project := func(_ context.Context, ev TaskEvent, _ bool) error {
		seen = append(seen, ev.Run.ID)
		return nil
	}
	liveErr := e.DeliverNotices(ctx, &hint, project)
	catchupErr := e.DeliverNotices(ctx, nil, project)
	close(release)
	if err = <-done; err == nil {
		t.Fatal("lost original failure")
	}
	if liveErr == nil || catchupErr == nil || strings.Join(seen, ",") != "independent" {
		t.Fatalf("overlapping projections %v, live=%v catchup=%v", seen, liveErr, catchupErr)
	}
	if err = e.DeliverNotices(ctx, nil, project); err != nil || strings.Join(seen, ",") != "independent,busy" {
		t.Fatal("incorrect retry", seen, err)
	}
}

func TestStopNoticeClaimsReleasedOnCancellation(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, reason := range []string{"one", "two"} {
		if _, err = e.KillAll(ctx, reason, "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	err = e.DeliverNotices(ctx, nil, func(context.Context, TaskEvent, bool) error {
		conflict := e.DeliverNotices(ctx, &TaskEvent{Event: TasksKilled}, func(context.Context, TaskEvent, bool) error {
			t.Error("reentered claimed stop page")
			return nil
		})
		if !errors.Is(conflict, errNoticeBusy) {
			t.Error("missing retry signal", conflict)
		}
		cancel()
		return context.Canceled
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var seen []string
	err = e.DeliverNotices(t.Context(), nil, func(_ context.Context, ev TaskEvent, _ bool) error {
		seen = append(seen, ev.Reason)
		return nil
	})
	if err != nil || strings.Join(seen, ",") != "one,two" {
		t.Fatal(seen, err)
	}
}

func TestRecurringReceiptsKeepSubscriptionIndex(t *testing.T) {
	for _, kind := range []ScheduleKind{ScheduleInterval, ScheduleContinuous} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			now := time.Unix(1900000000, 0)
			calls := 0
			e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
				calls++
				return RunOutput{Status: "completed"}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			spec := ScheduleSpec{IntervalSec: 60}
			if kind == ScheduleContinuous {
				spec.EventFilter = "market.*"
			}
			job, err := e.CreateTask(ctx, Task{Name: "Recurring", GoalDomain: GoalMonitoring, ScheduleKind: kind, ScheduleSpec: spec, ExecMode: ExecStandalone, Status: StatusActive, Constraints: TaskConstraints{MaxRuns: 4}})
			if err != nil {
				t.Fatal(err)
			}
			if !e.hasTimedTasks(ctx) {
				t.Fatal("missing timer")
			}
			select {
			case <-e.wakeCh:
			default:
			}
			for i := 1; i <= 4; i++ {
				now = time.Unix(job.NextRunAt, 0)
				if _, err = e.RunTaskNow(ctx, job.ID, due(job)); err != nil {
					t.Fatal(err)
				}
				job, err = e.GetTask(ctx, job.ID)
				if err != nil || calls != i {
					t.Fatal(calls, err)
				}
				if i == 4 {
					break
				}
				if job.NextRunAt != now.Unix()+60 || e.activeCacheDirty.Load() || len(e.wakeCh) != 0 {
					t.Fatalf("receipt %d dirtied index=%v wakes=%d next=%d", i, e.activeCacheDirty.Load(), len(e.wakeCh), job.NextRunAt)
				}
				if kind == ScheduleContinuous {
					rows, err := e.eventTasks(ctx, "market.trade")
					if err != nil || len(rows) != 1 || rows[0].RunCount != int64(i) {
						t.Fatal("stale subscription", err)
					}
				}
			}
			if job.Status != StatusCompleted || job.NextRunAt != 0 || !e.activeCacheDirty.Load() || len(e.wakeCh) != 1 || e.HasActiveTasks(ctx) {
				t.Fatal("completion failed to retire subscription")
			}
		})
	}
}

func TestGovernorReadsOnlySelectedAttachments(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	libs, err := e.store.ListLibraries(ctx)
	if err != nil || len(libs.Personas) < 2 || len(libs.Skills) < 3 || len(libs.Templates) == 0 {
		t.Fatal("missing fixtures", err)
	}
	first, last := libs.Skills[0].ID, libs.Skills[len(libs.Skills)-1].ID
	selected := Task{Attachments: TaskAttachments{PersonaID: libs.Personas[0].ID, SkillIDs: []string{last, first, last, "missing"}}}
	check := func() {
		t.Helper()
		loaded, err := e.store.readLibraries(ctx, &selected.Attachments)
		p, s := loaded.Personas, loaded.Skills
		if err != nil || len(p) != 1 || p[0].ID != selected.Attachments.PersonaID || len(s) != 2 || s[0].ID != first || s[1].ID != last {
			t.Error("missing, duplicated or reordered attachments", len(p), len(s))
		}
	}
	check()
	n := testing.AllocsPerRun(10, func() { e.store.readLibraries(ctx, &TaskAttachments{}) })
	t.Logf("empty attachments: %.0f allocations", n)
	if n > 0 {
		t.Error("empty selection loaded library")
	}
	// A broken unrelated template must not silently remove selected instructions.
	if _, err = e.store.db.Exec("DROP TABLE task_templates"); err != nil {
		t.Fatal(err)
	}
	check()
	if _, err = e.store.db.Exec("DROP TABLE task_personas"); err != nil {
		t.Fatal(err)
	}
	selected.Attachments.PersonaID = ""
	if loaded, err := e.store.readLibraries(ctx, &selected.Attachments); err != nil || len(loaded.Personas) != 0 || len(loaded.Skills) != 2 {
		t.Error("skill-only selection required personas")
	}
}

func TestGovernorAttachmentReadFailureBlocksCall(t *testing.T) {
	ctx := t.Context()
	calls := 0
	e, err := NewEngine(Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		return RunOutput{CostMicroUSD: 7, RequestGovernor: true}, nil
	}, AIGovernor: func(context.Context, Task, []TaskPersona, []TaskSkill, RunOutput, RunInput) (RunOutput, error) {
		calls++
		return RunOutput{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	libs, err := e.store.ListLibraries(ctx)
	if err != nil || len(libs.Personas) == 0 {
		t.Fatal(err)
	}
	job, err := e.CreateTask(ctx, Task{Name: "Guard", GoalDomain: GoalMonitoring, ScheduleKind: ScheduleOnce, ExecMode: ExecHybrid, Attachments: TaskAttachments{PersonaID: libs.Personas[0].ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.Exec("DROP TABLE task_personas"); err != nil {
		t.Fatal(err)
	}
	run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
	if err == nil || calls != 0 || run.Status != "failed" || run.CostMicroUSD != 7 || strings.Contains(run.Error, "task_personas") {
		t.Fatal("unguarded model request", calls, run.Status, run.CostMicroUSD, err)
	}
}

func TestLinkedTaskDispatchQuery(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	create := func(name string) Task {
		task, err := e.CreateTask(ctx, Task{Name: name, Status: StatusActive, GoalDomain: GoalMonitoring, ExecMode: ExecStandalone, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 60}})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	up, parent, child := create("Upstream"), create("Parent"), create("Child")
	for _, link := range []TaskEdge{{ParentTaskID: up.ID, ChildTaskID: parent.ID}, {ParentTaskID: parent.ID, ChildTaskID: child.ID}} {
		if _, err = e.store.AddEdge(ctx, link); err != nil {
			t.Fatal(err)
		}
	}
	if edges, err := e.store.ListEdges(ctx, parent.ID); err != nil || len(edges) != 2 {
		t.Fatal("missing review links", err)
	}
	edges, err := e.store.outgoingEdges(ctx, parent.ID)
	if err != nil || len(edges) != 1 || edges[0].ChildTaskID != child.ID || !e.store.currentLink(ctx, edges[0], parent.PolicyHash, child.PolicyHash) {
		t.Fatal("incorrect outgoing link", err)
	}
	stale := edges[0]
	stale.Condition = EdgeOnFailure
	if e.store.currentLink(ctx, stale, parent.PolicyHash, child.PolicyHash) {
		t.Fatal("accepted changed condition")
	}
	var a, b, c int
	var plan string
	if err = e.store.db.QueryRowContext(ctx, "EXPLAIN QUERY PLAN "+dispatchEdgeSQL, parent.ID).Scan(&a, &b, &c, &plan); err != nil {
		t.Fatal(err)
	}
	t.Log(plan)
	if !strings.Contains(plan, "SEARCH task_edges") || !strings.Contains(plan, "parent_task_id=?") {
		t.Error("dispatch scans unrelated links")
	}
}

func TestNoticeRecoveryIsolatesMalformedRows(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir()}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Recovery", Status: StatusDraft, GoalDomain: GoalMonitoring, ScheduleKind: ScheduleOnce, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= noticePageSize; i++ {
		if _, err = e.store.RecordRun(ctx, TaskRun{ID: strconv.Itoa(i), TaskID: job.ID, Status: "failed"}, 0); err != nil {
			t.Fatal(err)
		}
	}
	for _, reason := range []string{"broken", "healthy"} {
		if _, err = e.KillAll(ctx, reason, "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = e.store.db.ExecContext(ctx, `UPDATE pending_stop_notices SET created_at='private payload' WHERE reason='broken';
 UPDATE task_runs SET finished_at='private payload' WHERE id='0'`); err != nil {
		t.Fatal(err)
	}
	var seen []string
	project := func(_ context.Context, ev TaskEvent, recovery bool) error {
		if !recovery {
			t.Fatal("unexpected live projection")
		}
		if ev.Event == TasksKilled {
			seen = append(seen, ev.Reason)
		} else {
			seen = append(seen, ev.Run.ID)
		}
		return nil
	}
	err = e.DeliverNotices(ctx, nil, project)
	if err == nil || strings.Contains(err.Error(), "private") || len(seen) != noticePageSize+1 || seen[0] != "healthy" || seen[len(seen)-1] != strconv.Itoa(noticePageSize) {
		t.Fatalf("isolated failures required, projected %d, sanitized error %v", len(seen), err != nil && !strings.Contains(err.Error(), "private"))
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, err = e.store.db.ExecContext(ctx, `UPDATE pending_stop_notices SET created_at=1 WHERE reason='broken';
 UPDATE task_runs SET finished_at=1 WHERE id='0'`); err != nil {
		t.Fatal(err)
	}
	seen = nil
	for range 2 {
		if err = e.DeliverNotices(ctx, nil, project); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(seen, ",") != "broken,0" {
		t.Fatal("wrong repaired receipts", seen)
	}
}

func TestRecentPulsesHistoryIndex(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir()}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for _, goal := range []GoalDomain{GoalMonitoring, GoalNews} {
		job, err := e.CreateTask(ctx, Task{Name: string(goal), Status: StatusDraft, GoalDomain: goal, ScheduleKind: ScheduleOnce, ExecMode: ExecStandalone})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = e.store.db.ExecContext(ctx, `WITH RECURSIVE seq(n) AS (
 SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<512)
 INSERT INTO task_runs(id,task_id,trigger_source,exec_mode,status,started_at)
 SELECT ?||n,?,'manual','standalone','completed',n FROM seq`, string(goal), job.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = e.store.db.ExecContext(ctx, "DROP INDEX IF EXISTS idx_task_runs_recent"); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for _, goal := range []string{"", string(GoalMonitoring)} {
		pulses, err := e.ListRecentPulses(ctx, goal, 2)
		if err != nil || len(pulses) != 2 || pulses[0].Run.StartedAt != 512 {
			t.Fatal("recent page", pulses, err)
		}
		if goal == "" {
			if pulses[1].Run.StartedAt != 512 || pulses[0].Run.ID <= pulses[1].Run.ID {
				t.Fatal("incorrect tie order")
			}
		} else if pulses[0].GoalDomain != GoalMonitoring || pulses[1].GoalDomain != GoalMonitoring || pulses[1].Run.StartedAt != 511 {
			t.Fatal("incorrect filtered page")
		}
		q, args := recentPulsesQuery(goal, 2)
		rows, err := e.store.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q, args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan string
		for rows.Next() {
			var a, b, c int
			var detail string
			if err = rows.Scan(&a, &b, &c, &detail); err != nil {
				t.Fatal(err)
			}
			plan += detail + " "
		}
		if err = rows.Err(); err != nil {
			t.Fatal(err)
		}
		t.Log(goal, plan)
		if !strings.Contains(plan, "idx_task_runs_recent") || strings.Contains(plan, "TEMP B-TREE") {
			t.Error("recent page requires history sort")
		}
	}
}

func TestRestartReadinessSparseReceipts(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir()}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Restart", Status: StatusDraft, GoalDomain: GoalMonitoring, ScheduleKind: ScheduleOnce, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.ExecContext(ctx, `WITH RECURSIVE seq(n) AS (
 SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<1024)
 INSERT INTO task_runs(id,task_id,trigger_source,exec_mode,status,started_at)
 SELECT 'run-'||n,?,'manual','standalone','completed',n FROM seq`, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.ExecContext(ctx, `DROP INDEX IF EXISTS idx_task_runs_running;
 UPDATE task_runs SET status='uncertain',cost_microusd=102048 WHERE id='run-1';
 UPDATE task_runs SET status='running' WHERE id='run-2';
 UPDATE task_runs SET status='pending_approval' WHERE id='run-3'`); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	var cold *Engine
	if cold.RestartReady(ctx, cfg.DataDir) {
		t.Fatal("cold restart ignored unfinished work")
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	rows, err := e.store.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+restartBusySQL)
	if err != nil {
		t.Fatal(err)
	}
	var plan string
	for rows.Next() {
		var a, b, c int
		var detail string
		if err = rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + " "
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	t.Log(plan)
	if !strings.Contains(plan, "idx_task_runs_uncertain") || !strings.Contains(plan, "idx_task_runs_running") {
		t.Error("readiness scans completed receipts")
	}
	for _, step := range []struct {
		one, two string
		ready    bool
	}{
		{"uncertain", "completed", false}, {"completed", "running", false}, {"completed", "completed", true},
	} {
		if _, err = e.store.db.ExecContext(ctx, `UPDATE task_runs SET status=CASE id WHEN 'run-1' THEN ? ELSE ? END WHERE id IN ('run-1','run-2')`, step.one, step.two); err != nil {
			t.Fatal(err)
		}
		if e.RestartReady(ctx, cfg.DataDir) != step.ready {
			t.Fatal("incorrect readiness", step)
		}
	}
}

func TestPaperReviewAdmissionLifecycle(t *testing.T) {
	for _, mode := range []string{"stopped", "maintenance"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			var gate sync.RWMutex
			now := func() time.Time { return time.Unix(1900000000, 0) }
			calls := 0
			cfg := Config{DataDir: t.TempDir(), Maintenance: &gate, Now: now, ReadPaperExposure: flatPaperExposure(now), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
				calls++
				return RunOutput{Status: "completed"}, nil
			}}
			e, err := NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			task, err := e.CreateTask(ctx, Task{Name: "Manual Paper", CreatedVia: "hub", GoalDomain: GoalTrading, Status: StatusDraft, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalManual})
			if err != nil {
				t.Fatal(err)
			}
			review, err := e.store.RecordPaperReview(ctx, task, PaperReview{AsOf: now().Unix(), Sources: "local", Summary: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "stopped" {
				e.Stop()
			} else {
				gate.Lock()
			}
			_, err = e.RunReviewedPaper(ctx, task, review.ID, review.Sources)
			if mode == "maintenance" {
				gate.Unlock()
			}
			if err == nil || calls != 0 {
				t.Fatal("ran while unavailable", err, calls)
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			run, err := e.RunReviewedPaper(ctx, task, review.ID, review.Sources)
			if err != nil || calls != 1 || run.ParentRunID != review.ID {
				t.Fatal("unavailable engine consumed review", err, calls)
			}
			if _, err = e.RunReviewedPaper(ctx, task, review.ID, review.Sources); err == nil || calls != 1 {
				t.Fatal("consumed review replayed")
			}
			if !gate.TryLock() {
				t.Fatal("leaked maintenance reader")
			}
			gate.Unlock()
		})
	}
}

func TestSignalCleanupCoalescesBurst(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1900000000, 0)
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := e.store
	// Leave one expired row in place so a trigger counts every cleanup pass.
	_, err = s.db.ExecContext(ctx, `INSERT INTO task_signal_dedupe VALUES('fixture','bar',1,'signal',1);
 CREATE TABLE cleanup_probe(n INTEGER);
 INSERT INTO cleanup_probe VALUES(0);
 CREATE TRIGGER count_cleanup BEFORE DELETE ON task_signal_dedupe WHEN OLD.task_id='fixture'
 BEGIN UPDATE cleanup_probe SET n=n+1; SELECT RAISE(IGNORE); END;`)
	if err != nil {
		t.Fatal(err)
	}
	claim := func(bar int64, want bool) {
		t.Helper()
		ok, err := s.ClaimTaskSignal(ctx, "task", "strategy", bar, "decision")
		if err != nil || ok != want {
			t.Fatalf("bar %d admitted %t, want %t: %v", bar, ok, want, err)
		}
	}
	for i := int64(1); i <= 100; i++ {
		claim(i, true)
		claim(i, false)
	}
	passes := func(want int) {
		t.Helper()
		var n int
		if err := s.db.QueryRowContext(ctx, "SELECT n FROM cleanup_probe").Scan(&n); err != nil || n != want {
			t.Fatalf("cleanup passes %d, want %d: %v", n, want, err)
		}
	}
	passes(1)
	now = now.Add(time.Second)
	if _, err = s.db.ExecContext(ctx, `CREATE TRIGGER fail_cleanup BEFORE DELETE ON task_signal_dedupe BEGIN SELECT RAISE(ABORT,'fault'); END`); err != nil {
		t.Fatal(err)
	}
	claim(101, true)
	if _, err = s.db.ExecContext(ctx, "DROP TRIGGER fail_cleanup"); err != nil {
		t.Fatal(err)
	}
	claim(101, false)
	passes(2)
	now = now.Add(-2 * time.Second)
	claim(102, true)
	passes(3)
}

func TestTaskLessonRetentionRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(1900000000, 0) }}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Lessons", GoalDomain: GoalMonitoring, Status: StatusDraft})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		if _, err = e.store.AddLesson(ctx, TaskLesson{ID: strconv.Itoa(i), TaskID: job.ID, Lesson: "prior"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = e.store.db.ExecContext(ctx, `CREATE TRIGGER fail_prune BEFORE DELETE ON task_lessons BEGIN SELECT RAISE(ABORT,'retention fault'); END`); err != nil {
		t.Fatal(err)
	}
	next := TaskLesson{ID: "latest", TaskID: job.ID, Lesson: strings.Repeat("x", 399) + "界", Severity: "critical"}
	if _, err = e.store.AddLesson(ctx, next); err == nil {
		t.Error("ignored retention failure")
	}
	if _, err = e.store.db.ExecContext(ctx, "DROP TRIGGER fail_prune"); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	prior, err := e.ListLessons(ctx, job.ID, 100)
	if err != nil || len(prior) != 50 || prior[0].ID != "49" || prior[49].ID != "0" {
		t.Errorf("original history not preserved, count %d, error %v", len(prior), err)
	}
	saved, err := e.store.AddLesson(ctx, next)
	if err != nil || saved.Lesson != strings.Repeat("x", 399) {
		t.Errorf("retry failed or truncated a rune: %v", err)
	}
	got, err := e.ListLessons(ctx, job.ID, 100)
	if err != nil || len(got) != 50 || got[0].ID != "latest" || got[49].ID != "1" || got[0].Lesson != saved.Lesson {
		t.Error("newest lesson not retained", len(got), err)
	}
	for _, id := range []string{"old", "new"} {
		if _, err = e.store.RecordReflection(ctx, TaskReflection{ID: id, TaskID: job.ID}); err != nil {
			t.Fatal(err)
		}
	}
	history, err := e.ReadReflections(ctx, job.ID, 1)
	if err != nil || len(history.Reflections) != 1 || history.Reflections[0].ID != "new" {
		t.Fatal("stale reflection", err)
	}
}

func TestReflectionSampleReadFailure(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Sample", GoalDomain: GoalMonitoring, Status: StatusDraft})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.ExecContext(ctx, "ALTER TABLE task_lessons RENAME TO unavailable_lessons"); err != nil {
		t.Fatal(err)
	}
	if sample, err := e.ReadReflectionSample(ctx, job.ID); err == nil || sample.Task.ID != "" {
		t.Fatal("returned partial report on failed lesson count")
	}
	if _, err = e.store.db.ExecContext(ctx, "ALTER TABLE unavailable_lessons RENAME TO task_lessons"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.ReadReflectionSample(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	e.Stop()
	if _, err = e.ReadReflectionSample(ctx, job.ID); err == nil {
		t.Fatal("read after shutdown")
	}
}

func TestTaskLessonIgnoredWrites(t *testing.T) {
	for _, op := range []string{"INSERT", "DELETE"} {
		t.Run(op, func(t *testing.T) {
			ctx := t.Context()
			e, err := NewEngine(Config{DataDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			job, err := e.CreateTask(ctx, Task{Name: "Ignored", GoalDomain: GoalMonitoring, Status: StatusDraft})
			if err != nil {
				t.Fatal(err)
			}
			prior := make([]TaskLesson, 50)
			for i := range prior {
				prior[i] = TaskLesson{TaskID: job.ID, Lesson: "original"}
			}
			if _, err = e.store.AddLessons(ctx, job.ID, prior); err != nil {
				t.Fatal(err)
			}
			if _, err = e.store.db.ExecContext(ctx, "CREATE TRIGGER ignore_write BEFORE "+op+" ON task_lessons BEGIN SELECT RAISE(IGNORE); END"); err != nil {
				t.Fatal(err)
			}
			if _, err = e.store.AddLesson(ctx, TaskLesson{TaskID: job.ID, Lesson: "next"}); err == nil {
				t.Error("silent write reported success")
			}
			got, err := e.ListLessons(ctx, job.ID, 100)
			if err != nil || len(got) != 50 || got[0].Lesson != "original" {
				t.Fatal("history was changed", len(got), err)
			}
		})
	}
}

func TestReflectionProposalSnapshot(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Snapshot", GoalDomain: GoalMonitoring, Status: StatusDraft, ExecMode: ExecStandalone, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 60}})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := e.store.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+reflectionProposalSQL, job.ID, job.ActiveRevision, job.PolicyHash)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var a, b, c int
		var detail string
		if err = rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail + "\n")
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, idx := range []string{"idx_task_revisions_task_ver", "idx_task_reflections_task_ts", "idx_task_lessons_task_ts"} {
		if !strings.Contains(plan.String(), idx) || strings.Contains(plan.String(), "SCAN ") {
			t.Fatal(plan.String())
		}
	}
	t.Log(plan.String())
	edit := job
	edit.ScheduleSpec.IntervalSec = 90
	updated, err := e.store.UpdateTask(ctx, edit)
	if err != nil || updated.ActiveRevision == job.ActiveRevision {
		t.Fatal("draft edit", err)
	}
	for _, stale := range []Task{job, updated} {
		if stale.ActiveRevision == updated.ActiveRevision {
			stale.PolicyHash = "outdated"
		}
		if _, _, _, err = e.RecordReflectionProposal(ctx, stale, TaskRevision{}, TaskReflection{}, nil); err == nil || !strings.Contains(err.Error(), "task changed during reflection") {
			t.Fatal("stale sample accepted", err)
		}
	}
	rev, ref, _, err := e.RecordReflectionProposal(ctx, updated, TaskRevision{}, TaskReflection{}, nil)
	if err != nil || rev.Version != updated.ActiveRevision+1 || ref.RevisionVersion != updated.ActiveRevision || ref.ProposedRevisionID != rev.ID {
		t.Fatal("wrong candidate baseline", err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = e.RecordReflectionProposal(ctx, updated, TaskRevision{}, TaskReflection{}, nil); err == nil {
		t.Error("accepted proposal after stop")
	}
}

func TestManualMaxRunsAdmissionIntegrity(t *testing.T) {
	for _, fault := range []struct {
		name, sql string
		want      int
	}{
		{"draft", `AFTER INSERT ON task_runs WHEN NEW.action_taken='run_admitted' BEGIN UPDATE tasks SET status='paused' WHERE id=NEW.task_id; END`, 0},
		{"cap", `AFTER INSERT ON task_runs WHEN NEW.action_taken='run_admitted' BEGIN UPDATE tasks SET constraints_json=json_set(constraints_json,'$.maxRuns',2) WHERE id=NEW.task_id; END`, 0},
		{"grant", `AFTER INSERT ON task_runs WHEN NEW.action_taken='run_admitted' BEGIN UPDATE tasks SET attachments_json=json_remove(attachments_json,'$.grantId') WHERE id=NEW.task_id; END`, 0},
		{"paused", `AFTER INSERT ON task_runs WHEN NEW.action_taken='run_admitted' BEGIN UPDATE tasks SET status='paused' WHERE id=NEW.task_id; END`, 0},
		{"substituted", `AFTER INSERT ON task_runs WHEN NEW.action_taken='run_admitted' BEGIN UPDATE task_runs SET parent_run_id='other',exec_mode='ai',started_at=0 WHERE id=NEW.id; END`, 0},
		{"loss", `AFTER INSERT ON task_runs WHEN NEW.action_taken='run_admitted' BEGIN UPDATE task_runs SET pnl_microusd=-100 WHERE id=NEW.id; END`, 0},
		{"allowance", `AFTER INSERT ON task_runs WHEN NEW.action_taken='run_admitted' BEGIN UPDATE tasks SET run_count=run_count-1 WHERE id=NEW.task_id; END`, 0},
		{"missing", `AFTER INSERT ON task_runs WHEN NEW.action_taken='run_admitted' BEGIN DELETE FROM task_runs WHERE id=NEW.id; END`, 0},
		{"replaced", `AFTER UPDATE OF run_count ON tasks WHEN NEW.run_count>OLD.run_count BEGIN UPDATE tasks SET run_count=OLD.run_count,status=OLD.status WHERE id=NEW.id; END`, 1},
	} {
		t.Run(fault.name, func(t *testing.T) {
			ctx := t.Context()
			calls := 0
			cfg := Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
				calls++
				return RunOutput{Status: "completed"}, nil
			}}
			e, err := NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			spec := Task{Name: "Manual", GoalDomain: GoalMonitoring, Status: StatusActive, ExecMode: ExecStandalone, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, Constraints: TaskConstraints{MaxRuns: 1}}
			if fault.name == "draft" {
				spec.Status, spec.ExecMode = StatusDraft, ExecHybrid
			}
			job, err := e.CreateTask(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.store.db.Exec("CREATE TRIGGER fault " + fault.sql); err != nil {
				t.Fatal(err)
			}
			in := RunInput{TriggerSource: "manual"}
			if _, err = e.RunTaskNow(ctx, job.ID, in); err == nil {
				t.Errorf("accepted damaged write with %d calls", calls)
			}
			if _, err = e.store.db.Exec("DROP TRIGGER fault"); err != nil {
				t.Fatal(err)
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			before := calls
			_, err = e.RunTaskNow(ctx, job.ID, in)
			if before != fault.want || calls != 1 || (err == nil) != (fault.want == 0) {
				t.Fatalf("calls before=%d total=%d retry=%v", before, calls, err)
			}
		})
	}
}

func TestReceiptPolicyEquality(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.InstantiateTemplate(t.Context(), "orderflow-liquidation-sentinel", Task{Status: StatusDraft, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	current, err := e.store.GetTask(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	var equal bool
	hashed := testing.AllocsPerRun(100, func() { equal = ComputeTaskPolicyHash(current) == ComputeTaskPolicyHash(job) })
	if !equal {
		t.Fatal("fixture policies differ")
	}
	direct := testing.AllocsPerRun(100, func() { equal = sameReceiptPolicy(current, job) })
	t.Logf("allocations per comparison: hashed %.1f direct %.1f", hashed, direct)
	if !equal || direct >= hashed {
		t.Fatal("expected equivalent policy with fewer allocations")
	}
	current.ActiveRevision++
	if sameReceiptPolicy(current, job) {
		t.Fatal("accepted stale revision")
	}
	current.Constraints.MaxSpendUSD = math.NaN()
	if ComputeTaskPolicyHash(current) != "" || sameReceiptPolicy(current, current) || sameReceiptPolicy(job, current) || sameReceiptPolicy(current, job) {
		t.Fatal("accepted invalid policy")
	}
}

func TestNoticeIgnoredAcknowledgement(t *testing.T) {
	for _, table := range []string{"pending_stop_notices", "task_signal_dedupe"} {
		t.Run(table, func(t *testing.T) {
			ctx := t.Context()
			e, err := NewEngine(Config{DataDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			job, err := e.CreateTask(ctx, Task{Name: "Ignored acknowledgement", Status: StatusDraft, GoalDomain: GoalMonitoring, ScheduleKind: ScheduleOnce, ExecMode: ExecStandalone})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.store.RecordRun(ctx, TaskRun{ID: "pending", TaskID: job.ID, Status: "failed"}, 0); err != nil {
				t.Fatal(err)
			}
			if _, err = e.KillAll(ctx, "fixture", "owner"); err != nil {
				t.Fatal(err)
			}
			if _, err = e.store.db.Exec("CREATE TRIGGER skip_ack BEFORE DELETE ON " + table + " BEGIN SELECT RAISE(IGNORE); END"); err != nil {
				t.Fatal(err)
			}
			var seen []bool
			project := func(_ context.Context, ev TaskEvent, recovery bool) error {
				if !recovery {
					t.Fatal("unexpected outbound path")
				}
				seen = append(seen, ev.Event == TasksKilled)
				return nil
			}
			if err = e.DeliverNotices(ctx, nil, project); err == nil {
				t.Fatal("reported success with a pending acknowledgement")
			}
			if _, err = e.store.db.Exec("DROP TRIGGER skip_ack"); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err = e.DeliverNotices(ctx, nil, project); err != nil {
					t.Fatal(err)
				}
			}
			if len(seen) != 3 || !seen[0] || seen[1] || seen[2] != (table == "pending_stop_notices") {
				t.Fatalf("unexpected stop/run retries %v", seen)
			}
		})
	}
}
