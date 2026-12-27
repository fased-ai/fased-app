package marketdata

import (
	"context"
	"errors"
	"fmt"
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
	if closedOnly {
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

// DepthObservation binds the book to the provider's own instrument catalog.
// A display-only catalog fallback cannot establish execution precision.
func (s *Service) DepthObservation(ctx context.Context, venue, symbol string) (Instrument, OrderBookSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return Instrument{}, OrderBookSnapshot{}, err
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
		book, e := s.GetOrderBook(ctx, venue, symbol, 25)
		if e != nil {
			return Instrument{}, OrderBookSnapshot{}, e
		}
		if book.Venue != venue || book.Symbol != symbol && book.Symbol != inst.CoinID {
			return Instrument{}, OrderBookSnapshot{}, errors.New("mismatched depth instrument")
		}
		book.Symbol = symbol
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
	if asOf <= 0 || limit <= 0 || limit > maxCandlesLimit {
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
	tape, err := s.store.queryRecordedTrades(ctx, singleVenue(out.Venue), venueQuerySymbol(out.Venue, out.Symbol), "", rows[0].Time*1000, to*1000-1, to*1000, 4000)
	if err != nil || len(tape) == 0 {
		return out, err
	}
	// Omit unobserved bars before bucketing. A delayed trade cannot revise
	// an earlier simulated close, even when advancing to a later bar.
	candles := rows[:0]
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
	out.Source = "recorder-sqlite"
	out.StepSize = stepSize
	return out, nil
}
