package tradeexec

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/trade"
)

// ParsePaperOrderDraft accepts only simulated parameters. The strict tool
// decoder rejects caller-supplied account, execution mode and source fields.
func ParsePaperOrderDraft(raw json.RawMessage, decode func(json.RawMessage, any) error) (trade.OrderRequest, error) {
	var a struct {
		Venue           string  `json:"venue,omitempty"`
		Symbol          string  `json:"symbol"`
		Interval        string  `json:"interval,omitempty"`
		Strategy        string  `json:"strategy,omitempty"`
		Side            string  `json:"side"`
		Quantity        float64 `json:"quantity"`
		EntryPrice      float64 `json:"entryPrice,omitempty"`
		StopPrice       float64 `json:"stopPrice,omitempty"`
		TargetPrice     float64 `json:"targetPrice,omitempty"`
		ATRMultiplier   float64 `json:"atrMultiplier,omitempty"`
		GridLower       float64 `json:"gridLower,omitempty"`
		GridUpper       float64 `json:"gridUpper,omitempty"`
		GridLevels      int     `json:"gridLevels,omitempty"`
		Slices          int     `json:"slices,omitempty"`
		IntervalSeconds int     `json:"intervalSeconds,omitempty"`
		AgentNote       string  `json:"agentNote,omitempty"`
	}

	if err := decode(raw, &a); err != nil {
		return trade.OrderRequest{}, err
	}
	return trade.OrderRequest{
		Venue:           a.Venue,
		Symbol:          a.Symbol,
		Interval:        a.Interval,
		Mode:            trade.ModeAIAgent,
		Strategy:        a.Strategy,
		Side:            a.Side,
		Quantity:        a.Quantity,
		AccountID:       trade.ExecutionModePaper,
		ExecutionMode:   trade.ExecutionModePaper,
		Source:          trade.SourceAIAgent,
		EntryPrice:      a.EntryPrice,
		StopPrice:       a.StopPrice,
		TargetPrice:     a.TargetPrice,
		ATRMultiplier:   a.ATRMultiplier,
		GridLower:       a.GridLower,
		GridUpper:       a.GridUpper,
		GridLevels:      a.GridLevels,
		Slices:          a.Slices,
		IntervalSeconds: a.IntervalSeconds,
		AgentNote:       a.AgentNote,
	}, nil
}

// Preview and dispatch parse the same draft. A valid draft grants no execution authority.
type LiveOrderDraft struct {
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

func (a LiveOrderDraft) Request() (trade.OrderRequest, error) {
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

type TradeModifyDraft struct {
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

func ParseTradeModifyDraft(rawArgs json.RawMessage, decode func(json.RawMessage, any) error) (TradeModifyDraft, uint64, error) {
	var a TradeModifyDraft
	if err := decode(rawArgs, &a); err != nil {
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

type TradeCancelDraft struct {
	PlanID    string `json:"planId,omitempty"`
	TriggerID string `json:"triggerId,omitempty"`
	AccountID string `json:"accountId,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
	OrderID   string `json:"orderId,omitempty"`
}

func ParseTradeCancelDraft(rawArgs json.RawMessage, decode func(json.RawMessage, any) error) (TradeCancelDraft, error) {
	var a TradeCancelDraft
	if err := decode(rawArgs, &a); err != nil {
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

type PositionCloseDraft struct {
	Mode        string  `json:"mode,omitempty"` // paper | live
	AccountID   string  `json:"accountId,omitempty"`
	PositionID  string  `json:"positionId,omitempty"`
	Symbol      string  `json:"symbol,omitempty"`
	Quantity    float64 `json:"quantity,omitempty"`
	SlippageBps int     `json:"slippageBps,omitempty"`
}

func ParsePositionCloseDraft(rawArgs json.RawMessage, decode func(json.RawMessage, any) error) (PositionCloseDraft, error) {
	var a PositionCloseDraft
	if err := decode(rawArgs, &a); err != nil {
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

type HLLeverageDraft struct {
	AccountID  string `json:"accountId"`
	Symbol     string `json:"symbol"`
	Leverage   uint32 `json:"leverage"`
	MarginMode string `json:"marginMode,omitempty"`
}

func ParseHLLeverageDraft(rawArgs json.RawMessage, decode func(json.RawMessage, any) error) (HLLeverageDraft, error) {
	var a HLLeverageDraft
	if err := decode(rawArgs, &a); err != nil {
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
