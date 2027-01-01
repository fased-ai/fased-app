package quantlab

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/marketdata"
)

// Built-in BTC perpetual recordings always use these independent pins.
var historicalPins = map[string][4]string{
	"2026-07-01": {"4bab18c838df764be0d8892f77b419d2f1eff13a875cefce0740b276b2081173", "8929e11a5b45376d9badc73575defc5ab27dba7ca76caa2766d0e9ab5400bd9c", "f89ed468483b8dcfe561b8bfc7259ab72db196a7aba6b50aaaf1c293540c2afe", "44d74323a1eda97f7b50eb7275a5579d3153577e5cc64ab2cabeca57ae1d051e"},
	"2026-06-01": {"67008343c092c9b431f2daecdc3e4f40f2307d851bf3fe5f765d88d23f1c81a2", "019fcf53b036549175c881e1dca4683ddf0c458bc14dc503f4f4ce0a1079d18c", "a92d682ccb7b0c1ce9989cb59aee46e3cb4b7b677db2ec57c51c3baff18c6bb4", "7e8c8e66742134535f4f9474151c33000f69133eba9ad2ac95041d073118f6e1"},
}

const btcVenue = "hyperliquid"
const btcSize = .1

type btcTick struct {
	at, seen      int64
	price, volume float64
}
type btcBook struct {
	seen int64
	book marketdata.OrderBookSnapshot
}
type btcTape struct {
	trades []btcTick
	books  []btcBook
	index  []btcTick
	rates  map[int64]float64
}

// Independent visible-depth walk. Never fill missing size at the last price.
func btcSweep(levels []marketdata.OrderBookLevel) (float64, int) {
	return sweepLots(levels, int(btcSize*1e5))
}

func sweepLots(levels []marketdata.OrderBookLevel, lots int) (float64, int) {
	left, cost := lots, 0. // 0.00001 BTC lots
	for i, v := range levels {
		n := min(left, int(math.Round(v.Size*1e5)))
		cost += float64(n) * v.Price
		left -= n
		if left == 0 {
			return cost / float64(lots), i + 1
		}
	}
	return 0, 0
}

func (d btcTape) bookAt(us int64) (marketdata.OrderBookSnapshot, bool) {
	i := sort.Search(len(d.books), func(i int) bool { return d.books[i].seen > us })
	if i == 0 {
		return marketdata.OrderBookSnapshot{}, false
	}
	b := d.books[i-1].book
	return b, b.Time > 0 && b.Time <= b.AvailableAtMs && us-b.Time*1000 <= 3e6
}

type btcTrial struct {
	start, end                                       int64 // microseconds
	entry                                            marketdata.OrderBookSnapshot
	buy                                              bool
	entryPx, exitPx, rate, indexPx, net, carry, fees float64
	levels                                           int
	reason                                           string
}

func (d btcTape) replay(start int64, buy bool, p exitPlan) (btcTrial, string) {
	r := btcTrial{start: start * 1e6, end: (start + int64(p.bars)*900) * 1e6, buy: buy, reason: "timeout"}
	if p.signal {
		r.reason = "signal"
	}
	var ok bool
	if r.entry, ok = d.bookAt(r.start); !ok {
		return r, "entry depth stale"
	}
	levels, sign := r.entry.Asks, 1.
	if !buy {
		levels, sign = r.entry.Bids, -1
	}
	r.entryPx, r.levels = btcSweep(levels)
	if r.levels == 0 {
		return r, "entry thin"
	}
	// A print must both occur after entry and be received before the timeout.
	i := sort.Search(len(d.trades), func(i int) bool { return d.trades[i].at >= r.start })
	for ; i < len(d.trades) && d.trades[i].seen < r.end; i++ {
		x := d.trades[i]
		move := sign * (x.price - r.entryPx)
		if p.stop > 0 && move <= -p.stop/100*r.entryPx || p.target > 0 && move >= p.target/100*r.entryPx {
			r.end = x.seen
			r.reason = "stop"
			if move > 0 {
				r.reason = "target"
			}
			break
		}
	}
	exitBook, ok := d.bookAt(r.end)
	if !ok {
		return r, "exit depth stale"
	}
	levels = exitBook.Bids
	if !buy {
		levels = exitBook.Asks
	}
	px, n := btcSweep(levels)
	if n == 0 {
		return r, "exit thin"
	}
	r.exitPx = px
	r.levels += n
	hour := (start/3600 + 1) * 3600
	if r.end >= hour*1e6 {
		j := sort.Search(len(d.index), func(i int) bool { return d.index[i].seen > hour*1e6 })
		rate, known := d.rates[hour]
		if !known || j == 0 || hour*1e6-d.index[j-1].seen > 3e6 || d.index[j-1].price <= 0 {
			return r, "missing settlement"
		}
		// Settlement history is used only for accounting, never to choose exits.
		r.rate, r.indexPx = rate, d.index[j-1].price
		r.carry = sign * btcSize * r.indexPx * rate
	}
	r.fees = (r.entryPx + r.exitPx) * btcSize * .0005
	r.net = sign*(r.exitPx-r.entryPx)*btcSize - r.fees - r.carry
	return r, ""
}

var errHistory = errors.New("Historical data missing or invalid")

func historyFile(path string, limit int64) ([]byte, error) {
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errHistory
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, errHistory
	}
	defer f.Close()
	v, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || int64(len(v)) != info.Size() {
		return nil, errHistory
	}
	return v, nil
}
func loadHistorical(ctx context.Context, root, date string) (btcTape, error) {
	pins, ok := historicalPins[date]
	var d btcTape
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return d, errHistory
	}
	if !ok {
		// Additional local days require a separately supplied checksum list.
		manifest, err := historyFile(filepath.Join(root, "historical-btc", date, "sha256.json"), 1024)
		var extra []string
		if err != nil || json.Unmarshal(manifest, &extra) != nil || len(extra) != 4 {
			return d, errHistory
		}
		copy(pins[:], extra)
	}
	for i, name := range []string{"trades.gz", "book_snapshot_5.gz", "derivative_ticker.gz", "funding.json"} {
		if err := ctx.Err(); err != nil {
			return d, err
		}
		path := filepath.Join(root, "historical-btc", date, name)
		raw, err := historyFile(path, 64<<20)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != pins[i] {
			return d, errHistory
		}
		if i == 3 {
			var rates []struct {
				Time        int64
				Coin        string
				FundingRate string
			}
			if json.Unmarshal(raw, &rates) != nil || len(rates) != 24 {
				return d, errHistory
			}
			d.rates = make(map[int64]float64, 24)
			for j, x := range rates {
				rate, err := strconv.ParseFloat(x.FundingRate, 64)
				if err != nil || x.Coin != "BTC" || math.IsNaN(rate) || math.IsInf(rate, 0) || x.Time/1000 != day.Unix()+int64(j)*3600 {
					return d, errHistory
				}
				d.rates[x.Time/1000] = rate
			}
			continue
		}
		if err = d.decodeHistory(ctx, raw, i, day.UnixMicro()); err != nil {
			return d, err
		}
	}
	return d, nil
}

// The pinned inputs have monotonic event and receipt clocks in microseconds.
func (d *btcTape) decodeHistory(ctx context.Context, raw []byte, kind int, midnight int64) error {
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return errHistory
	}
	defer z.Close()
	limited := &io.LimitedReader{R: z, N: 512 << 20}
	cr := csv.NewReader(limited)
	cr.ReuseRecord = true
	cr.FieldsPerRecord = []int{8, 24, 11}[kind]
	if _, err = cr.Read(); err != nil {
		return errHistory
	}
	var prev, received int64
	for count := 0; ; count++ {
		if count > []int{3000000, 500000, 500000}[kind] {
			return errHistory
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		r, err := cr.Read()
		if err == io.EOF {
			if limited.N == 0 || count == 0 {
				return errHistory
			}
			return nil
		}
		if err != nil {
			return errHistory
		}
		at, a := strconv.ParseInt(r[2], 10, 64)
		seen, b := strconv.ParseInt(r[3], 10, 64)
		if seen < midnight || seen >= midnight+86400e6 || at < prev || seen < received || a != nil || b != nil || at > seen || r[0] != btcVenue || r[1] != "BTC" {
			return errHistory
		}
		prev, received = at, seen
		var invalid bool
		num := func(i int) float64 {
			x, e := strconv.ParseFloat(r[i], 64)
			if e != nil || !(x > 0) || math.IsInf(x, 0) {
				invalid = true
			}
			return x
		}
		switch kind {
		case 0:
			d.trades = append(d.trades, btcTick{at, seen, num(6), num(7)})
		case 1:
			book := marketdata.OrderBookSnapshot{Venue: btcVenue, Symbol: "BTC", Source: btcVenue, Quality: "sampled", Time: at / 1000, AvailableAtMs: seen / 1000, Bids: make([]marketdata.OrderBookLevel, 5), Asks: make([]marketdata.OrderBookLevel, 5)}
			for k := range 5 {
				j := 4 + k*4
				book.Asks[k] = marketdata.OrderBookLevel{Price: num(j), Size: num(j + 1)}
				book.Bids[k] = marketdata.OrderBookLevel{Price: num(j + 2), Size: num(j + 3)}
			}
			for j := 1; j < 5; j++ {
				if book.Bids[j].Price >= book.Bids[j-1].Price || book.Asks[j].Price <= book.Asks[j-1].Price {
					return errHistory
				}
			}
			if book.Bids[0].Price >= book.Asks[0].Price {
				return errHistory
			}
			d.books = append(d.books, btcBook{seen, book})
		case 2:
			d.index = append(d.index, btcTick{at, seen, num(9), 0})
		}
		if invalid {
			return errHistory
		}
	}
}

type HistoricalRequest struct {
	SampledOracle bool               `json:"sampledOracle,omitempty"`
	From          string             `json:"from"`
	Through       string             `json:"through"`
	Date          string             `json:"date"`
	Mode          string             `json:"mode"`
	Source        string             `json:"source"`
	Params        map[string]float64 `json:"params"`
}
type HistoricalRow struct {
	Time       int64   `json:"time"`
	Side       string  `json:"side"`
	Excluded   string  `json:"excluded,omitempty"`
	Exit       string  `json:"exit,omitempty"`
	ExitMs     int64   `json:"exitMs,omitempty"`
	EntryPrice float64 `json:"entryPrice,omitempty"`
	ExitPrice  float64 `json:"exitPrice,omitempty"`
	Levels     int     `json:"levels,omitempty"`
	Funding    float64 `json:"funding"`
	Rate       float64 `json:"rate"`
	Fees       float64 `json:"fees"`
	Net        float64 `json:"net"`
	Candle     float64 `json:"candle"`
}
type HistoricalResult struct {
	Portfolio *PortfolioReport `json:"portfolio,omitempty"`
	Dates     []string         `json:"dates"`
	Days      int              `json:"days"`
	Samples   int              `json:"samples"`
	Rows      []HistoricalRow  `json:"rows"`
	Matched   int              `json:"matched"`
	Net       float64          `json:"net"`
	Candle    float64          `json:"candle"`
	Funding   float64          `json:"funding"`
	Fees      float64          `json:"fees"`
}

// With a receipt cutoff a delayed print cannot alter an earlier script signal.
// Candle baselines instead use complete event-time bars.
func (d btcTape) candles(from, to, cutoff int64) ([]marketdata.Candle, error) {
	i := sort.Search(len(d.trades), func(i int) bool { return d.trades[i].at >= from*1e6 })
	var bars []marketdata.Candle
	for ts := from; ts < to; ts += 900 {
		c := marketdata.Candle{Time: ts}
		for ; i < len(d.trades) && d.trades[i].at < (ts+900)*1e6; i++ {
			x := d.trades[i]
			if cutoff != 0 && x.seen > cutoff*1e6 {
				break
			}
			if c.Open == 0 {
				c.Open = x.price
				c.Low = x.price
			}
			c.High = max(c.High, x.price)
			c.Low = min(c.Low, x.price)
			c.Close = x.price
			c.Volume += x.volume
		}
		if c.Open == 0 {
			return nil, errHistory
		}
		bars = append(bars, c)
	}
	return bars, nil
}

type exitPlan struct {
	stop, target float64
	bars         int
	signal       bool
}

func (q HistoricalRequest) window() (time.Time, time.Time, error) {
	const layout = "2006-01-02T15:04"
	if q.Date != "" {
		if q.From != "" || q.Through != "" {
			return time.Time{}, time.Time{}, errHistory
		}
		q.From, q.Through = q.Date+"T00:00", q.Date+"T23:59"
	}
	a, e := time.Parse(layout, q.From)
	b, f := time.Parse(layout, q.Through)
	if e != nil || f != nil || b.Before(a) || a.Year() < 1970 || b.Year() > 9998 {
		return a, b, errHistory
	}
	return a, b, nil
}

// Index local days once. Missing intervals are coverage gaps, never flat returns.
// An existing but unverifiable recording aborts the comparison.
func (s *Service) RunHistorical(ctx context.Context, q HistoricalRequest) (HistoricalResult, error) {
	out := HistoricalResult{Rows: []HistoricalRow{}, Dates: []string{}}
	a, b, err := q.window()
	if err != nil {
		return out, err
	}
	if q.SampledOracle && q.Mode != "portfolio" {
		return out, errHistory
	}
	var prog *fasedscript.Program
	switch q.Mode {
	case "reference":
		if q.Source != "" || len(q.Params) != 0 {
			return out, errHistory
		}
	case "entries", "strategy", "custom", "portfolio":
		if q.Source == "" {
			return out, errHistory
		}
		_, _, prog, err = s.resolveProgram(ctx, "", q.Source)
		if err != nil {
			return out, errors.New("Invalid strategy")
		}
	default:
		return out, errHistory
	}
	if !s.historyBusy.CompareAndSwap(false, true) {
		return out, errors.New("Historical replay busy")
	}
	defer s.historyBusy.Store(false)
	root := filepath.Join(s.cfg.DataDir, "historical-btc")
	dirs, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return out, errHistory
	}
	first, last := a.Format(time.DateOnly), b.Format(time.DateOnly)
	out.Days = int((b.Unix()/86400)-(a.Unix()/86400)) + 1
	var account portfolio
	if q.Mode == "portfolio" {
		out.Portfolio = &PortfolioReport{Opening: 10000, Cash: 10000, Events: []PortfolioEvent{}}
		account = portfolio{sampledOracle: q.SampledOracle, out: &out, from: a.Unix(), end: b.UnixMicro() + 60e6 - 1}
	}
	for _, dir := range dirs {
		date := dir.Name()
		if date < first || date > last {
			continue
		}
		day, e := time.Parse(time.DateOnly, date)
		if e != nil {
			continue
		}
		if !dir.IsDir() {
			return HistoricalResult{}, errHistory
		}
		tape, e := loadHistorical(ctx, s.cfg.DataDir, date)
		if e != nil {
			return HistoricalResult{}, e
		}
		out.Dates = append(out.Dates, date)
		if out.Portfolio != nil {
			if day.Unix()/86400 != a.Unix()/86400+int64(len(out.Dates)-1) {
				return HistoricalResult{}, errHistory
			}
			e = account.day(ctx, tape, prog, q.Params, day.Unix())
		} else {
			e = tape.runDay(ctx, q, prog, day.Unix(), a.Unix(), b.Unix(), &out)
		}
		if e != nil {
			return HistoricalResult{}, e
		}
	}
	if out.Portfolio != nil && (len(out.Dates) != out.Days || account.lots != 0) {
		return HistoricalResult{}, errHistory
	}
	if err := ctx.Err(); err != nil {
		return HistoricalResult{}, err
	}
	return out, nil
}

func flag(flags []bool, i int) bool { return i >= 0 && i < len(flags) && flags[i] }

func (tape btcTape) runDay(ctx context.Context, q HistoricalRequest, prog *fasedscript.Program, day, from, through int64, out *HistoricalResult) error {
	// Re-evaluate at each decision using only prints received by that close.
	evaluate := func(at int64) (fasedscript.StrategySpec, int, error) {
		prefix, err := tape.candles(day, at, at)
		if err != nil {
			return fasedscript.StrategySpec{}, 0, err
		}
		limited, cancel := context.WithTimeout(ctx, fasedscript.DefaultEvalTimeout)
		defer cancel()
		ev, err := prog.EvalContext(limited, prefix, q.Params)
		spec := ev.Strategy
		if err != nil || ValidateStrategyResult(ev, q.Params) != nil {
			return spec, 0, errors.New("Invalid strategy")
		}
		if q.Mode != "entries" && (spec.TrailingAtrMult != 0 || len(spec.PartialTPs) > 0) {
			return spec, 0, errors.New("Unsupported historical exits")
		}
		return spec, len(prefix) - 1, nil
	}
	for h := 0; h < 24; h += 2 {
		start := day + int64(h*3600+2700)
		if start < from || start > through {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		out.Samples++
		sides := []bool{true, false}
		plan := exitPlan{stop: .5, target: .5, bars: 4}
		if prog != nil {
			spec, i, err := evaluate(start)
			if err != nil {
				return err
			}
			if q.Mode != "custom" {
				if flag(spec.Long, i) {
					sides = []bool{true}
				} else if flag(spec.Short, i) {
					sides = []bool{false}
				} else {
					continue
				}
			}
			if q.Mode != "entries" {
				plan.stop, plan.target = spec.StopLossPct, spec.TakeProfitPct
				if plan.stop == 0 && plan.target == 0 && len(spec.ExitLong) == 0 && len(spec.ExitShort) == 0 && q.Mode == "custom" {
					return errors.New("Missing exit rules")
				}
			}
		}
		bars, err := tape.candles(start-900, start+4500, 0)
		if err != nil {
			return err
		}
		for _, buy := range sides {
			p := plan
			if q.Mode == "strategy" || q.Mode == "custom" {
				for k := 1; k <= 4; k++ {
					spec, i, err := evaluate(start + int64(k)*900)
					if err != nil {
						return err
					}
					if buy && (flag(spec.ExitLong, i) || q.Mode == "strategy" && flag(spec.Short, i)) || !buy && (flag(spec.ExitShort, i) || q.Mode == "strategy" && flag(spec.Long, i)) {
						p.bars, p.signal = k, true
						break
					}
				}
			}
			row := HistoricalRow{Time: start, Side: "short"}
			if buy {
				row.Side = "long"
			}
			trial, excluded := tape.replay(start, buy, p)
			if excluded != "" {
				row.Excluded = excluded
				out.Rows = append(out.Rows, row)
				continue
			}
			closeAt := make([]bool, 5)
			closeAt[p.bars] = true
			_, fills, _ := Simulate(bars, fasedscript.StrategySpec{Long: []bool{buy}, Short: []bool{!buy}, ExitLong: closeAt, ExitShort: closeAt, StopLossPct: p.stop, TakeProfitPct: p.target}, BacktestConfig{Venue: btcVenue, Symbol: "BTC", InitialCapital: btcSize * bars[1].Open, FeeBps: 5, FundingBps8h: 1})
			if len(fills) != 1 || fills[0].Qty != btcSize {
				return errHistory
			}
			row.Candle = fills[0].PnLUSD
			row.Exit, row.ExitMs, row.EntryPrice, row.ExitPrice = trial.reason, trial.end/1000, trial.entryPx, trial.exitPx
			row.Fees, row.Funding, row.Rate, row.Net, row.Levels = trial.fees, trial.carry, trial.rate, trial.net, trial.levels
			out.Matched++
			out.Net += row.Net
			out.Candle += row.Candle
			out.Fees += row.Fees
			out.Funding += row.Funding
			out.Rows = append(out.Rows, row)
		}
	}
	return nil
}
