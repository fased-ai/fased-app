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
} from "../../components/terminal/terminal-grid-math";

export type MinePaneKind =
  | "chart"
  | "composer"
  | "records"
  | "depth"
  | "stake"
  | "portfolio"
  | "assets"
  | "journal";

export type MinePaneGroup = "terminal" | "portfolio";

export interface MinePaneCatalogEntry {
  kind: MinePaneKind;
  label: string;
  shortLabel: string;
  group: MinePaneGroup;
  defaultW: number;
  defaultH: number;
  flush?: boolean;
  bodyScroll?: boolean;
}

export interface MinePaneTab {
  id: string;
  kind: MinePaneKind;
}

export interface MinePaneInstance extends GridRect {
  kind: MinePaneKind;
  tabs?: MinePaneTab[];
  activeTabId?: string;
}

export interface MineTemplateDef {
  id: string;
  name: string;
  description: string;
  panes: Omit<MinePaneInstance, "instanceId">[];
}

export interface MineCustomTemplate {
  id: string;
  name: string;
  createdAt: number;
  panes: MinePaneInstance[];
}

export interface MineTerminalState {
  activeTemplateId: string;
  panesByTemplate: Record<string, MinePaneInstance[]>;
  customTemplates: MineCustomTemplate[];
  /** Tracks whether the user explicitly customized Classic panes via drag/resize/add/remove. */
  classicCustomized?: boolean;
}

export const MINE_TERMINAL_STORAGE_KEY = "fased.mine.terminal.v1";

export const MINE_GRID_BOUNDS: GridBoundsOptions = {
  cols: TERMINAL_GRID_COLS,
  minW: TERMINAL_MIN_PANE_W,
  minH: TERMINAL_MIN_PANE_H,
  maxRows: TERMINAL_MAX_GRID_ROWS,
};

export const MINE_PANE_GROUPS: ReadonlyArray<{
  id: MinePaneGroup;
  label: string;
}> = [
  { id: "terminal", label: "Mining" },
  { id: "portfolio", label: "Analytics" },
];

export const MINE_PANE_CATALOG: readonly MinePaneCatalogEntry[] = [
  {
    kind: "chart",
    label: "Chart",
    shortLabel: "Chart",
    group: "terminal",
    defaultW: 17,
    defaultH: 13,
    flush: true,
  },
  {
    kind: "composer",
    label: "Mine Composer",
    shortLabel: "Mine",
    group: "terminal",
    defaultW: 7,
    defaultH: 24,
    flush: true,
  },
  {
    kind: "records",
    label: "Records",
    shortLabel: "Records",
    group: "terminal",
    defaultW: 17,
    defaultH: 11,
    bodyScroll: true,
  },
  {
    kind: "depth",
    label: "Depth & Rounds",
    shortLabel: "Depth",
    group: "terminal",
    defaultW: 5,
    defaultH: 20,
    flush: true,
  },
  {
    kind: "stake",
    label: "Stake",
    shortLabel: "Stake",
    group: "portfolio",
    defaultW: 10,
    defaultH: 12,
    bodyScroll: true,
  },
  {
    kind: "portfolio",
    label: "Portfolio",
    shortLabel: "Portfolio",
    group: "portfolio",
    defaultW: 10,
    defaultH: 14,
    bodyScroll: true,
  },
  {
    kind: "assets",
    label: "Assets",
    shortLabel: "Assets",
    group: "portfolio",
    defaultW: 10,
    defaultH: 14,
    bodyScroll: true,
  },
  {
    kind: "journal",
    label: "Journal",
    shortLabel: "Journal",
    group: "portfolio",
    defaultW: 11,
    defaultH: 12,
    bodyScroll: true,
  },
];

const MINE_CATALOG_BY_KIND = new Map<MinePaneKind, MinePaneCatalogEntry>(
  MINE_PANE_CATALOG.map((e) => [e.kind, e]),
);

export function getMineCatalogEntry(kind: MinePaneKind): MinePaneCatalogEntry {
  return MINE_CATALOG_BY_KIND.get(kind) ?? MINE_PANE_CATALOG[0];
}

export const MINE_TEMPLATES: readonly MineTemplateDef[] = [
  {
    id: "classic",
    name: "Classic",
    description: "BTC Chart, Records dock & sticky Mine Composer",
    panes: [
      { kind: "chart", x: 0, y: 0, w: 17, h: 13 },
      { kind: "records", x: 0, y: 13, w: 17, h: 11 },
      { kind: "composer", x: 17, y: 0, w: 7, h: 24 },
    ],
  },
  {
    id: "pro_depth",
    name: "Pro Depth",
    description: "Chart, Records, A-E Depth & Rounds + Mine Composer",
    panes: [
      { kind: "chart", x: 0, y: 0, w: 13, h: 13 },
      { kind: "records", x: 0, y: 13, w: 13, h: 11 },
      { kind: "depth", x: 13, y: 0, w: 4, h: 24 },
      { kind: "composer", x: 17, y: 0, w: 7, h: 24 },
    ],
  },
  {
    id: "staker_portfolio",
    name: "Staker + Portfolio",
    description: "Chart, WENSAT/FCOD Stake, Portfolio & Mine Composer",
    panes: [
      { kind: "chart", x: 0, y: 0, w: 10, h: 12 },
      { kind: "stake", x: 0, y: 12, w: 10, h: 12 },
      { kind: "portfolio", x: 10, y: 0, w: 7, h: 24 },
      { kind: "composer", x: 17, y: 0, w: 7, h: 24 },
    ],
  },
  {
    id: "analytics",
    name: "Analytics",
    description: "Chart, Journal, Assets, Depth & Mine Composer",
    panes: [
      { kind: "chart", x: 0, y: 0, w: 11, h: 13 },
      { kind: "journal", x: 0, y: 13, w: 11, h: 11 },
      { kind: "assets", x: 11, y: 0, w: 6, h: 14 },
      { kind: "depth", x: 11, y: 14, w: 6, h: 10 },
      { kind: "composer", x: 17, y: 0, w: 7, h: 24 },
    ],
  },
];

export type MineLayoutPresetHint = "default" | "flipped" | "pro";

export function buildClassicPanesForPreset(
  layoutPreset: MineLayoutPresetHint = "default",
): MinePaneInstance[] {
  if (layoutPreset === "flipped") {
    return [
      {
        instanceId: "classic-composer-1",
        kind: "composer",
        x: 0,
        y: 0,
        w: 7,
        h: 24,
      },
      {
        instanceId: "classic-chart-2",
        kind: "chart",
        x: 7,
        y: 0,
        w: 17,
        h: 13,
      },
      {
        instanceId: "classic-records-3",
        kind: "records",
        x: 7,
        y: 13,
        w: 17,
        h: 11,
      },
    ];
  }
  if (layoutPreset === "pro") {
    return [
      {
        instanceId: "classic-chart-1",
        kind: "chart",
        x: 0,
        y: 0,
        w: 13,
        h: 13,
      },
      {
        instanceId: "classic-records-2",
        kind: "records",
        x: 0,
        y: 13,
        w: 13,
        h: 11,
      },
      {
        instanceId: "classic-depth-3",
        kind: "depth",
        x: 13,
        y: 0,
        w: 4,
        h: 24,
      },
      {
        instanceId: "classic-composer-4",
        kind: "composer",
        x: 17,
        y: 0,
        w: 7,
        h: 24,
      },
    ];
  }
  return [
    { instanceId: "classic-chart-1", kind: "chart", x: 0, y: 0, w: 17, h: 13 },
    {
      instanceId: "classic-records-2",
      kind: "records",
      x: 0,
      y: 13,
      w: 17,
      h: 11,
    },
    {
      instanceId: "classic-composer-3",
      kind: "composer",
      x: 17,
      y: 0,
      w: 7,
      h: 24,
    },
  ];
}

export function buildMineTemplatePanes(
  templateId: string,
  layoutPreset: MineLayoutPresetHint = "default",
): MinePaneInstance[] {
  if (templateId === "classic") {
    return buildClassicPanesForPreset(layoutPreset);
  }
  const tpl =
    MINE_TEMPLATES.find((t) => t.id === templateId) ?? MINE_TEMPLATES[0];
  return tpl.panes.map((p, idx) => ({
    ...p,
    instanceId: `${tpl.id}-${p.kind}-${idx + 1}`,
  }));
}

export function getMinePaneTabs(pane: MinePaneInstance): MinePaneTab[] {
  if (Array.isArray(pane.tabs) && pane.tabs.length > 0) {
    return pane.tabs;
  }
  return [{ id: `${pane.instanceId}-t0`, kind: pane.kind }];
}

export function resolveMineActiveTab(pane: MinePaneInstance): MinePaneTab {
  const tabs = getMinePaneTabs(pane);
  if (pane.activeTabId) {
    const found = tabs.find((t) => t.id === pane.activeTabId);
    if (found) return found;
  }
  return tabs[0];
}

export function sanitizeMinePanes(
  raw: unknown,
  fallbackTemplateId = "classic",
  layoutPreset: MineLayoutPresetHint = "default",
): MinePaneInstance[] {
  if (!Array.isArray(raw) || raw.length === 0) {
    return buildMineTemplatePanes(fallbackTemplateId, layoutPreset);
  }
  const seen = new Set<string>();
  const out: MinePaneInstance[] = [];
  for (let i = 0; i < raw.length; i++) {
    const item = raw[i] as Partial<MinePaneInstance> | null;
    if (!item || typeof item !== "object") continue;
    if (!item.kind || !MINE_CATALOG_BY_KIND.has(item.kind)) continue;
    const rawId =
      typeof item.instanceId === "string" && item.instanceId.trim()
        ? item.instanceId.trim()
        : `mine-${item.kind}-${i + 1}`;
    const instanceId = seen.has(rawId) ? `${rawId}-${i}` : rawId;
    seen.add(instanceId);
    const entry = getMineCatalogEntry(item.kind);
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

    let tabs: MinePaneTab[] | undefined;
    if (Array.isArray(item.tabs) && item.tabs.length > 0) {
      const validTabs: MinePaneTab[] = [];
      for (let ti = 0; ti < item.tabs.length; ti++) {
        const tb = item.tabs[ti] as Partial<MinePaneTab> | null;
        if (!tb || !tb.kind || !MINE_CATALOG_BY_KIND.has(tb.kind)) continue;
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
    return buildMineTemplatePanes(fallbackTemplateId, layoutPreset);
  }
  return compactGridVertically(out, undefined, MINE_GRID_BOUNDS);
}

function getMineStorage(): Storage | null {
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

export function loadMineTerminalState(
  layoutPreset: MineLayoutPresetHint = "default",
): MineTerminalState {
  const defaultState: MineTerminalState = {
    activeTemplateId: "classic",
    panesByTemplate: {
      classic: buildClassicPanesForPreset(layoutPreset),
    },
    customTemplates: [],
    classicCustomized: false,
  };
  try {
    const raw = getMineStorage()?.getItem(MINE_TERMINAL_STORAGE_KEY);
    if (!raw) return defaultState;
    const parsed = JSON.parse(raw) as Partial<MineTerminalState>;
    const activeTemplateId =
      typeof parsed.activeTemplateId === "string" &&
      (MINE_TEMPLATES.some((t) => t.id === parsed.activeTemplateId) ||
        parsed.activeTemplateId === "custom")
        ? parsed.activeTemplateId
        : "classic";
    const panesByTemplate: Record<string, MinePaneInstance[]> = {};
    if (parsed.panesByTemplate && typeof parsed.panesByTemplate === "object") {
      for (const [k, v] of Object.entries(parsed.panesByTemplate)) {
        panesByTemplate[k] = sanitizeMinePanes(v, k, layoutPreset);
      }
    }
    if (!panesByTemplate[activeTemplateId]) {
      panesByTemplate[activeTemplateId] = buildMineTemplatePanes(
        activeTemplateId,
        layoutPreset,
      );
    }
    const customTemplates: MineCustomTemplate[] = Array.isArray(
      parsed.customTemplates,
    )
      ? parsed.customTemplates
          .filter(
            (c): c is MineCustomTemplate =>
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
            panes: sanitizeMinePanes(c.panes, "classic", layoutPreset),
          }))
      : [];
    return {
      activeTemplateId,
      panesByTemplate,
      customTemplates,
      classicCustomized: Boolean(parsed.classicCustomized),
    };
  } catch {
    return defaultState;
  }
}

export function saveMineTerminalState(state: MineTerminalState): void {
  try {
    getMineStorage()?.setItem(MINE_TERMINAL_STORAGE_KEY, JSON.stringify(state));
  } catch {
    /* ignore storage quota */
  }
}

export function addMinePane(
  panes: MinePaneInstance[],
  kind: MinePaneKind,
): MinePaneInstance[] {
  const entry = getMineCatalogEntry(kind);
  const slot = findFreeGridSlot(
    panes,
    entry.defaultW,
    entry.defaultH,
    MINE_GRID_BOUNDS,
  );
  const instanceId = `mine-${kind}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`;
  const next: MinePaneInstance = {
    instanceId,
    kind,
    x: slot.x,
    y: slot.y,
    w: entry.defaultW,
    h: entry.defaultH,
  };
  return compactGridVertically([...panes, next], undefined, MINE_GRID_BOUNDS);
}

export function moveMinePane(
  panes: MinePaneInstance[],
  instanceId: string,
  rawX: number,
  rawY: number,
  swapTargetId?: string,
): MinePaneInstance[] {
  return moveGridPane(
    panes,
    instanceId,
    rawX,
    rawY,
    swapTargetId,
    MINE_GRID_BOUNDS,
  );
}

export function resizeMinePane(
  panes: MinePaneInstance[],
  instanceId: string,
  rawW: number,
  rawH: number,
): MinePaneInstance[] {
  return resizeGridPane(panes, instanceId, rawW, rawH, MINE_GRID_BOUNDS);
}

export function removeMinePane(
  panes: MinePaneInstance[],
  instanceId: string,
): MinePaneInstance[] {
  return removeGridPaneWithSiblingExpand(panes, instanceId, MINE_GRID_BOUNDS);
}

export function addMinePaneTab(
  panes: MinePaneInstance[],
  instanceId: string,
  kind: MinePaneKind,
): MinePaneInstance[] {
  return panes.map((pane) => {
    if (pane.instanceId !== instanceId) return pane;
    const tabs = getMinePaneTabs(pane);
    const newTabId = `${instanceId}-t-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 5)}`;
    return {
      ...pane,
      kind,
      tabs: [...tabs, { id: newTabId, kind }],
      activeTabId: newTabId,
    };
  });
}

export function selectMinePaneTab(
  panes: MinePaneInstance[],
  instanceId: string,
  tabId: string,
): MinePaneInstance[] {
  return panes.map((pane) => {
    if (pane.instanceId !== instanceId) return pane;
    const tabs = getMinePaneTabs(pane);
    const found = tabs.find((t) => t.id === tabId);
    if (!found) return pane;
    return { ...pane, kind: found.kind, activeTabId: found.id };
  });
}

export function removeMinePaneTab(
  panes: MinePaneInstance[],
  instanceId: string,
  tabId: string,
): MinePaneInstance[] {
  const target = panes.find((p) => p.instanceId === instanceId);
  if (!target) return panes;
  const tabs = getMinePaneTabs(target);
  if (tabs.length <= 1) {
    return removeMinePane(panes, instanceId);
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

export function isPureClassicPanes(panes: MinePaneInstance[]): boolean {
  if (panes.length < 3 || panes.length > 4) return false;
  const allowed = new Set<MinePaneKind>([
    "chart",
    "records",
    "composer",
    "depth",
  ]);
  for (const p of panes) {
    if (!allowed.has(p.kind)) return false;
    if (p.tabs && p.tabs.length > 1) return false;
  }
  return (
    panes.some((p) => p.kind === "chart") &&
    panes.some((p) => p.kind === "records") &&
    panes.some((p) => p.kind === "composer")
  );
}
