import { newsWire } from "../terminal/pane-registry";
import {
  clampGridInt,
  compactGridVertically,
  findFreeGridSlot,
  moveGridPane,
  removeGridPaneWithSiblingExpand,
  resizeGridPane,
  TERMINAL_GRID_COLS,
  TERMINAL_MAX_GRID_ROWS,
  TERMINAL_MIN_PANE_H,
  TERMINAL_MIN_PANE_W,
  type GridBoundsOptions,
  type GridRect,
} from "../terminal/terminal-grid-math";
import type { NewsTradeBridgeKind } from "../news/NewsTradeBridgePane";
import type { TradeBridgePaneKind } from "../trade/TradeNewsBridgePane";
import type { OverviewMineBridgeKind } from "./OverviewMineBridgePane";

export type OverviewCorePaneKind =
  "wallets" | "mining" | "trading" | "tasks" | "news";

export type OverviewPaneKind =
  | OverviewCorePaneKind
  | NewsTradeBridgeKind
  | OverviewMineBridgeKind
  | "news_wire"
  | "news_heatmap"
  | "news_calendar"
  | "news_velocity"
  | "news_pulse"
  | "news_map"
  | "predictions"
  | "journal";

export type OverviewPaneGroup = "command" | "mining" | "trading" | "news";

export interface OverviewPaneCatalogEntry {
  contract?: typeof newsWire;
  kind: OverviewPaneKind;
  label: string;
  shortLabel: string;
  group: OverviewPaneGroup;
  defaultW: number;
  defaultH: number;
  flush?: boolean;
  bodyScroll?: boolean;
}

export interface OverviewPaneTab {
  id: string;
  kind: OverviewPaneKind;
}

export interface OverviewPaneInstance extends GridRect {
  kind: OverviewPaneKind;
  tabs?: OverviewPaneTab[];
  activeTabId?: string;
}

export interface OverviewTemplateDef {
  id: string;
  name: string;
  description: string;
  panes: Omit<OverviewPaneInstance, "instanceId">[];
}

export interface OverviewCustomTemplate {
  id: string;
  name: string;
  createdAt: number;
  panes: OverviewPaneInstance[];
}

export interface OverviewWorkspaceState {
  activeTemplateId: string;
  panesByTemplate: Record<string, OverviewPaneInstance[]>;
  customTemplates: OverviewCustomTemplate[];
}

export const OVERVIEW_STORAGE_KEY = "fased.overview.terminal.v1";

export const OVERVIEW_GRID_BOUNDS: GridBoundsOptions = {
  cols: TERMINAL_GRID_COLS,
  minW: TERMINAL_MIN_PANE_W,
  minH: TERMINAL_MIN_PANE_H,
  maxRows: TERMINAL_MAX_GRID_ROWS,
};

export const OVERVIEW_PANE_GROUPS: ReadonlyArray<{
  id: OverviewPaneGroup;
  label: string;
}> = [
  { id: "command", label: "Command" },
  { id: "mining", label: "Mining" },
  { id: "trading", label: "Trading" },
  { id: "news", label: "News" },
];

export const OVERVIEW_PANE_CATALOG: readonly OverviewPaneCatalogEntry[] = [
  {
    kind: "wallets",
    label: "Wallets",
    shortLabel: "Wallets",
    group: "command",
    defaultW: 12,
    defaultH: 9,
    bodyScroll: true,
  },
  {
    kind: "mining",
    label: "WEN Mining",
    shortLabel: "WEN Mining",
    group: "command",
    defaultW: 12,
    defaultH: 6,
    bodyScroll: true,
  },
  {
    kind: "trading",
    label: "Trading",
    shortLabel: "Trading",
    group: "command",
    defaultW: 12,
    defaultH: 9,
    bodyScroll: true,
  },
  {
    kind: "tasks",
    label: "Tasks",
    shortLabel: "Tasks",
    group: "command",
    defaultW: 11,
    defaultH: 12,
    bodyScroll: true,
  },
  {
    kind: "news",
    label: "News",
    shortLabel: "News",
    group: "command",
    defaultW: 11,
    defaultH: 12,
    bodyScroll: true,
  },
  {
    kind: "journal",
    label: "Journal",
    shortLabel: "Journal",
    group: "command",
    defaultW: 12,
    defaultH: 10,
    flush: true,
  },
  {
    kind: "mine_chart",
    label: "WEN Chart",
    shortLabel: "WEN Chart",
    group: "mining",
    defaultW: 11,
    defaultH: 14,
    flush: true,
  },
  {
    kind: "mine_composer",
    label: "Mine Composer",
    shortLabel: "Mine",
    group: "mining",
    defaultW: 7,
    defaultH: 24,
    flush: true,
  },
  {
    kind: "mine_depth",
    label: "Depth & Rounds",
    shortLabel: "Depth",
    group: "mining",
    defaultW: 6,
    defaultH: 13,
    flush: true,
  },
  {
    kind: "mine_stake",
    label: "WEN Stake",
    shortLabel: "Stake",
    group: "mining",
    defaultW: 10,
    defaultH: 13,
    flush: true,
  },
  {
    kind: "mine_portfolio",
    label: "WEN Portfolio",
    shortLabel: "WEN Port",
    group: "mining",
    defaultW: 10,
    defaultH: 13,
    flush: true,
  },
  {
    kind: "mine_journal",
    label: "WEN Journal",
    shortLabel: "WEN Jrnl",
    group: "mining",
    defaultW: 10,
    defaultH: 12,
    flush: true,
  },
  {
    kind: "trade_chart",
    label: "Chart",
    shortLabel: "Chart",
    group: "trading",
    defaultW: 12,
    defaultH: 14,
    flush: true,
  },
  {
    kind: "trade_ticket",
    label: "Trade",
    shortLabel: "Trade",
    group: "trading",
    defaultW: 6,
    defaultH: 20,
    flush: true,
  },
  {
    kind: "trade_positions",
    label: "Positions",
    shortLabel: "Positions",
    group: "trading",
    defaultW: 12,
    defaultH: 10,
    flush: true,
  },
  {
    kind: "trade_watchlist",
    label: "Watchlist",
    shortLabel: "Watchlist",
    group: "trading",
    defaultW: 6,
    defaultH: 12,
    flush: true,
  },
  {
    kind: "trade_orderbook",
    label: "Orderbook",
    shortLabel: "Orderbook",
    group: "trading",
    defaultW: 6,
    defaultH: 12,
    flush: true,
  },
  {
    kind: "trade_tape",
    label: "Tape",
    shortLabel: "Tape",
    group: "trading",
    defaultW: 6,
    defaultH: 10,
    flush: true,
  },
  {
    kind: "trade_alerts",
    label: "Price Alerts",
    shortLabel: "Alerts",
    group: "trading",
    defaultW: 8,
    defaultH: 10,
    bodyScroll: true,
  },
  {
    kind: "trade_copilot",
    label: "AI Copilot",
    shortLabel: "AI Copilot",
    group: "trading",
    defaultW: 9,
    defaultH: 12,
    flush: true,
  },
  {
    kind: newsWire.id,
    contract: newsWire,
    label: "Wire",
    shortLabel: "Wire",
    group: "news",
    defaultW: 8,
    defaultH: 14,
    flush: true,
  },
  {
    kind: "news_heatmap",
    label: "Heatmap",
    shortLabel: "Heatmap",
    group: "news",
    defaultW: 9,
    defaultH: 10,
    flush: true,
  },
  {
    kind: "news_calendar",
    label: "Calendar",
    shortLabel: "Calendar",
    group: "news",
    defaultW: 8,
    defaultH: 10,
    flush: true,
  },
  {
    kind: "news_velocity",
    label: "Velocity",
    shortLabel: "Velocity",
    group: "news",
    defaultW: 8,
    defaultH: 10,
    flush: true,
  },
  {
    kind: "news_pulse",
    label: "Pulse",
    shortLabel: "Pulse",
    group: "news",
    defaultW: 8,
    defaultH: 10,
    bodyScroll: true,
  },
  {
    kind: "news_map",
    label: "Map",
    shortLabel: "Map",
    group: "news",
    defaultW: 12,
    defaultH: 12,
    flush: true,
  },
  {
    kind: "predictions",
    label: "Predictions",
    shortLabel: "Predictions",
    group: "news",
    defaultW: 8,
    defaultH: 10,
    flush: true,
  },
];

const OVERVIEW_CATALOG_BY_KIND = new Map<
  OverviewPaneKind,
  OverviewPaneCatalogEntry
>(OVERVIEW_PANE_CATALOG.map((e) => [e.kind, e]));

export function getOverviewCatalogEntry(
  kind: OverviewPaneKind,
): OverviewPaneCatalogEntry {
  return OVERVIEW_CATALOG_BY_KIND.get(kind) ?? OVERVIEW_PANE_CATALOG[0];
}

export function isOverviewMineBridgeKind(
  kind: OverviewPaneKind,
): kind is OverviewMineBridgeKind {
  return (
    kind === "mine_chart" ||
    kind === "mine_composer" ||
    kind === "mine_depth" ||
    kind === "mine_stake" ||
    kind === "mine_portfolio" ||
    kind === "mine_journal"
  );
}

export function isOverviewTradeBridgeKind(
  kind: OverviewPaneKind,
): kind is NewsTradeBridgeKind {
  return (
    kind === "trade_chart" ||
    kind === "trade_ticket" ||
    kind === "trade_positions" ||
    kind === "trade_watchlist" ||
    kind === "trade_orderbook" ||
    kind === "trade_tape" ||
    kind === "trade_alerts" ||
    kind === "trade_copilot"
  );
}

export function toTradeNewsBridgeKind(
  kind: OverviewPaneKind,
): TradeBridgePaneKind | null {
  if (kind === "news_calendar") return "calendar";
  if (
    kind === "news_wire" ||
    kind === "news_heatmap" ||
    kind === "news_velocity" ||
    kind === "news_pulse" ||
    kind === "news_map" ||
    kind === "predictions" ||
    kind === "journal"
  ) {
    return kind;
  }
  return null;
}

export const OVERVIEW_TEMPLATES: readonly OverviewTemplateDef[] = [
  {
    id: "overview",
    name: "Overview",
    description: "Wallets, WEN Mining, Trading, Tasks & News command center",
    panes: [
      { kind: "wallets", x: 0, y: 0, w: 13, h: 9 },
      { kind: "mining", x: 0, y: 9, w: 13, h: 6 },
      { kind: "trading", x: 0, y: 15, w: 13, h: 9 },
      { kind: "tasks", x: 13, y: 0, w: 11, h: 12 },
      { kind: "news", x: 13, y: 12, w: 11, h: 12 },
    ],
  },
  {
    id: "trader_news",
    name: "Trader + News",
    description: "Live Chart, Positions, Wire, Calendar & Order Ticket",
    panes: [
      { kind: "trade_chart", x: 0, y: 0, w: 12, h: 14 },
      { kind: "trade_positions", x: 0, y: 14, w: 12, h: 10 },
      { kind: "news_wire", x: 12, y: 0, w: 6, h: 14 },
      { kind: "news_calendar", x: 12, y: 14, w: 6, h: 10 },
      { kind: "trade_ticket", x: 18, y: 0, w: 6, h: 24 },
    ],
  },
  {
    id: "miner_markets",
    name: "Miner + Markets",
    description: "WEN Chart, Mine Composer, Depth, Wallets & Heatmap",
    panes: [
      { kind: "mine_chart", x: 0, y: 0, w: 11, h: 14 },
      { kind: "news_heatmap", x: 0, y: 14, w: 11, h: 10 },
      { kind: "mine_depth", x: 11, y: 0, w: 6, h: 13 },
      { kind: "wallets", x: 11, y: 13, w: 6, h: 11 },
      { kind: "mine_composer", x: 17, y: 0, w: 7, h: 24 },
    ],
  },
  {
    id: "custom",
    name: "Custom",
    description: "Starter Chart, Watchlist, Tasks & AI Copilot workspace",
    panes: [
      { kind: "trade_chart", x: 0, y: 0, w: 15, h: 15 },
      { kind: "tasks", x: 0, y: 15, w: 15, h: 9 },
      { kind: "trade_watchlist", x: 15, y: 0, w: 9, h: 12 },
      { kind: "trade_copilot", x: 15, y: 12, w: 9, h: 12 },
    ],
  },
];

export function buildOverviewTemplatePanes(
  templateId: string,
): OverviewPaneInstance[] {
  const tpl =
    OVERVIEW_TEMPLATES.find((t) => t.id === templateId) ??
    OVERVIEW_TEMPLATES[0];
  return tpl.panes.map((p, idx) => ({
    ...p,
    instanceId: `${tpl.id}-${p.kind}-${idx + 1}`,
  }));
}

export function getOverviewPaneTabs(
  pane: OverviewPaneInstance,
): OverviewPaneTab[] {
  if (Array.isArray(pane.tabs) && pane.tabs.length > 0) {
    return pane.tabs;
  }
  return [{ id: `${pane.instanceId}-t0`, kind: pane.kind }];
}

export function resolveOverviewActiveTab(
  pane: OverviewPaneInstance,
): OverviewPaneTab {
  const tabs = getOverviewPaneTabs(pane);
  if (pane.activeTabId) {
    const found = tabs.find((t) => t.id === pane.activeTabId);
    if (found) return found;
  }
  return tabs[0];
}

export function sanitizeOverviewPanes(
  raw: unknown,
  fallbackTemplateId = "overview",
): OverviewPaneInstance[] {
  if (!Array.isArray(raw) || raw.length === 0) {
    return buildOverviewTemplatePanes(fallbackTemplateId);
  }
  const seen = new Set<string>();
  const out: OverviewPaneInstance[] = [];
  for (let i = 0; i < raw.length; i++) {
    const item = raw[i] as Partial<OverviewPaneInstance> | null;
    if (!item || typeof item !== "object") continue;
    if (!item.kind || !OVERVIEW_CATALOG_BY_KIND.has(item.kind)) continue;
    const rawId =
      typeof item.instanceId === "string" && item.instanceId.trim()
        ? item.instanceId.trim()
        : `ov-${item.kind}-${i + 1}`;
    const instanceId = seen.has(rawId) ? `${rawId}-${i}` : rawId;
    seen.add(instanceId);
    const entry = getOverviewCatalogEntry(item.kind);
    const w = clampGridInt(
      typeof item.w === "number" ? item.w : entry.defaultW,
      TERMINAL_MIN_PANE_W,
      TERMINAL_GRID_COLS,
    );
    const h = clampGridInt(
      typeof item.h === "number" ? item.h : entry.defaultH,
      TERMINAL_MIN_PANE_H,
      TERMINAL_MAX_GRID_ROWS,
    );
    const x = clampGridInt(
      typeof item.x === "number" ? item.x : 0,
      0,
      TERMINAL_GRID_COLS - w,
    );
    const y = Math.max(0, Math.round(typeof item.y === "number" ? item.y : 0));

    let tabs: OverviewPaneTab[] | undefined;
    if (Array.isArray(item.tabs) && item.tabs.length > 0) {
      const validTabs: OverviewPaneTab[] = [];
      for (let ti = 0; ti < item.tabs.length; ti++) {
        const tb = item.tabs[ti] as Partial<OverviewPaneTab> | null;
        if (!tb || !tb.kind || !OVERVIEW_CATALOG_BY_KIND.has(tb.kind)) continue;
        validTabs.push({
          id:
            typeof tb.id === "string" && tb.id.trim()
              ? tb.id.trim()
              : `${instanceId}-t${ti}`,
          kind: tb.kind,
        });
      }
      if (validTabs.length > 1) tabs = validTabs;
    }

    const activeTabId =
      tabs && typeof item.activeTabId === "string"
        ? tabs.some((t) => t.id === item.activeTabId)
          ? item.activeTabId
          : tabs[0].id
        : undefined;

    out.push({
      instanceId,
      kind: item.kind,
      x,
      y,
      w,
      h,
      ...(tabs ? { tabs, activeTabId } : {}),
    });
  }
  if (out.length === 0) {
    return buildOverviewTemplatePanes(fallbackTemplateId);
  }
  return compactGridVertically(out, undefined, OVERVIEW_GRID_BOUNDS);
}

function getOverviewStorage(): Storage | null {
  if (typeof window !== "undefined" && window.localStorage) {
    return window.localStorage;
  }
  if (
    typeof globalThis !== "undefined" &&
    "localStorage" in globalThis &&
    globalThis.localStorage
  ) {
    return globalThis.localStorage;
  }
  return null;
}

export function loadOverviewWorkspaceState(): OverviewWorkspaceState {
  const defaultState: OverviewWorkspaceState = {
    activeTemplateId: "overview",
    panesByTemplate: {
      overview: buildOverviewTemplatePanes("overview"),
    },
    customTemplates: [],
  };
  try {
    const raw = getOverviewStorage()?.getItem(OVERVIEW_STORAGE_KEY);
    if (!raw) return defaultState;
    const parsed = JSON.parse(raw) as Partial<OverviewWorkspaceState>;
    const activeTemplateId =
      typeof parsed.activeTemplateId === "string" &&
      OVERVIEW_TEMPLATES.some((t) => t.id === parsed.activeTemplateId)
        ? parsed.activeTemplateId
        : "overview";
    const panesByTemplate: Record<string, OverviewPaneInstance[]> = {};
    if (parsed.panesByTemplate && typeof parsed.panesByTemplate === "object") {
      for (const [k, v] of Object.entries(parsed.panesByTemplate)) {
        const sanitized = sanitizeOverviewPanes(v, k);
        // Auto-upgrade uncustomized legacy Miner + Markets layouts saved before live #mine bridge panes shipped.
        if (
          k === "miner_markets" &&
          !overviewHasAnyKind(sanitized, isOverviewMineBridgeKind) &&
          sanitized.every(
            (p) =>
              p.instanceId.startsWith("miner_markets-") &&
              (!Array.isArray(p.tabs) || p.tabs.length <= 1),
          )
        ) {
          panesByTemplate[k] = buildOverviewTemplatePanes("miner_markets");
        } else {
          panesByTemplate[k] = sanitized;
        }
      }
    }
    if (!panesByTemplate[activeTemplateId]) {
      panesByTemplate[activeTemplateId] =
        buildOverviewTemplatePanes(activeTemplateId);
    }
    const customTemplates: OverviewCustomTemplate[] = Array.isArray(
      parsed.customTemplates,
    )
      ? parsed.customTemplates
          .filter(
            (c): c is OverviewCustomTemplate =>
              Boolean(c) &&
              typeof c.id === "string" &&
              typeof c.name === "string" &&
              Array.isArray(c.panes) &&
              c.panes.length > 0,
          )
          .slice(0, 16)
          .map((c) => ({
            id: c.id,
            name: c.name.trim().slice(0, 48) || "Custom",
            createdAt: typeof c.createdAt === "number" ? c.createdAt : 0,
            panes: sanitizeOverviewPanes(c.panes, "custom"),
          }))
      : [];
    return { activeTemplateId, panesByTemplate, customTemplates };
  } catch {
    return defaultState;
  }
}

export function saveOverviewWorkspaceState(
  state: OverviewWorkspaceState,
): void {
  try {
    getOverviewStorage()?.setItem(OVERVIEW_STORAGE_KEY, JSON.stringify(state));
  } catch {
    /* ignore storage quota */
  }
}

export function addOverviewPane(
  panes: OverviewPaneInstance[],
  kind: OverviewPaneKind,
): OverviewPaneInstance[] {
  if (!OVERVIEW_CATALOG_BY_KIND.has(kind)) return panes;
  const entry = getOverviewCatalogEntry(kind);
  const slot = findFreeGridSlot(
    panes,
    entry.defaultW,
    entry.defaultH,
    OVERVIEW_GRID_BOUNDS,
  );
  const instanceId = `ov-${kind}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`;
  const next: OverviewPaneInstance = {
    instanceId,
    kind,
    x: slot.x,
    y: slot.y,
    w: entry.defaultW,
    h: entry.defaultH,
  };
  return compactGridVertically(
    [...panes, next],
    undefined,
    OVERVIEW_GRID_BOUNDS,
  );
}

export function moveOverviewPane(
  panes: OverviewPaneInstance[],
  instanceId: string,
  rawX: number,
  rawY: number,
  swapTargetId?: string,
): OverviewPaneInstance[] {
  return moveGridPane(
    panes,
    instanceId,
    rawX,
    rawY,
    swapTargetId,
    OVERVIEW_GRID_BOUNDS,
  );
}

export function resizeOverviewPane(
  panes: OverviewPaneInstance[],
  instanceId: string,
  rawW: number,
  rawH: number,
): OverviewPaneInstance[] {
  return resizeGridPane(panes, instanceId, rawW, rawH, OVERVIEW_GRID_BOUNDS);
}

export function removeOverviewPane(
  panes: OverviewPaneInstance[],
  instanceId: string,
): OverviewPaneInstance[] {
  return removeGridPaneWithSiblingExpand(
    panes,
    instanceId,
    OVERVIEW_GRID_BOUNDS,
  );
}

export function addOverviewPaneTab(
  panes: OverviewPaneInstance[],
  instanceId: string,
  kind: OverviewPaneKind,
): OverviewPaneInstance[] {
  if (!OVERVIEW_CATALOG_BY_KIND.has(kind)) return panes;
  return panes.map((pane) => {
    if (pane.instanceId !== instanceId) return pane;
    const tabs = getOverviewPaneTabs(pane);
    const newTabId = `${instanceId}-t-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 5)}`;
    const nextTabs = [...tabs, { id: newTabId, kind }];
    return {
      ...pane,
      kind,
      tabs: nextTabs,
      activeTabId: newTabId,
    };
  });
}

export function selectOverviewPaneTab(
  panes: OverviewPaneInstance[],
  instanceId: string,
  tabId: string,
): OverviewPaneInstance[] {
  return panes.map((pane) => {
    if (pane.instanceId !== instanceId) return pane;
    const tabs = getOverviewPaneTabs(pane);
    const found = tabs.find((t) => t.id === tabId);
    if (!found) return pane;
    return {
      ...pane,
      kind: found.kind,
      activeTabId: found.id,
    };
  });
}

export function removeOverviewPaneTab(
  panes: OverviewPaneInstance[],
  instanceId: string,
  tabId: string,
): OverviewPaneInstance[] {
  const target = panes.find((p) => p.instanceId === instanceId);
  if (!target) return panes;
  const tabs = getOverviewPaneTabs(target);
  if (tabs.length <= 1) {
    return removeOverviewPane(panes, instanceId);
  }
  const remaining = tabs.filter((t) => t.id !== tabId);
  if (remaining.length === 0) return panes;
  const nextActive =
    target.activeTabId === tabId
      ? remaining[remaining.length - 1]
      : (remaining.find((t) => t.id === target.activeTabId) ?? remaining[0]);
  return panes.map((pane) => {
    if (pane.instanceId !== instanceId) return pane;
    if (remaining.length === 1) {
      const { tabs: _drop, activeTabId: _dropId, ...rest } = pane;
      return { ...rest, kind: remaining[0].kind };
    }
    return {
      ...pane,
      kind: nextActive.kind,
      tabs: remaining,
      activeTabId: nextActive.id,
    };
  });
}

export function overviewHasAnyKind(
  panes: OverviewPaneInstance[],
  predicate: (kind: OverviewPaneKind) => boolean,
): boolean {
  for (const pane of panes) {
    if (predicate(pane.kind)) return true;
    if (pane.tabs) {
      for (const tab of pane.tabs) {
        if (predicate(tab.kind)) return true;
      }
    }
  }
  return false;
}
