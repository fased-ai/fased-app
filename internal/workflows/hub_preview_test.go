package workflows

import (
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestPreviewHubSignal(t *testing.T) {
	ctx := t.Context()
	now := func() time.Time { return time.Unix(1800000012, 0) }
	md, err := marketdata.NewService(marketdata.Config{DataDir: t.TempDir(), FixtureMode: true, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	defer md.Close()
	lab, err := quantlab.NewService(quantlab.Config{DataDir: t.TempDir(), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	const src = "signal(\"long\", close > 0);\n"
	const id = "demo-signal"
	if _, err = lab.SaveScript(ctx, quantlab.ScriptInput{ID: id, Name: "Synthetic", Source: src, UntrustedHub: true}); err != nil {
		t.Fatal(err)
	}
	// No task, trade, approval, AI or delivery service is installed.
	rt := Runtime{Now: now, Lab: func() (*quantlab.Service, error) { return lab, nil }, Market: func() (*marketdata.Service, error) { return md, nil }}
	for _, venue := range []string{"hyperliquid", "lighter"} {
		g := &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{
			{ID: "t", Kind: "trigger", Subtype: "interval", Config: map[string]any{"intervalSec": 300.0}},
			{ID: "d", Kind: "data", Subtype: "market_candle", Config: map[string]any{"venue": venue, "symbol": "BTC", "interval": "5m"}},
			{ID: "s", Kind: "condition", Subtype: "fasedscript", Config: map[string]any{"scriptId": id}},
			{ID: "a", Kind: "action", Subtype: "trade_order", Config: map[string]any{"venue": venue, "orderType": "alo", "maxNotionalUsd": 300.0}},
			{ID: "r", Kind: "reflect", Subtype: "reflect_4gate"},
		}}
		for i, c := range []tasks.EdgeCondition{"always", "on_success", "on_signal", "on_success"} {
			g.Edges = append(g.Edges, tasks.WorkflowEdge{Source: g.Nodes[i].ID, Target: g.Nodes[i+1].ID, Condition: c})
		}
		job := tasks.Task{ID: "draft", Name: "Test", CreatedVia: "hub", TemplateID: "fixture", Tainted: true, Status: tasks.StatusDraft, GoalDomain: tasks.GoalTrading, ExecMode: tasks.ExecStandalone, ApprovalPolicy: tasks.ApprovalManual, ExecutionBinding: tasks.ExecutionBinding{Venue: venue, Symbol: "BTC"}, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300}, WorkflowGraph: g}
		if venue == "hyperliquid" {
			job.ScheduleKind = tasks.ScheduleCron
			job.ScheduleSpec = tasks.ScheduleSpec{CronExpr: "0 18 * * 5"}
			g.Nodes[0] = tasks.WorkflowNode{ID: "t", Kind: "trigger", Subtype: "cron", Config: map[string]any{"cron": job.ScheduleSpec.CronExpr}}
			g.Nodes[4] = tasks.WorkflowNode{ID: "r", Kind: "notify", Subtype: "telegram", Config: map[string]any{"channel": "telegram"}}
		} else {
			g.Nodes[3].Config["symbol"] = "BTC"
		}
		if err := tasks.NormalizeAndValidate(&job); err != nil {
			t.Fatal(err)
		}
		reject := func(task tasks.Task, policy, source string) {
			t.Helper()
			if out, err := rt.PreviewHubSignal(ctx, task, policy, source); err == nil || out != nil {
				t.Fatal("unexpected preview", out)
			}
		}
		reject(job, job.PolicyHash, src)
		if _, err := md.GetCandles(ctx, venue, "BTC", "5m", marketdata.TransformOptions{Style: marketdata.StyleStandard}, 201); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			out, err := rt.PreviewHubSignal(ctx, job, job.PolicyHash, src)
			if err != nil || len(out) != 7 || out["mode"] != "signal_preview" || out["signal"] != "long" || out["bars"] != 200 || out["scriptId"] != id || out["symbol"] != "BTC" || out["interval"] != "5m" || out["summary"] != "long on 200 closed bars" {
				t.Fatal(venue, out, err)
			}
		}
		// Move the decision clock back by two intervals. The cached last
		// bar is now in the future, and its predecessor is still open.
		earlier := rt
		earlier.Now = func() time.Time { return now().Add(-10 * time.Minute) }
		out, err := earlier.PreviewHubSignal(ctx, job, job.PolicyHash, src)
		if err != nil || out["bars"] != 199 {
			t.Fatal("closed bar cutoff", out, err)
		}
		reject(job, "stale", src)
		reject(job, job.PolicyHash, src+" ")
		for _, change := range []func(*tasks.Task){
			func(j *tasks.Task) { j.Tainted = false },
			func(j *tasks.Task) { j.Status = tasks.StatusActive },
			func(j *tasks.Task) { j.ExecutionBinding.AccountID = "local" },
			func(j *tasks.Task) { j.ExecutionBinding.Symbol = "ETH" },
			func(j *tasks.Task) { j.ApprovalPolicy = tasks.ApprovalAuto },
			func(j *tasks.Task) { j.CreatedVia = "manual" },
			func(j *tasks.Task) { j.WorkflowGraph.Edges[1].PayloadMap = map[string]string{"a": "b"} },
			func(j *tasks.Task) { j.WorkflowGraph.Edges[2].Condition = tasks.EdgeAlways },
			func(j *tasks.Task) {
				j.WorkflowGraph.Nodes[2].Config = map[string]any{"scriptId": id, "evalMode": "live_tick"}
			},
			func(j *tasks.Task) {
				j.WorkflowGraph.Nodes[1].Config = map[string]any{"venue": venue, "symbol": "BTC", "interval": ""}
			},
			func(j *tasks.Task) { j.WorkflowGraph.Nodes[3].Subtype = "risk_action" },
			func(j *tasks.Task) { j.WorkflowGraph.Nodes[4].Subtype = "other" },
		} {
			draft := job
			graph := *g
			graph.Nodes = append([]tasks.WorkflowNode(nil), g.Nodes...)
			graph.Edges = append([]tasks.WorkflowEdge(nil), g.Edges...)
			draft.WorkflowGraph = &graph
			change(&draft)
			draft.PolicyHash = tasks.ComputeTaskPolicyHash(draft)
			reject(draft, draft.PolicyHash, src)
		}
	}
}
