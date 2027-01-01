import { createHash } from "node:crypto";
import {
  gridPanesOverlap,
  TERMINAL_GRID_VIEWPORT_ROWS,
} from "./components/terminal/terminal-grid-math";
import { describe, expect, it, vi } from "vitest";
import {
  activateIntelPacks,
  baseTickerFromSymbol,
  buildChartEventPins,
  buildIntelChatPrompt,
  bulkToggleDirectory,
  deleteIntelSource,
  displayEventSummary,
  cleanWireHeadline,
  displayEventTitle,
  eventMatchesTopic,
  fetchIntelDirectory,
  fetchIntelEvents,
  fetchIntelMap,
  fetchIntelPacks,
  fetchIntelPulse,
  fetchIntelSources,
  fetchIntelStories,
  fetchMatchedMarkets,
  fetchNewsOutcomes,
  fetchPredictions,
  fetchSourceScorecards,
  fetchTriageConfig,
  formatCatalystLabel,
  formatCompactUSD,
  formatProbPct,
  formatRelativeTime,
  formatSignedDeltaPct,
  formatSignedPct,
  isEnglishHeadline,
  matchEventsForSymbol,
  NEWS_CATEGORIES,
  NEWS_REGIONS,
  newsPriorityLabel,
  runNewsEventStudy,
  saveIntelSource,
  saveTriageConfig,
  syncIntelSources,
  testIntelConnector,
  toggleDirectoryEntry,
  toggleIntelPack,
  toggleIntelSource,
  translateIntelItem,
  triageIntelStory,
  venueDisplayName,
  type IntelEvent,
} from "./news";
import { WORLD_COUNTRIES } from "./components/news/world-map-countries";
import {
  abbreviateSourceName,
  resolveAssetBadgeMeta,
} from "./components/news/NewsVisualAtoms";
import { computeChokepointStatuses } from "./components/news/world-map-geo";
import { playSquawkChime } from "./components/news/NewsMarketTape";
import { deduplicateHeadlines } from "./components/news/NewsHeadlineDedupe";
import { layoutTreemapTiles } from "./components/news/MarketSentimentTreemap";
import { layoutVelocityScatterPoints } from "./components/news/NarrativeVelocityScatter";
import { classifyDivergenceSignal } from "./components/news/AssetCatalystMatrix";
import {
  addPaneInstance,
  addTabToPane,
  createDefaultDeskStore,
  createWorkspaceFromTemplate,
  filterWatchlistForTopic,
  getMarketTapeSymbolsForTopic,
  getPaneTabs,
  GRID_COLS,
  movePaneOnGrid,
  NEWS_DESK_TEMPLATES,
  NEWS_PANE_CATALOG,
  removePaneInstance,
  removePaneTab,
  resizePaneOnGrid,
  resolveActivePaneTab,
  resolveEffectiveTopic,
  selectPaneTab,
  snapColSpan,
  snapRowSpan,
  topicUsesPredictionTape,
  updatePaneConfig,
} from "./components/news/news-desk-templates";
import {
  buildNewsEventWorkflowGraph,
  buildPolymarketWorkflowGraph,
  buildStrategyWorkflowGraph,
  STRATEGY_WORKFLOW_TEMPLATES,
} from "./components/trade/strategy-workflow-templates";
import {
  polymarketQuote,
  approvePolymarketContracts,
  cancelPolymarketOrder,
  canCancelPolymarketOrder,
  derivePolymarketL2Creds,
  fetchPolymarketL2Status,
  fetchPolymarketPositions,
  fetchPolymarketReadiness,
  fetchPolymarketWalletConfig,
  redeemPolymarketPosition,
  savePolymarketWalletConfig,
  searchPolymarketMarkets,
  syncPolymarketJournal,
  syncPolymarketOrders,
  submitPaperOrder,
  submitPolymarketOrder,
} from "./predictions";

const sampleEvents: IntelEvent[] = [
  {
    id: "ev-btc",
    sourceId: "gdelt-global",
    sourceName: "GDELT",
    category: "crypto",
    title: "Bitcoin spot inflows rise in New York",
    url: "https://example.org/btc",
    region: "na",
    lat: 40.7,
    lon: -74.0,
    tickers: ["BTC", "SOL"],
    publishedAt: 1760003600,
    ingestedAt: 1760003600,
    urgency: 0.72,
    sentiment: "bullish",
    confidence: 0.8,
    scoreProvider: "deterministic-fallback",
    verified: true,
    untrusted: true,
  },
  {
    id: "ev-fed",
    sourceId: "fed-press",
    sourceName: "Fed",
    category: "macro",
    title: "Fed liquidity adjustment in Washington",
    url: "https://federalreserve.gov/1",
    region: "na",
    lat: 38.9,
    lon: -77.0,
    tickers: ["USD"],
    publishedAt: 1760000000,
    ingestedAt: 1760000000,
    urgency: 0.85,
    sentiment: "neutral",
    confidence: 0.75,
    scoreProvider: "deterministic-fallback",
    verified: true,
    untrusted: true,
  },
  {
    id: "ev-quake",
    sourceId: "usgs",
    sourceName: "USGS",
    category: "seismic",
    title: "Tokyo offshore tremor",
    url: "https://earthquake.usgs.gov/1",
    region: "apac",
    lat: 35.6,
    lon: 139.7,
    publishedAt: 1760001800,
    ingestedAt: 1760001800,
    urgency: 0.4,
    sentiment: "neutral",
    confidence: 0.6,
    scoreProvider: "deterministic-fallback",
    verified: true,
    untrusted: true,
  },
];

describe("news helpers and API wrappers", () => {
  it("exposes clean categories without Sidecar and includes Global region", () => {
    const catIds = NEWS_CATEGORIES.map((c) => c.id);
    expect(catIds).not.toContain("sidecar");
    expect(catIds).toContain("policy");
    expect(catIds).toContain("conflict");
    expect(NEWS_REGIONS.map((r) => r.id)).toContain("global");
  });

  it("extracts symbol bases and formats timestamps, priority, venues, and deltas", () => {
    expect(baseTickerFromSymbol("BTCUSDT")).toBe("BTC");
    expect(baseTickerFromSymbol("SOL-PERP")).toBe("SOL");
    expect(baseTickerFromSymbol("ETH/USD")).toBe("ETH");

    const nowMs = 1760007200 * 1000;
    expect(formatRelativeTime(1760007180, nowMs)).toBe("Just now");
    expect(formatRelativeTime(1760006480, nowMs)).toBe("12m ago");
    expect(formatRelativeTime(1760000000, nowMs)).toBe("2h ago");
    expect(formatRelativeTime(1760007200 - 172800, nowMs)).toBe("2d ago");

    expect(newsPriorityLabel(0.85)).toBe("High");
    expect(newsPriorityLabel(0.5)).toBe("Med");
    expect(newsPriorityLabel(0.2)).toBe("");

    expect(venueDisplayName("polymarket")).toBe("Polymarket");
    expect(venueDisplayName("kalshi")).toBe("Kalshi");
    expect(formatSignedDeltaPct(0.042)).toBe("+4.2%");
    expect(formatSignedDeltaPct(-0.018)).toBe("-1.8%");
  });

  it("matches symbol or high-urgency macro catalysts and builds ascending bar pins", () => {
    const matched = matchEventsForSymbol(sampleEvents, "BTCUSDT");
    expect(matched.map((e) => e.id)).toEqual(["ev-btc", "ev-fed"]);

    const candles = [
      {
        time: 1760000000,
        open: 100,
        high: 101,
        low: 99,
        close: 100.5,
        volume: 10,
      },
      {
        time: 1760003600,
        open: 100.5,
        high: 103,
        low: 100,
        close: 102,
        volume: 20,
      },
    ];
    const pins = buildChartEventPins(candles, matched);
    expect(pins.map((p) => ({ time: p.time, label: p.label }))).toEqual([
      { time: 1760000000, label: "USD" },
      { time: 1760003600, label: "BTC" },
    ]);
  });

  it("formats probabilities, USD values, prompts, and calls expected endpoints", async () => {
    expect(formatProbPct(0.624)).toBe("62%");
    expect(formatCompactUSD(1_250_000)).toBe("$1.25M");
    expect(formatCompactUSD(42_500)).toBe("$42.5K");
    expect(buildIntelChatPrompt(sampleEvents[0])).toContain(
      "Bitcoin spot inflows rise in New York",
    );

    const request = vi.fn(
      async (_path: string, _method?: string, _body?: unknown) => ({}) as never,
    );
    const core = { request };
    await fetchIntelEvents(core, { category: "macro", limit: 25 });
    await fetchIntelMap(core, { category: "energy", hours: 24 });
    await fetchPredictions(core, { venue: "polymarket", limit: 15 });
    await fetchIntelSources(core);
    await saveIntelSource(core, {
      id: "custom-1",
      name: "Custom Feed",
      kind: "rss",
      endpoint: "https://example.org/rss.xml",
      category: "macro",
      region: "global",
    });
    await deleteIntelSource(core, "custom-1");
    await syncIntelSources(core);

    const calls = request.mock.calls.map((c) => [c[0], c[1] ?? "GET"]);
    expect(calls).toEqual([
      ["intel/events?category=macro&limit=25", "GET"],
      ["intel/map?category=energy&hours=24", "GET"],
      ["intel/predictions?venue=polymarket&limit=15", "GET"],
      ["intel/sources", "GET"],
      ["intel/sources", "PUT"],
      ["intel/sources/custom-1", "DELETE"],
      ["intel/sync", "POST"],
    ]);
  });

  it("formats catalyst labels and calls PR 6A.2 stories, pulse, triage, packs and scorecards", async () => {
    expect(formatCatalystLabel("central_bank")).toBe("Central Bank");
    expect(NEWS_CATEGORIES.map((c) => c.id)).not.toContain("equities");

    const request = vi.fn(
      async (_path: string, _method?: string, _body?: unknown) => ({}) as never,
    );
    const core = { request };
    await fetchIntelStories(core, {
      category: "macro",
      catalyst: "central_bank",
      hours: 24,
      excludeNoise: true,
    });
    await fetchIntelPulse(core, { hours: 24, category: "crypto" });
    await triageIntelStory(core, "st_abc", true);
    await fetchIntelPacks(core);
    await toggleIntelPack(core, "core-macro", true);
    await fetchSourceScorecards(core);
    await fetchTriageConfig(core);
    await saveTriageConfig(core, {
      enabled: true,
      localEnabled: true,
      localEndpoint: "http://127.0.0.1:11434/v1",
      localModel: "qwen2.5:14b",
      escalateToCloud: false,
      escalateThreshold: 80,
      stage1MinImportance: 55,
      stage1MinCredibility: 45,
    });
    await runNewsEventStudy(core, {
      venue: "hyperliquid",
      symbol: "BTC",
      interval: "5m",
    });
    await fetchNewsOutcomes(core, 25);

    const calls = request.mock.calls.map((c) => [c[0], c[1] ?? "GET"]);
    expect(calls).toEqual([
      [
        "intel/stories?category=macro&catalyst=central_bank&excludeNoise=1&hours=24&limit=100",
        "GET",
      ],
      ["intel/pulse?hours=24&category=crypto", "GET"],
      ["intel/stories/st_abc/triage", "POST"],
      ["intel/packs", "GET"],
      ["intel/packs/core-macro/toggle", "POST"],
      ["intel/scorecards", "GET"],
      ["intel/triage-config", "GET"],
      ["intel/triage-config", "PUT"],
      ["lab/news-event-study", "POST"],
      ["intel/outcomes?limit=25", "GET"],
    ]);
  });

  function paperTab() {
    const rows = new Map<string, string>();
    vi.stubGlobal("sessionStorage", {
      getItem: (key: string) => rows.get(key) ?? null,
      setItem: (key: string, value: string) => rows.set(key, value),
      removeItem: (key: string) => rows.delete(key),
    });
    return rows;
  }

  it("recovers a Paper ticket after reload and rejects unrelated filled receipts", async ({
    onTestFinished,
  }) => {
    onTestFinished(() => {
      vi.unstubAllGlobals();
    });
    const rows = paperTab();
    const sent: string[] = [];
    const req = {
      marketId: "private-market",
      side: "buy",
      outcome: "YES",
      executionMode: "paper",
      notionalUsd: 25,
    } as const;
    const core = {
      mode: "ready",
      instanceId: "private-core",
      stream: vi.fn(async () => {}),
      request: async <T>(_path: string, _method?: string, body?: unknown) => {
        const id = (body as { paperIntentId: string }).paperIntentId;
        sent.push(id);
        if (sent.length === 1) throw new Error("reply lost");
        if (sent.length === 3)
          return { order: { id: "incomplete", executionMode: "paper" } } as T;
        return {
          order: {
            ...req,
            status: "filled_paper",
            id:
              "pm_" +
              createHash("sha256")
                .update(sent.length === 2 ? "other" : id)
                .digest("hex"),
          },
        } as T;
      },
    };
    await expect(submitPaperOrder(core, req)).rejects.toThrow("reply lost");
    const { marketId, ...rest } = req;
    await expect(submitPaperOrder(core, { ...rest, marketId })).rejects.toThrow(
      "Missing Paper order receipt",
    );
    expect(sent[1]).toEqual(sent[0]);
    expect([...rows.values()]).toEqual([sent[0]]);
    expect([...rows.keys()].join("")).not.toContain("private-");
    await expect(submitPaperOrder(core, req)).rejects.toThrow(
      "Missing Paper order receipt",
    );
    await submitPaperOrder(core, req);
    expect(sent.slice(1, 4)).toEqual([sent[0], sent[0], sent[0]]);
    expect(rows.size).toBe(0);
    await submitPaperOrder(core, req);
    expect(sent[4]).not.toBe(sent[0]);
    expect(sent[0]).toMatch(/^[a-f0-9-]{36}$/);
    expect(req).not.toHaveProperty("paperIntentId");
    vi.stubGlobal("sessionStorage", {
      getItem: () => null,
      setItem: () => {
        throw Error("full");
      },
    });
    await expect(submitPaperOrder(core, req)).rejects.toThrow("full");
    expect(sent).toHaveLength(5);
  });

  it("isolates unresolved Paper orders by terms, tab and Core without changing live requests", async ({
    onTestFinished,
  }) => {
    onTestFinished(() => {
      vi.unstubAllGlobals();
    });
    paperTab();
    const request = vi.fn(
      async (
        _path: string,
        _method?: string,
        _body?: unknown,
        _signal?: AbortSignal,
        _headers?: Record<string, string>,
      ): Promise<never> => {
        throw new Error("offline");
      },
    );
    const core = {
      mode: "ready",
      instanceId: "local",
      stream: vi.fn(async () => {}),
      request,
    };
    const order = {
      marketId: "m1",
      outcome: "YES",
      side: "buy",
      executionMode: "paper",
      notionalUsd: 25,
    } as const;
    await expect(submitPaperOrder(core, order)).rejects.toThrow("offline");
    const edited = { ...order, notionalUsd: 26 };
    await expect(submitPaperOrder(core, edited)).rejects.toThrow("offline");
    await expect(
      submitPaperOrder({ ...core, instanceId: "remote" }, edited),
    ).rejects.toThrow("offline");
    paperTab();
    await expect(submitPaperOrder(core, order)).rejects.toThrow("offline");
    expect(
      new Set(
        request.mock.calls.map(
          (call) => (call[2] as { paperIntentId: string }).paperIntentId,
        ),
      ).size,
    ).toBe(4);
    const live = { ...order, executionMode: "live" as const };
    await expect(submitPolymarketOrder(core, live, "proof")).rejects.toThrow(
      "offline",
    );
    expect(request.mock.calls[4][2]).toEqual(live);
    expect(request.mock.calls[4][4]).toEqual({ "X-Fased-Step-Up": "proof" });
  });

  it("calls PR 6B.2 Polymarket L2 status, derive, cancel, and sync APIs with step-up headers", async () => {
    const request = vi.fn(
      async (
        _path: string,
        _method?: string,
        _body?: unknown,
        _signal?: AbortSignal,
        _headers?: Record<string, string>,
      ) => ({}) as never,
    );
    const core = { request } as unknown as Parameters<
      typeof fetchPolymarketL2Status
    >[0];
    await fetchPolymarketL2Status(core, "evm-1", "polygon");
    await derivePolymarketL2Creds(core, "evm-1", "polygon", "su_tok_1");
    await cancelPolymarketOrder(core, "pm_ord_1", "su_tok_2");
    await syncPolymarketOrders(core, "evm-1", "polygon");
    await fetchPolymarketReadiness(core, "evm-1", "polygon", true, true);
    for (const maxApprovalUsd of [
      0,
      -1,
      Number.NaN,
      Infinity,
      1e-7,
      1.0000001,
      1e18,
    ]) {
      await expect(
        approvePolymarketContracts(core, {
          walletId: "evm-1",
          network: "amoy",
          maxApprovalUsd,
          dryRun: true,
        }),
      ).rejects.toThrow();
    }
    await expect(
      approvePolymarketContracts(core, {
        walletId: "evm-1",
        network: "polygon",
        maxApprovalUsd: 25,
      }),
    ).rejects.toThrow();
    await approvePolymarketContracts(
      core,
      {
        walletId: "evm-1",
        network: "amoy",
        includeNegRisk: true,
        maxApprovalUsd: 25.123456,
      },
      "su_tok_3",
    );

    expect(request.mock.calls).toEqual([
      [
        "predictions/polymarket/l2-status?walletId=evm-1&network=polygon",
        "GET",
      ],
      [
        "predictions/polymarket/l2-derive",
        "POST",
        { walletId: "evm-1", network: "polygon" },
        undefined,
        { "X-Fased-Step-Up": "su_tok_1" },
      ],
      [
        "predictions/polymarket/orders/cancel",
        "POST",
        { orderId: "pm_ord_1" },
        undefined,
        { "X-Fased-Step-Up": "su_tok_2" },
      ],
      [
        "predictions/polymarket/orders/sync",
        "POST",
        { walletId: "evm-1", network: "polygon" },
      ],
      [
        "predictions/polymarket/readiness?walletId=evm-1&network=polygon&negRisk=1&force=1",
        "GET",
      ],
      [
        "predictions/polymarket/approve",
        "POST",
        {
          walletId: "evm-1",
          network: "amoy",
          includeNegRisk: true,
          maxApprovalUsd: 25.123456,
          dryRun: undefined,
        },
        undefined,
        { "X-Fased-Step-Up": "su_tok_3" },
      ],
    ]);

    request.mockClear();
    await fetchPolymarketPositions(core, "evm-1", true);
    await searchPolymarketMarkets(core, "fed", 12);
    await fetchPolymarketWalletConfig(core, "evm-1");
    await savePolymarketWalletConfig(core, {
      walletId: "evm-1",
      signatureType: 2,
      funderAddress: "0x1234567890abcdef1234567890abcdef12345678",
    });
    await redeemPolymarketPosition(
      core,
      {
        walletId: "evm-1",
        network: "polygon",
        conditionId:
          "0x2222222222222222222222222222222222222222222222222222222222222222",
      },
      "su_tok_4",
    );
    await syncPolymarketJournal(core);

    expect(request.mock.calls).toEqual([
      ["predictions/polymarket/positions?walletId=evm-1&force=1", "GET"],
      ["predictions/polymarket/search?q=fed&limit=12", "GET"],
      ["predictions/polymarket/wallet-config?walletId=evm-1", "GET"],
      [
        "predictions/polymarket/wallet-config",
        "PUT",
        {
          walletId: "evm-1",
          signatureType: 2,
          funderAddress: "0x1234567890abcdef1234567890abcdef12345678",
        },
      ],
      [
        "predictions/polymarket/redeem",
        "POST",
        {
          walletId: "evm-1",
          network: "polygon",
          conditionId:
            "0x2222222222222222222222222222222222222222222222222222222222222222",
          negRisk: undefined,
          yesAmountAtoms: undefined,
          noAmountAtoms: undefined,
          dryRun: undefined,
        },
        undefined,
        { "X-Fased-Step-Up": "su_tok_4" },
      ],
      ["predictions/polymarket/journal/sync", "POST", {}],
    ]);
  });

  it("calls PR 6C.2 matched Polymarket headline and connector diagnostics APIs", async () => {
    const request = vi.fn(
      async (_path: string, _method?: string, _body?: unknown) => ({}) as never,
    );
    const core = { request };
    await fetchMatchedMarkets(core, {
      storyId: "st-fed-1",
      title: "Fed cuts rates",
      tickers: ["BTC"],
      category: "macro",
      limit: 2,
      live: true,
    });
    await testIntelConnector(core, {
      target: "telegram_channel",
      channel: "@WatcherGuru",
    });
    await testIntelConnector(core, {
      target: "local_llm",
      endpoint: "http://127.0.0.1:11434/v1",
      model: "qwen2.5:14b",
    });

    expect(request.mock.calls).toEqual([
      [
        "intel/match-markets?storyId=st-fed-1&title=Fed+cuts+rates&tickers=BTC&category=macro&limit=2&live=1",
        undefined,
      ].slice(0, 1),
      [
        "intel/connectors/test",
        "POST",
        { target: "telegram_channel", channel: "@WatcherGuru" },
      ],
      [
        "intel/connectors/test",
        "POST",
        {
          target: "local_llm",
          endpoint: "http://127.0.0.1:11434/v1",
          model: "qwen2.5:14b",
        },
      ],
    ]);
  });

  it("calls PR 6D.1 source toggle & curated X catalog APIs and scores chokepoint threats", async () => {
    const request = vi.fn(
      async (_path: string, _method?: string, _body?: unknown) => ({}) as never,
    );
    const core = { request };
    await toggleIntelSource(core, "oilprice-main", true);
    expect(request.mock.calls).toEqual([
      ["intel/sources/oilprice-main/toggle", "POST", { enabled: true }],
    ]);

    const statuses = computeChokepointStatuses(
      [
        {
          id: "ev-hormuz-1",
          sourceId: "gcaptain-maritime",
          sourceName: "gCaptain",
          category: "energy",
          title: "Tanker transit halted near Strait of Hormuz amid Iran drills",
          url: "https://gcaptain.com/1",
          region: "mena",
          lat: 26.5,
          lon: 56.3,
          publishedAt: 1700000000,
          ingestedAt: 1700000000,
          urgency: 0.85,
          sentiment: "bearish",
          confidence: 0.9,
          scoreProvider: "fallback",
          verified: true,
          untrusted: true,
        },
        {
          id: "ev-hormuz-2",
          sourceId: "oilprice-main",
          sourceName: "OilPrice",
          category: "energy",
          title: "Persian Gulf crude freight rates jump 18%",
          url: "https://oilprice.com/2",
          region: "mena",
          lat: 26.8,
          lon: 55.9,
          publishedAt: 1700000060,
          ingestedAt: 1700000060,
          urgency: 0.78,
          sentiment: "bearish",
          confidence: 0.85,
          scoreProvider: "fallback",
          verified: true,
          untrusted: true,
        },
      ],
      [],
    );
    const hormuz = statuses.find((s) => s.point.id === "hormuz");
    expect(hormuz?.level).toBe("critical");
    expect(hormuz?.nearbyEvents.length).toBe(2);
  });

  it("builds valid news-to-trade strategy workflow templates and event/polymarket DAGs (PR 6D.2)", () => {
    const newsTemplates = STRATEGY_WORKFLOW_TEMPLATES.filter(
      (t) => t.category === "news",
    );
    expect(newsTemplates.length).toBe(5);

    for (const tpl of newsTemplates) {
      const g = buildStrategyWorkflowGraph(tpl.id, {
        venue: "hyperliquid",
        symbol: "BTC",
      });
      expect(g.nodes.length).toBeGreaterThanOrEqual(5);
      expect(g.edges.length).toBeGreaterThanOrEqual(4);
      const nodeIds = new Set(g.nodes.map((n) => n.id));
      for (const edge of g.edges) {
        expect(nodeIds.has(edge.source)).toBe(true);
        expect(nodeIds.has(edge.target)).toBe(true);
      }
    }

    const evGraph = buildNewsEventWorkflowGraph(sampleEvents[0], {
      id: "poly-btc-100k",
      slug: "btc-100k",
      question: "Will BTC hit $100k?",
    });
    expect(evGraph.nodes.map((n) => n.subtype)).toEqual([
      "news_event",
      "news_gate",
      "prediction_book",
      "news_thesis",
      "polymarket_order",
      "news_outcome_eval",
    ]);

    const polyGraph = buildPolymarketWorkflowGraph({
      id: "poly-fed-cut",
      slug: "fed-rate-cut",
      question: "Will the Fed cut rates?",
      yesProb: 0.62,
    });
    expect(polyGraph.nodes[0].subtype).toBe("prediction_shift");
    expect(polyGraph.nodes.some((n) => n.subtype === "polymarket_order")).toBe(
      true,
    );

    expect(() => playSquawkChime()).not.toThrow();
  });

  it("calls PR 6E.1 directory endpoints cleanly", async () => {
    const calls: Array<[string, string | undefined, unknown]> = [];
    const client = {
      request: vi.fn(async (route: string, method?: string, body?: unknown) => {
        calls.push([route, method, body]);
        return {} as never;
      }),
    };
    await fetchIntelDirectory(client, {
      lang: "es",
      topic: "Markets & Finance",
      region: "eu",
      method: "direct",
      q: "reuters",
      enabledOnly: true,
      limit: 40,
    });
    await toggleDirectoryEntry(client, "wm-rss-bbc-world", true);
    await bulkToggleDirectory(
      client,
      ["wm-rss-bbc-world", "wm-tg-bnonews"],
      true,
    );

    expect(calls).toEqual([
      [
        "intel/directory?lang=es&topic=Markets+%26+Finance&region=eu&method=direct&q=reuters&enabledOnly=1&limit=40",
        undefined,
        undefined,
      ],
      [
        "intel/directory/toggle",
        "POST",
        { id: "wm-rss-bbc-world", enabled: true },
      ],
      [
        "intel/directory/bulk",
        "POST",
        { ids: ["wm-rss-bbc-world", "wm-tg-bnonews"], enabled: true },
      ],
    ]);
  });

  it("deduplicates syndication headlines by storyId and Jaccard title similarity (PR 6E.2)", () => {
    const dupes: IntelEvent[] = [
      {
        ...sampleEvents[0],
        id: "ev-a",
        sourceName: "Reuters",
        storyId: "story-fed-1",
        title: "Federal Reserve signals slower pace of interest rate cuts",
        publishedAt: 1760004000,
        importance: 86,
      },
      {
        ...sampleEvents[0],
        id: "ev-b",
        sourceName: "Bloomberg",
        storyId: "story-fed-1",
        title: "Fed officials signal slower pace for rate cuts",
        publishedAt: 1760003900,
        importance: 75,
      },
      {
        ...sampleEvents[0],
        id: "ev-c",
        sourceName: "AP News",
        storyId: undefined,
        title:
          "Federal Reserve signals slower pace of interest rate cuts today",
        publishedAt: 1760003800,
        importance: 60,
      },
      {
        ...sampleEvents[2],
        id: "ev-unique",
        storyId: "story-quake",
        title: "Tokyo offshore tremor shakes eastern Honshu",
        publishedAt: 1760003700,
      },
    ];
    const groups = deduplicateHeadlines(dupes);
    expect(groups.length).toBe(2);
    expect(groups[0].primary.id).toBe("ev-a");
    expect(groups[0].totalSources).toBe(3);
    expect(groups[0].corroborating.map((e) => e.id)).toEqual(["ev-b", "ev-c"]);
    expect(groups[1].primary.id).toBe("ev-unique");
    expect(groups[1].totalSources).toBe(1);
  });

  it("matches multi-topic events, formats pct deltas safely, and calls activateIntelPacks (PR 6F.1)", async () => {
    const multiTopicEvent: IntelEvent = {
      ...sampleEvents[0],
      category: "macro",
      topics: ["macro", "crypto", "policy"],
    };
    expect(eventMatchesTopic(multiTopicEvent, "all")).toBe(true);
    expect(eventMatchesTopic(multiTopicEvent, "crypto")).toBe(true);
    expect(eventMatchesTopic(multiTopicEvent, "macro")).toBe(true);
    expect(eventMatchesTopic(multiTopicEvent, "markets")).toBe(true);
    expect(eventMatchesTopic(multiTopicEvent, "geo")).toBe(false);

    expect(formatSignedPct(0.45)).toBe("+0.5%");
    expect(formatSignedPct(-2.34)).toBe("-2.3%");
    expect(formatSignedPct(0.01)).toBe("0.0%");
    expect(formatSignedPct(undefined)).toBe("—");

    const calls: unknown[][] = [];
    const client = {
      request: vi.fn(async (...args: unknown[]) => {
        calls.push(args);
        return {
          packIds: ["core-macro", "crypto-fast-lane"],
          activated: 6,
          alreadyActive: 2,
          syncing: true,
          sources: [],
        } as never;
      }),
    };
    await activateIntelPacks(client, ["core-macro", "crypto-fast-lane"], true);
    expect(calls).toEqual([
      [
        "intel/packs/activate",
        "POST",
        { packIds: ["core-macro", "crypto-fast-lane"], sync: true },
      ],
    ]);
  });

  it("computes normalized treemap layout and divergence signals (PR 6F.1)", () => {
    const laidOut = layoutTreemapTiles([
      {
        symbol: "BTC",
        label: "BTC",
        venue: "hyperliquid",
        change24hPct: 4.2,
        volume24hUsd: 2_000_000_000,
        storyCount: 5,
        toneScore: 0.6,
        weight: 10,
      },
      {
        symbol: "ETH",
        label: "ETH",
        venue: "hyperliquid",
        change24hPct: -1.5,
        volume24hUsd: 800_000_000,
        storyCount: 3,
        toneScore: -0.4,
        weight: 6,
      },
      {
        symbol: "SOL",
        label: "SOL",
        venue: "hyperliquid",
        change24hPct: 0.4,
        volume24hUsd: 500_000_000,
        storyCount: 2,
        toneScore: 0.5,
        weight: 4,
      },
    ]);
    expect(laidOut).toHaveLength(3);
    const totalArea = laidOut.reduce((acc, item) => acc + item.w * item.h, 0);
    expect(Math.round(totalArea)).toBe(10000);
    for (const item of laidOut) {
      expect(item.w).toBeGreaterThan(0);
      expect(item.h).toBeGreaterThan(0);
      expect(item.x).toBeGreaterThanOrEqual(0);
      expect(item.y).toBeGreaterThanOrEqual(0);
    }

    expect(classifyDivergenceSignal(0.3, 0.45, 3)).toBe("early_bull");
    expect(classifyDivergenceSignal(-0.2, -0.5, 4)).toBe("early_bear");
    expect(classifyDivergenceSignal(6.5, 0.4, 3)).toBe("priced_in");
    expect(classifyDivergenceSignal(2.4, 0.35, 3)).toBe("aligned");
    expect(classifyDivergenceSignal(1.0, 0.0, 0)).toBe("quiet");
  });

  it("manages 7 desk templates, Bento reorder/resize, multi-instance addPane, and Hybrid Follow Desk / Pin Filter sync (PR 6F.2)", () => {
    expect(NEWS_DESK_TEMPLATES).toHaveLength(7);
    expect(NEWS_PANE_CATALOG.length).toBeGreaterThanOrEqual(16);

    const store = createDefaultDeskStore();
    expect(store.activeDeskId).toBe("markets-command");
    const marketsDesk = store.desks["markets-command"];
    // Default Markets Command opens with Heatmap hero active and ZERO hidden tabs.
    expect(marketsDesk.panes[0].kind).toBe("heatmap");
    expect(marketsDesk.panes.some((p) => p.kind === "map")).toBe(false);

    // Geopolitics & War Room uses Situation Map hero and specifies auto-packs.
    const geoDesk = createWorkspaceFromTemplate("geo-war-room");
    expect(geoDesk.panes[0].kind).toBe("map");
    expect(geoDesk.autoPacks).toContain("geo-energy");
    expect(geoDesk.autoPacks).toContain("telegram-osint-geo");

    // Corner resize snapping & persistence helpers.
    expect(snapColSpan(5.4)).toBe(6);
    expect(snapColSpan(9.2)).toBe(8);
    expect(snapColSpan(11.1)).toBe(12);
    // Multi-instance Add Pane allows adding a 2nd independent pinned wire.
    const withSecondWire = addPaneInstance(marketsDesk.panes, "wire", {
      scopeMode: "pinned",
      pinnedTopic: "crypto",
      pinnedLane: "fast",
    });
    expect(withSecondWire.filter((p) => p.kind === "wire")).toHaveLength(2);
    const secondWire = withSecondWire[withSecondWire.length - 1];
    expect(resolveEffectiveTopic("geo", secondWire)).toBe("crypto");
    expect(resolveEffectiveTopic("geo", marketsDesk.panes[0])).toBe("geo");

    // Pinning and removing panes cleanly (never deletes the final remaining pane).
    const updated = updatePaneConfig(
      withSecondWire,
      marketsDesk.panes[0].instanceId,
      { scopeMode: "pinned", pinnedTopic: "macro" },
    );
    expect(resolveEffectiveTopic("crypto", updated[0])).toBe("macro");
    const pruned = removePaneInstance(updated, secondWire.instanceId);
    expect(pruned.length).toBe(marketsDesk.panes.length);
    expect(removePaneInstance([pruned[0]], pruned[0].instanceId)).toHaveLength(
      1,
    );

    // Hybrid Follow Desk Watchlist topic filtering.
    const sampleWl = [
      { venue: "hyperliquid", symbol: "BTC", section: "Crypto" },
      { venue: "lighter", symbol: "NVDA", section: "Stocks" },
      { venue: "hyperliquid", symbol: "SPX", section: "Indices" },
      { venue: "hyperliquid", symbol: "GOLD", section: "Commodities" },
      { venue: "hyperliquid", symbol: "EURUSD", section: "Forex" },
    ];
    expect(
      filterWatchlistForTopic(sampleWl, "crypto").map((i) => i.symbol),
    ).toEqual(["BTC"]);
    expect(
      filterWatchlistForTopic(sampleWl, "commodities").map((i) => i.symbol),
    ).toEqual(["GOLD", "EURUSD"]);
    expect(
      filterWatchlistForTopic(sampleWl, "macro").map((i) => i.symbol),
    ).toEqual(["BTC", "SPX", "GOLD", "EURUSD"]);
    expect(
      filterWatchlistForTopic(sampleWl, "crypto", "Stocks").map(
        (i) => i.symbol,
      ),
    ).toEqual(["NVDA"]);

    // Natural Earth 110m vector world map dataset integrity (PR 6G.1).
    expect(WORLD_COUNTRIES.length).toBeGreaterThanOrEqual(160);
    for (const c of WORLD_COUNTRIES.slice(0, 20)) {
      expect(c.d.startsWith("M")).toBe(true);
      expect(c.name.length).toBeGreaterThan(1);
      expect(c.code.length).toBeGreaterThanOrEqual(2);
    }

    // PR 6G.2 icon-first atoms & concise Bento shortLabels.
    for (const entry of NEWS_PANE_CATALOG) {
      expect(entry.shortLabel.trim().length).toBeGreaterThan(1);
      expect(entry.shortLabel.length).toBeLessThanOrEqual(12);
    }
    expect(abbreviateSourceName("Tree of Alpha Breaking Wire (WS)")).toBe(
      "ToA",
    );
    expect(abbreviateSourceName("Decrypt")).toBe("DC");
    expect(abbreviateSourceName("Reuters Business")).toBe("RT");
    expect(abbreviateSourceName("SEC EDGAR 8-K")).toBe("SEC");
    expect(abbreviateSourceName("Acme Macro Desk (RSS)")).toBe("AMD");
    expect(resolveAssetBadgeMeta("BTC-PERP")).toEqual({
      glyph: "₿",
      tone: "is-btc",
    });
    expect(resolveAssetBadgeMeta("ETHUSDT")).toEqual({
      glyph: "Ξ",
      tone: "is-eth",
    });
    expect(resolveAssetBadgeMeta("GOLD")).toEqual({
      glyph: "Au",
      tone: "is-commodity",
    });
    expect(resolveAssetBadgeMeta("NVDA")).toEqual({
      glyph: "NV",
      tone: "is-equity",
    });
    expect(
      isEnglishHeadline("Federal Reserve signals cautious Treasury liquidity"),
    ).toBe(true);
    expect(isEnglishHeadline("Центральный банк повысил ставку до 18%")).toBe(
      false,
    );
    expect(
      isEnglishHeadline(
        "El banco central anuncia nuevas medidas para la inflación",
      ),
    ).toBe(false);
  });

  it("calls PR 6I.2 headline translation API, forwards translateLang, and toggles display title", async () => {
    const request = vi.fn(
      async (_path: string, _method?: string, _body?: unknown) => ({}) as never,
    );
    const core = { request };
    await fetchIntelMap(core, { hours: 24, translateLang: "ru" });
    await translateIntelItem(core, {
      id: "ev-1",
      storyId: "st-1",
      targetLang: "ru",
    });
    expect(request.mock.calls).toEqual([
      ["intel/map?hours=24&translateLang=ru"],
      [
        "intel/translate",
        "POST",
        { id: "ev-1", storyId: "st-1", targetLang: "ru" },
      ],
    ]);

    const ev = {
      title: "Fed holds rates",
      summary: "Steady policy.",
      translatedTitle: "ФРС сохранила ставку",
      translatedSummary: "Стабильная политика.",
    };
    expect(displayEventTitle(ev, false)).toBe("ФРС сохранила ставку");
    expect(displayEventTitle(ev, true)).toBe("Fed holds rates");
    expect(displayEventSummary(ev, false)).toBe("Стабильная политика.");
    expect(displayEventSummary(ev, true)).toBe("Steady policy.");
  });

  it("lays out Narrative Velocity scatter bubbles on log scale without overlapping circles (PR 6J.2)", () => {
    const sample = [
      {
        symbol: "BTC",
        label: "BTC",
        venue: "hyperliquid",
        velocity: 42,
        reactionPct: 0.5,
        toneScore: -0.2,
      },
      {
        symbol: "ETH",
        label: "ETH",
        venue: "hyperliquid",
        velocity: 4,
        reactionPct: 0.1,
        toneScore: 0.2,
      },
      {
        symbol: "SOL",
        label: "SOL",
        venue: "hyperliquid",
        velocity: 4,
        reactionPct: 0.2,
        toneScore: 0.3,
      },
      {
        symbol: "NVDA",
        label: "NVDA",
        venue: "hyperliquid",
        velocity: 4,
        reactionPct: 0.0,
        toneScore: 0.1,
      },
      {
        symbol: "MSFT",
        label: "MSFT",
        venue: "hyperliquid",
        velocity: 3,
        reactionPct: 0.3,
        toneScore: 0.0,
      },
      {
        symbol: "GOOGL",
        label: "GOOGL",
        venue: "hyperliquid",
        velocity: 3,
        reactionPct: 0.1,
        toneScore: 0.0,
      },
      {
        symbol: "META",
        label: "META",
        venue: "hyperliquid",
        velocity: 5,
        reactionPct: 7.4,
        toneScore: 0.4,
      },
    ];
    const { items } = layoutVelocityScatterPoints(sample);
    expect(items).toHaveLength(sample.length);
    for (let i = 0; i < items.length; i++) {
      for (let j = i + 1; j < items.length; j++) {
        const dist = Math.hypot(
          items[i].x - items[j].x,
          items[i].y - items[j].y,
        );
        expect(dist).toBeGreaterThanOrEqual(items[i].r + items[j].r - 0.5);
      }
    }
    const btc = items.find((i) => i.point.label === "BTC")!;
    const eth = items.find((i) => i.point.label === "ETH")!;
    expect(btc.x).toBeGreaterThan(eth.x);
  });

  it("provides zero-overlap 24x24 1-screen independent pane layouts, swap/push move, resize, and theme-matched tape symbols (PR 6K.3)", () => {
    for (const tpl of NEWS_DESK_TEMPLATES) {
      expect(tpl.panes.length).toBeGreaterThanOrEqual(3);
      let totalArea = 0;
      for (let i = 0; i < tpl.panes.length; i++) {
        const a = tpl.panes[i];
        expect(a.x).toBeGreaterThanOrEqual(0);
        expect(a.y).toBeGreaterThanOrEqual(0);
        expect(a.x + a.w).toBeLessThanOrEqual(GRID_COLS);
        expect(a.y + a.h).toBeLessThanOrEqual(TERMINAL_GRID_VIEWPORT_ROWS);
        totalArea += a.w * a.h;
        for (let j = i + 1; j < tpl.panes.length; j++) {
          expect(gridPanesOverlap(a, tpl.panes[j])).toBe(false);
        }
      }
      // Every template fills the entire 24x24 viewport seamlessly with zero empty gaps.
      expect(totalArea).toBe(GRID_COLS * TERMINAL_GRID_VIEWPORT_ROWS);
    }

    // Every native News pane in NEWS_PANE_CATALOG is featured across the 8 built-in templates,
    // while the 7 bidirectional Trading panes are opt-in addable under the "trading" group.
    const coveredKinds = new Set(
      NEWS_DESK_TEMPLATES.flatMap((tpl) => tpl.panes.map((p) => p.kind)),
    );
    const nativeNewsPanes = NEWS_PANE_CATALOG.filter(
      (entry) => entry.group !== "trading",
    );
    for (const entry of nativeNewsPanes) {
      expect(coveredKinds.has(entry.kind)).toBe(true);
    }
    const bridgedTradePanes = NEWS_PANE_CATALOG.filter(
      (entry) => entry.group === "trading",
    ).map((entry) => entry.kind);
    expect(bridgedTradePanes).toEqual([
      "trade_chart",
      "trade_ticket",
      "trade_positions",
      "trade_orderbook",
      "trade_tape",
      "trade_alerts",
      "trade_copilot",
    ]);

    const desk = createWorkspaceFromTemplate("markets-command");
    const swapped = movePaneOnGrid(
      desk.panes,
      desk.panes[0].instanceId,
      desk.panes[4].x,
      desk.panes[4].y,
      desk.panes[4].instanceId,
    );
    expect(swapped[0].x).toBe(desk.panes[4].x);
    expect(swapped[4].x).toBe(desk.panes[0].x);

    const resized = resizePaneOnGrid(
      desk.panes,
      desk.panes[0].instanceId,
      10,
      15,
    );
    expect(resized[0].w).toBe(10);
    expect(resized[0].h).toBe(15);
    expect(resized[0].colSpan).toBe(snapColSpan(5));
    expect(resized[0].rowSpan).toBe(snapRowSpan(15 / 8));
    for (let i = 0; i < resized.length; i++) {
      for (let j = i + 1; j < resized.length; j++) {
        expect(gridPanesOverlap(resized[i], resized[j])).toBe(false);
      }
    }

    expect(getMarketTapeSymbolsForTopic("crypto")).toContain("SOL");
    expect(getMarketTapeSymbolsForTopic("commodities")).toContain("XAU");
    expect(topicUsesPredictionTape("predictions")).toBe(true);
    expect(topicUsesPredictionTape("geo")).toBe(true);
    expect(topicUsesPredictionTape("crypto")).toBe(false);
  });

  it("strips noisy breaking/update prefixes from wire headlines cleanly (PR 6K.2)", () => {
    expect(
      cleanWireHeadline(
        "JUST IN: Federal Reserve holds benchmark rates steady",
      ),
    ).toBe("Federal Reserve holds benchmark rates steady");
    expect(
      cleanWireHeadline("BREAKING NEWS — UPDATE 2-ECB signals June pause"),
    ).toBe("ECB signals June pause");
    expect(
      cleanWireHeadline(
        "Announcement on Meta xStock (METAX) Tokenized Balance Adjustment",
      ),
    ).toBe("Meta xStock (METAX) Tokenized Balance Adjustment");
    expect(
      cleanWireHeadline("Urgent Strait of Hormuz tanker advisory pushes oil"),
    ).toBe("Urgent Strait of Hormuz tanker advisory pushes oil");
  });

  it("supports manual per-pane tab stacking, 1-word templates, and map lang query forwarding (PR 6K.4)", async () => {
    for (const tpl of NEWS_DESK_TEMPLATES) {
      expect(tpl.name.trim().split(/\s+/)).toHaveLength(1);
    }

    const desk = createWorkspaceFromTemplate("markets-command");
    const wireId = desk.panes[2].instanceId;
    expect(getPaneTabs(desk.panes[2])).toHaveLength(1);

    // Manually add Story tab inside Wire tile; active tab switches to Story while tile count stays 8.
    const withTab = addTabToPane(desk.panes, wireId, "story");
    expect(withTab).toHaveLength(desk.panes.length);
    const wireTile = withTab.find((p) => p.instanceId === wireId)!;
    const tabs = getPaneTabs(wireTile);
    expect(tabs).toHaveLength(2);
    expect(resolveActivePaneTab(wireTile).kind).toBe("story");

    // Switching back to tab 0 restores Wire cleanly.
    const switched = selectPaneTab(withTab, wireId, tabs[0].tabId);
    expect(
      resolveActivePaneTab(switched.find((p) => p.instanceId === wireId)!).kind,
    ).toBe("wire");

    // Closing the added tab flattens back to a clean untabbed single pane.
    const flattened = removePaneTab(switched, wireId, tabs[1].tabId);
    const afterClose = flattened.find((p) => p.instanceId === wireId)!;
    expect(afterClose.tabs).toBeUndefined();
    expect(afterClose.kind).toBe("wire");

    const request = vi.fn(async () => ({}) as never);
    await fetchIntelMap({ request }, { hours: 24, lang: "es" });
    expect(request).toHaveBeenCalledWith("intel/map?hours=24&lang=es");
  });
});

it("opens the current symbol as a manual News draft without a retired workflow", async () => {
  const { useNewsActions } = await import("./pages/news/useNewsActions");
  const { consumeTaskDraft } = await import("./tasks");
  const navigate = vi.fn(),
    setError = vi.fn();
  const session = { navigate, setError, t: (s: string) => s };
  let raw: string | null = null;
  vi.stubGlobal("sessionStorage", {
    setItem: (_: string, value: string) => {
      raw = value;
    },
    getItem: () => raw,
    removeItem: () => {
      raw = null;
    },
  });
  try {
    const actions = useNewsActions(session as never, {} as never, {} as never);
    actions.createSymbolTask({
      symbol: "sOLmint",
      venue: "solana",
      headline: "A new catalyst",
    });
    expect(navigate).toHaveBeenCalledWith("tasks");
    const draft = consumeTaskDraft();
    expect(draft).toMatchObject({
      symbol: "sOLmint",
      venue: "solana",
      approvalPolicy: "manual",
      eventFilter: "news.fast",
    });
    expect(draft?.workflowGraph).toBeUndefined();
    expect(consumeTaskDraft()).toBeNull();
    navigate.mockClear();
    vi.stubGlobal("sessionStorage", {
      setItem: () => {
        throw Error("full");
      },
    });
    actions.createMacroBlackoutTask();
    expect(navigate).not.toHaveBeenCalled();
    expect(setError).toHaveBeenCalled();
  } finally {
    vi.unstubAllGlobals();
  }
});

it("matches the Polygon share lot and taker fee before approval", () => {
  const b = {
    version: "v2",
    tickSize: 0.01,
    minOrderSize: 5,
    fees: { r: 0.05, e: 1, to: true },
  } as const;
  expect(polymarketQuote(b, "25.123456", 0.5)).toEqual({
    shares: 50.24,
    fee: 0.628,
    totalAtoms: 25748000,
  });
  expect(polymarketQuote(b, "50", 0.501)).toBeNull();
  expect(polymarketQuote({ ...b, fees: undefined }, "50", 0.5)).toBeNull();
});

it("bounds Polymarket ticket amounts at the order limit, independently of approval caps", () => {
  const book = {
    version: "v2",
    tickSize: 0.01,
    minOrderSize: 5,
    fees: { r: 0, e: 1, to: true },
  } as const;
  expect(polymarketQuote(book, "250000", 0.5)?.shares).toBe(500000);
  expect(polymarketQuote(book, "250000.000001", 0.5)).toBeNull();
});

it("offers cancellation only for an outstanding live order with a bound wallet", () => {
  const row = {
    status: "submitted_live",
    executionMode: "live",
    walletId: "w",
    venueOrderId: "o",
    network: "polygon",
  };
  expect(canCancelPolymarketOrder(row, "w")).toBe(true);
  expect(canCancelPolymarketOrder(row, "other")).toBe(false);
  expect(canCancelPolymarketOrder({ ...row, network: "amoy" }, "w")).toBe(
    false,
  );
  for (const status of [
    "filled_paper",
    "cancel_pending",
    "cancelled",
    "filled_live",
    "partially_filled_cancelled",
    "rejected",
  ]) {
    expect(canCancelPolymarketOrder({ ...row, status }, "w")).toBe(false);
  }
  expect(
    canCancelPolymarketOrder({ ...row, executionMode: "paper" }, "w"),
  ).toBe(false);
  expect(canCancelPolymarketOrder({ ...row, walletId: "" }, "w")).toBe(false);
});
