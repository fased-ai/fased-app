package tradeexec

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
)

var ErrManualSwapStrategy = errors.New("use a market swap or an explicitly authorized Solana trigger")

type InvalidManualOrder struct{ error }

// PrepareManualOrder normalizes a draft and pins it to the selected account. The wallet
// ID scopes swap approval. SubmitOrder rechecks the binding before reservation.
func PrepareManualOrder(ctx context.Context, accounts tradeaccounts.Service, q trade.OrderRequest) (trade.OrderRequest, string, error) {
	q, err := trade.NormalizeOrderRequest(q)
	if err != nil {
		return trade.OrderRequest{}, "", InvalidManualOrder{err}
	}
	binding, err := accounts.BindManual(ctx, q)
	if err != nil {
		return trade.OrderRequest{}, "", err
	}
	if q.ExecutionMode == trade.ExecutionModePaper {
		return q, "", nil
	}
	if binding.Wallet.ID != "" && q.Strategy != trade.StrategyMarket {
		return trade.OrderRequest{}, "", ErrManualSwapStrategy
	}
	q.Mode = trade.ModeManual
	q.ExpectedPolicy = binding.PolicyID
	q.ExpectedNetwork = binding.Network()
	return q, binding.Wallet.ID, nil
}

type OrderTerms struct {
	Symbol          string  `json:"symbol"`
	Side            string  `json:"side"` // buy | sell
	Quantity        float64 `json:"quantity"`
	Price           float64 `json:"price,omitempty"`
	OrderType       string  `json:"orderType,omitempty"` // limit | market | trigger
	Strategy        string  `json:"strategy,omitempty"`
	Leverage        uint32  `json:"leverage,omitempty"`
	MarginMode      string  `json:"marginMode,omitempty"` // isolated | cross
	ReduceOnly      bool    `json:"reduceOnly,omitempty"`
	TimeInForce     string  `json:"timeInForce,omitempty"` // Gtc | Ioc | Alo
	TriggerPrice    float64 `json:"triggerPrice,omitempty"`
	TriggerIsMarket bool    `json:"triggerIsMarket,omitempty"`
	TPSL            string  `json:"tpsl,omitempty"`     // tp | sl
	Grouping        string  `json:"grouping,omitempty"` // na | normalTpsl | positionTpsl
	VaultAddress    string  `json:"vaultAddress,omitempty"`
	ClientOrderID   string  `json:"clientOrderId,omitempty"`
}

// ModifyTerms modifies an existing resting or trigger Hyperliquid order via native L1 modify.
type ModifyTerms struct {
	Symbol          string  `json:"symbol"`
	Side            string  `json:"side"` // buy | sell
	Price           float64 `json:"price"`
	Size            float64 `json:"size"`
	ReduceOnly      bool    `json:"reduceOnly,omitempty"`
	TimeInForce     string  `json:"timeInForce,omitempty"` // Gtc | Ioc | Alo
	Leverage        uint32  `json:"leverage,omitempty"`
	TriggerPrice    float64 `json:"triggerPrice,omitempty"`
	TriggerIsMarket bool    `json:"triggerIsMarket,omitempty"`
	TPSL            string  `json:"tpsl,omitempty"` // tp | sl
	VaultAddress    string  `json:"vaultAddress,omitempty"`
	ClientOrderID   string  `json:"clientOrderId,omitempty"`
	Prepare         bool    `json:"prepare,omitempty"`
	PrepareID       string  `json:"prepareId,omitempty"`
}
type OrderBatch struct {
	// Present only for a scaled ladder. ReviewKey includes the exact entered total.
	ScaledQuantity *string      `json:"scaledQuantity,omitempty"`
	Grouping       string       `json:"grouping,omitempty"` // na | normalTpsl | positionTpsl
	VaultAddress   string       `json:"vaultAddress,omitempty"`
	Orders         []OrderTerms `json:"orders"`
	Prepare        bool         `json:"prepare,omitempty"`
	PrepareID      string       `json:"prepareId,omitempty"`
}

// FirstLeg sizes the exact leg presented for review. Only chase orders read the book.
func FirstLeg(norm trade.OrderRequest, book func() (bid, ask float64, ok bool)) (OrderTerms, *OrderBatch) {
	prepQty := norm.Quantity
	prepStrategy := norm.Strategy
	prepTIF := norm.TimeInForce
	prepTriggerPrice := norm.TriggerPrice
	prepTriggerIsMarket := norm.TriggerIsMarket
	prepTPSL := norm.TPSL
	prepPrice := norm.EntryPrice
	if norm.Strategy == trade.StrategyDCA || norm.Strategy == trade.StrategyTWAP {
		slices := norm.Slices
		if slices <= 0 {
			slices = 1
		}
		prepQty = norm.Quantity / float64(slices)
		prepStrategy = trade.StrategyMarket
	} else if norm.Strategy == trade.StrategyIceberg {
		prepQty = math.Min(norm.ClipSize, norm.Quantity)
		prepStrategy = trade.StrategyLimit
		if prepTIF == "" {
			prepTIF = "gtc"
		}
	} else if norm.Strategy == trade.StrategyChaseLimit {
		prepStrategy = trade.StrategyLimit
		prepTIF = "alo"
		prepPrice = 0
		if book != nil {
			if bid, ask, ok := book(); ok {
				prepPrice = trade.ComputeChaseLimitPrice(norm.Side, bid, ask, norm.ChaseOffsetBps, norm.ChaseMaxPrice)
			}
		}
	} else if norm.Strategy == trade.StrategyTrailingATR || (norm.Strategy == trade.StrategyBracket && norm.EntryPrice == 0) {
		prepStrategy = trade.StrategyMarket
	} else if norm.Strategy == trade.StrategyBracket && norm.EntryPrice > 0 {
		prepStrategy = trade.StrategyLimit
	} else if norm.Strategy == trade.StrategyStopMarket || norm.Strategy == trade.StrategyStopLimit {
		prepStrategy = "trigger"
		if prepTriggerPrice <= 0 && norm.StopPrice > 0 {
			prepTriggerPrice = norm.StopPrice
		}
		prepTriggerIsMarket = norm.Strategy == trade.StrategyStopMarket
		if strings.TrimSpace(prepTPSL) == "" {
			prepTPSL = "sl"
		}
	}
	if prepStrategy == trade.StrategyMarket && norm.Strategy != trade.StrategyMarket {
		prepPrice = 0
	}
	if prepStrategy == "trigger" && prepTriggerIsMarket {
		prepPrice = 0
	}

	terms := OrderTerms{
		Symbol:          norm.Symbol,
		Side:            norm.Side,
		Quantity:        prepQty,
		Price:           prepPrice,
		OrderType:       prepStrategy,
		Strategy:        prepStrategy,
		Leverage:        norm.Leverage,
		MarginMode:      norm.MarginMode,
		ReduceOnly:      norm.ReduceOnly,
		TimeInForce:     prepTIF,
		TriggerPrice:    prepTriggerPrice,
		TriggerIsMarket: prepTriggerIsMarket,
		TPSL:            prepTPSL,
	}

	if norm.Venue == "hyperliquid" {
		terms.VaultAddress = norm.VaultAddress
		terms.Grouping = norm.Grouping
	}
	if HasProtection(norm) {
		batch := ProtectionBatch(norm, prepQty, prepPrice, prepStrategy, prepTIF, terms.VaultAddress)
		return terms, &batch
	}
	return terms, nil
}

func HasProtection(norm trade.OrderRequest) bool {
	return (norm.TargetPrice > 0 || norm.StopPrice > 0 || len(norm.TakeProfitLegs) > 0) && strings.TrimSpace(norm.TPSL) == "" && norm.Strategy != trade.StrategyStopMarket && norm.Strategy != trade.StrategyStopLimit
}

func ProtectionBatch(norm trade.OrderRequest, prepQty, prepPrice float64, prepStrategy, prepTIF, vaultAddr string) OrderBatch {
	strategy := strings.TrimSpace(prepStrategy)
	if strategy == "" {
		strategy = trade.StrategyMarket
	}
	oppSide := trade.SideSell
	if strings.EqualFold(norm.Side, trade.SideSell) {
		oppSide = trade.SideBuy
	}
	grouping := "normalTpsl"
	if len(norm.TakeProfitLegs) > 1 {
		grouping = "na"
	}
	batchReq := OrderBatch{
		Grouping:     grouping,
		VaultAddress: vaultAddr,
		Orders: []OrderTerms{{
			Symbol:       norm.Symbol,
			Side:         norm.Side,
			Quantity:     prepQty,
			Price:        prepPrice,
			OrderType:    strategy,
			Strategy:     strategy,
			Leverage:     norm.Leverage,
			MarginMode:   norm.MarginMode,
			ReduceOnly:   norm.ReduceOnly,
			TimeInForce:  prepTIF,
			VaultAddress: vaultAddr,
		}},
	}
	if len(norm.TakeProfitLegs) > 0 {
		for _, leg := range norm.TakeProfitLegs {
			legQty := prepQty * (leg.SizePct / 100.0)
			if legQty <= 0 {
				continue
			}
			batchReq.Orders = append(batchReq.Orders, OrderTerms{
				Symbol:          norm.Symbol,
				Side:            oppSide,
				Quantity:        legQty,
				Price:           0,
				OrderType:       "trigger",
				Leverage:        norm.Leverage,
				ReduceOnly:      true,
				TimeInForce:     "Gtc",
				TriggerPrice:    leg.Price,
				TriggerIsMarket: true,
				TPSL:            "tp",
			})
		}
	} else if norm.TargetPrice > 0 {
		batchReq.Orders = append(batchReq.Orders, OrderTerms{
			Symbol:          norm.Symbol,
			Side:            oppSide,
			Quantity:        prepQty,
			Price:           0,
			OrderType:       "trigger",
			Leverage:        norm.Leverage,
			ReduceOnly:      true,
			TimeInForce:     "Gtc",
			TriggerPrice:    norm.TargetPrice,
			TriggerIsMarket: true,
			TPSL:            "tp",
		})
	}
	if norm.StopPrice > 0 {
		batchReq.Orders = append(batchReq.Orders, OrderTerms{
			Symbol:          norm.Symbol,
			Side:            oppSide,
			Quantity:        prepQty,
			Price:           0,
			OrderType:       "trigger",
			Leverage:        norm.Leverage,
			ReduceOnly:      true,
			TimeInForce:     "Gtc",
			TriggerPrice:    norm.StopPrice,
			TriggerIsMarket: true,
			TPSL:            "sl",
		})
	}
	return batchReq
}

// ExecutionLeg receives a leg already sized by Trade. Never slice it a second time.
func ExecutionLeg(req trade.OrderRequest, refPrice float64) OrderTerms {
	prepReq := OrderTerms{
		Symbol:          req.Symbol,
		Side:            req.Side,
		Quantity:        req.Quantity,
		Price:           req.EntryPrice,
		OrderType:       req.Strategy,
		Strategy:        req.Strategy,
		Leverage:        req.Leverage,
		MarginMode:      req.MarginMode,
		ReduceOnly:      req.ReduceOnly,
		TimeInForce:     req.TimeInForce,
		TriggerPrice:    req.TriggerPrice,
		TriggerIsMarket: req.TriggerIsMarket,
		TPSL:            req.TPSL,
	}
	if prepReq.Price <= 0 && prepReq.OrderType == trade.StrategyLimit && refPrice > 0 {
		prepReq.Price = refPrice
	}

	if req.Strategy == trade.StrategyStopMarket || req.Strategy == trade.StrategyStopLimit {
		prepReq.OrderType = "trigger"
		if prepReq.TriggerPrice <= 0 {
			prepReq.TriggerPrice = req.StopPrice
		}
		if strings.TrimSpace(prepReq.TPSL) == "" {
			prepReq.TPSL = "sl"
		}
		prepReq.TriggerIsMarket = req.Strategy == trade.StrategyStopMarket
	}
	return prepReq
}

// ReviewKey binds a stored first leg to the entire normalized plan including
// later slices and protection. Only the ephemeral review handle may change.
func ReviewKey(req trade.OrderRequest, policy string) (string, error) {
	req.PrepareID = ""
	b, err := json.Marshal(struct {
		Request trade.OrderRequest
		Policy  string
	}{req, policy})
	return string(b), err
}
