package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

func pr5d4AgentToolEntries() []agentToolEntry {
	return []agentToolEntry{
		{
			spec: AgentToolSpec{
				Name:        "optimize_strategy",
				Tier:        toolTierRead,
				Description: "Run a bounded parameter grid optimization sweep across a FasedScript indicator/strategy and rank top parameter sets by objective (sharpe, return, profit_factor, or calmar).",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"scriptId":     map[string]any{"type": "string", "description": "Stored FasedScript ID."},
						"source":       map[string]any{"type": "string", "description": "Optional inline FasedScript source if scriptId is omitted."},
						"objective":    map[string]any{"type": "string", "description": "Ranking metric: sharpe, return, profit_factor, or calmar."},
						"venue":        map[string]any{"type": "string", "description": "Market venue (hyperliquid, binance, bybit, etc.)."},
						"symbol":       map[string]any{"type": "string", "description": "Instrument ticker symbol."},
						"interval":     map[string]any{"type": "string", "description": "Candle timeframe (e.g. 5m, 15m, 1h, 4h, 1d)."},
						"limit":        map[string]any{"type": "integer", "description": "Candle lookback count (50-2000)."},
						"feeBps":       map[string]any{"type": "number", "description": "Override fee in bps."},
						"slippageBps":  map[string]any{"type": "number", "description": "Override slippage in bps."},
						"fundingBps8h": map[string]any{"type": "number", "description": "Override 8h funding rate in bps."},
						"leverage":     map[string]any{"type": "number", "description": "Simulation leverage multiplier."},
					},
				},
			},
			execute: toolOptimizeStrategy,
		},
		{
			spec: AgentToolSpec{
				Name:        "analyze_journal",
				Tier:        toolTierRead,
				Description: "Compute Tradervue-grade Trade Journal expectancy, win rate, profit factor, max drawdown, MAE/MFE, and attribution by setup, symbol, side, source, and UTC hour.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"symbol":  map[string]any{"type": "string", "description": "Optional ticker symbol filter."},
						"outcome": map[string]any{"type": "string", "description": "Optional outcome filter: win, loss, breakeven."},
						"source":  map[string]any{"type": "string", "description": "Optional trade source filter."},
						"tag":     map[string]any{"type": "string", "description": "Optional setup/tag filter."},
						"limit":   map[string]any{"type": "integer", "description": "Max trades to analyze (1-500)."},
					},
				},
			},
			execute: toolAnalyzeJournal,
		},
		{
			spec: AgentToolSpec{
				Name:        "get_sol_token_safety",
				Tier:        toolTierRead,
				Description: "Audit a Solana SPL or Token-2022 mint for mint/freeze authority, LP lock, top holder concentration, bundled launches, and Token-2022 extensions via RugCheck, Jupiter v2, GoPlus, and optional wallet RPC.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"mint":     map[string]any{"type": "string", "description": "Solana token mint base58 public address."},
						"walletId": map[string]any{"type": "string", "description": "Optional wallet ID for live on-chain mint account fallback."},
						"fresh":    map[string]any{"type": "boolean", "description": "Set true to bypass the 45s safety cache before rug-sensitive actions."},
					},
					"required": []string{"mint"},
				},
			},
			execute: toolGetSolTokenSafety,
		},
		{
			spec: AgentToolSpec{
				Name:        "draft_live_trade_order",
				Tier:        toolTierAction,
				Description: "Propose a live trade order on a configured Hyperliquid or Solana account (subject to global kill switch, risk policy, and explicit owner approval).",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"venue":           map[string]any{"type": "string", "description": "hyperliquid or solana."},
						"accountId":       map[string]any{"type": "string", "description": "Configured live execution accountId (e.g. venue:... or wlt_...)."},
						"symbol":          map[string]any{"type": "string", "description": "Instrument ticker symbol or Solana pair."},
						"strategy":        map[string]any{"type": "string", "description": "market, limit, bracket, trigger, dca, or twap."},
						"side":            map[string]any{"type": "string", "description": "buy or sell."},
						"quantity":        map[string]any{"type": "number", "description": "Order quantity in base asset units."},
						"entryPrice":      map[string]any{"type": "number", "description": "Limit or reference price."},
						"stopPrice":       map[string]any{"type": "number", "description": "Optional stop loss price."},
						"targetPrice":     map[string]any{"type": "number", "description": "Optional take profit price."},
						"leverage":        map[string]any{"type": "integer", "description": "Optional Hyperliquid leverage."},
						"marginMode":      map[string]any{"type": "string", "description": "isolated or cross."},
						"timeInForce":     map[string]any{"type": "string", "description": "Gtc, Ioc, or Alo."},
						"reduceOnly":      map[string]any{"type": "boolean", "description": "Reduce-only flag."},
						"triggerPrice":    map[string]any{"type": "number", "description": "Trigger activation price."},
						"triggerIsMarket": map[string]any{"type": "boolean", "description": "Execute trigger as market."},
						"tpsl":            map[string]any{"type": "string", "description": "tp or sl."},
						"grouping":        map[string]any{"type": "string", "description": "na, normalTpsl, or positionTpsl."},
						"agentNote":       map[string]any{"type": "string", "description": "Concise thesis or reason."},
					},
					"required": []string{"venue", "accountId", "symbol", "side", "quantity"},
				},
			},
			preview: previewDraftLiveTradeOrder,
			execute: executeDraftLiveTradeOrder,
		},
		{
			spec: AgentToolSpec{
				Name:        "draft_trade_modify",
				Tier:        toolTierAction,
				Description: "Propose modifying an existing Hyperliquid resting or trigger order price, size, or TP/SL parameters via native L1 modify. Requires owner approval.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"accountId":       map[string]any{"type": "string", "description": "Hyperliquid venue accountId (e.g. venue:... or raw ID)."},
						"orderId":         map[string]any{"type": "string", "description": "Numeric Hyperliquid order ID (oid)."},
						"symbol":          map[string]any{"type": "string", "description": "Hyperliquid market symbol."},
						"side":            map[string]any{"type": "string", "description": "buy or sell."},
						"price":           map[string]any{"type": "number", "description": "New order price."},
						"size":            map[string]any{"type": "number", "description": "New order quantity."},
						"reduceOnly":      map[string]any{"type": "boolean", "description": "Reduce-only flag."},
						"timeInForce":     map[string]any{"type": "string", "description": "Gtc, Ioc, or Alo."},
						"leverage":        map[string]any{"type": "integer", "description": "Optional leverage."},
						"triggerPrice":    map[string]any{"type": "number", "description": "Optional trigger price."},
						"triggerIsMarket": map[string]any{"type": "boolean", "description": "Trigger as market."},
						"tpsl":            map[string]any{"type": "string", "description": "tp or sl."},
					},
					"required": []string{"accountId", "orderId", "symbol", "side", "price", "size"},
				},
			},
			preview: previewDraftTradeModify,
			execute: executeDraftTradeModify,
		},
		{
			spec: AgentToolSpec{
				Name:        "draft_trade_cancel",
				Tier:        toolTierAction,
				Description: "Propose canceling an active order plan (planId), Solana trigger (triggerId), or live Hyperliquid resting order (accountId + symbol + orderId). Requires owner approval.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"planId":    map[string]any{"type": "string", "description": "Unified trade OrderPlan ID to cancel."},
						"triggerId": map[string]any{"type": "string", "description": "Solana trigger/recurring ID to cancel."},
						"accountId": map[string]any{"type": "string", "description": "Live venue account ID for direct exchange order cancel."},
						"symbol":    map[string]any{"type": "string", "description": "Market symbol when canceling by accountId + orderId."},
						"orderId":   map[string]any{"type": "string", "description": "Exchange order ID when canceling by accountId + orderId."},
					},
				},
			},
			preview: previewDraftTradeCancel,
			execute: executeDraftTradeCancel,
		},
		{
			spec: AgentToolSpec{
				Name:        "draft_position_close",
				Tier:        toolTierAction,
				Description: "Propose closing an open paper position (by positionId or symbol) or reducing/closing an open live Hyperliquid position. Requires owner approval.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"mode":        map[string]any{"type": "string", "description": "paper or live (defaults to live if accountId provided, else paper)."},
						"accountId":   map[string]any{"type": "string", "description": "Live Hyperliquid venue account ID."},
						"positionId":  map[string]any{"type": "string", "description": "Paper position ID or symbol."},
						"symbol":      map[string]any{"type": "string", "description": "Market symbol."},
						"quantity":    map[string]any{"type": "number", "description": "Optional partial close quantity (0 = full close)."},
						"slippageBps": map[string]any{"type": "integer", "description": "Optional Hyperliquid IOC close slippage tolerance in bps."},
					},
				},
			},
			preview: previewDraftPositionClose,
			execute: executeDraftPositionClose,
		},
		{
			spec: AgentToolSpec{
				Name:        "draft_hl_leverage",
				Tier:        toolTierAction,
				Description: "Propose updating Hyperliquid perpetual leverage and margin mode (isolated or cross) on a configured venue account. Requires owner approval.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"accountId":  map[string]any{"type": "string", "description": "Hyperliquid venue accountId."},
						"symbol":     map[string]any{"type": "string", "description": "Hyperliquid perp symbol."},
						"leverage":   map[string]any{"type": "integer", "description": "Target leverage multiple."},
						"marginMode": map[string]any{"type": "string", "description": "isolated or cross."},
					},
					"required": []string{"accountId", "symbol", "leverage"},
				},
			},
			preview: previewDraftHLLeverage,
			execute: executeDraftHLLeverage,
		},
		{
			spec: AgentToolSpec{
				Name:        "edit_workflow_graph",
				Tier:        toolTierAction,
				Description: "Propose updating the visual DAG workflow graph {version, nodes, edges, viewport} of an existing Universal Task after DAG validation. Requires owner approval.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"taskId": map[string]any{"type": "string", "description": "Existing Universal Task ID."},
						"graph":  map[string]any{"type": "object", "description": "Valid tasks.WorkflowGraph object {version, nodes, edges, viewport}."},
						"note":   map[string]any{"type": "string", "description": "Short summary of workflow graph changes."},
					},
					"required": []string{"taskId", "graph"},
				},
			},
			preview: previewEditWorkflowGraph,
			execute: executeEditWorkflowGraph,
		},
	}
}

func toolOptimizeStrategy(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		ScriptID     string             `json:"scriptId"`
		Source       string             `json:"source"`
		Objective    string             `json:"objective"`
		Venue        string             `json:"venue"`
		Symbol       string             `json:"symbol"`
		Interval     string             `json:"interval"`
		Limit        int                `json:"limit"`
		FeeBps       float64            `json:"feeBps"`
		SlippageBps  float64            `json:"slippageBps"`
		FundingBps8h float64            `json:"fundingBps8h"`
		Leverage     float64            `json:"leverage"`
		Params       map[string]float64 `json:"params"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.quantLabService()
	if err != nil {
		return nil, err
	}
	return svc.OptimizeParameters(ctx, quantlab.OptimizeRequest{
		ScriptID:  strings.TrimSpace(args.ScriptID),
		Source:    args.Source,
		Objective: strings.TrimSpace(args.Objective),
		Config: quantlab.BacktestConfig{
			Venue:        strings.TrimSpace(args.Venue),
			Symbol:       strings.TrimSpace(args.Symbol),
			Interval:     strings.TrimSpace(args.Interval),
			Limit:        args.Limit,
			FeeBps:       args.FeeBps,
			SlippageBps:  args.SlippageBps,
			FundingBps8h: args.FundingBps8h,
			Leverage:     args.Leverage,
			Params:       args.Params,
		},
	})
}

func toolAnalyzeJournal(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args desk.JournalFilter
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.deskService()
	if err != nil {
		return nil, err
	}
	if _, err := s.syncUnifiedJournal(ctx, svc); err != nil {
		_ = err // best-effort sync; still report existing ledger analytics if sync fails
	}
	return svc.AnalyzeJournal(ctx, args)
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
	var reader soltokens.AccountReader
	if wid := strings.TrimSpace(args.WalletID); wid != "" {
		if cs, cErr := s.custodyBackend(); cErr == nil && cs != nil {
			reader = s.walletAccountReader(cs, wid)
		}
	}
	audit := eng.AuditToken(ctx, canonMint, reader, soltokens.AuditOptions{Fresh: args.Fresh})
	return audit, nil
}

type draftLiveTradeOrderArgs struct {
	Venue           string  `json:"venue"`
	AccountID       string  `json:"accountId"`
	Symbol          string  `json:"symbol"`
	Interval        string  `json:"interval,omitempty"`
	Strategy        string  `json:"strategy,omitempty"`
	Side            string  `json:"side"`
	Quantity        float64 `json:"quantity"`
	EntryPrice      float64 `json:"entryPrice,omitempty"`
	StopPrice       float64 `json:"stopPrice,omitempty"`
	TargetPrice     float64 `json:"targetPrice,omitempty"`
	Leverage        uint32  `json:"leverage,omitempty"`
	MarginMode      string  `json:"marginMode,omitempty"`
	TimeInForce     string  `json:"timeInForce,omitempty"`
	ReduceOnly      bool    `json:"reduceOnly,omitempty"`
	TriggerPrice    float64 `json:"triggerPrice,omitempty"`
	TriggerIsMarket bool    `json:"triggerIsMarket,omitempty"`
	TPSL            string  `json:"tpsl,omitempty"`
	Grouping        string  `json:"grouping,omitempty"`
	AgentNote       string  `json:"agentNote,omitempty"`
}

func (a draftLiveTradeOrderArgs) toLiveOrderRequest() (trade.OrderRequest, error) {
	venue := strings.ToLower(strings.TrimSpace(a.Venue))
	if venue != "hyperliquid" && venue != "solana" {
		return trade.OrderRequest{}, errors.New("live trade venue must be hyperliquid or solana")
	}
	acct := strings.TrimSpace(a.AccountID)
	if acct == "" || strings.EqualFold(acct, trade.ExecutionModePaper) {
		return trade.OrderRequest{}, errors.New("accountId is required for live trade drafts (use draft_trade_order for paper)")
	}
	strat := strings.ToLower(strings.TrimSpace(a.Strategy))
	if strat == "" {
		if a.EntryPrice > 0 {
			strat = trade.StrategyLimit
		} else {
			strat = trade.StrategyMarket
		}
	}
	return trade.NormalizeOrderRequest(trade.OrderRequest{
		Venue:           venue,
		Symbol:          a.Symbol,
		Interval:        a.Interval,
		Mode:            trade.ModeAIAgent,
		Strategy:        strat,
		Side:            a.Side,
		Quantity:        a.Quantity,
		AccountID:       acct,
		ExecutionMode:   trade.ExecutionModeLive,
		Source:          trade.SourceAIAgent,
		EntryPrice:      a.EntryPrice,
		StopPrice:       a.StopPrice,
		TargetPrice:     a.TargetPrice,
		Leverage:        a.Leverage,
		MarginMode:      a.MarginMode,
		TimeInForce:     a.TimeInForce,
		ReduceOnly:      a.ReduceOnly,
		TriggerPrice:    a.TriggerPrice,
		TriggerIsMarket: a.TriggerIsMarket,
		TPSL:            a.TPSL,
		Grouping:        a.Grouping,
		AgentNote:       a.AgentNote,
	})
}

func previewDraftLiveTradeOrder(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (approvalDraft, error) {
	var args draftLiveTradeOrderArgs
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return approvalDraft{}, err
	}
	norm, err := args.toLiveOrderRequest()
	if err != nil {
		return approvalDraft{}, err
	}
	payload, _ := json.Marshal(norm)
	return approvalDraft{
		Title:       fmt.Sprintf("LIVE Order (%s %s %.6g %s)", norm.Venue, norm.Strategy, norm.Quantity, norm.Symbol),
		Summary:     fmt.Sprintf("LIVE %s %.6g %s @ %.6g (account=%s)", strings.ToUpper(norm.Side), norm.Quantity, norm.Symbol, norm.EntryPrice, norm.AccountID),
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftLiveTradeOrder(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args draftLiveTradeOrderArgs
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	req, err := args.toLiveOrderRequest()
	if err != nil {
		return nil, err
	}
	svc, err := s.tradeService()
	if err != nil {
		return nil, err
	}
	return svc.SubmitOrder(ctx, req)
}

type draftTradeModifyArgs struct {
	AccountID       string  `json:"accountId"`
	OrderID         string  `json:"orderId"`
	Symbol          string  `json:"symbol"`
	Side            string  `json:"side"`
	Price           float64 `json:"price"`
	Size            float64 `json:"size"`
	ReduceOnly      bool    `json:"reduceOnly,omitempty"`
	TimeInForce     string  `json:"timeInForce,omitempty"`
	Leverage        uint32  `json:"leverage,omitempty"`
	TriggerPrice    float64 `json:"triggerPrice,omitempty"`
	TriggerIsMarket bool    `json:"triggerIsMarket,omitempty"`
	TPSL            string  `json:"tpsl,omitempty"`
}

func parseDraftTradeModify(rawArgs json.RawMessage) (draftTradeModifyArgs, uint64, error) {
	var a draftTradeModifyArgs
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return a, 0, err
	}
	a.AccountID = strings.TrimPrefix(strings.TrimSpace(a.AccountID), "venue:")
	a.Symbol = strings.TrimSpace(a.Symbol)
	a.Side = strings.ToLower(strings.TrimSpace(a.Side))
	if a.AccountID == "" || a.Symbol == "" {
		return a, 0, errors.New("accountId and symbol are required")
	}
	if a.Side != trade.SideBuy && a.Side != trade.SideSell {
		return a, 0, errors.New("side must be buy or sell")
	}
	oid, err := strconv.ParseUint(strings.TrimSpace(a.OrderID), 10, 64)
	if err != nil || oid == 0 {
		return a, 0, errors.New("valid numeric Hyperliquid orderId required")
	}
	if math.IsNaN(a.Price) || math.IsInf(a.Price, 0) || a.Price <= 0 {
		return a, 0, errors.New("price must be positive")
	}
	if math.IsNaN(a.Size) || math.IsInf(a.Size, 0) || a.Size <= 0 {
		return a, 0, errors.New("size must be positive")
	}
	return a, oid, nil
}

func previewDraftTradeModify(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (approvalDraft, error) {
	a, oid, err := parseDraftTradeModify(rawArgs)
	if err != nil {
		return approvalDraft{}, err
	}
	payload, _ := json.Marshal(a)
	return approvalDraft{
		Title:       fmt.Sprintf("Modify HL Order #%d (%s)", oid, a.Symbol),
		Summary:     fmt.Sprintf("%s %.6g %s @ %.6g (account=%s)", strings.ToUpper(a.Side), a.Size, a.Symbol, a.Price, a.AccountID),
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftTradeModify(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	a, oid, err := parseDraftTradeModify(rawArgs)
	if err != nil {
		return nil, err
	}
	prepReq := HyperliquidOrderPrepareRequest{
		Symbol:          a.Symbol,
		Side:            a.Side,
		Quantity:        a.Size,
		Price:           a.Price,
		OrderType:       "limit",
		ReduceOnly:      a.ReduceOnly,
		TimeInForce:     a.TimeInForce,
		Leverage:        a.Leverage,
		TriggerPrice:    a.TriggerPrice,
		TriggerIsMarket: a.TriggerIsMarket,
		TPSL:            a.TPSL,
	}
	if a.TriggerPrice > 0 {
		prepReq.OrderType = "trigger"
	}
	prep, _, err := s.prepareHLOrderAction(ctx, "", a.AccountID, prepReq, hlPrepKindModify, oid, true, nil)
	if err != nil {
		return nil, err
	}
	return s.executePreparedHLModify(ctx, prep)
}

type draftTradeCancelArgs struct {
	PlanID    string `json:"planId,omitempty"`
	TriggerID string `json:"triggerId,omitempty"`
	AccountID string `json:"accountId,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
	OrderID   string `json:"orderId,omitempty"`
}

func parseDraftTradeCancel(rawArgs json.RawMessage) (draftTradeCancelArgs, error) {
	var a draftTradeCancelArgs
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return a, err
	}
	a.PlanID = strings.TrimSpace(a.PlanID)
	a.TriggerID = strings.TrimSpace(a.TriggerID)
	a.AccountID = strings.TrimPrefix(strings.TrimSpace(a.AccountID), "venue:")
	a.Symbol = strings.TrimSpace(a.Symbol)
	a.OrderID = strings.TrimSpace(a.OrderID)
	switch {
	case a.TriggerID != "":
		return a, nil
	case a.PlanID != "":
		return a, nil
	case a.AccountID != "" && a.Symbol != "" && a.OrderID != "":
		return a, nil
	default:
		return a, errors.New("specify planId, triggerId, or (accountId, symbol, orderId)")
	}
}

func previewDraftTradeCancel(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (approvalDraft, error) {
	a, err := parseDraftTradeCancel(rawArgs)
	if err != nil {
		return approvalDraft{}, err
	}
	payload, _ := json.Marshal(a)
	target := a.PlanID
	if a.TriggerID != "" {
		target = "trigger:" + a.TriggerID
	} else if a.OrderID != "" {
		target = fmt.Sprintf("%s:%s #%s", a.AccountID, a.Symbol, a.OrderID)
	}
	return approvalDraft{
		Title:       "Cancel Order / Plan",
		Summary:     fmt.Sprintf("Cancel %s", target),
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftTradeCancel(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	a, err := parseDraftTradeCancel(rawArgs)
	if err != nil {
		return nil, err
	}
	if a.TriggerID != "" {
		svc, sErr := s.tradeService()
		if sErr != nil {
			return nil, sErr
		}
		if existing, lErr := svc.ListSolanaTriggers(ctx, "", ""); lErr == nil {
			for _, candidate := range existing {
				if candidate.ID == a.TriggerID && (candidate.Engine == trade.TriggerEngineOnchainJupV1 || candidate.Engine == trade.TriggerEngineOnchainJupRecurring) && candidate.OnchainOrderPubkey != "" {
					if candidate.Engine == trade.TriggerEngineOnchainJupRecurring {
						if cErr := s.cancelJupiterRecurringV1Order(ctx, candidate); cErr != nil {
							return nil, cErr
						}
					} else if cErr := s.cancelJupiterTriggerV1Order(ctx, candidate); cErr != nil {
						return nil, cErr
					}
					break
				}
			}
		}
		return svc.CancelSolanaTrigger(ctx, a.TriggerID)
	}
	if a.PlanID != "" {
		svc, sErr := s.tradeService()
		if sErr != nil {
			return nil, sErr
		}
		return svc.CancelPlan(ctx, a.PlanID)
	}
	if err := s.CancelVenueAccountOrder(ctx, a.AccountID, a.Symbol, a.OrderID); err != nil {
		return nil, err
	}
	return map[string]any{"status": "canceled", "accountId": a.AccountID, "symbol": a.Symbol, "orderId": a.OrderID}, nil
}

type draftPositionCloseArgs struct {
	Mode        string  `json:"mode,omitempty"` // paper | live
	AccountID   string  `json:"accountId,omitempty"`
	PositionID  string  `json:"positionId,omitempty"`
	Symbol      string  `json:"symbol,omitempty"`
	Quantity    float64 `json:"quantity,omitempty"`
	SlippageBps int     `json:"slippageBps,omitempty"`
}

func parseDraftPositionClose(rawArgs json.RawMessage) (draftPositionCloseArgs, error) {
	var a draftPositionCloseArgs
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return a, err
	}
	a.Mode = strings.ToLower(strings.TrimSpace(a.Mode))
	a.AccountID = strings.TrimPrefix(strings.TrimSpace(a.AccountID), "venue:")
	a.PositionID = strings.TrimSpace(a.PositionID)
	a.Symbol = strings.TrimSpace(a.Symbol)
	if a.Quantity < 0 || math.IsNaN(a.Quantity) || math.IsInf(a.Quantity, 0) {
		return a, errors.New("quantity cannot be negative")
	}
	if a.Mode == "" {
		if a.AccountID != "" && !strings.EqualFold(a.AccountID, trade.ExecutionModePaper) {
			a.Mode = "live"
		} else {
			a.Mode = "paper"
		}
	}
	if a.Mode == "live" {
		if a.AccountID == "" || a.Symbol == "" {
			return a, errors.New("accountId and symbol required to close live Hyperliquid position")
		}
	} else if a.PositionID == "" && a.Symbol == "" {
		return a, errors.New("positionId or symbol required to close paper position")
	}
	return a, nil
}

func previewDraftPositionClose(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (approvalDraft, error) {
	a, err := parseDraftPositionClose(rawArgs)
	if err != nil {
		return approvalDraft{}, err
	}
	payload, _ := json.Marshal(a)
	target := firstNonEmptyStr(a.Symbol, a.PositionID)
	qtyDesc := "100%"
	if a.Quantity > 0 {
		qtyDesc = fmt.Sprintf("%.6g", a.Quantity)
	}
	return approvalDraft{
		Title:       fmt.Sprintf("Close %s Position (%s)", strings.ToUpper(a.Mode), target),
		Summary:     fmt.Sprintf("Close %s %s (%s)", qtyDesc, target, firstNonEmptyStr(a.AccountID, "paper")),
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftPositionClose(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	a, err := parseDraftPositionClose(rawArgs)
	if err != nil {
		return nil, err
	}
	if a.Mode == "live" {
		return s.CloseHyperliquidPosition(ctx, a.AccountID, HyperliquidPositionActionRequest{
			Symbol:      a.Symbol,
			Quantity:    a.Quantity,
			SlippageBps: a.SlippageBps,
		})
	}
	svc, err := s.tradeService()
	if err != nil {
		return nil, err
	}
	return svc.ClosePaperPosition(ctx, firstNonEmptyStr(a.PositionID, a.Symbol), a.Quantity)
}

type draftHLLeverageArgs struct {
	AccountID  string `json:"accountId"`
	Symbol     string `json:"symbol"`
	Leverage   uint32 `json:"leverage"`
	MarginMode string `json:"marginMode,omitempty"`
}

func parseDraftHLLeverage(rawArgs json.RawMessage) (draftHLLeverageArgs, error) {
	var a draftHLLeverageArgs
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return a, err
	}
	a.AccountID = strings.TrimPrefix(strings.TrimSpace(a.AccountID), "venue:")
	a.Symbol = strings.TrimSpace(a.Symbol)
	a.MarginMode = strings.ToLower(strings.TrimSpace(a.MarginMode))
	if a.AccountID == "" || a.Symbol == "" {
		return a, errors.New("accountId and symbol are required")
	}
	if a.Leverage == 0 || a.Leverage > 100 {
		return a, errors.New("leverage must be between 1 and 100")
	}
	if a.MarginMode != "" && a.MarginMode != "isolated" && a.MarginMode != "cross" {
		return a, errors.New("marginMode must be isolated or cross")
	}
	return a, nil
}

func previewDraftHLLeverage(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (approvalDraft, error) {
	a, err := parseDraftHLLeverage(rawArgs)
	if err != nil {
		return approvalDraft{}, err
	}
	payload, _ := json.Marshal(a)
	return approvalDraft{
		Title:       fmt.Sprintf("Set %s Leverage (%dx)", a.Symbol, a.Leverage),
		Summary:     fmt.Sprintf("%s %dx %s (account=%s)", a.Symbol, a.Leverage, firstNonEmptyStr(a.MarginMode, "isolated"), a.AccountID),
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftHLLeverage(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	a, err := parseDraftHLLeverage(rawArgs)
	if err != nil {
		return nil, err
	}
	prep, _, err := s.prepareHLLeverageAction(ctx, "", a.AccountID, HyperliquidLeverageRequest{
		Symbol:     a.Symbol,
		Leverage:   a.Leverage,
		MarginMode: a.MarginMode,
	}, true)
	if err != nil {
		return nil, err
	}
	return s.executePreparedHLLeverage(ctx, prep)
}

type editWorkflowGraphArgs struct {
	TaskID string              `json:"taskId"`
	Graph  tasks.WorkflowGraph `json:"graph"`
	Note   string              `json:"note,omitempty"`
}

func parseEditWorkflowGraph(rawArgs json.RawMessage) (editWorkflowGraphArgs, error) {
	var a editWorkflowGraphArgs
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return a, err
	}
	a.TaskID = strings.TrimSpace(a.TaskID)
	if a.TaskID == "" {
		return a, errors.New("taskId is required")
	}
	if err := tasks.ValidateWorkflowGraph(&a.Graph); err != nil {
		return a, fmt.Errorf("invalid workflow graph: %w", err)
	}
	return a, nil
}

func previewEditWorkflowGraph(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (approvalDraft, error) {
	a, err := parseEditWorkflowGraph(rawArgs)
	if err != nil {
		return approvalDraft{}, err
	}
	if s != nil {
		if eng, eErr := s.tasksEngine(); eErr == nil && eng != nil {
			if _, gErr := eng.Store().GetTask(ctx, a.TaskID); gErr != nil {
				return approvalDraft{}, gErr
			}
		}
	}
	payload, _ := json.Marshal(a)
	return approvalDraft{
		Title: fmt.Sprintf("Edit Workflow DAG (%s)", a.TaskID),
		Summary: fmt.Sprintf("%d nodes, %d edges%s", len(a.Graph.Nodes), len(a.Graph.Edges), func() string {
			if strings.TrimSpace(a.Note) != "" {
				return " — " + strings.TrimSpace(a.Note)
			}
			return ""
		}()),
		PayloadJSON: string(payload),
	}, nil
}

func executeEditWorkflowGraph(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	a, err := parseEditWorkflowGraph(rawArgs)
	if err != nil {
		return nil, err
	}
	eng, err := s.tasksEngine()
	if err != nil {
		return nil, err
	}
	cur, err := eng.Store().GetTask(ctx, a.TaskID)
	if err != nil {
		return nil, err
	}
	tainted := IsContextTainted(ctx) || cur.Tainted
	if !tainted {
		if thID := agentThreadIDFromCtx(ctx); thID != "" {
			if ts, _ := s.GetThreadTaint(ctx, thID); ts > 0 {
				tainted = true
			}
		}
	}
	updated, err := eng.Store().SaveWorkflowGraph(ctx, a.TaskID, a.Graph)
	if err != nil {
		return nil, err
	}
	// Editing a workflow graph from a tainted context (or rewriting an active live task)
	// must downgrade approval policy and pause execution until owner step-up re-reviews.
	if tainted || (updated.Status == tasks.StatusActive && updated.NeedsOwnerStepUpToActivate()) {
		if tainted {
			updated.Tainted = true
		}
		updated.ApprovalPolicy = tasks.ApprovalManual
		if updated.Status == tasks.StatusActive {
			updated.Status = tasks.StatusPaused
			updated.LastError = "workflow graph edited via agent approval; owner re-review required"
		}
		if saved, uErr := eng.Store().UpdateTask(ctx, updated); uErr == nil {
			updated = saved
		}
	}
	return map[string]any{
		"status":  "updated",
		"task":    updated,
		"tainted": updated.Tainted,
		"nodes":   len(a.Graph.Nodes),
		"edges":   len(a.Graph.Edges),
	}, nil
}
