import type {
  IPrimitivePaneRenderer,
  IPrimitivePaneView,
  ISeriesPrimitive,
  PrimitivePaneViewZOrder,
  SeriesAttachedParameter,
  Time,
  UTCTimestamp,
} from "lightweight-charts";
import {
  formatMarketPrice,
  type Candle,
  type FootprintBar,
  type HeatmapLevel,
  type HeatmapSlice,
  type LiquidationEvent,
  type OptionsGEXSnapshot,
  type OrderBookSnapshot,
  type OrderbookHeatmap,
  type TPOSessionProfile,
} from "../../market-data";
import { enrichBarLevels } from "./footprint-analytics";
import type { MarketStructureSnapshot } from "./market-structure";
import type { VolumeProfileResult } from "./volume-profile";
import { getLayerStyle } from "./layer-styles";

type ThemeColors = {
  ok: string;
  danger: string;
  violet: string;
  accent: string;
  warn: string;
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
    accent: g("--shell-accent", "#38BDF8"),
    warn: g("--wt-warn", "#E2BD74"),
    muted: g("--wt-muted", "#868FA2"),
    text: g("--wt-text", "#E6E9F0"),
    surface: g("--wt-surface", "#0F1218"),
  };
}

function formatCompactNotional(v: number): string {
  const abs = Math.abs(v);
  if (abs >= 1e9) return `${(v / 1e9).toFixed(1)}B`;
  if (abs >= 1e6) return `${(v / 1e6).toFixed(1)}M`;
  if (abs >= 1e3) return `${(v / 1e3).toFixed(abs >= 100e3 ? 0 : 1)}K`;
  return v.toFixed(0);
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
 * Renders forced liquidation bubbles scaled by notional USD over the candle series,
 * snapping mid-bar timestamps cleanly onto the enclosing candle so events never vanish on 5m/15m/1h charts.
 */
export class LiquidationOverlayPrimitive implements ISeriesPrimitive<Time> {
  private _attached: SeriesAttachedParameter<Time> | null = null;
  private events: LiquidationEvent[] = [];
  private barTimes: number[] = [];
  private readonly view: IPrimitivePaneView;

  constructor() {
    const self = this;
    const renderer: IPrimitivePaneRenderer = {
      draw(target) {
        const param = self._attached;
        if (!param || self.events.length === 0) return;

        const colors = readPrimitiveTheme();
        const liqStyle = getLayerStyle("liquidations");
        const ts = param.chart.timeScale();
        const series = param.series;
        const barTimes = self.barTimes;

        target.useMediaCoordinateSpace(({ context, mediaSize }) => {
          const w = mediaSize.width;
          const h = mediaSize.height;
          if (w <= 0 || h <= 0) return;

          context.save();
          context.font = "600 9.5px ui-monospace, SFMono-Regular, monospace";
          const placedLabels: Array<{ x: number; y: number }> = [];

          for (const ev of self.events.slice(-120)) {
            const sec = Math.floor(ev.time > 1e12 ? ev.time / 1000 : ev.time);
            let x = ts.timeToCoordinate(sec as UTCTimestamp);
            if (x === null && barTimes.length > 0) {
              const snapped = snapHeatmapSliceTime(barTimes, sec);
              x = ts.timeToCoordinate(snapped as UTCTimestamp);
            }
            const y = series.priceToCoordinate(ev.price);
            if (
              x === null ||
              y === null ||
              x < -14 ||
              x > w + 14 ||
              y < -14 ||
              y > h + 14
            ) {
              continue;
            }
            const radius = Math.max(
              3.5,
              Math.min(
                12,
                Math.log10(Math.max(1000, ev.notionalUsd)) * 1.45 - 1.5,
              ),
            );
            const isShort = ev.side === "short";
            const col = liqStyle.color || (isShort ? colors.ok : colors.danger);
            context.fillStyle = col;
            context.globalAlpha =
              (ev.notionalUsd >= 100_000 ? 0.36 : 0.24) * liqStyle.opacity;
            context.beginPath();
            context.arc(x, y, radius, 0, Math.PI * 2);
            context.fill();

            context.strokeStyle = col;
            context.globalAlpha = 0.92 * liqStyle.opacity;
            context.lineWidth = ev.notionalUsd >= 250_000 ? 1.6 : 1.2;
            context.beginPath();
            context.arc(x, y, radius, 0, Math.PI * 2);
            context.stroke();

            if (liqStyle.showLabels && ev.notionalUsd >= 100_000) {
              const overlaps = placedLabels.some(
                (p) => Math.abs(p.x - x) < 42 && Math.abs(p.y - y) < 13,
              );
              if (!overlaps) {
                placedLabels.push({ x, y });
                const lbl = `⚡$${formatCompactNotional(ev.notionalUsd)}`;
                const tw = context.measureText(lbl).width;
                const lx = Math.min(w - tw - 6, x + radius + 3);
                const ly = Math.max(12, Math.min(h - 6, y + 3));
                context.fillStyle = colors.surface;
                context.globalAlpha = 0.82 * liqStyle.opacity;
                context.fillRect(lx - 2, ly - 9, tw + 4, 11);
                context.fillStyle = col;
                context.globalAlpha = 0.96 * liqStyle.opacity;
                context.fillText(lbl, lx, ly);
              }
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

  setEvents(events: LiquidationEvent[], candles?: readonly Candle[]) {
    this.events = events;
    if (candles) {
      this.barTimes = candles.map((c) => c.time);
    }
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
        if (!param || !snap || !snap.supported) {
          return;
        }
        const hasAnyLevel =
          snap.callWall > 0 ||
          snap.putWall > 0 ||
          snap.gammaFlip > 0 ||
          snap.maxPain > 0;
        if (snap.strikes.length === 0 && !hasAnyLevel) {
          return;
        }

        const colors = readPrimitiveTheme();
        const layerStyle = getLayerStyle("optionsGex");
        const opacity = layerStyle.opacity;
        const customColor = layerStyle.color;
        const series = param.series;

        target.useMediaCoordinateSpace(({ context, mediaSize }) => {
          const w = mediaSize.width;
          const h = mediaSize.height;
          if (w <= 90 || h <= 40) return;

          let maxAbsGex = 1;
          for (const st of snap.strikes) {
            maxAbsGex = Math.max(maxAbsGex, Math.abs(st.netGexUsd));
          }
          const barMaxW = Math.min(88, w * 0.18);
          const leftPad = 6;
          const rightPad = 8;

          context.save();

          // Horizontal Net GEX bars anchored along the left edge.
          for (const st of snap.strikes) {
            const y = series.priceToCoordinate(st.strike);
            if (y === null || y < -6 || y > h + 6) continue;
            const bw = Math.max(
              2,
              (Math.abs(st.netGexUsd) / maxAbsGex) * barMaxW,
            );
            context.fillStyle =
              customColor || (st.netGexUsd >= 0 ? colors.ok : colors.danger);
            context.globalAlpha = 0.24 * opacity;
            context.fillRect(leftPad, y - 3, bw, 6);
          }

          // Key structural options levels: Call Wall, Put Wall, Gamma Flip, Max Pain.
          const levels: {
            price: number;
            label: string;
            color: string;
            dash: number[];
          }[] = [];
          if (snap.callWall > 0) {
            levels.push({
              price: snap.callWall,
              label: `CALL WALL ${formatMarketPrice(snap.callWall)}`,
              color: customColor || colors.ok,
              dash: [5, 3],
            });
          }
          if (snap.putWall > 0) {
            levels.push({
              price: snap.putWall,
              label: `PUT WALL ${formatMarketPrice(snap.putWall)}`,
              color: customColor || colors.danger,
              dash: [5, 3],
            });
          }
          if (snap.gammaFlip > 0) {
            levels.push({
              price: snap.gammaFlip,
              label: `GAMMA FLIP ${formatMarketPrice(snap.gammaFlip)}`,
              color: customColor || colors.accent,
              dash: [3, 2],
            });
          }
          if (snap.maxPain > 0) {
            levels.push({
              price: snap.maxPain,
              label: `MAX PAIN ${formatMarketPrice(snap.maxPain)}`,
              color: customColor || colors.warn,
              dash: [2, 4],
            });
          }

          context.font = "600 10px ui-monospace, SFMono-Regular, monospace";
          const usedYs: number[] = [];
          const offscreenTop: typeof levels = [];
          const offscreenBottom: typeof levels = [];
          for (const lv of levels) {
            const y = series.priceToCoordinate(lv.price);
            if (y === null) continue;
            if (y < 8) {
              offscreenTop.push(lv);
              continue;
            }
            if (y > h - 8) {
              offscreenBottom.push(lv);
              continue;
            }
            context.strokeStyle = lv.color;
            context.globalAlpha = 0.85 * opacity;
            context.lineWidth = 1.2;
            context.setLineDash(lv.dash);
            context.beginPath();
            context.moveTo(leftPad, y);
            context.lineTo(w - rightPad, y);
            context.stroke();
            context.setLineDash([]);

            if (!layerStyle.showLabels) continue;
            let labelY = Math.max(14, Math.min(h - 6, y - 4));
            for (const prevY of usedYs) {
              if (Math.abs(labelY - prevY) < 14) {
                labelY = Math.min(h - 6, prevY + 14);
              }
            }
            usedYs.push(labelY);
            const tw = context.measureText(lv.label).width;
            const pillW = tw + 10;
            const pillX = Math.max(leftPad + 4, w - rightPad - pillW);
            context.fillStyle = colors.surface;
            context.globalAlpha = Math.min(0.92, 0.84 * opacity + 0.08);
            context.fillRect(pillX, labelY - 10, pillW, 13);
            context.fillStyle = lv.color;
            context.globalAlpha = Math.min(1, 0.96 * opacity + 0.04);
            context.fillText(lv.label, pillX + 5, labelY);
          }

          // When zoomed into lower timeframes (e.g. 5m), show compact directional
          // edge markers for options levels currently above/below the visible range.
          if (layerStyle.showLabels) {
            offscreenTop.sort((a, b) => b.price - a.price);
            let topY = 16;
            for (const lv of offscreenTop) {
              if (topY > h * 0.35) break;
              const text = `↑ ${lv.label}`;
              const tw = context.measureText(text).width;
              const pillW = tw + 10;
              const pillX = Math.max(leftPad + 4, w - rightPad - pillW);
              context.fillStyle = colors.surface;
              context.globalAlpha = Math.min(0.86, 0.74 * opacity + 0.08);
              context.fillRect(pillX, topY - 10, pillW, 13);
              context.fillStyle = lv.color;
              context.globalAlpha = Math.min(0.92, 0.82 * opacity + 0.06);
              context.fillText(text, pillX + 5, topY);
              topY += 15;
            }
            offscreenBottom.sort((a, b) => a.price - b.price);
            let botY = h - 10;
            for (const lv of offscreenBottom) {
              if (botY < h * 0.65) break;
              const text = `↓ ${lv.label}`;
              const tw = context.measureText(text).width;
              const pillW = tw + 10;
              const pillX = Math.max(leftPad + 4, w - rightPad - pillW);
              context.fillStyle = colors.surface;
              context.globalAlpha = Math.min(0.86, 0.74 * opacity + 0.08);
              context.fillRect(pillX, botY - 10, pillW, 13);
              context.fillStyle = lv.color;
              context.globalAlpha = Math.min(0.92, 0.82 * opacity + 0.06);
              context.fillText(text, pillX + 5, botY);
              botY -= 15;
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

  setSnapshot(snapshot: OptionsGEXSnapshot | null) {
    this.snapshot = snapshot;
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
        const vpStyle = getLayerStyle("volumeProfile");
        const vpAccent = vpStyle.color || colors.accent;
        const vpPocColor = vpStyle.color || colors.warn;
        const series = param.series;

        target.useMediaCoordinateSpace(({ context, mediaSize }) => {
          const w = mediaSize.width;
          const h = mediaSize.height;
          if (w <= 90 || h <= 40) return;

          const maxVol = Math.max(1e-9, prof.maxRowVolume);
          const profileMaxWidth = Math.min(126, w * 0.25);
          const rightPad = 6;

          context.save();

          // 70% Value Area band + explicit VAH / VAL dashed reference boundaries
          const yVah = series.priceToCoordinate(prof.vah);
          const yVal = series.priceToCoordinate(prof.val);
          if (yVah !== null && yVal !== null) {
            const top = Math.min(yVah, yVal);
            const bandH = Math.max(2, Math.abs(yVal - yVah));
            context.fillStyle = vpAccent;
            context.globalAlpha = 0.045 * vpStyle.opacity;
            context.fillRect(0, top, w, bandH);

            context.font = "600 9.5px ui-monospace, SFMono-Regular, monospace";
            for (const [label, yLine] of [
              [prof.mode === "session" ? "SES VAH" : "VAH", yVah],
              [prof.mode === "session" ? "SES VAL" : "VAL", yVal],
            ] as const) {
              if (yLine < 8 || yLine > h - 8) continue;
              context.strokeStyle = vpAccent;
              context.globalAlpha = 0.48 * vpStyle.opacity;
              context.lineWidth = 1;
              context.setLineDash([3, 4]);
              context.beginPath();
              context.moveTo(0, yLine);
              context.lineTo(w - rightPad, yLine);
              context.stroke();
              context.setLineDash([]);
              if (vpStyle.showLabels) {
                context.fillStyle = colors.muted;
                context.globalAlpha = 0.85 * vpStyle.opacity;
                context.fillText(label, 8, Math.max(11, yLine - 3));
              }
            }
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
            const alpha =
              (row.isPoc ? 0.85 : row.inValueArea ? 0.52 : 0.24) *
              vpStyle.opacity;

            if (sellW > 0) {
              context.fillStyle = vpStyle.color || colors.danger;
              context.globalAlpha = alpha;
              context.fillRect(
                w - rightPad - sellW,
                y - rowH * 0.5,
                sellW,
                rowH,
              );
            }
            if (buyW > 0) {
              context.fillStyle = vpStyle.color || colors.ok;
              context.globalAlpha = vpStyle.color ? alpha * 0.65 : alpha;
              context.fillRect(
                w - rightPad - sellW - buyW,
                y - rowH * 0.5,
                buyW,
                rowH,
              );
            }
            if (row.isHvn || row.isLvn) {
              context.fillStyle = row.isHvn ? colors.text : colors.muted;
              context.globalAlpha = 0.9 * vpStyle.opacity;
              context.fillRect(
                w - rightPad + 1,
                y - Math.max(1, rowH * 0.3),
                3,
                Math.max(2, rowH * 0.6),
              );
            }
          }

          // Naked (virgin) prior-session POC extensions in Session mode
          if (prof.nakedPocs && prof.nakedPocs.length > 0) {
            context.font = "600 9.5px ui-monospace, SFMono-Regular, monospace";
            for (const np of prof.nakedPocs) {
              const yNp = series.priceToCoordinate(np.price);
              if (yNp === null || yNp < 8 || yNp > h - 8) continue;
              context.strokeStyle = vpPocColor;
              context.globalAlpha = 0.62 * vpStyle.opacity;
              context.lineWidth = 1;
              context.setLineDash([2, 3]);
              context.beginPath();
              context.moveTo(0, yNp);
              context.lineTo(w - rightPad, yNp);
              context.stroke();
              context.setLineDash([]);
              if (vpStyle.showLabels) {
                context.fillStyle = vpPocColor;
                context.globalAlpha = 0.9 * vpStyle.opacity;
                context.fillText("nPOC", 8, Math.max(11, yNp - 3));
              }
            }
          }

          // POC dashed reference line + tag
          const yPoc = series.priceToCoordinate(prof.poc);
          if (yPoc !== null && yPoc >= 0 && yPoc <= h) {
            context.strokeStyle = vpPocColor;
            context.globalAlpha = 0.88 * vpStyle.opacity;
            context.lineWidth = 1.2;
            context.setLineDash([4, 3]);
            context.beginPath();
            context.moveTo(0, yPoc);
            context.lineTo(w - rightPad, yPoc);
            context.stroke();
            context.setLineDash([]);

            if (vpStyle.showLabels) {
              const lbl = prof.mode === "session" ? "SES POC" : "VP POC";
              context.fillStyle = vpPocColor;
              context.globalAlpha = 0.94 * vpStyle.opacity;
              context.font = "600 10px ui-monospace, SFMono-Regular, monospace";
              context.fillText(lbl, 8, Math.max(12, yPoc - 4));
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

  setProfile(profile: VolumeProfileResult | null) {
    this.profile = profile;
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

export interface MarketStructureOverlayConfig {
  showBreaks: boolean;
  showFvgs: boolean;
  showSessions: boolean;
}

/**
 * Renders causal institutional Market Structure directly on the chart canvas:
 * - BOS / CHoCH horizontal pivot-to-break rays with inline labels
 * - 3-candle Fair Value Gaps (FVG) with 50% CE midlines & causal mitigation shading
 * - Asia / London / NY Session High & Low levels + Liquidity Sweep markers
 */
export class MarketStructurePrimitive implements ISeriesPrimitive<Time> {
  private _attached: SeriesAttachedParameter<Time> | null = null;
  private snapshot: MarketStructureSnapshot | null = null;
  private barTimes: number[] = [];
  private cfg: MarketStructureOverlayConfig = {
    showBreaks: false,
    showFvgs: false,
    showSessions: false,
  };
  private readonly view: IPrimitivePaneView;

  constructor() {
    const self = this;
    const renderer: IPrimitivePaneRenderer = {
      draw(target) {
        const param = self._attached;
        const snap = self.snapshot;
        if (
          !param ||
          !snap ||
          (!self.cfg.showBreaks && !self.cfg.showFvgs && !self.cfg.showSessions)
        ) {
          return;
        }
        const colors = readPrimitiveTheme();
        const ts = param.chart.timeScale();
        const series = param.series;
        const barTimes = self.barTimes;

        const timeToX = (t: number): number | null => {
          const direct = ts.timeToCoordinate(t as UTCTimestamp);
          if (direct !== null) return Number(direct);
          if (barTimes.length === 0) return null;
          const snapped = snapHeatmapSliceTime(barTimes, t);
          const fallback = ts.timeToCoordinate(snapped as UTCTimestamp);
          return fallback !== null ? Number(fallback) : null;
        };

        target.useMediaCoordinateSpace(({ context, mediaSize }) => {
          const w = mediaSize.width;
          const h = mediaSize.height;
          if (w <= 40 || h <= 40) return;

          context.save();

          // 1. Fair Value Gaps (FVG) — shaded imbalance rectangles + 50% CE equilibrium midline
          if (self.cfg.showFvgs && snap.fvgs.length > 0) {
            const fvgStyle = getLayerStyle("fvgZones");
            context.font = "600 9px ui-monospace, SFMono-Regular, monospace";
            for (const g of snap.fvgs) {
              const x1 = timeToX(g.startTime);
              const x2Raw = g.mitigatedTime ? timeToX(g.mitigatedTime) : w - 8;
              const yTop = series.priceToCoordinate(g.top);
              const yBot = series.priceToCoordinate(g.bottom);
              if (yTop === null || yBot === null) continue;
              const left = x1 !== null ? Math.max(0, x1) : 0;
              const right =
                x2Raw !== null
                  ? Math.min(w - 6, Math.max(left + 12, x2Raw))
                  : w - 6;
              if (right < 0 || left > w) continue;

              const top = Math.min(Number(yTop), Number(yBot));
              const boxH = Math.max(3, Math.abs(Number(yBot) - Number(yTop)));
              if (top > h + 10 || top + boxH < -10) continue;

              const col =
                fvgStyle.color ||
                (g.direction === "bull" ? colors.ok : colors.danger);
              const fillAlpha = (g.mitigated ? 0.05 : 0.14) * fvgStyle.opacity;
              const borderAlpha = (g.mitigated ? 0.2 : 0.52) * fvgStyle.opacity;

              context.fillStyle = col;
              context.globalAlpha = fillAlpha;
              context.fillRect(left, top, right - left, boxH);

              context.strokeStyle = col;
              context.globalAlpha = borderAlpha;
              context.lineWidth = 1;
              context.strokeRect(left, top, right - left, boxH);

              // 50% CE equilibrium dashed line on open FVGs
              if (!g.mitigated && boxH >= 8) {
                const yMid = series.priceToCoordinate(g.mid);
                if (yMid !== null) {
                  context.setLineDash([2, 3]);
                  context.globalAlpha = 0.45 * fvgStyle.opacity;
                  context.beginPath();
                  context.moveTo(left, Number(yMid));
                  context.lineTo(right, Number(yMid));
                  context.stroke();
                  context.setLineDash([]);
                }
              }
              if (
                fvgStyle.showLabels &&
                !g.mitigated &&
                right - left >= 36 &&
                boxH >= 11
              ) {
                context.fillStyle = col;
                context.globalAlpha = 0.85 * fvgStyle.opacity;
                context.fillText("FVG", left + 4, top + 9);
              }
            }
          }

          // 2. Session High / Low ranges & Liquidity Sweeps (Asia / London / NY)
          if (self.cfg.showSessions && snap.sessionLevels.length > 0) {
            const sesStyle = getLayerStyle("sessionSweeps");
            const usedRightLabelYs: number[] = [];
            context.font = "600 9.5px ui-monospace, SFMono-Regular, monospace";
            for (const lvl of snap.sessionLevels) {
              const xEndHi = lvl.sweptHighTime
                ? timeToX(lvl.sweptHighTime)
                : w - 8;
              const xEndLo = lvl.sweptLowTime
                ? timeToX(lvl.sweptLowTime)
                : w - 8;
              const xHiOrigin = timeToX(lvl.highTime);
              const xLoOrigin = timeToX(lvl.lowTime);
              const yHi = series.priceToCoordinate(lvl.high);
              const yLo = series.priceToCoordinate(lvl.low);

              const drawSessionRay = (
                xStart: number | null,
                xEnd: number | null,
                y: number | null,
                tag: string,
                swept: boolean,
                col: string,
              ) => {
                if (y === null || y < 8 || y > h - 8) return;
                const sx = xStart !== null ? Math.max(0, xStart) : 0;
                const ex = xEnd !== null ? Math.min(w - 6, xEnd) : w - 6;
                if (ex <= sx + 4 || sx > w || ex < 0) return;
                context.strokeStyle = col;
                context.globalAlpha = (swept ? 0.35 : 0.68) * sesStyle.opacity;
                context.lineWidth = 1;
                context.setLineDash(swept ? [2, 3] : [5, 3]);
                context.beginPath();
                context.moveTo(sx, y);
                context.lineTo(ex, y);
                context.stroke();
                context.setLineDash([]);
                if (sesStyle.showLabels && !swept && ex - sx > 44) {
                  let ly = Math.max(12, Math.min(h - 6, y - 3));
                  let guard = 0;
                  while (
                    usedRightLabelYs.some((uy) => Math.abs(uy - ly) < 12) &&
                    guard < 6
                  ) {
                    ly = ly + 12 <= h - 6 ? ly + 12 : Math.max(12, ly - 12);
                    guard += 1;
                  }
                  usedRightLabelYs.push(ly);
                  const tw = context.measureText(tag).width;
                  const lx = Math.max(6, ex - tw - 4);
                  context.fillStyle = colors.surface;
                  context.globalAlpha = 0.72 * sesStyle.opacity;
                  context.fillRect(lx - 2, ly - 9, tw + 4, 11);
                  context.fillStyle = col;
                  context.globalAlpha = 0.9 * sesStyle.opacity;
                  context.fillText(tag, lx, ly);
                }
              };

              drawSessionRay(
                xHiOrigin,
                xEndHi,
                yHi !== null ? Number(yHi) : null,
                `${lvl.label} H`,
                Boolean(lvl.sweptHighTime),
                sesStyle.color || colors.warn,
              );
              drawSessionRay(
                xLoOrigin,
                xEndLo,
                yLo !== null ? Number(yLo) : null,
                `${lvl.label} L`,
                Boolean(lvl.sweptLowTime),
                sesStyle.color || colors.accent,
              );
            }

            // Liquidity Sweep markers & badges
            for (const sw of snap.sweeps) {
              const xSw = timeToX(sw.sweepTime);
              const yLv = series.priceToCoordinate(sw.levelPrice);
              if (xSw === null || yLv === null) continue;
              if (xSw < -20 || xSw > w + 20 || yLv < 8 || yLv > h - 8) continue;
              const col =
                sesStyle.color ||
                (sw.side === "low" ? colors.ok : colors.danger);
              context.fillStyle = col;
              context.globalAlpha = 0.92 * sesStyle.opacity;
              context.beginPath();
              context.arc(xSw, Number(yLv), 3.5, 0, Math.PI * 2);
              context.fill();

              if (sesStyle.showLabels) {
                const lbl = `⚡ ${sw.label}`;
                const tw = context.measureText(lbl).width;
                const bx = Math.max(
                  4,
                  Math.min(w - tw - 10, xSw - tw * 0.5 - 3),
                );
                const by =
                  sw.side === "high"
                    ? Math.max(12, Number(yLv) - 16)
                    : Math.min(h - 14, Number(yLv) + 6);
                context.fillStyle = colors.surface;
                context.globalAlpha = 0.88 * sesStyle.opacity;
                context.fillRect(bx, by, tw + 6, 13);
                context.strokeStyle = col;
                context.globalAlpha = 0.72 * sesStyle.opacity;
                context.lineWidth = 1;
                context.strokeRect(bx, by, tw + 6, 13);
                context.fillStyle = col;
                context.globalAlpha = 0.96 * sesStyle.opacity;
                context.fillText(lbl, bx + 3, by + 10);
              }
            }
          }

          // 3. BOS / CHoCH structural breaks — pivot-to-break rays + inline labels
          if (self.cfg.showBreaks && snap.breaks.length > 0) {
            const smcStyle = getLayerStyle("smcStructure");
            context.font = "600 9.5px ui-monospace, SFMono-Regular, monospace";
            for (const br of snap.breaks) {
              const x1 = timeToX(br.pivotTime);
              const x2 = timeToX(br.breakTime);
              const y = series.priceToCoordinate(br.price);
              if (x2 === null || y === null) continue;
              const sx = x1 !== null ? Math.max(0, x1) : Math.max(0, x2 - 48);
              const ex = Math.min(w - 4, x2);
              if (ex < 0 || sx > w || y < 8 || y > h - 8) continue;

              const col =
                smcStyle.color ||
                (br.direction === "bull" ? colors.ok : colors.danger);
              const isChoch = br.kind === "CHoCH";
              context.strokeStyle = col;
              context.globalAlpha = (isChoch ? 0.92 : 0.72) * smcStyle.opacity;
              context.lineWidth = isChoch ? 1.5 : 1;
              context.setLineDash(isChoch ? [] : [4, 3]);
              context.beginPath();
              context.moveTo(sx, Number(y));
              context.lineTo(ex, Number(y));
              context.stroke();
              context.setLineDash([]);

              if (smcStyle.showLabels) {
                const text = `${br.kind} · ${br.swingTag}`;
                const tw = context.measureText(text).width;
                const midX = Math.max(
                  4,
                  Math.min(w - tw - 6, (sx + ex) * 0.5 - tw * 0.5),
                );
                const ty =
                  br.direction === "bull"
                    ? Math.max(11, Number(y) - 4)
                    : Math.min(h - 4, Number(y) + 11);
                context.fillStyle = colors.surface;
                context.globalAlpha = 0.78 * smcStyle.opacity;
                context.fillRect(midX - 2, ty - 9, tw + 4, 11);
                context.fillStyle = col;
                context.globalAlpha = 0.96 * smcStyle.opacity;
                context.fillText(text, midX, ty);
              }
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

  setState(
    snapshot: MarketStructureSnapshot | null,
    candles: readonly Candle[],
    cfg: MarketStructureOverlayConfig,
  ) {
    this.snapshot = snapshot;
    this.barTimes = candles.map((c) => c.time);
    this.cfg = cfg;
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

/**
 * Renders adaptive-LOD On-Candle Delta Footprint directly on the main candlestick chart:
 * - Zoomed out (< 34px/bar): crisp bar Delta pill + VPOC marker + stacked imbalance rays + unfinished auction tags
 * - Zoomed in (>= 34px/bar): full Bid × Ask cluster cells with 300% diagonal imbalance highlights + VPOC box
 */
export class FootprintOverlayPrimitive implements ISeriesPrimitive<Time> {
  private _attached: SeriesAttachedParameter<Time> | null = null;
  private bars: FootprintBar[] = [];
  private readonly view: IPrimitivePaneView;

  constructor() {
    const self = this;
    const renderer: IPrimitivePaneRenderer = {
      draw(target) {
        const param = self._attached;
        if (!param || self.bars.length === 0) return;

        const colors = readPrimitiveTheme();
        const fpStyle = getLayerStyle("onCandleFootprint");
        const fpVpocColor = fpStyle.color || colors.warn;
        const ts = param.chart.timeScale();
        const series = param.series;

        target.useMediaCoordinateSpace(({ context, mediaSize }) => {
          const w = mediaSize.width;
          const h = mediaSize.height;
          if (w <= 40 || h <= 40) return;

          const visibleBars: Array<{ bar: FootprintBar; x: number }> = [];
          for (const bar of self.bars) {
            const x = ts.timeToCoordinate(bar.time as UTCTimestamp);
            if (x === null || x < -40 || x > w + 40) continue;
            visibleBars.push({ bar, x: Number(x) });
          }
          if (visibleBars.length === 0) return;

          let pxPerBar = 14;
          if (visibleBars.length >= 2) {
            let gapSum = 0;
            let gapCnt = 0;
            for (let i = 1; i < visibleBars.length; i += 1) {
              const g = Math.abs(visibleBars[i].x - visibleBars[i - 1].x);
              if (g > 1 && g < 300) {
                gapSum += g;
                gapCnt += 1;
              }
            }
            if (gapCnt > 0) pxPerBar = gapSum / gapCnt;
          }

          const showCells = pxPerBar >= 36;
          context.save();

          for (const { bar, x } of visibleBars) {
            const yHigh = series.priceToCoordinate(bar.high);
            const yLow = series.priceToCoordinate(bar.low);
            if (yHigh === null || yLow === null) continue;

            // Stacked imbalance extension rays (subtle institutional support/resistance)
            if (bar.stackedImbalances && bar.stackedImbalances.length > 0) {
              for (const zone of bar.stackedImbalances) {
                const y1 = series.priceToCoordinate(zone.endPrice);
                const y2 = series.priceToCoordinate(zone.startPrice);
                if (y1 === null || y2 === null) continue;
                const zTop = Math.min(Number(y1), Number(y2));
                const zH = Math.max(3, Math.abs(Number(y2) - Number(y1)));
                const zCol =
                  fpStyle.color ||
                  (zone.side === "buy" ? colors.ok : colors.danger);
                context.fillStyle = zCol;
                context.globalAlpha = 0.12 * fpStyle.opacity;
                context.fillRect(
                  x,
                  zTop,
                  Math.min(w - x - 4, pxPerBar * 5),
                  zH,
                );
                context.strokeStyle = zCol;
                context.globalAlpha = 0.55 * fpStyle.opacity;
                context.lineWidth = 1;
                context.beginPath();
                context.moveTo(x, zTop + zH * 0.5);
                context.lineTo(
                  Math.min(w - 4, x + pxPerBar * 5),
                  zTop + zH * 0.5,
                );
                context.stroke();
              }
            }

            // Bar VPOC marker
            const yPoc =
              bar.vpoc > 0 ? series.priceToCoordinate(bar.vpoc) : null;
            if (yPoc !== null && yPoc >= 4 && yPoc <= h - 4) {
              const halfW = Math.max(4, Math.min(26, pxPerBar * 0.42));
              context.strokeStyle = fpVpocColor;
              context.globalAlpha = 0.9 * fpStyle.opacity;
              context.lineWidth = 1.4;
              context.strokeRect(x - halfW, Number(yPoc) - 4, halfW * 2, 8);
            }

            // Unfinished Auction (UA) high/low tags
            if (
              fpStyle.showLabels &&
              (bar.unfinishedHigh || bar.unfinishedLow)
            ) {
              context.font =
                "700 8.5px ui-monospace, SFMono-Regular, monospace";
              context.fillStyle = fpVpocColor;
              context.globalAlpha = 0.92 * fpStyle.opacity;
              if (bar.unfinishedHigh && Number(yHigh) > 12) {
                context.fillText("UA", x - 6, Number(yHigh) - 4);
              }
              if (bar.unfinishedLow && Number(yLow) < h - 12) {
                context.fillText("UA", x - 6, Number(yLow) + 11);
              }
            }

            // Zoomed-in Bid × Ask level cells
            if (showCells && bar.levels && bar.levels.length > 0) {
              const enriched = enrichBarLevels(bar.levels, bar).levels;
              const cellW = Math.max(32, Math.min(68, pxPerBar * 0.86));
              const halfCellW = cellW * 0.5;
              let maxLvlVol = 1e-9;
              for (const lv of enriched) {
                maxLvlVol = Math.max(maxLvlVol, lv.bidVol + lv.askVol);
              }
              context.font = "600 9px ui-monospace, SFMono-Regular, monospace";
              context.textAlign = "center";
              context.textBaseline = "middle";
              let lastDrawnY = -999;
              for (const lv of enriched) {
                const ly = series.priceToCoordinate(lv.price);
                if (ly === null || ly < 6 || ly > h - 6) continue;
                const yNum = Number(ly);
                if (Math.abs(yNum - lastDrawnY) < 10) continue;
                lastDrawnY = yNum;

                const lvlTot = lv.bidVol + lv.askVol;
                const frac = Math.min(1, lvlTot / maxLvlVol);
                const cellCol =
                  lv.buyImbalance || lv.delta > 0
                    ? colors.ok
                    : lv.sellImbalance || lv.delta < 0
                      ? colors.danger
                      : colors.muted;
                context.fillStyle = cellCol;
                context.globalAlpha =
                  (lv.buyImbalance || lv.sellImbalance
                    ? 0.38
                    : 0.12 + frac * 0.16) * fpStyle.opacity;
                context.fillRect(x - halfCellW, yNum - 4.5, cellW, 9);

                if (lv.price === bar.vpoc) {
                  context.strokeStyle = fpVpocColor;
                  context.globalAlpha = 0.9 * fpStyle.opacity;
                  context.lineWidth = 1;
                  context.strokeRect(x - halfCellW, yNum - 4.5, cellW, 9);
                }

                if (fpStyle.showLabels) {
                  const txt = `${formatCompactNotional(lv.bidVol)}×${formatCompactNotional(lv.askVol)}`;
                  context.fillStyle =
                    lv.buyImbalance || lv.sellImbalance
                      ? colors.text
                      : colors.muted;
                  context.globalAlpha = 0.95 * fpStyle.opacity;
                  context.fillText(txt, x, yNum, cellW - 2);
                }
              }
              context.textAlign = "left";
              context.textBaseline = "alphabetic";
            }

            // Per-bar Delta pill below candle low (when spacing permits)
            if (
              fpStyle.showLabels &&
              pxPerBar >= 22 &&
              Number.isFinite(bar.delta)
            ) {
              const deltaSign = bar.delta >= 0 ? "+" : "-";
              const deltaTxt = `${deltaSign}${formatCompactNotional(Math.abs(bar.delta))}`;
              context.font = "600 9px ui-monospace, SFMono-Regular, monospace";
              const tw = context.measureText(deltaTxt).width;
              const pillY = Math.min(h - 14, Math.max(12, Number(yLow) + 6));
              context.fillStyle = colors.surface;
              context.globalAlpha = 0.82 * fpStyle.opacity;
              context.fillRect(x - tw * 0.5 - 2, pillY, tw + 4, 11);
              context.fillStyle = bar.delta >= 0 ? colors.ok : colors.danger;
              context.globalAlpha = 0.94 * fpStyle.opacity;
              context.fillText(deltaTxt, x - tw * 0.5, pillY + 9);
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

  setBars(bars: FootprintBar[]) {
    this.bars = bars;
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
