import { describe, expect, it } from "vitest";
import {
  axisPriceToUnitPrice,
  mergePlotStrategyIndicators,
} from "../../market-data";
import { buildStrategyWorkflowGraph } from "./strategy-workflow-templates";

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
