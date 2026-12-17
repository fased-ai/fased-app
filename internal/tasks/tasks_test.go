package tasks

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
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

func TestTasksStandaloneHybridKillAndSwarm(t *testing.T) {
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
	swarm, err := eng.CreateSwarm(ctx, SwarmRequest{
		Name:          "Research Swarm",
		GoalDomain:    GoalResearch,
		GoalObjective: "Analyze SOL catalyst",
		ScheduleKind:  ScheduleOnce,
		Children: []SwarmChildSpec{
			{Name: "News Scout", PersonaID: "news_sentinel", ExecMode: ExecAI},
			{Name: "Skeptic Review", PersonaID: "skeptic", ExecMode: ExecAI, DependsOn: []int{0}},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	if len(swarm.Children) != 2 || len(swarm.Edges) != 2 {
		t.Fatalf("expected 2 children & 2 edges, got %d/%d", len(swarm.Children), len(swarm.Edges))
	}

	if _, err := eng.Activate(ctx, swarm.RootTask.ID); err != nil {
		t.Fatalf("Activate swarm root: %v", err)
	}
	killed, err := eng.KillAll(ctx, "test emergency stop", "owner")
	if err != nil {
		t.Fatalf("KillAll: %v", err)
	}
	if len(killed) == 0 {
		t.Fatal("expected at least 1 active/paused task killed")
	}
	if _, err := eng.Activate(ctx, swarm.RootTask.ID); err == nil {
		t.Fatal("expected Activate to fail while kill switch active")
	}
}

func TestEmitEventSubSecondPushCooldownAndKillSwitch(t *testing.T) {
	ctx := context.Background()
	var triggered atomic.Int64
	doneCh := make(chan string, 8)
	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
		Now:     time.Now,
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
	if n := eng.EmitEvent(ctx, "trade.fill", `{"venue":"kraken"}`); n != 1 {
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
	if n := eng.EmitEvent(ctx, "market.tick", `{}`); n != 0 {
		t.Fatalf("expected 0 dispatches while killed, got %d", n)
	}
	eng.ClearKill()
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
		if got := sqliteFileURIFromSlash(tc.slashPath, tc.rawQuery); got != tc.want {
			t.Fatalf("sqliteFileURIFromSlash(%q, %q) = %q, want %q", tc.slashPath, tc.rawQuery, got, tc.want)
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
	if n := eng.EmitEvent(ctx, "market.tick", `{}`); n != 0 {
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
	eng.EmitEvent(ctx, "market.tick", `{}`)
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
	eng.EmitEvent(ctx, "market.tick", `{}`)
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
	if n := eng.EmitEvent(ctx, "market.candle", `{}`); n != 1 {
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
	eng.EmitEvent(ctx, "market.tick", `{}`)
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
	var domainCalls int
	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
		Now:     time.Now,
		IsMacroBlackout: func(_ context.Context, windowMin int) (bool, string) {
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

	run, err := eng.RunTaskNow(ctx, task.ID, RunInput{TriggerSource: "scheduler"})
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
	run2, err := eng.RunTaskNow(ctx, task.ID, RunInput{TriggerSource: "scheduler"})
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
