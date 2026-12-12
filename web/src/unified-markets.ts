import { DATA_PLUGINS_CHANGED_EVENT, fetchDataPlugins } from "./data-plugins";
import { livePriceStore } from "./live-price-store";
import {
  DEFAULT_WATCHLIST_ITEMS,
  fetchInstruments,
  fetchWatchlists,
  inferWatchlistSection,
  isReferenceOnlyVenue,
  type Instrument,
  type MarketRequestClient,
  type WatchlistItem,
} from "./market-data";
import { BASE58_MINT_RE } from "./wallets";

export type NewsVenueScope =
  "all" | "hyperliquid" | "lighter" | "solana" | "paper";

const NEWS_VENUE_SCOPE_KEY = "fased.news.venueScope.v1";

const HIP3_CLEAN_ALIASES: Record<string, string> = {
  CL: "USOIL",
  XYZ100: "NDQ100",
  BRENTOIL: "BRENT",
  NATGAS: "NATGAS",
  SP500: "SP500",
};

const LIVE_TRADABLE_VENUES = new Set([
  "hyperliquid",
  "hyperliquid_testnet",
  "lighter",
  "lighter_testnet",
  "solana",
]);

const CATALOG_INSTRUMENT_VENUES = new Set([
  "hyperliquid",
  "lighter",
  "binance",
  "coinbase",
  "bybit",
  "okx",
  "kraken",
  "yahoo",
  "alpaca",
  "massive",
  "twelvedata",
  "alphavantage",
]);

/**
 * Strips HIP-3 / dex prefixes (e.g. `xyz:SP500` -> `SP500`, `xyz:NVDA` -> `NVDA`,
 * `xyz:CL` -> `USOIL`, `xyz:XYZ100` -> `NDQ100`) and contract suffixes (`-PERP`, `-USDC`, `-USD`)
 * so both #trade and #news display crisp canonical tickers without redundant prefixes.
 */
export function cleanDisplayTicker(
  raw: string,
  fallbackLabel?: string,
): string {
  const candidate = (fallbackLabel || raw || "").trim();
  if (!candidate) return "";
  if (BASE58_MINT_RE.test(candidate)) {
    return `${candidate.slice(0, 4)}…${candidate.slice(-4)}`;
  }

  let body = candidate;
  let hadDexPrefix = false;
  const colonIdx = body.indexOf(":");
  if (colonIdx > 0 && colonIdx < body.length - 1) {
    hadDexPrefix = true;
    body = body.slice(colonIdx + 1).trim();
  }

  // Strip display pair suffixes cleanly (e.g. BTC-USDC -> BTC, ETH-PERP -> ETH).
  const slashIdx = body.indexOf("/");
  if (slashIdx > 0) {
    const quote = body.slice(slashIdx + 1).toUpperCase();
    if (quote === "USDC" || quote === "USDT" || quote === "USD") {
      body = body.slice(0, slashIdx);
    }
  }
  const upper = body.toUpperCase();
  if (upper.endsWith("-PERP")) {
    body = body.slice(0, -5);
  } else if (upper.endsWith("-USDC")) {
    body = body.slice(0, -5);
  } else if (upper.endsWith("-USDT")) {
    body = body.slice(0, -5);
  } else if (upper.endsWith("-USD")) {
    body = body.slice(0, -4);
  }

  body = body.trim();
  const upBody = body.toUpperCase();
  if (hadDexPrefix && HIP3_CLEAN_ALIASES[upBody]) {
    return HIP3_CLEAN_ALIASES[upBody];
  }
  if (upBody === "XYZ100") return "NDQ100";
  // Preserve kPEPE / kSHIB / kBONK lowercase 'k' convention.
  if (body.length > 1 && body[0] === "k" && body[1] === body[1].toUpperCase()) {
    return `k${body.slice(1).toUpperCase()}`;
  }
  return upBody;
}

export function isLiveTradableVenue(venue?: string): boolean {
  const v = (venue || "").trim().toLowerCase();
  return LIVE_TRADABLE_VENUES.has(v);
}

export function isPaperReferenceVenue(venue?: string): boolean {
  const v = (venue || "").trim().toLowerCase();
  if (!v) return false;
  return !LIVE_TRADABLE_VENUES.has(v) || isReferenceOnlyVenue(v);
}

export function venueMatchesScope(
  venue: string | undefined,
  scope: NewsVenueScope,
): boolean {
  if (scope === "all") return true;
  const v = (venue || "hyperliquid").trim().toLowerCase();
  if (scope === "hyperliquid") {
    return v === "hyperliquid" || v === "hyperliquid_testnet";
  }
  if (scope === "lighter") {
    return v === "lighter" || v === "lighter_testnet";
  }
  if (scope === "solana") {
    return v === "solana";
  }
  if (scope === "paper") {
    return isPaperReferenceVenue(v);
  }
  return true;
}

export function readNewsVenueScope(): NewsVenueScope {
  try {
    const raw = localStorage.getItem(NEWS_VENUE_SCOPE_KEY);
    if (
      raw === "all" ||
      raw === "hyperliquid" ||
      raw === "lighter" ||
      raw === "solana" ||
      raw === "paper"
    ) {
      return raw;
    }
  } catch {
    // ignore storage errors
  }
  return "all";
}

export function writeNewsVenueScope(scope: NewsVenueScope): void {
  try {
    localStorage.setItem(NEWS_VENUE_SCOPE_KEY, scope);
  } catch {
    // ignore storage errors
  }
}

export interface UnifiedMarketSnapshot {
  instruments: Instrument[];
  enabledVenues: string[];
  paperVenues: string[];
  fetchedAt: number;
}

export interface SharedWatchlistSnapshot {
  items: WatchlistItem[];
  hasUserSaved: boolean;
  fetchedAt: number;
}

const SNAPSHOT_TTL_MS = 60_000;
const WATCHLIST_TTL_MS = 30_000;

let cachedSnapshot: UnifiedMarketSnapshot | null = null;
let inflightSnapshot: Promise<UnifiedMarketSnapshot> | null = null;

let cachedWatchlist: SharedWatchlistSnapshot | null = null;
let inflightWatchlist: Promise<SharedWatchlistSnapshot> | null = null;

export function invalidateUnifiedMarkets(): void {
  cachedSnapshot = null;
}

export function invalidateUnifiedWatchlists(): void {
  cachedWatchlist = null;
}

if (typeof window !== "undefined") {
  window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, () => {
    invalidateUnifiedMarkets();
  });
  window.addEventListener("fased:watchlists-updated", () => {
    invalidateUnifiedWatchlists();
  });
}

/**
 * Single shared instrument loader for BOTH #trade and #news.
 * Discovers enabled exchange & reference plugins once, fetches their instrument catalogs
 * in parallel with 60s TTL + in-flight deduplication, and seeds `livePriceStore`.
 */
export async function loadUnifiedMarketSnapshot(
  core: MarketRequestClient,
  opts?: { force?: boolean; signal?: AbortSignal },
): Promise<UnifiedMarketSnapshot> {
  const now = Date.now();
  if (
    !opts?.force &&
    cachedSnapshot &&
    now - cachedSnapshot.fetchedAt < SNAPSHOT_TTL_MS
  ) {
    return cachedSnapshot;
  }
  if (!opts?.force && inflightSnapshot) {
    return inflightSnapshot;
  }

  const work = (async (): Promise<UnifiedMarketSnapshot> => {
    let enabledVenues: string[] = ["hyperliquid", "lighter"];
    try {
      const pluginsRes = await fetchDataPlugins(core);
      const exPlugins = (pluginsRes?.plugins ?? []).filter(
        (p) =>
          p.category === "exchanges" &&
          (p.enabled || p.dataFeedEnabled) &&
          p.supportsFeed,
      );
      if (exPlugins.length > 0) {
        enabledVenues = Array.from(
          new Set(exPlugins.map((p) => p.id.trim().toLowerCase())),
        );
      }
    } catch {
      // Fallback to primary tradable venues if plugins endpoint unavailable.
    }

    const catalogVenues = enabledVenues.filter((v) =>
      CATALOG_INSTRUMENT_VENUES.has(v),
    );
    if (catalogVenues.length === 0) {
      catalogVenues.push("hyperliquid");
    }

    const perVenue = await Promise.all(
      catalogVenues.map((venue) =>
        fetchInstruments(core, venue, opts?.signal).catch(() => []),
      ),
    );

    const instruments: Instrument[] = [];
    for (const list of perVenue) {
      if (list.length > 0) {
        livePriceStore.seedInstruments(list);
        instruments.push(...list);
      }
    }

    const snap: UnifiedMarketSnapshot = {
      instruments,
      enabledVenues,
      paperVenues: enabledVenues.filter((v) => isPaperReferenceVenue(v)),
      fetchedAt: Date.now(),
    };
    if (instruments.length > 0) {
      cachedSnapshot = snap;
    }
    return snap;
  })().finally(() => {
    inflightSnapshot = null;
  });

  inflightSnapshot = work;
  return work;
}

/**
 * Single shared Watchlist loader across #trade and #news.
 * Returns strictly the user's saved #trade watchlist items when present, falling back
 * to DEFAULT_WATCHLIST_ITEMS only when no saved watchlists exist yet.
 */
export async function loadSharedWatchlistItems(
  core: MarketRequestClient,
  opts?: { force?: boolean; signal?: AbortSignal },
): Promise<SharedWatchlistSnapshot> {
  const now = Date.now();
  if (
    !opts?.force &&
    cachedWatchlist &&
    now - cachedWatchlist.fetchedAt < WATCHLIST_TTL_MS
  ) {
    return cachedWatchlist;
  }
  if (!opts?.force && inflightWatchlist) {
    return inflightWatchlist;
  }

  const work = (async (): Promise<SharedWatchlistSnapshot> => {
    const wls = await fetchWatchlists(core, opts?.signal).catch(() => []);
    const allSaved: WatchlistItem[] = [];
    const seen = new Set<string>();
    for (const wl of wls) {
      for (const item of wl.items ?? []) {
        const key = `${item.venue.toLowerCase()}:${item.symbol.toUpperCase()}`;
        if (seen.has(key)) continue;
        seen.add(key);
        allSaved.push({
          ...item,
          section: inferWatchlistSection(item.venue, item.symbol, item.section),
        });
      }
    }
    const hasUserSaved = allSaved.length > 0;
    const items = hasUserSaved
      ? allSaved
      : DEFAULT_WATCHLIST_ITEMS.map((item) => ({
          ...item,
          section: inferWatchlistSection(item.venue, item.symbol, item.section),
        }));
    const snap: SharedWatchlistSnapshot = {
      items,
      hasUserSaved,
      fetchedAt: Date.now(),
    };
    cachedWatchlist = snap;
    return snap;
  })().finally(() => {
    inflightWatchlist = null;
  });

  inflightWatchlist = work;
  return work;
}
