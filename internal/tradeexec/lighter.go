package tradeexec

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

var errLighterVault = errors.New("Lighter does not support a vault address")

const (
	lighterOrderValidityMs    = int64(28 * 24 * time.Hour / time.Millisecond)
	lighterDefaultSlippageBps = trade.MarketSlippageBPS // 1.5% worst-price cushion for IOC / market / trigger market orders
	lighterTwapSlippageBps    = 200                     // 2.0% worst-price bound for native TWAP orders
)

type LighterParams struct {
	BaseAmount         int64
	Price              uint32
	TriggerPrice       uint32
	IsAsk              uint8
	OrderType          uint8
	TimeInForce        uint8
	ReduceOnly         uint8
	OrderExpiry        int64
	ReferenceMarkPrice string
	LimitPriceDecimal  string
	EstimatedMicroUSD  uint64
	HumanPrice         float64
}

// Use the verified wire units, including markets with more than eight
// decimals. Keep the floor-to-micro-USD convention and reject lost range.
func lighterOrderMicroUSD(lots int64, ticks uint32, m lighter.MarketMeta) (uint64, error) {
	value := big.NewInt(lots)
	value.Mul(value, big.NewInt(int64(ticks)*1_000_000))
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(m.SizeDecimals+m.PriceDecimals)), nil)
	value.Quo(value, scale)
	if !value.IsUint64() || value.Sign() == 0 {
		return 0, errors.New("Lighter order notional outside micro-USD range")
	}
	return value.Uint64(), nil
}

func ResolveLighterOrder(mkt lighter.MarketMeta, req OrderTerms, nowMs int64, twapDurationMin uint32) (LighterParams, error) {
	if req.VaultAddress != "" {
		return LighterParams{}, errLighterVault
	}
	side := strings.ToLower(strings.TrimSpace(req.Side))
	if side != trade.SideBuy && side != trade.SideSell {
		return LighterParams{}, errors.New("order side must be buy or sell")
	}
	isAsk := uint8(0)
	if side == trade.SideSell {
		isAsk = 1
	}
	if math.IsNaN(req.Quantity) || math.IsInf(req.Quantity, 0) || req.Quantity <= 0 {
		return LighterParams{}, errors.New("order quantity must be positive")
	}
	if mkt.IsSpot() && req.ReduceOnly {
		return LighterParams{}, fmt.Errorf("%w: Lighter spot orders cannot set reduceOnly", custody.ErrPolicyDenied)
	}
	baseAmt, err := lighter.ScaleBaseAmount(req.Quantity, mkt.SizeDecimals)
	if err != nil {
		return LighterParams{}, err
	}
	if lighter.UnscaleBaseAmount(baseAmt, mkt.SizeDecimals) != req.Quantity {
		return LighterParams{}, fmt.Errorf("quantity must match the venue lot (%d decimal places)", mkt.SizeDecimals)
	}
	markPx := mkt.MarkPrice
	if markPx <= 0 {
		markPx = mkt.LastTradePrice
	}
	refMarkStr := ""
	if markPx > 0 {
		refMarkStr = lighter.FormatDecimalPrice(markPx, mkt.PriceDecimals)
	}

	ordTypeLower := strings.ToLower(strings.TrimSpace(req.OrderType))
	if ordTypeLower == "" {
		ordTypeLower = strings.ToLower(strings.TrimSpace(req.Strategy))
	}
	tpsl := strings.ToLower(strings.TrimSpace(req.TPSL))
	if tpsl != "" && tpsl != "tp" && tpsl != "sl" {
		return LighterParams{}, errors.New("tpsl must be tp or sl")
	}
	tifLower := strings.ToLower(strings.TrimSpace(req.TimeInForce))

	var (
		orderType    uint8
		tif          uint8
		triggerPxU32 uint32
		orderExpiry  int64
		px           = req.Price
		slipBps      = lighterDefaultSlippageBps
	)

	switch {
	case ordTypeLower == "twap" || twapDurationMin > 0:
		orderType = venuecrypto.LighterOrderTypeTWAP
		tif = venuecrypto.LighterTIFGoodTillTime
		durMin := twapDurationMin
		if durMin == 0 {
			durMin = 30
		}
		if durMin > 1440 {
			durMin = 1440
		}
		orderExpiry = nowMs + int64(durMin)*60_000
		slipBps = lighterTwapSlippageBps
		if px <= 0 {
			if markPx <= 0 {
				return LighterParams{}, errors.New("unable to resolve Lighter mark price for TWAP order")
			}
			px = trade.MarketLimit(markPx, side, slipBps)
		}

	case tpsl != "" || req.TriggerPrice > 0 || ordTypeLower == "trigger" || ordTypeLower == "stop_market" || ordTypeLower == "stop_limit":
		if req.TriggerPrice <= 0 {
			return LighterParams{}, errors.New("triggerPrice must be positive for trigger orders")
		}
		triggerPxU32, err = exactLighterPrice(req.TriggerPrice, mkt.PriceDecimals)
		if err != nil {
			return LighterParams{}, fmt.Errorf("scale triggerPrice: %w", err)
		}
		isMarketTrigger := req.TriggerIsMarket || ordTypeLower == "stop_market"
		if tpsl == "tp" {
			if isMarketTrigger {
				orderType = venuecrypto.LighterOrderTypeTakeProfit
				tif = venuecrypto.LighterTIFImmediateOrCancel
			} else {
				orderType = venuecrypto.LighterOrderTypeTakeProfitLimit
				tif = venuecrypto.LighterTIFGoodTillTime
			}
		} else {
			if isMarketTrigger {
				orderType = venuecrypto.LighterOrderTypeStopLoss
				tif = venuecrypto.LighterTIFImmediateOrCancel
			} else {
				orderType = venuecrypto.LighterOrderTypeStopLossLimit
				tif = venuecrypto.LighterTIFGoodTillTime
			}
		}
		orderExpiry = nowMs + lighterOrderValidityMs
		if px <= 0 || (isMarketTrigger && math.Abs(px-req.TriggerPrice) <= 1e-12) {
			px = trade.MarketLimit(req.TriggerPrice, side, slipBps)
		}
		// Anchor mark reference to triggerPrice for trigger orders so distant stops pass the signer price collar.
		refMarkStr = lighter.FormatDecimalPrice(req.TriggerPrice, mkt.PriceDecimals)

	case ordTypeLower == "market" || (px <= 0 && ordTypeLower == ""):
		orderType = venuecrypto.LighterOrderTypeMarket
		tif = venuecrypto.LighterTIFImmediateOrCancel
		orderExpiry = 0
		if px <= 0 {
			if markPx <= 0 {
				return LighterParams{}, errors.New("unable to resolve Lighter mark price for market order")
			}
			px = trade.MarketLimit(markPx, side, slipBps)
		}

	default:
		orderType = venuecrypto.LighterOrderTypeLimit
		switch tifLower {
		case "ioc":
			tif = venuecrypto.LighterTIFImmediateOrCancel
			orderExpiry = 0
		case "alo", "postonly", "post_only":
			tif = venuecrypto.LighterTIFPostOnly
			orderExpiry = nowMs + lighterOrderValidityMs
		default:
			tif = venuecrypto.LighterTIFGoodTillTime
			orderExpiry = nowMs + lighterOrderValidityMs
		}
		if px <= 0 {
			return LighterParams{}, errors.New("limit price must be positive")
		}
	}

	priceU32, err := lighter.ScalePrice(px, mkt.PriceDecimals)
	if err != nil {
		return LighterParams{}, fmt.Errorf("scale price: %w", err)
	}
	rounded := lighter.UnscalePrice(priceU32, mkt.PriceDecimals)
	if isAsk == 0 && rounded > px {
		priceU32--
	}
	if isAsk == 1 && rounded < px {
		priceU32++
	}
	if priceU32 == 0 {
		return LighterParams{}, errors.New("limit price outside venue ticks")
	}
	px = lighter.UnscalePrice(priceU32, mkt.PriceDecimals)
	limitPxStr := lighter.FormatDecimalPrice(px, mkt.PriceDecimals)
	estMicro, err := lighterOrderMicroUSD(baseAmt, priceU32, mkt)
	if err != nil {
		return LighterParams{}, err
	}
	reduceOnly := uint8(0)
	if req.ReduceOnly {
		reduceOnly = 1
	}
	return LighterParams{
		BaseAmount:         baseAmt,
		Price:              priceU32,
		TriggerPrice:       triggerPxU32,
		IsAsk:              isAsk,
		OrderType:          orderType,
		TimeInForce:        tif,
		ReduceOnly:         reduceOnly,
		OrderExpiry:        orderExpiry,
		ReferenceMarkPrice: refMarkStr,
		LimitPriceDecimal:  limitPxStr,
		EstimatedMicroUSD:  estMicro,
		HumanPrice:         px,
	}, nil
}

const LighterTxExpiryWindowMs = int64(9 * time.Minute / time.Millisecond)

func (t Target) LighterCancel(rec tradeaccounts.VenueAccountPublic, mkt lighter.MarketMeta, operation string, nonce int64, now time.Time) (venuecrypto.LighterCancelIntent, error) {
	if err := t.VerifyAccount(rec, ""); err != nil {
		return venuecrypto.LighterCancelIntent{}, err
	}
	_, chainID, err := venuecrypto.ValidateLighterNetworkAndChainCustodyV2(t.Network, 0, true)
	if err != nil {
		return venuecrypto.LighterCancelIntent{}, err
	}
	return venuecrypto.LighterCancelIntent{
		Network:         t.Network,
		ChainID:         chainID,
		OperationID:     operation,
		Asset:           mkt.Symbol,
		AccountIndex:    rec.LighterAccountIndex,
		ApiKeyIndex:     rec.LighterApiKeyIndex,
		MarketIndex:     mkt.MarketID,
		OrderIndex:      int64(t.OrderID),
		Nonce:           nonce,
		ExpiredAt:       now.UnixMilli() + LighterTxExpiryWindowMs,
		IntentExpiresAt: now.Unix() + 120,
	}, nil
}

func exactLighterPrice(px float64, decimals int) (uint32, error) {
	v, err := lighter.ScalePrice(px, decimals)
	if err == nil && lighter.UnscalePrice(v, decimals) != px {
		return 0, errors.New("price must match the venue tick")
	}
	return v, err
}

func ResolveLighterModify(mkt lighter.MarketMeta, req ModifyTerms) (LighterParams, error) {
	if req.VaultAddress != "" {
		return LighterParams{}, errLighterVault
	}
	if req.TriggerPrice < 0 || math.IsNaN(req.TriggerPrice) || math.IsInf(req.TriggerPrice, 0) {
		return LighterParams{}, errors.New("invalid Lighter trigger price")
	}
	if math.IsNaN(req.Price) || math.IsInf(req.Price, 0) || req.Price <= 0 {
		return LighterParams{}, errors.New("modify price must be positive")
	}
	if math.IsNaN(req.Size) || math.IsInf(req.Size, 0) || req.Size <= 0 {
		return LighterParams{}, errors.New("modify size must be positive")
	}
	baseAmt, err := lighter.ScaleBaseAmount(req.Size, mkt.SizeDecimals)
	if err != nil {
		return LighterParams{}, err
	}
	if lighter.UnscaleBaseAmount(baseAmt, mkt.SizeDecimals) != req.Size {
		return LighterParams{}, errors.New("size must match the venue lot")
	}
	priceU32, err := exactLighterPrice(req.Price, mkt.PriceDecimals)
	if err != nil {
		return LighterParams{}, err
	}
	var trigU32 uint32
	if req.TriggerPrice > 0 {
		trigU32, err = exactLighterPrice(req.TriggerPrice, mkt.PriceDecimals)
		if err != nil {
			return LighterParams{}, err
		}
	}
	limitPxStr := lighter.FormatDecimalPrice(req.Price, mkt.PriceDecimals)
	estMicro, err := lighterOrderMicroUSD(baseAmt, priceU32, mkt)
	if err != nil {
		return LighterParams{}, err
	}
	refMarkStr := ""
	if req.TriggerPrice > 0 {
		refMarkStr = lighter.FormatDecimalPrice(req.TriggerPrice, mkt.PriceDecimals)
	} else if mkt.MarkPrice > 0 {
		refMarkStr = lighter.FormatDecimalPrice(mkt.MarkPrice, mkt.PriceDecimals)
	}

	return LighterParams{BaseAmount: baseAmt, Price: priceU32, TriggerPrice: trigU32, EstimatedMicroUSD: estMicro, ReferenceMarkPrice: refMarkStr, LimitPriceDecimal: limitPxStr}, nil
}

// A nil schedule means immediate cancellation. A zero timestamp only
// disarms a previously scheduled cancel-all.
func LighterCancelAll(rec tradeaccounts.VenueAccountPublic, schedule *uint64) (venuecrypto.LighterCancelAllIntent, error) {
	var i venuecrypto.LighterCancelAllIntent
	if rec.Venue != "lighter" || rec.AccountType != "lighter_api" || rec.LighterAccountIndex <= 0 || (rec.Network != "testnet" && rec.Network != "mainnet") {
		return i, errors.New("unbound Lighter cancellation")
	}
	_, chain, err := venuecrypto.ValidateLighterNetworkAndChainCustodyV2(rec.Network, 0, true)
	if err != nil {
		return i, err
	}
	i.Network, i.ChainID, i.AccountIndex, i.ApiKeyIndex = rec.Network, chain, rec.LighterAccountIndex, rec.LighterApiKeyIndex
	i.TimeInForce = venuecrypto.LighterCancelAllImmediate
	if schedule != nil {
		if *schedule > math.MaxInt64 {
			return venuecrypto.LighterCancelAllIntent{}, errors.New("invalid Lighter cancellation schedule")
		}
		i.TimeInForce = venuecrypto.LighterCancelAllScheduled
		i.Time = int64(*schedule)
		if i.Time == 0 {
			i.TimeInForce = venuecrypto.LighterCancelAllAbortScheduled
		}
	}
	return i, nil
}

// LighterRequest is the scoped input shared by a single reviewed intent
// and independent batch legs. Nonces and operation IDs come from the caller.
type LighterRequest struct {
	Account tradeaccounts.VenueAccountPublic
	Network string
	Chain   uint32
	Attrs   venuecrypto.LighterIntegratorAttrs
	Now     time.Time
}

func (r LighterRequest) Order(mkt lighter.MarketMeta, params LighterParams, lev uint32, prepID string, clientID, nonce int64) venuecrypto.LighterOrderIntent {
	return venuecrypto.LighterOrderIntent{
		Network:            r.Network,
		ChainID:            r.Chain,
		OperationID:        prepID,
		Asset:              mkt.Symbol,
		EstimatedMicroUSD:  params.EstimatedMicroUSD,
		ReferenceMarkPrice: params.ReferenceMarkPrice,
		LimitPriceDecimal:  params.LimitPriceDecimal,
		Leverage:           lev,
		AccountIndex:       r.Account.LighterAccountIndex,
		ApiKeyIndex:        r.Account.LighterApiKeyIndex,
		MarketIndex:        mkt.MarketID,
		ClientOrderIndex:   clientID,
		BaseAmount:         params.BaseAmount,
		Price:              params.Price,
		SizeDecimals:       uint8(mkt.SizeDecimals),
		PriceDecimals:      uint8(mkt.PriceDecimals),
		IsAsk:              params.IsAsk,
		OrderType:          params.OrderType,
		TimeInForce:        params.TimeInForce,
		ReduceOnly:         params.ReduceOnly,
		TriggerPrice:       params.TriggerPrice,
		OrderExpiry:        params.OrderExpiry,
		Nonce:              nonce,
		ExpiredAt:          r.Now.UnixMilli() + LighterTxExpiryWindowMs,
		IntentExpiresAt:    r.Now.Unix() + 120,
		Attributes:         r.Attrs,
	}

}
func (r LighterRequest) Modify(mkt lighter.MarketMeta, params LighterParams, prepID string, orderIndex, nonce int64) venuecrypto.LighterModifyIntent {
	return venuecrypto.LighterModifyIntent{
		Network:            r.Network,
		ChainID:            r.Chain,
		OperationID:        prepID,
		Asset:              mkt.Symbol,
		EstimatedMicroUSD:  params.EstimatedMicroUSD,
		ReferenceMarkPrice: params.ReferenceMarkPrice,
		LimitPriceDecimal:  params.LimitPriceDecimal,
		AccountIndex:       r.Account.LighterAccountIndex,
		ApiKeyIndex:        r.Account.LighterApiKeyIndex,
		MarketIndex:        mkt.MarketID,
		OrderIndex:         orderIndex,
		BaseAmount:         params.BaseAmount,
		Price:              params.Price,
		TriggerPrice:       params.TriggerPrice,
		Nonce:              nonce,
		ExpiredAt:          r.Now.UnixMilli() + LighterTxExpiryWindowMs,
		IntentExpiresAt:    r.Now.Unix() + 120,
		Attributes:         r.Attrs,
	}

}
func (r LighterRequest) Group(batch LighterBatch, prepID string, nonce int64) venuecrypto.LighterGroupedOrdersIntent {
	return venuecrypto.LighterGroupedOrdersIntent{
		Network:           r.Network,
		ChainID:           r.Chain,
		OperationID:       prepID,
		Asset:             batch.Markets[0].Symbol,
		EstimatedMicroUSD: batch.Notional,
		AccountIndex:      r.Account.LighterAccountIndex,
		ApiKeyIndex:       r.Account.LighterApiKeyIndex,
		GroupingType:      batch.GroupType,
		Orders:            batch.Group,
		Nonce:             nonce,
		ExpiredAt:         r.Now.UnixMilli() + LighterTxExpiryWindowMs,
		IntentExpiresAt:   r.Now.Unix() + 120,
		Attributes:        r.Attrs,
	}

}
