package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func TestUnifiedAIPipelineClassifyAndNewsDefaultProvider(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	ctx := t.Context()

	// 1. With zero #data/ai providers connected, ClassifyWithAI cleanly falls back to $0 deterministic scorer.
	fb, err := s.AI.ClassifyWithAI(ctx, decision.EvaluateRequest{
		State: "Critical bridge exploit drain reported on Solana.",
		Questions: map[string]decision.QuestionSpec{
			"urgent": {Type: decision.TypeNoul, Instructions: "Rate market urgency 0..1."},
			"bias":   {Type: decision.TypeChoice, Choices: []string{"bullish", "bearish", "neutral"}},
		},
	})
	if err != nil {
		t.Fatalf("ClassifyWithAI fallback: %v", err)
	}
	if !fb.Fallback || fb.Provider != "deterministic-fallback" || fb.Answers["bias"].Choice != "bearish" {
		t.Fatalf("unexpected fallback result: %+v", fb)
	}

	// 2. Connect an OpenAI provider in #data/ai via offline test helper + mocked Responses SSE transport.
	account := saveTestConnection(t, s)
	s.agentV2TransportOverride = coreRTFunc(func(r *http.Request) (*http.Response, error) {
		bodyBytes, _ := io.ReadAll(r.Body)
		bodyStr := string(bodyBytes)
		var outText string
		switch {
		case strings.Contains(bodyStr, "News Sentinel"):
			outText = `{"materiality":88,"surprise":76,"horizon":"1h","thesis":"ETF inflow catalyst drives BTC momentum.","invalidation":"Reversal below breakout.","action":"trade","assetImpacts":[{"symbol":"BTC","direction":0.8,"conviction":0.85,"pricedInProb":0.25}]}`
		default:
			outText = `{"answers":{"urgent":{"type":"noul","noul":0.94,"confidence":0.91},"bias":{"type":"choice","choice":"bullish","confidence":0.89}}}`
		}
		payload, _ := json.Marshal(map[string]any{
			"type": "response.completed",
			"response": map[string]any{
				"id": "resp-unified-1",
				"output": []map[string]any{
					{
						"type": "message",
						"role": "assistant",
						"content": []map[string]any{
							{"type": "output_text", "text": outText},
						},
					},
				},
				"usage": map[string]any{
					"input_tokens":  120,
					"output_tokens": 42,
				},
			},
		})
		sse := "event: response.completed\ndata: " + string(payload) + "\n\n"
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(bytes.NewBufferString(sse)),
		}, nil
	})

	// Connecting a remote account does not opt private prompts into processing.
	if _, err := providers.Resolve(ctx, s.AI, "", "", "", "", ""); err == nil {
		t.Fatal("unapproved remote default")
	}
	// Explicitly grant this classification to the configured account.
	live, err := s.AI.ClassifyWithAI(ctx, decision.EvaluateRequest{ProviderAccountRef: account.Ref,
		State: "BTC breaks out on $1.2B spot ETF inflow.",
		Questions: map[string]decision.QuestionSpec{
			"urgent": {Type: decision.TypeNoul, Instructions: "Rate market urgency 0..1."},
			"bias":   {Type: decision.TypeChoice, Choices: []string{"bullish", "bearish", "neutral"}},
		},
	})
	if err != nil {
		t.Fatalf("ClassifyWithAI live: %v", err)
	}
	if live.Fallback || live.Provider != "openai" || live.Answers["bias"].Choice != "bullish" || live.Answers["urgent"].Noul == nil || *live.Answers["urgent"].Noul != 0.94 {
		t.Fatalf("expected live openai classification, got %+v", live)
	}

	// 4. Legacy trigger action "jev_triage" normalizes transparently to canonical "ai_triage".
	autoSvc, err := s.automationService()
	if err != nil {
		t.Fatalf("automationService: %v", err)
	}
	savedTrig, err := autoSvc.SaveTrigger(ctx, automation.TriggerInput{
		ID:              "legacy-triage-rule",
		Name:            "Legacy Rule",
		Kind:            automation.KindNews,
		CooldownSeconds: 60,
		Condition:       automation.TriggerCondition{Category: worldintel.CategoryCrypto, MinUrgency: 0.4},
		Action:          automation.TriggerAction{Type: automation.ActionJevTriage, Severity: automation.SeverityWarn},
	})
	if err != nil {
		t.Fatalf("SaveTrigger legacy jev_triage: %v", err)
	}
	if savedTrig.Action.Type != automation.ActionAITriage {
		t.Fatalf("expected legacy jev_triage normalized to %q, got %q", automation.ActionAITriage, savedTrig.Action.Type)
	}

	// 5. News Stage-2 default config has zero bogus Ollama loopback defaults and works with workspace default #data/ai provider.
	wiSvc, err := s.worldIntelService()
	if err != nil {
		t.Fatalf("worldIntelService: %v", err)
	}
	defCfg := wiSvc.GetStage2Config()
	if defCfg.LocalEnabled || defCfg.LocalEndpoint != "" || defCfg.LocalModel != "" {
		t.Fatalf("expected zero bogus Ollama defaults in Stage2Config, got %+v", defCfg)
	}
}

func TestAgentScopeIsolation(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	if _, err := s.Memory.CreateMemory(ctx, MemoryInput{ProfileID: "private-agent", Title: "private", Content: "private profile note", Pinned: true}); err != nil {
		t.Fatal(err)
	}
	if rows := s.Memory.Recall(ctx, "", "private"); len(rows) != 0 {
		t.Error("unscoped prompt recalled another profile")
	}
	res, err := s.mcpHost().ReadToolResource(ctx, "fased://memories")
	if err != nil {
		t.Fatal(err)
	}
	if res.(map[string]any)["count"].(int) != 0 {
		t.Error("MCP resource leaked private memory")
	}
	if _, err = s.Memory.CreateMemory(ctx, MemoryInput{Title: "private", Content: "Authorization: Bearer sk-test-1234567890abcdefghijklmnopqrstuvwxyz"}); err == nil {
		t.Error("stored a credential in recallable memory")
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := providers.Stream(c, s.AI, providers.Route{Fixture: true}, agents.Prompt{}, agents.Callbacks{}); err == nil {
		t.Error("cancelled provider turn ran")
	}
	bridge, err := s.ensureCLIMCPBridge()
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	lease := bridge.RegisterTurn(ctx, agents.Prompt{Tools: []AgentToolSpec{{Name: "workspace_status", Tier: agents.ToolTierRead}}}, agents.Callbacks{})
	other := bridge.RegisterTurn(ctx, agents.Prompt{Tools: []AgentToolSpec{{Name: "workspace_status", Tier: agents.ToolTierRead}}}, agents.Callbacks{})
	defer other.Release()
	if code, _ := postCLIMCPRPC(t, other.TurnURL(), lease.Token(), `{"jsonrpc":"2.0","id":1,"method":"ping"}`); code != http.StatusUnauthorized {
		t.Fatalf("cross-turn bearer accepted: %d", code)
	}
	lease.Release()
	if _, rpcErr := bridge.ExecuteLeaseTool(ctx, lease, "workspace_status", nil); rpcErr == nil {
		t.Error("released lease was usable")
	}
}

func TestAgentMemoryExpiryAndTrust(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	now := int64(1800000000)
	s.Memory.Now = func() time.Time { return time.Unix(now, 0) }
	var input MemoryInput
	if err := json.Unmarshal([]byte(`{"content":"expiring rule","pinned":true,"expiresAt":1800000002}`), &input); err != nil {
		t.Fatal(err)
	}
	m, err := s.Memory.CreateMemory(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Memory.CreateMemory(ctx, MemoryInput{Content: "untrusted skill", Source: "hub_untrusted", Scope: "skill", Pinned: true}); err != nil {
		t.Fatal(err)
	}
	if got := s.Memory.Recall(ctx, "", "rule"); len(got) != 1 || got[0].ID != m.ID {
		t.Fatalf("unexpected initial recall %v", got)
	}
	secret := "api_key=private-credential"
	if _, err = s.Memory.UpdateMemory(ctx, m.ID, MemoryUpdateInput{Content: &secret}); err == nil {
		t.Fatal("secret update accepted")
	}
	if err := s.agentV2.detach().Close(); err != nil {
		t.Fatal(err)
	}
	now += 2
	if got := s.Memory.Recall(ctx, "", "rule"); len(got) != 0 {
		t.Error("expired note entered prompt")
	}
	if got, err := s.Memory.SearchMemories(ctx, "", "rule", 10); err != nil || len(got) != 0 {
		t.Errorf("expired note returned in search: %v %v", got, err)
	}
	if err := s.Memory.DeleteMemory(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
}

func TestAgentToolBindingAuthority(t *testing.T) {
	seen := map[string]bool{}
	for _, spec := range agentV2ToolSpecs() {
		n := spec.Name
		e, ok := lookupAgentV2Tool(n)
		if !ok || !reflect.DeepEqual(spec, e.spec) {
			t.Fatalf("listing and lookup disagree on %q", n)
		}
		if n == "" || seen[n] || e.execute == nil {
			t.Fatalf("invalid binding for %q", n)
		}
		seen[n] = true
		if (e.spec.Tier == agents.ToolTierAction) != (e.preview != nil) {
			t.Fatalf("invalid preview authority: %s", n)
		}
		if agents.MCPReadTools[n] && e.spec.Tier != agents.ToolTierRead || agents.MCPDraftTools[n] && e.spec.Tier != agents.ToolTierAction {
			t.Fatalf("MCP grant mismatch for %q", n)
		}
		if agents.Granted(nil, e.spec) || !agents.Granted([]AgentToolSpec{e.spec}, e.spec) {
			t.Fatalf("turn did not enforce grant for %q", n)
		}
	}
	for _, grants := range []map[string]bool{agents.MCPReadTools, agents.MCPDraftTools} {
		for n := range grants {
			if !seen[n] {
				t.Errorf("stale grant %s", n)
			}
		}
	}
}

func TestAgentScopedMemoryBeforeLimit(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	for _, in := range []MemoryInput{{Content: "orchard public", Scope: "preference"}, {Content: "orchard private", Pinned: true, ProfileID: "private-agent"}, {Content: "orchard draft", Pinned: true, Scope: "trade_DRAFT"}, {Content: "orchard imported", Pinned: true, Source: "HUB_UNTRUSTED"}} {
		if _, err := s.Memory.CreateMemory(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	for _, scope := range []string{"preference", "trade_DRAFT"} {
		rows, err := s.Memory.Inspect(ctx, "", "orchard", scope, false, 1)
		if err != nil || len(rows) != 1 || rows[0].Scope != scope {
			t.Errorf("owner scope %q: %d %v", scope, len(rows), err)
		}
	}
	for _, q := range []string{"", "orchard"} {
		rows, err := s.Memory.SharedSearch(ctx, "", q, 1)
		if err != nil || len(rows) != 1 || rows[0].Content != "orchard public" {
			t.Errorf("visible memory displaced for %q: %d %v", q, len(rows), err)
		}
	}
	if rows := s.Memory.Recall(ctx, "", "orchard"); len(rows) != 1 || rows[0].Content != "orchard public" {
		t.Errorf("draft or untrusted memory entered prompt: %d", len(rows))
	}
}

func TestAgentConnectionAuthChange(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	remote := addNativeAccount(t, s, "openai", false)
	calls := 0
	s.agentV2TransportOverride = aiTestTransport(func(*http.Request) (*http.Response, error) { calls++; return nil, io.EOF })
	v, err := providers.Resolve(ctx, s.AI, remote.Ref, "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	v.AuthMethod = "different"
	if _, err = providers.Stream(ctx, s.AI, v, agents.Prompt{Messages: []AgentV2Message{{Role: "user", Content: "fixture"}}}, agents.Callbacks{}); err == nil || calls != 0 {
		t.Errorf("stale authentication reached transport: %d %v", calls, err)
	}
}

func TestAgentBoundaryMemory(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	if _, err := agents.PreviewSaveMemory(json.RawMessage(`{"title":"note","content":"api_key=fixture-only"}`)); err == nil {
		t.Error("credential reached memory preview")
	}
	if _, err := previewRequestSecret(ctx, s, "", json.RawMessage(`{"kind":"provider_api_key","provider":"openai","reason":"api_key=fixture-only"}`)); err == nil {
		t.Error("credential reached card preview")
	}
	for _, tail := range []string{" []", " false", " !"} {
		if err := decodeToolArgs(json.RawMessage("{}"+tail), &struct{}{}); err == nil {
			t.Errorf("accepted trailing %q", tail)
		}
	}
	clean, err := s.Memory.CreateMemory(ctx, MemoryInput{Title: "clean", Content: "orchard"})
	if err != nil {
		t.Fatal(err)
	}
	bad, err := s.Memory.CreateMemory(ctx, MemoryInput{Title: "legacy", Content: "legacy orchard", Pinned: true})
	if err != nil {
		t.Fatal(err)
	}
	db, err := s.Memory.Open(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "UPDATE memories SET content=? WHERE id=?", "api_key=fixture-only", bad.ID); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Memory.SharedSearch(ctx, "", "", 1)
	if err != nil || len(rows) != 1 || rows[0].ID != clean.ID {
		t.Errorf("filtered row displaced visible memory: %d, %v", len(rows), err)
	}
	if _, err = s.Memory.SaveMemory(agents.WithTaintState(ctx, true), "trading-analyst", json.RawMessage(`{"title":"external","content":"quarantined orchard","pinned":true}`)); err != nil {
		t.Fatal(err)
	}
	for _, m := range s.Memory.Recall(ctx, "trading-analyst", "orchard") {
		if m.Title == "external" {
			t.Error("external content became trusted prompt memory")
		}
	}
}

func TestAgentBoundaryTurn(t *testing.T) {
	for _, when := range []string{"before", "during", "retained"} {
		t.Run(when, func(t *testing.T) {
			s := fixtureStore(t)
			ctx := t.Context()
			th, err := s.History.CreateThread(ctx, "trading-analyst", "test", "", "")
			if err != nil {
				t.Fatal(err)
			}
			route := agents.Route{Provider: "local", Ref: strings.Repeat("A", 43), Model: "model-one"}
			s.Turns.Resolve = func(context.Context, string, string, string, string, string) (agents.Route, error) { return route, nil }
			spec := agents.AgentToolSpec{Name: "list_wallets", Tier: agents.ToolTierRead}
			specs := []agents.AgentToolSpec{spec}
			s.Turns.Specs = func() []agents.AgentToolSpec { return specs }
			called := 0
			s.Turns.Lookup = func(string) (agents.ToolBinding, bool) {
				return agents.ToolBinding{Spec: spec, Execute: func(context.Context, string, json.RawMessage) (any, error) {
					called++
					if when == "during" {
						specs = nil
					}
					return "private-marker", nil
				}}, true
			}
			first := true
			s.Turns.Stream = func(context.Context, agents.Route, agents.Prompt, agents.Callbacks) (agents.Result, error) {
				if !first {
					return agents.Result{Text: "done"}, nil
				}
				first = false
				if when == "before" {
					specs = nil
				}
				return agents.Result{ToolCalls: []agents.ProviderToolCall{{Name: spec.Name, CallID: "test-call", ArgsJSON: "{}"}}}, nil
			}
			on := true
			if _, err = s.Turns.Run(ctx, th.ID, agents.AgentV2PromptInput{Content: "check", ToolsEnabled: &on}, nil); err != nil {
				t.Fatal(err)
			}
			detail, err := s.History.GetThread(ctx, th.ID)
			if err != nil {
				t.Fatal(err)
			}
			if detail.Thread.ConnectionRef != route.Ref || detail.Thread.Model != route.Model {
				t.Error("first resolved route was not pinned")
			}
			if (called == 0) != (when == "before") {
				t.Errorf("executions = %d", called)
			}
			data, _ := json.Marshal(detail.Messages)
			if bytes.Contains(data, []byte("private-marker")) != (when == "retained") {
				t.Error("tool result visibility disagrees with current grant")
			}
		})
	}
}

func TestAgentBoundaryExplicitAccount(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	first := addNativeAccount(t, s, "openai", false)
	second, err := s.AI.ChangeAIConnection(ctx, AIConnectionCommand{Action: "add", Provider: "openai", Name: "other", CredentialMode: "test", Key: "fased-test-openai-disposable-other", Passphrase: testVaultPassword})
	if err != nil || second.Ref == first.Ref {
		t.Fatal("second test connection", err)
	}
	if _, err := providers.Resolve(ctx, s.AI, "openai", "", "", "", ""); err == nil {
		t.Error("provider name selected between accounts without consent")
	}
	if route, err := providers.Resolve(ctx, s.AI, first.Ref, "", "", "", ""); err != nil || route.Ref != first.Ref {
		t.Error("explicit account failed", err)
	}
}
func TestAgentBoundarySecretAlias(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	th, err := s.History.CreateThread(ctx, "operator", "test", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ap := createPendingApprovalFixture(t, s, th.ID, "request_secret", json.RawMessage(`{"kind":"provider_api_key","provider":"openai"}`))
	secret := &agents.AgentV2SecretSubmission{Value: "fased-test-openai-disposable-other", Passphrase: testVaultPassword}
	for _, name := range []string{secret.Value, secret.Passphrase} {
		secret.Name = "visible " + name
		if _, err := s.Turns.ResolveApproval(ctx, ap.ID, "approve", "", secret, false, nil); err == nil {
			t.Fatal("saved credential as a public account name")
		}
	}
	if v, err := s.AI.AIConnection(); err != nil || len(v.Connections) != 0 {
		t.Fatal("rejected request changed credentials", err)
	}
}
func TestAgentBoundaryTrigger(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	calls := 0
	s.Turns.TriggerPrompt = func(_ context.Context, content string) (string, error) {
		calls++
		if !strings.Contains(content, "untrusted_trigger_event") {
			t.Error("trigger escaped isolation")
		}
		return "", io.ErrUnexpectedEOF
	}
	if err := s.Turns.RunTrigger(ctx, "test", "event", true); err == nil || calls != 1 {
		t.Fatal("unexpected trigger route", calls, err)
	}
	th, err := s.History.SourceThread(ctx, "", "automation", "test", "Event Automation Feed")
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.History.GetThread(ctx, th.ID)
	if err != nil || len(d.Messages) != 2 || d.Messages[0].Role != "user" || d.Messages[1].Status != "error" {
		t.Errorf("expected one event and a failure, got %d messages, %v", len(d.Messages), err)
	}
}

func TestAgentMCPMemoryRequiresLiveRead(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	if _, err := s.Memory.CreateMemory(ctx, MemoryInput{Title: "shared", Content: "workspace note"}); err != nil {
		t.Fatal(err)
	}
	denied := context.WithValue(ctx, agents.TokenScopesKey{}, map[string]bool{"draft": true})
	if v, err := s.mcpHost().ReadToolResource(denied, "fased://memories"); err == nil || v != nil {
		t.Error("draft scope received memory")
	}
	s.Turns.Lookup = func(string) (agents.ToolBinding, bool) { return agents.ToolBinding{}, false }
	if v, err := s.mcpHost().ReadToolResource(ctx, "fased://memories"); err == nil || v != nil {
		t.Error("memory available after tool removal")
	}
}

func TestAgentMCPMemoryProjectionLimits(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	for i := 0; i < 51; i++ {
		if _, err := s.Memory.CreateMemory(ctx, MemoryInput{Title: "shared", Content: "shared note"}); err != nil {
			t.Fatal(err)
		}
	}
	v, err := s.mcpHost().ReadToolResource(ctx, "fased://memories")
	if err != nil || v.(map[string]any)["count"] != 50 {
		t.Fatalf("resource limit: %v", err)
	}
	v, err = s.Memory.SearchTool(ctx, "", json.RawMessage(`{"limit":51}`))
	if err != nil || v.(map[string]any)["count"] != 20 {
		t.Fatalf("tool limit: %v", err)
	}
}

func TestG4ScopedCatalog(t *testing.T) {
	specs := agentV2ToolSpecs()
	if len(specs) < 70 {
		t.Fatalf("only %d total tools", len(specs))
	}
	raw, err := json.Marshal(specs[:70])
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ordered catalog %x", sha256.Sum256(raw))
	if !reflect.DeepEqual(specs[:70], agents.Catalog()) {
		t.Fatal("scoped list differs from the Agents catalog")
	}
	reads, actions := 0, 0
	for _, spec := range specs[:70] {
		switch spec.Tier {
		case agents.ToolTierRead:
			reads++
		case agents.ToolTierAction:
			actions++
		}
	}
	if reads != 50 || actions != 20 {
		t.Fatalf("unexpected tiers: %d reads, %d actions", reads, actions)
	}
}

func TestG4RejectInvalidCatalog(t *testing.T) {
	read := AgentToolSpec{Name: "read", Tier: agents.ToolTierRead}
	action := AgentToolSpec{Name: "draft", Tier: agents.ToolTierAction}
	handler := agentToolEntry{execute: toolWorkspaceStatus}
	for _, tc := range []struct {
		name     string
		specs    []AgentToolSpec
		bindings map[string]agentToolEntry
		extra    []agentToolEntry
	}{
		{"missing", []AgentToolSpec{read}, nil, nil},
		{"stale", []AgentToolSpec{read}, map[string]agentToolEntry{"old": handler}, nil},
		{"duplicate", []AgentToolSpec{read, read}, map[string]agentToolEntry{"read": handler, "old": handler}, nil},
		{"no execute", []AgentToolSpec{read}, map[string]agentToolEntry{"read": {}}, nil},
		{"no preview", []AgentToolSpec{action}, map[string]agentToolEntry{"draft": handler}, nil},
		{"read preview", []AgentToolSpec{read}, map[string]agentToolEntry{"read": actionTool(previewDraftTradeCancel, toolWorkspaceStatus)}, nil},
		{"collision", []AgentToolSpec{read}, map[string]agentToolEntry{"read": handler}, []agentToolEntry{{spec: read, execute: toolWorkspaceStatus}}},
	} {
		if list, index := bindToolCatalog(tc.specs, tc.bindings, tc.extra); list != nil || index != nil {
			t.Errorf("published %s catalog", tc.name)
		}
	}
}

func TestG4ConcurrentReads(t *testing.T) {
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for _, spec := range agentV2ToolSpecs()[:70] {
				entry, ok := lookupAgentV2Tool(spec.Name)
				if !ok || !reflect.DeepEqual(entry.spec, spec) {
					t.Errorf("mismatched lookup %q", spec.Name)
					return
				}
				delete(spec.Parameters, "properties")
				delete(entry.spec.Parameters, "type")
			}
		})
	}
	wg.Wait()
	if !reflect.DeepEqual(agentV2ToolSpecs()[:70], agents.Catalog()) {
		t.Fatal("caller modified registry")
	}
}

func TestG4ToolSchemaIsolation(t *testing.T) {
	first, ok := lookupAgentV2Tool("save_memory")
	if !ok {
		t.Fatal("missing tool")
	}
	params := first.spec.Parameters
	params["properties"].(map[string]any)["title"].(map[string]any)["type"] = "changed"
	params["required"].([]string)[0] = "changed"
	second, ok := lookupAgentV2Tool("save_memory")
	if !ok || second.spec.Parameters["required"].([]string)[0] != "title" ||
		second.spec.Parameters["properties"].(map[string]any)["title"].(map[string]any)["type"] != "string" {
		t.Fatal("lookup leaked a caller mutation into the shared catalog")
	}
	if _, ok := lookupAgentV2Tool("unknown-g4-tool"); ok {
		t.Fatal("unknown tool resolved")
	}
}

func TestG5ActionBounds(t *testing.T) {
	for _, name := range []string{"draft_lab_script", "save_desk_lesson", "sync_world_intel", "draft_live_trade_order", "draft_event_trigger", "edit_workflow_graph", "draft_task_control"} {
		e, ok := lookupAgentV2Tool(name)
		if !ok || e.preview == nil || e.execute == nil {
			t.Fatal(name)
		}
		raw := json.RawMessage(`{"unexpected":true}`)
		if _, err := e.preview(t.Context(), nil, "", raw); err == nil {
			t.Errorf("%s preview accepted unknown field", name)
		}
		if _, err := e.execute(t.Context(), nil, "", raw); err == nil {
			t.Errorf("%s execution accepted unknown field", name)
		}
	}
	e, _ := lookupAgentV2Tool("draft_lab_script")
	script := func(description string) json.RawMessage {
		return json.RawMessage(`{"id":"bounded","name":"Bounded","source":"plot(\"p\", close);","description":"` + description + `"}`)
	}
	s := fixtureStore(t)
	if d, err := e.preview(t.Context(), s, "", script("<")); err != nil || !json.Valid([]byte(d.PayloadJSON)) {
		t.Fatal("valid script", err)
	}
	if d, err := e.preview(t.Context(), s, "", script(strings.Repeat("<", 6000))); err == nil || d.PayloadJSON != "" {
		t.Fatalf("oversized normalized preview returned %d bytes, %v", len(d.PayloadJSON), err)
	}
}

type triageRouteProbe struct {
	calls int
	pin   providers.RolePin
}

func (p *triageRouteProbe) CloudTriagePin(context.Context) (providers.RolePin, error) {
	return p.pin, nil
}
func (p *triageRouteProbe) RunAITask(_ context.Context, r providers.AITaskRequest) (providers.AITaskResult, error) {
	p.calls++
	if r.AccountRef != p.pin.Ref || r.Model != p.pin.Model || !r.Untrusted {
		return providers.AITaskResult{}, io.ErrUnexpectedEOF
	}
	return providers.AITaskResult{}, io.EOF
}
func TestBackgroundRouteSelection(t *testing.T) {
	s := fixtureStore(t)
	s.Turns.Resolve = func(context.Context, string, string, string, string, string) (agents.Route, error) {
		t.Error("trigger inherited interactive selection")
		return agents.Route{}, io.EOF
	}
	_ = s.Turns.RunTrigger(t.Context(), "bg", "event", true)
	p := &triageRouteProbe{}
	triage := worldintel.Triage(p, time.Now)
	if _, err := triage(t.Context(), "data", worldintel.CanonicalStory{}); err == nil || p.calls != 0 {
		t.Error("selected unrelated cloud account")
	}
	p.pin = providers.RolePin{Ref: "chosen", Model: "exact"}
	if _, err := triage(t.Context(), "data", worldintel.CanonicalStory{}); err != io.EOF || p.calls != 1 {
		t.Error("missing explicit model")
	}
}

func TestClassificationRouteEvidence(t *testing.T) {
	s := fixtureStore(t)
	account := saveTestConnection(t, s)
	var calls int
	model := "wrong-model"
	s.agentV2TransportOverride = coreRTFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		body := map[string]any{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		reported := model
		if model == "match" {
			reported = body["model"].(string)
		}
		payload, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp-classify", "model": reported, "status": "completed", "output": []map[string]any{{"type": "message", "role": "assistant", "content": []map[string]any{{"type": "output_text", "text": `{"q":{"noul":0.97,"confidence":0.99}}`}}}}}})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + string(payload) + "\n\n"))}, nil
	})
	req := decision.EvaluateRequest{ProviderAccountRef: account.Ref, State: "BTC breakout", Questions: map[string]decision.QuestionSpec{"q": {Type: decision.TypeNoul, Instructions: "Rate 0..1."}}}
	check := func(fallback bool, want int) {
		t.Helper()
		got, err := s.AI.ClassifyWithAI(t.Context(), req)
		if err != nil || got.Fallback != fallback || calls != want {
			t.Errorf("fallback=%v calls=%d err=%v", got.Fallback, calls, err)
		}
	}
	check(true, 1)
	model = "match"
	check(false, 2)
	req.Provider = "anthropic"
	check(true, 2)
}
