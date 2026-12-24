package marketdata

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPR6H1NonDestructiveGapScanRepairAndExport(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	baseTs := int64(1_760_000_400) // aligned to 1h
	nowTime := time.Unix(baseTs+12*3600+1800, 0).UTC()

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return nowTime },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// Seed 2 historical bars with distinctive prices, leave a 4-hour interior gap, then 2 newer bars.
	existing := []Candle{
		{Time: baseTs, Open: 50001, High: 50010, Low: 49990, Close: 50005, Volume: 12},
		{Time: baseTs + 3600, Open: 50005, High: 50020, Low: 50000, Close: 50015, Volume: 15},
		// Gap: +2h, +3h, +4h, +5h missing (4 interior bars)
		{Time: baseTs + 6*3600, Open: 50100, High: 50150, Low: 50090, Close: 50120, Volume: 20},
		{Time: baseTs + 7*3600, Open: 50120, High: 50160, Low: 50110, Close: 50140, Volume: 22},
		// Tail gap: +8h..+11h missing (4 tail bars)
	}
	if err := svc.store.UpsertCandles(ctx, VenueHyperliquid, "BTC", "1h", existing); err != nil {
		t.Fatalf("UpsertCandles: %v", err)
	}

	// 1. StorageInventory must accurately report Hyperliquid BTC 1h.
	inv, err := svc.StorageInventory(ctx, "")
	if err != nil {
		t.Fatalf("StorageInventory: %v", err)
	}
	if inv.TotalBars != 4 || len(inv.ByVenue) != 1 || inv.ByVenue[0].Venue != VenueHyperliquid || inv.TotalDiskBytes <= 0 {
		t.Fatalf("unexpected inventory: %+v", inv)
	}

	// 2. ScanStorageGaps must detect both the 4-bar interior gap and the tail gap.
	scan, err := svc.ScanStorageGaps(ctx, GapScanRequest{Venue: VenueHyperliquid})
	if err != nil {
		t.Fatalf("ScanStorageGaps: %v", err)
	}
	if scan.SeriesWithGap != 1 || scan.TotalGaps != 2 || len(scan.Reports) != 1 {
		t.Fatalf("expected 1 series with 2 gaps (interior + tail), got %+v", scan)
	}
	if scan.Reports[0].Gaps[0].Kind != "interior" || scan.Reports[0].Gaps[0].MissingBars != 4 {
		t.Fatalf("unexpected interior gap: %+v", scan.Reports[0].Gaps[0])
	}
	if scan.Reports[0].Gaps[1].Kind != "tail" || scan.Reports[0].Gaps[1].MissingBars < 3 {
		t.Fatalf("unexpected tail gap: %+v", scan.Reports[0].Gaps[1])
	}

	// 3. RepairStorageGaps must insert ONLY missing bars without modifying existing bar prices!
	rep, err := svc.RepairStorageGaps(ctx, GapRepairRequest{Venue: VenueHyperliquid, Symbol: "BTC", Interval: "1h"})
	if err != nil {
		t.Fatalf("RepairStorageGaps: %v", err)
	}
	if rep.RepairedSeries != 1 || rep.GapsFilled != 2 || rep.BarsInserted < 7 {
		t.Fatalf("unexpected repair result: %+v", rep)
	}

	after, err := svc.store.QueryCandles(ctx, VenueHyperliquid, "BTC", "1h", baseTs, baseTs+15*3600, 100)
	if err != nil {
		t.Fatalf("QueryCandles after repair: %v", err)
	}
	if len(after) < 11 {
		t.Fatalf("expected >=11 bars after repair, got %d", len(after))
	}
	if after[0].Open != 50001 || after[0].Close != 50005 {
		t.Fatalf("existing historical bar was modified during non-destructive repair: %+v", after[0])
	}

	// 4. Non-destructive CSV upload (default fill_missing) must NOT overwrite existing bars.
	sumFill, err := svc.IngestCustomCandles(ctx, IngestCandlesRequest{
		Venue:    VenueHyperliquid,
		Symbol:   "BTC",
		Interval: "1h",
		Format:   "csv",
		CSV: "timestamp,open,high,low,close,volume\n" +
			"1760000400,99999,99999,99999,99999,1\n" +
			"1759996800,49950,49990,49940,49980,8\n",
	})
	if err != nil {
		t.Fatalf("IngestCustomCandles(fill_missing): %v", err)
	}
	if sumFill.InsertedCount != 1 || sumFill.SkippedCount != 1 || sumFill.MergeMode != "fill_missing" {
		t.Fatalf("expected 1 inserted + 1 skipped in fill_missing mode, got %+v", sumFill)
	}
	checkBar, err := svc.store.QueryCandles(ctx, VenueHyperliquid, "BTC", "1h", baseTs, baseTs, 10)
	if err != nil || len(checkBar) != 1 || checkBar[0].Open != 50001 {
		t.Fatalf("fill_missing overwrote existing bar: %+v err=%v", checkBar, err)
	}

	// 5. Explicit overwrite mode must update existing bars when requested.
	sumOW, err := svc.IngestCustomCandles(ctx, IngestCandlesRequest{
		Venue:     VenueHyperliquid,
		Symbol:    "BTC",
		Interval:  "1h",
		Format:    "csv",
		MergeMode: "overwrite",
		CSV:       "timestamp,open,high,low,close,volume\n1760000400,51234,51300,51100,51250,42\n",
	})
	if err != nil || sumOW.MergeMode != "overwrite" {
		t.Fatalf("IngestCustomCandles(overwrite): %+v err=%v", sumOW, err)
	}
	checkOW, _ := svc.store.QueryCandles(ctx, VenueHyperliquid, "BTC", "1h", baseTs, baseTs, 10)
	if len(checkOW) != 1 || checkOW[0].Open != 51234 {
		t.Fatalf("overwrite mode failed to update bar: %+v", checkOW)
	}

	// 6. Export CSV, JSON, and whole-venue ZIP cleanly.
	var csvBuf bytes.Buffer
	nCSV, err := svc.ExportCandlesCSV(ctx, &csvBuf, VenueHyperliquid, "BTC", "1h", 0, 0)
	if err != nil || nCSV < 12 || !strings.HasPrefix(csvBuf.String(), "timestamp,open,high,low,close,volume") {
		t.Fatalf("ExportCandlesCSV failed: n=%d err=%v", nCSV, err)
	}

	var jsonBuf bytes.Buffer
	nJSON, err := svc.ExportCandlesJSON(ctx, &jsonBuf, VenueHyperliquid, "BTC", "1h", 0, 0)
	if err != nil || nJSON != nCSV {
		t.Fatalf("ExportCandlesJSON failed: n=%d err=%v", nJSON, err)
	}
	var parsedJSON struct {
		Venue   string   `json:"venue"`
		Symbol  string   `json:"symbol"`
		Candles []Candle `json:"candles"`
	}
	if err := json.Unmarshal(jsonBuf.Bytes(), &parsedJSON); err != nil || len(parsedJSON.Candles) != nJSON {
		t.Fatalf("ExportCandlesJSON invalid JSON: %v len=%d", err, len(parsedJSON.Candles))
	}

	var zipBuf bytes.Buffer
	files, err := svc.ExportVenueZip(ctx, &zipBuf, VenueHyperliquid, "", 0, 0)
	if err != nil || files != 1 {
		t.Fatalf("ExportVenueZip failed: files=%d err=%v", files, err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil || len(zr.File) != 1 || !strings.HasSuffix(zr.File[0].Name, "_BTC_1h.csv") {
		t.Fatalf("unexpected zip entries: %+v err=%v", zr, err)
	}

	// 7. DeleteStoredSeries removes the series cleanly.
	delBars, err := svc.DeleteStoredSeries(ctx, VenueHyperliquid, "BTC", "1h")
	if err != nil || delBars < 12 {
		t.Fatalf("DeleteStoredSeries: bars=%d err=%v", delBars, err)
	}
	invAfter, _ := svc.StorageInventory(ctx, VenueHyperliquid)
	if invAfter.TotalBars != 0 {
		t.Fatalf("expected 0 bars after delete, got %d", invAfter.TotalBars)
	}
}

func TestPR6H1TradFiWeekendGapSkippedAndVenueTelemetryRecorded(t *testing.T) {
	t.Parallel()

	// Friday 20:00 UTC -> Monday 14:00 UTC (66h weekend closure on Yahoo SPX) must NOT flag a gap.
	fri := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC).Unix()
	mon := time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC).Unix()
	gaps := detectTimestampGaps(VenueYahoo, "SPX", []int64{fri, mon}, 3600, mon+3600)
	if len(gaps) != 0 {
		t.Fatalf("expected weekend TradFi closure to be ignored, got %+v", gaps)
	}
	// Same 66h gap on 24/7 Hyperliquid BTC MUST flag an interior gap!
	cryptoGaps := detectTimestampGaps(VenueHyperliquid, "BTC", []int64{fri, mon}, 3600, mon+3600)
	if len(cryptoGaps) != 1 || cryptoGaps[0].Kind != "interior" || cryptoGaps[0].MissingBars != 65 {
		t.Fatalf("expected 65-bar interior gap on 24/7 crypto, got %+v", cryptoGaps)
	}

	// Verify upstreamClient records live per-venue telemetry (200 OK, 429 rate-limit, 451 geo-block).
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	cli := newUpstreamClient(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Hostname() {
		case "www.okx.com":
			return &http.Response{StatusCode: 200, Body: http.NoBody, Header: make(http.Header)}, nil
		case "fapi.binance.com":
			return &http.Response{StatusCode: 451, Body: http.NoBody, Header: make(http.Header)}, nil
		case "api.geckoterminal.com":
			hdr := make(http.Header)
			hdr.Set("Retry-After", "10")
			return &http.Response{StatusCode: 429, Body: http.NoBody, Header: hdr}, nil
		default:
			return &http.Response{StatusCode: 500, Body: http.NoBody, Header: make(http.Header)}, nil
		}
	}))
	cli.now = func() time.Time { return now }
	cli.telemetry = newVenueTelemetryStore(cli.now)

	_, _ = cli.get(context.Background(), "https://www.okx.com/api/v5/market/tickers")
	_, _ = cli.get(context.Background(), "https://fapi.binance.com/fapi/v1/ping")
	_, _ = cli.get(context.Background(), "https://api.geckoterminal.com/api/v2/networks/solana/pools")

	snap := cli.telemetry.snapshot(cli.activeCooldownsByPlugin(), nil)
	if snap["okx"].RequestsToday != 1 || snap["okx"].ErrorsToday != 0 || snap["okx"].LastSuccessAt == 0 {
		t.Fatalf("unexpected okx telemetry: %+v", snap["okx"])
	}
	if !snap["binance"].GeoBlocked || snap["binance"].LastHTTPStatus != 451 {
		t.Fatalf("expected binance geoBlocked=true HTTP 451, got %+v", snap["binance"])
	}
	if snap["solana"].RateLimitsToday != 1 || snap["solana"].CooldownSec < 5 {
		t.Fatalf("expected solana rateLimitsToday=1 & active cooldown, got %+v", snap["solana"])
	}
}

func TestPR6H1SyncWorkerDefaultIntervalsAndExecution(t *testing.T) {
	t.Parallel()

	if ivs := DefaultWatchlistIntervals(VenueHyperliquid, false); strings.Join(ivs, ",") != "5m,15m,1h,4h,1d" {
		t.Fatalf("unexpected HL default intervals: %v", ivs)
	}
	if ivs := DefaultWatchlistIntervals(VenueHyperliquid, true); strings.Join(ivs, ",") != "1m,5m,15m,1h,4h,1d" {
		t.Fatalf("unexpected HL include1m intervals: %v", ivs)
	}
	if ivs := DefaultWatchlistIntervals(VenueSolana, false); strings.Join(ivs, ",") != "15m,1h,4h,1d" {
		t.Fatalf("unexpected Solana default intervals: %v", ivs)
	}
	if ivs := DefaultWatchlistIntervals(VenueYahoo, false); strings.Join(ivs, ",") != "1h,1d" {
		t.Fatalf("unexpected Yahoo default intervals: %v", ivs)
	}

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	_, queued, err := svc.TriggerSync(context.Background(), SyncTriggerRequest{
		Mode:      "manual",
		Venue:     VenueHyperliquid,
		Symbol:    "ETH",
		Intervals: []string{"15m", "1h"},
	})
	if err != nil || queued != 1 {
		t.Fatalf("TriggerSync: queued=%d err=%v", queued, err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := svc.GetSyncStatus()
		if st.CompletedJobs >= 1 && !st.Running {
			if st.BarsSynced < 200 {
				t.Fatalf("expected synced bars >= 200, got %+v", st)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("sync worker did not complete job in time: %+v", svc.GetSyncStatus())
}

func TestE2InterruptedFeedDelete(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true}
	open := func() *Service {
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	svc := open()
	req := IngestCandlesRequest{Symbol: "TEST", Interval: "1h", Format: "csv", CSV: "timestamp,open,high,low,close,volume\n1735689600,10,11,9,10,1\n1738368000,11,12,10,11,2\n"}
	if _, err := svc.IngestCustomCandles(ctx, req); err != nil {
		t.Fatal(err)
	}
	trigger := func(sql string) {
		h, err := svc.store.borrowPartitionDB("2025_01", false)
		if err != nil || h == nil {
			t.Fatal("partition", err)
		}
		defer svc.store.releasePartitionDB(h)
		if _, err = h.db.ExecContext(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	trigger("CREATE TRIGGER stop_delete BEFORE DELETE ON candles BEGIN SELECT RAISE(ABORT,'interrupted'); END")
	if err := svc.DeleteCustomFeed(ctx, VenueCustom, "TEST", "1h"); err == nil {
		t.Error("failure reported as success")
	}
	svc.Close()
	svc = open()
	if feeds, err := svc.ListCustomFeeds(ctx); err != nil || len(feeds) != 1 {
		t.Error("lost retry metadata", err)
	}
	trigger("DROP TRIGGER stop_delete")
	if _, err := svc.store.metaDB.ExecContext(ctx, "CREATE TRIGGER stop_meta BEFORE DELETE ON custom_feeds BEGIN SELECT RAISE(ABORT,'interrupted'); END"); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteCustomFeed(ctx, VenueCustom, "TEST", "1h"); err == nil {
		t.Error("lost metadata failure")
	}
	svc.Close()
	svc = open()
	if _, err := svc.store.metaDB.ExecContext(ctx, "DROP TRIGGER stop_meta"); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteCustomFeed(ctx, VenueCustom, "TEST", "1h"); err != nil {
		t.Fatal("restart retry", err)
	}
	if rows, err := svc.store.QueryCandles(ctx, VenueCustom, "TEST", "1h", 0, 0, 10); err != nil || len(rows) != 0 {
		t.Fatal("remaining bars", len(rows), err)
	}
	if feeds, err := svc.ListCustomFeeds(ctx); err != nil || len(feeds) != 0 {
		t.Fatal("remaining metadata", err)
	}
}

func TestE2CancelledEmptyHistory(t *testing.T) {
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = svc.ScanStorageGaps(ctx, GapScanRequest{}); err != context.Canceled {
		t.Error("cancelled scan", err)
	}
	if _, err = svc.RepairStorageGaps(ctx, GapRepairRequest{}); err != context.Canceled {
		t.Error("cancelled repair", err)
	}
	var b bytes.Buffer
	if _, err = svc.ExportCandlesJSON(ctx, &b, VenueCustom, "TEST", "1h", 0, 0); err != context.Canceled {
		t.Error("cancelled export", err)
	}
}

func TestE2GapQueryReadFailure(t *testing.T) {
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx := t.Context()
	h, err := svc.store.borrowPartitionDB("2025_01", true)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.store.releasePartitionDB(h)
	if _, err = h.db.ExecContext(ctx, "ALTER TABLE candles RENAME TO unavailable"); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.store.querySeriesTimestamps(ctx, VenueHyperliquid, "BTC", "1h"); err == nil {
		t.Error("failed gap read returned success")
	}
	if _, err = svc.StorageInventory(ctx, VenueHyperliquid); err == nil {
		t.Error("failed inventory returned success")
	}
}
