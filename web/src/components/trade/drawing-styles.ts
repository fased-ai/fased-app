export type DrawingStyleConfig = {
  color?: string;
  lineWidth?: 1 | 2 | 3;
  lineStyle?: "solid" | "dashed";
};

const STORAGE_KEY = "fased.trade.drawing_styles.v1";

let cachedMap: Record<string, DrawingStyleConfig> | null = null;
const swatchColorCache = new Map<string, string>();
let cachedThemeSig = "";

function safeReadMap(): Record<string, DrawingStyleConfig> {
  if (cachedMap) return cachedMap;
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (!raw) {
      cachedMap = {};
      return cachedMap;
    }
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      cachedMap = {};
      return cachedMap;
    }
    cachedMap = parsed as Record<string, DrawingStyleConfig>;
    return cachedMap;
  } catch {
    cachedMap = {};
    return cachedMap;
  }
}

function safeWriteMap(map: Record<string, DrawingStyleConfig>) {
  cachedMap = map;
  try {
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(map));
  } catch {
    // ignore storage quota errors
  }
}

export function loadAllDrawingStyles(): Record<string, DrawingStyleConfig> {
  if (typeof window === "undefined") return {};
  return { ...safeReadMap() };
}

export function getDrawingStyle(id: string): DrawingStyleConfig {
  if (typeof window === "undefined" || !id) return {};
  return safeReadMap()[id] ?? {};
}

export function setDrawingStyle(
  id: string,
  patch: Partial<DrawingStyleConfig> | null,
): Record<string, DrawingStyleConfig> {
  if (typeof window === "undefined" || !id) return {};
  const next = { ...safeReadMap() };
  if (!patch) {
    delete next[id];
  } else {
    next[id] = { ...(next[id] ?? {}), ...patch };
  }
  safeWriteMap(next);
  return next;
}

export const DRAWING_SWATCH_TOKENS = [
  { id: "coral", label: "Rose", cssVar: "--wt-coral", fallback: "#E5476A" },
  { id: "cyan", label: "Cyan", cssVar: "--wt-cyan", fallback: "#33A9B8" },
  { id: "ok", label: "Green", cssVar: "--wt-ok-fill", fallback: "#2FB88C" },
  { id: "warn", label: "Amber", cssVar: "--wt-warn", fallback: "#E2BD74" },
  { id: "text", label: "White", cssVar: "--wt-text", fallback: "#E6E9F0" },
] as const;

export function resolveDrawingSwatchColor(color?: string): string | null {
  if (!color) return null;
  if (color.startsWith("#") || color.startsWith("rgb")) return color;
  const swatch = DRAWING_SWATCH_TOKENS.find((s) => s.id === color);
  if (!swatch || typeof document === "undefined") {
    return swatch?.fallback ?? null;
  }
  const root = document.documentElement;
  const sig = `${root.dataset.theme ?? ""}|${root.className}`;
  if (sig !== cachedThemeSig) {
    swatchColorCache.clear();
    cachedThemeSig = sig;
  }
  const hit = swatchColorCache.get(color);
  if (hit) return hit;
  const val = getComputedStyle(root).getPropertyValue(swatch.cssVar).trim();
  const resolved = val || swatch.fallback;
  swatchColorCache.set(color, resolved);
  return resolved;
}

const INTERVAL_SECONDS_MAP: Record<string, number> = {
  "10s": 10,
  "1m": 60,
  "3m": 180,
  "5m": 300,
  "10m": 600,
  "15m": 900,
  "30m": 1800,
  "1h": 3600,
  "2h": 7200,
  "4h": 14400,
  "8h": 28800,
  "12h": 43200,
  "1d": 86400,
  "1w": 604800,
};

export function intervalSeconds(interval: string): number | null {
  return INTERVAL_SECONDS_MAP[interval.trim().toLowerCase()] ?? null;
}
