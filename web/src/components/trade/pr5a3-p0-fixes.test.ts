import { describe, expect, it, vi } from "vitest";
import {
  deleteLabScript,
  restoreScriptVersion,
  listScriptVersions,
} from "../../quantlab-desk";
import {
  axisPriceToUnitPrice,
  mergePlotStrategyIndicators,
} from "../../market-data";
import {
  buildStrategyWorkflowGraph,
  buildStudioDraft,
  studioSaveRevision,
  applyStudioTask,
  STRATEGY_WORKFLOW_TEMPLATES,
  workflowSymbol,
} from "./strategy-workflow-templates";

describe("PR 5A.3 P0 workflow & frontend fixes", () => {
  it("wf-twap-macro includes a market_candle node before twap_order", () => {
    const graph = buildStrategyWorkflowGraph("wf-twap-macro", {
      venue: "hyperliquid",
      symbol: "BTC",
    });
    const candleNode = graph.nodes.find(
      (n) => n.kind === "data" && n.subtype === "market_candle",
    );
    expect(candleNode).toBeDefined();
    expect(candleNode?.config?.symbol).toBe("BTC");
    const trigToCandle = graph.edges.find(
      (e) => e.source === "trig" && e.target === candleNode?.id,
    );
    expect(trigToCandle).toBeDefined();
  });

  it("converts Solana Market Cap axis prices to unit prices safely", () => {
    const supply = 1_000_000_000;
    expect(axisPriceToUnitPrice(50_000_000, true, "mcap", supply)).toBeCloseTo(
      0.05,
      8,
    );
    expect(axisPriceToUnitPrice(0.05, true, "price", supply)).toBe(0.05);
    expect(axisPriceToUnitPrice(95_000, false, "mcap", supply)).toBe(95_000);
  });

  it("merges plotted strategy scriptId into tile.indicators without override", () => {
    const next = mergePlotStrategyIndicators(
      [
        { scriptId: "ema-20", visible: true },
        { scriptId: "rsi-14", visible: false },
      ],
      "my-strat",
    );
    expect(next.map((i) => i.scriptId)).toEqual([
      "ema-20",
      "rsi-14",
      "my-strat",
    ]);
    expect(next[2].visible).toBe(true);

    // Promoting existing script ensures visible: true and avoids duplicate entries
    const promoted = mergePlotStrategyIndicators(
      [
        { scriptId: "my-strat", visible: false },
        { scriptId: "ema-20", visible: true },
      ],
      "my-strat",
    );
    expect(promoted).toEqual([
      { scriptId: "ema-20", visible: true },
      { scriptId: "my-strat", visible: true },
    ]);
  });
});

it("never substitutes a grid for a retired or unknown strategy", () => {
  const opts = { venue: "hyperliquid", symbol: "BTC" };
  for (const id of [
    "",
    "wf-news-sec-8k-pead-drift",
    "wf-unknown",
    "constructor",
  ])
    expect(() => buildStrategyWorkflowGraph(id, opts)).toThrow();
  for (const { id } of STRATEGY_WORKFLOW_TEMPLATES) {
    expect(
      buildStrategyWorkflowGraph(id, opts).nodes.some(
        (n) => n.subtype === "grid_ladder",
      ),
    ).toBe(id === "wf-grid-mm");
  }
});
it("resolves existing news handoffs without advertising retired destinations", () => {
  const opts = { venue: "hyperliquid", symbol: "BTC" };
  const ids = STRATEGY_WORKFLOW_TEMPLATES.map((t) => t.id);
  for (const [oldId, id] of [
    ["wf-news-poly-kalshi-spread-guard", "wf-news-poly-spread-guard"],
    ["wf-news-cex-listing-orderflow", "wf-news-listing-orderflow"],
  ]) {
    expect(ids).not.toContain(oldId);
    expect(ids).toContain(id);
    expect(buildStrategyWorkflowGraph(oldId, opts)).toEqual(
      buildStrategyWorkflowGraph(id, opts),
    );
  }
});

it("keeps the selected workflow symbol consistent across task and graph", () => {
  for (const [venue, symbol, expected] of [
    ["hyperliquid", "XYZ:tsla", "xyz:TSLA"],
    ["solana", "ABcDeF", "ABcDeF"],
    ["lighter", "eth", "ETH"],
  ]) {
    expect(workflowSymbol(venue, symbol)).toBe(expected);
    const graph = buildStrategyWorkflowGraph("wf-grid-mm", { venue, symbol });
    expect(
      graph.nodes.find((n) => n.subtype === "market_candle")?.config?.symbol,
    ).toBe(expected);
  }
});

it("refuses retired execution targets even through a saved News alias", () => {
  for (const venue of ["binance", "kraken", "alpaca", "kalshi", "unknown"]) {
    expect(() =>
      buildStrategyWorkflowGraph("wf-news-cex-listing-orderflow", {
        venue,
        symbol: "BTC",
      }),
    ).toThrow();
  }
  for (const venue of [
    "hyperliquid",
    "lighter",
    "solana",
    "paper",
    "lighter_testnet",
    "hyperliquid_testnet",
  ]) {
    const graph = buildStrategyWorkflowGraph("wf-news-listing-orderflow", {
      venue,
      symbol: "BTC",
    });
    expect(
      graph.nodes.find((n) => n.subtype === "trade_order")?.config?.venue,
    ).toBe(venue);
  }
});

it("uses the same three read-only nodes for news and strategy research", () => {
  for (const id of ["wf-news-briefing", "wf-strategy-review"]) {
    const graph = buildStrategyWorkflowGraph(id, {
      venue: "hyperliquid",
      symbol: "BTC",
      scriptId: "sample",
    });
    expect(graph.nodes.map((n) => n.subtype)).toEqual([
      id === "wf-news-briefing" ? "world_intel" : "fasedscript",
      "analysis",
      "classification",
      "generation",
    ]);
    expect(graph.edges.map((e) => e.target)).toEqual([
      "analysis",
      "classification",
      "generation",
    ]);
    expect(graph.nodes.some((n) => n.kind === "action")).toBe(false);
  }
});

it("preserves the selected script settings through the visual task draft", () => {
  const params = { period: 14, zEntry: 1.2 };
  const opts = {
    venue: "hyperliquid",
    symbol: "BTC",
    interval: "5m",
    scriptId: "vwap-mean-reversion",
    limit: 500,
    params,
  };
  const graph = buildStrategyWorkflowGraph("wf-fasedscript-live", opts);
  params.period = 20;
  const restored = JSON.parse(JSON.stringify(graph)) as typeof graph;
  expect(
    restored.nodes.find((n) => n.subtype === "fasedscript")?.config,
  ).toMatchObject({
    scriptId: opts.scriptId,
    interval: "5m",
    limit: 500,
    params: { period: 14, zEntry: 1.2 },
  });
});

it("keeps the script in a TradingView-triggered workflow", () => {
  const graph = buildStrategyWorkflowGraph("wf-fasedscript-live", {
    venue: "hyperliquid",
    symbol: "BTC",
    triggerMode: "webhook",
    scriptId: "my-script",
  });
  expect(graph.nodes[0]).toMatchObject({
    subtype: "webhook",
    config: { eventFilter: "webhook.tradingview" },
  });
  expect(
    graph.nodes.find((n) => n.kind === "condition")?.config?.scriptId,
  ).toBe("my-script");
});

it("binds a reviewed Studio source, cadence and risk settings to either draft destination", () => {
  const saved = {
    id: "sample",
    name: "Sample",
    source: "saved",
    sourceDigest: "a".repeat(64),
  };
  const opts = {
    scriptId: saved.id,
    scriptName: saved.name,
    source: saved.source,
    venue: "solana",
    symbol: "CaseKey",
    interval: "4h",
    triggerMode: "bar_close" as const,
    limit: 500,
    params: { period: 42 },
    dailyLossCapUsd: 27,
  };
  for (const record of [
    undefined,
    { ...saved, id: "other" },
    { ...saved, name: "Old" },
    { ...saved, source: "different" },
    { ...saved, sourceDigest: undefined },
    { ...saved, sourceDigest: "invalid" },
  ]) {
    expect(buildStudioDraft(record, opts)).toBeUndefined();
  }
  const timed = buildStudioDraft(saved, opts)!;
  const hook = buildStudioDraft(saved, { ...opts, triggerMode: "webhook" })!;
  opts.params.period = 11;
  expect(timed).toMatchObject({
    scheduleKind: "interval",
    intervalSec: 14400,
    symbol: "CaseKey",
    dailyLossCapUsd: 27,
  });
  expect(timed.workflowGraph.nodes[0].label).toBe("4h Signal Tick");
  expect(hook).toMatchObject({
    scheduleKind: "event",
    eventFilter: "webhook.tradingview",
    dailyLossCapUsd: 27,
  });
  expect(hook.intervalSec).toBeUndefined();
  expect(hook.workflowGraph.nodes.slice(1)).toEqual(
    timed.workflowGraph.nodes.slice(1),
  );
  expect(hook.workflowGraph.edges).toEqual(timed.workflowGraph.edges);
  expect(hook.workflowGraph.nodes[2].config).toMatchObject({
    scriptId: "sample",
    scriptDigest: saved.sourceDigest,
    symbol: "CaseKey",
    params: { period: 42 },
    interval: "4h",
  });
  expect(JSON.stringify(hook)).not.toContain("saved");
  expect(() => buildStudioDraft(saved, { ...opts, interval: "7h" })).toThrow();
  expect(() =>
    buildStudioDraft(saved, { ...opts, dailyLossCapUsd: Infinity }),
  ).toThrow();
});

it("applies a Studio mutation receipt once without losing another goal or newer state", () => {
  const page = Array.from({ length: 15 }, (_, i) => ({
    id: "t" + i,
    updatedAt: 1,
    goalDomain: "trading",
    status: "active",
  }));
  const news = { id: "n", updatedAt: 1, goalDomain: "news", status: "active" };
  const draft = {
    id: "new",
    updatedAt: 2,
    goalDomain: "trading",
    status: "draft",
  };
  const created = applyStudioTask([...page, news], draft);
  expect(created).toHaveLength(16);
  expect(created[0]).toBe(draft);
  expect(created).toContain(news);
  expect(created).not.toContain(page[14]);
  const paused = { ...page[0], status: "paused", updatedAt: 3 };
  const saved = applyStudioTask(created, paused);
  expect(saved.filter((t) => t.id === paused.id)).toEqual([paused]);
  expect(applyStudioTask(saved, page[0])).toBe(saved);
  expect(created).toContain(page[0]);
});

it("uses the loaded script revision for edits and create-only for other destinations", () => {
  const selected = { id: "sample", revision: "9007199254740993" };
  expect(studioSaveRevision(selected, "sample")).toBe(selected.revision);
  expect(studioSaveRevision(selected, "different")).toBe("0");
  expect(studioSaveRevision(null, "sample")).toBe("0");
  expect(studioSaveRevision({ id: "sample" }, "sample")).toBe("0");
});

it("sends the reviewed revision for history changes and cancels obsolete history reads", async () => {
  const request = vi.fn().mockResolvedValue({});
  const api = { request };
  const revision = "9007199254740993";
  const controller = new AbortController();
  await listScriptVersions(api, "sample", 25, controller.signal);
  await restoreScriptVersion(api, "sample", 2, revision);
  await deleteLabScript(api, "sample", revision);
  await deleteLabScript(api, "sample");
  expect(request.mock.calls[0][3]).toBe(controller.signal);
  expect(request.mock.calls[1]).toEqual([
    `lab/scripts/sample/versions/2/restore?expectedRevision=${revision}`,
    "POST",
    {},
  ]);
  expect(request.mock.calls[2]).toEqual([
    `lab/scripts/sample?expectedRevision=${revision}`,
    "DELETE",
  ]);
  expect(request.mock.calls[3]).toEqual(["lab/scripts/sample", "DELETE"]);
});
