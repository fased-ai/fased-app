package core

import (
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPR6CCoreFeedsStartInstitutionalRoutesAndBatchIcons(t *testing.T) {
	t.Parallel()
	store := fixtureStore(t)
	store.providerFixture = true
	store.enforceDataPlugins = true

	ts, token, csrf := startV2HTTPTestServer(t, store)

	// Before core-feeds/start, hyperliquid / binance / solana are disabled by default.
	if store.feeds.EnabledMarketPluginIDs().Enabled("hyperliquid") || store.feeds.EnabledMarketPluginIDs().Enabled("binance") || store.feeds.EnabledMarketPluginIDs().Enabled("solana") {
		t.Fatalf("expected venues disabled by default when enforceDataPlugins=true")
	}

	// POST /api/v1/market/core-feeds/start atomically activates the 5 canonical core data feeds
	// without enabling live TradingEnabled.
	resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/market/core-feeds/start", ts.URL, token, csrf, "", "application/json")
	if resp.StatusCode != 200 {
		t.Fatalf("POST /api/v1/market/core-feeds/start status=%d", resp.StatusCode)
	}
	var startDoc struct {
		Enabled []string `json:"enabled"`
		Count   int      `json:"count"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&startDoc); err != nil {
		t.Fatalf("decode core-feeds/start: %v", err)
	}
	resp.Body.Close()
	_, defaults := marketdata.FeedDefaults("trading")
	if startDoc.Count != len(defaults) {
		t.Fatalf("expected %d core+indicator feeds enabled, got %d (%v)", len(defaults), startDoc.Count, startDoc.Enabled)
	}
	for _, v := range []string{"hyperliquid", "lighter", "solana", "binance", "okx", "coinbase", "bybit", "kraken", "deribit", "yahoo", "fred"} {
		if !store.feeds.EnabledMarketPluginIDs().Enabled(v) {
			t.Fatalf("expected core venue %q enabled after core-feeds/start", v)
		}
	}
	pluginsResp, err := store.feeds.ListDataPlugins()
	if err != nil {
		t.Fatalf("ListDataPlugins: %v", err)
	}
	seenNew := map[string]bool{}
	for _, p := range pluginsResp.Plugins {
		if p.ID == "hyperliquid" && p.TradingEnabled {
			t.Fatalf("core-feeds/start must NOT flip TradingEnabled on hyperliquid")
		}
		switch p.ID {
		case "geckoterminal_dex", "cftc_cot", "us_treasury", "defillama", "etf_flows", "btc_onchain":
			seenNew[p.ID] = true
		}
	}
	if len(seenNew) != 6 {
		t.Fatalf("expected all 6 new institutional/on-chain built-in plugins in catalog, got %v", seenNew)
	}

	// GET /api/v1/solana/token-icons returns batch data URIs.
	iconResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/solana/token-icons?mints=invalid,"+strings.Repeat("So11111111111111111111111111111111111111112,", 36)+"EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", "", token, "", "", "application/json")
	if iconResp.StatusCode != 200 {
		t.Fatalf("GET /api/v1/solana/token-icons status=%d", iconResp.StatusCode)
	}
	var iconDoc struct {
		Icons map[string]string `json:"icons"`
	}
	if err := json.NewDecoder(iconResp.Body).Decode(&iconDoc); err != nil {
		t.Fatalf("decode token-icons: %v", err)
	}
	iconResp.Body.Close()
	if len(iconDoc.Icons) != 2 {
		t.Fatalf("expected 2 batch solana icons, got %d", len(iconDoc.Icons))
	}

	// Verify all 4 new institutional intel routes return 200 OK.
	for _, path := range []string{
		"/api/v1/market/intel/cot",
		"/api/v1/market/intel/treasury-yields?days=30",
		"/api/v1/market/intel/etf-flows",
		"/api/v1/market/intel/btc-onchain",
	} {
		r := doV2JSONRequest(t, http.MethodGet, ts.URL+path, "", token, "", "", "application/json")
		if r.StatusCode != 200 {
			t.Fatalf("GET %s status=%d", path, r.StatusCode)
		}
		r.Body.Close()
	}

	// Verify /api/v1/market/dex/pools fails with 412 when geckoterminal_dex is disabled, and 200 once enabled.
	dexDisabled := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/dex/pools?chain=base", "", token, "", "", "application/json")
	if dexDisabled.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 on disabled geckoterminal_dex, got %d", dexDisabled.StatusCode)
	}
	dexDisabled.Body.Close()

	en := true
	if _, err := store.feeds.UpdateDataPlugin(t.Context(), "geckoterminal_dex", dataplugins.DataPluginPatch{Enabled: &en, DataFeedEnabled: &en}); err != nil {
		t.Fatalf("enable geckoterminal_dex: %v", err)
	}
	dexEnabled := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/dex/pools?chain=base", "", token, "", "", "application/json")
	if dexEnabled.StatusCode != 200 {
		t.Fatalf("expected 200 on enabled geckoterminal_dex, got %d", dexEnabled.StatusCode)
	}
	dexEnabled.Body.Close()

	// Verify allmids:binance parses cleanly in stream topic parser.
	parsed, err := parseStreamTopic("allmids:binance")
	if err != nil || parsed.kind != "allmids" || parsed.market.Venue != "binance" {
		t.Fatalf("parseStreamTopic(allmids:binance) = (%+v, %v)", parsed, err)
	}
}

func TestMarketRecorderStopsOnProviderDisable(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	s.enforceDataPlugins = true
	if _, err := s.feeds.EnableCoreMarketFeeds(); err != nil {
		t.Fatal(err)
	}
	md, err := s.marketDataService()
	if err != nil {
		t.Fatal(err)
	}
	cfg := marketdata.DefaultRecorderConfig()
	cfg.Enabled = true
	cfg.Symbols = []marketdata.RecorderTarget{{Venue: marketdata.VenueHyperliquidTestnet, Symbol: "BTC"}}
	if st, err := md.UpdateRecorderConfig(t.Context(), cfg); err != nil || !st.Running {
		t.Fatalf("start %+v %v", st, err)
	}
	off := false
	if _, err := s.feeds.UpdateDataPlugin(t.Context(), marketdata.VenueHyperliquid, dataplugins.DataPluginPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	st, err := md.RecorderStatus(t.Context())
	if err != nil || st.Running || !st.Enabled || st.LastError == "" {
		t.Fatalf("revocation: running=%t enabled=%t error=%q %v", st.Running, st.Enabled, st.LastError, err)
	}
}
