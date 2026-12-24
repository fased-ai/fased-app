package core

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestPR6A4PolymarketPaperLiveCustodyAndSkepticVeto(t *testing.T) {
	// This fixture changes the process-wide public builder code. Keep it serial.
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()

	if !agents.MCPReadTools["polymarket_rule_audit"] {
		t.Fatalf("polymarket_rule_audit must be allowlisted in mcpReadTools")
	}

	// 1. Clean market Paper order succeeds and persists in SQLite.
	paperRec, err := s.predictionExecution().Execute(ctx, predictions.OrderRequest{
		MarketID:      "poly_fed_cut",
		Slug:          "fed-cut-25bps-q3",
		Outcome:       "YES",
		Side:          "buy",
		NotionalUSD:   100,
		ExecutionMode: "paper",
	})
	if err != nil {
		t.Fatalf("ExecutePolymarketOrder paper: %v", err)
	}
	if paperRec.Status != "filled_paper" || !paperRec.RuleAudit.Passed || paperRec.Shares <= 0 {
		t.Fatalf("unexpected paper order record: %+v", paperRec)
	}

	// 2. Disputed / ambiguous market is vetoed fail-closed by skeptic rule auditor.
	vetoRec, err := s.predictionExecution().Execute(ctx, predictions.OrderRequest{
		MarketID:      "poly_disputed_fixture",
		Slug:          "disputed-fixture",
		Outcome:       "YES",
		Side:          "buy",
		NotionalUSD:   50,
		ExecutionMode: "paper",
	})
	if !errors.Is(err, ErrPolymarketRuleVeto) || vetoRec.RuleAudit.Passed || vetoRec.RuleAudit.Code != "uma_dispute" {
		t.Fatalf("expected ErrPolymarketRuleVeto(uma_dispute), got rec=%+v err=%v", vetoRec, err)
	}

	// 3. Live Polymarket order signs strictly locally via Custody V2 EVM wallet (EIP-712).
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	ew, err := cs.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{
		Name: "Poly Trader",
		Role: custody.EVMRoleTrading,
	})
	if err != nil {
		t.Fatalf("CreateEVMWallet: %v", err)
	}

	origCode := onchain.FasedPolymarketBuilderCode
	onchain.FasedPolymarketBuilderCode = "0x0000000000000000000000000000000000000000000000000000000000fased1"
	t.Cleanup(func() { onchain.FasedPolymarketBuilderCode = origCode })

	liveRec, err := s.predictionExecution().Execute(ctx, predictions.OrderRequest{
		MarketID:      "poly_btc_150k",
		Slug:          "bitcoin-above-150k",
		Outcome:       "YES",
		Side:          "buy",
		NotionalUSD:   75,
		LimitPrice:    0.45,
		ExecutionMode: "live",
		WalletID:      ew.ID,
		Network:       "polygon",
	})
	if err != nil {
		t.Fatalf("ExecutePolymarketOrder live Custody V2: %v", err)
	}
	if liveRec.Status != "submitted_live" || !strings.HasPrefix(liveRec.SignatureHex, "0x") || len(liveRec.SignatureHex) != 132 {
		t.Fatalf("unexpected live signed order record: %+v", liveRec)
	}
	if !strings.EqualFold(liveRec.SignerAddress, ew.Address) || liveRec.BuilderCode != onchain.FasedPolymarketBuilderCode {
		t.Fatalf("unexpected signer/builder attribution: %+v", liveRec)
	}

	// 4. Read-only MCP tool polymarket_rule_audit returns verbatim rules & verdict.
	rawArgs, _ := json.Marshal(map[string]string{"marketId": "poly_fed_cut", "slug": "fed-cut-25bps-q3"})
	auditRes, err := toolPolymarketRuleAudit(ctx, s, "", rawArgs)
	if err != nil {
		t.Fatalf("toolPolymarketRuleAudit: %v", err)
	}
	b, _ := json.Marshal(auditRes)
	if !strings.Contains(string(b), "Federal Reserve") || !strings.Contains(string(b), `"verdict":"pass"`) {
		t.Fatalf("unexpected polymarket_rule_audit payload: %s", string(b))
	}
}

func TestPR6A4WorkflowPolymarketOrderAndSkepticRejection(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()

	// 1. Clean workflow executes polymarket_order in Paper mode cleanly.
	cleanTask := tasks.Task{
		ID:             "tsk_poly_clean",
		Name:           "Polymarket Macro Hedge",
		GoalDomain:     tasks.GoalNews,
		ScheduleKind:   tasks.ScheduleEvent,
		ExecMode:       tasks.ExecStandalone,
		ApprovalPolicy: tasks.ApprovalAuto,
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "da_book", Kind: tasks.NodeKindData, Subtype: tasks.SubtypePredictionBook, Label: "Hydrate Book", X: 20, Y: 40, Config: map[string]any{"venue": "polymarket", "query": "Fed"}},
				{ID: "ac_poly", Kind: tasks.NodeKindAction, Subtype: tasks.SubtypePolymarketOrder, Label: "Buy YES Hedge", X: 260, Y: 40, Config: map[string]any{"marketId": "poly_fed_cut", "slug": "fed-cut-25bps-q3", "outcome": "YES", "notionalUsd": 60}},
			},
			Edges: []tasks.WorkflowEdge{
				{ID: "e1", Source: "da_book", Target: "ac_poly", Condition: tasks.EdgeAlways},
			},
		},
	}
	outClean, err := s.workflows().RunGraph(ctx, cleanTask, tasks.RunInput{TriggerSource: "manual", RunID: "run_poly_ok"})
	if err != nil {
		t.Fatalf("clean polymarket workflow failed: %v", err)
	}
	if outClean.Status != "completed" || outClean.ActionTaken != "polymarket_order_filled_paper" {
		t.Fatalf("expected completed/polymarket_order_filled_paper, got status=%s action=%s summary=%s", outClean.Status, outClean.ActionTaken, outClean.DecisionSummary)
	}

	// 2. Disputed market workflow is cleanly blocked with deterministic rule_audit rejection.
	disputedTask := tasks.Task{
		ID:             "tsk_poly_disputed",
		Name:           "Polymarket Skeptic Guard",
		GoalDomain:     tasks.GoalNews,
		ScheduleKind:   tasks.ScheduleEvent,
		ExecMode:       tasks.ExecStandalone,
		ApprovalPolicy: tasks.ApprovalAuto,
		WorkflowGraph: &tasks.WorkflowGraph{
			Version: 1,
			Nodes: []tasks.WorkflowNode{
				{ID: "ac_poly", Kind: tasks.NodeKindAction, Subtype: tasks.SubtypePolymarketOrder, Label: "Buy Disputed", X: 100, Y: 40, Config: map[string]any{"marketId": "poly_disputed_fixture", "slug": "disputed-fixture", "outcome": "YES", "notionalUsd": 60}},
			},
		},
	}
	outVeto, err := s.workflows().RunGraph(ctx, disputedTask, tasks.RunInput{TriggerSource: "manual", RunID: "run_poly_veto"})
	if err != nil {
		t.Fatalf("disputed polymarket workflow should return clean skipped rejection, got err: %v", err)
	}
	if outVeto.Status != "skipped" || outVeto.ActionTaken != "rejected_rule_audit" || !strings.HasPrefix(outVeto.DecisionSummary, "Blocked [rule_audit]:") {
		t.Fatalf("expected skipped/rejected_rule_audit, got status=%s action=%s summary=%s", outVeto.Status, outVeto.ActionTaken, outVeto.DecisionSummary)
	}
}

func TestPR6A4PredictionsHTTPRoutes(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// GET /api/v1/predictions/polymarket/book
	resp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/predictions/polymarket/book?marketId=poly_fed_cut&slug=fed-cut-25bps-q3", ts.URL, token, csrf, "", "application/json")
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("expected 200 GET book, got %d", resp.StatusCode)
	}

	// POST /api/v1/predictions/polymarket/order (Paper)
	ordResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/order", ts.URL, token, csrf, `{"marketId":"poly_fed_cut","slug":"fed-cut-25bps-q3","outcome":"YES","side":"buy","notionalUsd":50,"executionMode":"paper"}`, "application/json")
	defer ordResp.Body.Close()
	if ordResp.StatusCode != 200 {
		t.Fatalf("expected 200 POST paper order, got %d", ordResp.StatusCode)
	}

	// POST /api/v1/predictions/polymarket/order (Disputed -> 422 rule_audit)
	vetoResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/order", ts.URL, token, csrf, `{"marketId":"poly_disputed_fixture","slug":"disputed-fixture","outcome":"YES","side":"buy","notionalUsd":50,"executionMode":"paper"}`, "application/json")
	defer vetoResp.Body.Close()
	if vetoResp.StatusCode != 422 {
		t.Fatalf("expected 422 POST disputed order, got %d", vetoResp.StatusCode)
	}

	// GET /api/v1/predictions/polymarket/orders
	listResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/predictions/polymarket/orders?limit=10", ts.URL, token, csrf, "", "application/json")
	defer listResp.Body.Close()
	if listResp.StatusCode != 200 {
		t.Fatalf("expected 200 GET orders, got %d", listResp.StatusCode)
	}
}

func TestE3PolymarketRequests(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)
	base := ts.URL + "/api/v1/predictions/polymarket/"
	const order = `{"marketId":"poly_fed_cut","slug":"fed-cut-25bps-q3","outcome":"YES","side":"buy","notionalUsd":50,"executionMode":"paper"}`
	for _, raw := range []string{order + "{}", order + strings.Repeat(" ", 32*1024), strings.TrimSuffix(order, "}") + `,"unexpected":true}`} {
		r := doV2JSONRequest(t, "POST", base+"order", ts.URL, token, csrf, raw, "application/json")
		r.Body.Close()
		if r.StatusCode != 400 {
			t.Errorf("invalid order (%d bytes) returned %d", len(raw), r.StatusCode)
		}
	}
	rt, err := s.predictionsService()
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := rt.Store.ListOrders(t.Context(), "", 50); err != nil || len(rows) != 0 {
		t.Errorf("rejected orders persisted: %d, %v", len(rows), err)
	}
	rec, err := rt.Store.SaveOrder(t.Context(), predictions.OrderRecord{ExecutionMode: "paper", Status: "filled_paper"})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"orderId":"` + rec.ID + `"}`
	r := doV2JSONRequest(t, "POST", base+"orders/cancel", ts.URL, token, csrf, body+"{}", "application/json")
	r.Body.Close()
	if got, ok, err := rt.Store.GetOrder(t.Context(), rec.ID); r.StatusCode != 400 || err != nil || !ok || got.Status != "filled_paper" {
		t.Errorf("malformed cancellation returned %d, status %s: %v", r.StatusCode, got.Status, err)
	}
	for range 2 {
		r = doV2JSONRequest(t, "POST", base+"orders/cancel", ts.URL, token, csrf, body, "application/json")
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("cancel retry %d", r.StatusCode)
		}
	}
	if _, err := toolPolymarketRuleAudit(t.Context(), s, "", json.RawMessage(`{"marketId":"poly_fed_cut","unexpected":true}`)); err == nil {
		t.Error("audit tool accepted unknown field")
	}
}

func TestE3PolymarketExpiredReview(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := cs.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{Name: "expiry", Role: custody.EVMRoleTrading})
	if err != nil {
		t.Fatal(err)
	}
	exec := s.predictionExecution()
	now := s.now()
	exec.Now = func() time.Time { return now }
	req := predictions.OrderRequest{MarketID: "poly_btc_150k", Slug: "bitcoin-above-150k", Outcome: "YES", Side: "buy", NotionalUSD: 75, LimitPrice: 0.45, ExecutionMode: "live", WalletID: w.ID, Network: "polygon"}
	_, _, submit, err := exec.PrepareLive(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(31 * time.Second)
	if _, err := submit(ctx); !errors.Is(err, predictions.ErrRuleVeto) {
		t.Errorf("stale snapshot: %v", err)
	}
	now = now.Add(31 * 24 * time.Hour)
	if _, err := submit(ctx); !errors.Is(err, predictions.ErrRuleVeto) {
		t.Errorf("expired review: %v", err)
	}
	rt, err := s.predictionsService()
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := rt.Store.ListOrders(ctx, "", 50); err != nil || len(rows) != 0 {
		t.Errorf("expired review persisted %d orders: %v", len(rows), err)
	}
}
