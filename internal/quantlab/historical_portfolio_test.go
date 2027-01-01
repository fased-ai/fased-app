package quantlab

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
)

const portfolioExample = "strategy({long: close > 0, trailingAtrMult: 0.5, partialTPs: [{pct: 0.08, qtyPct: 50}]});"

func TestHistoricalPortfolioPaper(t *testing.T) {
	root := os.Getenv("FASED_BTC_HISTORY")
	if root == "" {
		t.Skip("requires historical BTC data")
	}
	data := t.TempDir()
	if err := os.Symlink(root, filepath.Join(data, "historical-btc")); err != nil {
		t.Fatal(err)
	}
	svc := Service{cfg: Config{DataDir: data}}
	ctx := t.Context()
	q := HistoricalRequest{Mode: "portfolio", Date: "2026-07-01", Source: portfolioExample}
	for _, side := range []string{"long", "short"} {
		t.Run(side, func(t *testing.T) {
			q.Source = strings.Replace(portfolioExample, "long", side, 1)
			r, err := svc.RunHistorical(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			d, err := loadHistorical(ctx, data, q.Date)
			if err != nil {
				t.Fatal(err)
			}
			events := r.Portfolio.Events
			counts := map[string]int{}
			for _, e := range events {
				counts[e.Kind]++
				if e.WaitUs > 0 {
					counts["wait"]++
				}
				if e.Kind == "funding" && e.Qty == .01 {
					counts["reducedFunding"]++
				}
			}
			t.Logf("events %v net %.8f cash %.8f fees %.8f funding %.8f", counts, r.Net, r.Portfolio.Cash, r.Fees, r.Funding)
			if r.Matched < 2 || counts["trail"] == 0 || counts["partial"] == 0 || counts["reducedFunding"] == 0 {
				t.Fatal("missing coverage")
			}
			checkPortfolioPaper(t, d, r)
		})
	}
	q.Date = ""
	q.From, q.Through = "2026-06-30T23:59", "2026-07-01T00:15"
	if _, err := svc.RunHistorical(ctx, q); err == nil {
		t.Fatal("bridged missing day")
	}
}

func portfolioBook(us int64, size float64) btcBook {
	return btcBook{us, marketdata.OrderBookSnapshot{Time: us / 1000, AvailableAtMs: us / 1000, Asks: []marketdata.OrderBookLevel{{Price: 101, Size: size}}, Bids: []marketdata.OrderBookLevel{{Price: 99, Size: size}}}}
}
func TestHistoricalPortfolioCarry(t *testing.T) {
	const day = int64(86400)
	midnight := (day + 86400) * 1e6
	prog, err := fasedscript.Compile("strategy({short: close > 0, partialTPs: [{pct: 1, qtyPct: 50}]});")
	if err != nil {
		t.Fatal(err)
	}
	r := HistoricalResult{Portfolio: &PortfolioReport{Opening: 10000, Cash: 10000}}
	p := portfolio{out: &r, from: day + 86400 - 900, end: midnight + 60e6 - 1}
	var d btcTape
	for at := day * 1e6; at < midnight; at += 900e6 {
		d.trades = append(d.trades, btcTick{at, at, 100, 1})
	}
	for _, at := range []int64{midnight - 900e6, midnight - 2e6, midnight - 1e6} {
		d.books = append(d.books, portfolioBook(at, 1))
	}
	d.trades = append(d.trades, btcTick{midnight - 2e6, midnight - 2e6, 97, 1}, btcTick{midnight - 1e6, midnight - 1e6, 97, 1})
	d.index = []btcTick{{midnight - 1e6, midnight - 1e6, 100, 1}}
	if err = p.day(t.Context(), d, prog, nil, day); err != nil || p.lots != 1000 || len(r.Portfolio.Events) != 2 {
		t.Fatal(err, r.Portfolio)
	}
	next := btcTape{rates: map[int64]float64{day + 86400: .001}, books: []btcBook{portfolioBook(p.end, 1)}}
	if err = p.day(t.Context(), next, prog, nil, day+86400); err != nil {
		t.Fatal(err)
	}
	e := r.Portfolio.Events
	if len(e) != 4 || e[2].Kind != "funding" || e[2].Change != .001 || e[3].Kind != "end" || e[3].Remaining != 0 || r.Matched != 1 || math.Abs(r.Net-(-.04-.002+.001)) > 1e-9 {
		t.Fatal(e)
	}
}
func TestHistoricalPortfolioDepth(t *testing.T) {
	us := int64(5000e6)
	for _, delay := range []int64{3e6, 3e6 + 1} {
		p := portfolio{out: &HistoricalResult{Portfolio: &PortfolioReport{}}, end: us + 5e6, sign: 1, entry: 101, lots: entryLots}
		d := btcTape{books: []btcBook{portfolioBook(us, .01), portfolioBook(us+delay, .01)}}
		if err := p.fill(d, us, "partial", 1000); err != nil {
			t.Fatal(err)
		}
		err := p.fill(d, us, "target", 1000)
		if delay > 3e6 {
			if err == nil || p.lots != 1000 {
				t.Fatal("reused exhausted book")
			}
		} else if err != nil || p.out.Portfolio.Events[1].WaitUs != delay {
			t.Fatal(err)
		}
		if d.books[0].book.Bids[0].Size != .01 {
			t.Fatal("mutated tape")
		}
	}
}

func checkPortfolioPaper(t *testing.T, d btcTape, r HistoricalResult) {
	t.Helper()
	ctx := t.Context()
	events := r.Portfolio.Events
	now := time.UnixMicro(events[0].At)
	inst := marketdata.Instrument{Venue: btcVenue, Symbol: "BTC", TickSize: 1, LotSize: .00001}
	var book marketdata.OrderBookSnapshot
	s, err := trade.NewService(trade.Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, DepthReader: func(context.Context, string, string) (marketdata.Instrument, marketdata.OrderBookSnapshot, error) {
		return inst, book, nil
	}, PaperInstrument: func(context.Context, string, string) marketdata.Instrument { return inst }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	zero, fee, capital := 0., 5., r.Portfolio.Opening
	if _, err = s.UpdatePaperAccount(ctx, trade.PaperAccountUpdate{InitialCapitalUSD: &capital, TakerFeeBps: &fee, SlippageBps: &zero, FundingRate8hBps: &zero}); err != nil {
		t.Fatal(err)
	}
	for i, e := range events {
		now = time.UnixMicro(e.At)
		if e.Kind == "funding" {
			for _, v := range d.index {
				if v.seen > e.At {
					break
				}
				inst.OraclePrice = v.price
			}
			if inst.OraclePrice != e.Price {
				t.Fatal("index mismatch", e)
			}
			inst.FundingKnown, inst.FundingRate, inst.UpdatedAt = true, d.rates[now.Unix()], now.Unix()
			if _, err = s.MarkPaperPositions(ctx); err != nil {
				t.Fatal(err)
			}
		} else {
			var ok bool
			if book, ok = d.bookAt(e.At); !ok {
				t.Fatal("missing book")
			}
			side := "sell"
			if (e.Side == "long") == (e.Kind == "entry") {
				side = "buy"
			}
			f, err := s.SubmitOrder(ctx, trade.OrderRequest{Venue: btcVenue, Symbol: "BTC", Side: side, Quantity: e.Qty, Strategy: "market", TimeInForce: "ioc", ExecutionMode: "paper", PaperModel: "depth", ReduceOnly: e.Kind != "entry"})
			if err != nil || f.Depth == nil || math.Abs(f.FilledQty-e.Qty) > 1e-9 || math.Abs(f.AvgFillPrice-e.Price) > 1e-6 || f.Depth.Levels != e.Levels {
				t.Fatal(i, e, err, f.AvgFillPrice, f.FilledQty)
			}
		}
		st, err := s.PaperStatement(ctx)
		if err != nil || len(st.Issues) != 0 || st.Calculated != st.Closing || math.Abs(st.Closing-e.Cash) > 0.00001 {
			t.Fatal(i, e, err, st.Closing, st.Calculated, st.Issues)
		}
		if i == len(events)-1 {
			t.Logf("Paper cash %.8f", st.Closing)
		}
	}
}

func TestHistoricalPortfolioOracle(t *testing.T) {
	const ts = int64(3600)
	for _, tt := range []struct {
		age         int64
		sampled, ok bool
	}{{3e6, false, true}, {3e6 + 1, false, false}, {30e6, true, true}, {30e6 + 1, true, false}} {
		d := btcTape{rates: map[int64]float64{ts: 0.001}, index: []btcTick{{seen: ts*1e6 - tt.age, price: 100}, {seen: ts*1e6 + 1, price: 200}}}
		p := portfolio{sampledOracle: tt.sampled, sign: 1, lots: 1000, out: &HistoricalResult{Portfolio: &PortfolioReport{}}}
		err := p.settle(d, ts)
		if (err == nil) != tt.ok {
			t.Fatal(tt, err)
		}
		if err == nil {
			e := p.out.Portfolio.Events[0]
			if e.Price != 100 || e.OracleAgeUs != tt.age || e.Change != -.001 {
				t.Fatal(e)
			}
		} else if len(p.out.Portfolio.Events) > 0 {
			t.Fatal("invented funding")
		}
	}
}

func TestHistoricalPortfolioWeek(t *testing.T) {
	root := os.Getenv("FASED_BTC_WEEK")
	if root == "" {
		t.Skip("requires December BTC history")
	}
	data := t.TempDir()
	if err := os.Symlink(root, filepath.Join(data, "historical-btc")); err != nil {
		t.Fatal(err)
	}
	svc := Service{cfg: Config{DataDir: data}}
	ctx := t.Context()
	for _, side := range []string{"long", "short", "strict"} {
		t.Run(side, func(t *testing.T) {
			q := HistoricalRequest{Mode: "portfolio", SampledOracle: true, From: "2026-12-03T00:00", Through: "2026-12-04T23:59", Source: strings.Replace(strings.Replace(portfolioExample, "long", side, 1), "0.5,", "2,", 1)}
			days := 2
			if side == "strict" {
				// Daily UTC control plus two specific boundaries with sub-3s samples.
				// This is an accounting fixture, not a strategy performance estimate.
				days = 7
				q.SampledOracle = false
				q.Through = "2026-12-09T23:59"
				q.Source = "strategy({long: time % 86400 == 0 || time == 1796272200 || time == 1796373000, exitLong: time % 3600 >= 1800, partialTPs: [{pct: 0.08, qtyPct: 50}]});"
			}
			r, err := svc.RunHistorical(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Dates) != days || r.Days != days || r.Matched == 0 || r.Samples != days*96-1 {
				t.Fatal("coverage")
			}
			counts := map[string]int{}
			for _, e := range r.Portfolio.Events {
				counts[e.Kind]++
				if e.Kind == "funding" && e.At%86400e6 == 0 {
					t.Logf("midnight %+v", e)
					if e.OracleAgeUs != 4159257 || e.Remaining != 0.01 || e.Rate != .0000125 || e.Price != 52853 {
						t.Fatal("midnight carry", e)
					}
					counts["midnight"]++
				}
			}
			t.Logf("%v closed %d skipped %d cash %.8f fees %.8f funding %.8f", counts, r.Matched, r.Portfolio.Skipped, r.Portfolio.Cash, r.Fees, r.Funding)
			if side != "strict" && (counts["midnight"] != 1 || counts["partial"] == 0 || counts["trail"] == 0) {
				t.Fatal("missing overnight coverage")
			}
			if side == "strict" && (counts["funding"] != 2 || counts["entry"] != 9) {
				t.Fatal("missing strict coverage", counts)
			}
			tape := btcTape{rates: map[int64]float64{}}
			for _, date := range r.Dates {
				d, err := loadHistorical(ctx, data, date)
				if err != nil {
					t.Fatal(err)
				}
				tape.books = append(tape.books, d.books...)
				tape.index = append(tape.index, d.index...)
				for at, rate := range d.rates {
					tape.rates[at] = rate
				}
			}
			checkPortfolioPaper(t, tape, r)
		})
	}
}
