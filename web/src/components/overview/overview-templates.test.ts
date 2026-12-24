import { describe, expect, it, beforeEach } from "vitest";
import { gridPanesOverlap } from "../terminal/terminal-grid-math";
import {
  addOverviewPane,
  addOverviewPaneTab,
  buildOverviewTemplatePanes,
  getOverviewCatalogEntry,
  getOverviewPaneTabs,
  isOverviewMineBridgeKind,
  isOverviewTradeBridgeKind,
  loadOverviewWorkspaceState,
  moveOverviewPane,
  OVERVIEW_PANE_CATALOG,
  OVERVIEW_STORAGE_KEY,
  OVERVIEW_TEMPLATES,
  overviewHasAnyKind,
  removeOverviewPane,
  removeOverviewPaneTab,
  resizeOverviewPane,
  resolveOverviewActiveTab,
  sanitizeOverviewPanes,
  saveOverviewWorkspaceState,
  selectOverviewPaneTab,
  toTradeNewsBridgeKind,
} from "./overview-templates";

describe("Composable Home (#overview) terminal templates & grid", () => {
  const memStore = new Map<string, string>();
  const mockStorage: Storage = {
    get length() {
      return memStore.size;
    },
    clear: () => memStore.clear(),
    getItem: (k: string) => memStore.get(k) ?? null,
    key: (idx: number) => Array.from(memStore.keys())[idx] ?? null,
    removeItem: (k: string) => {
      memStore.delete(k);
    },
    setItem: (k: string, v: string) => {
      memStore.set(k, String(v));
    },
  };

  beforeEach(() => {
    memStore.clear();
    Object.defineProperty(globalThis, "localStorage", {
      value: mockStorage,
      configurable: true,
      writable: true,
    });
  });

  it("ships 4 non-overlapping built-in templates within the 24-col grid", () => {
    expect(OVERVIEW_TEMPLATES.map((t) => t.id)).toEqual([
      "overview",
      "trader_news",
      "miner_markets",
      "custom",
    ]);
    for (const tpl of OVERVIEW_TEMPLATES) {
      const panes = buildOverviewTemplatePanes(tpl.id);
      expect(panes.length).toBeGreaterThanOrEqual(4);
      for (let i = 0; i < panes.length; i++) {
        const a = panes[i];
        expect(a.x).toBeGreaterThanOrEqual(0);
        expect(a.y).toBeGreaterThanOrEqual(0);
        expect(a.x + a.w).toBeLessThanOrEqual(24);
        for (let j = i + 1; j < panes.length; j++) {
          expect(gridPanesOverlap(a, panes[j])).toBe(false);
        }
      }
    }
  });

  it("keeps the default Overview template free of heavy lazy bridges and exposes #mine panes in Miner + Markets", () => {
    const def = buildOverviewTemplatePanes("overview");
    expect(overviewHasAnyKind(def, isOverviewMineBridgeKind)).toBe(false);
    expect(overviewHasAnyKind(def, isOverviewTradeBridgeKind)).toBe(false);
    expect(
      overviewHasAnyKind(def, (k) => toTradeNewsBridgeKind(k) !== null),
    ).toBe(false);
    expect(def.map((p) => p.kind)).toEqual([
      "wallets",
      "mining",
      "trading",
      "tasks",
      "news",
    ]);

    const minerMarkets = buildOverviewTemplatePanes("miner_markets");
    expect(overviewHasAnyKind(minerMarkets, isOverviewMineBridgeKind)).toBe(
      true,
    );
    expect(minerMarkets.map((p) => p.kind)).toContain("mine_chart");
    expect(minerMarkets.map((p) => p.kind)).toContain("mine_composer");
    expect(minerMarkets.map((p) => p.kind)).toContain("mine_depth");
  });

  it("adds, swaps, resizes, and removes panes without overlap", () => {
    let panes = buildOverviewTemplatePanes("overview");
    panes = addOverviewPane(panes, "trade_chart");
    expect(panes).toHaveLength(6);
    expect(overviewHasAnyKind(panes, isOverviewTradeBridgeKind)).toBe(true);

    const swapped = moveOverviewPane(
      panes,
      panes[0].instanceId,
      panes[3].x,
      panes[3].y,
      panes[3].instanceId,
    );
    expect(swapped[0].x).toBe(panes[3].x);
    expect(swapped[3].x).toBe(panes[0].x);

    const resized = resizeOverviewPane(
      buildOverviewTemplatePanes("overview"),
      "overview-wallets-1",
      15,
      9,
    );
    for (let i = 0; i < resized.length; i++) {
      for (let j = i + 1; j < resized.length; j++) {
        expect(gridPanesOverlap(resized[i], resized[j])).toBe(false);
      }
    }

    const removed = removeOverviewPane(
      panes,
      panes[panes.length - 1].instanceId,
    );
    expect(removed).toHaveLength(5);

    // Never removes the final remaining pane
    const single = [panes[0]];
    expect(removeOverviewPane(single, single[0].instanceId)).toHaveLength(1);
  });

  it("supports manual tab stacking, tab switching, nested bridge detection, and tab closing", () => {
    let panes = buildOverviewTemplatePanes("overview");
    const targetId = panes[0].instanceId;

    panes = addOverviewPaneTab(panes, targetId, "trade_ticket");
    const stacked = panes.find((p) => p.instanceId === targetId)!;
    const tabs = getOverviewPaneTabs(stacked);
    expect(tabs).toHaveLength(2);
    expect(resolveOverviewActiveTab(stacked).kind).toBe("trade_ticket");
    expect(overviewHasAnyKind(panes, isOverviewTradeBridgeKind)).toBe(true);

    panes = selectOverviewPaneTab(panes, targetId, tabs[0].id);
    expect(
      resolveOverviewActiveTab(panes.find((p) => p.instanceId === targetId)!)
        .kind,
    ).toBe("wallets");
    // Still detects the stacked trade_ticket tab so bridge stays mounted
    expect(overviewHasAnyKind(panes, isOverviewTradeBridgeKind)).toBe(true);

    panes = removeOverviewPaneTab(panes, targetId, tabs[1].id);
    const unwrapped = panes.find((p) => p.instanceId === targetId)!;
    expect(unwrapped.tabs).toBeUndefined();
    expect(unwrapped.kind).toBe("wallets");
    expect(overviewHasAnyKind(panes, isOverviewTradeBridgeKind)).toBe(false);
  });

  it("persists workspace templates cleanly and falls back safely on corrupt storage", () => {
    mockStorage.setItem(OVERVIEW_STORAGE_KEY, "{not-valid-json");
    const fallback = loadOverviewWorkspaceState();
    expect(fallback.activeTemplateId).toBe("overview");
    expect(fallback.panesByTemplate.overview).toHaveLength(5);

    const customPanes = addOverviewPane(
      buildOverviewTemplatePanes("trader_news"),
      "news_pulse",
    );
    saveOverviewWorkspaceState({
      activeTemplateId: "trader_news",
      panesByTemplate: {
        overview: buildOverviewTemplatePanes("overview"),
        trader_news: customPanes,
      },
      customTemplates: [
        {
          id: "my-home-1",
          name: "Morning Desk",
          createdAt: 1700000000000,
          panes: customPanes,
        },
      ],
    });

    const loaded = loadOverviewWorkspaceState();
    expect(loaded.activeTemplateId).toBe("trader_news");
    expect(loaded.panesByTemplate.trader_news).toHaveLength(6);
    expect(loaded.customTemplates).toHaveLength(1);
    expect(loaded.customTemplates[0].name).toBe("Morning Desk");
  });

  it("sanitizes invalid kinds and covers every catalog entry", () => {
    for (const entry of OVERVIEW_PANE_CATALOG) {
      expect(getOverviewCatalogEntry(entry.kind).kind).toBe(entry.kind);
    }
    const cleaned = sanitizeOverviewPanes([
      { kind: "unknown_kind", x: 0, y: 0 },
    ]);
    expect(cleaned).toHaveLength(5);
  });

  it("auto-upgrades uncustomized legacy Miner + Markets layouts to live #mine panes while preserving customized ones", () => {
    mockStorage.setItem(
      OVERVIEW_STORAGE_KEY,
      JSON.stringify({
        activeTemplateId: "miner_markets",
        panesByTemplate: {
          miner_markets: [
            {
              instanceId: "miner_markets-mining-1",
              kind: "mining",
              x: 0,
              y: 0,
              w: 12,
              h: 12,
            },
            {
              instanceId: "miner_markets-wallets-2",
              kind: "wallets",
              x: 12,
              y: 0,
              w: 12,
              h: 12,
            },
          ],
        },
        customTemplates: [],
      }),
    );
    const upgraded = loadOverviewWorkspaceState();
    expect(upgraded.panesByTemplate.miner_markets.map((p) => p.kind)).toContain(
      "mine_chart",
    );
    expect(upgraded.panesByTemplate.miner_markets.map((p) => p.kind)).toContain(
      "mine_depth",
    );

    mockStorage.setItem(
      OVERVIEW_STORAGE_KEY,
      JSON.stringify({
        activeTemplateId: "miner_markets",
        panesByTemplate: {
          miner_markets: [
            {
              instanceId: "ov-custom-user-1",
              kind: "wallets",
              x: 0,
              y: 0,
              w: 24,
              h: 24,
            },
          ],
        },
        customTemplates: [],
      }),
    );
    const preserved = loadOverviewWorkspaceState();
    expect(preserved.panesByTemplate.miner_markets).toHaveLength(1);
    expect(preserved.panesByTemplate.miner_markets[0].instanceId).toBe(
      "ov-custom-user-1",
    );
  });
});

it("shares a versioned read-only wire across Trade and Overview", async () => {
  const { getTradePaneCatalogEntry } =
    await import("../trade/trade-terminal-templates");
  const overview = getOverviewCatalogEntry("news_wire");
  const trade = getTradePaneCatalogEntry("news_wire");
  expect(overview).toMatchObject({
    contract: {
      id: "news_wire",
      version: 1,
      hosts: ["overview", "trade"],
      capabilities: ["read"],
      lifetime: "visible",
    },
  });
  expect(overview?.contract).toBe(trade?.contract);
});

it("coalesces simultaneous visible wire reads and releases the result per connection", async () => {
  const { readWire } = await import("../terminal/pane-registry");
  let requests = 0;
  const core = {
    request: async <T>() => {
      requests++;
      return { events: [] } as T;
    },
  };
  const first = readWire(core, new AbortController().signal);
  expect(readWire(core, new AbortController().signal)).toBe(first);
  await readWire({ ...core }, new AbortController().signal);
  await first;
  await readWire(core, new AbortController().signal);
  expect(requests).toBe(3);
});

it("cancels only the last wire reader and isolates replacement reads", async () => {
  const { readWire } = await import("../terminal/pane-registry");
  const signals: (AbortSignal | undefined)[] = [];
  const finish: (() => void)[] = [];
  const core = {
    request: <T>(
      _: string,
      _method?: string,
      _body?: unknown,
      signal?: AbortSignal,
    ) => {
      signals.push(signal);
      return new Promise<T>((resolve) =>
        finish.push(() => resolve({ events: [] } as T)),
      );
    },
  };
  const overview = new AbortController(),
    trade = new AbortController();
  const first = readWire(core, overview.signal);
  expect(readWire(core, trade.signal)).toBe(first);
  overview.abort();
  expect(signals[0]?.aborted).toBe(false);
  trade.abort();
  expect(signals[0]?.aborted).toBe(true);
  const next = readWire(core, new AbortController().signal);
  expect(next).not.toBe(first);
  finish[0]();
  await first;
  expect(readWire(core, new AbortController().signal)).toBe(next);
  finish[1]();
  await next;
  expect(signals).toHaveLength(2);
});

it("forwards display cancellation to map, pulse and prediction requests", async () => {
  const { fetchIntelMap, fetchIntelPulse, fetchPredictions } =
    await import("../../news");
  const signals: (AbortSignal | undefined)[] = [];
  const core = {
    request: async <T>(
      _: string,
      _method?: string,
      _body?: unknown,
      signal?: AbortSignal,
    ) => {
      signals.push(signal);
      return {} as T;
    },
  };
  const { signal } = new AbortController();
  await Promise.all([
    fetchIntelMap(core, {}, signal),
    fetchIntelPulse(core, {}, signal),
    fetchPredictions(core, {}, signal),
  ]);
  expect(signals).toEqual([signal, signal, signal]);
});
