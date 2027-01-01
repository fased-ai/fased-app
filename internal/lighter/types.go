package lighter

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// MarketMeta holds Lighter L2 per-market metadata from GET /api/v1/orderBookDetails
// (covering both perpetuals and spot markets on Mainnet 304 and Testnet 300).
type MarketMeta struct {
	MarketID                     int64   `json:"marketId"`
	Symbol                       string  `json:"symbol"`
	MarketType                   string  `json:"marketType"` // "perp" | "spot"
	Status                       string  `json:"status"`
	SizeDecimals                 int     `json:"sizeDecimals"`
	PriceDecimals                int     `json:"priceDecimals"`
	QuoteDecimals                int     `json:"quoteDecimals"`
	MinBaseAmount                float64 `json:"minBaseAmount"`
	MinQuoteAmount               float64 `json:"minQuoteAmount"`
	DefaultInitialMarginFraction uint16  `json:"defaultInitialMarginFraction"`
	MinInitialMarginFraction     uint16  `json:"minInitialMarginFraction"`
	MaintenanceMarginFraction    uint16  `json:"maintenanceMarginFraction"`
	MaxLeverage                  uint32  `json:"maxLeverage"`
	MarkPrice                    float64 `json:"markPrice"`
	IndexPrice                   float64 `json:"indexPrice"`
	LastTradePrice               float64 `json:"lastTradePrice"`
	TakerFee                     string  `json:"takerFee,omitempty"`
	MakerFee                     string  `json:"makerFee,omitempty"`
	OpenInterestUSD              float64 `json:"openInterestUsd,omitempty"`
	DailyQuoteVolume             float64 `json:"dailyQuoteVolume,omitempty"`
	DailyPriceChangePct          float64 `json:"dailyPriceChangePct,omitempty"`
}

// IsSpot reports whether the market is a Lighter spot pair.
func (m MarketMeta) IsSpot() bool {
	return strings.EqualFold(strings.TrimSpace(m.MarketType), "spot") || strings.Contains(m.Symbol, "/")
}

// MarketSnapshot caches all Lighter markets indexed by normalized symbol and market_id.
type MarketSnapshot struct {
	Network  string
	Markets  []MarketMeta
	bySymbol map[string]MarketMeta
	byID     map[int64]MarketMeta
}

// NewMarketSnapshot builds an indexed MarketSnapshot from a list of markets.
func NewMarketSnapshot(network string, markets []MarketMeta) *MarketSnapshot {
	snap := &MarketSnapshot{
		Network:  network,
		Markets:  append([]MarketMeta(nil), markets...),
		bySymbol: make(map[string]MarketMeta, len(markets)),
		byID:     make(map[int64]MarketMeta, len(markets)),
	}
	for _, m := range snap.Markets {
		if m.Symbol != "" {
			snap.bySymbol[strings.ToUpper(strings.TrimSpace(m.Symbol))] = m
		}
		snap.byID[m.MarketID] = m
	}
	return snap
}

// FindBySymbol resolves a Lighter market by canonical symbol or common alias (e.g. BTC-USDC, BTCUSDT, XAUUSD).
func (s MarketSnapshot) FindBySymbol(sym string) (MarketMeta, bool) {
	if len(s.bySymbol) == 0 {
		return MarketMeta{}, false
	}
	for _, cand := range symbolLookupCandidates(sym) {
		if m, ok := s.bySymbol[cand]; ok {
			return m, true
		}
	}
	return MarketMeta{}, false
}

// FindByID resolves a Lighter market by numeric market_id.
func (s MarketSnapshot) FindByID(id int64) (MarketMeta, bool) {
	if len(s.byID) == 0 {
		return MarketMeta{}, false
	}
	m, ok := s.byID[id]
	return m, ok
}

// AccountPosition represents a single perpetual position from GET /api/v1/account or account_all WS.
type AccountPosition struct {
	MarketID               int64   `json:"marketId"`
	Symbol                 string  `json:"symbol"`
	Sign                   int     `json:"sign"` // 1 = long, -1 = short
	Position               float64 `json:"position"`
	AvgEntryPrice          float64 `json:"avgEntryPrice"`
	PositionValue          float64 `json:"positionValue"`
	UnrealizedPnL          float64 `json:"unrealizedPnl"`
	RealizedPnL            float64 `json:"realizedPnl"`
	LiquidationPrice       float64 `json:"liquidationPrice"`
	InitialMarginFraction  float64 `json:"initialMarginFraction"`
	MarginMode             int     `json:"marginMode"` // 0 = cross, 1 = isolated
	AllocatedMargin        float64 `json:"allocatedMargin"`
	TotalFundingPaidOut    float64 `json:"totalFundingPaidOut"`
	OpenOrderCount         int     `json:"openOrderCount"`
	PendingOrderCount      int     `json:"pendingOrderCount"`
	PositionTiedOrderCount int     `json:"positionTiedOrderCount"`
}

// Leverage derives effective leverage from InitialMarginFraction (which Lighter returns as a percentage string e.g. "20.00" = 5x or bps).
func (p AccountPosition) Leverage() int {
	imf := p.InitialMarginFraction
	if imf <= 0 {
		return 1
	}
	var lev float64
	if imf > 100 {
		// Basis-point / 10000 representation (e.g. 500 -> 20x)
		lev = 10000.0 / imf
	} else {
		// Percentage representation (e.g. 20.00 -> 5x, 5.00 -> 20x)
		lev = 100.0 / imf
	}
	r := int(math.Round(lev))
	if r < 1 {
		return 1
	}
	if r > 50 {
		return 50
	}
	return r
}

// AccountAsset represents a spot or margin collateral balance entry on a Lighter account.
type AccountAsset struct {
	Symbol        string  `json:"symbol"`
	AssetID       int     `json:"assetId"`
	Balance       float64 `json:"balance"`
	LockedBalance float64 `json:"lockedBalance"`
	MarginMode    string  `json:"marginMode,omitempty"`
	MarginBalance float64 `json:"marginBalance"`
}

// AccountState summarizes GET /api/v1/account?by=index&value=...
type AccountState struct {
	Index                  int64             `json:"index"`
	L1Address              string            `json:"l1Address"`
	Collateral             float64           `json:"collateral"`
	AvailableBalance       float64           `json:"availableBalance"`
	TotalAssetValue        float64           `json:"totalAssetValue"`
	CrossAssetValue        float64           `json:"crossAssetValue"`
	CrossInitialMarginReq  float64           `json:"crossInitialMarginReq"`
	CrossMaintenanceMargin float64           `json:"crossMaintenanceMargin"`
	TotalOrderCount        int               `json:"totalOrderCount"`
	PendingOrderCount      int               `json:"pendingOrderCount"`
	CancelAllTime          int64             `json:"cancelAllTime,omitempty"`
	Positions              []AccountPosition `json:"positions"`
	Assets                 []AccountAsset    `json:"assets"`
}

// ActiveOrder represents a resting or trigger order from GET /api/v1/accountActiveOrders or account_all_orders WS.
type ActiveOrder struct {
	OrderIndex          int64   `json:"orderIndex"`
	ClientOrderIndex    int64   `json:"clientOrderIndex"`
	OrderID             string  `json:"orderId"`
	MarketID            int64   `json:"marketId"`
	Symbol              string  `json:"symbol"`
	IsAsk               bool    `json:"isAsk"`
	OrderType           string  `json:"orderType"`   // limit | market | stop-loss | stop-loss-limit | take-profit | take-profit-limit | twap
	TimeInForce         string  `json:"timeInForce"` // immediate-or-cancel | good-till-time | post-only
	ReduceOnly          bool    `json:"reduceOnly"`
	Price               float64 `json:"price"`
	TriggerPrice        float64 `json:"triggerPrice"`
	InitialBaseAmount   float64 `json:"initialBaseAmount"`
	RemainingBaseAmount float64 `json:"remainingBaseAmount"`
	FilledBaseAmount    float64 `json:"filledBaseAmount"`
	Status              string  `json:"status"`
	CreatedAtMs         int64   `json:"createdAtMs"`
	UpdatedAtMs         int64   `json:"updatedAtMs,omitempty"`
	OrderExpiryMs       int64   `json:"orderExpiryMs"`
}

// AccountTrade represents a fill from GET /api/v1/trades or account_all_trades WS.
type AccountTrade struct {
	BidAccountPnL, AskAccountPnL string `json:"-"`
	// Preserve provider decimals for ledger postings. The public display fields remain numeric.
	SizeText, PriceText, USDText, MakerFeeText, TakerFeeText string  `json:"-"`
	TradeID                                                  int64   `json:"tradeId"`
	TxHash                                                   string  `json:"txHash"`
	MarketID                                                 int64   `json:"marketId"`
	Symbol                                                   string  `json:"symbol"`
	Size                                                     float64 `json:"size"`
	Price                                                    float64 `json:"price"`
	USDAmount                                                float64 `json:"usdAmount"`
	AskAccountID                                             int64   `json:"askAccountId"`
	BidAccountID                                             int64   `json:"bidAccountId"`
	AskOrderID                                               int64   `json:"askOrderId"`
	BidOrderID                                               int64   `json:"bidOrderId"`
	IsMakerAsk                                               bool    `json:"isMakerAsk"`
	MakerFee                                                 float64 `json:"makerFee"`
	TakerFee                                                 float64 `json:"takerFee"`
	TimestampMs                                              int64   `json:"timestampMs"`
	Type                                                     string  `json:"type,omitempty"` // trade | liquidation | deleverage
}

// PositionFunding represents a funding payment from GET /api/v1/positionFunding.
type PositionFunding struct {
	FundingID    int64   `json:"fundingId"`
	MarketID     int64   `json:"marketId"`
	Symbol       string  `json:"symbol"`
	TimestampSec int64   `json:"timestampSec"`
	ChangeUSD    float64 `json:"changeUsd"`
	Rate         string  `json:"rate"`
	PositionSize string  `json:"positionSize"`
	PositionSide string  `json:"positionSide"` // long | short
}

// PnLPoint represents a timestamped equity/PnL point from GET /api/v1/pnl.
type PnLPoint struct {
	TimestampSec int64   `json:"timestampSec"`
	TradePnL     float64 `json:"tradePnl"`
	Inflow       float64 `json:"inflow"`
	Outflow      float64 `json:"outflow"`
	PoolPnL      float64 `json:"poolPnl"`
	TotalEquity  float64 `json:"totalEquity"`
}

// SendTxResult holds Lighter POST /api/v1/sendTx response fields.
type SendTxResult struct {
	Code                 int32  `json:"code"`
	Message              string `json:"message,omitempty"`
	TxHash               string `json:"txHash"`
	PredictedExecutionMs int64  `json:"predictedExecutionTimeMs,omitempty"`
}

// SendTxBatchResult holds Lighter POST /api/v1/sendTxBatch response fields.
type SendTxBatchResult struct {
	Code                 int32    `json:"code"`
	Message              string   `json:"message,omitempty"`
	TxHashes             []string `json:"txHashes"`
	PredictedExecutionMs int64    `json:"predictedExecutionTimeMs,omitempty"`
}

// UserWSEvent is a normalized private account event emitted from Lighter WS streams.
type UserWSEvent struct {
	Data         string            `json:"data,omitempty"`
	Gap          bool              `json:"-"`
	Channel      string            `json:"channel"`
	Kind         string            `json:"kind"` // account | positions | orders | trades | funding
	Network      string            `json:"network,omitempty"`
	AccountIndex int64             `json:"accountIndex,omitempty"`
	Timestamp    int64             `json:"timestamp,omitempty"`
	IsSnapshot   bool              `json:"isSnapshot,omitempty"`
	Positions    []AccountPosition `json:"positions,omitempty"`
	Orders       []ActiveOrder     `json:"orders,omitempty"`
	Trades       []AccountTrade    `json:"trades,omitempty"`
	Collateral   *float64          `json:"collateral,omitempty"`
	Available    *float64          `json:"available,omitempty"`
	Raw          []byte            `json:"-"`
}

// StreamMetadata identifies the event without exposing provider fields to the transport.
func (e UserWSEvent) StreamMetadata() (string, int64, bool) { return e.Channel, e.Timestamp, e.Gap }

// --- Scaling & Symbol Normalization Helpers ---

// ScaleBaseAmount converts a human base quantity to Lighter's scaled integer BaseAmount.
func ScaleBaseAmount(qty float64, sizeDecimals int) (int64, error) {
	if math.IsNaN(qty) || math.IsInf(qty, 0) || qty <= 0 {
		return 0, errors.New("lighter quantity must be positive")
	}
	if sizeDecimals < 0 || sizeDecimals > 12 {
		return 0, fmt.Errorf("invalid lighter sizeDecimals %d", sizeDecimals)
	}
	factor := math.Pow10(sizeDecimals)
	scaled := math.Round(qty * factor)
	if scaled < 1 {
		return 0, fmt.Errorf("lighter quantity %.8f rounds below minimum precision (10^-%d)", qty, sizeDecimals)
	}
	if scaled > float64(venuecrypto.LighterMaxOrderBaseAmount) {
		return 0, errors.New("lighter scaled baseAmount exceeds protocol maximum")
	}
	return int64(scaled), nil
}

// ScalePrice converts a human price to Lighter's scaled uint32 Price.
func ScalePrice(px float64, priceDecimals int) (uint32, error) {
	if math.IsNaN(px) || math.IsInf(px, 0) || px <= 0 {
		return 0, errors.New("lighter price must be positive")
	}
	if priceDecimals < 0 || priceDecimals > 10 {
		return 0, fmt.Errorf("invalid lighter priceDecimals %d", priceDecimals)
	}
	factor := math.Pow10(priceDecimals)
	scaled := math.Round(px * factor)
	if scaled < 1 {
		return 0, fmt.Errorf("lighter price %.8f rounds below minimum tick (10^-%d)", px, priceDecimals)
	}
	if scaled > float64(math.MaxUint32) {
		return 0, fmt.Errorf("lighter scaled price exceeds uint32 maximum")
	}
	return uint32(scaled), nil
}

// UnscaleBaseAmount converts Lighter's scaled integer base amount back to human float64.
func UnscaleBaseAmount(raw int64, sizeDecimals int) float64 {
	if sizeDecimals <= 0 {
		return float64(raw)
	}
	return float64(raw) / math.Pow10(sizeDecimals)
}

// UnscalePrice converts Lighter's scaled uint32 price back to human float64.
func UnscalePrice(raw uint32, priceDecimals int) float64 {
	if priceDecimals <= 0 {
		return float64(raw)
	}
	return float64(raw) / math.Pow10(priceDecimals)
}

// FormatDecimalPrice formats a price rounded to exact Lighter priceDecimals.
func FormatDecimalPrice(px float64, priceDecimals int) string {
	if priceDecimals < 0 {
		priceDecimals = 2
	}
	return strconv.FormatFloat(px, 'f', priceDecimals, 64)
}

// FormatDecimalSize formats a quantity rounded to exact Lighter sizeDecimals.
func FormatDecimalSize(qty float64, sizeDecimals int) string {
	if sizeDecimals < 0 {
		sizeDecimals = 4
	}
	return strconv.FormatFloat(qty, 'f', sizeDecimals, 64)
}

// NormalizeLighterSymbol normalizes a user/chart symbol (e.g. BTC-USDC, BTCUSDT, XAUUSD) into Lighter's lookup key.
func NormalizeLighterSymbol(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "LIGHTER:")
	s = strings.TrimPrefix(s, "XYZ:")
	if strings.Contains(s, "/") {
		// Preserve spot pairs like ETH/USDC or LIT/USDC, normalizing -USD -> /USDC only if explicit.
		parts := strings.SplitN(s, "/", 2)
		if len(parts) == 2 {
			b, q := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			if b == "EUR" && q == "USD" {
				return "EURUSD"
			}
			if b == "GBP" && q == "USD" {
				return "GBPUSD"
			}
			if b == "USD" && q == "JPY" {
				return "USDJPY"
			}
			if b == "XAU" && q == "USD" {
				return "XAU"
			}
			if b == "XAG" && q == "USD" {
				return "XAG"
			}
			return b + "/" + q
		}
	}
	return s
}

func symbolLookupCandidates(raw string) []string {
	norm := NormalizeLighterSymbol(raw)
	if norm == "" {
		return nil
	}
	out := make([]string, 0, 8)
	add := func(v string) {
		v = strings.ToUpper(strings.TrimSpace(v))
		if v == "" {
			return
		}
		for _, e := range out {
			if e == v {
				return
			}
		}
		out = append(out, v)
	}
	add(norm)

	// Common FX / Commodities / Indices aliases shared with Fased Watchlist & marketdata.
	switch norm {
	case "XAUUSD", "XAU-USD", "XAU-USDC", "GOLD", "GOLD-USD", "GOLD-USDC":
		add("XAU")
		add("XAUUSD")
	case "XAGUSD", "XAG-USD", "XAG-USDC", "SILVER", "SILVER-USD", "SILVER-USDC":
		add("XAG")
		add("XAGUSD")
	case "EURUSD", "EUR-USD", "EUR-USDC":
		add("EURUSD")
		add("EUR")
	case "GBPUSD", "GBP-USD", "GBP-USDC":
		add("GBPUSD")
		add("GBP")
	case "USDJPY", "USD-JPY":
		add("USDJPY")
		add("JPY")
	case "USOIL", "WTI", "CRUDE", "CL":
		add("USOIL")
		add("WTI")
	case "SPX", "SPX500", "SP500", "S&P500", "SPX-USD", "SPX-USDC":
		add("SPX")
		add("SPX500")
	case "NDQ", "NDX", "NAS100", "NDX100", "NDQ-USD":
		add("NDQ")
		add("NDX")
		add("NAS100")
	}

	// Strip standard perpetual suffixes (-USDC, -USD, -PERP, USDT, USDC, USD).
	trimmed := norm
	for _, suf := range []string{"-PERP", "-USDC", "-USDT", "-USD", "_PERP", "_USDC", "_USDT"} {
		if strings.HasSuffix(trimmed, suf) {
			trimmed = strings.TrimSuffix(trimmed, suf)
			add(trimmed)
			break
		}
	}
	if !strings.Contains(trimmed, "/") && len(trimmed) > 4 {
		for _, suf := range []string{"USDT", "USDC"} {
			if strings.HasSuffix(trimmed, suf) && len(trimmed) > len(suf)+1 {
				add(strings.TrimSuffix(trimmed, suf))
			}
		}
	}
	if strings.HasSuffix(trimmed, "USD") && len(trimmed) > 4 && trimmed != "EURUSD" && trimmed != "GBPUSD" && trimmed != "AUDUSD" && trimmed != "NZDUSD" {
		add(strings.TrimSuffix(trimmed, "USD"))
	}
	return out
}

func parseFlexibleFloat(raw any) float64 {
	f, _ := flexibleNumber(raw)
	return f
}

// Optional account fields must distinguish an explicit zero from no update.
func optionalBalance(raw any) *float64 {
	f, ok := flexibleNumber(raw)
	if !ok {
		return nil
	}
	return &f
}

func flexibleNumber(raw any) (float64, bool) {
	var f float64
	switch v := raw.(type) {
	case float64:
		f = v
	case int64:
		f = float64(v)
	case int:
		f = float64(v)
	case string:
		var err error
		f, err = strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// AccountLimits mirrors Lighter GET /api/v1/accountLimits.
type AccountLimits struct {
	UserTier            string `json:"userTier"`     // standard | plus | advanced
	UserTierName        string `json:"userTierName"` // e.g. standard | plus | advanced | advanced_3
	CurrentMakerFeeTick int32  `json:"currentMakerFeeTick"`
	CurrentTakerFeeTick int32  `json:"currentTakerFeeTick"`
	UserTierLastUpdate  int64  `json:"userTierLastUpdate,omitempty"`
}

// NormalizeLighterUserTier normalizes Lighter's user_tier / user_tier_name values into
// one of "standard", "plus", or "advanced" (mapping legacy "premium" / "premium_*" -> "advanced").
func NormalizeLighterUserTier(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case s == "standard":
		return "standard"
	case s == "plus" || strings.HasPrefix(s, "plus_"):
		return "plus"
	case s == "advanced" || strings.HasPrefix(s, "advanced_") || s == "premium" || strings.HasPrefix(s, "premium_"):
		return "advanced"
	default:
		return ""
	}
}

// IsLighterIntegratorTierEligible reports whether the given Lighter account tier allows
// non-zero partner attribution / integrator fees (Plus or Advanced/Premium).
func IsLighterIntegratorTierEligible(raw string) bool {
	tier := NormalizeLighterUserTier(raw)
	return tier == "plus" || tier == "advanced"
}
