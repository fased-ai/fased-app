package marketdata

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	binanceCatalogTTL = 60 * time.Second
	maxBinanceSpot    = 140
	maxBinancePerps   = 120
)

func isBinancePerpSymbol(symbol string) bool {
	return strings.HasSuffix(strings.ToUpper(strings.TrimSpace(symbol)), "-PERP")
}

func classifyBinanceCategory(base string, isSpot bool) (assetClass, category string) {
	up := strings.ToUpper(strings.TrimSpace(base))
	switch up {
	case "PAXG", "XAUT":
		if isSpot {
			return "commodity", "commodities"
		}
		return "commodity", "commodities"
	case "EUR", "GBP", "AUD", "TRY", "BRL", "JPY", "AEUR", "EURI":
		return "forex", "forex"
	}
	if isSpot {
		return "crypto_spot", "spot"
	}
	return "crypto_perp", "crypto"
}

func splitBinancePair(rawSym string) (base, quote string, ok bool) {
	up := strings.ToUpper(strings.TrimSpace(rawSym))
	for _, q := range []string{"USDT", "USDC"} {
		if strings.HasSuffix(up, q) && len(up) > len(q) {
			b := up[:len(up)-len(q)]
			// Skip leveraged tokens (UP/DOWN/BULL/BEAR) and pure stable-vs-stable pairs except EUR/USD proxies.
			if strings.HasSuffix(b, "UP") || strings.HasSuffix(b, "DOWN") || strings.HasSuffix(b, "BULL") || strings.HasSuffix(b, "BEAR") {
				return "", "", false
			}
			if b == "USDC" || b == "USDT" || b == "FDUSD" || b == "TUSD" || b == "BUSD" || b == "USDP" || b == "DAI" || b == "USD1" {
				return "", "", false
			}
			return b, q, true
		}
	}
	return "", "", false
}

func fixtureBinanceCatalog(nowSec int64) []Instrument {
	return []Instrument{
		{Venue: VenueBinance, Symbol: "BTCUSDT-PERP", Base: "BTC", Quote: "USDT", AssetClass: "crypto_perp", Category: "crypto", TickSize: 0.1, LotSize: 0.001, MaxLeverage: 50, MarkPrice: 47460, PrevDayPrice: 47674, Change24hPct: -0.45, Volume24hUSD: 14_200_000_000, FundingRate: 0.0001, Funding8hRate: 0.0001, OpenInterestUSD: 5_800_000_000, IsSpot: false, UpdatedAt: nowSec},
		{Venue: VenueBinance, Symbol: "ETHUSDT-PERP", Base: "ETH", Quote: "USDT", AssetClass: "crypto_perp", Category: "crypto", TickSize: 0.01, LotSize: 0.001, MaxLeverage: 50, MarkPrice: 1434.4, PrevDayPrice: 1452.2, Change24hPct: -1.23, Volume24hUSD: 6_400_000_000, FundingRate: 0.0001, Funding8hRate: 0.0001, OpenInterestUSD: 2_300_000_000, IsSpot: false, UpdatedAt: nowSec},
		{Venue: VenueBinance, Symbol: "SOLUSDT-PERP", Base: "SOL", Quote: "USDT", AssetClass: "crypto_perp", Category: "crypto", TickSize: 0.01, LotSize: 0.01, MaxLeverage: 25, MarkPrice: 59.93, PrevDayPrice: 59.22, Change24hPct: 1.19, Volume24hUSD: 2_900_000_000, FundingRate: 0.0001, Funding8hRate: 0.0001, OpenInterestUSD: 820_000_000, IsSpot: false, UpdatedAt: nowSec},
		{Venue: VenueBinance, Symbol: "BTCUSDT", Base: "BTC", Quote: "USDT", AssetClass: "crypto_spot", Category: "spot", TickSize: 0.01, LotSize: 0.00001, MaxLeverage: 1, MarkPrice: 47455, PrevDayPrice: 47670, Change24hPct: -0.45, Volume24hUSD: 3_100_000_000, IsSpot: true, UpdatedAt: nowSec},
		{Venue: VenueBinance, Symbol: "ETHUSDT", Base: "ETH", Quote: "USDT", AssetClass: "crypto_spot", Category: "spot", TickSize: 0.01, LotSize: 0.0001, MaxLeverage: 1, MarkPrice: 1434.1, PrevDayPrice: 1452.0, Change24hPct: -1.23, Volume24hUSD: 1_550_000_000, IsSpot: true, UpdatedAt: nowSec},
		{Venue: VenueBinance, Symbol: "SOLUSDT", Base: "SOL", Quote: "USDT", AssetClass: "crypto_spot", Category: "spot", TickSize: 0.01, LotSize: 0.01, MaxLeverage: 1, MarkPrice: 59.92, PrevDayPrice: 59.21, Change24hPct: 1.20, Volume24hUSD: 780_000_000, IsSpot: true, UpdatedAt: nowSec},
		{Venue: VenueBinance, Symbol: "PAXGUSDT", Base: "PAXG", Quote: "USDT", AssetClass: "commodity", Category: "commodities", TickSize: 0.1, LotSize: 0.001, MaxLeverage: 1, MarkPrice: 3782.6, PrevDayPrice: 3832.9, Change24hPct: -1.31, Volume24hUSD: 94_000_000, IsSpot: true, UpdatedAt: nowSec},
		{Venue: VenueBinance, Symbol: "EURUSDT", Base: "EUR", Quote: "USDT", AssetClass: "forex", Category: "forex", TickSize: 0.0001, LotSize: 1, MaxLeverage: 1, MarkPrice: 1.0855, PrevDayPrice: 1.0890, Change24hPct: -0.32, Volume24hUSD: 68_000_000, IsSpot: true, UpdatedAt: nowSec},
	}
}

type binanceTicker24hRow struct {
	Symbol             string `json:"symbol"`
	LastPrice          string `json:"lastPrice"`
	PrevClosePrice     string `json:"prevClosePrice"`
	PriceChangePercent string `json:"priceChangePercent"`
	QuoteVolume        string `json:"quoteVolume"`
}

type binancePremiumIndexRow struct {
	Symbol          string `json:"symbol"`
	MarkPrice       string `json:"markPrice"`
	LastFundingRate string `json:"lastFundingRate"`
}

// ParseBinanceSpotTickers decodes /api/v3/ticker/24hr into sorted liquid Spot Instruments.
func ParseBinanceSpotTickers(raw []byte, nowSec int64) ([]Instrument, error) {
	var rows []binanceTicker24hRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	bestByBase := make(map[string]Instrument, 256)
	for _, r := range rows {
		base, quote, ok := splitBinancePair(r.Symbol)
		if !ok {
			continue
		}
		px, okP := parseFloatStrict(r.LastPrice)
		vol, _ := parseFloatStrict(r.QuoteVolume)
		if !okP || px <= 0 || vol < 250_000 {
			continue
		}
		prev, _ := parseFloatStrict(r.PrevClosePrice)
		chg, _ := parseSignedFloatStrict(r.PriceChangePercent)
		ac, cat := classifyBinanceCategory(base, true)
		inst := Instrument{
			Venue:        VenueBinance,
			Symbol:       strings.ToUpper(strings.TrimSpace(r.Symbol)),
			Base:         base,
			Quote:        quote,
			AssetClass:   ac,
			Category:     cat,
			MaxLeverage:  1,
			MarkPrice:    px,
			PrevDayPrice: prev,
			Change24hPct: chg,
			Volume24hUSD: vol,
			IsSpot:       true,
			UpdatedAt:    nowSec,
		}
		// Deduplicate USDT vs USDC keeping the higher-volume pair (preserving PAXG/EUR).
		if prevInst, exists := bestByBase[base]; !exists || inst.Volume24hUSD > prevInst.Volume24hUSD {
			bestByBase[base] = inst
		}
	}
	out := make([]Instrument, 0, len(bestByBase))
	for _, inst := range bestByBase {
		out = append(out, inst)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Volume24hUSD != out[j].Volume24hUSD {
			return out[i].Volume24hUSD > out[j].Volume24hUSD
		}
		return out[i].Symbol < out[j].Symbol
	})
	if len(out) > maxBinanceSpot {
		out = out[:maxBinanceSpot]
	}
	return out, nil
}

// ParseBinancePerpTickers decodes /fapi/v1/ticker/24hr + /fapi/v1/premiumIndex into sorted Perp Instruments.
func ParseBinancePerpTickers(tickerRaw, premiumRaw []byte, nowSec int64) ([]Instrument, error) {
	var rows []binanceTicker24hRow
	if err := json.Unmarshal(tickerRaw, &rows); err != nil {
		return nil, err
	}
	fundingBySym := make(map[string]binancePremiumIndexRow, 256)
	if len(premiumRaw) > 0 {
		var prem []binancePremiumIndexRow
		if json.Unmarshal(premiumRaw, &prem) == nil {
			for _, p := range prem {
				fundingBySym[strings.ToUpper(strings.TrimSpace(p.Symbol))] = p
			}
		}
	}
	out := make([]Instrument, 0, 128)
	for _, r := range rows {
		rawSym := strings.ToUpper(strings.TrimSpace(r.Symbol))
		base, quote, ok := splitBinancePair(rawSym)
		if !ok || quote != "USDT" {
			continue
		}
		px, okP := parseFloatStrict(r.LastPrice)
		vol, _ := parseFloatStrict(r.QuoteVolume)
		if !okP || px <= 0 || vol < 500_000 {
			continue
		}
		prev, _ := parseFloatStrict(r.PrevClosePrice)
		chg, _ := parseSignedFloatStrict(r.PriceChangePercent)
		var funding float64
		if pr, okF := fundingBySym[rawSym]; okF {
			if mp, okM := parseFloatStrict(pr.MarkPrice); okM && mp > 0 {
				px = mp
			}
			funding, _ = parseSignedFloatStrict(pr.LastFundingRate)
		}
		ac, cat := classifyBinanceCategory(base, false)
		out = append(out, Instrument{
			Venue:         VenueBinance,
			Symbol:        rawSym + "-PERP",
			Base:          base,
			Quote:         quote,
			AssetClass:    ac,
			Category:      cat,
			MaxLeverage:   50,
			MarkPrice:     px,
			PrevDayPrice:  prev,
			Change24hPct:  chg,
			Volume24hUSD:  vol,
			FundingRate:   funding / 8.0,
			Funding8hRate: funding,
			IsSpot:        false,
			UpdatedAt:     nowSec,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Volume24hUSD != out[j].Volume24hUSD {
			return out[i].Volume24hUSD > out[j].Volume24hUSD
		}
		return out[i].Symbol < out[j].Symbol
	})
	if len(out) > maxBinancePerps {
		out = out[:maxBinancePerps]
	}
	return out, nil
}

func (s *Service) listBinanceInstruments(ctx context.Context) ([]Instrument, error) {
	nowSec := s.now().UTC().Unix()
	if s.fixtureMode {
		return fixtureBinanceCatalog(nowSec), nil
	}
	if s.binanceCatalogCache != nil {
		if hit, ok := s.binanceCatalogCache.get("binance:catalog"); ok && len(hit) > 0 {
			return hit, nil
		}
	}
	val, err := s.flight.Do(ctx, "binance:catalog", func(ctx context.Context) (any, error) {
		if s.binanceCatalogCache != nil {
			if hit, ok := s.binanceCatalogCache.get("binance:catalog"); ok && len(hit) > 0 {
				return hit, nil
			}
		}
		fCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()

		var (
			spotItems []Instrument
			spotErr   error
			perpItems []Instrument
			wg        sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			raw, err := s.client.getBinance(fCtx, "/api/v3/ticker/24hr")
			if err != nil {
				spotErr = err
				return
			}
			spotItems, spotErr = ParseBinanceSpotTickers(raw, nowSec)
		}()
		go func() {
			defer wg.Done()
			// USD-M Perps may return HTTP 451 in geo-restricted regions; degrade gracefully so Spot still loads.
			tRaw, tErr := s.client.get(fCtx, "https://fapi.binance.com/fapi/v1/ticker/24hr")
			if tErr != nil || len(tRaw) == 0 {
				return
			}
			pRaw, _ := s.client.get(fCtx, "https://fapi.binance.com/fapi/v1/premiumIndex")
			if parsed, pErr := ParseBinancePerpTickers(tRaw, pRaw, nowSec); pErr == nil {
				perpItems = parsed
			}
		}()
		wg.Wait()

		combined := make([]Instrument, 0, len(perpItems)+len(spotItems))
		combined = append(combined, perpItems...)
		combined = append(combined, spotItems...)
		if len(combined) == 0 {
			s.lighterStatsMu.RLock()
			lastGood := append([]Instrument(nil), s.binanceLastGood...)
			s.lighterStatsMu.RUnlock()
			if len(lastGood) > 0 {
				return lastGood, nil
			}
			if spotErr != nil {
				return nil, spotErr
			}
			return fixtureBinanceCatalog(nowSec), nil
		}
		if s.binanceCatalogCache != nil {
			s.binanceCatalogCache.set("binance:catalog", combined, binanceCatalogTTL)
		}
		s.lighterStatsMu.Lock()
		s.binanceLastGood = append([]Instrument(nil), combined...)
		s.lighterStatsMu.Unlock()
		return combined, nil
	})
	if err != nil {
		return nil, err
	}
	out, _ := val.([]Instrument)
	return out, nil
}
