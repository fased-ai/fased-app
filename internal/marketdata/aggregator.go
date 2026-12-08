package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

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
	cacheKey := fmt.Sprintf("composite:%s:%d", base, windowSec)
	if hit, ok := s.compositeCache.get(cacheKey); ok {
		return hit, nil
	}

	raw, err := s.flight.Do(cacheKey, func() (any, error) {
		nowSec := s.now().UTC().Unix()
		if s.fixtureMode {
			snap := buildFixtureComposite(base, windowSec, nowSec)
			s.compositeCache.set(cacheKey, snap, 10*time.Second)
			return snap, nil
		}

		// Fan out live public REST reads across the 5 derivatives + 2 Spot venues concurrently.
		fetchers := []func(context.Context, string) VenueCompositeLeg{
			s.fetchBinanceFuturesLeg,
			s.fetchBybitLinearLeg,
			s.fetchOKXSwapLeg,
			s.fetchHyperliquidPerpLeg,
			s.fetchDeribitPerpLeg,
			s.fetchBinanceSpotLeg,
			s.fetchCoinbaseSpotLeg,
		}
		results := make([]VenueCompositeLeg, len(fetchers))
		var wg sync.WaitGroup
		for i, fn := range fetchers {
			wg.Add(1)
			go func(idx int, f func(context.Context, string) VenueCompositeLeg) {
				defer wg.Done()
				results[idx] = f(ctx, base)
			}(i, fn)
		}
		wg.Wait()

		// Incorporate any recorded trades & liquidations inside the window to enrich USD CVD and liq totals.
		fromMs := (nowSec - windowSec) * 1000
		recTrades, _ := s.store.QueryRecordedTrades(ctx, "", "", base, fromMs, nowSec*1000, 2000)
		recLiqs, _ := s.store.QueryRecordedLiquidations(ctx, "", base, fromMs, nowSec*1000, 500)

		buyByVenue := make(map[string]float64)
		sellByVenue := make(map[string]float64)
		for _, tr := range recTrades {
			if strings.EqualFold(tr.Side, "buy") {
				buyByVenue[tr.Venue] += tr.NotionalUSD
			} else {
				sellByVenue[tr.Venue] += tr.NotionalUSD
			}
		}
		longLiqByVenue := make(map[string]float64)
		shortLiqByVenue := make(map[string]float64)
		for _, liq := range recLiqs {
			if strings.EqualFold(liq.Side, "long") {
				longLiqByVenue[liq.Venue] += liq.NotionalUSD
			} else {
				shortLiqByVenue[liq.Venue] += liq.NotionalUSD
			}
		}

		var totalBuy, totalSell, spotCVD, perpCVD, totalOI, weightedFundingNum, totalLongLiq, totalShortLiq float64
		activeCount := 0
		for i := range results {
			leg := &results[i]
			if leg.UpdatedAt == 0 {
				leg.UpdatedAt = nowSec
			}
			if leg.MarketType == "" {
				leg.MarketType = "perp"
			}
			if b := buyByVenue[leg.Venue]; b > 0 {
				leg.BuyUSD += b
			}
			if sl := sellByVenue[leg.Venue]; sl > 0 {
				leg.SellUSD += sl
			}
			leg.CVDUSD = leg.BuyUSD - leg.SellUSD
			leg.LongLiqUSD += longLiqByVenue[leg.Venue]
			leg.ShortLiqUSD += shortLiqByVenue[leg.Venue]

			if leg.MarketType == "spot" {
				spotCVD += leg.CVDUSD
			} else {
				perpCVD += leg.CVDUSD
			}

			if leg.Status == "ok" {
				activeCount++
				if leg.MarketType != "spot" {
					totalOI += leg.OpenInterestUSD
					weightedFundingNum += leg.FundingRate * leg.OpenInterestUSD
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

		// Build synchronized composite history from recorded derivatives + fallback candles.
		history := s.buildCompositeHistory(ctx, base, nowSec, windowSec, totalOI, fundingWeighted, totalBuy-totalSell, spotCVD, perpCVD, totalLongLiq, totalShortLiq)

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
			TotalOIUSD:            round2(totalOI),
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)
	if _, err := validateUpstreamURL(rawURL); err != nil {
		return 0, nil, err
	}
	resp, err := s.client.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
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
		LastFundingRate string `json:"lastFundingRate"`
	}
	if json.Unmarshal(rawPrem, &prem) != nil {
		return leg
	}
	leg.MarkPrice = parseF64(prem.MarkPrice)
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
	}
	return leg
}

func (s *Service) fetchBybitLinearLeg(ctx context.Context, base string) VenueCompositeLeg {
	sym := base + "USDT"
	leg := VenueCompositeLeg{Venue: VenueBybit, Symbol: sym, Status: "unavailable"}
	code, body, err := s.getRawUpstream(ctx, "https://api.bybit.com/v5/market/tickers?category=linear&symbol="+sym)
	if err != nil || code != http.StatusOK {
		return leg
	}
	var resp struct {
		Result struct {
			List []struct {
				MarkPrice         string `json:"markPrice"`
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
	leg.FundingRate = resp.Result.Funding8h
	leg.OpenInterestUSD = resp.Result.OpenInterest
	leg.Volume24hUSD = resp.Result.Stats.VolumeUSD
	leg.Status = "ok"
	return leg
}

func (s *Service) fetchBinanceSpotLeg(ctx context.Context, base string) VenueCompositeLeg {
	sym := base + "USDT"
	leg := VenueCompositeLeg{Venue: VenueBinance, Symbol: sym, MarketType: "spot", Status: "unavailable"}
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

func (s *Service) buildCompositeHistory(
	ctx context.Context,
	base string,
	nowSec, windowSec int64,
	curOI, curFunding, curCVD, curSpotCVD, curPerpCVD, curLongLiq, curShortLiq float64,
) []CompositePoint {
	derivs, _ := s.store.QueryRecordedDerivatives(ctx, "", base, nowSec-windowSec, nowSec, 600)
	if len(derivs) >= 2 {
		bucketSec := max(int64(60), windowSec/48)
		byBucket := make(map[int64][]DerivativeSnapshot)
		var keys []int64
		for _, d := range derivs {
			bk := (d.Time / bucketSec) * bucketSec
			if _, ok := byBucket[bk]; !ok {
				keys = append(keys, bk)
			}
			byBucket[bk] = append(byBucket[bk], d)
		}
		pts := make([]CompositePoint, 0, len(keys))
		for i := 0; i < len(keys); i++ {
			bk := keys[i]
			var oiSum, fNum float64
			for _, d := range byBucket[bk] {
				oiSum += d.OpenInterestUSD
				fNum += d.FundingRate * d.OpenInterestUSD
			}
			fr := 0.0
			if oiSum > 0 {
				fr = fNum / oiSum
			}
			ratio := float64(i+1) / float64(len(keys))
			pts = append(pts, CompositePoint{
				Time:            bk,
				CVDUSD:          round2(curCVD * ratio),
				SpotCVDUSD:      round2(curSpotCVD * ratio),
				PerpCVDUSD:      round2(curPerpCVD * ratio),
				OpenInterestUSD: round2(oiSum),
				FundingRate:     fr,
			})
		}
		if len(pts) > 0 {
			last := &pts[len(pts)-1]
			last.CVDUSD = round2(curCVD)
			last.SpotCVDUSD = round2(curSpotCVD)
			last.PerpCVDUSD = round2(curPerpCVD)
			last.LongLiqUSD = round2(curLongLiq)
			last.ShortLiqUSD = round2(curShortLiq)
			return pts
		}
	}
	return []CompositePoint{{
		Time:            (nowSec / 60) * 60,
		CVDUSD:          round2(curCVD),
		SpotCVDUSD:      round2(curSpotCVD),
		PerpCVDUSD:      round2(curPerpCVD),
		DeltaUSD:        round2(curCVD),
		OpenInterestUSD: round2(curOI),
		FundingRate:     curFunding,
		LongLiqUSD:      round2(curLongLiq),
		ShortLiqUSD:     round2(curShortLiq),
	}}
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
	for i := 0; i < 32; i++ {
		ts := start + int64(i)*step
		wave := math.Sin(float64(i)*0.42) + 0.35*math.Cos(float64(i)*0.21)
		spotDelta := round2((wave*260_000 + 210_000) * scale)
		perpDelta := round2((wave*390_000 + 270_000) * scale)
		delta := round2(spotDelta + perpDelta)
		cumSpot += spotDelta
		cumPerp += perpDelta
		cumCVD += delta
		history = append(history, CompositePoint{
			Time:            ts,
			CVDUSD:          round2(cumCVD),
			SpotCVDUSD:      round2(cumSpot),
			PerpCVDUSD:      round2(cumPerp),
			DeltaUSD:        delta,
			OpenInterestUSD: round2(totalOI * (0.97 + 0.03*float64(i)/31.0)),
			FundingRate:     fundingWeighted * (0.85 + 0.3*math.Sin(float64(i)*0.3)),
			LongLiqUSD:      round2(math.Max(0, -wave) * 320_000 * scale),
			ShortLiqUSD:     round2(math.Max(0, wave) * 410_000 * scale),
		})
	}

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
		TotalOIUSD:            round2(totalOI),
		LongLiqUSD:            round2(longLiq),
		ShortLiqUSD:           round2(shortLiq),
		TotalLiqUSD:           round2(longLiq + shortLiq),
		History:               history,
		Source:                "fixture",
		Fixture:               true,
	}
}
