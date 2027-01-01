package tasks

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// Only process exit can reclaim this callback. The parent owns the database
// directory and bounds the entire probe, including status reads and restart.
func TestPermanentLinkedWorkerDrain(t *testing.T) {
	const childEnv = "FASED_TEST_PERMANENT_LINKED_WORKER"
	if os.Getenv(childEnv) != "1" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPermanentLinkedWorkerDrain$", "-test.timeout=10s")
		cmd.Dir = t.TempDir()
		cmd.Env = append(cmd.Environ(), childEnv+"=1", "TMPDIR="+cmd.Dir, "TEMP="+cmd.Dir, "TMP="+cmd.Dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("nested worker probe: %v %v\n%s", err, ctx.Err(), out)
		}
		return
	}
	ctx := t.Context()
	var elapsed atomic.Int64
	var calls atomic.Int32
	entered, canceled := make(chan struct{}), make(chan struct{})
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(1800000000, elapsed.Load()) }, DomainRunner: func(run context.Context, job Task, input RunInput) (RunOutput, error) {
		if job.Name == "Child" {
			if calls.Add(1) == 1 && input.ParentRunID != "" {
				close(entered)
			}
			<-run.Done()
			close(canceled)
			select {}
		}
		return RunOutput{Status: "completed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	create := func(name string) Task {
		t.Helper()
		job, err := e.CreateTask(ctx, Task{Name: name, GoalDomain: GoalMonitoring, Status: StatusActive, ExecMode: ExecStandalone, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "news.fast"}})
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	parent, child, other := create("Parent"), create("Child"), create("Independent")
	if _, err = e.store.AddEdge(ctx, TaskEdge{ParentTaskID: parent.ID, ChildTaskID: child.ID, Condition: EdgeOnSuccess}); err != nil {
		t.Fatal(err)
	}
	e.HasActiveTasks(ctx)
	e.Start(ctx)
	runOnce := func(job Task) {
		t.Helper()
		r, err := e.RunTaskNow(ctx, job.ID, RunInput{TriggerSource: "manual"})
		if err != nil || r.Status != "completed" {
			t.Fatal(job.Name, r.Status, err)
		}
		rows, err := e.ListRuns(ctx, job.ID, 2)
		if err != nil || len(rows) != 1 || rows[0].ID != r.ID {
			t.Fatal(job.Name, "missing or repeated receipt", err)
		}
	}
	runOnce(parent)
	<-entered
	elapsed.Store(int64(6 * time.Minute))
	check := func(want string) {
		t.Helper()
		// dispatchChildren tracks the launch and RunTaskNow tracks its own scope.
		if state, n := e.WorkerStatus(); state != want || n != 2 {
			t.Fatalf("got %s/%d, want %s/2", state, n, want)
		}
	}
	check("stalled")
	runOnce(other)
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if err = e.StopContext(wait); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	<-canceled
	check("draining")
	restarted := make(chan struct{})
	go func() { e.Start(ctx); close(restarted) }()
	for e.lifecycleMu.TryLock() {
		e.lifecycleMu.Unlock()
		select {
		case <-restarted:
			t.Fatal("restart passed permanent drain")
		default:
			runtime.Gosched()
		}
	}
	if _, err = e.RunTaskNow(ctx, other.ID, RunInput{}); err == nil {
		t.Fatal("admitted during drain")
	}
	if err = e.StopContext(wait); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	check("draining")
	if calls.Load() != 1 {
		t.Fatal("child replayed")
	}
	select {
	case <-restarted:
		t.Fatal("overlapping restart")
	default:
	}
}
