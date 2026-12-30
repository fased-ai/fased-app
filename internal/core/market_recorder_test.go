package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestStepBMarketRecorderPointsLLMsMCPAndWorkflow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := fixtureStore(t)
	s.providerFixture = true
	token := claimFixture(t, s)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", fstest.MapFS{"index.html": {Data: []byte("fixture")}})
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:7331"+path, strings.NewReader(body))
		r.Header.Set("Origin", "http://127.0.0.1:7331")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-CSRF-Token", csrfToken(token))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// 1. Public-local GET /llms.txt discovery endpoint
	llmsReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/llms.txt", nil)
	llmsW := httptest.NewRecorder()
	h.ServeHTTP(llmsW, llmsReq)
	if llmsW.Code != http.StatusOK {
		t.Fatalf("GET /llms.txt = %d, want 200", llmsW.Code)
	}
	if !strings.Contains(llmsW.Body.String(), "/api/v1/market/points") || !strings.Contains(llmsW.Body.String(), "get_cross_exchange_composite") {
		t.Fatalf("/llms.txt missing expected market API documentation")
	}

	// 2. Recorder status starts disabled by default (zero-by-default)
	stW := call(http.MethodGet, "/api/v1/market/recorder/status", "")
	if stW.Code != http.StatusOK {
		t.Fatalf("GET recorder/status = %d: %s", stW.Code, stW.Body.String())
	}
	var st marketdata.RecorderStatus
	if err := json.Unmarshal(stW.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode recorder status: %v", err)
	}
	if st.Enabled || st.Running {
		t.Fatalf("expected recorder disabled by default, got enabled=%v running=%v", st.Enabled, st.Running)
	}

	// 3. Cross-exchange composite, heatmap, TPO, liquidations
	compW := call(http.MethodGet, "/api/v1/market/composite?base=BTC&windowSec=3600", "")
	if compW.Code != http.StatusOK {
		t.Fatalf("GET composite = %d: %s", compW.Code, compW.Body.String())
	}
	var comp marketdata.CompositeSnapshot
	if err := json.Unmarshal(compW.Body.Bytes(), &comp); err != nil || comp.Base != "BTC" || len(comp.Venues) == 0 {
		t.Fatalf("unexpected composite payload: err=%v body=%s", err, compW.Body.String())
	}

	hmW := call(http.MethodGet, "/api/v1/market/heatmap?venue=hyperliquid&symbol=BTC&limit=12", "")
	if hmW.Code != http.StatusOK {
		t.Fatalf("GET heatmap = %d: %s", hmW.Code, hmW.Body.String())
	}

	tpoW := call(http.MethodGet, "/api/v1/market/tpo?venue=hyperliquid&symbol=BTC&interval=30m&limit=24", "")
	if tpoW.Code != http.StatusOK {
		t.Fatalf("GET tpo = %d: %s", tpoW.Code, tpoW.Body.String())
	}
	var tpo marketdata.TPOSessionProfile
	if err := json.Unmarshal(tpoW.Body.Bytes(), &tpo); err != nil || tpo.POC <= 0 {
		t.Fatalf("unexpected TPO response: err=%v body=%s", err, tpoW.Body.String())
	}

	liqW := call(http.MethodGet, "/api/v1/market/liquidations?base=BTC&limit=20", "")
	if liqW.Code != http.StatusOK {
		t.Fatalf("GET liquidations = %d: %s", liqW.Code, liqW.Body.String())
	}

	// 4. Unified /api/v1/market/points in JSON, NDJSON, and CSV
	for _, tc := range []struct {
		format      string
		contentType string
	}{
		{"json", "application/json"},
		{"ndjson", "application/x-ndjson"},
		{"csv", "text/csv"},
	} {
		w := call(http.MethodGet, "/api/v1/market/points?dataset=composite&base=BTC&limit=10&format="+tc.format, "")
		if w.Code != http.StatusOK {
			t.Fatalf("GET points format=%s status=%d body=%s", tc.format, w.Code, w.Body.String())
		}
		if !strings.Contains(w.Header().Get("Content-Type"), tc.contentType) {
			t.Fatalf("format=%s content-type=%q want %q", tc.format, w.Header().Get("Content-Type"), tc.contentType)
		}
		if tc.format == "csv" && !strings.HasPrefix(w.Body.String(), "time,dataset,venue,symbol") {
			t.Fatalf("unexpected CSV header: %s", w.Body.String())
		}
	}

	// 5. Read-scoped fased_mcp_... Bearer token can read /api/v1/market/points & /composite but NOT PUT /recorder/config
	rawMCPToken, _, err := s.Tokens.CreateMCPTokenWithScopes(ctx, "orderflow-reader", 0, []string{"read"})
	if err != nil {
		t.Fatalf("CreateMCPToken: %v", err)
	}
	scopedRead := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/market/points?dataset=composite&base=BTC&limit=5", nil)
	scopedRead.Header.Set("Authorization", "Bearer "+rawMCPToken)
	scopedReadW := httptest.NewRecorder()
	h.ServeHTTP(scopedReadW, scopedRead)
	if scopedReadW.Code != http.StatusOK {
		t.Fatalf("scoped MCP read on /api/v1/market/points = %d: %s", scopedReadW.Code, scopedReadW.Body.String())
	}
	scopedWrite := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:7331/api/v1/market/recorder/config", strings.NewReader(`{"enabled":true}`))
	scopedWrite.Header.Set("Authorization", "Bearer "+rawMCPToken)
	scopedWrite.Header.Set("Content-Type", "application/json")
	scopedWriteW := httptest.NewRecorder()
	h.ServeHTTP(scopedWriteW, scopedWrite)
	if scopedWriteW.Code != http.StatusUnauthorized && scopedWriteW.Code != http.StatusForbidden {
		t.Fatalf("expected 401/403 for scoped MCP token mutating recorder/config, got %d", scopedWriteW.Code)
	}

	// 6. Update recorder config + prune + stop cleanly
	updW := call(http.MethodPut, "/api/v1/market/recorder/config", `{"enabled":true,"symbols":[{"venue":"hyperliquid","symbol":"BTC","base":"BTC"}],"snapshotIntervalSec":5,"retentionDays":7,"maxDiskMb":128,"recordTrades":true,"recordOrderbook":true,"recordDerivatives":true,"recordLiquidations":true}`)
	if updW.Code != http.StatusOK {
		t.Fatalf("PUT recorder/config = %d: %s", updW.Code, updW.Body.String())
	}
	pruneW := call(http.MethodPost, "/api/v1/market/recorder/prune", `{}`)
	if pruneW.Code != http.StatusOK {
		t.Fatalf("POST recorder/prune = %d: %s", pruneW.Code, pruneW.Body.String())
	}
	offW := call(http.MethodPut, "/api/v1/market/recorder/config", `{"enabled":false,"symbols":[{"venue":"hyperliquid","symbol":"BTC","base":"BTC"}],"snapshotIntervalSec":5,"retentionDays":7,"maxDiskMb":128}`)
	if offW.Code != http.StatusOK {
		t.Fatalf("PUT recorder/config disable = %d: %s", offW.Code, offW.Body.String())
	}

	if _, err := s.mcpHost().ReadToolResource(ctx, "fased://market/options"); err == nil {
		t.Fatal("options resource exposed")
	}
	if _, ok := lookupAgentV2Tool("get_options_gex"); ok || agents.MCPReadTools["get_options_gex"] {
		t.Fatal("options tool exposed")
	}
	// 7. MCP resources & read tools work cleanly
	for _, uri := range []string{"fased://market/recorder", "fased://market/composite"} {
		res, rErr := s.mcpHost().ReadToolResource(ctx, uri)
		if rErr != nil || res == nil {
			t.Fatalf("ReadToolResource(%s) err=%v", uri, rErr)
		}
	}
	toolCases := []struct {
		name string
		args string
	}{
		{"get_market_points", `{"dataset":"composite","base":"BTC","limit":10}`},
		{"get_cross_exchange_composite", `{"base":"BTC","windowSec":3600}`},
		{"get_orderbook_heatmap", `{"venue":"hyperliquid","symbol":"BTC","limit":12}`},
		{"get_tpo_profile", `{"venue":"hyperliquid","symbol":"BTC","interval":"30m","limit":24}`},
		{"get_recorder_status", `{}`},
	}
	for _, tc := range toolCases {
		entry, ok := lookupAgentV2Tool(tc.name)
		if !ok || !agents.MCPReadTools[tc.name] {
			t.Fatalf("expected %s in agent V2 + MCP read tools", tc.name)
		}
		out, tErr := entry.execute(ctx, s, "operator", json.RawMessage(tc.args))
		if tErr != nil || out == nil {
			t.Fatalf("execute %s failed: %v", tc.name, tErr)
		}
	}

	// 7b. Options GEX HTTP route + /mcp scoped bearer alias work cleanly
	gexW := call(http.MethodGet, "/api/v1/market/options/gex?base=BTC&expiry=all", "")
	if gexW.Code != http.StatusNotFound {
		t.Fatalf("GET /api/v1/market/options/gex = %d: %s", gexW.Code, gexW.Body.String())
	}
	mcpTok, _, err := s.Tokens.CreateMCPTokenWithScopes(ctx, "Alias Test", 0, []string{"read"})
	if err != nil {
		t.Fatalf("CreateMCPTokenWithScopes: %v", err)
	}
	aliasReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":77,"method":"ping"}`))
	aliasReq.Host = "127.0.0.1:7331"
	aliasReq.Header.Set("Authorization", "Bearer "+mcpTok)
	aliasReq.Header.Set("Content-Type", "application/json")
	aliasW := httptest.NewRecorder()
	h.ServeHTTP(aliasW, aliasReq)
	if aliasW.Code != http.StatusOK || !strings.Contains(aliasW.Body.String(), `"result":{}`) {
		t.Fatalf("POST /mcp with scoped bearer = %d: %s", aliasW.Code, aliasW.Body.String())
	}
	gexScopedReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/market/options/gex?base=SOL", nil)
	gexScopedReq.Host = "127.0.0.1:7331"
	gexScopedReq.Header.Set("Authorization", "Bearer "+mcpTok)
	gexScopedW := httptest.NewRecorder()
	h.ServeHTTP(gexScopedW, gexScopedReq)
	if gexScopedW.Code == http.StatusOK {
		t.Fatalf("GET /api/v1/market/options/gex with scoped bearer = %d: %s", gexScopedW.Code, gexScopedW.Body.String())
	}

	// 8. WebSocket topic parser supports composite, liquidation, and heatmap topics
	for _, rawTopic := range []string{"composite:BTC", "liquidation:ETH", "heatmap:hyperliquid:BTC"} {
		if _, pErr := parseStreamTopic(rawTopic); pErr != nil {
			t.Fatalf("parseStreamTopic(%q) failed: %v", rawTopic, pErr)
		}
	}

	// 9. Visual DAG execution for orderflow_composite + liquidation_feed + tpo_profile nodes
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatalf("tasksEngine: %v", err)
	}
	var sentinelTpl *tasks.TaskTemplate
	for _, tpl := range tasks.BuiltInTemplates() {
		if tpl.ID == "orderflow-liquidation-sentinel" {
			c := tpl
			sentinelTpl = &c
			break
		}
	}
	if sentinelTpl == nil || sentinelTpl.DefaultTask.WorkflowGraph == nil {
		t.Fatalf("expected built-in orderflow-liquidation-sentinel template with WorkflowGraph")
	}
	taskCopy := sentinelTpl.DefaultTask
	taskCopy.WorkflowGraph.Nodes = append(taskCopy.WorkflowGraph.Nodes, tasks.WorkflowNode{
		ID: "n_tpo", Kind: tasks.NodeKindData, Subtype: "tpo_profile", Label: "TPO Profile", X: 290, Y: 320,
		Config: map[string]any{"venue": "hyperliquid", "symbol": "BTC", "interval": "30m"},
	})
	created, err := eng.CreateTask(ctx, taskCopy)
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	out, err := s.workflows().RunGraph(ctx, created, tasks.RunInput{TriggerSource: "test"})
	if err != nil || out.Status != "completed" {
		t.Fatalf("executeTaskWorkflowGraph: status=%s err=%v", out.Status, err)
	}
	if !strings.Contains(out.ResultJSON, "compositeCvdUsd") || !strings.Contains(out.ResultJSON, "tpoPoc") {
		t.Fatalf("expected orderflow metrics in ResultJSON, got %s", out.ResultJSON)
	}
}

func TestReplayIntegrityExports(t *testing.T) {
	resp := marketdata.MarketPointsResponse{Dataset: "orderbook", Source: "recorder-sqlite", Quality: "partial", Points: []marketdata.MarketPoint{{Dataset: "orderbook", Venue: "binance", Symbol: "BTC", Time: 101, Meta: map[string]any{"source": "binance", "quality": "sampled", "availableAtMs": 101345}}}}
	for _, format := range []string{"csv", "ndjson"} {
		w := httptest.NewRecorder()
		writeMarketPointsFormatted(w, format, resp)
		for _, key := range []string{"recorder-sqlite", "partial", "binance", "sampled", "101345"} {
			if !strings.Contains(w.Body.String(), key) {
				t.Errorf("%s lost %s", format, key)
			}
		}
	}
}
