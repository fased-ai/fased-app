package marketdata

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestPRS3ACircularRingBufBinarySearchAndShardEviction(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	fc := newFeedCache(func() time.Time { return now })

	// Exceed maxRingTrades (4096) to force wraparound and verify exact chronological ordering & binary search.
	total := maxRingTrades + 250
	for i := 0; i < total; i++ {
		ts := int64(1_700_000_000_000) + int64(i)*1000
		fc.AppendTrade(VenueHyperliquid, "BTC", TradeTick{
			ID:    "t-" + time.UnixMilli(ts).UTC().Format("150405.000"),
			Time:  ts,
			Price: 50000 + float64(i%100),
			Size:  0.1,
			Side:  "buy",
		})
	}
	recent, _, ok := fc.RecentTrades(VenueHyperliquid, "BTC", 5)
	if !ok || len(recent) != 5 {
		t.Fatalf("RecentTrades: ok=%v len=%d", ok, len(recent))
	}
	expectedLast := int64(1_700_000_000_000) + int64(total-1)*1000
	if recent[4].Time != expectedLast || recent[0].Time != expectedLast-4000 {
		t.Fatalf("circular ring wraparound order mismatch: first=%d last=%d wantLast=%d", recent[0].Time, recent[4].Time, expectedLast)
	}

	// Binary search TradesInRange across wrapped indices.
	rangeStart := expectedLast - 10_000
	rangeEnd := expectedLast - 5_000
	inRange := fc.TradesInRange(VenueHyperliquid, "BTC", rangeStart, rangeEnd)
	if len(inRange) != 6 || inRange[0].Time != rangeStart || inRange[len(inRange)-1].Time != rangeEnd {
		t.Fatalf("TradesInRange mismatch: len=%d range=[%d..%d]", len(inRange), rangeStart, rangeEnd)
	}

	// Exceed maxRingLiqs (500) wraparound check.
	for i := 0; i < maxRingLiqs+40; i++ {
		fc.AppendLiquidation(LiquidationEvent{
			ID:     "liq-" + time.UnixMilli(int64(1_700_000_000_000+i*1000)).UTC().Format("150405.000"),
			Venue:  VenueBinance,
			Symbol: "BTCUSDT",
			Base:   "BTC",
			Side:   "sell",
			Price:  50000,
			Size:   1,
			Time:   int64(1_700_000_000_000 + i*1000),
		})
	}
	liqs := fc.GetLiquidations("BTC", "", 0, 0, 10)
	if len(liqs) != 10 || liqs[9].Time != int64(1_700_000_000_000+(maxRingLiqs+39)*1000) {
		t.Fatalf("liquidations circular wrap mismatch: len=%d", len(liqs))
	}

	// Idle shard eviction: touch ETH later, advance clock 45m, evict BTC (>30m idle) while preserving ETH.
	now = now.Add(40 * time.Minute)
	fc.AppendTrade(VenueHyperliquid, "ETH", TradeTick{ID: "eth1", Time: now.UnixMilli(), Price: 3000, Size: 1, Side: "buy"})
	evicted := fc.EvictIdleShards(30 * time.Minute)
	if evicted != 1 {
		t.Fatalf("expected 1 evicted idle shard (BTC), got %d", evicted)
	}
	if fc.ShardCount() != 1 {
		t.Fatalf("expected 1 active shard (ETH) remaining, got %d", fc.ShardCount())
	}
}

func TestPRS3AL2BookCapDeferredSortAndUnsubscribeCleanup(t *testing.T) {
	// 1. Verify l2BookState 200-level cap around BBO (hysteresis prune at >400 -> 200).
	b := newL2BookState()
	b.resetSnapshot(1)
	bids := make([][2]float64, 0, 500)
	asks := make([][2]float64, 0, 500)
	for i := 1; i <= 500; i++ {
		bids = append(bids, [2]float64{10000 - float64(i), 1.0})
		asks = append(asks, [2]float64{10000 + float64(i), 1.0})
	}
	b.applyPairs(bids, asks)
	b.mu.Lock()
	bidCnt, askCnt := len(b.bids), len(b.asks)
	b.mu.Unlock()
	if bidCnt > maxL2BookLevels || askCnt > maxL2BookLevels {
		t.Fatalf("expected l2BookState capped <= %d per side, got bids=%d asks=%d", maxL2BookLevels, bidCnt, askCnt)
	}
	snap := b.snapshot(VenueBybit, "BTCUSDT", 1_700_000_000_000, 10)
	if len(snap.Bids) == 0 || snap.Bids[0].Price != 9999 || len(snap.Asks) == 0 || snap.Asks[0].Price != 10001 {
		t.Fatalf("expected best bid/ask preserved after prune, got bid=%+v ask=%+v", snap.Bids, snap.Asks)
	}

	// 2. Verify adapter unsubscribe cleans up a.books map entries.
	bybit := &bybitWSAdapter{streamBooks: streamBooks{books: map[string]*l2BookState{"BTCUSDT": b}}}
	bybit.unsubscribePayloads([]string{"BTCUSDT"})
	bybit.mu.Lock()
	remaining := len(bybit.books)
	bybit.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected bybit books cleared on unsubscribe, got %d", remaining)
	}

	// 3. Verify FeedHub.ingestOrderBookLazy defers snapshot sorting during the 75ms coalesce window.
	cache := newFeedCache(time.Now)
	bus := NewBus()
	hub := newFeedHub(hubOptions{
		cache:        cache,
		bus:          bus,
		emitInterval: 100 * time.Millisecond,
	})
	defer hub.Close()
	hub.bookEmitWindow = 80 * time.Millisecond

	var buildCalls atomic.Int32
	for i := 0; i < 40; i++ {
		hub.ingestOrderBookLazy(VenueBybit, "BTCUSDT", func() OrderBookSnapshot {
			buildCalls.Add(1)
			return b.snapshot(VenueBybit, "BTCUSDT", time.Now().UnixMilli(), 10)
		})
	}
	// Leading edge builds immediately (1 call); remaining 39 deltas defer until 80ms timer fires (total 2 calls).
	if got := buildCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 immediate build call before coalesce timer, got %d", got)
	}
	time.Sleep(140 * time.Millisecond)
	if got := buildCalls.Load(); got != 2 {
		t.Fatalf("expected 2 total build calls (leading + trailing coalesce), got %d", got)
	}
}

func TestPRS3ARecorderSingleTxBookSnapshotsAndPartitionListCache(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	st, err := NewStore(t.TempDir(), func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer st.Close()

	// Partition cache starts empty, then invalidates cleanly when a new candle partition is created.
	if keys, err := st.listCandlePartitionKeys(); err != nil || len(keys) != 0 {
		t.Fatalf("expected 0 initial candle partitions, got %v err=%v", keys, err)
	}
	if err := st.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1h", []Candle{
		{Time: now.Unix(), Open: 100, High: 101, Low: 99, Close: 100.5, Volume: 10},
	}); err != nil {
		t.Fatalf("UpsertCandles: %v", err)
	}
	if keys, err := st.listCandlePartitionKeys(); err != nil || len(keys) != 1 || keys[0] != "2026_06" {
		t.Fatalf("expected invalidated partition cache to return [2026_06], got %v err=%v", keys, err)
	}

	// Single-tx batch insert of multiple L2 snapshots.
	snaps := []OrderBookSnapshot{
		buildOrderBookSnapshot(VenueHyperliquid, "BTC", now.UnixMilli(), []OrderBookLevel{{Price: 100, Size: 2}}, []OrderBookLevel{{Price: 101, Size: 3}}, VenueHyperliquid),
		buildOrderBookSnapshot(VenueHyperliquid, "ETH", now.UnixMilli(), []OrderBookLevel{{Price: 2000, Size: 5}}, []OrderBookLevel{{Price: 2001, Size: 4}}, VenueHyperliquid),
	}
	if err := st.InsertRecordedBookSnapshots(ctx, snaps); err != nil {
		t.Fatalf("InsertRecordedBookSnapshots: %v", err)
	}
	_, _, _, snapCount, _, _ := st.RecorderStorageStats(ctx)
	if snapCount != 2 {
		t.Fatalf("expected 2 recorded book snapshots from batch tx, got %d", snapCount)
	}
}
