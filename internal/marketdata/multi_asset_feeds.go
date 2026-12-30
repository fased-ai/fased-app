package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	lighterMainnetBaseURL      = "https://mainnet.zklighter.elliot.ai"
	lighterTestnetBaseURL      = "https://api.testnet.lighter.xyz"
	lighterOrderBookDetailsURL = "https://mainnet.zklighter.elliot.ai/api/v1/orderBookDetails"
	lighterOrderBookOrdersURL  = "https://mainnet.zklighter.elliot.ai/api/v1/orderBookOrders"
	lighterRecentTradesURL     = "https://mainnet.zklighter.elliot.ai/api/v1/recentTrades"
	lighterCandlesBaseURL      = "https://mainnet.zklighter.elliot.ai/api/v1/candles"
	yahooChartBaseURL          = "https://query1.finance.yahoo.com/v8/finance/chart/"
)

func lighterBaseURLForVenue(venue string) string {
	if strings.EqualFold(strings.TrimSpace(venue), VenueLighterTestnet) {
		return lighterTestnetBaseURL
	}
	return lighterMainnetBaseURL
}

func lighterCanonicalVenue(venue string) string {
	if strings.EqualFold(strings.TrimSpace(venue), VenueLighterTestnet) {
		return VenueLighterTestnet
	}
	return VenueLighter
}

// LighterMarketStats holds real-time funding, open interest, and price telemetry
// streamed from Lighter market_stats/{market_id} or market_stats/all channels.
type LighterMarketStats struct {
	Symbol          string
	MarketID        int
	MarkPrice       float64
	IndexPrice      float64
	MidPrice        float64
	LastTradePrice  float64
	FundingRate     float64
	FundingKnown    bool
	OpenInterestUSD float64
	Volume24hUSD    float64
	Change24hPct    float64
	UpdatedAtSec    int64
}

var lighterSymbolAliases = map[string]string{
	// Precious metals & commodities
	"XAUUSD":  "XAU",
	"XAU/USD": "XAU",
	"GOLD":    "XAU",
	"XAGUSD":  "XAG",
	"XAG/USD": "XAG",
	"SILVER":  "XAG",
	"XPTUSD":  "XPT",
	"XPDUSD":  "XPD",
	"XCUUSD":  "XCU",
	"COPPER":  "XCU",
	"USOIL":   "WTI",
	"CRUDE":   "WTI",
	"OIL":     "WTI",
	"CL":      "WTI",
	"UKOIL":   "BRENT",
	"NATGAS":  "NGAS",
	// Indices
	"SPX500": "SPX",
	"US500":  "SPX",
	"SP500":  "SPX",
	"NDQ":    "NDX",
	"NAS100": "NDX",
	"US100":  "NDX",
	"USTEC":  "NDX",
	"US30":   "DJI",
	"DOW":    "DJI",
	// Forex slash / dash variants
	"EUR/USD": "EURUSD",
	"EUR-USD": "EURUSD",
	"GBP/USD": "GBPUSD",
	"GBP-USD": "GBPUSD",
	"USD/JPY": "USDJPY",
	"USD-JPY": "USDJPY",
	"AUD/USD": "AUDUSD",
	"AUD-USD": "AUDUSD",
	"USD/CHF": "USDCHF",
	"USD-CHF": "USDCHF",
	"USD/CAD": "USDCAD",
	"USD-CAD": "USDCAD",
	"NZD/USD": "NZDUSD",
	"NZD-USD": "NZDUSD",
	"EUR/GBP": "EURGBP",
	"EUR-GBP": "EURGBP",
	"EUR/JPY": "EURJPY",
	"EUR-JPY": "EURJPY",
	"GBP/JPY": "GBPJPY",
	"GBP-JPY": "GBPJPY",
	"USD/KRW": "USDKRW",
	"USD-KRW": "USDKRW",
	"USD/CNH": "USDCNH",
	"USD-CNH": "USDCNH",
}

// normalizeLighterSymbol resolves common broker/chart symbol aliases (e.g. XAUUSD, GOLD,
// EUR/USD, USOIL, SPX500, NDQ, BTC-USDC, BTCUSDT, BTC-PERP) to Lighter's canonical symbol.
func normalizeLighterSymbol(raw string) string {
	up := strings.ToUpper(strings.TrimSpace(raw))
	if up == "" {
		return ""
	}
	if colon := strings.IndexByte(up, ':'); colon > 0 && colon < len(up)-1 {
		up = strings.TrimSpace(up[colon+1:])
	}
	if mapped, ok := lighterSymbolAliases[up]; ok {
		return mapped
	}
	// Preserve explicit Lighter Spot pairs (e.g. ETH/USDC, LIT/USDC).
	if strings.HasSuffix(up, "/USDC") && len(up) > len("/USDC") {
		return up
	}
	for _, suf := range []string{"-USDC", "-USDT", "/USDT", "-PERP", "/PERP", ".P"} {
		if len(up) > len(suf) && strings.HasSuffix(up, suf) {
			up = up[:len(up)-len(suf)]
			break
		}
	}
	if mapped, ok := lighterSymbolAliases[up]; ok {
		return mapped
	}
	// Preserve 6-char FX pairs (EURUSD, GBPUSD, AUDUSD, NZDUSD) without stripping USD.
	if _, isMajor := curatedLighterMajors[up]; isMajor {
		return up
	}
	for _, suf := range []string{"USDT", "USDC", "-USD", "/USD"} {
		if len(up) > len(suf)+1 && strings.HasSuffix(up, suf) {
			cand := up[:len(up)-len(suf)]
			if mapped, ok := lighterSymbolAliases[cand]; ok {
				return mapped
			}
			return cand
		}
	}
	return up
}

type curatedAssetMeta struct {
	AssetClass string
	Category   string
}

// Curated liquid majors for Lighter public reference data (excludes micro-cap tail).
var curatedLighterMajors = map[string]curatedAssetMeta{
	// Forex
	"EURUSD": {AssetClass: "forex", Category: "forex"},
	"GBPUSD": {AssetClass: "forex", Category: "forex"},
	"USDJPY": {AssetClass: "forex", Category: "forex"},
	"AUDUSD": {AssetClass: "forex", Category: "forex"},
	"USDCHF": {AssetClass: "forex", Category: "forex"},
	"USDCAD": {AssetClass: "forex", Category: "forex"},
	"NZDUSD": {AssetClass: "forex", Category: "forex"},
	"EURGBP": {AssetClass: "forex", Category: "forex"},
	"EURJPY": {AssetClass: "forex", Category: "forex"},
	"GBPJPY": {AssetClass: "forex", Category: "forex"},
	"USDKRW": {AssetClass: "forex", Category: "forex"},
	"USDCNH": {AssetClass: "forex", Category: "forex"},
	// Commodities
	"XAU":    {AssetClass: "commodity", Category: "commodities"},
	"XAG":    {AssetClass: "commodity", Category: "commodities"},
	"XPT":    {AssetClass: "commodity", Category: "commodities"},
	"XPD":    {AssetClass: "commodity", Category: "commodities"},
	"XCU":    {AssetClass: "commodity", Category: "commodities"},
	"GOLD":   {AssetClass: "commodity", Category: "commodities"},
	"SILVER": {AssetClass: "commodity", Category: "commodities"},
	"WTI":    {AssetClass: "commodity", Category: "commodities"},
	"BRENT":  {AssetClass: "commodity", Category: "commodities"},
	"NGAS":   {AssetClass: "commodity", Category: "commodities"},
	"PAXG":   {AssetClass: "commodity", Category: "commodities"},
	// Indices
	"SPX":     {AssetClass: "index", Category: "indices"},
	"NDX":     {AssetClass: "index", Category: "indices"},
	"US500":   {AssetClass: "index", Category: "indices"},
	"NAS100":  {AssetClass: "index", Category: "indices"},
	"DJI":     {AssetClass: "index", Category: "indices"},
	"VIX":     {AssetClass: "index", Category: "indices"},
	"DXY":     {AssetClass: "index", Category: "indices"},
	"NIKKEI":  {AssetClass: "index", Category: "indices"},
	"DAX":     {AssetClass: "index", Category: "indices"},
	"FTSE":    {AssetClass: "index", Category: "indices"},
	"RUSSELL": {AssetClass: "index", Category: "indices"},
	// Stocks
	"NVDA":  {AssetClass: "equity", Category: "stocks"},
	"AAPL":  {AssetClass: "equity", Category: "stocks"},
	"TSLA":  {AssetClass: "equity", Category: "stocks"},
	"MSFT":  {AssetClass: "equity", Category: "stocks"},
	"GOOGL": {AssetClass: "equity", Category: "stocks"},
	"AMZN":  {AssetClass: "equity", Category: "stocks"},
	"META":  {AssetClass: "equity", Category: "stocks"},
	"COIN":  {AssetClass: "equity", Category: "stocks"},
	"MSTR":  {AssetClass: "equity", Category: "stocks"},
	"HOOD":  {AssetClass: "equity", Category: "stocks"},
	"PLTR":  {AssetClass: "equity", Category: "stocks"},
	"AMD":   {AssetClass: "equity", Category: "stocks"},
	"NFLX":  {AssetClass: "equity", Category: "stocks"},
	"INTC":  {AssetClass: "equity", Category: "stocks"},
	"SPY":   {AssetClass: "equity", Category: "stocks"},
	"QQQ":   {AssetClass: "equity", Category: "stocks"},
	// Crypto majors
	"BTC":  {AssetClass: "crypto_perp", Category: "crypto"},
	"ETH":  {AssetClass: "crypto_perp", Category: "crypto"},
	"SOL":  {AssetClass: "crypto_perp", Category: "crypto"},
	"HYPE": {AssetClass: "crypto_perp", Category: "crypto"},
	"XRP":  {AssetClass: "crypto_perp", Category: "crypto"},
	"BNB":  {AssetClass: "crypto_perp", Category: "crypto"},
	"DOGE": {AssetClass: "crypto_perp", Category: "crypto"},
	"SUI":  {AssetClass: "crypto_perp", Category: "crypto"},
	"AVAX": {AssetClass: "crypto_perp", Category: "crypto"},
	"LINK": {AssetClass: "crypto_perp", Category: "crypto"},
	"ZEC":  {AssetClass: "crypto_perp", Category: "crypto"},
	"AAVE": {AssetClass: "crypto_perp", Category: "crypto"},
	"UNI":  {AssetClass: "crypto_perp", Category: "crypto"},
	"ARB":  {AssetClass: "crypto_perp", Category: "crypto"},
	"OP":   {AssetClass: "crypto_perp", Category: "crypto"},
	"LTC":  {AssetClass: "crypto_perp", Category: "crypto"},
	"BCH":  {AssetClass: "crypto_perp", Category: "crypto"},
	"ADA":  {AssetClass: "crypto_perp", Category: "crypto"},
	"TON":  {AssetClass: "crypto_perp", Category: "crypto"},
}

type yahooBenchmarkSpec struct {
	Symbol      string
	YahooTicker string
	Base        string
	Quote       string
	AssetClass  string
	Category    string
	FixturePx   float64
	FixturePrev float64
}

var curatedYahooBenchmarks = []yahooBenchmarkSpec{
	{Symbol: "SPX", YahooTicker: "^GSPC", Base: "S&P 500", Quote: "USD", AssetClass: "index", Category: "indices", FixturePx: 7258.07, FixturePrev: 7257.08},
	{Symbol: "NDQ", YahooTicker: "^NDX", Base: "Nasdaq 100", Quote: "USD", AssetClass: "index", Category: "indices", FixturePx: 26852.44, FixturePrev: 26691.38},
	{Symbol: "DJI", YahooTicker: "^DJI", Base: "Dow Jones", Quote: "USD", AssetClass: "index", Category: "indices", FixturePx: 50740.08, FixturePrev: 50744.08},
	{Symbol: "VIX", YahooTicker: "^VIX", Base: "CBOE VIX", Quote: "PTS", AssetClass: "index", Category: "indices", FixturePx: 21.24, FixturePrev: 20.73},
	{Symbol: "DXY", YahooTicker: "DX-Y.NYB", Base: "US Dollar Index", Quote: "IDX", AssetClass: "index", Category: "indices", FixturePx: 104.888, FixturePrev: 104.583},
	{Symbol: "US10Y", YahooTicker: "^TNX", Base: "US 10Y Yield", Quote: "PCT", AssetClass: "macro", Category: "indices", FixturePx: 4.38, FixturePrev: 4.35},
}

func resolveYahooTicker(symbol string) (yahooBenchmarkSpec, bool) {
	up := strings.ToUpper(strings.TrimSpace(symbol))
	for _, spec := range curatedYahooBenchmarks {
		if spec.Symbol == up || strings.EqualFold(spec.YahooTicker, up) {
			return spec, true
		}
	}
	return yahooBenchmarkSpec{}, false
}

func lighterResolutionParam(interval string) string {
	switch interval {
	case "1m", "3m":
		return "1m"
	case "5m", "10m":
		return "5m"
	case "15m", "30m":
		return "15m"
	case "1h", "2h":
		return "1h"
	case "4h", "8h", "12h":
		return "4h"
	case "1d", "1w":
		return "1d"
	default:
		return "1h"
	}
}

func yahooIntervalAndRange(interval string, limit int) (string, string) {
	if limit <= 0 {
		limit = 200
	}
	switch interval {
	case "1m", "3m":
		return "1m", "5d"
	case "5m", "10m":
		return "5m", "1mo"
	case "15m":
		return "15m", "1mo"
	case "30m":
		return "30m", "1mo"
	case "1h", "2h", "4h", "8h", "12h":
		if limit > 300 {
			return "1h", "6mo"
		}
		return "1h", "3mo"
	case "1w":
		return "1wk", "5y"
	default:
		if limit > 365 {
			return "1d", "5y"
		}
		return "1d", "2y"
	}
}

// Zero decimals is a unit increment. Never invent a step for absent metadata.
func lighterPrecision(primary, fallback *int) (float64, int) {
	if primary == nil {
		primary = fallback
	}
	if primary == nil || *primary < 0 || *primary > 12 {
		return 0, 0
	}
	return math.Pow10(-*primary), *primary
}

type lighterOrderBookDetail struct {
	Symbol                 string `json:"symbol"`
	MarketID               int    `json:"market_id"`
	MarketType             string `json:"market_type"`
	Status                 string `json:"status"`
	MarkPrice              any    `json:"mark_price"`
	IndexPrice             any    `json:"index_price"`
	LastTradePrice         any    `json:"last_trade_price"`
	DailyPriceChange       any    `json:"daily_price_change"`
	DailyQuoteTokenVolume  any    `json:"daily_quote_token_volume"`
	OpenInterest           any    `json:"open_interest"`
	OpenInterestUSD        any    `json:"open_interest_usd"`
	FundingRate            any    `json:"funding_rate"`
	CurrentFundingRate     any    `json:"current_funding_rate"`
	SizeDecimals           *int   `json:"size_decimals"`
	PriceDecimals          *int   `json:"price_decimals"`
	SupportedSizeDecimals  *int   `json:"supported_size_decimals"`
	SupportedPriceDecimals *int   `json:"supported_price_decimals"`
	DefaultInitialMargin   int    `json:"default_initial_margin_fraction"`
	MaintenanceMargin      int    `json:"maintenance_margin_fraction"`
}

// ParseLighterOrderBookDetailsForVenue decodes Lighter /api/v1/orderBookDetails (perps + spot)
// for either VenueLighter (curated liquid majors + active spot pairs) or VenueLighterTestnet
// (all active testnet perps + spot pairs).
func ParseLighterOrderBookDetailsForVenue(raw []byte, venue string, nowSec int64) ([]Instrument, map[string]int, error) {
	canonVenue := lighterCanonicalVenue(venue)
	isTestnet := canonVenue == VenueLighterTestnet
	var doc struct {
		Code                 int                      `json:"code"`
		OrderBookDetails     []lighterOrderBookDetail `json:"order_book_details"`
		SpotOrderBookDetails []lighterOrderBookDetail `json:"spot_order_book_details"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, nil, fmt.Errorf("decode lighter orderBookDetails: %w", err)
	}
	idMap := make(map[string]int, len(doc.OrderBookDetails)+len(doc.SpotOrderBookDetails))
	instruments := make([]Instrument, 0, 64)
	appendRow := func(row lighterOrderBookDetail, forcedSpot bool) {
		sym := strings.ToUpper(strings.TrimSpace(row.Symbol))
		if sym == "" || (row.Status != "" && !strings.EqualFold(row.Status, "active")) {
			return
		}
		isSpot := forcedSpot || strings.EqualFold(strings.TrimSpace(row.MarketType), "spot") || strings.Contains(sym, "/")
		if isSpot && !strings.Contains(sym, "/") {
			sym = sym + "/USDC"
		}
		idMap[sym] = row.MarketID
		var meta curatedAssetMeta
		if isSpot {
			base := strings.SplitN(sym, "/", 2)[0]
			if !isTestnet {
				// Keep spot pairs whose base is curated or LIT (Lighter native).
				if _, ok := curatedLighterMajors[base]; !ok && base != "LIT" {
					return
				}
			}
			meta = curatedAssetMeta{AssetClass: "crypto_spot", Category: "spot"}
		} else {
			curatedMeta, curated := curatedLighterMajors[sym]
			if !curated {
				if !isTestnet {
					return
				}
				curatedMeta = curatedAssetMeta{AssetClass: "crypto_perp", Category: "crypto"}
			}
			meta = curatedMeta
		}
		px, _ := parseFloatStrict(row.LastTradePrice)
		mark, hasMark := parseFloatStrict(row.MarkPrice)
		if hasMark && mark > 0 {
			px = mark
		}
		chg, _ := parseFloatStrict(row.DailyPriceChange)
		volQuote, _ := parseFloatStrict(row.DailyQuoteTokenVolume)
		oiBase, _ := parseFloatStrict(row.OpenInterest)
		prev := 0.0
		if px > 0 && chg > -99.9 {
			prev = px / (1.0 + chg/100.0)
		}
		maxLev := 20.0
		if isSpot {
			maxLev = 1.0
		} else if row.DefaultInitialMargin > 0 {
			maxLev = math.Round(10000.0 / float64(row.DefaultInitialMargin))
			if maxLev < 1 {
				maxLev = 1
			}
		}
		tick, _ := lighterPrecision(row.PriceDecimals, row.SupportedPriceDecimals)
		lot, sizeDec := lighterPrecision(row.SizeDecimals, row.SupportedSizeDecimals)
		oiUSD := 0.0
		if parsedOI, ok := parseFloatStrict(row.OpenInterestUSD); ok && parsedOI > 0 {
			oiUSD = parsedOI
		} else if oiBase > 0 && px > 0 {
			oiUSD = oiBase * px
		}
		funding, known := parseSignedFloatStrict(row.FundingRate)
		if !known {
			funding, known = parseSignedFloatStrict(row.CurrentFundingRate)
		}
		var bands []MarginBand
		if !isSpot && row.MaintenanceMargin > 0 && row.MaintenanceMargin < 10000 {
			bands = []MarginBand{{Rate: float64(row.MaintenanceMargin) / 10000}}
		}
		baseSym := sym
		quoteSym := "USDC"
		if parts := strings.SplitN(sym, "/", 2); len(parts) == 2 {
			baseSym = parts[0]
			quoteSym = parts[1]
		}
		instruments = append(instruments, Instrument{
			Venue:           canonVenue,
			Symbol:          sym,
			Base:            baseSym,
			Quote:           quoteSym,
			AssetClass:      meta.AssetClass,
			Category:        meta.Category,
			TickSize:        tick,
			LotSize:         lot,
			MaxLeverage:     maxLev,
			MarkPrice:       px,
			PrevDayPrice:    prev,
			Change24hPct:    chg,
			Volume24hUSD:    volQuote,
			OpenInterestUSD: oiUSD,
			Maintenance:     bands, FundingKnown: known && hasMark && mark > 0 && !isSpot, FundingRate: funding,
			Funding8hRate: funding * 8,
			SzDecimals:    sizeDec,
			AssetIndex:    row.MarketID,
			IsSpot:        isSpot,
			UpdatedAt:     nowSec,
		})
	}
	for _, row := range doc.OrderBookDetails {
		appendRow(row, false)
	}
	for _, row := range doc.SpotOrderBookDetails {
		appendRow(row, true)
	}
	sort.Slice(instruments, func(i, j int) bool {
		if instruments[i].Volume24hUSD != instruments[j].Volume24hUSD {
			return instruments[i].Volume24hUSD > instruments[j].Volume24hUSD
		}
		return instruments[i].Symbol < instruments[j].Symbol
	})
	return instruments, idMap, nil
}

// ParseLighterCandles decodes Lighter /api/v1/candles responses.
func ParseLighterCandles(raw []byte) ([]Candle, error) {
	var doc struct {
		Code int    `json:"code"`
		R    string `json:"r"`
		C    []struct {
			T int64   `json:"t"`
			O float64 `json:"o"`
			H float64 `json:"h"`
			L float64 `json:"l"`
			C float64 `json:"c"`
			V float64 `json:"v"`
			Q float64 `json:"V"`
		} `json:"c"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("decode lighter candles: %w", err)
	}
	out := make([]Candle, 0, len(doc.C))
	for _, r := range doc.C {
		if !isFiniteNonNeg(r.O) || !isFiniteNonNeg(r.H) || !isFiniteNonNeg(r.L) || !isFiniteNonNeg(r.C) ||
			r.O <= 0 || r.H <= 0 || r.L <= 0 || r.C <= 0 {
			continue
		}
		ts := r.T
		if ts > 1e12 {
			ts /= 1000
		}
		vol := r.V
		if vol <= 0 && r.Q > 0 {
			vol = r.Q
		}
		out = append(out, Candle{
			Time:   ts,
			Open:   r.O,
			High:   r.H,
			Low:    r.L,
			Close:  r.C,
			Volume: vol,
		})
	}
	return sanitizeCandles(out)
}

// ParseYahooChart decodes a Yahoo Finance v8 /chart response into candles and last/previous close metadata.
func ParseYahooChart(raw []byte) (bars []Candle, lastPx float64, prevClose float64, err error) {
	var doc struct {
		Chart struct {
			Result []struct {
				Meta struct {
					RegularMarketPrice float64 `json:"regularMarketPrice"`
					ChartPreviousClose float64 `json:"chartPreviousClose"`
					PreviousClose      float64 `json:"previousClose"`
				} `json:"meta"`
				Timestamp  []int64 `json:"timestamp"`
				Indicators struct {
					Quote []struct {
						Open   []*float64 `json:"open"`
						High   []*float64 `json:"high"`
						Low    []*float64 `json:"low"`
						Close  []*float64 `json:"close"`
						Volume []*float64 `json:"volume"`
					} `json:"quote"`
				} `json:"indicators"`
			} `json:"result"`
			Error *struct {
				Code        string `json:"code"`
				Description string `json:"description"`
			} `json:"error"`
		} `json:"chart"`
	}
	if jErr := json.Unmarshal(raw, &doc); jErr != nil {
		return nil, 0, 0, fmt.Errorf("decode yahoo chart: %w", jErr)
	}
	if doc.Chart.Error != nil && doc.Chart.Error.Description != "" {
		return nil, 0, 0, errors.New(doc.Chart.Error.Description)
	}
	if len(doc.Chart.Result) == 0 {
		return nil, 0, 0, errors.New("yahoo chart returned empty result")
	}
	res := doc.Chart.Result[0]
	lastPx = res.Meta.RegularMarketPrice
	prevClose = res.Meta.PreviousClose
	if prevClose <= 0 {
		prevClose = res.Meta.ChartPreviousClose
	}
	if len(res.Indicators.Quote) > 0 && len(res.Timestamp) > 0 {
		q := res.Indicators.Quote[0]
		out := make([]Candle, 0, len(res.Timestamp))
		for i, ts := range res.Timestamp {
			if i >= len(q.Open) || i >= len(q.High) || i >= len(q.Low) || i >= len(q.Close) {
				break
			}
			if q.Open[i] == nil || q.High[i] == nil || q.Low[i] == nil || q.Close[i] == nil {
				continue
			}
			o, h, l, c := *q.Open[i], *q.High[i], *q.Low[i], *q.Close[i]
			if !isFiniteNonNeg(o) || !isFiniteNonNeg(h) || !isFiniteNonNeg(l) || !isFiniteNonNeg(c) ||
				o <= 0 || h <= 0 || l <= 0 || c <= 0 {
				continue
			}
			var vol float64
			if i < len(q.Volume) && q.Volume[i] != nil && isFiniteNonNeg(*q.Volume[i]) {
				vol = *q.Volume[i]
			}
			out = append(out, Candle{
				Time:   ts,
				Open:   o,
				High:   h,
				Low:    l,
				Close:  c,
				Volume: vol,
			})
		}
		if clean, sErr := sanitizeCandles(out); sErr == nil {
			bars = clean
		}
	}
	if lastPx <= 0 && len(bars) > 0 {
		lastPx = bars[len(bars)-1].Close
	}
	return bars, lastPx, prevClose, nil
}

func (c *upstreamClient) fetchLighterCatalogForVenue(ctx context.Context, venue string, nowSec int64) ([]Instrument, map[string]int, error) {
	canonVenue := lighterCanonicalVenue(venue)
	u := lighterBaseURLForVenue(canonVenue) + "/api/v1/orderBookDetails"
	raw, err := c.get(ctx, u)
	if err != nil {
		return nil, nil, err
	}
	items, idMap, err := ParseLighterOrderBookDetailsForVenue(raw, canonVenue, nowSec)
	if err != nil {
		return nil, nil, err
	}
	c.lighterMu.Lock()
	if c.lighterIDs == nil {
		c.lighterIDs = make(map[string]map[string]int)
	}
	if c.lighterAt == nil {
		c.lighterAt = make(map[string]time.Time)
	}
	c.lighterIDs[canonVenue] = idMap
	c.lighterAt[canonVenue] = c.nowTime()
	c.lighterMu.Unlock()
	return items, idMap, nil
}

func (c *upstreamClient) resolveLighterMarketIDForVenue(ctx context.Context, venue, sym string) (int, error) {
	canonVenue := lighterCanonicalVenue(venue)
	rawUp := strings.ToUpper(strings.TrimSpace(sym))
	norm := normalizeLighterSymbol(sym)
	lookup := func(idMap map[string]int) (int, bool) {
		if id, ok := idMap[rawUp]; ok {
			return id, true
		}
		if norm != "" && norm != rawUp {
			if id, ok := idMap[norm]; ok {
				return id, true
			}
		}
		if strings.HasSuffix(rawUp, "/USDC") {
			base := strings.TrimSuffix(rawUp, "/USDC")
			if id, ok := idMap[base]; ok {
				return id, true
			}
		}
		return 0, false
	}

	c.lighterMu.RLock()
	id, ok := lookup(c.lighterIDs[canonVenue])
	at := c.lighterAt[canonVenue]
	fresh := !at.IsZero() && c.nowTime().Sub(at) < 10*time.Minute
	c.lighterMu.RUnlock()
	if ok && fresh {
		return id, nil
	}
	_, idMap, err := c.fetchLighterCatalogForVenue(ctx, canonVenue, c.nowTime().UTC().Unix())
	if err != nil {
		if ok {
			return id, nil
		}
		return 0, err
	}
	if found, exists := lookup(idMap); exists {
		return found, nil
	}
	return 0, fmt.Errorf("lighter market %q not found on %s", sym, canonVenue)
}

func lighterOrderLimit(levels int) int { return min(250, max(50, levels*4)) }

func ParseLighterOrderBookForVenue(raw []byte, venue, symbol string, limit int, nowMs int64) (OrderBookSnapshot, error) {
	canonVenue := lighterCanonicalVenue(venue)
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var doc struct {
		Code int `json:"code"`
		Asks []struct {
			Price               string `json:"price"`
			RemainingBaseAmount string `json:"remaining_base_amount"`
			Size                string `json:"size"`
		} `json:"asks"`
		Bids []struct {
			Price               string `json:"price"`
			RemainingBaseAmount string `json:"remaining_base_amount"`
			Size                string `json:"size"`
		} `json:"bids"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return OrderBookSnapshot{}, fmt.Errorf("decode lighter orderBookOrders: %w", err)
	}
	if doc.Code != 0 && doc.Code != 200 {
		return OrderBookSnapshot{}, fmt.Errorf("lighter orderBookOrders status %d", doc.Code)
	}
	incomplete := false
	agg := func(rows []struct {
		Price               string `json:"price"`
		RemainingBaseAmount string `json:"remaining_base_amount"`
		Size                string `json:"size"`
	}, descending bool) []OrderBookLevel {
		byPx := make(map[float64]float64, len(rows))
		for _, r := range rows {
			px, okP := parseFloatStrict(r.Price)
			szStr := r.RemainingBaseAmount
			if strings.TrimSpace(szStr) == "" {
				szStr = r.Size
			}
			sz, okS := parseFloatStrict(szStr)
			if !okP || !okS || px <= 0 || sz <= 0 {
				continue
			}
			byPx[px] += sz
		}
		// A full order page proves the last requested aggregate only
		// when we saw a worse price beyond it, before truncating.
		if len(rows) >= lighterOrderLimit(limit) && len(byPx) <= limit {
			incomplete = true
		}
		out := make([]OrderBookLevel, 0, len(byPx))
		for px, sz := range byPx {
			out = append(out, OrderBookLevel{Price: px, Size: sz})
		}
		sort.Slice(out, func(i, j int) bool {
			if descending {
				return out[i].Price > out[j].Price
			}
			return out[i].Price < out[j].Price
		})
		if len(out) > limit {
			out = out[:limit]
		}
		var running float64
		for i := range out {
			running += out[i].Size
			out[i].Total = running
		}
		return out
	}
	bids := agg(doc.Bids, true)
	asks := agg(doc.Asks, false)
	if len(bids) == 0 && len(asks) == 0 {
		return OrderBookSnapshot{}, errors.New("lighter orderBookOrders returned empty book")
	}
	book := buildOrderBookSnapshot(canonVenue, symbol, nowMs, bids, asks, canonVenue)
	if incomplete {
		book.Quality = "incomplete"
	}
	return book, nil
}

// ParseLighterTrades decodes Lighter /api/v1/recentTrades responses into ascending TradeTicks.
func ParseLighterTrades(raw []byte) ([]TradeTick, error) {
	var doc struct {
		Code   int `json:"code"`
		Trades []struct {
			TradeID    int64  `json:"trade_id"`
			TradeIDStr string `json:"trade_id_str"`
			Price      string `json:"price"`
			Size       string `json:"size"`
			IsMakerAsk *bool  `json:"is_maker_ask"`
			Timestamp  int64  `json:"timestamp"`
		} `json:"trades"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("decode lighter recentTrades: %w", err)
	}
	out := make([]TradeTick, 0, len(doc.Trades))
	for _, r := range doc.Trades {
		px, okP := parseFloatStrict(r.Price)
		sz, okS := parseFloatStrict(r.Size)
		if !okP || !okS || px <= 0 || sz <= 0 {
			continue
		}
		side := lighterTradeSide(r.IsMakerAsk)
		id := strings.TrimSpace(r.TradeIDStr)
		if id == "" && r.TradeID > 0 {
			id = strconv.FormatInt(r.TradeID, 10)
		}
		ts := r.Timestamp
		if ts > 0 && ts < 1_000_000_000_000 {
			ts *= 1000
		}
		out = append(out, TradeTick{
			ID:    id,
			Time:  ts,
			Price: px,
			Size:  sz,
			Side:  side,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Time != out[j].Time {
			return out[i].Time < out[j].Time
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (c *upstreamClient) fetchLighterOrderBookForVenue(ctx context.Context, venue, symbol string, limit int, nowMs int64) (OrderBookSnapshot, error) {
	canonVenue := lighterCanonicalVenue(venue)
	marketID, err := c.resolveLighterMarketIDForVenue(ctx, canonVenue, symbol)
	if err != nil {
		return OrderBookSnapshot{}, err
	}
	orderLimit := lighterOrderLimit(limit)
	u := fmt.Sprintf("%s/api/v1/orderBookOrders?market_id=%d&limit=%d", lighterBaseURLForVenue(canonVenue), marketID, orderLimit)
	raw, err := c.get(ctx, u)
	if err != nil {
		return OrderBookSnapshot{}, err
	}
	return ParseLighterOrderBookForVenue(raw, canonVenue, normalizeLighterSymbol(symbol), limit, nowMs)
}

func (c *upstreamClient) fetchLighterTradesForVenue(ctx context.Context, venue, symbol string, limit int) ([]TradeTick, error) {
	canonVenue := lighterCanonicalVenue(venue)
	marketID, err := c.resolveLighterMarketIDForVenue(ctx, canonVenue, symbol)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	u := fmt.Sprintf("%s/api/v1/recentTrades?market_id=%d&limit=%d", lighterBaseURLForVenue(canonVenue), marketID, limit)
	raw, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}
	return ParseLighterTrades(raw)
}

func (c *upstreamClient) fetchLighterCandlesForVenue(ctx context.Context, venue, symbol, interval string, startSec, endSec int64, limit int) ([]Candle, error) {
	canonVenue := lighterCanonicalVenue(venue)
	marketID, err := c.resolveLighterMarketIDForVenue(ctx, canonVenue, symbol)
	if err != nil {
		return nil, err
	}
	res := lighterResolutionParam(interval)
	stepSec, _ := IntervalSeconds(res)
	if stepSec <= 0 {
		stepSec = 3600
	}
	wantStep, _ := IntervalSeconds(interval)
	if wantStep <= 0 {
		wantStep = stepSec
	}
	if endSec <= 0 {
		endSec = c.nowTime().UTC().Unix()
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 500 {
		limit = 500
	}
	ratio := int(wantStep / stepSec)
	if ratio < 1 {
		ratio = 1
	}
	if startSec <= 0 || startSec >= endSec {
		startSec = endSec - int64(limit)*wantStep
	}
	// Lighter caps each /api/v1/candles call at 500 raw bars; paginate backward when resampling
	// requires > 500 base bars (e.g., 3m/10m/30m/2h/8h/12h/1w).
	const lighterPageCap = 500
	const maxPages = 4
	needRaw := limit * ratio
	if ratio > 1 {
		needRaw += ratio
	}
	if needRaw > lighterPageCap*maxPages {
		needRaw = lighterPageCap * maxPages
	}

	baseURL := lighterBaseURLForVenue(canonVenue)
	collected := make([]Candle, 0, minInt(needRaw, lighterPageCap))
	cursorEnd := endSec
	for page := 0; page < maxPages; page++ {
		rem := needRaw - len(collected)
		if rem <= 0 {
			break
		}
		pageCount := rem
		if pageCount > lighterPageCap {
			pageCount = lighterPageCap
		}
		pageStart := startSec
		if minStart := cursorEnd - int64(pageCount)*stepSec; minStart > pageStart {
			pageStart = minStart
		}
		if pageStart >= cursorEnd {
			pageStart = cursorEnd - int64(pageCount)*stepSec
		}
		u := fmt.Sprintf("%s/api/v1/candles?market_id=%d&resolution=%s&start_timestamp=%d&end_timestamp=%d&count_back=%d",
			baseURL, marketID, url.QueryEscape(res), pageStart*1000, cursorEnd*1000, pageCount)
		raw, gErr := c.get(ctx, u)
		if gErr != nil {
			if page == 0 {
				return nil, gErr
			}
			break
		}
		batch, pErr := ParseLighterCandles(raw)
		if pErr != nil {
			if page == 0 {
				return nil, pErr
			}
			break
		}
		if len(batch) == 0 {
			break
		}
		collected = append(batch, collected...)
		earliest := batch[0].Time
		if len(batch) < lighterPageCap || earliest <= startSec || earliest >= cursorEnd {
			break
		}
		cursorEnd = earliest - stepSec
	}

	bars, err := sanitizeCandles(collected)
	if err != nil {
		return nil, err
	}
	if wantStep > stepSec && len(bars) > 0 {
		bars = resampleCandles(bars, wantStep)
	}
	if limit > 0 && len(bars) > limit {
		bars = bars[len(bars)-limit:]
	}
	return bars, nil
}

func (c *upstreamClient) fetchYahooCandles(ctx context.Context, symbol, interval string, _, _ int64, limit int) ([]Candle, error) {
	spec, ok := resolveYahooTicker(symbol)
	if !ok {
		return nil, fmt.Errorf("unsupported index benchmark %q", symbol)
	}
	yIv, yRange := yahooIntervalAndRange(interval, limit)
	u := fmt.Sprintf("%s%s?interval=%s&range=%s",
		yahooChartBaseURL, url.PathEscape(spec.YahooTicker), url.QueryEscape(yIv), url.QueryEscape(yRange))
	raw, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}
	bars, _, _, err := ParseYahooChart(raw)
	if err != nil {
		return nil, err
	}
	if targetStep, _ := IntervalSeconds(interval); targetStep > 0 {
		if srcStep, okStep := validIntervals[yIv]; okStep && targetStep > srcStep && len(bars) > 0 {
			bars = resampleCandles(bars, targetStep)
		}
	}
	if limit > 0 && len(bars) > limit {
		bars = bars[len(bars)-limit:]
	}
	return bars, nil
}

func fixtureLighterInstrumentsForVenue(venue string, nowSec int64) []Instrument {
	canonVenue := lighterCanonicalVenue(venue)
	items := []Instrument{
		{Venue: canonVenue, Symbol: "GBPUSD", Base: "GBPUSD", Quote: "USDC", AssetClass: "forex", Category: "forex", TickSize: 0.0001, LotSize: 1, MaxLeverage: 25, MarkPrice: 1.3013, PrevDayPrice: 1.3051, Change24hPct: -0.29, Volume24hUSD: 14200000, OpenInterestUSD: 4800000, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "EURUSD", Base: "EURUSD", Quote: "USDC", AssetClass: "forex", Category: "forex", TickSize: 0.0001, LotSize: 1, MaxLeverage: 25, MarkPrice: 1.0856, PrevDayPrice: 1.0891, Change24hPct: -0.32, Volume24hUSD: 28400000, OpenInterestUSD: 9100000, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "USDJPY", Base: "USDJPY", Quote: "USDC", AssetClass: "forex", Category: "forex", TickSize: 0.001, LotSize: 1, MaxLeverage: 25, MarkPrice: 161.195, PrevDayPrice: 161.012, Change24hPct: 0.11, Volume24hUSD: 19300000, OpenInterestUSD: 6200000, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "AUDUSD", Base: "AUDUSD", Quote: "USDC", AssetClass: "forex", Category: "forex", TickSize: 0.0001, LotSize: 1, MaxLeverage: 25, MarkPrice: 0.6542, PrevDayPrice: 0.6561, Change24hPct: -0.29, Volume24hUSD: 8400000, OpenInterestUSD: 2700000, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "XAU", Base: "XAU", Quote: "USDC", AssetClass: "commodity", Category: "commodities", TickSize: 0.1, LotSize: 0.01, MaxLeverage: 20, MarkPrice: 3782.62, PrevDayPrice: 3832.97, Change24hPct: -1.31, Volume24hUSD: 64100000, OpenInterestUSD: 21500000, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "XAG", Base: "XAG", Quote: "USDC", AssetClass: "commodity", Category: "commodities", TickSize: 0.01, LotSize: 0.1, MaxLeverage: 20, MarkPrice: 45.735, PrevDayPrice: 46.975, Change24hPct: -2.64, Volume24hUSD: 18900000, OpenInterestUSD: 7100000, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "WTI", Base: "WTI", Quote: "USDC", AssetClass: "commodity", Category: "commodities", TickSize: 0.01, LotSize: 0.1, MaxLeverage: 20, MarkPrice: 82.64, PrevDayPrice: 82.34, Change24hPct: 0.36, Volume24hUSD: 12400000, OpenInterestUSD: 4100000, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "SPX", Base: "SPX", Quote: "USDC", AssetClass: "index", Category: "indices", TickSize: 0.1, LotSize: 0.01, MaxLeverage: 20, MarkPrice: 7258.07, PrevDayPrice: 7257.08, Change24hPct: 0.01, Volume24hUSD: 45600000, OpenInterestUSD: 18200000, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "NDX", Base: "NDX", Quote: "USDC", AssetClass: "index", Category: "indices", TickSize: 0.1, LotSize: 0.01, MaxLeverage: 20, MarkPrice: 26852.44, PrevDayPrice: 26691.38, Change24hPct: 0.60, Volume24hUSD: 52300000, OpenInterestUSD: 19900000, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "NVDA", Base: "NVDA", Quote: "USDC", AssetClass: "equity", Category: "stocks", TickSize: 0.01, LotSize: 0.1, MaxLeverage: 10, MarkPrice: 130.75, PrevDayPrice: 130.50, Change24hPct: 0.19, Volume24hUSD: 33400000, OpenInterestUSD: 11200000, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "AAPL", Base: "AAPL", Quote: "USDC", AssetClass: "equity", Category: "stocks", TickSize: 0.01, LotSize: 0.1, MaxLeverage: 10, MarkPrice: 352.27, PrevDayPrice: 354.05, Change24hPct: -0.50, Volume24hUSD: 21500000, OpenInterestUSD: 8400000, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "TSLA", Base: "TSLA", Quote: "USDC", AssetClass: "equity", Category: "stocks", TickSize: 0.01, LotSize: 0.1, MaxLeverage: 10, MarkPrice: 349.02, PrevDayPrice: 364.70, Change24hPct: -4.30, Volume24hUSD: 27800000, OpenInterestUSD: 9300000, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "BTC", Base: "BTC", Quote: "USDC", AssetClass: "crypto_perp", Category: "crypto", TickSize: 0.5, LotSize: 0.001, MaxLeverage: 50, MarkPrice: 94500.0, PrevDayPrice: 93800.0, Change24hPct: 0.75, Volume24hUSD: 410000000, OpenInterestUSD: 145000000, SzDecimals: 5, AssetIndex: 1, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "ETH", Base: "ETH", Quote: "USDC", AssetClass: "crypto_perp", Category: "crypto", TickSize: 0.1, LotSize: 0.01, MaxLeverage: 50, MarkPrice: 3350.0, PrevDayPrice: 3310.0, Change24hPct: 1.21, Volume24hUSD: 215000000, OpenInterestUSD: 82000000, SzDecimals: 4, AssetIndex: 0, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "SOL", Base: "SOL", Quote: "USDC", AssetClass: "crypto_perp", Category: "crypto", TickSize: 0.01, LotSize: 0.01, MaxLeverage: 25, MarkPrice: 185.0, PrevDayPrice: 182.5, Change24hPct: 1.37, Volume24hUSD: 120000000, OpenInterestUSD: 42000000, SzDecimals: 3, AssetIndex: 2, UpdatedAt: nowSec},
		{Venue: canonVenue, Symbol: "ETH/USDC", Base: "ETH", Quote: "USDC", AssetClass: "crypto_spot", Category: "spot", TickSize: 0.01, LotSize: 0.0001, MaxLeverage: 1, MarkPrice: 3350.0, PrevDayPrice: 3310.0, Change24hPct: 1.21, Volume24hUSD: 18000000, OpenInterestUSD: 0, SzDecimals: 4, AssetIndex: 2048, UpdatedAt: nowSec},
	}
	return items
}

func fixtureYahooInstruments(nowSec int64) []Instrument {
	out := make([]Instrument, 0, len(curatedYahooBenchmarks))
	for _, spec := range curatedYahooBenchmarks {
		chg := 0.0
		if spec.FixturePrev > 0 {
			chg = ((spec.FixturePx - spec.FixturePrev) / spec.FixturePrev) * 100.0
		}
		out = append(out, Instrument{
			Venue:        VenueYahoo,
			Symbol:       spec.Symbol,
			Base:         spec.Base,
			Quote:        spec.Quote,
			AssetClass:   spec.AssetClass,
			Category:     spec.Category,
			TickSize:     0.01,
			LotSize:      1,
			MarkPrice:    spec.FixturePx,
			PrevDayPrice: spec.FixturePrev,
			Change24hPct: round2(chg),
			UpdatedAt:    nowSec,
		})
	}
	return out
}

func (s *Service) applyLighterLiveStatsOverlay(venue string, items []Instrument) []Instrument {
	if s == nil || len(items) == 0 {
		return items
	}
	canonVenue := lighterCanonicalVenue(venue)
	s.lighterStatsMu.RLock()
	bySym := s.lighterLiveStats[canonVenue]
	if len(bySym) == 0 {
		s.lighterStatsMu.RUnlock()
		return items
	}
	out := make([]Instrument, len(items))
	copy(out, items)
	for i := range out {
		if st, ok := bySym[out[i].Symbol]; ok && st.UpdatedAtSec >= out[i].UpdatedAt {
			if st.MarkPrice > 0 {
				out[i].MarkPrice = st.MarkPrice
			} else if st.LastTradePrice > 0 {
				out[i].MarkPrice = st.LastTradePrice
			}
			out[i].FundingKnown = st.FundingKnown && st.MarkPrice > 0
			out[i].FundingRate = st.FundingRate
			out[i].Funding8hRate = st.FundingRate * 8
			if st.OpenInterestUSD > 0 {
				out[i].OpenInterestUSD = st.OpenInterestUSD
			}
			if st.Volume24hUSD > 0 {
				out[i].Volume24hUSD = st.Volume24hUSD
			}
			if st.Change24hPct != 0 {
				out[i].Change24hPct = st.Change24hPct
			}
			if st.UpdatedAtSec > out[i].UpdatedAt {
				out[i].UpdatedAt = st.UpdatedAtSec
			}
		}
	}
	s.lighterStatsMu.RUnlock()
	return out
}

func (s *Service) listLighterInstrumentsForVenue(ctx context.Context, venue string) ([]Instrument, error) {
	canonVenue := lighterCanonicalVenue(venue)
	nowSec := s.now().UTC().Unix()
	if s.fixtureMode {
		return fixtureLighterInstrumentsForVenue(canonVenue, nowSec), nil
	}
	if cached, ok := s.lighterCatalogCache.get(canonVenue); ok && len(cached) > 0 {
		return s.applyLighterLiveStatsOverlay(canonVenue, cached), nil
	}
	val, err := s.flight.Do(ctx, "catalog:"+canonVenue, func(ctx context.Context) (any, error) {
		if cached, ok := s.lighterCatalogCache.get(canonVenue); ok && len(cached) > 0 {
			return cached, nil
		}
		fetchCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		items, _, err := s.client.fetchLighterCatalogForVenue(fetchCtx, canonVenue, s.now().UTC().Unix())
		if err != nil {
			return nil, err
		}
		s.lighterCatalogCache.set(canonVenue, items, 60*time.Second)
		s.lighterStatsMu.Lock()
		if s.lighterLastGood == nil {
			s.lighterLastGood = make(map[string][]Instrument)
		}
		s.lighterLastGood[canonVenue] = append([]Instrument(nil), items...)
		s.lighterStatsMu.Unlock()
		return items, nil
	})
	if err != nil {
		// Never fabricate fake fixture prices on upstream errors in live mode;
		// serve real last-known live catalog if previously fetched, else return the honest error.
		s.lighterStatsMu.RLock()
		lastGood := append([]Instrument(nil), s.lighterLastGood[canonVenue]...)
		s.lighterStatsMu.RUnlock()
		if len(lastGood) > 0 {
			return s.applyLighterLiveStatsOverlay(canonVenue, lastGood), nil
		}
		return nil, err
	}
	return s.applyLighterLiveStatsOverlay(canonVenue, val.([]Instrument)), nil
}

func (s *Service) listYahooInstruments(ctx context.Context) ([]Instrument, error) {
	nowSec := s.now().UTC().Unix()
	if s.fixtureMode {
		return fixtureYahooInstruments(nowSec), nil
	}
	if cached, ok := s.yahooCatalogCache.get("yahoo"); ok && len(cached) > 0 {
		return cached, nil
	}
	val, err := s.flight.Do(ctx, "catalog:yahoo", func(ctx context.Context) (any, error) {
		if cached, ok := s.yahooCatalogCache.get("yahoo"); ok && len(cached) > 0 {
			return cached, nil
		}
		fetchCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		out := make([]Instrument, len(curatedYahooBenchmarks))
		var wg sync.WaitGroup
		ts := s.now().UTC().Unix()
		for i, spec := range curatedYahooBenchmarks {
			wg.Add(1)
			go func(idx int, sp yahooBenchmarkSpec) {
				defer wg.Done()
				u := fmt.Sprintf("%s%s?interval=1d&range=5d", yahooChartBaseURL, url.PathEscape(sp.YahooTicker))
				px, prev := 0.0, 0.0
				if raw, gErr := s.client.get(fetchCtx, u); gErr == nil {
					if bars, lp, pc, pErr := ParseYahooChart(raw); pErr == nil {
						px = lp
						prev = pc
						if prev <= 0 && len(bars) >= 2 {
							prev = bars[len(bars)-2].Close
						}
					}
				}
				chg := 0.0
				if px > 0 && prev > 0 {
					chg = ((px - prev) / prev) * 100.0
				}
				out[idx] = Instrument{
					Venue:        VenueYahoo,
					Symbol:       sp.Symbol,
					Base:         sp.Base,
					Quote:        sp.Quote,
					AssetClass:   sp.AssetClass,
					Category:     sp.Category,
					TickSize:     0.01,
					LotSize:      1,
					MarkPrice:    px,
					PrevDayPrice: prev,
					Change24hPct: round2(chg),
					UpdatedAt:    ts,
				}
			}(i, spec)
		}
		wg.Wait()
		hasAny := false
		for _, inst := range out {
			if inst.MarkPrice > 0 {
				hasAny = true
				break
			}
		}
		if !hasAny {
			return nil, errors.New("yahoo benchmark quotes unavailable")
		}
		s.yahooCatalogCache.set("yahoo", out, 60*time.Second)
		s.lighterStatsMu.Lock()
		s.yahooLastGood = append([]Instrument(nil), out...)
		s.lighterStatsMu.Unlock()
		return out, nil
	})
	if err != nil {
		s.lighterStatsMu.RLock()
		lastGood := append([]Instrument(nil), s.yahooLastGood...)
		s.lighterStatsMu.RUnlock()
		if len(lastGood) > 0 {
			return lastGood, nil
		}
		return nil, err
	}
	return val.([]Instrument), nil
}

func lighterTradeSide(makerAsk *bool) string {
	if makerAsk == nil {
		return "unknown"
	}
	if *makerAsk {
		return "buy"
	}
	return "sell"
}
