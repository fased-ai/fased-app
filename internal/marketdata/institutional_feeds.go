package marketdata

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	cftcCOTCacheTTL       = 6 * time.Hour
	treasuryYieldCacheTTL = 1 * time.Hour
	spotETFFlowCacheTTL   = 30 * time.Minute
	btcOnchainCacheTTL    = 5 * time.Minute
	multiChainDEXPoolTTL  = 5 * time.Minute
)

// SupportedGeckoChains maps canonical Fased multi-chain DEX network IDs to GeckoTerminal network slugs.
var SupportedGeckoChains = map[string]string{
	"eth":         "eth",
	"ethereum":    "eth",
	"base":        "base",
	"arbitrum":    "arbitrum",
	"arb":         "arbitrum",
	"bsc":         "bsc",
	"polygon":     "polygon_pos",
	"polygon_pos": "polygon_pos",
	"optimism":    "optimism",
	"op":          "optimism",
	"avax":        "avax",
	"avalanche":   "avax",
}

// MultiChainDEXPool describes one DEX liquidity pool on an EVM/L2 network via GeckoTerminal.
type MultiChainDEXPool struct {
	Chain        string  `json:"chain"`
	PoolAddress  string  `json:"poolAddress"`
	Symbol       string  `json:"symbol"` // canonical VenueDEX chart symbol: "<chain>:<poolAddress>"
	Name         string  `json:"name"`
	DEX          string  `json:"dex,omitempty"`
	PriceUSD     float64 `json:"priceUsd,omitempty"`
	Change24hPct float64 `json:"change24hPct,omitempty"`
	Volume24hUSD float64 `json:"volume24hUsd,omitempty"`
	LiquidityUSD float64 `json:"liquidityUsd,omitempty"`
	FDVUSD       float64 `json:"fdvUsd,omitempty"`
}

// NormalizeGeckoChain maps aliases to canonical GeckoTerminal network slugs.
func NormalizeGeckoChain(raw string) (string, bool) {
	slug, ok := SupportedGeckoChains[strings.ToLower(strings.TrimSpace(raw))]
	return slug, ok
}

// ParseDEXSymbol splits a VenueDEX chart symbol ("<chain>:<pool>") into canonical GeckoTerminal network + pool address.
func ParseDEXSymbol(symbol string) (chain, pool string, ok bool) {
	parts := strings.SplitN(strings.TrimSpace(symbol), ":", 2)
	if len(parts) != 2 {
		return "", "", false
	}
	c, valid := NormalizeGeckoChain(parts[0])
	p := strings.TrimSpace(parts[1])
	if !valid || len(p) < 10 || len(p) > 64 {
		return "", "", false
	}
	return c, p, true
}

// ListMultiChainDEXPools returns trending or search-matched pools on Base, Arbitrum, Ethereum, BSC, Polygon, Optimism, or Avax.
func (s *Service) ListMultiChainDEXPools(ctx context.Context, rawChain, query string) ([]MultiChainDEXPool, error) {
	if !s.sourceEnabled(VenueDEX) {
		return nil, ErrDisabled
	}
	chain, ok := NormalizeGeckoChain(rawChain)
	if !ok {
		chain = "base"
	}
	q := strings.TrimSpace(query)
	if s.fixtureMode {
		return []MultiChainDEXPool{
			{
				Chain:        chain,
				PoolAddress:  "0x4200000000000000000000000000000000000006",
				Symbol:       chain + ":0x4200000000000000000000000000000000000006",
				Name:         "WETH / USDC",
				DEX:          "uniswap_v3",
				PriceUSD:     1434.4,
				Change24hPct: -1.23,
				Volume24hUSD: 48_200_000,
				LiquidityUSD: 91_400_000,
				FDVUSD:       172_000_000_000,
			},
		}, nil
	}
	cacheKey := fmt.Sprintf("dexpools:%s:%s", chain, strings.ToLower(q))
	if s.dexPoolCache != nil {
		if hit, ok := s.dexPoolCache.get(cacheKey); ok && len(hit) > 0 {
			return hit, nil
		}
	}
	val, err := s.flight.Do(ctx, cacheKey, func(ctx context.Context) (any, error) {
		if s.cfg.QuotaCheckFunc != nil {
			if qErr := s.cfg.QuotaCheckFunc("geckoterminal", "dex_pools"); qErr != nil {
				return nil, qErr
			}
		}
		fCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		u := fmt.Sprintf("https://api.geckoterminal.com/api/v2/networks/%s/trending_pools?page=1", url.PathEscape(chain))
		if q != "" {
			u = fmt.Sprintf("https://api.geckoterminal.com/api/v2/search/pools?query=%s&network=%s&page=1",
				url.QueryEscape(q), url.QueryEscape(chain))
		}
		raw, gErr := s.client.get(fCtx, u)
		if gErr != nil {
			return nil, gErr
		}
		if s.cfg.QuotaRecordFunc != nil {
			s.cfg.QuotaRecordFunc("geckoterminal", "dex_pools", "api.geckoterminal.com", 1)
		}
		pools, pErr := ParseGeckoTerminalPoolList(raw, chain)
		if pErr != nil {
			return nil, pErr
		}
		if s.dexPoolCache != nil && len(pools) > 0 {
			s.dexPoolCache.set(cacheKey, pools, multiChainDEXPoolTTL)
		}
		return pools, nil
	})
	if err != nil {
		return nil, err
	}
	out, _ := val.([]MultiChainDEXPool)
	return out, nil
}

// ParseGeckoTerminalPoolList decodes GeckoTerminal trending_pools / search/pools / tokens/{mint}/pools JSON responses.
func ParseGeckoTerminalPoolList(raw []byte, defaultChain string) ([]MultiChainDEXPool, error) {
	var doc struct {
		Data []struct {
			ID         string `json:"id"`
			Attributes struct {
				Address           string `json:"address"`
				Name              string `json:"name"`
				BaseTokenPriceUSD string `json:"base_token_price_usd"`
				FDVUSD            string `json:"fdv_usd"`
				ReserveInUSD      string `json:"reserve_in_usd"`
				PriceChangePct    struct {
					H24 string `json:"h24"`
				} `json:"price_change_percentage"`
				VolumeUSD struct {
					H24 string `json:"h24"`
				} `json:"volume_usd"`
			} `json:"attributes"`
			Relationships struct {
				DEX struct {
					Data struct {
						ID string `json:"id"`
					} `json:"data"`
				} `json:"dex"`
			} `json:"relationships"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := make([]MultiChainDEXPool, 0, len(doc.Data))
	seen := make(map[string]bool, len(doc.Data))
	for _, row := range doc.Data {
		addr := strings.TrimSpace(row.Attributes.Address)
		if addr == "" && strings.Contains(row.ID, "_") {
			addr = strings.TrimSpace(row.ID[strings.LastIndex(row.ID, "_")+1:])
		}
		if addr == "" || seen[strings.ToLower(addr)] {
			continue
		}
		seen[strings.ToLower(addr)] = true
		px, _ := parseFloatStrict(row.Attributes.BaseTokenPriceUSD)
		chg, _ := parseSignedFloatStrict(row.Attributes.PriceChangePct.H24)
		vol, _ := parseFloatStrict(row.Attributes.VolumeUSD.H24)
		liq, _ := parseFloatStrict(row.Attributes.ReserveInUSD)
		fdv, _ := parseFloatStrict(row.Attributes.FDVUSD)
		out = append(out, MultiChainDEXPool{
			Chain:        defaultChain,
			PoolAddress:  addr,
			Symbol:       defaultChain + ":" + addr,
			Name:         strings.TrimSpace(row.Attributes.Name),
			DEX:          strings.TrimSpace(row.Relationships.DEX.Data.ID),
			PriceUSD:     px,
			Change24hPct: chg,
			Volume24hUSD: vol,
			LiquidityUSD: liq,
			FDVUSD:       fdv,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Volume24hUSD != out[j].Volume24hUSD {
			return out[i].Volume24hUSD > out[j].Volume24hUSD
		}
		return out[i].LiquidityUSD > out[j].LiquidityUSD
	})
	if len(out) > 20 {
		out = out[:20]
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 2. CFTC Commitments of Traders (COT) Weekly Institutional Positioning
// ---------------------------------------------------------------------------

// CFTCCOTContract summarizes weekly institutional/non-commercial futures positioning for one macro or crypto benchmark.
type CFTCCOTContract struct {
	Code            string  `json:"code"`
	Symbol          string  `json:"symbol"`
	Name            string  `json:"name"`
	Category        string  `json:"category"` // crypto | indices | forex | commodities
	ReportDate      string  `json:"reportDate"`
	OpenInterest    float64 `json:"openInterest"`
	LongContracts   float64 `json:"longContracts"`
	ShortContracts  float64 `json:"shortContracts"`
	NetContracts    float64 `json:"netContracts"`
	WeeklyNetChange float64 `json:"weeklyNetChange"`
	NetPctOI        float64 `json:"netPctOi"`
}

// CFTCCOTSnapshot bundles weekly CFTC COT institutional positioning across crypto, FX, index, and commodity futures.
type CFTCCOTSnapshot struct {
	Contracts []CFTCCOTContract `json:"contracts"`
	Source    string            `json:"source"`
	Fixture   bool              `json:"fixture,omitempty"`
	UpdatedAt int64             `json:"updatedAt"`
}

type cotSpec struct {
	code     string
	symbol   string
	name     string
	category string
	isTFF    bool
}

var cftcTrackedContracts = []cotSpec{
	{code: "133741", symbol: "BTC", name: "CME Bitcoin Futures", category: "crypto", isTFF: true},
	{code: "146021", symbol: "ETH", name: "CME Ether Futures", category: "crypto", isTFF: true},
	{code: "13874A", symbol: "SPX", name: "E-Mini S&P 500", category: "indices", isTFF: true},
	{code: "099741", symbol: "EUR", name: "Euro FX", category: "forex", isTFF: true},
	{code: "097741", symbol: "JPY", name: "Japanese Yen", category: "forex", isTFF: true},
	{code: "096742", symbol: "GBP", name: "British Pound", category: "forex", isTFF: true},
	{code: "088691", symbol: "GOLD", name: "COMEX Gold", category: "commodities", isTFF: false},
	{code: "084691", symbol: "SILVER", name: "COMEX Silver", category: "commodities", isTFF: false},
	{code: "067651", symbol: "WTI", name: "NYMEX WTI Crude", category: "commodities", isTFF: false},
}

// ParseCFTCSocrataRows decodes CFTC Socrata TFF (gpe5-46if) or Legacy (6dca-aqww) JSON rows into contract positioning.
func ParseCFTCSocrataRows(tffRaw, legacyRaw []byte) []CFTCCOTContract {
	type socrataRow struct {
		Code          string `json:"cftc_contract_market_code"`
		Date          string `json:"report_date_as_yyyy_mm_dd"`
		OpenInterest  string `json:"open_interest_all"`
		LevMoneyLong  string `json:"lev_money_positions_long"`
		LevMoneyShort string `json:"lev_money_positions_short"`
		AssetMgrLong  string `json:"asset_mgr_positions_long"`
		AssetMgrShort string `json:"asset_mgr_positions_short"`
		NonCommLong   string `json:"noncomm_positions_long_all"`
		NonCommShort  string `json:"noncomm_positions_short_all"`
	}
	var tffRows, legRows []socrataRow
	if len(tffRaw) > 0 {
		_ = json.Unmarshal(tffRaw, &tffRows)
	}
	if len(legacyRaw) > 0 {
		_ = json.Unmarshal(legacyRaw, &legRows)
	}
	byCode := make(map[string][]socrataRow, 16)
	for _, r := range append(tffRows, legRows...) {
		c := strings.TrimSpace(r.Code)
		if c != "" {
			byCode[c] = append(byCode[c], r)
		}
	}
	parseNum := func(s string) float64 {
		v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
		return v
	}
	out := make([]CFTCCOTContract, 0, len(cftcTrackedContracts))
	for _, spec := range cftcTrackedContracts {
		rows := byCode[spec.code]
		if len(rows) == 0 {
			continue
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Date > rows[j].Date })
		extract := func(r socrataRow) (long, short, oi float64) {
			oi = parseNum(r.OpenInterest)
			if spec.isTFF {
				// Combine Asset Manager + Leveraged Funds for financial/crypto futures positioning.
				long = parseNum(r.AssetMgrLong) + parseNum(r.LevMoneyLong)
				short = parseNum(r.AssetMgrShort) + parseNum(r.LevMoneyShort)
			} else {
				long = parseNum(r.NonCommLong)
				short = parseNum(r.NonCommShort)
			}
			return
		}
		longCur, shortCur, oiCur := extract(rows[0])
		netCur := longCur - shortCur
		var wow float64
		if len(rows) >= 2 {
			longPrev, shortPrev, _ := extract(rows[1])
			wow = netCur - (longPrev - shortPrev)
		}
		netPct := 0.0
		if oiCur > 0 {
			netPct = (netCur / oiCur) * 100.0
		}
		reportDate := strings.TrimSpace(rows[0].Date)
		if len(reportDate) >= 10 {
			reportDate = reportDate[:10]
		}
		out = append(out, CFTCCOTContract{
			Code:            spec.code,
			Symbol:          spec.symbol,
			Name:            spec.name,
			Category:        spec.category,
			ReportDate:      reportDate,
			OpenInterest:    oiCur,
			LongContracts:   longCur,
			ShortContracts:  shortCur,
			NetContracts:    netCur,
			WeeklyNetChange: wow,
			NetPctOI:        math.Round(netPct*100) / 100,
		})
	}
	return out
}

// GetCFTCCOT returns weekly CFTC Commitments of Traders positioning cached for 6 hours.
func (s *Service) GetCFTCCOT(ctx context.Context) (CFTCCOTSnapshot, error) {
	nowSec := s.now().UTC().Unix()
	if s.fixtureMode {
		return CFTCCOTSnapshot{
			Contracts: []CFTCCOTContract{
				{Code: "133741", Symbol: "BTC", Name: "CME Bitcoin Futures", Category: "crypto", ReportDate: "2026-12-08", OpenInterest: 34200, LongContracts: 21500, ShortContracts: 16200, NetContracts: 5300, WeeklyNetChange: 840, NetPctOI: 15.5},
				{Code: "088691", Symbol: "GOLD", Name: "COMEX Gold", Category: "commodities", ReportDate: "2026-12-08", OpenInterest: 512000, LongContracts: 318000, ShortContracts: 94000, NetContracts: 224000, WeeklyNetChange: 12400, NetPctOI: 43.75},
				{Code: "13874A", Symbol: "SPX", Name: "E-Mini S&P 500", Category: "indices", ReportDate: "2026-12-08", OpenInterest: 2140000, LongContracts: 1180000, ShortContracts: 1090000, NetContracts: 90000, WeeklyNetChange: -14500, NetPctOI: 4.21},
			},
			Source:    "fixture",
			Fixture:   true,
			UpdatedAt: nowSec,
		}, nil
	}
	if s.cotCache != nil {
		if hit, ok := s.cotCache.get("cftc:cot"); ok {
			return hit, nil
		}
	}
	val, err := s.flight.Do(ctx, "cftc:cot", func(ctx context.Context) (any, error) {
		if s.cfg.QuotaCheckFunc != nil {
			if qErr := s.cfg.QuotaCheckFunc("cftc_cot", "intel"); qErr != nil {
				return nil, qErr
			}
		}
		fCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		var tffRaw, legRaw []byte
		var tffErr, legErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			tffURL := "https://publicreporting.cftc.gov/resource/gpe5-46if.json?$where=cftc_contract_market_code%20in(%27133741%27,%27146021%27,%2713874A%27,%27099741%27,%27097741%27,%27096742%27)&$order=report_date_as_yyyy_mm_dd%20DESC&$limit=24"
			tffRaw, tffErr = s.client.get(fCtx, tffURL)
		}()
		go func() {
			defer wg.Done()
			legURL := "https://publicreporting.cftc.gov/resource/6dca-aqww.json?$where=cftc_contract_market_code%20in(%27088691%27,%27084691%27,%27067651%27)&$order=report_date_as_yyyy_mm_dd%20DESC&$limit=12"
			legRaw, legErr = s.client.get(fCtx, legURL)
		}()
		wg.Wait()
		if tffErr != nil && legErr != nil {
			return nil, tffErr
		}
		if s.cfg.QuotaRecordFunc != nil {
			s.cfg.QuotaRecordFunc("cftc_cot", "intel", "publicreporting.cftc.gov", 2)
		}
		contracts := ParseCFTCSocrataRows(tffRaw, legRaw)
		if len(contracts) == 0 {
			return nil, errors.New("cftc cot returned no tracked contracts")
		}
		snap := CFTCCOTSnapshot{
			Contracts: contracts,
			Source:    "cftc",
			UpdatedAt: nowSec,
		}
		if s.cotCache != nil {
			s.cotCache.set("cftc:cot", snap, cftcCOTCacheTTL)
		}
		return snap, nil
	})
	if err != nil {
		return CFTCCOTSnapshot{}, err
	}
	snap, _ := val.(CFTCCOTSnapshot)
	return snap, nil
}

// ---------------------------------------------------------------------------
// 3. U.S. Treasury Daily Par Yield Curve (1M..30Y + 2s10s / 3m10s Spreads)
// ---------------------------------------------------------------------------

// TreasuryYieldPoint represents one day's U.S. Treasury par yield curve across standard maturities.
type TreasuryYieldPoint struct {
	Date        string  `json:"date"`
	Y1M         float64 `json:"y1m,omitempty"`
	Y3M         float64 `json:"y3m,omitempty"`
	Y6M         float64 `json:"y6m,omitempty"`
	Y1Y         float64 `json:"y1y,omitempty"`
	Y2Y         float64 `json:"y2y,omitempty"`
	Y3Y         float64 `json:"y3y,omitempty"`
	Y5Y         float64 `json:"y5y,omitempty"`
	Y7Y         float64 `json:"y7y,omitempty"`
	Y10Y        float64 `json:"y10y,omitempty"`
	Y20Y        float64 `json:"y20y,omitempty"`
	Y30Y        float64 `json:"y30y,omitempty"`
	Spread2s10s float64 `json:"spread2s10sBps"`
	Spread3m10s float64 `json:"spread3m10sBps"`
}

// TreasuryYieldCurveSnapshot bundles latest U.S. Treasury curve metrics and recent daily history.
type TreasuryYieldCurveSnapshot struct {
	Latest        TreasuryYieldPoint   `json:"latest"`
	Inverted2s10s bool                 `json:"inverted2s10s"`
	Inverted3m10s bool                 `json:"inverted3m10s"`
	History       []TreasuryYieldPoint `json:"history"`
	Source        string               `json:"source"`
	Fixture       bool                 `json:"fixture,omitempty"`
	UpdatedAt     int64                `json:"updatedAt"`
}

// ParseTreasuryYieldCSV parses home.treasury.gov daily-treasury-rates.csv into chronological TreasuryYieldPoints.
func ParseTreasuryYieldCSV(raw []byte) ([]TreasuryYieldPoint, error) {
	r := csv.NewReader(strings.NewReader(string(raw)))
	r.FieldsPerRecord = -1
	header, err := r.Read()
	if err != nil {
		return nil, err
	}
	col := make(map[string]int, len(header))
	for i, h := range header {
		key := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))
		col[key] = i
	}
	readFloat := func(rec []string, key string) float64 {
		idx, ok := col[key]
		if !ok || idx >= len(rec) {
			return 0
		}
		v, _ := strconv.ParseFloat(strings.TrimSpace(rec[idx]), 64)
		return v
	}
	out := make([]TreasuryYieldPoint, 0, 64)
	for {
		rec, rErr := r.Read()
		if rErr == io.EOF {
			break
		}
		if rErr != nil || len(rec) == 0 {
			continue
		}
		rawDate := strings.TrimSpace(rec[0])
		if rawDate == "" {
			continue
		}
		isoDate := rawDate
		if tm, pErr := time.Parse("01/02/2006", rawDate); pErr == nil {
			isoDate = tm.Format("2006-01-02")
		}
		pt := TreasuryYieldPoint{
			Date: isoDate,
			Y1M:  readFloat(rec, "1 mo"),
			Y3M:  readFloat(rec, "3 mo"),
			Y6M:  readFloat(rec, "6 mo"),
			Y1Y:  readFloat(rec, "1 yr"),
			Y2Y:  readFloat(rec, "2 yr"),
			Y3Y:  readFloat(rec, "3 yr"),
			Y5Y:  readFloat(rec, "5 yr"),
			Y7Y:  readFloat(rec, "7 yr"),
			Y10Y: readFloat(rec, "10 yr"),
			Y20Y: readFloat(rec, "20 yr"),
			Y30Y: readFloat(rec, "30 yr"),
		}
		if pt.Y10Y > 0 && pt.Y2Y > 0 {
			pt.Spread2s10s = math.Round((pt.Y10Y-pt.Y2Y)*10000) / 100
		}
		if pt.Y10Y > 0 && pt.Y3M > 0 {
			pt.Spread3m10s = math.Round((pt.Y10Y-pt.Y3M)*10000) / 100
		}
		if pt.Y2Y == 0 && pt.Y10Y == 0 {
			continue
		}
		out = append(out, pt)
	}
	if len(out) == 0 {
		return nil, errors.New("treasury yield csv contained no data rows")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out, nil
}

// GetTreasuryYieldCurve returns the U.S. Treasury daily par yield curve cached for 1 hour.
func (s *Service) GetTreasuryYieldCurve(ctx context.Context, days int) (TreasuryYieldCurveSnapshot, error) {
	if days <= 0 || days > 180 {
		days = 30
	}
	now := s.now().UTC()
	nowSec := now.Unix()
	if s.fixtureMode {
		latest := TreasuryYieldPoint{
			Date: now.Format("2006-01-02"), Y1M: 4.32, Y3M: 4.30, Y6M: 4.21, Y1Y: 4.10,
			Y2Y: 4.02, Y3Y: 4.05, Y5Y: 4.12, Y7Y: 4.21, Y10Y: 4.31, Y20Y: 4.58, Y30Y: 4.52,
			Spread2s10s: 29, Spread3m10s: 1,
		}
		return TreasuryYieldCurveSnapshot{
			Latest:        latest,
			Inverted2s10s: latest.Spread2s10s < 0,
			Inverted3m10s: latest.Spread3m10s < 0,
			History:       []TreasuryYieldPoint{latest},
			Source:        "fixture",
			Fixture:       true,
			UpdatedAt:     nowSec,
		}, nil
	}
	cacheKey := fmt.Sprintf("treasury:yields:%d", days)
	if s.treasuryCache != nil {
		if hit, ok := s.treasuryCache.get(cacheKey); ok {
			return hit, nil
		}
	}
	val, err := s.flight.Do(ctx, cacheKey, func(ctx context.Context) (any, error) {
		if s.cfg.QuotaCheckFunc != nil {
			if qErr := s.cfg.QuotaCheckFunc("us_treasury", "intel"); qErr != nil {
				return nil, qErr
			}
		}
		fCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		year := now.Year()
		fetchYear := func(y int) ([]TreasuryYieldPoint, error) {
			u := fmt.Sprintf("https://home.treasury.gov/resource-center/data-chart-center/interest-rates/daily-treasury-rates.csv/%d/all?type=daily_treasury_yield_curve&field_tdr_date_value=%d&page&_format=csv", y, y)
			raw, gErr := s.client.get(fCtx, u)
			if gErr != nil {
				return nil, gErr
			}
			return ParseTreasuryYieldCSV(raw)
		}
		pts, yErr := fetchYear(year)
		if yErr != nil || len(pts) < 5 {
			if prevPts, pErr := fetchYear(year - 1); pErr == nil && len(prevPts) > 0 {
				byDate := make(map[string]TreasuryYieldPoint, len(prevPts)+len(pts))
				for _, pt := range prevPts {
					byDate[pt.Date] = pt
				}
				for _, pt := range pts {
					byDate[pt.Date] = pt
				}
				pts = make([]TreasuryYieldPoint, 0, len(byDate))
				for _, pt := range byDate {
					pts = append(pts, pt)
				}
				sort.Slice(pts, func(i, j int) bool { return pts[i].Date < pts[j].Date })
				yErr = nil
			}
		}
		if yErr != nil && len(pts) == 0 {
			return nil, yErr
		}
		if s.cfg.QuotaRecordFunc != nil {
			s.cfg.QuotaRecordFunc("us_treasury", "intel", "home.treasury.gov", 1)
		}
		if len(pts) > days {
			pts = pts[len(pts)-days:]
		}
		latest := pts[len(pts)-1]
		snap := TreasuryYieldCurveSnapshot{
			Latest:        latest,
			Inverted2s10s: latest.Spread2s10s < 0,
			Inverted3m10s: latest.Spread3m10s < 0,
			History:       pts,
			Source:        "us_treasury",
			UpdatedAt:     nowSec,
		}
		if s.treasuryCache != nil {
			s.treasuryCache.set(cacheKey, snap, treasuryYieldCacheTTL)
		}
		return snap, nil
	})
	if err != nil {
		return TreasuryYieldCurveSnapshot{}, err
	}
	snap, _ := val.(TreasuryYieldCurveSnapshot)
	return snap, nil
}

// ---------------------------------------------------------------------------
// 4. BTC & ETH Spot ETF Daily Net Flows (Farside Investors Public Tables)
// ---------------------------------------------------------------------------

// ETFFlowDay represents one trading day's spot ETF net flow breakdown (USD millions).
type ETFFlowDay struct {
	Date       string             `json:"date"`
	TotalFlowM float64            `json:"totalFlowM"`
	ByIssuerM  map[string]float64 `json:"byIssuerM,omitempty"`
}

// SpotETFFlowSeries summarizes recent & cumulative flows for BTC or ETH spot ETFs.
type SpotETFFlowSeries struct {
	Asset           string       `json:"asset"` // BTC | ETH
	Issuers         []string     `json:"issuers"`
	LatestDate      string       `json:"latestDate"`
	LatestTotalM    float64      `json:"latestTotalM"`
	Flow5dM         float64      `json:"flow5dM"`
	CumulativeFlowM float64      `json:"cumulativeFlowM"`
	Days            []ETFFlowDay `json:"days"`
}

// SpotETFTickerQuote summarizes live public market activity for a U.S. Spot Crypto ETF
// (used as an honest zero-key fallback when Farside HTML tables are behind bot-protection).
type SpotETFTickerQuote struct {
	Symbol    string  `json:"symbol"`
	Asset     string  `json:"asset"` // BTC | ETH
	Price     float64 `json:"price"`
	ChangePct float64 `json:"changePct"`
	VolumeUSD float64 `json:"volumeUsd"`
	Date      string  `json:"date,omitempty"`
}

// SpotETFFlowsSnapshot bundles daily BTC & ETH Spot ETF institutional flows or live ETF activity.
type SpotETFFlowsSnapshot struct {
	BTC       *SpotETFFlowSeries   `json:"btc,omitempty"`
	ETH       *SpotETFFlowSeries   `json:"eth,omitempty"`
	Tickers   []SpotETFTickerQuote `json:"tickers,omitempty"`
	Source    string               `json:"source"`
	Fixture   bool                 `json:"fixture,omitempty"`
	UpdatedAt int64                `json:"updatedAt"`
}

var (
	htmlTrRe   = regexp.MustCompile(`(?is)<tr[^>]*>(.*?)</tr>`)
	htmlCellRe = regexp.MustCompile(`(?is)<t[dh][^>]*>(.*?)</t[dh]>`)
	htmlTagRe  = regexp.MustCompile(`(?is)<[^>]+>`)
)

func parseFarsideFloat(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, ",", "")
	s = strings.ReplaceAll(s, "$", "")
	s = strings.ReplaceAll(s, "\u00a0", "")
	if s == "" || s == "-" || s == "—" || strings.EqualFold(s, "n/a") {
		return 0, false
	}
	neg := false
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		neg = true
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	if neg {
		v = -math.Abs(v)
	}
	return v, true
}

// ParseFarsideETFHTML parses the public Farside BTC/ETH ETF HTML flow table into structured daily rows.
func ParseFarsideETFHTML(raw []byte, asset string) (*SpotETFFlowSeries, error) {
	rows := htmlTrRe.FindAllStringSubmatch(string(raw), -1)
	if len(rows) == 0 {
		return nil, errors.New("no table rows found in ETF flow page")
	}
	var issuers []string
	var totalColIdx = -1
	var days []ETFFlowDay
	var cumulative float64
	cleanCell := func(s string) string {
		s = htmlTagRe.ReplaceAllString(s, " ")
		s = strings.ReplaceAll(s, "&nbsp;", " ")
		s = strings.ReplaceAll(s, "&#160;", " ")
		s = strings.Join(strings.Fields(s), " ")
		return strings.TrimSpace(s)
	}
	for _, r := range rows {
		cellMatches := htmlCellRe.FindAllStringSubmatch(r[1], -1)
		if len(cellMatches) < 3 {
			continue
		}
		cells := make([]string, len(cellMatches))
		for i, cm := range cellMatches {
			cells[i] = cleanCell(cm[1])
		}
		first := cells[0]
		if len(issuers) == 0 {
			// Header row typically starts with "Date" or contains known tickers (IBIT/FBTC/ETHA/ETHE) and "Total".
			joined := strings.ToUpper(strings.Join(cells, " "))
			if strings.Contains(joined, "TOTAL") && (strings.Contains(joined, "IBIT") || strings.Contains(joined, "ETHA") || strings.Contains(joined, "FBTC") || strings.EqualFold(first, "Date")) {
				for i := 1; i < len(cells); i++ {
					c := strings.ToUpper(strings.TrimSpace(cells[i]))
					if c == "TOTAL" {
						totalColIdx = i
						break
					}
					if c != "" {
						issuers = append(issuers, c)
					}
				}
				continue
			}
		}
		if len(issuers) == 0 {
			continue
		}
		lowFirst := strings.ToLower(first)
		if lowFirst == "total" {
			if totalColIdx > 0 && totalColIdx < len(cells) {
				if v, ok := parseFarsideFloat(cells[totalColIdx]); ok {
					cumulative = v
				}
			}
			continue
		}
		if lowFirst == "average" || lowFirst == "maximum" || lowFirst == "minimum" || lowFirst == "seed" || lowFirst == "fee" || lowFirst == "date" {
			continue
		}
		// Match date rows like "11 Dec 2026" or "2026-12-11" or "12/11/2026".
		var isoDate string
		for _, layout := range []string{"02 Jan 2006", "2 Jan 2006", "2006-01-02", "01/02/2006"} {
			if tm, err := time.Parse(layout, first); err == nil {
				isoDate = tm.Format("2006-01-02")
				break
			}
		}
		if isoDate == "" {
			continue
		}
		byIssuer := make(map[string]float64, len(issuers))
		var rowSum float64
		for i, ticker := range issuers {
			colIdx := i + 1
			if colIdx < len(cells) {
				if v, ok := parseFarsideFloat(cells[colIdx]); ok {
					byIssuer[ticker] = v
					rowSum += v
				}
			}
		}
		totalM := rowSum
		if totalColIdx > 0 && totalColIdx < len(cells) {
			if v, ok := parseFarsideFloat(cells[totalColIdx]); ok {
				totalM = v
			}
		}
		days = append(days, ETFFlowDay{
			Date:       isoDate,
			TotalFlowM: math.Round(totalM*10) / 10,
			ByIssuerM:  byIssuer,
		})
	}
	if len(days) == 0 {
		return nil, fmt.Errorf("no daily ETF flow rows parsed for %s", asset)
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Date < days[j].Date })
	if cumulative == 0 {
		for _, d := range days {
			cumulative += d.TotalFlowM
		}
	}
	var sum5d float64
	start5 := max(0, len(days)-5)
	for _, d := range days[start5:] {
		sum5d += d.TotalFlowM
	}
	recent := days
	if len(recent) > 30 {
		recent = recent[len(recent)-30:]
	}
	latest := days[len(days)-1]
	return &SpotETFFlowSeries{
		Asset:           strings.ToUpper(asset),
		Issuers:         issuers,
		LatestDate:      latest.Date,
		LatestTotalM:    latest.TotalFlowM,
		Flow5dM:         math.Round(sum5d*10) / 10,
		CumulativeFlowM: math.Round(cumulative*10) / 10,
		Days:            recent,
	}, nil
}

// GetSpotETFFlows returns BTC and ETH Spot ETF daily net flows cached for 30 minutes.
func (s *Service) GetSpotETFFlows(ctx context.Context) (SpotETFFlowsSnapshot, error) {
	nowSec := s.now().UTC().Unix()
	if s.fixtureMode {
		return SpotETFFlowsSnapshot{
			BTC: &SpotETFFlowSeries{
				Asset: "BTC", Issuers: []string{"IBIT", "FBTC", "BITB", "ARKB", "GBTC"},
				LatestDate: "2026-12-11", LatestTotalM: 214.6, Flow5dM: 682.4, CumulativeFlowM: 42150.0,
				Days: []ETFFlowDay{{Date: "2026-12-11", TotalFlowM: 214.6, ByIssuerM: map[string]float64{"IBIT": 184.2, "FBTC": 52.1, "GBTC": -21.7}}},
			},
			ETH: &SpotETFFlowSeries{
				Asset: "ETH", Issuers: []string{"ETHA", "FETH", "ETHE"},
				LatestDate: "2026-12-11", LatestTotalM: 48.2, Flow5dM: 129.5, CumulativeFlowM: 4820.0,
				Days: []ETFFlowDay{{Date: "2026-12-11", TotalFlowM: 48.2, ByIssuerM: map[string]float64{"ETHA": 41.0, "FETH": 14.2, "ETHE": -7.0}}},
			},
			Source: "fixture", Fixture: true, UpdatedAt: nowSec,
		}, nil
	}
	if s.etfFlowCache != nil {
		if hit, ok := s.etfFlowCache.get("etf:flows"); ok {
			return hit, nil
		}
	}
	val, err := s.flight.Do(ctx, "etf:flows", func(ctx context.Context) (any, error) {
		if s.cfg.QuotaCheckFunc != nil {
			if qErr := s.cfg.QuotaCheckFunc("etf_flows", "intel"); qErr != nil {
				return nil, qErr
			}
		}
		fCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		var btcSeries, ethSeries *SpotETFFlowSeries
		var btcErr, ethErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			raw, gErr := s.client.get(fCtx, "https://farside.co.uk/btc/")
			if gErr != nil {
				btcErr = gErr
				return
			}
			btcSeries, btcErr = ParseFarsideETFHTML(raw, "BTC")
		}()
		go func() {
			defer wg.Done()
			raw, gErr := s.client.get(fCtx, "https://farside.co.uk/eth/")
			if gErr != nil {
				ethErr = gErr
				return
			}
			ethSeries, ethErr = ParseFarsideETFHTML(raw, "ETH")
		}()
		wg.Wait()
		if btcSeries == nil && ethSeries == nil {
			// Honest zero-key fallback: when Farside HTML tables are unavailable or challenge-gated,
			// query live public U.S. Spot Crypto ETF market turnover & price action via Yahoo Finance
			// without fabricating creation/redemption flow numbers.
			tickers := s.fetchYahooSpotETFQuotes(fCtx)
			if len(tickers) > 0 {
				if s.cfg.QuotaRecordFunc != nil {
					s.cfg.QuotaRecordFunc("etf_flows", "intel", "query1.finance.yahoo.com", len(tickers))
				}
				snap := SpotETFFlowsSnapshot{
					Tickers:   tickers,
					Source:    "yahoo_etf_activity",
					UpdatedAt: nowSec,
				}
				if s.etfFlowCache != nil {
					s.etfFlowCache.set("etf:flows", snap, spotETFFlowCacheTTL)
				}
				return snap, nil
			}
			if btcErr != nil {
				return nil, btcErr
			}
			return nil, ethErr
		}
		if s.cfg.QuotaRecordFunc != nil {
			s.cfg.QuotaRecordFunc("etf_flows", "intel", "farside.co.uk", 2)
		}
		snap := SpotETFFlowsSnapshot{
			BTC:       btcSeries,
			ETH:       ethSeries,
			Source:    "farside",
			UpdatedAt: nowSec,
		}
		if s.etfFlowCache != nil {
			s.etfFlowCache.set("etf:flows", snap, spotETFFlowCacheTTL)
		}
		return snap, nil
	})
	if err != nil {
		return SpotETFFlowsSnapshot{}, err
	}
	snap, _ := val.(SpotETFFlowsSnapshot)
	return snap, nil
}

func (s *Service) fetchYahooSpotETFQuotes(ctx context.Context) []SpotETFTickerQuote {
	type target struct {
		sym   string
		asset string
	}
	targets := []target{
		{sym: "IBIT", asset: "BTC"},
		{sym: "FBTC", asset: "BTC"},
		{sym: "BITB", asset: "BTC"},
		{sym: "ARKB", asset: "BTC"},
		{sym: "ETHA", asset: "ETH"},
		{sym: "FETH", asset: "ETH"},
	}
	results := make([]SpotETFTickerQuote, len(targets))
	var wg sync.WaitGroup
	for i, tgt := range targets {
		wg.Add(1)
		go func(idx int, t target) {
			defer wg.Done()
			u := fmt.Sprintf("https://query1.finance.yahoo.com/v8/finance/chart/%s?range=5d&interval=1d", url.PathEscape(t.sym))
			raw, err := s.client.get(ctx, u)
			if err != nil {
				return
			}
			var doc struct {
				Chart struct {
					Result []struct {
						Meta struct {
							RegularMarketPrice float64 `json:"regularMarketPrice"`
							ChartPreviousClose float64 `json:"chartPreviousClose"`
							PreviousClose      float64 `json:"previousClose"`
							RegularMarketVol   float64 `json:"regularMarketVolume"`
							RegularMarketTime  int64   `json:"regularMarketTime"`
						} `json:"meta"`
						Indicators struct {
							Quote []struct {
								Close  []*float64 `json:"close"`
								Volume []*float64 `json:"volume"`
							} `json:"quote"`
						} `json:"indicators"`
					} `json:"result"`
				} `json:"chart"`
			}
			if json.Unmarshal(raw, &doc) != nil || len(doc.Chart.Result) == 0 {
				return
			}
			res := doc.Chart.Result[0]
			price := res.Meta.RegularMarketPrice
			if price <= 0 {
				return
			}
			prev := res.Meta.PreviousClose
			if len(res.Indicators.Quote) > 0 {
				closes := res.Indicators.Quote[0].Close
				for j := len(closes) - 2; j >= 0; j-- {
					if closes[j] != nil && *closes[j] > 0 {
						prev = *closes[j]
						break
					}
				}
			}
			if prev <= 0 {
				prev = res.Meta.ChartPreviousClose
			}
			chg := 0.0
			if prev > 0 {
				chg = ((price - prev) / prev) * 100
			}
			volShares := res.Meta.RegularMarketVol
			if volShares <= 0 && len(res.Indicators.Quote) > 0 {
				vols := res.Indicators.Quote[0].Volume
				for j := len(vols) - 1; j >= 0; j-- {
					if vols[j] != nil && *vols[j] > 0 {
						volShares = *vols[j]
						break
					}
				}
			}
			dateStr := ""
			if res.Meta.RegularMarketTime > 0 {
				dateStr = time.Unix(res.Meta.RegularMarketTime, 0).UTC().Format("2006-01-02")
			}
			results[idx] = SpotETFTickerQuote{
				Symbol:    t.sym,
				Asset:     t.asset,
				Price:     math.Round(price*100) / 100,
				ChangePct: math.Round(chg*100) / 100,
				VolumeUSD: math.Round(volShares * price),
				Date:      dateStr,
			}
		}(i, tgt)
	}
	wg.Wait()
	out := make([]SpotETFTickerQuote, 0, len(results))
	for _, r := range results {
		if r.Symbol != "" && r.Price > 0 {
			out = append(out, r)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// 5. Mempool.space + Blockchain.com BTC On-Chain Network Telemetry
// ---------------------------------------------------------------------------

// BTCOnchainStatsSnapshot aggregates public Bitcoin mempool fee pressure, hashrate, difficulty, and network throughput.
type BTCOnchainStatsSnapshot struct {
	FastestFeeSatVb       int     `json:"fastestFeeSatVb"`
	HalfHourFeeSatVb      int     `json:"halfHourFeeSatVb"`
	HourFeeSatVb          int     `json:"hourFeeSatVb"`
	EconomyFeeSatVb       int     `json:"economyFeeSatVb"`
	MempoolTxCount        int64   `json:"mempoolTxCount"`
	MempoolVSizeMB        float64 `json:"mempoolVsizeMb"`
	HashrateEH            float64 `json:"hashrateEh"`
	DifficultyProgressPct float64 `json:"difficultyProgressPct"`
	DifficultyChangePct   float64 `json:"difficultyChangePct"`
	RemainingBlocks       int64   `json:"remainingBlocks"`
	NextRetargetDate      string  `json:"nextRetargetDate,omitempty"`
	TxCount24h            int64   `json:"txCount24h,omitempty"`
	MarketPriceUSD        float64 `json:"marketPriceUsd,omitempty"`
	MinersRevenueUSD      float64 `json:"minersRevenueUsd,omitempty"`
	Source                string  `json:"source"`
	Fixture               bool    `json:"fixture,omitempty"`
	UpdatedAt             int64   `json:"updatedAt"`
}

// GetBTCOnchainStats fetches public Bitcoin network metrics from mempool.space + api.blockchain.info (5m TTL).
func (s *Service) GetBTCOnchainStats(ctx context.Context) (BTCOnchainStatsSnapshot, error) {
	nowSec := s.now().UTC().Unix()
	if s.fixtureMode {
		return BTCOnchainStatsSnapshot{
			FastestFeeSatVb: 6, HalfHourFeeSatVb: 5, HourFeeSatVb: 4, EconomyFeeSatVb: 2,
			MempoolTxCount: 18420, MempoolVSizeMB: 42.6, HashrateEH: 829.4,
			DifficultyProgressPct: 68.4, DifficultyChangePct: 2.15, RemainingBlocks: 638,
			NextRetargetDate: "2026-12-16", TxCount24h: 412500, MarketPriceUSD: 47460,
			MinersRevenueUSD: 21_800_000, Source: "fixture", Fixture: true, UpdatedAt: nowSec,
		}, nil
	}
	if s.btcOnchainCache != nil {
		if hit, ok := s.btcOnchainCache.get("btc:onchain"); ok {
			return hit, nil
		}
	}
	val, err := s.flight.Do(ctx, "btc:onchain", func(ctx context.Context) (any, error) {
		if s.cfg.QuotaCheckFunc != nil {
			if qErr := s.cfg.QuotaCheckFunc("btc_onchain", "intel"); qErr != nil {
				return nil, qErr
			}
		}
		fCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var (
			feesRaw, diffRaw, memRaw, hashRaw, bcRaw []byte
			wg                                       sync.WaitGroup
		)
		wg.Add(5)
		go func() {
			defer wg.Done()
			feesRaw, _ = s.client.get(fCtx, "https://mempool.space/api/v1/fees/recommended")
		}()
		go func() {
			defer wg.Done()
			diffRaw, _ = s.client.get(fCtx, "https://mempool.space/api/v1/difficulty-adjustment")
		}()
		go func() { defer wg.Done(); memRaw, _ = s.client.get(fCtx, "https://mempool.space/api/mempool") }()
		go func() {
			defer wg.Done()
			hashRaw, _ = s.client.get(fCtx, "https://mempool.space/api/v1/mining/hashrate/1m")
		}()
		go func() { defer wg.Done(); bcRaw, _ = s.client.get(fCtx, "https://api.blockchain.info/stats") }()
		wg.Wait()

		if len(feesRaw) == 0 && len(bcRaw) == 0 {
			return nil, errors.New("btc onchain sources unavailable")
		}
		if s.cfg.QuotaRecordFunc != nil {
			s.cfg.QuotaRecordFunc("btc_onchain", "intel", "mempool.space", 1)
		}
		snap := BTCOnchainStatsSnapshot{
			Source:    "mempool+blockchain",
			UpdatedAt: nowSec,
		}
		if len(feesRaw) > 0 {
			var f struct {
				Fastest  int `json:"fastestFee"`
				HalfHour int `json:"halfHourFee"`
				Hour     int `json:"hourFee"`
				Economy  int `json:"economyFee"`
			}
			if json.Unmarshal(feesRaw, &f) == nil {
				snap.FastestFeeSatVb = f.Fastest
				snap.HalfHourFeeSatVb = f.HalfHour
				snap.HourFeeSatVb = f.Hour
				snap.EconomyFeeSatVb = f.Economy
			}
		}
		if len(diffRaw) > 0 {
			var d struct {
				ProgressPercent       float64 `json:"progressPercent"`
				DifficultyChange      float64 `json:"difficultyChange"`
				EstimatedRetargetDate int64   `json:"estimatedRetargetDate"`
				RemainingBlocks       int64   `json:"remainingBlocks"`
			}
			if json.Unmarshal(diffRaw, &d) == nil {
				snap.DifficultyProgressPct = math.Round(d.ProgressPercent*100) / 100
				snap.DifficultyChangePct = math.Round(d.DifficultyChange*100) / 100
				snap.RemainingBlocks = d.RemainingBlocks
				if d.EstimatedRetargetDate > 0 {
					snap.NextRetargetDate = time.UnixMilli(d.EstimatedRetargetDate).UTC().Format("2006-01-02")
				}
			}
		}
		if len(memRaw) > 0 {
			var m struct {
				Count int64   `json:"count"`
				VSize float64 `json:"vsize"`
			}
			if json.Unmarshal(memRaw, &m) == nil {
				snap.MempoolTxCount = m.Count
				snap.MempoolVSizeMB = math.Round((m.VSize/1_000_000.0)*100) / 100
			}
		}
		if len(hashRaw) > 0 {
			var h struct {
				CurrentHashrate float64 `json:"currentHashrate"`
				Hashrates       []struct {
					AvgHashrate float64 `json:"avgHashrate"`
				} `json:"hashrates"`
			}
			if json.Unmarshal(hashRaw, &h) == nil {
				hr := h.CurrentHashrate
				if hr <= 0 && len(h.Hashrates) > 0 {
					hr = h.Hashrates[len(h.Hashrates)-1].AvgHashrate
				}
				if hr > 0 {
					snap.HashrateEH = math.Round((hr/1e18)*100) / 100
				}
			}
		}
		if len(bcRaw) > 0 {
			var bc struct {
				MarketPriceUSD   float64 `json:"market_price_usd"`
				HashRate         float64 `json:"hash_rate"` // GH/s
				NTx              int64   `json:"n_tx"`
				MinersRevenueUSD float64 `json:"miners_revenue_usd"`
			}
			if json.Unmarshal(bcRaw, &bc) == nil {
				snap.MarketPriceUSD = bc.MarketPriceUSD
				snap.TxCount24h = bc.NTx
				snap.MinersRevenueUSD = bc.MinersRevenueUSD
				if snap.HashrateEH <= 0 && bc.HashRate > 0 {
					snap.HashrateEH = math.Round((bc.HashRate/1e9)*100) / 100
				}
			}
		}
		if s.btcOnchainCache != nil {
			s.btcOnchainCache.set("btc:onchain", snap, btcOnchainCacheTTL)
		}
		return snap, nil
	})
	if err != nil {
		return BTCOnchainStatsSnapshot{}, err
	}
	snap, _ := val.(BTCOnchainStatsSnapshot)
	return snap, nil
}
