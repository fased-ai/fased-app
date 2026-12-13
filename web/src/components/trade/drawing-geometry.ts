import type { Candle, ChartDrawing } from "../../market-data";
import {
  normalizeRiskRewardPoints,
  type DrawingTimePoint,
} from "./drawing-tools";

export const FIB_EXTENSION_RATIOS = [
  0, 0.236, 0.382, 0.5, 0.618, 0.786, 1, 1.272, 1.618, 2.618,
] as const;

export const FIB_CHANNEL_RATIOS = [
  0, 0.236, 0.382, 0.5, 0.618, 0.786, 1, 1.618,
] as const;

export const FIB_TIME_NUMBERS = [0, 1, 2, 3, 5, 8, 13, 21, 34] as const;

export const XABCD_LABELS = ["X", "A", "B", "C", "D"] as const;
export const HEAD_SHOULDERS_LABELS = [
  "Base",
  "LS",
  "N1",
  "Head",
  "N2",
  "RS",
  "End",
] as const;
export const WAVE_IMPULSE_LABELS = ["0", "1", "2", "3", "4", "5"] as const;
export const WAVE_CORRECTION_LABELS = ["0", "A", "B", "C"] as const;

/**
 * Returns the ordered anchor points for any ChartDrawing (1-pt, 2-pt, 3-pt, or N-pt).
 */
export function getDrawingPoints(d: ChartDrawing): DrawingTimePoint[] {
  if (Array.isArray(d.points) && d.points.length > 0) {
    return d.points;
  }
  const out: DrawingTimePoint[] = [d.p1];
  if (d.p2) out.push(d.p2);
  if (d.p3) out.push(d.p3);
  return out;
}

/**
 * Immutably updates anchor `index` on any ChartDrawing, keeping p1/p2/p3 and points in sync.
 */
export function setDrawingPointAt(
  drawing: ChartDrawing,
  index: number,
  next: DrawingTimePoint,
): ChartDrawing {
  const safeNext: DrawingTimePoint = {
    time: Number.isFinite(next.time) ? Math.max(0, Math.round(next.time)) : 0,
    price: Math.max(1e-8, next.price),
  };
  if (
    (drawing.kind === "long_rr" || drawing.kind === "short_rr") &&
    index >= 0 &&
    index <= 2
  ) {
    const side = drawing.kind === "long_rr" ? "buy" : "sell";
    if (index === 0) return { ...drawing, p1: safeNext };
    if (index === 1) {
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
        p3: { time: targetPt?.time ?? safeNext.time, price: rr.target },
      };
    }
    const stopPt = drawing.p2 ?? safeNext;
    const rr = normalizeRiskRewardPoints(side, drawing.p1, stopPt, safeNext);
    return {
      ...drawing,
      p2: { time: stopPt.time, price: rr.stop },
      p3: { time: safeNext.time, price: rr.target },
    };
  }

  if (Array.isArray(drawing.points) && drawing.points.length > 0) {
    if (index < 0 || index >= drawing.points.length) return drawing;
    const nextPoints = drawing.points.map((pt, i) =>
      i === index ? safeNext : pt,
    );
    return {
      ...drawing,
      p1: nextPoints[0],
      p2: nextPoints[1] ?? drawing.p2,
      p3: nextPoints[2] ?? drawing.p3,
      points: nextPoints,
    };
  }

  if (index === 0) return { ...drawing, p1: safeNext };
  if (index === 1) return { ...drawing, p2: safeNext };
  if (index === 2) return { ...drawing, p3: safeNext };
  return drawing;
}

/**
 * Shifts every anchor coordinate (p1, p2, p3, and points) by (dt, dp).
 */
export function shiftDrawingAllPoints(
  orig: ChartDrawing,
  dt: number,
  dp: number,
  roundPrice: (p: number) => number,
): ChartDrawing {
  const shiftPt = (pt: DrawingTimePoint): DrawingTimePoint => ({
    time: Math.max(0, Math.round(pt.time + dt)),
    price: roundPrice(Math.max(1e-8, pt.price + dp)),
  });
  const shiftedPoints =
    Array.isArray(orig.points) && orig.points.length > 0
      ? orig.points.map(shiftPt)
      : undefined;
  return {
    ...orig,
    p1: shiftedPoints ? shiftedPoints[0] : shiftPt(orig.p1),
    p2: shiftedPoints
      ? shiftedPoints[1]
      : orig.p2
        ? shiftPt(orig.p2)
        : undefined,
    p3: shiftedPoints
      ? shiftedPoints[2]
      : orig.p3
        ? shiftPt(orig.p3)
        : undefined,
    ...(shiftedPoints ? { points: shiftedPoints } : {}),
  };
}

/**
 * Projects a ray starting at (x1, y1) through (x2, y2) to the viewport edge.
 */
export function projectRayEndpoint(
  x1: number,
  y1: number,
  x2: number,
  y2: number,
  width: number,
  height: number,
): { x: number; y: number } {
  const dx = x2 - x1;
  const dy = y2 - y1;
  const len = Math.hypot(dx, dy);
  if (len < 1e-3) return { x: x2, y: y2 };
  const scale = (Math.max(width, height) * 2 + len) / len;
  return { x: x1 + dx * scale, y: y1 + dy * scale };
}

/**
 * Projects an infinite line passing through (x1, y1) and (x2, y2) across the viewport.
 */
export function projectExtendedLine(
  x1: number,
  y1: number,
  x2: number,
  y2: number,
  width: number,
  height: number,
): { ax: number; ay: number; bx: number; by: number } {
  const dx = x2 - x1;
  const dy = y2 - y1;
  const len = Math.hypot(dx, dy);
  if (len < 1e-3) return { ax: x1, ay: y1, bx: x2, by: y2 };
  const reach = Math.max(width, height) * 2 + len;
  const ux = dx / len;
  const uy = dy / len;
  return {
    ax: x1 - ux * reach,
    ay: y1 - uy * reach,
    bx: x2 + ux * reach,
    by: y2 + uy * reach,
  };
}

export interface RegressionChannelResult {
  startTime: number;
  endTime: number;
  midStart: number;
  midEnd: number;
  upperStart: number;
  upperEnd: number;
  lowerStart: number;
  lowerEnd: number;
  sigma: number;
  pearsonR: number;
  barCount: number;
}

/**
 * Computes an OLS linear regression channel (+/- 2 std dev) across candles in [p1.time, p2.time].
 */
export function computeLinearRegressionChannel(
  candles: readonly Candle[],
  t1: number,
  t2: number,
  sigmaMult = 2,
): RegressionChannelResult | null {
  const minT = Math.min(t1, t2);
  const maxT = Math.max(t1, t2);
  const slice = candles.filter((c) => c.time >= minT && c.time <= maxT);
  const n = slice.length;
  if (n < 2) return null;

  let sumX = 0;
  let sumY = 0;
  for (let i = 0; i < n; i++) {
    sumX += i;
    sumY += slice[i].close;
  }
  const meanX = sumX / n;
  const meanY = sumY / n;
  let sxx = 0;
  let sxy = 0;
  let syy = 0;
  for (let i = 0; i < n; i++) {
    const dx = i - meanX;
    const dy = slice[i].close - meanY;
    sxx += dx * dx;
    sxy += dx * dy;
    syy += dy * dy;
  }
  const slope = sxx > 0 ? sxy / sxx : 0;
  const intercept = meanY - slope * meanX;
  const pearsonR = sxx > 0 && syy > 0 ? sxy / Math.sqrt(sxx * syy) : 0;

  let sqErr = 0;
  for (let i = 0; i < n; i++) {
    const est = intercept + slope * i;
    const diff = slice[i].close - est;
    sqErr += diff * diff;
  }
  const sigma = Math.sqrt(sqErr / n);
  const midStart = intercept;
  const midEnd = intercept + slope * (n - 1);
  const dev = sigma * sigmaMult;

  return {
    startTime: slice[0].time,
    endTime: slice[n - 1].time,
    midStart,
    midEnd,
    upperStart: midStart + dev,
    upperEnd: midEnd + dev,
    lowerStart: midStart - dev,
    lowerEnd: midEnd - dev,
    sigma,
    pearsonR,
    barCount: n,
  };
}

export interface FibExtensionLevel {
  ratio: number;
  label: string;
  price: number;
}

/**
 * Trend-Based Fibonacci Extension: projects (p2.price - p1.price) * ratio from p3.price.
 */
export function computeFibExtensionLevels(
  p1: DrawingTimePoint,
  p2: DrawingTimePoint,
  p3: DrawingTimePoint,
): FibExtensionLevel[] {
  const impulse = p2.price - p1.price;
  return FIB_EXTENSION_RATIOS.map((ratio) => ({
    ratio,
    label: ratio.toFixed(3).replace(/0+$/, "").replace(/\.$/, ""),
    price: Math.max(1e-8, p3.price + impulse * ratio),
  }));
}

/**
 * Fibonacci Time Zones: returns unix timestamps for k in [0, 1, 2, 3, 5, 8, 13, 21, 34].
 */
export function computeFibTimeZones(
  t1: number,
  t2: number,
): Array<{ fib: number; time: number }> {
  const step = t2 - t1;
  if (Math.abs(step) < 1) return [{ fib: 0, time: t1 }];
  return FIB_TIME_NUMBERS.map((fib) => ({
    fib,
    time: Math.round(t1 + fib * step),
  }));
}

export interface PitchforkGeometry {
  medianStart: DrawingTimePoint;
  medianMid: DrawingTimePoint;
  upperStart: DrawingTimePoint;
  lowerStart: DrawingTimePoint;
  slopePerSec: number;
}

/**
 * Standard median-line Pitchfork from anchor P1 through midpoint(P2, P3) with parallel tines.
 */
export function computePitchforkGeometry(
  p1: DrawingTimePoint,
  p2: DrawingTimePoint,
  p3: DrawingTimePoint,
): PitchforkGeometry {
  const midT = Math.round((p2.time + p3.time) / 2);
  const midP = (p2.price + p3.price) / 2;
  const dt = midT - p1.time;
  const slopePerSec = dt !== 0 ? (midP - p1.price) / dt : 0;
  return {
    medianStart: p1,
    medianMid: { time: midT, price: midP },
    upperStart: p2.price >= p3.price ? p2 : p3,
    lowerStart: p2.price >= p3.price ? p3 : p2,
    slopePerSec,
  };
}

/**
 * Computes classic XABCD harmonic leg ratios (AB/XA, BC/AB, CD/BC, AD/XA).
 */
export function computeHarmonicRatios(points: readonly DrawingTimePoint[]): {
  abXa: number | null;
  bcAb: number | null;
  cdBc: number | null;
  adXa: number | null;
} {
  const leg = (a?: DrawingTimePoint, b?: DrawingTimePoint) =>
    a && b ? Math.abs(b.price - a.price) : 0;
  const xa = leg(points[0], points[1]);
  const ab = leg(points[1], points[2]);
  const bc = leg(points[2], points[3]);
  const cd = leg(points[3], points[4]);
  const ad = leg(points[1], points[4]);
  return {
    abXa: xa > 0 && points.length >= 3 ? ab / xa : null,
    bcAb: ab > 0 && points.length >= 4 ? bc / ab : null,
    cdBc: bc > 0 && points.length >= 5 ? cd / bc : null,
    adXa: xa > 0 && points.length >= 5 ? ad / xa : null,
  };
}

export interface ProjectedGhostBar {
  time: number;
  open: number;
  high: number;
  low: number;
  close: number;
}

/**
 * Copies OHLC price action from [p1.time, p2.time] and projects it proportionally from anchor p3.
 */
export function computeBarsPatternGhost(
  candles: readonly Candle[],
  p1: DrawingTimePoint,
  p2: DrawingTimePoint,
  p3?: DrawingTimePoint,
): ProjectedGhostBar[] {
  const minT = Math.min(p1.time, p2.time);
  const maxT = Math.max(p1.time, p2.time);
  const src = candles.filter((c) => c.time >= minT && c.time <= maxT);
  if (src.length === 0) return [];
  const baseOpen = src[0].open > 0 ? src[0].open : src[0].close;
  if (!Number.isFinite(baseOpen) || baseOpen <= 0) return [];
  const barStep =
    src.length >= 2
      ? Math.max(1, src[1].time - src[0].time)
      : candles.length >= 2
        ? Math.max(
            1,
            candles[candles.length - 1].time - candles[candles.length - 2].time,
          )
        : 3600;
  const anchorTime = p3 ? p3.time : maxT + barStep;
  const anchorPrice = p3 && p3.price > 0 ? p3.price : src[src.length - 1].close;
  const ratio = anchorPrice / baseOpen;
  const t0 = src[0].time;
  return src.slice(0, 120).map((bar) => ({
    time: anchorTime + (bar.time - t0),
    open: bar.open * ratio,
    high: bar.high * ratio,
    low: bar.low * ratio,
    close: bar.close * ratio,
  }));
}

/**
 * Computes the 4 screen-space vertices of a rotated rectangle defined by edge (x1,y1)->(x2,y2) and width point (x3,y3).
 */
export function computeRotatedRectCorners(
  x1: number,
  y1: number,
  x2: number,
  y2: number,
  x3: number,
  y3: number,
): Array<{ x: number; y: number }> {
  const dx = x2 - x1;
  const dy = y2 - y1;
  const lenSq = dx * dx + dy * dy;
  if (lenSq < 1e-4) {
    return [
      { x: x1, y: y1 },
      { x: x2, y: y2 },
      { x: x3, y: y3 },
      { x: x1, y: y3 },
    ];
  }
  const t = ((x3 - x1) * dx + (y3 - y1) * dy) / lenSq;
  const projX = x1 + t * dx;
  const projY = y1 + t * dy;
  const offX = x3 - projX;
  const offY = y3 - projY;
  return [
    { x: x1, y: y1 },
    { x: x2, y: y2 },
    { x: x2 + offX, y: y2 + offY },
    { x: x1 + offX, y: y1 + offY },
  ];
}

/**
 * Thins a freehand brush/highlighter stroke so it stays smooth and within maxPoints.
 */
export function thinFreehandPoints(
  points: readonly { x: number; y: number; time: number; price: number }[],
  minPixelDist = 4,
  maxPoints = 180,
): DrawingTimePoint[] {
  if (points.length === 0) return [];
  const kept: Array<{ x: number; y: number; time: number; price: number }> = [
    points[0],
  ];
  for (let i = 1; i < points.length; i++) {
    const prev = kept[kept.length - 1];
    const cur = points[i];
    if (
      i === points.length - 1 ||
      Math.hypot(cur.x - prev.x, cur.y - prev.y) >= minPixelDist
    ) {
      kept.push(cur);
    }
  }
  if (kept.length <= maxPoints) {
    return kept.map((pt) => ({ time: pt.time, price: pt.price }));
  }
  const step = (kept.length - 1) / (maxPoints - 1);
  const sampled: DrawingTimePoint[] = [];
  for (let i = 0; i < maxPoints; i++) {
    const idx = Math.min(kept.length - 1, Math.round(i * step));
    sampled.push({ time: kept[idx].time, price: kept[idx].price });
  }
  return sampled;
}

/**
 * Computes screen-space angle in degrees for Info Line callout badges.
 */
export function computeScreenAngleDeg(
  x1: number,
  y1: number,
  x2: number,
  y2: number,
): number {
  const dx = x2 - x1;
  const dy = y1 - y2; // invert screen Y so upward slope is positive
  if (Math.hypot(dx, dy) < 1e-3) return 0;
  return (Math.atan2(dy, dx) * 180) / Math.PI;
}
