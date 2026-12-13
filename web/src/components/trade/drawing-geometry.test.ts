import { describe, expect, it } from "vitest";
import type { Candle, ChartDrawing } from "../../market-data";
import {
  DRAWING_BUCKETS,
  TRADING_STAMPS,
  defaultDrawingFavoritesState,
  getDrawingToolSpec,
  resolveDrawingShortcut,
  toggleFavoriteDrawingTool,
} from "./drawing-catalog";
import {
  computeBarsPatternGhost,
  computeFibExtensionLevels,
  computeFibTimeZones,
  computeHarmonicRatios,
  computeLinearRegressionChannel,
  computePitchforkGeometry,
  computeRotatedRectCorners,
  computeScreenAngleDeg,
  getDrawingPoints,
  projectExtendedLine,
  projectRayEndpoint,
  setDrawingPointAt,
  shiftDrawingAllPoints,
  thinFreehandPoints,
} from "./drawing-geometry";

const SAMPLE_CANDLES: Candle[] = Array.from({ length: 12 }, (_, i) => ({
  time: 1700000000 + i * 3600,
  open: 100 + i * 2,
  high: 102 + i * 2,
  low: 99 + i * 2,
  close: 101 + i * 2,
  volume: 500 + i * 10,
}));

describe("drawing-catalog", () => {
  it("exposes 7 grouped buckets with unique tools and valid point specs", () => {
    expect(DRAWING_BUCKETS).toHaveLength(7);
    const ids = new Set<string>();
    for (const bucket of DRAWING_BUCKETS) {
      expect(bucket.tools.length).toBeGreaterThan(0);
      for (const tool of bucket.tools) {
        expect(ids.has(tool.id)).toBe(false);
        ids.add(tool.id);
        const spec = getDrawingToolSpec(tool.id);
        expect(spec.placement).toBe(tool.placement);
        expect(spec.maxPoints).toBeGreaterThanOrEqual(spec.minPoints);
      }
    }
    expect(TRADING_STAMPS.length).toBe(12);
  });

  it("toggles favorites cleanly and resolves Alt keyboard shortcuts", () => {
    const base = defaultDrawingFavoritesState();
    const added = toggleFavoriteDrawingTool(base, "pitchfork");
    expect(added.tools).toContain("pitchfork");
    expect(added.visible).toBe(true);
    const removed = toggleFavoriteDrawingTool(added, "pitchfork");
    expect(removed.tools).not.toContain("pitchfork");

    expect(
      resolveDrawingShortcut({
        altKey: true,
        ctrlKey: false,
        metaKey: false,
        shiftKey: false,
        key: "t",
      } as KeyboardEvent),
    ).toBe("trendline");
    expect(
      resolveDrawingShortcut({
        altKey: true,
        ctrlKey: false,
        metaKey: false,
        shiftKey: true,
        key: "R",
      } as KeyboardEvent),
    ).toBe("rect");
    expect(
      resolveDrawingShortcut({
        altKey: false,
        ctrlKey: true,
        metaKey: false,
        shiftKey: false,
        key: "t",
      } as KeyboardEvent),
    ).toBeNull();
  });
});

describe("drawing-geometry", () => {
  it("reads, updates, and shifts multi-point drawings consistently", () => {
    const xabcd: ChartDrawing = {
      id: "x1",
      kind: "xabcd",
      p1: { time: 100, price: 50 },
      p2: { time: 200, price: 80 },
      p3: { time: 300, price: 65 },
      points: [
        { time: 100, price: 50 },
        { time: 200, price: 80 },
        { time: 300, price: 65 },
        { time: 400, price: 75 },
        { time: 500, price: 58 },
      ],
    };
    expect(getDrawingPoints(xabcd)).toHaveLength(5);
    const edited = setDrawingPointAt(xabcd, 4, { time: 520, price: 60 });
    expect(edited.points?.[4]).toEqual({ time: 520, price: 60 });
    expect(edited.p1).toEqual({ time: 100, price: 50 });

    const shifted = shiftDrawingAllPoints(edited, 60, 10, (p) =>
      Number(p.toFixed(2)),
    );
    expect(shifted.p1).toEqual({ time: 160, price: 60 });
    expect(shifted.points?.[4]).toEqual({ time: 580, price: 70 });
  });

  it("computes OLS regression channel with near-1.0 correlation on linear trend", () => {
    const res = computeLinearRegressionChannel(
      SAMPLE_CANDLES,
      SAMPLE_CANDLES[0].time,
      SAMPLE_CANDLES[9].time,
    );
    expect(res).not.toBeNull();
    expect(res!.barCount).toBe(10);
    expect(res!.pearsonR).toBeGreaterThan(0.999);
    expect(res!.midEnd).toBeGreaterThan(res!.midStart);
    expect(res!.sigma).toBeLessThan(1e-6);
  });

  it("computes fib extensions, time zones, pitchfork, harmonic ratios, and bars pattern", () => {
    const ext = computeFibExtensionLevels(
      { time: 1, price: 100 },
      { time: 2, price: 150 },
      { time: 3, price: 120 },
    );
    const fib100 = ext.find((l) => l.ratio === 1);
    const fib1618 = ext.find((l) => l.ratio === 1.618);
    expect(fib100?.price).toBeCloseTo(170, 5);
    expect(fib1618?.price).toBeCloseTo(200.9, 4);

    const zones = computeFibTimeZones(1000, 1100);
    expect(zones.map((z) => z.time)).toEqual([
      1000, 1100, 1200, 1300, 1500, 1800, 2300, 3100, 4400,
    ]);

    const pf = computePitchforkGeometry(
      { time: 1000, price: 100 },
      { time: 2000, price: 140 },
      { time: 2000, price: 120 },
    );
    expect(pf.medianMid).toEqual({ time: 2000, price: 130 });
    expect(pf.slopePerSec).toBeCloseTo(0.03, 5);

    const ratios = computeHarmonicRatios([
      { time: 1, price: 100 },
      { time: 2, price: 200 },
      { time: 3, price: 150 },
      { time: 4, price: 175 },
      { time: 5, price: 125 },
    ]);
    expect(ratios.abXa).toBeCloseTo(0.5, 4);
    expect(ratios.bcAb).toBeCloseTo(0.5, 4);
    expect(ratios.cdBc).toBeCloseTo(2.0, 4);

    const ghost = computeBarsPatternGhost(
      SAMPLE_CANDLES,
      { time: SAMPLE_CANDLES[0].time, price: 100 },
      { time: SAMPLE_CANDLES[3].time, price: 108 },
      { time: SAMPLE_CANDLES[10].time, price: 200 },
    );
    expect(ghost).toHaveLength(4);
    expect(ghost[0].open).toBeCloseTo(200, 4);
    expect(ghost[0].time).toBe(SAMPLE_CANDLES[10].time);
  });

  it("projects rays, extended lines, rotated rects, angles, and thinned freehand strokes", () => {
    const ray = projectRayEndpoint(100, 100, 150, 100, 800, 400);
    expect(ray.x).toBeGreaterThan(800);
    expect(ray.y).toBeCloseTo(100, 4);

    const ext = projectExtendedLine(100, 100, 200, 100, 800, 400);
    expect(ext.ax).toBeLessThan(0);
    expect(ext.bx).toBeGreaterThan(800);

    const corners = computeRotatedRectCorners(0, 0, 100, 0, 50, 40);
    expect(corners).toEqual([
      { x: 0, y: 0 },
      { x: 100, y: 0 },
      { x: 100, y: 40 },
      { x: 0, y: 40 },
    ]);

    expect(computeScreenAngleDeg(0, 100, 100, 0)).toBeCloseTo(45, 4);

    const raw = Array.from({ length: 300 }, (_, i) => ({
      x: i * 5,
      y: 100,
      time: 1000 + i * 60,
      price: 100 + i * 0.1,
    }));
    const thinned = thinFreehandPoints(raw, 4, 150);
    expect(thinned.length).toBeLessThanOrEqual(150);
    expect(thinned[0].time).toBe(1000);
    expect(thinned[thinned.length - 1].time).toBe(1000 + 299 * 60);
  });
});
