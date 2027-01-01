package workflows

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/permissions"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestAIRoleGraphDispatch(t *testing.T) {
	var calls []string
	runtime := Runtime{Tasks: func() (*tasks.Engine, error) { return nil, nil }, Ask: func(_ context.Context, job tasks.Task, _, _ string, _ map[string]any) (Answer, error) {
		calls = append(calls, job.Attachments.AIProvider+"/"+job.Attachments.AIModel)
		return Answer{Text: "APPROVE: synthetic"}, nil
	}}
	job := tasks.Task{GoalDomain: tasks.GoalResearch, ExecMode: tasks.ExecAI, Attachments: tasks.TaskAttachments{AIProvider: "first", AIModel: "fast"}, WorkflowGraph: &tasks.WorkflowGraph{
		Version: 1, Nodes: []tasks.WorkflowNode{
			{ID: "start", Kind: tasks.NodeKindTrigger, Subtype: "interval"},
			{ID: "one", Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval", Config: map[string]any{"provider": "auto"}},
			{ID: "two", Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval", Config: map[string]any{"provider": "second", "model": "deep"}},
		}, Edges: []tasks.WorkflowEdge{{ID: "e1", Source: "start", Target: "one", Condition: tasks.EdgeOnSuccess}, {ID: "e2", Source: "one", Target: "two", Condition: tasks.EdgeOnSuccess}},
	}}
	_, err := runtime.RunGraph(t.Context(), job, tasks.RunInput{})
	if err != nil || len(calls) != 2 || calls[0] != "first/fast" || calls[1] != "second/deep" {
		t.Fatalf("routes: %v %v", calls, err)
	}
	calls = nil
	delete(job.WorkflowGraph.Nodes[2].Config, "model")
	if _, err := runtime.RunGraph(t.Context(), job, tasks.RunInput{}); err == nil || len(calls) != 0 {
		t.Errorf("partial route consumed upstream inference: %v %v", calls, err)
	}
	job.WorkflowGraph.Nodes[2].Config["model"] = "deep"
	for _, key := range []string{"prompt", "model", "recipient", "walletHandle", "venue", "symbol", "failClosed", "notionalUsd", "entryPrice", "side", "params", "scriptId", "limit", "interval", "evalMode"} {
		calls = nil
		job.WorkflowGraph.Edges[1].PayloadMap = map[string]string{key: "answer"}
		if _, err := runtime.RunGraph(t.Context(), job, tasks.RunInput{}); err == nil || len(calls) != 0 {
			t.Errorf("accepted dynamic %s", key)
		}
	}
}

func TestGovernorSingleDecision(t *testing.T) {
	for _, bad := range []string{`{"approved":true,"decision":"reject"}`, `{"approved":false,"approved":true}`, `{"Approved":true}`, `{"approved":true,"amount":999}`, "APPROVE: yes\nVETO: no", "APPROVE:", "ALLOW: ok PAUSE: wait"} {
		if yes, explicit := parseAIGovernorVerdict(bad); yes || explicit {
			t.Errorf("accepted ambiguous decision %q", bad)
		}
	}
	for _, good := range []string{"APPROVE: within bounds", `{"approved":true}`, `{"decision":"allow"}`} {
		if yes, explicit := parseAIGovernorVerdict(good); !yes || !explicit {
			t.Errorf("refused %q", good)
		}
	}
}

func TestFailedGovernorNodeFailsRun(t *testing.T) {
	rt := Runtime{Tasks: func() (*tasks.Engine, error) { return nil, nil }, Ask: func(context.Context, tasks.Task, string, string, map[string]any) (Answer, error) {
		return Answer{}, context.Canceled
	}}
	task := tasks.Task{GoalDomain: tasks.GoalTrading, ExecMode: tasks.ExecHybrid, WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{
		{ID: "start", Kind: tasks.NodeKindTrigger, Subtype: "interval"},
		{ID: "risk", Kind: tasks.NodeKindAIGovernor, Subtype: "risk_gate"},
	}, Edges: []tasks.WorkflowEdge{{ID: "link", Source: "start", Target: "risk", Condition: tasks.EdgeAlways}}}}
	out, err := rt.RunGraph(t.Context(), task, tasks.RunInput{})
	if err == nil || out.Status != "failed" || !out.RecommendPause {
		t.Fatal(out.Status, out.ActionTaken, err)
	}
}

func TestGovernorProviderUsage(t *testing.T) {
	for _, tc := range []struct {
		text        string
		cost        int64
		block, fail bool
	}{
		{"APPROVE: local", 0, false, false},
		{"APPROVE: paid", 791, false, false},
		{"PAUSE: wait", 58, true, false},
		{"APPROVE: paid VETO: contradictory", 67, true, false},
		{"", 31, true, true},
		{"APPROVE: invalid price", -1, true, true},
	} {
		rt := Runtime{Tasks: func() (*tasks.Engine, error) { return nil, nil }, Ask: func(context.Context, tasks.Task, string, string, map[string]any) (Answer, error) {
			return Answer{Text: tc.text, InputTokens: 7, OutputTokens: 3, CostMicroUSD: tc.cost}, nil
		}}
		out, err := rt.Govern(t.Context(), tasks.Task{GoalDomain: tasks.GoalTrading}, nil, nil, tasks.RunOutput{CostMicroUSD: 100}, tasks.RunInput{})
		if (err != nil) != tc.fail || out.RecommendPause != tc.block || out.CostMicroUSD != max(0, tc.cost) {
			t.Errorf("%q: cost %d pause %v error %v", tc.text, out.CostMicroUSD, out.RecommendPause, err)
		}
	}
}

func TestGraphGovernorChargeOnce(t *testing.T) {
	for _, first := range []int64{35, 1<<63 - 1} {
		calls := 0
		rt := Runtime{Tasks: func() (*tasks.Engine, error) { return nil, nil }, Ask: func(context.Context, tasks.Task, string, string, map[string]any) (Answer, error) {
			calls++
			if calls == 1 {
				return Answer{Text: "APPROVE: ok", CostMicroUSD: first}, nil
			}
			return Answer{Text: "PAUSE: wait", CostMicroUSD: 12}, nil
		}}
		task := tasks.Task{GoalDomain: tasks.GoalMonitoring, ExecMode: tasks.ExecHybrid, WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{
			{ID: "one", Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval"},
			{ID: "two", Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval"},
		}, Edges: []tasks.WorkflowEdge{{ID: "link", Source: "one", Target: "two", Condition: tasks.EdgeAlways}}}}
		eng, err := tasks.NewEngine(tasks.Config{DataDir: t.TempDir(), DomainRunner: rt.RunGraph, AIGovernor: rt.Govern})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		task.Name, task.Status, task.ScheduleKind = "cost", tasks.StatusDraft, tasks.ScheduleOnce
		task, err = eng.CreateTask(t.Context(), task)
		if err != nil {
			t.Fatal(err)
		}
		run, err := eng.RunTaskNow(t.Context(), task.ID, tasks.RunInput{})
		want := first
		if first == 35 {
			want += 12
		}
		if calls != 2 || (err != nil) != (first != 35) || run.CostMicroUSD != want {
			t.Errorf("calls %d, cost %d, status %s, err %v", calls, run.CostMicroUSD, run.Status, err)
		}
		if stored, err := eng.Store().CumulativeCostMicroUSD(t.Context(), task.ID); err != nil || stored != want {
			t.Error("persisted total", stored, err)
		}
	}
}

func TestHybridUsageRetainsDomainChargeOnVetoAndFault(t *testing.T) {
	for _, cost := range []int64{0, 12, -1, 1<<63 - 1} {
		rt := Runtime{Tasks: func() (*tasks.Engine, error) { return nil, nil }, Ask: func(context.Context, tasks.Task, string, string, map[string]any) (Answer, error) {
			return Answer{Text: "PAUSE: wait", InputTokens: 14, CostMicroUSD: cost}, nil
		}}
		eng, err := tasks.NewEngine(tasks.Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, tasks.Task, tasks.RunInput) (tasks.RunOutput, error) {
			return tasks.RunOutput{CostMicroUSD: 7, RequestGovernor: true}, nil
		}, AIGovernor: rt.Govern})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		task, err := eng.CreateTask(t.Context(), tasks.Task{Name: "hybrid", GoalDomain: tasks.GoalMonitoring, ExecMode: tasks.ExecHybrid, ScheduleKind: tasks.ScheduleOnce})
		if err != nil {
			t.Fatal(err)
		}
		run, err := eng.RunTaskNow(t.Context(), task.ID, tasks.RunInput{})
		if cost < 0 || cost > 12 {
			if err == nil || run.Status != "uncertain" || run.CostMicroUSD != 7 {
				t.Error("invalid amount changed prior charge", run.Status, run.CostMicroUSD, err)
			}
		} else if err != nil || run.CostMicroUSD != 7+cost || run.ActionTaken != "ai_governor_veto" {
			t.Error("lost veto cost", run.CostMicroUSD, run.ActionTaken, err)
		}
	}
}

func TestGraphPanicRetainsCompletedUsage(t *testing.T) {
	ctx := t.Context()
	calls := 0
	rt := Runtime{Tasks: func() (*tasks.Engine, error) { return nil, nil }, Ask: func(context.Context, tasks.Task, string, string, map[string]any) (Answer, error) {
		calls++
		if calls == 1 {
			return Answer{Text: "APPROVE: ok", InputTokens: 3, OutputTokens: 7, CostMicroUSD: 35}, nil
		}
		panic("private payload")
	}}
	eng, err := tasks.NewEngine(tasks.Config{DataDir: t.TempDir(), DomainRunner: rt.RunGraph, AIGovernor: rt.Govern})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	graph := &tasks.WorkflowGraph{Version: 1}
	for _, id := range []string{"one", "two", "three"} {
		graph.Nodes = append(graph.Nodes, tasks.WorkflowNode{ID: id, Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval"})
		if n := len(graph.Nodes); n > 1 {
			graph.Edges = append(graph.Edges, tasks.WorkflowEdge{ID: "link" + id, Source: graph.Nodes[n-2].ID, Target: id, Condition: tasks.EdgeAlways})
		}
	}
	task, err := eng.CreateTask(ctx, tasks.Task{Name: "cost", GoalDomain: tasks.GoalMonitoring, ExecMode: tasks.ExecHybrid, Status: tasks.StatusDraft, ScheduleKind: tasks.ScheduleOnce, WorkflowGraph: graph})
	if err != nil {
		t.Fatal(err)
	}
	run, err := eng.RunTaskNow(ctx, task.ID, tasks.RunInput{})
	if calls != 2 || err == nil || run.Status != "uncertain" || run.CostMicroUSD != 35 || run.TokensIn != 3 || run.TokensOut != 7 || run.ResultJSON != "" || strings.Contains(err.Error()+run.Error+run.DecisionSummary, "private") {
		t.Errorf("calls %d, cost %d, tokens %d/%d, status %s, err %v", calls, run.CostMicroUSD, run.TokensIn, run.TokensOut, run.Status, err)
	}
	if total, err := eng.Store().CumulativeCostMicroUSD(ctx, task.ID); err != nil || total != 35 {
		t.Errorf("persisted total %d, err %v", total, err)
	}
	if _, err := eng.RunTaskNow(ctx, task.ID, tasks.RunInput{}); err == nil || calls != 2 {
		t.Errorf("re-dispatched after interruption, calls %d", calls)
	}
}

func TestGraphUncertainPaidAttemptStopsNextNode(t *testing.T) {
	calls := 0
	rt := Runtime{Tasks: func() (*tasks.Engine, error) { return nil, nil }, Ask: func(ctx context.Context, _ tasks.Task, _, _ string, _ map[string]any) (Answer, error) {
		calls++
		if calls == 1 {
			settle, err := permissions.ReservePaidAttempt(ctx, 50)
			if err != nil || settle == nil {
				t.Fatal("missing manual draft admission", err)
			}
			if err := settle(0, false); err == nil {
				t.Fatal("unconfirmed settlement allowed")
			}
		}
		// Even a provider that discarded its settlement error cannot enable the next node.
		return Answer{Text: "APPROVE: ok"}, nil
	}}
	eng, err := tasks.NewEngine(tasks.Config{DataDir: t.TempDir(), DomainRunner: rt.RunGraph, AIGovernor: rt.Govern})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	graph := &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{
		{ID: "one", Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval"},
		{ID: "two", Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval"},
	}, Edges: []tasks.WorkflowEdge{{ID: "always", Source: "one", Target: "two", Condition: tasks.EdgeAlways}}}
	job, err := eng.CreateTask(t.Context(), tasks.Task{Name: "Interrupted", Status: tasks.StatusDraft, GoalDomain: tasks.GoalMonitoring, ExecMode: tasks.ExecHybrid, ScheduleKind: tasks.ScheduleOnce, WorkflowGraph: graph, Constraints: tasks.TaskConstraints{MaxSpendUSD: 1}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := eng.RunTaskNow(t.Context(), job.ID, tasks.RunInput{})
	if err == nil || run.Status != "uncertain" || run.CostMicroUSD != 50 || calls != 1 {
		t.Fatal(run.Status, run.CostMicroUSD, calls, err)
	}
}

func TestGraphFallbackChargeRecovery(t *testing.T) {
	for _, mode := range []string{"invalid token count", "aggregate token overflow", "interrupted fallback", "held fallback", "confirmed fallback", "unresolved paid", "unresolved strict", "unresolved unpriced"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			calls := 0
			capped := mode == "held fallback" || mode == "confirmed fallback"
			rt := Runtime{Tasks: func() (*tasks.Engine, error) { return nil, nil }, Ask: func(c context.Context, _ tasks.Task, _, _ string, _ map[string]any) (Answer, error) {
				calls++
				if calls > 2 {
					t.Error("unexpected inference after interrupted fallback")
					return Answer{}, context.Canceled
				}
				a := Answer{Text: "APPROVE: ok", InputTokens: 4, OutputTokens: 5, CostMicroUSD: 35}
				if capped {
					finish, err := permissions.ReservePaidAttempt(c, 50)
					if err != nil || finish == nil {
						t.Fatal("missing per-attempt reservation", err)
					}
					if calls == 2 && mode == "held fallback" {
						if err = finish(0, false); err == nil {
							t.Fatal("lost uncertainty")
						}
						return Answer{}, context.Canceled
					}
					if calls == 2 {
						a.CostMicroUSD = 12
					}
					if err = finish(a.CostMicroUSD, true); err != nil {
						t.Fatal(err)
					}
					return a, nil
				}
				if calls == 1 {
					return a, nil
				}
				if mode == "interrupted fallback" {
					return Answer{}, context.DeadlineExceeded
				}
				a.CostMicroUSD = 12
				a.Text = "private response"
				if strings.HasPrefix(mode, "unresolved") {
					a.InputTokens, a.OutputTokens = 0, 0
					if mode == "unresolved unpriced" {
						a.CostMicroUSD = 0
					}
					return a, errors.Join(errors.New("private detail"), permissions.ErrPaidAttemptUnresolved)
				}
				a.InputTokens = -1
				if mode == "aggregate token overflow" {
					a.InputTokens = 1<<63 - 1
					a.Text = "APPROVE: ok"
					return a, nil
				}
				return a, context.DeadlineExceeded
			}}
			cfg := tasks.Config{DataDir: t.TempDir(), DomainRunner: rt.RunGraph, AIGovernor: rt.Govern}
			e, err := tasks.NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			graph := &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{
				{ID: "first", Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval"},
				{ID: "fallback", Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval", Config: map[string]any{"failClosed": false}},
			}, Edges: []tasks.WorkflowEdge{{ID: "next", Source: "first", Target: "fallback", Condition: tasks.EdgeAlways}}}
			if strings.HasPrefix(mode, "unresolved") {
				graph.Nodes[1].Config["failClosed"] = mode == "unresolved strict"
				graph.Nodes = append(graph.Nodes, tasks.WorkflowNode{ID: "last", Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval"})
				graph.Edges = append(graph.Edges, tasks.WorkflowEdge{ID: "stop", Source: "fallback", Target: "last", Condition: tasks.EdgeAlways})
			}
			job := tasks.Task{Name: "Usage", Status: tasks.StatusDraft, GoalDomain: tasks.GoalMonitoring, ExecMode: tasks.ExecHybrid, ScheduleKind: tasks.ScheduleOnce, WorkflowGraph: graph}
			if capped {
				job.Constraints.MaxSpendUSD = 0.0001
			}
			job, err = e.CreateTask(ctx, job)
			if err != nil {
				t.Fatal(err)
			}
			run, err := e.RunTaskNow(ctx, job.ID, tasks.RunInput{})
			want := int64(47)
			if mode == "interrupted fallback" || mode == "unresolved unpriced" {
				want = 35
			}
			if mode == "held fallback" {
				want = 85
			}
			if mode == "confirmed fallback" {
				if err != nil || run.Status != "completed" {
					t.Fatal(run.Status, err)
				}
			} else if err == nil || run.Status != "uncertain" || strings.Contains(run.Error+run.ResultJSON+run.DecisionSummary, "private") {
				t.Error("unsafe fallback", run.Status, err)
			}
			if strings.HasPrefix(mode, "unresolved") && (!errors.Is(err, permissions.ErrPaidAttemptUnresolved) ||
				run.ActionTaken != "" || run.SignalEmitted || run.ThresholdHit || run.DecisionSummary != "" || run.ResultJSON != "") {
				t.Error("unverified decision escaped", run.Status, err)
			}
			if calls != 2 || run.CostMicroUSD != want {
				t.Error("usage", calls, run.CostMicroUSD, want)
			}
			if !capped && (run.TokensIn != 4 || run.TokensOut != 5) {
				t.Error("invalid tokens replaced prior counters", run.TokensIn, run.TokensOut)
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = tasks.NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if total, err := e.Store().CumulativeCostMicroUSD(ctx, job.ID); err != nil || total != want {
				t.Error("cold total", total, want, err)
			}
			if mode != "confirmed fallback" {
				if _, err = e.RunTaskNow(ctx, job.ID, tasks.RunInput{}); err == nil || calls != 2 {
					t.Error("replayed", calls, err)
				}
			}
		})
	}
}

func TestGovernorMixedVerdictStopsSuccessEdge(t *testing.T) {
	task := tasks.Task{GoalDomain: tasks.GoalTrading, ExecMode: tasks.ExecHybrid, WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{
		{ID: "gate", Kind: tasks.NodeKindAIGovernor, Subtype: "risk_gate"},
		{ID: "next", Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval"},
	}, Edges: []tasks.WorkflowEdge{{ID: "success", Source: "gate", Target: "next", Condition: tasks.EdgeOnSuccess}}}}
	for _, text := range []string{"APPROVE: within limits\nPAUSE : stale", "ALLOW: safe Veto\t: revoked", "APPROVE: ok\n" + `{"approved":false}`, "APPROVE: ok " + `{"decision":"reject"}`} {
		calls := 0
		r := Runtime{Tasks: func() (*tasks.Engine, error) { return nil, nil }, Ask: func(context.Context, tasks.Task, string, string, map[string]any) (Answer, error) {
			calls++
			return Answer{Text: text, CostMicroUSD: 23}, nil
		}}
		out, err := r.RunGraph(t.Context(), task, tasks.RunInput{})
		if err != nil || !out.RecommendPause || calls != 1 || out.CostMicroUSD != 23 {
			t.Errorf("%q: pause=%t calls=%d cost=%d err=%v", text, out.RecommendPause, calls, out.CostMicroUSD, err)
		}
	}
}
