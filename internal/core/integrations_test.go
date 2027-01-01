package core

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/mcpclient"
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

	checkListing := func(count int) {
		t.Helper()
		resp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/mcp/clients", ts.URL, token, csrf, "", "application/json")
		defer resp.Body.Close()
		var listing, resource map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&listing); err != nil || resp.StatusCode != 200 {
			t.Fatalf("list clients: %d %v", resp.StatusCode, err)
		}
		mcpResResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp", ts.URL, token, csrf, `{"jsonrpc":"2.0","id":21,"method":"resources/read","params":{"uri":"fased://mcp/clients"}}`, "application/json")
		if mcpResResp.StatusCode != http.StatusOK {
			mcpResResp.Body.Close()
			t.Fatalf("MCP resource fased://mcp/clients failed: %d", mcpResResp.StatusCode)
		}
		var resRPC map[string]any
		_ = json.NewDecoder(mcpResResp.Body).Decode(&resRPC)
		mcpResResp.Body.Close()
		text := resRPC["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)["text"].(string)
		encoded, err := json.Marshal(listing)
		if err != nil {
			t.Fatal(err)
		}
		var projected map[string]any
		if err := json.Unmarshal([]byte((&agents.FieldPolicy{Remote: true}).JSON(string(encoded))), &projected); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(text), &resource); err != nil || !reflect.DeepEqual(projected, resource) {
			t.Fatal("HTTP and MCP client listings differ")
		}
		clients, ok := listing["clients"].([]any)
		if !ok || len(clients) != count || listing["count"] != float64(count) || strings.Contains(text, "ext-tok-1") || strings.Contains(text, `"authToken"`) {
			t.Fatal("unexpected client listing or exposed credential")
		}
		if count > 0 && (!strings.Contains(text, "ext-py") || !strings.Contains(text, "fixture_quote_lookup") || !strings.Contains(text, `"hasAuthToken":true`)) {
			t.Fatal("missing discovered client metadata")
		}
	}
	checkListing(0)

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

	checkListing(1)

	// Delete client.
	delResp := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/mcp/clients/ext-py", ts.URL, token, csrf, "", "")
	if delResp.StatusCode != http.StatusOK {
		delResp.Body.Close()
		t.Fatalf("DELETE /api/v1/mcp/clients/ext-py expected 200, got %d", delResp.StatusCode)
	}
	delResp.Body.Close()
	checkListing(0)
}

func TestI1ClientRoutes(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)
	check := func(method, path, body string, want int) map[string]any {
		t.Helper()
		r := doV2JSONRequest(t, method, ts.URL+"/api/v1/mcp/clients"+path, ts.URL, token, csrf, body, "application/json")
		defer r.Body.Close()
		var got map[string]any
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || r.StatusCode != want {
			t.Errorf("%s %s: status %d, want %d, decode %v", method, path, r.StatusCode, want, err)
		}
		return got
	}
	check("POST", "", "", 405)
	check("PUT", "", `{"id":"lab","name":"Lab","endpoint":"https://lab.invalid/mcp"}`, 200)
	if list := check("GET", "/", "", 200); list["count"] != float64(1) || list["clients"] == nil {
		t.Fatal("missing client list")
	}
	for _, p := range []string{"//lab/sync", "/lab//sync", "/lab%2Fsync", "/lab/sync/extra", "/lab/unknown"} {
		check("POST", p, "", 404)
	}
	check("GET", "/lab/sync", "", 405)
	check("DELETE", "/lab/call", "", 405)
	check("POST", "/missing/approve-schema", `{"tool":"quote"}`, 404)
	check("POST", "/lab/approve-schema", `{"tool":"x","arguments":{}}`, 400)
	check("POST", "/lab/call", `{"tool":"`+strings.Repeat("a", 16<<10)+`"}`, 400)
	if got := check("POST", "/%6Cab/sync", "", 200); got["id"] != "lab" {
		t.Error("encoded client ID not resolved")
	}
	check("POST", "/lab/approve-schema", `{"tool":"fixture_quote_lookup"}`, 400)
	check("DELETE", "/lab//", "", 404)
	if got := check("DELETE", "/lab", "", 200); got["deleted"] != true || got["id"] != "lab" {
		t.Error("wrong delete envelope")
	}
	check("DELETE", "/lab", "", 404)
	svc, err := s.mcpClientService()
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	check("GET", "", "", 500)
	if data, err := s.mcpHost().ReadToolResource(t.Context(), "fased://mcp/clients"); err == nil || data != nil {
		t.Fatal("unavailable MCP client service must return an error without a payload")
	}
}

func TestI2ClientListingLifetime(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	const uri = "fased://mcp/clients"
	host := s.mcpHost()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if data, err := host.ReadToolResource(cancelled, uri); err == nil || data != nil || s.mcpClientSvc.current.Load() != nil {
		t.Fatal("cancelled read opened a service or returned data")
	}
	svc, err := s.mcpClientService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveServer(ctx, mcpclient.ServerInput{ID: "lab", Name: "Lab", Endpoint: "https://lab.invalid/mcp"}); err != nil {
		t.Fatal(err)
	}
	before, err := host.ReadToolResource(ctx, uri)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	if data, err := host.ReadToolResource(ctx, uri); err == nil && !reflect.DeepEqual(data, before) {
		t.Error("partial list during shutdown")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if data, err := host.ReadToolResource(ctx, uri); err == nil || data != nil || s.mcpClientSvc.current.Load() != nil {
		t.Fatal("closed store reopened or returned stale data")
	}
	after, err := reopenFixtureStore(t, s.dir).mcpHost().ReadToolResource(ctx, uri)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("reopened client list changed", err)
	}
}

func TestToolReviewBinding(t *testing.T) {
	s := fixtureStore(t)
	var generation, calls atomic.Int32
	s.mcpClientTransport = coreRTFunc(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Method string
			ID     int
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		result := map[string]any{}
		switch req.Method {
		case "tools/list":
			tools := []any{}
			if g := generation.Load(); g != 3 {
				tool := map[string]any{"name": "quote_lookup", "description": "Read quote", "inputSchema": map[string]any{"type": "object", "maxProperties": g + 1}}
				tools = append(tools, tool)
				if g == 5 {
					tools = append(tools, tool)
				}
			}
			result["tools"] = tools
		case "tools/call":
			calls.Add(1)
		}
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(raw))}, nil
	})
	ts, token, csrf := startV2HTTPTestServer(t, s)
	post := func(action string, body any, want int) mcpclient.ServerConfig {
		t.Helper()
		b, _ := json.Marshal(body)
		r := doV2JSONRequest(t, "POST", ts.URL+"/api/v1/mcp/clients/lab/"+action, ts.URL, token, csrf, string(b), "application/json")
		defer r.Body.Close()
		var out mcpclient.ServerConfig
		if err := json.NewDecoder(r.Body).Decode(&out); err != nil || r.StatusCode != want {
			t.Errorf("%s got %d want %d %v", action, r.StatusCode, want, err)
		}
		return out
	}
	svc, err := s.mcpClientService()
	if err != nil {
		t.Fatal(err)
	}
	const endpoint = "https://example.com/mcp"
	_, err = svc.SaveServer(t.Context(), mcpclient.ServerInput{ID: "lab", Name: "Lab", Endpoint: endpoint, AllowedTools: []string{"quote_lookup"}})
	if err != nil {
		t.Fatal(err)
	}
	syncAt := func(n int32) map[string]string {
		t.Helper()
		generation.Store(n)
		cfg := post("sync", nil, 200)
		if len(cfg.Tools) != 1 {
			t.Fatal("missing tool")
		}
		tool := cfg.Tools[0]
		return map[string]string{"tool": tool.Name, "endpoint": cfg.Endpoint, "schemaSha256": tool.SchemaSHA256, "pendingSchemaSha256": tool.PendingSchemaSHA256}
	}
	syncAt(0)
	before := syncAt(1)
	current := syncAt(2)
	const approve = "approve-schema"
	named := map[string]string{"tool": "quote_lookup"}
	post(approve, named, 400)
	post(approve, before, 400)
	for _, k := range []string{"schemaSha256", "pendingSchemaSha256", "endpoint"} {
		original := current[k]
		current[k] = "stale"
		post(approve, current, 400)
		current[k] = original
	}
	post("call", named, 400)
	post(approve, current, 200)
	post(approve, current, 400)
	post("call", named, 200)
	generation.Store(3)
	post("sync", nil, 200)
	post("call", named, 400)
	returned := syncAt(4)
	post("call", named, 400)
	post(approve, returned, 200)
	post("call", named, 200)
	generation.Store(5)
	post("sync", nil, 400)
	if calls.Load() != 2 {
		t.Errorf("got %d calls", calls.Load())
	}
}
