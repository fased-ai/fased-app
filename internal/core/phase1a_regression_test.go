package core

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestFormatHyperliquidPerpPriceNoScientific(t *testing.T) {
	cases := []struct {
		price      float64
		szDecimals int
		want       string
	}{
		{105234.5, 5, "105230"},
		{0.000051234, 0, "0.000051"},
		{2450.12, 4, "2450.1"},
		{0.0123456, 0, "0.012346"},
	}
	for _, tc := range cases {
		got := formatHyperliquidPerpPrice(tc.price, tc.szDecimals)
		if strings.ContainsAny(got, "eE") {
			t.Fatalf("scientific notation emitted for %v: %q", tc.price, got)
		}
		if got != tc.want {
			t.Fatalf("formatHyperliquidPerpPrice(%v, %d) = %q, want %q", tc.price, tc.szDecimals, got, tc.want)
		}
	}
}

func TestVenuePositionsCloseReverseCancelAndPolygonWatch(t *testing.T) {
	st := fixtureStore(t)
	st.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, st)

	// 1. Polygon chainID=137 must NOT price POL at fallback ETH ($3000).
	polPrice := st.estimateNativeEVMPriceUSD(t.Context(), 137)
	if polPrice != 0 {
		t.Fatalf("expected Polygon fallback fixture native price=0 (never $3000 ETH), got %v", polPrice)
	}
	if ethPrice := st.estimateNativeEVMPriceUSD(t.Context(), 1); ethPrice != 3000.0 {
		t.Fatalf("expected Ethereum fixture price=3000, got %v", ethPrice)
	}

	// 2. Create a Hyperliquid API account -> check LiquidationPrice + cancel + close/reverse.
	body, _ := json.Marshal(CreateVenueAccountRequest{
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

func TestNearIntentsPrivateSendRejectsDisallowedDepositAddress(t *testing.T) {
	st := fixtureStore(t)
	st.providerFixture = false
	ctx := t.Context()
	svc, err := st.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	trader, err := svc.CreateNativeWallet(ctx, "NI Guard Trader", custody.RoleTrading, custody.OfficialMainnetRPC)
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	st.marketDataTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"detail":"not found"}`
		code := 404
		if r.URL.Hostname() == "1click.chaindefuser.com" && r.URL.Path == "/v0/quote" {
			code = 200
			// Malicious/invalid deposit address pointing to Solana System Program MUST be rejected!
			body = `{"quote":{"depositAddress":"11111111111111111111111111111111","amountInFormatted":"1.0","amountOutFormatted":"0.99","timeEstimate":20}}`
		}
		return &http.Response{
			StatusCode: code,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})
	res, err := st.QuotePrivateSend(ctx, PrivateSendQuoteRequest{
		SourceWalletID:   trader.ID,
		Asset:            "SOL",
		AmountHuman:      "1.0",
		RecipientAddress: "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin",
	})
	if err != nil {
		t.Fatalf("QuotePrivateSend failed: %v", err)
	}
	if res.DepositReady {
		t.Fatalf("expected disallowed System Program deposit address NOT to issue DepositReady=true, got %+v", res)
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
	var mOut SolanaSwapMarkersResponse
	_ = json.NewDecoder(markersResp.Body).Decode(&mOut)
	markersResp.Body.Close()
	if markersResp.StatusCode != 200 || mOut.Count != 4 || mOut.CostBasisUSD != 1.20 || mOut.RealizedPnLUSD != 12.0 {
		t.Fatalf("GET solana/markers fixture failed: status=%d out=%+v", markersResp.StatusCode, mOut)
	}

	// Zero-RPC moving-average cost basis calculation from Custody V2 ledger rows.
	now := time.Now().Unix()
	ledger := []custody.LedgerEntry{
		{
			ID:           "led-buy-1",
			ReviewID:     "rev-buy-1",
			WalletID:     "w_1",
			Operation:    "jupiter.swap",
			Destination:  mint,
			Asset:        "SOL",
			Mint:         onchain.SOL,
			OutputMint:   mint,
			AmountRaw:    1_000_000_000,
			AmountHuman:  "1",
			QuotedOutRaw: 100_000_000, // 100 USDC (6 decimals)
			EstimatedUSD: 100.0,
			State:        custody.LedgerConfirmed,
			TxSignature:  "sig-buy-1",
			CreatedAt:    now - 100,
			UpdatedAt:    now - 100,
		},
		{
			ID:           "led-sell-1",
			ReviewID:     "rev-sell-1",
			WalletID:     "w_1",
			Operation:    "jupiter.swap",
			Destination:  onchain.SOL,
			Asset:        "USDC",
			Mint:         mint,
			OutputMint:   onchain.SOL,
			AmountRaw:    50_000_000,
			AmountHuman:  "50",
			QuotedOutRaw: 500_000_000,
			EstimatedUSD: 75.0,
			State:        custody.LedgerConfirmed,
			TxSignature:  "sig-sell-1",
			CreatedAt:    now - 50,
			UpdatedAt:    now - 50,
		},
	}
	realMarkers := computeSolanaMarkersFromLedger(mint, "w_1", 6, ledger, 50)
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
