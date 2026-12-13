import { describe, expect, it } from "vitest";
import {
  buildEquityPolyline,
  consumeTradeChartHandoff,
  formatCurrencyUSD,
  formatLessonCategory,
  formatPrice,
  formatRMultiple,
  formatScriptCategory,
  formatSignedPct,
  normalizeHistogramHeights,
  slugifyScriptId,
  stageTradeChartHandoff,
  TRADE_CHART_HANDOFF_KEY,
} from "./quantlab-desk";

describe("quantlab-desk helpers", () => {
  it("normalizes script IDs and formats values safely", () => {
    expect(slugifyScriptId("BTC EMA Cross v2!")).toBe("btc-ema-cross-v2");
    expect(slugifyScriptId("   ")).toBe("custom-script");

    expect(formatCurrencyUSD(100000)).toBe("$100,000.00");
    expect(formatCurrencyUSD(-425.5)).toBe("-$425.50");
    expect(formatCurrencyUSD(Number.NaN)).toBe("$0.00");

    expect(formatSignedPct(12.345)).toBe("+12.35%");
    expect(formatSignedPct(-3.1)).toBe("-3.10%");
    expect(formatSignedPct(Number.POSITIVE_INFINITY)).toBe("0.00%");

    expect(formatRMultiple(1.25)).toBe("+1.25R");
    expect(formatRMultiple(-1)).toBe("-1.00R");

    expect(formatPrice(94000.5)).toBe("94000.50");
    expect(formatPrice(12.3456)).toBe("12.3456");
    expect(formatPrice(0.0567891)).toBe("0.056789");
    expect(formatPrice(0.00001234)).toBe("0.00001234");
    expect(formatPrice(Number.NaN)).toBe("0.00");
  });

  it("formats script and lesson categories cleanly", () => {
    expect(formatScriptCategory("mean_reversion")).toBe("Mean reversion");
    expect(formatLessonCategory("skeptic")).toBe("Risk review");
  });

  it("computes histogram heights and SVG equity polyline coordinates safely", () => {
    expect(normalizeHistogramHeights([])).toEqual([]);
    expect(
      normalizeHistogramHeights([
        { from: 0, to: 1, count: 0 },
        { from: 1, to: 2, count: 0 },
      ]),
    ).toEqual([0, 0]);
    expect(
      normalizeHistogramHeights([
        { from: 0, to: 1, count: 5 },
        { from: 1, to: 2, count: 20 },
        { from: 2, to: 3, count: 10 },
      ]),
    ).toEqual([25, 100, 50]);

    expect(buildEquityPolyline([])).toBe("");
    expect(
      buildEquityPolyline(
        [{ time: 1, equity: 10000, drawdownPct: 0 }],
        200,
        80,
      ),
    ).toBe("0,40.0 200,40.0");
    expect(
      buildEquityPolyline(
        [
          { time: 1, equity: 10000, drawdownPct: 0 },
          { time: 2, equity: 11000, drawdownPct: 0 },
        ],
        200,
        80,
      ),
    ).toBe("0.0,74.0 200.0,6.0");
  });

  it("stages and consumes cross-page trade chart handoffs once", () => {
    const store = new Map<string, string>();
    const memStorage = {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => {
        store.set(k, v);
      },
      removeItem: (k: string) => {
        store.delete(k);
      },
    };

    stageTradeChartHandoff(
      {
        kind: "plot_script",
        venue: "hyperliquid",
        symbol: "BTC",
        interval: "1h",
        scriptId: "ema-rsi-trend",
      },
      memStorage,
    );
    expect(consumeTradeChartHandoff(memStorage)).toEqual({
      kind: "plot_script",
      venue: "hyperliquid",
      symbol: "BTC",
      interval: "1h",
      scriptId: "ema-rsi-trend",
    });
    expect(consumeTradeChartHandoff(memStorage)).toBeNull();

    stageTradeChartHandoff(
      {
        kind: "plot_backtest",
        venue: "hyperliquid",
        symbol: "ETH",
        interval: "15m",
        scriptId: "ui-ema-cross",
        scriptName: "UI EMA Cross",
        trades: [],
      },
      memStorage,
    );
    expect(consumeTradeChartHandoff(memStorage)).toMatchObject({
      kind: "plot_backtest",
      symbol: "ETH",
      scriptId: "ui-ema-cross",
      scriptName: "UI EMA Cross",
    });

    stageTradeChartHandoff(
      {
        kind: "replay_journal",
        venue: "solana",
        symbol: "SOL",
      },
      memStorage,
    );
    expect(consumeTradeChartHandoff(memStorage)).toEqual({
      kind: "replay_journal",
      venue: "solana",
      symbol: "SOL",
      entry: undefined,
    });

    stageTradeChartHandoff(
      {
        kind: "open_position",
        accountId: "venue:hl-1",
        venue: "hyperliquid",
        symbol: "BTC",
      },
      memStorage,
    );
    expect(consumeTradeChartHandoff(memStorage)).toEqual({
      kind: "open_position",
      accountId: "venue:hl-1",
      venue: "hyperliquid",
      symbol: "BTC",
    });

    stageTradeChartHandoff(
      {
        kind: "select_account",
        accountId: "venue:hl-1",
      },
      memStorage,
    );
    expect(consumeTradeChartHandoff(memStorage)).toEqual({
      kind: "select_account",
      accountId: "venue:hl-1",
    });

    stageTradeChartHandoff(
      {
        kind: "select_account",
        accountId: "venue:hl-1",
        vaultAddress: "0x1111111111111111111111111111111111111111",
      },
      memStorage,
    );
    expect(consumeTradeChartHandoff(memStorage)).toEqual({
      kind: "select_account",
      accountId: "venue:hl-1",
      vaultAddress: "0x1111111111111111111111111111111111111111",
    });

    stageTradeChartHandoff(
      {
        kind: "prefill_idea",
        venue: "lighter",
        symbol: "ETH",
        side: "sell",
        entryPrice: 3200,
        stopPrice: 3320,
        targetPrice: 2850,
        timeframe: "4h",
        title: "ETH rejection",
      },
      memStorage,
    );
    expect(consumeTradeChartHandoff(memStorage)).toEqual({
      kind: "prefill_idea",
      venue: "lighter",
      symbol: "ETH",
      side: "sell",
      entryPrice: 3200,
      stopPrice: 3320,
      targetPrice: 2850,
      timeframe: "4h",
      title: "ETH rejection",
    });

    memStorage.setItem(TRADE_CHART_HANDOFF_KEY, "{bad-json");
    expect(consumeTradeChartHandoff(memStorage)).toBeNull();
  });
});
