import { baseTickerFromSymbol, type IntelEvent } from "../../news";
import type { WatchlistItem } from "../../market-data";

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
  | "workflows";

export type PaneColSpan = 3 | 4 | 6 | 8 | 12;
export type PaneRowSpan = 1 | 2 | 3;
export type PaneScopeMode = "desk" | "pinned";

export interface NewsPaneInstance {
  instanceId: string;
  kind: NewsPaneKind;
  title?: string;
  colSpan: PaneColSpan;
  rowSpan: PaneRowSpan;
  scopeMode: PaneScopeMode;
  pinnedTopic?: NewsTopicKey;
  pinnedRegion?: string;
  pinnedLane?: "" | "fast" | "broad";
  pinnedWatchlistSection?: string;
  pinnedPredVenue?: "" | "polymarket";
}

export interface NewsDeskWorkspace {
  id: string;
  name: string;
  templateId: string;
  topic: NewsTopicKey;
  autoPacks: string[];
  panes: NewsPaneInstance[];
}

export interface CockpitStackSpec {
  heightRatio: number;
  panes: NewsPaneKind[];
}

export interface CockpitColumnSpec {
  widthRatio: number;
  stacks: CockpitStackSpec[];
}

export interface NewsDeskTemplate {
  id: string;
  name: string;
  topic: NewsTopicKey;
  autoPacks: string[];
  panes: Omit<NewsPaneInstance, "instanceId">[];
  dockLayout: CockpitColumnSpec[];
}

export interface NewsPaneCatalogEntry {
  kind: NewsPaneKind;
  label: string;
  shortLabel: string;
  group: "visuals" | "streams" | "markets" | "automation";
  defaultColSpan: PaneColSpan;
  defaultRowSpan: PaneRowSpan;
  supportsTopicPin: boolean;
  supportsRegionPin?: boolean;
  supportsLanePin?: boolean;
  supportsWatchlistPin?: boolean;
  supportsVenuePin?: boolean;
}

export const BENTO_STORAGE_KEY = "fased.news.cockpit.desks.v3";
export const COCKPIT_DOCK_LAYOUT_PREFIX = "fased.news.cockpit.dock.v1.";
export const AUTO_PACKS_STORAGE_KEY = "fased.news.bento.autopacks.v1";

export function clearSavedCockpitLayout(deskId: string): void {
  try {
    localStorage.removeItem(`${COCKPIT_DOCK_LAYOUT_PREFIX}${deskId}`);
  } catch {}
}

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
    defaultColSpan: 6,
    defaultRowSpan: 2,
    supportsTopicPin: true,
  },
  {
    kind: "matrix",
    label: "Asset × Catalyst Matrix",
    shortLabel: "Matrix",
    group: "visuals",
    defaultColSpan: 6,
    defaultRowSpan: 1,
    supportsTopicPin: true,
  },
  {
    kind: "scatter",
    label: "Narrative Velocity",
    shortLabel: "Velocity",
    group: "visuals",
    defaultColSpan: 6,
    defaultRowSpan: 1,
    supportsTopicPin: true,
  },
  {
    kind: "map",
    label: "Situation Map",
    shortLabel: "Map",
    group: "visuals",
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
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: true,
  },
  {
    kind: "breadth",
    label: "Narrative Breadth",
    shortLabel: "Breadth",
    group: "visuals",
    defaultColSpan: 6,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "wire",
    label: "News Wire",
    shortLabel: "Wire",
    group: "streams",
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
    defaultColSpan: 4,
    defaultRowSpan: 2,
    supportsTopicPin: false,
  },
  {
    kind: "livetv",
    label: "Global Live TV",
    shortLabel: "Live TV",
    group: "streams",
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "study",
    label: "Event Study",
    shortLabel: "Study",
    group: "streams",
    defaultColSpan: 8,
    defaultRowSpan: 2,
    supportsTopicPin: false,
  },
  {
    kind: "watchlist",
    label: "Tradable Watchlist",
    shortLabel: "Watchlist",
    group: "markets",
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
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: true,
  },
  {
    kind: "calendar",
    label: "Macro Calendar",
    shortLabel: "Calendar",
    group: "markets",
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "screener",
    label: "Perps & Screener",
    shortLabel: "Screener",
    group: "markets",
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "seasonality",
    label: "Seasonality",
    shortLabel: "Season",
    group: "markets",
    defaultColSpan: 6,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "defi",
    label: "DeFi TVL & Flows",
    shortLabel: "DeFi",
    group: "markets",
    defaultColSpan: 4,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
  {
    kind: "workflows",
    label: "News Workflows",
    shortLabel: "Tasks",
    group: "automation",
    defaultColSpan: 6,
    defaultRowSpan: 1,
    supportsTopicPin: false,
  },
];

const CATALOG_BY_KIND = new Map<NewsPaneKind, NewsPaneCatalogEntry>(
  NEWS_PANE_CATALOG.map((e) => [e.kind, e]),
);

export function getPaneCatalogEntry(kind: NewsPaneKind): NewsPaneCatalogEntry {
  return CATALOG_BY_KIND.get(kind) ?? NEWS_PANE_CATALOG[0];
}

function panesFromDockLayout(
  dockLayout: CockpitColumnSpec[],
): Omit<NewsPaneInstance, "instanceId">[] {
  const out: Omit<NewsPaneInstance, "instanceId">[] = [];
  for (const col of dockLayout) {
    for (const stack of col.stacks) {
      for (const kind of stack.panes) {
        const meta = getPaneCatalogEntry(kind);
        out.push({
          kind,
          colSpan: meta.defaultColSpan,
          rowSpan: meta.defaultRowSpan,
          scopeMode: "desk",
        });
      }
    }
  }
  return out;
}

const RAW_DESK_TEMPLATES: readonly Omit<NewsDeskTemplate, "panes">[] = [
  {
    id: "markets-command",
    name: "Markets Command",
    topic: "all",
    autoPacks: ["core-macro", "crypto-fast-lane", "prediction-odds"],
    dockLayout: [
      {
        widthRatio: 0.3,
        stacks: [
          { heightRatio: 0.56, panes: ["heatmap", "scatter", "matrix", "map"] },
          { heightRatio: 0.44, panes: ["watchlist", "screener", "defi"] },
        ],
      },
      {
        widthRatio: 0.4,
        stacks: [{ heightRatio: 1, panes: ["wire"] }],
      },
      {
        widthRatio: 0.3,
        stacks: [
          { heightRatio: 0.4, panes: ["predictions"] },
          { heightRatio: 0.34, panes: ["calendar"] },
          {
            heightRatio: 0.26,
            panes: ["pulse", "livetv", "workflows", "breadth"],
          },
        ],
      },
    ],
  },
  {
    id: "crypto-alpha",
    name: "Crypto Alpha",
    topic: "crypto",
    autoPacks: ["crypto-fast-lane", "telegram-breaking", "prediction-odds"],
    dockLayout: [
      {
        widthRatio: 0.3,
        stacks: [
          { heightRatio: 0.56, panes: ["heatmap", "matrix", "scatter"] },
          { heightRatio: 0.44, panes: ["watchlist", "defi", "screener"] },
        ],
      },
      {
        widthRatio: 0.42,
        stacks: [{ heightRatio: 1, panes: ["wire"] }],
      },
      {
        widthRatio: 0.28,
        stacks: [
          { heightRatio: 0.52, panes: ["predictions", "calendar"] },
          { heightRatio: 0.48, panes: ["pulse", "workflows", "livetv"] },
        ],
      },
    ],
  },
  {
    id: "macro-rates",
    name: "Macro & Rates",
    topic: "macro",
    autoPacks: ["core-macro", "sec-filings", "prediction-odds"],
    dockLayout: [
      {
        widthRatio: 0.3,
        stacks: [
          { heightRatio: 0.54, panes: ["calendar", "seasonality"] },
          { heightRatio: 0.46, panes: ["watchlist", "breadth"] },
        ],
      },
      {
        widthRatio: 0.4,
        stacks: [{ heightRatio: 1, panes: ["wire"] }],
      },
      {
        widthRatio: 0.3,
        stacks: [
          { heightRatio: 0.48, panes: ["pulse", "heatmap"] },
          { heightRatio: 0.52, panes: ["predictions", "livetv"] },
        ],
      },
    ],
  },
  {
    id: "equities-ai",
    name: "Equities & AI",
    topic: "equities",
    autoPacks: ["equities-wires", "ai-semis-tech", "sec-filings", "core-macro"],
    dockLayout: [
      {
        widthRatio: 0.3,
        stacks: [
          { heightRatio: 0.56, panes: ["heatmap", "scatter", "matrix"] },
          { heightRatio: 0.44, panes: ["watchlist", "study"] },
        ],
      },
      {
        widthRatio: 0.42,
        stacks: [{ heightRatio: 1, panes: ["wire"] }],
      },
      {
        widthRatio: 0.28,
        stacks: [
          { heightRatio: 0.52, panes: ["calendar", "predictions"] },
          { heightRatio: 0.48, panes: ["pulse", "livetv"] },
        ],
      },
    ],
  },
  {
    id: "commodities-energy",
    name: "Commodities & Energy",
    topic: "commodities",
    autoPacks: ["commodities-metals", "geo-energy", "core-macro"],
    dockLayout: [
      {
        widthRatio: 0.32,
        stacks: [
          { heightRatio: 0.58, panes: ["map", "heatmap", "matrix"] },
          { heightRatio: 0.42, panes: ["watchlist", "calendar"] },
        ],
      },
      {
        widthRatio: 0.4,
        stacks: [{ heightRatio: 1, panes: ["wire"] }],
      },
      {
        widthRatio: 0.28,
        stacks: [
          { heightRatio: 0.52, panes: ["predictions"] },
          { heightRatio: 0.48, panes: ["livetv", "pulse"] },
        ],
      },
    ],
  },
  {
    id: "geo-war-room",
    name: "Geopolitics & War Room",
    topic: "geo",
    autoPacks: [
      "geo-energy",
      "telegram-osint-geo",
      "telegram-breaking",
      "prediction-odds",
    ],
    dockLayout: [
      {
        widthRatio: 0.34,
        stacks: [
          { heightRatio: 0.6, panes: ["map", "heatmap"] },
          { heightRatio: 0.4, panes: ["livetv", "watchlist"] },
        ],
      },
      {
        widthRatio: 0.38,
        stacks: [{ heightRatio: 1, panes: ["wire"] }],
      },
      {
        widthRatio: 0.28,
        stacks: [
          { heightRatio: 0.54, panes: ["predictions"] },
          { heightRatio: 0.46, panes: ["pulse", "breadth"] },
        ],
      },
    ],
  },
  {
    id: "prediction-markets",
    name: "Prediction Markets",
    topic: "predictions",
    autoPacks: ["prediction-odds", "core-macro", "crypto-fast-lane"],
    dockLayout: [
      {
        widthRatio: 0.32,
        stacks: [
          { heightRatio: 0.58, panes: ["predictions", "heatmap"] },
          { heightRatio: 0.42, panes: ["watchlist", "workflows"] },
        ],
      },
      {
        widthRatio: 0.4,
        stacks: [{ heightRatio: 1, panes: ["wire"] }],
      },
      {
        widthRatio: 0.28,
        stacks: [
          { heightRatio: 0.52, panes: ["pulse", "calendar"] },
          { heightRatio: 0.48, panes: ["matrix", "livetv"] },
        ],
      },
    ],
  },
  {
    id: "custom-blank",
    name: "Custom Desk",
    topic: "all",
    autoPacks: [],
    dockLayout: [
      {
        widthRatio: 0.5,
        stacks: [{ heightRatio: 1, panes: ["wire"] }],
      },
      {
        widthRatio: 0.5,
        stacks: [{ heightRatio: 1, panes: ["heatmap"] }],
      },
    ],
  },
];

export const NEWS_DESK_TEMPLATES: readonly NewsDeskTemplate[] =
  RAW_DESK_TEMPLATES.map((tpl) => ({
    ...tpl,
    panes: panesFromDockLayout(tpl.dockLayout),
  }));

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
              CATALOG_BY_KIND.has(p.kind),
          )
          .map((p) => ({
            ...p,
            colSpan: snapColSpan(p.colSpan),
            rowSpan: snapRowSpan(p.rowSpan),
            scopeMode: p.scopeMode === "pinned" ? "pinned" : "desk",
          }));
        if (cleanPanes.length > 0) {
          merged[id] = {
            id,
            name: ws.name,
            templateId: ws.templateId || id,
            topic: ws.topic || "all",
            autoPacks: Array.isArray(ws.autoPacks) ? ws.autoPacks : [],
            panes: cleanPanes,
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

export function updatePaneConfig(
  panes: NewsPaneInstance[],
  instanceId: string,
  patch: Partial<NewsPaneInstance>,
): NewsPaneInstance[] {
  return panes.map((p) =>
    p.instanceId === instanceId ? { ...p, ...patch } : p,
  );
}

export function removePaneInstance(
  panes: NewsPaneInstance[],
  instanceId: string,
): NewsPaneInstance[] {
  if (panes.length <= 1) return panes;
  return panes.filter((p) => p.instanceId !== instanceId);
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
  const created: NewsPaneInstance = {
    instanceId,
    kind,
    colSpan: overrides.colSpan ?? meta.defaultColSpan,
    rowSpan: overrides.rowSpan ?? meta.defaultRowSpan,
    scopeMode: overrides.scopeMode ?? "desk",
    ...overrides,
  };
  return [...panes, created];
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
