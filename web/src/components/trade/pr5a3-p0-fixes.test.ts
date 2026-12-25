import { describe, expect, it } from "vitest";
import {
  axisPriceToUnitPrice,
  mergePlotStrategyIndicators,
} from "../../market-data";
import {
  buildStrategyWorkflowGraph,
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
