import {
  gridPanesOverlap,
  TERMINAL_GRID_VIEWPORT_ROWS,
} from "../terminal/terminal-grid-math";
import { describe, expect, it } from "vitest";
import {
  addTabToTradeGridPane,
  addTradeGridPane,
  buildTradeGridFromTemplate,
  focusOrAddTradeGridPane,
  getTradePaneTabs,
  moveTradeGridPane,
  parseTradeFluidGridLayout,
  removeTradeGridPane,
  removeTradeGridPaneTab,
  resizeTradeGridPane,
  resolveActiveTradePaneTab,
  serializeTradeFluidGridLayout,
  TRADE_GRID_COLS,
} from "./trade-fluid-grid";

describe("PR 6I.1 Trade 24x24 fluid terminal grid", () => {
  it("builds non-overlapping 24x24 blueprints for all 5 terminal templates", () => {
    for (const tpl of [
      "compact",
      "scalper",
      "macro",
      "multi_chart",
      "ai_bots",
    ] as const) {
      const panes = buildTradeGridFromTemplate(tpl);
      expect(panes.length).toBeGreaterThanOrEqual(3);
      for (let i = 0; i < panes.length; i++) {
        const a = panes[i];
        expect(a.x).toBeGreaterThanOrEqual(0);
        expect(a.x + a.w).toBeLessThanOrEqual(TRADE_GRID_COLS);
        expect(a.y).toBeGreaterThanOrEqual(0);
        expect(a.y + a.h).toBeLessThanOrEqual(TERMINAL_GRID_VIEWPORT_ROWS);
        for (let j = i + 1; j < panes.length; j++) {
          expect(gridPanesOverlap(a, panes[j])).toBe(false);
        }
      }
    }
  });

  it("smoothly couples resizing Chart against Positions and Ticket without overlap", () => {
    const compact = buildTradeGridFromTemplate("compact");
    // Drag Chart bottom edge down from h=16 -> h=18: Positions shrinks cleanly 8 -> 6
    const tallerChart = resizeTradeGridPane(compact, "tg-chart", 18, 18);
    const chart = tallerChart.find((p) => p.instanceId === "tg-chart")!;
    const pos = tallerChart.find((p) => p.instanceId === "tg-positions")!;
    const ticket = tallerChart.find((p) => p.instanceId === "tg-ticket")!;
    expect(chart.h).toBe(18);
    expect(pos.y).toBe(18);
    expect(pos.h).toBe(6);
    expect(ticket.x).toBe(18);
    expect(ticket.w).toBe(6);

    // Drag Chart right edge from w=18 -> w=19: Ticket shrinks cleanly 6 -> 5 (x=19)
    const widerChart = resizeTradeGridPane(compact, "tg-chart", 19, 16);
    const chart2 = widerChart.find((p) => p.instanceId === "tg-chart")!;
    const ticket2 = widerChart.find((p) => p.instanceId === "tg-ticket")!;
    expect(chart2.w).toBe(19);
    expect(ticket2.x).toBe(19);
    expect(ticket2.w).toBe(5);
    expect(gridPanesOverlap(chart2, ticket2)).toBe(false);
  });

  it("swaps panes cleanly on center drop without accidental tab nesting", () => {
    const scalper = buildTradeGridFromTemplate("scalper");
    const swapped = moveTradeGridPane(
      scalper,
      "tg-orderbook",
      13,
      13,
      "tg-tape",
    );
    const ob = swapped.find((p) => p.instanceId === "tg-orderbook")!;
    const tape = swapped.find((p) => p.instanceId === "tg-tape")!;
    expect(ob.y).toBe(13);
    expect(ob.h).toBe(11);
    expect(tape.y).toBe(0);
    expect(tape.h).toBe(13);
    expect(getTradePaneTabs(ob)).toHaveLength(1);
    expect(getTradePaneTabs(tape)).toHaveLength(1);
  });

  it("supports manual + tab stacking, focusOrAdd, removal, and round-trip serialization", () => {
    let panes = buildTradeGridFromTemplate("scalper");
    panes = addTabToTradeGridPane(panes, "tg-orderbook", "alerts");
    const ob = panes.find((p) => p.instanceId === "tg-orderbook")!;
    expect(getTradePaneTabs(ob)).toHaveLength(2);
    expect(resolveActiveTradePaneTab(ob).paneId).toBe("alerts");

    panes = focusOrAddTradeGridPane(panes, "orderbook");
    expect(
      resolveActiveTradePaneTab(
        panes.find((p) => p.instanceId === "tg-orderbook")!,
      ).paneId,
    ).toBe("orderbook");

    panes = addTradeGridPane(panes, "live_tv" as never);
    expect(panes.some((p) => String(p.paneId) === "live_tv")).toBe(false);

    const serialized = serializeTradeFluidGridLayout(panes);
    const parsed = parseTradeFluidGridLayout(
      serialized as unknown as Record<string, unknown>,
    );
    expect(parsed).toHaveLength(panes.length);

    // Removing the extra tab returns to a clean single-tab pane
    const alertsTab = getTradePaneTabs(
      panes.find((p) => p.instanceId === "tg-orderbook")!,
    ).find((tb) => tb.paneId === "alerts")!;
    panes = removeTradeGridPaneTab(panes, "tg-orderbook", alertsTab.tabId);
    expect(
      panes.find((p) => p.instanceId === "tg-orderbook")?.tabs,
    ).toBeUndefined();

    // Closing a pane expands adjacent sibling when exact height matches
    const compact = buildTradeGridFromTemplate("compact");
    const closedRight = removeTradeGridPane(compact, "tg-ticket");
    expect(closedRight.some((p) => p.instanceId === "tg-ticket")).toBe(false);
  });
});
