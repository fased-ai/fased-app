import { commitLayout } from "./workspace-layout-storage";
import {
  defaultTradeWorkspaceConfig,
  layoutTileCount,
  parseTradeWorkspaceConfig,
  TRADE_STORAGE_KEY,
  type FreeformPaneId,
  type OrderflowTab,
  type TradeLayoutMode,
  type TradeTerminalTemplateId,
  type TradeWorkspaceConfig,
} from "./market-data";

const HUB_FULL_ID_PREFIX = "hub-bp:";

function storedTemplateId(value: string) {
  const id = value.trim();
  return id.slice(
    0,
    id.startsWith(HUB_FULL_ID_PREFIX) ? HUB_FULL_ID_PREFIX.length + 64 : 64,
  );
}

export const TRADE_WORKSPACES_STORAGE_KEY = "fased.trade.workspaces.v2";

export type TradeSavedWorkspace = {
  id: string;
  name: string;
  updatedAt: string;
  config: TradeWorkspaceConfig;
};

export type TradeWorkspaceTemplate = {
  id: string;
  name: string;
  createdAt: string;
  config: TradeWorkspaceConfig;
};

export type TradeWorkspaceStore = {
  version: 2;
  activeWorkspaceId: string;
  compactTabs: boolean;
  workspaces: TradeSavedWorkspace[];
  templates: TradeWorkspaceTemplate[];
};

const MAX_WORKSPACES = 24;
const MAX_TEMPLATES = 24;

function makeId(prefix: string): string {
  if (
    typeof crypto !== "undefined" &&
    typeof crypto.randomUUID === "function"
  ) {
    return `${prefix}-${crypto.randomUUID().slice(0, 8)}`;
  }
  return `${prefix}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`;
}

export function cloneTradeWorkspaceConfig(
  cfg: TradeWorkspaceConfig,
): TradeWorkspaceConfig {
  return parseTradeWorkspaceConfig(JSON.stringify(cfg));
}

export function workspaceLabelSummary(config: TradeWorkspaceConfig): string {
  const count = layoutTileCount(config.layout);
  const visible = config.tiles.slice(0, count);
  const active =
    visible.find((t) => t.id === config.activeTileId) ?? visible[0];
  if (!active) return "BTC";
  const sym = active.label?.trim() || active.symbol || "BTC";
  return count > 1 ? `${sym} +${count - 1}` : sym;
}

function nextWorkspaceName(
  existing: readonly { name: string }[],
  base = "Workspace",
): string {
  const used = new Set(existing.map((w) => w.name.toLowerCase()));
  let idx = 1;
  while (used.has(`${base} ${idx}`.toLowerCase())) {
    idx += 1;
  }
  return `${base} ${idx}`;
}

export function defaultTradeWorkspaceStore(
  initialConfig?: TradeWorkspaceConfig,
): TradeWorkspaceStore {
  const cfg = cloneTradeWorkspaceConfig(
    initialConfig ?? defaultTradeWorkspaceConfig(),
  );
  return {
    version: 2,
    activeWorkspaceId: "ws-1",
    compactTabs: false,
    workspaces: [
      {
        id: "ws-1",
        name: "Workspace 1",
        updatedAt: new Date().toISOString(),
        config: cfg,
      },
    ],
    templates: [],
  };
}

export function parseTradeWorkspaceStore(
  raw: string | null,
  legacyRaw?: string | null,
): TradeWorkspaceStore {
  if (!raw) {
    const legacy = legacyRaw
      ? parseTradeWorkspaceConfig(legacyRaw)
      : defaultTradeWorkspaceConfig();
    return defaultTradeWorkspaceStore(legacy);
  }
  try {
    const parsed = JSON.parse(raw) as Partial<TradeWorkspaceStore>;
    if (!parsed || parsed.version !== 2 || !Array.isArray(parsed.workspaces)) {
      return defaultTradeWorkspaceStore(
        legacyRaw ? parseTradeWorkspaceConfig(legacyRaw) : undefined,
      );
    }
    const workspaces: TradeSavedWorkspace[] = [];
    const seenIds = new Set<string>();
    for (const item of parsed.workspaces.slice(0, MAX_WORKSPACES)) {
      if (!item || typeof item !== "object") continue;
      const id =
        typeof item.id === "string" && item.id.trim()
          ? item.id.trim().slice(0, 64)
          : makeId("ws");
      if (seenIds.has(id)) continue;
      seenIds.add(id);
      const name =
        typeof item.name === "string" && item.name.trim()
          ? item.name.trim().slice(0, 48)
          : nextWorkspaceName(workspaces);
      const config = parseTradeWorkspaceConfig(
        item.config ? JSON.stringify(item.config) : null,
      );
      workspaces.push({
        id,
        name,
        updatedAt:
          typeof item.updatedAt === "string" && item.updatedAt
            ? item.updatedAt
            : new Date().toISOString(),
        config,
      });
    }
    if (workspaces.length === 0) {
      return defaultTradeWorkspaceStore();
    }
    const activeWorkspaceId =
      typeof parsed.activeWorkspaceId === "string" &&
      workspaces.some((w) => w.id === parsed.activeWorkspaceId)
        ? parsed.activeWorkspaceId
        : workspaces[0].id;
    const templates: TradeWorkspaceTemplate[] = [];
    const seenTplIds = new Set<string>();
    if (Array.isArray(parsed.templates)) {
      for (const tpl of parsed.templates.slice(0, MAX_TEMPLATES)) {
        if (!tpl || typeof tpl !== "object") continue;
        const id =
          typeof tpl.id === "string" && tpl.id.trim()
            ? storedTemplateId(tpl.id)
            : makeId("tpl");
        if (seenTplIds.has(id)) continue;
        seenTplIds.add(id);
        const name =
          typeof tpl.name === "string" && tpl.name.trim()
            ? tpl.name.trim().slice(0, 48)
            : `Template ${templates.length + 1}`;
        templates.push({
          id,
          name,
          createdAt:
            typeof tpl.createdAt === "string" && tpl.createdAt
              ? tpl.createdAt
              : new Date().toISOString(),
          config: parseTradeWorkspaceConfig(
            tpl.config ? JSON.stringify(tpl.config) : null,
          ),
        });
      }
    }
    return {
      version: 2,
      activeWorkspaceId,
      compactTabs: Boolean(parsed.compactTabs),
      workspaces,
      templates,
    };
  } catch {
    return defaultTradeWorkspaceStore(
      legacyRaw ? parseTradeWorkspaceConfig(legacyRaw) : undefined,
    );
  }
}

export function resolveWorkspaceFromHash(hash: string): string | null {
  const qIndex = hash.indexOf("?");
  if (qIndex < 0) return null;
  const params = new URLSearchParams(hash.slice(qIndex + 1));
  const ws = params.get("ws")?.trim();
  return ws ? ws : null;
}

export function buildWorkspaceHash(id: string): string {
  return `#trade?ws=${encodeURIComponent(id)}`;
}

const VALID_POPOUT_PANES = new Set<FreeformPaneId>([
  "chart",
  "ticket",
  "positions",
  "orderbook",
  "tape",
  "orderflow",
  "watchlist",
  "alerts",
  "copilot",
  "objects",
  "journal",
  "tasks",
  "news_wire",
  "calendar",
  "news_heatmap",
  "news_matrix",
  "news_pulse",
  "news_map",
  "predictions",
  "intel",
  "studio",
]);

export function resolvePopoutFromHash(hash: string): {
  popout: FreeformPaneId | null;
  tileId: string | null;
} {
  const qIndex = hash.indexOf("?");
  if (qIndex < 0) return { popout: null, tileId: null };
  const params = new URLSearchParams(hash.slice(qIndex + 1));
  const rawPop = params.get("popout")?.trim() as FreeformPaneId | undefined;
  const tileId = params.get("tile")?.trim() || null;
  if (rawPop && VALID_POPOUT_PANES.has(rawPop)) {
    return { popout: rawPop, tileId };
  }
  return { popout: null, tileId: null };
}

export function buildPopoutHash(
  wsId: string,
  paneId: FreeformPaneId,
  tileId?: string | null,
): string {
  const q = new URLSearchParams({ ws: wsId, popout: paneId });
  if (tileId) q.set("tile", tileId);
  return `#trade?${q.toString()}`;
}

export function loadTradeWorkspaceStore(
  storage: Pick<Storage, "getItem" | "setItem"> | null = typeof window !==
  "undefined"
    ? window.localStorage
    : null,
  hash: string = typeof window !== "undefined" ? window.location.hash : "",
): TradeWorkspaceStore {
  if (!storage) return defaultTradeWorkspaceStore();
  let raw: string | null = null;
  let legacyRaw: string | null = null;
  try {
    raw = storage.getItem(TRADE_WORKSPACES_STORAGE_KEY);
    if (!raw) legacyRaw = storage.getItem(TRADE_STORAGE_KEY);
  } catch {
    // ignore storage read failures
  }
  const store = parseTradeWorkspaceStore(raw, legacyRaw);
  const hashWs = resolveWorkspaceFromHash(hash);
  if (hashWs && store.workspaces.some((w) => w.id === hashWs)) {
    return { ...store, activeWorkspaceId: hashWs };
  }
  return store;
}

export function saveTradeWorkspaceStore(
  store: TradeWorkspaceStore,
  storage: Pick<Storage, "setItem"> | null = typeof window !== "undefined"
    ? window.localStorage
    : null,
): void {
  if (!storage) return;
  try {
    storage.setItem(TRADE_WORKSPACES_STORAGE_KEY, JSON.stringify(store));
    const active = getActiveWorkspace(store);
    storage.setItem(TRADE_STORAGE_KEY, JSON.stringify(active.config));
  } catch {
    // ignore quota errors
  }
}

export function getActiveWorkspace(
  store: TradeWorkspaceStore,
): TradeSavedWorkspace {
  return (
    store.workspaces.find((w) => w.id === store.activeWorkspaceId) ??
    store.workspaces[0]
  );
}

export function selectTradeWorkspace(
  store: TradeWorkspaceStore,
  id: string,
): TradeWorkspaceStore {
  if (!store.workspaces.some((w) => w.id === id)) return store;
  return { ...store, activeWorkspaceId: id };
}

export function createTradeWorkspace(
  store: TradeWorkspaceStore,
  name?: string,
): TradeWorkspaceStore {
  if (store.workspaces.length >= MAX_WORKSPACES) return store;
  const cleanName = name?.trim() || nextWorkspaceName(store.workspaces);
  const id = makeId("ws");
  const ws: TradeSavedWorkspace = {
    id,
    name: cleanName.slice(0, 48),
    updatedAt: new Date().toISOString(),
    config: defaultTradeWorkspaceConfig(),
  };
  return {
    ...store,
    activeWorkspaceId: id,
    workspaces: [...store.workspaces, ws],
  };
}

export function duplicateTradeWorkspace(
  store: TradeWorkspaceStore,
  sourceId?: string,
): TradeWorkspaceStore {
  if (store.workspaces.length >= MAX_WORKSPACES) return store;
  const src =
    store.workspaces.find(
      (w) => w.id === (sourceId ?? store.activeWorkspaceId),
    ) ?? getActiveWorkspace(store);
  const baseCopy = `${src.name.replace(/\s+\(Copy(?:\s+\d+)?\)$/i, "")} (Copy)`;
  const used = new Set(store.workspaces.map((w) => w.name.toLowerCase()));
  let finalName = baseCopy;
  let idx = 2;
  while (used.has(finalName.toLowerCase())) {
    finalName = `${baseCopy.replace(/\(Copy\)$/, `(Copy ${idx})`)}`;
    idx += 1;
  }
  const id = makeId("ws");
  const clone: TradeSavedWorkspace = {
    id,
    name: finalName.slice(0, 48),
    updatedAt: new Date().toISOString(),
    config: cloneTradeWorkspaceConfig(src.config),
  };
  return {
    ...store,
    activeWorkspaceId: id,
    workspaces: [...store.workspaces, clone],
  };
}

export function renameTradeWorkspace(
  store: TradeWorkspaceStore,
  id: string,
  nextName: string,
): TradeWorkspaceStore {
  const clean = nextName.trim().slice(0, 48);
  if (!clean) return store;
  return {
    ...store,
    workspaces: store.workspaces.map((w) =>
      w.id === id
        ? { ...w, name: clean, updatedAt: new Date().toISOString() }
        : w,
    ),
  };
}

export function deleteTradeWorkspace(
  store: TradeWorkspaceStore,
  id: string,
): TradeWorkspaceStore {
  if (store.workspaces.length <= 1) return store;
  const remaining = store.workspaces.filter((w) => w.id !== id);
  if (remaining.length === store.workspaces.length) return store;
  const nextActive =
    store.activeWorkspaceId === id ? remaining[0].id : store.activeWorkspaceId;
  return {
    ...store,
    activeWorkspaceId: nextActive,
    workspaces: remaining,
  };
}

export function updateActiveWorkspaceConfig(
  store: TradeWorkspaceStore,
  config: TradeWorkspaceConfig,
): TradeWorkspaceStore {
  return {
    ...store,
    workspaces: store.workspaces.map((w) =>
      w.id === store.activeWorkspaceId
        ? {
            ...w,
            updatedAt: new Date().toISOString(),
            config: cloneTradeWorkspaceConfig(config),
          }
        : w,
    ),
  };
}

export function resetActiveWorkspace(
  store: TradeWorkspaceStore,
): TradeWorkspaceStore {
  return {
    ...store,
    workspaces: store.workspaces.map((w) =>
      w.id === store.activeWorkspaceId
        ? {
            ...w,
            updatedAt: new Date().toISOString(),
            config: defaultTradeWorkspaceConfig(),
          }
        : w,
    ),
  };
}

export function resetAllWorkspaces(
  store: TradeWorkspaceStore,
): TradeWorkspaceStore {
  const fresh = defaultTradeWorkspaceStore();
  return {
    ...fresh,
    templates: store.templates,
  };
}

export function toggleCompactTabs(
  store: TradeWorkspaceStore,
  next?: boolean,
): TradeWorkspaceStore {
  return {
    ...store,
    compactTabs: typeof next === "boolean" ? next : !store.compactTabs,
  };
}

export function saveWorkspaceAsTemplate(
  store: TradeWorkspaceStore,
  name: string,
  sourceId?: string,
): TradeWorkspaceStore {
  if (store.templates.length >= MAX_TEMPLATES) return store;
  const src =
    store.workspaces.find(
      (w) => w.id === (sourceId ?? store.activeWorkspaceId),
    ) ?? getActiveWorkspace(store);
  const cleanName =
    name.trim().slice(0, 48) || `Template ${store.templates.length + 1}`;
  const tpl: TradeWorkspaceTemplate = {
    id: makeId("tpl"),
    name: cleanName,
    createdAt: new Date().toISOString(),
    config: cloneTradeWorkspaceConfig(src.config),
  };
  return {
    ...store,
    templates: [...store.templates, tpl],
  };
}

export function applyTemplateAsWorkspace(
  store: TradeWorkspaceStore,
  templateId: string,
): TradeWorkspaceStore {
  if (store.workspaces.length >= MAX_WORKSPACES) return store;
  const tpl = store.templates.find((t) => t.id === templateId);
  if (!tpl) return store;
  const id = makeId("ws");
  const used = new Set(store.workspaces.map((w) => w.name.toLowerCase()));
  let wsName = tpl.name;
  let idx = 2;
  while (used.has(wsName.toLowerCase())) {
    wsName = `${tpl.name} ${idx}`;
    idx += 1;
  }
  const ws: TradeSavedWorkspace = {
    id,
    name: wsName.slice(0, 48),
    updatedAt: new Date().toISOString(),
    config: cloneTradeWorkspaceConfig(tpl.config),
  };
  return {
    ...store,
    activeWorkspaceId: id,
    workspaces: [...store.workspaces, ws],
  };
}

export function applyTemplateToActiveWorkspace(
  store: TradeWorkspaceStore,
  templateId: string,
): TradeWorkspaceStore {
  const tpl = store.templates.find((t) => t.id === templateId);
  if (!tpl) return store;
  return {
    ...store,
    workspaces: store.workspaces.map((w) =>
      w.id === store.activeWorkspaceId
        ? {
            ...w,
            updatedAt: new Date().toISOString(),
            config: cloneTradeWorkspaceConfig(tpl.config),
          }
        : w,
    ),
  };
}

export function deleteTemplate(
  store: TradeWorkspaceStore,
  templateId: string,
): TradeWorkspaceStore {
  return {
    ...store,
    templates: store.templates.filter((t) => t.id !== templateId),
  };
}

export type HubDeskBlueprintSpec = {
  id: string;
  name: string;
  symbol?: string;
  preset?: string;
  panes?: string[];
};

const GENERIC_BLUEPRINT_SYMBOLS = new Set([
  "",
  "ALL",
  "MACRO",
  "FED-RATE",
  "WENSAT",
  "CRYPTO",
  "PERPS",
]);

export function buildTradeWorkspaceConfigFromBlueprint(
  spec: Pick<HubDeskBlueprintSpec, "symbol" | "preset" | "panes">,
): TradeWorkspaceConfig {
  const cfg = defaultTradeWorkspaceConfig();
  const preset = String(spec.preset || "")
    .trim()
    .toLowerCase();
  const panes = Array.isArray(spec.panes)
    ? spec.panes
        .map((p) =>
          String(p || "")
            .trim()
            .toLowerCase(),
        )
        .filter(Boolean)
    : [];
  const joinedPanes = panes.join(" ");
  const chartPaneCount = panes.filter((p) => p.startsWith("chart_")).length;

  let layout: TradeLayoutMode = "1x1";
  let terminalTemplate: TradeTerminalTemplateId | undefined;
  let showWatchlist = true;
  let showOrderflow = true;

  if (preset === "minimal_laptop") {
    layout = "1x1";
    terminalTemplate = "compact";
    showWatchlist = false;
    showOrderflow = false;
  } else if (preset === "ultrawide_4chart" || chartPaneCount >= 3) {
    layout = "2x2";
    terminalTemplate = "multi_chart";
  } else if (
    preset === "hl_multi_asset" ||
    preset === "commodities_pit" ||
    preset === "macro_fx_global" ||
    preset === "swing_mtf" ||
    chartPaneCount === 2
  ) {
    layout = "1x2";
    terminalTemplate = "multi_chart";
  } else if (
    preset === "perp_scalper" ||
    preset === "lighter_dom" ||
    preset === "orderflow_inst" ||
    preset === "pro_trader"
  ) {
    terminalTemplate = "scalper";
  } else if (
    preset === "macro_catalyst" ||
    preset === "news_cockpit" ||
    preset === "predictions_desk"
  ) {
    terminalTemplate = "macro";
  } else if (
    preset === "autonomous_fleet" ||
    preset === "ai_copilot_ops" ||
    preset === "strategy_lab"
  ) {
    terminalTemplate = "ai_bots";
  }

  let orderflowTab: OrderflowTab = cfg.orderflowTab;
  if (joinedPanes.includes("heatmap")) {
    orderflowTab = "heatmap";
  } else if (joinedPanes.includes("dom") || joinedPanes.includes("orderbook")) {
    orderflowTab = "dom";
  } else if (
    joinedPanes.includes("tape") ||
    joinedPanes.includes("liquidation")
  ) {
    orderflowTab = "tape";
  } else if (
    joinedPanes.includes("footprint") ||
    joinedPanes.includes("cvd") ||
    joinedPanes.includes("delta")
  ) {
    orderflowTab = "footprint";
  } else if (
    joinedPanes.includes("news") ||
    joinedPanes.includes("calendar") ||
    joinedPanes.includes("macro") ||
    joinedPanes.includes("prediction")
  ) {
    orderflowTab = "intel";
  } else if (
    joinedPanes.includes("journal") ||
    joinedPanes.includes("playbook") ||
    joinedPanes.includes("cro") ||
    joinedPanes.includes("desk")
  ) {
    orderflowTab = "desk";
  } else {
    orderflowTab = "ticket";
  }

  let primaryVenue = cfg.tiles[0]?.venue ?? "hyperliquid";
  if (preset === "solana_sniper" || joinedPanes.includes("solana")) {
    primaryVenue = "solana";
  } else if (preset === "lighter_dom" || joinedPanes.includes("lighter")) {
    primaryVenue = "lighter";
  }

  const rawSymbol = String(spec.symbol || "").trim();
  const normalizedSym = rawSymbol.toUpperCase();
  const hasConcreteSymbol =
    rawSymbol.length > 0 && !GENERIC_BLUEPRINT_SYMBOLS.has(normalizedSym);

  const tiles = cfg.tiles.map((tile, idx) => {
    const next = { ...tile };
    if (idx === 0) {
      next.venue = primaryVenue;
      if (hasConcreteSymbol) {
        next.symbol = rawSymbol;
        next.label = rawSymbol;
      }
      if (preset === "perp_scalper" || preset === "news_cockpit") {
        next.interval = "1m";
      } else if (preset === "lighter_dom") {
        next.interval = "5m";
      } else if (preset === "commodities_pit" || preset === "funding_arb") {
        next.interval = "1h";
      } else if (preset === "macro_fx_global") {
        next.interval = "4h";
      } else if (preset === "swing_mtf") {
        next.interval = "1d";
      }
    } else if (preset === "swing_mtf" && idx === 1) {
      next.venue = primaryVenue;
      if (hasConcreteSymbol) {
        next.symbol = rawSymbol;
        next.label = rawSymbol;
      }
      next.interval = "4h";
    } else if (preset === "swing_mtf" && idx === 2) {
      next.venue = primaryVenue;
      if (hasConcreteSymbol) {
        next.symbol = rawSymbol;
        next.label = rawSymbol;
      }
      next.interval = "15m";
    } else if (preset === "ultrawide_4chart") {
      const quadSymbols = ["BTC", "ETH", "SOL", "xyz:NVDA"];
      const sym = quadSymbols[idx] ?? next.symbol;
      next.venue = "hyperliquid";
      next.symbol = sym;
      next.label = sym;
    }
    return next;
  });

  return parseTradeWorkspaceConfig(
    JSON.stringify({
      ...cfg,
      layout,
      terminalTemplate,
      showWatchlist,
      showOrderflow,
      orderflowTab,
      syncCrosshair: true,
      syncSymbol: preset === "swing_mtf",
      tiles,
    }),
  );
}

export function upsertBlueprintWorkspaceTemplate(
  store: TradeWorkspaceStore,
  blueprint: HubDeskBlueprintSpec,
): {
  store: TradeWorkspaceStore;
  template: TradeWorkspaceTemplate | null;
  updated: boolean;
} {
  const id = String(blueprint.id ?? "")
    .trim()
    .toLowerCase();
  if (!/^[a-z0-9][a-z0-9-]{2,63}$/.test(id))
    return { store, template: null, updated: false };
  // A legacy 56-character slug may belong to any longer package with
  // that prefix. Keep those templates separate until ownership is known.
  const templateId = id.length >= 56 ? HUB_FULL_ID_PREFIX + id : `hub-bp-${id}`;
  const cleanName =
    String(blueprint.name || blueprint.id || "Hub Desk")
      .trim()
      .slice(0, 48) || "Hub Desk";
  const config = buildTradeWorkspaceConfigFromBlueprint(blueprint);
  const template: TradeWorkspaceTemplate = {
    id: templateId,
    name: cleanName,
    createdAt: new Date().toISOString(),
    config,
  };
  const existingIdx = store.templates.findIndex((t) => t.id === templateId);
  if (existingIdx >= 0) {
    const nextTemplates = store.templates.map((t, idx) =>
      idx === existingIdx ? template : t,
    );
    return {
      store: { ...store, templates: nextTemplates },
      template,
      updated: true,
    };
  }
  if (store.templates.length >= MAX_TEMPLATES) {
    return { store, template: null, updated: false };
  }
  const nextTemplates = [...store.templates, template];
  return {
    store: { ...store, templates: nextTemplates },
    template,
    updated: false,
  };
}

// Hub and Strategies edit a saved revision without adopting the sender's hash.
function editStoredTradeLayout<T>(
  storage: Pick<Storage, "getItem" | "setItem">,
  edit: (
    current: TradeWorkspaceStore,
  ) => { store: TradeWorkspaceStore; result: T } | null,
): T | null {
  try {
    const read = () => storage.getItem(TRADE_WORKSPACES_STORAGE_KEY);
    const base = read();
    if (base !== null) {
      const stored = JSON.parse(base);
      if (stored?.version !== 2 || !stored.workspaces?.length) return null;
    }
    const current = parseTradeWorkspaceStore(
      base,
      base === null ? storage.getItem(TRADE_STORAGE_KEY) : null,
    );
    const next = edit(current);
    return next &&
      commitLayout(
        read,
        (value) => saveTradeWorkspaceStore(value, storage),
        base,
        next.store,
      ) === "saved"
      ? next.result
      : null;
  } catch {
    return null;
  }
}

export function installHubDeskBlueprintTemplate(
  pkg: { id: string; deployedId?: string; name: string; payload: string },
  storage: Pick<Storage, "getItem" | "setItem"> | null = typeof window !==
  "undefined"
    ? window.localStorage
    : null,
): TradeWorkspaceTemplate | null {
  if (!storage) return null;
  try {
    const raw = JSON.parse(pkg.payload);
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) return null;
    return editStoredTradeLayout(storage, (current) => {
      const { store, template } = upsertBlueprintWorkspaceTemplate(current, {
        id: pkg.deployedId ?? pkg.id,
        name: pkg.name,
        symbol: typeof raw.symbol === "string" ? raw.symbol : undefined,
        preset: typeof raw.preset === "string" ? raw.preset : undefined,
        panes: Array.isArray(raw.panes)
          ? raw.panes.filter((p: unknown) => typeof p === "string")
          : undefined,
      });
      if (!template) return null;
      return { store, result: template };
    });
  } catch {
    return null;
  }
}

export function exportWorkspaceStoreJson(store: TradeWorkspaceStore): string {
  return JSON.stringify(store, null, 2);
}

export function importWorkspaceStoreJson(
  raw: string,
  fallbackStore: TradeWorkspaceStore,
): { ok: true; store: TradeWorkspaceStore } | { ok: false; error: string } {
  try {
    const parsed = JSON.parse(raw) as Partial<TradeWorkspaceStore>;
    if (
      !parsed ||
      parsed.version !== 2 ||
      !Array.isArray(parsed.workspaces) ||
      parsed.workspaces.length === 0
    ) {
      return { ok: false, error: "Invalid workspace backup file" };
    }
    const next = parseTradeWorkspaceStore(raw);
    if (next.workspaces.length === 0) {
      return { ok: false, error: "Backup contains no valid workspaces" };
    }
    return {
      ok: true,
      store: {
        ...next,
        templates:
          next.templates.length > 0 ? next.templates : fallbackStore.templates,
      },
    };
  } catch {
    return { ok: false, error: "Invalid JSON backup file" };
  }
}

export function pruneDeletedTradeWorkspaceScripts(
  validScriptIds: ReadonlySet<string>,
  storage?: Pick<Storage, "getItem" | "setItem"> | null,
): boolean {
  if (validScriptIds.size === 0) return false;
  const target =
    storage ?? (typeof window !== "undefined" ? window.localStorage : null);
  if (!target) return false;
  return (
    editStoredTradeLayout(target, (store) => {
      let changed = false;
      const nextWorkspaces = store.workspaces.map((ws) => {
        let wsChanged = false;
        const nextTiles = ws.config.tiles.map((tile) => {
          const nextScriptId =
            tile.scriptId && !validScriptIds.has(tile.scriptId)
              ? undefined
              : tile.scriptId;
          const nextIndicators = tile.indicators?.filter((ind) =>
            validScriptIds.has(ind.scriptId),
          );
          const scriptRemoved = nextScriptId !== tile.scriptId;
          const indicatorsRemoved =
            nextIndicators && tile.indicators
              ? nextIndicators.length !== tile.indicators.length
              : false;
          if (!scriptRemoved && !indicatorsRemoved) return tile;
          wsChanged = true;
          return {
            ...tile,
            scriptId: nextScriptId,
            indicators: nextIndicators,
          };
        });
        if (!wsChanged) return ws;
        changed = true;
        return {
          ...ws,
          config: {
            ...ws.config,
            tiles: nextTiles,
          },
        };
      });
      return changed
        ? { store: { ...store, workspaces: nextWorkspaces }, result: true }
        : null;
    }) ?? false
  );
}
