package marketdata

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestPR5E7MarketDataConcurrentReadPools(t *testing.T) {
	ctx := context.Background()
	st, err := NewStore(t.TempDir(), time.Now)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer st.Close()

	var queryOnly int
	if err := st.metaReadDB.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
		t.Fatalf("metaReadDB query_only: %v", err)
	}
	if queryOnly != 1 {
		t.Fatalf("expected metaReadDB query_only=1, got %d", queryOnly)
	}

	baseTs := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC).Unix()
	if err := st.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1m", []Candle{
		{Time: baseTs, Open: 90000, High: 90100, Low: 89950, Close: 90050, Volume: 10},
	}); err != nil {
		t.Fatalf("seed UpsertCandles: %v", err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; i <= 40; i++ {
			if err := st.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1m", []Candle{
				{Time: baseTs + int64(i*60), Open: 90000, High: 90200, Low: 89900, Close: 90050 + float64(i), Volume: 12},
			}); err != nil {
				errCh <- fmt.Errorf("UpsertCandles(%d): %w", i, err)
				return
			}
		}
	}()
	for r := 0; r < 6; r++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				bars, err := st.QueryCandles(ctx, VenueHyperliquid, "BTC", "1m", baseTs, 0, 100)
				if err != nil {
					errCh <- fmt.Errorf("reader %d QueryCandles: %w", id, err)
					return
				}
				if len(bars) == 0 {
					errCh <- fmt.Errorf("reader %d got empty candles", id)
					return
				}
				if _, err := st.ListWatchlists(ctx); err != nil {
					errCh <- fmt.Errorf("reader %d ListWatchlists: %w", id, err)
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
