import { describe, expect, it } from "vitest";
import {
  CHART_INTERVALS,
  fetchFootprint,
  fetchCandles,
  classifyHyperliquidMarketCategory,
  computeFibLevels,
  DEFAULT_WATCHLIST_ITEMS,
  DEFAULT_WATCHLIST_SECTIONS,
  defaultTradeWorkspaceConfig,
  DOM_SUPPORTED_VENUES,
  ensureTilesForLayout,
  formatCompactTokenAge,
  formatCompactVolume,
  formatMarketPrice,
  formatSubscriptUsdPrice,
  inferWatchlistSection,
  isActiveTradeVenue,
  isReferenceOnlyVenue,
  layoutTileCount,
  parseTradeWorkspaceConfig,
  symbolOverlayKey,
  TAPE_SUPPORTED_VENUES,
  venueDisplayName,
} from "./market-data";

describe("market-data workspace config and helpers", () => {
  it("computes exact tile counts across 1x1 through 4x4 layouts", () => {
    expect(layoutTileCount("1x1")).toBe(1);
    expect(layoutTileCount("1x2")).toBe(2);
    expect(layoutTileCount("2x2")).toBe(4);
    expect(layoutTileCount("3x3")).toBe(9);
    expect(layoutTileCount("4x4")).toBe(16);
  });

  it("pads tiles up to 16 when switching to 4x4 without discarding existing tiles", () => {
    const def = defaultTradeWorkspaceConfig();
    def.tiles[0].symbol = "SOL";
    const expanded = ensureTilesForLayout(def.tiles, "4x4");
    expect(expanded.length).toBe(16);
    expect(expanded[0].symbol).toBe("SOL");
    expect(new Set(expanded.map((t) => t.id)).size).toBe(16);
  });

  it("parses malformed workspace JSON safely and migrates legacy per-tile overlays into symbol-scoped storage", () => {
    const bad = parseTradeWorkspaceConfig("{not json");
    expect(bad.layout).toBe("1x1");
    expect(bad.tiles.length).toBeGreaterThanOrEqual(4);

    const weird = parseTradeWorkspaceConfig(
      JSON.stringify({
        version: 1,
        layout: "invalid-grid",
        orderflowTab: "bogus",
        tiles: [],
      }),
    );
    expect(weird.layout).toBe("1x1");
    expect(weird.orderflowTab).toBe("footprint");

    const migrated = parseTradeWorkspaceConfig(
      JSON.stringify({
        version: 1,
        layout: "1x1",
        orderflowTab: "desk",
        tiles: [
          {
            id: "tile-1",
            venue: "hyperliquid",
            symbol: "btc",
            interval: "1h",
            style: "standard",
            scriptId: "ema-rsi-trend",
            drawings: [
              { id: "d1", kind: "hline", p1: { time: 1, price: 94000 } },
            ],
            paperOrders: [],
          },
        ],
      }),
    );
    const key = symbolOverlayKey("hyperliquid", "BTC");
    expect(migrated.orderflowTab).toBe("desk");
    expect(migrated.tiles[0].scriptId).toBe("ema-rsi-trend");
    expect(migrated.drawingsBySymbol?.[key]).toHaveLength(1);
    expect(migrated.tiles[0].drawings).toEqual([]);
  });

  it("computes Fibonacci retracement levels, venue capabilities, and sub-penny formatters", () => {
    const levels = computeFibLevels(100, 200);
    expect(levels.map((l) => l.price)).toEqual([
      200, 176.4, 161.8, 150, 138.2, 121.4, 100,
    ]);
    const tinyFib = computeFibLevels(0.0001, 0.0002);
    expect(tinyFib[3].price).toBe(0.00015);
    expect(computeFibLevels(Number.NaN, 10)).toEqual([]);
    expect(formatMarketPrice(94500.5)).toBe("94500.50");
    expect(formatMarketPrice(12.3456)).toBe("12.346");
    expect(formatMarketPrice(0.00001234)).toBe("0.00001234");
    expect(formatCompactVolume(2_500_000)).toBe("2.50M");
    expect(formatCompactVolume(Number.NaN)).toBe("0");
    expect(DOM_SUPPORTED_VENUES.has("solana")).toBe(false);
    expect(DOM_SUPPORTED_VENUES.has("kraken")).toBe(true);
    expect(TAPE_SUPPORTED_VENUES.has("kraken")).toBe(true);
    expect(DOM_SUPPORTED_VENUES.has("lighter")).toBe(true);
    expect(TAPE_SUPPORTED_VENUES.has("lighter")).toBe(true);
  });

  it("seeds only active venues, exposes all 14 intervals, preserves base58 mint case, and round-trips Phase 1B tile fields", () => {
    const def = defaultTradeWorkspaceConfig();
    const expanded = ensureTilesForLayout(def.tiles, "2x2");
    for (const tile of expanded) {
      expect(isActiveTradeVenue(tile.venue)).toBe(true);
    }
    expect(CHART_INTERVALS).toEqual([
      "10s",
      "1m",
      "3m",
      "5m",
      "10m",
      "15m",
      "30m",
      "1h",
      "2h",
      "4h",
      "8h",
      "12h",
      "1d",
      "1w",
    ]);

    const mint = "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263";
    expect(symbolOverlayKey("solana", mint)).toBe(`solana:${mint}`);
    expect(symbolOverlayKey("hyperliquid", "kPEPE")).toBe("hyperliquid:KPEPE");

    const roundTrip = parseTradeWorkspaceConfig(
      JSON.stringify({
        version: 1,
        layout: "1x2",
        tiles: [
          {
            id: "tile-1",
            venue: "hyperliquid",
            symbol: "HYPE/USDC",
            coinId: "@107",
            label: "HYPE/USDC",
            interval: "30m",
            style: "standard",
          },
          {
            id: "tile-2",
            venue: "solana",
            symbol: mint,
            label: "BONK",
            pool: "8sLbNZoA1cfnvMJLPfp98ZLAnFSYCFApfJKMbiXNLwxj",
            priceMode: "mcap",
            provider: "birdeye",
            showSwapMarkers: false,
            interval: "1w",
            style: "standard",
          },
        ],
      }),
    );
    expect(roundTrip.tiles[0].coinId).toBe("@107");
    expect(roundTrip.tiles[0].interval).toBe("30m");
    expect(roundTrip.tiles[1].symbol).toBe(mint);
    expect(roundTrip.tiles[1].pool).toBe(
      "8sLbNZoA1cfnvMJLPfp98ZLAnFSYCFApfJKMbiXNLwxj",
    );
    expect(roundTrip.tiles[1].priceMode).toBe("mcap");
    expect(roundTrip.tiles[1].provider).toBe("birdeye");
    expect(roundTrip.tiles[1].showSwapMarkers).toBe(false);
    expect(roundTrip.tiles[1].interval).toBe("1w");
  });

  it("categorizes default and custom watchlist items cleanly across asset classes", () => {
    expect(DEFAULT_WATCHLIST_SECTIONS).toEqual([
      "Crypto",
      "Indices",
      "Stocks",
      "Commodities",
      "Forex",
    ]);
    expect(DEFAULT_WATCHLIST_ITEMS.length).toBeGreaterThanOrEqual(15);
    expect(inferWatchlistSection("hyperliquid", "BTC")).toBe("Crypto");
    expect(inferWatchlistSection("hyperliquid", "xyz:SP500")).toBe("Indices");
    expect(inferWatchlistSection("hyperliquid", "xyz:XYZ100")).toBe("Indices");
    expect(inferWatchlistSection("hyperliquid", "xyz:NVDA")).toBe("Stocks");
    expect(inferWatchlistSection("hyperliquid", "xyz:GOLD")).toBe(
      "Commodities",
    );
    expect(inferWatchlistSection("hyperliquid", "xyz:CL")).toBe("Commodities");
    expect(inferWatchlistSection("hyperliquid", "xyz:EUR")).toBe("Forex");
    expect(inferWatchlistSection("hyperliquid", "BTC", "Swing")).toBe("Swing");
  });

  it("formats sub-penny USD prices with subscripts, token age, and classifies multi-asset markets", () => {
    expect(formatSubscriptUsdPrice(0.000582)).toBe("$0.0₃582");
    expect(formatSubscriptUsdPrice(0.0000314)).toBe("$0.0₄314");
    expect(formatSubscriptUsdPrice(0.00183)).toBe("$0.00183");
    expect(formatSubscriptUsdPrice(218.45)).toBe("$218.450");
    expect(
      formatCompactTokenAge(1_700_000_000 - 86400 * 2, 1_700_000_000),
    ).toBe("2d");
    expect(
      formatCompactTokenAge(1_700_000_000 - 14 * 3600, 1_700_000_000),
    ).toBe("14h");

    expect(
      classifyHyperliquidMarketCategory({
        symbol: "xyz:SP500",
        base: "SP500",
        category: "tradfi",
        isHip3: true,
        assetClass: "tradfi",
      }),
    ).toBe("indices");
    expect(
      classifyHyperliquidMarketCategory({
        symbol: "xyz:GOLD",
        base: "GOLD",
        category: "tradfi",
        isHip3: true,
        assetClass: "tradfi",
      }),
    ).toBe("commodities");
    expect(
      classifyHyperliquidMarketCategory({
        symbol: "xyz:EUR",
        base: "EUR",
        category: "tradfi",
        isHip3: true,
        assetClass: "tradfi",
      }),
    ).toBe("forex");
    expect(
      classifyHyperliquidMarketCategory({
        symbol: "xyz:NVDA",
        base: "NVDA",
        category: "tradfi",
        isHip3: true,
        assetClass: "tradfi",
      }),
    ).toBe("stocks");
    expect(
      classifyHyperliquidMarketCategory({
        symbol: "BTC",
        base: "BTC",
        category: "crypto",
        isHip3: false,
        assetClass: "crypto_perp",
      }),
    ).toBe("crypto");

    expect(isReferenceOnlyVenue("lighter")).toBe(false);
    expect(isReferenceOnlyVenue("yahoo")).toBe(true);
    expect(isActiveTradeVenue("lighter")).toBe(true);
    expect(isActiveTradeVenue("lighter_testnet")).toBe(true);
    expect(venueDisplayName("lighter")).toBe("Lighter");
    expect(venueDisplayName("lighter_testnet")).toBe("Lighter");
    expect(venueDisplayName("yahoo")).toBe("Indices");
  });
});

it("partitions live and replay footprint reads by the exact decision clock", async () => {
  const calls: string[] = [];
  const client = {
    mode: "ready",
    request: async <T>(route: string) => {
      calls.push(route);
      return { bars: [] } as T;
    },
    streamGet: async () => {},
  };
  for (const to of [undefined, 1800000060, 1800000120, 1800000060]) {
    await fetchFootprint(client, "hyperliquid", "BTC", "1m", 24, undefined, {
      to,
      network: "testnet",
    });
  }
  expect(
    calls.map((r) => new URLSearchParams(r.split("?")[1]).get("to")),
  ).toEqual([null, "1800000060", "1800000120"]);
  expect(calls.every((r) => r.includes("network=testnet"))).toBe(true);
});

it("shares concurrent candle reads per route and detaches panes independently", async () => {
  const requests: { route: string; signal?: AbortSignal }[] = [];
  const client = {
    mode: "ready",
    request: async <T>(
      route: string,
      _method?: string,
      _body?: unknown,
      signal?: AbortSignal,
    ) => {
      requests.push({ route, signal });
      return { candles: [{ time: 120, close: 42 }] } as T;
    },
    streamGet: async () => {},
  };
  const read = (signal?: AbortSignal, to?: number) =>
    fetchCandles(client, "hyperliquid", "BTC", "1m", "standard", 300, signal, {
      to,
    });
  const pane = new AbortController();
  const one = read(pane.signal).catch((err) => err.name);
  const two = read();
  const history = read(undefined, 180);
  const copy = read(undefined, 180);
  pane.abort();
  const [left, right, a, b] = await Promise.all([one, two, history, copy]);
  expect(requests).toHaveLength(2);
  expect(requests[0].signal?.aborted).toBe(false);
  expect(left).toBe("AbortError");
  expect(right.candles[0].close).toBe(42);
  expect(a.candles).toEqual(b.candles);
  await read();
  expect(requests).toHaveLength(3);
});

it("never turns an invalid history cutoff into a current candle request", async () => {
  const calls: string[] = [];
  const client = {
    mode: "ready",
    request: async <T>(route: string) => {
      calls.push(route);
      return {} as T;
    },
    streamGet: async () => {},
  };
  for (const to of [0, -1, NaN, Infinity, 0.1]) {
    await expect(
      fetchCandles(
        client,
        "hyperliquid",
        "BTC",
        "1m",
        "standard",
        300,
        undefined,
        { to },
      ),
    ).rejects.toThrow();
  }
  expect(calls).toHaveLength(0);
});

describe("3.10 shared chart recorder", () => {
  it("does not reuse another connection's recorder state", async () => {
    const { fetchRecorderStatus } =
      await import("./components/trade/useChartRecording");
    const fake = (trackedSymbols: number) => ({
      mode: "ready",
      streamGet: async () => {},
      request: async <T>() => ({ trackedSymbols }) as T,
    });
    const a = fake(1),
      b = fake(2);
    expect((await fetchRecorderStatus(a)).trackedSymbols).toBe(1);
    expect((await fetchRecorderStatus(b)).trackedSymbols).toBe(2);
  });
  it("serializes target changes, preserves other panels and recovers after a lost reply", async () => {
    const { setRecordingTarget, fetchRecorderStatus } =
      await import("./components/trade/useChartRecording");
    const empty = await fetchRecorderStatus({
      mode: "offline",
      request: async () => {
        throw Error();
      },
      streamGet: async () => {},
    });
    let status = empty,
      writes = 0,
      lose = false;
    const client = {
      mode: "ready",
      streamGet: async () => {},
      request: async <T>(route: string, method?: string, body?: unknown) => {
        if (method === "PUT") {
          expect(route).toBe("market/recorder/config");
          writes++;
          status = { ...status, config: body as typeof status.config };
          if (lose) {
            lose = false;
            throw Error("lost reply");
          }
        }
        return status as T;
      },
    };
    const btc = { venue: "hyperliquid", symbol: "BTC" };
    const eth = { venue: "hyperliquid", symbol: "ETH" };
    await Promise.all([
      setRecordingTarget(client, btc, true),
      setRecordingTarget(client, eth, true),
    ]);
    expect(status.config.symbols).toEqual([btc, eth]);
    lose = true;
    await expect(setRecordingTarget(client, btc, false)).rejects.toThrow(
      "lost reply",
    );
    await setRecordingTarget(client, btc, false);
    expect(writes).toBe(3);
    expect((await fetchRecorderStatus(client)).config.symbols).toEqual([eth]);
  });
});

it("shares concurrent pool reads only within one client and invalidates on provider changes", async () => {
  const { fetchSolanaPools, clearInstrumentsCache } =
    await import("./market-data");
  let calls = 0;
  const make = () => ({
    mode: "ready",
    streamGet: async () => {},
    request: async <T>() => ({ pools: [{ address: String(++calls) }] }) as T,
  });
  const a = make(),
    b = make();
  const read = (c: typeof a) => fetchSolanaPools(c, "sameMint");
  const values = await Promise.all([read(a), read(a)]);
  expect(values[0]).toEqual(values[1]);
  expect((await read(b))[0].address).toBe("2");
  clearInstrumentsCache();
  expect((await read(a))[0].address).toBe("3");
});
