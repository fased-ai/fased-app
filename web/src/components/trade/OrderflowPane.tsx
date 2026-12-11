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
  fetchEstimatedLiqMap,
  fetchLiquidations,
  fetchOptionsGEX,
  fetchOrderBook,
  fetchOrderbookHeatmap,
  fetchTrades,
  formatCompactVolume,
  formatMarketPrice,
  isActiveTradeVenue,
  matchInstrumentSymbol,
  TAPE_SUPPORTED_VENUES,
  venueDisplayName,
  type CompositeSnapshot,
  type EstimatedLiqMapSnapshot,
  type Interval,
  type LiquidationEvent,
  type OptionsGEXSnapshot,
  type OrderBookSnapshot,
  type OrderbookHeatmap,
  type OrderflowTab,
  type TradeTick,
} from "../../market-data";
import type { TradeOrderPlan, TradePaperPosition } from "../../trade-engine";
import type { VenueOpenOrder, VenuePosition } from "../../wallets";
import { livePriceStore, useLivePrice } from "../../live-price-store";
import { mergeBookSnapshotIntoHeatmap } from "./orderflow-primitives";
import { CompositeTabView, OptionsGexTabView } from "./OrderflowAnalyticsTabs";

function formatAgeSec(unixSec: number, nowSec: number): string {
  const sec = Math.max(0, Math.floor(nowSec - unixSec));
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m`;
  return `${Math.floor(min / 60)}h`;
}

function HeatmapCanvasView({
  heatmap,
  onPickPrice,
}: {
  heatmap: OrderbookHeatmap;
  onPickPrice?: (price: number, side: "buy" | "sell") => void;
}) {
  const { t } = useUI();
  const wrapRef = useRef<HTMLDivElement | null>(null);
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const paletteCacheRef = useRef<{
    themeKey: string;
    bgColor: string;
    greenColor: string;
    redColor: string;
    accentColor: string;
    textColor: string;
    borderColor: string;
  } | null>(null);
  const [size, setSize] = useState({ width: 300, height: 320 });
  const [hoverInfo, setHoverInfo] = useState<{
    price: number;
    side: "bid" | "ask";
    notionalUsd: number;
    time: number;
    x: number;
    y: number;
  } | null>(null);

  const bounds = useMemo(() => {
    const slices = heatmap.slices ?? [];
    let minP = Number.POSITIVE_INFINITY;
    let maxP = Number.NEGATIVE_INFINITY;
    let maxNotional = Math.max(heatmap.maxNotionalUsd || 0, 1);
    for (const sl of slices) {
      if (sl.mid > 0) {
        if (sl.mid < minP) minP = sl.mid;
        if (sl.mid > maxP) maxP = sl.mid;
      }
      for (const lv of sl.levels ?? []) {
        if (lv.price <= 0) continue;
        if (lv.price < minP) minP = lv.price;
        if (lv.price > maxP) maxP = lv.price;
        if (lv.notionalUsd > maxNotional) maxNotional = lv.notionalUsd;
      }
    }
    if (!Number.isFinite(minP) || !Number.isFinite(maxP) || maxP <= minP) {
      return null;
    }
    const pad = (maxP - minP) * 0.04;
    return {
      slices,
      minPrice: minP - pad,
      maxPrice: maxP + pad,
      maxNotional,
      latestMid: slices[slices.length - 1]?.mid ?? (minP + maxP) / 2,
    };
  }, [heatmap]);

  useEffect(() => {
    const el = wrapRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver((entries) => {
      const rect = entries[0]?.contentRect;
      if (!rect || rect.width < 40 || rect.height < 40) return;
      const nextW = Math.floor(rect.width);
      const nextH = Math.max(220, Math.min(900, Math.floor(rect.height)));
      setSize((prev) =>
        prev.width === nextW && prev.height === nextH
          ? prev
          : { width: nextW, height: nextH },
      );
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas || !bounds) return;
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    const w = Math.max(160, size.width);
    const h = Math.max(200, size.height);
    const targetW = Math.floor(w * dpr);
    const targetH = Math.floor(h * dpr);
    if (canvas.width !== targetW) canvas.width = targetW;
    if (canvas.height !== targetH) canvas.height = targetH;
    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);

    const root = document.documentElement;
    const themeKey = `${root.dataset.theme ?? ""}|${root.className}`;
    let pal = paletteCacheRef.current;
    if (!pal || pal.themeKey !== themeKey) {
      const cs = getComputedStyle(canvas);
      pal = {
        themeKey,
        bgColor: cs.getPropertyValue("--wt-surface").trim() || "transparent",
        greenColor:
          cs.getPropertyValue("--wt-ok-fill").trim() ||
          cs.getPropertyValue("--wt-ok").trim() ||
          "#2fb88c",
        redColor:
          cs.getPropertyValue("--wt-danger-fill").trim() ||
          cs.getPropertyValue("--wt-danger").trim() ||
          "#e0566f",
        accentColor: cs.getPropertyValue("--shell-accent").trim() || "#38bdf8",
        textColor: cs.getPropertyValue("--wt-muted").trim() || "#94a3b8",
        borderColor:
          cs.getPropertyValue("--wt-border").trim() || "rgba(148,163,184,0.2)",
      };
      paletteCacheRef.current = pal;
    }
    const {
      bgColor,
      greenColor,
      redColor,
      accentColor,
      textColor,
      borderColor,
    } = pal;

    ctx.clearRect(0, 0, w, h);
    if (bgColor && bgColor !== "transparent") {
      ctx.fillStyle = bgColor;
      ctx.fillRect(0, 0, w, h);
    }

    const axisW = 64;
    const plotW = Math.max(80, w - axisW);
    const plotH = Math.max(120, h - 18);
    const { slices, minPrice, maxPrice, maxNotional } = bounds;
    const priceSpan = maxPrice - minPrice;
    const sliceCount = Math.max(1, slices.length);
    const colW = plotW / sliceCount;
    const rowStepPx =
      heatmap.stepSize > 0
        ? Math.max(3, Math.min(18, (heatmap.stepSize / priceSpan) * plotH))
        : Math.max(3, plotH / 40);

    // Draw horizontal grid & right-side price axis labels
    ctx.font = "10px ui-monospace, SFMono-Regular, Menlo, monospace";
    ctx.textBaseline = "middle";
    const ticks = 6;
    for (let i = 0; i <= ticks; i++) {
      const y = (i / ticks) * plotH;
      const px = maxPrice - (i / ticks) * priceSpan;
      ctx.strokeStyle = borderColor;
      ctx.lineWidth = 1;
      ctx.beginPath();
      ctx.moveTo(0, Math.round(y) + 0.5);
      ctx.lineTo(plotW, Math.round(y) + 0.5);
      ctx.stroke();
      ctx.fillStyle = textColor;
      ctx.fillText(formatMarketPrice(px), plotW + 4, y + 4);
    }

    // Draw Time × Price liquidity heat cells across all slices
    for (let sIdx = 0; sIdx < slices.length; sIdx++) {
      const sl = slices[sIdx];
      const x = sIdx * colW;
      for (const lv of sl.levels ?? []) {
        if (lv.price < minPrice || lv.price > maxPrice) continue;
        const norm = Math.sqrt(Math.min(1, lv.notionalUsd / maxNotional));
        if (norm < 0.04) continue;
        const y = ((maxPrice - lv.price) / priceSpan) * plotH;
        ctx.save();
        ctx.globalAlpha = 0.14 + norm * 0.78;
        ctx.fillStyle = lv.side === "bid" ? greenColor : redColor;
        ctx.fillRect(
          x,
          y - rowStepPx / 2,
          Math.max(2, colW + 0.6),
          Math.max(2.5, rowStepPx),
        );
        ctx.restore();
      }
    }

    // Draw mid-price trajectory across slices
    ctx.save();
    ctx.strokeStyle = accentColor;
    ctx.lineWidth = 1.4;
    ctx.beginPath();
    let started = false;
    for (let sIdx = 0; sIdx < slices.length; sIdx++) {
      const mid = slices[sIdx].mid;
      if (!mid || mid <= 0) continue;
      const x = (sIdx + 0.5) * colW;
      const y = ((maxPrice - mid) / priceSpan) * plotH;
      if (!started) {
        ctx.moveTo(x, y);
        started = true;
      } else {
        ctx.lineTo(x, y);
      }
    }
    ctx.stroke();
    ctx.restore();

    // Hover crosshair
    if (hoverInfo) {
      ctx.save();
      ctx.strokeStyle = textColor;
      ctx.setLineDash([3, 3]);
      ctx.lineWidth = 1;
      ctx.beginPath();
      ctx.moveTo(0, hoverInfo.y);
      ctx.lineTo(plotW, hoverInfo.y);
      ctx.moveTo(hoverInfo.x, 0);
      ctx.lineTo(hoverInfo.x, plotH);
      ctx.stroke();
      ctx.restore();
    }
  }, [bounds, heatmap.stepSize, hoverInfo, size]);

  if (!bounds) {
    return <div className="trade-pane-empty">{t("Unavailable")}</div>;
  }

  const axisW = 64;
  const plotW = Math.max(80, size.width - axisW);
  const plotH = Math.max(120, size.height - 18);

  function resolvePointer(e: React.MouseEvent<HTMLCanvasElement>) {
    if (!bounds) return null;
    const rect = e.currentTarget.getBoundingClientRect();
    const x = Math.max(0, Math.min(plotW, e.clientX - rect.left));
    const y = Math.max(0, Math.min(plotH, e.clientY - rect.top));
    const sliceIdx = Math.min(
      bounds.slices.length - 1,
      Math.max(0, Math.floor((x / plotW) * bounds.slices.length)),
    );
    const slice = bounds.slices[sliceIdx];
    const price =
      bounds.maxPrice - (y / plotH) * (bounds.maxPrice - bounds.minPrice);
    let nearest = slice?.levels?.[0];
    let bestDist = Number.POSITIVE_INFINITY;
    for (const lv of slice?.levels ?? []) {
      const d = Math.abs(lv.price - price);
      if (d < bestDist) {
        bestDist = d;
        nearest = lv;
      }
    }
    const side: "bid" | "ask" =
      nearest && bestDist < (bounds.maxPrice - bounds.minPrice) * 0.08
        ? nearest.side === "bid"
          ? "bid"
          : "ask"
        : price <= (slice?.mid || bounds.latestMid)
          ? "bid"
          : "ask";
    return {
      price:
        nearest && bestDist < (bounds.maxPrice - bounds.minPrice) * 0.05
          ? nearest.price
          : price,
      side,
      notionalUsd:
        nearest && bestDist < (bounds.maxPrice - bounds.minPrice) * 0.08
          ? nearest.notionalUsd
          : 0,
      time: slice?.time ?? 0,
      x,
      y,
    };
  }

  return (
    <div className="trd-hm-canvas-wrap">
      <div className="trd-hm-readout mono">
        {hoverInfo ? (
          <>
            <span className={hoverInfo.side === "bid" ? "wt-pos" : "wt-neg"}>
              {hoverInfo.side === "bid" ? "BID" : "ASK"}
            </span>
            <span>{formatMarketPrice(hoverInfo.price)}</span>
            {hoverInfo.notionalUsd > 0 && (
              <span>${formatCompactVolume(hoverInfo.notionalUsd)}</span>
            )}
          </>
        ) : (
          <>
            <span className="subtle">
              {bounds.slices.length} {t("slices")}
            </span>
            <span className="subtle">
              {t("Max")} ${formatCompactVolume(bounds.maxNotional)}
            </span>
            <span className="subtle">{t("Click price to load ticket")}</span>
          </>
        )}
      </div>
      <div className="trd-hm-stage" ref={wrapRef}>
        <canvas
          ref={canvasRef}
          className="trd-hm-canvas"
          data-testid="heatmap-canvas"
          onMouseMove={(e) => setHoverInfo(resolvePointer(e))}
          onMouseLeave={() => setHoverInfo(null)}
          onClick={(e) => {
            const hit = resolvePointer(e);
            if (hit && hit.price > 0) {
              onPickPrice?.(hit.price, hit.side === "bid" ? "buy" : "sell");
            }
          }}
        />
      </div>
    </div>
  );
}

export const OrderflowPane = memo(function OrderflowPane({
  venue,
  hlNetwork = "mainnet",
  symbol,
  interval,
  tab,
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
  const liveQuote = useLivePrice(venue, symbol, {
    network:
      venue.trim().toLowerCase() === "hyperliquid" ? hlNetwork : undefined,
  });
  const [book, setBook] = useState<OrderBookSnapshot | null>(null);
  const [heatmap, setHeatmap] = useState<OrderbookHeatmap | null>(null);
  const [domDepthMode, setDomDepthMode] = useState<"size" | "cum">("cum");
  const [domUnitMode, setDomUnitMode] = useState<"base" | "usd">("base");
  const [tapeFilter, setTapeFilter] = useState<"all" | "trades" | "liqs">(
    "all",
  );
  const [trades, setTrades] = useState<TradeTick[]>([]);
  const [liquidations, setLiquidations] = useState<LiquidationEvent[]>([]);
  const [composite, setComposite] = useState<CompositeSnapshot | null>(null);
  const [liqMap, setLiqMap] = useState<EstimatedLiqMapSnapshot | null>(null);
  const [optionsGex, setOptionsGex] = useState<OptionsGEXSnapshot | null>(null);
  const [optionsExpiry, setOptionsExpiry] = useState("all");
  const [paneError, setPaneError] = useState("");
  const [paneLoading, setPaneLoading] = useState(false);
  const [reloadNonce, setReloadNonce] = useState(0);

  const domSupported = DOM_SUPPORTED_VENUES.has(venue);
  const tapeSupported = TAPE_SUPPORTED_VENUES.has(venue);
  const candleVenue = isActiveTradeVenue(venue) ? venue : "hyperliquid";
  const baseAsset = useMemo(() => baseAssetFromSymbol(symbol), [symbol]);

  const tabs: { id: OrderflowTab; label: string }[] = [
    { id: "dom", label: "Book" },
    { id: "tape", label: `${t("Tape")} & Liqs` },
    { id: "heatmap", label: t("Heatmap") },
    { id: "composite", label: `${t("Liq Map")} & ${t("Flow")}` },
    { id: "options", label: t("Options") },
  ];
  const effectiveTab: OrderflowTab =
    tab === "ticket" || tab === "desk" || tab === "footprint" || tab === "intel"
      ? "dom"
      : tab;

  useEffect(() => {
    if (core.mode !== "ready") return;
    const controller = new AbortController();
    let mounted = true;
    const isHlVenue = venue.trim().toLowerCase() === "hyperliquid";
    setPaneError("");
    setPaneLoading(true);

    if (effectiveTab === "dom") {
      if (!domSupported) {
        setBook(null);
        setPaneLoading(false);
      } else {
        fetchOrderBook(core, venue, symbol, 14, controller.signal, {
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
          ? fetchTrades(core, venue, symbol, 40, controller.signal, {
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
    } else if (effectiveTab === "heatmap") {
      if (!domSupported) {
        setHeatmap(null);
        setPaneLoading(false);
      } else {
        fetchOrderbookHeatmap(core, venue, symbol, 48, controller.signal, {
          network: isHlVenue ? hlNetwork : undefined,
        })
          .then((res) => {
            if (mounted) {
              setHeatmap(res);
              setPaneLoading(false);
            }
          })
          .catch((err) => {
            if (!mounted || controller.signal.aborted) return;
            setPaneError(err instanceof Error ? err.message : t("Error"));
            setPaneLoading(false);
          });
      }
    } else if (effectiveTab === "composite") {
      void Promise.allSettled([
        fetchCrossExchangeComposite(core, baseAsset, 3600, controller.signal),
        fetchEstimatedLiqMap(core, candleVenue, symbol, controller.signal),
      ])
        .then(([compRes, lmRes]) => {
          if (!mounted) return;
          if (compRes.status === "fulfilled") setComposite(compRes.value);
          if (lmRes.status === "fulfilled") setLiqMap(lmRes.value);
          setPaneLoading(false);
        })
        .catch(() => {
          if (mounted) setPaneLoading(false);
        });
    } else if (effectiveTab === "options") {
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
    candleVenue,
    venue,
    hlNetwork,
    symbol,
    baseAsset,
    optionsExpiry,
    domSupported,
    tapeSupported,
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
              network:
                venue.trim().toLowerCase() === "hyperliquid"
                  ? hlNetwork
                  : undefined,
              source: "book",
            });
          }
        },
      );
    }
    if (effectiveTab === "tape") {
      // Batch live trade & liquidation prints per animation frame so high-frequency tapes
      // coalesce into at most 1 React state update per frame instead of 50+/sec.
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
            return next.length > 60 ? next.slice(-60) : next;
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
                network:
                  venue.trim().toLowerCase() === "hyperliquid"
                    ? hlNetwork
                    : undefined,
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
    if (effectiveTab === "heatmap" && domSupported) {
      let lastHmAt = 0;
      return streamClient.subscribe(
        `heatmap:${streamVenue}:${symbol}`,
        (msg) => {
          const snap = msg.payload as OrderBookSnapshot | undefined;
          if (!snap || !Array.isArray(snap.bids) || !Array.isArray(snap.asks)) {
            return;
          }
          const now = Date.now();
          if (now - lastHmAt < 1000) return;
          lastHmAt = now;
          setHeatmap((prev) =>
            mergeBookSnapshotIntoHeatmap(prev, snap, venue, symbol),
          );
        },
      );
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
        const tsSec =
          tr.time > 1_000_000_000_000 ? Math.floor(tr.time / 1000) : tr.time;
        rows.push({
          key: `t-${tr.id || i}-${tr.time}`,
          kind: "trade",
          side: tr.side === "buy" ? "buy" : "sell",
          price: tr.price,
          size: tr.size,
          usd: tr.price * tr.size,
          timeSec: tsSec,
        });
      }
    }
    if (tapeFilter !== "trades") {
      for (let i = 0; i < liquidations.length; i += 1) {
        const lq = liquidations[i];
        const tsSec =
          lq.time > 1_000_000_000_000 ? Math.floor(lq.time / 1000) : lq.time;
        const isLongLiq = lq.side.toLowerCase() === "long";
        rows.push({
          key: `l-${lq.id || i}-${lq.time}`,
          kind: "liq",
          side: isLongLiq ? "sell" : "buy",
          price: lq.price,
          size: lq.size,
          usd: lq.notionalUsd > 0 ? lq.notionalUsd : lq.price * lq.size,
          timeSec: tsSec,
          venueTag: lq.venue,
        });
      }
    }
    rows.sort((a, b) => b.timeSec - a.timeSec);
    return rows.slice(0, 40);
  }, [trades, liquidations, tapeFilter]);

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
    <aside className="trade-orderflow" aria-label={t("Orderflow")}>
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

      <div
        className="trade-tabs trd-of-tabs"
        role="tablist"
        aria-label={t("Orderflow views")}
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

      {paneError && (
        <p className="trade-pane-error" role="status">
          {paneError}
        </p>
      )}

      {effectiveTab === "dom" &&
        (() => {
          const asksTop = [...(book?.asks ?? [])].slice(0, 12).reverse();
          const bidsTop = (book?.bids ?? []).slice(0, 12);
          const stepApprox =
            asksTop.length >= 2
              ? Math.abs(
                  asksTop[asksTop.length - 2].price -
                    asksTop[asksTop.length - 1].price,
                )
              : bidsTop.length >= 2
                ? Math.abs(bidsTop[0].price - bidsTop[1].price)
                : Math.max((book?.midPrice ?? 1) * 0.0005, 1e-8);
          const halfBand = Math.max(stepApprox * 0.5, 1e-9);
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
          const levelVal = (lv: {
            price: number;
            size: number;
            total: number;
          }) => {
            const raw = domDepthMode === "cum" ? lv.total : lv.size;
            return domUnitMode === "usd" ? raw * lv.price : raw;
          };
          const maxVal = Math.max(
            ...[...asksTop, ...bidsTop].map(levelVal),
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
                <div className="trd-dom-pro" data-testid="dom-vertical-ladder">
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
                    {asksTop.map((lv) => {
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
                    {bidsTop.map((lv) => {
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
            <div className="trade-pane-body trd-tape-pro">
              <div className="trd-dom-toolbar">
                <div className="trd-fp-seg" role="group">
                  {(
                    [
                      { id: "all", label: t("All") },
                      { id: "trades", label: t("Trades") },
                      { id: "liqs", label: t("Liquidations") },
                    ] as const
                  ).map((f) => (
                    <button
                      key={f.id}
                      type="button"
                      className={tapeFilter === f.id ? "is-selected" : ""}
                      onClick={() => setTapeFilter(f.id)}
                    >
                      {f.label}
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
                      >
                        <span className="trd-tape-px">
                          {row.kind === "liq" && (
                            <em className="trd-liq-tag">LIQ</em>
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

      {effectiveTab === "heatmap" && (
        <div className="trade-pane-body" data-testid="heatmap-tab-view">
          {!domSupported ? (
            <div className="trade-pane-empty">
              {t("Heatmap unavailable for this venue")}
            </div>
          ) : !heatmap || (heatmap.slices?.length ?? 0) === 0 ? (
            <div className="trade-pane-empty">
              {paneLoading ? t("Loading") : t("Unavailable")}
            </div>
          ) : (
            <HeatmapCanvasView heatmap={heatmap} onPickPrice={onPickPrice} />
          )}
        </div>
      )}

      {effectiveTab === "composite" && (
        <div className="trd-flow-stack">
          <div className="trd-flow-liqmap" data-testid="orderflow-liqmap">
            <div className="trd-intel-kpis mono">
              <span>{t("Liq Map")}</span>
              <span>
                {t("Mark")}:{" "}
                {formatMarketPrice(
                  liveQuote && liveQuote.price > 0
                    ? liveQuote.price
                    : (liqMap?.markPrice ?? 0),
                )}
              </span>
              <span>
                {t("OI")}: ${formatCompactVolume(liqMap?.openInterestUsd ?? 0)}
              </span>
            </div>
            <div className="trd-liqmap-bars">
              {(liqMap?.buckets ?? []).slice(0, 14).map((b) => {
                const maxUsd = Math.max(
                  ...(liqMap?.buckets ?? []).map(
                    (x) => x.longLiqUsd + x.shortLiqUsd,
                  ),
                  1,
                );
                const wLong = Math.min(100, (b.longLiqUsd / maxUsd) * 100);
                const wShort = Math.min(100, (b.shortLiqUsd / maxUsd) * 100);
                return (
                  <div key={b.price} className="trd-liqmap-row mono">
                    <span className="trd-liqmap-px">
                      {formatMarketPrice(b.price)}
                    </span>
                    <div className="trd-liqmap-track">
                      {b.longLiqUsd > 0 && (
                        <span
                          className="trd-liqmap-bar is-long"
                          style={{ width: `${wLong}%` }}
                          title={`Long liq $${formatCompactVolume(b.longLiqUsd)}`}
                        />
                      )}
                      {b.shortLiqUsd > 0 && (
                        <span
                          className="trd-liqmap-bar is-short"
                          style={{ width: `${wShort}%` }}
                          title={`Short liq $${formatCompactVolume(b.shortLiqUsd)}`}
                        />
                      )}
                    </div>
                  </div>
                );
              })}
              {(liqMap?.buckets ?? []).length === 0 && !paneLoading && (
                <div className="trade-pane-empty">{t("Unavailable")}</div>
              )}
            </div>
          </div>
          <CompositeTabView
            t={t}
            composite={composite}
            loading={paneLoading}
            error={paneError}
            offline={core.mode !== "ready"}
          />
        </div>
      )}

      {effectiveTab === "options" && (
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
      )}
    </aside>
  );
});
