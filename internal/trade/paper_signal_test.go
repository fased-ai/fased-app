package trade

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPaperSignalCommitAndRecovery(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 11, 26, 13, 0, 0, 0, time.UTC)
	price := 100.
	journal := map[string]bool{}
	fail := true
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now },
		MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
			return []marketdata.Candle{{Time: now.Unix() - 60, Open: price, High: price, Low: price, Close: price, Volume: 100}}, nil
		},
		OnPaperPositionClosed: func(_ context.Context, p PaperPosition, _ float64, why string) error {
			if fail {
				return errors.New("simulated Journal interruption")
			}
			if journal[p.ID] || why != "Paper signal run" {
				t.Error("bad handoff", why)
			}
			journal[p.ID] = true
			return nil
		}}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	enter := func() string {
		t.Helper()
		if _, err := s.SubmitOrder(ctx, OrderRequest{AccountID: "paper", ExecutionMode: "paper", Venue: "hyperliquid", Symbol: "BTC", Strategy: StrategyMarket, Side: SideBuy, Quantity: 1}); err != nil {
			t.Fatal(err)
		}
		p, err := s.store.openPaperPositions(ctx)
		if err != nil || len(p) != 1 {
			t.Fatal(err, len(p))
		}
		return p[0].ID
	}
	r := PaperExitRule{RunID: "run", PositionID: enter(), MaxUSD: 101, MinConfidence: .75}
	sig := PaperSignal{Node: "n", Direction: "negative", Confidence: .8, Expires: now.Unix() + 180, Citations: []PaperCitation{{"src", "id", now.Unix()}}}
	pin := func(f func(context.Context, PaperSignal) error) error { return f(ctx, sig) }
	preview, err := s.ReviewSignalExit(ctx, "task", r, pin)
	if err != nil || preview.Review == "" || preview.FillID != "" {
		t.Fatal("preview", err)
	}
	r.Review = preview.Review
	reject := func(in PaperExitRule) {
		t.Helper()
		if _, err := s.ReviewSignalExit(ctx, "task", in, pin); err == nil {
			t.Fatal("unexpected rule acceptance")
		}
	}
	changed := r
	changed.MaxUSD = 1
	reject(changed)
	changed.MaxUSD = 120
	reject(changed)
	sig.Direction = "positive"
	reject(r)
	sig.Direction = "negative"
	sig.Confidence = .7
	reject(r)
	sig.Confidence = .8
	sig.Expires -= 180
	reject(r)
	sig.Expires += 180
	price = 99
	reject(r)
	price = 100
	cancelled, cancel := context.WithCancel(ctx)
	if _, err = s.ReviewSignalExit(cancelled, "task", r, func(fn func(context.Context, PaperSignal) error) error { cancel(); return fn(cancelled, sig) }); err == nil {
		t.Fatal("cancelled commit")
	}
	before, err := s.store.getPaperAccount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, fault := range []string{"ABORT,'interrupted'", "IGNORE"} {
		if _, err = s.store.db.ExecContext(ctx, "CREATE TRIGGER interrupt BEFORE INSERT ON paper_signal_exits BEGIN SELECT RAISE("+fault+"); END"); err != nil {
			t.Fatal(err)
		}
		reject(r)
		if _, err = s.store.db.ExecContext(ctx, "DROP TRIGGER interrupt"); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if a, e := s.store.getPaperAccount(ctx); e != nil || a.CashUSD != before.CashUSD || a.TotalFeesUSD != before.TotalFeesUSD || a.RealizedPnLUSD != before.RealizedPnLUSD {
		t.Fatal("unreceipted Paper exit", a, e)
	}
	check := func(positions, fills int) {
		p, err := s.store.openPaperPositions(ctx)
		if err != nil || len(p) != positions {
			t.Fatal("positions", len(p), err)
		}
		rows, err := s.store.listPaperFills(ctx, 10)
		if err != nil || len(rows) != fills {
			t.Fatal("fills", len(rows), err)
		}
	}
	check(1, 1)
	committed, err := s.ReviewSignalExit(ctx, "task", r, pin)
	if err != nil || committed.FillID == "" || !committed.Pending || len(journal) != 0 {
		t.Fatal("pending handoff", err)
	}
	check(0, 2)
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	fail = false
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.RecoverPendingFills(ctx); err != nil {
			t.Fatal(err)
		}
		got, err := s.ReviewSignalExit(ctx, "task", r, nil)
		if err != nil || got.FillID != committed.FillID || got.Pending || !journal[r.PositionID] {
			t.Fatal("retry", got, err)
		}
		check(0, 2)
	}
	r.RunID = "another"
	r.PositionID = enter()
	r.Review = ""
	reject(r)
	check(1, 3)
}
