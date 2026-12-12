import type { Candle } from "../../market-data";

export interface StructureBreak {
  pivotTime: number;
  breakTime: number;
  price: number;
  kind: "BOS" | "CHoCH";
  direction: "bull" | "bear";
  swingTag: "HH" | "HL" | "LH" | "LL";
}

export interface FairValueGap {
  id: string;
  direction: "bull" | "bear";
  startTime: number;
  endTime: number;
  top: number;
  bottom: number;
  mid: number;
  mitigated: boolean;
  mitigatedTime?: number;
  fillPct: number; // 0..1
}

export type TradingSessionKind = "asia" | "london" | "ny";

export interface SessionRangeLevel {
  id: string;
  session: TradingSessionKind;
  label: string; // "ASIA" | "LDN" | "NY"
  dayStart: number;
  startTime: number;
  endTime: number;
  high: number;
  low: number;
  highTime: number;
  lowTime: number;
  sweptHighTime?: number;
  sweptLowTime?: number;
}

export interface SessionSweep {
  id: string;
  session: TradingSessionKind;
  label: string;
  side: "high" | "low"; // high = bearish sweep above session high; low = bullish sweep below session low
  levelPrice: number;
  sweepTime: number;
  wickExtreme: number;
  originTime: number;
}

export interface MarketStructureSnapshot {
  breaks: StructureBreak[];
  fvgs: FairValueGap[];
  sessionLevels: SessionRangeLevel[];
  sweeps: SessionSweep[];
}

export interface MarketStructureOptions {
  lookback?: number;
  minFvgPct?: number; // minimum gap size as fraction of price (default 0.0005 = 5 bps)
  maxBreaks?: number;
  maxFvgs?: number;
  maxSessions?: number;
}

/**
 * Strictly causal institutional market-structure analyzer:
 * - BOS / CHoCH structural breaks anchored from confirmed pivot -> break bar (zero look-ahead)
 * - 3-candle Fair Value Gaps (FVG) with causal mitigation & 50% CE equilibrium tracking
 * - UTC Asia (00-08), London (08-16), and New York (13-21) Session High/Low ranges & Liquidity Sweeps
 */
export function computeMarketStructure(
  candles: readonly Candle[],
  opts: MarketStructureOptions = {},
): MarketStructureSnapshot {
  const lookback = Math.max(2, Math.min(8, Math.round(opts.lookback ?? 3)));
  const minFvgPct = Math.max(0.0001, opts.minFvgPct ?? 0.0005);
  const maxBreaks = Math.max(4, opts.maxBreaks ?? 16);
  const maxFvgs = Math.max(4, opts.maxFvgs ?? 18);
  const maxSessions = Math.max(1, opts.maxSessions ?? 6);

  if (candles.length < 4) {
    return { breaks: [], fvgs: [], sessionLevels: [], sweeps: [] };
  }

  // 1. Causal Swing Structure (BOS / CHoCH + HH/HL/LH/LL)
  const breaks: StructureBreak[] = [];
  if (candles.length >= lookback * 2 + 4) {
    let lastSwingHigh = 0;
    let lastSwingHighTime = 0;
    let prevSwingHigh = 0;
    let lastSwingLow = 0;
    let lastSwingLowTime = 0;
    let prevSwingLow = 0;
    let trend: "bull" | "bear" | "none" = "none";
    let highBroken = false;
    let lowBroken = false;

    for (let i = lookback * 2; i < candles.length; i += 1) {
      const pIdx = i - lookback;
      const pivot = candles[pIdx];
      let isHigh = true;
      let isLow = true;
      for (let k = pIdx - lookback; k <= pIdx + lookback; k += 1) {
        if (k === pIdx) continue;
        if (candles[k].high >= pivot.high) isHigh = false;
        if (candles[k].low <= pivot.low) isLow = false;
      }
      if (isHigh) {
        prevSwingHigh = lastSwingHigh;
        lastSwingHigh = pivot.high;
        lastSwingHighTime = pivot.time;
        highBroken = false;
      }
      if (isLow) {
        prevSwingLow = lastSwingLow;
        lastSwingLow = pivot.low;
        lastSwingLowTime = pivot.time;
        lowBroken = false;
      }
      const cur = candles[i];
      if (lastSwingHigh > 0 && !highBroken && cur.close > lastSwingHigh) {
        highBroken = true;
        const kind: "BOS" | "CHoCH" = trend === "bear" ? "CHoCH" : "BOS";
        trend = "bull";
        const swingTag: "HH" | "LH" =
          prevSwingHigh <= 0 || cur.high >= prevSwingHigh ? "HH" : "LH";
        breaks.push({
          pivotTime: lastSwingHighTime,
          breakTime: cur.time,
          price: lastSwingHigh,
          kind,
          direction: "bull",
          swingTag,
        });
      } else if (lastSwingLow > 0 && !lowBroken && cur.close < lastSwingLow) {
        lowBroken = true;
        const kind: "BOS" | "CHoCH" = trend === "bull" ? "CHoCH" : "BOS";
        trend = "bear";
        const swingTag: "LL" | "HL" =
          prevSwingLow <= 0 || cur.low <= prevSwingLow ? "LL" : "HL";
        breaks.push({
          pivotTime: lastSwingLowTime,
          breakTime: cur.time,
          price: lastSwingLow,
          kind,
          direction: "bear",
          swingTag,
        });
      }
    }
  }

  // 2. Causal 3-Candle Fair Value Gaps (FVG) + Live Mitigation Tracking
  const allFvgs: FairValueGap[] = [];
  const lastTime = candles[candles.length - 1].time;
  for (let i = 2; i < candles.length; i += 1) {
    const c0 = candles[i - 2];
    const c2 = candles[i];
    if (
      !Number.isFinite(c0.high) ||
      !Number.isFinite(c0.low) ||
      !Number.isFinite(c2.high) ||
      !Number.isFinite(c2.low)
    ) {
      continue;
    }

    let gap: FairValueGap | null = null;
    if (c0.high < c2.low) {
      const span = c2.low - c0.high;
      const ref = Math.max(c2.low, 1e-8);
      if (span / ref >= minFvgPct) {
        gap = {
          id: `fvg-bull-${c2.time}`,
          direction: "bull",
          startTime: c0.time,
          endTime: lastTime,
          top: c2.low,
          bottom: c0.high,
          mid: (c2.low + c0.high) * 0.5,
          mitigated: false,
          fillPct: 0,
        };
      }
    } else if (c0.low > c2.high) {
      const span = c0.low - c2.high;
      const ref = Math.max(c0.low, 1e-8);
      if (span / ref >= minFvgPct) {
        gap = {
          id: `fvg-bear-${c2.time}`,
          direction: "bear",
          startTime: c0.time,
          endTime: lastTime,
          top: c0.low,
          bottom: c2.high,
          mid: (c0.low + c2.high) * 0.5,
          mitigated: false,
          fillPct: 0,
        };
      }
    }
    if (!gap) continue;

    // Scan strictly subsequent bars j > i to compute causal fill & full mitigation.
    const gapSpan = Math.max(gap.top - gap.bottom, 1e-12);
    for (let j = i + 1; j < candles.length; j += 1) {
      const bar = candles[j];
      if (gap.direction === "bull") {
        if (bar.low < gap.top) {
          const depth = Math.min(gapSpan, gap.top - bar.low);
          gap.fillPct = Math.max(gap.fillPct, Math.min(1, depth / gapSpan));
          if (bar.low <= gap.bottom) {
            gap.mitigated = true;
            gap.mitigatedTime = bar.time;
            gap.endTime = bar.time;
            break;
          }
        }
      } else {
        if (bar.high > gap.bottom) {
          const depth = Math.min(gapSpan, bar.high - gap.bottom);
          gap.fillPct = Math.max(gap.fillPct, Math.min(1, depth / gapSpan));
          if (bar.high >= gap.top) {
            gap.mitigated = true;
            gap.mitigatedTime = bar.time;
            gap.endTime = bar.time;
            break;
          }
        }
      }
    }
    allFvgs.push(gap);
  }
  // Keep all recent unfilled FVGs + a handful of most recent mitigated FVGs for context.
  const unfilled = allFvgs.filter((g) => !g.mitigated).slice(-maxFvgs);
  const recentMitigated = allFvgs
    .filter((g) => g.mitigated)
    .slice(-Math.min(6, Math.max(2, Math.floor(maxFvgs / 3))));
  const fvgs = [...recentMitigated, ...unfilled].slice(-maxFvgs);

  // 3. Asia (00-08 UTC), London (08-16 UTC), NY (13-21 UTC) Session High/Low & Liquidity Sweeps
  const barStep =
    candles.length >= 2
      ? Math.max(
          10,
          candles[candles.length - 1].time - candles[candles.length - 2].time,
        )
      : 3600;
  const sessionLevels: SessionRangeLevel[] = [];
  const sweeps: SessionSweep[] = [];

  // Session High/Low Sweeps only make structural sense on intraday timeframes (<= 4h).
  if (barStep <= 14400) {
    const defs: {
      kind: TradingSessionKind;
      label: string;
      startHour: number;
      endHour: number;
    }[] = [
      { kind: "asia", label: "ASIA", startHour: 0, endHour: 8 },
      { kind: "london", label: "LDN", startHour: 8, endHour: 16 },
      { kind: "ny", label: "NY", startHour: 13, endHour: 21 },
    ];

    const daySet = new Set<number>();
    for (const c of candles) {
      daySet.add(Math.floor(c.time / 86400) * 86400);
    }
    const recentDays = [...daySet].sort((a, b) => a - b).slice(-3);

    for (const dayStart of recentDays) {
      for (const def of defs) {
        const sStart = dayStart + def.startHour * 3600;
        const sEnd = dayStart + def.endHour * 3600;
        // Only build levels for completed sessions (or active session with >= 2 bars)
        let hi = -Infinity;
        let lo = Infinity;
        let hiTime = 0;
        let loTime = 0;
        let count = 0;
        for (const c of candles) {
          if (c.time >= sStart && c.time < sEnd) {
            count += 1;
            if (c.high > hi) {
              hi = c.high;
              hiTime = c.time;
            }
            if (c.low < lo) {
              lo = c.low;
              loTime = c.time;
            }
          }
        }
        if (count < 2 || !Number.isFinite(hi) || !Number.isFinite(lo)) continue;
        const lvl: SessionRangeLevel = {
          id: `ses-${def.kind}-${dayStart}`,
          session: def.kind,
          label: def.label,
          dayStart,
          startTime: sStart,
          endTime: sEnd,
          high: hi,
          low: lo,
          highTime: hiTime,
          lowTime: loTime,
        };

        // Detect first post-session liquidity sweep (wick pierce beyond session H/L + close back inside).
        // Limit sweep window to 36h after session end so distant sessions don't draw stale rays.
        const maxSweepTime = sEnd + 36 * 3600;
        for (const c of candles) {
          if (c.time < sEnd || c.time > maxSweepTime) continue;
          if (!lvl.sweptHighTime && c.high > lvl.high && c.close < lvl.high) {
            lvl.sweptHighTime = c.time;
            sweeps.push({
              id: `sweep-hi-${lvl.id}-${c.time}`,
              session: def.kind,
              label: `${def.label} H SWEEP`,
              side: "high",
              levelPrice: lvl.high,
              sweepTime: c.time,
              wickExtreme: c.high,
              originTime: lvl.highTime,
            });
          } else if (!lvl.sweptHighTime && c.close >= lvl.high) {
            // Clean breakout acceptance terminates the un-swept level cleanly.
            lvl.sweptHighTime = c.time;
          }
          if (!lvl.sweptLowTime && c.low < lvl.low && c.close > lvl.low) {
            lvl.sweptLowTime = c.time;
            sweeps.push({
              id: `sweep-lo-${lvl.id}-${c.time}`,
              session: def.kind,
              label: `${def.label} L SWEEP`,
              side: "low",
              levelPrice: lvl.low,
              sweepTime: c.time,
              wickExtreme: c.low,
              originTime: lvl.lowTime,
            });
          } else if (!lvl.sweptLowTime && c.close <= lvl.low) {
            lvl.sweptLowTime = c.time;
          }
          if (lvl.sweptHighTime && lvl.sweptLowTime) break;
        }
        sessionLevels.push(lvl);
      }
    }
  }

  return {
    breaks: breaks.slice(-maxBreaks),
    fvgs,
    sessionLevels: sessionLevels.slice(-maxSessions),
    sweeps: sweeps.slice(-12),
  };
}
