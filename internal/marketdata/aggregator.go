package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type venueMarketKey struct {
	Venue      string
	MarketType string
}

func inferTradeMarketType(venue, symbol string) string {
	switch venue {
	case VenueCoinbase, VenueKraken:
		return "spot"
	case VenueBinance:
		if strings.Contains(strings.ToUpper(symbol), "PERP") {
			return "perp"
		}
		return "spot"
	default:
		return "perp"
	}
}

func isFiniteFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// GetCrossExchangeComposite aggregates USD-normalized CVD, OI-weighted Funding Rate,
// Total Open Interest, and Liquidations across Binance Futures, Bybit, OKX, Hyperliquid, and Deribit ($0/mo).
func (s *Service) GetCrossExchangeComposite(ctx context.Context, rawBase string, windowSec int64) (CompositeSnapshot, error) {
	base := NormalizeBaseAsset(rawBase)
	if windowSec <= 0 {
		windowSec = 3600
	}
	if windowSec > 86400*7 {
		windowSec = 86400 * 7
	}
	// Use one snapshot for the cache, live legs and all historical backfills.
	enabled := s.providerPolicy()
	legs := []struct {
		venue string
		read  func(context.Context, string) VenueCompositeLeg
	}{
		{VenueHyperliquid, s.fetchHyperliquidPerpLeg},
		{VenueLighter, s.fetchLighterPerpLeg},
		{VenueOKX, s.fetchOKXSwapLeg},
		{VenueKraken, s.fetchKrakenFuturesLeg},
		{VenueDeribit, s.fetchDeribitPerpLeg},
		{VenueBinance, s.fetchBinanceFuturesLeg},
		{VenueBybit, s.fetchBybitLinearLeg},
		{VenueBinance, s.fetchBinanceSpotLeg},
		{VenueCoinbase, s.fetchCoinbaseSpotLeg},
	}
	var mask uint16
	var venues recordedVenues
	active := legs[:0]
	for i, leg := range legs {
		if enabled(leg.venue) {
			active = append(active, leg)
			if !slices.Contains(venues, leg.venue) {
				venues = append(venues, leg.venue)
			}
			mask |= 1 << i
		}
	}
	if len(active) == 0 {
		return CompositeSnapshot{}, ErrDisabled
	}
	includeGate := enabled("gateio")
	if includeGate {
		venues = append(venues, "gate")
	}
	cacheKey := fmt.Sprintf("composite:%s:%d:%d:%t", base, windowSec, mask, includeGate)
	if hit, ok := s.compositeCache.get(cacheKey); ok {
		return hit, nil
	}

	raw, err := s.flight.Do(ctx, cacheKey, func(ctx context.Context) (any, error) {
		nowSec := s.now().UTC().Unix()
		if s.fixtureMode {
			snap := buildFixtureComposite(base, windowSec, nowSec)
			s.compositeCache.set(cacheKey, snap, 10*time.Second)
			return snap, nil
		}

		results := make([]VenueCompositeLeg, len(active))
		var wg sync.WaitGroup
		for i, leg := range active {
			wg.Go(func() { results[i] = leg.read(ctx, base) })
		}
		wg.Wait()

		// Incorporate recorded + live-cached trades & liquidations inside the window to enrich USD CVD and liq totals.
		fromMs := (nowSec - windowSec) * 1000
		toMs := nowSec * 1000
		var recTrades []RecordedTrade
		if s.store != nil {
			recTrades, _ = s.store.queryRecordedTrades(ctx, venues, "", base, fromMs, toMs, 0, 4000)
		}
		seenTradeKey := make(map[string]bool, len(recTrades)+128)
		buyByVenue := make(map[venueMarketKey]float64)
		sellByVenue := make(map[venueMarketKey]float64)
		for _, tr := range recTrades {
			k := fmt.Sprintf("%s|%s|%d|%s|%.6f|%.6f", tr.Venue, tr.Symbol, tr.TimeMs, tr.TradeID, tr.Price, tr.Size)
			if seenTradeKey[k] {
				continue
			}
			seenTradeKey[k] = true
			vmKey := venueMarketKey{Venue: tr.Venue, MarketType: inferTradeMarketType(tr.Venue, tr.Symbol)}
			ntl := tr.NotionalUSD
			if ntl <= 0 {
				ntl = tr.Price * tr.Size
			}
			if strings.EqualFold(tr.Side, "buy") {
				buyByVenue[vmKey] += ntl
			} else if strings.EqualFold(tr.Side, "sell") {
				sellByVenue[vmKey] += ntl
			}
		}

		// Collect live trades & liquidations from in-memory FeedCache too (even when Rec 24/7 is off).
		var cachedAllTrades []RecordedTrade
		if s.cache != nil {
			for i := range results {
				leg := &results[i]
				mtype := leg.MarketType
				if mtype == "" {
					mtype = "perp"
				}
				liveTicks := s.cache.TradesInRange(leg.Venue, leg.Symbol, fromMs, toMs)
				vmKey := venueMarketKey{Venue: leg.Venue, MarketType: mtype}
				recMType := inferTradeMarketType(leg.Venue, leg.Symbol)
				if vmKey.MarketType != recMType {
					continue
				}
				for _, t := range liveTicks {
					k := fmt.Sprintf("%s|%s|%d|%s|%.6f|%.6f", leg.Venue, leg.Symbol, t.Time, t.ID, t.Price, t.Size)
					if seenTradeKey[k] {
						continue
					}
					seenTradeKey[k] = true
					ntl := t.Price * t.Size
					if ntl <= 0 {
						continue
					}
					if strings.EqualFold(t.Side, "buy") {
						buyByVenue[vmKey] += ntl
					} else if strings.EqualFold(t.Side, "sell") {
						sellByVenue[vmKey] += ntl
					}
					cachedAllTrades = append(cachedAllTrades, RecordedTrade{
						Venue:       leg.Venue,
						Symbol:      leg.Symbol,
						Base:        base,
						TimeMs:      t.Time,
						TradeID:     t.ID,
						Price:       t.Price,
						Size:        t.Size,
						NotionalUSD: ntl,
						Side:        t.Side,
					})
				}
			}
		}

		var recLiqs []LiquidationEvent
		if s.store != nil {
			recLiqs, _ = s.store.queryRecordedLiquidations(ctx, venues, base, fromMs, toMs, 500)
		}
		var liveLiqs []LiquidationEvent
		if s.cache != nil {
			liveLiqs = s.cache.GetLiquidations(base, "", fromMs, toMs, 500)
		}
		okxRestLiqs, gateRestLiqs, deribitRestLiqs := s.liquidationBackfills(ctx, venues.includes, base, "", fromMs, toMs, 200)
		allLiqs := make([]LiquidationEvent, 0, len(recLiqs)+len(liveLiqs)+len(okxRestLiqs)+len(gateRestLiqs)+len(deribitRestLiqs))
		seenLiq := make(map[string]bool, len(recLiqs)+len(liveLiqs)+len(okxRestLiqs)+len(gateRestLiqs)+len(deribitRestLiqs))
		longLiqByVenue := make(map[string]float64)
		shortLiqByVenue := make(map[string]float64)
		addLiqs := func(list []LiquidationEvent) {
			for _, liq := range list {
				if !venues.includes(liq.Venue) {
					continue
				}
				key := liq.ID
				if key == "" {
					key = fmt.Sprintf("%s:%s:%d:%s:%.6f:%.6f", liq.Venue, liq.Symbol, liq.Time, liq.Side, liq.Price, liq.Size)
				}
				if seenLiq[key] {
					continue
				}
				seenLiq[key] = true
				ntl := liq.NotionalUSD
				if ntl <= 0 {
					ntl = liq.Price * liq.Size
				}
				liq.NotionalUSD = ntl
				allLiqs = append(allLiqs, liq)
				if strings.EqualFold(liq.Side, "long") {
					longLiqByVenue[liq.Venue] += ntl
				} else {
					shortLiqByVenue[liq.Venue] += ntl
				}
			}
		}
		addLiqs(recLiqs)
		addLiqs(okxRestLiqs)
		addLiqs(gateRestLiqs)
		addLiqs(deribitRestLiqs)
		addLiqs(liveLiqs)

		var totalBuy, totalSell, spotCVD, perpCVD, totalOI, weightedFundingNum, totalLongLiq, totalShortLiq float64
		var spotPxSum, spotPxCnt, perpPxOINum, perpPxOISum, perpIdxOINum, perpIdxOISum, perpPxSimpleSum, perpPxSimpleCnt float64
		activeCount := 0
		for i := range results {
			leg := &results[i]
			if leg.UpdatedAt == 0 {
				leg.UpdatedAt = nowSec
			}
			if leg.MarketType == "" {
				leg.MarketType = "perp"
			}
			vmKey := venueMarketKey{Venue: leg.Venue, MarketType: leg.MarketType}
			if b := buyByVenue[vmKey]; b > 0 {
				leg.BuyUSD += b
			}
			if sl := sellByVenue[vmKey]; sl > 0 {
				leg.SellUSD += sl
			}
			leg.CVDUSD = round2(leg.BuyUSD - leg.SellUSD)
			leg.BuyUSD = round2(leg.BuyUSD)
			leg.SellUSD = round2(leg.SellUSD)
			if leg.MarketType != "spot" {
				leg.LongLiqUSD += longLiqByVenue[leg.Venue]
				leg.ShortLiqUSD += shortLiqByVenue[leg.Venue]
			}

			if leg.MarketType == "spot" {
				spotCVD += leg.CVDUSD
				if leg.Status == "ok" && leg.MarkPrice > 0 {
					spotPxSum += leg.MarkPrice
					spotPxCnt++
				}
			} else {
				perpCVD += leg.CVDUSD
			}

			if leg.Status == "ok" {
				activeCount++
				if leg.MarketType != "spot" {
					totalOI += leg.OpenInterestUSD
					weightedFundingNum += leg.FundingRate * leg.OpenInterestUSD
					if leg.MarkPrice > 0 {
						perpPxSimpleSum += leg.MarkPrice
						perpPxSimpleCnt++
						if leg.OpenInterestUSD > 0 {
							perpPxOINum += leg.MarkPrice * leg.OpenInterestUSD
							perpPxOISum += leg.OpenInterestUSD
						}
					}
					if leg.IndexPrice > 0 && leg.OpenInterestUSD > 0 {
						perpIdxOINum += leg.IndexPrice * leg.OpenInterestUSD
						perpIdxOISum += leg.OpenInterestUSD
					}
				}
			}
			totalBuy += leg.BuyUSD
			totalSell += leg.SellUSD
			totalLongLiq += leg.LongLiqUSD
			totalShortLiq += leg.ShortLiqUSD
		}
		fundingWeighted := 0.0
		if totalOI > 0 {
			fundingWeighted = weightedFundingNum / totalOI
		}
		spotRefPrice := 0.0
		if spotPxCnt > 0 {
			spotRefPrice = spotPxSum / spotPxCnt
		} else if perpIdxOISum > 0 {
			spotRefPrice = perpIdxOINum / perpIdxOISum
		}
		perpRefPrice := 0.0
		if perpPxOISum > 0 {
			perpRefPrice = perpPxOINum / perpPxOISum
		} else if perpPxSimpleCnt > 0 {
			perpRefPrice = perpPxSimpleSum / perpPxSimpleCnt
		}
		for i := range results {
			leg := &results[i]
			if leg.Status == "ok" && leg.MarketType != "spot" && leg.MarkPrice > 0 {
				refIdx := leg.IndexPrice
				if refIdx <= 0 {
					refIdx = spotRefPrice
				}
				if refIdx > 0 {
					leg.BasisBps = round2(((leg.MarkPrice - refIdx) / refIdx) * 10000.0)
				}
			}
		}
		basisBps := 0.0
		if spotRefPrice > 0 && perpRefPrice > 0 {
			basisBps = round2(((perpRefPrice - spotRefPrice) / spotRefPrice) * 10000.0)
		}
		annualizedBasisPct := round2(fundingWeighted * 3.0 * 365.0 * 100.0)

		// Build synchronized composite history from real exchange/recorded OI, funding, taker volume, and liquidations.
		allTrades := make([]RecordedTrade, 0, len(recTrades)+len(cachedAllTrades))
		allTrades = append(allTrades, recTrades...)
		allTrades = append(allTrades, cachedAllTrades...)
		history := s.buildCompositeHistory(ctx, venues, base, nowSec, windowSec, totalOI, fundingWeighted, perpRefPrice, basisBps, results, allTrades, allLiqs)
		oiDeltaUSD := 0.0
		oiDeltaPct := 0.0
		if len(history) >= 2 {
			last := history[len(history)-1]
			oiDeltaUSD = last.OIDeltaUSD
			oiDeltaPct = last.OIDeltaPct
		}

		snap := CompositeSnapshot{
			Base:                  base,
			WindowSec:             windowSec,
			UpdatedAt:             nowSec,
			Venues:                results,
			ActiveVenues:          activeCount,
			TotalBuyUSD:           round2(totalBuy),
			TotalSellUSD:          round2(totalSell),
			CompositeCVDUSD:       round2(totalBuy - totalSell),
			SpotCVDUSD:            round2(spotCVD),
			PerpCVDUSD:            round2(perpCVD),
			SpotPerpDivergenceUSD: round2(spotCVD - perpCVD),
			FundingWeighted:       fundingWeighted,
			SpotReferencePrice:    round2(spotRefPrice),
			PerpReferencePrice:    round2(perpRefPrice),
			BasisBps:              basisBps,
			AnnualizedBasisPct:    annualizedBasisPct,
			TotalOIUSD:            round2(totalOI),
			OIDeltaUSD:            oiDeltaUSD,
			OIDeltaPct:            oiDeltaPct,
			LongLiqUSD:            round2(totalLongLiq),
			ShortLiqUSD:           round2(totalShortLiq),
			TotalLiqUSD:           round2(totalLongLiq + totalShortLiq),
			History:               history,
			Source:                "cross-exchange-live",
		}
		s.compositeCache.set(cacheKey, snap, 15*time.Second)

		// Publish composite event onto the bus for WS subscribers and Visual Tasks triggers.
		s.Publish(Event{
			Type:      "composite",
			Venue:     "composite",
			Symbol:    base,
			Timestamp: nowSec * 1000,
			Payload:   snap,
		})
		if math.Abs(fundingWeighted) >= 0.0005 {
			s.Publish(Event{
				Type:      "funding_spike",
				Venue:     "composite",
				Symbol:    base,
				Timestamp: nowSec * 1000,
				Payload: map[string]any{
					"base":            base,
					"fundingWeighted": fundingWeighted,
					"totalOiUsd":      snap.TotalOIUSD,
				},
			})
		}
		return snap, nil
	})
	if err != nil {
		return CompositeSnapshot{}, err
	}
	return raw.(CompositeSnapshot), nil
}

func parseF64(raw string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || !isFiniteFloat(v) {
		return 0
	}
	return v
}

func (s *Service) getRawUpstream(ctx context.Context, rawURL string) (int, []byte, error) {
	u, err := validateUpstreamURL(rawURL)
	if err != nil {
		return 0, nil, err
	}
	if cdErr := s.client.checkCooldown(u.Hostname()); cdErr != nil {
		return http.StatusTooManyRequests, nil, cdErr
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)
	resp, err := s.client.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == 418 {
		rlErr := s.client.recordRateLimit(u.Hostname(), resp.Header.Get("Retry-After"))
		return resp.StatusCode, nil, rlErr
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBodyBytes+1))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if len(body) > maxUpstreamBodyBytes {
		return resp.StatusCode, nil, fmt.Errorf("upstream response exceeded %d bytes", maxUpstreamBodyBytes)
	}
	return resp.StatusCode, body, nil
}

func (s *Service) fetchBinanceFuturesLeg(ctx context.Context, base string) VenueCompositeLeg {
	sym := base + "USDT"
	leg := VenueCompositeLeg{Venue: VenueBinance, Symbol: sym, Status: "unavailable"}
	code, rawPrem, err := s.getRawUpstream(ctx, "https://fapi.binance.com/fapi/v1/premiumIndex?symbol="+sym)
	if code == http.StatusUnavailableForLegalReasons {
		leg.Status = "geoblocked"
		return leg
	}
	if err != nil || code != http.StatusOK {
		return leg
	}
	var prem struct {
		MarkPrice       string `json:"markPrice"`
		IndexPrice      string `json:"indexPrice"`
		LastFundingRate string `json:"lastFundingRate"`
	}
	if json.Unmarshal(rawPrem, &prem) != nil {
		return leg
	}
	leg.MarkPrice = parseF64(prem.MarkPrice)
	leg.IndexPrice = parseF64(prem.IndexPrice)
	leg.FundingRate = parseF64(prem.LastFundingRate)

	if c2, rawOI, e2 := s.getRawUpstream(ctx, "https://fapi.binance.com/fapi/v1/openInterest?symbol="+sym); e2 == nil && c2 == http.StatusOK {
		var oi struct {
			OpenInterest string `json:"openInterest"`
		}
		if json.Unmarshal(rawOI, &oi) == nil && leg.MarkPrice > 0 {
			leg.OpenInterestUSD = parseF64(oi.OpenInterest) * leg.MarkPrice
		}
	}
	if c3, raw24, e3 := s.getRawUpstream(ctx, "https://fapi.binance.com/fapi/v1/ticker/24hr?symbol="+sym); e3 == nil && c3 == http.StatusOK {
		var t24 struct {
			QuoteVolume string `json:"quoteVolume"`
		}
		if json.Unmarshal(raw24, &t24) == nil {
			leg.Volume24hUSD = parseF64(t24.QuoteVolume)
		}
	}
	if leg.MarkPrice > 0 {
		leg.Status = "ok"
		if c4, rawK, e4 := s.getRawUpstream(ctx, "https://fapi.binance.com/fapi/v1/klines?symbol="+sym+"&interval=5m&limit=12"); e4 == nil && c4 == http.StatusOK {
			buyUSD, sellUSD := parseBinanceTakerKlineTotals(rawK)
			leg.BuyUSD += buyUSD
			leg.SellUSD += sellUSD
		}
	}
	return leg
}

func parseBinanceTakerKlineTotals(raw []byte) (buyUSD, sellUSD float64) {
	var rows [][]any
	if json.Unmarshal(raw, &rows) != nil {
		return 0, 0
	}
	for _, r := range rows {
		if len(r) < 11 {
			continue
		}
		totalQuote, _ := parseFloatStrict(r[7])
		takerBuyQuote, _ := parseFloatStrict(r[10])
		if totalQuote <= 0 || takerBuyQuote < 0 {
			continue
		}
		if takerBuyQuote > totalQuote {
			takerBuyQuote = totalQuote
		}
		buyUSD += takerBuyQuote
		sellUSD += totalQuote - takerBuyQuote
	}
	return buyUSD, sellUSD
}

func (s *Service) fetchBybitLinearLeg(ctx context.Context, base string) VenueCompositeLeg {
	sym := base + "USDT"
	leg := VenueCompositeLeg{Venue: VenueBybit, Symbol: sym, Status: "unavailable"}
	code, body, err := s.getRawUpstream(ctx, "https://api.bybit.com/v5/market/tickers?category=linear&symbol="+sym)
	if code == http.StatusForbidden || code == http.StatusUnavailableForLegalReasons {
		leg.Status = "geoblocked"
		return leg
	}
	if err != nil || code != http.StatusOK {
		return leg
	}
	var resp struct {
		Result struct {
			List []struct {
				MarkPrice         string `json:"markPrice"`
				IndexPrice        string `json:"indexPrice"`
				FundingRate       string `json:"fundingRate"`
				OpenInterestValue string `json:"openInterestValue"`
				Turnover24h       string `json:"turnover24h"`
			} `json:"list"`
		} `json:"result"`
	}
	if json.Unmarshal(body, &resp) != nil || len(resp.Result.List) == 0 {
		return leg
	}
	it := resp.Result.List[0]
	leg.MarkPrice = parseF64(it.MarkPrice)
	leg.IndexPrice = parseF64(it.IndexPrice)
	leg.FundingRate = parseF64(it.FundingRate)
	leg.OpenInterestUSD = parseF64(it.OpenInterestValue)
	leg.Volume24hUSD = parseF64(it.Turnover24h)
	if leg.MarkPrice > 0 {
		leg.Status = "ok"
	}
	return leg
}

func (s *Service) fetchOKXSwapLeg(ctx context.Context, base string) VenueCompositeLeg {
	sym := base + "-USDT-SWAP"
	leg := VenueCompositeLeg{Venue: VenueOKX, Symbol: sym, Status: "unavailable"}
	code, body, err := s.getRawUpstream(ctx, "https://www.okx.com/api/v5/market/ticker?instId="+sym)
	if err != nil || code != http.StatusOK {
		return leg
	}
	var tick struct {
		Data []struct {
			Last      string `json:"last"`
			VolCcy24h string `json:"volCcy24h"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &tick) != nil || len(tick.Data) == 0 {
		return leg
	}
	leg.MarkPrice = parseF64(tick.Data[0].Last)
	leg.Volume24hUSD = parseF64(tick.Data[0].VolCcy24h) * leg.MarkPrice

	if c2, b2, e2 := s.getRawUpstream(ctx, "https://www.okx.com/api/v5/public/funding-rate?instId="+sym); e2 == nil && c2 == http.StatusOK {
		var fr struct {
			Data []struct {
				FundingRate string `json:"fundingRate"`
			} `json:"data"`
		}
		if json.Unmarshal(b2, &fr) == nil && len(fr.Data) > 0 {
			leg.FundingRate = parseF64(fr.Data[0].FundingRate)
		}
	}
	if c3, b3, e3 := s.getRawUpstream(ctx, "https://www.okx.com/api/v5/public/open-interest?instType=SWAP&instId="+sym); e3 == nil && c3 == http.StatusOK {
		var oi struct {
			Data []struct {
				OiUsd string `json:"oiUsd"`
				OiCcy string `json:"oiCcy"`
			} `json:"data"`
		}
		if json.Unmarshal(b3, &oi) == nil && len(oi.Data) > 0 {
			if usd := parseF64(oi.Data[0].OiUsd); usd > 0 {
				leg.OpenInterestUSD = usd
			} else {
				leg.OpenInterestUSD = parseF64(oi.Data[0].OiCcy) * leg.MarkPrice
			}
		}
	}
	if leg.MarkPrice > 0 {
		leg.Status = "ok"
	}
	return leg
}

func (s *Service) fetchHyperliquidPerpLeg(ctx context.Context, base string) VenueCompositeLeg {
	leg := VenueCompositeLeg{Venue: VenueHyperliquid, Symbol: base, Status: "unavailable"}
	raw, err := s.client.postJSON(ctx, "https://api.hyperliquid.xyz/info", []byte(`{"type":"metaAndAssetCtxs"}`))
	if err != nil {
		return leg
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) != nil || len(arr) < 2 {
		return leg
	}
	var meta struct {
		Universe []struct {
			Name string `json:"name"`
		} `json:"universe"`
	}
	var ctxs []struct {
		MarkPx       string `json:"markPx"`
		OraclePx     string `json:"oraclePx"`
		Funding      string `json:"funding"`
		OpenInterest string `json:"openInterest"`
		DayNtlVlm    string `json:"dayNtlVlm"`
	}
	if json.Unmarshal(arr[0], &meta) != nil || json.Unmarshal(arr[1], &ctxs) != nil {
		return leg
	}
	for i, u := range meta.Universe {
		if i >= len(ctxs) {
			break
		}
		if strings.EqualFold(u.Name, base) {
			mark := parseF64(ctxs[i].MarkPx)
			leg.MarkPrice = mark
			leg.IndexPrice = parseF64(ctxs[i].OraclePx)
			// Hyperliquid reports 1h funding; multiply by 8 for 8h-equivalent cross-exchange normalization.
			leg.FundingRate = parseF64(ctxs[i].Funding) * 8
			leg.OpenInterestUSD = parseF64(ctxs[i].OpenInterest) * mark
			leg.Volume24hUSD = parseF64(ctxs[i].DayNtlVlm)
			if mark > 0 {
				leg.Status = "ok"
			}
			break
		}
	}
	return leg
}

func (s *Service) fetchDeribitPerpLeg(ctx context.Context, base string) VenueCompositeLeg {
	sym := base + "-PERPETUAL"
	leg := VenueCompositeLeg{Venue: VenueDeribit, Symbol: sym, Status: "unavailable"}
	if base != "BTC" && base != "ETH" && base != "SOL" {
		return leg
	}
	if base == "SOL" {
		sym = "SOL_USDC-PERPETUAL"
		leg.Symbol = sym
	}
	code, body, err := s.getRawUpstream(ctx, "https://www.deribit.com/api/v2/public/ticker?instrument_name="+sym)
	if err != nil || code != http.StatusOK {
		return leg
	}
	var resp struct {
		Result struct {
			MarkPrice    float64 `json:"mark_price"`
			IndexPrice   float64 `json:"index_price"`
			Funding8h    float64 `json:"funding_8h"`
			OpenInterest float64 `json:"open_interest"`
			Stats        struct {
				VolumeUSD float64 `json:"volume_usd"`
			} `json:"stats"`
		} `json:"result"`
	}
	if json.Unmarshal(body, &resp) != nil || resp.Result.MarkPrice <= 0 {
		return leg
	}
	leg.MarkPrice = resp.Result.MarkPrice
	leg.IndexPrice = resp.Result.IndexPrice
	leg.FundingRate = resp.Result.Funding8h
	leg.OpenInterestUSD = resp.Result.OpenInterest
	leg.Volume24hUSD = resp.Result.Stats.VolumeUSD
	leg.Status = "ok"
	return leg
}

type krakenFuturesTicker struct {
	Symbol              string  `json:"symbol"`
	Tag                 string  `json:"tag"`
	MarkPrice           float64 `json:"markPrice"`
	IndexPrice          float64 `json:"indexPrice"`
	OpenInterest        float64 `json:"openInterest"`
	VolumeQuote         float64 `json:"volumeQuote"`
	RelativeFundingRate float64 `json:"relativeFundingRate"`
	Suspended           bool    `json:"suspended"`
}

func (s *Service) fetchKrakenFuturesLeg(ctx context.Context, base string) VenueCompositeLeg {
	kBase := strings.ToUpper(strings.TrimSpace(base))
	switch kBase {
	case "BTC":
		kBase = "XBT"
	case "DOGE":
		kBase = "XDG"
	}
	sym := "PF_" + kBase + "USD"
	leg := VenueCompositeLeg{Venue: VenueKraken, Symbol: sym, MarketType: "perp", Status: "unavailable"}
	var tickers []krakenFuturesTicker
	hasCached := false
	if s.krakenTickersCache != nil {
		tickers, hasCached = s.krakenTickersCache.get("all")
	}
	if !hasCached {
		raw, err := s.flight.Do(ctx, "kraken-futures-tickers", func(ctx context.Context) (any, error) {
			tCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			code, body, err := s.getRawUpstream(tCtx, "https://futures.kraken.com/derivatives/api/v3/tickers")
			if err != nil || code != http.StatusOK {
				return []krakenFuturesTicker{}, nil
			}
			var resp struct {
				Tickers []krakenFuturesTicker `json:"tickers"`
			}
			if json.Unmarshal(body, &resp) != nil {
				return []krakenFuturesTicker{}, nil
			}
			if s.krakenTickersCache != nil {
				s.krakenTickersCache.set("all", resp.Tickers, 15*time.Second)
			}
			return resp.Tickers, nil
		})
		if err == nil {
			tickers, _ = raw.([]krakenFuturesTicker)
		}
	}
	for _, tk := range tickers {
		if !strings.EqualFold(tk.Symbol, sym) || tk.Suspended {
			continue
		}
		if tk.MarkPrice > 0 {
			leg.MarkPrice = tk.MarkPrice
			leg.IndexPrice = tk.IndexPrice
			leg.OpenInterestUSD = round2(tk.OpenInterest * tk.MarkPrice)
			leg.Volume24hUSD = round2(tk.VolumeQuote)
			// Kraken Futures relativeFundingRate is 1h relative rate; multiply by 8 for 8h cross-exchange parity.
			leg.FundingRate = tk.RelativeFundingRate * 8
			leg.Status = "ok"
		}
		break
	}
	return leg
}

func (s *Service) fetchLighterFundingRates(ctx context.Context) map[string]float64 {
	if s.lighterFundingCache != nil {
		if hit, ok := s.lighterFundingCache.get("lighter"); ok {
			return hit
		}
	}
	raw, err := s.flight.Do(ctx, "lighter-funding-rates", func(ctx context.Context) (any, error) {
		tCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		code, body, err := s.getRawUpstream(tCtx, "https://mainnet.zklighter.elliot.ai/api/v1/funding-rates")
		if err != nil || code != http.StatusOK {
			return map[string]float64{}, nil
		}
		var resp struct {
			FundingRates []struct {
				Exchange string  `json:"exchange"`
				Symbol   string  `json:"symbol"`
				Rate     float64 `json:"rate"`
			} `json:"funding_rates"`
		}
		if json.Unmarshal(body, &resp) != nil {
			return map[string]float64{}, nil
		}
		rates := make(map[string]float64, 64)
		for _, r := range resp.FundingRates {
			if !strings.EqualFold(strings.TrimSpace(r.Exchange), "lighter") {
				continue
			}
			sym := strings.ToUpper(strings.TrimSpace(r.Symbol))
			if sym != "" && isFiniteFloat(r.Rate) {
				rates[sym] = r.Rate
			}
		}
		if s.lighterFundingCache != nil {
			s.lighterFundingCache.set("lighter", rates, 30*time.Second)
		}
		return rates, nil
	})
	if err != nil {
		return nil
	}
	out, _ := raw.(map[string]float64)
	return out
}

func (s *Service) fetchLighterPerpLeg(ctx context.Context, base string) VenueCompositeLeg {
	sym := strings.ToUpper(strings.TrimSpace(base))
	leg := VenueCompositeLeg{Venue: VenueLighter, Symbol: sym, MarketType: "perp", Status: "unavailable"}
	instruments, err := s.listLighterInstrumentsForVenue(ctx, VenueLighter)
	if err != nil || len(instruments) == 0 {
		return leg
	}
	for _, inst := range instruments {
		if inst.IsSpot {
			continue
		}
		if !strings.EqualFold(inst.Base, sym) && !strings.EqualFold(inst.Symbol, sym) {
			continue
		}
		if inst.MarkPrice > 0 {
			leg.Symbol = inst.Symbol
			leg.MarkPrice = inst.MarkPrice
			leg.OpenInterestUSD = round2(inst.OpenInterestUSD)
			leg.Volume24hUSD = round2(inst.Volume24hUSD)
			leg.FundingRate = inst.Funding8hRate
			if leg.FundingRate == 0 {
				if rates := s.fetchLighterFundingRates(ctx); rates != nil {
					if r, ok := rates[sym]; ok {
						leg.FundingRate = r
					}
				}
			}
			leg.Status = "ok"
		}
		break
	}
	return leg
}

func (s *Service) fetchBinanceSpotLeg(ctx context.Context, base string) VenueCompositeLeg {
	sym := base + "USDT"
	leg := VenueCompositeLeg{Venue: VenueBinance, Symbol: sym, MarketType: "spot", Status: "unavailable"}
	if rawK, kErr := s.client.getBinance(ctx, fmt.Sprintf("/api/v3/klines?symbol=%s&interval=5m&limit=12", url.QueryEscape(sym))); kErr == nil {
		var rows [][]any
		if json.Unmarshal(rawK, &rows) == nil && len(rows) > 0 {
			buyUSD, sellUSD := parseBinanceTakerKlineTotals(rawK)
			lastClose, _ := parseFloatStrict(rows[len(rows)-1][4])
			if lastClose > 0 {
				leg.MarkPrice = lastClose
				leg.BuyUSD = round2(buyUSD)
				leg.SellUSD = round2(sellUSD)
				leg.CVDUSD = round2(buyUSD - sellUSD)
				leg.Status = "ok"
				return leg
			}
		}
	}
	raw, err := s.client.getBinance(ctx, fmt.Sprintf("/api/v3/trades?symbol=%s&limit=60", url.QueryEscape(sym)))
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "451") || strings.Contains(strings.ToLower(err.Error()), "restricted") {
			leg.Status = "geoblocked"
		}
		return leg
	}
	var rows []struct {
		Price        string `json:"price"`
		Qty          string `json:"qty"`
		IsBuyerMaker bool   `json:"isBuyerMaker"`
	}
	if json.Unmarshal(raw, &rows) != nil || len(rows) == 0 {
		return leg
	}
	for _, r := range rows {
		px := parseF64(r.Price)
		sz := parseF64(r.Qty)
		if px <= 0 || sz <= 0 {
			continue
		}
		leg.MarkPrice = px
		ntl := px * sz
		if r.IsBuyerMaker {
			leg.SellUSD += ntl
		} else {
			leg.BuyUSD += ntl
		}
	}
	leg.CVDUSD = round2(leg.BuyUSD - leg.SellUSD)
	leg.BuyUSD = round2(leg.BuyUSD)
	leg.SellUSD = round2(leg.SellUSD)
	if leg.MarkPrice > 0 {
		leg.Status = "ok"
	}
	return leg
}

func (s *Service) fetchCoinbaseSpotLeg(ctx context.Context, base string) VenueCompositeLeg {
	sym := base + "-USD"
	leg := VenueCompositeLeg{Venue: VenueCoinbase, Symbol: sym, MarketType: "spot", Status: "unavailable"}
	code, body, err := s.getRawUpstream(ctx, "https://api.exchange.coinbase.com/products/"+url.PathEscape(sym)+"/trades?limit=60")
	if err != nil || code != http.StatusOK {
		return leg
	}
	ticks, tErr := ParseCoinbaseTrades(body)
	if tErr != nil || len(ticks) == 0 {
		return leg
	}
	for _, t := range ticks {
		leg.MarkPrice = t.Price
		ntl := t.Price * t.Size
		if t.Side == "buy" {
			leg.BuyUSD += ntl
		} else {
			leg.SellUSD += ntl
		}
	}
	leg.CVDUSD = round2(leg.BuyUSD - leg.SellUSD)
	leg.BuyUSD = round2(leg.BuyUSD)
	leg.SellUSD = round2(leg.SellUSD)
	if leg.MarkPrice > 0 {
		leg.Status = "ok"
	}
	return leg
}

type takerBar struct {
	TimeSec int64
	BuyUSD  float64
	SellUSD float64
}

func selectHistoricalExchangePeriod(bucketSec int64) (binInterval, bybitPeriod string) {
	switch {
	case bucketSec <= 300:
		return "5m", "5min"
	case bucketSec <= 900:
		return "15m", "15min"
	case bucketSec <= 1800:
		return "30m", "30min"
	case bucketSec <= 3600:
		return "1h", "1h"
	default:
		return "4h", "4h"
	}
}

func (s *Service) fetchHistoricalExchangeSeries(
	ctx context.Context,
	enabled func(string) bool,
	base string,
	fromSec, toSec, bucketSec int64,
	refPrice float64,
) (derivPoints []DerivativeSnapshot, spotBars []takerBar, perpBars []takerBar) {
	sym := base + "USDT"
	okxSym := base + "-USDT-SWAP"
	binIv, bybitIv := selectHistoricalExchangePeriod(bucketSec)
	var mu sync.Mutex
	var wg sync.WaitGroup
	fetch := func(venue string, read func()) {
		if enabled(venue) {
			wg.Go(read)
		}
	}

	// 1. Binance Futures taker klines (perp CVD history) & Spot taker klines (spot CVD history)
	fetch(VenueBinance, func() {
		if code, raw, err := s.getRawUpstream(ctx, fmt.Sprintf("https://fapi.binance.com/fapi/v1/klines?symbol=%s&interval=%s&limit=48", url.QueryEscape(sym), binIv)); err == nil && code == http.StatusOK {
			bars := parseBinanceTakerKlineSeries(raw, fromSec, toSec)
			if len(bars) > 0 {
				mu.Lock()
				perpBars = append(perpBars, bars...)
				mu.Unlock()
			}
		}
	})
	fetch(VenueBinance, func() {
		if raw, err := s.client.getBinance(ctx, fmt.Sprintf("/api/v3/klines?symbol=%s&interval=%s&limit=48", url.QueryEscape(sym), binIv)); err == nil {
			bars := parseBinanceTakerKlineSeries(raw, fromSec, toSec)
			if len(bars) > 0 {
				mu.Lock()
				spotBars = append(spotBars, bars...)
				mu.Unlock()
			}
		}
	})

	// 2. Binance Futures historical OI + funding
	fetch(VenueBinance, func() {
		var out []DerivativeSnapshot
		if code, raw, err := s.getRawUpstream(ctx, fmt.Sprintf("https://fapi.binance.com/futures/data/openInterestHist?symbol=%s&period=%s&limit=48", url.QueryEscape(sym), binIv)); err == nil && code == http.StatusOK {
			var rows []struct {
				SumOpenInterestValue string `json:"sumOpenInterestValue"`
				Timestamp            int64  `json:"timestamp"`
			}
			if json.Unmarshal(raw, &rows) == nil {
				for _, r := range rows {
					ts := r.Timestamp / 1000
					oi := parseF64(r.SumOpenInterestValue)
					if ts >= fromSec && ts <= toSec+bucketSec && oi > 0 {
						out = append(out, DerivativeSnapshot{Venue: VenueBinance, Symbol: sym, Base: base, Time: ts, OpenInterestUSD: oi, Status: "ok"})
					}
				}
			}
		}
		if code, raw, err := s.getRawUpstream(ctx, fmt.Sprintf("https://fapi.binance.com/fapi/v1/fundingRate?symbol=%s&limit=16", url.QueryEscape(sym))); err == nil && code == http.StatusOK {
			var rows []struct {
				FundingTime int64  `json:"fundingTime"`
				FundingRate string `json:"fundingRate"`
			}
			if json.Unmarshal(raw, &rows) == nil {
				for _, r := range rows {
					ts := r.FundingTime / 1000
					if ts >= fromSec && ts <= toSec+bucketSec {
						out = append(out, DerivativeSnapshot{Venue: VenueBinance, Symbol: sym, Base: base, Time: ts, FundingRate: parseF64(r.FundingRate), Status: "ok"})
					}
				}
			}
		}
		if len(out) > 0 {
			mu.Lock()
			derivPoints = append(derivPoints, out...)
			mu.Unlock()
		}
	})

	// 3. Bybit Linear historical OI (API returns openInterest in base-asset coins; scale by refPrice for USD parity)
	fetch(VenueBybit, func() {
		if refPrice <= 0 {
			return
		}
		var out []DerivativeSnapshot
		if code, raw, err := s.getRawUpstream(ctx, fmt.Sprintf("https://api.bybit.com/v5/market/open-interest?category=linear&symbol=%s&intervalTime=%s&limit=48", url.QueryEscape(sym), bybitIv)); err == nil && code == http.StatusOK {
			var resp struct {
				Result struct {
					List []struct {
						OpenInterest string `json:"openInterest"`
						Timestamp    string `json:"timestamp"`
					} `json:"list"`
				} `json:"result"`
			}
			if json.Unmarshal(raw, &resp) == nil {
				for _, r := range resp.Result.List {
					tsMs, _ := strconv.ParseInt(strings.TrimSpace(r.Timestamp), 10, 64)
					oiBase := parseF64(r.OpenInterest)
					if tsMs/1000 >= fromSec && oiBase > 0 {
						out = append(out, DerivativeSnapshot{Venue: VenueBybit, Symbol: sym, Base: base, Time: tsMs / 1000, OpenInterestUSD: round2(oiBase * refPrice), Status: "ok"})
					}
				}
			}
		}
		if len(out) > 0 {
			mu.Lock()
			derivPoints = append(derivPoints, out...)
			mu.Unlock()
		}
	})

	// 4. OKX Swap historical funding & historical USD Open Interest (globally reachable, zero API key)
	fetch(VenueOKX, func() {
		var out []DerivativeSnapshot
		if code, raw, err := s.getRawUpstream(ctx, fmt.Sprintf("https://www.okx.com/api/v5/public/funding-rate-history?instId=%s&limit=24", url.QueryEscape(okxSym))); err == nil && code == http.StatusOK {
			var resp struct {
				Data []struct {
					FundingRate string `json:"fundingRate"`
					FundingTime string `json:"fundingTime"`
				} `json:"data"`
			}
			if json.Unmarshal(raw, &resp) == nil {
				for _, r := range resp.Data {
					tsMs, _ := strconv.ParseInt(strings.TrimSpace(r.FundingTime), 10, 64)
					if tsMs/1000 >= fromSec {
						out = append(out, DerivativeSnapshot{Venue: VenueOKX, Symbol: okxSym, Base: base, Time: tsMs / 1000, FundingRate: parseF64(r.FundingRate), Status: "ok"})
					}
				}
			}
		}
		okxPeriod := "1H"
		if bucketSec <= 300 {
			okxPeriod = "5m"
		} else if bucketSec >= 86400 {
			okxPeriod = "1D"
		}
		if code, raw, err := s.getRawUpstream(ctx, fmt.Sprintf("https://www.okx.com/api/v5/rubik/stat/contracts/open-interest-volume?ccy=%s&period=%s", url.QueryEscape(base), okxPeriod)); err == nil && code == http.StatusOK {
			var resp struct {
				Data [][]string `json:"data"`
			}
			if json.Unmarshal(raw, &resp) == nil {
				for _, r := range resp.Data {
					if len(r) < 2 {
						continue
					}
					tsMs, _ := strconv.ParseInt(strings.TrimSpace(r[0]), 10, 64)
					oiUSD := parseF64(r[1])
					if tsMs/1000 >= fromSec && tsMs/1000 <= toSec+bucketSec && oiUSD > 0 {
						out = append(out, DerivativeSnapshot{Venue: VenueOKX, Symbol: okxSym, Base: base, Time: tsMs / 1000, OpenInterestUSD: oiUSD, Status: "ok"})
					}
				}
			}
		}
		if len(out) > 0 {
			mu.Lock()
			derivPoints = append(derivPoints, out...)
			mu.Unlock()
		}
	})

	// 5. Hyperliquid funding history
	fetch(VenueHyperliquid, func() {
		reqBody, _ := json.Marshal(map[string]any{
			"type":      "fundingHistory",
			"coin":      base,
			"startTime": fromSec * 1000,
		})
		if raw, err := s.client.postJSON(ctx, "https://api.hyperliquid.xyz/info", reqBody); err == nil {
			var rows []struct {
				Coin        string `json:"coin"`
				FundingRate string `json:"fundingRate"`
				Time        int64  `json:"time"`
			}
			if json.Unmarshal(raw, &rows) == nil {
				var out []DerivativeSnapshot
				for _, r := range rows {
					if r.Time/1000 >= fromSec {
						out = append(out, DerivativeSnapshot{Venue: VenueHyperliquid, Symbol: base, Base: base, Time: r.Time / 1000, FundingRate: parseF64(r.FundingRate) * 8, Status: "ok"})
					}
				}
				if len(out) > 0 {
					mu.Lock()
					derivPoints = append(derivPoints, out...)
					mu.Unlock()
				}
			}
		}
	})

	wg.Wait()
	return derivPoints, spotBars, perpBars
}

func parseBinanceTakerKlineSeries(raw []byte, fromSec, toSec int64) []takerBar {
	var rows [][]any
	if json.Unmarshal(raw, &rows) != nil {
		return nil
	}
	out := make([]takerBar, 0, len(rows))
	for _, r := range rows {
		if len(r) < 11 {
			continue
		}
		openMs, _ := parseFloatStrict(r[0])
		ts := int64(openMs) / 1000
		if ts < fromSec || (toSec > 0 && ts > toSec) {
			continue
		}
		totalQuote, _ := parseFloatStrict(r[7])
		takerBuyQuote, _ := parseFloatStrict(r[10])
		if totalQuote <= 0 || takerBuyQuote < 0 {
			continue
		}
		if takerBuyQuote > totalQuote {
			takerBuyQuote = totalQuote
		}
		out = append(out, takerBar{
			TimeSec: ts,
			BuyUSD:  takerBuyQuote,
			SellUSD: totalQuote - takerBuyQuote,
		})
	}
	return out
}

func (s *Service) buildCompositeHistory(
	ctx context.Context,
	venues recordedVenues,
	base string,
	nowSec, windowSec int64,
	curOI, curFunding, refPrice, curBasisBps float64,
	legs []VenueCompositeLeg,
	trades []RecordedTrade,
	liqs []LiquidationEvent,
) []CompositePoint {
	fromSec := nowSec - windowSec
	bucketSec := max(int64(60), windowSec/48)

	var derivs []DerivativeSnapshot
	if s.store != nil {
		derivs, _ = s.store.queryRecordedDerivatives(ctx, venues, base, fromSec, nowSec, 2000)
	}
	var spotBars, perpBars []takerBar
	// Count distinct recorded buckets first; backfill historical series from exchanges when thin.
	distinctRecBuckets := make(map[int64]bool)
	for _, d := range derivs {
		distinctRecBuckets[(d.Time/bucketSec)*bucketSec] = true
	}
	if len(distinctRecBuckets) < 4 {
		hCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		histDerivs, sBars, pBars := s.fetchHistoricalExchangeSeries(hCtx, venues.includes, base, fromSec, nowSec, bucketSec, refPrice)
		cancel()
		derivs = append(derivs, histDerivs...)
		spotBars = sBars
		perpBars = pBars
	}

	// Deduplicate derivatives per (venue, symbol) within each time bucket so multi-sample intervals don't double-count OI.
	byBucketDerivs := make(map[int64]map[string]DerivativeSnapshot)
	spotDeltaByBucket := make(map[int64]float64)
	perpDeltaByBucket := make(map[int64]float64)
	longLiqByBucket := make(map[int64]float64)
	shortLiqByBucket := make(map[int64]float64)
	bucketSet := make(map[int64]bool)

	for _, d := range derivs {
		bk := (d.Time / bucketSec) * bucketSec
		if bk <= 0 {
			continue
		}
		bucketSet[bk] = true
		m := byBucketDerivs[bk]
		if m == nil {
			m = make(map[string]DerivativeSnapshot)
			byBucketDerivs[bk] = m
		}
		k := d.Venue + "|" + d.Symbol
		prev, exists := m[k]
		if !exists || d.Time >= prev.Time {
			// Merge partial historical OI vs funding records for the same venue cleanly.
			merged := d
			if exists {
				if merged.OpenInterestUSD <= 0 {
					merged.OpenInterestUSD = prev.OpenInterestUSD
				}
				if merged.FundingRate == 0 {
					merged.FundingRate = prev.FundingRate
				}
			}
			m[k] = merged
		}
	}

	for _, b := range spotBars {
		bk := (b.TimeSec / bucketSec) * bucketSec
		bucketSet[bk] = true
		spotDeltaByBucket[bk] += b.BuyUSD - b.SellUSD
	}
	for _, b := range perpBars {
		bk := (b.TimeSec / bucketSec) * bucketSec
		bucketSet[bk] = true
		perpDeltaByBucket[bk] += b.BuyUSD - b.SellUSD
	}
	for _, tr := range trades {
		bk := ((tr.TimeMs / 1000) / bucketSec) * bucketSec
		if bk <= 0 {
			continue
		}
		bucketSet[bk] = true
		delta := tr.NotionalUSD
		if delta <= 0 {
			delta = tr.Price * tr.Size
		}
		if strings.EqualFold(tr.Side, "sell") {
			delta = -delta
		} else if !strings.EqualFold(tr.Side, "buy") {
			continue
		}
		if inferTradeMarketType(tr.Venue, tr.Symbol) == "spot" {
			spotDeltaByBucket[bk] += delta
		} else {
			perpDeltaByBucket[bk] += delta
		}
	}
	for _, liq := range liqs {
		bk := ((liq.Time / 1000) / bucketSec) * bucketSec
		if bk <= 0 {
			continue
		}
		bucketSet[bk] = true
		ntl := liq.NotionalUSD
		if ntl <= 0 {
			ntl = liq.Price * liq.Size
		}
		if strings.EqualFold(liq.Side, "long") {
			longLiqByBucket[bk] += ntl
		} else {
			shortLiqByBucket[bk] += ntl
		}
	}

	curBk := (nowSec / bucketSec) * bucketSec
	bucketSet[curBk] = true

	keys := make([]int64, 0, len(bucketSet))
	for bk := range bucketSet {
		keys = append(keys, bk)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })

	// Map live active perp venue OI so partial historical buckets (e.g. Binance/Bybit-only history)
	// can anchor the constant baseline of non-historical venues cleanly without causing a fake last-bar cliff.
	livePerpOIByVenue := make(map[string]float64)
	for _, l := range legs {
		if l.Status == "ok" && l.MarketType != "spot" && l.OpenInterestUSD > 0 {
			livePerpOIByVenue[l.Venue] += l.OpenInterestUSD
		}
	}

	var cumSpot, cumPerp, prevOI float64
	pts := make([]CompositePoint, 0, len(keys))
	for _, bk := range keys {
		var oiSum, fNum, fOI, basisNum, basisOI float64
		presentOIVenues := make(map[string]bool)
		for _, d := range byBucketDerivs[bk] {
			if d.OpenInterestUSD > 0 {
				oiSum += d.OpenInterestUSD
				presentOIVenues[d.Venue] = true
				fNum += d.FundingRate * d.OpenInterestUSD
				fOI += d.OpenInterestUSD
				if d.MarkPrice > 0 && d.IndexPrice > 0 {
					bBps := ((d.MarkPrice - d.IndexPrice) / d.IndexPrice) * 10000.0
					basisNum += bBps * d.OpenInterestUSD
					basisOI += d.OpenInterestUSD
				}
			}
		}
		if bk != curBk && oiSum > 0 && len(presentOIVenues) < len(livePerpOIByVenue) {
			for venue, liveOI := range livePerpOIByVenue {
				if !presentOIVenues[venue] {
					oiSum += liveOI
				}
			}
		}
		fr := 0.0
		if fOI > 0 {
			fr = fNum / fOI
		} else if len(byBucketDerivs[bk]) > 0 {
			// Fallback simple mean if funding history lacks per-point OI weights.
			var fSum float64
			var fCnt int
			for _, d := range byBucketDerivs[bk] {
				if d.FundingRate != 0 {
					fSum += d.FundingRate
					fCnt++
				}
			}
			if fCnt > 0 {
				fr = fSum / float64(fCnt)
			}
		}
		bkBasis := 0.0
		if basisOI > 0 {
			bkBasis = round2(basisNum / basisOI)
		}
		if bk == curBk {
			if curOI > 0 {
				oiSum = curOI
			}
			if curFunding != 0 {
				fr = curFunding
			}
			if curBasisBps != 0 {
				bkBasis = curBasisBps
			}
		}
		oiDeltaUSD := 0.0
		oiDeltaPct := 0.0
		if prevOI > 0 && oiSum > 0 {
			oiDeltaUSD = round2(oiSum - prevOI)
			oiDeltaPct = math.Round(((oiSum-prevOI)/prevOI)*1000000.0) / 10000.0
		}
		if oiSum > 0 {
			prevOI = oiSum
		}
		sDelta := spotDeltaByBucket[bk]
		pDelta := perpDeltaByBucket[bk]
		cumSpot += sDelta
		cumPerp += pDelta
		pts = append(pts, CompositePoint{
			Time:                  bk,
			CVDUSD:                round2(cumSpot + cumPerp),
			SpotCVDUSD:            round2(cumSpot),
			PerpCVDUSD:            round2(cumPerp),
			SpotPerpDivergenceUSD: round2(cumSpot - cumPerp),
			DeltaUSD:              round2(sDelta + pDelta),
			OpenInterestUSD:       round2(oiSum),
			OIDeltaUSD:            oiDeltaUSD,
			OIDeltaPct:            oiDeltaPct,
			FundingRate:           fr,
			BasisBps:              bkBasis,
			AnnualizedBasisPct:    round2(fr * 3.0 * 365.0 * 100.0),
			LongLiqUSD:            round2(longLiqByBucket[bk]),
			ShortLiqUSD:           round2(shortLiqByBucket[bk]),
		})
	}
	if len(pts) == 1 {
		var sLeg, pLeg float64
		for _, l := range legs {
			if l.MarketType == "spot" {
				sLeg += l.CVDUSD
			} else {
				pLeg += l.CVDUSD
			}
		}
		if pts[0].SpotCVDUSD == 0 {
			pts[0].SpotCVDUSD = round2(sLeg)
		}
		if pts[0].PerpCVDUSD == 0 {
			pts[0].PerpCVDUSD = round2(pLeg)
		}
		if pts[0].CVDUSD == 0 {
			pts[0].CVDUSD = round2(sLeg + pLeg)
			pts[0].DeltaUSD = round2(sLeg + pLeg)
		}
	}
	return pts
}

func buildFixtureComposite(base string, windowSec, nowSec int64) CompositeSnapshot {
	refPrice := 95000.0
	switch base {
	case "ETH":
		refPrice = 3450.0
	case "SOL":
		refPrice = 185.0
	}
	scale := refPrice / 95000.0
	legs := []VenueCompositeLeg{
		{
			Venue: VenueBinance, Symbol: base + "USDT", MarketType: "perp", Status: "ok",
			MarkPrice: refPrice, FundingRate: 0.00011, OpenInterestUSD: round2(6_450_000_000 * scale),
			Volume24hUSD: round2(18_200_000_000 * scale), BuyUSD: round2(42_500_000 * scale), SellUSD: round2(36_100_000 * scale),
			CVDUSD: round2(6_400_000 * scale), LongLiqUSD: round2(1_420_000 * scale), ShortLiqUSD: round2(2_180_000 * scale), UpdatedAt: nowSec,
		},
		{
			Venue: VenueBybit, Symbol: base + "USDT", MarketType: "perp", Status: "ok",
			MarkPrice: refPrice * 1.0001, FundingRate: 0.00009, OpenInterestUSD: round2(3_820_000_000 * scale),
			Volume24hUSD: round2(9_400_000_000 * scale), BuyUSD: round2(24_100_000 * scale), SellUSD: round2(20_800_000 * scale),
			CVDUSD: round2(3_300_000 * scale), LongLiqUSD: round2(860_000 * scale), ShortLiqUSD: round2(1_310_000 * scale), UpdatedAt: nowSec,
		},
		{
			Venue: VenueOKX, Symbol: base + "-USDT-SWAP", MarketType: "perp", Status: "ok",
			MarkPrice: refPrice * 0.9999, FundingRate: 0.00010, OpenInterestUSD: round2(2_910_000_000 * scale),
			Volume24hUSD: round2(7_100_000_000 * scale), BuyUSD: round2(17_800_000 * scale), SellUSD: round2(15_900_000 * scale),
			CVDUSD: round2(1_900_000 * scale), LongLiqUSD: round2(510_000 * scale), ShortLiqUSD: round2(780_000 * scale), UpdatedAt: nowSec,
		},
		{
			Venue: VenueHyperliquid, Symbol: base, MarketType: "perp", Status: "ok",
			MarkPrice: refPrice * 1.0002, FundingRate: 0.00014, OpenInterestUSD: round2(1_950_000_000 * scale),
			Volume24hUSD: round2(5_800_000_000 * scale), BuyUSD: round2(19_400_000 * scale), SellUSD: round2(14_900_000 * scale),
			CVDUSD: round2(4_500_000 * scale), LongLiqUSD: round2(410_000 * scale), ShortLiqUSD: round2(920_000 * scale), UpdatedAt: nowSec,
		},
		{
			Venue: VenueDeribit, Symbol: base + "-PERPETUAL", MarketType: "perp", Status: "ok",
			MarkPrice: refPrice * 1.00005, FundingRate: 0.00008, OpenInterestUSD: round2(1_120_000_000 * scale),
			Volume24hUSD: round2(1_650_000_000 * scale), BuyUSD: round2(6_200_000 * scale), SellUSD: round2(5_400_000 * scale),
			CVDUSD: round2(800_000 * scale), LongLiqUSD: round2(190_000 * scale), ShortLiqUSD: round2(260_000 * scale), UpdatedAt: nowSec,
		},
		{
			Venue: VenueBinance, Symbol: base + "USDT", MarketType: "spot", Status: "ok",
			MarkPrice: refPrice * 0.9998, Volume24hUSD: round2(12_400_000_000 * scale),
			BuyUSD: round2(28_600_000 * scale), SellUSD: round2(21_200_000 * scale),
			CVDUSD: round2(7_400_000 * scale), UpdatedAt: nowSec,
		},
		{
			Venue: VenueCoinbase, Symbol: base + "-USD", MarketType: "spot", Status: "ok",
			MarkPrice: refPrice * 0.9999, Volume24hUSD: round2(4_200_000_000 * scale),
			BuyUSD: round2(14_100_000 * scale), SellUSD: round2(10_500_000 * scale),
			CVDUSD: round2(3_600_000 * scale), UpdatedAt: nowSec,
		},
	}

	var totalBuy, totalSell, spotCVD, perpCVD, totalOI, fNum, longLiq, shortLiq float64
	for _, l := range legs {
		totalBuy += l.BuyUSD
		totalSell += l.SellUSD
		if l.MarketType == "spot" {
			spotCVD += l.CVDUSD
		} else {
			perpCVD += l.CVDUSD
			totalOI += l.OpenInterestUSD
			fNum += l.FundingRate * l.OpenInterestUSD
			longLiq += l.LongLiqUSD
			shortLiq += l.ShortLiqUSD
		}
	}
	fundingWeighted := fNum / totalOI

	// Build 32 deterministic historical bars for synchronized sub-pane rendering.
	step := max(int64(60), windowSec/32)
	start := ((nowSec - step*31) / step) * step
	history := make([]CompositePoint, 0, 32)
	cumCVD := 0.0
	cumSpot := 0.0
	cumPerp := 0.0
	prevFixtureOI := 0.0
	for i := 0; i < 32; i++ {
		ts := start + int64(i)*step
		wave := math.Sin(float64(i)*0.42) + 0.35*math.Cos(float64(i)*0.21)
		spotDelta := round2((wave*260_000 + 210_000) * scale)
		perpDelta := round2((wave*390_000 + 270_000) * scale)
		delta := round2(spotDelta + perpDelta)
		cumSpot += spotDelta
		cumPerp += perpDelta
		cumCVD += delta
		oiVal := round2(totalOI * (0.97 + 0.03*float64(i)/31.0 + 0.004*math.Sin(float64(i)*0.5)))
		oiDelta := 0.0
		oiDeltaPct := 0.0
		if prevFixtureOI > 0 {
			oiDelta = round2(oiVal - prevFixtureOI)
			oiDeltaPct = math.Round(((oiVal-prevFixtureOI)/prevFixtureOI)*1000000.0) / 10000.0
		}
		prevFixtureOI = oiVal
		fr := fundingWeighted * (0.85 + 0.3*math.Sin(float64(i)*0.3))
		bBps := round2(2.4 + 1.8*math.Sin(float64(i)*0.35))
		history = append(history, CompositePoint{
			Time:                  ts,
			CVDUSD:                round2(cumCVD),
			SpotCVDUSD:            round2(cumSpot),
			PerpCVDUSD:            round2(cumPerp),
			SpotPerpDivergenceUSD: round2(cumSpot - cumPerp),
			DeltaUSD:              delta,
			OpenInterestUSD:       oiVal,
			OIDeltaUSD:            oiDelta,
			OIDeltaPct:            oiDeltaPct,
			FundingRate:           fr,
			BasisBps:              bBps,
			AnnualizedBasisPct:    round2(fr * 3.0 * 365.0 * 100.0),
			LongLiqUSD:            round2(math.Max(0, -wave) * 320_000 * scale),
			ShortLiqUSD:           round2(math.Max(0, wave) * 410_000 * scale),
		})
	}
	lastFix := history[len(history)-1]

	return CompositeSnapshot{
		Base:                  base,
		WindowSec:             windowSec,
		UpdatedAt:             nowSec,
		Venues:                legs,
		ActiveVenues:          len(legs),
		TotalBuyUSD:           round2(totalBuy),
		TotalSellUSD:          round2(totalSell),
		CompositeCVDUSD:       round2(totalBuy - totalSell),
		SpotCVDUSD:            round2(spotCVD),
		PerpCVDUSD:            round2(perpCVD),
		SpotPerpDivergenceUSD: round2(spotCVD - perpCVD),
		FundingWeighted:       fundingWeighted,
		SpotReferencePrice:    round2(refPrice * 0.99985),
		PerpReferencePrice:    round2(refPrice * 1.0001),
		BasisBps:              2.5,
		AnnualizedBasisPct:    round2(fundingWeighted * 3.0 * 365.0 * 100.0),
		TotalOIUSD:            round2(totalOI),
		OIDeltaUSD:            lastFix.OIDeltaUSD,
		OIDeltaPct:            lastFix.OIDeltaPct,
		LongLiqUSD:            round2(longLiq),
		ShortLiqUSD:           round2(shortLiq),
		TotalLiqUSD:           round2(longLiq + shortLiq),
		History:               history,
		Source:                "fixture",
		Fixture:               true,
	}
}
