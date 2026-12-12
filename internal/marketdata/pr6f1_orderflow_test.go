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
