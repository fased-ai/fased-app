import { memo, useEffect, useMemo, useRef, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { RefreshCw } from "../../icons";
import type { CrosshairBus, FasedStreamClient } from "../../stream-store";
import {
  baseAssetFromSymbol,
  DOM_SUPPORTED_VENUES,
  effectiveHyperliquidStreamVenue,
  fetchCrossExchangeComposite,
  fetchLiquidations,
  fetchOptionsGEX,
  fetchOrderBook,
  fetchTrades,
  formatCompactVolume,
  formatMarketPrice,
  matchInstrumentSymbol,
  TAPE_SUPPORTED_VENUES,
  venueDisplayName,
  type CompositeSnapshot,
  type Interval,
  type LiquidationEvent,
  type OptionsGEXSnapshot,
  type OrderBookLevel,
  type OrderBookSnapshot,
  type OrderflowTab,
  type TradeTick,
} from "../../market-data";
import type { TradeOrderPlan, TradePaperPosition } from "../../trade-engine";
import type { VenueOpenOrder, VenuePosition } from "../../wallets";
import { livePriceStore, useLivePrice } from "../../live-price-store";
import { CompositeTabView, OptionsGexTabView } from "./OrderflowAnalyticsTabs";

export type LockedOrderflowView = "dom" | "tape" | "composite" | "options";

function formatAgeSec(unixSec: number, nowSec: number): string {
  const sec = Math.max(0, Math.floor(nowSec - unixSec));
  if (sec < 1) return "<1s";
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m`;
  return `${Math.floor(min / 60)}h`;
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

const DOM_GROUP_PRESETS = [1, 2, 5, 10] as const;

export const OrderflowPane = memo(function OrderflowPane({
  venue,
  hlNetwork = "mainnet",
  symbol,
  interval,
  tab,
  lockedView,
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
}: {
  venue: string;
  hlNetwork?: "mainnet" | "testnet";
  symbol: string;
  interval: Interval;
  tab: OrderflowTab;
  lockedView?: LockedOrderflowView;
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
  onSelectSymbol?: (venue: string, symbol: string) => void;
}) {
  const { t } = useUI();
  const core = useCore();
  const venueNorm = venue.trim().toLowerCase();
  const isNetworkedVenue =
    venueNorm === "hyperliquid" || venueNorm === "lighter";
  const liveQuote = useLivePrice(venue, symbol, {
    network: isNetworkedVenue ? hlNetwork : undefined,
  });
  const [book, setBook] = useState<OrderBookSnapshot | null>(null);
  const [domDepthMode, setDomDepthMode] = useState<"size" | "cum">("cum");
  const [domUnitMode, setDomUnitMode] = useState<"base" | "usd">("base");
  const [domGroupMult, setDomGroupMult] = useState<number>(1);
  const domWrapRef = useRef<HTMLDivElement | null>(null);
  const [domRowsPerSide, setDomRowsPerSide] = useState<number>(
    lockedView ? 6 : 12,
  );
  const [tapeFilter, setTapeFilter] = useState<"all" | "trades" | "liqs">(
    "all",
  );
  const [tapeMinUsd, setTapeMinUsd] = useState<number>(0);
  const [trades, setTrades] = useState<TradeTick[]>([]);
  const [liquidations, setLiquidations] = useState<LiquidationEvent[]>([]);
  const [composite, setComposite] = useState<CompositeSnapshot | null>(null);
  const [optionsGex, setOptionsGex] = useState<OptionsGEXSnapshot | null>(null);
  const [optionsExpiry, setOptionsExpiry] = useState("all");
  const [paneError, setPaneError] = useState("");
  const [paneLoading, setPaneLoading] = useState(false);
  const [reloadNonce, setReloadNonce] = useState(0);

  const domSupported = DOM_SUPPORTED_VENUES.has(venue);
  const tapeSupported = TAPE_SUPPORTED_VENUES.has(venue);
  const baseAsset = useMemo(() => baseAssetFromSymbol(symbol), [symbol]);

  const tabs: { id: LockedOrderflowView; label: string }[] = [
    { id: "dom", label: t("Book") },
    { id: "tape", label: t("Tape") },
    { id: "composite", label: t("Flow") },
    { id: "options", label: t("Options") },
  ];
  const effectiveTab: LockedOrderflowView = lockedView
    ? lockedView
    : tab === "dom" ||
        tab === "tape" ||
        tab === "composite" ||
        tab === "options"
      ? tab
      : "dom";

  useEffect(() => {
    if (effectiveTab !== "dom") return;
    const el = domWrapRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const updateRows = (height: number) => {
      if (!(height > 0)) return;
      // Reserve toolbar + column header + centered mid-band (~116px); each ask+bid pair is ~46px.
      const next = Math.max(4, Math.min(12, Math.floor((height - 116) / 46)));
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
      if (!domSupported) {
        setBook(null);
        setPaneLoading(false);
      } else {
        fetchOrderBook(core, venue, symbol, 24, controller.signal, {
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
      void Promise.allSettled([
        tapeSupported
          ? fetchTrades(core, venue, symbol, 50, controller.signal, {
              network: isHlVenue ? hlNetwork : undefined,
              force: reloadNonce > 0,
            })
          : Promise.resolve([]),
        fetchLiquidations(core, baseAsset, "", 40, controller.signal),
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
      fetchCrossExchangeComposite(core, baseAsset, 3600, controller.signal)
        .then((snap) => {
          if (mounted) {
            setComposite(snap);
            setPaneLoading(false);
          }
        })
        .catch((err) => {
          if (!mounted || controller.signal.aborted) return;
          setPaneError(err instanceof Error ? err.message : t("Error"));
          setPaneLoading(false);
        });
    } else if (effectiveTab === "options") {
      if (!deribitEnabled) {
        setOptionsGex(null);
        setPaneLoading(false);
      } else {
        fetchOptionsGEX(core, baseAsset, optionsExpiry, controller.signal)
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
    if (!streamClient || core.mode !== "ready") return;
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
            return next.length > 80 ? next.slice(-80) : next;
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
            return next.length > 60 ? next.slice(-60) : next;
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
            if (pendingTrades.length > 120) {
              pendingTrades = pendingTrades.slice(-60);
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
      return streamClient.subscribe(`composite:${baseAsset}`, (msg) => {
        const snap = msg.payload as CompositeSnapshot | undefined;
        if (!snap || typeof snap.totalOiUsd !== "number") return;
        setComposite(snap);
      });
    }
  }, [
    streamClient,
    core.mode,
    effectiveTab,
    venue,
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
      timeSec: number;
      venueTag?: string;
    };
    const rows: Row[] = [];
    if (tapeFilter !== "liqs") {
      for (let i = 0; i < trades.length; i += 1) {
        const tr = trades[i];
        const usd = tr.price * tr.size;
        if (tapeMinUsd > 0 && usd < tapeMinUsd) continue;
        const tsSec =
          tr.time > 1_000_000_000_000 ? Math.floor(tr.time / 1000) : tr.time;
        rows.push({
          key: `t-${tr.id || i}-${tr.time}`,
          kind: "trade",
          side: tr.side === "buy" ? "buy" : "sell",
          price: tr.price,
          size: tr.size,
          usd,
          timeSec: tsSec,
        });
      }
    }
    if (tapeFilter !== "trades") {
      for (let i = 0; i < liquidations.length; i += 1) {
        const lq = liquidations[i];
        const usd = lq.notionalUsd > 0 ? lq.notionalUsd : lq.price * lq.size;
        if (tapeMinUsd > 0 && usd < tapeMinUsd) continue;
        const tsSec =
          lq.time > 1_000_000_000_000 ? Math.floor(lq.time / 1000) : lq.time;
        const isLongLiq = lq.side.toLowerCase() === "long";
        rows.push({
          key: `l-${lq.id || i}-${lq.time}`,
          kind: "liq",
          side: isLongLiq ? "sell" : "buy",
          price: lq.price,
          size: lq.size,
          usd,
          timeSec: tsSec,
          venueTag: lq.venue,
        });
      }
    }
    rows.sort((a, b) => b.timeSec - a.timeSec);
    return rows.slice(0, 50);
  }, [trades, liquidations, tapeFilter, tapeMinUsd]);

  const tapeVolumeSummary = useMemo(() => {
    let buyUsd = 0;
    let sellUsd = 0;
    for (const r of tapeFeed) {
      if (r.side === "buy") buyUsd += r.usd;
      else sellUsd += r.usd;
    }
    return { buyUsd, sellUsd, deltaUsd: buyUsd - sellUsd };
  }, [tapeFeed]);

  return (
    <aside
      className="trade-orderflow"
      data-testid={
        lockedView ? `orderflow-pane-${lockedView}` : "orderflow-pane"
      }
      aria-label={t("Flow")}
    >
      <div className="trade-pane-head">
        <small className="subtle mono">
          {venueDisplayName(venue)} · {symbol} · {interval}
        </small>
        <button
          type="button"
          className="icon-button"
          aria-label={t("Refresh")}
          onClick={() => setReloadNonce((n) => n + 1)}
        >
          <RefreshCw size={14} />
        </button>
      </div>

      {!lockedView && (
        <div
          className="trade-tabs trd-of-tabs"
          role="tablist"
          aria-label={t("Flow")}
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
      )}

      {paneError && (
        <p className="trade-pane-error" role="status">
          {paneError}
        </p>
      )}

      {effectiveTab === "dom" &&
        (() => {
          const rawAsks = book?.asks ?? [];
          const rawBids = book?.bids ?? [];
          const baseStep =
            rawAsks.length >= 2
              ? Math.abs(rawAsks[1].price - rawAsks[0].price)
              : rawBids.length >= 2
                ? Math.abs(rawBids[0].price - rawBids[1].price)
                : Math.max((book?.midPrice ?? 1) * 0.0005, 1e-8);
          const asksGrouped = groupOrderBookLevels(
            rawAsks,
            "ask",
            baseStep,
            domGroupMult,
            domRowsPerSide,
          ).reverse();
          const bidsGrouped = groupOrderBookLevels(
            rawBids,
            "bid",
            baseStep,
            domGroupMult,
            domRowsPerSide,
          );
          const halfBand = Math.max(baseStep * domGroupMult * 0.5, 1e-9);
          const symMatch = (targetSym: string) =>
            matchInstrumentSymbol(venue, symbol, targetSym);
          const activeMarkers: {
            price: number;
            tag: string;
            isBuy: boolean;
          }[] = [];
          for (const p of paperPositions) {
            if (p.status === "open" && p.quantity > 0 && symMatch(p.symbol)) {
              activeMarkers.push({
                price: p.entryPrice,
                tag: `POS ${p.side === "buy" ? "L" : "S"}`,
                isBuy: p.side === "buy",
              });
            }
          }
          for (const vp of venuePositions) {
            if (vp.quantity > 0 && symMatch(vp.symbol)) {
              const isBuy = vp.side.toLowerCase() === "long";
              activeMarkers.push({
                price: vp.entryPrice,
                tag: `POS ${isBuy ? "L" : "S"}`,
                isBuy,
              });
            }
          }
          for (const vo of venueOrders) {
            if (
              vo.price > 0 &&
              symMatch(vo.symbol) &&
              !pendingCancelIds?.has(String(vo.orderId))
            ) {
              activeMarkers.push({
                price: vo.price,
                tag: `LMT ${vo.side === "buy" ? "B" : "S"}`,
                isBuy: vo.side === "buy",
              });
            }
          }
          for (const pl of tradePlans) {
            const planPx = pl.entryPrice ?? pl.triggerPrice ?? 0;
            const isOpenPlan =
              pl.status === "active" ||
              pl.status === "pending" ||
              pl.status === "queued";
            if (
              planPx > 0 &&
              isOpenPlan &&
              symMatch(pl.symbol) &&
              !pendingCancelIds?.has(pl.id)
            ) {
              activeMarkers.push({
                price: planPx,
                tag: `LMT ${pl.side === "buy" ? "B" : "S"}`,
                isBuy: pl.side === "buy",
              });
            }
          }
          const badgeAt = (px: number) =>
            activeMarkers.find((m) => Math.abs(m.price - px) <= halfBand);
          const levelVal = (lv: OrderBookLevel) => {
            const raw = domDepthMode === "cum" ? lv.total : lv.size;
            return domUnitMode === "usd" ? raw * lv.price : raw;
          };
          const maxVal = Math.max(
            ...[...asksGrouped, ...bidsGrouped].map(levelVal),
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
                : val.toFixed(3);
          return (
            <div className="trade-pane-body">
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
                  <div className="trd-dom-toolbar">
                    <div
                      className="trd-fp-seg"
                      role="group"
                      aria-label={t("Depth")}
                    >
                      <button
                        type="button"
                        className={domDepthMode === "size" ? "is-selected" : ""}
                        onClick={() => setDomDepthMode("size")}
                      >
                        {t("Size")}
                      </button>
                      <button
                        type="button"
                        className={domDepthMode === "cum" ? "is-selected" : ""}
                        onClick={() => setDomDepthMode("cum")}
                      >
                        {t("Cum")}
                      </button>
                    </div>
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
                          className={domGroupMult === mult ? "is-selected" : ""}
                          onClick={() => setDomGroupMult(mult)}
                        >
                          {`${mult}x`}
                        </button>
                      ))}
                    </div>
                    <div className="trd-fp-seg" role="group">
                      <button
                        type="button"
                        className={domUnitMode === "base" ? "is-selected" : ""}
                        onClick={() => setDomUnitMode("base")}
                      >
                        {baseAsset}
                      </button>
                      <button
                        type="button"
                        className={domUnitMode === "usd" ? "is-selected" : ""}
                        onClick={() => setDomUnitMode("usd")}
                      >
                        USD
                      </button>
                    </div>
                  </div>
                  <div className="trd-dom-pro-head mono subtle">
                    <span>
                      {domDepthMode === "cum" ? t("Total") : t("Size")}
                    </span>
                    <span>{t("Price")}</span>
                  </div>
                  <div className="trd-dom-pro-side">
                    {asksGrouped.map((lv) => {
                      const val = levelVal(lv);
                      const widthPct = Math.min(100, (val / maxVal) * 100);
                      const marker = badgeAt(lv.price);
                      return (
                        <button
                          type="button"
                          key={`va-${lv.price}`}
                          className="trd-dom-pro-row is-ask mono"
                          title={t("Limit Sell")}
                          onClick={() => onPickPrice?.(lv.price, "sell")}
                        >
                          <span
                            className="trd-dom-pro-bar is-ask"
                            style={{ width: `${widthPct}%` }}
                          />
                          <span className="trd-dom-pro-sz">{fmtAmt(val)}</span>
                          <span className="trd-dom-pro-px">
                            {marker && (
                              <em
                                className={`trd-dom-badge ${marker.isBuy ? "is-buy" : "is-sell"}`}
                              >
                                {marker.tag}
                              </em>
                            )}
                            <span>{formatMarketPrice(lv.price)}</span>
                          </span>
                        </button>
                      );
                    })}
                  </div>
                  {book && (
                    <div className="trd-dom-mid-band mono">
                      <strong className="trd-dom-mid-px">
                        {formatMarketPrice(
                          book.midPrice > 0
                            ? book.midPrice
                            : (liveQuote?.price ?? 0),
                        )}
                      </strong>
                      <span className="subtle">
                        {`${t("Spread")}: ${formatMarketPrice(book.spread)} (${spreadBps.toFixed(1)} bps)`}
                      </span>
                    </div>
                  )}
                  <div className="trd-dom-pro-side">
                    {bidsGrouped.map((lv) => {
                      const val = levelVal(lv);
                      const widthPct = Math.min(100, (val / maxVal) * 100);
                      const marker = badgeAt(lv.price);
                      return (
                        <button
                          type="button"
                          key={`vb-${lv.price}`}
                          className="trd-dom-pro-row is-bid mono"
                          title={t("Limit Buy")}
                          onClick={() => onPickPrice?.(lv.price, "buy")}
                        >
                          <span
                            className="trd-dom-pro-bar is-bid"
                            style={{ width: `${widthPct}%` }}
                          />
                          <span className="trd-dom-pro-sz">{fmtAmt(val)}</span>
                          <span className="trd-dom-pro-px">
                            {marker && (
                              <em
                                className={`trd-dom-badge ${marker.isBuy ? "is-buy" : "is-sell"}`}
                              >
                                {marker.tag}
                              </em>
                            )}
                            <span>{formatMarketPrice(lv.price)}</span>
                          </span>
                        </button>
                      );
                    })}
                  </div>
                </div>
              )}
            </div>
          );
        })()}

      {effectiveTab === "tape" &&
        (() => {
          const nowSec = Math.floor(Date.now() / 1000);
          return (
            <div
              className="trade-pane-body trd-tape-pro"
              data-testid="tape-trades-liqs"
            >
              <div className="trd-dom-toolbar">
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
                <div
                  className="trd-fp-seg"
                  role="group"
                  aria-label={t("Min size")}
                >
                  {TAPE_MIN_USD_PRESETS.map((preset) => (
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
              {!tapeSupported && tapeFilter === "trades" ? (
                <div className="trade-pane-empty">
                  {t("Tape unavailable for this venue")}
                </div>
              ) : (
                <>
                  <div className="trd-tape-head mono subtle">
                    <span>{t("Price")}</span>
                    <span>{t("Size")}</span>
                    <span>{t("Time")}</span>
                  </div>
                  <div className="trade-tape-list trd-tape-scroll">
                    {tapeFeed.map((row) => (
                      <div
                        key={row.key}
                        className={`trade-tape-row trd-tape-pro-row mono ${row.side === "buy" ? "is-buy" : "is-sell"} ${row.kind === "liq" ? "is-liq" : ""}`}
                        onClick={() => onPickPrice?.(row.price, row.side)}
                      >
                        <span className="trd-tape-px">
                          {row.kind === "liq" && (
                            <em className="trd-liq-tag">
                              {row.side === "sell" ? "▼" : "▲"} LIQ
                            </em>
                          )}
                          <span>{formatMarketPrice(row.price)}</span>
                        </span>
                        <span>
                          {row.usd >= 1
                            ? `$${formatCompactVolume(row.usd)}`
                            : row.size.toFixed(3)}
                        </span>
                        <span className="subtle">
                          {formatAgeSec(row.timeSec, nowSec)}
                        </span>
                      </div>
                    ))}
                    {tapeFeed.length === 0 && !paneLoading && (
                      <div className="trade-pane-empty">{t("Unavailable")}</div>
                    )}
                  </div>
                  <div
                    className="trd-tape-footer mono"
                    data-testid="tape-volume-footer"
                  >
                    <span className="wt-pos">{`▲ $${formatCompactVolume(tapeVolumeSummary.buyUsd)}`}</span>
                    <span className="wt-neg">{`▼ $${formatCompactVolume(tapeVolumeSummary.sellUsd)}`}</span>
                  </div>
                </>
              )}
            </div>
          );
        })()}

      {effectiveTab === "composite" && (
        <div className="trd-flow-stack" data-testid="orderflow-flow-pane">
          <CompositeTabView
            t={t}
            composite={composite}
            loading={paneLoading}
            error={paneError}
            offline={core.mode !== "ready"}
          />
        </div>
      )}

      {effectiveTab === "options" &&
        (!deribitEnabled ? (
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
