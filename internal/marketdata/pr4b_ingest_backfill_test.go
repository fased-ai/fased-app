package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestMultiProviderUploadFormatsAndSQLiteBackfill(t *testing.T) {
	t.Parallel()
	now := time.Unix(1796800000, 0).UTC()
	var upstreamHits atomic.Int32
	mockRT := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		upstreamHits.Add(1)
		if req.URL.Host == "api.hyperliquid.xyz" {
			rows := make([]map[string]any, 0, 5)
			for i := 5; i >= 1; i-- {
				ts := (now.Unix() - int64(i)*3600) * 1000
				rows = append(rows, map[string]any{"t": ts, "T": ts + 3599000, "o": "96000", "h": "96100", "l": "95900", "c": "96050", "v": "10"})
			}
			b, _ := json.Marshal(rows)
			return jsonResponse(200, string(b)), nil
		}
		return jsonResponse(404, `{"error":"not found"}`), nil
	})
	svc, err := NewService(Config{
		DataDir:       t.TempDir(),
		FixtureMode:   false,
		Now:           func() time.Time { return now },
		HTTPTransport: mockRT,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// 1. Upload historical CSV with Binance 12-col kline headers into hyperliquid (older than 5h upstream).
	t0 := now.Unix() - 20*3600
	csvData := fmt.Sprintf(
		"open_time,open,high,low,close,volume,close_time,quote_volume\n%d,94000,94200,93800,94100,12,%d,100\n%d,94100,94500,94000,94400,15,%d,120\n",
		t0*1000, (t0+3599)*1000, (t0+3600)*1000, (t0+7199)*1000,
	)
	sumHL, err := svc.IngestCustomCandles(context.Background(), IngestCandlesRequest{
		Venue:    "hyperliquid",
		Symbol:   "BTC-USDC",
		Interval: "1h",
		Format:   "csv",
		CSV:      csvData,
	})
	if err != nil {
		t.Fatalf("IngestCustomCandles(hyperliquid CSV): %v", err)
	}
	if sumHL.Venue != VenueHyperliquid || sumHL.Symbol != "BTC" || sumHL.BarCount != 2 {
		t.Fatalf("unexpected HL summary: %+v", sumHL)
	}

	// 2. Upload NDJSON tuple/object data into binance BTCUSDT (same symbol test across venues).
	ndjson := fmt.Sprintf(
		"{\"t\":%d,\"o\":93000,\"h\":93200,\"l\":92900,\"c\":93100,\"v\":8,\"buy_volume\":5,\"sell_volume\":3,\"trades\":42}\n{\"t\":%d,\"o\":93100,\"h\":93300,\"l\":93050,\"c\":93250,\"v\":9}\n",
		t0, t0+3600,
	)
	sumBin, err := svc.IngestCustomCandles(context.Background(), IngestCandlesRequest{
		Venue:    "binance",
		Symbol:   "BTCUSDT",
		Interval: "1h",
		Format:   "ndjson",
		NDJSON:   ndjson,
	})
	if err != nil {
		t.Fatalf("IngestCustomCandles(binance NDJSON): %v", err)
	}
	if sumBin.Venue != VenueBinance || sumBin.Symbol != "BTCUSDT" || sumBin.BarCount != 2 {
		t.Fatalf("unexpected binance summary: %+v", sumBin)
	}

	// 3. Query historical window via GetCandlesWithOptions(to=t0+7200) -> served directly from SQLite with 0 upstream calls!
	beforeHits := upstreamHits.Load()
	series, err := svc.GetCandlesWithOptions(context.Background(), CandleQuery{
		Venue:    VenueHyperliquid,
		Symbol:   "BTC",
		Interval: "1h",
		Options:  TransformOptions{Style: StyleStandard},
		FromSec:  t0 - 3600,
		ToSec:    t0 + 7200,
		Limit:    2,
	})
	if err != nil {
		t.Fatalf("GetCandles(SQLite historical): %v", err)
	}
	if len(series.Candles) != 2 || series.Candles[0].Close != 94100 || upstreamHits.Load() != beforeHits {
		t.Fatalf("expected 2 SQLite candles with 0 upstream hits, got len=%d hitsDelta=%d", len(series.Candles), upstreamHits.Load()-beforeHits)
	}

	// 4. Test BackfillCandles warms HL BTC cleanly in fixture mode too.
	svc.fixtureMode = true
	bfRes, err := svc.BackfillCandles(context.Background(), BackfillRequest{
		Targets:         []BackfillTarget{{Venue: "hyperliquid", Symbol: "BTC"}},
		Intervals:       []string{"15m", "1d"},
		BarsPerInterval: 100,
	})
	if err != nil {
		t.Fatalf("BackfillCandles: %v", err)
	}
	if bfRes.Warmed == 0 {
		t.Fatalf("expected Warmed > 0, got %+v", bfRes)
	}
}
