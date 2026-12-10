package hyperliquid

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const takerFeeMilliBps uint64 = 35 // 3.5 bps base taker estimate (35 / 100,000)

func findMarket(snapshot MarketSnapshot, symbol string) (MarketMeta, bool) {
	return snapshot.LookupMarket(symbol)
}

func fracDigitsCount(normalizedDecimal string) int {
	dot := strings.IndexByte(normalizedDecimal, '.')
	if dot < 0 {
		return 0
	}
	return len(normalizedDecimal) - dot - 1
}

// validatePricePrecision enforces Hyperliquid price precision:
// integer prices are always accepted, while non-integer prices are limited to
// <= 5 significant figures and <= max(0, (8 if spot else 6) - szDecimals) decimal places.
func validatePricePrecision(normPrice string, szDecimals int, isSpot bool) error {
	dot := strings.IndexByte(normPrice, '.')
	if dot < 0 {
		return nil
	}
	baseDec := 6
	kind := "perp"
	if isSpot {
		baseDec = 8
		kind = "spot"
	}
	maxDecimals := baseDec - szDecimals
	if maxDecimals < 0 {
		maxDecimals = 0
	}
	if fracDigitsCount(normPrice) > maxDecimals {
		return fmt.Errorf("limit price exceeds maximum %d decimal places for %s szDecimals=%d", maxDecimals, kind, szDecimals)
	}
	sig := strings.ReplaceAll(normPrice, ".", "")
	sig = strings.TrimLeft(sig, "0")
	if len(sig) > 5 {
		return errors.New("limit price exceeds 5 significant figures")
	}
	return nil
}

// PreviewOrder validates an operator OrderDraft against live/cached market metadata
// and signer policy, returning a deterministic EIP-712 review preview without touching
// private key material.
func PreviewOrder(snapshot MarketSnapshot, policy venuecrypto.HyperliquidPolicy, req OrderDraft, lastNonce, nextNonce uint64, now int64) (OrderPreview, venuecrypto.HyperliquidOrderIntent, error) {
	return PreviewOrderForProfile(snapshot, policy, req, lastNonce, nextNonce, now, false, 0)
}

// PreviewOrderForCustodyV2 validates an operator OrderDraft under Custody V2 wallet policy
// bounds (allowing mainnet when authorized by Custody V2 + owner step-up).
func PreviewOrderForCustodyV2(snapshot MarketSnapshot, policy venuecrypto.HyperliquidPolicy, req OrderDraft, lastNonce, nextNonce uint64, now int64) (OrderPreview, venuecrypto.HyperliquidOrderIntent, error) {
	return previewOrderInternal(snapshot, policy, req, lastNonce, nextNonce, now, false, 0, true)
}

// PreviewOrderForProfile validates an operator OrderDraft with optional mainnet-capped ceilings.
func PreviewOrderForProfile(snapshot MarketSnapshot, policy venuecrypto.HyperliquidPolicy, req OrderDraft, lastNonce, nextNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) (OrderPreview, venuecrypto.HyperliquidOrderIntent, error) {
	return previewOrderInternal(snapshot, policy, req, lastNonce, nextNonce, now, mainnetCapped, maxOrderMicroUSD, false)
}

func previewOrderInternal(snapshot MarketSnapshot, policy venuecrypto.HyperliquidPolicy, req OrderDraft, lastNonce, nextNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64, custodyV2Mainnet bool) (OrderPreview, venuecrypto.HyperliquidOrderIntent, error) {
	market, ok := findMarket(snapshot, req.Asset)
	if !ok {
		return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, errors.New("unknown Hyperliquid perpetual market")
	}
	isSpot := market.IsSpot || venuecrypto.IsHyperliquidSpotAssetIndex(market.AssetIndex)
	levVal := req.Leverage
	isCross := false
	if req.IsCross != nil {
		isCross = *req.IsCross
	}
	reduceOnly := req.ReduceOnly
	if isSpot {
		if levVal == 0 {
			levVal = 1
		}
		if levVal > 1 {
			return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, errors.New("Hyperliquid spot orders only support 1x leverage")
		}
		if reduceOnly {
			return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, errors.New("Hyperliquid spot orders cannot set reduceOnly")
		}
		isCross = false
	} else {
		if market.MaxLeverage > 0 && levVal > market.MaxLeverage {
			return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, errors.New("leverage exceeds market maximum")
		}
		if isCross && market.OnlyIsolated {
			return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, errors.New("cross margin rejected on onlyIsolated market")
		}
	}
	normPrice, err := venuecrypto.NormalizeHyperliquidDecimal(req.LimitPrice)
	if err != nil {
		return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, err
	}
	if err := validatePricePrecision(normPrice, market.SzDecimals, isSpot); err != nil {
		return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, err
	}
	normSize, err := venuecrypto.NormalizeHyperliquidDecimal(req.Size)
	if err != nil {
		return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, err
	}
	if market.SzDecimals >= 0 && fracDigitsCount(normSize) > market.SzDecimals {
		return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, errors.New("order size exceeds market szDecimals precision")
	}
	normMark, err := venuecrypto.NormalizeHyperliquidDecimal(market.MarkPrice)
	if err != nil {
		return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, errors.New("market mark price unavailable")
	}
	var normTrigger *venuecrypto.HyperliquidOrderTrigger
	if req.Trigger != nil {
		tpsl := strings.ToLower(strings.TrimSpace(req.Trigger.TPSL))
		if tpsl != "tp" && tpsl != "sl" {
			return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, errors.New("trigger tpsl must be tp or sl")
		}
		trigNorm, tErr := venuecrypto.NormalizeHyperliquidDecimal(req.Trigger.TriggerPrice)
		if tErr != nil {
			return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, tErr
		}
		if pErr := validatePricePrecision(trigNorm, market.SzDecimals, isSpot); pErr != nil {
			return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, pErr
		}
		normTrigger = &venuecrypto.HyperliquidOrderTrigger{
			IsMarket:     req.Trigger.IsMarket,
			TriggerPrice: trigNorm,
			TPSL:         tpsl,
		}
	}
	tif := req.TimeInForce
	if tif == "" {
		tif = "Gtc"
	}
	grouping := strings.TrimSpace(req.Grouping)
	if grouping == "" {
		grouping = "na"
	}
	expiresAt := now + 120
	if policy.ExpiresAt > 0 && expiresAt > policy.ExpiresAt {
		expiresAt = policy.ExpiresAt
	}
	builderAddr := strings.TrimSpace(req.BuilderAddress)
	builderFeeTenthsBps := req.BuilderFeeTenthsBps
	if !req.SkipBuilderFee && builderAddr == "" && builderFeeTenthsBps == 0 {
		if sched := onchain.EffectiveHyperliquidBuilderFee(policy.Network, req.FeeTier); sched.Enabled {
			builderAddr = sched.BuilderAddress
			builderFeeTenthsBps = sched.FeeTenthsBps
		}
	}
	if builderFeeTenthsBps > onchain.MaxHyperliquidBuilderFeeTenthsBps {
		return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, errors.New("builder fee exceeds Hyperliquid 0.10% perp cap")
	}
	intent := venuecrypto.HyperliquidOrderIntent{
		Network:             policy.Network,
		Asset:               market.Symbol,
		AssetIndex:          market.AssetIndex,
		IsBuy:               req.IsBuy,
		IsCross:             isCross,
		LimitPrice:          normPrice,
		Size:                normSize,
		ReferenceMarkPrice:  normMark,
		Leverage:            levVal,
		ReduceOnly:          reduceOnly,
		TimeInForce:         tif,
		Grouping:            grouping,
		Trigger:             normTrigger,
		ClientOrderID:       req.ClientOrderID,
		BuilderAddress:      builderAddr,
		BuilderFeeTenthsBps: builderFeeTenthsBps,
		Nonce:               nextNonce,
		ExpiresAt:           expiresAt,
	}
	var (
		notional uint64
		vErr     error
	)
	if custodyV2Mainnet {
		notional, vErr = venuecrypto.ValidateHyperliquidOrderIntentForCustodyV2(intent, policy, lastNonce, now)
	} else {
		notional, vErr = venuecrypto.ValidateHyperliquidOrderIntentForProfile(intent, policy, lastNonce, now, mainnetCapped, maxOrderMicroUSD)
	}
	if vErr != nil {
		return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, vErr
	}
	packed, err := venuecrypto.EncodeHyperliquidOrderAction(intent)
	if err != nil {
		return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, err
	}
	connID, err := venuecrypto.HyperliquidActionConnectionID(packed, intent.Nonce, policy.VaultAddress)
	if err != nil {
		return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, err
	}
	digest, err := venuecrypto.HyperliquidAgentDigest(policy.Network, connID)
	if err != nil {
		return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, err
	}
	bps, _, err := venuecrypto.PriceDeviationBps(normPrice, normMark)
	if err != nil {
		return OrderPreview{}, venuecrypto.HyperliquidOrderIntent{}, err
	}
	lev := uint64(intent.Leverage)
	margin := (notional + lev - 1) / lev
	fee := (notional/100_000)*takerFeeMilliBps + ((notional%100_000)*takerFeeMilliBps)/100_000
	var builderFee uint64
	if intent.BuilderAddress != "" && intent.BuilderFeeTenthsBps > 0 {
		// BuilderFeeTenthsBps is in 1/10th bps (i.e. 1 / 100,000 of notional).
		bf := uint64(intent.BuilderFeeTenthsBps)
		builderFee = (notional/100_000)*bf + ((notional%100_000)*bf)/100_000
	}

	return OrderPreview{
		Intent:                      intent,
		NormalizedPrice:             normPrice,
		NormalizedSize:              normSize,
		ReferenceMarkPrice:          normMark,
		NotionalMicroUSD:            notional,
		InitialMarginMicro:          margin,
		EstimatedFeeMicroUSD:        fee,
		EstimatedBuilderFeeMicroUSD: builderFee,
		PriceDeviationBps:           bps,
		ConnectionID:                "0x" + hex.EncodeToString(connID[:]),
		TypedDataDigest:             "0x" + hex.EncodeToString(digest[:]),
	}, intent, nil
}
