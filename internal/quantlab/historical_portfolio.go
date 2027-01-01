package quantlab

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/marketdata"
)

type PortfolioReport struct {
	Skipped int              `json:"skipped"`
	Opening float64          `json:"opening"`
	Cash    float64          `json:"cash"`
	Events  []PortfolioEvent `json:"events"`
}
type PortfolioEvent struct {
	OracleAgeUs int64   `json:"oracleAgeUs"`
	WaitUs      int64   `json:"waitUs"`
	At          int64   `json:"at"` // receipt clock, microseconds UTC
	Kind        string  `json:"kind"`
	Side        string  `json:"side"`
	Qty         float64 `json:"qty"`
	Remaining   float64 `json:"remaining"`
	Price       float64 `json:"price"`
	Levels      int     `json:"levels"`
	Fee         float64 `json:"fee"`
	Rate        float64 `json:"rate"`
	Change      float64 `json:"change"`
	Cash        float64 `json:"cash"`
}

const entryLots = 2000 // 0.02 BTC per position, in 0.00001 BTC lots

type portfolio struct {
	sampledOracle                bool
	out                          *HistoricalResult
	from, end, opened, busyUntil int64
	bars                         []marketdata.Candle
	lastIndex                    btcTick
	lastBook                     btcBook
	lots                         int
	sign, entry, trail           float64
	spec                         fasedscript.StrategySpec
	taken                        []bool
	// Preserve consumed depth across successive fills against the same snapshot.
	usedAt [2]int64
	used   [2][]marketdata.OrderBookLevel
}

func (p *portfolio) record(e PortfolioEvent) {
	e.Side = "long"
	if p.sign < 0 {
		e.Side = "short"
	}
	e.Remaining = float64(p.lots) / 1e5
	r := p.out.Portfolio
	r.Cash += e.Change
	e.Cash = r.Cash
	r.Events = append(r.Events, e)
	p.out.Net = r.Cash - r.Opening
	p.out.Fees += e.Fee
}

func (p *portfolio) fill(d btcTape, us int64, kind string, lots int) error {
	// An exit requiring more depth waits for a fresh full-size book, never
	// beyond this decision interval or the requested end. No new decisions
	// execute while the order is outstanding.
	trigger := us
	us = max(us, p.busyUntil)
	open := kind == "entry"
	for {
		b, ok := d.bookAt(us)
		if open && !ok {
			p.out.Portfolio.Skipped++
			return nil
		}
		if !ok || lots <= 0 || (!open && lots > p.lots) {
			return fmt.Errorf("Missing portfolio depth at %d", us)
		}
		side, levels := 0, b.Bids
		if (p.sign > 0) == open {
			side, levels = 1, b.Asks
		}
		if p.usedAt[side] != b.AvailableAtMs {
			p.usedAt[side] = b.AvailableAtMs
			p.used[side] = append(p.used[side][:0], levels...)
		}
		levels = p.used[side]
		px, n := sweepLots(levels, lots)
		if n == 0 {
			if open {
				p.out.Portfolio.Skipped++
				return nil
			}
			i := sort.Search(len(d.books), func(i int) bool { return d.books[i].seen > us })
			if i == len(d.books) || d.books[i].seen > min(trigger+3e6, p.end) || d.books[i].seen/900e6 != trigger/900e6 {
				return fmt.Errorf("Insufficient portfolio depth at %d", trigger)
			}
			us = d.books[i].seen
			continue
		}
		qty := float64(lots) / 1e5
		fee := qty * px * .0005
		p.busyUntil = us
		e := PortfolioEvent{WaitUs: us - trigger, At: us, Kind: kind, Qty: qty, Price: px, Levels: n, Fee: fee, Change: -fee}
		if open {
			if p.out.Portfolio.Cash < qty*px+fee {
				return errors.New("Insufficient portfolio cash")
			}
			p.entry, p.lots, p.opened = px, lots, us
		} else {
			e.Change += p.sign * (px - p.entry) * qty
			p.lots -= lots
			if p.lots == 0 {
				p.out.Matched++
			}
		}
		for i := 0; lots > 0; i++ {
			size := int(math.Round(levels[i].Size * 1e5))
			used := min(size, lots)
			levels[i].Size = float64(size-used) / 1e5
			lots -= used
		}
		p.record(e)
		return nil
	}
}

func (p *portfolio) settle(d btcTape, ts int64) error {
	i := sort.Search(len(d.index), func(i int) bool { return d.index[i].seen > ts*1e6 })
	x := p.lastIndex
	if i > 0 {
		x = d.index[i-1]
	}
	rate, ok := d.rates[ts]
	// Only an explicitly requested study may use slower oracle samples.
	// Never extend executable book freshness or use a later observation.
	age := ts*1e6 - x.seen
	limit := int64(3e6)
	if p.sampledOracle {
		limit = 30e6
	}
	if !ok || x.price <= 0 || age < 0 || age > limit {
		return fmt.Errorf("Missing portfolio settlement at %d", ts)
	}
	qty := float64(p.lots) / 1e5
	cost := p.sign * qty * x.price * rate
	p.out.Funding += cost
	p.record(PortfolioEvent{At: ts * 1e6, Kind: "funding", OracleAgeUs: age, Qty: qty, Price: x.price, Rate: rate, Change: -cost})
	return nil
}

// Stops take priority. Crossed targets are reduced once, as percentages
// of the original lot, with no synthetic liquidity beyond the fifth level.
func (p *portfolio) tick(d btcTape, x btcTick) error {
	if p.lots == 0 || x.at < p.opened || x.seen < p.busyUntil {
		return nil
	}
	move := p.sign * (x.price - p.entry) * 100 / p.entry
	if p.trail > 0 && p.sign*(x.price-p.trail) <= 0 && (p.spec.StopLossPct == 0 || p.sign*(p.trail-p.entry) > -p.entry*p.spec.StopLossPct/100) {
		return p.fill(d, x.seen, "trail", p.lots)
	}
	if p.spec.StopLossPct > 0 && move <= -p.spec.StopLossPct {
		return p.fill(d, x.seen, "stop", p.lots)
	}
	for i, v := range p.spec.PartialTPs {
		if !p.taken[i] && move >= v.Pct {
			lots := min(p.lots, int(math.Round(v.QtyPct*float64(entryLots)/100)))
			if err := p.fill(d, x.seen, "partial", lots); err != nil {
				return err
			}
			p.taken[i] = true
			if p.lots == 0 {
				return nil
			}
		}
	}
	if p.spec.TakeProfitPct > 0 && move >= p.spec.TakeProfitPct {
		return p.fill(d, x.seen, "target", p.lots)
	}
	return nil
}

func (p *portfolio) decision(ctx context.Context, d btcTape, prog *fasedscript.Program, params map[string]float64, ts int64) error {
	limited, cancel := context.WithTimeout(ctx, fasedscript.DefaultEvalTimeout)
	defer cancel()
	ev, err := prog.EvalContext(limited, p.bars, params)
	if err != nil || ValidateStrategyResult(ev, params) != nil {
		return errors.New("Invalid strategy")
	}
	s, i := ev.Strategy, len(p.bars)-1
	long, short := flag(s.Long, i), flag(s.Short, i)
	p.out.Samples++
	if p.lots > 0 {
		if p.sign > 0 && (short || flag(s.ExitLong, i)) || p.sign < 0 && (long || flag(s.ExitShort, i)) {
			return p.fill(d, ts*1e6, "signal", p.lots)
		}
	} else if !long && !short {
		return nil
	}
	atr := fasedscript.ATR(p.bars, 14)[i]
	if p.lots == 0 {
		if s.TrailingAtrMult > 0 && (math.IsNaN(atr) || atr <= 0) {
			return nil
		}
		p.spec, p.taken, p.sign, p.trail = s, make([]bool, len(s.PartialTPs)), 1, 0
		if short {
			p.sign = -1
		}
		if err := p.fill(d, ts*1e6, "entry", entryLots); err != nil {
			return err
		}
	}
	// Like the bar simulator, seed from entry, then ratchet on closed bars only.
	if p.lots == 0 {
		return nil
	}
	if p.spec.TrailingAtrMult > 0 {
		base := p.bars[i].Close
		if p.opened == ts*1e6 {
			base = p.entry
		}
		stop := base - p.sign*p.spec.TrailingAtrMult*atr
		if p.trail == 0 || p.sign*(stop-p.trail) > 0 {
			p.trail = stop
		}
	}
	return nil
}

// The midnight settlement belongs to the new tape. Carry the previous
// close, index and depth over that boundary without resetting the account.
func (p *portfolio) day(ctx context.Context, d btcTape, prog *fasedscript.Program, params map[string]float64, day int64) error {
	if p.lastBook.seen != 0 {
		d.books = append([]btcBook{p.lastBook}, d.books...)
	}
	i := 0
	for ts := day; ts < day+86400 && ts*1e6 <= p.end; ts += 900 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.lots > 0 && ts%3600 == 0 {
			if err := p.settle(d, ts); err != nil {
				return err
			}
		}
		if ts >= p.from && len(p.bars) > 0 {
			if err := p.decision(ctx, d, prog, params, ts); err != nil {
				return err
			}
		}
		next := (ts + 900) * 1e6
		for i < len(d.trades) && d.trades[i].seen < next && d.trades[i].seen <= p.end {
			if err := p.tick(d, d.trades[i]); err != nil {
				return err
			}
			i++
		}
		if next > p.end {
			if p.lots > 0 {
				return p.fill(d, p.end, "end", p.lots)
			}
			return nil
		}
		bar, err := d.candles(ts, ts+900, ts+900)
		if err != nil {
			return err
		}
		p.bars = append(p.bars, bar[0])
	}
	if len(d.index) > 0 {
		p.lastIndex = d.index[len(d.index)-1]
	}
	if len(d.books) > 0 {
		p.lastBook = d.books[len(d.books)-1]
	}
	return nil
}
