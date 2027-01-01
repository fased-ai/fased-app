package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func nicePriceStep(span float64, targetBins int) float64 {
	if !isFiniteFloat(span) || span <= 0 {
		return 1
	}
	if targetBins <= 0 {
		targetBins = 28
	}
	raw := span / float64(targetBins)
	exp := math.Floor(math.Log10(raw))
	base := math.Pow(10, exp)
	frac := raw / base
	switch {
	case frac <= 1.25:
		return base
	case frac <= 2.5:
		return 2 * base
	case frac <= 5.5:
		return 5 * base
	default:
		return 10 * base
	}
}

// GetOrderbookHeatmap builds resting-liquidity heatmap slices from recorded L2 snapshots
// (or gracefully synthesizes a live/fixture depth evolution when no recorded snapshots exist yet).
func (s *Service) GetOrderbookHeatmap(ctx context.Context, venue, symbol string, fromSec, toSec int64, limit int) (OrderbookHeatmap, error) {
	v, err := s.enabledVenue(firstNonEmptyStr(venue, VenueHyperliquid))
	if err != nil {
		return OrderbookHeatmap{}, err
	}
	sym, err := NormalizeSymbol(symbol)
	if err != nil {
		return OrderbookHeatmap{}, err
	}
	if limit <= 0 {
		limit = 96
	} else if limit > 240 {
		limit = 240
	}
	nowSec := s.now().UTC().Unix()
	if fromSec < 0 || toSec < 0 {
		return OrderbookHeatmap{}, errors.New("invalid depth window")
	}
	historical := toSec > 0
	if toSec <= 0 || toSec > nowSec {
		toSec = nowSec
	}
	if fromSec <= 0 {
		fromSec = toSec - 3600*4
	}

	if fromSec > toSec {
		return OrderbookHeatmap{}, errors.New("invalid depth window")
	}
	snaps, err := s.store.QueryRecordedBookSnapshots(ctx, v, sym, fromSec, toSec, limit)
	if err != nil {
		return OrderbookHeatmap{}, err
	}
	if len(snaps) == 0 && historical {
		return OrderbookHeatmap{Venue: v, Symbol: sym, From: fromSec, To: toSec, Slices: []HeatmapSlice{}, Source: "missing-depth", UpdatedAt: nowSec}, nil
	}
	source := "recorder-sqlite"
	if len(snaps) == 0 {
		if s.fixtureMode {
			series, err := s.GetCandles(ctx, v, sym, "15m", TransformOptions{Style: StyleStandard}, min(limit, 64))
			if err != nil {
				return OrderbookHeatmap{}, err
			}
			book, _ := s.GetOrderBook(ctx, v, sym, 24)
			snaps = synthesizeHeatmapSnapshots(v, sym, series.Candles, book)
			source = "fixture"
		} else {
			book, bErr := s.GetOrderBook(ctx, v, sym, 24)
			if bErr == nil && (len(book.Bids) > 0 || len(book.Asks) > 0) {
				if book.Time == 0 {
					book.Time = nowSec * 1000
				}
				snaps = []OrderBookSnapshot{book}
				source = "live-l2-snapshot"
			} else {
				return OrderbookHeatmap{
					Venue:     v,
					Symbol:    sym,
					From:      fromSec,
					To:        toSec,
					Slices:    []HeatmapSlice{},
					Source:    "recorder-idle",
					Fixture:   false,
					UpdatedAt: nowSec,
				}, nil
			}
		}
	}

	minP, maxP := math.Inf(1), math.Inf(-1)
	for _, sn := range snaps {
		if sn.Quality == "legacy-seconds" && len(sn.Bids) == 0 && len(sn.Asks) == 0 {
			return OrderbookHeatmap{}, errors.New("legacy depth observation has no recorded levels")
		}
		for _, b := range sn.Bids {
			if b.Price > 0 {
				minP = math.Min(minP, b.Price)
				maxP = math.Max(maxP, b.Price)
			}
		}
		for _, a := range sn.Asks {
			if a.Price > 0 {
				minP = math.Min(minP, a.Price)
				maxP = math.Max(maxP, a.Price)
			}
		}
	}
	if math.IsInf(minP, 1) || math.IsInf(maxP, -1) || maxP <= minP {
		return OrderbookHeatmap{
			Venue:     v,
			Symbol:    sym,
			From:      fromSec,
			To:        toSec,
			Source:    source,
			Fixture:   s.fixtureMode,
			UpdatedAt: nowSec,
		}, nil
	}

	step := nicePriceStep(maxP-minP, 32)
	slices := make([]HeatmapSlice, 0, len(snaps))
	maxNotional := 0.0
	for _, sn := range snaps {
		binMap := make(map[int64]*HeatmapLevel)
		addSide := func(levels []OrderBookLevel, side string) {
			for _, lv := range levels {
				if lv.Price <= 0 || lv.Size <= 0 {
					continue
				}
				idx := int64(math.Round(lv.Price / step))
				binP := float64(idx) * step
				cell, ok := binMap[idx]
				if !ok {
					cell = &HeatmapLevel{Price: binP, Side: side}
					binMap[idx] = cell
				}
				ntl := lv.Price * lv.Size
				if side == "bid" {
					cell.BidUSD += ntl
				} else {
					cell.AskUSD += ntl
				}
				cell.NotionalUSD += ntl
				if cell.AskUSD > cell.BidUSD {
					cell.Side = "ask"
				} else {
					cell.Side = "bid"
				}
			}
		}
		addSide(sn.Bids, "bid")
		addSide(sn.Asks, "ask")

		lvList := make([]HeatmapLevel, 0, len(binMap))
		for _, c := range binMap {
			c.BidUSD = round2(c.BidUSD)
			c.AskUSD = round2(c.AskUSD)
			c.NotionalUSD = round2(c.NotionalUSD)
			if c.NotionalUSD > maxNotional {
				maxNotional = c.NotionalUSD
			}
			lvList = append(lvList, *c)
		}
		sort.Slice(lvList, func(i, j int) bool { return lvList[i].Price < lvList[j].Price })
		slices = append(slices, HeatmapSlice{
			Time:   sn.Time / 1000,
			TimeMs: sn.Time, AvailableAtMs: sn.AvailableAtMs, Source: sn.Source,
			Quality: sn.Quality, Sequence: sn.Sequence, Fixture: sn.Fixture,
			Mid:    sn.MidPrice,
			Levels: lvList,
		})
	}

	return OrderbookHeatmap{
		Venue:          v,
		Symbol:         sym,
		From:           fromSec,
		To:             toSec,
		StepSize:       step,
		MaxNotionalUSD: round2(maxNotional),
		Slices:         slices,
		Source:         source,
		Fixture:        s.fixtureMode,
		UpdatedAt:      nowSec,
	}, nil
}

func synthesizeHeatmapSnapshots(venue, symbol string, candles []Candle, book OrderBookSnapshot) []OrderBookSnapshot {
	if len(candles) == 0 {
		return nil
	}
	baseDepthUSD := 250_000.0
	if len(book.Bids) > 0 {
		var sum float64
		for _, b := range book.Bids {
			sum += b.Price * b.Size
		}
		if sum > 1000 {
			baseDepthUSD = sum / float64(len(book.Bids))
		}
	}
	out := make([]OrderBookSnapshot, 0, len(candles))
	for i, c := range candles {
		if c.Close <= 0 {
			continue
		}
		span := math.Max(c.High-c.Low, c.Close*0.0025)
		step := span / 5.0
		bids := make([]OrderBookLevel, 0, 8)
		asks := make([]OrderBookLevel, 0, 8)
		for lv := 1; lv <= 8; lv++ {
			offset := step * float64(lv) * 0.8
			wallFactor := 1.0
			if lv == 3 || lv == 6 {
				wallFactor = 2.4 + 0.6*math.Abs(math.Sin(float64(i+lv)*0.55))
			} else {
				wallFactor = 0.6 + 0.5*math.Abs(math.Cos(float64(i*3+lv)*0.37))
			}
			bidP := math.Max(0.0001, c.Close-offset)
			askP := c.Close + offset
			bids = append(bids, OrderBookLevel{Price: bidP, Size: (baseDepthUSD * wallFactor) / bidP})
			asks = append(asks, OrderBookLevel{Price: askP, Size: (baseDepthUSD * wallFactor * 0.95) / askP})
		}
		out = append(out, OrderBookSnapshot{
			Venue:    venue,
			Symbol:   symbol,
			Time:     c.Time * 1000,
			MidPrice: c.Close,
			Spread:   step * 0.4,
			Bids:     bids,
			Asks:     asks,
		})
	}
	return out
}

const tpoAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// ComputeTPOProfile builds a 30-minute Market Profile (TPO) with POC, 70% Value Area (VAH/VAL),
// Initial Balance (IBH/IBL from first 2 periods), and single prints.
func (s *Service) ComputeTPOProfile(ctx context.Context, venue, symbol, interval string, limit int) (TPOSessionProfile, error) {
	v, err := s.enabledVenue(firstNonEmptyStr(venue, VenueHyperliquid))
	if err != nil {
		return TPOSessionProfile{}, err
	}
	sym, err := NormalizeSymbol(symbol)
	if err != nil {
		return TPOSessionProfile{}, err
	}
	iv := strings.TrimSpace(interval)
	if iv == "" {
		iv = "15m"
	}
	if _, err := NormalizeInterval(iv); err != nil {
		iv = "15m"
	}
	if limit <= 0 || limit > 300 {
		limit = 96
	}
	series, err := s.GetCandles(ctx, v, sym, iv, TransformOptions{Style: StyleStandard}, limit)
	if err != nil {
		return TPOSessionProfile{}, err
	}
	nowSec := s.now().UTC().Unix()
	if len(series.Candles) == 0 {
		return TPOSessionProfile{Venue: v, Symbol: sym, Interval: iv, Source: series.Source, Fixture: series.Fixture, UpdatedAt: nowSec}, nil
	}

	// Group candles into 30-minute TPO periods (up to 48 periods = 24h session).
	type tpoPeriod struct {
		letter string
		bucket int64
		high   float64
		low    float64
		volume float64
	}
	periodMap := make(map[int64]*tpoPeriod)
	var periodKeys []int64
	for _, c := range series.Candles {
		if c.High <= 0 || c.Low <= 0 {
			continue
		}
		bk := (c.Time / 1800) * 1800
		p, ok := periodMap[bk]
		if !ok {
			p = &tpoPeriod{bucket: bk, high: c.High, low: c.Low}
			periodMap[bk] = p
			periodKeys = append(periodKeys, bk)
		} else {
			if c.High > p.high {
				p.high = c.High
			}
			if c.Low < p.low {
				p.low = c.Low
			}
		}
		p.volume += c.Volume
	}
	sort.Slice(periodKeys, func(i, j int) bool { return periodKeys[i] < periodKeys[j] })
	if len(periodKeys) > len(tpoAlphabet) {
		periodKeys = periodKeys[len(periodKeys)-len(tpoAlphabet):]
	}

	minP, maxP := math.Inf(1), math.Inf(-1)
	periods := make([]*tpoPeriod, 0, len(periodKeys))
	for i, bk := range periodKeys {
		p := periodMap[bk]
		p.letter = string(tpoAlphabet[i%len(tpoAlphabet)])
		minP = math.Min(minP, p.low)
		maxP = math.Max(maxP, p.high)
		periods = append(periods, p)
	}
	if len(periods) == 0 || maxP <= minP {
		return TPOSessionProfile{Venue: v, Symbol: sym, Interval: iv, Source: series.Source, Fixture: series.Fixture, UpdatedAt: nowSec}, nil
	}

	step := nicePriceStep(maxP-minP, 30)
	loIdx := int64(math.Floor(minP / step))
	hiIdx := int64(math.Ceil(maxP / step))
	if hiIdx-loIdx > 80 {
		step = (maxP - minP) / 40.0
		loIdx = int64(math.Floor(minP / step))
		hiIdx = int64(math.Ceil(maxP / step))
	}

	rows := make([]TPOBracket, 0, hiIdx-loIdx+1)
	totalTPOs := 0
	for idx := loIdx; idx <= hiIdx; idx++ {
		price := float64(idx) * step
		var sb strings.Builder
		var pList []string
		var rowVol float64
		for _, p := range periods {
			if price >= p.low-step*0.49 && price <= p.high+step*0.49 {
				sb.WriteString(p.letter)
				pList = append(pList, p.letter)
				rowVol += p.volume / math.Max(1, (p.high-p.low)/step)
			}
		}
		cnt := len(pList)
		if cnt == 0 {
			continue
		}
		totalTPOs += cnt
		rows = append(rows, TPOBracket{
			Price:   round2(price),
			Letters: sb.String(),
			Count:   cnt,
			Volume:  round2(rowVol),
			Periods: pList,
		})
	}
	if len(rows) == 0 {
		return TPOSessionProfile{Venue: v, Symbol: sym, Interval: iv, Source: series.Source, Fixture: series.Fixture, UpdatedAt: nowSec}, nil
	}

	// Find POC (highest TPO count, tie-break closest to midpoint).
	midPrice := (minP + maxP) / 2
	pocIdx := 0
	for i := range rows {
		if rows[i].Count > rows[pocIdx].Count ||
			(rows[i].Count == rows[pocIdx].Count && math.Abs(rows[i].Price-midPrice) < math.Abs(rows[pocIdx].Price-midPrice)) {
			pocIdx = i
		}
	}
	rows[pocIdx].IsPOC = true
	rows[pocIdx].InValueArea = true

	// Expand 70% Value Area outward from POC (standard CME Market Profile algorithm).
	targetTPOs := int(math.Ceil(float64(totalTPOs) * 0.70))
	vaTPOs := rows[pocIdx].Count
	loVA, hiVA := pocIdx, pocIdx
	for vaTPOs < targetTPOs && (loVA > 0 || hiVA < len(rows)-1) {
		upCnt, dnCnt := -1, -1
		if hiVA < len(rows)-1 {
			upCnt = rows[hiVA+1].Count
		}
		if loVA > 0 {
			dnCnt = rows[loVA-1].Count
		}
		if upCnt >= dnCnt && hiVA < len(rows)-1 {
			hiVA++
			rows[hiVA].InValueArea = true
			vaTPOs += rows[hiVA].Count
		} else if loVA > 0 {
			loVA--
			rows[loVA].InValueArea = true
			vaTPOs += rows[loVA].Count
		} else {
			break
		}
	}

	// Single prints: interior rows (not top/bottom extremes) with count == 1.
	var singlePrints []float64
	for i := 1; i < len(rows)-1; i++ {
		if rows[i].Count == 1 {
			rows[i].IsSinglePrint = true
			singlePrints = append(singlePrints, rows[i].Price)
		}
	}

	// Initial Balance: high/low of first 2 periods (A + B = first 60 minutes).
	ibh, ibl := periods[0].high, periods[0].low
	if len(periods) >= 2 {
		ibh = math.Max(ibh, periods[1].high)
		ibl = math.Min(ibl, periods[1].low)
	}

	return TPOSessionProfile{
		Venue:        v,
		Symbol:       sym,
		Interval:     iv,
		StartTime:    periods[0].bucket,
		EndTime:      periods[len(periods)-1].bucket + 1800,
		StepSize:     step,
		POC:          rows[pocIdx].Price,
		VAH:          rows[hiVA].Price,
		VAL:          rows[loVA].Price,
		IBH:          round2(ibh),
		IBL:          round2(ibl),
		TotalTPOs:    totalTPOs,
		SinglePrints: singlePrints,
		Rows:         rows,
		Source:       series.Source,
		Fixture:      series.Fixture,
		UpdatedAt:    nowSec,
	}, nil
}

// QueryLiquidations serves the interactive feed only for an open window.
// A replay never fills missing recordings from the live cache or provider.
func (s *Service) QueryLiquidations(ctx context.Context, base, venue string, fromMs, toMs int64, limit int) ([]LiquidationEvent, error) {
	if fromMs < 0 || toMs < 0 || (toMs > 0 && fromMs > toMs) {
		return nil, errors.New("invalid history window")
	}
	return s.liquidations(ctx, base, venue, "", fromMs, toMs, limit, toMs > 0)
}

// GetLiquidations includes live data even when the caller bounds its time window.
func (s *Service) GetLiquidations(ctx context.Context, base, venue string, fromMs, toMs int64, limit int) ([]LiquidationEvent, error) {
	return s.liquidations(ctx, base, venue, "", fromMs, toMs, limit, false)
}

func (s *Service) liquidations(ctx context.Context, rawBase, venue, symbol string, fromMs, toMs int64, limit int, recordedOnly bool) ([]LiquidationEvent, error) {
	base := NormalizeBaseAsset(rawBase)
	v := ""
	if strings.TrimSpace(venue) != "" {
		var err error
		v, err = s.enabledVenue(venue)
		if err != nil {
			return nil, err
		}
	}
	venues := s.historyVenues(v)
	if recordedOnly {
		return s.store.queryRecordedLiquidations(ctx, venues, symbol, base, fromMs, toMs, toMs, limit)
	}
	if limit <= 0 {
		limit = 100
	} else if limit > 500 {
		limit = 500
	}
	var recorded []LiquidationEvent
	if s.store != nil {
		recorded, _ = s.store.queryRecordedLiquidations(ctx, venues, symbol, base, fromMs, toMs, 0, limit)
	}
	var live []LiquidationEvent
	if s.cache != nil {
		// Read the bounded ring before filtering and applying the merged limit.
		live = s.cache.GetLiquidations(base, v, fromMs, toMs, 0)
	}
	okxBackfill, gateBackfill, deribitBackfill := s.liquidationBackfills(ctx, venues.includes, base, v, fromMs, toMs, limit)
	if s.fixtureMode && len(recorded)+len(live) == 0 {
		live = buildFixtureLiquidations(base, v, s.now().UTC().Unix(), limit)
	}
	merged := mergeLiquidations(venues, symbol, recorded, okxBackfill, gateBackfill, deribitBackfill, live)
	sort.Slice(merged, func(i, j int) bool { return merged[i].Time < merged[j].Time })
	if len(merged) > limit {
		merged = merged[len(merged)-limit:]
	}
	return merged, nil
}

// Charts and composites must select the same observations before deduplication.
func mergeLiquidations(venues recordedVenues, symbol string, lists ...[]LiquidationEvent) []LiquidationEvent {
	n := 0
	for _, list := range lists {
		n += len(list)
	}
	merged := make([]LiquidationEvent, 0, n)
	seen := make(map[string]bool, n)
	for _, list := range lists {
		for _, ev := range list {
			if !venues.includes(ev.Venue) || (symbol != "" && ev.Symbol != symbol) {
				continue
			}
			key := ev.ID
			if key == "" {
				key = fmt.Sprintf("%s:%s:%d:%s:%.6f:%.6f", ev.Venue, ev.Symbol, ev.Time, ev.Side, ev.Price, ev.Size)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			if ev.NotionalUSD <= 0 {
				ev.NotionalUSD = ev.Price * ev.Size
			}
			merged = append(merged, ev)
		}
	}
	return merged
}

func (s *Service) liquidationBackfills(ctx context.Context, enabled func(string) bool, base, venue string, fromMs, toMs int64, limit int) (okx, gate, deribit []LiquidationEvent) {
	if s.fixtureMode || base == "" {
		return
	}
	var wg sync.WaitGroup
	if (venue == "" || venue == VenueOKX) && enabled(VenueOKX) {
		wg.Go(func() { okx = s.fetchOKXRecentLiquidations(ctx, base, fromMs, toMs, limit) })
	}
	if venue == "" && enabled("gate") {
		wg.Go(func() { gate = s.fetchGateRecentLiquidations(ctx, base, fromMs, toMs, limit) })
	}
	if (venue == "" || venue == VenueDeribit) && enabled(VenueDeribit) {
		wg.Go(func() { deribit = s.fetchDeribitRecentLiquidations(ctx, base, fromMs, toMs, limit) })
	}
	wg.Wait()
	return
}

func defaultOKXSwapCtVal(base string) float64 {
	switch strings.ToUpper(strings.TrimSpace(base)) {
	case "BTC":
		return 0.01
	case "ETH":
		return 0.1
	case "SOL", "AVAX", "LINK", "LTC", "DOT", "UNI", "NEAR", "TON", "SUI", "OP":
		return 1
	case "BNB":
		return 0.01
	case "AAVE", "HYPE", "BCH":
		return 0.1
	case "ARB", "WIF":
		return 10
	case "XRP", "ADA":
		return 100
	case "DOGE":
		return 1000
	default:
		return 1
	}
}

func (s *Service) resolveOKXSwapCtVal(ctx context.Context, base string) float64 {
	instID := base + "-USDT-SWAP"
	if s.okxCtValCache != nil {
		if hit, ok := s.okxCtValCache.get(instID); ok && hit > 0 {
			return hit
		}
	}
	tCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	code, body, err := s.getRawUpstream(tCtx, "https://www.okx.com/api/v5/public/instruments?instType=SWAP&instId="+url.QueryEscape(instID))
	if err == nil && code == http.StatusOK {
		var resp struct {
			Data []struct {
				CtVal string `json:"ctVal"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &resp) == nil && len(resp.Data) > 0 {
			if v := parseF64(resp.Data[0].CtVal); v > 0 {
				if s.okxCtValCache != nil {
					s.okxCtValCache.set(instID, v, 10*time.Minute)
				}
				return v
			}
		}
	}
	fallback := defaultOKXSwapCtVal(base)
	if s.okxCtValCache != nil {
		s.okxCtValCache.set(instID, fallback, 2*time.Minute)
	}
	return fallback
}

// fetchOKXRecentLiquidations backfills recent filled forced liquidations from OKX public REST
// (globally reachable, zero API key) so the Tape and Market panes show real liquidations immediately.
func (s *Service) fetchOKXRecentLiquidations(ctx context.Context, base string, fromMs, toMs int64, limit int) []LiquidationEvent {
	base = NormalizeBaseAsset(base)
	if base == "" || s.fixtureMode || s.client == nil {
		return nil
	}
	var cached []LiquidationEvent
	hasCached := false
	if s.okxLiqCache != nil {
		cached, hasCached = s.okxLiqCache.get(base)
	}
	if !hasCached {
		raw, err := s.flight.Do(ctx, "okx-liqs:"+base, func(ctx context.Context) (any, error) {
			tCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			ctValCh := make(chan float64, 1)
			go func() {
				ctValCh <- s.resolveOKXSwapCtVal(tCtx, base)
			}()
			uly := base + "-USDT"
			reqURL := "https://www.okx.com/api/v5/public/liquidation-orders?instType=SWAP&uly=" + url.QueryEscape(uly) + "&state=filled&limit=40"
			code, body, err := s.getRawUpstream(tCtx, reqURL)
			if err != nil || code != http.StatusOK {
				return []LiquidationEvent{}, nil
			}
			var resp struct {
				Data []struct {
					InstID  string `json:"instId"`
					Details []struct {
						Side    string `json:"side"`
						PosSide string `json:"posSide"`
						BkPx    string `json:"bkPx"`
						Sz      string `json:"sz"`
						Ts      string `json:"ts"`
					} `json:"details"`
				} `json:"data"`
			}
			if json.Unmarshal(body, &resp) != nil {
				return []LiquidationEvent{}, nil
			}
			ctVal := <-ctValCh
			out := make([]LiquidationEvent, 0, 40)
			for _, grp := range resp.Data {
				inst := strings.TrimSpace(grp.InstID)
				if inst == "" {
					inst = base + "-USDT-SWAP"
				}
				for _, det := range grp.Details {
					px := parseF64(det.BkPx)
					contracts := parseF64(det.Sz)
					if px <= 0 || contracts <= 0 {
						continue
					}
					ts, _ := strconv.ParseInt(strings.TrimSpace(det.Ts), 10, 64)
					if ts <= 0 {
						continue
					}
					baseSz := contracts * ctVal
					notional := round2(baseSz * px)
					if notional <= 0 {
						continue
					}
					liqSide := "long"
					if strings.EqualFold(det.PosSide, "short") || (det.PosSide == "" && strings.EqualFold(det.Side, "buy")) {
						liqSide = "short"
					}
					out = append(out, LiquidationEvent{
						ID:          fmt.Sprintf("okx-rest:%s:%d:%s:%.4f:%.4f", inst, ts, liqSide, px, baseSz),
						Venue:       VenueOKX,
						Symbol:      inst,
						Base:        base,
						Time:        ts,
						Side:        liqSide,
						Price:       px,
						Size:        baseSz,
						NotionalUSD: notional,
					})
				}
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
			if s.okxLiqCache != nil {
				s.okxLiqCache.set(base, out, 15*time.Second)
			}
			return out, nil
		})
		if err != nil {
			return nil
		}
		cached, _ = raw.([]LiquidationEvent)
	}
	if len(cached) == 0 {
		return nil
	}
	filtered := make([]LiquidationEvent, 0, len(cached))
	for _, ev := range cached {
		if fromMs > 0 && ev.Time < fromMs {
			continue
		}
		if toMs > 0 && ev.Time > toMs {
			continue
		}
		filtered = append(filtered, ev)
	}
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}
	return filtered
}

func defaultGateQuantoMultiplier(base string) float64 {
	switch strings.ToUpper(strings.TrimSpace(base)) {
	case "BTC":
		return 0.0001
	case "ETH":
		return 0.01
	case "SOL":
		return 1
	case "BNB", "BCH", "AAVE":
		return 0.01
	case "DOGE", "XRP", "ADA":
		return 10
	default:
		return 1
	}
}

func (s *Service) resolveGateQuantoMultiplier(ctx context.Context, contract string, base string) float64 {
	if s.gateMultCache != nil {
		if hit, ok := s.gateMultCache.get(contract); ok && hit > 0 {
			return hit
		}
	}
	tCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	code, body, err := s.getRawUpstream(tCtx, "https://api.gateio.ws/api/v4/futures/usdt/contracts/"+url.PathEscape(contract))
	if err == nil && code == http.StatusOK {
		var meta struct {
			QuantoMultiplier string `json:"quanto_multiplier"`
		}
		if json.Unmarshal(body, &meta) == nil {
			if m := parseF64(meta.QuantoMultiplier); m > 0 {
				if s.gateMultCache != nil {
					s.gateMultCache.set(contract, m, 10*time.Minute)
				}
				return m
			}
		}
	}
	fb := defaultGateQuantoMultiplier(base)
	if s.gateMultCache != nil {
		s.gateMultCache.set(contract, fb, 2*time.Minute)
	}
	return fb
}

// fetchGateRecentLiquidations backfills recent filled forced liquidations from Gate.io public futures REST
// (globally reachable, zero API key) so Tape and Liquidations display true multi-exchange cascades.
func (s *Service) fetchGateRecentLiquidations(ctx context.Context, base string, fromMs, toMs int64, limit int) []LiquidationEvent {
	base = NormalizeBaseAsset(base)
	if base == "" || s.fixtureMode || s.client == nil {
		return nil
	}
	var cached []LiquidationEvent
	hasCached := false
	if s.gateLiqCache != nil {
		cached, hasCached = s.gateLiqCache.get(base)
	}
	if !hasCached {
		raw, err := s.flight.Do(ctx, "gate-liqs:"+base, func(ctx context.Context) (any, error) {
			tCtx, cancel := context.WithTimeout(ctx, 4500*time.Millisecond)
			defer cancel()
			contract := base + "_USDT"
			multCh := make(chan float64, 1)
			go func() {
				multCh <- s.resolveGateQuantoMultiplier(tCtx, contract, base)
			}()
			reqURL := "https://api.gateio.ws/api/v4/futures/usdt/liq_orders?contract=" + url.QueryEscape(contract) + "&limit=40"
			code, body, err := s.getRawUpstream(tCtx, reqURL)
			if err != nil || code != http.StatusOK {
				return []LiquidationEvent{}, nil
			}
			var rows []struct {
				Contract  string `json:"contract"`
				Size      any    `json:"size"`
				OrderSize any    `json:"order_size"`
				FillPrice string `json:"fill_price"`
				Time      int64  `json:"time"`
			}
			if json.Unmarshal(body, &rows) != nil {
				return []LiquidationEvent{}, nil
			}
			mult := <-multCh
			out := make([]LiquidationEvent, 0, len(rows))
			for _, r := range rows {
				px := parseF64(r.FillPrice)
				ordSz, okOrd := parseFloatStrict(r.OrderSize)
				absSz, okAbs := parseFloatStrict(r.Size)
				if !okAbs || absSz <= 0 {
					absSz = math.Abs(ordSz)
				}
				if px <= 0 || absSz <= 0 || r.Time <= 0 {
					continue
				}
				tsMs := r.Time
				if tsMs < 1_000_000_000_000 {
					tsMs *= 1000
				}
				// Negative order_size on Gate.io = forced sell (long liquidated); positive = forced buy (short liquidated).
				liqSide := "long"
				if okOrd && ordSz > 0 {
					liqSide = "short"
				}
				baseSz := absSz * mult
				notional := round2(baseSz * px)
				if notional <= 0 {
					continue
				}
				sym := strings.TrimSpace(r.Contract)
				if sym == "" {
					sym = contract
				}
				out = append(out, LiquidationEvent{
					ID:          fmt.Sprintf("gate-rest:%s:%d:%s:%.4f:%.4f", sym, tsMs, liqSide, px, baseSz),
					Venue:       "gate",
					Symbol:      sym,
					Base:        base,
					Time:        tsMs,
					Side:        liqSide,
					Price:       px,
					Size:        baseSz,
					NotionalUSD: notional,
				})
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
			if s.gateLiqCache != nil {
				s.gateLiqCache.set(base, out, 15*time.Second)
			}
			return out, nil
		})
		if err == nil {
			cached, _ = raw.([]LiquidationEvent)
		}
	}
	if len(cached) == 0 {
		return nil
	}
	filtered := make([]LiquidationEvent, 0, len(cached))
	for _, ev := range cached {
		if fromMs > 0 && ev.Time < fromMs {
			continue
		}
		if toMs > 0 && ev.Time > toMs {
			continue
		}
		filtered = append(filtered, ev)
	}
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}
	return filtered
}

// fetchDeribitRecentLiquidations extracts recent forced-liquidation prints from Deribit public trades
// (globally reachable, zero API key; BTC/ETH/SOL).
func (s *Service) fetchDeribitRecentLiquidations(ctx context.Context, base string, fromMs, toMs int64, limit int) []LiquidationEvent {
	base = NormalizeBaseAsset(base)
	if (base != "BTC" && base != "ETH" && base != "SOL") || s.fixtureMode || s.client == nil {
		return nil
	}
	var cached []LiquidationEvent
	hasCached := false
	if s.deribitLiqCache != nil {
		cached, hasCached = s.deribitLiqCache.get(base)
	}
	if !hasCached {
		raw, err := s.flight.Do(ctx, "deribit-liqs:"+base, func(ctx context.Context) (any, error) {
			tCtx, cancel := context.WithTimeout(ctx, 4000*time.Millisecond)
			defer cancel()
			reqURL := "https://www.deribit.com/api/v2/public/get_last_trades_by_currency?currency=" + url.QueryEscape(base) + "&kind=future&count=100"
			code, body, err := s.getRawUpstream(tCtx, reqURL)
			if err != nil || code != http.StatusOK {
				return []LiquidationEvent{}, nil
			}
			var resp struct {
				Result struct {
					Trades []struct {
						TradeID        string  `json:"trade_id"`
						InstrumentName string  `json:"instrument_name"`
						Price          float64 `json:"price"`
						Amount         float64 `json:"amount"`
						Direction      string  `json:"direction"`
						Liquidation    string  `json:"liquidation"`
						Timestamp      int64   `json:"timestamp"`
					} `json:"trades"`
				} `json:"result"`
			}
			if json.Unmarshal(body, &resp) != nil {
				return []LiquidationEvent{}, nil
			}
			out := make([]LiquidationEvent, 0, 16)
			for _, tr := range resp.Result.Trades {
				if strings.TrimSpace(tr.Liquidation) == "" || tr.Price <= 0 || tr.Amount <= 0 || tr.Timestamp <= 0 {
					continue
				}
				liqSide := "long"
				if strings.EqualFold(tr.Direction, "buy") {
					liqSide = "short"
				}
				out = append(out, LiquidationEvent{
					ID:          "deribit-rest:" + tr.TradeID,
					Venue:       VenueDeribit,
					Symbol:      tr.InstrumentName,
					Base:        base,
					Time:        tr.Timestamp,
					Side:        liqSide,
					Price:       tr.Price,
					Size:        tr.Amount / tr.Price,
					NotionalUSD: round2(tr.Amount),
				})
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
			if s.deribitLiqCache != nil {
				s.deribitLiqCache.set(base, out, 15*time.Second)
			}
			return out, nil
		})
		if err == nil {
			cached, _ = raw.([]LiquidationEvent)
		}
	}
	if len(cached) == 0 {
		return nil
	}
	filtered := make([]LiquidationEvent, 0, len(cached))
	for _, ev := range cached {
		if fromMs > 0 && ev.Time < fromMs {
			continue
		}
		if toMs > 0 && ev.Time > toMs {
			continue
		}
		filtered = append(filtered, ev)
	}
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}
	return filtered
}

func buildFixtureLiquidations(base, venueFilter string, nowSec int64, limit int) []LiquidationEvent {
	refPrice := 95000.0
	switch base {
	case "ETH":
		refPrice = 3450.0
	case "SOL":
		refPrice = 185.0
	}
	venues := []string{VenueBinance, VenueBybit, VenueOKX, VenueHyperliquid}
	n := min(limit, 18)
	out := make([]LiquidationEvent, 0, n)
	for i := 0; i < n; i++ {
		vn := venues[i%len(venues)]
		if venueFilter != "" && vn != venueFilter {
			continue
		}
		tsSec := nowSec - int64((n-i)*300)
		side := "long"
		offset := -0.004 * float64((i%4)+1)
		if i%2 == 0 {
			side = "short"
			offset = 0.004 * float64((i%3)+1)
		}
		price := round2(refPrice * (1 + offset))
		notional := round2(float64(85_000 + (i%5)*145_000))
		size := math.Round((notional/price)*10000) / 10000
		out = append(out, LiquidationEvent{
			ID:          fmt.Sprintf("fix-liq-%s-%d", base, i),
			Venue:       vn,
			Symbol:      venueQuerySymbol(vn, base),
			Base:        base,
			Time:        tsSec * 1000,
			Side:        side,
			Price:       price,
			Size:        size,
			NotionalUSD: notional,
		})
	}
	return out
}

// QueryMarketPoints serves the unified GET /api/v1/market/points API across all 7 datasets.
func (s *Service) QueryMarketPoints(ctx context.Context, q MarketPointsQuery) (MarketPointsResponse, error) {
	ds := strings.ToLower(strings.TrimSpace(q.Dataset))
	if ds == "" {
		ds = "candles"
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 2000 {
		limit = 2000
	}
	venue := strings.TrimSpace(q.Venue)
	symbol := strings.TrimSpace(q.Symbol)
	base := NormalizeBaseAsset(firstNonEmptyStr(q.Base, symbol, "BTC"))
	interval := firstNonEmptyStr(q.Interval, "15m")
	nowSec := s.now().UTC().Unix()

	historical := q.To > 0
	if q.From < 0 || q.To < 0 || q.From > nowSec || (historical && q.From > q.To) {
		return MarketPointsResponse{}, errors.New("invalid history window")
	}
	if q.To > nowSec {
		q.To = nowSec
	}
	if ds == "candles" || ds == "orderbook" {
		venue = firstNonEmptyStr(venue, VenueHyperliquid)
	}
	if venue != "" {
		var err error
		venue, err = s.enabledVenue(venue)
		if err != nil {
			return MarketPointsResponse{}, err
		}
	}
	if symbol != "" {
		if _, err := NormalizeSymbol(symbol); err != nil {
			return MarketPointsResponse{}, err
		}
	}
	res := MarketPointsResponse{
		Points:    []MarketPoint{},
		Dataset:   ds,
		Venue:     venue,
		Symbol:    symbol,
		Base:      base,
		Interval:  interval,
		UpdatedAt: nowSec,
		Fixture:   s.fixtureMode,
	}

	var days recorderDays
	if historical && ds != "candles" && ds != "composite" && q.From/86400 != q.To/86400 {
		var err error
		days, err = s.store.recorderReadDays(ctx)
		if err != nil {
			return res, err
		}
		ctx = context.WithValue(ctx, recorderDaysKey{s.store}, days)
	}

	// The composite contains production feeds only. Testnets can still
	// return their own recorded observations, never a production fallback.
	allowComposite := !historical && venue != VenueHyperliquidTestnet && venue != VenueLighterTestnet
	switch ds {
	case "candles":
		v := venue
		sym := firstNonEmptyStr(symbol, base)
		var series CandleSeries
		var err error
		if historical {
			res.Interval, err = NormalizeInterval(interval)
			if err != nil {
				return res, err
			}
			interval = res.Interval
			step := validIntervals[interval]
			series = CandleSeries{Venue: v, Symbol: sym, Source: "sqlite", Fixture: s.fixtureMode}
			if q.To > step {
				series.Candles, err = s.store.queryCandles(ctx, v, sym, interval, q.From, q.To-step, q.To, limit)
			}
			res.Quality = "closed-bars"
			for j, c := range series.Candles {
				if (j > 0 && c.Time-series.Candles[j-1].Time != step) || (j == 0 && q.From > 0 && c.Time-q.From >= step) || (j == len(series.Candles)-1 && q.To-c.Time >= 2*step) {
					res.Quality = "partial"
				}
			}
		} else {
			series, err = s.GetCandles(ctx, v, sym, interval, TransformOptions{Style: StyleStandard}, limit)
		}
		if err != nil {
			return res, err
		}
		res.Venue = series.Venue
		res.Symbol = series.Symbol
		res.Source = series.Source
		res.Fixture = series.Fixture
		for _, c := range series.Candles {
			if q.From > 0 && c.Time < q.From {
				continue
			}
			if q.To > 0 && c.Time > q.To {
				continue
			}
			res.Points = append(res.Points, MarketPoint{
				Time:      c.Time,
				Dataset:   "candles",
				Venue:     series.Venue,
				Symbol:    series.Symbol,
				Price:     c.Close,
				Value:     c.Volume,
				Secondary: c.BuyVolume - c.SellVolume,
				Meta: map[string]any{
					"availableAt": c.AvailableAt, "open": c.Open, "high": c.High, "low": c.Low, "close": c.Close,
					"volume": c.Volume, "buyVolume": c.BuyVolume, "sellVolume": c.SellVolume,
				},
			})
		}

	case "trades":
		fromMs, toMs := q.From*1000, q.To*1000
		rec, err := s.store.queryRecordedTrades(ctx, s.historyVenues(venue), symbol, base, fromMs, toMs, toMs, limit)
		if err != nil {
			return res, err
		}
		if len(rec) > 0 {
			res.Source = "recorder-sqlite"
			for _, tr := range rec {
				res.Points = append(res.Points, MarketPoint{
					Time:      tr.TimeMs / 1000,
					Dataset:   "trades",
					Venue:     tr.Venue,
					Symbol:    tr.Symbol,
					Price:     tr.Price,
					Value:     tr.NotionalUSD,
					Secondary: tr.Size,
					Side:      tr.Side,
					Meta:      map[string]any{"timeMs": tr.TimeMs, "availableAtMs": tr.AvailableAtMs, "tradeId": tr.TradeID},
				})
			}
		} else if !historical {
			v := firstNonEmptyStr(venue, VenueHyperliquid)
			sym := firstNonEmptyStr(symbol, base)
			live, err := s.GetTrades(ctx, v, sym, min(limit, 200))
			if err != nil {
				return res, err
			}
			res.Venue = v
			res.Symbol = sym
			res.Source = "live-trades"
			for _, tr := range live {
				res.Points = append(res.Points, MarketPoint{
					Time:      tr.Time / 1000,
					Dataset:   "trades",
					Venue:     v,
					Symbol:    sym,
					Price:     tr.Price,
					Value:     round2(tr.Price * tr.Size),
					Secondary: tr.Size,
					Side:      tr.Side,
					Meta:      map[string]any{"timeMs": tr.Time, "tradeId": tr.ID},
				})
			}
		}

	case "orderbook":
		v := venue
		sym := firstNonEmptyStr(symbol, base)
		hm, err := s.GetOrderbookHeatmap(ctx, v, sym, q.From, q.To, min(limit, 180))
		if err != nil {
			return res, err
		}
		res.Venue = hm.Venue
		res.Symbol = hm.Symbol
		res.Source = hm.Source
		res.Fixture = hm.Fixture
		for _, sl := range hm.Slices {
			var bidSum, askSum float64
			for _, lv := range sl.Levels {
				bidSum += lv.BidUSD
				askSum += lv.AskUSD
			}
			res.Points = append(res.Points, MarketPoint{
				Time:      sl.Time,
				Dataset:   "orderbook",
				Venue:     hm.Venue,
				Symbol:    hm.Symbol,
				Price:     sl.Mid,
				Value:     round2(bidSum),
				Secondary: round2(askSum),
				Meta: map[string]any{
					"levels": len(sl.Levels), "stepSize": hm.StepSize, "timeMs": sl.TimeMs,
					"availableAtMs": sl.AvailableAtMs, "source": sl.Source, "quality": sl.Quality,
					"sequence": sl.Sequence, "fixture": sl.Fixture,
				},
			})
		}

	case "funding", "oi":
		derivs, err := s.store.queryRecordedDerivatives(ctx, s.historyVenues(venue), symbol, base, q.From, q.To, q.To*1000, limit)
		if err != nil {
			return res, err
		}
		if len(derivs) > 0 {
			res.Source = "recorder-sqlite"
			for _, d := range derivs {
				val := d.FundingRate
				sec := d.OpenInterestUSD
				if ds == "oi" {
					val = d.OpenInterestUSD
					sec = d.FundingRate
				}
				res.Points = append(res.Points, MarketPoint{
					Time:      d.Time,
					Dataset:   ds,
					Venue:     d.Venue,
					Symbol:    d.Symbol,
					Price:     d.MarkPrice,
					Value:     val,
					Meta:      map[string]any{"availableAtMs": d.AvailableAtMs},
					Secondary: sec,
				})
			}
		} else if allowComposite {
			comp, err := s.GetCrossExchangeComposite(ctx, base, 3600)
			if err != nil {
				return res, err
			}
			res.Source = comp.Source
			res.Fixture = comp.Fixture
			for _, leg := range comp.Venues {
				if leg.Status != "ok" || leg.MarketType == "spot" || (venue != "" && leg.Venue != venue) || (symbol != "" && leg.Symbol != symbol) {
					continue
				}
				val := leg.FundingRate
				sec := leg.OpenInterestUSD
				if ds == "oi" {
					val = leg.OpenInterestUSD
					sec = leg.FundingRate
				}
				res.Points = append(res.Points, MarketPoint{
					Time:      leg.UpdatedAt,
					Dataset:   ds,
					Venue:     leg.Venue,
					Symbol:    leg.Symbol,
					Price:     leg.MarkPrice,
					Value:     val,
					Secondary: sec,
				})
			}
		}

	case "liquidations":
		liqs, err := s.liquidations(ctx, base, venue, symbol, q.From*1000, q.To*1000, limit, historical)
		res.Source = "recorder+aggregator"
		if historical {
			res.Source = "recorder-sqlite"
		}
		if err != nil {
			return res, err
		}
		for _, l := range liqs {
			res.Points = append(res.Points, MarketPoint{
				Time:      l.Time / 1000,
				Dataset:   "liquidations",
				Venue:     l.Venue,
				Symbol:    l.Symbol,
				Price:     l.Price,
				Value:     l.NotionalUSD,
				Secondary: l.Size,
				Side:      l.Side,
				Meta:      map[string]any{"id": l.ID, "timeMs": l.Time, "availableAtMs": l.AvailableAtMs},
			})
		}

	case "composite":
		if !allowComposite {
			break
		}
		comp, err := s.GetCrossExchangeComposite(ctx, base, 3600)
		if err != nil {
			return res, err
		}
		res.Source = comp.Source
		res.Fixture = comp.Fixture
		for _, pt := range comp.History {
			res.Points = append(res.Points, MarketPoint{
				Time:      pt.Time,
				Dataset:   "composite",
				Venue:     "composite",
				Symbol:    comp.Base,
				Value:     pt.CVDUSD,
				Secondary: pt.OpenInterestUSD,
				Meta: map[string]any{
					"deltaUsd":    pt.DeltaUSD,
					"fundingRate": pt.FundingRate,
					"longLiqUsd":  pt.LongLiqUSD,
					"shortLiqUsd": pt.ShortLiqUSD,
				},
			})
		}

	default:
		return res, fmt.Errorf("unsupported dataset %q (use candles, trades, orderbook, funding, oi, liquidations or composite)", ds)
	}

	if historical {
		// Depth can filter snapshots after applying its own sample limit.
		mayHaveSkipped := ds == "orderbook" || len(res.Points) >= limit || (ds == "liquidations" && len(res.Points) >= 1000)
		points := res.Points[:0]
		for _, pt := range res.Points {
			if pt.Time >= q.From && pt.Time <= q.To && (symbol == "" || pt.Symbol == symbol) && (venue == "" || pt.Venue == venue) {
				points = append(points, pt)
			}
		}
		res.Points = points
		switch {
		case len(points) == 0:
			res.Quality = "missing"
			if res.Source != "missing-depth" {
				res.Source = "missing-coverage"
			}
		case ds != "candles":
			stream := map[string]string{"trades": "trade", "orderbook": "depth", "funding": "derivatives", "oi": "derivatives", "liquidations": "liquidation"}[ds]
			gaps, err := s.recordingGaps(ctx, -1)
			if err != nil {
				return MarketPointsResponse{}, err
			}
			res.Quality = "recorded"
			if ds == "orderbook" {
				res.Quality = "sampled"
			}
			from := q.From
			if from == 0 {
				from = points[0].Time
			}
			if days.missing(from, q.To) || gaps.overlaps(venue, symbol, stream, q.From, q.To) {
				res.Quality = "partial"
			} else if mayHaveSkipped && from/86400 < points[0].Time/86400 {
				// LIMIT may have skipped older files. Bound additional probes
				// to one handle pool and withhold complete coverage beyond it.
				n := points[0].Time/86400 - from/86400
				if n > defaultMaxOpenPartitions {
					res.Quality = "partial"
				} else {
					for i := int64(0); i < n; i++ {
						h, err := s.store.borrowReplayDay(ctx, recorderDayKeyForUnixSec(from+i*86400))
						if err != nil {
							return MarketPointsResponse{}, err
						}
						s.store.releasePartitionDB(h)
					}
				}
			}
		}
	}
	res.Count = len(res.Points)
	return res, nil
}

// OverlayRead uses the recorder's own time units. Liquidation timestamps
// are milliseconds, while heatmap and market point windows are seconds.
func (s *Service) OverlayRead(ctx context.Context, kind string, q url.Values) (any, error) {
	if err := validateRead(q); err != nil {
		return nil, err
	}
	venue := EffectiveVenue(q.Get("venue"), q.Get("network"))
	if kind == "composite" || kind == "tpo" {
		if q.Has("to") {
			return nil, errors.New("live overlay does not support a replay cutoff")
		}
		if kind == "composite" {
			window, err := queryCount(q, "windowSec", 3600, 86400*7)
			if err != nil {
				return nil, err
			}
			return s.ReadComposite(ctx, CompositeQuery{Base: q.Get("base"), WindowSec: int64(window)})
		}
		limit, err := queryCount(q, "limit", 48, 200)
		if err != nil {
			return nil, err
		}
		return s.ComputeTPOProfile(ctx, venue, q.Get("symbol"), q.Get("interval"), limit)
	}
	from, to, err := ParseHistoryWindow(q)
	if err != nil {
		return nil, err
	}
	switch kind {
	case "points":
		limit, err := queryCount(q, "limit", 200, 2000)
		if err != nil {
			return nil, err
		}
		return s.QueryMarketPoints(ctx, MarketPointsQuery{Dataset: q.Get("dataset"), Venue: venue, Symbol: q.Get("symbol"), Base: q.Get("base"), Interval: strings.TrimSpace(q.Get("interval")), From: from, To: to, Limit: limit})
	case "heatmap":
		limit, err := queryCount(q, "limit", 48, 240)
		if err != nil {
			return nil, err
		}
		return s.GetOrderbookHeatmap(ctx, venue, q.Get("symbol"), from, to, limit)
	case "liquidations":
		limit, err := queryCount(q, "limit", 100, 500)
		if err != nil {
			return nil, err
		}
		base := NormalizeBaseAsset(q.Get("base"))
		liqs, err := s.QueryLiquidations(ctx, base, venue, from, to, limit)
		if liqs == nil {
			liqs = []LiquidationEvent{}
		}
		return map[string]any{"base": base, "venue": venue, "liquidations": liqs, "count": len(liqs)}, err
	default:
		return nil, errors.New("unsupported market overlay")
	}
}

type CompositeQuery struct {
	Base      string `json:"base"`
	WindowSec int64  `json:"windowSec"`
}

func (s *Service) ReadComposite(ctx context.Context, args CompositeQuery) (CompositeSnapshot, error) {
	return s.GetCrossExchangeComposite(ctx, args.Base, args.WindowSec)
}

type HeatmapQuery struct {
	BookQuery
	From, To int64
}

func (s *Service) ReadHeatmap(ctx context.Context, args HeatmapQuery) (OrderbookHeatmap, error) {
	args.Symbol = firstNonEmptyStr(args.Symbol, "BTC")
	return s.GetOrderbookHeatmap(ctx, args.Venue, args.Symbol, args.From, args.To, args.Limit)
}

type TPOQuery struct {
	BookQuery
	Interval string
}

func (s *Service) ReadTPO(ctx context.Context, args TPOQuery) (TPOSessionProfile, error) {
	args.Symbol = firstNonEmptyStr(args.Symbol, "BTC")
	return s.ComputeTPOProfile(ctx, args.Venue, args.Symbol, args.Interval, args.Limit)
}
