package marketdata

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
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

func displayDepthFixture(levels int) *l2BookState {
	state := newL2BookState()
	for i := 1; i <= levels; i++ {
		state.bids[10000-float64(i)] = float64(i)
		state.asks[10000+float64(i)] = float64(i)
	}
	return state
}

func TestCompactDisplayDepth(t *testing.T) {
	state := displayDepthFixture(400)
	for _, depth := range []int{5, 25} {
		b := state.snapshot(VenueLighter, "BTC", 1800000000000, depth)
		if len(b.Bids) != depth || len(b.Asks) != depth || cap(b.Bids) > depth+2 || cap(b.Asks) > depth+2 {
			t.Errorf("depth %d retained %d/%d", depth, cap(b.Bids), cap(b.Asks))
		}
		for i := range depth {
			want := float64((i+1)*(i+2)) / 2
			if b.Bids[i].Price != 9999-float64(i) || b.Asks[i].Price != 10001+float64(i) || b.Bids[i].Total != want || b.Asks[i].Total != want {
				t.Fatal("changed price order or running volume")
			}
		}
	}
}

func BenchmarkDisplayDepth(b *testing.B) {
	for _, n := range []int{10, 200, 400} {
		state := displayDepthFixture(n)
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				state.snapshot(VenueLighter, "BTC", 1800000000000, 25)
			}
		})
	}
}

// Compare payload encoding and modeled serialization time at 1 Mbit/s.
// This excludes round trips, transport framing, queuing and client decoding.
func BenchmarkDepthPayload(b *testing.B) {
	for _, depth := range []int{5, 25} {
		for _, compressed := range []bool{false, true} {
			b.Run(fmt.Sprintf("levels%d/deflate%t", depth, compressed), func(b *testing.B) {
				book := displayDepthFixture(200).snapshot(VenueLighter, "BTC", 1800000000000, depth)
				var buf bytes.Buffer
				w, err := flate.NewWriter(&buf, flate.BestSpeed)
				if err != nil {
					b.Fatal(err)
				}
				defer w.Close()
				samples := make([]time.Duration, 0, 1024)
				var size int
				b.ReportAllocs()
				for b.Loop() {
					start := time.Now()
					book.Time++
					raw, err := json.Marshal(book)
					if err != nil {
						b.Fatal(err)
					}
					size = len(raw)
					if compressed {
						buf.Reset()
						w.Reset(&buf)
						if _, err = w.Write(raw); err != nil {
							b.Fatal(err)
						}
						if err = w.Flush(); err != nil {
							b.Fatal(err)
						}
						size = buf.Len()
					}
					if len(samples) < cap(samples) {
						samples = append(samples, time.Since(start)+time.Duration(size)*8*time.Microsecond)
					}
				}
				slices.Sort(samples)
				b.ReportMetric(float64(size), "bytes/frame")
				b.ReportMetric(float64(samples[len(samples)*99/100].Microseconds()), "model-p99-us")
			})
		}
	}
}

func TestWrappedTradeRange(t *testing.T) {
	fc := newFeedCache(time.Now)
	r := newRingBuf[TradeTick](8)
	fc.shard(VenueHyperliquid, "BTC", true).trades = r
	// After wrapping, positions 7 and 8 share a timestamp across the boundary.
	var ticks []TradeTick
	for i := range 11 {
		tick := TradeTick{Time: 100 + int64((i+1)/2)*10, ID: fmt.Sprint(i), Price: float64(i + 1)}
		ticks = append(ticks, tick)
		r.push(tick)
	}
	for _, tc := range []struct {
		from, to int64
		want     []TradeTick
	}{
		{110, 150, ticks[3:]},
		{130, 140, ticks[5:9]},
		{140, 140, ticks[7:9]},
		{120, 120, ticks[3:5]},
		{121, 129, []TradeTick{}},
		{150, 160, ticks[9:]},
		{151, 160, nil},
		{150, 120, nil},
	} {
		got := fc.TradesInRange(VenueHyperliquid, "BTC", tc.from, tc.to)
		if !slices.Equal(got, tc.want) || (got == nil) != (tc.want == nil) || cap(got) != len(got) {
			t.Errorf("[%d,%d] got %v cap %d want %v", tc.from, tc.to, got, cap(got), tc.want)
		}
		if len(got) > 0 {
			got[0].Price = -1
		}
	}
	if !slices.Equal(r.tail(0), ticks[3:]) {
		t.Fatal("display read mutated the tape")
	}
}

func BenchmarkWrappedTradeRange(b *testing.B) {
	fc := newFeedCache(time.Now)
	r := fc.shard(VenueHyperliquid, "BTC", true).trades
	for i := range maxRingTrades + maxRingTrades/2 {
		r.push(TradeTick{Time: int64(i), Price: 100, Size: 1})
	}
	for _, count := range []int{6, 256, maxRingTrades} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			from := int64(maxRingTrades - count/2)
			to := from + int64(count) - 1
			for b.Loop() {
				if got := fc.TradesInRange(VenueHyperliquid, "BTC", from, to); len(got) != count {
					b.Fatal(len(got))
				}
			}
		})
	}
}

// Pace actual server-to-client WebSocket bytes at 1 Mbit/s, excluding
// upgrade headers. One outstanding message isolates serialization delay.
type pacedMarketConn struct {
	paced bool
	net.Conn
	received *atomic.Int64
}

func (c pacedMarketConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.received.Add(int64(n))
	if c.paced {
		time.Sleep(time.Duration(n) * 8 * time.Microsecond)
	}
	return n, err
}

func marketWirePair(b testing.TB, depth int, compressed, paced bool) (context.Context, *websocket.Conn, *websocket.Conn, *atomic.Int64, Event) {
	b.Helper()
	peers := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionNoContextTakeover})
		if err != nil {
			b.Error(err)
			return
		}
		peers <- c
	}))
	b.Cleanup(server.Close)
	var received atomic.Int64
	tr := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return pacedMarketConn{paced, c, &received}, nil
	}}
	b.Cleanup(tr.CloseIdleConnections)
	opts := websocket.DialOptions{HTTPClient: &http.Client{Transport: tr}}
	if compressed {
		opts.CompressionMode = websocket.CompressionNoContextTakeover
	}
	ctx, cancel := context.WithTimeout(b.Context(), 30*time.Second)
	b.Cleanup(cancel)
	reader, response, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &opts)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { reader.CloseNow() })
	if strings.Contains(response.Header.Get("Sec-WebSocket-Extensions"), "server_no_context_takeover") != compressed {
		b.Fatal("unexpected WebSocket negotiation")
	}
	writer := <-peers
	b.Cleanup(func() { writer.CloseNow() })
	e := Event{Type: "trade", Venue: VenueLighter, Symbol: "BTC", Timestamp: 1800000000000, Payload: TradeTick{ID: "42", Price: 10000, Size: 1, Time: 1800000000000}}
	if depth > 0 {
		e.Type = "orderbook"
		e.Payload = displayDepthFixture(200).snapshot(e.Venue, e.Symbol, e.Timestamp, depth)
	}
	return ctx, reader, writer, &received, e
}

func BenchmarkMarketWire(b *testing.B) {
	for _, depth := range []int{0, 5, 25} {
		for _, compressed := range []bool{false, true} {
			b.Run(fmt.Sprintf("depth%d/negotiated%t", depth, compressed), func(b *testing.B) {
				ctx, reader, writer, received, e := marketWirePair(b, depth, compressed, true)
				samples := make([]time.Duration, 0, 1024)
				received.Store(0)
				var raw int64
				b.ReportAllocs()
				for b.Loop() {
					start := time.Now()
					e.Timestamp++
					data, err := json.Marshal(e)
					if err != nil {
						b.Fatal(err)
					}
					raw += int64(len(data))
					if err := writer.Write(ctx, websocket.MessageText, data); err != nil {
						b.Fatal(err)
					}
					_, got, err := reader.Read(ctx)
					if err != nil || !bytes.Equal(got, data) {
						b.Fatalf("frame mismatch %v", err)
					}
					if len(samples) < cap(samples) {
						samples = append(samples, time.Since(start))
					}
				}
				slices.Sort(samples)
				b.ReportMetric(float64(raw)/float64(b.N), "json-B/frame")
				b.ReportMetric(float64(received.Load())/float64(b.N), "wire-B/frame")
				b.ReportMetric(float64(samples[len(samples)*99/100].Microseconds()), "p99-us")
			})
		}
	}
}
