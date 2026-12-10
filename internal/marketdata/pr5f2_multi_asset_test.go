package marketdata

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type stubRoundTripper func(req *http.Request) (*http.Response, error)

func (f stubRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func pr5f2JSONResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestPR5F2HyperliquidAllMidsIncludesHip3XyzWSAndREST(t *testing.T) {
	mainAdapter := &hyperliquidWSAdapter{venue: VenueHyperliquid}
	payloads := mainAdapter.allMidsPayloads("subscribe")
	if len(payloads) != 2 {
		t.Fatalf("expected 2 allMids subscribe payloads (main + xyz), got %d", len(payloads))
	}
	if !bytes.Contains(payloads[1], []byte(`"dex":"xyz"`)) {
		t.Fatalf("second allMids payload missing dex=xyz: %s", string(payloads[1]))
	}

	testnetAdapter := &hyperliquidWSAdapter{venue: VenueHyperliquidTestnet}
	if got := len(testnetAdapter.allMidsPayloads("subscribe")); got != 1 {
		t.Fatalf("expected 1 allMids payload on testnet, got %d", got)
	}

	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return time.Unix(1770000000, 0).UTC() },
		HTTPTransport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(req.Body)
			if bytes.Contains(raw, []byte(`"dex":"xyz"`)) {
				return pr5f2JSONResp(200, `{"xyz:SP500":"7258.07","xyz:AAPL":"352.27","xyz:GOLD":"3782.62"}`), nil
			}
			return pr5f2JSONResp(200, `{"BTC":"94500.5","ETH":"3350.25"}`), nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	snap, err := svc.GetAllMids(context.Background(), VenueHyperliquid)
	if err != nil {
		t.Fatalf("GetAllMids: %v", err)
	}
	if snap.Mids["BTC"] != 94500.5 {
		t.Fatalf("expected BTC mid 94500.5, got %v", snap.Mids["BTC"])
	}
	if snap.Mids["xyz:SP500"] != 7258.07 || snap.Mids["xyz:AAPL"] != 352.27 || snap.Mids["xyz:GOLD"] != 3782.62 {
		t.Fatalf("expected merged xyz HIP-3 mids, got %+v", snap.Mids)
	}
}

func TestPR5F2LighterAndYahooMultiAssetFeeds(t *testing.T) {
	if v, err := NormalizeVenue("lighter"); err != nil || v != VenueLighter {
		t.Fatalf("NormalizeVenue(lighter) = %q, %v", v, err)
	}
	if v, err := NormalizeVenue("yahoo"); err != nil || v != VenueYahoo {
		t.Fatalf("NormalizeVenue(yahoo) = %q, %v", v, err)
	}

	lighterDetailsJSON := `{
		"code": 200,
		"order_book_details": [
			{"symbol":"GBPUSD","market_id":96,"status":"active","last_trade_price":1.3013,"daily_price_change":-0.29,"daily_quote_token_volume":14200000,"open_interest":3500000,"size_decimals":1,"price_decimals":4,"default_initial_margin_fraction":400},
			{"symbol":"XAU","market_id":92,"status":"active","last_trade_price":3782.62,"daily_price_change":-1.31,"daily_quote_token_volume":64100000,"open_interest":5000,"size_decimals":2,"price_decimals":2,"default_initial_margin_fraction":500},
			{"symbol":"MICROCAPXYZ","market_id":999,"status":"active","last_trade_price":0.001,"daily_price_change":10.0,"daily_quote_token_volume":100,"open_interest":10,"size_decimals":0,"price_decimals":5,"default_initial_margin_fraction":2000}
		]
	}`
	lighterCandlesJSON := `{
		"code": 200,
		"r": "1h",
		"c": [
			{"t": 1770000000000, "o": 1.3010, "h": 1.3025, "l": 1.3005, "c": 1.3020, "v": 150.5, "V": 195.8},
			{"t": 1770003600000, "o": 1.3020, "h": 1.3030, "l": 1.3010, "c": 1.3013, "v": 210.0, "V": 273.3}
		]
	}`
	yahooChartJSON := `{
		"chart": {
			"result": [{
				"meta": {"regularMarketPrice": 50740.08, "chartPreviousClose": 50744.08},
				"timestamp": [1770000000, 1770003600],
				"indicators": {
					"quote": [{
						"open": [50720.0, 50735.0],
						"high": [50760.0, 50755.0],
						"low": [50710.0, 50725.0],
						"close": [50735.0, 50740.08],
						"volume": [1200000, 1350000]
					}]
				}
			}],
			"error": null
		}
	}`

	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return time.Unix(1770007200, 0).UTC() },
		HTTPTransport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(req.URL.Path, "orderBookDetails"):
				return pr5f2JSONResp(200, lighterDetailsJSON), nil
			case strings.Contains(req.URL.Path, "/api/v1/candles"):
				if !strings.Contains(req.URL.RawQuery, "market_id=96") {
					t.Errorf("expected market_id=96 for GBPUSD, got %s", req.URL.RawQuery)
				}
				return pr5f2JSONResp(200, lighterCandlesJSON), nil
			case req.URL.Host == "query1.finance.yahoo.com":
				return pr5f2JSONResp(200, yahooChartJSON), nil
			default:
				return pr5f2JSONResp(404, `{"error":"not found"}`), nil
			}
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	lighterItems, err := svc.ListInstruments(context.Background(), VenueLighter)
	if err != nil {
		t.Fatalf("ListInstruments(lighter): %v", err)
	}
	if len(lighterItems) != 2 {
		t.Fatalf("expected 2 curated Lighter majors (micro-cap filtered out), got %d: %+v", len(lighterItems), lighterItems)
	}
	if lighterItems[0].Symbol != "XAU" || lighterItems[1].Symbol != "GBPUSD" {
		t.Fatalf("expected XAU then GBPUSD sorted by 24h volume, got %s, %s", lighterItems[0].Symbol, lighterItems[1].Symbol)
	}

	gbpSeries, err := svc.GetCandles(context.Background(), VenueLighter, "GBPUSD", "1h", TransformOptions{Style: StyleStandard}, 50)
	if err != nil {
		t.Fatalf("GetCandles(lighter, GBPUSD): %v", err)
	}
	if len(gbpSeries.Candles) != 2 || gbpSeries.Candles[1].Close != 1.3013 {
		t.Fatalf("unexpected GBPUSD candles: %+v", gbpSeries.Candles)
	}

	yahooItems, err := svc.ListInstruments(context.Background(), VenueYahoo)
	if err != nil {
		t.Fatalf("ListInstruments(yahoo): %v", err)
	}
	if len(yahooItems) != len(curatedYahooBenchmarks) {
		t.Fatalf("expected %d yahoo benchmarks, got %d", len(curatedYahooBenchmarks), len(yahooItems))
	}
	if yahooItems[0].MarkPrice != 50740.08 {
		t.Fatalf("expected parsed Yahoo regularMarketPrice, got %+v", yahooItems[0])
	}

	djiSeries, err := svc.GetCandles(context.Background(), VenueYahoo, "DJI", "1h", TransformOptions{Style: StyleStandard}, 50)
	if err != nil {
		t.Fatalf("GetCandles(yahoo, DJI): %v", err)
	}
	if len(djiSeries.Candles) != 2 || djiSeries.Candles[1].Close != 50740.08 {
		t.Fatalf("unexpected DJI candles: %+v", djiSeries.Candles)
	}

	// Verify fixture mode returns deterministic catalogs and candles offline.
	fixSvc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return time.Unix(1770007200, 0).UTC() },
	})
	if err != nil {
		t.Fatalf("NewService(fixture): %v", err)
	}
	defer fixSvc.Close()

	if items, fErr := fixSvc.ListInstruments(context.Background(), VenueLighter); fErr != nil || len(items) < 10 {
		t.Fatalf("fixture lighter catalog invalid: len=%d err=%v", len(items), fErr)
	}
	if items, fErr := fixSvc.ListInstruments(context.Background(), VenueYahoo); fErr != nil || len(items) != len(curatedYahooBenchmarks) {
		t.Fatalf("fixture yahoo catalog invalid: len=%d err=%v", len(items), fErr)
	}
	if _, err := json.Marshal(gbpSeries); err != nil {
		t.Fatalf("marshal candles: %v", err)
	}
}
