package tradeexec

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// FormatHyperliquidPrice formats a Hyperliquid perp or spot price without scientific notation,
// obeying <= 5 significant figures and <= max(0, (8 if spot else 6) - szDecimals) decimal places.
func FormatHyperliquidPrice(price float64, szDecimals int, isSpot bool) string {
	if math.IsNaN(price) || math.IsInf(price, 0) || price <= 0 {
		return "0"
	}
	return formatPrice(price, szDecimals, isSpot, "")
}

// Limit orders never round through the user's price. Quantize the decimal
// representation so a price already on the tick cannot drift a tick.
func formatPrice(price float64, size int, spot bool, side string) string {
	if !isFinitePos(price) {
		return "0"
	}
	places := 6
	if spot {
		places = 8
	}
	decimals := max(0, min(places-size, 4-int(math.Floor(math.Log10(price)))))
	scale := math.Pow10(decimals)
	ticks := math.Round(price * scale)
	if side == trade.SideBuy && ticks/scale > price {
		ticks--
	}
	if side == trade.SideSell && ticks/scale < price {
		ticks++
	}
	return strconv.FormatFloat(ticks/scale, 'f', -1, 64)
}

func FormatHyperliquidSize(qty float64, szDecimals int) (string, error) {
	if !isFinitePos(qty) {
		return "", errors.New("order size must be positive")
	}
	scale := math.Pow10(max(0, min(szDecimals, 8)))
	size := math.Round(qty*scale) / scale
	if !isFinitePos(size) {
		return "", fmt.Errorf("invalid order size at szDecimals=%d", szDecimals)
	}
	return strconv.FormatFloat(size, 'f', -1, 64), nil
}

func exactHyperliquidSize(qty float64, decimals int) (string, error) {
	size, err := FormatHyperliquidSize(qty, decimals)
	if err != nil {
		return "", err
	}
	if parsed, _ := strconv.ParseFloat(size, 64); parsed != qty {
		return "", fmt.Errorf("quantity must match the venue lot (%d decimal places)", decimals)
	}
	return size, nil
}

func (q ModifyTerms) HyperliquidTerms() OrderTerms {
	kind := "limit"
	if q.TriggerPrice > 0 {
		kind = "trigger"
	}
	return OrderTerms{Symbol: q.Symbol, Side: q.Side, Quantity: q.Size, Price: q.Price, OrderType: kind, Leverage: q.Leverage, ReduceOnly: q.ReduceOnly, TimeInForce: q.TimeInForce, TriggerPrice: q.TriggerPrice, TriggerIsMarket: q.TriggerIsMarket, TPSL: q.TPSL, VaultAddress: q.VaultAddress, ClientOrderID: q.ClientOrderID}
}

type HyperliquidDraft struct {
	Draft hyperliquid.OrderDraft
	Price float64
	Spot  bool
}

// PrepareHyperliquid applies the same market, precision, margin and trigger rules
// to owner reviews, modifications and automated submissions.
func PrepareHyperliquid(mkt hyperliquid.MarketMeta, req OrderTerms, modify bool) (HyperliquidDraft, error) {
	side := strings.ToLower(strings.TrimSpace(req.Side))
	if side != trade.SideBuy && side != trade.SideSell {
		return HyperliquidDraft{}, errors.New("side must be buy or sell")
	}
	if math.IsNaN(req.Quantity) || math.IsInf(req.Quantity, 0) || req.Quantity <= 0 {
		return HyperliquidDraft{}, errors.New("quantity must be positive")
	}
	isSpot := mkt.IsSpot || venuecrypto.IsHyperliquidSpotAssetIndex(mkt.AssetIndex)
	lev := req.Leverage
	var isCrossPtr *bool
	reduceOnly := req.ReduceOnly
	if isSpot {
		if lev > 1 {
			return HyperliquidDraft{}, fmt.Errorf("%w: Hyperliquid spot orders only support 1x leverage", custody.ErrPolicyDenied)
		}
		lev = 1
		if reduceOnly {
			return HyperliquidDraft{}, fmt.Errorf("%w: Hyperliquid spot orders cannot set reduceOnly", custody.ErrPolicyDenied)
		}
		v := false
		isCrossPtr = &v
	} else {
		if lev == 0 {
			lev = 1
		}
		mm := strings.ToLower(strings.TrimSpace(req.MarginMode))
		if mm == "cross" {
			if mkt.OnlyIsolated {
				return HyperliquidDraft{}, fmt.Errorf("%w: cross margin rejected on onlyIsolated market", custody.ErrPolicyDenied)
			}
			v := true
			isCrossPtr = &v
		} else if mm == "isolated" {
			v := false
			isCrossPtr = &v
		}
	}

	var trig *venuecrypto.HyperliquidOrderTrigger
	tpsl := strings.ToLower(strings.TrimSpace(req.TPSL))
	if tpsl != "" || req.TriggerPrice > 0 {
		if tpsl != "tp" && tpsl != "sl" {
			return HyperliquidDraft{}, errors.New("tpsl must be tp or sl when triggerPrice is set")
		}
		if math.IsNaN(req.TriggerPrice) || math.IsInf(req.TriggerPrice, 0) || req.TriggerPrice <= 0 {
			return HyperliquidDraft{}, errors.New("triggerPrice must be positive")
		}
		trigger := FormatHyperliquidPrice(req.TriggerPrice, mkt.SzDecimals, isSpot)
		if v, _ := strconv.ParseFloat(trigger, 64); v != req.TriggerPrice {
			return HyperliquidDraft{}, errors.New("trigger price must match the venue tick")
		}
		trig = &venuecrypto.HyperliquidOrderTrigger{
			IsMarket:     req.TriggerIsMarket,
			TriggerPrice: trigger,
			TPSL:         tpsl,
		}
	}

	markPx, _ := strconv.ParseFloat(strings.TrimSpace(mkt.MarkPrice), 64)
	px := req.Price
	if px <= 0 {
		anchorPx := markPx
		if trig != nil && req.TriggerIsMarket && req.TriggerPrice > 0 {
			anchorPx = req.TriggerPrice
		}
		if anchorPx <= 0 {
			return HyperliquidDraft{}, errors.New("price required when mark price is unavailable")
		}
		px = trade.MarketLimit(anchorPx, side, trade.MarketSlippageBPS)
	}

	tif := "Gtc"
	switch strings.ToLower(strings.TrimSpace(req.TimeInForce)) {
	case "ioc":
		tif = "Ioc"
	case "alo":
		tif = "Alo"
	case "gtc":
		tif = "Gtc"
	default:
		if strings.EqualFold(strings.TrimSpace(req.OrderType), "market") || strings.EqualFold(strings.TrimSpace(req.Strategy), "market") {
			tif = "Ioc"
		}
	}

	sizeStr, szErr := exactHyperliquidSize(req.Quantity, mkt.SzDecimals)
	if szErr != nil {
		return HyperliquidDraft{}, szErr
	}
	limit := formatPrice(px, mkt.SzDecimals, isSpot, side)
	px, _ = strconv.ParseFloat(limit, 64)
	if !isFinitePos(px) {
		return HyperliquidDraft{}, errors.New("price below the venue tick")
	}
	grouping := strings.TrimSpace(req.Grouping)
	if grouping == "" {
		grouping = "na"
	}
	draft := hyperliquid.OrderDraft{
		Asset:          mkt.Symbol,
		IsBuy:          side == trade.SideBuy,
		IsCross:        isCrossPtr,
		LimitPrice:     limit,
		Size:           sizeStr,
		Leverage:       lev,
		ReduceOnly:     reduceOnly,
		TimeInForce:    tif,
		Grouping:       grouping,
		Trigger:        trig,
		ClientOrderID:  strings.TrimSpace(req.ClientOrderID),
		SkipBuilderFee: modify,
	}

	return HyperliquidDraft{Draft: draft, Price: px, Spot: isSpot}, nil
}

func HyperliquidLeg(mkt hyperliquid.MarketMeta, req trade.OrderRequest, refPrice float64, clientID string) (HyperliquidDraft, *OrderBatch, error) {
	terms := ExecutionLeg(req, refPrice)
	terms.ClientOrderID = clientID
	terms.Grouping = req.Grouping
	terms.Price = refPrice
	tif := strings.ToLower(strings.TrimSpace(req.TimeInForce))
	if terms.TriggerPrice > 0 && terms.TriggerIsMarket {
		terms.Price = 0
	} else if req.Strategy == trade.StrategyMarket && tif != "alo" && tif != "gtc" && refPrice > 0 {
		terms.Price = trade.MarketLimit(refPrice, req.Side, trade.MarketSlippageBPS)
	}
	prepared, err := PrepareHyperliquid(mkt, terms, false)
	if err != nil {
		return HyperliquidDraft{}, nil, err
	}
	if !prepared.Spot && HasProtection(req) {
		req.Symbol = mkt.Symbol
		req.Leverage = prepared.Draft.Leverage
		batch := ProtectionBatch(req, req.Quantity, prepared.Price, req.Strategy, prepared.Draft.TimeInForce, req.VaultAddress)
		batch.Orders[0].ClientOrderID = clientID
		return prepared, &batch, nil
	}
	return prepared, nil, nil
}

func (t Target) HyperliquidCancel(m hyperliquid.MarketMeta, now int64) (venuecrypto.HyperliquidCancelIntent, venuecrypto.HyperliquidPolicy) {
	return venuecrypto.HyperliquidCancelIntent{Network: t.Network, Asset: m.Symbol, AssetIndex: m.AssetIndex, OrderID: t.OrderID, ExpiresAt: now + 60},
		venuecrypto.HyperliquidPolicy{Version: 1, Network: t.Network, VaultAddress: t.Vault}
}

type TWAPTerms struct {
	Symbol          string  `json:"symbol"`
	Side            string  `json:"side"` // buy | sell
	Quantity        float64 `json:"quantity"`
	DurationMinutes uint32  `json:"minutes"`
	Randomize       bool    `json:"randomize,omitempty"`
	ReduceOnly      bool    `json:"reduceOnly,omitempty"`
	Leverage        uint32  `json:"leverage,omitempty"`
	MarginMode      string  `json:"marginMode,omitempty"`
	VaultAddress    string  `json:"vaultAddress,omitempty"`
	Prepare         bool    `json:"prepare,omitempty"`
	PrepareID       string  `json:"prepareId,omitempty"`
}

type HyperliquidTWAP struct {
	Intent   venuecrypto.HyperliquidTwapOrderIntent
	Risk     trade.OrderRequest
	Mark     float64
	Spot     bool
	Notional uint64
}

func (req TWAPTerms) PrepareHyperliquid(mkt hyperliquid.MarketMeta) (HyperliquidTWAP, error) {
	side := strings.ToLower(strings.TrimSpace(req.Side))
	if side != trade.SideBuy && side != trade.SideSell {
		return HyperliquidTWAP{}, errors.New("side must be buy or sell")
	}
	if math.IsNaN(req.Quantity) || math.IsInf(req.Quantity, 0) || req.Quantity <= 0 {
		return HyperliquidTWAP{}, errors.New("quantity must be positive")
	}
	if req.DurationMinutes < 5 || req.DurationMinutes > 1440 {
		return HyperliquidTWAP{}, errors.New("minutes must be between 5 and 1440 for Hyperliquid native TWAP")
	}
	isSpot := mkt.IsSpot || venuecrypto.IsHyperliquidSpotAssetIndex(mkt.AssetIndex)
	if isSpot && req.ReduceOnly {
		return HyperliquidTWAP{}, fmt.Errorf("%w: Hyperliquid spot orders cannot set reduceOnly", custody.ErrPolicyDenied)
	}
	markPx, _ := strconv.ParseFloat(strings.TrimSpace(mkt.MarkPrice), 64)
	if !(markPx > 0) || math.IsInf(markPx, 0) {
		return HyperliquidTWAP{}, errors.New("mark price required for Hyperliquid native TWAP sizing")
	}
	lev := req.Leverage
	if isSpot {
		if lev > 1 {
			return HyperliquidTWAP{}, fmt.Errorf("%w: spot only supports 1x leverage", custody.ErrPolicyDenied)
		}
		lev = 1
	} else if lev == 0 {
		lev = 1
	}
	sizeStr, szErr := exactHyperliquidSize(req.Quantity, mkt.SzDecimals)
	if szErr != nil {
		return HyperliquidTWAP{}, szErr
	}
	markStr := FormatHyperliquidPrice(markPx, mkt.SzDecimals, isSpot)
	modeReq := trade.OrderRequest{Venue: "hyperliquid", Symbol: mkt.Symbol, Side: side, Quantity: req.Quantity, Leverage: lev, ReduceOnly: req.ReduceOnly, Mode: trade.ModeManual}

	notional, err := venuecrypto.ComputeNotionalMicroUSD(markStr, sizeStr)
	if err != nil {
		return HyperliquidTWAP{}, err
	}
	intent := venuecrypto.HyperliquidTwapOrderIntent{
		Asset:              mkt.Symbol,
		AssetIndex:         mkt.AssetIndex,
		IsBuy:              side == trade.SideBuy,
		Size:               sizeStr,
		ReferenceMarkPrice: markStr,
		ReduceOnly:         req.ReduceOnly,
		DurationMinutes:    req.DurationMinutes,
		Randomize:          req.Randomize,
		Leverage:           lev,
	}
	return HyperliquidTWAP{Intent: intent, Risk: modeReq, Mark: markPx, Spot: isSpot, Notional: notional}, nil
}

func HyperliquidTWAPCancel(network string, mkt hyperliquid.MarketMeta, id uint64, now int64) venuecrypto.HyperliquidTwapCancelIntent {
	return venuecrypto.HyperliquidTwapCancelIntent{Network: network, Asset: mkt.Symbol, AssetIndex: mkt.AssetIndex, TwapID: id, ExpiresAt: now + 60}
}
func HyperliquidScheduleCancel(network string, at uint64, now int64) venuecrypto.HyperliquidScheduleCancelIntent {
	return venuecrypto.HyperliquidScheduleCancelIntent{Network: network, TimeMs: at, ExpiresAt: now + 60}
}
