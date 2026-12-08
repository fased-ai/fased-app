import { describe, expect, it } from "vitest";
import type { Candle } from "../../market-data";
import {
  computeAnchoredVWAP,
  computeChannelLines,
  computeRiskRewardPlan,
  normalizeRiskRewardPoints,
} from "./drawing-tools";

const SAMPLE_CANDLES: Candle[] = [
  { time: 100, open: 10, high: 12, low: 9, close: 11, volume: 100 },
  { time: 200, open: 11, high: 15, low: 10, close: 14, volume: 200 },
  { time: 300, open: 14, high: 16, low: 13, close: 15, volume: 100 },
  { time: 400, open: 15, high: 18, low: 14, close: 17, volume: 0 },
];

describe("drawing-tools pure geometry & sizing", () => {
  it("computes strictly causal Anchored VWAP with zero-volume fallback", () => {
    const avwap = computeAnchoredVWAP(SAMPLE_CANDLES, 200);
    expect(avwap.length).toBe(3);
    expect(avwap[0].time).toBe(200);
    // Bar 200 typical = (15+10+14)/3 = 13.0
    expect(avwap[0].value).toBeCloseTo(13, 6);
    // Bar 300 typical = (16+13+15)/3 = 14.6667 -> (13*200 + 14.6667*100)/300
    expect(avwap[1].value).toBeCloseTo((13 * 200 + (44 / 3) * 100) / 300, 6);
    // Bar 400 has zero volume -> carries prior cumulative VWAP
    expect(avwap[2].value).toBeCloseTo(avwap[1].value, 6);

    const zeroVol = computeAnchoredVWAP(
      [{ time: 500, open: 10, high: 12, low: 8, close: 10, volume: 0 }],
      500,
    );
    expect(zeroVol).toEqual([{ time: 500, value: 10 }]);
  });

  it("computes parallel channel with explicit p3 or automatic deviation offset", () => {
    const chExplicit = computeChannelLines(
      SAMPLE_CANDLES,
      { time: 100, price: 10 },
      { time: 300, price: 14 },
      { time: 200, price: 16 },
    );
    expect(chExplicit.offset).toBeCloseTo(4, 6);
    expect(chExplicit.main[0]).toEqual({ time: 100, value: 10 });
    expect(chExplicit.parallel[0]).toEqual({ time: 100, value: 14 });
    // Projected onto bar 400
    expect(chExplicit.main[chExplicit.main.length - 1]).toEqual({
      time: 400,
      value: 16,
    });

    const chAuto = computeChannelLines(
      SAMPLE_CANDLES,
      { time: 100, price: 10 },
      { time: 300, price: 14 },
    );
    expect(chAuto.offset).toBeGreaterThan(0);
  });

  it("normalizes Long & Short R:R points and computes exact position size", () => {
    const longFromStop = normalizeRiskRewardPoints(
      "buy",
      { time: 100, price: 100 },
      { time: 200, price: 95 },
    );
    expect(longFromStop).toEqual({ entry: 100, stop: 95, target: 110 });

    const longExplicit = normalizeRiskRewardPoints(
      "buy",
      { time: 100, price: 100 },
      { time: 200, price: 95 },
      { time: 200, price: 120 },
    );
    expect(longExplicit).toEqual({ entry: 100, stop: 95, target: 120 });

    const shortFromStop = normalizeRiskRewardPoints(
      "sell",
      { time: 100, price: 100 },
      { time: 200, price: 105 },
    );
    expect(shortFromStop).toEqual({ entry: 100, stop: 105, target: 90 });

    const plan = computeRiskRewardPlan({
      side: "buy",
      entry: 100,
      stop: 95,
      target: 115,
      equityUsd: 10000,
      riskPct: 1,
    });
    expect(plan.riskUsd).toBeCloseTo(100, 6);
    expect(plan.quantity).toBeCloseTo(20, 6); // $100 / $5 stop = 20 units
    expect(plan.rrRatio).toBeCloseTo(3, 6);
    expect(plan.rewardUsd).toBeCloseTo(300, 6);
    expect(plan.notionalUsd).toBeCloseTo(2000, 6);

    const degenerate = computeRiskRewardPlan({
      side: "buy",
      entry: 100,
      stop: 100,
      target: 110,
      equityUsd: 10000,
      riskPct: 1,
    });
    expect(degenerate.quantity).toBe(0);
  });
});
