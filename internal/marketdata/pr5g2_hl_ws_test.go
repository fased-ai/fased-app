package marketdata

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestPR5G2HyperliquidSpotAliasBusAndCache(t *testing.T) {
	t.Parallel()
	now := time.Unix(1770000000, 0).UTC()
	cache := newFeedCache(func() time.Time { return now })
	bus := NewBus()
	hub := newFeedHub(hubOptions{
		cache: cache,
		bus:   bus,
		now:   func() time.Time { return now },
		hlCoinFn: func(_ context.Context, venue, sym string) string {
			if (venue == VenueHyperliquid || venue == VenueHyperliquidTestnet) && sym == "HYPE/USDC" {
				return "@107"
			}
			return venueQuerySymbol(venue, sym)
		},
		emitInterval: 0,
	})
	defer hub.Close()

	// Register caller alias manually via Acquire (without dialing a real socket by marking closed=false and checking alias mapping).
	hub.mu.Lock()
	vr := &venueRunner{
		venue:       VenueHyperliquid,
		refs:        map[string]int{"@107": 1},
		coinAliases: map[string]map[string]int{"@107": {"HYPE/USDC": 1}},
		streams:     map[string]*StreamHealth{"@107": {}},
		socket:      true,
		running:     true,
		pokeCh:      make(chan struct{}, 1),
	}
	hub.venues[VenueHyperliquid] = vr
	hub.mu.Unlock()

	subCh, unsub := bus.Subscribe(Filter{Venue: VenueHyperliquid, Symbol: "HYPE/USDC"})
	defer unsub()

	adapter := &hyperliquidWSAdapter{venue: VenueHyperliquid, now: func() time.Time { return now }}
	tradeFrame := []byte(`{"channel":"trades","data":[{"coin":"@107","px":"24.55","sz":"12.5","side":"B","time":1770000001000,"tid":9001}]}`)
	bookFrame := []byte(`{"channel":"l2Book","data":{"coin":"@107","time":1770000002000,"levels":[[{"px":"24.54","sz":"100"}],[{"px":"24.56","sz":"80"}]]}}`)

	adapter.handleFrame(tradeFrame, func(sym string, tick TradeTick) {
		hub.ingestTrade(VenueHyperliquid, sym, tick)
	}, func(sym string, snap OrderBookSnapshot) {
		hub.ingestOrderBook(VenueHyperliquid, sym, snap)
	}, nil)
	adapter.handleFrame(bookFrame, func(sym string, tick TradeTick) {
		hub.ingestTrade(VenueHyperliquid, sym, tick)
	}, func(sym string, snap OrderBookSnapshot) {
		hub.ingestOrderBook(VenueHyperliquid, sym, snap)
	}, nil)

	gotTrade := false
	gotBook := false
	deadline := time.After(2 * time.Second)
	for !(gotTrade && gotBook) {
		select {
		case evt := <-subCh:
			if evt.Symbol != "HYPE/USDC" {
				t.Fatalf("expected emitted symbol HYPE/USDC, got %q", evt.Symbol)
			}
			if evt.Type == "trade" {
				gotTrade = true
			}
			if evt.Type == "orderbook" {
				gotBook = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for spot alias events: gotTrade=%v gotBook=%v", gotTrade, gotBook)
		}
	}

	snap, _, ok := cache.GetOrderBook(VenueHyperliquid, "HYPE/USDC", 10)
	if !ok || len(snap.Bids) == 0 || snap.Bids[0].Price != 24.54 || snap.Symbol != "HYPE/USDC" {
		t.Fatalf("expected cached orderbook under HYPE/USDC, got ok=%v snap=%+v", ok, snap)
	}
	trades, _, tOk := cache.RecentTrades(VenueHyperliquid, "HYPE/USDC", 10)
	if !tOk || len(trades) == 0 || trades[0].Price != 24.55 {
		t.Fatalf("expected cached trade under HYPE/USDC, got ok=%v trades=%+v", tOk, trades)
	}
}

func TestPR5G2DynamicHip3AllMidsMainnetAndTestnet(t *testing.T) {
	t.Parallel()
	for _, venue := range []string{VenueHyperliquid, VenueHyperliquidTestnet} {
		adapter := &hyperliquidWSAdapter{
			venue: venue,
			dexNamesFn: func() []string {
				return []string{"xyz", "flx", "XYZ"}
			},
		}
		payloads := adapter.allMidsPayloads("subscribe")
		if len(payloads) != 3 {
			t.Fatalf("%s: expected 3 allMids payloads (main + xyz + flx), got %d", venue, len(payloads))
		}
		seenDex := map[string]bool{}
		for _, p := range payloads {
			var m struct {
				Subscription struct {
					Type string `json:"type"`
					Dex  string `json:"dex"`
				} `json:"subscription"`
			}
			if err := json.Unmarshal(p, &m); err != nil {
				t.Fatalf("unmarshal payload: %v", err)
			}
			if m.Subscription.Type != "allMids" {
				t.Fatalf("expected allMids subscription, got %s", p)
			}
			seenDex[m.Subscription.Dex] = true
		}
		if !seenDex[""] || !seenDex["xyz"] || !seenDex["flx"] {
			t.Fatalf("%s: expected main, xyz, and flx dex subscriptions, got %+v", venue, seenDex)
		}
	}
}
