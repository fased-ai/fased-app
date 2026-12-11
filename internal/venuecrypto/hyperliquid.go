package venuecrypto

import (
	"encoding/hex"
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
)

const (
	// HyperliquidActivationEnabled remains false until explicit owner Live-Trading authorization.
	HyperliquidActivationEnabled = false

	// HyperliquidMaxHardLeverage bounds maximum leverage any policy may permit.
	HyperliquidMaxHardLeverage uint32 = 50

	// HyperliquidMaxHardNotionalMicroUSD bounds single-order notional to $100,000.00.
	HyperliquidMaxHardNotionalMicroUSD uint64 = 100_000_000_000

	// HyperliquidSpotAssetIndexOffset is Hyperliquid L1's asset-index base for spot pairs (10000 + spotIndex).
	HyperliquidSpotAssetIndexOffset uint32 = 10000

	// HyperliquidSpotMaxAssetIndex bounds Hyperliquid spot pairs (10000..99999).
	HyperliquidSpotMaxAssetIndex uint32 = 99999

	// HyperliquidHip3AssetIndexOffset is the base index for builder-deployed HIP-3 perps (100000 + dexIndex*10000 + asset).
	HyperliquidHip3AssetIndexOffset uint32 = 100000

	// HyperliquidMaxAssetIndex bounds perp, spot, and builder-deployed HIP-3 asset indices.
	HyperliquidMaxAssetIndex uint32 = 9_999_999

	hyperliquidMainnetCappedMaxOrderHardCap uint64 = 250_000_000
)

// IsHyperliquidSpotAssetIndex reports whether idx addresses a Hyperliquid L1 spot market (10000..99999).
func IsHyperliquidSpotAssetIndex(idx uint32) bool {
	return idx >= HyperliquidSpotAssetIndexOffset && idx <= HyperliquidSpotMaxAssetIndex
}

// HyperliquidPolicy bounds controlled Hyperliquid L1 order signing.
type HyperliquidPolicy struct {
	Version                   int      `json:"version"`
	Network                   string   `json:"network"`
	AllowedAssets             []string `json:"allowedAssets"`
	MaxLeverage               uint32   `json:"maxLeverage"`
	MaxNotionalMicroUSD       uint64   `json:"maxNotionalMicroUsd"`
	MaxOrderPriceBpsDeviation uint32   `json:"maxOrderPriceBpsDeviation"`
	VaultAddress              string   `json:"vaultAddress,omitempty"`
	ExpiresAt                 int64    `json:"expiresAt"`
}

// HyperliquidOrderTrigger configures a Hyperliquid trigger (TP/SL) order type instead of limit TIF.
type HyperliquidOrderTrigger struct {
	IsMarket     bool   `json:"isMarket"`
	TriggerPrice string `json:"triggerPx"`
	TPSL         string `json:"tpsl"` // "tp" | "sl"
}

// HyperliquidOrderIntent represents a single bounded limit or trigger order intent for EIP-712 signing.
type HyperliquidOrderIntent struct {
	Network             string                   `json:"network"`
	Asset               string                   `json:"asset"`
	AssetIndex          uint32                   `json:"assetIndex"`
	IsBuy               bool                     `json:"isBuy"`
	LimitPrice          string                   `json:"limitPrice"`
	Size                string                   `json:"size"`
	ReferenceMarkPrice  string                   `json:"referenceMarkPrice"`
	Leverage            uint32                   `json:"leverage"`
	IsCross             bool                     `json:"isCross,omitempty"`
	ReduceOnly          bool                     `json:"reduceOnly"`
	TimeInForce         string                   `json:"timeInForce"`
	Grouping            string                   `json:"grouping"`
	Trigger             *HyperliquidOrderTrigger `json:"trigger,omitempty"`
	ClientOrderID       string                   `json:"clientOrderId,omitempty"`
	BuilderAddress      string                   `json:"builderAddress,omitempty"`
	BuilderFeeTenthsBps uint32                   `json:"builderFeeTenthsBps,omitempty"`
	Nonce               uint64                   `json:"nonce"`
	ExpiresAt           int64                    `json:"expiresAt"`
}

// HyperliquidBatchOrderIntent represents up to 20 orders in one atomic L1 action (e.g. normalTpsl, scale).
type HyperliquidBatchOrderIntent struct {
	Network             string                   `json:"network"`
	Orders              []HyperliquidOrderIntent `json:"orders"`
	Grouping            string                   `json:"grouping"` // "na" | "normalTpsl" | "positionTpsl"
	BuilderAddress      string                   `json:"builderAddress,omitempty"`
	BuilderFeeTenthsBps uint32                   `json:"builderFeeTenthsBps,omitempty"`
	Nonce               uint64                   `json:"nonce"`
	ExpiresAt           int64                    `json:"expiresAt"`
}

// HyperliquidModifyIntent represents a native Hyperliquid L1 modify-by-oid action.
type HyperliquidModifyIntent struct {
	OrderID uint64                 `json:"orderId"`
	Order   HyperliquidOrderIntent `json:"order"`
}

// HyperliquidBatchModifyIntent represents up to 20 native order modifications in one L1 batchModify action.
type HyperliquidBatchModifyIntent struct {
	Network   string                    `json:"network"`
	Modifies  []HyperliquidModifyIntent `json:"modifies"`
	Nonce     uint64                    `json:"nonce"`
	ExpiresAt int64                     `json:"expiresAt"`
}

// HyperliquidBatchCancelItem identifies one resting or trigger order to cancel in a batch.
type HyperliquidBatchCancelItem struct {
	Asset      string `json:"asset"`
	AssetIndex uint32 `json:"assetIndex"`
	OrderID    uint64 `json:"orderId"`
}

// HyperliquidBatchCancelIntent cancels 1..50 orders in one atomic L1 cancel action.
type HyperliquidBatchCancelIntent struct {
	Network   string                       `json:"network"`
	Cancels   []HyperliquidBatchCancelItem `json:"cancels"`
	Nonce     uint64                       `json:"nonce"`
	ExpiresAt int64                        `json:"expiresAt"`
}

// HyperliquidUpdateIsolatedMarginIntent adjusts isolated margin (6-decimal USDC delta) on a perp position.
type HyperliquidUpdateIsolatedMarginIntent struct {
	Network       string `json:"network"`
	Asset         string `json:"asset"`
	AssetIndex    uint32 `json:"assetIndex"`
	IsBuy         bool   `json:"isBuy"`
	DeltaMicroUSD int64  `json:"ntli"`
	Nonce         uint64 `json:"nonce"`
	ExpiresAt     int64  `json:"expiresAt"`
}

// HyperliquidTwapOrderIntent schedules a native Hyperliquid L1 TWAP execution order.
type HyperliquidTwapOrderIntent struct {
	Network            string `json:"network"`
	Asset              string `json:"asset"`
	AssetIndex         uint32 `json:"assetIndex"`
	IsBuy              bool   `json:"isBuy"`
	Size               string `json:"size"`
	ReferenceMarkPrice string `json:"referenceMarkPrice"`
	ReduceOnly         bool   `json:"reduceOnly"`
	DurationMinutes    uint32 `json:"minutes"`
	Randomize          bool   `json:"randomize"`
	Leverage           uint32 `json:"leverage,omitempty"`
	Nonce              uint64 `json:"nonce"`
	ExpiresAt          int64  `json:"expiresAt"`
}

// HyperliquidTwapCancelIntent cancels an active Hyperliquid L1 TWAP order by twapId.
type HyperliquidTwapCancelIntent struct {
	Network    string `json:"network"`
	Asset      string `json:"asset"`
	AssetIndex uint32 `json:"assetIndex"`
	TwapID     uint64 `json:"twapId"`
	Nonce      uint64 `json:"nonce"`
	ExpiresAt  int64  `json:"expiresAt"`
}

// HyperliquidScheduleCancelIntent sets or clears Hyperliquid's dead-man's switch cancel timer.
type HyperliquidScheduleCancelIntent struct {
	Network   string `json:"network"`
	TimeMs    uint64 `json:"time,omitempty"`
	Nonce     uint64 `json:"nonce"`
	ExpiresAt int64  `json:"expiresAt"`
}

// HyperliquidUpdateLeverageIntent represents an explicit leverage & margin-mode
// configuration action signed before order submission.
type HyperliquidUpdateLeverageIntent struct {
	Network    string `json:"network"`
	Asset      string `json:"asset"`
	AssetIndex uint32 `json:"assetIndex"`
	Leverage   uint32 `json:"leverage"`
	IsCross    bool   `json:"isCross"`
	Nonce      uint64 `json:"nonce"`
	ExpiresAt  int64  `json:"expiresAt"`
}

// HyperliquidCancelIntent represents a single cancel-by-oid intent for EIP-712 signing.
type HyperliquidCancelIntent struct {
	Network    string `json:"network"`
	Asset      string `json:"asset"`
	AssetIndex uint32 `json:"assetIndex"`
	OrderID    uint64 `json:"orderId"`
	Nonce      uint64 `json:"nonce"`
	ExpiresAt  int64  `json:"expiresAt"`
}

// HyperliquidSignedAction holds the EIP-712 signature and canonical digests.
type HyperliquidSignedAction struct {
	Network          string `json:"network"`
	SignerAddress    string `json:"signerAddress"`
	Nonce            uint64 `json:"nonce"`
	ConnectionID     string `json:"connectionId"`
	TypedDataDigest  string `json:"typedDataDigest"`
	SignatureHex     string `json:"signatureHex"`
	SignatureR       string `json:"r"`
	SignatureS       string `json:"s"`
	SignatureV       uint8  `json:"v"`
	NotionalMicroUSD uint64 `json:"notionalMicroUsd,omitempty"`
}

// ParsePositiveDecimal parses an unsigned decimal string with at most 8 fractional
// digits into a scaled integer at 10^8 fixed precision.
func ParsePositiveDecimal(raw string) (*big.Int, error) {
	if raw == "" || len(raw) > 32 {
		return nil, errors.New("decimal value out of bounds")
	}
	dot := strings.IndexByte(raw, '.')
	intPart, fracPart := raw, ""
	if dot >= 0 {
		intPart = raw[:dot]
		fracPart = raw[dot+1:]
		if intPart == "" || fracPart == "" || strings.ContainsRune(fracPart, '.') {
			return nil, errors.New("malformed decimal value")
		}
		if len(fracPart) > 8 {
			return nil, errors.New("decimal precision exceeds 8 fractional digits")
		}
	}
	if len(intPart) > 1 && intPart[0] == '0' {
		return nil, errors.New("decimal integer cannot have leading zeros")
	}
	for i := 0; i < len(intPart); i++ {
		if intPart[i] < '0' || intPart[i] > '9' {
			return nil, errors.New("decimal contains non-digit")
		}
	}
	for i := 0; i < len(fracPart); i++ {
		if fracPart[i] < '0' || fracPart[i] > '9' {
			return nil, errors.New("decimal contains non-digit")
		}
	}
	paddedFrac := fracPart + strings.Repeat("0", 8-len(fracPart))
	combined := intPart + paddedFrac
	v, ok := new(big.Int).SetString(combined, 10)
	if !ok || v.Sign() <= 0 {
		return nil, errors.New("decimal must be strictly positive")
	}
	return v, nil
}

// NormalizeHyperliquidDecimal strips redundant trailing fractional zeros to match
// Hyperliquid's wire float_to_wire formatting.
func NormalizeHyperliquidDecimal(raw string) (string, error) {
	if _, err := ParsePositiveDecimal(raw); err != nil {
		return "", err
	}
	dot := strings.IndexByte(raw, '.')
	if dot < 0 {
		return raw, nil
	}
	intPart := raw[:dot]
	fracPart := strings.TrimRight(raw[dot+1:], "0")
	if fracPart == "" {
		return intPart, nil
	}
	return intPart + "." + fracPart, nil
}

// ComputeNotionalMicroUSD computes floor(price * size * 10^6) using exact big-integer arithmetic.
func ComputeNotionalMicroUSD(priceRaw, sizeRaw string) (uint64, error) {
	px, err := ParsePositiveDecimal(priceRaw)
	if err != nil {
		return 0, err
	}
	sz, err := ParsePositiveDecimal(sizeRaw)
	if err != nil {
		return 0, err
	}
	// px and sz are both scaled by 10^8, so product is scaled by 10^16.
	// Micro-USD is scaled by 10^6 -> divide by 10^10.
	prod := new(big.Int).Mul(px, sz)
	denom := new(big.Int).SetUint64(10_000_000_000)
	prod.Quo(prod, denom)
	if !prod.IsUint64() {
		return 0, errors.New("order notional overflows uint64 micro-USD")
	}
	n := prod.Uint64()
	if n == 0 {
		return 0, errors.New("order notional rounds below 1 micro-USD")
	}
	return n, nil
}

// PriceDeviationBps returns |limitPrice - markPrice| * 10000 / markPrice using exact integer math.
func PriceDeviationBps(limitRaw, markRaw string) (uint64, bool, error) {
	limit, err := ParsePositiveDecimal(limitRaw)
	if err != nil {
		return 0, false, err
	}
	mark, err := ParsePositiveDecimal(markRaw)
	if err != nil {
		return 0, false, err
	}
	diff := new(big.Int).Sub(limit, mark)
	if diff.Sign() < 0 {
		diff.Neg(diff)
	}
	scaled := new(big.Int).Mul(diff, big.NewInt(10000))
	q, rem := new(big.Int).QuoRem(scaled, mark, new(big.Int))
	if !q.IsUint64() {
		return 0, true, errors.New("price deviation overflows")
	}
	return q.Uint64(), rem.Sign() > 0, nil
}

// IsPassiveHyperliquidLimit reports whether a non-IOC limit order rests passively
// against markRaw (buy limit <= mark or sell limit >= mark) using exact integer math.
func IsPassiveHyperliquidLimit(isBuy bool, tif, limitRaw, markRaw string) bool {
	if strings.EqualFold(strings.TrimSpace(tif), "Ioc") {
		return false
	}
	limit, err := ParsePositiveDecimal(limitRaw)
	if err != nil {
		return false
	}
	mark, err := ParsePositiveDecimal(markRaw)
	if err != nil {
		return false
	}
	cmp := limit.Cmp(mark)
	if isBuy {
		return cmp <= 0
	}
	return cmp >= 0
}

func validHyperliquidAssetSymbol(sym string) bool {
	if len(sym) == 0 || len(sym) > 32 {
		return false
	}
	if sym[0] == '@' {
		if len(sym) < 2 {
			return false
		}
		for i := 1; i < len(sym); i++ {
			if sym[i] < '0' || sym[i] > '9' {
				return false
			}
		}
		return true
	}
	slashes := 0
	colons := 0
	for i := 0; i < len(sym); i++ {
		c := sym[i]
		if c == '/' {
			slashes++
			if slashes > 1 || colons > 0 || i == 0 || i == len(sym)-1 {
				return false
			}
			continue
		}
		if c == ':' {
			colons++
			if colons > 1 || slashes > 0 || i == 0 || i == len(sym)-1 {
				return false
			}
			continue
		}
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func assetSliceContains(allowed []string, target string) bool {
	for _, a := range allowed {
		if strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(target)) {
			return true
		}
	}
	return false
}

func validHyperliquidCloid(cloid string) bool {
	if cloid == "" {
		return true
	}
	if !strings.HasPrefix(cloid, "0x") || len(cloid) != 34 {
		return false
	}
	_, err := hex.DecodeString(cloid[2:])
	return err == nil
}

// ValidateHyperliquidPolicy enforces hard signer bounds on asset universe, leverage,
// notional USD, price collar, optional vault address, and expiry.
func ValidateHyperliquidPolicy(p HyperliquidPolicy, now int64) error {
	return ValidateHyperliquidPolicyForProfile(p, now, false, 0)
}

// ValidateHyperliquidPolicyForCustodyV2 validates a Hyperliquid policy for Custody V2
// managed accounts, allowing mainnet strictly within per-account signer policy bounds.
func ValidateHyperliquidPolicyForCustodyV2(p HyperliquidPolicy, now int64) error {
	return validateHyperliquidPolicyInternal(p, now, false, 0, true)
}

// ValidateHyperliquidPolicyForProfile validates a Hyperliquid policy, allowing mainnet when
// HyperliquidActivationEnabled or explicit mainnetCapped mode is active within hard caps.
func ValidateHyperliquidPolicyForProfile(p HyperliquidPolicy, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) error {
	return validateHyperliquidPolicyInternal(p, now, mainnetCapped, maxOrderMicroUSD, false)
}

func validateHyperliquidPolicyInternal(p HyperliquidPolicy, now int64, mainnetCapped bool, maxOrderMicroUSD uint64, custodyV2Mainnet bool) error {
	if p.Version != 1 {
		return errors.New("unsupported Hyperliquid policy version")
	}
	if p.Network != "testnet" && p.Network != "mainnet" {
		return errors.New("Hyperliquid policy network must be testnet or mainnet")
	}
	if p.Network == "mainnet" && !HyperliquidActivationEnabled && !mainnetCapped && !custodyV2Mainnet {
		return ErrUnavailable
	}
	if len(p.AllowedAssets) == 0 || len(p.AllowedAssets) > 32 {
		return errors.New("Hyperliquid policy requires 1..32 allowlisted assets")
	}
	seen := map[string]bool{}
	for _, a := range p.AllowedAssets {
		up := strings.ToUpper(a)
		if !validHyperliquidAssetSymbol(a) || seen[up] {
			return errors.New("invalid or duplicate asset in Hyperliquid policy")
		}
		seen[up] = true
	}
	if p.MaxLeverage == 0 || p.MaxLeverage > HyperliquidMaxHardLeverage {
		return errors.New("Hyperliquid leverage exceeds signer cap")
	}
	if p.MaxNotionalMicroUSD < 1_000_000 || p.MaxNotionalMicroUSD > HyperliquidMaxHardNotionalMicroUSD {
		return errors.New("Hyperliquid notional cap out of bounds")
	}
	if p.Network == "mainnet" && mainnetCapped && !HyperliquidActivationEnabled && !custodyV2Mainnet {
		if maxOrderMicroUSD == 0 || maxOrderMicroUSD > hyperliquidMainnetCappedMaxOrderHardCap {
			return errors.New("mainnet-capped per-order ceiling invalid for Hyperliquid policy")
		}
		if p.MaxNotionalMicroUSD > maxOrderMicroUSD {
			return errors.New("Hyperliquid policy notional exceeds mainnet-capped ceiling")
		}
	}
	if p.MaxOrderPriceBpsDeviation == 0 || p.MaxOrderPriceBpsDeviation > 5000 {
		return errors.New("Hyperliquid price collar must be within 1..5000 bps")
	}
	if p.VaultAddress != "" {
		if _, err := ValidateEthereumAddress(p.VaultAddress); err != nil {
			return err
		}
	}
	if p.ExpiresAt <= now {
		return errors.New("Hyperliquid policy expired")
	}
	return nil
}

// ValidateHyperliquidOrderIntent validates an order intent against policy bounds,
// fat-finger price collar, monotonic nonce, TIF, cloid, and expiry.
func ValidateHyperliquidOrderIntent(intent HyperliquidOrderIntent, policy HyperliquidPolicy, lastNonce uint64, now int64) (uint64, error) {
	return ValidateHyperliquidOrderIntentForProfile(intent, policy, lastNonce, now, false, 0)
}

// ValidateHyperliquidOrderIntentForCustodyV2 validates an order intent under Custody V2
// signer policy bounds (without legacy Stage-4 $250 capped ceilings).
func ValidateHyperliquidOrderIntentForCustodyV2(intent HyperliquidOrderIntent, policy HyperliquidPolicy, lastNonce uint64, now int64) (uint64, error) {
	return validateHyperliquidOrderIntentInternal(intent, policy, lastNonce, now, false, 0, true)
}

// ValidateHyperliquidOrderIntentForProfile validates an order intent with optional mainnet-capped profile allowance.
func ValidateHyperliquidOrderIntentForProfile(intent HyperliquidOrderIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) (uint64, error) {
	return validateHyperliquidOrderIntentInternal(intent, policy, lastNonce, now, mainnetCapped, maxOrderMicroUSD, false)
}

func validateHyperliquidOrderIntentInternal(intent HyperliquidOrderIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64, custodyV2Mainnet bool) (uint64, error) {
	if err := validateHyperliquidPolicyInternal(policy, now, mainnetCapped, maxOrderMicroUSD, custodyV2Mainnet); err != nil {
		return 0, err
	}
	if intent.Network != policy.Network {
		return 0, errors.New("Hyperliquid order network mismatch")
	}
	if !assetSliceContains(policy.AllowedAssets, intent.Asset) {
		return 0, errors.New("Hyperliquid asset not allowlisted")
	}
	if intent.AssetIndex > HyperliquidMaxAssetIndex {
		return 0, errors.New("Hyperliquid asset index out of range")
	}
	if IsHyperliquidSpotAssetIndex(intent.AssetIndex) {
		if intent.Leverage != 1 {
			return 0, errors.New("Hyperliquid spot orders require 1x leverage")
		}
		if intent.ReduceOnly {
			return 0, errors.New("Hyperliquid spot orders cannot set reduceOnly")
		}
		if intent.IsCross {
			return 0, errors.New("Hyperliquid spot orders cannot set isCross")
		}
	}
	if intent.Leverage == 0 || intent.Leverage > policy.MaxLeverage {
		return 0, errors.New("Hyperliquid leverage exceeds policy")
	}
	if intent.Trigger != nil {
		if intent.Trigger.TPSL != "tp" && intent.Trigger.TPSL != "sl" {
			return 0, errors.New("invalid Hyperliquid trigger tpsl")
		}
		if _, err := ParsePositiveDecimal(intent.Trigger.TriggerPrice); err != nil {
			return 0, errors.New("invalid Hyperliquid triggerPx")
		}
		if intent.TimeInForce != "" && intent.TimeInForce != "Gtc" && intent.TimeInForce != "Ioc" && intent.TimeInForce != "Alo" {
			return 0, errors.New("invalid Hyperliquid timeInForce")
		}
		if intent.Grouping != "" && intent.Grouping != "na" && intent.Grouping != "normalTpsl" && intent.Grouping != "positionTpsl" {
			return 0, errors.New("unsupported Hyperliquid order grouping")
		}
	} else {
		if intent.TimeInForce != "Gtc" && intent.TimeInForce != "Ioc" && intent.TimeInForce != "Alo" {
			return 0, errors.New("invalid Hyperliquid timeInForce")
		}
		if intent.Grouping != "" && intent.Grouping != "na" {
			return 0, errors.New("unsupported Hyperliquid order grouping")
		}
	}
	if !validHyperliquidCloid(intent.ClientOrderID) {
		return 0, errors.New("invalid Hyperliquid clientOrderId")
	}
	if intent.Nonce == 0 || intent.Nonce <= lastNonce {
		return 0, errors.New("Hyperliquid order nonce must be strictly increasing")
	}
	if intent.ExpiresAt <= now || intent.ExpiresAt > policy.ExpiresAt {
		return 0, errors.New("Hyperliquid order intent expired")
	}
	notional, err := ComputeNotionalMicroUSD(intent.LimitPrice, intent.Size)
	if err != nil {
		return 0, err
	}
	if notional > policy.MaxNotionalMicroUSD {
		return 0, errors.New("Hyperliquid order notional exceeds policy cap")
	}
	if intent.Network == "mainnet" && mainnetCapped && !HyperliquidActivationEnabled && maxOrderMicroUSD > 0 && notional > maxOrderMicroUSD {
		return 0, errors.New("Hyperliquid order notional exceeds mainnet-capped limit")
	}
	limitBps := uint64(policy.MaxOrderPriceBpsDeviation)
	if intent.Trigger != nil {
		slipBps, slipRem, err := PriceDeviationBps(intent.LimitPrice, intent.Trigger.TriggerPrice)
		if err != nil {
			return 0, err
		}
		if slipBps > limitBps || (slipBps == limitBps && slipRem) {
			return 0, errors.New("Hyperliquid limit price deviates beyond fat-finger collar")
		}
		trigBps, trigRem, err := PriceDeviationBps(intent.Trigger.TriggerPrice, intent.ReferenceMarkPrice)
		if err != nil {
			return 0, err
		}
		maxTrigBps := limitBps
		if intent.ReduceOnly && limitBps == 500 && maxTrigBps < 2500 {
			maxTrigBps = 2500
		}
		if trigBps > maxTrigBps || (trigBps == maxTrigBps && trigRem) {
			return 0, errors.New("Hyperliquid trigger price deviates beyond collar")
		}
		return notional, nil
	}
	bps, hasRem, err := PriceDeviationBps(intent.LimitPrice, intent.ReferenceMarkPrice)
	if err != nil {
		return 0, err
	}
	effLimitBps := limitBps
	if limitBps == 500 && IsPassiveHyperliquidLimit(intent.IsBuy, intent.TimeInForce, intent.LimitPrice, intent.ReferenceMarkPrice) {
		effLimitBps = 2500
	}
	if bps > effLimitBps || (bps == effLimitBps && hasRem) {
		return 0, errors.New("Hyperliquid limit price deviates beyond fat-finger collar")
	}
	return notional, nil
}

// ValidateHyperliquidModifyIntent validates a native order modification intent against policy bounds.
func ValidateHyperliquidModifyIntent(intent HyperliquidModifyIntent, policy HyperliquidPolicy, lastNonce uint64, now int64) (uint64, error) {
	return ValidateHyperliquidModifyIntentForProfile(intent, policy, lastNonce, now, false, 0)
}

// ValidateHyperliquidModifyIntentForProfile validates a native order modification intent with optional mainnet-capped allowance.
func ValidateHyperliquidModifyIntentForProfile(intent HyperliquidModifyIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) (uint64, error) {
	if intent.OrderID == 0 {
		return 0, errors.New("Hyperliquid modify requires non-zero orderId")
	}
	if intent.Order.BuilderFeeTenthsBps > 0 || strings.TrimSpace(intent.Order.BuilderAddress) != "" {
		return 0, errors.New("Hyperliquid modify does not accept builder fee fields")
	}
	return ValidateHyperliquidOrderIntentForProfile(intent.Order, policy, lastNonce, now, mainnetCapped, maxOrderMicroUSD)
}

// ValidateHyperliquidUpdateLeverageIntent validates leverage/margin-mode configuration against policy and nonce.
func ValidateHyperliquidUpdateLeverageIntent(intent HyperliquidUpdateLeverageIntent, policy HyperliquidPolicy, lastNonce uint64, now int64) error {
	return ValidateHyperliquidUpdateLeverageIntentForProfile(intent, policy, lastNonce, now, false, 0)
}

// ValidateHyperliquidUpdateLeverageIntentForProfile validates leverage/margin-mode configuration with optional mainnet-capped allowance.
func ValidateHyperliquidUpdateLeverageIntentForProfile(intent HyperliquidUpdateLeverageIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) error {
	if err := ValidateHyperliquidPolicyForProfile(policy, now, mainnetCapped, maxOrderMicroUSD); err != nil {
		return err
	}
	if intent.Network != policy.Network {
		return errors.New("Hyperliquid updateLeverage network mismatch")
	}
	if !assetSliceContains(policy.AllowedAssets, intent.Asset) {
		return errors.New("Hyperliquid updateLeverage asset not allowlisted")
	}
	if IsHyperliquidSpotAssetIndex(intent.AssetIndex) || intent.AssetIndex > HyperliquidMaxAssetIndex {
		return errors.New("Hyperliquid updateLeverage is only valid for perpetual markets")
	}
	if intent.Leverage == 0 || intent.Leverage > policy.MaxLeverage {
		return errors.New("Hyperliquid leverage exceeds policy")
	}
	if intent.Nonce == 0 || intent.Nonce <= lastNonce {
		return errors.New("Hyperliquid updateLeverage nonce must be strictly increasing")
	}
	if intent.ExpiresAt <= now || intent.ExpiresAt > policy.ExpiresAt {
		return errors.New("Hyperliquid updateLeverage intent expired")
	}
	return nil
}

// ValidateHyperliquidCancelIntent validates a cancel-by-oid intent against policy and nonce.
func ValidateHyperliquidCancelIntent(intent HyperliquidCancelIntent, policy HyperliquidPolicy, lastNonce uint64, now int64) error {
	return ValidateHyperliquidCancelIntentForProfile(intent, policy, lastNonce, now, false, 0)
}

// ValidateHyperliquidCancelIntentForProfile validates a cancel-by-oid intent with optional mainnet-capped allowance.
func ValidateHyperliquidCancelIntentForProfile(intent HyperliquidCancelIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) error {
	if err := ValidateHyperliquidPolicyForProfile(policy, now, mainnetCapped, maxOrderMicroUSD); err != nil {
		return err
	}
	if intent.Network != policy.Network {
		return errors.New("Hyperliquid cancel network mismatch")
	}
	if !assetSliceContains(policy.AllowedAssets, intent.Asset) {
		return errors.New("Hyperliquid cancel asset not allowlisted")
	}
	if intent.AssetIndex > HyperliquidMaxAssetIndex || intent.OrderID == 0 {
		return errors.New("Hyperliquid cancel requires valid asset index and orderId")
	}
	if intent.Nonce == 0 || intent.Nonce <= lastNonce {
		return errors.New("Hyperliquid cancel nonce must be strictly increasing")
	}
	if intent.ExpiresAt <= now || intent.ExpiresAt > policy.ExpiresAt {
		return errors.New("Hyperliquid cancel intent expired")
	}
	return nil
}

// ValidateHyperliquidBatchOrderIntentForProfile validates 1..20 atomic orders against policy bounds.
func ValidateHyperliquidBatchOrderIntentForProfile(intent HyperliquidBatchOrderIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) (uint64, error) {
	if err := ValidateHyperliquidPolicyForProfile(policy, now, mainnetCapped, maxOrderMicroUSD); err != nil {
		return 0, err
	}
	if intent.Network != policy.Network {
		return 0, errors.New("Hyperliquid batch order network mismatch")
	}
	if len(intent.Orders) == 0 || len(intent.Orders) > 20 {
		return 0, errors.New("Hyperliquid batch order requires 1..20 legs")
	}
	grouping := intent.Grouping
	if grouping == "" {
		grouping = "na"
	}
	if grouping != "na" && grouping != "normalTpsl" && grouping != "positionTpsl" {
		return 0, errors.New("unsupported Hyperliquid order grouping")
	}
	if intent.Nonce == 0 || intent.Nonce <= lastNonce {
		return 0, errors.New("Hyperliquid batch order nonce must be strictly increasing")
	}
	if intent.ExpiresAt <= now || intent.ExpiresAt > policy.ExpiresAt {
		return 0, errors.New("Hyperliquid batch order intent expired")
	}
	var totalNotional uint64
	for i, leg := range intent.Orders {
		if leg.Network == "" {
			leg.Network = intent.Network
		}
		if leg.Nonce == 0 {
			leg.Nonce = intent.Nonce
		}
		if leg.ExpiresAt == 0 {
			leg.ExpiresAt = intent.ExpiresAt
		}
		if leg.Grouping == "" {
			leg.Grouping = grouping
		}
		legNotional, err := ValidateHyperliquidOrderIntentForProfile(leg, policy, lastNonce, now, mainnetCapped, maxOrderMicroUSD)
		if err != nil {
			return 0, errors.New("batch leg " + strconv.Itoa(i) + ": " + err.Error())
		}
		if totalNotional > math.MaxUint64-legNotional {
			return 0, errors.New("batch order notional overflows uint64")
		}
		totalNotional += legNotional
	}
	if totalNotional > policy.MaxNotionalMicroUSD {
		return 0, errors.New("Hyperliquid batch order notional exceeds policy cap")
	}
	if intent.Network == "mainnet" && mainnetCapped && !HyperliquidActivationEnabled && maxOrderMicroUSD > 0 && totalNotional > maxOrderMicroUSD {
		return 0, errors.New("Hyperliquid batch order notional exceeds mainnet-capped limit")
	}
	return totalNotional, nil
}

// ValidateHyperliquidBatchModifyIntentForProfile validates 1..20 native order modifications.
func ValidateHyperliquidBatchModifyIntentForProfile(intent HyperliquidBatchModifyIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) (uint64, error) {
	if err := ValidateHyperliquidPolicyForProfile(policy, now, mainnetCapped, maxOrderMicroUSD); err != nil {
		return 0, err
	}
	if intent.Network != policy.Network {
		return 0, errors.New("Hyperliquid batch modify network mismatch")
	}
	if len(intent.Modifies) == 0 || len(intent.Modifies) > 20 {
		return 0, errors.New("Hyperliquid batch modify requires 1..20 items")
	}
	if intent.Nonce == 0 || intent.Nonce <= lastNonce {
		return 0, errors.New("Hyperliquid batch modify nonce must be strictly increasing")
	}
	if intent.ExpiresAt <= now || intent.ExpiresAt > policy.ExpiresAt {
		return 0, errors.New("Hyperliquid batch modify intent expired")
	}
	var totalNotional uint64
	for _, mod := range intent.Modifies {
		if mod.Order.Network == "" {
			mod.Order.Network = intent.Network
		}
		if mod.Order.Nonce == 0 {
			mod.Order.Nonce = intent.Nonce
		}
		if mod.Order.ExpiresAt == 0 {
			mod.Order.ExpiresAt = intent.ExpiresAt
		}
		n, err := ValidateHyperliquidModifyIntentForProfile(mod, policy, lastNonce, now, mainnetCapped, maxOrderMicroUSD)
		if err != nil {
			return 0, err
		}
		if totalNotional > math.MaxUint64-n {
			return 0, errors.New("batch modify notional overflows uint64")
		}
		totalNotional += n
	}
	if totalNotional > policy.MaxNotionalMicroUSD {
		return 0, errors.New("Hyperliquid batch modify notional exceeds policy cap")
	}
	if intent.Network == "mainnet" && mainnetCapped && !HyperliquidActivationEnabled && maxOrderMicroUSD > 0 && totalNotional > maxOrderMicroUSD {
		return 0, errors.New("Hyperliquid batch modify notional exceeds mainnet-capped limit")
	}
	return totalNotional, nil
}

// ValidateHyperliquidBatchCancelIntentForProfile validates 1..50 cancel-by-oid items.
func ValidateHyperliquidBatchCancelIntentForProfile(intent HyperliquidBatchCancelIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) error {
	if err := ValidateHyperliquidPolicyForProfile(policy, now, mainnetCapped, maxOrderMicroUSD); err != nil {
		return err
	}
	if intent.Network != policy.Network {
		return errors.New("Hyperliquid batch cancel network mismatch")
	}
	if len(intent.Cancels) == 0 || len(intent.Cancels) > 50 {
		return errors.New("Hyperliquid batch cancel requires 1..50 orders")
	}
	if intent.Nonce == 0 || intent.Nonce <= lastNonce {
		return errors.New("Hyperliquid batch cancel nonce must be strictly increasing")
	}
	if intent.ExpiresAt <= now || intent.ExpiresAt > policy.ExpiresAt {
		return errors.New("Hyperliquid batch cancel intent expired")
	}
	for _, item := range intent.Cancels {
		if !assetSliceContains(policy.AllowedAssets, item.Asset) {
			return errors.New("Hyperliquid cancel asset not allowlisted")
		}
		if item.AssetIndex > HyperliquidMaxAssetIndex || item.OrderID == 0 {
			return errors.New("Hyperliquid cancel requires valid asset index and orderId")
		}
	}
	return nil
}

// ValidateHyperliquidUpdateIsolatedMarginIntentForProfile validates isolated margin adjustments.
func ValidateHyperliquidUpdateIsolatedMarginIntentForProfile(intent HyperliquidUpdateIsolatedMarginIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) error {
	if err := ValidateHyperliquidPolicyForProfile(policy, now, mainnetCapped, maxOrderMicroUSD); err != nil {
		return err
	}
	if intent.Network != policy.Network {
		return errors.New("Hyperliquid isolated margin network mismatch")
	}
	if !assetSliceContains(policy.AllowedAssets, intent.Asset) {
		return errors.New("Hyperliquid isolated margin asset not allowlisted")
	}
	if IsHyperliquidSpotAssetIndex(intent.AssetIndex) || intent.AssetIndex > HyperliquidMaxAssetIndex {
		return errors.New("Hyperliquid updateIsolatedMargin requires perp asset index")
	}
	if intent.DeltaMicroUSD == 0 || intent.DeltaMicroUSD == math.MinInt64 {
		return errors.New("Hyperliquid isolated margin adjustment invalid")
	}
	absDelta := intent.DeltaMicroUSD
	if absDelta < 0 {
		absDelta = -absDelta
	}
	if uint64(absDelta) > policy.MaxNotionalMicroUSD || uint64(absDelta) > HyperliquidMaxHardNotionalMicroUSD {
		return errors.New("Hyperliquid isolated margin adjustment exceeds policy notional cap")
	}
	if intent.Nonce == 0 || intent.Nonce <= lastNonce {
		return errors.New("Hyperliquid isolated margin nonce must be strictly increasing")
	}
	if intent.ExpiresAt <= now || intent.ExpiresAt > policy.ExpiresAt {
		return errors.New("Hyperliquid isolated margin intent expired")
	}
	return nil
}

// ValidateHyperliquidTwapOrderIntentForProfile validates native TWAP order parameters against policy.
func ValidateHyperliquidTwapOrderIntentForProfile(intent HyperliquidTwapOrderIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) (uint64, error) {
	if err := ValidateHyperliquidPolicyForProfile(policy, now, mainnetCapped, maxOrderMicroUSD); err != nil {
		return 0, err
	}
	if intent.Network != policy.Network {
		return 0, errors.New("Hyperliquid twap order network mismatch")
	}
	if !assetSliceContains(policy.AllowedAssets, intent.Asset) {
		return 0, errors.New("Hyperliquid twap asset not allowlisted")
	}
	if intent.AssetIndex > HyperliquidMaxAssetIndex {
		return 0, errors.New("Hyperliquid twap asset index out of range")
	}
	if IsHyperliquidSpotAssetIndex(intent.AssetIndex) && intent.ReduceOnly {
		return 0, errors.New("Hyperliquid spot TWAP cannot set reduceOnly")
	}
	if intent.DurationMinutes < 5 || intent.DurationMinutes > 10080 {
		return 0, errors.New("Hyperliquid TWAP duration must be between 5 and 10080 minutes")
	}
	if intent.Nonce == 0 || intent.Nonce <= lastNonce {
		return 0, errors.New("Hyperliquid twap nonce must be strictly increasing")
	}
	if intent.ExpiresAt <= now || intent.ExpiresAt > policy.ExpiresAt {
		return 0, errors.New("Hyperliquid twap intent expired")
	}
	notional, err := ComputeNotionalMicroUSD(intent.ReferenceMarkPrice, intent.Size)
	if err != nil {
		return 0, err
	}
	if notional > policy.MaxNotionalMicroUSD {
		return 0, errors.New("Hyperliquid twap notional exceeds policy cap")
	}
	if intent.Network == "mainnet" && mainnetCapped && !HyperliquidActivationEnabled && maxOrderMicroUSD > 0 && notional > maxOrderMicroUSD {
		return 0, errors.New("Hyperliquid twap notional exceeds mainnet-capped limit")
	}
	return notional, nil
}

// ValidateHyperliquidTwapCancelIntentForProfile validates native TWAP cancellation bounds.
func ValidateHyperliquidTwapCancelIntentForProfile(intent HyperliquidTwapCancelIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) error {
	if err := ValidateHyperliquidPolicyForProfile(policy, now, mainnetCapped, maxOrderMicroUSD); err != nil {
		return err
	}
	if intent.Network != policy.Network {
		return errors.New("Hyperliquid twap cancel network mismatch")
	}
	if !assetSliceContains(policy.AllowedAssets, intent.Asset) {
		return errors.New("Hyperliquid twap cancel asset not allowlisted")
	}
	if intent.AssetIndex > HyperliquidMaxAssetIndex || intent.TwapID == 0 {
		return errors.New("Hyperliquid twap cancel requires valid asset index and twapId")
	}
	if intent.Nonce == 0 || intent.Nonce <= lastNonce {
		return errors.New("Hyperliquid twap cancel nonce must be strictly increasing")
	}
	if intent.ExpiresAt <= now || intent.ExpiresAt > policy.ExpiresAt {
		return errors.New("Hyperliquid twap cancel intent expired")
	}
	return nil
}

// ValidateHyperliquidScheduleCancelIntentForProfile validates dead-man's switch scheduleCancel bounds.
func ValidateHyperliquidScheduleCancelIntentForProfile(intent HyperliquidScheduleCancelIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) error {
	if err := ValidateHyperliquidPolicyForProfile(policy, now, mainnetCapped, maxOrderMicroUSD); err != nil {
		return err
	}
	if intent.Network != policy.Network {
		return errors.New("Hyperliquid scheduleCancel network mismatch")
	}
	if intent.TimeMs > 0 {
		nowMs := uint64(now) * 1000
		if intent.TimeMs <= nowMs+5000 {
			return errors.New("Hyperliquid scheduleCancel time must be at least 5 seconds in the future")
		}
	}
	if intent.Nonce == 0 || intent.Nonce <= lastNonce {
		return errors.New("Hyperliquid scheduleCancel nonce must be strictly increasing")
	}
	if intent.ExpiresAt <= now || intent.ExpiresAt > policy.ExpiresAt {
		return errors.New("Hyperliquid scheduleCancel intent expired")
	}
	return nil
}
