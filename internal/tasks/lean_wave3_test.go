package tasks

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

func TestWave3StepUpPolicyAndCRUDStorePaths(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// NeedsOwnerStepUpToActivate truth table.
	cases := []struct {
		name string
		task Task
		want bool
	}{
		{
			name: "tainted task always requires step-up",
			task: Task{GoalDomain: GoalNotifications, ApprovalPolicy: ApprovalManual, Tainted: true},
			want: true,
		},
		{
			name: "auto mining requires step-up",
			task: Task{GoalDomain: GoalMining, ApprovalPolicy: ApprovalAuto},
			want: true,
		},
		{
			name: "auto trading requires step-up",
			task: Task{GoalDomain: GoalTrading, ApprovalPolicy: ApprovalAuto},
			want: true,
		},
		{
			name: "auto live wallet binding requires step-up",
			task: Task{GoalDomain: GoalCustom, ApprovalPolicy: ApprovalAuto, ExecutionBinding: ExecutionBinding{WalletHandle: "@wallet:desk1"}},
			want: true,
		},
		{
			name: "semi-auto mining does not require auto step-up",
			task: Task{GoalDomain: GoalMining, ApprovalPolicy: ApprovalSemiAuto},
			want: false,
		},
		{
			name: "auto notification without wallet does not require step-up",
			task: Task{GoalDomain: GoalNotifications, ApprovalPolicy: ApprovalAuto},
			want: false,
		},
	}
	for _, tc := range cases {
		if got := tc.task.NeedsOwnerStepUpToActivate(); got != tc.want {
			t.Errorf("%s: NeedsOwnerStepUpToActivate() = %v, want %v", tc.name, got, tc.want)
		}
	}

	eng, err := NewEngine(Config{DataDir: t.TempDir(), Now: time.Now})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer func() { _ = eng.Close() }()

	parent, err := eng.CreateTask(ctx, Task{
		Name:           "Parent Watcher",
		GoalDomain:     GoalNotifications,
		ScheduleKind:   ScheduleOnce,
		ExecMode:       ExecStandalone,
		ApprovalPolicy: ApprovalManual,
	})
	if err != nil {
		t.Fatalf("CreateTask parent: %v", err)
	}
	child, err := eng.CreateTask(ctx, Task{
		Name:           "Child Alert",
		ParentTaskID:   parent.ID,
		GoalDomain:     GoalNotifications,
		ScheduleKind:   ScheduleEvent,
		ExecMode:       ExecStandalone,
		ApprovalPolicy: ApprovalManual,
	})
	if err != nil {
		t.Fatalf("CreateTask child: %v", err)
	}
	edge, err := eng.Store().AddEdge(ctx, TaskEdge{ParentTaskID: parent.ID, ChildTaskID: child.ID, Condition: EdgeOnSuccess})
	if err != nil {
		t.Fatalf("AddEdge: %v", err)
	}
	if err := eng.Store().DeleteEdge(ctx, parent.ID, edge.ID); err != nil {
		t.Fatalf("DeleteEdge: %v", err)
	}
	edges, err := eng.Store().ListEdges(ctx, parent.ID)
	if err != nil || len(edges) != 0 {
		t.Fatalf("expected 0 edges after DeleteEdge, got %d (err=%v)", len(edges), err)
	}

	// DeleteTask removes the task cleanly.
	if err := eng.Store().DeleteTask(ctx, child.ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	if _, err := eng.Store().GetTask(ctx, child.ID); err == nil {
		t.Fatal("expected deleted task lookup to fail")
	}
}

func TestWave3RevisionsReflectionsStopAndSubscribe(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
		Now:     time.Now,
		DomainRunner: func(ctx context.Context, task Task, input RunInput) (RunOutput, error) {
			return RunOutput{
				DecisionSummary: "ok",
				OutcomeKind:     "win",
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer func() { _ = eng.Close() }()

	// Subscribe receives task creation/run events without blocking.
	subCh, unsub := eng.Subscribe()
	defer unsub()

	taskRec, err := eng.CreateTask(ctx, Task{
		Name:           "Reflective Task",
		GoalDomain:     GoalResearch,
		ScheduleKind:   ScheduleInterval,
		ScheduleSpec:   ScheduleSpec{IntervalSec: 120},
		ExecMode:       ExecStandalone,
		ApprovalPolicy: ApprovalSemiAuto,
		Status:         StatusActive,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	// Execute once and verify ListRuns + ListLogs.
	run, err := eng.RunTaskNow(ctx, taskRec.ID, RunInput{TriggerSource: "manual"})
	if err != nil {
		t.Fatalf("RunTaskNow: %v", err)
	}
	runs, err := eng.Store().ListRuns(ctx, taskRec.ID, 10)
	if err != nil || len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatalf("ListRuns mismatch: %+v err=%v", runs, err)
	}
	logs, err := eng.Store().ListLogs(ctx, taskRec.ID, 20)
	if err != nil || len(logs) == 0 {
		t.Fatalf("expected non-empty ListLogs, got %d (err=%v)", len(logs), err)
	}

	// StopTask transitions active task to stopped concurrently without races.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = eng.StopTask(ctx, taskRec.ID, "wave3-test")
		}()
	}
	wg.Wait()
	stopped, err := eng.Store().GetTask(ctx, taskRec.ID)
	if err != nil || stopped.Status != StatusStopped {
		t.Fatalf("expected StatusStopped after StopTask, got %q (err=%v)", stopped.Status, err)
	}

	// Propose -> List -> Get -> Reject revision lifecycle.
	snapBytes, _ := json.Marshal(SafeTaskRevisionSnapshot{
		IntervalSec: 300,
	})
	rev, err := eng.Store().CreateRevision(ctx, TaskRevision{
		TaskID:            taskRec.ID,
		ProposedBy:        "reflector",
		Summary:           "Slow down cadence",
		SnapshotJSON:      string(snapBytes),
		ValidationKind:    "smoke",
		ValidationPassed:  true,
		ValidationSummary: "passed",
	})
	if err != nil {
		t.Fatalf("ProposeRevision: %v", err)
	}
	revs, err := eng.Store().ListRevisions(ctx, taskRec.ID, 10)
	if err != nil || len(revs) != 1 {
		t.Fatalf("ListRevisions = (%d, %v), want (1, nil)", len(revs), err)
	}
	gotRev, err := eng.Store().GetRevision(ctx, taskRec.ID, rev.ID)
	if err != nil || gotRev.ID != rev.ID {
		t.Fatalf("GetRevision mismatch: %+v err=%v", gotRev, err)
	}
	rejected, err := eng.Store().RejectRevision(ctx, taskRec.ID, rev.ID)
	if err != nil || rejected.Status != "rejected" {
		t.Fatalf("RejectRevision = (%q, %v), want (rejected, nil)", rejected.Status, err)
	}
	if _, err := eng.Store().RejectRevision(ctx, taskRec.ID, rev.ID); err == nil {
		t.Fatal("expected second RejectRevision on non-proposed revision to fail")
	}

	// RecordReflection + ListReflections roundtrip.
	ref, err := eng.Store().RecordReflection(ctx, TaskReflection{
		TaskID:         taskRec.ID,
		RunsEvaluated:  3,
		WinRatePct:     66.7,
		NetPnLMicroUSD: 1250000,
		Diagnosis:      "Healthy cadence",
		Recommendation: "Hold",
	})
	if err != nil || ref.ID == "" {
		t.Fatalf("RecordReflection failed: %+v err=%v", ref, err)
	}
	refs, err := eng.Store().ListReflections(ctx, taskRec.ID, 10)
	if err != nil || len(refs) != 1 || refs[0].Diagnosis != "Healthy cadence" {
		t.Fatalf("ListReflections mismatch: %+v err=%v", refs, err)
	}

	// mergeResultJSON helper merges scalar/object outputs deterministically.
	merged := mergeResultJSON(`{"a":1}`, `{"b":2}`)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(merged), &parsed); err != nil || parsed["a"] == nil || parsed["b"] == nil {
		t.Fatalf("mergeResultJSON unexpected output: %q (err=%v)", merged, err)
	}

	// Drain at least one emitted event from Subscribe channel.
	select {
	case <-subCh:
	default:
		t.Fatal("expected at least one TaskEvent published to subscriber")
	}
}
