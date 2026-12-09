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
  HeatmapLevel,
  HeatmapSlice,
  LiquidationEvent,
  OptionsGEXSnapshot,
  OrderBookSnapshot,
  OrderbookHeatmap,
  TPOSessionProfile,
} from "../../market-data";
import type { VolumeProfileResult } from "./volume-profile";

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
    violet: g("--wt-warn-fill", g("--wt-coral", "#E5476A")),
    muted: g("--wt-muted", "#868FA2"),
    text: g("--wt-text", "#E6E9F0"),
    surface: g("--wt-surface", "#0F1218"),
  };
}

function snapHeatmapSliceTime(barTimes: number[], rawTime: number): number {
  if (barTimes.length === 0) return rawTime;
  if (rawTime <= barTimes[0]) return barTimes[0];
  let lo = 0;
  let hi = barTimes.length - 1;
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1;
    if (barTimes[mid] <= rawTime) lo = mid;
    else hi = mid - 1;
  }
  return barTimes[lo];
}

export function mergeBookSnapshotIntoHeatmap(
  prev: OrderbookHeatmap | null,
  snap: OrderBookSnapshot,
  venue: string,
  symbol: string,
): OrderbookHeatmap {
  const sec =
    snap.time > 1_000_000_000_000
      ? Math.floor(snap.time / 1000)
      : Math.floor(snap.time || Date.now() / 1000);
  const levels: HeatmapLevel[] = [];
  let maxNotional = prev?.maxNotionalUsd ?? 0;
  for (const b of snap.bids.slice(0, 16)) {
    const notional = b.price * b.size;
    if (notional > maxNotional) maxNotional = notional;
    levels.push({
      price: b.price,
      bidUsd: notional,
      askUsd: 0,
      notionalUsd: notional,
      side: "bid",
    });
  }
  for (const a of snap.asks.slice(0, 16)) {
    const notional = a.price * a.size;
    if (notional > maxNotional) maxNotional = notional;
    levels.push({
      price: a.price,
      bidUsd: 0,
      askUsd: notional,
      notionalUsd: notional,
      side: "ask",
    });
  }
  const nextSlice: HeatmapSlice = {
    time: sec,
    mid: snap.midPrice,
    levels,
  };
  const baseSlices = prev?.slices ? [...prev.slices] : [];
  const lastIdx = baseSlices.length - 1;
  if (lastIdx >= 0 && baseSlices[lastIdx].time === sec) {
    baseSlices[lastIdx] = nextSlice;
  } else {
    baseSlices.push(nextSlice);
  }
  const sliced = baseSlices.slice(-96);
  return {
    venue,
    symbol,
    from: sliced[0]?.time ?? sec,
    to: sliced[sliced.length - 1]?.time ?? sec,
    stepSize: prev?.stepSize ?? 0,
    maxNotionalUsd: Math.max(maxNotional, 1),
    slices: sliced,
    source: snap.source || prev?.source || "ws",
    fixture: snap.fixture,
    updatedAt: Date.now(),
  };
}

/**
 * Renders historical & live L2 orderbook resting liquidity directly behind candles.
 */
export class HeatmapPrimitive implements ISeriesPrimitive<Time> {
  private _attached: SeriesAttachedParameter<Time> | null = null;
  private data: OrderbookHeatmap | null = null;
  private barTimes: number[] = [];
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
            let rawX = ts.timeToCoordinate(sl.time as UTCTimestamp);
            if (rawX === null && self.barTimes.length > 0) {
              const snapped = snapHeatmapSliceTime(self.barTimes, sl.time);
              rawX = ts.timeToCoordinate(snapped as UTCTimestamp);
            }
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

  setData(data: OrderbookHeatmap | null, barTimes?: number[]) {
    this.data = data;
    if (barTimes) this.barTimes = barTimes;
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

/**
 * Renders Deribit Options Net GEX bars per strike alongside Call Wall, Put Wall,
 * Gamma Flip, and Max Pain price markers directly on the chart.
 */
export class OptionsGexPrimitive implements ISeriesPrimitive<Time> {
  private _attached: SeriesAttachedParameter<Time> | null = null;
  private snapshot: OptionsGEXSnapshot | null = null;
  private readonly view: IPrimitivePaneView;

  constructor() {
    const self = this;
    const renderer: IPrimitivePaneRenderer = {
      draw(target) {
        const param = self._attached;
        const snap = self.snapshot;
        if (!param || !snap || !snap.supported || snap.strikes.length === 0) {
          return;
        }

        const colors = readPrimitiveTheme();
        const series = param.series;

        target.useMediaCoordinateSpace(({ context, mediaSize }) => {
          const w = mediaSize.width;
          const h = mediaSize.height;
          if (w <= 90 || h <= 40) return;

          let maxAbsGex = 1;
          for (const st of snap.strikes) {
            maxAbsGex = Math.max(maxAbsGex, Math.abs(st.netGexUsd));
          }
          const barMaxW = Math.min(96, w * 0.2);
          const leftPad = 6;

          context.save();

          // Horizontal Net GEX bars anchored along the left edge (never collides with right-edge TPO).
          for (const st of snap.strikes) {
            const y = series.priceToCoordinate(st.strike);
            if (y === null || y < -6 || y > h + 6) continue;
            const bw = Math.max(
              2,
              (Math.abs(st.netGexUsd) / maxAbsGex) * barMaxW,
            );
            context.fillStyle = st.netGexUsd >= 0 ? colors.ok : colors.danger;
            context.globalAlpha = 0.28;
            context.fillRect(leftPad, y - 3, bw, 6);
          }

          // Key structural dealer levels: Call Wall, Put Wall, Gamma Flip, Max Pain.
          const levels: {
            price: number;
            label: string;
            color: string;
            dash: number[];
          }[] = [];
          if (snap.callWall > 0) {
            levels.push({
              price: snap.callWall,
              label: `CALL WALL ${snap.callWall}`,
              color: colors.ok,
              dash: [5, 3],
            });
          }
          if (snap.putWall > 0) {
            levels.push({
              price: snap.putWall,
              label: `PUT WALL ${snap.putWall}`,
              color: colors.danger,
              dash: [5, 3],
            });
          }
          if (snap.gammaFlip > 0) {
            levels.push({
              price: snap.gammaFlip,
              label: `GAMMA FLIP ${snap.gammaFlip}`,
              color: colors.violet,
              dash: [2, 2],
            });
          }
          if (snap.maxPain > 0) {
            levels.push({
              price: snap.maxPain,
              label: `MAX PAIN ${snap.maxPain}`,
              color: colors.muted,
              dash: [3, 4],
            });
          }

          context.font = "600 10px ui-monospace, SFMono-Regular, monospace";
          const usedYs: number[] = [];
          for (const lv of levels) {
            const y = series.priceToCoordinate(lv.price);
            if (y === null || y < 8 || y > h - 8) continue;
            context.strokeStyle = lv.color;
            context.globalAlpha = 0.85;
            context.lineWidth = 1.2;
            context.setLineDash(lv.dash);
            context.beginPath();
            context.moveTo(leftPad, y);
            context.lineTo(w - 6, y);
            context.stroke();
            context.setLineDash([]);

            let labelY = y - 4;
            for (const prevY of usedYs) {
              if (Math.abs(labelY - prevY) < 12) {
                labelY = prevY + 12;
              }
            }
            usedYs.push(labelY);
            const tw = context.measureText(lv.label).width;
            context.fillStyle = colors.surface;
            context.globalAlpha = 0.78;
            context.fillRect(leftPad + 2, labelY - 9, tw + 8, 12);
            context.fillStyle = lv.color;
            context.globalAlpha = 0.95;
            context.fillText(lv.label, leftPad + 6, labelY);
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

  setSnapshot(snapshot: OptionsGEXSnapshot | null) {
    this.snapshot = snapshot;
    this._attached?.requestUpdate();
  }

  updateAllViews() {}

  paneViews(): readonly IPrimitivePaneView[] {
    return [this.view];
  }
}

/**
 * Renders Visible-Range or Session Volume Profile (POC, 70% VAH/VAL, Buy/Sell split bars, HVN/LVN markers).
 */
export class VolumeProfilePrimitive implements ISeriesPrimitive<Time> {
  private _attached: SeriesAttachedParameter<Time> | null = null;
  private profile: VolumeProfileResult | null = null;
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
          if (w <= 90 || h <= 40) return;

          const maxVol = Math.max(1e-9, prof.maxRowVolume);
          const profileMaxWidth = Math.min(126, w * 0.25);
          const rightPad = 6;

          context.save();

          // 70% Value Area band
          const yVah = series.priceToCoordinate(prof.vah);
          const yVal = series.priceToCoordinate(prof.val);
          if (yVah !== null && yVal !== null) {
            const top = Math.min(yVah, yVal);
            const bandH = Math.max(2, Math.abs(yVal - yVah));
            context.fillStyle = colors.violet;
            context.globalAlpha = 0.05;
            context.fillRect(0, top, w, bandH);
          }

          // Right-anchored split buy/sell volume rows + HVN/LVN ticks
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
            const totalW = Math.max(
              2,
              (row.totalVol / maxVol) * profileMaxWidth,
            );
            const buyW =
              row.totalVol > 0 ? totalW * (row.buyVol / row.totalVol) : 0;
            const sellW = Math.max(0, totalW - buyW);
            const alpha = row.isPoc ? 0.85 : row.inValueArea ? 0.52 : 0.24;

            if (sellW > 0) {
              context.fillStyle = colors.danger;
              context.globalAlpha = alpha;
              context.fillRect(
                w - rightPad - sellW,
                y - rowH * 0.5,
                sellW,
                rowH,
              );
            }
            if (buyW > 0) {
              context.fillStyle = colors.ok;
              context.globalAlpha = alpha;
              context.fillRect(
                w - rightPad - sellW - buyW,
                y - rowH * 0.5,
                buyW,
                rowH,
              );
            }
            if (row.isHvn || row.isLvn) {
              context.fillStyle = row.isHvn ? colors.text : colors.muted;
              context.globalAlpha = 0.9;
              context.fillRect(
                w - rightPad + 1,
                y - Math.max(1, rowH * 0.3),
                3,
                Math.max(2, rowH * 0.6),
              );
            }
          }

          // POC dashed reference line + tag
          const yPoc = series.priceToCoordinate(prof.poc);
          if (yPoc !== null && yPoc >= 0 && yPoc <= h) {
            context.strokeStyle = colors.violet;
            context.globalAlpha = 0.82;
            context.lineWidth = 1;
            context.setLineDash([4, 3]);
            context.beginPath();
            context.moveTo(0, yPoc);
            context.lineTo(w - rightPad, yPoc);
            context.stroke();
            context.setLineDash([]);

            const lbl = prof.mode === "session" ? "SES POC" : "VP POC";
            context.fillStyle = colors.text;
            context.globalAlpha = 0.88;
            context.font = "600 10px ui-monospace, SFMono-Regular, monospace";
            context.fillText(lbl, 8, Math.max(12, yPoc - 4));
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

  setProfile(profile: VolumeProfileResult | null) {
    this.profile = profile;
    this._attached?.requestUpdate();
  }

  updateAllViews() {}

  paneViews(): readonly IPrimitivePaneView[] {
    return [this.view];
  }
}
