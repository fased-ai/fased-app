package tasks

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/permissions"
)

func TestTaskSpendCapUsesDecimalMicros(t *testing.T) {
	ctx := t.Context()
	calls := 0
	e, err := NewEngine(Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls++
		return RunOutput{CostMicroUSD: 1}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task := Task{Name: "Micros", GoalDomain: GoalMonitoring, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 60}, ExecMode: ExecStandalone, Status: StatusActive}
	for _, limit := range []float64{math.NaN(), math.Inf(1), 1e15, 0.0000009} {
		invalid := task
		invalid.Constraints.MaxSpendUSD = limit
		if NormalizeAndValidate(&invalid) == nil {
			t.Errorf("accepted invalid cap %g", limit)
		}
	}
	task.Constraints.MaxSpendUSD = 0.000249
	task, err = e.CreateTask(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Store().RecordRun(ctx, TaskRun{TaskID: task.ID, Status: "completed", CostMicroUSD: 248}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = e.RunTaskNow(ctx, task.ID, RunInput{}); err != nil || calls != 1 {
		t.Fatalf("last micro unavailable: %d calls, %v", calls, err)
	}
	if _, err = e.RunTaskNow(ctx, task.ID, RunInput{}); err == nil || calls != 1 {
		t.Fatal("spent past limit")
	}
}

func TestTaskSpendRejectsNegativeHistory(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "History", GoalDomain: GoalMonitoring, ScheduleKind: ScheduleOnce, ExecMode: ExecStandalone, Constraints: TaskConstraints{MaxSpendUSD: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Store().RecordRun(ctx, TaskRun{TaskID: job.ID, Status: "completed", CostMicroUSD: -1}, 0); err == nil {
		t.Error("negative charge created credit")
	}
	if _, err = e.Store().RecordRun(ctx, TaskRun{ID: "positive", TaskID: job.ID, Status: "completed", CostMicroUSD: 5}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.Exec("UPDATE task_runs SET cost_microusd=-1 WHERE id='positive'"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Store().CumulativeCostMicroUSD(ctx, job.ID); err == nil {
		t.Error("accepted damaged cost history")
	}
	if _, err = e.RunTaskNow(ctx, job.ID, RunInput{}); err == nil {
		t.Error("ran with damaged cost history")
	}
}

func paidTaskEngine(t *testing.T, dir string, runner DomainRunner) (*Engine, Task) {
	t.Helper()
	e, err := NewEngine(Config{DataDir: dir, DomainRunner: runner})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	job, err := e.CreateTask(t.Context(), Task{Name: "Budget", GoalDomain: GoalMonitoring, ExecMode: ExecStandalone, Status: StatusActive, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 60}, Constraints: TaskConstraints{MaxSpendUSD: 0.0001}})
	if err != nil {
		t.Fatal(err)
	}
	return e, job
}

func TestTaskPaidAttemptRace(t *testing.T) {
	var e *Engine
	var job Task
	e, job = paidTaskEngine(t, t.TempDir(), func(ctx context.Context, task Task, input RunInput) (RunOutput, error) {
		if _, err := permissions.ReservePaidAttempt(ctx, 0); err == nil {
			t.Error("accepted unpriced attempt")
		}
		results := make(chan func(int64, bool) error, 100)
		for range 100 {
			go func() {
				finish, err := permissions.ReservePaidAttempt(ctx, 100)
				if err == nil && finish == nil {
					t.Error("missing callback")
				}
				results <- finish
			}()
		}
		var admitted []func(int64, bool) error
		for range 100 {
			if finish := <-results; finish != nil {
				admitted = append(admitted, finish)
			}
		}
		if len(admitted) != 1 {
			t.Errorf("admitted %d attempts", len(admitted))
			return RunOutput{}, errors.New("admission failure")
		}
		if n, err := e.Store().CumulativeCostMicroUSD(ctx, task.ID); err != nil || n != 100 {
			t.Error("missing durable hold", n, err)
		}
		if err := admitted[0](35, true); err != nil {
			t.Error(err)
		}
		_ = admitted[0](0, true)
		if _, err := permissions.ReservePaidAttempt(ctx, 66); err == nil {
			t.Error("duplicate refund")
		}
		next, err := permissions.ReservePaidAttempt(ctx, 65)
		if err != nil || next == nil {
			return RunOutput{}, errors.New("refund unavailable")
		}
		return RunOutput{CostMicroUSD: 100}, next(65, true)
	})
	run, err := e.RunTaskNow(t.Context(), job.ID, RunInput{})
	if err != nil || run.CostMicroUSD != 100 {
		t.Fatal(run.CostMicroUSD, err)
	}
	if n, err := e.Store().CumulativeCostMicroUSD(t.Context(), job.ID); err != nil || n != 100 {
		t.Fatal("double charge", n, err)
	}
	if _, err = e.RunTaskNow(t.Context(), job.ID, RunInput{}); err == nil {
		t.Fatal("reused exhausted budget")
	}
}

func TestTaskPaidAttemptSettlement(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		actual, reported, want int64
		confirmed, uncertain   bool
	}{
		{"provider refused", 0, 0, 0, true, false},
		{"usage returned", 35, 35, 35, true, false},
		{"failed fallback", 35, 0, 35, true, false},
		{"unknown", 0, 0, 70, false, true},
		{"negative", -1, 0, 70, true, true},
		{"overrun", 115, 0, 115, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, job := paidTaskEngine(t, t.TempDir(), func(ctx context.Context, _ Task, _ RunInput) (RunOutput, error) {
				finish, err := permissions.ReservePaidAttempt(ctx, 70)
				if err != nil || finish == nil {
					return RunOutput{}, errors.New("missing hold")
				}
				err = finish(tc.actual, tc.confirmed)
				if (err != nil) != tc.uncertain {
					t.Error("settlement", err)
				}
				if tc.uncertain {
					if _, err = permissions.ReservePaidAttempt(context.WithoutCancel(ctx), 1); err == nil {
						t.Error("fallback after uncertain charge")
					}
				}
				return RunOutput{CostMicroUSD: tc.reported}, nil
			})
			run, err := e.RunTaskNow(t.Context(), job.ID, RunInput{})
			if (err != nil) != tc.uncertain || (run.Status == "uncertain") != tc.uncertain || run.CostMicroUSD != tc.want {
				t.Fatal(run.Status, run.CostMicroUSD, err)
			}
			if n, err := e.store.CumulativeCostMicroUSD(t.Context(), job.ID); err != nil || n != tc.want {
				t.Fatal(n, err)
			}
		})
	}
}

func TestTaskPaidAttemptRecovery(t *testing.T) {
	for _, mode := range []string{"interrupted", "receipt fault", "outstanding", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			var late func(int64, bool) error
			calls := 0
			runner := func(c context.Context, _ Task, _ RunInput) (RunOutput, error) {
				calls++
				first, err := permissions.ReservePaidAttempt(c, 50)
				if err != nil || first == nil {
					t.Fatal(err)
				}
				if err = first(20, true); err != nil {
					t.Fatal(err)
				}
				late, err = permissions.ReservePaidAttempt(c, 70)
				if err != nil || late == nil {
					t.Fatal(err)
				}
				switch mode {
				case "interrupted":
					panic("sensitive")
				case "cancelled":
					if err = late(0, false); err == nil || c.Err() == nil {
						t.Error("unknown attempt did not stop")
					}
				case "receipt fault":
					if err = late(15, true); err != nil {
						t.Fatal(err)
					}
				}
				return RunOutput{CostMicroUSD: 20}, nil
			}
			e, job := paidTaskEngine(t, dir, runner)
			want := int64(90)
			if mode == "receipt fault" {
				want = 35
				if _, err := e.store.db.Exec("CREATE TRIGGER fault BEFORE INSERT ON task_runs WHEN NEW.status='completed' BEGIN SELECT RAISE(ABORT,'fault'); END"); err != nil {
					t.Fatal(err)
				}
			}
			run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
			if err == nil || run.Status != "uncertain" || run.CostMicroUSD != want {
				t.Fatal(run, err)
			}
			if mode == "outstanding" && late(0, true) == nil {
				t.Fatal("late callback cleared receipt")
			}
			if _, err := e.store.PruneRetention(ctx, 1, 1); err != nil {
				t.Fatal(err)
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := NewEngine(Config{DataDir: dir, DomainRunner: runner})
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if n, err := reopened.store.CumulativeCostMicroUSD(ctx, job.ID); err != nil || n != want {
				t.Fatal(n, err)
			}
			runs, err := reopened.ListRuns(ctx, job.ID, 3)
			if err != nil || len(runs) != 1 || runs[0].Status != "uncertain" || runs[0].ID != run.ID {
				t.Fatal(runs, err)
			}
			if _, err = reopened.RunTaskNow(ctx, job.ID, RunInput{}); err == nil || calls != 1 {
				t.Fatal("re-dispatched")
			}
		})
	}
}

func TestTaskPaidAttemptRevoked(t *testing.T) {
	var e *Engine
	var job Task
	e, job = paidTaskEngine(t, t.TempDir(), func(c context.Context, task Task, _ RunInput) (RunOutput, error) {
		finish, err := permissions.ReservePaidAttempt(c, 60)
		if err != nil || finish == nil {
			t.Fatal(err)
		}
		if _, err = e.Pause(t.Context(), task.ID, "owner"); err != nil {
			t.Fatal(err)
		}
		if err = finish(13, true); err != nil {
			t.Fatal(err)
		}
		if _, err = permissions.ReservePaidAttempt(context.WithoutCancel(c), 10); err == nil {
			t.Fatal("revoked fallback admitted")
		}
		return RunOutput{CostMicroUSD: 13}, nil
	})
	_, _ = e.RunTaskNow(t.Context(), job.ID, RunInput{})
	if n, err := e.store.CumulativeCostMicroUSD(t.Context(), job.ID); err != nil || n != 13 {
		t.Fatal(n, err)
	}
}

func TestTaskPaidAttemptFault(t *testing.T) {
	for _, failAt := range []string{"reservation", "settlement"} {
		t.Run(failAt, func(t *testing.T) {
			var e *Engine
			var job Task
			e, job = paidTaskEngine(t, t.TempDir(), func(c context.Context, task Task, _ RunInput) (RunOutput, error) {
				finish, err := permissions.ReservePaidAttempt(c, 60)
				if failAt == "reservation" {
					if err == nil || finish != nil {
						t.Fatal("admitted without hold")
					}
					return RunOutput{}, err
				}
				if err != nil || finish == nil {
					t.Fatal(err)
				}
				if err = finish(13, true); err == nil {
					t.Fatal("lost settlement")
				}
				return RunOutput{CostMicroUSD: 13}, nil
			})
			cond := "NEW.cost_microusd=60"
			if failAt == "settlement" {
				cond = "NEW.cost_microusd=13"
			}
			if _, err := e.store.db.Exec("CREATE TRIGGER fault BEFORE UPDATE OF cost_microusd ON task_runs WHEN " + cond + " BEGIN SELECT RAISE(ABORT,'fault'); END"); err != nil {
				t.Fatal(err)
			}
			run, err := e.RunTaskNow(t.Context(), job.ID, RunInput{})
			if err == nil {
				t.Fatal("missing error")
			}
			if failAt == "settlement" && (run.Status != "uncertain" || run.CostMicroUSD != 60) {
				t.Fatal(run)
			}
			if failAt == "reservation" && run.CostMicroUSD != 0 {
				t.Fatal("billed before dispatch")
			}
		})
	}
}

func TestTaskPaidAttemptPriorHistoryAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e, job := paidTaskEngine(t, t.TempDir(), func(c context.Context, task Task, _ RunInput) (RunOutput, error) {
		if _, err := permissions.ReservePaidAttempt(c, 71); err == nil {
			t.Fatal("ignored earlier charge")
		}
		finish, err := permissions.ReservePaidAttempt(c, 70)
		if err != nil || finish == nil {
			t.Fatal(err)
		}
		cancel()
		if err := finish(29, true); err != nil {
			t.Fatal(err)
		}
		if _, err = permissions.ReservePaidAttempt(context.WithoutCancel(c), 1); err == nil {
			t.Fatal("detached fallback after cancellation")
		}
		return RunOutput{}, context.Canceled
	})
	if _, err := e.store.RecordRun(ctx, TaskRun{TaskID: job.ID, Status: "completed", CostMicroUSD: 30}, 0); err != nil {
		t.Fatal(err)
	}
	run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
	if err == nil || run.CostMicroUSD != 29 {
		t.Fatal(run, err)
	}
	if total, err := e.store.CumulativeCostMicroUSD(t.Context(), job.ID); err != nil || total != 59 {
		t.Fatal(total, err)
	}
}

// Simulate losing the process after provider admission, before its callback
// or recordRun. No runner unwinds here, so only the SQLite snapshot survives.
func TestTaskPaidCrashQuarantine(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	e, job := paidTaskEngine(t, dir, nil)
	id, err := e.store.admitTrigger(ctx, job, "", 0, "", "manual")
	if err != nil || id == "" {
		t.Fatal(id, err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	b := runBudget{engine: e, task: job, runID: id, limit: 100, runCtx: runCtx, cancel: cancel}
	first, err := b.reserve(ctx, 40)
	if err != nil {
		t.Fatal(err)
	}
	if err = first(17, true); err != nil {
		t.Fatal(err)
	}
	if _, err = b.reserve(ctx, 60); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		reopened, err := NewEngine(Config{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		defer reopened.Close()
		current, err := reopened.GetTask(ctx, job.ID)
		if err != nil || current.Status != StatusPaused || current.NextRunAt != 0 || current.LastError == "" || reopened.HasActiveTasks(ctx) {
			t.Fatalf("paid admission left scheduled after restart: %s, next=%d, %v", current.Status, current.NextRunAt, err)
		}
		if _, err = reopened.store.PruneRetention(ctx, 1, 1); err != nil {
			t.Fatal(err)
		}
		runs, err := reopened.ListRuns(ctx, job.ID, 2)
		if err != nil || len(runs) != 1 || runs[0].ID != id || runs[0].CostMicroUSD != 77 || runs[0].Status != "uncertain" {
			t.Fatal(runs, err)
		}
		if err = reopened.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTaskPaidOverrunSettlementFault(t *testing.T) {
	ctx := t.Context()
	e, job := paidTaskEngine(t, t.TempDir(), func(c context.Context, _ Task, _ RunInput) (RunOutput, error) {
		first, err := permissions.ReservePaidAttempt(c, 60)
		if err != nil {
			t.Fatal(err)
		}
		second, err := permissions.ReservePaidAttempt(c, 40)
		if err != nil {
			t.Fatal(err)
		}
		if first(110, true) == nil || c.Err() == nil {
			t.Fatal("missing overrun stop")
		}
		// The other already-dispatched attempt is still allowed to settle.
		if err = second(7, true); err != nil {
			t.Fatal(err)
		}
		return RunOutput{}, errors.New("provider stopped")
	})
	if _, err := e.store.db.Exec("CREATE TRIGGER reject_overrun BEFORE UPDATE OF cost_microusd ON task_runs WHEN NEW.cost_microusd=150 BEGIN SELECT RAISE(ABORT,'fault'); END"); err != nil {
		t.Fatal(err)
	}
	run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
	if err == nil || run.Status != "uncertain" || run.CostMicroUSD != 117 {
		t.Fatal(run.Status, run.CostMicroUSD, err)
	}
	if n, err := e.store.CumulativeCostMicroUSD(ctx, job.ID); err != nil || n != 117 {
		t.Fatal(n, err)
	}
}

func TestTaskPaidRevokeKeepsUncertainty(t *testing.T) {
	ctx := t.Context()
	var e *Engine
	var err error
	e, err = NewEngine(Config{DataDir: t.TempDir(), ResearchTarget: testLocalTarget, DomainRunner: func(_ context.Context, job Task, _ RunInput) (RunOutput, error) {
		if _, err := e.Pause(ctx, job.ID, "revoked"); err != nil {
			t.Fatal(err)
		}
		return RunOutput{Status: "uncertain", CostMicroUSD: 75, ResultJSON: "private", DecisionSummary: "private"}, errors.New("private")
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job := grantReview(t, e, grantDraft(t, e))
	run, err := e.RunTaskNow(ctx, job.ID, due(job))
	if !errors.Is(err, errRunReplaced) || run.Status != "uncertain" || run.CostMicroUSD != 75 || run.ResultJSON != "" || run.DecisionSummary != "" || run.Error == "private" {
		t.Fatal("unexpected revoked result", run.Status, run.CostMicroUSD, err)
	}
	rows, err := e.ListRuns(ctx, job.ID, 2)
	if err != nil || len(rows) != 1 || rows[0].CostMicroUSD != 75 || rows[0].Status != "uncertain" || rows[0].ResultJSON != "" || rows[0].DecisionSummary != "" || rows[0].Error == "private" {
		t.Fatal("revocation lost uncertainty or published output", err)
	}
}

func TestTaskPaidOverrunAndReceiptFault(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	calls := 0
	e, job := paidTaskEngine(t, dir, func(c context.Context, _ Task, _ RunInput) (RunOutput, error) {
		calls++
		first, err := permissions.ReservePaidAttempt(c, 60)
		if err != nil {
			t.Fatal(err)
		}
		second, err := permissions.ReservePaidAttempt(c, 40)
		if err != nil {
			t.Fatal(err)
		}
		if first(110, true) == nil {
			t.Fatal("overrun allowed")
		}
		if err = second(7, true); err != nil {
			t.Fatal(err)
		}
		return RunOutput{}, errors.New("interrupted")
	})
	if _, err := e.store.db.Exec(`
CREATE TRIGGER reject_first BEFORE UPDATE OF cost_microusd ON task_runs WHEN NEW.cost_microusd=150 BEGIN SELECT RAISE(ABORT,'settlement'); END;
CREATE TRIGGER reject_final BEFORE INSERT ON task_runs WHEN NEW.cost_microusd>0 BEGIN SELECT RAISE(ABORT,'receipt'); END;`); err != nil {
		t.Fatal(err)
	}
	run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
	if err == nil || run.Status != "uncertain" || run.CostMicroUSD != 117 {
		t.Fatal(run.Status, run.CostMicroUSD, err)
	}
	current, err := e.GetTask(ctx, job.ID)
	if err != nil || current.Status != StatusPaused || current.NextRunAt != 0 {
		t.Error("still scheduled", current.Status, err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewEngine(Config{DataDir: dir, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) { calls++; return RunOutput{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	runs, err := reopened.ListRuns(ctx, job.ID, 3)
	if err != nil || len(runs) != 1 || runs[0].ID != run.ID || runs[0].CostMicroUSD != 117 || runs[0].Status != "uncertain" {
		t.Fatal("lost paid receipt", runs, err)
	}
	if _, err = reopened.RunTaskNow(ctx, job.ID, RunInput{}); err == nil || calls != 1 {
		t.Fatal("replayed work")
	}
}

func TestTaskPaidStopDuringGrantCheck(t *testing.T) {
	for _, mode := range []string{"stop", "cancel", "panic"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var e *Engine
			called := false
			e, job := paidTaskEngine(t, t.TempDir(), func(c context.Context, _ Task, _ RunInput) (RunOutput, error) {
				finish, err := permissions.ReservePaidAttempt(context.WithValue(context.WithoutCancel(c), paidProbeKey{}, true), 60)
				called = true
				if finish != nil || err == nil {
					t.Error("issued paid attempt after interruption")
				}
				return RunOutput{}, err
			})
			e.isKillActive = func(c context.Context) bool {
				// Arm only inside the provider's detached admission check.
				if _, ok := c.Deadline(); !ok && c.Value(paidProbeKey{}) != nil {
					switch mode {
					case "stop":
						e.killed.Store(true)
					case "cancel":
						cancel()
					case "panic":
						panic("private stop probe")
					}
				}
				return false
			}
			run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
			if err == nil || !called || run.CostMicroUSD != 0 {
				t.Fatalf("blocked=%t returned=%t cost=%d", err != nil, called, run.CostMicroUSD)
			}
		})
	}
}

type paidProbeKey struct{}

func TestTaskSpendSparseHistory(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	e, job := paidTaskEngine(t, dir, nil)
	_, err := e.store.db.ExecContext(ctx, `WITH RECURSIVE seq(n) AS (
 SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<1000)
 INSERT INTO task_runs(id,task_id,trigger_source,exec_mode,status,started_at,cost_microusd)
 SELECT 'fixture-'||n,?,'manual','standalone',CASE WHEN n=2 THEN 'uncertain' ELSE 'completed' END,
 n,CASE n WHEN 1 THEN 13 WHEN 2 THEN 60 ELSE 0 END FROM seq`, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise index creation on an existing database, including a hold.
	if _, err = e.store.db.ExecContext(ctx, "DROP INDEX idx_task_runs_spend"); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewEngine(Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	s := reopened.store
	if total, err := s.CumulativeCostMicroUSD(ctx, job.ID); err != nil || total != 73 {
		t.Fatal("lost charge or hold", total, err)
	}
	var a, b, c int
	var detail string
	if err = s.db.QueryRowContext(ctx, "EXPLAIN QUERY PLAN "+taskCostSQL, job.ID).Scan(&a, &b, &c, &detail); err != nil {
		t.Fatal(err)
	}
	t.Log(detail)
	if !strings.Contains(detail, "COVERING INDEX idx_task_runs_spend") {
		t.Error("scanning zero-cost receipts")
	}
	plan, err := s.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+unresolvedPaidSQL, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	var indexed, aggregate, running bool
	for plan.Next() {
		if err = plan.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, "SEARCH task_runs USING COVERING INDEX idx_task_runs_uncertain") {
			indexed = true
		}
		if strings.Contains(detail, "idx_task_runs_running") {
			running = true
		}
		if strings.Contains(detail, "COVERING INDEX idx_task_runs_spend") {
			aggregate = true
		}
		t.Log(detail)
	}
	if err = plan.Err(); err != nil || !indexed || !aggregate || !running {
		t.Fatal("missing indexed quarantine lookup", err)
	}
	var rows int
	if err = s.db.QueryRowContext(ctx, "SELECT count(*) FROM task_runs WHERE task_id=? AND "+spendReceipt, job.ID).Scan(&rows); err != nil || rows != 2 {
		t.Fatal("expected two indexed charges", rows, err)
	}
	for _, damaged := range []any{"bad", 0.25, -1, int64(math.MaxInt64)} {
		if _, err = s.db.ExecContext(ctx, "UPDATE task_runs SET cost_microusd=? WHERE id='fixture-3'", damaged); err != nil {
			t.Fatal(err)
		}
		if _, err = s.CumulativeCostMicroUSD(ctx, job.ID); err == nil {
			t.Error("accepted invalid or overflowing history", damaged)
		}
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE task_runs SET cost_microusd=0 WHERE id IN ('fixture-2','fixture-3')"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.CumulativeCostMicroUSD(ctx, job.ID); err != nil || n != 13 {
		t.Fatal("stale total after confirmed release", n, err)
	}
}

func TestPaidReceiptAcrossReplacement(t *testing.T) {
	for _, mode := range []string{"unknown", "cap removed", "ignored receipt", "confirmed"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			var e *Engine
			var original Task
			calls := 0
			runner := func(c context.Context, job Task, _ RunInput) (RunOutput, error) {
				calls++
				if calls != 1 {
					return RunOutput{}, errors.New("redispatched")
				}
				finish, err := permissions.ReservePaidAttempt(c, 80)
				if err != nil || finish == nil {
					t.Fatal(err)
				}
				job.ScheduleSpec.IntervalSec = 120
				if mode == "cap removed" {
					job.Constraints.MaxSpendUSD = 0
				}
				edited, err := e.store.UpdateTask(ctx, job)
				if err != nil || edited.Status != StatusDraft || edited.ActiveRevision == job.ActiveRevision {
					t.Fatal("edit", err)
				}
				if next, err := permissions.ReservePaidAttempt(context.WithoutCancel(c), 10); err == nil || next != nil {
					t.Fatal("fallback accepted after edit")
				}
				if mode == "confirmed" {
					if err = finish(17, true); err != nil {
						t.Fatal(err)
					}
					return RunOutput{CostMicroUSD: 17}, nil
				}
				if err = finish(0, false); err == nil {
					t.Fatal("unknown released")
				}
				return RunOutput{}, err
			}
			e, original = paidTaskEngine(t, dir, runner)
			if mode == "ignored receipt" {
				if _, err := e.store.db.Exec(`CREATE TRIGGER ignore_receipt BEFORE INSERT ON task_runs WHEN NEW.cost_microusd>0 BEGIN SELECT RAISE(IGNORE); END`); err != nil {
					t.Fatal(err)
				}
			}
			run, err := e.RunTaskNow(ctx, original.ID, RunInput{})
			if err == nil || run.ID == "" {
				t.Fatal("replacement result", err)
			}
			want := int64(80)
			if mode == "confirmed" {
				want = 17
			}
			check := func() {
				t.Helper()
				n, err := e.store.CumulativeCostMicroUSD(ctx, original.ID)
				if err != nil || n != want {
					t.Fatalf("balance %d want %d: %v", n, want, err)
				}
				rows, err := e.ListRuns(ctx, original.ID, 5)
				if err != nil || len(rows) != 1 || rows[0].ID != run.ID || rows[0].RevisionVersion != original.ActiveRevision || rows[0].CostMicroUSD != want {
					t.Fatal("original receipt missing", err)
				}
				if mode != "confirmed" && rows[0].Status != "uncertain" {
					t.Fatal("lost uncertainty")
				}
			}
			check()
			rev, err := e.store.CreateRevision(ctx, TaskRevision{TaskID: original.ID, SnapshotJSON: `{"intervalSec":180}`})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err = e.SelectRevision(ctx, original.ID, rev.ID, false); err != nil {
				t.Fatal(err)
			}
			if _, _, err = e.SelectRevision(ctx, original.ID, "", true); err != nil {
				t.Fatal(err)
			}
			if _, err = e.store.PruneRetention(ctx, 1, 1); err != nil {
				t.Fatal(err)
			}
			check()
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = NewEngine(Config{DataDir: dir, DomainRunner: runner})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			check()
			if mode == "confirmed" {
				if _, err = e.Activate(ctx, original.ID); err != nil {
					t.Fatal("settled task blocked", err)
				}
				return
			}
			if err = e.store.DeleteTask(ctx, original.ID); err == nil {
				t.Fatal("deleted unresolved evidence")
			}
			if _, err = e.RunTaskNow(ctx, original.ID, RunInput{}); !errors.Is(err, errSpendUnknown) || calls != 1 {
				t.Error("draft replay", calls, err)
			}
			if _, err = e.Activate(ctx, original.ID); !errors.Is(err, errSpendUnknown) {
				t.Error("replacement activation", err)
			}
			check()
		})
	}
}

// Model a database left by an earlier version that allowed a fresh grant
// while an older deployment still had an interrupted paid admission.
func TestPaidReplacementColdRecovery(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	e, old := paidTaskEngine(t, dir, nil)
	if _, err := e.Pause(ctx, old.ID, "review"); err != nil {
		t.Fatal(err)
	}
	fresh, err := e.Activate(ctx, old.ID)
	if err != nil || fresh.PolicyHash == old.PolicyHash {
		t.Fatal("replacement", err)
	}
	// New activations now reject an interruption even before cost is known.
	// Seed the previous deployment's receipt directly to model legacy ordering.
	const id = "prior-grant"
	if _, err = e.store.db.Exec(`INSERT INTO task_runs(id,task_id,trigger_source,exec_mode,status,started_at,action_taken,cost_microusd,deployment_policy,revision_version)
 VALUES(?,?,'manual',?,'uncertain',?,'run_admitted',61,?,?)`, id, old.ID, old.ExecMode, old.CreatedAt, old.PolicyHash, old.ActiveRevision); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	got, err := e.GetTask(ctx, old.ID)
	if err != nil || got.Status != StatusPaused || got.NextRunAt != 0 || got.PolicyHash != fresh.PolicyHash || e.HasActiveTasks(ctx) {
		t.Error("replacement still scheduled or overwritten", got.Status, err)
	}
	if changed, err := e.store.blockUnsent(ctx, old.ID, id); err != nil || changed {
		t.Error("stale cleanup released paid admission", err)
	}
	if n, err := e.store.CumulativeCostMicroUSD(ctx, old.ID); err != nil || n != 61 {
		t.Fatal(n, err)
	}
	if err = e.store.DeleteTask(ctx, old.ID); err == nil {
		t.Error("unresolved receipt deleted")
	}
}

func TestPaidIgnoredAdmission(t *testing.T) {
	calls := 0
	e, job := paidTaskEngine(t, t.TempDir(), func(context.Context, Task, RunInput) (RunOutput, error) { calls++; return RunOutput{}, nil })
	if _, err := e.store.db.Exec(`CREATE TRIGGER no_admission BEFORE INSERT ON task_runs WHEN NEW.action_taken='run_admitted' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if run, err := e.RunTaskNow(t.Context(), job.ID, RunInput{}); err == nil || run.ID != "" || calls != 0 {
		t.Fatal("ran without receipt", calls, err)
	}
}

func TestPaidDamagedHistoryRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		cost         any
	}{
		{"negative", "completed", -1},
		{"fraction", "failed", 0.25},
		{"text", "completed", "unknown"},
		{"blob", "completed", []byte("0")},
		{"running zero", "running", 0},
		{"uncertain zero", "uncertain", 0},
		{"valid zero", "completed", 0},
		{"settled", "completed", 17},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			e, job := paidTaskEngine(t, dir, nil)
			_, err := e.store.db.Exec(`INSERT INTO task_runs(id,task_id,trigger_source,exec_mode,status,started_at,cost_microusd)
 VALUES('prior',?1,'manual','standalone',?2,1,?3),('recent',?1,'manual','standalone','completed',2,0)`, job.ID, tc.status, tc.cost)
			if err != nil {
				t.Fatal(err)
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = NewEngine(Config{DataDir: dir})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if _, err = e.store.PruneRetention(ctx, 1, 0); err != nil {
				t.Fatal(err)
			}
			if tc.name == "valid zero" || tc.name == "settled" {
				if err = e.DeleteTask(ctx, job.ID); err != nil {
					t.Fatal("valid history blocked", err)
				}
				return
			}
			if tc.status == "completed" || tc.status == "failed" {
				current, err := e.GetTask(ctx, job.ID)
				if err != nil {
					t.Fatal(err)
				}
				if current.Status != StatusPaused || current.NextRunAt != 0 {
					t.Error("damaged charge still scheduled")
				}
				current.Constraints.MaxSpendUSD = 0
				current.Status = StatusDraft
				if _, err = e.store.UpdateTask(ctx, current); err != nil {
					t.Fatal(err)
				}
				if _, err = e.RunTaskNow(ctx, job.ID, RunInput{}); !errors.Is(err, errSpendUnknown) {
					t.Error("draft bypassed damaged charge", err)
				}
				if _, err = e.Activate(ctx, job.ID); !errors.Is(err, errSpendUnknown) {
					t.Error("activation bypassed damaged charge", err)
				}
			}
			if err = e.DeleteTask(ctx, job.ID); err == nil {
				t.Error("unresolved task deleted")
			}
			var intact bool
			if err = e.store.db.QueryRow(`SELECT status=? AND cost_microusd IS ? AND typeof(cost_microusd)=typeof(?) FROM task_runs WHERE task_id=? AND id='prior'`, tc.status, tc.cost, tc.cost, job.ID).Scan(&intact); err != nil || !intact {
				t.Error("original evidence lost", err)
			}
		})
	}
}

func TestPaidDamagedAdmissionReplacement(t *testing.T) {
	ctx := t.Context()
	e, job := paidTaskEngine(t, t.TempDir(), nil)
	id, err := e.store.admitTrigger(ctx, job, "", 0, "", "manual")
	if err != nil || id == "" {
		t.Fatal(err)
	}
	for _, cost := range []any{-1, 0.25, "unknown"} {
		if _, err = e.store.db.Exec("UPDATE task_runs SET cost_microusd=? WHERE id=?", cost, id); err != nil {
			t.Fatal(err)
		}
		run := TaskRun{ID: id, TaskID: job.ID, TriggerSource: "manual", Status: "completed", CostMicroUSD: 19}
		if _, err = e.store.recordRun(ctx, run, 0, true, &job); err == nil {
			t.Fatal("damaged admission overwritten", cost)
		}
		var intact bool
		if err = e.store.db.QueryRow("SELECT status='uncertain' AND cost_microusd IS ? FROM task_runs WHERE id=?", cost, id).Scan(&intact); err != nil || !intact {
			t.Fatal("damaged evidence lost", err)
		}
	}
}

func TestPaidOverflowCannotBeDeleted(t *testing.T) {
	ctx := t.Context()
	e, job := paidTaskEngine(t, t.TempDir(), nil)
	if _, err := e.store.db.Exec(`INSERT INTO task_runs(id,task_id,trigger_source,exec_mode,status,started_at,cost_microusd)
 VALUES('prior',?1,'manual','standalone','completed',1,?2),('recent',?1,'manual','standalone','completed',2,1)`, job.ID, int64(math.MaxInt64)); err != nil {
		t.Fatal(err)
	}
	if err := e.store.checkPaidHold(ctx, job.ID, false); !errors.Is(err, errSpendUnknown) {
		t.Fatal("overflow released", err)
	}
	if err := e.DeleteTask(ctx, job.ID); !errors.Is(err, errSpendUnknown) {
		t.Fatal("overflow deleted", err)
	}
	if rows, err := e.ListRuns(ctx, job.ID, 3); err != nil || len(rows) != 2 {
		t.Fatal("lost overflowing history", err)
	}
}

// Older backups can contain only the run identity, mode and state. A zero
// amount is not evidence that the provider never received the request.
func TestLegacyTaskChargeQuarantine(t *testing.T) {
	for _, tc := range []struct {
		status, mode, action string
		cost                 int64
	}{
		{"running", "ai", "", 0},
		{"running", "hybrid", "", 41},
		{"uncertain", "ai", "", 0},
		{"uncertain", "hybrid", "schedule_admitted", 0},
		{"uncertain", "standalone", "", 0},
		{"uncertain", "standalone", "", 17},
	} {
		t.Run(tc.status+"/"+tc.mode+"/"+tc.action, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			e, job := paidTaskEngine(t, dir, nil)
			if _, err := e.store.db.Exec(`INSERT INTO task_runs(id,task_id,trigger_source,exec_mode,status,action_taken,started_at,cost_microusd)
 VALUES('legacy',?1,'scheduler',?2,?3,?4,1,?5),('recent',?1,'manual','standalone','completed','',2,0)`, job.ID, tc.mode, tc.status, tc.action, tc.cost); err != nil {
				t.Fatal(err)
			}
			if _, err := e.store.PruneRetention(ctx, 1, 1); err != nil {
				t.Fatal(err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			calls := 0
			cfg := Config{DataDir: dir, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) { calls++; return RunOutput{}, nil }}
			e, err := NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			current, err := e.GetTask(ctx, job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if current.Status != StatusPaused || current.NextRunAt != 0 || e.HasActiveTasks(ctx) {
				t.Error("legacy run left scheduled")
			}
			if _, err = e.RunTaskNow(ctx, job.ID, RunInput{}); err == nil || calls != 0 {
				t.Error("replayed on restart", calls, err)
			}
			if _, err = e.Activate(ctx, job.ID); !errors.Is(err, errSpendUnknown) {
				t.Error("replacement grant issued", err)
			}
			current, err = e.GetTask(ctx, job.ID)
			if err != nil {
				t.Fatal(err)
			}
			current.Constraints.MaxSpendUSD = 0
			current.Status = StatusDraft
			if _, err = e.store.UpdateTask(ctx, current); err != nil {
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
			if _, err = e.RunTaskNow(ctx, job.ID, RunInput{}); !errors.Is(err, errSpendUnknown) || calls != 0 {
				t.Error("edited draft replayed", calls, err)
			}
			if _, err = e.Activate(ctx, job.ID); !errors.Is(err, errSpendUnknown) {
				t.Error("edited activation", err)
			}
			if err = e.DeleteTask(ctx, job.ID); err == nil {
				t.Error("deleted interrupted run")
			}
			var intact bool
			if err = e.store.db.QueryRow(`SELECT status=? AND exec_mode=? AND action_taken=? AND cost_microusd=? AND deployment_policy='' FROM task_runs WHERE id='legacy'`, tc.status, tc.mode, tc.action, tc.cost).Scan(&intact); err != nil || !intact {
				t.Error("receipt rewritten", err)
			}
			if n, err := e.DailyLossMicroUSD(ctx, job.ID, 0); err != nil || n != 0 {
				t.Error("invented loss", n, err)
			}
			if n, err := e.store.CumulativeCostMicroUSD(ctx, job.ID); err != nil || n != tc.cost {
				t.Error("changed charge", n, err)
			}
		})
	}
}

func TestTaskZeroUnknownAfterRunner(t *testing.T) {
	for _, state := range []string{"uncertain", "completed"} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			e, job := paidTaskEngine(t, t.TempDir(), func(context.Context, Task, RunInput) (RunOutput, error) { return RunOutput{Status: state}, nil })
			run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
			if run.Status != state || run.CostMicroUSD != 0 {
				t.Fatal("runner result", run.Status, err)
			}
			if _, err = e.Pause(ctx, job.ID, "review"); err != nil {
				t.Fatal(err)
			}
			_, err = e.Activate(ctx, job.ID)
			if state == "completed" && err != nil || state == "uncertain" && !errors.Is(err, errSpendUnknown) {
				t.Fatal("zero cost confused with settlement", err)
			}
		})
	}
}

func TestInterruptedResearchEvidence(t *testing.T) {
	for _, mode := range []string{"missing action", "missing claim", "wrong owner", "wrong interval", "conflicting daily", "duplicate receipt", "cleanup"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			now := time.Unix(1900000000, 0)
			cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, ResearchTarget: testLocalTarget}
			e, err := NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			job := grantReview(t, e, grantDraft(t, e))
			id, err := e.store.admitTrigger(ctx, job, "schedule:"+job.PolicyHash, job.NextRunAt, "", "scheduler")
			if err != nil || id == "" {
				t.Fatal(err)
			}
			switch mode {
			case "missing action":
				_, err = e.store.db.Exec("UPDATE task_runs SET action_taken='' WHERE id=?", id)
			case "missing claim":
				_, err = e.store.db.Exec("DELETE FROM task_signal_dedupe WHERE task_id='@research'")
			case "wrong owner":
				_, err = e.store.db.Exec("UPDATE task_signal_dedupe SET task_id='another' WHERE node_id LIKE '@source:schedule:%'")
			case "wrong interval":
				_, err = e.store.db.Exec("UPDATE task_signal_dedupe SET bar_time=bar_time-1 WHERE node_id LIKE '@source:schedule:%'")
			case "conflicting daily":
				_, err = e.store.db.Exec(`INSERT INTO task_signal_dedupe SELECT task_id,node_id,bar_time,signal_kind||'bad',claimed_at FROM task_signal_dedupe WHERE task_id='@research'`)
			case "duplicate receipt":
				_, err = e.store.db.Exec(`INSERT INTO task_runs(id,task_id,trigger_source,exec_mode,status,started_at,action_taken,deployment_policy)
 SELECT 'duplicate',task_id,trigger_source,exec_mode,status,started_at,action_taken,deployment_policy FROM task_runs WHERE id=?`, id)
			case "cleanup":
				now = now.Add(31 * 24 * time.Hour)
				_, err = e.store.ClaimTaskSignal(ctx, job.ID, "tick", 1, "close")
				now = now.Add(-31 * 24 * time.Hour)
			}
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
			review, _, err := e.ReviewControl(ctx, Control{TaskID: job.ID, Action: "activate"})
			if err != nil {
				t.Fatal(err)
			}
			fresh, err := e.ActivateReviewed(ctx, review)
			if mode != "cleanup" {
				if !errors.Is(err, errSpendUnknown) {
					t.Fatal("ambiguous research receipt treated as free", err)
				}
				return
			}
			if err != nil || fresh.PolicyHash == job.PolicyHash {
				t.Fatal("lost reviewed research recovery", err)
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if current, err := e.GetTask(ctx, job.ID); err != nil || current.Status != StatusActive || current.PolicyHash != fresh.PolicyHash {
				t.Fatal("fresh research grant lost on restart", err)
			}
		})
	}
}

func TestPaidWriteReadback(t *testing.T) {
	for _, tc := range []struct {
		name, fault string
		want        int64
	}{
		{"reservation", "AFTER UPDATE OF cost_microusd ON task_runs WHEN NEW.cost_microusd=70 BEGIN UPDATE task_runs SET cost_microusd=0 WHERE id=NEW.id; END", 0},
		{"settlement", "AFTER UPDATE OF cost_microusd ON task_runs WHEN NEW.cost_microusd=23 BEGIN UPDATE task_runs SET cost_microusd=0 WHERE id=NEW.id; END", 70},
		{"deleted settlement", "AFTER UPDATE OF cost_microusd ON task_runs WHEN NEW.cost_microusd=23 BEGIN DELETE FROM task_runs WHERE id=NEW.id; END", 70},
		{"ignored settlement", "BEFORE UPDATE OF cost_microusd ON task_runs WHEN NEW.cost_microusd=23 BEGIN SELECT RAISE(IGNORE); END", 70},
		{"known", "AFTER INSERT ON task_runs WHEN NEW.cost_microusd>0 BEGIN UPDATE task_runs SET cost_microusd=0 WHERE id=NEW.id; END", 23},
		{"held", "AFTER INSERT ON task_runs WHEN NEW.cost_microusd>0 BEGIN UPDATE task_runs SET status='completed',cost_microusd=0 WHERE id=NEW.id; END", 70},
		{"late", "AFTER UPDATE OF run_count ON tasks BEGIN DELETE FROM task_runs WHERE task_id=NEW.id; END", 23},
		{"answer", "BEFORE INSERT ON task_runs WHEN NEW.cost_microusd>0 BEGIN SELECT RAISE(IGNORE); END", 35},
		{"answer and settlement", "BEFORE INSERT ON task_runs WHEN NEW.cost_microusd>0 BEGIN SELECT RAISE(IGNORE); END", 35},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			calls := 0
			runner := func(c context.Context, _ Task, _ RunInput) (RunOutput, error) {
				calls++
				if tc.name == "answer" {
					return RunOutput{CostMicroUSD: 35}, nil
				}
				finish, err := permissions.ReservePaidAttempt(c, 70)
				if tc.name == "reservation" {
					if err == nil || finish != nil {
						t.Error("permitted paid work without a durable reservation")
					}
					return RunOutput{}, err
				}
				if err != nil || finish == nil {
					t.Fatal(err)
				}
				if tc.name == "held" {
					return RunOutput{}, finish(0, false)
				}
				err = finish(23, true)
				if tc.want == 70 {
					if err == nil || c.Err() == nil {
						t.Error("accepted an unverified settlement")
					}
					if retry, retryErr := permissions.ReservePaidAttempt(context.WithoutCancel(c), 1); retryErr == nil || retry != nil {
						t.Error("allowed fallback")
					}
				} else if err != nil {
					t.Fatal(err)
				}
				if tc.name == "answer and settlement" {
					return RunOutput{CostMicroUSD: 35}, nil
				}
				return RunOutput{CostMicroUSD: 23}, err
			}
			e, job := paidTaskEngine(t, dir, runner)
			if _, err := e.store.db.Exec("CREATE TRIGGER fault " + tc.fault); err != nil {
				t.Fatal(err)
			}
			run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
			if tc.name == "reservation" {
				if err == nil || run.CostMicroUSD != 0 {
					t.Error("lost reservation not rejected", err)
				}
				return
			}
			if err == nil || run.Status != "uncertain" || run.CostMicroUSD != tc.want {
				t.Error("unverified result", run.Status, run.CostMicroUSD, err)
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = NewEngine(Config{DataDir: dir, DomainRunner: runner})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if n, err := e.store.CumulativeCostMicroUSD(ctx, job.ID); err != nil || n != tc.want {
				t.Errorf("cold balance %d want %d: %v", n, tc.want, err)
			}
			rows, err := e.ListRuns(ctx, job.ID, 2)
			if err != nil || len(rows) != 1 || rows[0].ID != run.ID || rows[0].Status != "uncertain" || rows[0].CostMicroUSD != tc.want {
				t.Fatal("original receipt lost", len(rows), err)
			}
			if _, err = e.RunTaskNow(ctx, job.ID, RunInput{}); err == nil || calls != 1 {
				t.Fatal("redispatch", calls, err)
			}
		})
	}
}

func TestUncappedPaidReceiptRecovery(t *testing.T) {
	ctx := t.Context()
	calls := 0
	cfg := Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls++
		return RunOutput{CostMicroUSD: 35}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Answer only", GoalDomain: GoalMonitoring, Status: StatusActive, ExecMode: ExecStandalone, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 60}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.Exec(`CREATE TRIGGER lost_answer BEFORE INSERT ON task_runs WHEN NEW.cost_microusd>0 BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
	if err == nil || run.Status != "uncertain" || run.CostMicroUSD != 35 {
		t.Fatal(run.Status, run.CostMicroUSD, err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if rows, err := e.ListRuns(ctx, job.ID, 2); err != nil || len(rows) != 1 || rows[0].ID != run.ID || rows[0].CostMicroUSD != 35 || rows[0].Status != "uncertain" {
		t.Fatal("known usage lost", err)
	}
	if _, err = e.RunTaskNow(ctx, job.ID, RunInput{}); err == nil || calls != 1 {
		t.Fatal("redispatch", calls, err)
	}
}

func TestPaidReceiptRepairFailure(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	calls := 0
	runner := func(c context.Context, _ Task, _ RunInput) (RunOutput, error) {
		calls++
		finish, err := permissions.ReservePaidAttempt(c, 70)
		if err != nil || finish == nil {
			t.Fatal(err)
		}
		if err = finish(115, true); err == nil {
			t.Fatal("overrun accepted")
		}
		return RunOutput{}, err
	}
	e, job := paidTaskEngine(t, dir, runner)
	_, err := e.store.db.Exec(`
 CREATE TRIGGER damage_increase AFTER UPDATE OF cost_microusd ON task_runs WHEN NEW.cost_microusd=115
 BEGIN UPDATE task_runs SET cost_microusd=0 WHERE id=NEW.id; END;
 CREATE TRIGGER ignore_final BEFORE INSERT ON task_runs WHEN NEW.cost_microusd>0 BEGIN SELECT RAISE(IGNORE); END;`)
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
	if err == nil || !strings.Contains(err.Error(), "charge increase could not be saved") || run.Status != "uncertain" || run.CostMicroUSD != 115 {
		t.Error("unreported repair failure", run.Status, run.CostMicroUSD, err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(Config{DataDir: dir, DomainRunner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if rows, err := e.ListRuns(ctx, job.ID, 2); err != nil || len(rows) != 1 || rows[0].ID != run.ID || rows[0].CostMicroUSD != 70 || rows[0].Status != "uncertain" {
		t.Fatal("original hold lost", err)
	}
	if _, err = e.Activate(ctx, job.ID); !errors.Is(err, errSpendUnknown) {
		t.Fatal("unverified grant", err)
	}
	if _, err = e.RunTaskNow(ctx, job.ID, RunInput{}); err == nil || calls != 1 {
		t.Fatal("replayed", calls, err)
	}
}

func TestPaidRecoveryPauseFault(t *testing.T) {
	for _, fault := range []struct{ name, sql string }{
		{"ignored", "BEFORE UPDATE OF status ON tasks WHEN NEW.status='paused' BEGIN SELECT RAISE(IGNORE); END"},
		{"reactivated", "AFTER UPDATE OF status ON tasks WHEN NEW.status='paused' BEGIN UPDATE tasks SET status='active',next_run_at=1 WHERE id=NEW.id; END"},
		{"diagnostic", "BEFORE UPDATE OF status ON tasks WHEN NEW.status='paused' BEGIN SELECT RAISE(IGNORE); END; CREATE TRIGGER corrupt_note AFTER UPDATE OF error ON task_runs BEGIN UPDATE task_runs SET cost_microusd=0 WHERE id=NEW.id; END"},
		{"erased", "AFTER UPDATE OF status ON tasks WHEN NEW.status='paused' BEGIN DELETE FROM task_runs WHERE task_id=NEW.id; END"},
	} {
		t.Run(fault.name, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			calls := 0
			runner := func(c context.Context, _ Task, _ RunInput) (RunOutput, error) {
				calls++
				finish, err := permissions.ReservePaidAttempt(c, 70)
				if err != nil || finish == nil {
					t.Fatal(err)
				}
				return RunOutput{}, finish(115, true)
			}
			e, job := paidTaskEngine(t, dir, runner)
			_, err := e.store.db.Exec(`CREATE TRIGGER reject_increase BEFORE UPDATE OF cost_microusd ON task_runs WHEN NEW.cost_microusd=115 BEGIN SELECT RAISE(IGNORE); END;
 CREATE TRIGGER reject_receipt BEFORE INSERT ON task_runs WHEN NEW.cost_microusd>0 BEGIN SELECT RAISE(IGNORE); END;
 CREATE TRIGGER corrupt_pause ` + fault.sql)
			if err != nil {
				t.Fatal(err)
			}
			run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
			if err == nil || !strings.Contains(err.Error(), "pause") || run.CostMicroUSD != 115 || run.Status != "uncertain" {
				t.Error("unreported pause failure", err)
			}
			if fault.name == "diagnostic" && (err == nil || !strings.Contains(err.Error(), "diagnostic not saved")) {
				t.Error("unreported diagnostic failure", err)
			}
			if _, retryErr := e.RunTaskNow(ctx, job.ID, RunInput{}); retryErr == nil || calls != 1 {
				t.Fatal("retried during pause failure", calls, retryErr)
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			cfg := Config{DataDir: dir, DomainRunner: runner}
			reopened, err := NewEngine(cfg)
			if err == nil {
				reopened.Close()
				t.Error("started despite failed quarantine")
			}
			// Remove only the injected fault, without opening the engine or changing receipts.
			store, err := NewStore(dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = store.db.Exec("DROP TRIGGER corrupt_pause"); err != nil {
				t.Fatal(err)
			}
			if err = store.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err = NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			got, err := reopened.GetTask(ctx, job.ID)
			if err != nil || got.Status != StatusPaused || got.NextRunAt != 0 || reopened.HasActiveTasks(ctx) {
				t.Error("stranded activation", got.Status, err)
			}
			rows, err := reopened.ListRuns(ctx, job.ID, 2)
			if err != nil || len(rows) != 1 || rows[0].ID != run.ID || rows[0].Status != "uncertain" || rows[0].CostMicroUSD != 70 {
				t.Fatal("lost original hold", err)
			}
			if fault.name == "diagnostic" {
				if rows[0].Error != "" {
					t.Error("changed original diagnostic")
				}
			} else if !strings.Contains(rows[0].Error, "115") || !strings.Contains(rows[0].Error, "70") {
				t.Error("reported increase no longer visible")
			}
			if _, err = reopened.Activate(ctx, job.ID); !errors.Is(err, errSpendUnknown) {
				t.Error("activation", err)
			}
			if _, err = reopened.RunTaskNow(ctx, job.ID, RunInput{}); err == nil || calls != 1 {
				t.Fatal("repeated attempt", calls, err)
			}
		})
	}
}

func TestPaidReceiptIdentityRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, damage, status string
		cost                 int
	}{
		{"missing owner", "task_id='missing'", "completed", 100},
		{"blank owner", "task_id=' '", "completed", 100},
		{"binary owner", "task_id=CAST(task_id AS BLOB)", "completed", 100},
		{"missing run", "id=NULL", "completed", 100},
		{"unknown", "task_id='missing'", "uncertain", 0},
		{"running", "task_id='missing'", "running", 0},
		{"free history", "task_id='missing'", "completed", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			e, job := paidTaskEngine(t, dir, nil)
			// Model a damaged backup on one isolated connection.
			conn, err := e.store.db.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if _, err = conn.ExecContext(ctx, `INSERT INTO task_runs(id,task_id,trigger_source,exec_mode,status,started_at,cost_microusd)
 VALUES('receipt',?,'manual','standalone',?,1,?)`, job.ID, tc.status, tc.cost); err != nil {
				t.Fatal(err)
			}
			if _, err = conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF; UPDATE task_runs SET "+tc.damage+" WHERE id='receipt'; PRAGMA foreign_keys=ON"); err != nil {
				t.Fatal(err)
			}
			conn.Close()
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			var cold *Engine
			if cold.RestartReady(ctx, dir) != (tc.name == "free history") {
				t.Error("incorrect cold readiness")
			}
			calls := 0
			reopened, err := NewEngine(Config{DataDir: dir, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) { calls++; return RunOutput{}, nil }})
			if reopened != nil {
				defer reopened.Close()
				_, _ = reopened.RunTaskNow(ctx, job.ID, RunInput{})
			}
			if tc.name == "free history" {
				if err != nil || calls != 1 {
					t.Fatal("unrelated free history blocked", err, calls)
				}
				return
			}
			if !errors.Is(err, errSpendUnknown) || calls != 0 {
				t.Errorf("accepted damaged evidence, startup %v, calls %d", err, calls)
			}
			s, err := NewStore(dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var n int
			if err = s.db.QueryRow("SELECT COUNT(*) FROM task_runs WHERE status=? AND cost_microusd=?", tc.status, tc.cost).Scan(&n); err != nil || n != 1 {
				t.Error("lost receipt", n, err)
			}
		})
	}
}

func TestResearchMissingReservationStopsDispatch(t *testing.T) {
	ctx := t.Context()
	calls := 0
	e, err := NewEngine(Config{DataDir: t.TempDir(), ResearchTarget: testLocalTarget, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls++
		return RunOutput{Status: "completed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job := grantReview(t, e, grantDraft(t, e))
	if _, err = e.store.db.Exec(`CREATE TRIGGER skip_daily BEFORE INSERT ON task_signal_dedupe WHEN NEW.task_id='@research' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = e.RunTaskNow(ctx, job.ID, due(job)); err == nil || calls != 0 {
		t.Fatal("dispatched without reservation", calls, err)
	}
	if _, err = e.store.db.Exec("DROP TRIGGER skip_daily"); err != nil {
		t.Fatal(err)
	}
	if r, err := e.RunTaskNow(ctx, job.ID, due(job)); err != nil || r.Status != "completed" || calls != 1 {
		t.Fatal("admission did not roll back", calls, r.Status, err)
	}
}

func TestReviewedResearchClaimLoss(t *testing.T) {
	for _, claim := range []string{"source", "daily", "diagnostic", "unmatched usage"} {
		for _, phase := range []string{"cold", "admission"} {
			t.Run(claim+"/"+phase, func(t *testing.T) {
				ctx := t.Context()
				calls := 0
				cfg := Config{DataDir: t.TempDir(), ResearchTarget: testLocalTarget, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
					calls++
					return RunOutput{Status: "completed"}, nil
				}}
				e, err := NewEngine(cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if e != nil {
						e.Close()
					}
				}()
				job := grantReview(t, e, grantDraft(t, e))
				id, err := e.store.admitTrigger(ctx, job, "schedule:"+job.PolicyHash, job.NextRunAt, "", "scheduler")
				if err != nil || id == "" {
					t.Fatal(err)
				}
				if err = e.Close(); err != nil {
					t.Fatal(err)
				}
				e, err = NewEngine(cfg)
				if err != nil {
					t.Fatal(err)
				}
				fresh := grantReview(t, e, job)
				// Damage only the prior admission, leaving the new grant intact.
				const prior = "(SELECT deployment_policy FROM task_runs WHERE status='uncertain' ORDER BY rowid LIMIT 1)"
				var damage string
				switch claim {
				case "source":
					damage = "DELETE FROM task_signal_dedupe WHERE node_id='@source:schedule:'||" + prior
				case "daily":
					damage = "DELETE FROM task_signal_dedupe WHERE task_id='@research' AND instr(signal_kind,'schedule:'||" + prior + "||':')=1"
				case "diagnostic":
					damage = "UPDATE task_runs SET error='unresolved' WHERE deployment_policy=" + prior
				case "unmatched usage":
					damage = "UPDATE task_runs SET tokens_out=17 WHERE deployment_policy=" + prior
				}
				if phase == "cold" {
					if _, err = e.store.db.Exec(damage); err != nil {
						t.Fatal(err)
					}
					if err = e.Close(); err != nil {
						t.Fatal(err)
					}
					e, err = NewEngine(cfg)
					if err != nil {
						t.Fatal(err)
					}
					if cur, err := e.GetTask(ctx, job.ID); err != nil || cur.Status != StatusPaused || cur.NextRunAt != 0 {
						t.Fatal("orphaned grant still scheduled", err)
					}
				} else if _, err = e.store.db.Exec("CREATE TRIGGER lose_prior AFTER INSERT ON task_runs BEGIN " + damage + "; END"); err != nil {
					t.Fatal(err)
				}
				if _, err = e.RunTaskNow(ctx, job.ID, due(fresh)); err == nil || calls != 0 {
					t.Fatal("dispatch without old evidence", calls, err)
				}
				if runs, err := e.store.ListRuns(ctx, job.ID, 5); err != nil || len(runs) != 1 || runs[0].ID != id || runs[0].Status != "uncertain" {
					t.Fatal("original admission changed", err)
				}
				if phase == "cold" {
					review, _, err := e.ReviewControl(ctx, Control{TaskID: job.ID, Action: "activate"})
					if err != nil {
						t.Fatal(err)
					}
					if _, err = e.ActivateReviewed(ctx, review); !errors.Is(err, errSpendUnknown) {
						t.Fatal("fresh review bypassed missing evidence", err)
					}
				} else {
					if _, err = e.store.db.Exec("DROP TRIGGER lose_prior"); err != nil {
						t.Fatal(err)
					}
					if run, err := e.RunTaskNow(ctx, job.ID, due(fresh)); err != nil || run.Status != "completed" || calls != 1 {
						t.Fatal("failed to recover after rollback", calls, err)
					}
				}
			})
		}
	}
}

func TestResearchUnwrittenChargeRecovery(t *testing.T) {
	ctx := t.Context()
	calls := 0
	cfg := Config{DataDir: t.TempDir(), ResearchTarget: testLocalTarget, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls++
		return RunOutput{CostMicroUSD: 35}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task := grantReview(t, e, grantDraft(t, e))
	// A verified charge could not replace the admission or update its total.
	// The original reservation and the reconciliation diagnostic both survive.
	if _, err = e.store.db.Exec(`
 CREATE TRIGGER lost_final BEFORE INSERT ON task_runs WHEN NEW.cost_microusd>0 BEGIN SELECT RAISE(IGNORE); END;
 CREATE TRIGGER lost_repair BEFORE UPDATE OF cost_microusd ON task_runs WHEN NEW.cost_microusd>0 BEGIN SELECT RAISE(IGNORE); END;`); err != nil {
		t.Fatal(err)
	}
	run, err := e.RunTaskNow(ctx, task.ID, due(task))
	if err == nil || run.Status != "uncertain" || run.CostMicroUSD != 35 || calls != 1 {
		t.Fatal("missing reported charge", run.Status, run.CostMicroUSD, calls, err)
	}
	if _, err = e.store.db.Exec("DROP TRIGGER lost_final; DROP TRIGGER lost_repair"); err != nil {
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
	rows, err := e.ListRuns(ctx, task.ID, 2)
	if err != nil || len(rows) != 1 || rows[0].ID != run.ID || rows[0].Status != "uncertain" || rows[0].CostMicroUSD != 0 || !strings.Contains(rows[0].Error, "35 micro-USD") {
		t.Fatal("missing reconciliation evidence", rows, err)
	}
	review, _, err := e.ReviewControl(ctx, Control{TaskID: task.ID, Action: "activate"})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := e.ActivateReviewed(ctx, review)
	if err == nil {
		_, _ = e.RunTaskNow(ctx, task.ID, due(fresh))
	}
	if !errors.Is(err, errSpendUnknown) || calls != 1 {
		t.Fatal("review superseded unresolved charge", calls, err)
	}
}

func TestLatePaidAdmissionConflict(t *testing.T) {
	for _, tc := range []struct {
		name, change string
		cost         int64
	}{
		{"policy", "deployment_policy='other'", 23},
		{"revision", "revision_version=revision_version+1", 23},
		{"diagnostic", "error='unsettled'", 0},
		{"usage", "tokens_in=7", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			calls := 0
			var e *Engine
			runner := func(c context.Context, _ Task, input RunInput) (RunOutput, error) {
				calls++
				if tc.cost > 0 {
					finish, err := permissions.ReservePaidAttempt(c, 70)
					if err != nil || finish == nil {
						t.Fatal(err)
					}
					if err = finish(tc.cost, true); err != nil {
						t.Fatal(err)
					}
				}
				// A stale answer must not overwrite conflicting admission evidence.
				if _, err := e.store.db.Exec("UPDATE task_runs SET "+tc.change+" WHERE id=?", input.RunID); err != nil {
					t.Fatal(err)
				}
				return RunOutput{Status: "completed", CostMicroUSD: tc.cost}, nil
			}
			var job Task
			e, job = paidTaskEngine(t, dir, runner)
			run, err := e.RunTaskNow(ctx, job.ID, RunInput{})
			if err == nil || run.Status != "uncertain" || calls != 1 {
				t.Error("late answer settled conflicting admission", run.Status, calls, err)
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = NewEngine(Config{DataDir: dir, DomainRunner: runner})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if changed, err := e.store.blockUnsent(ctx, job.ID, run.ID); err != nil || changed {
				t.Error("cleanup released admission", changed, err)
			}
			if _, err = e.store.PruneRetention(ctx, 1, 1); err != nil {
				t.Fatal(err)
			}
			rows, err := e.ListRuns(ctx, job.ID, 2)
			if err != nil || len(rows) != 1 || rows[0].ID != run.ID || rows[0].Status != "uncertain" || rows[0].CostMicroUSD != tc.cost {
				t.Fatal("lost admission", rows, err)
			}
			var policy string
			if err = e.store.db.QueryRow("SELECT deployment_policy FROM task_runs WHERE id=?", run.ID).Scan(&policy); err != nil {
				t.Fatal(err)
			}
			if tc.name == "policy" && policy != "other" || tc.name == "revision" && rows[0].RevisionVersion != job.ActiveRevision+1 ||
				tc.name == "diagnostic" && rows[0].Error != "unsettled" || tc.name == "usage" && rows[0].TokensIn != 7 {
				t.Fatal("conflicting evidence changed")
			}
			if _, err = e.Activate(ctx, job.ID); !errors.Is(err, errSpendUnknown) {
				t.Error("released on review", err)
			}
			if _, err = e.RunTaskNow(ctx, job.ID, RunInput{}); err == nil || calls != 1 {
				t.Fatal("repeated attempt", calls, err)
			}
		})
	}
}

func TestIgnoredRunCounterPreservesLinkedCharge(t *testing.T) {
	checkLinkedCounterRollback(t, `CREATE TRIGGER skip_count BEFORE UPDATE OF run_count ON tasks WHEN OLD.name='child' BEGIN SELECT RAISE(IGNORE); END`)
}

func TestReplacedRunCounterPreservesLinkedCharge(t *testing.T) {
	checkLinkedCounterRollback(t, `CREATE TRIGGER skip_count AFTER UPDATE OF run_count ON tasks
		WHEN OLD.name='child' AND NEW.run_count > OLD.run_count BEGIN
		UPDATE tasks SET run_count=OLD.run_count, status=OLD.status WHERE id=NEW.id;
		END`)
}

func checkLinkedCounterRollback(t *testing.T, trigger string) {
	t.Helper()
	ctx := t.Context()
	calls := 0
	cfg := Config{DataDir: t.TempDir(), DomainRunner: func(c context.Context, job Task, _ RunInput) (RunOutput, error) {
		if job.Name == "parent" {
			return RunOutput{Status: "completed"}, nil
		}
		calls++
		finish, err := permissions.ReservePaidAttempt(c, 70)
		if err != nil || finish == nil {
			t.Error("missing reservation", err)
			return RunOutput{}, errSpendUnknown
		}
		return RunOutput{Status: "completed", CostMicroUSD: 23}, finish(23, true)
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	create := func(name string, limit int64) Task {
		t.Helper()
		job, err := e.CreateTask(ctx, Task{Name: name, GoalDomain: GoalMonitoring, Status: StatusActive, ExecMode: ExecStandalone, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 60}, Constraints: TaskConstraints{MaxRuns: limit, MaxSpendUSD: 0.0001}})
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	parent, child := create("parent", 0), create("child", 1)
	if _, err = e.store.AddEdge(ctx, TaskEdge{ParentTaskID: parent.ID, ChildTaskID: child.ID, Condition: EdgeOnSuccess}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.Exec(trigger); err != nil {
		t.Fatal(err)
	}
	run, err := e.RunTaskNow(ctx, parent.ID, RunInput{})
	if err != nil {
		t.Fatal(err)
	}
	e.wg.Wait()
	if calls != 1 {
		t.Fatal("first dispatch", calls)
	}
	if _, err = e.store.db.Exec("DROP TRIGGER skip_count"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.RunTaskNow(ctx, child.ID, RunInput{}); err == nil || calls != 1 {
		t.Error("exceeded MaxRuns", calls, err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	rows, err := e.ListRuns(ctx, child.ID, 3)
	if err != nil || len(rows) != 1 || rows[0].Status != "uncertain" || rows[0].ParentRunID != run.ID || rows[0].CostMicroUSD != 23 {
		t.Fatal("lost linked admission", rows, err)
	}
	var claims int
	if err = e.store.db.QueryRow("SELECT COUNT(*) FROM task_signal_dedupe WHERE task_id=? AND node_id=? AND signal_kind='event'", child.ID, "@source:dag:"+run.ID).Scan(&claims); err != nil || claims != 1 {
		t.Fatal("lost parent claim", claims, err)
	}
	if _, err = e.Activate(ctx, child.ID); !errors.Is(err, errSpendUnknown) {
		t.Fatal("reopened admission", err)
	}
}
