import { describe, expect, it } from "vitest";
import type { UniversalTask } from "../../tasks";
import { buildChartTaskOverlays } from "./task-chart-overlays";

function makeTask(overrides: Partial<UniversalTask> = {}): UniversalTask {
  return {
    id: "task-1",
    name: "BTC Grid Bot",
    goalDomain: "trading",
    goalObjective: "Grid MM",
    scheduleKind: "interval",
    scheduleSpec: { intervalSec: 60 },
    execMode: "hybrid",
    approvalPolicy: "semi_auto",
    executionBinding: { venue: "hyperliquid", symbol: "BTC-PERP" },
    attachments: {},
    constraints: {},
    status: "active",
    createdVia: "ui",
    policyHash: "h",
    runCount: 2,
    errorCount: 0,
    lastRunAt: 1730000000,
    createdAt: 1729990000,
    updatedAt: 1730000000,
    ...overrides,
  };
}

describe("buildChartTaskOverlays", () => {
  it("expands grid_ladder bounds and filters by base asset", () => {
    const tasks: UniversalTask[] = [
      makeTask({
        id: "btc-grid",
        name: "BTC Grid",
        workflowGraph: {
          version: 1,
          viewport: { x: 0, y: 0, zoom: 1 },
          edges: [],
          nodes: [
            {
              id: "n-grid",
              kind: "action",
              subtype: "grid_ladder",
              label: "Grid Ladder",
              x: 0,
              y: 0,
              config: {
                lowerPrice: 90000,
                upperPrice: 100000,
                levels: 3,
                side: "neutral",
              },
            },
            {
              id: "n-grok",
              kind: "ai_governor",
              subtype: "grok_sentiment",
              label: "Grok",
              x: 100,
              y: 0,
              config: { provider: "xai" },
            },
          ],
        },
      }),
      makeTask({
        id: "eth-dca",
        name: "ETH DCA",
        executionBinding: { venue: "hyperliquid", symbol: "ETH" },
      }),
      makeTask({
        id: "btc-killed",
        name: "Killed Bot",
        status: "killed",
      }),
    ];

    const overlays = buildChartTaskOverlays(tasks, "binance", "BTCUSDT", 95000);
    expect(overlays).toHaveLength(1);
    expect(overlays[0].taskId).toBe("btc-grid");
    expect(overlays[0].decisionSummary).toBe("Grid · Grok");
    expect(overlays[0].lastRunAt).toBe(1730000000);
    expect(overlays[0].gridLevels).toEqual([
      { price: 90000, side: "buy" },
      { price: 95000, side: "buy" },
      { price: 100000, side: "sell" },
    ]);
  });

  it("derives ±5% bounds from markPrice when lower/upper are 0", () => {
    const tasks: UniversalTask[] = [
      makeTask({
        id: "auto-grid",
        name: "Auto Bounds Grid",
        lastRunAt: 1730000000000,
        workflowGraph: {
          version: 1,
          viewport: { x: 0, y: 0, zoom: 1 },
          edges: [],
          nodes: [
            {
              id: "n-grid",
              kind: "action",
              subtype: "grid_ladder",
              label: "Grid Ladder",
              x: 0,
              y: 0,
              config: {
                lowerPrice: 0,
                upperPrice: 0,
                levels: 2,
                side: "neutral",
              },
            },
          ],
        },
      }),
    ];

    const overlays = buildChartTaskOverlays(tasks, "hyperliquid", "BTC", 100);
    expect(overlays).toHaveLength(1);
    expect(overlays[0].lastRunAt).toBe(1730000000);
    expect(overlays[0].gridLevels).toEqual([
      { price: 95, side: "buy" },
      { price: 105, side: "sell" },
    ]);
  });
});
