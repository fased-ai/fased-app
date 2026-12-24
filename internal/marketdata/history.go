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

func (open HistoryReader) Read(ctx context.Context, q CandleQuery) ([]Candle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s, err := open()
	if err != nil {
		return nil, err
	}
	series, err := s.GetCandlesWithOptions(ctx, q)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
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
	endSec := (nowSec / stepSec) * stepSec
	if q.ToSec > 0 {
		q.ToSec = min(q.ToSec, nowSec)
		endSec = q.ToSec
	}
	startSec := endSec - int64(limit)*stepSec
	if q.FromSec > 0 {
		startSec = q.FromSec
	} else if remainder := endSec % stepSec; s.fixtureMode && remainder != 0 {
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
			cacheKey := fmt.Sprintf("dex:%s:%s:%s:%d:%d", chain, poolAddr, iv, endSec, limit)
			if hit, ok := s.candleCache.get(cacheKey); ok && len(hit) > 0 {
				dexBars = hit
			} else {
				if s.cfg.QuotaCheckFunc != nil {
					if qErr := s.cfg.QuotaCheckFunc("geckoterminal", "ohlcv"); qErr != nil {
						return CandleSeries{}, qErr
					}
				}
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
					return CandleSeries{}, fErr
				}
				if s.cfg.QuotaRecordFunc != nil {
					s.cfg.QuotaRecordFunc("geckoterminal", "ohlcv", "api.geckoterminal.com", 1)
				}
				dexBars = fetched
				if len(dexBars) > 0 {
					s.candleCache.set(cacheKey, dexBars, 20*time.Second)
					upCtx, upCancel := context.WithTimeout(ctx, 4*time.Second)
					if q.ToSec == 0 {
						_ = s.store.UpsertCandles(upCtx, VenueDEX, sym, iv, dexBars)
					} else if s.historySpace(len(dexBars)) {
						_, _ = s.store.InsertMissingCandles(upCtx, VenueDEX, sym, iv, dexBars)
					}
					upCancel()
				}
			}
		}
		transformed, tErr := TransformCandles(q.window(dexBars, limit), opts)
		if tErr != nil {
			return CandleSeries{}, tErr
		}
		return CandleSeries{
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
		}, nil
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
		cached, qErr := s.store.queryCandles(ctx, v, sym, iv, q.FromSec, q.ToSec, q.ToSec, limit)
		if qErr != nil {
			return CandleSeries{}, qErr
		}
		if len(cached) == 0 {
			return CandleSeries{
				Venue:     v,
				Symbol:    sym,
				Interval:  iv,
				Style:     style,
				Candles:   []Candle{},
				Source:    "custom",
				UpdatedAt: nowSec,
			}, nil
		}
		base = cached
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
		fetchEnd := nowSec
		if q.ToSec > 0 {
			fetchEnd = q.ToSec
		}
		cacheKey := fmt.Sprintf("candles:%s:%s:%s:%d:%d:%d", v, venueQuerySymbol(v, fetchSym), iv, limit, q.FromSec, q.ToSec)
		if q.ToSec > 0 {
			if cachedHist, cErr := s.store.queryCandles(ctx, v, fetchSym, iv, startSec, fetchEnd, q.ToSec, limit); cErr == nil && len(cachedHist) >= limit {
				base = cachedHist
				source = "sqlite"
			}
		}
		if len(base) == 0 {
			if hit, ok := s.candleCache.get(cacheKey); ok && len(hit) > 0 {
				base = hit
				source = v
			} else {
				res, fetchErr := s.flight.Do(ctx, cacheKey, func(ctx context.Context) (any, error) {
					if hit, ok := s.candleCache.get(cacheKey); ok && len(hit) > 0 {
						return hit, nil
					}
					fetchCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
					defer cancel()
					fetched, err := s.client.fetchCandles(fetchCtx, v, fetchSym, iv, startSec, fetchEnd, limit)
					if err != nil || len(fetched) == 0 {
						return nil, err
					}
					merged := fetched
					if q.ToSec == 0 && s.cache != nil {
						merged = s.cache.UpsertCandles(v, fetchSym, iv, fetched)
					}
					if q.ToSec == 0 {
						_ = s.store.UpsertCandles(fetchCtx, v, fetchSym, iv, merged)
					} else if s.historySpace(len(merged)) {
						_, _ = s.store.InsertMissingCandles(fetchCtx, v, fetchSym, iv, merged)
					}
					s.candleCache.set(cacheKey, merged, 2*time.Second)
					return merged, nil
				})
				if ctx.Err() != nil {
					return CandleSeries{}, ctx.Err()
				}
				if fetchErr == nil {
					if fetched, ok := res.([]Candle); ok && len(fetched) > 0 {
						base = fetched
						source = v
					}
				}
				if len(base) < limit {
					cached, cacheErr := s.store.queryCandles(ctx, v, fetchSym, iv, startSec, fetchEnd, q.ToSec, limit)
					if cacheErr == nil && len(cached) > len(base) {
						base = cached
						if q.ToSec > 0 {
							source = "sqlite"
						}
					} else if len(base) == 0 && fetchErr != nil {
						return CandleSeries{}, fetchErr
					}
				}
			}
		}
		if q.ToSec == 0 && s.cache != nil && len(base) > 0 {
			if wsBars, _, hasWS := s.cache.GetCandles(v, fetchSym, iv, limit); hasWS && len(wsBars) > 0 {
				wsTip := wsBars[len(wsBars)-1]
				baseTip := base[len(base)-1]
				if wsTip.Time == baseTip.Time && wsTip.Volume > baseTip.Volume {
					merged := cloneCandles(base)
					merged[len(merged)-1] = wsTip
					base = merged
				} else if wsTip.Time > baseTip.Time {
					merged := make([]Candle, len(base), len(base)+1)
					copy(merged, base)
					merged = append(merged, wsTip)
					base = merged
				}
			}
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
	if q.ToSec == 0 && len(transformed) > 0 {
		s.Publish(Event{Type: "candle", Venue: v, Symbol: sym, Interval: iv, Style: style, Payload: transformed[len(transformed)-1]})
	}
	return series, nil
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
	book, err := s.GetOrderBook(ctx, TradeMarketVenue(ctx, venue), symbol, 1)
	if err != nil || ctx.Err() != nil || len(book.Bids) == 0 || len(book.Asks) == 0 {
		return 0, 0, false
	}
	bid, ask := book.Bids[0].Price, book.Asks[0].Price
	if !isFinitePositive(bid) || !isFinitePositive(ask) {
		return 0, 0, false
	}
	return bid, ask, true
}

func (loaded LoadedFeed) FundingBPS(ctx context.Context, venue, symbol string) (float64, bool) {
	s := loaded()
	if s == nil || ctx.Err() != nil {
		return 0, false
	}
	v := TradeMarketVenue(ctx, venue)
	items, err := s.ListInstruments(ctx, v)
	if err != nil || ctx.Err() != nil {
		return 0, false
	}
	want := venueQuerySymbol(v, symbol)
	for _, inst := range items {
		if !strings.EqualFold(venueQuerySymbol(v, inst.Symbol), want) && !strings.EqualFold(inst.Base, want) {
			continue
		}
		rate := inst.Funding8hRate
		if rate == 0 {
			rate = inst.FundingRate * 8
		}
		rate *= 10000
		if rate == 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
			return 0, false
		}
		return rate, true
	}
	return 0, false
}

func (loaded LoadedFeed) ReviewQuote(ctx context.Context, open HistoryReader, venue, symbol, interval string, entry float64) (float64, float64, float64) {
	bid, ask, ok := loaded.Top(ctx, venue, symbol)
	if !ok && entry <= 0 {
		if bars, err := open.Standard(ctx, venue, symbol, interval, 4); err == nil && len(bars) > 0 {
			entry = bars[len(bars)-1].Close
		}
	}
	return bid, ask, entry
}

// ChartRead keeps historical series isolated from live-only depth and tape.
func (s *Service) ChartRead(ctx context.Context, kind string, q url.Values) (any, error) {
	if err := validateRead(q); err != nil {
		return nil, err
	}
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
