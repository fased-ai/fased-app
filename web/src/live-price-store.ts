import { useSyncExternalStore } from "react";
import type { Instrument } from "./market-data";

export interface LivePriceEntry {
  price: number;
  bid?: number;
  ask?: number;
  prevDayPrice?: number;
  change24hPct?: number;
  fundingRate?: number;
  openInterestUsd?: number;
  volume24hUsd?: number;
  updatedAt: number;
  source: "mids" | "trade" | "candle" | "book" | "rest";
}

export interface LivePriceLookupOpts {
  coinId?: string;
  network?: "mainnet" | "testnet";
}

function normalizeVenueKey(
  venue: string | undefined,
  network?: "mainnet" | "testnet",
): string {
  const v = (venue ?? "").trim().toLowerCase();
  if (!v) return "";
  if (v === "hyperliquid" || v === "hyperliquid_testnet") {
    return network === "testnet" || v === "hyperliquid_testnet"
      ? "hyperliquid_testnet"
      : "hyperliquid";
  }
  if (v === "lighter" || v === "lighter_testnet") {
    return network === "testnet" || v === "lighter_testnet"
      ? "lighter_testnet"
      : "lighter";
  }
  return v;
}

function normalizeSymbolCore(venueKey: string, rawSymbol: string): string {
  const trimmed = (rawSymbol ?? "").trim();
  if (!trimmed) return "";
  if (venueKey === "solana") {
    // Base58 Solana mints are case-sensitive.
    return trimmed;
  }
  if (venueKey === "hyperliquid" || venueKey === "hyperliquid_testnet") {
    if (trimmed.startsWith("@")) return trimmed;
    if (trimmed.includes("/")) return trimmed.toUpperCase();
    // Strip display/contract suffixes (-PERP, -USDC, -USD) while preserving HIP-3 dex prefix & kPEPE casing.
    const colonIdx = trimmed.indexOf(":");
    const prefix =
      colonIdx >= 0 ? trimmed.slice(0, colonIdx + 1).toLowerCase() : "";
    let body = colonIdx >= 0 ? trimmed.slice(colonIdx + 1) : trimmed;
    const upperBody = body.toUpperCase();
    if (upperBody.endsWith("-PERP")) {
      body = body.slice(0, -5);
    } else if (upperBody.endsWith("-USDC")) {
      body = body.slice(0, -5);
    } else if (upperBody.endsWith("-USD")) {
      body = body.slice(0, -4);
    }
    if (
      body.length > 1 &&
      body[0] === "k" &&
      body[1] === body[1].toUpperCase()
    ) {
      return `${prefix}k${body.slice(1).toUpperCase()}`;
    }
    return `${prefix}${body.toUpperCase()}`;
  }
  if (venueKey === "lighter" || venueKey === "lighter_testnet") {
    if (trimmed.includes("/")) return trimmed.toUpperCase();
    let up = trimmed.toUpperCase();
    if (up.endsWith("-PERP")) up = up.slice(0, -5);
    else if (up.endsWith("-USDC")) up = up.slice(0, -5);
    else if (up.endsWith("-USD")) up = up.slice(0, -4);
    return up;
  }
  if (venueKey === "binance") {
    // Keep Binance Futures (e.g. BTCUSDT-PERP) distinct from Spot (BTCUSDT).
    return trimmed.toUpperCase();
  }
  const up = trimmed.toUpperCase();
  return up.endsWith("-PERP") ? up.slice(0, -5) : up;
}

export function buildLivePriceKey(
  venue: string | undefined,
  symbol: string | undefined,
  network?: "mainnet" | "testnet",
): string {
  const v = normalizeVenueKey(venue, network);
  const s = normalizeSymbolCore(v, symbol ?? "");
  if (!v || !s) return "";
  return `${v}|${s}`;
}

class LivePriceStore {
  // The header samples this clock separately. Identical prices must not
  // invalidate every quote subscriber's React snapshot.
  private observations = new WeakMap<
    LivePriceEntry,
    {
      at: number;
      clock: "source" | "receipt";
      source: LivePriceEntry["source"];
    }
  >();

  observation(entry: LivePriceEntry) {
    return this.observations.get(entry);
  }

  private entries = new Map<string, LivePriceEntry>();
  private aliases = new Map<string, string>();
  private latestMid = new Map<string, number>();
  private listeners = new Map<string, Set<() => void>>();

  private resolveKey(rawKey: string): string {
    if (!rawKey) return "";
    return this.aliases.get(rawKey) ?? rawKey;
  }

  private registerAlias(aliasKey: string, canonicalKey: string): void {
    if (!aliasKey || !canonicalKey || aliasKey === canonicalKey) return;
    this.aliases.set(aliasKey, canonicalKey);
  }

  private notifyKey(canonicalKey: string): void {
    const direct = this.listeners.get(canonicalKey);
    if (direct && direct.size > 0) {
      for (const fn of direct) fn();
    }
  }

  private notifyKeys(keys: Iterable<string>): void {
    const notified = new Set<string>();
    for (const k of keys) {
      if (!k || notified.has(k)) continue;
      notified.add(k);
      this.notifyKey(k);
    }
  }

  subscribeKey(
    venue: string | undefined,
    symbol: string | undefined,
    listener: () => void,
    opts?: LivePriceLookupOpts,
  ): () => void {
    const k1 = buildLivePriceKey(venue, symbol, opts?.network);
    const k2 = opts?.coinId
      ? buildLivePriceKey(venue, opts.coinId, opts?.network)
      : "";
    const targets = new Set<string>();
    if (k1) {
      targets.add(k1);
      const res1 = this.resolveKey(k1);
      if (res1) targets.add(res1);
    }
    if (k2) {
      targets.add(k2);
      const res2 = this.resolveKey(k2);
      if (res2) targets.add(res2);
    }
    if (targets.size === 0) return () => {};
    for (const key of targets) {
      let set = this.listeners.get(key);
      if (!set) {
        set = new Set();
        this.listeners.set(key, set);
      }
      set.add(listener);
    }
    return () => {
      for (const key of targets) {
        const set = this.listeners.get(key);
        if (!set) continue;
        set.delete(listener);
        if (set.size === 0) this.listeners.delete(key);
      }
    };
  }

  getEntry(
    venue: string | undefined,
    symbol: string | undefined,
    opts?: LivePriceLookupOpts,
  ): LivePriceEntry | undefined {
    const k1 = buildLivePriceKey(venue, symbol, opts?.network);
    if (k1) {
      const hit = this.entries.get(this.resolveKey(k1)) ?? this.entries.get(k1);
      if (hit) return hit;
    }
    if (opts?.coinId) {
      const k2 = buildLivePriceKey(venue, opts.coinId, opts?.network);
      if (k2) {
        return this.entries.get(this.resolveKey(k2)) ?? this.entries.get(k2);
      }
    }
    return undefined;
  }

  getPrice(
    venue: string | undefined,
    symbol: string | undefined,
    opts?: LivePriceLookupOpts,
  ): number {
    return this.getEntry(venue, symbol, opts)?.price ?? 0;
  }

  private writeEntry(
    venueKey: string,
    symbol: string,
    coinId: string | undefined,
    patch: Partial<LivePriceEntry> & {
      price: number;
      source: LivePriceEntry["source"];
      updatedAt?: number;
    },
  ): string[] {
    if (!venueKey || !Number.isFinite(patch.price) || patch.price <= 0) {
      return [];
    }
    const symKey = buildLivePriceKey(venueKey, symbol);
    const coinKey = coinId ? buildLivePriceKey(venueKey, coinId) : "";
    const primaryKey = this.resolveKey(coinKey || symKey);
    if (!primaryKey) return [];
    if (symKey && coinKey && symKey !== coinKey) {
      this.registerAlias(symKey, primaryKey);
      this.registerAlias(coinKey, primaryKey);
    }
    const prev = this.entries.get(primaryKey);
    const now = patch.updatedAt ?? Date.now();
    // HTTP seeds and streamed mids share the server clock. A repeated price
    // advances ordering without replacing the React snapshot or notifying.
    if (patch.source === "mids") {
      if (
        !Number.isSafeInteger(now) ||
        now <= 0 ||
        now < (this.latestMid.get(primaryKey) ?? 0)
      )
        return [];
      this.latestMid.set(primaryKey, now);
    }
    // Unchanged ticks advance the observation without changing the snapshot.
    const prior =
      prev && patch.source === "rest" ? this.observation(prev) : undefined;
    if (
      prev &&
      patch.source === "rest" &&
      prior &&
      prior.source !== "rest" &&
      now - prior.at < 10_000
    ) {
      // Still enrich static metadata (prevDayPrice / funding / OI / vol) without regressing live price.
      const nextPrevDay = patch.prevDayPrice ?? prev.prevDayPrice;
      const nextChange =
        nextPrevDay && nextPrevDay > 0
          ? ((prev.price - nextPrevDay) / nextPrevDay) * 100
          : (patch.change24hPct ?? prev.change24hPct);
      const enriched: LivePriceEntry = {
        ...prev,
        prevDayPrice: nextPrevDay,
        change24hPct: nextChange,
        fundingRate: patch.fundingRate ?? prev.fundingRate,
        openInterestUsd: patch.openInterestUsd ?? prev.openInterestUsd,
        volume24hUsd: patch.volume24hUsd ?? prev.volume24hUsd,
      };
      if (
        enriched.prevDayPrice === prev.prevDayPrice &&
        enriched.change24hPct === prev.change24hPct &&
        enriched.fundingRate === prev.fundingRate &&
        enriched.openInterestUsd === prev.openInterestUsd &&
        enriched.volume24hUsd === prev.volume24hUsd
      ) {
        return [];
      }
      this.observations.set(enriched, prior);
      this.entries.set(primaryKey, enriched);
      return [primaryKey, symKey, coinKey].filter(Boolean);
    }

    const observation = {
      source: patch.source,
      at: now,
      clock:
        patch.updatedAt == null || patch.source === "rest"
          ? ("receipt" as const)
          : ("source" as const),
    };
    const prevDay = patch.prevDayPrice ?? prev?.prevDayPrice;
    let change24hPct = patch.change24hPct ?? prev?.change24hPct;
    if (prevDay && prevDay > 0) {
      change24hPct = ((patch.price - prevDay) / prevDay) * 100;
    }
    if (
      prev &&
      prev.price === patch.price &&
      prev.bid === (patch.bid ?? prev.bid) &&
      prev.ask === (patch.ask ?? prev.ask) &&
      prev.prevDayPrice === prevDay &&
      prev.change24hPct === change24hPct &&
      prev.fundingRate === (patch.fundingRate ?? prev.fundingRate) &&
      prev.openInterestUsd ===
        (patch.openInterestUsd ?? prev.openInterestUsd) &&
      prev.volume24hUsd === (patch.volume24hUsd ?? prev.volume24hUsd)
    ) {
      this.observations.set(prev, observation);
      return [];
    }
    const next: LivePriceEntry = {
      price: patch.price,
      bid: patch.bid ?? prev?.bid,
      ask: patch.ask ?? prev?.ask,
      prevDayPrice: prevDay,
      change24hPct,
      fundingRate: patch.fundingRate ?? prev?.fundingRate,
      openInterestUsd: patch.openInterestUsd ?? prev?.openInterestUsd,
      volume24hUsd: patch.volume24hUsd ?? prev?.volume24hUsd,
      updatedAt: now,
      source: patch.source,
    };
    this.observations.set(next, observation);
    this.entries.set(primaryKey, next);
    return [primaryKey, symKey, coinKey].filter(Boolean);
  }

  updatePrice(
    venue: string | undefined,
    symbol: string | undefined,
    price: number,
    opts?: LivePriceLookupOpts & {
      source?: LivePriceEntry["source"];
      bid?: number;
      ask?: number;
      change24hPct?: number;
      prevDayPrice?: number;
      volume24hUsd?: number;
      updatedAt?: number;
    },
  ): void {
    const venueKey = normalizeVenueKey(venue, opts?.network);
    if (!venueKey || !symbol) return;
    const touched = this.writeEntry(venueKey, symbol, opts?.coinId, {
      price,
      bid: opts?.bid,
      ask: opts?.ask,
      change24hPct: opts?.change24hPct,
      prevDayPrice: opts?.prevDayPrice,
      volume24hUsd: opts?.volume24hUsd,
      source: opts?.source ?? "trade",
      updatedAt: opts?.updatedAt,
    });
    if (touched.length > 0) this.notifyKeys(touched);
  }

  seedInstruments(
    instruments: Instrument[],
    network?: "mainnet" | "testnet",
  ): void {
    if (!instruments.length) return;
    const now = Date.now();
    const touched: string[] = [];
    for (const inst of instruments) {
      const venueKey = normalizeVenueKey(inst.venue, network);
      if (!venueKey) continue;
      const px = inst.markPrice ?? 0;
      if (!Number.isFinite(px) || px <= 0) continue;
      const prevDay =
        typeof inst.prevDayPrice === "number" &&
        Number.isFinite(inst.prevDayPrice) &&
        inst.prevDayPrice > 0
          ? inst.prevDayPrice
          : inst.change24hPct != null &&
              Number.isFinite(inst.change24hPct) &&
              inst.change24hPct > -99.9
            ? px / (1 + inst.change24hPct / 100)
            : undefined;
      const keys = this.writeEntry(venueKey, inst.symbol, inst.coinId, {
        price: px,
        prevDayPrice: prevDay,
        change24hPct: inst.change24hPct,
        fundingRate: inst.fundingRate,
        openInterestUsd: inst.openInterestUsd,
        volume24hUsd: inst.volume24hUsd,
        source: "rest",
        updatedAt: now,
      });
      for (const k of keys) touched.push(k);
    }
    if (touched.length > 0) this.notifyKeys(touched);
  }

  applyAllMids(
    venue: string,
    mids: Record<string, number>,
    timestamp?: number,
    network?: "mainnet" | "testnet",
  ): void {
    const venueKey = normalizeVenueKey(venue, network);
    if (!venueKey || !mids || timestamp == null) return;
    const touched: string[] = [];
    for (const [coin, px] of Object.entries(mids)) {
      if (!Number.isFinite(px) || px <= 0) continue;
      const keys = this.writeEntry(venueKey, coin, coin, {
        price: px,
        source: "mids",
        updatedAt: timestamp,
      });
      for (const k of keys) touched.push(k);
    }
    if (touched.length > 0) this.notifyKeys(touched);
  }

  reset(): void {
    this.observations = new WeakMap();
    this.entries.clear();
    this.aliases.clear();
    this.latestMid.clear();
    this.listeners.clear();
  }
}

export const livePriceStore = new LivePriceStore();

export function useLivePrice(
  venue: string | undefined,
  symbol: string | undefined,
  opts?: LivePriceLookupOpts,
): LivePriceEntry | undefined {
  const coinId = opts?.coinId;
  const network = opts?.network;
  return useSyncExternalStore(
    (onStoreChange) =>
      livePriceStore.subscribeKey(venue, symbol, onStoreChange, {
        coinId,
        network,
      }),
    () => livePriceStore.getEntry(venue, symbol, { coinId, network }),
    () => undefined,
  );
}
