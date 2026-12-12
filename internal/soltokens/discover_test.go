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
			case strings.Contains(req.URL.Path, "/stocks/24h"):
				body = `[
					{
						"id":"Xsc9qvGR1efVDFGLrVsmkzv3qi45LTBjeUKSPmx9qEh",
						"symbol":"NVDAx","name":"NVIDIA xStock","decimals":8,"isVerified":true,
						"tokenProgram":"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb",
						"icon":"https://cdn.example.com/nvdax.png",
						"usdPrice":130.75,"mcap":185000000,"liquidity":14000000,
						"tags":["stocks","xstocks","rwa"],
						"stats24h":{"priceChange":1.42,"buyVolume":25000000,"sellVolume":19000000}
					},
					{
						"id":"XsoCS1TfEyfFhfvj8EtZ528L3CaKBDBRqRapnBbDF2W",
						"symbol":"SPYx","name":"SP500 xStock ETF","decimals":8,"isVerified":true,
						"tokenProgram":"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb",
						"usdPrice":585.20,"mcap":92000000,"liquidity":8500000,
						"tags":["stocks","xstocks","rwa"],
						"stats24h":{"priceChange":0.65,"buyVolume":9000000,"sellVolume":7000000}
					},
					{
						"id":"Xsv9hRk1z5ystj9MhnA7Lq4vjSsLwzL2nxrwmwtD3re",
						"symbol":"GLDx","name":"SPDR Gold xStock","decimals":8,"isVerified":true,
						"tokenProgram":"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb",
						"usdPrice":268.40,"mcap":48000000,"liquidity":5200000,
						"tags":["stocks","xstocks","rwa","commodities"],
						"stats24h":{"priceChange":0.95,"buyVolume":4500000,"sellVolume":3500000}
					}
				]`
			case strings.Contains(req.URL.RawQuery, "query=verified"):
				body = `[
					{
						"id":"A1KLoBrKBde8Ty9qtNQUtq3C2ortoC3u7twggz7sEto6",
						"symbol":"USDY","name":"Ondo US Dollar Yield","decimals":6,"isVerified":true,
						"usdPrice":1.082,"mcap":250000000,"liquidity":35000000,
						"tags":["rwa","yb","ondo"],
						"stats24h":{"priceChange":0.01,"buyVolume":6000000,"sellVolume":5000000}
					},
					{
						"id":"JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN",
						"symbol":"JUP","name":"Jupiter","decimals":6,"isVerified":true,
						"usdPrice":0.82,"mcap":2100000000,"liquidity":95000000,
						"tags":["defi"],
						"stats24h":{"priceChange":2.1,"buyVolume":18000000,"sellVolume":15000000}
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
	if len(all) != 4 {
		t.Fatalf("expected 4 discovered non-meme tokens (SOL, JUP, USDY, QEPE), got %d: %+v", len(all), all)
	}
	if all[0].Symbol != "SOL" || all[0].Volume24hUSD != 330000000 || all[0].NetVolume24hUSD != 30000000 || all[0].CreatedAtSec == 0 {
		t.Fatalf("unexpected volume/net/createdAt on SOL: %+v", all[0])
	}
	var qepe TokenMeta
	for _, tok := range all {
		if tok.Symbol == "QEPE" {
			qepe = tok
		}
	}
	if !strings.HasPrefix(qepe.LogoURI, "/api/v1/solana/token-icon?mint=") {
		t.Fatalf("expected same-origin icon proxy URI on QEPE, got %q", qepe.LogoURI)
	}
	if qepe.PriceUSD != 0.000582 {
		t.Fatalf("expected sub-penny price 0.000582, got %v", qepe.PriceUSD)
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

	// Stocks category fetches /stocks/24h + verified catalog, excluding ETFs/commodities, preserving token-2022.
	stocks := eng.Discover(context.Background(), "stocks", 25)
	if len(stocks) != 1 || stocks[0].Symbol != "NVDAx" || stocks[0].TokenProgram != "token-2022" {
		t.Fatalf("unexpected stocks discovery result: %+v", stocks)
	}

	// ETFs, Commodities, DeFi, and RWA partition deterministically from verified catalog + /stocks/24h.
	etfs := eng.Discover(context.Background(), "etfs", 25)
	if len(etfs) < 1 || etfs[0].Symbol != "SPYx" {
		t.Fatalf("unexpected etfs discovery result: %+v", etfs)
	}
	commodities := eng.Discover(context.Background(), "commodities", 25)
	if len(commodities) < 1 || commodities[0].Symbol != "GLDx" {
		t.Fatalf("unexpected commodities discovery result: %+v", commodities)
	}
	defi := eng.Discover(context.Background(), "defi", 25)
	if len(defi) < 1 || defi[0].Symbol != "JUP" {
		t.Fatalf("unexpected defi discovery result: %+v", defi)
	}
	rwa := eng.Discover(context.Background(), "rwa", 25)
	if len(rwa) < 2 {
		t.Fatalf("expected >= 2 RWA tokens (USDY, GLDx, SPYx), got %+v", rwa)
	}

	// Bridged category always includes pinned bridged majors (cbBTC, WBTC, WETH).
	bridged := eng.Discover(context.Background(), "bridged", 25)
	if len(bridged) < 3 {
		t.Fatalf("expected >= 3 bridged tokens, got %d", len(bridged))
	}

	// ResolveMintBySymbol resolves NVDAx from SQLite/verified catalog and SOL from pinned registry.
	if mint, ok := eng.ResolveMintBySymbol(context.Background(), "NVDAx"); !ok || mint != "Xsc9qvGR1efVDFGLrVsmkzv3qi45LTBjeUKSPmx9qEh" {
		t.Fatalf("ResolveMintBySymbol(NVDAx) = (%q, %v)", mint, ok)
	}
	if mint, ok := eng.ResolveMintBySymbol(context.Background(), "SOL-USDC"); !ok || mint != "So11111111111111111111111111111111111111112" {
		t.Fatalf("ResolveMintBySymbol(SOL-USDC) = (%q, %v)", mint, ok)
	}

	// SQLite 23-column Search finds cached NVDAx with hydrated volume/price without fixture fallback.
	found := eng.Search(context.Background(), "NVDAx", 10)
	if len(found) == 0 || found[0].Symbol != "NVDAx" || found[0].PriceUSD != 130.75 || found[0].Volume24hUSD != 44000000 {
		t.Fatalf("unexpected SQLite/RAM Search(NVDAx): %+v", found)
	}

	// GetTokenIconsBatch returns CSP-safe data URIs in one batch call.
	icons := eng.GetTokenIconsBatch(context.Background(), []string{
		"So11111111111111111111111111111111111111112",
		"Xsc9qvGR1efVDFGLrVsmkzv3qi45LTBjeUKSPmx9qEh",
	})
	if len(icons) != 2 {
		t.Fatalf("expected 2 batch icons, got %d", len(icons))
	}
	for mint, uri := range icons {
		if !strings.HasPrefix(uri, "data:image/") {
			t.Fatalf("expected data:image/ URI for %s, got %q", mint, uri)
		}
	}

	// Live error fallback must NOT inject hardcoded fake fixture prices ($218.45).
	failEng, err := NewEngine(Config{
		DataDir:       t.TempDir(),
		TokensBaseURL: "https://lite-api.jup.ag/tokens/v2/search",
		Now:           func() time.Time { return now },
		HTTPTransport: discoverStubRT(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 503,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":"down"}`)),
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("NewEngine(fail): %v", err)
	}
	defer failEng.Close()
	fallback := failEng.Discover(context.Background(), "stocks", 10)
	for _, tok := range fallback {
		if tok.PriceUSD == 218.45 || tok.Source == "fixture" {
			t.Fatalf("live mode must never inject fake fixture prices, got %+v", tok)
		}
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
	if got := fixEng.Discover(context.Background(), "etfs", 10); len(got) < 1 {
		t.Fatalf("expected >= 1 fixture etf, got %d", len(got))
	}
	if got := fixEng.Discover(context.Background(), "commodities", 10); len(got) < 1 {
		t.Fatalf("expected >= 1 fixture commodity, got %d", len(got))
	}
	if got := fixEng.Discover(context.Background(), "rwa", 10); len(got) < 2 {
		t.Fatalf("expected >= 2 fixture rwa, got %d", len(got))
	}
	if got := fixEng.Discover(context.Background(), "memes", 10); len(got) < 2 {
		t.Fatalf("expected >= 2 fixture memes, got %d", len(got))
	}
}
