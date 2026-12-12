import type { AgentV2CoreClient } from "./agents-v2";
import type { Candle } from "./market-data";

export type IntelCategory =
  | "macro"
  | "crypto"
  | "equities"
  | "geopolitics"
  | "conflict"
  | "energy"
  | "seismic"
  | "policy"
  | "prediction";

export type IntelLane = "fast" | "broad";

export type IntelCatalyst =
  | "exploit"
  | "halt"
  | "listing"
  | "sec_8k"
  | "central_bank"
  | "macro_print"
  | "earnings"
  | "policy"
  | "geopolitics"
  | "rumor"
  | "general";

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
    | "sec_8k"
    | "nasdaq_halts"
    | "treeofalpha_ws"
    | "alpaca_news_ws"
    | "bluesky_jetstream"
    | "polymarket_ws"
    | "kalshi_ws"
    | "x_list"
    | "finnhub"
    | "cryptopanic"
    | "telegram_channel"
    | "fased_cloud_news"
    | "custom_json";
  endpoint: string;
  category: IntelCategory | string;
  region: IntelRegion | string;
  enabled: boolean;
  allowLocalhost: boolean;
  builtIn: boolean;
  lane?: IntelLane | string;
  packId?: string;
  tier?: number;
  sourceType?: string;
  propagandaRisk?: string;
  lastSyncAt?: number;
  lastError?: string;
  consecutiveFailures?: number;
  nextRetryAt?: number;
  healthState?: "healthy" | "cooldown" | "error" | "disabled";
  freshnessStatus?:
    "fresh" | "aging" | "stale" | "cooldown" | "error" | "disabled";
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
  topics?: string[];
  publishedAt: number;
  ingestedAt: number;
  receivedAtMs?: number;
  lane?: IntelLane | string;
  storyId?: string;
  catalyst?: IntelCatalyst | string;
  importance?: number;
  credibility?: number;
  phase?: string;
  uniquePublishers?: number;
  velocity?: number;
  isOpinion?: boolean;
  isHistorical?: boolean;
  urgency: number;
  sentiment: "bullish" | "bearish" | "neutral" | string;
  confidence: number;
  scoreProvider: string;
  verified: boolean;
  untrusted: boolean;
  sourceLang?: string;
  translatedLang?: string;
  translatedTitle?: string;
  translatedSummary?: string;
};

export type AssetImpact = {
  symbol: string;
  direction: number;
  conviction: number;
  pricedInProb?: number;
};

export type NewsAnalysis = {
  storyId: string;
  materiality: number;
  surprise: number;
  horizon: string;
  thesis: string;
  invalidation?: string;
  action: "trade" | "hedge" | "watch" | "ignore" | string;
  assetImpacts?: AssetImpact[];
  provider: string;
  model: string;
  tokensIn?: number;
  tokensOut?: number;
  costMicroUsd?: number;
  analyzedAtMs: number;
};

export type CanonicalStory = {
  storyId: string;
  title: string;
  summary?: string;
  primaryUrl?: string;
  category: string;
  catalyst: string;
  region: string;
  countryCode?: string;
  lat: number;
  lon: number;
  tickers?: string[];
  importance: number;
  credibility: number;
  phase: string;
  velocity: number;
  velocityTrend: string;
  uniquePublishers: number;
  mentionCount: number;
  publishers: string[];
  eventIds: string[];
  firstSeenMs: number;
  lastSeenMs: number;
  publishedAt: number;
  receivedAtMs: number;
  lane: string;
  sentiment: string;
  isOpinion?: boolean;
  isHistorical?: boolean;
  untrusted: boolean;
  sourceLang?: string;
  translatedLang?: string;
  translatedTitle?: string;
  translatedSummary?: string;
};

export type FourDSentiment = {
  toneScore: number;
  marketScore: number;
  hasMarketData: boolean;
  crowdOddsScore: number;
  hasOddsData: boolean;
  velocityZScore: number;
  alignment: "aligned" | "diverging" | "unverified" | string;
  verifiedWireBullPct: number;
  verifiedWireCount: number;
  socialBullPct: number;
  socialCount: number;
  bullishStories: number;
  neutralStories: number;
  bearishStories: number;
};

export type TapeTickerPulse = {
  symbol: string;
  storyCount: number;
  fastCount: number;
  avgImportance: number;
  tone: string;
  toneScore: number;
  lastPrice?: number;
  change24hPct?: number;
  hasMarketData?: boolean;
  alignment: string;
};

export type CatalystHeatCell = {
  catalyst: string;
  count: number;
  fastCount: number;
  avgImportance: number;
  maxCredibility: number;
  bullish: number;
  neutral: number;
  bearish: number;
};

export type StoryVelocityPoint = {
  storyId: string;
  title: string;
  category: string;
  catalyst: string;
  lane: string;
  phase: string;
  importance: number;
  credibility: number;
  velocity: number;
  velocityTrend: string;
  uniquePublishers: number;
  sentiment: string;
  tickers?: string[];
  lastSeenMs: number;
};

export type PredictionDeltaItem = {
  id: string;
  venue: string;
  question: string;
  yesProb: number;
  change24h: number;
  volume24h: number;
  url?: string;
  tickers?: string[];
};

export type CategoryBreadthItem = {
  category: string;
  storyCount: number;
  bullish: number;
  neutral: number;
  bearish: number;
  verifiedCount: number;
  socialCount: number;
};

export type PulseSnapshot = {
  windowHours: number;
  category?: string;
  storyCount: number;
  fastLaneCount: number;
  updatedAt: number;
  sentiment4D: FourDSentiment;
  marketTape: TapeTickerPulse[];
  catalystHeatmap: CatalystHeatCell[];
  velocityMatrix: StoryVelocityPoint[];
  predictionDeltas: PredictionDeltaItem[];
  arbitrage?: PredictionArbitrage[];
  narrativeBreadth: CategoryBreadthItem[];
};

export type SourcePackStatus = {
  id: string;
  name: string;
  category: string;
  description: string;
  sourceIds: string[];
  enabledCount: number;
  totalCount: number;
  allEnabled: boolean;
};

export type SourceScorecard = {
  sourceId: string;
  sourceName: string;
  lane: string;
  tier: number;
  itemsIngested: number;
  firstToBreakCount: number;
  medianLagSec: number;
  corroborationRate: number;
  falseAlarmRate: number;
  avgPost15mMoveBps: number;
  grade?: "A" | "B" | "C" | "Noise" | string;
  updatedAt: number;
};

export type Stage2TriageConfig = {
  enabled: boolean;
  autoTriage?: boolean;
  maxAutoTriagePerHour?: number;
  providerAccountRef?: string;
  provider?: string;
  model?: string;
  autoTranslate?: boolean;
  translateTargetLang?: string;
  localEnabled: boolean;
  localEndpoint?: string;
  localModel?: string;
  escalateToCloud: boolean;
  escalateThreshold: number;
  stage1MinImportance: number;
  stage1MinCredibility: number;
};

export type HeadlineTranslation = {
  itemId: string;
  storyId?: string;
  sourceLang: string;
  targetLang: string;
  title: string;
  summary?: string;
  provider: string;
  model?: string;
  cached: boolean;
  createdAt: number;
};

export const NEWS_TRANSLATE_LANGUAGES: readonly {
  code: string;
  label: string;
}[] = [
  { code: "en", label: "English (EN)" },
  { code: "ru", label: "Русский (RU)" },
  { code: "es", label: "Español (ES)" },
  { code: "zh", label: "中文 (ZH)" },
  { code: "ko", label: "한국어 (KO)" },
  { code: "tr", label: "Türkçe (TR)" },
];

const WIRE_NOISE_PREFIX_RE =
  /^(?:JUST\s+IN|BREAKING(?:\s+NEWS)?|ALERT|FLASH|WATCH|EXCLUSIVE|UPDATE\s*\d*|CORRECTION|RPT|CORRECTED)\s*[:\-–—|]+\s*/i;
const WIRE_ANNOUNCEMENT_RE = /^Announcement\s+on\s+/i;

export function cleanWireHeadline(raw: string): string {
  let out = raw.replace(/\s+/g, " ").trim();
  for (let i = 0; i < 2; i++) {
    const next = out.replace(WIRE_NOISE_PREFIX_RE, "").trim();
    if (next === out || next.length < 12) break;
    out = next;
  }
  const strippedAnn = out.replace(WIRE_ANNOUNCEMENT_RE, "").trim();
  if (strippedAnn.length >= 16) out = strippedAnn;
  return out;
}

export function displayEventTitle(
  ev: Pick<IntelEvent, "title" | "translatedTitle">,
  showOriginal = false,
): string {
  if (!showOriginal && ev.translatedTitle && ev.translatedTitle.trim()) {
    return cleanWireHeadline(ev.translatedTitle);
  }
  return cleanWireHeadline(ev.title);
}

export function displayEventSummary(
  ev: Pick<IntelEvent, "summary" | "translatedSummary">,
  showOriginal = false,
): string {
  if (!showOriginal && ev.translatedSummary && ev.translatedSummary.trim()) {
    return ev.translatedSummary;
  }
  return ev.summary ?? "";
}

export type NewsEventStudyRequest = {
  venue?: string;
  symbol: string;
  interval?: string;
  category?: string;
  catalyst?: string;
  ticker?: string;
  limit?: number;
  slippageBps?: number;
  feeBps?: number;
};

export type EventStudyHorizonStats = {
  horizon: string;
  horizonSec: number;
  samples: number;
  hitRatePct: number;
  avgReturnBps: number;
  medianReturnBps: number;
  avgNetReturnBps: number;
  avgMaeBps: number;
  avgMfeBps: number;
};

export type EventStudySample = {
  storyId: string;
  title?: string;
  catalyst?: string;
  direction: number;
  receivedAtSec: number;
  entryBarTime: number;
  entryPrice: number;
  returnsBps: Record<string, number>;
  netReturnsBps: Record<string, number>;
};

export type NewsEventStudyReport = {
  venue: string;
  symbol: string;
  interval: string;
  zeroLookaheadVerified: boolean;
  totalEvents: number;
  evaluatedEvents: number;
  skippedNoTimestampCount: number;
  skippedNoCandleCount: number;
  roundTripCostBps: number;
  brierScore?: number;
  brierSamples?: number;
  horizons: EventStudyHorizonStats[];
  samples: EventStudySample[];
  generatedAt: number;
};

export type NewsOutcomeCheckpoint = {
  storyId: string;
  sourceId?: string;
  symbol: string;
  venue: string;
  direction: number;
  entryPrice: number;
  entryYesProb?: number;
  entryAt: number;
  eval15mDone: boolean;
  eval4hDone: boolean;
  eval24hDone: boolean;
  ret15mBps?: number;
  ret4hBps?: number;
  ret24hBps?: number;
  brierScore?: number;
  updatedAt: number;
};

export type XBudgetSnapshot = {
  dayKey: string;
  monthKey: string;
  dailyReserved: number;
  dailySettled: number;
  dailyLimit: number;
  monthlyReserved: number;
  monthlySettled: number;
  monthlyLimit: number;
  monthlyCostMicroUsd: number;
};

export type XListStatus = {
  listId: string;
  pollIntervalSec: number;
  maxResults: number;
  dailyPostLimit: number;
  monthlyPostLimit: number;
  hasBearerToken: boolean;
  bearerMasked?: string;
  budget: XBudgetSnapshot;
};

export type XMembershipAuditResult = {
  listId: string;
  listName: string;
  private: boolean;
  memberCount: number;
  missingIds?: string[];
  extraIds?: string[];
  protectedIds?: string[];
  handleDrift?: string[];
  issues?: string[];
  auditedAt: number;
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
  langCounts?: Record<string, number>;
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
  catalyst?: string;
  lane?: string;
  importance?: number;
  credibility?: number;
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

export type CoreRequestOnly = Pick<AgentV2CoreClient, "request">;

export const NEWS_CATEGORIES: { id: string; label: string }[] = [
  { id: "", label: "All" },
  { id: "macro", label: "Macro" },
  { id: "crypto", label: "Crypto" },
  { id: "equities", label: "Equities" },
  { id: "policy", label: "Policy" },
  { id: "geopolitics", label: "Geopolitics" },
  { id: "energy", label: "Energy" },
  { id: "conflict", label: "Conflict" },
  { id: "seismic", label: "Seismic" },
];

export const NEWS_CATALYST_LABELS: Record<string, string> = {
  exploit: "Exploit",
  halt: "Halt",
  listing: "Listing",
  sec_8k: "SEC 8-K",
  central_bank: "Central Bank",
  macro_print: "Macro Print",
  earnings: "Earnings",
  policy: "Policy",
  geopolitics: "Geopolitics",
  rumor: "Rumor",
  general: "General",
};

export function formatCatalystLabel(catalyst?: string): string {
  const clean = (catalyst || "").trim().toLowerCase();
  if (!clean) return "";
  return NEWS_CATALYST_LABELS[clean] ?? clean.replace(/_/g, " ");
}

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
        catalyst: ev.catalyst,
        lane: ev.lane,
        importance: ev.importance,
        credibility: ev.credibility,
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

export function formatSignedPct(pct?: number): string {
  if (pct === undefined || !Number.isFinite(pct)) {
    return "—";
  }
  if (Math.abs(pct) < 0.05) {
    return "0.0%";
  }
  const sign = pct > 0 ? "+" : "";
  return `${sign}${pct.toFixed(1)}%`;
}

const MACRO_CATALYSTS = new Set(["central_bank", "macro_print", "policy"]);
const EQUITIES_CATALYSTS = new Set(["sec_8k", "earnings", "halt"]);
const CRYPTO_CATALYSTS = new Set(["exploit", "listing"]);

export function eventMatchesTopic(ev: IntelEvent, topic: string): boolean {
  const clean = topic.trim().toLowerCase();
  if (!clean || clean === "all") return true;

  const set = new Set<string>();
  if (ev.category) set.add(ev.category.toLowerCase());
  for (const tp of ev.topics ?? []) {
    if (tp) set.add(tp.toLowerCase());
  }
  const cat = (ev.catalyst || "").toLowerCase();
  if (MACRO_CATALYSTS.has(cat)) set.add("macro");
  if (EQUITIES_CATALYSTS.has(cat)) set.add("equities");
  if (CRYPTO_CATALYSTS.has(cat)) set.add("crypto");
  if (cat === "geopolitics") set.add("geopolitics");

  switch (clean) {
    case "markets":
      return (
        set.has("macro") ||
        set.has("crypto") ||
        set.has("equities") ||
        set.has("energy") ||
        set.has("commodities")
      );
    case "crypto":
      return set.has("crypto");
    case "macro":
      return set.has("macro") || set.has("policy");
    case "equities":
      return set.has("equities");
    case "commodities":
      return set.has("commodities") || set.has("energy");
    case "geo":
    case "geopolitics":
      return (
        set.has("geopolitics") ||
        set.has("conflict") ||
        set.has("seismic") ||
        set.has("energy")
      );
    case "predictions":
    case "prediction":
      return set.has("prediction");
    default:
      return set.has(clean);
  }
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
    lang?: string;
    translateLang?: string;
    signalOnly?: boolean;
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
  if (params.lang && params.lang !== "all") q.set("lang", params.lang);
  if (params.translateLang) q.set("translateLang", params.translateLang);
  if (params.signalOnly) q.set("signalOnly", "1");
  q.set("limit", String(params.limit ?? 80));
  return core.request<{ events: IntelEvent[]; count: number }>(
    `intel/events?${q.toString()}`,
  );
}

export function fetchIntelMap(
  core: CoreRequestOnly,
  params: {
    category?: string;
    minUrgency?: number;
    hours?: number;
    lang?: string;
    translateLang?: string;
  } = {},
) {
  const q = new URLSearchParams();
  if (params.category) q.set("category", params.category);
  if (params.minUrgency && params.minUrgency > 0)
    q.set("minUrgency", String(params.minUrgency));
  q.set("hours", String(params.hours ?? 72));
  if (params.lang && params.lang !== "all") q.set("lang", params.lang);
  if (params.translateLang) q.set("translateLang", params.translateLang);
  return core.request<IntelMapSummary>(`intel/map?${q.toString()}`);
}

export function fetchPredictions(
  core: CoreRequestOnly,
  params: {
    venue?: string;
    category?: string;
    q?: string;
    limit?: number;
    includeSports?: boolean;
  } = {},
) {
  const q = new URLSearchParams();
  if (params.venue) q.set("venue", params.venue);
  if (params.category) q.set("category", params.category);
  if (params.q) q.set("q", params.q);
  if (params.includeSports) q.set("includeSports", "1");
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

export function fetchIntelStories(
  core: CoreRequestOnly,
  params: {
    category?: string;
    catalyst?: string;
    region?: string;
    ticker?: string;
    lane?: string;
    q?: string;
    lang?: string;
    translateLang?: string;
    minImportance?: number;
    minCredibility?: number;
    excludeNoise?: boolean;
    hours?: number;
    limit?: number;
  } = {},
) {
  const q = new URLSearchParams();
  if (params.category) q.set("category", params.category);
  if (params.catalyst) q.set("catalyst", params.catalyst);
  if (params.region) q.set("region", params.region);
  if (params.ticker) q.set("ticker", params.ticker);
  if (params.lane) q.set("lane", params.lane);
  if (params.q) q.set("q", params.q);
  if (params.lang && params.lang !== "all") q.set("lang", params.lang);
  if (params.translateLang) q.set("translateLang", params.translateLang);
  if (params.minImportance && params.minImportance > 0)
    q.set("minImportance", String(params.minImportance));
  if (params.minCredibility && params.minCredibility > 0)
    q.set("minCredibility", String(params.minCredibility));
  if (params.excludeNoise) q.set("excludeNoise", "1");
  q.set("hours", String(params.hours ?? 72));
  q.set("limit", String(params.limit ?? 100));
  return core.request<{
    stories: CanonicalStory[];
    analyses?: Record<string, NewsAnalysis>;
    count: number;
  }>(`intel/stories?${q.toString()}`);
}

const NON_LATIN_SCRIPT_RE =
  /[\u0400-\u04FF\u0600-\u06FF\u4E00-\u9FFF\u3040-\u30FF\uAC00-\uD7AF\u0590-\u05FF\u0900-\u097F\u0E00-\u0E7F]/g;
const LATIN_LETTER_RE = /[A-Za-z]/g;
const EN_STOP_SET = new Set([
  "the",
  "and",
  "for",
  "with",
  "from",
  "that",
  "this",
  "have",
  "will",
  "says",
  "said",
  "after",
  "amid",
  "over",
  "into",
  "are",
  "has",
  "was",
  "were",
  "market",
  "markets",
  "fed",
]);
const NON_EN_STOP_SET = new Set([
  "el",
  "la",
  "los",
  "las",
  "del",
  "para",
  "por",
  "con",
  "que",
  "una",
  "sobre",
  "según",
  "más",
  "les",
  "des",
  "pour",
  "dans",
  "avec",
  "sur",
  "est",
  "sont",
  "après",
  "der",
  "die",
  "das",
  "und",
  "für",
  "mit",
  "auf",
  "ist",
  "über",
  "nach",
  "não",
  "dos",
  "pelo",
  "também",
  "için",
  "ile",
  "bir",
  "olarak",
  "göre",
  "della",
  "delle",
  "nella",
]);

/** Fast client-side English headline check mirroring backend DetectHeadlineLanguage. */
export function isEnglishHeadline(title: string, summary?: string): boolean {
  const text = (title || summary || "").trim();
  if (!text) return true;
  const nonLatin = (text.match(NON_LATIN_SCRIPT_RE) ?? []).length;
  const latin = (text.match(LATIN_LETTER_RE) ?? []).length;
  if (nonLatin >= 3 && nonLatin * 3 >= latin) return false;
  const turkishMarks = (text.match(/[ğĞşŞıİ]/g) ?? []).length;
  if (turkishMarks >= 2) return false;
  const words = text
    .toLowerCase()
    .split(/[^a-zà-öø-ÿğşçı]+/)
    .filter((w) => w.length >= 2);
  let enHits = 0;
  let nonEnHits = 0;
  for (const w of words) {
    if (EN_STOP_SET.has(w)) enHits++;
    if (NON_EN_STOP_SET.has(w)) nonEnHits++;
  }
  return !(nonEnHits >= 2 && nonEnHits > enHits);
}

export function fetchIntelPulse(
  core: CoreRequestOnly,
  params: { hours?: number; category?: string } = {},
) {
  const q = new URLSearchParams();
  q.set("hours", String(params.hours ?? 24));
  if (params.category) q.set("category", params.category);
  return core.request<PulseSnapshot>(`intel/pulse?${q.toString()}`);
}

export function triageIntelStory(
  core: CoreRequestOnly,
  storyId: string,
  force = false,
) {
  return core.request<NewsAnalysis>(
    `intel/stories/${encodeURIComponent(storyId)}/triage`,
    "POST",
    { force },
  );
}

export function fetchIntelPacks(core: CoreRequestOnly) {
  return core.request<{ packs: SourcePackStatus[]; count: number }>(
    "intel/packs",
  );
}

export function toggleIntelPack(
  core: CoreRequestOnly,
  packId: string,
  enabled: boolean,
) {
  return core.request<{
    packId: string;
    enabled: boolean;
    updated: number;
    packs: SourcePackStatus[];
  }>(`intel/packs/${encodeURIComponent(packId)}/toggle`, "POST", { enabled });
}

export function fetchSourceScorecards(core: CoreRequestOnly) {
  return core.request<{ scorecards: SourceScorecard[]; count: number }>(
    "intel/scorecards",
  );
}

export function fetchTriageConfig(core: CoreRequestOnly) {
  return core.request<Stage2TriageConfig>("intel/triage-config");
}

export function saveTriageConfig(
  core: CoreRequestOnly,
  cfg: Stage2TriageConfig,
) {
  return core.request<Stage2TriageConfig>("intel/triage-config", "PUT", cfg);
}

export function fetchXListStatus(core: CoreRequestOnly) {
  return core.request<XListStatus>("intel/x-list");
}

export function runNewsEventStudy(
  core: CoreRequestOnly,
  req: NewsEventStudyRequest,
) {
  return core.request<NewsEventStudyReport>(
    "lab/news-event-study",
    "POST",
    req,
  );
}

export function fetchNewsOutcomes(core: CoreRequestOnly, limit = 50) {
  return core.request<{ outcomes: NewsOutcomeCheckpoint[]; count: number }>(
    `intel/outcomes?limit=${encodeURIComponent(String(limit))}`,
  );
}

export type CuratedXAccount = {
  handle: string;
  accountId: string;
  name: string;
  topic: string;
  region: string;
  tier: number;
};

export function saveXListConfig(
  core: CoreRequestOnly,
  input: {
    listId: string;
    bearerToken?: string;
    clearBearerToken?: boolean;
    pollIntervalSec?: number;
    maxResults?: number;
    dailyPostLimit?: number;
    monthlyPostLimit?: number;
    pinnedAccounts?: { accountId: string; handle: string; tier?: number }[];
  },
) {
  return core.request<XListStatus>("intel/x-list", "PUT", input);
}

export function fetchCuratedXCatalog(core: CoreRequestOnly) {
  return core.request<{ accounts: CuratedXAccount[]; count: number }>(
    "intel/x-list/catalog",
  );
}

export function toggleIntelSource(
  core: CoreRequestOnly,
  id: string,
  enabled: boolean,
) {
  return core.request<IntelSource>(
    `intel/sources/${encodeURIComponent(id)}/toggle`,
    "POST",
    { enabled },
  );
}

export function retryIntelSource(core: CoreRequestOnly, id: string) {
  return core.request<{ source: IntelSource; sync: IntelSyncResult }>(
    `intel/sources/${encodeURIComponent(id)}/retry`,
    "POST",
    {},
  );
}

export type MatchedPredictionMarket = PredictionMarket & {
  matchScore: number;
  matchReasons?: string[];
};

export function translateIntelItem(
  core: CoreRequestOnly,
  req: {
    id?: string;
    storyId?: string;
    targetLang: string;
    force?: boolean;
  },
) {
  return core.request<HeadlineTranslation>("intel/translate", "POST", req);
}

export type IntelConnectorTarget =
  | "ai_provider"
  | "local_llm"
  | "x_list"
  | "alpaca"
  | "finnhub"
  | "cryptopanic"
  | "marketaux"
  | "fmp"
  | "twelvedata"
  | "massive"
  | "telegram_channel";

export type IntelConnectorTestResult = {
  ok: boolean;
  target: string;
  statusCode?: number;
  latencyMs: number;
  sampleCount?: number;
  detail?: string;
  error?: string;
};

export function auditXListMembership(core: CoreRequestOnly) {
  return core.request<XMembershipAuditResult>("intel/x-list/audit", "POST", {});
}

export function fetchMatchedMarkets(
  core: CoreRequestOnly,
  params: {
    storyId?: string;
    title: string;
    summary?: string;
    tickers?: string[];
    category?: string;
    limit?: number;
    live?: boolean;
  },
) {
  const q = new URLSearchParams();
  if (params.storyId) q.set("storyId", params.storyId);
  if (params.title) q.set("title", params.title);
  if (params.summary) q.set("summary", params.summary.slice(0, 260));
  if (params.tickers && params.tickers.length > 0) {
    q.set("tickers", params.tickers.slice(0, 8).join(","));
  }
  if (params.category) q.set("category", params.category);
  q.set("limit", String(params.limit ?? 2));
  if (params.live) q.set("live", "1");
  return core.request<{
    markets: MatchedPredictionMarket[];
    query: string;
    cachedCount: number;
    liveSearched: boolean;
  }>(`intel/match-markets?${q.toString()}`);
}

export function testIntelConnector(
  core: CoreRequestOnly,
  req: {
    target: IntelConnectorTarget;
    channel?: string;
    endpoint?: string;
    model?: string;
    accountRef?: string;
    provider?: string;
  },
) {
  return core.request<IntelConnectorTestResult>(
    "intel/connectors/test",
    "POST",
    req,
  );
}

export type DirectoryEntry = {
  id: string;
  name: string;
  url: string;
  kind: "rss" | "telegram_channel" | string;
  method: "direct" | "google_news" | "telegram" | string;
  lang: string;
  category: string;
  topic: string;
  region: string;
  tier: number;
  risk: string;
  enabled?: boolean;
  sourceId?: string;
};

export type DirectoryFacet = {
  value: string;
  count: number;
};

export type DirectoryResponse = {
  total: number;
  filtered: number;
  enabledCount: number;
  offset: number;
  limit: number;
  items: DirectoryEntry[];
  languages: DirectoryFacet[];
  topics: DirectoryFacet[];
  regions: DirectoryFacet[];
  methods: DirectoryFacet[];
  tiers?: DirectoryFacet[];
};

export type LiveVideoResolution = {
  channelId: string;
  videoId?: string;
  live: boolean;
  embedUrl?: string;
  resolvedAt: number;
};

export function fetchIntelDirectory(
  core: CoreRequestOnly,
  params: {
    lang?: string;
    topic?: string;
    category?: string;
    region?: string;
    method?: string;
    tier?: number;
    q?: string;
    enabledOnly?: boolean;
    offset?: number;
    limit?: number;
  } = {},
) {
  const q = new URLSearchParams();
  if (params.lang) q.set("lang", params.lang);
  if (params.topic) q.set("topic", params.topic);
  if (params.category) q.set("category", params.category);
  if (params.region) q.set("region", params.region);
  if (params.method) q.set("method", params.method);
  if (params.tier && params.tier >= 1 && params.tier <= 4)
    q.set("tier", String(params.tier));
  if (params.q) q.set("q", params.q);
  if (params.enabledOnly) q.set("enabledOnly", "1");
  if (params.offset && params.offset > 0)
    q.set("offset", String(params.offset));
  q.set("limit", String(params.limit ?? 40));
  return core.request<DirectoryResponse>(`intel/directory?${q.toString()}`);
}

export function toggleDirectoryEntry(
  core: CoreRequestOnly,
  id: string,
  enabled: boolean,
) {
  return core.request<{ entry: DirectoryEntry; source?: IntelSource }>(
    "intel/directory/toggle",
    "POST",
    { id, enabled },
  );
}

export function bulkToggleDirectory(
  core: CoreRequestOnly,
  ids: string[],
  enabled: boolean,
) {
  return core.request<{ updated: number; sources: IntelSource[] }>(
    "intel/directory/bulk",
    "POST",
    { ids, enabled },
  );
}

export type ActivatePacksResult = {
  packIds: string[];
  activated: number;
  alreadyActive: number;
  syncing: boolean;
  sources: IntelSource[];
};

export function activateIntelPacks(
  core: CoreRequestOnly,
  packIds: string[],
  sync = true,
) {
  return core.request<ActivatePacksResult>("intel/packs/activate", "POST", {
    packIds,
    sync,
  });
}

export function resolveLiveVideo(core: CoreRequestOnly, channelId: string) {
  const q = new URLSearchParams({ channel: channelId });
  return core.request<LiveVideoResolution>(
    `intel/live-video/resolve?${q.toString()}`,
  );
}
