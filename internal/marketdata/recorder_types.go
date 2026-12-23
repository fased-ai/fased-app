package marketdata

import (
	"fmt"
	"strings"
)

// RecorderTarget identifies a single venue/symbol pair captured by the 24/7 local recorder.
type RecorderTarget struct {
	Venue  string `json:"venue"`
	Symbol string `json:"symbol"`
	Base   string `json:"base,omitempty"`
}

// RecorderConfig configures the opt-in 24/7 local SQLite Market Data Recorder.
// Zero-by-default: Enabled is always false until the owner explicitly activates it.
type RecorderConfig struct {
	Enabled             bool             `json:"enabled"`
	Symbols             []RecorderTarget `json:"symbols"`
	SnapshotIntervalSec int              `json:"snapshotIntervalSec"`
	RetentionDays       int              `json:"retentionDays"`
	MaxDiskMB           int              `json:"maxDiskMb"`
	RecordTrades        bool             `json:"recordTrades"`
	RecordOrderbook     bool             `json:"recordOrderbook"`
	RecordDerivatives   bool             `json:"recordDerivatives"`
	RecordLiquidations  bool             `json:"recordLiquidations"`
	UpdatedAt           int64            `json:"updatedAt,omitempty"`
}

// DefaultRecorderConfig returns the safe zero-by-default configuration.
func DefaultRecorderConfig() RecorderConfig {
	return RecorderConfig{
		Enabled: false,
		Symbols: []RecorderTarget{
			{Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC"},
			{Venue: VenueHyperliquid, Symbol: "ETH", Base: "ETH"},
			{Venue: VenueHyperliquid, Symbol: "SOL", Base: "SOL"},
			{Venue: VenueBybit, Symbol: "BTCUSDT", Base: "BTC"},
		},
		SnapshotIntervalSec: 5,
		RetentionDays:       14,
		MaxDiskMB:           512,
		RecordTrades:        true,
		RecordOrderbook:     true,
		RecordDerivatives:   true,
		RecordLiquidations:  true,
	}
}

// NormalizeRecorderConfig clamps limits and validates venue/symbol pairs.
func NormalizeRecorderConfig(in RecorderConfig) (RecorderConfig, error) {
	out := in
	if out.SnapshotIntervalSec <= 0 {
		out.SnapshotIntervalSec = 5
	}
	if out.SnapshotIntervalSec < 1 {
		out.SnapshotIntervalSec = 1
	}
	if out.SnapshotIntervalSec > 300 {
		out.SnapshotIntervalSec = 300
	}
	if out.RetentionDays <= 0 {
		out.RetentionDays = 14
	}
	if out.RetentionDays > 365 {
		out.RetentionDays = 365
	}
	if out.MaxDiskMB <= 0 {
		out.MaxDiskMB = 512
	}
	if out.MaxDiskMB < 16 {
		out.MaxDiskMB = 16
	}
	if out.MaxDiskMB > 32768 {
		out.MaxDiskMB = 32768
	}
	if len(out.Symbols) > 32 {
		return out, fmt.Errorf("recorder supports at most 32 symbols")
	}
	seen := make(map[string]bool, len(out.Symbols))
	clean := make([]RecorderTarget, 0, len(out.Symbols))
	for _, t := range out.Symbols {
		v, err := NormalizeVenue(t.Venue)
		if err != nil {
			return out, err
		}
		sym, err := NormalizeSymbol(t.Symbol)
		if err != nil {
			return out, err
		}
		base := NormalizeBaseAsset(firstNonEmptyStr(t.Base, sym))
		key := v + ":" + venueQuerySymbol(v, sym)
		if seen[key] {
			continue
		}
		seen[key] = true
		clean = append(clean, RecorderTarget{Venue: v, Symbol: sym, Base: base})
	}
	out.Symbols = clean
	return out, nil
}

// NormalizeBaseAsset extracts a canonical uppercase base ticker (BTC, ETH, SOL, etc.).
func NormalizeBaseAsset(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return "BTC"
	}
	for _, sep := range []string{"-", "/", "_"} {
		if idx := strings.Index(s, sep); idx > 0 {
			s = s[:idx]
		}
	}
	for _, suf := range []string{"USDT", "USDC", "USD", "PERP"} {
		if len(s) > len(suf) && strings.HasSuffix(s, suf) {
			s = strings.TrimSuffix(s, suf)
			break
		}
	}
	if s == "XBT" {
		return "BTC"
	}
	if len(s) > 12 {
		s = s[:12]
	}
	return s
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// RecorderStatus reports runtime state, row totals, and disk usage of the local SQLite recorder.
type RecorderStatus struct {
	Gaps              []RecordingGap `json:"gaps,omitempty"`
	Enabled           bool           `json:"enabled"`
	Running           bool           `json:"running"`
	StartedAt         int64          `json:"startedAt,omitempty"`
	TrackedSymbols    int            `json:"trackedSymbols"`
	PartitionsCount   int            `json:"partitionsCount"`
	DiskUsageBytes    int64          `json:"diskUsageBytes"`
	TotalTrades       int64          `json:"totalTrades"`
	TotalSnapshots    int64          `json:"totalSnapshots"`
	TotalDerivatives  int64          `json:"totalDerivatives"`
	TotalLiquidations int64          `json:"totalLiquidations"`
	LastFlushAt       int64          `json:"lastFlushAt,omitempty"`
	LastPruneAt       int64          `json:"lastPruneAt,omitempty"`
	LastError         string         `json:"lastError,omitempty"`
	Config            RecorderConfig `json:"config"`
}

// RecordedTrade represents a single recorded trade persisted in daily SQLite partitions.
type RecordedTrade struct {
	AvailableAtMs int64   `json:"availableAtMs,omitempty"` // First receipt. Zero means legacy timing is unknown.
	Venue         string  `json:"venue"`
	Symbol        string  `json:"symbol"`
	Base          string  `json:"base"`
	TimeMs        int64   `json:"timeMs"`
	TradeID       string  `json:"tradeId"`
	Price         float64 `json:"price"`
	Size          float64 `json:"size"`
	NotionalUSD   float64 `json:"notionalUsd"`
	Side          string  `json:"side"`
}

// DerivativeSnapshot captures perpetual funding rate, mark/index price, and USD open interest.
type DerivativeSnapshot struct {
	Venue           string  `json:"venue"`
	Symbol          string  `json:"symbol"`
	Base            string  `json:"base"`
	Time            int64   `json:"time"` // Unix seconds
	MarkPrice       float64 `json:"markPrice"`
	IndexPrice      float64 `json:"indexPrice"`
	FundingRate     float64 `json:"fundingRate"` // 8h-equivalent decimal (e.g. 0.0001 = 0.01%)
	NextFundingAt   int64   `json:"nextFundingAt,omitempty"`
	OpenInterestUSD float64 `json:"openInterestUsd"`
	Volume24hUSD    float64 `json:"volume24hUsd"`
	Status          string  `json:"status"` // ok | geoblocked | degraded
	AvailableAtMs   int64   `json:"availableAtMs,omitempty"`
}

// LiquidationEvent captures a forced liquidation print from a derivatives venue.
type LiquidationEvent struct {
	ID            string  `json:"id"`
	Venue         string  `json:"venue"`
	Symbol        string  `json:"symbol"`
	Base          string  `json:"base"`
	Time          int64   `json:"time"` // Unix milliseconds
	Side          string  `json:"side"` // "long" (forced sell) | "short" (forced buy)
	Price         float64 `json:"price"`
	Size          float64 `json:"size"`
	NotionalUSD   float64 `json:"notionalUsd"`
	AvailableAtMs int64   `json:"availableAtMs,omitempty"`
}

// VenueCompositeLeg holds one venue's normalized USD contribution inside a cross-exchange composite.
type VenueCompositeLeg struct {
	Venue           string  `json:"venue"`
	Symbol          string  `json:"symbol"`
	MarketType      string  `json:"marketType,omitempty"` // "perp" | "spot"
	Status          string  `json:"status"`               // ok | geoblocked | unavailable
	MarkPrice       float64 `json:"markPrice"`
	IndexPrice      float64 `json:"indexPrice,omitempty"`
	BasisBps        float64 `json:"basisBps,omitempty"`
	FundingRate     float64 `json:"fundingRate"`
	OpenInterestUSD float64 `json:"openInterestUsd"`
	Volume24hUSD    float64 `json:"volume24hUsd"`
	BuyUSD          float64 `json:"buyUsd"`
	SellUSD         float64 `json:"sellUsd"`
	CVDUSD          float64 `json:"cvdUsd"`
	LongLiqUSD      float64 `json:"longLiqUsd"`
	ShortLiqUSD     float64 `json:"shortLiqUsd"`
	UpdatedAt       int64   `json:"updatedAt"`
}

// CompositePoint is one historical bar in the synchronized Composite Flow chart sub-pane.
type CompositePoint struct {
	Time                  int64   `json:"time"` // Unix seconds
	CVDUSD                float64 `json:"cvdUsd"`
	SpotCVDUSD            float64 `json:"spotCvdUsd,omitempty"`
	PerpCVDUSD            float64 `json:"perpCvdUsd,omitempty"`
	SpotPerpDivergenceUSD float64 `json:"spotPerpDivergenceUsd,omitempty"`
	DeltaUSD              float64 `json:"deltaUsd"`
	OpenInterestUSD       float64 `json:"openInterestUsd"`
	OIDeltaUSD            float64 `json:"oiDeltaUsd,omitempty"`
	OIDeltaPct            float64 `json:"oiDeltaPct,omitempty"`
	FundingRate           float64 `json:"fundingRate"`
	BasisBps              float64 `json:"basisBps,omitempty"`
	AnnualizedBasisPct    float64 `json:"annualizedBasisPct,omitempty"`
	LongLiqUSD            float64 `json:"longLiqUsd"`
	ShortLiqUSD           float64 `json:"shortLiqUsd"`
}

// CompositeSnapshot sums USD-normalized CVD, Spot vs Perp CVD, OI-weighted funding, OI, basis, and liquidations across venues.
type CompositeSnapshot struct {
	Base                  string              `json:"base"`
	WindowSec             int64               `json:"windowSec"`
	UpdatedAt             int64               `json:"updatedAt"`
	Venues                []VenueCompositeLeg `json:"venues"`
	ActiveVenues          int                 `json:"activeVenues"`
	TotalBuyUSD           float64             `json:"totalBuyUsd"`
	TotalSellUSD          float64             `json:"totalSellUsd"`
	CompositeCVDUSD       float64             `json:"compositeCvdUsd"`
	SpotCVDUSD            float64             `json:"spotCvdUsd"`
	PerpCVDUSD            float64             `json:"perpCvdUsd"`
	SpotPerpDivergenceUSD float64             `json:"spotPerpDivergenceUsd"`
	FundingWeighted       float64             `json:"fundingWeighted"`
	SpotReferencePrice    float64             `json:"spotReferencePrice,omitempty"`
	PerpReferencePrice    float64             `json:"perpReferencePrice,omitempty"`
	BasisBps              float64             `json:"basisBps,omitempty"`
	AnnualizedBasisPct    float64             `json:"annualizedBasisPct,omitempty"`
	TotalOIUSD            float64             `json:"totalOiUsd"`
	OIDeltaUSD            float64             `json:"oiDeltaUsd,omitempty"`
	OIDeltaPct            float64             `json:"oiDeltaPct,omitempty"`
	LongLiqUSD            float64             `json:"longLiqUsd"`
	ShortLiqUSD           float64             `json:"shortLiqUsd"`
	TotalLiqUSD           float64             `json:"totalLiqUsd"`
	History               []CompositePoint    `json:"history"`
	Source                string              `json:"source"`
	Fixture               bool                `json:"fixture,omitempty"`
}

// HeatmapLevel is one price-bin liquidity cell inside a time slice.
type HeatmapLevel struct {
	Price       float64 `json:"price"`
	BidUSD      float64 `json:"bidUsd"`
	AskUSD      float64 `json:"askUsd"`
	NotionalUSD float64 `json:"notionalUsd"`
	Side        string  `json:"side"` // "bid" | "ask"
}

// HeatmapSlice captures L2 resting liquidity at a point in time.
type HeatmapSlice struct {
	TimeMs        int64          `json:"timeMs"`
	AvailableAtMs int64          `json:"availableAtMs"`
	Source        string         `json:"source,omitempty"`
	Quality       string         `json:"quality,omitempty"`
	Sequence      int64          `json:"sequence,omitempty"`
	Fixture       bool           `json:"fixture,omitempty"`
	Time          int64          `json:"time"` // Unix seconds
	Mid           float64        `json:"mid"`
	Levels        []HeatmapLevel `json:"levels"`
}

// OrderbookHeatmap is rendered by HeatmapPrimitive directly behind candles on #trade.
type OrderbookHeatmap struct {
	Venue          string         `json:"venue"`
	Symbol         string         `json:"symbol"`
	From           int64          `json:"from"`
	To             int64          `json:"to"`
	StepSize       float64        `json:"stepSize"`
	MaxNotionalUSD float64        `json:"maxNotionalUsd"`
	Slices         []HeatmapSlice `json:"slices"`
	Source         string         `json:"source"`
	Fixture        bool           `json:"fixture,omitempty"`
	UpdatedAt      int64          `json:"updatedAt"`
}

// TPOBracket represents one horizontal price row inside a TPO Market Profile.
type TPOBracket struct {
	Price         float64  `json:"price"`
	Letters       string   `json:"letters"`
	Count         int      `json:"count"`
	Volume        float64  `json:"volume"`
	InValueArea   bool     `json:"inValueArea"`
	IsPOC         bool     `json:"isPoc"`
	IsSinglePrint bool     `json:"isSinglePrint"`
	Periods       []string `json:"periods,omitempty"`
}

// TPOSessionProfile summarizes a 30-minute Market Profile (POC, VAH, VAL, IBH, IBL, single prints).
type TPOSessionProfile struct {
	Venue        string       `json:"venue"`
	Symbol       string       `json:"symbol"`
	Interval     string       `json:"interval"`
	StartTime    int64        `json:"startTime"`
	EndTime      int64        `json:"endTime"`
	StepSize     float64      `json:"stepSize"`
	POC          float64      `json:"poc"`
	VAH          float64      `json:"vah"`
	VAL          float64      `json:"val"`
	IBH          float64      `json:"ibh"`
	IBL          float64      `json:"ibl"`
	TotalTPOs    int          `json:"totalTpos"`
	SinglePrints []float64    `json:"singlePrints"`
	Rows         []TPOBracket `json:"rows"`
	Source       string       `json:"source"`
	Fixture      bool         `json:"fixture,omitempty"`
	UpdatedAt    int64        `json:"updatedAt"`
}

// MarketPointsQuery parameterizes the unified GET /api/v1/market/points endpoint.
type MarketPointsQuery struct {
	Dataset  string `json:"dataset"` // candles | trades | orderbook | funding | oi | liquidations | composite
	Venue    string `json:"venue,omitempty"`
	Symbol   string `json:"symbol,omitempty"`
	Base     string `json:"base,omitempty"`
	Interval string `json:"interval,omitempty"`
	From     int64  `json:"from,omitempty"`
	To       int64  `json:"to,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Format   string `json:"format,omitempty"` // json | ndjson | csv
}

// MarketPoint is a normalized tabular point returned by /api/v1/market/points.
type MarketPoint struct {
	Time      int64          `json:"time"`
	Dataset   string         `json:"dataset"`
	Venue     string         `json:"venue"`
	Symbol    string         `json:"symbol"`
	Price     float64        `json:"price,omitempty"`
	Value     float64        `json:"value,omitempty"`
	Secondary float64        `json:"secondary,omitempty"`
	Side      string         `json:"side,omitempty"`
	Meta      map[string]any `json:"meta,omitempty"`
}

// MarketPointsResponse wraps unified market points returned by /api/v1/market/points.
type MarketPointsResponse struct {
	Quality   string        `json:"quality,omitempty"`
	Dataset   string        `json:"dataset"`
	Venue     string        `json:"venue,omitempty"`
	Symbol    string        `json:"symbol,omitempty"`
	Base      string        `json:"base,omitempty"`
	Interval  string        `json:"interval,omitempty"`
	Count     int           `json:"count"`
	Points    []MarketPoint `json:"points"`
	Source    string        `json:"source"`
	Fixture   bool          `json:"fixture,omitempty"`
	UpdatedAt int64         `json:"updatedAt"`
}

// RecordingGap is a bounded summary of observed interruptions per UTC day.
// The first and last reports do not imply an exact number of lost events.
type RecordingGap struct {
	Venue  string `json:"venue"`
	Symbol string `json:"symbol"`
	Stream string `json:"stream"`
	Reason string `json:"reason"`
	First  int64  `json:"first"`
	Last   int64  `json:"last"`
}
