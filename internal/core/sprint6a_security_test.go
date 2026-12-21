package core

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestSprint6AStepUpHardeningAndWorkflowGraphVeto(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())

	srv.Store.marketDataTransport = devnetRPCTestTransport()
	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)
	csrf := csrfToken(token)

	// 1. POST /api/v1/tasks/from-template MUST require step-up when template is financial (mining/trading)
	// even if overrides omit GoalDomain and only set status=active + approvalPolicy=auto.
	eng, err := srv.Store.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	libs, err := eng.Store().ListLibraries(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	finTemplateID := ""
	for _, tpl := range libs.Templates {
		if tpl.DefaultTask.GoalDomain == tasks.GoalMining || tpl.DefaultTask.GoalDomain == tasks.GoalTrading {
			finTemplateID = tpl.ID
			break
		}
	}
	if finTemplateID == "" {
		t.Fatal("expected at least one seeded financial (mining/trading) template")
	}
	tplBypass := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/tasks/from-template",
		`{"templateId":"`+finTemplateID+`","overrides":{"status":"active","approvalPolicy":"auto"}}`,
		token, srv.URL, csrf)
	if tplBypass.Code != http.StatusForbidden || !strings.Contains(tplBypass.Body.String(), "step_up_required") {
		t.Fatalf("expected step_up_required blocking financial template auto-activate without GoalDomain override, got (%d): %s", tplBypass.Code, tplBypass.Body.String())
	}

	// 2. PATCH /api/v1/tasks/{id} MUST require step-up when escalating approvalPolicy=auto on an active task
	// while omitting "status" in the PATCH body (inheriting cur.Status == active).
	created, err := eng.CreateTask(t.Context(), tasks.Task{
		Name:           "Active Trading Draft",
		GoalDomain:     tasks.GoalTrading,
		ExecMode:       tasks.ExecStandalone,
		ScheduleKind:   tasks.ScheduleInterval,
		ScheduleSpec:   tasks.ScheduleSpec{IntervalSec: 300},
		ApprovalPolicy: tasks.ApprovalManual,
		Status:         tasks.StatusActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	patchBypass := stage4Req(h, http.MethodPatch, srv.URL, "/api/v1/tasks/"+created.ID,
		`{"name":"Active Trading Draft","approvalPolicy":"auto"}`,
		token, srv.URL, csrf)
	if patchBypass.Code != http.StatusForbidden || !strings.Contains(patchBypass.Body.String(), "step_up_required") {
		t.Fatalf("expected step_up_required blocking PATCH auto-escalation on active task with omitted status, got (%d): %s", patchBypass.Code, patchBypass.Body.String())
	}

	// 3. Mining execute MUST reject an unbound X-Fased-Step-Up token (digest == "") on local custody.
	cust, err := srv.Store.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w1, err := cust.CreateNativeWallet(t.Context(), "MiningBind", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := custody.WalletPolicy{
		Role:         custody.RoleMining,
		ApprovalMode: custody.ApprovalManualReview,
		Operations:   custody.AllMiningOperations(),
		Programs:     []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetQAProgramID},
		SOLCap:       custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 100_000_000, MaxDailyRaw: 500_000_000},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetQAProgramID,
			LedgerID:              onchain.WENMiningDevnetQALedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetQAELFSHA256,
			MaxSOLPerRoundLamport: 100_000_000,
			MaxDailySOLLamports:   500_000_000,
		},
	}
	if _, err := cust.UpdatePolicy(t.Context(), w1.ID, pol, true, w1.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	// Mint an UNBOUND execute step-up token (no txDigest!).
	suResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/auth/step-up",
		`{"password":"`+testPassword+`","action":"execute","walletId":"`+w1.ID+`"}`,
		token, srv.URL, csrf)
	if suResp.Code != http.StatusOK {
		t.Fatalf("mint unbound execute step-up failed (%d): %s", suResp.Code, suResp.Body.String())
	}
	var suParsed struct {
		StepUpToken string `json:"stepUpToken"`
	}
	if err := json.Unmarshal(suResp.Body.Bytes(), &suParsed); err != nil || suParsed.StepUpToken == "" {
		t.Fatalf("missing stepUpToken: %s", suResp.Body.String())
	}
	unboundClaim := stage4ReqWithStepUp(h, http.MethodPost, srv.URL, "/api/v1/mining/claim",
		`{"walletId":"`+w1.ID+`","cluster":"devnet","asset":"sol","roundSlot":1,"shardId":0,"page":0,"entryRow":0}`,
		token, srv.URL, csrf, suParsed.StepUpToken)
	if unboundClaim.Code != http.StatusForbidden || !strings.Contains(unboundClaim.Body.String(), "step_up_required") {
		t.Fatalf("expected unbound execute step-up token to be rejected on /mining/claim, got (%d): %s", unboundClaim.Code, unboundClaim.Body.String())
	}

	// 4. WorkflowGraph NodeKindAction MUST be skipped when upstream NodeKindCondition fails (urgency below threshold).
	graphTask := tasks.Task{
		ID:         "tsk_graph_veto",
		Name:       "Urgency Veto Test",
		GoalDomain: tasks.GoalNews,
		ExecMode:   tasks.ExecStandalone,
		WorkflowGraph: &tasks.WorkflowGraph{
			Nodes: []tasks.WorkflowNode{
				{ID: "n1", Kind: tasks.NodeKindTrigger, Label: "Trigger"},
				{ID: "n2", Kind: tasks.NodeKindData, Subtype: "world_intel", Label: "News"},
				{ID: "n3", Kind: tasks.NodeKindCondition, Label: "Urgency Gate", Config: map[string]any{"minUrgency": 0.9999}},
				{ID: "n4", Kind: tasks.NodeKindAction, Label: "Execute Action"},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "n1", Target: "n2", Condition: tasks.EdgeAlways},
				{ID: "e2", Source: "n2", Target: "n3", Condition: tasks.EdgeAlways},
				{ID: "e3", Source: "n3", Target: "n4", Condition: tasks.EdgeAlways},
			},
		},
	}
	out, gErr := srv.Store.workflows().RunGraph(t.Context(), graphTask, tasks.RunInput{TriggerSource: "manual"})
	if gErr != nil {
		t.Fatalf("executeTaskWorkflowGraph: %v", gErr)
	}
	var parsed struct {
		NodeTraces []tasks.NodeTrace `json:"nodeTraces"`
	}
	if err := json.Unmarshal([]byte(out.ResultJSON), &parsed); err != nil {
		t.Fatalf("decode nodeTraces: %v", err)
	}
	foundActionSkipped := false
	for _, tr := range parsed.NodeTraces {
		if tr.NodeID == "n4" && tr.Status == "skipped" {
			foundActionSkipped = true
		}
	}
	if !foundActionSkipped {
		t.Fatalf("expected NodeKindAction n4 to be skipped when NodeKindCondition failed, traces=%+v", parsed.NodeTraces)
	}
}
