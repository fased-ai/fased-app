package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/quantlab"
)

type agentToolEntry struct {
	spec    AgentToolSpec
	preview func(ctx context.Context, s *Store, profileID string, rawArgs json.RawMessage) (agents.Draft, error)
	execute func(ctx context.Context, s *Store, profileID string, rawArgs json.RawMessage) (any, error)
}

func agentV2ToolRegistry() []agentToolEntry {
	bindings := map[string]agentToolEntry{
		"workspace_status":             {execute: toolWorkspaceStatus},
		"list_wallets":                 {execute: toolListWallets},
		"get_wallet_balances":          {execute: toolGetWalletBalances},
		"get_portfolio_summary":        {execute: toolGetPortfolioSummary},
		"web_search":                   {execute: publicRead(agents.PublicTools.WebSearch)},
		"fetch_web_page":               {execute: publicRead(agents.PublicTools.FetchWebPage)},
		"get_token_price":              {execute: publicRead(agents.PublicTools.GetTokenPrice)},
		"get_swap_quote":               {execute: publicRead(agents.PublicTools.GetSwapQuote)},
		"list_tasks":                   {execute: toolListTasks},
		"search_memories":              {execute: toolSearchMemories},
		"search_news":                  {execute: toolSearchNews},
		"list_strategies":              {execute: toolListStrategies},
		"get_market_candles":           {execute: toolGetMarketCandles},
		"get_orderbook":                {execute: toolGetOrderBook},
		"get_footprint":                {execute: toolGetFootprint},
		"get_macro_or_sec":             {execute: toolGetMacroOrSEC},
		"get_market_points":            {execute: toolGetMarketPoints},
		"get_cross_exchange_composite": {execute: toolGetCrossExchangeComposite},
		"get_orderbook_heatmap":        {execute: toolGetOrderbookHeatmap},
		"get_tpo_profile":              {execute: toolGetTPOProfile},
		"get_recorder_status":          {execute: toolGetRecorderStatus},
		"call_external_mcp_tool":       {execute: toolCallExternalMCP},
		"get_world_intel":              {execute: toolGetWorldIntel},
		"get_prediction_markets":       {execute: toolGetPredictionMarkets},
		"list_event_triggers":          {execute: toolListEventTriggers},
		"list_notifications":           {execute: toolListNotifications},
		"list_lab_scripts":             {execute: toolListLabScripts},
		"run_fasedscript_backtest":     {execute: toolRunFasedScriptBacktest},
		"run_four_gate_validation":     {execute: toolRunFourGateValidation},
		"run_walk_forward":             {execute: toolRunWalkForward},
		"run_monte_carlo":              {execute: toolRunMonteCarlo},
		"list_desk_journal":            {execute: toolListDeskJournal},
		"list_desk_lessons":            {execute: toolListDeskLessons},
		"get_execution_status":         {execute: toolGetExecutionStatus},
		"list_agent_vaults":            {execute: toolListAgentVaults},
		"save_memory": {preview: previewSaveMemory,
			execute: executeSaveMemory,
		},
		"draft_task": {preview: previewDraftTask,
			execute: executeDraftTask,
		},
		"draft_swap": {preview: previewDraftSwap,
			execute: executeDraftSwap,
		},
		"draft_strategy": {preview: previewDraftStrategy,
			execute: executeDraftStrategy,
		},
		"request_secret": {preview: previewRequestSecret,
			execute: executeRequestSecretMissingInput,
		},
		"draft_lab_script": {preview: previewDraftLabScript,
			execute: executeDraftLabScript,
		},
		"draft_event_trigger": {preview: previewDraftEventTrigger,
			execute: executeDraftEventTrigger,
		},
		"save_desk_lesson": {preview: previewSaveDeskLesson,
			execute: executeSaveDeskLesson,
		},
		"sync_world_intel": {preview: previewSyncWorldIntel,
			execute: executeSyncWorldIntel,
		},
		"list_hub_packages": {execute: toolListHubPackages},
		"draft_hub_install": {preview: previewDraftHubInstall,
			execute: executeDraftHubInstall,
		},
		"get_trade_state":        {execute: toolGetTradeState},
		"list_watchlists":        {execute: toolListWatchlists},
		"get_kill_switch_status": {execute: toolGetKillSwitchStatus},
		"tasks_list":             {execute: toolTasksList},
		"tasks_libraries":        {execute: toolTasksLibraries},
		"tasks_reflections":      {execute: toolTasksReflections},
		"tasks_lessons":          {execute: toolTasksLessons},
		"draft_task_v2": {preview: previewDraftTaskV2,
			execute: executeDraftTaskV2,
		},
		"draft_trade_order": {preview: previewDraftTradeOrder,
			execute: executeDraftTradeOrder,
		},
		"tasks_runs":            {execute: toolTasksRuns},
		"tasks_rejection_trace": {execute: toolTasksRejectionTrace},
		"polymarket_rule_audit": {execute: toolPolymarketRuleAudit},
		"run_news_event_study":  {execute: toolRunNewsEventStudy},
		"draft_task_control": {preview: previewDraftTaskControl,
			execute: executeDraftTaskControl,
		},
		"draft_kill_switch": {preview: previewDraftKillSwitch,
			execute: executeDraftKillSwitch,
		},
	}
	specs := agents.Catalog()
	entries := make([]agentToolEntry, 0, len(specs))
	for _, spec := range specs {
		entry := bindings[spec.Name]
		entry.spec = spec
		entries = append(entries, entry)
	}
	entries = append(entries, pr5d4AgentToolEntries()...)
	return append(entries, wenMiningAgentToolEntries()...)
}

func agentV2ToolSpecs() []AgentToolSpec {
	entries := agentV2ToolRegistry()
	out := make([]AgentToolSpec, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.spec)
	}
	return out
}

func lookupAgentV2Tool(name string) (agentToolEntry, bool) {
	for _, e := range agentV2ToolRegistry() {
		if e.spec.Name == name {
			return e, true
		}
	}
	return agentToolEntry{}, false
}

func decodeToolArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	if len(trimmed) > 32*1024 {
		return errors.New("tool arguments exceed size limit")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid tool arguments: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err == nil {
		return errors.New("expected single JSON object for tool arguments")
	}
	return nil
}

func toolWorkspaceStatus(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct{}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	setup, err := s.Setup(ctx)
	if err != nil {
		return nil, err
	}
	connView, err := s.AI.AIConnection()
	providers := []map[string]any{}
	if err == nil {
		conns := connView.Connections
		if len(conns) == 0 && connView.Ref != "" {
			conns = []AIConnectionView{connView}
		}
		for _, c := range conns {
			providers = append(providers, map[string]any{
				"ref":        c.Ref,
				"provider":   c.Provider,
				"name":       c.Name,
				"authMethod": c.AuthMethod,
				"model":      c.Model,
				"locked":     c.Locked,
				"planPaused": c.PlanPaused,
			})
		}
	}
	profiles := []map[string]string{}
	if profileList, err := s.Profiles.ListAgentProfiles(ctx); err == nil {
		for _, p := range profileList {
			profiles = append(profiles, map[string]string{
				"id":   p.ID,
				"name": p.Name,
			})
		}
	}
	health := s.Health()
	return map[string]any{
		"instanceId":           health.InstanceID,
		"deploymentHost":       setup.Settings.Host,
		"walletMode":           setup.Settings.WalletMode,
		"providers":            providers,
		"profiles":             profiles,
		"liveTradingEnabled":   false,
		"walletSigningEnabled": false,
		"updaterEnabled":       false,
	}, nil
}

func toolListWallets(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct{}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	return s.funds.AgentAccounts(ctx)
}

func toolListTasks(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	if err := decodeToolArgs(rawArgs, &struct{}{}); err != nil {
		return nil, err
	}
	eng, err := s.tasksEngine()
	if err != nil {
		return nil, err
	}
	return eng.ReadOverview(ctx)
}

func toolSearchMemories(ctx context.Context, s *Store, profileID string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	limit := args.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 20 {
		limit = 20
	}
	rows, err := s.Memory.SharedSearch(ctx, profileID, args.Query, limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"memories": rows,
		"count":    len(rows),
	}, nil
}

func toolSearchNews(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.worldIntelService()
	if err != nil {
		svc = nil
	}
	return svc.Headlines(ctx, args.Query, args.Limit)
}

func toolListStrategies(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		ProfileID string `json:"profileId"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	strategies := []map[string]any{}
	if ql, err := s.quantLabService(); err == nil && ql != nil {
		if scripts, sErr := ql.ListScripts(ctx); sErr == nil {
			for _, sc := range scripts {
				strategies = append(strategies, map[string]any{
					"id":        sc.ID,
					"name":      sc.Name,
					"category":  sc.Category,
					"updatedAt": sc.UpdatedAt,
				})
			}
		}
	}
	return map[string]any{
		"strategies":       strategies,
		"paperBots":        []map[string]any{},
		"liveTradingReady": false,
	}, nil
}

func previewSaveMemory(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	a, err := agents.ParseMemoryDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	payload, _ := json.Marshal(a)
	preview := strings.TrimSpace(a.Content)
	if len(preview) > 240 {
		preview = preview[:240] + "…"
	}
	pinLabel := "unpinned"
	if a.Pinned {
		pinLabel = "PINNED (injected into future prompts)"
	}
	return agents.Draft{
		Title:       "Save memory: " + agents.SanitizeTitle(a.Title, "Memory"),
		Summary:     fmt.Sprintf("[%s] %s", pinLabel, preview),
		PayloadJSON: string(payload),
	}, nil
}

func executeSaveMemory(ctx context.Context, s *Store, profileID string, rawArgs json.RawMessage) (any, error) {
	a, err := agents.ParseMemoryDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return nil, err
	}
	mem, err := s.Memory.CreateMemory(ctx, MemoryInput{
		ProfileID: profileID,
		Scope:     "workspace",
		Title:     a.Title,
		Content:   a.Content,
		Tags:      a.Tags,
		Pinned:    a.Pinned,
		Source:    "agent",
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status": "saved",
		"memory": mem,
	}, nil
}

func previewDraftTask(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	a, err := agents.ParseTaskDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	payload, _ := json.Marshal(a)
	return agents.Draft{
		Title:       "Draft task: " + agents.SanitizeTitle(a.Name, "Task draft"),
		Summary:     fmt.Sprintf("%s (every %ds, non-custodial draft)", agents.SanitizeTitle(a.Description, a.Name), a.IntervalSeconds),
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftTask(ctx context.Context, s *Store, profileID string, rawArgs json.RawMessage) (any, error) {
	a, err := agents.ParseTaskDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return nil, err
	}
	targetProfile := profileID
	if a.ProfileID != "" && agents.ValidID(a.ProfileID) {
		targetProfile = a.ProfileID
	}
	payload, _ := json.Marshal(map[string]any{
		"name":            a.Name,
		"description":     a.Description,
		"intervalSeconds": a.IntervalSeconds,
		"profileId":       targetProfile,
		"liveExecution":   false,
	})
	mem, err := s.Memory.CreateMemory(ctx, MemoryInput{
		ProfileID: targetProfile,
		Scope:     "task_draft",
		Title:     "Task draft: " + a.Name,
		Content:   string(payload),
		Tags:      "task,draft",
		Source:    "agent",
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status":          "draft_saved",
		"id":              mem.ID,
		"name":            a.Name,
		"description":     a.Description,
		"intervalSeconds": a.IntervalSeconds,
		"liveExecution":   false,
	}, nil
}

func previewDraftSwap(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	a, err := agents.ParseSwapDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	payloadMap := map[string]any{
		"fromToken":      a.FromToken,
		"toToken":        a.ToToken,
		"amount":         a.Amount,
		"network":        a.Network,
		"maxSlippageBps": a.MaxSlippageBps,
		"venue":          a.Venue,
		"rationale":      a.Rationale,
		"liveExecution":  false,
		"signed":         false,
	}
	payload, _ := json.Marshal(payloadMap)
	return agents.Draft{
		Title:       fmt.Sprintf("Swap draft: %s %s -> %s", a.Amount, a.FromToken, a.ToToken),
		Summary:     fmt.Sprintf("%s | max slippage %d bps | review-only (no signing)", a.Network, a.MaxSlippageBps),
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftSwap(ctx context.Context, s *Store, profileID string, rawArgs json.RawMessage) (any, error) {
	a, err := agents.ParseSwapDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return nil, err
	}
	record := map[string]any{
		"status":         "draft_recorded",
		"fromToken":      a.FromToken,
		"toToken":        a.ToToken,
		"amount":         a.Amount,
		"network":        a.Network,
		"maxSlippageBps": a.MaxSlippageBps,
		"venue":          a.Venue,
		"rationale":      a.Rationale,
		"liveExecution":  false,
		"signed":         false,
	}
	payload, _ := json.Marshal(record)
	mem, err := s.Memory.CreateMemory(ctx, MemoryInput{
		ProfileID: profileID,
		Scope:     "swap_draft",
		Title:     fmt.Sprintf("Swap draft: %s %s -> %s", a.Amount, a.FromToken, a.ToToken),
		Content:   string(payload),
		Tags:      strings.ToLower(a.FromToken + "," + a.ToToken + "," + a.Network),
		Source:    "agent",
	})
	if err != nil {
		return nil, err
	}
	record["id"] = mem.ID
	return record, nil
}

func previewDraftStrategy(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	a, err := agents.ParseStrategyDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	payload, _ := json.Marshal(a)
	return agents.Draft{
		Title:       fmt.Sprintf("Strategy draft: %s (%s)", agents.SanitizeTitle(a.Name, "Strategy"), a.AssetPair),
		Summary:     agents.SanitizeTitle(a.Thesis, a.EntryRule),
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftStrategy(ctx context.Context, s *Store, profileID string, rawArgs json.RawMessage) (any, error) {
	a, err := agents.ParseStrategyDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return nil, err
	}
	record := map[string]any{
		"status":         "draft_recorded",
		"name":           a.Name,
		"assetPair":      a.AssetPair,
		"side":           a.Side,
		"thesis":         a.Thesis,
		"entryRule":      a.EntryRule,
		"exitRule":       a.ExitRule,
		"maxPositionUsd": a.MaxPositionUsd,
		"liveExecution":  false,
	}
	payload, _ := json.Marshal(record)
	mem, err := s.Memory.CreateMemory(ctx, MemoryInput{
		ProfileID: profileID,
		Scope:     "strategy_draft",
		Title:     fmt.Sprintf("Strategy draft: %s (%s)", a.Name, a.AssetPair),
		Content:   string(payload),
		Tags:      strings.ToLower(a.AssetPair + ",strategy"),
		Source:    "agent",
	})
	if err != nil {
		return nil, err
	}
	record["id"] = mem.ID
	return record, nil
}

func previewDraftLabScript(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	in, err := quantlab.ParseScriptDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	payload, _ := json.Marshal(in)
	return agents.Draft{
		Title:       fmt.Sprintf("Save FasedScript: %s (%s)", agents.SanitizeTitle(in.Name, in.ID), in.ID),
		Summary:     agents.SanitizeTitle(in.Description, "Compiled Paper/Shadow FasedScript"),
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftLabScript(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	in, err := quantlab.ParseScriptDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return nil, err
	}
	ql, err := s.quantLabService()
	if err != nil {
		return nil, err
	}
	rec, err := ql.SaveScript(ctx, in)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status":        "saved",
		"id":            rec.ID,
		"name":          rec.Name,
		"category":      rec.Category,
		"inputCount":    len(rec.Inputs),
		"liveExecution": false,
	}, nil
}

func parseDraftEventTriggerArgs(raw json.RawMessage) (automation.TriggerInput, automation.Trigger, error) {
	var in automation.TriggerInput
	if err := decodeToolArgs(raw, &in); err != nil {
		return automation.TriggerInput{}, automation.Trigger{}, err
	}
	tr, err := automation.NormalizeTriggerInput(in)
	if err != nil {
		return automation.TriggerInput{}, automation.Trigger{}, err
	}
	return in, tr, nil
}

func previewDraftEventTrigger(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	in, tr, err := parseDraftEventTriggerArgs(rawArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	in.Action = tr.Action
	payload, _ := json.Marshal(in)
	promptSnippet := strings.TrimSpace(tr.Action.PromptTemplate)
	if len(promptSnippet) > 160 {
		promptSnippet = promptSnippet[:160] + "…"
	}
	return agents.Draft{
		Title:       fmt.Sprintf("Save trigger: %s (%s)", agents.SanitizeTitle(tr.Name, tr.ID), tr.Kind),
		Summary:     fmt.Sprintf("kind=%s action=%s cooldown=%ds webhook=%t telegram=%t prompt=%q", tr.Kind, tr.Action.Type, tr.CooldownSeconds, tr.Action.SendWebhook, tr.Action.SendTelegram, promptSnippet),
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftEventTrigger(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	in, _, err := parseDraftEventTriggerArgs(rawArgs)
	if err != nil {
		return nil, err
	}
	svc, err := s.automationService()
	if err != nil {
		return nil, err
	}
	saved, err := svc.SaveTrigger(ctx, in)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status":        "saved",
		"id":            saved.ID,
		"name":          saved.Name,
		"kind":          saved.Kind,
		"enabled":       saved.Enabled,
		"action":        saved.Action.Type,
		"liveExecution": false,
	}, nil
}

func parseSaveDeskLessonArgs(raw json.RawMessage) (desk.LessonInput, error) {
	var in desk.LessonInput
	if err := decodeToolArgs(raw, &in); err != nil {
		return desk.LessonInput{}, err
	}
	if err := in.ValidateDraft(); err != nil {
		return desk.LessonInput{}, err
	}
	return in, nil
}

func previewSaveDeskLesson(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	in, err := parseSaveDeskLessonArgs(rawArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	sym := in.Symbol
	if sym == "" {
		sym = "ALL"
	}
	payload, _ := json.Marshal(in)
	return agents.Draft{
		Title:       fmt.Sprintf("Save Desk lesson (%s · %s)", in.Category, sym),
		Summary:     agents.SanitizeTitle(in.Rule, "Desk lesson"),
		PayloadJSON: string(payload),
	}, nil
}

func executeSaveDeskLesson(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	in, err := parseSaveDeskLessonArgs(rawArgs)
	if err != nil {
		return nil, err
	}
	ds, err := s.deskService()
	if err != nil {
		return nil, err
	}
	rec, err := ds.SaveLesson(ctx, in)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status":        "saved",
		"id":            rec.ID,
		"category":      rec.Category,
		"symbol":        rec.Symbol,
		"rule":          rec.Rule,
		"active":        rec.Active,
		"liveExecution": false,
	}, nil
}

type syncWorldIntelArgs struct {
	SourceID string `json:"sourceId"`
}

func parseSyncWorldIntelArgs(raw json.RawMessage) (syncWorldIntelArgs, error) {
	var a syncWorldIntelArgs
	if err := decodeToolArgs(raw, &a); err != nil {
		return syncWorldIntelArgs{}, err
	}
	a.SourceID = strings.TrimSpace(a.SourceID)
	if a.SourceID != "" {
		clean, err := automation.ValidateSafeID(a.SourceID)
		if err != nil {
			return syncWorldIntelArgs{}, err
		}
		a.SourceID = clean
	}
	return a, nil
}

func previewSyncWorldIntel(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	a, err := parseSyncWorldIntelArgs(rawArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	scope := "all enabled sources"
	if a.SourceID != "" {
		scope = a.SourceID
	}
	payload, _ := json.Marshal(a)
	return agents.Draft{
		Title:       fmt.Sprintf("Sync World Intel (%s)", scope),
		Summary:     "Refresh public news, macro & prediction feeds (tagged untrusted=true).",
		PayloadJSON: string(payload),
	}, nil
}

func executeSyncWorldIntel(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	a, err := parseSyncWorldIntelArgs(rawArgs)
	if err != nil {
		return nil, err
	}
	wi, err := s.worldIntelService()
	if err != nil {
		return nil, err
	}
	res, err := wi.Sync(ctx, a.SourceID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status":          "synced",
		"syncedSources":   res.SyncedSources,
		"eventCount":      res.EventCount,
		"predictionCount": res.PredictionCount,
		"errorCount":      len(res.Errors),
		"syncedAt":        res.SyncedAt,
		"liveExecution":   false,
	}, nil
}
