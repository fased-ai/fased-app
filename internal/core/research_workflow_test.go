package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/workflows"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func TestResearchJourneys(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	seedNewsStoryForWorkflowTest(t, s, "SEC approves spot BTC ETF options expansion", "crypto", "regulatory", []string{"BTC"}, []string{"Reuters", "Bloomberg"})
	wi, err := s.worldIntelService()
	if err != nil {
		t.Fatal(err)
	}
	now := s.now()
	src := worldintel.SourceConfig{ID: "expired-source", Name: "Expired", Kind: "rss", Category: "crypto", Tier: 1, Enabled: true}
	old := worldintel.IntelEvent{ID: "expired-observation", SourceID: src.ID, Title: "Urgent critical outage halts a fictional water pump", Category: "crypto", PublishedAt: now.Unix() - 3600, Urgency: 0.95}
	if _, err = wi.IngestFastLaneEvents(ctx, src, []worldintel.IntelEvent{old}, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	md, err := s.marketDataService()
	if err != nil {
		t.Fatal(err)
	}
	slot := (s.now().Unix()/300 - 1) * 300
	var bars []marketdata.Candle
	for i := 3; i >= 0; i-- {
		bars = append(bars, marketdata.Candle{Time: slot - 300*int64(i), Open: 10, High: 14, Low: 8, Close: 12, Volume: 10})
	}
	if _, err := md.IngestCustomCandles(ctx, marketdata.IngestCandlesRequest{Venue: "hyperliquid", Symbol: "SYNTHBAR", Interval: "5m", Format: "json", Candles: bars}); err != nil {
		t.Fatal(err)
	}
	lab, err := s.quantLabService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lab.SaveScript(ctx, quantlab.ScriptInput{ID: "review-test", Name: "Test strategy", Category: "trend", Source: `signal("long", close > 0);`}); err != nil {
		t.Fatal(err)
	}
	for _, source := range []tasks.WorkflowNode{{ID: "read", Kind: tasks.NodeKindData, Subtype: "world_intel"}, {ID: "read", Kind: tasks.NodeKindCondition, Subtype: "fasedscript", Config: map[string]any{"scriptId": "review-test", "interval": "5m", "symbol": "SYNTHBAR"}}} {
		t.Run(source.Subtype, func(t *testing.T) {
			rt := s.workflows()
			job := tasks.Task{GoalDomain: tasks.GoalResearch, ExecMode: tasks.ExecStandalone, WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{{ID: "start", Kind: tasks.NodeKindTrigger, Subtype: "manual"}, source}, Edges: []tasks.WorkflowEdge{{ID: "e", Source: "start", Target: "read", Condition: tasks.EdgeOnSuccess}}}}
			input := tasks.RunInput{TriggerSource: "manual"}
			rt.Ask = nil
			if res, err := rt.RunGraph(ctx, job, input); err != nil || res.Status != "completed" || res.TokensIn != 0 {
				t.Fatal("deterministic monitoring", res, err)
			}
			job.ExecMode = tasks.ExecAI
			job.Attachments.AIProvider = "first"
			job.Attachments.AIModel = "fast"
			parent := "read"
			for _, kind := range []string{"analysis", "classification", "generation"} {
				cfg := map[string]any{}
				if kind == "generation" {
					cfg = map[string]any{"provider": "second", "model": "deep"}
				}
				job.WorkflowGraph.Nodes = append(job.WorkflowGraph.Nodes, tasks.WorkflowNode{ID: kind, Kind: tasks.NodeKindAIGovernor, Subtype: kind, Config: cfg})
				job.WorkflowGraph.Edges = append(job.WorkflowGraph.Edges, tasks.WorkflowEdge{ID: "e_" + kind, Source: parent, Target: kind, Condition: tasks.EdgeOnSuccess})
				parent = kind
			}
			calls := 0
			provider := "local"
			rt.Ask = func(_ context.Context, job tasks.Task, instructions, data string, _ map[string]any) (workflows.Answer, error) {
				calls++
				if strings.Contains(data, "expired-observation") {
					t.Fatal("expired headline reached inference")
				}
				unit := "urgency_fraction"
				if source.Subtype == "fasedscript" {
					unit = "closed_bars"
				}
				if !strings.Contains(data, unit) || calls > 1 && !strings.Contains(data, "alternative") && !strings.Contains(data, "confidence") {
					t.Fatal("missing handoff", data)
				}
				want := "first/fast"
				if calls == 3 {
					want = "second/deep"
				}
				if job.Attachments.AIProvider+"/"+job.Attachments.AIModel != want {
					t.Fatal("wrong route")
				}
				fields := []string{`"alternative":"trend","uncertainty":"limited history"`, `"signal":"neutral","confidence":0.7`, `"format":"report"`}
				return workflows.Answer{Provider: provider, Model: job.Attachments.AIModel, Text: `{"text":"evidence reviewed","sources":[1],"abstain":false,` + fields[calls-1] + `}`, InputTokens: 40, OutputTokens: 12}, nil
			}
			out, err := rt.RunGraph(ctx, job, input)
			var result struct{ Research map[string]any }
			if err != nil || json.Unmarshal([]byte(out.ResultJSON), &result) != nil || len(result.Research) != 3 || calls != 3 || out.TokensIn != 120 || out.SignalEmitted || out.ThresholdHit {
				t.Fatal(out, err)
			}
			// A second node cannot silently substitute a cloud response on a local grant.
			calls = 0
			ask := rt.Ask
			rt.Ask = func(ctx context.Context, j tasks.Task, inst, data string, schema map[string]any) (workflows.Answer, error) {
				if j.Attachments.AIProvider == "second" {
					provider = "openai"
				}
				return ask(ctx, j, inst, data, schema)
			}
			if res, err := rt.RunGraph(ctx, job, input); err == nil || calls != 3 || res.SignalEmitted {
				t.Fatal("accepted a different provider on the local grant", calls, err)
			}

		})
	}
}

func TestResearchManualEngine(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	seedNewsStoryForWorkflowTest(t, s, "SEC approves spot BTC ETF options expansion", "crypto", "regulatory", []string{"BTC"}, []string{"Reuters", "Bloomberg"})
	local := addLocalFixtureAccount(t, s)
	const model = "gemma4:e2b"
	var calls atomic.Int32
	s.agentV2TransportOverride = aiTestTransport(func(req *http.Request) (*http.Response, error) {
		call := calls.Add(1)
		b, _ := io.ReadAll(req.Body)
		if !strings.Contains(string(b), `"response_format"`) || !strings.Contains(string(b), `"json_schema"`) {
			t.Error("missing local research output schema")
		}
		var sent struct{ Model string }
		want := model
		if call == 4 {
			want = "gemma4:e4b"
		}
		if json.Unmarshal(b, &sent) != nil || sent.Model != want {
			t.Errorf("request %d sent model %q, want %q", call, sent.Model, want)
		}
		if calls.Load() > 1 && !strings.Contains(string(b), "Report on current headlines") {
			t.Error("scheduled request lost edited objective")
		}
		if req.URL.Host != "local.fased.invalid" || req.URL.Path != "/v1/responses" || !strings.Contains(string(b), "urgency_fraction") || !strings.Contains(string(b), "untrusted_workflow_data") || !strings.Contains(string(b), "Perform generation") || strings.Contains(string(b), "APPROVE:") {
			t.Error("wrong research request", req.URL.Host)
		}
		text := `{"text":"Market report","sources":[1],"abstain":false,"format":"draft"}`
		event := func(kind string, i int, body map[string]any) string {
			body["type"] = kind
			body["sequence_number"] = i
			data, _ := json.Marshal(body)
			return "event: " + kind + "\ndata: " + string(data) + "\n\n"
		}
		raw := event("response.created", 0, map[string]any{"response": map[string]any{"id": "r", "model": sent.Model}}) + event("response.output_text.delta", 1, map[string]any{"output_index": 0, "content_index": 0, "delta": text}) + event("response.output_text.done", 2, map[string]any{"output_index": 0, "content_index": 0, "text": text}) + event("response.completed", 3, map[string]any{"response": map[string]any{"id": "r", "model": sent.Model, "status": "completed", "output": []any{map[string]any{"type": "message", "content": []any{map[string]any{"text": text}}}}}})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(raw)), Request: req}, nil
	})
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	job, err := eng.CreateTask(ctx, tasks.Task{Name: "Research manual", GoalDomain: tasks.GoalResearch, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300}, ExecMode: tasks.ExecAI, Status: tasks.StatusDraft, Attachments: tasks.TaskAttachments{AIProvider: local.Ref, AIModel: model}, WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{{ID: "data", Kind: tasks.NodeKindData, Subtype: "world_intel"}, {ID: "draft", Kind: tasks.NodeKindAIGovernor, Subtype: "generation", Config: map[string]any{"useTaskObjective": true}}}, Edges: []tasks.WorkflowEdge{{ID: "e", Source: "data", Target: "draft", Condition: tasks.EdgeOnSuccess}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.Activate(ctx, job.ID); err == nil {
		t.Fatal("research activated")
	}
	if _, err = eng.RunTaskNow(ctx, job.ID, tasks.RunInput{TriggerSource: "scheduler"}); err == nil || calls.Load() != 0 {
		t.Fatal("unattended research")
	}
	run, err := eng.RunTaskNow(ctx, job.ID, tasks.RunInput{TriggerSource: "manual"})
	if err != nil || run.Status != "completed" || calls.Load() != 1 || !strings.Contains(run.ResultJSON, "Market report") {
		t.Fatalf("manual route status %s calls %d err %v %.240s", run.Status, calls.Load(), err, run.ResultJSON)
	}

	job, err = eng.GetTask(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	job.GoalObjective = "Report on current headlines"
	job.WorkflowGraph.Nodes[0].Config = map[string]any{"mcpRead": "get_world_intel"}
	job.Constraints = tasks.TaskConstraints{MaxRuns: 2, ExpiresAt: time.Now().Add(time.Hour).Unix()}
	job, err = eng.Store().UpdateTask(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	review, _, err := eng.ReviewControl(ctx, tasks.Control{TaskID: job.ID, Action: "activate"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.ActivateReviewed(ctx, review); err != nil {
		t.Fatal(err)
	}
	// Three independent reviews on one connection, including a different model.
	ids := []string{job.ID}
	for _, pin := range []string{model, "gemma4:e4b"} {
		draft, err := eng.CreateTask(ctx, tasks.Task{Name: "Independent report", GoalDomain: job.GoalDomain, GoalObjective: job.GoalObjective, ScheduleKind: job.ScheduleKind, ScheduleSpec: job.ScheduleSpec, ExecMode: job.ExecMode, Status: tasks.StatusDraft, Attachments: tasks.TaskAttachments{AIProvider: local.Ref, AIModel: pin}, Constraints: tasks.TaskConstraints{MaxRuns: 1, ExpiresAt: job.Constraints.ExpiresAt}, WorkflowGraph: job.WorkflowGraph})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, draft.ID)
	}
	for index, id := range ids {
		if index != 0 {
			control, _, err := eng.ReviewControl(ctx, tasks.Control{TaskID: id, Action: "activate"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = eng.ActivateReviewed(ctx, control); err != nil {
				t.Fatal(err)
			}
		}
		deadline := time.Now().Add(6 * time.Second)
	waitRun:
		for {
			eng.Tick(ctx)
			rows, err := eng.Store().ListRuns(ctx, id, 5)
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range rows {
				if row.TriggerSource != "scheduler" || row.Status == "running" || row.Status == "uncertain" {
					continue
				}
				if row.Status != "completed" {
					t.Fatalf("report %d: %s %s", index, row.Status, row.Error)
				}
				break waitRun
			}
			if time.Now().After(deadline) {
				cur, _ := eng.GetTask(ctx, id)
				t.Fatalf("scheduled report %d did not complete: %v runs=%d calls=%d next=%d now=%d", index, cur.Status, len(rows), calls.Load(), cur.NextRunAt, s.now().Unix())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	dir := s.dir
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	next := reopenFixtureStore(t, dir)
	restarted, err := next.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	restarted.Tick(ctx)
	rows, err := restarted.Store().ListRuns(ctx, job.ID, 10)
	count := 0
	for _, r := range rows {
		if r.TriggerSource == "scheduler" {
			count++
			if r.Status != "completed" || !strings.Contains(r.ResultJSON, "Market report") || !strings.Contains(r.ResultJSON, "MCP get_world_intel") || strings.Contains(r.ResultJSON, "fased_cli_mcp_") {
				t.Fatal(r.Status, r.Error)
			}
		}
	}
	if err != nil || count != 1 || calls.Load() != 4 {
		t.Fatal("scheduled results", count, calls.Load(), err)
	}
}

func TestSharedScheduledResearch(t *testing.T) {
	for _, model := range []string{"local1", "local2"} {
		t.Run(model, func(t *testing.T) {
			ctx := t.Context()
			s := fixtureStore(t)
			seedNewsStoryForWorkflowTest(t, s, "Market research fixture", "crypto", "regulatory", []string{"BTC"}, []string{"Reuters", "Bloomberg"})
			rt := s.workflows()
			var calls atomic.Int32
			var clock atomic.Int64
			clock.Store(s.now().Unix())
			var e *tasks.Engine
			rt.Ask = func(ctx context.Context, j tasks.Task, inst, data string, _ map[string]any) (workflows.Answer, error) {
				if j.Attachments.AIProvider != "acct" || j.Attachments.AIModel != model || !strings.Contains(data, "urgency_fraction") {
					t.Error("lost reviewed model or evidence")
				}
				if calls.Add(1) == 2 {
					_, err := e.Pause(t.Context(), j.ID, "revoked")
					if err != nil {
						t.Error(err)
					}
				}
				return workflows.Answer{Provider: "local", Model: model, Text: `{"text":"controlled report","sources":[1],"abstain":false,"format":"report"}`, InputTokens: 10, OutputTokens: 8}, nil
			}
			cfg := tasks.Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(clock.Load(), 0) }, DomainRunner: rt.Run, ResearchTarget: func(ref, m string) (string, error) { return "this-instance", nil }, CheckAI: func(_ context.Context, ref, m string) error {
				if ref != "acct" || m != model {
					return context.Canceled
				}
				return nil
			}}
			var err error
			e, err = tasks.NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if e != nil {
					e.Close()
				}
			}()
			j, err := e.CreateTask(ctx, tasks.Task{Name: "Report", GoalObjective: "PRIVATE", GoalDomain: tasks.GoalResearch, ExecMode: tasks.ExecAI, Status: tasks.StatusDraft, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300}, Constraints: tasks.TaskConstraints{MaxRuns: 3, ExpiresAt: clock.Load() + 3600}, Attachments: tasks.TaskAttachments{AIProvider: "acct", AIModel: model}, WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{{ID: "read", Kind: tasks.NodeKindData, Subtype: "world_intel"}, {ID: "draft", Kind: tasks.NodeKindAIGovernor, Subtype: "generation"}}, Edges: []tasks.WorkflowEdge{{ID: "edge", Source: "read", Target: "draft", Condition: tasks.EdgeOnSuccess}}}})
			if err != nil {
				t.Fatal(err)
			}
			review, _, err := e.ReviewControl(ctx, tasks.Control{TaskID: j.ID, Action: "activate"})
			if err != nil {
				t.Fatal(err)
			}
			j, err = e.ActivateReviewed(ctx, review)
			if err != nil {
				t.Fatal(err)
			}
			tick := func(want int) {
				t.Helper()
				clock.Store(j.NextRunAt)
				e.Tick(ctx)
				for range 150 {
					rows, err := e.Store().ListRuns(ctx, j.ID, 5)
					if err != nil {
						t.Fatal(err)
					}
					if len(rows) == want && rows[0].Status != "running" && rows[0].Status != "uncertain" {
						if want == 1 && (rows[0].Status != "completed" || !strings.Contains(rows[0].ResultJSON, "controlled report")) || want == 2 && (rows[0].Status == "completed" || strings.Contains(rows[0].ResultJSON, "controlled report")) {
							t.Fatal(rows[0])
						}
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
				task, _ := e.GetTask(ctx, j.ID)
				t.Fatalf("missing run %d calls=%d status=%s", want, calls.Load(), task.Status)
			}
			tick(1)
			e.Close()
			e, err = tasks.NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			e.Tick(ctx)
			j, err = e.GetTask(ctx, j.ID)
			if err != nil || j.Status != tasks.StatusActive || calls.Load() != 1 {
				t.Fatal(err, j.Status, calls.Load())
			}
			tick(2)
			j, _ = e.GetTask(ctx, j.ID)
			if j.Status != tasks.StatusPaused || calls.Load() != 2 {
				t.Fatal(j.Status, calls.Load())
			}
		})
	}
}

func TestResearchIsolation(t *testing.T) {
	for _, mode := range []string{"cloud", "quota", "expiry", "cancel", "missing quota", "mismatch", "tools", "incomplete", "overflow", "late", "ok"} {
		t.Run(mode, func(t *testing.T) {
			s := fixtureStore(t)
			a := addLocalFixtureAccount(t, s)
			const model = "gemma4:e2b"
			if mode == "cloud" {
				if _, err := s.AI.ResearchTarget(a.Ref, "gemma4:cloud"); err == nil {
					t.Fatal("cloud alias granted local-only scope")
				}
				return
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			if mode == "missing quota" {
				s.AI.CheckQuota = nil
			}
			if mode == "quota" {
				addNativeAccount(t, s, "openai", false)
				_, err := s.Quotas.UpsertServiceQuota(ctx, ServiceQuotaRule{ServiceID: "local", Category: "ai_provider", DailyCreditBudget: 1, FailoverService: "openai"})
				if err != nil {
					t.Fatal(err)
				}
				s.AI.RecordServiceUsage(ctx, "local", 0, 1)
			}
			if mode == "expiry" {
				var stop context.CancelFunc
				ctx, stop = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer stop()
			}
			s.agentV2TransportOverride = aiTestTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil || body["tools"] != nil || body["model"] != model || r.URL.Host != "local.fased.invalid" || r.Header.Get("Cookie") != "" || strings.TrimSpace(r.Header.Get("Authorization")) != "" {
					t.Error("unexpected tool, ambient credentials or route")
				}
				if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > 45*time.Second {
					t.Error("missing runtime deadline")
				}
				if mode == "cancel" {
					cancel()
					return nil, r.Context().Err()
				}
				if mode == "late" {
					cancel()
				}
				reply := map[string]any{"id": "r", "model": model, "status": "completed", "output": []any{map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": "test"}}}}}
				switch mode {
				case "mismatch":
					reply["model"] = "another-model"
				case "tools":
					reply["output"] = []any{map[string]any{"type": "function_call", "name": "arbitrary", "arguments": "{}", "call_id": "c"}}
				case "incomplete":
					reply["status"] = "incomplete"
				case "overflow":
					reply["usage"] = map[string]any{"input_tokens": 17000, "output_tokens": 1}
				}
				b, _ := json.Marshal(map[string]any{"type": "response.completed", "response": reply})
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("event: response.completed\ndata: " + string(b) + "\n\n")), Header: http.Header{}, Request: r}, nil
			})
			res, err := s.AI.EvaluateResearch(ctx, a.Ref, model, "Research", "{}", nil)
			want := 1
			if mode == "quota" || mode == "missing quota" || mode == "expiry" {
				want = 0
			}
			if calls != want {
				t.Fatalf("provider calls %d want %d", calls, want)
			}
			if mode == "ok" {
				if err != nil || res.Text != "test" {
					t.Fatalf("valid bounded response: %v %q", err, res.Text)
				}
			} else if err == nil || res.Text != "" {
				t.Error("unsafe or late output accepted")
			}
		})
	}
}

func TestResearchManualExample(t *testing.T) {
	s := fixtureStore(t)
	rt := s.workflows()
	rt.Intel = nil // An example must never fall back to live news.
	job := tasks.Task{GoalDomain: tasks.GoalResearch, ExecMode: tasks.ExecAI, Attachments: tasks.TaskAttachments{AIProvider: "one", AIModel: "fast"}, WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{
		{ID: "input", Kind: tasks.NodeKindData, Subtype: "sample", Config: map[string]any{"headline": "A fictional lighthouse reopened."}},
		{ID: "read", Kind: tasks.NodeKindAIGovernor, Subtype: "generation"},
		{ID: "review", Kind: tasks.NodeKindAIGovernor, Subtype: "generation", Config: map[string]any{"provider": "two", "model": "deep"}},
	}, Edges: []tasks.WorkflowEdge{{ID: "a", Source: "input", Target: "read", Condition: tasks.EdgeOnSuccess}, {ID: "b", Source: "read", Target: "review", Condition: tasks.EdgeOnSuccess}}}}
	calls := 0
	rt.Ask = func(_ context.Context, job tasks.Task, _, data string, _ map[string]any) (workflows.Answer, error) {
		calls++
		if !strings.Contains(data, "fictional lighthouse") {
			t.Fatal("missing sample")
		}
		r := workflows.Answer{Model: "fast", Provider: "google", IncludedAccount: "one", InputTokens: 8, OutputTokens: 3, Text: `{"text":"reopened","format":"report","abstain":false,"sources":[1]}`}
		if calls == 2 {
			if job.Attachments.AIProvider != "two" || !strings.Contains(data, "reopened") {
				t.Fatal("lost local pin or context")
			}
			r.Provider = "local"
			r.IncludedAccount = ""
			r.Model = "deep"
		}
		return r, nil
	}
	if out, e := rt.RunGraph(t.Context(), job, tasks.RunInput{TriggerSource: "manual"}); e != nil || out.Status != "completed" || calls != 2 {
		t.Fatal(e, out.Status, calls)
	}
	job.WorkflowGraph.Nodes = append(job.WorkflowGraph.Nodes, tasks.WorkflowNode{ID: "news", Kind: tasks.NodeKindData, Subtype: "world_intel"})
	if job.CheckResearchGraph() == nil {
		t.Fatal("live data admitted")
	}
}

func TestPaperSignalScheduledReceipt(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	s.providerFixture = true
	seedNewsStoryForWorkflowTest(t, s, "BTC research fixture", "crypto", "regulatory", []string{"BTC"}, []string{"Reuters", "Bloomberg"})
	rt := s.workflows()
	now := s.now()
	rt.Now = func() time.Time { return now }
	rt.Ask = func(context.Context, tasks.Task, string, string, map[string]any) (workflows.Answer, error) {
		return workflows.Answer{Provider: "local", Model: "local1", Text: `{"text":"regulatory risk","sources":[1],"abstain":false,"signal":"negative","confidence":0.85}`}, nil
	}
	target := "local"
	cfg := tasks.Config{DataDir: t.TempDir(), Now: rt.Now, DomainRunner: rt.Run, ResearchTarget: func(string, string) (string, error) { return target, nil }}
	e, err := tasks.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { e.Close() }()
	rt.Tasks = func() (*tasks.Engine, error) { return e, nil }
	j, err := e.CreateTask(ctx, tasks.Task{Name: "Paper research", GoalObjective: "Review public news", GoalDomain: tasks.GoalResearch, ExecMode: tasks.ExecAI, Status: tasks.StatusDraft, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 60}, Constraints: tasks.TaskConstraints{MaxRuns: 1, ExpiresAt: now.Unix() + 3600}, Attachments: tasks.TaskAttachments{AIProvider: "acct", AIModel: "local1"}, WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{{ID: "news", Kind: tasks.NodeKindData, Subtype: "world_intel"}, {ID: "step-1", Kind: tasks.NodeKindAIGovernor, Subtype: "classification", Config: map[string]any{"useTaskObjective": true}}}, Edges: []tasks.WorkflowEdge{{ID: "input-1", Source: "news", Target: "step-1", Condition: tasks.EdgeOnSuccess}}}})
	if err != nil {
		t.Fatal(err)
	}
	review, _, err := e.ReviewControl(ctx, tasks.Control{TaskID: j.ID, Action: "activate"})
	if err != nil {
		t.Fatal(err)
	}
	j, err = e.ActivateReviewed(ctx, review)
	if err != nil {
		t.Fatal(err)
	}

	e.Tick(ctx)
	var run tasks.TaskRun
	for range 150 {
		rows, err := e.Store().ListRuns(ctx, j.ID, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) > 0 {
			run = rows[0]
			if run.Status == "completed" {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if run.Status != "completed" {
		t.Fatal("schedule", run.Status, run.Error)
	}
	e.Close()
	e, err = tasks.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts, err := rt.Trade()
	if err != nil {
		t.Fatal(err)
	}
	snap, err := ts.GetSnapshot(ctx)
	if err != nil || len(snap.PaperPositions) != 0 {
		t.Fatal("implicit action", err)
	}
	_, err = ts.SubmitOrder(ctx, trade.OrderRequest{AccountID: "paper", ExecutionMode: "paper", Venue: "hyperliquid", Symbol: "BTC", Strategy: "market", Side: "buy", Quantity: 0.001})
	if err != nil {
		t.Fatal(err)
	}
	snap, err = ts.GetSnapshot(ctx)
	if err != nil || len(snap.PaperPositions) != 1 {
		t.Fatal("entry", err)
	}
	rule := trade.PaperExitRule{RunID: run.ID, PositionID: snap.PaperPositions[0].ID, MaxUSD: 1000, MinConfidence: .75}
	target = "changed"
	if _, err = rt.PaperExit(ctx, j.ID, rule); err == nil {
		t.Fatal("changed route permitted")
	}
	target = "local"
	// Publish the reopened fixture scheduler to the ordinary owner handler.
	s.taskSlot.current.Store(e)
	defer s.taskSlot.current.CompareAndSwap(e, nil)
	server, token, csrf := startV2HTTPTestServer(t, s)
	post := func(input any, want int) trade.PaperExitReceipt {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		resp := doV2JSONRequest(t, http.MethodPost, server.URL+"/api/v1/tasks/"+j.ID+"/paper-exit", server.URL, token, csrf, string(raw), "application/json")
		defer resp.Body.Close()
		if resp.StatusCode != want {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("exit status %d: %s", resp.StatusCode, b)
		}
		var got trade.PaperExitReceipt
		if want == 200 {
			if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
				t.Fatal(err)
			}
		}
		return got
	}
	post(map[string]any{"runId": run.ID, "positionId": rule.PositionID, "executionMode": "live", "signal": "negative"}, 400)
	preview := post(rule, 200)
	if preview.Review == "" || preview.FillID != "" {
		t.Fatal("preview", preview)
	}
	rule.Review = preview.Review
	// A one-run schedule has already completed. Stop still applies to its
	// unconsumed evidence, even when there is no active job left to cancel.
	if _, err = e.KillAll(ctx, "stop after preview", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err = rt.PaperExit(ctx, j.ID, rule); err == nil {
		t.Fatal("completed research authorized a new fill during stop")
	}
	if err = e.ClearKill(ctx); err != nil {
		t.Fatal(err)
	}
	receipt := post(rule, 200)
	if receipt.Pending || receipt.FillID == "" || receipt.Signal.Node != "step-1" {
		t.Fatal("commit", receipt)
	}
	if _, err = e.KillAll(ctx, "stop after commit", "owner"); err != nil {
		t.Fatal(err)
	}
	if post(rule, 200).FillID != receipt.FillID || post(trade.PaperExitRule{RunID: run.ID}, 200).FillID != receipt.FillID {
		t.Fatal("receipt changed")
	}
	journal, err := s.deskService()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := journal.ListJournalFiltered(ctx, desk.JournalFilter{Source: "paper"})
	if err != nil || len(entries) != 1 || entries[0].TicketID != rule.PositionID {
		t.Fatal("journal", err, len(entries))
	}
}
