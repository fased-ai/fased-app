export type ChartLayerStyleId =
  | "estimatedLiqMap"
  | "volumeProfile"
  | "optionsGex"
  | "smcStructure"
  | "fvgZones"
  | "sessionSweeps"
  | "onCandleFootprint"
  | "liquidations";

export interface ChartLayerAppearance {
  color: string; // "" = theme default, or hex swatch
  opacity: number; // 0.2 .. 1.0
  showLabels: boolean;
}

export const LAYER_COLOR_SWATCHES = [
  "",
  "#38BDF8",
  "#2FB88C",
  "#E0566F",
  "#E2BD74",
  "#A78BFA",
  "#F97316",
] as const;

export const DEFAULT_LAYER_APPEARANCE: ChartLayerAppearance = {
  color: "",
  opacity: 1,
  showLabels: true,
};

export const LAYER_STYLES_CHANGED_EVENT = "fased:chart-layer-styles-changed";
const STORAGE_KEY = "fased.trade.layerStyles.v1";

let cachedStyles: Partial<
  Record<ChartLayerStyleId, ChartLayerAppearance>
> | null = null;

function loadAll(): Partial<Record<ChartLayerStyleId, ChartLayerAppearance>> {
  if (cachedStyles) return cachedStyles;
  if (typeof window === "undefined") {
    cachedStyles = {};
    return cachedStyles;
  }
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (!raw) {
      cachedStyles = {};
      return cachedStyles;
    }
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    const out: Partial<Record<ChartLayerStyleId, ChartLayerAppearance>> = {};
    for (const [k, val] of Object.entries(parsed)) {
      if (!val || typeof val !== "object") continue;
      const obj = val as Record<string, unknown>;
      const color = typeof obj.color === "string" ? obj.color.trim() : "";
      const opacity =
        typeof obj.opacity === "number" && Number.isFinite(obj.opacity)
          ? Math.max(0.2, Math.min(1, obj.opacity))
          : 1;
      const showLabels =
        typeof obj.showLabels === "boolean" ? obj.showLabels : true;
      out[k as ChartLayerStyleId] = { color, opacity, showLabels };
    }
    cachedStyles = out;
    return cachedStyles;
  } catch {
    cachedStyles = {};
    return cachedStyles;
  }
}

export function getLayerStyle(id: ChartLayerStyleId): ChartLayerAppearance {
  const all = loadAll();
  return all[id] ?? DEFAULT_LAYER_APPEARANCE;
}

export function setLayerStyle(
  id: ChartLayerStyleId,
  patch: Partial<ChartLayerAppearance>,
): ChartLayerAppearance {
  const all = { ...loadAll() };
  const prev = all[id] ?? DEFAULT_LAYER_APPEARANCE;
  const next: ChartLayerAppearance = {
    color: typeof patch.color === "string" ? patch.color.trim() : prev.color,
    opacity:
      typeof patch.opacity === "number" && Number.isFinite(patch.opacity)
        ? Math.max(0.2, Math.min(1, patch.opacity))
        : prev.opacity,
    showLabels:
      typeof patch.showLabels === "boolean"
        ? patch.showLabels
        : prev.showLabels,
  };
  all[id] = next;
  cachedStyles = all;
  if (typeof window !== "undefined") {
    try {
      window.localStorage.setItem(STORAGE_KEY, JSON.stringify(all));
    } catch {
      /* ignore quota errors */
    }
    window.dispatchEvent(
      new CustomEvent(LAYER_STYLES_CHANGED_EVENT, { detail: { id, next } }),
    );
  }
  return next;
}

export function resetLayerStyle(id: ChartLayerStyleId): void {
  const all = { ...loadAll() };
  delete all[id];
  cachedStyles = all;
  if (typeof window !== "undefined") {
    try {
      window.localStorage.setItem(STORAGE_KEY, JSON.stringify(all));
    } catch {
      /* ignore */
    }
    window.dispatchEvent(
      new CustomEvent(LAYER_STYLES_CHANGED_EVENT, {
        detail: { id, next: DEFAULT_LAYER_APPEARANCE },
      }),
    );
  }
}
