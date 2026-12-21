import { describe, expect, it } from "vitest";
import {
  defaultTradeWorkspaceConfig,
  ensureTilesForLayout,
  layoutTileCount,
  parseTradeWorkspaceConfig,
  type Candle,
  type EconomicCalendarEvent,
} from "../../market-data";
import type { IntelEvent } from "../../news";
import {
  computeSimpleSMCMarkers,
  filterChartIntelEvents,
  filterEconomicCalendarEvents,
  getTradePaneCatalogEntry,
  getTradeTerminalTemplate,
  isNewsBridgePaneId,
  MAX_TRADE_CHART_TILES,
  resolveDockDropAction,
  TRADE_GRID_LAYOUTS,
  TRADE_PANE_CATALOG,
  TRADE_TERMINAL_TEMPLATES,
} from "./trade-terminal-templates";

describe("PR 6D modular trade terminal templates & overlays", () => {
  it("defines 5 terminal templates and 21 single-word pane labels", () => {
    expect(TRADE_TERMINAL_TEMPLATES.map((t) => t.id)).toEqual([
      "compact",
      "scalper",
      "macro",
      "multi_chart",
      "ai_bots",
    ]);
    expect(getTradeTerminalTemplate("scalper").modular).toBe(true);
    expect(getTradeTerminalTemplate("compact").modular).toBe(false);
    expect(getTradePaneCatalogEntry("orderflow")?.labelKey).toBe("Market");
    const scalper = getTradeTerminalTemplate("scalper");
    expect(scalper.columns[1].stacks.map((s) => s.panes)).toEqual([
      ["orderbook"],
      ["tape"],
    ]);
    expect(scalper.columns[2].stacks[0].panes).toContain("orderflow");
    expect(scalper.columns[2].stacks[0].panes).toContain("watchlist");
    expect(TRADE_PANE_CATALOG.length).toBeGreaterThanOrEqual(20);
    for (const entry of TRADE_PANE_CATALOG) {
      expect(entry.labelKey.includes(" ")).toBe(false);
      expect(getTradePaneCatalogEntry(entry.id)?.id).toBe(entry.id);
    }
    expect(isNewsBridgePaneId("news_wire")).toBe(true);
    expect(isNewsBridgePaneId("live_tv" as never)).toBe(false);
    expect(isNewsBridgePaneId("orderbook")).toBe(false);
  });

  it("blocks cross-group tab nesting on drag while allowing swaps, splits, and same-group reorder", () => {
    // Reorder tabs within the same group is allowed.
    expect(
      resolveDockDropAction({
        kind: "tab",
        position: "center",
        sameGroup: true,
        sourcePanelCount: 2,
      }),
    ).toBe("allow");
    // Dropping onto another group's tab bar or header space is blocked (use pane `+` icon to add tabs).
    expect(
      resolveDockDropAction({
        kind: "tab",
        position: "center",
        sameGroup: false,
        sourcePanelCount: 1,
      }),
    ).toBe("block");
    expect(
      resolveDockDropAction({
        kind: "header_space",
        position: "center",
        sameGroup: false,
        sourcePanelCount: 1,
      }),
    ).toBe("block");
    // Dropping onto left/right/top/bottom splits into an independent slot.
    for (const pos of ["left", "right", "top", "bottom"]) {
      expect(
        resolveDockDropAction({
          kind: "content",
          position: pos,
          sameGroup: false,
          sourcePanelCount: 1,
        }),
      ).toBe("allow");
    }
    // Center drop on another pane swaps 1:1 when solo, or splits beside when pulled from a tabbed group.
    expect(
      resolveDockDropAction({
        kind: "content",
        position: "center",
        sameGroup: false,
        sourcePanelCount: 1,
      }),
    ).toBe("swap_groups");
    expect(
      resolveDockDropAction({
        kind: "content",
        position: "center",
        sameGroup: false,
        sourcePanelCount: 2,
      }),
    ).toBe("split_right");
    // Outer layout edge splits are always allowed.
    expect(
      resolveDockDropAction({
        kind: "edge",
        position: "right",
        sameGroup: false,
        sourcePanelCount: 1,
      }),
    ).toBe("allow");
  });

  it("expands chart grid capacity to 18 tiles (6x3)", () => {
    expect(MAX_TRADE_CHART_TILES).toBe(18);
    expect(layoutTileCount("6x3")).toBe(18);
    expect(
      TRADE_GRID_LAYOUTS.some((g) => g.id === "6x3" && g.count === 18),
    ).toBe(true);
    const padded = ensureTilesForLayout([], "6x3");
    expect(padded).toHaveLength(18);
    // All 18 default chart tiles must be unique and available on both Hyperliquid Mainnet and Testnet.
    const syms = padded.map((tile) => tile.symbol);
    expect(new Set(syms).size).toBe(18);
    expect(syms).not.toContain("LINK");
    expect(syms).not.toContain("XRP");
  });

  it("round-trips terminalTemplate, 6x3 layout, and new chart overlay flags", () => {
    const base = defaultTradeWorkspaceConfig();
    base.layout = "6x3";
    base.terminalTemplate = "scalper";
    base.tiles = ensureTilesForLayout(base.tiles, "6x3");
    base.tiles[0].overlays = {
      positions: false,
      openOrders: false,
      tpSl: false,
      closedTrades: true,
      newsMode: "breaking",
      economicCalendar: true,
      calendarImpact: "high",
      smcStructure: true,
      volumeProfile: "session",
    };
    const parsed = parseTradeWorkspaceConfig(JSON.stringify(base));
    expect(parsed.layout).toBe("6x3");
    expect(parsed.terminalTemplate).toBe("scalper");
    expect(parsed.tiles).toHaveLength(18);
    expect(parsed.tiles[0].overlays?.positions).toBe(false);
    expect(parsed.tiles[0].overlays?.openOrders).toBe(false);
    expect(parsed.tiles[0].overlays?.tpSl).toBe(false);
    expect(parsed.tiles[0].overlays?.closedTrades).toBe(true);
    expect(parsed.tiles[0].overlays?.newsMode).toBe("breaking");
    expect(parsed.tiles[0].overlays?.calendarImpact).toBe("high");
    expect(parsed.tiles[0].overlays?.smcStructure).toBe(true);
  });

  it("filters chart news pins and economic calendar impact cleanly", () => {
    const evs: IntelEvent[] = [
      {
        id: "e1",
        sourceId: "src-1",
        title: "BTC ETF inflows jump",
        sourceName: "Wire",
        category: "crypto",
        url: "https://example.com/1",
        region: "global",
        lat: 0,
        lon: 0,
        urgency: 0.9,
        sentiment: "bullish",
        confidence: 0.9,
        scoreProvider: "heuristic",
        verified: true,
        untrusted: false,
        lane: "fast",
        publishedAt: 1700000100,
        ingestedAt: 1700000100,
        tickers: ["BTC"],
      },
      {
        id: "e2",
        sourceId: "src-1",
        title: "BTC quiet range update",
        sourceName: "Wire",
        category: "crypto",
        url: "https://example.com/2",
        region: "global",
        lat: 0,
        lon: 0,
        urgency: 0.2,
        sentiment: "neutral",
        confidence: 0.5,
        scoreProvider: "heuristic",
        verified: true,
        untrusted: false,
        lane: "broad",
        publishedAt: 1700000200,
        ingestedAt: 1700000200,
        tickers: ["BTC"],
      },
      {
        id: "e3",
        sourceId: "src-1",
        title: "NVDA datacenter guidance surprise",
        sourceName: "Wire",
        category: "equities",
        url: "https://example.com/3",
        region: "us",
        lat: 0,
        lon: 0,
        urgency: 0.95,
        sentiment: "bearish",
        confidence: 0.9,
        scoreProvider: "heuristic",
        verified: true,
        untrusted: false,
        lane: "fast",
        publishedAt: 1700000300,
        ingestedAt: 1700000300,
        tickers: ["NVDA"],
      },
    ];
    expect(filterChartIntelEvents(evs, "BTC", "off")).toHaveLength(0);
    expect(
      filterChartIntelEvents(evs, "BTC", "symbol").map((e) => e.id),
    ).toEqual(["e2", "e1"]);
    expect(
      filterChartIntelEvents(evs, "BTC", "breaking").map((e) => e.id),
    ).toEqual(["e1"]);
    expect(
      filterChartIntelEvents(evs, "ETH", "breaking").map((e) => e.id),
    ).toEqual(["e1", "e3"]);
    expect(filterChartIntelEvents(evs, "BTC", "all")).toHaveLength(3);

    const cal: EconomicCalendarEvent[] = [
      {
        id: "c1",
        title: "US CPI",
        shortLabel: "CPI",
        country: "US",
        category: "inflation",
        impact: "high",
        time: 1700001000,
      },
      {
        id: "c2",
        title: "Housing Starts",
        shortLabel: "HOUS",
        country: "US",
        category: "housing",
        impact: "medium",
        time: 1700002000,
      },
    ];
    expect(filterEconomicCalendarEvents(cal, "all")).toHaveLength(2);
    expect(filterEconomicCalendarEvents(cal, "high").map((c) => c.id)).toEqual([
      "c1",
    ]);
  });

  it("detects causal BOS and CHoCH structure markers without lookahead", () => {
    const prices = [
      100, 102, 105, 110, 106, 103, 101, 104, 108, 112, 115, 111, 107, 103, 98,
      95,
    ];
    const candles: Candle[] = prices.map((close, idx) => ({
      time: 1700000000 + idx * 3600,
      open: close - 0.5,
      high: close + 1,
      low: close - 1,
      close,
      volume: 100,
    }));
    const markers = computeSimpleSMCMarkers(candles, 2);
    expect(markers.length).toBeGreaterThanOrEqual(2);
    expect(
      markers.some((m) => m.direction === "bull" && m.kind === "BOS"),
    ).toBe(true);
    expect(
      markers.some((m) => m.direction === "bear" && m.kind === "CHoCH"),
    ).toBe(true);
  });
});
