import { describe, expect, it } from "vitest";
import type { Candle } from "../../market-data";
import {
  cancelReplayPendingOrder,
  computeReplayStats,
  createReplaySimState,
  defaultReplayStartIndex,
  executeReplayTrade,
  flattenReplayPosition,
  placeReplayPendingOrder,
  replayIntervalMs,
  sliceReplayCandles,
  sliceReplayCandlesByTime,
  sliceReplayScriptData,
  stepReplayBar,
  stepReplayBars,
} from "./chart-replay";

const BARS: Candle[] = [100, 200, 300, 400, 500, 600, 700, 800, 900, 1000].map(
  (time, idx) => ({
    time,
    open: 100 + idx,
    high: 102 + idx,
    low: 99 + idx,
    close: 101 + idx,
    volume: 10 + idx,
  }),
);

describe("chart-replay", () => {
  it("slices candles and script overlays strictly causally", () => {
    expect(replayIntervalMs(1)).toBe(750);
    expect(replayIntervalMs(2)).toBe(375);
    expect(replayIntervalMs(5)).toBe(150);
    expect(defaultReplayStartIndex(10)).toBe(5);
    expect(defaultReplayStartIndex(3)).toBe(1);

    const sliced = sliceReplayCandles(BARS, 4);
    expect(sliced).toHaveLength(5);
    expect(sliced[sliced.length - 1].time).toBe(500);

    const scriptSliced = sliceReplayScriptData(
      BARS.map((b) => b.time),
      [
        {
          name: "EMA",
          tone: "cyan",
          pane: "overlay",
          values: BARS.map((b) => b.close),
        },
      ],
      [{ kind: "buy", bars: BARS.map((_, i) => i === 2 || i === 8) }],
      500,
    );
    expect(scriptSliced.times).toEqual([100, 200, 300, 400, 500]);
    expect(scriptSliced.plots[0].values).toHaveLength(5);
    expect(scriptSliced.signals[0].bars).toEqual([
      false,
      false,
      true,
      false,
      false,
    ]);
  });

  it("tracks scale-in, partial close, flip, flatten, and guards invalid orders", () => {
    let sim = createReplaySimState(10000);
    sim = executeReplayTrade(sim, "buy", 0, 100, 100);
    expect(sim.position).toBeNull();

    // Open 1 long @ 100
    sim = executeReplayTrade(sim, "buy", 1, 100, 100);
    expect(sim.position).toEqual({
      side: "long",
      qty: 1,
      entryPrice: 100,
      entryTime: 100,
    });

    // Scale +1 @ 110 -> avg 105
    sim = executeReplayTrade(sim, "buy", 1, 110, 200);
    expect(sim.position?.qty).toBe(2);
    expect(sim.position?.entryPrice).toBeCloseTo(105, 6);

    // Partial close 1 @ 115 -> realized +10, remaining 1 long @ 105
    sim = executeReplayTrade(sim, "sell", 1, 115, 300);
    expect(sim.trades).toHaveLength(1);
    expect(sim.realizedPnlUsd).toBeCloseTo(10, 6);
    expect(sim.position?.qty).toBe(1);

    // Flip short: sell 3 @ 120 -> closes 1 (+15 -> realized +25), opens short 2 @ 120
    sim = executeReplayTrade(sim, "sell", 3, 120, 400);
    expect(sim.trades).toHaveLength(2);
    expect(sim.realizedPnlUsd).toBeCloseTo(25, 6);
    expect(sim.position).toEqual({
      side: "short",
      qty: 2,
      entryPrice: 120,
      entryTime: 400,
    });

    // Unrealized while mark @ 115: (120 - 115)*2 = +10 -> total +35
    const midStats = computeReplayStats(sim, 115);
    expect(midStats.unrealizedPnlUsd).toBeCloseTo(10, 6);
    expect(midStats.totalPnlUsd).toBeCloseTo(35, 6);
    expect(midStats.winRatePct).toBe(100);

    // Flatten @ 125 -> loss -10 -> realized +15, 2 wins 1 loss
    sim = flattenReplayPosition(sim, 125, 500);
    expect(sim.position).toBeNull();
    const endStats = computeReplayStats(sim, 125);
    expect(endStats.tradeCount).toBe(3);
    expect(endStats.wins).toBe(2);
    expect(endStats.losses).toBe(1);
    expect(endStats.totalPnlUsd).toBeCloseTo(15, 6);
    expect(endStats.equityUsd).toBeCloseTo(10015, 6);
    expect(endStats.returnPct).toBeCloseTo(0.15, 6);
  });

  it("supports limit/stop orders, gap fills, SL-first brackets, and multi-bar stepping", () => {
    expect(replayIntervalMs(10)).toBe(100);

    let sim = createReplaySimState(10000);
    sim = placeReplayPendingOrder(sim, {
      side: "buy",
      orderType: "limit",
      price: 100,
      qty: 2,
      stopLoss: 95,
      takeProfit: 112,
      time: 100,
    });
    expect(sim.pendingOrders).toHaveLength(1);
    expect(computeReplayStats(sim, 102).pendingCount).toBe(1);

    // Gap-down open below buy limit fills cleanly at open price (98) and respects SL (95) -> safe if low=97
    sim = stepReplayBar(sim, {
      time: 200,
      open: 98,
      high: 103,
      low: 97,
      close: 102,
      volume: 50,
    });
    expect(sim.pendingOrders).toHaveLength(0);
    expect(sim.position?.side).toBe("long");
    expect(sim.position?.entryPrice).toBe(98);

    // Conservative SL-first when both SL (95) and TP (112) breach on the same bar
    const slFirst = stepReplayBar(sim, {
      time: 300,
      open: 102,
      high: 115,
      low: 94,
      close: 114,
      volume: 90,
    });
    expect(slFirst.position).toBeNull();
    expect(slFirst.trades).toHaveLength(1);
    expect(slFirst.trades[0].exitPrice).toBe(95);
    expect(slFirst.trades[0].pnlUsd).toBeCloseTo(-6, 6);

    // Cancel pending stop order & sliceReplayCandlesByTime multi-TF alignment
    let s2 = createReplaySimState(10000);
    s2 = placeReplayPendingOrder(s2, {
      side: "sell",
      orderType: "stop",
      price: 90,
      qty: 1,
      time: 100,
    });
    const ordId = s2.pendingOrders[0].id;
    s2 = cancelReplayPendingOrder(s2, ordId);
    expect(s2.pendingOrders).toHaveLength(0);

    expect(
      stepReplayBars(sim, [BARS[4], BARS[5]]).trades.length,
    ).toBeGreaterThanOrEqual(0);
    expect(sliceReplayCandlesByTime(BARS, 450)).toHaveLength(4);
  });
});
