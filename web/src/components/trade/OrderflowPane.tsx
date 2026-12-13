import { memo, useEffect, useMemo, useRef, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { ChevronDown, ExternalLink, RefreshCw } from "../../icons";
import type { CrosshairBus, FasedStreamClient } from "../../stream-store";
import {
  baseAssetFromSymbol,
  DOM_SUPPORTED_VENUES,
  effectiveHyperliquidStreamVenue,
  fetchCrossExchangeComposite,
  fetchLiquidations,
  fetchOptionsGEX,
  fetchOrderBook,
  fetchSolanaPools,
  fetchTrades,
  formatCompactVolume,
  formatMarketPrice,
  SOL_NATIVE_MINT,
  TAPE_SUPPORTED_VENUES,
  type CompositeSnapshot,
  type Instrument,
  type Interval,
  type LiquidationEvent,
  type OptionsGEXSnapshot,
  type OrderBookLevel,
  type OrderBookSnapshot,
  type OrderflowTab,
  type SolanaPoolInfo,
  type TradeTick,
} from "../../market-data";
import type { TradeOrderPlan, TradePaperPosition } from "../../trade-engine";
import type {
  SolanaTokenMeta,
  SolanaTokenSecurityAudit,
  VenueOpenOrder,
  VenuePosition,
} from "../../wallets";
import { livePriceStore, useLivePrice } from "../../live-price-store";
import { CompositeTabView, OptionsGexTabView } from "./OrderflowAnalyticsTabs";
import { SolanaTokenAuditPanel } from "./SolanaTokenAuditPanel";
import {
  collectOrderbookOwnItems,
  matchOrderbookRowOwnOrders,
  type OrderbookRowOwnMatch,
} from "./trader-edge-helpers";

export type LockedOrderflowView = "dom" | "tape" | "composite" | "options";

function formatAgeSec(unixSec: number, nowSec: number): string {
  const sec = Math.max(0, Math.floor(nowSec - unixSec));
  if (sec < 1) return "<1s";
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m`;
  return `${Math.floor(min / 60)}h`;
}

function shortVenueTag(venue?: string): string {
  const v = (venue ?? "").trim().toLowerCase();
  if (v === "okx") return "OKX";
  if (v === "gate") return "GATE";
  if (v === "lighter" || v === "lighter_testnet") return "LTR";
  if (v === "binance") return "BIN";
  if (v === "bybit") return "BYB";
  if (v === "hyperliquid" || v === "hyperliquid_testnet") return "HL";
  if (v === "kraken") return "KRK";
  if (v === "deribit") return "DBT";
  return v ? v.slice(0, 3).toUpperCase() : "";
}

function tapeSizeTier(
  usd: number,
  kind: "trade" | "liq",
): "sm" | "md" | "lg" | "whale" {
  if (kind === "liq") return usd >= 25_000 ? "whale" : "lg";
  if (usd >= 50_000) return "whale";
  if (usd >= 10_000) return "lg";
  if (usd >= 1_000) return "md";
  return "sm";
}

function groupOrderBookLevels(
  levels: readonly OrderBookLevel[],
  side: "bid" | "ask",
  step: number,
  groupMult: number,
  maxRows: number,
): OrderBookLevel[] {
  if (levels.length === 0) return [];
  if (groupMult <= 1 || !Number.isFinite(step) || step <= 0) {
    let cum = 0;
    return levels.slice(0, maxRows).map((lv) => {
      cum += lv.size;
      return { price: lv.price, size: lv.size, total: cum };
    });
  }
  const bucketSize = step * groupMult;
  const buckets = new Map<number, number>();
  for (const lv of levels) {
    if (!(lv.price > 0) || !(lv.size > 0)) continue;
    const rawIdx = lv.price / bucketSize;
    const bucketPx =
      (side === "bid" ? Math.floor(rawIdx) : Math.ceil(rawIdx)) * bucketSize;
    const key = Number(bucketPx.toPrecision(10));
    buckets.set(key, (buckets.get(key) ?? 0) + lv.size);
  }
  const sorted = Array.from(buckets.entries())
    .sort((a, b) => (side === "bid" ? b[0] - a[0] : a[0] - b[0]))
    .slice(0, maxRows);
  let cum = 0;
  return sorted.map(([price, size]) => {
    cum += size;
    return { price, size, total: cum };
  });
}

const TAPE_MIN_USD_PRESETS = [
  { value: 0, label: "$0" },
  { value: 1000, label: "$1k" },
  { value: 10000, label: "$10k" },
  { value: 50000, label: "$50k" },
] as const;

const SOLANA_SWAP_MIN_USD_PRESETS = [
  { value: 0, label: "$0" },
  { value: 100, label: "$100" },
  { value: 1000, label: "$1k" },
  { value: 10000, label: "$10k" },
] as const;

const DOM_GROUP_PRESETS = [1, 2, 5, 10] as const;

export const OrderflowPane = memo(function OrderflowPane({
  venue,
  hlNetwork = "mainnet",
  symbol,
  tab,
  lockedView,
  activeInstrument = null,
  activeSolanaMeta = null,
  activeSolanaAudit = null,
  solanaAuditBusy = false,
  onRefreshSolanaAudit,
  activePool = "",
  solanaCluster,
  onSelectPool,
  deribitEnabled = true,
  onEnableDeribit,
  streamClient,
  paperPositions = [],
  venuePositions = [],
  venueOrders = [],
  tradePlans = [],
  pendingCancelIds,
  onChangeTab,
  onPickPrice,
  onCancelVenueOrder,
  onCancelTradePlan,
}: {
  venue: string;
  hlNetwork?: "mainnet" | "testnet";
  symbol: string;
  interval: Interval;
  tab: OrderflowTab;
  lockedView?: LockedOrderflowView;
  activeInstrument?: Instrument | null;
  activeSolanaMeta?: SolanaTokenMeta | null;
  activeSolanaAudit?: SolanaTokenSecurityAudit | null;
  solanaAuditBusy?: boolean;
  onRefreshSolanaAudit?: () => Promise<void> | void;
  activePool?: string;
  solanaCluster?: string;
  onSelectPool?: (poolAddress: string) => void;
  deribitEnabled?: boolean;
  onEnableDeribit?: () => void;
  syncedTime?: number | null;
  streamClient?: FasedStreamClient;
  crosshairBus?: CrosshairBus;
  syncCrosshair?: boolean;
  paperPositions?: TradePaperPosition[];
  venuePositions?: VenuePosition[];
  venueOrders?: VenueOpenOrder[];
  tradePlans?: TradeOrderPlan[];
  pendingCancelIds?: ReadonlySet<string>;
  onChangeTab: (tab: OrderflowTab) => void;
  onPickPrice?: (price: number, side: "buy" | "sell") => void;
  onCancelVenueOrder?: (orderId: string, symbol: string) => void;
  onCancelTradePlan?: (planId: string) => void;
  onSelectSymbol?: (venue: string, symbol: string) => void;
}) {
  const { t } = useUI();
  const core = useCore();
  const venueNorm = venue.trim().toLowerCase();
  const isSolana = venueNorm === "solana";
  const isNativeSol = isSolana && symbol.trim() === SOL_NATIVE_MINT;
  const isNetworkedVenue =
    venueNorm === "hyperliquid" || venueNorm === "lighter";
  const liveQuote = useLivePrice(venue, symbol, {
    network: isNetworkedVenue ? hlNetwork : undefined,
  });
  const [book, setBook] = useState<OrderBookSnapshot | null>(null);
  const [midTickDir, setMidTickDir] = useState<"up" | "down">("up");
  const prevMidRef = useRef<number>(0);
  const [domDepthMode, setDomDepthMode] = useState<"size" | "cum">("size");
  const [domUnitMode, setDomUnitMode] = useState<"base" | "usd">("base");
  const [domGroupMult, setDomGroupMult] = useState<number>(1);
  const domWrapRef = useRef<HTMLDivElement | null>(null);
  const asksSideRef = useRef<HTMLDivElement | null>(null);
  const asksAnchoredKeyRef = useRef<string>("");
  const [domRowsPerSide, setDomRowsPerSide] = useState<number>(
    lockedView ? 10 : 14,
  );
  const [tapeFilter, setTapeFilter] = useState<"all" | "trades" | "liqs">(
    "all",
  );
  const [swapSideFilter, setSwapSideFilter] = useState<"all" | "buy" | "sell">(
    "all",
  );
  const [tapeMinUsd, setTapeMinUsd] = useState<number>(0);
  const [tapeNowSec, setTapeNowSec] = useState<number>(() =>
    Math.floor(Date.now() / 1000),
  );
  const [trades, setTrades] = useState<TradeTick[]>([]);
  const [liquidations, setLiquidations] = useState<LiquidationEvent[]>([]);
  const [solanaPools, setSolanaPools] = useState<SolanaPoolInfo[]>([]);
  const [composite, setComposite] = useState<CompositeSnapshot | null>(null);
  const [liveLiqsDelta, setLiveLiqsDelta] = useState<{
    longUsd: number;
    shortUsd: number;
  }>({ longUsd: 0, shortUsd: 0 });
  const [optionsGex, setOptionsGex] = useState<OptionsGEXSnapshot | null>(null);
  const [optionsExpiry, setOptionsExpiry] = useState("all");
  const [paneError, setPaneError] = useState("");
  const [paneLoading, setPaneLoading] = useState(false);
  const [reloadNonce, setReloadNonce] = useState(0);

  const domSupported = !isSolana && DOM_SUPPORTED_VENUES.has(venue);
  const tapeSupported = isSolana || TAPE_SUPPORTED_VENUES.has(venue);
  const baseAsset = useMemo(
    () => (isNativeSol ? "SOL" : baseAssetFromSymbol(symbol)),
    [isNativeSol, symbol],
  );

  const tabs: { id: LockedOrderflowView; label: string }[] = isSolana
    ? [
        { id: "dom", label: t("Audit") },
        { id: "tape", label: t("Swaps") },
        { id: "composite", label: t("Pools") },
        ...(isNativeSol
          ? [{ id: "options" as const, label: t("Options") }]
          : []),
      ]
    : [
        { id: "dom", label: t("Book") },
        { id: "tape", label: t("Tape") },
        { id: "composite", label: t("Market") },
        { id: "options", label: t("Options") },
      ];
  const rawTab: LockedOrderflowView = lockedView
    ? lockedView
    : tab === "dom" ||
        tab === "tape" ||
        tab === "composite" ||
        tab === "options"
      ? tab
      : "dom";
  const effectiveTab: LockedOrderflowView =
    !lockedView && isSolana && !isNativeSol && rawTab === "options"
      ? "dom"
      : rawTab;

  const paneRootRef = useRef<HTMLElement | null>(null);
  const filterMenuRef = useRef<HTMLDivElement | null>(null);
  const [narrowToolbar, setNarrowToolbar] = useState(false);
  const [filterMenuOpen, setFilterMenuOpen] = useState(false);

  useEffect(() => {
    const el = paneRootRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const sync = (w: number) => {
      const next = w > 0 && w < 235;
      setNarrowToolbar((prev) => (prev === next ? prev : next));
      if (!next) setFilterMenuOpen(false);
    };
    sync(el.getBoundingClientRect().width);
    const ro = new ResizeObserver((entries) => {
      sync(entries[0]?.contentRect.width ?? 0);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  useEffect(() => {
    if (!filterMenuOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (
        filterMenuRef.current &&
        !filterMenuRef.current.contains(e.target as Node)
      ) {
        setFilterMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setFilterMenuOpen(false);
    };
    window.addEventListener("mousedown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("mousedown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [filterMenuOpen]);

  useEffect(() => {
    const px =
      book && book.midPrice > 0 ? book.midPrice : (liveQuote?.price ?? 0);
    if (!(px > 0)) return;
    if (prevMidRef.current > 0 && px !== prevMidRef.current) {
      setMidTickDir(px > prevMidRef.current ? "up" : "down");
    }
    prevMidRef.current = px;
  }, [book?.midPrice, liveQuote?.price]);

  useEffect(() => {
    if (effectiveTab !== "tape") return;
    setTapeNowSec(Math.floor(Date.now() / 1000));
    const timer = window.setInterval(() => {
      setTapeNowSec(Math.floor(Date.now() / 1000));
    }, 2000);
    return () => window.clearInterval(timer);
  }, [effectiveTab]);

  useEffect(() => {
    if (effectiveTab !== "dom") return;
    const el = domWrapRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const updateRows = (height: number) => {
      if (!(height > 0)) return;
      // Reserve slim toolbar (~28px) + borderless center mid-band (~46px) + bottom breathing room; each ask+bid pair is ~42px (21px/row).
      const next = Math.max(5, Math.min(20, Math.floor((height - 78) / 42)));
      setDomRowsPerSide((prev) => (prev === next ? prev : next));
    };
    updateRows(el.clientHeight);
    const ro = new ResizeObserver((entries) => {
      const h = entries[0]?.contentRect?.height ?? el.clientHeight;
      updateRows(h);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [effectiveTab, domSupported]);

  useEffect(() => {
    if (core.mode !== "ready") return;
    const controller = new AbortController();
    let mounted = true;
    const isHlVenue =
      venue.trim().toLowerCase() === "hyperliquid" ||
      venue.trim().toLowerCase() === "lighter";
    setPaneError("");
    setPaneLoading(true);

    if (effectiveTab === "dom") {
      if (isSolana || !domSupported) {
        setBook(null);
        setPaneLoading(false);
      } else {
        fetchOrderBook(core, venue, symbol, 25, controller.signal, {
          network: isHlVenue ? hlNetwork : undefined,
          force: reloadNonce > 0,
        })
          .then((res) => {
            if (mounted) {
              setBook(res);
              if (res.midPrice > 0) {
                livePriceStore.updatePrice(venue, symbol, res.midPrice, {
                  network: isHlVenue ? hlNetwork : undefined,
                  source: "book",
                });
              }
              setPaneLoading(false);
            }
          })
          .catch((err) => {
            if (!mounted || controller.signal.aborted) return;
            setPaneError(err instanceof Error ? err.message : t("Error"));
            setPaneLoading(false);
          });
      }
    } else if (effectiveTab === "tape") {
      if (isSolana) {
        setLiquidations([]);
        const fetchSwaps = (force: boolean, preserveOnEmpty: boolean) =>
          fetchTrades(core, "solana", symbol, 80, controller.signal, {
            pool: activePool || undefined,
            force,
          })
            .then((rows) => {
              if (!mounted) return;
              if (rows.length > 0 || !preserveOnEmpty) {
                setTrades(rows);
              }
              const lastTr = rows[0];
              if (lastTr && lastTr.price > 0) {
                livePriceStore.updatePrice("solana", symbol, lastTr.price, {
                  source: "trade",
                });
              }
              setPaneLoading(false);
            })
            .catch((err) => {
              if (!mounted || controller.signal.aborted) return;
              setPaneError(err instanceof Error ? err.message : t("Error"));
              setPaneLoading(false);
            });
        void fetchSwaps(reloadNonce > 0, false);
        const pollId = window.setInterval(() => {
          if (typeof document !== "undefined" && document.hidden) return;
          void fetchSwaps(true, true);
        }, 18_000);
        return () => {
          mounted = false;
          window.clearInterval(pollId);
          controller.abort();
        };
      }
      void Promise.allSettled([
        tapeSupported
          ? fetchTrades(core, venue, symbol, 80, controller.signal, {
              network: isHlVenue ? hlNetwork : undefined,
              force: reloadNonce > 0,
            })
          : Promise.resolve([]),
        fetchLiquidations(core, baseAsset, "", 60, controller.signal),
      ])
        .then(([trRes, liqRes]) => {
          if (!mounted) return;
          if (trRes.status === "fulfilled") {
            setTrades(trRes.value);
            const lastTr = trRes.value[trRes.value.length - 1];
            if (lastTr && lastTr.price > 0) {
              livePriceStore.updatePrice(venue, symbol, lastTr.price, {
                network: isHlVenue ? hlNetwork : undefined,
                source: "trade",
              });
            }
          }
          if (liqRes.status === "fulfilled") setLiquidations(liqRes.value);
          setPaneLoading(false);
        })
        .catch(() => {
          if (mounted) setPaneLoading(false);
        });
    } else if (effectiveTab === "composite") {
      if (isSolana) {
        setComposite(null);
        setLiveLiqsDelta({ longUsd: 0, shortUsd: 0 });
        fetchSolanaPools(core, symbol, controller.signal, {
          force: reloadNonce > 0,
        })
          .then((pools) => {
            if (!mounted) return;
            setSolanaPools(pools);
            setPaneLoading(false);
          })
          .catch((err) => {
            if (!mounted || controller.signal.aborted) return;
            setPaneError(err instanceof Error ? err.message : t("Error"));
            setPaneLoading(false);
          });
      } else {
        setLiveLiqsDelta({ longUsd: 0, shortUsd: 0 });
        fetchCrossExchangeComposite(core, baseAsset, 3600, controller.signal)
          .then((snap) => {
            if (mounted) {
              setComposite(snap);
              setLiveLiqsDelta({ longUsd: 0, shortUsd: 0 });
              setPaneLoading(false);
            }
          })
          .catch((err) => {
            if (!mounted || controller.signal.aborted) return;
            setPaneError(err instanceof Error ? err.message : t("Error"));
            setPaneLoading(false);
          });
      }
    } else if (effectiveTab === "options") {
      if (!deribitEnabled || (isSolana && !isNativeSol)) {
        setOptionsGex(null);
        setPaneLoading(false);
      } else {
        fetchOptionsGEX(
          core,
          isNativeSol ? "SOL" : baseAsset,
          optionsExpiry,
          controller.signal,
        )
          .then((snap) => {
            if (mounted) {
              setOptionsGex(snap);
              setPaneLoading(false);
            }
          })
          .catch((err) => {
            if (!mounted || controller.signal.aborted) return;
            setPaneError(err instanceof Error ? err.message : t("Error"));
            setPaneLoading(false);
          });
      }
    } else {
      setPaneLoading(false);
    }

    return () => {
      mounted = false;
      controller.abort();
    };
  }, [
    core.mode,
    core.request,
    effectiveTab,
    venue,
    isSolana,
    isNativeSol,
    activePool,
    hlNetwork,
    symbol,
    baseAsset,
    optionsExpiry,
    domSupported,
    tapeSupported,
    deribitEnabled,
    reloadNonce,
    t,
  ]);

  useEffect(() => {
    if (!streamClient || core.mode !== "ready" || isSolana) return;
    const streamVenue = effectiveHyperliquidStreamVenue(venue, hlNetwork);
    if (effectiveTab === "dom" && domSupported) {
      return streamClient.subscribe(
        `orderbook:${streamVenue}:${symbol}`,
        (msg) => {
          const snap = msg.payload as OrderBookSnapshot | undefined;
          if (!snap || !Array.isArray(snap.bids) || !Array.isArray(snap.asks)) {
            return;
          }
          setBook(snap);
          if (snap.midPrice > 0) {
            livePriceStore.updatePrice(venue, symbol, snap.midPrice, {
              network: isNetworkedVenue ? hlNetwork : undefined,
              source: "book",
            });
          }
        },
      );
    }
    if (effectiveTab === "tape") {
      let pendingTrades: TradeTick[] = [];
      let pendingLiqs: LiquidationEvent[] = [];
      let rafId: number | null = null;
      const flushTapeFrame = () => {
        rafId = null;
        if (pendingTrades.length > 0) {
          const batch = pendingTrades;
          pendingTrades = [];
          setTrades((prev) => {
            let next = prev;
            for (const tick of batch) {
              if (
                tick.id &&
                next.some(
                  (existing) =>
                    existing.id === tick.id && existing.time === tick.time,
                )
              ) {
                continue;
              }
              next = next === prev ? [...prev, tick] : [...next, tick];
            }
            return next.length > 140 ? next.slice(-140) : next;
          });
        }
        if (pendingLiqs.length > 0) {
          const batch = pendingLiqs;
          pendingLiqs = [];
          setLiquidations((prev) => {
            let next = prev;
            for (const ev of batch) {
              if (next.some((x) => x.id === ev.id)) continue;
              next = next === prev ? [...prev, ev] : [...next, ev];
            }
            return next.length > 80 ? next.slice(-80) : next;
          });
        }
      };
      const scheduleFlush = () => {
        if (rafId !== null) return;
        rafId = window.requestAnimationFrame(flushTapeFrame);
      };
      const unsubTrade = tapeSupported
        ? streamClient.subscribe(`trade:${streamVenue}:${symbol}`, (msg) => {
            const tick = msg.payload as TradeTick | undefined;
            if (!tick || typeof tick.price !== "number") return;
            if (tick.price > 0) {
              livePriceStore.updatePrice(venue, symbol, tick.price, {
                network: isNetworkedVenue ? hlNetwork : undefined,
                source: "trade",
              });
            }
            pendingTrades.push(tick);
            if (pendingTrades.length > 160) {
              pendingTrades = pendingTrades.slice(-80);
            }
            scheduleFlush();
          })
        : null;
      const unsubLiq = streamClient.subscribe(
        `liquidation:${baseAsset}`,
        (msg) => {
          const ev = msg.payload as LiquidationEvent | undefined;
          if (!ev || typeof ev.price !== "number") return;
          pendingLiqs.push(ev);
          if (pendingLiqs.length > 120) {
            pendingLiqs = pendingLiqs.slice(-60);
          }
          scheduleFlush();
        },
      );
      return () => {
        if (rafId !== null) {
          window.cancelAnimationFrame(rafId);
          rafId = null;
        }
        pendingTrades = [];
        pendingLiqs = [];
        unsubTrade?.();
        unsubLiq();
      };
    }
    if (effectiveTab === "composite") {
      const unsubComp = streamClient.subscribe(
        `composite:${baseAsset}`,
        (msg) => {
          const snap = msg.payload as CompositeSnapshot | undefined;
          if (!snap || typeof snap.totalOiUsd !== "number") return;
          setComposite(snap);
          setLiveLiqsDelta({ longUsd: 0, shortUsd: 0 });
        },
      );
      const unsubLiq = streamClient.subscribe(
        `liquidation:${baseAsset}`,
        (msg) => {
          const ev = msg.payload as LiquidationEvent | undefined;
          if (!ev || typeof ev.price !== "number") return;
          const usd = ev.notionalUsd > 0 ? ev.notionalUsd : ev.price * ev.size;
          if (!(usd > 0)) return;
          const isLong = ev.side.toLowerCase() === "long";
          setLiveLiqsDelta((prev) => ({
            longUsd: prev.longUsd + (isLong ? usd : 0),
            shortUsd: prev.shortUsd + (isLong ? 0 : usd),
          }));
        },
      );
      return () => {
        unsubComp();
        unsubLiq();
      };
    }
  }, [
    streamClient,
    core.mode,
    effectiveTab,
    venue,
    isSolana,
    hlNetwork,
    isNetworkedVenue,
    symbol,
    baseAsset,
    domSupported,
    tapeSupported,
  ]);

  const tapeFeed = useMemo(() => {
    type Row = {
      key: string;
      kind: "trade" | "liq";
      side: "buy" | "sell";
      price: number;
      size: number;
      usd: number;
      timeMs: number;
      timeSec: number;
      venueTag?: string;
      txHash?: string;
    };
    const rows: Row[] = [];
    if (isSolana || tapeFilter !== "liqs") {
      for (let i = 0; i < trades.length; i += 1) {
        const tr = trades[i];
        const side: "buy" | "sell" = tr.side === "buy" ? "buy" : "sell";
        if (isSolana && swapSideFilter !== "all" && side !== swapSideFilter) {
          continue;
        }
        const usd =
          tr.valueUsd && tr.valueUsd > 0 ? tr.valueUsd : tr.price * tr.size;
        if (tapeMinUsd > 0 && usd < tapeMinUsd) continue;
        const tsMs = tr.time > 1_000_000_000_000 ? tr.time : tr.time * 1000;
        rows.push({
          key: `t-${tr.id || i}-${tr.time}`,
          kind: "trade",
          side,
          price: tr.price,
          size: tr.size,
          usd,
          timeMs: tsMs,
          timeSec: Math.floor(tsMs / 1000),
          txHash: tr.txHash,
        });
      }
    }
    if (!isSolana && tapeFilter !== "trades") {
      for (let i = 0; i < liquidations.length; i += 1) {
        const lq = liquidations[i];
        const usd = lq.notionalUsd > 0 ? lq.notionalUsd : lq.price * lq.size;
        if (tapeMinUsd > 0 && usd < tapeMinUsd) continue;
        const tsMs = lq.time > 1_000_000_000_000 ? lq.time : lq.time * 1000;
        const isLongLiq = lq.side.toLowerCase() === "long";
        rows.push({
          key: `l-${lq.id || i}-${lq.time}`,
          kind: "liq",
          side: isLongLiq ? "sell" : "buy",
          price: lq.price,
          size: lq.size,
          usd,
          timeMs: tsMs,
          timeSec: Math.floor(tsMs / 1000),
          venueTag: shortVenueTag(lq.venue),
        });
      }
    }
    rows.sort((a, b) => b.timeMs - a.timeMs);
    return rows.slice(0, 100);
  }, [trades, liquidations, isSolana, swapSideFilter, tapeFilter, tapeMinUsd]);

  const tapeVolumeSummary = useMemo(() => {
    let buyUsd = 0;
    let sellUsd = 0;
    let liqUsd = 0;
    for (const r of tapeFeed) {
      if (r.kind === "liq") liqUsd += r.usd;
      if (r.side === "buy") buyUsd += r.usd;
      else sellUsd += r.usd;
    }
    const instVol24h =
      (activeInstrument?.volume24hUsd ?? 0) > 0
        ? activeInstrument!.volume24hUsd!
        : (activeSolanaMeta?.volume24hUsd ?? 0);
    return {
      totalVolUsd: instVol24h > 0 ? instVol24h : buyUsd + sellUsd,
      buyUsd,
      sellUsd,
      deltaUsd: buyUsd - sellUsd,
      liqUsd,
    };
  }, [
    tapeFeed,
    activeInstrument?.volume24hUsd,
    activeSolanaMeta?.volume24hUsd,
  ]);

  return (
    <aside
      ref={paneRootRef}
      className="trade-orderflow"
      data-testid={
        lockedView ? `orderflow-pane-${lockedView}` : "orderflow-pane"
      }
      aria-label={t("Market")}
    >
      {!lockedView && (
        <div className="trd-of-header-bar">
          <div
            className="trade-tabs trd-of-tabs"
            role="tablist"
            aria-label={t("Market")}
          >
            {tabs.map((item) => (
              <button
                key={item.id}
                type="button"
                role="tab"
                data-testid={`orderflow-tab-${item.id}`}
                aria-selected={effectiveTab === item.id}
                className={effectiveTab === item.id ? "is-selected" : ""}
                onClick={() => onChangeTab(item.id)}
              >
                {item.label}
              </button>
            ))}
          </div>
          <button
            type="button"
            className="icon-button trd-of-refresh-btn"
            aria-label={t("Refresh")}
            title={t("Refresh")}
            onClick={() => setReloadNonce((n) => n + 1)}
          >
            <RefreshCw size={12} />
          </button>
        </div>
      )}

      {paneError && (
        <p className="trade-pane-error" role="status">
          {paneError}
        </p>
      )}

      {effectiveTab === "dom" && isSolana && (
        <div className="trade-pane-body trd-of-fill-body trd-sol-audit-scroll">
          <SolanaTokenAuditPanel
            mint={symbol}
            meta={activeSolanaMeta}
            livePrice={liveQuote?.price ?? 0}
            audit={activeSolanaAudit}
            busy={solanaAuditBusy}
            cluster={solanaCluster}
            showHeaderSummary
            testId="solana-audit-pane"
            refreshTestId="solana-audit-pane-refresh"
            onRefresh={onRefreshSolanaAudit}
          />
        </div>
      )}

      {effectiveTab === "dom" &&
        !isSolana &&
        (() => {
          const rawAsks = book?.asks ?? [];
          const rawBids = book?.bids ?? [];
          const baseStep =
            rawAsks.length >= 2
              ? Math.abs(rawAsks[1].price - rawAsks[0].price)
              : rawBids.length >= 2
                ? Math.abs(rawBids[0].price - rawBids[1].price)
                : Math.max((book?.midPrice ?? 1) * 0.0005, 1e-8);
          const depthLimit = Math.max(20, domRowsPerSide);
          const asksGrouped = groupOrderBookLevels(
            rawAsks,
            "ask",
            baseStep,
            domGroupMult,
            depthLimit,
          ).reverse();
          const bidsGrouped = groupOrderBookLevels(
            rawBids,
            "bid",
            baseStep,
            domGroupMult,
            depthLimit,
          );
          const halfBand = Math.max(baseStep * domGroupMult * 0.5, 1e-9);
          const ownItems = collectOrderbookOwnItems({
            venue,
            symbol,
            paperPositions,
            venuePositions,
            venueOrders,
            tradePlans,
            pendingCancelIds,
          });
          const matchOwnAt = (
            px: number,
            rowSide: "bid" | "ask",
          ): OrderbookRowOwnMatch | null =>
            matchOrderbookRowOwnOrders(px, halfBand, ownItems, rowSide);
          const handleCancelOwn = (own: OrderbookRowOwnMatch) => {
            const target = own.cancellableOrder;
            if (!target?.orderId) return;
            if (target.kind === "venue_order") {
              onCancelVenueOrder?.(target.orderId, target.symbol);
            } else if (target.kind === "trade_plan") {
              onCancelTradePlan?.(target.orderId);
            }
          };
          const canCancelOwn = (own: OrderbookRowOwnMatch | null): boolean => {
            const target = own?.cancellableOrder;
            if (!target?.orderId) return false;
            if (target.kind === "venue_order")
              return Boolean(onCancelVenueOrder);
            if (target.kind === "trade_plan") return Boolean(onCancelTradePlan);
            return false;
          };

          const toUnit = (sz: number, px: number) =>
            domUnitMode === "usd" ? sz * px : sz;
          const allLevels = [...asksGrouped, ...bidsGrouped];
          const maxCum = Math.max(
            ...allLevels.map((lv) => toUnit(lv.total, lv.price)),
            1e-9,
          );
          const maxLvl = Math.max(
            ...allLevels.map((lv) => toUnit(lv.size, lv.price)),
            1e-9,
          );
          const spreadBps =
            book && book.midPrice > 0
              ? (book.spread / book.midPrice) * 10000
              : 0;
          const fmtAmt = (val: number) =>
            domUnitMode === "usd"
              ? `$${formatCompactVolume(val)}`
              : val >= 100
                ? val.toFixed(1)
                : val >= 10
                  ? val.toFixed(2)
                  : val.toFixed(3);
          const midDisplayPx =
            book && book.midPrice > 0 ? book.midPrice : (liveQuote?.price ?? 0);

          return (
            <div className="trade-pane-body trd-of-fill-body">
              {!domSupported ? (
                <div className="trade-pane-empty">
                  {t("DOM unavailable for this venue")}
                </div>
              ) : (
                <div
                  ref={domWrapRef}
                  className="trd-dom-pro"
                  data-testid="dom-vertical-ladder"
                >
                  <div className="trd-dom-toolbar trd-dom-toolbar-slim">
                    {narrowToolbar ? (
                      <div className="trd-narrow-dd-anchor" ref={filterMenuRef}>
                        <button
                          type="button"
                          className={`trd-narrow-dd-trigger ${filterMenuOpen ? "is-open" : ""}`}
                          data-testid="orderflow-filter-dropdown-btn"
                          aria-haspopup="menu"
                          aria-expanded={filterMenuOpen}
                          onClick={() => setFilterMenuOpen((o) => !o)}
                        >
                          <span>{`${domGroupMult}x · ${domDepthMode === "cum" ? t("Cum") : t("Size")} · ${domUnitMode === "usd" ? "$" : baseAsset}`}</span>
                          <ChevronDown size={11} aria-hidden="true" />
                        </button>
                        {filterMenuOpen && (
                          <div
                            className="trd-narrow-dd-menu trd-narrow-dd-panel"
                            role="menu"
                            data-testid="orderflow-filter-dropdown-menu"
                          >
                            <div className="trd-narrow-dd-row">
                              <span className="subtle">{t("Grouping")}</span>
                              <div className="trd-fp-seg" role="group">
                                {DOM_GROUP_PRESETS.map((mult) => (
                                  <button
                                    key={mult}
                                    type="button"
                                    data-testid={`dom-group-${mult}x`}
                                    className={
                                      domGroupMult === mult ? "is-selected" : ""
                                    }
                                    onClick={() => setDomGroupMult(mult)}
                                  >
                                    {`${mult}x`}
                                  </button>
                                ))}
                              </div>
                            </div>
                            <div className="trd-narrow-dd-row">
                              <span className="subtle">{t("Depth")}</span>
                              <div className="trd-fp-seg" role="group">
                                <button
                                  type="button"
                                  className={
                                    domDepthMode === "size" ? "is-selected" : ""
                                  }
                                  onClick={() => setDomDepthMode("size")}
                                >
                                  {t("Size")}
                                </button>
                                <button
                                  type="button"
                                  className={
                                    domDepthMode === "cum" ? "is-selected" : ""
                                  }
                                  onClick={() => setDomDepthMode("cum")}
                                >
                                  {t("Cum")}
                                </button>
                              </div>
                            </div>
                            <div className="trd-narrow-dd-row">
                              <span className="subtle">{t("Unit")}</span>
                              <button
                                type="button"
                                className={`trd-dom-unit-btn mono ${domUnitMode === "usd" ? "is-selected" : ""}`}
                                onClick={() =>
                                  setDomUnitMode((m) =>
                                    m === "base" ? "usd" : "base",
                                  )
                                }
                              >
                                {domUnitMode === "usd" ? "USD" : baseAsset}
                              </button>
                            </div>
                          </div>
                        )}
                      </div>
                    ) : (
                      <>
                        <div
                          className="trd-fp-seg"
                          role="group"
                          aria-label={t("Grouping")}
                        >
                          {DOM_GROUP_PRESETS.map((mult) => (
                            <button
                              key={mult}
                              type="button"
                              data-testid={`dom-group-${mult}x`}
                              className={
                                domGroupMult === mult ? "is-selected" : ""
                              }
                              onClick={() => setDomGroupMult(mult)}
                            >
                              {`${mult}x`}
                            </button>
                          ))}
                        </div>
                        <div className="trd-dom-toolbar-right">
                          <div
                            className="trd-fp-seg"
                            role="group"
                            aria-label={t("Depth")}
                          >
                            <button
                              type="button"
                              className={
                                domDepthMode === "size" ? "is-selected" : ""
                              }
                              onClick={() => setDomDepthMode("size")}
                            >
                              {t("Size")}
                            </button>
                            <button
                              type="button"
                              className={
                                domDepthMode === "cum" ? "is-selected" : ""
                              }
                              onClick={() => setDomDepthMode("cum")}
                            >
                              {t("Cum")}
                            </button>
                          </div>
                          <button
                            type="button"
                            className={`trd-dom-unit-btn mono ${domUnitMode === "usd" ? "is-selected" : ""}`}
                            title={domUnitMode === "usd" ? baseAsset : "USD"}
                            onClick={() =>
                              setDomUnitMode((m) =>
                                m === "base" ? "usd" : "base",
                              )
                            }
                          >
                            {domUnitMode === "usd" ? "$" : baseAsset}
                          </button>
                        </div>
                      </>
                    )}
                  </div>
                  <div
                    ref={(el) => {
                      asksSideRef.current = el;
                      const key = `${venue}:${symbol}:${domGroupMult}`;
                      if (
                        el &&
                        asksGrouped.length > 0 &&
                        asksAnchoredKeyRef.current !== key
                      ) {
                        asksAnchoredKeyRef.current = key;
                        el.scrollTop = el.scrollHeight;
                      }
                    }}
                    className="trd-dom-pro-side is-asks"
                  >
                    <div className="trd-dom-pro-side-inner">
                      {asksGrouped.map((lv) => {
                        const cumVal = toUnit(lv.total, lv.price);
                        const lvlVal = toUnit(lv.size, lv.price);
                        const cumPct = Math.min(100, (cumVal / maxCum) * 100);
                        const lvlPct = Math.min(100, (lvlVal / maxLvl) * 100);
                        const dispVal =
                          domDepthMode === "cum" ? cumVal : lvlVal;
                        const ownMatch = matchOwnAt(lv.price, "ask");
                        const showCancel = canCancelOwn(ownMatch);
                        return (
                          <div
                            key={`va-${lv.price}`}
                            className={`trd-dom-pro-row-wrap is-ask${ownMatch?.hasRestingOrder ? " is-own-order" : ownMatch ? " is-own-pos" : ""}`}
                          >
                            <button
                              type="button"
                              className="trd-dom-pro-row is-ask mono"
                              title={t("Limit Sell")}
                              onClick={() => onPickPrice?.(lv.price, "sell")}
                            >
                              <span
                                className="trd-dom-pro-bar-cum is-ask"
                                style={{ width: `${cumPct}%` }}
                              />
                              <span
                                className="trd-dom-pro-bar-lvl is-ask"
                                style={{ width: `${lvlPct}%` }}
                              />
                              <span className="trd-dom-pro-sz">
                                {fmtAmt(dispVal)}
                              </span>
                              <span className="trd-dom-pro-px">
                                {ownMatch && (
                                  <em
                                    className={`trd-dom-badge ${ownMatch.isBuy ? "is-buy" : "is-sell"}`}
                                    data-testid={
                                      ownMatch.hasRestingOrder
                                        ? "dom-own-order-badge"
                                        : "dom-own-pos-badge"
                                    }
                                  >
                                    {ownMatch.badgeLabel}
                                  </em>
                                )}
                                <span>{formatMarketPrice(lv.price)}</span>
                              </span>
                            </button>
                            {showCancel && ownMatch && (
                              <button
                                type="button"
                                className="trd-dom-cancel-btn"
                                data-testid="dom-cancel-order-btn"
                                aria-label={`${t("Cancel order")} ${ownMatch.badgeLabel}`}
                                title={t("Cancel order")}
                                onClick={(e) => {
                                  e.stopPropagation();
                                  handleCancelOwn(ownMatch);
                                }}
                              >
                                ×
                              </button>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  </div>
                  {book && (
                    <div
                      className={`trd-dom-mid-band mono ${midTickDir === "up" ? "is-up" : "is-down"}`}
                      title={`${t("Spread")}: ${formatMarketPrice(book.spread)} (${spreadBps.toFixed(1)} bps)`}
                    >
                      <strong className="trd-dom-mid-px">
                        {formatMarketPrice(midDisplayPx)}
                      </strong>
                      <span className="trd-dom-mid-spread subtle">
                        {`${formatMarketPrice(book.spread)} · ${spreadBps.toFixed(1)} bps`}
                      </span>
                    </div>
                  )}
                  <div className="trd-dom-pro-side is-bids">
                    <div className="trd-dom-pro-side-inner">
                      {bidsGrouped.map((lv) => {
                        const cumVal = toUnit(lv.total, lv.price);
                        const lvlVal = toUnit(lv.size, lv.price);
                        const cumPct = Math.min(100, (cumVal / maxCum) * 100);
                        const lvlPct = Math.min(100, (lvlVal / maxLvl) * 100);
                        const dispVal =
                          domDepthMode === "cum" ? cumVal : lvlVal;
                        const ownMatch = matchOwnAt(lv.price, "bid");
                        const showCancel = canCancelOwn(ownMatch);
                        return (
                          <div
                            key={`vb-${lv.price}`}
                            className={`trd-dom-pro-row-wrap is-bid${ownMatch?.hasRestingOrder ? " is-own-order" : ownMatch ? " is-own-pos" : ""}`}
                          >
                            <button
                              type="button"
                              className="trd-dom-pro-row is-bid mono"
                              title={t("Limit Buy")}
                              onClick={() => onPickPrice?.(lv.price, "buy")}
                            >
                              <span
                                className="trd-dom-pro-bar-cum is-bid"
                                style={{ width: `${cumPct}%` }}
                              />
                              <span
                                className="trd-dom-pro-bar-lvl is-bid"
                                style={{ width: `${lvlPct}%` }}
                              />
                              <span className="trd-dom-pro-sz">
                                {fmtAmt(dispVal)}
                              </span>
                              <span className="trd-dom-pro-px">
                                {ownMatch && (
                                  <em
                                    className={`trd-dom-badge ${ownMatch.isBuy ? "is-buy" : "is-sell"}`}
                                    data-testid={
                                      ownMatch.hasRestingOrder
                                        ? "dom-own-order-badge"
                                        : "dom-own-pos-badge"
                                    }
                                  >
                                    {ownMatch.badgeLabel}
                                  </em>
                                )}
                                <span>{formatMarketPrice(lv.price)}</span>
                              </span>
                            </button>
                            {showCancel && ownMatch && (
                              <button
                                type="button"
                                className="trd-dom-cancel-btn"
                                data-testid="dom-cancel-order-btn"
                                aria-label={`${t("Cancel order")} ${ownMatch.badgeLabel}`}
                                title={t("Cancel order")}
                                onClick={(e) => {
                                  e.stopPropagation();
                                  handleCancelOwn(ownMatch);
                                }}
                              >
                                ×
                              </button>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  </div>
                </div>
              )}
            </div>
          );
        })()}

      {effectiveTab === "tape" && (
        <div
          className="trade-pane-body trd-of-fill-body trd-tape-pro"
          data-testid={isSolana ? "solana-swaps-tape" : "tape-trades-liqs"}
        >
          <div className="trd-dom-toolbar trd-dom-toolbar-slim">
            {narrowToolbar ? (
              <div className="trd-narrow-dd-anchor" ref={filterMenuRef}>
                <button
                  type="button"
                  className={`trd-narrow-dd-trigger ${filterMenuOpen ? "is-open" : ""}`}
                  data-testid="orderflow-filter-dropdown-btn"
                  aria-haspopup="menu"
                  aria-expanded={filterMenuOpen}
                  onClick={() => setFilterMenuOpen((o) => !o)}
                >
                  <span>
                    {isSolana
                      ? swapSideFilter === "all"
                        ? t("All")
                        : swapSideFilter === "buy"
                          ? t("Buys")
                          : t("Sells")
                      : tapeFilter === "all"
                        ? t("All")
                        : tapeFilter === "trades"
                          ? t("Trades")
                          : t("Liqs")}
                    {tapeMinUsd > 0
                      ? ` · ≥$${formatCompactVolume(tapeMinUsd)}`
                      : ""}
                  </span>
                  <ChevronDown size={11} aria-hidden="true" />
                </button>
                {filterMenuOpen && (
                  <div
                    className="trd-narrow-dd-menu trd-narrow-dd-panel"
                    role="menu"
                    data-testid="orderflow-filter-dropdown-menu"
                  >
                    <div className="trd-narrow-dd-row">
                      <span className="subtle">{t("Filter")}</span>
                      {isSolana ? (
                        <div className="trd-fp-seg" role="group">
                          {(
                            [
                              { id: "all", label: t("All") },
                              { id: "buy", label: t("Buys") },
                              { id: "sell", label: t("Sells") },
                            ] as const
                          ).map((f) => (
                            <button
                              key={f.id}
                              type="button"
                              data-testid={`solana-swap-filter-${f.id}`}
                              className={
                                swapSideFilter === f.id ? "is-selected" : ""
                              }
                              onClick={() => setSwapSideFilter(f.id)}
                            >
                              {f.label}
                            </button>
                          ))}
                        </div>
                      ) : (
                        <div className="trd-fp-seg" role="group">
                          {(
                            [
                              { id: "all", label: t("All") },
                              { id: "trades", label: t("Trades") },
                              { id: "liqs", label: t("Liqs") },
                            ] as const
                          ).map((f) => (
                            <button
                              key={f.id}
                              type="button"
                              data-testid={`tape-filter-${f.id}`}
                              className={
                                tapeFilter === f.id ? "is-selected" : ""
                              }
                              onClick={() => setTapeFilter(f.id)}
                            >
                              {f.label}
                            </button>
                          ))}
                        </div>
                      )}
                    </div>
                    <div className="trd-narrow-dd-row">
                      <span className="subtle">{t("Min size")}</span>
                      <div className="trd-fp-seg" role="group">
                        {(isSolana
                          ? SOLANA_SWAP_MIN_USD_PRESETS
                          : TAPE_MIN_USD_PRESETS
                        ).map((preset) => (
                          <button
                            key={preset.value}
                            type="button"
                            data-testid={`tape-min-${preset.value}`}
                            className={
                              tapeMinUsd === preset.value ? "is-selected" : ""
                            }
                            onClick={() => setTapeMinUsd(preset.value)}
                          >
                            {preset.label}
                          </button>
                        ))}
                      </div>
                    </div>
                  </div>
                )}
              </div>
            ) : (
              <>
                {isSolana ? (
                  <div className="trd-fp-seg" role="group">
                    {(
                      [
                        { id: "all", label: t("All") },
                        { id: "buy", label: t("Buys") },
                        { id: "sell", label: t("Sells") },
                      ] as const
                    ).map((f) => (
                      <button
                        key={f.id}
                        type="button"
                        data-testid={`solana-swap-filter-${f.id}`}
                        className={swapSideFilter === f.id ? "is-selected" : ""}
                        onClick={() => setSwapSideFilter(f.id)}
                      >
                        {f.label}
                      </button>
                    ))}
                  </div>
                ) : (
                  <div className="trd-fp-seg" role="group">
                    {(
                      [
                        { id: "all", label: t("All") },
                        { id: "trades", label: t("Trades") },
                        { id: "liqs", label: t("Liqs") },
                      ] as const
                    ).map((f) => (
                      <button
                        key={f.id}
                        type="button"
                        data-testid={`tape-filter-${f.id}`}
                        className={tapeFilter === f.id ? "is-selected" : ""}
                        onClick={() => setTapeFilter(f.id)}
                      >
                        {f.label}
                      </button>
                    ))}
                  </div>
                )}
                <div
                  className="trd-fp-seg"
                  role="group"
                  aria-label={t("Min size")}
                >
                  {(isSolana
                    ? SOLANA_SWAP_MIN_USD_PRESETS
                    : TAPE_MIN_USD_PRESETS
                  ).map((preset) => (
                    <button
                      key={preset.value}
                      type="button"
                      data-testid={`tape-min-${preset.value}`}
                      className={
                        tapeMinUsd === preset.value ? "is-selected" : ""
                      }
                      onClick={() => setTapeMinUsd(preset.value)}
                    >
                      {preset.label}
                    </button>
                  ))}
                </div>
              </>
            )}
          </div>
          {!tapeSupported && tapeFilter === "trades" ? (
            <div className="trade-pane-empty">
              {t("Tape unavailable for this venue")}
            </div>
          ) : (
            <>
              <div className="trd-tape-scroll">
                {tapeFeed.map((row) => {
                  const tier = tapeSizeTier(row.usd, row.kind);
                  const txClusterQ =
                    solanaCluster === "devnet" ? "?cluster=devnet" : "";
                  return (
                    <div
                      key={row.key}
                      data-tier={tier}
                      className={`trd-tape-pro-row mono ${row.side === "buy" ? "is-buy" : "is-sell"} ${row.kind === "liq" ? "is-liq" : ""}`}
                      onClick={() => onPickPrice?.(row.price, row.side)}
                    >
                      <span className="trd-tape-glyph" aria-hidden="true">
                        {row.kind === "liq"
                          ? "⚡"
                          : row.side === "buy"
                            ? "▲"
                            : "▼"}
                      </span>
                      <span className="trd-tape-px">
                        <span>
                          {isSolana
                            ? `$${formatMarketPrice(row.price)}`
                            : formatMarketPrice(row.price)}
                        </span>
                        {row.kind === "liq" && row.venueTag && (
                          <em className="trd-liq-tag">{row.venueTag}</em>
                        )}
                      </span>
                      <span className="trd-tape-sz">
                        {row.usd >= 1
                          ? `$${formatCompactVolume(row.usd)}`
                          : row.size.toFixed(3)}
                      </span>
                      <span className="trd-tape-age subtle">
                        {formatAgeSec(row.timeSec, tapeNowSec)}
                        {isSolana && row.txHash && (
                          <a
                            href={`https://solscan.io/tx/${encodeURIComponent(row.txHash)}${txClusterQ}`}
                            target="_blank"
                            rel="noreferrer"
                            className="trd-sol-tx-link"
                            aria-label={t("View on Solscan")}
                            title={t("View on Solscan")}
                            onClick={(e) => e.stopPropagation()}
                          >
                            <ExternalLink size={9} aria-hidden="true" />
                          </a>
                        )}
                      </span>
                    </div>
                  );
                })}
                {tapeFeed.length === 0 && !paneLoading && (
                  <div className="trade-pane-empty">
                    {isSolana ? t("No recent DEX swaps") : t("Unavailable")}
                  </div>
                )}
              </div>
              <div
                className="trd-tape-footer mono"
                data-testid="tape-volume-footer"
              >
                <span className="trd-tape-foot-vol">
                  <em className="subtle">V</em>
                  {` $${formatCompactVolume(tapeVolumeSummary.totalVolUsd)}`}
                </span>
                <span
                  className={
                    tapeVolumeSummary.deltaUsd >= 0 ? "wt-pos" : "wt-neg"
                  }
                >
                  <em className="subtle">Δ</em>
                  {` ${tapeVolumeSummary.deltaUsd >= 0 ? "+" : "-"}$${formatCompactVolume(Math.abs(tapeVolumeSummary.deltaUsd))}`}
                </span>
                {!isSolana && tapeVolumeSummary.liqUsd > 0 && (
                  <span className="trd-tape-foot-liq">
                    {`⚡ $${formatCompactVolume(tapeVolumeSummary.liqUsd)}`}
                  </span>
                )}
              </div>
            </>
          )}
        </div>
      )}

      {effectiveTab === "composite" && (
        <div className="trd-flow-stack" data-testid="orderflow-flow-pane">
          <CompositeTabView
            t={t}
            venue={venue}
            symbol={symbol}
            livePrice={liveQuote?.price ?? 0}
            activeInstrument={activeInstrument}
            activeSolanaMeta={activeSolanaMeta}
            solanaPools={solanaPools}
            activePool={activePool}
            poolsLoading={paneLoading}
            onSelectPool={onSelectPool}
            onRefreshPools={() => setReloadNonce((n) => n + 1)}
            liveLiqsDelta={liveLiqsDelta}
            composite={composite}
            loading={paneLoading}
            error={paneError}
            offline={core.mode !== "ready"}
          />
        </div>
      )}

      {effectiveTab === "options" &&
        (isSolana && !isNativeSol ? (
          <div className="trade-pane-body trd-options-disabled">
            <p className="subtle">
              {t("Deribit options GEX supports BTC, ETH, and SOL.")}
            </p>
          </div>
        ) : !deribitEnabled ? (
          <div
            className="trade-pane-body trd-options-disabled"
            data-testid="options-enable-prompt"
          >
            <p className="subtle">
              {t(
                "Enable Deribit Options in Data & APIs to view live gamma exposure, call/put walls & IV term structure.",
              )}
            </p>
            {onEnableDeribit && (
              <button
                type="button"
                className="trd-primary-btn"
                data-testid="options-enable-deribit-btn"
                onClick={onEnableDeribit}
              >
                {t("Enable Deribit")}
              </button>
            )}
          </div>
        ) : (
          <OptionsGexTabView
            t={t}
            optionsGex={optionsGex}
            loading={paneLoading}
            error={paneError}
            offline={core.mode !== "ready"}
            optionsExpiry={optionsExpiry}
            onSelectExpiry={setOptionsExpiry}
            onPickPrice={onPickPrice}
          />
        ))}
    </aside>
  );
});
