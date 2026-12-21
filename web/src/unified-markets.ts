import { DATA_PLUGINS_CHANGED_EVENT, fetchDataPlugins } from "./data-plugins";

import {
  createMarketReads,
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

export function defaultWatchlistItems(): WatchlistItem[] {
  return DEFAULT_WATCHLIST_ITEMS.map((item) => ({
    ...item,
    section: inferWatchlistSection(item.venue, item.symbol, item.section),
  }));
}

export function watchlistKey({
  venue,
  symbol,
}: Pick<WatchlistItem, "venue" | "symbol">) {
  const v = venue.toLowerCase();
  return v + ":" + (v === "solana" ? symbol : symbol.toUpperCase());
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
 * in parallel with 60s TTL + in-flight deduplication, with prices published only by fetchInstruments.
 */
const markets = createMarketReads();
export const invalidateUnifiedMarkets = markets.invalidate;
export function loadUnifiedMarketSnapshot(
  core: MarketRequestClient,
  opts?: { force?: boolean; signal?: AbortSignal },
) {
  return markets.load<UnifiedMarketSnapshot>(
    core,
    "markets",
    SNAPSHOT_TTL_MS,
    async (signal) => {
      let enabledVenues: string[] = ["hyperliquid", "lighter"];
      try {
        const pluginsRes = await fetchDataPlugins(core, signal);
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

      signal.throwIfAborted();
      const catalogVenues = enabledVenues.filter((v) =>
        CATALOG_INSTRUMENT_VENUES.has(v),
      );
      if (catalogVenues.length === 0) {
        catalogVenues.push("hyperliquid");
      }

      const perVenue = await Promise.all(
        catalogVenues.map((venue) =>
          fetchInstruments(core, venue, signal).catch(() => []),
        ),
      );

      signal.throwIfAborted();
      const instruments = perVenue.flat();
      const snap: UnifiedMarketSnapshot = {
        instruments,
        enabledVenues,
        paperVenues: enabledVenues.filter((v) => isPaperReferenceVenue(v)),
        fetchedAt: Date.now(),
      };
      return snap;
    },
    opts?.signal,
    opts?.force,
    (snap) => snap.instruments.length > 0,
  );
}

/**
 * Single shared Watchlist loader across #trade and #news.
 * Returns strictly the user's saved #trade watchlist items when present, falling back
 * to DEFAULT_WATCHLIST_ITEMS only when no saved watchlists exist yet.
 */
const watchlists = createMarketReads();
export const invalidateUnifiedWatchlists = watchlists.invalidate;
export function loadSharedWatchlistItems(
  core: MarketRequestClient,
  opts?: { force?: boolean; signal?: AbortSignal },
) {
  return watchlists.load<SharedWatchlistSnapshot>(
    core,
    "watchlists",
    WATCHLIST_TTL_MS,
    async (signal) => {
      const wls = await fetchWatchlists(core, signal);
      const allSaved: WatchlistItem[] = [];
      const seen = new Set<string>();
      for (const wl of wls) {
        for (const item of wl.items ?? []) {
          const key = watchlistKey(item);
          if (seen.has(key)) continue;
          seen.add(key);
          allSaved.push({
            ...item,
            section: inferWatchlistSection(
              item.venue,
              item.symbol,
              item.section,
            ),
          });
        }
      }
      const hasUserSaved = wls.length > 0;
      const items = hasUserSaved ? allSaved : defaultWatchlistItems();
      const snap: SharedWatchlistSnapshot = {
        items,
        hasUserSaved,
        fetchedAt: Date.now(),
      };
      return snap;
    },
    opts?.signal,
    opts?.force,
  );
}

export function formatPriceSmart(px?: number): string {
  if (typeof px !== "number" || !Number.isFinite(px) || px <= 0) return "—";
  if (px >= 1000) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 1 })}`;
  }
  if (px >= 1) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 3 })}`;
  }
  return `$${px.toPrecision(4)}`;
}
