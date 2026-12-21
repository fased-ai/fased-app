package core

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func TestPR5E2ResolveRecorderVenueTestnet(t *testing.T) {
	check, eff := marketdata.RecorderVenue("hyperliquid", "testnet")
	if check != marketdata.VenueHyperliquid || eff != marketdata.VenueHyperliquidTestnet {
		t.Fatalf("expected (hyperliquid, hyperliquid-testnet), got (%q, %q)", check, eff)
	}
	check, eff = marketdata.RecorderVenue("hyperliquid", "mainnet")
	if check != marketdata.VenueHyperliquid || eff != marketdata.VenueHyperliquid {
		t.Fatalf("expected (hyperliquid, hyperliquid), got (%q, %q)", check, eff)
	}
	check, eff = marketdata.RecorderVenue("binance", "testnet")
	if check != "binance" || eff != "binance" {
		t.Fatalf("expected (binance, binance), got (%q, %q)", check, eff)
	}
}

func TestPR5E2VaultAddressIncludedInHLFingerprints(t *testing.T) {
	reqA := tradeexec.OrderTerms{
		Symbol:       "BTC",
		Side:         "buy",
		Quantity:     0.1,
		Price:        60000,
		OrderType:    "limit",
		VaultAddress: "0x1111111111111111111111111111111111111111",
	}
	reqB := reqA
	reqB.VaultAddress = "0x2222222222222222222222222222222222222222"
	fpA := tradeexec.HLOrderRequestFingerprint("acct-1", tradeexec.HLPrepKindOrder, 0, reqA)
	fpB := tradeexec.HLOrderRequestFingerprint("acct-1", tradeexec.HLPrepKindOrder, 0, reqB)
	if fpA == fpB {
		t.Fatalf("expected distinct order fingerprints for different subaccount vault addresses")
	}

	levA := tradeexec.HyperliquidLeverageRequest{
		Symbol:       "BTC",
		Leverage:     10,
		MarginMode:   "cross",
		VaultAddress: "0x1111111111111111111111111111111111111111",
	}
	levB := levA
	levB.VaultAddress = "0x2222222222222222222222222222222222222222"
	if tradeexec.HLLeverageRequestFingerprint("acct-1", levA, "isolated") == tradeexec.HLLeverageRequestFingerprint("acct-1", levB, "isolated") {
		t.Fatalf("expected distinct leverage fingerprints for different subaccount vault addresses")
	}
}

func TestPR5E2TradeMarketVenueContextAndTestnetRecorderHTTP(t *testing.T) {
	ctx := context.Background()
	if got := marketdata.TradeMarketVenue(ctx, marketdata.VenueHyperliquid); got != marketdata.VenueHyperliquid {
		t.Fatalf("expected fallback hyperliquid, got %q", got)
	}
	tCtx := marketdata.WithTradeMarketVenue(ctx, marketdata.VenueHyperliquidTestnet)
	if got := marketdata.TradeMarketVenue(tCtx, marketdata.VenueHyperliquid); got != marketdata.VenueHyperliquidTestnet {
		t.Fatalf("expected hyperliquid-testnet from ctx, got %q", got)
	}

	if got := marketdata.TradeMarketVenue(tCtx, marketdata.VenueLighter); got != marketdata.VenueLighter {
		t.Errorf("cross-provider override %q", got)
	}
	if got := marketdata.TradeMarketVenue(marketdata.WithTradeMarketVenue(ctx, marketdata.VenueLighter), marketdata.VenueLighterTestnet); got != marketdata.VenueLighterTestnet {
		t.Errorf("testnet overridden %q", got)
	}

	st := fixtureStore(t)
	st.providerFixture = true
	ts, token, _ := startV2HTTPTestServer(t, st)
	for _, path := range []string{
		"/api/v1/market/heatmap?venue=hyperliquid&network=testnet&symbol=BTC",
		"/api/v1/market/tpo?venue=hyperliquid&network=testnet&symbol=BTC&interval=30m",
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+path, nil)
		if err != nil {
			t.Fatalf("NewRequest %s: %v", path, err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: expected 200, got %d (%s)", path, resp.StatusCode, string(body))
		}
	}
}
