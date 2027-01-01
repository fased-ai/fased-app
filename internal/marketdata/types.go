package marketdata

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	VenueHyperliquid        = "hyperliquid"
	VenueHyperliquidTestnet = "hyperliquid_testnet"
	VenueBinance            = "binance"
	VenueBybit              = "bybit"
	VenueOKX                = "okx"
	VenueKraken             = "kraken"
	VenueCoinbase           = "coinbase"
	VenueBitstamp           = "bitstamp"
	VenueGemini             = "gemini"
	VenueDeribit            = "deribit"
	VenueSolana             = "solana"
	VenueAlpaca             = "alpaca"
	VenueFRED               = "fred"
	VenueSEC                = "sec"
	VenueLighter            = "lighter"
	VenueLighterTestnet     = "lighter_testnet"
	VenueYahoo              = "yahoo"
	VenueDEX                = "dex"
	VenueCustom             = "custom"
)

const (
	StyleStandard       = "standard"
	StyleHeikinAshi     = "heikin_ashi"
	StyleRenko          = "renko"
	StyleRange          = "range"
	StyleKagi           = "kagi"
	StylePointFigure    = "point_figure"
	StyleThreeLineBreak = "three_line_break"
	StyleTick           = "tick"
	StyleVolume         = "volume"
)

const (
	maxCandlesLimit      = 5000
	maxTransformedBars   = 10000
	maxWatchlistItems    = 64
	maxDrawingsPerSymbol = 64
	maxDrawingsTotal     = 512
	maxDrawingPoints     = 256
	maxDrawingMetaKeys   = 16
	maxDrawingMetaBytes  = 2048
	maxCustomFeeds       = 64
	maxCSVBytes          = 512 * 1024

	DrawingKindHLine          = "hline"
	DrawingKindTrendline      = "trendline"
	DrawingKindFib            = "fib"
	DrawingKindAVWAP          = "avwap"
	DrawingKindChannel        = "channel"
	DrawingKindLongRR         = "long_rr"
	DrawingKindShortRR        = "short_rr"
	DrawingKindAlertLine      = "alert_line"
	DrawingKindText           = "text"
	DrawingKindRect           = "rect"
	DrawingKindFixedRangeVP   = "frvp"
	DrawingKindRay            = "ray"
	DrawingKindExtendedLine   = "ext_line"
	DrawingKindInfoLine       = "info_line"
	DrawingKindHRay           = "hray"
	DrawingKindVLine          = "vline"
	DrawingKindCrossline      = "crossline"
	DrawingKindRegression     = "regression"
	DrawingKindPitchfork      = "pitchfork"
	DrawingKindFibExt         = "fib_ext"
	DrawingKindFibChannel     = "fib_channel"
	DrawingKindFibTime        = "fib_time"
	DrawingKindXABCD          = "xabcd"
	DrawingKindHeadShoulders  = "head_shoulders"
	DrawingKindWaveImpulse    = "wave_impulse"
	DrawingKindWaveCorrection = "wave_correction"
	DrawingKindBarsPattern    = "bars_pattern"
	DrawingKindBrush          = "brush"
	DrawingKindHighlighter    = "highlighter"
	DrawingKindArrow          = "arrow"
	DrawingKindArrowUp        = "arrow_up"
	DrawingKindArrowDown      = "arrow_down"
	DrawingKindRotatedRect    = "rot_rect"
	DrawingKindCircle         = "circle"
	DrawingKindEllipse        = "ellipse"
	DrawingKindTriangle       = "triangle"
	DrawingKindPath           = "path"
	DrawingKindCallout        = "callout"
	DrawingKindPriceLabel     = "price_label"
	DrawingKindPinNote        = "pin_note"
	DrawingKindStamp          = "stamp"
)

var (
	validIntervals = map[string]int64{
		"10s": 10,
		"1m":  60,
		"3m":  180,
		"5m":  300,
		"10m": 600,
		"15m": 900,
		"30m": 1800,
		"1h":  3600,
		"2h":  7200,
		"4h":  14400,
		"8h":  28800,
		"12h": 43200,
		"1d":  86400,
		"1w":  604800,
	}

	validStyles = map[string]bool{
		StyleStandard:       true,
		StyleHeikinAshi:     true,
		StyleRenko:          true,
		StyleRange:          true,
		StyleKagi:           true,
		StylePointFigure:    true,
		StyleThreeLineBreak: true,
		StyleTick:           true,
		StyleVolume:         true,
	}

	validVenues = map[string]bool{
		VenueHyperliquid:        true,
		VenueHyperliquidTestnet: true,
		VenueBinance:            true,
		VenueBybit:              true,
		VenueOKX:                true,
		VenueKraken:             true,
		VenueCoinbase:           true,
		VenueBitstamp:           true,
		VenueGemini:             true,
		VenueDeribit:            true,
		VenueSolana:             true,
		VenueAlpaca:             true,
		VenueFRED:               true,
		VenueSEC:                true,
		VenueLighter:            true,
		VenueLighterTestnet:     true,
		VenueYahoo:              true,
		VenueDEX:                true,
		VenueCustom:             true,
	}

	symbolPattern   = regexp.MustCompile(`^@?[A-Za-z0-9][A-Za-z0-9._:/-]{0,63}$`)
	seriesIDPattern = regexp.MustCompile(`^[A-Z0-9_]{1,32}$`)
	digitsPattern   = regexp.MustCompile(`^[0-9]{1,10}$`)
	idPattern       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// MarginBand gives the marginal maintenance rate above a USD threshold.
type MarginBand struct {
	From float64 `json:"from"`
	Rate float64 `json:"rate"`
}

// Instrument describes a tradeable asset or tracked feed on a venue.
type Instrument struct {
	Maintenance     []MarginBand `json:"maintenance,omitempty"`
	FundingKnown    bool         `json:"fundingKnown,omitempty"`
	Venue           string       `json:"venue"`
	Symbol          string       `json:"symbol"`
	CoinID          string       `json:"coinId,omitempty"`
	Base            string       `json:"base"`
	Quote           string       `json:"quote"`
	AssetClass      string       `json:"assetClass"`
	TickSize        float64      `json:"tickSize,omitempty"`
	LotSize         float64      `json:"lotSize,omitempty"`
	MaxLeverage     float64      `json:"maxLeverage,omitempty"`
	MarkPrice       float64      `json:"markPrice,omitempty"`
	OraclePrice     float64      `json:"oraclePrice,omitempty"`
	PrevDayPrice    float64      `json:"prevDayPrice,omitempty"`
	Change24hPct    float64      `json:"change24hPct,omitempty"`
	Volume24hUSD    float64      `json:"volume24hUsd,omitempty"`
	FundingRate     float64      `json:"fundingRate,omitempty"`
	OpenInterestUSD float64      `json:"openInterestUsd,omitempty"`
	SzDecimals      int          `json:"szDecimals,omitempty"`
	AssetIndex      int          `json:"assetIndex,omitempty"`
	IsSpot          bool         `json:"isSpot,omitempty"`
	OnlyIsolated    bool         `json:"onlyIsolated,omitempty"`
	Dex             string       `json:"dex,omitempty"`
	Category        string       `json:"category,omitempty"`
	IsHip3          bool         `json:"isHip3,omitempty"`
	Strict          bool         `json:"strict,omitempty"`
	Funding8hRate   float64      `json:"funding8hRate,omitempty"`
	UpdatedAt       int64        `json:"updatedAt"`
}

// Candle represents a single OHLCV or transformed price bar.
type Candle struct {
	// Time is the opening second. AvailableAt records a known publication
	// time. Historical bars without this field become usable at bar close.
	AvailableAt int64   `json:"availableAt,omitempty"`
	Time        int64   `json:"time"`
	Open        float64 `json:"open"`
	High        float64 `json:"high"`
	Low         float64 `json:"low"`
	Close       float64 `json:"close"`
	Volume      float64 `json:"volume"`
	BuyVolume   float64 `json:"buyVolume,omitempty"`
	SellVolume  float64 `json:"sellVolume,omitempty"`
	Trades      int64   `json:"trades,omitempty"`
}

// TransformOptions parameterizes candle transformations and tick/volume aggregation.
type TransformOptions struct {
	Style           string  `json:"style"`
	BrickSize       float64 `json:"brickSize,omitempty"`
	RangeSize       float64 `json:"rangeSize,omitempty"`
	Reversal        float64 `json:"reversal,omitempty"`
	BoxSize         float64 `json:"boxSize,omitempty"`
	LineBreakCount  int     `json:"lineBreakCount,omitempty"`
	TickCount       int     `json:"tickCount,omitempty"`
	VolumeThreshold float64 `json:"volumeThreshold,omitempty"`
}

// CandleQuery parameterizes extended candle queries including pagination, Solana pool selection,
// market-cap scaling, and OHLCV provider override.
type CandleQuery struct {
	trading  bool
	Venue    string
	Symbol   string
	Interval string
	Options  TransformOptions
	Limit    int
	FromSec  int64
	ToSec    int64
	Pool     string
	Mode     string // "" | "price" | "mcap"
	Provider string // "" | "auto" | "geckoterminal" | "birdeye" | "coingecko_pro" | "mobula"
}

// CandleSeries is returned by candle query endpoints and MCP tools.
type CandleSeries struct {
	Venue            string   `json:"venue"`
	Symbol           string   `json:"symbol"`
	Interval         string   `json:"interval"`
	Style            string   `json:"style"`
	Candles          []Candle `json:"candles"`
	Source           string   `json:"source"`
	Pool             string   `json:"pool,omitempty"`
	PoolDEX          string   `json:"poolDex,omitempty"`
	PoolLiquidityUSD float64  `json:"poolLiquidityUsd,omitempty"`
	Mode             string   `json:"mode,omitempty"`
	Supply           float64  `json:"supply,omitempty"`
	MarketCapUSD     float64  `json:"marketCapUsd,omitempty"`
	Provider         string   `json:"provider,omitempty"`
	RateLimited      bool     `json:"rateLimited,omitempty"`
	Warning          string   `json:"warning,omitempty"`
	Fixture          bool     `json:"fixture,omitempty"`
	UpdatedAt        int64    `json:"updatedAt"`
}

// TradeTick represents an individual public market trade.
type TradeTick struct {
	ID          string  `json:"id"`
	Time        int64   `json:"time"` // Unix milliseconds.
	Price       float64 `json:"price"`
	Size        float64 `json:"size"`
	Side        string  `json:"side"` // "buy", "sell", or unknown
	TxHash      string  `json:"txHash,omitempty"`
	Maker       string  `json:"maker,omitempty"`
	ValueUSD    float64 `json:"valueUsd,omitempty"`
	PoolAddress string  `json:"poolAddress,omitempty"`
}

// OrderBookLevel represents an aggregated price level on one side of the book.
type OrderBookLevel struct {
	Price float64 `json:"price"`
	Size  float64 `json:"size"`
	Total float64 `json:"total"`
}

// OrderBookSnapshot captures L2 bid/ask depth and derived top-of-book metrics.
type OrderBookSnapshot struct {
	// Local continuity check only. An incremental update cannot refresh
	// levels inherited from a snapshot preceding a known gap.
	streamSeedMs  int64
	AvailableAtMs int64            `json:"availableAtMs,omitempty"`
	Sequence      int64            `json:"sequence,omitempty"`
	Quality       string           `json:"quality,omitempty"`
	Venue         string           `json:"venue"`
	Symbol        string           `json:"symbol"`
	Time          int64            `json:"time"` // Unix milliseconds.
	Bids          []OrderBookLevel `json:"bids"`
	Asks          []OrderBookLevel `json:"asks"`
	Spread        float64          `json:"spread"`
	MidPrice      float64          `json:"midPrice"`
	Source        string           `json:"source"`
	Fixture       bool             `json:"fixture,omitempty"`
}

// AllMidsPayload carries a full snapshot or coalesced diff of mid prices for a venue.
type AllMidsPayload struct {
	Venue     string             `json:"venue"`
	Full      bool               `json:"full,omitempty"`
	Mids      map[string]float64 `json:"mids"`
	Timestamp int64              `json:"timestamp"`
}

// FootprintLevel aggregates bid/ask volume at a discrete price step within a bar.
type FootprintLevel struct {
	UnknownVol    float64 `json:"unknownVol,omitempty"`
	Price         float64 `json:"price"`
	BidVol        float64 `json:"bidVol"`
	AskVol        float64 `json:"askVol"`
	Delta         float64 `json:"delta"`
	TotalVol      float64 `json:"totalVol"`
	BuyImbalance  bool    `json:"buyImbalance,omitempty"`
	SellImbalance bool    `json:"sellImbalance,omitempty"`
}

// StackedImbalanceZone marks >= 3 consecutive diagonal buy or sell imbalances inside a footprint bar.
type StackedImbalanceZone struct {
	Side       string  `json:"side"` // "buy" | "sell"
	StartPrice float64 `json:"startPrice"`
	EndPrice   float64 `json:"endPrice"`
	Count      int     `json:"count"`
}

// FootprintBar holds orderflow footprint levels, delta/max/min delta, CVD, VPOC, Value Area, and imbalances.
type FootprintBar struct {
	Time              int64                  `json:"time"`
	Open              float64                `json:"open"`
	High              float64                `json:"high"`
	Low               float64                `json:"low"`
	Close             float64                `json:"close"`
	Volume            float64                `json:"volume"`
	CandleVolume      float64                `json:"candleVolume,omitempty"`
	Delta             float64                `json:"delta"`
	MaxDelta          float64                `json:"maxDelta"`
	MinDelta          float64                `json:"minDelta"`
	CVD               float64                `json:"cvd"`
	VPOC              float64                `json:"vpoc"`
	VAH               float64                `json:"vah"`
	VAL               float64                `json:"val"`
	UnfinishedHigh    bool                   `json:"unfinishedHigh,omitempty"`
	UnfinishedLow     bool                   `json:"unfinishedLow,omitempty"`
	StackedImbalances []StackedImbalanceZone `json:"stackedImbalances,omitempty"`
	SourceKind        string                 `json:"sourceKind,omitempty"`
	TickCoverage      float64                `json:"tickCoverage,omitempty"`
	Levels            []FootprintLevel       `json:"levels"`
}

// FootprintSeries wraps calculated footprint bars for a venue/symbol/interval.
type FootprintSeries struct {
	To        int64          `json:"to,omitempty"`
	Venue     string         `json:"venue"`
	Symbol    string         `json:"symbol"`
	Interval  string         `json:"interval"`
	StepSize  float64        `json:"stepSize"`
	Bars      []FootprintBar `json:"bars"`
	Source    string         `json:"source"`
	Fixture   bool           `json:"fixture,omitempty"`
	UpdatedAt int64          `json:"updatedAt"`
}

// MacroPoint represents a single macro observation from FRED.
type MacroPoint struct {
	SeriesID  string  `json:"seriesId"`
	Date      string  `json:"date"`
	Value     float64 `json:"value"`
	Source    string  `json:"source"`
	UpdatedAt int64   `json:"updatedAt"`
}

// SECFiling describes an indexed filing from SEC EDGAR submissions.
type SECFiling struct {
	CIK             string `json:"cik"`
	Company         string `json:"company"`
	Form            string `json:"form"`
	FilingDate      string `json:"filingDate"`
	AccessionNumber string `json:"accessionNumber"`
	PrimaryDocument string `json:"primaryDocument"`
	URL             string `json:"url"`
	Description     string `json:"description,omitempty"`
}

// CohortEntry captures a single public trader cohort row.
type CohortEntry struct {
	Address      string  `json:"address"`
	DisplayName  string  `json:"displayName,omitempty"`
	AccountValue float64 `json:"accountValue"`
	DayROI       float64 `json:"dayRoi"`
	WeekROI      float64 `json:"weekRoi"`
	MonthROI     float64 `json:"monthRoi"`
	AllTimeROI   float64 `json:"allTimeRoi"`
	Rank         int     `json:"rank"`
}

// CohortSnapshot summarizes top leaderboard cohorts for a window.
type CohortSnapshot struct {
	Venue     string        `json:"venue"`
	Window    string        `json:"window"`
	UpdatedAt int64         `json:"updatedAt"`
	Entries   []CohortEntry `json:"entries"`
	Source    string        `json:"source"`
	Fixture   bool          `json:"fixture,omitempty"`
}

// WatchlistItem identifies an entry on a saved user watchlist.
type WatchlistItem struct {
	Venue    string `json:"venue"`
	Symbol   string `json:"symbol"`
	Label    string `json:"label,omitempty"`
	Interval string `json:"interval,omitempty"`
	Style    string `json:"style,omitempty"`
	Section  string `json:"section,omitempty"`
}

// Watchlist persists a user's saved symbol collection with optional user-defined sections.
type Watchlist struct {
	CreateOnly bool            `json:"-"` // Refuse a concurrent insert at the destination.
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Sections   []string        `json:"sections,omitempty"`
	Items      []WatchlistItem `json:"items"`
	CreatedAt  int64           `json:"createdAt"`
	UpdatedAt  int64           `json:"updatedAt"`
}

// Event is pushed over the in-process Bus to SSE subscribers.
type Event struct {
	withheldTradeMs int64  // Recorder evidence only. Never expose a rejected tick as a payload.
	Delivery        uint64 `json:"-"`             // Per-subscription sequence, including skipped deliveries.
	Gap             bool   `json:"gap,omitempty"` // This subscriber lost earlier updates. Reload durable state.
	Type            string `json:"type"`
	Venue           string `json:"venue,omitempty"`
	Symbol          string `json:"symbol,omitempty"`
	Interval        string `json:"interval,omitempty"`
	Style           string `json:"style,omitempty"`
	Timestamp       int64  `json:"timestamp"`
	Payload         any    `json:"payload,omitempty"`
}

// Filter restricts Bus subscriptions when fields are non-empty.
type Filter struct {
	Venue    string
	Symbol   string
	Interval string
	Style    string
	Type     string
}

// NormalizeVenue validates and canonicalizes a supported market data venue name.
func NormalizeVenue(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if !validVenues[v] {
		return "", fmt.Errorf("unsupported market venue %q", raw)
	}
	return v, nil
}

// NormalizeSymbol validates a symbol/pair/token address without path traversal or query injection.
func NormalizeSymbol(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if !symbolPattern.MatchString(s) || strings.Contains(s, "..") {
		return "", fmt.Errorf("invalid symbol %q", raw)
	}
	return s, nil
}

// NormalizeInterval validates and canonicalizes a bar interval.
func NormalizeInterval(raw string) (string, error) {
	if strings.HasSuffix(strings.TrimSpace(raw), "M") {
		return "", fmt.Errorf("unsupported calendar-month interval %q", raw)
	}
	iv := strings.ToLower(strings.TrimSpace(raw))
	if iv == "" {
		return "1h", nil
	}
	if _, ok := validIntervals[iv]; !ok {
		return "", fmt.Errorf("unsupported interval %q", raw)
	}
	return iv, nil
}

// IntervalSeconds returns the duration of a normalized interval in seconds.
func IntervalSeconds(interval string) (int64, error) {
	iv, err := NormalizeInterval(interval)
	if err != nil {
		return 0, err
	}
	return validIntervals[iv], nil
}

// NormalizeStyle validates a candle rendering style.
func NormalizeStyle(raw string) (string, error) {
	st := strings.ToLower(strings.TrimSpace(raw))
	if st == "" {
		return StyleStandard, nil
	}
	if !validStyles[st] {
		return "", fmt.Errorf("unsupported candle style %q", raw)
	}
	return st, nil
}

// NormalizeCohortWindow validates and canonicalizes a leaderboard window.
func NormalizeCohortWindow(raw string) (string, error) {
	w := strings.ToLower(strings.TrimSpace(raw))
	switch w {
	case "", "week":
		return "week", nil
	case "day":
		return "day", nil
	case "month":
		return "month", nil
	case "alltime":
		return "allTime", nil
	default:
		return "", fmt.Errorf("unsupported cohort window %q", raw)
	}
}

// NormalizeSeriesID validates a FRED macro series identifier.
func NormalizeSeriesID(raw string) (string, error) {
	id := strings.ToUpper(strings.TrimSpace(raw))
	if !seriesIDPattern.MatchString(id) {
		return "", fmt.Errorf("invalid FRED series id %q", raw)
	}
	return id, nil
}

// NormalizeCIK validates and left-pads an SEC CIK to 10 digits.
func NormalizeCIK(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if !digitsPattern.MatchString(trimmed) {
		return "", fmt.Errorf("invalid SEC CIK %q", raw)
	}
	return fmt.Sprintf("%010s", trimmed), nil
}

// ValidateWatchlist sanitizes a Watchlist before persistence.
func ValidateWatchlist(w Watchlist) (Watchlist, error) {
	id := strings.TrimSpace(w.ID)
	if !idPattern.MatchString(id) {
		return Watchlist{}, errors.New("watchlist id must match [A-Za-z0-9._-] (1-64 chars)")
	}
	name := strings.TrimSpace(w.Name)
	if name == "" || len(name) > 80 {
		return Watchlist{}, errors.New("watchlist name must be 1-80 characters")
	}
	if len(w.Items) > maxWatchlistItems {
		return Watchlist{}, fmt.Errorf("watchlist exceeds %d items", maxWatchlistItems)
	}
	out := Watchlist{
		ID:        id,
		Name:      name,
		Items:     make([]WatchlistItem, 0, len(w.Items)),
		CreatedAt: w.CreatedAt,
		UpdatedAt: w.UpdatedAt,
	}
	if len(w.Sections) > 0 {
		seenSec := make(map[string]struct{}, len(w.Sections))
		for _, rawSec := range w.Sections {
			sec := strings.TrimSpace(rawSec)
			if sec == "" {
				continue
			}
			if len(sec) > 48 {
				sec = sec[:48]
			}
			low := strings.ToLower(sec)
			if _, ok := seenSec[low]; ok {
				continue
			}
			seenSec[low] = struct{}{}
			out.Sections = append(out.Sections, sec)
			if len(out.Sections) >= 24 {
				break
			}
		}
	}
	for _, it := range w.Items {
		v, err := NormalizeVenue(it.Venue)
		if err != nil {
			return Watchlist{}, err
		}
		sym, err := NormalizeSymbol(it.Symbol)
		if err != nil {
			return Watchlist{}, err
		}
		iv := it.Interval
		if iv != "" {
			iv, err = NormalizeInterval(iv)
			if err != nil {
				return Watchlist{}, err
			}
		} else {
			iv = "1h"
		}
		st := it.Style
		if st != "" {
			st, err = NormalizeStyle(st)
			if err != nil {
				return Watchlist{}, err
			}
		} else {
			st = StyleStandard
		}
		label := strings.TrimSpace(it.Label)
		if len(label) > 64 {
			label = label[:64]
		}
		sec := strings.TrimSpace(it.Section)
		if len(sec) > 48 {
			sec = sec[:48]
		}
		out.Items = append(out.Items, WatchlistItem{
			Venue:    v,
			Symbol:   sym,
			Label:    label,
			Interval: iv,
			Style:    st,
			Section:  sec,
		})
	}
	return out, nil
}

func isFinitePositive(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func isFiniteNonNeg(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

// DrawingPoint represents an anchor coordinate on a chart series.
type DrawingPoint struct {
	Time  int64   `json:"time"`
	Price float64 `json:"price"`
}

// ChartDrawing persists a user-drawn chart overlay, pattern, shape, or annotation.
type ChartDrawing struct {
	ID        string         `json:"id"`
	Venue     string         `json:"venue"`
	Symbol    string         `json:"symbol"`
	Interval  string         `json:"interval,omitempty"`
	Kind      string         `json:"kind"`
	P1        DrawingPoint   `json:"p1"`
	P2        *DrawingPoint  `json:"p2,omitempty"`
	P3        *DrawingPoint  `json:"p3,omitempty"`
	Points    []DrawingPoint `json:"points,omitempty"`
	Meta      map[string]any `json:"meta,omitempty"`
	Label     string         `json:"label,omitempty"`
	CreatedAt int64          `json:"createdAt"`
	UpdatedAt int64          `json:"updatedAt"`
}

func isValidDrawingPoint(pt DrawingPoint) bool {
	return pt.Time >= 0 && isFinitePositive(pt.Price)
}

func isValidMetaKey(k string) bool {
	if len(k) == 0 || len(k) > 32 {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

func sanitizeDrawingMeta(meta map[string]any) (map[string]any, error) {
	if len(meta) == 0 {
		return nil, nil
	}
	if len(meta) > maxDrawingMetaKeys {
		return nil, fmt.Errorf("drawing meta exceeds %d keys", maxDrawingMetaKeys)
	}
	out := make(map[string]any, len(meta))
	for rawKey, rawVal := range meta {
		k := strings.TrimSpace(rawKey)
		if !isValidMetaKey(k) {
			return nil, fmt.Errorf("invalid drawing meta key %q", rawKey)
		}
		switch v := rawVal.(type) {
		case nil:
			continue
		case string:
			s := strings.TrimSpace(v)
			if len(s) > 128 {
				s = s[:128]
			}
			out[k] = s
		case bool:
			out[k] = v
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, fmt.Errorf("drawing meta %q contains non-finite number", k)
			}
			out[k] = v
		case int:
			out[k] = float64(v)
		case int64:
			out[k] = float64(v)
		case []any:
			if len(v) > 24 {
				return nil, fmt.Errorf("drawing meta %q array exceeds 24 items", k)
			}
			arr := make([]any, 0, len(v))
			for _, item := range v {
				switch iv := item.(type) {
				case float64:
					if math.IsNaN(iv) || math.IsInf(iv, 0) {
						return nil, fmt.Errorf("drawing meta %q array contains non-finite number", k)
					}
					arr = append(arr, iv)
				case int:
					arr = append(arr, float64(iv))
				case string:
					s := strings.TrimSpace(iv)
					if len(s) > 48 {
						s = s[:48]
					}
					arr = append(arr, s)
				default:
					return nil, fmt.Errorf("drawing meta %q array has unsupported element type", k)
				}
			}
			out[k] = arr
		case []float64:
			if len(v) > 24 {
				return nil, fmt.Errorf("drawing meta %q array exceeds 24 items", k)
			}
			arr := make([]any, 0, len(v))
			for _, num := range v {
				if math.IsNaN(num) || math.IsInf(num, 0) {
					return nil, fmt.Errorf("drawing meta %q array contains non-finite number", k)
				}
				arr = append(arr, num)
			}
			out[k] = arr
		case []string:
			if len(v) > 24 {
				return nil, fmt.Errorf("drawing meta %q array exceeds 24 items", k)
			}
			arr := make([]any, 0, len(v))
			for _, s := range v {
				s = strings.TrimSpace(s)
				if len(s) > 48 {
					s = s[:48]
				}
				arr = append(arr, s)
			}
			out[k] = arr
		default:
			return nil, fmt.Errorf("drawing meta %q has unsupported value type", k)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("marshal drawing meta: %w", err)
	}
	if len(raw) > maxDrawingMetaBytes {
		return nil, fmt.Errorf("drawing meta exceeds %d bytes", maxDrawingMetaBytes)
	}
	return out, nil
}

// ValidateChartDrawing canonicalizes and bounds-checks a ChartDrawing payload.
func ValidateChartDrawing(d ChartDrawing) (ChartDrawing, error) {
	id := strings.TrimSpace(d.ID)
	if !idPattern.MatchString(id) {
		return ChartDrawing{}, errors.New("drawing id must match [A-Za-z0-9._-] (1-64 chars)")
	}
	venue, err := NormalizeVenue(d.Venue)
	if err != nil {
		return ChartDrawing{}, err
	}
	symbol, err := NormalizeSymbol(d.Symbol)
	if err != nil {
		return ChartDrawing{}, err
	}
	interval := ""
	if rawIv := strings.TrimSpace(d.Interval); rawIv != "" {
		iv, ivErr := NormalizeInterval(rawIv)
		if ivErr != nil {
			return ChartDrawing{}, ivErr
		}
		interval = iv
	}
	kind := strings.ToLower(strings.TrimSpace(d.Kind))
	switch kind {
	case DrawingKindHLine, DrawingKindTrendline, DrawingKindFib, DrawingKindAVWAP,
		DrawingKindChannel, DrawingKindLongRR, DrawingKindShortRR, DrawingKindAlertLine,
		DrawingKindText, DrawingKindRect, DrawingKindFixedRangeVP,
		DrawingKindRay, DrawingKindExtendedLine, DrawingKindInfoLine,
		DrawingKindHRay, DrawingKindVLine, DrawingKindCrossline, DrawingKindRegression,
		DrawingKindPitchfork, DrawingKindFibExt, DrawingKindFibChannel, DrawingKindFibTime,
		DrawingKindXABCD, DrawingKindHeadShoulders, DrawingKindWaveImpulse, DrawingKindWaveCorrection,
		DrawingKindBarsPattern, DrawingKindBrush, DrawingKindHighlighter,
		DrawingKindArrow, DrawingKindArrowUp, DrawingKindArrowDown,
		DrawingKindRotatedRect, DrawingKindCircle, DrawingKindEllipse, DrawingKindTriangle,
		DrawingKindPath, DrawingKindCallout, DrawingKindPriceLabel, DrawingKindPinNote, DrawingKindStamp:
	default:
		return ChartDrawing{}, fmt.Errorf("unsupported drawing kind %q", d.Kind)
	}

	var pointsCopy []DrawingPoint
	if len(d.Points) > 0 {
		if len(d.Points) > maxDrawingPoints {
			return ChartDrawing{}, fmt.Errorf("drawing points exceed max (%d)", maxDrawingPoints)
		}
		pointsCopy = make([]DrawingPoint, len(d.Points))
		for i, pt := range d.Points {
			if !isValidDrawingPoint(pt) {
				return ChartDrawing{}, fmt.Errorf("drawing points[%d] must have non-negative time and positive finite price", i)
			}
			pointsCopy[i] = pt
		}
	}

	p1 := d.P1
	if !isValidDrawingPoint(p1) && len(pointsCopy) > 0 {
		p1 = pointsCopy[0]
	}
	if !isValidDrawingPoint(p1) {
		return ChartDrawing{}, errors.New("drawing p1 must have non-negative time and positive finite price")
	}

	var p2Copy *DrawingPoint
	if d.P2 != nil {
		if !isValidDrawingPoint(*d.P2) {
			return ChartDrawing{}, errors.New("drawing p2 must have non-negative time and positive finite price")
		}
		pt := *d.P2
		p2Copy = &pt
	} else if len(pointsCopy) >= 2 {
		pt := pointsCopy[1]
		p2Copy = &pt
	}

	var p3Copy *DrawingPoint
	if d.P3 != nil {
		if !isValidDrawingPoint(*d.P3) {
			return ChartDrawing{}, errors.New("drawing p3 must have non-negative time and positive finite price")
		}
		pt := *d.P3
		p3Copy = &pt
	} else if len(pointsCopy) >= 3 {
		pt := pointsCopy[2]
		p3Copy = &pt
	}

	needsP2 := false
	needsP3 := false
	switch kind {
	case DrawingKindTrendline, DrawingKindFib, DrawingKindChannel,
		DrawingKindLongRR, DrawingKindShortRR, DrawingKindRect, DrawingKindFixedRangeVP,
		DrawingKindRay, DrawingKindExtendedLine, DrawingKindInfoLine,
		DrawingKindRegression, DrawingKindFibTime,
		DrawingKindArrow, DrawingKindCircle, DrawingKindEllipse, DrawingKindCallout,
		DrawingKindBarsPattern, DrawingKindBrush, DrawingKindHighlighter, DrawingKindPath,
		DrawingKindXABCD, DrawingKindHeadShoulders, DrawingKindWaveImpulse, DrawingKindWaveCorrection:
		needsP2 = true
	case DrawingKindPitchfork, DrawingKindFibExt, DrawingKindFibChannel, DrawingKindRotatedRect, DrawingKindTriangle:
		needsP2 = true
		needsP3 = true
	}
	if needsP2 && p2Copy == nil {
		return ChartDrawing{}, fmt.Errorf("drawing kind %q requires p2 with non-negative time and positive finite price", kind)
	}
	if needsP3 && p3Copy == nil {
		return ChartDrawing{}, fmt.Errorf("drawing kind %q requires p3 with non-negative time and positive finite price", kind)
	}

	cleanMeta, err := sanitizeDrawingMeta(d.Meta)
	if err != nil {
		return ChartDrawing{}, err
	}

	label := strings.TrimSpace(d.Label)
	if len(label) > 80 {
		label = label[:80]
	}
	return ChartDrawing{
		ID:        id,
		Venue:     venue,
		Symbol:    symbol,
		Interval:  interval,
		Kind:      kind,
		P1:        p1,
		P2:        p2Copy,
		P3:        p3Copy,
		Points:    pointsCopy,
		Meta:      cleanMeta,
		Label:     label,
		CreatedAt: d.CreatedAt,
		UpdatedAt: d.UpdatedAt,
	}, nil
}

// EvaluateDrawingPrice resolves the reference price of a drawing at the given unix timestamp.
// For horizontal lines it returns p1.price; for trendlines/rays/channels it linearly projects p1->p2;
// for fib drawings it returns the golden 61.8% retracement level matching computeFibLevels.
func EvaluateDrawingPrice(d ChartDrawing, atTime int64) (float64, bool) {
	switch strings.ToLower(strings.TrimSpace(d.Kind)) {
	case DrawingKindHLine, DrawingKindAVWAP, DrawingKindLongRR, DrawingKindShortRR,
		DrawingKindAlertLine, DrawingKindText, DrawingKindHRay, DrawingKindVLine,
		DrawingKindCrossline, DrawingKindArrowUp, DrawingKindArrowDown,
		DrawingKindPriceLabel, DrawingKindPinNote, DrawingKindStamp, DrawingKindFibTime:
		if !isFinitePositive(d.P1.Price) {
			return 0, false
		}
		return d.P1.Price, true
	case DrawingKindTrendline, DrawingKindChannel, DrawingKindRay, DrawingKindExtendedLine,
		DrawingKindInfoLine, DrawingKindRegression, DrawingKindFibChannel:
		if !isFinitePositive(d.P1.Price) {
			return 0, false
		}
		if d.P2 == nil || !isFinitePositive(d.P2.Price) {
			return d.P1.Price, true
		}
		if d.P2.Time == d.P1.Time {
			return d.P2.Price, true
		}
		slope := (d.P2.Price - d.P1.Price) / float64(d.P2.Time-d.P1.Time)
		level := d.P1.Price + slope*float64(atTime-d.P1.Time)
		if !isFinitePositive(level) {
			return 0, false
		}
		return level, true
	case DrawingKindFib:
		if !isFinitePositive(d.P1.Price) {
			return 0, false
		}
		if d.P2 == nil || !isFinitePositive(d.P2.Price) {
			return d.P1.Price, true
		}
		high := math.Max(d.P1.Price, d.P2.Price)
		low := math.Min(d.P1.Price, d.P2.Price)
		level := high - (high-low)*0.618
		if !isFinitePositive(level) {
			return 0, false
		}
		return level, true
	case DrawingKindFibExt:
		if !isFinitePositive(d.P1.Price) || d.P2 == nil || d.P3 == nil {
			if isFinitePositive(d.P1.Price) {
				return d.P1.Price, true
			}
			return 0, false
		}
		level := d.P3.Price + (d.P2.Price-d.P1.Price)*1.0
		if !isFinitePositive(level) {
			return d.P3.Price, isFinitePositive(d.P3.Price)
		}
		return level, true
	case DrawingKindPitchfork:
		if !isFinitePositive(d.P1.Price) {
			return 0, false
		}
		if d.P2 == nil || d.P3 == nil {
			return d.P1.Price, true
		}
		midT := (d.P2.Time + d.P3.Time) / 2
		midP := (d.P2.Price + d.P3.Price) / 2
		if midT == d.P1.Time {
			return midP, isFinitePositive(midP)
		}
		slope := (midP - d.P1.Price) / float64(midT-d.P1.Time)
		level := d.P1.Price + slope*float64(atTime-d.P1.Time)
		if !isFinitePositive(level) {
			return 0, false
		}
		return level, true
	case DrawingKindRect, DrawingKindFixedRangeVP, DrawingKindRotatedRect,
		DrawingKindCircle, DrawingKindEllipse, DrawingKindTriangle,
		DrawingKindArrow, DrawingKindCallout, DrawingKindBarsPattern:
		if !isFinitePositive(d.P1.Price) {
			return 0, false
		}
		if d.P2 == nil || !isFinitePositive(d.P2.Price) {
			return d.P1.Price, true
		}
		mid := (d.P1.Price + d.P2.Price) / 2
		if !isFinitePositive(mid) {
			return 0, false
		}
		return mid, true
	case DrawingKindXABCD, DrawingKindHeadShoulders, DrawingKindWaveImpulse,
		DrawingKindWaveCorrection, DrawingKindBrush, DrawingKindHighlighter, DrawingKindPath:
		if len(d.Points) > 0 {
			last := d.Points[len(d.Points)-1]
			if isFinitePositive(last.Price) {
				return last.Price, true
			}
		}
		if d.P2 != nil && isFinitePositive(d.P2.Price) {
			return d.P2.Price, true
		}
		if isFinitePositive(d.P1.Price) {
			return d.P1.Price, true
		}
		return 0, false
	default:
		return 0, false
	}
}

// CustomFeedSummary describes a user-ingested OHLCV venue+symbol+interval feed.
type CustomFeedSummary struct {
	Verified        bool   `json:"verified,omitempty"`
	RequestedSymbol string `json:"requestedSymbol,omitempty"`
	Venue           string `json:"venue,omitempty"`
	Symbol          string `json:"symbol"`
	Interval        string `json:"interval"`
	BarCount        int    `json:"barCount"`
	InsertedCount   int    `json:"insertedCount,omitempty"`
	SkippedCount    int    `json:"skippedCount,omitempty"`
	MergeMode       string `json:"mergeMode,omitempty"`
	LastTime        int64  `json:"lastTime"`
	UpdatedAt       int64  `json:"updatedAt"`
}

// IngestCandlesRequest imports CSV, JSON, or NDJSON OHLCV bars into SQLite for any venue (defaults to "custom").
type IngestCandlesRequest struct {
	Verify    bool     `json:"verify,omitempty"`
	Venue     string   `json:"venue,omitempty"`
	Symbol    string   `json:"symbol"`
	Interval  string   `json:"interval,omitempty"`
	Format    string   `json:"format,omitempty"`
	MergeMode string   `json:"mergeMode,omitempty"` // fill_missing (default) | overwrite
	CSV       string   `json:"csv,omitempty"`
	NDJSON    string   `json:"ndjson,omitempty"`
	Candles   []Candle `json:"candles,omitempty"`
}

// BackfillTarget identifies a venue+symbol pair to warm into SQLite.
type BackfillTarget struct {
	Venue  string `json:"venue"`
	Symbol string `json:"symbol"`
}

// BackfillRequest triggers rate-limited historical candle warmup into SQLite.
type BackfillRequest struct {
	Targets         []BackfillTarget `json:"targets"`
	Intervals       []string         `json:"intervals,omitempty"`
	BarsPerInterval int              `json:"barsPerInterval,omitempty"`
}

// BackfillResult summarizes completed SQLite historical warmup work.
type BackfillResult struct {
	Warmed  int      `json:"warmed"`
	Skipped int      `json:"skipped"`
	Errors  []string `json:"errors,omitempty"`
}

func parseCSVTimestamp(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("empty timestamp")
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		if f, e := strconv.ParseFloat(s, 64); e == nil && f > 0 && f < math.MaxInt64 {
			n, err = int64(f), nil
		}
	}
	if err == nil {
		// Retain integer precision for nanosecond timestamps. Include the
		// shorter epoch values used by pre-2001 market data.
		switch {
		case n >= 1e17:
			n /= 1e9
		case n >= 1e14:
			n /= 1e6
		case n >= 1e11:
			n /= 1e3
		}
		if n <= 0 {
			return 0, errors.New("timestamp must be positive")
		}
		return n, nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			if t.Unix() <= 0 {
				return 0, errors.New("timestamp out of range")
			}
			return t.UTC().Unix(), nil
		}
	}
	return 0, fmt.Errorf("invalid timestamp %q", s)
}

type csvColMap struct {
	timeCol, openCol, highCol, lowCol, closeCol int
	volCol, buyVolCol, sellVolCol, tradesCol    int
}

func defaultCSVColMap() csvColMap {
	return csvColMap{
		timeCol: 0, openCol: 1, highCol: 2, lowCol: 3, closeCol: 4, volCol: 5,
		buyVolCol: -1, sellVolCol: -1, tradesCol: -1,
	}
}

func detectCSVColMap(parts []string) (csvColMap, bool) {
	m := csvColMap{-1, -1, -1, -1, -1, -1, -1, -1, -1}
	for idx, raw := range parts {
		k := strings.ToLower(strings.TrimSpace(strings.Trim(raw, `"'`)))
		k = strings.ReplaceAll(k, " ", "_")
		var col *int
		switch k {
		case "time", "timestamp", "ts", "ts_sec", "date", "datetime", "open_time", "t":
			col = &m.timeCol
		case "open", "o":
			col = &m.openCol
		case "high", "h":
			col = &m.highCol
		case "low", "l":
			col = &m.lowCol
		case "close", "c":
			col = &m.closeCol
		case "volume", "vol", "v":
			col = &m.volCol
		case "buy_volume", "buyvolume":
			col = &m.buyVolCol
		case "sell_volume", "sellvolume":
			col = &m.sellVolCol
		case "trades", "count", "number_of_trades":
			col = &m.tradesCol
		}
		if col != nil {
			if *col >= 0 {
				return m, false
			}
			*col = idx
		}
	}
	ok := m.timeCol >= 0 && m.openCol >= 0 && m.highCol >= 0 && m.lowCol >= 0 && m.closeCol >= 0
	return m, ok
}

// ParseCSVOHLCV parses CSV OHLCV lines (standard, TradingView, Yahoo Finance, Binance 12-col klines,
// with optional buy_volume/sell_volume/trades) into sorted, validated candles.
func ParseCSVOHLCV(raw string) ([]Candle, error) {
	if len(raw) > maxCSVBytes {
		return nil, fmt.Errorf("csv payload exceeds %d bytes", maxCSVBytes)
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	out := make([]Candle, 0, min(len(lines), maxCandlesLimit))
	sawData := false
	headerLen := 0
	cols := defaultCSVColMap()
	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		parts := strings.Split(trimmed, ",")
		if len(parts) < 5 || len(parts) > 16 {
			return nil, fmt.Errorf("line %d: expected 5..16 comma-separated columns", idx+1)
		}
		if !sawData && headerLen == 0 {
			if detected, ok := detectCSVColMap(parts); ok {
				headerLen = len(parts)
				cols = detected
				continue
			}
		}
		if headerLen > 0 && len(parts) != headerLen {
			return nil, fmt.Errorf("line %d: column count differs from header", idx+1)
		}
		col0 := strings.TrimSpace(strings.Trim(parts[cols.timeCol], `"'`))
		ts, tsErr := parseCSVTimestamp(col0)
		if tsErr != nil {
			return nil, fmt.Errorf("line %d: %w", idx+1, tsErr)
		}
		parseF := func(col int, name string) (float64, error) {
			if col < 0 || col >= len(parts) {
				return 0, fmt.Errorf("line %d: missing %s column", idx+1, name)
			}
			v, err := strconv.ParseFloat(strings.TrimSpace(strings.Trim(parts[col], `"'`)), 64)
			if err != nil {
				return 0, fmt.Errorf("line %d: invalid %s", idx+1, name)
			}
			return v, nil
		}
		o, err := parseF(cols.openCol, "open")
		if err != nil {
			return nil, err
		}
		h, err := parseF(cols.highCol, "high")
		if err != nil {
			return nil, err
		}
		l, err := parseF(cols.lowCol, "low")
		if err != nil {
			return nil, err
		}
		c, err := parseF(cols.closeCol, "close")
		if err != nil {
			return nil, err
		}
		var vol, buyVol, sellVol float64
		var trades int64
		if cols.volCol >= 0 && cols.volCol < len(parts) && strings.TrimSpace(parts[cols.volCol]) != "" {
			vol, err = parseF(cols.volCol, "volume")
			if err != nil {
				return nil, err
			}
		}
		if cols.buyVolCol >= 0 && cols.buyVolCol < len(parts) && strings.TrimSpace(parts[cols.buyVolCol]) != "" {
			buyVol, err = parseF(cols.buyVolCol, "buy_volume")
			if err != nil {
				return nil, err
			}
		}
		if cols.sellVolCol >= 0 && cols.sellVolCol < len(parts) && strings.TrimSpace(parts[cols.sellVolCol]) != "" {
			sellVol, err = parseF(cols.sellVolCol, "sell_volume")
			if err != nil {
				return nil, err
			}
		}
		if cols.tradesCol >= 0 && cols.tradesCol < len(parts) && strings.TrimSpace(parts[cols.tradesCol]) != "" {
			if tv, tErr := strconv.ParseInt(strings.TrimSpace(strings.Trim(parts[cols.tradesCol], `"'`)), 10, 64); tErr == nil && tv >= 0 {
				trades = tv
			} else {
				return nil, fmt.Errorf("line %d: invalid trades", idx+1)
			}
		}
		if !isFinitePositive(o) || !isFinitePositive(h) || !isFinitePositive(l) || !isFinitePositive(c) || !isFiniteNonNeg(vol) || !isFiniteNonNeg(buyVol) || !isFiniteNonNeg(sellVol) {
			return nil, fmt.Errorf("line %d: non-positive OHLC or invalid volume", idx+1)
		}
		if l > o || l > c || h < o || h < c || l > h {
			return nil, fmt.Errorf("line %d: inconsistent high/low bounds", idx+1)
		}
		sawData = true
		out = append(out, Candle{
			Time: ts, Open: o, High: h, Low: l, Close: c,
			Volume: vol, BuyVolume: buyVol, SellVolume: sellVol, Trades: trades,
		})
		if len(out) > maxCandlesLimit {
			return nil, fmt.Errorf("csv exceeds %d candle limit", maxCandlesLimit)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no valid OHLCV rows found")
	}
	return normalizeCandleSlice(out)
}

func flexJSONFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, false
		}
		return x, true
	case json.Number:
		f, err := x.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func flexJSONTime(v any) (int64, error) {
	switch x := v.(type) {
	case float64:
		return parseCSVTimestamp(strconv.FormatInt(int64(x), 10))
	case json.Number:
		return parseCSVTimestamp(x.String())
	case string:
		return parseCSVTimestamp(x)
	default:
		return 0, errors.New("invalid timestamp value")
	}
}

func decodeFlexibleCandleItem(raw json.RawMessage) (Candle, error) {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var item any
	if err := dec.Decode(&item); err != nil {
		return Candle{}, err
	}
	switch row := item.(type) {
	case []any:
		if len(row) < 5 {
			return Candle{}, errors.New("tuple requires >= 5 elements [time,o,h,l,c[,v]]")
		}
		ts, err := flexJSONTime(row[0])
		if err != nil {
			return Candle{}, err
		}
		o, ok1 := flexJSONFloat(row[1])
		h, ok2 := flexJSONFloat(row[2])
		l, ok3 := flexJSONFloat(row[3])
		c, ok4 := flexJSONFloat(row[4])
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return Candle{}, errors.New("invalid tuple OHLC numbers")
		}
		var v float64
		if len(row) >= 6 {
			v, _ = flexJSONFloat(row[5])
		}
		return Candle{Time: ts, Open: o, High: h, Low: l, Close: c, Volume: v}, nil
	case map[string]any:
		pick := func(keys ...string) (any, bool) {
			for _, k := range keys {
				if val, ok := row[k]; ok && val != nil {
					return val, true
				}
			}
			return nil, false
		}
		tv, ok := pick("time", "t", "timestamp", "ts", "date")
		if !ok {
			return Candle{}, errors.New("missing timestamp field")
		}
		ts, err := flexJSONTime(tv)
		if err != nil {
			return Candle{}, err
		}
		ov, _ := pick("open", "o")
		hv, _ := pick("high", "h")
		lv, _ := pick("low", "l")
		cv, _ := pick("close", "c")
		o, ok1 := flexJSONFloat(ov)
		h, ok2 := flexJSONFloat(hv)
		l, ok3 := flexJSONFloat(lv)
		c, ok4 := flexJSONFloat(cv)
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return Candle{}, errors.New("invalid object OHLC numbers")
		}
		vv, _ := pick("volume", "vol", "v")
		vol, _ := flexJSONFloat(vv)
		bv, _ := pick("buyVolume", "buy_volume")
		buyVol, _ := flexJSONFloat(bv)
		sv, _ := pick("sellVolume", "sell_volume")
		sellVol, _ := flexJSONFloat(sv)
		trv, _ := pick("trades", "count")
		trFloat, _ := flexJSONFloat(trv)
		var availableAt int64
		if at, ok := pick("availableAt", "available_at"); ok {
			availableAt, err = flexJSONTime(at)
			if err != nil {
				return Candle{}, err
			}
		}
		return Candle{AvailableAt: availableAt,
			Time: ts, Open: o, High: h, Low: l, Close: c,
			Volume: vol, BuyVolume: buyVol, SellVolume: sellVol, Trades: int64(trFloat),
		}, nil
	default:
		return Candle{}, errors.New("unsupported candle row shape")
	}
}

// ParseFlexibleJSONCandles parses JSON object/tuple arrays, {candles:[...]}, or NDJSON/JSONL lines.
func ParseFlexibleJSONCandles(raw string) ([]Candle, error) {
	if len(raw) > maxCSVBytes {
		return nil, fmt.Errorf("json/ndjson payload exceeds %d bytes", maxCSVBytes)
	}
	trim := strings.TrimSpace(raw)
	if trim == "" {
		return nil, errors.New("empty candle payload")
	}
	var rawItems []json.RawMessage
	if strings.HasPrefix(trim, "[") {
		if err := json.Unmarshal([]byte(trim), &rawItems); err != nil {
			return nil, fmt.Errorf("decode candle array: %w", err)
		}
	} else if strings.HasPrefix(trim, "{") && !strings.Contains(trim, "\n") {
		var env struct {
			Candles []json.RawMessage `json:"candles"`
		}
		if err := json.Unmarshal([]byte(trim), &env); err == nil && len(env.Candles) > 0 {
			rawItems = env.Candles
		} else {
			rawItems = []json.RawMessage{json.RawMessage(trim)}
		}
	} else {
		for _, line := range strings.Split(strings.ReplaceAll(trim, "\r\n", "\n"), "\n") {
			tline := strings.TrimSpace(line)
			if tline == "" || strings.HasPrefix(tline, "#") {
				continue
			}
			rawItems = append(rawItems, json.RawMessage(tline))
		}
	}
	out := make([]Candle, 0, min(len(rawItems), maxCandlesLimit))
	for _, r := range rawItems {
		c, err := decodeFlexibleCandleItem(r)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
		if len(out) > maxCandlesLimit {
			return nil, fmt.Errorf("payload exceeds %d candle limit", maxCandlesLimit)
		}
	}
	return normalizeCandleSlice(out)
}

func normalizeCandleSlice(in []Candle) ([]Candle, error) {
	if len(in) == 0 {
		return nil, errors.New("at least 1 candle is required")
	}
	if len(in) > maxCandlesLimit {
		return nil, fmt.Errorf("candles exceed %d limit", maxCandlesLimit)
	}
	cleaned := make([]Candle, 0, len(in))
	for i, c := range in {
		ts := c.Time
		if ts >= 1_000_000_000_000 {
			ts /= 1000
		}
		if ts <= 0 || !c.validOHLCV() {
			return nil, fmt.Errorf("candle %d: invalid timestamp or OHLCV values", i)
		}
		c.Time = ts
		if c.AvailableAt >= 1_000_000_000_000 {
			c.AvailableAt /= 1000
		}
		if c.AvailableAt != 0 && c.AvailableAt < ts {
			return nil, fmt.Errorf("candle %d: invalid availability", i)
		}
		cleaned = append(cleaned, c)
	}
	return uniqueCandles(cleaned)
}

func (c Candle) validOHLCV() bool {
	return isFinitePositive(c.Low) && isFinitePositive(c.High) &&
		c.Low <= c.Open && c.Open <= c.High && c.Low <= c.Close && c.Close <= c.High &&
		isFiniteNonNeg(c.Volume) && isFiniteNonNeg(c.BuyVolume) && isFiniteNonNeg(c.SellVolume) && c.Trades >= 0
}

// Both import and replay own their input slice. Never resolve conflicting
// revisions by whichever row happened to arrive last.
func uniqueCandles(out []Candle) ([]Candle, error) {
	if !sort.SliceIsSorted(out, func(i, j int) bool { return out[i].Time < out[j].Time }) {
		sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	}
	n := 0
	for _, b := range out {
		if n > 0 && out[n-1].Time == b.Time {
			if out[n-1] != b {
				return nil, fmt.Errorf("conflicting candle at %d", b.Time)
			}
			continue
		}
		out[n] = b
		n++
	}
	return out[:n], nil
}
