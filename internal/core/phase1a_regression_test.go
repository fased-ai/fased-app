package core

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/portfolio"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func TestFormatHyperliquidPerpPriceNoScientific(t *testing.T) {
	cases := []struct {
		price      float64
		szDecimals int
		want       string
	}{
		// Whole prices are exempt from the five significant digit limit.
		{105234, 5, "105234"},
		{105234.5, 5, "105235"},
		{0.000051234, 0, "0.000051"},
		{2450.12, 4, "2450.1"},
		{0.0123456, 0, "0.012346"},
	}
	for _, tc := range cases {
		got := tradeexec.FormatHyperliquidPrice(tc.price, tc.szDecimals, false)
		if strings.ContainsAny(got, "eE") {
			t.Fatalf("scientific notation emitted for %v: %q", tc.price, got)
		}
		if got != tc.want {
			t.Fatalf("tradeexec.FormatHyperliquidPerpPrice(%v, %d) = %q, want %q", tc.price, tc.szDecimals, got, tc.want)
		}
	}
}

func TestVenuePositionsCloseReverseCancelAndPolygonWatch(t *testing.T) {
	st := fixtureStore(t)
	st.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, st)

	// 1. Polygon chainID=137 must NOT price POL at fallback ETH ($3000).
	polPrice := st.funds.EstimateNativeEVMPriceUSD(t.Context(), 137)
	if polPrice != 0 {
		t.Fatalf("expected Polygon fallback fixture native price=0 (never $3000 ETH), got %v", polPrice)
	}
	if ethPrice := st.funds.EstimateNativeEVMPriceUSD(t.Context(), 1); ethPrice != 3000.0 {
		t.Fatalf("expected Ethereum fixture price=3000, got %v", ethPrice)
	}

	// 2. Create a Hyperliquid API account -> check LiquidationPrice + cancel + close/reverse.
	body, _ := json.Marshal(tradeexec.CreateVenueAccountRequest{
		Name:        "HL Chart Desk",
		AccountType: "hyperliquid_api",
		Venue:       "hyperliquid",
		Network:     "mainnet",
		MainAddress: "0x1111111111111111111111111111111111111111",
		Policy: VenueAccountPolicy{
			ApprovalMode:      "semi_auto",
			MaxOrderUSD:       5000,
			MaxDailyVolumeUSD: 25000,
			MaxDailyLossUSD:   2000,
			MaxLeverage:       10,
		},
	})
	cResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, string(body), "application/json")
	var created struct {
		Account VenueAccountPublic `json:"account"`
	}
	_ = json.NewDecoder(cResp.Body).Decode(&created)
	cResp.Body.Close()
	if created.Account.ID == "" {
		t.Fatalf("create venue failed")
	}

	if created.Account.CheckLiveEnabled() == nil {
		t.Fatal("new wallet unexpectedly active")
	}
	if _, err := st.accounts.SetLive(created.Account, true, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	posResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/venues/"+created.Account.ID+"/positions", "", token, "", "", "application/json")
	var posOut struct {
		Positions []struct {
			LiquidationPrice float64 `json:"liquidationPrice"`
		} `json:"positions"`
	}
	_ = json.NewDecoder(posResp.Body).Decode(&posOut)
	posResp.Body.Close()
	if len(posOut.Positions) != 1 || posOut.Positions[0].LiquidationPrice <= 0 {
		t.Fatalf("expected LiquidationPrice on venue position, got %+v", posOut.Positions)
	}

	cancelResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+created.Account.ID+"/orders/987654/cancel", ts.URL, token, csrf, `{"symbol":"BTC"}`, "application/json")
	cancelResp.Body.Close()
	if cancelResp.StatusCode != 200 {
		t.Fatalf("HL direct order cancel expected 200, got %d", cancelResp.StatusCode)
	}

	closeResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+created.Account.ID+"/positions/close", ts.URL, token, csrf, `{"symbol":"BTC"}`, "application/json")
	closeResp.Body.Close()
	if closeResp.StatusCode != 200 {
		t.Fatalf("HL position close expected 200, got %d", closeResp.StatusCode)
	}

	revResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+created.Account.ID+"/positions/reverse", ts.URL, token, csrf, `{"symbol":"BTC"}`, "application/json")
	revResp.Body.Close()
	if revResp.StatusCode != 200 {
		t.Fatalf("HL position reverse expected 200, got %d", revResp.StatusCode)
	}
}

func TestSolanaMarketsPoolsMarkersAndNoWildcardFootprintStorm(t *testing.T) {
	st := fixtureStore(t)
	st.providerFixture = true
	ts, token, _ := startV2HTTPTestServer(t, st)

	mint := "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
	poolsResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/solana/pools?mint="+mint, "", token, "", "", "application/json")
	var poolsOut struct {
		Count int                         `json:"count"`
		Pools []marketdata.SolanaPoolInfo `json:"pools"`
	}
	_ = json.NewDecoder(poolsResp.Body).Decode(&poolsOut)
	poolsResp.Body.Close()
	if poolsResp.StatusCode != 200 || poolsOut.Count != 2 {
		t.Fatalf("GET solana/pools failed: status=%d out=%+v", poolsResp.StatusCode, poolsOut)
	}

	markersResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/solana/markers?walletId=w1&mint="+mint, "", token, "", "", "application/json")
	var mOut portfolio.SolanaSwapMarkersResponse
	_ = json.NewDecoder(markersResp.Body).Decode(&mOut)
	markersResp.Body.Close()
	if markersResp.StatusCode != 200 || mOut.Count != 4 || mOut.CostBasisUSD != 1.20 || mOut.RealizedPnLUSD != 12.0 {
		t.Fatalf("GET solana/markers fixture failed: status=%d out=%+v", markersResp.StatusCode, mOut)
	}

	// Zero-RPC moving-average cost basis uses confirmed changes in both assets.
	now := time.Now().Unix()
	cached := []custody.OnchainTxRecord{
		{Signature: "sig-buy-1", Status: "confirmed", Cluster: "devnet", Direction: "swap", BlockTime: now - 100, TokenDeltas: []custody.OnchainTokenDelta{{Mint: "AbC", DeltaHuman: "100"}, {Mint: onchain.USDC, DeltaHuman: "-100"}}},
		{Signature: "sig-sell-1", Status: "confirmed", Cluster: "devnet", Direction: "swap", BlockTime: now - 50, TokenDeltas: []custody.OnchainTokenDelta{{Mint: "AbC", DeltaHuman: "-50"}, {Mint: onchain.USDC, DeltaHuman: "75"}}},
	}
	realMarkers := computeConfirmedSolanaMarkers("AbC", "w_1", 6, nil, cached, 50)
	if realMarkers.Count != 2 || realMarkers.CostBasisUSD != 1.0 || realMarkers.NetPosition != 50 || realMarkers.RealizedPnLUSD != 25.0 {
		t.Fatalf("unexpected zero-RPC swap markers calculation: %+v", realMarkers)
	}

	// Wildcard Bus Storm regression: md service with tasks + automation subscriptions must report HasSubscribers(footprint) == false.
	stReal := fixtureStore(t)
	mdSvc, err := stReal.marketDataService()
	if err != nil {
		t.Fatalf("marketDataService: %v", err)
	}
	_, cancelAuto := mdSvc.SubscribeMulti([]marketdata.Filter{{Type: "candle"}, {Type: "drawing"}})
	defer cancelAuto()
	_, cancelTasks := mdSvc.SubscribeMulti([]marketdata.Filter{{Type: "candle"}, {Type: "trade"}, {Type: "drawing"}})
	defer cancelTasks()
	if mdSvc.BusHasSubscribers(marketdata.Event{Type: "footprint", Venue: marketdata.VenueHyperliquid, Symbol: "BTC", Interval: "1m"}) {
		t.Fatal("expected HasSubscribers(footprint) == false when only candle/trade/drawing listeners exist")
	}
}
