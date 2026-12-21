package telegram

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
)

// Workspace implements the bot hooks. Live access is limited to account reads and closing a position.
type Workspace struct {
	Automation *automation.Service
	Approvals  interface {
		ListPendingApprovals(context.Context, int) ([]agents.AgentApproval, error)
		IsApprovalTainted(context.Context, string) bool
		GetApproval(context.Context, string) (agents.AgentApproval, error)
	}
	InstanceID  func() string
	Now         func() time.Time
	Accounts    func() ([]tradeaccounts.VenueAccountPublic, error)
	Trade       func() *trade.Service
	Tasks       func() (*tasks.Engine, error)
	LoadedTasks func() *tasks.Engine
	Decide      func(context.Context, string, string, string) (agents.AgentApproval, error)
	Kill        func(context.Context, string, string) error
	Positions   func(context.Context, string) ([]tradeaccounts.VenuePosition, error)
	Balance     func(context.Context, string) (tradeaccounts.VenueAccountPublic, error)
	CloseLive   func(context.Context, string, string) (trade.LiveExecReceipt, error)
}

func (h *Workspace) StatusSummary(ctx context.Context) (StatusSnapshot, error) {
	st, err := h.Automation.GetState(ctx)
	if err != nil {
		return StatusSnapshot{}, err
	}
	triggers, err := h.Automation.ListTriggers(ctx)
	if err != nil {
		return StatusSnapshot{}, err
	}
	enabledCount := 0
	for _, tr := range triggers {
		if tr.Enabled {
			enabledCount++
		}
	}
	ntfs, err := h.Automation.ListNotifications(ctx, automation.NotificationFilter{UnreadOnly: true, Limit: 1})
	if err != nil {
		return StatusSnapshot{}, err
	}
	approvals, err := h.Approvals.ListPendingApprovals(ctx, 25)
	if err != nil {
		approvals = nil
	}
	pendingCount := len(approvals)
	financialLive := false
	if accs, aErr := h.Accounts(); aErr == nil {
		for _, acc := range accs {
			if !acc.Policy.Frozen && (acc.HasCredentials || acc.CustodyV2Managed) {
				financialLive = true
				break
			}
		}
	}
	return StatusSnapshot{
		InstanceID:       h.InstanceID(),
		AutomationState:  st,
		EnabledTriggers:  enabledCount,
		UnreadAlerts:     ntfs.UnreadCount,
		PendingApprovals: pendingCount,
		FinancialLive:    financialLive,
	}, nil
}

func (h *Workspace) ListRecentAlerts(ctx context.Context, limit int) ([]automation.Notification, error) {
	res, err := h.Automation.ListNotifications(ctx, automation.NotificationFilter{Limit: limit})
	if err != nil {
		return nil, err
	}
	return res.Notifications, nil
}

func (h *Workspace) ListPendingApprovals(ctx context.Context) ([]PendingApprovalBrief, error) {
	items, err := h.Approvals.ListPendingApprovals(ctx, 10)
	if err != nil {
		items = nil
	}
	out := make([]PendingApprovalBrief, 0, len(items))
	for _, ap := range items {
		apTainted := h.Approvals.IsApprovalTainted(ctx, ap.ID)
		out = append(out, PendingApprovalBrief{
			ID:           ap.ID,
			ToolName:     ap.ToolName,
			Title:        ap.Title,
			Summary:      ap.Summary,
			AllowButtons: agents.AllowTelegramButtonsForApproval(ap.ToolName, ap.PayloadJSON, apTainted),
		})
	}
	return out, nil
}

func (h *Workspace) ResolveApproval(ctx context.Context, id, decisionArg, note string) (string, error) {
	st, err := h.Automation.GetState(ctx)
	if err != nil {
		return "", err
	}
	if st.KillSwitchActive && decisionArg == "approve" {
		return "", errors.New("kill switch is active; clear kill switch before approving actions")
	}
	ap, err := h.Approvals.GetApproval(ctx, id)
	if err == nil {
		if ap.ToolName == "request_secret" {
			return "", errors.New("request_secret approvals cannot be submitted over Telegram; enter secrets only in local Fased UI")
		}
		if decisionArg == "approve" {
			apTainted := h.Approvals.IsApprovalTainted(ctx, id)
			if !agents.AllowTelegramButtonsForApproval(ap.ToolName, ap.PayloadJSON, apTainted) {
				return "", errors.New("high-risk or tainted approvals cannot be approved over Telegram; review and confirm inside Fased UI")
			}
		}
		res, rErr := h.Decide(ctx, id, decisionArg, note)
		if rErr != nil {
			return "", rErr
		}
		return fmt.Sprintf("Approval %s marked %s (%s).", res.ID, res.Status, res.ToolName), nil
	}
	return "", err
}

func (h *Workspace) BriefSummary(ctx context.Context) (string, error) {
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
	if ts := h.Trade(); ts != nil {
		if tSnap, tErr := ts.GetSnapshot(ctx); tErr == nil && tSnap.PaperAccount != nil {
			lines = append(lines, fmt.Sprintf(
				"Paper: Equity $%.2f | Realized $%.2f | Open: %d | Active Plans: %d",
				tSnap.PaperAccount.EquityUSD, tSnap.PaperAccount.RealizedPnLUSD, tSnap.PaperAccount.OpenPositionsCount, tSnap.ActiveCount,
			))
		}
	}
	return strings.Join(lines, "\n"), nil
}

func (h *Workspace) PositionsSummary(ctx context.Context) (string, error) {
	var paperOpen []string
	var liveOpen []string
	if ts := h.Trade(); ts != nil {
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
	if accs, err := h.Accounts(); err == nil {
		for _, acc := range accs {
			if acc.Venue != "hyperliquid" || acc.Policy.Frozen {
				continue
			}
			hlPos, pErr := h.Positions(ctx, acc.ID)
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

func (h *Workspace) PnLSummary(ctx context.Context) (string, error) {
	var lines []string
	if ts := h.Trade(); ts != nil {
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
	if accs, err := h.Accounts(); err == nil {
		for _, acc := range accs {
			if acc.Venue != "hyperliquid" {
				continue
			}
			balAcc, bErr := h.Balance(ctx, acc.ID)
			if bErr == nil {
				acc = balAcc
			}
			var uPnL float64
			openCount := acc.OpenPositions
			if hlPos, pErr := h.Positions(ctx, acc.ID); pErr == nil {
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
	if eng := h.LoadedTasks(); eng != nil {
		if list, err := eng.Store().ListTasks(ctx, tasks.TaskFilter{GoalDomain: tasks.GoalTrading, Limit: 20}); err == nil && len(list) > 0 {
			nowUTC := h.Now().UTC()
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

func (h *Workspace) ClosePosition(ctx context.Context, symbol, scope string, confirmed bool) (string, error) {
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
		accs, err := h.Accounts()
		if err != nil {
			return "", err
		}
		var closed []string
		for _, acc := range accs {
			if acc.Venue != "hyperliquid" || acc.Policy.Frozen {
				continue
			}
			hlPos, pErr := h.Positions(ctx, acc.ID)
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
				receipt, cErr := h.CloseLive(ctx, acc.ID, pos.Symbol)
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

	ts := h.Trade()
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

func (h *Workspace) SetAutomationState(ctx context.Context, action, reason, actor string) (automation.ControlState, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	if act == automation.StateActionUnkill {
		return automation.ControlState{}, errors.New("clearing global emergency kill switch requires owner step-up in the local UI")
	}
	if act == automation.StateActionKill {
		if err := h.Kill(ctx, reason, actor); err != nil {
			return automation.ControlState{}, err
		}
		return h.Automation.GetState(ctx)
	}
	return h.Automation.SetState(ctx, action, reason, actor)
}

func (h *Workspace) ListTasksSummary(ctx context.Context) (string, error) {
	eng, err := h.Tasks()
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

func (h *Workspace) ControlTask(ctx context.Context, action, id, reason, _ string) (string, error) {
	eng, err := h.Tasks()
	if err != nil {
		return "", err
	}
	if action != "activate" && action != "pause" {
		return "", fmt.Errorf("unsupported task action %q", action)
	}
	control, _, err := eng.ReviewControl(ctx, tasks.Control{Action: action, TaskID: id, Reason: reason})
	if err != nil {
		return "", err
	}
	result, err := eng.ApplyControl(ctx, control, false)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Task %s %s (%s).", result.Task.Name, result.Status, result.Task.ID), nil
}

func (h *Workspace) TaskLogsSummary(ctx context.Context, id string) (string, error) {
	eng, err := h.Tasks()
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

func (h *Workspace) CreateDraftTaskFromTemplate(ctx context.Context, templateID, actor string) (string, error) {
	eng, err := h.Tasks()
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
