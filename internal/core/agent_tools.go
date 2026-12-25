package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/mcpclient"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

type agentToolEntry struct {
	spec    AgentToolSpec
	preview func(ctx context.Context, s *Store, profileID string, rawArgs json.RawMessage) (agents.Draft, error)
	execute func(ctx context.Context, s *Store, profileID string, rawArgs json.RawMessage) (any, error)
}

func memoryTool(run func(*agents.Memory, context.Context, string, json.RawMessage) (any, error)) func(context.Context, *Store, string, json.RawMessage) (any, error) {
	return func(ctx context.Context, s *Store, id string, raw json.RawMessage) (any, error) {
		return run(&s.Memory, ctx, id, raw)
	}
}

func draftPreview(build func(json.RawMessage) (agents.Draft, error)) func(context.Context, *Store, string, json.RawMessage) (agents.Draft, error) {
	return func(_ context.Context, _ *Store, _ string, raw json.RawMessage) (agents.Draft, error) {
		return build(raw)
	}
}

func actionTool(
	preview func(context.Context, *Store, string, json.RawMessage) (agents.Draft, error),
	execute func(context.Context, *Store, string, json.RawMessage) (any, error),
) agentToolEntry {
	return agentToolEntry{preview: preview, execute: execute}
}

// Only the static bindings are indexed. Each turn and lease checks its own grants.
var agentV2ToolRegistry = sync.OnceValues(func() ([]AgentToolSpec, map[string]agentToolEntry) {
	bindings := map[string]agentToolEntry{
		"workspace_status":             {execute: toolWorkspaceStatus},
		"list_wallets":                 {execute: toolListWallets},
		"get_wallet_balances":          {execute: toolGetWalletBalances},
		"get_portfolio_summary":        {execute: toolGetPortfolioSummary},
		"web_search":                   {execute: publicRead(agents.PublicTools.WebSearch)},
		"fetch_web_page":               {execute: publicRead(agents.PublicTools.FetchWebPage)},
		"get_token_price":              {execute: publicRead(agents.PublicTools.GetTokenPrice)},
		"get_swap_quote":               {execute: publicRead(agents.PublicTools.GetSwapQuote)},
		"list_tasks":                   taskCatalog((*tasks.Engine).ReadOverview),
		"search_memories":              {execute: memoryTool((*agents.Memory).SearchTool)},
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
		"list_desk_journal":            {execute: journalTool((*desk.Service).JournalPage)},
		"list_desk_lessons":            {execute: toolListDeskLessons},
		"get_execution_status":         {execute: toolGetExecutionStatus},
		"list_agent_vaults":            {execute: toolListAgentVaults},
		"save_memory":                  actionTool(draftPreview(agents.PreviewSaveMemory), memoryTool((*agents.Memory).SaveMemory)),
		"draft_task":                   actionTool(draftPreview(agents.PreviewDraftTask), memoryTool((*agents.Memory).DraftTask)),
		"draft_swap":                   actionTool(draftPreview(agents.PreviewDraftSwap), memoryTool((*agents.Memory).DraftSwap)),
		"draft_strategy":               actionTool(draftPreview(agents.PreviewDraftStrategy), memoryTool((*agents.Memory).DraftStrategy)),
		"request_secret":               actionTool(previewRequestSecret, executeRequestSecretMissingInput),
		"draft_lab_script":             actionTool(previewScript, executeScript),
		"draft_event_trigger":          actionTool(previewDraftEventTrigger, executeDraftEventTrigger),
		"save_desk_lesson":             serviceAction(validatedInput((*desk.LessonInput).ValidateDraft), describeLesson, (*Store).deskService, saveLesson),
		"sync_world_intel":             serviceAction(validatedInput((*worldintel.SyncRequest).Validate), describeSync, (*Store).worldIntelService, syncIntel),
		"list_hub_packages":            {execute: toolListHubPackages},
		"draft_hub_install":            actionTool(previewDraftHubInstall, executeDraftHubInstall),
		"get_trade_state":              {execute: toolGetTradeState},
		"list_watchlists":              {execute: toolListWatchlists},
		"get_kill_switch_status":       {execute: toolGetKillSwitchStatus},
		"tasks_list":                   {execute: toolTasksList},
		"tasks_libraries":              taskCatalog((*tasks.Engine).ListLibraries),
		"tasks_reflections":            scopedTaskReport((*tasks.Engine).ReadReflections),
		"tasks_lessons":                scopedTaskReport((*tasks.Engine).ReadLessons),
		"draft_task_v2":                actionTool(draftPreview(previewDraftTaskV2), executeDraftTaskV2),
		"draft_trade_order":            actionTool(previewDraftTradeOrder, executeDraftTradeOrder),
		"tasks_runs":                   scopedTaskReport((*tasks.Engine).ReadRuns),
		"tasks_rejection_trace":        scopedTaskReport((*tasks.Engine).ReadRejections),
		"polymarket_rule_audit":        {execute: toolPolymarketRuleAudit},
		"run_news_event_study":         {execute: toolRunNewsEventStudy},
		"draft_task_control":           actionTool(previewDraftTaskControl, executeDraftTaskControl),
		"draft_kill_switch":            actionTool(draftPreview(agents.PreviewEmergencyStop), executeDraftKillSwitch),
		"optimize_strategy":            {execute: toolOptimizeStrategy},
		"analyze_journal":              {execute: journalTool((*desk.Service).AnalyzeJournal)},
		"get_sol_token_safety":         {execute: toolGetSolTokenSafety},
		"draft_live_trade_order":       actionTool(previewDraftLiveTradeOrder, executeDraftLiveTradeOrder),
		"draft_trade_modify":           actionTool(previewDraftTradeModify, executeDraftTradeModify),
		"draft_trade_cancel":           actionTool(previewDraftTradeCancel, executeDraftTradeCancel),
		"draft_position_close":         actionTool(previewDraftPositionClose, executeDraftPositionClose),
		"draft_hl_leverage":            actionTool(previewDraftHLLeverage, executeDraftHLLeverage),
		"edit_workflow_graph":          actionTool(previewEditWorkflowGraph, executeEditWorkflowGraph),
	}
	return bindToolCatalog(agents.Catalog(), bindings, wenMiningAgentToolEntries())
})

// Publish neither the list nor the index on a missing, stale or ambiguous binding.
func bindToolCatalog(specs []AgentToolSpec, bindings map[string]agentToolEntry, extra []agentToolEntry) ([]AgentToolSpec, map[string]agentToolEntry) {
	if len(specs) != len(bindings) {
		return nil, nil
	}
	for _, e := range extra {
		if _, exists := bindings[e.spec.Name]; exists {
			return nil, nil
		}
		specs = append(specs, e.spec)
		bindings[e.spec.Name] = agentToolEntry{preview: e.preview, execute: e.execute}
	}
	for _, spec := range specs {
		e := bindings[spec.Name]
		if spec.Name == "" || e.spec.Name != "" || e.execute == nil ||
			(spec.Tier != agents.ToolTierRead && spec.Tier != agents.ToolTierAction) ||
			(spec.Tier == agents.ToolTierAction) != (e.preview != nil) {
			return nil, nil
		}
		e.spec = spec
		bindings[spec.Name] = e
	}
	return specs, bindings
}

func agentV2ToolSpecs() []AgentToolSpec {
	specs, _ := agentV2ToolRegistry()
	out := make([]AgentToolSpec, len(specs))
	for i, spec := range specs {
		out[i] = spec.Clone()
	}
	return out
}

func lookupAgentV2Tool(name string) (agentToolEntry, bool) {
	_, index := agentV2ToolRegistry()
	e, ok := index[name]
	if ok {
		e.spec = e.spec.Clone()
	}
	return e, ok
}

func decodeToolArgs(raw json.RawMessage, dst any) error {
	return agents.DecodeToolArgs(raw, dst)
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

// Catalog reads accept no filters. Reject unsupported scopes before opening Tasks.
func taskCatalog[T any](read func(*tasks.Engine, context.Context) (T, error)) agentToolEntry {
	return agentToolEntry{execute: func(ctx context.Context, s *Store, _ string, raw json.RawMessage) (any, error) {
		eng, _, err := decodeTaskTool[struct{}](s, raw)
		if err != nil {
			return nil, err
		}
		return read(eng, ctx)
	}}
}

// Only rejection traces permit an omitted taskId. An explicit blank or
// malformed scope must never widen to an instance-wide report.
func scopedTaskReport[T any](read func(*tasks.Engine, context.Context, string, int) (T, error)) agentToolEntry {
	return agentToolEntry{execute: func(ctx context.Context, s *Store, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			TaskID json.RawMessage `json:"taskId"`
			Limit  int             `json:"limit"`
		}
		if err := decodeToolArgs(raw, &in); err != nil {
			return nil, err
		}
		var id string
		if in.TaskID != nil && (json.Unmarshal(in.TaskID, &id) != nil || strings.TrimSpace(id) == "") {
			return nil, errors.New("invalid taskId")
		}
		eng, err := s.tasksEngine()
		if err != nil {
			return nil, err
		}
		return read(eng, ctx, strings.TrimSpace(id), in.Limit)
	}}
}

func toolTasksList(ctx context.Context, s *Store, _ string, raw json.RawMessage) (any, error) {
	type filters struct {
		Goal   tasks.GoalDomain
		Status tasks.TaskStatus
	}
	eng, in, err := decodeTaskTool[filters](s, raw)
	if err != nil {
		return nil, err
	}
	return eng.ReadList(ctx, tasks.TaskFilter{GoalDomain: in.Goal, Status: in.Status, Limit: tasks.AgentPageSize})
}

func decodeTaskDraft(raw json.RawMessage) (tasks.DraftInput, error) {
	var a tasks.DraftInput
	if err := decodeToolArgs(raw, &a); err != nil {
		return a, err
	}
	return a.Reviewed()
}

func previewDraftTaskV2(rawArgs json.RawMessage) (agents.Draft, error) {
	a, err := decodeTaskDraft(rawArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	summary := fmt.Sprintf("%s · %s (%s) — saved as draft for owner review", a.GoalDomain, nonEmpty(a.ExecMode, "standalone"), nonEmpty(a.ScheduleKind, "interval"))
	return agents.NewDraft("Draft Task: "+a.Name, summary, a)
}

func executeDraftTaskV2(ctx context.Context, s *Store, profileOrThreadID string, rawArgs json.RawMessage) (any, error) {
	a, err := decodeTaskDraft(rawArgs)
	if err != nil {
		return nil, err
	}
	eng, err := s.tasksEngine()
	if err != nil {
		return nil, err
	}
	tainted := taskDraftTainted(ctx, s, profileOrThreadID)
	created, err := eng.SaveDraft(ctx, a, tainted)
	if err != nil {
		return nil, err
	}
	return map[string]any{"status": "draft_saved", "task": created}, nil
}

func decodeTaskTool[T any](s *Store, raw json.RawMessage) (*tasks.Engine, T, error) {
	var a T
	if err := decodeToolArgs(raw, &a); err != nil {
		return nil, a, err
	}
	eng, err := s.tasksEngine()
	return eng, a, err
}

func previewDraftTaskControl(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	eng, a, err := decodeTaskTool[tasks.Control](s, rawArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	a, tk, err := eng.ReviewControl(ctx, a)
	if err != nil {
		return agents.Draft{}, err
	}
	summary := fmt.Sprintf("%s task %q (%s)", strings.ToUpper(a.Action), tk.Name, tk.ID)
	if a.Reason != "" {
		summary += " — " + a.Reason
	}
	return agents.NewDraft("Task Control: "+tk.Name, summary, a)
}

func executeDraftTaskControl(ctx context.Context, s *Store, thread string, rawArgs json.RawMessage) (any, error) {
	eng, a, err := decodeTaskTool[tasks.Control](s, rawArgs)
	if err != nil {
		return nil, err
	}
	return eng.ApplyControl(ctx, a, taskDraftTainted(ctx, s, thread))
}

func executeDraftKillSwitch(ctx context.Context, s *Store, _ string, raw json.RawMessage) (any, error) {
	reason, err := agents.ParseEmergencyStop(raw)
	if err != nil {
		return nil, err
	}
	ks, err := s.syncGlobalKill(ctx, true, nonEmpty(reason, "agent_approved"), "agent_approved")
	if err != nil {
		return nil, err
	}
	return map[string]any{"status": "updated", "killSwitch": ks}, nil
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
		return nil, err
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

// Stateless previews never open a service. Execution parses again after approval.
func serviceAction[T, S any](
	parse func(json.RawMessage) (T, error),
	describe func(T) (string, string),
	open func(*Store) (*S, error),
	apply func(context.Context, *S, T) (any, error),
) agentToolEntry {
	return actionTool(draftPreview(func(raw json.RawMessage) (agents.Draft, error) {
		in, err := parse(raw)
		if err != nil {
			return agents.Draft{}, err
		}
		title, summary := describe(in)
		return agents.NewDraft(title, summary, in)
	}), func(ctx context.Context, s *Store, _ string, raw json.RawMessage) (any, error) {
		in, err := parse(raw)
		if err != nil {
			return nil, err
		}
		svc, err := open(s)
		if err != nil {
			return nil, err
		}
		return apply(ctx, svc, in)
	})
}

func validatedInput[T any](validate func(*T) error) func(json.RawMessage) (T, error) {
	return func(raw json.RawMessage) (T, error) {
		var in T
		if err := decodeToolArgs(raw, &in); err != nil {
			return in, err
		}
		err := validate(&in)
		return in, err
	}
}

func parseScript(raw json.RawMessage) (quantlab.ScriptInput, error) {
	return quantlab.ParseScriptDraft(raw, decodeToolArgs)
}

type scriptReview struct {
	quantlab.ScriptInput
	Before *string `json:"before"`
}

func previewScript(ctx context.Context, s *Store, _ string, raw json.RawMessage) (agents.Draft, error) {
	in, err := parseScript(raw)
	if err != nil {
		return agents.Draft{}, err
	}
	q, err := s.quantLabService()
	if err != nil {
		return agents.Draft{}, err
	}
	old, found, err := q.GetScript(ctx, in.ID)
	if err != nil {
		return agents.Draft{}, err
	}
	review := scriptReview{ScriptInput: in}
	if found {
		if old.BuiltIn || old.UntrustedHub || agents.UnsafeAIText(old.Source) {
			return agents.Draft{}, errors.New("choose a new local strategy ID")
		}
		review.Before = &old.Source
	}
	title := fmt.Sprintf("Save FasedScript: %s (%s)", agents.SanitizeTitle(in.Name, in.ID), in.ID)
	return agents.NewDraft(title, "Compile check passed. Save only, no deployment.", review)
}
func executeScript(ctx context.Context, s *Store, _ string, raw json.RawMessage) (any, error) {
	var review scriptReview
	if err := decodeToolArgs(raw, &review); err != nil {
		return nil, err
	}
	q, err := s.quantLabService()
	if err != nil {
		return nil, err
	}
	review.CreateOnly = review.Before == nil
	review.ExpectedSource = review.Before
	return saveScript(ctx, q, review.ScriptInput)
}

func savedAction(id string, err error, fields map[string]any) (any, error) {
	if err != nil {
		return nil, err
	}
	fields["status"] = "saved"
	fields["id"] = id
	fields["liveExecution"] = false
	return fields, nil
}

func saveScript(ctx context.Context, ql *quantlab.Service, in quantlab.ScriptInput) (any, error) {
	rec, err := ql.SaveScript(ctx, in)
	return savedAction(rec.ID, err, map[string]any{
		"name":       rec.Name,
		"category":   rec.Category,
		"inputCount": len(rec.Inputs),
	})
}

func previewDraftEventTrigger(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	var in automation.TriggerInput
	if err := decodeToolArgs(rawArgs, &in); err != nil {
		return agents.Draft{}, err
	}
	tr, err := automation.PrepareTrigger(ctx, in, func(ctx context.Context, id string) (string, error) {
		return s.workflows().ScriptSource(ctx, id)
	})
	if err != nil {
		return agents.Draft{}, err
	}
	in.Action = tr.Action
	in.Condition.ScriptDigest = tr.Condition.ScriptDigest
	promptSnippet := strings.TrimSpace(tr.Action.PromptTemplate)
	if len(promptSnippet) > 160 {
		promptSnippet = promptSnippet[:160] + "…"
	}
	title := fmt.Sprintf("Save trigger: %s (%s)", agents.SanitizeTitle(tr.Name, tr.ID), tr.Kind)
	summary := fmt.Sprintf("kind=%s action=%s cooldown=%ds webhook=%t telegram=%t prompt=%q", tr.Kind, tr.Action.Type, tr.CooldownSeconds, tr.Action.SendWebhook, tr.Action.SendTelegram, promptSnippet)
	return agents.NewDraft(title, summary, in)
}

func executeDraftEventTrigger(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var in automation.TriggerInput
	if err := decodeToolArgs(rawArgs, &in); err != nil {
		return nil, err
	}
	svc, err := s.automationService()
	if err != nil {
		return nil, err
	}
	saved, err := svc.SaveReviewedTrigger(ctx, in)
	return savedAction(saved.ID, err, map[string]any{
		"name":    saved.Name,
		"kind":    saved.Kind,
		"enabled": saved.Enabled,
		"action":  saved.Action.Type,
	})
}

func describeLesson(in desk.LessonInput) (string, string) {
	title := fmt.Sprintf("Save Desk lesson (%s · %s)", in.Category, nonEmpty(in.Symbol, "ALL"))
	return title, agents.SanitizeTitle(in.Rule, "Desk lesson")
}

func saveLesson(ctx context.Context, ds *desk.Service, in desk.LessonInput) (any, error) {
	rec, err := ds.SaveLesson(ctx, in)
	return savedAction(rec.ID, err, map[string]any{
		"category": rec.Category,
		"symbol":   rec.Symbol,
		"rule":     rec.Rule,
		"active":   rec.Active,
	})
}

// Fased owns the short-lived loopback client. No lease credential is sent
// to an inference runtime or copied from an interactive conversation.
func (s *Store) scheduledIntel(ctx context.Context, in tasks.RunInput) ([]worldintel.IntelEvent, error) {
	if err := in.ClaimIntelRead(ctx); err != nil {
		return nil, err
	}
	b, err := s.ensureCLIMCPBridge()
	if err != nil {
		return nil, err
	}
	l := b.RegisterRun(ctx, in.RunID, in.CheckResearchLease)
	if l == nil {
		return nil, errors.New("run revoked")
	}
	defer l.Release()
	raw, err := mcpclient.CallLoopbackLease(ctx, l.TurnURL(), l.Token(), l.ID, "get_world_intel", json.RawMessage(agents.RunIntelArgs))
	var events []worldintel.IntelEvent
	if err != nil || json.Unmarshal([]byte(raw), &events) != nil || in.CheckResearchLease(ctx) != nil {
		return nil, errors.New("scheduled read unavailable")
	}
	return events, nil
}

func describeSync(a worldintel.SyncRequest) (string, string) {
	title := fmt.Sprintf("Sync World Intel (%s)", nonEmpty(a.SourceID, "all enabled sources"))
	return title, "Refresh public news, macro & prediction feeds (tagged untrusted=true)."
}

func syncIntel(ctx context.Context, wi *worldintel.Service, a worldintel.SyncRequest) (any, error) {
	res, err := wi.Sync(ctx, a.SourceID)
	if err != nil {
		return nil, err
	}
	return res.ToolReport(), nil
}
