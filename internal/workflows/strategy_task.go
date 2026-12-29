package workflows

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

// One immutable strategy identity links historical bot fills to the Task ledger.
func strategyDraft(b trade.TradeBot, network string) tasks.Task {
	t := tasks.Task{ID: b.ID, Name: b.Name, CreatedVia: "trade", Status: tasks.StatusDraft, GoalDomain: tasks.GoalTrading,
		GoalObjective: fmt.Sprintf("%s · %s %s · %s", b.Kind, b.Venue, b.Symbol, b.Interval),
		ScheduleKind:  tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 15},
		ExecMode: tasks.ExecStandalone, ApprovalPolicy: tasks.ApprovalAuto,
		ExecutionBinding: tasks.ExecutionBinding{AccountID: b.AccountID, Venue: b.Venue, Symbol: b.Symbol, Cluster: network},
		Attachments:      tasks.TaskAttachments{StrategyID: b.ID, ScriptID: b.ScriptID, PersonaID: b.AgentID},
		Constraints:      tasks.TaskConstraints{MaxSpendUSD: b.MaxNotionalUSD}}
	if b.ExecutionMode == trade.ExecutionModeLive {
		t.Constraints.MaxRuns = 1
	}
	return t
}

func matchesStrategy(t tasks.Task, b trade.TradeBot) bool {
	return t.ID == b.ID && t.GoalDomain == tasks.GoalTrading && t.CreatedVia == "trade" && t.Attachments.StrategyID == b.ID &&
		t.Attachments.ScriptID == b.ScriptID && t.Attachments.PersonaID == b.AgentID && t.ExecutionBinding.OrderAccount() == b.AccountID &&
		t.ExecutionBinding.Venue == b.Venue && t.ExecutionBinding.Symbol == b.Symbol && t.ExecMode == tasks.ExecStandalone && t.WorkflowGraph == nil && !t.Tainted
}

// StrategyTask adapts the Trade controls to Tasks. Old running flags never
// activate a draft, and a live strategy always needs the Tasks owner review.
func (s Runtime) StrategyTask(ctx context.Context, b trade.TradeBot, action, network string) (trade.TradeBot, error) {
	e, err := s.Tasks()
	if err != nil {
		return b, err
	}
	t, err := e.GetTask(ctx, b.ID)
	b.Status, b.DeploymentID, b.ScriptDigest = trade.BotStatusPaused, "", ""
	if errors.Is(err, sql.ErrNoRows) {
		if b.TaskLinked && action == "start" {
			return b, errors.New("strategy Task removed, create a new deployment")
		}
		if action != "ensure" && action != "start" {
			return b, nil
		}
		t, err = e.CreateTask(ctx, strategyDraft(b, network))
	}
	if err != nil {
		return b, err
	}
	if !matchesStrategy(t, b) {
		if action == "read" {
			b.LastError = "Review changed strategy in Tasks"
			return b, nil
		}
		return b, errors.New("strategy binding changed, review in Tasks")
	}
	switch action {
	case "start":
		if b.ExecutionMode != trade.ExecutionModePaper || t.ExecutionBinding.Cluster != network {
			return b, errors.New("review and activate this strategy in Tasks")
		}
		if t.Status != tasks.StatusActive {
			review, current, reviewErr := e.ReviewControl(ctx, tasks.Control{Action: "activate", TaskID: t.ID})
			if reviewErr != nil {
				return b, reviewErr
			}
			if !matchesStrategy(current, b) || current.ExecutionBinding.Cluster != network {
				return b, tasks.ErrReviewRequired
			}
			t, err = e.StartPaperStrategy(ctx, review)
		}
	case "pause":
		t, err = e.Pause(ctx, t.ID, "Paused in Trade")
	case "stop":
		t, err = e.StopTask(ctx, t.ID, "Stopped in Trade")
	}
	if err != nil {
		return b, err
	}
	switch t.Status {
	case tasks.StatusActive:
		b.Status = trade.BotStatusRunning
		b.ScriptDigest = t.Attachments.ScriptDigests[b.ScriptID]
	case tasks.StatusStopped, tasks.StatusCompleted:
		b.Status = trade.BotStatusStopped
	}
	b.LastError = t.LastError
	return b, nil
}

func (s Runtime) runStrategy(ctx context.Context, t tasks.Task, input tasks.RunInput) (tasks.RunOutput, error) {
	var out tasks.RunOutput
	if err := s.requireGrant(ctx, t); err != nil {
		return out, err
	}
	svc, err := s.Trade()
	if err != nil {
		return out, err
	}
	b, err := svc.Strategy(ctx, t.ID)
	if err != nil {
		return out, err
	}
	cap := t.Constraints.MaxSpendUSD
	if !matchesStrategy(t, b) || t.ApprovalPolicy != tasks.ApprovalAuto || !(cap > 0 && cap <= b.MaxNotionalUSD) {
		return out, errors.New("review strategy binding and order limit")
	}
	scope, err := svc.StrategyScope(ctx, b)
	if err != nil {
		return out, err
	}
	if scope.Network != t.ExecutionBinding.Cluster {
		return out, errors.New("strategy network changed")
	}
	b.ScriptDigest = t.Attachments.ScriptDigests[b.ScriptID]
	signal, side, note, bar, err := svc.StrategySignal(ctx, b, scope.Network)
	if err != nil {
		return out, err
	}
	if err = s.requireGrant(ctx, t); err != nil {
		return out, err
	}
	out = tasks.RunOutput{Status: "completed", ActionTaken: "strategy_hold", DecisionSummary: signal}
	if bar.Time <= b.LastBarTime {
		return out, nil
	}
	eng, err := s.Tasks()
	if err != nil {
		return out, err
	}
	// One outcome per candle even if the signal changes after a restart.
	claimed, err := eng.Store().ClaimTaskSignal(ctx, t.ID, "strategy", bar.Time, "decision")
	if err != nil || !claimed {
		return out, err
	}
	claimed, err = svc.ClaimStrategyBar(ctx, b.ID, bar.Time, signal)
	if err != nil || !claimed || side == "" {
		return out, err
	}
	// An agent may produce a signal, but the Task is the only order actor.
	if b.Kind == trade.BotKindAIAgent {
		current, err := svc.StrategyScope(ctx, b)
		if err != nil {
			return tasks.RunOutput{}, err
		}
		if current.Network != scope.Network || current.PolicyID != scope.PolicyID {
			return tasks.RunOutput{}, errors.New("agent policy changed")
		}
	}
	req := trade.OrderRequest{Venue: b.Venue, Symbol: b.Symbol, Interval: b.Interval, Strategy: trade.StrategyMarket, Side: side, Quantity: boundedQuantity(cap, bar.Close), EntryPrice: bar.Close, AgentNote: note}
	plan, _, _, err := s.RouteOrder(ctx, t, input.RunID, "strategy", req)
	if err != nil {
		return tasks.RunOutput{}, err
	}
	if plan == nil {
		return tasks.RunOutput{}, errors.New("missing strategy order receipt")
	}
	out.ActionTaken = "trade_order_routed"
	out.SignalEmitted = true
	out.DecisionSummary = routedOrderSummary(side, b.Symbol, cap, plan)
	if err := svc.RecordStrategyOrder(ctx, b.ID); err != nil {
		out.DecisionSummary += " (strategy count unavailable)"
	}
	return out, nil
}
