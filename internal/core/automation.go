package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/telegram"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func (s *Store) automationService() (*automation.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	s.automationMu.Lock()
	if s.automationSvc != nil {
		svc := s.automationSvc
		s.automationMu.Unlock()
		return svc, nil
	}
	svc, err := automation.NewService(automation.Config{
		DataDir:       s.dir,
		FixtureMode:   s.providerFixture,
		Now:           s.now,
		SecretSource:  s.taskSecrets,
		HTTPTransport: s.automationTransport,
		MarketReader: func(ctx context.Context, venue, symbol, interval string, limit int) ([]marketdata.Candle, error) {
			md, mErr := s.marketDataService()
			if mErr != nil {
				return nil, mErr
			}
			series, cErr := md.GetCandles(ctx, venue, symbol, interval, marketdata.TransformOptions{Style: marketdata.StyleStandard}, limit)
			if cErr != nil {
				return nil, cErr
			}
			return series.Candles, nil
		},
		DrawingReader: func(ctx context.Context, id string) (marketdata.ChartDrawing, bool, error) {
			md, mErr := s.marketDataService()
			if mErr != nil {
				return marketdata.ChartDrawing{}, false, mErr
			}
			return md.GetDrawing(ctx, id)
		},
		IntelEvents: func(ctx context.Context, filter worldintel.EventFilter) ([]worldintel.IntelEvent, error) {
			wi, wErr := s.worldIntelService()
			if wErr != nil {
				return nil, wErr
			}
			return wi.ListEvents(ctx, filter)
		},
		IntelPredictions: func(ctx context.Context, filter worldintel.PredictionFilter) (worldintel.PredictionList, error) {
			wi, wErr := s.worldIntelService()
			if wErr != nil {
				return worldintel.PredictionList{}, wErr
			}
			return wi.ListPredictions(ctx, filter)
		},
		Scorer: func(ctx context.Context, req decision.EvaluateRequest) (decision.EvaluateResponse, error) {
			decSvc, dErr := s.decisionService()
			if dErr != nil {
				return decision.EvaluateFallback(req, s.now())
			}
			return decSvc.Evaluate(ctx, req)
		},
		ScriptReader: func(ctx context.Context, scriptID string) (string, error) {
			ql, qErr := s.quantLabService()
			if qErr != nil {
				return "", qErr
			}
			rec, found, err := ql.GetScript(ctx, scriptID)
			if err != nil {
				return "", err
			}
			if !found {
				return "", os.ErrNotExist
			}
			return rec.Source, nil
		},
		OnDeskCycle: func(_ context.Context, _ automation.Trigger, _, _, _, _, _ string) (string, error) {
			return "", errors.New("paper desk cycles are retired; deploy a Strategy to Tasks")
		},
		OnAgentPrompt: func(ctx context.Context, tr automation.Trigger, prompt string, untrusted bool) {
			s.dispatchAutomationAgentPrompt(ctx, tr, prompt, untrusted)
		},
	})
	if err != nil {
		s.automationMu.Unlock()
		return nil, err
	}
	svc.SetNotifyHook(func(ctx context.Context, n automation.Notification) string {
		tg, tErr := s.telegramService()
		if tErr != nil {
			return ""
		}
		return tg.SendNotification(ctx, n)
	})
	s.automationSvc = svc
	s.automationMu.Unlock()
	s.notifyReactiveBus()
	return svc, nil
}

func (s *Store) telegramService() (*telegram.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	autoSvc, err := s.automationService()
	if err != nil {
		return nil, err
	}
	s.automationMu.Lock()
	defer s.automationMu.Unlock()
	if s.telegramSvc != nil {
		return s.telegramSvc, nil
	}
	tg, err := telegram.NewService(telegram.Config{
		Secrets:       autoSvc,
		Hooks:         &coreTelegramHooks{store: s, autoSvc: autoSvc},
		FixtureMode:   s.providerFixture,
		Now:           s.now,
		HTTPTransport: s.telegramTransport,
	})
	if err != nil {
		return nil, err
	}
	s.telegramSvc = tg
	s.notifyReactiveBus()
	return tg, nil
}

func (s *Store) dispatchAutomationAgentPrompt(ctx context.Context, tr automation.Trigger, prompt string, untrusted bool) {
	v2, err := s.ensureAgentV2(ctx)
	if err != nil || v2 == nil {
		return
	}
	threads, err := s.ListThreads(ctx, "", false)
	if err != nil {
		return
	}
	var targetID string
	var profileID string
	for _, th := range threads {
		if th.SourceKind == "automation" && th.Title == "Event Automation Feed" {
			targetID = th.ID
			profileID = th.ProfileID
			break
		}
	}
	if targetID == "" {
		created, cErr := s.CreateThread(ctx, "", "Event Automation Feed", "", "")
		if cErr != nil {
			return
		}
		targetID = created.ID
		profileID = created.ProfileID
		_, _ = v2.db.ExecContext(ctx, `UPDATE threads SET source_kind='automation', source_ref=? WHERE id=?`, tr.ID, targetID)
	}
	// Background automation triggers (especially untrusted news/world-intel events) MUST run
	// with tools disabled so an indirect prompt injection cannot exfiltrate workspace state or
	// spam action approval cards autonomously.
	toolsOff := false
	framedPrompt := prompt
	if untrusted {
		framedPrompt = wrapUntrustedContextBlock("untrusted_trigger_event", prompt)
	}
	var fallbackMsg string
	if _, pErr := resolveAgentV2Provider(ctx, s, "", "", "", "", profileID); pErr == nil {
		turnCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		_, tErr := s.RunAgentV2Turn(turnCtx, targetID, AgentV2PromptInput{Content: framedPrompt, ToolsEnabled: &toolsOff}, nil)
		if tErr == nil {
			return
		}
		fallbackMsg = "Trigger recorded. Autonomous AI triage failed: " + sanitizeDiagValue(tErr.Error(), 160)
	} else {
		fallbackMsg = "Trigger recorded. Connect an AI provider in Settings to run autonomous triage."
	}
	_, _ = s.AppendMessage(ctx, AgentV2Message{
		ThreadID: targetID,
		Role:     "user",
		Content:  framedPrompt,
		Status:   "completed",
	})
	_, _ = s.AppendMessage(ctx, AgentV2Message{
		ThreadID: targetID,
		Role:     "assistant",
		Content:  fallbackMsg,
		Status:   "completed",
	})
}

func (s *Store) notifyApprovalRequired(ctx context.Context, approvalID, title, summary string, allowTelegramButtons bool) {
	if s == nil {
		return
	}
	s.automationMu.Lock()
	initialized := s.automationSvc != nil
	s.automationMu.Unlock()
	if !initialized {
		if _, err := os.Stat(filepath.Join(s.dir, "automation", "automation.sqlite")); err != nil {
			return
		}
	}
	autoSvc, err := s.automationService()
	if err != nil {
		return
	}
	_, _ = s.telegramService()
	metaBytes, _ := json.Marshal(map[string]any{
		"approvalId":           approvalID,
		"allowTelegramButtons": allowTelegramButtons,
	})
	_, _ = autoSvc.NotifyApproval(ctx, title, summary, string(metaBytes))
}

type coreTelegramHooks struct {
	store   *Store
	autoSvc *automation.Service
}

func (h *coreTelegramHooks) StatusSummary(ctx context.Context) (telegram.StatusSnapshot, error) {
	st, err := h.autoSvc.GetState(ctx)
	if err != nil {
		return telegram.StatusSnapshot{}, err
	}
	triggers, err := h.autoSvc.ListTriggers(ctx)
	if err != nil {
		return telegram.StatusSnapshot{}, err
	}
	enabledCount := 0
	for _, tr := range triggers {
		if tr.Enabled {
			enabledCount++
		}
	}
	ntfs, err := h.autoSvc.ListNotifications(ctx, automation.NotificationFilter{UnreadOnly: true, Limit: 1})
	if err != nil {
		return telegram.StatusSnapshot{}, err
	}
	approvals, err := h.store.ListPendingApprovals(ctx, 25)
	if err != nil {
		approvals = nil
	}
	pendingCount := len(approvals)
	financialLive := false
	if accs, aErr := h.store.ListVenueAccounts(ctx); aErr == nil {
		for _, acc := range accs {
			if !acc.Policy.Frozen && (acc.HasCredentials || acc.CustodyV2Managed) {
				financialLive = true
				break
			}
		}
	}
	return telegram.StatusSnapshot{
		InstanceID:       h.store.instanceID,
		AutomationState:  st,
		EnabledTriggers:  enabledCount,
		UnreadAlerts:     ntfs.UnreadCount,
		PendingApprovals: pendingCount,
		FinancialLive:    financialLive,
	}, nil
}

func (h *coreTelegramHooks) ListRecentAlerts(ctx context.Context, limit int) ([]automation.Notification, error) {
	res, err := h.autoSvc.ListNotifications(ctx, automation.NotificationFilter{Limit: limit})
	if err != nil {
		return nil, err
	}
	return res.Notifications, nil
}

func (h *coreTelegramHooks) ListPendingApprovals(ctx context.Context) ([]telegram.PendingApprovalBrief, error) {
	items, err := h.store.ListPendingApprovals(ctx, 10)
	if err != nil {
		items = nil
	}
	out := make([]telegram.PendingApprovalBrief, 0, len(items))
	for _, ap := range items {
		apTainted := h.store.IsApprovalTainted(ctx, ap.ID)
		out = append(out, telegram.PendingApprovalBrief{
			ID:           ap.ID,
			ToolName:     ap.ToolName,
			Title:        ap.Title,
			Summary:      ap.Summary,
			AllowButtons: allowTelegramButtonsForApproval(ap.ToolName, ap.PayloadJSON, apTainted),
		})
	}
	return out, nil
}

func (h *coreTelegramHooks) ResolveApproval(ctx context.Context, id, decisionArg, note string) (string, error) {
	st, err := h.autoSvc.GetState(ctx)
	if err != nil {
		return "", err
	}
	if st.KillSwitchActive && decisionArg == "approve" {
		return "", errors.New("kill switch is active; clear kill switch before approving actions")
	}
	ap, err := h.store.GetApproval(ctx, id)
	if err == nil {
		if ap.ToolName == "request_secret" {
			return "", errors.New("request_secret approvals cannot be submitted over Telegram; enter secrets only in local Fased UI")
		}
		if decisionArg == "approve" {
			apTainted := h.store.IsApprovalTainted(ctx, id)
			if !allowTelegramButtonsForApproval(ap.ToolName, ap.PayloadJSON, apTainted) {
				return "", errors.New("high-risk or tainted approvals cannot be approved over Telegram; review and confirm inside Fased UI")
			}
		}
		res, rErr := h.store.ResolveAgentV2Approval(ctx, id, decisionArg, note, false, nil)
		if rErr != nil {
			return "", rErr
		}
		return fmt.Sprintf("Approval %s marked %s (%s).", res.Approval.ID, res.Approval.Status, res.Approval.ToolName), nil
	}
	return "", err
}

func (h *coreTelegramHooks) BriefSummary(ctx context.Context) (string, error) {
	snap, err := h.StatusSummary(ctx)
	if err != nil {
		return "", err
	}
	stateLabel := "ACTIVE"
	if snap.AutomationState.KillSwitchActive {
		stateLabel = "KILL_SWITCH"
	} else if snap.AutomationState.Paused {
		stateLabel = "PAUSED"
	}
	lines := []string{
		fmt.Sprintf("Fased Brief (%s)", stateLabel),
		fmt.Sprintf("Triggers: %d enabled | Unread: %d | Approvals: %d", snap.EnabledTriggers, snap.UnreadAlerts, snap.PendingApprovals),
	}
	if ts := h.store.loadedOrExistingTradeService(); ts != nil {
		if tSnap, tErr := ts.GetSnapshot(ctx); tErr == nil && tSnap.PaperAccount != nil {
			lines = append(lines, fmt.Sprintf(
				"Paper: Equity $%.2f | Realized $%.2f | Open: %d | Active Plans: %d",
				tSnap.PaperAccount.EquityUSD, tSnap.PaperAccount.RealizedPnLUSD, tSnap.PaperAccount.OpenPositionsCount, tSnap.ActiveCount,
			))
		}
	}
	return strings.Join(lines, "\n"), nil
}

func (h *coreTelegramHooks) PositionsSummary(ctx context.Context) (string, error) {
	var paperOpen []string
	var liveOpen []string
	if ts := h.store.loadedOrExistingTradeService(); ts != nil {
		tSnap, err := ts.GetSnapshot(ctx)
		if err != nil {
			return "", err
		}
		for _, p := range tSnap.PaperPositions {
			if p.Status == "open" && p.Quantity > 0 {
				paperOpen = append(paperOpen, fmt.Sprintf("- [PAPER] %s %s (%s) %.4f @ %.4f | mark %.4f | uPnL $%.2f", strings.ToUpper(p.Side), p.Symbol, p.Venue, p.Quantity, p.EntryPrice, p.MarkPrice, p.UnrealizedPnLUSD))
			}
		}
	}
	if accs, err := h.store.ListVenueAccounts(ctx); err == nil {
		for _, acc := range accs {
			if acc.Venue != "hyperliquid" || acc.Policy.Frozen {
				continue
			}
			hlPos, pErr := h.store.FetchVenueAccountPositions(ctx, acc.ID)
			if pErr != nil {
				continue
			}
			for _, p := range hlPos {
				if p.Quantity > 0 {
					liveOpen = append(liveOpen, fmt.Sprintf("- [LIVE:%s] %s %s %.4f @ %.4f | mark %.4f | uPnL $%.2f", acc.Name, strings.ToUpper(p.Side), p.Symbol, p.Quantity, p.EntryPrice, p.MarkPrice, p.UnrealizedPnL))
				}
			}
		}
	}
	total := len(paperOpen) + len(liveOpen)
	if total == 0 {
		return "No open paper or live positions.", nil
	}
	lines := make([]string, 0, total+1)
	if len(liveOpen) == 0 {
		lines = append(lines, fmt.Sprintf("Open Paper Positions (%d):", len(paperOpen)))
	} else {
		lines = append(lines, fmt.Sprintf("Open Positions (%d):", total))
	}
	lines = append(lines, paperOpen...)
	lines = append(lines, liveOpen...)
	return strings.Join(lines, "\n"), nil
}

func (h *coreTelegramHooks) PnLSummary(ctx context.Context) (string, error) {
	var lines []string
	if ts := h.store.loadedOrExistingTradeService(); ts != nil {
		if tSnap, err := ts.GetSnapshot(ctx); err == nil && tSnap.PaperAccount != nil {
			lines = append(lines, fmt.Sprintf(
				"Paper Account: Equity $%.2f | Realized $%.2f | Unrealized $%.2f | Open: %d",
				tSnap.PaperAccount.EquityUSD,
				tSnap.PaperAccount.RealizedPnLUSD,
				tSnap.PaperAccount.UnrealizedPnLUSD,
				tSnap.PaperAccount.OpenPositionsCount,
			))
		}
	}
	if accs, err := h.store.ListVenueAccounts(ctx); err == nil {
		for _, acc := range accs {
			if acc.Venue != "hyperliquid" {
				continue
			}
			balAcc, bErr := h.store.FetchVenueAccountBalance(ctx, acc.ID)
			if bErr == nil {
				acc = balAcc
			}
			var uPnL float64
			openCount := acc.OpenPositions
			if hlPos, pErr := h.store.FetchVenueAccountPositions(ctx, acc.ID); pErr == nil {
				openCount = len(hlPos)
				for _, p := range hlPos {
					uPnL += p.UnrealizedPnL
				}
			}
			lines = append(lines, fmt.Sprintf(
				"Live HL (%s): Value $%.2f | uPnL $%.2f | Open: %d",
				acc.Name, acc.AccountValueUSD, uPnL, openCount,
			))
		}
	}
	if eng := h.store.currentTasksEngine(); eng != nil {
		if list, err := eng.Store().ListTasks(ctx, tasks.TaskFilter{GoalDomain: tasks.GoalTrading, Limit: 20}); err == nil && len(list) > 0 {
			nowUTC := h.store.now().UTC()
			dayStart := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC).Unix()
			for _, t := range list {
				if t.Constraints.DailyLossCapUSD > 0 {
					lossMicro, _ := eng.Store().DailyLossMicroUSD(ctx, t.ID, dayStart)
					lines = append(lines, fmt.Sprintf("Task %s [%s]: daily loss $%.2f / $%.2f", t.Name, t.Status, float64(lossMicro)/1e6, t.Constraints.DailyLossCapUSD))
				}
			}
		}
	}
	if len(lines) == 0 {
		return "No paper, live Hyperliquid, or trading task PnL recorded yet.", nil
	}
	return strings.Join(lines, "\n"), nil
}

func normalizeTelegramSymbol(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if idx := strings.Index(s, ":"); idx >= 0 {
		s = strings.TrimSpace(s[idx+1:])
	}
	for _, suf := range []string{"-PERP", "-USDC", "-USD", "/USDC", "/USDT", "/USD"} {
		s = strings.TrimSuffix(s, suf)
	}
	return strings.TrimSpace(s)
}

func (h *coreTelegramHooks) ClosePosition(ctx context.Context, symbol, scope string, confirmed bool) (string, error) {
	rawSym := strings.TrimSpace(symbol)
	if rawSym == "" {
		return "", errors.New("symbol or 'all' is required")
	}
	mode := strings.ToLower(strings.TrimSpace(scope))
	if mode == "" {
		mode = "paper"
	}
	normSym := normalizeTelegramSymbol(rawSym)
	isAll := strings.EqualFold(rawSym, "all")

	if mode == "live" {
		if isAll && !confirmed {
			return "", errors.New("closing all live positions requires CONFIRM: /close all live CONFIRM")
		}
		accs, err := h.store.ListVenueAccounts(ctx)
		if err != nil {
			return "", err
		}
		var closed []string
		for _, acc := range accs {
			if acc.Venue != "hyperliquid" || acc.Policy.Frozen {
				continue
			}
			hlPos, pErr := h.store.FetchVenueAccountPositions(ctx, acc.ID)
			if pErr != nil {
				continue
			}
			for _, pos := range hlPos {
				if pos.Quantity <= 0 {
					continue
				}
				if !isAll && normalizeTelegramSymbol(pos.Symbol) != normSym && !strings.EqualFold(pos.Symbol, rawSym) {
					continue
				}
				receipt, cErr := h.store.CloseHyperliquidPosition(ctx, acc.ID, HyperliquidPositionActionRequest{Symbol: pos.Symbol})
				if cErr != nil {
					return "", cErr
				}
				closed = append(closed, fmt.Sprintf("[LIVE:%s] %s order=%s", acc.Name, pos.Symbol, receipt.VenueOrderID))
			}
		}
		if len(closed) == 0 {
			return "", fmt.Errorf("no open live Hyperliquid position matching %q", rawSym)
		}
		return "Closed live position(s):\n- " + strings.Join(closed, "\n- "), nil
	}

	ts := h.store.loadedOrExistingTradeService()
	if ts == nil {
		return "", errors.New("paper trade service unavailable")
	}
	snap, err := ts.GetSnapshot(ctx)
	if err != nil {
		return "", err
	}
	var closed []string
	for _, pos := range snap.PaperPositions {
		if pos.Status != "open" || pos.Quantity <= 0 {
			continue
		}
		if !isAll && !strings.EqualFold(pos.ID, rawSym) && !strings.EqualFold(pos.Symbol, rawSym) && normalizeTelegramSymbol(pos.Symbol) != normSym {
			continue
		}
		res, cErr := ts.ClosePaperPosition(ctx, pos.ID, 0)
		if cErr != nil {
			return "", cErr
		}
		closed = append(closed, fmt.Sprintf("[PAPER] %s %.4f Realized $%.2f", res.Symbol, res.Quantity, res.RealizedPnLUSD))
	}
	if len(closed) == 0 {
		return "", fmt.Errorf("no open paper position matching %q", rawSym)
	}
	return "Closed paper position(s):\n- " + strings.Join(closed, "\n- "), nil
}

func (h *coreTelegramHooks) SetAutomationState(ctx context.Context, action, reason, actor string) (automation.ControlState, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	if act == automation.StateActionUnkill {
		return automation.ControlState{}, errors.New("clearing global emergency kill switch requires owner step-up in the local UI")
	}
	st, err := h.autoSvc.SetState(ctx, action, reason, actor)
	if err == nil && act == automation.StateActionKill {
		_, _ = h.store.syncGlobalKill(ctx, true, reason, actor)
	}
	return st, err
}

func (h *coreTelegramHooks) ListTasksSummary(ctx context.Context) (string, error) {
	eng, err := h.store.tasksEngine()
	if err != nil {
		return "", err
	}
	list, err := eng.Store().ListTasks(ctx, tasks.TaskFilter{Limit: 12})
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "No universal tasks configured.", nil
	}
	lines := make([]string, 0, len(list)+1)
	lines = append(lines, fmt.Sprintf("Universal Tasks (%d):", len(list)))
	for _, t := range list {
		lines = append(lines, fmt.Sprintf("- %s [%s/%s/%s] %s (runs=%d)", t.ID, t.GoalDomain, t.ExecMode, t.Status, t.Name, t.RunCount))
	}
	return strings.Join(lines, "\n"), nil
}

func (h *coreTelegramHooks) ControlTask(ctx context.Context, action, id, reason, _ string) (string, error) {
	eng, err := h.store.tasksEngine()
	if err != nil {
		return "", err
	}
	switch action {
	case "pause":
		t, err := eng.Pause(ctx, id, reason)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Task %s paused (%s).", t.Name, t.ID), nil
	case "activate":
		cur, err := eng.Store().GetTask(ctx, id)
		if err != nil {
			return "", err
		}
		if cur.NeedsOwnerStepUpToActivate() {
			return "", errors.New("activating live/autonomous or tainted tasks requires owner confirmation in local UI")
		}
		t, err := eng.Activate(ctx, id)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Task %s activated (%s).", t.Name, t.ID), nil
	default:
		return "", fmt.Errorf("unsupported task action %q", action)
	}
}

func (h *coreTelegramHooks) TaskLogsSummary(ctx context.Context, id string) (string, error) {
	eng, err := h.store.tasksEngine()
	if err != nil {
		return "", err
	}
	logs, err := eng.Store().ListLogs(ctx, id, 8)
	if err != nil {
		return "", err
	}
	if len(logs) == 0 {
		return fmt.Sprintf("No logs recorded for task %s.", id), nil
	}
	lines := make([]string, 0, len(logs)+1)
	lines = append(lines, fmt.Sprintf("Task Logs (%s):", id))
	for _, l := range logs {
		lines = append(lines, fmt.Sprintf("- [%s/%s] %s", strings.ToUpper(l.Level), l.Stage, l.Message))
	}
	return strings.Join(lines, "\n"), nil
}

func (h *coreTelegramHooks) CreateDraftTaskFromTemplate(ctx context.Context, templateID, actor string) (string, error) {
	eng, err := h.store.tasksEngine()
	if err != nil {
		return "", err
	}
	created, err := eng.InstantiateTemplate(ctx, templateID, tasks.Task{
		Status:     tasks.StatusDraft,
		CreatedVia: "telegram",
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Draft task created: %s (%s) [status=%s]. Review & activate in UI.", created.Name, created.ID, created.Status), nil
}

func (h *HTTPHandler) automationAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "automation", 180) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	autoSvc, err := h.store.automationService()
	if err != nil {
		writeError(w, 500, "automation service unavailable")
		return
	}
	tgSvc, err := h.store.telegramService()
	if err != nil {
		writeError(w, 500, "telegram controller unavailable")
		return
	}

	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/automation/"), "/")
	q := r.URL.Query()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	switch {
	case rel == "state":
		switch r.Method {
		case http.MethodGet:
			st, err := autoSvc.GetState(ctx)
			if err != nil {
				writeError(w, 500, "automation state unavailable")
				return
			}
			writeJSON(w, 200, st)
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Action string `json:"action"`
				Reason string `json:"reason"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			act := strings.ToLower(strings.TrimSpace(in.Action))
			autoCtx := ctx
			if act == automation.StateActionUnkill {
				if hasPW, _ := h.store.hasPassword(ctx); hasPW {
					var ok bool
					autoCtx, ok = h.requireStepUpCtx(w, r, token, "unfreeze", "global")
					if !ok {
						return
					}
				}
			}
			st, err := autoSvc.SetState(autoCtx, in.Action, in.Reason, "owner")
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			if act == automation.StateActionKill {
				_, _ = h.store.syncGlobalKill(autoCtx, true, in.Reason, "owner")
			} else if act == automation.StateActionUnkill {
				_, _ = h.store.syncGlobalKill(autoCtx, false, in.Reason, "owner")
			}
			writeJSON(w, 200, st)
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "triggers":
		switch r.Method {
		case http.MethodGet:
			items, err := autoSvc.ListTriggers(ctx)
			if err != nil {
				writeError(w, 500, "triggers unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"triggers": items, "count": len(items)})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in automation.TriggerInput
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			saved, err := autoSvc.SaveTrigger(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, saved)
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "triggers/") && strings.HasSuffix(rel, "/test"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "triggers/"), "/test")
		var in struct {
			DryRun bool `json:"dryRun"`
		}
		if strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") && r.ContentLength != 0 {
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
		}
		res, err := autoSvc.EvaluateTrigger(ctx, id, in.DryRun, true)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, 404, "trigger not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case strings.HasPrefix(rel, "triggers/") && !strings.Contains(strings.TrimPrefix(rel, "triggers/"), "/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "triggers/")
		deleted, err := autoSvc.DeleteTrigger(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "trigger not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})

	case rel == "evaluate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		sweep, err := autoSvc.EvaluateNow(ctx)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, sweep)

	case rel == "notifications":
		switch r.Method {
		case http.MethodGet:
			limit, err := queryPositiveInt(q.Get("limit"), 50, 200)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			unreadOnly := q.Get("unreadOnly") == "1" || strings.EqualFold(q.Get("unreadOnly"), "true")
			list, err := autoSvc.ListNotifications(ctx, automation.NotificationFilter{
				UnreadOnly: unreadOnly,
				Severity:   q.Get("severity"),
				Source:     q.Get("source"),
				Limit:      limit,
			})
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, list)
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Source      string  `json:"source"`
				Category    string  `json:"category"`
				Kind        string  `json:"kind"`
				Severity    string  `json:"severity"`
				Tone        string  `json:"tone"`
				Sound       string  `json:"sound"`
				EventKey    string  `json:"eventKey"`
				Title       string  `json:"title"`
				Body        string  `json:"body"`
				Ticker      string  `json:"ticker"`
				Venue       string  `json:"venue"`
				TxSignature string  `json:"txSignature"`
				ActionRoute string  `json:"actionRoute"`
				ActionLabel string  `json:"actionLabel"`
				DedupeKey   string  `json:"dedupeKey"`
				Urgency     float64 `json:"urgency"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			if strings.TrimSpace(in.Title) == "" {
				writeError(w, 400, "title is required")
				return
			}
			saved, err := autoSvc.RecordNotification(ctx, automation.Notification{
				Source:      in.Source,
				Category:    in.Category,
				Kind:        in.Kind,
				Severity:    in.Severity,
				Tone:        in.Tone,
				Sound:       in.Sound,
				EventKey:    in.EventKey,
				Title:       in.Title,
				Body:        in.Body,
				Ticker:      in.Ticker,
				Venue:       in.Venue,
				TxSignature: in.TxSignature,
				ActionRoute: in.ActionRoute,
				ActionLabel: in.ActionLabel,
				DedupeKey:   in.DedupeKey,
				Urgency:     in.Urgency,
			})
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, saved)
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			deleted, err := autoSvc.ClearNotifications(ctx, q.Get("source"))
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]int{"deleted": deleted})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "notifications/preferences":
		switch r.Method {
		case http.MethodGet:
			prefs, err := autoSvc.GetNotificationPreferences(ctx)
			if err != nil {
				writeError(w, 500, "notification preferences unavailable")
				return
			}
			writeJSON(w, 200, prefs)
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in automation.NotificationPreferences
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			prefs, err := autoSvc.SaveNotificationPreferences(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, prefs)
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "notifications/read":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			ID  string `json:"id"`
			All bool   `json:"all"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		updated, err := autoSvc.MarkNotificationsRead(ctx, in.ID, in.All)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]int{"updated": updated})

	case rel == "notifications/test":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var in struct {
			Source      string `json:"source"`
			Severity    string `json:"severity"`
			Tone        string `json:"tone"`
			Sound       string `json:"sound"`
			Title       string `json:"title"`
			Body        string `json:"body"`
			Ticker      string `json:"ticker"`
			Venue       string `json:"venue"`
			ActionRoute string `json:"actionRoute"`
			ActionLabel string `json:"actionLabel"`
		}
		if strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") && r.ContentLength != 0 {
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
		}
		src := automation.InferNotificationSource(in.Source, "test")
		title := strings.TrimSpace(in.Title)
		if title == "" {
			title = fmt.Sprintf("Test notification (%s)", src)
		}
		body := strings.TrimSpace(in.Body)
		if body == "" {
			body = "Live delivery check via notification stream, audio, and inbox."
		}
		actionRoute := strings.TrimSpace(in.ActionRoute)
		if actionRoute == "" {
			switch src {
			case automation.SourceTrade:
				actionRoute = "trade"
			case automation.SourceMine:
				actionRoute = "mine"
			case automation.SourceTasks:
				actionRoute = "tasks"
			case automation.SourceNews:
				actionRoute = "news"
			case automation.SourceWallets:
				actionRoute = "wallets"
			case automation.SourceChat:
				actionRoute = "chat"
			default:
				actionRoute = "notifications/inbox"
			}
		}
		saved, err := autoSvc.RecordTestNotification(ctx, automation.Notification{
			Source:      src,
			Category:    "test",
			Kind:        "test",
			Severity:    in.Severity,
			Tone:        in.Tone,
			Sound:       in.Sound,
			Title:       title,
			Body:        body,
			Ticker:      strings.TrimSpace(in.Ticker),
			Venue:       strings.TrimSpace(in.Venue),
			ActionRoute: actionRoute,
			ActionLabel: strings.TrimSpace(in.ActionLabel),
			Urgency:     0.8,
		})
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, saved)

	case rel == "webhook":
		switch r.Method {
		case http.MethodGet:
			cfg, err := autoSvc.GetWebhookConfig(ctx)
			if err != nil {
				writeError(w, 500, "webhook configuration unavailable")
				return
			}
			writeJSON(w, 200, cfg)
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in automation.WebhookInput
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			cfg, err := autoSvc.SaveWebhookConfig(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, cfg)
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "webhook/test":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		cfg, err := autoSvc.SendWebhookTest(ctx)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, cfg)

	case rel == "inbound-webhook":
		switch r.Method {
		case http.MethodGet:
			cfg, err := autoSvc.GetInboundWebhookConfig(ctx)
			if err != nil {
				writeError(w, 500, "inbound webhook configuration unavailable")
				return
			}
			writeJSON(w, 200, cfg)
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in automation.InboundWebhookInput
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			cfg, err := autoSvc.SaveInboundWebhookConfig(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, cfg)
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "inbound-webhook/rotate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		resp, err := autoSvc.RotateInboundWebhookSecret(ctx)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, resp)

	case rel == "telegram":
		switch r.Method {
		case http.MethodGet:
			cfg, err := tgSvc.GetConfig(ctx)
			if err != nil {
				writeError(w, 500, "telegram configuration unavailable")
				return
			}
			writeJSON(w, 200, cfg)
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in telegram.ConfigInput
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			cfg, err := tgSvc.SaveConfig(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, cfg)
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "telegram/test":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		cfg, err := tgSvc.SendTest(ctx)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, cfg)

	case rel == "telegram/simulate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			ChatID int64  `json:"chatId"`
			Text   string `json:"text"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		reply, err := tgSvc.SimulateCommand(ctx, in.ChatID, in.Text)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		autoSvc.PublishStream(automation.StreamEvent{
			Type:      "telegram_command",
			Timestamp: h.store.now().UTC().UnixMilli(),
			Command:   reply.Command,
		})
		writeJSON(w, 200, reply)

	case rel == "stream":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		h.automationStreamSSE(w, r, token, autoSvc)

	default:
		writeError(w, 404, "unknown automation operation")
	}
}

func (h *HTTPHandler) handleTradingViewWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.allowRate(r, "tv-webhook", 60) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 32*1024+1))
	if err != nil {
		writeError(w, 400, "failed to read webhook body")
		return
	}
	if len(raw) > 32*1024 {
		writeError(w, 413, "webhook payload too large")
		return
	}
	autoSvc, err := h.store.automationService()
	if err != nil {
		writeError(w, 500, "automation service unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	cfg, err := autoSvc.GetInboundWebhookConfig(ctx)
	if err != nil {
		writeError(w, 500, "inbound webhook configuration unavailable")
		return
	}
	if !cfg.Enabled || !cfg.HasSecret {
		writeError(w, 403, "inbound TradingView webhook is disabled")
		return
	}
	alert, bodySecret, norm, pErr := automation.ParseTradingViewWebhookPayload(raw, cfg.DefaultVenue)
	if pErr != nil {
		writeError(w, 400, pErr.Error())
		return
	}
	if _, vErr := autoSvc.VerifyInboundWebhookRequest(
		ctx,
		r.Header.Get("X-Fased-Webhook-Secret"),
		r.Header.Get("X-Fased-Signature-256"),
		bodySecret,
		raw,
	); vErr != nil {
		writeError(w, 403, vErr.Error())
		return
	}
	if len(cfg.AllowedSymbols) > 0 {
		allowed := false
		for _, sym := range cfg.AllowedSymbols {
			if strings.EqualFold(strings.TrimSpace(sym), alert.Symbol) {
				allowed = true
				break
			}
		}
		if !allowed {
			writeError(w, 403, "symbol not allowed by inbound webhook policy")
			return
		}
	}
	if !automation.CheckInboundWebhookReplay(h.store.instanceID, alert.AlertID, h.store.now().Unix()) {
		writeError(w, 409, "duplicate alertId ignored")
		return
	}
	st, err := autoSvc.GetState(ctx)
	if err == nil && (st.KillSwitchActive || st.Paused) {
		writeError(w, 409, "automation is paused or kill switch is active")
		return
	}
	normJSON, _ := json.Marshal(norm)
	autoSvc.RecordInboundWebhookDelivery(ctx, fmt.Sprintf("%s %s %s", strings.ToUpper(alert.Side), alert.Symbol, alert.Venue))
	autoSvc.PublishStream(automation.StreamEvent{
		Type:      "inbound_webhook",
		Timestamp: h.store.now().UTC().UnixMilli(),
	})

	eng, err := h.store.tasksEngine()
	if err != nil {
		writeError(w, 500, "tasks engine unavailable")
		return
	}
	if alert.TaskID != "" {
		t, gErr := eng.Store().GetTask(ctx, alert.TaskID)
		if gErr != nil {
			writeError(w, 404, "target task not found")
			return
		}
		if t.Status != tasks.StatusActive {
			writeError(w, 409, fmt.Sprintf("target task is %s (must be active)", t.Status))
			return
		}
		run, rErr := eng.RunTaskNow(ctx, alert.TaskID, tasks.RunInput{
			TriggerSource:    "webhook:tradingview",
			EventTopic:       "webhook.tradingview",
			EventPayloadJSON: string(normJSON),
		})
		if rErr != nil {
			writeError(w, 400, rErr.Error())
			return
		}
		writeJSON(w, 200, map[string]any{
			"ok":     true,
			"alert":  alert,
			"taskId": alert.TaskID,
			"runId":  run.ID,
			"status": run.Status,
		})
		return
	}
	dispatched := eng.EmitEvent(ctx, "webhook.tradingview", string(normJSON))
	writeJSON(w, 200, map[string]any{
		"ok":             true,
		"alert":          alert,
		"dispatchedRuns": dispatched,
	})
}

func (h *HTTPHandler) automationStreamSSE(w http.ResponseWriter, r *http.Request, token string, autoSvc *automation.Service) {
	streamCtx, releaseStream, ok := h.acquireSSEStream(w, r, token)
	if !ok {
		return
	}
	defer releaseStream()

	snapCtx, cancel := context.WithTimeout(streamCtx, 10*time.Second)
	st, err := autoSvc.GetState(snapCtx)
	ntfs, nErr := autoSvc.ListNotifications(snapCtx, automation.NotificationFilter{Limit: 15})
	cancel()
	if err != nil || nErr != nil {
		writeError(w, 500, "automation snapshot unavailable")
		return
	}

	subCh, unsubscribe := autoSvc.Subscribe()
	defer unsubscribe()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)
	writeSSE := func(eventName string, payload any) bool {
		raw, mErr := json.Marshal(payload)
		if mErr != nil {
			return false
		}
		if _, wErr := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, raw); wErr != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	if !writeSSE("ready", map[string]any{
		"state":         st,
		"notifications": ntfs.Notifications,
		"unreadCount":   ntfs.UnreadCount,
		"timestamp":     h.store.now().UTC().UnixMilli(),
	}) {
		return
	}

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-streamCtx.Done():
			return
		case <-heartbeat.C:
			if !writeSSE("heartbeat", map[string]any{"timestamp": time.Now().UTC().UnixMilli()}) {
				return
			}
		case evt, ok := <-subCh:
			if !ok {
				return
			}
			evtName := evt.Type
			if evtName == "" {
				evtName = "event"
			}
			if !writeSSE(evtName, evt) {
				return
			}
		}
	}
}

func toolListEventTriggers(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct{}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.automationService()
	if err != nil {
		return nil, err
	}
	st, err := svc.GetState(ctx)
	if err != nil {
		return nil, err
	}
	items, err := svc.ListTriggers(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"state":    st,
		"triggers": items,
		"count":    len(items),
	}, nil
}

func toolListNotifications(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		UnreadOnly bool   `json:"unreadOnly"`
		Severity   string `json:"severity"`
		Limit      int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.automationService()
	if err != nil {
		return nil, err
	}
	return svc.ListNotifications(ctx, automation.NotificationFilter{
		UnreadOnly: args.UnreadOnly,
		Severity:   args.Severity,
		Limit:      args.Limit,
	})
}
