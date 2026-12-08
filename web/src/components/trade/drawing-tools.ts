import type { Candle } from "../../market-data";

export interface DrawingTimePoint {
  time: number;
  price: number;
}

export interface LineSeriesPoint {
  time: number;
  value: number;
}

export interface ChannelGeometry {
  main: LineSeriesPoint[];
  parallel: LineSeriesPoint[];
  offset: number;
}

export interface NormalizedRRPoints {
  entry: number;
  stop: number;
  target: number;
}

export interface RiskRewardPlan {
  rrRatio: number;
  stopDistPct: number;
  targetDistPct: number;
  riskUsd: number;
  rewardUsd: number;
  quantity: number;
  notionalUsd: number;
}

/**
 * Computes strictly causal Anchored VWAP starting from the first candle at or after anchorTime.
 */
export function computeAnchoredVWAP(
  candles: Candle[],
  anchorTime: number,
): LineSeriesPoint[] {
  if (!candles.length) return [];
  let pvSum = 0;
  let vSum = 0;
  let fallbackSum = 0;
  let fallbackCount = 0;
  const out: LineSeriesPoint[] = [];
  for (const c of candles) {
    if (c.time < anchorTime) continue;
    const typical = (c.high + c.low + c.close) / 3;
    if (!Number.isFinite(typical)) continue;
    const vol = Number.isFinite(c.volume) && c.volume > 0 ? c.volume : 0;
    if (vol > 0) {
      pvSum += typical * vol;
      vSum += vol;
      out.push({ time: c.time, value: pvSum / vSum });
    } else if (vSum > 0) {
      out.push({ time: c.time, value: pvSum / vSum });
    } else {
      fallbackSum += typical;
      fallbackCount += 1;
      out.push({ time: c.time, value: fallbackSum / fallbackCount });
    }
  }
  return out;
}

/**
 * Projects a main trendline across [p1, p2] (and any subsequent bars) plus a parallel channel rail.
 */
export function computeChannelLines(
  candles: Candle[],
  p1: DrawingTimePoint,
  p2: DrawingTimePoint,
  p3?: DrawingTimePoint,
): ChannelGeometry {
  const [a, b] = [p1, p2].sort((x, y) => x.time - y.time);
  const dt = b.time - a.time;
  const slope = dt !== 0 ? (b.price - a.price) / dt : 0;
  const lineAt = (t: number) => a.price + slope * (t - a.time);

  let offset = 0;
  if (p3 && Number.isFinite(p3.price)) {
    offset = p3.price - lineAt(p3.time);
  } else {
    let maxDev = 0;
    for (const c of candles) {
      if (c.time < a.time || c.time > b.time) continue;
      const base = lineAt(c.time);
      maxDev = Math.max(
        maxDev,
        Math.abs(c.high - base),
        Math.abs(c.low - base),
      );
    }
    if (maxDev > 0) {
      offset = maxDev;
    } else {
      offset = Math.max(Math.abs(b.price - a.price) * 0.35, a.price * 0.005);
    }
  }

  const timesSet = new Set<number>([a.time, b.time]);
  for (const c of candles) {
    if (c.time >= a.time) {
      timesSet.add(c.time);
    }
  }
  const times = [...timesSet].sort((x, y) => x - y);
  const main = times.map((t) => ({ time: t, value: lineAt(t) }));
  const parallel = times.map((t) => ({ time: t, value: lineAt(t) + offset }));
  return { main, parallel, offset };
}

/**
 * Normalizes 2-click (or explicit 3-point) Long / Short Risk-Reward coordinates cleanly.
 */
export function normalizeRiskRewardPoints(
  side: "buy" | "sell",
  p1: DrawingTimePoint,
  p2: DrawingTimePoint,
  p3?: DrawingTimePoint,
): NormalizedRRPoints {
  const entry = p1.price;
  if (side === "buy") {
    if (
      p3 &&
      Number.isFinite(p3.price) &&
      p3.price > entry &&
      p2.price < entry
    ) {
      return { entry, stop: p2.price, target: p3.price };
    }
    if (p2.price < entry) {
      const risk = entry - p2.price;
      return { entry, stop: p2.price, target: entry + risk * 2 };
    }
    if (p2.price > entry) {
      const reward = p2.price - entry;
      const stop = Math.max(entry * 0.0001, entry - reward / 2);
      return { entry, stop, target: p2.price };
    }
    const fallbackRisk = Math.max(entry * 0.01, 1e-8);
    return {
      entry,
      stop: Math.max(entry * 0.0001, entry - fallbackRisk),
      target: entry + fallbackRisk * 2,
    };
  }

  if (p3 && Number.isFinite(p3.price) && p3.price < entry && p2.price > entry) {
    return { entry, stop: p2.price, target: p3.price };
  }
  if (p2.price > entry) {
    const risk = p2.price - entry;
    return {
      entry,
      stop: p2.price,
      target: Math.max(entry * 0.0001, entry - risk * 2),
    };
  }
  if (p2.price < entry) {
    const reward = entry - p2.price;
    return { entry, stop: entry + reward / 2, target: p2.price };
  }
  const fallbackRisk = Math.max(entry * 0.01, 1e-8);
  return {
    entry,
    stop: entry + fallbackRisk,
    target: Math.max(entry * 0.0001, entry - fallbackRisk * 2),
  };
}

/**
 * Computes position quantity, notional value, risk/reward ratio, and dollar distances from account equity & risk%.
 */
export function computeRiskRewardPlan(args: {
  side: "buy" | "sell";
  entry: number;
  stop: number;
  target: number;
  equityUsd: number;
  riskPct: number;
}): RiskRewardPlan {
  const { entry, stop, target, equityUsd, riskPct } = args;
  if (
    !Number.isFinite(entry) ||
    entry <= 0 ||
    !Number.isFinite(stop) ||
    stop <= 0 ||
    !Number.isFinite(target) ||
    target <= 0
  ) {
    return {
      rrRatio: 0,
      stopDistPct: 0,
      targetDistPct: 0,
      riskUsd: 0,
      rewardUsd: 0,
      quantity: 0,
      notionalUsd: 0,
    };
  }
  const unitRisk = Math.abs(entry - stop);
  const unitReward = Math.abs(target - entry);
  const safeEquity =
    Number.isFinite(equityUsd) && equityUsd > 0 ? equityUsd : 0;
  const safeRiskPct = Number.isFinite(riskPct) && riskPct > 0 ? riskPct : 0;
  const riskUsd = safeEquity * (safeRiskPct / 100);
  const quantity = unitRisk > 0 ? riskUsd / unitRisk : 0;
  const rrRatio = unitRisk > 0 ? unitReward / unitRisk : 0;
  return {
    rrRatio,
    stopDistPct: (unitRisk / entry) * 100,
    targetDistPct: (unitReward / entry) * 100,
    riskUsd,
    rewardUsd: riskUsd * rrRatio,
    quantity,
    notionalUsd: quantity * entry,
  };
}
