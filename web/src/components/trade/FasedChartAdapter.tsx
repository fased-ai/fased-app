import { useEffect, useRef, useState } from "react";
import {
  AreaSeries,
  BarSeries,
  CandlestickSeries,
  ColorType,
  createChart,
  createSeriesMarkers,
  HistogramSeries,
  LineSeries,
  LineStyle,
  PriceScaleMode,
  type IChartApi,
  type IPaneApi,
  type IPriceLine,
  type ISeriesApi,
  type ISeriesMarkersPluginApi,
  type SeriesMarker,
  type Time,
  type UTCTimestamp,
} from "lightweight-charts";
import type { ChartEventPin } from "../../news";
import type {
  SolanaTrigger,
  TradeOrderPlan,
  TradePaperFill,
  TradePaperPosition,
} from "../../trade-engine";
import type { CrosshairBus } from "../../stream-store";
import type {
  ScriptPlotSeries,
  ScriptSignalMarker,
  TradeFill,
} from "../../quantlab-desk";
import type {
  VenueOpenOrder,
  VenuePosition,
  VenueUserFill,
} from "../../wallets";
import {
  colorWithOpacity,
  DEFAULT_CHART_APPEARANCE,
  type ChartAppearanceConfig,
  type ChartLineDashStyle,
  type ChartPrecisionMode,
  type ChartTimezoneId,
} from "./chart-appearance";
import {
  computeFibLevels,
  formatCompactMarketCap,
  formatMarketPrice,
  isReferenceOnlyVenue,
  matchInstrumentSymbol,
  normalizeCrossVenueBase,
  type Candle,
  type ChartCursorStyle,
  type ChartDrawing,
  type ChartDrawingKind,
  type ChartPriceScaleMode,
  type ChartSeriesStyle,
  type ChartTaskOverlay,
  type CompositePoint,
  type CrosshairSyncPoint,
  type DrawingToolMode,
  type EconomicCalendarEvent,
  type EstimatedLiqMapSnapshot,
  type FootprintBar,
  type LiquidationEvent,
  type MagnetMode,
  type OptionsGEXSnapshot,
  type OrderbookHeatmap,
  type PaperOrderPreview,
  type SolanaSwapMarkersResponse,
  type TPOSessionProfile,
} from "../../market-data";
import {
  FootprintOverlayPrimitive,
  HeatmapPrimitive,
  LiquidationOverlayPrimitive,
  MarketStructurePrimitive,
  OptionsGexPrimitive,
  TPOProfilePrimitive,
  VolumeProfilePrimitive,
} from "./orderflow-primitives";
import { computeMarketStructure } from "./market-structure";
import {
  ChartDrawingsOverlayPrimitive,
  type ChartMarketLayer,
  computeClosedTradeBadgeScreenPositions,
  projectTimeToX,
  type ChartAiRangeSelection,
  type ClosedTradeBadge,
  type PlanGridLadderOverlay,
  type PlanTwapOverlay,
} from "./chart-drawings-primitive";
import { getDrawingStyle, resolveDrawingSwatchColor } from "./drawing-styles";
import { getDrawingToolSpec, type TradingStampId } from "./drawing-catalog";
import {
  computeFibTimeZones,
  getDrawingPoints,
  setDrawingPointAt,
  shiftDrawingAllPoints,
  thinFreehandPoints,
} from "./drawing-geometry";
import { LAYER_STYLES_CHANGED_EVENT } from "./layer-styles";
import {
  formatDragTpSlTitle,
  formatPlanPillLabel,
  formatSolanaTriggerPillLabel,
} from "./trader-edge-helpers";
import { computeVolumeProfile, type VolumeProfileMode } from "./volume-profile";
import {
  computeAnchoredVWAP,
  computeChannelLines,
  computeMeasureDelta,
  createAnchoredVWAPState,
  normalizeRiskRewardPoints,
  snapPriceToCandleOHLC,
  stepAnchoredVWAP,
  type AnchoredVWAPState,
  type DrawingTimePoint,
  type MeasureDelta,
} from "./drawing-tools";

export type JournalReplayOverlayTrade = {
  id: string;
  venue: string;
  symbol: string;
  side: string;
  entryPrice: number;
  exitPrice?: number;
  stopPrice?: number;
  targetPrice?: number;
  pnlUsd: number;
  pnlR: number;
  createdAt: number;
  closedAt?: number;
};

export type ChartAdapterHandle = {
  updateCandle: (c: Candle) => void;
  resetView: () => void;
  takeScreenshot: () => HTMLCanvasElement | null;
  focusTimeRange: (fromSec: number, toSec: number) => void;
  setRangeWindow?: (spanSec: number) => void;
  priceToY: (price: number) => number | null;
  timeToX?: (timeSec: number) => number | null;
  startLineDragByKey?: (
    pillKey: string,
    clientY: number,
    pointerId: number,
  ) => boolean;
  finishPendingDrawing?: () => boolean;
  cancelPendingDrawing?: () => boolean;
};

export interface ChartLineModifyRequest {
  kind: "venue_order" | "trade_plan" | "paper_position" | "solana_trigger";
  id: string;
  orderId?: string;
  pillKey?: string;
  dragLabel?: string;
  field?:
    | "entry"
    | "trigger"
    | "stop"
    | "target"
    | "trailingStop"
    | "gridLower"
    | "gridUpper";
  side?: "buy" | "sell";
  quantity: number;
  symbol: string;
  priceMode?: "price" | "mcap";
  supply?: number;
  timeInForce?: "Gtc" | "Ioc" | "Alo" | string;
  reduceOnly?: boolean;
  isTrigger?: boolean;
  triggerPrice?: number;
  triggerIsMarket?: boolean;
  tpsl?: "tp" | "sl";
  oldPrice: number;
  newPrice: number;
  previewLabel?: string;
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

function dashToLineStyle(style: ChartLineDashStyle): LineStyle {
  if (style === "dotted") return LineStyle.Dotted;
  if (style === "solid") return LineStyle.Solid;
  return LineStyle.Dashed;
}

function buildTimezoneFormatter(tz: ChartTimezoneId) {
  if (tz === "local") return undefined;
  return (time: Time): string => {
    const sec = typeof time === "number" ? time : 0;
    if (!Number.isFinite(sec) || sec <= 0) return "";
    try {
      return new Intl.DateTimeFormat("en-US", {
        timeZone: tz,
        month: "short",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
      }).format(new Date(sec * 1000));
    } catch {
      return "";
    }
  };
}

function resolveConfiguredPriceFormat(
  refPrice: number,
  priceMode: "price" | "mcap",
  precision: ChartPrecisionMode,
) {
  if (priceMode === "mcap") {
    return {
      key: "mcap",
      format: {
        type: "custom" as const,
        formatter: formatCompactMarketCap,
        minMove: 1,
      },
    };
  }
  if (precision !== "default") {
    const digits = Number(precision);
    if (Number.isFinite(digits) && digits >= 0 && digits <= 8) {
      const minMove = Number(Math.pow(10, -digits).toFixed(digits));
      return {
        key: `fixed:${digits}`,
        format: { type: "price" as const, precision: digits, minMove },
      };
    }
  }
  const fmt = pricePrecisionFor(refPrice);
  return {
    key: `${fmt.precision}:${fmt.minMove}`,
    format: { type: "price" as const, ...fmt },
  };
}

function resolveCandleColors(p: ChartPalette, app: ChartAppearanceConfig) {
  const upBody = app.symbol.bodyUpColor || p.ok;
  const downBody = app.symbol.bodyDownColor || p.danger;
  const upBorder = app.symbol.borderUpColor || upBody;
  const downBorder = app.symbol.borderDownColor || downBody;
  const upWick = app.symbol.wickUpColor || upBorder;
  const downWick = app.symbol.wickDownColor || downBorder;
  return {
    upBody: app.symbol.bodyEnabled ? upBody : "transparent",
    downBody: app.symbol.bodyEnabled ? downBody : "transparent",
    borderVisible: app.symbol.borderEnabled,
    upBorder: app.symbol.borderEnabled ? upBorder : "transparent",
    downBorder: app.symbol.borderEnabled ? downBorder : "transparent",
    wickVisible: app.symbol.wickEnabled,
    upWick: app.symbol.wickEnabled ? upWick : "transparent",
    downWick: app.symbol.wickEnabled ? downWick : "transparent",
    rawUp: upBody,
    rawDown: downBody,
  };
}

function toMainSeriesPoint(
  c: Candle,
  style: ChartSeriesStyle,
  prevClose?: number,
  app?: ChartAppearanceConfig,
  p?: ChartPalette,
) {
  if (style === "line" || style === "area") {
    return { time: c.time as UTCTimestamp, value: c.close };
  }
  const rangeColor = (c as Candle & { miningRangeColor?: string })
    .miningRangeColor;
  if (style === "candles" && rangeColor)
    return {
      time: c.time as UTCTimestamp,
      open: c.open,
      high: c.high,
      low: c.low,
      close: c.close,
      color: rangeColor,
      borderColor: rangeColor,
      wickColor: rangeColor,
    };
  if (app?.symbol.colorBasedOnPrevClose && p) {
    const cols = resolveCandleColors(p, app);
    const isUp = c.close >= (prevClose ?? c.open);
    if (style === "bars") {
      return {
        time: c.time as UTCTimestamp,
        open: c.open,
        high: c.high,
        low: c.low,
        close: c.close,
        color: isUp ? cols.rawUp : cols.rawDown,
      };
    }
    return {
      time: c.time as UTCTimestamp,
      open: c.open,
      high: c.high,
      low: c.low,
      close: c.close,
      color:
        style === "hollow"
          ? isUp
            ? "transparent"
            : cols.downBody
          : isUp
            ? cols.upBody
            : cols.downBody,
      borderColor: isUp ? cols.upBorder : cols.downBorder,
      wickColor: isUp ? cols.upWick : cols.downWick,
    };
  }
  return {
    time: c.time as UTCTimestamp,
    open: c.open,
    high: c.high,
    low: c.low,
    close: c.close,
  };
}

function applyChartAppearanceOptions(
  chart: IChartApi,
  ser: ISeriesApi<"Candlestick" | "Bar" | "Line" | "Area"> | null,
  style: ChartSeriesStyle,
  next: ChartPalette,
  app: ChartAppearanceConfig,
) {
  const topBg = app.canvas.bgColor || next.surface;
  const bottomBg = app.canvas.bgBottomColor || next.bg;
  const vertCol = colorWithOpacity(
    app.canvas.vertGridColor || next.border,
    app.canvas.vertGridOpacity,
  );
  const horzCol = colorWithOpacity(
    app.canvas.horzGridColor || next.border,
    app.canvas.horzGridOpacity,
  );
  const axisCol = app.canvas.axisLineColor || next.border;
  const crossCol = app.canvas.crosshairColor || next.chartCross;
  const crossLs = dashToLineStyle(app.canvas.crosshairStyle);
  const scaleId = app.scales.placement === "left" ? "left" : "right";
  const tzFormatter = buildTimezoneFormatter(app.symbol.timezone);

  chart.applyOptions({
    layout: {
      background:
        app.canvas.bgMode === "gradient"
          ? {
              type: ColorType.VerticalGradient,
              topColor: topBg,
              bottomColor: bottomBg,
            }
          : { type: ColorType.Solid, color: topBg },
      textColor: app.canvas.scaleTextColor || next.muted,
      fontSize: app.canvas.scaleFontSize,
    },
    grid: {
      vertLines: {
        visible: app.canvas.vertGridEnabled,
        color: vertCol,
      },
      horzLines: {
        visible: app.canvas.horzGridEnabled,
        color: horzCol,
      },
    },
    rightPriceScale: {
      visible: scaleId === "right",
      borderColor: axisCol,
    },
    leftPriceScale: {
      visible: scaleId === "left",
      borderColor: axisCol,
    },
    timeScale: {
      borderColor: axisCol,
    },
    crosshair: {
      vertLine: { color: crossCol, style: crossLs },
      horzLine: { color: crossCol, style: crossLs },
    },
    ...(tzFormatter
      ? { localization: { timeFormatter: tzFormatter } }
      : { localization: { timeFormatter: undefined } }),
  });

  if (ser) {
    applyMainSeriesTheme(ser, style, next, app);
  }
}

function createMainSeries(
  chart: IChartApi,
  style: ChartSeriesStyle,
  p: ChartPalette,
  app: ChartAppearanceConfig = DEFAULT_CHART_APPEARANCE,
): ISeriesApi<"Candlestick" | "Bar" | "Line" | "Area"> {
  const c = resolveCandleColors(p, app);
  const scaleId = app.scales.placement === "left" ? "left" : "right";
  const lastValVis = app.scales.lastPriceMode !== "hidden";
  const lastLineVis = app.scales.lastPriceMode === "value_line";
  const common = {
    priceScaleId: scaleId,
    lastValueVisible: lastValVis,
    priceLineVisible: lastLineVis,
    ...(app.scales.lastPriceLineColor
      ? { priceLineColor: app.scales.lastPriceLineColor }
      : {}),
  };
  if (style === "hollow") {
    return chart.addSeries(CandlestickSeries, {
      ...common,
      upColor: "transparent",
      downColor: c.downBody,
      borderVisible: c.borderVisible,
      borderUpColor: c.upBorder,
      borderDownColor: c.downBorder,
      wickVisible: c.wickVisible,
      wickUpColor: c.upWick,
      wickDownColor: c.downWick,
    });
  }
  if (style === "bars") {
    return chart.addSeries(BarSeries, {
      ...common,
      upColor: c.rawUp,
      downColor: c.rawDown,
    });
  }
  if (style === "line") {
    return chart.addSeries(LineSeries, {
      ...common,
      color: app.symbol.bodyUpColor || p.cyan,
      lineWidth: 2,
    });
  }
  if (style === "area") {
    return chart.addSeries(AreaSeries, {
      ...common,
      lineColor: app.symbol.bodyUpColor || p.cyan,
      topColor: colorWithOpacity(app.symbol.bodyUpColor || "#33A9B8", 24),
      bottomColor: colorWithOpacity(app.symbol.bodyUpColor || "#33A9B8", 2),
      lineWidth: 2,
    });
  }
  return chart.addSeries(CandlestickSeries, {
    ...common,
    upColor: c.upBody,
    downColor: c.downBody,
    borderVisible: c.borderVisible,
    borderUpColor: c.upBorder,
    borderDownColor: c.downBorder,
    wickVisible: c.wickVisible,
    wickUpColor: c.upWick,
    wickDownColor: c.downWick,
  });
}

function applyMainSeriesTheme(
  ser: ISeriesApi<"Candlestick" | "Bar" | "Line" | "Area">,
  style: ChartSeriesStyle,
  next: ChartPalette,
  app: ChartAppearanceConfig = DEFAULT_CHART_APPEARANCE,
) {
  const c = resolveCandleColors(next, app);
  const scaleId = app.scales.placement === "left" ? "left" : "right";
  const lastValVis = app.scales.lastPriceMode !== "hidden";
  const lastLineVis = app.scales.lastPriceMode === "value_line";
  const common = {
    priceScaleId: scaleId,
    lastValueVisible: lastValVis,
    priceLineVisible: lastLineVis,
    priceLineColor: app.scales.lastPriceLineColor || "",
  };
  if (style === "hollow") {
    ser.applyOptions({
      ...common,
      upColor: "transparent",
      downColor: c.downBody,
      borderVisible: c.borderVisible,
      borderUpColor: c.upBorder,
      borderDownColor: c.downBorder,
      wickVisible: c.wickVisible,
      wickUpColor: c.upWick,
      wickDownColor: c.downWick,
    });
  } else if (style === "bars") {
    ser.applyOptions({ ...common, upColor: c.rawUp, downColor: c.rawDown });
  } else if (style === "line") {
    ser.applyOptions({ ...common, color: app.symbol.bodyUpColor || next.cyan });
  } else if (style === "area") {
    ser.applyOptions({
      ...common,
      lineColor: app.symbol.bodyUpColor || next.cyan,
      topColor: colorWithOpacity(app.symbol.bodyUpColor || "#33A9B8", 24),
      bottomColor: colorWithOpacity(app.symbol.bodyUpColor || "#33A9B8", 2),
    });
  } else {
    ser.applyOptions({
      ...common,
      upColor: c.upBody,
      downColor: c.downBody,
      borderVisible: c.borderVisible,
      borderUpColor: c.upBorder,
      borderDownColor: c.downBorder,
      wickVisible: c.wickVisible,
      wickUpColor: c.upWick,
      wickDownColor: c.downWick,
    });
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
  seriesStyle = "candles",
  priceScaleMode = "normal",
  invertScale = false,
  appearance = DEFAULT_CHART_APPEARANCE,
  candles,
  tool,
  magnet = false,
  magnetMode,
  cursorStyle = "crosshair",
  activeStamp = "star",
  drawingsLocked = false,
  stayInDrawingMode = false,
  selectedDrawingId = null,
  showCrossVenueOrders = false,
  showPositions = true,
  showOrders = true,
  showTpSl = true,
  showClosedTrades = false,
  showSmcStructure = false,
  showFvgZones = false,
  showSessionSweeps = false,
  showOnCandleFootprint = false,
  footprintBars = [],
  drawings,
  paperOrders,
  scriptTimes,
  scriptPlots,
  scriptSignals,
  backtestTrades = [],
  journalReplayTrade = null,
  comparePoints,
  compareLabel,
  paperPositions,
  paperFills = [],
  tradePlans,
  venuePositions,
  venueOrders,
  venueFills = [],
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
  marketLayer,
  syncedCrosshair = null,
  crosshairBus,
  syncCrosshair = true,
  onReadyHandle,
  onCrosshairMove,
  onClickPrice,
  onLoadMoreHistory,
  onAddDrawing,
  onDeleteDrawing,
  onUpdateDrawing,
  onUpdateDrawingFull,
  onSelectDrawing,
  onMeasureChange,
  onCompleteDrawing,
  onDrawingStageChange,
  onScaleLayoutChange,
  onRequestModifyLine,
  onDragPricePreview,
  onAddPaperOrder,
  onSelectEventPin,
  onCanvasContextMenu,
  onHoverPriceY,
  aiRange = null,
  onChangeAiRange,
  onHoverTradeBadge,
}: {
  tileId: string;
  seriesKey?: string;
  venue?: string;
  symbol?: string;
  coinId?: string;
  priceMode?: "price" | "mcap";
  supply?: number;
  seriesStyle?: ChartSeriesStyle;
  priceScaleMode?: ChartPriceScaleMode;
  invertScale?: boolean;
  appearance?: ChartAppearanceConfig;
  candles: Candle[];
  tool: DrawingToolMode;
  magnet?: boolean;
  magnetMode?: MagnetMode;
  cursorStyle?: ChartCursorStyle;
  activeStamp?: TradingStampId;
  drawingsLocked?: boolean;
  stayInDrawingMode?: boolean;
  selectedDrawingId?: string | null;
  showCrossVenueOrders?: boolean;
  showPositions?: boolean;
  showOrders?: boolean;
  showTpSl?: boolean;
  showClosedTrades?: boolean;
  showSmcStructure?: boolean;
  showFvgZones?: boolean;
  showSessionSweeps?: boolean;
  showOnCandleFootprint?: boolean;
  footprintBars?: FootprintBar[];
  drawings: ChartDrawing[];
  paperOrders: PaperOrderPreview[];
  scriptTimes?: number[];
  scriptPlots?: ScriptPlotSeries[];
  scriptSignals?: ScriptSignalMarker[];
  backtestTrades?: TradeFill[];
  journalReplayTrade?: JournalReplayOverlayTrade | null;
  comparePoints?: { time: number; value: number }[];
  compareLabel?: string;
  paperPositions?: TradePaperPosition[];
  paperFills?: TradePaperFill[];
  tradePlans?: TradeOrderPlan[];
  venuePositions?: VenuePosition[];
  venueOrders?: VenueOpenOrder[];
  venueFills?: VenueUserFill[];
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
  marketLayer?: ChartMarketLayer;
  syncedCrosshair?: CrosshairSyncPoint | null;
  crosshairBus?: CrosshairBus;
  syncCrosshair?: boolean;
  onReadyHandle?: (handle: ChartAdapterHandle | null) => void;
  onCrosshairMove?: (pt: CrosshairSyncPoint) => void;
  onClickPrice?: (price: number) => void;
  onLoadMoreHistory?: (earliestTimeSec: number) => void;
  onAddDrawing: (d: ChartDrawing) => void;
  onDeleteDrawing?: (id: string) => void;
  onUpdateDrawing?: (id: string, newPrice: number) => void;
  onUpdateDrawingFull?: (d: ChartDrawing) => void;
  onSelectDrawing?: (id: string | null) => void;
  onMeasureChange?: (readout: MeasureDelta | null) => void;
  onCompleteDrawing?: () => void;
  onDrawingStageChange?: (stage: number) => void;
  onScaleLayoutChange?: () => void;
  onRequestModifyLine?: (req: ChartLineModifyRequest) => void;
  onDragPricePreview?: (
    preview: { pillKey: string; price: number } | null,
  ) => void;
  onAddPaperOrder: (o: PaperOrderPreview) => void;
  onSelectEventPin?: (pin: ChartEventPin) => void;
  onCanvasContextMenu?: (ctx: {
    clientX: number;
    clientY: number;
    price: number | null;
    time: number | null;
  }) => void;
  onHoverPriceY?: (info: { price: number; y: number } | null) => void;
  aiRange?: ChartAiRangeSelection | null;
  onChangeAiRange?: (next: ChartAiRangeSelection | null) => void;
  onHoverTradeBadge?: (
    info: { badge: ClosedTradeBadge; x: number; y: number } | null,
  ) => void;
}) {
  const hostRef = useRef<HTMLDivElement>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleSeriesRef = useRef<ISeriesApi<
    "Candlestick" | "Bar" | "Line" | "Area"
  > | null>(null);
  const volumeSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const [seriesSwapNonce, setSeriesSwapNonce] = useState(0);
  const seriesStyleRef = useRef<ChartSeriesStyle>(seriesStyle);
  seriesStyleRef.current = seriesStyle;
  const appearanceRef = useRef<ChartAppearanceConfig>(appearance);
  appearanceRef.current = appearance;
  const mountedSeriesStyleRef = useRef<ChartSeriesStyle>(seriesStyle);
  const avwapSeriesRef = useRef<
    {
      drawingId: string;
      series: ISeriesApi<"Line">;
      anchorTime: number;
      state: AnchoredVWAPState;
    }[]
  >([]);
  const lastPriceFormatKeyRef = useRef<string>("");
  const volumeProfileModeRef = useRef<VolumeProfileMode>(volumeProfileMode);
  volumeProfileModeRef.current = volumeProfileMode;
  const lastVpUpdateAtRef = useRef(0);
  const paneMapRef = useRef<Map<string, IPaneApi<Time>>>(new Map());
  const scriptPaneKeysRef = useRef<string[]>([]);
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
      prefix?: string;
      lastTitle: string;
      inlinePillActive?: boolean;
    }[]
  >([]);
  const planGridLaddersRef = useRef<PlanGridLadderOverlay[]>([]);
  const planTwapOverlaysRef = useRef<PlanTwapOverlay[]>([]);
  const draggableLinesRef = useRef<
    {
      line: IPriceLine;
      origPrice: number;
      currentPrice: number;
      title: string;
      pillKey?: string;
      dragLabel?: string;
      kind:
        | "drawing"
        | "venue_order"
        | "trade_plan"
        | "paper_position"
        | "solana_trigger";
      id: string;
      orderId?: string;
      priceMode?: "price" | "mcap";
      supply?: number;
      field?:
        | "entry"
        | "trigger"
        | "stop"
        | "target"
        | "trailingStop"
        | "gridLower"
        | "gridUpper";
      side?: "buy" | "sell";
      quantity: number;
      symbol: string;
      timeInForce?: "Gtc" | "Ioc" | "Alo" | string;
      reduceOnly?: boolean;
      isTrigger?: boolean;
      triggerPrice?: number;
      triggerIsMarket?: boolean;
      tpsl?: "tp" | "sl";
      entryPrice?: number;
      positionSide?: "long" | "short";
      oppositeBoundPrice?: number;
      isLive: boolean;
    }[]
  >([]);
  const activeDragRef = useRef<{
    item: (typeof draggableLinesRef.current)[number];
    pointerId: number;
    grabOffsetY: number;
  } | null>(null);
  const activeHandleDragRef = useRef<{
    orig: ChartDrawing;
    current: ChartDrawing;
    handleIdx: number;
    pointerId: number;
  } | null>(null);
  const activeBodyDragRef = useRef<{
    orig: ChartDrawing;
    current: ChartDrawing;
    anchorTime: number;
    anchorPrice: number;
    moved: boolean;
    pointerId: number;
  } | null>(null);
  const pointerDragCreateRef = useRef<{
    tool: DrawingToolMode;
    p1: DrawingTimePoint;
    startX: number;
    startY: number;
    dragged: boolean;
    pointerId: number;
  } | null>(null);
  const freehandDragRef = useRef<{
    tool: "brush" | "highlighter";
    raw: Array<{ x: number; y: number; time: number; price: number }>;
    pointerId: number;
  } | null>(null);
  const zoomBoxDragRef = useRef<{
    startX: number;
    startY: number;
    curX: number;
    curY: number;
    pointerId: number;
  } | null>(null);
  const zoomBoxRef = useRef<{
    x1: number;
    y1: number;
    x2: number;
    y2: number;
  } | null>(null);
  const aiRangeRef = useRef<ChartAiRangeSelection | null>(aiRange ?? null);
  aiRangeRef.current = aiRange ?? null;
  const aiRangeDragRef = useRef<{
    mode: "start" | "end" | "move";
    anchorTime: number;
    origStart: number;
    origEnd: number;
    pointerId: number;
  } | null>(null);
  const closedTradeBadgesRef = useRef<ClosedTradeBadge[]>([]);
  const hoveredBadgeIdRef = useRef<string | null>(null);
  const pendingPointsRef = useRef<DrawingTimePoint[]>([]);
  const ghostDraftRef = useRef<{
    kind: DrawingToolMode;
    p1: DrawingTimePoint;
    p2: DrawingTimePoint;
    p3?: DrawingTimePoint;
    points?: DrawingTimePoint[];
  } | null>(null);
  const pendingChannelRef = useRef<{
    p1: DrawingTimePoint;
    p2: DrawingTimePoint;
  } | null>(null);
  const measureDragRef = useRef<{
    p1: DrawingTimePoint;
    startX: number;
    startY: number;
    dragged: boolean;
    pointerId: number;
  } | null>(null);
  const suppressNextClickRef = useRef(false);
  const pointerDownPosRef = useRef<{ x: number; y: number } | null>(null);
  const trendSeriesRef = useRef<ISeriesApi<"Line">[]>([]);
  const scriptSeriesRef = useRef<ISeriesApi<"Line" | "Histogram">[]>([]);
  const compareSeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const markersPluginRef = useRef<ISeriesMarkersPluginApi<Time> | null>(null);
  const heatmapPrimitiveRef = useRef<HeatmapPrimitive | null>(null);
  const tpoPrimitiveRef = useRef<TPOProfilePrimitive | null>(null);
  const liqPrimitiveRef = useRef<LiquidationOverlayPrimitive | null>(null);
  const gexPrimitiveRef = useRef<OptionsGexPrimitive | null>(null);
  const volumeProfilePrimitiveRef = useRef<VolumeProfilePrimitive | null>(null);
  const smcPrimitiveRef = useRef<MarketStructurePrimitive | null>(null);
  const footprintPrimitiveRef = useRef<FootprintOverlayPrimitive | null>(null);
  const drawingsOverlayRef = useRef<ChartDrawingsOverlayPrimitive | null>(null);
  const marketLayerRef = useRef(marketLayer);
  marketLayerRef.current = marketLayer;
  useEffect(() => {
    drawingsOverlayRef.current?.setMarketLayer(marketLayer);
  }, [marketLayer]);
  const compositeCvdSeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const compositeSpotCvdSeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const compositeDeltaSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const oiSeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const oiDeltaSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const fundingSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const basisSeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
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
  const effectiveMagnetMode: MagnetMode =
    magnetMode ?? (magnet ? "strong" : "off");
  const magnetModeRef = useRef<MagnetMode>(effectiveMagnetMode);
  magnetModeRef.current = effectiveMagnetMode;
  const cursorStyleRef = useRef<ChartCursorStyle>(cursorStyle);
  cursorStyleRef.current = cursorStyle;
  const activeStampRef = useRef<TradingStampId>(activeStamp);
  activeStampRef.current = activeStamp;
  const drawingsLockedRef = useRef(drawingsLocked);
  drawingsLockedRef.current = drawingsLocked;
  const stayInDrawingModeRef = useRef(stayInDrawingMode);
  stayInDrawingModeRef.current = stayInDrawingMode;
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
    onDeleteDrawing,
    onUpdateDrawing,
    onUpdateDrawingFull,
    onSelectDrawing,
    onMeasureChange,
    onCompleteDrawing,
    onDrawingStageChange,
    onScaleLayoutChange,
    onRequestModifyLine,
    onDragPricePreview,
    onAddPaperOrder,
    onSelectEventPin,
    onCanvasContextMenu,
    onHoverPriceY,
    onChangeAiRange,
    onHoverTradeBadge,
  });
  callbacksRef.current = {
    onReadyHandle,
    onCrosshairMove,
    onClickPrice,
    onLoadMoreHistory,
    onAddDrawing,
    onDeleteDrawing,
    onUpdateDrawing,
    onUpdateDrawingFull,
    onSelectDrawing,
    onMeasureChange,
    onCompleteDrawing,
    onDrawingStageChange,
    onScaleLayoutChange,
    onRequestModifyLine,
    onDragPricePreview,
    onAddPaperOrder,
    onSelectEventPin,
    onCanvasContextMenu,
    onHoverPriceY,
    onChangeAiRange,
    onHoverTradeBadge,
  };

  useEffect(() => {
    pendingAnchorRef.current = null;
    pendingChannelRef.current = null;
    pendingPointsRef.current = [];
    pointerDragCreateRef.current = null;
    freehandDragRef.current = null;
    zoomBoxDragRef.current = null;
    zoomBoxRef.current = null;
    measureDragRef.current = null;
    ghostDraftRef.current = null;
    measureAnchorRef.current = null;
    callbacksRef.current.onDrawingStageChange?.(0);
    if (tool !== "measure" && measureBoxRef.current) {
      measureBoxRef.current = null;
      callbacksRef.current.onMeasureChange?.(null);
    }
    const ch = chartRef.current;
    const hostEl = hostRef.current;
    const drawingActive =
      tool !== "none" &&
      (!drawingsLocked || tool === "measure" || tool === "zoom_box");
    if (ch) {
      ch.applyOptions(
        drawingActive
          ? {
              handleScroll: {
                mouseWheel: true,
                pressedMouseMove: false,
                horzTouchDrag: false,
                vertTouchDrag: false,
              },
              handleScale: {
                mouseWheel: true,
                pinch: true,
                axisPressedMouseMove: false,
              },
            }
          : { handleScroll: true, handleScale: true },
      );
    }
    if (hostEl) {
      if (tool === "zoom_box") {
        hostEl.style.cursor = "zoom-in";
      } else if (tool === "eraser") {
        hostEl.style.cursor = "not-allowed";
      } else if (drawingActive) {
        hostEl.style.cursor = "crosshair";
      } else if (cursorStyle === "arrow") {
        hostEl.style.cursor = "default";
      } else if (cursorStyle === "dot") {
        hostEl.style.cursor = "cell";
      } else {
        hostEl.style.cursor = "";
      }
    }
    drawingsOverlayRef.current?.setState({
      drawings: drawingsRef.current,
      selectedId: selectedDrawingIdRef.current ?? null,
      ghostDraft: null,
      measureBox: measureBoxRef.current,
      zoomBox: null,
      aiRange: aiRangeRef.current,
      closedTradeBadges: closedTradeBadgesRef.current,
      hoveredBadgeId: hoveredBadgeIdRef.current,
      candles: candlesRef.current,
      formatPrice: (p) =>
        priceModeRef.current === "mcap"
          ? formatCompactMarketCap(p)
          : formatMarketPrice(p),
      taskOverlays: taskOverlaysRef.current,
    });
  }, [tool, drawingsLocked, cursorStyle]);

  useEffect(() => {
    drawingsOverlayRef.current?.setState({
      drawings: drawingsRef.current,
      selectedId: selectedDrawingIdRef.current ?? null,
      ghostDraft: ghostDraftRef.current,
      measureBox: measureBoxRef.current,
      zoomBox: zoomBoxRef.current,
      aiRange: aiRange ?? null,
      closedTradeBadges: closedTradeBadgesRef.current,
      hoveredBadgeId: hoveredBadgeIdRef.current,
      candles: candlesRef.current,
      formatPrice: (p) =>
        priceModeRef.current === "mcap"
          ? formatCompactMarketCap(p)
          : formatMarketPrice(p),
      taskOverlays: taskOverlaysRef.current,
      planGridLadders: planGridLaddersRef.current,
      planTwapOverlays: planTwapOverlaysRef.current,
      showEventBreaks: appearanceRef.current.events.showEventBreaks,
      sessionBreaks: {
        enabled: appearanceRef.current.scales.showSessionBreaks,
        color: appearanceRef.current.scales.sessionBreakColor,
        style: appearanceRef.current.scales.sessionBreakStyle,
      },
    });
    if (aiRange) {
      callbacksRef.current.onScaleLayoutChange?.();
    }
  }, [aiRange]);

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
        rightOffset: marketLayerRef.current ? 18 : 8,
      },
      crosshair: {
        vertLine: { color: p.chartCross, style: LineStyle.Dashed },
        horzLine: { color: p.chartCross, style: LineStyle.Dashed },
      },
    });

    const cSeries = createMainSeries(
      chart,
      seriesStyleRef.current,
      p,
      appearanceRef.current,
    );
    applyChartAppearanceOptions(
      chart,
      cSeries,
      seriesStyleRef.current,
      p,
      appearanceRef.current,
    );
    mountedSeriesStyleRef.current = seriesStyleRef.current;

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
    drawingsOverlay.setMarketLayer(marketLayerRef.current);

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
        draggingDrawingId:
          activeHandleDragRef.current?.orig.id ??
          activeBodyDragRef.current?.orig.id ??
          null,
        ghostDraft: ghostDraftRef.current,
        measureBox: measureBoxRef.current,
        zoomBox: zoomBoxRef.current,
        aiRange: aiRangeRef.current,
        closedTradeBadges: closedTradeBadgesRef.current,
        hoveredBadgeId: hoveredBadgeIdRef.current,
        candles: candlesRef.current,
        formatPrice: (pr) =>
          priceModeRef.current === "mcap"
            ? formatCompactMarketCap(pr)
            : formatMarketPrice(pr),
        taskOverlays: taskOverlaysRef.current,
        planGridLadders: planGridLaddersRef.current,
        planTwapOverlays: planTwapOverlaysRef.current,
        showEventBreaks: appearanceRef.current.events.showEventBreaks,
        sessionBreaks: {
          enabled: appearanceRef.current.scales.showSessionBreaks,
          color: appearanceRef.current.scales.sessionBreakColor,
          style: appearanceRef.current.scales.sessionBreakStyle,
        },
      });
    };

    const applyTheme = () => {
      const next = resolveThemePalette();
      paletteRef.current = next;
      applyChartAppearanceOptions(
        chart,
        candleSeriesRef.current,
        seriesStyleRef.current,
        next,
        appearanceRef.current,
      );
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
      callbacksRef.current.onScaleLayoutChange?.();
    });
    ro.observe(el);

    chart.subscribeCrosshairMove((param) => {
      if (suppressEmitRef.current) return;
      const t = typeof param.time === "number" ? param.time : null;
      const liveSer = candleSeriesRef.current;
      const rawPoint =
        param.point && liveSer
          ? liveSer.coordinateToPrice(param.point.y)
          : null;
      const pt: CrosshairSyncPoint = {
        sourceId: tileId,
        time: t,
        price: typeof rawPoint === "number" ? rawPoint : null,
      };
      if (syncEnabledRef.current) {
        crosshairBus?.publish(pt);
      }
      if (
        param.point &&
        typeof rawPoint === "number" &&
        Number.isFinite(rawPoint) &&
        rawPoint > 0
      ) {
        callbacksRef.current.onHoverPriceY?.({
          price: rawPoint,
          y: param.point.y,
        });
      } else {
        callbacksRef.current.onHoverPriceY?.(null);
      }
      callbacksRef.current.onCrosshairMove?.(pt);
    });

    chart.subscribeClick((param) => {
      const activeTool = toolRef.current;
      if (
        activeTool === "none" &&
        param.point &&
        !param.sourceEvent?.shiftKey &&
        drawingsOverlay.clickMarketLabel(param.point.x, param.point.y)
      )
        return;
      if (activeTool === "none") {
        if (
          param.point &&
          param.sourceEvent?.shiftKey &&
          callbacksRef.current.onClickPrice
        ) {
          const liveSer = candleSeriesRef.current;
          const rawPrice = liveSer
            ? liveSer.coordinateToPrice(param.point.y)
            : null;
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
      callbacksRef.current.onScaleLayoutChange?.();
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
      const ser = candleSeriesRef.current;
      if (!ser) return null;
      const raw = ser.coordinateToPrice(localY);
      if (typeof raw !== "number" || !Number.isFinite(raw) || raw <= 0) {
        return null;
      }
      const mode = magnetModeRef.current;
      let snappedRaw: number = raw;
      if (mode === "strong") {
        snappedRaw = snapPriceToCandleOHLC(candlesRef.current, timeSec, raw);
      } else if (mode === "weak") {
        const candidate = snapPriceToCandleOHLC(
          candlesRef.current,
          timeSec,
          raw,
        );
        const cy = ser.priceToCoordinate(candidate);
        if (typeof cy === "number" && Math.abs(cy - localY) <= 14) {
          snappedRaw = candidate;
        }
      }
      const { precision } = pricePrecisionFor(snappedRaw);
      return Number(snappedRaw.toFixed(precision));
    };

    const findHitDraggableLine = (y: number) => {
      const ser = candleSeriesRef.current;
      const candidates = draggableLinesRef.current;
      if (!ser || !candidates.length) return null;
      let best: (typeof candidates)[number] | null = null;
      let bestDist = Infinity;
      for (const item of candidates) {
        if (item.kind === "drawing" && drawingsLockedRef.current) continue;
        const coord = ser.priceToCoordinate(item.currentPrice);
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
    ): { drawing: ChartDrawing; handleIdx: number } | null => {
      const ser = candleSeriesRef.current;
      if (!ser || drawingsLockedRef.current) return null;
      const selId = selectedDrawingIdRef.current;
      if (!selId) return null;
      const sel = drawingsRef.current.find((d) => d.id === selId);
      if (!sel) return null;
      if (sel.kind === "brush" || sel.kind === "highlighter") return null;
      const ts = chart.timeScale();
      const pts = getDrawingPoints(sel);
      let best: { drawing: ChartDrawing; handleIdx: number } | null = null;
      let bestDist = 11;
      for (let i = 0; i < pts.length; i++) {
        const pt = pts[i];
        const hx = projectTimeToX(ts, candlesRef.current, pt.time);
        const hy = ser.priceToCoordinate(pt.price);
        if (hx === null || hy === null) continue;
        const dist = Math.hypot(Number(hx) - x, Number(hy) - y);
        if (dist <= bestDist) {
          bestDist = dist;
          best = { drawing: sel, handleIdx: i };
        }
      }
      return best;
    };

    const pointToSegDist = (
      px: number,
      py: number,
      x1: number,
      y1: number,
      x2: number,
      y2: number,
    ) => {
      const dx = x2 - x1;
      const dy = y2 - y1;
      const lenSq = dx * dx + dy * dy;
      if (lenSq <= 1) return Math.hypot(px - x1, py - y1);
      const tProj = Math.max(
        0,
        Math.min(1, ((px - x1) * dx + (py - y1) * dy) / lenSq),
      );
      return Math.hypot(px - (x1 + tProj * dx), py - (y1 + tProj * dy));
    };

    const findHitDrawingForSelect = (x: number, y: number): string | null => {
      const ser = candleSeriesRef.current;
      if (!ser) return null;
      const ts = chart.timeScale();
      for (let i = drawingsRef.current.length - 1; i >= 0; i--) {
        const d = drawingsRef.current[i];
        const pts = getDrawingPoints(d);
        const screenPts: Array<{ x: number; y: number }> = [];
        for (const pt of pts) {
          const hx = projectTimeToX(ts, candlesRef.current, pt.time);
          const hy = ser.priceToCoordinate(pt.price);
          if (hx !== null && hy !== null) {
            const nx = Number(hx);
            const ny = Number(hy);
            screenPts.push({ x: nx, y: ny });
            const dist = Math.hypot(nx - x, ny - y);
            if (dist <= 11) return d.id;
            if (
              d.kind === "text" ||
              d.kind === "price_label" ||
              d.kind === "pin_note"
            ) {
              if (x >= nx - 8 && x <= nx + 160 && Math.abs(y - ny) <= 16) {
                return d.id;
              }
            }
            if (
              (d.kind === "stamp" ||
                d.kind === "arrow_up" ||
                d.kind === "arrow_down") &&
              dist <= 16
            ) {
              return d.id;
            }
          }
        }
        if (d.kind === "hline" || d.kind === "alert_line") {
          const py = ser.priceToCoordinate(d.p1.price);
          if (typeof py === "number" && Math.abs(py - y) <= 7) {
            return d.id;
          }
        }
        if (d.kind === "hray" && screenPts.length >= 1) {
          if (x >= screenPts[0].x - 6 && Math.abs(y - screenPts[0].y) <= 8) {
            return d.id;
          }
        }
        if (d.kind === "vline" && screenPts.length >= 1) {
          if (Math.abs(x - screenPts[0].x) <= 8) {
            return d.id;
          }
        }
        if (d.kind === "crossline" && screenPts.length >= 1) {
          if (
            Math.abs(x - screenPts[0].x) <= 8 ||
            Math.abs(y - screenPts[0].y) <= 8
          ) {
            return d.id;
          }
        }
        if (d.kind === "fib_time" && d.p2) {
          for (const z of computeFibTimeZones(d.p1.time, d.p2.time)) {
            const zx = projectTimeToX(ts, candlesRef.current, z.time);
            if (zx !== null && Math.abs(Number(zx) - x) <= 7) {
              return d.id;
            }
          }
        }
        if (d.kind === "circle" && screenPts.length >= 2) {
          const rad = Math.max(
            4,
            Math.hypot(
              screenPts[1].x - screenPts[0].x,
              screenPts[1].y - screenPts[0].y,
            ),
          );
          const distCenter = Math.hypot(x - screenPts[0].x, y - screenPts[0].y);
          if (
            Math.abs(distCenter - rad) <= 9 ||
            (d.id === selectedDrawingIdRef.current && distCenter <= rad)
          ) {
            return d.id;
          }
        }
        if (d.kind === "ellipse" && screenPts.length >= 2) {
          const cx = (screenPts[0].x + screenPts[1].x) / 2;
          const cy = (screenPts[0].y + screenPts[1].y) / 2;
          const rx = Math.max(4, Math.abs(screenPts[1].x - screenPts[0].x) / 2);
          const ry = Math.max(4, Math.abs(screenPts[1].y - screenPts[0].y) / 2);
          const norm =
            ((x - cx) * (x - cx)) / (rx * rx) +
            ((y - cy) * (y - cy)) / (ry * ry);
          if (
            (norm >= 0.72 && norm <= 1.32) ||
            (d.id === selectedDrawingIdRef.current && norm <= 1.1)
          ) {
            return d.id;
          }
        }
        if (
          (d.kind === "ray" || d.kind === "ext_line") &&
          screenPts.length >= 2
        ) {
          const [a, b] = screenPts;
          const dx = b.x - a.x;
          const dy = b.y - a.y;
          const len = Math.hypot(dx, dy);
          if (len > 1) {
            const proj = ((x - a.x) * dx + (y - a.y) * dy) / len;
            const perp = Math.abs((x - a.x) * dy - (y - a.y) * dx) / len;
            if (perp <= 8 && (d.kind === "ext_line" || proj >= -8)) {
              return d.id;
            }
          }
        }
        if (
          screenPts.length >= 2 &&
          (d.kind === "info_line" ||
            d.kind === "regression" ||
            d.kind === "pitchfork" ||
            d.kind === "fib_ext" ||
            d.kind === "fib_channel" ||
            d.kind === "xabcd" ||
            d.kind === "head_shoulders" ||
            d.kind === "wave_impulse" ||
            d.kind === "wave_correction" ||
            d.kind === "bars_pattern" ||
            d.kind === "brush" ||
            d.kind === "highlighter" ||
            d.kind === "arrow" ||
            d.kind === "rot_rect" ||
            d.kind === "triangle" ||
            d.kind === "path" ||
            d.kind === "callout")
        ) {
          const hitPad = d.kind === "highlighter" ? 13 : 9;
          for (let s = 0; s < screenPts.length - 1; s++) {
            if (
              pointToSegDist(
                x,
                y,
                screenPts[s].x,
                screenPts[s].y,
                screenPts[s + 1].x,
                screenPts[s + 1].y,
              ) <= hitPad
            ) {
              return d.id;
            }
          }
          if (
            d.kind === "triangle" &&
            screenPts.length >= 3 &&
            pointToSegDist(
              x,
              y,
              screenPts[2].x,
              screenPts[2].y,
              screenPts[0].x,
              screenPts[0].y,
            ) <= hitPad
          ) {
            return d.id;
          }
          if (d.kind === "callout" && screenPts.length >= 2) {
            if (
              Math.abs(x - screenPts[1].x) <= 75 &&
              Math.abs(y - screenPts[1].y) <= 18
            ) {
              return d.id;
            }
          }
        }
        if (d.kind === "trendline" && d.p2) {
          const x1 = projectTimeToX(ts, candlesRef.current, d.p1.time);
          const y1 = ser.priceToCoordinate(d.p1.price);
          const x2 = projectTimeToX(ts, candlesRef.current, d.p2.time);
          const y2 = ser.priceToCoordinate(d.p2.price);
          if (x1 !== null && y1 !== null && x2 !== null && y2 !== null) {
            if (
              pointToSegDist(
                x,
                y,
                Number(x1),
                Number(y1),
                Number(x2),
                Number(y2),
              ) <= 8
            ) {
              return d.id;
            }
          }
        }
        if ((d.kind === "rect" || d.kind === "frvp") && d.p2) {
          const x1 = projectTimeToX(ts, candlesRef.current, d.p1.time);
          const y1 = ser.priceToCoordinate(d.p1.price);
          const x2 = projectTimeToX(ts, candlesRef.current, d.p2.time);
          const y2 = ser.priceToCoordinate(d.p2.price);
          if (x1 !== null && y1 !== null && x2 !== null && y2 !== null) {
            const rx1 = Math.min(Number(x1), Number(x2));
            const rx2 = Math.max(Number(x1), Number(x2));
            const ry1 = Math.min(Number(y1), Number(y2));
            const ry2 = Math.max(Number(y1), Number(y2));
            const inOuter =
              x >= rx1 - 6 && x <= rx2 + 6 && y >= ry1 - 6 && y <= ry2 + 6;
            if (inOuter) {
              const isSelected = d.id === selectedDrawingIdRef.current;
              const nearEdge =
                Math.abs(x - rx1) <= 7 ||
                Math.abs(x - rx2) <= 7 ||
                Math.abs(y - ry1) <= 7 ||
                Math.abs(y - ry2) <= 7;
              if (isSelected || nearEdge) {
                return d.id;
              }
            }
          }
        }
        if (d.kind === "channel" && d.p2) {
          const geom = computeChannelLines(
            candlesRef.current,
            d.p1,
            d.p2,
            d.p3,
          );
          const x1 = projectTimeToX(ts, candlesRef.current, d.p1.time);
          const y1 = ser.priceToCoordinate(d.p1.price);
          const x2 = projectTimeToX(ts, candlesRef.current, d.p2.time);
          const y2 = ser.priceToCoordinate(d.p2.price);
          if (x1 !== null && y1 !== null && x2 !== null && y2 !== null) {
            if (
              pointToSegDist(
                x,
                y,
                Number(x1),
                Number(y1),
                Number(x2),
                Number(y2),
              ) <= 8
            ) {
              return d.id;
            }
            const y1p = ser.priceToCoordinate(d.p1.price + geom.offset);
            const y2p = ser.priceToCoordinate(d.p2.price + geom.offset);
            if (
              y1p !== null &&
              y2p !== null &&
              pointToSegDist(
                x,
                y,
                Number(x1),
                Number(y1p),
                Number(x2),
                Number(y2p),
              ) <= 8
            ) {
              return d.id;
            }
          }
        }
        if (d.kind === "fib" && d.p2) {
          const x1 = projectTimeToX(ts, candlesRef.current, d.p1.time);
          const x2 = projectTimeToX(ts, candlesRef.current, d.p2.time);
          const inX =
            x1 === null ||
            x2 === null ||
            (x >= Math.min(Number(x1), Number(x2)) - 20 &&
              x <= Math.max(Number(x1), Number(x2)) + 20);
          if (inX) {
            for (const lv of computeFibLevels(d.p1.price, d.p2.price)) {
              const ly = ser.priceToCoordinate(lv.price);
              if (ly !== null && Math.abs(Number(ly) - y) <= 7) {
                return d.id;
              }
            }
          }
        }
        if ((d.kind === "long_rr" || d.kind === "short_rr") && d.p2) {
          const rr = normalizeRiskRewardPoints(
            d.kind === "long_rr" ? "buy" : "sell",
            d.p1,
            d.p2,
            d.p3,
          );
          const x1 = projectTimeToX(ts, candlesRef.current, d.p1.time);
          const x2 = projectTimeToX(ts, candlesRef.current, d.p2.time);
          const yE = ser.priceToCoordinate(rr.entry);
          const yT = ser.priceToCoordinate(rr.target);
          const yS = ser.priceToCoordinate(rr.stop);
          if (x1 !== null && yT !== null && yS !== null) {
            const rawX1 = Number(x1);
            const rawX2 = x2 !== null ? Number(x2) : rawX1 + 88;
            const leftX = Math.min(rawX1, rawX2);
            const rightX = Math.max(Math.max(rawX1, rawX2), leftX + 56);
            const topY = Math.min(Number(yT), Number(yS));
            const botY = Math.max(Number(yT), Number(yS));
            const inOuter =
              x >= leftX - 4 &&
              x <= rightX + 4 &&
              y >= topY - 6 &&
              y <= botY + 6;
            if (inOuter) {
              const isSelected = d.id === selectedDrawingIdRef.current;
              const nearEdge =
                Math.abs(x - leftX) <= 7 ||
                Math.abs(x - rightX) <= 7 ||
                Math.abs(y - topY) <= 7 ||
                Math.abs(y - botY) <= 7 ||
                (yE !== null && Math.abs(y - Number(yE)) <= 7);
              if (isSelected || nearEdge) {
                return d.id;
              }
            }
          }
        }
        if (d.kind === "avwap") {
          const cachedAv = avwapSeriesRef.current.find(
            (av) => av.drawingId === d.id,
          );
          const pts = cachedAv
            ? cachedAv.state.points
            : computeAnchoredVWAP(candlesRef.current, d.p1.time);
          const hoverTime = resolveTimeAtX(x);
          if (pts.length > 0 && hoverTime >= d.p1.time) {
            let bestPt = pts[0];
            let bestDiff = Infinity;
            for (const pt of pts) {
              const df = Math.abs(pt.time - hoverTime);
              if (df < bestDiff) {
                bestDiff = df;
                bestPt = pt;
              }
            }
            const ay = ser.priceToCoordinate(bestPt.value);
            if (ay !== null && Math.abs(Number(ay) - y) <= 9) {
              return d.id;
            }
          }
        }
      }
      return null;
    };

    const isDragPairTool = (k: DrawingToolMode) => {
      const spec = getDrawingToolSpec(k);
      return spec.placement === "two_point" || spec.placement === "three_point";
    };

    const commitPointsDrawing = (
      kind: ChartDrawingKind,
      points: DrawingTimePoint[],
      extra?: { label?: string; meta?: Record<string, unknown> },
    ) => {
      if (points.length === 0) return;
      const id = `draw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
      const p1 = points[0];
      const p2 = points[1];
      const p3 = points[2];
      if ((kind === "long_rr" || kind === "short_rr") && p2) {
        const rr = normalizeRiskRewardPoints(
          kind === "long_rr" ? "buy" : "sell",
          p1,
          p2,
          p3,
        );
        callbacksRef.current.onAddDrawing({
          id,
          kind,
          p1: { time: p1.time, price: rr.entry },
          p2: { time: p2.time, price: rr.stop },
          p3: { time: p2.time, price: rr.target },
          label: kind === "long_rr" ? "LONG R:R" : "SHORT R:R",
        });
      } else {
        const defaultLabel =
          extra?.label ??
          (kind === "frvp"
            ? "FRVP"
            : kind === "callout"
              ? "Callout"
              : kind === "text"
                ? "Note"
                : kind === "pin_note"
                  ? "Pin"
                  : kind === "avwap"
                    ? "AVWAP"
                    : undefined);
        const includePoints =
          points.length > 3 ||
          kind === "brush" ||
          kind === "highlighter" ||
          kind === "path" ||
          kind === "xabcd" ||
          kind === "head_shoulders" ||
          kind === "wave_impulse" ||
          kind === "wave_correction";
        callbacksRef.current.onAddDrawing({
          id,
          kind,
          p1,
          ...(p2 ? { p2 } : {}),
          ...(p3 ? { p3 } : {}),
          ...(includePoints ? { points } : {}),
          ...(extra?.meta ? { meta: extra.meta } : {}),
          ...(defaultLabel ? { label: defaultLabel } : {}),
        });
      }
      pendingAnchorRef.current = null;
      pendingChannelRef.current = null;
      pendingPointsRef.current = [];
      ghostDraftRef.current = null;
      callbacksRef.current.onDrawingStageChange?.(0);
      callbacksRef.current.onSelectDrawing?.(id);
      if (!stayInDrawingModeRef.current) {
        callbacksRef.current.onCompleteDrawing?.();
      }
      pushOverlayState();
    };

    const restoreChartInteractionForTool = () => {
      const tCur = toolRef.current;
      const drawingActive =
        tCur !== "none" &&
        (!drawingsLockedRef.current ||
          tCur === "measure" ||
          tCur === "zoom_box");
      chart.applyOptions(
        drawingActive
          ? {
              handleScroll: {
                mouseWheel: true,
                pressedMouseMove: false,
                horzTouchDrag: false,
                vertTouchDrag: false,
              },
              handleScale: {
                mouseWheel: true,
                pinch: true,
                axisPressedMouseMove: false,
              },
            }
          : { handleScroll: true, handleScale: true },
      );
      if (tCur === "zoom_box") {
        el.style.cursor = "zoom-in";
      } else if (tCur === "eraser") {
        el.style.cursor = "not-allowed";
      } else if (drawingActive) {
        el.style.cursor = "crosshair";
      } else if (cursorStyleRef.current === "arrow") {
        el.style.cursor = "default";
      } else if (cursorStyleRef.current === "dot") {
        el.style.cursor = "cell";
      } else {
        el.style.cursor = "";
      }
    };

    const shiftDrawingBody = (
      orig: ChartDrawing,
      dt: number,
      dp: number,
    ): ChartDrawing =>
      shiftDrawingAllPoints(orig, dt, dp, (nextPrice) => {
        const { precision } = pricePrecisionFor(nextPrice);
        return Number(nextPrice.toFixed(precision));
      });

    const onPointerDown = (e: PointerEvent) => {
      if (e.button === 0) {
        pointerDownPosRef.current = { x: e.clientX, y: e.clientY };
      }
      if (e.button !== 0) return;
      const rect = el.getBoundingClientRect();
      const localX = e.clientX - rect.left;
      const localY = e.clientY - rect.top;

      if (toolRef.current === "none" && aiRangeRef.current) {
        if (!(
          e.target instanceof Element &&
          e.target.closest("button, input, textarea, [data-ai-range-ui]")
        )) {
          const ts = chart.timeScale();
          const curRange = aiRangeRef.current;
          const xStart = projectTimeToX(
            ts,
            candlesRef.current,
            curRange.startTime,
          );
          const xEnd = projectTimeToX(ts, candlesRef.current, curRange.endTime);
          let dragMode: "start" | "end" | "move" | null = null;
          if (xStart !== null && Math.abs(localX - xStart) <= 12) {
            dragMode = "start";
          } else if (xEnd !== null && Math.abs(localX - xEnd) <= 12) {
            dragMode = "end";
          } else if (
            xStart !== null &&
            xEnd !== null &&
            localX > Math.min(xStart, xEnd) + 12 &&
            localX < Math.max(xStart, xEnd) - 12
          ) {
            dragMode = "move";
          }
          if (dragMode) {
            aiRangeDragRef.current = {
              mode: dragMode,
              anchorTime: resolveTimeAtX(localX),
              origStart: curRange.startTime,
              origEnd: curRange.endTime,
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
        }
      }

      if (toolRef.current !== "none") {
        const activeTool = toolRef.current;
        if (
          drawingsLockedRef.current &&
          activeTool !== "measure" &&
          activeTool !== "zoom_box"
        ) {
          return;
        }
        if (e.target instanceof Element && e.target.closest("button, input")) {
          return;
        }
        if (activeTool === "zoom_box") {
          zoomBoxDragRef.current = {
            startX: localX,
            startY: localY,
            curX: localX,
            curY: localY,
            pointerId: e.pointerId,
          };
          zoomBoxRef.current = {
            x1: localX,
            y1: localY,
            x2: localX,
            y2: localY,
          };
          try {
            el.setPointerCapture(e.pointerId);
          } catch {
            /* ignore */
          }
          pushOverlayState();
          return;
        }
        if (activeTool === "brush" || activeTool === "highlighter") {
          const t1 = resolveTimeAtX(localX);
          const p1 = resolvePriceAtY(localY, t1);
          if (p1 !== null) {
            freehandDragRef.current = {
              tool: activeTool,
              raw: [{ x: localX, y: localY, time: t1, price: p1 }],
              pointerId: e.pointerId,
            };
            ghostDraftRef.current = {
              kind: activeTool,
              p1: { time: t1, price: p1 },
              p2: { time: t1, price: p1 },
              points: [{ time: t1, price: p1 }],
            };
            try {
              el.setPointerCapture(e.pointerId);
            } catch {
              /* ignore */
            }
            pushOverlayState();
          }
          return;
        }
        if (activeTool === "measure" && !measureAnchorRef.current) {
          const t1 = resolveTimeAtX(localX);
          const p1 = resolvePriceAtY(localY, t1);
          if (p1 !== null) {
            measureDragRef.current = {
              p1: { time: t1, price: p1 },
              startX: e.clientX,
              startY: e.clientY,
              dragged: false,
              pointerId: e.pointerId,
            };
            try {
              el.setPointerCapture(e.pointerId);
            } catch {
              /* ignore */
            }
          }
          return;
        }
        if (
          isDragPairTool(activeTool) &&
          !pendingAnchorRef.current &&
          !pendingChannelRef.current &&
          pendingPointsRef.current.length === 0
        ) {
          const t1 = resolveTimeAtX(localX);
          const p1 = resolvePriceAtY(localY, t1);
          if (p1 !== null) {
            pointerDragCreateRef.current = {
              tool: activeTool,
              p1: { time: t1, price: p1 },
              startX: e.clientX,
              startY: e.clientY,
              dragged: false,
              pointerId: e.pointerId,
            };
            try {
              el.setPointerCapture(e.pointerId);
            } catch {
              /* ignore */
            }
          }
        }
        return;
      }

      const handleHit = findHitSelectedHandle(localX, localY);
      if (handleHit) {
        activeHandleDragRef.current = {
          orig: handleHit.drawing,
          current: handleHit.drawing,
          handleIdx: handleHit.handleIdx,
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
      if (hit) {
        if (hit.kind === "drawing") {
          callbacksRef.current.onSelectDrawing?.(hit.id);
        }
        const hitLineY = candleSeriesRef.current?.priceToCoordinate(
          hit.currentPrice,
        );
        const grabOffsetY =
          typeof hitLineY === "number" && Number.isFinite(hitLineY)
            ? localY - hitLineY
            : 0;
        activeDragRef.current = {
          item: hit,
          pointerId: e.pointerId,
          grabOffsetY,
        };
        chart.applyOptions({ handleScroll: false, handleScale: false });
        try {
          el.setPointerCapture(e.pointerId);
        } catch {
          /* ignore synthetic pointer events */
        }
        e.preventDefault();
        return;
      }

      if (!drawingsLockedRef.current) {
        const hitDrawId = findHitDrawingForSelect(localX, localY);
        const hitDraw = hitDrawId
          ? drawingsRef.current.find((d) => d.id === hitDrawId)
          : undefined;
        if (
          hitDraw &&
          hitDraw.kind !== "hline" &&
          hitDraw.kind !== "alert_line"
        ) {
          const anchorTime = resolveTimeAtX(localX);
          const anchorPrice = resolvePriceAtY(localY, anchorTime);
          if (anchorPrice !== null) {
            callbacksRef.current.onSelectDrawing?.(hitDraw.id);
            activeBodyDragRef.current = {
              orig: hitDraw,
              current: hitDraw,
              anchorTime,
              anchorPrice,
              moved: false,
              pointerId: e.pointerId,
            };
            chart.applyOptions({ handleScroll: false, handleScale: false });
            try {
              el.setPointerCapture(e.pointerId);
            } catch {
              /* ignore */
            }
            e.preventDefault();
          }
        }
      }
    };

    const onPointerMove = (e: PointerEvent) => {
      const rect = el.getBoundingClientRect();
      const localX = e.clientX - rect.left;
      const localY = e.clientY - rect.top;

      const aiDrag = aiRangeDragRef.current;
      if (aiDrag) {
        const curTime = resolveTimeAtX(localX);
        const list = candlesRef.current;
        const barStep =
          list.length >= 2
            ? Math.max(
                60,
                list[list.length - 1].time - list[list.length - 2].time,
              )
            : 300;
        let nextStart = aiDrag.origStart;
        let nextEnd = aiDrag.origEnd;
        if (aiDrag.mode === "start") {
          nextStart = curTime;
        } else if (aiDrag.mode === "end") {
          nextEnd = curTime;
        } else {
          const dt = curTime - aiDrag.anchorTime;
          nextStart = aiDrag.origStart + dt;
          nextEnd = aiDrag.origEnd + dt;
        }
        if (nextEnd < nextStart) {
          [nextStart, nextEnd] = [nextEnd, nextStart];
        }
        if (nextEnd - nextStart < barStep) {
          nextEnd = nextStart + barStep;
        }
        const nextRange: ChartAiRangeSelection = {
          startTime: nextStart,
          endTime: nextEnd,
        };
        aiRangeRef.current = nextRange;
        pushOverlayState();
        callbacksRef.current.onChangeAiRange?.(nextRange);
        return;
      }

      const zDrag = zoomBoxDragRef.current;
      if (zDrag) {
        zDrag.curX = localX;
        zDrag.curY = localY;
        zoomBoxRef.current = {
          x1: zDrag.startX,
          y1: zDrag.startY,
          x2: localX,
          y2: localY,
        };
        pushOverlayState();
        return;
      }

      const fhDrag = freehandDragRef.current;
      if (fhDrag) {
        const lastRaw = fhDrag.raw[fhDrag.raw.length - 1];
        if (
          !lastRaw ||
          Math.hypot(localX - lastRaw.x, localY - lastRaw.y) >= 3
        ) {
          const mt = resolveTimeAtX(localX);
          const mp = resolvePriceAtY(localY, mt);
          if (mp !== null) {
            fhDrag.raw.push({ x: localX, y: localY, time: mt, price: mp });
            const previewPts = fhDrag.raw.map((r) => ({
              time: r.time,
              price: r.price,
            }));
            ghostDraftRef.current = {
              kind: fhDrag.tool,
              p1: previewPts[0],
              p2: previewPts[previewPts.length - 1],
              points: previewPts,
            };
            pushOverlayState();
          }
        }
        return;
      }

      const measDrag = measureDragRef.current;
      if (measDrag) {
        if (
          measDrag.dragged ||
          Math.hypot(e.clientX - measDrag.startX, e.clientY - measDrag.startY) >
            6
        ) {
          measDrag.dragged = true;
          const moveTime = resolveTimeAtX(localX);
          const movePrice = resolvePriceAtY(localY, moveTime);
          if (movePrice !== null) {
            const p2 = { time: moveTime, price: movePrice };
            measureBoxRef.current = { p1: measDrag.p1, p2 };
            pushOverlayState();
            callbacksRef.current.onMeasureChange?.(
              computeMeasureDelta(candlesRef.current, measDrag.p1, p2),
            );
          }
        }
        return;
      }

      const dragCreate = pointerDragCreateRef.current;
      if (dragCreate) {
        if (
          dragCreate.dragged ||
          Math.hypot(
            e.clientX - dragCreate.startX,
            e.clientY - dragCreate.startY,
          ) > 6
        ) {
          dragCreate.dragged = true;
          const moveTime = resolveTimeAtX(localX);
          const movePrice = resolvePriceAtY(localY, moveTime);
          if (movePrice !== null) {
            ghostDraftRef.current = {
              kind: dragCreate.tool,
              p1: dragCreate.p1,
              p2: { time: moveTime, price: movePrice },
              points: [dragCreate.p1, { time: moveTime, price: movePrice }],
            };
            pushOverlayState();
          }
        }
        return;
      }

      if (pendingPointsRef.current.length > 0 && toolRef.current !== "none") {
        const moveTime = resolveTimeAtX(localX);
        const movePrice = resolvePriceAtY(localY, moveTime);
        if (movePrice !== null) {
          const cur = pendingPointsRef.current;
          const hoverPt = { time: moveTime, price: movePrice };
          const all = [...cur, hoverPt];
          ghostDraftRef.current = {
            kind: toolRef.current,
            p1: all[0],
            p2: all[1] ?? hoverPt,
            p3: all[2],
            points: all,
          };
          pushOverlayState();
        }
        return;
      }

      if (toolRef.current === "channel" && pendingChannelRef.current) {
        const moveTime = resolveTimeAtX(localX);
        const movePrice = resolvePriceAtY(localY, moveTime);
        if (movePrice !== null) {
          ghostDraftRef.current = {
            kind: "channel",
            p1: pendingChannelRef.current.p1,
            p2: pendingChannelRef.current.p2,
            p3: { time: moveTime, price: movePrice },
          };
          pushOverlayState();
        }
        return;
      }

      if (
        toolRef.current !== "none" &&
        pendingAnchorRef.current &&
        isDragPairTool(toolRef.current)
      ) {
        const moveTime = resolveTimeAtX(localX);
        const movePrice = resolvePriceAtY(localY, moveTime);
        if (movePrice !== null) {
          ghostDraftRef.current = {
            kind: toolRef.current,
            p1: pendingAnchorRef.current,
            p2: { time: moveTime, price: movePrice },
            points: [
              pendingAnchorRef.current,
              { time: moveTime, price: movePrice },
            ],
          };
          pushOverlayState();
        }
      }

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
          const updated = setDrawingPointAt(
            handleDrag.orig,
            handleDrag.handleIdx,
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

      const bodyDrag = activeBodyDragRef.current;
      if (bodyDrag) {
        const nextTime = resolveTimeAtX(localX);
        const nextPrice = resolvePriceAtY(localY, nextTime);
        if (nextPrice !== null) {
          const dt = nextTime - bodyDrag.anchorTime;
          const dp = nextPrice - bodyDrag.anchorPrice;
          if (Math.abs(dt) > 0 || Math.abs(dp) > 1e-12) {
            bodyDrag.moved = true;
            const updated = shiftDrawingBody(bodyDrag.orig, dt, dp);
            bodyDrag.current = updated;
            const previewList = drawingsRef.current.map((d) =>
              d.id === updated.id ? updated : d,
            );
            pushOverlayState(previewList, updated.id);
          }
        }
        return;
      }

      const activeDrag = activeDragRef.current;
      if (!activeDrag) {
        if (toolRef.current === "none" && (e.buttons & 1) !== 0) {
          userInteractedRef.current = true;
          callbacksRef.current.onScaleLayoutChange?.();
        }
        let hoveredBadgePos: {
          badge: ClosedTradeBadge;
          x: number;
          y: number;
        } | null = null;
        if (
          toolRef.current === "none" &&
          closedTradeBadgesRef.current.length > 0 &&
          candleSeriesRef.current
        ) {
          const positions = computeClosedTradeBadgeScreenPositions(
            closedTradeBadgesRef.current,
            chart.timeScale(),
            candleSeriesRef.current,
            candlesRef.current,
            rect.height,
          );
          for (let i = positions.length - 1; i >= 0; i--) {
            const pos = positions[i];
            if (Math.hypot(localX - pos.x, localY - pos.y) <= 11) {
              hoveredBadgePos = pos;
              break;
            }
          }
        }
        const nextBadgeId = hoveredBadgePos?.badge.id ?? null;
        if (nextBadgeId !== hoveredBadgeIdRef.current) {
          hoveredBadgeIdRef.current = nextBadgeId;
          pushOverlayState();
          callbacksRef.current.onHoverTradeBadge?.(hoveredBadgePos);
        }

        let aiEdgeHover = false;
        let aiBandHover = false;
        if (toolRef.current === "none" && aiRangeRef.current) {
          const ts = chart.timeScale();
          const xStart = projectTimeToX(
            ts,
            candlesRef.current,
            aiRangeRef.current.startTime,
          );
          const xEnd = projectTimeToX(
            ts,
            candlesRef.current,
            aiRangeRef.current.endTime,
          );
          if (
            (xStart !== null && Math.abs(localX - xStart) <= 12) ||
            (xEnd !== null && Math.abs(localX - xEnd) <= 12)
          ) {
            aiEdgeHover = true;
          } else if (
            xStart !== null &&
            xEnd !== null &&
            localX > Math.min(xStart, xEnd) + 12 &&
            localX < Math.max(xStart, xEnd) - 12
          ) {
            aiBandHover = true;
          }
        }

        if (toolRef.current !== "none" && !drawingsLockedRef.current) {
          el.style.cursor = "crosshair";
        } else if (aiEdgeHover) {
          el.style.cursor = "ew-resize";
        } else if (hoveredBadgePos) {
          el.style.cursor = "pointer";
        } else if (
          toolRef.current === "none" &&
          findHitSelectedHandle(localX, localY)
        ) {
          el.style.cursor = "grab";
        } else if (toolRef.current === "none" && findHitDraggableLine(localY)) {
          el.style.cursor = "ns-resize";
        } else if (aiBandHover) {
          el.style.cursor = "grab";
        } else if (
          el.style.cursor === "ns-resize" ||
          el.style.cursor === "ew-resize" ||
          el.style.cursor === "pointer" ||
          el.style.cursor === "grab" ||
          el.style.cursor === "crosshair"
        ) {
          el.style.cursor = "";
        }
        return;
      }
      const dragTime = resolveTimeAtX(localX);
      const effectiveY = localY - activeDrag.grabOffsetY;
      const snapped = resolvePriceAtY(effectiveY, dragTime);
      if (snapped === null || snapped === activeDrag.item.currentPrice) return;
      activeDrag.item.currentPrice = snapped;
      const item = activeDrag.item;
      if (
        item.tpsl &&
        item.entryPrice &&
        item.entryPrice > 0 &&
        item.quantity > 0 &&
        item.positionSide
      ) {
        const liveTitle = formatDragTpSlTitle({
          kind: item.tpsl,
          dragPrice: snapped,
          entryPrice: item.entryPrice,
          quantity: item.quantity,
          positionSide: item.positionSide,
          oppositeBoundPrice: item.oppositeBoundPrice,
        });
        item.line.applyOptions({ price: snapped, title: liveTitle });
      } else {
        const { precision } = pricePrecisionFor(snapped);
        const dragTitle = item.dragLabel
          ? `${item.dragLabel} · ${snapped.toFixed(precision)}`
          : item.title;
        item.line.applyOptions({ price: snapped, title: dragTitle });
      }
      if (item.pillKey) {
        callbacksRef.current.onDragPricePreview?.({
          pillKey: item.pillKey,
          price: snapped,
        });
      }
    };

    const finishDrag = (commit: boolean, upEvent?: PointerEvent) => {
      const aiDrag = aiRangeDragRef.current;
      if (aiDrag) {
        aiRangeDragRef.current = null;
        try {
          if (el.hasPointerCapture(aiDrag.pointerId)) {
            el.releasePointerCapture(aiDrag.pointerId);
          }
        } catch {
          /* ignore */
        }
        chart.applyOptions({ handleScroll: true, handleScale: true });
        suppressNextClickRef.current = true;
        callbacksRef.current.onScaleLayoutChange?.();
        return;
      }

      const zDrag = zoomBoxDragRef.current;
      if (zDrag) {
        zoomBoxDragRef.current = null;
        zoomBoxRef.current = null;
        try {
          if (el.hasPointerCapture(zDrag.pointerId)) {
            el.releasePointerCapture(zDrag.pointerId);
          }
        } catch {
          /* ignore */
        }
        if (commit && Math.abs(zDrag.curX - zDrag.startX) >= 12) {
          suppressNextClickRef.current = true;
          const t1 = resolveTimeAtX(Math.min(zDrag.startX, zDrag.curX));
          const t2 = resolveTimeAtX(Math.max(zDrag.startX, zDrag.curX));
          if (t2 > t1) {
            userInteractedRef.current = true;
            try {
              chart.timeScale().setVisibleRange({
                from: t1 as UTCTimestamp,
                to: t2 as UTCTimestamp,
              });
            } catch {
              /* ignore invalid zoom bounds */
            }
          }
          callbacksRef.current.onCompleteDrawing?.();
        }
        pushOverlayState();
        return;
      }

      const fhDrag = freehandDragRef.current;
      if (fhDrag) {
        freehandDragRef.current = null;
        try {
          if (el.hasPointerCapture(fhDrag.pointerId)) {
            el.releasePointerCapture(fhDrag.pointerId);
          }
        } catch {
          /* ignore */
        }
        ghostDraftRef.current = null;
        if (commit && fhDrag.raw.length >= 2) {
          suppressNextClickRef.current = true;
          const thinned = thinFreehandPoints(fhDrag.raw, 4, 180);
          if (thinned.length >= 2) {
            commitPointsDrawing(fhDrag.tool, thinned);
            return;
          }
        }
        pushOverlayState();
        return;
      }

      const measDrag = measureDragRef.current;
      if (measDrag) {
        measureDragRef.current = null;
        try {
          if (el.hasPointerCapture(measDrag.pointerId)) {
            el.releasePointerCapture(measDrag.pointerId);
          }
        } catch {
          /* ignore */
        }
        if (commit && measDrag.dragged && upEvent) {
          const rect = el.getBoundingClientRect();
          const t2 = resolveTimeAtX(upEvent.clientX - rect.left);
          const p2 = resolvePriceAtY(upEvent.clientY - rect.top, t2);
          if (p2 !== null) {
            suppressNextClickRef.current = true;
            const endPt = { time: t2, price: p2 };
            measureBoxRef.current = { p1: measDrag.p1, p2: endPt };
            pushOverlayState();
            callbacksRef.current.onMeasureChange?.(
              computeMeasureDelta(candlesRef.current, measDrag.p1, endPt),
            );
          }
        }
        return;
      }

      const dragCreate = pointerDragCreateRef.current;
      if (dragCreate) {
        pointerDragCreateRef.current = null;
        try {
          if (el.hasPointerCapture(dragCreate.pointerId)) {
            el.releasePointerCapture(dragCreate.pointerId);
          }
        } catch {
          /* ignore */
        }
        if (commit && dragCreate.dragged && upEvent) {
          const rect = el.getBoundingClientRect();
          const t2 = resolveTimeAtX(upEvent.clientX - rect.left);
          const p2 = resolvePriceAtY(upEvent.clientY - rect.top, t2);
          if (p2 !== null) {
            suppressNextClickRef.current = true;
            const endPt = { time: t2, price: p2 };
            const spec = getDrawingToolSpec(dragCreate.tool);
            if (spec.placement === "three_point") {
              if (dragCreate.tool === "channel") {
                pendingChannelRef.current = { p1: dragCreate.p1, p2: endPt };
              }
              pendingPointsRef.current = [dragCreate.p1, endPt];
              ghostDraftRef.current = {
                kind: dragCreate.tool,
                p1: dragCreate.p1,
                p2: endPt,
                p3: endPt,
                points: [dragCreate.p1, endPt, endPt],
              };
              callbacksRef.current.onDrawingStageChange?.(2);
              pushOverlayState();
              return;
            }
            ghostDraftRef.current = null;
            pushOverlayState();
            commitPointsDrawing(dragCreate.tool as ChartDrawingKind, [
              dragCreate.p1,
              endPt,
            ]);
            return;
          }
        }
        ghostDraftRef.current = null;
        pushOverlayState();
        return;
      }

      const handleDrag = activeHandleDragRef.current;
      if (handleDrag) {
        activeHandleDragRef.current = null;
        restoreChartInteractionForTool();
        try {
          if (el.hasPointerCapture(handleDrag.pointerId)) {
            el.releasePointerCapture(handleDrag.pointerId);
          }
        } catch {
          /* ignore */
        }
        if (commit && handleDrag.current !== handleDrag.orig) {
          suppressNextClickRef.current = true;
          callbacksRef.current.onUpdateDrawingFull?.(handleDrag.current);
        } else {
          pushOverlayState();
        }
        return;
      }

      const bodyDrag = activeBodyDragRef.current;
      if (bodyDrag) {
        activeBodyDragRef.current = null;
        restoreChartInteractionForTool();
        try {
          if (el.hasPointerCapture(bodyDrag.pointerId)) {
            el.releasePointerCapture(bodyDrag.pointerId);
          }
        } catch {
          /* ignore */
        }
        if (commit && bodyDrag.moved && bodyDrag.current !== bodyDrag.orig) {
          suppressNextClickRef.current = true;
          callbacksRef.current.onUpdateDrawingFull?.(bodyDrag.current);
        } else {
          pushOverlayState();
        }
        return;
      }

      const activeDrag = activeDragRef.current;
      if (!activeDrag) return;
      activeDragRef.current = null;
      detachWindowDragListeners();
      restoreChartInteractionForTool();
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
        item.line.applyOptions({ price: item.origPrice, title: item.title });
        callbacksRef.current.onDragPricePreview?.(null);
        return;
      }
      callbacksRef.current.onDragPricePreview?.(null);
      if (item.kind === "drawing") {
        item.origPrice = item.currentPrice;
        callbacksRef.current.onUpdateDrawing?.(item.id, item.currentPrice);
        return;
      }
      if (callbacksRef.current.onRequestModifyLine) {
        const lineRef = item.line;
        const origPrice = item.origPrice;
        const origTitle = item.title;
        const previewLabel =
          item.tpsl &&
          item.entryPrice &&
          item.entryPrice > 0 &&
          item.quantity > 0 &&
          item.positionSide
            ? formatDragTpSlTitle({
                kind: item.tpsl,
                dragPrice: item.currentPrice,
                entryPrice: item.entryPrice,
                quantity: item.quantity,
                positionSide: item.positionSide,
                oppositeBoundPrice: item.oppositeBoundPrice,
              })
            : undefined;
        callbacksRef.current.onRequestModifyLine({
          kind: item.kind,
          id: item.id,
          orderId: item.orderId,
          pillKey: item.pillKey,
          dragLabel: item.dragLabel,
          field: item.field,
          side: item.side,
          quantity: item.quantity,
          symbol: item.symbol,
          priceMode: item.priceMode,
          supply: item.supply,
          timeInForce: item.timeInForce,
          reduceOnly: item.reduceOnly,
          isTrigger: item.isTrigger,
          triggerPrice: item.isTrigger ? item.currentPrice : undefined,
          triggerIsMarket: item.triggerIsMarket,
          tpsl: item.tpsl,
          oldPrice: origPrice,
          newPrice: item.currentPrice,
          previewLabel,
          isLive: item.isLive,
          revert: () => {
            item.currentPrice = origPrice;
            lineRef.applyOptions({ price: origPrice, title: origTitle });
            callbacksRef.current.onDragPricePreview?.(null);
          },
        });
      }
    };

    const onChartClick = (e: MouseEvent) => {
      if (suppressNextClickRef.current) {
        suppressNextClickRef.current = false;
        return;
      }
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

      if (activeTool === "eraser") {
        if (!drawingsLockedRef.current) {
          const hitId = findHitDrawingForSelect(localX, localY);
          if (hitId) {
            callbacksRef.current.onDeleteDrawing?.(hitId);
          }
        }
        return;
      }

      if (activeTool === "zoom_box") {
        return;
      }

      if (drawingsLockedRef.current && activeTool !== "measure") {
        return;
      }

      const clickTime = resolveTimeAtX(localX);
      const snappedPrice = resolvePriceAtY(localY, clickTime);
      if (snappedPrice === null) return;
      const clickPt: DrawingTimePoint = {
        time: clickTime,
        price: snappedPrice,
      };

      if (activeTool === "measure") {
        if (!measureAnchorRef.current) {
          measureAnchorRef.current = clickPt;
          measureBoxRef.current = { p1: clickPt, p2: clickPt };
          pushOverlayState();
          callbacksRef.current.onMeasureChange?.(
            computeMeasureDelta(candlesRef.current, clickPt, clickPt),
          );
          return;
        }
        const p1 = measureAnchorRef.current;
        measureAnchorRef.current = null;
        measureBoxRef.current = { p1, p2: clickPt };
        pushOverlayState();
        callbacksRef.current.onMeasureChange?.(
          computeMeasureDelta(candlesRef.current, p1, clickPt),
        );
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

      const spec = getDrawingToolSpec(activeTool);

      if (spec.placement === "instant") {
        if (activeTool === "stamp") {
          commitPointsDrawing("stamp", [clickPt], {
            meta: { stamp: activeStampRef.current },
          });
          return;
        }
        if (activeTool === "alert_line") {
          commitPointsDrawing("alert_line", [clickPt], {
            label: `ALERT ${snappedPrice}`,
          });
          return;
        }
        commitPointsDrawing(activeTool as ChartDrawingKind, [clickPt]);
        return;
      }

      if (spec.placement === "two_point") {
        if (!pendingAnchorRef.current) {
          pendingAnchorRef.current = clickPt;
          ghostDraftRef.current = {
            kind: activeTool,
            p1: clickPt,
            p2: clickPt,
            points: [clickPt, clickPt],
          };
          callbacksRef.current.onDrawingStageChange?.(1);
          pushOverlayState();
          return;
        }
        const p1 = pendingAnchorRef.current;
        pendingAnchorRef.current = null;
        commitPointsDrawing(activeTool as ChartDrawingKind, [p1, clickPt]);
        return;
      }

      if (spec.placement === "three_point") {
        const cur = pendingPointsRef.current;
        if (cur.length === 0) {
          pendingPointsRef.current = [clickPt];
          pendingAnchorRef.current = clickPt;
          ghostDraftRef.current = {
            kind: activeTool,
            p1: clickPt,
            p2: clickPt,
            points: [clickPt, clickPt],
          };
          callbacksRef.current.onDrawingStageChange?.(1);
          pushOverlayState();
          return;
        }
        if (cur.length === 1) {
          const next = [cur[0], clickPt];
          pendingPointsRef.current = next;
          pendingAnchorRef.current = null;
          if (activeTool === "channel") {
            pendingChannelRef.current = { p1: cur[0], p2: clickPt };
          }
          ghostDraftRef.current = {
            kind: activeTool,
            p1: cur[0],
            p2: clickPt,
            p3: clickPt,
            points: [cur[0], clickPt, clickPt],
          };
          callbacksRef.current.onDrawingStageChange?.(2);
          pushOverlayState();
          return;
        }
        commitPointsDrawing(activeTool as ChartDrawingKind, [
          cur[0],
          cur[1],
          clickPt,
        ]);
        return;
      }

      if (spec.placement === "multi_click" || spec.placement === "poly_path") {
        const next = [...pendingPointsRef.current, clickPt];
        if (next.length >= spec.maxPoints) {
          commitPointsDrawing(activeTool as ChartDrawingKind, next);
          return;
        }
        pendingPointsRef.current = next;
        ghostDraftRef.current = {
          kind: activeTool,
          p1: next[0],
          p2: next[1] ?? clickPt,
          p3: next[2],
          points: [...next, clickPt],
        };
        callbacksRef.current.onDrawingStageChange?.(next.length);
        pushOverlayState();
      }
    };

    const onDoubleClick = (e: MouseEvent) => {
      const activeTool = toolRef.current;
      const spec = getDrawingToolSpec(activeTool);
      if (
        (spec.placement === "poly_path" || spec.placement === "multi_click") &&
        pendingPointsRef.current.length >= 2
      ) {
        e.preventDefault();
        const pts = [...pendingPointsRef.current];
        commitPointsDrawing(activeTool as ChartDrawingKind, pts);
      }
    };

    const onPointerUp = (e: PointerEvent) => finishDrag(true, e);
    const onPointerCancel = () => finishDrag(false);
    let windowDragAttached = false;
    const onWindowDragMove = (e: PointerEvent) => {
      if (!activeDragRef.current) return;
      if (e.target instanceof Node && el.contains(e.target)) return;
      onPointerMove(e);
    };
    const onWindowDragUp = (e: PointerEvent) => {
      if (!activeDragRef.current) return;
      finishDrag(true, e);
    };
    const onWindowDragCancel = () => {
      if (!activeDragRef.current) return;
      finishDrag(false);
    };
    const attachWindowDragListeners = () => {
      if (windowDragAttached) return;
      windowDragAttached = true;
      window.addEventListener("pointermove", onWindowDragMove);
      window.addEventListener("pointerup", onWindowDragUp);
      window.addEventListener("pointercancel", onWindowDragCancel);
    };
    const detachWindowDragListeners = () => {
      if (!windowDragAttached) return;
      windowDragAttached = false;
      window.removeEventListener("pointermove", onWindowDragMove);
      window.removeEventListener("pointerup", onWindowDragUp);
      window.removeEventListener("pointercancel", onWindowDragCancel);
    };
    const onWheel = () => {
      userInteractedRef.current = true;
      callbacksRef.current.onScaleLayoutChange?.();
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
      const ser = candleSeriesRef.current;
      const rawPx = ser ? ser.coordinateToPrice(localY) : null;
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
    const onPointerLeave = () => {
      if (hoveredBadgeIdRef.current !== null) {
        hoveredBadgeIdRef.current = null;
        pushOverlayState();
        callbacksRef.current.onHoverTradeBadge?.(null);
      }
    };
    el.addEventListener("pointerdown", onPointerDown);
    el.addEventListener("pointermove", onPointerMove);
    el.addEventListener("pointerleave", onPointerLeave);
    el.addEventListener("pointerup", onPointerUp);
    el.addEventListener("pointercancel", onPointerCancel);
    el.addEventListener("click", onChartClick);
    el.addEventListener("dblclick", onDoubleClick);
    el.addEventListener("wheel", onWheel, { passive: true });
    el.addEventListener("touchmove", onTouchMove, { passive: true });
    el.addEventListener("contextmenu", onContextMenu);

    callbacksRef.current.onReadyHandle?.({
      finishPendingDrawing: () => {
        const activeTool = toolRef.current;
        const spec = getDrawingToolSpec(activeTool);
        if (
          (spec.placement === "poly_path" ||
            spec.placement === "multi_click") &&
          pendingPointsRef.current.length >= 2
        ) {
          commitPointsDrawing(activeTool as ChartDrawingKind, [
            ...pendingPointsRef.current,
          ]);
          return true;
        }
        return false;
      },
      cancelPendingDrawing: () => {
        if (
          pendingPointsRef.current.length > 0 ||
          pendingAnchorRef.current ||
          pendingChannelRef.current ||
          ghostDraftRef.current ||
          zoomBoxRef.current
        ) {
          pendingPointsRef.current = [];
          pendingAnchorRef.current = null;
          pendingChannelRef.current = null;
          ghostDraftRef.current = null;
          zoomBoxRef.current = null;
          callbacksRef.current.onDrawingStageChange?.(0);
          pushOverlayState();
          return true;
        }
        return false;
      },
      resetView: () => {
        userInteractedRef.current = false;
        const scaleId =
          appearanceRef.current.scales.placement === "left" ? "left" : "right";
        try {
          chart.priceScale(scaleId).applyOptions({ autoScale: true });
        } catch {}
        chart.timeScale().fitContent();
      },
      takeScreenshot: () => {
        try {
          return chart.takeScreenshot(true, false);
        } catch {
          return null;
        }
      },
      priceToY: (price: number) => {
        const ser = candleSeriesRef.current;
        if (!ser || !Number.isFinite(price)) return null;
        const y = ser.priceToCoordinate(price);
        return typeof y === "number" && Number.isFinite(y) ? y : null;
      },
      timeToX: (timeSec: number) => {
        if (!Number.isFinite(timeSec)) return null;
        return projectTimeToX(chart.timeScale(), candlesRef.current, timeSec);
      },
      startLineDragByKey: (
        pillKey: string,
        clientY: number,
        pointerId: number,
      ) => {
        if (toolRef.current !== "none") return false;
        const hit = draggableLinesRef.current.find(
          (item) => item.pillKey === pillKey,
        );
        if (!hit) return false;
        const rect = el.getBoundingClientRect();
        const hitLineY = candleSeriesRef.current?.priceToCoordinate(
          hit.currentPrice,
        );
        const grabOffsetY =
          typeof hitLineY === "number" && Number.isFinite(hitLineY)
            ? clientY - rect.top - hitLineY
            : 0;
        activeDragRef.current = { item: hit, pointerId, grabOffsetY };
        attachWindowDragListeners();
        chart.applyOptions({ handleScroll: false, handleScale: false });
        try {
          el.setPointerCapture(pointerId);
        } catch {
          /* ignore synthetic pointer events */
        }
        return true;
      },
      setRangeWindow: (spanSec: number) => {
        const list = candlesRef.current;
        if (!list.length) return;
        if (spanSec <= 0) {
          userInteractedRef.current = false;
          chart.timeScale().fitContent();
          return;
        }
        const minBar = list[0].time;
        const maxBar = list[list.length - 1].time;
        const totalSpan = maxBar - minBar;
        if (totalSpan <= spanSec) {
          userInteractedRef.current = false;
          chart.timeScale().fitContent();
          return;
        }
        const fromClamped = Math.max(minBar, maxBar - spanSec);
        if (maxBar > fromClamped) {
          userInteractedRef.current = true;
          try {
            chart.timeScale().setVisibleRange({
              from: fromClamped as UTCTimestamp,
              to: maxBar as UTCTimestamp,
            });
          } catch {
            chart.timeScale().fitContent();
          }
        }
      },
      focusTimeRange: (fromSec: number, toSec: number) => {
        const list = candlesRef.current;
        if (!list.length) return;
        const norm = (ts: number) =>
          ts > 1_000_000_000_000 ? Math.floor(ts / 1000) : Math.floor(ts);
        let a = norm(fromSec);
        let b = norm(toSec || fromSec);
        if (b < a) [a, b] = [b, a];
        const minBar = list[0].time;
        const maxBar = list[list.length - 1].time;
        const barStep =
          list.length > 1
            ? Math.max(
                60,
                list[list.length - 1].time - list[list.length - 2].time,
              )
            : 3600;
        const span = Math.max(b - a, barStep * 20);
        const pad = Math.max(barStep * 10, Math.round(span * 0.25));
        const fromClamped = Math.max(minBar, a - pad);
        const toClamped = Math.min(maxBar, b + pad);
        if (toClamped > fromClamped) {
          userInteractedRef.current = true;
          try {
            chart.timeScale().setVisibleRange({
              from: fromClamped as UTCTimestamp,
              to: toClamped as UTCTimestamp,
            });
          } catch {}
        }
      },
      updateCandle: (c: Candle) => {
        const activeSeries = candleSeriesRef.current;
        if (!activeSeries) return;
        const list = candlesRef.current;
        const pal = paletteRef.current;
        const curStyle = seriesStyleRef.current;
        if (list.length === 0) {
          candlesRef.current = [c];
          const isMcap = priceModeRef.current === "mcap";
          const fmt = pricePrecisionFor(c.close);
          activeSeries.applyOptions({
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
            activeSeries.setData([toMainSeriesPoint(c, curStyle)]);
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
        let evictedTime = -1;
        if (c.time === last.time) {
          list[list.length - 1] = c;
        } else {
          list.push(c);
          if (list.length > 2000) {
            const shifted = list.shift();
            if (shifted) evictedTime = shifted.time;
          }
        }
        const prevClose =
          list.length >= 2 ? list[list.length - 2].close : undefined;
        activeSeries.update(
          toMainSeriesPoint(c, curStyle, prevClose, appearanceRef.current, pal),
        );
        vSeries.update({
          time: c.time as UTCTimestamp,
          value: c.volume,
          color: c.close >= c.open ? pal.cyan : pal.coral,
        });
        for (const hl of hlPosLineRefs.current) {
          if (hl.inlinePillActive) continue;
          const pnl =
            (hl.side === "long"
              ? c.close - hl.entryPrice
              : hl.entryPrice - c.close) * hl.quantity;
          const sign = pnl >= 0 ? "+" : "-";
          const nextTitle = `${hl.prefix ?? ""}${hl.side.toUpperCase()} ${hl.quantity} · ${sign}$${Math.abs(pnl).toFixed(2)}`;
          if (nextTitle !== hl.lastTitle) {
            hl.lastTitle = nextTitle;
            hl.line.applyOptions({ title: nextTitle });
          }
        }
        callbacksRef.current.onScaleLayoutChange?.();
        if (
          volumeProfilePrimitiveRef.current &&
          volumeProfileModeRef.current !== "off" &&
          Date.now() - lastVpUpdateAtRef.current >= 500
        ) {
          lastVpUpdateAtRef.current = Date.now();
          const vpMode = volumeProfileModeRef.current;
          if (vpMode === "session") {
            volumeProfilePrimitiveRef.current.setProfile(
              computeVolumeProfile(list, "session", 36),
            );
          } else {
            const range = chart.timeScale().getVisibleLogicalRange();
            const sliced =
              range && Number.isFinite(range.from) && Number.isFinite(range.to)
                ? list.slice(
                    Math.max(0, Math.floor(range.from)),
                    Math.min(list.length, Math.ceil(range.to) + 1),
                  )
                : list;
            volumeProfilePrimitiveRef.current.setProfile(
              computeVolumeProfile(
                sliced.length > 0 ? sliced : list,
                "visible",
                36,
              ),
            );
          }
        }
        for (const av of avwapSeriesRef.current) {
          let lastPt: { time: number; value: number } | null = null;
          if (evictedTime >= av.anchorTime) {
            av.state = createAnchoredVWAPState(list, av.anchorTime);
            const pts = av.state.points;
            lastPt = pts.length > 0 ? pts[pts.length - 1] : null;
          } else {
            lastPt = stepAnchoredVWAP(av.state, c);
          }
          if (lastPt) {
            try {
              av.series.update({
                time: lastPt.time as UTCTimestamp,
                value: lastPt.value,
              });
            } catch {
              /* ignore out-of-order */
            }
          }
        }
      },
    });

    return () => {
      chart
        .timeScale()
        .unsubscribeVisibleLogicalRangeChange(handleVisibleRange);
      detachWindowDragListeners();
      el.removeEventListener("pointerdown", onPointerDown);
      el.removeEventListener("pointermove", onPointerMove);
      el.removeEventListener("pointerleave", onPointerLeave);
      el.removeEventListener("pointerup", onPointerUp);
      el.removeEventListener("pointercancel", onPointerCancel);
      el.removeEventListener("click", onChartClick);
      el.removeEventListener("dblclick", onDoubleClick);
      el.removeEventListener("wheel", onWheel);
      el.removeEventListener("touchmove", onTouchMove);
      el.removeEventListener("contextmenu", onContextMenu);
      activeDragRef.current = null;
      activeHandleDragRef.current = null;
      pointerDownPosRef.current = null;
      measureAnchorRef.current = null;
      measureBoxRef.current = null;
      callbacksRef.current.onReadyHandle?.(null);
      const liveDetachTarget = candleSeriesRef.current ?? cSeries;
      if (drawingsOverlayRef.current) {
        try {
          liveDetachTarget.detachPrimitive(drawingsOverlayRef.current);
        } catch {
          /* ignore */
        }
        drawingsOverlayRef.current = null;
      }
      if (heatmapPrimitiveRef.current) {
        try {
          liveDetachTarget.detachPrimitive(heatmapPrimitiveRef.current);
        } catch {
          /* ignore */
        }
        heatmapPrimitiveRef.current = null;
      }
      if (tpoPrimitiveRef.current) {
        try {
          liveDetachTarget.detachPrimitive(tpoPrimitiveRef.current);
        } catch {
          /* ignore */
        }
        tpoPrimitiveRef.current = null;
      }
      if (liqPrimitiveRef.current) {
        try {
          liveDetachTarget.detachPrimitive(liqPrimitiveRef.current);
        } catch {
          /* ignore */
        }
        liqPrimitiveRef.current = null;
      }
      if (gexPrimitiveRef.current) {
        try {
          liveDetachTarget.detachPrimitive(gexPrimitiveRef.current);
        } catch {
          /* ignore */
        }
        gexPrimitiveRef.current = null;
      }
      if (volumeProfilePrimitiveRef.current) {
        try {
          liveDetachTarget.detachPrimitive(volumeProfilePrimitiveRef.current);
        } catch {
          /* ignore */
        }
        volumeProfilePrimitiveRef.current = null;
      }
      if (smcPrimitiveRef.current) {
        try {
          liveDetachTarget.detachPrimitive(smcPrimitiveRef.current);
        } catch {
          /* ignore */
        }
        smcPrimitiveRef.current = null;
      }
      if (footprintPrimitiveRef.current) {
        try {
          liveDetachTarget.detachPrimitive(footprintPrimitiveRef.current);
        } catch {
          /* ignore */
        }
        footprintPrimitiveRef.current = null;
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
      oiDeltaSeriesRef.current = null;
      fundingSeriesRef.current = null;
      basisSeriesRef.current = null;
      paneMapRef.current.clear();
      scriptPaneKeysRef.current = [];
      avwapSeriesRef.current = [];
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
    const chart = chartRef.current;
    const oldSeries = candleSeriesRef.current;
    if (!chart || !oldSeries) return;
    if (mountedSeriesStyleRef.current === seriesStyle) return;
    mountedSeriesStyleRef.current = seriesStyle;

    const p = paletteRef.current;
    const activePrims = [
      drawingsOverlayRef.current,
      heatmapPrimitiveRef.current,
      tpoPrimitiveRef.current,
      liqPrimitiveRef.current,
      gexPrimitiveRef.current,
      volumeProfilePrimitiveRef.current,
      smcPrimitiveRef.current,
      footprintPrimitiveRef.current,
    ];
    for (const pr of activePrims) {
      if (pr) {
        try {
          oldSeries.detachPrimitive(pr);
        } catch {
          /* ignore */
        }
      }
    }
    try {
      markersPluginRef.current?.detach();
    } catch {
      /* ignore */
    }
    markersPluginRef.current = null;
    for (const pl of priceLinesRef.current) {
      try {
        oldSeries.removePriceLine(pl);
      } catch {
        /* ignore */
      }
    }
    priceLinesRef.current = [];
    hlPosLineRefs.current = [];
    draggableLinesRef.current = [];

    try {
      chart.removeSeries(oldSeries);
    } catch {
      /* ignore */
    }

    const nextSeries = createMainSeries(
      chart,
      seriesStyle,
      p,
      appearanceRef.current,
    );
    candleSeriesRef.current = nextSeries;
    markersPluginRef.current = createSeriesMarkers(nextSeries, []);
    for (const pr of activePrims) {
      if (pr) {
        try {
          nextSeries.attachPrimitive(pr);
        } catch {
          /* ignore */
        }
      }
    }
    const bars = candlesRef.current;
    lastPriceFormatKeyRef.current = "";
    if (bars.length > 0) {
      const refPrice = bars[bars.length - 1].close;
      const cfgFmt = resolveConfiguredPriceFormat(
        refPrice,
        priceModeRef.current,
        appearanceRef.current.symbol.precision,
      );
      lastPriceFormatKeyRef.current = cfgFmt.key;
      nextSeries.applyOptions({
        priceFormat: cfgFmt.format,
      });
      suppressHistoryLoadRef.current = true;
      try {
        nextSeries.setData(
          bars.map((b, idx) =>
            toMainSeriesPoint(
              b,
              seriesStyle,
              idx > 0 ? bars[idx - 1].close : undefined,
              appearanceRef.current,
              p,
            ),
          ),
        );
      } finally {
        suppressHistoryLoadRef.current = false;
      }
    }
    setSeriesSwapNonce((n) => n + 1);
  }, [seriesStyle]);

  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    const modeNum =
      priceScaleMode === "log"
        ? PriceScaleMode.Logarithmic
        : priceScaleMode === "pct"
          ? PriceScaleMode.Percentage
          : PriceScaleMode.Normal;
    const scaleId = appearance.scales.placement === "left" ? "left" : "right";
    try {
      chart.priceScale(scaleId).applyOptions({
        mode: modeNum,
        invertScale: Boolean(invertScale),
      });
    } catch {
      /* ignore */
    }
  }, [
    priceScaleMode,
    invertScale,
    seriesSwapNonce,
    appearance.scales.placement,
  ]);

  useEffect(() => {
    const chart = chartRef.current;
    const cSeries = candleSeriesRef.current;
    if (!chart) return;
    applyChartAppearanceOptions(
      chart,
      cSeries,
      seriesStyleRef.current,
      paletteRef.current,
      appearance,
    );
    if (cSeries && candlesRef.current.length > 0) {
      const refPrice = candlesRef.current[candlesRef.current.length - 1].close;
      const cfgFmt = resolveConfiguredPriceFormat(
        refPrice,
        priceMode,
        appearance.symbol.precision,
      );
      if (cfgFmt.key !== lastPriceFormatKeyRef.current) {
        lastPriceFormatKeyRef.current = cfgFmt.key;
        cSeries.applyOptions({ priceFormat: cfgFmt.format });
      }
      suppressHistoryLoadRef.current = true;
      try {
        cSeries.setData(
          candlesRef.current.map((c, idx) =>
            toMainSeriesPoint(
              c,
              seriesStyleRef.current,
              idx > 0 ? candlesRef.current[idx - 1].close : undefined,
              appearance,
              paletteRef.current,
            ),
          ),
        );
      } finally {
        suppressHistoryLoadRef.current = false;
      }
    }
  }, [appearance, seriesSwapNonce, priceMode]);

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
    const cfgFmt = resolveConfiguredPriceFormat(
      refPrice,
      priceMode,
      appearanceRef.current.symbol.precision,
    );
    if (cfgFmt.key !== lastPriceFormatKeyRef.current) {
      lastPriceFormatKeyRef.current = cfgFmt.key;
      cSeries.applyOptions({ priceFormat: cfgFmt.format });
    }

    suppressHistoryLoadRef.current = true;
    try {
      cSeries.setData(
        deduped.map((c, idx) =>
          toMainSeriesPoint(
            c,
            seriesStyleRef.current,
            idx > 0 ? deduped[idx - 1].close : undefined,
            appearanceRef.current,
            p,
          ),
        ),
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
    const btTrades = backtestTrades ?? [];
    if (
      !candles.length ||
      (!eventPins.length &&
        !hasSignals &&
        !swapList.length &&
        !btTrades.length &&
        !journalReplayTrade)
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
    if (btTrades.length > 0 && sortedBars.length > 0) {
      for (const tr of btTrades) {
        const isLong = tr.side?.toLowerCase() === "long";
        const eSec =
          tr.entryTime > 1_000_000_000_000
            ? Math.floor(tr.entryTime / 1000)
            : tr.entryTime;
        const xSec =
          tr.exitTime > 1_000_000_000_000
            ? Math.floor(tr.exitTime / 1000)
            : tr.exitTime;
        const eBar = findNearestBarForTime(sortedBars, eSec);
        if (eBar) {
          markers.push({
            time: eBar.time as UTCTimestamp,
            position: isLong ? "belowBar" : "aboveBar",
            shape: isLong ? "arrowUp" : "arrowDown",
            color: isLong ? p.ok : p.danger,
            text: isLong ? "LONG" : "SHORT",
          });
        }
        const xBar = findNearestBarForTime(sortedBars, xSec);
        if (xBar) {
          const pnlLabel = `${tr.pnlPct >= 0 ? "+" : ""}${tr.pnlPct.toFixed(1)}%`;
          markers.push({
            time: xBar.time as UTCTimestamp,
            position: isLong ? "aboveBar" : "belowBar",
            shape: isLong ? "arrowDown" : "arrowUp",
            color: tr.pnlPct >= 0 ? p.ok : p.danger,
            text: pnlLabel,
          });
        }
      }
    }
    if (journalReplayTrade && sortedBars.length > 0) {
      const sideRaw = (journalReplayTrade.side || "").toLowerCase();
      const isLong = sideRaw.includes("buy") || sideRaw.includes("long");
      const normSec = (v: number) =>
        v > 1_000_000_000_000 ? Math.floor(v / 1000) : Math.floor(v);
      const entrySec = normSec(journalReplayTrade.createdAt || 0);
      const exitSec = normSec(
        journalReplayTrade.closedAt || journalReplayTrade.createdAt || 0,
      );
      if (entrySec > 0) {
        const eBar = findNearestBarForTime(sortedBars, entrySec);
        if (eBar) {
          markers.push({
            time: eBar.time as UTCTimestamp,
            position: isLong ? "belowBar" : "aboveBar",
            shape: isLong ? "arrowUp" : "arrowDown",
            color: isLong ? p.cyan : p.coral,
            text: isLong ? "IN LONG" : "IN SHORT",
          });
        }
      }
      if ((journalReplayTrade.exitPrice ?? 0) > 0 && exitSec > 0) {
        const xBar = findNearestBarForTime(sortedBars, exitSec);
        if (xBar) {
          const sign = journalReplayTrade.pnlUsd >= 0 ? "+" : "-";
          markers.push({
            time: xBar.time as UTCTimestamp,
            position: isLong ? "aboveBar" : "belowBar",
            shape: isLong ? "arrowDown" : "arrowUp",
            color: journalReplayTrade.pnlUsd >= 0 ? p.ok : p.danger,
            text: `OUT ${sign}$${Math.abs(journalReplayTrade.pnlUsd).toFixed(0)}`,
          });
        }
      }
    }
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
    const nextClosedBadges: ClosedTradeBadge[] = [];
    if (showClosedTrades && sortedBars.length > 0) {
      const normSec = (v: number) =>
        v > 1_000_000_000_000 ? Math.floor(v / 1000) : Math.floor(v);
      const minBarTime = sortedBars[0].time;
      const maxBarTime = sortedBars[sortedBars.length - 1].time;
      const vLow = venue.trim().toLowerCase();
      for (const f of paperFills) {
        if (nextClosedBadges.length >= 60) break;
        const fv = (f.venue || "").trim().toLowerCase();
        if (fv && fv !== "paper" && fv !== vLow) continue;
        if (!matchInstrumentSymbol(venue, symbol, f.symbol, coinId)) continue;
        const sec = normSec(f.createdAt || 0);
        if (sec < minBarTime - 86400 || sec > maxBarTime + 86400) continue;
        const nearest = findNearestBarForTime(sortedBars, sec);
        if (!nearest) continue;
        const isBuy =
          f.side.toLowerCase() === "buy" || f.side.toLowerCase() === "long";
        const pnl = f.realizedPnlUsd;
        const isClose = Boolean(f.reduceOnly || Math.abs(pnl) >= 0.0001);
        const actionLabel = isClose
          ? isBuy
            ? "Close Short"
            : "Close Long"
          : isBuy
            ? "Open Long"
            : "Open Short";
        nextClosedBadges.push({
          id: `pf-${f.id || sec}-${nextClosedBadges.length}`,
          time: sec,
          barTime: nearest.time,
          price: f.price,
          side: isBuy ? "buy" : "sell",
          actionLabel,
          quantity: f.quantity,
          pnlUsd: Math.abs(pnl) >= 0.01 ? pnl : undefined,
        });
      }
      for (const f of venueFills) {
        if (nextClosedBadges.length >= 60) break;
        if (!matchInstrumentSymbol(venue, symbol, f.coin, coinId)) continue;
        const sec = normSec(f.time || 0);
        if (sec < minBarTime - 86400 || sec > maxBarTime + 86400) continue;
        const nearest = findNearestBarForTime(sortedBars, sec);
        if (!nearest) continue;
        const sideLow = (f.side || "").toLowerCase();
        const isBuy =
          sideLow === "b" || sideLow === "buy" || sideLow === "long";
        const pnl = Number(f.closedPnl);
        const hasPnl = Number.isFinite(pnl) && Math.abs(pnl) >= 0.01;
        const dirText = (f.dir || "").trim();
        const actionLabel =
          dirText ||
          (hasPnl
            ? isBuy
              ? "Close Short"
              : "Close Long"
            : isBuy
              ? "Buy"
              : "Sell");
        const px = Number(f.px);
        const sz = Number(f.sz);
        nextClosedBadges.push({
          id: `vf-${f.hash || f.oid || sec}-${nextClosedBadges.length}`,
          time: sec,
          barTime: nearest.time,
          price: Number.isFinite(px) && px > 0 ? px : nearest.close,
          side: isBuy ? "buy" : "sell",
          actionLabel,
          quantity: Number.isFinite(sz) ? sz : 0,
          pnlUsd: hasPnl ? pnl : undefined,
        });
      }
    }
    closedTradeBadgesRef.current = nextClosedBadges;
    if (
      hoveredBadgeIdRef.current &&
      !nextClosedBadges.some((b) => b.id === hoveredBadgeIdRef.current)
    ) {
      hoveredBadgeIdRef.current = null;
      callbacksRef.current.onHoverTradeBadge?.(null);
    }
    drawingsOverlayRef.current?.setState({
      drawings: drawingsRef.current,
      selectedId: selectedDrawingIdRef.current ?? null,
      ghostDraft: ghostDraftRef.current,
      measureBox: measureBoxRef.current,
      zoomBox: zoomBoxRef.current,
      aiRange: aiRangeRef.current,
      closedTradeBadges: nextClosedBadges,
      hoveredBadgeId: hoveredBadgeIdRef.current,
      candles: candlesRef.current,
      formatPrice: (pr) =>
        priceModeRef.current === "mcap"
          ? formatCompactMarketCap(pr)
          : formatMarketPrice(pr),
      taskOverlays: taskOverlaysRef.current,
      planGridLadders: planGridLaddersRef.current,
      planTwapOverlays: planTwapOverlaysRef.current,
      showEventBreaks: appearanceRef.current.events.showEventBreaks,
      sessionBreaks: {
        enabled: appearanceRef.current.scales.showSessionBreaks,
        color: appearanceRef.current.scales.sessionBreakColor,
        style: appearanceRef.current.scales.sessionBreakStyle,
      },
    });
    markers.sort((a, b) => Number(a.time) - Number(b.time));
    markersPlugin.setMarkers(markers);
  }, [
    candles,
    coinId,
    eventPins,
    paperFills,
    scriptSignals,
    scriptTimes,
    backtestTrades,
    journalReplayTrade,
    showClosedTrades,
    showSwapMarkers,
    solanaMarkers,
    symbol,
    venue,
    venueFills,
    seriesSwapNonce,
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
    const nextPaneKeys = new Set<string>();
    if (candles.length > 0 && scriptPlots?.length) {
      for (const plot of scriptPlots) {
        if (plot.pane && plot.pane !== "overlay") {
          nextPaneKeys.add(`script:${plot.pane}`);
        }
      }
    }
    for (const oldKey of scriptPaneKeysRef.current) {
      if (!nextPaneKeys.has(oldKey)) {
        const pane = paneMapRef.current.get(oldKey);
        paneMapRef.current.delete(oldKey);
        if (pane) {
          try {
            const idx = pane.paneIndex();
            if (idx > 0) chart.removePane(idx);
          } catch {}
        }
      }
    }
    scriptPaneKeysRef.current = [...nextPaneKeys];
    if (!candles.length || !scriptPlots?.length) return;

    const p = paletteRef.current;
    const times =
      scriptTimes && scriptTimes.length > 0
        ? scriptTimes
        : candles.map((c) => c.time);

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

      if (isOsc) {
        const pKey = `script:${plot.pane}`;
        let targetPane = paneMapRef.current.get(pKey);
        const isFreshPane = !targetPane || !chart.panes().includes(targetPane);
        if (isFreshPane) {
          targetPane = chart.addPane();
          targetPane.setStretchFactor(0.22);
          paneMapRef.current.set(pKey, targetPane);
        }
        const isHist =
          plot.tone === "hist" || /hist|macd_hist|delta/i.test(plot.name);
        if (isHist) {
          const hist = targetPane!.addSeries(HistogramSeries, {
            title: plot.name,
            color: plot.color || p.cyan,
            priceLineVisible: false,
            lastValueVisible: false,
          });
          hist.setData(
            deduped.map((pt) => ({
              time: pt.time,
              value: pt.value,
              color: pt.value >= 0 ? plot.color || p.ok : p.danger,
            })),
          );
          if (isFreshPane) {
            hist.createPriceLine({
              price: 0,
              color: p.border,
              lineWidth: 1,
              lineStyle: LineStyle.Dashed,
              axisLabelVisible: false,
              title: "",
            });
          }
          scriptSeriesRef.current.push(hist);
        } else {
          const line = targetPane!.addSeries(LineSeries, {
            title: plot.name,
            color: plot.color || toneToColor(plot.tone, p),
            lineWidth: 2,
            priceLineVisible: false,
            lastValueVisible: true,
          });
          line.setData(deduped);
          if (isFreshPane) {
            const paneLow = `${plot.pane ?? ""} ${plot.name}`.toLowerCase();
            if (paneLow.includes("rsi")) {
              for (const lvl of [30, 70]) {
                line.createPriceLine({
                  price: lvl,
                  color: p.border,
                  lineWidth: 1,
                  lineStyle: LineStyle.Dashed,
                  axisLabelVisible: false,
                  title: String(lvl),
                });
              }
            } else if (paneLow.includes("stoch")) {
              for (const lvl of [20, 80]) {
                line.createPriceLine({
                  price: lvl,
                  color: p.border,
                  lineWidth: 1,
                  lineStyle: LineStyle.Dashed,
                  axisLabelVisible: false,
                  title: String(lvl),
                });
              }
            } else if (
              paneLow.includes("macd") ||
              paneLow.includes("cci") ||
              paneLow.includes("ao") ||
              paneLow.includes("mom")
            ) {
              line.createPriceLine({
                price: 0,
                color: p.border,
                lineWidth: 1,
                lineStyle: LineStyle.Dashed,
                axisLabelVisible: false,
                title: "0",
              });
            }
          }
          scriptSeriesRef.current.push(line);
        }
      } else {
        const line = chart.addSeries(LineSeries, {
          // Mine reserves the edge for A–E. The legend still lists each plot and value.
          title: marketLayerRef.current ? "" : plot.name,
          color: plot.color || toneToColor(plot.tone, p),
          lineWidth: 2,
          priceScaleId: "right",
          priceLineVisible: false,
          lastValueVisible: false,
        });
        line.setData(deduped);
        scriptSeriesRef.current.push(line);
      }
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
    avwapSeriesRef.current = [];

    const p = paletteRef.current;
    const isRefChart = isReferenceOnlyVenue(venue);
    const hlPrefix = isRefChart && showCrossVenueOrders ? "HL " : "";
    const venueBase = venue
      .trim()
      .toLowerCase()
      .replace(/_testnet$/, "");
    const symMatch = (targetSym?: string, targetVenue?: string) => {
      const tv = (targetVenue ?? "")
        .trim()
        .toLowerCase()
        .replace(/_testnet$/, "");
      if (tv && tv !== venueBase) {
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
      if (!targetSym || !symbol) return false;
      return matchInstrumentSymbol(venueBase, symbol, targetSym, coinId);
    };

    for (const d of drawings) {
      const isSelected = d.id === selectedDrawingId;
      const dStyle = getDrawingStyle(d.id);
      const customCol = resolveDrawingSwatchColor(dStyle.color);
      const lw = dStyle.lineWidth ?? (isSelected ? 2 : 1);
      const ls =
        dStyle.lineStyle === "dashed" ? LineStyle.Dashed : LineStyle.Solid;
      if (d.kind === "hline") {
        const title = d.label || "H-LINE";
        const line = cSeries.createPriceLine({
          price: d.p1.price,
          color: customCol ?? p.violet,
          lineWidth: lw,
          lineStyle: ls,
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
        if (!appearance.events.showAlertLines) continue;
        const title = d.label || "ALERT";
        const line = cSeries.createPriceLine({
          price: d.p1.price,
          color: customCol ?? (appearance.events.alertLineColor || p.warn),
          lineWidth: dStyle.lineWidth ?? (isSelected ? 3 : 2),
          lineStyle:
            dStyle.lineStyle === "solid" ? LineStyle.Solid : LineStyle.Dashed,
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
              color: customCol ?? p.muted,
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
          color: customCol ?? p.violet,
          lineWidth: dStyle.lineWidth ?? (isSelected ? 3 : 2),
          lineStyle: ls,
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
            color: customCol ?? p.violet,
            lineWidth: dStyle.lineWidth ?? 2,
            lineStyle: ls,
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
            color: customCol ?? p.cyan,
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
        const avState = createAnchoredVWAPState(candlesRef.current, d.p1.time);
        const pts = avState.points;
        if (pts.length > 0) {
          const line = chart.addSeries(LineSeries, {
            color: customCol ?? p.cyan,
            lineWidth: dStyle.lineWidth ?? 2,
            lineStyle: ls,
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
          avwapSeriesRef.current.push({
            drawingId: d.id,
            series: line,
            anchorTime: d.p1.time,
            state: avState,
          });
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

    if (showOrders) {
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
    }

    for (const pos of paperPositions ?? []) {
      if (
        pos.status !== "open" ||
        pos.quantity <= 0 ||
        !symMatch(pos.symbol, pos.venue)
      )
        continue;
      const isBuy = pos.side === "buy";
      if (showPositions) {
        const paperLine = cSeries.createPriceLine({
          price: pos.entryPrice,
          color: isBuy ? p.ok : p.danger,
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title: "",
        });
        priceLinesRef.current.push(paperLine);
        hlPosLineRefs.current.push({
          line: paperLine,
          side: isBuy ? "long" : "short",
          quantity: pos.quantity,
          entryPrice: pos.entryPrice,
          prefix: "PAPER ",
          lastTitle: "",
          inlinePillActive: true,
        });
        const paperRefPx = pos.markPrice > 0 ? pos.markPrice : pos.entryPrice;
        if (
          pos.liquidationPrice > 0 &&
          (paperRefPx <= 0 || pos.liquidationPrice <= paperRefPx * 5)
        ) {
          priceLinesRef.current.push(
            cSeries.createPriceLine({
              price: pos.liquidationPrice,
              color: p.danger,
              lineWidth: 1,
              lineStyle: LineStyle.Dotted,
              axisLabelVisible: true,
              title: "LIQ",
            }),
          );
        }
      }
      if (showTpSl && (pos.stopPrice ?? 0) > 0) {
        const slLine = cSeries.createPriceLine({
          price: pos.stopPrice!,
          color: p.coral,
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title: "",
        });
        priceLinesRef.current.push(slLine);
        draggableLinesRef.current.push({
          line: slLine,
          origPrice: pos.stopPrice!,
          currentPrice: pos.stopPrice!,
          title: "",
          pillKey: `pp:${pos.id}:sl`,
          dragLabel: "SL",
          kind: "paper_position",
          id: pos.id,
          field: "stop",
          side: pos.side === "buy" ? "buy" : "sell",
          quantity: pos.quantity,
          symbol: pos.symbol,
          tpsl: "sl",
          entryPrice: pos.entryPrice,
          positionSide: pos.side === "buy" ? "long" : "short",
          oppositeBoundPrice:
            (pos.targetPrice ?? 0) > 0 ? pos.targetPrice : undefined,
          isLive: false,
        });
      }
      if (showTpSl && (pos.targetPrice ?? 0) > 0) {
        const tpLine = cSeries.createPriceLine({
          price: pos.targetPrice!,
          color: p.cyan,
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title: "",
        });
        priceLinesRef.current.push(tpLine);
        draggableLinesRef.current.push({
          line: tpLine,
          origPrice: pos.targetPrice!,
          currentPrice: pos.targetPrice!,
          title: "",
          pillKey: `pp:${pos.id}:tp`,
          dragLabel: "TP",
          kind: "paper_position",
          id: pos.id,
          field: "target",
          side: pos.side === "buy" ? "buy" : "sell",
          quantity: pos.quantity,
          symbol: pos.symbol,
          tpsl: "tp",
          entryPrice: pos.entryPrice,
          positionSide: pos.side === "buy" ? "long" : "short",
          oppositeBoundPrice:
            (pos.stopPrice ?? 0) > 0 ? pos.stopPrice : undefined,
          isLive: false,
        });
      }
    }

    if (showPositions) {
      for (const vPos of venuePositions ?? []) {
        const posVenue = (vPos.venue || "hyperliquid").trim().toLowerCase();
        if (vPos.quantity <= 0 || !symMatch(vPos.symbol, posVenue)) continue;
        const isLong = vPos.side.toLowerCase() === "long";
        const upnl = vPos.unrealizedPnl ?? 0;
        const sign = upnl >= 0 ? "+" : "-";
        const entryTitle = `${hlPrefix}${vPos.side.toUpperCase()} ${vPos.quantity} · ${sign}$${Math.abs(upnl).toFixed(2)}`;
        const vCur = venueBase;
        const hasInlinePill = vCur === "hyperliquid" || vCur === "lighter";
        const entryLine = cSeries.createPriceLine({
          price: vPos.entryPrice,
          color: isLong ? p.ok : p.danger,
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title: hasInlinePill ? "" : entryTitle,
        });
        priceLinesRef.current.push(entryLine);
        hlPosLineRefs.current.push({
          line: entryLine,
          side: isLong ? "long" : "short",
          quantity: vPos.quantity,
          entryPrice: vPos.entryPrice,
          prefix: hlPrefix,
          lastTitle: hasInlinePill ? "" : entryTitle,
          inlinePillActive: hasInlinePill,
        });
        const vRefPx =
          (vPos.markPrice ?? 0) > 0 ? vPos.markPrice! : vPos.entryPrice;
        if (
          (vPos.liquidationPrice ?? 0) > 0 &&
          (vRefPx <= 0 || vPos.liquidationPrice! <= vRefPx * 5)
        ) {
          priceLinesRef.current.push(
            cSeries.createPriceLine({
              price: vPos.liquidationPrice!,
              color: p.violet,
              lineWidth: 1,
              lineStyle: LineStyle.Dotted,
              axisLabelVisible: true,
              title: `${hlPrefix}LIQ`,
            }),
          );
        }
      }
    }

    const liveVenueOrderIds = new Set<string>();
    for (const vOrd of venueOrders ?? []) {
      const oid = String(vOrd.orderId || "").trim();
      const cid = String(vOrd.clientOrderId || "").trim();
      if (oid) liveVenueOrderIds.add(oid);
      if (cid) liveVenueOrderIds.add(cid);
    }
    const linkedPlanByVenueId = new Map<string, TradeOrderPlan>();
    for (const pl of tradePlans ?? []) {
      if (pl.status !== "active" || pl.simulated) continue;
      const vid = String(pl.venueOrderId || "").trim();
      if (vid && liveVenueOrderIds.has(vid)) {
        linkedPlanByVenueId.set(vid, pl);
      }
    }

    const isTakeProfitOrderType = (otLow: string) =>
      otLow.includes("take profit") ||
      otLow.includes("take-profit") ||
      otLow.includes("take_profit") ||
      otLow === "tp" ||
      otLow.includes(" tp");
    const isStopLossOrderType = (otLow: string) =>
      otLow.includes("stop-loss") ||
      otLow.includes("stop_loss") ||
      otLow.includes("stop loss") ||
      otLow.includes("stop") ||
      otLow === "sl" ||
      otLow.includes(" sl");

    const refLastPx =
      candlesRef.current.length > 0
        ? candlesRef.current[candlesRef.current.length - 1].close
        : 0;
    const matchedRestingVenueOrders = (venueOrders ?? []).filter((vOrd) => {
      const otLow = (vOrd.orderType || "").toLowerCase();
      const isTrigger = Boolean(
        vOrd.isTrigger ||
        vOrd.isPositionTpsl ||
        isTakeProfitOrderType(otLow) ||
        isStopLossOrderType(otLow) ||
        otLow.includes("trigger") ||
        otLow.includes("tpsl"),
      );
      if (isTrigger || !showOrders) return false;
      const ordVenue = (vOrd.venue || "hyperliquid").trim().toLowerCase();
      return vOrd.price > 0 && symMatch(vOrd.symbol, ordVenue);
    });
    const matchedRestingPlans = (tradePlans ?? []).filter(
      (pl) =>
        pl.status === "active" &&
        showOrders &&
        (pl.entryPrice ?? 0) > 0 &&
        symMatch(pl.symbol, pl.venue) &&
        !(
          !pl.simulated &&
          liveVenueOrderIds.has(String(pl.venueOrderId || "").trim())
        ),
    );
    const compactOrdersMode =
      matchedRestingVenueOrders.length + matchedRestingPlans.length >= 4;
    let nearestBidId = "";
    let nearestBidDist = Infinity;
    let nearestAskId = "";
    let nearestAskDist = Infinity;
    if (compactOrdersMode && refLastPx > 0) {
      for (const vOrd of matchedRestingVenueOrders) {
        const dist = Math.abs(vOrd.price - refLastPx);
        const isBuy = vOrd.side.toLowerCase() === "buy";
        if (isBuy && dist < nearestBidDist) {
          nearestBidDist = dist;
          nearestBidId = `vo:${vOrd.orderId}`;
        } else if (!isBuy && dist < nearestAskDist) {
          nearestAskDist = dist;
          nearestAskId = `vo:${vOrd.orderId}`;
        }
      }
      for (const pl of matchedRestingPlans) {
        const dist = Math.abs((pl.entryPrice ?? 0) - refLastPx);
        if (pl.side === "buy" && dist < nearestBidDist) {
          nearestBidDist = dist;
          nearestBidId = `pl:${pl.id}`;
        } else if (pl.side !== "buy" && dist < nearestAskDist) {
          nearestAskDist = dist;
          nearestAskId = `pl:${pl.id}`;
        }
      }
    }

    for (const vOrd of venueOrders ?? []) {
      const otLow = (vOrd.orderType || "").toLowerCase();
      const isTp = isTakeProfitOrderType(otLow);
      const isSl = isStopLossOrderType(otLow);
      const isTrigger = Boolean(
        vOrd.isTrigger ||
        vOrd.isPositionTpsl ||
        isTp ||
        isSl ||
        otLow.includes("trigger") ||
        otLow.includes("tpsl"),
      );
      if (isTrigger && !showTpSl) continue;
      if (!isTrigger && !showOrders) continue;
      const plotPrice =
        isTrigger && vOrd.triggerPrice && vOrd.triggerPrice > 0
          ? vOrd.triggerPrice
          : vOrd.price;
      const ordVenue = (vOrd.venue || "hyperliquid").trim().toLowerCase();
      if (plotPrice <= 0 || !symMatch(vOrd.symbol, ordVenue)) continue;
      const isBuy = vOrd.side.toLowerCase() === "buy";
      const linkedPl =
        linkedPlanByVenueId.get(String(vOrd.orderId || "").trim()) ??
        linkedPlanByVenueId.get(String(vOrd.clientOrderId || "").trim());
      const tag = isTrigger
        ? isTp
          ? "TP"
          : isSl
            ? "SL"
            : "STOP"
        : linkedPl?.strategy === "chase_limit"
          ? "CHASE"
          : linkedPl?.strategy === "iceberg"
            ? "ICEBERG"
            : "LMT";
      const isCompactResting = !isTrigger && compactOrdersMode;
      const key = `vo:${vOrd.orderId}`;
      const showAxisLabel =
        !isCompactResting || key === nearestBidId || key === nearestAskId;
      const lineTitle =
        isRefChart && showCrossVenueOrders
          ? `${hlPrefix}${isBuy ? "BUY" : "SELL"} ${tag} ${vOrd.quantity}`
          : "";
      const line = cSeries.createPriceLine({
        price: plotPrice,
        color: isTrigger ? (isTp ? p.ok : p.coral) : isBuy ? p.ok : p.danger,
        lineWidth: 1,
        lineStyle: isTrigger ? LineStyle.Dotted : LineStyle.Dashed,
        axisLabelVisible: showAxisLabel,
        title: lineTitle,
      });
      priceLinesRef.current.push(line);
      const matchedVenuePos = isTrigger
        ? (venuePositions ?? []).find(
            (vp) =>
              vp.quantity > 0 &&
              symMatch(
                vp.symbol,
                (vp.venue || "hyperliquid").trim().toLowerCase(),
              ),
          )
        : undefined;
      const companionTrigger =
        isTrigger && (isTp || isSl)
          ? (venueOrders ?? []).find((other) => {
              if (other.orderId === vOrd.orderId) return false;
              const otherVenue = (other.venue || "hyperliquid")
                .trim()
                .toLowerCase();
              if (!symMatch(other.symbol, otherVenue)) return false;
              const oLow = (other.orderType || "").toLowerCase();
              const otherIsTp = isTakeProfitOrderType(oLow);
              const otherIsSl = isStopLossOrderType(oLow);
              return isTp ? otherIsSl : otherIsTp;
            })
          : undefined;
      const companionPx = companionTrigger
        ? companionTrigger.triggerPrice && companionTrigger.triggerPrice > 0
          ? companionTrigger.triggerPrice
          : companionTrigger.price
        : undefined;
      draggableLinesRef.current.push({
        line,
        origPrice: plotPrice,
        currentPrice: plotPrice,
        title: lineTitle,
        pillKey: `vo:${vOrd.orderId}`,
        dragLabel: isTrigger
          ? isTp
            ? "TP"
            : isSl
              ? "SL"
              : `STOP ${isBuy ? "L" : "S"}`
          : formatPlanPillLabel(
              linkedPl?.strategy || "limit",
              isBuy,
              venue.trim().toLowerCase() === "solana" ||
                symbol.includes("/") ||
                symbol.startsWith("@"),
            ),
        kind: "venue_order",
        id: vOrd.orderId,
        orderId: vOrd.orderId,
        side: isBuy ? "buy" : "sell",
        quantity: vOrd.quantity,
        symbol: vOrd.symbol,
        timeInForce: vOrd.timeInForce,
        reduceOnly: vOrd.reduceOnly,
        isTrigger,
        triggerPrice: isTrigger ? plotPrice : undefined,
        triggerIsMarket: isTrigger ? otLow.includes("market") : undefined,
        tpsl: isTrigger ? (isTp ? "tp" : isSl ? "sl" : undefined) : undefined,
        entryPrice:
          matchedVenuePos && matchedVenuePos.entryPrice > 0
            ? matchedVenuePos.entryPrice
            : undefined,
        positionSide: matchedVenuePos
          ? matchedVenuePos.side.toLowerCase() === "long"
            ? "long"
            : "short"
          : undefined,
        oppositeBoundPrice:
          companionPx && companionPx > 0 ? companionPx : undefined,
        isLive: true,
      });
    }

    const derivedGrids: PlanGridLadderOverlay[] = [];
    const derivedTwaps: PlanTwapOverlay[] = [];
    const refPxForGrid =
      candlesRef.current.length > 0
        ? candlesRef.current[candlesRef.current.length - 1].close
        : 0;
    const isSpotChart =
      venue.trim().toLowerCase() === "solana" ||
      symbol.includes("/") ||
      symbol.startsWith("@");
    for (const pl of tradePlans ?? []) {
      if (pl.status !== "active" || !symMatch(pl.symbol, pl.venue)) {
        continue;
      }
      if (
        !pl.simulated &&
        liveVenueOrderIds.has(String(pl.venueOrderId || "").trim())
      ) {
        continue;
      }
      const isBuy = pl.side === "buy";
      const strat = (pl.strategy || "limit").trim().toLowerCase();
      const canDragPlan = Boolean(pl.simulated && pl.status === "active");
      const hasGridBounds =
        (strat === "grid" || strat === "scaled") &&
        (pl.gridLower ?? 0) > 0 &&
        (pl.gridUpper ?? 0) > 0;

      if (hasGridBounds && showOrders) {
        const lo = Math.min(pl.gridLower!, pl.gridUpper!);
        const hi = Math.max(pl.gridLower!, pl.gridUpper!);
        const prefix = strat === "grid" ? "GRID" : "SCALE";
        const hiLine = cSeries.createPriceLine({
          price: hi,
          color: p.danger,
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title: "",
        });
        const loLine = cSeries.createPriceLine({
          price: lo,
          color: p.ok,
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title: "",
        });
        priceLinesRef.current.push(hiLine, loLine);
        if (canDragPlan) {
          draggableLinesRef.current.push(
            {
              line: hiLine,
              origPrice: hi,
              currentPrice: hi,
              title: "",
              pillKey: `pl:${pl.id}:gridUpper`,
              dragLabel: `${prefix} HI`,
              kind: "trade_plan",
              id: pl.id,
              field: "gridUpper",
              side: isBuy ? "buy" : "sell",
              quantity: pl.quantity,
              symbol: pl.symbol,
              isLive: false,
            },
            {
              line: loLine,
              origPrice: lo,
              currentPrice: lo,
              title: "",
              pillKey: `pl:${pl.id}:gridLower`,
              dragLabel: `${prefix} LO`,
              kind: "trade_plan",
              id: pl.id,
              field: "gridLower",
              side: isBuy ? "buy" : "sell",
              quantity: pl.quantity,
              symbol: pl.symbol,
              isLive: false,
            },
          );
        }
      } else if (strat === "stop_limit") {
        const entryPx = pl.entryPrice ?? 0;
        const trigPx = pl.triggerPrice ?? 0;
        if (showOrders && entryPx > 0) {
          const line = cSeries.createPriceLine({
            price: entryPx,
            color: isBuy ? p.ok : p.danger,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: "",
          });
          priceLinesRef.current.push(line);
          if (canDragPlan) {
            draggableLinesRef.current.push({
              line,
              origPrice: entryPx,
              currentPrice: entryPx,
              title: "",
              pillKey: `pl:${pl.id}:entry`,
              dragLabel: "STP LMT",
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
        if (
          (showOrders || showTpSl) &&
          trigPx > 0 &&
          Math.abs(trigPx - entryPx) > 1e-9
        ) {
          const trigLine = cSeries.createPriceLine({
            price: trigPx,
            color: isBuy ? p.ok : p.danger,
            lineWidth: 1,
            lineStyle: LineStyle.Dotted,
            axisLabelVisible: true,
            title: "",
          });
          priceLinesRef.current.push(trigLine);
          if (canDragPlan) {
            draggableLinesRef.current.push({
              line: trigLine,
              origPrice: trigPx,
              currentPrice: trigPx,
              title: "",
              pillKey: `pl:${pl.id}:trigger`,
              dragLabel: "TRIG",
              kind: "trade_plan",
              id: pl.id,
              field: "trigger",
              side: isBuy ? "buy" : "sell",
              quantity: pl.quantity,
              symbol: pl.symbol,
              isTrigger: true,
              triggerPrice: trigPx,
              isLive: false,
            });
          }
        }
      } else if (strat === "trailing_pct" || strat === "trailing_atr") {
        if (showTpSl && (pl.trailingStopPrice ?? 0) > 0) {
          const trailLine = cSeries.createPriceLine({
            price: pl.trailingStopPrice!,
            color: p.violet,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: "",
          });
          priceLinesRef.current.push(trailLine);
          if (canDragPlan) {
            draggableLinesRef.current.push({
              line: trailLine,
              origPrice: pl.trailingStopPrice!,
              currentPrice: pl.trailingStopPrice!,
              title: "",
              pillKey: `pl:${pl.id}:trailingStop`,
              dragLabel: "TRAIL",
              kind: "trade_plan",
              id: pl.id,
              field: "trailingStop",
              side: isBuy ? "buy" : "sell",
              quantity: pl.quantity,
              symbol: pl.symbol,
              isLive: false,
            });
          }
        } else if ((showOrders || showTpSl) && (pl.triggerPrice ?? 0) > 0) {
          const trigLine = cSeries.createPriceLine({
            price: pl.triggerPrice!,
            color: isBuy ? p.ok : p.danger,
            lineWidth: 1,
            lineStyle: LineStyle.Dotted,
            axisLabelVisible: true,
            title: "",
          });
          priceLinesRef.current.push(trigLine);
          if (canDragPlan) {
            draggableLinesRef.current.push({
              line: trigLine,
              origPrice: pl.triggerPrice!,
              currentPrice: pl.triggerPrice!,
              title: "",
              pillKey: `pl:${pl.id}:trigger`,
              dragLabel: formatPlanPillLabel(pl.strategy, isBuy, isSpotChart),
              kind: "trade_plan",
              id: pl.id,
              field: "trigger",
              side: isBuy ? "buy" : "sell",
              quantity: pl.quantity,
              symbol: pl.symbol,
              isTrigger: true,
              triggerPrice: pl.triggerPrice!,
              isLive: false,
            });
          }
        }
      } else {
        const primaryPx =
          (pl.entryPrice ?? 0) > 0
            ? pl.entryPrice!
            : (pl.triggerPrice ?? 0) > 0
              ? pl.triggerPrice!
              : 0;
        const isTriggerOnlyPlan =
          !(pl.entryPrice && pl.entryPrice > 0) && (pl.triggerPrice ?? 0) > 0;
        const entryAlreadyFilled =
          !isTriggerOnlyPlan &&
          (pl.filledQty ?? 0) > 0 &&
          (strat === "bracket" || strat === "dca" || strat === "twap");
        if (
          primaryPx > 0 &&
          (isTriggerOnlyPlan ? showOrders || showTpSl : showOrders)
        ) {
          const plKey = `pl:${pl.id}`;
          const showAxisLabel =
            !compactOrdersMode ||
            plKey === nearestBidId ||
            plKey === nearestAskId;
          const line = cSeries.createPriceLine({
            price: primaryPx,
            color: isBuy ? p.ok : p.danger,
            lineWidth: 1,
            lineStyle: isTriggerOnlyPlan ? LineStyle.Dotted : LineStyle.Dashed,
            axisLabelVisible: showAxisLabel,
            title: "",
          });
          priceLinesRef.current.push(line);
          if (canDragPlan && !entryAlreadyFilled) {
            draggableLinesRef.current.push({
              line,
              origPrice: primaryPx,
              currentPrice: primaryPx,
              title: "",
              pillKey: isTriggerOnlyPlan
                ? `pl:${pl.id}:trigger`
                : `pl:${pl.id}:entry`,
              dragLabel: formatPlanPillLabel(pl.strategy, isBuy, isSpotChart),
              kind: "trade_plan",
              id: pl.id,
              field: isTriggerOnlyPlan ? "trigger" : "entry",
              side: isBuy ? "buy" : "sell",
              quantity: pl.quantity,
              symbol: pl.symbol,
              isTrigger: isTriggerOnlyPlan,
              triggerPrice: isTriggerOnlyPlan ? primaryPx : undefined,
              isLive: false,
            });
          }
        }
      }
      if (showTpSl && (pl.stopPrice ?? 0) > 0) {
        const line = cSeries.createPriceLine({
          price: pl.stopPrice!,
          color: p.coral,
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title: "",
        });
        priceLinesRef.current.push(line);
        if (canDragPlan) {
          draggableLinesRef.current.push({
            line,
            origPrice: pl.stopPrice!,
            currentPrice: pl.stopPrice!,
            title: "",
            pillKey: `pl:${pl.id}:sl`,
            dragLabel: "SL",
            kind: "trade_plan",
            id: pl.id,
            field: "stop",
            side: isBuy ? "buy" : "sell",
            quantity: pl.quantity,
            symbol: pl.symbol,
            tpsl: "sl",
            entryPrice: (pl.entryPrice ?? 0) > 0 ? pl.entryPrice : undefined,
            positionSide: isBuy ? "long" : "short",
            oppositeBoundPrice:
              (pl.targetPrice ?? 0) > 0 ? pl.targetPrice : undefined,
            isLive: false,
          });
        }
      }
      if (showTpSl && (pl.targetPrice ?? 0) > 0) {
        const line = cSeries.createPriceLine({
          price: pl.targetPrice!,
          color: p.cyan,
          lineWidth: 1,
          lineStyle: LineStyle.Dashed,
          axisLabelVisible: true,
          title: "",
        });
        priceLinesRef.current.push(line);
        if (canDragPlan) {
          draggableLinesRef.current.push({
            line,
            origPrice: pl.targetPrice!,
            currentPrice: pl.targetPrice!,
            title: "",
            pillKey: `pl:${pl.id}:tp`,
            dragLabel: "TP",
            kind: "trade_plan",
            id: pl.id,
            field: "target",
            side: isBuy ? "buy" : "sell",
            quantity: pl.quantity,
            symbol: pl.symbol,
            tpsl: "tp",
            entryPrice: (pl.entryPrice ?? 0) > 0 ? pl.entryPrice : undefined,
            positionSide: isBuy ? "long" : "short",
            oppositeBoundPrice:
              (pl.stopPrice ?? 0) > 0 ? pl.stopPrice : undefined,
            isLive: false,
          });
        }
      }
      if (showOrders && (pl.gridLower ?? 0) > 0 && (pl.gridUpper ?? 0) > 0) {
        const lo = Math.min(pl.gridLower!, pl.gridUpper!);
        const hi = Math.max(pl.gridLower!, pl.gridUpper!);
        const count = Math.max(2, Math.min(20, Math.round(pl.gridLevels || 6)));
        const mid = refPxForGrid > 0 ? refPxForGrid : (lo + hi) / 2;
        const levels: Array<{ price: number; side: "buy" | "sell" }> = [];
        for (let i = 0; i < count; i += 1) {
          const px = lo + ((hi - lo) * i) / (count - 1);
          levels.push({ price: px, side: px <= mid ? "buy" : "sell" });
        }
        derivedGrids.push({
          id: pl.id,
          label: `GRID ${count}${pl.gridFills ? ` · ${pl.gridFills}f` : ""}`,
          levels,
        });
      }
      if (showOrders && pl.strategy === "twap" && (pl.slices ?? 0) > 0) {
        let createdSec = Math.floor(Date.now() / 1000);
        const rawCreated: unknown = pl.createdAt;
        if (typeof rawCreated === "number" && Number.isFinite(rawCreated)) {
          createdSec =
            rawCreated > 1e12
              ? Math.floor(rawCreated / 1000)
              : Math.floor(rawCreated);
        } else if (typeof rawCreated === "string" && rawCreated.trim()) {
          const parsed = Number(rawCreated);
          if (Number.isFinite(parsed) && parsed > 0) {
            createdSec =
              parsed > 1e12 ? Math.floor(parsed / 1000) : Math.floor(parsed);
          } else {
            const ms = new Date(rawCreated).getTime();
            if (Number.isFinite(ms)) createdSec = Math.floor(ms / 1000);
          }
        }
        derivedTwaps.push({
          id: pl.id,
          symbol: pl.symbol,
          side: isBuy ? "buy" : "sell",
          createdAtSec: Number.isFinite(createdSec)
            ? createdSec
            : Math.floor(Date.now() / 1000),
          intervalSec: Math.max(15, pl.intervalSeconds || 60),
          slices: pl.slices!,
          slicesFilled: pl.slicesFilled ?? 0,
          avgFillPrice: pl.avgFillPrice || pl.entryPrice,
        });
      }
    }
    planGridLaddersRef.current = derivedGrids;
    planTwapOverlaysRef.current = derivedTwaps;

    if (venueBase === "solana") {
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
        const canDragTrig = trig.engine === "local_sovereign";
        const parsedQty = Number(trig.amountHuman);
        const qtyNum =
          Number.isFinite(parsedQty) && parsedQty > 0 ? parsedQty : 0;
        const primaryTarget =
          priceMode === "mcap" && (trig.targetMarketCapUsd ?? 0) > 0
            ? trig.targetMarketCapUsd!
            : (trig.targetPriceUsd ?? 0) > 0
              ? trig.targetPriceUsd! * mcapMult
              : priceMode === "price" &&
                  (trig.targetMarketCapUsd ?? 0) > 0 &&
                  supply > 0
                ? trig.targetMarketCapUsd! / supply
                : 0;
        const primaryMeta = formatSolanaTriggerPillLabel(trig);
        if (showOrders && primaryTarget > 0) {
          const line = cSeries.createPriceLine({
            price: primaryTarget,
            color:
              primaryMeta.tone === "short" || primaryMeta.tone === "sl"
                ? p.danger
                : p.ok,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: "",
          });
          priceLinesRef.current.push(line);
          if (canDragTrig) {
            draggableLinesRef.current.push({
              line,
              origPrice: primaryTarget,
              currentPrice: primaryTarget,
              title: "",
              pillKey: `st:${trig.id}:entry`,
              dragLabel: primaryMeta.label,
              kind: "solana_trigger",
              id: trig.id,
              field: "entry",
              quantity: qtyNum,
              symbol: trig.trackSymbol || symbol,
              priceMode,
              supply,
              isLive: true,
            });
          }
        }
        if (showTpSl && (trig.takeProfitPriceUsd ?? 0) > 0) {
          const tpPx = trig.takeProfitPriceUsd! * mcapMult;
          const tpLine = cSeries.createPriceLine({
            price: tpPx,
            color: p.ok,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: "",
          });
          priceLinesRef.current.push(tpLine);
          if (canDragTrig) {
            draggableLinesRef.current.push({
              line: tpLine,
              origPrice: tpPx,
              currentPrice: tpPx,
              title: "",
              pillKey: `st:${trig.id}:tp`,
              dragLabel: "TP",
              kind: "solana_trigger",
              id: trig.id,
              field: "target",
              quantity: qtyNum,
              symbol: trig.trackSymbol || symbol,
              priceMode,
              supply,
              tpsl: "tp",
              isLive: true,
            });
          }
        }
        if (showTpSl && (trig.stopLossPriceUsd ?? 0) > 0) {
          const slPx = trig.stopLossPriceUsd! * mcapMult;
          const slLine = cSeries.createPriceLine({
            price: slPx,
            color: p.danger,
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: "",
          });
          priceLinesRef.current.push(slLine);
          if (canDragTrig) {
            draggableLinesRef.current.push({
              line: slLine,
              origPrice: slPx,
              currentPrice: slPx,
              title: "",
              pillKey: `st:${trig.id}:sl`,
              dragLabel: "SL",
              kind: "solana_trigger",
              id: trig.id,
              field: "stop",
              quantity: qtyNum,
              symbol: trig.trackSymbol || symbol,
              priceMode,
              supply,
              tpsl: "sl",
              isLive: true,
            });
          }
        }
      }

      if (
        showPositions &&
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
    if (journalReplayTrade) {
      const replayMult =
        venue.trim().toLowerCase() === "solana" &&
        priceMode === "mcap" &&
        supply > 0
          ? supply
          : 1;
      if (journalReplayTrade.entryPrice > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: journalReplayTrade.entryPrice * replayMult,
            color: p.cyan,
            lineWidth: 2,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: `REPLAY IN ${formatMarketPrice(journalReplayTrade.entryPrice)}`,
          }),
        );
      }
      if ((journalReplayTrade.exitPrice ?? 0) > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: (journalReplayTrade.exitPrice ?? 0) * replayMult,
            color: journalReplayTrade.pnlUsd >= 0 ? p.ok : p.danger,
            lineWidth: 2,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            title: `REPLAY OUT ${formatMarketPrice(journalReplayTrade.exitPrice ?? 0)}`,
          }),
        );
      }
      if ((journalReplayTrade.stopPrice ?? 0) > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: (journalReplayTrade.stopPrice ?? 0) * replayMult,
            color: p.danger,
            lineWidth: 1,
            lineStyle: LineStyle.Dotted,
            axisLabelVisible: true,
            title: "REPLAY SL",
          }),
        );
      }
      if ((journalReplayTrade.targetPrice ?? 0) > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: (journalReplayTrade.targetPrice ?? 0) * replayMult,
            color: p.ok,
            lineWidth: 1,
            lineStyle: LineStyle.Dotted,
            axisLabelVisible: true,
            title: "REPLAY TP",
          }),
        );
      }
    }
    if (appearance.scales.showHighLowLines && candles.length > 0) {
      let hi = -Infinity;
      let lo = Infinity;
      for (const c of candles) {
        if (c.high > hi) hi = c.high;
        if (c.low < lo) lo = c.low;
      }
      if (Number.isFinite(hi) && hi > 0) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: hi,
            color: appearance.symbol.bodyUpColor || p.ok,
            lineWidth: 1,
            lineStyle: LineStyle.Dotted,
            axisLabelVisible: true,
            title: "HIGH",
          }),
        );
      }
      if (Number.isFinite(lo) && lo > 0 && lo < hi) {
        priceLinesRef.current.push(
          cSeries.createPriceLine({
            price: lo,
            color: appearance.symbol.bodyDownColor || p.danger,
            lineWidth: 1,
            lineStyle: LineStyle.Dotted,
            axisLabelVisible: true,
            title: "LOW",
          }),
        );
      }
    }
    drawingsOverlayRef.current?.setState({
      drawings,
      selectedId: selectedDrawingId ?? null,
      ghostDraft: ghostDraftRef.current,
      measureBox: measureBoxRef.current,
      zoomBox: zoomBoxRef.current,
      aiRange: aiRangeRef.current,
      closedTradeBadges: closedTradeBadgesRef.current,
      hoveredBadgeId: hoveredBadgeIdRef.current,
      candles: candlesRef.current,
      formatPrice: (pr) =>
        priceMode === "mcap"
          ? formatCompactMarketCap(pr)
          : formatMarketPrice(pr),
      calendarEvents,
      showEventBreaks: appearance.events.showEventBreaks,
      sessionBreaks: {
        enabled: appearance.scales.showSessionBreaks,
        color: appearance.scales.sessionBreakColor,
        style: appearance.scales.sessionBreakStyle,
      },
      estimatedLiqMap,
      taskOverlays,
      planGridLadders: derivedGrids,
      planTwapOverlays: derivedTwaps,
    });
    callbacksRef.current.onScaleLayoutChange?.();
  }, [
    appearance,
    calendarEvents,
    candles,
    coinId,
    paperPositions,
    drawings,
    estimatedLiqMap,
    paperOrders,
    priceMode,
    selectedDrawingId,
    seriesSwapNonce,
    showCrossVenueOrders,
    showOrders,
    showPositions,
    showTpSl,
    solanaMarkers,
    solanaTriggers,
    journalReplayTrade,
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
      heatmapPrimitiveRef.current.setData(
        heatmap,
        candles.map((c) => c.time),
      );
    } else if (heatmapPrimitiveRef.current) {
      try {
        cSeries.detachPrimitive(heatmapPrimitiveRef.current);
      } catch {
        /* ignore */
      }
      heatmapPrimitiveRef.current = null;
    }
  }, [showHeatmap, heatmap, candles, seriesSwapNonce]);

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
      liqPrimitiveRef.current.setEvents(liquidations, candles);
    } else if (liqPrimitiveRef.current) {
      try {
        cSeries.detachPrimitive(liqPrimitiveRef.current);
      } catch {
        /* ignore */
      }
      liqPrimitiveRef.current = null;
    }
  }, [showLiquidations, liquidations, candles]);

  useEffect(() => {
    const cSeries = candleSeriesRef.current;
    if (!cSeries) return;
    const active = showSmcStructure || showFvgZones || showSessionSweeps;
    if (active && candles.length >= 4) {
      if (!smcPrimitiveRef.current) {
        const prim = new MarketStructurePrimitive();
        cSeries.attachPrimitive(prim);
        smcPrimitiveRef.current = prim;
      }
      const snap = computeMarketStructure(candles);
      smcPrimitiveRef.current.setState(snap, candles, {
        showBreaks: showSmcStructure,
        showFvgs: showFvgZones,
        showSessions: showSessionSweeps,
      });
    } else if (smcPrimitiveRef.current) {
      try {
        cSeries.detachPrimitive(smcPrimitiveRef.current);
      } catch {
        /* ignore */
      }
      smcPrimitiveRef.current = null;
    }
  }, [
    showSmcStructure,
    showFvgZones,
    showSessionSweeps,
    candles,
    seriesSwapNonce,
  ]);

  useEffect(() => {
    const cSeries = candleSeriesRef.current;
    if (!cSeries) return;
    if (showOnCandleFootprint && footprintBars.length > 0) {
      if (!footprintPrimitiveRef.current) {
        const prim = new FootprintOverlayPrimitive();
        cSeries.attachPrimitive(prim);
        footprintPrimitiveRef.current = prim;
      }
      footprintPrimitiveRef.current.setBars(footprintBars);
    } else if (footprintPrimitiveRef.current) {
      try {
        cSeries.detachPrimitive(footprintPrimitiveRef.current);
      } catch {
        /* ignore */
      }
      footprintPrimitiveRef.current = null;
    }
  }, [showOnCandleFootprint, footprintBars, seriesSwapNonce]);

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
    const onLayerStyles = () => {
      liqPrimitiveRef.current?.repaint();
      volumeProfilePrimitiveRef.current?.repaint();
      smcPrimitiveRef.current?.repaint();
      footprintPrimitiveRef.current?.repaint();
      gexPrimitiveRef.current?.repaint();
      drawingsOverlayRef.current?.repaint();
    };
    window.addEventListener(LAYER_STYLES_CHANGED_EVENT, onLayerStyles);
    return () => {
      window.removeEventListener(LAYER_STYLES_CHANGED_EVENT, onLayerStyles);
    };
  }, []);

  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    const p = paletteRef.current;

    const removePaneByKey = (
      key: string,
      refs: React.MutableRefObject<ISeriesApi<any> | null>[],
    ) => {
      for (const sRef of refs) {
        if (sRef.current) {
          try {
            chart.removeSeries(sRef.current);
          } catch {
            /* ignore */
          }
          sRef.current = null;
        }
      }
      const pane = paneMapRef.current.get(key);
      paneMapRef.current.delete(key);
      if (pane) {
        try {
          const idx = pane.paneIndex();
          if (idx > 0) chart.removePane(idx);
        } catch {
          /* ignore */
        }
      }
    };

    const hasFlow = showCompositePane && compositeHistory.length > 0;
    const hasOi = showOiFundingPane && compositeHistory.length > 0;

    if (!hasFlow) {
      removePaneByKey("sys:composite", [
        compositeDeltaSeriesRef,
        compositeCvdSeriesRef,
        compositeSpotCvdSeriesRef,
      ]);
    } else {
      const existingFlow = paneMapRef.current.get("sys:composite");
      if (
        !existingFlow ||
        !chart.panes().includes(existingFlow) ||
        !compositeCvdSeriesRef.current
      ) {
        removePaneByKey("sys:composite", [
          compositeDeltaSeriesRef,
          compositeCvdSeriesRef,
          compositeSpotCvdSeriesRef,
        ]);
        const flowPane = chart.addPane();
        flowPane.setStretchFactor(0.28);
        paneMapRef.current.set("sys:composite", flowPane);
        compositeDeltaSeriesRef.current = flowPane.addSeries(HistogramSeries, {
          priceFormat: { type: "volume" },
          priceLineVisible: false,
          lastValueVisible: false,
          title: "Spot−Perp Div",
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
    }

    if (!hasOi) {
      removePaneByKey("sys:oifunding", [
        oiSeriesRef,
        oiDeltaSeriesRef,
        fundingSeriesRef,
        basisSeriesRef,
      ]);
    } else {
      const existingOi = paneMapRef.current.get("sys:oifunding");
      if (
        !existingOi ||
        !chart.panes().includes(existingOi) ||
        !oiSeriesRef.current
      ) {
        removePaneByKey("sys:oifunding", [
          oiSeriesRef,
          oiDeltaSeriesRef,
          fundingSeriesRef,
          basisSeriesRef,
        ]);
        const oiPane = chart.addPane();
        oiPane.setStretchFactor(0.28);
        paneMapRef.current.set("sys:oifunding", oiPane);
        oiSeriesRef.current = oiPane.addSeries(LineSeries, {
          color: p.cyan,
          lineWidth: 2,
          priceFormat: { type: "volume" },
          priceLineVisible: false,
          lastValueVisible: true,
          title: "OI",
        });
        oiDeltaSeriesRef.current = oiPane.addSeries(HistogramSeries, {
          priceScaleId: "oi-delta",
          priceFormat: { type: "volume" },
          priceLineVisible: false,
          lastValueVisible: false,
          title: "ΔOI",
        });
        fundingSeriesRef.current = oiPane.addSeries(HistogramSeries, {
          priceScaleId: "funding",
          priceFormat: { type: "price", precision: 4, minMove: 0.0001 },
          priceLineVisible: false,
          lastValueVisible: true,
          title: "Funding %",
        });
        basisSeriesRef.current = oiPane.addSeries(LineSeries, {
          priceScaleId: "basis",
          color: p.warn,
          lineWidth: 1.5 as unknown as 1 | 2 | 3 | 4,
          lineStyle: LineStyle.Dashed,
          priceFormat: { type: "price", precision: 1, minMove: 0.1 },
          priceLineVisible: false,
          lastValueVisible: false,
          title: "Basis bps",
        });
        try {
          oiPane.priceScale("oi-delta").applyOptions({
            scaleMargins: { top: 0.52, bottom: 0.04 },
          });
          oiPane.priceScale("funding").applyOptions({
            scaleMargins: { top: 0.16, bottom: 0.56 },
          });
          oiPane.priceScale("basis").applyOptions({
            scaleMargins: { top: 0.12, bottom: 0.34 },
          });
        } catch {
          /* ignore */
        }
      }
    }

    if (!hasFlow && !hasOi) return;

    // Snap & clamp compositeHistory timestamps onto visible candle bars so sub-panes
    // align 1-to-1 with candles and never stretch the time axis past the latest bar.
    const sorted = [...compositeHistory].sort((a, b) => a.time - b.time);
    const barTimes = candles.map((c) => c.time);
    const firstBar = barTimes.length > 0 ? barTimes[0] : 0;
    const lastBar = barTimes.length > 0 ? barTimes[barTimes.length - 1] : 0;
    const snapToBar = (rawSec: number): number | null => {
      if (barTimes.length === 0) return rawSec;
      if (rawSec < firstBar) return null;
      if (rawSec >= lastBar) return lastBar;
      let lo = 0;
      let hi = barTimes.length - 1;
      while (lo < hi) {
        const mid = (lo + hi + 1) >> 1;
        if (barTimes[mid] <= rawSec) lo = mid;
        else hi = mid - 1;
      }
      return barTimes[lo];
    };
    const deduped: CompositePoint[] = [];
    for (const pt of sorted) {
      const snappedTime = snapToBar(pt.time);
      if (snappedTime === null) continue;
      const aligned: CompositePoint =
        snappedTime === pt.time ? pt : { ...pt, time: snappedTime };
      if (
        deduped.length > 0 &&
        deduped[deduped.length - 1].time === aligned.time
      ) {
        deduped[deduped.length - 1] = aligned;
      } else {
        deduped.push(aligned);
      }
    }
    if (deduped.length === 0 && sorted.length > 0 && lastBar > 0) {
      deduped.push({ ...sorted[sorted.length - 1], time: lastBar });
    }
    if (hasFlow) {
      const hasDiv = deduped.some(
        (pt) =>
          typeof pt.spotPerpDivergenceUsd === "number" &&
          Math.abs(pt.spotPerpDivergenceUsd) > 0,
      );
      compositeDeltaSeriesRef.current?.setData(
        deduped.map((pt) => {
          const val = hasDiv
            ? (pt.spotPerpDivergenceUsd ??
              (pt.spotCvdUsd ?? 0) - (pt.perpCvdUsd ?? pt.cvdUsd))
            : pt.deltaUsd;
          return {
            time: pt.time as UTCTimestamp,
            value: val,
            color: val >= 0 ? p.ok : p.danger,
          };
        }),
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
      oiDeltaSeriesRef.current?.setData(
        deduped.map((pt) => {
          const d = typeof pt.oiDeltaUsd === "number" ? pt.oiDeltaUsd : 0;
          return {
            time: pt.time as UTCTimestamp,
            value: d,
            color: d >= 0 ? p.ok : p.danger,
          };
        }),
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
      const basisPts = deduped.filter(
        (pt) => typeof pt.basisBps === "number" && Number.isFinite(pt.basisBps),
      );
      const hasMeaningfulBasis =
        basisPts.length >= 2 &&
        basisPts.some((pt) => Math.abs(pt.basisBps ?? 0) > 0.05);
      basisSeriesRef.current?.applyOptions({
        lastValueVisible: hasMeaningfulBasis,
      });
      basisSeriesRef.current?.setData(
        hasMeaningfulBasis
          ? basisPts.map((pt) => ({
              time: pt.time as UTCTimestamp,
              value: pt.basisBps ?? 0,
            }))
          : [],
      );
    }
  }, [showCompositePane, showOiFundingPane, compositeHistory, candles]);

  return <div ref={hostRef} className="trade-chart-host" />;
}
