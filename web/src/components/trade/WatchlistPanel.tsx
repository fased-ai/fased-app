import { memo, useEffect, useMemo, useRef, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import {
  ArrowDown,
  ArrowUp,
  ArrowUpDown,
  ChevronDown,
  ChevronRight,
  Database,
  FolderPlus,
  PanelRightClose,
  Pencil,
  Plus,
  RotateCcw,
  Trash2,
  X,
} from "../../icons";
import { Dialog } from "../shared";
import { livePriceStore, useLivePrice } from "../../live-price-store";
import {
  ALL_CHART_VENUES,
  CHART_INTERVALS,
  DEFAULT_WATCHLIST_ITEMS,
  DEFAULT_WATCHLIST_SECTIONS,
  fetchCustomFeeds,
  fetchInstruments,
  fetchWatchlists,
  formatCompactVolume,
  formatMarketPrice,
  formatSubscriptUsdPrice,
  inferWatchlistSection,
  ingestCustomCandles,
  matchInstrumentSymbol,
  saveWatchlist,
  venueDisplayName,
  type CustomFeedSummary,
  type Instrument,
  type Interval,
  type Venue,
  type Watchlist,
  type WatchlistItem,
} from "../../market-data";
import {
  BASE58_MINT_RE,
  lookupSolanaTokenMeta,
  type SolanaTokenMeta,
} from "../../wallets";
import { TokenAvatar } from "../wallets/TokenAvatar";
import { MarketAssetIcon } from "../shared/MarketAssetIcon";
import {
  cleanDisplayTicker,
  invalidateUnifiedWatchlists,
} from "../../unified-markets";
import { shortAddress } from "../wallets/wallet-helpers";

const PREFERRED_VENUE_ORDER: readonly Venue[] = [
  "hyperliquid",
  "lighter",
  "solana",
  "binance",
  "bybit",
  "okx",
  "coinbase",
  "kraken",
  "deribit",
  "yahoo",
  "custom",
];

function slugifySection(name: string): string {
  return (
    name
      .trim()
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+|-+$/g, "") || "section"
  );
}

function formatSignedDelta(delta: number): string {
  const abs = Math.abs(delta);
  const sign = delta >= 0 ? "+" : "-";
  return `${sign}${formatMarketPrice(abs)}`;
}

function displayWatchlistSymbol(
  item: WatchlistItem,
  solMeta?: SolanaTokenMeta,
): string {
  if (item.venue === "solana") {
    if (solMeta?.symbol) return solMeta.symbol;
    if (item.label) return item.label;
    return BASE58_MINT_RE.test(item.symbol)
      ? shortAddress(item.symbol)
      : item.symbol;
  }
  if (item.label) return cleanDisplayTicker(item.symbol, item.label);
  return cleanDisplayTicker(item.symbol);
}

const WatchlistRowMetrics = memo(function WatchlistRowMetrics({
  venue,
  symbol,
  coinId,
  fallbackPrice,
  fallbackPrevDay,
  fallbackChangePct,
  fallbackVolumeUsd,
  colMode,
  hlNetwork,
}: {
  venue: string;
  symbol: string;
  coinId?: string;
  fallbackPrice?: number;
  fallbackPrevDay?: number;
  fallbackChangePct?: number | null;
  fallbackVolumeUsd?: number;
  colMode: "chg" | "vol";
  hlNetwork: "mainnet" | "testnet";
}) {
  const vLow = venue.trim().toLowerCase();
  const preferredNet = vLow === "hyperliquid" ? hlNetwork : undefined;
  const primaryQuote = useLivePrice(venue, symbol, {
    coinId,
    network: preferredNet,
  });
  const mainnetQuote = useLivePrice(
    preferredNet === "testnet" ? venue : undefined,
    preferredNet === "testnet" ? symbol : undefined,
    {
      coinId,
      network: "mainnet",
    },
  );
  const quote =
    primaryQuote && primaryQuote.price > 0 ? primaryQuote : mainnetQuote;
  const price = quote?.price ?? fallbackPrice ?? 0;
  const chgPct =
    quote?.change24hPct !== undefined
      ? quote.change24hPct
      : (fallbackChangePct ?? undefined);
  const prevDay =
    quote?.prevDayPrice ??
    fallbackPrevDay ??
    (price > 0 &&
    typeof chgPct === "number" &&
    Number.isFinite(chgPct) &&
    chgPct > -99.9
      ? price / (1 + chgPct / 100)
      : undefined);
  const absDelta =
    price > 0 && prevDay && prevDay > 0 ? price - prevDay : undefined;
  const volUsd = quote?.volume24hUsd ?? fallbackVolumeUsd;
  const isSol = venue.trim().toLowerCase() === "solana";
  const pctClass =
    typeof chgPct === "number" && Number.isFinite(chgPct)
      ? chgPct >= 0
        ? "wt-pos"
        : "wt-neg"
      : "subtle";
  const deltaClass =
    typeof absDelta === "number" && Number.isFinite(absDelta)
      ? absDelta >= 0
        ? "wt-pos"
        : "wt-neg"
      : "subtle";

  return (
    <>
      <span className="trd-wl-col-last mono">
        {price > 0
          ? isSol
            ? formatSubscriptUsdPrice(price)
            : formatMarketPrice(price)
          : "—"}
      </span>
      {colMode === "vol" ? (
        <span className="trd-wl-col-mid mono subtle">
          {volUsd && volUsd > 0 ? `$${formatCompactVolume(volUsd)}` : "—"}
        </span>
      ) : (
        <span className={`trd-wl-col-mid mono ${deltaClass}`}>
          {typeof absDelta === "number" && Number.isFinite(absDelta)
            ? formatSignedDelta(absDelta)
            : "—"}
        </span>
      )}
      <span className={`trd-wl-col-pct mono ${pctClass}`}>
        {typeof chgPct === "number" && Number.isFinite(chgPct)
          ? `${chgPct >= 0 ? "+" : ""}${chgPct.toFixed(2)}%`
          : "—"}
      </span>
    </>
  );
});

export function WatchlistPanel({
  activeVenue,
  activeSymbol,
  enabledVenues,
  hlNetwork = "mainnet",
  hlInstruments = [],
  onSelectItem,
  onCollapse,
}: {
  activeVenue: string;
  activeSymbol: string;
  enabledVenues?: string[];
  hlNetwork?: "mainnet" | "testnet";
  hlInstruments?: Instrument[];
  onSelectItem: (item: WatchlistItem) => void;
  onCollapse?: () => void;
}) {
  const { t } = useUI();
  const core = useCore();
  const [lists, setLists] = useState<Watchlist[]>([]);
  const [addModalOpen, setAddModalOpen] = useState(false);
  const [sectionModalOpen, setSectionModalOpen] = useState(false);
  const [csvModalOpen, setCsvModalOpen] = useState(false);
  const [venue, setVenue] = useState<Venue>("hyperliquid");
  const [modalVenueFilter, setModalVenueFilter] = useState<"all" | Venue>(
    "all",
  );
  const [modalCatalog, setModalCatalog] = useState<
    Record<string, Instrument[]>
  >({});
  const [modalSolPreview, setModalSolPreview] =
    useState<SolanaTokenMeta | null>(null);
  const [modalSolBusy, setModalSolBusy] = useState(false);
  const [symbol, setSymbol] = useState("");
  const [itemLabel, setItemLabel] = useState("");
  const [itemSection, setItemSection] = useState("Crypto");
  const [interval, setInterval] = useState<Interval>("1h");
  const [newSectionName, setNewSectionName] = useState("");
  const [renamingSection, setRenamingSection] = useState<string | null>(null);
  const [renameDraft, setRenameDraft] = useState("");
  const [collapsedSections, setCollapsedSections] = useState<
    Record<string, boolean>
  >({});
  const [colMode, setColMode] = useState<"chg" | "vol">("chg");
  const [sortCol, setSortCol] = useState<
    "none" | "symbol" | "last" | "mid" | "pct"
  >("none");
  const [sortDir, setSortDir] = useState<"asc" | "desc">("desc");
  const [filterQuery, setFilterQuery] = useState("");
  const [venueFilter, setVenueFilter] = useState<"all" | Venue>("all");
  const [saving, setSaving] = useState(false);
  const [customFeeds, setCustomFeeds] = useState<CustomFeedSummary[]>([]);
  const [solMetaMap, setSolMetaMap] = useState<Record<string, SolanaTokenMeta>>(
    {},
  );
  const [refInstMap, setRefInstMap] = useState<Record<string, Instrument>>({});
  const [csvSymbol, setCsvSymbol] = useState("CUSTOM1");
  const [csvInterval, setCsvInterval] = useState("1h");
  const [csvText, setCsvText] = useState("");
  const [csvStatus, setCsvStatus] = useState("");
  const [error, setError] = useState("");
  const coreRef = useRef(core);
  coreRef.current = core;

  useEffect(() => {
    if (core.mode !== "ready") return;
    const controller = new AbortController();
    let mounted = true;
    const curCore = coreRef.current;
    const load = () => {
      fetchWatchlists(curCore, controller.signal)
        .then((res) => {
          if (mounted) setLists(res);
        })
        .catch(() => {});
      fetchCustomFeeds(curCore, controller.signal)
        .then((res) => {
          if (mounted) setCustomFeeds(res);
        })
        .catch(() => {});
    };
    load();
    const onUpdated = () => load();
    window.addEventListener("fased:watchlists-updated", onUpdated);
    return () => {
      mounted = false;
      window.removeEventListener("fased:watchlists-updated", onUpdated);
      controller.abort();
    };
  }, [core.mode, core.request]);

  const current: Watchlist = lists[0] ?? {
    id: "core-desk",
    name: "Core Desk",
    sections: [...DEFAULT_WATCHLIST_SECTIONS],
    items: DEFAULT_WATCHLIST_ITEMS.map((x) => ({ ...x })),
  };

  // Dynamic venue list for filter dropdown & Add modal — adapts cleanly to ALL exchanges.
  const allVenueOptions = useMemo<Venue[]>(() => {
    const out: Venue[] = [];
    const seen = new Set<string>();
    const add = (raw?: string) => {
      const v = (raw ?? "").trim().toLowerCase() as Venue;
      if (!v || seen.has(v)) return;
      seen.add(v);
      out.push(v);
    };
    for (const v of PREFERRED_VENUE_ORDER) add(v);
    for (const v of enabledVenues ?? []) add(v);
    for (const it of current.items) add(it.venue);
    for (const v of ALL_CHART_VENUES) add(v);
    add("custom");
    return out;
  }, [current.items, enabledVenues]);

  const venueItemCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const it of current.items) {
      const v = it.venue.trim().toLowerCase();
      counts.set(v, (counts.get(v) ?? 0) + 1);
    }
    return counts;
  }, [current.items]);

  const filterVenueOptions = useMemo(() => {
    const out: Venue[] = [];
    const seen = new Set<string>();
    const add = (raw?: string) => {
      const v = (raw ?? "").trim().toLowerCase() as Venue;
      if (!v || seen.has(v)) return;
      seen.add(v);
      out.push(v);
    };
    for (const it of current.items) add(it.venue);
    for (const v of enabledVenues ?? []) add(v);
    for (const v of PREFERRED_VENUE_ORDER) {
      if (
        v === "hyperliquid" ||
        v === "lighter" ||
        v === "solana" ||
        v === "binance"
      ) {
        add(v);
      }
    }
    return out;
  }, [current.items, enabledVenues]);

  // Load instruments on-demand when Add modal opens or user picks another exchange.
  useEffect(() => {
    if (!addModalOpen || core.mode !== "ready") return;
    const targets: Venue[] =
      modalVenueFilter === "all"
        ? ["lighter", "binance", "yahoo"]
        : modalVenueFilter !== "hyperliquid" &&
            modalVenueFilter !== "solana" &&
            modalVenueFilter !== "custom"
          ? [modalVenueFilter]
          : [];
    let alive = true;
    for (const tv of targets) {
      if (modalCatalog[tv]) continue;
      void fetchInstruments(coreRef.current, tv)
        .then((items) => {
          if (!alive || !items) return;
          livePriceStore.seedInstruments(items);
          setModalCatalog((prev) => ({ ...prev, [tv]: items }));
        })
        .catch(() => {});
    }
    return () => {
      alive = false;
    };
  }, [addModalOpen, core.mode, modalCatalog, modalVenueFilter]);

  // Live Solana Base58 mint preview when user pastes a Solana mint in Add modal.
  useEffect(() => {
    if (!addModalOpen || core.mode !== "ready") {
      setModalSolPreview(null);
      return;
    }
    const trimmed = symbol.trim();
    if (!BASE58_MINT_RE.test(trimmed)) {
      setModalSolPreview(null);
      setModalSolBusy(false);
      return;
    }
    let alive = true;
    setModalSolBusy(true);
    void lookupSolanaTokenMeta(coreRef.current, [trimmed])
      .then((res) => {
        if (!alive) return;
        const meta = res?.tokens?.[trimmed] ?? null;
        setModalSolPreview(meta);
        if (meta?.symbol) {
          setVenue("solana");
        }
      })
      .catch(() => {
        if (alive) setModalSolPreview(null);
      })
      .finally(() => {
        if (alive) setModalSolBusy(false);
      });
    return () => {
      alive = false;
    };
  }, [addModalOpen, core.mode, symbol]);

  const modalSuggestions = useMemo(() => {
    if (!addModalOpen) return [];
    const q = symbol.trim().toLowerCase();
    type MatchItem = {
      venue: Venue;
      symbol: string;
      display: string;
      price?: number;
      change24hPct?: number;
      volume24hUsd?: number;
      logoUri?: string;
    };
    const pool: MatchItem[] = [];
    const byKey = new Map<string, MatchItem>();
    const push = (m: MatchItem) => {
      const k = `${m.venue}:${m.display.toLowerCase()}`;
      const existing = byKey.get(k);
      if (existing) {
        if ((m.volume24hUsd ?? 0) > (existing.volume24hUsd ?? 0)) {
          byKey.set(k, m);
        }
        return;
      }
      byKey.set(k, m);
    };

    if (modalSolPreview && BASE58_MINT_RE.test(symbol.trim())) {
      push({
        venue: "solana",
        symbol: symbol.trim(),
        display: modalSolPreview.symbol || shortAddress(symbol.trim()),
        price: modalSolPreview.priceUsd,
        change24hPct: modalSolPreview.change24hPct ?? undefined,
        logoUri: modalSolPreview.logoUri,
      });
    }

    const allow = (v: Venue) =>
      modalVenueFilter === "all" || modalVenueFilter === v;

    if (allow("hyperliquid")) {
      for (const inst of hlInstruments) {
        push({
          venue: "hyperliquid",
          symbol: inst.symbol,
          display: cleanDisplayTicker(inst.symbol),
          price: inst.markPrice,
          change24hPct: inst.change24hPct,
          volume24hUsd: inst.volume24hUsd,
        });
      }
    }

    for (const [vKey, insts] of Object.entries(modalCatalog)) {
      const v = vKey as Venue;
      if (!allow(v)) continue;
      for (const inst of insts) {
        push({
          venue: v,
          symbol: inst.symbol,
          display: cleanDisplayTicker(inst.symbol),
          price: inst.markPrice,
          change24hPct: inst.change24hPct,
          volume24hUsd: inst.volume24hUsd,
        });
      }
    }

    for (const inst of Object.values(refInstMap)) {
      const v = (inst.venue || "").trim().toLowerCase() as Venue;
      if (!v || !allow(v)) continue;
      push({
        venue: v,
        symbol: inst.symbol,
        display: cleanDisplayTicker(inst.symbol),
        price: inst.markPrice,
        change24hPct: inst.change24hPct,
        volume24hUsd: inst.volume24hUsd,
      });
    }

    if (allow("custom")) {
      for (const cf of customFeeds) {
        push({
          venue: "custom",
          symbol: cf.symbol,
          display: cf.symbol,
        });
      }
    }

    for (const item of byKey.values()) {
      pool.push(item);
    }

    const filtered = q
      ? pool.filter(
          (m) =>
            m.display.toLowerCase().includes(q) ||
            m.symbol.toLowerCase().includes(q) ||
            venueDisplayName(m.venue).toLowerCase().includes(q),
        )
      : pool;

    filtered.sort((a, b) => {
      if (q) {
        const aExact =
          a.display.toLowerCase() === q || a.symbol.toLowerCase() === q ? 1 : 0;
        const bExact =
          b.display.toLowerCase() === q || b.symbol.toLowerCase() === q ? 1 : 0;
        if (aExact !== bExact) return bExact - aExact;
        const aStarts = a.display.toLowerCase().startsWith(q) ? 1 : 0;
        const bStarts = b.display.toLowerCase().startsWith(q) ? 1 : 0;
        if (aStarts !== bStarts) return bStarts - aStarts;
      }
      return (b.volume24hUsd ?? 0) - (a.volume24hUsd ?? 0);
    });
    return filtered.slice(0, 12);
  }, [
    addModalOpen,
    customFeeds,
    hlInstruments,
    modalCatalog,
    modalSolPreview,
    modalVenueFilter,
    refInstMap,
    symbol,
  ]);

  // Hydrate Solana Base58 mint metadata (logo, symbol, live price, 24h%) for watchlist rows.
  const solanaMintsKey = useMemo(() => {
    const mints = current.items
      .filter((it) => it.venue === "solana" && BASE58_MINT_RE.test(it.symbol))
      .map((it) => it.symbol);
    return Array.from(new Set(mints)).sort().join(",");
  }, [current.items]);

  useEffect(() => {
    if (core.mode !== "ready" || !solanaMintsKey) return;
    const mints = solanaMintsKey.split(",").filter(Boolean);
    if (mints.length === 0) return;
    let alive = true;
    void lookupSolanaTokenMeta(coreRef.current, mints)
      .then((res) => {
        if (!alive || !res?.tokens) return;
        setSolMetaMap((prev) => ({ ...prev, ...res.tokens }));
        for (const [mint, meta] of Object.entries(res.tokens)) {
          if (meta?.priceUsd && meta.priceUsd > 0) {
            livePriceStore.updatePrice("solana", mint, meta.priceUsd, {
              change24hPct: meta.change24hPct ?? undefined,
              source: "rest",
            });
          }
        }
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [core.mode, solanaMintsKey]);

  // Hydrate all non-Hyperliquid / non-Solana / non-custom venues in the watchlist.
  const refVenuesKey = useMemo(() => {
    const venues = current.items
      .map((it) => it.venue.trim().toLowerCase())
      .filter(
        (v) => v && v !== "hyperliquid" && v !== "solana" && v !== "custom",
      );
    return Array.from(new Set(venues)).sort().join(",");
  }, [current.items]);

  useEffect(() => {
    if (core.mode !== "ready" || !refVenuesKey) return;
    const venues = refVenuesKey.split(",").filter(Boolean);
    if (venues.length === 0) return;
    let alive = true;
    const loadRef = () => {
      for (const v of venues) {
        void fetchInstruments(coreRef.current, v)
          .then((items) => {
            if (!alive || !items || items.length === 0) return;
            livePriceStore.seedInstruments(items);
            setRefInstMap((prev) => {
              const next = { ...prev };
              for (const inst of items) {
                next[`${v}:${inst.symbol.toUpperCase()}`] = inst;
              }
              return next;
            });
          })
          .catch(() => {});
      }
    };
    loadRef();
    const timer = window.setInterval(loadRef, 60_000);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, [core.mode, refVenuesKey]);

  const orderedSections = useMemo(() => {
    const out: string[] = [];
    const seen = new Set<string>();
    const pushSec = (raw: string) => {
      const s = raw.trim();
      if (!s) return;
      const low = s.toLowerCase();
      if (seen.has(low)) return;
      seen.add(low);
      out.push(s);
    };
    const explicit = current.sections ?? [];
    for (const s of explicit) pushSec(s);
    for (const it of current.items) {
      pushSec(inferWatchlistSection(it.venue, it.symbol, it.section));
    }
    if (out.length === 0) {
      for (const s of DEFAULT_WATCHLIST_SECTIONS) pushSec(s);
    }
    return out;
  }, [current.items, current.sections]);

  const visibleItems = useMemo(() => {
    const q = filterQuery.trim().toLowerCase();
    return current.items.filter((item) => {
      if (venueFilter !== "all" && item.venue !== venueFilter) return false;
      if (!q) return true;
      const solMeta = solMetaMap[item.symbol];
      const disp = displayWatchlistSymbol(item, solMeta).toLowerCase();
      const sec = inferWatchlistSection(
        item.venue,
        item.symbol,
        item.section,
      ).toLowerCase();
      return (
        disp.includes(q) ||
        item.symbol.toLowerCase().includes(q) ||
        item.venue.toLowerCase().includes(q) ||
        venueDisplayName(item.venue).toLowerCase().includes(q) ||
        sec.includes(q)
      );
    });
  }, [current.items, filterQuery, solMetaMap, venueFilter]);

  function toggleWlSort(col: "symbol" | "last" | "mid" | "pct") {
    if (sortCol !== col) {
      setSortCol(col);
      setSortDir(col === "symbol" ? "asc" : "desc");
    } else if (sortDir === (col === "symbol" ? "asc" : "desc")) {
      setSortDir(col === "symbol" ? "desc" : "asc");
    } else {
      setSortCol("none");
    }
  }

  function resolveSortMetric(item: WatchlistItem) {
    const v = item.venue.trim().toLowerCase();
    const hlMatch =
      v === "hyperliquid"
        ? hlInstruments.find((it) =>
            matchInstrumentSymbol(
              "hyperliquid",
              it.symbol,
              item.symbol,
              it.coinId,
            ),
          )
        : undefined;
    const refInst =
      v !== "hyperliquid" && v !== "solana"
        ? refInstMap[`${v}:${item.symbol.toUpperCase()}`]
        : undefined;
    const solMeta = v === "solana" ? solMetaMap[item.symbol] : undefined;
    const live =
      livePriceStore.getEntry(item.venue, item.symbol, {
        coinId: hlMatch?.coinId,
        network: v === "hyperliquid" ? hlNetwork : undefined,
      }) ??
      (v === "hyperliquid" && hlNetwork === "testnet"
        ? livePriceStore.getEntry(item.venue, item.symbol, {
            coinId: hlMatch?.coinId,
            network: "mainnet",
          })
        : undefined);
    const price =
      live?.price ??
      (v === "solana"
        ? solMeta?.priceUsd
        : (hlMatch?.markPrice ?? refInst?.markPrice)) ??
      0;
    const pct =
      live?.change24hPct ??
      (v === "solana"
        ? solMeta?.change24hPct
        : (hlMatch?.change24hPct ?? refInst?.change24hPct)) ??
      Number.NEGATIVE_INFINITY;
    const vol =
      live?.volume24hUsd ?? hlMatch?.volume24hUsd ?? refInst?.volume24hUsd ?? 0;
    const prevDay =
      live?.prevDayPrice ??
      hlMatch?.prevDayPrice ??
      refInst?.prevDayPrice ??
      (price > 0 && Number.isFinite(pct) && pct > -99.9
        ? price / (1 + pct / 100)
        : 0);
    const delta =
      price > 0 && prevDay > 0 ? price - prevDay : Number.NEGATIVE_INFINITY;
    return {
      label: displayWatchlistSymbol(item, solMeta).toLowerCase(),
      price,
      mid: colMode === "vol" ? vol : delta,
      pct,
    };
  }

  const groupedSections = useMemo(() => {
    const q = filterQuery.trim();
    const map = new Map<string, WatchlistItem[]>();
    for (const sec of orderedSections) {
      map.set(sec.toLowerCase(), []);
    }
    for (const it of visibleItems) {
      const sec = inferWatchlistSection(it.venue, it.symbol, it.section);
      const key = sec.toLowerCase();
      if (!map.has(key)) map.set(key, []);
      map.get(key)!.push(it);
    }
    return orderedSections
      .map((name) => {
        const items = [...(map.get(name.toLowerCase()) ?? [])];
        if (sortCol !== "none") {
          const mul = sortDir === "asc" ? 1 : -1;
          items.sort((a, b) => {
            const ma = resolveSortMetric(a);
            const mb = resolveSortMetric(b);
            if (sortCol === "symbol")
              return ma.label.localeCompare(mb.label) * mul;
            const va =
              sortCol === "last"
                ? ma.price
                : sortCol === "mid"
                  ? ma.mid
                  : ma.pct;
            const vb =
              sortCol === "last"
                ? mb.price
                : sortCol === "mid"
                  ? mb.mid
                  : mb.pct;
            return (va - vb) * mul;
          });
        }
        return { name, items };
      })
      .filter(
        (grp) =>
          grp.items.length > 0 ||
          (!q &&
            venueFilter === "all" &&
            (current.sections ?? []).includes(grp.name)),
      );
  }, [
    colMode,
    current.sections,
    filterQuery,
    hlInstruments,
    hlNetwork,
    orderedSections,
    refInstMap,
    solMetaMap,
    sortCol,
    sortDir,
    venueFilter,
    visibleItems,
  ]);

  async function persistWatchlist(next: Watchlist) {
    setSaving(true);
    setError("");
    try {
      const saved = await saveWatchlist(core, next);
      setLists([saved, ...lists.slice(1)]);
      invalidateUnifiedWatchlists();
      window.dispatchEvent(new Event("fased:watchlists-updated"));
      return true;
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Save failed"));
      return false;
    } finally {
      setSaving(false);
    }
  }

  async function saveQuickItem(
    targetVenue: Venue,
    rawSym: string,
    label?: string,
  ) {
    if (!rawSym.trim() || saving) return;
    let sym = rawSym.trim();
    if (targetVenue === "solana") {
      sym = rawSym.trim();
    } else if (targetVenue === "hyperliquid") {
      const matched = hlInstruments.find(
        (it) =>
          it.symbol.toLowerCase() === sym.toLowerCase() ||
          (it.coinId && it.coinId.toLowerCase() === sym.toLowerCase()) ||
          it.symbol.toLowerCase() === `xyz:${sym.toLowerCase()}`,
      );
      sym = matched
        ? matched.symbol
        : sym.includes(":")
          ? sym
          : /^k[A-Za-z0-9]+$/.test(sym)
            ? `k${sym.slice(1).toUpperCase()}`
            : sym.toUpperCase();
    } else if (targetVenue !== "yahoo") {
      sym = sym.toUpperCase();
    }
    const targetSection =
      itemSection.trim() || inferWatchlistSection(targetVenue, sym);
    const nextSections = orderedSections.some(
      (s) => s.toLowerCase() === targetSection.toLowerCase(),
    )
      ? orderedSections
      : [...orderedSections, targetSection];
    const ok = await persistWatchlist({
      ...current,
      sections: nextSections,
      items: [
        ...current.items.filter(
          (x) =>
            !(
              x.venue === targetVenue &&
              (targetVenue === "solana"
                ? x.symbol === sym
                : x.symbol.toLowerCase() === sym.toLowerCase())
            ),
        ),
        {
          venue: targetVenue,
          symbol: sym,
          label: (label ?? itemLabel).trim() || undefined,
          interval,
          style: "standard",
          section: targetSection,
        },
      ],
    });
    if (ok) {
      setSymbol("");
      setItemLabel("");
      setAddModalOpen(false);
    }
  }

  async function addItem(e: React.FormEvent) {
    e.preventDefault();
    const rawSym = symbol.trim();
    if (!rawSym || saving) return;
    const effectiveVenue: Venue =
      modalVenueFilter !== "all"
        ? modalVenueFilter
        : BASE58_MINT_RE.test(rawSym)
          ? "solana"
          : venue;
    await saveQuickItem(effectiveVenue, rawSym);
  }

  async function removeItem(item: WatchlistItem) {
    if (saving) return;
    await persistWatchlist({
      ...current,
      sections: orderedSections,
      items: current.items.filter(
        (x) => !(x.venue === item.venue && x.symbol === item.symbol),
      ),
    });
  }

  async function moveItemWithinSection(
    sectionName: string,
    item: WatchlistItem,
    direction: -1 | 1,
  ) {
    if (saving) return;
    const secLow = sectionName.toLowerCase();
    const indices: number[] = [];
    current.items.forEach((it, idx) => {
      if (
        inferWatchlistSection(it.venue, it.symbol, it.section).toLowerCase() ===
        secLow
      ) {
        indices.push(idx);
      }
    });
    const posInSec = indices.findIndex(
      (idx) =>
        current.items[idx].venue === item.venue &&
        current.items[idx].symbol === item.symbol,
    );
    const swapPos = posInSec + direction;
    if (posInSec < 0 || swapPos < 0 || swapPos >= indices.length) return;
    const nextItems = [...current.items];
    const iA = indices[posInSec];
    const iB = indices[swapPos];
    [nextItems[iA], nextItems[iB]] = [nextItems[iB], nextItems[iA]];
    await persistWatchlist({
      ...current,
      sections: orderedSections,
      items: nextItems,
    });
  }

  async function handleAddSection(e: React.FormEvent) {
    e.preventDefault();
    const sec = newSectionName.trim();
    if (!sec || saving) return;
    if (orderedSections.some((s) => s.toLowerCase() === sec.toLowerCase())) {
      setSectionModalOpen(false);
      setNewSectionName("");
      return;
    }
    const ok = await persistWatchlist({
      ...current,
      sections: [...orderedSections, sec],
      items: current.items,
    });
    if (ok) {
      setNewSectionName("");
      setSectionModalOpen(false);
    }
  }

  async function handleRenameSection(oldName: string) {
    const nextName = renameDraft.trim();
    setRenamingSection(null);
    if (!nextName || nextName === oldName || saving) return;
    const nextSections = orderedSections.map((s) =>
      s.toLowerCase() === oldName.toLowerCase() ? nextName : s,
    );
    const nextItems = current.items.map((it) => {
      const sec = inferWatchlistSection(it.venue, it.symbol, it.section);
      return sec.toLowerCase() === oldName.toLowerCase()
        ? { ...it, section: nextName }
        : it;
    });
    await persistWatchlist({
      ...current,
      sections: nextSections,
      items: nextItems,
    });
  }

  async function handleDeleteSection(secName: string) {
    if (saving) return;
    const low = secName.toLowerCase();
    const nextSections = orderedSections.filter((s) => s.toLowerCase() !== low);
    const nextItems = current.items.filter(
      (it) =>
        inferWatchlistSection(it.venue, it.symbol, it.section).toLowerCase() !==
        low,
    );
    await persistWatchlist({
      ...current,
      sections: nextSections,
      items: nextItems,
    });
  }

  async function handleResetDefaults() {
    if (saving) return;
    await persistWatchlist({
      ...current,
      sections: [...DEFAULT_WATCHLIST_SECTIONS],
      items: DEFAULT_WATCHLIST_ITEMS.map((x) => ({ ...x })),
    });
  }

  async function importCsvFeed(e: React.FormEvent) {
    e.preventDefault();
    const sym = csvSymbol.trim().toUpperCase();
    const raw = csvText.trim();
    if (!sym || !raw || saving) return;
    setSaving(true);
    setCsvStatus("");
    try {
      const summary = await ingestCustomCandles(core, {
        symbol: sym,
        interval: csvInterval,
        format: "csv",
        csv: raw,
      });
      const feeds = await fetchCustomFeeds(core);
      setCustomFeeds(feeds);
      setCsvText("");
      setCsvStatus(`${summary.symbol} (${summary.barCount})`);
      setCsvModalOpen(false);
      onSelectItem({
        venue: "custom",
        symbol: summary.symbol,
        interval: summary.interval,
        style: "standard",
      });
    } catch (err) {
      setCsvStatus(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setSaving(false);
    }
  }

  return (
    <aside className="trd-watchlist" aria-label={t("Watchlist")}>
      <div className="trd-pane-head">
        <div className="trd-pane-title-row">
          <h2>{t("Watchlist")}</h2>
          <span className="f-tab-count mono">{current.items.length}</span>
        </div>
        <div className="trd-pane-actions">
          <button
            type="button"
            className="icon-button"
            data-testid="watchlist-add-btn"
            aria-label={t("Add to watchlist")}
            title={t("Add to watchlist")}
            onClick={() => {
              setItemSection(orderedSections[0] || "Crypto");
              setAddModalOpen(true);
            }}
          >
            <Plus size={14} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="icon-button"
            data-testid="watchlist-add-section-btn"
            aria-label={t("Add category")}
            title={t("Add category")}
            onClick={() => {
              setNewSectionName("");
              setSectionModalOpen(true);
            }}
          >
            <FolderPlus size={14} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="icon-button"
            data-testid="watchlist-reset-btn"
            aria-label={t("Reset default watchlist")}
            title={t("Reset default watchlist")}
            disabled={saving}
            onClick={() => void handleResetDefaults()}
          >
            <RotateCcw size={13} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="icon-button"
            aria-label={t("Import CSV")}
            title={t("Import CSV")}
            onClick={() => {
              setCsvStatus("");
              setCsvModalOpen(true);
            }}
          >
            <Database size={13} aria-hidden="true" />
          </button>
          {onCollapse && (
            <button
              type="button"
              className="icon-button"
              aria-label={t("Collapse panel")}
              title={t("Collapse panel")}
              onClick={onCollapse}
            >
              <PanelRightClose size={13} aria-hidden="true" />
            </button>
          )}
        </div>
      </div>

      <div className="trd-watchlist-filter">
        <input
          type="search"
          aria-label={t("Filter markets")}
          placeholder={t("Search")}
          value={filterQuery}
          onChange={(e) => setFilterQuery(e.target.value)}
        />
        <div className="trd-wl-filter-row">
          <select
            className="trd-wl-venue-select"
            data-testid="watchlist-venue-filter"
            aria-label={t("Filter by exchange")}
            value={venueFilter}
            onChange={(e) => setVenueFilter(e.target.value as "all" | Venue)}
          >
            <option value="all">
              {t("All exchanges")} ({current.items.length})
            </option>
            {filterVenueOptions.map((v) => {
              const cnt = venueItemCounts.get(v) ?? 0;
              return (
                <option key={v} value={v}>
                  {venueDisplayName(v)}
                  {cnt > 0 ? ` (${cnt})` : ""}
                </option>
              );
            })}
          </select>
        </div>
      </div>

      {error && (
        <div className="trd-banner-error" role="alert">
          {error}
        </div>
      )}

      <div className="trd-wl-col-head" data-testid="watchlist-table-head">
        <button
          type="button"
          className={`trd-wl-sort-btn ${sortCol === "symbol" ? "is-sorted" : ""}`}
          data-testid="watchlist-sort-symbol"
          onClick={() => toggleWlSort("symbol")}
        >
          <span>{t("Symbol")}</span>
          <ArrowUpDown size={9} aria-hidden="true" />
        </button>
        <button
          type="button"
          className={`trd-wl-sort-btn trd-wl-col-last ${sortCol === "last" ? "is-sorted" : ""}`}
          data-testid="watchlist-sort-last"
          onClick={() => toggleWlSort("last")}
        >
          <span>{t("Last")}</span>
          <ArrowUpDown size={9} aria-hidden="true" />
        </button>
        <span className="trd-wl-col-mid trd-wl-mid-head">
          <button
            type="button"
            className={`trd-wl-sort-btn ${sortCol === "mid" ? "is-sorted" : ""}`}
            data-testid="watchlist-sort-mid"
            onClick={() => toggleWlSort("mid")}
          >
            <span>{colMode === "vol" ? t("Vol") : t("Chg")}</span>
            <ArrowUpDown size={9} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="trd-wl-col-switch"
            data-testid="watchlist-col-toggle"
            aria-label={t("Toggle Chg or Volume column")}
            title={t("Toggle Chg or Volume column")}
            onClick={() => setColMode((m) => (m === "chg" ? "vol" : "chg"))}
          >
            ⇄
          </button>
        </span>
        <button
          type="button"
          className={`trd-wl-sort-btn trd-wl-col-pct ${sortCol === "pct" ? "is-sorted" : ""}`}
          data-testid="watchlist-sort-pct"
          onClick={() => toggleWlSort("pct")}
        >
          <span>{t("Chg%")}</span>
          <ArrowUpDown size={9} aria-hidden="true" />
        </button>
      </div>

      <div className="trd-wl-sections" data-testid="watchlist-sections">
        {groupedSections.map((group) => {
          const isCollapsed = Boolean(collapsedSections[group.name]);
          const slug = slugifySection(group.name);
          return (
            <div
              key={group.name}
              className="trd-wl-group"
              data-testid={`watchlist-section-${slug}`}
            >
              <div className="trd-wl-group-head">
                {renamingSection === group.name ? (
                  <form
                    className="trd-wl-rename-form"
                    onSubmit={(e) => {
                      e.preventDefault();
                      void handleRenameSection(group.name);
                    }}
                  >
                    <input
                      type="text"
                      aria-label={t("Category name")}
                      value={renameDraft}
                      maxLength={48}
                      autoFocus
                      onChange={(e) => setRenameDraft(e.target.value)}
                      onBlur={() => void handleRenameSection(group.name)}
                      onKeyDown={(e) => {
                        if (e.key === "Escape") setRenamingSection(null);
                      }}
                    />
                  </form>
                ) : (
                  <button
                    type="button"
                    className="trd-wl-sec-head"
                    aria-expanded={!isCollapsed}
                    onClick={() =>
                      setCollapsedSections((prev) => ({
                        ...prev,
                        [group.name]: !prev[group.name],
                      }))
                    }
                  >
                    {isCollapsed ? (
                      <ChevronRight size={12} aria-hidden="true" />
                    ) : (
                      <ChevronDown size={12} aria-hidden="true" />
                    )}
                    <span>{group.name}</span>
                    <span className="trd-wl-sec-count mono">
                      {group.items.length}
                    </span>
                  </button>
                )}
                <div className="trd-wl-sec-actions">
                  <button
                    type="button"
                    className="icon-button"
                    aria-label={`${t("Add to")} ${group.name}`}
                    title={`${t("Add to")} ${group.name}`}
                    onClick={() => {
                      setItemSection(group.name);
                      setAddModalOpen(true);
                    }}
                  >
                    <Plus size={11} aria-hidden="true" />
                  </button>
                  <button
                    type="button"
                    className="icon-button"
                    aria-label={`${t("Rename")} ${group.name}`}
                    title={`${t("Rename")} ${group.name}`}
                    onClick={() => {
                      setRenamingSection(group.name);
                      setRenameDraft(group.name);
                    }}
                  >
                    <Pencil size={11} aria-hidden="true" />
                  </button>
                  <button
                    type="button"
                    className="icon-button"
                    data-testid={`watchlist-del-section-${slug}`}
                    aria-label={`${t("Delete")} ${group.name}`}
                    title={`${t("Delete")} ${group.name}`}
                    disabled={saving}
                    onClick={() => void handleDeleteSection(group.name)}
                  >
                    <Trash2 size={11} aria-hidden="true" />
                  </button>
                </div>
              </div>

              {!isCollapsed && (
                <ul className="trd-watchlist-items trd-wl-table">
                  {group.items.map((item) => {
                    const isActive =
                      item.venue === activeVenue &&
                      matchInstrumentSymbol(
                        item.venue,
                        item.symbol,
                        activeSymbol,
                      );
                    const hlMatch =
                      item.venue === "hyperliquid"
                        ? hlInstruments.find((it) =>
                            matchInstrumentSymbol(
                              "hyperliquid",
                              it.symbol,
                              item.symbol,
                              it.coinId,
                            ),
                          )
                        : undefined;
                    const refInst =
                      item.venue !== "hyperliquid" && item.venue !== "solana"
                        ? refInstMap[
                            `${item.venue.trim().toLowerCase()}:${item.symbol.toUpperCase()}`
                          ]
                        : undefined;
                    const solMeta =
                      item.venue === "solana"
                        ? solMetaMap[item.symbol]
                        : undefined;
                    const displayLabel = displayWatchlistSymbol(item, solMeta);
                    const canReorder =
                      sortCol === "none" &&
                      !filterQuery.trim() &&
                      venueFilter === "all";
                    return (
                      <li
                        key={`${item.venue}:${item.symbol}`}
                        className={isActive ? "is-active" : ""}
                      >
                        <button
                          type="button"
                          className="trade-watchlist-pick trd-wl-row-grid"
                          data-symbol={item.symbol}
                          onClick={() => onSelectItem(item)}
                        >
                          <span className="trd-wl-col-sym">
                            {item.venue === "solana" &&
                            BASE58_MINT_RE.test(item.symbol) ? (
                              <TokenAvatar
                                mint={item.symbol}
                                symbol={displayLabel}
                                logoUri={solMeta?.logoUri}
                                size={20}
                              />
                            ) : (
                              <MarketAssetIcon
                                symbol={item.symbol}
                                venue={item.venue}
                                label={displayLabel}
                                size={18}
                              />
                            )}
                            <strong title={item.symbol}>{displayLabel}</strong>
                            {item.venue !== "hyperliquid" && (
                              <span className="trd-wl-venue-mini">
                                {item.venue === "solana"
                                  ? "SOL"
                                  : item.venue === "yahoo"
                                    ? "IDX"
                                    : item.venue === "lighter"
                                      ? "LTR"
                                      : venueDisplayName(item.venue).slice(
                                          0,
                                          3,
                                        )}
                              </span>
                            )}
                          </span>
                          <WatchlistRowMetrics
                            venue={item.venue}
                            symbol={item.symbol}
                            coinId={hlMatch?.coinId}
                            fallbackPrice={
                              item.venue === "solana"
                                ? solMeta?.priceUsd
                                : (hlMatch?.markPrice ?? refInst?.markPrice)
                            }
                            fallbackPrevDay={
                              hlMatch?.prevDayPrice ?? refInst?.prevDayPrice
                            }
                            fallbackChangePct={
                              item.venue === "solana"
                                ? solMeta?.change24hPct
                                : (hlMatch?.change24hPct ??
                                  refInst?.change24hPct)
                            }
                            fallbackVolumeUsd={
                              hlMatch?.volume24hUsd ?? refInst?.volume24hUsd
                            }
                            colMode={colMode}
                            hlNetwork={hlNetwork}
                          />
                        </button>
                        <span className="trd-wl-row-tools">
                          {canReorder && (
                            <>
                              <button
                                type="button"
                                className="icon-button trd-watch-move"
                                aria-label={`${t("Move up")} ${displayLabel}`}
                                title={t("Move up")}
                                disabled={saving}
                                onClick={() =>
                                  void moveItemWithinSection(
                                    group.name,
                                    item,
                                    -1,
                                  )
                                }
                              >
                                <ArrowUp size={10} aria-hidden="true" />
                              </button>
                              <button
                                type="button"
                                className="icon-button trd-watch-move"
                                aria-label={`${t("Move down")} ${displayLabel}`}
                                title={t("Move down")}
                                disabled={saving}
                                onClick={() =>
                                  void moveItemWithinSection(
                                    group.name,
                                    item,
                                    1,
                                  )
                                }
                              >
                                <ArrowDown size={10} aria-hidden="true" />
                              </button>
                            </>
                          )}
                          <button
                            type="button"
                            className="icon-button trd-watch-del"
                            aria-label={`${t("Remove")} ${displayLabel}`}
                            onClick={() => void removeItem(item)}
                          >
                            <X size={12} aria-hidden="true" />
                          </button>
                        </span>
                      </li>
                    );
                  })}
                  {group.items.length === 0 && (
                    <li className="trd-watch-empty">
                      <span className="subtle">{t("None")}</span>
                    </li>
                  )}
                </ul>
              )}
            </div>
          );
        })}
        {groupedSections.length === 0 && (
          <div className="trd-watch-empty">
            <span className="subtle">{t("None")}</span>
          </div>
        )}
      </div>

      {customFeeds.length > 0 && (
        <div className="trd-custom-feeds">
          <span className="wt-field-label">{t("Custom CSV")}</span>
          <ul className="trd-watchlist-items">
            {customFeeds.map((feed) => (
              <li key={`${feed.symbol}:${feed.interval}`}>
                <button
                  type="button"
                  className="trade-watchlist-pick"
                  onClick={() =>
                    onSelectItem({
                      venue: "custom",
                      symbol: feed.symbol,
                      interval: feed.interval,
                      style: "standard",
                    })
                  }
                >
                  <strong>{feed.symbol}</strong>
                  <span className="mono">
                    {feed.interval} · {feed.barCount}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}

      {addModalOpen && (
        <Dialog
          onClose={() => setAddModalOpen(false)}
          title={t("Add to watchlist")}
        >
          <form
            className="trd-modal-form trd-wl-add-modal"
            data-testid="watchlist-add-dialog"
            onSubmit={(e) => void addItem(e)}
          >
            <div className="trd-modal-field-row">
              <label className="trd-modal-field">
                <span className="wt-field-label">{t("Exchange")}</span>
                <select
                  aria-label={t("Watchlist venue")}
                  data-testid="watchlist-add-venue"
                  value={modalVenueFilter}
                  onChange={(e) => {
                    const next = e.target.value as "all" | Venue;
                    setModalVenueFilter(next);
                    if (next !== "all") setVenue(next);
                  }}
                >
                  <option value="all">{t("All exchanges")}</option>
                  {allVenueOptions.map((v) => (
                    <option key={v} value={v}>
                      {venueDisplayName(v)}
                    </option>
                  ))}
                </select>
              </label>
              <label className="trd-modal-field">
                <span className="wt-field-label">{t("Category")}</span>
                <select
                  aria-label={t("Category")}
                  value={itemSection}
                  onChange={(e) => setItemSection(e.target.value)}
                >
                  {orderedSections.map((sec) => (
                    <option key={sec} value={sec}>
                      {sec}
                    </option>
                  ))}
                </select>
              </label>
            </div>

            <label className="trd-modal-field">
              <span className="wt-field-label">{t("Ticker or mint")}</span>
              <input
                type="text"
                data-testid="watchlist-add-symbol-input"
                aria-label={t("Add ticker")}
                placeholder={
                  modalVenueFilter === "solana"
                    ? t("Paste Solana mint address")
                    : t("Search BTC, NVDA, SOLUSDT, EURUSD, or paste mint")
                }
                value={symbol}
                onChange={(e) => setSymbol(e.target.value)}
                autoFocus
              />
            </label>

            {(modalSuggestions.length > 0 || modalSolBusy) && (
              <div
                className="trd-wl-add-results"
                data-testid="watchlist-add-results"
                role="listbox"
                aria-label={t("Matching tickers")}
              >
                {modalSolBusy && (
                  <div className="trd-wl-add-hint subtle">
                    {t("Resolving Solana token...")}
                  </div>
                )}
                {modalSuggestions.map((m) => (
                  <button
                    key={`${m.venue}:${m.symbol}`}
                    type="button"
                    className="trd-wl-add-result-row"
                    disabled={saving}
                    onClick={() =>
                      void saveQuickItem(
                        m.venue,
                        m.symbol,
                        m.venue === "solana" ? m.display : undefined,
                      )
                    }
                  >
                    <span className="trd-wl-add-res-id">
                      {m.venue === "solana" && BASE58_MINT_RE.test(m.symbol) ? (
                        <TokenAvatar
                          mint={m.symbol}
                          symbol={m.display}
                          logoUri={m.logoUri}
                          size={20}
                        />
                      ) : (
                        <MarketAssetIcon
                          symbol={m.symbol}
                          venue={m.venue}
                          label={m.display}
                          size={18}
                        />
                      )}
                      <strong>{m.display}</strong>
                      <span className="trd-wl-venue-mini">
                        {venueDisplayName(m.venue)}
                      </span>
                    </span>
                    <span className="trd-wl-add-res-meta mono">
                      {m.price && m.price > 0
                        ? m.venue === "solana"
                          ? formatSubscriptUsdPrice(m.price)
                          : formatMarketPrice(m.price)
                        : ""}
                      <Plus size={12} aria-hidden="true" />
                    </span>
                  </button>
                ))}
              </div>
            )}

            <div className="trd-modal-field-row">
              <label className="trd-modal-field">
                <span className="wt-field-label">{t("Label")}</span>
                <input
                  type="text"
                  aria-label={t("Label")}
                  placeholder={t("Optional")}
                  value={itemLabel}
                  onChange={(e) => setItemLabel(e.target.value)}
                />
              </label>
              <label className="trd-modal-field">
                <span className="wt-field-label">{t("Interval")}</span>
                <select
                  aria-label={t("Interval")}
                  value={interval}
                  onChange={(e) => setInterval(e.target.value as Interval)}
                >
                  {CHART_INTERVALS.map((iv) => (
                    <option key={iv} value={iv}>
                      {iv}
                    </option>
                  ))}
                </select>
              </label>
            </div>

            <div className="trd-modal-actions">
              <button
                type="button"
                className="secondary"
                onClick={() => setAddModalOpen(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="submit"
                className="primary"
                data-testid="watchlist-add-submit"
                disabled={saving || !symbol.trim()}
              >
                {t("Add")}
              </button>
            </div>
          </form>
        </Dialog>
      )}

      {sectionModalOpen && (
        <Dialog
          onClose={() => setSectionModalOpen(false)}
          title={t("Add category")}
        >
          <form
            className="trd-modal-form"
            onSubmit={(e) => void handleAddSection(e)}
          >
            <label className="trd-modal-field">
              <span className="wt-field-label">{t("Category name")}</span>
              <input
                type="text"
                aria-label={t("Category name")}
                placeholder="Indices, Stocks, Commodities, Forex..."
                maxLength={48}
                value={newSectionName}
                onChange={(e) => setNewSectionName(e.target.value)}
                autoFocus
              />
            </label>
            <div className="trd-modal-actions">
              <button
                type="button"
                className="secondary"
                onClick={() => setSectionModalOpen(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="submit"
                className="primary"
                disabled={saving || !newSectionName.trim()}
              >
                {t("Add")}
              </button>
            </div>
          </form>
        </Dialog>
      )}

      {csvModalOpen && (
        <Dialog onClose={() => setCsvModalOpen(false)} title={t("Import CSV")}>
          <form
            className="trd-modal-form"
            onSubmit={(e) => void importCsvFeed(e)}
          >
            <div className="trd-modal-field-row">
              <label className="trd-modal-field">
                <span className="wt-field-label">{t("Symbol")}</span>
                <input
                  type="text"
                  aria-label={t("Custom symbol")}
                  value={csvSymbol}
                  onChange={(e) => setCsvSymbol(e.target.value)}
                />
              </label>
              <label className="trd-modal-field">
                <span className="wt-field-label">{t("Interval")}</span>
                <select
                  aria-label={t("Interval")}
                  value={csvInterval}
                  onChange={(e) => setCsvInterval(e.target.value)}
                >
                  {CHART_INTERVALS.map((iv) => (
                    <option key={iv} value={iv}>
                      {iv}
                    </option>
                  ))}
                </select>
              </label>
            </div>
            <label className="trd-modal-field">
              <span className="wt-field-label">OHLCV CSV</span>
              <textarea
                aria-label={t("OHLCV CSV rows")}
                rows={5}
                placeholder={
                  "time,open,high,low,close,volume\n1710000000,100,105,99,104,250"
                }
                value={csvText}
                onChange={(e) => setCsvText(e.target.value)}
              />
            </label>
            {csvStatus && <div className="subtle mono">{csvStatus}</div>}
            <div className="trd-modal-actions">
              <button
                type="button"
                className="secondary"
                onClick={() => setCsvModalOpen(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="submit"
                className="primary"
                disabled={saving || !csvText.trim()}
              >
                {t("Import")}
              </button>
            </div>
          </form>
        </Dialog>
      )}
    </aside>
  );
}
