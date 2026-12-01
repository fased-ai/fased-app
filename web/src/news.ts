import type { AgentV2CoreClient } from "./agents-v2";
import type { Candle } from "./market-data";

export type IntelCategory =
  | "macro"
  | "crypto"
  | "geopolitics"
  | "conflict"
  | "energy"
  | "seismic"
  | "policy"
  | "prediction";

export type IntelRegion =
  "global" | "na" | "eu" | "apac" | "mena" | "latam" | "africa";

export type IntelSource = {
  id: string;
  name: string;
  kind:
    | "rss"
    | "gdelt"
    | "usgs"
    | "polymarket"
    | "kalshi"
    | "worldbank"
    | "conflict"
    | "sec_form4"
    | "worldmonitor_sidecar";
  endpoint: string;
  category: IntelCategory | string;
  region: IntelRegion | string;
  enabled: boolean;
  allowLocalhost: boolean;
  builtIn: boolean;
  lastSyncAt?: number;
  lastError?: string;
  freshnessStatus?: "fresh" | "aging" | "stale" | "error" | "disabled";
  ageSeconds?: number;
};

export type IntelSourceInput = {
  id: string;
  name: string;
  kind: IntelSource["kind"];
  endpoint: string;
  category: IntelCategory | string;
  region: IntelRegion | string;
  enabled?: boolean;
  allowLocalhost?: boolean;
};

export type IntelEvent = {
  id: string;
  sourceId: string;
  sourceName: string;
  category: string;
  title: string;
  summary?: string;
  url: string;
  region: IntelRegion | string;
  countryCode?: string;
  lat: number;
  lon: number;
  tickers?: string[];
  publishedAt: number;
  ingestedAt: number;
  urgency: number;
  sentiment: "bullish" | "bearish" | "neutral" | string;
  confidence: number;
  scoreProvider: string;
  verified: boolean;
  untrusted: boolean;
};

export type CorrelatedCluster = {
  id: string;
  topic: string;
  category: string;
  region: string;
  lat: number;
  lon: number;
  eventCount: number;
  sources: string[];
  avgUrgency: number;
  sentiment: string;
  tickers?: string[];
  eventIds: string[];
};

export type PredictionMarket = {
  id: string;
  venue: "polymarket" | "kalshi" | string;
  slug: string;
  question: string;
  category: string;
  yesProb: number;
  noProb: number;
  volume24h: number;
  liquidity: number;
  change24h: number;
  url: string;
  endDate?: string;
  tickers?: string[];
  region: string;
  lat: number;
  lon: number;
  updatedAt: number;
};

export type PredictionArbitrage = {
  id: string;
  topic: string;
  polymarketId: string;
  kalshiId: string;
  polymarketProb: number;
  kalshiProb: number;
  spreadPct: number;
  similarity: number;
  polymarketUrl: string;
  kalshiUrl: string;
  tickers?: string[];
};

export type IntelMapSummary = {
  events: IntelEvent[];
  clusters: CorrelatedCluster[];
  regionCounts: Record<string, number>;
  updatedAt: number;
};

export type PredictionList = {
  markets: PredictionMarket[];
  arbitrage: PredictionArbitrage[];
  count: number;
};

export type IntelSyncResult = {
  syncedSources: number;
  eventCount: number;
  predictionCount: number;
  errors?: Record<string, string>;
  syncedAt: number;
};

export type ChartEventPin = {
  eventId: string;
  time: number;
  label: string;
  title: string;
  summary?: string;
  sourceName?: string;
  category?: string;
  urgency: number;
  sentiment: string;
  confidence?: number;
  scoreProvider?: string;
  publishedAt?: number;
  tickers?: string[];
  eventsCount?: number;
};

export const NEWS_FOCUS_EVENT_KEY = "fased.news.focusEvent.v1";
export const TRADE_NEWS_HANDOFF_KEY = "fased.trade.newsHandoff.v1";

export type TradeNewsHandoff = {
  symbol: string;
  venue?: string;
  side?: "buy" | "sell";
  eventTitle?: string;
};

export function setNewsFocusEvent(eventId: string): void {
  try {
    sessionStorage.setItem(NEWS_FOCUS_EVENT_KEY, eventId);
  } catch {}
}

export function consumeNewsFocusEvent(): string {
  try {
    const hash = window.location.hash || "";
    const qIdx = hash.indexOf("?");
    if (qIdx >= 0) {
      const params = new URLSearchParams(hash.slice(qIdx + 1));
      const fromHash = params.get("event")?.trim();
      if (fromHash) return fromHash;
    }
    const raw = sessionStorage.getItem(NEWS_FOCUS_EVENT_KEY);
    if (raw) {
      sessionStorage.removeItem(NEWS_FOCUS_EVENT_KEY);
      return raw.trim();
    }
  } catch {}
  return "";
}

export function setTradeNewsHandoff(handoff: TradeNewsHandoff): void {
  try {
    sessionStorage.setItem(TRADE_NEWS_HANDOFF_KEY, JSON.stringify(handoff));
  } catch {}
}

export function consumeTradeNewsHandoff(): TradeNewsHandoff | null {
  try {
    const raw = sessionStorage.getItem(TRADE_NEWS_HANDOFF_KEY);
    if (!raw) return null;
    sessionStorage.removeItem(TRADE_NEWS_HANDOFF_KEY);
    const parsed = JSON.parse(raw) as TradeNewsHandoff;
    if (parsed && typeof parsed.symbol === "string" && parsed.symbol.trim()) {
      return parsed;
    }
  } catch {}
  return null;
}

type CoreRequestOnly = Pick<AgentV2CoreClient, "request">;

export const NEWS_CATEGORIES: { id: string; label: string }[] = [
  { id: "", label: "All" },
  { id: "macro", label: "Macro" },
  { id: "crypto", label: "Crypto" },
  { id: "policy", label: "Policy" },
  { id: "geopolitics", label: "Geopolitics" },
  { id: "energy", label: "Energy" },
  { id: "conflict", label: "Conflict" },
  { id: "seismic", label: "Seismic" },
];

export const NEWS_REGIONS: { id: string; label: string }[] = [
  { id: "", label: "All" },
  { id: "global", label: "Global" },
  { id: "na", label: "NA" },
  { id: "eu", label: "EU" },
  { id: "apac", label: "APAC" },
  { id: "mena", label: "MENA" },
  { id: "latam", label: "LATAM" },
  { id: "africa", label: "Africa" },
];

export function baseTickerFromSymbol(symbol: string): string {
  const upper = symbol.trim().toUpperCase();
  return upper
    .replace(/-PERP$/, "")
    .replace(/PERP$/, "")
    .replace(/\/?(USDT|USDC|USD)$/, "");
}

export function matchEventsForSymbol(
  events: IntelEvent[],
  symbol: string,
  limit = 8,
): IntelEvent[] {
  const base = baseTickerFromSymbol(symbol);
  return events
    .filter((ev) => {
      if (base && ev.tickers?.some((tk) => tk.toUpperCase() === base)) {
        return true;
      }
      return ev.category === "macro" && ev.urgency >= 0.6;
    })
    .sort((a, b) => b.publishedAt - a.publishedAt)
    .slice(0, limit);
}

export function buildChartEventPins(
  candles: Candle[],
  events: IntelEvent[],
): ChartEventPin[] {
  if (!candles.length || !events.length) return [];
  const sortedCandles = [...candles].sort((a, b) => a.time - b.time);
  const step =
    sortedCandles.length >= 2
      ? Math.max(60, sortedCandles[1].time - sortedCandles[0].time)
      : 3600;
  const minTime = sortedCandles[0].time - step;
  const maxTime = sortedCandles[sortedCandles.length - 1].time + 2 * step;
  const byTime = new Map<number, ChartEventPin>();

  for (const ev of events) {
    if (ev.publishedAt < minTime || ev.publishedAt > maxTime) continue;
    let best = sortedCandles[0];
    let bestDiff = Math.abs(sortedCandles[0].time - ev.publishedAt);
    for (let i = 1; i < sortedCandles.length; i++) {
      const diff = Math.abs(sortedCandles[i].time - ev.publishedAt);
      if (diff <= bestDiff) {
        bestDiff = diff;
        best = sortedCandles[i];
      }
    }
    const existing = byTime.get(best.time);
    const nextCount = (existing?.eventsCount ?? 0) + 1;
    if (!existing || ev.urgency > existing.urgency) {
      const tag = ev.tickers?.[0] ?? ev.category.toUpperCase();
      byTime.set(best.time, {
        eventId: ev.id,
        time: best.time,
        label: tag.slice(0, 8),
        title: ev.title,
        summary: ev.summary,
        sourceName: ev.sourceName,
        category: ev.category,
        urgency: ev.urgency,
        sentiment: ev.sentiment,
        confidence: ev.confidence,
        scoreProvider: ev.scoreProvider,
        publishedAt: ev.publishedAt,
        tickers: ev.tickers,
        eventsCount: nextCount,
      });
    } else if (existing) {
      byTime.set(best.time, { ...existing, eventsCount: nextCount });
    }
  }

  return [...byTime.values()].sort((a, b) => a.time - b.time);
}

export function formatProbPct(p: number): string {
  const bounded = Number.isFinite(p) ? Math.max(0, Math.min(1, p)) : 0;
  return `${Math.round(bounded * 100)}%`;
}

export function formatCompactUSD(v: number): string {
  const val = Number.isFinite(v) ? Math.max(0, v) : 0;
  if (val >= 1e6) return `$${(val / 1e6).toFixed(2)}M`;
  if (val >= 1e3) return `$${(val / 1e3).toFixed(1)}K`;
  return `$${val.toFixed(0)}`;
}

export function formatAgeSeconds(sec?: number): string {
  if (sec === undefined || sec <= 0) return "";
  if (sec < 60) return `${sec}s`;
  if (sec < 3600) return `${Math.floor(sec / 60)}m`;
  return `${Math.floor(sec / 3600)}h`;
}

export function formatRelativeTime(
  epochSec?: number,
  nowMs = Date.now(),
): string {
  if (!epochSec || !Number.isFinite(epochSec)) return "";
  const deltaSec = Math.max(0, Math.floor(nowMs / 1000 - epochSec));
  if (deltaSec < 60) return "Just now";
  if (deltaSec < 3600) return `${Math.floor(deltaSec / 60)}m ago`;
  if (deltaSec < 86400) return `${Math.floor(deltaSec / 3600)}h ago`;
  return `${Math.floor(deltaSec / 86400)}d ago`;
}

export function newsPriorityLabel(urgency: number): "High" | "Med" | "" {
  if (!Number.isFinite(urgency)) return "";
  if (urgency >= 0.7) return "High";
  if (urgency >= 0.45) return "Med";
  return "";
}

export function venueDisplayName(venue: string): string {
  const clean = venue.trim().toLowerCase();
  if (clean === "polymarket") return "Polymarket";
  if (clean === "kalshi") return "Kalshi";
  if (!clean) return "";
  return clean.charAt(0).toUpperCase() + clean.slice(1);
}

export function formatSignedDeltaPct(change24h?: number): string {
  if (
    change24h === undefined ||
    !Number.isFinite(change24h) ||
    Math.abs(change24h) < 0.0005
  ) {
    return "";
  }
  const pct = Math.abs(change24h) <= 1 ? change24h * 100 : change24h;
  const sign = pct > 0 ? "+" : "";
  return `${sign}${pct.toFixed(1)}%`;
}

export function formatMarketEndDate(endDate?: string): string {
  const clean = (endDate || "").trim();
  if (!clean) return "";
  const parsed = new Date(clean);
  if (Number.isNaN(parsed.getTime())) return clean.slice(0, 10);
  return parsed.toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
  });
}

export function buildIntelChatPrompt(ev: IntelEvent): string {
  const tickers = ev.tickers?.length ? ev.tickers.join(", ") : "macro";
  return `Analyze this untrusted ${ev.category} signal (${ev.region.toUpperCase()}, tickers: ${tickers}, urgency: ${Math.round(ev.urgency * 100)}%, sentiment: ${ev.sentiment}): "${ev.title}". Summarize potential market impact, verification caveats, and key levels to watch.`;
}

export function fetchIntelEvents(
  core: CoreRequestOnly,
  params: {
    category?: string;
    region?: string;
    ticker?: string;
    q?: string;
    minUrgency?: number;
    limit?: number;
  } = {},
) {
  const q = new URLSearchParams();
  if (params.category) q.set("category", params.category);
  if (params.region) q.set("region", params.region);
  if (params.ticker) q.set("ticker", params.ticker);
  if (params.q) q.set("q", params.q);
  if (params.minUrgency && params.minUrgency > 0)
    q.set("minUrgency", String(params.minUrgency));
  q.set("limit", String(params.limit ?? 80));
  return core.request<{ events: IntelEvent[]; count: number }>(
    `intel/events?${q.toString()}`,
  );
}

export function fetchIntelMap(
  core: CoreRequestOnly,
  params: { category?: string; minUrgency?: number; hours?: number } = {},
) {
  const q = new URLSearchParams();
  if (params.category) q.set("category", params.category);
  if (params.minUrgency && params.minUrgency > 0)
    q.set("minUrgency", String(params.minUrgency));
  q.set("hours", String(params.hours ?? 72));
  return core.request<IntelMapSummary>(`intel/map?${q.toString()}`);
}

export function fetchPredictions(
  core: CoreRequestOnly,
  params: {
    venue?: string;
    category?: string;
    q?: string;
    limit?: number;
  } = {},
) {
  const q = new URLSearchParams();
  if (params.venue) q.set("venue", params.venue);
  if (params.category) q.set("category", params.category);
  if (params.q) q.set("q", params.q);
  q.set("limit", String(params.limit ?? 60));
  return core.request<PredictionList>(`intel/predictions?${q.toString()}`);
}

export function fetchIntelSources(core: CoreRequestOnly) {
  return core.request<{ sources: IntelSource[]; count: number }>(
    "intel/sources",
  );
}

export function saveIntelSource(
  core: CoreRequestOnly,
  input: IntelSourceInput,
) {
  return core.request<IntelSource>("intel/sources", "PUT", input);
}

export function deleteIntelSource(core: CoreRequestOnly, id: string) {
  return core.request<{ deleted: boolean; id: string }>(
    `intel/sources/${encodeURIComponent(id)}`,
    "DELETE",
  );
}

export function syncIntelSources(core: CoreRequestOnly, sourceId?: string) {
  return core.request<IntelSyncResult>(
    "intel/sync",
    "POST",
    sourceId ? { sourceId } : undefined,
  );
}
