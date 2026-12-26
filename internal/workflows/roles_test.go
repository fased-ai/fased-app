package workflows

import (
	"context"
	"github.com/fased-ai/fased-app/internal/tasks"
	"testing"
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
	for _, key := range []string{"prompt", "model", "recipient", "walletHandle", "venue", "symbol", "failClosed", "notionalUsd", "entryPrice", "side"} {
		calls = nil
		job.WorkflowGraph.Edges[1].PayloadMap = map[string]string{key: "answer"}
		if _, err := runtime.RunGraph(t.Context(), job, tasks.RunInput{}); err == nil || len(calls) != 0 {
			t.Errorf("accepted dynamic %s", key)
		}
	}
}
