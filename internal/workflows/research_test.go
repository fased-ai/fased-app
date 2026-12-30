package workflows

import (
	"context"
	"encoding/json"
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
		if kind != "classification" {
			_, example, _ := strings.Cut(findingInstructions[kind], ": ")
			if _, err := decodeFinding(kind, example, 1); err != nil {
				t.Errorf("%s prompt lacks a complete valid example", kind)
			}
		}
		if _, err := decodeFinding(kind, `{"text":"Test session opens","source":[1]}`, 1); err == nil {
			t.Error("accepted incomplete model response")
		}
	}
}

func TestResearchIncludedAccount(t *testing.T) {
	for _, ref := range []string{"account", "wrong", ""} {
		r := Runtime{Now: func() time.Time { return time.Unix(10000, 0) }, Ask: func(context.Context, tasks.Task, string, string, map[string]any) (Answer, error) {
			return Answer{Provider: "google", IncludedAccount: ref, Model: "chosen", InputTokens: 8, OutputTokens: 3, Text: `{"abstain":false,"text":"report","sources":[1],"format":"report"}`}, nil
		}}
		_, err := r.research(t.Context(), tasks.Task{Attachments: tasks.TaskAttachments{AIProvider: "account", AIModel: "chosen"}}, tasks.WorkflowNode{Subtype: "generation"}, []tasks.WorkflowEdge{{Source: "read"}}, map[string]wfNodeState{"read": {executed: true, evidence: []observation{{ID: "one", Source: "sample", Observed: 9995, Text: "sample", Unit: "urgency_fraction", Value: 0.7}}}}, nil, &tasks.RunOutput{})
		if (err == nil) != (ref == "account") {
			t.Errorf("binding %q: %v", ref, err)
		}
	}
}

func TestResearchFindingHandoff(t *testing.T) {
	for _, field := range []string{"text", "alternative", "uncertainty"} {
		raw := map[string]any{"text": "ok", "alternative": "other", "uncertainty": "low", "sources": []int{1}, "abstain": false}
		raw[field] = strings.Repeat("界", 513)
		b, _ := json.Marshal(raw)
		if _, err := decodeFinding("analysis", string(b), 1); err == nil {
			t.Error("oversized", field)
		}
	}
	obs := observation{ID: "one", Source: "sample", Observed: 9995, Text: "sample", Unit: "urgency_fraction", Value: 0.7}
	wrong := obs
	wrong.ID = "other"
	called := false
	rt := Runtime{Now: func() time.Time { return time.Unix(10000, 0) }, Ask: func(context.Context, tasks.Task, string, string, map[string]any) (Answer, error) {
		called = true
		return Answer{}, nil
	}}
	prev := researchRecord{Kind: "generation", Expires: 10001, Evidence: []observation{wrong}, Result: finding{Text: "prior", Format: "report", Sources: []int{1}, Abstain: new(bool)}}
	_, err := rt.research(t.Context(), tasks.Task{Attachments: tasks.TaskAttachments{AIProvider: "acct", AIModel: "chosen"}}, tasks.WorkflowNode{Subtype: "generation"}, []tasks.WorkflowEdge{{Source: "prior"}}, map[string]wfNodeState{"prior": {executed: true, evidence: []observation{obs}}}, map[string]researchRecord{"prior": prev}, &tasks.RunOutput{})
	if err == nil || called {
		t.Error("sent unsupported prior finding")
	}
}

func TestPaperSignalRejectsIncompleteEvidence(t *testing.T) {
	const original = `{"research":{"n":{"account":"a","model":"m","kind":"classification","expiresAt":1300,"evidence":[{"source":"wire","id":"1","observedAt":995,"unit":"urgency_fraction","value":0.8,"text":"evidence"}],"result":{"text":"finding","signal":"positive","confidence":0.8,"sources":[1],"abstain":false}}}}`
	task := tasks.Task{Attachments: tasks.TaskAttachments{AIProvider: "a", AIModel: "m"}, Constraints: tasks.TaskConstraints{ExpiresAt: 1200}, WorkflowGraph: &tasks.WorkflowGraph{Nodes: []tasks.WorkflowNode{{ID: "n", Kind: tasks.NodeKindAIGovernor, Subtype: "classification"}}}}
	for _, tc := range []struct{ old, new string }{{"1300", "1050"}, {"995", "1001"}, {"positive", "neutral"}, {"false", "true"}, {"[1]", "[2]"}, {`"a"`, `"other"`}, {`"m"`, `"other"`}, {"wire", "sample"}, {"urgency_fraction", "unknown"}, {"0.8", "1.1"}} {
		if _, err := paperSignal(task, tasks.TaskRun{ResultJSON: strings.Replace(original, tc.old, tc.new, 1), FinishedAt: 1000}, 1050); err == nil {
			t.Error(tc)
		}
	}
	run := tasks.TaskRun{ResultJSON: original, FinishedAt: 1000}
	if s, err := paperSignal(task, run, 1050); err != nil || s.Expires != 1200 || s.Citations[0].ID != "1" {
		t.Fatal("valid signal", err)
	}
	if _, err := paperSignal(task, run, 1200); err == nil {
		t.Fatal("expired schedule")
	}
	// A bar observation must belong to the script that produced it. Graph
	// storage order need not be the execution order.
	task.WorkflowGraph.Nodes = append(task.WorkflowGraph.Nodes, tasks.WorkflowNode{
		ID: "bars", Kind: tasks.NodeKindCondition, Subtype: "fasedscript",
		Config: map[string]any{"scriptId": "vwap", "symbol": "BTC", "venue": "hyperliquid"},
	})
	task.Attachments.ScriptDigests = map[string]string{"vwap": "pinned", "other": "unrelated"}
	run.ResultJSON = strings.Replace(original, `"source":"wire","id":"1","observedAt":995,"unit":"urgency_fraction","value":0.8`, `"source":"FasedScript","id":"vwap","observedAt":995,"unit":"closed_bars","value":119`, 1)
	if s, err := paperSignal(task, run, 1050); err != nil || s.Symbol != "BTC" || s.Citations[0].ID != "vwap" {
		t.Fatal("script evidence", err)
	}
	cfg := task.WorkflowGraph.Nodes[len(task.WorkflowGraph.Nodes)-1].Config
	delete(cfg, "symbol")
	cfg["venue"] = "lighter_testnet"
	runUnbound := run
	runUnbound.ResultJSON = strings.Replace(run.ResultJSON, `"value":119`, `"value":119,"entry":"long"`, 1)
	if _, err := paperSignal(task, runUnbound, 1050); err == nil {
		t.Error("accepted implicit BTC market")
	}
	cfg["symbol"] = "BTC"
	delete(cfg, "venue")
	if _, err := paperSignal(task, run, 1050); err == nil {
		t.Error("accepted implicit venue")
	}
	cfg["venue"] = "hyperliquid"
	for _, change := range [][2]string{{"vwap", "other"}, {"FasedScript", "wire"}} {
		bad := run
		bad.ResultJSON = strings.Replace(run.ResultJSON, change[0], change[1], 1)
		if _, err := paperSignal(task, bad, 1050); err == nil {
			t.Error("accepted bar evidence from", change[1])
		}
	}
	delete(task.Attachments.ScriptDigests, "vwap")
	if _, err := paperSignal(task, run, 1050); err == nil {
		t.Error("unapproved script")
	}
}

func TestResearchClassificationDoesNotSupplyAnAnswer(t *testing.T) {
	rt := Runtime{Now: func() time.Time { return time.Unix(10000, 0) }, Ask: func(_ context.Context, _ tasks.Task, inst, data string, schema map[string]any) (Answer, error) {
		if strings.Contains(inst, `"signal":`) || strings.Contains(inst, `"text":"reason"`) || !strings.Contains(inst, "confidence") || !strings.Contains(data, "EXIT_LONG") || schema["anyOf"] == nil {
			t.Fatal("classifier prompt must describe the fields without giving a result to copy")
		}
		return Answer{Provider: "local", Model: "chosen", Text: `{"text":"EXIT_LONG on BTC","sources":[1],"abstain":false,"signal":"negative","confidence":0.82}`}, nil
	}}
	task := tasks.Task{Attachments: tasks.TaskAttachments{AIProvider: "one", AIModel: "chosen"}}
	state := map[string]wfNodeState{"bars": {executed: true, evidence: []observation{{Source: "FasedScript", ID: "s", Text: "EXIT_LONG on BTC", Observed: 9995, Unit: "closed_bars", Value: 119}}}}
	if _, err := rt.research(t.Context(), task, tasks.WorkflowNode{Subtype: "classification"}, []tasks.WorkflowEdge{{Source: "bars"}}, state, nil, &tasks.RunOutput{}); err != nil {
		t.Fatal(err)
	}
}
