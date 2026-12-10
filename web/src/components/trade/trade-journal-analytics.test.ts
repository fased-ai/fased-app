import { describe, expect, it } from "vitest";
import type { JournalEntry } from "../../quantlab-desk";
import {
  buildEquityDrawdownSvg,
  buildMonthCalendar,
  computeTradeJournalAnalytics,
  exportJournalCsv,
  formatJournalPrice,
  JOURNAL_CSV_TEMPLATE,
  normalizeJournalEntryOutcome,
} from "./trade-journal-analytics";

function makeEntry(overrides: Partial<JournalEntry>): JournalEntry {
  return {
    id: "j_1",
    cycleId: "c_1",
    seat: "csv",
    source: "csv",
    venue: "hyperliquid",
    symbol: "BTC",
    scriptId: "vwap-breakout",
    side: "BUY",
    mode: "imported",
    outcome: "CLOSED_WIN",
    score: 8,
    entryPrice: 50000,
    stopPrice: 49500,
    targetPrice: 51500,
    exitPrice: 51000,
    quantity: 1,
    riskUsd: 500,
    feeUsd: 4,
    pnlUsd: 500,
    pnlR: 1,
    expectedAvgR: 1,
    riskCheck: "PASS",
    skepticVerdict: "PASS",
    setupTag: "vwap-breakout",
    tags: ["trend", "london"],
    createdAt: Date.UTC(2026, 11, 1, 12, 0, 0),
    updatedAt: Date.UTC(2026, 11, 1, 12, 0, 0),
    ...overrides,
  };
}

describe("trade-journal-analytics", () => {
  it("computes Tradervue KPIs, equity/drawdown curve, calendar heatmap, and attribution", () => {
    const entries: JournalEntry[] = [
      makeEntry({
        id: "j1",
        symbol: "BTC",
        source: "hyperliquid",
        setupTag: "vwap-breakout",
        tags: ["trend", "open-drive"],
        outcome: "CLOSED_WIN",
        pnlUsd: 600,
        pnlR: 1.5,
        feeUsd: 5,
        createdAt: Date.UTC(2026, 11, 1, 10, 0, 0),
      }),
      makeEntry({
        id: "j2",
        symbol: "SOL",
        source: "solana",
        setupTag: "mean-reversion",
        tags: ["fade"],
        outcome: "CLOSED_LOSS",
        pnlUsd: -200,
        pnlR: -0.5,
        feeUsd: 2,
        createdAt: Date.UTC(2026, 11, 1, 15, 0, 0),
      }),
      makeEntry({
        id: "j3",
        symbol: "ETH",
        source: "csv",
        setupTag: "vwap-breakout",
        tags: ["trend"],
        outcome: "CLOSED_WIN",
        pnlUsd: 400,
        pnlR: 1.0,
        feeUsd: 3,
        createdAt: Date.UTC(2026, 11, 3, 9, 0, 0),
      }),
      makeEntry({
        id: "j4",
        symbol: "BTC",
        source: "desk",
        setupTag: "rejected-skip",
        tags: [],
        outcome: "REJECTED",
        pnlUsd: 0,
        pnlR: 0,
        feeUsd: 0,
        exitPrice: 0,
        createdAt: Date.UTC(2026, 11, 3, 12, 0, 0),
      }),
    ];

    const analytics = computeTradeJournalAnalytics(
      entries,
      Date.UTC(2026, 11, 5, 12, 0, 0),
    );

    expect(analytics.summary.totalEntries).toBe(4);
    expect(analytics.summary.closedCount).toBe(3);
    expect(analytics.summary.wins).toBe(2);
    expect(analytics.summary.losses).toBe(1);
    expect(analytics.summary.winRatePct).toBeCloseTo(66.67, 1);
    expect(analytics.summary.netPnlUsd).toBe(800);
    expect(analytics.summary.grossProfitUsd).toBe(1000);
    expect(analytics.summary.grossLossUsd).toBe(200);
    expect(analytics.summary.profitFactor).toBeCloseTo(5, 3);
    expect(analytics.summary.totalFeesUsd).toBe(10);
    expect(analytics.summary.maxDrawdownUsd).toBe(200);

    expect(analytics.equityCurve.map((p) => p.equityUsd)).toEqual([
      600, 400, 800,
    ]);
    expect(analytics.calendarDays).toHaveLength(35);
    const dec1 = analytics.calendarDays.find((d) => d.date === "2026-12-01");
    expect(dec1).toMatchObject({ pnlUsd: 400, count: 2, wins: 1, losses: 1 });

    expect(analytics.bySetup[0]).toMatchObject({
      key: "vwap-breakout",
      trades: 2,
      netPnlUsd: 1000,
    });
    expect(analytics.byTag.find((r) => r.key === "trend")?.netPnlUsd).toBe(
      1000,
    );
    expect(analytics.bySource.map((r) => r.key)).toContain("hyperliquid");
    expect(analytics.bySource.map((r) => r.key)).toContain("solana");
  });

  it("builds SVG paths cleanly and exposes CSV template", () => {
    const geom = buildEquityDrawdownSvg([
      {
        index: 0,
        timestamp: 1,
        label: "12-01",
        equityUsd: 250,
        drawdownUsd: 0,
        pnlUsd: 250,
        symbol: "BTC",
      },
      {
        index: 1,
        timestamp: 2,
        label: "12-02",
        equityUsd: 100,
        drawdownUsd: -150,
        pnlUsd: -150,
        symbol: "ETH",
      },
    ]);
    expect(geom.equityPath.startsWith("M ")).toBe(true);
    expect(geom.areaPath.endsWith(" Z")).toBe(true);
    expect(geom.drawdownPath.startsWith("M ")).toBe(true);
    expect(geom.maxDrawdownUsd).toBe(150);
    expect(JOURNAL_CSV_TEMPLATE).toContain("closedPnl");
    expect(normalizeJournalEntryOutcome({ outcome: "", pnlUsd: -5 })).toBe(
      "LOSS",
    );
  });

  it("formats sub-penny prices, anchors drawdown pct, builds R/UTC stats, calendar, and CSV", () => {
    expect(formatJournalPrice(0.00004215)).toBe("0.00004215");
    expect(formatJournalPrice(0.0567)).toBe("0.0567");
    expect(formatJournalPrice(47460.5)).toBe("47,460.50");

    const singleLoss = computeTradeJournalAnalytics([
      makeEntry({
        id: "loss1",
        outcome: "CLOSED_LOSS",
        pnlUsd: -500,
        pnlR: -1.25,
        maeUsd: 550,
        mfeUsd: 120,
        createdAt: Date.UTC(2026, 11, 10, 14, 0, 0),
      }),
    ]);
    expect(singleLoss.summary.maxDrawdownUsd).toBe(500);
    expect(singleLoss.summary.maxDrawdownPct).toBeCloseTo(5, 3);
    expect(singleLoss.summary.avgMaeUsd).toBe(550);
    expect(singleLoss.summary.avgMfeUsd).toBe(120);
    expect(
      singleLoss.rHistogram.find((b) => b.label === "-2R..-1R")?.count,
    ).toBe(1);
    expect(singleLoss.byHourUtc[14]?.trades).toBe(1);

    const cal = buildMonthCalendar(
      [
        makeEntry({
          id: "c1",
          pnlUsd: 350,
          createdAt: Date.UTC(2026, 11, 15, 11, 0, 0),
        }),
      ],
      2026,
      11,
    );
    expect(cal.days).toHaveLength(42);
    expect(cal.totalTrades).toBe(1);
    expect(cal.totalPnlUsd).toBe(350);

    const csv = exportJournalCsv([makeEntry({ id: "csv1", symbol: "SOL" })]);
    expect(csv).toContain("time,closedAt,venue,symbol");
    expect(csv).toContain("SOL");
  });
});
