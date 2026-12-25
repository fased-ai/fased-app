package tasks

import "testing"

func TestResearchDirectCreation(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	_, err = e.CreateTask(t.Context(), Task{Name: "Manual research", ExecMode: ExecAI, Status: StatusActive, GoalDomain: GoalResearch, WorkflowGraph: &WorkflowGraph{Nodes: []WorkflowNode{{ID: "read", Kind: NodeKindData, Subtype: "world_intel"}, {ID: "draft", Kind: NodeKindAIGovernor, Subtype: "generation"}}, Edges: []WorkflowEdge{{Source: "read", Target: "draft"}}}})
	if err == nil {
		t.Fatal("direct creation issued an active research grant")
	}
}
