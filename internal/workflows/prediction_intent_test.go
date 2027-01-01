package workflows

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestWorkflowPaperPredictionIntent(t *testing.T) {
	ctx := t.Context()
	var eng *tasks.Engine
	var calls []predictions.OrderRequest
	conflict := errors.New("changed Paper terms")
	receipts := map[string]float64{}
	rt := Runtime{Now: time.Now, Tasks: func() (*tasks.Engine, error) { return eng, nil },
		Predict: func(_ context.Context, q predictions.OrderRequest) (predictions.OrderRecord, error) {
			calls = append(calls, q)
			if q.ExecutionMode != "paper" || q.WalletID != "" || q.RequireRuleAudit == nil || !*q.RequireRuleAudit || q.PaperIntentID == "" || len(q.PaperIntentID) > 128 {
				return predictions.OrderRecord{}, errors.New("invalid Paper request")
			}
			if prior, ok := receipts[q.PaperIntentID]; ok && prior != q.NotionalUSD {
				return predictions.OrderRecord{}, conflict
			}
			receipts[q.PaperIntentID] = q.NotionalUSD
			return predictions.OrderRecord{ID: q.PaperIntentID, Status: "filled", ExecutionMode: "paper"}, nil
		}}
	var err error
	eng, err = tasks.NewEngine(tasks.Config{DataDir: t.TempDir(), DomainRunner: rt.RunGraph})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	node := tasks.WorkflowNode{ID: "paper", Kind: tasks.NodeKindAction, Subtype: tasks.SubtypePolymarketOrder, Config: map[string]any{"marketId": "fixture", "notionalUsd": 10.0, "paperIntentId": "untrusted"}}
	job, err := eng.CreateTask(ctx, tasks.Task{Name: "Paper intent", GoalDomain: tasks.GoalNews, ExecMode: tasks.ExecStandalone, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300}, Status: tasks.StatusActive, WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{node}}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := eng.RunTaskNow(ctx, job.ID, tasks.RunInput{RunID: "caller"})
	if err != nil || run.Status != "completed" || run.ID == "" || run.ID == "caller" || len(calls) != 1 || calls[0].PaperIntentID == "untrusted" {
		t.Fatal("engine dispatch", run.Status, err, len(calls))
	}
	replay := func(taskID, runID, nodeID string, amount float64) error {
		n, j := node, job
		n.ID, j.ID = nodeID, taskID
		_, _, _, err := rt.evalPolymarketOrderNode(ctx, n, map[string]any{"marketId": "fixture", "notionalUsd": amount, "executionMode": "paper"}, j, tasks.RunInput{RunID: runID}, map[string]any{})
		return err
	}
	if err = replay(job.ID, run.ID, node.ID, 10); err != nil || len(receipts) != 1 {
		t.Fatal("replay", err)
	}
	if err = replay(job.ID, run.ID, node.ID, 11); !errors.Is(err, conflict) || len(receipts) != 1 {
		t.Fatal("changed terms escaped conflict", err)
	}
	for _, ids := range [][3]string{{job.ID, run.ID, strings.Repeat("n", 256)}, {job.ID, "another", node.ID}, {"different", run.ID, node.ID}, {"a:b", "c", "d"}, {"a", "b:c", "d"}} {
		before := len(receipts)
		if err = replay(ids[0], ids[1], ids[2], 10); err != nil || len(receipts) != before+1 {
			t.Fatal("identity collision", err)
		}
	}
	before := len(calls)
	for _, ids := range [][3]string{{"", "r", "n"}, {"t", " ", "n"}, {"t", "r", ""}} {
		if err = replay(ids[0], ids[1], ids[2], 10); err == nil || len(calls) != before {
			t.Fatal("missing identity dispatched")
		}
	}
}
