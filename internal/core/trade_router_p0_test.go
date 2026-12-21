package core

import (
	"context"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestLiveTradeRouterFailsClosedWithoutSilentPaperFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := fixtureStore(t)
	s.providerFixture = false // Production / non-fixture mode.

	// Simulate stale provider flags from an older profile.
	s.pluginsMu.Lock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		s.pluginsMu.Unlock()
		t.Fatalf("loadDataPluginsLocked: %v", err)
	}
	for i := range doc.Plugins {
		if doc.Plugins[i].Category == PluginCatExchanges {
			doc.Plugins[i].Enabled = true
			doc.Plugins[i].TradingEnabled = true
		}
	}
	if err := s.saveDataPluginsLocked(doc); err != nil {
		s.pluginsMu.Unlock()
		t.Fatalf("saveDataPluginsLocked: %v", err)
	}
	s.pluginsMu.Unlock()

	// Even an enabled profile cannot turn a feed into a wallet. No RPC is needed.
	if err := s.ConfigureTestnetExecution(ctx, TestnetExecutionConfig{
		Profile: venuecrypto.ExecutionProfileMainnetCapped,
		MainnetPolicy: venuecrypto.MainnetCappedPolicy{
			Confirmed:        true,
			MaxOrderMicroUSD: 100_000_000,
			MaxDailyMicroUSD: 250_000_000,
		},
		AgentVaultID: "0123456789abcdef0123456789abcdef",
	}); err != nil {
		t.Fatalf("ConfigureTestnetExecution: %v", err)
	}
	defer s.clearStage4Runtime()

	// 1. CEX plugin:* account must fail closed in non-fixture mode (NO silent paper simulation).
	if _, err := s.liveRouter().Execute(ctx, trade.OrderRequest{
		Venue: "kraken", Symbol: "SOL", Side: "buy", Quantity: 1, Strategy: trade.StrategyLimit, EntryPrice: 50, Mode: trade.ModeManual, ExecutionMode: trade.ExecutionModeLive, AccountID: "plugin:kraken",
	}, 50); err == nil || !strings.Contains(err.Error(), "requires an authorized API wallet") {
		t.Fatalf("expected CEX plugin:* to fail closed without paper fallback, got %v", err)
	}

	// 2. Equities live execution must fail closed in non-fixture mode (NO fake IBKR/Alpaca fill).
	for _, venue := range []string{"alpaca", "ibkr"} {
		if _, err := s.liveRouter().Execute(ctx, trade.OrderRequest{
			Venue: venue, Symbol: "AAPL", Side: "buy", Quantity: 0.2, Strategy: trade.StrategyLimit, EntryPrice: 100, Mode: trade.ModeManual, ExecutionMode: trade.ExecutionModeLive, AccountID: "plugin:" + venue,
		}, 100); err == nil || !strings.Contains(err.Error(), "requires an authorized API wallet") {
			t.Fatalf("expected live %s equities to fail closed, got %v", venue, err)
		}
	}

	// 3. Non-@wallet: Mainnet Solana spot order must fail closed (NO SPL Memo fill).
	if _, err := s.liveRouter().Execute(ctx, trade.OrderRequest{
		Venue: "solana", Symbol: "SOL", Side: "buy", Quantity: 0.1, Strategy: trade.StrategyLimit, EntryPrice: 150, Mode: trade.ModeManual, ExecutionMode: trade.ExecutionModeLive, AccountID: "plugin:solana",
	}, 150); err == nil || !strings.Contains(err.Error(), "@wallet:<id>") {
		t.Fatalf("expected non-@wallet: Mainnet Solana spot trade to fail closed, got %v", err)
	}
}

func eligibilityFeed(t *testing.T, s *Store, on bool) {
	t.Helper()
	fixtureVenuePermission(t, s, "hyperliquid", on)
}
func fixtureVenuePermission(t *testing.T, s *Store, venue string, on bool) {
	t.Helper()
	s.pluginsMu.Lock()
	defer s.pluginsMu.Unlock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		t.Fatal(err)
	}
	for i := range doc.Plugins {
		p := &doc.Plugins[i]
		if p.ID == venue {
			p.Enabled = true
			p.DataFeedEnabled = true
			p.TradingEnabled = on
			if err := s.saveDataPluginsLocked(doc); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("missing feed")
}

func eligibilityVenue(t *testing.T, s *Store, connected bool) {
	t.Helper()
	agent := ""
	if connected {
		cs, err := s.custodyBackend()
		if err != nil {
			t.Fatal(err)
		}
		key, err := cs.GenerateHyperliquidAgentKey(t.Context(), custody.HyperliquidKeyRegisterRequest{AccountID: "hl-main", MainAddress: "0x1111111111111111111111111111111111111111", Network: "testnet", MaxNotionalMicroUSD: 1000000000, MaxDailyNotionalMicroUSD: 5000000000})
		if err != nil {
			t.Fatal(err)
		}
		agent = key.AgentAddress
	}

	rec := venueAccountRecord{VenueAccountPublic: VenueAccountPublic{ID: "hl-main", Name: "Test account", Venue: "hyperliquid", Network: "testnet", AccountType: "hyperliquid_api", HasCredentials: connected, CustodyV2Managed: connected, AgentApproved: connected, MainAddress: "0x1111111111111111111111111111111111111111", AgentAddress: agent, Policy: VenueAccountPolicy{ApprovalMode: custody.ApprovalBoundedAuto, AllowTasks: true, MaxOrderUSD: 1000, MaxDailyVolumeUSD: 5000}}}
	if err := s.writeVenueFixture([]venueAccountRecord{rec}); err != nil {
		t.Fatal(err)
	}
}

func TestEligibilityListing(t *testing.T) {
	s := fixtureStore(t)
	eligibilityFeed(t, s, true)
	check := func(wantLive bool) {
		t.Helper()
		seen := map[string]bool{}
		for _, a := range s.tradeAccounts().List(t.Context()) {
			seen[a.ID] = true
			if strings.HasPrefix(a.ID, "plugin:") {
				t.Errorf("feed listed for execution: %s", a.ID)
			}
		}
		if !seen["paper"] || seen["venue:hl-main"] != wantLive {
			t.Errorf("unexpected accounts %v want live=%v", seen, wantLive)
		}
	}
	check(false)
	eligibilityVenue(t, s, false)
	check(false)
	eligibilityVenue(t, s, true)
	check(true)
	eligibilityFeed(t, s, false)
	check(false)
	eligibilityFeed(t, s, true)

	recs, err := s.readVenueFixture()
	if err == nil && len(recs) == 1 {
		recs[0].AgentAddress = "0x2222222222222222222222222222222222222222"
		err = s.writeVenueFixture(recs)
	}

	if err != nil {
		t.Fatal(err)
	}
	check(false)
	eligibilityFeed(t, s, false)
	s.pluginsMu.Lock()
	doc, err := s.loadDataPluginsLocked()
	s.pluginsMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range doc.Plugins {
		if p.ID == "hyperliquid" && p.Enabled && p.DataFeedEnabled && !p.TradingEnabled {
			return
		}
	}
	t.Fatal("feed disabled along with trading")
}

func TestEligibilityUnavailableCannotQueue(t *testing.T) {
	s := fixtureStore(t)
	eligibilityFeed(t, s, true)
	ts, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"plugin:hyperliquid", "venue:removed", "@wallet:removed"} {
		req := trade.OrderRequest{Venue: "hyperliquid", AccountID: id, ExecutionMode: "live", Strategy: trade.StrategyGrid, Side: "buy", Symbol: "BTC", Quantity: 0.001, GridLower: 95, GridUpper: 105, GridLevels: 3, EntryPrice: 100}
		if plan, e := ts.SubmitOrder(t.Context(), req); e == nil || !strings.Contains(e.Error(), "account") {
			t.Errorf("expected account denial for %s, got %s %v", id, plan.ID, e)
		}
	}
}

func TestEligibilityFrozenWallet(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := cs.CreateNativeWallet(ctx, "Trader", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cs.UpdateConnections(ctx, w.ID, custody.ReadyConnectionsForRole(custody.RoleTrading), "owner"); err != nil {
		t.Fatal(err)
	}
	if opts := s.tradeAccounts().List(ctx); len(opts) != 2 || opts[1].ID != w.Handle {
		t.Fatal("connected wallet missing before freeze")
	}
	if _, err = cs.SetFreeze(ctx, w.ID, true, "test", "owner"); err != nil {
		t.Fatal(err)
	}
	for _, a := range s.tradeAccounts().List(ctx) {
		if a.ID == w.Handle {
			t.Fatal("frozen account listed")
		}
	}
	ts, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ts.SubmitOrder(ctx, trade.OrderRequest{AccountID: w.Handle, Venue: "solana", Symbol: "SOL", Side: "buy", Strategy: trade.StrategyLimit, Quantity: 1, EntryPrice: 100, ExecutionMode: "live"}); err == nil || !strings.Contains(err.Error(), "account") {
		t.Errorf("missing frozen account rejection: %v", err)
	}
}
