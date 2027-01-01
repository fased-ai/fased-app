package workflows

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
)

// PreviewHubSignal accepts a stored draft and the script payload independently
// verified by the caller. The ALO node has no explicit side or order size.
// Never interpret its intent, execute graph nodes or issue review evidence.
func (s Runtime) PreviewHubSignal(ctx context.Context, t tasks.Task, policy, expectedSource string) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if policy == "" || policy != t.PolicyHash || policy != tasks.ComputeTaskPolicyHash(t) {
		return nil, errors.New("draft changed, reload before preview")
	}
	id, interval, err := hubSignalPrefix(t)
	if err != nil {
		return nil, err
	}
	if expectedSource == "" || s.Lab == nil || s.Market == nil || s.Now == nil || workspaceFrame(ctx) != nil {
		return nil, errors.New("signal preview unavailable")
	}
	lab, err := s.Lab()
	if err != nil || lab == nil {
		return nil, errors.New("local scripts unavailable")
	}
	rec, ok, err := lab.GetScript(ctx, id)
	if err != nil || !ok || rec.ID != id || rec.Source != expectedSource || t.CheckSource(id, rec.Source) != nil {
		return nil, errors.New("install the matching verified Hub script before preview")
	}
	b := t.ExecutionBinding
	md, err := s.Market()
	if err != nil || md == nil {
		return nil, errors.New("market cache unavailable")
	}
	// ClosedWindow can backfill over the network. Only inspect the chart cache.
	asOf := s.Now().Unix()
	limit := strategyWindow(nil)
	cached, ok := md.CachedCandles(b.Venue, b.Symbol, interval, limit+1)
	if !ok {
		return nil, errors.New("open the matching chart to load candles before preview")
	}
	bars, err := marketdata.DecisionCandles(cached, interval, 0, asOf, limit, true)
	if err != nil || len(bars) == 0 {
		return nil, errors.New("complete closed candles required for preview")
	}
	res, err := evaluateStrategy(ctx, rec, bars, nil)
	if err != nil {
		return nil, errors.New("unable to evaluate the Hub script")
	}
	last := len(bars) - 1
	signal := res.Strategy.SignalAt(last)
	for _, sig := range res.Signals {
		if last >= len(sig.Bars) || !sig.Bars[last] {
			continue
		}
		switch sig.Kind {
		case "long", "short", "exit", "exit_long", "exit_short":
		default:
			return nil, errors.New("unsupported Hub signal")
		}
		if signal != "" && signal != sig.Kind {
			return nil, errors.New("conflicting Hub signals")
		}
		signal = sig.Kind
	}
	if signal == "" {
		signal = "hold"
	}
	return map[string]any{"mode": "signal_preview", "bars": len(bars), "scriptId": id, "symbol": b.Symbol, "interval": interval, "signal": signal, "summary": fmt.Sprintf("%s on %d closed bars", signal, len(bars))}, nil
}

func hubSignalPrefix(t tasks.Task) (string, string, error) {
	invalid := errors.New("choose an unbound standalone Hub signal draft")
	b, g := t.ExecutionBinding, t.WorkflowGraph
	if t.CreatedVia != "hub" || t.TemplateID == "" || t.ID == "" || !t.Tainted || t.Status != tasks.StatusDraft || t.GoalDomain != tasks.GoalTrading || t.ExecMode != tasks.ExecStandalone || t.ApprovalPolicy != tasks.ApprovalManual || t.Attachments.GrantID != "" ||
		b.AccountID != "" || b.WalletHandle != "" || b.Broker != "" || b.Cluster != "" || len(b.NotificationChannels) != 0 || (b.Venue != "hyperliquid" && b.Venue != "lighter") || g == nil || g.Version != 1 || len(g.Nodes) != 5 || len(g.Edges) != 4 {
		return "", "", invalid
	}
	if sym, err := marketdata.NormalizeSymbol(b.Symbol); err != nil || sym != b.Symbol {
		return "", "", invalid
	}
	n := g.Nodes
	seen := map[string]bool{}
	for i, node := range n {
		if node.ID == "" || seen[node.ID] {
			return "", "", invalid
		}
		seen[node.ID] = true
		if i == 0 {
			continue
		}
		edge := g.Edges[i-1]
		want := [...]tasks.EdgeCondition{tasks.EdgeAlways, tasks.EdgeOnSuccess, tasks.EdgeOnSignal, tasks.EdgeOnSuccess}
		if edge.Source != n[i-1].ID || edge.Target != node.ID || edge.Condition != want[i-1] || edge.SourcePort != "" || len(edge.PayloadMap) != 0 {
			return "", "", invalid
		}
	}
	trig, data, rule, order, end := n[0], n[1], n[2], n[3], n[4]
	if trig.Kind != "trigger" || trig.Subtype != string(t.ScheduleKind) || len(trig.Config) != 1 {
		return "", "", invalid
	}
	switch t.ScheduleKind {
	case tasks.ScheduleInterval:
		if t.ScheduleSpec.IntervalSec <= 0 || trig.Config["intervalSec"] != float64(t.ScheduleSpec.IntervalSec) {
			return "", "", invalid
		}
	case tasks.ScheduleCron:
		if strings.TrimSpace(t.ScheduleSpec.CronExpr) == "" || trig.Config["cron"] != t.ScheduleSpec.CronExpr {
			return "", "", invalid
		}
	default:
		return "", "", invalid
	}
	iv, _ := data.Config["interval"].(string)
	normalized, err := marketdata.NormalizeInterval(iv)
	if data.Kind != "data" || data.Subtype != "market_candle" || len(data.Config) != 3 || data.Config["venue"] != b.Venue || data.Config["symbol"] != b.Symbol || err != nil || iv != normalized {
		return "", "", invalid
	}
	raw, _ := rule.Config["scriptId"].(string)
	id, err := quantlab.ValidateSafeID(raw)
	if rule.Kind != "condition" || rule.Subtype != "fasedscript" || len(rule.Config) != 1 || err != nil || id != raw || (t.Attachments.ScriptID != "" && t.Attachments.ScriptID != id) {
		return "", "", invalid
	}
	cap, _ := order.Config["maxNotionalUsd"].(float64)
	if order.Kind != "action" || order.Subtype != "trade_order" || order.Config["orderType"] != "alo" || order.Config["venue"] != b.Venue || cap <= 0 {
		return "", "", invalid
	}
	if symbol, ok := order.Config["symbol"]; ok {
		if symbol != b.Symbol || len(order.Config) != 4 {
			return "", "", invalid
		}
	} else if len(order.Config) != 3 {
		return "", "", invalid
	}
	if !(end.Kind == "reflect" && end.Subtype == "reflect_4gate" && len(end.Config) == 0 || end.Kind == "notify" && end.Subtype == "telegram" && len(end.Config) == 1 && end.Config["channel"] == "telegram") {
		return "", "", invalid
	}
	return id, iv, nil
}
