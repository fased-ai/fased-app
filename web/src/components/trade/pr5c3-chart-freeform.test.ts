import { describe, expect, it } from "vitest";
import { buildPopoutHash, resolvePopoutFromHash } from "../../trade-workspaces";
import {
  defaultTradeWorkspaceConfig,
  parseTradeWorkspaceConfig,
  type FreeformPaneId,
} from "../../market-data";
import {
  intervalSeconds,
  setDrawingStyle,
  getDrawingStyle,
} from "./drawing-styles";
import { mergeBookSnapshotIntoHeatmap } from "./orderflow-primitives";

describe("PR 5C.3 chart & freeform helpers", () => {
  it("resolves bar countdown interval seconds accurately", () => {
    expect(intervalSeconds("1m")).toBe(60);
    expect(intervalSeconds("15m")).toBe(900);
    expect(intervalSeconds("1h")).toBe(3600);
    expect(intervalSeconds("1d")).toBe(86400);
    expect(intervalSeconds("unknown")).toBeNull();
  });

  it("merges live orderbook WS snapshots into rolling heatmap slices", () => {
    const merged = mergeBookSnapshotIntoHeatmap(
      null,
      {
        venue: "hyperliquid",
        symbol: "BTC",
        time: 1764000000000,
        bids: [{ price: 90000, size: 2, total: 2 }],
        asks: [{ price: 90010, size: 1.5, total: 1.5 }],
        spread: 10,
        midPrice: 90005,
        source: "ws",
      },
      "hyperliquid",
      "BTC",
    );
    expect(merged.slices).toHaveLength(1);
    expect(merged.slices[0].time).toBe(1764000000);
    expect(merged.slices[0].levels).toHaveLength(2);
    expect(merged.maxNotionalUsd).toBeGreaterThan(100000);
  });

  it("round-trips popout hashes and supports all 10 Freeform panes", () => {
    const panes: FreeformPaneId[] = [
      "chart",
      "ticket",
      "positions",
      "orderflow",
      "watchlist",
      "alerts",
      "copilot",
      "intel",
      "objects",
      "studio",
    ];
    for (const pane of panes) {
      const hash = buildPopoutHash(
        "ws-1",
        pane,
        pane === "chart" ? "t2" : undefined,
      );
      const resolved = resolvePopoutFromHash(hash);
      expect(resolved.popout).toBe(pane);
      expect(resolved.tileId).toBe(pane === "chart" ? "t2" : null);
    }
    expect(resolvePopoutFromHash("#trade?ws=default")).toEqual({
      popout: null,
      tileId: null,
    });
  });

  it("persists drawing styles safely without throwing in non-DOM envs", () => {
    setDrawingStyle("d1", { lineWidth: 2, lineStyle: "dashed" });
    expect(getDrawingStyle("d1")).toBeTypeOf("object");
  });

  it("preserves PR 5C.3 tile styles, scales, and indicator params in parseTradeWorkspaceConfig", () => {
    const base = defaultTradeWorkspaceConfig();
    base.tiles[0] = {
      ...base.tiles[0],
      seriesStyle: "line",
      priceScaleMode: "log",
      invertScale: true,
      indicators: [
        {
          scriptId: "builtin-ema-20",
          visible: true,
          color: "#38BDF8",
          params: { period: 34, mult: 2.5 },
        },
      ],
    };
    const roundTripped = parseTradeWorkspaceConfig(JSON.stringify(base));
    expect(roundTripped.tiles[0].seriesStyle).toBe("line");
    expect(roundTripped.tiles[0].priceScaleMode).toBe("log");
    expect(roundTripped.tiles[0].invertScale).toBe(true);
    expect(roundTripped.tiles[0].indicators?.[0].params).toEqual({
      period: 34,
      mult: 2.5,
    });
  });
});

it("invalidates previous heatmap data on a sequence gap without bid or ask arrays", () => {
  const gap = JSON.parse(
    '{"time":1800000000000,"venue":"lighter","symbol":"BTC","source":"sequence-gap","bids":null,"asks":null}',
  );
  const cleared = mergeBookSnapshotIntoHeatmap(null, gap, "lighter", "BTC");
  expect(cleared.slices).toEqual([]);
  expect(cleared.source).toBe("sequence-gap");
});
