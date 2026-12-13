import { useSyncExternalStore } from "react";
import {
  setTradingExecutionSoundEnabled,
  setTradingExecutionSoundPreset,
  setTradingSoundVolume,
  type TradingSoundKind,
} from "../../notifications-audio";

export type ChartPrecisionMode =
  "default" | "1" | "2" | "3" | "4" | "5" | "6" | "8";

export type ChartTimezoneId =
  | "local"
  | "UTC"
  | "America/New_York"
  | "Europe/London"
  | "Asia/Tokyo"
  | "Asia/Singapore";

export type ChartOhlcDisplayMode = "hover" | "always" | "hidden";
export type ChartScaleModesVisibility = "hover" | "always" | "hidden";
export type ChartScalePlacement = "right" | "left";
export type ChartLastPriceMode = "value_line" | "value" | "hidden";
export type ChartLineDashStyle = "dashed" | "dotted" | "solid";
export type ChartBgMode = "solid" | "gradient";
export type ChartWatermarkMode = "brand" | "symbol" | "both" | "replay" | "off";
export type ChartPnlDisplayMode = "usd" | "pct" | "r";

export interface ChartAppearanceConfig {
  symbol: {
    colorBasedOnPrevClose: boolean;
    bodyEnabled: boolean;
    bodyUpColor: string;
    bodyDownColor: string;
    borderEnabled: boolean;
    borderUpColor: string;
    borderDownColor: string;
    wickEnabled: boolean;
    wickUpColor: string;
    wickDownColor: string;
    precision: ChartPrecisionMode;
    timezone: ChartTimezoneId;
  };
  statusLine: {
    showLogo: boolean;
    titleMode: "ticker" | "description";
    showMarketStatus: boolean;
    ohlcMode: ChartOhlcDisplayMode;
    showBarChange: boolean;
    showVolume: boolean;
    showIndicatorTitles: boolean;
    showIndicatorValues: boolean;
  };
  scales: {
    scaleModesVisibility: ChartScaleModesVisibility;
    placement: ChartScalePlacement;
    noOverlappingLabels: boolean;
    showPlusButton: boolean;
    showCountdown: boolean;
    lastPriceMode: ChartLastPriceMode;
    lastPriceLineColor: string;
    showHighLowLines: boolean;
    showSessionBreaks: boolean;
    sessionBreakColor: string;
    sessionBreakStyle: ChartLineDashStyle;
  };
  canvas: {
    bgMode: ChartBgMode;
    bgColor: string;
    bgBottomColor: string;
    vertGridEnabled: boolean;
    vertGridColor: string;
    vertGridOpacity: number;
    horzGridEnabled: boolean;
    horzGridColor: string;
    horzGridOpacity: number;
    crosshairColor: string;
    crosshairStyle: ChartLineDashStyle;
    watermarkMode: ChartWatermarkMode;
    watermarkOpacity: number;
    scaleTextColor: string;
    scaleFontSize: number;
    axisLineColor: string;
  };
  trading: {
    showBuySellButtons: boolean;
    oneClickTrading: boolean;
    showPositionsAndOrders: boolean;
    showReverseButton: boolean;
    pnlDisplayMode: ChartPnlDisplayMode;
    executionSoundEnabled: boolean;
    executionSoundVolume: number;
    executionSoundPreset: TradingSoundKind;
    showOnlyRejections: boolean;
  };
  events: {
    showAlertLines: boolean;
    alertLineColor: string;
    onlyActiveAlerts: boolean;
    alertVolume: number;
    autoHideToasts: boolean;
    showEconomicEvents: boolean;
    onlyFutureEvents: boolean;
    showEventBreaks: boolean;
    showLatestNews: boolean;
    newsBreakingOnly: boolean;
    showBotPins: boolean;
    showJournalIdeas: boolean;
  };
}

export interface ChartAppearancePreset {
  id: string;
  name: string;
  builtIn?: boolean;
  config: ChartAppearanceConfig;
}

export const CHART_APPEARANCE_STORAGE_KEY = "fased.chart.appearance.v1";
export const CHART_PRESETS_STORAGE_KEY = "fased.chart.presets.v1";

export const DEFAULT_CHART_APPEARANCE: ChartAppearanceConfig = {
  symbol: {
    colorBasedOnPrevClose: false,
    bodyEnabled: true,
    bodyUpColor: "",
    bodyDownColor: "",
    borderEnabled: true,
    borderUpColor: "",
    borderDownColor: "",
    wickEnabled: true,
    wickUpColor: "",
    wickDownColor: "",
    precision: "default",
    timezone: "local",
  },
  statusLine: {
    showLogo: true,
    titleMode: "ticker",
    showMarketStatus: true,
    ohlcMode: "hover",
    showBarChange: true,
    showVolume: true,
    showIndicatorTitles: true,
    showIndicatorValues: true,
  },
  scales: {
    scaleModesVisibility: "hover",
    placement: "right",
    noOverlappingLabels: true,
    showPlusButton: true,
    showCountdown: true,
    lastPriceMode: "value_line",
    lastPriceLineColor: "",
    showHighLowLines: false,
    showSessionBreaks: false,
    sessionBreakColor: "",
    sessionBreakStyle: "dashed",
  },
  canvas: {
    bgMode: "solid",
    bgColor: "",
    bgBottomColor: "",
    vertGridEnabled: true,
    vertGridColor: "",
    vertGridOpacity: 100,
    horzGridEnabled: true,
    horzGridColor: "",
    horzGridOpacity: 100,
    crosshairColor: "",
    crosshairStyle: "dashed",
    watermarkMode: "brand",
    watermarkOpacity: 18,
    scaleTextColor: "",
    scaleFontSize: 11,
    axisLineColor: "",
  },
  trading: {
    showBuySellButtons: false,
    oneClickTrading: false,
    showPositionsAndOrders: true,
    showReverseButton: true,
    pnlDisplayMode: "usd",
    executionSoundEnabled: true,
    executionSoundVolume: 70,
    executionSoundPreset: "fill",
    showOnlyRejections: false,
  },
  events: {
    showAlertLines: true,
    alertLineColor: "",
    onlyActiveAlerts: true,
    alertVolume: 75,
    autoHideToasts: true,
    showEconomicEvents: true,
    onlyFutureEvents: false,
    showEventBreaks: false,
    showLatestNews: true,
    newsBreakingOnly: false,
    showBotPins: true,
    showJournalIdeas: true,
  },
};

export function cloneChartAppearance(
  cfg: ChartAppearanceConfig,
): ChartAppearanceConfig {
  return {
    symbol: { ...cfg.symbol },
    statusLine: { ...cfg.statusLine },
    scales: { ...cfg.scales },
    canvas: { ...cfg.canvas },
    trading: { ...cfg.trading },
    events: { ...cfg.events },
  };
}

export const BUILTIN_CHART_STYLE_PRESETS: readonly ChartAppearancePreset[] = [
  {
    id: "fased-default",
    name: "Fased Default",
    builtIn: true,
    config: cloneChartAppearance(DEFAULT_CHART_APPEARANCE),
  },
  {
    id: "clean-minimal",
    name: "Clean Minimal",
    builtIn: true,
    config: {
      ...cloneChartAppearance(DEFAULT_CHART_APPEARANCE),
      canvas: {
        ...DEFAULT_CHART_APPEARANCE.canvas,
        vertGridEnabled: false,
        horzGridEnabled: false,
        watermarkMode: "brand",
        watermarkOpacity: 14,
      },
      scales: {
        ...DEFAULT_CHART_APPEARANCE.scales,
        showSessionBreaks: false,
        scaleModesVisibility: "hover",
      },
    },
  },
  {
    id: "monochrome-pro",
    name: "Monochrome Pro",
    builtIn: true,
    config: {
      ...cloneChartAppearance(DEFAULT_CHART_APPEARANCE),
      symbol: {
        ...DEFAULT_CHART_APPEARANCE.symbol,
        bodyUpColor: "#D8DEE9",
        bodyDownColor: "#4C566A",
        borderUpColor: "#D8DEE9",
        borderDownColor: "#5E697E",
        wickUpColor: "#CBD5E1",
        wickDownColor: "#64748B",
      },
      canvas: {
        ...DEFAULT_CHART_APPEARANCE.canvas,
        vertGridEnabled: false,
        horzGridEnabled: false,
      },
    },
  },
  {
    id: "high-contrast",
    name: "High Contrast",
    builtIn: true,
    config: {
      ...cloneChartAppearance(DEFAULT_CHART_APPEARANCE),
      symbol: {
        ...DEFAULT_CHART_APPEARANCE.symbol,
        bodyUpColor: "#16C784",
        bodyDownColor: "#EA3943",
        borderUpColor: "#16C784",
        borderDownColor: "#EA3943",
        wickUpColor: "#16C784",
        wickDownColor: "#EA3943",
      },
      statusLine: {
        ...DEFAULT_CHART_APPEARANCE.statusLine,
        ohlcMode: "always",
      },
      canvas: {
        ...DEFAULT_CHART_APPEARANCE.canvas,
        scaleFontSize: 12,
      },
    },
  },
];

export const CHART_COLOR_SWATCHES: readonly string[] = [
  "#2FB88C",
  "#E0566F",
  "#16C784",
  "#EA3943",
  "#38BDF8",
  "#E2BD74",
  "#D8DEE9",
  "#94A3B8",
  "#4C566A",
  "#0F1218",
  "#0A0C10",
  "#161A22",
  "#FFFFFF",
  "#F3F4F7",
];

function getStorage(): Storage | null {
  try {
    if (typeof window !== "undefined" && window.localStorage) {
      return window.localStorage;
    }
    if (typeof globalThis !== "undefined" && globalThis.localStorage) {
      return globalThis.localStorage;
    }
  } catch {
    /* ignore restricted storage */
  }
  return null;
}

function clampInt(v: unknown, fallback: number, min: number, max: number) {
  const n = typeof v === "number" ? v : Number(v);
  if (!Number.isFinite(n)) return fallback;
  return Math.max(min, Math.min(max, Math.round(n)));
}

function cleanColor(v: unknown): string {
  if (typeof v !== "string") return "";
  const trimmed = v.trim();
  if (!trimmed) return "";
  if (/^#[0-9a-fA-F]{3,8}$/.test(trimmed)) return trimmed;
  if (/^rgba?\([0-9.,%\s/]+\)$/.test(trimmed)) return trimmed;
  return "";
}

function pickOne<T extends string>(
  v: unknown,
  allowed: readonly T[],
  fallback: T,
): T {
  return typeof v === "string" && (allowed as readonly string[]).includes(v)
    ? (v as T)
    : fallback;
}

function pickBool(v: unknown, fallback: boolean): boolean {
  return typeof v === "boolean" ? v : fallback;
}

export function sanitizeChartAppearance(raw: unknown): ChartAppearanceConfig {
  const src =
    raw && typeof raw === "object"
      ? (raw as Partial<Record<keyof ChartAppearanceConfig, unknown>>)
      : {};
  const d = DEFAULT_CHART_APPEARANCE;
  const sym = (src.symbol ?? {}) as Partial<ChartAppearanceConfig["symbol"]>;
  const sl = (src.statusLine ?? {}) as Partial<
    ChartAppearanceConfig["statusLine"]
  >;
  const sc = (src.scales ?? {}) as Partial<ChartAppearanceConfig["scales"]>;
  const cv = (src.canvas ?? {}) as Partial<ChartAppearanceConfig["canvas"]>;
  const tr = (src.trading ?? {}) as Partial<ChartAppearanceConfig["trading"]>;
  const ev = (src.events ?? {}) as Partial<ChartAppearanceConfig["events"]>;

  return {
    symbol: {
      colorBasedOnPrevClose: pickBool(
        sym.colorBasedOnPrevClose,
        d.symbol.colorBasedOnPrevClose,
      ),
      bodyEnabled: pickBool(sym.bodyEnabled, d.symbol.bodyEnabled),
      bodyUpColor: cleanColor(sym.bodyUpColor),
      bodyDownColor: cleanColor(sym.bodyDownColor),
      borderEnabled: pickBool(sym.borderEnabled, d.symbol.borderEnabled),
      borderUpColor: cleanColor(sym.borderUpColor),
      borderDownColor: cleanColor(sym.borderDownColor),
      wickEnabled: pickBool(sym.wickEnabled, d.symbol.wickEnabled),
      wickUpColor: cleanColor(sym.wickUpColor),
      wickDownColor: cleanColor(sym.wickDownColor),
      precision: pickOne(
        sym.precision,
        ["default", "1", "2", "3", "4", "5", "6", "8"] as const,
        d.symbol.precision,
      ),
      timezone: pickOne(
        sym.timezone,
        [
          "local",
          "UTC",
          "America/New_York",
          "Europe/London",
          "Asia/Tokyo",
          "Asia/Singapore",
        ] as const,
        d.symbol.timezone,
      ),
    },
    statusLine: {
      showLogo: pickBool(sl.showLogo, d.statusLine.showLogo),
      titleMode: pickOne(
        sl.titleMode,
        ["ticker", "description"] as const,
        d.statusLine.titleMode,
      ),
      showMarketStatus: pickBool(
        sl.showMarketStatus,
        d.statusLine.showMarketStatus,
      ),
      ohlcMode: pickOne(
        sl.ohlcMode,
        ["hover", "always", "hidden"] as const,
        d.statusLine.ohlcMode,
      ),
      showBarChange: pickBool(sl.showBarChange, d.statusLine.showBarChange),
      showVolume: pickBool(sl.showVolume, d.statusLine.showVolume),
      showIndicatorTitles: pickBool(
        sl.showIndicatorTitles,
        d.statusLine.showIndicatorTitles,
      ),
      showIndicatorValues: pickBool(
        sl.showIndicatorValues,
        d.statusLine.showIndicatorValues,
      ),
    },
    scales: {
      scaleModesVisibility: pickOne(
        sc.scaleModesVisibility,
        ["hover", "always", "hidden"] as const,
        d.scales.scaleModesVisibility,
      ),
      placement: pickOne(
        sc.placement,
        ["right", "left"] as const,
        d.scales.placement,
      ),
      noOverlappingLabels: pickBool(
        sc.noOverlappingLabels,
        d.scales.noOverlappingLabels,
      ),
      showPlusButton: pickBool(sc.showPlusButton, d.scales.showPlusButton),
      showCountdown: pickBool(sc.showCountdown, d.scales.showCountdown),
      lastPriceMode: pickOne(
        sc.lastPriceMode,
        ["value_line", "value", "hidden"] as const,
        d.scales.lastPriceMode,
      ),
      lastPriceLineColor: cleanColor(sc.lastPriceLineColor),
      showHighLowLines: pickBool(
        sc.showHighLowLines,
        d.scales.showHighLowLines,
      ),
      showSessionBreaks: pickBool(
        sc.showSessionBreaks,
        d.scales.showSessionBreaks,
      ),
      sessionBreakColor: cleanColor(sc.sessionBreakColor),
      sessionBreakStyle: pickOne(
        sc.sessionBreakStyle,
        ["dashed", "dotted", "solid"] as const,
        d.scales.sessionBreakStyle,
      ),
    },
    canvas: {
      bgMode: pickOne(
        cv.bgMode,
        ["solid", "gradient"] as const,
        d.canvas.bgMode,
      ),
      bgColor: cleanColor(cv.bgColor),
      bgBottomColor: cleanColor(cv.bgBottomColor),
      vertGridEnabled: pickBool(cv.vertGridEnabled, d.canvas.vertGridEnabled),
      vertGridColor: cleanColor(cv.vertGridColor),
      vertGridOpacity: clampInt(
        cv.vertGridOpacity,
        d.canvas.vertGridOpacity,
        5,
        100,
      ),
      horzGridEnabled: pickBool(cv.horzGridEnabled, d.canvas.horzGridEnabled),
      horzGridColor: cleanColor(cv.horzGridColor),
      horzGridOpacity: clampInt(
        cv.horzGridOpacity,
        d.canvas.horzGridOpacity,
        5,
        100,
      ),
      crosshairColor: cleanColor(cv.crosshairColor),
      crosshairStyle: pickOne(
        cv.crosshairStyle,
        ["dashed", "dotted", "solid"] as const,
        d.canvas.crosshairStyle,
      ),
      watermarkMode: pickOne(
        cv.watermarkMode,
        ["brand", "symbol", "both", "replay", "off"] as const,
        d.canvas.watermarkMode,
      ),
      watermarkOpacity: clampInt(
        cv.watermarkOpacity,
        d.canvas.watermarkOpacity,
        4,
        45,
      ),
      scaleTextColor: cleanColor(cv.scaleTextColor),
      scaleFontSize: clampInt(cv.scaleFontSize, d.canvas.scaleFontSize, 10, 14),
      axisLineColor: cleanColor(cv.axisLineColor),
    },
    trading: {
      showBuySellButtons: pickBool(
        tr.showBuySellButtons,
        d.trading.showBuySellButtons,
      ),
      oneClickTrading: pickBool(tr.oneClickTrading, d.trading.oneClickTrading),
      showPositionsAndOrders: pickBool(
        tr.showPositionsAndOrders,
        d.trading.showPositionsAndOrders,
      ),
      showReverseButton: pickBool(
        tr.showReverseButton,
        d.trading.showReverseButton,
      ),
      pnlDisplayMode: pickOne(
        tr.pnlDisplayMode,
        ["usd", "pct", "r"] as const,
        d.trading.pnlDisplayMode,
      ),
      executionSoundEnabled: pickBool(
        tr.executionSoundEnabled,
        d.trading.executionSoundEnabled,
      ),
      executionSoundVolume: clampInt(
        tr.executionSoundVolume,
        d.trading.executionSoundVolume,
        0,
        100,
      ),
      executionSoundPreset: pickOne(
        tr.executionSoundPreset,
        ["fill", "live", "closing", "win", "sweep", "reveal", "error"] as const,
        d.trading.executionSoundPreset,
      ),
      showOnlyRejections: pickBool(
        tr.showOnlyRejections,
        d.trading.showOnlyRejections,
      ),
    },
    events: {
      showAlertLines: pickBool(ev.showAlertLines, d.events.showAlertLines),
      alertLineColor: cleanColor(ev.alertLineColor),
      onlyActiveAlerts: pickBool(
        ev.onlyActiveAlerts,
        d.events.onlyActiveAlerts,
      ),
      alertVolume: clampInt(ev.alertVolume, d.events.alertVolume, 0, 100),
      autoHideToasts: pickBool(ev.autoHideToasts, d.events.autoHideToasts),
      showEconomicEvents: pickBool(
        ev.showEconomicEvents,
        d.events.showEconomicEvents,
      ),
      onlyFutureEvents: pickBool(
        ev.onlyFutureEvents,
        d.events.onlyFutureEvents,
      ),
      showEventBreaks: pickBool(ev.showEventBreaks, d.events.showEventBreaks),
      showLatestNews: pickBool(ev.showLatestNews, d.events.showLatestNews),
      newsBreakingOnly: pickBool(
        ev.newsBreakingOnly,
        d.events.newsBreakingOnly,
      ),
      showBotPins: pickBool(ev.showBotPins, d.events.showBotPins),
      showJournalIdeas: pickBool(
        ev.showJournalIdeas,
        d.events.showJournalIdeas,
      ),
    },
  };
}

/** Converts hex/rgb/rgba color to rgba with scaled opacity (0..100). */
export function colorWithOpacity(color: string, opacityPct: number): string {
  const alpha = Math.max(0, Math.min(1, opacityPct / 100));
  const c = color.trim();
  if (!c) return "";
  if (alpha >= 0.999) return c;
  if (c.startsWith("#")) {
    let hex = c.slice(1);
    if (hex.length === 3) {
      hex = hex
        .split("")
        .map((ch) => ch + ch)
        .join("");
    }
    if (hex.length >= 6) {
      const r = parseInt(hex.slice(0, 2), 16);
      const g = parseInt(hex.slice(2, 4), 16);
      const b = parseInt(hex.slice(4, 6), 16);
      if (Number.isFinite(r) && Number.isFinite(g) && Number.isFinite(b)) {
        return `rgba(${r}, ${g}, ${b}, ${alpha.toFixed(3)})`;
      }
    }
  }
  const rgbMatch = c.match(
    /^rgba?\(\s*([0-9.]+)\s*,\s*([0-9.]+)\s*,\s*([0-9.]+)(?:\s*,\s*([0-9.]+))?\s*\)$/,
  );
  if (rgbMatch) {
    const baseAlpha = rgbMatch[4] ? Number(rgbMatch[4]) : 1;
    const nextAlpha = Math.max(0, Math.min(1, baseAlpha * alpha));
    return `rgba(${rgbMatch[1]}, ${rgbMatch[2]}, ${rgbMatch[3]}, ${nextAlpha.toFixed(3)})`;
  }
  return c;
}

export function loadChartAppearance(): ChartAppearanceConfig {
  try {
    const raw = getStorage()?.getItem(CHART_APPEARANCE_STORAGE_KEY);
    if (!raw) return cloneChartAppearance(DEFAULT_CHART_APPEARANCE);
    return sanitizeChartAppearance(JSON.parse(raw));
  } catch {
    return cloneChartAppearance(DEFAULT_CHART_APPEARANCE);
  }
}

export function loadCustomChartPresets(): ChartAppearancePreset[] {
  try {
    const raw = getStorage()?.getItem(CHART_PRESETS_STORAGE_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed
      .filter(
        (item): item is ChartAppearancePreset =>
          Boolean(item) &&
          typeof item.id === "string" &&
          typeof item.name === "string" &&
          Boolean(item.config),
      )
      .slice(0, 12)
      .map((item) => ({
        id: item.id,
        name: item.name.trim().slice(0, 36) || "Custom",
        builtIn: false,
        config: sanitizeChartAppearance(item.config),
      }));
  } catch {
    return [];
  }
}

export function saveCustomChartPreset(
  name: string,
  config: ChartAppearanceConfig,
): ChartAppearancePreset[] {
  const existing = loadCustomChartPresets();
  const cleanName = name.trim().slice(0, 36) || "Custom Style";
  const next: ChartAppearancePreset[] = [
    {
      id: `custom-${Date.now().toString(36)}`,
      name: cleanName,
      builtIn: false,
      config: sanitizeChartAppearance(config),
    },
    ...existing.filter((p) => p.name.toLowerCase() !== cleanName.toLowerCase()),
  ].slice(0, 12);
  try {
    getStorage()?.setItem(CHART_PRESETS_STORAGE_KEY, JSON.stringify(next));
  } catch {
    /* ignore storage quota */
  }
  return next;
}

export function deleteCustomChartPreset(id: string): ChartAppearancePreset[] {
  const next = loadCustomChartPresets().filter((p) => p.id !== id);
  try {
    getStorage()?.setItem(CHART_PRESETS_STORAGE_KEY, JSON.stringify(next));
  } catch {
    /* ignore storage quota */
  }
  return next;
}

const listeners = new Set<() => void>();
let cachedPersisted: ChartAppearanceConfig | null = null;
let previewOverride: ChartAppearanceConfig | null = null;

function applyAudioSideEffects(cfg: ChartAppearanceConfig) {
  const enabled = cfg.trading.executionSoundEnabled;
  setTradingExecutionSoundEnabled(enabled);
  setTradingExecutionSoundPreset(cfg.trading.executionSoundPreset);
  const vol = enabled ? cfg.trading.executionSoundVolume : 0;
  setTradingSoundVolume(vol);
}

export function syncChartAppearanceAudio(): void {
  applyAudioSideEffects(getEffectiveSnapshot());
}

function getEffectiveSnapshot(): ChartAppearanceConfig {
  if (previewOverride) return previewOverride;
  if (!cachedPersisted) {
    cachedPersisted = loadChartAppearance();
    applyAudioSideEffects(cachedPersisted);
  }
  return cachedPersisted;
}

function emitChange() {
  for (const fn of listeners) fn();
}

export function saveChartAppearance(next: ChartAppearanceConfig): void {
  const clean = sanitizeChartAppearance(next);
  cachedPersisted = clean;
  previewOverride = null;
  applyAudioSideEffects(clean);
  try {
    getStorage()?.setItem(CHART_APPEARANCE_STORAGE_KEY, JSON.stringify(clean));
  } catch {
    /* ignore storage quota */
  }
  emitChange();
}

export function setChartAppearancePreview(
  draft: ChartAppearanceConfig | null,
): void {
  previewOverride = draft ? sanitizeChartAppearance(draft) : null;
  emitChange();
}

export function resetChartAppearanceStoreForTest(): void {
  cachedPersisted = null;
  previewOverride = null;
  applyAudioSideEffects(DEFAULT_CHART_APPEARANCE);
  emitChange();
}

let storageListenerBound = false;
function ensureStorageSync() {
  if (storageListenerBound || typeof window === "undefined") return;
  storageListenerBound = true;
  window.addEventListener("storage", (ev) => {
    if (ev.key === CHART_APPEARANCE_STORAGE_KEY) {
      cachedPersisted = loadChartAppearance();
      if (!previewOverride) {
        applyAudioSideEffects(cachedPersisted);
        emitChange();
      }
    }
  });
}

export function subscribeChartAppearance(listener: () => void): () => void {
  ensureStorageSync();
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function useChartAppearance(): ChartAppearanceConfig {
  return useSyncExternalStore(
    subscribeChartAppearance,
    getEffectiveSnapshot,
    () => DEFAULT_CHART_APPEARANCE,
  );
}
