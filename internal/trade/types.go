package trade

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/fased-ai/fased-app/internal/fillevent"
	"github.com/fased-ai/fased-app/internal/marketdata"
)

const (
	ModeManual   = "manual"
	ModeSemiAuto = "semi_auto"
	ModeBot      = "bot"
	ModeAIAgent  = "ai_agent"

	ExecutionModePaper = "paper"
	ExecutionModeLive  = "live"

	SourceTrade   = "trade"
	SourceDesk    = "desk"
	SourceBot     = "bot"
	SourceAIAgent = "ai_agent"

	BotKindFasedScript = "fasedscript"
	BotKindAIAgent     = "ai_agent"

	BotStatusRunning = "running"
	BotStatusPaused  = "paused"
	BotStatusStopped = "stopped"

	StrategyMarket      = "market"
	StrategyLimit       = "limit"
	StrategyBracket     = "bracket"
	StrategyTrailingATR = "trailing_atr"
	StrategyGrid        = "grid"
	StrategyDCA         = "dca"
	StrategyTWAP        = "twap"
	StrategyStopMarket  = "stop_market"
	StrategyStopLimit   = "stop_limit"
	StrategyOCO         = "oco"
	StrategyScaled      = "scaled"
	StrategyTrailingPct = "trailing_pct"
	StrategyChaseLimit  = "chase_limit"
	StrategyIceberg     = "iceberg"

	SideBuy  = "buy"
	SideSell = "sell"

	StatusActive    = "active"
	StatusFilled    = "filled"
	StatusTriggered = "triggered"
	StatusCompleted = "completed"
	StatusCancelled = "cancelled"
	StatusKilled    = "killed"
)

var (
	ErrReviewRequired   = errors.New("wallet review required")
	ErrKillSwitchActive = errors.New("global kill switch is active; order placement is halted")
	ErrRiskRejected     = errors.New("trade risk policy rejected order")
	ErrPlanNotFound     = errors.New("trade order plan not found")

	validModes = map[string]bool{
		ModeManual:   true,
		ModeSemiAuto: true,
		ModeBot:      true,
		ModeAIAgent:  true,
	}

	validStrategies = map[string]bool{
		StrategyMarket:      true,
		StrategyLimit:       true,
		StrategyBracket:     true,
		StrategyTrailingATR: true,
		StrategyGrid:        true,
		StrategyDCA:         true,
		StrategyTWAP:        true,
		StrategyStopMarket:  true,
		StrategyStopLimit:   true,
		StrategyOCO:         true,
		StrategyScaled:      true,
		StrategyTrailingPct: true,
		StrategyChaseLimit:  true,
		StrategyIceberg:     true,
	}
)

// TakeProfitLeg represents a single partial take-profit target in a Multi-TP plan or position.
type TakeProfitLeg struct {
	Price        float64 `json:"price"`
	SizePct      float64 `json:"sizePct"`
	Triggered    bool    `json:"triggered,omitempty"`
	VenueOrderID string  `json:"venueOrderId,omitempty"`
}

// FastLaneTelemetry exposes live Hyperliquid WebSocket post fast-lane status and latency.
type FastLaneTelemetry struct {
	Enabled       bool   `json:"enabled"`
	Connected     bool   `json:"connected"`
	LastTransport string `json:"lastTransport,omitempty"`
	LastLatencyMs int64  `json:"lastLatencyMs,omitempty"`
	WSRequests    int64  `json:"wsRequests,omitempty"`
	RESTFallbacks int64  `json:"restFallbacks,omitempty"`
}

// AccountScope records the server-side eligibility result before market reads.
type AccountScope struct {
	MaxOrderUSD, MaxDailyVolumeUSD, MaxDailyLossUSD float64
	Network                                         string
	PolicyID                                        string
}

// OrderRequest defines a unified multi-strategy order request across paper and gated live accounts.
type OrderRequest struct {
	IntentID      string  `json:"intentId,omitempty"`
	PaperModel    string  `json:"paperModel,omitempty"`
	PaperDelayMS  int     `json:"paperDelayMs,omitempty"`
	PaperAheadQty float64 `json:"paperAheadQty,omitempty"`
	// Server-side evidence only. Never accept scope or limits from HTTP.
	CancelAfterMinute bool            `json:"-"`
	TaskMaxUSD        float64         `json:"-"`
	TaskLossUSD       float64         `json:"-"`
	ExpectedPolicy    string          `json:"-"`
	ExpectedNetwork   string          `json:"-"`
	Venue             string          `json:"venue"`
	MarketVenue       string          `json:"marketVenue,omitempty"`
	Symbol            string          `json:"symbol"`
	Interval          string          `json:"interval,omitempty"`
	Mode              string          `json:"mode,omitempty"`
	Strategy          string          `json:"strategy,omitempty"`
	Side              string          `json:"side"`
	Quantity          float64         `json:"quantity"`
	AccountID         string          `json:"accountId,omitempty"`
	ExecutionMode     string          `json:"executionMode,omitempty"`
	Source            string          `json:"source,omitempty"`
	BotID             string          `json:"botId,omitempty"`
	AgentID           string          `json:"agentId,omitempty"`
	EntryPrice        float64         `json:"entryPrice,omitempty"`
	StopPrice         float64         `json:"stopPrice,omitempty"`
	TargetPrice       float64         `json:"targetPrice,omitempty"`
	TakeProfitLegs    []TakeProfitLeg `json:"takeProfitLegs,omitempty"`
	BreakevenOnTP1    bool            `json:"breakevenOnTp1,omitempty"`
	ChaseOffsetBps    float64         `json:"chaseOffsetBps,omitempty"`
	ChaseMaxPrice     float64         `json:"chaseMaxPrice,omitempty"`
	ClipSize          float64         `json:"clipSize,omitempty"`
	ATRMultiplier     float64         `json:"atrMultiplier,omitempty"`
	TrailPercent      float64         `json:"trailPercent,omitempty"`
	GridLower         float64         `json:"gridLower,omitempty"`
	GridUpper         float64         `json:"gridUpper,omitempty"`
	GridLevels        int             `json:"gridLevels,omitempty"`
	Slices            int             `json:"slices,omitempty"`
	IntervalSeconds   int             `json:"intervalSeconds,omitempty"`
	Leverage          uint32          `json:"leverage,omitempty"`
	TimeInForce       string          `json:"timeInForce,omitempty"`
	ReduceOnly        bool            `json:"reduceOnly,omitempty"`
	MarginMode        string          `json:"marginMode,omitempty"`
	TriggerPrice      float64         `json:"triggerPrice,omitempty"`
	TriggerIsMarket   bool            `json:"triggerIsMarket,omitempty"`
	TPSL              string          `json:"tpsl,omitempty"`
	Grouping          string          `json:"grouping,omitempty"`
	VaultAddress      string          `json:"vaultAddress,omitempty"`
	PrepareID         string          `json:"prepareId,omitempty"`
	FastSwap          bool            `json:"fastSwap,omitempty"`
	StoryID           string          `json:"storyId,omitempty"`
	ClusterKey        string          `json:"clusterKey,omitempty"`
	AgentNote         string          `json:"agentNote,omitempty"`
}

// OrderPlan persists a unified trade plan managed deterministically in SQLite.
type OrderPlan struct {
	// Result of this submission only, never a property of the stored order.
	Reused         bool                    `json:"-"`
	CancelRevision string                  `json:"cancelRevision,omitempty"`
	StrategyTerms  string                  `json:"strategyTerms,omitempty"`
	Maintenance    []marketdata.MarginBand `json:"maintenance,omitempty"`
	ChildFills     map[string]float64      `json:"childFills,omitempty"`
	IntentID       string                  `json:"intentId,omitempty"`
	Swap           *SwapBounds             `json:"swap,omitempty"`
	PaperModel     string                  `json:"paperModel,omitempty"`
	Depth          *PaperDepthReceipt      `json:"depth,omitempty"`
	// StopOpen identifies this halt's plans until authorized resume. Keep leg
	// outcomes after resume for audit. Never treat a transport ACK as terminal.
	StopOpen bool              `json:"stopOpen,omitempty"`
	StopLegs map[string]string `json:"stopLegs,omitempty"`
	// Only the live execution receipt can bind a plan to a network and
	// subaccount. A display feed alone cannot identify historical orders.
	WalletPolicy      string            `json:"walletPolicy,omitempty"`
	TaskMaxUSD        float64           `json:"taskMaxUsd,omitempty"`
	TaskLossUSD       float64           `json:"taskLossUsd,omitempty"`
	ExecutionNetwork  string            `json:"executionNetwork,omitempty"`
	CancelAfterMinute bool              `json:"cancelAfterMinute,omitempty"`
	CancelRequestedAt int64             `json:"cancelRequestedAt,omitempty"`
	SubmittedAt       int64             `json:"submittedAt,omitempty"`
	AmendmentDay      int64             `json:"amendmentDay,omitempty"`
	AmendmentVolume   float64           `json:"amendmentVolume,omitempty"`
	ReceiptDay        int64             `json:"receiptDay,omitempty"`
	ReservedPrice     float64           `json:"reservedPrice,omitempty"`
	ReceiptVolume     float64           `json:"receiptVolume,omitempty"`
	ClientOrderID     string            `json:"clientOrderId,omitempty"`
	PendingQty        float64           `json:"pendingQty,omitempty"`
	PendingFilled     float64           `json:"pendingFilled,omitempty"`
	PendingGrid       int               `json:"pendingGrid,omitempty"`
	PendingSide       string            `json:"pendingSide,omitempty"`
	PendingExit       bool              `json:"pendingExit,omitempty"`
	VenueAccountIndex int64             `json:"venueAccountIndex,omitempty"`
	ReplacedOrderIDs  map[string]string `json:"replacedOrderIds,omitempty"`

	ID                string                `json:"id"`
	Venue             string                `json:"venue"`
	MarketVenue       string                `json:"marketVenue,omitempty"`
	ExchangeManaged   bool                  `json:"exchangeManaged,omitempty"`
	Symbol            string                `json:"symbol"`
	Interval          string                `json:"interval"`
	Mode              string                `json:"mode"`
	Strategy          string                `json:"strategy"`
	Side              string                `json:"side"`
	Status            string                `json:"status"`
	Simulated         bool                  `json:"simulated"`
	AccountID         string                `json:"accountId,omitempty"`
	ExecutionMode     string                `json:"executionMode,omitempty"`
	Source            string                `json:"source,omitempty"`
	BotID             string                `json:"botId,omitempty"`
	AgentID           string                `json:"agentId,omitempty"`
	VenueOrderID      string                `json:"venueOrderId,omitempty"`
	SettledLegs       map[string]SettledLeg `json:"settledLegs,omitempty"`
	VenueOrderIDs     []string              `json:"venueOrderIds,omitempty"`
	TxSignature       string                `json:"txSignature,omitempty"`
	Leverage          uint32                `json:"leverage,omitempty"`
	MarginMode        string                `json:"marginMode,omitempty"`
	TimeInForce       string                `json:"timeInForce,omitempty"`
	ReduceOnly        bool                  `json:"reduceOnly,omitempty"`
	TriggerPrice      float64               `json:"triggerPrice,omitempty"`
	TriggerIsMarket   bool                  `json:"triggerIsMarket,omitempty"`
	TPSL              string                `json:"tpsl,omitempty"`
	Grouping          string                `json:"grouping,omitempty"`
	VaultAddress      string                `json:"vaultAddress,omitempty"`
	Quantity          float64               `json:"quantity"`
	FilledQty         float64               `json:"filledQty"`
	AvgFillPrice      float64               `json:"avgFillPrice,omitempty"`
	EntryPrice        float64               `json:"entryPrice,omitempty"`
	StopPrice         float64               `json:"stopPrice,omitempty"`
	TargetPrice       float64               `json:"targetPrice,omitempty"`
	TakeProfitLegs    []TakeProfitLeg       `json:"takeProfitLegs,omitempty"`
	BreakevenOnTP1    bool                  `json:"breakevenOnTp1,omitempty"`
	BreakevenMoved    bool                  `json:"breakevenMoved,omitempty"`
	StopOrderID       string                `json:"stopOrderId,omitempty"`
	ChaseOffsetBps    float64               `json:"chaseOffsetBps,omitempty"`
	ChaseMaxPrice     float64               `json:"chaseMaxPrice,omitempty"`
	ChaseReprices     int                   `json:"chaseReprices,omitempty"`
	ClipSize          float64               `json:"clipSize,omitempty"`
	ClipsFilled       int                   `json:"clipsFilled,omitempty"`
	ActiveClipQty     float64               `json:"activeClipQty,omitempty"`
	ExecTransport     string                `json:"execTransport,omitempty"`
	ExecLatencyMs     int64                 `json:"execLatencyMs,omitempty"`
	TrailingStopPrice float64               `json:"trailingStopPrice,omitempty"`
	TrailPercent      float64               `json:"trailPercent,omitempty"`
	TrailPeakPrice    float64               `json:"trailPeakPrice,omitempty"`
	StopTriggered     bool                  `json:"stopTriggered,omitempty"`
	ATRMultiplier     float64               `json:"atrMultiplier,omitempty"`
	GridLower         float64               `json:"gridLower,omitempty"`
	GridUpper         float64               `json:"gridUpper,omitempty"`
	GridLevels        int                   `json:"gridLevels,omitempty"`
	GridFills         int                   `json:"gridFills,omitempty"`
	GridLevelPrices   []float64             `json:"gridLevelPrices,omitempty"`
	GridLevelSides    []string              `json:"gridLevelSides,omitempty"`
	GridLevelFilled   []bool                `json:"gridLevelFilled,omitempty"`
	Slices            int                   `json:"slices,omitempty"`
	SlicesFilled      int                   `json:"slicesFilled,omitempty"`
	IntervalSeconds   int                   `json:"intervalSeconds,omitempty"`
	MarkPrice         float64               `json:"markPrice,omitempty"`
	FeeUSD            float64               `json:"feeUsd,omitempty"`
	UnrealizedPnLUSD  float64               `json:"unrealizedPnlUsd"`
	RealizedPnLUSD    float64               `json:"realizedPnlUsd"`
	StoryID           string                `json:"storyId,omitempty"`
	ClusterKey        string                `json:"clusterKey,omitempty"`
	AgentNote         string                `json:"agentNote,omitempty"`
	LastError         string                `json:"lastError,omitempty"`
	CreatedAt         int64                 `json:"createdAt"`
	UpdatedAt         int64                 `json:"updatedAt"`
	LastEvaluatedAt   int64                 `json:"lastEvaluatedAt,omitempty"`
}

const (
	DrawdownActionPauseAll             = "pause_all"
	DrawdownActionHalveSizing          = "halve_sizing"
	DrawdownActionFlattenPaperAndPause = "flatten_paper_and_pause"
	DrawdownActionFlattenAllReduceOnly = "flatten_all_reduce_only"
)

// DailyUsage is a separate UTC budget for one non-production environment.
// The production counters retain their existing JSON fields and opening totals.
type DailyUsage struct {
	DailyNotionalUSD float64 `json:"dailyNotionalUsd"`
	DailyLossUSD     float64 `json:"dailyLossUsd"`
	CarryE8          int64   `json:"carryE8,omitempty"`
}
type SimulationUsage struct {
	Paper       DailyUsage `json:"paper"`
	Hyperliquid DailyUsage `json:"hyperliquidTestnet"`
	Lighter     DailyUsage `json:"lighterTestnet"`
	Devnet      DailyUsage `json:"solanaDevnet"`
	Solana      DailyUsage `json:"solanaTestnet"`
	Amoy        DailyUsage `json:"amoy"`
}

func riskEnvironment(venue, network string, paper bool) string {
	if paper {
		return "paper"
	}
	switch network {
	case "testnet":
		return venue + "-testnet"
	case "devnet":
		return "solana-devnet"
	case "80002":
		return "amoy"
	default:
		return "live"
	}
}

func (p *RiskPolicy) sandbox(venue, network string, paper bool) *DailyUsage {
	switch riskEnvironment(venue, network, paper) {
	case "paper":
		return &p.Simulation.Paper
	case "lighter-testnet":
		return &p.Simulation.Lighter
	case "solana-testnet":
		return &p.Simulation.Solana
	case "hyperliquid-testnet":
		return &p.Simulation.Hyperliquid
	case "solana-devnet":
		return &p.Simulation.Devnet
	case "amoy":
		return &p.Simulation.Amoy
	}
	return nil
}

func (p *RiskPolicy) usage(venue, network string, paper bool) DailyUsage {
	if u := p.sandbox(venue, network, paper); u != nil {
		return *u
	}
	return DailyUsage{DailyNotionalUSD: p.DailyNotionalUSD, DailyLossUSD: p.DailyLossUSD}
}

// RiskPolicy enforces hard Go pre-trade bounds, daily loss/notional ceilings, and Portfolio Drawdown Circuit Breaker.
type RiskPolicy struct {
	CapitalCheckpoint CapitalCheckpoint `json:"capitalCheckpoint"`

	DrawdownMembership              string          `json:"drawdownMembership,omitempty"`
	Simulation                      SimulationUsage `json:"simulation"`
	MaxOrderNotionalUSD             float64         `json:"maxOrderNotionalUsd"`
	MaxDailyNotionalUSD             float64         `json:"maxDailyNotionalUsd,omitempty"`
	MaxDailyLossUSD                 float64         `json:"maxDailyLossUsd"`
	MaxOpenPlans                    int             `json:"maxOpenPlans"`
	MaxNotionalPerStoryUSD          float64         `json:"maxNotionalPerStoryUsd,omitempty"`
	MaxCorrelatedClusterExposureUSD float64         `json:"maxCorrelatedClusterExposureUsd,omitempty"`
	DailyNotionalUSD                float64         `json:"dailyNotionalUsd,omitempty"`
	DailyLossUSD                    float64         `json:"dailyLossUsd"`
	DailyLossDay                    string          `json:"dailyLossDay,omitempty"`
	DrawdownBreakerEnabled          bool            `json:"drawdownBreakerEnabled,omitempty"`
	MaxDailyDrawdownPct             float64         `json:"maxDailyDrawdownPct,omitempty"`
	MaxDailyDrawdownUSD             float64         `json:"maxDailyDrawdownUsd,omitempty"`
	DrawdownAction                  string          `json:"drawdownAction,omitempty"`
	DrawdownIncludeUnrealized       bool            `json:"drawdownIncludeUnrealized,omitempty"`
	DailyPeakEquityUSD              float64         `json:"dailyPeakEquityUsd,omitempty"`
	DrawdownTripped                 bool            `json:"drawdownTripped,omitempty"`
	DrawdownTrippedAt               int64           `json:"drawdownTrippedAt,omitempty"`
	DrawdownTrippedReason           string          `json:"drawdownTrippedReason,omitempty"`
	DrawdownSizingScale             float64         `json:"drawdownSizingScale,omitempty"`
}

// DrawdownVenueBreakdown reports per-venue equity & unrealized PnL contributing to the portfolio breaker.
type DrawdownVenueBreakdown struct {
	Capital *CapitalLedger `json:"-"`

	Identity      string  `json:"-"`
	AsOfMS        int64   `json:"asOfMs,omitempty"`
	Venue         string  `json:"venue"`
	Label         string  `json:"label"`
	EquityUSD     float64 `json:"equityUsd"`
	UnrealizedUSD float64 `json:"unrealizedUsd"`
	Mode          string  `json:"mode"` // paper | live | testnet
}

// PortfolioDrawdownStatus summarizes real-time cross-wallet equity, daily peak, drawdown, and circuit-breaker state.
type PortfolioDrawdownStatus struct {
	FlowAdjusted        bool                     `json:"flowAdjusted,omitempty"`
	NetCapitalUSD       float64                  `json:"netCapitalUsd,omitempty"`
	Enabled             bool                     `json:"enabled"`
	Tripped             bool                     `json:"tripped"`
	TrippedAt           int64                    `json:"trippedAt,omitempty"`
	TrippedReason       string                   `json:"trippedReason,omitempty"`
	Action              string                   `json:"action"`
	IncludeUnrealized   bool                     `json:"includeUnrealized"`
	MaxDailyDrawdownPct float64                  `json:"maxDailyDrawdownPct"`
	MaxDailyDrawdownUSD float64                  `json:"maxDailyDrawdownUsd"`
	TotalEquityUSD      float64                  `json:"totalEquityUsd"`
	DailyPeakEquityUSD  float64                  `json:"dailyPeakEquityUsd"`
	DrawdownUSD         float64                  `json:"drawdownUsd"`
	DrawdownPct         float64                  `json:"drawdownPct"`
	DailyRealizedLoss   float64                  `json:"dailyRealizedLossUsd"`
	UnrealizedPnLUSD    float64                  `json:"unrealizedPnlUsd"`
	SizingScale         float64                  `json:"sizingScale"`
	Day                 string                   `json:"day"`
	UpdatedAt           int64                    `json:"updatedAt"`
	Venues              []DrawdownVenueBreakdown `json:"venues,omitempty"`
}

type PendingCancel struct {
	PlanID  string `json:"planId"`
	OrderID string `json:"orderId"`
	State   string `json:"state"`
}

// KillState tracks the persistent trade engine halt state.
type KillState struct {
	FailedControls []string        `json:"failedControls,omitempty"`
	InFlight       int64           `json:"inFlight,omitempty"`
	PlanIDs        []string        `json:"planIds,omitempty"`
	Pending        []PendingCancel `json:"pending,omitempty"`
	Active         bool            `json:"active"`
	Reason         string          `json:"reason,omitempty"`
	UpdatedBy      string          `json:"updatedBy,omitempty"`
	UpdatedAt      int64           `json:"updatedAt"`
}

// PaperAccount stores unified multi-venue paper trading balances, margin metrics, and execution assumptions.
type PaperAccount struct {
	DeficitUSD         float64 `json:"deficitUsd,omitempty"`
	InitialCapitalUSD  float64 `json:"initialCapitalUsd"`
	CashUSD            float64 `json:"cashUsd"`
	EquityUSD          float64 `json:"equityUsd"`
	UsedMarginUSD      float64 `json:"usedMarginUsd"`
	FreeMarginUSD      float64 `json:"freeMarginUsd"`
	UnrealizedPnLUSD   float64 `json:"unrealizedPnlUsd"`
	RealizedPnLUSD     float64 `json:"realizedPnlUsd"`
	TotalFeesUSD       float64 `json:"totalFeesUsd"`
	TotalFundingUSD    float64 `json:"totalFundingUsd"`
	MarginRatioPct     float64 `json:"marginRatioPct"`
	OpenPositionsCount int     `json:"openPositionsCount"`
	MakerFeeBps        float64 `json:"makerFeeBps"`
	TakerFeeBps        float64 `json:"takerFeeBps"`
	SlippageBps        float64 `json:"slippageBps"`
	DefaultLeverage    uint32  `json:"defaultLeverage"`
	DefaultMarginMode  string  `json:"defaultMarginMode"`
	FundingRate8hBps   float64 `json:"fundingRate8hBps"`
	LastFundingAt      int64   `json:"lastFundingAt"`
	ResetAt            int64   `json:"resetAt"`
	UpdatedAt          int64   `json:"updatedAt"`
}

// PaperAccountUpdate updates configurable paper account parameters via PUT /api/v1/trade/paper/account.
type PaperAccountUpdate struct {
	InitialCapitalUSD *float64 `json:"initialCapitalUsd,omitempty"`
	MakerFeeBps       *float64 `json:"makerFeeBps,omitempty"`
	TakerFeeBps       *float64 `json:"takerFeeBps,omitempty"`
	SlippageBps       *float64 `json:"slippageBps,omitempty"`
	DefaultLeverage   *uint32  `json:"defaultLeverage,omitempty"`
	DefaultMarginMode *string  `json:"defaultMarginMode,omitempty"`
	FundingRate8hBps  *float64 `json:"fundingRate8hBps,omitempty"`
}

// PaperPosition tracks a single netted open/closed/liquidated paper position in trade.sqlite.
type PaperPosition struct {
	Maintenance []marketdata.MarginBand `json:"maintenance,omitempty"`
	// Portions already delivered to Journal. Position totals remain cumulative.
	postedGross, postedFees float64
	ID                      string          `json:"id"`
	TaskID                  string          `json:"taskId,omitempty"`
	Venue                   string          `json:"venue"`
	Symbol                  string          `json:"symbol"`
	Side                    string          `json:"side"`
	Status                  string          `json:"status"`
	MarginMode              string          `json:"marginMode"`
	Leverage                uint32          `json:"leverage"`
	Quantity                float64         `json:"quantity"`
	EntryPrice              float64         `json:"entryPrice"`
	MarkPrice               float64         `json:"markPrice"`
	IsolatedMarginUSD       float64         `json:"isolatedMarginUsd"`
	MaintenanceMarginUSD    float64         `json:"maintenanceMarginUsd"`
	LiquidationPrice        float64         `json:"liquidationPrice"`
	UnrealizedPnLUSD        float64         `json:"unrealizedPnlUsd"`
	RealizedPnLUSD          float64         `json:"realizedPnlUsd"`
	FeesUSD                 float64         `json:"feesUsd"`
	FundingUSD              float64         `json:"fundingUsd"`
	LastFundingAt           int64           `json:"lastFundingAt,omitempty"`
	StopPrice               float64         `json:"stopPrice,omitempty"`
	TargetPrice             float64         `json:"targetPrice,omitempty"`
	TakeProfitLegs          []TakeProfitLeg `json:"takeProfitLegs,omitempty"`
	BreakevenOnTP1          bool            `json:"breakevenOnTp1,omitempty"`
	BreakevenMoved          bool            `json:"breakevenMoved,omitempty"`
	TrailPercent            float64         `json:"trailPercent,omitempty"`
	TrailPeakPrice          float64         `json:"trailPeakPrice,omitempty"`
	InitialStopPrice        float64         `json:"initialStopPrice,omitempty"`
	InitialRiskUSD          float64         `json:"initialRiskUsd,omitempty"`
	InitialQuantity         float64         `json:"initialQuantity,omitempty"`
	MaxFavorablePrice       float64         `json:"maxFavorablePrice,omitempty"`
	MaxAdversePrice         float64         `json:"maxAdversePrice,omitempty"`
	OpenedAt                int64           `json:"openedAt"`
	ClosedAt                int64           `json:"closedAt,omitempty"`
	UpdatedAt               int64           `json:"updatedAt"`
}

// UpdatePaperPositionExcursion records intratrade best favorable and worst adverse prices.
func UpdatePaperPositionExcursion(pos *PaperPosition, price float64) {
	if pos == nil || price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return
	}
	if pos.MaxFavorablePrice <= 0 {
		pos.MaxFavorablePrice = price
	}
	if pos.MaxAdversePrice <= 0 {
		pos.MaxAdversePrice = price
	}
	if pos.Side == SideSell {
		if price < pos.MaxFavorablePrice {
			pos.MaxFavorablePrice = price
		}
		if price > pos.MaxAdversePrice {
			pos.MaxAdversePrice = price
		}
		return
	}
	if price > pos.MaxFavorablePrice {
		pos.MaxFavorablePrice = price
	}
	if price < pos.MaxAdversePrice {
		pos.MaxAdversePrice = price
	}
}

// PaperPositionExcursionUSD returns positive (MAE, MFE) USD excursion magnitudes for qty.
func PaperPositionExcursionUSD(pos PaperPosition, qty float64) (maeUSD, mfeUSD float64) {
	if qty <= 0 || pos.EntryPrice <= 0 {
		return 0, 0
	}
	fav := pos.MaxFavorablePrice
	adv := pos.MaxAdversePrice
	if pos.Side == SideSell {
		if fav > 0 && fav < pos.EntryPrice {
			mfeUSD = (pos.EntryPrice - fav) * qty
		}
		if adv > 0 && adv > pos.EntryPrice {
			maeUSD = (adv - pos.EntryPrice) * qty
		}
	} else {
		if fav > 0 && fav > pos.EntryPrice {
			mfeUSD = (fav - pos.EntryPrice) * qty
		}
		if adv > 0 && adv < pos.EntryPrice {
			maeUSD = (pos.EntryPrice - adv) * qty
		}
	}
	return math.Round(maeUSD*100) / 100, math.Round(mfeUSD*100) / 100
}

// PaperPositionTPSLUpdate updates OCO-linked stop-loss / take-profit / multi-TP / trailing levels on an open paper position.
type PaperPositionTPSLUpdate struct {
	StopPrice      *float64        `json:"stopPrice,omitempty"`
	TargetPrice    *float64        `json:"targetPrice,omitempty"`
	TakeProfitLegs []TakeProfitLeg `json:"takeProfitLegs,omitempty"`
	BreakevenOnTP1 *bool           `json:"breakevenOnTp1,omitempty"`
	TrailPercent   *float64        `json:"trailPercent,omitempty"`
}

// PaperSpotBalance tracks a spot holding inside the unified paper account.
type PaperSpotBalance struct {
	Venue            string  `json:"venue"`
	Symbol           string  `json:"symbol"`
	Asset            string  `json:"asset"`
	Quantity         float64 `json:"quantity"`
	AvgEntryPrice    float64 `json:"avgEntryPrice"`
	MarkPrice        float64 `json:"markPrice"`
	CostBasisUSD     float64 `json:"costBasisUsd"`
	MarketValueUSD   float64 `json:"marketValueUsd"`
	UnrealizedPnLUSD float64 `json:"unrealizedPnlUsd"`
	RealizedPnLUSD   float64 `json:"realizedPnlUsd"`
	FeesUSD          float64 `json:"feesUsd"`
	UpdatedAt        int64   `json:"updatedAt"`
}

// PaperFundingPayment records an individual funding debit/credit applied to a paper perp position.
type PaperFundingPayment struct {
	ID          string  `json:"id"`
	PositionID  string  `json:"positionId"`
	Venue       string  `json:"venue"`
	Symbol      string  `json:"symbol"`
	Side        string  `json:"side"`
	Rate8hBps   float64 `json:"rate8hBps"`
	NotionalUSD float64 `json:"notionalUsd"`
	PaymentUSD  float64 `json:"paymentUsd"`
	ElapsedSec  int64   `json:"elapsedSec"`
	CreatedAt   int64   `json:"createdAt"`
}

// PaperFill uses the same fields for the ledger and the task event.
type PaperFill fillevent.PaperFill

// Snapshot summarizes current trade engine controls, policy, and recent plans.
type Snapshot struct {
	SignerFreeze      string                `json:"signerFreeze,omitempty"`
	Stop              *KillState            `json:"stop,omitempty"`
	ExecutionProfile  string                `json:"executionProfile"`
	Simulated         bool                  `json:"simulated"`
	KillSwitchActive  bool                  `json:"killSwitchActive"`
	KillReason        string                `json:"killReason,omitempty"`
	Policy            RiskPolicy            `json:"policy"`
	ActiveCount       int                   `json:"activeCount"`
	Plans             []OrderPlan           `json:"plans"`
	PaperAccount      *PaperAccount         `json:"paperAccount,omitempty"`
	PaperPositions    []PaperPosition       `json:"paperPositions,omitempty"`
	PaperFills        []PaperFill           `json:"paperFills,omitempty"`
	PaperSpotBalances []PaperSpotBalance    `json:"paperSpotBalances,omitempty"`
	PaperFunding      []PaperFundingPayment `json:"paperFunding,omitempty"`
	FastLane          *FastLaneTelemetry    `json:"fastLane,omitempty"`
}

// EvaluateSummary reports outcomes of an EvaluateActive sweep.
type EvaluateSummary struct {
	Evaluated int  `json:"evaluated"`
	Updated   int  `json:"updated"`
	Triggered int  `json:"triggered"`
	Completed int  `json:"completed"`
	Killed    int  `json:"killed"`
	Halted    bool `json:"halted,omitempty"`
}

// DefaultRiskPolicy returns conservative paper trade risk bounds.
func DefaultRiskPolicy() RiskPolicy {
	return RiskPolicy{
		MaxOrderNotionalUSD:       25000,
		MaxDailyNotionalUSD:       100000,
		MaxDailyLossUSD:           2000,
		MaxOpenPlans:              25,
		DrawdownBreakerEnabled:    false,
		MaxDailyDrawdownPct:       5.0,
		MaxDailyDrawdownUSD:       0,
		DrawdownAction:            DrawdownActionPauseAll,
		DrawdownIncludeUnrealized: true,
		DrawdownSizingScale:       1.0,
	}
}

// ValidateRiskPolicy verifies risk bounds are finite and within safe limits.
func ValidateRiskPolicy(p RiskPolicy) error {
	if !isFinitePositive(p.MaxOrderNotionalUSD) || p.MaxOrderNotionalUSD > 10_000_000 {
		return fmt.Errorf("%w: maxOrderNotionalUsd must be between 0 and 10,000,000", ErrRiskRejected)
	}
	if p.MaxDailyNotionalUSD != 0 && (!isFinitePositive(p.MaxDailyNotionalUSD) || p.MaxDailyNotionalUSD > 50_000_000) {
		return fmt.Errorf("%w: maxDailyNotionalUsd must be between 0 and 50,000,000", ErrRiskRejected)
	}
	if !isFinitePositive(p.MaxDailyLossUSD) || p.MaxDailyLossUSD > 1_000_000 {
		return fmt.Errorf("%w: maxDailyLossUsd must be between 0 and 1,000,000", ErrRiskRejected)
	}
	if p.MaxOpenPlans < 1 || p.MaxOpenPlans > 100 {
		return fmt.Errorf("%w: maxOpenPlans must be between 1 and 100", ErrRiskRejected)
	}
	if !isFiniteNonNeg(p.DailyLossUSD) || !isFiniteNonNeg(p.DailyNotionalUSD) {
		return fmt.Errorf("%w: dailyLossUsd and dailyNotionalUsd must be finite non-negative", ErrRiskRejected)
	}
	if !isFiniteNonNeg(p.MaxNotionalPerStoryUSD) || p.MaxNotionalPerStoryUSD > 10_000_000 {
		return fmt.Errorf("%w: maxNotionalPerStoryUsd must be between 0 and 10,000,000", ErrRiskRejected)
	}
	if !isFiniteNonNeg(p.MaxCorrelatedClusterExposureUSD) || p.MaxCorrelatedClusterExposureUSD > 25_000_000 {
		return fmt.Errorf("%w: maxCorrelatedClusterExposureUsd must be between 0 and 25,000,000", ErrRiskRejected)
	}
	if !isFiniteNonNeg(p.MaxDailyDrawdownPct) || p.MaxDailyDrawdownPct > 95 {
		return fmt.Errorf("%w: maxDailyDrawdownPct must be between 0 and 95", ErrRiskRejected)
	}
	if !isFiniteNonNeg(p.MaxDailyDrawdownUSD) || p.MaxDailyDrawdownUSD > 10_000_000 {
		return fmt.Errorf("%w: maxDailyDrawdownUsd must be between 0 and 10,000,000", ErrRiskRejected)
	}
	if p.DrawdownBreakerEnabled && p.MaxDailyDrawdownPct <= 0 && p.MaxDailyDrawdownUSD <= 0 {
		return fmt.Errorf("%w: drawdown breaker requires maxDailyDrawdownPct or maxDailyDrawdownUsd > 0", ErrRiskRejected)
	}
	switch strings.ToLower(strings.TrimSpace(p.DrawdownAction)) {
	case "", DrawdownActionPauseAll, DrawdownActionHalveSizing, DrawdownActionFlattenPaperAndPause, DrawdownActionFlattenAllReduceOnly:
	default:
		return fmt.Errorf("%w: unsupported drawdownAction %q", ErrRiskRejected, p.DrawdownAction)
	}
	return nil
}

// NormalizeOrderRequest validates and canonicalizes an incoming OrderRequest.
func NormalizeOrderRequest(req OrderRequest) (OrderRequest, error) {
	venue, err := marketdata.NormalizeVenue(req.Venue)
	if err != nil {
		return OrderRequest{}, err
	}
	symbol, err := marketdata.NormalizeSymbol(req.Symbol)
	if err != nil {
		return OrderRequest{}, err
	}
	ivRaw := strings.TrimSpace(req.Interval)
	if ivRaw == "" {
		ivRaw = "1h"
	}
	iv, err := marketdata.NormalizeInterval(ivRaw)
	if err != nil {
		return OrderRequest{}, err
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = ModeManual
	}
	if !validModes[mode] {
		return OrderRequest{}, fmt.Errorf("unsupported trade mode %q", req.Mode)
	}
	strategy := strings.ToLower(strings.TrimSpace(req.Strategy))
	if strategy == "" {
		strategy = StrategyMarket
	}
	if !validStrategies[strategy] {
		return OrderRequest{}, fmt.Errorf("unsupported trade strategy %q", req.Strategy)
	}
	side := strings.ToLower(strings.TrimSpace(req.Side))
	if side != SideBuy && side != SideSell {
		return OrderRequest{}, fmt.Errorf("unsupported side %q (want buy or sell)", req.Side)
	}
	if !isFinitePositive(req.Quantity) {
		return OrderRequest{}, errors.New("quantity must be positive and finite")
	}
	if req.EntryPrice != 0 && !isFinitePositive(req.EntryPrice) {
		return OrderRequest{}, errors.New("entryPrice must be positive and finite")
	}
	if req.StopPrice != 0 && !isFinitePositive(req.StopPrice) {
		return OrderRequest{}, errors.New("stopPrice must be positive and finite")
	}
	if req.TargetPrice != 0 && !isFinitePositive(req.TargetPrice) {
		return OrderRequest{}, errors.New("targetPrice must be positive and finite")
	}
	if req.TrailPercent != 0 && (math.IsNaN(req.TrailPercent) || math.IsInf(req.TrailPercent, 0) || req.TrailPercent < 0.1 || req.TrailPercent > 50.0) {
		return OrderRequest{}, errors.New("trailPercent must be between 0.1 and 50.0")
	}
	var normTPLegs []TakeProfitLeg
	if len(req.TakeProfitLegs) > 0 {
		if len(req.TakeProfitLegs) > 4 {
			return OrderRequest{}, errors.New("takeProfitLegs supports at most 4 targets")
		}
		var sumPct float64
		normTPLegs = make([]TakeProfitLeg, 0, len(req.TakeProfitLegs))
		for i, leg := range req.TakeProfitLegs {
			if !isFinitePositive(leg.Price) {
				return OrderRequest{}, fmt.Errorf("takeProfitLegs[%d].price must be positive and finite", i)
			}
			if !isFinitePositive(leg.SizePct) || leg.SizePct > 100.0 {
				return OrderRequest{}, fmt.Errorf("takeProfitLegs[%d].sizePct must be between 0 and 100", i)
			}
			sumPct += leg.SizePct
			normTPLegs = append(normTPLegs, TakeProfitLeg{
				Price:   leg.Price,
				SizePct: math.Round(leg.SizePct*100) / 100,
			})
		}
		if sumPct > 100.05 {
			return OrderRequest{}, fmt.Errorf("takeProfitLegs total sizePct (%.2f%%) cannot exceed 100%%", sumPct)
		}
		sort.SliceStable(normTPLegs, func(i, j int) bool {
			if side == SideSell {
				return normTPLegs[i].Price > normTPLegs[j].Price
			}
			return normTPLegs[i].Price < normTPLegs[j].Price
		})
	}

	accountID := strings.TrimSpace(req.AccountID)
	if accountID == "" {
		accountID = ExecutionModePaper
	}
	execMode := strings.ToLower(strings.TrimSpace(req.ExecutionMode))
	if execMode == "" {
		if accountID == ExecutionModePaper {
			execMode = ExecutionModePaper
		} else {
			execMode = ExecutionModeLive
		}
	}
	if execMode != ExecutionModePaper && execMode != ExecutionModeLive {
		return OrderRequest{}, fmt.Errorf("unsupported executionMode %q", req.ExecutionMode)
	}
	source := strings.ToLower(strings.TrimSpace(req.Source))
	if source == "" {
		source = SourceTrade
	}
	tif := strings.ToLower(strings.TrimSpace(req.TimeInForce))
	if tif != "" && tif != "gtc" && tif != "ioc" && tif != "fok" && tif != "alo" {
		return OrderRequest{}, fmt.Errorf("unsupported timeInForce %q (want gtc, ioc, fok, or alo)", req.TimeInForce)
	}
	model := strings.ToLower(strings.TrimSpace(req.PaperModel))
	if model != "" && (execMode != ExecutionModePaper || model != "standard" && model != "depth") {
		return OrderRequest{}, errors.New("invalid Paper simulation model")
	}
	if req.PaperDelayMS < 0 || req.PaperDelayMS > 3000 || !isFiniteNonNeg(req.PaperAheadQty) || model != "depth" && (req.PaperDelayMS != 0 || req.PaperAheadQty != 0) {
		return OrderRequest{}, errors.New("invalid Paper depth assumptions")
	}
	if model == "depth" {
		switch venue {
		case marketdata.VenueHyperliquid, marketdata.VenueHyperliquidTestnet, marketdata.VenueLighter, marketdata.VenueLighterTestnet:
		default:
			return OrderRequest{}, errors.New("depth Paper requires a supported order book")
		}
		if accountID != ExecutionModePaper || req.MarketVenue != "" && !strings.EqualFold(req.MarketVenue, venue) {
			return OrderRequest{}, errors.New("depth market and paper account mismatch")
		}
		if strategy == StrategyMarket && tif == "" {
			tif = "ioc"
		}
		if (strategy != StrategyMarket && strategy != StrategyLimit) || (tif != "ioc" && tif != "fok") || strategy == StrategyLimit && !isFinitePositive(req.EntryPrice) {
			return OrderRequest{}, errors.New("depth Paper supports market and immediate IOC or FOK limits only")
		}
	}
	marginMode := strings.ToLower(strings.TrimSpace(req.MarginMode))
	if marginMode != "" && marginMode != "isolated" && marginMode != "cross" {
		return OrderRequest{}, fmt.Errorf("unsupported marginMode %q (want isolated or cross)", req.MarginMode)
	}
	if req.Leverage > 100 {
		return OrderRequest{}, fmt.Errorf("leverage %dx exceeds ceiling (1..100)", req.Leverage)
	}
	tpsl := strings.ToLower(strings.TrimSpace(req.TPSL))
	if tpsl != "" && tpsl != "tp" && tpsl != "sl" {
		return OrderRequest{}, fmt.Errorf("unsupported tpsl %q (want tp or sl)", req.TPSL)
	}
	if req.TriggerPrice != 0 && !isFinitePositive(req.TriggerPrice) {
		return OrderRequest{}, errors.New("triggerPrice must be positive and finite")
	}
	if (strategy == StrategyMarket || strategy == StrategyLimit) && (tpsl != "") != (req.TriggerPrice > 0) {
		return OrderRequest{}, errors.New("triggerPrice and tpsl must be specified together")
	}
	grouping := strings.TrimSpace(req.Grouping)
	switch strings.ToLower(grouping) {
	case "", "na":
		if grouping != "" {
			grouping = "na"
		}
	case "normaltpsl":
		grouping = "normalTpsl"
	case "positiontpsl":
		grouping = "positionTpsl"
	default:
		return OrderRequest{}, fmt.Errorf("unsupported grouping %q", req.Grouping)
	}

	out := OrderRequest{
		ExpectedNetwork:   req.ExpectedNetwork,
		CancelAfterMinute: req.CancelAfterMinute,
		ExpectedPolicy:    req.ExpectedPolicy,
		TaskMaxUSD:        req.TaskMaxUSD,
		TaskLossUSD:       req.TaskLossUSD,
		Venue:             venue,
		MarketVenue:       strings.ToLower(strings.TrimSpace(req.MarketVenue)),
		Symbol:            symbol,
		Interval:          iv,
		Mode:              mode,
		Strategy:          strategy,
		Side:              side,
		Quantity:          req.Quantity,
		AccountID:         accountID,
		ExecutionMode:     execMode, PaperModel: model, PaperDelayMS: req.PaperDelayMS, PaperAheadQty: req.PaperAheadQty, IntentID: req.IntentID,
		Source:          source,
		BotID:           strings.TrimSpace(req.BotID),
		AgentID:         strings.TrimSpace(req.AgentID),
		EntryPrice:      req.EntryPrice,
		StopPrice:       req.StopPrice,
		TargetPrice:     req.TargetPrice,
		TakeProfitLegs:  normTPLegs,
		BreakevenOnTP1:  req.BreakevenOnTP1,
		ChaseOffsetBps:  req.ChaseOffsetBps,
		ChaseMaxPrice:   req.ChaseMaxPrice,
		ClipSize:        req.ClipSize,
		TrailPercent:    req.TrailPercent,
		Leverage:        req.Leverage,
		TimeInForce:     tif,
		ReduceOnly:      req.ReduceOnly,
		MarginMode:      marginMode,
		TriggerPrice:    req.TriggerPrice,
		TriggerIsMarket: req.TriggerIsMarket,
		TPSL:            tpsl,
		Grouping:        grouping,
		VaultAddress:    strings.TrimSpace(req.VaultAddress),
		PrepareID:       strings.TrimSpace(req.PrepareID),
		StoryID:         strings.TrimSpace(req.StoryID),
		ClusterKey:      strings.TrimSpace(req.ClusterKey),
		AgentNote:       strings.TrimSpace(req.AgentNote),
	}
	if len(out.StoryID) > 96 {
		out.StoryID = out.StoryID[:96]
	}
	if len(out.ClusterKey) > 96 {
		out.ClusterKey = out.ClusterKey[:96]
	}
	if len(out.AgentNote) > 240 {
		out.AgentNote = out.AgentNote[:240]
	}

	switch strategy {
	case StrategyLimit:
		if !isFinitePositive(out.EntryPrice) {
			return OrderRequest{}, errors.New("limit strategy requires positive entryPrice")
		}
	case StrategyBracket:
		hasTarget := isFinitePositive(out.TargetPrice) || len(out.TakeProfitLegs) > 0
		if !isFinitePositive(out.StopPrice) || !hasTarget {
			return OrderRequest{}, errors.New("bracket strategy requires positive stopPrice and targetPrice (or takeProfitLegs)")
		}
		effTarget := out.TargetPrice
		if effTarget <= 0 && len(out.TakeProfitLegs) > 0 {
			effTarget = out.TakeProfitLegs[0].Price
		}
		if out.EntryPrice > 0 {
			if err := validateBracketPrices(out.Side, out.EntryPrice, out.StopPrice, effTarget); err != nil {
				return OrderRequest{}, err
			}
			for _, leg := range out.TakeProfitLegs {
				if err := validateBracketPrices(out.Side, out.EntryPrice, out.StopPrice, leg.Price); err != nil {
					return OrderRequest{}, err
				}
			}
		}
	case StrategyTrailingATR:
		mult := req.ATRMultiplier
		if mult == 0 {
			mult = 2.0
		}
		if math.IsNaN(mult) || math.IsInf(mult, 0) || mult < 0.5 || mult > 10.0 {
			return OrderRequest{}, errors.New("atrMultiplier must be between 0.5 and 10.0")
		}
		out.ATRMultiplier = mult
	case StrategyGrid:
		if !isFinitePositive(req.GridLower) || !isFinitePositive(req.GridUpper) || req.GridUpper <= req.GridLower {
			return OrderRequest{}, errors.New("grid strategy requires finite positive gridLower < gridUpper")
		}
		levels := req.GridLevels
		if levels == 0 {
			levels = 5
		}
		if levels < 2 || levels > 20 {
			return OrderRequest{}, errors.New("gridLevels must be between 2 and 20")
		}
		out.GridLower = req.GridLower
		out.GridUpper = req.GridUpper
		out.GridLevels = levels
	case StrategyDCA, StrategyTWAP:
		slices := req.Slices
		if slices == 0 {
			slices = 4
		}
		if slices < 2 || slices > 50 {
			return OrderRequest{}, errors.New("slices must be between 2 and 50")
		}
		ivSec := req.IntervalSeconds
		if ivSec == 0 {
			ivSec = 300
		}
		if ivSec < 5 || ivSec > 86400 {
			return OrderRequest{}, errors.New("intervalSeconds must be between 5 and 86400")
		}
		out.Slices = slices
		out.IntervalSeconds = ivSec
	case StrategyStopMarket:
		if !isFinitePositive(out.TriggerPrice) {
			return OrderRequest{}, errors.New("stop_market strategy requires positive triggerPrice")
		}
	case StrategyStopLimit:
		if !isFinitePositive(out.TriggerPrice) || !isFinitePositive(out.EntryPrice) {
			return OrderRequest{}, errors.New("stop_limit strategy requires positive triggerPrice and entryPrice")
		}
	case StrategyOCO:
		if !isFinitePositive(out.StopPrice) || !isFinitePositive(out.TargetPrice) || out.StopPrice == out.TargetPrice {
			return OrderRequest{}, errors.New("oco strategy requires distinct positive stopPrice and targetPrice")
		}
	case StrategyScaled:
		if !isFinitePositive(req.GridLower) || !isFinitePositive(req.GridUpper) || req.GridUpper <= req.GridLower {
			return OrderRequest{}, errors.New("scaled strategy requires finite positive gridLower < gridUpper")
		}
		levels := req.GridLevels
		if levels == 0 {
			levels = 4
		}
		if levels < 2 || levels > 20 {
			return OrderRequest{}, errors.New("gridLevels must be between 2 and 20")
		}
		out.GridLower = req.GridLower
		out.GridUpper = req.GridUpper
		out.GridLevels = levels
	case StrategyTrailingPct:
		tp := req.TrailPercent
		if tp == 0 {
			tp = 2.0
		}
		if math.IsNaN(tp) || math.IsInf(tp, 0) || tp < 0.1 || tp > 50.0 {
			return OrderRequest{}, errors.New("trailPercent must be between 0.1 and 50.0")
		}
		out.TrailPercent = tp
	case StrategyChaseLimit:
		offBps := req.ChaseOffsetBps
		if math.IsNaN(offBps) || math.IsInf(offBps, 0) || offBps < 0 || offBps > 200 {
			return OrderRequest{}, errors.New("chaseOffsetBps must be between 0 and 200")
		}
		if offBps == 0 {
			offBps = 1.0
		}
		if req.ChaseMaxPrice != 0 && !isFinitePositive(req.ChaseMaxPrice) {
			return OrderRequest{}, errors.New("chaseMaxPrice must be positive and finite")
		}
		out.ChaseOffsetBps = offBps
		out.ChaseMaxPrice = req.ChaseMaxPrice
		if out.TimeInForce == "" {
			out.TimeInForce = "alo"
		}
	case StrategyIceberg:
		if !isFinitePositive(out.EntryPrice) {
			return OrderRequest{}, errors.New("iceberg strategy requires positive entryPrice")
		}
		clipSz := req.ClipSize
		slices := req.Slices
		if clipSz != 0 {
			if !isFinitePositive(clipSz) {
				return OrderRequest{}, errors.New("clipSize must be positive and finite")
			}
			if clipSz >= out.Quantity {
				return OrderRequest{}, errors.New("clipSize must be smaller than total quantity")
			}
			slices = int(math.Ceil(out.Quantity / clipSz))
			if slices < 2 {
				slices = 2
			}
			if slices > 50 {
				return OrderRequest{}, errors.New("iceberg clips exceed maximum 50 slices; increase clipSize")
			}
		} else {
			if slices == 0 {
				slices = 5
			}
			if slices < 2 || slices > 50 {
				return OrderRequest{}, errors.New("iceberg slices must be between 2 and 50")
			}
			clipSz = out.Quantity / float64(slices)
		}
		out.ClipSize = clipSz
		out.Slices = slices
		if out.TimeInForce == "" {
			out.TimeInForce = "gtc"
		}
	}
	return out, nil
}

func validateBracketPrices(side string, entry, stop, target float64) error {
	if side == SideBuy {
		if !(stop < entry && entry < target) {
			return errors.New("buy bracket requires stopPrice < entryPrice < targetPrice")
		}
		return nil
	}
	if !(target < entry && entry < stop) {
		return errors.New("sell bracket requires targetPrice < entryPrice < stopPrice")
	}
	return nil
}

// ComputeATR14 computes average true range over up to the last 14 candle intervals.
func ComputeATR14(candles []marketdata.Candle) (float64, bool) {
	if len(candles) < 2 {
		return 0, false
	}
	start := 1
	if len(candles) > 15 {
		start = len(candles) - 14
	}
	var sum float64
	count := 0
	for i := start; i < len(candles); i++ {
		cur := candles[i]
		prev := candles[i-1]
		tr1 := cur.High - cur.Low
		tr2 := math.Abs(cur.High - prev.Close)
		tr3 := math.Abs(cur.Low - prev.Close)
		tr := math.Max(tr1, math.Max(tr2, tr3))
		if math.IsNaN(tr) || math.IsInf(tr, 0) || tr < 0 {
			continue
		}
		sum += tr
		count++
	}
	if count == 0 {
		return 0, false
	}
	atr := sum / float64(count)
	if !isFinitePositive(atr) {
		return 0, false
	}
	return atr, true
}

func newPlanID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "tr-" + hex.EncodeToString(b[:]), nil
}

func isFinitePositive(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func isFiniteNonNeg(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

// ValidWalletActor keeps owner, scheduled and agent identities disjoint.
func (q OrderRequest) ValidWalletActor() bool {
	switch q.Mode {
	case ModeBot:
		return strings.TrimSpace(q.BotID) != "" && q.BotID == strings.TrimSpace(q.BotID) && q.AgentID == "" && q.Source != SourceAIAgent
	case ModeAIAgent:
		return strings.TrimSpace(q.AgentID) != "" && q.AgentID == strings.TrimSpace(q.AgentID) && q.BotID == "" && q.Source != SourceBot
	case "", ModeManual, ModeSemiAuto:
		return q.BotID == "" && q.AgentID == "" && q.Source != SourceAIAgent && q.Source != SourceBot
	}
	return false
}
