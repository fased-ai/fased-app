package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const solanaPoolListTTL = 15 * time.Minute

// SolanaPoolInfo describes one DEX liquidity pool resolved for a Solana token mint.
type SolanaPoolInfo struct {
	Address           string   `json:"address"`
	DEX               string   `json:"dex"`
	Labels            []string `json:"labels,omitempty"`
	BaseMint          string   `json:"baseMint,omitempty"`
	BaseSymbol        string   `json:"baseSymbol,omitempty"`
	QuoteMint         string   `json:"quoteMint,omitempty"`
	QuoteSymbol       string   `json:"quoteSymbol,omitempty"`
	PriceUSD          float64  `json:"priceUsd,omitempty"`
	LiquidityUSD      float64  `json:"liquidityUsd,omitempty"`
	Volume1hUSD       float64  `json:"volume1hUsd,omitempty"`
	Volume24hUSD      float64  `json:"volume24hUsd,omitempty"`
	PriceChange1hPct  float64  `json:"priceChange1hPct,omitempty"`
	PriceChange24hPct float64  `json:"priceChange24hPct,omitempty"`
	Txns1hBuys        int      `json:"txns1hBuys,omitempty"`
	Txns1hSells       int      `json:"txns1hSells,omitempty"`
	Txns24hBuys       int      `json:"txns24hBuys,omitempty"`
	Txns24hSells      int      `json:"txns24hSells,omitempty"`
	FDVUSD            float64  `json:"fdvUsd,omitempty"`
	MarketCapUSD      float64  `json:"marketCapUsd,omitempty"`
	PairCreatedAt     int64    `json:"pairCreatedAt,omitempty"`
	TokenSide         string   `json:"tokenSide,omitempty"` // base | quote
}

// SolanaOHLCVRequest parameterizes a single provider OHLCV fetch.
type SolanaOHLCVRequest struct {
	Mint           string
	Pool           string
	ExplicitPool   bool
	HistoricalPage bool
	TokenSide      string // base | quote
	Interval       string
	StartSec       int64
	EndSec         int64
	Limit          int
}

// SolanaOHLCVProvider abstracts historical OHLCV fetching for Solana tokens/pools.
type SolanaOHLCVProvider interface {
	ID() string
	RequiresKey() bool
	FetchOHLCV(ctx context.Context, client *upstreamClient, req SolanaOHLCVRequest, apiKey string) ([]Candle, error)
}

type jupiterSolanaProvider struct{}

func (jupiterSolanaProvider) ID() string        { return "jupiter" }
func (jupiterSolanaProvider) RequiresKey() bool { return false }

func jupiterChartIntervalParam(iv string) string {
	switch iv {
	case "10s":
		return "15_SECOND"
	case "1m":
		return "1_MINUTE"
	case "3m":
		return "3_MINUTE"
	case "5m", "10m":
		return "5_MINUTE"
	case "15m":
		return "15_MINUTE"
	case "30m":
		return "30_MINUTE"
	case "1h":
		return "1_HOUR"
	case "2h":
		return "2_HOUR"
	case "4h":
		return "4_HOUR"
	case "8h":
		return "8_HOUR"
	case "12h":
		return "12_HOUR"
	case "1d":
		return "1_DAY"
	case "1w":
		return "1_WEEK"
	default:
		return "1_HOUR"
	}
}

// ParseJupiterChartOHLCV parses Jupiter datapi.jup.ag/v2/charts/{mint} JSON candles.
func ParseJupiterChartOHLCV(raw []byte) ([]Candle, error) {
	var resp struct {
		Candles []struct {
			Time   int64   `json:"time"`
			Open   float64 `json:"open"`
			High   float64 `json:"high"`
			Low    float64 `json:"low"`
			Close  float64 `json:"close"`
			Volume float64 `json:"volume"`
		} `json:"candles"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode jupiter chart ohlcv: %w", err)
	}
	out := make([]Candle, 0, len(resp.Candles))
	for _, c := range resp.Candles {
		if c.Open <= 0 || c.High <= 0 || c.Low <= 0 || c.Close <= 0 || c.Time <= 0 {
			continue
		}
		ts := c.Time
		if ts > 1e12 {
			ts /= 1000
		}
		out = append(out, Candle{
			Time:   ts,
			Open:   c.Open,
			High:   c.High,
			Low:    c.Low,
			Close:  c.Close,
			Volume: max(0, c.Volume),
		})
	}
	return sanitizeCandles(out)
}

func (jupiterSolanaProvider) FetchOHLCV(ctx context.Context, client *upstreamClient, req SolanaOHLCVRequest, _ string) ([]Candle, error) {
	mint := strings.TrimSpace(req.Mint)
	if len(mint) < 32 || len(mint) > 44 || strings.ContainsAny(mint, "/-:") {
		return nil, errors.New("canonical solana mint address required for jupiter charts")
	}
	lim := req.Limit
	if lim <= 0 {
		lim = 200
	}
	if req.Interval == "10m" {
		lim *= 2
	}
	lim = minInt(max(lim, 20), 1000)
	toMs := req.EndSec * 1000
	if toMs <= 0 {
		toMs = client.nowTime().UTC().UnixMilli()
	}
	u := fmt.Sprintf("https://datapi.jup.ag/v2/charts/%s?interval=%s&to=%d&candles=%d&type=price",
		url.PathEscape(mint), url.QueryEscape(jupiterChartIntervalParam(req.Interval)), toMs, lim)
	raw, err := client.get(ctx, u)
	if err != nil {
		return nil, err
	}
	bars, err := ParseJupiterChartOHLCV(raw)
	if err != nil {
		return nil, err
	}
	if req.Interval == "10m" {
		bars = resampleCandles(bars, 600)
	}
	if req.Limit > 0 && len(bars) > req.Limit {
		bars = bars[len(bars)-req.Limit:]
	}
	return bars, nil
}

type geckoTerminalSolanaProvider struct{}

func (geckoTerminalSolanaProvider) ID() string        { return "geckoterminal" }
func (geckoTerminalSolanaProvider) RequiresKey() bool { return false }
func (geckoTerminalSolanaProvider) FetchOHLCV(ctx context.Context, client *upstreamClient, req SolanaOHLCVRequest, _ string) ([]Candle, error) {
	return fetchGeckoStyleOHLCV(ctx, client, "https://api.geckoterminal.com/api/v2/networks/solana", req, nil)
}

type coinGeckoProSolanaProvider struct{}

func (coinGeckoProSolanaProvider) ID() string        { return "coingecko_pro" }
func (coinGeckoProSolanaProvider) RequiresKey() bool { return true }
func (coinGeckoProSolanaProvider) FetchOHLCV(ctx context.Context, client *upstreamClient, req SolanaOHLCVRequest, apiKey string) ([]Candle, error) {
	return fetchGeckoStyleOHLCV(ctx, client, "https://pro-api.coingecko.com/api/v3/onchain/networks/solana", req, map[string]string{
		"x-cg-pro-api-key": apiKey,
	})
}

func geckoFetchLimit(req SolanaOHLCVRequest) int {
	lim := req.Limit
	if lim <= 0 {
		lim = 200
	}
	switch req.Interval {
	case "3m":
		lim *= 3
	case "10m", "30m", "2h", "8h":
		lim *= 2
	case "1w":
		lim *= 7
	}
	return minInt(max(lim, 1), 1000)
}

func needsResampleFromGecko(iv string) bool {
	switch iv {
	case "3m", "10m", "30m", "2h", "8h", "1w":
		return true
	default:
		return false
	}
}

func fetchGeckoStyleOHLCV(ctx context.Context, client *upstreamClient, basePrefix string, req SolanaOHLCVRequest, headers map[string]string) ([]Candle, error) {
	if strings.TrimSpace(req.Pool) == "" {
		return nil, errors.New("solana pool address required")
	}
	tf, agg := geckoTimeframeParams(req.Interval)
	tokenSide := strings.ToLower(strings.TrimSpace(req.TokenSide))
	if tokenSide != "quote" {
		tokenSide = "base"
	}
	u := fmt.Sprintf("%s/pools/%s/ohlcv/%s?aggregate=%d&limit=%d&currency=usd&token=%s",
		basePrefix, url.PathEscape(req.Pool), url.PathEscape(tf), agg, geckoFetchLimit(req), url.QueryEscape(tokenSide))
	if req.HistoricalPage && req.EndSec > 0 {
		u += fmt.Sprintf("&before_timestamp=%d", req.EndSec)
	}
	var raw []byte
	var err error
	if len(headers) > 0 {
		raw, err = client.getWithHeaders(ctx, u, headers)
	} else {
		raw, err = client.get(ctx, u)
	}
	if err != nil {
		return nil, err
	}
	bars, err := ParseGeckoTerminalOHLCV(raw)
	if err != nil {
		return nil, err
	}
	if needsResampleFromGecko(req.Interval) {
		if stepSec, sErr := IntervalSeconds(req.Interval); sErr == nil && stepSec > 0 {
			bars = resampleCandles(bars, stepSec)
		}
	}
	if req.Limit > 0 && len(bars) > req.Limit {
		bars = bars[len(bars)-req.Limit:]
	}
	return bars, nil
}

type birdeyeSolanaProvider struct{}

func (birdeyeSolanaProvider) ID() string        { return "birdeye" }
func (birdeyeSolanaProvider) RequiresKey() bool { return true }
func (birdeyeSolanaProvider) FetchOHLCV(ctx context.Context, client *upstreamClient, req SolanaOHLCVRequest, apiKey string) ([]Candle, error) {
	ivParam := birdeyeIntervalParam(req.Interval)
	stepSec, _ := IntervalSeconds(req.Interval)
	if stepSec <= 0 {
		stepSec = 3600
	}
	endSec := req.EndSec
	if endSec <= 0 {
		endSec = client.nowTime().UTC().Unix()
	}
	startSec := req.StartSec
	lim := req.Limit
	if lim <= 0 {
		lim = 200
	}
	if startSec <= 0 || startSec >= endSec {
		startSec = endSec - int64(lim)*stepSec
	}
	addr := strings.TrimSpace(req.Mint)
	path := "https://public-api.birdeye.so/defi/ohlcv"
	if req.ExplicitPool && strings.TrimSpace(req.Pool) != "" && (addr == "" || req.Pool != addr) {
		addr = strings.TrimSpace(req.Pool)
		path = "https://public-api.birdeye.so/defi/ohlcv/pair"
	}
	if addr == "" {
		return nil, errors.New("solana token or pool address required")
	}
	u := fmt.Sprintf("%s?address=%s&type=%s&time_from=%d&time_to=%d",
		path, url.QueryEscape(addr), url.QueryEscape(ivParam), startSec, endSec)
	raw, err := client.getWithHeaders(ctx, u, map[string]string{
		"X-API-KEY": apiKey,
		"x-chain":   "solana",
	})
	if err != nil {
		return nil, err
	}
	bars, err := ParseBirdeyeOHLCV(raw)
	if err != nil {
		return nil, err
	}
	if req.Interval == "10s" || req.Interval == "10m" {
		bars = resampleCandles(bars, stepSec)
	}
	return bars, nil
}

func birdeyeIntervalParam(iv string) string {
	switch iv {
	case "1m", "3m", "5m", "15m", "30m":
		return iv
	case "10m":
		return "5m"
	case "1h":
		return "1H"
	case "2h":
		return "2H"
	case "4h":
		return "4H"
	case "8h":
		return "8H"
	case "12h":
		return "12H"
	case "1d":
		return "1D"
	case "1w":
		return "1W"
	default:
		return "1H"
	}
}

// ParseBirdeyeOHLCV parses Birdeye /defi/ohlcv JSON responses.
func ParseBirdeyeOHLCV(raw []byte) ([]Candle, error) {
	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Items []struct {
				O        float64 `json:"o"`
				H        float64 `json:"h"`
				L        float64 `json:"l"`
				C        float64 `json:"c"`
				V        float64 `json:"v"`
				UnixTime int64   `json:"unixTime"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode birdeye ohlcv: %w", err)
	}
	out := make([]Candle, 0, len(resp.Data.Items))
	for _, it := range resp.Data.Items {
		if it.O <= 0 || it.H <= 0 || it.L <= 0 || it.C <= 0 || it.UnixTime <= 0 {
			continue
		}
		ts := it.UnixTime
		if ts > 1e12 {
			ts /= 1000
		}
		out = append(out, Candle{
			Time:   ts,
			Open:   it.O,
			High:   it.H,
			Low:    it.L,
			Close:  it.C,
			Volume: max(0, it.V),
		})
	}
	return sanitizeCandles(out)
}

type mobulaSolanaProvider struct{}

func (mobulaSolanaProvider) ID() string        { return "mobula" }
func (mobulaSolanaProvider) RequiresKey() bool { return true }
func (mobulaSolanaProvider) FetchOHLCV(ctx context.Context, client *upstreamClient, req SolanaOHLCVRequest, apiKey string) ([]Candle, error) {
	stepSec, _ := IntervalSeconds(req.Interval)
	if stepSec <= 0 {
		stepSec = 3600
	}
	endSec := req.EndSec
	if endSec <= 0 {
		endSec = client.nowTime().UTC().Unix()
	}
	startSec := req.StartSec
	lim := req.Limit
	if lim <= 0 {
		lim = 200
	}
	if startSec <= 0 || startSec >= endSec {
		startSec = endSec - int64(lim)*stepSec
	}
	q := url.Values{}
	q.Set("blockchain", "solana")
	if req.ExplicitPool && strings.TrimSpace(req.Pool) != "" {
		q.Set("address", strings.TrimSpace(req.Pool))
	} else if strings.TrimSpace(req.Mint) != "" {
		q.Set("asset", strings.TrimSpace(req.Mint))
	} else if strings.TrimSpace(req.Pool) != "" {
		q.Set("address", strings.TrimSpace(req.Pool))
	} else {
		return nil, errors.New("solana pool or asset required")
	}
	q.Set("period", mobulaPeriodParam(req.Interval))
	q.Set("from", strconv.FormatInt(startSec*1000, 10))
	q.Set("to", strconv.FormatInt(endSec*1000, 10))
	u := "https://api.mobula.io/api/1/market/history/pair?" + q.Encode()
	raw, err := client.getWithHeaders(ctx, u, map[string]string{
		"Authorization": apiKey,
	})
	if err != nil {
		return nil, err
	}
	bars, err := ParseMobulaOHLCV(raw)
	if err != nil {
		return nil, err
	}
	return resampleCandles(bars, stepSec), nil
}

func mobulaPeriodParam(iv string) string {
	switch iv {
	case "1m", "3m", "5m", "15m", "30m", "1h", "4h", "12h", "1d", "1w":
		return iv
	case "10m":
		return "5m"
	case "2h":
		return "1h"
	case "8h":
		return "4h"
	default:
		return "1h"
	}
}

// ParseMobulaOHLCV parses Mobula /market/history/pair JSON responses.
func ParseMobulaOHLCV(raw []byte) ([]Candle, error) {
	var resp struct {
		Data []struct {
			Open   float64 `json:"open"`
			High   float64 `json:"high"`
			Low    float64 `json:"low"`
			Close  float64 `json:"close"`
			Volume float64 `json:"volume"`
			Time   int64   `json:"time"`
			O      float64 `json:"o"`
			H      float64 `json:"h"`
			L      float64 `json:"l"`
			C      float64 `json:"c"`
			V      float64 `json:"v"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode mobula ohlcv: %w", err)
	}
	out := make([]Candle, 0, len(resp.Data))
	for _, r := range resp.Data {
		o, h, l, c, v := r.Open, r.High, r.Low, r.Close, r.Volume
		if o <= 0 {
			o, h, l, c, v = r.O, r.H, r.L, r.C, r.V
		}
		if o <= 0 || h <= 0 || l <= 0 || c <= 0 || r.Time <= 0 {
			continue
		}
		ts := r.Time
		if ts > 1e12 {
			ts /= 1000
		}
		out = append(out, Candle{
			Time:   ts,
			Open:   o,
			High:   h,
			Low:    l,
			Close:  c,
			Volume: max(0, v),
		})
	}
	return sanitizeCandles(out)
}

var solanaOHLCVProviders = map[string]SolanaOHLCVProvider{
	"jupiter":       jupiterSolanaProvider{},
	"geckoterminal": geckoTerminalSolanaProvider{},
	"birdeye":       birdeyeSolanaProvider{},
	"coingecko_pro": coinGeckoProSolanaProvider{},
	"mobula":        mobulaSolanaProvider{},
}

func isCanonicalSolanaQuote(sym string) bool {
	switch strings.ToUpper(strings.TrimSpace(sym)) {
	case "USDC", "USDT", "SOL", "WSOL", "USD1", "PYUSD", "USDG", "USDE":
		return true
	default:
		return false
	}
}

// Use the same mint identity for live prices, history and pool discovery.
func (s *Service) resolveMarketMint(ctx context.Context, raw string) (string, bool) {
	symbol := strings.TrimSpace(raw)
	valid := func(m string) bool { return len(m) >= 32 && len(m) <= 44 && !strings.ContainsAny(m, "/-:") }
	if valid(symbol) {
		return symbol, true
	}
	if s.cfg.SolanaMintResolverFunc != nil {
		if mint, ok := s.cfg.SolanaMintResolverFunc(ctx, symbol); ok && valid(mint) {
			return mint, true
		}
	}
	return symbol, false
}

func (s *Service) ListSolanaPools(ctx context.Context, mintOrQuery string) ([]SolanaPoolInfo, error) {
	return s.ListSolanaPoolsWithOptions(ctx, mintOrQuery, false)
}

func (s *Service) ListSolanaPoolsWithOptions(ctx context.Context, mintOrQuery string, fresh bool) ([]SolanaPoolInfo, error) {
	if !s.sourceEnabled(VenueSolana) {
		return nil, ErrDisabled
	}
	cleaned := strings.TrimSpace(mintOrQuery)
	if cleaned == "" {
		return nil, errors.New("mint or query required")
	}
	cleaned, isAddr := s.resolveMarketMint(ctx, cleaned)
	if s.fixtureMode {
		return []SolanaPoolInfo{
			{
				Address:           "58oQChx4yWmvKdwLLZzBi4ChoCc2fqCUWBkwMihLYQo2",
				DEX:               "raydium",
				Labels:            []string{"CLMM"},
				BaseMint:          cleaned,
				BaseSymbol:        "TOKEN",
				QuoteMint:         "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v",
				QuoteSymbol:       "USDC",
				PriceUSD:          1.25,
				LiquidityUSD:      4_850_000,
				Volume1hUSD:       780_000,
				Volume24hUSD:      12_400_000,
				PriceChange1hPct:  1.4,
				PriceChange24hPct: 6.8,
				Txns1hBuys:        210,
				Txns1hSells:       145,
				Txns24hBuys:       4820,
				Txns24hSells:      3910,
				MarketCapUSD:      125_000_000,
				FDVUSD:            150_000_000,
				TokenSide:         "base",
			},
			{
				Address:           "7qbRF6YsyGuLUVs6Y1q64bdVrfe4ZcUUz1JRdoVNUJnm",
				DEX:               "orca",
				Labels:            []string{"Whirlpool"},
				BaseMint:          cleaned,
				BaseSymbol:        "TOKEN",
				QuoteMint:         "So11111111111111111111111111111111111111112",
				QuoteSymbol:       "SOL",
				PriceUSD:          1.248,
				LiquidityUSD:      1_920_000,
				Volume1hUSD:       245_000,
				Volume24hUSD:      3_150_000,
				PriceChange1hPct:  1.2,
				PriceChange24hPct: 6.4,
				Txns1hBuys:        98,
				Txns1hSells:       82,
				Txns24hBuys:       1890,
				Txns24hSells:      1640,
				MarketCapUSD:      124_800_000,
				FDVUSD:            149_760_000,
				TokenSide:         "base",
			},
		}, nil
	}
	cacheKey := "solpools:" + cleaned
	if !fresh && s.poolListCache != nil {
		if hit, ok := s.poolListCache.get(cacheKey); ok && len(hit) > 0 {
			return hit, nil
		}
	}
	flightKey := cacheKey
	if fresh {
		flightKey = cacheKey + ":fresh"
	}
	res, err := s.flight.Do(ctx, flightKey, func(ctx context.Context) (any, error) {
		if !fresh && s.poolListCache != nil {
			if hit, ok := s.poolListCache.get(cacheKey); ok && len(hit) > 0 {
				return hit, nil
			}
		}
		fCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()

		u := fmt.Sprintf("https://api.dexscreener.com/latest/dex/search?q=%s", url.QueryEscape(cleaned))
		if isAddr {
			u = fmt.Sprintf("https://api.dexscreener.com/latest/dex/tokens/%s", url.PathEscape(cleaned))
		}
		if s.cfg.QuotaCheckFunc != nil {
			if qErr := s.cfg.QuotaCheckFunc("dexscreener", "pools"); qErr != nil {
				return nil, qErr
			}
		}
		raw, err := s.client.get(fCtx, u)
		if err == nil && s.cfg.QuotaRecordFunc != nil {
			s.cfg.QuotaRecordFunc("dexscreener", "pools", "api.dexscreener.com", 1)
		}
		pools := make([]SolanaPoolInfo, 0, 12)
		seen := make(map[string]bool, 12)
		if err == nil {
			var ds struct {
				Pairs []struct {
					ChainID     string   `json:"chainId"`
					DexID       string   `json:"dexId"`
					Labels      []string `json:"labels"`
					PairAddress string   `json:"pairAddress"`
					BaseToken   struct {
						Address string `json:"address"`
						Symbol  string `json:"symbol"`
					} `json:"baseToken"`
					QuoteToken struct {
						Address string `json:"address"`
						Symbol  string `json:"symbol"`
					} `json:"quoteToken"`
					PriceUSD string `json:"priceUsd"`
					Volume   struct {
						H1  float64 `json:"h1"`
						H24 float64 `json:"h24"`
					} `json:"volume"`
					PriceChange struct {
						H1  float64 `json:"h1"`
						H24 float64 `json:"h24"`
					} `json:"priceChange"`
					Txns struct {
						H1 struct {
							Buys  int `json:"buys"`
							Sells int `json:"sells"`
						} `json:"h1"`
						H24 struct {
							Buys  int `json:"buys"`
							Sells int `json:"sells"`
						} `json:"h24"`
					} `json:"txns"`
					Liquidity struct {
						USD float64 `json:"usd"`
					} `json:"liquidity"`
					FDV           float64 `json:"fdv"`
					MarketCap     float64 `json:"marketCap"`
					PairCreatedAt int64   `json:"pairCreatedAt"`
				} `json:"pairs"`
			}
			if json.Unmarshal(raw, &ds) == nil {
				for _, p := range ds.Pairs {
					if !strings.EqualFold(p.ChainID, "solana") || strings.TrimSpace(p.PairAddress) == "" {
						continue
					}
					addr := strings.TrimSpace(p.PairAddress)
					if seen[addr] {
						continue
					}
					seen[addr] = true
					px, _ := parseFloatStrict(p.PriceUSD)
					side := "base"
					if isAddr && strings.EqualFold(strings.TrimSpace(p.QuoteToken.Address), cleaned) {
						side = "quote"
					}
					pools = append(pools, SolanaPoolInfo{
						Address:           addr,
						DEX:               strings.TrimSpace(p.DexID),
						Labels:            append([]string(nil), p.Labels...),
						BaseMint:          strings.TrimSpace(p.BaseToken.Address),
						BaseSymbol:        strings.TrimSpace(p.BaseToken.Symbol),
						QuoteMint:         strings.TrimSpace(p.QuoteToken.Address),
						QuoteSymbol:       strings.TrimSpace(p.QuoteToken.Symbol),
						PriceUSD:          px,
						LiquidityUSD:      p.Liquidity.USD,
						Volume1hUSD:       p.Volume.H1,
						Volume24hUSD:      p.Volume.H24,
						PriceChange1hPct:  p.PriceChange.H1,
						PriceChange24hPct: p.PriceChange.H24,
						Txns1hBuys:        p.Txns.H1.Buys,
						Txns1hSells:       p.Txns.H1.Sells,
						Txns24hBuys:       p.Txns.H24.Buys,
						Txns24hSells:      p.Txns.H24.Sells,
						FDVUSD:            p.FDV,
						MarketCapUSD:      p.MarketCap,
						PairCreatedAt:     p.PairCreatedAt,
						TokenSide:         side,
					})
				}
			}
		}
		// Fallback to GeckoTerminal's own Solana token-pools index when DexScreener returns 0 pairs
		// (common for Ondo/xStocks RWA pools & low-liquidity venues). Never fabricate mint-as-pool.
		if len(pools) == 0 && isAddr {
			gtURL := fmt.Sprintf("https://api.geckoterminal.com/api/v2/networks/solana/tokens/%s/pools?page=1", url.PathEscape(cleaned))
			if gtRaw, gtErr := s.client.get(fCtx, gtURL); gtErr == nil {
				if gtPools, pErr := ParseGeckoTerminalPoolList(gtRaw, "solana"); pErr == nil {
					for _, gp := range gtPools {
						if seen[gp.PoolAddress] {
							continue
						}
						seen[gp.PoolAddress] = true
						baseSym, quoteSym := "", ""
						if parts := strings.SplitN(gp.Name, "/", 2); len(parts) == 2 {
							baseSym = strings.TrimSpace(parts[0])
							quoteSym = strings.TrimSpace(strings.Fields(parts[1])[0])
						}
						pools = append(pools, SolanaPoolInfo{
							Address:      gp.PoolAddress,
							DEX:          gp.DEX,
							BaseMint:     cleaned,
							BaseSymbol:   baseSym,
							QuoteSymbol:  quoteSym,
							PriceUSD:     gp.PriceUSD,
							LiquidityUSD: gp.LiquidityUSD,
							Volume24hUSD: gp.Volume24hUSD,
							FDVUSD:       gp.FDVUSD,
							TokenSide:    "base",
						})
					}
				}
			}
		}
		if len(pools) == 0 && err != nil {
			return nil, err
		}
		poolRankScore := func(p SolanaPoolInfo) int {
			score := 0
			if p.Volume24hUSD > 0 {
				score += 4
			}
			counterpart := p.QuoteSymbol
			if p.TokenSide == "quote" {
				counterpart = p.BaseSymbol
			}
			if isCanonicalSolanaQuote(counterpart) {
				score += 2
			}
			return score
		}
		sort.SliceStable(pools, func(i, j int) bool {
			si, sj := poolRankScore(pools[i]), poolRankScore(pools[j])
			if si != sj {
				return si > sj
			}
			if pools[i].LiquidityUSD != pools[j].LiquidityUSD {
				return pools[i].LiquidityUSD > pools[j].LiquidityUSD
			}
			return pools[i].Volume24hUSD > pools[j].Volume24hUSD
		})
		if len(pools) > 12 {
			pools = pools[:12]
		}
		if s.poolListCache != nil && len(pools) > 0 {
			s.poolListCache.set(cacheKey, pools, solanaPoolListTTL)
		}
		if len(pools) > 0 && s.client != nil && s.client.poolCache != nil {
			s.client.poolCache.set("sol:"+cleaned, pools[0].Address, solanaPoolListTTL)
		}
		return pools, nil
	})
	if err != nil {
		return nil, err
	}
	out, _ := res.([]SolanaPoolInfo)
	return out, nil
}
