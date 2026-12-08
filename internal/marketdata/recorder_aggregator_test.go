package marketdata

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRecorderStoreDailyPartitionsPackedL2AndPruning(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	ctx := context.Background()
	st, err := svc.RecorderStatus(ctx)
	if err != nil {
		t.Fatalf("RecorderStatus: %v", err)
	}
	if st.Enabled || st.Running {
		t.Fatalf("expected recorder zero-by-default disabled, got enabled=%v running=%v", st.Enabled, st.Running)
	}

	// Write packed L2 snapshot, trade, derivative, and liquidation across two days.
	oldDay := now.AddDate(0, 0, -20).Unix()
	today := now.Unix()
	if err := svc.store.InsertRecordedBookSnapshot(ctx, OrderBookSnapshot{
		Venue: VenueHyperliquid, Symbol: "BTC", Time: oldDay * 1000, MidPrice: 91000, Spread: 2,
		Bids: []OrderBookLevel{{Price: 90999, Size: 2.5}, {Price: 90990, Size: 5.0}},
		Asks: []OrderBookLevel{{Price: 91001, Size: 1.5}, {Price: 91010, Size: 4.0}},
	}); err != nil {
		t.Fatalf("InsertRecordedBookSnapshot old: %v", err)
	}
	if err := svc.store.InsertRecordedBookSnapshot(ctx, OrderBookSnapshot{
		Venue: VenueHyperliquid, Symbol: "BTC", Time: today * 1000, MidPrice: 95000, Spread: 1.5,
		Bids: []OrderBookLevel{{Price: 94999, Size: 3.0}, {Price: 94990, Size: 6.2}},
		Asks: []OrderBookLevel{{Price: 95001, Size: 2.0}, {Price: 95010, Size: 4.5}},
	}); err != nil {
		t.Fatalf("InsertRecordedBookSnapshot today: %v", err)
	}
	if err := svc.store.InsertRecordedTrades(ctx, []RecordedTrade{{
		Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC", TimeMs: today * 1000, TradeID: "tr1",
		Price: 95000, Size: 1.2, NotionalUSD: 114000, Side: "buy",
	}}); err != nil {
		t.Fatalf("InsertRecordedTrades: %v", err)
	}
	if err := svc.store.InsertRecordedLiquidations(ctx, []LiquidationEvent{{
		ID: "liq-1", Venue: VenueBybit, Symbol: "BTCUSDT", Base: "BTC", Time: today * 1000,
		Side: "short", Price: 95250, Size: 2.0, NotionalUSD: 190500,
	}}); err != nil {
		t.Fatalf("InsertRecordedLiquidations: %v", err)
	}

	snaps, err := svc.store.QueryRecordedBookSnapshots(ctx, VenueHyperliquid, "BTC", 0, 0, 10)
	if err != nil || len(snaps) != 2 || len(snaps[1].Bids) != 2 || snaps[1].Bids[0].Price != 94999 {
		t.Fatalf("packed L2 roundtrip mismatch: len=%d err=%v", len(snaps), err)
	}

	// Prune partitions older than 14 days -> should remove oldDay and preserve today.
	pruned, stAfter, err := svc.PruneRecorder(ctx)
	if err != nil || pruned != 1 || stAfter.PartitionsCount != 1 {
		t.Fatalf("PruneRecorder expected 1 pruned and 1 remaining, got pruned=%d parts=%d err=%v", pruned, stAfter.PartitionsCount, err)
	}
}

func TestCrossExchangeAggregatorGeoBlockAndOverlays(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)

	// Simulate Binance Futures HTTP 451 US geo-block while Bybit/OKX/Hyperliquid/Deribit succeed.
	mockRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mk := func(code int, body string) *http.Response {
			return &http.Response{
				StatusCode: code,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewBufferString(body)),
			}
		}
		switch r.URL.Host {
		case "fapi.binance.com":
			return mk(http.StatusUnavailableForLegalReasons, `{"code":0,"msg":"restricted location"}`), nil
		case "api.bybit.com":
			return mk(200, `{"result":{"list":[{"markPrice":"95000","fundingRate":"0.0001","openInterestValue":"4000000000","turnover24h":"9000000000"}]}}`), nil
		case "www.okx.com":
			if strings.Contains(r.URL.Path, "funding-rate") {
				return mk(200, `{"data":[{"fundingRate":"0.0002"}]}`), nil
			}
			if strings.Contains(r.URL.Path, "open-interest") {
				return mk(200, `{"data":[{"oiUsd":"2000000000"}]}`), nil
			}
			return mk(200, `{"data":[{"last":"95010","volCcy24h":"50000"}]}`), nil
		case "api.hyperliquid.xyz":
			return mk(200, `[{"universe":[{"name":"BTC"}]},[{"markPx":"95020","funding":"0.000025","openInterest":"20000","dayNtlVlm":"5000000000"}]]`), nil
		case "www.deribit.com":
			return mk(200, `{"result":{"mark_price":95005,"funding_8h":0.0001,"open_interest":1000000000,"stats":{"volume_usd":1500000000}}}`), nil
		default:
			return mk(404, `{}`), nil
		}
	})

	svc, err := NewService(Config{
		DataDir:       t.TempDir(),
		FixtureMode:   false,
		HTTPTransport: mockRT,
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	ctx := context.Background()
	comp, err := svc.GetCrossExchangeComposite(ctx, "BTC", 3600)
	if err != nil {
		t.Fatalf("GetCrossExchangeComposite: %v", err)
	}
	if comp.ActiveVenues != 4 {
		t.Fatalf("expected 4 active venues (Binance geo-blocked), got %d", comp.ActiveVenues)
	}
	var binanceStatus string
	for _, v := range comp.Venues {
		if v.Venue == VenueBinance && v.MarketType != "spot" {
			binanceStatus = v.Status
		}
	}
	if binanceStatus != "geoblocked" {
		t.Fatalf("expected Binance status=geoblocked on HTTP 451, got %q", binanceStatus)
	}
	if comp.TotalOIUSD <= 7_000_000_000 {
		t.Fatalf("expected combined OI > $7B, got %f", comp.TotalOIUSD)
	}
	if comp.FundingWeighted <= 0.0001 || comp.FundingWeighted >= 0.0002 {
		t.Fatalf("unexpected OI-weighted funding: %f", comp.FundingWeighted)
	}

	// Verify fixture Heatmap, TPO Market Profile (POC/VAH/VAL/IB), Liquidations, and Unified Points.
	fixSvc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("fixture NewService: %v", err)
	}
	defer fixSvc.Close()

	hm, err := fixSvc.GetOrderbookHeatmap(ctx, VenueHyperliquid, "BTC", 0, 0, 40)
	if err != nil || len(hm.Slices) == 0 || hm.MaxNotionalUSD <= 0 {
		t.Fatalf("GetOrderbookHeatmap failed: slices=%d max=%f err=%v", len(hm.Slices), hm.MaxNotionalUSD, err)
	}
	tpo, err := fixSvc.ComputeTPOProfile(ctx, VenueHyperliquid, "BTC", "15m", 64)
	if err != nil || len(tpo.Rows) == 0 || tpo.POC <= 0 || tpo.VAH < tpo.POC || tpo.VAL > tpo.POC || tpo.IBH < tpo.IBL {
		t.Fatalf("ComputeTPOProfile invalid: poc=%f vah=%f val=%f ibh=%f ibl=%f rows=%d err=%v", tpo.POC, tpo.VAH, tpo.VAL, tpo.IBH, tpo.IBL, len(tpo.Rows), err)
	}
	for _, ds := range []string{"candles", "trades", "orderbook", "funding", "oi", "liquidations", "composite"} {
		pts, pErr := fixSvc.QueryMarketPoints(ctx, MarketPointsQuery{Dataset: ds, Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC", Limit: 25})
		if pErr != nil || pts.Count == 0 {
			t.Fatalf("QueryMarketPoints(%s) failed: count=%d err=%v", ds, pts.Count, pErr)
		}
	}

	// Verify Spot vs Perp CVD fields on fixture composite and recorded trade merge inside GetFootprintWithTickMult.
	fixComp, err := fixSvc.GetCrossExchangeComposite(ctx, "BTC", 3600)
	if err != nil || fixComp.SpotCVDUSD == 0 || fixComp.PerpCVDUSD == 0 || len(fixComp.History) == 0 || fixComp.History[0].SpotCVDUSD == 0 {
		t.Fatalf("expected populated Spot/Perp CVD in fixture composite: %+v err=%v", fixComp, err)
	}
	fpSeries, err := fixSvc.GetFootprintWithTickMult(ctx, VenueHyperliquid, "BTC", "15m", 0, 2, 12)
	if err != nil || len(fpSeries.Bars) == 0 || fpSeries.StepSize <= 0 {
		t.Fatalf("GetFootprintWithTickMult failed: %v", err)
	}
}
