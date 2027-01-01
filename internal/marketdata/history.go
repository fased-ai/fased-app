package marketdata

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// HistoryReader resolves the current service on each read, so consumers
// never retain a closed workspace or initialize feeds during setup.
type HistoryReader func() (*Service, error)

func (open HistoryReader) Standard(ctx context.Context, venue, symbol, interval string, limit int) ([]Candle, error) {
	return open.Read(ctx, CandleQuery{Venue: TradeMarketVenue(ctx, venue), Symbol: symbol, Interval: interval, Limit: limit, Options: TransformOptions{Style: StyleStandard}})
}

// Trading excludes display-only history even if its last bar still appears current.
func (open HistoryReader) Trading(ctx context.Context, venue, symbol, interval string, limit int) ([]Candle, error) {
	return open.Read(ctx, CandleQuery{Venue: TradeMarketVenue(ctx, venue), Symbol: symbol, Interval: interval, Limit: limit, trading: true})
}

func (open HistoryReader) Read(ctx context.Context, q CandleQuery) ([]Candle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s, err := open()
	if err != nil {
		return nil, err
	}
	asOf := s.now().Unix()
	series, err := s.GetCandlesWithOptions(ctx, q)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if q.trading && (series.Warning != "" || series.RateLimited || series.Source == "sqlite" || series.Source == "sqlite-cache" || series.Source == "cache" || series.Source == "custom") {
		return nil, errors.New("market data unavailable for trading")
	}
	if q.trading {
		return ForwardCandles(series.Candles, series.Interval, asOf, s.now().Unix(), q.Limit)
	}
	return series.Candles, nil
}

// ParseHistoryWindow preserves the caller's units. An omitted upper bound
// allows a live read. An explicit cutoff must never silently become a live read.
func ParseHistoryWindow(params url.Values) (from, to int64, err error) {
	for _, field := range []struct {
		name string
		dst  *int64
	}{{"from", &from}, {"to", &to}} {
		if !params.Has(field.name) {
			continue
		}
		n, e := strconv.ParseInt(strings.TrimSpace(params.Get(field.name)), 10, 64)
		if e != nil || len(params[field.name]) != 1 || n < 0 || field.name == "to" && n == 0 {
			return 0, 0, fmt.Errorf("invalid %s timestamp", field.name)
		}
		*field.dst = n
	}
	if to > 0 && from > to {
		return 0, 0, errors.New("invalid history window")
	}
	return from, to, nil
}

func queryCount(params url.Values, key string, def, maxCount int) (int, error) {
	raw := strings.TrimSpace(params.Get(key))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > maxCount {
		return 0, fmt.Errorf("%s must be an integer between 1 and %d", key, maxCount)
	}
	return n, nil
}

// QueryFootprint uses recorded observations exclusively when a cutoff is supplied.
func (s *Service) QueryFootprint(ctx context.Context, venue string, q url.Values) (FootprintSeries, error) {
	from, to, err := ParseHistoryWindow(q)
	if err != nil {
		return FootprintSeries{}, err
	}
	limit, err := queryCount(q, "limit", 48, 200)
	if err != nil {
		return FootprintSeries{}, err
	}
	mult, err := queryCount(q, "tickMult", 1, 10)
	if err != nil {
		return FootprintSeries{}, err
	}
	var step float64
	if raw := strings.TrimSpace(q.Get("stepSize")); raw != "" {
		step, err = strconv.ParseFloat(raw, 64)
		if err != nil || !isFiniteNonNeg(step) {
			return FootprintSeries{}, errors.New("stepSize must be finite and non-negative")
		}
	}
	if to > 0 {
		return s.recordedFootprint(ctx, venue, q.Get("symbol"), q.Get("interval"), step, mult, limit, from, to)
	}
	return s.GetFootprintWithTickMult(ctx, venue, q.Get("symbol"), q.Get("interval"), step, mult, limit)
}

// ParseHistoryQuery decodes chart pagination and transform options. All callers
// including replay and tools go through GetCandlesWithOptions for validation.
func ParseHistoryQuery(venue string, params url.Values) (CandleQuery, error) {
	q := CandleQuery{Venue: venue, Symbol: params.Get("symbol"), Interval: params.Get("interval"), Pool: params.Get("pool"), Mode: params.Get("mode"), Provider: params.Get("provider"), Limit: 200, Options: TransformOptions{Style: params.Get("style"), LineBreakCount: 3, TickCount: 50}}
	for _, field := range []struct {
		name string
		dst  *int
		max  int
	}{{"limit", &q.Limit, 2000}, {"lineBreakCount", &q.Options.LineBreakCount, 20}, {"tickCount", &q.Options.TickCount, 5000}} {
		n, err := queryCount(params, field.name, *field.dst, field.max)
		if err != nil {
			return CandleQuery{}, err
		}
		*field.dst = n
	}
	for _, field := range []struct {
		name string
		dst  *float64
	}{{"brickSize", &q.Options.BrickSize}, {"rangeSize", &q.Options.RangeSize}, {"reversal", &q.Options.Reversal}, {"boxSize", &q.Options.BoxSize}, {"volumeThreshold", &q.Options.VolumeThreshold}} {
		if raw := strings.TrimSpace(params.Get(field.name)); raw != "" {
			n, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				return CandleQuery{}, fmt.Errorf("invalid %s", field.name)
			}
			*field.dst = n
		}
	}
	var err error
	q.FromSec, q.ToSec, err = ParseHistoryWindow(params)
	if err != nil {
		return CandleQuery{}, err
	}
	return q, nil
}

// GetCandles returns normalized OHLCV or transformed candles, backed by monthly SQLite
// partitions and offline synthetic FixtureMode when configured.
func (s *Service) GetCandles(ctx context.Context, venue, symbol, interval string, opts TransformOptions, limit int) (CandleSeries, error) {
	return s.GetCandlesWithOptions(ctx, CandleQuery{
		Venue:    venue,
		Symbol:   symbol,
		Interval: interval,
		Options:  opts,
		Limit:    limit,
	})
}

func cloneCandles(in []Candle) []Candle {
	out := make([]Candle, len(in))
	copy(out, in)
	return out
}

// Cache the provider response and provenance, never a transformed view,
// stale database fallback or websocket-stitched series.
type chartPage struct {
	bars     []Candle
	provider string
	usedPool SolanaPoolInfo
	limit    int
}

func (s *Service) chartPage(ctx context.Context, q CandleQuery, v, sym, iv string, end int64, limit int, ttl time.Duration, fetch func(context.Context) (chartPage, error)) (chartPage, error) {
	key := fmt.Sprintf("candles:%s:%q:%s:%d:%d:%d:%q:%q", v, sym, iv, q.FromSec, q.ToSec, end, q.Provider, q.Pool)
	batch := limit
	if q.trading {
		key += fmt.Sprintf(":decision:%d:%d", s.now().Unix(), limit)
		batch = 0
	}
	lookup := func() (chartPage, bool) {
		page, ok := s.candleCache.get(key)
		return page, ok && page.limit >= limit
	}
	hit, ok := lookup()
	if !q.trading {
		s.client.telemetry.chart(v, ok)
	}
	if ok {
		return hit, nil
	}
	out, err := s.flight.do(ctx, key, batch, func(shared context.Context) (any, error) {
		if hit, ok := lookup(); ok {
			return hit, nil
		}
		page, e := fetch(shared)
		// Serialize publication with invalidation, never the provider read.
		s.flight.mu.Lock()
		defer s.flight.mu.Unlock()
		if err := shared.Err(); err != nil {
			return chartPage{}, err
		}
		if e == nil && len(page.bars) > 0 {
			page.limit = limit
			s.candleCache.set(key, page, ttl)
		}
		return page, e
	})
	page, _ := out.(chartPage)
	return page, err
}

// A provider backfill can overlap a correction published after the requested
// cutoff. Never replace that row or serve the provider copy in its place.
func (s *Service) persistPage(ctx context.Context, v, sym, iv string, bars []Candle, historical bool) error {
	if len(bars) == 0 {
		return nil
	}
	if historical && !s.historySpace(len(bars)) {
		return errHistorySpace
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if historical {
		_, err := s.store.InsertMissingCandles(ctx, v, sym, iv, bars)
		return err
	}
	_ = s.store.UpsertCandles(ctx, v, sym, iv, bars)
	return nil
}

// A successful HTTP response is not proof that the last event is current.
func (series *CandleSeries) checkTip(rows []Candle, step int64) {
	if len(rows) == 0 || series.Fixture {
		return
	}
	tip := rows[len(rows)-1]
	cached := series.Source == "sqlite" || series.Source == "sqlite-cache"
	if !cached && tip.Time > series.UpdatedAt-2*step && tip.Time <= series.UpdatedAt && tip.AvailableAt <= series.UpdatedAt {
		return
	}
	series.UpdatedAt = max(tip.Time, tip.AvailableAt)
	if series.Warning == "" {
		series.Warning = "Market data delayed."
		if cached {
			series.Warning = "Cached history. Live data unavailable."
		}
	}
}

// GetCandlesWithOptions supports from/to historical pagination, Solana pool selection,
// Price vs Market-Cap scaling, and BYOK OHLCV providers.
func (s *Service) GetCandlesWithOptions(ctx context.Context, q CandleQuery) (CandleSeries, error) {
	if err := ctx.Err(); err != nil {
		return CandleSeries{}, err
	}
	if q.FromSec < 0 || q.ToSec < 0 || (q.ToSec > 0 && q.FromSec >= q.ToSec) {
		return CandleSeries{}, errors.New("from must be strictly less than to and timestamps non-negative")
	}
	for _, n := range []float64{q.Options.BrickSize, q.Options.RangeSize, q.Options.BoxSize, q.Options.Reversal, q.Options.VolumeThreshold} {
		if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
			return CandleSeries{}, errors.New("numeric parameter must be finite and non-negative")
		}
	}
	v, err := s.enabledVenue(q.Venue)
	if err != nil {
		return CandleSeries{}, err
	}
	sym, err := NormalizeSymbol(q.Symbol)
	if err != nil {
		return CandleSeries{}, err
	}
	iv, err := NormalizeInterval(q.Interval)
	if err != nil {
		return CandleSeries{}, err
	}
	if !q.trading && ctx.Value(displayRead{}) == nil {
		ctx = context.WithValue(ctx, displayRead{}, true)
	}
	opts := q.Options
	style, err := NormalizeStyle(opts.Style)
	if err != nil {
		return CandleSeries{}, err
	}
	opts.Style = style
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	} else if limit > maxCandlesLimit {
		limit = maxCandlesLimit
	}

	stepSec, _ := IntervalSeconds(iv)
	nowSec := s.now().UTC().Unix()
	endSec := candleStart(nowSec, stepSec)
	if q.ToSec > 0 {
		q.ToSec = min(q.ToSec, nowSec)
		endSec = q.ToSec
	}
	startSec := endSec - int64(limit)*stepSec
	if q.FromSec > 0 {
		startSec = q.FromSec
	} else if remainder := endSec - candleStart(endSec, stepSec); s.fixtureMode && remainder != 0 {
		// A backfill ends just before the first loaded bar. Synthetic pages
		// must open on the same interval grid as the latest page.
		startSec += stepSec - remainder
	}

	if v == VenueSolana && style != StyleTick && style != StyleVolume {
		return s.getSolanaCandles(ctx, q, sym, iv, opts, stepSec, startSec, endSec, nowSec, limit)
	}

	if v == VenueDEX && style != StyleTick && style != StyleVolume {
		chain, poolAddr, ok := ParseDEXSymbol(sym)
		if !ok {
			return CandleSeries{}, fmt.Errorf("invalid multi-chain dex symbol %q (expected <chain>:<pool>)", sym)
		}
		var dexBars []Candle
		dexSource := "geckoterminal"
		if s.fixtureMode {
			dexBars = generateSyntheticCandles(VenueDEX, sym, stepSec, startSec, limit)
			dexSource = "fixture"
		} else {
			page, err := s.chartPage(ctx, q, v, sym, iv, endSec, limit, 20*time.Second, func(ctx context.Context) (chartPage, error) {
				basePrefix := "https://api.geckoterminal.com/api/v2/networks/" + url.PathEscape(chain)
				fetched, fErr := fetchGeckoStyleOHLCV(ctx, s.client, basePrefix, SolanaOHLCVRequest{
					Pool:           poolAddr,
					ExplicitPool:   true,
					HistoricalPage: q.ToSec > 0,
					TokenSide:      "base",
					Interval:       iv,
					StartSec:       startSec,
					EndSec:         endSec,
					Limit:          limit,
				}, nil)
				if fErr != nil {
					return chartPage{}, fErr
				}

				return chartPage{bars: fetched}, s.persistPage(ctx, v, sym, iv, fetched, q.ToSec > 0)
			})
			if err != nil {
				return CandleSeries{}, err
			}
			dexBars = page.bars
			if q.ToSec > 0 {
				dexBars, err = s.store.queryCandles(ctx, v, sym, iv, startSec, endSec, q.ToSec, limit)
				if err != nil {
					return CandleSeries{}, err
				}
				dexSource = "sqlite"
			}
		}
		transformed, tErr := TransformCandles(q.window(dexBars, limit), opts)
		if tErr != nil {
			return CandleSeries{}, tErr
		}
		series := CandleSeries{
			Venue:     VenueDEX,
			Symbol:    sym,
			Interval:  iv,
			Style:     opts.Style,
			Candles:   transformed,
			Source:    dexSource,
			Pool:      poolAddr,
			PoolDEX:   chain,
			Provider:  "geckoterminal",
			Fixture:   s.fixtureMode,
			UpdatedAt: nowSec,
		}
		if q.ToSec == 0 {
			series.checkTip(dexBars, stepSec)
		}
		return series, nil
	}

	if v == VenueFRED {
		pts, mErr := s.GetMacroSeries(ctx, sym, limit)
		if mErr != nil {
			return CandleSeries{}, mErr
		}
		type fredBar struct {
			ts  int64
			val float64
		}
		parsed := make([]fredBar, 0, len(pts))
		for _, pt := range pts {
			if math.IsNaN(pt.Value) || math.IsInf(pt.Value, 0) {
				continue
			}
			tm, tErr := time.Parse("2006-01-02", strings.TrimSpace(pt.Date))
			if tErr != nil {
				continue
			}
			parsed = append(parsed, fredBar{ts: tm.UTC().Unix(), val: pt.Value})
		}
		sort.Slice(parsed, func(i, j int) bool { return parsed[i].ts < parsed[j].ts })
		bars := make([]Candle, 0, len(parsed))
		for i, item := range parsed {
			open := item.val
			if i > 0 {
				open = parsed[i-1].val
			}
			if len(bars) > 0 && bars[len(bars)-1].Time == item.ts {
				last := &bars[len(bars)-1]
				last.Close = item.val
				last.High = math.Max(last.High, item.val)
				last.Low = math.Min(last.Low, item.val)
				continue
			}
			bars = append(bars, Candle{
				Time:   item.ts,
				Open:   open,
				High:   math.Max(open, item.val),
				Low:    math.Min(open, item.val),
				Close:  item.val,
				Volume: 0,
			})
		}
		src := VenueFRED
		if s.fixtureMode {
			src = "fixture"
		}
		return CandleSeries{
			Venue:     VenueFRED,
			Symbol:    strings.ToUpper(sym),
			Interval:  "1d",
			Style:     StyleStandard,
			Candles:   q.window(bars, limit),
			Source:    src,
			Fixture:   s.fixtureMode,
			UpdatedAt: nowSec,
		}, nil
	}

	fetchSym := sym
	if (v == VenueHyperliquid || v == VenueHyperliquidTestnet) && !s.fixtureMode {
		fetchSym = s.resolveHyperliquidCoinForVenue(ctx, v, sym)
	}

	var base []Candle
	source := "cache"
	if v == VenueCustom {
		base, err = s.store.queryCandles(ctx, v, sym, iv, q.FromSec, q.ToSec, q.ToSec, limit)
		if err != nil {
			return CandleSeries{}, err
		}
		source = "custom"
	} else if s.fixtureMode {
		base = generateSyntheticCandles(v, sym, stepSec, startSec, limit)
		if q.ToSec == 0 {
			_ = s.store.UpsertCandles(ctx, v, sym, iv, base)
		}
		if q.ToSec == 0 && s.cache != nil {
			s.cache.UpsertCandles(v, sym, iv, base)
		}
		source = "fixture"
	} else {
		// Binance's shared ticker stream strips -PERP. Never stitch those
		// unqualified tips into a perpetual history or persist them as such.
		useRing := q.ToSec == 0 && s.cache != nil && !(v == VenueBinance && isBinancePerpSymbol(fetchSym))
		fetchEnd := nowSec
		if q.ToSec > 0 {
			fetchEnd = q.ToSec
			if cachedHist, cErr := s.store.queryCandles(ctx, v, fetchSym, iv, startSec, fetchEnd, q.ToSec, limit); cErr == nil && len(cachedHist) >= limit {
				base = cachedHist
				source = "sqlite"
			}
		}
		if len(base) == 0 {
			page, fetchErr := s.chartPage(ctx, q, v, fetchSym, iv, endSec, limit, 2*time.Second, func(ctx context.Context) (chartPage, error) {
				fetchCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
				defer cancel()
				fetched, err := s.client.fetchCandles(fetchCtx, v, fetchSym, iv, startSec, fetchEnd, limit)
				if err != nil || len(fetched) == 0 {
					return chartPage{}, err
				}
				if err := fetchCtx.Err(); err != nil {
					return chartPage{}, err
				}
				merged := fetched
				if useRing {
					merged = s.cache.UpsertCandles(v, fetchSym, iv, fetched)
				}
				return chartPage{bars: fetched}, s.persistPage(fetchCtx, v, fetchSym, iv, merged, q.ToSec > 0)
			})
			if ctx.Err() != nil {
				return CandleSeries{}, ctx.Err()
			}
			// An insert-only backfill may overlap a pinned correction. Use the
			// persisted clock even on a chart cache hit and even for partial pages.
			if q.ToSec > 0 {
				base, err = s.store.queryCandles(ctx, v, fetchSym, iv, startSec, fetchEnd, q.ToSec, limit)
				if err != nil {
					return CandleSeries{}, err
				}
				if len(base) == 0 && fetchErr != nil {
					return CandleSeries{}, fetchErr
				}
				source = "sqlite"
			} else if fetchErr == nil && len(page.bars) > 0 {
				base, source = page.bars, v
			}
			if q.trading && fetchErr != nil {
				return CandleSeries{}, fetchErr
			}
			if q.ToSec == 0 && !q.trading && len(base) < limit {
				cached, cacheErr := s.store.queryCandles(ctx, v, fetchSym, iv, startSec, fetchEnd, q.ToSec, limit)
				if cacheErr == nil && len(cached) > len(base) {
					base = cached
					source = "sqlite"
				} else if len(base) == 0 && fetchErr != nil {
					return CandleSeries{}, fetchErr
				}
			}
		}
		if !q.trading && useRing {
			base = s.cache.chartTip(v, fetchSym, iv, base)
		}
	}
	base = q.window(base, limit)

	if (style == StyleTick || style == StyleVolume) && v != VenueCustom {
		if q.ToSec > 0 {
			return CandleSeries{}, errors.New("historical tick and volume bars require a recorded trade dataset")
		}
		var ticks []TradeTick
		if s.fixtureMode {
			ticks = generateSyntheticTicks(v, sym, endSec*1000, 180)
		} else {
			if q.ToSec == 0 && s.cache != nil {
				ticks, _, _ = s.cache.RecentTrades(v, sym, 500)
			}
			if len(ticks) < 10 {
				if restTicks, tErr := s.GetTrades(ctx, v, sym, 200); tErr == nil && len(restTicks) > 0 {
					ticks = mergeUniqueTrades(ticks, restTicks)
				}
			}
		}
		if len(ticks) > 0 {
			agg, aggErr := AggregateTicksToCandles(ticks, opts)
			if aggErr != nil {
				return CandleSeries{}, aggErr
			}
			if limit > 0 && len(agg) > limit {
				agg = agg[len(agg)-limit:]
			}
			series := CandleSeries{
				Venue:     v,
				Symbol:    sym,
				Interval:  iv,
				Style:     style,
				Candles:   agg,
				Source:    source,
				Fixture:   s.fixtureMode,
				UpdatedAt: nowSec,
			}
			if q.ToSec == 0 {
				s.Publish(Event{Type: "candle", Venue: v, Symbol: sym, Interval: iv, Style: style, Payload: series})
			}
			return series, nil
		}
	}

	transformed, err := TransformCandles(base, opts)
	if err != nil {
		return CandleSeries{}, err
	}
	series := CandleSeries{
		Venue:     v,
		Symbol:    sym,
		Interval:  iv,
		Style:     style,
		Candles:   transformed,
		Source:    source,
		Fixture:   s.fixtureMode,
		UpdatedAt: nowSec,
	}
	if q.ToSec == 0 {
		series.checkTip(base, stepSec)
	}
	if !q.trading && q.ToSec == 0 && series.Warning == "" && len(transformed) > 0 {
		s.Publish(Event{Type: "candle", Venue: v, Symbol: sym, Interval: iv, Style: style, Payload: transformed[len(transformed)-1]})
	}
	return series, nil
}

// Only the display needs a live tip. Do not clone an entire ring to read one bar.
func (fc *FeedCache) chartTip(v, sym, iv string, base []Candle) []Candle {
	if fc == nil || len(base) == 0 {
		return base
	}
	rows, _, ok := fc.GetCandles(v, sym, iv, 1)
	if !ok || len(rows) == 0 {
		return base
	}
	tip, last := rows[len(rows)-1], base[len(base)-1]
	if tip.Time > last.Time {
		return append(base[:len(base):len(base)], tip)
	}
	if tip.Time < last.Time {
		return base
	}
	if v == VenueSolana {
		last.High = max(last.High, tip.High)
		if tip.Low > 0 {
			last.Low = min(last.Low, tip.Low)
		}
		last.Close = tip.Close
		tip = last
	} else if tip.Volume <= last.Volume {
		return base
	}
	out := cloneCandles(base)
	out[len(out)-1] = tip
	return out
}

// Apply the publication cutoff before transforms. Cached provider slices are shared.
func (q CandleQuery) window(rows []Candle, limit int) []Candle {
	if q.ToSec > 0 || q.FromSec > 0 {
		visible := make([]Candle, 0, len(rows))
		for _, bar := range rows {
			if bar.Time >= q.FromSec && (q.ToSec == 0 || (bar.Time <= q.ToSec && bar.AvailableAt <= q.ToSec)) {
				visible = append(visible, bar)
			}
		}
		rows = visible
	}
	if limit > 0 && len(rows) > limit {
		rows = rows[len(rows)-limit:]
	}
	return rows
}

type tradeMarketVenueKey struct{}

func WithTradeMarketVenue(ctx context.Context, venue string) context.Context {
	if v := EffectiveVenue(venue, ""); v != "" {
		return context.WithValue(ctx, tradeMarketVenueKey{}, v)
	}
	return ctx
}

// TradeMarketVenue only refines a matching base venue to its test network.
func TradeMarketVenue(ctx context.Context, venue string) string {
	v := EffectiveVenue(venue, "")
	if ctx != nil {
		selected, _ := ctx.Value(tradeMarketVenueKey{}).(string)
		if base, _ := RecorderVenue(selected, ""); base == v && selected != "" {
			return selected
		}
	}
	return v
}

func (open HistoryReader) Depth(ctx context.Context, venue, symbol string) (Instrument, OrderBookSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return Instrument{}, OrderBookSnapshot{}, err
	}
	s, err := open()
	if err != nil {
		return Instrument{}, OrderBookSnapshot{}, err
	}
	return s.DepthObservation(ctx, TradeMarketVenue(ctx, venue), symbol)
}

// LoadedFeed reads optional quotes without starting a workspace service.
type LoadedFeed func() *Service

// Aliases only consults an already loaded catalog during order evaluation.
func (loaded LoadedFeed) Aliases(venue, symbol string) []string {
	if md := loaded(); md != nil {
		return md.ResolveSymbolAliases(venue, symbol)
	}
	return nil
}

func (loaded LoadedFeed) Top(ctx context.Context, venue, symbol string) (float64, float64, bool) {
	s := loaded()
	if s == nil || ctx.Err() != nil {
		return 0, 0, false
	}
	v := TradeMarketVenue(ctx, venue)
	_, book, err := s.DepthObservation(ctx, v, symbol)
	if err != nil || ctx.Err() != nil {
		return 0, 0, false
	}
	return book.Bids[0].Price, book.Asks[0].Price, true
}

func (loaded LoadedFeed) PaperInstrument(ctx context.Context, venue, symbol string) Instrument {
	s := loaded()
	if s == nil || ctx.Err() != nil {
		return Instrument{}
	}
	v := TradeMarketVenue(ctx, venue)
	items, err := s.ListInstruments(ctx, v)
	if err != nil || ctx.Err() != nil {
		return Instrument{}
	}
	want := venueQuerySymbol(v, symbol)
	for _, inst := range items {
		if !strings.EqualFold(venueQuerySymbol(v, inst.Symbol), want) && !strings.EqualFold(inst.Base, want) {
			continue
		}
		return inst
	}
	return Instrument{}
}

func (open HistoryReader) Top(ctx context.Context, venue, symbol string) (float64, float64, bool) {
	s, err := open()
	if err != nil {
		return 0, 0, false
	}
	return LoadedFeed(func() *Service { return s }).Top(ctx, venue, symbol)
}

// ChartRead keeps historical series isolated from live-only depth and tape.
func (s *Service) ChartRead(ctx context.Context, kind string, q url.Values) (any, error) {
	if err := validateRead(q); err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, displayRead{}, true)
	venue := EffectiveVenue(q.Get("venue"), q.Get("network"))
	switch kind {
	case "footprint":
		return s.QueryFootprint(ctx, venue, q)
	case "candles":
		query, err := ParseHistoryQuery(venue, q)
		if err != nil {
			return nil, err
		}
		return s.GetCandlesWithOptions(ctx, query)
	case "orderbook", "trades":
		if q.Has("to") {
			return nil, errors.New("use recorded market points for historical trades or depth")
		}
	default:
		return nil, errors.New("unsupported market series")
	}
	if kind == "orderbook" {
		limit, err := queryCount(q, "limit", 20, 100)
		if err != nil {
			return nil, err
		}
		return s.GetOrderBook(ctx, venue, q.Get("symbol"), limit)
	}
	limit, err := queryCount(q, "limit", 60, 200)
	if err != nil {
		return nil, err
	}
	symbol := strings.TrimSpace(q.Get("symbol"))
	trades, err := s.GetTradesWithPool(ctx, venue, symbol, q.Get("pool"), limit)
	if err != nil && SolanaRateLimited(venue, err) {
		return map[string]any{"venue": VenueSolana, "symbol": symbol, "trades": []TradeTick{}, "count": 0, "rateLimited": true}, nil
	}
	return map[string]any{"venue": venue, "symbol": symbol, "trades": trades, "count": len(trades)}, err
}

// Tool queries keep the strict fields advertised for each read.
type BookQuery struct {
	Venue  string
	Symbol string
	Limit  int
}
type CandleRequest struct {
	BookQuery
	Interval string
	Style    string
}
type FootprintQuery struct {
	BookQuery
	Interval string
	StepSize float64
}

func (s *Service) ReadCandle(ctx context.Context, args CandleRequest) (CandleSeries, error) {
	return s.GetCandles(ctx, firstNonEmptyStr(args.Venue, VenueHyperliquid), args.Symbol, args.Interval, TransformOptions{Style: args.Style}, args.Limit)
}
func (s *Service) ReadBook(ctx context.Context, args BookQuery) (OrderBookSnapshot, error) {
	return s.GetOrderBook(ctx, firstNonEmptyStr(args.Venue, VenueHyperliquid), args.Symbol, args.Limit)
}
func (s *Service) ReadFootprint(ctx context.Context, args FootprintQuery) (FootprintSeries, error) {
	return s.GetFootprint(ctx, firstNonEmptyStr(args.Venue, VenueHyperliquid), args.Symbol, args.Interval, args.StepSize, args.Limit)
}
