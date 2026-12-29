package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fased-ai/fased-app/internal/dataplugins"
)

func TestDataPluginsHTTPAndZeroByDefaultGating(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	s.enforceDataPlugins = true // Strict 0-by-default enforcement even with fixture market data.

	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. Unauthenticated access rejected.
	unauth := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/data-plugins", "", "", "", "", "application/json")
	unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated /api/v1/data-plugins, got %d", unauth.StatusCode)
	}

	// 2. Fresh state starts with 0 enabled plugins.
	listResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/data-plugins", "", token, "", "", "application/json")
	if listResp.StatusCode != http.StatusOK {
		listResp.Body.Close()
		t.Fatalf("GET /api/v1/data-plugins expected 200, got %d", listResp.StatusCode)
	}
	var listed dataplugins.DataPluginsResponse
	if err := json.NewDecoder(listResp.Body).Decode(&listed); err != nil {
		listResp.Body.Close()
		t.Fatalf("decode /api/v1/data-plugins: %v", err)
	}
	listResp.Body.Close()
	if listed.Summary.ActiveTotal != 0 || len(listed.Plugins) < 20 {
		t.Fatalf("expected 0 active plugins at install, got summary=%+v count=%d", listed.Summary, len(listed.Plugins))
	}

	// 3. Market endpoints refuse disabled venues cleanly (0 instruments, 412 on candles).
	instResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/instruments", "", token, "", "", "application/json")
	var instBody struct {
		Count int `json:"count"`
	}
	_ = json.NewDecoder(instResp.Body).Decode(&instBody)
	instResp.Body.Close()
	if instResp.StatusCode != http.StatusOK || instBody.Count != 0 {
		t.Fatalf("expected 0 instruments when all exchanges disabled, got status=%d count=%d", instResp.StatusCode, instBody.Count)
	}
	candleBlocked := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/candles?venue=hyperliquid&symbol=BTC&interval=1h", "", token, "", "", "application/json")
	candleBlocked.Body.Close()
	if candleBlocked.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 when hyperliquid plugin disabled, got %d", candleBlocked.StatusCode)
	}

	// 4. CSRF enforced on PUT /api/v1/data-plugins/{id}.
	noCSRF := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/data-plugins/hyperliquid", ts.URL, token, "", `{"enabled":true}`, "application/json")
	noCSRF.Body.Close()
	if noCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF, got %d", noCSRF.StatusCode)
	}

	// 5. Enable Hyperliquid + attach secret API key -> verify encryption at rest + no leak + market unlocked.
	secretKey := "fased-secret-exchange-api-key-9876"
	putHL := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/data-plugins/hyperliquid", ts.URL, token, csrf, `{"enabled":true,"dataFeedEnabled":true,"tradingEnabled":true,"apiKey":"`+secretKey+`"}`, "application/json")
	rawHL, _ := io.ReadAll(putHL.Body)
	putHL.Body.Close()
	if putHL.StatusCode != http.StatusOK {
		t.Fatalf("PUT hyperliquid expected 200, got %d: %s", putHL.StatusCode, rawHL)
	}
	if strings.Contains(string(rawHL), secretKey) || !strings.Contains(string(rawHL), `"hasApiKey":true`) || !strings.Contains(string(rawHL), `"maskedApiKey":"****9876"`) {
		t.Fatalf("unexpected secret handling in response: %s", rawHL)
	}
	onDisk, err := os.ReadFile(filepath.Join(s.dir, "data-plugins.json"))
	if err != nil || strings.Contains(string(onDisk), secretKey) {
		t.Fatalf("raw API key must not appear in data-plugins.json (err=%v)", err)
	}

	candleOK := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/candles?venue=hyperliquid&symbol=BTC&interval=1h&limit=20", "", token, "", "", "application/json")
	candleOK.Body.Close()
	if candleOK.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after enabling hyperliquid, got %d", candleOK.StatusCode)
	}

	// 6. Enable news plugin -> syncs enabled state to worldintel; custom RSS add + delete works.
	putNews := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/data-plugins/gdelt-global", ts.URL, token, csrf, `{"enabled":true}`, "application/json")
	putNews.Body.Close()
	if putNews.StatusCode != http.StatusOK {
		t.Fatalf("PUT gdelt-global expected 200, got %d", putNews.StatusCode)
	}
	if s.feeds.EnabledWorldIntelPluginCount() != 1 {
		t.Fatalf("expected 1 enabled worldintel plugin, got %d", s.feeds.EnabledWorldIntelPluginCount())
	}

	customAdd := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/data-plugins/custom", ts.URL, token, csrf, `{"name":"Desk RSS","category":"news","kind":"rss","endpoint":"https://feed.example.org/rss.xml"}`, "application/json")
	var customView dataplugins.DataPluginView
	_ = json.NewDecoder(customAdd.Body).Decode(&customView)
	customAdd.Body.Close()
	if customAdd.StatusCode != http.StatusOK || customView.ID == "" || !customView.Custom {
		t.Fatalf("POST custom plugin failed: status=%d view=%+v", customAdd.StatusCode, customView)
	}

	delResp := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/data-plugins/custom/"+customView.ID, ts.URL, token, csrf, "", "application/json")
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE custom plugin failed: %d", delResp.StatusCode)
	}

	// 7. Solana RPC plugin configuration + resolveSolanaRPC helper.
	rpcPut := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/data-plugins/solana-mainnet", ts.URL, token, csrf, `{"enabled":true,"endpoint":"https://mainnet.helius-rpc.com","apiKey":"helius-test-secret-key-01234567"}`, "application/json")
	rpcPut.Body.Close()
	if rpcPut.StatusCode != http.StatusOK {
		t.Fatalf("PUT solana-mainnet expected 200, got %d", rpcPut.StatusCode)
	}
	rawRPC, hostOnly, ok := s.feeds.ResolveSolanaRPC("mainnet-beta")
	if !ok || !strings.Contains(rawRPC, "api-key=helius-test-secret-key-01234567") || strings.Contains(hostOnly, "helius-test-secret-key") {
		t.Fatalf("unexpected resolveSolanaRPC result: raw=%q host=%q ok=%v", rawRPC, hostOnly, ok)
	}

	testResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/data-plugins/solana-mainnet/test", ts.URL, token, csrf, `{}`, "application/json")
	testResp.Body.Close()
	if testResp.StatusCode != http.StatusOK {
		t.Fatalf("POST data-plugins test expected 200, got %d", testResp.StatusCode)
	}
}

func TestDataPluginsStripsEmbeddedHeliusKeyAndProtectsRedactedResave(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. Pasting a full Helius URL with ?api-key=... strips plaintext from disk and seals key in SealedAPIKey.
	embeddedSecret := "embedded-helius-secret-9999"
	putResp := doV2JSONRequest(
		t,
		http.MethodPut,
		ts.URL+"/api/v1/data-plugins/solana-mainnet",
		ts.URL,
		token,
		csrf,
		`{"enabled":true,"endpoint":"https://mainnet.helius-rpc.com/?api-key=`+embeddedSecret+`"}`,
		"application/json",
	)
	rawPut, _ := io.ReadAll(putResp.Body)
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT solana-mainnet expected 200, got %d: %s", putResp.StatusCode, rawPut)
	}
	if strings.Contains(string(rawPut), embeddedSecret) || !strings.Contains(string(rawPut), `"hasApiKey":true`) || !strings.Contains(string(rawPut), `"maskedApiKey":"****9999"`) {
		t.Fatalf("embedded Helius key was not stripped & sealed cleanly: %s", rawPut)
	}
	onDisk, err := os.ReadFile(filepath.Join(s.dir, "data-plugins.json"))
	if err != nil || strings.Contains(string(onDisk), embeddedSecret) {
		t.Fatalf("embedded Helius key leaked to data-plugins.json (err=%v)", err)
	}
	rawRPC, hostOnly, ok := s.feeds.ResolveSolanaRPC("mainnet-beta")
	if !ok || !strings.Contains(rawRPC, "api-key="+embeddedSecret) || strings.Contains(hostOnly, embeddedSecret) {
		t.Fatalf("unexpected resolveSolanaRPC after embedded key seal: raw=%q host=%q ok=%v", rawRPC, hostOnly, ok)
	}

	// 2. Re-saving an endpoint carrying literal REDACTED must NOT corrupt the sealed key.
	resaveResp := doV2JSONRequest(
		t,
		http.MethodPut,
		ts.URL+"/api/v1/data-plugins/solana-mainnet",
		ts.URL,
		token,
		csrf,
		`{"enabled":true,"endpoint":"https://mainnet.helius-rpc.com/?api-key=REDACTED"}`,
		"application/json",
	)
	resaveResp.Body.Close()
	if resaveResp.StatusCode != http.StatusOK {
		t.Fatalf("re-save with REDACTED expected 200, got %d", resaveResp.StatusCode)
	}
	rawRPCAfter, _, okAfter := s.feeds.ResolveSolanaRPC("mainnet-beta")
	if !okAfter || !strings.Contains(rawRPCAfter, "api-key="+embeddedSecret) || strings.Contains(rawRPCAfter, "REDACTED") {
		t.Fatalf("re-save with REDACTED corrupted stored RPC: raw=%q ok=%v", rawRPCAfter, okAfter)
	}

	// 3. Custom RPC plugin creation also strips & seals embedded Helius ?api-key=.
	customSecret := "custom-helius-devnet-key-7777"
	customResp := doV2JSONRequest(
		t,
		http.MethodPost,
		ts.URL+"/api/v1/data-plugins/custom",
		ts.URL,
		token,
		csrf,
		`{"name":"Helius Devnet Custom","category":"rpcs","kind":"solana","cluster":"devnet","endpoint":"https://devnet.helius-rpc.com/?api-key=`+customSecret+`"}`,
		"application/json",
	)
	rawCustom, _ := io.ReadAll(customResp.Body)
	customResp.Body.Close()
	if customResp.StatusCode != http.StatusOK {
		t.Fatalf("POST custom Helius RPC expected 200, got %d: %s", customResp.StatusCode, rawCustom)
	}
	if strings.Contains(string(rawCustom), customSecret) || !strings.Contains(string(rawCustom), `"hasApiKey":true`) {
		t.Fatalf("custom Helius key was not stripped & sealed: %s", rawCustom)
	}
	onDisk2, err := os.ReadFile(filepath.Join(s.dir, "data-plugins.json"))
	if err != nil || strings.Contains(string(onDisk2), customSecret) {
		t.Fatalf("custom Helius key leaked to data-plugins.json (err=%v)", err)
	}
}

func TestFailedPluginWritePreservesPermissions(t *testing.T) {
	s := fixtureStore(t)
	if _, err := s.feeds.ListDataPlugins(); err != nil {
		t.Fatal(err)
	}
	path := s.feeds.DataPluginsPath()
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	enabled := true
	if _, err := s.feeds.UpdateDataPlugin(t.Context(), "hyperliquid", dataplugins.DataPluginPatch{Enabled: &enabled}); err == nil {
		t.Fatal("expected storage failure")
	}
	got, err := s.feeds.ListDataPlugins()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range got.Plugins {
		if p.ID == "hyperliquid" && p.Enabled {
			t.Fatal("failed write enabled the provider in memory")
		}
	}
}

func TestUnreadableHeliusProjectsSurviveMutation(t *testing.T) {
	s := fixtureStore(t)
	path := filepath.Join(s.dir, "helius-admin.json")
	if err := os.WriteFile(path, []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.feeds.ChangeHeliusProject(dataplugins.HeliusProjectChange{Action: "delete", ID: "one"}); err == nil {
		t.Error("delete accepted corrupt project file")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "incomplete" {
		t.Fatal("corrupt project file was replaced or lost")
	}
}

func TestStep6TradingGrants(t *testing.T) {
	for _, venue := range []string{"hyperliquid", "lighter"} {
		t.Run(venue, func(t *testing.T) {
			other := "hyperliquid"
			if venue == other {
				other = "lighter"
			}
			s := fixtureStore(t)
			if err := s.writeVenueFixture([]venueAccountRecord{{VenueAccountPublic: VenueAccountPublic{ID: "fixture-" + venue, Venue: venue, AccountType: venue + "_api", Network: "testnet"}}}); err != nil {
				t.Fatal(err)
			}
			enabled, disabled := true, false
			for _, tc := range []struct {
				patch dataplugins.DataPluginPatch
				want  bool
			}{
				{dataplugins.DataPluginPatch{Enabled: &enabled, DataFeedEnabled: &enabled}, false},
				{dataplugins.DataPluginPatch{TradingEnabled: &enabled}, true},
				{dataplugins.DataPluginPatch{DataFeedEnabled: &disabled}, true},
				{dataplugins.DataPluginPatch{TradingEnabled: &disabled}, false},
			} {
				if _, err := s.feeds.UpdateDataPlugin(t.Context(), venue, tc.patch); err != nil {
					t.Fatal(err)
				}
				grants := s.feeds.TradingGrants()
				if grants[venue] != tc.want || grants[other] {
					t.Fatalf("unexpected grants %v", grants)
				}
				facts, err := s.tradeAccounts().Venues()
				if err != nil || len(facts) != 1 || facts[0].Trading != tc.want {
					t.Fatalf("account trading grant want %v: %v %v", tc.want, facts, err)
				}
				grants[venue] = !tc.want
				if s.feeds.TradingGrants()[venue] != tc.want {
					t.Fatal("caller mutated catalog grants")
				}
			}
		})
	}
}

func TestL1DataPluginAdmission(t *testing.T) {
	s := fixtureStore(t)
	claimFixture(t, s)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	h := ts.Config.Handler.(*HTTPHandler)
	writes, probes := 0, 0
	s.feeds.WritePrivate = func(string, any) error { writes++; return nil }
	s.feeds.Fixture = func() bool { return false }
	s.feeds.Transport = func(bool) http.RoundTripper {
		return roundTripFunc(func(*http.Request) (*http.Response, error) {
			probes++
			return nil, os.ErrPermission
		})
	}
	const root = "/api/v1/data-plugins"
	for _, tc := range []struct {
		method, path, body, csrf string
		want                     int
	}{
		{"PUT", "", "{}", csrf, 405},
		{"PUT", "/custom", "{}", csrf, 405},
		{"POST", "/custom/test", "", csrf, 405},
		{"GET", "/solana-mainnet/test", "", csrf, 405},
		{"POST", "/solana-mainnet", "{}", csrf, 405},
		{"POST", "//solana-mainnet/test", "", csrf, 404},
		{"POST", "/solana-mainnet%2Ftest", "", csrf, 404},
		{"PUT", "/hyperliquid/", "{}", csrf, 404},
		{"DELETE", "/custom/", "", csrf, 404},
		{"POST", "/%20solana-mainnet/test", "", csrf, 404},
		{"PUT", "/..", "{}", csrf, 404},
		{"POST", "/custom", "null", csrf, 400},
		{"POST", "/custom", `{"id":"a/b","name":"Fixture","category":"rpcs","endpoint":"https://example.org"}`, csrf, 400},
		{"POST", "/custom/deeper/test", "", csrf, 404},
		{"PUT", "/hyperliquid/unknown", "{}", csrf, 404},
		{"DELETE", "/custom/absent", "", csrf, 404},
		{"PUT", "/absent", "{}", csrf, 404},
		{"POST", "/absent/test", "", csrf, 404},
		{"POST", "/custom", "{}", "", 403},
		{"DELETE", "/custom/sample", "", "", 403},
		{"POST", "/solana-mainnet/test", "", "", 403},
		{"PUT", "/hyperliquid", "{}", "", 403},
		{"POST", "/custom", "", csrf, 415},
		{"PUT", "/hyperliquid", "", csrf, 415},
		{"POST", "/custom", `{"extra":1}`, csrf, 400},
		{"PUT", "/hyperliquid", `{} {}`, csrf, 400},
		{"PUT", "/hyperliquid", "{}" + strings.Repeat(" ", 64<<10), csrf, 400},
		{"PUT", "/hyperliquid", "null", csrf, 400},
		{"PUT", "/hyperliquid", `{"endpoint":""}`, csrf, 403},
		{"PUT", "/hyperliquid", `{"apiKey":""}`, csrf, 403},
		{"PUT", "/hyperliquid", `{"apiSecret":""}`, csrf, 403},
		{"PUT", "/hyperliquid", `{"tradingEnabled":false}`, csrf, 403},
	} {
		r := stage4Req(h, tc.method, ts.URL, root+tc.path, tc.body, token, ts.URL, tc.csrf)
		if r.Code != tc.want || !json.Valid(r.Body.Bytes()) {
			t.Errorf("%s %s: got %d want JSON %d", tc.method, tc.path, r.Code, tc.want)
		}
	}
	if r := stage4Req(h, "POST", ts.URL, root+"/solana-mainnet/test", "", token, "https://other.invalid", csrf); r.Code != 403 {
		t.Errorf("cross-origin probe: %d", r.Code)
	}
	if writes != 0 || probes != 0 {
		t.Errorf("rejected requests caused %d writes, %d probes", writes, probes)
	}
	proof, _, err := h.issueStepUpTokenBound(token, "data-plugin", "*", "", "")
	if err != nil {
		t.Fatal(err)
	}
	r := stage4ReqWithStepUp(h, "PUT", ts.URL, root+"/hyperliquid", `{"tradingEnabled":false}`, token, ts.URL, csrf, proof)
	if r.Code != 200 || writes != 1 || probes != 0 {
		t.Fatalf("confirmed update: %d, writes=%d probes=%d", r.Code, writes, probes)
	}
}

func TestL1DataPluginErrors(t *testing.T) {
	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	const payload = `{"id":"fixture","name":"Fixture","category":"rpcs","endpoint":"https://example.org"}`
	request := func(method, path, body string, want int) {
		t.Helper()
		r := stage4Req(ts.Config.Handler, method, ts.URL, "/api/v1/data-plugins/"+path, body, token, ts.URL, csrf)
		if r.Code != want || strings.Contains(r.Body.String(), s.dir) || strings.Contains(r.Body.String(), "private-value") {
			t.Errorf("%s %s: got %d want %d or unsafe response", method, path, r.Code, want)
		}
	}
	request("POST", "custom", payload, 200)
	request("POST", "custom", payload, 400)
	request("DELETE", "custom/hyperliquid", "", 400)
	request("PUT", "fixture", `{"endpoint":"http://example.org"}`, 400)
	s.feeds.WritePrivate = func(string, any) error {
		return &os.PathError{Op: "write", Path: s.dir + "/private-value", Err: os.ErrNotExist}
	}
	request("DELETE", "custom/fixture", "", 500)
	request("PUT", "fixture", `{"enabled":false}`, 500)
	request("POST", "custom", strings.Replace(payload, "fixture", "another", 1), 500)
}

func TestL2CatalogInactiveAndConcurrentEdits(t *testing.T) {
	s := fixtureStore(t)
	ctx, feeds := t.Context(), &s.feeds
	const saved = `{"version":1,"plugins":[{"id":"former-feed","builtIn":true,"sealedApiKey":{"nonce":"AQ==","ciphertext":"Ag=="}}]}`
	if err := os.WriteFile(feeds.DataPluginsPath(), []byte(saved), 0600); err != nil {
		t.Fatal(err)
	}
	in := dataplugins.CustomDataPluginInput{Name: "Fixture", Category: "rpcs", Endpoint: "https://example.org"}
	for _, id := range []string{"former-feed", "kalshi-open", "worldmonitor-local"} {
		in.ID = id
		if _, err := feeds.AddCustomDataPlugin(ctx, in); err == nil {
			t.Errorf("reused inactive ID %q", id)
		}
		if _, err := feeds.UpdateDataPlugin(ctx, id, dataplugins.DataPluginPatch{}); !os.IsNotExist(err) {
			t.Errorf("inactive update %q: %v", id, err)
		}
		if deleted, err := feeds.DeleteCustomDataPlugin(ctx, id); deleted || err != nil {
			t.Errorf("inactive deletion %q: %v %v", id, deleted, err)
		}
	}
	in.ID = "unique-rpc"
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := feeds.AddCustomDataPlugin(ctx, in)
			results <- err
		}()
	}
	if first, second := <-results, <-results; (first == nil) == (second == nil) {
		t.Fatalf("expected one creation and one rejection: %v, %v", first, second)
	}
	on := true
	for _, id := range []string{"hyperliquid", "solana"} {
		go func() {
			_, err := feeds.UpdateDataPlugin(ctx, id, dataplugins.DataPluginPatch{Enabled: &on, DefaultChart: &on})
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	feeds.Invalidate()
	list, err := feeds.ListDataPlugins()
	if err != nil {
		t.Fatal(err)
	}
	enabled, defaults := 0, 0
	for _, p := range list.Plugins {
		if p.ID == "former-feed" || p.ID == "kalshi-open" || p.ID == "worldmonitor-local" {
			t.Fatal("inactive record returned")
		}
		if p.ID == "hyperliquid" || p.ID == "solana" {
			if p.Enabled {
				enabled++
			}
			if p.DefaultChart {
				defaults++
			}
		}
	}
	if enabled != 2 || defaults != 1 {
		t.Fatalf("after reopen enabled=%d defaults=%d", enabled, defaults)
	}
	raw, err := os.ReadFile(feeds.DataPluginsPath())
	if err != nil || strings.Count(string(raw), "former-feed") != 1 || !strings.Contains(string(raw), "Ag==") {
		t.Fatal("lost inactive sealed record")
	}
}

func TestL2CatalogDeleteCommit(t *testing.T) {
	s := fixtureStore(t)
	ctx, feeds := t.Context(), &s.feeds
	off := false
	in := dataplugins.CustomDataPluginInput{ID: "fixture-news", Name: "Fixture", Category: "news", Endpoint: "https://example.org", Enabled: &off}
	if _, err := feeds.AddCustomDataPlugin(ctx, in); err != nil {
		t.Fatal(err)
	}
	write := feeds.WritePrivate
	feeds.WritePrivate = func(string, any) error { return os.ErrPermission }
	intel, market := 0, 0
	feeds.LoadedIntel = func() dataplugins.IntelSources {
		intel++
		if feeds.TradingGrants() == nil {
			t.Error("missing grants in intel callback")
		}
		return nil
	}
	feeds.LoadedMarket = func() dataplugins.MarketFeeds {
		market++
		if feeds.TradingGrants() == nil {
			t.Error("missing grants in market callback")
		}
		return nil
	}
	if ok, err := feeds.DeleteCustomDataPlugin(ctx, in.ID); ok || err == nil {
		t.Fatal("failed deletion reported success")
	}
	if _, err := feeds.UpdateDataPlugin(ctx, "hyperliquid", dataplugins.DataPluginPatch{Enabled: &off}); err == nil {
		t.Fatal("failed edit reported success")
	}
	if intel != 0 || market != 0 {
		t.Fatal("callback before commit")
	}
	feeds.WritePrivate = write
	if _, err := feeds.AddCustomDataPlugin(ctx, in); err == nil {
		t.Fatal("failed delete evicted cached ID")
	}
	if _, err := feeds.UpdateDataPlugin(ctx, "hyperliquid", dataplugins.DataPluginPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if _, err := feeds.UpdateDataPlugin(ctx, in.ID, dataplugins.DataPluginPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if ok, err := feeds.DeleteCustomDataPlugin(ctx, " fixture-news "); !ok || err != nil {
		t.Fatalf("retry deletion: %v %v", ok, err)
	}
	if intel != 2 || market != 1 {
		t.Fatalf("intel=%d market=%d", intel, market)
	}
	feeds.Invalidate()
	if ok, err := feeds.DeleteCustomDataPlugin(ctx, in.ID); ok || err != nil {
		t.Fatalf("deleted record returned: %v %v", ok, err)
	}
}

func TestM2HeliusSealedRestart(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	path := filepath.Join(s.dir, "helius-admin.json")
	a := dataplugins.HeliusProjectChange{ProjectID: "sameprefix-A-1234", APIKey: "synthetic-first", Label: "Primary", LowCreditPct: 32}
	b := dataplugins.HeliusProjectChange{ProjectID: "sameprefix-B-1234", APIKey: "synthetic-second", Label: "Backup"}
	done := make(chan error, 4)
	for _, change := range []dataplugins.HeliusProjectChange{a, b, a, b} {
		go func() { done <- s.feeds.ChangeHeliusProject(change) }()
	}
	for range 4 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	reports := s.feeds.FetchHeliusAdminUsage(ctx).Projects
	if len(reports) != 2 || reports[0].ID == reports[1].ID {
		t.Fatal("lost distinct concurrent project")
	}
	if reports[0].Label != "Primary" {
		reports[0], reports[1] = reports[1], reports[0]
	}
	restart := func() {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s = reopenFixtureStore(t, s.dir)
		s.providerFixture = true
	}
	restart()
	a.APIKey = "synthetic-rotated"
	a.Label, a.LowCreditPct = "", 0
	if err := s.feeds.ChangeHeliusProject(a); err != nil {
		t.Fatal(err)
	}
	if err := s.feeds.ChangeHeliusProject(dataplugins.HeliusProjectChange{Action: "delete", ID: reports[1].ID}); err != nil {
		t.Fatal(err)
	}
	restart()
	got := s.feeds.FetchHeliusAdminUsage(ctx).Projects
	if len(got) != 1 || got[0].ID != reports[0].ID || got[0].Label != "Primary" || got[0].LowCreditPct != 32 {
		t.Fatal("wrong surviving project after reopen")
	}
	raw, err := ReadPrivateFile(path)
	if err != nil || strings.Contains(string(raw), a.ProjectID) || strings.Contains(string(raw), a.APIKey) {
		t.Fatal("expected private sealed document")
	}
	var doc struct {
		Projects []struct {
			SealedAPIKey *sealedPluginSecret `json:"sealedApiKey"`
		} `json:"projects"`
	}
	if json.Unmarshal(raw, &doc) != nil || len(doc.Projects) != 1 {
		t.Fatal("unexpected project document")
	}
	if key, err := s.feeds.Unseal("helius-admin", "apiKey", doc.Projects[0].SealedAPIKey); err != nil || key != a.APIKey {
		t.Fatal("rotated key did not survive restart")
	}
}

type countedHeliusSource struct {
	fixtureTaskSecrets
	calls atomic.Int32
}

func (s *countedHeliusSource) Key(ctx context.Context, name string, create bool) ([]byte, error) {
	s.calls.Add(1)
	return s.fixtureTaskSecrets.Key(ctx, name, create)
}

func TestHeliusEditBoundedKeyReads(t *testing.T) {
	source := new(countedHeliusSource)
	store, err := openStoreWithTaskSecrets(fixtureDir(t), source)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	input := dataplugins.HeliusProjectChange{APIKey: "synthetic-initial"}
	for i := range 20 {
		input.ProjectID = fmt.Sprintf("sameprefix-%02d-project", i)
		if err := store.feeds.ChangeHeliusProject(input); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func() json.RawMessage {
		var doc struct {
			Projects []struct {
				ID json.RawMessage `json:"sealedProjectId"`
			}
		}
		b, err := os.ReadFile(filepath.Join(store.dir, "helius-admin.json"))
		if err != nil || json.Unmarshal(b, &doc) != nil || len(doc.Projects) != 20 || len(doc.Projects[19].ID) == 0 {
			t.Fatal("invalid projects")
		}
		return doc.Projects[19].ID
	}
	before := snapshot()
	source.calls.Store(0)
	input.APIKey = "synthetic-rotated"
	if err := store.feeds.ChangeHeliusProject(input); err != nil {
		t.Fatal(err)
	}
	if n := source.calls.Load(); n != 2 {
		t.Errorf("key source calls = %d, want one identity scan and one seal", n)
	}
	if !bytes.Equal(before, snapshot()) {
		t.Error("unchanged project identity was resealed")
	}
	// An unreadable identity must abort the write and release the reader.
	closed := false
	store.feeds.OpenReader = func() (dataplugins.Unsealer, func(), error) {
		return func(_, _ string, _ *sealedPluginSecret) (string, error) { return "", os.ErrPermission }, func() { closed = true }, nil
	}
	store.feeds.WritePrivate = func(string, any) error { t.Fatal("wrote after failed scan"); return nil }
	if err := store.feeds.ChangeHeliusProject(input); err == nil || !closed {
		t.Fatal("failed identity scan must close the reader and reject the edit")
	}
}
