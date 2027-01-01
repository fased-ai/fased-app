package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestPR5D4_HyperliquidRoundTripsAndCloseShortNetPnL(t *testing.T) {
	nowMs := int64(1735000000000)
	fills := []hyperliquid.UserFill{
		// Short ETH entry @ 3000 with 1.20 entry fee (should NOT emit a flat entry row).
		{Coin: "ETH", Side: "A", Dir: "Open Short", Px: "3000", Sz: "1.0", FeeToken: "USDC", Fee: "1.20", ClosedPnl: "0", Time: 1735000001000, Oid: 101, Tid: 101},
		// Short ETH close @ 2900 with -0.30 maker rebate -> ClosedPnl 100 - (1.20 + (-0.30)) = 99.10 net PnL.
		// Side MUST reflect closed position direction ("SELL" short), NOT Buy fill direction.
		{Coin: "ETH", Side: "B", Dir: "Close Short", Px: "2900", Sz: "1.0", FeeToken: "USDC", Fee: "-0.30", ClosedPnl: "100.0", Time: 1735000010000, Oid: 102, Tid: 102},
		// Long SOL entry + Flip Long > Short: 2.0 closed + 1.0 remains short, then closed short.
		{Coin: "SOL", Side: "B", Dir: "Open Long", Px: "150", Sz: "2.0", FeeToken: "USDC", Fee: "0.40", ClosedPnl: "0", Time: 1735000020000, Oid: 201, Tid: 201},
		{Coin: "SOL", Side: "A", Dir: "Long > Short", Px: "160", Sz: "3.0", FeeToken: "USDC", Fee: "0.90", ClosedPnl: "20.0", Time: 1735000030000, Oid: 202, Tid: 202},
		{Coin: "SOL", Side: "B", Dir: "Close Short", Px: "165", Sz: "1.0", FeeToken: "USDC", Fee: "0.20", ClosedPnl: "-5.0", Time: 1735000040000, Oid: 203, Tid: 203},
	}

	entries := desk.MatchHyperliquidRoundTrips("venue_hl_1", "mainnet", tradeexec.HyperliquidJournal(fills, nil, nowMs))
	if len(entries) != 3 {
		t.Fatalf("expected 3 closed round-trips (no open-only rows), got %d: %+v", len(entries), entries)
	}

	eth := entries[0]
	if eth.Symbol != "ETH" || eth.Side != "SELL" {
		t.Fatalf("expected Close Short side=SELL, got symbol=%s side=%s", eth.Symbol, eth.Side)
	}
	if eth.EntryPrice != 3000 || eth.ExitPrice != 2900 {
		t.Fatalf("expected entry=3000 exit=2900, got entry=%v exit=%v", eth.EntryPrice, eth.ExitPrice)
	}
	if eth.FeeUSD != 0.9 {
		t.Fatalf("expected signed fee=0.90 (1.20 - 0.30 rebate), got %v", eth.FeeUSD)
	}
	if eth.PnLUSD != 99.1 {
		t.Fatalf("expected fee-adjusted Net PnL=99.10, got %v", eth.PnLUSD)
	}

	solFlip := entries[1]
	if solFlip.Symbol != "SOL" || solFlip.Side != "BUY" || solFlip.Quantity != 2.0 {
		t.Fatalf("expected SOL Long flip close qty=2 BUY, got %+v", solFlip)
	}
	if solFlip.FeeUSD != 1.0 || solFlip.PnLUSD != 19.0 {
		t.Fatalf("expected SOL Long flip allocated fee=1.0 netPnl=19.0, got fee=%v pnl=%v", solFlip.FeeUSD, solFlip.PnLUSD)
	}

	solShort := entries[2]
	if solShort.Side != "SELL" || solShort.EntryPrice != 160 || solShort.ExitPrice != 165 {
		t.Fatalf("expected remaining flipped short entry=160 exit=165 side=SELL, got %+v", solShort)
	}
	if solShort.FeeUSD != 0.5 || solShort.PnLUSD != -5.5 {
		t.Fatalf("expected SOL short fee=0.50 netPnl=-5.50, got fee=%v pnl=%v", solShort.FeeUSD, solShort.PnLUSD)
	}
}

func TestPR5D4_ToolRegistryAndSecurityInvariants(t *testing.T) {
	s := fixtureStore(t)

	// Verify all 9 PR 5D.4 tools exist with expected tiers + untrusted / Telegram approval rules.
	expectedRead := []string{"optimize_strategy", "analyze_journal", "get_sol_token_safety"}
	expectedAction := []string{
		"draft_live_trade_order",
		"draft_trade_modify",
		"draft_trade_cancel",
		"draft_position_close",
		"draft_hl_leverage",
		"edit_workflow_graph",
	}
	for _, name := range expectedRead {
		e, ok := lookupAgentV2Tool(name)
		if !ok || e.spec.Tier != agents.ToolTierRead {
			t.Fatalf("expected read tool %s in registry, ok=%v tier=%q", name, ok, e.spec.Tier)
		}
		if !agents.MCPReadTools[name] {
			t.Fatalf("expected %s in mcpReadTools", name)
		}
	}
	for _, name := range expectedAction {
		e, ok := lookupAgentV2Tool(name)
		if !ok || e.spec.Tier != agents.ToolTierAction || e.preview == nil || e.execute == nil {
			t.Fatalf("expected action tool %s with preview+execute, ok=%v tier=%q", name, ok, e.spec.Tier)
		}
		if !agents.MCPDraftTools[name] {
			t.Fatalf("expected %s in mcpDraftTools", name)
		}
		if agents.AllowTelegramButtonsForApproval(name, `{}`, false) {
			t.Fatalf("expected allowTelegramButtonsForApproval(%q)=false (no 1-tap Telegram shortcut)", name)
		}
	}
	if !agents.IsUntrustedExternalTool("get_sol_token_safety") {
		t.Fatal("expected get_sol_token_safety to mark turns tainted via isUntrustedExternalTool")
	}

	// Execute optimize_strategy (fixture candles + built-in script).
	ql, err := s.quantLabService()
	if err != nil {
		t.Fatal(err)
	}
	scripts, err := ql.ListScripts(t.Context())
	if err != nil || len(scripts) == 0 {
		t.Fatalf("ListScripts: len=%d err=%v", len(scripts), err)
	}
	stratID := scripts[0].ID
	for _, sc := range scripts {
		if strings.Contains(strings.ToLower(sc.Source), "strategy.entry") {
			stratID = sc.ID
			break
		}
	}
	optEntry, _ := lookupAgentV2Tool("optimize_strategy")
	if _, err := optEntry.execute(t.Context(), s, "", json.RawMessage(`{"scriptId":"`+stratID+`","objective":"sharpe","venue":"hyperliquid","symbol":"BTC","interval":"1h","limit":180}`)); err != nil {
		t.Fatalf("optimize_strategy failed: %v", err)
	}

	// Execute analyze_journal.
	anEntry, _ := lookupAgentV2Tool("analyze_journal")
	if _, err := anEntry.execute(t.Context(), s, "", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("analyze_journal failed: %v", err)
	}

	// Execute get_sol_token_safety on wrapped SOL mint in fixture mode.
	solEntry, _ := lookupAgentV2Tool("get_sol_token_safety")
	if _, err := solEntry.execute(t.Context(), s, "", json.RawMessage(`{"mint":"So11111111111111111111111111111111111111112"}`)); err != nil {
		t.Fatalf("get_sol_token_safety failed: %v", err)
	}

	// Preview draft_live_trade_order must reject paper/empty accountId.
	liveEntry, _ := lookupAgentV2Tool("draft_live_trade_order")
	if _, err := liveEntry.preview(t.Context(), s, "", json.RawMessage(`{"venue":"hyperliquid","accountId":"paper","symbol":"BTC","side":"buy","quantity":0.01}`)); err == nil {
		t.Fatal("expected draft_live_trade_order to reject paper accountId")
	}
	eligibilityFeed(t, s, true)
	eligibilityVenue(t, s, true)
	enableFixtureAgent(t, s)
	args := json.RawMessage(`{"venue":"hyperliquid","accountId":"venue:hl-main","symbol":"BTC","side":"buy","quantity":0.01,"entryPrice":65000}`)
	if _, err := liveEntry.preview(t.Context(), s, "", args); err == nil {
		t.Fatal("unnamed agent admitted")
	}
	draft, err := liveEntry.preview(t.Context(), s, "review-agent", args)
	if err != nil {
		t.Fatal(err)
	}
	var reviewed reviewedAgentOrder
	if err := decodeToolArgs(json.RawMessage(draft.PayloadJSON), &reviewed); err != nil || reviewed.AgentID != "review-agent" || reviewed.AccountPolicy == "" {
		t.Fatal("missing reviewed actor or policy", err)
	}
	if _, err := liveEntry.execute(t.Context(), s, "different-agent", json.RawMessage(draft.PayloadJSON)); err == nil {
		t.Fatal("another agent reused approval")
	}
	reviewed.AccountPolicy = "changed"
	changed, _ := json.Marshal(reviewed)
	if _, err := liveEntry.execute(t.Context(), s, "review-agent", changed); err == nil {
		t.Fatal("changed policy accepted")
	}

	// Open a paper position and close it via draft_position_close.
	tsvc, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tsvc.SubmitOrder(t.Context(), trade.OrderRequest{
		Venue:    "hyperliquid",
		Symbol:   "BTC",
		Strategy: trade.StrategyMarket,
		Side:     trade.SideBuy,
		Quantity: 0.05,
	}); err != nil {
		t.Fatalf("SubmitOrder paper: %v", err)
	}
	closeEntry, _ := lookupAgentV2Tool("draft_position_close")
	if _, err := closeEntry.preview(t.Context(), s, "", json.RawMessage(`{"symbol":"BTC"}`)); err != nil {
		t.Fatalf("draft_position_close preview: %v", err)
	}
	if _, err := closeEntry.execute(t.Context(), s, "", json.RawMessage(`{"symbol":"BTC"}`)); err != nil {
		t.Fatalf("draft_position_close execute: %v", err)
	}

	// Edit a Universal Task DAG graph via edit_workflow_graph.
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	createdTask, err := eng.Store().CreateTask(t.Context(), tasks.Task{
		Name:           "PR5D4 Graph Test",
		GoalDomain:     tasks.GoalCustom,
		ScheduleKind:   tasks.ScheduleCron,
		ScheduleSpec:   tasks.ScheduleSpec{CronExpr: "*/15 * * * *"},
		ApprovalPolicy: tasks.ApprovalManual,
	})
	if err != nil {
		t.Fatal(err)
	}
	graphArgs := `{"taskId":"` + createdTask.ID + `","note":"connect candle to threshold","graph":{"version":1,"nodes":[{"id":"n1","kind":"trigger","subtype":"cron","label":"Tick","x":10,"y":10},{"id":"n2","kind":"notify","subtype":"notify_alert","label":"Ping","x":200,"y":10}],"edges":[{"id":"e1","source":"n1","target":"n2","condition":"always"}],"viewport":{"x":0,"y":0,"zoom":1}}}`
	wfEntry, _ := lookupAgentV2Tool("edit_workflow_graph")
	review, err := wfEntry.preview(t.Context(), s, "", json.RawMessage(graphArgs))
	if err != nil {
		t.Fatalf("edit_workflow_graph preview: %v", err)
	}
	if _, err := wfEntry.execute(t.Context(), s, "", json.RawMessage(review.PayloadJSON)); err != nil {
		t.Fatalf("edit_workflow_graph execute: %v", err)
	}
	reloadedTask, err := eng.Store().GetTask(t.Context(), createdTask.ID)
	if err != nil || reloadedTask.WorkflowGraph == nil || len(reloadedTask.WorkflowGraph.Nodes) != 2 {
		t.Fatalf("expected updated WorkflowGraph persisted on task, got %+v err=%v", reloadedTask.WorkflowGraph, err)
	}
}

func TestPR5D4_AgentV2VisionValidationAndProviders(t *testing.T) {
	tinyPNG := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"))
	// Validation checks.
	if _, err := agents.ValidateImages([]AgentV2ImageAttachment{
		{MediaType: "image/svg+xml", Data: tinyPNG},
	}); err == nil {
		t.Fatal("expected SVG MIME to be rejected")
	}
	if _, err := agents.ValidateImages([]AgentV2ImageAttachment{
		{MediaType: "image/png", Data: tinyPNG},
		{MediaType: "image/png", Data: tinyPNG},
		{MediaType: "image/png", Data: tinyPNG},
	}); err == nil {
		t.Fatal("expected >2 images to be rejected")
	}
	oversized := base64.StdEncoding.EncodeToString(make([]byte, 1600*1024))
	if _, err := agents.ValidateImages([]AgentV2ImageAttachment{
		{MediaType: "image/png", Data: oversized},
	}); err == nil {
		t.Fatal("expected >1.5 MiB image to be rejected")
	}
	imgs, err := agents.ValidateImages([]AgentV2ImageAttachment{
		{MediaType: "", Data: "data:image/png;base64," + tinyPNG, Label: "BTC 1h"},
	})
	if err != nil || len(imgs) != 1 || imgs[0].MediaType != "image/png" || imgs[0].Data != tinyPNG {
		t.Fatalf("expected normalized PNG attachment, got imgs=%+v err=%v", imgs, err)
	}

	// Verify Responses API serialization attaches image_url ONLY to final user message.
	var respPayload map[string]any
	respClient := &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &respPayload)
		sse := "event: response.output_text.delta\ndata: {\"delta\":\"ok\"}\n\nevent: response.completed\ndata: {\"response\":{\"id\":\"r1\",\"usage\":{\"input_tokens\":5,\"output_tokens\":1}}}\n\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})}
	prompt := agents.Prompt{
		Instructions: "Analyze chart.",
		Messages: []AgentV2Message{
			{Role: "user", Content: "First question"},
			{Role: "assistant", Content: "First reply"},
			{Role: "user", Content: "Inspect this chart"},
		},
		CurrentTurnImages: imgs,
	}
	if _, err := providers.CallResponsesV2(t.Context(), respClient, providers.Route{Provider: "openai", Model: "gpt-4.1"}, prompt, agents.Callbacks{}); err != nil {
		t.Fatalf("callResponsesV2 failed: %v", err)
	}
	rawResp, _ := json.Marshal(respPayload)
	if !bytes.Contains(rawResp, []byte(`"input_image"`)) || !bytes.Contains(rawResp, []byte(tinyPNG)) {
		t.Fatalf("expected input_image payload in Responses API request: %s", string(rawResp))
	}

	// Verify Anthropic serialization.
	var antPayload map[string]any
	antClient := &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &antPayload)
		sse := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":5}}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":1}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})}
	if _, err := providers.CallAnthropicV2(t.Context(), antClient, providers.Route{Provider: "anthropic", Model: "claude-sonnet-4-5"}, prompt, agents.Callbacks{}); err != nil {
		t.Fatalf("callAnthropicV2 failed: %v", err)
	}
	rawAnt, _ := json.Marshal(antPayload)
	if !bytes.Contains(rawAnt, []byte(`"type":"image"`)) || !bytes.Contains(rawAnt, []byte(tinyPNG)) {
		t.Fatalf("expected Anthropic image block in request: %s", string(rawAnt))
	}

	// Verify OpenAI-compatible (xAI / Gemini compat) serialization.
	var compatPayload map[string]any
	compatClient := &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &compatPayload)
		sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})}
	if _, err := providers.CallCompatibleV2(t.Context(), compatClient, providers.Route{Provider: "xai", Model: "grok-3"}, prompt, agents.Callbacks{}); err != nil {
		t.Fatalf("callCompatibleV2 failed: %v", err)
	}
	rawCompat, _ := json.Marshal(compatPayload)
	if !bytes.Contains(rawCompat, []byte(`"image_url"`)) || !bytes.Contains(rawCompat, []byte(tinyPNG)) {
		t.Fatalf("expected Compatible image_url block in request: %s", string(rawCompat))
	}

	// Verify CLI prompt degrades gracefully with vision note.
	_, cliConv := providers.FormatCLIPrompt(prompt)
	if !strings.Contains(cliConv, "Vision note: 1 chart screenshot(s)") {
		t.Fatalf("expected CLI vision fallback note, got %q", cliConv)
	}

	// Verify end-to-end fixture turn accepts transient image without persisting base64 into thread messages.
	s := fixtureStore(t)
	th, err := s.History.CreateThread(t.Context(), "trading-analyst", "Vision Copilot", "", "")
	if err != nil {
		t.Fatal(err)
	}
	runRes, err := s.Turns.Run(t.Context(), th.ID, AgentV2PromptInput{
		Content: "Analyze the attached BTC chart.",
		Images: []AgentV2ImageAttachment{{
			MediaType: "image/png",
			Data:      "data:image/png;base64," + tinyPNG,
			Label:     "BTC 1h",
		}},
	}, nil)
	if err != nil {
		t.Fatalf("RunAgentV2Turn with image failed: %v", err)
	}
	if runRes.LastMessage == nil || !strings.Contains(runRes.LastMessage.Content, "1 chart screenshot") {
		t.Fatalf("expected fixture vision acknowledgement, got %+v", runRes.LastMessage)
	}
	if slices.ContainsFunc(runRes.Messages, func(m AgentV2Message) bool {
		return strings.Contains(m.Content, tinyPNG)
	}) {
		t.Fatal("expected base64 PNG NOT to be persisted into persisted thread messages")
	}

	_ = context.Background()
}
