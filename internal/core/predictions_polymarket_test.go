package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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
	onchain.FasedPolymarketBuilderCode = "0x0000000000000000000000000000000000000000000000000000000000fa5ed1"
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

// A browser must use the authenticated in-app reader. Direct navigation
// from another site must never cause a lazy database open.
func TestPredictionHistoryBrowserOrigin(t *testing.T) {
	s := fixtureStore(t)
	token := claimFixture(t, s)
	const origin = "http://127.0.0.1:7331"
	h, err := NewHTTPHandler(s, origin, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.dir, "predictions", "polymarket.sqlite")
	for _, tc := range []struct {
		site     string
		signedIn bool
		want     int
	}{
		{"cross-site", true, http.StatusForbidden},
		{"same-origin", false, http.StatusUnauthorized},
		{"same-origin", true, http.StatusOK},
	} {
		r := httptest.NewRequest(http.MethodGet, origin+"/api/v1/predictions/polymarket/orders?limit=1", nil)
		r.Header.Set("Sec-Fetch-Site", tc.site)
		if tc.signedIn {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%s signed in=%t: got %d want %d", tc.site, tc.signedIn, w.Code, tc.want)
		}
		if tc.want != http.StatusOK {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("denied request opened store: %v", err)
			}
			continue
		}
		var result struct {
			Count *int `json:"count"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Count == nil || *result.Count != 0 {
			t.Fatal("expected empty order history")
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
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
		if got, ok, err := rt.Store.GetOrder(t.Context(), rec.ID); r.StatusCode != 400 || err != nil || !ok || got.Status != "filled_paper" {
			t.Fatalf("cancel retry %d changed fill: %s %v", r.StatusCode, got.Status, err)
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

func TestPolymarketPaperAndJournalEvidence(t *testing.T) {
	var fault atomic.Value
	fault.Store("")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state := fault.Load().(string)
		if r.URL.Path == state {
			http.Error(w, "unavailable", 503)
			return
		}
		switch r.URL.Path {
		case "/markets/123":
			fmt.Fprintf(w, `{"id":"123","version":"v2","conditionId":"abc","positionIds":["111","222"],"outcomes":["Yes","No"],"question":"Does BTC close above $100000?","description":"This market resolves to YES if the official closing price of BTC is above $100000 at the end of the specified trading day.","resolutionSource":"https://example.com/price","endDateIso":%q,"active":true,"acceptingOrders":true,"liquidityNum":250000,"volume24hr":90000}`, time.Now().Add(96*time.Hour).UTC().Format(time.RFC3339))
		case "/clob-markets/abc":
			fmt.Fprint(w, `{"t":[{"o":"YES","t":"111"},{"o":"NO","t":"222"}],"fd":{"r":0.05,"e":1,"to":true}}`)
		case "/book":
			token := r.URL.Query().Get("token_id")
			if state == "mismatch" {
				token = "999"
			}
			stamp := time.Now().UnixMilli()
			if state == "stale" {
				stamp -= 120000
			}
			fmt.Fprintf(w, `{"timestamp":"%d","market":"abc","asset_id":%q,"version":"v2","tick_size":"0.01","min_order_size":"5","bids":[{"price":"0.62","size":"100"}],"asks":[{"price":"0.64","size":"60"},{"price":"0.63","size":"40"}]}`, stamp, token)
			if state == "extra" {
				fmt.Fprint(w, `{}`)
			}
		case "/v2/trades":
			switch state {
			case "truncated":
				fmt.Fprint(w, `{"data":[`)
			case "missing":
				fmt.Fprint(w, `{}`)
			case "next":
				if r.URL.Query().Get("cursor") != "page+2" {
					fmt.Fprint(w, `{"data":[],"pagination":{"next_cursor":"page+2"}}`)
					return
				}
				http.Error(w, "retry", 503)
			default:
				fmt.Fprint(w, `{"data":[],"pagination":{"next_cursor":null}}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	s := fixtureStore(t)
	s.providerFixture = true
	rt, err := s.predictionsService()
	if err != nil {
		t.Fatal(err)
	}
	rt.Client = predictions.NewPolymarketClient(predictions.ClientConfig{HTTPClient: upstream.Client(), GammaBase: upstream.URL, CLOBBase: upstream.URL, DataBase: upstream.URL})
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cs.CreateNativeEVMWallet(t.Context(), custody.EVMCreateWalletRequest{Name: "Paper test", Role: custody.EVMRoleTrading}); err != nil {
		t.Fatal(err)
	}
	ts, token, csrf := startV2HTTPTestServer(t, s)
	post := func(path string, body map[string]any) (int, []byte) {
		return doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/"+path, ts.URL, token, csrf, "", body)
	}
	for _, tc := range []struct {
		name, fault string
		px, amount  float64
	}{
		{"below ask", "", 0.50, 25},
		{"insufficient depth", "", 0.64, 128},
		{"book failed", "/book", 0.63, 18.90},
		{"missing fees", "/clob-markets/abc", 0.63, 18.90},
		{"wrong token", "mismatch", 0.63, 18.90},
		{"expired book", "stale", 0.63, 18.90},
		{"trailing JSON", "extra", 0.63, 18.90},
	} {
		fault.Store(tc.fault)
		code, _ := post("order", map[string]any{"marketId": "123", "outcome": "YES", "side": "buy", "notionalUsd": tc.amount, "limitPrice": tc.px, "executionMode": "paper"})
		if code < 400 {
			t.Errorf("%s accepted: %d", tc.name, code)
		}
	}
	if history, err := rt.Store.ListOrders(t.Context(), "123", 20); err != nil || len(history) != 0 {
		t.Errorf("invalid fills persisted: %d %v", len(history), err)
	}
	fault.Store("")
	code, b := post("order", map[string]any{"marketId": "123", "outcome": "YES", "side": "buy", "notionalUsd": 32, "limitPrice": 0.64, "executionMode": "paper"})
	if code != 200 {
		t.Fatalf("valid sweep: %d %.170s", code, b)
	}
	rows, err := rt.Store.ListOrders(t.Context(), "123", 20)
	if err != nil || len(rows) != 1 || rows[0].Shares != 50 || rows[0].NotionalUSD != 31.60 || rows[0].FeeUSD != 0.5814 {
		t.Errorf("expected one 40@.63 + 10@.64 fill, %d rows, %v", len(rows), err)
	}
	for _, v := range []string{"/v2/trades", "truncated", "missing", "next", ""} {
		fault.Store(v)
		code, data := post("journal/sync", map[string]any{})
		if (code == 200) != (v == "") {
			t.Errorf("journal %q: %d %.120s", v, code, data)
		}
	}
}
