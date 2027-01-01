package marketdata

import (
	"context"
	"errors"
	"fmt"
	"math"
)

// DecisionCandles returns a private chronological view. Historical evaluation
// uses closed bars only. Forward Paper can also consume an observed partial
// quote, but cannot use a later observation or an unobserved future bar.
func DecisionCandles(rows []Candle, interval string, from, asOf int64, limit int, closedOnly bool) ([]Candle, error) {
	return decisionCandles(rows, interval, from, asOf, limit, closedOnly, 0)
}

// ForwardCandles records receipt of the live tip only. The decision clock is
// pinned before I/O, so an unstamped partial arriving later cannot qualify.
func ForwardCandles(rows []Candle, interval string, asOf, received int64, limit int) ([]Candle, error) {
	return decisionCandles(rows, interval, 0, asOf, limit, false, received)
}

func decisionCandles(rows []Candle, interval string, from, asOf int64, limit int, closedOnly bool, received int64) ([]Candle, error) {
	step, err := IntervalSeconds(interval)
	if err != nil {
		return nil, err
	}
	if asOf <= 0 || from > asOf {
		return nil, errors.New("invalid decision window")
	}
	out := make([]Candle, 0, len(rows))
	for i, bar := range rows {
		if received >= asOf && i == len(rows)-1 && bar.AvailableAt == 0 && bar.Time > asOf-step && bar.Time <= asOf {
			bar.AvailableAt = received
		}
		if bar.Time < from || bar.Time > asOf || bar.AvailableAt > asOf || (closedOnly || bar.AvailableAt == 0) && bar.Time > asOf-step {
			continue
		}
		if bar.Time <= 0 || bar.AvailableAt < 0 || (bar.AvailableAt != 0 && bar.AvailableAt < bar.Time) || !bar.validOHLCV() {
			return nil, errors.New("invalid candle observation")
		}
		if closedOnly && bar.AvailableAt > bar.Time+step {
			return nil, errors.New("late observation unavailable at decision time")
		}
		out = append(out, bar)
	}
	out, err = uniqueCandles(out)
	if err != nil {
		return nil, err
	}
	n := len(out)
	if limit > 0 && n > limit {
		out = out[n-limit:]
	}
	if received > 0 && len(out) > 0 {
		tip := out[len(out)-1]
		// A closed bar is current only until the next close. A known
		// publication cannot turn an old bar into a new observation.
		if tip.Time <= asOf-step-step || tip.AvailableAt > 0 && (tip.AvailableAt < asOf-step || tip.AvailableAt > tip.Time+step) {
			return nil, errors.New("stale market observation")
		}
	}
	if closedOnly || received > 0 {
		for i := 1; i < len(out); i++ {
			if out[i].Time-out[i-1].Time != step {
				return nil, fmt.Errorf("incomplete %s history after %d", interval, out[i-1].Time)
			}
		}
	}
	return out, nil
}

var errHistorySpace = errors.New("insufficient verified disk space for market history")

// Allow for indexes and journal writes in addition to the observation payload.
func (s *Service) historySpace(rows int) bool {
	return s.cfg.CanWriteHistory == nil || s.cfg.CanWriteHistory((1<<20)+uint64(rows)*512)
}

func WholeSteps(value, step float64) bool {
	if !isFinitePositive(value) || !isFinitePositive(step) {
		return false
	}
	n := value / step
	return n <= 1e14 && math.Round(n) > 0 && math.Abs(n-math.Round(n)) <= math.Max(1e-8, 2*(math.Nextafter(n, math.Inf(1))-n))
}

func (b OrderBookSnapshot) ValidPrice(inst Instrument, px float64) bool {
	if !isFinitePositive(px) {
		return false
	}
	if b.Fixture {
		return WholeSteps(px, .01)
	}
	if inst.TickSize > 0 {
		return WholeSteps(px, inst.TickSize)
	}
	if inst.Venue != VenueHyperliquid && inst.Venue != VenueHyperliquidTestnet {
		return false
	}
	// Hyperliquid has a variable price increment, with integer prices always allowed.
	if math.Trunc(px) == px {
		return true
	}
	digits := 6
	if inst.IsSpot {
		digits = 8
	}
	places := min(digits-inst.SzDecimals, 4-int(math.Floor(math.Log10(px))))
	return places > 0 && WholeSteps(px, math.Pow10(-places))
}

// ValidateDepth checks provider identity, observation clocks and the visible levels before pricing.
func (b *OrderBookSnapshot) ValidateDepth(inst Instrument, venue, symbol string, now int64, fixture bool) error {
	if inst.Venue != venue || inst.Symbol != symbol || b.Venue != venue || b.Symbol != symbol || (!b.Fixture && b.Source != venue) || (b.Fixture && (!fixture || b.Source != "fixture")) || b.Quality != "sampled" && b.Quality != "sequence-verified" {
		return errors.New("unverified depth source")
	}
	if b.AvailableAtMs == 0 {
		b.AvailableAtMs = now
	}
	if b.Time <= 0 || now-b.Time > 3000 || b.AvailableAtMs > now || b.AvailableAtMs < b.Time || b.Quality == "sequence-verified" && b.Sequence <= 0 || b.Quality == "sampled" && b.Sequence != 0 {
		return errors.New("invalid depth observation time or sequence")
	}
	for i, side := range [][]OrderBookLevel{b.Bids, b.Asks} {
		if len(side) == 0 || len(side) > 25 {
			return errors.New("missing or oversized depth")
		}
		for j, level := range side {
			if !b.ValidPrice(inst, level.Price) || !WholeSteps(level.Size, inst.LotSize) || !isFiniteNonNeg(level.Total) || j > 0 && (i == 0 && level.Price >= side[j-1].Price || i == 1 && level.Price <= side[j-1].Price) {
				return errors.New("invalid or unordered depth")
			}
		}
	}
	if b.Bids[0].Price >= b.Asks[0].Price {
		return errors.New("crossed book")
	}
	return nil
}

// DepthObservation binds the book to the provider's own instrument catalog.
// A display-only catalog fallback cannot establish execution precision.
func (s *Service) DepthObservation(ctx context.Context, venue, symbol string) (Instrument, OrderBookSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return Instrument{}, OrderBookSnapshot{}, err
	}
	if s.cache.booksClosed.Load() {
		return Instrument{}, OrderBookSnapshot{}, context.Canceled
	}
	venue, err := s.enabledVenue(venue)
	if err != nil {
		return Instrument{}, OrderBookSnapshot{}, err
	}
	var items []Instrument
	switch venue {
	case VenueHyperliquid, VenueHyperliquidTestnet:
		items, err = s.listHyperliquidInstrumentsForVenue(ctx, venue)
	case VenueLighter, VenueLighterTestnet:
		items, err = s.listLighterInstrumentsForVenue(ctx, venue)
	default:
		err = errors.New("unsupported depth venue")
	}
	if err != nil {
		return Instrument{}, OrderBookSnapshot{}, err
	}
	for _, inst := range items {
		if inst.Venue != venue || inst.Symbol != symbol {
			continue
		}
		epoch := s.cache.bookEpoch(venue, symbol)
		book, e := s.GetOrderBook(ctx, venue, symbol, 25)
		if e != nil {
			return Instrument{}, OrderBookSnapshot{}, e
		}
		if book.Venue != venue || book.Symbol != symbol && (inst.CoinID == "" || book.Symbol != inst.CoinID) {
			return Instrument{}, OrderBookSnapshot{}, errors.New("mismatched depth instrument")
		}
		book.Symbol = symbol
		if err := ctx.Err(); err != nil {
			return Instrument{}, OrderBookSnapshot{}, err
		}
		if err := book.ValidateDepth(inst, venue, symbol, s.now().UnixMilli(), s.fixtureMode); err != nil {
			return Instrument{}, OrderBookSnapshot{}, err
		}
		// A disconnect or conflict can retire a shared result after the
		// provider worker publishes it but before this reader validates it.
		if s.cache.booksClosed.Load() || s.cache.bookEpoch(venue, symbol) != epoch {
			return Instrument{}, OrderBookSnapshot{}, errors.New("depth invalidated during quote validation")
		}
		return inst, book, nil
	}
	return Instrument{}, OrderBookSnapshot{}, errors.New("no matching depth instrument")
}

// ReviewCandles pins the decision clock before fetching a historical page.
// Never merge a live tip or emit a replay candle to forward subscribers.
func (s *Service) ReviewCandles(ctx context.Context, venue, symbol, interval string, asOf int64) ([]Candle, error) {
	if asOf <= 0 {
		return nil, errors.New("invalid decision clock")
	}
	return s.ClosedWindow(ctx, venue, symbol, interval, asOf, 200)
}

func (s *Service) ClosedWindow(ctx context.Context, venue, symbol, interval string, asOf int64, limit int) ([]Candle, error) {
	if asOf <= 0 || asOf > s.now().Unix() || limit <= 0 || limit > maxCandlesLimit {
		return nil, errors.New("invalid decision window")
	}
	series, err := s.GetCandlesWithOptions(ctx, CandleQuery{Venue: venue, Symbol: symbol, Interval: interval, Options: TransformOptions{Style: StyleStandard}, Limit: limit + 1, ToSec: asOf})
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	bars, err := DecisionCandles(series.Candles, interval, 0, asOf, limit, true)
	if err == nil && len(bars) == 0 {
		return nil, errors.New("no closed candles available for review")
	}
	return bars, err
}

// ObservedTick excludes transformed chart prices and bounds a candle's
// observation by its publication and close times, not the bar's opening time.
func (ev Event) ObservedTick() (float64, int64) {
	if ev.Gap {
		return 0, 0
	}
	received := ev.Timestamp / 1000
	var bar Candle
	switch v := ev.Payload.(type) {
	case *Candle:
		if v == nil {
			return 0, 0
		}
		bar = *v
	case Candle:
		bar = v
	case *TradeTick:
		if v == nil {
			return 0, 0
		}
		ev.Payload = *v
		return ev.ObservedTick()
	case TradeTick:
		if ev.Type != "trade" || v.Time <= 0 || v.Time > ev.Timestamp || !isFinitePositive(v.Price) {
			return 0, 0
		}
		return v.Price, v.Time / 1000
	default:
		return 0, 0
	}
	step, err := IntervalSeconds(ev.Interval)
	if ev.Type != "candle" || err != nil || ev.Style != "" && ev.Style != StyleStandard || bar.Time <= 0 || bar.Time > received || !isFinitePositive(bar.Close) {
		return 0, 0
	}
	if bar.AvailableAt != 0 {
		// A post-close revision is chart history, not a fresh executable price.
		if bar.AvailableAt < bar.Time || bar.AvailableAt > received || bar.AvailableAt-bar.Time > step {
			return 0, 0
		}
		return bar.Close, bar.AvailableAt
	}
	return bar.Close, min(received, bar.Time+step)
}

// Empty identities denote shared feed losses. A replay reads all retained
// summaries, independently of the status panel's display limit.
type recordingGaps []RecordingGap

func (gaps recordingGaps) overlaps(venue, symbol, stream string, from, to int64) bool {
	for _, g := range gaps {
		if g.First <= to && g.Last >= from && (g.Stream == "feed" || g.Stream == stream) &&
			(venue == "" || g.Venue == "" || venue == g.Venue) && (symbol == "" || g.Symbol == "" || symbol == g.Symbol) {
			return true
		}
	}
	return false
}

// recordedFootprint uses only local closed candles and trades observable at
// the decision. It never calls the live provider, cache or estimation path.
func (s *Service) recordedFootprint(ctx context.Context, venue, symbol, interval string, stepSize float64, tickMult, limit int, from, to int64) (FootprintSeries, error) {
	out := FootprintSeries{Source: "missing-coverage", To: to, Bars: []FootprintBar{}, UpdatedAt: to}
	if to <= 0 || to > s.now().Unix() || limit < 1 || limit > 200 || tickMult < 1 || tickMult > 10 || !isFiniteNonNeg(stepSize) {
		return out, errors.New("invalid footprint window")
	}
	var err error
	if out.Venue, err = s.enabledVenue(firstNonEmptyStr(venue, VenueHyperliquid)); err != nil {
		return out, err
	}
	if out.Symbol, err = NormalizeSymbol(symbol); err != nil {
		return out, err
	}
	if out.Interval, err = NormalizeInterval(interval); err != nil {
		return out, err
	}
	step := validIntervals[out.Interval]
	if to <= step || from > to-step {
		return out, nil
	}
	rows, err := s.store.QueryCandles(ctx, out.Venue, out.Symbol, out.Interval, max(1, from, to-int64(limit)*step), to-step, limit)
	if err != nil || len(rows) == 0 {
		return out, err
	}
	days, err := s.store.recorderReadDays(ctx)
	if err != nil {
		return out, err
	}
	ctx = context.WithValue(ctx, recorderDaysKey{s.store}, days)
	tape, err := s.store.queryRecordedTrades(ctx, singleVenue(out.Venue), venueQuerySymbol(out.Venue, out.Symbol), "", rows[0].Time*1000, to*1000-1, to*1000, maxTapeRows+1)
	if err != nil || len(tape) == 0 {
		return out, err
	}
	if len(tape) > maxTapeRows {
		return out, errors.New("footprint recording limit reached, narrow the window")
	}
	gaps, err := s.recordingGaps(ctx, -1)
	if err != nil {
		return out, err
	}
	// Omit unobserved bars before bucketing. A delayed trade cannot revise
	// an earlier simulated close, even when advancing to a later bar.
	candles := rows[:0]
	inconsistent := make(map[int64]bool)
	ticks := make([]TradeTick, 0, len(tape))
	i := 0
	for _, c := range rows {
		closeSec := c.Time + step
		if c.AvailableAt > closeSec || (c.AvailableAt != 0 && c.AvailableAt < c.Time) {
			continue
		}
		before := len(ticks)
		for i < len(tape) && tape[i].TimeMs < closeSec*1000 {
			tr := tape[i]
			i++
			if tr.TimeMs >= c.Time*1000 && tr.AvailableAtMs <= closeSec*1000 {
				ticks = append(ticks, TradeTick{ID: tr.TradeID, Time: tr.TimeMs, Price: tr.Price, Size: tr.Size, Side: tr.Side})
			}
		}
		if len(ticks) > before {
			if !matchesRecordedPrices(c, ticks[before:]) {
				inconsistent[c.Time] = true
			}
			candles = append(candles, c)
		}
	}
	if len(candles) == 0 {
		return out, nil
	}
	if stepSize == 0 {
		stepSize = autoPriceStep(candles, 4) * float64(tickMult)
	}
	out.Bars, err = computeFootprint(candles, ticks, stepSize, step)
	if err != nil {
		return out, err
	}
	for i, b := range out.Bars {
		if inconsistent[b.Time] || days.missing(b.Time, b.Time+step) || gaps.overlaps(out.Venue, out.Symbol, "trade", b.Time, b.Time+step-1) || math.Abs(b.Volume-b.CandleVolume) > b.CandleVolume*1e-9 {
			out.Bars[i].SourceKind = "partial_ticks"
		}
	}
	out.Source = "recorder-sqlite"
	out.StepSize = stepSize
	return out, nil
}

// Matching volume alone cannot establish coverage. Compare unbucketed prices
// before rounding to the display step. IDs order same-ms trades deterministically,
// but any trade in the first or last millisecond may be the open or close.
func matchesRecordedPrices(c Candle, ticks []TradeTick) bool {
	first, last := ticks[0].Time, ticks[len(ticks)-1].Time
	var open, high, low, closePrice bool
	for _, tick := range ticks {
		if tick.Price < c.Low || tick.Price > c.High {
			return false
		}
		high = high || tick.Price == c.High
		low = low || tick.Price == c.Low
		open = open || tick.Time == first && tick.Price == c.Open
		closePrice = closePrice || tick.Time == last && tick.Price == c.Close
	}
	return open && high && low && closePrice
}
