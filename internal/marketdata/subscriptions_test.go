package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"testing"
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
