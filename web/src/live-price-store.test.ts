import { describe, expect, it, beforeEach } from "vitest";
import { buildLivePriceKey, livePriceStore } from "./live-price-store";
import {
  computeAnchoredVWAP,
  createAnchoredVWAPState,
  stepAnchoredVWAP,
} from "./components/trade/drawing-tools";
import { fetchAllMids, type Candle, type Instrument } from "./market-data";

describe("LivePriceStore", () => {
  beforeEach(() => {
    livePriceStore.reset();
  });

  it("resolves Hyperliquid symbol variants, HIP-3 prefixes, k-prefixed assets, @spot coinIds, and case-sensitive Solana mints", () => {
    expect(buildLivePriceKey("hyperliquid", "BTC-USDC")).toBe(
      "hyperliquid|BTC",
    );
    expect(buildLivePriceKey("hyperliquid", "BTC-PERP")).toBe(
      "hyperliquid|BTC",
    );
    expect(buildLivePriceKey("hyperliquid", "btc")).toBe("hyperliquid|BTC");
    expect(buildLivePriceKey("hyperliquid", "xyz:XYZ100-USDC")).toBe(
      "hyperliquid|xyz:XYZ100",
    );
    expect(buildLivePriceKey("hyperliquid", "kPEPE-USDC")).toBe(
      "hyperliquid|kPEPE",
    );
    expect(buildLivePriceKey("hyperliquid", "@107")).toBe("hyperliquid|@107");

    // Solana Base58 mints remain case-sensitive.
    const mintA = "So11111111111111111111111111111111111111112";
    const mintB = "so11111111111111111111111111111111111111112";
    expect(buildLivePriceKey("solana", mintA)).toBe(`solana|${mintA}`);
    expect(buildLivePriceKey("solana", mintB)).toBe(`solana|${mintB}`);
    expect(buildLivePriceKey("solana", mintA)).not.toBe(
      buildLivePriceKey("solana", mintB),
    );

    const spotInst: Instrument = {
      venue: "hyperliquid",
      symbol: "HYPE/USDC",
      coinId: "@107",
      base: "HYPE",
      quote: "USDC",
      assetClass: "spot",
      isSpot: true,
      markPrice: 20,
      prevDayPrice: 18,
      updatedAt: Date.now(),
    };
    livePriceStore.seedInstruments([spotInst], "mainnet");
    livePriceStore.applyAllMids(
      "hyperliquid",
      { "@107": 22.5 },
      Date.now(),
      "mainnet",
    );

    expect(livePriceStore.getPrice("hyperliquid", "HYPE/USDC")).toBe(22.5);
    expect(livePriceStore.getPrice("hyperliquid", "@107")).toBe(22.5);
    expect(
      livePriceStore.getPrice("hyperliquid", "HYPE/USDC", { coinId: "@107" }),
    ).toBe(22.5);
  });

  it("isolates mainnet and testnet Hyperliquid prices", () => {
    livePriceStore.applyAllMids(
      "hyperliquid",
      { BTC: 95000 },
      Date.now(),
      "mainnet",
    );
    livePriceStore.applyAllMids(
      "hyperliquid",
      { BTC: 42000 },
      Date.now(),
      "testnet",
    );

    expect(
      livePriceStore.getPrice("hyperliquid", "BTC", { network: "mainnet" }),
    ).toBe(95000);
    expect(
      livePriceStore.getPrice("hyperliquid", "BTC", { network: "testnet" }),
    ).toBe(42000);
  });

  it("keeps Binance Perp (-PERP) and Spot keys isolated in LivePriceStore", () => {
    livePriceStore.applyAllMids(
      "binance",
      { "BTCUSDT-PERP": 84120.5, BTCUSDT: 84100.0 },
      Date.now(),
    );
    expect(livePriceStore.getPrice("binance", "BTCUSDT-PERP")).toBe(84120.5);
    expect(livePriceStore.getPrice("binance", "BTCUSDT")).toBe(84100.0);
  });

  it("recomputes 24h change percentage live from prevDayPrice and protects newer WS ticks from older REST seeds", () => {
    const t0 = Date.now();
    livePriceStore.updatePrice("hyperliquid", "BTC", 105, {
      source: "mids",
      updatedAt: t0,
    });

    // REST seed arrives 1s later with stale price 100, but carries prevDayPrice=100 & OI.
    livePriceStore.seedInstruments(
      [
        {
          venue: "hyperliquid",
          symbol: "BTC",
          base: "BTC",
          quote: "USDC",
          assetClass: "perp",
          markPrice: 100,
          prevDayPrice: 100,
          openInterestUsd: 1_500_000_000,
          fundingRate: 0.0001,
          updatedAt: t0,
        },
      ],
      "mainnet",
    );

    const entry = livePriceStore.getEntry("hyperliquid", "BTC");
    expect(entry?.price).toBe(105);
    expect(entry?.prevDayPrice).toBe(100);
    expect(entry?.change24hPct).toBeCloseTo(5, 6);
    expect(entry?.openInterestUsd).toBe(1_500_000_000);

    // Live tick moves price to 110 -> 24h % updates to +10%.
    livePriceStore.updatePrice("hyperliquid", "BTC", 110, {
      source: "mids",
      updatedAt: t0 + 2000,
    });
    expect(
      livePriceStore.getEntry("hyperliquid", "BTC")?.change24hPct,
    ).toBeCloseTo(10, 6);
  });

  it("keeps newer streamed prices when a delayed HTTP response fills other symbols", async () => {
    const venue = "hyperliquid";
    const client = {
      mode: "ready",
      streamGet: async () => {},
      request: async <T>() => {
        livePriceStore.applyAllMids(venue, { BTC: 110 }, 3000);
        return {
          venue,
          full: false,
          mids: { BTC: 99, ETH: 55 },
          timestamp: 2000,
        } as T;
      },
    };
    await fetchAllMids(client, { venue, force: true });
    expect(livePriceStore.getPrice(venue, "ETH")).toBe(55);
    expect(livePriceStore.getPrice(venue, "BTC-PERP")).toBe(110);
  });

  it("rejects a mainnet snapshot on a Testnet request without populating either cache", async () => {
    const client = {
      mode: "ready",
      streamGet: async () => {},
      request: async <T>() =>
        ({ venue: "lighter", mids: { BTC: 99 }, timestamp: 3000 }) as T,
    };
    await expect(
      fetchAllMids(client, {
        venue: "lighter",
        network: "testnet",
        force: true,
      }),
    ).rejects.toThrow(/venue/i);
    for (const network of ["testnet", "mainnet"] as const) {
      expect(
        livePriceStore.getEntry("lighter", "BTC", { network }),
      ).toBeUndefined();
    }
  });

  it("remembers an unchanged mid without a redraw and accepts a new epoch after reset", () => {
    const venue = "lighter";
    let draws = 0;
    const off = livePriceStore.subscribeKey(venue, "BTC", () => draws++);
    livePriceStore.applyAllMids(venue, { BTC: 110 }, 1000);
    livePriceStore.applyAllMids(venue, { BTC: 110 }, 3000);
    livePriceStore.applyAllMids(venue, { "BTC-PERP": 99 }, 2000);
    livePriceStore.applyAllMids(venue, { BTC: 33 }, 2000, "testnet");
    expect(livePriceStore.getPrice(venue, "BTC", { network: "testnet" })).toBe(
      33,
    );
    expect(draws).toBe(1);
    expect(livePriceStore.getPrice(venue, "BTC")).toBe(110);
    off();
    livePriceStore.reset();
    livePriceStore.applyAllMids(venue, { BTC: 97 }, 1500);
    expect(livePriceStore.getPrice(venue, "BTC")).toBe(97);
  });

  it("rejects invalid mid timestamps without blocking later valid observations", () => {
    for (const timestamp of [0, -1, NaN, Infinity, 1.5]) {
      livePriceStore.applyAllMids("binance", { BTCUSDT: 999 }, timestamp);
    }
    expect(livePriceStore.getPrice("binance", "BTCUSDT")).toBe(0);
    livePriceStore.applyAllMids("binance", { BTCUSDT: 105 }, 5000);
    expect(livePriceStore.getPrice("binance", "BTCUSDT")).toBe(105);
  });

  it("notifies only listeners subscribed to the updated symbol", () => {
    let btcHits = 0;
    let ethHits = 0;
    const unsubBtc = livePriceStore.subscribeKey("hyperliquid", "BTC", () => {
      btcHits += 1;
    });
    const unsubEth = livePriceStore.subscribeKey("hyperliquid", "ETH", () => {
      ethHits += 1;
    });

    livePriceStore.applyAllMids(
      "hyperliquid",
      { BTC: 91234 },
      Date.now(),
      "mainnet",
    );
    expect(btcHits).toBe(1);
    expect(ethHits).toBe(0);

    // Repeating exact same value should be a no-op.
    livePriceStore.applyAllMids(
      "hyperliquid",
      { BTC: 91234 },
      Date.now(),
      "mainnet",
    );
    expect(btcHits).toBe(1);

    unsubBtc();
    unsubEth();
  });
});

describe("Incremental Anchored VWAP parity", () => {
  it("matches full computeAnchoredVWAP across new bars, in-bar ticks, and 0->positive volume transitions", () => {
    const initial: Candle[] = [
      { time: 100, open: 10, high: 12, low: 9, close: 11, volume: 5 },
      { time: 200, open: 11, high: 14, low: 10, close: 13, volume: 0 }, // zero-vol bar
      { time: 300, open: 13, high: 15, low: 12, close: 14, volume: 10 },
      { time: 400, open: 14, high: 16, low: 13, close: 15, volume: 0 }, // starts zero-vol
    ];

    const anchorTime = 200;
    const state = createAnchoredVWAPState(initial, anchorTime);
    const baseline = computeAnchoredVWAP(initial, anchorTime);
    expect(state.points).toHaveLength(baseline.length);
    for (let i = 0; i < baseline.length; i++) {
      expect(state.points[i].time).toBe(baseline[i].time);
      expect(state.points[i].value).toBeCloseTo(baseline[i].value, 10);
    }

    // In-bar tick on bar 400 transitions volume from 0 -> 8.
    const bar400Updated: Candle = {
      time: 400,
      open: 14,
      high: 18,
      low: 13,
      close: 17,
      volume: 8,
    };
    const pt1 = stepAnchoredVWAP(state, bar400Updated);
    const candlesAfter1 = [...initial.slice(0, 3), bar400Updated];
    const expected1 = computeAnchoredVWAP(candlesAfter1, anchorTime);
    expect(pt1?.value).toBeCloseTo(expected1[expected1.length - 1].value, 10);

    // Second in-bar tick on bar 400 updates volume 8 -> 12 & close 17 -> 16.
    const bar400Tick2: Candle = {
      time: 400,
      open: 14,
      high: 18,
      low: 13,
      close: 16,
      volume: 12,
    };
    const pt2 = stepAnchoredVWAP(state, bar400Tick2);
    const candlesAfter2 = [...initial.slice(0, 3), bar400Tick2];
    const expected2 = computeAnchoredVWAP(candlesAfter2, anchorTime);
    expect(pt2?.value).toBeCloseTo(expected2[expected2.length - 1].value, 10);

    // New bar 500 appended.
    const bar500: Candle = {
      time: 500,
      open: 16,
      high: 20,
      low: 15,
      close: 19,
      volume: 20,
    };
    const pt3 = stepAnchoredVWAP(state, bar500);
    const candlesAfter3 = [...candlesAfter2, bar500];
    const expected3 = computeAnchoredVWAP(candlesAfter3, anchorTime);
    expect(pt3?.value).toBeCloseTo(expected3[expected3.length - 1].value, 10);
    expect(state.points).toHaveLength(expected3.length);
  });
});
