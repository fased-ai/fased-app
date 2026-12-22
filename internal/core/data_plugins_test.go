package core

import (
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	if err := s.feeds.DeleteHeliusProject("one"); err == nil {
		t.Error("delete accepted corrupt project file")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "incomplete" {
		t.Fatal("corrupt project file was replaced or lost")
	}
}

func TestStep6TradingGrants(t *testing.T) {
	s := fixtureStore(t)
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
		if _, err := s.feeds.UpdateDataPlugin(t.Context(), "hyperliquid", tc.patch); err != nil {
			t.Fatal(err)
		}
		grants := s.feeds.TradingGrants()
		if grants["hyperliquid"] != tc.want || grants["lighter"] {
			t.Fatalf("unexpected grants %v", grants)
		}
		grants["hyperliquid"] = !tc.want
		if s.feeds.TradingGrants()["hyperliquid"] != tc.want {
			t.Fatal("caller mutated catalog grants")
		}
	}
}
