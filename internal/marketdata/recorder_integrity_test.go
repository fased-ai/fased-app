package marketdata

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestReplayIntegrityDailyIntervals(t *testing.T) {
	end := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC).Unix()
	s, e := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return time.Unix(end, 0) }})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := t.Context()
	rows := []Candle{{Time: end - 172800, Open: 1, Low: 1, High: 2, Close: 2}, {Time: end - 86400, Open: 2, Low: 1, High: 2, Close: 1}}
	if e = s.store.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1d", rows); e != nil {
		t.Fatal(e)
	}
	q := MarketPointsQuery{Venue: VenueHyperliquid, Symbol: "BTC", Interval: "1D", To: end}
	result, err := s.QueryMarketPoints(ctx, q)
	if err != nil || result.Count != 2 || result.Interval != "1d" || result.Quality != "closed-bars" {
		t.Errorf("daily across months %d %q %v", result.Count, result.Interval, err)
	}
	q.Interval = "1M"
	if _, err = s.QueryMarketPoints(ctx, q); err == nil {
		t.Error("calendar month interpreted as minute")
	}
	if _, err = DecisionCandles(rows[:1], "1M", 0, end, 2, true); err == nil {
		t.Error("month accepted on minute clock")
	}
}

func TestReplayIntegrityRefill(t *testing.T) {
	const start int64 = 1800000000
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(start+180, 0) }, HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) {
		return jsonResponse(200, `[{"t":1800000000000,"o":"1","h":"10","l":"1","c":"10","v":"2"},{"t":1800000060000,"o":"2","h":"3","l":"2","c":"3","v":"5"}]`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	correction := Candle{Time: start, Open: 1, High: 10, Low: 1, Close: 10, AvailableAt: start + 150}
	if err = s.store.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1m", []Candle{correction}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got, e := s.ClosedWindow(ctx, VenueHyperliquid, "BTC", "1m", start+120, 2)
		if e != nil || len(got) != 1 || got[0].Time != start+60 {
			t.Fatalf("refill exposed corrected row before publication: %+v %v", got, e)
		}
	}
}

func TestReplayIntegrityGapScope(t *testing.T) {
	const start int64 = 1800000000
	ctx := t.Context()
	dir := t.TempDir()
	open := func() *Service {
		s, e := NewService(Config{DataDir: dir, FixtureMode: true, Now: func() time.Time { return time.Unix(start+30, 0) }})
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	s := open()
	defer func() { s.Close() }()
	tr := RecordedTrade{Venue: VenueHyperliquid, Symbol: "BTC", TradeID: "a", TimeMs: start * 1000, AvailableAtMs: start*1000 + 10, Price: 10, Size: 1, Side: "buy"}
	if err := s.store.InsertRecordedTrades(ctx, []RecordedTrade{tr}); err != nil {
		t.Fatal(err)
	}
	q := MarketPointsQuery{Venue: tr.Venue, Symbol: tr.Symbol, Dataset: "trades", From: start, To: start + 30}
	check := func(want string) {
		t.Helper()
		points, err := s.QueryMarketPoints(ctx, q)
		if err != nil || points.Count != 1 || points.Quality != want {
			t.Errorf("wanted %s, got %s %d %v", want, points.Quality, points.Count, err)
		}
	}
	s.noteRecordingGap(VenueLighter, "BTC", "trade", "queue overflow")
	s.noteRecordingGap(tr.Venue, "ETH", "trade", "queue overflow")
	s.noteRecordingGap(tr.Venue, "BTC", "depth", "sequence gap")
	check("recorded")
	s.noteRecordingGap(tr.Venue, "BTC", "trade", "delivery gap")
	check("partial")
	s.flushRecordingGaps()
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	s = open()
	check("partial")
	q.To = start + 29
	check("recorded")
}

func TestRecorderBurst(t *testing.T) {
	const start int64 = 1800000000
	ctx := t.Context()
	s, e := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return time.Unix(start+60, 0) }})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	cfg := RecorderConfig{Enabled: true, RecordTrades: true, Symbols: []RecorderTarget{{Venue: VenueHyperliquid, Symbol: "BTC"}}}
	if _, e := s.UpdateRecorderConfig(ctx, cfg); e != nil {
		t.Fatal(e)
	}
	ticks := make([]TradeTick, maxPendingRecTrades+70)
	for i := range ticks {
		ticks[i] = TradeTick{ID: fmt.Sprint(i + 1), Price: 100, Size: 1, Side: "buy", Time: start*1000 + int64(i)}
	}
	s.Publish(Event{Venue: VenueHyperliquid, Symbol: "BTC", Type: "trade", Payload: ticks})
	s.StopRecorder()
	st, e := s.RecorderStatus(ctx)
	if e != nil || st.TotalTrades != maxPendingRecTrades || len(st.Gaps) == 0 {
		t.Fatalf("retained %d, gaps %d, err %v", st.TotalTrades, len(st.Gaps), e)
	}
	if e = s.store.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1m", []Candle{{Time: start, Open: 100, High: 100, Low: 100, Close: 100, Volume: float64(len(ticks))}}); e != nil {
		t.Fatal(e)
	}
	fp, e := s.recordedFootprint(ctx, VenueHyperliquid, "BTC", "1m", 1, 1, 1, start, start+60)
	if e != nil || len(fp.Bars) != 1 || fp.Bars[0].Volume != maxPendingRecTrades || fp.Bars[0].SourceKind != "partial_ticks" {
		t.Errorf("silent truncation or false coverage: %+v %v", fp.Bars, e)
	}
}

func TestReplayIntegrityDepthIdentity(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(1800000010, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := buildOrderBookSnapshot(VenueLighter, "BTC", 1800000000000, []OrderBookLevel{{Price: 99, Size: 1}}, []OrderBookLevel{{Price: 101, Size: 1}}, VenueBinance)
	b.AvailableAtMs = b.Time + 10
	if err = s.store.InsertRecordedBookSnapshot(t.Context(), b); err == nil {
		t.Error("Binance liquidity recorded as Lighter")
	}
}
func TestReplayIntegrityPerBarGap(t *testing.T) {
	const start int64 = 1800000000
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return time.Unix(start+130, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	for i := range int64(2) {
		at := start + i*60
		if err = s.store.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1m", []Candle{{Time: at, Open: 1, Low: 1, High: 1, Close: 1, Volume: 1}}); err != nil {
			t.Fatal(err)
		}
		if err = s.store.InsertRecordedTrades(ctx, []RecordedTrade{{Venue: VenueHyperliquid, Symbol: "BTC", TimeMs: at*1000 + 1, AvailableAtMs: at*1000 + 2, TradeID: fmt.Sprint(i + 1), Price: 1, Size: 1, Side: "buy"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.store.saveRecorderGaps(ctx, []RecordingGap{{Stream: "trade", First: start + 100, Last: start + 100, Reason: "delivery gap"}}); err != nil {
		t.Fatal(err)
	}
	fp, err := s.recordedFootprint(ctx, VenueHyperliquid, "BTC", "1m", 1, 1, 2, start, start+120)
	if err != nil || len(fp.Bars) != 2 || fp.Bars[0].SourceKind != "ticks" || fp.Bars[1].SourceKind != "partial_ticks" {
		t.Errorf("wrong bar marked partial %v %v", fp.Bars, err)
	}
}

func TestReplayIntegrityFutureClock(t *testing.T) {
	const start int64 = 1800000000
	s, e := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(start+10, 0) }})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := t.Context()
	if e = s.store.UpsertCandles(ctx, VenueCustom, "BTC", "1m", []Candle{{Time: start, Open: 1, High: 2, Low: 1, Close: 2, AvailableAt: start + 10}}); e != nil {
		t.Fatal(e)
	}
	if rows, err := s.ClosedWindow(ctx, VenueCustom, "BTC", "1m", start+60, 1); err == nil || len(rows) > 0 {
		t.Fatal("future decision used an open observation")
	}
}

func TestAuditHistoricalProviderCutoff(t *testing.T) {
	const start int64 = 1800000000
	const mint = "So11111111111111111111111111111111111111112"
	const dex = "base:0xabc123def456"
	ctx := t.Context()
	for _, tc := range []struct{ venue, sym, key, provider string }{{VenueSolana, mint, "mint:" + mint + ":jupiter", "jupiter"}, {VenueDEX, dex, dex, ""}} {
		t.Run(tc.venue, func(t *testing.T) {
			supplyReads := 0
			s, e := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(start+360, 0) }, SolanaSupplyFunc: func(context.Context, string) (float64, float64, bool) { supplyReads++; return 500, 5000, true },
				HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
					switch r.URL.Host {
					case "datapi.jup.ag":
						return jsonResponse(200, `{"candles":[{"time":1800000000,"open":1,"high":10,"low":1,"close":10,"volume":2},{"time":1800000060,"open":2,"high":3,"low":2,"close":3,"volume":5}]}`), nil
					case "api.geckoterminal.com":
						return jsonResponse(200, `{"data":{"attributes":{"ohlcv_list":[[1800000060,2,3,2,3,5],[1800000000,1,10,1,10,2]]}}}`), nil
					default:
						return jsonResponse(200, `{"pairs":[]}`), nil
					}
				})})
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			correction := Candle{Time: start, Open: 1, High: 10, Low: 1, Close: 10, AvailableAt: start + 150}
			if e = s.store.UpsertCandles(ctx, tc.venue, tc.key, "1m", []Candle{correction}); e != nil {
				t.Fatal(e)
			}
			q := CandleQuery{Venue: tc.venue, Symbol: tc.sym, Interval: "1m", Limit: 3, ToSec: start + 120, Provider: tc.provider}
			for range 2 {
				page, e := s.GetCandlesWithOptions(ctx, q)
				if e != nil || len(page.Candles) != 1 || page.Candles[0].Time != start+60 {
					t.Errorf("before publication: %v %v", page.Candles, e)
				}
			}
			if tc.venue == VenueSolana {
				q.Mode = "mcap"
				if _, err := s.GetCandlesWithOptions(ctx, q); err == nil || supplyReads != 0 {
					t.Errorf("historical supply read live %d times, error %v", supplyReads, err)
				}
			}
		})
	}
}

func TestAuditStaleHTTP200(t *testing.T) {
	const now int64 = 1800000000
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(now, 0) }, HTTPTransport: stubRoundTripper(func(*http.Request) (*http.Response, error) {
		return jsonResponse(200, `[{"t":1799999040000,"o":"100","h":"102","l":"99","c":"101","v":"2"}]`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	page, e := s.GetCandles(t.Context(), VenueHyperliquidTestnet, "BTC", "1m", TransformOptions{}, 1)
	if e != nil || len(page.Candles) != 1 || page.Warning == "" || page.UpdatedAt != now-960 {
		t.Errorf("old chart tip %d, warning %q: %v", page.UpdatedAt, page.Warning, e)
	}
	if _, e := HistoryReader(func() (*Service, error) { return s, nil }).Trading(t.Context(), VenueHyperliquidTestnet, "BTC", "1m", 1); e == nil {
		t.Error("stale price admitted")
	}
}

func TestAuditSolanaDecisionGap(t *testing.T) {
	const mint = "So11111111111111111111111111111111111111112"
	const now int64 = 1800000180
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(now, 0) }, HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "datapi.jup.ag" {
			return jsonResponse(200, `{"candles":[{"time":1800000000,"open":1,"high":10,"low":1,"close":10,"volume":2},{"time":1800000120,"open":2,"high":3,"low":2,"close":3,"volume":5}]}`), nil
		}
		return jsonResponse(200, `{"pairs":[]}`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	if err = s.store.UpsertCandles(ctx, VenueSolana, "mint:"+mint, "1m", []Candle{{Time: now - 120, Open: 1, Low: 1, High: 10, Close: 9, Volume: 1}}); err != nil {
		t.Fatal(err)
	}
	reader := HistoryReader(func() (*Service, error) { return s, nil })
	if page, e := s.GetCandles(ctx, VenueSolana, mint, "1m", TransformOptions{}, 3); e != nil || len(page.Candles) != 3 {
		t.Fatalf("display: %v %v", page.Candles, e)
	}
	if bars, e := reader.Trading(ctx, VenueSolana, mint, "1m", 3); e == nil {
		t.Errorf("trading filled provider gap from display cache: %v", bars)
	}
}

func TestRecorderActiveDayBudget(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1800000000, 0)
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	key := recorderDayKeyForUnixSec(now.Unix())
	h, err := s.store.borrowRecorderPartitionDB(key, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if h != nil {
			s.store.releasePartitionDB(h)
		}
	}()
	if _, err = h.db.ExecContext(ctx, "CREATE TABLE pressure AS SELECT zeroblob(15*1024*1024) AS data"); err != nil {
		t.Fatal(err)
	}
	cfg := RecorderConfig{Enabled: true, RecordTrades: true, MaxDiskMB: 16, Symbols: []RecorderTarget{{Venue: VenueHyperliquid, Symbol: "BTC"}}}
	run := func(id string) RecorderStatus {
		t.Helper()
		if _, err := s.UpdateRecorderConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		s.Publish(Event{Type: "trade", Venue: VenueHyperliquid, Symbol: "BTC", Payload: TradeTick{Time: now.UnixMilli(), ID: id, Price: 100, Size: 1, Side: "buy"}})
		s.StopRecorder()
		st, err := s.RecorderStatus(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	before := s.store.recordingBytes(key)
	st := run("pressured")
	t.Logf("partition %d -> %d bytes, recorded %d, gaps %d", before, st.DiskUsageBytes, st.TotalTrades, len(st.Gaps))
	if st.TotalTrades != 0 || len(st.Gaps) == 0 || st.Config.MaxDiskMB != 16 || !st.Enabled || h.closing {
		t.Error("active day outgrew policy or pressure was hidden")
	}
	now = now.Add(24 * time.Hour)
	st = run("pinned")
	t.Logf("rollover with held previous day: %d days, %d bytes, %d trades, %d gaps", st.PartitionsCount, st.DiskUsageBytes, st.TotalTrades, len(st.Gaps))
	if st.TotalTrades != 0 || st.PartitionsCount != 1 || len(st.Gaps) != 2 || h.closing {
		t.Error("rollover ignored pinned pressure")
	}
	now = now.Add(15 * 24 * time.Hour)
	if n, e := s.PruneRecorderPartitions(ctx); e != nil || n != 0 || h.closing {
		t.Fatal("borrowed day pruned", n, e)
	}
	s.store.releasePartitionDB(h)
	h = nil
	if n, e := s.PruneRecorderPartitions(ctx); e != nil || n != 1 {
		t.Fatal("released day not reclaimed", n, e)
	}
	st = run("recovered")
	if st.TotalTrades != 1 || st.PartitionsCount != 1 || len(st.Gaps) == 0 || st.DiskUsageBytes >= 16<<20 {
		t.Errorf("rollover: rows %d days %d gaps %d", st.TotalTrades, st.PartitionsCount, len(st.Gaps))
	}
}

func TestRecorderOrphanSidecarBudget(t *testing.T) {
	s, e := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	for _, suffix := range []string{"-wal", "-shm"} {
		path := filepath.Join(s.store.dir, recorderFileName("2020_01_01")+suffix)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, 8<<20); err != nil {
			t.Fatal(err)
		}
	}
	cfg := RecorderConfig{Enabled: true, RecordTrades: true, MaxDiskMB: 16, Symbols: []RecorderTarget{{Venue: VenueHyperliquid, Symbol: "BTC"}}}
	if _, e = s.UpdateRecorderConfig(t.Context(), cfg); e != nil {
		t.Fatal(e)
	}
	s.Publish(Event{Type: "trade", Venue: VenueHyperliquid, Symbol: "BTC", Payload: TradeTick{Time: time.Now().UnixMilli(), ID: "test", Price: 100, Size: 1}})
	s.StopRecorder()
	st, e := s.RecorderStatus(t.Context())
	if e != nil || st.DiskUsageBytes != 16<<20 || st.TotalTrades != 0 || len(st.Gaps) != 1 {
		t.Fatalf("unaccounted sidecars: %d bytes, %d trades, %d gaps (%v)", st.DiskUsageBytes, st.TotalTrades, len(st.Gaps), e)
	}
}

func TestRecorderPinnedBudgetAccounting(t *testing.T) {
	st, e := NewStore(t.TempDir(), time.Now)
	if e != nil {
		t.Fatal(e)
	}
	defer st.Close()
	days := []string{"2026_01_01", "2026_01_02", "2026_01_03"}
	for i, day := range days {
		h, err := st.borrowRecorderPartitionDB(day, true)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			defer st.releasePartitionDB(h)
		} else {
			st.releasePartitionDB(h)
		}
	}
	limit := st.recordingBytes(days[0]) + st.recordingBytes(days[2])
	n, e := st.pruneRecorderPartitions(t.Context(), 0, limit)
	if e != nil || n != 1 || st.recordingBytes(days[0]) == 0 || st.recordingBytes(days[1]) != 0 || st.recordingBytes(days[2]) == 0 {
		t.Fatalf("counted pinned bytes as reclaimed: %d removed %v", n, e)
	}
}

func (s *Store) recordingBytes(dayKey string) int64 {
	n, _ := s.recorderDayBytes(dayKey)
	return n
}
func (s *Store) recorderDayBytes(dayKey string) (int64, error) {
	var total int64
	path := filepath.Join(s.dir, recorderFileName(dayKey))
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if st, err := os.Stat(path + suffix); err == nil {
			total += st.Size()
		} else if !os.IsNotExist(err) {
			return total, err
		}
	}
	return total, nil
}

func TestRecorderMultiDayReservation(t *testing.T) {
	var need uint64
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, CanWriteHistory: func(bytes uint64) bool {
		need = bytes
		return bytes <= 1536<<10
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cfg := RecorderConfig{Enabled: true, RecordTrades: true, Symbols: []RecorderTarget{{Venue: VenueHyperliquid, Symbol: "BTC"}}}
	if _, err := s.UpdateRecorderConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.Publish(Event{Type: "trade", Venue: VenueHyperliquid, Symbol: "BTC", Payload: []TradeTick{
		{Time: now.Add(-24 * time.Hour).UnixMilli(), ID: "earlier", Price: 100, Size: 1},
		{Time: now.UnixMilli(), ID: "later", Price: 100, Size: 1},
	}})
	s.StopRecorder()
	st, err := s.RecorderStatus(t.Context())
	if err != nil || need < 2<<20 || st.PartitionsCount != 0 || len(st.Gaps) != 2 || st.Gaps[0].First != now.Unix() || st.Gaps[1].First != now.Add(-24*time.Hour).Unix() {
		t.Fatalf("two-day request %d bytes, days %d, gaps %d, err %v", need, st.PartitionsCount, len(st.Gaps), err)
	}
}

func BenchmarkRecorderDiskUsage(b *testing.B) {
	s := &Store{dir: b.TempDir()}
	for i := 1; i <= 14; i++ {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if err := os.WriteFile(filepath.Join(s.dir, recorderFileName(fmt.Sprintf("2026_01_%02d", i))+suffix), []byte{1}, 0600); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.Run("destination-only", func(b *testing.B) {
		for b.Loop() {
			if n, err := s.recorderDayBytes("2026_01_14"); err != nil || n != 3 {
				b.Fatal(n, err)
			}
		}
	})
	b.Run("aggregate", func(b *testing.B) {
		for b.Loop() {
			if files, err := s.scanRecorderFiles(recorderTotal); err != nil || files.total != 42 {
				b.Fatal(files.total, err)
			}
		}
	})
}

func TestRecorderAdmissionAccounting(t *testing.T) {
	s := &Store{dir: t.TempDir()}
	base := recorderFileName("2026_02_01")
	put := func(file string, bytes int) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(s.dir, file), make([]byte, bytes), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int64) {
		t.Helper()
		files, err := s.scanRecorderFiles(recorderTotal)
		if err != nil || files.total != want {
			t.Fatalf("writer total=%d want=%d err=%v", files.total, want, err)
		}
		if files.keys != nil || files.sizes != nil {
			t.Error("writer retained inventory that only pruning needs")
		}
	}
	put(base, 8)
	put(base+"-wal", 16)
	put(base+"-shm", 32)
	put(base+"-journal", 64)
	put(base+".backup", 1024)
	put("recorder_2026_02_30.sqlite", 1024)
	put("meta.sqlite", 1024)
	check(120)
	put(base+"-wal", 80)
	check(184)
	put(base+"-wal", 0)
	put(recorderFileName("2026_01_31")+"-wal", 128)
	check(232)
	status, err := s.scanRecorderFiles(recorderStatus)
	if err != nil || status.total != 232 || len(status.keys) != 1 || status.sizes != nil {
		t.Fatalf("status inventory %+v err=%v", status, err)
	}
	files, err := s.scanRecorderFiles(recorderInventory)
	if err != nil || files.total != 232 || len(files.keys) != 1 || files.sizes["2026_02_01"] != 40 {
		t.Fatalf("prunable inventory %+v err=%v", files, err)
	}
	if err := os.Mkdir(filepath.Join(s.dir, recorderFileName("2026_02_02")), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.scanRecorderFiles(recorderTotal); err == nil {
		t.Fatal("nonregular recorder entry treated as writable headroom")
	}
}

func BenchmarkRecorderStorageStats(b *testing.B) {
	st, err := NewStore(b.TempDir(), time.Now)
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	var trades []RecordedTrade
	for i := range 14 {
		trades = append(trades, RecordedTrade{Venue: VenueHyperliquid, Symbol: "BTC", TimeMs: (1800000000 + int64(i)*86400) * 1000, TradeID: fmt.Sprint(i + 1), Price: 100, Size: 1})
	}
	if err := st.InsertRecordedTrades(b.Context(), trades); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		parts, disk, rows, books, derivs, liqs := st.RecorderStorageStats(b.Context())
		if parts != 14 || disk == 0 || rows != 14 || books+derivs+liqs != 0 {
			b.Fatal(parts, disk, rows, books, derivs, liqs)
		}
	}
}

func TestRecorderCanceledStatus(t *testing.T) {
	s, err := NewStore(t.TempDir(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	path := filepath.Join(s.dir, recorderFileName("2026_02_01"))
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.RecorderStorageStats(ctx)
	if n := s.OpenPartitionCount(); n != 0 {
		t.Fatalf("canceled display read opened %d SQLite partitions", n)
	}
}

func TestRecorderLinkedSidecar(t *testing.T) {
	s := &Store{dir: t.TempDir()}
	path := filepath.Join(s.dir, recorderFileName("2026_01_01"))
	if err := os.WriteFile(path, []byte{1}, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, path+"-wal"); err != nil {
		t.Skipf("cannot create symlink on this platform: %v", err)
	}
	if _, err := s.scanRecorderFiles(recorderTotal); err == nil {
		t.Fatal("followed a linked WAL when checking headroom")
	}
}

// Status may see no partition yet, or a complete one, never partial DDL.
func TestRecorderStatusDuringCreation(t *testing.T) {
	s, err := NewStore(t.TempDir(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	done := make(chan error, 1)
	go func() {
		for day := 1; day <= 5; day++ {
			h, err := s.borrowRecorderPartitionDB(fmt.Sprintf("2026_02_%02d", day), true)
			if err != nil {
				done <- err
				return
			}
			s.releasePartitionDB(h)
		}
		done <- nil
	}()
	for {
		if _, err := s.recorderStorageStats(ctx); err != nil {
			<-done
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		default:
			continue
		}
		break
	}
	if st, err := s.recorderStorageStats(ctx); err != nil || st.PartitionsCount != 5 {
		t.Fatalf("published %d: %v", st.PartitionsCount, err)
	}
	if err := os.WriteFile(filepath.Join(s.dir, recorderFileName("2026_02_06")), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.recorderStorageStats(ctx); err == nil {
		t.Fatal("accepted a pre-existing empty partition")
	}
}

func TestRecorderIncompleteStatus(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h, err := s.store.borrowRecorderPartitionDB("2026_02_01", true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.store.releasePartitionDB(h)
	ctx := t.Context()
	if _, err := h.db.ExecContext(ctx, "ALTER TABLE rec_trades RENAME TO unavailable_trades"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecorderStatus(ctx); err == nil {
		t.Error("failed counter query reported an empty partition")
	}
	if _, err := h.db.ExecContext(ctx, "ALTER TABLE unavailable_trades RENAME TO rec_trades"); err != nil {
		t.Fatal(err)
	}
	if st, err := s.RecorderStatus(ctx); err != nil || st.PartitionsCount != 1 || st.DiskUsageBytes == 0 {
		t.Fatalf("failed to recover status: %+v %v", st, err)
	}
	if err := os.Mkdir(filepath.Join(s.store.dir, recorderFileName("2026_02_02")+"-wal"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecorderStatus(ctx); err == nil {
		t.Error("failed size check reported zero usage")
	}
}

func TestRecorderTradeAfterDisplayWarmup(t *testing.T) {
	const now = 1800000000000
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return time.UnixMilli(now) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	const venue, symbol = VenueHyperliquid, "BTC"
	if _, err := s.UpdateRecorderConfig(ctx, RecorderConfig{Enabled: true, RecordTrades: true, Symbols: []RecorderTarget{{Venue: venue, Symbol: symbol}}}); err != nil {
		t.Fatal(err)
	}
	events, unsub := s.Subscribe(Filter{Venue: venue, Symbol: symbol, Type: "trade"})
	defer unsub()
	tick := TradeTick{ID: "same", Time: now - 100, Price: 100, Size: 2, Side: "buy"}
	warm := func() { s.cache.appendOrderedTrades(venue, symbol, []TradeTick{tick}, now) }
	warm()
	if len(events) != 0 {
		t.Fatal("REST generated a live event")
	}
	s.hub.ingestTradeForSymbol(venue, symbol, tick)
	warm()
	s.hub.ingestTradeForSymbol(venue, symbol, tick)
	if len(events) != 1 {
		t.Errorf("first WebSocket observation plus duplicate delivered %d events", len(events))
	} else if event := <-events; event.Gap || event.Payload != tick {
		t.Errorf("expected the live trade, got %+v", event)
	}
	changed := tick
	changed.Size++
	s.hub.ingestTradeForSymbol(venue, symbol, changed)
	if len(events) != 1 {
		t.Errorf("expected one interruption for conflicting print, got %d", len(events))
	} else if event := <-events; !event.Gap || event.Payload != nil {
		t.Errorf("conflicting trade published as usable: %+v", event)
	}
	s.StopRecorder()
	st, err := s.RecorderStatus(ctx)
	if err != nil || len(st.Gaps) != 1 || st.Gaps[0].Venue != venue || st.Gaps[0].Symbol != symbol || st.Gaps[0].Stream != "trade" {
		t.Errorf("missing scoped conflict gap: %v %v", st.Gaps, err)
	}
	rows, err := s.store.QueryRecordedTrades(ctx, venue, symbol, "", 0, 0, 10)
	if err != nil || len(rows) != 1 || rows[0].Size != tick.Size || rows[0].AvailableAtMs != now {
		t.Errorf("immutable first live print: %+v %v", rows, err)
	}
	for _, to := range []int64{now/1000 - 1, now / 1000} {
		points, err := s.QueryMarketPoints(ctx, MarketPointsQuery{Venue: venue, Symbol: symbol, Dataset: "trades", From: now/1000 - 10, To: to})
		if err != nil || to < now/1000 && points.Count != 0 || to == now/1000 && (points.Count != 1 || points.Quality != "partial") {
			t.Errorf("cutoff %d: %d rows, quality %q, err %v", to, points.Count, points.Quality, err)
		}
	}
	bars, _, _ := s.cache.GetCandles(venue, symbol, "1m", 1)
	if len(bars) != 1 || bars[0].Volume != tick.Size || bars[0].Trades != 1 {
		t.Errorf("duplicate or missing candle volume: %+v", bars)
	}
}

func TestTradeWarmupOrdering(t *testing.T) {
	const venue, symbol = VenueHyperliquid, "BTC"
	const now = 1800000010000
	clock := func() time.Time { return time.UnixMilli(now) }
	fc := newFeedCache(clock)
	bus := NewBus()
	h := newFeedHub(hubOptions{cache: fc, bus: bus, now: clock, fixtureMode: true})
	defer h.Close()
	events, unsub := bus.Subscribe(Filter{Type: "trade", Venue: venue, Symbol: symbol})
	defer unsub()
	print := func(i int) TradeTick {
		return TradeTick{ID: fmt.Sprint(i), Time: now - 1000 + int64(i), Price: float64(100 + i), Size: 1, Side: "buy"}
	}
	warm := func(ticks ...TradeTick) {
		t.Helper()
		if err := fc.appendOrderedTrades(venue, symbol, ticks, now); err != nil {
			t.Fatal(err)
		}
	}
	live := func(tick TradeTick) { h.ingestTradeForSymbol(venue, symbol, tick) }
	want := func(tick TradeTick, gap bool) {
		t.Helper()
		select {
		case ev := <-events:
			if ev.Gap != gap || gap && ev.Payload != nil || !gap && ev.Payload != tick {
				t.Fatalf("event %+v, want gap=%v tick=%+v", ev, gap, tick)
			}
		default:
			t.Fatalf("missing event for %+v", tick)
		}
	}
	// Exercise warmup, delayed insertion and rollover with the same bounded slots.
	fc.shard(venue, symbol, true).trades = newRingBuf[TradeTick](4)
	live(print(1))
	want(print(1), false)
	warm(print(1), print(3), print(4))
	live(print(1))
	live(print(2))
	want(print(2), false)
	warm(print(5))
	live(print(3))
	want(print(3), false)
	live(print(3))
	bars, _, _ := fc.GetCandles(venue, symbol, "1m", 1)
	if len(bars) != 1 || bars[0].Close != print(3).Price || bars[0].Trades != 3 {
		t.Errorf("display-only neighbors changed live candle: %+v", bars)
	}
	bad := print(4)
	bad.Price++
	live(bad)
	want(bad, true)
	live(print(4))
	live(print(5))
	want(print(5), false)
	if err := fc.appendOrderedTrades(venue, symbol, []TradeTick{bad}, now); err == nil {
		t.Error("conflicting display print accepted")
	}
	if len(events) != 0 {
		t.Error("REST or duplicate replay triggered a live trade")
	}
}

func TestStaleTradeNotActionable(t *testing.T) {
	const venue, symbol = VenueHyperliquid, "BTC"
	const now = 1800000010000
	clock := func() time.Time { return time.UnixMilli(now) }
	for _, warm := range []bool{false, true} {
		fc := newFeedCache(clock)
		bus := NewBus()
		h := newFeedHub(hubOptions{cache: fc, bus: bus, now: clock, fixtureMode: true})
		events, unsub := bus.Subscribe(Filter{Venue: venue, Symbol: symbol})
		tick := TradeTick{ID: "old", Time: now - defaultWSFreshnessWindow.Milliseconds() - 1, Price: 42, Size: 1}
		if warm {
			if err := fc.appendOrderedTrades(venue, symbol, []TradeTick{tick}, now); err != nil {
				t.Fatal(err)
			}
		}
		h.ingestTradeForSymbol(venue, symbol, tick)
		h.ingestTradeForSymbol(venue, symbol, tick)
		if len(events) != 1 {
			t.Fatalf("warm=%v old events=%d", warm, len(events))
		}
		ev := <-events
		if _, _, ok := fc.GetCandles(venue, symbol, "1m", 1); ok {
			t.Error("stale frame rolled a live candle")
		}
		if px, _ := ev.ObservedTick(); !ev.Gap || ev.Payload != nil || px != 0 {
			t.Errorf("old trade became actionable: %+v", ev)
		}
		unsub()
		h.Close()
	}
}

func TestRecorderTradeEvidenceRestart(t *testing.T) {
	for _, mode := range []string{"duplicate", "conflict", "invalid", "disk", "write", "overflow", "withheld", "bus"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			start := time.Date(2026, 3, 1, 23, 59, 0, 0, time.UTC).Unix()
			dir := t.TempDir()
			var stall atomic.Bool
			blocked, resume := make(chan struct{}), make(chan struct{})
			now := func() time.Time {
				if stall.Swap(false) {
					close(blocked)
					<-resume
				}
				return time.Unix(start+61, 0)
			}
			open := func() *Service {
				s, e := NewService(Config{FixtureMode: true, DataDir: dir, Now: now, CanWriteHistory: func(uint64) bool { return mode != "disk" }})
				if e != nil {
					t.Fatal(e)
				}
				return s
			}
			s := open()
			defer func() { s.Close() }()
			const v = VenueHyperliquid
			tr := RecordedTrade{Venue: v, Symbol: "BTC", TradeID: "a", TimeMs: start*1000 + 10, AvailableAtMs: start*1000 + 20, Price: 100, Size: 1, Side: "buy"}
			peer := tr
			peer.Symbol = "ETH"
			if e := s.store.InsertRecordedTrades(ctx, []RecordedTrade{tr, peer}); e != nil {
				t.Fatal(e)
			}
			if e := s.store.UpsertCandles(ctx, v, "BTC", "1m", []Candle{{Time: start, Open: 100, Low: 100, High: 100, Close: 100, Volume: 1}}); e != nil {
				t.Fatal(e)
			}
			recordLiqs := mode == "bus" || mode == "disk" || mode == "write"
			liq := LiquidationEvent{ID: "seed", Venue: VenueBinance, Symbol: "BTCUSDT", Base: "BTC", Time: tr.TimeMs, AvailableAtMs: tr.AvailableAtMs, Price: 100, Size: 1, Side: "long"}
			if recordLiqs {
				if err := s.store.InsertRecordedLiquidations(ctx, []LiquidationEvent{liq}); err != nil {
					t.Fatal(err)
				}
				liq.ID = "lost"
				liq.Time++
			}
			switch mode {
			case "duplicate", "conflict", "invalid":
				row := tr
				if mode == "conflict" {
					row.Price++
					// An interrupted metadata write must not expose the rest of
					// a disputed batch without the warning. Retry after repair.
					if _, err := s.store.metaDB.ExecContext(ctx, `CREATE TRIGGER reject_gap BEFORE INSERT ON recorder_gaps BEGIN SELECT RAISE(ABORT,'interrupted'); END`); err != nil {
						t.Fatal(err)
					}
					other := tr
					other.TradeID = "independent"
					if err := s.store.InsertRecordedTrades(ctx, []RecordedTrade{other, row}); err == nil || err == errConflictingTrade {
						t.Fatalf("expected metadata write error, got %v", err)
					}
					if _, err := s.store.metaDB.ExecContext(ctx, `DROP TRIGGER reject_gap`); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "invalid" {
					row.TradeID = "b"
					row.Size = 0
				}
				err := s.store.InsertRecordedTrades(ctx, []RecordedTrade{row})
				if mode == "conflict" && err != errConflictingTrade || mode == "duplicate" && err != nil {
					t.Fatal(err)
				}
			case "disk", "write", "overflow", "withheld", "bus":
				if mode == "write" {
					h, e := s.store.borrowRecorderPartitionDB(recorderDayKeyForUnixSec(start), true)
					if e != nil {
						t.Fatal(e)
					}
					_, e = h.db.ExecContext(ctx, `CREATE TRIGGER reject_trade BEFORE INSERT ON rec_trades BEGIN SELECT RAISE(ABORT,'interrupted'); END;
CREATE TRIGGER reject_liq BEFORE INSERT ON rec_liquidations BEGIN SELECT RAISE(ABORT,'interrupted'); END`)
					s.store.releasePartitionDB(h)
					if e != nil {
						t.Fatal(e)
					}
				}
				if _, e := s.UpdateRecorderConfig(ctx, RecorderConfig{Enabled: true, RecordTrades: true, RecordLiquidations: recordLiqs, Symbols: []RecorderTarget{{Venue: v, Symbol: "BTC"}}}); e != nil {
					t.Fatal(e)
				}
				tick := TradeTick{ID: "b", Time: tr.TimeMs + 1, Price: 100, Size: 1, Side: "sell"}
				liqEvent := Event{Type: "liquidation", Venue: liq.Venue, Symbol: liq.Base, Payload: liq, Timestamp: (start + 61) * 1000}
				if recordLiqs && mode != "bus" {
					s.Publish(liqEvent)
				}
				switch mode {
				case "bus":
					// Block the recorder at receipt, then evict the previous day's
					// tick and an entire buffer before it can consume a gap.
					func() {
						defer close(resume)
						stall.Store(true)
						ev := Event{Venue: v, Symbol: "BTC", Type: "trade", Timestamp: (start + 61) * 1000}
						ev.Payload = TradeTick{ID: "first", Time: ev.Timestamp, Price: 100, Size: 1, Side: "buy"}
						s.Publish(ev)
						select {
						case <-blocked:
						case <-time.After(2 * time.Second):
							t.Fatal("recorder did not stall")
						}
						s.Publish(liqEvent)
						ev.Payload = tick
						s.Publish(ev)
						for i := range 2 * subscriberBufferSize {
							ev.Payload = TradeTick{ID: fmt.Sprint(i + 1), Time: ev.Timestamp, Price: 100, Size: 1, Side: "buy"}
							s.Publish(ev)
						}
						s.bus.Close() // Shutdown before the stalled reader drains the tail.
					}()
				case "withheld":
					s.hub.ingestTradeForSymbol(v, "BTC", tick)
				case "overflow":
					ticks := make([]TradeTick, maxPendingRecTrades+1)
					ticks[0] = tick
					for i := 1; i < len(ticks); i++ {
						ticks[i] = TradeTick{ID: fmt.Sprint(i), Time: (start + 61) * 1000, Price: 100, Size: 1, Side: "buy"}
					}
					s.Publish(Event{Venue: v, Symbol: "BTC", Type: "trade", Payload: ticks})
				default:
					s.Publish(Event{Venue: v, Symbol: "BTC", Type: "trade", Payload: tick})
				}
				s.StopRecorder()
			}
			if e := s.Close(); e != nil {
				t.Fatal(e)
			}
			s = open()
			if recordLiqs {
				p, err := s.QueryMarketPoints(ctx, MarketPointsQuery{Dataset: "liquidations", Venue: liq.Venue, Symbol: liq.Symbol, Base: liq.Base, From: start, To: start + 59})
				if err != nil || p.Count != 1 || p.Quality != "partial" {
					t.Errorf("liquidations after shutdown: quality=%s count=%d err=%v", p.Quality, p.Count, err)
				}
			}
			for _, sym := range []string{"BTC", "ETH"} {
				want := "recorded"
				if mode != "duplicate" && sym == "BTC" {
					want = "partial"
				}
				p, e := s.QueryMarketPoints(ctx, MarketPointsQuery{Dataset: "trades", Venue: v, Symbol: sym, From: start, To: start + 60})
				if e != nil || p.Quality != want || p.Count != 1 || p.Points[0].Price != 100 {
					t.Errorf("%s: quality=%s want=%s count=%d err=%v", sym, p.Quality, want, p.Count, e)
				}
			}
			fp, e := s.recordedFootprint(ctx, v, "BTC", "1m", 1, 1, 1, start, start+60)
			want := "partial_ticks"
			if mode == "duplicate" {
				want = "ticks"
			}
			if e != nil || len(fp.Bars) != 1 || fp.Bars[0].SourceKind != want {
				t.Errorf("expected %s after reopen: %+v err=%v", want, fp.Bars, e)
			}
		})
	}
}

// Exit in the writer after admission to the batch, before any partition write.
// The parent opens only the child's isolated directory, without a graceful drain.
func TestRecorderInterruptedReplay(t *testing.T) {
	const v = VenueHyperliquid
	start := time.Date(2026, 3, 1, 23, 59, 0, 0, time.UTC).Unix()
	ctx := t.Context()
	if dir := os.Getenv("FASED_TEST_RECORDER_CHILD"); dir != "" {
		var armed atomic.Bool
		s, err := NewService(Config{DataDir: dir, FixtureMode: true, Now: func() time.Time { return time.Unix(start+59, 0) }, CanWriteHistory: func(uint64) bool {
			if armed.Load() {
				os.Exit(73)
			}
			return true
		}})
		if err != nil {
			t.Fatal(err)
		}
		for _, sym := range []string{"BTC", "ETH"} {
			if err := s.store.InsertRecordedTrades(ctx, []RecordedTrade{{Venue: v, Symbol: sym, TradeID: "a", TimeMs: start*1000 + 10, AvailableAtMs: start*1000 + 20, Price: 100, Size: 1, Side: "buy"}}); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.store.UpsertCandles(ctx, v, "BTC", "1m", []Candle{{Time: start, Open: 100, Low: 100, High: 100, Close: 100, Volume: 1}}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateRecorderConfig(ctx, RecorderConfig{Enabled: true, RecordTrades: true, Symbols: []RecorderTarget{{Venue: v, Symbol: "BTC"}}}); err != nil {
			t.Fatal(err)
		}
		ticks := make([]TradeTick, 200)
		for i := range ticks {
			ticks[i] = TradeTick{ID: fmt.Sprint(i), Time: (start + 58) * 1000, Price: 100, Size: 1, Side: "sell"}
		}
		armed.Store(true)
		s.Publish(Event{Venue: v, Symbol: "BTC", Type: "trade", Payload: ticks})
		s.StopRecorder()
		t.Fatal("batch never reached writer")
	}
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestRecorderInterruptedReplay$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "FASED_TEST_RECORDER_CHILD="+dir)
	if out, err := cmd.CombinedOutput(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 73 {
		t.Fatalf("writer exit: %v %s", err, out)
	}
	for i := 0; i < 2; i++ {
		s, err := NewService(Config{FixtureMode: true, DataDir: dir, Now: func() time.Time { return time.Unix(start+70, 0) }})
		if err != nil {
			t.Fatal(err)
		}
		s.StopRecorder()
		for sym, want := range map[string]string{"BTC": "partial", "ETH": "recorded"} {
			p, err := s.QueryMarketPoints(ctx, MarketPointsQuery{Dataset: "trades", Venue: v, Symbol: sym, From: start, To: start + 60})
			if err != nil || p.Count != 1 || p.Quality != want {
				t.Errorf("restart %d %s quality=%s want=%s count=%d err=%v", i, sym, p.Quality, want, p.Count, err)
			}
		}
		fp, err := s.recordedFootprint(ctx, v, "BTC", "1m", 1, 1, 1, start, start+60)
		if err != nil || len(fp.Bars) != 1 || fp.Bars[0].SourceKind != "partial_ticks" {
			t.Errorf("restart %d footprint=%+v err=%v", i, fp.Bars, err)
		}
		gaps, err := s.recordingGaps(ctx, -1)
		if err != nil || len(gaps) != 1 || gaps[0].First > start+58 || gaps[0].Last != start+70 {
			t.Errorf("restart %d gaps=%+v err=%v", i, gaps, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRecorderInterruptedGapRetry(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	target := RecorderConfig{Enabled: true, RecordTrades: true, Symbols: []RecorderTarget{{Venue: VenueHyperliquid, Symbol: "BTC"}}}
	if _, err := s.UpdateRecorderConfig(ctx, target); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.metaDB.ExecContext(ctx, `CREATE TRIGGER reject_gap BEFORE INSERT ON recorder_gaps BEGIN SELECT RAISE(ABORT,'interrupted'); END`); err != nil {
		t.Fatal(err)
	}
	s.noteRecordingGap(VenueHyperliquid, "BTC", "trade", "write failure")
	if _, err := s.UpdateRecorderConfig(ctx, RecorderConfig{}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Recovery itself fails. No reader should see a clean replay, and
	// disabling the recorder must not erase the original worker's targets.
	if reopened, err := NewService(cfg); err == nil {
		reopened.Close()
		t.Fatal("replay exposed before recovery succeeded")
	}
	store, err := NewStore(cfg.DataDir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.metaDB.ExecContext(ctx, `DROP TRIGGER reject_gap`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	gaps, err := reopened.recordingGaps(ctx, -1)
	if err != nil || len(gaps) != 1 || gaps[0].Symbol != "BTC" || gaps[0].Stream != "trade" || gaps[0].Reason != "recorder interrupted" {
		t.Fatalf("lost interruption: %+v %v", gaps, err)
	}
}

func TestRecorderIgnoredEvidence(t *testing.T) {
	for _, op := range []string{"INSERT ON recorder_session", "INSERT ON recorder_gaps", "UPDATE ON recorder_gaps", "DELETE ON recorder_session"} {
		t.Run(op, func(t *testing.T) {
			ctx := t.Context()
			const start int64 = 1772409540
			cfg := Config{FixtureMode: true, DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(start, 0) }}
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			const v = VenueHyperliquid
			if err := s.store.InsertRecordedTrades(ctx, []RecordedTrade{{Venue: v, Symbol: "BTC", TradeID: "a", TimeMs: start * 1000, AvailableAtMs: start * 1000, Price: 100, Size: 1, Side: "buy"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.store.metaDB.ExecContext(ctx, "CREATE TRIGGER skip BEFORE "+op+" BEGIN SELECT RAISE(IGNORE); END"); err != nil {
				t.Fatal(err)
			}
			target := RecorderConfig{Enabled: true, RecordTrades: true, Symbols: []RecorderTarget{{Venue: v, Symbol: "BTC"}}}
			st, err := s.UpdateRecorderConfig(ctx, target)
			if op == "INSERT ON recorder_session" {
				if err == nil || st.Running {
					t.Fatal("recorder started without marker")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if op == "UPDATE ON recorder_gaps" {
				s.noteGap(RecordingGap{Venue: v, Symbol: "BTC", Stream: "trade", Reason: "write failure", First: start - 10, Last: start - 10})
				s.flushRecordingGaps()
			}
			if op != "DELETE ON recorder_session" {
				s.noteRecordingGap(v, "BTC", "trade", "write failure")
			}
			st, err = s.UpdateRecorderConfig(ctx, RecorderConfig{})
			if err != nil {
				t.Fatal(err)
			}
			if st.LastError == "" {
				t.Error("silent shutdown failure")
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if op != "UPDATE ON recorder_gaps" {
				if bad, err := NewService(cfg); err == nil {
					bad.Close()
					t.Error("opened with ignored recovery write")
				}
			}
			store, err := NewStore(cfg.DataDir, cfg.Now)
			if err != nil {
				t.Fatal(err)
			}
			if op == "DELETE ON recorder_session" {
				if gaps, err := store.recorderGaps(ctx, -1); err != nil || len(gaps) != 0 {
					t.Fatalf("failed cleanup committed gaps: %+v %v", gaps, err)
				}
			}
			if _, err := store.metaDB.ExecContext(ctx, "DROP TRIGGER skip"); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			for _, offset := range []int64{60, 600} {
				cfg.Now = func() time.Time { return time.Unix(start+offset, 0) }
				r, err := NewService(cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				p, err := r.QueryMarketPoints(ctx, MarketPointsQuery{Dataset: "trades", Venue: v, Symbol: "BTC", From: start, To: start + 60})
				if err != nil || p.Count != 1 || p.Quality != "partial" {
					t.Errorf("reopen +%d quality=%s count=%d err=%v", offset, p.Quality, p.Count, err)
				}
				gaps, err := r.recordingGaps(ctx, -1)
				if err != nil || len(gaps) == 0 || gaps[0].Last != start+60 || gaps[0].Reason != "recorder interrupted" {
					t.Errorf("reopen +%d gaps=%+v err=%v", offset, gaps, err)
				}
				if err := r.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestRecorderMalformedRecovery(t *testing.T) {
	const start int64 = 1772409540
	const v = VenueHyperliquid
	for name, damage := range map[string]string{
		"syntax":           "UPDATE recorder_session SET config_json='{'",
		"null":             "UPDATE recorder_session SET config_json='null'",
		"missingStream":    "UPDATE recorder_session SET config_json=json_remove(config_json,'$.recordTrades')",
		"missingSymbol":    "UPDATE recorder_session SET config_json=json_remove(config_json,'$.symbols[0].symbol')",
		"badStart":         "UPDATE recorder_session SET started=0",
		"reversed":         "UPDATE recorder_gaps SET last_sec=first_sec-1",
		"beforeMerge":      "UPDATE recorder_gaps SET last_sec=first_sec-1",
		"millisecondStart": "UPDATE recorder_session SET started=started*1000",
		"millisecondEnd":   "UPDATE recorder_gaps SET last_sec=last_sec*1000",
		"wrongDay":         "UPDATE recorder_gaps SET day=day+1",
		"missingVenue":     "UPDATE recorder_gaps SET venue=''",
		"wildcardTrade":    "UPDATE recorder_gaps SET venue='',symbol=''",
		"invalidSymbol":    "UPDATE recorder_gaps SET symbol=' BTC '",
		"unknownStream":    "UPDATE recorder_gaps SET stream='ticks'",
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			cfg := Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return time.Unix(start+90, 0) }}
			store, err := NewStore(cfg.DataDir, cfg.Now)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			for _, sym := range []string{"BTC", "ETH"} {
				if err := store.InsertRecordedTrades(ctx, []RecordedTrade{{Venue: v, Symbol: sym, TradeID: "a", TimeMs: start * 1000, AvailableAtMs: start * 1000, Price: 100, Size: 1, Side: "buy"}}); err != nil {
					t.Fatal(err)
				}
			}
			marker := strings.Contains(damage, "recorder_session") || name == "beforeMerge"
			if marker {
				target, err := NormalizeRecorderConfig(RecorderConfig{Enabled: true, RecordTrades: true, Symbols: []RecorderTarget{{Venue: v, Symbol: "BTC"}}})
				if err != nil {
					t.Fatal(err)
				}
				if err := store.beginRecorderSession(&target, start); err != nil {
					t.Fatal(err)
				}
			}
			wantGaps := 0
			if !marker || name == "beforeMerge" {
				wantGaps = 1
				if err := store.saveRecorderGaps(ctx, []RecordingGap{{Venue: v, Symbol: "BTC", Stream: "trade", Reason: "recorder interrupted", First: start, Last: start + 90}}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := store.metaDB.ExecContext(ctx, damage); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			s, err := NewService(cfg)
			if marker && err == nil {
				t.Error("recovered through corrupt session evidence")
			}
			if !marker && err != nil {
				t.Fatal(err)
			}
			if err == nil {
				for _, sym := range []string{"BTC", "ETH"} {
					p, e := s.QueryMarketPoints(ctx, MarketPointsQuery{Venue: v, Symbol: sym, Dataset: "trades", From: start, To: start + 60})
					if e == nil {
						t.Errorf("%s replay exposed with corrupt evidence: %s", sym, p.Quality)
					}
				}
				s.Close()
			}
			if marker {
				check, err := NewStore(cfg.DataDir, cfg.Now)
				if err != nil {
					t.Fatal(err)
				}
				defer check.Close()
				var markers, gaps int
				if err := check.metaDB.QueryRow("SELECT (SELECT count(*) FROM recorder_session),(SELECT count(*) FROM recorder_gaps)").Scan(&markers, &gaps); err != nil || markers != 1 || gaps != wantGaps {
					t.Errorf("damaged marker consumed: markers=%d gaps=%d err=%v", markers, gaps, err)
				}
			}
		})
	}
}

func TestReplayRecoveredTickCoverage(t *testing.T) {
	const start int64 = 1800000000
	const v = VenueHyperliquid
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true, Now: func() time.Time { return time.Unix(start+600, 0) }}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var candles []Candle
	var trades []RecordedTrade
	for i, name := range []string{"intact", "missingHigh", "wrongOpen", "wrongClose", "sameMillisecond", "damaged"} {
		at := start + int64(i)*60
		c := Candle{Time: at, Open: 100, Low: 100, High: 102, Close: 102, Volume: 2}
		switch name {
		case "missingHigh":
			c.High = 103
		case "wrongOpen":
			c.Open = 102
		case "wrongClose":
			c.Close = 100
		}
		candles = append(candles, c)
		a := RecordedTrade{Venue: v, Symbol: "BTC", TradeID: "z", TimeMs: at*1000 + 1, AvailableAtMs: at*1000 + 3, Price: 100, Size: 1, Side: "buy"}
		b := a
		b.TradeID = "a"
		b.Price = 102
		if name != "sameMillisecond" {
			b.TimeMs++
		}
		trades = append(trades, a, b)
	}
	if err := s.store.UpsertCandles(ctx, v, "BTC", "1m", candles); err != nil {
		t.Fatal(err)
	}
	if err := s.store.InsertRecordedTrades(ctx, trades); err != nil {
		t.Fatal(err)
	}
	h, err := s.store.borrowRecorderPartitionDB(recorderDayKeyForUnixSec(start), true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.db.ExecContext(ctx, "UPDATE rec_trades SET price=0 WHERE ts_ms>=?", (start+300)*1000)
	s.store.releasePartitionDB(h)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	fp, err := r.recordedFootprint(ctx, v, "BTC", "1m", 1, 1, 5, start, start+300)
	if err != nil || len(fp.Bars) != 5 {
		t.Fatalf("prior bars=%d err=%v", len(fp.Bars), err)
	}
	for i, want := range []string{"ticks", "partial_ticks", "partial_ticks", "partial_ticks", "ticks"} {
		if b := fp.Bars[i]; b.Volume != 2 || b.CandleVolume != 2 || b.SourceKind != want {
			t.Errorf("bar %d volumes=%v/%v got %s want %s", i, b.Volume, b.CandleVolume, b.SourceKind, want)
		}
	}
	if damaged, err := r.recordedFootprint(ctx, v, "BTC", "1m", 1, 1, 1, start+300, start+360); err == nil {
		t.Errorf("damaged tape produced replay bars: %+v", damaged.Bars)
	}
	if p, err := r.QueryMarketPoints(ctx, MarketPointsQuery{Dataset: "trades", Venue: v, Symbol: "BTC", From: start + 300, To: start + 360}); err == nil {
		t.Errorf("damaged tape exposed as %s (%d rows)", p.Quality, p.Count)
	}
	if raw, err := r.store.QueryRecordedTrades(ctx, v, "BTC", "", (start+300)*1000, (start+360)*1000, 10); err != nil || len(raw) != 2 || raw[0].Price != 0 {
		t.Errorf("raw evidence lost %v %v", raw, err)
	}
}

func TestReplayMissingRecorderPartition(t *testing.T) {
	const v = VenueHyperliquid
	const day int64 = 86400
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC).Unix()
	ctx := t.Context()
	cfg := Config{FixtureMode: true, DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(start+7*day, 0) }}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := range int64(7) {
		sym := "ETH"
		if i == 0 || i == 6 {
			sym = "BTC"
		}
		ms := (start + i*day + 1) * 1000
		if err := s.store.InsertRecordedTrades(ctx, []RecordedTrade{{Venue: v, Symbol: sym, TimeMs: ms, AvailableAtMs: ms + 1, Price: 100, Size: 1, Side: "buy", TradeID: fmt.Sprint(i + 1)}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.store.UpsertCandles(ctx, v, "BTC", "1w", []Candle{{Time: start, Open: 100, High: 100, Low: 100, Close: 100, Volume: 2}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(cfg.DataDir)); err != nil {
		t.Fatal(err)
	}
	cfg.DataDir = dir
	path := filepath.Join(dir, marketDataDirName, recorderFileName(recorderDayKeyForUnixSec(start+3*day)))
	var prior recorderDays
	for _, missing := range []bool{false, true, false} {
		if missing {
			if err := os.Rename(path, path+".held"); err != nil {
				t.Fatal(err)
			}
		}
		r, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		points := func(sym string, from, to int64, limit, count int, want string) {
			t.Helper()
			p, err := r.QueryMarketPoints(ctx, MarketPointsQuery{Dataset: "trades", Venue: v, Symbol: sym, From: from, To: to, Limit: limit})
			if err != nil || p.Quality != want || p.Count != count {
				t.Errorf("%s [%d,%d] limit %d got %s/%d want %s/%d err=%v", sym, from, to, limit, p.Quality, p.Count, want, count, err)
			}
		}
		want, bar, n := "recorded", "ticks", 5
		if missing {
			want, bar, n = "partial", "partial_ticks", 4
		}
		if missing {
			// Model removal between listing the files and borrowing a reader.
			stale := context.WithValue(ctx, recorderDaysKey{r.store}, prior)
			for _, ds := range []string{"trades", "orderbook"} {
				if _, err := r.QueryMarketPoints(stale, MarketPointsQuery{Dataset: ds, Venue: v, Symbol: "BTC", From: start, To: start + 7*day}); err == nil {
					t.Errorf("%s silently skipped listed partition", ds)
				}
			}
		} else {
			prior, err = r.store.recorderReadDays(ctx)
			if err != nil {
				t.Fatal(err)
			}
		}
		points("BTC", start, start+7*day, 20, 2, want)
		points("BTC", 0, start+7*day, 20, 2, want)
		points("BTC", start+3*day, start+7*day, 20, 1, want)
		points("BTC", start, start+4*day, 20, 1, want)
		points("ETH", start, start+7*day, 20, n, want)
		points("BTC", start, start+7*day, 1, 1, want)
		points("BTC", start, start+3*day, 20, 1, "recorded")
		points("BTC", start+4*day, start+7*day, 20, 1, "recorded")
		points("BTC", start+3*day, start+4*day, 20, 0, "missing")
		fp, err := r.recordedFootprint(ctx, v, "BTC", "1w", 1, 1, 1, start, start+7*day)
		if err != nil || len(fp.Bars) != 1 || fp.Bars[0].SourceKind != bar {
			t.Errorf("want %s got %+v %v", bar, fp.Bars, err)
		}
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		if missing {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("missing partition recreated")
			}
			if err := os.Rename(path+".held", path); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestReplayCopiedPartitionIntegrity(t *testing.T) {
	const v = VenueHyperliquid
	const day int64 = 86400
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC).Unix()
	ctx := t.Context()
	source := t.TempDir()
	st, err := NewStore(source, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	for i := range int64(3) {
		ms := (start + i*day + 1) * 1000
		if err := st.InsertRecordedTrades(ctx, []RecordedTrade{{Venue: v, Symbol: "BTC", TradeID: fmt.Sprint(i + 1), Price: 100, Size: 1, Side: "buy", TimeMs: ms, AvailableAtMs: ms + 1}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	for _, damage := range []string{"zero", "wrong-day", "missing-table", "empty-schema"} {
		t.Run(damage, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.CopyFS(dir, os.DirFS(source)); err != nil {
				t.Fatal(err)
			}
			path := func(at int64) string {
				return filepath.Join(dir, marketDataDirName, recorderFileName(recorderDayKeyForUnixSec(at)))
			}
			middle := path(start + day)
			switch damage {
			case "zero":
				if err := os.WriteFile(middle, nil, 0600); err != nil {
					t.Fatal(err)
				}
			case "wrong-day":
				data, err := os.ReadFile(path(start))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(middle, data, 0600); err != nil {
					t.Fatal(err)
				}
			default:
				db, err := openSQLiteDB(middle)
				if err != nil {
					t.Fatal(err)
				}
				stmt := "DROP TABLE rec_trades"
				if damage == "empty-schema" {
					stmt = "DELETE FROM rec_trades"
				}
				if _, err := db.ExecContext(ctx, stmt); err != nil {
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.ReadFile(middle)
			if err != nil {
				t.Fatal(err)
			}
			s, err := NewService(Config{DataDir: dir, FixtureMode: true, Now: func() time.Time { return time.Unix(start+3*day, 0) }})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			q := MarketPointsQuery{Dataset: "trades", Venue: v, Symbol: "BTC", From: start, To: start + 3*day}
			for _, limit := range []int{1, 10} {
				q.Limit = limit
				p, err := s.QueryMarketPoints(ctx, q)
				if err == nil && p.Quality != "partial" {
					t.Errorf("limit %d exposed %s count=%d", limit, p.Quality, p.Count)
				}
			}
			q.From = start + 2*day
			if p, err := s.QueryMarketPoints(ctx, q); err != nil || p.Quality != "recorded" || p.Count != 1 {
				t.Errorf("unaffected day: %+v %v", p, err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			after, err := os.ReadFile(middle)
			if err != nil || !bytes.Equal(before, after) {
				t.Errorf("replay modified partition %d -> %d bytes, %v", len(before), len(after), err)
			}
		})
	}
}

func TestReplayMixedDayRows(t *testing.T) {
	const v = VenueHyperliquid
	midnight := time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC).Unix()
	ctx := t.Context()
	source := t.TempDir()
	st, err := NewStore(source, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// The cold partition probe sees a valid first record in each stream.
	for i := int64(-1); i < 2; i++ {
		sym := "BTC"
		if i < 0 {
			sym = "ADA"
		}
		sec := midnight - 2 + i
		id := fmt.Sprint(i + 1)
		// Late receipts may cross midnight. Event time owns the partition.
		at := midnight * 1000
		if err := st.InsertRecordedTrades(ctx, []RecordedTrade{{Venue: v, Symbol: sym, TimeMs: sec * 1000, TradeID: id, Price: 100, Size: 1, Side: "buy", AvailableAtMs: at}}); err != nil {
			t.Fatal(err)
		}
		if err := st.InsertRecordedLiquidations(ctx, []LiquidationEvent{{Venue: v, Symbol: sym, Base: sym, Time: sec * 1000, ID: id, Price: 100, Size: 1, Side: "long", AvailableAtMs: at}}); err != nil {
			t.Fatal(err)
		}
		if err := st.InsertRecordedDerivatives(ctx, []DerivativeSnapshot{{Venue: v, Symbol: sym, Base: sym, Time: sec, MarkPrice: 100, FundingRate: 0.01, OpenInterestUSD: 1, AvailableAtMs: at}}); err != nil {
			t.Fatal(err)
		}
		if err := st.InsertRecordedBookSnapshot(ctx, OrderBookSnapshot{Venue: v, Symbol: sym, Time: sec * 1000, Sequence: i + 1, AvailableAtMs: at, MidPrice: 100, Bids: []OrderBookLevel{{Price: 99, Size: 1}}, Asks: []OrderBookLevel{{Price: 101, Size: 1}}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(source)); err != nil {
		t.Fatal(err)
	}
	key := recorderDayKeyForUnixSec(midnight - 1)
	db, err := openSQLiteDB(filepath.Join(dir, marketDataDirName, recorderFileName(key)))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"UPDATE rec_trades SET ts_ms=available_at_ms+1, available_at_ms=available_at_ms+2 WHERE trade_id='2'",
		"UPDATE rec_liquidations SET ts_ms=available_at_ms+1, available_at_ms=available_at_ms+2 WHERE id='2'",
		"UPDATE rec_derivatives SET ts_sec=ts_sec+1, available_at_ms=available_at_ms+2 WHERE ts_sec=(SELECT max(ts_sec) FROM rec_derivatives)",
		"UPDATE rec_book_snapshots SET ts_ms=available_ms+1, available_ms=available_ms+2 WHERE sequence=2",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := NewService(Config{DataDir: dir, FixtureMode: true, Now: func() time.Time { return time.Unix(midnight+5, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, ds := range []string{"trades", "liquidations", "funding", "oi", "orderbook"} {
		q := MarketPointsQuery{Dataset: ds, Venue: v, Symbol: "BTC", From: midnight - 2, To: midnight, Limit: 1}
		if p, err := s.QueryMarketPoints(ctx, q); err != nil || p.Count != 1 || p.Points[0].Time != midnight-2 {
			t.Fatalf("%s late receipt: %+v %v", ds, p, err)
		}
		q.To++
		for _, limit := range []int{1, 10} {
			q.Limit = limit
			if p, err := s.QueryMarketPoints(ctx, q); err == nil || len(p.Points) != 0 {
				t.Errorf("%s limit %d exposed %d mixed-day rows, err=%v", ds, limit, len(p.Points), err)
			}
		}
	}
}

func TestReplayDamagedDepthRead(t *testing.T) {
	const sec int64 = 1800000000
	const v = VenueHyperliquid
	ctx := t.Context()
	cfg := Config{FixtureMode: true, DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(sec+10, 0) }}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	damage := map[string]string{
		"EMPTY":     "bids_blob=x'', asks_blob=x''",
		"SHORT":     "bids_blob=substr(bids_blob,1,31)",
		"INVALID":   "asks_blob=zeroblob(32)",
		"CROSSED":   "bids_blob=asks_blob, asks_blob=bids_blob",
		"EARLY":     "available_ms=ts_ms-1",
		"UNORDERED": "asks_blob=CAST(substr(asks_blob,17,16)||substr(asks_blob,1,16) AS BLOB)",
		"ZEROSIZE":  "bids_blob=CAST(substr(bids_blob,1,24)||zeroblob(8) AS BLOB)",
		"LEGACY":    "quality='legacy-seconds',bids_blob=x'',asks_blob=x''",
	}
	var books []OrderBookSnapshot
	for sym := range damage {
		for i := range int64(2) {
			b := buildOrderBookSnapshot(v, sym, (sec+i)*1000, []OrderBookLevel{{Price: 99, Size: 1}, {Price: 98, Size: 1}}, []OrderBookLevel{{Price: 101, Size: 1}, {Price: 102, Size: 1}}, v)
			b.AvailableAtMs = b.Time
			books = append(books, b)
		}
	}
	if err := s.store.InsertRecordedBookSnapshots(ctx, books); err != nil {
		t.Fatal(err)
	}
	h, err := s.store.borrowRecorderPartitionDB(recorderDayKeyForUnixSec(sec), false)
	if err != nil {
		t.Fatal(err)
	}
	for sym, set := range damage {
		if _, err := h.db.ExecContext(ctx, "UPDATE rec_book_snapshots SET "+set+" WHERE symbol=? AND ts_ms=?", sym, (sec+1)*1000); err != nil {
			t.Fatal(err)
		}
	}
	s.store.releasePartitionDB(h)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for sym := range damage {
		t.Run(sym, func(t *testing.T) {
			q := MarketPointsQuery{Dataset: "orderbook", Venue: v, Symbol: sym, From: sec, To: sec}
			if p, err := r.QueryMarketPoints(ctx, q); err != nil || p.Count != 1 || p.Quality != "sampled" {
				t.Fatalf("valid cutoff %+v err=%v", p, err)
			}
			q.To++
			if p, err := r.QueryMarketPoints(ctx, q); err == nil || len(p.Points) != 0 {
				t.Errorf("mixed replay quality=%s count=%d err=%v", p.Quality, p.Count, err)
			}
			if hm, err := r.GetOrderbookHeatmap(ctx, v, sym, sec+1, sec+1, 1); err == nil || len(hm.Slices) != 0 {
				t.Errorf("damaged heatmap source=%s slices=%d err=%v", hm.Source, len(hm.Slices), err)
			}
			if hm, err := r.GetOrderbookHeatmap(ctx, v, sym, sec+2, sec+3, 1); err != nil || len(hm.Slices) != 0 || hm.Source != "missing-depth" {
				t.Errorf("empty window %+v err=%v", hm, err)
			}
		})
	}
}

func TestReplayMissingCommittedWAL(t *testing.T) {
	const v = VenueHyperliquid
	const at int64 = 1800000000
	ctx := t.Context()
	now := func() time.Time { return time.Unix(at+60, 0) }
	st, err := NewStore(t.TempDir(), now)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	row := RecordedTrade{Venue: v, Symbol: "BTC", TimeMs: at * 1000, TradeID: "first", Price: 100, Size: 1, Side: "buy"}
	if err := st.InsertRecordedTrades(ctx, []RecordedTrade{row}); err != nil {
		t.Fatal(err)
	}
	key := recorderDayKeyForUnixSec(at)
	path := filepath.Join(st.dir, recorderFileName(key))
	h, err := st.borrowRecorderPartitionDB(key, false)
	if err != nil || h == nil {
		t.Fatal(err)
	}
	defer st.releasePartitionDB(h)
	checkpoint := func() {
		var busy, frames, done int
		if err := h.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &done); err != nil || busy != 0 || frames != 0 {
			t.Fatalf("checkpoint busy=%d frames=%d err=%v", busy, frames, err)
		}
	}
	read := func(suffix string) []byte {
		data, err := os.ReadFile(path + suffix)
		if err != nil || len(data) == 0 {
			t.Fatalf("sidecar %q size=%d err=%v", suffix, len(data), err)
		}
		return data
	}
	var busy, frames, done int
	if err := h.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(RESTART)").Scan(&busy, &frames, &done); err != nil || busy != 0 || frames == 0 || done != frames {
		t.Fatalf("restart busy=%d frames=%d done=%d err=%v", busy, frames, done, err)
	}
	stale := read("-wal")
	base := read("")
	row.TradeID = "second"
	row.TimeMs++
	if err := st.InsertRecordedTrades(ctx, []RecordedTrade{row}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(base, read("")) {
		t.Fatal("second commit already in main database")
	}
	wal, shm := read("-wal"), read("-shm")
	var pageSize int
	if err := h.db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil || len(wal) <= pageSize+24 {
		t.Fatalf("invalid fixture page size %d: %v", pageSize, err)
	}
	if len(stale) != len(wal) || bytes.Equal(stale[16:24], wal[16:24]) {
		t.Fatal("expected a reused WAL with a new generation")
	}
	active := int(binary.NativeEndian.Uint32(shm[16:20]))
	end := 32 + active*(pageSize+24)
	if active < 1 || end > len(wal) {
		t.Fatal("invalid active frame count")
	}
	t.Logf("main=%d WAL=%d SHM=%d", len(base), len(wal), len(shm))
	for _, mode := range []string{"with WAL", "missing WAL", "status first", "writer first", "cut frame", "lost frame", "zero WAL", "stale generation", "intact pair", "clean truncate", "clean checkpoint"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, marketDataDirName), 0700); err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(dir, marketDataDirName, recorderFileName(key))
			put := func(suffix string, data []byte) {
				if err := os.WriteFile(dst+suffix, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			broken := mode != "with WAL" && mode != "clean checkpoint" && mode != "intact pair" && mode != "clean truncate"
			var cut []byte
			switch mode {
			case "cut frame":
				cut = wal[:end-1]
			case "lost frame":
				cut = wal[:end-pageSize-24]
			case "stale generation":
				cut = stale
			case "zero WAL":
				cut = wal[:0]
			}
			if mode == "clean checkpoint" || mode == "clean truncate" {
				checkpoint()
				put("", read(""))
				if mode == "clean truncate" {
					put("-wal", nil)
					put("-shm", read("-shm"))
				}
			} else {
				put("", base)
				if broken {
					put("-shm", shm)
					if cut != nil {
						put("-wal", cut)
					}
				} else {
					put("-wal", wal)
					if mode == "intact pair" {
						put("-shm", shm)
					}
				}
			}
			s, err := NewService(Config{DataDir: dir, FixtureMode: true, Now: now})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if mode == "status first" {
				if _, err := s.RecorderStatus(ctx); err == nil {
					t.Error("status accepted incomplete copy")
				}
			}
			if mode == "writer first" {
				if err := s.store.InsertRecordedTrades(ctx, []RecordedTrade{row}); err == nil {
					t.Error("writer modified incomplete copy")
				}
			}
			q := MarketPointsQuery{Dataset: "trades", Venue: v, Symbol: "BTC", From: at, To: at + 60}
			if mode == "intact pair" {
				var wg sync.WaitGroup
				for range 8 {
					wg.Go(func() {
						if p, err := s.QueryMarketPoints(ctx, q); err != nil || p.Count != 2 {
							t.Errorf("concurrent cold read count=%d err=%v", p.Count, err)
						}
					})
				}
				wg.Wait()
			}
			p, err := s.QueryMarketPoints(ctx, q)
			if !broken {
				if err != nil || p.Count != 2 || p.Quality != "recorded" {
					t.Errorf("intact count=%d quality=%s err=%v", p.Count, p.Quality, err)
				}
				return
			}
			if err == nil || len(p.Points) != 0 {
				t.Errorf("incomplete count=%d quality=%s err=%v", p.Count, p.Quality, err)
			}
			if got, err := os.ReadFile(dst + "-wal"); cut == nil && !os.IsNotExist(err) || cut != nil && (err != nil || !bytes.Equal(got, cut)) {
				t.Error("WAL recreated or altered")
			}
			if got, err := os.ReadFile(dst + "-shm"); err != nil || !bytes.Equal(got, shm) {
				t.Error("SHM evidence changed")
			}
			if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, base) {
				t.Fatal("main database changed")
			}
			// Supplying the exact missing fixture file must allow a clean retry.
			put("-wal", wal)
			if p, err := s.QueryMarketPoints(ctx, q); err != nil || p.Count != 2 || p.Quality != "recorded" || p.Points[1].Meta["tradeId"] != "second" {
				t.Errorf("restore count=%d quality=%s err=%v", p.Count, p.Quality, err)
			}
		})
	}
}

func TestRecorderLiquidationGapCapacity(t *testing.T) {
	ctx := t.Context()
	const day int64 = 86400
	const start int64 = 21000 * day
	cfg := Config{FixtureMode: true, DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(start+24*day, 0) }}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	liq := LiquidationEvent{ID: "seed", Venue: VenueBinance, Symbol: "BTCUSDT", Base: "BTC", Price: 100, Size: 1, Side: "long", Time: start * 1000, AvailableAtMs: start*1000 + 1}
	if err := s.store.InsertRecordedLiquidations(ctx, []LiquidationEvent{liq}); err != nil {
		t.Fatal(err)
	}
	// 32 bases across four sources can fill the 2048 retained summaries
	// in 16 days. Each daily drain is distinct, even across restart.
	for d := range 18 {
		for _, venue := range []string{VenueBinance, VenueOKX, VenueBybit, VenueLighter} {
			for i := range 32 {
				symbol := fmt.Sprintf("S%d", i)
				if i == 0 {
					symbol = liq.Symbol
				}
				at := start + int64(d)*day + 10
				s.noteGap(RecordingGap{Venue: venue, Symbol: symbol, Stream: "liquidation", Reason: "delivery gap", First: at, Last: at})
			}
		}
		if d == 16 {
			if _, err := s.store.metaDB.ExecContext(ctx, `CREATE TRIGGER ignore_summary BEFORE INSERT ON recorder_gaps WHEN NEW.reason='compacted recording gaps' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
				t.Fatal(err)
			}
			s.flushRecordingGaps()
			onDisk, err := s.store.recorderGaps(ctx, -1)
			if err != nil || len(onDisk) != 2048 || len(s.rec.gaps) != 128 {
				t.Fatalf("ignored summary lost evidence: durable=%d pending=%d err=%v", len(onDisk), len(s.rec.gaps), err)
			}
			if _, err := s.store.metaDB.ExecContext(ctx, `DROP TRIGGER ignore_summary`); err != nil {
				t.Fatal(err)
			}
		}
		s.flushRecordingGaps()
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = nil
	reopened, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	gaps, err := reopened.recordingGaps(ctx, -1)
	if err != nil || len(gaps) > 2048 {
		t.Fatalf("gaps=%d err=%v", len(gaps), err)
	}
	for d := range 18 {
		at := start + int64(d)*day + 10
		if !gaps.overlaps(liq.Venue, liq.Symbol, "liquidation", at, at) {
			t.Fatalf("lost day %d", d)
		}
	}
	p, err := reopened.QueryMarketPoints(ctx, MarketPointsQuery{Dataset: "liquidations", Venue: liq.Venue, Symbol: liq.Symbol, Base: liq.Base, From: start, To: start + 59})
	if err != nil || p.Count != 1 || p.Quality != "partial" {
		t.Fatalf("after repeated drains: quality=%s count=%d err=%v", p.Quality, p.Count, err)
	}
	if gaps.overlaps(liq.Venue, liq.Symbol, "trade", start, start+59) || gaps.overlaps(liq.Venue, liq.Symbol, "liquidation", start+17*day+60, start+18*day) {
		t.Fatal("unrelated stream or later interval downgraded")
	}
}
