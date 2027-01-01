package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func testLocalTarget(string, string) (string, error) { return "this-host", nil }
func grantDraft(t *testing.T, e *Engine) Task {
	t.Helper()
	j, err := e.CreateTask(t.Context(), Task{Name: "Briefing", GoalObjective: "Review news", GoalDomain: GoalResearch, ExecMode: ExecAI, Status: StatusDraft, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}, Constraints: TaskConstraints{MaxRuns: 3, ExpiresAt: e.now().Unix() + 3600}, Attachments: TaskAttachments{AIProvider: "acct", AIModel: "local1"}, WorkflowGraph: &WorkflowGraph{Version: 1, Nodes: []WorkflowNode{{ID: "read", Kind: NodeKindData, Subtype: "world_intel"}, {ID: "draft", Kind: NodeKindAIGovernor, Subtype: "generation"}}, Edges: []WorkflowEdge{{ID: "e", Source: "read", Target: "draft", Condition: EdgeOnSuccess}}}})
	if err != nil {
		t.Fatal(err)
	}
	return j
}
func grantReview(t *testing.T, e *Engine, j Task) Task {
	t.Helper()
	a, _, err := e.ReviewControl(t.Context(), Control{TaskID: j.ID, Action: "activate"})
	if err != nil {
		t.Fatal(err)
	}
	v, err := e.ActivateReviewed(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func due(j Task) RunInput {
	return RunInput{TriggerSource: "scheduler", queuedAt: j.NextRunAt, queuedPolicy: j.PolicyHash}
}
func TestResearchScheduledGrant(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	calls := 0
	cfg := Config{ResearchTarget: testLocalTarget, DataDir: t.TempDir(), Now: func() time.Time { return now }, CheckAI: func(context.Context, string, string) error { return nil }, DomainRunner: func(ctx context.Context, j Task, in RunInput) (RunOutput, error) {
		calls++
		return RunOutput{Status: "completed", ResultJSON: "{}"}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { e.Close() }()
	j := grantDraft(t, e)
	if !j.NeedsOwnerStepUpToActivate() {
		t.Error("no research owner confirmation")
	}
	if _, err = e.Activate(ctx, j.ID); err == nil {
		t.Fatal("unreviewed grant")
	}
	j = grantReview(t, e, j)
	if _, err = e.RunTaskNow(ctx, j.ID, due(j)); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	if _, err = e.RunTaskNow(ctx, j.ID, due(j)); err == nil || calls != 1 {
		t.Fatal("replayed")
	}
	e.Close()
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := e.Store().ListRuns(ctx, j.ID, 10)
	if err != nil || len(rows) != 1 || rows[0].Status != "completed" {
		t.Fatal(rows, err)
	}
	j, _ = e.GetTask(ctx, j.ID)
	now = now.Add(300 * time.Second)
	if _, err = e.Pause(ctx, j.ID, "revoke"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.RunTaskNow(ctx, j.ID, due(j)); err == nil || calls != 1 {
		t.Fatal("revoked")
	}
	v := grantReview(t, e, j)
	if _, err = e.RunTaskNow(ctx, j.ID, due(j)); err == nil || calls != 1 || v.PolicyHash == j.PolicyHash {
		t.Fatal("stale review")
	}
	now = now.Add(2 * time.Hour)
	if _, err = e.RunTaskNow(ctx, j.ID, due(v)); err == nil || calls != 1 {
		t.Fatal("expired")
	}
}
func TestResearchLateGrant(t *testing.T) {
	for _, mode := range []string{"revoke", "expiry", "quota", "cancel", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			now := time.Now()
			runctx, cancel := context.WithCancel(ctx)
			defer cancel()
			var e *Engine
			var err error
			e, err = NewEngine(Config{ResearchTarget: testLocalTarget, DataDir: t.TempDir(), Now: func() time.Time { return now }, CheckAI: func(context.Context, string, string) error { return nil }, DomainRunner: func(call context.Context, j Task, _ RunInput) (RunOutput, error) {
				switch mode {
				case "revoke":
					_, _ = e.Pause(ctx, j.ID, "revoke")
				case "expiry":
					now = now.Add(time.Hour)
				case "quota":
					return RunOutput{}, errors.New("quota unavailable")
				case "deadline":
					<-call.Done()
				case "cancel":
					cancel()
				}
				return RunOutput{Status: "completed", ResultJSON: "late answer"}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			j := grantReview(t, e, grantDraft(t, e))
			if mode == "deadline" {
				now = time.Unix(j.Constraints.ExpiresAt, 0).Add(-250 * time.Millisecond)
			}
			r, _ := e.RunTaskNow(runctx, j.ID, due(j))
			v, _ := e.GetTask(ctx, j.ID)
			rs, _ := e.Store().ListRuns(ctx, j.ID, 10)
			if mode == "deadline" && (len(rs) != 1 || rs[0].Error != "research deadline expired") {
				t.Fatal("wrong deadline diagnostic", r.Error)
			}
			if r.Status == "completed" || r.ResultJSON != "" || v.Status == StatusActive || len(rs) != 1 || strings.Contains(rs[0].ResultJSON, "late") {
				t.Fatal(r, v.Status, rs)
			}
		})
	}
}

func TestResearchInterruptedClaim(t *testing.T) {
	ctx := t.Context()
	cfg := Config{ResearchTarget: testLocalTarget, DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) { return RunOutput{Status: "completed"}, nil }}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	j := grantReview(t, e, grantDraft(t, e))
	id, err := e.store.admitTrigger(ctx, j, "schedule:"+j.PolicyHash, j.NextRunAt, "", "scheduler")
	if err != nil || id == "" {
		t.Fatal(err)
	}
	e.Close()
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	cur, err := e.GetTask(ctx, j.ID)
	if err != nil || cur.Status != StatusPaused || cur.NextRunAt != 0 {
		t.Fatal(cur.Status, err)
	}
	if _, err = e.RunTaskNow(ctx, j.ID, due(j)); err == nil {
		t.Fatal("repeated interrupted job")
	}
	rows, err := e.store.ListRuns(ctx, j.ID, 10)
	if err != nil || len(rows) != 1 || rows[0].ID != id || rows[0].Status != "uncertain" {
		t.Fatal(rows, err)
	}
	fresh := grantReview(t, e, cur)
	if r, err := e.RunTaskNow(ctx, j.ID, due(fresh)); err != nil || r.ID == id || r.Status != "completed" {
		t.Fatal(r, err)
	}
}

func TestResearchGrantBoundaries(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	calls := 0
	target := "local-A"
	cfg := Config{ResearchTarget: func(string, string) (string, error) { return target, nil }, DataDir: t.TempDir(), Now: func() time.Time { return now }, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls++
		return RunOutput{Status: "completed"}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	j := grantReview(t, e, grantDraft(t, e))
	for _, mutate := range []func(*Task){
		func(v *Task) { v.Attachments.GrantID = "" },
		func(v *Task) { v.GoalObjective = "other" },
		func(v *Task) { v.Attachments.AIModel = "paid" },
		func(v *Task) { v.Attachments.AIProvider = "new account" },
		func(v *Task) { v.Constraints.MaxSpendUSD = 1 },
		func(v *Task) { v.Constraints.ExpiresAt++ },
		func(v *Task) { v.ScheduleSpec.IntervalSec++ },
		func(v *Task) { v.ActiveRevision++ },
	} {
		v := j
		mutate(&v)
		if e.store.checkResearchGrant(v) == nil {
			t.Fatal("widened grant")
		}
	}
	other := grantReview(t, e, grantDraft(t, e))
	release, err := e.reserveResearch(j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.RunTaskNow(ctx, other.ID, due(other)); err == nil || calls != 0 {
		t.Fatal("parallel admission")
	}
	release()
	target = "local-B"
	if _, err = e.RunTaskNow(ctx, j.ID, due(j)); err == nil || calls != 0 {
		t.Fatal("host change")
	}
	cur, _ := e.GetTask(ctx, j.ID)
	if cur.Status != StatusPaused {
		t.Fatal(cur.Status)
	}
	target = "local-A"
	day := now.Unix() - now.Unix()%86400
	for i := 0; i < 24; i++ {
		if _, err = e.store.db.Exec("INSERT INTO task_signal_dedupe VALUES('@research','daily',?,?,?)", day, i, now.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = e.RunTaskNow(ctx, other.ID, due(other)); !errors.Is(err, errResearchQuota) || calls != 0 {
		t.Fatal(err, calls)
	}
	cur, _ = e.GetTask(ctx, other.ID)
	if cur.Status != StatusPaused {
		t.Fatal(cur.Status)
	}
}

// Simulate the provider disappearing between the engine's final check and
// receipt persistence. No successful event may escape the transaction.
func TestResearchCommitRevocation(t *testing.T) {
	target := "local"
	e, err := NewEngine(Config{DataDir: t.TempDir(), ResearchTarget: func(string, string) (string, error) { return target, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := t.Context()
	j := grantReview(t, e, grantDraft(t, e))
	id, err := e.store.admitTrigger(ctx, j, "schedule:"+j.PolicyHash, j.NextRunAt, "", "scheduler")
	if err != nil || id == "" {
		t.Fatal(err)
	}
	target = "other"
	_, err = e.store.recordRun(ctx, TaskRun{ID: id, TaskID: j.ID, TriggerSource: "scheduler", Status: "completed", ResultJSON: "late"}, 0, true, &j)
	if !errors.Is(err, errRunReplaced) {
		t.Fatal("successful receipt could still be published", err)
	}
}

func TestResearchMCPAuthorization(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir(), ResearchTarget: testLocalTarget})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	j := grantDraft(t, e)
	for _, tool := range []any{"draft_task", "call_external_mcp_tool", "execute_order", "sign", "secrets", "change_policy", []string{"get_world_intel", "draft_swap"}} {
		j.WorkflowGraph.Nodes[0].Config = map[string]any{"mcpRead": tool}
		if j.CheckResearchGraph() == nil {
			t.Errorf("accepted unreviewable tool %v", tool)
		}
	}
	j.WorkflowGraph.Nodes[0].Config = map[string]any{"mcpRead": "get_world_intel"}
	if err = j.CheckResearchGraph(); err != nil {
		t.Fatal(err)
	}
	j.WorkflowGraph.Nodes[1].Config = j.WorkflowGraph.Nodes[0].Config
	if j.CheckResearchGraph() == nil {
		t.Error("accepted second tool on inference node")
	}
}

func TestResearchMCPSingleClaim(t *testing.T) {
	ctx := t.Context()
	calls := 0
	e, err := NewEngine(Config{DataDir: t.TempDir(), ResearchTarget: testLocalTarget, DomainRunner: func(ctx context.Context, j Task, in RunInput) (RunOutput, error) {
		calls++
		copyIn := in
		copyIn.RunID = "wrong"
		if copyIn.ClaimIntelRead(ctx) == nil {
			t.Fatal("forged run id")
		}
		copied := in
		if (in.ClaimIntelRead(ctx) == nil) != j.intelRead() || copied.ClaimIntelRead(ctx) == nil {
			t.Fatal("unexpected grant or replay")
		}
		return RunOutput{Status: "completed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	j := grantReview(t, e, grantDraft(t, e))
	if _, err = e.RunTaskNow(ctx, j.ID, due(j)); err != nil {
		t.Fatal(err)
	}
	j, err = e.GetTask(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	old := j
	j.WorkflowGraph.Nodes[0].Config = map[string]any{"mcpRead": "get_world_intel"}
	j, err = e.SaveEdit(ctx, j)
	if err != nil || j.Status != StatusDraft || j.Attachments.GrantID != "" {
		t.Fatal("new read retained approval", err)
	}
	if _, err = e.RunTaskNow(ctx, j.ID, due(old)); err == nil {
		t.Fatal("reused old grant")
	}
	j = grantReview(t, e, j)
	if _, err = e.RunTaskNow(ctx, j.ID, due(j)); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
}

func TestIsolatedResearchCannotBorrowLocalGrant(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir(), ResearchTarget: testLocalTarget})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	j := grantDraft(t, e)
	for _, runtime := range []string{"codex", "antigravity", "other"} {
		j.WorkflowGraph.Nodes[1].Config = map[string]any{"isolatedRuntime": runtime}
		if _, err = e.store.researchScope(j); err == nil {
			t.Errorf("%s silently inherited local admission", runtime)
		}
	}
}

func TestRetiredResearchRoute(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir(), ResearchTarget: testLocalTarget})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	j := grantDraft(t, e)
	for _, name := range []string{"codex", "antigravity", "other"} {
		j.WorkflowGraph.Nodes[1].Config = map[string]any{"isolatedRuntime": name, "disclosure": "redacted-news-v1"}
		if err := j.CheckResearchGraph(); err == nil || !strings.Contains(err.Error(), "fresh review") {
			t.Errorf("legacy %s was not stopped before routing: %v", name, err)
		}
	}
}

func TestSharedResearchPins(t *testing.T) {
	ctx := t.Context()
	var models []string
	e, err := NewEngine(Config{DataDir: t.TempDir(), ResearchTarget: testLocalTarget, CheckAI: func(_ context.Context, ref, model string) error {
		if ref != "acct" || (model != "local1" && model != "local2") {
			return errors.New("unreviewed route")
		}
		return nil
	}, DomainRunner: func(ctx context.Context, j Task, in RunInput) (RunOutput, error) {
		if err := in.CheckResearchLease(ctx); err != nil {
			return RunOutput{}, err
		}
		ref, model, err := j.AISelection(j.WorkflowGraph.Nodes[1])
		if err != nil || ref != "acct" {
			t.Fatalf("routing %q %v", ref, err)
		}
		models = append(models, model)
		return RunOutput{Status: "completed", ResultJSON: "{}"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	seen := map[string]bool{}
	for _, model := range []string{"local1", "local1", "local2"} {
		j := grantDraft(t, e)
		j.Attachments.AIModel = model
		j, err = e.SaveEdit(ctx, j)
		if err != nil {
			t.Fatal(err)
		}
		j = grantReview(t, e, j)
		id := j.Attachments.GrantID
		if id == "" || seen[id] {
			t.Fatal("grant reused")
		}
		seen[id] = true
		if _, err = e.RunTaskNow(ctx, j.ID, due(j)); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(models, ",") != "local1,local1,local2" {
		t.Fatal(models)
	}
}

func TestResearchTickAtExpiry(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, ResearchTarget: testLocalTarget, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		t.Error("expired run dispatched")
		return RunOutput{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	j := grantReview(t, e, grantDraft(t, e))
	now = time.Unix(j.Constraints.ExpiresAt, 0)
	e.Tick(t.Context())
	got, err := e.GetTask(t.Context(), j.ID)
	if err != nil || got.Status != StatusStopped || got.NextRunAt != 0 || got.LastError != "task expired" || got.RunCount != 0 {
		t.Fatal(got.Status, got.NextRunAt, got.LastError, err)
	}
	if _, err = e.ActiveGrant(t.Context(), j.ID, j.PolicyHash); err == nil {
		t.Fatal("expired grant still active")
	}
}

func TestResearchPreflightInvalidDownstreamPin(t *testing.T) {
	j := Task{GoalDomain: GoalResearch, ExecMode: ExecAI, Attachments: TaskAttachments{AIProvider: "one", AIModel: "small"}, WorkflowGraph: &WorkflowGraph{Version: 1, Nodes: []WorkflowNode{{ID: "read", Kind: NodeKindData, Subtype: "world_intel"}, {ID: "first", Kind: NodeKindAIGovernor, Subtype: "analysis"}, {ID: "last", Kind: NodeKindAIGovernor, Subtype: "generation", Config: map[string]any{"provider": "two"}}}, Edges: []WorkflowEdge{{ID: "a", Source: "read", Target: "first", Condition: EdgeOnSuccess}, {ID: "b", Source: "first", Target: "last", Condition: EdgeOnSuccess}}}}
	if j.CheckResearchGraph() == nil {
		t.Fatal("incomplete downstream pin allowed before first inference")
	}
	j.WorkflowGraph.Nodes[2].Config["model"] = "large"
	if err := j.CheckResearchGraph(); err != nil {
		t.Fatal(err)
	}
}

func TestReportTemplateNeedsResearchRoute(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Store().Close()
	for _, id := range []string{"tpl-daily-briefing", "tpl-research-swarm"} {
		j, err := e.InstantiateTemplate(t.Context(), id, Task{})
		if err != nil {
			t.Fatal(id, err)
		}
		if e.CheckDeployment(t.Context(), j) == nil {
			t.Error(id, "empty governor input accepted for a report")
		}
		if _, err = e.Activate(t.Context(), j.ID); err == nil {
			t.Error(id, "activated without research graph")
		}
	}
	j, err := e.CreateTask(t.Context(), Task{Name: "Missing governor", GoalObjective: "Review signal", GoalDomain: GoalResearch, ExecMode: ExecAI, ScheduleKind: ScheduleOnce})
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.RunTaskNow(t.Context(), j.ID, RunInput{TriggerSource: "manual"})
	if err == nil && r.Status != "failed" {
		t.Fatal("missing governor reported success", r.Status)
	}
}

func TestMixedResearchRoutePreflight(t *testing.T) {
	ctx := t.Context()
	allowed := false
	calls := 0
	e, err := NewEngine(Config{DataDir: t.TempDir(), ResearchTarget: func(ref, model string) (string, error) {
		switch {
		case ref == "acct" && model == "local1":
			return "local", nil
		case ref == "subscription" && model == "analysis" && allowed:
			return "included", nil
		default:
			return "", errors.New("unavailable")
		}
	}, CheckAI: func(context.Context, string, string) error { return nil }, DomainRunner: func(ctx context.Context, j Task, in RunInput) (RunOutput, error) {
		calls++
		for i, want := range []string{"acct", "subscription"} {
			ref, _, err := j.AISelection(j.WorkflowGraph.Nodes[i+1])
			if err != nil || ref != want {
				t.Fatal("changed route", ref, err)
			}
		}
		return RunOutput{Status: "completed", ResultJSON: "{}"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	j := grantDraft(t, e)
	j.WorkflowGraph.Nodes[1].Subtype = "analysis"
	j.WorkflowGraph.Nodes = append(j.WorkflowGraph.Nodes, WorkflowNode{ID: "report", Kind: NodeKindAIGovernor, Subtype: "generation", Config: map[string]any{"provider": "subscription", "model": "analysis"}})
	j.WorkflowGraph.Edges = append(j.WorkflowGraph.Edges, WorkflowEdge{ID: "next", Source: "draft", Target: "report", Condition: EdgeOnSuccess})
	j, err = e.SaveEdit(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.RunTaskNow(ctx, j.ID, RunInput{TriggerSource: "manual"}); err == nil || calls != 0 {
		t.Fatal("ran a partial workflow before checking subscription", calls)
	}
	allowed = true
	if _, err = e.RunTaskNow(ctx, j.ID, RunInput{TriggerSource: "manual"}); err != nil || calls != 1 {
		t.Fatal(calls, err)
	}
}

func TestExampleScope(t *testing.T) {
	job := Task{ExecMode: ExecAI, Status: StatusDraft, GoalDomain: GoalResearch, GoalObjective: "Read", Attachments: TaskAttachments{AIProvider: "one", AIModel: "fast"}, WorkflowGraph: &WorkflowGraph{Nodes: []WorkflowNode{{ID: "data", Kind: NodeKindData, Subtype: "sample", Config: map[string]any{"headline": "fictional"}}, {ID: "first", Kind: NodeKindAIGovernor, Subtype: "generation"}}}}
	in := RunInput{TriggerSource: "manual", ExamplePolicy: ComputeTaskPolicyHash(job)}
	if !in.matchesExample(job) {
		t.Fatal("manual example refused")
	}
	job.GoalObjective = "Different"
	if in.matchesExample(job) {
		t.Fatal("edited example admitted")
	}
	job.WorkflowGraph.Nodes[0].Subtype = "world_intel"
	in.ExamplePolicy = ComputeTaskPolicyHash(job)
	if in.matchesExample(job) {
		t.Fatal("live feed admitted")
	}
}

func TestResearchGrantRequiresIssuedIdentity(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir(), ResearchTarget: testLocalTarget, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	j := grantReview(t, e, grantDraft(t, e))
	if err = e.store.checkResearchGrant(j); err != nil {
		t.Fatal(err)
	}
	_, scope, ok := strings.Cut(j.Attachments.GrantID, ".")
	if !ok {
		t.Fatal("missing scope")
	}
	j.Attachments.GrantID = "." + scope
	j.PolicyHash = ComputeTaskPolicyHash(j)
	if e.store.checkResearchGrant(j) == nil {
		t.Fatal("scope with missing grant identity accepted")
	}
}

func TestResearchManualHandoff(t *testing.T) {
	destination := "first"
	checked := false
	e, err := NewEngine(Config{DataDir: t.TempDir(), ResearchTarget: func(string, string) (string, error) { return destination, nil }, DomainRunner: func(ctx context.Context, _ Task, in RunInput) (RunOutput, error) {
		if err := in.CheckResearchLease(ctx); err != nil {
			return RunOutput{}, err
		}
		checked = true
		destination = "changed"
		return RunOutput{Status: "completed", ResultJSON: "{}"}, in.CheckResearchLease(ctx)
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job := grantDraft(t, e)
	run, err := e.RunTaskNow(t.Context(), job.ID, RunInput{TriggerSource: "manual"})
	if !checked || (err == nil && run.Status != "failed") {
		t.Fatalf("changed destination accepted or lease never checked: %v %v %s", checked, err, run.Status)
	}
}

func TestResearchWaitFirstInterval(t *testing.T) {
	now := time.Now()
	e, err := NewEngine(Config{ResearchTarget: testLocalTarget, DataDir: t.TempDir(), Now: func() time.Time { return now }, CheckAI: func(context.Context, string, string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	j := grantDraft(t, e)
	old := j.PolicyHash
	if err = json.Unmarshal([]byte(`{"intervalSec":300,"waitFirstInterval":true}`), &j.ScheduleSpec); err != nil {
		t.Fatal(err)
	}
	j, err = e.Store().UpdateTask(t.Context(), j)
	if err != nil || j.PolicyHash == old {
		t.Fatal("delay not included in policy", err)
	}
	j = grantReview(t, e, j)
	if j.NextRunAt != now.Unix()+300 {
		t.Fatal("started immediately")
	}
	if _, err = e.RunTaskNow(t.Context(), j.ID, due(j)); err == nil {
		t.Fatal("early scheduler admission")
	}
	now = now.Add(300 * time.Second)
	if _, err = e.store.admitTrigger(t.Context(), j, "schedule:"+j.PolicyHash, j.NextRunAt, "", "scheduler"); err != nil {
		t.Fatal(err)
	}
}
