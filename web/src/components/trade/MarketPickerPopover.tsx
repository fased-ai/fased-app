import { memo, useEffect, useMemo, useRef, useState } from "react";
import { useCore } from "../../core";
import { ChevronDown, ShieldCheck, Star } from "../../icons";
import { livePriceStore, useLivePrice } from "../../live-price-store";
import {
  classifyHyperliquidMarketCategory,
  fetchInstruments,
  fetchMultiChainDEXPools,
  fetchWatchlists,
  formatCompactMarketCap,
  formatCompactTokenAge,
  formatCompactVolume,
  formatHyperliquidDisplayPair,
  formatHyperliquidFunding8h,
  formatMarketPrice,
  formatSubscriptUsdPrice,
  inferWatchlistSection,
  isReferenceOnlyVenue,
  pluginIdForMarketVenue,
  saveWatchlist,
  venueDisplayName,
  DEFAULT_WATCHLIST_SECTIONS,
  type CustomFeedSummary,
  type Instrument,
  type MultiChainDEXPool,
  type Watchlist,
} from "../../market-data";
import { updateDataPlugin } from "../../data-plugins";
import {
  favoriteMarketKey,
  isFavoriteMarket,
  loadFavoriteMarkets,
  saveFavoriteMarkets,
  toggleFavoriteMarket,
  type FavoriteMarketItem,
} from "./pr5c2-helpers";
import { REFERENCE_SYMBOL_PRESETS } from "./reference-overlays";
import { useUI } from "../../ui-preferences";
import {
  BASE58_MINT_RE,
  SOLANA_COMMON_TOKENS,
  discoverSolanaTokens,
  lookupSolanaTokenMeta,
  searchSolanaTokens,
  type SolanaDiscoverCategory,
  type SolanaTokenMeta,
  type WalletBalanceResult,
} from "../../wallets";
import { TokenAvatar } from "../wallets/TokenAvatar";
import { MarketAssetIcon } from "../shared/MarketAssetIcon";
import { cleanDisplayTicker } from "../../unified-markets";
import { shortAddress } from "../wallets/wallet-helpers";

export interface MarketSelection {
  venue: string;
  symbol: string;
  coinId?: string;
  label?: string;
}

interface SolanaListRow {
  mint: string;
  symbol: string;
  name?: string;
  logoUri?: string;
  priceUsd?: number;
  change24hPct?: number | null;
  marketCapUsd?: number;
  volume24hUsd?: number;
  netVolume24hUsd?: number;
  liquidityUsd?: number;
  createdAtSec?: number;
  verified?: boolean | null;
}

const SOL_DISCOVER_CACHE = new Map<
  string,
  { at: number; tokens: SolanaTokenMeta[] }
>();

const PRIMARY_PICKER_VENUES = [
  "hyperliquid",
  "lighter",
  "solana",
  "binance",
  "custom",
] as const;

const EXTRA_DATA_VENUES = [
  "yahoo",
  "dex",
  "bybit",
  "okx",
  "coinbase",
  "kraken",
  "deribit",
  "fred",
] as const;

const DEX_CHAINS = [
  { id: "base", label: "Base" },
  { id: "arbitrum", label: "Arbitrum" },
  { id: "eth", label: "Ethereum" },
  { id: "bsc", label: "BSC" },
  { id: "polygon_pos", label: "Polygon" },
  { id: "optimism", label: "Optimism" },
  { id: "avax", label: "Avalanche" },
] as const;

const SOL_DISCOVER_TABS: ReadonlyArray<{
  id: SolanaDiscoverCategory;
  label: string;
  testId: string;
}> = [
  { id: "all", label: "All", testId: "sol-cat-all" },
  { id: "stocks", label: "Stocks", testId: "sol-cat-stocks" },
  { id: "etfs", label: "ETFs", testId: "sol-cat-etfs" },
  { id: "commodities", label: "Commodities", testId: "sol-cat-commodities" },
  { id: "defi", label: "DeFi", testId: "sol-cat-defi" },
  { id: "bridged", label: "Bridged", testId: "sol-cat-bridged" },
  { id: "rwa", label: "RWA", testId: "sol-cat-rwa" },
];

export function resolveHyperliquidSymbolInput(
  raw: string,
  instruments: Instrument[],
): MarketSelection | null {
  const clean = raw.trim();
  if (!clean) return null;
  const lower = clean.toLowerCase();
  const matched = instruments.find(
    (it) =>
      it.symbol.toLowerCase() === lower ||
      it.base.toLowerCase() === lower ||
      (it.coinId && it.coinId.toLowerCase() === lower),
  );
  if (matched) {
    return {
      venue: "hyperliquid",
      symbol: matched.symbol,
      coinId: matched.coinId || matched.symbol,
      label: formatHyperliquidDisplayPair(matched),
    };
  }
  const sym = /^k[A-Za-z0-9]+$/.test(clean)
    ? `k${clean.slice(1).toUpperCase()}`
    : clean.includes(":") || clean.startsWith("#")
      ? clean
      : clean.toUpperCase().replace(/-USDC$/i, "");
  return {
    venue: "hyperliquid",
    symbol: sym,
    coinId: sym,
    label: formatHyperliquidDisplayPair(sym),
  };
}

type HlTab =
  | "all"
  | "crypto"
  | "perp"
  | "spot"
  | "stocks"
  | "indices"
  | "commodities"
  | "forex"
  | "hip3";

type LighterTab =
  | "all"
  | "crypto"
  | "perp"
  | "spot"
  | "stocks"
  | "indices"
  | "commodities"
  | "forex";

type BinanceTab = "all" | "perp" | "spot" | "commodities" | "forex";

type MarketSortCol =
  | "symbol"
  | "markPrice"
  | "change24hPct"
  | "funding8h"
  | "volume24hUsd"
  | "openInterestUsd";

const HL_TABS: ReadonlyArray<{ id: HlTab; label: string; testId: string }> = [
  { id: "all", label: "All", testId: "hl-tab-all" },
  { id: "crypto", label: "Crypto", testId: "hl-tab-crypto" },
  { id: "perp", label: "Perps", testId: "hl-tab-perp" },
  { id: "spot", label: "Spot", testId: "hl-tab-spot" },
  { id: "stocks", label: "Stocks", testId: "hl-tab-stocks" },
  { id: "indices", label: "Indices", testId: "hl-tab-indices" },
  { id: "commodities", label: "Commodities", testId: "hl-tab-commodities" },
  { id: "forex", label: "Forex", testId: "hl-tab-forex" },
  { id: "hip3", label: "HIP-3", testId: "hl-tab-hip3" },
];

const LIGHTER_TABS: ReadonlyArray<{
  id: LighterTab;
  label: string;
  testId: string;
}> = [
  { id: "all", label: "All", testId: "lighter-tab-all" },
  { id: "crypto", label: "Crypto", testId: "lighter-tab-crypto" },
  { id: "perp", label: "Perps", testId: "lighter-tab-perp" },
  { id: "spot", label: "Spot", testId: "lighter-tab-spot" },
  { id: "stocks", label: "Stocks", testId: "lighter-tab-stocks" },
  { id: "indices", label: "Indices", testId: "lighter-tab-indices" },
  {
    id: "commodities",
    label: "Commodities",
    testId: "lighter-tab-commodities",
  },
  { id: "forex", label: "Forex", testId: "lighter-tab-forex" },
];

const BINANCE_TABS: ReadonlyArray<{
  id: BinanceTab;
  label: string;
  testId: string;
}> = [
  { id: "all", label: "All", testId: "binance-tab-all" },
  { id: "perp", label: "Perps", testId: "binance-tab-perp" },
  { id: "spot", label: "Spot", testId: "binance-tab-spot" },
  {
    id: "commodities",
    label: "Commodities",
    testId: "binance-tab-commodities",
  },
  { id: "forex", label: "Forex", testId: "binance-tab-forex" },
];

function classifyUnifiedInstrumentCategory(inst: Instrument): string {
  const cat = (inst.category ?? "").trim().toLowerCase();
  if (
    cat === "stocks" ||
    cat === "indices" ||
    cat === "commodities" ||
    cat === "forex"
  ) {
    return cat;
  }
  const ac = (inst.assetClass ?? "").trim().toLowerCase();
  if (ac === "equity" || ac === "stock" || ac === "stocks") return "stocks";
  if (ac === "index" || ac === "indices") return "indices";
  if (ac === "commodity" || ac === "commodities") return "commodities";
  if (ac === "fx" || ac === "forex") return "forex";
  return classifyHyperliquidMarketCategory(inst);
}

const LiveVenueMarketPriceCells = memo(function LiveVenueMarketPriceCells({
  venue,
  inst,
  network,
  showAbsDelta = false,
}: {
  venue: string;
  inst: Instrument;
  network?: "mainnet" | "testnet";
  showAbsDelta?: boolean;
}) {
  const quote = useLivePrice(venue, inst.symbol, {
    coinId: inst.coinId,
    network,
  });
  const price = quote?.price ?? inst.markPrice ?? 0;
  const prev = quote?.prevDayPrice ?? inst.prevDayPrice ?? 0;
  const chg = quote?.change24hPct ?? inst.change24hPct ?? 0;
  const absDelta = showAbsDelta && prev > 0 && price > 0 ? price - prev : null;
  return (
    <>
      <td className="mono">{price > 0 ? formatMarketPrice(price) : "—"}</td>
      <td className={`mono ${chg >= 0 ? "wt-pos" : "wt-neg"}`}>
        {price > 0
          ? absDelta !== null
            ? `${absDelta >= 0 ? "+" : "-"}${formatMarketPrice(Math.abs(absDelta))} / ${chg >= 0 ? "+" : ""}${chg.toFixed(2)}%`
            : `${chg >= 0 ? "+" : ""}${chg.toFixed(2)}%`
          : "—"}
      </td>
    </>
  );
});

const LiveFavoritePriceCells = memo(function LiveFavoritePriceCells({
  fav,
  hlNetwork,
  lighterNetwork = "mainnet",
}: {
  fav: FavoriteMarketItem;
  hlNetwork: "mainnet" | "testnet";
  lighterNetwork?: "mainnet" | "testnet";
}) {
  const v = fav.venue.trim().toLowerCase();
  const preferredNet =
    v === "hyperliquid"
      ? hlNetwork
      : v === "lighter"
        ? lighterNetwork
        : undefined;
  const primaryQuote = useLivePrice(v, fav.symbol, {
    coinId: fav.coinId,
    network: preferredNet,
  });
  const mainnetFallback = useLivePrice(
    preferredNet === "testnet" ? v : undefined,
    preferredNet === "testnet" ? fav.symbol : undefined,
    {
      coinId: fav.coinId,
      network: "mainnet",
    },
  );
  const quote =
    primaryQuote && primaryQuote.price > 0 ? primaryQuote : mainnetFallback;
  const price = quote?.price ?? 0;
  const chg = quote?.change24hPct;
  const vol = quote?.volume24hUsd ?? 0;
  return (
    <>
      <td className="mono">
        {price > 0
          ? v === "solana"
            ? formatSubscriptUsdPrice(price)
            : formatMarketPrice(price)
          : "—"}
      </td>
      <td
        className={`mono ${
          typeof chg === "number" ? (chg >= 0 ? "wt-pos" : "wt-neg") : "subtle"
        }`}
      >
        {typeof chg === "number"
          ? `${chg >= 0 ? "+" : ""}${chg.toFixed(2)}%`
          : "—"}
      </td>
      <td className="mono subtle">
        {vol > 0 ? `$${formatCompactVolume(vol)}` : "—"}
      </td>
    </>
  );
});

const LiveSolanaPriceCell = memo(function LiveSolanaPriceCell({
  mint,
  fallbackPrice,
  fallbackChangePct,
}: {
  mint: string;
  fallbackPrice?: number;
  fallbackChangePct?: number | null;
}) {
  const quote = useLivePrice("solana", mint);
  const price = quote?.price ?? fallbackPrice ?? 0;
  const chg =
    quote?.change24hPct !== undefined ? quote.change24hPct : fallbackChangePct;
  return (
    <td className="mono">
      <div>{price > 0 ? formatSubscriptUsdPrice(price) : "—"}</div>
      <span
        className={`trd-sol-sub-val ${
          typeof chg === "number" ? (chg >= 0 ? "wt-pos" : "wt-neg") : "subtle"
        }`}
      >
        {typeof chg === "number"
          ? `${chg >= 0 ? "+" : ""}${chg.toFixed(2)}%`
          : "—"}
      </span>
    </td>
  );
});

function mergeFavoritesWithWatchlist(
  local: FavoriteMarketItem[],
  watchlists: Watchlist[],
): FavoriteMarketItem[] {
  const byKey = new Map<string, FavoriteMarketItem>();
  const primaryWl = watchlists[0];
  if (primaryWl) {
    for (const item of primaryWl.items ?? []) {
      const v = item.venue.trim().toLowerCase();
      const s = item.symbol.trim();
      if (!v || !s) continue;
      const k = favoriteMarketKey(v, s);
      byKey.set(k, {
        venue: v,
        symbol: s,
        label: item.label || s,
      });
    }
  }
  for (const fav of local) {
    const k = favoriteMarketKey(fav.venue, fav.symbol);
    if (!byKey.has(k)) {
      byKey.set(k, fav);
    }
  }
  return Array.from(byKey.values());
}

export function MarketPickerPopover({
  venues,
  activeVenue,
  activeSymbol,
  hlNetwork = "mainnet",
  lighterNetwork = "mainnet",
  hlInstruments = [],
  solanaBalance,
  customFeeds = [],
  showReferenceFeeds = false,
  onToggleReferenceFeeds,
  onSelect,
  onClose,
}: {
  venues: readonly string[];
  activeVenue: string;
  activeSymbol: string;
  hlNetwork?: "mainnet" | "testnet";
  lighterNetwork?: "mainnet" | "testnet";
  hlInstruments?: Instrument[];
  solanaBalance?: WalletBalanceResult | null;
  customFeeds?: CustomFeedSummary[];
  showReferenceFeeds?: boolean;
  onToggleReferenceFeeds?: (show: boolean) => void;
  onSelect: (sel: MarketSelection) => void;
  onClose: () => void;
}) {
  const { t } = useUI();
  const core = useCore();
  const normActiveVenue = activeVenue.trim().toLowerCase();
  const activeTestnetVenue: "hyperliquid" | "lighter" | null =
    hlNetwork === "testnet"
      ? "hyperliquid"
      : lighterNetwork === "testnet"
        ? "lighter"
        : null;
  const [showAllMainnetVenues, setShowAllMainnetVenues] = useState(false);
  const [draftVenue, setDraftVenue] = useState<string>(() => {
    if (activeTestnetVenue) {
      return activeTestnetVenue;
    }
    if (
      (PRIMARY_PICKER_VENUES as readonly string[]).includes(normActiveVenue) ||
      (EXTRA_DATA_VENUES as readonly string[]).includes(normActiveVenue)
    ) {
      return normActiveVenue;
    }
    return "hyperliquid";
  });
  const [moreMenuOpen, setMoreMenuOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [hlTab, setHlTab] = useState<HlTab>("all");
  const [hlStrict, setHlStrict] = useState<"strict" | "all">("strict");
  const [hlSort, setHlSort] = useState<{
    col: MarketSortCol;
    dir: "asc" | "desc";
  }>({ col: "volume24hUsd", dir: "desc" });
  const [lighterTab, setLighterTab] = useState<LighterTab>("all");
  const [binanceTab, setBinanceTab] = useState<BinanceTab>("all");
  const [refSort, setRefSort] = useState<{
    col: MarketSortCol;
    dir: "asc" | "desc";
  }>({ col: "volume24hUsd", dir: "desc" });

  const [solCategory, setSolCategory] = useState<SolanaDiscoverCategory>("all");
  const [solDiscover, setSolDiscover] = useState<SolanaTokenMeta[]>([]);
  const [loadingSolDiscover, setLoadingSolDiscover] = useState(false);
  const [solanaResults, setSolanaResults] = useState<SolanaTokenMeta[]>([]);
  const [solanaLookupMeta, setSolanaLookupMeta] =
    useState<SolanaTokenMeta | null>(null);
  const [searchingSol, setSearchingSol] = useState(false);

  const [refInstruments, setRefInstruments] = useState<Instrument[]>([]);
  const [loadingRefInst, setLoadingRefInst] = useState(false);

  const [dexChain, setDexChain] = useState<string>("base");
  const [dexPools, setDexPools] = useState<MultiChainDEXPool[]>([]);
  const [loadingDexPools, setLoadingDexPools] = useState(false);
  const dexAutoEnabledRef = useRef(false);

  const [favorites, setFavorites] = useState<FavoriteMarketItem[]>(() =>
    loadFavoriteMarkets(),
  );
  const watchlistsRef = useRef<Watchlist[]>([]);
  const [kbIndex, setKbIndex] = useState<number>(-1);
  const formRef = useRef<HTMLFormElement | null>(null);

  const extraVenuesList = useMemo(() => {
    const enabledSet = new Set(venues.map((v) => v.trim().toLowerCase()));
    const list: string[] = [];
    for (const v of EXTRA_DATA_VENUES) {
      if (
        showReferenceFeeds ||
        enabledSet.has(v) ||
        (v === "dex" && enabledSet.has("geckoterminal_dex")) ||
        normActiveVenue === v ||
        draftVenue === v
      ) {
        list.push(v);
      }
    }
    // Always offer all extra #data venues inside the compact "+ More" dropdown so users can jump cleanly.
    for (const v of EXTRA_DATA_VENUES) {
      if (!list.includes(v)) list.push(v);
    }
    return list;
  }, [draftVenue, normActiveVenue, showReferenceFeeds, venues]);

  const activeIsExtraVenue = (EXTRA_DATA_VENUES as readonly string[]).includes(
    draftVenue,
  );

  // Two-way sync Favorites with backend SQLite Watchlist + Header Star.
  useEffect(() => {
    if (core.mode !== "ready") return;
    let alive = true;
    const syncWatchlist = () => {
      void fetchWatchlists(core)
        .then((wls) => {
          if (!alive) return;
          watchlistsRef.current = wls;
          if (wls.length > 0 && (wls[0]?.items?.length ?? 0) > 0) {
            setFavorites((prev) => {
              const merged = mergeFavoritesWithWatchlist(prev, wls);
              saveFavoriteMarkets(merged);
              return merged;
            });
          }
        })
        .catch(() => {});
    };
    syncWatchlist();
    window.addEventListener("fased:watchlists-updated", syncWatchlist);
    return () => {
      alive = false;
      window.removeEventListener("fased:watchlists-updated", syncWatchlist);
    };
  }, [core]);

  function handleToggleFav(
    e: React.MouseEvent,
    entry: FavoriteMarketItem,
  ): void {
    e.preventDefault();
    e.stopPropagation();
    const wasFav = isFavoriteMarket(favorites, entry.venue, entry.symbol);
    setFavorites((prev) => toggleFavoriteMarket(prev, entry));
    if (core.mode === "ready") {
      const activeWl: Watchlist = watchlistsRef.current[0] ?? {
        id: "core-desk",
        name: "Core Desk",
        sections: [...DEFAULT_WATCHLIST_SECTIONS],
        items: [],
      };
      const vLow = entry.venue.trim().toLowerCase();
      const sym = entry.symbol.trim();
      const matches = (x: { venue: string; symbol: string }) =>
        x.venue.trim().toLowerCase() === vLow &&
        (vLow === "solana"
          ? x.symbol.trim() === sym
          : x.symbol.trim().toUpperCase() === sym.toUpperCase());
      const nextItems = wasFav
        ? activeWl.items.filter((x) => !matches(x))
        : [
            ...activeWl.items.filter((x) => !matches(x)),
            {
              venue: vLow,
              symbol: sym,
              label: entry.label || sym,
              interval: "1h",
              style: "standard",
              section: inferWatchlistSection(vLow, sym),
            },
          ];
      void saveWatchlist(core, {
        ...activeWl,
        items: nextItems,
      })
        .then((saved) => {
          watchlistsRef.current = [saved, ...watchlistsRef.current.slice(1)];
          window.dispatchEvent(new Event("fased:watchlists-updated"));
        })
        .catch(() => {});
    }
  }

  // Load Jupiter Tokens V2 category discovery when browsing Solana without a query.
  useEffect(() => {
    if (draftVenue !== "solana" || core.mode !== "ready") {
      return;
    }
    if (query.trim().length > 0) return;
    const cached = SOL_DISCOVER_CACHE.get(solCategory);
    if (cached && Date.now() - cached.at < 60_000) {
      setSolDiscover(cached.tokens);
      setLoadingSolDiscover(false);
      return;
    }
    let alive = true;
    setLoadingSolDiscover(true);
    void discoverSolanaTokens(core, solCategory, 40)
      .then((res) => {
        if (!alive) return;
        const list = res.tokens ?? [];
        if (list.length > 0) {
          SOL_DISCOVER_CACHE.set(solCategory, { at: Date.now(), tokens: list });
        }
        setSolDiscover(list);
        for (const tk of list) {
          if (tk.priceUsd && tk.priceUsd > 0) {
            livePriceStore.updatePrice("solana", tk.mint, tk.priceUsd, {
              change24hPct: tk.change24hPct ?? undefined,
              volume24hUsd: tk.volume24hUsd,
              source: "rest",
            });
          }
        }
        setLoadingSolDiscover(false);
      })
      .catch(() => {
        if (!alive) return;
        setLoadingSolDiscover(false);
      });
    return () => {
      alive = false;
    };
  }, [core, draftVenue, query, solCategory]);

  // Load live multi-asset instruments for Lighter, Binance & Cash Indices (Yahoo).
  useEffect(() => {
    if (
      (draftVenue !== "lighter" &&
        draftVenue !== "binance" &&
        draftVenue !== "yahoo") ||
      core.mode !== "ready"
    ) {
      setRefInstruments([]);
      setLoadingRefInst(false);
      return;
    }
    let alive = true;
    setLoadingRefInst(true);
    const reqNetwork = draftVenue === "lighter" ? lighterNetwork : undefined;
    void fetchInstruments(
      core,
      draftVenue,
      undefined,
      reqNetwork ? { network: reqNetwork } : undefined,
    )
      .then(async (items) => {
        if (!alive) return;
        if (items.length === 0) {
          await updateDataPlugin(core, pluginIdForMarketVenue(draftVenue), {
            enabled: true,
            dataFeedEnabled: true,
          }).catch(() => {});
          const retried = await fetchInstruments(core, draftVenue, undefined, {
            force: true,
            ...(reqNetwork ? { network: reqNetwork } : {}),
          }).catch(() => []);
          if (!alive) return;
          items = retried;
        }
        if (items.length > 0) {
          livePriceStore.seedInstruments(items, reqNetwork);
        }
        setRefInstruments(items);
        setLoadingRefInst(false);
      })
      .catch(() => {
        if (!alive) return;
        setRefInstruments([]);
        setLoadingRefInst(false);
      });
    return () => {
      alive = false;
    };
  }, [core, draftVenue, lighterNetwork]);

  // Seed missing live quotes for non-HL venues shown in Favorites (e.g. Yahoo indices, Lighter, Binance).
  useEffect(() => {
    if (draftVenue !== "favorites" || core.mode !== "ready") return;
    let alive = true;
    const needed = new Set<string>();
    for (const fav of favorites) {
      const v = fav.venue.trim().toLowerCase();
      if (v === "yahoo" || v === "lighter" || v === "binance") {
        const cur = livePriceStore.getEntry(v, fav.symbol, {
          coinId: fav.coinId,
          network: v === "lighter" ? lighterNetwork : undefined,
        });
        if (!cur || cur.price <= 0) needed.add(v);
      } else if (v === "hyperliquid" && hlNetwork === "testnet") {
        const cur = livePriceStore.getEntry(v, fav.symbol, {
          coinId: fav.coinId,
          network: "testnet",
        });
        const curMain = livePriceStore.getEntry(v, fav.symbol, {
          coinId: fav.coinId,
          network: "mainnet",
        });
        if ((!cur || cur.price <= 0) && (!curMain || curMain.price <= 0)) {
          needed.add("hyperliquid");
        }
      }
    }
    for (const v of needed) {
      const net =
        v === "lighter"
          ? lighterNetwork
          : v === "hyperliquid"
            ? "mainnet"
            : undefined;
      void fetchInstruments(
        core,
        v,
        undefined,
        net ? { network: net } : undefined,
      )
        .then((items) => {
          if (alive && items.length > 0) {
            livePriceStore.seedInstruments(items, net);
          }
        })
        .catch(() => {});
    }
    return () => {
      alive = false;
    };
  }, [core, draftVenue, favorites, hlNetwork, lighterNetwork]);

  // Load Multi-Chain DEX pools via GeckoTerminal when viewing "dex".
  useEffect(() => {
    if (draftVenue !== "dex" || core.mode !== "ready") {
      setDexPools([]);
      setLoadingDexPools(false);
      return;
    }
    let alive = true;
    setLoadingDexPools(true);
    const timer = window.setTimeout(
      () => {
        void (async () => {
          if (!dexAutoEnabledRef.current) {
            dexAutoEnabledRef.current = true;
            await updateDataPlugin(core, "geckoterminal_dex", {
              enabled: true,
              dataFeedEnabled: true,
            }).catch(() => {});
          }
          try {
            const pools = await fetchMultiChainDEXPools(
              core,
              dexChain,
              query.trim(),
            );
            if (!alive) return;
            setDexPools(pools);
            setLoadingDexPools(false);
          } catch {
            if (!alive) return;
            await updateDataPlugin(core, "geckoterminal_dex", {
              enabled: true,
              dataFeedEnabled: true,
            }).catch(() => {});
            const retry = await fetchMultiChainDEXPools(
              core,
              dexChain,
              query.trim(),
            ).catch(() => []);
            if (!alive) return;
            setDexPools(retry);
            setLoadingDexPools(false);
          }
        })();
      },
      query.trim() ? 220 : 0,
    );
    return () => {
      alive = false;
      window.clearTimeout(timer);
    };
  }, [core, dexChain, draftVenue, query]);

  // Search Solana tokens across 3,800+ verified tokens, 2,100+ tokenized stocks/ETFs/RWAs, or exact Base58 mint.
  useEffect(() => {
    if (draftVenue !== "solana" || core.mode !== "ready") {
      setSolanaResults([]);
      setSolanaLookupMeta(null);
      setSearchingSol(false);
      return;
    }
    const q = query.trim();
    if (!q) {
      setSolanaResults([]);
      setSolanaLookupMeta(null);
      setSearchingSol(false);
      return;
    }
    let alive = true;
    if (BASE58_MINT_RE.test(q)) {
      setSearchingSol(true);
      setSolanaResults([]);
      void lookupSolanaTokenMeta(core, [q])
        .then((res) => {
          if (!alive) return;
          setSolanaLookupMeta(res.tokens?.[q] ?? null);
          setSearchingSol(false);
        })
        .catch(() => {
          if (!alive) return;
          setSolanaLookupMeta(null);
          setSearchingSol(false);
        });
      return () => {
        alive = false;
      };
    }
    setSolanaLookupMeta(null);
    if (q.length < 2) {
      setSolanaResults([]);
      setSearchingSol(false);
      return;
    }
    setSearchingSol(true);
    const timer = window.setTimeout(() => {
      void searchSolanaTokens(core, q, 25)
        .then((res) => {
          if (!alive) return;
          const toks = res.tokens ?? [];
          setSolanaResults(toks);
          for (const tk of toks) {
            if (tk.priceUsd && tk.priceUsd > 0) {
              livePriceStore.updatePrice("solana", tk.mint, tk.priceUsd, {
                change24hPct: tk.change24hPct ?? undefined,
                volume24hUsd: tk.volume24hUsd,
                source: "rest",
              });
            }
          }
          setSearchingSol(false);
        })
        .catch(() => {
          if (!alive) return;
          setSolanaResults([]);
          setSearchingSol(false);
        });
    }, 220);
    return () => {
      alive = false;
      window.clearTimeout(timer);
    };
  }, [core, draftVenue, query]);

  const filteredHl = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = hlInstruments.filter((it) => {
      const isStrict = it.strict ?? true;
      const starred = isFavoriteMarket(favorites, "hyperliquid", it.symbol);
      if (hlStrict === "strict" && !isStrict && !q && !starred) {
        return false;
      }
      const cls = classifyHyperliquidMarketCategory(it);
      switch (hlTab) {
        case "perp":
          if (it.isSpot) return false;
          break;
        case "spot":
          if (!it.isSpot) return false;
          break;
        case "crypto":
          if (cls !== "crypto") return false;
          break;
        case "stocks":
          if (cls !== "stocks") return false;
          break;
        case "forex":
          if (cls !== "forex") return false;
          break;
        case "commodities":
          if (cls !== "commodities") return false;
          break;
        case "indices":
          if (cls !== "indices") return false;
          break;
        case "hip3":
          if (!it.isHip3) return false;
          break;
        case "all":
        default:
          break;
      }
      if (!q) return true;
      const disp = formatHyperliquidDisplayPair(it).toLowerCase();
      return (
        it.symbol.toLowerCase().includes(q) ||
        disp.includes(q) ||
        it.base.toLowerCase().includes(q) ||
        (it.dex ? it.dex.toLowerCase().includes(q) : false) ||
        (it.coinId ? it.coinId.toLowerCase().includes(q) : false)
      );
    });
    const sorted = [...list].sort((a, b) => {
      let cmp = 0;
      if (hlSort.col === "symbol") {
        cmp = formatHyperliquidDisplayPair(a).localeCompare(
          formatHyperliquidDisplayPair(b),
        );
      } else if (hlSort.col === "funding8h") {
        const af = a.funding8hRate ?? (a.fundingRate ?? 0) * 8;
        const bf = b.funding8hRate ?? (b.fundingRate ?? 0) * 8;
        cmp = af - bf;
      } else {
        const av = Number(a[hlSort.col] ?? 0);
        const bv = Number(b[hlSort.col] ?? 0);
        cmp = av - bv;
      }
      return hlSort.dir === "asc" ? cmp : -cmp;
    });
    return sorted.slice(0, 120);
  }, [favorites, hlInstruments, hlSort, hlStrict, hlTab, query]);

  const filteredFavorites = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return favorites;
    return favorites.filter(
      (f) =>
        f.symbol.toLowerCase().includes(q) ||
        (f.label?.toLowerCase().includes(q) ?? false) ||
        f.venue.toLowerCase().includes(q),
    );
  }, [favorites, query]);

  const filteredRefInstruments = useMemo(() => {
    const ql = query.trim().toLowerCase();
    const list = refInstruments.filter((it) => {
      const cls = classifyUnifiedInstrumentCategory(it);
      if (draftVenue === "lighter") {
        switch (lighterTab) {
          case "perp":
            if (it.isSpot) return false;
            break;
          case "spot":
            if (!it.isSpot) return false;
            break;
          case "crypto":
            if (cls !== "crypto") return false;
            break;
          case "stocks":
            if (cls !== "stocks") return false;
            break;
          case "indices":
            if (cls !== "indices") return false;
            break;
          case "commodities":
            if (cls !== "commodities") return false;
            break;
          case "forex":
            if (cls !== "forex") return false;
            break;
          case "all":
          default:
            break;
        }
      } else if (draftVenue === "binance") {
        switch (binanceTab) {
          case "perp":
            if (it.isSpot) return false;
            break;
          case "spot":
            if (!it.isSpot) return false;
            break;
          case "commodities":
            if (cls !== "commodities") return false;
            break;
          case "forex":
            if (cls !== "forex") return false;
            break;
          case "all":
          default:
            break;
        }
      }
      if (!ql) return true;
      return (
        it.symbol.toLowerCase().includes(ql) ||
        it.base.toLowerCase().includes(ql) ||
        (it.category ?? "").toLowerCase().includes(ql) ||
        it.assetClass.toLowerCase().includes(ql)
      );
    });
    const sorted = [...list].sort((a, b) => {
      let cmp = 0;
      if (refSort.col === "symbol") {
        cmp = a.symbol.localeCompare(b.symbol);
      } else if (refSort.col === "funding8h") {
        const af = a.funding8hRate ?? (a.fundingRate ?? 0) * 8;
        const bf = b.funding8hRate ?? (b.fundingRate ?? 0) * 8;
        cmp = af - bf;
      } else {
        const av = Number(a[refSort.col] ?? 0);
        const bv = Number(b[refSort.col] ?? 0);
        cmp = av - bv;
      }
      return refSort.dir === "asc" ? cmp : -cmp;
    });
    return sorted.slice(0, 140);
  }, [binanceTab, draftVenue, lighterTab, query, refInstruments, refSort]);

  const filteredRefPresets = useMemo(() => {
    const list = REFERENCE_SYMBOL_PRESETS[draftVenue] ?? [];
    const ql = query.trim().toLowerCase();
    if (!ql) return list;
    return list.filter(
      (preset) =>
        preset.symbol.toLowerCase().includes(ql) ||
        preset.label.toLowerCase().includes(ql) ||
        (preset.subtitle?.toLowerCase().includes(ql) ?? false),
    );
  }, [draftVenue, query]);

  const filteredCustomFeeds = useMemo(() => {
    const ql = query.trim().toLowerCase();
    if (!ql) return customFeeds;
    return customFeeds.filter(
      (cf) =>
        cf.symbol.toLowerCase().includes(ql) ||
        cf.interval.toLowerCase().includes(ql),
    );
  }, [customFeeds, query]);

  const mapMetaToSolRow = (tk: SolanaTokenMeta): SolanaListRow => ({
    mint: tk.mint,
    symbol: tk.symbol || shortAddress(tk.mint),
    name: tk.name,
    logoUri: tk.logoUri,
    priceUsd: tk.priceUsd,
    change24hPct: tk.change24hPct,
    marketCapUsd: tk.marketCapUsd,
    volume24hUsd: tk.volume24hUsd,
    netVolume24hUsd: tk.netVolume24hUsd,
    liquidityUsd: tk.liquidityUsd,
    createdAtSec: tk.createdAtSec,
    verified: tk.verified,
  });

  const solRows: SolanaListRow[] = useMemo(() => {
    const q = query.trim();
    if (BASE58_MINT_RE.test(q)) {
      if (solanaLookupMeta) {
        return [mapMetaToSolRow(solanaLookupMeta)];
      }
      return [];
    }
    if (q.length >= 2) {
      return solanaResults.map(mapMetaToSolRow);
    }
    if (solDiscover.length > 0) {
      const rows = solDiscover.map(mapMetaToSolRow);
      if (!q) return rows;
      const ql = q.toLowerCase();
      return rows.filter(
        (r) =>
          r.symbol.toLowerCase().includes(ql) ||
          (r.name && r.name.toLowerCase().includes(ql)) ||
          r.mint.toLowerCase().includes(ql),
      );
    }
    const byMint = new Map<string, SolanaListRow>();
    for (const tk of SOLANA_COMMON_TOKENS) {
      byMint.set(tk.mint, {
        mint: tk.mint,
        symbol: tk.symbol,
        name: tk.symbol === "SOL" ? "Solana" : tk.symbol,
        verified: true,
      });
    }
    for (const held of solanaBalance?.tokens ?? []) {
      const m = held.mint?.trim();
      if (!m) continue;
      const existing = byMint.get(m);
      byMint.set(m, {
        mint: m,
        symbol: held.symbol || existing?.symbol || shortAddress(m),
        name: held.name || existing?.name,
        logoUri: held.logoUri || existing?.logoUri,
        priceUsd: held.priceUsd || existing?.priceUsd,
        marketCapUsd: existing?.marketCapUsd,
        liquidityUsd: existing?.liquidityUsd,
        verified: existing?.verified ?? held.verified,
      });
    }
    const rows = Array.from(byMint.values());
    if (!q) return rows;
    const ql = q.toLowerCase();
    return rows.filter(
      (r) =>
        r.symbol.toLowerCase().includes(ql) ||
        (r.name && r.name.toLowerCase().includes(ql)) ||
        r.mint.toLowerCase().includes(ql),
    );
  }, [
    query,
    solDiscover,
    solanaBalance?.tokens,
    solanaLookupMeta,
    solanaResults,
  ]);

  const useRichRefTable =
    (draftVenue === "lighter" ||
      draftVenue === "binance" ||
      draftVenue === "yahoo") &&
    filteredRefInstruments.length > 0;

  const keyboardSelections = useMemo<MarketSelection[]>(() => {
    if (draftVenue === "favorites") {
      return filteredFavorites.map((f) => ({
        venue: f.venue,
        symbol: f.symbol,
        coinId: f.coinId,
        label: f.label || f.symbol,
      }));
    }
    if (draftVenue === "hyperliquid") {
      return filteredHl.map((inst) => ({
        venue: "hyperliquid",
        symbol: inst.symbol,
        coinId: inst.coinId || inst.symbol,
        label: formatHyperliquidDisplayPair(inst),
      }));
    }
    if (draftVenue === "solana") {
      return solRows.map((row) => ({
        venue: "solana",
        symbol: row.mint,
        label: row.symbol,
      }));
    }
    if (draftVenue === "dex") {
      return dexPools.map((pool) => ({
        venue: "dex",
        symbol: pool.symbol,
        label: pool.name || pool.symbol,
      }));
    }
    if (draftVenue === "custom") {
      return filteredCustomFeeds.map((cf) => ({
        venue: "custom",
        symbol: cf.symbol,
        label: cf.symbol,
      }));
    }
    if (useRichRefTable) {
      return filteredRefInstruments.map((inst) => ({
        venue: draftVenue,
        symbol: inst.symbol,
        label: inst.symbol,
      }));
    }
    if (isReferenceOnlyVenue(draftVenue) || draftVenue === "lighter") {
      return filteredRefPresets.map((p) => ({
        venue: draftVenue,
        symbol: p.symbol,
        label: p.label,
      }));
    }
    return [];
  }, [
    dexPools,
    draftVenue,
    filteredCustomFeeds,
    filteredFavorites,
    filteredHl,
    filteredRefInstruments,
    filteredRefPresets,
    solRows,
    useRichRefTable,
  ]);

  useEffect(() => {
    setKbIndex((prev) =>
      keyboardSelections.length === 0
        ? -1
        : Math.min(prev, keyboardSelections.length - 1),
    );
  }, [keyboardSelections.length]);

  useEffect(() => {
    if (kbIndex < 0) return;
    const el = formRef.current?.querySelector<HTMLElement>(
      `[data-kb-idx="${kbIndex}"]`,
    );
    el?.scrollIntoView({ block: "nearest" });
  }, [kbIndex]);

  function toggleHlSort(col: MarketSortCol) {
    setHlSort((prev) =>
      prev.col === col
        ? { col, dir: prev.dir === "desc" ? "asc" : "desc" }
        : { col, dir: col === "symbol" ? "asc" : "desc" },
    );
  }

  function toggleRefSort(col: MarketSortCol) {
    setRefSort((prev) =>
      prev.col === col
        ? { col, dir: prev.dir === "desc" ? "asc" : "desc" }
        : { col, dir: col === "symbol" ? "asc" : "desc" },
    );
  }

  function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (kbIndex >= 0 && keyboardSelections[kbIndex]) {
      onSelect(keyboardSelections[kbIndex]);
      onClose();
      return;
    }
    const trimmed = query.trim();
    if (draftVenue === "favorites") {
      if (keyboardSelections[0]) {
        onSelect(keyboardSelections[0]);
        onClose();
      }
      return;
    }
    if (draftVenue === "hyperliquid") {
      if (trimmed) {
        const sel = resolveHyperliquidSymbolInput(trimmed, hlInstruments);
        if (sel) {
          onSelect(sel);
          onClose();
        }
      } else if (filteredHl[0]) {
        const first = filteredHl[0];
        onSelect({
          venue: "hyperliquid",
          symbol: first.symbol,
          coinId: first.coinId || first.symbol,
          label: formatHyperliquidDisplayPair(first),
        });
        onClose();
      }
      return;
    }
    if (draftVenue === "solana") {
      if (BASE58_MINT_RE.test(trimmed)) {
        onSelect({
          venue: "solana",
          symbol: trimmed,
          label: solanaLookupMeta?.symbol || shortAddress(trimmed),
        });
        onClose();
        return;
      }
      if (solRows[0]) {
        onSelect({
          venue: "solana",
          symbol: solRows[0].mint,
          label: solRows[0].symbol,
        });
        onClose();
      }
      return;
    }
    if (draftVenue === "dex") {
      if (dexPools[0]) {
        onSelect({
          venue: "dex",
          symbol: dexPools[0].symbol,
          label: dexPools[0].name || dexPools[0].symbol,
        });
        onClose();
      }
      return;
    }
    if (trimmed) {
      onSelect({
        venue: draftVenue,
        symbol: trimmed.toUpperCase(),
        label: trimmed.toUpperCase(),
      });
      onClose();
    } else if (keyboardSelections[0]) {
      onSelect(keyboardSelections[0]);
      onClose();
    }
  }

  const isWidePicker =
    draftVenue === "favorites" ||
    draftVenue === "hyperliquid" ||
    draftVenue === "solana" ||
    draftVenue === "lighter" ||
    draftVenue === "binance" ||
    draftVenue === "yahoo" ||
    draftVenue === "dex";

  return (
    <form
      ref={formRef}
      className={`trade-tile-popover trd-market-popover trd-market-picker ${
        isWidePicker ? "is-hl-wide" : ""
      }`}
      data-testid="market-picker-popover"
      onSubmit={handleSubmit}
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.preventDefault();
          onClose();
          return;
        }
        if (keyboardSelections.length === 0) return;
        if (e.key === "ArrowDown") {
          e.preventDefault();
          setKbIndex((idx) =>
            idx + 1 >= keyboardSelections.length ? 0 : idx + 1,
          );
        } else if (e.key === "ArrowUp") {
          e.preventDefault();
          setKbIndex((idx) =>
            idx <= 0 ? keyboardSelections.length - 1 : idx - 1,
          );
        } else if (
          e.key === "Enter" &&
          kbIndex >= 0 &&
          keyboardSelections[kbIndex]
        ) {
          e.preventDefault();
          onSelect(keyboardSelections[kbIndex]);
          onClose();
        }
      }}
      onClick={(e) => e.stopPropagation()}
    >
      {/* Straight-line flush Cyan venue tabs: ★ Favorites | Hyperliquid | Lighter | Solana | Binance | Custom | + More ▾ */}
      <div className="trd-mp-venue-tabs" role="tablist" aria-label={t("Venue")}>
        <button
          type="button"
          role="tab"
          className={`trd-mp-venue-tab ${draftVenue === "favorites" ? "is-active" : ""}`}
          data-testid="market-picker-favorites-tab"
          aria-selected={draftVenue === "favorites"}
          onClick={() => {
            setDraftVenue("favorites");
            setMoreMenuOpen(false);
            setQuery("");
            setKbIndex(-1);
          }}
        >
          <Star
            size={12}
            fill={draftVenue === "favorites" ? "currentColor" : "none"}
            aria-hidden="true"
          />
          <span>{t("Favorites")}</span>
          {favorites.length > 0 && (
            <span className="trd-mp-tab-count mono">{favorites.length}</span>
          )}
        </button>
        {(activeTestnetVenue && !showAllMainnetVenues
          ? [activeTestnetVenue]
          : PRIMARY_PICKER_VENUES
        ).map((v) => {
          const isVenueTestnet =
            (v === "hyperliquid" && hlNetwork === "testnet") ||
            (v === "lighter" && lighterNetwork === "testnet");
          return (
            <button
              key={v}
              type="button"
              role="tab"
              className={`trd-mp-venue-tab ${draftVenue === v ? "is-active" : ""}`}
              data-testid={`market-picker-venue-${v}`}
              aria-selected={draftVenue === v}
              onClick={() => {
                setDraftVenue(v);
                setMoreMenuOpen(false);
                setQuery("");
                setKbIndex(-1);
              }}
            >
              <span>{venueDisplayName(v)}</span>
              {isVenueTestnet && (
                <span
                  className="trd-mp-testnet-badge"
                  data-testid={`market-picker-testnet-badge-${v}`}
                >
                  {t("Testnet")}
                </span>
              )}
            </button>
          );
        })}

        {(!activeTestnetVenue || showAllMainnetVenues) && (
          <div className="trd-mp-more-anchor">
            <button
              type="button"
              className={`trd-mp-venue-tab trd-mp-more-btn ${
                activeIsExtraVenue ? "is-active" : ""
              }`}
              data-testid="market-picker-more-venues-btn"
              aria-expanded={moreMenuOpen}
              onClick={() => setMoreMenuOpen((o) => !o)}
            >
              <span>
                {activeIsExtraVenue ? venueDisplayName(draftVenue) : t("More")}
              </span>
              <ChevronDown size={11} aria-hidden="true" />
            </button>
            {moreMenuOpen && (
              <div
                className="trd-mp-more-menu"
                role="menu"
                data-testid="market-picker-more-venues-menu"
              >
                {extraVenuesList.map((v) => (
                  <button
                    key={v}
                    type="button"
                    role="menuitem"
                    data-testid={`market-picker-venue-${v}`}
                    className={`trd-mp-more-item ${draftVenue === v ? "is-active" : ""}`}
                    onClick={() => {
                      setDraftVenue(v);
                      setMoreMenuOpen(false);
                      setQuery("");
                      setKbIndex(-1);
                      if (!showReferenceFeeds) {
                        onToggleReferenceFeeds?.(true);
                      }
                    }}
                  >
                    <span>{venueDisplayName(v)}</span>
                    <span className="subtle">{t("Data & Paper")}</span>
                  </button>
                ))}
              </div>
            )}
          </div>
        )}

        {activeTestnetVenue && (
          <button
            type="button"
            className="trd-mp-testnet-toggle"
            data-testid="market-picker-toggle-mainnet"
            onClick={() => {
              const next = !showAllMainnetVenues;
              setShowAllMainnetVenues(next);
              setMoreMenuOpen(false);
              if (!next) {
                setDraftVenue(activeTestnetVenue);
                setQuery("");
                setKbIndex(-1);
              }
            }}
          >
            {showAllMainnetVenues ? t("Testnet only") : t("Show Mainnet")}
          </button>
        )}
      </div>

      <div className="trd-market-search-row">
        <input
          type="search"
          aria-label={t("Symbol")}
          placeholder={
            draftVenue === "solana"
              ? t("Search Solana tokens, stocks, RWAs, or paste mint")
              : draftVenue === "hyperliquid"
                ? t("Search Hyperliquid markets")
                : draftVenue === "dex"
                  ? t("Search pool or token on chain")
                  : t("Symbol")
          }
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          autoFocus
        />
        {draftVenue === "hyperliquid" && (
          <button
            type="button"
            className="trd-hl-strict-toggle"
            data-testid="hl-strict-toggle"
            aria-label={t("Strict market filter")}
            aria-pressed={hlStrict === "strict"}
            onClick={() =>
              setHlStrict((s) => (s === "strict" ? "all" : "strict"))
            }
          >
            <span className={hlStrict === "strict" ? "is-active" : ""}>
              {t("Strict")}
            </span>
            <span className={hlStrict === "all" ? "is-active" : ""}>
              {t("All")}
            </span>
          </button>
        )}
        <button
          type="submit"
          className="trd-mp-open-btn"
          disabled={
            draftVenue !== "solana" &&
            !query.trim() &&
            keyboardSelections.length === 0
          }
        >
          {t("Open")}
        </button>
      </div>

      {/* FAVORITES TAB — Unified multi-venue live-price table */}
      {draftVenue === "favorites" && (
        <div
          className="trd-market-picker-list trd-hl-table-wrap"
          role="listbox"
          aria-label={t("Favorites")}
        >
          {filteredFavorites.length > 0 ? (
            <table className="trd-hl-table">
              <thead>
                <tr>
                  <th>{t("Market")}</th>
                  <th>{t("Last Price")}</th>
                  <th>{t("24h Change")}</th>
                  <th>{t("Volume")}</th>
                </tr>
              </thead>
              <tbody>
                {filteredFavorites.map((fav, idx) => {
                  const selected =
                    normActiveVenue === fav.venue &&
                    activeSymbol.toLowerCase() === fav.symbol.toLowerCase();
                  const isSolFav = fav.venue.toLowerCase() === "solana";
                  return (
                    <tr
                      key={`fav-${fav.venue}:${fav.symbol}`}
                      role="option"
                      data-kb-idx={idx}
                      aria-selected={selected || kbIndex === idx}
                      tabIndex={0}
                      className={`trd-hl-row ${selected ? "is-selected" : ""} ${kbIndex === idx ? "is-kb-active" : ""}`}
                      onClick={() => {
                        onSelect({
                          venue: fav.venue,
                          symbol: fav.symbol,
                          coinId: fav.coinId,
                          label: fav.label || fav.symbol,
                        });
                        onClose();
                      }}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" || e.key === " ") {
                          e.preventDefault();
                          onSelect({
                            venue: fav.venue,
                            symbol: fav.symbol,
                            coinId: fav.coinId,
                            label: fav.label || fav.symbol,
                          });
                          onClose();
                        }
                      }}
                    >
                      <td className="trd-hl-cell-mkt">
                        <button
                          type="button"
                          className="trd-fav-btn is-starred"
                          data-testid={`market-fav-${fav.venue}-${fav.symbol}`}
                          aria-label={t("Remove favorite")}
                          aria-pressed="true"
                          onClick={(e) => handleToggleFav(e, fav)}
                        >
                          <Star
                            size={12}
                            fill="currentColor"
                            aria-hidden="true"
                          />
                        </button>
                        {isSolFav ? (
                          <TokenAvatar
                            mint={fav.symbol}
                            symbol={fav.label || fav.symbol}
                            size={20}
                          />
                        ) : (
                          <MarketAssetIcon
                            symbol={fav.symbol}
                            venue={fav.venue}
                            label={fav.label || fav.symbol}
                            size={18}
                          />
                        )}
                        <strong>
                          {cleanDisplayTicker(fav.symbol, fav.label)}
                        </strong>
                        <span className="trd-market-badge">
                          {venueDisplayName(fav.venue)}
                        </span>
                      </td>
                      <LiveFavoritePriceCells
                        fav={fav}
                        hlNetwork={hlNetwork}
                        lighterNetwork={lighterNetwork}
                      />
                    </tr>
                  );
                })}
              </tbody>
            </table>
          ) : (
            <div className="trd-market-picker-empty">
              <span className="subtle">{t("No favorite markets")}</span>
            </div>
          )}
        </div>
      )}

      {/* HYPERLIQUID */}
      {draftVenue === "hyperliquid" && (
        <div
          className="trd-hl-tabs-strip"
          role="tablist"
          aria-label={t("Market type")}
        >
          {HL_TABS.map((tab) => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              data-testid={tab.testId}
              aria-selected={hlTab === tab.id}
              className={`trd-hl-tab ${hlTab === tab.id ? "is-active" : ""}`}
              onClick={() => setHlTab(tab.id)}
            >
              {t(tab.label)}
            </button>
          ))}
        </div>
      )}

      {draftVenue === "hyperliquid" && (
        <div
          className="trd-market-picker-list trd-hl-table-wrap"
          role="listbox"
          aria-label={t("Hyperliquid")}
        >
          <table className="trd-hl-table">
            <thead>
              <tr>
                {(
                  [
                    ["symbol", "Market"],
                    ["markPrice", "Last Price"],
                    ["change24hPct", "24h Change"],
                    ["funding8h", "8h Funding"],
                    ["volume24hUsd", "Volume"],
                    ["openInterestUsd", "Open Interest"],
                  ] as const
                ).map(([col, label]) => (
                  <th key={col}>
                    <button
                      type="button"
                      className={`trd-hl-sort-btn ${hlSort.col === col ? "is-sorted" : ""}`}
                      onClick={() => toggleHlSort(col)}
                    >
                      <span>{t(label)}</span>
                      {hlSort.col === col && (
                        <span aria-hidden="true">
                          {hlSort.dir === "desc" ? "▾" : "▴"}
                        </span>
                      )}
                    </button>
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {filteredHl.map((inst, idx) => {
                const selected = Boolean(
                  normActiveVenue === "hyperliquid" &&
                  (activeSymbol.toLowerCase() === inst.symbol.toLowerCase() ||
                    (inst.coinId &&
                      activeSymbol.toLowerCase() ===
                        inst.coinId.toLowerCase())),
                );
                const isFav = isFavoriteMarket(
                  favorites,
                  "hyperliquid",
                  inst.symbol,
                );
                const displayPair = formatHyperliquidDisplayPair(inst);
                const fund8h = formatHyperliquidFunding8h(inst);
                return (
                  <tr
                    key={`${inst.symbol}:${inst.coinId ?? ""}`}
                    role="option"
                    data-kb-idx={idx}
                    aria-selected={selected || kbIndex === idx}
                    tabIndex={0}
                    className={`trd-hl-row ${selected ? "is-selected" : ""} ${kbIndex === idx ? "is-kb-active" : ""}`}
                    data-symbol={inst.symbol}
                    onClick={() => {
                      onSelect({
                        venue: "hyperliquid",
                        symbol: inst.symbol,
                        coinId: inst.coinId || inst.symbol,
                        label: displayPair,
                      });
                      onClose();
                    }}
                    onKeyDown={(e) => {
                      if (e.key === "Enter" || e.key === " ") {
                        e.preventDefault();
                        onSelect({
                          venue: "hyperliquid",
                          symbol: inst.symbol,
                          coinId: inst.coinId || inst.symbol,
                          label: displayPair,
                        });
                        onClose();
                      }
                    }}
                  >
                    <td className="trd-hl-cell-mkt">
                      <button
                        type="button"
                        className={`trd-fav-btn ${isFav ? "is-starred" : ""}`}
                        data-testid={`market-fav-hyperliquid-${inst.symbol}`}
                        aria-label={t("Favorite market")}
                        aria-pressed={isFav}
                        onClick={(e) =>
                          handleToggleFav(e, {
                            venue: "hyperliquid",
                            symbol: inst.symbol,
                            coinId: inst.coinId || inst.symbol,
                            label: displayPair,
                          })
                        }
                      >
                        <Star
                          size={12}
                          fill={isFav ? "currentColor" : "none"}
                          aria-hidden="true"
                        />
                      </button>
                      <MarketAssetIcon
                        symbol={inst.symbol}
                        venue="hyperliquid"
                        label={displayPair}
                        size={18}
                      />
                      <strong>{displayPair}</strong>
                      {!inst.isSpot && inst.maxLeverage ? (
                        <span className="trd-market-badge mono">
                          {inst.maxLeverage}x
                        </span>
                      ) : inst.isSpot ? (
                        <span className="trd-market-badge">{t("Spot")}</span>
                      ) : null}
                      {inst.dex && (
                        <span className="trd-hl-dex-pill mono">{inst.dex}</span>
                      )}
                    </td>
                    <LiveVenueMarketPriceCells
                      venue="hyperliquid"
                      inst={inst}
                      network={hlNetwork}
                      showAbsDelta
                    />
                    <td className="mono subtle">{fund8h}</td>
                    <td className="mono">
                      {(inst.volume24hUsd ?? 0) > 0
                        ? `$${formatCompactVolume(inst.volume24hUsd!)}`
                        : "—"}
                    </td>
                    <td className="mono">
                      {!inst.isSpot && (inst.openInterestUsd ?? 0) > 0
                        ? `$${formatCompactVolume(inst.openInterestUsd!)}`
                        : "—"}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          {filteredHl.length === 0 && (
            <div className="trd-market-picker-empty">
              <span className="subtle">
                {query.trim()
                  ? t("Press Open to chart custom ticker")
                  : t("Loading markets...")}
              </span>
            </div>
          )}
        </div>
      )}

      {/* LIGHTER SUB-TABS */}
      {draftVenue === "lighter" && (
        <div
          className="trd-hl-tabs-strip"
          role="tablist"
          aria-label={t("Market type")}
        >
          {LIGHTER_TABS.map((tab) => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              data-testid={tab.testId}
              aria-selected={lighterTab === tab.id}
              className={`trd-hl-tab ${lighterTab === tab.id ? "is-active" : ""}`}
              onClick={() => setLighterTab(tab.id)}
            >
              {t(tab.label)}
            </button>
          ))}
        </div>
      )}

      {/* BINANCE SUB-TABS */}
      {draftVenue === "binance" && (
        <div
          className="trd-hl-tabs-strip"
          role="tablist"
          aria-label={t("Market type")}
        >
          {BINANCE_TABS.map((tab) => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              data-testid={tab.testId}
              aria-selected={binanceTab === tab.id}
              className={`trd-hl-tab ${binanceTab === tab.id ? "is-active" : ""}`}
              onClick={() => setBinanceTab(tab.id)}
            >
              {t(tab.label)}
            </button>
          ))}
        </div>
      )}

      {/* SOLANA SUB-TABS */}
      {draftVenue === "solana" && (
        <div
          className="trd-hl-tabs-strip"
          role="tablist"
          aria-label={t("Token category")}
        >
          {SOL_DISCOVER_TABS.map((tab) => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              data-testid={tab.testId}
              aria-selected={solCategory === tab.id}
              className={`trd-hl-tab ${solCategory === tab.id ? "is-active" : ""}`}
              onClick={() => {
                setSolCategory(tab.id);
                setQuery("");
                setKbIndex(-1);
              }}
            >
              {t(tab.label)}
            </button>
          ))}
        </div>
      )}

      {draftVenue === "solana" && (
        <div
          className="trd-market-picker-list trd-hl-table-wrap"
          role="listbox"
          aria-label={t("Solana")}
        >
          {(searchingSol || (loadingSolDiscover && solRows.length === 0)) && (
            <div className="trd-market-picker-empty">
              <span className="subtle">{t("Searching Solana tokens...")}</span>
            </div>
          )}
          {BASE58_MINT_RE.test(query.trim()) && (
            <button
              type="button"
              className="trd-market-row trd-market-row-direct"
              onClick={() => {
                const mint = query.trim();
                onSelect({
                  venue: "solana",
                  symbol: mint,
                  label: solanaLookupMeta?.symbol || shortAddress(mint),
                });
                onClose();
              }}
            >
              <span className="trd-market-row-main">
                <strong>
                  {solanaLookupMeta?.symbol || shortAddress(query.trim())}
                </strong>
                <span className="trd-market-badge mono">
                  {shortAddress(query.trim())}
                </span>
              </span>
              <span className="subtle">{t("Open mint")}</span>
            </button>
          )}
          {solRows.length > 0 && (
            <table className="trd-hl-table">
              <thead>
                <tr>
                  <th>{t("Token")}</th>
                  <th>{t("Price / 24h")}</th>
                  <th>{t("Market Cap")}</th>
                  <th>{t("24h Vol")}</th>
                  <th>{t("Liquidity")}</th>
                </tr>
              </thead>
              <tbody>
                {solRows.map((row, idx) => {
                  const selected =
                    normActiveVenue === "solana" && activeSymbol === row.mint;
                  const isFav = isFavoriteMarket(favorites, "solana", row.mint);
                  const ageStr = formatCompactTokenAge(row.createdAtSec);
                  return (
                    <tr
                      key={row.mint}
                      role="option"
                      data-kb-idx={idx}
                      aria-selected={selected || kbIndex === idx}
                      tabIndex={0}
                      className={`trd-hl-row ${selected ? "is-selected" : ""} ${kbIndex === idx ? "is-kb-active" : ""}`}
                      data-symbol={row.mint}
                      onClick={() => {
                        onSelect({
                          venue: "solana",
                          symbol: row.mint,
                          label: row.symbol,
                        });
                        onClose();
                      }}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" || e.key === " ") {
                          e.preventDefault();
                          onSelect({
                            venue: "solana",
                            symbol: row.mint,
                            label: row.symbol,
                          });
                          onClose();
                        }
                      }}
                    >
                      <td className="trd-hl-cell-mkt">
                        <button
                          type="button"
                          className={`trd-fav-btn ${isFav ? "is-starred" : ""}`}
                          data-testid={`market-fav-solana-${row.mint}`}
                          aria-label={t("Favorite market")}
                          aria-pressed={isFav}
                          onClick={(e) =>
                            handleToggleFav(e, {
                              venue: "solana",
                              symbol: row.mint,
                              label: row.symbol,
                            })
                          }
                        >
                          <Star
                            size={12}
                            fill={isFav ? "currentColor" : "none"}
                            aria-hidden="true"
                          />
                        </button>
                        <TokenAvatar
                          mint={row.mint}
                          symbol={row.symbol}
                          logoUri={row.logoUri}
                          size={24}
                        />
                        <div className="trd-sol-token-meta">
                          <span className="trd-market-row-main">
                            <strong>{row.symbol}</strong>
                            {row.verified && (
                              <ShieldCheck
                                size={12}
                                className="wt-pos"
                                aria-label={t("Verified")}
                              />
                            )}
                          </span>
                          <span className="trd-sol-token-sub">
                            {ageStr && <span className="mono">{ageStr}</span>}
                            {row.name && row.name !== row.symbol && (
                              <span>{row.name}</span>
                            )}
                          </span>
                        </div>
                      </td>
                      <LiveSolanaPriceCell
                        mint={row.mint}
                        fallbackPrice={row.priceUsd}
                        fallbackChangePct={row.change24hPct}
                      />
                      <td className="mono">
                        {(row.marketCapUsd ?? 0) > 0
                          ? formatCompactMarketCap(row.marketCapUsd!)
                          : "—"}
                      </td>
                      <td className="mono">
                        <div>
                          {(row.volume24hUsd ?? 0) > 0
                            ? `$${formatCompactVolume(row.volume24hUsd!)}`
                            : "—"}
                        </div>
                        {typeof row.netVolume24hUsd === "number" &&
                          Math.abs(row.netVolume24hUsd) >= 100 && (
                            <span
                              className={`trd-sol-sub-val ${
                                row.netVolume24hUsd >= 0 ? "wt-pos" : "wt-neg"
                              }`}
                            >
                              {row.netVolume24hUsd >= 0 ? "+" : "-"}$
                              {formatCompactVolume(
                                Math.abs(row.netVolume24hUsd),
                              )}
                            </span>
                          )}
                      </td>
                      <td className="mono subtle">
                        {(row.liquidityUsd ?? 0) > 0
                          ? formatCompactMarketCap(row.liquidityUsd!)
                          : "—"}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
          {!searchingSol &&
            !loadingSolDiscover &&
            solRows.length === 0 &&
            !BASE58_MINT_RE.test(query.trim()) && (
              <div className="trd-market-picker-empty">
                <span className="subtle">{t("None")}</span>
              </div>
            )}
        </div>
      )}

      {/* MULTI-CHAIN DEX (GeckoTerminal: Base / Arbitrum / Ethereum / BSC / Polygon / Optimism / Avax) */}
      {draftVenue === "dex" && (
        <>
          <div
            className="trd-hl-tabs-strip"
            role="tablist"
            aria-label={t("Chain")}
          >
            {DEX_CHAINS.map((c) => (
              <button
                key={c.id}
                type="button"
                role="tab"
                data-testid={`dex-chain-${c.id}`}
                aria-selected={dexChain === c.id}
                className={`trd-hl-tab ${dexChain === c.id ? "is-active" : ""}`}
                onClick={() => setDexChain(c.id)}
              >
                {c.label}
              </button>
            ))}
          </div>
          <div
            className="trd-market-picker-list trd-hl-table-wrap"
            role="listbox"
            aria-label={t("Multi-Chain DEX")}
          >
            {loadingDexPools && dexPools.length === 0 ? (
              <div className="trd-market-picker-empty">
                <span className="subtle">{t("Loading markets...")}</span>
              </div>
            ) : dexPools.length > 0 ? (
              <table className="trd-hl-table">
                <thead>
                  <tr>
                    <th>{t("Pool")}</th>
                    <th>{t("Last Price")}</th>
                    <th>{t("24h Change")}</th>
                    <th>{t("24h Vol")}</th>
                    <th>{t("Liquidity")}</th>
                  </tr>
                </thead>
                <tbody>
                  {dexPools.map((pool, idx) => {
                    const isFav = isFavoriteMarket(
                      favorites,
                      "dex",
                      pool.symbol,
                    );
                    const chg = pool.change24hPct ?? 0;
                    return (
                      <tr
                        key={pool.symbol}
                        role="option"
                        data-kb-idx={idx}
                        aria-selected={kbIndex === idx}
                        tabIndex={0}
                        className={`trd-hl-row ${kbIndex === idx ? "is-kb-active" : ""}`}
                        onClick={() => {
                          onSelect({
                            venue: "dex",
                            symbol: pool.symbol,
                            label: pool.name || pool.symbol,
                          });
                          onClose();
                        }}
                      >
                        <td className="trd-hl-cell-mkt">
                          <button
                            type="button"
                            className={`trd-fav-btn ${isFav ? "is-starred" : ""}`}
                            data-testid={`market-fav-dex-${pool.poolAddress}`}
                            aria-label={t("Favorite market")}
                            aria-pressed={isFav}
                            onClick={(e) =>
                              handleToggleFav(e, {
                                venue: "dex",
                                symbol: pool.symbol,
                                label: pool.name || pool.symbol,
                              })
                            }
                          >
                            <Star
                              size={12}
                              fill={isFav ? "currentColor" : "none"}
                              aria-hidden="true"
                            />
                          </button>
                          <strong>{pool.name || pool.symbol}</strong>
                          {pool.dex && (
                            <span className="trd-market-badge">{pool.dex}</span>
                          )}
                        </td>
                        <td className="mono">
                          {(pool.priceUsd ?? 0) > 0
                            ? formatSubscriptUsdPrice(pool.priceUsd!)
                            : "—"}
                        </td>
                        <td
                          className={`mono ${chg >= 0 ? "wt-pos" : "wt-neg"}`}
                        >
                          {(pool.priceUsd ?? 0) > 0
                            ? `${chg >= 0 ? "+" : ""}${chg.toFixed(2)}%`
                            : "—"}
                        </td>
                        <td className="mono">
                          {(pool.volume24hUsd ?? 0) > 0
                            ? `$${formatCompactVolume(pool.volume24hUsd!)}`
                            : "—"}
                        </td>
                        <td className="mono subtle">
                          {(pool.liquidityUsd ?? 0) > 0
                            ? formatCompactMarketCap(pool.liquidityUsd!)
                            : "—"}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            ) : (
              <div className="trd-market-picker-empty">
                <span className="subtle">{t("None")}</span>
              </div>
            )}
          </div>
        </>
      )}

      {/* CUSTOM CSV / JSON FEEDS */}
      {draftVenue === "custom" && (
        <div
          className="trd-market-picker-list"
          role="listbox"
          aria-label={t("Custom")}
        >
          {filteredCustomFeeds.map((cf, idx) => {
            const isFav = isFavoriteMarket(favorites, "custom", cf.symbol);
            return (
              <div
                key={`${cf.symbol}:${cf.interval}`}
                role="option"
                data-kb-idx={idx}
                aria-selected={kbIndex === idx}
                tabIndex={0}
                className={`trd-market-row ${kbIndex === idx ? "is-kb-active" : ""}`}
                onClick={() => {
                  onSelect({
                    venue: "custom",
                    symbol: cf.symbol,
                    label: cf.symbol,
                  });
                  onClose();
                }}
              >
                <span className="trd-market-row-main">
                  <button
                    type="button"
                    className={`trd-fav-btn ${isFav ? "is-starred" : ""}`}
                    data-testid={`market-fav-custom-${cf.symbol}`}
                    aria-label={t("Favorite market")}
                    aria-pressed={isFav}
                    onClick={(e) =>
                      handleToggleFav(e, {
                        venue: "custom",
                        symbol: cf.symbol,
                        label: cf.symbol,
                      })
                    }
                  >
                    <Star
                      size={12}
                      fill={isFav ? "currentColor" : "none"}
                      aria-hidden="true"
                    />
                  </button>
                  <strong>{cf.symbol}</strong>
                  <span className="trd-market-badge">{cf.interval}</span>
                </span>
                <span className="subtle mono">{cf.barCount}</span>
              </div>
            );
          })}
          {filteredCustomFeeds.length === 0 && (
            <div className="trd-market-picker-empty">
              <span className="subtle">
                {t("Upload CSV/JSON candles in Data & APIs -> Custom CSV")}
              </span>
            </div>
          )}
        </div>
      )}

      {/* LIGHTER, BINANCE & YAHOO LIVE TABLES */}
      {useRichRefTable && (
        <div
          className="trd-market-picker-list trd-hl-table-wrap"
          role="listbox"
          aria-label={venueDisplayName(draftVenue)}
        >
          <table className="trd-hl-table">
            <thead>
              <tr>
                {(draftVenue === "lighter"
                  ? ([
                      ["symbol", "Market"],
                      ["markPrice", "Last Price"],
                      ["change24hPct", "24h Change"],
                      ["funding8h", "8h Funding"],
                      ["volume24hUsd", "Volume"],
                      ["openInterestUsd", "Open Interest"],
                    ] as const)
                  : ([
                      ["symbol", "Market"],
                      ["markPrice", "Last Price"],
                      ["change24hPct", "24h Change"],
                      ["volume24hUsd", "Volume"],
                    ] as const)
                ).map(([col, label]) => (
                  <th key={col}>
                    <button
                      type="button"
                      className={`trd-hl-sort-btn ${refSort.col === col ? "is-sorted" : ""}`}
                      onClick={() => toggleRefSort(col)}
                    >
                      <span>{t(label)}</span>
                      {refSort.col === col && (
                        <span aria-hidden="true">
                          {refSort.dir === "desc" ? "▾" : "▴"}
                        </span>
                      )}
                    </button>
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {filteredRefInstruments.map((inst, idx) => {
                const selected =
                  normActiveVenue === draftVenue &&
                  activeSymbol.toUpperCase() === inst.symbol.toUpperCase();
                const isFav = isFavoriteMarket(
                  favorites,
                  draftVenue,
                  inst.symbol,
                );
                const fund8h = formatHyperliquidFunding8h(inst);
                return (
                  <tr
                    key={`${draftVenue}:${inst.symbol}`}
                    role="option"
                    data-kb-idx={idx}
                    aria-selected={selected || kbIndex === idx}
                    tabIndex={0}
                    className={`trd-hl-row ${selected ? "is-selected" : ""} ${kbIndex === idx ? "is-kb-active" : ""}`}
                    data-symbol={inst.symbol}
                    onClick={() => {
                      onSelect({
                        venue: draftVenue,
                        symbol: inst.symbol,
                        label: inst.symbol,
                      });
                      onClose();
                    }}
                    onKeyDown={(e) => {
                      if (e.key === "Enter" || e.key === " ") {
                        e.preventDefault();
                        onSelect({
                          venue: draftVenue,
                          symbol: inst.symbol,
                          label: inst.symbol,
                        });
                        onClose();
                      }
                    }}
                  >
                    <td className="trd-hl-cell-mkt">
                      <button
                        type="button"
                        className={`trd-fav-btn ${isFav ? "is-starred" : ""}`}
                        data-testid={`market-fav-${draftVenue}-${inst.symbol}`}
                        aria-label={t("Favorite market")}
                        aria-pressed={isFav}
                        onClick={(e) =>
                          handleToggleFav(e, {
                            venue: draftVenue,
                            symbol: inst.symbol,
                            label: inst.symbol,
                          })
                        }
                      >
                        <Star
                          size={12}
                          fill={isFav ? "currentColor" : "none"}
                          aria-hidden="true"
                        />
                      </button>
                      <MarketAssetIcon
                        symbol={inst.symbol}
                        venue={draftVenue}
                        size={18}
                      />
                      <strong>{cleanDisplayTicker(inst.symbol)}</strong>
                      {draftVenue === "yahoo" && inst.base && (
                        <span className="subtle">{inst.base}</span>
                      )}
                      {inst.isSpot ? (
                        <span className="trd-market-badge">{t("Spot")}</span>
                      ) : !inst.isSpot &&
                        inst.maxLeverage &&
                        inst.maxLeverage > 1 ? (
                        <span className="trd-market-badge mono">
                          {inst.maxLeverage}x
                        </span>
                      ) : draftVenue === "binance" ? (
                        <span className="trd-market-badge">{t("Perp")}</span>
                      ) : null}
                      {isReferenceOnlyVenue(draftVenue) && (
                        <span className="trd-market-badge">{t("Paper")}</span>
                      )}
                    </td>
                    <LiveVenueMarketPriceCells
                      venue={draftVenue}
                      inst={inst}
                      network={
                        draftVenue === "lighter" ? lighterNetwork : undefined
                      }
                    />
                    {draftVenue === "lighter" && (
                      <td className="mono subtle">{fund8h}</td>
                    )}
                    <td className="mono subtle">
                      {(inst.volume24hUsd ?? 0) > 0
                        ? `$${formatCompactVolume(inst.volume24hUsd!)}`
                        : "—"}
                    </td>
                    {draftVenue === "lighter" && (
                      <td className="mono">
                        {!inst.isSpot && (inst.openInterestUsd ?? 0) > 0
                          ? `$${formatCompactVolume(inst.openInterestUsd!)}`
                          : "—"}
                      </td>
                    )}
                  </tr>
                );
              })}
            </tbody>
          </table>
          {filteredRefInstruments.length === 0 && (
            <div className="trd-market-picker-empty">
              <span className="subtle">
                {draftVenue === "binance" &&
                binanceTab === "perp" &&
                refInstruments.length > 0
                  ? t(
                      "Binance Futures unavailable in this region. Spot feed active.",
                    )
                  : t("None")}
              </span>
            </div>
          )}
        </div>
      )}

      {/* OTHER OPT-IN REFERENCE VENUES (Bybit, OKX, Coinbase, Kraken, Deribit, FRED, or fallback while loading) */}
      {(isReferenceOnlyVenue(draftVenue) || draftVenue === "lighter") &&
        draftVenue !== "dex" &&
        !useRichRefTable && (
          <div
            className="trd-market-picker-list"
            role="listbox"
            aria-label={venueDisplayName(draftVenue)}
          >
            {loadingRefInst && (
              <div className="trd-market-picker-empty">
                <span className="subtle">{t("Loading markets...")}</span>
              </div>
            )}
            {filteredRefPresets.map((preset, idx) => {
              const selected =
                normActiveVenue === draftVenue &&
                activeSymbol.toUpperCase() === preset.symbol.toUpperCase();
              const isFav = isFavoriteMarket(
                favorites,
                draftVenue,
                preset.symbol,
              );
              return (
                <div
                  key={`${draftVenue}:${preset.symbol}`}
                  role="option"
                  data-kb-idx={idx}
                  aria-selected={selected || kbIndex === idx}
                  tabIndex={-1}
                  className={`trd-market-row ${selected ? "is-selected" : ""} ${kbIndex === idx ? "is-kb-active" : ""}`}
                  data-symbol={preset.symbol}
                  onClick={() => {
                    onSelect({
                      venue: draftVenue,
                      symbol: preset.symbol,
                      label: preset.label,
                    });
                    onClose();
                  }}
                >
                  <span className="trd-market-row-main">
                    <button
                      type="button"
                      className={`trd-fav-btn ${isFav ? "is-starred" : ""}`}
                      data-testid={`market-fav-${draftVenue}-${preset.symbol}`}
                      aria-label={t("Favorite market")}
                      aria-pressed={isFav}
                      onClick={(e) =>
                        handleToggleFav(e, {
                          venue: draftVenue,
                          symbol: preset.symbol,
                          label: preset.label,
                        })
                      }
                    >
                      <Star
                        size={12}
                        fill={isFav ? "currentColor" : "none"}
                        aria-hidden="true"
                      />
                    </button>
                    <MarketAssetIcon
                      symbol={preset.symbol}
                      venue={draftVenue}
                      size={18}
                    />
                    <strong>{preset.label}</strong>
                    <span className="trd-market-badge">{t("Paper")}</span>
                  </span>
                  <span className="trd-market-row-metrics mono">
                    <span className="subtle">
                      {preset.subtitle || preset.symbol}
                    </span>
                  </span>
                </div>
              );
            })}
          </div>
        )}
    </form>
  );
}
