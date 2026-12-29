package tasks

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestStep6Delegation(t *testing.T) {
	p := Task{GoalDomain: GoalTrading, ApprovalPolicy: ApprovalManual, ExecutionBinding: ExecutionBinding{AccountID: "venue:a", Venue: "lighter", Cluster: "testnet"}, Constraints: TaskConstraints{DailyLossCapUSD: 10, ExpiresAt: 100}}
	for label, mutate := range map[string]func(*Task){
		"account":  func(c *Task) { c.ExecutionBinding.AccountID = "venue:b" },
		"network":  func(c *Task) { c.ExecutionBinding.Cluster = "mainnet" },
		"expiry":   func(c *Task) { c.Constraints.ExpiresAt = 0 },
		"loss":     func(c *Task) { c.Constraints.DailyLossCapUSD = 100 },
		"outbound": func(c *Task) { c.ExecutionBinding.NotificationChannels = []string{"telegram"} },
		"remote":   func(c *Task) { c.Attachments.AIProvider = "cloud" },
	} {
		c := p
		mutate(&c)
		if CheckChildPrivilege(p, c) == nil {
			t.Errorf("accepted %s escalation", label)
		}
	}
	if err := CheckChildPrivilege(p, p); err != nil {
		t.Fatal(err)
	}
	if !(Task{ExecutionBinding: ExecutionBinding{WalletHandle: "@evm:account"}}).HasLiveWalletBinding() {
		t.Error("unclassified prediction wallet")
	}
}
func TestStep6Revision(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	a, err := e.CreateTask(ctx, Task{Name: "test", GoalDomain: GoalTrading, GoalObjective: "demo", Status: StatusActive, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecStandalone, WorkflowGraph: &WorkflowGraph{Nodes: []WorkflowNode{{ID: "start", Kind: NodeKindTrigger, Subtype: "interval"}}}})
	if err != nil {
		t.Fatal(err)
	}
	old := a
	a.WorkflowGraph.Nodes[0].Config = map[string]any{"threshold": 55.0}
	if ComputeTaskPolicyHash(a) == old.PolicyHash {
		t.Error("edited graph reuses approval")
	}
	changed, err := e.Store().UpdateTask(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if changed.Status != StatusDraft || changed.ActiveRevision != old.ActiveRevision+1 {
		t.Error("edit silently changed deployed revision")
	}
	if _, err = e.Store().UpdateTask(ctx, old); err == nil {
		t.Error("stale editor replaced revision")
	}
}

func TestStep6QueuedPause(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	a, err := e.CreateTask(ctx, Task{Name: "Paused", GoalDomain: GoalTrading, Status: StatusDraft, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Activate(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = e.RunTaskNow(ctx, a.ID, RunInput{TriggerSource: "scheduler", queuedPolicy: "replaced"}); err == nil {
		t.Fatal("stale schedule executed")
	}
	if _, err = e.Pause(ctx, a.ID, "owner pause"); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{"scheduler", "event:price", "agent_approved"} {
		if _, err = e.RunTaskNow(ctx, a.ID, RunInput{TriggerSource: src}); err == nil {
			t.Errorf("paused task ran via %s", src)
		}
	}
}
func TestStep6ReviewRestart(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1780000000, 0)
	cfg := Config{ReadPaperExposure: flatPaperExposure(func() time.Time { return now }), DataDir: t.TempDir(), Now: func() time.Time { return now }}
	open := func() *Engine {
		e, err := NewEngine(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	a, err := e.CreateTask(ctx, Task{Name: "Local", CreatedVia: "hub", GoalDomain: GoalTrading, Status: StatusDraft, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalManual})
	if err != nil {
		t.Fatal(err)
	}
	record := func() PaperReview {
		r, err := e.Store().RecordPaperReview(ctx, a, PaperReview{AsOf: now.Unix(), Sources: "v1", Summary: "simulation"})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, delta := range []int64{-300, 1} {
		bad, err := e.Store().RecordPaperReview(ctx, a, PaperReview{AsOf: now.Unix() + delta, Sources: "v1", Summary: "simulation"})
		if err == nil {
			if _, err = e.RunReviewedPaper(ctx, a, bad.ID, "v1"); err == nil {
				t.Errorf("accepted replay decision clock offset %d", delta)
			}
		}
	}
	old := record()
	r := record()
	if _, err = e.RunReviewedPaper(ctx, a, old.ID, "v1"); err == nil {
		t.Error("accepted superseded review")
	}
	e.Close()
	e = open()
	if _, err = e.RunReviewedPaper(ctx, a, r.ID, "v2"); err == nil {
		t.Fatal("changed source")
	}
	if _, err = e.RunReviewedPaper(ctx, a, r.ID, "v1"); err != nil {
		t.Fatal(err)
	}
	e.Close()
	e = open()
	defer e.Close()
	if _, err = e.RunReviewedPaper(ctx, a, r.ID, "v1"); err == nil {
		t.Fatal("duplicated after restart")
	}
	r = record()
	now = now.Add(300 * time.Second)
	if _, err = e.RunReviewedPaper(ctx, a, r.ID, "v1"); err == nil {
		t.Fatal("expired review")
	}
}

func TestStep6NoSelfPromotion(t *testing.T) {
	p := ReflectionPolicy{AutoPromote: true}
	NormalizeReflectionPolicy(&p, GoalTrading)
	if p.AutoPromote {
		t.Error("trading strategy can promote itself")
	}
}

func TestDeploymentGrant(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	draft := Task{Name: "Grant", GoalDomain: GoalTrading, Status: StatusDraft, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecStandalone}
	a, err := e.CreateTask(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	a.Status = StatusActive
	if b, err := e.Store().UpdateTask(ctx, a); err == nil && b.Status == StatusActive {
		t.Error("draft activated by edit")
	}
	a, err = e.Activate(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	old := ComputeTaskPolicyHash(a)
	pause, _, err := e.ReviewControl(ctx, Control{TaskID: a.ID, Action: "pause"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Pause(ctx, a.ID, "revoked"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Activate(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = e.RunTaskNow(ctx, a.ID, RunInput{TriggerSource: "scheduler", queuedPolicy: old}); err == nil {
		t.Error("old grant survived pause and resume")
	}
	if _, err = e.ApplyControl(ctx, pause, false); err == nil {
		t.Error("old review paused replacement deployment")
	}
	draft.Constraints.ExpiresAt = time.Now().Unix() - 10
	b, err := e.CreateTask(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Activate(ctx, b.ID); err == nil {
		t.Error("expired grant activated")
	}
	if _, err = e.RunTaskNow(ctx, b.ID, RunInput{}); err == nil {
		t.Error("expired grant ran manually")
	}
}

func TestDeploymentRevisionAndApproval(t *testing.T) {
	ctx := t.Context()
	source := "version one"
	cfg := Config{ReadPaperExposure: flatPaperExposure(time.Now), DataDir: t.TempDir(), ScriptSource: func(context.Context, string) (string, error) { return source, nil }}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.CreateTask(ctx, Task{Name: "Strategy", GoalDomain: GoalTrading, Status: StatusActive, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecStandalone, Attachments: TaskAttachments{ScriptID: "test", GrantID: "forged"}})
	if err != nil {
		t.Fatal(err)
	}
	if a.Attachments.GrantID == "" || a.Attachments.GrantID == "forged" {
		t.Fatal("grant was not issued by Tasks")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	saved, err := e.Store().GetTask(ctx, a.ID)
	if err != nil || ComputeTaskPolicyHash(saved) != a.PolicyHash {
		t.Fatal("lost grant", err)
	}
	source = "unreviewed"
	if _, err = e.RunTaskNow(ctx, a.ID, RunInput{}); err == nil {
		t.Fatal("changed source ran after restart")
	}
	source = "version one"
	run, err := e.RunTaskNow(ctx, a.ID, RunInput{})
	if err != nil {
		t.Fatal(err)
	}
	_ = e.ResolveOrder(ctx, a.ID, run.ID, "old", "rejected", "late")
	runs, err := e.Store().ListRuns(ctx, a.ID, 10)
	if err != nil || len(runs) != 1 || runs[0].Status != "completed" {
		t.Error("late approval replaced terminal result", err)
	}
	rev, err := e.Store().CreateRevision(ctx, TaskRevision{TaskID: a.ID, Summary: "proposed", ValidationPassed: true})
	if err != nil {
		t.Fatal(err)
	}
	updated, _, err := e.Store().PromoteRevision(ctx, a.ID, rev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != StatusDraft || updated.NextRunAt != 0 {
		t.Error("revision reused grant")
	}
	back, _, err := e.Store().RollbackRevision(ctx, a.ID, "")
	if err != nil || back.Status != StatusDraft || back.Attachments.GrantID != "" {
		t.Error("rollback restored authority", err)
	}
}
func TestDeploymentScheduleRecovery(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1900000000, 0)
	calls := 0
	cfg := Config{ReadPaperExposure: flatPaperExposure(func() time.Time { return now }), DataDir: t.TempDir(), Now: func() time.Time { return now }}
	cfg.DomainRunner = func(ctx context.Context, a Task, in RunInput) (RunOutput, error) {
		calls++
		return RunOutput{Status: "completed"}, nil
	}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.CreateTask(ctx, Task{Name: "Offline", GoalDomain: GoalTrading, Status: StatusActive, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(24 * time.Hour)
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	in := RunInput{TriggerSource: "scheduler", queuedAt: a.NextRunAt, queuedPolicy: a.PolicyHash}
	if _, err = e.RunTaskNow(ctx, a.ID, in); err != nil {
		t.Fatal(err)
	}
	if _, err = e.RunTaskNow(ctx, a.ID, in); err == nil || calls != 1 {
		t.Error("due interval dispatched twice")
	}
}

func TestDeploymentWebhookRequiresSubscription(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	a, err := e.CreateTask(ctx, Task{Name: "Offline", GoalDomain: GoalTrading, Status: StatusActive, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.DispatchWebhook(ctx, a.ID, "{}"); err == nil {
		t.Error("target ran without webhook subscription")
	}
}

func TestDeploymentInterruptedSchedule(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1900000000, 0)
	calls := 0
	cfg := Config{ReadPaperExposure: flatPaperExposure(func() time.Time { return now }), DataDir: t.TempDir(), Now: func() time.Time { return now }, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls++
		return RunOutput{Status: "completed"}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.CreateTask(ctx, Task{Name: "Interrupted", GoalDomain: GoalTrading, Status: StatusActive, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if _, err = e.Store().db.Exec(`CREATE TRIGGER fault BEFORE INSERT ON task_runs WHEN NEW.status='completed' BEGIN SELECT RAISE(ABORT,'fault'); END`); err != nil {
		t.Fatal(err)
	}
	in := RunInput{TriggerSource: "scheduler", queuedPolicy: a.PolicyHash, queuedAt: a.NextRunAt}
	if r, err := e.RunTaskNow(ctx, a.ID, in); err == nil || r.Status != "uncertain" {
		t.Error("reported success despite failed commit", r.Status, err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	a, err = e.Store().GetTask(ctx, a.ID)
	if err != nil || a.NextRunAt != 0 {
		t.Fatal("lost recovery hold", err)
	}
	runs, err := e.Store().ListRuns(ctx, a.ID, 10)
	if err != nil || len(runs) != 1 || runs[0].Status != "uncertain" {
		t.Fatal("missing admission", err)
	}
	if _, err = e.RunTaskNow(ctx, a.ID, in); err == nil || calls != 1 {
		t.Fatal("retried uncertain action")
	}
}

func TestDeploymentApprovalClaimRestart(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), ReadPaperExposure: flatPaperExposure(time.Now)}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.CreateTask(ctx, Task{Name: "Waiting", GoalDomain: GoalTrading, Status: StatusActive, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	run := TaskRun{TaskID: a.ID, ID: "run", Status: "pending_approval", ResultJSON: `{"context":{"pendingOrder":{"approvalId":"a"}}}`}
	if _, err = e.Store().RecordRun(ctx, run, 0); err != nil {
		t.Fatal(err)
	}
	if err = e.ClaimOrder(ctx, a.ID, run.ID, "a", a.PolicyHash, e.now().Unix()-300); err == nil {
		t.Fatal("expired review claimed")
	}
	claims := make(chan error, 2)
	claim := func(engine *Engine) error {
		return engine.ClaimOrder(ctx, a.ID, run.ID, "a", a.PolicyHash, engine.now().Unix())
	}
	for range 2 {
		go func() { claims <- claim(e) }()
	}
	first, second := <-claims, <-claims
	if (first == nil) == (second == nil) {
		t.Fatal("expected exactly one claim", first, second)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if claim(e) == nil {
		t.Fatal("replayed ambiguous dispatch after restart")
	}
	if err = e.ResolveOrder(ctx, a.ID, run.ID, "a", "completed", "reconciled"); err != nil {
		t.Fatal(err)
	}
	if err = e.ResolveOrder(ctx, a.ID, run.ID, "a", "rejected", "late"); err == nil {
		t.Fatal("replaced terminal decision")
	}
}

func TestDeploymentRevokedApproval(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	a, err := e.CreateTask(ctx, Task{Name: "pending", GoalDomain: GoalTrading, Status: StatusActive, ApprovalPolicy: ApprovalManual})
	if err != nil {
		t.Fatal(err)
	}
	run := TaskRun{TaskID: a.ID, ID: "run", Status: "pending_approval", ResultJSON: `{"context":{"pendingOrder":{"approvalId":"a"}}}`}
	if _, err = e.Store().RecordRun(ctx, run, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Pause(ctx, a.ID, "revoked"); err != nil {
		t.Fatal(err)
	}
	if err = e.ClaimOrder(ctx, a.ID, run.ID, "a", a.PolicyHash, e.now().Unix()); err == nil {
		t.Error("claimed after revocation")
	}
}

func TestDeploymentGrantDuringGuard(t *testing.T) {
	ctx := t.Context()
	var eng *Engine
	var id string
	calls := 0
	e, err := NewEngine(Config{DataDir: t.TempDir(), ReadPaperExposure: flatPaperExposure(time.Now), IsMacroWindow: func(context.Context, int, int, []string) (bool, string) {
		if _, err := eng.Pause(ctx, id, "revoked during guard"); err != nil {
			t.Fatal(err)
		}
		return false, ""
	}, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls++
		return RunOutput{Status: "completed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	eng = e
	defer e.Close()
	task, err := e.CreateTask(ctx, Task{Name: "binding", GoalDomain: GoalTrading, Status: StatusActive, Constraints: TaskConstraints{MacroBlackoutMin: 30}})
	if err != nil {
		t.Fatal(err)
	}
	id = task.ID
	if _, err = e.RunTaskNow(ctx, id, RunInput{TriggerSource: "agent_approved", queuedPolicy: task.PolicyHash}); err == nil || calls != 0 {
		t.Errorf("ran after revocation, calls=%d err=%v", calls, err)
	}
}

func TestDeploymentActivationScriptReview(t *testing.T) {
	ctx := t.Context()
	source := "original"
	e, err := NewEngine(Config{DataDir: t.TempDir(), ScriptSource: func(context.Context, string) (string, error) { return source, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	a, err := e.CreateTask(ctx, Task{Name: "script", GoalDomain: GoalTrading, Status: StatusDraft, Attachments: TaskAttachments{ScriptID: "sample"}})
	if err != nil {
		t.Fatal(err)
	}
	activate := Control{TaskID: a.ID, Action: "activate"}
	saved, _, err := e.ReviewControl(ctx, activate)
	if err != nil {
		t.Fatal(err)
	}
	source = "edited"
	if _, err = e.ApplyControl(ctx, saved, false); err == nil {
		t.Fatal("activated edited script")
	}
	fresh, _, err := e.ReviewControl(ctx, activate)
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.ApplyControl(ctx, fresh, false)
	if err != nil || out.Task.Status != StatusActive || out.Task.CheckSource("sample", source) != nil {
		t.Fatal("fresh review failed", err)
	}
}

func TestDeploymentLateResultIsolation(t *testing.T) {
	ctx := t.Context()
	var eng *Engine
	var replacement Task
	e, err := NewEngine(Config{DataDir: t.TempDir(), ReadPaperExposure: flatPaperExposure(time.Now), DomainRunner: func(_ context.Context, a Task, _ RunInput) (RunOutput, error) {
		if _, err := eng.Pause(ctx, a.ID, "revoked"); err != nil {
			t.Fatal(err)
		}
		var err error
		replacement, err = eng.Activate(ctx, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		return RunOutput{Status: "completed", RecommendPause: true, PauseReason: "old grant"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	eng = e
	defer e.Close()
	task, err := e.CreateTask(ctx, Task{Name: "old", GoalDomain: GoalTrading, Status: StatusActive, Constraints: TaskConstraints{StopOnReversal: true}})
	if err != nil {
		t.Fatal(err)
	}
	run, _ := e.RunTaskNow(ctx, task.ID, RunInput{TriggerSource: "manual"})
	current, err := e.Store().GetTask(ctx, task.ID)
	if err != nil || current.Status != StatusActive || current.RunCount != replacement.RunCount || current.PolicyHash != replacement.PolicyHash {
		t.Errorf("late result mutated new deployment: %s runs=%d %v", current.Status, current.RunCount, err)
	}
	runs, err := e.Store().ListRuns(ctx, task.ID, 10)
	if err != nil || len(runs) != 1 || runs[0].ID != run.ID {
		t.Error("lost original run evidence", err)
	}
}

func TestDeploymentRecheckAfterScriptRead(t *testing.T) {
	for _, change := range []string{"pause", "expire", "kill"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			now := time.Unix(1800000000, 0)
			var hook func()
			killed := false
			e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, IsKillActive: func(context.Context) bool { return killed }, ScriptSource: func(context.Context, string) (string, error) {
				if hook != nil {
					hook()
				}
				return "strategy", nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			a, err := e.CreateTask(ctx, Task{Name: "delayed", GoalDomain: GoalTrading, Status: StatusActive, Attachments: TaskAttachments{ScriptID: "s"}, Constraints: TaskConstraints{ExpiresAt: now.Unix() + 10}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.ActiveGrant(ctx, a.ID, a.PolicyHash); err != nil {
				t.Fatal(err)
			}
			hook = func() {
				switch change {
				case "pause":
					if _, err := e.Pause(ctx, a.ID, "stop"); err != nil {
						t.Fatal(err)
					}
				case "expire":
					now = now.Add(10 * time.Second)
				case "kill":
					killed = true
				}
			}
			if _, err = e.ActiveGrant(ctx, a.ID, a.PolicyHash); err == nil {
				t.Error("stale grant returned after script read")
			}
		})
	}
}

func TestDeploymentStaleEditAndOutboundRevocation(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	a, err := e.CreateTask(ctx, Task{Name: "alert", GoalDomain: GoalNotifications, Status: StatusActive, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecutionBinding: ExecutionBinding{NotificationChannels: []string{"telegram"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Store().RecordRun(ctx, TaskRun{ID: "prior", TaskID: a.ID, Status: "completed", RevisionVersion: a.ActiveRevision, StartedAt: time.Now().Unix(), FinishedAt: time.Now().Unix()}, 0); err != nil {
		t.Fatal(err)
	}
	if len(e.Store().RunNoticeChannels(ctx, "prior")) != 1 {
		t.Fatal("missing valid channel")
	}
	if _, err = e.Pause(ctx, a.ID, "revoke"); err != nil {
		t.Fatal(err)
	}
	if len(e.Store().RunNoticeChannels(ctx, "prior")) != 0 {
		t.Error("paused task retained outbound authority")
	}
	if _, err = e.Activate(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if len(e.Store().RunNoticeChannels(ctx, "prior")) != 0 {
		t.Error("new grant adopted previous notice")
	}
	a.GoalObjective = "stale"
	if _, err = e.Store().UpdateTask(ctx, a); err == nil {
		t.Error("edit from old grant replaced resumed deployment")
	}
}

func TestDeploymentOwnerReviewAndNoticeUpgrade(t *testing.T) {
	ctx := t.Context()
	source := "v1"
	cfg := Config{DataDir: t.TempDir(), ScriptSource: func(context.Context, string) (string, error) { return source, nil }}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if e != nil {
			e.Close()
		}
	}()
	a, err := e.CreateTask(ctx, Task{Name: "owner", GoalDomain: GoalTrading, ApprovalPolicy: ApprovalAuto, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, Attachments: TaskAttachments{ScriptID: "signal"}, ExecutionBinding: ExecutionBinding{NotificationChannels: []string{"telegram"}}})
	if err != nil {
		t.Fatal(err)
	}
	prepare := func() Control {
		c, _, err := e.ReviewControl(ctx, Control{Action: "activate", TaskID: a.ID})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := prepare()
	if _, err = e.ApplyControl(ctx, c, false); err == nil {
		t.Fatal("delegated activation of owner task")
	}
	source = "v2"
	if _, err = e.ActivateReviewed(ctx, c); err == nil {
		t.Fatal("activated changed script")
	}
	a, err = e.ActivateReviewed(ctx, prepare())
	if err != nil {
		t.Fatal(err)
	}
	record := func(id string) {
		if _, err = e.Store().RecordRun(ctx, TaskRun{ID: id, TaskID: a.ID, Status: "completed", RevisionVersion: a.ActiveRevision, StartedAt: time.Now().Unix(), FinishedAt: time.Now().Unix()}, 0); err != nil {
			t.Fatal(err)
		}
	}
	record("legacy")
	if _, err = e.Store().db.ExecContext(ctx, "ALTER TABLE task_runs DROP COLUMN deployment_policy"); err != nil {
		t.Fatal(err)
	}
	restart := func() {
		if err = e.Close(); err != nil {
			t.Fatal(err)
		}
		e, err = NewEngine(cfg)
		if err != nil {
			t.Fatal(err)
		}
	}
	restart()
	if len(e.Store().RunNoticeChannels(ctx, "legacy")) != 0 {
		t.Fatal("old run inherited authority")
	}
	record("current")
	restart()
	if list, err := e.Store().ListRuns(ctx, a.ID, 10); err != nil || len(list) != 2 || len(e.Store().RunNoticeChannels(ctx, "current")) != 1 {
		t.Fatalf("runs after upgrade: %d %v", len(list), err)
	}
}

func TestDeploymentFinalRunWaitsForApproval(t *testing.T) {
	for _, schedule := range []ScheduleKind{ScheduleOnce, ScheduleInterval} {
		t.Run(string(schedule), func(t *testing.T) {
			ctx := t.Context()
			cfg := Config{DataDir: t.TempDir(), ReadPaperExposure: flatPaperExposure(time.Now)}
			e, err := NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if e != nil {
					e.Close()
				}
			}()
			a, err := e.CreateTask(ctx, Task{Name: "final", GoalDomain: GoalTrading, Status: StatusActive, ScheduleKind: schedule, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, Constraints: TaskConstraints{MaxRuns: 1}})
			if err != nil {
				t.Fatal(err)
			}
			run := TaskRun{TaskID: a.ID, ID: "run", Status: "pending_approval", ResultJSON: `{"context":{"pendingOrder":{"approvalId":"a"}}}`}
			if _, err = e.Store().RecordRun(ctx, run, 0); err != nil {
				t.Fatal(err)
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			pending, err := e.Store().GetTask(ctx, a.ID)
			if err != nil || pending.Status != StatusActive || pending.NextRunAt != 0 {
				t.Fatalf("waiting status %s next %d %v", pending.Status, pending.NextRunAt, err)
			}
			if _, err = e.RunTaskNow(ctx, a.ID, RunInput{TriggerSource: "manual"}); err == nil {
				t.Fatal("repeated waiting run")
			}
			if err = e.ClaimOrder(ctx, a.ID, run.ID, "a", a.PolicyHash, e.now().Unix()); err != nil {
				t.Fatal(err)
			}
			if _, err = e.Store().db.ExecContext(ctx, "CREATE TRIGGER fail_finish BEFORE UPDATE OF status ON tasks WHEN NEW.status='completed' BEGIN SELECT RAISE(ABORT,'fault'); END"); err != nil {
				t.Fatal(err)
			}
			if err = e.ResolveOrder(ctx, a.ID, run.ID, "a", "completed", "done"); err == nil {
				t.Fatal("missed completion fault")
			}
			if _, err = e.Store().db.ExecContext(ctx, "DROP TRIGGER fail_finish"); err != nil {
				t.Fatal(err)
			}
			if err = e.ClaimOrder(ctx, a.ID, run.ID, "a", a.PolicyHash, e.now().Unix()); err == nil {
				t.Fatal("duplicate dispatch after failed completion")
			}
			if err = e.ResolveOrder(ctx, a.ID, run.ID, "a", "completed", "done"); err != nil {
				t.Fatal(err)
			}
			done, err := e.Store().GetTask(ctx, a.ID)
			if err != nil || done.Status != StatusCompleted || done.RunCount != 1 {
				t.Fatalf("status %s runs %d %v", done.Status, done.RunCount, err)
			}
		})
	}
}

func TestDeploymentGrantTelegramActions(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	tk, err := e.CreateTask(t.Context(), Task{Name: "Review", GoalDomain: GoalTrading, Status: StatusDraft, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"activate", "pause", "stop", "run_now"} {
		result, err := e.ControlFromTelegram(t.Context(), action, tk.ID, "test")
		if action == "activate" || action == "pause" {
			if err != nil || result.Task == nil || result.Task.ID != tk.ID {
				t.Fatalf("%s: %v", action, err)
			}
		} else if err == nil {
			t.Fatalf("accepted %s", action)
		}
	}
}

func TestDeploymentGrantScriptBeyondPage(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(1234567890, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	draft := Task{Name: "Grant", GoalDomain: GoalTrading, Status: StatusDraft, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecStandalone}
	for i := 0; i <= 200; i++ {
		draft.ID = fmt.Sprintf("tsk_%03d", i)
		if i == 200 {
			draft.Attachments.ScriptID = "momentum"
		}
		if _, err := e.CreateTask(ctx, draft); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.PauseForScript(ctx, "Momentum"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"tsk_000", "tsk_200"} {
		tk, err := e.Store().GetTask(ctx, id)
		if err != nil || tk.Tainted != (id == "tsk_200") {
			t.Fatalf("%s tainted=%v err=%v", id, tk.Tainted, err)
		}
	}
}

func TestDeploymentScheduleBeyondPage(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1900000000, 0)
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, ReadPaperExposure: flatPaperExposure(func() time.Time { return now })}
	calls := make(chan string, 2)
	cfg.DomainRunner = func(_ context.Context, a Task, _ RunInput) (RunOutput, error) {
		calls <- a.ID
		return RunOutput{Status: "completed"}, nil
	}
	open := func() *Engine {
		e, err := NewEngine(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	a, err := e.CreateTask(ctx, Task{Name: "Oldest", GoalDomain: GoalTrading, Status: StatusActive, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	for range 200 {
		if _, err = e.store.CreateTask(ctx, Task{Name: "Newer", GoalDomain: GoalNews, Status: StatusActive, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "news.story"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(24 * time.Hour)
	e = open()
	defer e.Close()
	if page, err := e.store.ListTasks(ctx, TaskFilter{}); err != nil || len(page) != 200 {
		t.Fatalf("dashboard page %d: %v", len(page), err)
	}
	rows, err := e.store.scheduledTasks(ctx)
	if err != nil || len(rows) != 201 {
		t.Fatalf("scheduler saw %d active tasks: %v", len(rows), err)
	}
	e.Tick(ctx)
	e.Tick(ctx)
	select {
	case id := <-calls:
		if id != a.ID {
			t.Fatal(id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missed overdue task")
	}
	for deadline := time.Now().Add(3 * time.Second); ; {
		got, err := e.store.GetTask(ctx, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.RunCount == 1 && got.NextRunAt > now.Unix() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("catch-up count=%d next=%d", got.RunCount, got.NextRunAt)
		}
		time.Sleep(time.Millisecond)
	}
	e.Tick(ctx)
	if len(calls) != 0 {
		t.Fatal("duplicate catch-up")
	}
}

func TestDeploymentActionBinding(t *testing.T) {
	n := WorkflowNode{ID: "order", Kind: NodeKindAction, Subtype: "trade_order"}
	for _, tc := range []struct {
		account string
		cfg     map[string]any
		ok      bool
	}{
		{"venue:one", map[string]any{"executionMode": "paper"}, false},
		{"", map[string]any{"executionMode": "live"}, false},
		{"venue:one", map[string]any{"accountId": "venue:two"}, false},
		{"venue:one", map[string]any{"executionMode": true}, false},
		{"venue:one", map[string]any{"executionMode": "live", "accountId": "venue:one"}, true},
		{"", map[string]any{"executionMode": "paper"}, true},
	} {
		n.Config = tc.cfg
		task := Task{GoalDomain: GoalTrading, ExecutionBinding: ExecutionBinding{AccountID: tc.account}, WorkflowGraph: &WorkflowGraph{Nodes: []WorkflowNode{n}}}
		if err := task.validateExecutionTarget(); (err == nil) != tc.ok {
			t.Errorf("%s %v: %v", tc.account, tc.cfg, err)
		}
	}
}

func TestPaperReviewDispatch(t *testing.T) {
	for _, scenario := range []string{"edited", "superseded", "expired", "stopped", "blocked", "limit", "interrupted", "admission", "single-order", "new-review-during-run"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			now := time.Unix(1780000000, 0)
			var e *Engine
			var draft Task
			var calls, notices int
			var stopped bool
			record := func() PaperReview {
				r, err := e.Store().RecordPaperReview(ctx, draft, PaperReview{AsOf: now.Unix(), Sources: "v1", Summary: "simulated"})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, ReadPaperExposure: flatPaperExposure(func() time.Time { return now }),
				IsKillActive: func(context.Context) bool { return stopped },
				IsMacroWindow: func(context.Context, int, int, []string) (bool, string) {
					switch scenario {
					case "edited":
						change := draft
						change.GoalObjective = "replacement"
						if _, err := e.Store().UpdateTask(ctx, change); err != nil {
							t.Fatal(err)
						}
					case "superseded":
						record()
					case "expired":
						now = now.Add(5 * time.Minute)
					case "stopped":
						stopped = true
					case "blocked":
						return true, "blackout"
					}
					return false, ""
				},
				DomainRunner: func(ctx context.Context, task Task, in RunInput) (RunOutput, error) {
					calls++
					if scenario == "new-review-during-run" {
						record()
					}
					if scenario == "single-order" || scenario == "new-review-during-run" {
						err := e.ClaimPaperOrder(ctx, task, in.RunID)
						if (err == nil) != (scenario == "single-order") {
							t.Errorf("unexpected first claim: %v", err)
						}
						if e.ClaimPaperOrder(ctx, task, in.RunID) == nil {
							t.Error("duplicate claim accepted")
						}
						if err != nil {
							return RunOutput{Status: "failed"}, err
						}
					}
					return RunOutput{Status: "completed"}, nil
				},
				NotifyHook: func(context.Context, Task, TaskRun) { notices++ },
			}
			open := func() *Engine {
				x, err := NewEngine(cfg)
				if err != nil {
					t.Fatal(err)
				}
				return x
			}
			e = open()
			defer func() { e.Close() }()
			var err error
			draft, err = e.CreateTask(ctx, Task{Name: "Reviewed", CreatedVia: "hub", GoalDomain: GoalTrading, Status: StatusDraft, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalManual, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, Constraints: TaskConstraints{MacroBlackoutMin: 30, MaxRuns: 1}})
			if err != nil {
				t.Fatal(err)
			}
			r := record()
			if scenario == "admission" {
				if _, err = e.Store().db.Exec(`CREATE TRIGGER fault BEFORE INSERT ON task_runs WHEN NEW.status='uncertain' BEGIN SELECT RAISE(ABORT,'fault'); END`); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "interrupted" {
				if _, err = e.Store().db.Exec(`CREATE TRIGGER fault BEFORE INSERT ON task_runs WHEN NEW.status='completed' BEGIN SELECT RAISE(ABORT,'fault'); END`); err != nil {
					t.Fatal(err)
				}
			}
			run, err := e.RunReviewedPaper(ctx, draft, r.ID, "v1")
			switch scenario {
			case "interrupted":
				if err == nil || run.Status != "uncertain" || calls != 1 {
					t.Fatal(run, err, calls)
				}
				if err = e.Close(); err != nil {
					t.Fatal(err)
				}
				e = open()
				runs, err := e.Store().ListRuns(ctx, draft.ID, 10)
				if err != nil || len(runs) != 1 || runs[0].Status != "uncertain" || runs[0].ID != run.ID || runs[0].ParentRunID != r.ID {
					t.Errorf("lost interrupted Paper run: %+v %v", runs, err)
				}
				if _, err = e.RunReviewedPaper(ctx, draft, r.ID, "v1"); err == nil || calls != 1 {
					t.Error("reused review")
				}
				if _, err = e.RunReviewedPaper(ctx, draft, record().ID, "v1"); err == nil || calls != 1 {
					t.Error("resubmitted despite an unresolved run")
				}
			case "admission":
				if err == nil || calls != 0 {
					t.Errorf("ran before admission was durable: %v, calls=%d", err, calls)
				}
				if _, err = e.Store().db.Exec("DROP TRIGGER fault"); err != nil {
					t.Fatal(err)
				}
				if _, err = e.RunReviewedPaper(ctx, draft, record().ID, "v1"); err != nil || calls != 1 {
					t.Errorf("safe fresh review failed: %v, calls=%d", err, calls)
				}
			case "single-order", "new-review-during-run":
				if calls != 1 || (err == nil) != (scenario == "single-order") {
					t.Errorf("wrong dispatch result: calls=%d err=%v", calls, err)
				}
			case "limit":
				if err != nil || calls != 1 {
					t.Fatal(run, err)
				}
				if _, err = e.RunReviewedPaper(ctx, draft, record().ID, "v1"); err == nil || calls != 1 {
					t.Error("fresh replay reset the run limit")
				}
			case "blocked":
				if err != nil || run.Status != "skipped" || notices != 0 || calls != 0 {
					t.Errorf("blocked import reached delivery hook: %d, calls=%d err=%v", notices, calls, err)
				}
			default:
				if err == nil || calls != 0 {
					t.Errorf("stale Paper dispatch, calls=%d err=%v", calls, err)
				}
			}
		})
	}
}

func TestDeploymentApprovalRiskRecheck(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1900000000, 0)
	loss := 10.0
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, ReadPaperExposure: func(_ context.Context, id string) (PaperExposure, error) {
		return PaperExposure{TaskID: id, AsOf: now, InitialCapitalUSD: 1000, OpenLossUSD: loss}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	a, err := e.CreateTask(ctx, Task{Name: "review", GoalDomain: GoalTrading, Status: StatusActive, Constraints: TaskConstraints{DailyLossCapUSD: 10}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Store().RecordRun(ctx, TaskRun{TaskID: a.ID, ID: "run", Status: "pending_approval", ResultJSON: `{"context":{"pendingOrder":{"approvalId":"a"}}}`}, 0); err != nil {
		t.Fatal(err)
	}
	claim := func() error { return e.ClaimOrder(ctx, a.ID, "run", "a", a.PolicyHash, now.Unix()) }
	if claim() == nil {
		t.Fatal("claim ignored open loss at daily cap")
	}
	loss = 1
	if err := claim(); err != nil {
		t.Fatal(err)
	}
	if claim() == nil {
		t.Fatal("duplicate claim")
	}
}

func TestDeploymentApprovalEventAfterCommit(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		return RunOutput{Status: "pending_approval", ResultJSON: `{"context":{"pendingOrder":{"approvalId":"review"}}}`}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	a, err := e.CreateTask(ctx, Task{Name: "waiting", GoalDomain: GoalPortfolio, Status: StatusActive, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	ch, stop := e.Subscribe()
	defer stop()
	run, err := e.RunTaskNow(ctx, a.ID, RunInput{})
	if err != nil || run.Status != "pending_approval" {
		t.Fatal(run, err)
	}
	count := 0
	for len(ch) > 0 {
		ev := <-ch
		if ev.Event == "task.approval.created" {
			count++
			if ev.ApprovalID != "review" || ev.TaskID != a.ID || e.CheckPendingOrder(ctx, a, run.ID, ev.ApprovalID, e.now().Unix()) != nil {
				t.Fatal("missing committed review", ev)
			}
		}
	}
	if count != 1 {
		t.Fatal("approval events", count)
	}
}

func TestC2StoppedRevision(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.Stop()
	for _, rollback := range []bool{false, true} {
		if _, _, err := e.SelectRevision(t.Context(), "missing", "rev", rollback); err == nil || err.Error() != "tasks stopped" {
			t.Errorf("stopped engine reached revision storage: %v", err)
		}
	}
}

func TestC2ExplicitRollback(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	a, err := e.CreateTask(ctx, Task{Name: "review", GoalDomain: GoalNews})
	if err != nil {
		t.Fatal(err)
	}
	rev, err := e.Store().CreateRevision(ctx, TaskRevision{TaskID: a.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.SelectRevision(ctx, a.ID, rev.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.SelectRevision(ctx, a.ID, "missing", true); err == nil {
		t.Fatal("missing target selected a different revision")
	}
	if cur, err := e.GetTask(ctx, a.ID); err != nil || cur.ActiveRevision != rev.Version {
		t.Fatalf("changed revision: %d, %v", cur.ActiveRevision, err)
	}
}

func TestAIRoleTaskPinsSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	var saved []Task
	for i := 1; i <= 2; i++ {
		task := Task{Name: fmt.Sprint("Role ", i), GoalDomain: GoalResearch, GoalObjective: "test", Status: StatusDraft, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, ExecMode: ExecAI, Attachments: TaskAttachments{AIProvider: fmt.Sprintf("account%d", i), AIModel: fmt.Sprintf("model%d", i)}}
		graph := DefaultWorkflowGraphForTask(task)
		for j := range graph.Nodes {
			if graph.Nodes[j].Kind == NodeKindAIGovernor {
				graph.Nodes[j].Config = map[string]any{"provider": "auto"}
			}
		}
		graph.Nodes = append(graph.Nodes, WorkflowNode{ID: "second", Kind: NodeKindAIGovernor, Subtype: "llm_eval", Config: map[string]any{"provider": "other", "model": "other-model"}})
		graph.Edges = append(graph.Edges, WorkflowEdge{ID: "second-edge", Source: "n_ai", Target: "second", Condition: EdgeOnSuccess})
		task.WorkflowGraph = &graph
		got, err := s.CreateTask(ctx, task)
		if err != nil {
			t.Fatal(err)
		}
		saved = append(saved, got)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = NewStore(dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, original := range saved {
		got, err := s.GetTask(ctx, original.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range got.WorkflowGraph.Nodes {
			if n.Kind != NodeKindAIGovernor {
				continue
			}
			ref, m, err := got.AISelection(n)
			if err != nil {
				t.Fatal(err)
			}
			if n.ID == "second" {
				if ref != "other" || m != "other-model" {
					t.Fatal("node lost override")
				}
			} else if ref != original.Attachments.AIProvider || m != original.Attachments.AIModel {
				t.Fatal("wrong inherited route")
			}
		}
		if _, _, err := got.AISelection(WorkflowNode{Config: map[string]any{"provider": "other"}}); err == nil {
			t.Fatal("partial binding inherited model")
		}
		before := ComputeTaskPolicyHash(got)
		got.Attachments.AIModel = "different"
		if before == ComputeTaskPolicyHash(got) {
			t.Fatal("changed model retained approval")
		}
	}
}

func TestPermissionsFinancialLifetime(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for _, tc := range []struct {
		name  string
		c     TaskConstraints
		allow bool
	}{
		{"unlimited", TaskConstraints{}, false},
		{"no spending limit", TaskConstraints{MaxRuns: 1}, false},
		{"no lifetime", TaskConstraints{MaxSpendUSD: 5}, false},
		{"one run", TaskConstraints{MaxRuns: 1, MaxSpendUSD: 5}, true},
		{"until deadline", TaskConstraints{ExpiresAt: time.Now().Unix() + 600, MaxSpendUSD: 5}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, err := e.CreateTask(ctx, Task{Name: tc.name, GoalDomain: GoalTrading, Status: StatusDraft, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalAuto, ExecutionBinding: ExecutionBinding{AccountID: "venue:desk", Venue: "lighter", Cluster: "testnet"}, Constraints: tc.c})
			if err != nil {
				t.Fatal(err)
			}
			review, _, err := e.ReviewControl(ctx, Control{TaskID: task.ID, Action: "activate"})
			if err != nil {
				t.Fatal(err)
			}
			current, err := e.ActivateReviewed(ctx, review)
			if (err == nil) != tc.allow {
				t.Fatalf("grant decision: %v", err)
			}
			if tc.allow {
				changed := current
				changed.Constraints.MaxSpendUSD++
				if e.CheckDeployment(ctx, changed) == nil {
					t.Error("accepted changed spending policy")
				}
				if _, err = e.Pause(ctx, task.ID, "owner"); err != nil {
					t.Fatal(err)
				}
				if _, err = e.ActivateReviewed(ctx, review); err == nil {
					t.Error("reused previous activation review")
				}
			}
		})
	}
}
func TestPermissionsRouteLossRestart(t *testing.T) {
	ctx := t.Context()
	available := true
	cfg := Config{DataDir: t.TempDir(), CheckAI: func(_ context.Context, ref, model string) error {
		if !available || ref != "original" || model != "pinned" {
			return fmt.Errorf("included usage unavailable")
		}
		return nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := e.CreateTask(ctx, Task{Name: "Scheduled", GoalDomain: GoalNews, ExecMode: ExecAI, Status: StatusDraft, Attachments: TaskAttachments{AIProvider: "original", AIModel: "pinned"}})
	if err != nil {
		t.Fatal(err)
	}
	active, err := e.Activate(ctx, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.Close()
	available = false
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.RunTaskNow(ctx, draft.ID, RunInput{TriggerSource: "scheduler", queuedPolicy: active.PolicyHash}); err == nil {
		t.Error("lost route still ran")
	}
	paused, err := e.GetTask(ctx, draft.ID)
	if err != nil || paused.Status != StatusPaused {
		t.Errorf("lost authority did not pause: %v %v", paused.Status, err)
	}
	e.Close()
	available = true
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, err = e.ActiveGrant(ctx, draft.ID, active.PolicyHash); err == nil {
		t.Fatal("restart revived grant")
	}
}

func TestPaperSignalDraftScriptReview(t *testing.T) {
	ctx := t.Context()
	source := "first"
	e, err := NewEngine(Config{DataDir: t.TempDir(), ScriptSource: func(context.Context, string) (string, error) { return source, nil }, ResearchTarget: func(string, string) (string, error) { return "local\x00http://127.0.0.1:11434/v1", nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	j, err := e.CreateTask(ctx, Task{Name: "VWAP", Status: StatusDraft, GoalDomain: GoalResearch, GoalObjective: "classify", ExecMode: ExecAI, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 60}, Constraints: TaskConstraints{MaxRuns: 1, ExpiresAt: time.Now().Unix() + 600}, Attachments: TaskAttachments{AIProvider: "local", AIModel: "Qwen"}, WorkflowGraph: &WorkflowGraph{Version: 1, Nodes: []WorkflowNode{{ID: "bars", Kind: NodeKindCondition, Subtype: "fasedscript", Config: map[string]any{"scriptId": "vwap", "evalMode": "bar_close"}}, {ID: "result", Kind: NodeKindAIGovernor, Subtype: "classification"}}, Edges: []WorkflowEdge{{ID: "e", Source: "bars", Target: "result", Condition: EdgeOnSuccess}}}})
	if err != nil {
		t.Fatal(err)
	}
	a := Control{TaskID: j.ID, Action: "activate"}
	review, _, err := e.ReviewControl(ctx, a)
	if err != nil || review.Policy != j.PolicyHash || j.Attachments.GrantID != "" {
		t.Fatal("saved draft differs from owner review", err)
	}
	source = "changed"
	if _, err = e.QuickStart(ctx, review, "session"); err == nil {
		t.Fatal("stale script review accepted")
	}
	saved, err := e.SaveEdit(ctx, j)
	if err != nil || saved.PolicyHash == j.PolicyHash {
		t.Fatal("save did not refresh the script binding", err)
	}
	review, _, err = e.ReviewControl(ctx, a)
	if err != nil || review.Policy != saved.PolicyHash {
		t.Fatal("new review differs", err)
	}
	active, err := e.QuickStart(ctx, review, "session")
	if err != nil || active.Status != StatusActive || active.CheckSource("vwap", source) != nil {
		t.Fatal("fresh draft could not start", err)
	}
	paused, err := e.Pause(ctx, j.ID, "review")
	if err != nil {
		t.Fatal(err)
	}
	paused.Constraints.MaxRuns = 2
	saved, err = e.SaveEdit(ctx, paused)
	if err != nil || saved.Status != StatusPaused || saved.Attachments.GrantID != "" {
		t.Fatal("edit must stay paused without authority", err)
	}
	review, _, err = e.ReviewControl(ctx, a)
	if err != nil || saved.CheckActivationReview(review, true, true, false) != nil {
		t.Fatal("paused revision lost script review", err)
	}
	source = "changed again"
	if _, err = e.QuickStart(ctx, review, "session"); err == nil {
		t.Fatal("stale paused script review accepted")
	}

	ended, err := e.store.SetTaskStatus(ctx, j.ID, StatusCompleted, "")
	if err != nil {
		t.Fatal(err)
	}
	ended.Constraints.MaxRuns++
	saved, err = e.SaveEdit(ctx, ended)
	if err != nil || saved.Status != StatusCompleted || saved.Attachments.GrantID != "" || saved.NextRunAt != 0 {
		t.Fatal("editing a completed source must not issue authority or schedule it", err)
	}
	review, _, err = e.ReviewControl(ctx, a)
	if err != nil || review.Policy != saved.PolicyHash || saved.CheckSource("vwap", source) != nil {
		t.Fatal("renewed research lost its script binding", err)
	}
	source = "changed after renewal"
	if _, err = e.QuickStart(ctx, review, "session"); err == nil {
		t.Fatal("renewal accepted a stale script")
	}

}
