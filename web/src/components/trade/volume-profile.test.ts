import { describe, expect, it } from "vitest";
import type { Candle } from "../../market-data";
import { computeVolumeProfile, selectProfileCandles } from "./volume-profile";

function makeBar(
  time: number,
  low: number,
  high: number,
  close: number,
  volume: number,
): Candle {
  return {
    time,
    open: (low + high) * 0.5,
    high,
    low,
    close,
    volume,
  };
}

describe("volume-profile", () => {
  it("computes POC, VAH/VAL enclosing ~70% volume, and HVN/LVN clusters", () => {
    const candles: Candle[] = [
      makeBar(1795200000, 95, 98, 97, 100),
      makeBar(1795200900, 99, 101, 100, 900),
      makeBar(1795201800, 99.5, 100.5, 100, 1100),
      makeBar(1795202700, 102, 103, 102.5, 40),
      makeBar(1795203600, 105, 107, 106, 650),
    ];

    const prof = computeVolumeProfile(candles, "visible", 24);
    expect(prof).not.toBeNull();
    if (!prof) return;

    expect(prof.poc).toBeGreaterThanOrEqual(99);
    expect(prof.poc).toBeLessThanOrEqual(101);
    expect(prof.val).toBeLessThanOrEqual(prof.poc);
    expect(prof.vah).toBeGreaterThanOrEqual(prof.poc);
    expect(prof.hvnPrices.length).toBeGreaterThan(0);

    const vaVol = prof.rows
      .filter((r) => r.inValueArea)
      .reduce((acc, r) => acc + r.totalVol, 0);
    expect(vaVol / prof.totalVolume).toBeGreaterThanOrEqual(0.68);
  });

  it("filters session profile strictly to the latest UTC day when >= 3 bars exist", () => {
    const day1 = 1795132800; // 2026-11-20 00:00:00 UTC
    const day2 = day1 + 86400;
    const candles: Candle[] = [
      makeBar(day1 + 3600, 80, 82, 81, 5000),
      makeBar(day1 + 7200, 81, 83, 82, 4000),
      makeBar(day2 + 900, 100, 102, 101, 300),
      makeBar(day2 + 1800, 101, 103, 102, 350),
      makeBar(day2 + 2700, 101, 104, 103, 400),
    ];

    const scoped = selectProfileCandles(candles, "session");
    expect(scoped).toHaveLength(3);
    expect(scoped[0].time).toBe(day2 + 900);

    const sessionProf = computeVolumeProfile(candles, "session", 16);
    expect(sessionProf).not.toBeNull();
    expect(sessionProf!.poc).toBeGreaterThan(95);
  });

  it("returns null on empty or zero-volume candles", () => {
    expect(computeVolumeProfile([], "visible")).toBeNull();
    expect(
      computeVolumeProfile([makeBar(1000, 100, 102, 101, 0)], "visible"),
    ).toBeNull();
  });
});
