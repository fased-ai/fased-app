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
  LiquidationEvent,
  OrderbookHeatmap,
  TPOSessionProfile,
} from "../../market-data";

type ThemeColors = {
  ok: string;
  danger: string;
  violet: string;
  muted: string;
  text: string;
  surface: string;
};

function readPrimitiveTheme(): ThemeColors {
  const s = getComputedStyle(document.documentElement);
  const g = (k: string, fb: string) => s.getPropertyValue(k).trim() || fb;
  return {
    ok: g("--wt-ok-fill", g("--wt-ok", "#2FB88C")),
    danger: g("--wt-danger-fill", g("--wt-danger", "#E0566F")),
    violet: g("--wt-violet", g("--wt-coral", "#E5476A")),
    muted: g("--wt-muted", "#8D96A8"),
    text: g("--wt-text", "#E6E9F0"),
    surface: g("--wt-surface", "#0F1218"),
  };
}

/**
 * Renders historical & live L2 orderbook resting liquidity directly behind candles.
 */
export class HeatmapPrimitive implements ISeriesPrimitive<Time> {
  private _attached: SeriesAttachedParameter<Time> | null = null;
  private data: OrderbookHeatmap | null = null;
  private readonly view: IPrimitivePaneView;

  constructor() {
    const self = this;
    const renderer: IPrimitivePaneRenderer = {
      draw(target) {
        const param = self._attached;
        const hm = self.data;
        if (!param || !hm || hm.slices.length === 0 || hm.maxNotionalUsd <= 0) {
          return;
        }
        const colors = readPrimitiveTheme();
        const ts = param.chart.timeScale();
        const series = param.series;
        const slices = hm.slices;

        target.useMediaCoordinateSpace(({ context, mediaSize }) => {
          const w = mediaSize.width;
          const h = mediaSize.height;
          if (w <= 0 || h <= 0) return;

          // Compute slice column width from adjacent time coordinates or fallback strip width.
          let colWidth = 10;
          if (slices.length >= 2) {
            const x0 = ts.timeToCoordinate(slices[0].time as UTCTimestamp);
            const x1 = ts.timeToCoordinate(
              slices[slices.length - 1].time as UTCTimestamp,
            );
            if (x0 !== null && x1 !== null && Math.abs(x1 - x0) > 2) {
              colWidth = Math.max(
                4,
                Math.min(
                  28,
                  Math.abs(x1 - x0) / Math.max(slices.length - 1, 1),
                ),
              );
            }
          }

          context.save();
          for (let i = 0; i < slices.length; i++) {
            const sl = slices[i];
            const rawX = ts.timeToCoordinate(sl.time as UTCTimestamp);
            const xCoord: number =
              rawX !== null
                ? Number(rawX)
                : w - 6 - (slices.length - 1 - i) * colWidth - colWidth * 0.5;
            if (xCoord < -colWidth || xCoord > w + colWidth) continue;

            for (const lv of sl.levels) {
              const y = series.priceToCoordinate(lv.price);
              if (y === null || y < -8 || y > h + 8) continue;
              const yNext = series.priceToCoordinate(
                lv.price + Math.max(hm.stepSize, lv.price * 0.0004),
              );
              const cellH = Math.max(
                2,
                Math.min(12, yNext !== null ? Math.abs(y - yNext) : 4),
              );
              const intensity = Math.min(
                1,
                Math.sqrt(Math.max(0, lv.notionalUsd) / hm.maxNotionalUsd),
              );
              if (intensity < 0.06) continue;
              context.fillStyle = lv.side === "bid" ? colors.ok : colors.danger;
              context.globalAlpha = 0.06 + intensity * 0.34;
              context.fillRect(
                xCoord - colWidth * 0.5,
                y - cellH * 0.5,
                colWidth,
                cellH,
              );
            }
          }
          context.restore();
        });
      },
    };

    this.view = {
      zOrder(): PrimitivePaneViewZOrder {
        return "bottom";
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

  setData(data: OrderbookHeatmap | null) {
    this.data = data;
    this._attached?.requestUpdate();
  }

  updateAllViews() {}

  paneViews(): readonly IPrimitivePaneView[] {
    return [this.view];
  }
}

/**
 * Renders 30m Market Profile (TPO) histogram, POC, 70% Value Area (VAH/VAL),
 * Initial Balance (IBH/IBL), and single-print markers on the right side of the chart.
 */
export class TPOProfilePrimitive implements ISeriesPrimitive<Time> {
  private _attached: SeriesAttachedParameter<Time> | null = null;
  private profile: TPOSessionProfile | null = null;
  private readonly view: IPrimitivePaneView;

  constructor() {
    const self = this;
    const renderer: IPrimitivePaneRenderer = {
      draw(target) {
        const param = self._attached;
        const prof = self.profile;
        if (!param || !prof || prof.rows.length === 0 || prof.poc <= 0) return;

        const colors = readPrimitiveTheme();
        const series = param.series;

        target.useMediaCoordinateSpace(({ context, mediaSize }) => {
          const w = mediaSize.width;
          const h = mediaSize.height;
          if (w <= 80 || h <= 40) return;

          const maxCount = Math.max(1, ...prof.rows.map((r) => r.count));
          const profileMaxWidth = Math.min(110, w * 0.24);
          const rightPad = 8;

          context.save();

          // 70% Value Area soft band
          const yVah = series.priceToCoordinate(prof.vah);
          const yVal = series.priceToCoordinate(prof.val);
          if (yVah !== null && yVal !== null) {
            const top = Math.min(yVah, yVal);
            const bandH = Math.max(2, Math.abs(yVal - yVah));
            context.fillStyle = colors.violet;
            context.globalAlpha = 0.06;
            context.fillRect(0, top, w, bandH);
          }

          // Initial Balance vertical bracket on right edge
          const yIbh = series.priceToCoordinate(prof.ibh);
          const yIbl = series.priceToCoordinate(prof.ibl);
          if (yIbh !== null && yIbl !== null) {
            context.strokeStyle = colors.muted;
            context.globalAlpha = 0.65;
            context.lineWidth = 2;
            context.beginPath();
            context.moveTo(w - 3, yIbh);
            context.lineTo(w - 3, yIbl);
            context.stroke();
          }

          // TPO horizontal bars & single-print highlights
          for (const row of prof.rows) {
            const y = series.priceToCoordinate(row.price);
            if (y === null || y < 0 || y > h) continue;
            const yStep = series.priceToCoordinate(
              row.price + Math.max(prof.stepSize, row.price * 0.0005),
            );
            const rowH = Math.max(
              2,
              Math.min(10, yStep !== null ? Math.abs(y - yStep) - 1 : 4),
            );
            const barW = Math.max(3, (row.count / maxCount) * profileMaxWidth);
            context.fillStyle = row.isPoc
              ? colors.violet
              : row.isSinglePrint
                ? colors.danger
                : row.inValueArea
                  ? colors.ok
                  : colors.muted;
            context.globalAlpha = row.isPoc
              ? 0.72
              : row.inValueArea
                ? 0.34
                : 0.18;
            context.fillRect(w - rightPad - barW, y - rowH * 0.5, barW, rowH);
          }

          // POC dashed reference line + compact label
          const yPoc = series.priceToCoordinate(prof.poc);
          if (yPoc !== null && yPoc >= 0 && yPoc <= h) {
            context.strokeStyle = colors.violet;
            context.globalAlpha = 0.8;
            context.lineWidth = 1;
            context.setLineDash([4, 3]);
            context.beginPath();
            context.moveTo(0, yPoc);
            context.lineTo(w - rightPad, yPoc);
            context.stroke();
            context.setLineDash([]);

            context.fillStyle = colors.text;
            context.globalAlpha = 0.85;
            context.font = "600 10px ui-monospace, SFMono-Regular, monospace";
            context.fillText("TPO POC", 8, Math.max(12, yPoc - 4));
          }

          context.restore();
        });
      },
    };

    this.view = {
      zOrder(): PrimitivePaneViewZOrder {
        return "bottom";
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

  setProfile(profile: TPOSessionProfile | null) {
    this.profile = profile;
    this._attached?.requestUpdate();
  }

  updateAllViews() {}

  paneViews(): readonly IPrimitivePaneView[] {
    return [this.view];
  }
}

/**
 * Renders forced liquidation bubbles scaled by notional USD over the candle series.
 */
export class LiquidationOverlayPrimitive implements ISeriesPrimitive<Time> {
  private _attached: SeriesAttachedParameter<Time> | null = null;
  private events: LiquidationEvent[] = [];
  private readonly view: IPrimitivePaneView;

  constructor() {
    const self = this;
    const renderer: IPrimitivePaneRenderer = {
      draw(target) {
        const param = self._attached;
        if (!param || self.events.length === 0) return;

        const colors = readPrimitiveTheme();
        const ts = param.chart.timeScale();
        const series = param.series;

        target.useMediaCoordinateSpace(({ context, mediaSize }) => {
          const w = mediaSize.width;
          const h = mediaSize.height;
          if (w <= 0 || h <= 0) return;

          context.save();
          for (const ev of self.events.slice(-80)) {
            const sec = Math.floor(ev.time > 1e12 ? ev.time / 1000 : ev.time);
            const x = ts.timeToCoordinate(sec as UTCTimestamp);
            const y = series.priceToCoordinate(ev.price);
            if (
              x === null ||
              y === null ||
              x < -12 ||
              x > w + 12 ||
              y < -12 ||
              y > h + 12
            ) {
              continue;
            }
            const radius = Math.max(
              3.5,
              Math.min(
                11,
                Math.log10(Math.max(1000, ev.notionalUsd)) * 1.4 - 1.5,
              ),
            );
            const isShort = ev.side === "short";
            context.fillStyle = isShort ? colors.ok : colors.danger;
            context.globalAlpha = 0.28;
            context.beginPath();
            context.arc(x, y, radius, 0, Math.PI * 2);
            context.fill();

            context.strokeStyle = isShort ? colors.ok : colors.danger;
            context.globalAlpha = 0.9;
            context.lineWidth = 1.25;
            context.beginPath();
            context.arc(x, y, radius, 0, Math.PI * 2);
            context.stroke();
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

  setEvents(events: LiquidationEvent[]) {
    this.events = events;
    this._attached?.requestUpdate();
  }

  updateAllViews() {}

  paneViews(): readonly IPrimitivePaneView[] {
    return [this.view];
  }
}
