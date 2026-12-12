import { describe, expect, it } from "vitest";
import type { Candle } from "../../market-data";
import { computeMarketStructure } from "./market-structure";

function mkBar(
  time: number,
  open: number,
  high: number,
  low: number,
  close: number,
  volume = 100,
): Candle {
  return { time, open, high, low, close, volume };
}

describe("computeMarketStructure (causal BOS/CHoCH, FVG, Session Sweeps)", () => {
  it("detects causal BOS and CHoCH breaks anchored to confirmed swing pivots", () => {
    // Build deterministic 1h series with clear swing high -> bullish BOS -> swing low -> bearish CHoCH
    const t0 = 1760000000;
    const closes = [
      100,
      102,
      105,
      110,
      106,
      103,
      101, // pivot high 110 at idx 3
      104,
      108,
      112,
      115,
      118, // BOS above 110
      114,
      111,
      108,
      112,
      114,
      111, // pivot low 108 at idx 14
      106,
      102,
      99, // CHoCH below 108
    ];
    const candles = closes.map((c, idx) =>
      mkBar(t0 + idx * 3600, c - 0.5, c + 1, c - 1, c),
    );
    const snap = computeMarketStructure(candles, { lookback: 2 });
    expect(
      snap.breaks.some((b) => b.direction === "bull" && b.kind === "BOS"),
    ).toBe(true);
    expect(
      snap.breaks.some((b) => b.direction === "bear" && b.kind === "CHoCH"),
    ).toBe(true);
    for (const br of snap.breaks) {
      expect(br.breakTime).toBeGreaterThan(br.pivotTime);
    }
  });

  it("detects bullish & bearish 3-candle FVGs and tracks causal mitigation", () => {
    const t0 = 1760000000;
    const candles: Candle[] = [
      mkBar(t0 + 0 * 3600, 100, 101, 99, 100.5),
      mkBar(t0 + 1 * 3600, 100.5, 108, 100.5, 107.5),
      mkBar(t0 + 2 * 3600, 107.5, 109, 105, 108.5), // Bull FVG: 101 .. 105
      mkBar(t0 + 3 * 3600, 108.5, 110, 106, 109.5), // Unfilled
      mkBar(t0 + 4 * 3600, 109.5, 110, 103, 107), // Partial fill (50% CE)
      mkBar(t0 + 5 * 3600, 107, 107.5, 100.5, 102), // Full mitigation (low <= 101)
      mkBar(t0 + 6 * 3600, 102, 102.5, 95, 96),
      mkBar(t0 + 7 * 3600, 96, 97, 94, 95), // Bear FVG: 97 .. 100.5 (unfilled!)
    ];
    const snap = computeMarketStructure(candles, { minFvgPct: 0.001 });
    const bull = snap.fvgs.find((g) => g.direction === "bull");
    const bear = snap.fvgs.find(
      (g) => g.direction === "bear" && Math.abs(g.bottom - 97) < 0.01,
    );
    expect(bull).toBeDefined();
    expect(bull?.mitigated).toBe(true);
    expect(bull?.mitigatedTime).toBe(t0 + 5 * 3600);
    expect(bear).toBeDefined();
    expect(bear?.mitigated).toBe(false);
    expect(bear?.top).toBeCloseTo(100.5, 4);
    expect(bear?.bottom).toBeCloseTo(97, 4);
  });

  it("detects Asia/London/NY session H/L ranges and post-session liquidity sweeps", () => {
    // UTC midnight anchor: 2026-10-10 00:00:00 UTC
    const day0 = Date.UTC(2026, 9, 10, 0, 0, 0) / 1000;
    const candles: Candle[] = [
      // Asia session (00:00 - 08:00 UTC): High 105, Low 98
      mkBar(day0 + 1 * 3600, 100, 103, 99, 102),
      mkBar(day0 + 3 * 3600, 102, 105, 101, 104),
      mkBar(day0 + 5 * 3600, 104, 104.5, 98, 100),
      // London session (08:00 - 16:00 UTC): sweeps Asia High 105 with wick 106.5 and closes back at 104.2!
      mkBar(day0 + 9 * 3600, 101, 106.5, 101, 104.2),
      mkBar(day0 + 11 * 3600, 104.2, 104.8, 97.2, 99.1), // Sweeps Asia Low 98 with wick 97.2 & closes 99.1!
    ];
    const snap = computeMarketStructure(candles);
    const asia = snap.sessionLevels.find((s) => s.session === "asia");
    expect(asia).toBeDefined();
    expect(asia?.high).toBe(105);
    expect(asia?.low).toBe(98);
    expect(
      snap.sweeps.some((sw) => sw.session === "asia" && sw.side === "high"),
    ).toBe(true);
    expect(
      snap.sweeps.some((sw) => sw.session === "asia" && sw.side === "low"),
    ).toBe(true);
  });
});
