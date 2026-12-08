import { describe, expect, it } from "vitest";
import type { Candle } from "../../market-data";
import {
  computeReplayStats,
  createReplaySimState,
  defaultReplayStartIndex,
  executeReplayTrade,
  flattenReplayPosition,
  replayIntervalMs,
  sliceReplayCandles,
  sliceReplayScriptData,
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
});
