import {
  AreaSeries,
  BarSeries,
  CandlestickSeries,
  ColorType,
  LineSeries,
  LineStyle,
  type IChartApi,
  type ISeriesApi,
  type Time,
  type UTCTimestamp,
} from "lightweight-charts";

import {
  colorWithOpacity,
  DEFAULT_CHART_APPEARANCE,
  type ChartAppearanceConfig,
  type ChartLineDashStyle,
  type ChartPrecisionMode,
  type ChartTimezoneId,
} from "./chart-appearance";
import {
  formatCompactMarketCap,
  type Candle,
  type ChartSeriesStyle,
} from "../../market-data";

export function pricePrecisionFor(price: number): {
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

export function findNearestBarForTime(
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

export type ChartPalette = {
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

export function resolveThemePalette(): ChartPalette {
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

export function toneToColor(tone: string, p: ChartPalette): string {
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

export function resolveConfiguredPriceFormat(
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

export function toMainSeriesPoint(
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

export function applyChartAppearanceOptions(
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

export function createMainSeries(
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
