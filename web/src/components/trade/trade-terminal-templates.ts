import type {
  Candle,
  ChartTileCalendarImpact,
  ChartTileNewsMode,
  EconomicCalendarEvent,
  FreeformPaneId,
  TradeLayoutMode,
  TradeTerminalTemplateId,
} from "../../market-data";
import { matchEventsForSymbol, type IntelEvent } from "../../news";

export const MAX_TRADE_CHART_TILES = 18;

export const TRADE_GRID_LAYOUTS: readonly {
  id: TradeLayoutMode;
  label: string;
  count: number;
}[] = [
  { id: "1x1", label: "1×1", count: 1 },
  { id: "1x2", label: "1×2", count: 2 },
  { id: "2x1", label: "2×1", count: 2 },
  { id: "2x2", label: "2×2", count: 4 },
  { id: "3x3", label: "3×3", count: 9 },
  { id: "4x4", label: "4×4", count: 16 },
  { id: "6x3", label: "6×3", count: 18 },
];

export type TradePaneGroup = "trading" | "workflow" | "news";

export interface TradePaneCatalogEntry {
  id: FreeformPaneId;
  /** Strictly 1-word short tab label. */
  labelKey: string;
  descriptionKey: string;
  group: TradePaneGroup;
  flush?: boolean;
}

export const TRADE_PANE_CATALOG: readonly TradePaneCatalogEntry[] = [
  // Trading panes
  {
    id: "chart",
    labelKey: "Chart",
    descriptionKey:
      "Interactive price chart with indicators, drawings & overlays",
    group: "trading",
    flush: true,
  },
  {
    id: "ticket",
    labelKey: "Ticket",
    descriptionKey: "Order ticket with leverage, brackets & fast-lane routing",
    group: "trading",
  },
  {
    id: "positions",
    labelKey: "Positions",
    descriptionKey: "Open positions, resting orders, triggers, TWAP & fills",
    group: "trading",
  },
  {
    id: "orderbook",
    labelKey: "Orderbook",
    descriptionKey: "Click-to-trade live bid/ask depth ladder with spread",
    group: "trading",
    flush: true,
  },
  {
    id: "tape",
    labelKey: "Tape",
    descriptionKey: "Live trades & liquidations feed with USD size filter",
    group: "trading",
    flush: true,
  },
  {
    id: "orderflow",
    labelKey: "Market",
    descriptionKey: "Market stats, funding countdown & cross-venue OI/CVD/liqs",
    group: "trading",
    flush: true,
  },
  {
    id: "options",
    labelKey: "Options",
    descriptionKey: "Gamma exposure, call/put walls, max pain & IV term curve",
    group: "trading",
  },
  {
    id: "watchlist",
    labelKey: "Watchlist",
    descriptionKey: "Categorized multi-venue watchlist with live quotes",
    group: "trading",
  },
  // Workflow & execution panes
  {
    id: "alerts",
    labelKey: "Alerts",
    descriptionKey: "Price alerts & live autonomous task pulses",
    group: "workflow",
  },
  {
    id: "copilot",
    labelKey: "Copilot",
    descriptionKey: "Chart-aware AI analyst with trade & task drafts",
    group: "workflow",
  },
  {
    id: "objects",
    labelKey: "Objects",
    descriptionKey: "Active chart layers, indicators & drawings tree",
    group: "workflow",
  },
  {
    id: "journal",
    labelKey: "Journal",
    descriptionKey: "Recent live & paper trades with 1-click chart replay",
    group: "workflow",
  },
  {
    id: "tasks",
    labelKey: "Tasks",
    descriptionKey: "Running trading bots & scheduled task controls",
    group: "workflow",
  },
  // News & macro panes
  {
    id: "news_wire",
    labelKey: "Wire",
    descriptionKey: "Real-time breaking headlines with clickable tickers",
    group: "news",
    flush: true,
  },
  {
    id: "calendar",
    labelKey: "Calendar",
    descriptionKey: "Economic calendar with Macro Blackout task gates",
    group: "news",
  },
  {
    id: "news_heatmap",
    labelKey: "Heatmap",
    descriptionKey: "Market & sentiment treemap across major assets",
    group: "news",
    flush: true,
  },
  {
    id: "news_velocity",
    labelKey: "Velocity",
    descriptionKey: "Narrative velocity ladder & market reaction dispersion",
    group: "news",
    flush: true,
  },
  {
    id: "news_matrix",
    labelKey: "Matrix",
    descriptionKey: "Asset catalyst divergence matrix across headlines",
    group: "news",
  },
  {
    id: "news_pulse",
    labelKey: "Pulse",
    descriptionKey: "Market regime gauge & 4D sentiment micro-bars",
    group: "news",
  },
  {
    id: "live_tv",
    labelKey: "TV",
    descriptionKey: "Global financial news streams (zero iframes on standby)",
    group: "news",
  },
  {
    id: "news_map",
    labelKey: "Map",
    descriptionKey: "Global situation map & strategic chokepoints",
    group: "news",
    flush: true,
  },
  {
    id: "predictions",
    labelKey: "Predictions",
    descriptionKey: "Live Polymarket YES/NO odds & quick trade",
    group: "news",
  },
];

const NEWS_BRIDGE_PANE_SET = new Set<FreeformPaneId>([
  "news_wire",
  "calendar",
  "news_heatmap",
  "news_velocity",
  "news_matrix",
  "news_pulse",
  "live_tv",
  "news_map",
  "predictions",
  "journal",
  "tasks",
]);

export function isNewsBridgePaneId(id: FreeformPaneId): boolean {
  return NEWS_BRIDGE_PANE_SET.has(id);
}

export function getTradePaneCatalogEntry(
  id: FreeformPaneId,
): TradePaneCatalogEntry | undefined {
  return TRADE_PANE_CATALOG.find((p) => p.id === id);
}

export interface TradeDockStackSpec {
  panes: FreeformPaneId[];
  heightPct?: number;
  /** Optional extra chart tile IDs (used by Multi-Chart blueprint). */
  chartTileIds?: string[];
}

export interface TradeDockColumnSpec {
  widthPct: number;
  stacks: TradeDockStackSpec[];
}

export interface TradeTerminalTemplateSpec {
  id: TradeTerminalTemplateId;
  labelKey: string;
  descriptionKey: string;
  /** True when selecting this template enters the modular Dockview cockpit. */
  modular: boolean;
  columns: TradeDockColumnSpec[];
}

export const TRADE_TERMINAL_TEMPLATES: readonly TradeTerminalTemplateSpec[] = [
  {
    id: "compact",
    labelKey: "Compact",
    descriptionKey: "Clean chart, bottom positions dock & right execution rail",
    modular: false,
    columns: [
      {
        widthPct: 74,
        stacks: [
          { panes: ["chart"], heightPct: 67 },
          { panes: ["positions"], heightPct: 33 },
        ],
      },
      {
        widthPct: 26,
        stacks: [
          { panes: ["ticket", "watchlist", "orderbook"], heightPct: 100 },
        ],
      },
    ],
  },
  {
    id: "scalper",
    labelKey: "Scalper",
    descriptionKey: "Chart, split Orderbook & Tape + fast execution ticket",
    modular: true,
    columns: [
      {
        widthPct: 52,
        stacks: [
          { panes: ["chart"], heightPct: 68 },
          { panes: ["positions"], heightPct: 32 },
        ],
      },
      {
        widthPct: 23,
        stacks: [
          { panes: ["orderbook"], heightPct: 54 },
          { panes: ["tape"], heightPct: 46 },
        ],
      },
      {
        widthPct: 25,
        stacks: [
          {
            panes: ["ticket", "orderflow", "watchlist", "options"],
            heightPct: 100,
          },
        ],
      },
    ],
  },
  {
    id: "macro",
    labelKey: "Macro",
    descriptionKey: "Chart with Calendar, Wire, Heatmap, Pulse & Ticket",
    modular: true,
    columns: [
      {
        widthPct: 48,
        stacks: [
          { panes: ["chart"], heightPct: 68 },
          { panes: ["positions"], heightPct: 32 },
        ],
      },
      {
        widthPct: 28,
        stacks: [
          { panes: ["calendar", "news_wire", "predictions"], heightPct: 52 },
          { panes: ["news_heatmap", "news_pulse", "live_tv"], heightPct: 48 },
        ],
      },
      {
        widthPct: 24,
        stacks: [{ panes: ["ticket", "watchlist"], heightPct: 100 }],
      },
    ],
  },
  {
    id: "multi_chart",
    labelKey: "Multi-Chart",
    descriptionKey: "4 synced charts with Positions & Ticket (add up to 18)",
    modular: true,
    columns: [
      {
        widthPct: 38,
        stacks: [
          { panes: ["chart"], heightPct: 36 },
          { panes: [], chartTileIds: ["tile-3"], heightPct: 36 },
          { panes: ["positions"], heightPct: 28 },
        ],
      },
      {
        widthPct: 38,
        stacks: [
          { panes: [], chartTileIds: ["tile-2"], heightPct: 50 },
          { panes: [], chartTileIds: ["tile-4"], heightPct: 50 },
        ],
      },
      {
        widthPct: 24,
        stacks: [
          { panes: ["ticket", "watchlist", "orderbook"], heightPct: 100 },
        ],
      },
    ],
  },
  {
    id: "ai_bots",
    labelKey: "AI & Bots",
    descriptionKey: "Chart with AI Copilot, Alerts, Tasks & Journal",
    modular: true,
    columns: [
      {
        widthPct: 48,
        stacks: [
          { panes: ["chart"], heightPct: 68 },
          { panes: ["positions"], heightPct: 32 },
        ],
      },
      {
        widthPct: 28,
        stacks: [
          { panes: ["copilot"], heightPct: 56 },
          { panes: ["alerts", "tasks", "journal"], heightPct: 44 },
        ],
      },
      {
        widthPct: 24,
        stacks: [{ panes: ["ticket", "objects", "watchlist"], heightPct: 100 }],
      },
    ],
  },
];

export function getTradeTerminalTemplate(
  id: TradeTerminalTemplateId | undefined,
): TradeTerminalTemplateSpec {
  return (
    TRADE_TERMINAL_TEMPLATES.find((tpl) => tpl.id === id) ??
    TRADE_TERMINAL_TEMPLATES[0]
  );
}

/**
 * Filter intel headlines for chart overlay pins according to the user's news overlay mode.
 * - "off": no pins
 * - "symbol": only headlines matching the active chart ticker
 * - "breaking": high-urgency / fast-lane headlines (matching symbol first, then global breaking)
 * - "all": recent headlines across all markets (symbol matches prioritized)
 */
export function filterChartIntelEvents(
  events: readonly IntelEvent[],
  symbol: string,
  mode: ChartTileNewsMode,
): IntelEvent[] {
  if (mode === "off" || events.length === 0) return [];
  if (mode === "symbol") {
    return matchEventsForSymbol([...events], symbol);
  }
  const isBreaking = (ev: IntelEvent): boolean => {
    const lane = (ev.lane ?? "").toLowerCase();
    const urgency = typeof ev.urgency === "number" ? ev.urgency : 0;
    const imp = typeof ev.importance === "number" ? ev.importance : 0;
    return lane === "fast" || urgency >= 0.7 || imp >= 70;
  };
  if (mode === "breaking") {
    const symBreaking = matchEventsForSymbol([...events], symbol).filter(
      isBreaking,
    );
    if (symBreaking.length > 0) return symBreaking;
    return events.filter(isBreaking).slice(0, 20);
  }
  // "all"
  const sym = matchEventsForSymbol([...events], symbol);
  const symIds = new Set(sym.map((e) => e.id));
  return [...sym, ...events.filter((e) => !symIds.has(e.id))].slice(0, 24);
}

export function filterEconomicCalendarEvents(
  events: readonly EconomicCalendarEvent[],
  impact: ChartTileCalendarImpact,
): EconomicCalendarEvent[] {
  if (impact === "high") {
    return events.filter(
      (ev) => (ev.impact ?? "").trim().toLowerCase() === "high",
    );
  }
  return [...events];
}

export interface SimpleSMCMarker {
  time: number;
  kind: "BOS" | "CHoCH";
  direction: "bull" | "bear";
  price: number;
}

/**
 * Causal swing-structure BOS / CHoCH detector for on-chart Structure (SMC) overlay.
 * Uses only past completed pivot highs/lows (`lookback` confirmed bars behind `i`).
 */
export function computeSimpleSMCMarkers(
  candles: readonly Candle[],
  lookback = 3,
): SimpleSMCMarker[] {
  if (candles.length < lookback * 2 + 4) return [];
  let lastSwingHigh = 0;
  let lastSwingLow = 0;
  let trend: "bull" | "bear" | "none" = "none";
  let highBroken = false;
  let lowBroken = false;
  const out: SimpleSMCMarker[] = [];

  for (let i = lookback * 2; i < candles.length; i++) {
    const pIdx = i - lookback;
    const pivot = candles[pIdx];
    let isHigh = true;
    let isLow = true;
    for (let k = pIdx - lookback; k <= pIdx + lookback; k++) {
      if (k === pIdx) continue;
      if (candles[k].high >= pivot.high) isHigh = false;
      if (candles[k].low <= pivot.low) isLow = false;
    }
    if (isHigh) {
      lastSwingHigh = pivot.high;
      highBroken = false;
    }
    if (isLow) {
      lastSwingLow = pivot.low;
      lowBroken = false;
    }
    const cur = candles[i];
    if (lastSwingHigh > 0 && !highBroken && cur.close > lastSwingHigh) {
      highBroken = true;
      const kind: "BOS" | "CHoCH" = trend === "bear" ? "CHoCH" : "BOS";
      trend = "bull";
      out.push({
        time: cur.time,
        kind,
        direction: "bull",
        price: lastSwingHigh,
      });
    } else if (lastSwingLow > 0 && !lowBroken && cur.close < lastSwingLow) {
      lowBroken = true;
      const kind: "BOS" | "CHoCH" = trend === "bull" ? "CHoCH" : "BOS";
      trend = "bear";
      out.push({
        time: cur.time,
        kind,
        direction: "bear",
        price: lastSwingLow,
      });
    }
  }
  return out.slice(-16);
}

export type DockDropAction = "allow" | "block" | "swap_groups" | "split_right";

/**
 * Decides how a dragged pane interacts with a target pane group:
 * - Never nest a dragged pane into another group's tab bar (users add tabs explicitly via the pane `+` button).
 * - Allow reordering tabs within the same group.
 * - Allow edge/side splits (`left`/`right`/`top`/`bottom`/`edge`) to occupy an adjacent slot.
 * - On center drop over another group, swap slots 1:1 (if solo) or split beside it (if extracted from a tabbed group).
 */
export function resolveDockDropAction(params: {
  kind: "tab" | "header_space" | "content" | "edge";
  position: string;
  sameGroup: boolean;
  sourcePanelCount: number;
}): DockDropAction {
  if (params.kind === "edge") return "allow";
  if (params.sameGroup) {
    return params.kind === "tab" ? "allow" : "block";
  }
  if (params.kind === "tab" || params.kind === "header_space") {
    return "block";
  }
  if (
    params.position === "left" ||
    params.position === "right" ||
    params.position === "top" ||
    params.position === "bottom"
  ) {
    return "allow";
  }
  if (params.position === "center") {
    return params.sourcePanelCount <= 1 ? "swap_groups" : "split_right";
  }
  return "block";
}
