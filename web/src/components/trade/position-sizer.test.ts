import { describe, expect, it } from "vitest";
import { computeRiskPositionSize, scaledOrderLots } from "./position-sizer";

describe("computeRiskPositionSize", () => {
  it("sizes a Long position cleanly from Risk % and floors to szDecimals", () => {
    const res = computeRiskPositionSize({
      equityUsd: 10000,
      side: "buy",
      riskMode: "pct",
      riskPct: 1, // $100 risk
      riskUsd: 0,
      entryPrice: 100,
      stopLossPrice: 95, // $5 stop distance => 20 units
      takeProfitPrice: 115, // $15 reward => 3R
      leverage: 5,
      marginMode: "isolated",
      szDecimals: 2,
      maxOrderUsd: 5000,
    });
    expect(res.valid).toBe(true);
    expect(res.positionBaseQty).toBe(20);
    expect(res.positionNotionalUsd).toBe(2000);
    expect(res.requiredMarginUsd).toBe(400);
    expect(res.riskUsd).toBeCloseTo(100, 4);
    expect(res.stopDistancePct).toBeCloseTo(5, 4);
    expect(res.rrRatio).toBeCloseTo(3, 4);
    expect(res.rewardUsd).toBeCloseTo(300, 4);
    expect(res.exceedsEquity).toBe(false);
    expect(res.exceedsMaxOrder).toBe(false);
    expect(res.estLiqPrice).toBeGreaterThan(0);
    expect(res.estLiqPrice!).toBeLessThan(100);
  });

  it("sizes a Short position from Risk $ and flags maxOrder & equity warnings", () => {
    const res = computeRiskPositionSize({
      equityUsd: 500,
      side: "sell",
      riskMode: "usd",
      riskPct: 0,
      riskUsd: 50,
      entryPrice: 200,
      stopLossPrice: 202, // $2 distance => 25 units ($5000 notional, $1000 margin @ 5x)
      takeProfitPrice: 194, // $6 distance => 3R
      leverage: 5,
      marginMode: "cross",
      szDecimals: 3,
      maxOrderUsd: 2500,
    });
    expect(res.valid).toBe(true);
    expect(res.positionBaseQty).toBe(25);
    expect(res.positionNotionalUsd).toBe(5000);
    expect(res.requiredMarginUsd).toBe(1000);
    expect(res.exceedsEquity).toBe(true);
    expect(res.exceedsMaxOrder).toBe(true);
    expect(res.rrRatio).toBeCloseTo(3, 4);
    expect(res.estLiqPrice!).toBeGreaterThan(200);
  });

  it("rejects inverted stop loss relative to entry side", () => {
    const longBad = computeRiskPositionSize({
      equityUsd: 1000,
      side: "buy",
      riskMode: "pct",
      riskPct: 1,
      riskUsd: 0,
      entryPrice: 100,
      stopLossPrice: 102,
      leverage: 5,
      marginMode: "cross",
    });
    expect(longBad.valid).toBe(false);
    expect(longBad.error).toContain("below entry");

    const shortBad = computeRiskPositionSize({
      equityUsd: 1000,
      side: "sell",
      riskMode: "pct",
      riskPct: 1,
      riskUsd: 0,
      entryPrice: 100,
      stopLossPrice: 98,
      leverage: 5,
      marginMode: "cross",
    });
    expect(shortBad.valid).toBe(false);
    expect(shortBad.error).toContain("above entry");
  });
});

describe("scaled order lots", () => {
  it("conserves entered lots at every level count", () => {
    const market = { szDecimals: 2, lotSize: 0.01 };
    expect(scaledOrderLots("1.000", 6, market)).toEqual({
      scaledQuantity: "1",
      quantities: [0.17, 0.17, 0.17, 0.17, 0.16, 0.16],
    });
    for (let n = 2; n <= 20; n++) {
      for (const lots of [n, n + 1, 100, 123456]) {
        const legs = scaledOrderLots(
          (lots / 100).toFixed(2),
          n,
          market,
        )!.quantities;
        expect(legs).toHaveLength(n);
        expect(legs.reduce((sum, v) => sum + Math.round(v * 100), 0)).toBe(
          lots,
        );
      }
    }
    expect(scaledOrderLots("5", 2, { lotSize: 1 })?.quantities).toEqual([3, 2]);
    expect(
      scaledOrderLots(".00000003", 2, { szDecimals: 8 })?.quantities,
    ).toEqual([2e-8, 1e-8]);
  });
  it("requires known lot precision and enough whole lots", () => {
    for (const qty of [
      "",
      "0",
      "0.05",
      "1.001",
      "1.0000000000000000001",
      "1e3",
      "-2",
      "1000000000000000",
    ]) {
      expect(scaledOrderLots(qty, 6, { szDecimals: 2 })).toBeNull();
    }
    expect(scaledOrderLots("1", 2)).toBeNull();
    expect(scaledOrderLots("1", 2, { szDecimals: 2, lotSize: 0.1 })).toBeNull();
    for (const n of [0, 1, 2.5, 21, NaN])
      expect(scaledOrderLots("10", n, { szDecimals: 2 })).toBeNull();
  });
});
