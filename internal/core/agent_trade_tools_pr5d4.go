package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func toolOptimizeStrategy(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		quantlab.ResearchInput
		Objective    string   `json:"objective"`
		FeeBps       *float64 `json:"feeBps"`
		SlippageBps  *float64 `json:"slippageBps"`
		FundingBps8h *float64 `json:"fundingBps8h"`
		Leverage     float64  `json:"leverage"`
	}
	svc, err := researchService(s, rawArgs, &args)
	if err != nil {
		return nil, err
	}
	cfg := args.Config()
	cfg.SetCostOverrides(args.FeeBps, args.SlippageBps, args.FundingBps8h)
	cfg.Leverage = args.Leverage
	return svc.OptimizeParameters(ctx, quantlab.OptimizeRequest{
		ScriptID:  args.ScriptID,
		Source:    args.Source,
		Objective: args.Objective,
		Config:    cfg,
	})
}

func toolGetSolTokenSafety(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Mint     string `json:"mint"`
		WalletID string `json:"walletId"`
		Fresh    bool   `json:"fresh"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	canonMint, _, err := custody.ValidateSolanaPublicAddress(strings.TrimSpace(args.Mint))
	if err != nil {
		return nil, errors.New("invalid Solana mint address")
	}
	eng, err := s.solTokens()
	if err != nil {
		return nil, err
	}
	reader := tokenReader(ctx, s, args.WalletID, false)
	return eng.AuditToken(ctx, canonMint, reader, soltokens.AuditOptions{Fresh: args.Fresh}), nil
}

func decodeLiveOrder(raw json.RawMessage) (trade.OrderRequest, error) {
	var args tradeexec.LiveOrderDraft
	if err := decodeToolArgs(raw, &args); err != nil {
		return trade.OrderRequest{}, err
	}
	return args.Request()
}

func previewDraftLiveTradeOrder(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	norm, err := decodeLiveOrder(rawArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	policy, err := s.tradeAccounts().Review(ctx, norm)
	if err != nil {
		return agents.Draft{}, err
	}
	review := struct {
		trade.OrderRequest
		AccountPolicy string `json:"accountPolicy"`
	}{norm, policy}
	title := fmt.Sprintf("LIVE Order (%s %s %.6g %s)", norm.Venue, norm.Strategy, norm.Quantity, norm.Symbol)
	summary := fmt.Sprintf("LIVE %s %.6g %s @ %.6g (account=%s)", strings.ToUpper(norm.Side), norm.Quantity, norm.Symbol, norm.EntryPrice, norm.AccountID)
	return agents.NewDraft(title, summary, review)
}

func executeDraftLiveTradeOrder(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	req, err := decodeLiveOrder(rawArgs)
	if err != nil {
		return nil, err
	}
	if err := s.tradeAccounts().Check(ctx, req); err != nil {
		return nil, err
	}
	svc, err := s.tradeService()
	if err != nil {
		return nil, err
	}
	return svc.SubmitOrder(ctx, req)
}

func previewDraftTradeModify(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	a, oid, err := tradeexec.ParseTradeModifyDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	title := fmt.Sprintf("Modify HL Order #%d (%s)", oid, a.Symbol)
	summary := fmt.Sprintf("%s %.6g %s @ %.6g (account=%s)", strings.ToUpper(a.Side), a.Size, a.Symbol, a.Price, a.AccountID)
	return agents.NewDraft(title, summary, a)
}

func executeDraftTradeModify(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	a, oid, err := tradeexec.ParseTradeModifyDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return nil, err
	}
	return s.hl.ModifyDraft(ctx, a, oid)
}

func previewDraftTradeCancel(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	a, err := tradeexec.ParseTradeCancelDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	return agents.NewDraft("Cancel Order / Plan", "Cancel "+a.Target(), a)
}

func executeDraftTradeCancel(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	a, err := tradeexec.ParseTradeCancelDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return nil, err
	}
	return s.orderChanges().CancelDraft(ctx, a, &s.hl, &s.lt, s.solanaExecution())
}

func previewDraftPositionClose(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	a, err := tradeexec.ParsePositionCloseDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	target := a.Target()
	qtyDesc := "100%"
	if a.Quantity > 0 {
		qtyDesc = fmt.Sprintf("%.6g", a.Quantity)
	}
	title := fmt.Sprintf("Close %s Position (%s)", strings.ToUpper(a.Mode), target)
	summary := fmt.Sprintf("Close %s %s (%s)", qtyDesc, target, nonEmpty(a.AccountID, "paper"))
	return agents.NewDraft(title, summary, a)
}

func executeDraftPositionClose(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	a, err := tradeexec.ParsePositionCloseDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return nil, err
	}
	return s.execution.ClosePositionDraft(ctx, a, &s.hl)
}

func previewDraftHLLeverage(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	a, err := tradeexec.ParseHLLeverageDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	title := fmt.Sprintf("Set %s Leverage (%dx)", a.Symbol, a.Leverage)
	summary := fmt.Sprintf("%s %dx %s (account=%s)", a.Symbol, a.Leverage, nonEmpty(a.MarginMode, "isolated"), a.AccountID)
	return agents.NewDraft(title, summary, a)
}

func executeDraftHLLeverage(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	a, err := tradeexec.ParseHLLeverageDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return nil, err
	}
	return s.hl.LeverageDraft(ctx, a)
}

func previewEditWorkflowGraph(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	eng, a, err := decodeTaskTool[tasks.GraphEdit](s, rawArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	a, err = eng.ReviewGraph(ctx, a)
	if err != nil {
		return agents.Draft{}, err
	}
	summary := fmt.Sprintf("%d nodes, %d edges", len(a.Graph.Nodes), len(a.Graph.Edges))
	if note := strings.TrimSpace(a.Note); note != "" {
		summary += " — " + note
	}
	return agents.NewDraft(fmt.Sprintf("Edit Workflow DAG (%s)", a.TaskID), summary, a)
}

func executeEditWorkflowGraph(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	eng, a, err := decodeTaskTool[tasks.GraphEdit](s, rawArgs)
	if err != nil {
		return nil, err
	}
	updated, err := eng.ApplyGraphReview(ctx, a, taskDraftTainted(ctx, s, ""))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status":  "updated",
		"task":    updated,
		"tainted": updated.Tainted,
		"nodes":   len(a.Graph.Nodes),
		"edges":   len(a.Graph.Edges),
	}, nil
}
