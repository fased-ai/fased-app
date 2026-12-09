export type DrawingStyleConfig = {
  color?: string;
  lineWidth?: 1 | 2 | 3;
  lineStyle?: "solid" | "dashed";
};

const STORAGE_KEY = "fased.trade.drawing_styles.v1";

function safeReadMap(): Record<string, DrawingStyleConfig> {
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return {};
    }
    return parsed as Record<string, DrawingStyleConfig>;
  } catch {
    return {};
  }
}

function safeWriteMap(map: Record<string, DrawingStyleConfig>) {
  try {
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(map));
  } catch {
    // ignore storage quota errors
  }
}

export function loadAllDrawingStyles(): Record<string, DrawingStyleConfig> {
  if (typeof window === "undefined") return {};
  return safeReadMap();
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
  const next = safeReadMap();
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
  const val = getComputedStyle(document.documentElement)
    .getPropertyValue(swatch.cssVar)
    .trim();
  return val || swatch.fallback;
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
