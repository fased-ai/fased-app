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
    for (const bar of fred) bar.availableAt = bar.time;
    const aligned = alignReferenceSeries(primary, fred, "fred");
    expect(aligned).not.toBeNull();
    expect(aligned!.points).toHaveLength(4);
    expect(aligned!.spreadPct).toBeNull();
    expect(aligned!.lastRefValue).toBeCloseTo(4.4, 6);
    expect(aligned!.points[3].value).toBeCloseTo(102 * (4.4 / 4.2), 4);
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

    // Arbitrary Solana SPL mints must never fabricate a bogus Binance <MINT> preset.
    const jupPresets = referenceOverlayPresetsFor(
      "solana",
      "JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN",
    );
    expect(jupPresets.some((p) => p.venue === "binance")).toBe(false);
    expect(jupPresets.some((p) => p.label.includes("JUPYIWR"))).toBe(false);
    expect(jupPresets.some((p) => p.symbol === "SOL")).toBe(true);

    // Native SOL mint resolves to SOL benchmarks cleanly without duplicating SOL.
    const solPresets = referenceOverlayPresetsFor(
      "solana",
      "So11111111111111111111111111111111111111112",
    );
    expect(
      solPresets.some((p) => p.venue === "binance" && p.symbol === "SOLUSDT"),
    ).toBe(true);
    expect(
      solPresets.some((p) => p.venue === "hyperliquid" && p.symbol === "SOL"),
    ).toBe(false);
  });
});

it("does not backfill a macro release into earlier replay decisions", () => {
  const primary = makeBars([100, 101, 102, 103], 100, 60);
  const macro = makeBars([4], 160);
  expect(alignReferenceSeries(primary, macro, "fred", 60)).toBeNull();
  macro[0].availableAt = 221;
  const result = alignReferenceSeries(primary, macro, "fred", 60);
  expect(result?.points.map((p) => p.time)).toEqual([220, 280]);
});

it("matches each close to the latest reference then available", () => {
  const primary = makeBars([100, 101, 102, 103], 100, 60);
  const ref = makeBars([100, 125, 150, 175], 100, 60);
  ref[1].availableAt = 315;
  ref[3].availableAt = 341;
  const result = alignReferenceSeries(primary, ref, "lighter", 60);
  expect(result?.points.map((p) => p.value)).toEqual([100, 100, 150, 150]);
  expect(result?.lastRefValue).toBe(150);
});
