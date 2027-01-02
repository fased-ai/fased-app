package marketdata

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRecorderRetryIdentity(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ms := time.Now().UTC().UnixMilli()
	tr := RecordedTrade{Venue: VenueHyperliquid, Symbol: "BTC", TimeMs: ms, Price: 100, Size: 1, TradeID: "0"}
	liq := LiquidationEvent{Venue: tr.Venue, Symbol: tr.Symbol, Time: ms, Side: "long", Price: 100, Size: 1}
	trades := []RecordedTrade{tr, tr}
	liqs := []LiquidationEvent{liq, liq}
	// Lose the first completion after the partition committed. Both distinct
	// observations at the same millisecond must survive exactly once.
	for range 2 {
		s.store.prepareRecordingBatch(trades, liqs)
		if err := s.store.InsertRecordedTrades(ctx, trades); err != nil {
			t.Fatal(err)
		}
		if err := s.store.InsertRecordedLiquidations(ctx, liqs); err != nil {
			t.Fatal(err)
		}
	}
	status, err := s.RecorderStatus(ctx)
	if err != nil || status.TotalTrades != 2 || status.TotalLiquidations != 2 {
		t.Fatalf("trades=%d liquidations=%d err=%v", status.TotalTrades, status.TotalLiquidations, err)
	}
}

func TestRecorderSQLiteFullRetry(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ms := time.Now().UTC().UnixMilli()
	h, err := s.store.borrowRecorderPartitionDB(recorderDayKeyForUnixSec(ms/1000), true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.store.releasePartitionDB(h)
	var pages int
	if err = h.db.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	limit := func(n int) {
		t.Helper()
		var got int
		if err := h.db.QueryRow("PRAGMA max_page_count=" + strconv.Itoa(n)).Scan(&got); err != nil || got != n {
			t.Fatalf("limit %d: %v", got, err)
		}
	}
	limit(pages)
	tr := RecordedTrade{Venue: VenueHyperliquid, Symbol: "BTC", TimeMs: ms, Price: 100, Size: 1, TradeID: "first"}
	rows := []RecordedTrade{tr, tr}
	rows[1].TradeID = strings.Repeat("x", 65536)
	var lost int
	flush := func() error {
		var err error
		rows, err = flushRecording(ctx, rows, maxPendingRecTrades, s.store.InsertRecordedTrades, func(batch []RecordedTrade, _ string) { lost += len(batch) })
		return err
	}
	var code interface{ Code() int }
	if err = flush(); !errors.As(err, &code) || code.Code() != 13 || len(rows) != 2 || lost != 2 {
		t.Fatalf("expected SQLITE_FULL with two retained ticks: %v", err)
	}
	count := func(want int) {
		t.Helper()
		var n int
		if err := h.db.QueryRow("SELECT count(*) FROM rec_trades").Scan(&n); err != nil || n != want {
			t.Fatalf("rows=%d want %d err=%v", n, want, err)
		}
	}
	count(0)
	limit(pages + 256)
	if err = flush(); err != nil || len(rows) != 0 {
		t.Fatalf("retry: %v", err)
	}
	count(2)
}

func TestRecorderLiquidationWriteEvidence(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ms := time.Now().UTC().UnixMilli()
	liq := LiquidationEvent{ID: "confirmed", Venue: VenueHyperliquid, Symbol: "BTC", Time: ms, Side: "long", Price: 100, Size: 1}
	write := func() error { return s.store.InsertRecordedLiquidations(ctx, []LiquidationEvent{liq}) }
	for range 2 {
		if err := write(); err != nil {
			t.Fatal(err)
		}
	}
	liq.Size = 2
	other := liq
	other.ID = "independent"
	if err := s.store.InsertRecordedLiquidations(ctx, []LiquidationEvent{liq, other}); err != errConflictingLiquidation {
		t.Fatalf("expected conflict: %v", err)
	}
	gaps, err := s.store.recorderGaps(ctx, 10)
	if err != nil || len(gaps) != 1 || gaps[0].Stream != "liquidation" || gaps[0].Symbol != "BTC" || gaps[0].First != ms/1000 {
		t.Fatalf("gaps=%v err=%v", gaps, err)
	}
	h, err := s.store.borrowRecorderPartitionDB(recorderDayKeyForUnixSec(ms/1000), true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.store.releasePartitionDB(h)
	var count int
	if err = h.db.QueryRow("SELECT count(*) FROM rec_liquidations WHERE (id='confirmed' AND size=1) OR (id='independent' AND size=2)").Scan(&count); err != nil || count != 2 {
		t.Fatalf("preserved=%d err=%v", count, err)
	}
	if _, err = h.db.Exec("CREATE TRIGGER skipped BEFORE INSERT ON rec_liquidations BEGIN SELECT RAISE(IGNORE); END"); err != nil {
		t.Fatal(err)
	}
	liq.ID = "skipped"
	if write() == nil {
		t.Error("accepted skipped liquidation")
	}
}
