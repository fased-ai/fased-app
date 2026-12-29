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
  rTradeCount: number;
  avgMaeUsd: number;
  avgMfeUsd: number;
  longestWinStreak: number;
  longestLossStreak: number;
  bestTradeUsd: number;
  worstTradeUsd: number;
  maxDrawdownUsd: number;
  maxDrawdownPct: number;
};

export type RHistogramBucket = {
  label: string;
  count: number;
  netPnlUsd: number;
};

export type HourUtcBucket = {
  hour: number;
  label: string;
  trades: number;
  wins: number;
  losses: number;
  netPnlUsd: number;
};

export type MonthCalendarDay = CalendarDayBucket & {
  inMonth: boolean;
};

export type MonthCalendarGrid = {
  year: number;
  monthIndex: number;
  label: string;
  totalPnlUsd: number;
  totalTrades: number;
  days: MonthCalendarDay[];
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
  rTradeCount: number;
  profitFactor: number | null;
  feesUsd: number;
};

export type TradeJournalAnalytics = {
  summary: TradeJournalSummary;
  equityCurve: EquityCurvePoint[];
  calendarDays: CalendarDayBucket[];
  rHistogram: RHistogramBucket[];
  byHourUtc: HourUtcBucket[];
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
  drawdownBaseY: number;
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

export function hasDefinedRisk(
  entry: Pick<JournalEntry, "initialRiskUsd" | "riskUsd" | "stopPrice">,
): boolean {
  return (
    (entry.initialRiskUsd ?? 0) > 0 ||
    (entry.riskUsd ?? 0) > 0 ||
    (entry.stopPrice ?? 0) > 0
  );
}

export function formatJournalR(
  entry: Pick<
    JournalEntry,
    "initialRiskUsd" | "riskUsd" | "stopPrice" | "pnlR"
  >,
  noSlLabel = "No SL",
): string {
  if (!hasDefinedRisk(entry)) return noSlLabel;
  const r = Number.isFinite(entry.pnlR) ? entry.pnlR : 0;
  return `${r >= 0 ? "+" : ""}${r.toFixed(2)}R`;
}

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

export function isGrossOnly(entry: JournalEntry): boolean {
  return (
    entry.source === "polymarket" && entry.cycleId === "polymarket_roundtrip"
  );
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
  rCount: number;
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
    rCount: 0,
    feesUsd: 0,
  };
  cur.trades += 1;
  if (kind === "WIN") cur.wins += 1;
  if (kind === "LOSS") cur.losses += 1;
  if (entry.pnlUsd > 0) cur.grossProfitUsd += entry.pnlUsd;
  if (entry.pnlUsd < 0) cur.grossLossUsd += Math.abs(entry.pnlUsd);
  cur.netPnlUsd += entry.pnlUsd;
  if (hasDefinedRisk(entry)) {
    cur.rSum += entry.pnlR || 0;
    cur.rCount += 1;
  }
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
      avgR: b.rCount > 0 ? b.rSum / b.rCount : 0,
      rTradeCount: b.rCount,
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

const journalQuantity = new Intl.NumberFormat("en-US", {
  useGrouping: false,
  maximumSignificantDigits: 15,
});

export function formatJournalQuantity(quantity: number): string {
  return Number.isFinite(quantity) ? journalQuantity.format(quantity) : "—";
}

export function formatJournalPrice(price: number): string {
  if (!Number.isFinite(price) || price === 0) return "0";
  const abs = Math.abs(price);
  if (abs >= 1000) {
    return price.toLocaleString("en-US", {
      minimumFractionDigits: 2,
      maximumFractionDigits: 2,
    });
  }
  if (abs >= 1) return price.toFixed(2);
  if (abs >= 0.01) return price.toFixed(4);
  const decimals = Math.min(10, Math.max(4, Math.floor(-Math.log10(abs)) + 4));
  return price.toFixed(decimals).replace(/(\.\d*?[1-9])0+$/, "$1");
}

export function computeTradeJournalAnalytics(
  entries: JournalEntry[],
  anchorNowMs = Date.now(),
  startingEquityUsd = 10000,
): TradeJournalAnalytics {
  const ordered = [...entries].sort(
    (a, b) =>
      (a.closedAt || a.createdAt || a.updatedAt) -
      (b.closedAt || b.createdAt || b.updatedAt),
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
  let rTradeCount = 0;
  let maeSum = 0;
  let maeCount = 0;
  let mfeSum = 0;
  let mfeCount = 0;
  let curWinStreak = 0;
  let curLossStreak = 0;
  let longestWinStreak = 0;
  let longestLossStreak = 0;
  let bestTradeUsd = 0;
  let worstTradeUsd = 0;
  let runningEquity = 0;
  const anchorEquity = startingEquityUsd > 0 ? startingEquityUsd : 10000;
  let accountPeak = anchorEquity;
  let maxDrawdownUsd = 0;
  let maxDrawdownPct = 0;

  const rBins: RHistogramBucket[] = [
    { label: "< -2R", count: 0, netPnlUsd: 0 },
    { label: "-2R..-1R", count: 0, netPnlUsd: 0 },
    { label: "-1R..0R", count: 0, netPnlUsd: 0 },
    { label: "0R..1R", count: 0, netPnlUsd: 0 },
    { label: "1R..2R", count: 0, netPnlUsd: 0 },
    { label: ">= 2R", count: 0, netPnlUsd: 0 },
  ];
  const hourBuckets: HourUtcBucket[] = Array.from(
    { length: 24 },
    (_, hour) => ({
      hour,
      label: `${String(hour).padStart(2, "0")}:00`,
      trades: 0,
      wins: 0,
      losses: 0,
      netPnlUsd: 0,
    }),
  );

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
    if (isGrossOnly(e)) continue;
    const ts = e.closedAt || e.createdAt || e.updatedAt || anchorNowMs;
    if (ts > latestTs) latestTs = ts;
    const fee = e.feeUsd ?? 0;
    totalFeesUsd += fee;
    if (!isCountedClosedOutcome(e)) continue;

    closedCount += 1;
    const kind = normalizeJournalEntryOutcome(e);
    if (kind === "WIN") {
      wins += 1;
      curWinStreak += 1;
      curLossStreak = 0;
      if (curWinStreak > longestWinStreak) longestWinStreak = curWinStreak;
    } else if (kind === "LOSS") {
      losses += 1;
      curLossStreak += 1;
      curWinStreak = 0;
      if (curLossStreak > longestLossStreak) longestLossStreak = curLossStreak;
    } else {
      flats += 1;
    }

    netPnlUsd += e.pnlUsd;
    if (e.pnlUsd > 0) grossProfitUsd += e.pnlUsd;
    if (e.pnlUsd < 0) grossLossUsd += Math.abs(e.pnlUsd);
    const hasRisk = hasDefinedRisk(e);
    if (hasRisk) {
      const r = Number.isFinite(e.pnlR) ? e.pnlR : 0;
      rSum += r;
      rTradeCount += 1;
      const binIdx =
        r < -2 ? 0 : r < -1 ? 1 : r < 0 ? 2 : r < 1 ? 3 : r < 2 ? 4 : 5;
      rBins[binIdx].count += 1;
      rBins[binIdx].netPnlUsd += e.pnlUsd;
    }
    if (
      typeof e.maeUsd === "number" &&
      Number.isFinite(e.maeUsd) &&
      e.maeUsd > 0
    ) {
      maeSum += e.maeUsd;
      maeCount += 1;
    }
    if (
      typeof e.mfeUsd === "number" &&
      Number.isFinite(e.mfeUsd) &&
      e.mfeUsd > 0
    ) {
      mfeSum += e.mfeUsd;
      mfeCount += 1;
    }

    const hr = new Date(ts).getUTCHours();
    if (hourBuckets[hr]) {
      hourBuckets[hr].trades += 1;
      if (kind === "WIN") hourBuckets[hr].wins += 1;
      if (kind === "LOSS") hourBuckets[hr].losses += 1;
      hourBuckets[hr].netPnlUsd += e.pnlUsd;
    }

    if (closedCount === 1 || e.pnlUsd > bestTradeUsd) bestTradeUsd = e.pnlUsd;
    if (closedCount === 1 || e.pnlUsd < worstTradeUsd) worstTradeUsd = e.pnlUsd;

    runningEquity += e.pnlUsd;
    const accountCur = anchorEquity + runningEquity;
    if (accountCur > accountPeak) accountPeak = accountCur;
    const dd = Math.max(0, accountPeak - accountCur);
    if (dd > maxDrawdownUsd) {
      maxDrawdownUsd = dd;
    }
    const ddPct = accountPeak > 0 ? (dd / accountPeak) * 100 : 0;
    if (ddPct > maxDrawdownPct) {
      maxDrawdownPct = ddPct;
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
      avgR: rTradeCount > 0 ? rSum / rTradeCount : 0,
      rTradeCount,
      avgMaeUsd: maeCount > 0 ? maeSum / maeCount : 0,
      avgMfeUsd: mfeCount > 0 ? mfeSum / mfeCount : 0,
      longestWinStreak,
      longestLossStreak,
      bestTradeUsd,
      worstTradeUsd,
      maxDrawdownUsd,
      maxDrawdownPct,
    },
    equityCurve,
    calendarDays,
    rHistogram: rBins,
    byHourUtc: hourBuckets,
    bySetup: finalizeBuckets(setupMap),
    byTag: finalizeBuckets(tagMap),
    bySymbol: finalizeBuckets(symbolMap),
    bySource: finalizeBuckets(sourceMap),
  };
}

export function buildMonthCalendar(
  entries: JournalEntry[],
  year: number,
  monthIndex: number,
): MonthCalendarGrid {
  const normalizedDate = new Date(Date.UTC(year, monthIndex, 1));
  const y = normalizedDate.getUTCFullYear();
  const m = normalizedDate.getUTCMonth();
  const label = normalizedDate.toLocaleDateString("en-US", {
    month: "short",
    year: "numeric",
    timeZone: "UTC",
  });
  const dayMap = new Map<
    string,
    { pnlUsd: number; count: number; wins: number; losses: number }
  >();
  let totalPnlUsd = 0;
  let totalTrades = 0;

  for (const e of entries) {
    if (isGrossOnly(e) || !isCountedClosedOutcome(e)) continue;
    const ts = e.closedAt || e.createdAt || e.updatedAt || 0;
    if (!ts) continue;
    const d = new Date(ts);
    const key = formatUtcDateKey(ts);
    const bucket = dayMap.get(key) ?? {
      pnlUsd: 0,
      count: 0,
      wins: 0,
      losses: 0,
    };
    bucket.pnlUsd += e.pnlUsd;
    bucket.count += 1;
    const kind = normalizeJournalEntryOutcome(e);
    if (kind === "WIN") bucket.wins += 1;
    else if (kind === "LOSS") bucket.losses += 1;
    dayMap.set(key, bucket);
    if (d.getUTCFullYear() === y && d.getUTCMonth() === m) {
      totalPnlUsd += e.pnlUsd;
      totalTrades += 1;
    }
  }

  const firstWeekdayMon0 = (normalizedDate.getUTCDay() + 6) % 7;
  const gridStartMs = Date.UTC(y, m, 1 - firstWeekdayMon0);
  const days: MonthCalendarDay[] = [];
  for (let i = 0; i < 42; i++) {
    const dayMs = gridStartMs + i * 86_400_000;
    const dt = new Date(dayMs);
    const key = formatUtcDateKey(dayMs);
    const b = dayMap.get(key);
    days.push({
      date: key,
      dayOfMonth: key.slice(8),
      inMonth: dt.getUTCFullYear() === y && dt.getUTCMonth() === m,
      pnlUsd: b?.pnlUsd ?? 0,
      count: b?.count ?? 0,
      wins: b?.wins ?? 0,
      losses: b?.losses ?? 0,
    });
  }
  return {
    year: y,
    monthIndex: m,
    label,
    totalPnlUsd,
    totalTrades,
    days,
  };
}

function escapeCsvField(raw: string): string {
  if (
    /^\s*[=+@-]/.test(raw) &&
    !/^[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$/.test(raw)
  )
    raw = "'" + raw;
  if (/[",\n\r]/.test(raw)) {
    return `"${raw.replace(/"/g, '""')}"`;
  }
  return raw;
}

export function exportJournalCsv(entries: JournalEntry[]): string {
  const header =
    "id,time,closedAt,source,venue,symbol,side,outcome,mode,entryPrice,exitPrice,stopPrice,targetPrice,quantity,initialRiskUsd,pnlUsd,pnlR,feeUsd,maeUsd,mfeUsd,setupTag,tags,notes,lesson,reason,pnlBasis";
  const rows = entries.map((e) => {
    const gross = isGrossOnly(e);
    const tIso = e.createdAt ? new Date(e.createdAt).toISOString() : "";
    const cIso = e.closedAt ? new Date(e.closedAt).toISOString() : "";
    const risk = e.initialRiskUsd ?? e.riskUsd ?? 0;
    return [
      e.id || "",
      tIso,
      cIso,
      e.source || "",
      e.venue || "",
      e.symbol || "",
      e.side || "",
      e.outcome || "",
      e.mode || "",
      String(e.entryPrice ?? 0),
      String(e.exitPrice ?? 0),
      String(e.stopPrice ?? 0),
      String(e.targetPrice ?? 0),
      String(e.quantity ?? 0),
      String(risk),
      String(e.pnlUsd ?? 0),
      String(hasDefinedRisk(e) ? (e.pnlR ?? 0) : ""),
      gross ? "" : String(e.feeUsd ?? 0),
      String(e.maeUsd ?? 0),
      String(e.mfeUsd ?? 0),
      e.setupTag || "",
      (e.tags ?? []).join(", "),
      e.notes || "",
      e.lesson || "",
      e.reason || "",
      gross ? "gross" : "",
    ]
      .map(escapeCsvField)
      .join(",");
  });
  return [header, ...rows].join("\n");
}

export function downloadJournalCsv(entries: JournalEntry[]) {
  if (typeof document === "undefined" || typeof URL === "undefined") return;
  downloadCsv("journal", exportJournalCsv(entries));
}
export type PaperStatement = {
  openingUsd: number;
  calculatedUsd: number;
  closingUsd: number;
  issues?: string[];
  rows: Array<{
    kind: string;
    time: number;
    id: string;
    position?: string;
    venue?: string;
    symbol?: string;
    side?: string;
    quantity?: number;
    price?: number;
    remaining: number;
    basis?: number;
    grossUsd: number;
    feeUsd: number;
    cashChangeUsd: number;
    unpostedDifferenceUsd?: number;
    issue?: string;
  }> | null;
};
export function paperCsv(s: PaperStatement) {
  const headers = [
    "type",
    "utc",
    "receipt",
    "position",
    "venue",
    "symbol",
    "side",
    "quantity",
    "price",
    "unitsLeft",
    "averageEntry",
    "grossUsd",
    "feeUsd",
    "cashChangeUsd",
    "cashUsd",
    "unpostedDifferenceUsd",
    "issue",
  ];
  function total(kind: string, value: number, issue = "") {
    const row = Array<string>(headers.length).fill("");
    row[0] = kind;
    row[14] = String(value);
    row[16] = issue;
    return row;
  }
  return [
    headers,
    total("opening", s.openingUsd),
    ...(s.rows ?? []).map((x) => [
      x.kind,
      new Date(x.time * 1000).toISOString(),
      x.id,
      x.position,
      x.venue,
      x.symbol,
      x.side,
      x.quantity,
      x.price,
      x.kind === "capital" ? undefined : x.remaining,
      x.basis,
      x.grossUsd,
      x.feeUsd,
      x.cashChangeUsd,
      "",
      x.unpostedDifferenceUsd,
      x.issue,
    ]),
    total("calculated", s.calculatedUsd),
    total("closing", s.closingUsd, s.issues?.join(" / ")),
  ]
    .map((row) =>
      row.map((cell) => escapeCsvField(String(cell ?? ""))).join(","),
    )
    .join("\n");
}
export function downloadCsv(name: "journal" | "paper-lots", csv: string) {
  const blob = new Blob([csv], { type: "text/csv;charset=utf-8" });
  const href = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = href;
  link.download = `fased-${name}-${new Date().toISOString().slice(0, 10)}.csv`;
  document.body.appendChild(link);
  link.click();
  document.body.removeChild(link);
  window.setTimeout(() => URL.revokeObjectURL(href), 1000);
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
      drawdownBaseY: height - padY,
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
  const ddTopY = height - padY - ddBandH;

  const mapX = (i: number) =>
    series.length === 1 ? width / 2 : padX + (i / (series.length - 1)) * innerW;
  const mapY = (val: number) => padY + (1 - (val - minEquity) / span) * innerH;
  const mapDdY = (ddUsd: number) => {
    if (maxDrawdownUsd <= 0) return ddTopY;
    const ratio = Math.min(1, Math.abs(ddUsd) / maxDrawdownUsd);
    return ddTopY + ratio * ddBandH;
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
    drawdownBaseY: ddTopY,
    zeroY,
    minEquity,
    maxEquity,
    maxDrawdownUsd,
  };
}

export const journalModes = {
  all: "All",
  live: "Live",
  testnet: "Testnet",
  paper: "Paper",
  replay: "Replay",
  observed: "Observed",
} as const;
export type JournalScopeMode = keyof typeof journalModes;

export function journalAccountScope(
  id: string,
  network?: string,
): JournalScopeMode | undefined {
  if (id === "paper") return "paper";
  switch (network?.trim().toLowerCase()) {
    case "devnet":
    case "testnet":
    case "amoy":
      return "testnet";
    case "mainnet":
    case "mainnet-beta":
      return "live";
  }
}
export type UnifiedOpenPosition = {
  key: string;
  mode: "live" | "testnet" | "paper";
  accountId: string;
  accountLabel: string;
  venue: string;
  symbol: string;
  side: "long" | "short";
  size: number;
  entryPrice: number;
  markPrice: number;
  unrealizedPnlUsd: number;
  roePct?: number;
  leverage?: number;
  marginMode?: string;
};

export function classifyJournalEntryMode(
  entry: Pick<JournalEntry, "source" | "mode" | "venue">,
): Exclude<JournalScopeMode, "all"> {
  const src = (entry.source || "").trim().toLowerCase();
  const mode = (entry.mode || "").trim().toLowerCase();
  const venue = (entry.venue || "").trim().toLowerCase();
  if ([src, mode].some((v) => v === "replay" || v === "backtest"))
    return "replay";
  if (
    src === "paper" ||
    mode === "paper" ||
    mode === "simulated" ||
    venue === "paper"
  )
    return "paper";
  if (
    [mode, venue, src].some((v) => /(?:^|[-_: ])(devnet|testnet|amoy)$/.test(v))
  )
    return "testnet";
  if (["desk", "manual", "csv", "watch", "import", "observed"].includes(src))
    return "observed";
  return ["live", "mainnet", "mainnet-beta"].includes(mode)
    ? "live"
    : "observed";
}

export function computeIdeaRiskReward(
  entryPrice?: number,
  targetPrice?: number,
  invalidationPrice?: number,
  bias?: string,
): number | null {
  const e = Number(entryPrice);
  const t = Number(targetPrice);
  const inv = Number(invalidationPrice);
  if (
    !Number.isFinite(e) ||
    !Number.isFinite(t) ||
    !Number.isFinite(inv) ||
    e <= 0 ||
    t <= 0 ||
    inv <= 0
  ) {
    return null;
  }
  const isShort = (bias || "").toLowerCase() === "short";
  const reward = isShort ? e - t : t - e;
  const risk = isShort ? inv - e : e - inv;
  if (!(reward > 0) || !(risk > 0)) return null;
  return reward / risk;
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
