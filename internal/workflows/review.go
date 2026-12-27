package workflows

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
)

// The frame exists for one evaluation. Paper obtains fresh inputs and never
// reads a historical fill or a mark supplied by the caller.
type reviewFrame struct {
	replay  bool
	bars    []marketdata.Candle
	scripts map[string]quantlab.ScriptRecord
}
type reviewFrameKey struct{}

func workspaceFrame(ctx context.Context) *reviewFrame {
	f, _ := ctx.Value(reviewFrameKey{}).(*reviewFrame)
	return f
}

func (s Runtime) ReviewHubTask(ctx context.Context, eng *tasks.Engine, t tasks.Task, replay bool, policy, id string) (any, error) {
	b := t.ExecutionBinding
	if !t.Imported() || t.Status != tasks.StatusDraft || t.GoalDomain != tasks.GoalTrading || t.HasLiveWalletBinding() || t.ApprovalPolicy != tasks.ApprovalManual || t.WorkflowGraph == nil || len(t.WorkflowGraph.Nodes) == 0 {
		return nil, errors.New("choose an unbound trading workflow draft for Paper review")
	}
	if replay && (policy == "" || policy != tasks.ComputeTaskPolicyHash(t)) {
		return nil, errors.New("draft changed, reload before replay")
	}
	if t.ExecMode != tasks.ExecStandalone || (b.Venue != "hyperliquid" && b.Venue != "lighter") || b.Symbol == "" {
		return nil, errors.New("Paper replay needs a standalone strategy with an explicit Hyperliquid or Lighter market. Review model and external actions separately")
	}
	frame := &reviewFrame{replay: replay, scripts: map[string]quantlab.ScriptRecord{}}
	interval := ""
	actions := 0
	window := 200
	for _, edge := range t.WorkflowGraph.Edges {
		if len(edge.PayloadMap) > 0 {
			return nil, errors.New("dynamic node overrides require separate review")
		}
	}
	for _, node := range t.WorkflowGraph.Nodes {
		cfg := node.Config
		for key, expected := range map[string]string{"venue": b.Venue, "symbol": b.Symbol, "accountId": "", "walletHandle": "", "executionMode": "paper"} {
			if v := configString(cfg, key); v != "" && v != expected {
				return nil, fmt.Errorf("%s changes the Paper binding", node.ID)
			}
		}
		switch node.Kind {
		case tasks.NodeKindTrigger:
			if node.Subtype != "interval" && node.Subtype != "manual" && node.Subtype != "cron" {
				return nil, errors.New("external triggers require separate review")
			}
		case tasks.NodeKindData:
			if node.Subtype != "market_candle" && node.Subtype != "market_candles" {
				return nil, errors.New("only recorded candle data can be replayed")
			}
		case tasks.NodeKindCondition:
			if node.Subtype != "threshold" && node.Subtype != "dip_filter" && node.Subtype != "fasedscript" {
				return nil, errors.New("unsupported replay condition")
			}
			scriptID := nonEmpty(configString(cfg, "scriptId"), t.Attachments.ScriptID)
			if node.Subtype == "fasedscript" {
				if strings.EqualFold(configString(cfg, "evalMode"), "live_tick") {
					return nil, errors.New("live ticks cannot be replayed from closed bars")
				}
				window = max(window, strategyWindow(cfg))
			}
			if node.Subtype == "fasedscript" && scriptID == "" {
				return nil, errors.New("missing strategy script")
			}
			if scriptID != "" {
				rec, err := s.script(ctx, scriptID)
				if err != nil {
					return nil, err
				}
				frame.scripts[scriptID] = rec
			}
		case tasks.NodeKindAction:
			actions++
			if node.Subtype != "trade_order" || actions > 1 || configFloat(cfg, "notionalUsd", 0) <= 0 || (configString(cfg, "side") != "buy" && configString(cfg, "side") != "sell") {
				return nil, errors.New("review one explicit buy or sell trade_order with positive notional at a time")
			}
			kind := configString(cfg, "orderType")
			_, specified := cfg["entryPrice"]
			if (kind == "limit" && configFloat(cfg, "entryPrice", 0) <= 0) || (kind != "limit" && (kind != "" && kind != "market" || specified && configFloat(cfg, "entryPrice", -1) != 0)) {
				return nil, errors.New("review a market order at the current price or specify a positive limit price")
			}
			if cap := t.Constraints.MaxSpendUSD; cap > 0 && configFloat(cfg, "notionalUsd", 0) > cap {
				return nil, errors.New("Paper notional exceeds task limit")
			}
		default:
			return nil, fmt.Errorf("%s requires a separate grant and cannot run in a Paper review", node.Kind)
		}
		if v := configString(cfg, "interval"); v != "" {
			if interval != "" && interval != v {
				return nil, errors.New("mixed replay clocks")
			}
			interval = v
		}
	}
	interval = nonEmpty(interval, "15m")
	digest, err := json.Marshal(frame.scripts)
	if err != nil {
		return nil, err
	}
	sources := fmt.Sprintf("%x", sha256.Sum256(digest))
	md, err := s.Market()
	if err != nil {
		return nil, err
	}
	asOf := s.Now().Unix()
	frame.bars, err = md.ClosedWindow(ctx, b.Venue, b.Symbol, interval, asOf, window)
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, reviewFrameKey{}, frame)
	if !replay {
		run, err := eng.RunReviewedPaper(ctx, t, id, sources)
		return map[string]any{"run": run}, err
	}
	out, err := s.RunGraph(ctx, t, tasks.RunInput{TriggerSource: "replay"})
	if err != nil {
		return nil, err
	}
	if out.Status != "completed" {
		return nil, errors.New("workflow could not be replayed")
	}
	raw, _ := json.Marshal(frame.bars)
	evidence, err := json.Marshal(map[string]any{"venue": b.Venue, "symbol": b.Symbol, "interval": interval, "first": frame.bars[0].Time, "last": frame.bars[len(frame.bars)-1].Time, "barsDigest": fmt.Sprintf("%x", sha256.Sum256(raw)), "evaluation": json.RawMessage(out.ResultJSON)})
	if err != nil {
		return nil, err
	}
	return eng.Store().RecordPaperReview(ctx, t, tasks.PaperReview{AsOf: asOf, Bars: len(frame.bars), Sources: sources, Summary: strings.TrimSpace(out.DecisionSummary), Evidence: evidence})
}

// Both the approval notice and execution use the same stored review window.
// Execution additionally checks the current grant, account and pending run.
func (s Runtime) currentOrder(ap Approval) (workflowOrderApprovalPayload, bool) {
	var p workflowOrderApprovalPayload
	ok := ap.ToolName == "workflow_trade_order" && tasks.OrderReviewCurrent(ap.CreatedAt, s.Now().Unix()) &&
		json.Unmarshal([]byte(ap.PayloadJSON), &p) == nil && p.AccountPolicy != "" && p.TaskPolicy != ""
	return p, ok
}
