package hyperliquid

import "strings"

import (
	"errors"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	// MainnetAPIOrigin is the pinned official Hyperliquid mainnet API origin.
	MainnetAPIOrigin = "https://api.hyperliquid.xyz"

	// TestnetAPIOrigin is the pinned official Hyperliquid testnet API origin.
	TestnetAPIOrigin = "https://api.hyperliquid-testnet.xyz"
)

// ErrExecutionDisabled is returned whenever live exchange submission is attempted
// outside an explicitly constructed controlled fixture transport.
var ErrExecutionDisabled = errors.New("hyperliquid live execution is disabled")

// MarketMeta describes a single Hyperliquid perpetual or spot market joined with its asset context.
type MarketMeta struct {
	AssetIndex   uint32 `json:"assetIndex"`
	Symbol       string `json:"symbol"`
	CoinID       string `json:"coinId,omitempty"`
	Dex          string `json:"dex,omitempty"`
	Category     string `json:"category,omitempty"`
	IsHip3       bool   `json:"isHip3,omitempty"`
	IsSpot       bool   `json:"isSpot,omitempty"`
	SzDecimals   int    `json:"szDecimals"`
	MaxLeverage  uint32 `json:"maxLeverage"`
	OnlyIsolated bool   `json:"onlyIsolated,omitempty"`
	MarkPrice    string `json:"markPrice"`
	OraclePrice  string `json:"oraclePrice"`
	MidPrice     string `json:"midPrice,omitempty"`
	PrevDayPrice string `json:"prevDayPrice,omitempty"`
	DayNotional  string `json:"dayNotionalVolume,omitempty"`
	FundingRate  string `json:"fundingRate"`
	OpenInterest string `json:"openInterest"`
}

// MarketSnapshot holds bounded perpetual market metadata retrieved via POST /info.
type MarketSnapshot struct {
	Network   string       `json:"network"`
	FetchedAt int64        `json:"fetchedAt,omitempty"`
	Markets   []MarketMeta `json:"markets"`

	// Optional O(1) lookup maps populated by BuildIndex (ignored by JSON).
	byExact map[string]int
	byLower map[string]int
	byAsset map[uint32]int
}

// BuildIndex populates O(1) symbol and assetIndex maps for fast repeated lookups.
func (s *MarketSnapshot) BuildIndex() {
	if s == nil {
		return
	}
	n := len(s.Markets)
	s.byExact = make(map[string]int, n*2)
	s.byLower = make(map[string]int, n*2)
	s.byAsset = make(map[uint32]int, n)
	for i, m := range s.Markets {
		if _, ok := s.byAsset[m.AssetIndex]; !ok {
			s.byAsset[m.AssetIndex] = i
		}
		if m.Symbol != "" {
			if _, ok := s.byExact[m.Symbol]; !ok {
				s.byExact[m.Symbol] = i
			}
			low := strings.ToLower(m.Symbol)
			if _, ok := s.byLower[low]; !ok {
				s.byLower[low] = i
			}
		}
		if m.CoinID != "" {
			if _, ok := s.byExact[m.CoinID]; !ok {
				s.byExact[m.CoinID] = i
			}
			low := strings.ToLower(m.CoinID)
			if _, ok := s.byLower[low]; !ok {
				s.byLower[low] = i
			}
		}
	}
}

func stripHyperliquidMarketSuffix(clean string) string {
	for _, suf := range []string{"-PERP", "-perp", "-USDC", "-usdc", "-USD", "-usd"} {
		if strings.HasSuffix(clean, suf) && len(clean) > len(suf) {
			return clean[:len(clean)-len(suf)]
		}
	}
	return clean
}

// LookupMarket finds a market by Symbol or CoinID in O(1) when indexed, falling back to linear scan otherwise.
func (s MarketSnapshot) LookupMarket(symbol string) (MarketMeta, bool) {
	clean := strings.TrimSpace(symbol)
	if clean == "" {
		return MarketMeta{}, false
	}
	stripped := stripHyperliquidMarketSuffix(clean)
	if len(s.byExact) > 0 {
		if idx, ok := s.byExact[clean]; ok && idx < len(s.Markets) {
			return s.Markets[idx], true
		}
		if stripped != clean {
			if idx, ok := s.byExact[stripped]; ok && idx < len(s.Markets) {
				return s.Markets[idx], true
			}
		}
		low := strings.ToLower(clean)
		if idx, ok := s.byLower[low]; ok && idx < len(s.Markets) {
			return s.Markets[idx], true
		}
		if stripped != clean {
			lowStripped := strings.ToLower(stripped)
			if idx, ok := s.byLower[lowStripped]; ok && idx < len(s.Markets) {
				return s.Markets[idx], true
			}
		}
		return MarketMeta{}, false
	}
	for _, m := range s.Markets {
		if m.Symbol == clean || (m.CoinID != "" && m.CoinID == clean) || (stripped != clean && (m.Symbol == stripped || (m.CoinID != "" && m.CoinID == stripped))) {
			return m, true
		}
	}
	for _, m := range s.Markets {
		if strings.EqualFold(m.Symbol, clean) || (m.CoinID != "" && strings.EqualFold(m.CoinID, clean)) ||
			(stripped != clean && (strings.EqualFold(m.Symbol, stripped) || (m.CoinID != "" && strings.EqualFold(m.CoinID, stripped)))) {
			return m, true
		}
	}
	return MarketMeta{}, false
}

// LookupByAssetIndex finds a market by its Hyperliquid AssetIndex in O(1) when indexed.
func (s MarketSnapshot) LookupByAssetIndex(assetIndex uint32) (MarketMeta, bool) {
	if len(s.byAsset) > 0 {
		if idx, ok := s.byAsset[assetIndex]; ok && idx < len(s.Markets) {
			return s.Markets[idx], true
		}
		return MarketMeta{}, false
	}
	for _, m := range s.Markets {
		if m.AssetIndex == assetIndex {
			return m, true
		}
	}
	return MarketMeta{}, false
}

// Position describes an open perpetual position returned by clearinghouseState.
type Position struct {
	Symbol                string `json:"symbol"`
	Size                  string `json:"size"`
	EntryPrice            string `json:"entryPrice"`
	PositionValue         string `json:"positionValue"`
	UnrealizedPnL         string `json:"unrealizedPnl"`
	LiquidationPrice      string `json:"liquidationPrice,omitempty"`
	Leverage              uint32 `json:"leverage"`
	MaxLeverage           uint32 `json:"maxLeverage,omitempty"`
	MarginMode            string `json:"marginMode"`
	MarginUsed            string `json:"marginUsed,omitempty"`
	ReturnOnEquity        string `json:"returnOnEquity,omitempty"`
	CumFundingAllTime     string `json:"cumFundingAllTime,omitempty"`
	CumFundingSinceOpen   string `json:"cumFundingSinceOpen,omitempty"`
	CumFundingSinceChange string `json:"cumFundingSinceChange,omitempty"`
}

// OpenOrder describes an open resting or trigger order returned by frontendOpenOrders / openOrders.
type OpenOrder struct {
	Symbol           string `json:"symbol"`
	Side             string `json:"side"`
	LimitPrice       string `json:"limitPrice"`
	Size             string `json:"size"`
	OrigSize         string `json:"origSize,omitempty"`
	OrderID          uint64 `json:"orderId"`
	Timestamp        int64  `json:"timestamp"`
	ClientOrderID    string `json:"clientOrderId,omitempty"`
	OrderType        string `json:"orderType,omitempty"`
	TimeInForce      string `json:"timeInForce,omitempty"`
	ReduceOnly       bool   `json:"reduceOnly,omitempty"`
	IsTrigger        bool   `json:"isTrigger,omitempty"`
	TriggerPrice     string `json:"triggerPrice,omitempty"`
	TriggerCondition string `json:"triggerCondition,omitempty"`
	IsPositionTPSL   bool   `json:"isPositionTpsl,omitempty"`
	Dex              string `json:"dex,omitempty"`
}

// SpotBalance describes a single token balance returned by spotClearinghouseState.
type SpotBalance struct {
	Coin     string `json:"coin"`
	Token    int    `json:"token"`
	Total    string `json:"total"`
	Hold     string `json:"hold"`
	EntryNtl string `json:"entryNtl,omitempty"`
}

// SubAccountSummary describes a Hyperliquid subaccount returned by POST /info {"type":"subAccounts"}.
type SubAccountSummary struct {
	Name             string        `json:"name"`
	SubAccountUser   string        `json:"subAccountUser"`
	Master           string        `json:"master"`
	AccountValue     string        `json:"accountValue,omitempty"`
	TotalMargin      string        `json:"totalMarginUsed,omitempty"`
	Withdrawable     string        `json:"withdrawable,omitempty"`
	OpenPositionsCnt int           `json:"openPositionsCount,omitempty"`
	SpotBalances     []SpotBalance `json:"spotBalances,omitempty"`
}

// TwapSliceFill describes a native Hyperliquid TWAP execution slice returned by userTwapSliceFills.
type TwapSliceFill struct {
	TwapID uint64   `json:"twapId"`
	Fill   UserFill `json:"fill"`
}

// TwapState describes an active running native Hyperliquid TWAP order from twapStates / webData2.
type TwapState struct {
	TwapID       uint64 `json:"twapId"`
	Coin         string `json:"coin"`
	User         string `json:"user,omitempty"`
	Side         string `json:"side"`
	Size         string `json:"size"`
	ExecutedSize string `json:"executedSize"`
	ExecutedNtl  string `json:"executedNtl,omitempty"`
	Minutes      int    `json:"minutes"`
	ReduceOnly   bool   `json:"reduceOnly,omitempty"`
	Randomize    bool   `json:"randomize,omitempty"`
	Timestamp    int64  `json:"timestamp"`
}

// AccountState summarizes Hyperliquid clearinghouse margin state, open orders, and spot balances.
type AccountState struct {
	Address                    string        `json:"address"`
	AccountValue               string        `json:"accountValue"`
	TotalMargin                string        `json:"totalMarginUsed"`
	Withdrawable               string        `json:"withdrawable"`
	TotalNtlPos                string        `json:"totalNtlPos,omitempty"`
	TotalRawUsd                string        `json:"totalRawUsd,omitempty"`
	CrossMaintenanceMarginUsed string        `json:"crossMaintenanceMarginUsed,omitempty"`
	CrossAccountValue          string        `json:"crossAccountValue,omitempty"`
	CrossTotalMarginUsed       string        `json:"crossTotalMarginUsed,omitempty"`
	CrossTotalNtlPos           string        `json:"crossTotalNtlPos,omitempty"`
	CrossTotalRawUsd           string        `json:"crossTotalRawUsd,omitempty"`
	Positions                  []Position    `json:"positions"`
	OpenOrders                 []OpenOrder   `json:"openOrders"`
	SpotBalances               []SpotBalance `json:"spotBalances,omitempty"`
	TwapStates                 []TwapState   `json:"twapStates,omitempty"`
}

// UserFill describes a historical execution fill returned by POST /info (type=userFills).
type UserFill struct {
	Coin      string `json:"coin"`
	Px        string `json:"px"`
	Sz        string `json:"sz"`
	Side      string `json:"side"`
	Time      int64  `json:"time"`
	Dir       string `json:"dir"`
	ClosedPnl string `json:"closedPnl"`
	Fee       string `json:"fee"`
	FeeToken  string `json:"feeToken,omitempty"`
	Hash      string `json:"hash,omitempty"`
	Oid       uint64 `json:"oid,omitempty"`
	Tid       int64  `json:"tid,omitempty"`
	Crossed   bool   `json:"crossed,omitempty"`
}

// HistoricalOrder describes an executed, cancelled, or rejected order returned by
// POST /info (type=historicalOrders).
type HistoricalOrder struct {
	OrderID          uint64 `json:"oid"`
	ClientOrderID    string `json:"cloid,omitempty"`
	Coin             string `json:"coin"`
	Side             string `json:"side"` // B | A
	LimitPx          string `json:"limitPx"`
	Sz               string `json:"sz"`
	OrigSz           string `json:"origSz"`
	Timestamp        int64  `json:"timestamp"`
	StatusTimestamp  int64  `json:"statusTimestamp"`
	Status           string `json:"status"`
	OrderType        string `json:"orderType,omitempty"`
	TimeInForce      string `json:"tif,omitempty"`
	ReduceOnly       bool   `json:"reduceOnly,omitempty"`
	IsTrigger        bool   `json:"isTrigger,omitempty"`
	TriggerPx        string `json:"triggerPx,omitempty"`
	TriggerCondition string `json:"triggerCondition,omitempty"`
	IsPositionTpsl   bool   `json:"isPositionTpsl,omitempty"`
}

// UserFunding describes a periodic funding payment returned by POST /info (type=userFunding).
type UserFunding struct {
	Time        int64  `json:"time"`
	Hash        string `json:"hash,omitempty"`
	Coin        string `json:"coin"`
	Usdc        string `json:"usdc"`
	Szi         string `json:"szi"`
	FundingRate string `json:"fundingRate"`
}

// PortfolioPoint represents a single timestamped account equity or PnL sample.
type PortfolioPoint struct {
	Timestamp int64   `json:"ts"`
	Value     float64 `json:"value"`
}

// PortfolioPeriod holds equity history, cumulative PnL history, and period volume.
type PortfolioPeriod struct {
	Period              string           `json:"period"`
	AccountValueHistory []PortfolioPoint `json:"accountValueHistory"`
	PnlHistory          []PortfolioPoint `json:"pnlHistory"`
	Volume              string           `json:"vlm"`
}

// OrderDraft contains operator input from UI/CLI prior to policy validation and EIP-712 digesting.
type OrderDraft struct {
	Asset               string                               `json:"asset"`
	IsBuy               bool                                 `json:"isBuy"`
	IsCross             *bool                                `json:"isCross,omitempty"`
	LimitPrice          string                               `json:"limitPrice"`
	Size                string                               `json:"size"`
	Leverage            uint32                               `json:"leverage"`
	ReduceOnly          bool                                 `json:"reduceOnly"`
	TimeInForce         string                               `json:"timeInForce"`
	Grouping            string                               `json:"grouping,omitempty"`
	Trigger             *venuecrypto.HyperliquidOrderTrigger `json:"trigger,omitempty"`
	ClientOrderID       string                               `json:"clientOrderId,omitempty"`
	BuilderAddress      string                               `json:"builderAddress,omitempty"`
	BuilderFeeTenthsBps uint32                               `json:"builderFeeTenthsBps,omitempty"`
	SkipBuilderFee      bool                                 `json:"skipBuilderFee,omitempty"`
	FeeTier             string                               `json:"feeTier,omitempty"`
}

// OrderRecord persists signed, submitted, and reconciled controlled Hyperliquid orders.
type OrderRecord struct {
	ID              string `json:"id"`
	OrderID         uint64 `json:"orderId"`
	ClientOrderID   string `json:"clientOrderId,omitempty"`
	Asset           string `json:"asset"`
	IsBuy           bool   `json:"isBuy"`
	IsCross         bool   `json:"isCross,omitempty"`
	LimitPrice      string `json:"limitPrice"`
	Size            string `json:"size"`
	Leverage        uint32 `json:"leverage"`
	ReduceOnly      bool   `json:"reduceOnly"`
	TimeInForce     string `json:"timeInForce"`
	State           string `json:"state"`
	Nonce           uint64 `json:"nonce"`
	SignerAddress   string `json:"signerAddress"`
	ConnectionID    string `json:"connectionId"`
	TypedDataDigest string `json:"typedDataDigest"`
	SignatureHex    string `json:"signatureHex"`
	FilledSize      string `json:"filledSize,omitempty"`
	AvgPrice        string `json:"avgPrice,omitempty"`
	Message         string `json:"message,omitempty"`
	UpdatedAt       int64  `json:"updatedAt"`
}

// OrderPreview is the deterministic, unsigned review projection computed before owner confirmation.
type OrderPreview struct {
	Intent                      venuecrypto.HyperliquidOrderIntent `json:"intent"`
	NormalizedPrice             string                             `json:"normalizedPrice"`
	NormalizedSize              string                             `json:"normalizedSize"`
	ReferenceMarkPrice          string                             `json:"referenceMarkPrice"`
	NotionalMicroUSD            uint64                             `json:"notionalMicroUsd"`
	InitialMarginMicro          uint64                             `json:"initialMarginMicroUsd"`
	EstimatedFeeMicroUSD        uint64                             `json:"estimatedFeeMicroUsd"`
	EstimatedBuilderFeeMicroUSD uint64                             `json:"estimatedBuilderFeeMicroUsd,omitempty"`
	PriceDeviationBps           uint64                             `json:"priceDeviationBps"`
	ConnectionID                string                             `json:"connectionId"`
	TypedDataDigest             string                             `json:"typedDataDigest"`
}

// ExchangeSubmissionResult captures normalized outcome states from POST /exchange or orderStatus.
type ExchangeSubmissionResult struct {
	State         string `json:"state"`
	OrderID       uint64 `json:"orderId,omitempty"`
	TwapID        uint64 `json:"twapId,omitempty"`
	ClientOrderID string `json:"clientOrderId,omitempty"`
	FilledSize    string `json:"filledSize,omitempty"`
	AvgPrice      string `json:"avgPrice,omitempty"`
	Message       string `json:"message,omitempty"`
}

// BatchOrderSubmissionResult captures multi-leg outcomes for POST /exchange batch orders and batchModify.
type BatchOrderSubmissionResult struct {
	State    string                     `json:"state"`
	Statuses []ExchangeSubmissionResult `json:"statuses"`
	Message  string                     `json:"message,omitempty"`
}
