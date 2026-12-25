package core

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/providers"
)

func createPendingApprovalFixture(t *testing.T, s *Store, threadID, toolName string, rawArgs json.RawMessage) AgentApproval {
	t.Helper()
	entry, ok := lookupAgentV2Tool(toolName)
	if !ok || entry.preview == nil {
		t.Fatalf("missing action preview tool %s", toolName)
	}
	draft, err := entry.preview(t.Context(), s, "operator", rawArgs)
	if err != nil {
		t.Fatalf("preview %s: %v", toolName, err)
	}
	msg, err := s.History.AppendMessage(t.Context(), AgentV2Message{
		ThreadID: threadID,
		Role:     "assistant",
		Content:  "Waiting on owner approval.",
		Status:   "awaiting_approval",
	})
	if err != nil {
		t.Fatal(err)
	}
	tc, err := s.History.CreateToolCall(t.Context(), AgentToolCall{
		ThreadID:  threadID,
		MessageID: msg.ID,
		CallID:    "call_" + toolName,
		ToolName:  toolName,
		Tier:      agents.ToolTierAction,
		ArgsJSON:  string(rawArgs),
		Status:    "awaiting_approval",
	})
	if err != nil {
		t.Fatal(err)
	}
	ap, err := s.History.CreateApproval(t.Context(), AgentApproval{
		ThreadID:    threadID,
		MessageID:   msg.ID,
		ToolCallID:  tc.ID,
		ToolName:    toolName,
		Title:       draft.Title,
		Summary:     draft.Summary,
		PayloadJSON: draft.PayloadJSON,
		Status:      "pending",
	})
	if err != nil {
		t.Fatal(err)
	}
	return ap
}

func TestSecretCardProviderAndRPCFlow(t *testing.T) {
	t.Parallel()

	t.Run("ProviderAPIKey-ZeroTranscript-RetryAndGuards", func(t *testing.T) {
		t.Parallel()
		s := fixtureStore(t)
		ts, token, csrf := startV2HTTPTestServer(t, s)

		// Set an initial connection so we have one, OR verify request_secret adds a new connection cleanly.
		thread, err := s.History.CreateThread(t.Context(), "operator", "Connect Anthropic Key", "", "")
		if err != nil {
			t.Fatal(err)
		}
		ap := createPendingApprovalFixture(t, s, thread.ID, "request_secret", json.RawMessage(`{"kind":"provider_api_key","provider":"anthropic","label":"Anthropic Research Key","reason":"Needed for Claude synthesis"}`))

		// Non-secret payload check: no secret fields, accurate target.
		var payload map[string]any
		if err := json.Unmarshal([]byte(ap.PayloadJSON), &payload); err != nil {
			t.Fatal(err)
		}
		if payload["kind"] != "provider_api_key" || payload["provider"] != "anthropic" || payload["label"] != "Anthropic Research Key" {
			t.Fatalf("unexpected request_secret payload: %+v", payload)
		}

		// Direct execution without secret submission refuses cleanly.
		entry, _ := lookupAgentV2Tool("request_secret")
		if _, err := entry.execute(t.Context(), s, "operator", json.RawMessage(`{}`)); err == nil {
			t.Fatal("expected direct execute without secret input to fail")
		}

		// Approving without secret keeps card pending and errors.
		emptyResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/agents/v2/approvals/"+ap.ID, ts.URL, token, csrf, `{"decision":"approve","resume":false}`, "application/json")
		emptyResp.Body.Close()
		if emptyResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 on missing secret, got %d", emptyResp.StatusCode)
		}

		// Approving with short/invalid key fails before DecideApproval so card stays pending for retry!
		badBody, _ := json.Marshal(map[string]any{
			"decision": "approve",
			"resume":   false,
			"secret": map[string]any{
				"value":      "short",
				"passphrase": testVaultPassword,
			},
		})
		badResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/agents/v2/approvals/"+ap.ID, ts.URL, token, csrf, string(badBody), "application/json")
		badResp.Body.Close()
		if badResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 on invalid secret key, got %d", badResp.StatusCode)
		}
		stillPending, err := s.History.GetApproval(t.Context(), ap.ID)
		if err != nil || stillPending.Status != "pending" {
			t.Fatalf("approval must stay pending after failed vault save, got %+v err=%v", stillPending, err)
		}

		// Reject note echoing the secret is refused cleanly.
		leakNoteBody, _ := json.Marshal(map[string]any{
			"decision": "approve",
			"note":     "saved " + testAPIKey,
			"resume":   false,
			"secret": map[string]any{
				"value":      testAPIKey,
				"passphrase": testVaultPassword,
			},
		})
		leakResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/agents/v2/approvals/"+ap.ID, ts.URL, token, csrf, string(leakNoteBody), "application/json")
		leakResp.Body.Close()
		if leakResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 when note echoes secret, got %d", leakResp.StatusCode)
		}

		// Valid approval saves encrypted provider key without persisting secret or passphrase to agents.sqlite.
		okBody, _ := json.Marshal(map[string]any{
			"decision": "approve",
			"resume":   false,
			"secret": map[string]any{
				"value":      testAPIKey,
				"passphrase": testVaultPassword,
				"name":       "Anthropic Workspace Key",
			},
		})
		okResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/agents/v2/approvals/"+ap.ID, ts.URL, token, csrf, string(okBody), "application/json")
		defer okResp.Body.Close()
		if okResp.StatusCode != http.StatusOK {
			raw, _ := io.ReadAll(okResp.Body)
			t.Fatalf("expected 200 on secret card approval, got %d: %s", okResp.StatusCode, raw)
		}
		okRaw, _ := io.ReadAll(okResp.Body)
		if strings.Contains(string(okRaw), testAPIKey) || strings.Contains(string(okRaw), testVaultPassword) {
			t.Fatal("secret or passphrase leaked into HTTP approval response")
		}

		// Verify encrypted provider connection was added to Store vault.
		connView, err := s.AI.AIConnection()
		if err != nil || len(connView.Connections) != 1 || connView.Connections[0].Provider != "anthropic" || connView.Connections[0].Name != "Anthropic Workspace Key" {
			t.Fatalf("expected saved anthropic connection in vault, got %+v err=%v", connView, err)
		}

		// Verify zero trace of secret or passphrase in agents.sqlite API detail or on disk.
		detail, err := s.History.GetThread(t.Context(), thread.ID)
		if err != nil {
			t.Fatal(err)
		}
		detailJSON, _ := json.Marshal(detail)
		if strings.Contains(string(detailJSON), testAPIKey) || strings.Contains(string(detailJSON), testVaultPassword) {
			t.Fatal("secret or passphrase persisted into Agent V2 thread detail")
		}
		dbRaw, err := os.ReadFile(filepath.Join(s.dir, "agents.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(dbRaw), testAPIKey) || strings.Contains(string(dbRaw), testVaultPassword) {
			t.Fatal("secret or passphrase persisted inside agents.sqlite file")
		}

		// Secret input passed to non-request_secret approval is refused cleanly.
		memAp := createPendingApprovalFixture(t, s, thread.ID, "save_memory", json.RawMessage(`{"title":"Rule","content":"Keep SOL allocation capped."}`))
		wrongToolBody, _ := json.Marshal(map[string]any{
			"decision": "approve",
			"resume":   false,
			"secret":   map[string]any{"value": testAPIKey},
		})
		wrongToolResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/agents/v2/approvals/"+memAp.ID, ts.URL, token, csrf, string(wrongToolBody), "application/json")
		wrongToolResp.Body.Close()
		if wrongToolResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 when attaching secret to non-request_secret approval, got %d", wrongToolResp.StatusCode)
		}
	})
}

func TestModelManifestValidationAndOverlay(t *testing.T) {
	t.Parallel()

	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// Empty / built-in initial status.
	initResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/agents/v2/model-manifest", ts.URL, token, "", "", "application/json")
	defer initResp.Body.Close()
	var initStatus ModelManifestStatus
	if err := json.NewDecoder(initResp.Body).Decode(&initStatus); err != nil {
		t.Fatal(err)
	}
	if initStatus.Loaded || initStatus.ModelCount != 0 {
		t.Fatalf("expected unloaded manifest initially, got %+v", initStatus)
	}

	// ParseAndValidateModelManifest rejects malformed inputs cleanly.
	invalidManifests := []string{
		`{}`,
		`{"version":2,"updatedAt":1795000000,"models":[{"provider":"openai","id":"gpt-5.4"}]}`,
		`{"version":1,"updatedAt":1795000000,"models":[{"provider":"local","id":"llama3"}]}`,
		`{"version":1,"updatedAt":1795000000,"models":[{"provider":"openai","id":"bad model id!"}]}`,
		`{"version":1,"updatedAt":1795000000,"models":[{"provider":"openai","id":"gpt-5.4","unknownField":1}]}`,
		`{"version":1,"updatedAt":1795000000,"models":[{"provider":"openai","id":"gpt-5.4","input":100,"cached":200,"output":200}]}`,
		`{"version":1,"updatedAt":1795000000,"models":[{"provider":"openai","id":"gpt-5.4","capabilities":["exec"]}]}`,
	}
	for _, raw := range invalidManifests {
		if _, err := providers.ParseAndValidateModelManifest([]byte(raw)); err == nil {
			t.Fatalf("expected ParseAndValidateModelManifest to fail on %s", raw)
		}
	}

	// Save a provider connection + thread turns using an unpriced custom model ID so we can test live overlay pricing & context.
	conn := saveTestConnection(t, s)
	thread, err := s.History.CreateThread(t.Context(), "operator", "Manifest Overlay Thread", conn.Ref, "gpt-5.4-preview")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.History.AppendMessage(t.Context(), AgentV2Message{
		ThreadID:     thread.ID,
		Role:         "assistant",
		Content:      "Done",
		Status:       "completed",
		Provider:     "openai",
		Model:        "gpt-5.4-preview",
		InputTokens:  1000000,
		CachedTokens: 0,
		OutputTokens: 1000000,
	}); err != nil {
		t.Fatal(err)
	}

	// Before manifest: custom model pricing is unknown, local remains unpriced.
	beforeUsage, err := s.AI.GetAgentV2Usage(t.Context(), "operator", 30)
	if err != nil {
		t.Fatal(err)
	}
	if beforeUsage.CostKnown {
		t.Fatalf("expected unknown cost before manifest for custom model, got %+v", beforeUsage)
	}

	// SSRF guard refuses http:// and loopback URLs on PUT /model-manifest.
	ssrfResp := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/agents/v2/model-manifest", ts.URL, token, csrf, `{"url":"http://127.0.0.1:8080/manifest.json"}`, "application/json")
	ssrfResp.Body.Close()
	if ssrfResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on SSRF URL import, got %d", ssrfResp.StatusCode)
	}

	// Valid remote URL import via mocked agentV2TransportOverride.
	manifestPayload := `{
		"version": 1,
		"updatedAt": 1795410000,
		"models": [
			{
				"provider": "openai",
				"id": "gpt-5.4-preview",
				"name": "GPT 5.4 Preview",
				"contextTokens": 5000,
				"outputTokens": 16384,
				"input": 2000000,
				"cached": 500000,
				"output": 8000000,
				"currency": "USD",
				"reasoning": "high",
				"capabilities": ["tools", "reasoning", "search"]
			}
		]
	}`
	s.agentV2TransportOverride = aiTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://models.fased.invalid/manifest.json" {
			t.Fatalf("unexpected manifest fetch URL: %s", r.URL.String())
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(manifestPayload)),
		}, nil
	})
	putResp := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/agents/v2/model-manifest", ts.URL, token, csrf, `{"url":"https://models.fased.invalid/manifest.json"}`, "application/json")
	defer putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(putResp.Body)
		t.Fatalf("expected 200 on manifest import, got %d: %s", putResp.StatusCode, raw)
	}
	var loadedStatus ModelManifestStatus
	if err := json.NewDecoder(putResp.Body).Decode(&loadedStatus); err != nil {
		t.Fatal(err)
	}
	if !loadedStatus.Loaded || loadedStatus.ModelCount != 1 || loadedStatus.Source != "https://models.fased.invalid/manifest.json" {
		t.Fatalf("unexpected loaded manifest status: %+v", loadedStatus)
	}

	// Usage calculation picks up overlay USD pricing ($2 + $8 = $10 = 10_000_000 microUSD).
	afterUsage, err := s.AI.GetAgentV2Usage(t.Context(), "operator", 30)
	if err != nil {
		t.Fatal(err)
	}
	if !afterUsage.CostKnown || afterUsage.EstimatedCostUS != 10000000 {
		t.Fatalf("expected manifest pricing 10000000 microUsd, got %+v", afterUsage)
	}

	// Catalog hook includes and enriches the manifest model.
	connAfter, err := s.AI.AIConnection(conn.Ref)
	if err != nil {
		t.Fatal(err)
	}
	foundManifestModel := false
	for _, m := range connAfter.Catalog.Models {
		if m.ID == "gpt-5.4-preview" {
			foundManifestModel = true
			if m.Name != "GPT 5.4 Preview" || m.Policy == nil || m.Policy.ContextTokens != 5000 {
				t.Fatalf("unexpected enriched manifest model in catalog: %+v", m)
			}
		}
	}
	if !foundManifestModel {
		t.Fatalf("expected gpt-5.4-preview in AIConnection catalog, got %+v", connAfter.Catalog.Models)
	}

	// Local models never receive fabricated costs even if a manifest exists.
	if cost, known := s.AI.EstimateCost("local", "gpt-5.4-preview", 1000, 0, 1000); known || cost != 0 {
		t.Fatalf("expected local model to stay unpriced, got %d %v", cost, known)
	}

	// Fresh Store handle opening same dir loads persisted model-manifest.json automatically.
	s2, err := OpenStore(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if !s2.AI.ModelManifestStatus(t.Context()).Loaded {
		t.Fatal("expected persisted model-manifest.json on reopened Store")
	}

	// DELETE clears manifest cleanly.
	delResp := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/agents/v2/model-manifest", ts.URL, token, csrf, "", "application/json")
	defer delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on manifest delete, got %d", delResp.StatusCode)
	}
	if s.AI.ModelManifestStatus(t.Context()).Loaded {
		t.Fatal("expected manifest cleared after DELETE")
	}
}

func checkOwnerMCPTools(t *testing.T, tools []any) map[string]bool {
	t.Helper()
	seen := make(map[string]bool, len(tools))
	for _, item := range tools {
		name := item.(map[string]any)["name"].(string)
		if seen[name] || agents.MCPReadTools[name] == agents.MCPDraftTools[name] {
			t.Fatalf("duplicate or unscoped MCP tool %q", name)
		}
		seen[name] = true
	}
	if len(seen) != len(agents.MCPReadTools)+len(agents.MCPDraftTools) {
		t.Fatalf("incomplete MCP tool set (%d)", len(seen))
	}
	for _, name := range []string{"draft_trade_order", "draft_live_trade_order", "draft_trade_modify", "draft_trade_cancel", "draft_kill_switch"} {
		if !seen[name] || !agents.MCPDraftTools[name] {
			t.Fatalf("missing draft scope for %q", name)
		}
	}
	return seen
}

func TestMCPSecurityToolsAndResources(t *testing.T) {
	t.Parallel()

	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// Unauthenticated request refused with 401.
	unauthResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/mcp", ts.URL, "", "", "", "application/json")
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated GET /api/v1/mcp, got %d", unauthResp.StatusCode)
	}

	// Authenticated GET discovery succeeds.
	discResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/mcp", ts.URL, token, "", "", "application/json")
	defer discResp.Body.Close()
	if discResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 GET /api/v1/mcp, got %d", discResp.StatusCode)
	}
	var disc struct {
		Name            string   `json:"name"`
		ProtocolVersion string   `json:"protocolVersion"`
		Scopes          []string `json:"scopes"`
		ToolCount       int      `json:"toolCount"`
		ResourceCount   int      `json:"resourceCount"`
	}
	if err := json.NewDecoder(discResp.Body).Decode(&disc); err != nil {
		t.Fatal(err)
	}
	if disc.Name != "fased-mcp" || disc.ProtocolVersion != agents.MCPProtocolVersion || disc.ToolCount != 74 || disc.ResourceCount != 14 || disc.ResourceCount != len(agents.Resources) {
		t.Fatalf("unexpected MCP discovery payload: %+v", disc)
	}

	// CSRF enforced for cookie/browser POST requests.
	badCSRF := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp", ts.URL, token, "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "application/json")
	badCSRF.Body.Close()
	if badCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 missing CSRF on browser-origin POST /api/v1/mcp, got %d", badCSRF.StatusCode)
	}

	// initialize & tools/list & resources/list work over JSON-RPC 2.0.
	callRPC := func(body string) (int, map[string]any) {
		resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp", ts.URL, token, csrf, body, "application/json")
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	code, initRPC := callRPC(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	if code != 200 || initRPC["result"] == nil {
		t.Fatalf("initialize failed: %d %+v", code, initRPC)
	}

	notifResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp", ts.URL, token, csrf, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, "application/json")
	notifResp.Body.Close()
	if notifResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 notifications/initialized, got %d", notifResp.StatusCode)
	}

	_, listRPC := callRPC(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	listResult := listRPC["result"].(map[string]any)
	rawTools := listResult["tools"].([]any)
	toolNames := checkOwnerMCPTools(t, rawTools)
	if len(toolNames) != disc.ToolCount {
		t.Fatal("discovery differs from tools/list")
	}
	for _, disallowed := range []string{"request_secret", "save_memory", "delegate_to_agent", "jev_evaluate"} {
		if toolNames[disallowed] {
			t.Fatalf("disallowed tool %s exposed by MCP tools/list", disallowed)
		}
	}
	for _, allowed := range []string{"workspace_status", "list_wallets", "draft_task", "draft_swap", "draft_strategy", "draft_lab_script", "draft_event_trigger", "save_desk_lesson", "sync_world_intel", "get_market_candles", "get_orderbook", "get_footprint", "get_macro_or_sec", "call_external_mcp_tool", "get_world_intel", "get_prediction_markets", "list_event_triggers", "list_notifications", "list_lab_scripts", "run_fasedscript_backtest", "run_four_gate_validation", "run_walk_forward", "run_monte_carlo", "list_desk_journal", "list_desk_lessons", "get_execution_status", "list_agent_vaults", "list_hub_packages", "draft_hub_install", "get_trade_state", "list_watchlists", "get_kill_switch_status", "draft_trade_order"} {
		if !toolNames[allowed] {
			t.Fatalf("expected tool %s missing from MCP tools/list", allowed)
		}
	}

	// Disallowed tools/call returns JSON-RPC invalid params (-32602).
	_, disallowedCall := callRPC(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"request_secret","arguments":{"kind":"provider_api_key","provider":"openai"}}}`)
	if disallowedCall["error"] == nil || int(disallowedCall["error"].(map[string]any)["code"].(float64)) != -32602 {
		t.Fatalf("expected -32602 for disallowed tool call, got %+v", disallowedCall)
	}

	// Allowed read & approval-gated draft tool calls succeed cleanly.
	_, wsCall := callRPC(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"workspace_status","arguments":{}}}`)
	if wsCall["result"] == nil || wsCall["result"].(map[string]any)["isError"] != false {
		t.Fatalf("workspace_status call failed: %+v", wsCall)
	}
	extractMCPPayload := func(rpcResp map[string]any, label string) map[string]any {
		t.Helper()
		resMap, ok := rpcResp["result"].(map[string]any)
		if !ok || resMap["isError"] != false {
			t.Fatalf("%s call failed: %+v", label, rpcResp)
		}
		items, ok := resMap["content"].([]any)
		if !ok || len(items) == 0 {
			t.Fatalf("%s missing content: %+v", label, rpcResp)
		}
		text, _ := items[0].(map[string]any)["text"].(string)
		var decoded map[string]any
		if err := json.Unmarshal([]byte(text), &decoded); err != nil {
			t.Fatalf("%s invalid JSON payload %q: %v", label, text, err)
		}
		return decoded
	}

	_, draftCall := callRPC(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"draft_task","arguments":{"name":"SOL watch","description":"Check SOL price","intervalSeconds":300}}}`)
	draftPayload := extractMCPPayload(draftCall, "draft_task")
	if draftPayload["status"] != "awaiting_approval" || draftPayload["executed"] != false || strings.TrimSpace(fmt.Sprint(draftPayload["approvalId"])) == "" {
		t.Fatalf("expected MCP draft_task awaiting_approval, got %+v", draftPayload)
	}

	_, lessonCall := callRPC(`{"jsonrpc":"2.0","id":51,"method":"tools/call","params":{"name":"save_desk_lesson","arguments":{"category":"risk","symbol":"BTC","rule":"Never chase extended breakouts above 3 ATR"}}}`)
	lessonPayload := extractMCPPayload(lessonCall, "save_desk_lesson")
	if lessonPayload["status"] != "awaiting_approval" || lessonPayload["executed"] != false {
		t.Fatalf("expected MCP save_desk_lesson awaiting_approval, got %+v", lessonPayload)
	}
	lessonApprovalID, _ := lessonPayload["approvalId"].(string)
	if lessonApprovalID == "" {
		t.Fatalf("missing approvalId for save_desk_lesson: %+v", lessonPayload)
	}
	if deskSvc, err := s.deskService(); err == nil {
		if lessons, err := deskSvc.ListLessons(t.Context(), 50); err == nil {
			for _, l := range lessons {
				if strings.Contains(l.Rule, "Never chase extended breakouts above 3 ATR") {
					t.Fatalf("MCP save_desk_lesson executed before owner approval: %+v", l)
				}
			}
		}
	}

	_, labCall := callRPC(`{"jsonrpc":"2.0","id":52,"method":"tools/call","params":{"name":"draft_lab_script","arguments":{"id":"mcp-ema-check","name":"MCP EMA Check","category":"trend","source":"const a = ema(close, 9); plot(\"EMA9\", a, \"accent\", \"overlay\");"}}}`)
	labPayload := extractMCPPayload(labCall, "draft_lab_script")
	if labPayload["status"] != "awaiting_approval" || labPayload["executed"] != false {
		t.Fatalf("expected MCP draft_lab_script awaiting_approval, got %+v", labPayload)
	}
	labApprovalID, _ := labPayload["approvalId"].(string)
	if labApprovalID == "" {
		t.Fatalf("missing approvalId for draft_lab_script: %+v", labPayload)
	}
	if qlSvc, err := s.quantLabService(); err == nil {
		if scripts, err := qlSvc.ListScripts(t.Context()); err == nil {
			for _, sc := range scripts {
				if sc.ID == "mcp-ema-check" {
					t.Fatalf("MCP draft_lab_script executed before owner approval: %+v", sc)
				}
			}
		}
	}

	if _, err := s.Turns.ResolveApproval(t.Context(), lessonApprovalID, "approve", "", nil, false, nil); err != nil {
		t.Fatalf("ResolveAgentV2ApprovalWithSecret(save_desk_lesson) failed: %v", err)
	}
	if _, err := s.Turns.ResolveApproval(t.Context(), labApprovalID, "approve", "", nil, false, nil); err != nil {
		t.Fatalf("ResolveAgentV2ApprovalWithSecret(draft_lab_script) failed: %v", err)
	}
	deskSvc, err := s.deskService()
	if err != nil {
		t.Fatalf("deskService failed: %v", err)
	}
	lessons, err := deskSvc.ListLessons(t.Context(), 50)
	if err != nil {
		t.Fatalf("ListLessons failed: %v", err)
	}
	foundLesson := false
	for _, l := range lessons {
		if strings.Contains(l.Rule, "Never chase extended breakouts above 3 ATR") {
			foundLesson = true
			break
		}
	}
	if !foundLesson {
		t.Fatalf("expected approved MCP save_desk_lesson to persist, got %+v", lessons)
	}
	qlSvc, err := s.quantLabService()
	if err != nil {
		t.Fatalf("quantLabService failed: %v", err)
	}
	scripts, err := qlSvc.ListScripts(t.Context())
	if err != nil {
		t.Fatalf("ListScripts failed: %v", err)
	}
	foundScript := false
	for _, sc := range scripts {
		if sc.ID == "mcp-ema-check" {
			foundScript = true
			break
		}
	}
	if !foundScript {
		t.Fatalf("expected approved MCP draft_lab_script to persist, got %+v", scripts)
	}

	// Seed a workspace memory + check fased://memories returns only non-draft memories!
	if _, err := s.Memory.CreateMemory(t.Context(), MemoryInput{
		Scope:   "workspace",
		Title:   "MCP Visible Rule",
		Content: "Always keep 30% stablecoins.",
		Source:  "user",
	}); err != nil {
		t.Fatal(err)
	}

	_, resCall := callRPC(`{"jsonrpc":"2.0","id":6,"method":"resources/read","params":{"uri":"fased://memories"}}`)
	resResult := resCall["result"].(map[string]any)
	contents := resResult["contents"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(contents, "MCP Visible Rule") || strings.Contains(contents, "task_draft") {
		t.Fatalf("unexpected fased://memories payload: %s", contents)
	}
}

func TestAgentV2GetThreadPaginationAndRemoteMCPBearer(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// 1. Thread pagination returns oldest-to-newest pages with hasMore & nextBeforeSeq.
	th, err := s.History.CreateThread(t.Context(), "wen-operator", "Long Thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		if _, err := s.History.AppendMessage(t.Context(), AgentV2Message{
			ThreadID: th.ID,
			Role:     "user",
			Content:  fmt.Sprintf("msg-%d", i),
			Status:   "completed",
		}); err != nil {
			t.Fatal(err)
		}
	}
	page1, err := s.History.GetThreadPage(t.Context(), th.ID, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !page1.HasMore || len(page1.Messages) != 2 || page1.Messages[0].Content != "msg-4" || page1.Messages[1].Content != "msg-5" || page1.NextBeforeSeq != page1.Messages[0].Seq || page1.Thread.MessageCount != 5 {
		t.Fatalf("unexpected page1: %+v", page1)
	}
	page2, err := s.History.GetThreadPage(t.Context(), th.ID, 2, page1.NextBeforeSeq)
	if err != nil {
		t.Fatal(err)
	}
	if !page2.HasMore || len(page2.Messages) != 2 || page2.Messages[0].Content != "msg-2" || page2.Messages[1].Content != "msg-3" {
		t.Fatalf("unexpected page2: %+v", page2)
	}
	page3, err := s.History.GetThreadPage(t.Context(), th.ID, 2, page2.NextBeforeSeq)
	if err != nil {
		t.Fatal(err)
	}
	if page3.HasMore || len(page3.Messages) != 1 || page3.Messages[0].Content != "msg-1" {
		t.Fatalf("unexpected page3: %+v", page3)
	}

	// 2. Owner-authenticated Remote HTTPS /api/v1/mcp REJECTS full owner session Bearer token
	// and requires a dedicated scoped fased_mcp_* token instead (Wave S-7).
	code, err := s.IssueClaimCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	token, err := s.Claim(t.Context(), code.Code, "owner-remote-mcp-pass")
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "https://remote.example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	h.instanceLocation = "remote"
	h.remoteProxyTrust = true
	h.remoteTransport = "domain"

	req := httptest.NewRequest(http.MethodPost, "https://remote.example.com/api/v1/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Host = "remote.example.com"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 rejecting full owner session Bearer on remote HTTPS /api/v1/mcp, got %d %s", w.Code, w.Body.String())
	}

	// Dedicated scoped fased_mcp_* token succeeds on remote HTTPS /api/v1/mcp.
	mcpRawTok, _, err := s.Tokens.CreateMCPToken(t.Context(), "remote-mcp-client", 0)
	if err != nil {
		t.Fatalf("CreateMCPToken: %v", err)
	}
	scopedReq := httptest.NewRequest(http.MethodPost, "https://remote.example.com/api/v1/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	scopedReq.Host = "remote.example.com"
	scopedReq.Header.Set("X-Forwarded-Proto", "https")
	scopedReq.Header.Set("Content-Type", "application/json")
	scopedReq.Header.Set("Authorization", "Bearer "+mcpRawTok)
	ws := httptest.NewRecorder()
	h.ServeHTTP(ws, scopedReq)
	if ws.Code != http.StatusOK || !strings.Contains(ws.Body.String(), `"result"`) {
		t.Fatalf("expected 200 remote scoped MCP ping, got %d %s", ws.Code, ws.Body.String())
	}

	// Browser-origin request using Bearer without CSRF must still be rejected.
	browserReq := httptest.NewRequest(http.MethodPost, "https://remote.example.com/api/v1/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"ping"}`))
	browserReq.Host = "remote.example.com"
	browserReq.Header.Set("X-Forwarded-Proto", "https")
	browserReq.Header.Set("Origin", "https://remote.example.com")
	browserReq.Header.Set("Content-Type", "application/json")
	browserReq.Header.Set("Authorization", "Bearer "+token)
	wb := httptest.NewRecorder()
	h.ServeHTTP(wb, browserReq)
	if wb.Code != http.StatusUnauthorized && wb.Code != http.StatusForbidden {
		t.Fatalf("expected browser-origin Bearer MCP without cookie/CSRF refused, got %d", wb.Code)
	}
}

func TestCopilotStrategyReview(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	q, err := s.quantLabService()
	if err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(`{"id":"review-ema","name":"EMA","source":"const a = ema(close, 9); plot(\"EMA9\", a, \"accent\", \"overlay\");"}`)
	in, err := parseScript(args)
	if err != nil {
		t.Fatal(err)
	}
	in.Source = strings.Replace(in.Source, "9", "8", 1)
	if _, err = q.SaveScript(ctx, in); err != nil {
		t.Fatal(err)
	}
	d, err := previewScript(ctx, s, "", args)
	if err != nil || !strings.Contains(d.PayloadJSON, "close, 8") {
		t.Fatalf("no prior strategy: %v %s", err, d.PayloadJSON)
	}
	in.Source = strings.Replace(in.Source, "8", "7", 1)
	if _, err = q.SaveScript(ctx, in); err != nil {
		t.Fatal(err)
	}
	if _, err = executeScript(ctx, s, "", json.RawMessage(d.PayloadJSON)); err == nil {
		t.Fatal("overwrote a revised strategy")
	}
	if _, err = previewScript(ctx, s, "", json.RawMessage(`{"id":"review-ema","name":"EMA","source":"invalid("}`)); err == nil {
		t.Fatal("invalid script passed preview")
	}
}

func TestCopilotOwnerConfirmation(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	price := 100.0
	barTime := s.now().Unix() - 60
	svc, err := trade.NewService(trade.Config{DataDir: s.dir, Now: s.now, MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
		return []marketdata.Candle{{Time: barTime, Open: price, High: price, Low: price, Close: price, Volume: 10}}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	s.tradeMu.Lock()
	s.tradeSvc = svc
	s.tradeMu.Unlock()
	th, err := s.History.CreateThread(ctx, "operator", "Paper test", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ap := createPendingApprovalFixture(t, s, th.ID, "draft_trade_order", json.RawMessage(`{"venue":"hyperliquid","symbol":"BTC","interval":"1m","strategy":"market","side":"buy","quantity":1}`))
	resolve := func(decision string) error {
		_, err := s.Turns.ResolveApproval(ctx, ap.ID, decision, "", nil, false, nil)
		return err
	}
	if resolve("") == nil {
		t.Fatal("empty confirmation")
	}
	price = 101
	if resolve("approve") == nil {
		t.Fatal("changed proposal")
	}
	ps, err := svc.ListPaperPositions(ctx, "open", 10)
	if err != nil || len(ps) != 0 {
		t.Fatal(ps, err)
	}
	price = 100
	if err = resolve("approve"); err != nil {
		t.Fatal(err)
	}
	ps, err = svc.ListPaperPositions(ctx, "open", 10)
	if err != nil || len(ps) != 1 || resolve("approve") == nil {
		t.Fatal(ps, err)
	}
}
