package marketdata

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

func TestStorePartitioningPruneAndWatchlists(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	nowTime := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	store, err := NewStore(dir, func() time.Time { return nowTime })
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Verify isolation inside <dir>/marketdata/ and no core.sqlite touches.
	if _, err := os.Stat(filepath.Join(dir, "core.sqlite")); !os.IsNotExist(err) {
		t.Fatalf("core.sqlite should not exist in empty test dir")
	}

	augTs := time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC).Unix()
	novTs := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).Unix()
	candles := []Candle{
		{Time: augTs, Open: 90, High: 95, Low: 88, Close: 94, Volume: 120},
		{Time: novTs, Open: 100, High: 105, Low: 99, Close: 104, Volume: 220},
	}
	if err := store.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1h", candles); err != nil {
		t.Fatalf("UpsertCandles failed: %v", err)
	}
	// Idempotent upsert overwrite.
	candles[1].Close = 106
	if err := store.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1h", candles); err != nil {
		t.Fatalf("UpsertCandles second write failed: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dir, marketDataDirName, "candles_2026_08.sqlite")); err != nil {
		t.Fatalf("expected 2026_08 partition: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, marketDataDirName, "candles_2026_11.sqlite")); err != nil {
		t.Fatalf("expected 2026_11 partition: %v", err)
	}

	got, err := store.QueryCandles(ctx, VenueHyperliquid, "BTC", "1h", augTs-10, novTs+10, 50)
	if err != nil {
		t.Fatalf("QueryCandles failed: %v", err)
	}
	if len(got) != 2 || got[1].Close != 106 {
		t.Fatalf("unexpected queried candles: %+v", got)
	}

	pruned, err := store.PruneOldPartitions(t.Context(), 45)
	if err != nil {
		t.Fatalf("PruneOldPartitions failed: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("expected 1 pruned partition (2026_08), got %d", pruned)
	}
	if _, err := os.Stat(filepath.Join(dir, marketDataDirName, "candles_2026_08.sqlite")); !os.IsNotExist(err) {
		t.Fatalf("expected 2026_08 partition removed")
	}

	// Watchlist CRUD.
	saved, err := store.SaveWatchlist(ctx, Watchlist{
		ID:   "perps-main",
		Name: "Perps Main",
		Items: []WatchlistItem{
			{Venue: VenueHyperliquid, Symbol: "ETH", Interval: "15m", Style: StyleHeikinAshi},
		},
	})
	if err != nil {
		t.Fatalf("SaveWatchlist failed: %v", err)
	}
	if saved.ID != "perps-main" || len(saved.Items) != 1 {
		t.Fatalf("unexpected saved watchlist: %+v", saved)
	}
	lists, err := store.ListWatchlists(ctx)
	if err != nil || len(lists) != 1 {
		t.Fatalf("ListWatchlists failed: len=%d err=%v", len(lists), err)
	}
	if deleted, err := store.DeleteWatchlist(ctx, "perps-main"); err != nil || !deleted {
		t.Fatalf("DeleteWatchlist failed: deleted=%v err=%v", deleted, err)
	}
	if _, err := store.SaveWatchlist(ctx, Watchlist{ID: "../bad", Name: "Invalid"}); err == nil {
		t.Fatal("expected invalid watchlist id error")
	}
}

func TestStoreChartDrawingsCRUDAndLimits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	nowTime := time.Date(2026, 11, 25, 18, 0, 0, 0, time.UTC)
	store, err := NewStore(dir, func() time.Time { return nowTime })
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// 1. Save horizontal line, trendline, and fib drawings.
	hline, err := store.SaveDrawing(ctx, ChartDrawing{
		ID:     "draw-hline-btc",
		Venue:  VenueHyperliquid,
		Symbol: "BTC",
		Kind:   DrawingKindHLine,
		P1:     DrawingPoint{Time: 1764000000, Price: 95000},
		Label:  "Breakout level",
	})
	if err != nil {
		t.Fatalf("SaveDrawing hline failed: %v", err)
	}
	if hline.CreatedAt != nowTime.Unix() || hline.UpdatedAt != nowTime.Unix() {
		t.Fatalf("unexpected timestamps on hline: %+v", hline)
	}

	trend, err := store.SaveDrawing(ctx, ChartDrawing{
		ID:       "draw-trend-btc",
		Venue:    VenueHyperliquid,
		Symbol:   "BTC",
		Interval: "1h",
		Kind:     DrawingKindTrendline,
		P1:       DrawingPoint{Time: 1000, Price: 90000},
		P2:       &DrawingPoint{Time: 2000, Price: 92000},
	})
	if err != nil {
		t.Fatalf("SaveDrawing trendline failed: %v", err)
	}
	if lvl, ok := EvaluateDrawingPrice(trend, 3000); !ok || lvl != 94000 {
		t.Fatalf("EvaluateDrawingPrice trendline = (%v, %v), want (94000, true)", lvl, ok)
	}
	// Vertical trendline avoids division by zero.
	vert := ChartDrawing{
		ID:   "draw-vert",
		Kind: DrawingKindTrendline,
		P1:   DrawingPoint{Time: 1000, Price: 90000},
		P2:   &DrawingPoint{Time: 1000, Price: 91500},
	}
	if lvl, ok := EvaluateDrawingPrice(vert, 2500); !ok || lvl != 91500 {
		t.Fatalf("EvaluateDrawingPrice vertical trendline = (%v, %v), want (91500, true)", lvl, ok)
	}

	fib, err := store.SaveDrawing(ctx, ChartDrawing{
		ID:       "draw-fib-eth",
		Venue:    VenueHyperliquid,
		Symbol:   "ETH",
		Interval: "15m",
		Kind:     DrawingKindFib,
		P1:       DrawingPoint{Time: 1000, Price: 3000},
		P2:       &DrawingPoint{Time: 2000, Price: 4000},
	})
	if err != nil {
		t.Fatalf("SaveDrawing fib failed: %v", err)
	}
	// Fib 0.618 retracement from 4000 high down to 3000 low = 3382.
	if lvl, ok := EvaluateDrawingPrice(fib, 2500); !ok || lvl < 3381.9 || lvl > 3382.1 {
		t.Fatalf("EvaluateDrawingPrice fib = (%v, %v), want (~3382, true)", lvl, ok)
	}

	// Update preserves createdAt while bumping updatedAt.
	nowTime = nowTime.Add(5 * time.Minute)
	updated, err := store.SaveDrawing(ctx, ChartDrawing{
		ID:     "draw-hline-btc",
		Venue:  VenueHyperliquid,
		Symbol: "BTC",
		Kind:   DrawingKindHLine,
		P1:     DrawingPoint{Time: 1764000000, Price: 95500},
		Label:  "Adjusted breakout",
	})
	if err != nil {
		t.Fatalf("SaveDrawing update failed: %v", err)
	}
	if updated.CreatedAt != hline.CreatedAt || updated.UpdatedAt <= hline.UpdatedAt {
		t.Fatalf("update did not preserve createdAt/bump updatedAt: old=%+v new=%+v", hline, updated)
	}

	// Filter by venue + symbol + interval includes symbol-wide (empty interval) drawings.
	listBTC1h, err := store.ListDrawings(ctx, VenueHyperliquid, "BTC", "1h")
	if err != nil || len(listBTC1h) != 2 {
		t.Fatalf("ListDrawings BTC 1h = (%d, %v), want 2", len(listBTC1h), err)
	}
	gotFib, found, err := store.GetDrawing(ctx, "draw-fib-eth")
	if err != nil || !found || gotFib.Kind != DrawingKindFib {
		t.Fatalf("GetDrawing fib = (%+v, %v, %v)", gotFib, found, err)
	}

	// Reject malformed inputs.
	for _, bad := range []ChartDrawing{
		{ID: "../bad", Venue: VenueHyperliquid, Symbol: "BTC", Kind: DrawingKindHLine, P1: DrawingPoint{Time: 1, Price: 1}},
		{ID: "bad-kind", Venue: VenueHyperliquid, Symbol: "BTC", Kind: "unsupported_shape", P1: DrawingPoint{Time: 1, Price: 1}},
		{ID: "bad-triangle-no-p3", Venue: VenueHyperliquid, Symbol: "BTC", Kind: DrawingKindTriangle, P1: DrawingPoint{Time: 1, Price: 1}, P2: &DrawingPoint{Time: 2, Price: 2}},
		{ID: "bad-price", Venue: VenueHyperliquid, Symbol: "BTC", Kind: DrawingKindHLine, P1: DrawingPoint{Time: 1, Price: 0}},
		{ID: "missing-p2", Venue: VenueHyperliquid, Symbol: "BTC", Kind: DrawingKindTrendline, P1: DrawingPoint{Time: 1, Price: 100}},
	} {
		if _, err := store.SaveDrawing(ctx, bad); err == nil {
			t.Fatalf("expected validation error for drawing %+v", bad)
		}
	}

	// Delete drawing.
	if deleted, err := store.DeleteDrawing(ctx, "draw-fib-eth"); err != nil || !deleted {
		t.Fatalf("DeleteDrawing failed: deleted=%v err=%v", deleted, err)
	}
	if _, found, err := store.GetDrawing(ctx, "draw-fib-eth"); err != nil || found {
		t.Fatalf("expected deleted drawing absent: found=%v err=%v", found, err)
	}

	// Enforce per-symbol limit (maxDrawingsPerSymbol = 64). Already 2 saved for hyperliquid:BTC.
	for i := 2; i < maxDrawingsPerSymbol; i++ {
		if _, err := store.SaveDrawing(ctx, ChartDrawing{
			ID:     "draw-cap-" + string(rune('a'+i/26)) + string(rune('a'+i%26)),
			Venue:  VenueHyperliquid,
			Symbol: "BTC",
			Kind:   DrawingKindHLine,
			P1:     DrawingPoint{Time: int64(1000 + i), Price: float64(90000 + i)},
		}); err != nil {
			t.Fatalf("cap setup save %d failed: %v", i, err)
		}
	}
	if _, err := store.SaveDrawing(ctx, ChartDrawing{
		ID:     "draw-cap-overflow",
		Venue:  VenueHyperliquid,
		Symbol: "BTC",
		Kind:   DrawingKindHLine,
		P1:     DrawingPoint{Time: 2000, Price: 99999},
	}); err == nil {
		t.Fatal("expected per-symbol drawings limit error")
	}

	// Phase 3A drawing kinds (avwap, channel with p3, long_rr, short_rr, alert_line) round-trip cleanly.
	solDrawings := []ChartDrawing{
		{
			ID: "draw-avwap-sol", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindAVWAP,
			P1: DrawingPoint{Time: 1764000000, Price: 185}, Label: "AVWAP",
		},
		{
			ID: "draw-channel-sol", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindChannel,
			P1: DrawingPoint{Time: 1764000000, Price: 180}, P2: &DrawingPoint{Time: 1764003600, Price: 190}, P3: &DrawingPoint{Time: 1764001800, Price: 195},
		},
		{
			ID: "draw-longrr-sol", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindLongRR,
			P1: DrawingPoint{Time: 1764000000, Price: 185}, P2: &DrawingPoint{Time: 1764003600, Price: 180}, P3: &DrawingPoint{Time: 1764003600, Price: 195},
		},
		{
			ID: "draw-shortrr-sol", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindShortRR,
			P1: DrawingPoint{Time: 1764000000, Price: 200}, P2: &DrawingPoint{Time: 1764003600, Price: 205}, P3: &DrawingPoint{Time: 1764003600, Price: 190},
		},
		{
			ID: "draw-alert-sol", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindAlertLine,
			P1: DrawingPoint{Time: 1764000000, Price: 210}, Label: "ALERT",
		},
		{
			ID: "draw-text-sol", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindText,
			P1: DrawingPoint{Time: 1764000000, Price: 192}, Label: "Support break",
		},
		{
			ID: "draw-rect-sol", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindRect,
			P1: DrawingPoint{Time: 1764000000, Price: 184}, P2: &DrawingPoint{Time: 1764003600, Price: 196}, Label: "Supply zone",
		},
	}
	for _, sd := range solDrawings {
		saved, sErr := store.SaveDrawing(ctx, sd)
		if sErr != nil {
			t.Fatalf("SaveDrawing(%s): %v", sd.ID, sErr)
		}
		got, found, gErr := store.GetDrawing(ctx, saved.ID)
		if gErr != nil || !found || got.Kind != sd.Kind {
			t.Fatalf("GetDrawing(%s) = (%+v, %v, %v)", sd.ID, got, found, gErr)
		}
		if sd.P3 != nil && (got.P3 == nil || got.P3.Price != sd.P3.Price) {
			t.Fatalf("expected P3 preserved on %s, got %+v", sd.ID, got.P3)
		}
		if lvl, ok := EvaluateDrawingPrice(got, 1764001800); !ok || lvl <= 0 {
			t.Fatalf("EvaluateDrawingPrice(%s) = (%v, %v)", sd.ID, lvl, ok)
		}
	}

	// PR 6L.2 multi-point + metadata drawing kinds round-trip cleanly.
	studioDrawings := []ChartDrawing{
		{
			ID: "draw-xabcd-sol", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindXABCD,
			P1: DrawingPoint{Time: 1764000000, Price: 180},
			Points: []DrawingPoint{
				{Time: 1764000000, Price: 180},
				{Time: 1764003600, Price: 205},
				{Time: 1764007200, Price: 190},
				{Time: 1764010800, Price: 200},
				{Time: 1764014400, Price: 185},
			},
			Meta: map[string]any{"pattern": "gartley", "showRatios": true},
		},
		{
			ID: "draw-pitchfork-sol", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindPitchfork,
			P1: DrawingPoint{Time: 1764000000, Price: 175},
			P2: &DrawingPoint{Time: 1764003600, Price: 210},
			P3: &DrawingPoint{Time: 1764007200, Price: 185},
		},
		{
			ID: "draw-stamp-sol", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindStamp,
			P1: DrawingPoint{Time: 1764000000, Price: 195}, Label: "Breakout",
			Meta: map[string]any{"stamp": "rocket", "size": 1.25},
		},
		{
			ID: "draw-brush-sol", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindBrush,
			P1: DrawingPoint{Time: 1764000000, Price: 190},
			Points: []DrawingPoint{
				{Time: 1764000000, Price: 190},
				{Time: 1764001800, Price: 193},
				{Time: 1764003600, Price: 191},
			},
		},
	}
	for _, sd := range studioDrawings {
		saved, sErr := store.SaveDrawing(ctx, sd)
		if sErr != nil {
			t.Fatalf("SaveDrawing(%s): %v", sd.ID, sErr)
		}
		got, found, gErr := store.GetDrawing(ctx, saved.ID)
		if gErr != nil || !found || got.Kind != sd.Kind {
			t.Fatalf("GetDrawing(%s) = (%+v, %v, %v)", sd.ID, got, found, gErr)
		}
		if len(sd.Points) > 0 && len(got.Points) != len(sd.Points) {
			t.Fatalf("expected %d points on %s, got %d", len(sd.Points), sd.ID, len(got.Points))
		}
		if len(sd.Meta) > 0 && len(got.Meta) != len(sd.Meta) {
			t.Fatalf("expected meta preserved on %s, got %+v", sd.ID, got.Meta)
		}
		if lvl, ok := EvaluateDrawingPrice(got, 1764009000); !ok || lvl <= 0 {
			t.Fatalf("EvaluateDrawingPrice(%s) = (%v, %v)", sd.ID, lvl, ok)
		}
	}

	// Reject oversized multi-point & malicious meta payloads.
	tooManyPts := make([]DrawingPoint, maxDrawingPoints+1)
	for i := range tooManyPts {
		tooManyPts[i] = DrawingPoint{Time: int64(1000 + i), Price: 100 + float64(i)}
	}
	if _, err := store.SaveDrawing(ctx, ChartDrawing{
		ID: "draw-too-many", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindBrush,
		P1: tooManyPts[0], Points: tooManyPts,
	}); err == nil {
		t.Fatal("expected maxDrawingPoints validation error")
	}
	if _, err := store.SaveDrawing(ctx, ChartDrawing{
		ID: "draw-bad-meta-key", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindStamp,
		P1: DrawingPoint{Time: 1000, Price: 100}, Meta: map[string]any{"bad key!": "x"},
	}); err == nil {
		t.Fatal("expected invalid meta key error")
	}
	if _, err := store.SaveDrawing(ctx, ChartDrawing{
		ID: "draw-bad-meta-nested", Venue: VenueHyperliquid, Symbol: "SOL", Kind: DrawingKindStamp,
		P1: DrawingPoint{Time: 1000, Price: 100}, Meta: map[string]any{"nested": map[string]any{"a": 1}},
	}); err == nil {
		t.Fatal("expected unsupported nested meta value error")
	}
}

func TestParseCSVOHLCVAndCustomFeeds(t *testing.T) {
	csv := "timestamp,open,high,low,close,volume\n" +
		"2026-11-20,100,110,95,108,500\n" +
		"2026-11-21 12:00:00,108,115,106,112,750\n" +
		"1795266000000,112,120,110,118,900\n"
	candles, err := ParseCSVOHLCV(csv)
	if err != nil {
		t.Fatalf("ParseCSVOHLCV: %v", err)
	}
	if len(candles) != 3 || candles[2].Close != 118 || candles[2].Time != 1795266000 {
		t.Fatalf("unexpected parsed candles: %+v", candles)
	}
	if _, err := ParseCSVOHLCV("bad,row,1,2,3"); err == nil {
		t.Fatal("expected malformed CSV timestamp rejection")
	}
	if _, err := ParseCSVOHLCV("1795262400,100,90,95,98,1"); err == nil {
		t.Fatal("expected high < open OHLC rejection")
	}

	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	// Empty custom feed returns empty slice even in FixtureMode.
	emptySeries, err := svc.GetCandles(t.Context(), VenueCustom, "MYFEED", "1h", TransformOptions{Style: StyleStandard}, 50)
	if err != nil || len(emptySeries.Candles) != 0 {
		t.Fatalf("expected empty custom series, got %+v err=%v", emptySeries, err)
	}

	sum, err := svc.IngestCustomCandles(t.Context(), IngestCandlesRequest{
		Symbol:   "MYFEED",
		Interval: "1d",
		Format:   "csv",
		CSV:      csv,
	})
	if err != nil || sum.BarCount != 3 {
		t.Fatalf("IngestCustomCandles failed: %+v err=%v", sum, err)
	}
	series, err := svc.GetCandles(t.Context(), VenueCustom, "MYFEED", "1d", TransformOptions{Style: StyleHeikinAshi}, 50)
	if err != nil || len(series.Candles) != 3 || series.Source != "custom" {
		t.Fatalf("GetCandles custom HEIKIN failed: %+v err=%v", series, err)
	}
	feeds, err := svc.ListCustomFeeds(t.Context())
	if err != nil || len(feeds) != 1 || feeds[0].Symbol != "MYFEED" {
		t.Fatalf("ListCustomFeeds failed: %+v err=%v", feeds, err)
	}
	insts, err := svc.ListInstruments(t.Context(), VenueCustom)
	if err != nil || len(insts) != 1 || insts[0].Symbol != "MYFEED" {
		t.Fatalf("ListInstruments(custom) failed: %+v err=%v", insts, err)
	}
}

func TestE7PartitionMaintenanceOwnership(t *testing.T) {
	s, err := NewStore(t.TempDir(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetMaxOpenPartitions(1)
	m, err := s.borrowPartitionDB("202611", true)
	if err != nil {
		t.Fatal(err)
	}
	s.releasePartitionDB(m)
	day := "20261201"
	rec, err := s.borrowRecorderPartitionDB(day, true)
	if err != nil {
		t.Fatal(err)
	}
	s.releasePartitionDB(rec)
	prev := filepath.Join(s.dir, partitionFileName("202611"))
	current := filepath.Join(s.dir, recorderFileName(day))
	if sqliteutil.LookupRegisteredDB(prev) != nil || sqliteutil.LookupRegisteredDB(current) != rec.db {
		t.Error("evicted candle retained by maintenance or recorder missing")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if sqliteutil.LookupRegisteredDB(current) != nil {
		t.Error("recorder registration survived close")
	}
}

func TestStageEAuditPartitionLeaseShutdown(t *testing.T) {
	s, err := NewStore(t.TempDir(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	month, err := s.borrowPartitionDB("202612", true)
	if err != nil {
		t.Fatal(err)
	}
	day, err := s.borrowRecorderPartitionDB("20261201", true)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	for path, h := range map[string]*partitionHandle{partitionFileName("202612"): month, recorderFileName("20261201"): day} {
		path = filepath.Join(s.dir, path)
		if h.db == nil || sqliteutil.LookupRegisteredDB(path) != h.db {
			t.Fatal("active lease closed prematurely")
		}
		if err := sqliteutil.Checkpoint(t.Context(), nil, path, true); err != nil || h.db.Ping() != nil {
			t.Fatal("maintenance disrupted leased partition", err)
		}
		s.releasePartitionDB(h)
		if h.db != nil || h.readDB != nil || sqliteutil.LookupRegisteredDB(path) != nil {
			t.Fatal("released lease still registered")
		}
	}
}

func TestImportTimestampAndShape(t *testing.T) {
	for _, stamp := range []string{"946684800", "946684800000", "946684800000000", "946684800000000000"} {
		if got, err := parseCSVTimestamp(stamp); err != nil || got != 946684800 {
			t.Errorf("%s became %d (%v)", stamp, got, err)
		}
	}
	rows, err := ParseCSVOHLCV("2026-11-01T01:30:00-04:00,1,1,1,1\n2026-11-01T01:30:00-05:00,2,2,2,2")
	if err != nil || len(rows) != 2 || rows[1].Time-rows[0].Time != 3600 {
		t.Fatalf("repeated DST hour: %v, %v", rows, err)
	}
	for _, raw := range []string{
		"2026-11-01T01:30:00,1,1,1,1",
		"time,open,high,low,close,trades\n1795262400,1,1,1,1,oops",
		"time,open,high,low,close,close\n1795262400,1,2,1,1,2",
		"open,high,low,close,volume,time\n1,1,1,1,1",
	} {
		if got, e := ParseCSVOHLCV(raw); e == nil || len(got) > 0 {
			t.Errorf("accepted malformed row %q", raw)
		}
	}
}

func TestWeeklyMarketBoundaries(t *testing.T) {
	monday := time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)
	now := monday.AddDate(0, 0, 7)
	const week = 7 * 86400
	var bars []Candle
	fc := newFeedCache(func() time.Time { return now })
	defer fc.acquireInterval(VenueHyperliquid, "BTC", "1w")()
	for i := 0; i < 7; i++ {
		stamp := monday.AddDate(0, 0, i).Unix()
		px := float64(i + 1)
		bars = append(bars, Candle{Time: stamp, Open: px, Low: px, High: px, Close: px, Volume: 1})
		fc.AppendTrade(VenueHyperliquid, "BTC", TradeTick{Time: stamp * 1000, Price: px, Size: 1})
	}
	active, _, _ := fc.GetCandles(VenueHyperliquid, "BTC", "1w", 10)
	fc.UpsertCandles(VenueHyperliquid, "ETH", "1m", bars)
	lazy, _, _ := fc.GetCandles(VenueHyperliquid, "ETH", "1w", 10)
	for label, rows := range map[string][]Candle{"history": resampleCandles(bars, week), "active": active, "lazy": lazy, "index": rollupBars(bars, week)} {
		if len(rows) != 1 || rows[0].Time != monday.Unix() || rows[0].Volume != 7 || rows[0].Open != 1 || rows[0].Close != 7 {
			t.Errorf("%s split a UTC week into %d buckets", label, len(rows))
		}
	}
	s, err := NewService(Config{FixtureMode: true, DataDir: t.TempDir(), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	series, err := s.GetCandles(t.Context(), VenueHyperliquid, "BTC", "1w", TransformOptions{}, 2)
	if err != nil || len(series.Candles) != 2 || series.Candles[1].Time != monday.Unix() {
		t.Errorf("weekly fixture did not close at UTC Monday: %+v %v", series.Candles, err)
	}
}
