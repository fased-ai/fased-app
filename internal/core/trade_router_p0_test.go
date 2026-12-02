package core

import (
	"context"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/signer"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestLiveTradeRouterFailsClosedWithoutSilentPaperFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := fixtureStore(t)
	s.providerFixture = false // Production / non-fixture mode.

	// Enable exchange plugins for kraken, alpaca, ibkr so execution reaches executeLiveTradeRoute's venue branches.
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

	// Create a custody wallet so venueTradingEnabled("solana") passes.
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	if _, err := cs.CreateNativeWallet(ctx, "Test Trader", custody.RoleTrading, "https://api.devnet.solana.com"); err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}

	mainnetSigner := func(_ context.Context, req signer.Request) (signer.Response, error) {
		if req.Action == "hyperliquid-status" {
			return signer.Response{}, signer.ErrUnavailable
		}
		return signer.Response{Status: signer.Status{
			MainnetCapped:           true,
			MainnetMaxOrderMicroUSD: 100_000_000,
			Account:                 &signer.AccountRef{Network: "mainnet-beta", PublicKey: "11111111111111111111111111111111"},
		}}, nil
	}
	if err := s.ConfigureTestnetExecution(ctx, TestnetExecutionConfig{
		Profile: signer.ExecutionProfileMainnetCapped,
		MainnetPolicy: signer.MainnetCappedPolicy{
			Confirmed:        true,
			MaxOrderMicroUSD: 100_000_000,
			MaxDailyMicroUSD: 250_000_000,
		},
		AgentVaultID: "0123456789abcdef0123456789abcdef",
		SignerCall:   mainnetSigner,
	}); err != nil {
		t.Fatalf("ConfigureTestnetExecution: %v", err)
	}
	defer s.clearStage4Runtime()

	// 1. CEX plugin:* account must fail closed in non-fixture mode (NO silent paper simulation).
	if _, err := s.executeLiveTradeRoute(ctx, trade.OrderRequest{
		Venue: "kraken", Symbol: "SOL", Side: "buy", Quantity: 1, Strategy: trade.StrategyLimit, EntryPrice: 50, Mode: trade.ModeManual, AccountID: "plugin:kraken",
	}, 50); err == nil || !strings.Contains(err.Error(), "requires a connected CEX API account") {
		t.Fatalf("expected CEX plugin:* to fail closed without paper fallback, got %v", err)
	}

	// 2. Equities live execution must fail closed in non-fixture mode (NO fake IBKR/Alpaca fill).
	for _, venue := range []string{"alpaca", "ibkr"} {
		if _, err := s.executeLiveTradeRoute(ctx, trade.OrderRequest{
			Venue: venue, Symbol: "AAPL", Side: "buy", Quantity: 0.2, Strategy: trade.StrategyLimit, EntryPrice: 100, Mode: trade.ModeManual, AccountID: "plugin:" + venue,
		}, 100); err == nil || !strings.Contains(err.Error(), "not yet enabled") {
			t.Fatalf("expected live %s equities to fail closed, got %v", venue, err)
		}
	}

	// 3. Non-@wallet: Mainnet Solana spot order must fail closed (NO SPL Memo fill).
	if _, err := s.executeLiveTradeRoute(ctx, trade.OrderRequest{
		Venue: "solana", Symbol: "SOL", Side: "buy", Quantity: 0.1, Strategy: trade.StrategyLimit, EntryPrice: 150, Mode: trade.ModeManual, AccountID: "plugin:solana",
	}, 150); err == nil || !strings.Contains(err.Error(), "@wallet:<id>") {
		t.Fatalf("expected non-@wallet: Mainnet Solana spot trade to fail closed, got %v", err)
	}
}
