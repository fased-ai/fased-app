package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestReplayMissingDepth(t *testing.T) {
	now := time.Unix(1800000000, 0)
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	h, err := svc.GetOrderbookHeatmap(t.Context(), VenueHyperliquid, "BTC", now.Unix()-86400, now.Unix()-86300, 40)
	if err != nil || len(h.Slices) != 0 || h.Source != "missing-depth" {
		t.Fatalf("unrecorded window returned %d slices from %q: %v", len(h.Slices), h.Source, err)
	}
}
func TestReplayUnknownSide(t *testing.T) {
	bars, e := ComputeFootprintAndProfile([]Candle{{Time: 60, Open: 10, High: 10, Low: 10, Close: 10, Volume: 5}}, []TradeTick{{Time: 61000, Price: 10, Size: 5, Side: "unknown"}}, 1)
	if e != nil || len(bars) != 1 || bars[0].Delta != 0 || bars[0].Volume != 5 {
		t.Fatalf("unknown direction changed delta: %+v %v", bars, e)
	}
}
func TestReplayTickIdentity(t *testing.T) {
	a := TradeTick{Time: 60000, Price: 10, Size: 2, Side: "buy", ID: "a"}
	b := a
	b.ID = "b"
	got := mergeUniqueTrades([]TradeTick{b, a, a}, nil)
	if len(got) != 2 || got[0].ID != "a" {
		t.Fatalf("unstable or duplicate ticks: %+v", got)
	}
}
func TestReplayRecordedIdentity(t *testing.T) {
	svc, e := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if e != nil {
		t.Fatal(e)
	}
	defer svc.Close()
	row := RecordedTrade{Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC", TimeMs: 1800000000000, TradeID: "a", Price: 10, Size: 2, Side: "buy"}
	if e = svc.store.InsertRecordedTrades(t.Context(), []RecordedTrade{row}); e != nil {
		t.Fatal(e)
	}
	other := row
	other.TradeID = "b"
	row.Size = 5
	if e = svc.store.InsertRecordedTrades(t.Context(), []RecordedTrade{row, other}); e == nil {
		t.Error("accepted contradictory tape")
	}
	rows, e := svc.store.QueryRecordedTrades(t.Context(), row.Venue, row.Symbol, "", 0, 0, 20)
	if e != nil || len(rows) != 2 || rows[0].Size != 2 || rows[1].TradeID != "b" {
		t.Fatalf("replaced evidence: %+v %v", rows, e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := svc.store.QueryRecordedTrades(ctx, row.Venue, row.Symbol, "", 0, 0, 20); err == nil {
		t.Fatal("read failure misreported as missing history")
	}
}

func TestReplayDepthContinuity(t *testing.T) {
	a := &lighterWSAdapter{now: time.Now, idToSym: map[int]string{92: "ETH"}}
	var prices []float64
	send := func(kind string, offset, prior, nonce int) {
		a.handleFrame([]byte(fmt.Sprintf(`{"type":"%s/order_book","channel":"order_book:92","timestamp":1700000000000,"order_book":{"nonce":%d,"begin_nonce":%d,"offset":%d,"bids":[{"price":"10","size":"1"}],"asks":[{"price":"11","size":"2"}]}}`, kind, nonce, prior, offset)), nil, func(_ string, b OrderBookSnapshot) {
			if len(b.Bids) > 0 {
				prices = append(prices, b.Bids[0].Price)
			}
		}, nil)
	}
	send("subscribed", 10, 0, 10)
	send("update", 11, 10, 11)
	send("update", 11, 10, 11)
	send("update", 18, 17, 18)
	send("update", 19, 18, 19)
	if len(prices) != 2 {
		t.Errorf("expected only snapshot and one connected update, got %d", len(prices))
	}
	send("subscribed", 21, 0, 21)
	if len(prices) != 3 {
		t.Error("depth did not resynchronize")
	}
}
func TestReplayRecorderGapSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	open := func() *Service {
		svc, e := NewService(Config{DataDir: dir, FixtureMode: true})
		if e != nil {
			t.Fatal(e)
		}
		return svc
	}
	s := open()
	cfg := RecorderConfig{Enabled: true, RecordTrades: true, Symbols: []RecorderTarget{{Venue: VenueHyperliquid, Symbol: "BTC"}}}
	if _, e := s.UpdateRecorderConfig(t.Context(), cfg); e != nil {
		t.Fatal(e)
	}
	s.Publish(Event{Venue: VenueHyperliquid, Symbol: "BTC", Type: "trade", Gap: true, Payload: TradeTick{ID: "42", Price: 10, Size: 1, Time: time.Now().UnixMilli()}})
	s.StopRecorder()
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	s = open()
	defer s.Close()
	st, e := s.RecorderStatus(t.Context())
	data, _ := json.Marshal(st)
	var status struct{ Gaps []struct{ Reason string } }
	if e != nil || st.TotalTrades != 1 || json.Unmarshal(data, &status) != nil || len(status.Gaps) == 0 {
		t.Errorf("shutdown lost accepted observation or durable gap, trades=%d, gaps=%d: %v", st.TotalTrades, len(status.Gaps), e)
	}
}

func TestReplayHistoricalPoints(t *testing.T) {
	const start int64 = 1800000000
	s, e := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return time.Unix(start+86400, 0) }})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := t.Context()
	q := MarketPointsQuery{Venue: VenueHyperliquid, Symbol: "BTC", Interval: "1m", From: start, To: start + 90}
	q.Dataset = "options_gex"
	if got, err := s.QueryMarketPoints(ctx, q); err == nil || !strings.Contains(err.Error(), "unsupported dataset") || got.Count != 0 {
		t.Fatalf("replay accepted retired dataset: count=%d err=%v", got.Count, err)
	}
	for _, d := range []string{"candles", "trades", "funding", "oi", "liquidations", "composite", "orderbook"} {
		q.Dataset = d
		got, err := s.QueryMarketPoints(ctx, q)
		if err != nil || got.Count != 0 || (got.Source != "missing-coverage" && got.Source != "missing-depth") {
			t.Errorf("%s leaked %d from %s: %v", d, got.Count, got.Source, err)
		}
	}
	q.Dataset = "candles"
	rows := []Candle{{Time: start, Open: 10, High: 10, Low: 10, Close: 10, Volume: 2}, {Time: start + 60, Open: 12, High: 12, Low: 12, Close: 12, Volume: 3}}
	if err := s.store.UpsertCandles(ctx, q.Venue, q.Symbol, q.Interval, rows); err != nil {
		t.Fatal(err)
	}
	got, err := s.QueryMarketPoints(ctx, q)
	if err != nil || got.Count != 1 || got.Points[0].Price != 10 {
		t.Errorf("closed history missing: %+v %v", got, err)
	}
	ch, cancel := s.Subscribe(Filter{Type: "candle"})
	defer cancel()
	_, err = s.GetCandlesWithOptions(ctx, CandleQuery{Venue: q.Venue, Symbol: q.Symbol, Interval: q.Interval, ToSec: q.To, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
		t.Error("historical request published a live candle")
	default:
	}
}

func TestReplayEstimatedVolumeOnly(t *testing.T) {
	bars, err := ComputeFootprintAndProfile([]Candle{{Time: 60, Open: 10, Low: 10, High: 13, Close: 13, Volume: 30, BuyVolume: 30}}, nil, 1)
	if err != nil || len(bars) != 1 || bars[0].Delta != 0 || bars[0].Volume <= 0 || len(bars[0].StackedImbalances) != 0 {
		t.Fatalf("estimated directional flow: %+v %v", bars, err)
	}
}

func BenchmarkDecisionCandles(b *testing.B) {
	for _, dup := range []bool{false, true} {
		rows := make([]Candle, 0, 2200)
		for i := 1; i <= 2000; i++ {
			bar := Candle{Time: int64(i * 60), Open: 10, High: 10, Low: 10, Close: 10}
			rows = append(rows, bar)
			if dup && i%10 == 0 {
				rows = append(rows, bar)
			}
		}
		b.Run(fmt.Sprintf("duplicates=%t", dup), func(b *testing.B) {
			for b.Loop() {
				out, e := DecisionCandles(rows, "1m", 0, 2001*60, 2000, true)
				if e != nil || len(out) != 2000 {
					b.Fatal(e)
				}
			}
		})
	}
}

func TestReplayImportClockAndIsolation(t *testing.T) {
	const start int64 = 1800000000
	dir := t.TempDir()
	open := func() *Service {
		s, e := NewService(Config{DataDir: dir, FixtureMode: true, Now: func() time.Time { return time.Unix(start+300, 0) }})
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	s := open()
	ch, cancel := s.Subscribe(Filter{Type: "candle"})
	row := Candle{Time: start, AvailableAt: start + 90, Open: 12, High: 12, Low: 12, Close: 12, Volume: 10}
	req := IngestCandlesRequest{Symbol: "ABC", Interval: "1m", Candles: []Candle{row}}
	ctx := t.Context()
	if _, err := s.IngestCustomCandles(ctx, req); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
		t.Error("history import published to live stream")
	default:
	}
	cancel()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer s.Close()
	rows, err := s.store.QueryCandles(ctx, VenueCustom, "ABC", "1m", 0, 0, 5)
	if err != nil || len(rows) != 1 || rows[0].AvailableAt != row.AvailableAt {
		t.Errorf("availability lost on restart: %+v %v", rows, err)
	}
	points, err := s.QueryMarketPoints(ctx, MarketPointsQuery{Dataset: "candles", Venue: VenueCustom, Symbol: "ABC", Interval: "1m", From: start, To: start + 60})
	if err != nil || points.Count != 0 {
		t.Errorf("late close visible: %+v %v", points, err)
	}
	if got, e := s.IngestCustomCandles(ctx, req); e != nil || got.InsertedCount != 0 || got.SkippedCount != 1 {
		t.Fatalf("repeated chunk: %+v %v", got, e)
	}
}

func TestReplayRecoverySpace(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.cfg.CanWriteHistory = func(uint64) bool { return false }
	if _, err = s.IngestCustomCandles(t.Context(), IngestCandlesRequest{Symbol: "ABC", Interval: "1m", Candles: []Candle{{Time: 1800000000, Open: 12, High: 12, Low: 12, Close: 12}}}); err == nil {
		t.Fatal("wrote through recovery reserve")
	}
	if _, err = s.BackfillCandles(t.Context(), BackfillRequest{Targets: []BackfillTarget{{Venue: VenueHyperliquid, Symbol: "BTC"}}}); err == nil {
		t.Fatal("warmed through recovery reserve")
	}
}

func TestReplayPublicationTimeAcrossPartitions(t *testing.T) {
	const ts int64 = 1800000000
	dir := t.TempDir()
	store, e := NewStore(dir, time.Now)
	if e != nil {
		t.Fatal(e)
	}
	ctx := t.Context()
	rows := []Candle{{Time: ts, Open: 1, High: 1, Low: 1, Close: 1}}
	if e = store.UpsertCandles(ctx, VenueCustom, "ABC", "1m", rows); e != nil {
		t.Fatal(e)
	}
	h, e := store.borrowPartitionDB(partitionKeyForTime(ts), false)
	if e != nil || h == nil {
		t.Fatal(e)
	}
	_, e = h.db.Exec("ALTER TABLE candles DROP COLUMN available_at")
	store.releasePartitionDB(h)
	if e != nil {
		t.Fatal(e)
	}
	if e = store.Close(); e != nil {
		t.Fatal(e)
	}
	store, e = NewStore(dir, time.Now)
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	got, e := store.QueryCandles(ctx, VenueCustom, "ABC", "1m", 0, 0, 10)
	if e != nil || len(got) != 1 || got[0] != rows[0] {
		t.Fatalf("existing partition: %v %v", got, e)
	}
	newer := rows[0]
	newer.Time += 60
	newer.AvailableAt = ts + 135
	if merged := resampleCandles(append(rows, newer), 120); len(merged) != 1 || merged[0].AvailableAt != newer.AvailableAt {
		t.Errorf("lost late publication during resampling: %+v", merged)
	}
}

func TestReplayResumeVerifiedChunks(t *testing.T) {
	dir := t.TempDir()
	open := func() *Service {
		s, e := NewService(Config{DataDir: dir, FixtureMode: true})
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	s := open()
	ctx := t.Context()
	var req IngestCandlesRequest
	if e := json.Unmarshal([]byte(`{"verify":true,"symbol":"ABC","venue":"custom","interval":"1m","candles":[{"time":1800000000,"open":10,"high":10,"low":10,"close":10,"volume":6}]}`), &req); e != nil {
		t.Fatal(e)
	}
	if _, e := s.IngestCustomCandles(ctx, req); e != nil {
		t.Fatal(e)
	}
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	s = open()
	defer s.Close()
	row := req.Candles[0]
	row.Time += 60
	req.Candles = append(req.Candles, row)
	req.Candles[0].Volume++
	if _, e := s.IngestCustomCandles(ctx, req); e == nil {
		t.Error("verified a different chunk with identical timestamps")
	}
	req.Candles[0].Volume--
	got, e := s.IngestCustomCandles(ctx, req)
	if e != nil || got.InsertedCount != 1 || got.SkippedCount != 1 {
		t.Errorf("restart lost resume boundary: %+v %v", got, e)
	}
	req.Candles = append(req.Candles, row)
	req.Candles[2].Volume++
	if _, e := s.IngestCustomCandles(ctx, req); e == nil {
		t.Error("accepted conflicting duplicates")
	}
}

func TestReplayDepthWatermarks(t *testing.T) {
	a := &lighterWSAdapter{now: time.Now, idToSym: map[int]string{92: "ETH"}}
	var snapshots []OrderBookSnapshot
	send := func(kind, sequence string) {
		a.handleFrame([]byte(fmt.Sprintf(`{"type":"%s/order_book","channel":"order_book:92","timestamp":1700000000000,"order_book":{%s"bids":[{"price":"10","size":"1"}],"asks":[{"price":"11","size":"2"}]}}`, kind, sequence)), nil, func(_ string, b OrderBookSnapshot) { snapshots = append(snapshots, b) }, nil)
	}
	send("subscribed", `"offset":1,`)
	send("update", `"offset":77,`)
	if len(snapshots) != 2 {
		t.Fatal("offset-only updates are sampled")
	}
	data, _ := json.Marshal(snapshots[1])
	var meta struct {
		Sequence int64
		Quality  string
	}
	_ = json.Unmarshal(data, &meta)
	if meta.Sequence != 77 || meta.Quality != "sampled" {
		t.Errorf("missing sampled provenance: %s", data)
	}
	send("update", "")
	if len(snapshots) != 3 || snapshots[2].Source != "sequence-gap" {
		t.Error("lost sequence accepted")
	}
}

func TestReplayProviderPrecision(t *testing.T) {
	for _, tc := range []struct {
		fields    string
		tick, lot float64
	}{
		{`,"price_decimals":0,"size_decimals":0`, 1, 1},
		{`,"supported_price_decimals":2,"supported_size_decimals":4`, .01, .0001},
		{`,"price_decimals":-1,"size_decimals":30`, 0, 0},
		{"", 0, 0},
	} {
		items, _, e := ParseLighterOrderBookDetailsForVenue([]byte(`{"code":200,"order_book_details":[{"symbol":"BTC","status":"active","market_id":1`+tc.fields+`}]}`), VenueLighterTestnet, 1800000000)
		if e != nil || len(items) != 1 || items[0].Venue != VenueLighterTestnet || items[0].TickSize != tc.tick || items[0].LotSize != tc.lot {
			t.Errorf("precision %q: %+v %v", tc.fields, items, e)
		}
	}
}

func TestReplayMinuteLayoutEquivalence(t *testing.T) {
	bars := []Candle{{Time: 1800000000, Open: 10, High: 11, Low: 9, Close: 10, Volume: 2}, {Time: 1800000001, Open: 10, High: 13, Low: 10, Close: 12, Volume: 5, AvailableAt: 1800000062}, {Time: 1800000120, Open: 13, High: 13, Low: 13, Close: 13, Volume: 1}}
	ring := newRingBuf[Candle](len(bars))
	for _, b := range bars {
		ring.push(b)
	}
	a, b := resampleCandles(bars, 60), aggregateCandlesFromRing(ring, 60)
	if len(a) != 2 || len(b) != 2 || a[0] != b[0] || a[1] != b[1] || a[0].AvailableAt != 1800000062 {
		t.Fatalf("minute layouts diverged across gap: %+v %+v", a, b)
	}
}

func BenchmarkMinuteLayouts(b *testing.B) {
	for _, cfg := range []struct {
		name         string
		count        int
		stride, step int64
	}{{"second-to-minute", 86400, 1, 60}, {"minute-to-15m", 1440, 60, 900}} {
		bars := make([]Candle, cfg.count)
		ring := newRingBuf[Candle](len(bars))
		for i := range bars {
			bars[i] = Candle{Time: 1800000000 + int64(i)*cfg.stride, Open: 10, High: 11, Low: 8, Close: 9, Volume: 2, Trades: 1}
			ring.push(bars[i])
		}
		for _, layout := range []string{"slice", "ring"} {
			b.Run(cfg.name+"/"+layout, func(b *testing.B) {
				for b.Loop() {
					var out []Candle
					if layout == "slice" {
						out = resampleCandles(bars, cfg.step)
					} else {
						out = aggregateCandlesFromRing(ring, cfg.step)
					}
					if int64(len(out)) != int64(cfg.count)*cfg.stride/cfg.step || out[0].Trades != cfg.step/cfg.stride {
						b.Fatal("incorrect rollup")
					}
				}
			})
		}
	}
}

func TestReplayDepthNoCacheFallbackOnGap(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) { return nil, fmt.Errorf("offline") })})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const venue = VenueLighter
	first := OrderBookSnapshot{Venue: venue, Symbol: "BTC", Source: venue, Time: time.Now().UnixMilli()}
	s.cache.SetOrderBook(venue, "BTC", first)
	if _, e := s.GetOrderBook(t.Context(), venue, "BTC", 25); e != nil {
		t.Fatal("fixture cache miss", e)
	}
	s.cache.SetOrderBook(venue, "BTC", OrderBookSnapshot{Source: "sequence-gap", Venue: venue, Symbol: "BTC", Time: first.Time})
	if _, e := s.GetOrderBook(t.Context(), venue, "BTC", 25); e == nil {
		t.Fatal("pre-gap book returned from REST cache")
	}
	epoch := uint64(0)
	if s.cache.setBook(venue, "BTC", first, &epoch, 25) {
		t.Fatal("in-flight response revived invalid depth")
	}
	first.Time++
	s.cache.SetOrderBook(venue, "BTC", first)
	if got, e := s.GetOrderBook(t.Context(), venue, "BTC", 25); e != nil || got.Time != first.Time {
		t.Fatalf("fresh snapshot unavailable after gap: %v", e)
	}
}

func TestReplayProviderUnknownAggressor(t *testing.T) {
	a := &hyperliquidWSAdapter{now: time.Now}
	var sides []string
	a.handleFrame([]byte(`{"channel":"trades","data":[{"coin":"BTC","px":"100","sz":"1","time":1700000000000,"side":"?"},{"coin":"BTC","px":"100","sz":"1","time":1700000000100,"side":"A"}]}`), func(_ string, tr TradeTick) { sides = append(sides, tr.Side) }, nil, nil)
	if len(sides) != 2 || sides[0] != "unknown" || sides[1] != "sell" {
		t.Errorf("Hyperliquid: %v", sides)
	}
	rows, e := ParseLighterTrades([]byte(`{"trades":[{"price":"10","size":"1","timestamp":1800000000},{"price":"10","size":"2","timestamp":1800000001,"is_maker_ask":false}]}`))
	if e != nil || len(rows) != 2 || rows[0].Side != "unknown" || rows[1].Side != "sell" {
		t.Errorf("Lighter: %+v %v", rows, e)
	}
}

func TestReplayDepthSampleIdentity(t *testing.T) {
	const sec = int64(1800000000)
	dir := t.TempDir()
	open := func() *Service {
		s, err := NewService(Config{DataDir: dir, FixtureMode: true, Now: func() time.Time { return time.Unix(sec+5, 0) }})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	ctx := t.Context()
	s := open()
	a := buildOrderBookSnapshot(VenueLighter, "BTC", sec*1000+15, []OrderBookLevel{{Price: 99, Size: 1}}, []OrderBookLevel{{Price: 101, Size: 1}}, VenueLighter)
	a.Quality, a.Sequence = "sequence-verified", 42
	b := a
	b.Time, b.Sequence = a.Time+100, 43
	// Both observations were received in the first second, before this later import.
	a.AvailableAtMs, b.AvailableAtMs = a.Time+20, b.Time+30
	if err := s.store.InsertRecordedBookSnapshots(ctx, []OrderBookSnapshot{b, a, b}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer s.Close()
	h, err := s.GetOrderbookHeatmap(ctx, a.Venue, a.Symbol, sec-5, sec, 8)
	if err != nil || h.Source != "missing-depth" || len(h.Slices) != 0 {
		t.Errorf("subsecond future depth visible: %+v, %v", h, err)
	}
	points, err := s.QueryMarketPoints(ctx, MarketPointsQuery{Venue: a.Venue, Symbol: a.Symbol, Dataset: "orderbook", From: sec, To: sec + 1, Limit: 8})
	if err != nil || len(points.Points) != 2 || points.Points[0].Meta["timeMs"] != a.Time || points.Points[1].Meta["sequence"] != b.Sequence || points.Points[0].Meta["quality"] != a.Quality {
		t.Errorf("research lost observation identity: %v, %v", points.Points, err)
	}
	got, err := s.store.QueryRecordedBookSnapshots(ctx, a.Venue, a.Symbol, sec, sec+1, 8)
	if err != nil || len(got) != 2 || got[0].Time != a.Time || got[1].Time != b.Time || got[0].Source != a.Source || got[0].Quality != a.Quality || got[1].Sequence != 43 || got[0].AvailableAtMs != a.AvailableAtMs || got[1].AvailableAtMs != b.AvailableAtMs {
		t.Errorf("lost depth observations: %+v, %v", got, err)
	}
}

func TestReplayOnlyObservedPricesReachPaper(t *testing.T) {
	const now = int64(1800000030)
	bar := Candle{Time: now - 30, AvailableAt: now, Close: 110}
	e := Event{Type: "candle", Style: StyleStandard, Interval: "1m", Timestamp: now * 1000, Payload: bar}
	if px, ts := e.ObservedTick(); px != 110 || ts != now {
		t.Errorf("expected observation time, got %v at %v", px, ts)
	}
	stale := e
	stale.Gap = true
	tick := TradeTick{Time: now * 1000, Price: 42}
	for _, bad := range []Event{stale, {Type: "trade", Timestamp: e.Timestamp, Interval: e.Interval, Payload: &bar}, {Type: "candle", Timestamp: e.Timestamp, Payload: &tick}} {
		if px, _ := bad.ObservedTick(); px != 0 {
			t.Errorf("unsafe %s gap=%v returned price %v", bad.Type, bad.Gap, px)
		}
	}
	e.Style = "renko"
	if px, _ := e.ObservedTick(); px != 0 {
		t.Error("derived brick price reached Paper")
	}
	e.Style = StyleStandard
	bar.AvailableAt = now + 1
	e.Payload = &bar
	if px, _ := e.ObservedTick(); px != 0 {
		t.Error("unpublished price reached Paper")
	}
}

func TestReplayLegacyDepthAndLateArrival(t *testing.T) {
	const sec = int64(1800000000)
	ctx := t.Context()
	allow := false
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, CanWriteHistory: func(n uint64) bool {
		return allow || n <= 1<<20
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	st := svc.store
	day := recorderDayKeyForUnixSec(sec)
	h, err := st.borrowRecorderPartitionDB(day, true)
	if err != nil {
		t.Fatal(err)
	}
	defer st.releasePartitionDB(h)
	_, err = h.db.ExecContext(ctx, `DROP TABLE rec_book_snapshots;
	CREATE TABLE rec_book_snapshots (venue TEXT,symbol TEXT,ts_sec INTEGER,mid REAL,spread REAL,bids_blob BLOB,asks_blob BLOB,PRIMARY KEY(venue,symbol,ts_sec));
	INSERT INTO rec_book_snapshots VALUES('lighter','BTC',1800000000,100,2,x'',x'');`)
	if err != nil {
		t.Fatal(err)
	}
	check := func(to int64, n int) []OrderBookSnapshot {
		t.Helper()
		rows, err := st.QueryRecordedBookSnapshots(ctx, VenueLighter, "BTC", sec, to, 5)
		if err != nil || len(rows) != n || n > 0 && (rows[0].Quality != "legacy-seconds" || rows[0].MidPrice != 100 || rows[0].AvailableAtMs != (sec+1)*1000) {
			t.Fatalf("depth by %d: %v %v", to, rows, err)
		}
		return rows
	}
	check(sec, 0)
	check(sec+1, 1)
	a := buildOrderBookSnapshot(VenueLighter, "BTC", sec*1000+250, []OrderBookLevel{{Price: 99, Size: 1}}, []OrderBookLevel{{Price: 101, Size: 1}}, VenueLighter)
	a.AvailableAtMs = (sec + 2) * 1000
	if err := st.InsertRecordedBookSnapshot(ctx, a); err != errHistorySpace {
		t.Fatalf("legacy rewrite without disk headroom: %v", err)
	}
	check(sec+3, 1)
	allow = true
	b := a
	b.MidPrice = 105
	if err := st.InsertRecordedBookSnapshots(ctx, []OrderBookSnapshot{a, b}); err == nil {
		t.Fatal("conflicting observation replaced original")
	}
	var old bool
	if err := h.db.QueryRowContext(ctx, hasSecondBooks).Scan(&old); err != nil || !old {
		t.Fatalf("migration not rolled back: %v", err)
	}
	check(sec+3, 1)
	if err := st.InsertRecordedBookSnapshot(ctx, a); err != nil {
		t.Fatal(err)
	}
	check(sec+1, 1)
	if got := check(sec+2, 2); got[1].Time != a.Time || got[1].AvailableAtMs != a.AvailableAtMs {
		t.Fatal(got)
	}
}

func TestRecorderStopFinishesCapturedDepth(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, CanWriteHistory: func(uint64) bool {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return true
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.startRecorderLoop(RecorderConfig{RecordOrderbook: true, SnapshotIntervalSec: 60, Symbols: []RecorderTarget{{Venue: VenueHyperliquid, Symbol: "BTC"}}})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("snapshot not captured")
	}
	// Stop after the provider returned a book but before SQLite accepts it.
	s.rec.mu.Lock()
	s.rec.cancel()
	s.rec.mu.Unlock()
	close(release)
	s.StopRecorder()
	status, err := s.RecorderStatus(t.Context())
	if err != nil || status.TotalSnapshots != 1 || len(status.Gaps) != 0 {
		t.Fatalf("snapshots=%d gaps=%+v err=%v", status.TotalSnapshots, status.Gaps, err)
	}
}

func TestReplayDuplicateObservationClock(t *testing.T) {
	early := Candle{Time: 60, Open: 10, High: 11, Low: 9, Close: 10, AvailableAt: 120}
	late := early
	late.High, late.AvailableAt = 25, 150
	for _, input := range [][]Candle{{late, early}, {early, late}} {
		if _, err := normalizeCandleSlice(input); err == nil {
			t.Error("conflicting import silently chose one revision")
		}
		merged, err := sanitizeCandles(input)
		if err != nil || len(merged) != 1 || merged[0].High != 25 || merged[0].AvailableAt != 150 {
			t.Errorf("merged wick lost publication clock: %+v %v", merged, err)
		}
		if visible, err := DecisionCandles(merged, "1m", 0, 120, 1, true); err != nil || len(visible) != 0 {
			t.Errorf("late high leaked into earlier decision: %+v %v", visible, err)
		}
	}
	if rows, err := normalizeCandleSlice([]Candle{early, early}); err != nil || len(rows) != 1 {
		t.Fatalf("identical retry: %+v %v", rows, err)
	}
}

func TestReplayMalformedDecisionBars(t *testing.T) {
	for _, closed := range []bool{false, true} {
		for _, bar := range []Candle{
			{Time: 60, Open: 10, High: 11, Low: 12, Close: 10},
			{Time: 60, Open: 10, High: 11, Low: 9, Close: 10, Volume: -1},
			{Time: 60, Open: 10, High: 11, Low: 9, Close: 10, BuyVolume: -1},
		} {
			if _, err := DecisionCandles([]Candle{bar}, "1m", 0, 120, 1, closed); err == nil {
				t.Errorf("invalid bar accepted closed=%t: %+v", closed, bar)
			}
		}
	}
}

func TestReplayTradeAvailabilityBeforeLimitAndAfterReopen(t *testing.T) {
	const start int64 = 1800000000
	ctx := t.Context()
	dir := t.TempDir()
	open := func(at int64) *Service {
		t.Helper()
		s, err := NewService(Config{FixtureMode: true, DataDir: dir, Now: func() time.Time { return time.Unix(at, 0) }})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open(start + 15)
	trade := RecordedTrade{Venue: VenueHyperliquid, Symbol: "BTC", TimeMs: (start + 10) * 1000, TradeID: "first", Price: 100, Size: 1, Side: "buy"}
	if err := s.store.InsertRecordedTrades(ctx, []RecordedTrade{trade}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open(start + 90)
	defer s.Close()
	late := trade
	late.TimeMs += 1000
	late.TradeID = "late"
	late.Price = 120
	if err := s.store.InsertRecordedTrades(ctx, []RecordedTrade{trade, late}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		at    int64
		price float64
	}{{14, 0}, {15, 100}, {60, 100}, {90, 120}} {
		got, err := s.QueryMarketPoints(ctx, MarketPointsQuery{Dataset: "trades", Venue: trade.Venue, Symbol: trade.Symbol, From: start, To: start + tc.at, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if tc.price == 0 && len(got.Points) != 0 || tc.price != 0 && (len(got.Points) != 1 || got.Points[0].Price != tc.price) {
			t.Errorf("as of +%ds expected %v, got %+v", tc.at, tc.price, got.Points)
		}
	}
}

func TestReplayFootprintAvailableTradesAndLegacyPartition(t *testing.T) {
	const start int64 = 1800000000
	ctx := t.Context()
	s, err := NewService(Config{FixtureMode: true, DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(start+300, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	st := s.store
	const v = VenueHyperliquid
	const sym = "BTC"
	c := Candle{Time: start, Open: 100, High: 104, Low: 99, Close: 102, Volume: 8}
	missing := c
	missing.Time += 60
	if err = st.UpsertCandles(ctx, v, sym, "1m", []Candle{c, missing}); err != nil {
		t.Fatal(err)
	}
	h, err := st.borrowRecorderPartitionDB(recorderDayKeyForUnixSec(start), true)
	if err != nil {
		t.Fatal(err)
	}
	defer st.releasePartitionDB(h)
	_, err = h.db.ExecContext(ctx, `ALTER TABLE rec_trades DROP COLUMN available_at_ms;
 INSERT INTO rec_trades (venue,symbol,base,ts_ms,trade_id,price,size,notional_usd,side)
 VALUES('hyperliquid','BTC','BTC',1800000000010,'legacy',102,1,102,'buy')`)
	if err != nil {
		t.Fatal(err)
	}
	read := func(after int64) FootprintSeries {
		t.Helper()
		fp, err := s.recordedFootprint(ctx, v, sym, "1m", 1, 1, 24, 0, start+after)
		if err != nil || fp.To != start+after {
			t.Fatalf("footprint to %d: %+v %v", after, fp, err)
		}
		return fp
	}
	if fp := read(60); fp.Source != "missing-coverage" || len(fp.Bars) != 0 {
		t.Fatal("legacy receipt inferred")
	}
	var upgraded bool
	if err = h.db.QueryRowContext(ctx, hasReceipt, "rec_trades").Scan(&upgraded); err != nil || upgraded {
		t.Fatal("read upgraded legacy partition", err)
	}
	a := RecordedTrade{Venue: v, Symbol: sym, TimeMs: start*1000 + 50, TradeID: "a", Price: 102, Size: 2, Side: "buy", AvailableAtMs: (start + 60) * 1000}
	b := a
	b.TradeID = "b"
	b.Side = "unknown"
	late := a
	late.TradeID = "late"
	late.AvailableAtMs++
	if err = st.InsertRecordedTrades(ctx, []RecordedTrade{late, b, a}); err != nil {
		t.Fatal(err)
	}
	if got, err := st.QueryRecordedTrades(ctx, v, sym, "", 0, 0, 9); err != nil || len(got) != 4 || got[0].TradeID != "legacy" || got[0].AvailableAtMs != 0 {
		t.Fatalf("history changed %+v %v", got, err)
	}
	if fp := read(59); len(fp.Bars) != 0 {
		t.Fatal("unclosed candle")
	}
	query := url.Values{"symbol": {sym}, "interval": {"1m"}, "from": {"1800000060"}, "to": {"1800000120"}}
	if fp, e := s.QueryFootprint(ctx, v, query); e != nil || len(fp.Bars) != 0 || fp.Source != "missing-coverage" {
		t.Errorf("footprint escaped start time: %d bars %s %v", len(fp.Bars), fp.Source, e)
	}
	for _, cut := range []int64{60, 120, 60} {
		fp := read(cut)
		if fp.Source != "recorder-sqlite" || len(fp.Bars) != 1 || fp.Bars[0].Volume != 4 || fp.Bars[0].Delta != 2 || fp.Bars[0].SourceKind != "partial_ticks" || fp.Bars[0].Levels[0].UnknownVol != 2 {
			t.Fatalf("at %d: %+v", cut, fp)
		}
	}
}

func TestReplayDepthReceiptRestart(t *testing.T) {
	const at = 1800000000
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return time.Unix(at+40, 0) }}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	book := OrderBookSnapshot{Venue: VenueHyperliquid, Symbol: "BTC", Time: at * 1000, Sequence: 4, MidPrice: 100, Bids: []OrderBookLevel{{Price: 99, Size: 1}}, Asks: []OrderBookLevel{{Price: 101, Size: 1}}}
	err = s.store.InsertRecordedBookSnapshot(ctx, book)
	if e := s.Close(); e != nil || err != nil {
		t.Fatal(err, e)
	}
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.store.InsertRecordedBookSnapshot(ctx, book); err != nil {
		t.Fatal(err)
	}
	for _, sec := range []int64{39, 40, 39} {
		rows, err := s.store.QueryRecordedBookSnapshots(ctx, book.Venue, book.Symbol, at, at+sec, 10)
		if err != nil || sec == 39 && len(rows) != 0 || sec == 40 && (len(rows) != 1 || rows[0].AvailableAtMs != (at+40)*1000) {
			t.Fatalf("receipt at +%d: %+v %v", sec, rows, err)
		}
	}
}

func TestMarketReplayLateLiquidation(t *testing.T) {
	const at = 1700000000000
	cfg := Config{FixtureMode: true, DataDir: t.TempDir(), Now: func() time.Time { return time.UnixMilli(at + 2000) }}
	open := func() *Service {
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	ctx := t.Context()
	s := open()
	event := LiquidationEvent{ID: "late", Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC", Time: at, Price: 10, Size: 1, Side: "long"}
	if err := s.store.InsertRecordedLiquidations(ctx, []LiquidationEvent{event, event}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open()
	defer s.Close()
	check := func(to int64, want int) {
		t.Helper()
		got, err := s.QueryLiquidations(ctx, "BTC", VenueHyperliquid, at-1000, to, 1)
		if err != nil || len(got) != want || want == 1 && got[0].ID != event.ID {
			t.Fatalf("cutoff %d got %+v, %v", to, got, err)
		}
	}
	check(at, 0)
	check(at+2000, 1)
	check(at, 0)
	h, err := s.store.borrowRecorderPartitionDB(recorderDayKeyForUnixSec(at/1000), true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.db.ExecContext(ctx, "ALTER TABLE rec_liquidations DROP COLUMN available_at_ms")
	s.store.releasePartitionDB(h)
	if err != nil {
		t.Fatal(err)
	}
	check(at+2000, 0)
	event.ID, event.Time = "new", at-1
	if err := s.store.InsertRecordedLiquidations(ctx, []LiquidationEvent{event}); err != nil {
		t.Fatal(err)
	}
	check(at+2000, 1)
	raw, err := s.store.QueryRecordedLiquidations(ctx, VenueHyperliquid, "BTC", at-1000, at+2000, 10)
	if err != nil || len(raw) != 2 {
		t.Fatalf("raw after upgrade: %+v, %v", raw, err)
	}
}

func TestMarketReplayLateDerivatives(t *testing.T) {
	const at = 1700000000
	s, err := NewService(Config{FixtureMode: true, DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(at+2, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d := DerivativeSnapshot{Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC", Time: at, FundingRate: 0.01, OpenInterestUSD: 1}
	if err := s.store.InsertRecordedDerivatives(t.Context(), []DerivativeSnapshot{d}); err != nil {
		t.Fatal(err)
	}
	for _, ds := range []string{"oi", "funding"} {
		for _, tc := range []struct {
			to   int64
			want int
		}{{at, 0}, {at + 2, 1}, {at + 1, 0}} {
			res, err := s.QueryMarketPoints(t.Context(), MarketPointsQuery{Dataset: ds, Venue: d.Venue, Symbol: d.Symbol, From: at - 1, To: tc.to, Limit: 1})
			if err != nil || len(res.Points) != tc.want {
				t.Errorf("%s cutoff %d: %+v %v", ds, tc.to, res.Points, err)
			}
		}
	}
}

func TestReplayMonthlyPageObservations(t *testing.T) {
	ctx := t.Context()
	end := time.Date(2026, 12, 1, 0, 1, 0, 0, time.UTC).Unix()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return time.Unix(end+3600, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows := []Candle{
		{Time: end - 120, AvailableAt: end - 60, Open: 10, High: 10, Low: 10, Close: 10},
		{Time: end - 60, AvailableAt: end + 1, Open: 20, High: 20, Low: 20, Close: 20},
	}
	for _, venue := range []string{VenueCustom, VenueHyperliquid} {
		if err = s.store.UpsertCandles(ctx, venue, "BTC", "1m", rows); err != nil {
			t.Fatal(err)
		}
	}
	for _, at := range []int64{end, end + 1} {
		want := rows[at-end]
		page, e := s.GetCandlesWithOptions(ctx, CandleQuery{Venue: VenueCustom, Symbol: "BTC", Interval: "1m", ToSec: at, Limit: 1})
		if e != nil || len(page.Candles) != 1 || page.Candles[0] != want {
			t.Errorf("custom page at %d: %+v %v", at, page.Candles, e)
		}
		points, e := s.QueryMarketPoints(ctx, MarketPointsQuery{Venue: VenueHyperliquid, Symbol: "BTC", Interval: "1m", To: at, Limit: 1})
		if e != nil || len(points.Points) != 1 || points.Points[0].Time != want.Time || at == end && points.Quality != "partial" {
			t.Errorf("closed page at %d: %+v %v", at, points, e)
		}
	}
}

func TestReplayCorrectionClockAcrossCacheAndReopen(t *testing.T) {
	const start = 1800000000
	now := func() time.Time { return time.Unix(start+121, 0) }
	cache := newFeedCache(now)
	first := Candle{Time: start, Open: 10, High: 10, Low: 10, Close: 10, Volume: 1}
	next := first
	next.Time += 60
	cache.UpsertCandles(VenueHyperliquid, "BTC", "1m", []Candle{first, next})
	got, ok := cache.AppendTrade(VenueHyperliquid, "BTC", TradeTick{Time: start*1000 + 1, Price: 40, Size: 1})
	if !ok || got["1m"].High != 40 || got["1m"].AvailableAt != start+121 {
		t.Errorf("late wick lacks receipt time: %+v", got)
	}
	// A historical wick revision does not publish the old close as a new quote.
	ev := Event{Type: "candle", Interval: "1m", Style: StyleStandard, Timestamp: now().UnixMilli(), Payload: got["1m"]}
	if px, ts := ev.ObservedTick(); px != 0 || ts != 0 {
		t.Errorf("historical correction reached Paper as a fresh mark: %v at %v", px, ts)
	}
	corrected := got["1m"]
	corrected.AvailableAt = start + 121
	cache.UpsertCandles(VenueHyperliquid, "ETH", "1m", []Candle{corrected})
	merged := cache.UpsertCandles(VenueHyperliquid, "ETH", "1m", []Candle{first})
	if len(merged) != 1 || merged[0].High != 40 || merged[0].AvailableAt != corrected.AvailableAt {
		t.Errorf("cache backdated merged high: %+v", merged)
	}
	dir := t.TempDir()
	store, e := NewStore(dir, now)
	if e != nil {
		t.Fatal(e)
	}
	retry := corrected
	retry.AvailableAt = 0
	for _, row := range []Candle{corrected, retry} {
		if err := store.UpsertCandles(t.Context(), VenueHyperliquid, "BTC", "1m", []Candle{row}); err != nil {
			t.Fatal(err)
		}
	}
	if e := store.Close(); e != nil {
		t.Fatal(e)
	}
	reopened, e := NewStore(dir, now)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	rows, e := reopened.QueryCandles(t.Context(), VenueHyperliquid, "BTC", "1m", 0, 0, 1)
	if e != nil || len(rows) != 1 || rows[0] != corrected {
		t.Errorf("retry backdated stored correction: %+v %v", rows, e)
	}
}

func TestRecorderRetentionOwnership(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{FixtureMode: true, DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(1800000000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	st := s.store
	h, err := st.borrowRecorderPartitionDB("2020_01_01", true)
	if err != nil {
		t.Fatal(err)
	}
	month, err := st.borrowPartitionDB("2020_01", true)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if e := s.MaintainHistory(cancelled); e == nil {
		t.Error("cancelled maintenance succeeded")
	}
	if n, e := s.PruneRecorderPartitions(cancelled); e == nil || n != 0 {
		t.Error("cancelled cleanup", n, e)
	}
	if e := s.MaintainHistory(ctx); e != nil || month.closing {
		t.Error("removed active candle partition", e)
	}
	if n, e := s.PruneRecorderPartitions(ctx); e != nil || n != 0 || h.closing {
		t.Error("removed active recorder partition", n, e)
	}
	st.releasePartitionDB(h)
	st.releasePartitionDB(month)
	if _, e := st.SaveRecorderConfig(ctx, DefaultRecorderConfig()); e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{"{", "null", `{"symbols":[{"venue":"invalid","symbol":"BTC"}]}`} {
		if _, e := st.metaDB.ExecContext(ctx, "UPDATE recorder_config SET config_json=? WHERE id=1", raw); e != nil {
			t.Fatal(e)
		}
		if n, e := s.PruneRecorderPartitions(ctx); e == nil || n != 0 {
			t.Error("invalid retention assumed defaults", raw, n, e)
		}
	}
	if _, e := st.SaveRecorderConfig(ctx, DefaultRecorderConfig()); e != nil {
		t.Fatal(e)
	}
	if n, e := s.store.PruneOldPartitions(t.Context(), 365); e != nil || n != 1 {
		t.Error("monthly retry", n, e)
	}
	if n, status, e := s.PruneRecorder(ctx); e != nil || n != 1 || status.LastPruneAt != 1800000000 {
		t.Error("daily retry", n, e)
	}
}

func TestRecorderDailyGapOwnership(t *testing.T) {
	at := time.Date(2026, 1, 1, 23, 59, 58, 0, time.UTC)
	cfg := Config{FixtureMode: true, DataDir: t.TempDir(), Now: func() time.Time { return at }}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	note := func() { s.noteRecordingGap(VenueHyperliquid, "BTC", "depth", "missing") }
	first := at.Unix()
	note()
	s.flushRecordingGaps()
	at = at.Add(time.Second)
	note()
	check := func(count int) {
		t.Helper()
		st, e := s.RecorderStatus(t.Context())
		if e != nil || len(st.Gaps) != count || st.Gaps[0].Last != at.Unix() || st.Gaps[count-1].First != first || st.Gaps[count-1].Last != first+1 {
			t.Errorf("daily gaps %+v %v", st.Gaps, e)
		}
	}
	check(1)
	at = at.Add(time.Second)
	note()
	check(2)
	s.flushRecordingGaps()
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check(2)
}

func TestReplayRecordedTieOrder(t *testing.T) {
	const at = 1800000000
	s, e := NewService(Config{FixtureMode: true, DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(at, 0) }})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := t.Context()
	for _, id := range []string{"b", "a", "c"} {
		if e = s.store.InsertRecordedLiquidations(ctx, []LiquidationEvent{{ID: id, Venue: VenueHyperliquid, Symbol: "BTC", Time: at * 1000, Price: 1, Size: 1}}); e != nil {
			t.Fatal(e)
		}
		if e = s.store.InsertRecordedDerivatives(ctx, []DerivativeSnapshot{{Venue: id, Symbol: "BTC", Time: at}}); e != nil {
			t.Fatal(e)
		}
	}
	l, e := s.store.queryRecordedLiquidations(ctx, nil, "", "", 0, at*1000, at*1000, 2)
	if e != nil || len(l) != 2 || l[0].ID != "b" || l[1].ID != "c" {
		t.Error("liquidation order", l, e)
	}
	d, e := s.store.queryRecordedDerivatives(ctx, nil, "", "", 0, at, at*1000, 2)
	if e != nil || len(d) != 2 || d[0].Venue != "b" || d[1].Venue != "c" {
		t.Error("derivative order", d, e)
	}
}

func TestRecorderDiskBudgetReplayLease(t *testing.T) {
	s, err := NewService(Config{FixtureMode: true, DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	st := s.store
	days := []string{"2026_01_01", "2026_01_02", "2026_01_03"}
	held, err := st.borrowRecorderPartitionDB(days[0], true)
	if err != nil {
		t.Fatal(err)
	}
	for _, day := range days[1:] {
		h, e := st.borrowRecorderPartitionDB(day, true)
		if e != nil {
			t.Fatal(e)
		}
		st.releasePartitionDB(h)
	}
	check := func(want int) {
		t.Helper()
		n, e := st.pruneRecorderPartitions(t.Context(), 0, 1)
		if e != nil || n != 1 {
			t.Fatal("budget cleanup", n, e)
		}
		keys, e := st.listRecorderPartitionKeysDesc()
		if e != nil || len(keys) != want || keys[0] != days[2] || (want == 2 && keys[1] != days[0]) {
			t.Fatal("retained days", keys, e)
		}
	}
	check(2)
	st.releasePartitionDB(held)
	check(1)
}

func TestTradingOutageKeepsChartHistoryOnly(t *testing.T) {
	const now = 1800000000
	for _, age := range []int64{960, 60} {
		t.Run(fmt.Sprint(age), func(t *testing.T) {
			s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(now, 0) }, HTTPTransport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 503, Header: http.Header{}, Body: http.NoBody, Request: req}, nil
			})})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx := t.Context()
			var rows []Candle
			for ts := int64(now - 7200); ts <= now-age; ts += 60 {
				rows = append(rows, Candle{Time: ts, Open: 101, High: 102, Low: 100, Close: 101})
			}
			if err = s.store.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1m", rows); err != nil {
				t.Fatal(err)
			}
			page, err := s.GetCandles(ctx, VenueHyperliquid, "BTC", "1m", TransformOptions{}, 120)
			if err != nil || len(page.Candles) != len(rows) {
				t.Fatalf("history lost %d %v", len(page.Candles), err)
			}
			reader := HistoryReader(func() (*Service, error) { return s, nil })
			if _, e := reader.Trading(ctx, VenueHyperliquid, "BTC", "1m", 120); e == nil {
				t.Fatal("offline chart reached trading")
			}
			if page.Source != "sqlite" || page.Warning == "" || page.UpdatedAt != now-age {
				t.Errorf("outage reported as %q warning=%q update=%d", page.Source, page.Warning, page.UpdatedAt)
			}
		})
	}
}

func TestTradingCurrentWindowCannotBorrowCachedGap(t *testing.T) {
	const now = 1800000000
	var gap bool
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(now, 0) }, HTTPTransport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
		var rows []string
		for i := 3; i > 0; i-- {
			if gap && i == 2 {
				continue
			}
			rows = append(rows, fmt.Sprintf(`{"t":%d,"o":"100","h":"105","l":"99","c":"101","v":"2"}`, (now-i*60)*1000))
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("[" + strings.Join(rows, ",") + "]")), Request: req}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	reader := HistoryReader(func() (*Service, error) { return s, nil })
	read := func() ([]Candle, error) { return reader.Trading(ctx, VenueHyperliquid, "BTC", "1m", 3) }
	if bars, e := read(); e != nil || len(bars) != 3 || bars[2].Close != 101 {
		t.Fatalf("healthy: %v %v", bars, e)
	}
	gap = true
	s.invalidateCharts("candles:")
	if _, e := read(); e == nil {
		t.Fatal("ring or persisted history hid provider gap")
	}
	if _, e := read(); e == nil {
		t.Fatal("cached provider gap admitted")
	}
	gap = false
	s.invalidateCharts("candles:")
	if bars, e := read(); e != nil || len(bars) != 3 {
		t.Fatalf("recovery: %v %v", bars, e)
	}
}

func TestExecutionBookHyperliquidREST(t *testing.T) {
	const v = VenueHyperliquidTestnet
	now := time.Unix(1800000000, 0)
	for _, tc := range []struct {
		name    string
		age     int64
		ask     int
		allowed bool
	}{
		{"current", 0, 101, true}, {"stale", 60000, 101, false}, {"future", -1, 101, false}, {"crossed", 0, 99, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "api.hyperliquid-testnet.xyz" {
					return nil, fmt.Errorf("wrong network")
				}
				return pr5f2JSONResp(200, fmt.Sprintf(`{"coin":"BTC","time":%d,"levels":[[{"px":"100","sz":"1"},{"px":"98","sz":"1"}],[{"px":"%d","sz":"2"},{"px":"102","sz":"3"}]]}`, now.UnixMilli()-tc.age, tc.ask)), nil
			})})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			s.hlCatalogCache.set(hlCatalogCacheKey(v), hlCatalog{items: []Instrument{{Venue: v, Symbol: "BTC", CoinID: "BTC", LotSize: .001, SzDecimals: 3}}}, time.Minute)
			for range 2 {
				b, err := s.GetOrderBook(t.Context(), v, "BTC", 1)
				if tc.age < 0 {
					if err == nil {
						t.Error("future snapshot returned")
					}
					if _, _, ok := s.cache.GetOrderBook(v, "BTC", 1); ok {
						t.Error("future snapshot cached")
					}
					continue
				}
				if err != nil || len(b.Bids) != 1 || len(b.Asks) != 1 {
					t.Errorf("requested one level, got %d/%d: %v", len(b.Bids), len(b.Asks), err)
				}
			}
			top := LoadedFeed(func() *Service { return s })
			if _, _, ok := top.Top(t.Context(), v, "BTC"); ok != tc.allowed {
				t.Errorf("execution eligibility %v", ok)
			}
		})
	}
}
