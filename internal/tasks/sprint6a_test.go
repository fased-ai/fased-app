package tasks

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestTickDoesNotDuplicateLongRunningTaskAndPausesTainted(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Unix(1_760_000_000, 0).UTC()
	var concurrent atomic.Int32
	var maxConcurrent atomic.Int32
	var runCount atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{}, 4)

	eng, err := NewEngine(Config{
		DataDir: dir,
		Now:     func() time.Time { return now },
		DomainRunner: func(ctx context.Context, task Task, input RunInput) (RunOutput, error) {
			cur := concurrent.Add(1)
			for {
				prev := maxConcurrent.Load()
				if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
			runCount.Add(1)
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
			concurrent.Add(-1)
			return RunOutput{Status: "completed", ActionTaken: "slow_eval"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Initialize baseCtx so spawnTracked works cleanly without waiting on the 1s ticker.
	eng.baseCtx = t.Context()

	task, err := eng.CreateTask(t.Context(), Task{
		Name:           "Slow Monitor",
		GoalDomain:     GoalNews,
		ExecMode:       ExecStandalone,
		ScheduleKind:   ScheduleInterval,
		ScheduleSpec:   ScheduleSpec{IntervalSec: 60},
		ApprovalPolicy: ApprovalAuto,
		Status:         StatusActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Make task immediately due.
	task.NextRunAt = now.Unix() - 5
	if _, err := eng.Store().UpdateTask(t.Context(), task); err != nil {
		t.Fatal(err)
	}

	// Trigger 4 consecutive 1-second ticks while the first run is still executing.
	eng.Tick(t.Context())
	<-started
	eng.Tick(t.Context())
	eng.Tick(t.Context())
	eng.Tick(t.Context())
	time.Sleep(40 * time.Millisecond)

	if got := runCount.Load(); got != 1 {
		close(release)
		t.Fatalf("expected exactly 1 in-flight run across 4 ticks, got %d (maxConcurrent=%d)", got, maxConcurrent.Load())
	}
	close(release)
	eng.wg.Wait()

	// Tainted active task scheduled via Tick must auto-pause instead of spin-failing every second.
	taintedTask, err := eng.CreateTask(t.Context(), Task{
		Name:           "Tainted Auto Task",
		GoalDomain:     GoalTrading,
		ExecMode:       ExecStandalone,
		ScheduleKind:   ScheduleInterval,
		ScheduleSpec:   ScheduleSpec{IntervalSec: 60},
		ApprovalPolicy: ApprovalAuto,
		Status:         StatusActive,
		Tainted:        true,
	})
	if err != nil {
		t.Fatal(err)
	}
	taintedTask.NextRunAt = now.Unix() - 5
	if _, err := eng.Store().UpdateTask(t.Context(), taintedTask); err != nil {
		t.Fatal(err)
	}
	eng.Tick(t.Context())
	eng.wg.Wait()
	gotTainted, err := eng.Store().GetTask(t.Context(), taintedTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotTainted.Status != StatusPaused {
		t.Fatalf("expected tainted active task to auto-pause on scheduler tick, got status=%s", gotTainted.Status)
	}
}
