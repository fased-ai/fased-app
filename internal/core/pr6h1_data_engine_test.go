package core

import (
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPR6H1FeedBootstrapScopesUserDisabledAndStorageEndpoints(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	st.enforceDataPlugins = true
	ts, token, csrf := startV2HTTPTestServer(t, st)

	// 1. News bootstrap activates CoreNewsFeedPluginIDs (incl. okx, coinbase, rugcheck) without pro-only feeds.
	resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/market/feeds/bootstrap", ts.URL, token, csrf, `{"scope":"news"}`, "application/json")
	if resp.StatusCode != 200 {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST feeds/bootstrap(news) = %d: %s", resp.StatusCode, raw)
	}
	var newsBoot marketdata.BootstrapFeedsResult
	if err := json.NewDecoder(resp.Body).Decode(&newsBoot); err != nil {
		t.Fatalf("decode news bootstrap: %v", err)
	}
	_ = resp.Body.Close()
	if newsBoot.Scope != "news" || !st.feeds.EnabledMarketPluginIDs().Enabled("okx") || !st.feeds.EnabledMarketPluginIDs().Enabled("coinbase") || !st.feeds.EnabledMarketPluginIDs().Enabled("hyperliquid") {
		t.Fatalf("news bootstrap did not enable core feeds: %+v", newsBoot)
	}
	if st.feeds.EnabledMarketPluginIDs().Enabled("deribit") || st.feeds.EnabledMarketPluginIDs().Enabled("bybit") {
		t.Fatalf("news bootstrap should leave pro-only indicator feeds off until trading bootstrap")
	}

	// 2. Owner manually disables binance -> sets userDisabled=true.
	off := false
	if _, err := st.feeds.UpdateDataPlugin(t.Context(), "binance", dataplugins.DataPluginPatch{Enabled: &off}); err != nil {
		t.Fatalf("disable binance: %v", err)
	}

	// 3. Trading bootstrap adds pro indicator feeds (bybit, kraken, deribit, fred) while RESPECTING binance opt-out!
	resp2 := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/market/feeds/bootstrap", ts.URL, token, csrf, `{"scope":"trading"}`, "application/json")
	if resp2.StatusCode != 200 {
		raw, _ := io.ReadAll(resp2.Body)
		t.Fatalf("POST feeds/bootstrap(trading) = %d: %s", resp2.StatusCode, raw)
	}
	var tradeBoot marketdata.BootstrapFeedsResult
	if err := json.NewDecoder(resp2.Body).Decode(&tradeBoot); err != nil {
		t.Fatalf("decode trading bootstrap: %v", err)
	}
	_ = resp2.Body.Close()
	if !st.feeds.EnabledMarketPluginIDs().Enabled("deribit") || !st.feeds.EnabledMarketPluginIDs().Enabled("bybit") || !st.feeds.EnabledMarketPluginIDs().Enabled("kraken") || !st.feeds.EnabledMarketPluginIDs().Enabled("fred") {
		t.Fatalf("trading bootstrap did not enable pro indicator feeds: %+v", tradeBoot)
	}
	if st.feeds.EnabledMarketPluginIDs().Enabled("binance") {
		t.Fatalf("trading bootstrap must respect manual userDisabled on binance")
	}
	foundSkipped := false
	for _, id := range tradeBoot.SkippedUserDisabled {
		if id == "binance" {
			foundSkipped = true
		}
	}
	if !foundSkipped {
		t.Fatalf("expected binance in skippedUserDisabled, got %+v", tradeBoot.SkippedUserDisabled)
	}

	// 4. forceReset=true restores manually disabled defaults cleanly.
	resp3 := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/market/feeds/bootstrap", ts.URL, token, csrf, `{"scope":"trading","forceReset":true}`, "application/json")
	if resp3.StatusCode != 200 {
		t.Fatalf("POST feeds/bootstrap(forceReset) = %d", resp3.StatusCode)
	}
	_ = resp3.Body.Close()
	if !st.feeds.EnabledMarketPluginIDs().Enabled("binance") {
		t.Fatalf("expected binance re-enabled after forceReset=true")
	}

	// 4b. Stopping ALL UI toggle feeds ("Stop Feeds" flow, leaving rugcheck & kraken untouched) followed by core-feeds/start must recover.
	_, defaults := marketdata.FeedDefaults("trading")
	for id := range defaults {
		if id == "rugcheck" || id == "kraken" {
			continue
		}
		if _, err := st.feeds.UpdateDataPlugin(t.Context(), id, dataplugins.DataPluginPatch{Enabled: &off}); err != nil {
			t.Fatalf("disable %s: %v", id, err)
		}
	}
	// Also simulate kraken never having been enabled before Stop Feeds.
	if _, err := st.feeds.UpdateDataPlugin(t.Context(), "kraken", dataplugins.DataPluginPatch{Enabled: &off}); err != nil {
		t.Fatalf("disable kraken: %v", err)
	}
	// Clear kraken UserDisabled directly to mirror a feed that was never enabled prior to Stop Feeds.
	var doc dataplugins.Document
	raw, readErr := ReadPrivateFile(st.feeds.DataPluginsPath())
	if readErr != nil {
		t.Fatal(readErr)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for i := range doc.Plugins {
		if doc.Plugins[i].ID == "kraken" {
			doc.Plugins[i].UserDisabled = false
		}
	}
	if err := WritePrivateJSON(st.feeds.DataPluginsPath(), doc); err != nil {
		t.Fatal(err)
	}
	st.feeds.Invalidate()
	if st.feeds.EnabledMarketPluginIDs().Enabled("hyperliquid") {
		t.Fatalf("expected all feeds stopped")
	}
	respRecover := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/market/core-feeds/start", ts.URL, token, csrf, "", "application/json")
	if respRecover.StatusCode != 200 {
		t.Fatalf("POST core-feeds/start recovery = %d", respRecover.StatusCode)
	}
	_ = respRecover.Body.Close()
	if !st.feeds.EnabledMarketPluginIDs().Enabled("hyperliquid") || !st.feeds.EnabledMarketPluginIDs().Enabled("okx") {
		t.Fatalf("expected core-feeds/start after Stop All Feeds to recover feeds cleanly")
	}

	// 5. Ingest into hyperliquid, check storage inventory, scan/repair gaps, export CSV & ZIP, check telemetry & sync status.
	ing := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/market/ingest", ts.URL, token, csrf,
		`{"venue":"hyperliquid","symbol":"BTC","interval":"1h","format":"csv","mergeMode":"fill_missing","csv":"timestamp,open,high,low,close,volume\n1760000400,60000,60100,59900,60050,10\n1760011200,60200,60300,60100,60250,12\n"}`,
		"application/json")
	if ing.StatusCode != 200 {
		raw, _ := io.ReadAll(ing.Body)
		t.Fatalf("POST ingest = %d: %s", ing.StatusCode, raw)
	}
	_ = ing.Body.Close()

	invResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/storage/inventory?venue=hyperliquid", ts.URL, token, "", "", "")
	if invResp.StatusCode != 200 {
		t.Fatalf("GET storage/inventory = %d", invResp.StatusCode)
	}
	invRaw, _ := io.ReadAll(invResp.Body)
	_ = invResp.Body.Close()
	if !strings.Contains(string(invRaw), `"hyperliquid"`) || !strings.Contains(string(invRaw), `"BTC"`) {
		t.Fatalf("unexpected inventory payload: %s", invRaw)
	}

	scanResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/market/storage/scan-gaps", ts.URL, token, csrf, `{"venue":"hyperliquid"}`, "application/json")
	if scanResp.StatusCode != 200 {
		t.Fatalf("POST storage/scan-gaps = %d", scanResp.StatusCode)
	}
	scanRaw, _ := io.ReadAll(scanResp.Body)
	_ = scanResp.Body.Close()
	if !strings.Contains(string(scanRaw), `"interior"`) {
		t.Fatalf("expected interior gap detected in scan-gaps: %s", scanRaw)
	}

	expResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/storage/export?venue=hyperliquid&symbol=BTC&interval=1h&format=csv", ts.URL, token, "", "", "")
	if expResp.StatusCode != 200 || !strings.HasPrefix(expResp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("GET storage/export(csv) status=%d ct=%q", expResp.StatusCode, expResp.Header.Get("Content-Type"))
	}
	expRaw, _ := io.ReadAll(expResp.Body)
	_ = expResp.Body.Close()
	if !strings.Contains(string(expRaw), "1760000400,60000") {
		t.Fatalf("unexpected csv export: %s", expRaw)
	}

	telResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/telemetry", ts.URL, token, "", "", "")
	if telResp.StatusCode != 200 {
		t.Fatalf("GET telemetry = %d", telResp.StatusCode)
	}
	_ = telResp.Body.Close()

	syncResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/sync/status", ts.URL, token, "", "", "")
	if syncResp.StatusCode != 200 {
		t.Fatalf("GET sync/status = %d", syncResp.StatusCode)
	}
	_ = syncResp.Body.Close()
}

func TestE2MarketAdmissionAndExport(t *testing.T) {
	st := fixtureStore(t)
	st.enforceDataPlugins = true
	ts, token, csrf := startV2HTTPTestServer(t, st)
	for _, raw := range []string{`{"scope":"trading"}{}`, `{"forceReset":true,"scope":1}`, `{"unknown":true}`, `{"scope":"trading"}` + strings.Repeat(" ", 8192)} {
		r := doV2JSONRequest(t, "POST", ts.URL+"/api/v1/market/feeds/bootstrap", ts.URL, token, csrf, raw, "application/json")
		r.Body.Close()
		if r.StatusCode != 400 || st.feeds.EnabledMarketPluginIDs().Enabled("hyperliquid") {
			t.Errorf("invalid bootstrap (%d bytes) got %d or changed feeds", len(raw), r.StatusCode)
		}
	}
	reader, _, err := st.Tokens.CreateMCPTokenWithScopes(t.Context(), "market read", 0, []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"storage/repair-gaps", "sync/trigger", "feeds/bootstrap", "ingest", "backfill"} {
		r := doV2JSONRequest(t, "POST", ts.URL+"/api/v1/market/"+path, ts.URL, reader, csrf, "{}", "application/json")
		r.Body.Close()
		if r.StatusCode != 401 && r.StatusCode != 403 {
			t.Errorf("scoped POST %s = %d", path, r.StatusCode)
		}
	}
	for _, path := range []string{"custom-feeds/custom::MISSING::1h", "custom-feeds?venue=custom&symbol=MISSING&interval=1h", "drawings/missing", "watchlists/missing"} {
		r := doV2JSONRequest(t, "DELETE", ts.URL+"/api/v1/market/"+path, ts.URL, token, csrf, "", "")
		r.Body.Close()
		if r.StatusCode != 404 {
			t.Errorf("missing %s = %d", path, r.StatusCode)
		}
	}
	base := ts.URL + "/api/v1/market/storage/export?"
	for _, query := range []string{"venue=bad", "venue=hyperliquid&symbol=BTC&interval=bad", "venue=custom&interval=bad", "venue=custom&symbol=..&format=json", "venue=custom&to=0", "venue=custom&from=-1", "venue=custom&to=bad", "venue=custom&to=5&to=6", "venue=custom&from=6&to=5", "venue=custom&format=csv", "venue=custom&format=bad"} {
		r := doV2JSONRequest(t, "GET", base+query, "", token, "", "", "")
		r.Body.Close()
		if r.StatusCode != 400 || r.Header.Get("Content-Disposition") != "" {
			t.Errorf("invalid export %s returned %d or attachment", query, r.StatusCode)
		}
	}
	for query, ext := range map[string]string{"venue=custom": "zip", "venue=custom&symbol=BTC": "csv", "venue=custom&symbol=BTC&format=json&from=1&to=2": "json"} {
		r := doV2JSONRequest(t, "GET", base+query, "", token, "", "", "")
		data, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil || r.StatusCode != 200 || len(data) == 0 || !strings.HasSuffix(r.Header.Get("Content-Disposition"), "."+ext+"\"") || r.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("valid export %s: %d %v", query, r.StatusCode, err)
		}
	}
}
