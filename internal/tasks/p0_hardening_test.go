package tasks

import (
	"context"
	"strings"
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
		ScheduleKind:     ScheduleOnce,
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
