import { memo, useEffect, useMemo, useRef, useState } from "react";
import { useCore } from "../../core";
import { ShieldCheck, Star } from "../../icons";
import { livePriceStore, useLivePrice } from "../../live-price-store";
import {
  classifyHyperliquidMarketCategory,
  fetchInstruments,
  formatCompactMarketCap,
  formatCompactTokenAge,
  formatCompactVolume,
  formatHyperliquidDisplayPair,
  formatHyperliquidFunding8h,
  formatMarketPrice,
  formatSubscriptUsdPrice,
  isReferenceOnlyVenue,
  venueDisplayName,
  type CustomFeedSummary,
  type Instrument,
} from "../../market-data";
import { updateDataPlugin } from "../../data-plugins";
import {
  isFavoriteMarket,
  loadFavoriteMarkets,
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

const SOL_DISCOVER_TABS: ReadonlyArray<{
  id: SolanaDiscoverCategory;
  label: string;
  testId: string;
}> = [
  { id: "all", label: "All", testId: "sol-cat-all" },
  { id: "toptraded", label: "Top Traded", testId: "sol-cat-toptraded" },
  { id: "trending", label: "Trending", testId: "sol-cat-trending" },
  { id: "defi", label: "DeFi", testId: "sol-cat-defi" },
  { id: "stocks", label: "Stocks", testId: "sol-cat-stocks" },
  { id: "bridged", label: "Bridged", testId: "sol-cat-bridged" },
  { id: "memes", label: "Memes", testId: "sol-cat-memes" },
  { id: "verified", label: "Verified", testId: "sol-cat-verified" },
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
  | "favorites"
  | "crypto"
  | "perp"
  | "spot"
  | "tradfi"
  | "stocks"
  | "forex"
  | "commodities"
  | "indices"
  | "hip3"
  | "trending";

type HlSortCol =
  | "symbol"
  | "markPrice"
  | "change24hPct"
  | "funding8h"
  | "volume24hUsd"
  | "openInterestUsd";

const HL_TABS: ReadonlyArray<{ id: HlTab; label: string; testId: string }> = [
  { id: "all", label: "All", testId: "hl-tab-all" },
  { id: "favorites", label: "Favorites", testId: "hl-tab-favorites" },
  { id: "crypto", label: "Crypto", testId: "hl-tab-crypto" },
  { id: "perp", label: "Perps", testId: "hl-tab-perp" },
  { id: "spot", label: "Spot", testId: "hl-tab-spot" },
  { id: "tradfi", label: "Tradfi", testId: "hl-tab-tradfi" },
  { id: "stocks", label: "Stocks", testId: "hl-tab-stocks" },
  { id: "forex", label: "Forex", testId: "hl-tab-forex" },
  { id: "commodities", label: "Commodities", testId: "hl-tab-commodities" },
  { id: "indices", label: "Indices", testId: "hl-tab-indices" },
  { id: "hip3", label: "HIP-3", testId: "hl-tab-hip3" },
  { id: "trending", label: "Trending", testId: "hl-tab-trending" },
];

const LiveHlMarketPriceCells = memo(function LiveHlMarketPriceCells({
  inst,
  hlNetwork,
}: {
  inst: Instrument;
  hlNetwork: "mainnet" | "testnet";
}) {
  const quote = useLivePrice("hyperliquid", inst.symbol, {
    coinId: inst.coinId,
    network: hlNetwork,
  });
  const price = quote?.price ?? inst.markPrice ?? 0;
  const prev = quote?.prevDayPrice ?? inst.prevDayPrice ?? 0;
  const chg = quote?.change24hPct ?? inst.change24hPct ?? 0;
  const absDelta = prev > 0 && price > 0 ? price - prev : null;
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

export function MarketPickerPopover({
  venues,
  activeVenue,
  activeSymbol,
  hlNetwork = "mainnet",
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
  const [localRefVisible, setLocalRefVisible] = useState(
    Boolean(showReferenceFeeds || isReferenceOnlyVenue(normActiveVenue)),
  );
  const refVisible = Boolean(showReferenceFeeds || localRefVisible);
  const visibleVenues = useMemo(() => {
    const primary = venues.filter((v) => !isReferenceOnlyVenue(v));
    const refs = venues.filter((v) => isReferenceOnlyVenue(v));
    if (refVisible) return [...primary, ...refs];
    if (
      isReferenceOnlyVenue(normActiveVenue) &&
      refs.includes(normActiveVenue)
    ) {
      return [...primary, normActiveVenue];
    }
    return primary;
  }, [normActiveVenue, refVisible, venues]);
  const [draftVenue, setDraftVenue] = useState<string>(() =>
    venues.includes(normActiveVenue)
      ? normActiveVenue
      : (venues[0] ?? "hyperliquid"),
  );
  const [query, setQuery] = useState("");
  const [hlTab, setHlTab] = useState<HlTab>("all");
  const [hlStrict, setHlStrict] = useState<"strict" | "all">("strict");
  const [hlSort, setHlSort] = useState<{ col: HlSortCol; dir: "asc" | "desc" }>(
    { col: "volume24hUsd", dir: "desc" },
  );
  const [solCategory, setSolCategory] = useState<SolanaDiscoverCategory>("all");
  const [solDiscover, setSolDiscover] = useState<SolanaTokenMeta[]>([]);
  const [loadingSolDiscover, setLoadingSolDiscover] = useState(false);
  const [solanaResults, setSolanaResults] = useState<SolanaTokenMeta[]>([]);
  const [solanaLookupMeta, setSolanaLookupMeta] =
    useState<SolanaTokenMeta | null>(null);
  const [searchingSol, setSearchingSol] = useState(false);
  const [refInstruments, setRefInstruments] = useState<Instrument[]>([]);
  const [loadingRefInst, setLoadingRefInst] = useState(false);
  const [favorites, setFavorites] = useState<FavoriteMarketItem[]>(() =>
    loadFavoriteMarkets(),
  );
  const [kbIndex, setKbIndex] = useState<number>(-1);
  const formRef = useRef<HTMLFormElement | null>(null);

  function handleToggleFav(
    e: React.MouseEvent,
    entry: FavoriteMarketItem,
  ): void {
    e.preventDefault();
    e.stopPropagation();
    setFavorites((prev) => toggleFavoriteMarket(prev, entry));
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
    void discoverSolanaTokens(core, solCategory, 25)
      .then((res) => {
        if (!alive) return;
        const list = res.tokens ?? [];
        SOL_DISCOVER_CACHE.set(solCategory, { at: Date.now(), tokens: list });
        setSolDiscover(list);
        for (const tk of list) {
          if (tk.priceUsd && tk.priceUsd > 0) {
            livePriceStore.updatePrice("solana", tk.mint, tk.priceUsd, {
              change24hPct: tk.change24hPct ?? undefined,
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

  // Load curated live multi-asset instruments for Lighter & Cash Indices (Yahoo).
  useEffect(() => {
    if (
      (draftVenue !== "lighter" && draftVenue !== "yahoo") ||
      core.mode !== "ready"
    ) {
      setRefInstruments([]);
      setLoadingRefInst(false);
      return;
    }
    let alive = true;
    setLoadingRefInst(true);
    void fetchInstruments(
      core,
      draftVenue,
      undefined,
      draftVenue === "lighter" ? { network: hlNetwork } : undefined,
    )
      .then(async (items) => {
        if (!alive) return;
        if (items.length === 0) {
          await updateDataPlugin(core, draftVenue, {
            enabled: true,
            dataFeedEnabled: true,
          }).catch(() => {});
          const retried = await fetchInstruments(core, draftVenue, undefined, {
            force: true,
            ...(draftVenue === "lighter" ? { network: hlNetwork } : {}),
          }).catch(() => []);
          if (!alive) return;
          items = retried;
        }
        if (items.length > 0) {
          livePriceStore.seedInstruments(
            items,
            draftVenue === "lighter" ? hlNetwork : undefined,
          );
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
  }, [core, draftVenue, hlNetwork]);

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
      void searchSolanaTokens(core, q, 20)
        .then((res) => {
          if (!alive) return;
          setSolanaResults(res.tokens ?? []);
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
      if (hlStrict === "strict" && !isStrict && !q) {
        return false;
      }
      const cls = classifyHyperliquidMarketCategory(it);
      switch (hlTab) {
        case "favorites":
          if (!isFavoriteMarket(favorites, "hyperliquid", it.symbol)) {
            return false;
          }
          break;
        case "perp":
          if (it.isSpot) return false;
          break;
        case "spot":
          if (!it.isSpot) return false;
          break;
        case "crypto":
          if (cls !== "crypto") return false;
          break;
        case "tradfi":
          if (it.category !== "tradfi" && cls === "crypto") return false;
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
        case "trending":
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
      if (hlTab === "trending" && hlSort.col === "volume24hUsd") {
        const av =
          Math.abs(a.change24hPct ?? 0) *
          Math.log10((a.volume24hUsd ?? 1) + 10);
        const bv =
          Math.abs(b.change24hPct ?? 0) *
          Math.log10((b.volume24hUsd ?? 1) + 10);
        return bv - av;
      }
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
    if (!ql) return refInstruments;
    return refInstruments.filter(
      (it) =>
        it.symbol.toLowerCase().includes(ql) ||
        it.base.toLowerCase().includes(ql) ||
        (it.category ?? "").toLowerCase().includes(ql) ||
        it.assetClass.toLowerCase().includes(ql),
    );
  }, [query, refInstruments]);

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
    (draftVenue === "lighter" || draftVenue === "yahoo") &&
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
    if (draftVenue === "custom") {
      return customFeeds.map((cf) => ({
        venue: "custom",
        symbol: cf.symbol,
        label: cf.symbol,
      }));
    }
    if (useRichRefTable) {
      return filteredRefInstruments.map((inst) => ({
        venue: draftVenue,
        symbol: inst.symbol,
        label:
          draftVenue === "yahoo" && inst.base ? `${inst.symbol}` : inst.symbol,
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
    customFeeds,
    draftVenue,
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

  function toggleHlSort(col: HlSortCol) {
    setHlSort((prev) =>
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
    if (trimmed) {
      onSelect({
        venue: draftVenue,
        symbol: trimmed.toUpperCase(),
        label: trimmed.toUpperCase(),
      });
      onClose();
    }
  }

  const isWidePicker =
    draftVenue === "hyperliquid" ||
    draftVenue === "solana" ||
    draftVenue === "lighter" ||
    draftVenue === "yahoo";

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
      <div
        className="trd-chip-row trd-venue-chip-row"
        role="group"
        aria-label={t("Venue")}
      >
        <button
          type="button"
          className={`trd-chip ${draftVenue === "favorites" ? "is-selected" : ""}`}
          data-testid="market-picker-favorites-tab"
          aria-pressed={draftVenue === "favorites"}
          onClick={() => {
            setDraftVenue("favorites");
            setQuery("");
            setKbIndex(-1);
          }}
        >
          <Star size={11} aria-hidden="true" /> {t("Favorites")}
          {favorites.length > 0 ? ` (${favorites.length})` : ""}
        </button>
        {visibleVenues.map((v) => (
          <button
            key={v}
            type="button"
            className={`trd-chip ${draftVenue === v ? "is-selected" : ""}`}
            data-testid={`market-picker-venue-${v}`}
            aria-pressed={draftVenue === v}
            onClick={() => {
              setDraftVenue(v);
              setQuery("");
              setKbIndex(-1);
            }}
          >
            {venueDisplayName(v)}
          </button>
        ))}
        <button
          type="button"
          className={`trd-chip trd-ref-feeds-toggle ${refVisible ? "is-selected" : ""}`}
          data-testid="market-picker-ref-toggle"
          aria-pressed={refVisible}
          onClick={() => {
            const next = !refVisible;
            setLocalRefVisible(next);
            onToggleReferenceFeeds?.(next);
          }}
        >
          {t("Reference Feeds")}
        </button>
      </div>

      <div className="trd-market-search-row">
        <input
          type="search"
          aria-label={t("Symbol")}
          placeholder={
            draftVenue === "solana"
              ? t("Search token or paste mint")
              : draftVenue === "hyperliquid"
                ? t("Search Hyperliquid markets")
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
          className="wt-btn-rose-sm"
          disabled={
            draftVenue !== "solana" && !query.trim() && filteredHl.length === 0
          }
        >
          {t("Open")}
        </button>
      </div>

      {draftVenue === "favorites" && (
        <div
          className="trd-market-picker-list"
          role="listbox"
          aria-label={t("Favorites")}
        >
          {filteredFavorites.map((fav, idx) => {
            const selected =
              normActiveVenue === fav.venue &&
              activeSymbol.toLowerCase() === fav.symbol.toLowerCase();
            return (
              <div
                key={`fav-${fav.venue}:${fav.symbol}`}
                role="option"
                data-kb-idx={idx}
                aria-selected={selected || kbIndex === idx}
                tabIndex={-1}
                className={`trd-market-row ${selected ? "is-selected" : ""} ${kbIndex === idx ? "is-kb-active" : ""}`}
                onClick={() => {
                  onSelect({
                    venue: fav.venue,
                    symbol: fav.symbol,
                    coinId: fav.coinId,
                    label: fav.label || fav.symbol,
                  });
                  onClose();
                }}
              >
                <span className="trd-market-row-main">
                  <button
                    type="button"
                    className="icon-button trd-fav-btn is-starred"
                    data-testid={`market-fav-${fav.venue}-${fav.symbol}`}
                    aria-label={t("Remove favorite")}
                    onClick={(e) => handleToggleFav(e, fav)}
                  >
                    <Star size={12} aria-hidden="true" />
                  </button>
                  <MarketAssetIcon
                    symbol={fav.symbol}
                    venue={fav.venue}
                    label={fav.label || fav.symbol}
                    size={16}
                  />
                  <strong>{cleanDisplayTicker(fav.symbol, fav.label)}</strong>
                  <span className="trd-market-badge">
                    {venueDisplayName(fav.venue)}
                  </span>
                </span>
                <span className="subtle mono">{fav.symbol}</span>
              </div>
            );
          })}
          {filteredFavorites.length === 0 && (
            <div className="trd-market-picker-empty">
              <span className="subtle">{t("No favorite markets")}</span>
            </div>
          )}
        </div>
      )}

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
                        className={`icon-button trd-fav-btn ${isFav ? "is-starred" : ""}`}
                        data-testid={`market-fav-hyperliquid-${inst.symbol}`}
                        aria-label={t("Favorite market")}
                        onClick={(e) =>
                          handleToggleFav(e, {
                            venue: "hyperliquid",
                            symbol: inst.symbol,
                            coinId: inst.coinId || inst.symbol,
                            label: displayPair,
                          })
                        }
                      >
                        <Star size={11} aria-hidden="true" />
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
                    <LiveHlMarketPriceCells inst={inst} hlNetwork={hlNetwork} />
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
                          className={`icon-button trd-fav-btn ${isFav ? "is-starred" : ""}`}
                          data-testid={`market-fav-solana-${row.mint}`}
                          aria-label={t("Favorite market")}
                          onClick={(e) =>
                            handleToggleFav(e, {
                              venue: "solana",
                              symbol: row.mint,
                              label: row.symbol,
                            })
                          }
                        >
                          <Star size={11} aria-hidden="true" />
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

      {draftVenue === "custom" && customFeeds.length > 0 && (
        <div className="trd-market-picker-list">
          {customFeeds.map((cf) => (
            <button
              key={`${cf.symbol}:${cf.interval}`}
              type="button"
              className="trd-market-row"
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
                <strong>{cf.symbol}</strong>
                <span className="trd-market-badge">{cf.interval}</span>
              </span>
              <span className="subtle mono">{cf.barCount}</span>
            </button>
          ))}
        </div>
      )}

      {useRichRefTable && (
        <div
          className="trd-market-picker-list trd-hl-table-wrap"
          role="listbox"
          aria-label={venueDisplayName(draftVenue)}
        >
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
              {filteredRefInstruments.map((inst, idx) => {
                const selected =
                  normActiveVenue === draftVenue &&
                  activeSymbol.toUpperCase() === inst.symbol.toUpperCase();
                const isFav = isFavoriteMarket(
                  favorites,
                  draftVenue,
                  inst.symbol,
                );
                const chg = inst.change24hPct ?? 0;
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
                        className={`icon-button trd-fav-btn ${isFav ? "is-starred" : ""}`}
                        data-testid={`market-fav-${draftVenue}-${inst.symbol}`}
                        aria-label={t("Favorite market")}
                        onClick={(e) =>
                          handleToggleFav(e, {
                            venue: draftVenue,
                            symbol: inst.symbol,
                            label: inst.symbol,
                          })
                        }
                      >
                        <Star size={11} aria-hidden="true" />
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
                      {inst.category && (
                        <span className="trd-market-badge">
                          {inst.category}
                        </span>
                      )}
                      {isReferenceOnlyVenue(draftVenue) && (
                        <span className="trd-market-badge">
                          {t("Read-only")}
                        </span>
                      )}
                    </td>
                    <td className="mono">
                      {(inst.markPrice ?? 0) > 0
                        ? formatMarketPrice(inst.markPrice!)
                        : "—"}
                    </td>
                    <td className={`mono ${chg >= 0 ? "wt-pos" : "wt-neg"}`}>
                      {(inst.markPrice ?? 0) > 0
                        ? `${chg >= 0 ? "+" : ""}${chg.toFixed(2)}%`
                        : "—"}
                    </td>
                    <td className="mono subtle">
                      {(inst.volume24hUsd ?? 0) > 0
                        ? `$${formatCompactVolume(inst.volume24hUsd!)}`
                        : "—"}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {(isReferenceOnlyVenue(draftVenue) || draftVenue === "lighter") &&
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
                      className={`icon-button trd-fav-btn ${isFav ? "is-starred" : ""}`}
                      data-testid={`market-fav-${draftVenue}-${preset.symbol}`}
                      aria-label={t("Favorite market")}
                      onClick={(e) =>
                        handleToggleFav(e, {
                          venue: draftVenue,
                          symbol: preset.symbol,
                          label: preset.label,
                        })
                      }
                    >
                      <Star size={11} aria-hidden="true" />
                    </button>
                    <strong>{preset.label}</strong>
                    <span className="trd-market-badge">{t("Read-only")}</span>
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
