package marketdata

import (
	"slices"
	"sync"
	"testing"
	"time"
)

func TestBusFilteringBackpressureAndRaceSafety(t *testing.T) {
	bus := NewBus()
	defer bus.Close()

	btcCh, cancelBTC := bus.Subscribe(Filter{Venue: VenueHyperliquid, Symbol: "BTC"})
	allCh, cancelAll := bus.Subscribe(Filter{})

	// Publish matching and non-matching events.
	bus.Publish(Event{Type: "candle", Venue: VenueBinance, Symbol: "ETHUSDT", Timestamp: 1})
	bus.Publish(Event{Type: "candle", Venue: VenueHyperliquid, Symbol: "BTC", Timestamp: 2})

	select {
	case evt := <-btcCh:
		if evt.Symbol != "BTC" {
			t.Fatalf("unexpected filtered event: %+v", evt)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for filtered BTC event")
	}
	select {
	case <-btcCh:
		t.Fatal("non-matching ETHUSDT event leaked to BTC filter")
	default:
	}
	for i := 0; i < 2; i++ {
		select {
		case <-allCh:
		case <-time.After(time.Second):
			t.Fatalf("timeout waiting for unfiltered event %d", i)
		}
	}

	// Verify backpressure drop-oldest (>64 bursts never block publisher).
	for i := 0; i < 120; i++ {
		bus.Publish(Event{Type: "candle", Venue: VenueHyperliquid, Symbol: "BTC", Timestamp: int64(100 + i)})
	}
	if len(btcCh) != subscriberBufferSize {
		t.Fatalf("expected buffer len %d, got %d", subscriberBufferSize, len(btcCh))
	}
	// Oldest queued items must have been dropped; last drained must be Timestamp=219.
	var last Event
	for i := 0; i < subscriberBufferSize; i++ {
		last = <-btcCh
	}
	if last.Timestamp != 219 {
		t.Fatalf("expected latest event timestamp 219 after drop-oldest backpressure, got %d", last.Timestamp)
	}

	cancelBTC()
	cancelAll()

	// Concurrent publishers & short-lived subscribers under -race.
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ch, unsub := bus.Subscribe(Filter{})
			go func() {
				for range ch {
				}
			}()
			for i := 0; i < 30; i++ {
				bus.Publish(Event{Type: "trade", Venue: VenueHyperliquid, Symbol: "SOL", Timestamp: int64(id*100 + i)})
			}
			unsub()
		}(g)
	}
	wg.Wait()
	bus.Close()
}

func TestBusIntervalStyleAndSubscribeMulti(t *testing.T) {
	bus := NewBus()
	defer bus.Close()

	multiCh, cancelMulti := bus.SubscribeMulti([]Filter{
		{Venue: VenueHyperliquid, Symbol: "BTC", Interval: "1h", Style: StyleStandard},
		{Venue: VenueKraken, Symbol: "ETHUSD", Interval: "15m", Style: StyleHeikinAshi},
	})
	defer cancelMulti()

	// Wrong interval & wrong style must be dropped.
	bus.Publish(Event{Type: "candle", Venue: VenueHyperliquid, Symbol: "BTC", Interval: "15m", Style: StyleRenko, Timestamp: 1})
	select {
	case leak := <-multiCh:
		t.Fatalf("mismatched interval/style event leaked to multi filter: %+v", leak)
	default:
	}

	// Matching second tuple arrives cleanly.
	bus.Publish(Event{Type: "candle", Venue: VenueKraken, Symbol: "ETHUSD", Interval: "15m", Style: StyleHeikinAshi, Timestamp: 2})
	select {
	case got := <-multiCh:
		if got.Venue != VenueKraken || got.Symbol != "ETHUSD" || got.Interval != "15m" || got.Style != StyleHeikinAshi {
			t.Fatalf("unexpected multi event: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for SubscribeMulti event")
	}
}

func TestBusHasSubscribers(t *testing.T) {
	bus := NewBus()
	defer bus.Close()

	fpEvt := Event{Type: "footprint", Venue: VenueHyperliquid, Symbol: "BTC", Interval: "1m"}
	if bus.HasSubscribers(fpEvt) {
		t.Fatal("expected HasSubscribers=false on empty bus")
	}

	_, cancelCandle := bus.Subscribe(Filter{Type: "candle", Venue: VenueHyperliquid, Symbol: "BTC"})
	if bus.HasSubscribers(fpEvt) {
		t.Fatal("expected HasSubscribers=false with only candle subscriber")
	}

	_, cancelFP := bus.Subscribe(Filter{Type: "footprint", Venue: VenueHyperliquid, Symbol: "BTC"})
	if !bus.HasSubscribers(fpEvt) {
		t.Fatal("expected HasSubscribers=true with footprint subscriber")
	}
	cancelFP()
	if bus.HasSubscribers(fpEvt) {
		t.Fatal("expected HasSubscribers=false after cancelling footprint subscriber")
	}
	cancelCandle()

	_, cancelAll := bus.Subscribe(Filter{})
	if !bus.HasSubscribers(fpEvt) {
		t.Fatal("expected HasSubscribers=true for wildcard subscriber")
	}
	cancelAll()
}

func TestMarketSlowEvaluatorAccountsForOverflow(t *testing.T) {
	s := &Service{bus: NewBus()}
	defer s.bus.Close()
	var slow, fast EvaluatorFeeds
	slow.Attach(s)
	fast.Attach(s)
	defer slow.Close()
	defer fast.Close()
	const count = subscriberBufferSize + 6
	for i := 1; i <= count; i++ {
		s.bus.Publish(Event{Type: "trade", Venue: VenueHyperliquid, Symbol: "BTC", Timestamp: 10000, Payload: TradeTick{Time: 9000, Price: float64(i), Size: 1}})
		select {
		case ev := <-fast.Events:
			if u := fast.Observe(t.Context(), s, ev, true); u.Refresh || u.Price != float64(i) {
				t.Fatalf("unaffected subscriber: %+v", u)
			}
		default:
			t.Fatal("missing fast delivery")
		}
	}
	var lost, delivered, refresh uint64
	for len(slow.Events) > 0 {
		ev := <-slow.Events
		missed := ev.Delivery - slow.sequence - 1
		lost += missed
		u := slow.Observe(t.Context(), s, ev, true)
		if missed != 0 || ev.Gap {
			if !u.Refresh || u.Price != 0 {
				t.Fatalf("gap reached evaluator: %+v", u)
			}
			refresh++
		} else if u.Price == float64(ev.Delivery) {
			delivered++
		}
	}
	if lost != 6 || lost+refresh+delivered != count {
		t.Fatalf("lost=%d refresh=%d delivered=%d", lost, refresh, delivered)
	}
	t.Logf("offered=%d, fast=%d, slow missing=%d, refresh=%d, observed=%d", count, count, lost, refresh, delivered)
}

func TestBusVenueWideSingleDelivery(t *testing.T) {
	bus := NewBus()
	defer bus.Close()
	f := Filter{Type: "trade", Venue: VenueHyperliquid, Symbol: "BTC"}
	eth := f
	eth.Symbol = "ETH"
	ch, stop := bus.SubscribeMulti([]Filter{f, eth})
	defer stop()
	for _, other := range []Event{{Type: f.Type, Venue: VenueKraken}, {Type: "orderbook", Venue: f.Venue}} {
		if bus.HasSubscribers(other) {
			t.Fatalf("unexpected match %+v", other)
		}
		bus.Publish(other)
		if len(ch) != 0 {
			t.Fatalf("unexpected delivery %+v", other)
		}
	}
	for i, symbol := range []string{"", "BTC", "ETH", ""} {
		evt := Event{Type: f.Type, Venue: f.Venue, Symbol: symbol}
		if !bus.HasSubscribers(evt) {
			t.Fatalf("lookup missed matching event %+v", evt)
		}
		bus.Publish(evt)
		if len(ch) != 1 {
			t.Fatalf("symbol %q delivered %d times", symbol, len(ch))
		}
		if ev := <-ch; ev.Gap || ev.Delivery != uint64(i+1) {
			t.Fatalf("unexpected delivery %+v", ev)
		}
	}
}

// Three simultaneous publishers share 70 subscriptions, including overlapping
// filters. Slow readers retain only the last buffer of each burst.
func BenchmarkConcurrentDepth(b *testing.B) {
	for _, mode := range []string{"draining", "stalled"} {
		b.Run(mode, func(b *testing.B) {
			bus := NewBus()
			f := Filter{Type: "orderbook", Venue: VenueHyperliquid, Symbol: "BTC"}
			broad := Filter{Type: f.Type}
			var readers sync.WaitGroup
			var stalled []<-chan Event
			for i := range 70 {
				filters := []Filter{f}
				switch i % 10 {
				case 0:
					filters = []Filter{broad}
				case 1:
					filters = append(filters, broad)
				}
				ch, _ := bus.SubscribeMulti(filters)
				if mode == "stalled" {
					stalled = append(stalled, ch)
					continue
				}
				readers.Go(func() {
					var last uint64
					for ev := range ch {
						if ev.Delivery <= last {
							b.Errorf("delivery %d after %d", ev.Delivery, last)
							return
						}
						last = ev.Delivery
					}
					if last != uint64(b.N) {
						b.Errorf("final delivery %d, expected %d", last, b.N)
					}
				})
			}
			snap := OrderBookSnapshot{Bids: make([]OrderBookLevel, 20), Asks: make([]OrderBookLevel, 20)}
			samples := make([]time.Duration, min(b.N, 12000))
			var publishers sync.WaitGroup
			b.ReportAllocs()
			b.ResetTimer()
			for j := range 3 {
				publishers.Go(func() {
					for i := j; i < b.N; i += 3 {
						start := time.Now()
						bus.publishBook(f.Venue, f.Symbol, int64(i), snap)
						if i < len(samples) {
							samples[i] = time.Since(start)
						}
					}
				})
			}
			publishers.Wait()
			b.StopTimer()
			bus.Close()
			readers.Wait()
			for _, ch := range stalled {
				if len(ch) != min(b.N, subscriberBufferSize) {
					b.Fatal("incorrect backlog")
				}
				var last Event
				for last = range ch {
				}
				if last.Delivery != uint64(b.N) || last.Gap != (b.N > subscriberBufferSize) {
					b.Fatal("unaccounted delivery")
				}
			}
			slices.Sort(samples)
			b.ReportMetric(float64(samples[len(samples)*95/100]), "ns/p95")
			b.ReportMetric(float64(samples[len(samples)*99/100]), "ns/p99")
		})
	}
}

func TestBusOverlappingBuckets(t *testing.T) {
	bus := NewBus()
	defer bus.Close()
	const v = VenueHyperliquid
	filters := []Filter{
		{Type: "trade", Venue: v, Symbol: "BTC", Interval: "1m"},
		{Type: "trade", Venue: v, Symbol: "ETH"},
		{Type: "trade", Venue: v, Interval: "5m"},
		{Type: "trade", Interval: "15m"},
		{Symbol: "SOL"},
	}
	// The exact bucket may be visited first even if a broader filter is
	// the only match. Each matching event must still have one delivery.
	ch, stop := bus.SubscribeMulti(filters)
	defer stop()
	var seq uint64
	for _, venue := range []string{v, VenueKraken, ""} {
		for _, symbol := range []string{"BTC", "ETH", "SOL", ""} {
			for _, interval := range []string{"1m", "5m", "15m", "1h", ""} {
				ev := Event{Type: "trade", Venue: venue, Symbol: symbol, Interval: interval}
				want := matchesFilters(filters, ev)
				if bus.HasSubscribers(ev) != want {
					t.Fatalf("lookup mismatch %+v", ev)
				}
				bus.Publish(ev)
				if want {
					seq++
					if len(ch) != 1 {
						t.Fatalf("wanted one delivery of %+v, got %d", ev, len(ch))
					}
					if got := <-ch; got.Delivery != seq || got.Gap {
						t.Fatalf("delivery %+v", got)
					}
				} else if len(ch) != 0 {
					t.Fatalf("unexpected delivery %+v", ev)
				}
			}
		}
	}
}

func BenchmarkRecorderSlowDrain(b *testing.B) {
	bus := NewBus()
	sub, cancel := bus.subscribeWithEvidence(nil, make(evictedPrints))
	defer cancel()
	ev := Event{Type: "trade", Venue: VenueHyperliquid, Symbol: "BTC", Timestamp: 1800000001000, Payload: TradeTick{Time: 1800000000000}}
	for range subscriberBufferSize {
		bus.Publish(ev)
	}
	var svc Service
	var spare evictedPrints
	b.ReportAllocs()
	for b.Loop() {
		bus.Publish(ev)
		spare = svc.drainEvictions(sub, spare)
	}
	if len(svc.rec.gaps) != 1 {
		b.Fatal("missing loss evidence")
	}
}

func TestRecorderConcurrentEvictionDrain(t *testing.T) {
	bus := NewBus()
	sub, cancel := bus.subscribeWithEvidence(nil, make(evictedPrints))
	defer cancel()
	const start int64 = 1800000000
	const offered = 1024
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range offered {
			ms := (start + int64(i)) * 1000
			bus.Publish(Event{Type: "trade", Venue: VenueHyperliquid, Symbol: "BTC", Timestamp: ms, Payload: TradeTick{Time: ms}})
		}
		bus.Close()
	}()
	var svc Service
	var spare evictedPrints
	for {
		select {
		case <-done:
			svc.drainEvictions(sub, spare)
			gaps := svc.rec.gaps.list(-1)
			if len(gaps) != 1 || gaps[0].First != start || gaps[0].Last != start+offered-subscriberBufferSize-1 || len(sub.ch) != subscriberBufferSize {
				t.Fatalf("evictions=%+v queued=%d", gaps, len(sub.ch))
			}
			return
		default:
			spare = svc.drainEvictions(sub, spare)
		}
	}
}
