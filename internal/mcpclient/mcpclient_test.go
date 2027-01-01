package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func jsonResponse(status int, body any) *http.Response {
	raw, _ := json.Marshal(body)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(raw)),
	}
}

func TestValidateEndpointSSRF(t *testing.T) {
	t.Parallel()

	badCases := []struct {
		url            string
		allowLocalhost bool
	}{
		{"", false},
		{"file:///etc/passwd", true},
		{"ftp://example.com/mcp", false},
		{"https://user:pass@example.com/mcp", false},
		{"http://example.com/mcp", false},
		{"http://example.com/mcp", true},
		{"http://127.0.0.1:8080/mcp", false},
		{"https://localhost:8443/mcp", false},
		{"https://[::1]:8443/mcp", false},
		{"https://sub.localhost/mcp", false},
		{"https://10.0.0.5/mcp", true},
		{"https://172.16.0.10/mcp", true},
		{"https://192.168.1.50/mcp", true},
		{"https://100.64.0.1/mcp", true},
		{"https://169.254.169.254/latest/meta-data", true},
	}
	for _, tc := range badCases {
		if _, err := ValidateEndpoint(tc.url, tc.allowLocalhost); err == nil {
			t.Fatalf("expected SSRF/validation rejection for %q (allowLocalhost=%v)", tc.url, tc.allowLocalhost)
		}
	}

	goodCases := []struct {
		url            string
		allowLocalhost bool
	}{
		{"https://mcp.example.com/v1", false},
		{"https://1.1.1.1/mcp", false},
		{"http://127.0.0.1:9999/mcp", true},
		{"http://localhost:9999/mcp", true},
		{"https://localhost:8443/mcp", true},
	}
	for _, tc := range goodCases {
		if _, err := ValidateEndpoint(tc.url, tc.allowLocalhost); err != nil {
			t.Fatalf("unexpected error for %q (allowLocalhost=%v): %v", tc.url, tc.allowLocalhost, err)
		}
	}
}

func TestBearerSealingAndClearOnDisk(t *testing.T) {
	t.Setenv("FASED_FAST_TEST_KDF", "1")
	dir := t.TempDir()
	svc, err := NewService(Config{DataDir: dir})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	secret := "mcp-secret-token-xyz-987654321"
	saved, err := svc.SaveServer(context.Background(), ServerInput{
		ID:        "alpha",
		Name:      "Alpha MCP",
		Endpoint:  "https://alpha.example.com/mcp",
		AuthToken: secret,
	})
	if err != nil {
		t.Fatalf("SaveServer: %v", err)
	}
	if !saved.HasAuthToken {
		t.Fatalf("expected HasAuthToken=true, got %+v", saved)
	}
	rawJSON, _ := json.Marshal(saved)
	if strings.Contains(string(rawJSON), secret) {
		t.Fatalf("secret leaked in ServerConfig JSON")
	}

	dbBytes, err := os.ReadFile(filepath.Join(dir, "integrations", "mcpclient.sqlite"))
	if err != nil {
		t.Fatalf("read sqlite: %v", err)
	}
	if bytes.Contains(dbBytes, []byte(secret)) {
		t.Fatalf("plaintext secret leaked into mcpclient.sqlite")
	}

	cleared, err := svc.SaveServer(context.Background(), ServerInput{
		ID:             "alpha",
		Name:           "Alpha MCP",
		Endpoint:       "https://alpha.example.com/mcp",
		ClearAuthToken: true,
	})
	if err != nil {
		t.Fatalf("SaveServer clear: %v", err)
	}
	if cleared.HasAuthToken {
		t.Fatalf("expected HasAuthToken=false after ClearAuthToken")
	}
}

func TestSyncAndCallToolPolicies(t *testing.T) {
	t.Setenv("FASED_FAST_TEST_KDF", "1")
	dir := t.TempDir()

	var seenMethods []string
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		seenMethods = append(seenMethods, req.Method)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","capabilities":{}}}`))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"quote_lookup","description":"Read quote"},{"name":"submit_order","description":"Write order"}]}}`))
		case "resources/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":3,"result":{"resources":[{"uri":"mcp://alpha/feed","name":"Alpha Feed","mimeType":"application/json"}]}}`))
		case "tools/call":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":10,"result":{"isError":false,"content":[{"type":"text","text":"{\"price\":42.5}"}]}}`))
		default:
			http.Error(w, "unknown method", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	svc, err := NewService(Config{
		DataDir: dir,
		Now:     func() time.Time { return time.Unix(1730000000, 0).UTC() },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	_, err = svc.SaveServer(context.Background(), ServerInput{
		ID:             "local-alpha",
		Name:           "Local Alpha",
		Endpoint:       srv.URL,
		AllowLocalhost: true,
		AuthToken:      "bearer-local-1",
		AllowedTools:   []string{"quote_lookup", "submit_order"},
	})
	if err != nil {
		t.Fatalf("SaveServer: %v", err)
	}

	synced, err := svc.SyncServer(context.Background(), "local-alpha")
	if err != nil {
		t.Fatalf("SyncServer: %v", err)
	}
	if sawAuth != "Bearer bearer-local-1" {
		t.Fatalf("expected bearer header, got %q", sawAuth)
	}
	if synced.ToolCount != 2 || synced.ResourceCount != 1 || synced.LastSyncAt != 1730000000 {
		t.Fatalf("unexpected synced metadata: %+v", synced)
	}
	if strings.Join(seenMethods, ",") != "initialize,notifications/initialized,tools/list,resources/list" {
		t.Fatalf("unexpected RPC sequence: %v", seenMethods)
	}

	// ReadOnly guard blocks mutating names.
	if _, err := svc.CallTool(context.Background(), "local-alpha", "submit_order", nil); err == nil {
		t.Fatalf("expected read-only guard to block submit_order")
	}
	// AllowedTools blocks unlisted names even if read-like.
	if _, err := svc.CallTool(context.Background(), "local-alpha", "other_read_tool", nil); err == nil {
		t.Fatalf("expected allowlist to block unlisted tool")
	}

	// Permitted read tool succeeds and marks output Untrusted: true.
	callRes, err := svc.CallTool(context.Background(), "local-alpha", "quote_lookup", json.RawMessage(`{"symbol":"SOL"}`))
	if err != nil {
		t.Fatalf("CallTool permitted: %v", err)
	}
	if !callRes.Untrusted || callRes.IsError || callRes.Tool != "quote_lookup" || len(callRes.Content) != 1 {
		t.Fatalf("unexpected CallResult: %+v", callRes)
	}

	// Disabled server rejects tool calls.
	disabled := false
	if _, err := svc.SaveServer(context.Background(), ServerInput{
		ID:             "local-alpha",
		Name:           "Local Alpha",
		Endpoint:       srv.URL,
		AllowLocalhost: true,
		Enabled:        &disabled,
	}); err != nil {
		t.Fatalf("disable SaveServer: %v", err)
	}
	if _, err := svc.CallTool(context.Background(), "local-alpha", "quote_lookup", nil); err == nil {
		t.Fatalf("expected disabled server error")
	}

	deleted, err := svc.DeleteServer(context.Background(), "local-alpha")
	if err != nil || !deleted {
		t.Fatalf("DeleteServer failed: deleted=%v err=%v", deleted, err)
	}
}

func TestFixtureModeZeroNetwork(t *testing.T) {
	t.Setenv("FASED_FAST_TEST_KDF", "1")
	dir := t.TempDir()
	called := false
	svc, err := NewService(Config{
		DataDir:     dir,
		FixtureMode: true,
		HTTPTransport: rtFunc(func(req *http.Request) (*http.Response, error) {
			called = true
			return jsonResponse(http.StatusInternalServerError, map[string]string{"error": "must not hit network"}), nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if _, err := svc.SaveServer(context.Background(), ServerInput{
		ID:           "fixture-srv",
		AllowedTools: []string{"fixture_quote_lookup"},
		Name:         "Fixture Server",
		Endpoint:     "https://fixture.mcp.invalid/v1",
	}); err != nil {
		t.Fatalf("SaveServer: %v", err)
	}
	synced, err := svc.SyncServer(context.Background(), "fixture-srv")
	if err != nil {
		t.Fatalf("SyncServer fixture: %v", err)
	}
	if synced.ToolCount != 1 || synced.ResourceCount != 1 {
		t.Fatalf("unexpected fixture sync result: %+v", synced)
	}
	res, err := svc.CallTool(context.Background(), "fixture-srv", "fixture_quote_lookup", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool fixture: %v", err)
	}
	if !res.Untrusted || called {
		t.Fatalf("expected untrusted fixture result with zero network calls, called=%v res=%+v", called, res)
	}
}

func TestMutatingToolNameAllowAndDeny(t *testing.T) {
	t.Parallel()
	blocked := []string{
		"swap_tokens",
		"buy_asset",
		"sell_perp",
		"create_order",
		"cancel_order",
		"run_sql",
		"exec_sql_query",
		"close_position",
	}
	for _, name := range blocked {
		if !isMutatingToolName(name) {
			t.Fatalf("expected isMutatingToolName(%q) == true", name)
		}
	}

	allowed := []string{
		"get_swap_quote",
		"list_orders",
		"fixture_quote_lookup",
		"read_trade_history",
		"fetch_orderbook",
	}
	for _, name := range allowed {
		if isMutatingToolName(name) {
			t.Fatalf("expected isMutatingToolName(%q) == false", name)
		}
	}
}

func TestStreamableHTTPSessionAndSSEResponse(t *testing.T) {
	t.Setenv("FASED_FAST_TEST_KDF", "1")
	dir := t.TempDir()

	sessionGen := 0
	currentSess := ""
	expiredFirstSession := false
	var callHeaders []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			http.Error(w, "missing SSE Accept", http.StatusNotAcceptable)
			return
		}
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		switch req.Method {
		case "initialize":
			sessionGen++
			if sessionGen == 1 {
				currentSess = "sess-1"
			} else {
				currentSess = "sess-2"
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", currentSess)
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","capabilities":{}}}`))
		case "notifications/initialized":
			if r.Header.Get("Mcp-Session-Id") != currentSess {
				http.Error(w, "missing session on notification", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			if r.Header.Get("Mcp-Session-Id") != currentSess {
				http.Error(w, "missing session on tools/list", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[{\"name\":\"get_swap_quote\",\"description\":\"SSE tool\"}]}}\n\n"))
		case "resources/list":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":3,"result":{"resources":[]}}`))
		case "tools/call":
			gotSess := r.Header.Get("Mcp-Session-Id")
			callHeaders = append(callHeaders, gotSess)
			if gotSess == "sess-1" && !expiredFirstSession {
				expiredFirstSession = true
				http.Error(w, "session expired", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":10,\"result\":{\"isError\":false,\"content\":[{\"type\":\"text\",\"text\":\"sse-ok\"}]}}\n\n"))
		default:
			http.Error(w, "unexpected method", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	svc, err := NewService(Config{DataDir: dir})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if _, err := svc.SaveServer(context.Background(), ServerInput{
		ID:             "sse-srv",
		AllowedTools:   []string{"get_swap_quote"},
		Name:           "SSE MCP",
		Endpoint:       srv.URL,
		AllowLocalhost: true,
	}); err != nil {
		t.Fatalf("SaveServer: %v", err)
	}

	synced, err := svc.SyncServer(context.Background(), "sse-srv")
	if err != nil {
		t.Fatalf("SyncServer SSE: %v", err)
	}
	if synced.ToolCount != 1 || synced.Tools[0].Name != "get_swap_quote" {
		t.Fatalf("expected 1 SSE-decoded tool, got %+v", synced)
	}

	// Simulate expired session 404 on first tools/call -> automatic re-init -> retry with sess-2.
	res, err := svc.CallTool(context.Background(), "sse-srv", "get_swap_quote", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool with 404 re-init retry: %v", err)
	}
	if res.IsError || !res.Untrusted || len(res.Content) != 1 || res.Content[0]["text"] != "sse-ok" {
		t.Fatalf("unexpected SSE CallResult: %+v", res)
	}
	if strings.Join(callHeaders, ",") != "sess-1,sess-2" {
		t.Fatalf("expected [sess-1 sess-2] call sequence on 404 retry, got %v", callHeaders)
	}
}

func TestMCPDiscoveryIsNotPermission(t *testing.T) {
	ctx := t.Context()
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	in := ServerInput{ID: "review", Name: "Review", Endpoint: "https://review.invalid/v1"}
	if _, err = svc.SaveServer(ctx, in); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SyncServer(ctx, in.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.CallTool(ctx, in.ID, "fixture_quote_lookup", nil); err == nil {
		t.Error("discovery enabled an unreviewed call")
	}

	in.AllowedTools = []string{"fixture_quote_lookup"}
	if _, err = svc.SaveServer(ctx, in); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.CallTool(ctx, in.ID, "fixture_quote_lookup", nil); err != nil {
		t.Fatal(err)
	}
	off := false
	in.ReadOnly = &off
	in.AllowedTools = []string{"submit_order"}
	saved, err := svc.SaveServer(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.store.updateCapabilities(ctx, saved, []RemoteTool{{Name: "submit_order", SchemaSHA256: hashRemoteToolSchema(RemoteTool{Name: "submit_order"})}}, nil, 1, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.CallReadTool(ctx, in.ID, "submit_order", nil); err == nil {
		t.Error("read tool inherited owner write permission")
	}
	in.Endpoint = "https://other.invalid/v1"
	cfg, err := svc.SaveServer(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Tools) != 0 || len(cfg.AllowedTools) != 0 {
		t.Error("endpoint inherited another server's tools or grants")
	}
	if _, err = svc.CallTool(ctx, in.ID, "fixture_quote_lookup", nil); err == nil {
		t.Error("old grant survived endpoint replacement")
	}
}

func TestMCPOutboundRecheckAfterRead(t *testing.T) {
	ctx := t.Context()
	svc, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	revoked := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if deleted, err := svc.DeleteServer(ctx, "review"); err != nil || !deleted {
			t.Errorf("delete: %v", err)
		}
		revoked <- struct{}{}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":10,"result":{"content":[{"type":"text","text":"private-marker"}]}}`))
	}))
	defer srv.Close()
	in := ServerInput{ID: "review", Name: "Review", Endpoint: srv.URL, AllowLocalhost: true, AllowedTools: []string{"quote_lookup"}}
	saved, err := svc.SaveServer(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.store.updateCapabilities(ctx, saved, []RemoteTool{{Name: "quote_lookup", SchemaSHA256: hashRemoteToolSchema(RemoteTool{Name: "quote_lookup"})}}, nil, 1, ""); err != nil {
		t.Fatal(err)
	}
	svc.setSession(in.ID, "", true)
	result, err := svc.CallReadTool(ctx, in.ID, "quote_lookup", nil)
	if len(revoked) != 1 {
		t.Fatalf("request did not reach fixture: %v", err)
	}
	if err == nil || len(result.Content) != 0 {
		t.Fatal("returned data after server revocation")
	}
}

func TestI1SyncReplacementAndRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	in := ServerInput{ID: "lab", Name: "Lab", Endpoint: "https://first.invalid/mcp"}
	if _, err := svc.SaveServer(ctx, in); err != nil {
		t.Fatal(err)
	}
	// Pause after the initial read, before applying the discovery result.
	svc.now = func() time.Time {
		in.Endpoint = "https://second.invalid/mcp"
		if _, err := svc.SaveServer(ctx, in); err != nil {
			t.Fatal(err)
		}
		return time.Unix(1, 0)
	}
	if _, err := svc.SyncServer(ctx, in.ID); err == nil {
		t.Error("stale endpoint reported success")
	}
	svc.now = time.Now
	synced, err := svc.SyncServer(ctx, in.ID)
	if err != nil || len(synced.Tools) != 1 {
		t.Fatalf("new endpoint sync: %v", err)
	}
	// A second sync can change resources without changing tools or the timestamp.
	newer := []RemoteResource{{URI: "fixture://newer"}}
	if _, err := svc.store.updateCapabilities(ctx, synced, synced.Tools, newer, synced.LastSyncAt, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.store.updateCapabilities(ctx, synced, synced.Tools, synced.Resources, synced.LastSyncAt, "stale"); err == nil {
		t.Error("stale completion overwrote newer resources")
	}
	in.Name = "Renamed"
	synced, err = svc.SaveServer(ctx, in)
	if err != nil || len(synced.Resources) != 1 || synced.Resources[0].URI != newer[0].URI || synced.LastError != "" || len(synced.Tools) != 1 {
		t.Fatal("same-endpoint save lost current capabilities", err)
	}
	// Model a pending schema that the owner accepts during the next sync.
	tool := synced.Tools[0]
	approved := hashRemoteToolSchema(tool)
	tool.SchemaSHA256, tool.PendingSchemaSHA256, tool.SchemaDrift = "previous", approved, true
	if _, err := svc.store.updateCapabilities(ctx, synced, []RemoteTool{tool}, synced.Resources, 1, "pending"); err != nil {
		t.Fatal(err)
	}
	svc.now = func() time.Time {
		if _, err := svc.ApproveToolSchema(ctx, in.ID, SchemaReview{"fixture_quote_lookup", in.Endpoint, "previous", approved}); err != nil {
			t.Fatal(err)
		}
		return time.Unix(2, 0)
	}
	if _, err := svc.SyncServer(ctx, in.ID); err == nil {
		t.Error("stale sync replaced a newer schema approval")
	}
	svc.now = time.Now
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.DeleteServer(cancelled, in.ID); err == nil {
		t.Error("canceled delete succeeded")
	}
	if _, err := svc.store.db.Exec("PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SyncServer(ctx, in.ID); err == nil {
		t.Fatal("failed write reported success")
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.ListServers(ctx)
	if err != nil || len(got) != 1 || got[0].Endpoint != in.Endpoint || len(got[0].Tools) != 1 || got[0].Tools[0].SchemaSHA256 != approved || got[0].Tools[0].SchemaDrift {
		t.Errorf("approved replacement not preserved after restart: %v", err)
	}
	if retry, err := reopened.SyncServer(ctx, in.ID); err != nil || len(retry.Tools) != 1 || retry.Tools[0].SchemaSHA256 != approved || retry.Tools[0].SchemaDrift {
		t.Fatalf("retry lost approved schema: %v", err)
	}
	if ok, err := reopened.DeleteServer(ctx, in.ID); err != nil || !ok {
		t.Fatal("delete retry failed")
	}
}

func TestI1NoWriteReplay(t *testing.T) {
	ctx := t.Context()
	calls := 0
	svc, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: rtFunc(func(r *http.Request) (*http.Response, error) {
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		if req.Method == "tools/call" {
			calls++
			return jsonResponse(404, nil), nil
		}
		return jsonResponse(200, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}}), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	in := ServerInput{ID: "write", Name: "Write", Endpoint: "http://127.0.0.1:12345/mcp", AllowLocalhost: true, ReadOnly: new(false), AllowedTools: []string{"submit_order"}}
	saved, err := svc.SaveServer(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.store.updateCapabilities(ctx, saved, []RemoteTool{{Name: "submit_order", SchemaSHA256: hashRemoteToolSchema(RemoteTool{Name: "submit_order"})}}, nil, 1, ""); err != nil {
		t.Fatal(err)
	}
	svc.setSession(in.ID, "expired", true)
	if _, err := svc.CallTool(ctx, in.ID, "submit_order", nil); err == nil || calls != 1 {
		t.Fatalf("uncertain write sent %d times, err=%v", calls, err)
	}
}
