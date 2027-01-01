package trade

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
)

// Opt-in historical backtest. The files are public market history, never
// pulled during tests or copied into the user's recorder. See RUNBOOKS.
const btcVenue = "hyperliquid"
const btcSize = .1

type btcTick struct {
	at, seen int64
	price    float64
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

func readBTCTape(t *testing.T, dir string, start int64, pins [4]string) btcTape {
	day := btcTape{rates: map[int64]float64{}}
	for i, name := range []string{"trades.gz", "book_snapshot_5.gz", "derivative_ticker.gz", "funding.json"} {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		h := sha256.New()
		if _, err = io.Copy(h, f); err != nil || fmt.Sprintf("%x", h.Sum(nil)) != pins[i] {
			t.Fatalf("wrong archive %s", name)
		}
		if _, err = f.Seek(0, 0); err != nil {
			t.Fatal(err)
		}
		number := func(v string) float64 {
			n, err := strconv.ParseFloat(v, 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				t.Fatalf("invalid %s value", name)
			}
			return n
		}
		if name == "funding.json" {
			var rows []struct {
				Coin, FundingRate string
				Time              int64
			}
			if err = json.NewDecoder(f).Decode(&rows); err != nil || len(rows) != 24 {
				t.Fatal("incomplete funding history")
			}
			for j, r := range rows {
				hour := start + int64(j)*3600
				if r.Coin != "BTC" || r.Time/1000 != hour {
					t.Fatal("wrong funding interval")
				}
				day.rates[hour] = number(r.FundingRate)
			}
			continue
		}
		gz, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		defer gz.Close()
		reader := csv.NewReader(gz)
		reader.ReuseRecord = true
		reader.FieldsPerRecord = []int{8, 24, 11}[i]
		if _, err = reader.Read(); err != nil {
			t.Fatal(err)
		}
		var prev, seen int64
		for {
			r, err := reader.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			a, errA := strconv.ParseInt(r[2], 10, 64)
			b, errB := strconv.ParseInt(r[3], 10, 64)
			if errA != nil || errB != nil || r[0] != btcVenue || r[1] != "BTC" || a < prev || b < seen || a > b || b/1e6 < start || b/1e6 >= start+86400 {
				t.Fatalf("invalid timeline %s %d %d", name, a, b)
			}
			prev, seen = a, b
			switch i {
			case 0:
				day.trades = append(day.trades, btcTick{a, b, number(r[6])})
			case 1:
				bk := marketdata.OrderBookSnapshot{Venue: btcVenue, Symbol: "BTC", Source: btcVenue, Quality: "sampled", Time: a / 1000, AvailableAtMs: b / 1000}
				for j := 4; j < 24; j += 4 {
					bk.Asks = append(bk.Asks, marketdata.OrderBookLevel{Price: number(r[j]), Size: number(r[j+1])})
					bk.Bids = append(bk.Bids, marketdata.OrderBookLevel{Price: number(r[j+2]), Size: number(r[j+3])})
				}
				day.books = append(day.books, btcBook{b, bk})
			case 2:
				day.index = append(day.index, btcTick{a, b, number(r[9])})
			}
		}
	}
	return day
}

// Independent visible-depth walk. Never fill missing size at the last price.
func btcSweep(levels []marketdata.OrderBookLevel) (float64, int) {
	const lots = int(btcSize * 1e5)
	left, cost := lots, 0. // 0.1 BTC in 0.00001 BTC lots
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

func (d btcTape) bars(t *testing.T, entry int64) []marketdata.Candle {
	var bars []marketdata.Candle
	for s := entry - 900; s <= entry+3600; s += 900 {
		i := sort.Search(len(d.trades), func(i int) bool { return d.trades[i].at >= s*1e6 })
		c := marketdata.Candle{Time: s}
		for ; i < len(d.trades) && d.trades[i].at < (s+900)*1e6; i++ {
			p := d.trades[i].price
			if c.Open == 0 {
				c.Open = p
				c.Low = p
			}
			c.High = max(c.High, p)
			c.Low = min(c.Low, p)
			c.Close = p
		}
		if c.Open == 0 {
			t.Fatal("empty candle")
		}
		bars = append(bars, c)
	}
	return bars
}

type btcTrial struct {
	start, end                                       int64 // microseconds
	entry                                            marketdata.OrderBookSnapshot
	buy                                              bool
	entryPx, exitPx, rate, indexPx, net, carry, fees float64
	levels                                           int
	reason                                           string
}

func (d btcTape) replay(start int64, buy bool) (btcTrial, string) {
	r := btcTrial{start: start * 1e6, end: (start + 3600) * 1e6, buy: buy, reason: "timeout"}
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
		if math.Abs(move) >= .005*r.entryPx {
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

func (r btcTrial) paper(t *testing.T, tape btcTape) float64 {
	t.Helper()
	ctx := t.Context()
	now, book := time.UnixMicro(r.start), r.entry
	inst := marketdata.Instrument{Venue: btcVenue, Symbol: "BTC", TickSize: 1, LotSize: .00001}
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now },
		DepthReader: func(context.Context, string, string) (marketdata.Instrument, marketdata.OrderBookSnapshot, error) {
			return inst, book, nil
		},
		PaperInstrument: func(context.Context, string, string) marketdata.Instrument { return inst },
		LiveExecutor: func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
			t.Fatal("unexpected live execution")
			return LiveExecReceipt{}, nil
		}}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	zero, fee := 0., 5.
	if _, err = s.UpdatePaperAccount(ctx, PaperAccountUpdate{TakerFeeBps: &fee, SlippageBps: &zero, FundingRate8hBps: &zero}); err != nil {
		t.Fatal(err)
	}
	order := func(buy, reduce bool, want float64) OrderPlan {
		t.Helper()
		side := "sell"
		if buy {
			side = "buy"
		}
		p, err := s.SubmitOrder(ctx, OrderRequest{Venue: btcVenue, Symbol: "BTC", Side: side, Quantity: btcSize, Strategy: "market", TimeInForce: "ioc", ExecutionMode: "paper", PaperModel: "depth", ReduceOnly: reduce})
		if err != nil || p.Depth == nil || p.FilledQty != btcSize || math.Abs(p.AvgFillPrice-want) > 1e-6 {
			t.Fatalf("depth qty=%g price=%g want=%g err=%v", p.FilledQty, p.AvgFillPrice, want, err)
		}
		return p
	}
	entry := order(r.buy, false, r.entryPx)
	// Check the exit independently against the actual Paper fill and the
	// received stream. A delayed pre-entry trade cannot trigger a new position.
	deadline := r.start + 3600e6
	exitAt, reason := deadline, "timeout"
	for _, tick := range tape.trades {
		if tick.seen >= deadline {
			break
		}
		if tick.at < r.start {
			continue
		}
		high := tick.price >= entry.AvgFillPrice*1.005
		low := tick.price <= entry.AvgFillPrice*.995
		if !high && !low {
			continue
		}
		exitAt, reason = tick.seen, "stop"
		if high == r.buy {
			reason = "target"
		}
		break
	}
	if exitAt != r.end || reason != r.reason {
		t.Fatalf("Paper trigger %s at %d vs replay %s at %d", reason, exitAt, r.reason, r.end)
	}
	if r.indexPx != 0 {
		now = now.UTC().Truncate(time.Hour).Add(time.Hour)
		inst.FundingKnown, inst.FundingRate, inst.OraclePrice, inst.UpdatedAt = true, r.rate, r.indexPx, now.Unix()
		if _, err = s.MarkPaperPositions(ctx); err != nil {
			t.Fatal(err)
		}
	}
	now = time.UnixMicro(exitAt)
	book, ok := tape.bookAt(exitAt)
	if !ok {
		t.Fatal("no observable exit depth")
	}
	if entry.Depth.Levels+order(!r.buy, true, r.exitPx).Depth.Levels != r.levels {
		t.Fatal("depth level count mismatch")
	}
	st, err := s.PaperStatement(ctx)
	if err != nil || len(st.Issues) != 0 || st.Calculated != st.Closing {
		t.Fatalf("unbalanced ledger %+v %v", st, err)
	}
	var paid, fees float64
	var opens, closes, payments int
	for _, m := range st.Rows {
		switch m.Kind {
		case "funding":
			paid -= m.Cash
			payments++
		case "open":
			opens++
			fees += m.Fee
		case "close":
			closes++
			fees += m.Fee
		default:
			t.Fatalf("unexpected movement %s", m.Kind)
		}
	}
	net := st.Closing - st.Opening
	if opens != 1 || closes != 1 || payments != 1 || math.Abs(paid-r.carry) > 1e-6 || math.Abs(fees-r.fees) > 1.1e-6 || math.Abs(net-r.net) > 3e-6 {
		t.Fatalf("historical %g vs Paper %g, fees %g/%g funding %g/%g", r.net, net, r.fees, fees, r.carry, paid)
	}
	return net
}

func TestHistoricalBTCComparison(t *testing.T) {
	root := os.Getenv("FASED_BTC_HISTORY")
	if root == "" {
		t.Skip("requires pinned public market history")
	}
	for _, sample := range []struct {
		date string
		pins [4]string
	}{
		{"2026-07-01", [4]string{"4bab18c838df764be0d8892f77b419d2f1eff13a875cefce0740b276b2081173", "8929e11a5b45376d9badc73575defc5ab27dba7ca76caa2766d0e9ab5400bd9c", "f89ed468483b8dcfe561b8bfc7259ab72db196a7aba6b50aaaf1c293540c2afe", "44d74323a1eda97f7b50eb7275a5579d3153577e5cc64ab2cabeca57ae1d051e"}},
		{"2026-06-01", [4]string{"67008343c092c9b431f2daecdc3e4f40f2307d851bf3fe5f765d88d23f1c81a2", "019fcf53b036549175c881e1dca4683ddf0c458bc14dc503f4f4ce0a1079d18c", "a92d682ccb7b0c1ce9989cb59aee46e3cb4b7b677db2ec57c51c3baff18c6bb4", "7e8c8e66742134535f4f9474151c33000f69133eba9ad2ac95041d073118f6e1"}},
	} {
		t.Run(sample.date, func(t *testing.T) {
			date, err := time.Parse("2006-01-02", sample.date)
			if err != nil {
				t.Fatal(err)
			}
			day := readBTCTape(t, filepath.Join(root, sample.date), date.Unix(), sample.pins)
			for _, buy := range []bool{true, false} {
				var candle, ordered, paper, carry, absErr float64
				var swept, settled, complete int
				outcomes := map[string]int{}
				for h := 0; h < 24; h += 2 {
					start := date.Unix() + int64(h*3600+2700)
					r, reason := day.replay(start, buy)
					if reason != "" {
						outcomes[reason]++
						t.Logf("hour=%d buy=%t excluded: %s", h, buy, reason)
						continue
					}
					bars := day.bars(t, start)
					exit := []bool{false, false, false, false, true}
					_, fills, _ := quantlab.Simulate(bars, fasedscript.StrategySpec{Long: []bool{buy}, Short: []bool{!buy}, ExitLong: exit, ExitShort: exit, StopLossPct: .5, TakeProfitPct: .5}, quantlab.BacktestConfig{Venue: btcVenue, Symbol: "BTC", FeeBps: 5, FundingBps8h: 1, InitialCapital: btcSize * bars[1].Open})
					if len(fills) != 1 || fills[0].Qty != btcSize || fills[0].EntryTime != start || fills[0].ExitTime > start+3600 {
						t.Fatalf("candle exposure %+v", fills)
					}
					actual := r.paper(t, day)
					t.Logf("%02d:45 buy=%t candle=%s %.4f ordered=%s %.6f Paper=%.6f levels=%d funding=%.6f", h, buy, fills[0].ExitReason, fills[0].PnLUSD, r.reason, r.net, actual, r.levels, r.carry)
					if r.levels > 2 {
						swept++
					}
					if r.indexPx != 0 {
						settled++
					}
					complete++
					outcomes[r.reason]++
					candle += fills[0].PnLUSD
					ordered += r.net
					paper += actual
					carry += r.carry
					absErr += math.Abs(fills[0].PnLUSD - actual)
				}
				// Pin coverage as well as P&L. Dropping hard cases must fail.
				want := 8
				if sample.date == "2026-07-01" {
					want = 12
					if buy {
						want--
					}
				}
				if complete != want || complete != settled {
					t.Fatalf("expected %d settled trials, got %d complete, %d settled", want, complete, settled)
				}
				t.Logf("TOTAL %s buy=%t n=%d candle=%.4f ordered=%.6f Paper=%.6f funding=%.6f meanAbsDelta=%.4f swept=%d settled=%d %v", sample.date, buy, complete, candle, ordered, paper, carry, absErr/float64(complete), swept, settled, outcomes)
			}
		})
	}
}

func TestHistoricalBTCBoundaries(t *testing.T) {
	const start int64 = 1782866700
	b := marketdata.OrderBookSnapshot{Time: start*1000 - 10, AvailableAtMs: start*1000 - 5, Asks: []marketdata.OrderBookLevel{{Price: 100, Size: .1}}, Bids: []marketdata.OrderBookLevel{{Price: 99, Size: .1}}}
	d := btcTape{books: []btcBook{{start*1e6 - 5000, b}, {start*1e6 + 1, marketdata.OrderBookSnapshot{}}}}
	if got, ok := d.bookAt(start * 1e6); !ok || got.Time != b.Time {
		t.Fatal("future depth selected")
	}
	d.books = d.books[:1]
	if _, ok := d.bookAt((start + 4) * 1e6); ok {
		t.Fatal("stale depth accepted")
	}
	if _, n := btcSweep([]marketdata.OrderBookLevel{{Price: 100, Size: .09999}}); n != 0 {
		t.Fatal("invented missing lot")
	}
	d.books = append(d.books, btcBook{(start + 3600) * 1e6, marketdata.OrderBookSnapshot{Time: (start + 3600) * 1000, AvailableAtMs: (start + 3600) * 1000, Bids: b.Bids}})
	d.trades = []btcTick{{start*1e6 + 1, (start+3600)*1e6 + 1, 90}}
	if _, reason := d.replay(start, true); reason != "missing settlement" {
		t.Fatalf("late tick or unknown funding accepted: %q", reason)
	}
}
