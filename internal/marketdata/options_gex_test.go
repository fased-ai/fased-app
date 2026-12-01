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

func TestParseDeribitOptionName(t *testing.T) {
	cases := []struct {
		name     string
		wantBase string
		wantExp  string
		wantK    float64
		wantCall bool
		wantOK   bool
	}{
		{"BTC-26MAR27-100000-C", "BTC", "26MAR27", 100000, true, true},
		{"ETH-5DEC26-1680-P", "ETH", "5DEC26", 1680, false, true},
		{"SOL_USDC-26MAR27-112-P", "SOL", "26MAR27", 112, false, true},
		{"SOL_USDC-4DEC26-72d5-C", "SOL", "4DEC26", 72.5, true, true},
		{"BTC-PERPETUAL", "", "", 0, false, false},
		{"BAD-99ZZZ99-100-C", "", "", 0, false, false},
	}
	for _, tc := range cases {
		base, exp, expT, k, isCall, ok := parseDeribitOptionName(tc.name)
		if ok != tc.wantOK {
			t.Fatalf("%s: ok=%v want %v", tc.name, ok, tc.wantOK)
		}
		if !ok {
			continue
		}
		if base != tc.wantBase || exp != tc.wantExp || k != tc.wantK || isCall != tc.wantCall || expT.Hour() != 8 {
			t.Fatalf("%s: got (%s,%s,%.2f,%v,%v)", tc.name, base, exp, k, isCall, expT)
		}
	}
}

func TestOptionsGEXFixtureAndPoints(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	for _, base := range []string{"BTC", "ETH", "SOL"} {
		snap, err := svc.GetOptionsGEX(context.Background(), base, "all")
		if err != nil {
			t.Fatalf("GetOptionsGEX(%s): %v", base, err)
		}
		if !snap.Supported || !snap.Fixture || snap.Spot <= 0 {
			t.Fatalf("unexpected snapshot for %s: %+v", base, snap)
		}
		if snap.CallWall <= snap.Spot || snap.PutWall >= snap.Spot {
			t.Fatalf("%s walls should bracket spot %.2f: callWall=%.2f putWall=%.2f", base, snap.Spot, snap.CallWall, snap.PutWall)
		}
		if snap.GammaFlip <= 0 || snap.MaxPain <= 0 || snap.AtmIV <= 0 || snap.ExpectedMove1dPct <= 0 {
			t.Fatalf("%s missing core GEX/IV fields: %+v", base, snap)
		}
		if len(snap.TermStructure) != 3 || len(snap.Strikes) < 5 {
			t.Fatalf("%s expected 3 term expiries & strikes, got %d / %d", base, len(snap.TermStructure), len(snap.Strikes))
		}
	}

	// Unsupported base returns clean supported=false without error.
	unsup, err := svc.GetOptionsGEX(context.Background(), "AVAX", "all")
	if err != nil || unsup.Supported || unsup.Message == "" {
		t.Fatalf("expected clean unsupported response, got err=%v snap=%+v", err, unsup)
	}

	// Unified /api/v1/market/points dataset=options_gex.
	pts, err := svc.QueryMarketPoints(context.Background(), MarketPointsQuery{
		Dataset: "options_gex",
		Base:    "BTC",
		Limit:   50,
	})
	if err != nil || pts.Count == 0 || pts.Venue != VenueDeribit {
		t.Fatalf("QueryMarketPoints options_gex failed: err=%v count=%d venue=%s", err, pts.Count, pts.Venue)
	}
}

func TestOptionsGEXLiveMockDeribitBTCAndSOL(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	calls := 0
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Host != "www.deribit.com" {
			t.Fatalf("unexpected host %s", req.URL.Host)
		}
		cur := req.URL.Query().Get("currency")
		var rows []deribitBookSummary
		switch cur {
		case "BTC":
			rows = []deribitBookSummary{
				{InstrumentName: "BTC-4DEC26-80000-P", UnderlyingPrice: 84000, MarkIV: 62, OpenInterest: 950, VolumeUSD: 1200000, BaseCurrency: "BTC"},
				{InstrumentName: "BTC-4DEC26-82000-P", UnderlyingPrice: 84000, MarkIV: 58, OpenInterest: 300, VolumeUSD: 800000, BaseCurrency: "BTC"},
				{InstrumentName: "BTC-4DEC26-84000-C", UnderlyingPrice: 84000, MarkIV: 54, OpenInterest: 350, VolumeUSD: 900000, BaseCurrency: "BTC"},
				{InstrumentName: "BTC-4DEC26-84000-P", UnderlyingPrice: 84000, MarkIV: 55, OpenInterest: 280, VolumeUSD: 700000, BaseCurrency: "BTC"},
				{InstrumentName: "BTC-4DEC26-88000-C", UnderlyingPrice: 84000, MarkIV: 52, OpenInterest: 1100, VolumeUSD: 1500000, BaseCurrency: "BTC"},
			}
		case "USDC":
			rows = []deribitBookSummary{
				{InstrumentName: "TRX_USDC-4DEC26-0d295-P", UnderlyingPrice: 0.29, MarkIV: 42, OpenInterest: 99999, BaseCurrency: "TRX"},
				{InstrumentName: "SOL_USDC-4DEC26-130-P", UnderlyingPrice: 140, MarkIV: 78, OpenInterest: 8000, BaseCurrency: "SOL"},
				{InstrumentName: "SOL_USDC-4DEC26-140d5-C", UnderlyingPrice: 140, MarkIV: 72, OpenInterest: 6500, BaseCurrency: "SOL"},
				{InstrumentName: "SOL_USDC-4DEC26-150-C", UnderlyingPrice: 140, MarkIV: 70, OpenInterest: 16500, BaseCurrency: "SOL"},
			}
		default:
			t.Fatalf("unexpected currency %s", cur)
		}
		b, _ := json.Marshal(map[string]any{"result": rows})
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(b)),
		}, nil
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

	btc, err := svc.GetOptionsGEX(context.Background(), "BTCUSDT", "all")
	if err != nil {
		t.Fatalf("BTC GetOptionsGEX: %v", err)
	}
	if !btc.Supported || btc.CallWall != 88000 || btc.PutWall != 80000 || btc.AtmIV != 54 {
		t.Fatalf("unexpected BTC live mock result: %+v", btc)
	}
	// Second call hits 60s TTL cache.
	if _, err := svc.GetOptionsGEX(context.Background(), "BTC", "all"); err != nil {
		t.Fatalf("BTC cached GetOptionsGEX: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 upstream call with TTL cache, got %d", calls)
	}

	sol, err := svc.GetOptionsGEX(context.Background(), "SOL-PERP", "4DEC26")
	if err != nil {
		t.Fatalf("SOL GetOptionsGEX: %v", err)
	}
	if !sol.Supported || sol.Base != "SOL" || sol.ContractCount != 3 || sol.CallWall != 150 || sol.PutWall != 130 {
		t.Fatalf("unexpected SOL_USDC result (TRX should be filtered out): %+v", sol)
	}
	// Verify fractional strike 140d5 parsed to 140.5.
	foundHalf := false
	for _, st := range sol.Strikes {
		if st.Strike == 140.5 {
			foundHalf = true
		}
	}
	if !foundHalf {
		t.Fatalf("expected 140.5 strike from SOL_USDC-4DEC26-140d5-C in %+v", sol.Strikes)
	}
	if !strings.EqualFold(sol.Source, "deribit_public") {
		t.Fatalf("expected deribit_public source, got %q", sol.Source)
	}
}
