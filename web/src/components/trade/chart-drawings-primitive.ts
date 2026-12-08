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
  EconomicCalendarEvent,
  EstimatedLiqMapSnapshot,
} from "../../market-data";
import {
  computeMeasureDelta,
  formatMeasureDuration,
  type DrawingTimePoint,
} from "./drawing-tools";

export interface ChartDrawingsOverlayState {
  drawings: ChartDrawing[];
  selectedId: string | null;
  measureBox: { p1: DrawingTimePoint; p2: DrawingTimePoint } | null;
  candles: Candle[];
  formatPrice: (price: number) => string;
  calendarEvents?: EconomicCalendarEvent[];
  estimatedLiqMap?: EstimatedLiqMapSnapshot | null;
  taskOverlays?: ChartTaskOverlay[];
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

function readOverlayTheme(): OverlayTheme {
  const s = getComputedStyle(document.documentElement);
  const g = (k: string, fb: string) => s.getPropertyValue(k).trim() || fb;
  return {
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

          // 1. Render text note annotations.
          for (const d of st.drawings) {
            if (d.kind !== "text") continue;
            const x = ts.timeToCoordinate(d.p1.time as UTCTimestamp);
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

            drawRoundedRect(context, boxX, boxY, boxW, boxH, 5);
            context.fillStyle = colors.raised;
            context.globalAlpha = 0.94;
            context.fill();
            context.lineWidth = isSel ? 1.5 : 1;
            context.strokeStyle = isSel ? colors.coral : colors.border;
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
            context.fillStyle = isSel ? colors.coral : colors.warn;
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
            const x1 = ts.timeToCoordinate(p1.time as UTCTimestamp);
            const y1 = series.priceToCoordinate(p1.price);
            const x2 = ts.timeToCoordinate(p2.time as UTCTimestamp);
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
              const pts: DrawingTimePoint[] = [sel.p1];
              if (sel.p2) pts.push(sel.p2);
              if (sel.p3) pts.push(sel.p3);
              for (const pt of pts) {
                const hx = ts.timeToCoordinate(pt.time as UTCTimestamp);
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
              context.save();
              context.strokeStyle = color;
              context.globalAlpha = 0.55;
              context.lineWidth = 1;
              context.setLineDash([3, 3]);
              context.beginPath();
              context.moveTo(xCoord, 20);
              context.lineTo(xCoord, h);
              context.stroke();
              context.setLineDash([]);

              const pillText = ev.shortLabel || "MACRO";
              context.font = "600 10px ui-monospace, SFMono-Regular, monospace";
              const tw = context.measureText(pillText).width;
              const pillW = tw + 10;
              const pillH = 16;
              const pillX = Math.max(
                4,
                Math.min(w - pillW - 4, xCoord - pillW / 2),
              );
              drawRoundedRect(context, pillX, 4, pillW, pillH, 4);
              context.fillStyle = colors.surface;
              context.globalAlpha = 0.92;
              context.fill();
              context.strokeStyle = color;
              context.lineWidth = 1;
              context.stroke();
              context.fillStyle = color;
              context.textBaseline = "middle";
              context.fillText(pillText, pillX + 5, 4 + pillH / 2);
              context.restore();
            }
          }

          // 5. Render Estimated Liquidation Map horizontal cluster bars on right edge.
          if (
            st.estimatedLiqMap &&
            st.estimatedLiqMap.buckets.length > 0 &&
            st.estimatedLiqMap.maxBucketUsd > 0
          ) {
            const maxBarW = Math.min(72, w * 0.16);
            const maxUsd = st.estimatedLiqMap.maxBucketUsd;
            for (const b of st.estimatedLiqMap.buckets) {
              const total = b.longLiqUsd + b.shortLiqUsd;
              if (total <= 0) continue;
              const yCoord = series.priceToCoordinate(b.price);
              if (yCoord === null || yCoord < 0 || yCoord > h) continue;
              const barW = Math.max(3, (total / maxUsd) * maxBarW);
              const isLong = b.longLiqUsd >= b.shortLiqUsd;
              context.save();
              context.fillStyle = isLong ? colors.ok : colors.danger;
              context.globalAlpha = 0.28;
              context.fillRect(w - barW - 2, Number(yCoord) - 2.5, barW, 5);
              context.restore();
            }
          }

          // 6. Render Active Trading Task decision pins & grid ladders.
          if (st.taskOverlays && st.taskOverlays.length > 0) {
            let stackXOffset = 0;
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
              const pillW = Math.min(
                210,
                context.measureText(pillLabel).width + 12,
              );
              const pillH = 16;
              let pillX = 8 + stackXOffset;
              if (
                runX !== null &&
                Number(runX) >= 8 &&
                Number(runX) <= w - 40
              ) {
                const vx = Number(runX);
                context.strokeStyle = colors.coral;
                context.globalAlpha = 0.42;
                context.lineWidth = 1;
                context.setLineDash([2, 3]);
                context.beginPath();
                context.moveTo(vx, 24);
                context.lineTo(vx, h);
                context.stroke();
                context.setLineDash([]);
                pillX = Math.max(6, Math.min(w - pillW - 6, vx - pillW / 2));
              } else {
                stackXOffset = Math.min(w * 0.55, stackXOffset + pillW + 6);
              }
              const pillY = 24;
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

  updateAllViews() {}

  paneViews(): readonly IPrimitivePaneView[] {
    return [this.view];
  }
}
