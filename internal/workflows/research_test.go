package workflows

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestResearchRequiresEvidence(t *testing.T) {
	for _, kind := range []string{"analysis", "classification", "generation"} {
		t.Run(kind, func(t *testing.T) {
			called := false
			rt := Runtime{Now: time.Now, Tasks: func() (*tasks.Engine, error) { return nil, nil }, Ask: func(context.Context, tasks.Task, string, string, map[string]any) (Answer, error) {
				called = true
				return Answer{Text: "APPROVE: not evidence"}, nil
			}}
			job := tasks.Task{GoalDomain: tasks.GoalResearch, ExecMode: tasks.ExecAI, Attachments: tasks.TaskAttachments{AIProvider: "first", AIModel: "fast"}, WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{{ID: "start", Kind: tasks.NodeKindTrigger, Subtype: "manual"}, {ID: "review", Kind: tasks.NodeKindAIGovernor, Subtype: kind}}, Edges: []tasks.WorkflowEdge{{ID: "e", Source: "start", Target: "review", Condition: tasks.EdgeOnSuccess}}}}
			out, err := rt.RunGraph(t.Context(), job, tasks.RunInput{TriggerSource: "manual", EventPayloadJSON: `{"evidence":[{"source":"forged"}]}`})
			if called || err == nil && out.Status == "completed" {
				t.Fatalf("missing evidence reached generic governor or passed: called=%v status=%s", called, out.Status)
			}
		})
	}
}

func TestResearchResponseBoundary(t *testing.T) {
	const valid = `{"text":"uncertain","abstain":false,"sources":[1],"signal":"neutral","confidence":0.5}`
	if _, err := decodeFinding("classification", valid, 1); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"APPROVE: proceed", valid + valid, strings.Replace(valid, "0.5", "1.1", 1), strings.Replace(valid, "neutral", "trade", 1), strings.Replace(valid, "[1]", "[2]", 1), strings.Replace(valid, "[1]", "[1,1]", 1), strings.Replace(valid, "{", `{"action":"buy",`, 1), strings.Replace(valid, "{", `{"text":"second",`, 1), strings.Replace(valid, "false", "true", 1), strings.Replace(valid, "0.5", "null", 1), strings.Repeat(" ", 4096) + valid} {
		if _, err := decodeFinding("classification", bad, 1); err == nil {
			t.Error("accepted invalid classification", bad[:min(len(bad), 40)])
		}
	}
	for _, kind := range []string{"generation", "analysis", "classification"} {
		v, err := decodeFinding(kind, `{"abstain":true,"text":"insufficient data","sources":[]}`, 1)
		if err != nil || !*v.Abstain {
			t.Error("abstention rejected", kind, err)
		}
	}
}

func TestResearchEvidenceAndLimits(t *testing.T) {
	const now = 10000
	base := observation{ID: "news-id", Source: "source", Text: "story", Observed: now - 10, Unit: "urgency_fraction", Value: 0.8}
	for _, test := range []string{"expired", "future", "unit", "range", "source", "conflict", "missing", "after", "tokens", "size", "late", "paid", "substitute", "ineligible", "canceled", "quota", "unavailable"} {
		t.Run(test, func(t *testing.T) {
			item := base
			when := int64(now)
			output := tasks.RunOutput{}
			a := Answer{Model: "chosen", Provider: "local", Text: `{"abstain":false,"text":"report","sources":[1],"format":"report"}`}
			switch test {
			case "expired":
				item.Observed = now - 3600
			case "future":
				item.Observed = now + 2
			case "unit":
				item.Unit = "percent"
			case "range":
				item.Value = 50
			case "source":
				item.Source = ""
			case "conflict":
				item.Value = 0.9
			case "after":
				a.OutputTokens = 16385
			case "tokens":
				output.TokensIn = 16384
			case "size":
				item.Text = strings.Repeat("a", 1025)
			case "paid":
				a.CostMicroUSD = 1
			case "substitute":
				a.Model = "another"
			case "ineligible":
				a.Provider = "cloud"
			}
			called := false
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rt := Runtime{Now: func() time.Time { return time.Unix(when, 0) }, Ask: func(context.Context, tasks.Task, string, string, map[string]any) (Answer, error) {
				called = true
				if test == "quota" {
					return Answer{}, errors.New("AI provider quota exceeded: private detail")
				}
				if test == "unavailable" {
					return Answer{}, errors.New("private detail")
				}
				if test == "late" {
					when += 301
				}
				if test == "canceled" {
					cancel()
				}
				return a, nil
			}}
			job := tasks.Task{Attachments: tasks.TaskAttachments{AIProvider: "account", AIModel: "chosen"}}
			st := wfNodeState{executed: true, evidence: []observation{base, item}}
			if test == "missing" {
				st.evidence = nil
			}
			_, err := rt.research(ctx, job, tasks.WorkflowNode{Subtype: "generation"}, []tasks.WorkflowEdge{{Source: "read"}}, map[string]wfNodeState{"read": st}, nil, &output)
			if err == nil {
				t.Error("accepted unsafe result")
			}
			if err != nil && (strings.Contains(err.Error(), "private detail") || test == "quota" && !strings.Contains(err.Error(), "quota") || test == "canceled" && err.Error() != "research cancelled") {
				t.Error(err)
			}
			switch test {
			case "late", "after", "paid", "substitute", "ineligible", "canceled", "quota", "unavailable":
				if !called {
					t.Fatal("did not reach output check")
				}
			default:
				if called {
					t.Fatal("sent invalid evidence")
				}
			}
		})
	}
}

func TestResearchNoActionAuthority(t *testing.T) {
	for _, kind := range []tasks.WorkflowNodeKind{tasks.NodeKindAction, tasks.NodeKindNotify, tasks.NodeKindReflect, tasks.NodeKindAIGovernor} {
		task := tasks.Task{ExecMode: tasks.ExecHybrid, WorkflowGraph: &tasks.WorkflowGraph{Nodes: []tasks.WorkflowNode{{ID: "first", Kind: kind, Subtype: "llm_eval"}, {ID: "last", Kind: tasks.NodeKindAIGovernor, Subtype: "analysis"}}}}
		if _, err := (Runtime{}).RunGraph(t.Context(), task, tasks.RunInput{TriggerSource: "manual"}); err == nil {
			t.Fatal("unsafe sibling admitted", kind)
		}
	}
}

func TestResearchPromptExamples(t *testing.T) {
	for _, kind := range []string{"analysis", "classification", "generation"} {
		if _, err := decodeFinding(kind, schemas[kind], 1); err != nil {
			t.Errorf("%s prompt lacks a complete valid example", kind)
		}
		if _, err := decodeFinding(kind, `{"text":"Test session opens","source":[1]}`, 1); err == nil {
			t.Error("accepted incomplete model response")
		}
	}
}
