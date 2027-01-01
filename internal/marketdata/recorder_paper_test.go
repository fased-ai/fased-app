package marketdata_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	md "github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/trade"
)

// Model free space at the optional history admission boundary. All SQLite
// transactions, including the independent Paper fill, use real temporary files.
func TestRecorderRolloverPaperReserve(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	dir := t.TempDir()
	now := time.Date(2026, 12, 9, 0, 0, 5, 0, time.UTC)
	clock := func() time.Time { return now }
	var pressure atomic.Bool
	var refused atomic.Uint64
	const headroom = 512 << 10
	s, err := md.NewService(md.Config{FixtureMode: true, DataDir: dir, Now: clock, CanWriteHistory: func(n uint64) bool {
		if pressure.Load() && n > headroom {
			refused.Store(n)
			return false
		}
		return true
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cfg := md.RecorderConfig{Enabled: true, RecordTrades: true, RetentionDays: 1, Symbols: []md.RecorderTarget{{Venue: md.VenueHyperliquid, Symbol: "BTC"}}}
	flush := func(id string, at time.Time) {
		t.Helper()
		if _, err := s.UpdateRecorderConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		s.Publish(md.Event{Type: "trade", Venue: md.VenueHyperliquid, Symbol: "BTC", Payload: []md.TradeTick{{ID: id, Time: at.UnixMilli(), Size: 1, Price: 100}}})
		s.StopRecorder()
	}
	old := now.Add(-48 * time.Hour)
	flush("seed", old)
	path := filepath.Join(dir, "marketdata", "recorder_"+old.Format("2006_01_02")+".sqlite")
	ready, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func(release <-chan struct{}) {
		done <- s.WithPartitionInspection(ctx, path, func() error {
			db, e := sqliteutil.Open(path, sqliteutil.OpenOptions{ReadOnly: true})
			if e != nil {
				return e
			}
			defer db.Close()
			tx, e := db.BeginTx(ctx, nil)
			if e != nil {
				return e
			}
			defer tx.Rollback()
			check := func() error {
				var rows int
				if e := tx.QueryRowContext(ctx, "SELECT count(*) FROM rec_trades").Scan(&rows); e != nil {
					return e
				}
				if rows != 1 {
					return fmt.Errorf("snapshot changed: %d", rows)
				}
				return nil
			}
			if e = check(); e != nil {
				return e
			}
			close(ready)
			select {
			case <-release:
				return check()
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}(release)
	select {
	case e := <-done:
		t.Fatalf("reader failed: %v", e)
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer func() {
		if release != nil {
			close(release)
			<-done
		}
	}()
	flush("behind-reader", old.Add(time.Second))
	wal, err := os.Stat(path + "-wal")
	if err != nil || wal.Size() == 0 {
		t.Fatal("missing WAL", err)
	}
	probe, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	var busy, frames, copied int
	err = probe.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &copied)
	closeProbe := probe.Close()
	if err != nil || closeProbe != nil || frames <= copied || copied < 0 {
		t.Fatalf("expected pinned WAL, busy=%d frames=%d copied=%d err=%v close=%v", busy, frames, copied, err, closeProbe)
	}
	t.Logf("passive checkpoint busy=%d frames=%d copied=%d", busy, frames, copied)
	pressure.Store(true)
	flush("refused", now.Add(-time.Second))
	n, status, err := s.PruneRecorder(ctx)
	if err != nil || n != 0 || status.TotalTrades != 2 || status.PartitionsCount != 1 || len(status.Gaps) != 1 || status.Gaps[0].First != now.Unix()-1 || refused.Load() <= headroom {
		t.Fatalf("pressure: pruned=%d status=%+v err=%v", n, status, err)
	}
	pc := trade.Config{DataDir: dir, Now: clock, MarketReader: func(context.Context, string, string, string, int) ([]md.Candle, error) {
		return []md.Candle{{Time: now.Unix() - 3600, Open: 100, High: 101, Low: 99, Close: 100, Volume: 10}, {Time: now.Unix(), Open: 100, High: 101, Low: 99, Close: 100, Volume: 10}}, nil
	}}
	paper, err := trade.NewService(pc)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := paper.SubmitOrder(ctx, trade.OrderRequest{Venue: md.VenueHyperliquid, Symbol: "BTC", Strategy: trade.StrategyMarket, Side: trade.SideBuy, Quantity: 1, Leverage: 2, MarginMode: "isolated"})
	closeErr := paper.Close()
	if err != nil || closeErr != nil || plan.Status != trade.StatusFilled {
		t.Fatalf("paper fill %s %v %v", plan.Status, err, closeErr)
	}
	paper, err = trade.NewService(pc)
	if err != nil {
		t.Fatal(err)
	}
	defer paper.Close()
	snap, err := paper.GetSnapshot(ctx)
	if err != nil || len(snap.PaperFills) != 1 || snap.PaperFills[0].PlanID != plan.ID {
		t.Fatal("missing fill after reopen", err)
	}
	pressure.Store(false)
	flush("resumed", now)
	close(release)
	release = nil
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	n, status, err = s.PruneRecorder(ctx)
	if err != nil || n != 1 || status.TotalTrades != 1 || len(status.Gaps) != 1 || status.PartitionsCount != 1 {
		t.Fatalf("recovery: pruned=%d status=%+v err=%v", n, status, err)
	}
	t.Logf("held WAL=%d optional headroom=%d refused=%d retained fills=1 gaps=1 reclaimed days=%d", wal.Size(), headroom, refused.Load(), n)
}
