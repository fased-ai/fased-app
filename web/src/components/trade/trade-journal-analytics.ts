import type { JournalEntry } from "../../quantlab-desk";

export type JournalAttributionDimension = "setup" | "tag" | "symbol" | "source";

export type TradeJournalSummary = {
  totalEntries: number;
  closedCount: number;
  wins: number;
  losses: number;
  flats: number;
  winRatePct: number;
  netPnlUsd: number;
  grossProfitUsd: number;
  grossLossUsd: number;
  totalFeesUsd: number;
  profitFactor: number | null;
  expectancyUsd: number;
  avgR: number;
  bestTradeUsd: number;
  worstTradeUsd: number;
  maxDrawdownUsd: number;
  maxDrawdownPct: number;
};

export type EquityCurvePoint = {
  index: number;
  timestamp: number;
  label: string;
  equityUsd: number;
  drawdownUsd: number;
  pnlUsd: number;
  symbol: string;
};

export type CalendarDayBucket = {
  date: string;
  dayOfMonth: string;
  pnlUsd: number;
  count: number;
  wins: number;
  losses: number;
};

export type AttributionRow = {
  key: string;
  trades: number;
  wins: number;
  losses: number;
  winRatePct: number;
  netPnlUsd: number;
  avgR: number;
  profitFactor: number | null;
  feesUsd: number;
};

export type TradeJournalAnalytics = {
  summary: TradeJournalSummary;
  equityCurve: EquityCurvePoint[];
  calendarDays: CalendarDayBucket[];
  bySetup: AttributionRow[];
  byTag: AttributionRow[];
  bySymbol: AttributionRow[];
  bySource: AttributionRow[];
};

export type EquityDrawdownSvgGeometry = {
  width: number;
  height: number;
  equityPath: string;
  areaPath: string;
  drawdownPath: string;
  zeroY: number;
  minEquity: number;
  maxEquity: number;
  maxDrawdownUsd: number;
};

export const JOURNAL_CSV_TEMPLATE = [
  "time,coin,dir,px,sz,closedPnl,fee,setup,tags,notes",
  '2026-12-01 10:00:00,BTC-USDC,Close Long,48200.5,0.5,420.25,4.10,vwap-breakout,"trend, momentum",Strong open drive',
  "2026-12-02 14:30:00,SOL-USDC,Close Short,192.0,10,-115.50,1.20,mean-reversion,mean-rev,Stopped above VWAP",
].join("\n");

export function normalizeJournalEntryOutcome(
  entry: Pick<JournalEntry, "outcome" | "pnlUsd">,
): "WIN" | "LOSS" | "FLAT" {
  const raw = (entry.outcome || "").toUpperCase();
  if (raw.includes("WIN") || raw === "TARGET_HIT") return "WIN";
  if (raw.includes("LOSS") || raw === "STOPPED_OUT") return "LOSS";
  if (raw.includes("FLAT")) return "FLAT";
  if (entry.pnlUsd > 0.0001) return "WIN";
  if (entry.pnlUsd < -0.0001) return "LOSS";
  return "FLAT";
}

function isCountedClosedOutcome(entry: JournalEntry): boolean {
  const raw = (entry.outcome || "").toUpperCase();
  if (raw === "REJECTED" || raw === "OPEN") return false;
  return (
    raw.startsWith("CLOSED") ||
    raw === "TARGET_HIT" ||
    raw === "STOPPED_OUT" ||
    raw === "WIN" ||
    raw === "LOSS" ||
    Math.abs(entry.pnlUsd) > 0.0001 ||
    (entry.exitPrice ?? 0) > 0
  );
}

function formatUtcDateKey(ms: number): string {
  const d = new Date(ms);
  const yyyy = d.getUTCFullYear();
  const mm = String(d.getUTCMonth() + 1).padStart(2, "0");
  const dd = String(d.getUTCDate()).padStart(2, "0");
  return `${yyyy}-${mm}-${dd}`;
}

type Accumulator = {
  trades: number;
  wins: number;
  losses: number;
  grossProfitUsd: number;
  grossLossUsd: number;
  netPnlUsd: number;
  rSum: number;
  feesUsd: number;
};

function addToBucket(
  map: Map<string, Accumulator>,
  key: string,
  entry: JournalEntry,
  kind: "WIN" | "LOSS" | "FLAT",
) {
  const cleanKey = key.trim() || "untagged";
  const cur = map.get(cleanKey) ?? {
    trades: 0,
    wins: 0,
    losses: 0,
    grossProfitUsd: 0,
    grossLossUsd: 0,
    netPnlUsd: 0,
    rSum: 0,
    feesUsd: 0,
  };
  cur.trades += 1;
  if (kind === "WIN") cur.wins += 1;
  if (kind === "LOSS") cur.losses += 1;
  if (entry.pnlUsd > 0) cur.grossProfitUsd += entry.pnlUsd;
  if (entry.pnlUsd < 0) cur.grossLossUsd += Math.abs(entry.pnlUsd);
  cur.netPnlUsd += entry.pnlUsd;
  cur.rSum += entry.pnlR || 0;
  cur.feesUsd += Math.abs(entry.feeUsd ?? 0);
  map.set(cleanKey, cur);
}

function finalizeBuckets(map: Map<string, Accumulator>): AttributionRow[] {
  const rows: AttributionRow[] = [];
  for (const [key, b] of map.entries()) {
    const decided = b.wins + b.losses;
    const profitFactor =
      b.grossLossUsd > 0
        ? b.grossProfitUsd / b.grossLossUsd
        : b.grossProfitUsd > 0
          ? null
          : 0;
    rows.push({
      key,
      trades: b.trades,
      wins: b.wins,
      losses: b.losses,
      winRatePct: decided > 0 ? (b.wins / decided) * 100 : 0,
      netPnlUsd: b.netPnlUsd,
      avgR: b.trades > 0 ? b.rSum / b.trades : 0,
      profitFactor,
      feesUsd: b.feesUsd,
    });
  }
  return rows.sort((a, b) => {
    if (b.netPnlUsd !== a.netPnlUsd) return b.netPnlUsd - a.netPnlUsd;
    if (b.trades !== a.trades) return b.trades - a.trades;
    return a.key.localeCompare(b.key);
  });
}

export function computeTradeJournalAnalytics(
  entries: JournalEntry[],
  anchorNowMs = Date.now(),
): TradeJournalAnalytics {
  const ordered = [...entries].sort(
    (a, b) => (a.createdAt || a.updatedAt) - (b.createdAt || b.updatedAt),
  );

  let closedCount = 0;
  let wins = 0;
  let losses = 0;
  let flats = 0;
  let netPnlUsd = 0;
  let grossProfitUsd = 0;
  let grossLossUsd = 0;
  let totalFeesUsd = 0;
  let rSum = 0;
  let bestTradeUsd = 0;
  let worstTradeUsd = 0;
  let runningEquity = 0;
  let peakEquity = 0;
  let maxDrawdownUsd = 0;
  let maxDrawdownPct = 0;

  const equityCurve: EquityCurvePoint[] = [];
  const dayMap = new Map<
    string,
    { pnlUsd: number; count: number; wins: number; losses: number }
  >();
  const setupMap = new Map<string, Accumulator>();
  const tagMap = new Map<string, Accumulator>();
  const symbolMap = new Map<string, Accumulator>();
  const sourceMap = new Map<string, Accumulator>();

  let latestTs = 0;
  for (const e of ordered) {
    const ts = e.createdAt || e.updatedAt || anchorNowMs;
    if (ts > latestTs) latestTs = ts;
    const fee = Math.abs(e.feeUsd ?? 0);
    totalFeesUsd += fee;
    if (!isCountedClosedOutcome(e)) continue;

    closedCount += 1;
    const kind = normalizeJournalEntryOutcome(e);
    if (kind === "WIN") wins += 1;
    else if (kind === "LOSS") losses += 1;
    else flats += 1;

    netPnlUsd += e.pnlUsd;
    if (e.pnlUsd > 0) grossProfitUsd += e.pnlUsd;
    if (e.pnlUsd < 0) grossLossUsd += Math.abs(e.pnlUsd);
    rSum += e.pnlR || 0;
    if (closedCount === 1 || e.pnlUsd > bestTradeUsd) bestTradeUsd = e.pnlUsd;
    if (closedCount === 1 || e.pnlUsd < worstTradeUsd) worstTradeUsd = e.pnlUsd;

    runningEquity += e.pnlUsd;
    if (runningEquity > peakEquity) peakEquity = runningEquity;
    const dd = peakEquity - runningEquity;
    if (dd > maxDrawdownUsd) {
      maxDrawdownUsd = dd;
      const denom = Math.max(peakEquity, Math.abs(runningEquity), 1);
      maxDrawdownPct = (dd / denom) * 100;
    }

    const dayKey = formatUtcDateKey(ts);
    equityCurve.push({
      index: equityCurve.length,
      timestamp: ts,
      label: dayKey.slice(5),
      equityUsd: runningEquity,
      drawdownUsd: -dd,
      pnlUsd: e.pnlUsd,
      symbol: (e.symbol || "").toUpperCase() || "ASSET",
    });

    const dayBucket = dayMap.get(dayKey) ?? {
      pnlUsd: 0,
      count: 0,
      wins: 0,
      losses: 0,
    };
    dayBucket.pnlUsd += e.pnlUsd;
    dayBucket.count += 1;
    if (kind === "WIN") dayBucket.wins += 1;
    if (kind === "LOSS") dayBucket.losses += 1;
    dayMap.set(dayKey, dayBucket);

    addToBucket(
      setupMap,
      e.setupTag?.trim() || e.scriptId?.trim() || "untagged",
      e,
      kind,
    );
    const entryTags =
      Array.isArray(e.tags) && e.tags.length > 0 ? e.tags : ["untagged"];
    for (const tag of entryTags) {
      addToBucket(tagMap, tag, e, kind);
    }
    addToBucket(
      symbolMap,
      (e.symbol || "").toUpperCase() || "UNKNOWN",
      e,
      kind,
    );
    addToBucket(
      sourceMap,
      (e.source || e.venue || "paper").toLowerCase(),
      e,
      kind,
    );
  }

  const decided = wins + losses;
  const profitFactor =
    grossLossUsd > 0
      ? grossProfitUsd / grossLossUsd
      : grossProfitUsd > 0
        ? null
        : 0;

  // Build 35-day (5 x 7) UTC calendar grid ending on the Sunday of latest active week.
  const endAnchor =
    latestTs > 0 ? Math.max(latestTs, anchorNowMs) : anchorNowMs;
  const endDate = new Date(endAnchor);
  const endUtcMidnight = Date.UTC(
    endDate.getUTCFullYear(),
    endDate.getUTCMonth(),
    endDate.getUTCDate(),
  );
  const utcDay = new Date(endUtcMidnight).getUTCDay(); // 0=Sun..6=Sat
  const daysUntilSunday = (7 - utcDay) % 7;
  const gridEndMs = endUtcMidnight + daysUntilSunday * 86_400_000;
  const calendarDays: CalendarDayBucket[] = [];
  for (let i = 34; i >= 0; i--) {
    const dayMs = gridEndMs - i * 86_400_000;
    const key = formatUtcDateKey(dayMs);
    const b = dayMap.get(key);
    calendarDays.push({
      date: key,
      dayOfMonth: key.slice(8),
      pnlUsd: b?.pnlUsd ?? 0,
      count: b?.count ?? 0,
      wins: b?.wins ?? 0,
      losses: b?.losses ?? 0,
    });
  }

  return {
    summary: {
      totalEntries: ordered.length,
      closedCount,
      wins,
      losses,
      flats,
      winRatePct: decided > 0 ? (wins / decided) * 100 : 0,
      netPnlUsd,
      grossProfitUsd,
      grossLossUsd,
      totalFeesUsd,
      profitFactor,
      expectancyUsd: closedCount > 0 ? netPnlUsd / closedCount : 0,
      avgR: closedCount > 0 ? rSum / closedCount : 0,
      bestTradeUsd,
      worstTradeUsd,
      maxDrawdownUsd,
      maxDrawdownPct,
    },
    equityCurve,
    calendarDays,
    bySetup: finalizeBuckets(setupMap),
    byTag: finalizeBuckets(tagMap),
    bySymbol: finalizeBuckets(symbolMap),
    bySource: finalizeBuckets(sourceMap),
  };
}

export function buildEquityDrawdownSvg(
  series: EquityCurvePoint[],
  width = 560,
  height = 176,
): EquityDrawdownSvgGeometry {
  const padX = 12;
  const padY = 14;
  if (series.length === 0) {
    return {
      width,
      height,
      equityPath: "",
      areaPath: "",
      drawdownPath: "",
      zeroY: height / 2,
      minEquity: 0,
      maxEquity: 0,
      maxDrawdownUsd: 0,
    };
  }

  let minEquity = 0;
  let maxEquity = 0;
  let maxDrawdownUsd = 0;
  for (const pt of series) {
    if (pt.equityUsd < minEquity) minEquity = pt.equityUsd;
    if (pt.equityUsd > maxEquity) maxEquity = pt.equityUsd;
    const ddMag = Math.abs(pt.drawdownUsd);
    if (ddMag > maxDrawdownUsd) maxDrawdownUsd = ddMag;
  }
  const span = Math.max(1e-6, maxEquity - minEquity);
  const innerW = Math.max(1, width - padX * 2);
  const innerH = Math.max(1, height - padY * 2);
  const ddBandH = Math.max(18, Math.round(innerH * 0.25));

  const mapX = (i: number) =>
    series.length === 1 ? width / 2 : padX + (i / (series.length - 1)) * innerW;
  const mapY = (val: number) => padY + (1 - (val - minEquity) / span) * innerH;
  const mapDdY = (ddUsd: number) => {
    if (maxDrawdownUsd <= 0) return height - padY;
    const ratio = Math.min(1, Math.abs(ddUsd) / maxDrawdownUsd);
    return height - padY - ratio * ddBandH;
  };

  const zeroY = mapY(0);
  const eqPoints = series.map(
    (pt, i) => `${mapX(i).toFixed(1)},${mapY(pt.equityUsd).toFixed(1)}`,
  );
  const ddPoints = series.map(
    (pt, i) => `${mapX(i).toFixed(1)},${mapDdY(pt.drawdownUsd).toFixed(1)}`,
  );

  const firstX = mapX(0).toFixed(1);
  const lastX = mapX(series.length - 1).toFixed(1);
  const equityPath = `M ${eqPoints.join(" L ")}`;
  const areaPath = `${equityPath} L ${lastX},${zeroY.toFixed(1)} L ${firstX},${zeroY.toFixed(1)} Z`;
  const drawdownPath = `M ${ddPoints.join(" L ")}`;

  return {
    width,
    height,
    equityPath,
    areaPath,
    drawdownPath,
    zeroY,
    minEquity,
    maxEquity,
    maxDrawdownUsd,
  };
}

export function downloadJournalCsvTemplate() {
  if (typeof document === "undefined" || typeof URL === "undefined") return;
  const blob = new Blob([JOURNAL_CSV_TEMPLATE], {
    type: "text/csv;charset=utf-8",
  });
  const href = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = href;
  link.download = "fased-journal-template.csv";
  document.body.appendChild(link);
  link.click();
  document.body.removeChild(link);
  window.setTimeout(() => URL.revokeObjectURL(href), 1000);
}
