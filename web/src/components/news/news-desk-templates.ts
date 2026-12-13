import { baseTickerFromSymbol, type IntelEvent } from "../../news";
import type { WatchlistItem } from "../../market-data";
import {
  clampGridInt,
  compactGridVertically as sharedCompactGridVertically,
  findFreeGridSlot as sharedFindFreeGridSlot,
  gridPanesOverlap,
  moveGridPane as sharedMoveGridPane,
  removeGridPaneWithSiblingExpand,
  resizeGridPane as sharedResizeGridPane,
  TERMINAL_GRID_COLS,
  TERMINAL_GRID_VIEWPORT_ROWS,
} from "../terminal/terminal-grid-math";

export type NewsTopicKey =
  | "all"
  | "markets"
  | "crypto"
  | "macro"
  | "equities"
  | "commodities"
  | "geo"
  | "predictions";

export type NewsPaneKind =
  | "heatmap"
  | "matrix"
  | "scatter"
  | "map"
  | "wire"
  | "story"
  | "watchlist"
  | "predictions"
  | "arbitrage"
  | "livetv"
  | "pulse"
  | "breadth"
  | "calendar"
  | "screener"
  | "seasonality"
  | "defi"
  | "study"
  | "workflows"
  | "trade_chart"
  | "trade_ticket"
  | "trade_positions"
  | "trade_orderbook"
  | "trade_tape"
  | "trade_alerts"
  | "trade_copilot";

export type PaneColSpan = 3 | 4 | 6 | 8 | 12;
export type PaneRowSpan = 1 | 2 | 3;
export type PaneScopeMode = "desk" | "pinned";

export const GRID_COLS = TERMINAL_GRID_COLS;
export const GRID_VIEWPORT_ROWS = TERMINAL_GRID_VIEWPORT_ROWS;
export const MIN_PANE_W = 4;
export const MIN_PANE_H = 4;

const NEWS_GRID_BOUNDS = {
  cols: GRID_COLS,
  minW: MIN_PANE_W,
  minH: MIN_PANE_H,
  maxRows: 48,
};

export function isNewsTradeBridgeKind(kind: NewsPaneKind): boolean {
  return kind.startsWith("trade_");
}

export interface NewsPaneTab {
  tabId: string;
  kind: NewsPaneKind;
  title?: string;
  scopeMode: PaneScopeMode;
  pinnedTopic?: NewsTopicKey;
  pinnedRegion?: string;
  pinnedLane?: "" | "fast" | "broad";
  pinnedWatchlistSection?: string;
  pinnedPredVenue?: "" | "polymarket";
}

export interface NewsPaneInstance {
  instanceId: string;
  kind: NewsPaneKind;
  title?: string;
  x: number;
  y: number;
  w: number;
  h: number;
  colSpan: PaneColSpan;
  rowSpan: PaneRowSpan;
  scopeMode: PaneScopeMode;
  pinnedTopic?: NewsTopicKey;
  pinnedRegion?: string;
  pinnedLane?: "" | "fast" | "broad";
  pinnedWatchlistSection?: string;
  pinnedPredVenue?: "" | "polymarket";
  /** Optional manual tab stack inside this tile (only created when user clicks + inside a pane). */
  tabs?: NewsPaneTab[];
  activeTabId?: string;
}

export interface NewsDeskWorkspace {
  id: string;
  name: string;
  templateId: string;
  topic: NewsTopicKey;
  autoPacks: string[];
  panes: NewsPaneInstance[];
}

export interface NewsDeskTemplate {
  id: string;
  name: string;
  topic: NewsTopicKey;
  autoPacks: string[];
  panes: Omit<NewsPaneInstance, "instanceId">[];
}

export interface NewsPaneCatalogEntry {
  kind: NewsPaneKind;
  label: string;
  shortLabel: string;
  group: "visuals" | "streams" | "markets" | "trading" | "automation";
  defaultW: number;
  defaultH: number;
  defaultColSpan: PaneColSpan;
  defaultRowSpan: PaneRowSpan;
  supportsTopicPin: boolean;
  supportsRegionPin?: boolean;
  supportsLanePin?: boolean;
  supportsWatchlistPin?: boolean;
  supportsVenuePin?: boolean;
}

export const BENTO_STORAGE_KEY = "fased.news.terminal.grid.v5";
export const CUSTOM_TEMPLATES_STORAGE_KEY = "fased.news.custom.templates.v1";
export const AUTO_PACKS_STORAGE_KEY = "fased.news.bento.autopacks.v1";

export const MARKET_TAPE_SYMBOLS_BY_TOPIC: Readonly<
  Record<NewsTopicKey, readonly string[]>
> = {
  all: ["SP500", "NDQ100", "DXY", "TLT", "XAU", "OIL", "BTC", "ETH"],
  markets: ["SP500", "NDQ100", "DXY", "TLT", "XAU", "OIL", "BTC", "ETH"],
  macro: ["DXY", "TLT", "SP500", "NDQ100", "XAU", "OIL", "BTC", "EUR"],
  crypto: ["BTC", "ETH", "SOL", "HYPE", "LINK", "ARB", "SUI", "DOGE"],
  equities: ["NVDA", "MSFT", "AAPL", "META", "GOOGL", "AMZN", "TSLA", "COIN"],
  commodities: ["XAU", "XAG", "OIL", "NATGAS", "COPPER", "DXY", "BTC"],
  geo: ["XAU", "OIL", "DXY", "BTC"],
  predictions: ["BTC", "SP500", "XAU"],
};

export function getMarketTapeSymbolsForTopic(
  topic: NewsTopicKey,
): readonly string[] {
  return (
    MARKET_TAPE_SYMBOLS_BY_TOPIC[topic] ?? MARKET_TAPE_SYMBOLS_BY_TOPIC.all
  );
}

export function topicUsesPredictionTape(topic: NewsTopicKey): boolean {
  return topic === "predictions" || topic === "geo";
}

export const VALID_COL_SPANS: readonly PaneColSpan[] = [3, 4, 6, 8, 12];
export const VALID_ROW_SPANS: readonly PaneRowSpan[] = [1, 2, 3];

export const NEWS_TOPIC_OPTIONS: ReadonlyArray<{
  id: NewsTopicKey;
  label: string;
}> = [
  { id: "all", label: "All" },
  { id: "markets", label: "Markets" },
  { id: "crypto", label: "Crypto" },
  { id: "macro", label: "Macro" },
  { id: "equities", label: "Equities & AI" },
  { id: "commodities", label: "Commodities" },
  { id: "geo", label: "Geo" },
  { id: "predictions", label: "Predictions" },
];

export const NEWS_PANE_CATALOG: readonly NewsPaneCatalogEntry[] = [
  {
    kind: "heatmap",
    label: "Market & Sentiment Heatmap",
    shortLabel: "Heatmap",
    group: "visuals",
    defaultW: 7,
    defaultH: 12,
    defaultColSpan: 6,
    defaultRowSpan: 2,
    supportsTopicPin: true,
  },
  {
    kind: "matrix",
    label: "Asset × Catalyst Matrix",
    shortLabel: "Matrix",
    group: "visuals",
    defaultW: 9,
    defaultH: 8,
    defaultColSpan: 6,
    defaultRowSpan: 1,
    supportsTopicPin: true,
  },
  {
    kind: "scatter",
    label: "Narrative Velocity",
    shortLabel: "Velocity",
    group: "visuals",
    defaultW: 10,
    defaultH: 8,
    defaultColSpan: 6,
    defaultRowSpan: 1,
    supportsTopicPin: true,
  },
  {
    kind: "map",
    label: "Situation Map",
    shortLabel: "Map",
    group: "visuals",
    defaultW: 8,
    defaultH: 13,
    defaultColSpan: 6,
    defaultRowSpan: 2,
    supportsTopicPin: true,
    supportsRegionPin: true,
  },
  {
    kind: "pulse",
    label: "4D Pulse & Risk",
    shortLabel: "Pulse",
    group: "visuals",
    defaultW: 7,
    defaultH: 7,
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: true,
  },
  {
    kind: "breadth",
    label: "Narrative Breadth",
    shortLabel: "Breadth",
    group: "visuals",
    defaultW: 8,
    defaultH: 8,
    defaultColSpan: 6,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "wire",
    label: "News Wire",
    shortLabel: "Wire",
    group: "streams",
    defaultW: 10,
    defaultH: 16,
    defaultColSpan: 4,
    defaultRowSpan: 2,
    supportsTopicPin: true,
    supportsRegionPin: true,
    supportsLanePin: true,
  },
  {
    kind: "story",
    label: "Story Card",
    shortLabel: "Story",
    group: "streams",
    defaultW: 8,
    defaultH: 12,
    defaultColSpan: 4,
    defaultRowSpan: 2,
    supportsTopicPin: false,
  },
  {
    kind: "livetv",
    label: "Global Live TV",
    shortLabel: "Live TV",
    group: "streams",
    defaultW: 8,
    defaultH: 10,
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "study",
    label: "Event Study",
    shortLabel: "Study",
    group: "streams",
    defaultW: 12,
    defaultH: 12,
    defaultColSpan: 8,
    defaultRowSpan: 2,
    supportsTopicPin: false,
  },
  {
    kind: "watchlist",
    label: "Tradable Watchlist",
    shortLabel: "Watchlist",
    group: "markets",
    defaultW: 7,
    defaultH: 11,
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: true,
    supportsWatchlistPin: true,
  },
  {
    kind: "predictions",
    label: "Live Predictions",
    shortLabel: "Predictions",
    group: "markets",
    defaultW: 7,
    defaultH: 9,
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: true,
  },
  {
    kind: "calendar",
    label: "Macro Calendar",
    shortLabel: "Calendar",
    group: "markets",
    defaultW: 7,
    defaultH: 8,
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "screener",
    label: "Perps & Screener",
    shortLabel: "Screener",
    group: "markets",
    defaultW: 10,
    defaultH: 8,
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "seasonality",
    label: "Seasonality",
    shortLabel: "Season",
    group: "markets",
    defaultW: 8,
    defaultH: 9,
    defaultColSpan: 6,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "defi",
    label: "DeFi TVL & Flows",
    shortLabel: "DeFi",
    group: "markets",
    defaultW: 7,
    defaultH: 8,
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "workflows",
    label: "News Workflows",
    shortLabel: "Tasks",
    group: "automation",
    defaultW: 7,
    defaultH: 10,
    defaultColSpan: 6,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "trade_chart",
    label: "Chart",
    shortLabel: "Chart",
    group: "trading",
    defaultW: 12,
    defaultH: 13,
    defaultColSpan: 6,
    defaultRowSpan: 2,
    supportsTopicPin: false,
  },
  {
    kind: "trade_ticket",
    label: "Order Ticket",
    shortLabel: "Ticket",
    group: "trading",
    defaultW: 6,
    defaultH: 16,
    defaultColSpan: 4,
    defaultRowSpan: 2,
    supportsTopicPin: false,
  },
  {
    kind: "trade_positions",
    label: "Positions",
    shortLabel: "Positions",
    group: "trading",
    defaultW: 12,
    defaultH: 9,
    defaultColSpan: 6,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "trade_orderbook",
    label: "Orderbook",
    shortLabel: "Orderbook",
    group: "trading",
    defaultW: 6,
    defaultH: 12,
    defaultColSpan: 4,
    defaultRowSpan: 2,
    supportsTopicPin: false,
  },
  {
    kind: "trade_tape",
    label: "Tape",
    shortLabel: "Tape",
    group: "trading",
    defaultW: 6,
    defaultH: 10,
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "trade_alerts",
    label: "Price Alerts",
    shortLabel: "Alerts",
    group: "trading",
    defaultW: 6,
    defaultH: 10,
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "trade_copilot",
    label: "AI Copilot",
    shortLabel: "Copilot",
    group: "trading",
    defaultW: 7,
    defaultH: 12,
    defaultColSpan: 4,
    defaultRowSpan: 2,
    supportsTopicPin: false,
  },
];

const CATALOG_BY_KIND = new Map<NewsPaneKind, NewsPaneCatalogEntry>(
  NEWS_PANE_CATALOG.map((e) => [e.kind, e]),
);

export function getPaneCatalogEntry(kind: NewsPaneKind): NewsPaneCatalogEntry {
  return CATALOG_BY_KIND.get(kind) ?? NEWS_PANE_CATALOG[0];
}

function tplPane(
  kind: NewsPaneKind,
  x: number,
  y: number,
  w: number,
  h: number,
): Omit<NewsPaneInstance, "instanceId"> {
  const meta = getPaneCatalogEntry(kind);
  return {
    kind,
    x,
    y,
    w,
    h,
    colSpan: snapColSpan(Math.round(w / 2)),
    rowSpan: snapRowSpan(h / 8),
    scopeMode: "desk",
    ...(meta.defaultColSpan ? {} : {}),
  };
}

// Every Desk Template uses 100% INDIVIDUAL visible panes (ZERO hidden tabs!)
// packed tightly onto a 24x24 viewport grid so all 17 catalog panes are featured across the 8 desks.
export const NEWS_DESK_TEMPLATES: readonly NewsDeskTemplate[] = [
  {
    id: "markets-command",
    name: "Markets",
    topic: "all",
    autoPacks: ["core-macro", "crypto-fast-lane", "prediction-odds"],
    panes: [
      tplPane("heatmap", 0, 0, 7, 13),
      tplPane("watchlist", 0, 13, 7, 11),
      tplPane("wire", 7, 0, 10, 16),
      tplPane("scatter", 7, 16, 5, 8),
      tplPane("livetv", 12, 16, 5, 8),
      tplPane("predictions", 17, 0, 7, 9),
      tplPane("calendar", 17, 9, 7, 8),
      tplPane("pulse", 17, 17, 7, 7),
    ],
  },
  {
    id: "crypto-alpha",
    name: "Crypto",
    topic: "crypto",
    autoPacks: ["crypto-fast-lane", "telegram-breaking", "prediction-odds"],
    panes: [
      tplPane("heatmap", 0, 0, 7, 13),
      tplPane("watchlist", 0, 13, 7, 11),
      tplPane("wire", 7, 0, 10, 16),
      tplPane("screener", 7, 16, 10, 8),
      tplPane("predictions", 17, 0, 7, 9),
      tplPane("defi", 17, 9, 7, 8),
      tplPane("pulse", 17, 17, 7, 7),
    ],
  },
  {
    id: "macro-rates",
    name: "Macro",
    topic: "macro",
    autoPacks: ["core-macro", "sec-filings", "prediction-odds"],
    panes: [
      tplPane("calendar", 0, 0, 7, 13),
      tplPane("watchlist", 0, 13, 7, 11),
      tplPane("wire", 7, 0, 10, 15),
      tplPane("study", 7, 15, 5, 9),
      tplPane("breadth", 12, 15, 5, 9),
      tplPane("predictions", 17, 0, 7, 8),
      tplPane("livetv", 17, 8, 7, 8),
      tplPane("pulse", 17, 16, 7, 8),
    ],
  },
  {
    id: "equities-ai",
    name: "Equities",
    topic: "equities",
    autoPacks: ["equities-wires", "ai-semis-tech", "sec-filings", "core-macro"],
    panes: [
      tplPane("heatmap", 0, 0, 7, 13),
      tplPane("watchlist", 0, 13, 7, 11),
      tplPane("wire", 7, 0, 10, 16),
      tplPane("scatter", 7, 16, 10, 8),
      tplPane("story", 17, 0, 7, 10),
      tplPane("calendar", 17, 10, 7, 7),
      tplPane("breadth", 17, 17, 7, 7),
    ],
  },
  {
    id: "commodities-energy",
    name: "Commodities",
    topic: "commodities",
    autoPacks: ["commodities-metals", "geo-energy", "core-macro"],
    panes: [
      tplPane("map", 0, 0, 8, 14),
      tplPane("watchlist", 0, 14, 8, 10),
      tplPane("wire", 8, 0, 9, 15),
      tplPane("matrix", 8, 15, 9, 9),
      tplPane("calendar", 17, 0, 7, 8),
      tplPane("seasonality", 17, 8, 7, 8),
      tplPane("predictions", 17, 16, 7, 8),
    ],
  },
  {
    id: "geo-war-room",
    name: "Geo",
    topic: "geo",
    autoPacks: [
      "geo-energy",
      "telegram-osint-geo",
      "telegram-breaking",
      "prediction-odds",
    ],
    panes: [
      tplPane("map", 0, 0, 8, 14),
      tplPane("livetv", 0, 14, 8, 10),
      tplPane("wire", 8, 0, 9, 15),
      tplPane("story", 8, 15, 9, 9),
      tplPane("predictions", 17, 0, 7, 14),
      tplPane("pulse", 17, 14, 7, 10),
    ],
  },
  {
    id: "prediction-markets",
    name: "Predictions",
    topic: "predictions",
    autoPacks: ["prediction-odds", "core-macro", "crypto-fast-lane"],
    panes: [
      tplPane("predictions", 0, 0, 8, 15),
      tplPane("watchlist", 0, 15, 8, 9),
      tplPane("wire", 8, 0, 9, 15),
      tplPane("study", 8, 15, 9, 9),
      tplPane("heatmap", 17, 0, 7, 9),
      tplPane("pulse", 17, 9, 7, 7),
      tplPane("workflows", 17, 16, 7, 8),
    ],
  },
  {
    id: "custom-blank",
    name: "Custom",
    topic: "all",
    autoPacks: [],
    panes: [
      tplPane("wire", 0, 0, 14, 24),
      tplPane("heatmap", 14, 0, 10, 9),
      tplPane("watchlist", 14, 9, 10, 8),
      tplPane("livetv", 14, 17, 10, 7),
    ],
  },
];

export function createWorkspaceFromTemplate(
  templateId: string,
): NewsDeskWorkspace {
  const tpl =
    NEWS_DESK_TEMPLATES.find((t) => t.id === templateId) ??
    NEWS_DESK_TEMPLATES[0];
  return {
    id: tpl.id,
    name: tpl.name,
    templateId: tpl.id,
    topic: tpl.topic,
    autoPacks: [...tpl.autoPacks],
    panes: tpl.panes.map((p, idx) => ({
      ...p,
      instanceId: `${tpl.id}-${p.kind}-${idx + 1}`,
    })),
  };
}

export interface NewsDeskStore {
  activeDeskId: string;
  desks: Record<string, NewsDeskWorkspace>;
}

export function createDefaultDeskStore(): NewsDeskStore {
  const desks: Record<string, NewsDeskWorkspace> = {};
  for (const tpl of NEWS_DESK_TEMPLATES) {
    desks[tpl.id] = createWorkspaceFromTemplate(tpl.id);
  }
  return {
    activeDeskId: "markets-command",
    desks,
  };
}

export function snapColSpan(rawCols: number): PaneColSpan {
  let best: PaneColSpan = 6;
  let bestDist = Infinity;
  for (const cand of VALID_COL_SPANS) {
    const d = Math.abs(cand - rawCols);
    if (d < bestDist) {
      bestDist = d;
      best = cand;
    }
  }
  return best;
}

export function snapRowSpan(rawRows: number): PaneRowSpan {
  if (rawRows <= 1.45) return 1;
  if (rawRows <= 2.45) return 2;
  return 3;
}

export function panesOverlap(
  a: Pick<NewsPaneInstance, "x" | "y" | "w" | "h">,
  b: Pick<NewsPaneInstance, "x" | "y" | "w" | "h">,
): boolean {
  return gridPanesOverlap(a, b);
}

export function compactGridVertically(
  panes: NewsPaneInstance[],
  pinnedId?: string,
): NewsPaneInstance[] {
  return sharedCompactGridVertically(panes, pinnedId, NEWS_GRID_BOUNDS);
}

export function findFreeGridSlot(
  panes: NewsPaneInstance[],
  w: number,
  h: number,
): { x: number; y: number } {
  return sharedFindFreeGridSlot(panes, w, h, NEWS_GRID_BOUNDS);
}

export function movePaneOnGrid(
  panes: NewsPaneInstance[],
  instanceId: string,
  rawX: number,
  rawY: number,
  swapTargetId?: string,
): NewsPaneInstance[] {
  const moved = sharedMoveGridPane(
    panes,
    instanceId,
    rawX,
    rawY,
    swapTargetId,
    NEWS_GRID_BOUNDS,
  );
  return moved.map((p) => ({
    ...p,
    colSpan: snapColSpan(Math.round(p.w / 2)),
    rowSpan: snapRowSpan(p.h / 8),
  }));
}

export function resizePaneOnGrid(
  panes: NewsPaneInstance[],
  instanceId: string,
  rawW: number,
  rawH: number,
): NewsPaneInstance[] {
  const resized = sharedResizeGridPane(
    panes,
    instanceId,
    rawW,
    rawH,
    NEWS_GRID_BOUNDS,
  );
  return resized.map((p) => ({
    ...p,
    colSpan: snapColSpan(Math.round(p.w / 2)),
    rowSpan: snapRowSpan(p.h / 8),
  }));
}

export function loadDeskStore(): NewsDeskStore {
  const fallback = createDefaultDeskStore();
  try {
    const raw = localStorage.getItem(BENTO_STORAGE_KEY);
    if (!raw) return fallback;
    const parsed = JSON.parse(raw) as Partial<NewsDeskStore>;
    if (!parsed || typeof parsed !== "object" || !parsed.desks) {
      return fallback;
    }
    const merged: Record<string, NewsDeskWorkspace> = { ...fallback.desks };
    for (const [id, ws] of Object.entries(parsed.desks)) {
      if (
        ws &&
        typeof ws === "object" &&
        typeof ws.name === "string" &&
        Array.isArray(ws.panes) &&
        ws.panes.length > 0
      ) {
        const cleanPanes: NewsPaneInstance[] = ws.panes
          .filter(
            (p) =>
              p &&
              typeof p.instanceId === "string" &&
              CATALOG_BY_KIND.has(p.kind) &&
              typeof p.x === "number" &&
              typeof p.y === "number" &&
              typeof p.w === "number" &&
              typeof p.h === "number",
          )
          .map((p) => {
            const rawTabs = Array.isArray(p.tabs)
              ? p.tabs.filter(
                  (tb): tb is NewsPaneTab =>
                    Boolean(tb) &&
                    typeof tb.tabId === "string" &&
                    CATALOG_BY_KIND.has(tb.kind),
                )
              : [];
            const cleanTabs =
              rawTabs.length > 1
                ? rawTabs.map((tb) => ({
                    ...tb,
                    scopeMode: (tb.scopeMode === "pinned"
                      ? "pinned"
                      : "desk") as PaneScopeMode,
                  }))
                : undefined;
            const activeTabId =
              cleanTabs &&
              typeof p.activeTabId === "string" &&
              cleanTabs.some((tb) => tb.tabId === p.activeTabId)
                ? p.activeTabId
                : cleanTabs?.[0]?.tabId;
            return {
              ...p,
              x: clampGridInt(p.x, 0, GRID_COLS - MIN_PANE_W),
              y: Math.max(0, Math.round(p.y)),
              w: clampGridInt(p.w, MIN_PANE_W, GRID_COLS),
              h: clampGridInt(p.h, MIN_PANE_H, 48),
              colSpan: snapColSpan(p.colSpan),
              rowSpan: snapRowSpan(p.rowSpan),
              scopeMode: (p.scopeMode === "pinned"
                ? "pinned"
                : "desk") as PaneScopeMode,
              tabs: cleanTabs,
              activeTabId,
            };
          });
        if (cleanPanes.length > 0) {
          const tplMatch = NEWS_DESK_TEMPLATES.find(
            (t) => t.id === (ws.templateId || id),
          );
          merged[id] = {
            id,
            name: tplMatch ? tplMatch.name : ws.name,
            templateId: ws.templateId || id,
            topic: ws.topic || "all",
            autoPacks: Array.isArray(ws.autoPacks) ? ws.autoPacks : [],
            panes: compactGridVertically(cleanPanes),
          };
        }
      }
    }
    const activeDeskId =
      parsed.activeDeskId && merged[parsed.activeDeskId]
        ? parsed.activeDeskId
        : fallback.activeDeskId;
    return { activeDeskId, desks: merged };
  } catch {
    return fallback;
  }
}

export function saveDeskStore(store: NewsDeskStore): void {
  try {
    localStorage.setItem(BENTO_STORAGE_KEY, JSON.stringify(store));
  } catch {}
}

export function loadCustomNewsTemplates(): NewsDeskTemplate[] {
  try {
    const raw = localStorage.getItem(CUSTOM_TEMPLATES_STORAGE_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (t): t is NewsDeskTemplate =>
        Boolean(t) &&
        typeof t === "object" &&
        typeof t.id === "string" &&
        typeof t.name === "string" &&
        Array.isArray(t.panes) &&
        t.panes.length > 0,
    );
  } catch {
    return [];
  }
}

export function saveCustomNewsTemplates(templates: NewsDeskTemplate[]): void {
  try {
    localStorage.setItem(
      CUSTOM_TEMPLATES_STORAGE_KEY,
      JSON.stringify(templates.slice(0, 24)),
    );
  } catch {}
}

export function createCustomNewsTemplate(
  name: string,
  desk: NewsDeskWorkspace,
): NewsDeskTemplate {
  const cleanName = name.trim().slice(0, 48) || desk.name;
  return {
    id: `custom-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
    name: cleanName,
    topic: desk.topic,
    autoPacks: [...desk.autoPacks],
    panes: desk.panes.map(({ instanceId: _id, ...rest }) => ({ ...rest })),
  };
}

export function readAutoPacksPref(): boolean {
  try {
    const v = localStorage.getItem(AUTO_PACKS_STORAGE_KEY);
    return v === null ? true : v === "1";
  } catch {
    return true;
  }
}

export function writeAutoPacksPref(enabled: boolean): void {
  try {
    localStorage.setItem(AUTO_PACKS_STORAGE_KEY, enabled ? "1" : "0");
  } catch {}
}

export function reorderPanes(
  panes: NewsPaneInstance[],
  fromId: string,
  toId: string,
): NewsPaneInstance[] {
  if (!fromId || !toId || fromId === toId) return panes;
  const fromIdx = panes.findIndex((p) => p.instanceId === fromId);
  const toIdx = panes.findIndex((p) => p.instanceId === toId);
  if (fromIdx < 0 || toIdx < 0) return panes;
  const next = [...panes];
  const [moved] = next.splice(fromIdx, 1);
  next.splice(toIdx, 0, moved);
  return next;
}

export function resizePane(
  panes: NewsPaneInstance[],
  instanceId: string,
  colSpan: PaneColSpan,
  rowSpan: PaneRowSpan,
): NewsPaneInstance[] {
  return panes.map((p) =>
    p.instanceId === instanceId ? { ...p, colSpan, rowSpan } : p,
  );
}

export function panePrimaryTab(pane: NewsPaneInstance): NewsPaneTab {
  return {
    tabId: `${pane.instanceId}-t1`,
    kind: pane.kind,
    title: pane.title,
    scopeMode: pane.scopeMode,
    pinnedTopic: pane.pinnedTopic,
    pinnedRegion: pane.pinnedRegion,
    pinnedLane: pane.pinnedLane,
    pinnedWatchlistSection: pane.pinnedWatchlistSection,
    pinnedPredVenue: pane.pinnedPredVenue,
  };
}

export function getPaneTabs(pane: NewsPaneInstance): NewsPaneTab[] {
  if (pane.tabs && pane.tabs.length > 0) {
    return pane.tabs;
  }
  return [panePrimaryTab(pane)];
}

export function resolveActivePaneTab(pane: NewsPaneInstance): NewsPaneInstance {
  if (!pane.tabs || pane.tabs.length <= 1) return pane;
  const active =
    pane.tabs.find((tb) => tb.tabId === pane.activeTabId) ?? pane.tabs[0];
  if (!active) return pane;
  return {
    ...pane,
    kind: active.kind,
    title: active.title,
    scopeMode: active.scopeMode,
    pinnedTopic: active.pinnedTopic,
    pinnedRegion: active.pinnedRegion,
    pinnedLane: active.pinnedLane,
    pinnedWatchlistSection: active.pinnedWatchlistSection,
    pinnedPredVenue: active.pinnedPredVenue,
  };
}

export function addTabToPane(
  panes: NewsPaneInstance[],
  instanceId: string,
  kind: NewsPaneKind,
  overrides: Partial<Omit<NewsPaneTab, "tabId" | "kind">> = {},
): NewsPaneInstance[] {
  return panes.map((p) => {
    if (p.instanceId !== instanceId) return p;
    const existing = getPaneTabs(p);
    let seq = existing.length + 1;
    let tabId = `${instanceId}-t${seq}`;
    while (existing.some((tb) => tb.tabId === tabId)) {
      seq += 1;
      tabId = `${instanceId}-t${seq}`;
    }
    const created: NewsPaneTab = {
      tabId,
      kind,
      scopeMode: overrides.scopeMode ?? "desk",
      ...overrides,
    };
    return {
      ...p,
      tabs: [...existing, created],
      activeTabId: created.tabId,
    };
  });
}

export function selectPaneTab(
  panes: NewsPaneInstance[],
  instanceId: string,
  tabId: string,
): NewsPaneInstance[] {
  return panes.map((p) => {
    if (p.instanceId !== instanceId || !p.tabs || p.tabs.length <= 1) return p;
    if (!p.tabs.some((tb) => tb.tabId === tabId)) return p;
    return { ...p, activeTabId: tabId };
  });
}

export function removePaneTab(
  panes: NewsPaneInstance[],
  instanceId: string,
  tabId: string,
): NewsPaneInstance[] {
  const target = panes.find((p) => p.instanceId === instanceId);
  if (!target) return panes;
  const existing = getPaneTabs(target);
  const remaining = existing.filter((tb) => tb.tabId !== tabId);
  if (remaining.length === 0) {
    return removePaneInstance(panes, instanceId);
  }
  return panes.map((p) => {
    if (p.instanceId !== instanceId) return p;
    if (remaining.length === 1) {
      const only = remaining[0];
      return {
        ...p,
        kind: only.kind,
        title: only.title,
        scopeMode: only.scopeMode,
        pinnedTopic: only.pinnedTopic,
        pinnedRegion: only.pinnedRegion,
        pinnedLane: only.pinnedLane,
        pinnedWatchlistSection: only.pinnedWatchlistSection,
        pinnedPredVenue: only.pinnedPredVenue,
        tabs: undefined,
        activeTabId: undefined,
      };
    }
    const nextActive =
      p.activeTabId === tabId ? remaining[0].tabId : p.activeTabId;
    return {
      ...p,
      tabs: remaining,
      activeTabId: nextActive,
    };
  });
}

export function updatePaneConfig(
  panes: NewsPaneInstance[],
  instanceId: string,
  patch: Partial<NewsPaneInstance>,
): NewsPaneInstance[] {
  return panes.map((p) => {
    if (p.instanceId !== instanceId) return p;
    if (p.tabs && p.tabs.length > 1) {
      const activeId = p.activeTabId ?? p.tabs[0].tabId;
      const nextTabs = p.tabs.map((tb) =>
        tb.tabId === activeId
          ? {
              ...tb,
              ...(patch.scopeMode !== undefined
                ? { scopeMode: patch.scopeMode }
                : {}),
              ...(patch.pinnedTopic !== undefined
                ? { pinnedTopic: patch.pinnedTopic }
                : {}),
              ...(patch.pinnedRegion !== undefined
                ? { pinnedRegion: patch.pinnedRegion }
                : {}),
              ...(patch.pinnedLane !== undefined
                ? { pinnedLane: patch.pinnedLane }
                : {}),
              ...(patch.pinnedWatchlistSection !== undefined
                ? { pinnedWatchlistSection: patch.pinnedWatchlistSection }
                : {}),
              ...(patch.pinnedPredVenue !== undefined
                ? { pinnedPredVenue: patch.pinnedPredVenue }
                : {}),
            }
          : tb,
      );
      return { ...p, ...patch, tabs: nextTabs };
    }
    return { ...p, ...patch };
  });
}

export function removePaneInstance(
  panes: NewsPaneInstance[],
  instanceId: string,
): NewsPaneInstance[] {
  return removeGridPaneWithSiblingExpand(panes, instanceId, NEWS_GRID_BOUNDS);
}

export function addPaneInstance(
  panes: NewsPaneInstance[],
  kind: NewsPaneKind,
  overrides: Partial<Omit<NewsPaneInstance, "instanceId" | "kind">> = {},
): NewsPaneInstance[] {
  const meta = getPaneCatalogEntry(kind);
  let seq = panes.filter((p) => p.kind === kind).length + 1;
  let instanceId = `pane-${kind}-${seq}`;
  while (panes.some((p) => p.instanceId === instanceId)) {
    seq += 1;
    instanceId = `pane-${kind}-${seq}`;
  }
  const w = clampGridInt(overrides.w ?? meta.defaultW, MIN_PANE_W, GRID_COLS);
  const h = clampGridInt(overrides.h ?? meta.defaultH, MIN_PANE_H, 48);
  const slot =
    typeof overrides.x === "number" && typeof overrides.y === "number"
      ? {
          x: clampGridInt(overrides.x, 0, GRID_COLS - w),
          y: Math.max(0, overrides.y),
        }
      : findFreeGridSlot(panes, w, h);
  const created: NewsPaneInstance = {
    instanceId,
    kind,
    x: slot.x,
    y: slot.y,
    w,
    h,
    colSpan: overrides.colSpan ?? meta.defaultColSpan,
    rowSpan: overrides.rowSpan ?? meta.defaultRowSpan,
    scopeMode: overrides.scopeMode ?? "desk",
    ...overrides,
  };
  return compactGridVertically([...panes, created]);
}

export function resolveEffectiveTopic(
  deskTopic: NewsTopicKey,
  pane: NewsPaneInstance,
): NewsTopicKey {
  if (pane.scopeMode === "pinned") {
    return pane.pinnedTopic ?? deskTopic;
  }
  return deskTopic;
}

export function topicLabelKey(topic: NewsTopicKey): string {
  return NEWS_TOPIC_OPTIONS.find((o) => o.id === topic)?.label ?? "All";
}

export function filterWatchlistForTopic(
  items: WatchlistItem[],
  topic: NewsTopicKey,
  explicitSection?: string,
): WatchlistItem[] {
  if (explicitSection && explicitSection !== "All") {
    return items.filter((it) => it.section === explicitSection);
  }
  switch (topic) {
    case "crypto":
      return items.filter((it) => it.section === "Crypto");
    case "equities":
      return items.filter(
        (it) => it.section === "Stocks" || it.section === "Indices",
      );
    case "commodities":
      return items.filter(
        (it) => it.section === "Commodities" || it.section === "Forex",
      );
    case "macro":
      return items.filter((it) => {
        const base = baseTickerFromSymbol(it.symbol);
        return (
          it.section === "Indices" ||
          it.section === "Forex" ||
          base === "GOLD" ||
          base === "XAU" ||
          base === "BTC"
        );
      });
    case "geo":
      return items.filter((it) => {
        const base = baseTickerFromSymbol(it.symbol);
        return (
          it.section === "Commodities" ||
          it.section === "Forex" ||
          base === "GOLD" ||
          base === "XAU" ||
          base === "USOIL" ||
          base === "CL" ||
          base === "BTC"
        );
      });
    default:
      return items;
  }
}

export function filterSymbolsForTopic(
  watchlistItems: WatchlistItem[],
  topicEvents: IntelEvent[],
  topic: NewsTopicKey,
): Set<string> | undefined {
  if (topic === "all" || topic === "markets" || topic === "predictions") {
    return undefined;
  }
  const set = new Set<string>();
  for (const item of filterWatchlistForTopic(watchlistItems, topic)) {
    const base = baseTickerFromSymbol(item.symbol);
    if (base) set.add(base);
  }
  for (const ev of topicEvents) {
    for (const tk of ev.tickers ?? []) {
      const base = baseTickerFromSymbol(tk);
      if (base) set.add(base);
    }
  }
  return set.size > 0 ? set : undefined;
}
