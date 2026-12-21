import type {
  FreeformPaneId,
  TradeTerminalTemplateId,
} from "../../market-data";
import { getTradePaneCatalogEntry } from "./trade-terminal-templates";
import {
  clampGridInt,
  compactGridVertically,
  findFreeGridSlot,
  gridPanesOverlap,
  moveGridPane,
  removeGridPaneWithSiblingExpand,
  resizeGridPane,
  TERMINAL_GRID_COLS,
  TERMINAL_GRID_VIEWPORT_ROWS,
  TERMINAL_MAX_GRID_ROWS,
} from "../terminal/terminal-grid-math";

export const TRADE_GRID_COLS = TERMINAL_GRID_COLS;
export const TRADE_GRID_VIEWPORT_ROWS = TERMINAL_GRID_VIEWPORT_ROWS;
export const TRADE_MIN_PANE_W = 4;
export const TRADE_MIN_PANE_H = 5;
export const TRADE_MAX_GRID_ROWS = TERMINAL_MAX_GRID_ROWS;

const TRADE_GRID_BOUNDS = {
  cols: TRADE_GRID_COLS,
  minW: TRADE_MIN_PANE_W,
  minH: TRADE_MIN_PANE_H,
  maxRows: TRADE_MAX_GRID_ROWS,
};

export interface TradeGridTab {
  tabId: string;
  paneId: FreeformPaneId;
  chartTileId?: string;
}

export interface TradeGridPane {
  instanceId: string;
  paneId: FreeformPaneId;
  chartTileId?: string;
  x: number;
  y: number;
  w: number;
  h: number;
  tabs?: TradeGridTab[];
  activeTabId?: string;
}

export interface TradeFluidGridLayout {
  kind: "fased-fluid-grid/1";
  panes: TradeGridPane[];
}

export function tradePanesOverlap(
  a: Pick<TradeGridPane, "x" | "y" | "w" | "h">,
  b: Pick<TradeGridPane, "x" | "y" | "w" | "h">,
): boolean {
  return gridPanesOverlap(a, b);
}

export function getTradePaneTabs(pane: TradeGridPane): TradeGridTab[] {
  if (pane.tabs && pane.tabs.length > 0) {
    return pane.tabs;
  }
  return [
    {
      tabId: `${pane.instanceId}-t1`,
      paneId: pane.paneId,
      ...(pane.chartTileId ? { chartTileId: pane.chartTileId } : {}),
    },
  ];
}

export function resolveActiveTradePaneTab(pane: TradeGridPane): TradeGridTab {
  const tabs = getTradePaneTabs(pane);
  if (!pane.activeTabId) return tabs[0];
  return tabs.find((tb) => tb.tabId === pane.activeTabId) ?? tabs[0];
}

function makeGridPane(
  instanceId: string,
  panes: FreeformPaneId[],
  x: number,
  y: number,
  w: number,
  h: number,
  chartTileId?: string,
): TradeGridPane {
  const primary = panes[0] ?? "chart";
  if (panes.length <= 1) {
    return {
      instanceId,
      paneId: primary,
      ...(chartTileId ? { chartTileId } : {}),
      x,
      y,
      w,
      h,
    };
  }
  const tabs: TradeGridTab[] = panes.map((pid, idx) => ({
    tabId: `${instanceId}-t${idx + 1}`,
    paneId: pid,
  }));
  return {
    instanceId,
    paneId: primary,
    x,
    y,
    w,
    h,
    tabs,
    activeTabId: tabs[0].tabId,
  };
}

export function buildTradeGridFromTemplate(
  templateId: TradeTerminalTemplateId,
  opts?: {
    compactRightOpen?: boolean;
    compactProRail?: boolean;
    compactFlipped?: boolean;
  },
): TradeGridPane[] {
  if (templateId === "compact") {
    const rightOpen = opts?.compactRightOpen !== false;
    const proRail = Boolean(opts?.compactProRail);
    const flipped = Boolean(opts?.compactFlipped);
    if (!rightOpen && !proRail) {
      return [
        makeGridPane("tg-chart", ["chart"], 0, 0, 24, 16),
        makeGridPane("tg-positions", ["positions"], 0, 16, 24, 8),
      ];
    }
    if (proRail && rightOpen) {
      if (flipped) {
        return [
          makeGridPane("tg-ticket", ["ticket"], 0, 0, 6, 24),
          makeGridPane("tg-pro-rail", ["orderbook", "watchlist"], 6, 0, 5, 24),
          makeGridPane("tg-chart", ["chart"], 11, 0, 13, 16),
          makeGridPane("tg-positions", ["positions"], 11, 16, 13, 8),
        ];
      }
      return [
        makeGridPane("tg-chart", ["chart"], 0, 0, 13, 16),
        makeGridPane("tg-positions", ["positions"], 0, 16, 13, 8),
        makeGridPane("tg-pro-rail", ["orderbook", "watchlist"], 13, 0, 5, 24),
        makeGridPane("tg-ticket", ["ticket"], 18, 0, 6, 24),
      ];
    }
    if (proRail && !rightOpen) {
      return [
        makeGridPane("tg-chart", ["chart"], 0, 0, 18, 16),
        makeGridPane("tg-positions", ["positions"], 0, 16, 18, 8),
        makeGridPane("tg-pro-rail", ["orderbook", "watchlist"], 18, 0, 6, 24),
      ];
    }
    if (flipped && rightOpen) {
      return [
        makeGridPane("tg-ticket", ["ticket"], 0, 0, 6, 24),
        makeGridPane("tg-chart", ["chart"], 6, 0, 18, 16),
        makeGridPane("tg-positions", ["positions"], 6, 16, 18, 8),
      ];
    }
    return [
      makeGridPane("tg-chart", ["chart"], 0, 0, 18, 16),
      makeGridPane("tg-positions", ["positions"], 0, 16, 18, 8),
      makeGridPane("tg-ticket", ["ticket"], 18, 0, 6, 24),
    ];
  }

  if (templateId === "scalper") {
    return [
      makeGridPane("tg-chart", ["chart"], 0, 0, 13, 16),
      makeGridPane("tg-positions", ["positions"], 0, 16, 13, 8),
      makeGridPane("tg-orderbook", ["orderbook"], 13, 0, 5, 13),
      makeGridPane("tg-tape", ["tape"], 13, 13, 5, 11),
      makeGridPane(
        "tg-ticket",
        ["ticket", "orderflow", "watchlist"],
        18,
        0,
        6,
        24,
      ),
    ];
  }

  if (templateId === "macro") {
    return [
      makeGridPane("tg-chart", ["chart"], 0, 0, 12, 16),
      makeGridPane("tg-positions", ["positions"], 0, 16, 12, 8),
      makeGridPane(
        "tg-calendar",
        ["calendar", "news_wire", "predictions"],
        12,
        0,
        6,
        13,
      ),
      makeGridPane("tg-heatmap", ["news_heatmap", "news_pulse"], 12, 13, 6, 11),
      makeGridPane("tg-ticket", ["ticket", "watchlist"], 18, 0, 6, 24),
    ];
  }

  if (templateId === "multi_chart") {
    return [
      makeGridPane("tg-chart", ["chart"], 0, 0, 9, 9),
      makeGridPane("tg-chart-tile-3", ["chart"], 0, 9, 9, 9, "tile-3"),
      makeGridPane("tg-positions", ["positions"], 0, 18, 9, 6),
      makeGridPane("tg-chart-tile-2", ["chart"], 9, 0, 9, 12, "tile-2"),
      makeGridPane("tg-chart-tile-4", ["chart"], 9, 12, 9, 12, "tile-4"),
      makeGridPane("tg-ticket", ["ticket"], 18, 0, 6, 24),
    ];
  }

  // ai_bots
  return [
    makeGridPane("tg-chart", ["chart"], 0, 0, 12, 16),
    makeGridPane("tg-positions", ["positions"], 0, 16, 12, 8),
    makeGridPane("tg-copilot", ["copilot"], 12, 0, 6, 14),
    makeGridPane("tg-alerts", ["alerts", "tasks", "journal"], 12, 14, 6, 10),
    makeGridPane("tg-ticket", ["ticket", "objects"], 18, 0, 6, 24),
  ];
}

export function compactTradeGridVertically(
  panes: TradeGridPane[],
  pinnedId?: string,
): TradeGridPane[] {
  return compactGridVertically(panes, pinnedId, TRADE_GRID_BOUNDS);
}

export function findFreeTradeGridSlot(
  panes: TradeGridPane[],
  w: number,
  h: number,
): { x: number; y: number } {
  return findFreeGridSlot(panes, w, h, TRADE_GRID_BOUNDS);
}

export function moveTradeGridPane(
  panes: TradeGridPane[],
  instanceId: string,
  rawX: number,
  rawY: number,
  swapTargetId?: string,
): TradeGridPane[] {
  return moveGridPane(
    panes,
    instanceId,
    rawX,
    rawY,
    swapTargetId,
    TRADE_GRID_BOUNDS,
  );
}

export function resizeTradeGridPane(
  panes: TradeGridPane[],
  instanceId: string,
  rawW: number,
  rawH: number,
): TradeGridPane[] {
  return resizeGridPane(panes, instanceId, rawW, rawH, TRADE_GRID_BOUNDS);
}

export function defaultTradePaneSize(paneId: FreeformPaneId): {
  w: number;
  h: number;
} {
  switch (paneId) {
    case "chart":
      return { w: 12, h: 14 };
    case "positions":
      return { w: 14, h: 8 };
    case "ticket":
      return { w: 6, h: 20 };
    case "orderbook":
    case "tape":
    case "orderflow":
      return { w: 6, h: 12 };
    default:
      return { w: 6, h: 10 };
  }
}

export function addTradeGridPane(
  panes: TradeGridPane[],
  paneId: FreeformPaneId,
  chartTileId?: string,
): TradeGridPane[] {
  if (!isValidPaneId(paneId)) return panes;
  const baseId = chartTileId ? `tg-chart-${chartTileId}` : `tg-${paneId}`;
  let instanceId = baseId;
  let seq = 2;
  while (panes.some((p) => p.instanceId === instanceId)) {
    instanceId = `${baseId}-${seq}`;
    seq += 1;
  }
  const { w, h } = defaultTradePaneSize(paneId);
  const slot = findFreeTradeGridSlot(panes, w, h);
  const created: TradeGridPane = {
    instanceId,
    paneId,
    ...(chartTileId ? { chartTileId } : {}),
    x: slot.x,
    y: slot.y,
    w,
    h,
  };
  return compactTradeGridVertically([...panes, created]);
}

export function addTabToTradeGridPane(
  panes: TradeGridPane[],
  instanceId: string,
  paneId: FreeformPaneId,
  chartTileId?: string,
): TradeGridPane[] {
  if (!isValidPaneId(paneId)) return panes;
  return panes.map((p) => {
    if (p.instanceId !== instanceId) return p;
    const existing = getTradePaneTabs(p);
    // If adding a non-chart pane that is already tabbed here, simply focus it.
    if (!chartTileId) {
      const dup = existing.find(
        (tb) => tb.paneId === paneId && !tb.chartTileId,
      );
      if (dup) {
        return { ...p, tabs: existing, activeTabId: dup.tabId };
      }
    }
    let seq = existing.length + 1;
    let tabId = `${instanceId}-t${seq}`;
    while (existing.some((tb) => tb.tabId === tabId)) {
      seq += 1;
      tabId = `${instanceId}-t${seq}`;
    }
    const created: TradeGridTab = {
      tabId,
      paneId,
      ...(chartTileId ? { chartTileId } : {}),
    };
    return {
      ...p,
      tabs: [...existing, created],
      activeTabId: created.tabId,
    };
  });
}

export function selectTradeGridPaneTab(
  panes: TradeGridPane[],
  instanceId: string,
  tabId: string,
): TradeGridPane[] {
  return panes.map((p) => {
    if (p.instanceId !== instanceId || !p.tabs || p.tabs.length <= 1) return p;
    if (!p.tabs.some((tb) => tb.tabId === tabId)) return p;
    return { ...p, activeTabId: tabId };
  });
}

export function removeTradeGridPaneTab(
  panes: TradeGridPane[],
  instanceId: string,
  tabId: string,
): TradeGridPane[] {
  const target = panes.find((p) => p.instanceId === instanceId);
  if (!target) return panes;
  const existing = getTradePaneTabs(target);
  const remaining = existing.filter((tb) => tb.tabId !== tabId);
  if (remaining.length === 0) {
    return removeTradeGridPane(panes, instanceId);
  }
  return panes.map((p) => {
    if (p.instanceId !== instanceId) return p;
    if (remaining.length === 1) {
      const only = remaining[0];
      return {
        ...p,
        paneId: only.paneId,
        chartTileId: only.chartTileId,
        tabs: undefined,
        activeTabId: undefined,
      };
    }
    const nextActive =
      p.activeTabId === tabId ? remaining[0].tabId : p.activeTabId;
    return { ...p, tabs: remaining, activeTabId: nextActive };
  });
}

export function removeTradeGridPane(
  panes: TradeGridPane[],
  instanceId: string,
): TradeGridPane[] {
  return removeGridPaneWithSiblingExpand(panes, instanceId, TRADE_GRID_BOUNDS);
}

export function focusOrAddTradeGridPane(
  panes: TradeGridPane[],
  paneId: FreeformPaneId,
): TradeGridPane[] {
  for (const p of panes) {
    const tabs = getTradePaneTabs(p);
    const match = tabs.find((tb) => tb.paneId === paneId && !tb.chartTileId);
    if (match) {
      if (p.tabs && p.tabs.length > 1) {
        return selectTradeGridPaneTab(panes, p.instanceId, match.tabId);
      }
      return panes;
    }
  }
  return addTradeGridPane(panes, paneId);
}

function isValidPaneId(id: unknown): id is FreeformPaneId {
  return (
    typeof id === "string" &&
    (Boolean(getTradePaneCatalogEntry(id as FreeformPaneId)) ||
      id === "intel" ||
      id === "studio")
  );
}

export function parseTradeFluidGridLayout(
  raw: Record<string, unknown> | null | undefined,
): TradeGridPane[] | null {
  if (!raw || typeof raw !== "object") return null;
  if (raw.kind !== "fased-fluid-grid/1" || !Array.isArray(raw.panes)) {
    return null;
  }
  const clean: TradeGridPane[] = [];
  for (const item of raw.panes) {
    if (!item || typeof item !== "object") continue;
    const p = item as Record<string, unknown>;
    if (typeof p.instanceId !== "string" || !isValidPaneId(p.paneId)) continue;
    const x = typeof p.x === "number" ? p.x : 0;
    const y = typeof p.y === "number" ? p.y : 0;
    const w = typeof p.w === "number" ? p.w : 6;
    const h = typeof p.h === "number" ? p.h : 10;
    let tabs: TradeGridTab[] | undefined;
    if (Array.isArray(p.tabs) && p.tabs.length > 1) {
      const validTabs: TradeGridTab[] = [];
      for (const tb of p.tabs) {
        if (!tb || typeof tb !== "object") continue;
        const tRec = tb as Record<string, unknown>;
        if (typeof tRec.tabId !== "string" || !isValidPaneId(tRec.paneId)) {
          continue;
        }
        validTabs.push({
          tabId: tRec.tabId,
          paneId: tRec.paneId,
          ...(typeof tRec.chartTileId === "string"
            ? { chartTileId: tRec.chartTileId }
            : {}),
        });
      }
      if (validTabs.length > 1) tabs = validTabs;
    }
    clean.push({
      instanceId: p.instanceId,
      paneId: p.paneId,
      ...(typeof p.chartTileId === "string"
        ? { chartTileId: p.chartTileId }
        : {}),
      x: clampGridInt(x, 0, TRADE_GRID_COLS - TRADE_MIN_PANE_W),
      y: Math.max(0, Math.round(y)),
      w: clampGridInt(w, TRADE_MIN_PANE_W, TRADE_GRID_COLS),
      h: clampGridInt(h, TRADE_MIN_PANE_H, TRADE_MAX_GRID_ROWS),
      ...(tabs ? { tabs } : {}),
      ...(tabs && typeof p.activeTabId === "string"
        ? { activeTabId: p.activeTabId }
        : tabs
          ? { activeTabId: tabs[0].tabId }
          : {}),
    });
  }
  return clean.length > 0 ? compactTradeGridVertically(clean) : null;
}

export function serializeTradeFluidGridLayout(
  panes: TradeGridPane[],
): TradeFluidGridLayout {
  return {
    kind: "fased-fluid-grid/1",
    panes,
  };
}
