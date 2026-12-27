package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func TestAccountBoundaryDiscoveryOnly(t *testing.T) {
	s := fixtureStore(t)
	const origin = "http://127.0.0.1:7331"
	h, err := NewHTTPHandler(s, origin, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	token := claimFixture(t, s)
	if err = os.WriteFile(s.feeds.DataPluginsPath(), []byte(`{"version":1,"plugins":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, broken := range []bool{false, true} {
		if broken {
			if err := os.WriteFile(filepath.Join(s.dir, "venue-accounts.json"), []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		r := stage4Req(h, "GET", origin, "/api/v1/trade/accounts", "", token, "", "")
		var out struct {
			Accounts   []TradeAccountOption
			Count      int
			Incomplete bool
		}
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &out) != nil || out.Incomplete != broken || out.Count != 1 || len(out.Accounts) != 1 || out.Accounts[0].ID != "paper" {
			t.Fatalf("paper discovery: %d", r.Code)
		}
	}
	if s.tradeSlot.current.Load() != nil {
		t.Error("discovery started trading engine")
	}
	if s.custodySvc != nil {
		t.Error("created custody service on empty profile")
	}
	if _, err := os.Stat(filepath.Join(s.dir, "signer-vault", "custody.sqlite")); !os.IsNotExist(err) {
		t.Error("discovery created custody database")
	}
	if b, err := os.ReadFile(s.feeds.DataPluginsPath()); err != nil || string(b) != `{"version":1,"plugins":[]}` {
		t.Error("account read rewrote provider settings")
	}
}

func TestExecutionBoundaryPolymarketApprovalNetwork(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := cs.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{Name: "Prediction", Role: custody.EVMRoleTrading})
	if err != nil {
		t.Fatal(err)
	}
	res, _, err := s.predictionExecution().ApprovePolymarketContracts(ctx, w.ID, custody.PolymarketApprovalRequest{Network: "amoy", MaxApprovalUSD: 25.123456, DryRun: true})
	if err != nil || len(res.Results) != 6 || res.Results[0].Contract != predictions.AmoyUSDC || res.Results[0].Spender != predictions.AmoyCTFExchange || res.Submitted != 0 {
		t.Errorf("invalid Amoy approval preview: %+v %v", res, err)
	}
	neg := false
	_, standard, err := s.predictionExecution().ApprovePolymarketContracts(ctx, w.ID, custody.PolymarketApprovalRequest{Network: "amoy", MaxApprovalUSD: 25.123456, IncludeNegRisk: &neg})
	if err != nil || standard.AllowanceCTF != 25.123456 || standard.AllowanceNegRisk != 0 || standard.NegRiskReady {
		t.Fatalf("scope or amount mismatch: %v %+v", err, standard)
	}
	polygon, err := s.predictionExecution().CheckPolymarketPolygonReadiness(ctx, w.ID, "polygon", false, true)
	if err != nil || polygon.Ready || polygon.AllowanceCTF != 0 {
		t.Fatal("testnet changed Polygon readiness", err)
	}

}

func TestExecutionBoundaryPolymarketStopAfterReview(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := cs.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{Name: "Prediction", Role: custody.EVMRoleTrading})
	if err != nil {
		t.Fatal(err)
	}
	_, execute, err := s.predictionExecution().PrepareDerivePolymarketL2Credentials(ctx, w.ID, "polygon")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.syncGlobalKill(ctx, true, "stop", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err = execute(ctx); !errors.Is(err, tradeexec.ErrGlobalKillSwitchActive) {
		t.Fatalf("expected stop before credential signing, got %v", err)
	}
}

func TestAccountBoundaryPolymarketRechecksIdentity(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := cs.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{Name: "Prediction", Role: custody.EVMRoleTrading})
	if err != nil {
		t.Fatal(err)
	}
	req := predictions.OrderRequest{MarketID: "poly_btc_150k", Slug: "bitcoin-above-150k", Outcome: "YES", Side: "buy", NotionalUSD: 75, LimitPrice: 0.45, ExecutionMode: "live", WalletID: w.ID, Network: "polygon"}
	_, _, submit, err := s.predictionExecution().PrepareLive(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.funds.SavePolymarketWalletConfig(walletsvc.PolymarketWalletConfig{WalletID: w.ID, SignatureType: 1, FunderAddress: "0x2222222222222222222222222222222222222222"}); err != nil {
		t.Fatal(err)
	}
	if _, err = submit(ctx); err == nil {
		t.Fatal("dispatched after funding identity changed")
	}
}

func TestAccountBoundaryConcurrentReadAndClose(t *testing.T) {
	s := fixtureStore(t)
	eligibilityFeed(t, s, true)
	eligibilityVenue(t, s, true)
	accounts := s.tradeAccounts()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			opts := accounts.List(t.Context())
			if len(opts) != 2 || opts[1].ID != "venue:hl-main" {
				t.Error("inconsistent account read")
			}
		})
	}
	wg.Wait()
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cs.SetGlobalFreeze(t.Context(), true, "test", "owner"); err != nil {
		t.Fatal(err)
	}
	if len(accounts.List(t.Context())) != 1 {
		t.Error("global signer freeze not reflected")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if len(accounts.List(t.Context())) != 1 || s.custodySvc != nil || s.tradeSlot.current.Load() != nil {
		t.Error("closed store reopened services")
	}
}

// All callers review the same account, with automation grants explicitly
// enabled. A provider's data feed by itself never confers trading rights.
func TestAccountBoundaryCallerParity(t *testing.T) {
	for _, tc := range []string{"read-only", "eligible", "disabled", "wrong-network"} {
		t.Run(tc, func(t *testing.T) {
			s := fixtureStore(t)
			ctx := t.Context()
			const origin = "http://127.0.0.1:7331"
			h, err := NewHTTPHandler(s, origin, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			token := claimFixture(t, s)
			eligibilityFeed(t, s, tc != "disabled")
			eligibilityVenue(t, s, tc != "read-only")
			enableFixtureAgent(t, s)
			if tc == "wrong-network" {

				records, e := s.readVenueFixture()
				if e == nil && len(records) == 1 {
					records[0].Network = "mainnet"
					e = s.writeVenueFixture(records)
				}

				if e != nil || len(records) != 1 {
					t.Fatalf("network fixture: %v", e)
				}
			}
			want := tc == "eligible"
			r := stage4Req(h, "GET", origin, "/api/v1/trade/accounts", "", token, "", "")
			var out struct{ Accounts []TradeAccountOption }
			if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &out) != nil || len(out.Accounts) == 0 || len(out.Accounts) > 2 || out.Accounts[0].ID != "paper" || (len(out.Accounts) == 2 && out.Accounts[1].ID == "venue:hl-main") != want {
				t.Fatalf("HTTP discovery %d %+v", r.Code, out.Accounts)
			}
			tool, ok := lookupAgentV2Tool("draft_live_trade_order")
			if !ok {
				t.Fatal("missing CLI/MCP tool")
			}
			_, err = tool.preview(ctx, s, "review-agent", json.RawMessage(`{"venue":"hyperliquid","accountId":"venue:hl-main","symbol":"BTC","side":"buy","quantity":0.01,"entryPrice":65000}`))
			if (err == nil) != want {
				t.Errorf("CLI/MCP tool review: %v", err)
			}
			req := trade.OrderRequest{Mode: trade.ModeBot, ExecutionMode: trade.ExecutionModeLive, Venue: "hyperliquid", AccountID: "venue:hl-main", Symbol: "BTC", Side: "buy", Strategy: trade.StrategyLimit, Quantity: 0.01, EntryPrice: 65000}
			eng, e := s.tasksEngine()
			if e != nil {
				t.Fatal(e)
			}
			task, e := eng.CreateTask(ctx, tasks.Task{Name: "Review", GoalDomain: tasks.GoalTrading, Status: tasks.StatusDraft, Constraints: tasks.TaskConstraints{MaxRuns: 1, MaxSpendUSD: 700}, ApprovalPolicy: tasks.ApprovalManual, ExecutionBinding: tasks.ExecutionBinding{Venue: req.Venue, AccountID: req.AccountID}})
			if e != nil {
				t.Fatal(e)
			}
			task = activateFinancialFixture(t, eng, task.ID)
			_, err = s.workflows().QueueOrder(ctx, task, "run", "node", req)
			if (err == nil) != want {
				t.Errorf("task review: %v", err)
			}
			if s.tradeSlot.published() != nil {
				t.Error("discovery or review started execution")
			}
		})
	}
}

func enableFixtureAgent(t *testing.T, s *Store) {
	t.Helper()
	records, err := s.readVenueFixture()
	if err != nil || len(records) != 1 {
		t.Fatalf("expected one fixture account: %v", err)
	}
	records[0].Policy.AllowAgents = true
	if err := s.writeVenueFixture(records); err != nil {
		t.Fatal(err)
	}
}

func approveFixtureAPIWallet(t *testing.T, s *Store, id string) {
	t.Helper()
	records, err := s.readVenueFixture()
	if err != nil {
		t.Fatal(err)
	}
	for i := range records {
		if records[i].ID != id {
			continue
		}
		fixtureVenuePermission(t, s, records[i].Venue, true)
		switch records[i].Venue {
		case "hyperliquid":
			records[i].AgentApproved = true
		case "lighter":
			records[i].LighterKeyRegistered = true
		default:
			t.Fatal("unsupported API wallet fixture")
		}
		if err := s.writeVenueFixture(records); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("missing API wallet fixture")
}

func TestPermissionsConditionalChatDraft(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	claimFixture(t, s)
	eligibilityFeed(t, s, true)
	eligibilityVenue(t, s, true)
	enableFixtureAgent(t, s)
	raw := json.RawMessage(`{"venue":"hyperliquid","accountId":"venue:hl-main","symbol":"BTC","side":"sell","strategy":"stop_market","triggerPrice":65000,"quantity":0.01,"reduceOnly":true}`)
	review, err := previewDraftLiveTradeOrder(ctx, s, "review-agent", raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(review.Title, "Task") || !strings.Contains(review.Summary, "65000") {
		t.Fatalf("expected inactive Task review, got %s %s", review.Title, review.Summary)
	}
	if _, err = executeDraftLiveTradeOrder(ctx, s, "another", json.RawMessage(review.PayloadJSON)); err == nil {
		t.Fatal("another profile consumed the proposal")
	}
	result, err := executeDraftLiveTradeOrder(ctx, s, "review-agent", json.RawMessage(review.PayloadJSON))
	if err != nil {
		t.Fatal(err)
	}
	draft := result.(map[string]any)["task"].(tasks.Task)
	if draft.Status != tasks.StatusDraft || draft.ApprovalPolicy != tasks.ApprovalManual || draft.HasLiveWalletBinding() || !strings.Contains(draft.GoalObjective, "65000") || draft.Attachments.GrantID != "" || draft.NextRunAt != 0 || s.tradeSlot.published() != nil {
		t.Fatalf("unexpected authority or lost condition: %s %s %d", draft.Status, draft.GoalObjective, draft.NextRunAt)
	}
}
