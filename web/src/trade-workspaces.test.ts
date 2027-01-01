import { describe, expect, it, vi } from "vitest";
import {
  stopNotice,
  createTradeBot,
  getTradeAccounts,
  selectedTradeAccount,
  submitTradeOrder,
  type TradeAccountOption,
  type TradeOrderRequest,
} from "./trade-engine";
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
    expect(updated.template?.name).toBe("Solana Sniper v2");
    expect(updated.template?.config.terminalTemplate).toBe("compact");
    expect(updated.template?.config.showWatchlist).toBe(false);
    expect(updated.template?.config.showOrderflow).toBe(false);
  });
});

describe("execution account selection after refresh", () => {
  const paper: TradeAccountOption = {
    id: "paper",
    label: "Paper",
    kind: "paper",
    executionMode: "paper",
  };
  const live: TradeAccountOption = {
    id: "venue:one",
    label: "One",
    kind: "exchange",
    venue: "hyperliquid",
    executionMode: "live",
  };
  it("distinguishes a complete Paper list from interrupted discovery", async () => {
    const request = vi
      .fn()
      .mockResolvedValueOnce({ accounts: [paper] })
      .mockResolvedValueOnce({ accounts: [paper, live], incomplete: true })
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce({ accounts: [] })
      .mockResolvedValueOnce({ accounts: [paper, live, live] })
      .mockResolvedValueOnce({ accounts: [paper, { ...live, id: 7 }] })
      .mockResolvedValueOnce({ accounts: [paper, { ...live, venue: {} }] });
    expect(await getTradeAccounts({ request })).toEqual({
      accounts: [paper],
      incomplete: false,
    });
    expect(await getTradeAccounts({ request })).toEqual({
      accounts: [paper, live],
      incomplete: true,
    });
    for (let i = 0; i < 5; i++) {
      expect(await getTradeAccounts({ request })).toEqual({
        accounts: [paper],
        incomplete: true,
      });
    }
  });
  it("keeps only exact eligible matches without replacing missing selections", () => {
    const options = [paper, live];
    expect(selectedTradeAccount(options, "paper", "solana")).toBe(paper);
    expect(selectedTradeAccount(options, live.id, "hyperliquid")).toBe(live);
    expect(selectedTradeAccount(options, live.id, "lighter")).toBeUndefined();
    expect(
      selectedTradeAccount(options, "venue:gone", "hyperliquid"),
    ).toBeUndefined();
    expect(
      selectedTradeAccount([live], "paper", "hyperliquid"),
    ).toBeUndefined();
    expect(
      selectedTradeAccount(
        [{ ...live, id: "plugin:hyperliquid" }],
        "plugin:hyperliquid",
        "hyperliquid",
      ),
    ).toBeUndefined();
  });
  it("requires the reviewed bot account and mode before creation", async () => {
    const request = vi.fn().mockResolvedValue({ accounts: [live] });
    const req = {
      name: "Script",
      kind: "fasedscript" as const,
      scriptId: "test",
      accountId: live.id,
      executionMode: "paper" as const,
      venue: "hyperliquid",
      symbol: "BTC",
      interval: "1h",
      maxNotionalUsd: 10,
    };
    await expect(createTradeBot({ request }, req)).rejects.toThrow(/account/i);
    expect(request.mock.calls.some(([path]) => path === "trade/bots")).toBe(
      false,
    );
    const reviewed = { ...req, executionMode: "live" as const };
    await createTradeBot({ request }, reviewed);
    expect(request).toHaveBeenLastCalledWith("trade/bots", "POST", reviewed);
  });

  it("does not post a stale or mode-switched order after review", async () => {
    const request = vi.fn().mockResolvedValue({ accounts: [paper] });
    const req: TradeOrderRequest = {
      accountId: live.id,
      executionMode: "live",
      venue: "hyperliquid",
      symbol: "BTC",
      interval: "1h",
      strategy: "limit",
      mode: "manual",
      side: "buy",
      quantity: 1,
    };
    await expect(submitTradeOrder({ request }, req)).rejects.toThrow(
      /account/i,
    );
    await expect(
      submitTradeOrder({ request }, { ...req, executionMode: "paper" }),
    ).rejects.toThrow(/account/i);
    expect(request.mock.calls.some(([path]) => path === "trade/orders")).toBe(
      false,
    );
    request
      .mockResolvedValueOnce({ accounts: [live] })
      .mockResolvedValueOnce({ id: "accepted" });
    await expect(submitTradeOrder({ request }, req)).resolves.toEqual({
      id: "accepted",
    });
    const first = request.mock.calls.at(-1)?.[2].intentId;
    expect(first).toBeTruthy();
    request
      .mockResolvedValueOnce({ accounts: [live] })
      .mockResolvedValueOnce({ id: "accepted" });
    await submitTradeOrder({ request }, req);
    expect(request.mock.calls.at(-1)?.[2].intentId).toBe(first);
  });
});

vi.mock("./core", () => ({ useCore: () => ({ mode: "offline" }) }));
vi.mock("./ui-preferences", () => ({
  useUI: () => ({ t: (key: string) => key }),
}));
it("renders the missing ID and disables both sides of the shared Trade and News ticket", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  const { OrderExecutionWidget } =
    await import("./components/trade/OrderExecutionWidget");
  const render = (selectedAccountId: string) =>
    renderToStaticMarkup(
      createElement(OrderExecutionWidget, {
        venue: "hyperliquid",
        symbol: "BTC",
        interval: "1h",
        trade: null,
        accounts: [
          {
            id: "paper",
            label: "Paper",
            kind: "paper",
            executionMode: "paper",
          },
        ],
        selectedAccountId,
        onSubmitTrade: vi.fn(),
      }),
    );
  const html = render("venue:removed");
  expect(render("paper")).toContain("paper-model");
  expect(html).not.toContain("paper-model");
  expect(html).toContain("Unavailable · venue:removed");
  for (const side of ["buy", "sell"]) {
    const disabled = new RegExp(
      'data-testid="trade-submit-' + side + '-btn"[^>]*disabled',
    );
    expect(html).toMatch(disabled);
    expect(render("paper")).not.toMatch(disabled);
  }
});

it("keeps an unavailable strategy account visible when reopening a saved task", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  const { TaskComposerModal } = await import("./pages/TaskComposerModal");
  const html = renderToStaticMarkup(
    createElement(TaskComposerModal, {
      libraries: null,
      onClose: vi.fn(),
      onCreateTask: vi.fn(),
      onCreateWorkflow: vi.fn(),
      initialTask: {
        id: "task",
        name: "Grid",
        goalDomain: "trading",
        goalObjective: "",
        scheduleKind: "interval",
        scheduleSpec: { intervalSec: 60 },
        execMode: "standalone",
        approvalPolicy: "semi_auto",
        executionBinding: { accountId: "venue:removed", venue: "hyperliquid" },
        attachments: {},
        constraints: {},
        status: "active",
        createdVia: "ui",
        policyHash: "",
        runCount: 0,
        errorCount: 0,
        createdAt: 1,
        updatedAt: 1,
      },
    }),
  );
  expect(html).toContain("Unavailable · venue:removed");
});

it("selects only the bound daily loss counter", async () => {
  const { dailyRiskUsage } = await import("./trade-engine");
  const p = {
    dailyLossUsd: 11,
    simulation: {
      paper: { dailyLossUsd: 1 },
      hyperliquidTestnet: { dailyLossUsd: 2 },
      lighterTestnet: { dailyLossUsd: 0.01, carryE8: -130000 },
      solanaDevnet: { dailyLossUsd: 4 },
    },
  };
  expect(dailyRiskUsage(p, "paper", "lighter", "")).toBe(1);
  expect(dailyRiskUsage(p, "live", "lighter", "testnet")).toBe(0.0087);
  expect(dailyRiskUsage(p, "live", "hyperliquid", "testnet")).toBe(2);
  for (const state of ["pending", "failed"] as const) {
    expect(
      dailyRiskUsage(p, "live", "hyperliquid", "testnet", state),
    ).toBeUndefined();
    expect(
      dailyRiskUsage(p, "live", "lighter", "testnet", state),
    ).toBeUndefined();
    expect(dailyRiskUsage(p, "paper", "hyperliquid", "testnet", state)).toBe(1);
  }
  expect(dailyRiskUsage(p, "live", "solana", "devnet")).toBe(4);
  expect(dailyRiskUsage(p, "live", "lighter", "mainnet")).toBe(11);
  expect(dailyRiskUsage(p, "live", "lighter", "")).toBeUndefined();
});

describe("workspace ownership", () => {
  it("keeps the Trade layout and active account out of sending workspaces", async () => {
    const news = (await import("./pages/news/useNewsActions.tsx?raw")).default;
    const shell = (await import("./components/ShellWalletSummary.tsx?raw"))
      .default;
    const handoffs = (await import("./pages/trade/useTradeHandoffs.ts?raw"))
      .default;
    expect.soft(handoffs).not.toMatch(/setSelectedAccountId|selectAccount\(/);
    expect.soft(news).not.toMatch(/setItem\(TRADE_STORAGE_KEY/);
    expect.soft(shell).not.toMatch(/setItem\(\s*SELECTED_ACCOUNT_STORAGE_KEY/);
  });
  it("never accepts an arbitrary news ticket side, venue or control character", async () => {
    const { consumeTradeNewsHandoff, setTradeNewsHandoff } =
      await import("./news");
    const storage = new Map<string, string>();
    vi.stubGlobal("sessionStorage", {
      getItem: (k: string) => storage.get(k),
      setItem: (k: string, v: string) => storage.set(k, v),
      removeItem: (k: string) => storage.delete(k),
    });
    try {
      for (const payload of [
        { symbol: "BTC", side: "execute" },
        { symbol: "BTC", venue: "arbitrary" },
        { symbol: "BTC\nETH" },
        { symbol: "BTC\n" },
      ]) {
        setTradeNewsHandoff(
          payload as Parameters<typeof setTradeNewsHandoff>[0],
        );
        expect.soft(consumeTradeNewsHandoff()).toBeNull();
      }
      for (const venue of ["hyperliquid_testnet", "lighter_testnet"]) {
        setTradeNewsHandoff({ symbol: "BTC", venue });
        expect.soft(consumeTradeNewsHandoff()?.venue).toBe(venue);
      }
      setTradeNewsHandoff({ symbol: "BTC", venue: "binance", side: "buy" });
      expect
        .soft(consumeTradeNewsHandoff())
        .toMatchObject({ venue: "binance", side: undefined });
      setTradeNewsHandoff({ symbol: "BTC", venue: "hyperliquid", side: "buy" });
      expect(consumeTradeNewsHandoff()?.symbol).toBe("BTC");
      expect(consumeTradeNewsHandoff()).toBeNull();
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

it("resolves old routes and keeps settings separate from workspace navigation", async () => {
  const { workspaceRoute, settingsTabFromHash } =
    await import("./workspace-route");
  for (const [hash, route] of Object.entries({
    "#dashboard": "overview",
    "#charts?ws=abc": "trade",
    "#agents/news": "news",
    "#agents/tasks": "tasks",
    "#agents/chat": "chat",
    "#wallets": "wallets/overview",
    "#data/custom": "data/storage",
    "#unknown": "overview",
  }))
    expect(workspaceRoute(hash)).toBe(route);
  expect(settingsTabFromHash("#settings/connection")).toBe("security");
  expect(settingsTabFromHash("#wallets/security")).toBe("security");
  expect(settingsTabFromHash("wallets/permissions")).toBe("permissions");
  expect(settingsTabFromHash("#trade")).toBeNull();
});
it("does not overwrite a competing layout or report a failed save as persisted", async () => {
  const { commitLayout } = await import("./workspace-layout-storage");
  let raw: string | null = null;
  const save = vi.fn((value: { id: number }) => {
    raw = JSON.stringify(value);
  });
  const read = () => raw;
  expect(commitLayout(read, save, null, { id: 1 })).toBe("saved");
  expect(commitLayout(read, save, null, { id: 2 })).toBe("conflict");
  expect(save).toHaveBeenCalledTimes(1);
  expect(commitLayout(read, () => {}, raw, { id: 3 })).toBe("unavailable");
});

it("refuses failed blueprint saves and preserves a full template library", () => {
  const pkg = { id: "new", name: "New", payload: "{}" };
  const storage = makeMemoryStorage();
  expect(
    installHubDeskBlueprintTemplate(pkg, { ...storage, setItem: () => {} }),
  ).toBeNull();
  const store = defaultTradeWorkspaceStore();
  store.templates = Array.from({ length: 24 }, (_, i) => ({
    id: "local-" + i,
    name: "Desk " + i,
    createdAt: new Date().toISOString(),
    config: defaultTradeWorkspaceConfig(),
  }));
  const raw = JSON.stringify(store);
  storage.setItem(TRADE_WORKSPACES_STORAGE_KEY, raw);
  expect(installHubDeskBlueprintTemplate(pkg, storage)).toBeNull();
  expect(storage.getItem(TRADE_WORKSPACES_STORAGE_KEY)).toBe(raw);
});

it("round-trips distinct full-length Hub IDs and updates only the matching blueprint", () => {
  const storage = makeMemoryStorage();
  const prefix = "x".repeat(56);
  const install = (id: string, name: string) =>
    installHubDeskBlueprintTemplate(
      { id, name, payload: '{"preset":"minimal_laptop"}' },
      storage,
    );
  const saved = () => loadTradeWorkspaceStore(storage).templates;
  const a = install(prefix + "-alpha01", "Alpha");
  const b = install(prefix + "-alpha02", "Beta");
  expect(a?.id).not.toBe(b?.id);
  expect(saved().map((t) => t.id)).toEqual([a?.id, b?.id]);
  expect(install(prefix + "-alpha01", "Alpha revised")?.id).toBe(a?.id);
  expect(saved().map((t) => t.name)).toEqual(["Alpha revised", "Beta"]);
});

it("preserves a previously truncated template and distinguishes valid trailing hyphens", () => {
  const storage = makeMemoryStorage();
  const prefix = "a".repeat(56);
  const store = defaultTradeWorkspaceStore();
  store.templates.push({
    id: "hub-bp-" + prefix,
    name: "Legacy",
    createdAt: new Date().toISOString(),
    config: defaultTradeWorkspaceConfig(),
  });
  storage.setItem(TRADE_WORKSPACES_STORAGE_KEY, JSON.stringify(store));
  for (const id of [prefix, prefix + "-new", "desk", "desk-"]) {
    expect(
      installHubDeskBlueprintTemplate({ id, name: id, payload: "{}" }, storage),
    ).not.toBeNull();
  }
  expect(loadTradeWorkspaceStore(storage).templates.map((t) => t.name)).toEqual(
    ["Legacy", prefix.slice(0, 48), prefix.slice(0, 48), "desk", "desk-"],
  );
});

it("keeps a copied Hub blueprint separate from its catalog original", () => {
  const storage = makeMemoryStorage();
  const pkg = { id: "hub-daily", name: "Daily", payload: '{"symbol":"BTC"}' };
  const original = installHubDeskBlueprintTemplate(pkg, storage);
  const copy = {
    ...pkg,
    deployedId: "hub-daily-copy",
    payload: '{"symbol":"ETH"}',
  };
  const installed = installHubDeskBlueprintTemplate(copy, storage);
  expect(installed?.id).not.toBe(original?.id);
  expect(
    loadTradeWorkspaceStore(storage).templates.map(
      (t) => t.config.tiles[0].symbol,
    ),
  ).toEqual(["BTC", "ETH"]);
});

describe("3.10 workspace boundaries", () => {
  it("does not overwrite a competing save or report failed script cleanup as saved", () => {
    const store = defaultTradeWorkspaceStore();
    getActiveWorkspace(store).config.tiles[0].scriptId = "missing";
    const storage = makeMemoryStorage();
    saveTradeWorkspaceStore(store, storage);
    const ids = new Set(["kept"]);
    expect
      .soft(
        pruneDeletedTradeWorkspaceScripts(ids, { ...storage, setItem() {} }),
      )
      .toBe(false);
    const newer = JSON.stringify(
      renameTradeWorkspace(store, store.activeWorkspaceId, "Other window"),
    );
    const get = storage.getItem;
    storage.getItem = (key) => {
      const snapshot = get(key);
      if (key === TRADE_WORKSPACES_STORAGE_KEY) storage.raw.set(key, newer);
      return snapshot;
    };
    expect.soft(pruneDeletedTradeWorkspaceScripts(ids, storage)).toBe(false);
    expect(get(TRADE_WORKSPACES_STORAGE_KEY) === newer).toBe(true);
  });
  it("accepts chart focus once and refuses malformed focus or authority fields", async () => {
    const { consumeTradeChartHandoff, TRADE_CHART_HANDOFF_KEY: key } =
      await import("./quantlab-desk");
    const storage = makeMemoryStorage();
    const input = {
      kind: "focus_chart",
      symbol: "BTC",
      venue: "hyperliquid",
      interval: "1h",
    };
    const take = () =>
      consumeTradeChartHandoff({
        ...storage,
        removeItem: (k) => storage.raw.delete(k),
      });
    storage.setItem(
      key,
      JSON.stringify({ ...input, accountId: "other", submit: true }),
    );
    expect(take()).toEqual(input);
    expect(take()).toBeNull();
    for (const symbol of ["", "ETH\nUSD", 123]) {
      storage.setItem(key, JSON.stringify({ ...input, symbol }));
      expect(take()).toBeNull();
      expect(storage.raw.has(key)).toBe(false);
    }
  });
  it("keeps focus production, pane effects and chart configuration out of host dispatch", async () => {
    const producers = [
      (await import("./components/AgentVisualBlock.tsx?raw")).default,
      (await import("./components/PriceAlertsManager.tsx?raw")).default,
    ];
    for (const source of producers)
      expect.soft(source.includes("fased.trade.focus.v1")).toBe(false);
    const bridge = (
      await import("./components/trade/TradeNewsBridgePane.tsx?raw")
    ).default;
    expect
      .soft(
        /useState|useEffect|listDeskJournal|listUniversalTasks|fetchIntelEvents/.test(
          bridge,
        ),
      )
      .toBe(false);
    const terminal = (
      await import("./components/news/NewsCommandTerminal.tsx?raw")
    ).default;
    expect
      .soft(
        /\[heatmapMode,|\[screenerTab,|\[calCompactView,|\[velocityView,/.test(
          terminal,
        ),
      )
      .toBe(false);
    const chart = (await import("./components/trade/FasedChartAdapter.tsx?raw"))
      .default;
    expect(chart).toContain('href="https://www.tradingview.com/"');
    expect
      .soft(chart.includes("function applyChartAppearanceOptions"))
      .toBe(false);
    const wallet = (
      await import("./components/wallets/VenueAccountsPanel.tsx?raw")
    ).default;
    expect
      .soft(wallet.includes("async function handleApproveAgent"))
      .toBe(false);
  });
});

it("3.10 keeps calendar, liquidity, badges and task layers in one drawing state writer", async () => {
  const chart = (await import("./components/trade/FasedChartAdapter.tsx?raw"))
    .default;
  const writes = [
    ...chart.matchAll(
      /drawingsOverlayRef\.current\?\.setState\(\{([\s\S]+?)\n\s*\}\);/g,
    ),
  ];
  expect(writes).toHaveLength(1);
  for (const layer of [
    "calendarEvents",
    "estimatedLiqMap",
    "closedTradeBadges",
    "taskOverlays",
    "planGridLadders",
    "planTwapOverlays",
    "draggingDrawingId",
  ])
    expect(writes[0][1]).toContain(layer);
});

import { tradeExecutionLabel } from "./trade-engine";
it("labels the selected ticket independently of other connected accounts", () => {
  expect(tradeExecutionLabel("paper", undefined)).toBe("Paper mode");
  expect(tradeExecutionLabel("venue:hl", "testnet")).toBe("Testnet");
  expect(tradeExecutionLabel("venue:hl", "mainnet")).toBe("Live execution");
  expect(tradeExecutionLabel("venue:stale", undefined)).toBe("Unavailable");
});

it("separates venue charges from spending approvals and Testnet", async () => {
  const { venueFeeBps } = await import("./wallets");
  const account = {
    network: "mainnet",
    accountType: "hyperliquid_api",
    builderFeeApproved: true,
    approvedBuilderFeeTenthsBps: 100,
    builderFeeRatePct: "0.03%",
    builderFeeTenthsBps: 15,
    builderAddress: "builder",
  } as import("./wallets").VenueAccountPublic;
  expect(venueFeeBps(account, false)).toBe(1.5);
  expect(venueFeeBps({ ...account, network: "testnet" }, false)).toBe(0);
  expect(venueFeeBps({ ...account, builderFeeApproved: false }, false)).toBe(0);
  const lighter = {
    ...account,
    accountType: "lighter_api" as const,
    integratorFeeApproved: true,
    integratorAccountIndex: 12,
    lighterUserTier: "plus",
    integratorTakerFee: 250,
    integratorMakerFee: 70,
  };
  expect(venueFeeBps(lighter, false)).toBe(2.5);
  expect(venueFeeBps(lighter, true)).toBe(0.7);
  expect(venueFeeBps({ ...lighter, lighterUserTier: "standard" }, true)).toBe(
    0,
  );
  expect(venueFeeBps({ ...lighter, network: "testnet" }, false)).toBe(0);
});

it("distinguishes an independent freeze from a completed cancellation", () => {
  const plan = {
    status: "cancelled",
    symbol: "BTC",
    stopOrderId: "22",
    simulated: false,
    filledQty: 0.5,
  } as import("./trade-engine").TradeOrderPlan;
  expect(stopNotice({ plans: [plan] })).toEqual([
    "BTC · 0.5 filled · Check protection at venue",
  ]);
  expect(stopNotice({ plans: [{ ...plan, simulated: true }] })).toEqual([]);
  const partial = { ...plan, childFills: { "7": 0.1 } };
  expect(stopNotice({ plans: [partial] })).toEqual([
    "BTC · 0.4 remaining · Check protection at venue",
  ]);
  expect(stopNotice(undefined)).toEqual([]);
  expect(stopNotice({ killSwitchActive: false })).toEqual([]);
  expect(
    stopNotice({
      killSwitchActive: true,
      signerFreeze: "independent",
      stop: { pending: [{ orderId: "private" }], inFlight: 2 },
    }),
  ).toEqual([
    "Trading stopped",
    "Signer frozen independently",
    "Pending cancellations: 1",
    "In flight: 2",
  ]);
  expect(
    stopNotice({ killSwitchActive: true, signerFreeze: "unavailable" }),
  ).toContain("Signer unavailable");
});

it("holds entry on either private venue until risk is reconciled", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  const { OrderExecutionWidget } =
    await import("./components/trade/OrderExecutionWidget");
  for (const venue of ["hyperliquid", "lighter"])
    for (const hlRiskSync of ["pending", "failed", "ready"] as const) {
      const html = renderToStaticMarkup(
        createElement(OrderExecutionWidget, {
          venue,
          symbol: "BTC",
          interval: "1h",
          selectedAccountId: "venue:one",
          accounts: [
            {
              id: "venue:one",
              venue,
              label: "One",
              kind: "exchange",
              executionMode: "live",
            },
          ],
          trade: {
            hlRiskSync,
            policy: { dailyLossUsd: 0 },
          } as import("./trade-engine").TradeSnapshot,
          onSubmitTrade: vi.fn(),
        }),
      );
      for (const side of ["buy", "sell"]) {
        const button = html.match(
          new RegExp('data-testid="trade-submit-' + side + '-btn"[^>]*'),
        )?.[0];
        expect(button).toBeDefined();
        expect(button?.includes("disabled")).toBe(hlRiskSync !== "ready");
      }
    }
});

it("sizes chart drafts only from current selected equity", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  const { useTradeSummary } = await import("./pages/trade/useTradeSummary");
  const { accountPaneProps } = await import("./pages/trade/TradePanes");
  const { computeRiskRewardPlan } =
    await import("./components/trade/drawing-tools");
  const live = {
    id: "test",
    venue: "lighter",
    balanceFetchedAt: Date.now(),
    accountValueUsd: 500,
  };
  function size(
    selectedAccountId: string,
    selectedVenueAccount?: typeof live,
    paper = 10000,
  ) {
    const session = {
      selectedAccountId,
      selectedVenueAccount,
      core: {},
      bots: [],
      venuePositions: [],
      venueOrders: [],
      trade: { plans: [], paperAccount: { equityUsd: paper } },
    } as unknown as Parameters<typeof useTradeSummary>[0];
    let quantity: number | undefined;
    function Read() {
      const tradeSummary = useTradeSummary(session, {} as never, {} as never);
      const pane = accountPaneProps({ session, tradeSummary } as Parameters<
        typeof accountPaneProps
      >[0]);
      quantity = computeRiskRewardPlan({
        side: "buy",
        entry: 100,
        stop: 95,
        target: 110,
        riskPct: 1,
        equityUsd: pane.accountEquityUsd,
      }).quantity;
      return null;
    }
    renderToStaticMarkup(createElement(Read));
    return quantity;
  }
  expect(size("venue:test", live)).toBe(1);
  expect(size("paper")).toBe(20);
  expect(size("venue:test", { ...live, accountValueUsd: 0 })).toBe(0);
  expect(
    size("venue:test", { ...live, balanceFetchedAt: Date.now() - 120001 }),
  ).toBe(0);
  expect(size("venue:test")).toBe(0);
  expect(size("venue:other", live)).toBe(0);
  expect(size("paper", undefined, 0)).toBe(0);
});

it("applies Lighter zero balances independently without refreshing or clearing positions", async () => {
  const React = (await import("react")).default;
  const { renderToStaticMarkup } = await import("react-dom/server");
  const effects: Array<() => unknown> = [];
  vi.doMock("react", () => ({
    ...React,
    default: React,
    useEffect: (fn: () => unknown) => effects.push(fn),
  }));
  const { usePrivateStreams } = await import("./pages/trade/usePrivateStreams");
  let emit!: (frame: unknown) => void;
  const a = {
    id: "test",
    accountType: "lighter_api",
    accountValueUsd: 75,
    withdrawableUsd: 30,
    balanceFetchedAt: 1798500551,
    openPositions: 1,
  };
  let accounts = [a, { ...a, id: "other" }];
  const setVenuePositions = vi.fn();
  function Read() {
    usePrivateStreams(
      {
        core: { mode: "ready" },
        selectedVenueAccount: a,
        hlDmsExpiresAtMs: 0,
        setHlDmsExpiresAtMs: vi.fn(),
        setVenueTwapStates: vi.fn(),
        setVenuePositions,
        streamClient: {
          subscribe: (_: string, fn: typeof emit) => {
            emit = fn;
            return () => {};
          },
        },
        setVenueAccounts: (
          update: (prev: typeof accounts) => typeof accounts,
        ) => {
          accounts = update(accounts);
        },
      } as never,
      {} as never,
      async () => {},
    );
    return null;
  }
  try {
    renderToStaticMarkup(React.createElement(Read));
  } finally {
    vi.doUnmock("react");
  }
  effects.forEach((fn) => fn());
  emit({ ts: 1798500550999, payload: { kind: "account", collateral: 500 } });
  expect(accounts[0]).toEqual(a);
  emit({ ts: 1798500551001, payload: { kind: "account", collateral: 0 } });
  expect(accounts[0]).toEqual({ ...a, accountValueUsd: 0 });
  emit({
    ts: 1798500551001,
    payload: { kind: "positions", available: 0, collateral: null },
  });
  expect(accounts[0]).toEqual({ ...a, accountValueUsd: 0, withdrawableUsd: 0 });
  emit({
    ts: 1798500550999,
    payload: { kind: "account", collateral: 75, available: 30 },
  });
  expect(accounts[0]).toEqual({ ...a, accountValueUsd: 0, withdrawableUsd: 0 });
  emit({ ts: 1798500551000, payload: { kind: "account", collateral: 75 } });
  expect(accounts[0].accountValueUsd).toBe(0);
  expect(setVenuePositions).not.toHaveBeenCalled();
  emit({
    ts: 1798500551002,
    payload: {
      kind: "account",
      collateral: 5,
      available: Number.NaN,
      positions: [],
    },
  });
  expect(accounts[0]).toEqual({
    ...a,
    accountValueUsd: 5,
    withdrawableUsd: 0,
    openPositions: 0,
  });
  expect(accounts[1]).toEqual({ ...a, id: "other" });
});

it("distinguishes unavailable venue funds from a verified zero on the ticket", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  const { OrderExecutionWidget } =
    await import("./components/trade/OrderExecutionWidget");
  for (const venue of ["hyperliquid", "lighter"]) {
    for (const state of ["missing", "stale", "failed", "zero"]) {
      const now = Date.now();
      const html = renderToStaticMarkup(
        createElement(OrderExecutionWidget, {
          venue,
          symbol: "BTC",
          interval: "1h",
          selectedAccountId: "venue:one",
          accounts: [
            {
              id: "venue:one",
              venue,
              label: "One",
              kind: "exchange",
              executionMode: "live",
            },
          ],
          selectedVenueAccount: {
            id: "one",
            venue,
            policy: {},
            accountValueUsd: 500,
            withdrawableUsd:
              state === "missing" ? undefined : state === "zero" ? 0 : 75,
            balanceFetchedAt: state === "stale" ? now - 200000 : now,
            lastTestedAt: now,
            lastConnectionOk: state !== "failed",
          } as import("./wallets").VenueAccountPublic,
          trade: {
            hlRiskSync: "ready",
            policy: { dailyLossUsd: 0 },
          } as import("./trade-engine").TradeSnapshot,
          onSubmitTrade: vi.fn(),
        }),
      );
      const available = html.match(
        /<span>(?:Perps available|Available)<\/span><strong class="mono">([^<]+)/,
      )?.[1];
      expect(available, venue + " " + state).toMatch(
        state === "zero" ? /^(?:0 USDC|\$0\.00)$/ : /^Unavailable$/,
      );
    }
  }
});

it("keeps a lost live submission pending across reload until a unique matching receipt", async () => {
  const data = new Map<string, string>();
  vi.stubGlobal("sessionStorage", {
    getItem: (k: string) => data.get(k) ?? null,
    setItem: (k: string, v: string) => data.set(k, v),
    removeItem: (k: string) => data.delete(k),
  });
  try {
    const account = {
      id: "venue:private",
      venue: "lighter",
      executionMode: "live",
    };
    const ticket = {
      accountId: account.id,
      venue: "lighter",
      symbol: "BTC",
      executionMode: "live",
      side: "buy",
      quantity: 1,
      strategy: "limit",
      entryPrice: 100,
      stopPrice: 95,
      timeInForce: "Gtc",
    } as const;
    const request = vi
      .fn()
      .mockResolvedValueOnce({ accounts: [account] })
      .mockRejectedValueOnce(new TypeError("Failed to fetch"));
    const core = { request, instanceId: "original" };
    const engine = await import("./trade-engine");
    await expect(engine.submitTradeOrder(core, ticket)).rejects.toThrow(
      "Pending verification",
    );
    const intentId = request.mock.calls[1][2].intentId;
    expect(JSON.stringify([...data])).not.toMatch(/venue:private|BTC/);
    vi.resetModules();
    const reload = await import("./trade-engine");
    request.mockResolvedValueOnce({ accounts: [account] });
    await expect(
      reload.submitTradeOrder(core, { ...ticket, intentId }),
    ).rejects.toThrow("Pending verification");
    const receipt = {
      ...ticket,
      intentId,
      id: "p1",
      simulated: false,
      status: "filled",
      venueOrderId: "123",
    };
    async function pending(...plans: unknown[]) {
      request.mockResolvedValueOnce({ plans });
      return reload
        .stopNotice(await reload.getTradeState(core))
        .includes("Pending verification");
    }
    expect(await pending()).toBe(true);
    request.mockResolvedValueOnce({ plans: [receipt] });
    expect(
      reload.stopNotice(
        await reload.getTradeState({ ...core, instanceId: "another" }),
      ),
    ).not.toContain("Pending verification");
    expect(await pending()).toBe(true);
    const switching = { ...core, instanceId: "another" };
    request.mockResolvedValueOnce({ plans: [receipt] });
    const refresh = reload.getTradeState(switching);
    switching.instanceId = core.instanceId;
    await refresh;
    expect(data.size).toBe(1);
    expect(await pending()).toBe(true);
    for (const change of [
      { intentId: "different" },
      { simulated: true },
      { accountId: "venue:other" },
      { side: "sell" },
      { venueOrderId: "" },
      { vaultAddress: "other" },
      { status: "unknown" },
      { entryPrice: 101 },
      { stopPrice: 96 },
      { strategy: "market" },
      { timeInForce: "Ioc" },
      { takeProfitLegs: [{ price: 110, sizePct: 100 }] },
    ])
      expect(await pending({ ...receipt, ...change })).toBe(true);
    expect(await pending(receipt, receipt)).toBe(true);
    expect(await pending(receipt)).toBe(false);
    expect(await pending()).toBe(false);
    expect(
      request.mock.calls.filter(([path]) => path === "trade/orders"),
    ).toHaveLength(1);
  } finally {
    vi.unstubAllGlobals();
  }
});
