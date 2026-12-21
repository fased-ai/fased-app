package core

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

type coreRTFunc func(*http.Request) (*http.Response, error)

func (f coreRTFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestExternalMCPClientIntegrationAndRetiredJevRoutes(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	ts, token, csrf := startV2HTTPTestServer(t, s)

	// Legacy TypeSafe Jev routes must be retired (404).
	decCfg := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/decision/config", ts.URL, token, csrf, "", "application/json")
	decCfg.Body.Close()
	if decCfg.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for retired /api/v1/decision/config, got %d", decCfg.StatusCode)
	}
	decEval := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/decision/evaluate", ts.URL, token, csrf, `{"state":"SOL","questions":{"u":{"type":"noul","instructions":"u?"}}}`, "application/json")
	decEval.Body.Close()
	if decEval.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for retired /api/v1/decision/evaluate, got %d", decEval.StatusCode)
	}

	// Unknown external MCP server returns 404 on /sync and /call.
	sync404 := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp/clients/missing-id/sync", ts.URL, token, csrf, "", "")
	sync404.Body.Close()
	if sync404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 syncing missing server, got %d", sync404.StatusCode)
	}
	call404 := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp/clients/missing-id/call", ts.URL, token, csrf, `{"tool":"quote","arguments":{}}`, "application/json")
	call404.Body.Close()
	if call404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 calling missing server, got %d", call404.StatusCode)
	}

	// External MCP Client CRUD + sync + call (fixture endpoint -> zero outbound network).
	putClient := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/mcp/clients", ts.URL, token, csrf, `{"id":"ext-py","name":"Python Lab","allowedTools":["fixture_quote_lookup"],"endpoint":"https://lab.mcp.invalid/mcp","authToken":"ext-tok-1"}`, "application/json")
	if putClient.StatusCode != http.StatusOK {
		putClient.Body.Close()
		t.Fatalf("PUT /api/v1/mcp/clients expected 200, got %d", putClient.StatusCode)
	}
	putClient.Body.Close()

	syncResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp/clients/ext-py/sync", ts.URL, token, csrf, "", "")
	if syncResp.StatusCode != http.StatusOK {
		syncResp.Body.Close()
		t.Fatalf("POST sync expected 200, got %d", syncResp.StatusCode)
	}
	syncResp.Body.Close()

	callResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp/clients/ext-py/call", ts.URL, token, csrf, `{"tool":"fixture_quote_lookup","arguments":{"symbol":"BTC"}}`, "application/json")
	if callResp.StatusCode != http.StatusOK {
		callResp.Body.Close()
		t.Fatalf("POST call expected 200, got %d", callResp.StatusCode)
	}
	var callBody map[string]any
	_ = json.NewDecoder(callResp.Body).Decode(&callBody)
	callResp.Body.Close()
	if callBody["untrusted"] != true {
		t.Fatalf("expected untrusted=true on external MCP call result, got %+v", callBody)
	}

	// Retired jev_evaluate MCP tool must be rejected with -32602.
	mcpJevResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp", ts.URL, token, csrf, `{"jsonrpc":"2.0","id":19,"method":"tools/call","params":{"name":"jev_evaluate","arguments":{"state":"SOL breakout","questions":{"bias":{"type":"choice","choices":["bullish","bearish"]}}}}}`, "application/json")
	var mcpJevBody map[string]any
	_ = json.NewDecoder(mcpJevResp.Body).Decode(&mcpJevBody)
	mcpJevResp.Body.Close()
	if mcpJevBody["error"] == nil {
		t.Fatalf("expected MCP error for retired jev_evaluate tool, got %+v", mcpJevBody)
	}

	mcpToolsResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp", ts.URL, token, csrf, `{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"call_external_mcp_tool","arguments":{"serverId":"ext-py","tool":"fixture_quote_lookup","arguments":{"symbol":"SOL"}}}}`, "application/json")
	if mcpToolsResp.StatusCode != http.StatusOK {
		mcpToolsResp.Body.Close()
		t.Fatalf("MCP call_external_mcp_tool failed: %d", mcpToolsResp.StatusCode)
	}
	mcpToolsResp.Body.Close()

	mcpResResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp", ts.URL, token, csrf, `{"jsonrpc":"2.0","id":21,"method":"resources/read","params":{"uri":"fased://mcp/clients"}}`, "application/json")
	if mcpResResp.StatusCode != http.StatusOK {
		mcpResResp.Body.Close()
		t.Fatalf("MCP resource fased://mcp/clients failed: %d", mcpResResp.StatusCode)
	}
	var resRPC map[string]any
	_ = json.NewDecoder(mcpResResp.Body).Decode(&resRPC)
	mcpResResp.Body.Close()
	text := resRPC["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "ext-py") || !strings.Contains(text, "fixture_quote_lookup") {
		t.Fatalf("unexpected fased://mcp/clients content: %s", text)
	}

	// Delete client.
	delResp := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/mcp/clients/ext-py", ts.URL, token, csrf, "", "")
	if delResp.StatusCode != http.StatusOK {
		delResp.Body.Close()
		t.Fatalf("DELETE /api/v1/mcp/clients/ext-py expected 200, got %d", delResp.StatusCode)
	}
	delResp.Body.Close()
}
