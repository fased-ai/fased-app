import { describe, expect, it } from "vitest";
import type { Candle } from "../../market-data";
import { analyzeChartContext, buildChartCopilotPrompt } from "./chart-copilot";

const UPTREND_BARS: Candle[] = Array.from({ length: 24 }, (_, idx) => {
  const base = 100 + idx * 2.5;
  return {
    time: 1_700_000_000 + idx * 3600,
    open: base - 0.5,
    high: base + 1.8,
    low: base - 1.2,
    close: base + 1.0,
    volume: 120 + idx * 10,
  };
});

const DOWNTREND_BARS: Candle[] = Array.from({ length: 24 }, (_, idx) => {
  const base = 160 - idx * 2.5;
  return {
    time: 1_700_000_000 + idx * 3600,
    open: base + 0.5,
    high: base + 1.2,
    low: base - 1.8,
    close: base - 1.0,
    volume: 120 + idx * 10,
  };
});

describe("chart-copilot", () => {
  it("detects bullish trend, VP levels, and 2.0R bracket plan", () => {
    const ctx = analyzeChartContext({
      venue: "hyperliquid",
      symbol: "BTC",
      interval: "1h",
      candles: UPTREND_BARS,
      drawings: [
        {
          id: "d1",
          kind: "hline",
          p1: { time: 1_700_000_000, price: 145 },
        },
      ],
      scriptSignals: [
        { kind: "buy", bars: [...Array(22).fill(false), true, false] },
      ],
    });

    expect(ctx.bias).toBe("bullish");
    expect(ctx.rsi14).toBeGreaterThan(65);
    expect(ctx.atr14).toBeGreaterThan(0);
    expect(ctx.vp).not.toBeNull();
    expect(ctx.levels.length).toBeGreaterThan(0);
    expect(ctx.latestSignal).toEqual({ kind: "buy", barsAgo: 1 });
    expect(ctx.suggestedPlan).not.toBeNull();
    expect(ctx.suggestedPlan!.side).toBe("buy");
    expect(ctx.suggestedPlan!.stop).toBeLessThan(ctx.suggestedPlan!.entry);
    expect(ctx.suggestedPlan!.target).toBeGreaterThan(ctx.suggestedPlan!.entry);
    expect(ctx.suggestedPlan!.rrRatio).toBeCloseTo(2, 1);

    const prompt = buildChartCopilotPrompt(ctx, "Where is invalidation?");
    expect(prompt).toContain("BTC (hyperliquid) · 1h");
    expect(prompt).toContain("RSI14");
    expect(prompt).toContain("Question: Where is invalidation?");
  });

  it("detects bearish trend and handles short 6-bar preview series", () => {
    const downCtx = analyzeChartContext({
      venue: "hyperliquid",
      symbol: "ETH",
      interval: "15m",
      candles: DOWNTREND_BARS,
    });
    expect(downCtx.bias).toBe("bearish");
    expect(downCtx.suggestedPlan?.side).toBe("sell");
    expect(downCtx.suggestedPlan!.target).toBeLessThan(
      downCtx.suggestedPlan!.entry,
    );
    expect(downCtx.suggestedPlan!.stop).toBeGreaterThan(
      downCtx.suggestedPlan!.entry,
    );

    const shortCtx = analyzeChartContext({
      venue: "hyperliquid",
      symbol: "BTC",
      interval: "1h",
      candles: UPTREND_BARS.slice(0, 6),
      replayActive: true,
    });
    expect(shortCtx.replayActive).toBe(true);
    expect(shortCtx.barCount).toBe(6);
    expect(Number.isFinite(shortCtx.rsi14)).toBe(true);
    expect(shortCtx.suggestedPlan).not.toBeNull();
  });
});
