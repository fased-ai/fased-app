import type { Candle, ChartDrawing } from "../../market-data";

export interface DrawingTimePoint {
  time: number;
  price: number;
}

export interface MeasureDelta {
  priceDelta: number;
  pctDelta: number;
  barCount: number;
  durationSec: number;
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

export interface AnchoredVWAPState {
  anchorTime: number;
  pvSum: number;
  vSum: number;
  fallbackSum: number;
  fallbackCount: number;
  lastTime: number;
  lastBarPv: number;
  lastBarV: number;
  lastBarTypical: number;
  lastBarHasVol: boolean;
  lastValue: number;
  points: LineSeriesPoint[];
}

/**
 * Seeds an O(1) incremental Anchored VWAP accumulator starting from anchorTime.
 */
export function createAnchoredVWAPState(
  candles: Candle[],
  anchorTime: number,
): AnchoredVWAPState {
  const st: AnchoredVWAPState = {
    anchorTime,
    pvSum: 0,
    vSum: 0,
    fallbackSum: 0,
    fallbackCount: 0,
    lastTime: -1,
    lastBarPv: 0,
    lastBarV: 0,
    lastBarTypical: 0,
    lastBarHasVol: false,
    lastValue: Number.NaN,
    points: [],
  };
  for (const c of candles) {
    stepAnchoredVWAP(st, c);
  }
  return st;
}

/**
 * Updates an AnchoredVWAPState in O(1) for either an in-bar tick or a new bar.
 * Returns the latest LineSeriesPoint or null if before anchorTime / non-finite.
 */
export function stepAnchoredVWAP(
  st: AnchoredVWAPState,
  c: Candle,
): LineSeriesPoint | null {
  if (c.time < st.anchorTime) return null;
  const typical = (c.high + c.low + c.close) / 3;
  if (!Number.isFinite(typical)) return null;
  const vol = Number.isFinite(c.volume) && c.volume > 0 ? c.volume : 0;

  if (c.time === st.lastTime) {
    if (st.lastBarHasVol) {
      st.pvSum -= st.lastBarPv;
      st.vSum -= st.lastBarV;
    } else if (st.lastBarTypical > 0 || st.fallbackCount > 0) {
      if (st.vSum === 0 && st.fallbackCount > 0) {
        st.fallbackSum -= st.lastBarTypical;
        st.fallbackCount -= 1;
      }
    }
  } else if (c.time < st.lastTime) {
    return null;
  }

  let value: number;
  if (vol > 0) {
    const barPv = typical * vol;
    st.pvSum += barPv;
    st.vSum += vol;
    st.lastBarPv = barPv;
    st.lastBarV = vol;
    st.lastBarTypical = typical;
    st.lastBarHasVol = true;
    value = st.pvSum / st.vSum;
  } else if (st.vSum > 0) {
    st.lastBarPv = 0;
    st.lastBarV = 0;
    st.lastBarTypical = 0;
    st.lastBarHasVol = false;
    value = st.pvSum / st.vSum;
  } else {
    st.fallbackSum += typical;
    st.fallbackCount += 1;
    st.lastBarPv = 0;
    st.lastBarV = 0;
    st.lastBarTypical = typical;
    st.lastBarHasVol = false;
    value = st.fallbackSum / st.fallbackCount;
  }

  const pt: LineSeriesPoint = { time: c.time, value };
  if (c.time === st.lastTime && st.points.length > 0) {
    st.points[st.points.length - 1] = pt;
  } else {
    st.points.push(pt);
    if (st.points.length > 2000) st.points.shift();
  }
  st.lastTime = c.time;
  st.lastValue = value;
  return pt;
}

/**
 * Computes strictly causal Anchored VWAP starting from the first candle at or after anchorTime.
 */
export function computeAnchoredVWAP(
  candles: Candle[],
  anchorTime: number,
): LineSeriesPoint[] {
  if (!candles.length) return [];
  return createAnchoredVWAPState(candles, anchorTime).points;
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

/**
 * Snaps a raw cursor price to the closest OHLC value on the nearest candle to `time`.
 */
export function snapPriceToCandleOHLC(
  candles: readonly Candle[],
  time: number,
  rawPrice: number,
): number {
  if (!Number.isFinite(rawPrice) || candles.length === 0) return rawPrice;
  let nearest = candles[0];
  let bestDt = Math.abs(nearest.time - time);
  for (let i = 1; i < candles.length; i++) {
    const dt = Math.abs(candles[i].time - time);
    if (dt < bestDt) {
      bestDt = dt;
      nearest = candles[i];
    }
  }
  const candidates = [
    nearest.open,
    nearest.high,
    nearest.low,
    nearest.close,
  ].filter((v) => Number.isFinite(v) && v > 0);
  if (candidates.length === 0) return rawPrice;
  let bestPrice = candidates[0];
  let bestDiff = Math.abs(bestPrice - rawPrice);
  for (let i = 1; i < candidates.length; i++) {
    const diff = Math.abs(candidates[i] - rawPrice);
    if (diff < bestDiff) {
      bestDiff = diff;
      bestPrice = candidates[i];
    }
  }
  return bestPrice;
}

/**
 * Computes price delta, percentage change, bar span, and elapsed duration between two anchor points.
 */
export function computeMeasureDelta(
  candles: readonly Candle[],
  p1: DrawingTimePoint,
  p2: DrawingTimePoint,
): MeasureDelta {
  const priceDelta = p2.price - p1.price;
  const pctDelta = p1.price > 0 ? (priceDelta / p1.price) * 100 : 0;
  const minT = Math.min(p1.time, p2.time);
  const maxT = Math.max(p1.time, p2.time);
  const durationSec = Math.max(0, Math.round(maxT - minT));
  let barCount = 0;
  for (const c of candles) {
    if (c.time >= minT && c.time <= maxT) barCount += 1;
  }
  return { priceDelta, pctDelta, barCount, durationSec };
}

/**
 * Formats a measurement elapsed duration in compact human-readable notation.
 */
export function formatMeasureDuration(durationSec: number): string {
  const sec = Math.max(0, Math.round(durationSec));
  if (sec < 60) return `${sec}s`;
  const mins = Math.floor(sec / 60);
  if (mins < 60) return `${mins}m`;
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  if (hours < 24) return remMins > 0 ? `${hours}h ${remMins}m` : `${hours}h`;
  const days = Math.floor(hours / 24);
  const remHours = hours % 24;
  return remHours > 0 ? `${days}d ${remHours}h` : `${days}d`;
}

/**
 * Immutably updates one anchor point of a ChartDrawing, keeping Risk-Reward levels consistent.
 */
export function updateDrawingPoint(
  drawing: ChartDrawing,
  handle: "p1" | "p2" | "p3",
  next: DrawingTimePoint,
): ChartDrawing {
  const safeNext: DrawingTimePoint = {
    time: Number.isFinite(next.time) ? Math.max(0, Math.round(next.time)) : 0,
    price: next.price,
  };
  if (handle === "p1") {
    return { ...drawing, p1: safeNext };
  }
  if (handle === "p2") {
    if (drawing.kind === "long_rr" || drawing.kind === "short_rr") {
      const side = drawing.kind === "long_rr" ? "buy" : "sell";
      const targetPt = drawing.p3;
      const rr = normalizeRiskRewardPoints(
        side,
        drawing.p1,
        safeNext,
        targetPt,
      );
      return {
        ...drawing,
        p2: { time: safeNext.time, price: rr.stop },
        p3: {
          time: targetPt?.time ?? safeNext.time,
          price: rr.target,
        },
      };
    }
    return { ...drawing, p2: safeNext };
  }
  if (drawing.kind === "long_rr" || drawing.kind === "short_rr") {
    const side = drawing.kind === "long_rr" ? "buy" : "sell";
    const stopPt = drawing.p2 ?? safeNext;
    const rr = normalizeRiskRewardPoints(side, drawing.p1, stopPt, safeNext);
    return {
      ...drawing,
      p2: { time: stopPt.time, price: rr.stop },
      p3: { time: safeNext.time, price: rr.target },
    };
  }
  return { ...drawing, p3: safeNext };
}
