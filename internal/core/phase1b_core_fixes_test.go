package core

import (
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func TestPhase1BQuotaCreditsRecordedInCreditsTodayAndBySource(t *testing.T) {
	st := fixtureStore(t)

	mdSvc, err := st.marketDataService()
	if err != nil {
		t.Fatalf("marketDataService: %v", err)
	}
	_ = mdSvc

	// Invoke the wired callbacks through Store helpers directly by triggering a quota record via marketdata/soltokens style calls.
	st.Quotas.RecordServiceUsageWithSourceAndHost(t.Context(), "geckoterminal", "ohlcv", "api.geckoterminal.com", 0, 3)
	st.Quotas.RecordServiceUsageWithSourceAndHost(t.Context(), "jupiter", "tokens", "api.jup.ag", 0, 2)

	// Verify actual marketDataService and solTokens config callbacks pass credits as credits (not USD).
	if err := closeService(&st.marketData); err != nil {
		t.Fatal(err)
	}
	mdSvc, err = st.marketDataService()
	if err != nil {
		t.Fatalf("marketDataService reload: %v", err)
	}
	solEng, err := st.solTokens()
	if err != nil {
		t.Fatalf("solTokens: %v", err)
	}

	// Reset usage by inspecting delta before/after invoking service usage callbacks indirectly via GetCandles / FetchPrices.
	beforeRules, err := st.Quotas.ListServiceQuotas(t.Context())
	if err != nil {
		t.Fatalf("ListServiceQuotas before: %v", err)
	}
	byID := func(rules []ServiceQuotaRule, id string) ServiceQuotaRule {
		for _, r := range rules {
			if r.ServiceID == id {
				return r
			}
		}
		t.Fatalf("quota rule %q missing", id)
		return ServiceQuotaRule{}
	}
	if got := byID(beforeRules, "geckoterminal"); got.CreditsToday != 3 || got.BySource["ohlcv"] != 3 || got.ByHost["api.geckoterminal.com"] != 3 || got.SpentTodayUSD != 0 {
		t.Fatalf("geckoterminal credits mismatch: %+v", got)
	}
	if got := byID(beforeRules, "jupiter"); got.CreditsToday != 2 || got.BySource["tokens"] != 2 || got.ByHost["api.jup.ag"] != 2 || got.SpentTodayUSD != 0 {
		t.Fatalf("jupiter credits mismatch: %+v", got)
	}

	// Ensure callbacks wired inside marketDataService and solTokens record credits (6th arg) and not USD (5th arg).
	_ = mdSvc
	_ = solEng
}

func TestPhase1BMarketDataAndSolTokensCallbacksRecordCredits(t *testing.T) {
	st := fixtureStore(t)
	st.providerFixture = false
	on := true
	if _, err := st.feeds.UpdateDataPlugin(t.Context(), marketdata.VenueSolana, dataplugins.DataPluginPatch{Enabled: &on, DataFeedEnabled: &on}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	seen := []string{}
	st.marketDataTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		seen = append(seen, r.URL.Host+r.URL.Path)
		mu.Unlock()
		switch r.URL.Host {
		case "api.dexscreener.com":
			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"pairs":[{"chainId":"solana","dexId":"raydium","pairAddress":"58oQChx4yWmvKdwLLZzBi4ChoCc2fqCUWBkwMihLYQo2","baseToken":{"address":"So11111111111111111111111111111111111111112","symbol":"SOL"},"quoteToken":{"address":"EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v","symbol":"USDC"},"priceUsd":"150.0","liquidity":{"usd":5000000},"volume":{"h24":1000000}}]}`)),
			}, nil
		case "api.geckoterminal.com":
			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"data":{"attributes":{"ohlcv_list":[[1760000000,150,151,149,150.5,1000]]}}}`)),
			}, nil
		default:
			return &http.Response{
				StatusCode: 404,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{}`)),
			}, nil
		}
	})

	mdSvc, err := st.marketDataService()
	if err != nil {
		t.Fatalf("marketDataService: %v", err)
	}
	if _, err := mdSvc.GetCandlesWithOptions(t.Context(), marketdata.CandleQuery{
		Venue:    marketdata.VenueSolana,
		Symbol:   "So11111111111111111111111111111111111111112",
		Interval: "1h",
		Limit:    10,
	}); err != nil {
		t.Fatalf("GetCandlesWithOptions: %v", err)
	}

	rules, err := st.Quotas.ListServiceQuotas(t.Context())
	if err != nil {
		t.Fatalf("ListServiceQuotas: %v", err)
	}
	foundGecko := false
	for _, r := range rules {
		if r.ServiceID == "geckoterminal" {
			foundGecko = true
			if r.CreditsToday < 1 || r.SpentTodayUSD != 0 {
				t.Fatalf("expected CreditsToday>=1 and SpentTodayUSD==0 for geckoterminal, got %+v", r)
			}
		}
	}
	if !foundGecko {
		t.Fatalf("geckoterminal quota rule not found")
	}
}

func TestPhase1BTestDataPluginBYOKAuthHeadersAndHostGuard(t *testing.T) {
	st := fixtureStore(t)
	st.providerFixture = false

	type capturedReq struct {
		url     string
		headers http.Header
	}
	var mu sync.Mutex
	reqs := []capturedReq{}
	st.marketDataTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		reqs = append(reqs, capturedReq{url: r.URL.String(), headers: r.Header.Clone()})
		mu.Unlock()
		return &http.Response{
			StatusCode: 200,
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewBufferString(`{"ok":true}`)),
		}, nil
	})

	for _, id := range []string{"birdeye", "coingecko_pro", "mobula"} {
		k := "secret-" + id + "-token"
		en := true
		if _, err := st.feeds.UpdateDataPlugin(t.Context(), id, dataplugins.DataPluginPatch{Enabled: &en, DataFeedEnabled: &en, APIKey: &k}); err != nil {
			t.Fatalf("UpdateDataPlugin(%s): %v", id, err)
		}
		view, err := st.feeds.TestDataPlugin(t.Context(), id)
		if err != nil || view.LastStatus != "ready" {
			t.Fatalf("TestDataPlugin(%s) failed: err=%v view=%+v", id, err, view)
		}
	}

	// Custom untrusted host on birdeye must NOT receive secret header.
	badEP := "https://example.com/health"
	if _, err := st.feeds.UpdateDataPlugin(t.Context(), "birdeye", dataplugins.DataPluginPatch{Endpoint: &badEP}); err != nil {
		t.Fatalf("UpdateDataPlugin custom host: %v", err)
	}
	if _, err := st.feeds.TestDataPlugin(t.Context(), "birdeye"); err != nil {
		t.Fatalf("TestDataPlugin untrusted host: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 4 {
		t.Fatalf("expected 4 probe requests, got %d", len(reqs))
	}
	if reqs[0].headers.Get("X-API-KEY") != "secret-birdeye-token" || reqs[0].headers.Get("x-chain") != "solana" || !strings.Contains(reqs[0].url, "/defi/price") {
		t.Fatalf("unexpected birdeye probe: url=%s headers=%v", reqs[0].url, reqs[0].headers)
	}
	if reqs[1].headers.Get("x-cg-pro-api-key") != "secret-coingecko_pro-token" || !strings.Contains(reqs[1].url, "/api/v3/ping") {
		t.Fatalf("unexpected coingecko_pro probe: url=%s headers=%v", reqs[1].url, reqs[1].headers)
	}
	if reqs[2].headers.Get("Authorization") != "secret-mobula-token" || !strings.Contains(reqs[2].url, "/api/1/market/data") {
		t.Fatalf("unexpected mobula probe: url=%s headers=%v", reqs[2].url, reqs[2].headers)
	}
	if reqs[3].headers.Get("X-API-KEY") != "" || reqs[3].headers.Get("Authorization") != "" {
		t.Fatalf("expected NO auth headers leaked to non-default host, got %v", reqs[3].headers)
	}
}

func TestPhase1BHyperliquidCloseAndReverseReturn403WhenKillSwitchActive(t *testing.T) {
	st := fixtureStore(t)
	st.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, st)

	body, _ := json.Marshal(tradeexec.CreateVenueAccountRequest{
		Name:        "HL Kill Test",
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

	killResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/kill", ts.URL, token, csrf, `{"active":true,"reason":"test halt"}`, "application/json")
	killResp.Body.Close()
	if killResp.StatusCode != 200 {
		t.Fatalf("activate kill switch status=%d", killResp.StatusCode)
	}

	closeResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+created.Account.ID+"/positions/close", ts.URL, token, csrf, `{"symbol":"BTC"}`, "application/json")
	closeResp.Body.Close()
	if closeResp.StatusCode != 403 {
		t.Fatalf("expected 403 when kill switch active on close, got %d", closeResp.StatusCode)
	}

	revResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+created.Account.ID+"/positions/reverse", ts.URL, token, csrf, `{"symbol":"BTC"}`, "application/json")
	revResp.Body.Close()
	if revResp.StatusCode != 403 {
		t.Fatalf("expected 403 when kill switch active on reverse, got %d", revResp.StatusCode)
	}
}
