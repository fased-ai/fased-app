package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestMarketHistoryFixtureReplayPageBoundary(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := CandleQuery{Venue: VenueHyperliquid, Symbol: "BTC", Interval: "1h", Limit: 3}
	page, err := s.GetCandlesWithOptions(t.Context(), q)
	if err != nil || len(page.Candles) != q.Limit {
		t.Fatalf("latest page: %v, %v", page.Candles, err)
	}
	first := page.Candles[0].Time
	q.ToSec = first - 1 // The chart requests older bars through the preceding second.
	older, err := s.GetCandlesWithOptions(t.Context(), q)
	if err != nil || len(older.Candles) != q.Limit {
		t.Fatalf("older page: %v, %v", older.Candles, err)
	}
	for i, bar := range older.Candles {
		if want := first - int64(q.Limit-i)*3600; bar.Time != want {
			t.Fatalf("bar %d opens at %d, want %d", i, bar.Time, want)
		}
	}
}

func TestMarketHistoryDoesNotAcquireInterval(t *testing.T) {
	cache := newFeedCache(nil)
	cache.UpsertCandles(VenueHyperliquid, "BTC", "1h", []Candle{{Time: 3600, Close: 1}})
	bars, _ := cache.AppendPriceTick(VenueHyperliquid, "BTC", 2, 7200000)
	if _, ok := bars["1h"]; ok || len(bars) != 1 {
		t.Fatalf("history changed active rollups: %v", bars)
	}
}

func TestMarketHistorySharedDeadline(t *testing.T) {
	entered := make(chan struct{}, 3)
	stopped := make(chan struct{}, 3)
	release := make(chan struct{})
	transport := stubRoundTripper(func(r *http.Request) (*http.Response, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return nil, errors.New("fixture ended")
		case <-r.Context().Done():
			stopped <- struct{}{}
			return nil, r.Context().Err()
		}
	})
	s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: transport})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	defer close(release)
	query := func(ctx context.Context) error {
		_, err := s.GetCandlesWithOptions(ctx, CandleQuery{Venue: VenueBinance, Symbol: "BTCUSDT", Interval: "1m", Limit: 10, ToSec: 1800000000})
		return err
	}
	owner, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- query(owner) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("did not reach fake transport")
	}
	child, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	waiter := make(chan error, 1)
	go func() { waiter <- query(child) }()
	select {
	case err := <-waiter:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("wrong deadline error: %v", err)
		}
	case <-time.After(time.Second):
		t.Error("second pane waited past its own deadline")
	}
	select {
	case <-entered:
		t.Fatal("duplicate request")
	case <-finished:
		t.Fatal("second pane canceled owner")
	default:
	}
	cancel()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("wrong cancel error: %v", err)
		}
	case <-time.After(time.Second):
		t.Error("last pane did not cancel provider")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("provider transport still running")
	}
}

func TestMarketReviewClockIsolation(t *testing.T) {
	now := time.Unix(1800000000, 0)
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ch, stop := s.Subscribe(Filter{Type: "candle"})
	defer stop()
	clock := now.Unix() - 130
	a, err := s.ReviewCandles(t.Context(), VenueHyperliquid, "BTC", "1m", clock)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(24 * time.Hour)
	s.cache.UpsertCandles(VenueHyperliquid, "BTC", "1m", []Candle{{Time: now.Unix(), Close: 999}})
	b, err := s.ReviewCandles(t.Context(), VenueHyperliquid, "BTC", "1m", clock)
	if err != nil || len(a) == 0 || len(a) != len(b) {
		t.Fatalf("review lengths %d %d: %v", len(a), len(b), err)
	}
	for i := range a {
		if a[i] != b[i] || a[i].Time+60 > clock || a[i].AvailableAt > clock {
			t.Fatalf("decision leaked future data at %d", i)
		}
	}
	select {
	case <-ch:
		t.Fatal("replay published to live feed")
	default:
	}
}

func TestMarketSharedChartLeases(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const raw = "candle:hyperliquid:BTC:1h:standard"
	f, err := ParseTopic(raw)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(_ string, e Event) ([]byte, error) { return json.Marshal(e) }
	first, cancel := context.WithCancel(t.Context())
	defer cancel()
	a, err := s.SubscribeTopic(first, raw, f, encode, func([]byte) {})
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan []byte, 1)
	b, err := s.SubscribeTopic(t.Context(), raw, f, encode, func(v []byte) { got <- v })
	if err != nil {
		t.Fatal(err)
	}
	defer b()
	if s.bus.SubscriberCount() != 1 {
		t.Fatal("duplicate upstream registration")
	}
	cancel()
	a()
	a()
	s.Publish(Event{Type: f.Type, Venue: f.Venue, Symbol: f.Symbol, Interval: f.Interval, Style: f.Style, Gap: true})
	select {
	case data := <-got:
		var e Event
		if json.Unmarshal(data, &e) != nil || !e.Gap {
			t.Error("lost gap")
		}
	case <-time.After(time.Second):
		t.Fatal("lost remaining listener")
	}
	pane, hide := context.WithCancel(t.Context())
	view, err := s.OpenChart(pane, []Filter{f, f})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	b()
	bars, _ := s.cache.AppendPriceTick(f.Venue, f.Symbol, 12, 1800000000000)
	if _, ok := bars[f.Interval]; !ok {
		t.Fatal("visible pane lost rollup")
	}
	hide()
	select {
	case _, ok := <-view.Events:
		if ok {
			t.Fatal("unexpected event")
		}
	case <-time.After(time.Second):
		t.Fatal("hidden pane still subscribed")
	}
	view.Close()
	bars, _ = s.cache.AppendPriceTick(f.Venue, f.Symbol, 13, 1800000002000)
	if len(bars) != 1 || s.bus.SubscriberCount() != 0 {
		t.Fatal("last pane leaked feed or interval")
	}
}

func TestMarketEvaluatorTargetsAndReplacement(t *testing.T) {
	open := func() *Service {
		s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	a, b := open(), open()
	var f EvaluatorFeeds
	defer f.Close()
	f.Attach(a)
	alerts := [][2]string{{VenueHyperliquid, "BTC-PERP"}, {VenueHyperliquidTestnet, "BTC"}}
	paper := [][2]string{{VenueHyperliquid, "BTC"}, {VenueLighter, "ETH"}}
	f.Reconcile(t.Context(), alerts, paper)
	if len(f.leases) != 5 {
		t.Fatalf("want 3 pairs and 2 mids, got %d", len(f.leases))
	}
	f.Reconcile(t.Context(), alerts, nil)
	if len(f.leases) != 2 {
		t.Fatal("paper targets retained")
	}
	if u := f.Observe(t.Context(), b, Event{}, false); u.Price != 0 || f.source != b {
		t.Fatal("closed old market feed stalled replacement")
	}
	if len(f.leases) != 0 || a.bus.SubscriberCount() != 0 || b.bus.SubscriberCount() != 1 {
		t.Fatal("old target or bus still attached")
	}
	f.Attach(b)
	f.Close()
	f.Close()
	f.Attach(b)
	if b.bus.SubscriberCount() != 0 {
		t.Fatal("replacement subscription leaked")
	}
}

func TestMarketCloseCancelsChartAndRecorder(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	f := Filter{Venue: VenueLighter, Symbol: "BTC", Interval: "5m"}
	stream, err := s.OpenChart(t.Context(), []Filter{f})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-stream.Events:
		if ok {
			t.Fatal("event after close")
		}
	case <-time.After(time.Second):
		t.Fatal("leaked stream")
	}
	if _, err = s.OpenChart(t.Context(), []Filter{f}); err == nil {
		t.Fatal("reopened closed service")
	}
	if _, err = s.UpdateRecorderConfig(t.Context(), DefaultRecorderConfig()); err == nil {
		t.Fatal("recorder restarted")
	}
}

func TestMarketProviderBoundary(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	enabled := true
	cfg := Config{DataDir: dir, FixtureMode: true, EnabledProviders: func() Providers {
		if enabled {
			return Providers{VenueHyperliquid: true}
		}
		return Providers{}
	}}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	rec := DefaultRecorderConfig()
	rec.Enabled = true
	rec.Symbols = []RecorderTarget{{Venue: VenueHyperliquidTestnet, Symbol: "BTC"}}
	var feeds EvaluatorFeeds
	feeds.Attach(s)
	defer feeds.Close()
	targets := [][2]string{{VenueHyperliquidTestnet, "BTC"}}
	feeds.Reconcile(ctx, nil, targets)
	if len(feeds.leases) != 2 {
		t.Fatal("expected pair and mids")
	}
	enabled = false
	feeds.Reconcile(ctx, nil, targets)
	if len(feeds.leases) != 0 {
		t.Error("disabled provider retained evaluator feeds")
	}
	if _, err = s.GetCandles(ctx, VenueHyperliquidTestnet, "BTC", "1h", TransformOptions{}, 5); !errors.Is(err, ErrDisabled) {
		t.Error("disabled history", err)
	}
	if _, err = s.QueryMarketPoints(ctx, MarketPointsQuery{Dataset: "candles", Symbol: "BTC", To: time.Now().Unix()}); !errors.Is(err, ErrDisabled) {
		t.Error("disabled implicit provider", err)
	}
	if _, err = s.UpdateRecorderConfig(ctx, rec); !errors.Is(err, ErrDisabled) {
		t.Error("disabled recorder target", err)
	}
	if status, err := s.RecorderStatus(ctx); err != nil || status.Enabled || status.Running {
		t.Error("rejected configuration changed recorder", err)
	}
	feeds.Close()
	enabled = true
	if _, err = s.UpdateRecorderConfig(ctx, rec); err != nil {
		t.Fatal(err)
	}
	s.Close()
	enabled = false
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if status, err := s.RecorderStatus(ctx); err != nil || !status.Enabled || status.Running || status.LastError == "" {
		t.Error("disabled saved target resumed or was erased", err)
	}
	rec.Enabled = false
	if _, err = s.UpdateRecorderConfig(ctx, rec); err != nil {
		t.Fatal("stop must remain available", err)
	}
}

func TestMarketSubscriptionIdentity(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const topic = "candle:hyperliquid:BTC:1h:standard"
	f, err := ParseTopic(topic)
	if err != nil {
		t.Fatal(err)
	}
	add := func() (func(), error) {
		return s.SubscribeTopic(t.Context(), topic, f, func(_ string, e Event) ([]byte, error) { return json.Marshal(e) }, func([]byte) {})
	}
	release, err := add()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	f.Venue = VenueHyperliquidTestnet
	if wrong, err := add(); err == nil {
		wrong()
		t.Fatal("different networks shared the same topic")
	}
}

func TestMarketBoundedHistory(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return time.Unix(1800000000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := CandleQuery{Venue: VenueHyperliquid, Symbol: "BTC", Interval: "1m", FromSec: 1799996400, ToSec: 1799996519, Limit: 10}
	series, err := s.GetCandlesWithOptions(ctx, q)
	if err != nil || len(series.Candles) != 2 || series.Candles[1].Time != q.FromSec+60 {
		t.Errorf("bounded fixture returned %d bars: %v", len(series.Candles), err)
	}
	q.Venue = VenueCustom
	bars := []Candle{{Time: q.FromSec, Open: 1, High: 1, Low: 1, Close: 1}, {Time: q.FromSec + 60, Open: 2, High: 2, Low: 2, Close: 2, AvailableAt: q.ToSec + 60}}
	if err = s.store.UpsertCandles(ctx, q.Venue, q.Symbol, q.Interval, bars); err != nil {
		t.Fatal(err)
	}
	series, err = s.GetCandlesWithOptions(ctx, q)
	if err != nil || len(series.Candles) != 1 || series.Candles[0].Close != 1 {
		t.Errorf("future publication reached history: %+v %v", series.Candles, err)
	}
}

func TestMarketDisabledDirectReads(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, EnabledProviders: func() Providers { return Providers{} }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	check := func(source string, err error) {
		if !errors.Is(err, ErrDisabled) {
			t.Errorf("disabled %s: %v", source, err)
		}
	}
	_, err = s.ListInstruments(ctx, VenueHyperliquidTestnet)
	check("instruments", err)
	_, err = s.GetAllMids(ctx, VenueHyperliquidTestnet)
	check("mids", err)
	_, err = s.GetMacroSeries(ctx, "GDP", 5)
	check("macro", err)
	_, err = s.GetSECFilings(ctx, "320193", 5)
	check("filings", err)
	_, err = s.ListMultiChainDEXPools(ctx, "eth", "ETH")
	check("DEX pools", err)
	_, err = s.ListSolanaPoolsWithOptions(ctx, "SOL", false)
	check("Solana pools", err)
	if s.EnqueueWatchlistSync([]WatchlistItem{{Venue: VenueHyperliquid, Symbol: "BTC"}}, "test") != 0 {
		t.Error("disabled feed queued for sync")
	}
}

func TestMarketSnapshotReleaseAndStartupShutdown(t *testing.T) {
	reads := 0
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, EnabledProviders: func() Providers {
		reads++
		return Providers{VenueHyperliquid: reads == 1}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// The feed was disabled after acquiring the stream but before the snapshot read.
	stream, _, err := s.OpenChartQuery(t.Context(), url.Values{"venue": {VenueHyperliquid}, "symbol": {"BTC"}, "interval": {"1h"}})
	if !errors.Is(err, ErrDisabled) || stream != nil || s.bus.SubscriberCount() != 0 {
		t.Fatalf("failed snapshot retained subscription: %v", err)
	}

	live, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { live.StartBackgroundSync(t.Context()) })
	}
	if err := live.Close(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if n := live.EnqueueWatchlistSync([]WatchlistItem{{Venue: VenueHyperliquid, Symbol: "BTC"}}, "closed"); n != 0 {
		t.Fatal("queued after shutdown")
	}
}

func TestMarketSubscriptionCancelledDuringJoin(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var joining bool
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, EnabledProviders: func() Providers {
		if joining {
			cancel()
		}
		return Providers{VenueHyperliquid: true}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	add := func(c context.Context) (func(), error) {
		return s.SubscribeTopic(c, "price", Filter{Venue: VenueHyperliquid, Symbol: "BTC"}, func(string, Event) ([]byte, error) { return nil, nil }, func([]byte) {})
	}
	release, err := add(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	joining = true
	extra, err := add(ctx)
	if extra != nil {
		extra()
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled join: %v", err)
	}
}

func TestMarketRecorderProviderIdentity(t *testing.T) {
	cfg := DefaultRecorderConfig()
	cfg.Symbols = []RecorderTarget{{Venue: VenueHyperliquid, Symbol: "BTC"}, {Venue: VenueHyperliquid, Symbol: "BTC-PERP"}, {Venue: VenueHyperliquidTestnet, Symbol: "BTC"}, {Venue: VenueSolana, Symbol: "Abc"}, {Venue: VenueSolana, Symbol: "abc"}}
	got, err := NormalizeRecorderConfig(cfg)
	if err != nil || len(got.Symbols) != 4 || got.Symbols[0].Symbol != "BTC" || got.Symbols[1].Venue != VenueHyperliquidTestnet {
		t.Fatalf("recorder identities %+v %v", got.Symbols, err)
	}
}

func TestMarketReplayPartialObservation(t *testing.T) {
	bar := Candle{Time: 60, Open: 1, Low: 1, High: 2, Close: 2}
	for _, tc := range []struct {
		stamp, now int64
		want       int
	}{{0, 90, 0}, {91, 90, 0}, {90, 90, 1}, {0, 120, 1}} {
		bar.AvailableAt = tc.stamp
		got, err := DecisionCandles([]Candle{bar}, "1m", 0, tc.now, 1, false)
		if err != nil || len(got) != tc.want {
			t.Errorf("%+v: %+v %v", tc, got, err)
		}
	}
}

func TestMarketForwardReceiptCutoff(t *testing.T) {
	rows := []Candle{{Time: 60, Open: 1, Low: 1, High: 2, Close: 2}}
	for _, received := range []int64{90, 91} {
		got, err := ForwardCandles(rows, "1m", 90, received, 1)
		if err != nil || rows[0].AvailableAt != 0 || (received == 90 && (len(got) != 1 || got[0].AvailableAt != 90)) || (received == 91 && len(got) != 0) {
			t.Fatalf("received %d: %+v %v", received, got, err)
		}
	}
}

func TestMarketTradeReaderScopes(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, EnabledProviders: func() Providers { return Providers{VenueHyperliquid: true} }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	open := HistoryReader(func() (*Service, error) { return s, nil })
	loaded := LoadedFeed(func() *Service { return s })
	ctx := WithTradeMarketVenue(t.Context(), VenueHyperliquidTestnet)
	inst, book, err := open.Depth(ctx, VenueHyperliquid, "BTC")
	if err != nil || inst.Venue != VenueHyperliquidTestnet || book.Venue != inst.Venue {
		t.Fatalf("depth %q %q %v", inst.Venue, book.Venue, err)
	}
	if _, _, err = open.Depth(ctx, VenueLighter, "UNKNOWN"); !errors.Is(err, ErrDisabled) {
		t.Errorf("disabled depth catalog: %v", err)
	}
	if _, err = open.Standard(ctx, VenueLighter, "BTC", "1m", 4); !errors.Is(err, ErrDisabled) {
		t.Errorf("disabled history: %v", err)
	}
	if rate := loaded.PaperInstrument(ctx, VenueHyperliquid, "BTC-PERP").Funding8hRate * 10000; rate != 1 {
		t.Errorf("funding %v", rate)
	}
	if _, _, ok := loaded.Top(ctx, VenueHyperliquid, "BTC"); !ok {
		t.Error("missing top")
	}
	if _, _, ok := open.Top(ctx, VenueHyperliquid, "BTC"); !ok {
		t.Error("review did not load top")
	}
	if _, _, ok := LoadedFeed(func() *Service { return nil }).Top(ctx, VenueHyperliquid, "BTC"); ok {
		t.Error("missing book accepted")
	}
}

func TestMarketReplayStream(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range []url.Values{
		{"venue": {"hyperliquid"}, "symbol": {"BTC"}, "interval": {"1m"}, "to": {"1700000000"}},
		{"subs": {"hyperliquid:BTC:1m"}, "to": {""}},
	} {
		stream, _, err := s.OpenChartQuery(t.Context(), q)
		if stream != nil {
			stream.Close()
		}
		if err == nil || s.bus.SubscriberCount() != 0 {
			t.Errorf("replay cutoff opened live chart for %v", q)
		}
	}
}

func TestMarketReplayLiquidationWindow(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const cutoff = 1700000000000
	event := LiquidationEvent{ID: "recorded", Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC", Time: cutoff, AvailableAtMs: cutoff, Side: "short", Price: 10, Size: 1, NotionalUSD: 10}
	later, live := event, event
	later.ID, later.Time, later.AvailableAtMs = "future", cutoff+1, cutoff+1
	live.ID, live.Time = "live", cutoff-1
	s.cache.AppendLiquidation(live)
	if err := s.store.InsertRecordedLiquidations(t.Context(), []LiquidationEvent{event, later}); err != nil {
		t.Fatal(err)
	}
	got, err := s.QueryLiquidations(t.Context(), "BTC", VenueHyperliquid, cutoff-1000, cutoff, 10)
	if err != nil || len(got) != 1 || got[0].ID != event.ID {
		t.Fatalf("recorded cutoff got %+v, %v", got, err)
	}
	points, err := s.QueryMarketPoints(t.Context(), MarketPointsQuery{Dataset: "liquidations", Venue: VenueHyperliquid, Base: "BTC", From: cutoff/1000 - 1, To: cutoff / 1000, Limit: 10})
	if err != nil || points.Source != "recorder-sqlite" || len(points.Points) != 1 || points.Points[0].Meta["id"] != event.ID {
		t.Fatalf("historical points got %+v, %v", points, err)
	}
	if _, err := s.QueryLiquidations(t.Context(), "BTC", VenueHyperliquid, 0, -1, 10); err == nil {
		t.Error("negative cutoff treated as an unbounded read")
	}
}

func TestMarketTopicSnapshotSelection(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.topicSnapshot(Filter{Type: "candle"}) != nil {
		t.Fatal("a candle feed scheduled an extra initial read")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, kind := range []string{"allmids", "composite"} {
		read := s.topicSnapshot(Filter{Type: kind, Venue: VenueHyperliquid, Symbol: "BTC"})
		if read == nil {
			t.Fatalf("%s has no initial read", kind)
		}
		if _, ok := read(ctx); ok {
			t.Errorf("%s delivered after disconnect", kind)
		}
	}
}

func TestMarketPaneGapScope(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	stream := ChartStream{service: s, filters: []Filter{{Type: "candle", Venue: VenueHyperliquid, Symbol: "BTC", Interval: "1m", Style: "heikin_ashi"}, {Type: "trade", Venue: VenueHyperliquid, Symbol: "ETH"}}}
	bar := Event{Type: "candle", Venue: VenueHyperliquid, Symbol: "BTC", Interval: "1m", Style: StyleStandard, Gap: true}
	stream.Dispatch(bar, func(Event) bool { t.Fatal("unexpected derived candle"); return true })
	stream.Dispatch(Event{Type: "trade", Venue: VenueHyperliquid, Symbol: "ETH"}, func(e Event) bool {
		if e.Gap {
			t.Error("BTC gap transferred to ETH")
		}
		return true
	})
	s.cache.UpsertCandles(bar.Venue, bar.Symbol, bar.Interval, []Candle{{Time: 60, Open: 1, High: 2, Low: 1, Close: 2, Volume: 1}})
	bar.Gap = false
	delivered := false
	stream.Dispatch(bar, func(e Event) bool {
		delivered = true
		if !e.Gap {
			t.Error("missing BTC gap")
		}
		return true
	})
	if !delivered {
		t.Error("missing derived recovery bar")
	}
}

func TestMarketPaneSourceIdentity(t *testing.T) {
	for _, key := range []string{"venue", "network", "symbol", "interval", "subs"} {
		q := url.Values{"venue": {VenueHyperliquid}, "symbol": {"BTC"}, "interval": {"1m"}}
		q[key] = []string{q.Get(key), "other"}
		if _, err := ParseChartFilters(q); err == nil {
			t.Errorf("duplicate %s selected silently", key)
		}
	}
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.GetOrderbookHeatmap(t.Context(), VenueHyperliquid, "BTC", 0, -1, 10); err == nil {
		t.Error("invalid replay cutoff used live depth")
	}
}

func TestMarketPaneMintIdentity(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, b := "Abcdef123", "abcdef123"
	if s.cache.shard(VenueSolana, a, true) == s.cache.shard(VenueSolana, b, true) {
		t.Error("case-distinct mint shards collapsed")
	}
	ch, release := s.Subscribe(Filter{Type: "trade", Venue: VenueSolana, Symbol: a})
	defer release()
	if s.BusHasSubscribers(Event{Type: "trade", Venue: VenueSolana, Symbol: b}) {
		t.Error("foreign mint has subscribers")
	}
	for _, symbol := range []string{b, a} {
		s.Publish(Event{Type: "trade", Venue: VenueSolana, Symbol: symbol})
	}
	select {
	case e := <-ch:
		if e.Symbol != a {
			t.Error("cross-mint event", e.Symbol)
		}
	default:
		t.Error("expected matching mint")
	}
	if canonicalShardKey(VenueHyperliquid, "btc-perp") != canonicalShardKey(VenueHyperliquid, "BTC") {
		t.Fatal("lost ticker alias")
	}
}

func TestMarketRecorderLiquidationScope(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true, EnabledProviders: func() Providers { return Providers{VenueLighter: true} }}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err = s.UpdateRecorderConfig(ctx, RecorderConfig{Enabled: true, Symbols: []RecorderTarget{{Venue: VenueLighter, Symbol: "BTC"}}, RecordLiquidations: true}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []LiquidationEvent{
		{ID: "other", Venue: VenueLighter, Symbol: "ETH", Base: "ETH"},
		{ID: "test", Venue: VenueLighterTestnet, Symbol: "BTC", Base: "BTC"},
		{ID: "disabled", Venue: VenueBybit, Symbol: "BTCUSDT", Base: "BTC"},
		{ID: "kept", Venue: VenueLighter, Symbol: "BTC", Base: "BTC"},
	} {
		e.Size = 1
		e.Price = 10
		e.Time = time.Now().UnixMilli()
		s.Publish(Event{Type: "liquidation", Venue: e.Venue, Symbol: e.Base, Payload: e})
	}
	s.StopRecorder()
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.store.QueryRecordedLiquidations(ctx, "", "", 0, 0, 10)
	if err != nil || len(rows) != 1 || rows[0].ID != "kept" {
		t.Fatalf("wrong recorded liquidation scope: %+v %v", rows, err)
	}
}

func TestMarketPaneSnapshotOrdering(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	entered, unblock := make(chan struct{}), make(chan struct{})
	frames := make(chan string, 3)
	encode := func(_ string, ev Event) ([]byte, error) {
		if ev.Timestamp == 1 {
			return []byte("live"), nil
		}
		close(entered)
		<-unblock
		return []byte("initial"), nil
	}
	release, err := s.SubscribeTopic(t.Context(), "allmids:hyperliquid", Filter{Type: "allmids", Venue: VenueHyperliquid}, encode, func(b []byte) { frames <- string(b) })
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	select {
	case <-entered:
	case <-time.After(time.Second):
		close(unblock)
		s.Close()
		t.Fatal("initial snapshot missing")
	}
	s.Publish(Event{Type: "allmids", Venue: VenueHyperliquid, Timestamp: 1})
	select {
	case v := <-frames:
		if v != "live" {
			t.Error(v)
		}
	case <-time.After(time.Second):
		t.Error("snapshot stalled live stream")
	}
	close(unblock)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s.topics.mu.Lock()
	if len(s.topics.active) != 0 {
		t.Error("closed workspace retained listener")
	}
	s.topics.mu.Unlock()
	if len(frames) != 0 {
		t.Error("stale snapshot after live update")
	}
}

func TestMarketEvaluatorDelivery(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var f EvaluatorFeeds
	f.Attach(s)
	defer f.Close()
	ctx := t.Context()
	ev := Event{Type: "trade", Venue: VenueLighter, Symbol: "BTC", Timestamp: 5000, Payload: TradeTick{Time: 4000, Price: 12}}
	s.bus.Publish(ev)
	select {
	case ev = <-f.Events:
	case <-time.After(time.Second):
		t.Fatal("missing tick")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if f.Observe(canceled, s, ev, true).Price != 0 {
		t.Fatal("stale tick")
	}
	if u := f.Observe(ctx, s, ev, true); u.Price != 12 || u.AtSec != 4 {
		t.Fatalf("valid tick %+v", u)
	}
	if f.Observe(ctx, s, ev, true).Price != 0 {
		t.Fatal("duplicate")
	}
	ev.Delivery += 2
	if u := f.Observe(ctx, s, ev, true); u.Price != 0 || !u.Refresh {
		t.Fatal("missing delivery must refresh without price")
	}
	ev.Type = "allmids"
	m := AllMidsPayload{Venue: VenueHyperliquid, Timestamp: 4000, Mids: map[string]float64{"BTC": 12}}
	ev.Payload = m
	ev.Delivery++
	if f.Observe(ctx, s, ev, true).Mids != nil {
		t.Fatal("wrong venue")
	}
	m.Venue = ev.Venue
	ev.Payload = m
	ev.Delivery++
	ev.Gap = true
	if u := f.Observe(ctx, s, ev, true); u.Mids != nil || !u.Refresh {
		t.Fatal("mid gap")
	}
	ev.Delivery++
	ev.Gap = false
	if u := f.Observe(ctx, s, ev, true); u.Mids["BTC"] != 12 || u.AtSec != 4 {
		t.Fatal("missing mids after gap")
	}
	f.Observe(ctx, s, Event{}, false)
	f.Attach(s)
	if f.Events != nil || s.bus.SubscriberCount() != 0 {
		t.Fatal("closed source reattached")
	}
}

func BenchmarkEvaluatorTick(b *testing.B) {
	s := new(Service)
	f := EvaluatorFeeds{source: s, Events: make(chan Event)}
	ev := Event{Type: "trade", Venue: VenueLighter, Symbol: "BTC", Timestamp: 5000, Payload: TradeTick{Time: 4000, Price: 12}}
	ctx := b.Context()
	b.ReportAllocs()
	for b.Loop() {
		ev.Delivery++
		if f.Observe(ctx, s, ev, true).Price != 12 {
			b.Fatal("tick dropped")
		}
	}
}

func TestD3IncompleteSnapshotKeepsLeases(t *testing.T) {
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	var f EvaluatorFeeds
	defer f.Close()
	opens := 0
	open := func() (*Service, error) { opens++; return svc, nil }
	alerts := func(context.Context) ([][2]string, error) { return [][2]string{{VenueHyperliquid, "BTC"}}, nil }
	f.RefreshTargets(t.Context(), open, alerts, nil)
	f.RefreshTargets(t.Context(), open, alerts, func(context.Context) ([][2]string, error) { return nil, context.DeadlineExceeded })
	if len(f.leases) != 1 || opens != 1 {
		t.Fatal("partial snapshot changed leases")
	}
	f.RefreshTargets(t.Context(), open, nil, nil)
	if len(f.leases) != 0 || opens != 1 {
		t.Fatal("empty snapshot did not release leases")
	}
}

func repeatedChartFilters() []Filter {
	f := Filter{Venue: VenueHyperliquid, Symbol: "BTC", Type: "candle", Style: StyleStandard, Interval: "1h"}
	alt := f
	alt.Style = "heikin_ashi"
	return []Filter{f, alt, alt, f, alt, f, f, alt}
}

func TestMarketSharedRollupWithinChart(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f := repeatedChartFilters()
	first, err := s.OpenChart(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := s.OpenChart(t.Context(), f[:1])
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	sb := s.cache.shard(f[0].Venue, f[0].Symbol, false)
	check := func(want int) {
		t.Helper()
		sb.mu.Lock()
		defer sb.mu.Unlock()
		if got := sb.intervalRefs["1h"]; got != want {
			t.Errorf("one lease per chart: got %d, want %d", got, want)
		}
	}
	check(2)
	if len(first.filters) != 2 {
		t.Errorf("want two distinct displays, got %d", len(first.filters))
	}
	first.Close()
	first.Close()
	check(1)
	second.Close()
	check(0)
}

func BenchmarkChartSubscriptions(b *testing.B) {
	s, err := NewService(Config{DataDir: b.TempDir(), FixtureMode: true})
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	f := repeatedChartFilters()
	b.ReportAllocs()
	for b.Loop() {
		view, err := s.OpenChart(b.Context(), f)
		if err != nil {
			b.Fatal(err)
		}
		view.Close()
	}
}

func TestBlock3VenueTerms(t *testing.T) {
	hl, e := parseHyperliquidMetaAndAssetCtxsForVenue(VenueHyperliquidTestnet, []byte(`[{"universe":[{"name":"BTC","maxLeverage":20,"marginTableId":56}],"marginTables":[[56,{"marginTiers":[{"lowerBound":"0","maxLeverage":20},{"lowerBound":"500","maxLeverage":10}]}]]},[{"oraclePx":"95","markPx":"100","funding":"0"}]]`), 1800000000)
	if e != nil || len(hl) != 1 {
		t.Fatal(e)
	}
	lt, _, e := ParseLighterOrderBookDetailsForVenue([]byte(`{"order_book_details":[{"symbol":"BTC","status":"active","market_id":1,"mark_price":"101","last_trade_price":"90","maintenance_margin_fraction":120,"funding_rate":"-0.0002"}]}`), VenueLighterTestnet, 1800000000)
	if e != nil || len(lt) != 1 {
		t.Fatal(e)
	}
	if lt[0].MarkPrice != 101 || lt[0].FundingRate != -.0002 {
		t.Errorf("Lighter mark=%v rate=%v", lt[0].MarkPrice, lt[0].FundingRate)
	}
	for i, m := range []Instrument{hl[0], lt[0]} {
		b, _ := json.Marshal(m)
		var v struct {
			Maintenance  []struct{ From, Rate float64 }
			FundingKnown bool
		}
		if e := json.Unmarshal(b, &v); e != nil || !v.FundingKnown || len(v.Maintenance) != 2-i || v.Maintenance[0].Rate != []float64{.025, .012}[i] {
			t.Errorf("venue %v incomplete %v", i, v)
		}
	}
}

func TestBlock3LiveFunding(t *testing.T) {
	s := &Service{lighterLiveStats: map[string]map[string]LighterMarketStats{VenueLighter: {"BTC": {MarkPrice: 101, FundingKnown: true, FundingRate: 0, UpdatedAtSec: 20}}}}
	inst := Instrument{Symbol: "BTC", MarkPrice: 100, FundingRate: .1, FundingKnown: true, Funding8hRate: .8, UpdatedAt: 10}
	get := func() Instrument { return s.applyLighterLiveStatsOverlay(VenueLighter, []Instrument{inst})[0] }
	if p := get(); !p.FundingKnown || p.FundingRate != 0 || p.Funding8hRate != 0 {
		t.Fatal("old rate persisted")
	}
}

// Hold the shared encoder while the bus overflows. The first surviving
// frame must warn the reader, even before the tail's overflow marker.
func TestMarketTopicBackpressure(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f := Filter{Type: "trade", Venue: VenueHyperliquid, Symbol: "BTC"}
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	frames := make(chan Event, 80)
	encode := func(_ string, e Event) ([]byte, error) {
		if e.Timestamp == 1 {
			close(entered)
			<-release
		}
		if e.Timestamp == 72 {
			return nil, errors.New("encoding failed")
		}
		return json.Marshal(e)
	}
	stop, err := s.SubscribeTopic(t.Context(), "trade:hyperliquid:BTC", f, encode, func(b []byte) {
		var e Event
		if err := json.Unmarshal(b, &e); err != nil {
			t.Error(err)
		}
		frames <- e
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	defer unblock()
	publish := func(i int64) { s.Publish(Event{Type: f.Type, Venue: f.Venue, Symbol: f.Symbol, Timestamp: i}) }
	publish(1)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("missing first event")
	}
	for i := int64(2); i <= 71; i++ {
		publish(i)
	}
	unblock()
	check := func(ts int64, gap bool) {
		t.Helper()
		select {
		case e := <-frames:
			if e.Timestamp != ts || e.Gap != gap {
				t.Errorf("want timestamp %d gap %v, got %d gap %v", ts, gap, e.Timestamp, e.Gap)
			}
		case <-time.After(time.Second):
			t.Fatal("missing event", ts)
		}
	}
	check(1, false)
	for i := int64(8); i <= 71; i++ {
		check(i, i == 8 || i >= 66)
	}
	publish(72)
	publish(73)
	publish(74)
	check(73, true)
	check(74, false)
}

// A replacement tab must not receive buffered data from before it joined.
// Keep the original listener in one case to verify that it still drains.
func TestMarketTopicLateJoin(t *testing.T) {
	for _, keep := range []bool{false, true} {
		name := "replace"
		if keep {
			name = "overlap"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				f := Filter{Type: "trade", Venue: VenueHyperliquid, Symbol: "BTC"}
				gate := make(chan struct{})
				unblock := sync.OnceFunc(func() { close(gate) })
				var encoded int
				encode := func(_ string, e Event) ([]byte, error) {
					encoded++
					if e.Timestamp == 1 {
						<-gate
					}
					return []byte{byte(e.Timestamp)}, nil
				}
				join := func(dst *[]byte) func() {
					stop, err := s.SubscribeTopic(t.Context(), "trade:hyperliquid:BTC", f, encode, func(data []byte) { *dst = append(*dst, data...) })
					if err != nil {
						t.Fatal(err)
					}
					return stop
				}
				var old, fresh []byte
				first := join(&old)
				defer first()
				defer unblock()
				publish := func(n int64) { s.Publish(Event{Type: f.Type, Venue: f.Venue, Symbol: f.Symbol, Timestamp: n}) }
				publish(1)
				synctest.Wait()
				for i := int64(2); i <= 65; i++ {
					publish(i)
				}
				next := join(&fresh)
				defer next()
				if !keep {
					first()
				}
				unblock()
				synctest.Wait()
				publish(66)
				synctest.Wait()
				t.Logf("encoded=%d original=%d new=%d", encoded, len(old), len(fresh))
				if len(fresh) != 1 || fresh[0] != 66 {
					t.Error("pre-join frames reached new tab")
				}
				if keep {
					if len(old) != 66 || encoded != 66 {
						t.Fatal("lost delivery or duplicate encode")
					}
					for i, v := range old {
						if int(v) != i+1 {
							t.Fatal("out of order")
						}
					}
				} else if len(old) != 0 || encoded != 2 {
					t.Error("retired listener delivered or backlog encoded")
				}
			})
		})
	}
}

func TestMarketMidsLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const v = VenueHyperliquidTestnet
		s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		h := s.hub
		h.midsFlushWindow = time.Second
		vr := &venueRunner{venue: v, running: true, socket: true, streams: map[string]*StreamHealth{"BTC": {}}}
		h.venues[v] = vr
		var f EvaluatorFeeds
		f.Attach(s)
		defer f.Close()
		update := func(px float64) { h.ingestAllMids(v, map[string]float64{"BTC": px}) }
		read := func(want float64, gap bool) {
			t.Helper()
			if len(f.Events) != 1 {
				t.Errorf("expected one frame for %g gap=%v, got %d", want, gap, len(f.Events))
				return
			}
			ev := <-f.Events
			u := f.Observe(t.Context(), s, ev, true)
			if u.Refresh != gap || u.Price != 0 || u.Mids["BTC"] != want || gap && (u.Mids != nil || ev.Payload != nil) {
				t.Errorf("unexpected update %+v", u)
			}
		}
		first, second := h.retain(v, "", ""), h.retain(v, "", "")
		update(100)
		first()
		time.Sleep(time.Second)
		synctest.Wait()
		read(100, false)
		update(101)
		second()
		update(102)
		if _, _, ok := s.cache.GetAllMids(v); ok || vr.mids != nil {
			t.Error("unleased feed retained mids")
		}
		again := h.retain(v, "", "")
		defer again()
		time.Sleep(500 * time.Millisecond)
		update(103)
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if len(f.Events) != 0 {
			t.Error("retired timer crossed rejoin")
			<-f.Events
		}
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		read(103, false)
		update(104)
		h.dropped(vr, 0)
		h.dropped(vr, 0)
		if _, _, ok := s.cache.GetAllMids(v); ok {
			t.Error("pre-drop cache survived")
		}
		read(0, true)
		time.Sleep(time.Second)
		synctest.Wait()
		if len(f.Events) != 0 {
			t.Error("old diff published after drop")
			<-f.Events
		}
		vr.socket = true
		h.subscribed(t.Context(), vr, 0)
		// A display seed is not an evaluator observation.
		_, revision := s.cache.midsSnapshot(v, 0)
		if _, ok := s.cache.mergeMids(v, map[string]float64{"BTC": 104}, time.Now().UnixMilli(), &revision, true); !ok {
			t.Fatal("seed rejected")
		}
		update(104)
		time.Sleep(time.Second)
		synctest.Wait()
		read(104, false)
		_, prior := s.cache.midsSnapshot(v, 0)
		update(104)
		if _, ok := s.cache.mergeMids(v, map[string]float64{"BTC": 99}, time.Now().UnixMilli(), &prior, true); ok {
			t.Error("duplicate live observation lost to older HTTP response")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if len(f.Events) != 0 {
			t.Error("unchanged live price emitted twice")
		}
	})
}

func TestMarketMidsLateRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const v = VenueHyperliquidTestnet
		gate := make(chan struct{})
		s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) {
			<-gate
			return jsonResponse(200, `{"BTC":"99"}`), nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		h := s.hub
		vr := &venueRunner{venue: v, running: true, socket: true, streams: map[string]*StreamHealth{"": {}}, allMidsRefs: 1}
		h.venues[v] = vr
		result := make(chan AllMidsPayload, 1)
		go func() { m, _ := s.GetAllMids(t.Context(), v); result <- m }()
		synctest.Wait()
		h.dropped(vr, 0)
		vr.socket = true
		h.ingestAllMids(v, map[string]float64{"BTC": 101})
		close(gate)
		if p := <-result; p.Mids["BTC"] != 101 || p.Full {
			t.Errorf("expected only the fresh partial update: %+v", p)
		}
		if m, _, ok := s.cache.GetAllMids(v); !ok || m["BTC"] != 101 {
			t.Errorf("late response replaced live mid: %v", m)
		}
	})
}

func TestMarketMidsConcurrentSeed(t *testing.T) {
	for _, mode := range []string{"live", "shared", "partial", "drop"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const v = VenueHyperliquidTestnet
				gate := make(chan struct{})
				var calls atomic.Int32
				s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
					var req struct{ Dex string }
					if e := json.NewDecoder(r.Body).Decode(&req); e != nil {
						return nil, e
					}
					calls.Add(1)
					<-gate
					if req.Dex != "" {
						if mode == "partial" {
							return jsonResponse(200, `{}`), nil
						}
						return jsonResponse(200, `{"xyz:GOLD":"42"}`), nil
					}
					return jsonResponse(200, `{"BTC":"99","ETH":"55"}`), nil
				})})
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				s.hlCatalogCache.set(hlCatalogCacheKey(v), hlCatalog{dexNames: []string{"xyz"}}, time.Minute)
				h := s.hub
				vr := &venueRunner{venue: v, running: true, socket: true, streams: map[string]*StreamHealth{"": {}}, allMidsRefs: 1}
				h.venues[v] = vr
				// An expired ETH price must be refreshed even if BTC moves.
				if mode == "live" {
					s.cache.UpdateAllMids(v, map[string]float64{"ETH": 12, "BTC": 101}, time.Now().Add(-time.Minute).UnixMilli())
				}
				results := make(chan AllMidsPayload, 4)
				read := func() {
					m, e := s.GetAllMids(t.Context(), v)
					if e != nil {
						t.Error(e)
					}
					results <- m
				}
				for range 3 {
					go read()
				}
				synctest.Wait()
				if mode == "drop" {
					h.dropped(vr, 0)
					vr.socket = true
				}
				if mode == "live" || mode == "drop" {
					h.ingestAllMids(v, map[string]float64{"BTC": 101})
				}
				// The fourth reader can join after an unchanged live tick.
				// Across a disconnect it must see only the new generation.
				go read()
				synctest.Wait()
				close(gate)
				synctest.Wait()
				if calls.Load() != 2 {
					t.Fatalf("provider calls=%d", calls.Load())
				}
				for i := range 4 {
					m := <-results
					if i == 0 {
						t.Logf("calls=%d full=%t prices=%v", calls.Load(), m.Full, m.Mids)
					}
					want := 99.0
					if mode == "live" || mode == "drop" {
						want = 101
					}
					if m.Full != (mode == "live" || mode == "shared") || m.Mids["BTC"] != want || (mode != "drop" && m.Mids["ETH"] != 55) || (mode == "drop" && len(m.Mids) != 1) || (m.Full && m.Mids["xyz:GOLD"] != 42) {
						t.Errorf("reader %d: %+v", i, m)
					}
					if i == 0 && m.Mids != nil {
						m.Mids["BTC"] = 1
					}
				}
				hit, e := s.GetAllMids(t.Context(), v)
				if e != nil || hit.Mids["BTC"] == 1 || hit.Full != (mode == "live" || mode == "shared") || calls.Load() != 2 {
					t.Errorf("cache=%+v err=%v calls=%d", hit, e, calls.Load())
				}
			})
		})
	}
}

func TestMarketMidsProviderRecovery(t *testing.T) {
	for _, failure := range []string{"primary", "secondary", "offline"} {
		t.Run(failure, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const v = VenueHyperliquidTestnet
				var calls, weight atomic.Int64
				var gate, secondary chan struct{}
				var stage int
				s, err := NewService(Config{DataDir: t.TempDir(), AdmitAttempt: func(_, _, _ string, w int64) error { weight.Add(w); return nil }, HTTPTransport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
					var q struct{ Dex string }
					if e := json.NewDecoder(req.Body).Decode(&q); e != nil {
						return nil, e
					}
					calls.Add(1)
					<-gate
					if stage == 1 {
						if failure == "offline" {
							return nil, errors.New("offline")
						}
						if (failure == "primary") == (q.Dex == "") {
							r := jsonResponse(429, "")
							r.Header.Set("Retry-After", "30")
							return r, nil
						}
						if q.Dex != "" {
							<-secondary
							return jsonResponse(200, `{"xyz:GOLD":"43"}`), nil
						}
						return jsonResponse(200, `{"BTC":"101"}`), nil
					}
					if q.Dex != "" {
						return jsonResponse(200, `{"xyz:GOLD":"42"}`), nil
					}
					return jsonResponse(200, `{"BTC":"100","ETH":"55"}`), nil
				})})
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				s.hlCatalogCache.set(hlCatalogCacheKey(v), hlCatalog{dexNames: []string{"xyz"}}, time.Minute)
				read := func(phase int) AllMidsPayload {
					t.Helper()
					stage = phase
					gate = make(chan struct{})
					result := make(chan AllMidsPayload, 4)
					secondary = make(chan struct{})
					reader := func() {
						p, e := s.GetAllMids(t.Context(), v)
						if e != nil {
							t.Error(e)
						}
						result <- p
					}
					for range 3 {
						go reader()
					}
					synctest.Wait()
					if phase == 2 {
						s.cache.UpdateAllMids(v, map[string]float64{"BTC": 110}, time.Now().UnixMilli())
					}
					// Join after the primary 429 while its sibling is still pending.
					late := phase == 1 && failure == "primary"
					if !late {
						go reader()
						synctest.Wait()
					}
					close(gate)
					synctest.Wait()
					if late {
						go reader()
						synctest.Wait()
					}
					close(secondary)
					synctest.Wait()
					p := <-result
					for range 3 {
						other := <-result
						if p.Full != other.Full || !maps.Equal(p.Mids, other.Mids) {
							t.Fatal("inconsistent readers")
						}
					}
					t.Logf("phase=%d full=%t mids=%v calls=%d weight=%d", phase, p.Full, p.Mids, calls.Load(), weight.Load())
					return p
				}
				seed := read(0)
				if !seed.Full || len(seed.Mids) != 3 {
					t.Fatal(seed)
				}
				time.Sleep(5 * time.Second)
				if failure == "offline" {
					s.cache.UpdateAllMids(v, map[string]float64{"BTC": 106}, time.Now().UnixMilli())
				}
				degraded := read(1)
				if degraded.Full {
					t.Error("outage appeared complete")
				}
				switch failure {
				case "offline":
					if degraded.Timestamp != seed.Timestamp || degraded.Mids["BTC"] != 106 {
						t.Errorf("mixed-age fallback lost live BTC or refreshed untouched prices: %+v", degraded)
					}
				case "primary", "secondary":
					want := map[string]float64{"BTC": 101}
					if failure == "primary" {
						want = map[string]float64{"xyz:GOLD": 43}
					}
					if !maps.Equal(degraded.Mids, want) {
						t.Error("failed source presented as fresh or valid sibling lost")
					}
					time.Sleep(29 * time.Second)
					read(1)
					if calls.Load() != 4 || weight.Load() != 8 {
						t.Fatal("cooldown dispatched or billed work")
					}
					s.cache.UpdateAllMids(v, map[string]float64{"BTC": 109}, time.Now().UnixMilli())
					time.Sleep(time.Second)
				}
				recovered := read(2)
				if !recovered.Full || recovered.Mids["BTC"] != 110 || recovered.Mids["ETH"] != 55 || recovered.Mids["xyz:GOLD"] != 42 || calls.Load() != 6 || weight.Load() != 12 {
					t.Error("incomplete recovery or duplicate attempts")
				}
				time.Sleep(4 * time.Second)
				s.cache.UpdateAllMids(v, map[string]float64{"BTC": 111, "ETH": 55, "xyz:GOLD": 42}, time.Now().UnixMilli())
				time.Sleep(time.Second)
				hit, err := s.GetAllMids(t.Context(), v)
				if err != nil || !hit.Full || hit.Mids["BTC"] != 111 || calls.Load() != 6 {
					t.Errorf("redundant refresh after complete live update: %+v err=%v calls=%d", hit, err, calls.Load())
				}
			})
		})
	}
}

func TestMarketMidsColdCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int64
		s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			r := jsonResponse(429, "")
			r.Header.Set("Retry-After", time.Now().UTC().Add(30*time.Second).Format(http.TimeFormat))
			return r, nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		for _, seconds := range []int{30, 1} {
			_, err = s.GetAllMids(t.Context(), VenueHyperliquidTestnet)
			var limited *RateLimitError
			if !errors.As(err, &limited) || limited.RetryAfter != time.Duration(seconds)*time.Second || calls.Load() != 1 {
				t.Fatalf("hint=%v attempts=%d", err, calls.Load())
			}
			time.Sleep(29 * time.Second)
		}
	})
}

func TestMarketMidsSubscriptionCooldownCycles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const v = VenueHyperliquidTestnet
		const tabs = 8
		var calls, weight atomic.Int64
		var cycle int
		var outage bool
		var gate chan struct{}
		s, err := NewService(Config{
			DataDir:      t.TempDir(),
			AdmitAttempt: func(_, _, _ string, w int64) error { weight.Add(w); return nil },
			HTTPTransport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
				var q struct{ Dex string }
				if err := json.NewDecoder(req.Body).Decode(&q); err != nil {
					return nil, err
				}
				calls.Add(1)
				<-gate
				if outage {
					if (q.Dex == "") == (cycle%2 == 0) {
						r := jsonResponse(429, "")
						r.Header.Set("Retry-After", "5")
						return r, nil
					}
					time.Sleep(4 * time.Second)
				}
				if q.Dex != "" {
					return jsonResponse(200, `{"xyz:GOLD":"42"}`), nil
				}
				return jsonResponse(200, `{"BTC":"100","ETH":"55"}`), nil
			}),
		})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.hlCatalogCache.set(hlCatalogCacheKey(v), hlCatalog{dexNames: []string{"xyz"}}, time.Minute)
		// Keep a synthetic socket leased across tab churn without dialing.
		vr := &venueRunner{venue: v, running: true, socket: true, streams: map[string]*StreamHealth{}}
		s.hub.venues[v] = vr
		release := s.AcquireAllMids(v)
		defer release()
		encode := func(_ string, e Event) ([]byte, error) { return json.Marshal(e.Payload) }
		wave := func(wantCalls, stamp int64, wait time.Duration, want map[string]float64) {
			t.Helper()
			gate = make(chan struct{})
			frames := make(chan []byte, tabs)
			for range tabs {
				stop, err := s.SubscribeTopic(t.Context(), "allmids:"+v, Filter{Type: "allmids", Venue: v}, encode, func(b []byte) { frames <- b })
				if err != nil {
					t.Fatal(err)
				}
				defer stop()
			}
			synctest.Wait()
			if !outage {
				s.cache.UpdateAllMids(v, map[string]float64{"BTC": want["BTC"]}, time.Now().UnixMilli())
			}
			close(gate)
			synctest.Wait()
			if wait > 0 {
				time.Sleep(wait)
				synctest.Wait()
			}
			if len(frames) != tabs || calls.Load() != wantCalls || weight.Load() != wantCalls*2 {
				t.Fatalf("cycle=%d outage=%t frames=%d attempts=%d want=%d weight=%d", cycle, outage, len(frames), calls.Load(), wantCalls, weight.Load())
			}
			for range tabs {
				var got AllMidsPayload
				if err := json.Unmarshal(<-frames, &got); err != nil || got.Timestamp != stamp || got.Full == outage || !maps.Equal(got.Mids, want) {
					t.Fatalf("cycle=%d snapshot=%+v err=%v", cycle, got, err)
				}
			}
		}
		for cycle = 0; cycle < 4; cycle++ {
			outage = true
			partial := map[string]float64{"xyz:GOLD": 42}
			if cycle%2 != 0 {
				partial = map[string]float64{"BTC": 100, "ETH": 55}
			}
			n := int64(4*cycle + 2)
			start := time.Now().UnixMilli()
			wave(n, start, 4*time.Second, partial)
			time.Sleep(time.Second - time.Millisecond)
			wave(n, start, 0, partial)
			time.Sleep(time.Millisecond)
			outage = false
			wave(n+2, start+5000, 0, map[string]float64{"BTC": float64(110 + cycle), "ETH": 55, "xyz:GOLD": 42})
			time.Sleep(5 * time.Second)
		}
		release()
		synctest.Wait()
		if vr.allMidsRefs != 0 || len(s.topics.active) != 0 {
			t.Fatal("retained subscription")
		}
		t.Logf("cycles=%d snapshots=%d attempts=%d weight=%d refs=%d", cycle, cycle*3*tabs, calls.Load(), weight.Load(), vr.allMidsRefs)
	})
}

func TestMarketMidsOutageReconnectChurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const v = VenueHyperliquidTestnet
		var calls, encodes atomic.Int32
		// The delayed HTTP response from the retired feed contains a full market list.
		prices := map[string]string{"xyz:GOLD": "1"}
		for i := range 255 {
			prices["xyz:TEST"+strconv.Itoa(i)] = "12.5"
		}
		stale, err := json.Marshal(prices)
		if err != nil {
			t.Fatal(err)
		}
		delayed := string(stale)
		var gate chan struct{}
		s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
			var q struct{ Dex string }
			if err := json.NewDecoder(req.Body).Decode(&q); err != nil {
				return nil, err
			}
			n := calls.Add(1)
			<-gate
			if (n-1)%4 < 2 {
				if q.Dex == "" {
					r := jsonResponse(429, "")
					r.Header.Set("Retry-After", "5")
					return r, nil
				}
				time.Sleep(4 * time.Second)
				return jsonResponse(200, delayed), nil
			}
			if q.Dex != "" {
				return jsonResponse(200, `{"xyz:GOLD":"42"}`), nil
			}
			return jsonResponse(200, `{"BTC":"111","ETH":"56"}`), nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.hlCatalogCache.set(hlCatalogCacheKey(v), hlCatalog{dexNames: []string{"xyz"}}, time.Hour)
		h := s.hub
		h.midsFlushWindow = 0
		vr := &venueRunner{venue: v, running: true, socket: true, streams: map[string]*StreamHealth{}}
		h.venues[v] = vr
		encode := func(_ string, e Event) ([]byte, error) {
			encodes.Add(1)
			if e.Gap {
				return []byte("gap"), nil
			}
			return json.Marshal(e.Payload)
		}
		join := func(frames chan []byte) func() {
			t.Helper()
			stop, err := s.SubscribeTopic(t.Context(), "allmids:"+v, Filter{Type: "allmids", Venue: v}, encode, func(b []byte) { frames <- b })
			if err != nil {
				t.Fatal(err)
			}
			return stop
		}
		info, err := validateUpstreamURL(hlInfoURLForVenue(v))
		if err != nil {
			t.Fatal(err)
		}
		cycle := func(base int32) {
			t.Helper()
			gate = make(chan struct{})
			start := time.Now().UnixMilli()
			kept, abandoned := make(chan []byte, 8), make(chan []byte, 8)
			leave := join(kept)
			defer func() {
				leave()
				synctest.Wait()
				if _, _, ok := s.cache.GetAllMids(v); ok || vr.allMidsRefs != 0 || len(s.topics.active) != 0 {
					t.Error("retained mid prices or listeners after churn")
				}
			}()
			cancel := join(abandoned)
			synctest.Wait()
			close(gate)
			synctest.Wait()
			cancel()
			h.dropped(vr, 0)
			h.dropped(vr, 0)
			synctest.Wait()
			if len(kept) != 1 || string(<-kept) != "gap" {
				t.Fatal("expected one reconnect gap")
			}
			vr.socket = true
			h.subscribed(t.Context(), vr, 0)
			h.ingestAllMids(v, map[string]float64{"BTC": 109, "ETH": 55})
			time.Sleep(4 * time.Second)
			synctest.Wait()
			h.ingestAllMids(v, map[string]float64{"BTC": 110})
			synctest.Wait()
			if len(kept) != 2 || calls.Load() != base+2 {
				t.Fatal("old snapshot crossed reconnect or extra attempt")
			}
			var limited *RateLimitError
			if !errors.As(s.client.checkCooldown(info.Hostname()), &limited) || limited.RetryAfter != time.Second {
				t.Fatal("discarding retired data lost the provider cooldown")
			}
			frames := make(chan []byte, 8)
			stop := join(frames)
			synctest.Wait()
			stop()
			var p AllMidsPayload
			if len(frames) != 1 || json.Unmarshal(<-frames, &p) != nil || p.Full || p.Timestamp != start || !maps.Equal(p.Mids, map[string]float64{"BTC": 110, "ETH": 55}) {
				t.Errorf("partial live tick refreshed untouched prices: %+v", p)
			}
			time.Sleep(time.Second)
			// The remaining tabs share one recovery while a fifth leaves.
			gate = make(chan struct{})
			for range 4 {
				release := join(frames)
				defer release()
			}
			cancel = join(abandoned)
			synctest.Wait()
			cancel()
			close(gate)
			synctest.Wait()
			if calls.Load() != base+4 || len(frames) != 4 || len(abandoned) != 0 {
				t.Fatalf("expiry calls=%d frames=%d canceled=%d", calls.Load(), len(frames), len(abandoned))
			}
			for range 4 {
				var got AllMidsPayload
				if json.Unmarshal(<-frames, &got) != nil || !got.Full || !maps.Equal(got.Mids, map[string]float64{"BTC": 111, "ETH": 56, "xyz:GOLD": 42}) {
					t.Fatalf("recovery: %+v", got)
				}
			}
		}
		measure := func() runtime.MemStats {
			runtime.GC()
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			return m
		}
		// Allow the rolling minute quota and service caches to warm up.
		var warm runtime.MemStats
		var workers int
		started := time.Now()
		const cycles = 128
		for i := 1; i <= cycles; i++ {
			cycle(int32(4 * (i - 1)))
			if pending := len(s.flight.calls) + len(vr.streams) + s.bus.SubscriberCount() + s.cache.ShardCount(); pending != 0 || vr.mids != nil {
				t.Fatalf("cycle %d retained %d workers or feeds", i, pending)
			}
			// At most twelve five-second cycles of four two-unit attempts.
			if used := len(s.client.charges[marketBucket(info.Hostname())]); used > 96 {
				t.Fatalf("cycle %d retained %d quota units", i, used)
			}
			if i != 16 && i%32 != 0 {
				continue
			}
			m := measure()
			if i == 16 {
				warm = m
				workers = runtime.NumGoroutine()
			}
			t.Logf("cycles=%d simulated=%s attempts=%d heapDelta=%d objectsDelta=%d allocations=%d allocatedBytes=%d goroutines=%d->%d",
				i, time.Since(started), calls.Load(), int64(m.HeapAlloc)-int64(warm.HeapAlloc), int64(m.HeapObjects)-int64(warm.HeapObjects),
				m.Mallocs-warm.Mallocs, m.TotalAlloc-warm.TotalAlloc, workers, runtime.NumGoroutine())
		}
		// Each cycle delivers one gap, two live frames, one partial snapshot
		// and four recovered snapshots. No other snapshot needs encoding.
		if got := encodes.Load(); got != 8*cycles {
			t.Errorf("encoded %d frames for %d deliveries", got, 8*cycles)
		}
		time.Sleep(h.idleGrace)
		synctest.Wait()
		if vr.running || vr.idleTimer != nil || h.ActiveConnections() != 0 {
			t.Fatal("idle venue failed to drain")
		}
	})
}

func TestMarketMidsSharedDiscovery(t *testing.T) {
	for _, mode := range []string{"healthy", "offline", "limited", "metadata"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const v = VenueHyperliquidTestnet
				var discovery, mids atomic.Int32
				gate := make(chan struct{})
				s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
					var q struct{ Type, Dex string }
					if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
						return nil, err
					}
					switch q.Type {
					case "perpDexs":
						discovery.Add(1)
						<-gate
						switch mode {
						case "metadata":
							return jsonResponse(200, `[null,{"name":"xyz"},{"name":"flx"}]`), nil
						case "offline":
							return nil, errors.New("offline")
						case "limited":
							resp := jsonResponse(429, "")
							resp.Header.Set("Retry-After", "30")
							return resp, nil
						}
						return jsonResponse(200, `[null,null,{"name":"flx"}]`), nil
					case "metaAndAssetCtxs":
						if q.Dex == "xyz" {
							return nil, errors.New("metadata unavailable")
						}
						if q.Dex == "" {
							return jsonResponse(200, `[{"universe":[{"name":"BTC","szDecimals":5,"maxLeverage":40}]},[{"markPx":"100"}]]`), nil
						}
						return jsonResponse(200, `[{"universe":[{"name":"flx:ABC","szDecimals":4,"maxLeverage":10}]},[{"markPx":"42"}]]`), nil
					case "allMids":
						mids.Add(1)
						if q.Dex == "" {
							return jsonResponse(200, `{"BTC":"100"}`), nil
						}
						return jsonResponse(200, `{"`+q.Dex+`:ABC":"42"}`), nil
					}
					return jsonResponse(200, "[]"), nil
				})})
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				if mode == "metadata" {
					close(gate)
					items, err := s.listHyperliquidInstrumentsForVenue(t.Context(), v)
					if err != nil || len(items) != 2 || items[1].AssetIndex != 120000 {
						t.Fatalf("partial catalog: %v %v", items, err)
					}
					names := s.hub.hlDexNamesFn(t.Context(), v)
					if len(names) != 2 || names[0] != "flx" || names[1] != "xyz" {
						t.Errorf("lost subscription: %v", names)
					}
					names[0] = "changed"
					snap, err := s.GetAllMids(t.Context(), v)
					if err != nil || !snap.Full || snap.Mids["xyz:ABC"] != 42 || snap.Mids["flx:ABC"] != 42 || mids.Load() != 3 || discovery.Load() != 1 {
						t.Errorf("discovery=%d priceReads=%d snapshot=%+v err=%v", discovery.Load(), mids.Load(), snap, err)
					}
					time.Sleep(hlCatalogTTL)
					s.hub.hlDexNamesFn(t.Context(), v)
					if discovery.Load() != 2 {
						t.Error("expired discovery reused")
					}
					return
				}
				var names []string
				var instruments []Instrument
				var snapshot AllMidsPayload
				var readErr error
				go func() { names = s.hub.hlDexNamesFn(t.Context(), v) }()
				go func() { instruments, _ = s.listHyperliquidInstrumentsForVenue(t.Context(), v) }()
				go func() { snapshot, readErr = s.GetAllMids(t.Context(), v) }()
				synctest.Wait()
				close(gate)
				synctest.Wait()
				t.Logf("discovery=%d priceReads=%d full=%t", discovery.Load(), mids.Load(), snapshot.Full)
				if discovery.Load() != 1 || len(instruments) == 0 {
					t.Error("duplicate discovery or missing catalog")
				}
				if mode == "limited" {
					var limited *RateLimitError
					if !errors.As(readErr, &limited) || limited.RetryAfter != 30*time.Second || mids.Load() != 0 {
						t.Errorf("cooldown lost: %v", readErr)
					}
					return
				}
				dex := "xyz"
				if mode == "healthy" {
					dex = "flx"
					if len(instruments) != 2 || instruments[1].AssetIndex != 120000 {
						t.Errorf("lost provider index: %+v", instruments)
					}
				}
				if readErr != nil || len(names) != 1 || names[0] != dex || mids.Load() != 2 || snapshot.Full != (mode == "healthy") || snapshot.Mids[dex+":ABC"] != 42 || snapshot.Mids["BTC"] != 100 {
					t.Errorf("unexpected discovery result: %v %+v %v", names, snapshot, readErr)
				}
			})
		})
	}
}

func TestMarketMidsDiscoveryIsolation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		var attempts atomic.Int32
		s, err := NewService(Config{DataDir: t.TempDir(), HTTPTransport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
			attempts.Add(1)
			select {
			case <-req.Context().Done():
				return nil, req.Context().Err()
			case <-gate:
			}
			if req.URL.String() == hlInfoURLForVenue(VenueHyperliquidTestnet) {
				return jsonResponse(200, `[null,{"name":"test"}]`), nil
			}
			return jsonResponse(200, `[null,{"name":"main"}]`), nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var results [4][]hlPerpDexEntry
		go func() { results[0] = s.trackedHyperliquidDexs(ctx, VenueHyperliquid) }()
		synctest.Wait()
		go func() { results[1] = s.trackedHyperliquidDexs(t.Context(), VenueHyperliquid) }()
		go func() { results[2] = s.trackedHyperliquidDexs(t.Context(), VenueHyperliquidTestnet) }()
		go func() {
			results[3] = s.trackedHyperliquidDexs(context.WithValue(t.Context(), displayRead{}, true), VenueHyperliquid)
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		close(gate)
		synctest.Wait()
		if attempts.Load() != 3 || len(results[0]) != 0 || len(s.flight.calls) != 0 {
			t.Fatalf("attempts=%d results=%v", attempts.Load(), results)
		}
		for i, want := range []string{"main", "test", "main"} {
			if got := results[i+1]; len(got) != 1 || got[0].Name != want {
				t.Fatalf("reader %d: %v", i+1, got)
			}
		}
	})
}

func BenchmarkMarketCachedDexNames(b *testing.B) {
	const v = VenueHyperliquidTestnet
	s, err := NewService(Config{DataDir: b.TempDir(), FixtureMode: true})
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	items := make([]Instrument, 2048)
	names := make([]string, maxTrackedHyperliquidPerpDexs)
	for i := range names {
		names[i] = "dex" + strconv.Itoa(i)
	}
	for i := range items {
		items[i] = Instrument{IsHip3: true, Dex: names[i%len(names)]}
	}
	s.hlCatalogCache.set(hlCatalogCacheKey(v), hlCatalog{items: items, dexNames: names}, time.Hour)
	b.ReportAllocs()
	for b.Loop() {
		if got := s.hub.hlDexNamesFn(b.Context(), v); len(got) != len(names) {
			b.Fatal(got)
		}
	}
}
