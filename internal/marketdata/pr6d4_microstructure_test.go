package marketdata

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPR6D4_OKXLiquidationsBackfillAndCrossVenueComposite(t *testing.T) {
	now := time.Date(2026, 12, 12, 13, 0, 0, 0, time.UTC)
	nowMs := now.UnixMilli()

	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		u := req.URL.String()
		switch {
		case strings.Contains(u, "fapi.binance.com"):
			return jsonResponse(http.StatusUnavailableForLegalReasons, `{"code":0,"msg":"restricted"}`), nil
		case strings.Contains(u, "api.bybit.com"):
			return jsonResponse(http.StatusForbidden, `{"retCode":10001,"retMsg":"geoblocked"}`), nil
		case strings.Contains(u, "futures.kraken.com/derivatives/api/v3/tickers"):
			return jsonResponse(http.StatusOK, `{"tickers":[{"symbol":"PF_XBTUSD","tag":"perpetual","markPrice":48000,"indexPrice":48005,"openInterest":2500,"volumeQuote":240000000,"relativeFundingRate":0.000002,"suspended":false}]}`), nil
		case strings.Contains(u, "mainnet.zklighter.elliot.ai/api/v1/orderBookDetails"):
			return jsonResponse(http.StatusOK, `{"code":200,"order_book_details":[{"symbol":"BTC","market_id":1,"market_type":"perp","status":"active","last_trade_price":48010,"open_interest":2000,"daily_quote_token_volume":700000000,"daily_price_change":2.5,"supported_size_decimals":5,"supported_price_decimals":1}]}`), nil
		case strings.Contains(u, "mainnet.zklighter.elliot.ai/api/v1/funding-rates"):
			return jsonResponse(http.StatusOK, `{"code":200,"funding_rates":[{"market_id":1,"exchange":"lighter","symbol":"BTC","rate":0.000096}]}`), nil
		case strings.Contains(u, "api.hyperliquid.xyz/info"):
			return jsonResponse(http.StatusOK, `[{"universe":[{"name":"BTC"}]},[{"markPx":"48000","funding":"0.0000125","openInterest":"45000","dayNtlVlm":"2800000000"}]]`), nil
		case strings.Contains(u, "www.okx.com/api/v5/market/ticker"):
			return jsonResponse(http.StatusOK, `{"code":"0","data":[{"last":"48002","volCcy24h":"10000"}]}`), nil
		case strings.Contains(u, "www.okx.com/api/v5/public/funding-rate"):
			return jsonResponse(http.StatusOK, `{"code":"0","data":[{"fundingRate":"0.00004"}]}`), nil
		case strings.Contains(u, "www.okx.com/api/v5/public/open-interest"):
			return jsonResponse(http.StatusOK, `{"code":"0","data":[{"oiUsd":"1500000000"}]}`), nil
		case strings.Contains(u, "www.okx.com/api/v5/public/instruments"):
			return jsonResponse(http.StatusOK, `{"code":"0","data":[{"instId":"BTC-USDT-SWAP","ctVal":"0.01"}]}`), nil
		case strings.Contains(u, "www.okx.com/api/v5/public/liquidation-orders"):
			return jsonResponse(http.StatusOK, `{"code":"0","data":[{"instId":"BTC-USDT-SWAP","details":[{"side":"buy","posSide":"short","bkPx":"48000","sz":"50","ts":"`+int64Str(nowMs-5000)+`"},{"side":"sell","posSide":"long","bkPx":"47900","sz":"25","ts":"`+int64Str(nowMs-2000)+`"}]}]}`), nil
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

	// 1. GetLiquidations should backfill OKX filled liquidations scaled by ctVal (0.01 BTC/contract).
	liqs, err := svc.GetLiquidations(context.Background(), "BTC", "", nowMs-60_000, nowMs, 20)
	if err != nil {
		t.Fatalf("GetLiquidations: %v", err)
	}
	if len(liqs) != 2 {
		t.Fatalf("expected 2 OKX liquidations, got %d (%+v)", len(liqs), liqs)
	}
	// First chronologically: short liq 50 contracts * 0.01 BTC = 0.5 BTC * $48,000 = $24,000.
	if liqs[0].Side != "short" || liqs[0].Size != 0.5 || liqs[0].NotionalUSD != 24000 {
		t.Fatalf("unexpected short liquidation scaling: %+v", liqs[0])
	}
	// Second chronologically: long liq 25 contracts * 0.01 BTC = 0.25 BTC * $47,900 = $11,975.
	if liqs[1].Side != "long" || liqs[1].Size != 0.25 || liqs[1].NotionalUSD != 11975 {
		t.Fatalf("unexpected long liquidation scaling: %+v", liqs[1])
	}

	// 2. GetCrossExchangeComposite includes Hyperliquid, Lighter, OKX, Kraken Futures + OKX liqs + geoblocked tags.
	snap, err := svc.GetCrossExchangeComposite(context.Background(), "BTC", 3600)
	if err != nil {
		t.Fatalf("GetCrossExchangeComposite: %v", err)
	}
	if snap.ActiveVenues < 4 {
		t.Fatalf("expected >=4 active venues (HL, Lighter, OKX, Kraken), got %d: %+v", snap.ActiveVenues, snap.Venues)
	}
	if snap.ShortLiqUSD != 24000 || snap.LongLiqUSD != 11975 || snap.TotalLiqUSD != 35975 {
		t.Fatalf("expected real OKX liq totals (S=24000 L=11975 T=35975), got S=%.2f L=%.2f T=%.2f", snap.ShortLiqUSD, snap.LongLiqUSD, snap.TotalLiqUSD)
	}
	statusByVenue := map[string]string{}
	oiByVenue := map[string]float64{}
	fundingByVenue := map[string]float64{}
	for _, leg := range snap.Venues {
		key := leg.Venue + ":" + leg.MarketType
		statusByVenue[key] = leg.Status
		oiByVenue[key] = leg.OpenInterestUSD
		fundingByVenue[key] = leg.FundingRate
	}
	if statusByVenue["lighter:perp"] != "ok" || oiByVenue["lighter:perp"] != 96020000 || fundingByVenue["lighter:perp"] != 0.000096 {
		t.Fatalf("unexpected lighter leg: status=%s oi=%.2f funding=%g", statusByVenue["lighter:perp"], oiByVenue["lighter:perp"], fundingByVenue["lighter:perp"])
	}
	if statusByVenue["kraken:perp"] != "ok" || oiByVenue["kraken:perp"] != 120000000 {
		t.Fatalf("unexpected kraken futures leg: status=%s oi=%.2f", statusByVenue["kraken:perp"], oiByVenue["kraken:perp"])
	}
	if statusByVenue["binance:perp"] != "geoblocked" || statusByVenue["bybit:perp"] != "geoblocked" {
		t.Fatalf("expected binance/bybit marked geoblocked, got binance=%s bybit=%s", statusByVenue["binance:perp"], statusByVenue["bybit:perp"])
	}
}

func int64Str(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [24]byte
	i := len(buf)
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func TestSentinelRespectsEnabledFeeds(t *testing.T) {
	var unwanted, allowed atomic.Int32
	enabled := Providers{VenueHyperliquid: true}
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == "api.hyperliquid.xyz" {
			allowed.Add(1)
			return jsonResponse(http.StatusOK, `[{"universe":[{"name":"BTC"}]},[{"markPx":"48000","funding":"0.0000125","openInterest":"45000","dayNtlVlm":"2800000000"}]]`), nil
		}
		unwanted.Add(1)
		return jsonResponse(http.StatusOK, "[]"), nil
	})
	svc, err := NewService(Config{DataDir: t.TempDir(), EnabledProviders: func() Providers { return enabled }, HTTPTransport: rt})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if _, err := svc.GetLiquidations(t.Context(), "BTC", "", 0, time.Now().UnixMilli(), 20); err != nil {
		t.Fatal(err)
	}
	if n := unwanted.Swap(0); n != 0 {
		t.Errorf("liquidation requests to disabled feeds: %d", n)
	}
	snap, err := svc.GetCrossExchangeComposite(t.Context(), "BTC", 3600)
	if err != nil || allowed.Load() == 0 || snap.ActiveVenues != 1 {
		t.Fatalf("enabled feed: active=%d requests=%d err=%v", snap.ActiveVenues, allowed.Load(), err)
	}
	if n := unwanted.Load(); n != 0 {
		t.Errorf("composite requests to disabled feeds: %d", n)
	}
	enabled = Providers{VenueOKX: true}
	before := allowed.Load()
	snap, err = svc.GetCrossExchangeComposite(t.Context(), "BTC", 3600)
	if err != nil || len(snap.Venues) != 1 || snap.Venues[0].Venue != VenueOKX || allowed.Load() != before {
		t.Fatalf("wrong legs after provider switch: %+v, %v", snap.Venues, err)
	}
	enabled = Providers{}
	snap, err = svc.GetCrossExchangeComposite(t.Context(), "BTC", 3600)
	if err != ErrDisabled || len(snap.Venues) != 0 {
		t.Error("disabled feed still served from composite cache")
	}
}

func TestFeedSelectionAppliesBeforeHistoryLimits(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	at := now.Add(-5 * time.Minute).UnixMilli()
	feeds := Providers{VenueHyperliquid: true}
	s, err := NewService(Config{
		DataDir:          t.TempDir(),
		Now:              func() time.Time { return now },
		EnabledProviders: func() Providers { return feeds },
		HTTPTransport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return jsonResponse(http.StatusOK, "[]"), nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	event := LiquidationEvent{ID: "enabled", Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC", Time: at, Side: "long", Price: 10, Size: 1, NotionalUSD: 10}
	other := event
	other.ID, other.Venue, other.Time, other.Size, other.NotionalUSD = "disabled", VenueBybit, at+1, 9, 90
	if err := s.store.InsertRecordedLiquidations(ctx, []LiquidationEvent{event, other}); err != nil {
		t.Fatal(err)
	}
	live := other
	live.ID, live.Time = "cached", at+2
	s.cache.AppendLiquidation(live)
	if err := s.store.InsertRecordedTrades(ctx, []RecordedTrade{{Venue: VenueBybit, Symbol: "BTC", Base: "BTC", TimeMs: at, AvailableAtMs: at + 5, TradeID: "other", Price: 10, Size: 3, NotionalUSD: 30, Side: "buy"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.InsertRecordedDerivatives(ctx, []DerivativeSnapshot{{Venue: VenueBybit, Symbol: "BTC", Base: "BTC", Time: at / 1000, OpenInterestUSD: 100}}); err != nil {
		t.Fatal(err)
	}
	for _, to := range []int64{0, now.UnixMilli()} {
		got, err := s.QueryLiquidations(ctx, "BTC", "", at-1, to, 1)
		if err != nil || len(got) != 1 || got[0].ID != event.ID {
			t.Errorf("cutoff %d: got %+v, %v", to, got, err)
		}
	}
	snap, err := s.GetCrossExchangeComposite(ctx, "BTC", 3600)
	if err != nil {
		t.Fatal(err)
	}
	var long float64
	for _, p := range snap.History {
		long += p.LongLiqUSD
		if p.CVDUSD != 0 || p.OpenInterestUSD != 0 {
			t.Errorf("disabled trade or derivative in history: cvd=%g oi=%g", p.CVDUSD, p.OpenInterestUSD)
		}
	}
	if long != 10 {
		t.Errorf("history liquidation total %g, want 10", long)
	}
	checkPoints := func(want int) {
		t.Helper()
		for _, dataset := range []string{"trades", "oi", "funding"} {
			r, err := s.QueryMarketPoints(ctx, MarketPointsQuery{Dataset: dataset, Base: "BTC", From: at/1000 - 1, To: now.Unix(), Limit: 1})
			if err != nil || len(r.Points) != want || (want == 1 && r.Points[0].Venue != VenueBybit) {
				t.Errorf("%s: %v, %v", dataset, r.Points, err)
			}
		}
	}
	checkPoints(0)
	feeds = Providers{}
	if got, err := s.QueryLiquidations(ctx, "BTC", "", at-1, now.UnixMilli(), 1); err != nil || len(got) != 0 {
		t.Errorf("all disabled: %+v, %v", got, err)
	}
	feeds = Providers{VenueBybit: true, VenueHyperliquid: true}
	checkPoints(1)
	got, err := s.QueryLiquidations(ctx, "BTC", "", at-1, now.UnixMilli(), 1)
	if err != nil || len(got) != 1 || got[0].ID != other.ID {
		t.Errorf("re-enabled recording: %+v, %v", got, err)
	}
}

func TestMarketPointsKeepInstrumentScope(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	feeds := Providers{VenueHyperliquid: true, VenueLighter: true, VenueBybit: true}
	s, err := NewService(Config{
		DataDir:          t.TempDir(),
		Now:              func() time.Time { return now },
		EnabledProviders: func() Providers { return feeds },
		HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			if r.URL.Hostname() == "api.hyperliquid.xyz" {
				return jsonResponse(http.StatusOK, `[{"universe":[{"name":"BTC"}]},[{"markPx":"48000","funding":"0.0000125","openInterest":"45000"}]]`), nil
			}
			return jsonResponse(http.StatusOK, "[]"), nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, venue := range []string{VenueHyperliquidTestnet, VenueLighterTestnet} {
		for _, ds := range []string{"funding", "oi", "composite"} {
			q := MarketPointsQuery{Dataset: ds, Venue: venue, Symbol: "BTC"}
			res, err := s.QueryMarketPoints(ctx, q)
			if err != nil || len(res.Points) != 0 || calls.Load() != 0 {
				t.Errorf("%s %s: missing observations returned %d points and made %d upstream calls, err=%v", venue, ds, len(res.Points), calls.Swap(0), err)
			}
		}
	}
	for _, ds := range []string{"funding", "oi"} {
		q := MarketPointsQuery{Dataset: ds, Venue: VenueHyperliquid, Symbol: "BTC"}
		if res, err := s.QueryMarketPoints(ctx, q); err != nil || len(res.Points) != 1 || res.Points[0].Venue != q.Venue {
			t.Errorf("%s: matching live observation %+v, err=%v", ds, res.Points, err)
		}
	}
	for _, venue := range []string{VenueHyperliquidTestnet, VenueLighterTestnet} {
		observation := DerivativeSnapshot{Venue: venue, Symbol: "BTC", Base: "BTC", Time: now.Unix(), OpenInterestUSD: 25}
		if err := s.store.InsertRecordedDerivatives(ctx, []DerivativeSnapshot{observation}); err != nil {
			t.Fatal(err)
		}
		q := MarketPointsQuery{Dataset: "oi", Venue: venue, Symbol: "BTC"}
		if res, err := s.QueryMarketPoints(ctx, q); err != nil || len(res.Points) != 1 || res.Points[0].Venue != venue || res.Points[0].Value != 25 {
			t.Errorf("%s: expected recorded Testnet data, got %+v, err=%v", venue, res.Points, err)
		}
	}
	at := now.Unix() - 60
	for i, instrument := range []struct{ venue, symbol string }{{VenueHyperliquid, "BTC"}, {VenueBybit, "BTCUSDT"}} {
		venue, symbol := instrument.venue, instrument.symbol
		ts := at + int64(i)
		if err := s.store.InsertRecordedDerivatives(ctx, []DerivativeSnapshot{{Venue: venue, Symbol: symbol, Base: "BTC", Time: ts, OpenInterestUSD: 100}}); err != nil {
			t.Fatal(err)
		}
		if err := s.store.InsertRecordedLiquidations(ctx, []LiquidationEvent{{Venue: venue, Symbol: symbol, Base: "BTC", Time: ts * 1000, Price: 10, Size: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, ds := range []string{"funding", "oi", "liquidations"} {
		for _, to := range []int64{0, now.Unix()} {
			q := MarketPointsQuery{Dataset: ds, Symbol: "BTC", To: to, Limit: 1}
			res, err := s.QueryMarketPoints(ctx, q)
			if err != nil || len(res.Points) != 1 || res.Points[0].Time != at || res.Points[0].Symbol != q.Symbol {
				t.Errorf("%s cutoff %d: wrong recording, got %+v, err=%v", ds, to, res.Points, err)
			}
		}
	}
}
