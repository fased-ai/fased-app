import { describe, expect, it } from "vitest";
import type { Candle } from "../../market-data";
import {
  alignReferenceSeries,
  referenceOverlayPresetsFor,
} from "./reference-overlays";

const makeBars = (
  prices: number[],
  start = 1_700_000_000,
  step = 3600,
): Candle[] =>
  prices.map((p, idx) => ({
    time: start + idx * step,
    open: p,
    high: p + 1,
    low: p - 1,
    close: p,
    volume: 100,
  }));

describe("reference-overlays", () => {
  it("aligns same-scale exchange series with spreadPct and positive correlation", () => {
    const primary = makeBars([100, 102, 104, 103, 106, 108, 110, 112]);
    const reference = makeBars([100, 101, 103, 102, 105, 107, 109, 110]);
    const aligned = alignReferenceSeries(primary, reference, "binance");
    expect(aligned).not.toBeNull();
    expect(aligned!.points).toHaveLength(8);
    expect(aligned!.points[0].value).toBeCloseTo(100, 6);
    expect(aligned!.lastRefValue).toBe(110);
    expect(aligned!.refChangePct).toBeCloseTo(10, 6);
    expect(aligned!.spreadPct).toBeCloseTo(((112 - 110) / 110) * 100, 5);
    expect(aligned!.correlation).toBeGreaterThan(0.9);
  });

  it("carries forward daily FRED macro values onto intraday primary candles", () => {
    const primary = makeBars(
      [100, 101, 102, 103, 104, 105],
      1_700_000_000,
      3600,
    );
    const fred = makeBars([4.2, 4.4], 1_700_007_200, 3600);
    const aligned = alignReferenceSeries(primary, fred, "fred");
    expect(aligned).not.toBeNull();
    expect(aligned!.points).toHaveLength(6);
    expect(aligned!.spreadPct).toBeNull();
    expect(aligned!.lastRefValue).toBeCloseTo(4.4, 6);
    expect(aligned!.points[5].value).toBeCloseTo(100 * (4.4 / 4.2), 4);
  });

  it("builds concise non-redundant reference presets per primary venue", () => {
    const hlPresets = referenceOverlayPresetsFor("hyperliquid", "ETH");
    expect(
      hlPresets.some((p) => p.venue === "binance" && p.symbol === "ETHUSDT"),
    ).toBe(true);
    expect(
      hlPresets.some((p) => p.venue === "fred" && p.symbol === "DGS10"),
    ).toBe(true);

    const fredPresets = referenceOverlayPresetsFor("fred", "DGS10");
    expect(fredPresets.some((p) => p.venue === "fred")).toBe(false);
    expect(alignReferenceSeries([], [], "binance")).toBeNull();
  });
});
