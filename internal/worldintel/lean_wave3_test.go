package worldintel

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type wave3RoundTripFunc func(*http.Request) (*http.Response, error)

func (f wave3RoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWave3BusFilterBackpressureAndConcurrency(t *testing.T) {
	t.Parallel()
	bus := NewBus()

	// Filtered subscriber for energy + MENA + BTC.
	chFiltered, cancelFiltered := bus.Subscribe(StreamFilter{
		Category: "energy",
		Region:   "mena",
		Ticker:   "btc",
	})
	defer cancelFiltered()

	// Unfiltered subscriber to test drop-oldest backpressure under burst load.
	chAll, cancelAll := bus.Subscribe(StreamFilter{})
	defer cancelAll()

	// Non-matching category/region/ticker events must be skipped.
	bus.Publish(StreamEvent{
		Type: "event",
		Event: &IntelEvent{
			ID:       "ev-miss-cat",
			Category: CategoryMacro,
			Region:   "mena",
			Tickers:  []string{"BTC"},
		},
	})
	bus.Publish(StreamEvent{
		Type: "prediction",
		Prediction: &PredictionMarket{
			ID:       "pred-miss-ticker",
			Category: CategoryEnergy,
			Region:   "mena",
			Tickers:  []string{"ETH"},
		},
	})

	// Matching event and matching prediction must be delivered.
	bus.Publish(StreamEvent{
		Type: "event",
		Event: &IntelEvent{
			ID:       "ev-hit",
			Category: CategoryEnergy,
			Region:   "mena",
			Tickers:  []string{"CL", "BTC"},
		},
	})
	bus.Publish(StreamEvent{
		Type: "prediction",
		Prediction: &PredictionMarket{
			ID:       "pred-hit",
			Category: CategoryEnergy,
			Region:   "mena",
			Tickers:  []string{"BTC"},
		},
	})

	recvOrFail := func() StreamEvent {
		select {
		case ev := <-chFiltered:
			return ev
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for filtered StreamEvent")
			return StreamEvent{}
		}
	}
	e1 := recvOrFail()
	e2 := recvOrFail()
	if e1.Event == nil || e1.Event.ID != "ev-hit" {
		t.Fatalf("expected ev-hit, got %+v", e1)
	}
	if e2.Prediction == nil || e2.Prediction.ID != "pred-hit" {
		t.Fatalf("expected pred-hit, got %+v", e2)
	}

	// Burst > subscriberBufferSize concurrently without blocking or racing.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				bus.Publish(StreamEvent{Type: "sync_complete", Timestamp: int64(worker*100 + i)})
			}
		}(g)
	}
	wg.Wait()
	if len(chAll) != subscriberBufferSize {
		t.Fatalf("expected bounded buffer %d after burst, got %d", subscriberBufferSize, len(chAll))
	}

	// Closing bus closes existing and future subscriptions deterministically.
	bus.Close()
	bus.Close() // idempotent
	closedCh, cancelClosed := bus.Subscribe(StreamFilter{})
	defer cancelClosed()
	if _, ok := <-closedCh; ok {
		t.Fatal("expected already-closed channel when subscribing to closed Bus")
	}
}

func TestWave3ParseRSSAtomAndIngestPayloads(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fixedNow := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	rssXML := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>Fed Wire</title>
  <item>
    <title>Federal Reserve adjusts dollar liquidity in Washington</title>
    <link>https://example.org/fed/1</link>
    <description>Macro policy update affecting BTC and UST yields</description>
    <pubDate>Fri, 20 Nov 2026 11:00:00 GMT</pubDate>
  </item>
  <item>
    <title>Unsafe link item</title>
    <link>javascript:alert(1)</link>
    <description>Must drop unsafe URL scheme</description>
  </item>
</channel></rss>`)

	atomXML := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <title>Energy Atom</title>
  <entry>
    <title>Strait of Hormuz tanker alert moves Brent crude</title>
    <link href="https://example.org/atom/1"/>
    <summary>Energy route volatility</summary>
    <updated>2026-11-20T10:30:00Z</updated>
  </entry>
</feed>`)

	usgsJSON := []byte(`{"type":"FeatureCollection","features":[{"id":"us1","properties":{"mag":6.1,"place":"Tokyo, Japan","time":1795172400000,"url":"https://earthquake.usgs.gov/earthquakes/eventpage/us1","title":"M 6.1 - Tokyo, Japan"},"geometry":{"type":"Point","coordinates":[139.69,35.68,10]}}]}`)

	polyJSON := []byte(`[{"id":"pm-1","question":"Will BTC exceed 150k in 2026?","slug":"btc-150k-2026","outcomePrices":"[\"0.64\",\"0.36\"]","volume24hr":250000,"liquidity":90000,"active":true,"closed":false}]`)

	kalshiJSON := []byte(`{"markets":[{"ticker":"KXBTC-26","title":"Will BTC exceed 150k in 2026?","yes_bid":52,"yes_ask":54,"last_price":53,"volume_24h":40000,"open_interest":18000,"status":"open"}]}`)

	srcRSS := SourceConfig{ID: "rss-test", Name: "RSS Test", Kind: KindRSS, Category: CategoryMacro, Region: "na", Endpoint: "https://example.org/rss.xml", Enabled: true}
	rssEvs, err := ParseRSSOrAtom(rssXML, srcRSS, fixedNow.Unix())
	if err != nil || len(rssEvs) != 1 || !strings.HasPrefix(rssEvs[0].URL, "https://example.org/fed/") {
		t.Fatalf("ParseRSSOrAtom(RSS) = (%+v, %v), want 1 safe HTTPS event (unsafe javascript: link dropped)", rssEvs, err)
	}

	atomEvs, err := ParseRSSOrAtom(atomXML, SourceConfig{ID: "atom-test", Name: "Atom Test", Kind: KindRSS, Category: CategoryEnergy, Region: "mena"}, fixedNow.Unix())
	if err != nil || len(atomEvs) != 1 || !strings.HasPrefix(atomEvs[0].URL, "https://example.org/atom/") {
		t.Fatalf("ParseRSSOrAtom(Atom) mismatch: evs=%+v err=%v", atomEvs, err)
	}
	if _, err := ParseRSSOrAtom([]byte(`not xml at all`), srcRSS, fixedNow.Unix()); err == nil {
		t.Fatal("expected malformed XML error from ParseRSSOrAtom")
	}

	// Verify regionFallbackCoords covers every known region and default fallback.
	for _, region := range []string{"na", "eu", "mena", "apac", "latam", "africa", "global", "unknown"} {
		lat, lon := regionFallbackCoords(region)
		if lat < -90 || lat > 90 || lon < -180 || lon > 180 {
			t.Fatalf("invalid fallback coords for %s: (%v, %v)", region, lat, lon)
		}
	}

	// End-to-end Service.ingestPayload + ListEvents + countPredictions using offline Service.
	rt := wave3RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(usgsJSON))}, nil
	})
	svc, err := NewService(Config{
		DataDir:       t.TempDir(),
		FixtureMode:   false,
		Now:           func() time.Time { return fixedNow },
		HTTPTransport: rt,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	evCount, predCount, err := svc.ingestPayloadAt(ctx, srcRSS, rssXML, fixedNow.Unix(), fixedNow.UnixMilli())
	if err != nil || evCount != 1 || predCount != 0 {
		t.Fatalf("ingestPayload(RSS) = (%d, %d, %v), want (1, 0, nil)", evCount, predCount, err)
	}
	evCount, _, err = svc.ingestPayloadAt(ctx, SourceConfig{ID: "usgs-1", Name: "USGS", Kind: KindUSGS, Category: CategorySeismic}, usgsJSON, fixedNow.Unix(), fixedNow.UnixMilli())
	if err != nil || evCount != 1 {
		t.Fatalf("ingestPayload(USGS) = (%d, %v), want (1, nil)", evCount, err)
	}
	_, predCount, err = svc.ingestPayloadAt(ctx, SourceConfig{ID: "poly-1", Name: "Polymarket", Kind: KindPolymarket}, polyJSON, fixedNow.Unix(), fixedNow.UnixMilli())
	if err != nil || predCount != 1 {
		t.Fatalf("ingestPayload(Polymarket) = (%d, %v), want (1, nil)", predCount, err)
	}
	_, predCount, err = svc.ingestPayloadAt(ctx, SourceConfig{ID: "kalshi-1", Name: "Kalshi", Kind: KindKalshi}, kalshiJSON, fixedNow.Unix(), fixedNow.UnixMilli())
	if err == nil || predCount != 0 {
		t.Fatalf("unexpected Kalshi ingestion (%d, %v)", predCount, err)
	}

	events, err := svc.ListEvents(ctx, EventFilter{Limit: 20})
	if err != nil || len(events) < 2 {
		t.Fatalf("ListEvents returned %d events (err=%v), want >=2", len(events), err)
	}
	if nPreds := svc.store.countPredictions(ctx); nPreds != 1 {
		t.Fatalf("countPredictions = %d, want 1", nPreds)
	}
}
