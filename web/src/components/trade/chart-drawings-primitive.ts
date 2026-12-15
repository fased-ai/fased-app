import { createTaskLabelLayout } from "./task-chart-overlays";
import type {
  IPrimitivePaneRenderer,
  IPrimitivePaneView,
  ISeriesPrimitive,
  PrimitivePaneViewZOrder,
  SeriesAttachedParameter,
  Time,
  UTCTimestamp,
} from "lightweight-charts";
import type {
  Candle,
  ChartDrawing,
  ChartTaskOverlay,
  DrawingToolMode,
  EconomicCalendarEvent,
  EstimatedLiqMapSnapshot,
} from "../../market-data";
import {
  computeMeasureDelta,
  formatMeasureDuration,
  normalizeRiskRewardPoints,
  type DrawingTimePoint,
} from "./drawing-tools";
import {
  isStudioCanvasDrawingKind,
  renderStudioDrawing,
} from "./chart-drawings-studio-render";
import { getDrawingPoints } from "./drawing-geometry";
import { getDrawingStyle, resolveDrawingSwatchColor } from "./drawing-styles";
import { getLayerStyle } from "./layer-styles";
import { computeRangeVolumeProfile } from "./volume-profile";

export interface PlanGridLadderOverlay {
  id: string;
  label: string;
  levels: Array<{ price: number; side: "buy" | "sell" }>;
}

export interface PlanTwapOverlay {
  id: string;
  symbol: string;
  side: "buy" | "sell";
  createdAtSec: number;
  intervalSec: number;
  slices: number;
  slicesFilled: number;
  avgFillPrice?: number;
}

export interface ClosedTradeBadge {
  id: string;
  time: number;
  barTime: number;
  price: number;
  side: "buy" | "sell";
  actionLabel: string;
  quantity: number;
  pnlUsd?: number;
}

export interface ChartAiRangeSelection {
  startTime: number;
  endTime: number;
}

export interface ChartMarketOverlay {
  draw(input: {
    ctx: CanvasRenderingContext2D;
    w: number;
    h: number;
    x: (time: number) => number | null;
    y: (price: number) => number | null;
    colors: OverlayTheme;
    positions: boolean;
    orders: boolean;
    closed: boolean;
  }): void;
  click(x: number, y: number): boolean;
}
export type ChartMarketLayer = {
  overlay: ChartMarketOverlay;
  positions: boolean;
  orders: boolean;
  closed: boolean;
};

export interface ChartDrawingsOverlayState {
  drawings: ChartDrawing[];
  selectedId: string | null;
  draggingDrawingId?: string | null;
  ghostDraft?: {
    kind: DrawingToolMode;
    p1: DrawingTimePoint;
    p2: DrawingTimePoint;
    p3?: DrawingTimePoint;
    points?: DrawingTimePoint[];
  } | null;
  measureBox: { p1: DrawingTimePoint; p2: DrawingTimePoint } | null;
  zoomBox?: { x1: number; y1: number; x2: number; y2: number } | null;
  aiRange?: ChartAiRangeSelection | null;
  closedTradeBadges?: ClosedTradeBadge[];
  hoveredBadgeId?: string | null;
  candles: Candle[];
  formatPrice: (price: number) => string;
  calendarEvents?: EconomicCalendarEvent[];
  showEventBreaks?: boolean;
  sessionBreaks?: {
    enabled: boolean;
    color: string;
    style: "dashed" | "dotted" | "solid";
  };
  estimatedLiqMap?: EstimatedLiqMapSnapshot | null;
  taskOverlays?: ChartTaskOverlay[];
  planGridLadders?: PlanGridLadderOverlay[];
  planTwapOverlays?: PlanTwapOverlay[];
}

export function projectTimeToX(
  ts: { timeToCoordinate: (time: Time) => number | null },
  candles: readonly Candle[],
  timeSec: number,
): number | null {
  if (!Number.isFinite(timeSec) || timeSec <= 0) return null;
  const exact = ts.timeToCoordinate(timeSec as UTCTimestamp);
  if (exact !== null && Number.isFinite(Number(exact))) {
    return Number(exact);
  }
  const n = candles.length;
  if (n === 0) return null;
  if (n === 1) {
    const onlyX = ts.timeToCoordinate(candles[0].time as UTCTimestamp);
    return onlyX !== null ? Number(onlyX) : null;
  }
  // Binary search for largest index lo where candles[lo].time <= timeSec
  let lo = 0;
  let hi = n - 1;
  if (timeSec <= candles[0].time) {
    const x0 = ts.timeToCoordinate(candles[0].time as UTCTimestamp);
    const x1 = ts.timeToCoordinate(candles[1].time as UTCTimestamp);
    if (x0 === null) return null;
    const dt = Math.max(1, candles[1].time - candles[0].time);
    const dx = x1 !== null ? Number(x1) - Number(x0) : 8;
    return Number(x0) + ((timeSec - candles[0].time) / dt) * dx;
  }
  if (timeSec >= candles[n - 1].time) {
    const xLast = ts.timeToCoordinate(candles[n - 1].time as UTCTimestamp);
    const xPrev = ts.timeToCoordinate(candles[n - 2].time as UTCTimestamp);
    if (xLast === null) return null;
    const dt = Math.max(1, candles[n - 1].time - candles[n - 2].time);
    const dx = xPrev !== null ? Number(xLast) - Number(xPrev) : 8;
    return Number(xLast) + ((timeSec - candles[n - 1].time) / dt) * dx;
  }
  while (lo + 1 < hi) {
    const mid = (lo + hi) >> 1;
    if (candles[mid].time <= timeSec) {
      lo = mid;
    } else {
      hi = mid;
    }
  }
  const c0 = candles[lo];
  const c1 = candles[hi];
  const x0 = ts.timeToCoordinate(c0.time as UTCTimestamp);
  const x1 = ts.timeToCoordinate(c1.time as UTCTimestamp);
  if (x0 !== null && x1 !== null) {
    const span = Math.max(1, c1.time - c0.time);
    const frac = Math.max(0, Math.min(1, (timeSec - c0.time) / span));
    return Number(x0) + (Number(x1) - Number(x0)) * frac;
  }
  if (x0 !== null) return Number(x0);
  if (x1 !== null) return Number(x1);
  return null;
}

type OverlayTheme = {
  text: string;
  surface: string;
  raised: string;
  coral: string;
  cyan: string;
  ok: string;
  danger: string;
  warn: string;
  border: string;
};

let cachedOverlayTheme: OverlayTheme | null = null;
let cachedOverlayThemeSig = "";

function readOverlayTheme(): OverlayTheme {
  const root = document.documentElement;
  const sig = `${root.dataset.theme ?? ""}|${root.className}`;
  if (cachedOverlayTheme && sig === cachedOverlayThemeSig) {
    return cachedOverlayTheme;
  }
  const s = getComputedStyle(root);
  const g = (k: string, fb: string) => s.getPropertyValue(k).trim() || fb;
  cachedOverlayThemeSig = sig;
  cachedOverlayTheme = {
    text: g("--wt-text", "#E6E9F0"),
    surface: g("--wt-surface", "#0F1218"),
    raised: g("--wt-raised-2", g("--wt-raised", "#1D222C")),
    coral: g("--wt-coral", "#E5476A"),
    cyan: g("--wt-cyan", "#33A9B8"),
    ok: g("--wt-ok-fill", g("--wt-ok", "#2FB88C")),
    danger: g("--wt-danger-fill", g("--wt-danger", "#E0566F")),
    warn: g("--wt-warn", "#E2BD74"),
    border: g("--wt-border-strong", "rgba(255, 255, 255, 0.12)"),
  };
  return cachedOverlayTheme;
}

function drawRoundedRect(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  r: number,
) {
  const rad = Math.min(r, w / 2, h / 2);
  ctx.beginPath();
  ctx.moveTo(x + rad, y);
  ctx.arcTo(x + w, y, x + w, y + h, rad);
  ctx.arcTo(x + w, y + h, x, y + h, rad);
  ctx.arcTo(x, y + h, x, y, rad);
  ctx.arcTo(x, y, x + w, y, rad);
  ctx.closePath();
}

export function computeClosedTradeBadgeScreenPositions(
  badges: readonly ClosedTradeBadge[],
  ts: { timeToCoordinate: (time: Time) => number | null },
  series: { priceToCoordinate: (price: number) => number | null },
  candles: readonly Candle[],
  viewportHeight: number,
): Array<{ badge: ClosedTradeBadge; x: number; y: number }> {
  if (!badges.length) return [];
  const barByTime = new Map<number, Candle>();
  for (const c of candles) barByTime.set(c.time, c);
  const stackCountByBar = new Map<number, number>();
  const out: Array<{ badge: ClosedTradeBadge; x: number; y: number }> = [];
  for (const badge of badges) {
    const x = projectTimeToX(ts, candles, badge.barTime);
    if (x === null) continue;
    const bar = barByTime.get(badge.barTime);
    const anchorPrice = bar ? bar.high : badge.price;
    const baseY = series.priceToCoordinate(anchorPrice);
    if (baseY === null) continue;
    const stackIdx = stackCountByBar.get(badge.barTime) ?? 0;
    stackCountByBar.set(badge.barTime, stackIdx + 1);
    const y = Math.max(
      14,
      Math.min(viewportHeight - 16, Number(baseY) - 16 - stackIdx * 17),
    );
    out.push({ badge, x: Number(x), y });
  }
  return out;
}

function formatAxisRangeStamp(unixSec: number): string {
  const d = new Date(unixSec * 1000);
  const wd = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"][d.getDay()];
  const mon = [
    "Jan",
    "Feb",
    "Mar",
    "Apr",
    "May",
    "Jun",
    "Jul",
    "Aug",
    "Sep",
    "Oct",
    "Nov",
    "Dec",
  ][d.getMonth()];
  const dd = String(d.getDate()).padStart(2, "0");
  const yy = String(d.getFullYear()).slice(-2);
  const hh = String(d.getHours()).padStart(2, "0");
  const mm = String(d.getMinutes()).padStart(2, "0");
  return `${wd} ${dd} ${mon} '${yy} ${hh}:${mm}`;
}

/**
 * Renders persistent text annotations, active ruler/measure boxes, and selected drawing handles on canvas.
 */
export class ChartDrawingsOverlayPrimitive implements ISeriesPrimitive<Time> {
  private _attached: SeriesAttachedParameter<Time> | null = null;
  private state: ChartDrawingsOverlayState = {
    drawings: [],
    selectedId: null,
    measureBox: null,
    candles: [],
    formatPrice: (p) => p.toFixed(2),
  };
  private readonly view: IPrimitivePaneView;
  private marketLayer?: ChartMarketLayer;
  setMarketLayer(layer?: ChartMarketLayer) {
    this.marketLayer = layer;
    this.repaint();
  }
  clickMarketLabel(x: number, y: number) {
    return this.marketLayer?.overlay.click(x, y) ?? false;
  }

  constructor() {
    const self = this;
    const renderer: IPrimitivePaneRenderer = {
      draw(target) {
        const param = self._attached;
        if (!param) return;
        const st = self.state;
        const ts = param.chart.timeScale();
        const series = param.series;
        const colors = readOverlayTheme();

        target.useMediaCoordinateSpace(({ context, mediaSize }) => {
          const w = mediaSize.width;
          const h = mediaSize.height;
          if (w <= 0 || h <= 0) return;

          context.save();

          // 0. Render rectangle zones ("rect").
          for (const d of st.drawings) {
            if (d.kind !== "rect" || !d.p2) continue;
            const x1 = projectTimeToX(ts, st.candles, d.p1.time);
            const y1 = series.priceToCoordinate(d.p1.price);
            const x2 = projectTimeToX(ts, st.candles, d.p2.time);
            const y2 = series.priceToCoordinate(d.p2.price);
            if (x1 === null || y1 === null || x2 === null || y2 === null) {
              continue;
            }
            const rx = Math.min(Number(x1), Number(x2));
            const ry = Math.min(Number(y1), Number(y2));
            const rw = Math.max(4, Math.abs(Number(x2) - Number(x1)));
            const rh = Math.max(4, Math.abs(Number(y2) - Number(y1)));
            if (rx > w + 20 || rx + rw < -20 || ry > h + 20 || ry + rh < -20) {
              continue;
            }
            const stStyle = getDrawingStyle(d.id);
            const strokeColor =
              resolveDrawingSwatchColor(stStyle.color) ?? colors.cyan;
            const isSel = d.id === st.selectedId;
            context.save();
            context.fillStyle = strokeColor;
            context.globalAlpha = isSel ? 0.2 : 0.12;
            context.fillRect(rx, ry, rw, rh);
            context.globalAlpha = isSel ? 0.95 : 0.78;
            context.strokeStyle = strokeColor;
            context.lineWidth = stStyle.lineWidth ?? (isSel ? 2 : 1.5);
            if (stStyle.lineStyle === "dashed") {
              context.setLineDash([5, 4]);
            }
            context.strokeRect(rx, ry, rw, rh);
            context.setLineDash([]);
            if (d.label && rw > 28) {
              context.font = "600 10px ui-monospace, SFMono-Regular, monospace";
              context.fillStyle = strokeColor;
              context.globalAlpha = 0.95;
              context.textBaseline = "top";
              context.fillText(d.label.trim(), rx + 5, ry + 4, rw - 10);
            }
            context.restore();
          }

          // 0a. Render Fixed-Range Volume Profile ("frvp") drawings anchored strictly to [p1.time, p2.time].
          for (const d of st.drawings) {
            if (d.kind !== "frvp" || !d.p2) continue;
            const x1 = projectTimeToX(ts, st.candles, d.p1.time);
            const x2 = projectTimeToX(ts, st.candles, d.p2.time);
            if (x1 === null || x2 === null) continue;
            const leftX = Math.min(Number(x1), Number(x2));
            const rightX = Math.max(Number(x1), Number(x2));
            const spanW = Math.max(24, rightX - leftX);
            if (leftX > w + 20 || rightX < -20) continue;

            const prof = computeRangeVolumeProfile(
              st.candles,
              d.p1.time,
              d.p2.time,
              32,
            );
            if (!prof || prof.rows.length === 0) continue;

            const yMax = series.priceToCoordinate(
              prof.rows[prof.rows.length - 1].price + prof.stepSize * 0.5,
            );
            const yMin = series.priceToCoordinate(
              prof.rows[0].price - prof.stepSize * 0.5,
            );
            const boxTop =
              yMax !== null && yMin !== null
                ? Math.min(Number(yMax), Number(yMin))
                : 12;
            const boxBot =
              yMax !== null && yMin !== null
                ? Math.max(Number(yMax), Number(yMin))
                : h - 12;
            const isSel = d.id === st.selectedId;
            const maxBarW = Math.min(spanW * 0.72, 160);
            const maxVol = Math.max(1e-9, prof.maxRowVolume);

            context.save();
            // Subtle range boundary bracket
            context.strokeStyle = isSel ? colors.coral : colors.cyan;
            context.globalAlpha = isSel ? 0.85 : 0.4;
            context.lineWidth = isSel ? 1.5 : 1;
            context.setLineDash([3, 3]);
            context.strokeRect(
              leftX,
              boxTop,
              spanW,
              Math.max(8, boxBot - boxTop),
            );
            context.setLineDash([]);

            // 70% Value Area band inside range
            const yVah = series.priceToCoordinate(prof.vah);
            const yVal = series.priceToCoordinate(prof.val);
            if (yVah !== null && yVal !== null) {
              const vaTop = Math.min(Number(yVah), Number(yVal));
              const vaH = Math.max(2, Math.abs(Number(yVal) - Number(yVah)));
              context.fillStyle = colors.cyan;
              context.globalAlpha = 0.07;
              context.fillRect(leftX, vaTop, spanW, vaH);
            }

            // Left-anchored buy/sell horizontal histogram inside the fixed range
            for (const row of prof.rows) {
              const ry = series.priceToCoordinate(row.price);
              if (ry === null || Number(ry) < 0 || Number(ry) > h) continue;
              const yStep = series.priceToCoordinate(
                row.price + Math.max(prof.stepSize, row.price * 0.0005),
              );
              const rowH = Math.max(
                2,
                Math.min(
                  9,
                  yStep !== null ? Math.abs(Number(ry) - Number(yStep)) - 1 : 4,
                ),
              );
              const totW = Math.max(2, (row.totalVol / maxVol) * maxBarW);
              const buyW =
                row.totalVol > 0 ? totW * (row.buyVol / row.totalVol) : 0;
              const sellW = Math.max(0, totW - buyW);
              const alpha = row.isPoc ? 0.88 : row.inValueArea ? 0.56 : 0.25;
              if (buyW > 0) {
                context.fillStyle = colors.ok;
                context.globalAlpha = alpha;
                context.fillRect(
                  leftX + 1,
                  Number(ry) - rowH * 0.5,
                  buyW,
                  rowH,
                );
              }
              if (sellW > 0) {
                context.fillStyle = colors.danger;
                context.globalAlpha = alpha;
                context.fillRect(
                  leftX + 1 + buyW,
                  Number(ry) - rowH * 0.5,
                  sellW,
                  rowH,
                );
              }
            }

            // POC / VAH / VAL horizontal levels across the range
            context.font = "600 9.5px ui-monospace, SFMono-Regular, monospace";
            const yPoc = series.priceToCoordinate(prof.poc);
            if (yPoc !== null && Number(yPoc) >= 6 && Number(yPoc) <= h - 6) {
              context.strokeStyle = colors.warn;
              context.globalAlpha = 0.92;
              context.lineWidth = 1.4;
              context.beginPath();
              context.moveTo(leftX, Number(yPoc));
              context.lineTo(rightX, Number(yPoc));
              context.stroke();
              context.fillStyle = colors.warn;
              context.fillText(
                `POC ${st.formatPrice(prof.poc)}`,
                leftX + 4,
                Math.max(12, Number(yPoc) - 3),
              );
            }
            if (yVah !== null && Number(yVah) >= 6 && Number(yVah) <= h - 6) {
              context.strokeStyle = colors.cyan;
              context.globalAlpha = 0.65;
              context.lineWidth = 1;
              context.setLineDash([3, 3]);
              context.beginPath();
              context.moveTo(leftX, Number(yVah));
              context.lineTo(rightX, Number(yVah));
              context.stroke();
              context.setLineDash([]);
              context.fillStyle = colors.text;
              context.globalAlpha = 0.78;
              context.fillText(
                "VAH",
                Math.max(leftX + 4, rightX - 28),
                Number(yVah) - 3,
              );
            }
            if (yVal !== null && Number(yVal) >= 6 && Number(yVal) <= h - 6) {
              context.strokeStyle = colors.cyan;
              context.globalAlpha = 0.65;
              context.lineWidth = 1;
              context.setLineDash([3, 3]);
              context.beginPath();
              context.moveTo(leftX, Number(yVal));
              context.lineTo(rightX, Number(yVal));
              context.stroke();
              context.setLineDash([]);
              context.fillStyle = colors.text;
              context.globalAlpha = 0.78;
              context.fillText(
                "VAL",
                Math.max(leftX + 4, rightX - 28),
                Number(yVal) - 3,
              );
            }
            context.restore();
          }

          // 0b. Render shaded Long/Short Risk-Reward profit & loss boxes + R:R badge.
          for (const d of st.drawings) {
            if ((d.kind !== "long_rr" && d.kind !== "short_rr") || !d.p2) {
              continue;
            }
            const rrPts = normalizeRiskRewardPoints(
              d.kind === "long_rr" ? "buy" : "sell",
              d.p1,
              d.p2,
              d.p3,
            );
            const x1 = projectTimeToX(ts, st.candles, d.p1.time);
            const x2 = projectTimeToX(ts, st.candles, d.p2.time);
            const yEntry = series.priceToCoordinate(rrPts.entry);
            const yStop = series.priceToCoordinate(rrPts.stop);
            const yTarget = series.priceToCoordinate(rrPts.target);
            if (
              x1 === null ||
              yEntry === null ||
              yStop === null ||
              yTarget === null
            ) {
              continue;
            }
            const rawX1 = Number(x1);
            const rawX2 = x2 !== null ? Number(x2) : rawX1 + 88;
            const leftX = Math.min(rawX1, rawX2);
            const rightX = Math.max(Math.max(rawX1, rawX2), leftX + 56);
            const boxW = Math.min(w - leftX + 20, rightX - leftX);
            if (boxW <= 2 || rightX < -20 || leftX > w + 20) continue;

            const profitTop = Math.min(Number(yEntry), Number(yTarget));
            const profitH = Math.max(
              2,
              Math.abs(Number(yTarget) - Number(yEntry)),
            );
            const lossTop = Math.min(Number(yEntry), Number(yStop));
            const lossH = Math.max(2, Math.abs(Number(yStop) - Number(yEntry)));
            const unitRisk = Math.abs(rrPts.entry - rrPts.stop);
            const rrRatio =
              unitRisk > 0
                ? Math.abs(rrPts.target - rrPts.entry) / unitRisk
                : 0;

            context.save();
            context.fillStyle = colors.ok;
            context.globalAlpha = 0.14;
            context.fillRect(leftX, profitTop, boxW, profitH);
            context.fillStyle = colors.danger;
            context.globalAlpha = 0.14;
            context.fillRect(leftX, lossTop, boxW, lossH);
            context.globalAlpha = 0.72;
            context.strokeStyle = colors.border;
            context.lineWidth = 1;
            context.strokeRect(leftX, profitTop, boxW, profitH);
            context.strokeRect(leftX, lossTop, boxW, lossH);

            const rrBadge = `1 : ${rrRatio.toFixed(2)}`;
            context.font = "600 10px ui-monospace, SFMono-Regular, monospace";
            const badgeW = context.measureText(rrBadge).width + 10;
            const badgeH = 16;
            const badgeX = Math.max(
              4,
              Math.min(w - badgeW - 4, leftX + boxW - badgeW),
            );
            const badgeY = Math.max(
              4,
              Math.min(h - badgeH - 4, Number(yEntry) - badgeH / 2),
            );
            drawRoundedRect(context, badgeX, badgeY, badgeW, badgeH, 4);
            context.fillStyle = colors.surface;
            context.globalAlpha = 0.94;
            context.fill();
            context.strokeStyle = colors.ok;
            context.lineWidth = 1;
            context.stroke();
            context.fillStyle = colors.text;
            context.textBaseline = "middle";
            context.fillText(rrBadge, badgeX + 5, badgeY + badgeH / 2);
            context.restore();
          }

          // 0b2. Render trendline / channel / fib smoothly on canvas during active drag or off-bar TF projection.
          for (const d of st.drawings) {
            if (
              !d.p2 ||
              (d.kind !== "trendline" &&
                d.kind !== "channel" &&
                d.kind !== "fib")
            ) {
              continue;
            }
            const exact1 = ts.timeToCoordinate(d.p1.time as UTCTimestamp);
            const exact2 = ts.timeToCoordinate(d.p2.time as UTCTimestamp);
            const isDraggingThis = st.draggingDrawingId === d.id;
            const needsProjectedFallback = exact1 === null || exact2 === null;
            if (!isDraggingThis && !needsProjectedFallback) continue;
            const x1 = projectTimeToX(ts, st.candles, d.p1.time);
            const y1 = series.priceToCoordinate(d.p1.price);
            const x2 = projectTimeToX(ts, st.candles, d.p2.time);
            const y2 = series.priceToCoordinate(d.p2.price);
            if (x1 === null || y1 === null || x2 === null || y2 === null) {
              continue;
            }
            const nx1 = Number(x1);
            const ny1 = Number(y1);
            const nx2 = Number(x2);
            const ny2 = Number(y2);
            const stStyle = getDrawingStyle(d.id);
            const strokeColor =
              resolveDrawingSwatchColor(stStyle.color) ??
              (d.kind === "fib"
                ? colors.warn
                : d.kind === "channel"
                  ? colors.cyan
                  : colors.coral);
            context.save();
            context.strokeStyle = strokeColor;
            context.lineWidth = stStyle.lineWidth ?? 1.75;
            if (stStyle.lineStyle === "dashed") {
              context.setLineDash([5, 4]);
            }
            if (d.kind === "trendline") {
              context.beginPath();
              context.moveTo(nx1, ny1);
              context.lineTo(nx2, ny2);
              context.stroke();
            } else if (d.kind === "channel") {
              const x3 = d.p3 ? projectTimeToX(ts, st.candles, d.p3.time) : nx2;
              const y3 = d.p3 ? series.priceToCoordinate(d.p3.price) : ny2 + 24;
              const nx3 = x3 !== null ? Number(x3) : nx2;
              const ny3 = y3 !== null ? Number(y3) : ny2 + 24;
              const dx = nx2 - nx1;
              const frac = Math.abs(dx) > 1 ? (nx3 - nx1) / dx : 0.5;
              const baseYAt3 = ny1 + (ny2 - ny1) * frac;
              const dyOff = ny3 - baseYAt3;
              const py1 = ny1 + dyOff;
              const py2 = ny2 + dyOff;
              context.fillStyle = strokeColor;
              context.globalAlpha = 0.12;
              context.beginPath();
              context.moveTo(nx1, ny1);
              context.lineTo(nx2, ny2);
              context.lineTo(nx2, py2);
              context.lineTo(nx1, py1);
              context.closePath();
              context.fill();
              context.globalAlpha = 0.92;
              context.beginPath();
              context.moveTo(nx1, ny1);
              context.lineTo(nx2, ny2);
              context.moveTo(nx1, py1);
              context.lineTo(nx2, py2);
              context.stroke();
            } else if (d.kind === "fib") {
              const leftX = Math.min(nx1, nx2);
              const rightX = Math.max(nx1, nx2);
              const hi = Math.max(ny1, ny2);
              const lo = Math.min(ny1, ny2);
              context.globalAlpha = 0.82;
              for (const ratio of [0, 0.236, 0.382, 0.5, 0.618, 0.786, 1]) {
                const ly = lo + (hi - lo) * ratio;
                context.beginPath();
                context.moveTo(leftX, ly);
                context.lineTo(rightX, ly);
                context.stroke();
              }
            }
            context.restore();
          }

          // 0b3. Render extended multi-point, shape, wave, channel, and annotation studio drawings.
          const studioRC = {
            ctx: context,
            w,
            h,
            ts,
            series,
            candles: st.candles,
            colors,
            selectedId: st.selectedId,
            formatPrice: st.formatPrice,
            projectTimeToX: (timeSec: number) =>
              projectTimeToX(ts, st.candles, timeSec),
            drawRoundedRect,
          };
          for (const d of st.drawings) {
            if (!isStudioCanvasDrawingKind(d.kind)) continue;
            renderStudioDrawing(studioRC, d, false);
          }

          // 0c. Render live rubber-band ghost preview while actively placing a two/three/multi-point tool.
          if (st.ghostDraft) {
            const { kind, p1, p2, p3, points: draftPts } = st.ghostDraft;
            if (isStudioCanvasDrawingKind(kind)) {
              const allPts =
                draftPts && draftPts.length > 0
                  ? draftPts
                  : p3
                    ? [p1, p2, p3]
                    : [p1, p2];
              renderStudioDrawing(
                studioRC,
                {
                  id: "__ghost__",
                  kind: kind as ChartDrawing["kind"],
                  p1: allPts[0],
                  p2: allPts[1],
                  p3: allPts[2],
                  points: allPts,
                },
                true,
              );
              context.save();
              const handleSamples =
                kind === "brush" || kind === "highlighter"
                  ? [allPts[0], allPts[allPts.length - 1]]
                  : allPts;
              for (const pt of handleSamples) {
                const gx = projectTimeToX(ts, st.candles, pt.time);
                const gy = series.priceToCoordinate(pt.price);
                if (gx === null || gy === null) continue;
                context.beginPath();
                context.arc(Number(gx), Number(gy), 4, 0, Math.PI * 2);
                context.fillStyle = colors.coral;
                context.globalAlpha = 1;
                context.fill();
              }
              context.restore();
            } else {
              const x1 = projectTimeToX(ts, st.candles, p1.time);
              const y1 = series.priceToCoordinate(p1.price);
              const x2 = projectTimeToX(ts, st.candles, p2.time);
              const y2 = series.priceToCoordinate(p2.price);
              if (x1 !== null && y1 !== null && x2 !== null && y2 !== null) {
                const nx1 = Number(x1);
                const ny1 = Number(y1);
                const nx2 = Number(x2);
                const ny2 = Number(y2);
                context.save();
                context.setLineDash([5, 4]);
                context.lineWidth = 1.5;
                if (kind === "channel" && p3) {
                  const x3 = projectTimeToX(ts, st.candles, p3.time);
                  const y3 = series.priceToCoordinate(p3.price);
                  const nx3 = x3 !== null ? Number(x3) : nx2;
                  const ny3 = y3 !== null ? Number(y3) : ny2;
                  const dx = nx2 - nx1;
                  const frac = Math.abs(dx) > 1 ? (nx3 - nx1) / dx : 0.5;
                  const baseYAt3 = ny1 + (ny2 - ny1) * frac;
                  const dyOff = ny3 - baseYAt3;
                  const py1 = ny1 + dyOff;
                  const py2 = ny2 + dyOff;
                  context.fillStyle = colors.cyan;
                  context.globalAlpha = 0.12;
                  context.beginPath();
                  context.moveTo(nx1, ny1);
                  context.lineTo(nx2, ny2);
                  context.lineTo(nx2, py2);
                  context.lineTo(nx1, py1);
                  context.closePath();
                  context.fill();
                  context.globalAlpha = 0.92;
                  context.strokeStyle = colors.cyan;
                  context.beginPath();
                  context.moveTo(nx1, ny1);
                  context.lineTo(nx2, ny2);
                  context.moveTo(nx1, py1);
                  context.lineTo(nx2, py2);
                  context.stroke();
                  context.setLineDash([]);
                  context.beginPath();
                  context.arc(nx3, ny3, 4, 0, Math.PI * 2);
                  context.fillStyle = colors.cyan;
                  context.globalAlpha = 1;
                  context.fill();
                } else if (kind === "rect" || kind === "frvp") {
                  const rx = Math.min(nx1, nx2);
                  const ry = Math.min(ny1, ny2);
                  const rw = Math.max(2, Math.abs(nx2 - nx1));
                  const rh = Math.max(2, Math.abs(ny2 - ny1));
                  context.fillStyle =
                    kind === "frvp" ? colors.warn : colors.cyan;
                  context.globalAlpha = 0.14;
                  context.fillRect(rx, ry, rw, rh);
                  context.globalAlpha = 0.9;
                  context.strokeStyle =
                    kind === "frvp" ? colors.warn : colors.cyan;
                  context.strokeRect(rx, ry, rw, rh);
                } else if (kind === "long_rr" || kind === "short_rr") {
                  const rr = normalizeRiskRewardPoints(
                    kind === "long_rr" ? "buy" : "sell",
                    p1,
                    p2,
                  );
                  const yT = series.priceToCoordinate(rr.target);
                  const yS = series.priceToCoordinate(rr.stop);
                  const leftX = Math.min(nx1, nx2);
                  const boxW = Math.max(40, Math.abs(nx2 - nx1));
                  if (yT !== null && yS !== null) {
                    context.fillStyle = colors.ok;
                    context.globalAlpha = 0.14;
                    context.fillRect(
                      leftX,
                      Math.min(ny1, Number(yT)),
                      boxW,
                      Math.max(2, Math.abs(Number(yT) - ny1)),
                    );
                    context.fillStyle = colors.danger;
                    context.globalAlpha = 0.14;
                    context.fillRect(
                      leftX,
                      Math.min(ny1, Number(yS)),
                      boxW,
                      Math.max(2, Math.abs(Number(yS) - ny1)),
                    );
                  }
                  context.globalAlpha = 0.9;
                  context.strokeStyle = colors.text;
                  context.beginPath();
                  context.moveTo(leftX, ny1);
                  context.lineTo(leftX + boxW, ny1);
                  context.stroke();
                } else if (kind === "fib") {
                  const hi = Math.max(ny1, ny2);
                  const lo = Math.min(ny1, ny2);
                  context.strokeStyle = colors.warn;
                  context.globalAlpha = 0.78;
                  for (const ratio of [0, 0.382, 0.5, 0.618, 1]) {
                    const ly = lo + (hi - lo) * ratio;
                    context.beginPath();
                    context.moveTo(Math.min(nx1, nx2), ly);
                    context.lineTo(Math.max(nx1, nx2), ly);
                    context.stroke();
                  }
                } else {
                  context.strokeStyle = colors.coral;
                  context.globalAlpha = 0.9;
                  context.beginPath();
                  context.moveTo(nx1, ny1);
                  context.lineTo(nx2, ny2);
                  context.stroke();
                }
                context.setLineDash([]);
                for (const [ax, ay] of [
                  [nx1, ny1],
                  [nx2, ny2],
                ]) {
                  context.beginPath();
                  context.arc(ax, ay, 4, 0, Math.PI * 2);
                  context.fillStyle = colors.coral;
                  context.globalAlpha = 1;
                  context.fill();
                }
                context.restore();
              }
            }
          }

          // 0d. Render Zoom Box drag overlay.
          if (st.zoomBox) {
            const zx = Math.min(st.zoomBox.x1, st.zoomBox.x2);
            const zy = Math.min(st.zoomBox.y1, st.zoomBox.y2);
            const zw = Math.max(2, Math.abs(st.zoomBox.x2 - st.zoomBox.x1));
            const zh = Math.max(2, Math.abs(st.zoomBox.y2 - st.zoomBox.y1));
            context.save();
            context.fillStyle = colors.cyan;
            context.globalAlpha = 0.14;
            context.fillRect(zx, zy, zw, zh);
            context.globalAlpha = 0.9;
            context.strokeStyle = colors.cyan;
            context.lineWidth = 1.25;
            context.setLineDash([4, 3]);
            context.strokeRect(zx, zy, zw, zh);
            context.setLineDash([]);
            context.restore();
          }

          // 0e. Render interactive AI Chart Range Selection highlight band + draggable edge handles.
          if (st.aiRange) {
            const rStart = Math.min(st.aiRange.startTime, st.aiRange.endTime);
            const rEnd = Math.max(st.aiRange.startTime, st.aiRange.endTime);
            const rx1 = projectTimeToX(ts, st.candles, rStart);
            const rx2 = projectTimeToX(ts, st.candles, rEnd);
            if (rx1 !== null && rx2 !== null) {
              const leftX = Math.min(Number(rx1), Number(rx2));
              const rightX = Math.max(Number(rx1), Number(rx2));
              const bandW = Math.max(4, rightX - leftX);
              context.save();
              const grad = context.createLinearGradient(0, 0, 0, h);
              grad.addColorStop(0, colors.cyan);
              grad.addColorStop(1, colors.coral);
              context.fillStyle = grad;
              context.globalAlpha = 0.11;
              context.fillRect(leftX, 0, bandW, h);

              context.strokeStyle = colors.cyan;
              context.globalAlpha = 0.88;
              context.lineWidth = 1.5;
              context.beginPath();
              context.moveTo(leftX, 0);
              context.lineTo(leftX, h);
              context.moveTo(rightX, 0);
              context.lineTo(rightX, h);
              context.stroke();

              // Draggable vertical pill handles at vertical midpoint
              const midY = Math.max(36, Math.min(h - 36, h * 0.48));
              for (const hx of [leftX, rightX]) {
                if (hx < -12 || hx > w + 12) continue;
                drawRoundedRect(context, hx - 5, midY - 9, 10, 18, 4);
                context.fillStyle = colors.surface;
                context.globalAlpha = 0.96;
                context.fill();
                context.strokeStyle = colors.cyan;
                context.lineWidth = 1.5;
                context.stroke();
              }

              // Bottom axis range timestamp pills
              context.font = "600 10px ui-monospace, SFMono-Regular, monospace";
              for (const [hx, tsVal] of [
                [leftX, rStart],
                [rightX, rEnd],
              ] as const) {
                if (hx < -40 || hx > w + 40) continue;
                const label = formatAxisRangeStamp(tsVal);
                const pw = context.measureText(label).width + 12;
                const ph = 18;
                const px = Math.max(4, Math.min(w - pw - 4, hx - pw / 2));
                const py = Math.max(4, h - ph - 4);
                drawRoundedRect(context, px, py, pw, ph, 4);
                context.fillStyle = colors.surface;
                context.globalAlpha = 0.96;
                context.fill();
                context.strokeStyle = colors.cyan;
                context.lineWidth = 1;
                context.stroke();
                context.fillStyle = colors.text;
                context.textBaseline = "middle";
                context.fillText(label, px + 6, py + ph / 2);
              }
              context.restore();
            }
          }

          // 0f. Render compact circular B/S closed & live fill badges stacked cleanly above bars.
          if (st.closedTradeBadges && st.closedTradeBadges.length > 0) {
            const placed = computeClosedTradeBadgeScreenPositions(
              st.closedTradeBadges,
              ts,
              series,
              st.candles,
              h,
            );
            context.save();
            context.font = "700 9.5px ui-sans-serif, system-ui, sans-serif";
            context.textAlign = "center";
            context.textBaseline = "middle";
            for (const item of placed) {
              if (item.x < -12 || item.x > w + 12) continue;
              const isBuy = item.badge.side === "buy";
              const isHover = item.badge.id === st.hoveredBadgeId;
              const rad = isHover ? 8.5 : 7.5;
              context.beginPath();
              context.arc(item.x, item.y, rad, 0, Math.PI * 2);
              context.fillStyle = isBuy ? colors.ok : colors.danger;
              context.globalAlpha = isHover ? 1 : 0.94;
              context.fill();
              if (isHover) {
                context.strokeStyle = colors.text;
                context.lineWidth = 1.4;
                context.stroke();
              }
              context.fillStyle = "#FFFFFF";
              context.fillText(isBuy ? "B" : "S", item.x, item.y + 0.5);
            }
            context.restore();
          }

          // 1. Render text note annotations.
          for (const d of st.drawings) {
            if (d.kind !== "text") continue;
            const x = projectTimeToX(ts, st.candles, d.p1.time);
            const y = series.priceToCoordinate(d.p1.price);
            if (x === null || y === null) continue;
            if (x < -120 || x > w + 120 || y < -40 || y > h + 40) continue;

            const isSel = d.id === st.selectedId;
            const text = (d.label || "Note").trim() || "Note";
            context.font =
              "600 11px Inter, ui-sans-serif, system-ui, sans-serif";
            const metrics = context.measureText(text);
            const padX = 7;
            const boxW = Math.min(200, metrics.width + padX * 2);
            const boxH = 22;
            const boxX = Math.max(4, Math.min(w - boxW - 4, Number(x) + 6));
            const boxY = Math.max(4, Math.min(h - boxH - 4, Number(y) - 11));

            const stStyle = getDrawingStyle(d.id);
            const customColor = resolveDrawingSwatchColor(stStyle.color);
            drawRoundedRect(context, boxX, boxY, boxW, boxH, 5);
            context.fillStyle = colors.raised;
            context.globalAlpha = 0.94;
            context.fill();
            context.lineWidth = stStyle.lineWidth ?? (isSel ? 1.5 : 1);
            context.strokeStyle =
              customColor ?? (isSel ? colors.coral : colors.border);
            context.stroke();

            // Anchor dot
            context.beginPath();
            context.arc(
              Number(x),
              Number(y),
              isSel ? 4.5 : 3.5,
              0,
              Math.PI * 2,
            );
            context.fillStyle =
              customColor ?? (isSel ? colors.coral : colors.warn);
            context.fill();

            // Text
            context.fillStyle = colors.text;
            context.textBaseline = "middle";
            context.fillText(
              text,
              boxX + padX,
              boxY + boxH / 2,
              boxW - padX * 2,
            );
          }

          // 2. Render active Measure / Ruler overlay.
          if (st.measureBox) {
            const { p1, p2 } = st.measureBox;
            const x1 = projectTimeToX(ts, st.candles, p1.time);
            const y1 = series.priceToCoordinate(p1.price);
            const x2 = projectTimeToX(ts, st.candles, p2.time);
            const y2 = series.priceToCoordinate(p2.price);
            if (x1 !== null && y1 !== null && x2 !== null && y2 !== null) {
              const rx = Math.min(Number(x1), Number(x2));
              const ry = Math.min(Number(y1), Number(y2));
              const rw = Math.max(1, Math.abs(Number(x2) - Number(x1)));
              const rh = Math.max(1, Math.abs(Number(y2) - Number(y1)));
              const delta = computeMeasureDelta(st.candles, p1, p2);
              const isPos = delta.priceDelta >= 0;
              const accent = isPos ? colors.ok : colors.danger;

              context.save();
              context.fillStyle = accent;
              context.globalAlpha = 0.12;
              context.fillRect(rx, ry, rw, rh);
              context.globalAlpha = 0.85;
              context.strokeStyle = accent;
              context.lineWidth = 1;
              context.setLineDash([4, 3]);
              context.strokeRect(rx, ry, rw, rh);
              context.setLineDash([]);

              const sign = delta.priceDelta >= 0 ? "+" : "-";
              const pctSign = delta.pctDelta >= 0 ? "+" : "";
              const summary = `${sign}${st.formatPrice(Math.abs(delta.priceDelta))} (${pctSign}${delta.pctDelta.toFixed(2)}%) · ${delta.barCount}b · ${formatMeasureDuration(delta.durationSec)}`;
              context.font =
                "600 10.5px ui-monospace, SFMono-Regular, monospace";
              const tw = context.measureText(summary).width;
              const pillW = tw + 14;
              const pillH = 20;
              const pillX = Math.max(
                4,
                Math.min(w - pillW - 4, rx + rw / 2 - pillW / 2),
              );
              const pillY =
                ry > pillH + 6
                  ? ry - pillH - 4
                  : Math.min(h - pillH - 4, ry + rh + 4);

              drawRoundedRect(context, pillX, pillY, pillW, pillH, 5);
              context.fillStyle = colors.surface;
              context.globalAlpha = 0.94;
              context.fill();
              context.strokeStyle = accent;
              context.lineWidth = 1;
              context.stroke();
              context.fillStyle = colors.text;
              context.textBaseline = "middle";
              context.fillText(summary, pillX + 7, pillY + pillH / 2);
              context.restore();
            }
          }

          // 3. Render drag anchor handles on currently selected drawing.
          if (st.selectedId) {
            const sel = st.drawings.find((d) => d.id === st.selectedId);
            if (sel) {
              const allPts = getDrawingPoints(sel);
              const pts: DrawingTimePoint[] =
                (sel.kind === "brush" || sel.kind === "highlighter") &&
                allPts.length > 3
                  ? [
                      allPts[0],
                      allPts[Math.floor(allPts.length / 2)],
                      allPts[allPts.length - 1],
                    ]
                  : allPts;
              for (const pt of pts) {
                const hx = projectTimeToX(ts, st.candles, pt.time);
                const hy = series.priceToCoordinate(pt.price);
                if (hx === null || hy === null) continue;
                if (hx < -12 || hx > w + 12 || hy < -12 || hy > h + 12)
                  continue;
                context.beginPath();
                context.arc(Number(hx), Number(hy), 5.5, 0, Math.PI * 2);
                context.fillStyle = colors.surface;
                context.globalAlpha = 1;
                context.fill();
                context.lineWidth = 2;
                context.strokeStyle = colors.coral;
                context.stroke();
              }
            }
          }

          // 3b. Render Session Breaks (UTC midnight day dividers on intraday timeframes).
          if (st.sessionBreaks?.enabled && st.candles.length >= 2) {
            const stepSec = Math.max(
              1,
              st.candles[st.candles.length - 1].time -
                st.candles[st.candles.length - 2].time,
            );
            if (stepSec < 86400) {
              context.save();
              context.strokeStyle = st.sessionBreaks.color || colors.cyan;
              context.globalAlpha = 0.28;
              context.lineWidth = 1;
              if (st.sessionBreaks.style === "dotted") {
                context.setLineDash([2, 3]);
              } else if (st.sessionBreaks.style === "dashed") {
                context.setLineDash([4, 4]);
              } else {
                context.setLineDash([]);
              }
              let prevDay = Math.floor(st.candles[0].time / 86400);
              for (let i = 1; i < st.candles.length; i += 1) {
                const curDay = Math.floor(st.candles[i].time / 86400);
                if (curDay !== prevDay) {
                  prevDay = curDay;
                  const sx = ts.timeToCoordinate(
                    st.candles[i].time as UTCTimestamp,
                  );
                  if (sx !== null && Number(sx) >= 0 && Number(sx) <= w) {
                    context.beginPath();
                    context.moveTo(Number(sx), 0);
                    context.lineTo(Number(sx), h);
                    context.stroke();
                  }
                }
              }
              context.restore();
            }
          }

          // 4. Render Economic Calendar vertical catalyst lines (including future events projected past last candle).
          if (
            st.calendarEvents &&
            st.calendarEvents.length > 0 &&
            st.candles.length >= 2
          ) {
            const lastCandle = st.candles[st.candles.length - 1];
            const prevCandle = st.candles[st.candles.length - 2];
            const barStepSec = Math.max(10, lastCandle.time - prevCandle.time);
            const xLast = ts.timeToCoordinate(lastCandle.time as UTCTimestamp);
            const xPrev = ts.timeToCoordinate(prevCandle.time as UTCTimestamp);
            const pxPerBar =
              xLast !== null && xPrev !== null && Number(xLast) > Number(xPrev)
                ? Number(xLast) - Number(xPrev)
                : 8;

            // Anchor macro calendar pills along the bottom edge (just above the time axis)
            // so they never collide with the top-left OHLC legend, pin counter, or bar countdown,
            // and stagger horizontally overlapping pills upward cleanly.
            const placedRows: Array<Array<{ left: number; right: number }>> = [
              [],
              [],
            ];
            for (const ev of st.calendarEvents) {
              let xCoord: number | null = ts.timeToCoordinate(
                ev.time as UTCTimestamp,
              );
              if (
                xCoord === null &&
                xLast !== null &&
                ev.time > lastCandle.time
              ) {
                const barsAhead = (ev.time - lastCandle.time) / barStepSec;
                xCoord = Number(xLast) + barsAhead * pxPerBar;
              }
              if (xCoord === null || xCoord < -40 || xCoord > w + 40) continue;

              const color = ev.impact === "high" ? colors.danger : colors.warn;
              const pillText = ev.shortLabel || "MACRO";
              context.save();
              context.font = "600 10px ui-monospace, SFMono-Regular, monospace";
              const tw = context.measureText(pillText).width;
              const pillW = tw + 10;
              const pillH = 16;
              const pillX = Math.max(
                4,
                Math.min(w - pillW - 4, xCoord - pillW / 2),
              );
              const pillRight = pillX + pillW;

              let rowIdx = -1;
              for (let r = 0; r < placedRows.length; r += 1) {
                const collides = placedRows[r].some(
                  (slot) => pillX < slot.right + 4 && pillRight + 4 > slot.left,
                );
                if (!collides) {
                  rowIdx = r;
                  placedRows[r].push({ left: pillX, right: pillRight });
                  break;
                }
              }

              const pillY =
                rowIdx >= 0 ? h - pillH - 6 - rowIdx * (pillH + 4) : h - 6;

              if (st.showEventBreaks !== false) {
                context.strokeStyle = color;
                context.globalAlpha = 0.5;
                context.lineWidth = 1;
                context.setLineDash([3, 3]);
                context.beginPath();
                context.moveTo(xCoord, 22);
                context.lineTo(xCoord, Math.max(22, pillY));
                context.stroke();
                context.setLineDash([]);
              }

              if (rowIdx >= 0 && pillY >= 24) {
                drawRoundedRect(context, pillX, pillY, pillW, pillH, 4);
                context.fillStyle = colors.surface;
                context.globalAlpha = 0.92;
                context.fill();
                context.strokeStyle = color;
                context.lineWidth = 1;
                context.stroke();
                context.fillStyle = color;
                context.textBaseline = "middle";
                context.fillText(pillText, pillX + 5, pillY + pillH / 2);
              }
              context.restore();
            }
          }

          // 5. Render Aggregated Liquidation Heatmap full-width magnet bands + left-edge intensity badges
          // (anchored on the left so it never collides with right-edge Volume Profile / TPO).
          if (
            st.estimatedLiqMap &&
            st.estimatedLiqMap.buckets.length > 0 &&
            st.estimatedLiqMap.maxBucketUsd > 0
          ) {
            const liqMapStyle = getLayerStyle("estimatedLiqMap");
            const snap = st.estimatedLiqMap;
            const maxUsd = snap.maxBucketUsd;
            const stepPx = snap.bucketStep ?? snap.markPrice * 0.005;
            const leftBarMaxW = Math.min(86, w * 0.18);

            // Identify top 3 un-swept magnet buckets for concise left-edge callout badges.
            const topMagnetPrices = new Set(
              [...snap.buckets]
                .filter((b) => !b.swept && b.longLiqUsd + b.shortLiqUsd > 0)
                .sort(
                  (a, b) =>
                    b.longLiqUsd +
                    b.shortLiqUsd -
                    (a.longLiqUsd + a.shortLiqUsd),
                )
                .slice(0, 3)
                .map((b) => b.price),
            );

            const fmtLiq = (v: number) =>
              v >= 1e9
                ? `$${(v / 1e9).toFixed(1)}B`
                : v >= 1e6
                  ? `$${(v / 1e6).toFixed(1)}M`
                  : `$${(v / 1e3).toFixed(0)}K`;

            context.save();
            context.font = "600 9.5px ui-monospace, SFMono-Regular, monospace";
            for (const b of snap.buckets) {
              const total = b.longLiqUsd + b.shortLiqUsd;
              if (total <= 0) continue;
              const yCoord = series.priceToCoordinate(b.price);
              if (
                yCoord === null ||
                Number(yCoord) < -8 ||
                Number(yCoord) > h + 8
              ) {
                continue;
              }
              const yNext = series.priceToCoordinate(b.price + stepPx);
              const bandH = Math.max(
                3,
                Math.min(
                  14,
                  yNext !== null ? Math.abs(Number(yCoord) - Number(yNext)) : 6,
                ),
              );
              const intensity =
                typeof b.intensity === "number" && b.intensity > 0
                  ? b.intensity
                  : total / maxUsd;
              if (
                intensity < 0.08 &&
                !(b.realizedCount && b.realizedCount > 0)
              ) {
                continue;
              }
              const isLong = b.longLiqUsd >= b.shortLiqUsd;
              // Full-width horizontal magnet wash (hotter amber/gold for intense clusters, faint if already swept)
              const baseCol =
                liqMapStyle.color ||
                (intensity >= 0.65 && !b.swept
                  ? colors.warn
                  : isLong
                    ? colors.ok
                    : colors.danger);
              const washAlpha =
                (b.swept ? 0.03 + intensity * 0.04 : 0.04 + intensity * 0.16) *
                liqMapStyle.opacity;
              context.fillStyle = baseCol;
              context.globalAlpha = washAlpha;
              context.fillRect(0, Number(yCoord) - bandH * 0.5, w, bandH);

              // Left-edge intensity bar
              const barW = Math.max(4, intensity * leftBarMaxW);
              context.fillStyle =
                liqMapStyle.color || (isLong ? colors.ok : colors.danger);
              context.globalAlpha =
                (b.swept ? 0.18 : 0.25 + intensity * 0.45) *
                liqMapStyle.opacity;
              context.fillRect(
                4,
                Number(yCoord) - bandH * 0.4,
                barW,
                Math.max(2, bandH * 0.8),
              );

              // Realized multi-venue forced liquidations tick on the left meter
              const realUsd =
                (b.realizedLongLiqUsd ?? 0) + (b.realizedShortLiqUsd ?? 0);
              if (realUsd > 0) {
                context.fillStyle = colors.warn;
                context.globalAlpha = 0.92 * liqMapStyle.opacity;
                context.fillRect(2, Number(yCoord) - 2, 3, 4);
              }

              // Top-3 magnet callout badges
              if (
                liqMapStyle.showLabels &&
                topMagnetPrices.has(b.price) &&
                Number(yCoord) > 16 &&
                Number(yCoord) < h - 16
              ) {
                const tag = `${b.tierLabel ? `${b.tierLabel} ` : ""}${fmtLiq(total)}${realUsd > 0 ? ` · ⚡${fmtLiq(realUsd)}` : ""}`;
                const tw = context.measureText(tag).width;
                const tx = 8 + barW;
                context.fillStyle = colors.surface;
                context.globalAlpha = 0.84 * liqMapStyle.opacity;
                context.fillRect(tx - 2, Number(yCoord) - 6, tw + 6, 12);
                context.fillStyle = baseCol;
                context.globalAlpha = 0.95 * liqMapStyle.opacity;
                context.fillText(tag, tx + 1, Number(yCoord) + 3);
              }
            }
            context.restore();
          }

          // 6. Render Active Trading Task decision pins & grid ladders.
          if (st.taskOverlays && st.taskOverlays.length > 0) {
            const placeLabel = createTaskLabelLayout(w);
            for (const tk of st.taskOverlays) {
              if (tk.gridLevels && tk.gridLevels.length > 0) {
                for (let gi = 0; gi < tk.gridLevels.length; gi += 1) {
                  const lvl = tk.gridLevels[gi];
                  const gy = series.priceToCoordinate(lvl.price);
                  if (gy === null || Number(gy) < 0 || Number(gy) > h) continue;
                  const yNum = Number(gy);
                  const strokeCol =
                    lvl.side === "buy" ? colors.ok : colors.danger;
                  context.save();
                  context.strokeStyle = strokeCol;
                  context.globalAlpha = 0.55;
                  context.lineWidth = 1;
                  context.setLineDash([4, 4]);
                  context.beginPath();
                  context.moveTo(0, yNum);
                  context.lineTo(w, yNum);
                  context.stroke();
                  context.setLineDash([]);
                  if (
                    gi === 0 ||
                    gi === tk.gridLevels.length - 1 ||
                    gi % 2 === 0
                  ) {
                    const tag = `${lvl.side === "buy" ? "GRID B" : "GRID S"} ${st.formatPrice(lvl.price)}`;
                    context.font =
                      "600 9.5px ui-monospace, SFMono-Regular, monospace";
                    const tagW = context.measureText(tag).width + 8;
                    const tagX = Math.max(4, w - tagW - 6);
                    drawRoundedRect(context, tagX, yNum - 8, tagW, 14, 3);
                    context.fillStyle = colors.surface;
                    context.globalAlpha = 0.9;
                    context.fill();
                    context.strokeStyle = strokeCol;
                    context.lineWidth = 0.8;
                    context.stroke();
                    context.fillStyle = strokeCol;
                    context.textBaseline = "middle";
                    context.fillText(tag, tagX + 4, yNum - 1);
                  }
                  context.restore();
                }
              }

              const runX =
                tk.lastRunAt && tk.lastRunAt > 0
                  ? ts.timeToCoordinate(tk.lastRunAt as UTCTimestamp)
                  : null;
              const pillLabel = tk.decisionSummary
                ? `BOT · ${tk.name} (${tk.decisionSummary})`
                : `BOT · ${tk.name}`;
              context.save();
              context.font = "600 10px ui-monospace, SFMono-Regular, monospace";
              if (w <= 24) {
                context.restore();
                continue;
              }
              const pillW = Math.min(
                210,
                w - 12,
                context.measureText(pillLabel).width + 12,
              );
              const pillH = 16;
              const vx =
                runX !== null && Number(runX) >= 8 && Number(runX) <= w - 40
                  ? Number(runX)
                  : undefined;
              const { x: pillX, y: pillY } = placeLabel(pillW, vx);
              if (vx !== undefined) {
                context.strokeStyle = colors.coral;
                context.globalAlpha = 0.42;
                context.lineWidth = 1;
                context.setLineDash([2, 3]);
                context.beginPath();
                context.moveTo(vx, pillY);
                context.lineTo(vx, h);
                context.stroke();
                context.setLineDash([]);
              }
              drawRoundedRect(context, pillX, pillY, pillW, pillH, 4);
              context.fillStyle = colors.surface;
              context.globalAlpha = 0.92;
              context.fill();
              context.strokeStyle =
                tk.status === "active" ? colors.coral : colors.warn;
              context.lineWidth = 1;
              context.stroke();
              context.fillStyle = colors.text;
              context.textBaseline = "middle";
              context.fillText(
                pillLabel,
                pillX + 6,
                pillY + pillH / 2,
                pillW - 12,
              );
              context.restore();
            }
          }

          // 7. Render Active Grid Trade Plan full ladders (all 2..20 rungs).
          if (st.planGridLadders && st.planGridLadders.length > 0) {
            for (const grid of st.planGridLadders) {
              const midIdx = Math.floor(grid.levels.length / 2);
              for (let gi = 0; gi < grid.levels.length; gi += 1) {
                const lvl = grid.levels[gi];
                const gy = series.priceToCoordinate(lvl.price);
                if (gy === null || Number(gy) < 0 || Number(gy) > h) continue;
                const yNum = Number(gy);
                const strokeCol =
                  lvl.side === "buy" ? colors.ok : colors.danger;
                context.save();
                context.strokeStyle = strokeCol;
                context.globalAlpha =
                  gi === 0 || gi === grid.levels.length - 1 ? 0.72 : 0.44;
                context.lineWidth =
                  gi === 0 || gi === grid.levels.length - 1 ? 1.2 : 1;
                context.setLineDash([4, 4]);
                context.beginPath();
                context.moveTo(0, yNum);
                context.lineTo(w, yNum);
                context.stroke();
                context.setLineDash([]);
                if (gi === midIdx) {
                  context.font =
                    "600 9.5px ui-monospace, SFMono-Regular, monospace";
                  const tagW = context.measureText(grid.label).width + 10;
                  const tagX = Math.max(4, w - tagW - 6);
                  drawRoundedRect(context, tagX, yNum - 8, tagW, 15, 3);
                  context.fillStyle = colors.surface;
                  context.globalAlpha = 0.92;
                  context.fill();
                  context.strokeStyle = colors.cyan;
                  context.lineWidth = 0.9;
                  context.stroke();
                  context.fillStyle = colors.text;
                  context.textBaseline = "middle";
                  context.fillText(grid.label, tagX + 5, yNum - 0.5);
                }
                context.restore();
              }
            }
          }

          // 8. Render Active TWAP slice ticks & progress pill.
          if (st.planTwapOverlays && st.planTwapOverlays.length > 0) {
            const list = st.candles;
            const lastBar = list.length > 0 ? list[list.length - 1] : null;
            const prevBar = list.length > 1 ? list[list.length - 2] : null;
            const stepSec =
              lastBar && prevBar && lastBar.time > prevBar.time
                ? lastBar.time - prevBar.time
                : 3600;
            const lastX = lastBar
              ? ts.timeToCoordinate(lastBar.time as UTCTimestamp)
              : null;
            const prevX = prevBar
              ? ts.timeToCoordinate(prevBar.time as UTCTimestamp)
              : null;
            const pxPerSec =
              lastX !== null && prevX !== null && stepSec > 0
                ? Math.max(0.0001, (Number(lastX) - Number(prevX)) / stepSec)
                : 0;
            for (const tw of st.planTwapOverlays) {
              const sideCol = tw.side === "buy" ? colors.ok : colors.danger;
              const maxSlices = Math.min(24, Math.max(2, tw.slices));
              for (let si = 0; si < maxSlices; si += 1) {
                const sliceTs = tw.createdAtSec + si * tw.intervalSec;
                let sx = ts.timeToCoordinate(sliceTs as UTCTimestamp);
                if (sx === null && lastBar && lastX !== null && pxPerSec > 0) {
                  const proj =
                    Number(lastX) + (sliceTs - lastBar.time) * pxPerSec;
                  if (proj >= 0 && proj <= w) {
                    sx = proj as unknown as typeof sx;
                  }
                }
                if (sx === null) continue;
                const xNum = Number(sx);
                if (xNum < 0 || xNum > w) continue;
                const filled = si < tw.slicesFilled;
                context.save();
                context.strokeStyle = filled ? sideCol : colors.warn;
                context.globalAlpha = filled ? 0.65 : 0.35;
                context.lineWidth = 1;
                if (!filled) context.setLineDash([2, 3]);
                context.beginPath();
                context.moveTo(xNum, h - 18);
                context.lineTo(xNum, h);
                context.stroke();
                context.restore();
              }
              if ((tw.avgFillPrice ?? 0) > 0) {
                const ay = series.priceToCoordinate(tw.avgFillPrice!);
                if (ay !== null && Number(ay) >= 0 && Number(ay) <= h) {
                  const yNum = Number(ay);
                  const pill = `TWAP ${tw.side === "buy" ? "B" : "S"} ${tw.slicesFilled}/${tw.slices}`;
                  context.save();
                  context.strokeStyle = sideCol;
                  context.globalAlpha = 0.7;
                  context.lineWidth = 1;
                  context.setLineDash([6, 3]);
                  context.beginPath();
                  context.moveTo(0, yNum);
                  context.lineTo(w, yNum);
                  context.stroke();
                  context.setLineDash([]);
                  context.font =
                    "600 9.5px ui-monospace, SFMono-Regular, monospace";
                  const tagW = context.measureText(pill).width + 10;
                  const tagX = Math.max(4, w - tagW - 6);
                  drawRoundedRect(context, tagX, yNum - 8, tagW, 15, 3);
                  context.fillStyle = colors.surface;
                  context.globalAlpha = 0.92;
                  context.fill();
                  context.strokeStyle = sideCol;
                  context.lineWidth = 0.9;
                  context.stroke();
                  context.fillStyle = sideCol;
                  context.textBaseline = "middle";
                  context.fillText(pill, tagX + 5, yNum - 0.5);
                  context.restore();
                }
              }
            }
          }

          const layer = self.marketLayer;
          if (layer && st.candles.length) {
            context.save();
            layer.overlay.draw({
              ctx: context,
              w,
              h,
              colors,
              x: (time) => projectTimeToX(ts, st.candles, time),
              y: (price) => series.priceToCoordinate(price),
              positions: layer.positions,
              orders: layer.orders,
              closed: layer.closed,
            });
            context.restore();
          }
          context.restore();
        });
      },
    };

    this.view = {
      zOrder(): PrimitivePaneViewZOrder {
        return "top";
      },
      renderer() {
        return renderer;
      },
    };
  }

  attached(param: SeriesAttachedParameter<Time>) {
    this._attached = param;
  }

  detached() {
    this._attached = null;
  }

  setState(next: ChartDrawingsOverlayState) {
    this.state = next;
    this._attached?.requestUpdate();
  }

  repaint() {
    this._attached?.requestUpdate();
  }

  updateAllViews() {}

  paneViews(): readonly IPrimitivePaneView[] {
    return [this.view];
  }
}
