import { describe, expect, it } from "vitest";
import type { FootprintBar } from "../../market-data";
import { aggregateFootprintBars } from "./footprint-analytics";

describe("footprint-analytics", () => {
  const sampleBar: FootprintBar = {
    time: 1795200000,
    open: 100,
    high: 105,
    low: 100,
    close: 104,
    volume: 67,
    delta: 47,
    cvd: 47,
    vpoc: 102,
    vah: 104,
    val: 101,
    levels: [
      { price: 101, bidVol: 4, askVol: 2, delta: -2, totalVol: 6 },
      { price: 102, bidVol: 3, askVol: 18, delta: 15, totalVol: 21 },
      { price: 103, bidVol: 2, askVol: 15, delta: 13, totalVol: 17 },
      { price: 104, bidVol: 1, askVol: 12, delta: 11, totalVol: 13 },
    ],
  };

  it("detects 300%+ diagonal imbalances, >=3 stacked zones, and unfinished auctions", () => {
    const out = aggregateFootprintBars([sampleBar], 1, 1, 3);
    expect(out).toHaveLength(1);
    const b = out[0];
    expect(b.levels[1].buyImbalance).toBe(true); // 18 >= 3 * 4
    expect(b.levels[2].buyImbalance).toBe(true); // 15 >= 3 * 3
    expect(b.levels[3].buyImbalance).toBe(true); // 12 >= 3 * 2
    expect(b.stackedImbalances).toHaveLength(1);
    expect(b.stackedImbalances?.[0].side).toBe("buy");
    expect(b.stackedImbalances?.[0].count).toBe(3);
    expect(b.unfinishedLow).toBe(true);
    expect(b.unfinishedHigh).toBe(true);
  });

  it("re-aggregates levels at 2x/5x tick multipliers while conserving volume & delta", () => {
    const agg = aggregateFootprintBars([sampleBar], 1, 2, 3);
    expect(agg).toHaveLength(1);
    const b = agg[0];
    expect(b.levels.length).toBeLessThan(sampleBar.levels.length);
    const sumVol = b.levels.reduce((acc, lv) => acc + lv.totalVol, 0);
    const sumDelta = b.levels.reduce((acc, lv) => acc + lv.delta, 0);
    expect(sumVol).toBe(57);
    expect(sumDelta).toBe(37);
    expect(b.vpoc).toBeGreaterThanOrEqual(102);
  });
});
