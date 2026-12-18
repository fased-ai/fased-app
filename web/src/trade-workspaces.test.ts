import { describe, expect, it } from "vitest";
import { defaultTradeWorkspaceConfig, TRADE_STORAGE_KEY } from "./market-data";
import {
  applyTemplateAsWorkspace,
  applyTemplateToActiveWorkspace,
  buildTradeWorkspaceConfigFromBlueprint,
  buildWorkspaceHash,
  createTradeWorkspace,
  defaultTradeWorkspaceStore,
  deleteTemplate,
  deleteTradeWorkspace,
  duplicateTradeWorkspace,
  exportWorkspaceStoreJson,
  getActiveWorkspace,
  importWorkspaceStoreJson,
  installHubDeskBlueprintTemplate,
  loadTradeWorkspaceStore,
  pruneDeletedTradeWorkspaceScripts,
  renameTradeWorkspace,
  resetActiveWorkspace,
  resetAllWorkspaces,
  resolveWorkspaceFromHash,
  saveTradeWorkspaceStore,
  saveWorkspaceAsTemplate,
  selectTradeWorkspace,
  toggleCompactTabs,
  TRADE_WORKSPACES_STORAGE_KEY,
  updateActiveWorkspaceConfig,
  upsertBlueprintWorkspaceTemplate,
  workspaceLabelSummary,
} from "./trade-workspaces";

function makeMemoryStorage(initial: Record<string, string> = {}) {
  const map = new Map<string, string>(Object.entries(initial));
  return {
    getItem(key: string) {
      return map.get(key) ?? null;
    },
    setItem(key: string, value: string) {
      map.set(key, value);
    },
    raw: map,
  };
}

describe("trade-workspaces", () => {
  it("migrates legacy single-workspace config on first load", () => {
    const legacy = defaultTradeWorkspaceConfig();
    legacy.tiles[0].symbol = "SOL";
    legacy.tiles[0].venue = "solana";
    const storage = makeMemoryStorage({
      [TRADE_STORAGE_KEY]: JSON.stringify(legacy),
    });

    const store = loadTradeWorkspaceStore(storage, "#trade");
    expect(store.version).toBe(2);
    expect(store.workspaces).toHaveLength(1);
    expect(store.workspaces[0].name).toBe("Workspace 1");
    expect(getActiveWorkspace(store).config.tiles[0].symbol).toBe("SOL");
  });

  it("deep-clones workspace config on duplicate without shared mutation", () => {
    let store = defaultTradeWorkspaceStore();
    const cfg = getActiveWorkspace(store).config;
    cfg.tiles[0].symbol = "ETH";
    cfg.drawingsBySymbol = {
      "hyperliquid:ETH": [
        {
          id: "d1",
          kind: "hline",
          p1: { time: 1000, price: 3000 },
        },
      ],
    };
    store = updateActiveWorkspaceConfig(store, cfg);
    store = duplicateTradeWorkspace(store);

    expect(store.workspaces).toHaveLength(2);
    const cloned = getActiveWorkspace(store);
    expect(cloned.name).toBe("Workspace 1 (Copy)");
    expect(cloned.config.tiles[0].symbol).toBe("ETH");

    // Mutate cloned config and verify original stays untouched
    const mutated = {
      ...cloned.config,
      tiles: cloned.config.tiles.map((t, i) =>
        i === 0 ? { ...t, symbol: "SOL" } : t,
      ),
    };
    store = updateActiveWorkspaceConfig(store, mutated);
    expect(store.workspaces[0].config.tiles[0].symbol).toBe("ETH");
    expect(store.workspaces[1].config.tiles[0].symbol).toBe("SOL");
  });

  it("supports create, rename, select, compactTabs, and delete safety", () => {
    let store = defaultTradeWorkspaceStore();
    store = createTradeWorkspace(store, "Scalp SOL");
    expect(store.workspaces).toHaveLength(2);
    expect(getActiveWorkspace(store).name).toBe("Scalp SOL");

    const scalpId = getActiveWorkspace(store).id;
    store = renameTradeWorkspace(store, scalpId, "Solana Scalp Desk");
    expect(getActiveWorkspace(store).name).toBe("Solana Scalp Desk");

    store = toggleCompactTabs(store);
    expect(store.compactTabs).toBe(true);

    store = selectTradeWorkspace(store, "ws-1");
    expect(store.activeWorkspaceId).toBe("ws-1");

    store = deleteTradeWorkspace(store, scalpId);
    expect(store.workspaces).toHaveLength(1);
    // Cannot delete last workspace
    store = deleteTradeWorkspace(store, "ws-1");
    expect(store.workspaces).toHaveLength(1);

    // resetAllWorkspaces collapses back to a single clean Workspace 1 while keeping saved templates
    store = saveWorkspaceAsTemplate(store, "Saved Layout");
    store = createTradeWorkspace(store, "Workspace 2");
    store = createTradeWorkspace(store, "Workspace 3");
    store = resetAllWorkspaces(store);
    expect(store.workspaces).toHaveLength(1);
    expect(store.workspaces[0].name).toBe("Workspace 1");
    expect(store.activeWorkspaceId).toBe("ws-1");
    expect(store.templates).toHaveLength(1);
  });

  it("saves templates, spawns new workspaces from templates, and deletes templates", () => {
    let store = defaultTradeWorkspaceStore();
    const cfg = getActiveWorkspace(store).config;
    cfg.layout = "1x2";
    cfg.tiles[0].symbol = "WEN";
    cfg.tiles[0].venue = "solana";
    store = updateActiveWorkspaceConfig(store, cfg);

    store = saveWorkspaceAsTemplate(store, "WEN Dual");
    expect(store.templates).toHaveLength(1);
    const tplId = store.templates[0].id;

    store = applyTemplateAsWorkspace(store, tplId);
    expect(store.workspaces).toHaveLength(2);
    expect(getActiveWorkspace(store).config.layout).toBe("1x2");
    expect(getActiveWorkspace(store).config.tiles[0].symbol).toBe("WEN");
    expect(workspaceLabelSummary(getActiveWorkspace(store).config)).toBe(
      "WEN +1",
    );

    store = deleteTemplate(store, tplId);
    expect(store.templates).toHaveLength(0);
  });

  it("resolves ?ws=<id> hash parameter and persists v2 + v1 keys", () => {
    let store = defaultTradeWorkspaceStore();
    store = createTradeWorkspace(store, "Tab 2");
    const tab2Id = getActiveWorkspace(store).id;
    const storage = makeMemoryStorage();
    saveTradeWorkspaceStore(store, storage);

    expect(storage.raw.has(TRADE_WORKSPACES_STORAGE_KEY)).toBe(true);
    expect(storage.raw.has(TRADE_STORAGE_KEY)).toBe(true);

    const hash = buildWorkspaceHash(tab2Id);
    expect(resolveWorkspaceFromHash(hash)).toBe(tab2Id);
    const loaded = loadTradeWorkspaceStore(storage, hash);
    expect(loaded.activeWorkspaceId).toBe(tab2Id);
  });

  it("exports and imports workspace backup JSON safely", () => {
    let store = defaultTradeWorkspaceStore();
    store = createTradeWorkspace(store, "Macro Desk");
    const json = exportWorkspaceStoreJson(store);
    const imported = importWorkspaceStoreJson(
      json,
      defaultTradeWorkspaceStore(),
    );
    expect(imported.ok).toBe(true);
    if (imported.ok) {
      expect(imported.store.workspaces).toHaveLength(2);
    }

    const bad = importWorkspaceStoreJson('{"version":1}', store);
    expect(bad.ok).toBe(false);
  });

  it("preserves freeform and serialized freeformLayout across save, load, and duplicate", () => {
    let store = defaultTradeWorkspaceStore();
    const cfg = getActiveWorkspace(store).config;
    const sampleLayout = {
      grid: {
        root: { type: "leaf", data: { id: "1", views: ["chart"] } },
        width: 1200,
        height: 700,
        orientation: "HORIZONTAL",
      },
      panels: {
        chart: { id: "chart", contentComponent: "chart", title: "Chart" },
      },
      activeGroup: "1",
    };
    store = updateActiveWorkspaceConfig(store, {
      ...cfg,
      freeform: true,
      freeformLayout: sampleLayout,
    });
    const storage = makeMemoryStorage();
    saveTradeWorkspaceStore(store, storage);

    const reloaded = loadTradeWorkspaceStore(storage);
    expect(getActiveWorkspace(reloaded).config.freeform).toBe(true);
    expect(getActiveWorkspace(reloaded).config.freeformLayout).toEqual(
      sampleLayout,
    );

    const dup = duplicateTradeWorkspace(reloaded);
    expect(getActiveWorkspace(dup).config.freeform).toBe(true);
    expect(getActiveWorkspace(dup).config.freeformLayout).toEqual(sampleLayout);
  });

  it("prunes deleted script IDs from saved workspace tiles", () => {
    let store = defaultTradeWorkspaceStore();
    const cfg = getActiveWorkspace(store).config;
    cfg.tiles[0].scriptId = "deleted-script";
    cfg.tiles[0].indicators = [
      { scriptId: "deleted-script", visible: true },
      { scriptId: "ema-rsi-trend", visible: true },
    ];
    store = updateActiveWorkspaceConfig(store, cfg);
    const storage = makeMemoryStorage();
    saveTradeWorkspaceStore(store, storage);

    const changed = pruneDeletedTradeWorkspaceScripts(
      new Set(["ema-rsi-trend"]),
      storage,
    );
    expect(changed).toBe(true);
    const reloaded = loadTradeWorkspaceStore(storage);
    const tile = getActiveWorkspace(reloaded).config.tiles[0];
    expect(tile.scriptId).toBeUndefined();
    expect(tile.indicators?.map((i) => i.scriptId)).toEqual(["ema-rsi-trend"]);
  });

  it("applies a saved custom template onto the active workspace without spawning a duplicate workspace", () => {
    let store = defaultTradeWorkspaceStore();
    const initialActiveId = store.activeWorkspaceId;
    const savedDockLayout = {
      grid: {
        root: { type: "branch", data: [{ id: "g1" }] },
        width: 1400,
        height: 800,
      },
      panels: { chart: { id: "chart" }, orderbook: { id: "orderbook" } },
      activeGroup: "g1",
    };
    const cfg = getActiveWorkspace(store).config;
    cfg.freeform = true;
    cfg.terminalTemplate = "scalper";
    cfg.freeformLayout = savedDockLayout;
    cfg.tiles[0].symbol = "SOL-USDC";
    store = updateActiveWorkspaceConfig(store, cfg);
    store = saveWorkspaceAsTemplate(store, "My Scalp");
    const tplId = store.templates[0].id;

    // Switch active workspace back to Compact + BTC-USDC
    const compactCfg = getActiveWorkspace(store).config;
    compactCfg.freeform = false;
    compactCfg.terminalTemplate = "compact";
    compactCfg.freeformLayout = undefined;
    compactCfg.tiles[0].symbol = "BTC-USDC";
    store = updateActiveWorkspaceConfig(store, compactCfg);

    // Apply saved custom template directly onto active workspace
    const applied = applyTemplateToActiveWorkspace(store, tplId);
    expect(applied.workspaces).toHaveLength(1);
    expect(applied.activeWorkspaceId).toBe(initialActiveId);
    const activeCfg = getActiveWorkspace(applied).config;
    expect(activeCfg.freeform).toBe(true);
    expect(activeCfg.terminalTemplate).toBe("scalper");
    expect(activeCfg.freeformLayout).toEqual(savedDockLayout);
    expect(activeCfg.tiles[0].symbol).toBe("SOL-USDC");

    // Verify returned config is deep-cloned (mutating doesn't alter stored template)
    activeCfg.tiles[0].symbol = "ETH-USDC";
    expect(applied.templates[0].config.tiles[0].symbol).toBe("SOL-USDC");
  });

  it("resets the active workspace back to default config while preserving its id and name", () => {
    let store = defaultTradeWorkspaceStore();
    store = renameTradeWorkspace(store, store.activeWorkspaceId, "Scalp Desk");
    const dirty = getActiveWorkspace(store).config;
    dirty.freeform = true;
    dirty.layout = "2x2";
    dirty.linkGroup = "blue";
    dirty.tiles[0].symbol = "SOL";
    store = updateActiveWorkspaceConfig(store, dirty);

    const reset = resetActiveWorkspace(store);
    const active = getActiveWorkspace(reset);
    expect(active.id).toBe(store.activeWorkspaceId);
    expect(active.name).toBe("Scalp Desk");
    const def = defaultTradeWorkspaceConfig();
    expect(active.config.layout).toBe(def.layout);
    expect(active.config.freeform).toBe(def.freeform);
    expect(active.config.linkGroup).toBe(def.linkGroup);
    expect(active.config.tiles[0].symbol).toBe(def.tiles[0].symbol);
  });

  it("hydrates Community Hub desk blueprints into Trade workspace templates idempotently", () => {
    const storage = makeMemoryStorage();

    // Multi-chart ultrawide blueprint
    const quadCfg = buildTradeWorkspaceConfigFromBlueprint({
      preset: "ultrawide_4chart",
      symbol: "BTC",
      panes: ["chart_btc", "chart_eth", "chart_sol", "chart_nvda"],
    });
    expect(quadCfg.layout).toBe("2x2");
    expect(quadCfg.terminalTemplate).toBe("multi_chart");
    expect(quadCfg.tiles.slice(0, 4).map((t) => t.symbol)).toEqual([
      "BTC",
      "ETH",
      "SOL",
      "xyz:NVDA",
    ]);

    // Solana sniper blueprint infers solana venue + concrete symbol
    const solTpl = installHubDeskBlueprintTemplate(
      {
        id: "fased-desk-solana-sniper",
        name: "Solana Memecoin & Token Sniper",
        payload: JSON.stringify({
          symbol: "SOL",
          preset: "solana_sniper",
          panes: [
            "chart_solana_token",
            "jupiter_swap_trigger",
            "solana_watchlist",
          ],
        }),
      },
      storage,
    );
    expect(solTpl).not.toBeNull();
    expect(solTpl?.id).toBe("hub-bp-fased-desk-solana-sniper");
    expect(solTpl?.config.tiles[0].venue).toBe("solana");
    expect(solTpl?.config.tiles[0].symbol).toBe("SOL");

    // Re-installing updates existing template in place without duplicating
    const reloaded = loadTradeWorkspaceStore(storage);
    expect(reloaded.templates).toHaveLength(1);
    const updated = upsertBlueprintWorkspaceTemplate(reloaded, {
      id: "fased-desk-solana-sniper",
      name: "Solana Sniper v2",
      symbol: "SOL",
      preset: "minimal_laptop",
      panes: ["chart_solana_token"],
    });
    expect(updated.updated).toBe(true);
    expect(updated.store.templates).toHaveLength(1);
    expect(updated.template.name).toBe("Solana Sniper v2");
    expect(updated.template.config.terminalTemplate).toBe("compact");
    expect(updated.template.config.showWatchlist).toBe(false);
    expect(updated.template.config.showOrderflow).toBe(false);
  });
});
