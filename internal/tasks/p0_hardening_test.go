package tasks

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestEngineStopCancelsLongRunningReflectHookImmediately(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
		DomainRunner: func(_ context.Context, _ Task, _ RunInput) (RunOutput, error) {
			return RunOutput{Status: "completed", DecisionSummary: "ok"}, nil
		},
		ReflectHook: func(ctx context.Context, _ Task, _ TaskRun) {
			select {
			case started <- struct{}{}:
			default:
			}
			<-ctx.Done()
			select {
			case canceled <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Store().Close()

	tk, err := eng.CreateTask(context.Background(), Task{
		Name:             "Reflect Cancel Test",
		GoalDomain:       GoalMonitoring,
		GoalObjective:    "Verify Stop cancels reflect hook",
		ScheduleKind:     ScheduleInterval, // Three runs are required to trigger reflection.
		ScheduleSpec:     ScheduleSpec{IntervalSec: 300},
		ExecMode:         ExecStandalone,
		ApprovalPolicy:   ApprovalAuto,
		Status:           StatusActive,
		ReflectionPolicy: ReflectionPolicy{Enabled: true, CadenceRuns: 3},
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	for i := 0; i < 3; i++ {
		if _, err := eng.RunTaskNow(context.Background(), tk.ID, RunInput{TriggerSource: "manual"}); err != nil {
			t.Fatalf("RunTaskNow #%d: %v", i+1, err)
		}
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("reflectHook never started")
	}

	t0 := time.Now()
	eng.Stop()
	if elapsed := time.Since(t0); elapsed > 2*time.Second {
		t.Fatalf("Engine.Stop() hung for %v waiting on reflectHook", elapsed)
	}
	select {
	case <-canceled:
	default:
		t.Fatal("expected reflectHook context to be cancelled by Engine.Stop()")
	}
}

func TestRunTaskNowFailsClosedOnRiskCapDBError(t *testing.T) {
	t.Parallel()
	eng, err := NewEngine(Config{
		ReadPaperExposure: flatPaperExposure(time.Now),
		DataDir:           t.TempDir(),
		DomainRunner: func(_ context.Context, _ Task, _ RunInput) (RunOutput, error) {
			t.Error("DomainRunner must NOT execute when risk cap check fails")
			return RunOutput{Status: "completed"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Store().Close()

	tk, err := eng.CreateTask(context.Background(), Task{
		Name:           "Fail-Closed Cap Test",
		GoalDomain:     GoalTrading,
		GoalObjective:  "Enforce daily loss cap fail-closed",
		ScheduleKind:   ScheduleOnce,
		ExecMode:       ExecStandalone,
		ApprovalPolicy: ApprovalAuto,
		Status:         StatusActive,
		Constraints:    TaskConstraints{DailyLossCapUSD: 100},
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	// Simulate SQLite schema/table failure on task_runs while tasks table still loads.
	if _, err := eng.Store().db.Exec(`DROP TABLE task_runs`); err != nil {
		t.Fatalf("drop task_runs: %v", err)
	}
	_, err = eng.RunTaskNow(context.Background(), tk.ID, RunInput{TriggerSource: "manual"})
	if err == nil || !strings.Contains(err.Error(), "fail-closed") {
		t.Fatalf("expected fail-closed risk cap error when task_runs query fails, got %v", err)
	}
}

func TestRetentionPreservesTaskCaps(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now },
		DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
			t.Error("dispatched through an exhausted cap")
			return RunOutput{}, nil
		},
	}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(ctx, Task{Name: "Capped", GoalDomain: GoalMonitoring, Status: StatusActive,
		ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, Constraints: TaskConstraints{MaxSpendUSD: 1}})
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range []TaskRun{{ID: "cost", CostMicroUSD: 1000000}, {ID: "loss", PnLMicroUSD: -500000}, {ID: "old"}, {ID: "latest"}} {
		r.TaskID, r.TriggerSource, r.Status = task.ID, "manual", "completed"
		r.StartedAt = now.Unix() - 4 + int64(i)
		r.FinishedAt = r.StartedAt
		if _, err := e.store.RecordRun(ctx, r, 0); err != nil {
			t.Fatal(err)
		}
		if err := e.store.acknowledgeNotice(ctx, task.ID, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := e.store.PruneRetention(ctx, 1, 0); err != nil || n != 1 {
		t.Errorf("pruned %d receipts, want only old telemetry: %v", n, err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if cost, err := e.store.CumulativeCostMicroUSD(ctx, task.ID); err != nil || cost != 1000000 {
		t.Error("cost after reopen", cost, err)
	}
	if loss, err := e.store.DailyLossMicroUSD(ctx, task.ID, now.Unix()-3600); err != nil || loss != 500000 {
		t.Error("loss after reopen", loss, err)
	}
	if _, err := e.RunTaskNow(ctx, task.ID, RunInput{}); err == nil || !strings.Contains(err.Error(), "max spend cap reached") {
		t.Error("spending limit after reopen", err)
	}
}

func TestSameSecondStaleSpendAdmission(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1900000000, 0)
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(ctx, Task{Name: "Stale", GoalDomain: GoalMonitoring, Status: StatusActive,
		ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, Constraints: TaskConstraints{MaxSpendUSD: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.checkRunRisk(ctx, task, now, false); err != nil {
		t.Fatal(err)
	}
	// Another caller finishes between the preflight and the write transaction.
	if _, err = e.store.RecordRun(ctx, TaskRun{ID: "paid", TaskID: task.ID, Status: "completed", TriggerSource: "manual",
		StartedAt: now.Unix(), FinishedAt: now.Unix(), CostMicroUSD: 1000000}, 0); err != nil {
		t.Fatal(err)
	}
	if id, err := e.store.admitTrigger(ctx, task, "", 0, "", "manual"); err == nil || id != "" {
		t.Error("stale spend check authorized a second run", id, err)
	}
}

func TestTaskRunnerPanicQuarantinesOnlyAffectedTask(t *testing.T) {
	for _, mode := range []ExecMode{ExecStandalone, ExecHybrid, ExecAI} {
		t.Run(string(mode), func(t *testing.T) {
			ctx := t.Context()
			calls := 0
			cfg := Config{DataDir: t.TempDir(),
				DomainRunner: func(_ context.Context, task Task, _ RunInput) (RunOutput, error) {
					if task.Name == "Healthy" {
						return RunOutput{}, nil
					}
					if mode == ExecStandalone {
						calls++
						panic("private payload")
					}
					return RunOutput{CostMicroUSD: 4, RequestGovernor: true}, nil
				},
				AIGovernor: func(context.Context, Task, []TaskPersona, []TaskSkill, RunOutput, RunInput) (RunOutput, error) {
					calls++
					panic("private payload")
				},
			}
			e, err := NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			task, err := e.CreateTask(ctx, Task{Name: "Interrupted", GoalDomain: GoalMonitoring, Status: StatusActive, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 60}, ExecMode: mode})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if recover() != nil {
					t.Fatal("runner panic escaped")
				}
			}()
			run, err := e.RunTaskNow(ctx, task.ID, RunInput{})
			if err == nil || strings.Contains(err.Error(), "private") || run.Status != "uncertain" || run.ID == "" || calls != 1 {
				t.Fatal(run, err, calls)
			}
			if mode == ExecHybrid && run.CostMicroUSD != 4 {
				t.Fatal("lost known usage", run)
			}
			other, err := e.CreateTask(ctx, Task{Name: "Healthy", GoalDomain: GoalMonitoring, Status: StatusActive, ScheduleKind: ScheduleOnce, ExecMode: ExecStandalone})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.RunTaskNow(ctx, other.ID, RunInput{}); err != nil {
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
			current, err := e.GetTask(ctx, task.ID)
			if err != nil || current.Status != StatusPaused || current.NextRunAt != 0 || current.ErrorCount != 1 || current.LastError != run.Error {
				t.Fatal(current.Status, current.LastError, err)
			}
			runs, err := e.ListRuns(ctx, task.ID, 3)
			if err != nil || len(runs) != 1 || runs[0].ID != run.ID || runs[0].Status != "uncertain" || strings.Contains(runs[0].Error, "private") {
				t.Fatal(runs, err)
			}
			if _, err = e.RunTaskNow(ctx, task.ID, RunInput{}); err == nil || calls != 1 {
				t.Fatal("replayed uncertain task")
			}
		})
	}
}

func TestTaskHookPanicLeavesCommittedReceipt(t *testing.T) {
	ctx := t.Context()
	hook := func(context.Context, Task, TaskRun) { panic("private destination") }
	e, err := NewEngine(Config{DataDir: t.TempDir(), NotifyHook: hook, ReflectHook: hook,
		DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
			return RunOutput{SignalEmitted: true}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(ctx, Task{Name: "Hooks", GoalDomain: GoalMonitoring, Status: StatusActive, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecStandalone, ExecutionBinding: ExecutionBinding{NotificationChannels: []string{"in_app"}}, ReflectionPolicy: ReflectionPolicy{Enabled: true, CadenceRuns: 3}})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		run, err := e.RunTaskNow(ctx, task.ID, RunInput{})
		if err != nil || run.Status != "completed" {
			t.Fatal(run, err)
		}
	}
	e.Stop()
	logs, err := e.store.ListLogs(ctx, task.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, l := range logs {
		if strings.Contains(l.Message, "private") {
			t.Fatal("exposed hook panic")
		}
		if l.Level == "error" && l.RunID != "" {
			count[l.Stage]++
		}
	}
	if count["notify"] != 3 || count["reflect"] != 1 {
		t.Fatal(count)
	}
	runs, err := e.store.ListRuns(ctx, task.ID, 10)
	if err != nil || len(runs) != 3 {
		t.Fatal(runs, err)
	}
}

func TestTaskStopProbeRecovery(t *testing.T) {
	ctx := t.Context()
	calls := 0
	unavailable := false
	e, err := NewEngine(Config{DataDir: t.TempDir(), IsKillActive: func(context.Context) bool {
		if unavailable {
			panic("private control details")
		}
		return false
	}, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) { calls++; return RunOutput{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Scheduled", GoalDomain: GoalMonitoring, ExecMode: ExecStandalone, Status: StatusActive, ScheduleKind: ScheduleOnce})
	if err != nil {
		t.Fatal(err)
	}
	unavailable = true
	e.Tick(ctx)
	if rows, err := e.ListRuns(ctx, job.ID, 1); err != nil || len(rows) != 0 {
		t.Fatal("claimed despite unavailable control", err)
	}
	unavailable = false
	e.Tick(ctx)
	e.wg.Wait()
	if calls != 1 {
		t.Fatalf("scheduled effects after recovery: %d", calls)
	}
}

func TestStaleSpendPauseLeavesReplacementActive(t *testing.T) {
	ctx := t.Context()
	e, old := paidTaskEngine(t, t.TempDir(), nil)
	if _, err := e.store.RecordRun(ctx, TaskRun{TaskID: old.ID, Status: "completed", CostMicroUSD: 100}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Pause(ctx, old.ID, "review"); err != nil {
		t.Fatal(err)
	}
	fresh, err := e.Activate(ctx, old.ID)
	if err != nil || fresh.PolicyHash == old.PolicyHash {
		t.Fatal("missing replacement grant", err)
	}
	if err = e.checkRunRisk(ctx, old, e.now(), true); err == nil {
		t.Fatal("allowed exhausted grant")
	}
	got, err := e.GetTask(ctx, old.ID)
	if err != nil || got.Status != StatusActive || got.PolicyHash != fresh.PolicyHash {
		t.Error("stale check paused replacement", got.Status, err)
	}
	if lessons, err := e.store.ListLessons(ctx, old.ID, 10); err != nil || len(lessons) != 0 {
		t.Error("false pause lesson", len(lessons), err)
	}
	if err = e.checkRunRisk(ctx, fresh, e.now(), true); err == nil {
		t.Fatal("replacement bypassed cumulative cap")
	}
	if got, err = e.GetTask(ctx, old.ID); err != nil || got.Status != StatusPaused {
		t.Fatal("current deployment did not pause", got.Status, err)
	}
}

func TestRiskReaderPanicStopsOnlyCurrentAttempt(t *testing.T) {
	for _, mode := range []string{"exposure", "reduce_size", "switch_regime", "pause"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			clock := func() time.Time { return time.Unix(1900000000, 0) }
			broken := true
			calls := 0
			e, err := NewEngine(Config{DataDir: t.TempDir(), Now: clock,
				ReadPaperExposure: func(c context.Context, id string) (PaperExposure, error) {
					if broken && mode == "exposure" {
						panic("private exposure")
					}
					return flatPaperExposure(clock)(c, id)
				},
				IsMacroWindow: func(context.Context, int, int, []string) (bool, string) {
					if broken {
						panic("private calendar")
					}
					return false, ""
				},
				DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) { calls++; return RunOutput{}, nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			c := TaskConstraints{DailyLossCapUSD: 10}
			if mode != "exposure" {
				c.MacroGuard = &MacroGuardConfig{Enabled: true, Action: mode}
			}
			job, err := e.CreateTask(ctx, Task{Name: "Guarded", GoalDomain: GoalTrading, Status: StatusActive, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 60}, ExecMode: ExecStandalone, Constraints: c})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if recover() != nil {
					t.Error("reader panic escaped")
				}
			}()
			run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
			if err == nil || strings.Contains(err.Error(), "private") || calls != 0 {
				t.Fatal("unsafe reader failure", calls)
			}
			rows, err := e.ListRuns(ctx, job.ID, 3)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "exposure" {
				if len(rows) != 0 {
					t.Fatal("claimed before exposure check")
				}
			} else if len(rows) != 1 || rows[0].ID != run.ID || rows[0].Status != "failed" || rows[0].Error == "" || strings.Contains(rows[0].Error+rows[0].DecisionSummary, "private") {
				t.Fatal("missing safe failure receipt")
			}
			broken = false
			if _, err = e.RunTaskNow(ctx, job.ID, RunInput{}); err != nil || calls != 1 {
				t.Fatal("healthy read failed", calls, err)
			}
		})
	}
}

func TestHybridTerminalResultStopsGovernor(t *testing.T) {
	const payload = `{"context":{"pendingOrder":{"approvalId":"reviewed"}}}`
	for _, status := range []string{"pending_approval", "skipped", "failed", "uncertain"} {
		t.Run(status, func(t *testing.T) {
			ctx := t.Context()
			calls := 0
			e, err := NewEngine(Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
				return RunOutput{Status: status, CostMicroUSD: 7, RequestGovernor: true, ResultJSON: payload}, nil
			}, AIGovernor: func(context.Context, Task, []TaskPersona, []TaskSkill, RunOutput, RunInput) (RunOutput, error) {
				calls++
				return RunOutput{CostMicroUSD: 13, ResultJSON: `{"context":{}}`}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			job, err := e.CreateTask(ctx, Task{Name: "Terminal", GoalDomain: GoalMonitoring, Status: StatusActive, ExecMode: ExecHybrid, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 60}})
			if err != nil {
				t.Fatal(err)
			}
			run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
			if err != nil || run.Status != status || calls != 0 || run.CostMicroUSD != 7 || run.ResultJSON != payload {
				t.Fatalf("governor calls=%d cost=%d status=%s err=%v", calls, run.CostMicroUSD, run.Status, err)
			}
			rows, err := e.ListRuns(ctx, job.ID, 1)
			if err != nil || len(rows) != 1 || rows[0].CostMicroUSD != 7 || status == "pending_approval" && rows[0].PendingApprovalID() != "reviewed" {
				t.Fatal("lost receipt", err)
			}
		})
	}
}

func TestHybridMergePreservesExactValues(t *testing.T) {
	defer func() {
		if recover() != nil {
			t.Error("null result interrupted receipt")
		}
	}()
	if got := mergeResultJSON(`{"id":9007199254740993}`, `{"ok":true}`); got != `{"id":9007199254740993,"ok":true}` {
		t.Error("changed receipt identity", got)
	}
	if got := mergeResultJSON("null", `{"ok":true}`); got != `{"ok":true}` {
		t.Error("lost governor output", got)
	}
}

func TestDailyLossSparseReceipts(t *testing.T) {
	ctx := t.Context()
	now := func() time.Time { return time.Unix(1900000000, 0) }
	calls := 0
	cfg := Config{DataDir: t.TempDir(), Now: now, ReadPaperExposure: flatPaperExposure(now), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls++
		return RunOutput{Status: "completed"}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(ctx, Task{Name: "Loss cap", GoalDomain: GoalTrading, Status: StatusActive, ExecMode: ExecStandalone, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, Constraints: TaskConstraints{DailyLossCapUSD: 10}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.ExecContext(ctx, `WITH RECURSIVE seq(n) AS (
 SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<1024)
 INSERT INTO task_runs(id,task_id,trigger_source,exec_mode,status,started_at,pnl_microusd)
 SELECT 'row-'||n,?,'manual','standalone','completed',?+n,
 CASE n WHEN 1 THEN -41 WHEN 2 THEN -37 WHEN 3 THEN 999 ELSE 0 END FROM seq`, task.ID, now().Unix()-1024); err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.ExecContext(ctx, "DROP INDEX IF EXISTS idx_task_runs_loss"); err != nil {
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
	for offset, want := range map[int64]int64{1023: 78, 1022: 37, 1021: 0} {
		if loss, err := e.DailyLossMicroUSD(ctx, task.ID, now().Unix()-offset); err != nil || loss != want {
			t.Fatalf("loss %d want %d: %v", loss, want, err)
		}
	}
	var a, b, c int
	var plan string
	if err = e.store.db.QueryRowContext(ctx, "EXPLAIN QUERY PLAN "+taskLossSQL, task.ID, 0).Scan(&a, &b, &c, &plan); err != nil {
		t.Fatal(err)
	}
	t.Log(plan)
	if !strings.Contains(plan, "COVERING INDEX idx_task_runs_loss") {
		t.Error("scanned non-loss history")
	}
	for _, bad := range []any{int64(-1 << 63), int64(-1<<63 + 1), 0.5, "private payload"} {
		if _, err = e.store.db.ExecContext(ctx, "UPDATE task_runs SET pnl_microusd=? WHERE id='row-1024'", bad); err != nil {
			t.Fatal(err)
		}
		if _, err = e.DailyLossMicroUSD(ctx, task.ID, 0); err == nil || strings.Contains(err.Error(), "private") {
			t.Errorf("invalid %T receipt did not fail safely", bad)
		}
	}
	if _, err = e.RunTaskNow(ctx, task.ID, RunInput{}); err == nil || calls != 0 {
		t.Fatal("invalid receipt allowed dispatch", err, calls)
	}
}

// A calendar reader may return a normal answer long after cancellation.
// Stop must drain that reader without starting a runner or a notice, and
// the next generation may only act on a fresh request.
func TestStopDrainsLateCalendar(t *testing.T) {
	for _, active := range []bool{false, true} {
		status := StatusDraft
		if active {
			status = StatusActive
		}
		t.Run(string(status), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			calls, notices, reads := 0, 0, 0
			e, err := NewEngine(Config{DataDir: t.TempDir(), IsMacroWindow: func(c context.Context, _ int, _ int, _ []string) (bool, string) {
				reads++
				if reads == 1 {
					close(entered)
					<-c.Done()
					close(canceled)
					select {
					case <-release:
					case <-ctx.Done():
					}
					return active, "late calendar result"
				}
				return false, ""
			}, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
				calls++
				return RunOutput{Status: "completed"}, nil
			},
				NotifyHook: func(context.Context, Task, TaskRun) { notices++ }})
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			defer e.Close()
			defer cancel()
			job, err := e.CreateTask(ctx, Task{Name: "Calendar", GoalDomain: GoalNews, Status: status, ExecMode: ExecStandalone, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "news.fast"}, Constraints: TaskConstraints{MacroBlackoutMin: 5}})
			if err != nil {
				t.Fatal(err)
			}
			e.HasActiveTasks(ctx) // Exclude the startup index read from the worker count.
			e.Start(ctx)
			done := make(chan error, 1)
			go func() { _, err := e.RunTaskNow(ctx, job.ID, RunInput{TriggerSource: "manual"}); done <- err }()
			wait := func(ch <-chan struct{}) {
				t.Helper()
				select {
				case <-ch:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			wait(entered)
			stopped := make(chan struct{})
			go func() { e.Stop(); close(stopped) }()
			wait(canceled)
			if state, active := e.WorkerStatus(); state != "draining" || active != 1 {
				t.Errorf("blocked calendar status = %s/%d", state, active)
			}
			if _, err = e.RunTaskNow(ctx, job.ID, RunInput{}); err == nil {
				t.Error("admitted during drain")
			}
			restarted := make(chan struct{})
			go func() { e.Start(ctx); close(restarted) }()
			select {
			case <-stopped:
				t.Error("stop returned while calendar blocked")
			case <-restarted:
				t.Error("restart overtook drain")
			default:
			}
			close(release)
			wait(stopped)
			wait(restarted)
			if err = <-done; !errors.Is(err, context.Canceled) || calls != 0 || notices != 0 {
				t.Fatalf("late answer: err=%v runner=%d notices=%d", err, calls, notices)
			}
			rows, err := e.ListRuns(ctx, job.ID, 2)
			if err != nil || active && (len(rows) != 1 || rows[0].Status != "skipped") || !active && len(rows) != 0 {
				t.Fatalf("unexpected receipts: %+v %v", rows, err)
			}
			if run, err := e.RunTaskNow(ctx, job.ID, RunInput{}); err != nil || run.Status != "completed" || calls != 1 || reads != 2 {
				t.Fatal("fresh request", run.Status, calls, reads, err)
			}
		})
	}
}

func TestWorkerStatusDuringDrain(t *testing.T) {
	check := func(e *Engine, want string, count int) {
		t.Helper()
		state, active := e.WorkerStatus()
		if state != want || active != count {
			t.Fatalf("worker status = %s/%d, want %s/%d", state, active, want, count)
		}
	}
	check(nil, "unavailable", 0)
	check(&Engine{}, "unavailable", 0)
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	check(e, "idle", 0)
	e.HasActiveTasks(ctx) // Complete the initial index read before sampling.
	release := make(chan struct{})
	canceled := make(chan struct{}, 2)
	for n := 1; n <= 2; n++ {
		if !e.spawnTracked(func(parent context.Context) {
			<-parent.Done()
			canceled <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
		}) {
			t.Fatal("tracked work rejected")
		}
		check(e, "running", n)
	}
	lifetime, stop := context.WithCancel(ctx)
	e.Start(lifetime)
	stop()
	for range 2 {
		select {
		case <-canceled:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	check(e, "draining", 2)
	close(release)
	e.Stop()
	check(e, "stopped", 0)
	e.Start(ctx)
	check(e, "running", 0)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e.Start(ctx)
	check(e, "stopped", 0)
}

func TestStopContextSharedDrain(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	calls := 0
	e, err := NewEngine(Config{DataDir: t.TempDir(), DomainRunner: func(run context.Context, _ Task, _ RunInput) (RunOutput, error) {
		calls++
		if calls == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return RunOutput{Status: "failed"}, run.Err()
		}
		return RunOutput{Status: "completed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	defer cancel()
	job, err := e.CreateTask(ctx, Task{Name: "Bounded stop", GoalDomain: GoalMonitoring, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "news.fast"}, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	e.HasActiveTasks(ctx)
	e.Start(ctx)
	done := make(chan error, 1)
	go func() { _, err := e.RunTaskNow(ctx, job.ID, RunInput{TriggerSource: "manual"}); done <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	expired, expire := context.WithCancel(ctx)
	expire()
	if err := e.StopContext(expired); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := e.RunTaskNow(ctx, job.ID, RunInput{}); err == nil {
		t.Fatal("admitted after timeout")
	}
	restart := make(chan struct{})
	go func() { e.Start(ctx); close(restart) }()
	wait, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stop()
	if err := e.StopContext(wait); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("retry: %v", err)
	}
	shared := e.beginDrain()
	for range 32 {
		if err := e.StopContext(expired); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	if e.beginDrain() != shared {
		t.Fatal("retries replaced the active drain")
	}
	if state, n := e.WorkerStatus(); state != "draining" || n != 1 {
		t.Fatal(state, n)
	}
	select {
	case <-restart:
		t.Fatal("restart overtook drain")
	default:
	}
	close(release)
	select {
	case <-restart:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("late run: %v", err)
	}
	if err := e.StopContext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.StopContext(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := e.Store().ListRuns(ctx, job.ID, 3)
	if err != nil || len(rows) != 1 || rows[0].Status != "failed" || calls != 1 {
		t.Fatal("unexpected replay", rows, err, calls)
	}
}

func TestWorkerStatusStalledScopes(t *testing.T) {
	var elapsed atomic.Int64
	now := func() time.Time { return time.Unix(1800000000, elapsed.Load()) }
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: now, DomainRunner: func(run context.Context, _ Task, _ RunInput) (RunOutput, error) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-release:
			return RunOutput{Status: "completed"}, nil
		case <-run.Done():
			return RunOutput{Status: "failed"}, run.Err()
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	check := func(want string, count int) {
		t.Helper()
		state, active := e.WorkerStatus()
		if state != want || active != count {
			t.Errorf("at %s got %s/%d, want %s/%d", time.Duration(elapsed.Load()), state, active, want, count)
		}
	}
	job, err := e.CreateTask(ctx, Task{Name: "Slow observation", GoalDomain: GoalMonitoring, Status: StatusDraft, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "news.fast"}})
	if err != nil {
		t.Fatal(err)
	}
	e.HasActiveTasks(ctx)
	elapsed.Add(int64(time.Hour))
	check("idle", 0)
	e.Start(ctx)
	elapsed.Add(int64(time.Hour))
	check("running", 0)
	done := make(chan error, 1)
	go func() { _, err := e.RunTaskNow(ctx, job.ID, RunInput{TriggerSource: "manual"}); done <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	elapsed.Add(int64(5 * time.Minute))
	check("running", 1)
	// Two scopes with identical timestamps must remain distinct.
	_, finish, err := e.workContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := e.workContext(ctx)
	if err != nil {
		finish()
		t.Fatal(err)
	}
	elapsed.Add(1)
	check("stalled", 3)
	other()
	check("stalled", 2)
	close(release)
	err = <-done
	check("running", 1)
	finish()
	check("running", 0)
	if err != nil || calls.Load() != 1 {
		t.Fatal("unexpected retry or failure", calls.Load(), err)
	}

	if !e.spawnTracked(func(parent context.Context) { <-parent.Done(); <-ctx.Done() }) {
		t.Fatal("callback rejected")
	}
	elapsed.Add(int64(6 * time.Minute))
	check("stalled", 1)
	expired, expire := context.WithCancel(ctx)
	expire()
	if err = e.StopContext(expired); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	check("draining", 1)
	cancel()
	e.Stop()
	check("stopped", 0)
}

func TestSchedulerUnexpectedExit(t *testing.T) {
	for _, fault := range []string{"exit", "probe", "panic"} {
		t.Run(fault, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var armed, failClock atomic.Bool
			var calls atomic.Int32
			var maintenance sync.RWMutex
			ticking := make(chan struct{}, 1)
			e, err := NewEngine(Config{DataDir: t.TempDir(), Maintenance: &maintenance,
				Now: func() time.Time {
					if failClock.Swap(false) {
						if fault == "panic" {
							panic("private clock failure")
						}
						runtime.Goexit()
					}
					return time.Now()
				},
				IsKillActive: func(context.Context) bool {
					if armed.Swap(false) {
						if fault == "probe" {
							runtime.Goexit()
						}
						failClock.Store(true)
					} else {
						select {
						case ticking <- struct{}{}:
						default:
						}
					}
					return false
				},
				DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
					calls.Add(1)
					return RunOutput{Status: "completed"}, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			job, err := e.CreateTask(ctx, Task{Name: "Monitor", GoalDomain: GoalMonitoring, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.tick"}, Constraints: TaskConstraints{ExpiresAt: time.Now().Add(time.Hour).Unix()}, Status: StatusActive})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.RunTaskNow(ctx, job.ID, RunInput{TriggerSource: "manual"}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ticking:
			default:
			}
			armed.Store(true)
			e.Start(ctx)
			exited := make(chan struct{})
			go func() { e.wg.Wait(); close(exited) }()
			select {
			case <-exited:
			case <-ctx.Done():
				t.Fatal("scheduler did not release admission")
			}
			if state, n := e.WorkerStatus(); state != "stopped" || n != 0 {
				t.Errorf("unexpected scheduler exit reported %s/%d", state, n)
			}
			if !maintenance.TryLock() {
				t.Fatal("leaked maintenance reader")
			}
			maintenance.Unlock()
			if _, err = e.RunTaskNow(ctx, job.ID, RunInput{TriggerSource: "manual"}); err == nil {
				t.Error("accepted work after scheduler exit")
			}
			if t.Failed() {
				return
			}
			e.Start(ctx)
			select {
			case <-ticking:
			case <-ctx.Done():
				t.Fatal("explicit restart did not tick")
			}
			e.Stop()
			runs, err := e.Store().ListRuns(ctx, job.ID, 3)
			if err != nil || len(runs) != 1 || calls.Load() != 1 {
				t.Fatal("unexpected replay", runs, err, calls.Load())
			}
		})
	}
}
