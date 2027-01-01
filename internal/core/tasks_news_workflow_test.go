package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func seedNewsStoryForWorkflowTest(t *testing.T, s *Store, title, category, catalyst string, tickers []string, publishers []string) worldintel.CanonicalStory {
	t.Helper()
	wi, err := s.worldIntelService()
	if err != nil {
		t.Fatalf("worldIntelService: %v", err)
	}
	nowMs := s.now().UTC().UnixMilli()
	for i, pub := range publishers {
		src := worldintel.SourceConfig{
			ID:       "src_" + strings.ToLower(pub),
			Name:     pub,
			Kind:     "rss",
			Lane:     "fast",
			Category: category,
			Tier:     1,
			Enabled:  true,
		}
		ev := worldintel.IntelEvent{
			ID:          "ev_" + strings.ToLower(pub) + "_" + string(rune('a'+i)),
			SourceID:    src.ID,
			SourceName:  pub,
			Title:       title,
			Summary:     "Breaking market catalyst affecting " + strings.Join(tickers, ", "),
			URL:         "https://" + strings.ToLower(pub) + ".example.com/breaking/btc-etf",
			Category:    category,
			Catalyst:    catalyst,
			Tickers:     tickers,
			PublishedAt: nowMs / 1000,
			Sentiment:   "bullish",
			Urgency:     0.90,
		}
		if i > 0 {
			ev.Summary = "Independent confirmation from the published regulatory filing for " + strings.Join(tickers, ", ")
		}
		if _, err := wi.IngestFastLaneEvents(t.Context(), src, []worldintel.IntelEvent{ev}, nowMs); err != nil {
			t.Fatalf("IngestFastLaneEvents(%s): %v", pub, err)
		}
	}
	stories, err := wi.ListStories(t.Context(), worldintel.StoryFilter{Query: title, Limit: 5})
	if err != nil || len(stories) == 0 {
		t.Fatalf("ListStories expected seeded story, got %d err=%v", len(stories), err)
	}
	return stories[0]
}

func TestPR6A3NewsWorkflowPipelineAndStoryRiskCap(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()

	story := seedNewsStoryForWorkflowTest(t, s, "SEC approves spot BTC ETF options expansion", "crypto", "regulatory", []string{"BTC"}, []string{"Reuters", "Bloomberg"})

	ts, err := s.tradeService()
	if err != nil {
		t.Fatalf("tradeService: %v", err)
	}
	pol := trade.DefaultRiskPolicy()
	pol.MaxNotionalPerStoryUSD = 400
	if _, err := ts.UpdatePolicy(ctx, pol); err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	graph := &tasks.WorkflowGraph{
		Version: 1,
		Nodes: []tasks.WorkflowNode{
			{ID: "tr_news", Kind: tasks.NodeKindTrigger, Subtype: tasks.SubtypeNewsEvent, Label: "Breaking News", X: 20, Y: 40, Config: map[string]any{"storyId": story.StoryID}},
			{ID: "da_cluster", Kind: tasks.NodeKindData, Subtype: tasks.SubtypeStoryCluster, Label: "Story Cluster", X: 200, Y: 40},
			{ID: "co_gate", Kind: tasks.NodeKindCondition, Subtype: tasks.SubtypeNewsGate, Label: "News Gate", X: 380, Y: 40, Config: map[string]any{"minCredibility": 50, "minPublishers": 2, "maxAgeSec": 3600}},
			{ID: "ai_thesis", Kind: tasks.NodeKindAIGovernor, Subtype: tasks.SubtypeNewsThesis, Label: "News Thesis", X: 560, Y: 40, Config: map[string]any{"minMateriality": 40, "vetoOnIgnore": false}},
			{ID: "ac_trade", Kind: tasks.NodeKindAction, Subtype: "trade_order", Label: "Paper Buy BTC", X: 740, Y: 40, Config: map[string]any{"venue": "hyperliquid", "symbol": "BTC", "side": "buy", "notionalUsd": 300}},
			{ID: "rf_eval", Kind: tasks.NodeKindReflect, Subtype: tasks.SubtypeNewsOutcomeEval, Label: "Outcome Eval", X: 920, Y: 40},
		},
		Edges: []tasks.WorkflowEdge{
			{ID: "e1", Source: "tr_news", Target: "da_cluster", Condition: tasks.EdgeAlways},
			{ID: "e2", Source: "da_cluster", Target: "co_gate", Condition: tasks.EdgeAlways},
			{ID: "e3", Source: "co_gate", Target: "ai_thesis", Condition: tasks.EdgeOnSuccess, SourcePort: "true"},
			{ID: "e4", Source: "ai_thesis", Target: "ac_trade", Condition: tasks.EdgeOnSuccess, SourcePort: "true"},
			{ID: "e5", Source: "ac_trade", Target: "rf_eval", Condition: tasks.EdgeAlways},
		},
	}

	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatalf("tasksEngine: %v", err)
	}
	t1, err := eng.CreateTask(ctx, tasks.Task{
		Name:             "News Macro Buy 1",
		GoalDomain:       tasks.GoalTrading,
		GoalObjective:    "Trade breaking BTC ETF news",
		ScheduleKind:     tasks.ScheduleInterval,
		ScheduleSpec:     tasks.ScheduleSpec{IntervalSec: 300},
		ExecMode:         tasks.ExecHybrid,
		ApprovalPolicy:   tasks.ApprovalAuto,
		ExecutionBinding: tasks.ExecutionBinding{Venue: "hyperliquid", Symbol: "BTC", AccountID: "paper"},
		WorkflowGraph:    graph,
	})
	if err != nil {
		t.Fatalf("CreateTask t1: %v", err)
	}

	// Run 1: $300 <= $400 per-story cap -> must execute cleanly.
	out1, err := s.workflows().RunGraph(ctx, t1, tasks.RunInput{TriggerSource: "manual", RunID: "run_1"})
	if err != nil {
		t.Fatalf("Run 1 failed: %v", err)
	}
	if out1.Status != "completed" || out1.ActionTaken != "trade_order_routed" {
		t.Fatalf("Run 1 expected completed/trade_order_routed, got status=%s action=%s summary=%s", out1.Status, out1.ActionTaken, out1.DecisionSummary)
	}

	// Run 2 on same story ($300 + $300 = $600 > $400) -> deterministic skipped rejection with story_risk_cap.
	out2, err := s.workflows().RunGraph(ctx, t1, tasks.RunInput{TriggerSource: "manual", RunID: "run_2"})
	if err != nil {
		t.Fatalf("Run 2 should return clean skipped rejection, got error: %v", err)
	}
	if out2.Status != "skipped" || out2.ActionTaken != "rejected_story_risk_cap" {
		t.Fatalf("Run 2 expected skipped/rejected_story_risk_cap, got status=%s action=%s summary=%s", out2.Status, out2.ActionTaken, out2.DecisionSummary)
	}
	if !strings.HasPrefix(out2.DecisionSummary, "Blocked [story_risk_cap]:") {
		t.Fatalf("Run 2 summary missing canonical prefix: %s", out2.DecisionSummary)
	}
	rej := tasks.ParseRunRejection(out2.ResultJSON)
	if rej == nil || rej.Code != tasks.RejectStoryRiskCap || rej.NodeID != "ac_trade" {
		t.Fatalf("Run 2 ParseRunRejection unexpected: %+v", rej)
	}

	// Verify defensive risk_action (flatten_symbol, ReduceOnly=true) SUCCEEDS even though story cap is exhausted!
	flattenTask := tasks.Task{
		ID:               "tsk_risk_flatten",
		Name:             "Exploit Circuit Breaker",
		GoalDomain:       tasks.GoalTrading,
		ScheduleKind:     tasks.ScheduleInterval,
		ExecMode:         tasks.ExecStandalone,
		ApprovalPolicy:   tasks.ApprovalAuto,
		ExecutionBinding: tasks.ExecutionBinding{Venue: "hyperliquid", Symbol: "BTC", AccountID: "paper"},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "tr1", Kind: tasks.NodeKindTrigger, Subtype: tasks.SubtypeNewsEvent, Label: "Exploit Alert", X: 20, Y: 40, Config: map[string]any{"storyId": story.StoryID}},
				{ID: "da1", Kind: tasks.NodeKindData, Subtype: tasks.SubtypePortfolioExposure, Label: "Check Exposure", X: 220, Y: 40, Config: map[string]any{"symbol": "BTC"}},
				{ID: "ac1", Kind: tasks.NodeKindAction, Subtype: tasks.SubtypeRiskAction, Label: "Flatten BTC", X: 420, Y: 40, Config: map[string]any{"riskMode": "flatten_symbol", "symbol": "BTC"}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "tr1", Target: "da1", Condition: tasks.EdgeAlways},
				{ID: "e2", Source: "da1", Target: "ac1", Condition: tasks.EdgeAlways},
			},
		},
	}
	outFlat, err := s.workflows().RunGraph(ctx, flattenTask, tasks.RunInput{TriggerSource: "manual", RunID: "run_flat"})
	if err != nil {
		t.Fatalf("flatten risk_action failed: %v", err)
	}
	if outFlat.Status != "completed" || outFlat.ActionTaken != "risk_action_flatten_symbol" {
		t.Fatalf("flatten expected completed/risk_action_flatten_symbol, got status=%s action=%s summary=%s", outFlat.Status, outFlat.ActionTaken, outFlat.DecisionSummary)
	}
}

func TestPR6A3DeterministicRejectionTraceAndMCPTool(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()

	if !agents.MCPReadTools["tasks_rejection_trace"] {
		t.Fatalf("tasks_rejection_trace must be allowlisted in mcpReadTools")
	}

	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatalf("tasksEngine: %v", err)
	}
	// Trigger a deterministic priced_in_guard rejection using injected odds >= 0.90.
	created, err := eng.CreateTask(ctx, tasks.Task{
		Name:             "Priced-In Rejection Guard",
		GoalDomain:       tasks.GoalNews,
		GoalObjective:    "Block late entries when crowd odds >= 90%",
		ScheduleKind:     tasks.ScheduleEvent,
		ScheduleSpec:     tasks.ScheduleSpec{EventFilter: "news.breaking"},
		ExecMode:         tasks.ExecStandalone,
		ApprovalPolicy:   tasks.ApprovalManual,
		ExecutionBinding: tasks.ExecutionBinding{Venue: "hyperliquid", Symbol: "BTC", AccountID: "paper"},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "tr_pred", Kind: tasks.NodeKindTrigger, Subtype: tasks.SubtypePredictionShift, Label: "Odds Shift", X: 20, Y: 40},
				{ID: "co_priced", Kind: tasks.NodeKindCondition, Subtype: tasks.SubtypePricedInGuard, Label: "Priced-In Guard", X: 240, Y: 40, Config: map[string]any{"maxYesProb": 0.85}},
				{ID: "ac_ord", Kind: tasks.NodeKindAction, Subtype: "trade_order", Label: "Order", X: 460, Y: 40, Config: map[string]any{"symbol": "BTC", "side": "buy", "notionalUsd": 100}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "tr_pred", Target: "co_priced", Condition: tasks.EdgeAlways},
				{ID: "e2", Source: "co_priced", Target: "ac_ord", Condition: tasks.EdgeOnSuccess, SourcePort: "true"},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	// Run via ExecuteEvent or manual executeTaskWorkflowGraph + persist run.
	runOut, err := s.workflows().RunGraph(ctx, created, tasks.RunInput{
		TriggerSource:    "event",
		RunID:            "run_priced_1",
		EventPayloadJSON: `{"yesProb":0.94,"oddsDelta24h":0.18}`,
	})
	if err != nil {
		t.Fatalf("executeTaskWorkflowGraph: %v", err)
	}
	if runOut.Status != "skipped" || !strings.HasPrefix(runOut.DecisionSummary, "Blocked [priced_in_odds]:") {
		t.Fatalf("expected skipped priced_in_odds, got status=%s summary=%s", runOut.Status, runOut.DecisionSummary)
	}
	// Record the TaskRun so tasks_rejection_trace queries SQLite cleanly.
	nowSec := s.now().UTC().Unix()
	if _, err := eng.Store().RecordRun(ctx, tasks.TaskRun{
		ID:              "run_priced_1",
		TaskID:          created.ID,
		TriggerSource:   "event",
		ExecMode:        created.ExecMode,
		Status:          runOut.Status,
		StartedAt:       nowSec,
		FinishedAt:      nowSec,
		ActionTaken:     runOut.ActionTaken,
		DecisionSummary: runOut.DecisionSummary,
		ResultJSON:      runOut.ResultJSON,
	}, 0); err != nil {
		t.Fatalf("RecordRun: %v", err)
	}

	rawArgs, _ := json.Marshal(map[string]any{"taskId": created.ID, "limit": 5})
	res, err := registeredTaskTool(t, "tasks_rejection_trace").execute(ctx, s, "", rawArgs)
	if err != nil {
		t.Fatalf("tasks_rejection_trace: %v", err)
	}
	resJSON, _ := json.Marshal(res)
	if !strings.Contains(string(resJSON), "priced_in_odds") || !strings.Contains(string(resJSON), "Blocked [priced_in_odds]") {
		t.Fatalf("tasks_rejection_trace missing priced_in_odds trace: %s", string(resJSON))
	}
}

func TestPR6A3RiskActionPauseBots(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()

	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatalf("tasksEngine: %v", err)
	}
	victim, err := eng.CreateTask(ctx, tasks.Task{
		Name:             "Active SOL Bot",
		GoalDomain:       tasks.GoalTrading,
		GoalObjective:    "Run SOL grid",
		ScheduleKind:     tasks.ScheduleInterval,
		ScheduleSpec:     tasks.ScheduleSpec{IntervalSec: 300},
		ExecMode:         tasks.ExecStandalone,
		ApprovalPolicy:   tasks.ApprovalManual,
		ExecutionBinding: tasks.ExecutionBinding{Venue: "hyperliquid", Symbol: "SOL", AccountID: "paper"},
	})
	if err != nil {
		t.Fatalf("CreateTask victim: %v", err)
	}
	if _, err := eng.Activate(ctx, victim.ID); err != nil {
		t.Fatalf("Activate victim: %v", err)
	}

	breaker := tasks.Task{
		ID:           "tsk_breaker",
		Name:         "Exploit Bot Pauser",
		GoalDomain:   tasks.GoalTrading,
		ScheduleKind: tasks.ScheduleEvent,
		ExecMode:     tasks.ExecStandalone,
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "ac_pause", Kind: tasks.NodeKindAction, Subtype: tasks.SubtypeRiskAction, Label: "Pause SOL Bots", X: 80, Y: 40, Config: map[string]any{"riskMode": "pause_bots", "symbol": "SOL"}},
			},
		},
	}
	out, err := s.workflows().RunGraph(ctx, breaker, tasks.RunInput{TriggerSource: "event", RunID: "run_pause_1"})
	if err != nil {
		t.Fatalf("pause_bots failed: %v", err)
	}
	if out.ActionTaken != "risk_action_pause_bots" {
		t.Fatalf("expected risk_action_pause_bots, got %s (%s)", out.ActionTaken, out.DecisionSummary)
	}
	after, err := eng.Store().GetTask(ctx, victim.ID)
	if err != nil {
		t.Fatalf("GetTask victim: %v", err)
	}
	if after.Status != tasks.StatusPaused {
		t.Fatalf("expected victim bot to be paused, got status=%s", after.Status)
	}
}
