import type {
  ChartCursorStyle,
  ChartDrawingKind,
  DrawingToolMode,
} from "../../market-data";

export type DrawingBucketId =
  | "cursor"
  | "lines"
  | "retracements"
  | "patterns"
  | "risk_volume"
  | "shapes"
  | "annotations";

export type DrawingPlacementMode =
  | "none"
  | "eraser"
  | "measure"
  | "zoom_box"
  | "instant"
  | "two_point"
  | "three_point"
  | "multi_click"
  | "freehand"
  | "poly_path";

export type TradingStampId =
  | "bull"
  | "bear"
  | "target"
  | "flag"
  | "warning"
  | "star"
  | "lightning"
  | "check"
  | "cross"
  | "breakout"
  | "whale"
  | "liquidity";

export interface TradingStampDef {
  id: TradingStampId;
  label: string;
  short: string;
  tone: "ok" | "danger" | "warn" | "cyan" | "coral";
}

export const TRADING_STAMPS: readonly TradingStampDef[] = [
  { id: "bull", label: "Bull", short: "BULL", tone: "ok" },
  { id: "bear", label: "Bear", short: "BEAR", tone: "danger" },
  { id: "target", label: "Target", short: "TP", tone: "ok" },
  { id: "flag", label: "Flag", short: "FLAG", tone: "cyan" },
  { id: "warning", label: "Warning", short: "WARN", tone: "warn" },
  { id: "star", label: "Key Level", short: "KEY", tone: "warn" },
  { id: "lightning", label: "Catalyst", short: "NEWS", tone: "coral" },
  { id: "check", label: "Confirmed", short: "OK", tone: "ok" },
  { id: "cross", label: "Invalidated", short: "INV", tone: "danger" },
  { id: "breakout", label: "Breakout", short: "BO", tone: "cyan" },
  { id: "whale", label: "Large Flow", short: "FLOW", tone: "coral" },
  { id: "liquidity", label: "Liquidity", short: "LIQ", tone: "warn" },
] as const;

export interface DrawingToolItem {
  id: DrawingToolMode;
  bucket: DrawingBucketId;
  label: string;
  shortLabel?: string;
  shortcut?: string;
  section?: string;
  placement: DrawingPlacementMode;
  minPoints: number;
  maxPoints: number;
  cursorStyle?: ChartCursorStyle;
}

export interface DrawingBucketDef {
  id: DrawingBucketId;
  label: string;
  defaultTool: DrawingToolMode;
  tools: readonly DrawingToolItem[];
}

export const DRAWING_BUCKETS: readonly DrawingBucketDef[] = [
  {
    id: "cursor",
    label: "Cursor",
    defaultTool: "none",
    tools: [
      {
        id: "none",
        bucket: "cursor",
        label: "Crosshair",
        section: "Cursor",
        placement: "none",
        minPoints: 0,
        maxPoints: 0,
        cursorStyle: "crosshair",
      },
      {
        id: "eraser",
        bucket: "cursor",
        label: "Eraser",
        section: "Cursor",
        placement: "eraser",
        minPoints: 0,
        maxPoints: 0,
      },
    ],
  },
  {
    id: "lines",
    label: "Lines & Channels",
    defaultTool: "trendline",
    tools: [
      {
        id: "trendline",
        bucket: "lines",
        label: "Trendline",
        shortcut: "Alt+T",
        section: "Lines",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 2,
      },
      {
        id: "ray",
        bucket: "lines",
        label: "Ray",
        section: "Lines",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 2,
      },
      {
        id: "ext_line",
        bucket: "lines",
        label: "Extended Line",
        section: "Lines",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 2,
      },
      {
        id: "info_line",
        bucket: "lines",
        label: "Info Line",
        section: "Lines",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 2,
      },
      {
        id: "hline",
        bucket: "lines",
        label: "Horizontal Line",
        shortLabel: "H-Line",
        shortcut: "Alt+H",
        section: "Lines",
        placement: "instant",
        minPoints: 1,
        maxPoints: 1,
      },
      {
        id: "hray",
        bucket: "lines",
        label: "Horizontal Ray",
        shortcut: "Alt+J",
        section: "Lines",
        placement: "instant",
        minPoints: 1,
        maxPoints: 1,
      },
      {
        id: "vline",
        bucket: "lines",
        label: "Vertical Line",
        shortcut: "Alt+V",
        section: "Lines",
        placement: "instant",
        minPoints: 1,
        maxPoints: 1,
      },
      {
        id: "crossline",
        bucket: "lines",
        label: "Crossline",
        shortcut: "Alt+C",
        section: "Lines",
        placement: "instant",
        minPoints: 1,
        maxPoints: 1,
      },
      {
        id: "channel",
        bucket: "lines",
        label: "Parallel Channel",
        shortLabel: "Channel",
        section: "Channels",
        placement: "three_point",
        minPoints: 2,
        maxPoints: 3,
      },
      {
        id: "regression",
        bucket: "lines",
        label: "Regression Trend",
        section: "Channels",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 2,
      },
    ],
  },
  {
    id: "retracements",
    label: "Retracements",
    defaultTool: "fib",
    tools: [
      {
        id: "fib",
        bucket: "retracements",
        label: "Fib Retracement",
        shortLabel: "Fibonacci",
        shortcut: "Alt+F",
        section: "Fibonacci",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 2,
      },
      {
        id: "fib_ext",
        bucket: "retracements",
        label: "Trend-Based Fib Extension",
        shortLabel: "Fib Ext",
        section: "Fibonacci",
        placement: "three_point",
        minPoints: 3,
        maxPoints: 3,
      },
      {
        id: "fib_channel",
        bucket: "retracements",
        label: "Fib Channel",
        section: "Fibonacci",
        placement: "three_point",
        minPoints: 3,
        maxPoints: 3,
      },
      {
        id: "fib_time",
        bucket: "retracements",
        label: "Fib Time Zone",
        section: "Fibonacci",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 2,
      },
      {
        id: "pitchfork",
        bucket: "retracements",
        label: "Pitchfork",
        section: "Pitchfork",
        placement: "three_point",
        minPoints: 3,
        maxPoints: 3,
      },
    ],
  },
  {
    id: "patterns",
    label: "Patterns & Waves",
    defaultTool: "xabcd",
    tools: [
      {
        id: "xabcd",
        bucket: "patterns",
        label: "XABCD Harmonic",
        shortLabel: "XABCD",
        section: "Patterns",
        placement: "multi_click",
        minPoints: 5,
        maxPoints: 5,
      },
      {
        id: "head_shoulders",
        bucket: "patterns",
        label: "Head & Shoulders",
        shortLabel: "H&S",
        section: "Patterns",
        placement: "multi_click",
        minPoints: 7,
        maxPoints: 7,
      },
      {
        id: "wave_impulse",
        bucket: "patterns",
        label: "Impulse Wave (1-5)",
        shortLabel: "Wave 1-5",
        section: "Waves",
        placement: "multi_click",
        minPoints: 6,
        maxPoints: 6,
      },
      {
        id: "wave_correction",
        bucket: "patterns",
        label: "Correction Wave (A-B-C)",
        shortLabel: "Wave ABC",
        section: "Waves",
        placement: "multi_click",
        minPoints: 4,
        maxPoints: 4,
      },
      {
        id: "bars_pattern",
        bucket: "patterns",
        label: "Bars Pattern",
        section: "Projection",
        placement: "three_point",
        minPoints: 2,
        maxPoints: 3,
      },
    ],
  },
  {
    id: "risk_volume",
    label: "Risk & Volume",
    defaultTool: "long_rr",
    tools: [
      {
        id: "long_rr",
        bucket: "risk_volume",
        label: "Long Position",
        shortLabel: "Long R:R",
        section: "Risk / Reward",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 3,
      },
      {
        id: "short_rr",
        bucket: "risk_volume",
        label: "Short Position",
        shortLabel: "Short R:R",
        section: "Risk / Reward",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 3,
      },
      {
        id: "frvp",
        bucket: "risk_volume",
        label: "Fixed-Range VP",
        section: "Volume",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 2,
      },
      {
        id: "avwap",
        bucket: "risk_volume",
        label: "Anchored VWAP",
        section: "Volume",
        placement: "instant",
        minPoints: 1,
        maxPoints: 1,
      },
      {
        id: "alert_line",
        bucket: "risk_volume",
        label: "Price Alert",
        section: "Alerts",
        placement: "instant",
        minPoints: 1,
        maxPoints: 1,
      },
    ],
  },
  {
    id: "shapes",
    label: "Brushes & Shapes",
    defaultTool: "rect",
    tools: [
      {
        id: "brush",
        bucket: "shapes",
        label: "Brush",
        section: "Freehand",
        placement: "freehand",
        minPoints: 2,
        maxPoints: 200,
      },
      {
        id: "highlighter",
        bucket: "shapes",
        label: "Highlighter",
        section: "Freehand",
        placement: "freehand",
        minPoints: 2,
        maxPoints: 200,
      },
      {
        id: "arrow",
        bucket: "shapes",
        label: "Arrow",
        section: "Arrows",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 2,
      },
      {
        id: "arrow_up",
        bucket: "shapes",
        label: "Arrow Up",
        section: "Arrows",
        placement: "instant",
        minPoints: 1,
        maxPoints: 1,
      },
      {
        id: "arrow_down",
        bucket: "shapes",
        label: "Arrow Down",
        section: "Arrows",
        placement: "instant",
        minPoints: 1,
        maxPoints: 1,
      },
      {
        id: "rect",
        bucket: "shapes",
        label: "Rectangle",
        shortcut: "Alt+Shift+R",
        section: "Shapes",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 2,
      },
      {
        id: "rot_rect",
        bucket: "shapes",
        label: "Rotated Rectangle",
        section: "Shapes",
        placement: "three_point",
        minPoints: 3,
        maxPoints: 3,
      },
      {
        id: "circle",
        bucket: "shapes",
        label: "Circle",
        section: "Shapes",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 2,
      },
      {
        id: "ellipse",
        bucket: "shapes",
        label: "Ellipse",
        section: "Shapes",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 2,
      },
      {
        id: "triangle",
        bucket: "shapes",
        label: "Triangle",
        section: "Shapes",
        placement: "three_point",
        minPoints: 3,
        maxPoints: 3,
      },
      {
        id: "path",
        bucket: "shapes",
        label: "Path",
        section: "Shapes",
        placement: "poly_path",
        minPoints: 2,
        maxPoints: 32,
      },
    ],
  },
  {
    id: "annotations",
    label: "Annotations & Stamps",
    defaultTool: "text",
    tools: [
      {
        id: "text",
        bucket: "annotations",
        label: "Text",
        section: "Text & Notes",
        placement: "instant",
        minPoints: 1,
        maxPoints: 1,
      },
      {
        id: "callout",
        bucket: "annotations",
        label: "Callout",
        section: "Text & Notes",
        placement: "two_point",
        minPoints: 2,
        maxPoints: 2,
      },
      {
        id: "price_label",
        bucket: "annotations",
        label: "Price Label",
        section: "Text & Notes",
        placement: "instant",
        minPoints: 1,
        maxPoints: 1,
      },
      {
        id: "pin_note",
        bucket: "annotations",
        label: "Note Pin",
        section: "Text & Notes",
        placement: "instant",
        minPoints: 1,
        maxPoints: 1,
      },
      {
        id: "stamp",
        bucket: "annotations",
        label: "Trading Stamp",
        section: "Stamps",
        placement: "instant",
        minPoints: 1,
        maxPoints: 1,
      },
    ],
  },
] as const;

const TOOL_BY_ID = new Map<DrawingToolMode, DrawingToolItem>();
for (const bucket of DRAWING_BUCKETS) {
  for (const item of bucket.tools) {
    TOOL_BY_ID.set(item.id, item);
  }
}

export function getDrawingToolItem(
  tool: DrawingToolMode,
): DrawingToolItem | null {
  return TOOL_BY_ID.get(tool) ?? null;
}

export function getDrawingToolSpec(tool: DrawingToolMode): {
  placement: DrawingPlacementMode;
  minPoints: number;
  maxPoints: number;
} {
  if (tool === "none") return { placement: "none", minPoints: 0, maxPoints: 0 };
  if (tool === "eraser")
    return { placement: "eraser", minPoints: 0, maxPoints: 0 };
  if (tool === "measure")
    return { placement: "measure", minPoints: 2, maxPoints: 2 };
  if (tool === "zoom_box")
    return { placement: "zoom_box", minPoints: 2, maxPoints: 2 };
  if (tool === "paper_buy" || tool === "paper_sell") {
    return { placement: "instant", minPoints: 1, maxPoints: 1 };
  }
  const found = TOOL_BY_ID.get(tool);
  if (found) {
    return {
      placement: found.placement,
      minPoints: found.minPoints,
      maxPoints: found.maxPoints,
    };
  }
  return { placement: "instant", minPoints: 1, maxPoints: 1 };
}

export function formatDrawingKindBadge(kind: ChartDrawingKind): string {
  const item = TOOL_BY_ID.get(kind);
  return (item?.shortLabel || item?.label || kind).toUpperCase();
}

export interface DrawingFavoritesState {
  tools: DrawingToolMode[];
  visible: boolean;
  x: number;
  y: number;
  lastByBucket: Partial<Record<DrawingBucketId, DrawingToolMode>>;
}

const FAVORITES_STORAGE_KEY = "fased.chart.drawing_favorites.v1";

export const DEFAULT_FAVORITE_TOOLS: readonly DrawingToolMode[] = [
  "trendline",
  "hline",
  "fib",
  "rect",
  "long_rr",
];

export function defaultDrawingFavoritesState(): DrawingFavoritesState {
  return {
    tools: [...DEFAULT_FAVORITE_TOOLS],
    visible: false,
    x: 52,
    y: 44,
    lastByBucket: {},
  };
}

export function loadDrawingFavoritesState(): DrawingFavoritesState {
  const def = defaultDrawingFavoritesState();
  if (typeof window === "undefined") return def;
  try {
    const raw = window.localStorage.getItem(FAVORITES_STORAGE_KEY);
    if (!raw) return def;
    const parsed = JSON.parse(raw) as Partial<DrawingFavoritesState>;
    const validTools = Array.isArray(parsed.tools)
      ? parsed.tools.filter(
          (id): id is DrawingToolMode =>
            typeof id === "string" &&
            (TOOL_BY_ID.has(id as DrawingToolMode) ||
              id === "measure" ||
              id === "zoom_box"),
        )
      : def.tools;
    const lastByBucket: Partial<Record<DrawingBucketId, DrawingToolMode>> = {};
    if (parsed.lastByBucket && typeof parsed.lastByBucket === "object") {
      for (const bucket of DRAWING_BUCKETS) {
        const candidate = (parsed.lastByBucket as Record<string, unknown>)[
          bucket.id
        ];
        if (
          typeof candidate === "string" &&
          bucket.tools.some((item) => item.id === candidate)
        ) {
          lastByBucket[bucket.id] = candidate as DrawingToolMode;
        }
      }
    }
    return {
      tools: [...new Set(validTools)].slice(0, 16),
      visible: Boolean(parsed.visible),
      x:
        typeof parsed.x === "number" && Number.isFinite(parsed.x)
          ? Math.max(8, Math.round(parsed.x))
          : def.x,
      y:
        typeof parsed.y === "number" && Number.isFinite(parsed.y)
          ? Math.max(8, Math.round(parsed.y))
          : def.y,
      lastByBucket,
    };
  } catch {
    return def;
  }
}

export function saveDrawingFavoritesState(state: DrawingFavoritesState): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(FAVORITES_STORAGE_KEY, JSON.stringify(state));
  } catch {
    // ignore storage quota errors
  }
}

export function toggleFavoriteDrawingTool(
  state: DrawingFavoritesState,
  tool: DrawingToolMode,
): DrawingFavoritesState {
  const exists = state.tools.includes(tool);
  const nextTools = exists
    ? state.tools.filter((id) => id !== tool)
    : [...state.tools, tool].slice(0, 16);
  return {
    ...state,
    tools: nextTools,
    visible: exists ? state.visible && nextTools.length > 0 : true,
  };
}

export function resolveDrawingShortcut(
  e: KeyboardEvent,
): DrawingToolMode | null {
  if (!e.altKey || e.ctrlKey || e.metaKey) return null;
  const key = e.key.toLowerCase();
  if (e.shiftKey && key === "r") return "rect";
  if (e.shiftKey) return null;
  switch (key) {
    case "t":
      return "trendline";
    case "h":
      return "hline";
    case "j":
      return "hray";
    case "v":
      return "vline";
    case "c":
      return "crossline";
    case "f":
      return "fib";
    default:
      return null;
  }
}
