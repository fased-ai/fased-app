import type { ISeriesApi, Time } from "lightweight-charts";
import type { Candle, ChartDrawing, DrawingToolMode } from "../../market-data";
import { TRADING_STAMPS, type TradingStampId } from "./drawing-catalog";
import {
  FIB_CHANNEL_RATIOS,
  HEAD_SHOULDERS_LABELS,
  WAVE_CORRECTION_LABELS,
  WAVE_IMPULSE_LABELS,
  XABCD_LABELS,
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
} from "./drawing-geometry";
import { getDrawingStyle, resolveDrawingSwatchColor } from "./drawing-styles";
import {
  computeMeasureDelta,
  formatMeasureDuration,
  type DrawingTimePoint,
} from "./drawing-tools";

export interface StudioOverlayColors {
  text: string;
  surface: string;
  raised: string;
  coral: string;
  cyan: string;
  ok: string;
  danger: string;
  warn: string;
  border: string;
}

export interface StudioRenderContext {
  ctx: CanvasRenderingContext2D;
  w: number;
  h: number;
  ts: { timeToCoordinate: (time: Time) => number | null };
  series: ISeriesApi<any, Time>;
  candles: readonly Candle[];
  colors: StudioOverlayColors;
  selectedId: string | null;
  formatPrice: (price: number) => string;
  projectTimeToX: (timeSec: number) => number | null;
  drawRoundedRect: (
    ctx: CanvasRenderingContext2D,
    x: number,
    y: number,
    w: number,
    h: number,
    r: number,
  ) => void;
}

function drawArrowHead(
  ctx: CanvasRenderingContext2D,
  fromX: number,
  fromY: number,
  toX: number,
  toY: number,
  size = 10,
) {
  const angle = Math.atan2(toY - fromY, toX - fromX);
  ctx.beginPath();
  ctx.moveTo(toX, toY);
  ctx.lineTo(
    toX - size * Math.cos(angle - Math.PI / 6),
    toY - size * Math.sin(angle - Math.PI / 6),
  );
  ctx.lineTo(
    toX - size * Math.cos(angle + Math.PI / 6),
    toY - size * Math.sin(angle + Math.PI / 6),
  );
  ctx.closePath();
  ctx.fill();
}

function drawBadgePill(
  rc: StudioRenderContext,
  text: string,
  cx: number,
  cy: number,
  accent: string,
) {
  const { ctx, w, h, colors, drawRoundedRect } = rc;
  ctx.save();
  ctx.font = "600 10px ui-monospace, SFMono-Regular, monospace";
  const tw = ctx.measureText(text).width;
  const pw = tw + 10;
  const ph = 16;
  const px = Math.max(4, Math.min(w - pw - 4, cx - pw / 2));
  const py = Math.max(4, Math.min(h - ph - 4, cy - ph / 2));
  drawRoundedRect(ctx, px, py, pw, ph, 4);
  ctx.fillStyle = colors.surface;
  ctx.globalAlpha = 0.94;
  ctx.fill();
  ctx.strokeStyle = accent;
  ctx.lineWidth = 1;
  ctx.stroke();
  ctx.fillStyle = colors.text;
  ctx.textBaseline = "middle";
  ctx.fillText(text, px + 5, py + ph / 2);
  ctx.restore();
}

function drawVertexTag(
  rc: StudioRenderContext,
  label: string,
  x: number,
  y: number,
  accent: string,
  above: boolean,
) {
  const { ctx, colors } = rc;
  const offsetY = above ? y - 14 : y + 14;
  ctx.save();
  ctx.font = "700 9.5px ui-monospace, SFMono-Regular, monospace";
  const tw = ctx.measureText(label).width;
  const r = Math.max(8, tw / 2 + 4);
  ctx.beginPath();
  ctx.arc(x, offsetY, r, 0, Math.PI * 2);
  ctx.fillStyle = colors.surface;
  ctx.globalAlpha = 0.94;
  ctx.fill();
  ctx.strokeStyle = accent;
  ctx.lineWidth = 1.2;
  ctx.stroke();
  ctx.fillStyle = colors.text;
  ctx.textAlign = "center";
  ctx.textBaseline = "middle";
  ctx.fillText(label, x, offsetY);
  ctx.restore();
}

function drawVectorStampGlyph(
  ctx: CanvasRenderingContext2D,
  stamp: TradingStampId,
  cx: number,
  cy: number,
  color: string,
) {
  ctx.save();
  ctx.strokeStyle = color;
  ctx.fillStyle = color;
  ctx.lineWidth = 1.6;
  ctx.lineCap = "round";
  ctx.lineJoin = "round";
  switch (stamp) {
    case "bull":
      ctx.beginPath();
      ctx.moveTo(cx - 5, cy + 3);
      ctx.lineTo(cx, cy - 4);
      ctx.lineTo(cx + 5, cy + 3);
      ctx.stroke();
      ctx.beginPath();
      ctx.moveTo(cx - 3, cy + 5);
      ctx.lineTo(cx, cy + 1);
      ctx.lineTo(cx + 3, cy + 5);
      ctx.stroke();
      break;
    case "bear":
      ctx.beginPath();
      ctx.moveTo(cx - 5, cy - 3);
      ctx.lineTo(cx, cy + 4);
      ctx.lineTo(cx + 5, cy - 3);
      ctx.stroke();
      ctx.beginPath();
      ctx.moveTo(cx - 3, cy - 5);
      ctx.lineTo(cx, cy - 1);
      ctx.lineTo(cx + 3, cy - 5);
      ctx.stroke();
      break;
    case "target":
      ctx.beginPath();
      ctx.arc(cx, cy, 5.5, 0, Math.PI * 2);
      ctx.stroke();
      ctx.beginPath();
      ctx.arc(cx, cy, 2, 0, Math.PI * 2);
      ctx.fill();
      break;
    case "flag":
      ctx.beginPath();
      ctx.moveTo(cx - 3, cy + 5);
      ctx.lineTo(cx - 3, cy - 5);
      ctx.lineTo(cx + 5, cy - 2);
      ctx.lineTo(cx - 3, cy + 1);
      ctx.stroke();
      break;
    case "warning":
      ctx.beginPath();
      ctx.moveTo(cx, cy - 5.5);
      ctx.lineTo(cx + 5.5, cy + 4.5);
      ctx.lineTo(cx - 5.5, cy + 4.5);
      ctx.closePath();
      ctx.stroke();
      ctx.beginPath();
      ctx.moveTo(cx, cy - 1.5);
      ctx.lineTo(cx, cy + 1.5);
      ctx.stroke();
      break;
    case "star": {
      ctx.beginPath();
      for (let i = 0; i < 10; i++) {
        const rad = i % 2 === 0 ? 6 : 2.6;
        const ang = -Math.PI / 2 + (i * Math.PI) / 5;
        const sx = cx + Math.cos(ang) * rad;
        const sy = cy + Math.sin(ang) * rad;
        if (i === 0) ctx.moveTo(sx, sy);
        else ctx.lineTo(sx, sy);
      }
      ctx.closePath();
      ctx.stroke();
      break;
    }
    case "lightning":
      ctx.beginPath();
      ctx.moveTo(cx + 1, cy - 6);
      ctx.lineTo(cx - 4, cy + 1);
      ctx.lineTo(cx, cy + 1);
      ctx.lineTo(cx - 1, cy + 6);
      ctx.lineTo(cx + 4, cy - 1);
      ctx.lineTo(cx, cy - 1);
      ctx.closePath();
      ctx.fill();
      break;
    case "check":
      ctx.beginPath();
      ctx.moveTo(cx - 5, cy);
      ctx.lineTo(cx - 1.5, cy + 4);
      ctx.lineTo(cx + 5, cy - 4);
      ctx.stroke();
      break;
    case "cross":
      ctx.beginPath();
      ctx.moveTo(cx - 4.5, cy - 4.5);
      ctx.lineTo(cx + 4.5, cy + 4.5);
      ctx.moveTo(cx + 4.5, cy - 4.5);
      ctx.lineTo(cx - 4.5, cy + 4.5);
      ctx.stroke();
      break;
    case "breakout":
      ctx.beginPath();
      ctx.moveTo(cx - 5, cy + 4);
      ctx.lineTo(cx + 4, cy - 5);
      ctx.stroke();
      drawArrowHead(ctx, cx - 5, cy + 4, cx + 5, cy - 5, 6);
      break;
    case "whale":
      ctx.fillRect(cx - 5, cy + 1, 2.5, 4);
      ctx.fillRect(cx - 1.2, cy - 2, 2.5, 7);
      ctx.fillRect(cx + 2.6, cy - 5, 2.5, 10);
      break;
    case "liquidity":
    default:
      ctx.beginPath();
      ctx.moveTo(cx, cy - 5.5);
      ctx.lineTo(cx + 5.5, cy);
      ctx.lineTo(cx, cy + 5.5);
      ctx.lineTo(cx - 5.5, cy);
      ctx.closePath();
      ctx.stroke();
      break;
  }
  ctx.restore();
}

function projectPoints(
  rc: StudioRenderContext,
  pts: readonly DrawingTimePoint[],
): Array<{ x: number; y: number; pt: DrawingTimePoint }> {
  const out: Array<{ x: number; y: number; pt: DrawingTimePoint }> = [];
  for (const pt of pts) {
    const x = rc.projectTimeToX(pt.time);
    const y = rc.series.priceToCoordinate(pt.price);
    if (x === null || y === null) continue;
    out.push({ x: Number(x), y: Number(y), pt });
  }
  return out;
}

export function renderStudioDrawing(
  rc: StudioRenderContext,
  d: ChartDrawing,
  isGhost = false,
): void {
  const { ctx, w, h, colors, drawRoundedRect } = rc;
  const isSel = !isGhost && d.id === rc.selectedId;
  const stStyle = isGhost ? {} : getDrawingStyle(d.id);
  const customCol = resolveDrawingSwatchColor(stStyle.color);
  const lw = stStyle.lineWidth ?? (isSel ? 2.2 : 1.6);
  const setDash = (fallbackDash?: number[]) => {
    if (isGhost) {
      ctx.setLineDash([5, 4]);
    } else if (stStyle.lineStyle === "dashed") {
      ctx.setLineDash([5, 4]);
    } else if (fallbackDash) {
      ctx.setLineDash(fallbackDash);
    } else {
      ctx.setLineDash([]);
    }
  };

  const pts = getDrawingPoints(d);
  const sp = projectPoints(rc, pts);
  if (sp.length === 0) return;

  ctx.save();
  try {
    switch (d.kind) {
      case "ray":
      case "ext_line":
      case "info_line": {
        if (sp.length < 2) break;
        const [a, b] = sp;
        const stroke = customCol ?? colors.cyan;
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lw;
        ctx.globalAlpha = isGhost ? 0.85 : 0.94;
        setDash();
        ctx.beginPath();
        if (d.kind === "ray") {
          const end = projectRayEndpoint(a.x, a.y, b.x, b.y, w, h);
          ctx.moveTo(a.x, a.y);
          ctx.lineTo(end.x, end.y);
        } else if (d.kind === "ext_line") {
          const ext = projectExtendedLine(a.x, a.y, b.x, b.y, w, h);
          ctx.moveTo(ext.ax, ext.ay);
          ctx.lineTo(ext.bx, ext.by);
        } else {
          ctx.moveTo(a.x, a.y);
          ctx.lineTo(b.x, b.y);
        }
        ctx.stroke();
        ctx.setLineDash([]);
        if (d.kind === "info_line") {
          const delta = computeMeasureDelta(rc.candles, a.pt, b.pt);
          const deg = computeScreenAngleDeg(a.x, a.y, b.x, b.y);
          const sign = delta.priceDelta >= 0 ? "+" : "-";
          const pctSign = delta.pctDelta >= 0 ? "+" : "";
          const badge = `${sign}${rc.formatPrice(Math.abs(delta.priceDelta))} (${pctSign}${delta.pctDelta.toFixed(2)}%) · ${delta.barCount}b · ${formatMeasureDuration(delta.durationSec)} · ${deg.toFixed(0)}°`;
          drawBadgePill(
            rc,
            badge,
            (a.x + b.x) / 2,
            (a.y + b.y) / 2 - 14,
            stroke,
          );
        }
        break;
      }

      case "hray": {
        const a = sp[0];
        const stroke = customCol ?? colors.cyan;
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lw;
        ctx.globalAlpha = isGhost ? 0.8 : 0.94;
        setDash();
        ctx.beginPath();
        ctx.moveTo(a.x, a.y);
        ctx.lineTo(w, a.y);
        ctx.stroke();
        ctx.setLineDash([]);
        ctx.fillStyle = stroke;
        ctx.beginPath();
        ctx.arc(a.x, a.y, 3, 0, Math.PI * 2);
        ctx.fill();
        if (d.label) {
          drawBadgePill(
            rc,
            d.label,
            Math.min(w - 50, a.x + 48),
            a.y - 12,
            stroke,
          );
        }
        break;
      }

      case "vline": {
        const a = sp[0];
        const stroke = customCol ?? colors.cyan;
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lw;
        ctx.globalAlpha = isGhost ? 0.8 : 0.88;
        setDash([4, 3]);
        ctx.beginPath();
        ctx.moveTo(a.x, 0);
        ctx.lineTo(a.x, h);
        ctx.stroke();
        ctx.setLineDash([]);
        if (d.label) {
          drawBadgePill(rc, d.label, a.x, h - 18, stroke);
        }
        break;
      }

      case "crossline": {
        const a = sp[0];
        const stroke = customCol ?? colors.warn;
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lw;
        ctx.globalAlpha = isGhost ? 0.8 : 0.88;
        setDash([4, 3]);
        ctx.beginPath();
        ctx.moveTo(0, a.y);
        ctx.lineTo(w, a.y);
        ctx.moveTo(a.x, 0);
        ctx.lineTo(a.x, h);
        ctx.stroke();
        ctx.setLineDash([]);
        ctx.beginPath();
        ctx.arc(a.x, a.y, 4, 0, Math.PI * 2);
        ctx.stroke();
        break;
      }

      case "regression": {
        if (sp.length < 2) break;
        const reg = computeLinearRegressionChannel(
          rc.candles,
          sp[0].pt.time,
          sp[1].pt.time,
          2,
        );
        const stroke = customCol ?? colors.cyan;
        if (!reg) {
          ctx.strokeStyle = stroke;
          ctx.lineWidth = lw;
          setDash([4, 3]);
          ctx.beginPath();
          ctx.moveTo(sp[0].x, sp[0].y);
          ctx.lineTo(sp[1].x, sp[1].y);
          ctx.stroke();
          break;
        }
        const x0 = rc.projectTimeToX(reg.startTime);
        const x1 = rc.projectTimeToX(reg.endTime);
        const ym0 = rc.series.priceToCoordinate(reg.midStart);
        const ym1 = rc.series.priceToCoordinate(reg.midEnd);
        const yu0 = rc.series.priceToCoordinate(reg.upperStart);
        const yu1 = rc.series.priceToCoordinate(reg.upperEnd);
        const yl0 = rc.series.priceToCoordinate(reg.lowerStart);
        const yl1 = rc.series.priceToCoordinate(reg.lowerEnd);
        if (
          x0 === null ||
          x1 === null ||
          ym0 === null ||
          ym1 === null ||
          yu0 === null ||
          yu1 === null ||
          yl0 === null ||
          yl1 === null
        ) {
          break;
        }
        ctx.fillStyle = stroke;
        ctx.globalAlpha = 0.09;
        ctx.beginPath();
        ctx.moveTo(x0, Number(yu0));
        ctx.lineTo(x1, Number(yu1));
        ctx.lineTo(x1, Number(yl1));
        ctx.lineTo(x0, Number(yl0));
        ctx.closePath();
        ctx.fill();

        ctx.globalAlpha = 0.9;
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lw;
        ctx.beginPath();
        ctx.moveTo(x0, Number(yu0));
        ctx.lineTo(x1, Number(yu1));
        ctx.moveTo(x0, Number(yl0));
        ctx.lineTo(x1, Number(yl1));
        ctx.stroke();

        ctx.strokeStyle = colors.warn;
        ctx.setLineDash([5, 4]);
        ctx.beginPath();
        ctx.moveTo(x0, Number(ym0));
        ctx.lineTo(x1, Number(ym1));
        ctx.stroke();
        ctx.setLineDash([]);

        drawBadgePill(
          rc,
          `R ${reg.pearsonR.toFixed(2)} · ±2σ`,
          x1 - 36,
          Number(yu1) - 12,
          stroke,
        );
        break;
      }

      case "pitchfork": {
        if (sp.length < 2) break;
        const stroke = customCol ?? colors.cyan;
        if (sp.length < 3) {
          ctx.strokeStyle = stroke;
          ctx.lineWidth = lw;
          setDash([4, 3]);
          ctx.beginPath();
          ctx.moveTo(sp[0].x, sp[0].y);
          ctx.lineTo(sp[1].x, sp[1].y);
          ctx.stroke();
          break;
        }
        const [a, b, c] = sp;
        const pf = computePitchforkGeometry(a.pt, b.pt, c.pt);
        const mx = rc.projectTimeToX(pf.medianMid.time);
        const my = rc.series.priceToCoordinate(pf.medianMid.price);
        if (mx === null || my === null) break;
        const medEnd = projectRayEndpoint(a.x, a.y, mx, Number(my), w, h);
        const dx = medEnd.x - a.x;
        const dy = medEnd.y - a.y;

        // Subtle channel fill between outer tines
        ctx.fillStyle = stroke;
        ctx.globalAlpha = 0.08;
        ctx.beginPath();
        ctx.moveTo(b.x, b.y);
        ctx.lineTo(b.x + dx, b.y + dy);
        ctx.lineTo(c.x + dx, c.y + dy);
        ctx.lineTo(c.x, c.y);
        ctx.closePath();
        ctx.fill();

        // Handle connector B-C + median + outer tines
        ctx.globalAlpha = 0.9;
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lw;
        ctx.beginPath();
        ctx.moveTo(b.x, b.y);
        ctx.lineTo(c.x, c.y);
        ctx.moveTo(a.x, a.y);
        ctx.lineTo(medEnd.x, medEnd.y);
        ctx.moveTo(b.x, b.y);
        ctx.lineTo(b.x + dx, b.y + dy);
        ctx.moveTo(c.x, c.y);
        ctx.lineTo(c.x + dx, c.y + dy);
        ctx.stroke();

        // Inner 0.5 median tines
        const hbX = (mx + b.x) / 2;
        const hbY = (Number(my) + b.y) / 2;
        const hcX = (mx + c.x) / 2;
        const hcY = (Number(my) + c.y) / 2;
        ctx.globalAlpha = 0.45;
        ctx.lineWidth = 1;
        ctx.setLineDash([4, 4]);
        ctx.beginPath();
        ctx.moveTo(hbX, hbY);
        ctx.lineTo(hbX + dx, hbY + dy);
        ctx.moveTo(hcX, hcY);
        ctx.lineTo(hcX + dx, hcY + dy);
        ctx.stroke();
        ctx.setLineDash([]);
        break;
      }

      case "fib_ext": {
        if (sp.length < 2) break;
        const stroke = customCol ?? colors.warn;
        ctx.strokeStyle = stroke;
        ctx.lineWidth = 1.2;
        ctx.globalAlpha = 0.72;
        ctx.setLineDash([4, 3]);
        ctx.beginPath();
        ctx.moveTo(sp[0].x, sp[0].y);
        ctx.lineTo(sp[1].x, sp[1].y);
        if (sp[2]) ctx.lineTo(sp[2].x, sp[2].y);
        ctx.stroke();
        ctx.setLineDash([]);
        if (sp.length < 3) break;

        const levels = computeFibExtensionLevels(sp[0].pt, sp[1].pt, sp[2].pt);
        const startX = Math.min(sp[1].x, sp[2].x);
        const endX = Math.max(w - 6, sp[2].x + 120);
        ctx.font = "600 9.5px ui-monospace, SFMono-Regular, monospace";
        ctx.textBaseline = "bottom";
        for (const lv of levels) {
          const ly = rc.series.priceToCoordinate(lv.price);
          if (ly === null || Number(ly) < -10 || Number(ly) > h + 10) continue;
          const isKey =
            lv.ratio === 0 ||
            lv.ratio === 0.618 ||
            lv.ratio === 1 ||
            lv.ratio === 1.618;
          ctx.strokeStyle = isKey ? stroke : colors.cyan;
          ctx.globalAlpha = isKey ? 0.88 : 0.48;
          ctx.lineWidth = isKey ? 1.3 : 1;
          ctx.beginPath();
          ctx.moveTo(startX, Number(ly));
          ctx.lineTo(endX, Number(ly));
          ctx.stroke();
          ctx.fillStyle = isKey ? stroke : colors.text;
          ctx.globalAlpha = 0.9;
          ctx.fillText(
            `${lv.label} (${rc.formatPrice(lv.price)})`,
            startX + 4,
            Number(ly) - 2,
          );
        }
        break;
      }

      case "fib_channel": {
        if (sp.length < 2) break;
        const stroke = customCol ?? colors.warn;
        const [a, b] = sp;
        if (sp.length < 3) {
          ctx.strokeStyle = stroke;
          ctx.lineWidth = lw;
          setDash([4, 3]);
          ctx.beginPath();
          ctx.moveTo(a.x, a.y);
          ctx.lineTo(b.x, b.y);
          ctx.stroke();
          break;
        }
        const c = sp[2];
        const dx = b.x - a.x;
        const frac = Math.abs(dx) > 1 ? (c.x - a.x) / dx : 0.5;
        const baseYAtC = a.y + (b.y - a.y) * frac;
        const dyOff = c.y - baseYAtC;
        ctx.font = "600 9.5px ui-monospace, SFMono-Regular, monospace";
        for (let i = 0; i < FIB_CHANNEL_RATIOS.length; i++) {
          const r = FIB_CHANNEL_RATIOS[i];
          const py1 = a.y + dyOff * r;
          const py2 = b.y + dyOff * r;
          const isEdge = r === 0 || r === 0.618 || r === 1;
          ctx.strokeStyle = isEdge ? stroke : colors.cyan;
          ctx.globalAlpha = isEdge ? 0.88 : 0.45;
          ctx.lineWidth = isEdge ? 1.4 : 1;
          ctx.beginPath();
          ctx.moveTo(a.x, py1);
          ctx.lineTo(b.x, py2);
          ctx.stroke();
          ctx.fillStyle = isEdge ? stroke : colors.text;
          ctx.globalAlpha = 0.85;
          ctx.fillText(String(r), b.x + 5, py2 + 3);
        }
        break;
      }

      case "fib_time": {
        if (sp.length < 2) break;
        const stroke = customCol ?? colors.warn;
        const zones = computeFibTimeZones(sp[0].pt.time, sp[1].pt.time);
        ctx.font = "600 9.5px ui-monospace, SFMono-Regular, monospace";
        for (const z of zones) {
          const zx = rc.projectTimeToX(z.time);
          if (zx === null || zx < -10 || zx > w + 10) continue;
          ctx.strokeStyle = stroke;
          ctx.globalAlpha = z.fib <= 1 ? 0.85 : 0.55;
          ctx.lineWidth = z.fib <= 1 ? 1.4 : 1;
          ctx.setLineDash(z.fib <= 1 ? [] : [4, 4]);
          ctx.beginPath();
          ctx.moveTo(zx, 0);
          ctx.lineTo(zx, h);
          ctx.stroke();
          ctx.setLineDash([]);
          ctx.fillStyle = stroke;
          ctx.globalAlpha = 0.9;
          ctx.fillText(String(z.fib), zx + 3, h - 10);
        }
        break;
      }

      case "xabcd": {
        const stroke = customCol ?? colors.cyan;
        if (sp.length >= 3) {
          ctx.fillStyle = stroke;
          ctx.globalAlpha = 0.12;
          ctx.beginPath();
          ctx.moveTo(sp[0].x, sp[0].y);
          ctx.lineTo(sp[1].x, sp[1].y);
          ctx.lineTo(sp[2].x, sp[2].y);
          ctx.closePath();
          ctx.fill();
        }
        if (sp.length >= 5) {
          ctx.fillStyle = colors.coral;
          ctx.globalAlpha = 0.12;
          ctx.beginPath();
          ctx.moveTo(sp[2].x, sp[2].y);
          ctx.lineTo(sp[3].x, sp[3].y);
          ctx.lineTo(sp[4].x, sp[4].y);
          ctx.closePath();
          ctx.fill();
        }
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lw;
        ctx.globalAlpha = 0.92;
        setDash();
        ctx.beginPath();
        sp.forEach((p, idx) => {
          if (idx === 0) ctx.moveTo(p.x, p.y);
          else ctx.lineTo(p.x, p.y);
        });
        ctx.stroke();

        // Dashed harmonic chords + ratios
        const ratios = computeHarmonicRatios(pts);
        ctx.setLineDash([3, 3]);
        ctx.lineWidth = 1;
        ctx.globalAlpha = 0.7;
        if (sp.length >= 3 && ratios.abXa !== null) {
          ctx.beginPath();
          ctx.moveTo(sp[0].x, sp[0].y);
          ctx.lineTo(sp[2].x, sp[2].y);
          ctx.stroke();
          drawBadgePill(
            rc,
            ratios.abXa.toFixed(3),
            (sp[0].x + sp[2].x) / 2,
            (sp[0].y + sp[2].y) / 2,
            stroke,
          );
        }
        if (sp.length >= 4 && ratios.bcAb !== null) {
          ctx.beginPath();
          ctx.moveTo(sp[1].x, sp[1].y);
          ctx.lineTo(sp[3].x, sp[3].y);
          ctx.stroke();
          drawBadgePill(
            rc,
            ratios.bcAb.toFixed(3),
            (sp[1].x + sp[3].x) / 2,
            (sp[1].y + sp[3].y) / 2,
            stroke,
          );
        }
        if (sp.length >= 5 && ratios.cdBc !== null) {
          ctx.beginPath();
          ctx.moveTo(sp[2].x, sp[2].y);
          ctx.lineTo(sp[4].x, sp[4].y);
          ctx.stroke();
          drawBadgePill(
            rc,
            ratios.cdBc.toFixed(3),
            (sp[2].x + sp[4].x) / 2,
            (sp[2].y + sp[4].y) / 2,
            colors.coral,
          );
        }
        ctx.setLineDash([]);
        sp.forEach((p, idx) => {
          const prevY = idx > 0 ? sp[idx - 1].y : p.y + 1;
          drawVertexTag(
            rc,
            XABCD_LABELS[idx] ?? String(idx),
            p.x,
            p.y,
            stroke,
            p.y <= prevY,
          );
        });
        break;
      }

      case "head_shoulders": {
        const stroke = customCol ?? colors.coral;
        // Fill shoulders & head
        if (sp.length >= 3) {
          ctx.fillStyle = stroke;
          ctx.globalAlpha = 0.1;
          ctx.beginPath();
          ctx.moveTo(sp[0].x, sp[0].y);
          ctx.lineTo(sp[1].x, sp[1].y);
          ctx.lineTo(sp[2].x, sp[2].y);
          ctx.closePath();
          ctx.fill();
        }
        if (sp.length >= 5) {
          ctx.fillStyle = stroke;
          ctx.globalAlpha = 0.16;
          ctx.beginPath();
          ctx.moveTo(sp[2].x, sp[2].y);
          ctx.lineTo(sp[3].x, sp[3].y);
          ctx.lineTo(sp[4].x, sp[4].y);
          ctx.closePath();
          ctx.fill();
        }
        if (sp.length >= 7) {
          ctx.fillStyle = stroke;
          ctx.globalAlpha = 0.1;
          ctx.beginPath();
          ctx.moveTo(sp[4].x, sp[4].y);
          ctx.lineTo(sp[5].x, sp[5].y);
          ctx.lineTo(sp[6].x, sp[6].y);
          ctx.closePath();
          ctx.fill();
        }
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lw;
        ctx.globalAlpha = 0.92;
        setDash();
        ctx.beginPath();
        sp.forEach((p, idx) => {
          if (idx === 0) ctx.moveTo(p.x, p.y);
          else ctx.lineTo(p.x, p.y);
        });
        ctx.stroke();

        // Extended neckline through N1 (idx 2) and N2 (idx 4)
        if (sp.length >= 5) {
          const neckEnd = projectRayEndpoint(
            sp[2].x,
            sp[2].y,
            sp[4].x,
            sp[4].y,
            w,
            h,
          );
          ctx.strokeStyle = colors.warn;
          ctx.lineWidth = 1.4;
          ctx.setLineDash([5, 4]);
          ctx.beginPath();
          ctx.moveTo(sp[2].x, sp[2].y);
          ctx.lineTo(neckEnd.x, neckEnd.y);
          ctx.stroke();
          ctx.setLineDash([]);
        }
        sp.forEach((p, idx) => {
          if (idx === 1 || idx === 3 || idx === 5) {
            drawVertexTag(
              rc,
              HEAD_SHOULDERS_LABELS[idx],
              p.x,
              p.y,
              stroke,
              true,
            );
          }
        });
        break;
      }

      case "wave_impulse":
      case "wave_correction": {
        const stroke = customCol ?? colors.cyan;
        const labels =
          d.kind === "wave_impulse"
            ? WAVE_IMPULSE_LABELS
            : WAVE_CORRECTION_LABELS;
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lw;
        ctx.globalAlpha = 0.92;
        setDash();
        ctx.beginPath();
        sp.forEach((p, idx) => {
          if (idx === 0) ctx.moveTo(p.x, p.y);
          else ctx.lineTo(p.x, p.y);
        });
        ctx.stroke();
        ctx.setLineDash([]);
        sp.forEach((p, idx) => {
          const prevY = idx > 0 ? sp[idx - 1].y : p.y + 1;
          drawVertexTag(
            rc,
            labels[idx] ?? String(idx),
            p.x,
            p.y,
            stroke,
            p.y <= prevY,
          );
        });
        break;
      }

      case "bars_pattern": {
        if (sp.length < 2) break;
        const stroke = customCol ?? colors.cyan;
        const leftX = Math.min(sp[0].x, sp[1].x);
        const rightX = Math.max(sp[0].x, sp[1].x);
        const topY = Math.min(sp[0].y, sp[1].y);
        const botY = Math.max(sp[0].y, sp[1].y);
        ctx.strokeStyle = stroke;
        ctx.globalAlpha = 0.45;
        ctx.lineWidth = 1;
        ctx.setLineDash([3, 3]);
        ctx.strokeRect(
          leftX,
          topY,
          Math.max(8, rightX - leftX),
          Math.max(12, botY - topY),
        );
        ctx.setLineDash([]);

        const ghostBars = computeBarsPatternGhost(
          rc.candles,
          sp[0].pt,
          sp[1].pt,
          sp[2]?.pt,
        );
        if (ghostBars.length > 0) {
          const xStep =
            ghostBars.length >= 2
              ? Math.max(
                  3,
                  Math.abs(
                    (rc.projectTimeToX(ghostBars[1].time) ?? 0) -
                      (rc.projectTimeToX(ghostBars[0].time) ?? 0),
                  ),
                )
              : 6;
          const bodyW = Math.max(2, Math.min(8, xStep * 0.6));
          for (const bar of ghostBars) {
            const bx = rc.projectTimeToX(bar.time);
            const yO = rc.series.priceToCoordinate(bar.open);
            const yH = rc.series.priceToCoordinate(bar.high);
            const yL = rc.series.priceToCoordinate(bar.low);
            const yC = rc.series.priceToCoordinate(bar.close);
            if (
              bx === null ||
              yO === null ||
              yH === null ||
              yL === null ||
              yC === null
            ) {
              continue;
            }
            const up = bar.close >= bar.open;
            const col = up ? colors.ok : colors.danger;
            ctx.strokeStyle = col;
            ctx.fillStyle = col;
            ctx.globalAlpha = 0.52;
            ctx.lineWidth = 1;
            ctx.beginPath();
            ctx.moveTo(bx, Number(yH));
            ctx.lineTo(bx, Number(yL));
            ctx.stroke();
            const top = Math.min(Number(yO), Number(yC));
            const bh = Math.max(1.5, Math.abs(Number(yC) - Number(yO)));
            ctx.fillRect(bx - bodyW / 2, top, bodyW, bh);
          }
        }
        break;
      }

      case "brush":
      case "highlighter": {
        if (sp.length < 2) break;
        const isHi = d.kind === "highlighter";
        const stroke = customCol ?? (isHi ? colors.warn : colors.cyan);
        ctx.strokeStyle = stroke;
        ctx.lineCap = "round";
        ctx.lineJoin = "round";
        ctx.lineWidth = isHi ? (stStyle.lineWidth ?? 2) * 5 + 6 : lw + 0.6;
        ctx.globalAlpha = isHi ? 0.28 : isGhost ? 0.8 : 0.94;
        ctx.beginPath();
        ctx.moveTo(sp[0].x, sp[0].y);
        for (let i = 1; i < sp.length - 1; i++) {
          const midX = (sp[i].x + sp[i + 1].x) / 2;
          const midY = (sp[i].y + sp[i + 1].y) / 2;
          ctx.quadraticCurveTo(sp[i].x, sp[i].y, midX, midY);
        }
        const last = sp[sp.length - 1];
        ctx.lineTo(last.x, last.y);
        ctx.stroke();
        break;
      }

      case "arrow": {
        if (sp.length < 2) break;
        const [a, b] = sp;
        const stroke = customCol ?? colors.coral;
        ctx.strokeStyle = stroke;
        ctx.fillStyle = stroke;
        ctx.lineWidth = lw;
        ctx.globalAlpha = isGhost ? 0.82 : 0.95;
        setDash();
        ctx.beginPath();
        ctx.moveTo(a.x, a.y);
        ctx.lineTo(b.x, b.y);
        ctx.stroke();
        ctx.setLineDash([]);
        drawArrowHead(ctx, a.x, a.y, b.x, b.y, 11);
        break;
      }

      case "arrow_up":
      case "arrow_down": {
        const a = sp[0];
        const isUp = d.kind === "arrow_up";
        const stroke = customCol ?? (isUp ? colors.ok : colors.danger);
        ctx.fillStyle = stroke;
        ctx.globalAlpha = 0.95;
        ctx.beginPath();
        if (isUp) {
          ctx.moveTo(a.x, a.y - 10);
          ctx.lineTo(a.x + 8, a.y + 2);
          ctx.lineTo(a.x + 3, a.y + 2);
          ctx.lineTo(a.x + 3, a.y + 10);
          ctx.lineTo(a.x - 3, a.y + 10);
          ctx.lineTo(a.x - 3, a.y + 2);
          ctx.lineTo(a.x - 8, a.y + 2);
        } else {
          ctx.moveTo(a.x, a.y + 10);
          ctx.lineTo(a.x + 8, a.y - 2);
          ctx.lineTo(a.x + 3, a.y - 2);
          ctx.lineTo(a.x + 3, a.y - 10);
          ctx.lineTo(a.x - 3, a.y - 10);
          ctx.lineTo(a.x - 3, a.y - 2);
          ctx.lineTo(a.x - 8, a.y - 2);
        }
        ctx.closePath();
        ctx.fill();
        if (d.label) {
          drawBadgePill(rc, d.label, a.x, isUp ? a.y + 22 : a.y - 22, stroke);
        }
        break;
      }

      case "rot_rect": {
        if (sp.length < 2) break;
        const stroke = customCol ?? colors.cyan;
        if (sp.length < 3) {
          ctx.strokeStyle = stroke;
          ctx.lineWidth = lw;
          setDash([4, 3]);
          ctx.beginPath();
          ctx.moveTo(sp[0].x, sp[0].y);
          ctx.lineTo(sp[1].x, sp[1].y);
          ctx.stroke();
          break;
        }
        const corners = computeRotatedRectCorners(
          sp[0].x,
          sp[0].y,
          sp[1].x,
          sp[1].y,
          sp[2].x,
          sp[2].y,
        );
        ctx.fillStyle = stroke;
        ctx.globalAlpha = isSel ? 0.2 : 0.12;
        ctx.beginPath();
        corners.forEach((c, idx) => {
          if (idx === 0) ctx.moveTo(c.x, c.y);
          else ctx.lineTo(c.x, c.y);
        });
        ctx.closePath();
        ctx.fill();
        ctx.globalAlpha = isSel ? 0.95 : 0.85;
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lw;
        setDash();
        ctx.stroke();
        break;
      }

      case "circle": {
        if (sp.length < 2) break;
        const [a, b] = sp;
        const radius = Math.max(4, Math.hypot(b.x - a.x, b.y - a.y));
        const stroke = customCol ?? colors.cyan;
        ctx.fillStyle = stroke;
        ctx.globalAlpha = isSel ? 0.2 : 0.12;
        ctx.beginPath();
        ctx.arc(a.x, a.y, radius, 0, Math.PI * 2);
        ctx.fill();
        ctx.globalAlpha = isSel ? 0.95 : 0.85;
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lw;
        setDash();
        ctx.stroke();
        break;
      }

      case "ellipse": {
        if (sp.length < 2) break;
        const [a, b] = sp;
        const cx = (a.x + b.x) / 2;
        const cy = (a.y + b.y) / 2;
        const rx = Math.max(4, Math.abs(b.x - a.x) / 2);
        const ry = Math.max(4, Math.abs(b.y - a.y) / 2);
        const stroke = customCol ?? colors.cyan;
        ctx.fillStyle = stroke;
        ctx.globalAlpha = isSel ? 0.2 : 0.12;
        ctx.beginPath();
        ctx.ellipse(cx, cy, rx, ry, 0, 0, Math.PI * 2);
        ctx.fill();
        ctx.globalAlpha = isSel ? 0.95 : 0.85;
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lw;
        setDash();
        ctx.stroke();
        break;
      }

      case "triangle": {
        if (sp.length < 2) break;
        const stroke = customCol ?? colors.cyan;
        if (sp.length < 3) {
          ctx.strokeStyle = stroke;
          ctx.lineWidth = lw;
          setDash([4, 3]);
          ctx.beginPath();
          ctx.moveTo(sp[0].x, sp[0].y);
          ctx.lineTo(sp[1].x, sp[1].y);
          ctx.stroke();
          break;
        }
        ctx.fillStyle = stroke;
        ctx.globalAlpha = isSel ? 0.2 : 0.12;
        ctx.beginPath();
        ctx.moveTo(sp[0].x, sp[0].y);
        ctx.lineTo(sp[1].x, sp[1].y);
        ctx.lineTo(sp[2].x, sp[2].y);
        ctx.closePath();
        ctx.fill();
        ctx.globalAlpha = isSel ? 0.95 : 0.85;
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lw;
        setDash();
        ctx.stroke();
        break;
      }

      case "path": {
        if (sp.length < 2) break;
        const stroke = customCol ?? colors.cyan;
        ctx.strokeStyle = stroke;
        ctx.fillStyle = stroke;
        ctx.lineWidth = lw;
        ctx.globalAlpha = isGhost ? 0.82 : 0.94;
        setDash();
        ctx.beginPath();
        sp.forEach((p, idx) => {
          if (idx === 0) ctx.moveTo(p.x, p.y);
          else ctx.lineTo(p.x, p.y);
        });
        ctx.stroke();
        ctx.setLineDash([]);
        const prev = sp[sp.length - 2];
        const last = sp[sp.length - 1];
        drawArrowHead(ctx, prev.x, prev.y, last.x, last.y, 10);
        break;
      }

      case "callout": {
        if (sp.length < 2) break;
        const [a, b] = sp;
        const stroke = customCol ?? colors.cyan;
        const text = (d.label || "Callout").trim() || "Callout";
        ctx.strokeStyle = stroke;
        ctx.lineWidth = 1.4;
        ctx.globalAlpha = 0.9;
        ctx.beginPath();
        ctx.moveTo(a.x, a.y);
        ctx.lineTo(b.x, b.y);
        ctx.stroke();

        ctx.beginPath();
        ctx.arc(a.x, a.y, 3.5, 0, Math.PI * 2);
        ctx.fillStyle = stroke;
        ctx.fill();

        ctx.font = "600 11px Inter, ui-sans-serif, system-ui, sans-serif";
        const tw = ctx.measureText(text).width;
        const bw = Math.min(220, tw + 16);
        const bh = 24;
        const bx = Math.max(4, Math.min(w - bw - 4, b.x - bw / 2));
        const by = Math.max(4, Math.min(h - bh - 4, b.y - bh / 2));
        drawRoundedRect(ctx, bx, by, bw, bh, 5);
        ctx.fillStyle = colors.raised;
        ctx.globalAlpha = 0.95;
        ctx.fill();
        ctx.strokeStyle = isSel ? colors.coral : stroke;
        ctx.lineWidth = isSel ? 1.6 : 1;
        ctx.stroke();
        ctx.fillStyle = colors.text;
        ctx.textBaseline = "middle";
        ctx.fillText(text, bx + 8, by + bh / 2, bw - 16);
        break;
      }

      case "price_label": {
        const a = sp[0];
        const stroke = customCol ?? colors.cyan;
        const priceStr = rc.formatPrice(a.pt.price);
        const text = d.label ? `${priceStr} · ${d.label}` : priceStr;
        ctx.font = "600 10.5px ui-monospace, SFMono-Regular, monospace";
        const tw = ctx.measureText(text).width;
        const bw = Math.min(220, tw + 16);
        const bh = 20;
        const bx = Math.max(4, Math.min(w - bw - 4, a.x + 10));
        const by = Math.max(4, Math.min(h - bh - 4, a.y - bh / 2));

        ctx.beginPath();
        ctx.moveTo(a.x, a.y);
        ctx.lineTo(bx, a.y - 4);
        ctx.lineTo(bx, a.y + 4);
        ctx.closePath();
        ctx.fillStyle = stroke;
        ctx.globalAlpha = 0.92;
        ctx.fill();

        drawRoundedRect(ctx, bx, by, bw, bh, 4);
        ctx.fillStyle = colors.surface;
        ctx.globalAlpha = 0.95;
        ctx.fill();
        ctx.strokeStyle = isSel ? colors.coral : stroke;
        ctx.lineWidth = 1.2;
        ctx.stroke();
        ctx.fillStyle = colors.text;
        ctx.textBaseline = "middle";
        ctx.fillText(text, bx + 8, by + bh / 2, bw - 16);
        break;
      }

      case "pin_note": {
        const a = sp[0];
        const stroke = customCol ?? colors.warn;
        // Map pin teardrop
        ctx.fillStyle = stroke;
        ctx.globalAlpha = 0.95;
        ctx.beginPath();
        ctx.arc(a.x, a.y - 10, 6.5, Math.PI * 0.85, Math.PI * 0.15, false);
        ctx.lineTo(a.x, a.y);
        ctx.closePath();
        ctx.fill();
        ctx.beginPath();
        ctx.arc(a.x, a.y - 10, 2.2, 0, Math.PI * 2);
        ctx.fillStyle = colors.surface;
        ctx.fill();

        const note = (d.label || "Pin").trim();
        if (note) {
          drawBadgePill(rc, note, a.x + 36, a.y - 10, stroke);
        }
        break;
      }

      case "stamp": {
        const a = sp[0];
        const rawStamp =
          typeof d.meta?.stamp === "string"
            ? (d.meta.stamp as TradingStampId)
            : "star";
        const def =
          TRADING_STAMPS.find((s) => s.id === rawStamp) ?? TRADING_STAMPS[5];
        const toneColor =
          customCol ??
          (def.tone === "ok"
            ? colors.ok
            : def.tone === "danger"
              ? colors.danger
              : def.tone === "warn"
                ? colors.warn
                : def.tone === "coral"
                  ? colors.coral
                  : colors.cyan);
        ctx.beginPath();
        ctx.arc(a.x, a.y, 13, 0, Math.PI * 2);
        ctx.fillStyle = colors.surface;
        ctx.globalAlpha = 0.94;
        ctx.fill();
        ctx.strokeStyle = isSel ? colors.coral : toneColor;
        ctx.lineWidth = isSel ? 2 : 1.4;
        ctx.stroke();
        drawVectorStampGlyph(ctx, def.id, a.x, a.y, toneColor);
        if (d.label) {
          drawBadgePill(rc, d.label, a.x, a.y + 22, toneColor);
        }
        break;
      }

      default:
        break;
    }
  } finally {
    ctx.restore();
  }
}

export function isStudioCanvasDrawingKind(kind: DrawingToolMode): boolean {
  switch (kind) {
    case "ray":
    case "ext_line":
    case "info_line":
    case "hray":
    case "vline":
    case "crossline":
    case "regression":
    case "pitchfork":
    case "fib_ext":
    case "fib_channel":
    case "fib_time":
    case "xabcd":
    case "head_shoulders":
    case "wave_impulse":
    case "wave_correction":
    case "bars_pattern":
    case "brush":
    case "highlighter":
    case "arrow":
    case "arrow_up":
    case "arrow_down":
    case "rot_rect":
    case "circle":
    case "ellipse":
    case "triangle":
    case "path":
    case "callout":
    case "price_label":
    case "pin_note":
    case "stamp":
      return true;
    default:
      return false;
  }
}
