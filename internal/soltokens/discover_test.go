package soltokens

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type discoverStubRT func(req *http.Request) (*http.Response, error)

func (f discoverStubRT) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestPR5F2DiscoverCategoriesVolumeIconProxyAndCache(t *testing.T) {
	var hits atomic.Int32
	now := time.Unix(1770000000, 0).UTC()

	eng, err := NewEngine(Config{
		DataDir:       t.TempDir(),
		TokensBaseURL: "https://lite-api.jup.ag/tokens/v2/search",
		Now:           func() time.Time { return now },
		HTTPTransport: discoverStubRT(func(req *http.Request) (*http.Response, error) {
			hits.Add(1)
			var body string
			switch {
			case strings.Contains(req.URL.Path, "/toptraded/24h"):
				body = `[
					{
						"id":"So11111111111111111111111111111111111111112",
						"symbol":"SOL","name":"Solana","decimals":9,"isVerified":true,
						"usdPrice":218.5,"mcap":104000000000,"liquidity":840000000,
						"firstPool":{"id":"pool1","createdAt":"2022-01-01T00:00:00Z"},
						"stats24h":{"priceChange":3.5,"buyVolume":180000000,"sellVolume":150000000}
					},
					{
						"id":"QepeMint11111111111111111111111111111111111",
						"symbol":"QEPE","name":"Qepe Token","decimals":6,"isVerified":false,
						"icon":"https://cdn.example.com/qepe.png",
						"usdPrice":0.000582,"mcap":562000,"liquidity":89000,
						"firstPool":{"id":"pool2","createdAt":"2026-02-01T10:00:00Z"},
						"stats24h":{"priceChange":152.0,"buyVolume":3150000,"sellVolume":3130000}
					}
				]`
			case strings.Contains(req.URL.RawQuery, "query=stocks"):
				body = `[
					{
						"id":"Xsc9qvGR1efVDFGLrVsmkzv3qi45LTBjeUKSPmx9qEh",
						"symbol":"NVDAx","name":"NVIDIA xStock","decimals":8,"isVerified":true,
						"tokenProgram":"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb",
						"icon":"https://cdn.example.com/nvdax.png",
						"usdPrice":130.75,"mcap":185000000,"liquidity":14000000,
						"tags":["stocks","xstocks"],
						"stats24h":{"priceChange":1.42,"buyVolume":25000000,"sellVolume":19000000}
					}
				]`
			default:
				body = `[]`
			}
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	all := eng.Discover(context.Background(), "all", 25)
	if len(all) != 2 {
		t.Fatalf("expected 2 discovered tokens, got %d", len(all))
	}
	if all[0].Volume24hUSD != 330000000 || all[0].NetVolume24hUSD != 30000000 || all[0].CreatedAtSec == 0 {
		t.Fatalf("unexpected volume/net/createdAt on SOL: %+v", all[0])
	}
	if !strings.HasPrefix(all[1].LogoURI, "/api/v1/solana/token-icon?mint=") {
		t.Fatalf("expected same-origin icon proxy URI on QEPE, got %q", all[1].LogoURI)
	}
	if all[1].PriceUSD != 0.000582 {
		t.Fatalf("expected sub-penny price 0.000582, got %v", all[1].PriceUSD)
	}

	// Second call within 60s should hit RAM cache with zero additional HTTP calls.
	before := hits.Load()
	_ = eng.Discover(context.Background(), "all", 25)
	if hits.Load() != before {
		t.Fatalf("expected discover RAM cache hit, hits changed %d -> %d", before, hits.Load())
	}

	// Verified category filters out unverified QEPE.
	verified := eng.Discover(context.Background(), "verified", 25)
	if len(verified) != 1 || verified[0].Symbol != "SOL" {
		t.Fatalf("expected only verified SOL, got %+v", verified)
	}

	// Stocks category fetches /tag?query=stocks and preserves token-2022 program.
	stocks := eng.Discover(context.Background(), "stocks", 25)
	if len(stocks) != 1 || stocks[0].Symbol != "NVDAx" || stocks[0].TokenProgram != "token-2022" {
		t.Fatalf("unexpected stocks discovery result: %+v", stocks)
	}

	// Bridged category always includes pinned bridged majors (cbBTC, WBTC, WETH).
	bridged := eng.Discover(context.Background(), "bridged", 25)
	if len(bridged) < 3 {
		t.Fatalf("expected >= 3 bridged tokens, got %d", len(bridged))
	}

	// Fixture mode returns deterministic category results offline.
	fixEng, err := NewEngine(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewEngine(fixture): %v", err)
	}
	defer fixEng.Close()
	if got := fixEng.Discover(context.Background(), "stocks", 10); len(got) < 3 {
		t.Fatalf("expected >= 3 fixture stocks, got %d", len(got))
	}
	if got := fixEng.Discover(context.Background(), "memes", 10); len(got) < 2 {
		t.Fatalf("expected >= 2 fixture memes, got %d", len(got))
	}
}
