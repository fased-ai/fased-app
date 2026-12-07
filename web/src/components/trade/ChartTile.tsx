import { useEffect, useMemo, useRef, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import {
  CandlestickChart,
  ChevronDown,
  ExternalLink,
  Layers,
  Pencil,
  SlidersHorizontal,
  Trash2,
  X,
  Zap,
} from "../../icons";
import type { CrosshairBus, FasedStreamClient } from "../../stream-store";
import {
  evaluateLabIndicator,
  type LabScript,
  type PaperPosition,
  type ScriptPlotSeries,
  type ScriptSignalMarker,
} from "../../quantlab-desk";
import {
  baseAssetFromSymbol,
  CANDLE_STYLES,
  CHART_INTERVALS,
  fetchCandles,
  fetchCrossExchangeComposite,
  fetchFootprint,
  fetchLiquidations,
  fetchOptionsGEX,
  fetchOrderbookHeatmap,
  fetchTPOProfile,
  formatCompactVolume,
  formatMarketPrice,
  venueDisplayName,
  type Candle,
  type CandleStyle,
  type ChartDrawing,
  type ChartTileConfig,
  type CompositePoint,
  type DrawingToolMode,
  type FootprintBar,
  type FootprintSeries,
  type LiquidationEvent,
  type OptionsGEXSnapshot,
  type OrderbookHeatmap,
  type PaperOrderPreview,
  type TPOSessionProfile,
} from "../../market-data";
import {
  buildChartEventPins,
  formatRelativeTime,
  matchEventsForSymbol,
  type ChartEventPin,
  type IntelEvent,
} from "../../news";
import type { TradeOrderPlan } from "../../trade-engine";
import {
  FasedChartAdapter,
  type ChartAdapterHandle,
} from "./FasedChartAdapter";
import { FootprintCanvas } from "./OrderflowPane";

type TileMenu = "symbol" | "style" | "tools" | "layers" | "indicators" | null;

export function ChartTile({
  tile,
  active,
  enabledVenues,
  drawings,
  paperOrders,
  streamClient,
  crosshairBus,
  syncCrosshair = true,
  labScripts = [],
  deskPositions = [],
  tradePlans = [],
  intelEvents = [],
  showEvents = true,
  onSelect,
  onChangeTile,
  onAddDrawing,
  onAddPaperOrder,
  onClearOverlays,
  onOpenNewsEvent,
  onCreateTaskFromEvent,
}: {
  tile: ChartTileConfig;
  active: boolean;
  enabledVenues?: string[];
  drawings?: ChartDrawing[];
  paperOrders?: PaperOrderPreview[];
  streamClient?: FasedStreamClient;
  crosshairBus?: CrosshairBus;
  syncCrosshair?: boolean;
  labScripts?: LabScript[];
  deskPositions?: PaperPosition[];
  tradePlans?: TradeOrderPlan[];
  intelEvents?: IntelEvent[];
  showEvents?: boolean;
  onSelect: () => void;
  onChangeTile: (next: ChartTileConfig) => void;
  onAddDrawing?: (d: ChartDrawing) => void;
  onAddPaperOrder?: (o: PaperOrderPreview) => void;
  onClearOverlays?: () => void;
  onOpenNewsEvent?: (eventId: string) => void;
  onCreateTaskFromEvent?: (ev: IntelEvent) => void;
}) {
  const { t } = useUI();
  const core = useCore();
  const [symbolDraft, setSymbolDraft] = useState(tile.symbol);
  const [venueDraft, setVenueDraft] = useState(tile.venue);
  const [candles, setCandles] = useState<Candle[]>([]);
  const [footprint, setFootprint] = useState<FootprintSeries | null>(null);
  const [sourceLabel, setSourceLabel] = useState("loading");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [tool, setTool] = useState<DrawingToolMode>("none");
  const [openMenu, setOpenMenu] = useState<TileMenu>(null);
  const [selectedPin, setSelectedPin] = useState<ChartEventPin | null>(null);
  const [scriptTimes, setScriptTimes] = useState<number[]>([]);
  const [scriptPlots, setScriptPlots] = useState<ScriptPlotSeries[]>([]);
  const [scriptSignals, setScriptSignals] = useState<ScriptSignalMarker[]>([]);
  const [heatmap, setHeatmap] = useState<OrderbookHeatmap | null>(null);
  const [tpoProfile, setTpoProfile] = useState<TPOSessionProfile | null>(null);
  const [liquidations, setLiquidations] = useState<LiquidationEvent[]>([]);
  const [compositeHistory, setCompositeHistory] = useState<CompositePoint[]>(
    [],
  );
  const [optionsGex, setOptionsGex] = useState<OptionsGEXSnapshot | null>(null);

  const showHeatmap = Boolean(tile.overlays?.heatmap);
  const showTPO = Boolean(tile.overlays?.tpo);
  const showLiquidations = Boolean(tile.overlays?.liquidations);
  const showCompositePane = Boolean(tile.overlays?.compositePane);
  const showOptionsGex = Boolean(tile.overlays?.optionsGex);
  const activeLayerCount =
    (showHeatmap ? 1 : 0) +
    (showTPO ? 1 : 0) +
    (showLiquidations ? 1 : 0) +
    (showCompositePane ? 1 : 0) +
    (showOptionsGex ? 1 : 0);
  const baseAsset = useMemo(
    () => baseAssetFromSymbol(tile.symbol),
    [tile.symbol],
  );

  const headerRef = useRef<HTMLElement | null>(null);
  const chartHandleRef = useRef<ChartAdapterHandle | null>(null);
  const priceTextRef = useRef<HTMLElement | null>(null);
  const volTextRef = useRef<HTMLSpanElement | null>(null);

  const filteredEnabled = (enabledVenues ?? []).filter(
    (v) => v === "hyperliquid" || v === "solana" || v === "custom",
  );
  const baseVenues =
    filteredEnabled.length > 0
      ? filteredEnabled
      : ["hyperliquid", "solana", "custom"];
  const venueList = baseVenues.includes(tile.venue)
    ? baseVenues
    : [tile.venue, ...baseVenues];
  const activeDrawings = drawings ?? tile.drawings;
  const activeOrders = paperOrders ?? tile.paperOrders;
  const overlayCount = activeDrawings.length + activeOrders.length;
  const seriesKey = `${tile.venue}:${tile.symbol}:${tile.interval}:${tile.style}`;
  const isFootprint = tile.style === "footprint";

  useEffect(() => {
    setSymbolDraft(tile.symbol);
    setVenueDraft(tile.venue);
  }, [tile.symbol, tile.venue]);

  useEffect(() => {
    if (!openMenu) return;
    const onDocDown = (e: Event) => {
      if (!headerRef.current?.contains(e.target as Node)) setOpenMenu(null);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpenMenu(null);
    };
    document.addEventListener("pointerdown", onDocDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDocDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [openMenu]);

  useEffect(() => {
    setCandles([]);
    setFootprint(null);
    setError("");
    if (core.mode !== "ready") {
      setLoading(false);
      setSourceLabel("offline");
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    setLoading(true);
    setSourceLabel("loading");

    if (isFootprint) {
      fetchFootprint(
        core,
        tile.venue,
        tile.symbol,
        tile.interval,
        24,
        controller.signal,
      )
        .then((res) => {
          if (!mounted) return;
          setFootprint(res);
          setLoading(false);
          setSourceLabel(
            res.fixture ? t("Preview") : venueDisplayName(tile.venue),
          );
        })
        .catch((err) => {
          if (!mounted || controller.signal.aborted) return;
          setLoading(false);
          setError(
            err instanceof Error ? err.message : "Failed to load footprint",
          );
        });
    } else {
      fetchCandles(
        core,
        tile.venue,
        tile.symbol,
        tile.interval,
        tile.style,
        160,
        controller.signal,
      )
        .then((res) => {
          if (!mounted) return;
          setCandles(res.candles);
          setLoading(false);
          setSourceLabel(
            res.fixture ? t("Preview") : venueDisplayName(tile.venue),
          );
        })
        .catch((err) => {
          if (!mounted || controller.signal.aborted) return;
          setLoading(false);
          setError(
            err instanceof Error ? err.message : "Failed to load candles",
          );
        });
    }

    return () => {
      mounted = false;
      controller.abort();
    };
  }, [
    core.mode,
    core.request,
    tile.venue,
    tile.symbol,
    tile.interval,
    tile.style,
    isFootprint,
  ]);

  useEffect(() => {
    if (!streamClient || core.mode !== "ready") return;
    if (isFootprint) {
      return streamClient.subscribe(
        `footprint:${tile.venue}:${tile.symbol}:${tile.interval}`,
        (msg) => {
          const bar = msg.payload as FootprintBar | undefined;
          if (!bar || typeof bar.time !== "number") return;
          setFootprint((prev) => {
            if (!prev) return prev;
            const bars = [...prev.bars];
            const idx = bars.findIndex((b) => b.time === bar.time);
            if (idx >= 0) bars[idx] = bar;
            else bars.push(bar);
            return { ...prev, bars: bars.slice(-48) };
          });
        },
      );
    }
    const topic = `candle:${tile.venue}:${tile.symbol}:${tile.interval}:${tile.style}`;
    return streamClient.subscribe(topic, (msg) => {
      const payload = msg.payload as
        Candle | { candles?: Candle[] } | undefined;
      if (!payload) return;
      if ("candles" in payload && Array.isArray(payload.candles)) {
        if (payload.candles.length > 0) setCandles(payload.candles);
        return;
      }
      if ("close" in payload && typeof payload.close === "number") {
        chartHandleRef.current?.updateCandle(payload);
        if (priceTextRef.current) {
          priceTextRef.current.textContent = formatMarketPrice(payload.close);
        }
        if (volTextRef.current) {
          volTextRef.current.textContent = `${t("Vol")} ${formatCompactVolume(payload.volume)}`;
        }
      }
    });
  }, [
    streamClient,
    core.mode,
    tile.venue,
    tile.symbol,
    tile.interval,
    tile.style,
    isFootprint,
    t,
  ]);

  useEffect(() => {
    if (!tile.scriptId || core.mode !== "ready" || isFootprint) {
      setScriptTimes([]);
      setScriptPlots([]);
      setScriptSignals([]);
      return;
    }
    let cancelled = false;
    void evaluateLabIndicator(core, {
      scriptId: tile.scriptId,
      venue: tile.venue,
      symbol: tile.symbol,
      interval: tile.interval,
      limit: 160,
    })
      .then((res) => {
        if (cancelled) return;
        setScriptTimes(res.times ?? []);
        setScriptPlots(res.plots ?? []);
        setScriptSignals(res.signals ?? []);
      })
      .catch(() => {
        if (cancelled) return;
        setScriptTimes([]);
        setScriptPlots([]);
        setScriptSignals([]);
      });
    return () => {
      cancelled = true;
    };
  }, [
    core.mode,
    core.request,
    tile.scriptId,
    tile.venue,
    tile.symbol,
    tile.interval,
    isFootprint,
  ]);

  useEffect(() => {
    if (core.mode !== "ready" || !showHeatmap || isFootprint) {
      setHeatmap(null);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    fetchOrderbookHeatmap(core, tile.venue, tile.symbol, 48, controller.signal)
      .then((res) => {
        if (mounted) setHeatmap(res);
      })
      .catch(() => {
        if (mounted) setHeatmap(null);
      });
    return () => {
      mounted = false;
      controller.abort();
    };
  }, [
    core.mode,
    core.request,
    showHeatmap,
    isFootprint,
    tile.venue,
    tile.symbol,
  ]);

  useEffect(() => {
    if (core.mode !== "ready" || !showTPO || isFootprint) {
      setTpoProfile(null);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    fetchTPOProfile(core, tile.venue, tile.symbol, "30m", 48, controller.signal)
      .then((res) => {
        if (mounted) setTpoProfile(res);
      })
      .catch(() => {
        if (mounted) setTpoProfile(null);
      });
    return () => {
      mounted = false;
      controller.abort();
    };
  }, [core.mode, core.request, showTPO, isFootprint, tile.venue, tile.symbol]);

  useEffect(() => {
    if (!showLiquidations || isFootprint || core.mode !== "ready") {
      setLiquidations([]);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    fetchLiquidations(core, baseAsset, "", 80, controller.signal)
      .then((rows) => {
        if (mounted) setLiquidations(rows);
      })
      .catch(() => {
        if (mounted) setLiquidations([]);
      });
    let unsub: (() => void) | undefined;
    if (streamClient && core.mode === "ready") {
      unsub = streamClient.subscribe(`liquidation:${baseAsset}`, (msg) => {
        const ev = msg.payload as LiquidationEvent | undefined;
        if (!ev || typeof ev.price !== "number") return;
        setLiquidations((prev) => [...prev.slice(-79), ev]);
      });
    }
    return () => {
      mounted = false;
      controller.abort();
      unsub?.();
    };
  }, [
    core.mode,
    core.request,
    streamClient,
    showLiquidations,
    isFootprint,
    baseAsset,
  ]);

  useEffect(() => {
    if (core.mode !== "ready" || !showCompositePane || isFootprint) {
      setCompositeHistory([]);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    fetchCrossExchangeComposite(core, baseAsset, 3600, controller.signal)
      .then((snap) => {
        if (mounted) setCompositeHistory(snap.history ?? []);
      })
      .catch(() => {
        if (mounted) setCompositeHistory([]);
      });
    let unsub: (() => void) | undefined;
    if (streamClient && core.mode === "ready") {
      unsub = streamClient.subscribe(`composite:${baseAsset}`, (msg) => {
        const snap = msg.payload as { history?: CompositePoint[] } | undefined;
        if (snap && Array.isArray(snap.history) && snap.history.length > 0) {
          setCompositeHistory(snap.history);
        }
      });
    }
    return () => {
      mounted = false;
      controller.abort();
      unsub?.();
    };
  }, [
    core.mode,
    core.request,
    streamClient,
    showCompositePane,
    isFootprint,
    baseAsset,
  ]);

  useEffect(() => {
    if (core.mode !== "ready" || !showOptionsGex || isFootprint) {
      setOptionsGex(null);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    fetchOptionsGEX(core, baseAsset, "all", controller.signal)
      .then((snap) => {
        if (mounted) setOptionsGex(snap);
      })
      .catch(() => {
        if (mounted) setOptionsGex(null);
      });
    return () => {
      mounted = false;
      controller.abort();
    };
  }, [core.mode, core.request, showOptionsGex, isFootprint, baseAsset]);

  function toggleOverlay(
    key: "heatmap" | "tpo" | "liquidations" | "compositePane" | "optionsGex",
  ) {
    const cur = tile.overlays ?? {};
    onChangeTile({
      ...tile,
      overlays: {
        ...cur,
        [key]: !cur[key],
      },
    });
  }

  const latest = useMemo(() => {
    if (isFootprint) {
      const bar = footprint?.bars?.[footprint.bars.length - 1];
      return bar ? { close: bar.close, volume: bar.volume } : null;
    }
    return candles[candles.length - 1] ?? null;
  }, [candles, footprint, isFootprint]);

  const matchedPins = useMemo(
    () =>
      showEvents && intelEvents.length > 0
        ? buildChartEventPins(
            candles,
            matchEventsForSymbol(intelEvents, tile.symbol),
          )
        : [],
    [candles, intelEvents, showEvents, tile.symbol],
  );

  function applySymbolForm(e: React.FormEvent) {
    e.preventDefault();
    const clean = symbolDraft.trim();
    if (clean) {
      onChangeTile({ ...tile, venue: venueDraft, symbol: clean });
    }
    setOpenMenu(null);
  }

  return (
    <article
      className={`trade-tile ${active ? "is-active" : ""}`}
      data-testid={`chart-tile-${tile.id}`}
      onMouseDown={onSelect}
    >
      <header className="trade-tile-bar" ref={headerRef}>
        <div className="trade-tile-menu-anchor">
          <button
            type="button"
            className="trade-symbol-pill"
            data-symbol={tile.symbol}
            aria-expanded={openMenu === "symbol"}
            onClick={() =>
              setOpenMenu((m) => (m === "symbol" ? null : "symbol"))
            }
          >
            <strong>{tile.symbol}</strong>
            <span>{venueDisplayName(tile.venue)}</span>
            <ChevronDown size={12} aria-hidden="true" />
          </button>
          {openMenu === "symbol" && (
            <form className="trade-tile-popover" onSubmit={applySymbolForm}>
              <div
                className="wt-venue-chips"
                role="group"
                aria-label={t("Venue")}
              >
                {venueList.map((v) => (
                  <button
                    key={v}
                    type="button"
                    className={`trade-mini-btn ${venueDraft === v ? "is-selected" : ""}`}
                    onClick={() => setVenueDraft(v)}
                  >
                    {venueDisplayName(v)}
                  </button>
                ))}
              </div>
              <input
                aria-label={t("Symbol")}
                value={symbolDraft}
                onChange={(e) => setSymbolDraft(e.target.value)}
                autoFocus
              />
              <button type="submit" className="wt-btn-rose-sm">
                {t("Open")}
              </button>
            </form>
          )}
        </div>

        <div
          className="trade-interval-pills"
          role="group"
          aria-label={t("Interval")}
        >
          {CHART_INTERVALS.map((iv) => (
            <button
              key={iv}
              type="button"
              className={`trade-mini-btn ${tile.interval === iv ? "is-selected" : ""}`}
              aria-pressed={tile.interval === iv}
              onClick={() => onChangeTile({ ...tile, interval: iv })}
            >
              {iv}
            </button>
          ))}
        </div>

        <div className="trade-tile-icon-group">
          <div className="trade-tile-menu-anchor">
            <button
              type="button"
              className={`icon-button ${openMenu === "style" || isFootprint ? "is-selected" : ""}`}
              aria-label={t("Style")}
              title={t("Style")}
              onClick={() =>
                setOpenMenu((m) => (m === "style" ? null : "style"))
              }
            >
              <CandlestickChart size={14} aria-hidden="true" />
            </button>
            {openMenu === "style" && (
              <div className="trade-tile-popover is-list">
                {CANDLE_STYLES.map((st) => (
                  <button
                    key={st.id}
                    type="button"
                    className={tile.style === st.id ? "is-selected" : ""}
                    onClick={() => {
                      onChangeTile({ ...tile, style: st.id as CandleStyle });
                      setOpenMenu(null);
                    }}
                  >
                    {t(st.label)}
                  </button>
                ))}
              </div>
            )}
          </div>

          <div className="trade-tile-menu-anchor">
            <button
              type="button"
              className={`icon-button ${tool !== "none" ? "is-selected" : ""}`}
              aria-label={t("Drawing tool")}
              title={t("Drawing tool")}
              onClick={() =>
                setOpenMenu((m) => (m === "tools" ? null : "tools"))
              }
            >
              <Pencil size={14} aria-hidden="true" />
            </button>
            {openMenu === "tools" && (
              <div className="trade-tile-popover is-list">
                {(
                  [
                    { id: "none", label: "Cursor" },
                    { id: "hline", label: "H-Line" },
                    { id: "trendline", label: "Trendline" },
                    { id: "fib", label: "Fibonacci" },
                  ] as const
                ).map((item) => (
                  <button
                    key={item.id}
                    type="button"
                    className={tool === item.id ? "is-selected" : ""}
                    onClick={() => {
                      setTool(item.id);
                      setOpenMenu(null);
                    }}
                  >
                    {t(item.label)}
                  </button>
                ))}
              </div>
            )}
          </div>

          {!isFootprint && (
            <div className="trade-tile-menu-anchor">
              <button
                type="button"
                className={`icon-button ${activeLayerCount > 0 ? "is-selected" : ""}`}
                aria-label={t("Orderflow layers")}
                title={t("Orderflow layers")}
                data-testid={`chart-layers-btn-${tile.id}`}
                onClick={() =>
                  setOpenMenu((m) => (m === "layers" ? null : "layers"))
                }
              >
                <Layers size={14} aria-hidden="true" />
              </button>
              {openMenu === "layers" && (
                <div
                  className="trade-tile-popover is-list"
                  data-testid={`chart-layers-menu-${tile.id}`}
                >
                  {(
                    [
                      { key: "heatmap", label: "Heatmap", active: showHeatmap },
                      { key: "tpo", label: "TPO Profile", active: showTPO },
                      {
                        key: "liquidations",
                        label: "Liquidations",
                        active: showLiquidations,
                      },
                      {
                        key: "compositePane",
                        label: "Composite Flow",
                        active: showCompositePane,
                      },
                      {
                        key: "optionsGex",
                        label: "Options GEX",
                        active: showOptionsGex,
                      },
                    ] as const
                  ).map((item) => (
                    <button
                      key={item.key}
                      type="button"
                      className={item.active ? "is-selected" : ""}
                      onClick={() => toggleOverlay(item.key)}
                    >
                      {t(item.label)}
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}

          {labScripts.length > 0 && (
            <div className="trade-tile-menu-anchor">
              <button
                type="button"
                className={`icon-button ${tile.scriptId ? "is-selected" : ""}`}
                aria-label={t("Indicator script")}
                title={t("Indicator script")}
                data-script-id={tile.scriptId ?? ""}
                onClick={() =>
                  setOpenMenu((m) => (m === "indicators" ? null : "indicators"))
                }
              >
                <SlidersHorizontal size={14} aria-hidden="true" />
              </button>
              {openMenu === "indicators" && (
                <div className="trade-tile-popover is-list">
                  <button
                    type="button"
                    className={!tile.scriptId ? "is-selected" : ""}
                    onClick={() => {
                      onChangeTile({ ...tile, scriptId: undefined });
                      setOpenMenu(null);
                    }}
                  >
                    {t("None")}
                  </button>
                  {labScripts.map((sc) => (
                    <button
                      key={sc.id}
                      type="button"
                      className={tile.scriptId === sc.id ? "is-selected" : ""}
                      onClick={() => {
                        onChangeTile({ ...tile, scriptId: sc.id });
                        setOpenMenu(null);
                      }}
                    >
                      {sc.name}
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}

          {overlayCount > 0 && (
            <button
              type="button"
              className="icon-button"
              aria-label={t("Clear drawings")}
              title={t("Clear drawings")}
              onClick={() => {
                if (onClearOverlays) onClearOverlays();
                else onChangeTile({ ...tile, drawings: [], paperOrders: [] });
              }}
            >
              <Trash2 size={14} aria-hidden="true" />
            </button>
          )}
        </div>
      </header>

      <div className="trade-ohlc-strip">
        {latest ? (
          <>
            <span>
              <strong ref={priceTextRef}>
                {formatMarketPrice(latest.close)}
              </strong>
            </span>
            <span ref={volTextRef}>
              {t("Vol")} {formatCompactVolume(latest.volume)}
            </span>
            {sourceLabel && (
              <span className="trade-source-pill">{sourceLabel}</span>
            )}
            {isFootprint && (
              <span className="trade-source-pill">{t("Footprint")}</span>
            )}
            {showTPO && tpoProfile && tpoProfile.poc > 0 && (
              <span className="trade-source-pill mono">
                POC {formatMarketPrice(tpoProfile.poc)}
              </span>
            )}
            {showLiquidations && liquidations.length > 0 && (
              <span className="trade-source-pill mono">
                {t("Liquidations")} {liquidations.length}
              </span>
            )}
            {showOptionsGex && optionsGex?.supported && (
              <span className="trade-source-pill mono">
                GEX {formatMarketPrice(optionsGex.gammaFlip)} · IV{" "}
                {optionsGex.atmIv.toFixed(1)}%
              </span>
            )}
            {overlayCount > 0 && (
              <span>
                {overlayCount === 1
                  ? t("1 overlay")
                  : `${overlayCount} ${t("overlays")}`}
              </span>
            )}
            {matchedPins.length > 0 && (
              <button
                type="button"
                className={`trade-source-pill is-clickable ${selectedPin ? "is-selected" : ""}`}
                data-testid={`chart-pins-${tile.id}`}
                onClick={(e) => {
                  e.stopPropagation();
                  setSelectedPin((prev) =>
                    prev ? null : (matchedPins[matchedPins.length - 1] ?? null),
                  );
                }}
              >
                {matchedPins.length} {t("pins")}
              </button>
            )}
          </>
        ) : (
          <span>
            {error
              ? error
              : loading
                ? t("Loading")
                : core.mode !== "ready"
                  ? t("Offline")
                  : t("Unavailable")}
          </span>
        )}
      </div>

      <div className="trade-tile-canvas">
        {selectedPin && (
          <div
            className="trade-catalyst-popover"
            data-testid={`chart-catalyst-popover-${tile.id}`}
            role="dialog"
            aria-label={t("Catalyst details")}
            onClick={(e) => e.stopPropagation()}
          >
            <div className="trade-catalyst-head">
              <div className="trade-catalyst-badges">
                <span
                  className={`trade-source-pill ${
                    selectedPin.sentiment === "bullish"
                      ? "is-ok"
                      : selectedPin.sentiment === "bearish"
                        ? "is-danger"
                        : ""
                  }`}
                >
                  {t(
                    selectedPin.sentiment === "bullish"
                      ? "Bullish"
                      : selectedPin.sentiment === "bearish"
                        ? "Bearish"
                        : "Neutral",
                  )}
                </span>
                <span className="trade-source-pill mono">
                  {`${Math.round(selectedPin.urgency * 100)}%`}
                </span>
                {typeof selectedPin.confidence === "number" &&
                  selectedPin.confidence > 0 && (
                    <span className="trade-source-pill mono">
                      {`${t("Confidence")} ${Math.round(selectedPin.confidence * 100)}%`}
                    </span>
                  )}
                {selectedPin.sourceName && (
                  <span className="subtle">{selectedPin.sourceName}</span>
                )}
                {selectedPin.publishedAt ? (
                  <span className="subtle mono">
                    {formatRelativeTime(selectedPin.publishedAt)}
                  </span>
                ) : null}
              </div>
              <button
                type="button"
                className="icon-button"
                aria-label={t("Close")}
                onClick={() => setSelectedPin(null)}
              >
                <X size={13} aria-hidden="true" />
              </button>
            </div>
            <strong className="trade-catalyst-title">
              {selectedPin.title}
            </strong>
            {selectedPin.summary && (
              <p className="trade-catalyst-summary">{selectedPin.summary}</p>
            )}
            {matchedPins.length > 1 && (
              <div className="trade-catalyst-pills">
                {matchedPins.slice(-5).map((p) => (
                  <button
                    key={p.eventId}
                    type="button"
                    className={`trade-mini-btn ${p.eventId === selectedPin.eventId ? "is-selected" : ""}`}
                    onClick={() => setSelectedPin(p)}
                  >
                    {p.label}
                  </button>
                ))}
              </div>
            )}
            <div className="trade-catalyst-actions">
              {onOpenNewsEvent && (
                <button
                  type="button"
                  className="trade-mini-btn is-selected"
                  onClick={() => {
                    onOpenNewsEvent(selectedPin.eventId);
                    setSelectedPin(null);
                  }}
                >
                  <ExternalLink size={12} aria-hidden="true" />
                  <span>{t("Open in News")}</span>
                </button>
              )}
              {onCreateTaskFromEvent && (
                <button
                  type="button"
                  className="trade-mini-btn"
                  onClick={() => {
                    const matchedEvt = intelEvents.find(
                      (ev) => ev.id === selectedPin.eventId,
                    );
                    if (matchedEvt) {
                      onCreateTaskFromEvent(matchedEvt);
                      setSelectedPin(null);
                    }
                  }}
                >
                  <Zap size={12} aria-hidden="true" />
                  <span>{t("Create Task")}</span>
                </button>
              )}
            </div>
          </div>
        )}
        {isFootprint ? (
          <FootprintCanvas
            bars={footprint?.bars ?? []}
            stepSize={footprint?.stepSize}
            focusedTime={null}
          />
        ) : (
          <FasedChartAdapter
            tileId={tile.id}
            seriesKey={seriesKey}
            candles={candles}
            tool={tool}
            drawings={activeDrawings}
            paperOrders={activeOrders}
            scriptTimes={scriptTimes}
            scriptPlots={scriptPlots}
            scriptSignals={scriptSignals}
            deskPositions={deskPositions}
            tradePlans={tradePlans}
            eventPins={matchedPins}
            heatmap={heatmap}
            tpoProfile={tpoProfile}
            liquidations={liquidations}
            compositeHistory={compositeHistory}
            optionsGex={optionsGex}
            showHeatmap={showHeatmap}
            showTPO={showTPO}
            showLiquidations={showLiquidations}
            showCompositePane={showCompositePane}
            showOptionsGex={showOptionsGex}
            crosshairBus={crosshairBus}
            syncCrosshair={syncCrosshair}
            onSelectEventPin={(pin) => setSelectedPin(pin)}
            onReadyHandle={(handle) => {
              chartHandleRef.current = handle;
            }}
            onAddDrawing={(d: ChartDrawing) => {
              if (onAddDrawing) onAddDrawing(d);
              else {
                onChangeTile({
                  ...tile,
                  drawings: [...tile.drawings, d].slice(-32),
                });
              }
            }}
            onAddPaperOrder={(o: PaperOrderPreview) => {
              if (onAddPaperOrder) onAddPaperOrder(o);
              else {
                onChangeTile({
                  ...tile,
                  paperOrders: [...tile.paperOrders, o].slice(-16),
                });
              }
            }}
          />
        )}
      </div>
    </article>
  );
}
