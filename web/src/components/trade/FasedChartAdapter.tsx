import { useEffect, useRef } from "react";
import {
  CandlestickSeries,
  createChart,
  createSeriesMarkers,
  HistogramSeries,
  LineSeries,
  LineStyle,
  type IChartApi,
  type IPriceLine,
  type ISeriesApi,
  type ISeriesMarkersPluginApi,
  type SeriesMarker,
  type Time,
  type UTCTimestamp,
} from "lightweight-charts";
import type { ChartEventPin } from "../../news";
import type { TradeOrderPlan } from "../../trade-engine";
import type { CrosshairBus } from "../../stream-store";
import type {
  PaperPosition,
  ScriptPlotSeries,
  ScriptSignalMarker,
} from "../../quantlab-desk";
import {
  computeFibLevels,
  type Candle,
  type ChartDrawing,
  type CompositePoint,
  type CrosshairSyncPoint,
  type DrawingToolMode,
  type LiquidationEvent,
  type OptionsGEXSnapshot,
  type OrderbookHeatmap,
  type PaperOrderPreview,
  type TPOSessionProfile,
} from "../../market-data";
import {
  HeatmapPrimitive,
  LiquidationOverlayPrimitive,
  OptionsGexPrimitive,
  TPOProfilePrimitive,
} from "./orderflow-primitives";

export type ChartAdapterHandle = {
  updateCandle: (c: Candle) => void;
};

function pricePrecisionFor(price: number): {
  precision: number;
  minMove: number;
} {
  const abs = Math.abs(price);
  if (!Number.isFinite(abs) || abs === 0 || abs >= 100) {
    return { precision: 2, minMove: 0.01 };
  }
  if (abs >= 0.01) {
    return { precision: 4, minMove: 0.0001 };
  }
  if (abs >= 0.0001) {
    return { precision: 6, minMove: 0.000001 };
  }
  return { precision: 8, minMove: 0.00000001 };
}

function findNearestBarForTime(
  list: Candle[],
  targetTime: number,
): Candle | null {
  if (list.length === 0 || !Number.isFinite(targetTime)) return null;
  let lo = 0;
  let hi = list.length - 1;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (list[mid].time < targetTime) lo = mid + 1;
    else hi = mid;
  }
  let best = list[lo];
  if (lo > 0) {
    const prev = list[lo - 1];
    if (Math.abs(prev.time - targetTime) < Math.abs(best.time - targetTime)) {
      best = prev;
    }
  }
  const avgStep =
    list.length >= 2
      ? Math.max(
          60,
          Math.abs(list[list.length - 1].time - list[0].time) /
            (list.length - 1),
        )
      : 3600;
  const maxGap = Math.max(avgStep, 3600);
  if (Math.abs(best.time - targetTime) > maxGap) return null;
  return best;
}

type ChartPalette = {
  surface: string;
  bg: string;
  border: string;
  text: string;
  muted: string;
  ok: string;
  danger: string;
  chartCross: string;
  cyan: string;
  coral: string;
  violet: string;
};

function resolveThemePalette(): ChartPalette {
  const s = getComputedStyle(document.documentElement);
  const read = (name: string, fallback: string) =>
    s.getPropertyValue(name).trim() || fallback;
  return {
    surface: read("--wt-surface", "#0F1218"),
    bg: read("--wt-bg", "#0A0C10"),
    border: read(
      "--wt-chart-grid",
      read("--wt-border", "rgba(148, 163, 184, 0.05)"),
    ),
    text: read("--wt-text", "#E6E9F0"),
    muted: read("--wt-muted", "#8D96A8"),
    ok: read("--wt-ok-fill", read("--wt-ok", "#2FB88C")),
    danger: read("--wt-danger-fill", read("--wt-danger", "#E0566F")),
    chartCross: read("--wt-chart-cross", "rgba(134, 143, 162, 0.45)"),
    cyan: read("--wt-ok-fill", read("--wt-cyan", "#2FB88C")),
    coral: read("--wt-danger-fill", read("--wt-coral", "#E0566F")),
    violet: read("--wt-warn-fill", read("--wt-coral", "#E5476A")),
  };
}

function toneToColor(tone: string, p: ChartPalette): string {
  switch (tone) {
    case "accent":
    case "cyan":
    case "bull":
      return p.cyan;
    case "danger":
    case "coral":
    case "bear":
      return p.coral;
    default:
      return p.violet;
  }
}

export function FasedChartAdapter({
  tileId,
  seriesKey = tileId,
  candles,
  tool,
  drawings,
  paperOrders,
  scriptTimes,
  scriptPlots,
  scriptSignals,
  deskPositions,
  tradePlans,
  eventPins = [],
  heatmap = null,
  tpoProfile = null,
  liquidations = [],
  compositeHistory = [],
  optionsGex = null,
  showHeatmap = false,
  showTPO = false,
  showLiquidations = false,
  showCompositePane = false,
  showOptionsGex = false,
  syncedCrosshair = null,
  crosshairBus,
  syncCrosshair = true,
  onReadyHandle,
  onCrosshairMove,
  onAddDrawing,
  onAddPaperOrder,
  onSelectEventPin,
}: {
  tileId: string;
  seriesKey?: string;
  candles: Candle[];
  tool: DrawingToolMode;
  drawings: ChartDrawing[];
  paperOrders: PaperOrderPreview[];
  scriptTimes?: number[];
  scriptPlots?: ScriptPlotSeries[];
  scriptSignals?: ScriptSignalMarker[];
  deskPositions?: PaperPosition[];
  tradePlans?: TradeOrderPlan[];
  eventPins?: ChartEventPin[];
  heatmap?: OrderbookHeatmap | null;
  tpoProfile?: TPOSessionProfile | null;
  liquidations?: LiquidationEvent[];
  compositeHistory?: CompositePoint[];
  optionsGex?: OptionsGEXSnapshot | null;
  showHeatmap?: boolean;
  showTPO?: boolean;
  showLiquidations?: boolean;
  showCompositePane?: boolean;
  showOptionsGex?: boolean;
  syncedCrosshair?: CrosshairSyncPoint | null;
  crosshairBus?: CrosshairBus;
  syncCrosshair?: boolean;
  onReadyHandle?: (handle: ChartAdapterHandle | null) => void;
  onCrosshairMove?: (pt: CrosshairSyncPoint) => void;
  onAddDrawing: (d: ChartDrawing) => void;
  onAddPaperOrder: (o: PaperOrderPreview) => void;
  onSelectEventPin?: (pin: ChartEventPin) => void;
}) {
  const hostRef = useRef<HTMLDivElement>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleSeriesRef = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const volumeSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const candlesRef = useRef<Candle[]>([]);
  const fittedSeriesKeyRef = useRef<string>("");
  const seriesKeyRef = useRef(seriesKey);
  seriesKeyRef.current = seriesKey;
  const syncEnabledRef = useRef(syncCrosshair);
  syncEnabledRef.current = syncCrosshair;
  const priceLinesRef = useRef<IPriceLine[]>([]);
  const trendSeriesRef = useRef<ISeriesApi<"Line">[]>([]);
  const scriptSeriesRef = useRef<ISeriesApi<"Line">[]>([]);
  const markersPluginRef = useRef<ISeriesMarkersPluginApi<Time> | null>(null);
  const heatmapPrimitiveRef = useRef<HeatmapPrimitive | null>(null);
  const tpoPrimitiveRef = useRef<TPOProfilePrimitive | null>(null);
  const liqPrimitiveRef = useRef<LiquidationOverlayPrimitive | null>(null);
  const gexPrimitiveRef = useRef<OptionsGexPrimitive | null>(null);
  const compositeCvdSeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const compositeDeltaSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const paletteRef = useRef<ChartPalette>(resolveThemePalette());
  const pendingAnchorRef = useRef<{ time: number; price: number } | null>(null);
  const suppressEmitRef = useRef(false);

  const toolRef = useRef(tool);
  toolRef.current = tool;
  const eventPinsRef = useRef(eventPins);
  eventPinsRef.current = eventPins;
  const callbacksRef = useRef({
    onReadyHandle,
    onCrosshairMove,
    onAddDrawing,
    onAddPaperOrder,
    onSelectEventPin,
  });
  callbacksRef.current = {
    onReadyHandle,
    onCrosshairMove,
    onAddDrawing,
    onAddPaperOrder,
    onSelectEventPin,
  };

  useEffect(() => {
    pendingAnchorRef.current = null;
  }, [tool]);

  useEffect(() => {
    const el = hostRef.current;
    if (!el) return;
    const p = resolveThemePalette();
    paletteRef.current = p;

    const chart = createChart(el, {
      width: Math.max(el.clientWidth, 160),
      height: Math.max(el.clientHeight, 140),
      layout: {
        background: { color: p.surface },
        textColor: p.muted,
        fontFamily: "inherit",
        fontSize: 11,
        attributionLogo: false,
      },
      grid: {
        vertLines: { color: p.border },
        horzLines: { color: p.border },
      },
      rightPriceScale: {
        borderColor: p.border,
      },
      timeScale: {
        borderColor: p.border,
        timeVisible: true,
        secondsVisible: false,
      },
      crosshair: {
        vertLine: { color: p.chartCross, style: LineStyle.Dashed },
        horzLine: { color: p.chartCross, style: LineStyle.Dashed },
      },
    });

    const cSeries = chart.addSeries(CandlestickSeries, {
      upColor: p.ok,
      downColor: p.danger,
      borderUpColor: p.ok,
      borderDownColor: p.danger,
      wickUpColor: p.ok,
      wickDownColor: p.danger,
    });

    const vSeries = chart.addSeries(HistogramSeries, {
      priceScaleId: "vol",
      priceFormat: { type: "volume" },
    });
    vSeries.priceScale().applyOptions({
      scaleMargins: { top: 0.82, bottom: 0 },
    });

    chartRef.current = chart;
    candleSeriesRef.current = cSeries;
    volumeSeriesRef.current = vSeries;
    markersPluginRef.current = createSeriesMarkers(cSeries, []);

    const applyTheme = () => {
      const next = resolveThemePalette();
      paletteRef.current = next;
      chart.applyOptions({
        layout: {
          background: { color: next.surface },
          textColor: next.muted,
        },
        grid: {
          vertLines: { color: next.border },
          horzLines: { color: next.border },
        },
        rightPriceScale: { borderColor: next.border },
        timeScale: { borderColor: next.border },
        crosshair: {
          vertLine: { color: next.chartCross, style: LineStyle.Dashed },
          horzLine: { color: next.chartCross, style: LineStyle.Dashed },
        },
      });
      cSeries.applyOptions({
        upColor: next.ok,
        downColor: next.danger,
        borderUpColor: next.ok,
        borderDownColor: next.danger,
        wickUpColor: next.ok,
        wickDownColor: next.danger,
      });
    };

    const mo = new MutationObserver(applyTheme);
    mo.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["data-theme"],
    });

    const ro = new ResizeObserver((entries) => {
      const rect = entries[0]?.contentRect;
      if (!rect || rect.width <= 0 || rect.height <= 0) return;
      chart.resize(Math.floor(rect.width), Math.floor(rect.height));
    });
    ro.observe(el);

    chart.subscribeCrosshairMove((param) => {
      if (suppressEmitRef.current) return;
      const t = typeof param.time === "number" ? param.time : null;
      const rawPoint = param.point
        ? cSeries.coordinateToPrice(param.point.y)
        : null;
      const pt: CrosshairSyncPoint = {
        sourceId: tileId,
        time: t,
        price: typeof rawPoint === "number" ? rawPoint : null,
      };
      if (syncEnabledRef.current) {
        crosshairBus?.publish(pt);
      }
      callbacksRef.current.onCrosshairMove?.(pt);
    });

    chart.subscribeClick((param) => {
      const activeTool = toolRef.current;
      if (activeTool === "none") {
        const pins = eventPinsRef.current;
        if (
          typeof param.time === "number" &&
          pins.length > 0 &&
          callbacksRef.current.onSelectEventPin
        ) {
          const clickedTime = param.time;
          let matched: ChartEventPin | null = null;
          let bestDiff = Infinity;
          for (const pin of pins) {
            const diff = Math.abs(pin.time - clickedTime);
            if (diff < bestDiff) {
              bestDiff = diff;
              matched = pin;
            }
          }
          const bars = candlesRef.current;
          const step =
            bars.length >= 2
              ? Math.max(60, Math.abs(bars[1].time - bars[0].time))
              : 3600;
          if (matched && bestDiff <= step) {
            callbacksRef.current.onSelectEventPin(matched);
          }
        }
        return;
      }
      if (!param.point) return;
      const price = cSeries.coordinateToPrice(param.point.y);
      if (typeof price !== "number" || !Number.isFinite(price)) return;
      const { precision } = pricePrecisionFor(price);
      const snappedPrice = Number(price.toFixed(precision));
      const clickTime =
        typeof param.time === "number"
          ? param.time
          : Math.floor(Date.now() / 1000);

      if (activeTool === "hline") {
        callbacksRef.current.onAddDrawing({
          id: `draw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
          kind: "hline",
          p1: { time: clickTime, price: snappedPrice },
        });
        return;
      }

      if (activeTool === "paper_buy" || activeTool === "paper_sell") {
        callbacksRef.current.onAddPaperOrder({
          id: `paper-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
          side: activeTool === "paper_buy" ? "buy" : "sell",
          price: snappedPrice,
          size: 1,
          label: activeTool === "paper_buy" ? "PAPER BUY" : "PAPER SELL",
        });
        return;
      }

      if (activeTool === "trendline" || activeTool === "fib") {
        if (!pendingAnchorRef.current) {
          pendingAnchorRef.current = { time: clickTime, price: snappedPrice };
          return;
        }
        const p1 = pendingAnchorRef.current;
        pendingAnchorRef.current = null;
        callbacksRef.current.onAddDrawing({
          id: `draw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
          kind: activeTool,
          p1,
          p2: { time: clickTime, price: snappedPrice },
        });
      }
    });

    callbacksRef.current.onReadyHandle?.({
      updateCandle: (c: Candle) => {
        const list = candlesRef.current;
        const pal = paletteRef.current;
        if (list.length === 0) {
          candlesRef.current = [c];
          const fmt = pricePrecisionFor(c.close);
          cSeries.applyOptions({
            priceFormat: { type: "price", ...fmt },
          });
          cSeries.setData([
            {
              time: c.time as UTCTimestamp,
              open: c.open,
              high: c.high,
              low: c.low,
              close: c.close,
            },
          ]);
          vSeries.setData([
            {
              time: c.time as UTCTimestamp,
              value: c.volume,
              color: c.close >= c.open ? pal.cyan : pal.coral,
            },
          ]);
          if (fittedSeriesKeyRef.current !== seriesKeyRef.current) {
            chart.timeScale().fitContent();
            fittedSeriesKeyRef.current = seriesKeyRef.current;
          }
          return;
        }
        const last = list[list.length - 1];
        if (c.time < last.time) return;
        if (c.time === last.time) {
          list[list.length - 1] = c;
        } else {
          list.push(c);
          if (list.length > 200) list.shift();
        }
        cSeries.update({
          time: c.time as UTCTimestamp,
          open: c.open,
          high: c.high,
          low: c.low,
          close: c.close,
        });
        vSeries.update({
          time: c.time as UTCTimestamp,
          value: c.volume,
          color: c.close >= c.open ? pal.cyan : pal.coral,
        });
      },
    });

    return () => {
      callbacksRef.current.onReadyHandle?.(null);
      if (heatmapPrimitiveRef.current) {
        try {
          cSeries.detachPrimitive(heatmapPrimitiveRef.current);
        } catch {
          /* ignore */
        }
        heatmapPrimitiveRef.current = null;
      }
      if (tpoPrimitiveRef.current) {
        try {
          cSeries.detachPrimitive(tpoPrimitiveRef.current);
        } catch {
          /* ignore */
        }
        tpoPrimitiveRef.current = null;
      }
      if (liqPrimitiveRef.current) {
        try {
          cSeries.detachPrimitive(liqPrimitiveRef.current);
        } catch {
          /* ignore */
        }
        liqPrimitiveRef.current = null;
      }
      compositeCvdSeriesRef.current = null;
      compositeDeltaSeriesRef.current = null;
      ro.disconnect();
      mo.disconnect();
      markersPluginRef.current?.detach();
      markersPluginRef.current = null;
      priceLinesRef.current = [];
      trendSeriesRef.current = [];
      scriptSeriesRef.current = [];
      candleSeriesRef.current = null;
      volumeSeriesRef.current = null;
      chartRef.current = null;
      candlesRef.current = [];
      fittedSeriesKeyRef.current = "";
      chart.remove();
    };
  }, [tileId, crosshairBus]);

  useEffect(() => {
    const cSeries = candleSeriesRef.current;
    const vSeries = volumeSeriesRef.current;
    const chart = chartRef.current;
    if (!cSeries || !vSeries || !chart) return;

    const p = paletteRef.current;
    const sorted = [...candles].sort((a, b) => a.time - b.time);
    const deduped: Candle[] = [];
    for (const c of sorted) {
      if (deduped.length > 0 && c.time === deduped[deduped.length - 1].time) {
        deduped[deduped.length - 1] = c;
      } else {
        deduped.push(c);
      }
    }
    candlesRef.current = deduped;

    if (deduped.length === 0) {
      fittedSeriesKeyRef.current = "";
      cSeries.setData([]);
      vSeries.setData([]);
      return;
    }

    const refPrice = deduped[deduped.length - 1].close;
    const fmt = pricePrecisionFor(refPrice);
    cSeries.applyOptions({
      priceFormat: { type: "price", ...fmt },
    });

    cSeries.setData(
      deduped.map((c) => ({
        time: c.time as UTCTimestamp,
        open: c.open,
        high: c.high,
        low: c.low,
        close: c.close,
      })),
    );
    vSeries.setData(
      deduped.map((c) => ({
        time: c.time as UTCTimestamp,
        value: c.volume,
        color: c.close >= c.open ? p.cyan : p.coral,
      })),
    );
    if (fittedSeriesKeyRef.current !== seriesKey) {
      chart.timeScale().fitContent();
      fittedSeriesKeyRef.current = seriesKey;
    }
  }, [candles, seriesKey]);

  useEffect(() => {
    const markersPlugin = markersPluginRef.current;
    if (!markersPlugin) return;
    const hasSignals = (scriptSignals ?? []).length > 0;
    if (!candles.length || (!eventPins.length && !hasSignals)) {
      markersPlugin.setMarkers([]);
      return;
    }
    const p = paletteRef.current;
    const markers: SeriesMarker<Time>[] = eventPins.map((pin) => ({
      time: pin.time as UTCTimestamp,
      position: "aboveBar",
      shape:
        pin.sentiment === "bullish"
          ? "arrowUp"
          : pin.sentiment === "bearish"
            ? "arrowDown"
            : "circle",
      color:
        pin.sentiment === "bullish"
          ? p.cyan
          : pin.sentiment === "bearish"
            ? p.coral
            : pin.urgency >= 0.7
              ? p.violet
              : p.muted,
      text: pin.label,
    }));

    const times =
      scriptTimes && scriptTimes.length > 0
        ? scriptTimes
        : candles.map((c) => c.time);
    for (const sig of scriptSignals ?? []) {
      const k = sig.kind.toLowerCase();
      const isLong = k === "long" || k === "buy";
      const isShort = k === "short" || k === "sell";
      const n = Math.min(sig.bars?.length ?? 0, times.length);
      for (let i = 0; i < n; i++) {
        if (!sig.bars[i]) continue;
        const ts = times[i];
        if (!Number.isFinite(ts)) continue;
        markers.push({
          time: ts as UTCTimestamp,
          position: isLong ? "belowBar" : "aboveBar",
          shape: isLong ? "arrowUp" : isShort ? "arrowDown" : "circle",
          color: isLong ? p.cyan : isShort ? p.coral : p.violet,
          text: sig.kind.toUpperCase().slice(0, 10),
        });
      }
    }
    markers.sort((a, b) => Number(a.time) - Number(b.time));
    markersPlugin.setMarkers(markers);
  }, [candles, eventPins, scriptSignals, scriptTimes]);

  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    for (const ls of scriptSeriesRef.current) {
      try {
        chart.removeSeries(ls);
      } catch {}
    }
    scriptSeriesRef.current = [];
    if (!candles.length || !scriptPlots?.length) return;

    const p = paletteRef.current;
    const times =
      scriptTimes && scriptTimes.length > 0
        ? scriptTimes
        : candles.map((c) => c.time);

    for (const plot of scriptPlots) {
      if (plot.pane && plot.pane !== "overlay") continue;
      const pts: { time: number; value: number }[] = [];
      const n = Math.min(plot.values?.length ?? 0, times.length);
      for (let i = 0; i < n; i++) {
        const val = plot.values[i];
        const ts = times[i];
        if (
          typeof val === "number" &&
          Number.isFinite(val) &&
          Number.isFinite(ts)
        ) {
          pts.push({ time: ts, value: val });
        }
      }
      pts.sort((a, b) => a.time - b.time);
      const deduped: { time: UTCTimestamp; value: number }[] = [];
      for (const pt of pts) {
        if (
          deduped.length > 0 &&
          (deduped[deduped.length - 1].time as number) === pt.time
        ) {
          deduped[deduped.length - 1] = {
            time: pt.time as UTCTimestamp,
            value: pt.value,
          };
        } else {
          deduped.push({ time: pt.time as UTCTimestamp, value: pt.value });
        }
      }
      if (deduped.length === 0) continue;
      const line = chart.addSeries(LineSeries, {
        color: toneToColor(plot.tone, p),
        lineWidth: 2,
        priceLineVisible: false,
        lastValueVisible: false,
      });
      line.setData(deduped);
      scriptSeriesRef.current.push(line);
    }
  }, [candles, scriptPlots, scriptTimes]);

  useEffect(() => {
    const cSeries = candleSeriesRef.current;
    const chart = chartRef.current;
    if (!cSeries || !chart) return;

    for (const line of priceLinesRef.current) {
      try {
        cSeries.removePriceLine(line);
      } catch {}
    }
    priceLinesRef.current = [];

    for (const ts of trendSeriesRef.current) {
      try {
        chart.removeSeries(ts);
      } catch {}
    }
    trendSeriesRef.current = [];

    const p = paletteRef.current;

    for (const d of drawings) {
      if (d.kind === "hline") {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: d.p1.price,
            color: p.violet,
            lineWidth: 1,
            lineStyle: LineStyle.Solid,
            axisLabelVisible: true,
            title: d.label || "H-LINE",
          }),
        );
      } else if (d.kind === "fib" && d.p2) {
        for (const lv of computeFibLevels(d.p1.price, d.p2.price)) {
          priceLinesRef.current.push(
            cSeries.createPriceLine({
              price: lv.price,
              color: p.muted,
              lineWidth: 1,
              lineStyle: LineStyle.Dotted,
              axisLabelVisible: true,
              title: lv.label,
            }),
          );
        }
      } else if (d.kind === "trendline" && d.p2 && d.p1.time !== d.p2.time) {
        const pts = [d.p1, d.p2].sort((a, b) => a.time - b.time);
        const line = chart.addSeries(LineSeries, {
          color: p.violet,
          lineWidth: 2,
          priceLineVisible: false,
          lastValueVisible: false,
        });
        line.setData(
          pts.map((pt) => ({
            time: pt.time as UTCTimestamp,
            value: pt.price,
          })),
        );
        trendSeriesRef.current.push(line);
      }
    }

    for (const ord of paperOrders) {
      priceLinesRef.current.push(
        cSeries.createPriceLine({
          price: ord.price,
          color: ord.side === "buy" ? p.cyan : p.coral,
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title: `${ord.label} (${ord.size})`,
        }),
      );
    }

    for (const pos of deskPositions ?? []) {
      if (pos.status !== "OPEN") continue;
      const isBuy = pos.side === "buy" || pos.side === "long";
      priceLinesRef.current.push(
        cSeries.createPriceLine({
          price: pos.entryPrice,
          color: isBuy ? p.cyan : p.coral,
          lineWidth: 2,
          lineStyle: LineStyle.Solid,
          axisLabelVisible: true,
          title: `DESK ${pos.side.toUpperCase()} (${pos.quantity})`,
        }),
      );
      if (pos.stopPrice > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: pos.stopPrice,
            color: p.coral,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: `SL ${pos.symbol}`,
          }),
        );
      }
      if (pos.targetPrice > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: pos.targetPrice,
            color: p.cyan,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: `TP ${pos.symbol}`,
          }),
        );
      }
    }

    for (const pl of tradePlans ?? []) {
      if (pl.status !== "active" && pl.status !== "filled") continue;
      const isBuy = pl.side === "buy";
      if ((pl.entryPrice ?? 0) > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: pl.entryPrice!,
            color: isBuy ? p.cyan : p.coral,
            lineWidth: 2,
            lineStyle: LineStyle.Solid,
            axisLabelVisible: true,
            title: `ENTRY ${pl.strategy.toUpperCase()} (${pl.quantity})`,
          }),
        );
      }
      if ((pl.stopPrice ?? 0) > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: pl.stopPrice!,
            color: p.coral,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: `SL ${pl.symbol}`,
          }),
        );
      }
      if ((pl.targetPrice ?? 0) > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: pl.targetPrice!,
            color: p.cyan,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: `TP ${pl.symbol}`,
          }),
        );
      }
      if ((pl.trailingStopPrice ?? 0) > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: pl.trailingStopPrice!,
            color: p.violet,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: `TRAIL ${pl.symbol}`,
          }),
        );
      }
      if ((pl.gridLower ?? 0) > 0 && (pl.gridUpper ?? 0) > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: pl.gridLower!,
            color: p.muted,
            lineWidth: 1,
            lineStyle: LineStyle.Dotted,
            axisLabelVisible: true,
            title: `GRID LO ${pl.symbol}`,
          }),
          cSeries.createPriceLine({
            price: pl.gridUpper!,
            color: p.muted,
            lineWidth: 1,
            lineStyle: LineStyle.Dotted,
            axisLabelVisible: true,
            title: `GRID HI ${pl.symbol}`,
          }),
        );
      }
    }
  }, [drawings, paperOrders, deskPositions, tradePlans]);

  useEffect(() => {
    const applySync = (pt: CrosshairSyncPoint | null) => {
      const chart = chartRef.current;
      const cSeries = candleSeriesRef.current;
      if (!chart || !cSeries) return;
      if (!syncEnabledRef.current || !pt) {
        chart.clearCrosshairPosition();
        return;
      }
      if (pt.sourceId === tileId) return;
      suppressEmitRef.current = true;
      try {
        if (pt.time !== null && candlesRef.current.length > 0) {
          const match = findNearestBarForTime(candlesRef.current, pt.time);
          if (match) {
            chart.setCrosshairPosition(
              match.close,
              match.time as UTCTimestamp,
              cSeries,
            );
          } else {
            chart.clearCrosshairPosition();
          }
        } else {
          chart.clearCrosshairPosition();
        }
      } catch {
        /* ignore out-of-range timestamps across disparate intervals */
      } finally {
        suppressEmitRef.current = false;
      }
    };

    if (crosshairBus) {
      return crosshairBus.subscribe(applySync);
    }
    applySync(syncedCrosshair);
  }, [crosshairBus, syncedCrosshair, tileId, candles.length, syncCrosshair]);

  useEffect(() => {
    const cSeries = candleSeriesRef.current;
    if (!cSeries) return;
    if (showHeatmap && heatmap && heatmap.slices.length > 0) {
      if (!heatmapPrimitiveRef.current) {
        const prim = new HeatmapPrimitive();
        cSeries.attachPrimitive(prim);
        heatmapPrimitiveRef.current = prim;
      }
      heatmapPrimitiveRef.current.setData(heatmap);
    } else if (heatmapPrimitiveRef.current) {
      try {
        cSeries.detachPrimitive(heatmapPrimitiveRef.current);
      } catch {
        /* ignore */
      }
      heatmapPrimitiveRef.current = null;
    }
  }, [showHeatmap, heatmap]);

  useEffect(() => {
    const cSeries = candleSeriesRef.current;
    if (!cSeries) return;
    if (showTPO && tpoProfile && tpoProfile.rows.length > 0) {
      if (!tpoPrimitiveRef.current) {
        const prim = new TPOProfilePrimitive();
        cSeries.attachPrimitive(prim);
        tpoPrimitiveRef.current = prim;
      }
      tpoPrimitiveRef.current.setProfile(tpoProfile);
    } else if (tpoPrimitiveRef.current) {
      try {
        cSeries.detachPrimitive(tpoPrimitiveRef.current);
      } catch {
        /* ignore */
      }
      tpoPrimitiveRef.current = null;
    }
  }, [showTPO, tpoProfile]);

  useEffect(() => {
    const cSeries = candleSeriesRef.current;
    if (!cSeries) return;
    if (showLiquidations && liquidations.length > 0) {
      if (!liqPrimitiveRef.current) {
        const prim = new LiquidationOverlayPrimitive();
        cSeries.attachPrimitive(prim);
        liqPrimitiveRef.current = prim;
      }
      liqPrimitiveRef.current.setEvents(liquidations);
    } else if (liqPrimitiveRef.current) {
      try {
        cSeries.detachPrimitive(liqPrimitiveRef.current);
      } catch {
        /* ignore */
      }
      liqPrimitiveRef.current = null;
    }
  }, [showLiquidations, liquidations]);

  useEffect(() => {
    const cSeries = candleSeriesRef.current;
    if (!cSeries) return;
    if (
      showOptionsGex &&
      optionsGex &&
      optionsGex.supported &&
      optionsGex.strikes.length > 0
    ) {
      if (!gexPrimitiveRef.current) {
        const prim = new OptionsGexPrimitive();
        cSeries.attachPrimitive(prim);
        gexPrimitiveRef.current = prim;
      }
      gexPrimitiveRef.current.setSnapshot(optionsGex);
    } else if (gexPrimitiveRef.current) {
      try {
        cSeries.detachPrimitive(gexPrimitiveRef.current);
      } catch {
        /* ignore */
      }
      gexPrimitiveRef.current = null;
    }
  }, [showOptionsGex, optionsGex]);

  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    const p = paletteRef.current;
    const clearSubPane = () => {
      if (compositeCvdSeriesRef.current) {
        try {
          chart.removeSeries(compositeCvdSeriesRef.current);
        } catch {
          /* ignore */
        }
        compositeCvdSeriesRef.current = null;
      }
      if (compositeDeltaSeriesRef.current) {
        try {
          chart.removeSeries(compositeDeltaSeriesRef.current);
        } catch {
          /* ignore */
        }
        compositeDeltaSeriesRef.current = null;
      }
      try {
        while (chart.panes().length > 1) {
          chart.removePane(chart.panes().length - 1);
        }
      } catch {
        /* ignore */
      }
    };

    if (!showCompositePane || compositeHistory.length === 0) {
      clearSubPane();
      return;
    }

    if (!compositeCvdSeriesRef.current || chart.panes().length < 2) {
      clearSubPane();
      const pane = chart.addPane();
      pane.setStretchFactor(0.28);
      compositeDeltaSeriesRef.current = pane.addSeries(HistogramSeries, {
        priceFormat: { type: "volume" },
        priceLineVisible: false,
        lastValueVisible: false,
      });
      compositeCvdSeriesRef.current = pane.addSeries(LineSeries, {
        color: p.violet,
        lineWidth: 2,
        priceFormat: { type: "volume" },
        priceLineVisible: false,
        lastValueVisible: true,
        title: "CVD",
      });
    }

    const sorted = [...compositeHistory].sort((a, b) => a.time - b.time);
    const deduped: CompositePoint[] = [];
    for (const pt of sorted) {
      if (deduped.length > 0 && deduped[deduped.length - 1].time === pt.time) {
        deduped[deduped.length - 1] = pt;
      } else {
        deduped.push(pt);
      }
    }
    compositeDeltaSeriesRef.current?.setData(
      deduped.map((pt) => ({
        time: pt.time as UTCTimestamp,
        value: pt.deltaUsd,
        color: pt.deltaUsd >= 0 ? p.cyan : p.coral,
      })),
    );
    compositeCvdSeriesRef.current?.setData(
      deduped.map((pt) => ({
        time: pt.time as UTCTimestamp,
        value: pt.cvdUsd,
      })),
    );
  }, [showCompositePane, compositeHistory]);

  return <div ref={hostRef} className="trade-chart-host" />;
}
