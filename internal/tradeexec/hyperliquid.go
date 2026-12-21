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
	baseDec := 6
	if isSpot {
		baseDec = 8
	}
	maxDec := baseDec - szDecimals
	if maxDec < 0 {
		maxDec = 0
	}
	exp := int(math.Floor(math.Log10(price)))
	sigDec := 5 - 1 - exp
	dec := sigDec
	if dec > maxDec {
		dec = maxDec
	}
	if dec < 0 {
		factor := math.Pow10(-dec)
		rounded := math.Round(price/factor) * factor
		return strconv.FormatFloat(rounded, 'f', 0, 64)
	}
	scale := math.Pow10(dec)
	rounded := math.Round(price*scale) / scale
	out := strconv.FormatFloat(rounded, 'f', dec, 64)
	if strings.ContainsRune(out, '.') {
		out = strings.TrimRight(out, "0")
		out = strings.TrimRight(out, ".")
	}
	return out
}
func FormatHyperliquidSize(qty float64, szDecimals int) (string, error) {
	if math.IsNaN(qty) || math.IsInf(qty, 0) || qty <= 0 {
		return "", errors.New("order size must be positive")
	}
	dec := szDecimals
	if dec < 0 {
		dec = 0
	}
	if dec > 8 {
		dec = 8
	}
	factor := math.Pow10(dec)
	rounded := math.Round(qty*factor) / factor
	if rounded <= 0 {
		return "", fmt.Errorf("order size %.8f rounds to zero at szDecimals=%d", qty, dec)
	}
	s := strconv.FormatFloat(rounded, 'f', dec, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
	}
	if s == "" || s == "0" {
		return "", fmt.Errorf("order size rounds to zero at szDecimals=%d", dec)
	}
	return s, nil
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
		trig = &venuecrypto.HyperliquidOrderTrigger{
			IsMarket:     req.TriggerIsMarket,
			TriggerPrice: FormatHyperliquidPrice(req.TriggerPrice, mkt.SzDecimals, isSpot),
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
		if side == trade.SideBuy {
			px = anchorPx * 1.015
		} else {
			px = anchorPx * 0.985
		}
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

	sizeStr, szErr := FormatHyperliquidSize(req.Quantity, mkt.SzDecimals)
	if szErr != nil {
		return HyperliquidDraft{}, szErr
	}
	grouping := strings.TrimSpace(req.Grouping)
	if grouping == "" {
		grouping = "na"
	}
	draft := hyperliquid.OrderDraft{
		Asset:          mkt.Symbol,
		IsBuy:          side == trade.SideBuy,
		IsCross:        isCrossPtr,
		LimitPrice:     FormatHyperliquidPrice(px, mkt.SzDecimals, isSpot),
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
		if req.Side == trade.SideBuy {
			terms.Price *= 1.015
		} else {
			terms.Price *= 0.985
		}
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
	sizeStr, szErr := FormatHyperliquidSize(req.Quantity, mkt.SzDecimals)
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
