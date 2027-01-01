package marketdata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestPR5E8ZeroAllocRingBufLazyHigherTFAndZeroCopyBook(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	fc := newFeedCache(func() time.Time { return now })

	baseMs := now.Add(-5 * time.Minute).UnixMilli()
	// Warm shard + slice capacities with 5 trades across 5 minutes so 5m can aggregate lazily.
	for i := 0; i < 5; i++ {
		var buf [maxTrackedIntervals]IntervalCandle
		n, ok := fc.AppendTradeInto(VenueHyperliquid, "BTC", TradeTick{
			ID:    "seed-" + string(rune('a'+i)),
			Time:  baseMs + int64(i)*60_000,
			Price: 95000 + float64(i*10),
			Size:  1.0,
			Side:  "buy",
		}, &buf)
		if !ok || n != 1 || buf[0].Interval != "1m" {
			t.Fatalf("expected only active 1m interval rolled by default, got ok=%v n=%d iv=%q", ok, n, buf[0].Interval)
		}
	}

	// Steady-state same-bar AppendTradeInto should do 0 heap allocations.
	var stackBuf [maxTrackedIntervals]IntervalCandle
	var tickID int64 = 1
	allocs := testing.AllocsPerRun(50, func() {
		tickID++
		fc.AppendTradeInto(VenueHyperliquid, "BTC", TradeTick{
			Time:  baseMs + 4*60_000 + tickID,
			Price: 95050,
			Size:  0.1,
			Side:  "buy",
		}, &stackBuf)
	})
	if allocs > 0 {
		t.Fatalf("expected 0 allocs on steady-state AppendTradeInto, got %.1f", allocs)
	}

	// Lazy higher-TF aggregation: 5m was never rolled on tick, yet GetCandles derives it from 1m.
	bars5m, _, ok := fc.GetCandles(VenueHyperliquid, "BTC", "5m", 10)
	if !ok || len(bars5m) != 1 {
		t.Fatalf("expected 1 lazily aggregated 5m bar, got ok=%v len=%d", ok, len(bars5m))
	}
	if bars5m[0].Open != 95000 || bars5m[0].Close != 95050 {
		t.Fatalf("unexpected lazy 5m OHLC: %+v", bars5m[0])
	}

	// Immutable zero-copy L2 snapshot: cap == len prevents downstream append aliasing.
	bids := []OrderBookLevel{{Price: 95000, Size: 2}, {Price: 94999, Size: 3}, {Price: 94998, Size: 4}}
	asks := []OrderBookLevel{{Price: 95001, Size: 1}, {Price: 95002, Size: 2}}
	fc.SetOrderBook(VenueHyperliquid, "BTC", OrderBookSnapshot{
		Venue: VenueHyperliquid, Symbol: "BTC", Time: baseMs, Bids: bids, Asks: asks, MidPrice: 95000.5,
	})
	got, _, hasBook := fc.GetOrderBook(VenueHyperliquid, "BTC", 2)
	if !hasBook || len(got.Bids) != 2 || cap(got.Bids) != 2 {
		t.Fatalf("expected 3-index capped zero-copy slice (len=2 cap=2), got has=%v len=%d cap=%d", hasBook, len(got.Bids), cap(got.Bids))
	}
	_ = append(got.Bids, OrderBookLevel{Price: 1, Size: 1})
	full, _, _ := fc.GetOrderBook(VenueHyperliquid, "BTC", 0)
	if full.Bids[2].Price != 94998 {
		t.Fatalf("downstream append mutated cached L2 backing slice: %+v", full.Bids)
	}
}

func TestPR5E8HyperliquidAllMidsWSAndTrailingL2Coalescer(t *testing.T) {
	ctx := context.Background()
	subCh := make(chan string, 8)
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				Method       string            `json:"method"`
				Subscription map[string]string `json:"subscription"`
			}
			if json.Unmarshal(raw, &req) == nil && req.Subscription["type"] == "allMids" && req.Method == "subscribe" {
				subCh <- "allMids"
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"channel":"allMids","data":{"mids":{"BTC":"96123.5","ETH":"3410.25"}}}`))
				time.Sleep(15 * time.Millisecond)
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"channel":"allMids","data":{"mids":{"BTC":"96150.0","ETH":"3410.25"}}}`))
			}
		}
	}))
	defer wsSrv.Close()

	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")
	svc, err := NewService(Config{
		DataDir:          t.TempDir(),
		WSEndpoints:      map[string]string{VenueHyperliquid: wsURL},
		FeedIdleGrace:    100 * time.Millisecond,
		FeedEmitInterval: 30 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	evCh, unsub := svc.Subscribe(Filter{Type: "allmids", Venue: VenueHyperliquid})
	defer unsub()
	release := svc.AcquireAllMids(VenueHyperliquid)
	defer release()

	select {
	case gotSub := <-subCh:
		if gotSub != "allMids" {
			t.Fatalf("unexpected sub: %q", gotSub)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for allMids WS subscribe")
	}

	// Receive coalesced diff containing final BTC price 96150.0.
	deadline := time.After(3 * time.Second)
	gotBTC := 0.0
	for gotBTC != 96150.0 {
		select {
		case ev := <-evCh:
			if p, ok := ev.Payload.(AllMidsPayload); ok {
				if px, exists := p.Mids["BTC"]; exists {
					gotBTC = px
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for coalesced allMids BTC=96150, last=%v", gotBTC)
		}
	}

	snap, err := svc.GetAllMids(ctx, VenueHyperliquid)
	if err != nil || snap.Mids["BTC"] != 96150.0 || snap.Mids["ETH"] != 3410.25 {
		t.Fatalf("unexpected GetAllMids snapshot: err=%v snap=%+v", err, snap)
	}

	// Verify leading + trailing L2 coalescer delivers final delta even during rapid burst.
	bookCh, unsubBook := svc.Subscribe(Filter{Type: "orderbook", Venue: VenueHyperliquid, Symbol: "BTC"})
	defer unsubBook()
	releaseBTC := svc.AcquireFeed(VenueHyperliquid, "BTC")
	defer releaseBTC()
	svc.hub.mu.Lock()
	svc.hub.bookEmitWindow = 40 * time.Millisecond
	svc.hub.mu.Unlock()
	start := time.Now().UnixMilli() - 3
	for i, mid := range []float64{96000, 96005, 96010} {
		book := buildOrderBookSnapshot(VenueHyperliquid, "BTC", start+int64(i),
			[]OrderBookLevel{{Price: mid - 1, Size: 1}}, []OrderBookLevel{{Price: mid + 1, Size: 1}}, VenueHyperliquid)
		svc.hub.ingestOrderBook(VenueHyperliquid, "BTC", book)
	}

	finalMid := 0.0
	bDeadline := time.After(2 * time.Second)
	for finalMid != 96010 {
		select {
		case ev := <-bookCh:
			if b, ok := ev.Payload.(OrderBookSnapshot); ok {
				finalMid = b.MidPrice
			}
		case <-bDeadline:
			t.Fatalf("trailing L2 coalescer dropped final delta, lastMid=%v", finalMid)
		}
	}
}
