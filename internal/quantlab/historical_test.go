package quantlab

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestHistoricalExitClock(t *testing.T) {
	const start = 3600
	book := func(at int64) btcBook {
		return btcBook{at, marketdata.OrderBookSnapshot{Time: at / 1000, AvailableAtMs: at / 1000, Asks: []marketdata.OrderBookLevel{{Price: 101, Size: 1}}, Bids: []marketdata.OrderBookLevel{{Price: 100, Size: 1}}}}
	}
	at := int64((start + 900) * 1e6)
	tape := btcTape{books: []btcBook{book(start * 1e6), book(at - 1000)}, trades: []btcTick{{at - 3000, at, 98, 1}}}
	for _, c := range []struct {
		delay  int64
		buy    bool
		reason string
	}{{0, true, "signal"}, {-1, true, "stop"}, {-1, false, "target"}} {
		tape.trades[0].seen = at + c.delay
		trial, why := tape.replay(start, c.buy, exitPlan{1, 1, 1, true})
		if why != "" || trial.reason != c.reason || trial.end != at+c.delay {
			t.Fatal(why, trial.reason, trial.end)
		}
	}
}

func TestHistoricalExitPaper(t *testing.T) {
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
	q := HistoricalRequest{From: "2026-07-01T00:45", Through: "2026-07-01T00:45", Mode: "custom", Source: "strategy({exitLong: close > 0, exitShort: close > 0});"}
	result, err := svc.RunHistorical(ctx, q)
	if err != nil || result.Matched != 2 || len(result.Rows) != 2 || result.Samples != 1 {
		t.Fatal(err, result)
	}
	tape, err := loadHistorical(ctx, data, "2026-07-01")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range result.Rows {
		if row.Exit != "signal" || row.ExitMs != (row.Time+900)*1000 {
			t.Fatal(row)
		}
		checkPaper(t, tape, row)
	}
	t.Logf("custom net %.8f candle %.8f", result.Net, result.Candle)
	q.Mode = "strategy"
	q.Source = "strategy({short: close > 0, exitShort: close > 0});"
	editor, err := svc.RunHistorical(ctx, q)
	if err != nil || len(editor.Rows) != 1 || editor.Rows[0] != result.Rows[1] {
		t.Fatal(err, editor)
	}
	q.Source = "strategy({long: close > 0, trailingAtrMult: 2});"
	if _, err := svc.RunHistorical(ctx, q); err == nil {
		t.Fatal("unsupported exit ignored")
	}
}

// Use a disposable Paper ledger, the same observable books and the actual
// funding boundary. No access to the owner's trading service or database.
func checkPaper(t *testing.T, tape btcTape, row HistoricalRow) {
	t.Helper()
	ctx := t.Context()
	now := time.Unix(row.Time, 0)
	book, ok := tape.bookAt(now.UnixMicro())
	if !ok {
		t.Fatal("entry")
	}
	inst := marketdata.Instrument{Venue: btcVenue, Symbol: "BTC", TickSize: 1, LotSize: .00001}
	s, err := trade.NewService(trade.Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, DepthReader: func(context.Context, string, string) (marketdata.Instrument, marketdata.OrderBookSnapshot, error) {
		return inst, book, nil
	}, PaperInstrument: func(context.Context, string, string) marketdata.Instrument { return inst }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	zero, fee := 0., 5.
	if _, err := s.UpdatePaperAccount(ctx, trade.PaperAccountUpdate{TakerFeeBps: &fee, SlippageBps: &zero, FundingRate8hBps: &zero}); err != nil {
		t.Fatal(err)
	}
	order := func(reduce bool, want float64) int {
		side := "sell"
		if (row.Side == "long") != reduce {
			side = "buy"
		}
		p, err := s.SubmitOrder(ctx, trade.OrderRequest{Venue: btcVenue, Symbol: "BTC", Side: side, Quantity: .1, Strategy: "market", TimeInForce: "ioc", ExecutionMode: "paper", PaperModel: "depth", ReduceOnly: reduce})
		if err != nil || p.Depth == nil || p.FilledQty != .1 || math.Abs(p.AvgFillPrice-want) > 1e-6 {
			t.Fatal(err, p.AvgFillPrice, want)
		}
		return p.Depth.Levels
	}
	levels := order(false, row.EntryPrice)
	now = now.UTC().Truncate(time.Hour).Add(time.Hour)
	for _, v := range tape.index {
		if v.seen > now.UnixMicro() {
			break
		}
		inst.OraclePrice = v.price
	}
	inst.FundingKnown, inst.FundingRate, inst.UpdatedAt = true, tape.rates[now.Unix()], now.Unix()
	if _, err := s.MarkPaperPositions(ctx); err != nil {
		t.Fatal(err)
	}
	book, ok = tape.bookAt(now.UnixMicro())
	if !ok || levels+order(true, row.ExitPrice) != row.Levels {
		t.Fatal("exit depth")
	}
	st, err := s.PaperStatement(ctx)
	if err != nil || len(st.Issues) != 0 || st.Calculated != st.Closing || math.Abs(st.Closing-st.Opening-row.Net) > 3e-6 {
		t.Fatal("statement mismatch", err, row.Net, st.Closing-st.Opening)
	}
	var paid, fees float64
	for _, m := range st.Rows {
		if m.Kind == "funding" {
			paid -= m.Cash
		}
		fees += m.Fee
	}
	if math.Abs(row.Funding-paid) > 1e-6 || math.Abs(row.Fees-fees) > 1.1e-6 {
		t.Fatal("cost mismatch")
	}
	t.Logf("%s net %.8f Paper %.8f", row.Side, row.Net, st.Closing-st.Opening)
}

func TestLocalHistoricalDay(t *testing.T) {
	root := t.TempDir()
	day := time.Date(2025, 3, 14, 0, 0, 0, 0, time.UTC)
	dir := filepath.Join(root, "historical-btc", day.Format(time.DateOnly))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var pins []string
	write := func(name string, raw []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
		pins = append(pins, fmt.Sprintf("%x", sha256.Sum256(raw)))
	}
	for i, name := range []string{"trades.gz", "book_snapshot_5.gz", "derivative_ticker.gz"} {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		fmt.Fprintln(z, strings.Repeat("column,", []int{7, 23, 10}[i])+"last")
		for sec := 0; sec < 86400; sec += 900 {
			at := day.Add(time.Duration(sec) * time.Second).UnixMicro()
			fmt.Fprintf(z, "hyperliquid,BTC,%d,%d,", at, at)
			fmt.Fprintln(z, []string{"id,buy,100,1", "101,1,99,1,102,1,98,1,103,1,97,1,104,1,96,1,105,1,95,1", "1,1,1,1,1,100,1"}[i])
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		write(name, b.Bytes())
	}
	var rates []map[string]any
	for h := 0; h < 24; h++ {
		rates = append(rates, map[string]any{"coin": "BTC", "time": day.Add(time.Duration(h) * time.Hour).UnixMilli(), "fundingRate": "0"})
	}
	raw, _ := json.Marshal(rates)
	write("funding.json", raw)
	manifest, _ := json.Marshal(pins)
	write("sha256.json", manifest)
	s := Service{cfg: Config{DataDir: root}}
	q := HistoricalRequest{Mode: "custom", From: "2025-03-13T11:00", Through: "2025-03-14T00:45", Source: "strategy({exitLong: close > 0, exitShort: close > 0});"}
	r, err := s.RunHistorical(t.Context(), q)
	if err != nil || r.Days != 2 || len(r.Dates) != 1 || r.Matched != 2 || r.Rows[0].Exit != "signal" {
		t.Fatal(err, r)
	}
	write("funding.json", []byte("[]"))
	if _, err := s.RunHistorical(t.Context(), q); err == nil {
		t.Fatal("changed file accepted")
	}
	q.From, q.Through = "2025-03-13T00:00", "2025-03-13T23:59"
	if r, err := s.RunHistorical(t.Context(), q); err != nil || len(r.Dates) != 0 || len(r.Rows) != 0 || r.Days != 1 {
		t.Fatal(err, r)
	}
}
