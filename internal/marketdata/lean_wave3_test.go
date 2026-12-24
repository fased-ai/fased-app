package marketdata

import (
	"net"
	"testing"
	"time"
)

func TestWave3RecorderConfigAndPartitionStoreRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fixedNow := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	// NormalizeRecorderConfig clamps bounds, deduplicates symbols, and rejects >32 symbols or bad venues.
	norm, err := NormalizeRecorderConfig(RecorderConfig{
		Enabled:             true,
		SnapshotIntervalSec: 9999,
		RetentionDays:       9999,
		MaxDiskMB:           1,
		Symbols: []RecorderTarget{
			{Venue: VenueHyperliquid, Symbol: "BTC"},
			{Venue: VenueHyperliquid, Symbol: "BTC"}, // duplicate
		},
	})
	if err != nil {
		t.Fatalf("NormalizeRecorderConfig: %v", err)
	}
	if norm.SnapshotIntervalSec != 300 || norm.RetentionDays != 365 || norm.MaxDiskMB != 16 || len(norm.Symbols) != 1 {
		t.Fatalf("unexpected clamped RecorderConfig: %+v", norm)
	}
	if _, err := NormalizeRecorderConfig(RecorderConfig{
		Symbols: []RecorderTarget{{Venue: "unknown-venue", Symbol: "BTC"}},
	}); err == nil {
		t.Fatal("expected unsupported venue rejection")
	}
	tooMany := make([]RecorderTarget, 33)
	for i := range tooMany {
		tooMany[i] = RecorderTarget{Venue: VenueHyperliquid, Symbol: "BTC"}
	}
	if _, err := NormalizeRecorderConfig(RecorderConfig{Symbols: tooMany}); err == nil {
		t.Fatal("expected >32 symbols rejection")
	}

	// Store recorder CRUD + daily partitions roundtrip (trades, derivatives, liquidations).
	store, err := NewStore(t.TempDir(), func() time.Time { return fixedNow })
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Close()

	savedCfg, err := store.SaveRecorderConfig(ctx, RecorderConfig{
		Enabled:             false, // keep zero-by-default safe
		SnapshotIntervalSec: 10,
		RetentionDays:       7,
		MaxDiskMB:           128,
		Symbols:             []RecorderTarget{{Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC"}},
	})
	if err != nil || savedCfg.SnapshotIntervalSec != 10 {
		t.Fatalf("SaveRecorderConfig failed: %+v err=%v", savedCfg, err)
	}
	loadedCfg, err := store.GetRecorderConfig(ctx)
	if err != nil || loadedCfg.RetentionDays != 7 || len(loadedCfg.Symbols) != 1 {
		t.Fatalf("GetRecorderConfig mismatch: %+v err=%v", loadedCfg, err)
	}

	tsMs := fixedNow.UnixMilli()
	if err := store.InsertRecordedTrades(ctx, []RecordedTrade{{
		Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC", TimeMs: tsMs, TradeID: "t1", Price: 95000, Size: 0.5, NotionalUSD: 47500, Side: "buy",
	}}); err != nil {
		t.Fatalf("InsertRecordedTrades: %v", err)
	}
	trades, err := store.QueryRecordedTrades(ctx, VenueHyperliquid, "BTC", "BTC", tsMs-1000, tsMs+1000, 10)
	if err != nil || len(trades) != 1 || trades[0].TradeID != "t1" {
		t.Fatalf("QueryRecordedTrades mismatch: %+v err=%v", trades, err)
	}

	tsSec := fixedNow.Unix()
	if err := store.InsertRecordedDerivatives(ctx, []DerivativeSnapshot{{
		Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC", Time: tsSec, MarkPrice: 95000, IndexPrice: 94990, FundingRate: 0.0001, OpenInterestUSD: 1_200_000_000, Volume24hUSD: 4_000_000_000, Status: "ok",
	}}); err != nil {
		t.Fatalf("InsertRecordedDerivatives: %v", err)
	}
	derivs, err := store.QueryRecordedDerivatives(ctx, VenueHyperliquid, "BTC", tsSec-60, tsSec+60, 10)
	if err != nil || len(derivs) != 1 || derivs[0].OpenInterestUSD != 1_200_000_000 {
		t.Fatalf("QueryRecordedDerivatives mismatch: %+v err=%v", derivs, err)
	}

	if err := store.InsertRecordedLiquidations(ctx, []LiquidationEvent{{
		ID: "liq-1", Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC", Time: tsMs, Side: "long", Price: 94500, Size: 2.0, NotionalUSD: 189000,
	}}); err != nil {
		t.Fatalf("InsertRecordedLiquidations: %v", err)
	}
	liqs, err := store.QueryRecordedLiquidations(ctx, VenueHyperliquid, "BTC", tsMs-1000, tsMs+1000, 10)
	if err != nil || len(liqs) != 1 || liqs[0].ID != "liq-1" {
		t.Fatalf("QueryRecordedLiquidations mismatch: %+v err=%v", liqs, err)
	}
}

func TestWave3WatchlistsDrawingsBusAndParamHelpers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fixedNow := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// SubscribeMulti + SubscriberCount tracking.
	subCh, cancel := svc.SubscribeMulti([]Filter{{Type: "watchlist"}, {Type: "drawing"}})
	if got := svc.bus.SubscriberCount(); got != 1 {
		t.Fatalf("SubscriberCount = %d, want 1", got)
	}

	// SeedDefaultWatchlists + CRUD.
	if err := svc.SeedDefaultWatchlists(ctx); err != nil {
		t.Fatalf("SeedDefaultWatchlists: %v", err)
	}
	wls, err := svc.ListWatchlists(ctx)
	if err != nil || len(wls) != 1 || wls[0].ID != "core-desk" {
		t.Fatalf("ListWatchlists after seed mismatch: %+v err=%v", wls, err)
	}
	savedWL, err := svc.SaveWatchlist(ctx, Watchlist{
		ID:       "swing",
		Name:     "Swing Desk",
		Sections: []string{"Crypto", "Stocks"},
		Items: []WatchlistItem{
			{Venue: VenueHyperliquid, Symbol: "SOL", Interval: "15m", Style: StyleStandard, Section: "Crypto"},
			{Venue: VenueHyperliquid, Symbol: "xyz:NVDA", Label: "NVDA", Interval: "1h", Style: StyleStandard, Section: "Stocks"},
		},
	})
	if err != nil || savedWL.ID != "swing" || len(savedWL.Sections) != 2 || savedWL.Items[1].Section != "Stocks" {
		t.Fatalf("SaveWatchlist failed: %+v err=%v", savedWL, err)
	}
	reloadedWLs, err := svc.ListWatchlists(ctx)
	if err != nil {
		t.Fatalf("ListWatchlists reload: %v", err)
	}
	var gotSwing Watchlist
	for _, wl := range reloadedWLs {
		if wl.ID == "swing" {
			gotSwing = wl
		}
	}
	if len(gotSwing.Sections) != 2 || gotSwing.Sections[1] != "Stocks" || len(gotSwing.Items) != 2 || gotSwing.Items[1].Section != "Stocks" {
		t.Fatalf("reloaded categorized watchlist mismatch: %+v", gotSwing)
	}
	if deleted, err := svc.DeleteWatchlist(ctx, "swing"); err != nil || !deleted {
		t.Fatalf("DeleteWatchlist = (%v, %v), want (true, nil)", deleted, err)
	}

	// ChartDrawing CRUD + filter validation.
	savedDraw, err := svc.SaveDrawing(ctx, ChartDrawing{
		ID:       "hline-1",
		Venue:    VenueHyperliquid,
		Symbol:   "BTC",
		Interval: "1h",
		Kind:     "hline",
		P1:       DrawingPoint{Time: fixedNow.Unix(), Price: 95000},
		Label:    "Key Support",
	})
	if err != nil || savedDraw.ID != "hline-1" {
		t.Fatalf("SaveDrawing failed: %+v err=%v", savedDraw, err)
	}
	gotDraw, found, err := svc.GetDrawing(ctx, "hline-1")
	if err != nil || !found || gotDraw.Label != "Key Support" {
		t.Fatalf("GetDrawing mismatch: %+v found=%v err=%v", gotDraw, found, err)
	}
	listDraw, err := svc.ListDrawings(ctx, VenueHyperliquid, "BTC", "1h")
	if err != nil || len(listDraw) != 1 {
		t.Fatalf("ListDrawings mismatch: %+v err=%v", listDraw, err)
	}
	if _, err := svc.ListDrawings(ctx, "bad-venue", "BTC", "1h"); err == nil {
		t.Fatal("expected invalid venue error in ListDrawings")
	}
	if deleted, err := svc.DeleteDrawing(ctx, "hline-1"); err != nil || !deleted {
		t.Fatalf("DeleteDrawing = (%v, %v), want (true, nil)", deleted, err)
	}
	cancel()
	if got := svc.bus.SubscriberCount(); got != 0 {
		t.Fatalf("SubscriberCount after cancel = %d, want 0", got)
	}
	// Drain published events cleanly.
	drained := 0
	for range subCh {
		drained++
	}
	if drained < 2 {
		t.Fatalf("expected >=2 watchlist/drawing events, got %d", drained)
	}

	// CachedCandles returns false on empty/invalid inputs cleanly.
	if _, ok := svc.CachedCandles("bad-venue", "BTC", "1h", 10); ok {
		t.Fatal("expected false CachedCandles for invalid venue")
	}
	if pruned, err := svc.store.PruneOldPartitions(t.Context(), 30); err != nil || pruned != 0 {
		t.Fatalf("PruneOldPartitions = (%d, %v), want (0, nil)", pruned, err)
	}

	// Connector interval mapping & strict parsing helpers.
	for _, iv := range []string{"1m", "5m", "15m", "1h", "4h", "1d"} {
		if bybitIntervalParam(iv) == "" || krakenIntervalParam(iv) <= 0 || okxBarParam(iv) == "" ||
			coinbaseGranularityParam(iv) <= 0 || deribitResolutionParam(iv) == "" ||
			alpacaTimeframeParam(iv) == "" || bitstampStepParam(iv) <= 0 {
			t.Fatalf("empty venue interval mapping for %q", iv)
		}
		tf, agg := geckoTimeframeParams(iv)
		if tf == "" || agg <= 0 {
			t.Fatalf("empty geckoTimeframeParams for %q", iv)
		}
	}
	if v, ok := parseSignedFloatStrict("-12.5"); !ok || v != -12.5 {
		t.Fatalf("parseSignedFloatStrict(-12.5) = (%v, %v)", v, ok)
	}
	if _, ok := parseSignedFloatStrict("NaN"); ok {
		t.Fatal("expected NaN rejection in parseSignedFloatStrict")
	}
	if _, ok := parseSignedFloatStrict("inf"); ok {
		t.Fatal("expected inf rejection in parseSignedFloatStrict")
	}

	// interleavePublicIPs interleaves IPv4 and IPv6 addresses deterministically.
	ips := interleavePublicIPs([]net.IPAddr{
		{IP: net.ParseIP("1.1.1.1")},
		{IP: net.ParseIP("8.8.8.8")},
		{IP: net.ParseIP("2606:4700:4700::1111")},
	})
	if len(ips) != 3 || ips[0].IP.To4() == nil || ips[1].IP.To4() != nil || ips[2].IP.To4() == nil {
		t.Fatalf("unexpected interleaved IP order: %v", ips)
	}

	// mergeHourlyWithMinutes rolls minute tail candles into their matching hourly bucket cleanly.
	merged := mergeHourlyWithMinutes(
		map[int64]Candle{
			3600: {Time: 3600, Open: 90000, High: 90500, Low: 89900, Close: 90200, Volume: 10},
			7200: {Time: 7200, Open: 90200, High: 91000, Low: 90100, Close: 90800, Volume: 12},
		},
		map[int64]Candle{
			7200: {Time: 7200, Open: 90200, High: 91200, Low: 90100, Close: 91100, Volume: 15},
			7260: {Time: 7260, Open: 91100, High: 91300, Low: 91000, Close: 91250, Volume: 3},
		},
	)
	if len(merged) != 2 || merged[1].Time != 7200 || merged[1].High != 91300 || merged[1].Close != 91250 || merged[1].Volume != 18 {
		t.Fatalf("unexpected mergeHourlyWithMinutes result: %+v", merged)
	}
}
