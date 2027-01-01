package workflows

import (
	"encoding/json"
	"testing"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestGraphMappedSourceSnapshot(t *testing.T) {
	rt := Runtime{Tasks: func() (*tasks.Engine, error) { return nil, nil }}
	job := tasks.Task{ExecMode: tasks.ExecStandalone, WorkflowGraph: &tasks.WorkflowGraph{
		Version: 1, Nodes: []tasks.WorkflowNode{
			{ID: "source", Kind: tasks.NodeKindTrigger, Subtype: "webhook"},
			{ID: "edit", Kind: tasks.NodeKindCondition, Subtype: "threshold"},
			{ID: "sink", Kind: tasks.NodeKindNotify, Subtype: "notify_alert"},
		}, Edges: []tasks.WorkflowEdge{
			{ID: "rewrite", Source: "source", Target: "edit", Condition: tasks.EdgeOnSuccess, PayloadMap: map[string]string{"webhookMessage": "later"}},
			{ID: "order", Source: "edit", Target: "sink", Condition: tasks.EdgeOnSuccess, PayloadMap: map[string]string{}},
			{ID: "snapshot", Source: "source", Target: "sink", Condition: tasks.EdgeOnSuccess, PayloadMap: map[string]string{"message": "$.webhookMessage", "origin": "$.nodeId", "price": "$.lastPrice", "sent": "$.signalEmitted"}},
			{ID: "blocked", Source: "edit", Target: "sink", Condition: tasks.EdgeOnFalse, PayloadMap: map[string]string{"forbidden": "$.symbol"}},
		}}}
	out, err := rt.RunGraph(t.Context(), job, tasks.RunInput{TriggerSource: "manual", EventPayloadJSON: `{"message":"original","price":23}`})
	if err != nil || out.Status != "completed" {
		t.Fatal(out, err)
	}
	var result struct {
		Context    map[string]any
		NodeTraces []tasks.NodeTrace
	}
	if err = json.Unmarshal([]byte(out.ResultJSON), &result); err != nil {
		t.Fatal(err)
	}
	c := result.Context
	if _, blocked := c["forbidden"]; blocked || c["webhookMessage"] != "later" || c["origin"] != "source" || c["price"] != 23.0 || c["sent"] != true ||
		len(result.NodeTraces) != 3 || result.NodeTraces[2].NodeID != "sink" || result.NodeTraces[2].Summary != "original" {
		t.Fatal(out.ResultJSON)
	}
}

// Exercise the manual sentinel graph without storage or market I/O so the
// measurement isolates graph evaluation and serialization.
func BenchmarkUnmappedSentinelGraph(b *testing.B) {
	rt := Runtime{Tasks: func() (*tasks.Engine, error) { return nil, nil }, Market: func() (*marketdata.Service, error) { return nil, nil }}
	var task tasks.Task
	for _, tpl := range tasks.BuiltInTemplates() {
		if tpl.ID == "orderflow-liquidation-sentinel" {
			task = tpl.DefaultTask
			break
		}
	}
	if task.WorkflowGraph == nil {
		b.Fatal("missing sentinel")
	}
	for _, edge := range task.WorkflowGraph.Edges {
		if len(edge.PayloadMap) != 0 {
			b.Fatal("sentinel now requires projection")
		}
	}
	task.Status, task.ExecMode = tasks.StatusDraft, tasks.ExecStandalone
	input := tasks.RunInput{TriggerSource: "manual"}
	b.ReportAllocs()
	for b.Loop() {
		out, err := rt.RunGraph(b.Context(), task, input)
		if err != nil || out.Status != "completed" || out.ResultJSON == "" {
			b.Fatal(out, err)
		}
	}
}
