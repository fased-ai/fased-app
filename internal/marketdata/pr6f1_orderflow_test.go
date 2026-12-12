package marketdata

import (
	"context"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"
)

func pr6f1JSONResp(req *http.Request, body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func TestPR6F1_OKXWSLiquidationCtValScaling(t *testing.T) {
	now := time.Unix(1760000000, 0).UTC()
	ad := newVenueAdapter(VenueOKX, func() time.Time { return now })
	var liqs []LiquidationEvent
	// 100 contracts of BTC-USDT-SWAP with ctVal=0.01 => 1.0 BTC => $90,000 (not $9,000,000)
	ad.handleFrame(
		[]byte(`{"arg":{"channel":"liquidation-orders","instType":"SWAP"},"data":[{"instId":"BTC-USDT-SWAP","details":[{"side":"buy","posSide":"short","bkPx":"90000","sz":"100","ts":"1760000000300"}]}]}`),
		func(string, TradeTick) {},
		func(string, OrderBookSnapshot) {},
		func(ev LiquidationEvent) { liqs = append(liqs, ev) },
	)
	if len(liqs) != 1 {
		t.Fatalf("expected 1 liquidation, got %d", len(liqs))
	}
	if math.Abs(liqs[0].Size-1.0) > 1e-6 {
		t.Fatalf("expected ctVal-scaled BTC size 1.0, got %v", liqs[0].Size)
	}
	if math.Abs(liqs[0].NotionalUSD-90000.0) > 1.0 {
		t.Fatalf("expected ctVal-scaled notional $90,000, got %v", liqs[0].NotionalUSD)
	}
}

func TestPR6F1_FixedRangeVPDrawingValidationAndEval(t *testing.T) {
	// Missing P2 must fail validation.
	_, err := ValidateChartDrawing(ChartDrawing{
		Venue:  VenueHyperliquid,
		Symbol: "BTC",
		Kind:   DrawingKindFixedRangeVP,
		P1:     DrawingPoint{Time: 1760000000, Price: 89000},
	})
	if err == nil {
		t.Fatalf("expected frvp without p2 to fail validation")
	}

	d, err := ValidateChartDrawing(ChartDrawing{
		ID:     "draw-frvp-btc",
		Venue:  VenueHyperliquid,
		Symbol: "BTC",
		Kind:   DrawingKindFixedRangeVP,
		P1:     DrawingPoint{Time: 1760000000, Price: 88000},
		P2:     &DrawingPoint{Time: 1760014400, Price: 92000},
		Label:  "FRVP",
	})
	if err != nil {
		t.Fatalf("expected valid frvp drawing, got error: %v", err)
	}
	mid, ok := EvaluateDrawingPrice(d, 1760007200)
	if !ok || math.Abs(mid-90000.0) > 1e-6 {
		t.Fatalf("expected midpoint 90000, got %v (ok=%v)", mid, ok)
	}
}

func TestPR6F1_CompositeBasisOIDeltaAndBybitScaling(t *testing.T) {
	now := time.Unix(1760003600, 0).UTC()
	ts1 := (now.Unix() - 900) * 1000
	ts2 := (now.Unix() - 600) * 1000
	ts3 := (now.Unix() - 300) * 1000

	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		u := req.URL.String()
		switch {
		case strings.Contains(u, "api.hyperliquid.xyz/info"):
			body, _ := io.ReadAll(req.Body)
			if strings.Contains(string(body), "metaAndAssetCtxs") {
				return pr6f1JSONResp(req, `[{"universe":[{"name":"BTC","szDecimals":4}]},[{"markPx":"100100","oraclePx":"100000","funding":"0.00002","openInterest":"20000","dayNtlVlm":"5000000000"}]]`), nil
			}
			return pr6f1JSONResp(req, `[]`), nil
		case strings.Contains(u, "api.bybit.com/v5/market/tickers"):
			return pr6f1JSONResp(req, `{"result":{"list":[{"markPrice":"100080","indexPrice":"100000","fundingRate":"0.0001","openInterestValue":"1000800000","turnover24h":"2000000000"}]}}`), nil
		case strings.Contains(u, "api.bybit.com/v5/market/open-interest"):
			// Returns base-asset BTC coins (9900, 10000, 10050 BTC -> ~$0.99B, ~$1.00B, ~$1.005B USD)
			return pr6f1JSONResp(req, `{"result":{"list":[{"openInterest":"9900","timestamp":"`+int64Str(ts1)+`"},{"openInterest":"10000","timestamp":"`+int64Str(ts2)+`"},{"openInterest":"10050","timestamp":"`+int64Str(ts3)+`"}]}}`), nil
		case strings.Contains(u, "api.exchange.coinbase.com"):
			return pr6f1JSONResp(req, `[{"trade_id":1,"price":"100000","size":"2.5","side":"sell","time":"2025-10-09T09:55:00Z"}]`), nil
		default:
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{},
				Body:       io.NopCloser(strings.NewReader(`{}`)),
				Request:    req,
			}, nil
		}
	})

	svc, err := NewService(Config{
		DataDir:       t.TempDir(),
		FixtureMode:   false,
		HTTPTransport: rt,
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Close()

	snap, err := svc.GetCrossExchangeComposite(context.Background(), "BTC", 3600)
	if err != nil {
		t.Fatalf("GetCrossExchangeComposite failed: %v", err)
	}
	if snap.BasisBps <= 0 || snap.BasisBps > 25 {
		t.Fatalf("expected realistic positive basis bps (~8-10 bps), got %v", snap.BasisBps)
	}
	if snap.SpotReferencePrice <= 0 || snap.PerpReferencePrice <= 0 {
		t.Fatalf("expected spot/perp reference prices populated, got spot=%v perp=%v", snap.SpotReferencePrice, snap.PerpReferencePrice)
	}
	if len(snap.History) < 3 {
		t.Fatalf("expected >= 3 composite history buckets, got %d", len(snap.History))
	}
	// Verify Bybit base-coin OI was scaled by refPrice (~$1B, not 10,000 USD) AND anchored cleanly
	// with Hyperliquid's ~$2B live OI so there is NO artificial $2B vertical cliff on the final bar!
	for i := 1; i < len(snap.History); i++ {
		if math.Abs(snap.History[i].OIDeltaUSD) > 500_000_000 {
			t.Fatalf("unexpected OI cliff at idx %d: prev=%v cur=%v delta=%v",
				i, snap.History[i-1].OpenInterestUSD, snap.History[i].OpenInterestUSD, snap.History[i].OIDeltaUSD)
		}
	}
}

func TestPR6F1_EstimatedLiqMapAggregatedSweepDecayAndRealizedFusion(t *testing.T) {
	now := time.Unix(1760003600, 0).UTC()
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Close()

	snap, err := svc.GetEstimatedLiqMap(context.Background(), VenueHyperliquid, "BTC")
	if err != nil {
		t.Fatalf("GetEstimatedLiqMap failed: %v", err)
	}
	if len(snap.Buckets) != 40 {
		t.Fatalf("expected 40 higher-resolution liqmap buckets, got %d", len(snap.Buckets))
	}
	if snap.ActiveVenues < 2 {
		t.Fatalf("expected cross-venue activeVenues >= 2 in fixture composite, got %d", snap.ActiveVenues)
	}
	if snap.LongBiasPct < 38 || snap.LongBiasPct > 62 {
		t.Fatalf("expected funding-skewed longBiasPct in [38,62], got %v", snap.LongBiasPct)
	}
	if snap.BucketStep <= 0 || snap.MaxBucketUSD <= 0 {
		t.Fatalf("expected positive bucketStep and maxBucketUsd, got step=%v max=%v", snap.BucketStep, snap.MaxBucketUSD)
	}
	if snap.RealizedCount <= 0 || snap.RealizedLiqUSD <= 0 {
		t.Fatalf("expected realized multi-venue force orders fused into liqmap, got count=%d usd=%v", snap.RealizedCount, snap.RealizedLiqUSD)
	}
}

func TestPR6F1b_GlobalOKXHistoricalOIAndMultiVenueLiqs(t *testing.T) {
	now := time.Unix(1760003600, 0).UTC()
	nowSec := now.Unix()
	nowMs := now.UnixMilli()

	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		u := req.URL.String()
		switch {
		case strings.Contains(u, "fapi.binance.com"), strings.Contains(u, "api.bybit.com"):
			return jsonResponse(http.StatusUnavailableForLegalReasons, `{"msg":"geoblocked"}`), nil
		case strings.Contains(u, "www.okx.com/api/v5/market/ticker"):
			return pr6f1JSONResp(req, `{"code":"0","data":[{"last":"50000","volCcy24h":"12000"}]}`), nil
		case strings.Contains(u, "www.okx.com/api/v5/public/open-interest"):
			return pr6f1JSONResp(req, `{"code":"0","data":[{"oiUsd":"2100000000"}]}`), nil
		case strings.Contains(u, "www.okx.com/api/v5/public/funding-rate?"):
			return pr6f1JSONResp(req, `{"code":"0","data":[{"fundingRate":"0.00005"}]}`), nil
		case strings.Contains(u, "www.okx.com/api/v5/rubik/stat/contracts/open-interest-volume"):
			return pr6f1JSONResp(req, `{"code":"0","data":[["`+int64Str((nowSec-7200)*1000)+`","2000000000","100000000"],["`+int64Str((nowSec-3600)*1000)+`","2050000000","120000000"],["`+int64Str((nowSec-600)*1000)+`","2090000000","110000000"]]}`), nil
		case strings.Contains(u, "www.okx.com/api/v5/public/instruments"):
			return pr6f1JSONResp(req, `{"code":"0","data":[{"instId":"BTC-USDT-SWAP","ctVal":"0.01"}]}`), nil
		case strings.Contains(u, "www.okx.com/api/v5/public/liquidation-orders"):
			return pr6f1JSONResp(req, `{"code":"0","data":[{"instId":"BTC-USDT-SWAP","details":[{"side":"sell","posSide":"long","bkPx":"50000","sz":"10","ts":"`+int64Str(nowMs-5000)+`"}]}]}`), nil
		case strings.Contains(u, "api.gateio.ws/api/v4/futures/usdt/contracts/BTC_USDT"):
			return pr6f1JSONResp(req, `{"name":"BTC_USDT","quanto_multiplier":"0.0001"}`), nil
		case strings.Contains(u, "api.gateio.ws/api/v4/futures/usdt/liq_orders"):
			return pr6f1JSONResp(req, `[{"contract":"BTC_USDT","size":"2000","order_size":"-2000","fill_price":"50000","time":`+int64Str(nowSec-4)+`}]`), nil
		case strings.Contains(u, "www.deribit.com/api/v2/public/get_last_trades_by_currency"):
			return pr6f1JSONResp(req, `{"jsonrpc":"2.0","result":{"trades":[{"trade_id":"db-liq-1","instrument_name":"BTC-PERPETUAL","price":50000,"amount":25000,"direction":"buy","liquidation":"T","timestamp":`+int64Str(nowMs-3000)+`}]}}`), nil
		default:
			return jsonResponse(http.StatusNotFound, `{}`), nil
		}
	})

	svc, err := NewService(Config{
		DataDir:       t.TempDir(),
		FixtureMode:   false,
		HTTPTransport: rt,
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// 1. Multi-venue liquidations should merge OKX + Gate.io + Deribit concurrently!
	liqs, err := svc.GetLiquidations(context.Background(), "BTC", "", nowMs-60_000, nowMs, 50)
	if err != nil {
		t.Fatalf("GetLiquidations: %v", err)
	}
	venues := map[string]float64{}
	for _, ev := range liqs {
		venues[ev.Venue] += ev.NotionalUSD
	}
	if venues[VenueOKX] != 5000 || venues["gate"] != 10000 || venues[VenueDeribit] != 25000 {
		t.Fatalf("expected OKX=$5000, Gate=$10000, Deribit=$25000, got %+v (all=%+v)", venues, liqs)
	}

	// 2. OKX rubik historical OI should populate composite history even when Binance & Bybit are 451 geoblocked!
	comp, err := svc.GetCrossExchangeComposite(context.Background(), "BTC", 14400)
	if err != nil {
		t.Fatalf("GetCrossExchangeComposite: %v", err)
	}
	if len(comp.History) < 3 {
		t.Fatalf("expected >= 3 historical OI buckets from OKX rubik, got %d", len(comp.History))
	}
	nonZeroOI := 0
	for _, pt := range comp.History {
		if pt.OpenInterestUSD > 0 {
			nonZeroOI++
		}
	}
	if nonZeroOI < 3 {
		t.Fatalf("expected >= 3 non-zero historical OI points, got %d (%+v)", nonZeroOI, comp.History)
	}
}
