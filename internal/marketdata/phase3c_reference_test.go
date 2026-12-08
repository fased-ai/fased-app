package marketdata

import (
	"testing"
	"time"
)

func TestPhase3CFREDCandleBridgeAndReferenceVenues(t *testing.T) {
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return time.Unix(1760003600, 0).UTC() },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	fredSeries, err := svc.GetCandlesWithOptions(t.Context(), CandleQuery{
		Venue:    VenueFRED,
		Symbol:   "DGS10",
		Interval: "1d",
		Limit:    30,
	})
	if err != nil {
		t.Fatalf("FRED GetCandlesWithOptions failed: %v", err)
	}
	if fredSeries.Venue != VenueFRED || fredSeries.Interval != "1d" {
		t.Fatalf("unexpected FRED series metadata: %+v", fredSeries)
	}
	if len(fredSeries.Candles) == 0 {
		t.Fatalf("expected non-empty FRED candles")
	}
	for i, c := range fredSeries.Candles {
		if c.High < c.Low || c.High < c.Open || c.High < c.Close || c.Low > c.Open || c.Low > c.Close {
			t.Fatalf("invalid OHLC bounds at %d: %+v", i, c)
		}
		if i > 0 && c.Time <= fredSeries.Candles[i-1].Time {
			t.Fatalf("expected strictly ascending timestamps at %d: %d <= %d", i, c.Time, fredSeries.Candles[i-1].Time)
		}
	}

	for _, tc := range []struct {
		venue  string
		symbol string
	}{
		{VenueBinance, "BTCUSDT"},
		{VenueCoinbase, "BTC-USD"},
		{VenueDeribit, "BTC-PERPETUAL"},
	} {
		series, err := svc.GetCandlesWithOptions(t.Context(), CandleQuery{
			Venue:    tc.venue,
			Symbol:   tc.symbol,
			Interval: "1h",
			Limit:    24,
		})
		if err != nil {
			t.Fatalf("%s %s GetCandlesWithOptions failed: %v", tc.venue, tc.symbol, err)
		}
		if len(series.Candles) == 0 {
			t.Fatalf("%s %s returned zero candles", tc.venue, tc.symbol)
		}
	}
}
