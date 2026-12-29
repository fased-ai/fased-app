import { describe, expect, it } from "vitest";
import type { JournalEntry } from "../../quantlab-desk";
import {
  buildEquityDrawdownSvg,
  buildMonthCalendar,
  classifyJournalEntryMode,
  computeIdeaRiskReward,
  computeTradeJournalAnalytics,
  exportJournalCsv,
  paperCsv,
  formatJournalPrice,
  formatJournalQuantity,
  formatJournalR,
  hasDefinedRisk,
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
  it("preserves partial BTC closes without rounding them to zero", () => {
    expect([0.00001, 0.00004, 0.00025].map(formatJournalQuantity)).toEqual([
      "0.00001",
      "0.00004",
      "0.00025",
    ]);
    expect(formatJournalQuantity(120.00005)).toBe("120.00005");
    expect(formatJournalQuantity(0.00000001)).toBe("0.00000001");
  });
  it("computes journal KPIs, equity/drawdown curve, calendar heatmap, and attribution", () => {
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
    expect(csv).toContain("id,time,closedAt,source,venue,symbol");
    expect(csv).toContain("stopPrice,targetPrice");
    expect(csv).toContain("SOL");
  });

  it("renders drawdown downward from baseline and excludes No-SL trades from avgR/rHistogram", () => {
    const geom = buildEquityDrawdownSvg([
      {
        index: 0,
        timestamp: 1,
        label: "12-01",
        equityUsd: 500,
        drawdownUsd: 0,
        pnlUsd: 500,
        symbol: "BTC",
      },
      {
        index: 1,
        timestamp: 2,
        label: "12-02",
        equityUsd: 200,
        drawdownUsd: -300,
        pnlUsd: -300,
        symbol: "ETH",
      },
    ]);
    const ddCoords = geom.drawdownPath
      .replace(/^M\s+/, "")
      .split(/\s+L\s+/)
      .map((pair) => Number(pair.split(",")[1]));
    expect(ddCoords).toHaveLength(2);
    // SVG y increases downward: deeper drawdown MUST have a LARGER y than zero drawdown.
    expect(ddCoords[1]).toBeGreaterThan(ddCoords[0]);
    expect(ddCoords[0]).toBeCloseTo(geom.drawdownBaseY, 1);

    const noSlEntry = makeEntry({
      id: "no-sl",
      stopPrice: 0,
      riskUsd: 0,
      initialRiskUsd: 0,
      pnlUsd: 400,
      pnlR: 0,
    });
    const breakevenSlEntry = makeEntry({
      id: "be-sl",
      stopPrice: 49500,
      riskUsd: 500,
      initialRiskUsd: 500,
      pnlUsd: 0,
      pnlR: 0,
    });
    const winSlEntry = makeEntry({
      id: "win-sl",
      stopPrice: 49500,
      riskUsd: 500,
      initialRiskUsd: 500,
      pnlUsd: 1000,
      pnlR: 2,
    });
    expect(hasDefinedRisk(noSlEntry)).toBe(false);
    expect(formatJournalR(noSlEntry)).toBe("No SL");
    expect(hasDefinedRisk(breakevenSlEntry)).toBe(true);
    expect(formatJournalR(breakevenSlEntry)).toBe("+0.00R");

    const analytics = computeTradeJournalAnalytics([
      noSlEntry,
      breakevenSlEntry,
      winSlEntry,
    ]);
    expect(analytics.summary.closedCount).toBe(3);
    expect(analytics.summary.rTradeCount).toBe(2);
    // Average across 0R and +2R stopped trades only = +1.0R (No SL trade excluded).
    expect(analytics.summary.avgR).toBeCloseTo(1.0, 4);
    const totalRBinCount = analytics.rHistogram.reduce(
      (sum, b) => sum + b.count,
      0,
    );
    expect(totalRBinCount).toBe(2);
  });

  it("classifies live vs paper journal entries and computes idea R:R ratios cleanly", () => {
    expect(
      classifyJournalEntryMode({
        source: "paper",
        mode: "paper",
        venue: "hyperliquid",
      }),
    ).toBe("paper");
    expect(
      classifyJournalEntryMode({
        source: "replay",
        mode: "manual",
        venue: "hyperliquid",
      }),
    ).toBe("replay");
    expect(
      classifyJournalEntryMode({
        source: "hyperliquid",
        mode: "live",
        venue: "hyperliquid",
      }),
    ).toBe("live");
    expect(
      classifyJournalEntryMode({
        source: "lighter",
        mode: "live",
        venue: "lighter",
      }),
    ).toBe("live");

    expect(computeIdeaRiskReward(100, 130, 90, "long")).toBeCloseTo(3.0, 4);
    expect(computeIdeaRiskReward(100, 75, 110, "short")).toBeCloseTo(2.5, 4);
    expect(computeIdeaRiskReward(100, 90, 95, "long")).toBeNull();
    expect(computeIdeaRiskReward(100, 0, 90, "long")).toBeNull();
  });
});

it("keeps test, observed and manual journal history outside Live", () => {
  for (const mode of ["testnet", "devnet", "amoy"]) {
    expect(
      classifyJournalEntryMode({ source: "lighter", mode, venue: "lighter" }),
    ).toBe("testnet");
  }
  for (const mode of ["", "manual", "unknown"])
    expect(
      classifyJournalEntryMode({ source: "csv", mode, venue: "lighter" }),
    ).toBe("observed");
});

it("withholds incomplete, stale and mixed Live margin totals", async () => {
  const { liveUnrealized } = await import("./useLiveMargin");
  const now = 1700000000000;
  const row = { mode: "live", asOfMs: now - 60_000 };
  const snapshot = {
    venues: [row],
    unrealizedPnlUsd: -4,
  } as import("../../trade-engine").PortfolioDrawdownStatus;
  expect(liveUnrealized(snapshot, now)).toBe(-4);
  expect(liveUnrealized(snapshot, now + 1)).toBeUndefined();
  expect(liveUnrealized({ ...snapshot, venues: [] }, now)).toBeUndefined();
  for (const mode of ["paper", "testnet"])
    expect(
      liveUnrealized(
        {
          ...snapshot,
          venues: [...snapshot.venues!, { ...snapshot.venues![0], mode }],
        },
        now,
      ),
    ).toBeUndefined();
});
it("exports Paper changes independently of the Journal page, preserving precision and receipt links", () => {
  const csv = paperCsv({
    openingUsd: 200,
    calculatedUsd: 199.996546,
    closingUsd: 199.996546,
    rows: [
      {
        kind: "close",
        id: "fill-1",
        time: 1798342028,
        position: "p-1",
        symbol: "=sum(1)",
        side: "buy",
        quantity: 0.0001,
        remaining: 0,
        grossUsd: -0.002,
        feeUsd: 0.001454,
        cashChangeUsd: -0.003454,
        unpostedDifferenceUsd: -0.004923,
        issue: "Check recorded P&L",
      },
    ],
  });
  expect(csv).toContain("fill-1,p-1,,'=sum(1)");
  expect(csv).toContain("-0.002,0.001454,-0.003454,,-0.004923");
  expect(csv.split("\n").every((x) => x.split(",").length === 17)).toBe(true);
  expect(csv).toContain("199.996546");
});

it("uses the selected account network for Journal, never an implicit live fallback", async () => {
  const { journalAccountScope } = await import("./trade-journal-analytics");
  expect(journalAccountScope("paper")).toBe("paper");
  expect(journalAccountScope("venue:a", "testnet")).toBe("testnet");
  expect(journalAccountScope("@wallet:x", "devnet")).toBe("testnet");
  expect(journalAccountScope("venue:b", "mainnet")).toBe("live");
  expect(journalAccountScope("@wallet:y", "mainnet-beta")).toBe("live");
  expect(journalAccountScope("venue:unavailable")).toBeUndefined();
});

it("keeps gross Polymarket rows visible without treating missing fees as zero", () => {
  const gross = makeEntry({
    id: "poly_ab",
    source: "polymarket",
    venue: "polymarket",
    cycleId: "polymarket_roundtrip",
    feeUsd: undefined,
    pnlUsd: 50,
    mode: "live",
  });
  const net = makeEntry({
    id: "csv_b",
    source: "polymarket",
    venue: "polymarket",
    cycleId: "csv_import",
    feeUsd: 0,
    pnlUsd: -3,
    outcome: "CLOSED_LOSS",
    mode: "live",
  });
  const rows = [gross, net];
  const [header, grossRow, netRow] = exportJournalCsv(rows).split("\n");
  const feeIndex = header.split(",").indexOf("feeUsd");
  // Tags include quoted commas after the numeric columns.
  expect(header.endsWith(",pnlBasis")).toBe(true);
  expect(grossRow.endsWith(",gross")).toBe(true);
  expect(grossRow.split(",", feeIndex + 1)[feeIndex]).toBe("");
  expect(netRow.split(",", feeIndex + 1)[feeIndex]).toBe("0");
  const a = computeTradeJournalAnalytics(rows);
  expect.soft(a.summary.netPnlUsd).toBe(-3);
  expect.soft(a.summary.closedCount).toBe(1);
  expect.soft(a.equityCurve).toHaveLength(1);
  expect(buildMonthCalendar(rows, 2026, 11)).toMatchObject({
    totalTrades: 1,
    totalPnlUsd: -3,
  });
});
