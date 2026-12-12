package marketdata

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
)

func TestHyperliquidTestnetRoutingAndNoHIP4(t *testing.T) {
	t.Parallel()

	if !allowedUpstreamHosts["api.hyperliquid-testnet.xyz"] {
		t.Fatal("api.hyperliquid-testnet.xyz missing from allowedUpstreamHosts")
	}
	if !allowedUpstreamWSHosts["api.hyperliquid-testnet.xyz"] {
		t.Fatal("api.hyperliquid-testnet.xyz missing from allowedUpstreamWSHosts")
	}
	v, err := NormalizeVenue("hyperliquid_testnet")
	if err != nil || v != VenueHyperliquidTestnet {
		t.Fatalf("NormalizeVenue(hyperliquid_testnet) = (%q, %v)", v, err)
	}
	if hlInfoURLForVenue(VenueHyperliquidTestnet) != "https://api.hyperliquid-testnet.xyz/info" {
		t.Fatalf("unexpected testnet info URL: %s", hlInfoURLForVenue(VenueHyperliquidTestnet))
	}
	if hlInfoURLForVenue(VenueHyperliquid) != "https://api.hyperliquid.xyz/info" {
		t.Fatalf("unexpected mainnet info URL: %s", hlInfoURLForVenue(VenueHyperliquid))
	}
	if hlCatalogCacheKey(VenueHyperliquidTestnet) == hlCatalogCacheKey(VenueHyperliquid) {
		t.Fatal("mainnet and testnet catalog cache keys must be isolated")
	}
	if !supportsWSFeed(VenueHyperliquidTestnet) {
		t.Fatal("VenueHyperliquidTestnet must support WS feed")
	}
	hub := newFeedHub(hubOptions{})
	urls, _ := hub.endpointsForVenue(VenueHyperliquidTestnet)
	if len(urls) != 1 || urls[0] != "wss://api.hyperliquid-testnet.xyz/ws" {
		t.Fatalf("unexpected testnet WS endpoints: %+v", urls)
	}
	adapter := newVenueAdapter(VenueHyperliquidTestnet, hub.now)
	if adapter == nil {
		t.Fatal("expected WS adapter for VenueHyperliquidTestnet")
	}

	nowSec := int64(1796768000)
	catalog := fixtureHyperliquidCatalog(nowSec)
	for _, it := range catalog {
		if it.Category == "outcome" || it.AssetClass == "outcome" {
			t.Fatalf("HIP-4 outcome instrument leaked into catalog: %+v", it)
		}
	}

	svc, err := NewService(Config{FixtureMode: true, DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	items, err := svc.ListInstruments(t.Context(), VenueHyperliquidTestnet)
	if err != nil || len(items) == 0 {
		t.Fatalf("ListInstruments(hyperliquid_testnet) = (%d, %v)", len(items), err)
	}
	for _, it := range items {
		if it.Venue != VenueHyperliquidTestnet {
			t.Fatalf("expected venue=%s, got %s", VenueHyperliquidTestnet, it.Venue)
		}
		if it.Category == "outcome" || it.AssetClass == "outcome" {
			t.Fatalf("unexpected HIP-4 item in testnet list: %+v", it)
		}
	}
}

func TestHyperliquidTestnetUnlistedCoinNull500ReturnsEmpty(t *testing.T) {
	t.Parallel()

	client := newUpstreamClient(stage5RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		rawBody, _ := io.ReadAll(req.Body)
		if bytes.Contains(rawBody, []byte(`"coin":"LINK"`)) {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Status:     "500 Internal Server Error",
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString("null")),
				Request:    req,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusInternalServerError,
			Status:     "500 Internal Server Error",
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(bytes.NewBufferString("internal gateway error")),
			Request:    req,
		}, nil
	}))

	bars, err := client.fetchCandles(context.Background(), VenueHyperliquidTestnet, "LINK", "1h", 1700000000, 1700036000, 50)
	if err != nil {
		t.Fatalf("expected empty candles for HL Testnet null 500, got err=%v", err)
	}
	if len(bars) != 0 {
		t.Fatalf("expected 0 candles, got %d", len(bars))
	}

	if _, err := client.fetchCandles(context.Background(), VenueHyperliquidTestnet, "BTC", "1h", 1700000000, 1700036000, 50); err == nil {
		t.Fatal("expected error for non-null upstream 500 error")
	}
}
