package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestPR6A5NewsEventStudyAndHubForkBindings(t *testing.T) {
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	srv.Store.providerFixture = true
	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)

	// 1. QuantLab strict post-received_at News Event Study route + MCP tool.
	ql, err := srv.Store.quantLabService()
	if err != nil {
		t.Fatalf("quantLabService: %v", err)
	}
	mdSvc, err := srv.Store.marketDataService()
	if err != nil {
		t.Fatalf("marketDataService: %v", err)
	}
	series, err := mdSvc.GetCandles(t.Context(), "hyperliquid", "BTC", "5m", marketdata.TransformOptions{}, 320)
	if err != nil || len(series.Candles) < 60 {
		t.Fatalf("expected fixture candles (>=60), got %d err=%v", len(series.Candles), err)
	}
	_ = ql
	midTs := series.Candles[20].Time
	studyBody := fmt.Sprintf(`{
		"venue":"hyperliquid",
		"symbol":"BTC",
		"interval":"5m",
		"slippageBps":5,
		"feeBps":4,
		"events":[
			{"storyId":"st-valid","title":"FOMC cut","direction":1,"receivedAtMs":%d,"publishedAtSec":%d,"predictedProb":0.75,"resolvedOutcome":1},
			{"storyId":"st-lookahead","title":"Missing receivedAt","direction":1,"receivedAtMs":0,"publishedAtSec":%d}
		]
	}`, midTs*1000, midTs-120, midTs)
	studyResp := stage4Req(h, "POST", srv.URL, "/api/v1/lab/news-event-study", studyBody, token, srv.URL, csrfToken(token))
	if studyResp.Code != 200 {
		t.Fatalf("POST /api/v1/lab/news-event-study failed (%d): %s", studyResp.Code, studyResp.Body.String())
	}
	var report quantlab.NewsEventStudyReport
	if err := json.Unmarshal(studyResp.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode study report: %v", err)
	}
	if !report.ZeroLookaheadVerified || report.EvaluatedEvents != 1 || report.SkippedNoTimestampCount != 1 {
		t.Fatalf("expected 1 evaluated and 1 skipped no-timestamp event, got %+v", report)
	}
	if len(report.Horizons) != 5 {
		t.Fatalf("expected 5 standard horizons (+5m..+24h), got %d", len(report.Horizons))
	}
	if report.BrierSamples != 1 {
		t.Fatalf("expected 1 Brier sample, got %d", report.BrierSamples)
	}

	// Verify run_news_event_study read-only MCP tool executes cleanly.
	toolRes, toolErr := toolRunNewsEventStudy(t.Context(), srv.Store, "", json.RawMessage(studyBody))
	if toolErr != nil {
		t.Fatalf("toolRunNewsEventStudy: %v", toolErr)
	}
	repFromTool, ok := toolRes.(quantlab.NewsEventStudyReport)
	if !ok || repFromTool.EvaluatedEvents != 1 {
		t.Fatalf("unexpected toolRunNewsEventStudy result: %#v", toolRes)
	}

	// 2. Create a News-to-Trade task with Polymarket rule-audit node, then export with paper proof.
	eng, err := srv.Store.tasksEngine()
	if err != nil {
		t.Fatalf("tasksEngine: %v", err)
	}
	srcTask, err := eng.CreateTask(t.Context(), tasks.Task{
		Name:          "Macro HL Poly Hedge",
		GoalDomain:    tasks.GoalTrading,
		GoalObjective: "React to fast macro catalysts with HL perp + Polymarket rule-audited hedge.",
		ScheduleKind:  tasks.ScheduleInterval,
		ScheduleSpec:  tasks.ScheduleSpec{IntervalSec: 60},
		ExecMode:      tasks.ExecHybrid,
		ExecutionBinding: tasks.ExecutionBinding{
			AccountID: "paper",
			Venue:     "hyperliquid",
			Symbol:    "BTC",
		},
		Constraints: tasks.TaskConstraints{
			MaxSpendUSD:     250,
			DailyLossCapUSD: 100,
		},
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "n1", Kind: tasks.NodeKindTrigger, Subtype: tasks.SubtypeNewsEvent, Label: "Fast Macro News", Config: map[string]any{"walletHandle": "secret-wallet-should-strip"}},
				{ID: "n2", Kind: tasks.NodeKindCondition, Subtype: tasks.SubtypeNewsGate, Label: "Credibility Gate"},
				{ID: "n3", Kind: tasks.NodeKindAction, Subtype: tasks.SubtypePolymarketOrder, Label: "Polymarket Hedge", Config: map[string]any{"venue": "polymarket"}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "n1", Target: "n2", Condition: tasks.EdgeAlways},
				{ID: "e2", Source: "n2", Target: "n3", Condition: tasks.EdgeOnSuccess},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	expBody := fmt.Sprintf(`{"taskId":%q,"authorName":"Desk Maintainer","version":"1.0.0","includePaperProof":true,"proofWindowDays":14}`, srcTask.ID)
	expResp := stage4Req(h, "POST", srv.URL, "/api/v1/hub/export-task", expBody, token, srv.URL, csrfToken(token))
	if expResp.Code != 200 {
		t.Fatalf("POST /api/v1/hub/export-task failed (%d): %s", expResp.Code, expResp.Body.String())
	}
	var exported hub.Package
	if err := json.Unmarshal(expResp.Body.Bytes(), &exported); err != nil {
		t.Fatalf("decode exported pkg: %v", err)
	}
	if strings.Contains(exported.Payload, "secret-wallet-should-strip") {
		t.Fatalf("exported payload leaked walletHandle: %s", exported.Payload)
	}
	var exportedFlow hub.TaskFlowPayload
	if err := json.Unmarshal([]byte(exported.Payload), &exportedFlow); err != nil {
		t.Fatalf("decode exported flow payload: %v", err)
	}
	if exportedFlow.Requires == nil || exportedFlow.Capabilities == nil {
		t.Fatalf("expected requires & capabilities in exported payload: %+v", exportedFlow)
	}
	if !exportedFlow.Capabilities.RequiresRuleAudit || !exportedFlow.Capabilities.HasStoryRiskCap {
		t.Fatalf("expected requiresRuleAudit and hasStoryRiskCap true, got %+v", exportedFlow.Capabilities)
	}
	if exportedFlow.ProofReceipts == nil || exportedFlow.ProofReceipts.PaperJournal == nil || !exportedFlow.ProofReceipts.PaperJournal.Anonymized || exportedFlow.ProofReceipts.PaperJournal.WindowDays != 14 {
		t.Fatalf("expected anonymized 14d paper proof receipt, got %+v", exportedFlow.ProofReceipts)
	}

	// 3. Install with Bind & Review bindings -> MUST apply overrides while locking Paper + Draft + Manual + Tainted.
	instBody := fmt.Sprintf(`{
		"id":%q,
		"bindings":{"venue":"hyperliquid","symbol":"ETH","maxSpendUsd":125,"dailyLossCapUsd":40}
	}`, exported.ID)
	instResp := stage4Req(h, "POST", srv.URL, "/api/v1/hub/install", instBody, token, srv.URL, csrfToken(token))
	if instResp.Code != 200 {
		t.Fatalf("POST /api/v1/hub/install with bindings failed (%d): %s", instResp.Code, instResp.Body.String())
	}
	allTasks, err := eng.Store().ListTasks(t.Context(), tasks.TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	var installedTask *tasks.Task
	for i := range allTasks {
		if allTasks[i].CreatedVia == "hub" && allTasks[i].TemplateID == exported.ID {
			installedTask = &allTasks[i]
			break
		}
	}
	if installedTask == nil {
		t.Fatalf("installed task not found")
	}
	if installedTask.ExecutionBinding.WalletHandle != "" || installedTask.ExecutionBinding.AccountID != "" || installedTask.ExecutionBinding.Broker != "" || installedTask.Status != tasks.StatusDraft || installedTask.ApprovalPolicy != tasks.ApprovalManual || !installedTask.Tainted {
		t.Fatalf("installed task broke fail-safe Paper+Draft+Manual+Tainted defaults: %+v", installedTask)
	}
	if installedTask.ExecutionBinding.Symbol != "ETH" || installedTask.Constraints.MaxSpendUSD != 125 || installedTask.Constraints.DailyLossCapUSD != 40 {
		t.Fatalf("bindings not applied: binding=%+v constraints=%+v", installedTask.ExecutionBinding, installedTask.Constraints)
	}

	// 4. Fork package -> creates Draft Paper task + newly signed Hub package carrying immutable forkedFrom lineage.
	forkBody := fmt.Sprintf(`{
		"packageId":%q,
		"name":"My Custom Macro Hedge",
		"authorName":"Community Forker",
		"bindings":{"symbol":"SOL","maxSpendUsd":80}
	}`, exported.ID)
	forkResp := stage4Req(h, "POST", srv.URL, "/api/v1/hub/fork", forkBody, token, srv.URL, csrfToken(token))
	if forkResp.Code != 200 {
		t.Fatalf("POST /api/v1/hub/fork failed (%d): %s", forkResp.Code, forkResp.Body.String())
	}
	var forkOut struct {
		Task       tasks.Task     `json:"task"`
		Package    hub.Package    `json:"package"`
		ForkedFrom hub.ForkOrigin `json:"forkedFrom"`
	}
	if err := json.Unmarshal(forkResp.Body.Bytes(), &forkOut); err != nil {
		t.Fatalf("decode fork response: %v", err)
	}
	if forkOut.Task.ExecutionBinding.WalletHandle != "" || forkOut.Task.ExecutionBinding.AccountID != "" || forkOut.Task.ExecutionBinding.Broker != "" || forkOut.Task.Status != tasks.StatusDraft || forkOut.Task.ApprovalPolicy != tasks.ApprovalManual || !forkOut.Task.Tainted {
		t.Fatalf("forked task broke fail-safe defaults: %+v", forkOut.Task)
	}
	if forkOut.Task.ExecutionBinding.Symbol != "SOL" || forkOut.Task.Constraints.MaxSpendUSD != 80 {
		t.Fatalf("fork bindings not applied: %+v %+v", forkOut.Task.ExecutionBinding, forkOut.Task.Constraints)
	}
	if forkOut.ForkedFrom.PackageID != exported.ID || forkOut.ForkedFrom.SHA256 != exported.PayloadSHA256 || forkOut.ForkedFrom.Version != exported.Version {
		t.Fatalf("unexpected forkedFrom lineage: %+v", forkOut.ForkedFrom)
	}
	if err := hub.VerifyPackage(&forkOut.Package); err != nil {
		t.Fatalf("forked hub package failed Ed25519 signature verification: %v", err)
	}
	var forkedFlow hub.TaskFlowPayload
	if err := json.Unmarshal([]byte(forkOut.Package.Payload), &forkedFlow); err != nil {
		t.Fatalf("decode forked flow payload: %v", err)
	}
	if forkedFlow.ForkedFrom == nil || forkedFlow.ForkedFrom.PackageID != exported.ID || forkedFlow.ForkedFrom.SHA256 != exported.PayloadSHA256 {
		t.Fatalf("forked payload missing immutable forkedFrom lineage: %+v", forkedFlow.ForkedFrom)
	}
}
