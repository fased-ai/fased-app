import { useEffect, useMemo, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { Radio, RefreshCw } from "../../icons";
import type { CrosshairBus, FasedStreamClient } from "../../stream-store";
import {
  baseAssetFromSymbol,
  DOM_SUPPORTED_VENUES,
  effectiveHyperliquidStreamVenue,
  fetchCohorts,
  fetchCrossExchangeComposite,
  fetchFootprint,
  fetchMacroSeries,
  fetchOptionsGEX,
  fetchOrderBook,
  fetchOrderbookHeatmap,
  fetchRecorderStatus,
  fetchSECFilings,
  fetchTrades,
  formatCompactVolume,
  formatMarketPrice,
  isActiveTradeVenue,
  matchInstrumentSymbol,
  RECORDER_STATUS_CHANGED_EVENT,
  TAPE_SUPPORTED_VENUES,
  updateRecorderConfig,
  venueDisplayName,
  type CohortSnapshot,
  type CompositeSnapshot,
  type FootprintBar,
  type FootprintSeries,
  type Interval,
  type MacroPoint,
  type OptionsGEXSnapshot,
  type OrderBookSnapshot,
  type OrderbookHeatmap,
  type OrderflowTab,
  type RecorderStatus,
  type SECFiling,
  type TradeTick,
} from "../../market-data";
import type { TradeOrderPlan, TradePaperPosition } from "../../trade-engine";
import type { VenueOpenOrder, VenuePosition } from "../../wallets";
import type {
  FootprintDisplayMode,
  FootprintTickMult,
} from "./footprint-analytics";
import { mergeBookSnapshotIntoHeatmap } from "./orderflow-primitives";
import { FootprintCanvas } from "./FootprintCanvas";
import { MarketIntelPanel } from "./MarketIntelPanel";
import { CompositeTabView, OptionsGexTabView } from "./OrderflowAnalyticsTabs";

export { FootprintCanvas };

export function OrderflowPane({
  venue,
  hlNetwork = "mainnet",
  symbol,
  interval,
  tab,
  syncedTime = null,
  streamClient,
  crosshairBus,
  syncCrosshair = true,
  paperPositions = [],
  venuePositions = [],
  venueOrders = [],
  tradePlans = [],
  onChangeTab,
  onPickPrice,
  onSelectSymbol,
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
  onChangeTab: (tab: OrderflowTab) => void;
  onPickPrice?: (price: number, side: "buy" | "sell") => void;
  onSelectSymbol?: (venue: string, symbol: string) => void;
}) {
  const { t } = useUI();
  const core = useCore();
  const [footprint, setFootprint] = useState<FootprintSeries | null>(null);
  const [book, setBook] = useState<OrderBookSnapshot | null>(null);
  const [heatmap, setHeatmap] = useState<OrderbookHeatmap | null>(null);
  const [domDepthMode, setDomDepthMode] = useState<"size" | "cum">("size");
  const [fpDisplayMode, setFpDisplayMode] =
    useState<FootprintDisplayMode>("bid_ask");
  const [showStackedZones, setShowStackedZones] = useState(true);
  const [trades, setTrades] = useState<TradeTick[]>([]);
  const [composite, setComposite] = useState<CompositeSnapshot | null>(null);
  const [optionsGex, setOptionsGex] = useState<OptionsGEXSnapshot | null>(null);
  const [optionsExpiry, setOptionsExpiry] = useState("all");
  const [cohorts, setCohorts] = useState<CohortSnapshot | null>(null);
  const [macro, setMacro] = useState<MacroPoint[]>([]);
  const [secFilings, setSecFilings] = useState<SECFiling[]>([]);
  const [seriesId, setSeriesId] = useState("CPIAUCSL");
  const [cikDraft, setCikDraft] = useState("0000320193");
  const [cik, setCik] = useState("0000320193");
  const [paneError, setPaneError] = useState("");
  const [paneLoading, setPaneLoading] = useState(false);
  const [reloadNonce, setReloadNonce] = useState(0);
  const [busFocusedTime, setBusFocusedTime] = useState<number | null>(null);
  const [tickMult, setTickMult] = useState<FootprintTickMult>(1);
  const [recorder, setRecorder] = useState<RecorderStatus | null>(null);
  const [recorderBusy, setRecorderBusy] = useState(false);

  const domSupported = DOM_SUPPORTED_VENUES.has(venue);
  const tapeSupported = TAPE_SUPPORTED_VENUES.has(venue);
  const effectiveFocusedTime =
    crosshairBus && syncCrosshair ? busFocusedTime : syncedTime;

  useEffect(() => {
    const clean = cikDraft.trim();
    if (!/^\d{1,10}$/.test(clean) || clean === cik) return;
    const timer = window.setTimeout(() => {
      setCik(clean);
    }, 400);
    return () => window.clearTimeout(timer);
  }, [cikDraft, cik]);

  const candleVenue = isActiveTradeVenue(venue) ? venue : "hyperliquid";

  const baseAsset = useMemo(() => baseAssetFromSymbol(symbol), [symbol]);
  const tabs: { id: OrderflowTab; label: string }[] = [
    { id: "dom", label: "DOM" },
    { id: "tape", label: "Tape" },
    { id: "footprint", label: "Footprint" },
    { id: "heatmap", label: "Heatmap" },
    { id: "composite", label: "Composite" },
    { id: "options", label: "Options" },
    { id: "intel", label: "Macro" },
  ];
  const effectiveTab: OrderflowTab =
    tab === "ticket" || tab === "desk" ? "dom" : tab;

  useEffect(() => {
    if (!crosshairBus || !syncCrosshair || effectiveTab !== "footprint") {
      setBusFocusedTime(null);
      return;
    }
    let rafId: number | null = null;
    let pendingTime: number | null = null;
    let lastCommittedTime: number | null = null;
    const unsub = crosshairBus.subscribe((pt) => {
      if (pt.time === lastCommittedTime || pt.time === pendingTime) return;
      pendingTime = pt.time;
      if (rafId !== null) return;
      rafId = window.requestAnimationFrame(() => {
        rafId = null;
        const nextTime = pendingTime;
        if (nextTime !== null && nextTime !== lastCommittedTime) {
          lastCommittedTime = nextTime;
          setBusFocusedTime(nextTime);
        }
      });
    });
    return () => {
      unsub();
      if (rafId !== null) window.cancelAnimationFrame(rafId);
    };
  }, [crosshairBus, syncCrosshair, effectiveTab]);

  useEffect(() => {
    if (core.mode !== "ready") {
      setRecorder(null);
      return;
    }
    let mounted = true;
    const onRecorderChanged = (ev: Event) => {
      const detail = (ev as CustomEvent<RecorderStatus | undefined>).detail;
      if (detail) {
        if (mounted) setRecorder(detail);
        return;
      }
      fetchRecorderStatus(core)
        .then((st) => {
          if (mounted) setRecorder(st);
        })
        .catch(() => {});
    };
    window.addEventListener(RECORDER_STATUS_CHANGED_EVENT, onRecorderChanged);
    return () => {
      mounted = false;
      window.removeEventListener(
        RECORDER_STATUS_CHANGED_EVENT,
        onRecorderChanged,
      );
    };
  }, [core.mode, core.request]);

  // Reset symbol-scoped panes immediately whenever the target symbol/venue/expiry changes
  // so stale data from a prior symbol is never rendered under the new header.
  useEffect(() => {
    setFootprint(null);
    setBook(null);
    setHeatmap(null);
    setTrades([]);
    setComposite(null);
    setOptionsGex(null);
  }, [
    venue,
    candleVenue,
    symbol,
    baseAsset,
    interval,
    optionsExpiry,
    core.mode,
  ]);

  // Initial HTTP loads for Footprint, DOM, and Tape tabs with honest venue gating.
  useEffect(() => {
    if (core.mode !== "ready" || effectiveTab === "intel") {
      setPaneLoading(false);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    setPaneError("");
    setPaneLoading(true);

    const isHlVenue = venue.trim().toLowerCase() === "hyperliquid";
    if (effectiveTab === "footprint") {
      fetchFootprint(
        core,
        candleVenue,
        symbol,
        interval,
        24,
        controller.signal,
        {
          network:
            candleVenue.trim().toLowerCase() === "hyperliquid"
              ? hlNetwork
              : undefined,
        },
      )
        .then((res) => {
          if (mounted) {
            setFootprint(res);
            setPaneLoading(false);
          }
        })
        .catch((err) => {
          if (!mounted || controller.signal.aborted) return;
          setPaneError(err instanceof Error ? err.message : t("Error"));
          setPaneLoading(false);
        });
      fetchRecorderStatus(core)
        .then((st) => {
          if (mounted) setRecorder(st);
        })
        .catch(() => {});
    } else if (effectiveTab === "dom") {
      if (!domSupported) {
        setBook(null);
        setPaneLoading(false);
      } else {
        fetchOrderBook(core, venue, symbol, 12, controller.signal, {
          network: isHlVenue ? hlNetwork : undefined,
        })
          .then((res) => {
            if (mounted) {
              setBook(res);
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
      if (!tapeSupported) {
        setTrades([]);
        setPaneLoading(false);
      } else {
        fetchTrades(core, venue, symbol, 35, controller.signal, {
          network: isHlVenue ? hlNetwork : undefined,
        })
          .then((res) => {
            if (mounted) {
              setTrades(res);
              setPaneLoading(false);
            }
          })
          .catch((err) => {
            if (!mounted || controller.signal.aborted) return;
            setPaneError(err instanceof Error ? err.message : t("Error"));
            setPaneLoading(false);
          });
      }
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
    symbol,
    baseAsset,
    optionsExpiry,
    interval,
    domSupported,
    tapeSupported,
    reloadNonce,
    t,
  ]);

  // Independent Macro tab fetches (Cohorts, FRED Macro, SEC EDGAR) so changing CIK or
  // FRED series never refetches unaffected upstreams.
  useEffect(() => {
    if (core.mode !== "ready" || effectiveTab !== "intel") return;
    const controller = new AbortController();
    let mounted = true;
    setPaneError("");

    fetchCohorts(core, "week", controller.signal)
      .then((res) => {
        if (mounted) setCohorts(res);
      })
      .catch((err) => {
        if (!mounted || controller.signal.aborted) return;
        setPaneError(err instanceof Error ? err.message : t("Error"));
      });

    return () => {
      mounted = false;
      controller.abort();
    };
  }, [core.mode, core.request, effectiveTab, reloadNonce, t]);

  useEffect(() => {
    if (core.mode !== "ready" || effectiveTab !== "intel") return;
    const controller = new AbortController();
    let mounted = true;

    fetchMacroSeries(core, seriesId, 12, controller.signal)
      .then((res) => {
        if (mounted) setMacro(res);
      })
      .catch((err) => {
        if (!mounted || controller.signal.aborted) return;
        setPaneError(err instanceof Error ? err.message : t("Error"));
      });

    return () => {
      mounted = false;
      controller.abort();
    };
  }, [core.mode, core.request, effectiveTab, seriesId, reloadNonce, t]);

  useEffect(() => {
    if (
      core.mode !== "ready" ||
      effectiveTab !== "intel" ||
      !/^\d{1,10}$/.test(cik)
    )
      return;
    const controller = new AbortController();
    let mounted = true;

    fetchSECFilings(core, cik, 6, controller.signal)
      .then((res) => {
        if (mounted) setSecFilings(res);
      })
      .catch((err) => {
        if (!mounted || controller.signal.aborted) return;
        setPaneError(err instanceof Error ? err.message : t("Error"));
      });

    return () => {
      mounted = false;
      controller.abort();
    };
  }, [core.mode, core.request, effectiveTab, cik, reloadNonce, t]);

  // Live WS/SSE stream subscriptions for active Orderflow tab.
  useEffect(() => {
    if (!streamClient || core.mode !== "ready") return;
    const streamVenue = effectiveHyperliquidStreamVenue(venue, hlNetwork);
    const streamCandleVenue = effectiveHyperliquidStreamVenue(
      candleVenue,
      hlNetwork,
    );
    if (effectiveTab === "footprint") {
      return streamClient.subscribe(
        `footprint:${streamCandleVenue}:${symbol}:${interval}`,
        (msg) => {
          const bar = msg.payload as FootprintBar | undefined;
          if (!bar || typeof bar.time !== "number") return;
          setFootprint((prev) => {
            if (!prev) return prev;
            const bars = [...prev.bars];
            const idx = bars.findIndex((b) => b.time === bar.time);
            if (idx >= 0) {
              const prevCvd = idx > 0 ? bars[idx - 1].cvd : 0;
              bars[idx] = { ...bar, cvd: prevCvd + bar.delta };
              for (let k = idx + 1; k < bars.length; k++) {
                bars[k] = { ...bars[k], cvd: bars[k - 1].cvd + bars[k].delta };
              }
            } else {
              const prevCvd = bars.length > 0 ? bars[bars.length - 1].cvd : 0;
              bars.push({ ...bar, cvd: prevCvd + bar.delta });
              if (bars.length > 48) bars.shift();
            }
            return { ...prev, bars };
          });
        },
      );
    }
    if (effectiveTab === "dom" && domSupported) {
      return streamClient.subscribe(
        `orderbook:${streamVenue}:${symbol}`,
        (msg) => {
          const snap = msg.payload as OrderBookSnapshot | undefined;
          if (!snap || !Array.isArray(snap.bids) || !Array.isArray(snap.asks)) {
            return;
          }
          setBook(snap);
        },
      );
    }
    if (effectiveTab === "tape" && tapeSupported) {
      return streamClient.subscribe(`trade:${streamVenue}:${symbol}`, (msg) => {
        const tick = msg.payload as TradeTick | undefined;
        if (!tick || typeof tick.price !== "number") return;
        setTrades((prev) => {
          if (
            prev.some(
              (existing) =>
                tick.id &&
                existing.id === tick.id &&
                existing.time === tick.time,
            )
          ) {
            return prev;
          }
          const next = [...prev, tick];
          return next.length > 60 ? next.slice(-60) : next;
        });
      });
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
    symbol,
    baseAsset,
    interval,
    domSupported,
    tapeSupported,
  ]);

  const activeBar = useMemo(() => {
    const bars = footprint?.bars ?? [];
    if (bars.length === 0) return null;
    if (effectiveFocusedTime !== null) {
      const exact = bars.find((b) => b.time === effectiveFocusedTime);
      if (exact) return exact;
    }
    return bars[bars.length - 1];
  }, [footprint, effectiveFocusedTime]);

  const provenanceLabel = useMemo(() => {
    if (!activeBar) return "";
    if (activeBar.sourceKind === "ticks") return t("Ticks");
    if (activeBar.sourceKind === "partial_ticks") {
      const pct = Math.round((activeBar.tickCoverage ?? 0) * 100);
      return `${t("Partial")} ${pct}%`;
    }
    return t("Estimated");
  }, [activeBar, t]);

  const matchRecordedTarget = (s: { venue: string; symbol: string }) =>
    s.venue.trim().toLowerCase() === candleVenue.trim().toLowerCase() &&
    (s.symbol.trim().toLowerCase() === symbol.trim().toLowerCase() ||
      baseAssetFromSymbol(s.symbol) === baseAsset);

  const isSymbolRecorded = Boolean(
    recorder?.config.enabled &&
    recorder.config.symbols.some((s) => matchRecordedTarget(s)),
  );

  async function toggleSymbolRecording() {
    if (core.mode !== "ready" || recorderBusy) return;
    setRecorderBusy(true);
    try {
      const current = recorder ?? (await fetchRecorderStatus(core));
      const existing = current.config.symbols;
      const target = { venue: candleVenue, symbol, base: baseAsset };
      const exists = existing.some((s) => matchRecordedTarget(s));
      const nextSymbols = isSymbolRecorded
        ? existing.filter((s) => !matchRecordedTarget(s))
        : exists
          ? existing
          : [...existing, target];
      const nextEnabled = nextSymbols.length > 0;
      const updated = await updateRecorderConfig(core, {
        ...current.config,
        enabled: nextEnabled,
        symbols: nextSymbols,
      });
      setRecorder(updated);
    } catch (err) {
      setPaneError(err instanceof Error ? err.message : t("Error"));
    } finally {
      setRecorderBusy(false);
    }
  }

  function commitCIK() {
    const clean = cikDraft.trim();
    if (/^\d{1,10}$/.test(clean)) {
      setCik(clean);
    } else {
      setCikDraft(cik);
    }
  }

  return (
    <aside className="trade-orderflow" aria-label={t("Orderflow")}>
      <div className="trade-pane-head">
        <small className="subtle">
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
        className="trade-tabs"
        role="tablist"
        aria-label={t("Orderflow views")}
      >
        {tabs.map((item) => (
          <button
            key={item.id}
            type="button"
            role="tab"
            aria-selected={effectiveTab === item.id}
            className={effectiveTab === item.id ? "is-selected" : ""}
            onClick={() => onChangeTab(item.id)}
          >
            {t(item.label)}
          </button>
        ))}
      </div>

      {paneError && (
        <p className="trade-pane-error" role="status">
          {paneError}
        </p>
      )}

      {effectiveTab === "footprint" && (
        <div className="trade-pane-body">
          <div className="trd-fp-toolbar">
            <div
              className="trd-fp-seg"
              role="group"
              aria-label={t("Tick aggregation")}
            >
              {([1, 2, 5, 10] as const).map((m) => (
                <button
                  key={m}
                  type="button"
                  className={tickMult === m ? "is-selected" : ""}
                  onClick={() => setTickMult(m)}
                >
                  {m}x
                </button>
              ))}
            </div>
            <div
              className="trd-fp-seg"
              role="group"
              aria-label={t("Footprint mode")}
            >
              {(
                [
                  { id: "bid_ask", label: "Bid×Ask" },
                  { id: "delta", label: "Delta" },
                  { id: "imbalance", label: "Imb" },
                ] as const
              ).map((m) => (
                <button
                  key={m.id}
                  type="button"
                  className={fpDisplayMode === m.id ? "is-selected" : ""}
                  onClick={() => setFpDisplayMode(m.id)}
                >
                  {t(m.label)}
                </button>
              ))}
            </div>
            <button
              type="button"
              className={`trade-mini-btn ${showStackedZones ? "is-selected" : ""}`}
              aria-pressed={showStackedZones}
              onClick={() => setShowStackedZones((v) => !v)}
            >
              {t("Stacked")}
            </button>
            <button
              type="button"
              className={`trade-mini-btn trd-rec-btn ${isSymbolRecorded ? "is-recording" : ""}`}
              data-testid="orderflow-record-toggle"
              disabled={recorderBusy}
              onClick={() => void toggleSymbolRecording()}
            >
              <Radio size={12} aria-hidden="true" />
              <span>{t(isSymbolRecorded ? "Recording 24/7" : "Rec 24/7")}</span>
            </button>
          </div>

          <FootprintCanvas
            bars={footprint?.bars ?? []}
            stepSize={footprint?.stepSize ?? 0}
            tickMult={tickMult}
            displayMode={fpDisplayMode}
            showStackedZones={showStackedZones}
            focusedTime={effectiveFocusedTime}
            onPickPrice={(px) => onPickPrice?.(px, "buy")}
          />
          {activeBar && (
            <>
              <div className="trade-provenance-row">
                <span className="trade-source-pill">{provenanceLabel}</span>
                {(activeBar.unfinishedHigh || activeBar.unfinishedLow) && (
                  <span className="trade-source-pill">
                    {t("Unfinished Auction")}
                  </span>
                )}
                {(activeBar.stackedImbalances?.length ?? 0) > 0 && (
                  <span className="trade-source-pill">
                    {activeBar.stackedImbalances!.length} {t("Stacked")}
                  </span>
                )}
              </div>
              <dl className="trade-metric-grid">
                <div>
                  <dt>{t("VPOC")}</dt>
                  <dd>{formatMarketPrice(activeBar.vpoc)}</dd>
                </div>
                <div>
                  <dt>{t("VAH")}</dt>
                  <dd>{formatMarketPrice(activeBar.vah)}</dd>
                </div>
                <div>
                  <dt>{t("VAL")}</dt>
                  <dd>{formatMarketPrice(activeBar.val)}</dd>
                </div>
                <div>
                  <dt>{t("Delta")}</dt>
                  <dd>{formatCompactVolume(activeBar.delta)}</dd>
                </div>
                <div>
                  <dt>{t("Max Δ")}</dt>
                  <dd>
                    {formatCompactVolume(
                      activeBar.maxDelta ?? Math.max(0, activeBar.delta),
                    )}
                  </dd>
                </div>
                <div>
                  <dt>{t("Min Δ")}</dt>
                  <dd>
                    {formatCompactVolume(
                      activeBar.minDelta ?? Math.min(0, activeBar.delta),
                    )}
                  </dd>
                </div>
                <div>
                  <dt>{t("CVD")}</dt>
                  <dd>{formatCompactVolume(activeBar.cvd)}</dd>
                </div>
              </dl>
            </>
          )}
        </div>
      )}

      {effectiveTab === "dom" &&
        (() => {
          const asksTop = [...(book?.asks ?? [])].slice(0, 10).reverse();
          const bidsTop = (book?.bids ?? []).slice(0, 10);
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
            if (vo.price > 0 && symMatch(vo.symbol)) {
              activeMarkers.push({
                price: vo.price,
                tag: `LMT ${vo.side === "buy" ? "B" : "S"}`,
                isBuy: vo.side === "buy",
              });
            }
          }
          for (const pl of tradePlans) {
            const planPx = pl.entryPrice ?? pl.triggerPrice ?? 0;
            if (planPx > 0 && pl.status === "open" && symMatch(pl.symbol)) {
              activeMarkers.push({
                price: planPx,
                tag: `LMT ${pl.side === "buy" ? "B" : "S"}`,
                isBuy: pl.side === "buy",
              });
            }
          }
          const badgeAt = (px: number) =>
            activeMarkers.find((m) => Math.abs(m.price - px) <= halfBand);
          const maxSizeVal = Math.max(
            ...[...asksTop, ...bidsTop].map((l) =>
              domDepthMode === "cum" ? l.total : l.size,
            ),
            1e-9,
          );
          return (
            <div className="trade-pane-body">
              {!domSupported ? (
                <div className="trade-pane-empty">
                  {t("DOM unavailable for this venue")}
                </div>
              ) : (
                <div
                  className="trd-dom-vertical"
                  data-testid="dom-vertical-ladder"
                >
                  <div className="trd-dom-toolbar">
                    <span className="subtle mono">
                      {t("Click Bid = Buy · Ask = Sell")}
                    </span>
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
                  </div>
                  <div className="trd-dom-head mono subtle">
                    <span>{t("Bid Size")}</span>
                    <span>{t("Price")}</span>
                    <span>{t("Ask Size")}</span>
                  </div>
                  {asksTop.map((lv) => {
                    const val = domDepthMode === "cum" ? lv.total : lv.size;
                    const widthPct = Math.min(100, (val / maxSizeVal) * 100);
                    const marker = badgeAt(lv.price);
                    return (
                      <button
                        type="button"
                        key={`va-${lv.price}`}
                        className="trd-dom-vrow is-ask"
                        title={t("Limit Sell")}
                        onClick={() => onPickPrice?.(lv.price, "sell")}
                      >
                        <span className="trd-dom-cell mono" />
                        <span className="trd-dom-price mono">
                          <span>{formatMarketPrice(lv.price)}</span>
                          {marker && (
                            <em
                              className={`trd-dom-badge ${marker.isBuy ? "is-buy" : "is-sell"}`}
                            >
                              {marker.tag}
                            </em>
                          )}
                        </span>
                        <span className="trd-dom-cell is-ask-cell mono">
                          <span
                            className="trd-dom-vbar is-ask"
                            style={{ width: `${widthPct}%` }}
                          />
                          <span>{val.toFixed(2)}</span>
                        </span>
                      </button>
                    );
                  })}
                  {book && (
                    <div className="trd-dom-spread mono">
                      <span>
                        {t("Spread")}: {formatMarketPrice(book.spread)}
                      </span>
                      <span>
                        {t("Mid")}: {formatMarketPrice(book.midPrice)}
                      </span>
                    </div>
                  )}
                  {bidsTop.map((lv) => {
                    const val = domDepthMode === "cum" ? lv.total : lv.size;
                    const widthPct = Math.min(100, (val / maxSizeVal) * 100);
                    const marker = badgeAt(lv.price);
                    return (
                      <button
                        type="button"
                        key={`vb-${lv.price}`}
                        className="trd-dom-vrow is-bid"
                        title={t("Limit Buy")}
                        onClick={() => onPickPrice?.(lv.price, "buy")}
                      >
                        <span className="trd-dom-cell is-bid-cell mono">
                          <span
                            className="trd-dom-vbar is-bid"
                            style={{ width: `${widthPct}%` }}
                          />
                          <span>{val.toFixed(2)}</span>
                        </span>
                        <span className="trd-dom-price mono">
                          <span>{formatMarketPrice(lv.price)}</span>
                          {marker && (
                            <em
                              className={`trd-dom-badge ${marker.isBuy ? "is-buy" : "is-sell"}`}
                            >
                              {marker.tag}
                            </em>
                          )}
                        </span>
                        <span className="trd-dom-cell mono" />
                      </button>
                    );
                  })}
                </div>
              )}
            </div>
          );
        })()}

      {effectiveTab === "heatmap" &&
        (() => {
          const latestSlice = heatmap?.slices?.[heatmap.slices.length - 1];
          const sortedLevels = [...(latestSlice?.levels ?? [])].sort(
            (a, b) => b.price - a.price,
          );
          const maxNotional = Math.max(heatmap?.maxNotionalUsd ?? 0, 1);
          return (
            <div className="trade-pane-body" data-testid="heatmap-tab-view">
              {!domSupported ? (
                <div className="trade-pane-empty">
                  {t("Heatmap unavailable for this venue")}
                </div>
              ) : sortedLevels.length === 0 ? (
                <div className="trade-pane-empty">
                  {paneLoading ? t("Loading") : t("No heatmap levels")}
                </div>
              ) : (
                <div className="trd-heatmap-list">
                  <div className="trd-dom-head mono subtle">
                    <span>{t("Side")}</span>
                    <span>{t("Price")}</span>
                    <span>{t("Liquidity")}</span>
                  </div>
                  {sortedLevels.map((lv, idx) => {
                    const pct = Math.min(
                      100,
                      (lv.notionalUsd / maxNotional) * 100,
                    );
                    const isBid = lv.side === "bid";
                    return (
                      <button
                        type="button"
                        key={`hm-${idx}-${lv.price}`}
                        className={`trd-hm-row ${isBid ? "is-bid" : "is-ask"}`}
                        onClick={() =>
                          onPickPrice?.(lv.price, isBid ? "buy" : "sell")
                        }
                      >
                        <span className={isBid ? "wt-pos" : "wt-neg"}>
                          {isBid ? "BID" : "ASK"}
                        </span>
                        <span className="mono">
                          {formatMarketPrice(lv.price)}
                        </span>
                        <span className="trd-dom-cell mono">
                          <span
                            className={`trd-dom-vbar ${isBid ? "is-bid" : "is-ask"}`}
                            style={{ width: `${pct}%` }}
                          />
                          <span>${formatCompactVolume(lv.notionalUsd)}</span>
                        </span>
                      </button>
                    );
                  })}
                </div>
              )}
            </div>
          );
        })()}

      {effectiveTab === "tape" && (
        <div className="trade-pane-body">
          {!tapeSupported ? (
            <div className="trade-pane-empty">
              {t("Tape unavailable for this venue")}
            </div>
          ) : (
            <div className="trade-tape-list">
              {trades
                .slice(-24)
                .reverse()
                .map((tr, i) => (
                  <div
                    key={`${tr.id}-${i}`}
                    className={`trade-tape-row ${tr.side === "buy" ? "is-buy" : "is-sell"}`}
                  >
                    <span>{tr.side === "buy" ? t("Buy") : t("Sell")}</span>
                    <span>{formatMarketPrice(tr.price)}</span>
                    <span>{tr.size.toFixed(3)}</span>
                  </div>
                ))}
            </div>
          )}
        </div>
      )}

      {effectiveTab === "composite" && (
        <CompositeTabView
          t={t}
          composite={composite}
          loading={paneLoading}
          error={paneError}
          offline={core.mode !== "ready"}
        />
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

      {effectiveTab === "intel" && (
        <MarketIntelPanel
          venue={candleVenue}
          symbol={symbol}
          reloadNonce={reloadNonce}
          cohorts={cohorts}
          macro={macro}
          seriesId={seriesId}
          onSelectSeries={setSeriesId}
          cikDraft={cikDraft}
          onCikDraftChange={setCikDraft}
          onCommitCIK={commitCIK}
          secFilings={secFilings}
          onSelectSymbol={onSelectSymbol}
        />
      )}
    </aside>
  );
}
