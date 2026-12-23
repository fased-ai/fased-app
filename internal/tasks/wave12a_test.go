package tasks

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestWave12AWorkflowGraphValidationPayloadMapAndCron(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixedNow := time.Date(2026, 6, 15, 7, 30, 0, 0, time.UTC)
	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	// 1. Real cron parsing: invalid cron rejected; valid "0 8 * * *" computes exact 08:00 UTC (+30m, NOT +60s).
	if _, err := eng.CreateTask(ctx, Task{
		Name:         "Bad Cron",
		GoalDomain:   GoalTrading,
		ScheduleKind: ScheduleCron,
		ScheduleSpec: ScheduleSpec{CronExpr: "not-a-cron"},
	}); err == nil {
		t.Fatal("expected invalid cronExpr to be rejected")
	}

	cronTask, err := eng.CreateTask(ctx, Task{
		Name:         "Daily 08:00 UTC",
		GoalDomain:   GoalTrading,
		ScheduleKind: ScheduleCron,
		ScheduleSpec: ScheduleSpec{CronExpr: "0 8 * * *"},
		Status:       StatusActive,
	})
	if err != nil {
		t.Fatalf("CreateTask(cron): %v", err)
	}
	wantNext := time.Date(2026, 6, 15, 8, 0, 0, 0, time.UTC).Unix()
	if cronTask.NextRunAt != wantNext {
		t.Fatalf("expected NextRunAt=%d (08:00 UTC), got %d (delta=%ds)", wantNext, cronTask.NextRunAt, cronTask.NextRunAt-fixedNow.Unix())
	}

	// 2. WorkflowGraph rejects cycles and persists valid DAG graphs.
	cyclic := WorkflowGraph{
		Version: 1,
		Nodes: []WorkflowNode{
			{ID: "n1", Kind: NodeKindTrigger, Label: "Start", X: 0, Y: 0},
			{ID: "n2", Kind: NodeKindAction, Label: "Act", X: 200, Y: 0},
		},
		Edges: []WorkflowEdge{
			{ID: "e1", Source: "n1", Target: "n2", Condition: EdgeAlways},
			{ID: "e2", Source: "n2", Target: "n1", Condition: EdgeAlways},
		},
	}
	if _, err := eng.SaveWorkflowGraph(ctx, cronTask.ID, cyclic, cronTask.PolicyHash); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle detection error, got %v", err)
	}

	validGraph := DefaultWorkflowGraphForTask(cronTask)
	saved, err := eng.SaveWorkflowGraph(ctx, cronTask.ID, validGraph, cronTask.PolicyHash)
	if err != nil || saved.WorkflowGraph == nil || len(saved.WorkflowGraph.Nodes) < 3 {
		t.Fatalf("SaveWorkflowGraph: err=%v graph=%+v", err, saved.WorkflowGraph)
	}

	// 3. EvalPayloadMap extracts nested dot-paths and templates cleanly.
	mapped := EvalPayloadMap(`{"sym":"$.signal.symbol","note":"Signal on {{signal.symbol}} ({{score}})"}`, `{"signal":{"symbol":"SOL"},"score":0.91}`)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(mapped), &parsed); err != nil {
		t.Fatalf("unmarshal mapped payload: %v (%s)", err, mapped)
	}
	if parsed["sym"] != "SOL" || parsed["note"] != "Signal on SOL (0.91)" {
		t.Fatalf("unexpected mapped payload: %+v", parsed)
	}
}

func TestWave12ADailyLossCapMaxSpendAndRevisionRollbackSafety(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	runLoss := int64(-30_000_000) // -$30 per run
	eng, err := NewEngine(Config{
		ReadPaperExposure: flatPaperExposure(func() time.Time { return now }),
		DataDir:           t.TempDir(),
		Now:               func() time.Time { return now },
		DomainRunner: func(_ context.Context, _ Task, _ RunInput) (RunOutput, error) {
			return RunOutput{
				Status:          "completed",
				ActionTaken:     "trade_eval",
				DecisionSummary: "Executed test run",
				PnLMicroUSD:     runLoss,
				CostMicroUSD:    5_000_000, // $5
				OutcomeKind:     "loss",
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	tsk, err := eng.CreateTask(ctx, Task{
		Name:           "Bounded Risk Trader",
		GoalDomain:     GoalTrading,
		ScheduleKind:   ScheduleInterval,
		ScheduleSpec:   ScheduleSpec{IntervalSec: 60},
		ExecMode:       ExecStandalone,
		ApprovalPolicy: ApprovalSemiAuto,
		Attachments:    TaskAttachments{StrategyID: "wide"},
		Constraints: TaskConstraints{
			DailyLossCapUSD: 50,
			MaxSpendUSD:     100,
			CooldownSec:     10,
		},
		Status: StatusActive,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	// Run 1 (-$30) and Run 2 (-$30 -> -$60 total daily loss >= $50 cap).
	if _, err := eng.RunTaskNow(ctx, tsk.ID, RunInput{TriggerSource: "manual"}); err != nil {
		t.Fatalf("Run 1: %v", err)
	}
	if _, err := eng.RunTaskNow(ctx, tsk.ID, RunInput{TriggerSource: "manual"}); err != nil {
		t.Fatalf("Run 2: %v", err)
	}
	// Run 3 must fail closed due to DailyLossCapUSD, auto-pause the task, and record a critical lesson.
	if _, err := eng.RunTaskNow(ctx, tsk.ID, RunInput{TriggerSource: "manual"}); err == nil || !strings.Contains(err.Error(), "daily loss cap") {
		t.Fatalf("expected daily loss cap block on Run 3, got %v", err)
	}
	afterCap, _ := eng.Store().GetTask(ctx, tsk.ID)
	if afterCap.Status != StatusPaused {
		t.Fatalf("expected task auto-paused after loss cap, got %q", afterCap.Status)
	}
	lessons, _ := eng.Store().ListLessons(ctx, tsk.ID, 10)
	if len(lessons) == 0 || lessons[0].Severity != "critical" {
		t.Fatalf("expected critical risk lesson after daily loss cap, got %+v", lessons)
	}

	// Revision promotion applies safe strategy tuning and NEVER loosens spend/approval caps; rollback restores baseline.
	snapBytes, _ := json.Marshal(SafeTaskRevisionSnapshot{
		StrategyID:     "trend-up",
		CooldownSec:    30,
		StopOnReversal: true,
	})
	rev, err := eng.Store().CreateRevision(ctx, TaskRevision{
		TaskID:           tsk.ID,
		Status:           "proposed",
		ProposedBy:       "reflection",
		Summary:          "Shift to trend-up with 30s cooldown",
		SnapshotJSON:     string(snapBytes),
		ValidationKind:   "quantlab_4gate",
		ValidationPassed: true,
	})
	if err != nil {
		t.Fatalf("CreateRevision: %v", err)
	}
	promotedTask, promotedRev, err := eng.Store().PromoteRevision(ctx, tsk.ID, rev.ID)
	if err != nil {
		t.Fatalf("PromoteRevision: %v", err)
	}
	if promotedTask.ActiveRevision != rev.Version || promotedRev.Status != "active" {
		t.Fatalf("expected active revision %d, got task=%d rev=%s", rev.Version, promotedTask.ActiveRevision, promotedRev.Status)
	}
	if promotedTask.Attachments.StrategyID != "trend-up" || promotedTask.Constraints.CooldownSec != 30 || !promotedTask.Constraints.StopOnReversal {
		t.Fatalf("expected promoted safe params applied, got %+v %+v", promotedTask.Attachments, promotedTask.Constraints)
	}
	if promotedTask.ApprovalPolicy != ApprovalSemiAuto || promotedTask.Constraints.DailyLossCapUSD != 50 || promotedTask.Constraints.MaxSpendUSD != 100 {
		t.Fatalf("security bounds mutated during revision promote: approval=%s lossCap=%.2f maxSpend=%.2f", promotedTask.ApprovalPolicy, promotedTask.Constraints.DailyLossCapUSD, promotedTask.Constraints.MaxSpendUSD)
	}

	rolledTask, restoredRev, err := eng.Store().RollbackRevision(ctx, tsk.ID, "")
	if err != nil {
		t.Fatalf("RollbackRevision: %v", err)
	}
	if rolledTask.ActiveRevision != 1 || restoredRev.Version != 1 || rolledTask.Attachments.StrategyID != "wide" {
		t.Fatalf("expected rollback to v1 wide, got rev=%d strat=%q", rolledTask.ActiveRevision, rolledTask.Attachments.StrategyID)
	}
}
