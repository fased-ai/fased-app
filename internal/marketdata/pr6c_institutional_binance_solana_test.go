package marketdata

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type pr6cStubRT func(req *http.Request) (*http.Response, error)

func (f pr6cStubRT) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func pr6cJSONResp(code int, body string) *http.Response {
	return &http.Response{
		StatusCode: code,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func pr6cTextResp(code int, ct, body string) *http.Response {
	return &http.Response{
		StatusCode: code,
		Header:     http.Header{"Content-Type": []string{ct}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestPR6CBinanceCatalogGeoBlockDegradeAndMids(t *testing.T) {
	now := time.Unix(1775000000, 0).UTC()
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		HTTPTransport: pr6cStubRT(func(req *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(req.URL.Host, "fapi.binance.com"):
				// Simulate US host HTTP 451 geo-block on Binance Futures.
				return pr6cJSONResp(451, `{"code":0,"msg":"Service unavailable from a restricted location"}`), nil
			case strings.Contains(req.URL.Host, "data-api.binance.vision"):
				return pr6cJSONResp(200, `[
					{"symbol":"BTCUSDT","lastPrice":"84250.5","priceChangePercent":"2.35","quoteVolume":"2500000000"},
					{"symbol":"ETHUSDT","lastPrice":"2150.25","priceChangePercent":"-1.10","quoteVolume":"1100000000"},
					{"symbol":"PAXGUSDT","lastPrice":"3045.0","priceChangePercent":"0.45","quoteVolume":"45000000"},
					{"symbol":"EURUSDT","lastPrice":"1.0842","priceChangePercent":"0.12","quoteVolume":"38000000"}
				]`), nil
			default:
				return pr6cJSONResp(404, `{}`), nil
			}
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	items, err := svc.ListInstruments(context.Background(), VenueBinance)
	if err != nil {
		t.Fatalf("ListInstruments(binance) on 451 perp degrade failed: %v", err)
	}
	if len(items) != 4 {
		t.Fatalf("expected 4 binance spot instruments, got %d: %+v", len(items), items)
	}
	bySym := map[string]Instrument{}
	for _, it := range items {
		bySym[it.Symbol] = it
	}
	if !bySym["BTCUSDT"].IsSpot || bySym["BTCUSDT"].Category != "spot" || bySym["BTCUSDT"].MarkPrice != 84250.5 {
		t.Fatalf("unexpected BTCUSDT spot row: %+v", bySym["BTCUSDT"])
	}
	if bySym["PAXGUSDT"].Category != "commodities" {
		t.Fatalf("expected PAXGUSDT category=commodities, got %q", bySym["PAXGUSDT"].Category)
	}
	if bySym["EURUSDT"].Category != "forex" {
		t.Fatalf("expected EURUSDT category=forex, got %q", bySym["EURUSDT"].Category)
	}

	mids, err := svc.GetAllMids(context.Background(), VenueBinance)
	if err != nil {
		t.Fatalf("GetAllMids(binance): %v", err)
	}
	if mids.Mids["BTCUSDT"] != 84250.5 || mids.Mids["PAXGUSDT"] != 3045.0 {
		t.Fatalf("unexpected binance mids: %+v", mids.Mids)
	}
}

func TestPR6CSolanaJupiterChartsAndMintResolver(t *testing.T) {
	now := time.Unix(1775000000, 0).UTC()
	nvdaxMint := "Xsc9qvGR1efVDFGLrVsmkzv3qi45LTBjeUKSPmx9qEh"
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		SolanaMintResolverFunc: func(_ context.Context, rawSymbol string) (string, bool) {
			if strings.EqualFold(strings.TrimSpace(rawSymbol), "NVDAx") {
				return nvdaxMint, true
			}
			return "", false
		},
		HTTPTransport: pr6cStubRT(func(req *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(req.URL.Host, "datapi.jup.ag") && strings.Contains(req.URL.Path, "/v2/charts/"+nvdaxMint):
				// Return 4 consecutive 5m bars so 10m resampling produces 2 clean 10m candles.
				return pr6cJSONResp(200, `{"candles":[
					{"time":1774998000,"open":130.0,"high":131.0,"low":129.5,"close":130.5,"volume":1000},
					{"time":1774998300,"open":130.5,"high":132.0,"low":130.2,"close":131.8,"volume":1500},
					{"time":1774998600,"open":131.8,"high":133.0,"low":131.0,"close":132.2,"volume":900},
					{"time":1774998900,"open":132.2,"high":132.5,"low":131.5,"close":131.9,"volume":700}
				]}`), nil
			case strings.Contains(req.URL.Host, "api.dexscreener.com"):
				return pr6cJSONResp(200, `{"pairs":[]}`), nil
			case strings.Contains(req.URL.Host, "api.geckoterminal.com") && strings.Contains(req.URL.Path, "/tokens/"+nvdaxMint+"/pools"):
				return pr6cJSONResp(200, `{"data":[{"attributes":{"address":"PoolAddr1111111111111111111111111111111111","name":"NVDAx / USDC","reserve_in_usd":"5200000","volume_usd":{"h24":"9800000"},"base_token_price_usd":"131.9"},"relationships":{"dex":{"data":{"id":"meteora"}}}}]}`), nil
			default:
				return pr6cJSONResp(404, `{}`), nil
			}
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// Symbol "NVDAx" resolves via SolanaMintResolverFunc and fetches keyless Jupiter 5m->10m resampled candles.
	series, err := svc.GetCandlesWithOptions(context.Background(), CandleQuery{
		Venue:    VenueSolana,
		Symbol:   "NVDAx",
		Interval: "10m",
		Limit:    50,
	})
	if err != nil {
		t.Fatalf("GetCandles(solana, NVDAx, 10m) failed: %v", err)
	}
	if len(series.Candles) != 2 {
		t.Fatalf("expected 2 resampled 10m candles, got %d: %+v", len(series.Candles), series.Candles)
	}
	if series.Candles[0].Open != 130.0 || series.Candles[0].High != 132.0 || series.Candles[0].Close != 131.8 || series.Candles[0].Volume != 2500 {
		t.Fatalf("unexpected resampled 10m bar[0]: %+v", series.Candles[0])
	}

	// ListSolanaPools falls back to GeckoTerminal /tokens/{mint}/pools when DexScreener returns 0 pairs,
	// without ever fabricating {Address: mint}.
	pools, err := svc.ListSolanaPools(context.Background(), "NVDAx")
	if err != nil {
		t.Fatalf("ListSolanaPools(NVDAx): %v", err)
	}
	if len(pools) != 1 || pools[0].Address != "PoolAddr1111111111111111111111111111111111" || pools[0].Address == nvdaxMint {
		t.Fatalf("unexpected GeckoTerminal fallback pools: %+v", pools)
	}
}

func TestPR6CInstitutionalFeedsParsersAndDEXOHLCV(t *testing.T) {
	now := time.Unix(1775000000, 0).UTC()
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
		HTTPTransport: pr6cStubRT(func(req *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(req.URL.Host, "publicreporting.cftc.gov") && strings.Contains(req.URL.Path, "gpe5-46if"):
				return pr6cJSONResp(200, `[
					{"cftc_contract_market_code":"133741","report_date_as_yyyy_mm_dd":"2026-04-07T00:00:00.000","open_interest_all":"31200","asset_mgr_positions_long":"18500","asset_mgr_positions_short":"2100","lev_money_positions_long":"6400","lev_money_positions_short":"19800"},
					{"cftc_contract_market_code":"13874A","report_date_as_yyyy_mm_dd":"2026-04-07T00:00:00.000","open_interest_all":"2100000","asset_mgr_positions_long":"900000","asset_mgr_positions_short":"310000","lev_money_positions_long":"420000","lev_money_positions_short":"690000"}
				]`), nil
			case strings.Contains(req.URL.Host, "publicreporting.cftc.gov") && strings.Contains(req.URL.Path, "6dca-aqww"):
				return pr6cJSONResp(200, `[
					{"cftc_contract_market_code":"088691","report_date_as_yyyy_mm_dd":"2026-04-07T00:00:00.000","open_interest_all":"480000","noncomm_positions_long_all":"310000","noncomm_positions_short_all":"85000"}
				]`), nil
			case strings.Contains(req.URL.Host, "home.treasury.gov"):
				csvBody := "Date,\"1 Mo\",\"2 Mo\",\"3 Mo\",\"4 Mo\",\"6 Mo\",\"1 Yr\",\"2 Yr\",\"3 Yr\",\"5 Yr\",\"7 Yr\",\"10 Yr\",\"20 Yr\",\"30 Yr\"\n" +
					"04/08/2026,4.32,4.31,4.29,4.28,4.22,4.05,3.88,3.89,3.98,4.11,4.26,4.68,4.72\n" +
					"04/07/2026,4.31,4.30,4.28,4.27,4.21,4.04,3.92,3.91,4.00,4.12,4.24,4.65,4.70\n"
				return pr6cTextResp(200, "text/csv", csvBody), nil
			case strings.Contains(req.URL.Host, "farside.co.uk") && strings.Contains(req.URL.Path, "/btc/"):
				html := `<table><thead><tr><th>Date</th><th>IBIT</th><th>FBTC</th><th>Total</th></tr></thead><tbody><tr><td>07 Apr 2026</td><td>185.4</td><td>(22.1)</td><td>163.3</td></tr><tr><td>08 Apr 2026</td><td>210.0</td><td>45.5</td><td>255.5</td></tr></tbody></table>`
				return pr6cTextResp(200, "text/html", html), nil
			case strings.Contains(req.URL.Host, "farside.co.uk") && strings.Contains(req.URL.Path, "/eth/"):
				html := `<table><thead><tr><th>Date</th><th>ETHA</th><th>FETH</th><th>Total</th></tr></thead><tbody><tr><td>08 Apr 2026</td><td>38.2</td><td>(8.2)</td><td>30.0</td></tr></tbody></table>`
				return pr6cTextResp(200, "text/html", html), nil
			case strings.Contains(req.URL.Host, "mempool.space") && strings.Contains(req.URL.Path, "fees/recommended"):
				return pr6cJSONResp(200, `{"fastestFee":14,"halfHourFee":11,"hourFee":8,"economyFee":4,"minimumFee":1}`), nil
			case strings.Contains(req.URL.Host, "mempool.space") && req.URL.Path == "/api/mempool":
				return pr6cJSONResp(200, `{"count":42500,"vsize":28500000,"total_fee":520000000}`), nil
			case strings.Contains(req.URL.Host, "mempool.space") && strings.Contains(req.URL.Path, "difficulty-adjustment"):
				return pr6cJSONResp(200, `{"progressPercent":64.2,"difficultyChange":2.15,"remainingBlocks":710}`), nil
			case strings.Contains(req.URL.Host, "mempool.space") && strings.Contains(req.URL.Path, "mining/hashrate"):
				return pr6cJSONResp(200, `{"currentHashrate":850000000000000000000}`), nil
			case strings.Contains(req.URL.Host, "api.blockchain.info"):
				return pr6cJSONResp(200, `{"n_tx":412000,"miners_revenue_usd":42500000,"hash_rate":850000000000,"trade_volume_usd":320000000}`), nil
			case strings.Contains(req.URL.Host, "api.llama.fi") && strings.Contains(req.URL.Path, "/overview/dexs"):
				return pr6cJSONResp(200, `{"total24h":9800000000,"total7d":65000000000,"change_1d":8.4,"protocols":[{"name":"Uniswap","category":"Dexs","total24h":2100000000,"total7d":14000000000,"change_1d":5.2,"chains":["Ethereum","Base"]}]}`), nil
			case strings.Contains(req.URL.Host, "api.llama.fi") && strings.Contains(req.URL.Path, "/overview/fees"):
				return pr6cJSONResp(200, `{"total24h":48000000,"total7d":310000000,"change_1d":3.1,"protocols":[{"name":"Tether","category":"Stablecoins","total24h":18500000,"total7d":129000000,"change_1d":0.8,"chains":["Ethereum"]}]}`), nil
			case strings.Contains(req.URL.Host, "stablecoins.llama.fi") && strings.Contains(req.URL.Path, "/stablecoincharts/all"):
				return pr6cJSONResp(200, `[{"date":"1774900000","totalCirculatingUSD":{"peggedUSD":228500000000}},{"date":"1774986400","totalCirculatingUSD":{"peggedUSD":229400000000}}]`), nil
			case strings.Contains(req.URL.Host, "api.llama.fi") && strings.Contains(req.URL.Path, "/v2/chains"):
				return pr6cJSONResp(200, `[{"name":"Solana","tvl":11500000000}]`), nil
			case strings.Contains(req.URL.Host, "api.llama.fi") && strings.Contains(req.URL.Path, "/protocols"):
				return pr6cJSONResp(200, `[{"name":"Jupiter","category":"Dexes","chain":"Solana","tvl":2400000000,"change_1d":4.2}]`), nil
			case strings.Contains(req.URL.Host, "stablecoins.llama.fi") && strings.Contains(req.URL.Path, "/stablecoins"):
				return pr6cJSONResp(200, `{"peggedAssets":[{"name":"Tether","symbol":"USDT","circulating":{"peggedUSD":142000000000},"circulatingPrevDay":{"peggedUSD":141500000000},"circulatingPrevWeek":{"peggedUSD":140000000000}}]}`), nil
			case strings.Contains(req.URL.Host, "api.geckoterminal.com") && strings.Contains(req.URL.Path, "/networks/base/trending_pools"):
				return pr6cJSONResp(200, `{"data":[{"attributes":{"address":"0xabc123def456","name":"WETH / USDC","reserve_in_usd":"45000000","volume_usd":{"h24":"98000000"},"base_token_price_usd":"2150.5","price_change_percentage":{"h24":"3.25"}},"relationships":{"dex":{"data":{"id":"uniswap-v3-base"}}}}]}`), nil
			case strings.Contains(req.URL.Host, "api.geckoterminal.com") && strings.Contains(req.URL.Path, "/networks/base/pools/0xabc123def456/ohlcv/"):
				return pr6cJSONResp(200, `{"data":{"attributes":{"ohlcv_list":[[1774992000,2140.0,2160.0,2135.0,2150.5,1250000]]}}}`), nil
			default:
				return pr6cJSONResp(404, `{}`), nil
			}
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	cot, err := svc.GetCFTCCOT(context.Background())
	if err != nil {
		t.Fatalf("GetCFTCCOT: %v", err)
	}
	if len(cot.Contracts) != 3 || cot.Fixture {
		t.Fatalf("unexpected COT contracts: %+v", cot)
	}

	yc, err := svc.GetTreasuryYieldCurve(context.Background(), 30)
	if err != nil {
		t.Fatalf("GetTreasuryYieldCurve: %v", err)
	}
	if len(yc.History) != 2 || yc.Latest.Y10Y != 4.26 || yc.Latest.Spread2s10s <= 0 {
		t.Fatalf("unexpected treasury yield curve: %+v", yc)
	}

	etf, err := svc.GetSpotETFFlows(context.Background())
	if err != nil {
		t.Fatalf("GetSpotETFFlows: %v", err)
	}
	if etf.BTC == nil || len(etf.BTC.Days) != 2 || etf.BTC.LatestTotalM != 255.5 || etf.ETH == nil || len(etf.ETH.Days) != 1 || etf.ETH.LatestTotalM != 30.0 {
		t.Fatalf("unexpected ETF flows: %+v", etf)
	}

	btc, err := svc.GetBTCOnchainStats(context.Background())
	if err != nil {
		t.Fatalf("GetBTCOnchainStats: %v", err)
	}
	if btc.FastestFeeSatVb != 14 || btc.HashrateEH < 840 || btc.MinersRevenueUSD != 42500000 {
		t.Fatalf("unexpected BTC onchain stats: %+v", btc)
	}

	llama, err := svc.GetDeFiLlamaIntel(context.Background())
	if err != nil {
		t.Fatalf("GetDeFiLlamaIntel: %v", err)
	}
	if llama.DexVolume24hUSD != 9800000000 || llama.Fees24hUSD != 48000000 || len(llama.StablecoinHistory) != 2 {
		t.Fatalf("unexpected extended DeFiLlama intel: %+v", llama)
	}

	pools, err := svc.ListMultiChainDEXPools(context.Background(), "base", "")
	if err != nil {
		t.Fatalf("ListMultiChainDEXPools: %v", err)
	}
	if len(pools) != 1 || pools[0].Symbol != "base:0xabc123def456" {
		t.Fatalf("unexpected DEX pools: %+v", pools)
	}

	dexSeries, err := svc.GetCandlesWithOptions(context.Background(), CandleQuery{
		Venue:    VenueDEX,
		Symbol:   "base:0xabc123def456",
		Interval: "1h",
		Limit:    50,
	})
	if err != nil {
		t.Fatalf("GetCandles(dex, base:0xabc123def456): %v", err)
	}
	if len(dexSeries.Candles) != 1 || dexSeries.Candles[0].Close != 2150.5 {
		t.Fatalf("unexpected DEX OHLCV series: %+v", dexSeries)
	}
}

func TestResolveHyperliquidIconCandidatesBinanceAndStocks(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"BNBUSDT", "BNB"},
		{"ZECUSDT", "ZEC"},
		{"BTCFDUSD", "BTC"},
		{"ETHBUSD", "ETH"},
		{"EURUSDC", "xyz:EUR"},
		{"NVDABUSDT", "xyz:NVDA"},
		{"TSLABUSDT", "xyz:TSLA"},
		{"QQQBUSDT", "xyz:XYZ100"},
	}
	for _, tc := range cases {
		cands := ResolveHyperliquidIconCandidates(tc.raw)
		if len(cands) == 0 || cands[0] != tc.want {
			t.Fatalf("ResolveHyperliquidIconCandidates(%q) = %v, want first %q", tc.raw, cands, tc.want)
		}
	}
}
