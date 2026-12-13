import type {
  FreeformPaneId,
  TradeTerminalTemplateId,
} from "../../market-data";
import { getTradePaneCatalogEntry } from "./trade-terminal-templates";

export const TRADE_GRID_COLS = 24;
export const TRADE_GRID_VIEWPORT_ROWS = 24;
export const TRADE_MIN_PANE_W = 4;
export const TRADE_MIN_PANE_H = 5;
export const TRADE_MAX_GRID_ROWS = 64;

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

function clampInt(v: number, min: number, max: number): number {
  return Math.max(min, Math.min(max, Math.round(v)));
}

export function tradePanesOverlap(
  a: Pick<TradeGridPane, "x" | "y" | "w" | "h">,
  b: Pick<TradeGridPane, "x" | "y" | "w" | "h">,
): boolean {
  return (
    a.x < b.x + b.w && a.x + a.w > b.x && a.y < b.y + b.h && a.y + a.h > b.y
  );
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
        ["ticket", "orderflow", "watchlist", "options"],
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
      makeGridPane(
        "tg-heatmap",
        ["news_heatmap", "news_pulse", "live_tv"],
        12,
        13,
        6,
        11,
      ),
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
  const placed: TradeGridPane[] = [];
  const ordered = [...panes].sort((a, b) => {
    if (a.instanceId === pinnedId) return -1;
    if (b.instanceId === pinnedId) return 1;
    return a.y - b.y || a.x - b.x;
  });

  for (const item of ordered) {
    const w = clampInt(item.w, TRADE_MIN_PANE_W, TRADE_GRID_COLS);
    const h = clampInt(item.h, TRADE_MIN_PANE_H, TRADE_MAX_GRID_ROWS);
    const x = clampInt(item.x, 0, TRADE_GRID_COLS - w);
    let y = Math.max(0, Math.round(item.y));

    if (item.instanceId === pinnedId) {
      placed.push({ ...item, x, y, w, h });
      continue;
    }

    let guard = 0;
    while (guard < 80) {
      const hit = placed.find((p) => tradePanesOverlap({ x, y, w, h }, p));
      if (!hit) break;
      y = hit.y + hit.h;
      guard += 1;
    }

    while (y > 0) {
      const candidate = { x, y: y - 1, w, h };
      if (placed.some((p) => tradePanesOverlap(candidate, p))) break;
      y -= 1;
    }

    placed.push({ ...item, x, y, w, h });
  }

  const byId = new Map(placed.map((p) => [p.instanceId, p]));
  return panes.map((p) => byId.get(p.instanceId) ?? p);
}

export function findFreeTradeGridSlot(
  panes: TradeGridPane[],
  w: number,
  h: number,
): { x: number; y: number } {
  const cw = clampInt(w, TRADE_MIN_PANE_W, TRADE_GRID_COLS);
  const ch = clampInt(h, TRADE_MIN_PANE_H, TRADE_MAX_GRID_ROWS);
  const maxY = panes.reduce((m, p) => Math.max(m, p.y + p.h), 0);
  for (let y = 0; y <= maxY + 1; y++) {
    for (let x = 0; x <= TRADE_GRID_COLS - cw; x++) {
      if (!panes.some((p) => tradePanesOverlap({ x, y, w: cw, h: ch }, p))) {
        return { x, y };
      }
    }
  }
  return { x: 0, y: maxY };
}

export function moveTradeGridPane(
  panes: TradeGridPane[],
  instanceId: string,
  rawX: number,
  rawY: number,
  swapTargetId?: string,
): TradeGridPane[] {
  const active = panes.find((p) => p.instanceId === instanceId);
  if (!active) return panes;

  if (swapTargetId && swapTargetId !== instanceId) {
    const target = panes.find((p) => p.instanceId === swapTargetId);
    if (target) {
      const swapped = panes.map((p) => {
        if (p.instanceId === active.instanceId) {
          return { ...p, x: target.x, y: target.y, w: target.w, h: target.h };
        }
        if (p.instanceId === target.instanceId) {
          return { ...p, x: active.x, y: active.y, w: active.w, h: active.h };
        }
        return p;
      });
      return compactTradeGridVertically(swapped);
    }
  }

  const x = clampInt(rawX, 0, TRADE_GRID_COLS - active.w);
  const y = Math.max(0, Math.round(rawY));
  const moved = panes.map((p) =>
    p.instanceId === instanceId ? { ...p, x, y } : p,
  );
  return compactTradeGridVertically(moved, instanceId);
}

/**
 * Resizes a pane on the 24x24 grid. When dragging an edge adjacent to neighboring
 * panes, smoothly adjusts directly touching neighbors if they stay >= min size so
 * resizing Chart vs Positions or Chart vs Ticket behaves like a fluid split pane
 * rather than shoving neighbors off-screen.
 */
export function resizeTradeGridPane(
  panes: TradeGridPane[],
  instanceId: string,
  rawW: number,
  rawH: number,
): TradeGridPane[] {
  const active = panes.find((p) => p.instanceId === instanceId);
  if (!active) return panes;

  const nextW = clampInt(rawW, TRADE_MIN_PANE_W, TRADE_GRID_COLS - active.x);
  const nextH = clampInt(rawH, TRADE_MIN_PANE_H, TRADE_MAX_GRID_ROWS);
  const oldRight = active.x + active.w;
  const newRight = active.x + nextW;
  const oldBottom = active.y + active.h;
  const newBottom = active.y + nextH;

  let next = panes.map((p) =>
    p.instanceId === instanceId ? { ...p, w: nextW, h: nextH } : p,
  );

  // Smooth horizontal edge coupling: adjust directly touching right-side neighbors
  // when widening or narrowing horizontally and every touching neighbor stays valid.
  if (newRight !== oldRight) {
    const rightNeighbors = next.filter(
      (p) =>
        p.instanceId !== instanceId &&
        p.x === oldRight &&
        p.y < Math.max(oldBottom, newBottom) &&
        p.y + p.h > active.y,
    );
    if (rightNeighbors.length > 0) {
      const dx = newRight - oldRight;
      const canAdjustAll = rightNeighbors.every(
        (nb) => nb.w - dx >= TRADE_MIN_PANE_W && nb.x + dx >= 0,
      );
      if (canAdjustAll) {
        const nbIds = new Set(rightNeighbors.map((nb) => nb.instanceId));
        next = next.map((p) =>
          nbIds.has(p.instanceId) ? { ...p, x: p.x + dx, w: p.w - dx } : p,
        );
      }
    }
  }

  // Smooth vertical edge coupling: adjust directly touching bottom-side neighbors
  // (e.g. resizing Chart vs Positions) when every touching neighbor stays >= min H.
  if (newBottom !== oldBottom) {
    const bottomNeighbors = next.filter(
      (p) =>
        p.instanceId !== instanceId &&
        p.y === oldBottom &&
        p.x < Math.max(oldRight, newRight) &&
        p.x + p.w > active.x,
    );
    if (bottomNeighbors.length > 0) {
      const dy = newBottom - oldBottom;
      const canAdjustAll = bottomNeighbors.every(
        (nb) => nb.h - dy >= TRADE_MIN_PANE_H && nb.y + dy >= 0,
      );
      if (canAdjustAll) {
        const nbIds = new Set(bottomNeighbors.map((nb) => nb.instanceId));
        next = next.map((p) =>
          nbIds.has(p.instanceId) ? { ...p, y: p.y + dy, h: p.h - dy } : p,
        );
      }
    }
  }

  return compactTradeGridVertically(next, instanceId);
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
  if (panes.length <= 1) return panes;
  const filtered = panes.filter((p) => p.instanceId !== instanceId);
  // Expand horizontal sibling cleanly if removing a pane leaves an empty vertical band
  const removed = panes.find((p) => p.instanceId === instanceId);
  if (removed) {
    const leftSibling = filtered.find(
      (p) =>
        p.x + p.w === removed.x &&
        p.y === removed.y &&
        p.h === removed.h &&
        p.w + removed.w <= TRADE_GRID_COLS,
    );
    if (leftSibling) {
      return compactTradeGridVertically(
        filtered.map((p) =>
          p.instanceId === leftSibling.instanceId
            ? { ...p, w: p.w + removed.w }
            : p,
        ),
      );
    }
    const rightSibling = filtered.find(
      (p) =>
        p.x === removed.x + removed.w &&
        p.y === removed.y &&
        p.h === removed.h &&
        p.w + removed.w <= TRADE_GRID_COLS,
    );
    if (rightSibling) {
      return compactTradeGridVertically(
        filtered.map((p) =>
          p.instanceId === rightSibling.instanceId
            ? { ...p, x: removed.x, w: p.w + removed.w }
            : p,
        ),
      );
    }
  }
  return compactTradeGridVertically(filtered);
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
      x: clampInt(x, 0, TRADE_GRID_COLS - TRADE_MIN_PANE_W),
      y: Math.max(0, Math.round(y)),
      w: clampInt(w, TRADE_MIN_PANE_W, TRADE_GRID_COLS),
      h: clampInt(h, TRADE_MIN_PANE_H, TRADE_MAX_GRID_ROWS),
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
