import { describe, expect, it } from "vitest";
import type { Candle } from "../../market-data";
import {
  analyzeChartContext,
  buildChartCopilotPrompt,
  buildRangeChartContext,
} from "./chart-copilot";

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

  it("builds bounded range-aware hidden telemetry with active indicators, layers, news & positions", () => {
    const rangeStart = UPTREND_BARS[8].time;
    const rangeEnd = UPTREND_BARS[18].time;
    const packet = buildRangeChartContext({
      venue: "hyperliquid",
      symbol: "BTC",
      interval: "1h",
      candles: UPTREND_BARS,
      aiRange: { startTime: rangeStart, endTime: rangeEnd },
      markPrice: 158.5,
      activeIndicatorNames: ["EMA 21", "RSI 14"],
      scriptTimes: UPTREND_BARS.map((c) => c.time),
      scriptPlots: [
        {
          name: "EMA 21",
          tone: "accent",
          pane: "overlay",
          values: UPTREND_BARS.map((c) => c.close - 1),
        },
      ],
      scriptSignals: [
        {
          kind: "buy",
          bars: UPTREND_BARS.map((_, i) => i === 12),
        },
      ],
      volumeProfileMode: "visible",
      showSmcStructure: true,
      eventPins: [
        {
          eventId: "ev1",
          time: UPTREND_BARS[10].time,
          label: "CPI",
          title: "US CPI prints cooler than expected",
          sourceName: "MacroWire",
          urgency: 3,
          sentiment: "bullish",
        },
      ],
      calendarEvents: [
        {
          id: "cal1",
          time: UPTREND_BARS[11].time,
          shortLabel: "CPI",
          title: "US CPI YoY",
          country: "US",
          category: "inflation",
          impact: "high",
          forecast: "2.8%",
          previous: "2.9%",
        },
      ],
      livePositionSummary: "LONG 0.05 BTC @ 125.00 (+$1.67)",
    });

    expect(packet.hasRange).toBe(true);
    expect(packet.barCount).toBe(11);
    expect(packet.indicatorCount).toBeGreaterThanOrEqual(2);
    expect(packet.layerCount).toBe(2);
    expect(packet.eventCount).toBe(2);
    expect(packet.badgeLabel).toContain("BTC 1h");
    expect(packet.hiddenContext).toContain("Selected Range:");
    expect(packet.hiddenContext).toContain("EMA 21: start=");
    expect(packet.hiddenContext).toContain("Strategy Signals in Scope: BUY @");
    expect(packet.hiddenContext).toContain("Layer [Volume Profile]: POC");
    expect(packet.hiddenContext).toContain(
      "US CPI prints cooler than expected",
    );
    expect(packet.hiddenContext).toContain("US CPI YoY");
    expect(packet.hiddenContext).toContain("LONG 0.05 BTC");
    expect(packet.hiddenContext.length).toBeLessThanOrEqual(10_000);
  });
});

it("shares only reviewed chart bars and challenges the thesis", () => {
  const packet = buildRangeChartContext({
    venue: "hyperliquid",
    symbol: "BTC",
    interval: "1h",
    candles: UPTREND_BARS,
    aiRange: {
      startTime: UPTREND_BARS[3].time,
      endTime: UPTREND_BARS[10].time,
    },
    livePositionSummary: "PRIVATE",
    activeIndicatorNames: ["PRIVATE"],
  });
  expect(packet.chartOnly).toContain("Sampled Bars");
  expect(packet.chartOnly).not.toContain("PRIVATE");
});
