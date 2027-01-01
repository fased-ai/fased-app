package trade

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestAccountBoundaryPlanLegNetwork(t *testing.T) {
	ctx := t.Context()
	var calls int
	s, err := NewService(Config{DataDir: t.TempDir(), MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
		return makeTestCandles(100, []float64{100, 100}), nil
	}, LiveExecutor: func(_ context.Context, r OrderRequest, _ float64) (LiveExecReceipt, error) {
		calls++
		if r.ExpectedNetwork != "testnet" || r.AccountID != "venue:a" {
			t.Errorf("unbound %s leg: %q on %q", r.Strategy, r.AccountID, r.ExpectedNetwork)
		}
		return LiveExecReceipt{VenueOrderID: "53", ExecutionNetwork: "testnet"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := stopTestPlan()
	if _, err = s.execLiveLeg(ctx, p, SideSell, 1, 100, true); err != nil {
		t.Fatal(err)
	}
	p.Strategy, p.Quantity, p.ClipSize, p.VenueOrderID, p.VenueOrderIDs = StrategyIceberg, 5, 1, "", nil
	p.Side, p.EntryPrice = SideBuy, 100
	if err = s.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err = s.EvaluateActive(ctx); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("got %d calls, want market and iceberg", calls)
	}
}

func TestAccountBoundaryNormalize(t *testing.T) {
	req := OrderRequest{Venue: "hyperliquid", Symbol: "BTC", AccountID: "venue:a", Side: SideBuy, Quantity: 1, Strategy: StrategyLimit, EntryPrice: 100, ExecutionMode: ExecutionModeLive, ExpectedNetwork: "testnet", ExpectedPolicy: "review"}
	norm, err := NormalizeOrderRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if norm.ExpectedNetwork != "testnet" || norm.ExpectedPolicy != "review" {
		t.Error("server review lost during normalization")
	}
	var external OrderRequest
	if err := json.Unmarshal([]byte(`{"ExpectedNetwork":"mainnet","expectedPolicy":"injected"}`), &external); err != nil || external.ExpectedNetwork != "" || external.ExpectedPolicy != "" {
		t.Error("wire input injected a grant")
	}
}

func TestAccountBoundaryPersistedNetwork(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	var bound, sent int
	cfg := Config{DataDir: dir,
		BindAccount: func(_ context.Context, req OrderRequest) (AccountScope, error) {
			bound++
			return AccountScope{Network: "testnet", PolicyID: "current-policy"}, nil
		},
		MarketReader: func(_ context.Context, venue, _, _ string, _ int) ([]marketdata.Candle, error) {
			if venue != marketdata.VenueHyperliquidTestnet {
				t.Fatalf("wrong price network %q", venue)
			}
			if bound == 0 {
				t.Fatal("price lookup before account review")
			}
			return makeTestCandles(100, []float64{100, 100}), nil
		},
		LiveExecutor: func(_ context.Context, req OrderRequest, price float64) (LiveExecReceipt, error) {
			sent++
			if req.ExpectedPolicy != "current-policy" || req.ExpectedNetwork != "testnet" {
				t.Error("lost account authorization before adapter")
			}
			return LiveExecReceipt{VenueOrderID: "test-123", FilledPrice: price, Immediate: true}, nil
		}}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	plan, err := s.SubmitOrder(ctx, OrderRequest{Venue: "hyperliquid", AccountID: "venue:a", ExecutionMode: "live", Mode: ModeManual, Symbol: "BTC", Side: SideBuy, Quantity: 0.1, Strategy: StrategyMarket})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitOrder(ctx, OrderRequest{Venue: "hyperliquid", MarketVenue: "hyperliquid", AccountID: "venue:a", ExecutionMode: "live", Mode: ModeManual, Symbol: "BTC", Side: SideBuy, Quantity: 0.1, Strategy: StrategyMarket}); err == nil {
		t.Fatal("testnet order accepted mainnet pricing")
	}
	if plan.ExecutionNetwork != "testnet" || sent != 1 {
		t.Fatalf("network=%s, sends=%d", plan.ExecutionNetwork, sent)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	saved, err := next.store.getPlan(ctx, plan.ID)
	if err != nil || saved.ExecutionNetwork != "testnet" || saved.VenueOrderID != "test-123" || sent != 1 {
		t.Fatalf("restart lost identity or resubmitted: %v", err)
	}
}
