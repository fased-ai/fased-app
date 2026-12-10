package trade

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestPR5E7TradeStoreReadPoolAndWALPragmas(t *testing.T) {
	ctx := context.Background()
	st, err := openStore(t.TempDir(), time.Now)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.close()

	var journalMode string
	var syncMode int
	if err := st.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("expected WAL journal_mode, got %q", journalMode)
	}
	if err := st.db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&syncMode); err != nil {
		t.Fatalf("PRAGMA synchronous: %v", err)
	}
	if syncMode != 1 {
		t.Fatalf("expected synchronous=NORMAL (1) on operational trade.sqlite, got %d", syncMode)
	}

	var queryOnly int
	if err := st.readDB.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
		t.Fatalf("PRAGMA query_only on readDB: %v", err)
	}
	if queryOnly != 1 {
		t.Fatalf("expected readDB query_only=1, got %d", queryOnly)
	}

	// Concurrent readers + writer under -race must succeed without SQLITE_BUSY.
	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	wg.Add(1)
	go func() {
		defer wg.Done()
		now := time.Now().UTC().Unix()
		for i := 0; i < 40; i++ {
			if err := st.savePlan(ctx, OrderPlan{
				ID:        fmt.Sprintf("plan-%d", i),
				Venue:     "hyperliquid",
				Symbol:    "BTC",
				Interval:  "1h",
				Side:      SideBuy,
				Mode:      ModeManual,
				Simulated: true,
				Strategy:  StrategyLimit,
				Status:    StatusActive,
				CreatedAt: now,
				UpdatedAt: now + int64(i),
			}); err != nil {
				errCh <- fmt.Errorf("writer savePlan(%d): %w", i, err)
				return
			}
		}
	}()
	for r := 0; r < 6; r++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				if _, err := st.listPlans(ctx, "", 50); err != nil {
					errCh <- fmt.Errorf("reader %d listPlans: %w", id, err)
					return
				}
				if _, err := st.getPaperAccount(ctx); err != nil {
					errCh <- fmt.Errorf("reader %d getPaperAccount: %w", id, err)
					return
				}
			}
		}(r)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}
}
