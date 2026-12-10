import { describe, expect, it, vi } from "vitest";
import { updateDataPlugin } from "./data-plugins";
import {
  CandleSeriesCache,
  effectiveHyperliquidTileCoinId,
  formatCompactMarketCap,
  matchInstrumentSymbol,
  mergeCandlesAscending,
  scaleCandleByFactor,
  SOL_NATIVE_MINT,
  type CandleSeries,
} from "./market-data";
import {
  closeHyperliquidPosition,
  confirmHyperliquidOrder,
  modifyHyperliquidOrder,
  prepareHyperliquidOrder,
  reverseHyperliquidPosition,
  updateHyperliquidLeverage,
  type CoreRequestOnly,
} from "./wallets";

describe("trade chart helpers and Phase 1B client contracts", () => {
  it("matches Hyperliquid and Solana instrument symbols accurately", () => {
    expect(matchInstrumentSymbol("hyperliquid", "BTC", "BTC-PERP")).toBe(true);
    expect(matchInstrumentSymbol("hyperliquid", "BTC-USD", "btc")).toBe(true);
    expect(matchInstrumentSymbol("hyperliquid", "BTC-USDC", "BTC")).toBe(true);
    expect(matchInstrumentSymbol("hyperliquid", "kPEPE", "kpepe")).toBe(true);
    expect(
      matchInstrumentSymbol("hyperliquid", "HYPE/USDC", "@107", "@107"),
    ).toBe(true);
    expect(
      matchInstrumentSymbol(
        "hyperliquid",
        "xyz:XYZ100",
        "xyz:ANT",
        undefined,
        "xyz:ANT",
      ),
    ).toBe(false);
    expect(
      matchInstrumentSymbol(
        "hyperliquid",
        "xyz:XYZ100",
        "xyz:XYZ100",
        undefined,
        "xyz:XYZ100",
      ),
    ).toBe(true);
    expect(matchInstrumentSymbol("hyperliquid", "BTC", "ETH")).toBe(false);

    // Guard against poisoned stale coinId carried over from a previous symbol.
    expect(
      effectiveHyperliquidTileCoinId({
        venue: "hyperliquid",
        symbol: "xyz:XYZ100",
        coinId: "xyz:ANT",
      }),
    ).toBeUndefined();
    expect(
      effectiveHyperliquidTileCoinId({
        venue: "hyperliquid",
        symbol: "xyz:XYZ100",
        coinId: "xyz:XYZ100",
      }),
    ).toBe("xyz:XYZ100");
    expect(
      effectiveHyperliquidTileCoinId({
        venue: "hyperliquid",
        symbol: "HYPE/USDC",
        coinId: "@107",
      }),
    ).toBe("@107");

    expect(matchInstrumentSymbol("solana", "SOL", SOL_NATIVE_MINT)).toBe(true);
    const mint = "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263";
    expect(matchInstrumentSymbol("solana", mint, mint)).toBe(true);
    expect(matchInstrumentSymbol("solana", mint, mint.toLowerCase())).toBe(
      false,
    );
  });

  it("evicts LRU entries, respects soft/stale TTLs, scales MCap bars, and merges history ascending", () => {
    const cache = new CandleSeriesCache(2, 1000, 5000);
    const makeSeries = (symbol: string): CandleSeries => ({
      venue: "hyperliquid",
      symbol,
      interval: "1h",
      style: "standard",
      candles: [{ time: 100, open: 1, high: 2, low: 1, close: 2, volume: 10 }],
      source: "live",
      updatedAt: 100,
    });

    cache.set("k1", makeSeries("BTC"), 1000);
    cache.set("k2", makeSeries("ETH"), 1000);
    // Touch k1 so k2 becomes oldest and gets evicted when k3 is added.
    expect(cache.get("k1", 1500)?.fresh).toBe(true);
    cache.set("k3", makeSeries("SOL"), 1500);
    expect(cache.get("k2", 1600)).toBeNull();
    expect(cache.get("k1", 2500)?.fresh).toBe(false); // past 1s soft TTL, within 5s stale TTL
    expect(cache.get("k1", 7000)).toBeNull(); // expired past 5s stale TTL

    const scaled = scaleCandleByFactor(
      {
        time: 200,
        open: 1.5,
        high: 2.0,
        low: 1.0,
        close: 1.8,
        volume: 500,
        trades: 12,
      },
      1_000_000,
    );
    expect(scaled).toEqual({
      time: 200,
      open: 1_500_000,
      high: 2_000_000,
      low: 1_000_000,
      close: 1_800_000,
      volume: 500,
      trades: 12,
    });
    expect(formatCompactMarketCap(1_250_000_000)).toBe("$1.25B");
    expect(formatCompactMarketCap(42_300_000)).toBe("$42.30M");
    expect(formatCompactMarketCap(812_500)).toBe("$812.5K");
    expect(formatCompactMarketCap(940)).toBe("$940");

    const merged = mergeCandlesAscending(
      [
        { time: 10, open: 1, high: 2, low: 1, close: 1.5, volume: 1 },
        { time: 20, open: 1.5, high: 2, low: 1, close: 1.6, volume: 1 },
      ],
      [
        { time: 20, open: 1.5, high: 2.5, low: 1, close: 2.1, volume: 3 },
        { time: 30, open: 2.1, high: 2.4, low: 2.0, close: 2.3, volume: 2 },
      ],
    );
    expect(merged.map((b) => b.time)).toEqual([10, 20, 30]);
    expect(merged[1].close).toBe(2.1);
  });

  it("forwards X-Fased-Step-Up headers for updateDataPlugin, closeHyperliquidPosition, and reverseHyperliquidPosition", async () => {
    const reqSpy = vi.fn().mockResolvedValue({ ok: true });
    const mockCore: CoreRequestOnly = { request: reqSpy };

    await updateDataPlugin(
      mockCore,
      "birdeye",
      { apiKey: "be-key-123", enabled: true },
      "step-tok-1",
    );
    expect(reqSpy).toHaveBeenLastCalledWith(
      "data-plugins/birdeye",
      "PUT",
      { apiKey: "be-key-123", enabled: true },
      undefined,
      { "X-Fased-Step-Up": "step-tok-1" },
    );

    await closeHyperliquidPosition(
      mockCore,
      "hl-1",
      { symbol: "BTC" },
      "step-tok-2",
    );
    expect(reqSpy).toHaveBeenLastCalledWith(
      "wallets/venues/hl-1/positions/close",
      "POST",
      { symbol: "BTC" },
      undefined,
      { "X-Fased-Step-Up": "step-tok-2" },
    );

    await reverseHyperliquidPosition(
      mockCore,
      "hl-1",
      { symbol: "ETH", slippageBps: 150 },
      "step-tok-3",
    );
    expect(reqSpy).toHaveBeenLastCalledWith(
      "wallets/venues/hl-1/positions/reverse",
      "POST",
      { symbol: "ETH", slippageBps: 150 },
      undefined,
      { "X-Fased-Step-Up": "step-tok-3" },
    );

    await updateHyperliquidLeverage(
      mockCore,
      "hl-1",
      {
        symbol: "BTC",
        leverage: 5,
        marginMode: "isolated",
        prepareId: "hlp_1",
      },
      "step-tok-4",
    );
    expect(reqSpy).toHaveBeenLastCalledWith(
      "wallets/venues/hl-1/leverage",
      "POST",
      {
        symbol: "BTC",
        leverage: 5,
        marginMode: "isolated",
        prepareId: "hlp_1",
      },
      undefined,
      { "X-Fased-Step-Up": "step-tok-4" },
    );

    await prepareHyperliquidOrder(mockCore, "hl-1", {
      symbol: "HYPE/USDC",
      side: "buy",
      quantity: 2,
      price: 26.4,
      orderType: "limit",
      leverage: 1,
    });
    expect(reqSpy).toHaveBeenLastCalledWith(
      "wallets/venues/hl-1/orders/prepare",
      "POST",
      {
        symbol: "HYPE/USDC",
        side: "buy",
        quantity: 2,
        price: 26.4,
        orderType: "limit",
        leverage: 1,
      },
    );

    await confirmHyperliquidOrder(mockCore, "hl-1", "hlp_ord_1", "step-tok-5");
    expect(reqSpy).toHaveBeenLastCalledWith(
      "wallets/venues/hl-1/orders/confirm",
      "POST",
      { prepareId: "hlp_ord_1" },
      undefined,
      { "X-Fased-Step-Up": "step-tok-5" },
    );

    await modifyHyperliquidOrder(
      mockCore,
      "hl-1",
      "88001",
      {
        symbol: "BTC",
        side: "buy",
        price: 95100,
        size: 0.02,
        leverage: 4,
        prepareId: "hlp_mod_1",
      },
      "step-tok-6",
    );
    expect(reqSpy).toHaveBeenLastCalledWith(
      "wallets/venues/hl-1/orders/88001/modify",
      "POST",
      {
        symbol: "BTC",
        side: "buy",
        price: 95100,
        size: 0.02,
        leverage: 4,
        prepareId: "hlp_mod_1",
      },
      undefined,
      { "X-Fased-Step-Up": "step-tok-6" },
    );
  });
});
