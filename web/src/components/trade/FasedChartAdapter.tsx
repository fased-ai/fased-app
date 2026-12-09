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
import type { TradeOrderPlan, TradePaperPosition } from "../../trade-engine";
import type { CrosshairBus } from "../../stream-store";
import type { ScriptPlotSeries, ScriptSignalMarker } from "../../quantlab-desk";
import {
  computeFibLevels,
  formatCompactMarketCap,
  formatMarketPrice,
  isReferenceOnlyVenue,
  matchInstrumentSymbol,
  normalizeCrossVenueBase,
  type Candle,
  type ChartDrawing,
  type ChartTaskOverlay,
  type CompositePoint,
  type CrosshairSyncPoint,
  type DrawingToolMode,
  type EconomicCalendarEvent,
  type EstimatedLiqMapSnapshot,
  type LiquidationEvent,
  type OptionsGEXSnapshot,
  type OrderbookHeatmap,
  type PaperOrderPreview,
  type SolanaSwapMarkersResponse,
  type TPOSessionProfile,
} from "../../market-data";
import type { SolanaTrigger } from "../../trade-engine";
import type { VenueOpenOrder, VenuePosition } from "../../wallets";
import {
  HeatmapPrimitive,
  LiquidationOverlayPrimitive,
  OptionsGexPrimitive,
  TPOProfilePrimitive,
  VolumeProfilePrimitive,
} from "./orderflow-primitives";
import { ChartDrawingsOverlayPrimitive } from "./chart-drawings-primitive";
import { computeVolumeProfile, type VolumeProfileMode } from "./volume-profile";
import {
  computeAnchoredVWAP,
  computeChannelLines,
  computeMeasureDelta,
  normalizeRiskRewardPoints,
  snapPriceToCandleOHLC,
  updateDrawingPoint,
  type DrawingTimePoint,
  type MeasureDelta,
} from "./drawing-tools";

export type ChartAdapterHandle = {
  updateCandle: (c: Candle) => void;
  resetView: () => void;
};

export interface ChartLineModifyRequest {
  kind: "venue_order" | "trade_plan";
  id: string;
  orderId?: string;
  field?: "entry" | "stop" | "target";
  side?: "buy" | "sell";
  quantity: number;
  symbol: string;
  timeInForce?: "Gtc" | "Ioc" | "Alo" | string;
  reduceOnly?: boolean;
  oldPrice: number;
  newPrice: number;
  isLive: boolean;
  revert: () => void;
}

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
  warn: string;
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
    muted: read("--wt-muted", "#868FA2"),
    ok: read("--wt-ok-fill", read("--wt-ok", "#2FB88C")),
    danger: read("--wt-danger-fill", read("--wt-danger", "#E0566F")),
    chartCross: read("--wt-chart-cross", "rgba(134, 143, 162, 0.45)"),
    cyan: read("--wt-ok-fill", read("--wt-cyan", "#2FB88C")),
    coral: read("--wt-danger-fill", read("--wt-coral", "#E0566F")),
    violet: read("--wt-warn-fill", read("--wt-coral", "#E5476A")),
    warn: read("--wt-warn", "#E2BD74"),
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
  venue = "hyperliquid",
  symbol = "",
  coinId,
  priceMode = "price",
  supply = 0,
  candles,
  tool,
  magnet = false,
  selectedDrawingId = null,
  showCrossVenueOrders = false,
  drawings,
  paperOrders,
  scriptTimes,
  scriptPlots,
  scriptSignals,
  comparePoints,
  compareLabel,
  paperPositions,
  tradePlans,
  venuePositions,
  venueOrders,
  solanaTriggers,
  solanaMarkers = null,
  showSwapMarkers = true,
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
  showOiFundingPane = false,
  volumeProfileMode = "off",
  showOptionsGex = false,
  calendarEvents = [],
  estimatedLiqMap = null,
  taskOverlays = [],
  syncedCrosshair = null,
  crosshairBus,
  syncCrosshair = true,
  onReadyHandle,
  onCrosshairMove,
  onClickPrice,
  onLoadMoreHistory,
  onAddDrawing,
  onUpdateDrawing,
  onUpdateDrawingFull,
  onSelectDrawing,
  onMeasureChange,
  onRequestModifyLine,
  onAddPaperOrder,
  onSelectEventPin,
  onCanvasContextMenu,
}: {
  tileId: string;
  seriesKey?: string;
  venue?: string;
  symbol?: string;
  coinId?: string;
  priceMode?: "price" | "mcap";
  supply?: number;
  candles: Candle[];
  tool: DrawingToolMode;
  magnet?: boolean;
  selectedDrawingId?: string | null;
  showCrossVenueOrders?: boolean;
  drawings: ChartDrawing[];
  paperOrders: PaperOrderPreview[];
  scriptTimes?: number[];
  scriptPlots?: ScriptPlotSeries[];
  scriptSignals?: ScriptSignalMarker[];
  comparePoints?: { time: number; value: number }[];
  compareLabel?: string;
  paperPositions?: TradePaperPosition[];
  tradePlans?: TradeOrderPlan[];
  venuePositions?: VenuePosition[];
  venueOrders?: VenueOpenOrder[];
  solanaTriggers?: SolanaTrigger[];
  solanaMarkers?: SolanaSwapMarkersResponse | null;
  showSwapMarkers?: boolean;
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
  showOiFundingPane?: boolean;
  volumeProfileMode?: VolumeProfileMode;
  showOptionsGex?: boolean;
  calendarEvents?: EconomicCalendarEvent[];
  estimatedLiqMap?: EstimatedLiqMapSnapshot | null;
  taskOverlays?: ChartTaskOverlay[];
  syncedCrosshair?: CrosshairSyncPoint | null;
  crosshairBus?: CrosshairBus;
  syncCrosshair?: boolean;
  onReadyHandle?: (handle: ChartAdapterHandle | null) => void;
  onCrosshairMove?: (pt: CrosshairSyncPoint) => void;
  onClickPrice?: (price: number) => void;
  onLoadMoreHistory?: (earliestTimeSec: number) => void;
  onAddDrawing: (d: ChartDrawing) => void;
  onUpdateDrawing?: (id: string, newPrice: number) => void;
  onUpdateDrawingFull?: (d: ChartDrawing) => void;
  onSelectDrawing?: (id: string | null) => void;
  onMeasureChange?: (readout: MeasureDelta | null) => void;
  onRequestModifyLine?: (req: ChartLineModifyRequest) => void;
  onAddPaperOrder: (o: PaperOrderPreview) => void;
  onSelectEventPin?: (pin: ChartEventPin) => void;
  onCanvasContextMenu?: (ctx: {
    clientX: number;
    clientY: number;
    price: number | null;
    time: number | null;
  }) => void;
}) {
  const hostRef = useRef<HTMLDivElement>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleSeriesRef = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const volumeSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const candlesRef = useRef<Candle[]>([]);
  const fittedSeriesKeyRef = useRef<string>("");
  const prevCandlesMetaRef = useRef<{
    seriesKey: string;
    firstTime: number;
    lastTime: number;
    length: number;
  } | null>(null);
  const lastHistoryLoadTimeRef = useRef<number | null>(null);
  const suppressHistoryLoadRef = useRef(false);
  const userInteractedRef = useRef(false);
  const lastHistoryRequestAtRef = useRef(0);
  const seriesKeyRef = useRef(seriesKey);
  seriesKeyRef.current = seriesKey;
  const priceModeRef = useRef(priceMode);
  priceModeRef.current = priceMode;
  const supplyRef = useRef(supply);
  supplyRef.current = supply;
  const syncEnabledRef = useRef(syncCrosshair);
  const taskOverlaysRef = useRef<ChartTaskOverlay[]>(taskOverlays);
  taskOverlaysRef.current = taskOverlays;
  syncEnabledRef.current = syncCrosshair;
  const priceLinesRef = useRef<IPriceLine[]>([]);
  const hlPosLineRefs = useRef<
    {
      line: IPriceLine;
      side: "long" | "short";
      quantity: number;
      entryPrice: number;
    }[]
  >([]);
  const draggableLinesRef = useRef<
    {
      line: IPriceLine;
      origPrice: number;
      currentPrice: number;
      title: string;
      kind: "drawing" | "venue_order" | "trade_plan";
      id: string;
      orderId?: string;
      field?: "entry" | "stop" | "target";
      side?: "buy" | "sell";
      quantity: number;
      symbol: string;
      timeInForce?: "Gtc" | "Ioc" | "Alo" | string;
      reduceOnly?: boolean;
      isLive: boolean;
    }[]
  >([]);
  const activeDragRef = useRef<{
    item: (typeof draggableLinesRef.current)[number];
    pointerId: number;
  } | null>(null);
  const activeHandleDragRef = useRef<{
    orig: ChartDrawing;
    current: ChartDrawing;
    handle: "p1" | "p2" | "p3";
    pointerId: number;
  } | null>(null);
  const pointerDownPosRef = useRef<{ x: number; y: number } | null>(null);
  const trendSeriesRef = useRef<ISeriesApi<"Line">[]>([]);
  const scriptSeriesRef = useRef<ISeriesApi<"Line">[]>([]);
  const compareSeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const markersPluginRef = useRef<ISeriesMarkersPluginApi<Time> | null>(null);
  const heatmapPrimitiveRef = useRef<HeatmapPrimitive | null>(null);
  const tpoPrimitiveRef = useRef<TPOProfilePrimitive | null>(null);
  const liqPrimitiveRef = useRef<LiquidationOverlayPrimitive | null>(null);
  const gexPrimitiveRef = useRef<OptionsGexPrimitive | null>(null);
  const volumeProfilePrimitiveRef = useRef<VolumeProfilePrimitive | null>(null);
  const drawingsOverlayRef = useRef<ChartDrawingsOverlayPrimitive | null>(null);
  const compositeCvdSeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const compositeSpotCvdSeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const compositeDeltaSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const oiSeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const fundingSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const subPanesMaskRef = useRef<number>(0);
  const paletteRef = useRef<ChartPalette>(resolveThemePalette());
  const pendingAnchorRef = useRef<{ time: number; price: number } | null>(null);
  const measureAnchorRef = useRef<DrawingTimePoint | null>(null);
  const measureBoxRef = useRef<{
    p1: DrawingTimePoint;
    p2: DrawingTimePoint;
  } | null>(null);
  const suppressEmitRef = useRef(false);

  const toolRef = useRef(tool);
  toolRef.current = tool;
  const magnetRef = useRef(magnet);
  magnetRef.current = magnet;
  const drawingsRef = useRef(drawings);
  drawingsRef.current = drawings;
  const selectedDrawingIdRef = useRef(selectedDrawingId);
  selectedDrawingIdRef.current = selectedDrawingId;
  const eventPinsRef = useRef(eventPins);
  eventPinsRef.current = eventPins;
  const callbacksRef = useRef({
    onReadyHandle,
    onCrosshairMove,
    onClickPrice,
    onLoadMoreHistory,
    onAddDrawing,
    onUpdateDrawing,
    onUpdateDrawingFull,
    onSelectDrawing,
    onMeasureChange,
    onRequestModifyLine,
    onAddPaperOrder,
    onSelectEventPin,
    onCanvasContextMenu,
  });
  callbacksRef.current = {
    onReadyHandle,
    onCrosshairMove,
    onClickPrice,
    onLoadMoreHistory,
    onAddDrawing,
    onUpdateDrawing,
    onUpdateDrawingFull,
    onSelectDrawing,
    onMeasureChange,
    onRequestModifyLine,
    onAddPaperOrder,
    onSelectEventPin,
    onCanvasContextMenu,
  };

  useEffect(() => {
    pendingAnchorRef.current = null;
    measureAnchorRef.current = null;
    if (tool !== "measure" && measureBoxRef.current) {
      measureBoxRef.current = null;
      callbacksRef.current.onMeasureChange?.(null);
      drawingsOverlayRef.current?.setState({
        drawings: drawingsRef.current,
        selectedId: selectedDrawingIdRef.current ?? null,
        measureBox: null,
        candles: candlesRef.current,
        formatPrice: (p) =>
          priceModeRef.current === "mcap"
            ? formatCompactMarketCap(p)
            : formatMarketPrice(p),
        taskOverlays: taskOverlaysRef.current,
      });
    }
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
      priceLineVisible: false,
      lastValueVisible: false,
    });
    vSeries.priceScale().applyOptions({
      scaleMargins: { top: 0.82, bottom: 0 },
    });

    chartRef.current = chart;
    candleSeriesRef.current = cSeries;
    volumeSeriesRef.current = vSeries;
    markersPluginRef.current = createSeriesMarkers(cSeries, []);
    const drawingsOverlay = new ChartDrawingsOverlayPrimitive();
    cSeries.attachPrimitive(drawingsOverlay);
    drawingsOverlayRef.current = drawingsOverlay;

    const pushOverlayState = (
      overrideDrawings?: ChartDrawing[],
      overrideSelectedId?: string | null,
    ) => {
      drawingsOverlayRef.current?.setState({
        drawings: overrideDrawings ?? drawingsRef.current,
        selectedId:
          overrideSelectedId !== undefined
            ? overrideSelectedId
            : (selectedDrawingIdRef.current ?? null),
        measureBox: measureBoxRef.current,
        candles: candlesRef.current,
        formatPrice: (pr) =>
          priceModeRef.current === "mcap"
            ? formatCompactMarketCap(pr)
            : formatMarketPrice(pr),
        taskOverlays: taskOverlaysRef.current,
      });
    };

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
      suppressHistoryLoadRef.current = true;
      try {
        chart.resize(Math.floor(rect.width), Math.floor(rect.height));
      } finally {
        suppressHistoryLoadRef.current = false;
      }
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
        if (
          param.point &&
          param.sourceEvent?.shiftKey &&
          callbacksRef.current.onClickPrice
        ) {
          const rawPrice = cSeries.coordinateToPrice(param.point.y);
          if (
            typeof rawPrice === "number" &&
            Number.isFinite(rawPrice) &&
            rawPrice > 0
          ) {
            const divisor =
              priceModeRef.current === "mcap" && supplyRef.current > 0
                ? supplyRef.current
                : 1;
            const unitPrice = rawPrice / divisor;
            const { precision } = pricePrecisionFor(unitPrice);
            callbacksRef.current.onClickPrice(
              Number(unitPrice.toFixed(precision)),
            );
            return;
          }
        }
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
    });

    const handleVisibleRange = (range: { from: number; to: number } | null) => {
      if (
        suppressHistoryLoadRef.current ||
        !userInteractedRef.current ||
        !range ||
        range.from >= 5
      ) {
        return;
      }
      const list = candlesRef.current;
      if (list.length === 0) return;
      const now = Date.now();
      if (now - lastHistoryRequestAtRef.current < 400) return;
      const earliest = list[0].time;
      if (lastHistoryLoadTimeRef.current === earliest) return;
      lastHistoryLoadTimeRef.current = earliest;
      lastHistoryRequestAtRef.current = now;
      callbacksRef.current.onLoadMoreHistory?.(earliest);
    };
    chart.timeScale().subscribeVisibleLogicalRangeChange(handleVisibleRange);

    const resolveTimeAtX = (localX: number): number => {
      const rawTime = chart.timeScale().coordinateToTime(localX);
      if (typeof rawTime === "number" && Number.isFinite(rawTime)) {
        return rawTime;
      }
      if (candlesRef.current.length > 0) {
        const logical = chart.timeScale().coordinateToLogical(localX);
        return typeof logical === "number" && logical < 0
          ? candlesRef.current[0].time
          : candlesRef.current[candlesRef.current.length - 1].time;
      }
      return Math.floor(Date.now() / 1000);
    };

    const resolvePriceAtY = (
      localY: number,
      timeSec: number,
    ): number | null => {
      const raw = cSeries.coordinateToPrice(localY);
      if (typeof raw !== "number" || !Number.isFinite(raw) || raw <= 0) {
        return null;
      }
      const snappedRaw = magnetRef.current
        ? snapPriceToCandleOHLC(candlesRef.current, timeSec, raw)
        : raw;
      const { precision } = pricePrecisionFor(snappedRaw);
      return Number(snappedRaw.toFixed(precision));
    };

    const findHitDraggableLine = (y: number) => {
      const candidates = draggableLinesRef.current;
      if (!candidates.length) return null;
      let best: (typeof candidates)[number] | null = null;
      let bestDist = Infinity;
      for (const item of candidates) {
        const coord = cSeries.priceToCoordinate(item.currentPrice);
        if (typeof coord !== "number" || !Number.isFinite(coord)) continue;
        const dist = Math.abs(coord - y);
        if (dist <= 7 && dist < bestDist) {
          bestDist = dist;
          best = item;
        }
      }
      return best;
    };

    const findHitSelectedHandle = (
      x: number,
      y: number,
    ): { drawing: ChartDrawing; handle: "p1" | "p2" | "p3" } | null => {
      const selId = selectedDrawingIdRef.current;
      if (!selId) return null;
      const sel = drawingsRef.current.find((d) => d.id === selId);
      if (!sel) return null;
      const ts = chart.timeScale();
      const candidates: {
        handle: "p1" | "p2" | "p3";
        pt?: DrawingTimePoint;
      }[] = [
        { handle: "p1", pt: sel.p1 },
        { handle: "p2", pt: sel.p2 },
        { handle: "p3", pt: sel.p3 },
      ];
      let best: { drawing: ChartDrawing; handle: "p1" | "p2" | "p3" } | null =
        null;
      let bestDist = 11;
      for (const c of candidates) {
        if (!c.pt) continue;
        const hx = ts.timeToCoordinate(c.pt.time as UTCTimestamp);
        const hy = cSeries.priceToCoordinate(c.pt.price);
        if (hx === null || hy === null) continue;
        const dist = Math.hypot(Number(hx) - x, Number(hy) - y);
        if (dist <= bestDist) {
          bestDist = dist;
          best = { drawing: sel, handle: c.handle };
        }
      }
      return best;
    };

    const findHitDrawingForSelect = (x: number, y: number): string | null => {
      const ts = chart.timeScale();
      for (let i = drawingsRef.current.length - 1; i >= 0; i--) {
        const d = drawingsRef.current[i];
        const pts = [d.p1, d.p2, d.p3].filter((pt): pt is DrawingTimePoint =>
          Boolean(pt),
        );
        for (const pt of pts) {
          const hx = ts.timeToCoordinate(pt.time as UTCTimestamp);
          const hy = cSeries.priceToCoordinate(pt.price);
          if (hx !== null && hy !== null) {
            const dist = Math.hypot(Number(hx) - x, Number(hy) - y);
            if (dist <= 11) return d.id;
            if (d.kind === "text") {
              if (
                x >= Number(hx) &&
                x <= Number(hx) + 120 &&
                Math.abs(y - Number(hy)) <= 14
              ) {
                return d.id;
              }
            }
          }
        }
        if (d.kind === "hline" || d.kind === "alert_line") {
          const py = cSeries.priceToCoordinate(d.p1.price);
          if (typeof py === "number" && Math.abs(py - y) <= 7) {
            return d.id;
          }
        }
        if (d.kind === "trendline" && d.p2) {
          const x1 = ts.timeToCoordinate(d.p1.time as UTCTimestamp);
          const y1 = cSeries.priceToCoordinate(d.p1.price);
          const x2 = ts.timeToCoordinate(d.p2.time as UTCTimestamp);
          const y2 = cSeries.priceToCoordinate(d.p2.price);
          if (x1 !== null && y1 !== null && x2 !== null && y2 !== null) {
            const dx = Number(x2) - Number(x1);
            const dy = Number(y2) - Number(y1);
            const lenSq = dx * dx + dy * dy;
            if (lenSq > 1) {
              const tProj = Math.max(
                0,
                Math.min(
                  1,
                  ((x - Number(x1)) * dx + (y - Number(y1)) * dy) / lenSq,
                ),
              );
              const px = Number(x1) + tProj * dx;
              const py = Number(y1) + tProj * dy;
              if (Math.hypot(x - px, y - py) <= 8) return d.id;
            }
          }
        }
      }
      return null;
    };

    const onPointerDown = (e: PointerEvent) => {
      if (e.button === 0) {
        pointerDownPosRef.current = { x: e.clientX, y: e.clientY };
      }
      if (e.button !== 0 || toolRef.current !== "none") return;
      const rect = el.getBoundingClientRect();
      const localX = e.clientX - rect.left;
      const localY = e.clientY - rect.top;

      const handleHit = findHitSelectedHandle(localX, localY);
      if (handleHit) {
        activeHandleDragRef.current = {
          orig: handleHit.drawing,
          current: handleHit.drawing,
          handle: handleHit.handle,
          pointerId: e.pointerId,
        };
        chart.applyOptions({ handleScroll: false, handleScale: false });
        try {
          el.setPointerCapture(e.pointerId);
        } catch {
          /* ignore */
        }
        e.preventDefault();
        return;
      }

      const hit = findHitDraggableLine(localY);
      if (!hit) return;
      if (hit.kind === "drawing") {
        callbacksRef.current.onSelectDrawing?.(hit.id);
      }
      activeDragRef.current = { item: hit, pointerId: e.pointerId };
      chart.applyOptions({ handleScroll: false, handleScale: false });
      try {
        el.setPointerCapture(e.pointerId);
      } catch {
        /* ignore synthetic pointer events */
      }
      e.preventDefault();
    };

    const onPointerMove = (e: PointerEvent) => {
      const rect = el.getBoundingClientRect();
      const localX = e.clientX - rect.left;
      const localY = e.clientY - rect.top;

      if (toolRef.current === "measure" && measureAnchorRef.current) {
        const moveTime = resolveTimeAtX(localX);
        const movePrice = resolvePriceAtY(localY, moveTime);
        if (movePrice !== null) {
          const p2 = { time: moveTime, price: movePrice };
          measureBoxRef.current = { p1: measureAnchorRef.current, p2 };
          pushOverlayState();
          callbacksRef.current.onMeasureChange?.(
            computeMeasureDelta(
              candlesRef.current,
              measureAnchorRef.current,
              p2,
            ),
          );
        }
        return;
      }

      const handleDrag = activeHandleDragRef.current;
      if (handleDrag) {
        const nextTime = resolveTimeAtX(localX);
        const nextPrice = resolvePriceAtY(localY, nextTime);
        if (nextPrice !== null) {
          const updated = updateDrawingPoint(
            handleDrag.orig,
            handleDrag.handle,
            { time: nextTime, price: nextPrice },
          );
          handleDrag.current = updated;
          const previewList = drawingsRef.current.map((d) =>
            d.id === updated.id ? updated : d,
          );
          pushOverlayState(previewList, updated.id);
        }
        return;
      }

      const activeDrag = activeDragRef.current;
      if (!activeDrag) {
        if (toolRef.current === "none" && (e.buttons & 1) !== 0) {
          userInteractedRef.current = true;
        }
        if (
          toolRef.current === "none" &&
          findHitSelectedHandle(localX, localY)
        ) {
          el.style.cursor = "grab";
        } else if (toolRef.current === "none" && findHitDraggableLine(localY)) {
          el.style.cursor = "ns-resize";
        } else if (
          el.style.cursor === "ns-resize" ||
          el.style.cursor === "grab"
        ) {
          el.style.cursor = "";
        }
        return;
      }
      const dragTime = resolveTimeAtX(localX);
      const snapped = resolvePriceAtY(localY, dragTime);
      if (snapped === null) return;
      activeDrag.item.currentPrice = snapped;
      activeDrag.item.line.applyOptions({ price: snapped });
    };

    const finishDrag = (commit: boolean) => {
      const handleDrag = activeHandleDragRef.current;
      if (handleDrag) {
        activeHandleDragRef.current = null;
        chart.applyOptions({ handleScroll: true, handleScale: true });
        el.style.cursor = "";
        try {
          if (el.hasPointerCapture(handleDrag.pointerId)) {
            el.releasePointerCapture(handleDrag.pointerId);
          }
        } catch {
          /* ignore */
        }
        if (commit && handleDrag.current !== handleDrag.orig) {
          callbacksRef.current.onUpdateDrawingFull?.(handleDrag.current);
        } else {
          pushOverlayState();
        }
        return;
      }
      const activeDrag = activeDragRef.current;
      if (!activeDrag) return;
      activeDragRef.current = null;
      chart.applyOptions({ handleScroll: true, handleScale: true });
      el.style.cursor = "";
      try {
        if (el.hasPointerCapture(activeDrag.pointerId)) {
          el.releasePointerCapture(activeDrag.pointerId);
        }
      } catch {
        /* ignore */
      }
      const { item } = activeDrag;
      if (!commit || Math.abs(item.currentPrice - item.origPrice) <= 1e-12) {
        item.currentPrice = item.origPrice;
        item.line.applyOptions({ price: item.origPrice });
        return;
      }
      if (item.kind === "drawing") {
        item.origPrice = item.currentPrice;
        callbacksRef.current.onUpdateDrawing?.(item.id, item.currentPrice);
        return;
      }
      if (callbacksRef.current.onRequestModifyLine) {
        const lineRef = item.line;
        const origPrice = item.origPrice;
        callbacksRef.current.onRequestModifyLine({
          kind: item.kind,
          id: item.id,
          orderId: item.orderId,
          field: item.field,
          side: item.side,
          quantity: item.quantity,
          symbol: item.symbol,
          timeInForce: item.timeInForce,
          reduceOnly: item.reduceOnly,
          oldPrice: origPrice,
          newPrice: item.currentPrice,
          isLive: item.isLive,
          revert: () => {
            item.currentPrice = origPrice;
            lineRef.applyOptions({ price: origPrice });
          },
        });
      }
    };

    const onChartClick = (e: MouseEvent) => {
      if (e.button !== 0) {
        pointerDownPosRef.current = null;
        return;
      }
      if (e.target instanceof Element && e.target.closest("button, input")) {
        pointerDownPosRef.current = null;
        return;
      }
      const down = pointerDownPosRef.current;
      pointerDownPosRef.current = null;
      if (down && Math.hypot(e.clientX - down.x, e.clientY - down.y) > 8) {
        return;
      }
      const activeTool = toolRef.current;
      const rect = el.getBoundingClientRect();
      const localX = e.clientX - rect.left;
      const localY = e.clientY - rect.top;

      if (activeTool === "none") {
        const hitId = findHitDrawingForSelect(localX, localY);
        if (hitId || selectedDrawingIdRef.current) {
          callbacksRef.current.onSelectDrawing?.(hitId);
        }
        return;
      }

      const clickTime = resolveTimeAtX(localX);
      const snappedPrice = resolvePriceAtY(localY, clickTime);
      if (snappedPrice === null) return;

      if (activeTool === "measure") {
        if (!measureAnchorRef.current) {
          const p1 = { time: clickTime, price: snappedPrice };
          measureAnchorRef.current = p1;
          measureBoxRef.current = { p1, p2: p1 };
          pushOverlayState();
          callbacksRef.current.onMeasureChange?.(
            computeMeasureDelta(candlesRef.current, p1, p1),
          );
          return;
        }
        const p1 = measureAnchorRef.current;
        const p2 = { time: clickTime, price: snappedPrice };
        measureAnchorRef.current = null;
        measureBoxRef.current = { p1, p2 };
        pushOverlayState();
        callbacksRef.current.onMeasureChange?.(
          computeMeasureDelta(candlesRef.current, p1, p2),
        );
        return;
      }

      if (activeTool === "text") {
        const id = `draw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
        callbacksRef.current.onAddDrawing({
          id,
          kind: "text",
          p1: { time: clickTime, price: snappedPrice },
          label: "Note",
        });
        callbacksRef.current.onSelectDrawing?.(id);
        return;
      }

      if (activeTool === "hline") {
        const id = `draw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
        callbacksRef.current.onAddDrawing({
          id,
          kind: "hline",
          p1: { time: clickTime, price: snappedPrice },
        });
        callbacksRef.current.onSelectDrawing?.(id);
        return;
      }

      if (activeTool === "avwap") {
        const id = `draw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
        callbacksRef.current.onAddDrawing({
          id,
          kind: "avwap",
          p1: { time: clickTime, price: snappedPrice },
          label: "AVWAP",
        });
        callbacksRef.current.onSelectDrawing?.(id);
        return;
      }

      if (activeTool === "alert_line") {
        const id = `draw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
        callbacksRef.current.onAddDrawing({
          id,
          kind: "alert_line",
          p1: { time: clickTime, price: snappedPrice },
          label: `ALERT ${snappedPrice}`,
        });
        callbacksRef.current.onSelectDrawing?.(id);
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

      if (
        activeTool === "trendline" ||
        activeTool === "channel" ||
        activeTool === "fib" ||
        activeTool === "long_rr" ||
        activeTool === "short_rr"
      ) {
        if (!pendingAnchorRef.current) {
          pendingAnchorRef.current = { time: clickTime, price: snappedPrice };
          return;
        }
        const p1 = pendingAnchorRef.current;
        pendingAnchorRef.current = null;
        if (activeTool === "long_rr" || activeTool === "short_rr") {
          const rr = normalizeRiskRewardPoints(
            activeTool === "long_rr" ? "buy" : "sell",
            p1,
            { time: clickTime, price: snappedPrice },
          );
          const id = `draw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
          callbacksRef.current.onAddDrawing({
            id,
            kind: activeTool,
            p1: { time: p1.time, price: rr.entry },
            p2: { time: clickTime, price: rr.stop },
            p3: { time: clickTime, price: rr.target },
            label: activeTool === "long_rr" ? "LONG R:R" : "SHORT R:R",
          });
          callbacksRef.current.onSelectDrawing?.(id);
          return;
        }
        const id = `draw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
        callbacksRef.current.onAddDrawing({
          id,
          kind: activeTool,
          p1,
          p2: { time: clickTime, price: snappedPrice },
        });
        callbacksRef.current.onSelectDrawing?.(id);
      }
    };

    const onPointerUp = () => finishDrag(true);
    const onPointerCancel = () => finishDrag(false);
    const onWheel = () => {
      userInteractedRef.current = true;
    };
    const onTouchMove = () => {
      if (!activeDragRef.current && toolRef.current === "none") {
        userInteractedRef.current = true;
      }
    };
    const onContextMenu = (e: MouseEvent) => {
      if (!callbacksRef.current.onCanvasContextMenu) return;
      e.preventDefault();
      const rect = el.getBoundingClientRect();
      const localX = e.clientX - rect.left;
      const localY = e.clientY - rect.top;
      const rawPx = cSeries.coordinateToPrice(localY);
      const price =
        typeof rawPx === "number" && Number.isFinite(rawPx) && rawPx > 0
          ? rawPx
          : null;
      const time = resolveTimeAtX(localX);
      callbacksRef.current.onCanvasContextMenu({
        clientX: e.clientX,
        clientY: e.clientY,
        price,
        time,
      });
    };
    el.addEventListener("pointerdown", onPointerDown);
    el.addEventListener("pointermove", onPointerMove);
    el.addEventListener("pointerup", onPointerUp);
    el.addEventListener("pointercancel", onPointerCancel);
    el.addEventListener("click", onChartClick);
    el.addEventListener("wheel", onWheel, { passive: true });
    el.addEventListener("touchmove", onTouchMove, { passive: true });
    el.addEventListener("contextmenu", onContextMenu);

    callbacksRef.current.onReadyHandle?.({
      resetView: () => {
        userInteractedRef.current = false;
        try {
          chart.priceScale("right").applyOptions({ autoScale: true });
        } catch {}
        chart.timeScale().fitContent();
      },
      updateCandle: (c: Candle) => {
        const list = candlesRef.current;
        const pal = paletteRef.current;
        if (list.length === 0) {
          candlesRef.current = [c];
          const isMcap = priceModeRef.current === "mcap";
          const fmt = pricePrecisionFor(c.close);
          cSeries.applyOptions({
            priceFormat: isMcap
              ? {
                  type: "custom",
                  formatter: formatCompactMarketCap,
                  minMove: 1,
                }
              : { type: "price", ...fmt },
          });
          suppressHistoryLoadRef.current = true;
          try {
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
              userInteractedRef.current = false;
              chart.timeScale().fitContent();
              fittedSeriesKeyRef.current = seriesKeyRef.current;
            }
          } finally {
            suppressHistoryLoadRef.current = false;
          }
          return;
        }
        const last = list[list.length - 1];
        if (c.time < last.time) return;
        if (c.time === last.time) {
          list[list.length - 1] = c;
        } else {
          list.push(c);
          if (list.length > 2000) list.shift();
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
        for (const hl of hlPosLineRefs.current) {
          const pnl =
            (hl.side === "long"
              ? c.close - hl.entryPrice
              : hl.entryPrice - c.close) * hl.quantity;
          const sign = pnl >= 0 ? "+" : "-";
          hl.line.applyOptions({
            title: `${hl.side.toUpperCase()} ${hl.quantity} · ${sign}$${Math.abs(pnl).toFixed(2)}`,
          });
        }
      },
    });

    return () => {
      chart
        .timeScale()
        .unsubscribeVisibleLogicalRangeChange(handleVisibleRange);
      el.removeEventListener("pointerdown", onPointerDown);
      el.removeEventListener("pointermove", onPointerMove);
      el.removeEventListener("pointerup", onPointerUp);
      el.removeEventListener("pointercancel", onPointerCancel);
      el.removeEventListener("click", onChartClick);
      el.removeEventListener("wheel", onWheel);
      el.removeEventListener("touchmove", onTouchMove);
      el.removeEventListener("contextmenu", onContextMenu);
      activeDragRef.current = null;
      activeHandleDragRef.current = null;
      pointerDownPosRef.current = null;
      measureAnchorRef.current = null;
      measureBoxRef.current = null;
      callbacksRef.current.onReadyHandle?.(null);
      if (drawingsOverlayRef.current) {
        try {
          cSeries.detachPrimitive(drawingsOverlayRef.current);
        } catch {
          /* ignore */
        }
        drawingsOverlayRef.current = null;
      }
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
      if (gexPrimitiveRef.current) {
        try {
          cSeries.detachPrimitive(gexPrimitiveRef.current);
        } catch {
          /* ignore */
        }
        gexPrimitiveRef.current = null;
      }
      if (volumeProfilePrimitiveRef.current) {
        try {
          cSeries.detachPrimitive(volumeProfilePrimitiveRef.current);
        } catch {
          /* ignore */
        }
        volumeProfilePrimitiveRef.current = null;
      }
      if (compareSeriesRef.current) {
        try {
          chart.removeSeries(compareSeriesRef.current);
        } catch {
          /* ignore */
        }
        compareSeriesRef.current = null;
      }
      compositeCvdSeriesRef.current = null;
      compositeSpotCvdSeriesRef.current = null;
      compositeDeltaSeriesRef.current = null;
      oiSeriesRef.current = null;
      fundingSeriesRef.current = null;
      subPanesMaskRef.current = 0;
      ro.disconnect();
      mo.disconnect();
      markersPluginRef.current?.detach();
      markersPluginRef.current = null;
      priceLinesRef.current = [];
      hlPosLineRefs.current = [];
      draggableLinesRef.current = [];
      trendSeriesRef.current = [];
      scriptSeriesRef.current = [];
      candleSeriesRef.current = null;
      volumeSeriesRef.current = null;
      chartRef.current = null;
      candlesRef.current = [];
      fittedSeriesKeyRef.current = "";
      prevCandlesMetaRef.current = null;
      userInteractedRef.current = false;
      lastHistoryLoadTimeRef.current = null;
      lastHistoryRequestAtRef.current = 0;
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

    const prevMeta = prevCandlesMetaRef.current;
    const isPrependForSameSeries = Boolean(
      prevMeta &&
      prevMeta.seriesKey === seriesKey &&
      prevMeta.length >= 3 &&
      deduped.length > prevMeta.length &&
      deduped[0].time < prevMeta.firstTime &&
      deduped[deduped.length - 1].time >= prevMeta.lastTime,
    );
    const savedLogicalRange = isPrependForSameSeries
      ? chart.timeScale().getVisibleLogicalRange()
      : null;
    const prependedCount =
      isPrependForSameSeries && prevMeta
        ? deduped.filter((b) => b.time < prevMeta.firstTime).length
        : 0;

    if (deduped.length === 0) {
      fittedSeriesKeyRef.current = "";
      prevCandlesMetaRef.current = null;
      userInteractedRef.current = false;
      lastHistoryLoadTimeRef.current = null;
      suppressHistoryLoadRef.current = true;
      try {
        cSeries.setData([]);
        vSeries.setData([]);
      } finally {
        suppressHistoryLoadRef.current = false;
      }
      return;
    }

    const refPrice = deduped[deduped.length - 1].close;
    const fmt = pricePrecisionFor(refPrice);
    cSeries.applyOptions({
      priceFormat:
        priceMode === "mcap"
          ? {
              type: "custom",
              formatter: formatCompactMarketCap,
              minMove: 1,
            }
          : { type: "price", ...fmt },
    });

    suppressHistoryLoadRef.current = true;
    try {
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
      if (isPrependForSameSeries && savedLogicalRange && prependedCount > 0) {
        userInteractedRef.current = false;
        chart.timeScale().setVisibleLogicalRange({
          from: savedLogicalRange.from + prependedCount,
          to: savedLogicalRange.to + prependedCount,
        });
      } else if (fittedSeriesKeyRef.current !== seriesKey) {
        userInteractedRef.current = false;
        chart.timeScale().fitContent();
        if (deduped.length >= 3) {
          fittedSeriesKeyRef.current = seriesKey;
        }
        lastHistoryLoadTimeRef.current = null;
      }
    } finally {
      suppressHistoryLoadRef.current = false;
    }
    prevCandlesMetaRef.current = {
      seriesKey,
      firstTime: deduped[0].time,
      lastTime: deduped[deduped.length - 1].time,
      length: deduped.length,
    };
  }, [candles, priceMode, seriesKey]);

  useEffect(() => {
    const markersPlugin = markersPluginRef.current;
    if (!markersPlugin) return;
    const hasSignals = (scriptSignals ?? []).length > 0;
    const swapList = showSwapMarkers ? (solanaMarkers?.markers ?? []) : [];
    if (
      !candles.length ||
      (!eventPins.length && !hasSignals && !swapList.length)
    ) {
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
    const sortedBars = candlesRef.current;
    if (swapList.length > 0 && sortedBars.length > 0) {
      const minBarTime = sortedBars[0].time;
      const maxBarTime = sortedBars[sortedBars.length - 1].time;
      for (const mk of swapList) {
        if (mk.time < minBarTime - 86400 || mk.time > maxBarTime + 86400)
          continue;
        const nearest = findNearestBarForTime(sortedBars, mk.time);
        if (!nearest) continue;
        const cat = (mk.category || "user").toLowerCase();
        const isBuy = mk.side.toLowerCase() === "buy";
        if (cat === "whale") {
          markers.push({
            time: nearest.time as UTCTimestamp,
            position: isBuy ? "belowBar" : "aboveBar",
            shape: "circle",
            color: p.violet,
            text: mk.label?.slice(0, 8) || "W",
          });
        } else if (cat === "dev") {
          markers.push({
            time: nearest.time as UTCTimestamp,
            position: "aboveBar",
            shape: "square",
            color: p.danger,
            text: mk.label?.slice(0, 8) || "D",
          });
        } else if (cat === "watchlist") {
          markers.push({
            time: nearest.time as UTCTimestamp,
            position: isBuy ? "belowBar" : "aboveBar",
            shape: "circle",
            color: p.cyan,
            text: mk.label?.slice(0, 8) || "WL",
          });
        } else {
          markers.push({
            time: nearest.time as UTCTimestamp,
            position: isBuy ? "belowBar" : "aboveBar",
            shape: isBuy ? "arrowUp" : "arrowDown",
            color: isBuy ? p.ok : p.danger,
            text: isBuy ? "B" : "S",
          });
        }
      }
    }
    markers.sort((a, b) => Number(a.time) - Number(b.time));
    markersPlugin.setMarkers(markers);
  }, [
    candles,
    eventPins,
    scriptSignals,
    scriptTimes,
    showSwapMarkers,
    solanaMarkers,
  ]);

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

    const configuredOscScales = new Set<string>();
    for (const plot of scriptPlots) {
      const isOsc = Boolean(plot.pane && plot.pane !== "overlay");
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
      const scaleId = isOsc ? `osc:${plot.pane}` : "right";
      const line = chart.addSeries(LineSeries, {
        color: plot.color || toneToColor(plot.tone, p),
        lineWidth: 2,
        priceScaleId: scaleId,
        priceLineVisible: false,
        lastValueVisible: false,
      });
      if (isOsc && !configuredOscScales.has(scaleId)) {
        configuredOscScales.add(scaleId);
        try {
          line.priceScale().applyOptions({
            scaleMargins: { top: 0.74, bottom: 0.02 },
          });
        } catch {}
      }
      line.setData(deduped);
      scriptSeriesRef.current.push(line);
    }
  }, [candles, scriptPlots, scriptTimes]);

  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    if (compareSeriesRef.current) {
      try {
        chart.removeSeries(compareSeriesRef.current);
      } catch {}
      compareSeriesRef.current = null;
    }
    if (!candles.length || !comparePoints || comparePoints.length === 0) return;

    const p = paletteRef.current;
    const deduped: { time: UTCTimestamp; value: number }[] = [];
    for (const pt of comparePoints) {
      if (!Number.isFinite(pt.time) || !Number.isFinite(pt.value)) continue;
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
    if (deduped.length === 0) return;

    const series = chart.addSeries(LineSeries, {
      color: p.warn,
      lineWidth: 2,
      lineStyle: LineStyle.Dashed,
      priceLineVisible: false,
      lastValueVisible: true,
      title: compareLabel || "REF",
    });
    series.setData(deduped);
    compareSeriesRef.current = series;
  }, [candles, compareLabel, comparePoints]);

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
    hlPosLineRefs.current = [];
    draggableLinesRef.current = [];

    for (const ts of trendSeriesRef.current) {
      try {
        chart.removeSeries(ts);
      } catch {}
    }
    trendSeriesRef.current = [];

    const p = paletteRef.current;
    const isRefChart = isReferenceOnlyVenue(venue);
    const hlPrefix = isRefChart && showCrossVenueOrders ? "HL " : "";
    const symMatch = (targetSym?: string, targetVenue?: string) => {
      const tv = (targetVenue ?? "").trim().toLowerCase();
      const vv = venue.trim().toLowerCase();
      if (tv && tv !== vv) {
        if (tv === "hyperliquid" && isRefChart && showCrossVenueOrders) {
          if (!targetSym || !symbol) return false;
          return (
            normalizeCrossVenueBase(symbol) !== "" &&
            normalizeCrossVenueBase(symbol) ===
              normalizeCrossVenueBase(targetSym)
          );
        }
        return false;
      }
      if (!targetSym || !symbol) return true;
      return matchInstrumentSymbol(venue, symbol, targetSym, coinId);
    };

    for (const d of drawings) {
      const isSelected = d.id === selectedDrawingId;
      if (d.kind === "hline") {
        const title = d.label || "H-LINE";
        const line = cSeries.createPriceLine({
          price: d.p1.price,
          color: p.violet,
          lineWidth: isSelected ? 2 : 1,
          lineStyle: LineStyle.Solid,
          axisLabelVisible: true,
          title,
        });
        priceLinesRef.current.push(line);
        draggableLinesRef.current.push({
          line,
          origPrice: d.p1.price,
          currentPrice: d.p1.price,
          title,
          kind: "drawing",
          id: d.id,
          quantity: 0,
          symbol,
          isLive: false,
        });
      } else if (d.kind === "alert_line") {
        const title = d.label || "ALERT";
        const line = cSeries.createPriceLine({
          price: d.p1.price,
          color: p.warn,
          lineWidth: isSelected ? 3 : 2,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title,
        });
        priceLinesRef.current.push(line);
        draggableLinesRef.current.push({
          line,
          origPrice: d.p1.price,
          currentPrice: d.p1.price,
          title,
          kind: "drawing",
          id: d.id,
          quantity: 0,
          symbol,
          isLive: false,
        });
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
      } else if (d.kind === "channel" && d.p2) {
        const geom = computeChannelLines(candlesRef.current, d.p1, d.p2, d.p3);
        if (geom.main.length >= 2) {
          const mainLine = chart.addSeries(LineSeries, {
            color: p.violet,
            lineWidth: 2,
            priceLineVisible: false,
            lastValueVisible: false,
          });
          mainLine.setData(
            geom.main.map((pt) => ({
              time: pt.time as UTCTimestamp,
              value: pt.value,
            })),
          );
          const parallelLine = chart.addSeries(LineSeries, {
            color: p.cyan,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            priceLineVisible: false,
            lastValueVisible: false,
          });
          parallelLine.setData(
            geom.parallel.map((pt) => ({
              time: pt.time as UTCTimestamp,
              value: pt.value,
            })),
          );
          trendSeriesRef.current.push(mainLine, parallelLine);
        }
      } else if (d.kind === "avwap") {
        const pts = computeAnchoredVWAP(candlesRef.current, d.p1.time);
        if (pts.length > 0) {
          const line = chart.addSeries(LineSeries, {
            color: p.cyan,
            lineWidth: 2,
            priceLineVisible: false,
            lastValueVisible: true,
            title: "AVWAP",
          });
          line.setData(
            pts.map((pt) => ({
              time: pt.time as UTCTimestamp,
              value: pt.value,
            })),
          );
          trendSeriesRef.current.push(line);
        }
      } else if ((d.kind === "long_rr" || d.kind === "short_rr") && d.p2) {
        const rrPts = normalizeRiskRewardPoints(
          d.kind === "long_rr" ? "buy" : "sell",
          d.p1,
          d.p2,
          d.p3,
        );
        const unitRisk = Math.abs(rrPts.entry - rrPts.stop);
        const rrRatio =
          unitRisk > 0 ? Math.abs(rrPts.target - rrPts.entry) / unitRisk : 0;
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: rrPts.entry,
            color: p.text,
            lineWidth: 1,
            lineStyle: LineStyle.Solid,
            axisLabelVisible: true,
            title: d.kind === "long_rr" ? "RR LONG" : "RR SHORT",
          }),
          cSeries.createPriceLine({
            price: rrPts.stop,
            color: p.danger,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: "RR SL (-1R)",
          }),
          cSeries.createPriceLine({
            price: rrPts.target,
            color: p.ok,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: `RR TP (+${rrRatio.toFixed(1)}R)`,
          }),
        );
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

    for (const pos of paperPositions ?? []) {
      if (
        pos.status !== "open" ||
        pos.quantity <= 0 ||
        !symMatch(pos.symbol, pos.venue)
      )
        continue;
      const isBuy = pos.side === "buy";
      priceLinesRef.current.push(
        cSeries.createPriceLine({
          price: pos.entryPrice,
          color: isBuy ? p.cyan : p.coral,
          lineWidth: 2,
          lineStyle: LineStyle.Solid,
          axisLabelVisible: true,
          title: `PAPER ${pos.side.toUpperCase()} (${pos.quantity})`,
        }),
      );
      if (pos.liquidationPrice > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: pos.liquidationPrice,
            color: p.danger,
            lineWidth: 1,
            lineStyle: LineStyle.Dotted,
            axisLabelVisible: true,
            title: `LIQ ${pos.symbol}`,
          }),
        );
      }
      if ((pos.stopPrice ?? 0) > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: pos.stopPrice!,
            color: p.coral,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: `SL ${pos.symbol}`,
          }),
        );
      }
      if ((pos.targetPrice ?? 0) > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: pos.targetPrice!,
            color: p.cyan,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: `TP ${pos.symbol}`,
          }),
        );
      }
    }

    for (const vPos of venuePositions ?? []) {
      if (vPos.quantity <= 0 || !symMatch(vPos.symbol, "hyperliquid")) continue;
      const isLong = vPos.side.toLowerCase() === "long";
      const upnl = vPos.unrealizedPnl ?? 0;
      const sign = upnl >= 0 ? "+" : "-";
      const entryLine = cSeries.createPriceLine({
        price: vPos.entryPrice,
        color: isLong ? p.ok : p.danger,
        lineWidth: 2,
        lineStyle: LineStyle.Solid,
        axisLabelVisible: true,
        title: `${hlPrefix}${vPos.side.toUpperCase()} ${vPos.quantity} · ${sign}$${Math.abs(upnl).toFixed(2)}`,
      });
      priceLinesRef.current.push(entryLine);
      hlPosLineRefs.current.push({
        line: entryLine,
        side: isLong ? "long" : "short",
        quantity: vPos.quantity,
        entryPrice: vPos.entryPrice,
      });
      if ((vPos.liquidationPrice ?? 0) > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: vPos.liquidationPrice!,
            color: p.violet,
            lineWidth: 1,
            lineStyle: LineStyle.Dotted,
            axisLabelVisible: true,
            title: `${hlPrefix}LIQ ${formatMarketPrice(vPos.liquidationPrice!)}`,
          }),
        );
      }
    }

    for (const vOrd of venueOrders ?? []) {
      if (vOrd.price <= 0 || !symMatch(vOrd.symbol, "hyperliquid")) continue;
      const isBuy = vOrd.side.toLowerCase() === "buy";
      const title = `${hlPrefix}${isBuy ? "BUY" : "SELL"} LMT ${vOrd.quantity}`;
      const line = cSeries.createPriceLine({
        price: vOrd.price,
        color: isBuy ? p.ok : p.danger,
        lineWidth: 1,
        lineStyle: LineStyle.Dashed,
        axisLabelVisible: true,
        title,
      });
      priceLinesRef.current.push(line);
      draggableLinesRef.current.push({
        line,
        origPrice: vOrd.price,
        currentPrice: vOrd.price,
        title,
        kind: "venue_order",
        id: vOrd.orderId,
        orderId: vOrd.orderId,
        side: isBuy ? "buy" : "sell",
        quantity: vOrd.quantity,
        symbol: vOrd.symbol,
        timeInForce: vOrd.timeInForce,
        reduceOnly: vOrd.reduceOnly,
        isLive: true,
      });
    }

    for (const pl of tradePlans ?? []) {
      if (
        (pl.status !== "active" && pl.status !== "filled") ||
        !symMatch(pl.symbol, pl.venue)
      ) {
        continue;
      }
      const isBuy = pl.side === "buy";
      if ((pl.entryPrice ?? 0) > 0) {
        const title = `ENTRY ${pl.strategy.toUpperCase()} (${pl.quantity})`;
        const line = cSeries.createPriceLine({
          price: pl.entryPrice!,
          color: isBuy ? p.cyan : p.coral,
          lineWidth: 2,
          lineStyle: LineStyle.Solid,
          axisLabelVisible: true,
          title,
        });
        priceLinesRef.current.push(line);
        if (pl.simulated && pl.status === "active") {
          draggableLinesRef.current.push({
            line,
            origPrice: pl.entryPrice!,
            currentPrice: pl.entryPrice!,
            title,
            kind: "trade_plan",
            id: pl.id,
            field: "entry",
            side: isBuy ? "buy" : "sell",
            quantity: pl.quantity,
            symbol: pl.symbol,
            isLive: false,
          });
        }
      }
      if ((pl.stopPrice ?? 0) > 0) {
        const title = `SL ${pl.symbol}`;
        const line = cSeries.createPriceLine({
          price: pl.stopPrice!,
          color: p.coral,
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title,
        });
        priceLinesRef.current.push(line);
        if (pl.simulated && pl.status === "active") {
          draggableLinesRef.current.push({
            line,
            origPrice: pl.stopPrice!,
            currentPrice: pl.stopPrice!,
            title,
            kind: "trade_plan",
            id: pl.id,
            field: "stop",
            side: isBuy ? "buy" : "sell",
            quantity: pl.quantity,
            symbol: pl.symbol,
            isLive: false,
          });
        }
      }
      if ((pl.targetPrice ?? 0) > 0) {
        const title = `TP ${pl.symbol}`;
        const line = cSeries.createPriceLine({
          price: pl.targetPrice!,
          color: p.cyan,
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title,
        });
        priceLinesRef.current.push(line);
        if (pl.simulated && pl.status === "active") {
          draggableLinesRef.current.push({
            line,
            origPrice: pl.targetPrice!,
            currentPrice: pl.targetPrice!,
            title,
            kind: "trade_plan",
            id: pl.id,
            field: "target",
            side: isBuy ? "buy" : "sell",
            quantity: pl.quantity,
            symbol: pl.symbol,
            isLive: false,
          });
        }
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

    if (venue.trim().toLowerCase() === "solana") {
      const mcapMult = priceMode === "mcap" && supply > 0 ? supply : 1;
      for (const trig of solanaTriggers ?? []) {
        if (
          trig.status !== "active" &&
          trig.status !== "waiting_entry" &&
          trig.status !== "armed_exit"
        ) {
          continue;
        }
        const matched =
          matchInstrumentSymbol("solana", symbol, trig.trackMint) ||
          matchInstrumentSymbol("solana", symbol, trig.outputMint) ||
          matchInstrumentSymbol("solana", symbol, trig.inputMint);
        if (!matched) continue;
        const primaryTarget =
          priceMode === "mcap" && (trig.targetMarketCapUsd ?? 0) > 0
            ? trig.targetMarketCapUsd!
            : (trig.targetPriceUsd ?? 0) > 0
              ? trig.targetPriceUsd! * mcapMult
              : 0;
        if (primaryTarget > 0) {
          priceLinesRef.current.push(
            cSeries.createPriceLine({
              price: primaryTarget,
              color: p.cyan,
              lineWidth: 1,
              lineStyle: LineStyle.Dashed,
              axisLabelVisible: true,
              title: `${trig.kind.toUpperCase()}`,
            }),
          );
        }
        if ((trig.takeProfitPriceUsd ?? 0) > 0) {
          priceLinesRef.current.push(
            cSeries.createPriceLine({
              price: trig.takeProfitPriceUsd! * mcapMult,
              color: p.ok,
              lineWidth: 1,
              lineStyle: LineStyle.Dashed,
              axisLabelVisible: true,
              title: "TP",
            }),
          );
        }
        if ((trig.stopLossPriceUsd ?? 0) > 0) {
          priceLinesRef.current.push(
            cSeries.createPriceLine({
              price: trig.stopLossPriceUsd! * mcapMult,
              color: p.danger,
              lineWidth: 1,
              lineStyle: LineStyle.Dashed,
              axisLabelVisible: true,
              title: "SL",
            }),
          );
        }
      }

      if (
        solanaMarkers &&
        solanaMarkers.netPosition > 0 &&
        solanaMarkers.costBasisUsd > 0
      ) {
        const cb = solanaMarkers.costBasisUsd * mcapMult;
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: cb,
            color: p.ok,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: `AVG ${priceMode === "mcap" ? formatCompactMarketCap(cb) : formatMarketPrice(cb)}`,
          }),
        );
      }
    }
    drawingsOverlayRef.current?.setState({
      drawings,
      selectedId: selectedDrawingId ?? null,
      measureBox: measureBoxRef.current,
      candles: candlesRef.current,
      formatPrice: (pr) =>
        priceMode === "mcap"
          ? formatCompactMarketCap(pr)
          : formatMarketPrice(pr),
      calendarEvents,
      estimatedLiqMap,
      taskOverlays,
    });
  }, [
    calendarEvents,
    candles,
    coinId,
    paperPositions,
    drawings,
    estimatedLiqMap,
    paperOrders,
    priceMode,
    selectedDrawingId,
    showCrossVenueOrders,
    solanaMarkers,
    solanaTriggers,
    supply,
    symbol,
    taskOverlays,
    tradePlans,
    venue,
    venueOrders,
    venuePositions,
  ]);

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
    const cSeries = candleSeriesRef.current;
    const chart = chartRef.current;
    if (!cSeries || !chart) return;

    if (volumeProfileMode === "off" || candles.length === 0) {
      if (volumeProfilePrimitiveRef.current) {
        try {
          cSeries.detachPrimitive(volumeProfilePrimitiveRef.current);
        } catch {
          /* ignore */
        }
        volumeProfilePrimitiveRef.current = null;
      }
      return;
    }

    if (!volumeProfilePrimitiveRef.current) {
      const prim = new VolumeProfilePrimitive();
      cSeries.attachPrimitive(prim);
      volumeProfilePrimitiveRef.current = prim;
    }

    const updateProfile = () => {
      const prim = volumeProfilePrimitiveRef.current;
      if (!prim) return;
      if (volumeProfileMode === "session") {
        prim.setProfile(computeVolumeProfile(candles, "session", 36));
        return;
      }
      const range = chart.timeScale().getVisibleLogicalRange();
      const sliced =
        range && Number.isFinite(range.from) && Number.isFinite(range.to)
          ? candles.slice(
              Math.max(0, Math.floor(range.from)),
              Math.min(candles.length, Math.ceil(range.to) + 1),
            )
          : candles;
      prim.setProfile(
        computeVolumeProfile(
          sliced.length > 0 ? sliced : candles,
          "visible",
          36,
        ),
      );
    };

    updateProfile();
    if (volumeProfileMode !== "visible") return;

    let rafId: number | null = null;
    const onRange = () => {
      if (rafId !== null) return;
      rafId = window.requestAnimationFrame(() => {
        rafId = null;
        updateProfile();
      });
    };
    chart.timeScale().subscribeVisibleLogicalRangeChange(onRange);
    return () => {
      chart.timeScale().unsubscribeVisibleLogicalRangeChange(onRange);
      if (rafId !== null) window.cancelAnimationFrame(rafId);
    };
  }, [volumeProfileMode, candles]);

  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    const p = paletteRef.current;

    const clearSubPanes = () => {
      for (const sRef of [
        compositeCvdSeriesRef,
        compositeSpotCvdSeriesRef,
        compositeDeltaSeriesRef,
        oiSeriesRef,
        fundingSeriesRef,
      ]) {
        if (sRef.current) {
          try {
            chart.removeSeries(sRef.current);
          } catch {
            /* ignore */
          }
          sRef.current = null;
        }
      }
      try {
        while (chart.panes().length > 1) {
          chart.removePane(chart.panes().length - 1);
        }
      } catch {
        /* ignore */
      }
      subPanesMaskRef.current = 0;
    };

    const hasFlow = showCompositePane && compositeHistory.length > 0;
    const hasOi = showOiFundingPane && compositeHistory.length > 0;
    const nextMask = (hasFlow ? 1 : 0) | (hasOi ? 2 : 0);

    if (nextMask === 0) {
      clearSubPanes();
      return;
    }

    if (subPanesMaskRef.current !== nextMask || chart.panes().length < 2) {
      clearSubPanes();
      if (hasFlow) {
        const flowPane = chart.addPane();
        flowPane.setStretchFactor(0.24);
        compositeDeltaSeriesRef.current = flowPane.addSeries(HistogramSeries, {
          priceFormat: { type: "volume" },
          priceLineVisible: false,
          lastValueVisible: false,
        });
        compositeCvdSeriesRef.current = flowPane.addSeries(LineSeries, {
          color: p.violet,
          lineWidth: 2,
          priceFormat: { type: "volume" },
          priceLineVisible: false,
          lastValueVisible: true,
          title: "Perp CVD",
        });
        compositeSpotCvdSeriesRef.current = flowPane.addSeries(LineSeries, {
          color: p.cyan,
          lineWidth: 1.5 as unknown as 1 | 2 | 3 | 4,
          lineStyle: LineStyle.Dashed,
          priceFormat: { type: "volume" },
          priceLineVisible: false,
          lastValueVisible: true,
          title: "Spot CVD",
        });
      }
      if (hasOi) {
        const oiPane = chart.addPane();
        oiPane.setStretchFactor(0.22);
        oiSeriesRef.current = oiPane.addSeries(LineSeries, {
          color: p.cyan,
          lineWidth: 2,
          priceFormat: { type: "volume" },
          priceLineVisible: false,
          lastValueVisible: true,
          title: "OI",
        });
        fundingSeriesRef.current = oiPane.addSeries(HistogramSeries, {
          priceScaleId: "funding",
          priceFormat: { type: "price", precision: 4, minMove: 0.0001 },
          priceLineVisible: false,
          lastValueVisible: true,
          title: "Funding %",
        });
        try {
          oiPane.priceScale("funding").applyOptions({
            scaleMargins: { top: 0.2, bottom: 0 },
          });
        } catch {
          /* ignore */
        }
      }
      subPanesMaskRef.current = nextMask;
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
    if (hasFlow) {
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
          value: typeof pt.perpCvdUsd === "number" ? pt.perpCvdUsd : pt.cvdUsd,
        })),
      );
      compositeSpotCvdSeriesRef.current?.setData(
        deduped.map((pt) => ({
          time: pt.time as UTCTimestamp,
          value: typeof pt.spotCvdUsd === "number" ? pt.spotCvdUsd : 0,
        })),
      );
    }
    if (hasOi) {
      oiSeriesRef.current?.setData(
        deduped.map((pt) => ({
          time: pt.time as UTCTimestamp,
          value: pt.openInterestUsd,
        })),
      );
      fundingSeriesRef.current?.setData(
        deduped.map((pt) => {
          const pct = pt.fundingRate * 100;
          return {
            time: pt.time as UTCTimestamp,
            value: pct,
            color: pct >= 0 ? p.cyan : p.coral,
          };
        }),
      );
    }
  }, [showCompositePane, showOiFundingPane, compositeHistory]);

  return <div ref={hostRef} className="trade-chart-host" />;
}
