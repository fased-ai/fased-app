import {
  lazy,
  Suspense,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";
import { safeHttpsHref, type AgentV2CoreClient } from "../../agents-v2";
import {
  Activity,
  BarChart3,
  Calendar,
  CandlestickChart,
  ExternalLink,
  Layers,
  MessageSquare,
  Play,
  ShieldCheck,
  SlidersHorizontal,
  Sparkles,
  TrendingUp,
  Zap,
} from "../../icons";
import {
  DEFAULT_WATCHLIST_ITEMS,
  fetchEconomicCalendar,
  fetchInstruments,
  fetchPerpsMatrix,
  fetchScreenerHeatmap,
  fetchSeasonality,
  fetchWatchlists,
  inferWatchlistSection,
  type EconomicCalendarSnapshot,
  type Instrument,
  type MarketRequestClient,
  type PerpsMatrixSnapshot,
  type ScreenerHeatmapSnapshot,
  type SeasonalitySnapshot,
  type WatchlistItem,
} from "../../market-data";
import {
  baseTickerFromSymbol,
  eventMatchesTopic,
  formatCatalystLabel,
  formatCompactUSD,
  formatMarketEndDate,
  formatProbPct,
  formatRelativeTime,
  formatSignedDeltaPct,
  formatSignedPct,
  newsPriorityLabel,
  venueDisplayName,
  type IntelEvent,
  type IntelMapSummary,
  type MatchedPredictionMarket,
  type NewsAnalysis,
  type PredictionArbitrage,
  type PredictionList,
  type PredictionMarket,
  type PulseSnapshot,
} from "../../news";
import {
  listUniversalTasks,
  runUniversalTaskNow,
  type UniversalTask,
} from "../../tasks";
import { buildStrategyWorkflowGraph } from "../trade/strategy-workflow-templates";
import { AssetCatalystMatrix } from "./AssetCatalystMatrix";
import { MarketSentimentTreemap } from "./MarketSentimentTreemap";
import { NarrativeVelocityScatter } from "./NarrativeVelocityScatter";
import {
  deduplicateHeadlines,
  type DeduplicatedHeadline,
} from "./NewsHeadlineDedupe";
import { NewsLiveTvPanel } from "./NewsLiveTvPanel";
import { NewsReactionSparkline } from "./NewsReactionSparkline";
import { NewsRegimeGauge } from "./NewsRegimeGauge";
import { NewsSituationMap } from "./NewsSituationMap";
import { StoryImpactGraph } from "./StoryImpactGraph";
import type { NewsDockPaneId } from "./NewsFreeformDock";
import type {
  PredictionVenueFilter,
  SentimentPulseSummary,
} from "./NewsReaderPane";

const LazyNewsFreeformDock = lazy(() => import("./NewsFreeformDock"));
const LAYOUT_MODE_KEY = "fased.news.layout.mode.v1";

function readLayoutMode(): "command" | "freeform" {
  try {
    return localStorage.getItem(LAYOUT_MODE_KEY) === "freeform"
      ? "freeform"
      : "command";
  } catch {
    return "command";
  }
}

export type TerminalLens =
  "all" | "markets" | "crypto" | "macro" | "equities" | "commodities" | "geo";

export type TerminalPanelId =
  | "matrix"
  | "scatter"
  | "watchlist"
  | "predictions"
  | "livetv"
  | "pulse"
  | "calendar"
  | "screener"
  | "workflows";

const PANEL_PREFS_KEY = "fased.news.terminal.panels.v1";

const DEFAULT_PANELS: Record<TerminalPanelId, boolean> = {
  matrix: true,
  scatter: true,
  watchlist: true,
  predictions: true,
  livetv: true,
  pulse: true,
  calendar: true,
  screener: true,
  workflows: true,
};

function readPanelPrefs(): Record<TerminalPanelId, boolean> {
  try {
    const raw = localStorage.getItem(PANEL_PREFS_KEY);
    if (!raw) return { ...DEFAULT_PANELS };
    const parsed = JSON.parse(raw) as Partial<Record<TerminalPanelId, boolean>>;
    return { ...DEFAULT_PANELS, ...parsed };
  } catch {
    return { ...DEFAULT_PANELS };
  }
}

function defaultWatchlistItems(): WatchlistItem[] {
  return DEFAULT_WATCHLIST_ITEMS.map((item) => ({
    ...item,
    section: inferWatchlistSection(item.venue, item.symbol, item.section),
  }));
}

function formatPriceSmart(px?: number): string {
  if (typeof px !== "number" || !Number.isFinite(px) || px <= 0) return "—";
  if (px >= 1000) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 1 })}`;
  }
  if (px >= 1) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 3 })}`;
  }
  return `$${px.toPrecision(4)}`;
}

function formatCalTime(unixSec: number): string {
  if (!unixSec) return "";
  const d = new Date(unixSec * 1000);
  return d.toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

export interface NewsCommandTerminalProps {
  core: MarketRequestClient & AgentV2CoreClient;
  t: (key: string) => string;
  mapSummary: IntelMapSummary | null;
  events: IntelEvent[];
  selectedEvent: IntelEvent | null;
  selectedAnalysis: NewsAnalysis | null;
  analyzingStory: boolean;
  matchedMarkets: MatchedPredictionMarket[];
  pulseSnapshot: PulseSnapshot | null;
  sentimentPulse: SentimentPulseSummary;
  predictions: PredictionList | null;
  predVenue: PredictionVenueFilter;
  sentimentText: (s: string) => string;
  sentimentTone: (s: string) => string;
  onSelectPredVenue: (v: PredictionVenueFilter) => void;
  onSelectEventId: (id: string) => void;
  onOpenTickerChart: (
    symbol: string,
    sentiment?: string,
    venue?: string,
  ) => void;
  onQuickTrade?: (opts: {
    symbol: string;
    venue?: string;
    sentiment?: string;
    label?: string;
    headline?: string;
    publishedAt?: number;
    markPrice?: number;
    change24hPct?: number;
  }) => void;
  onTradeMarket: (market: PredictionMarket) => void;
  onAskAgent: (ev: IntelEvent) => void;
  onAnalyzeEvent: (ev: IntelEvent) => void;
  onCreateAlertFromEvent: (ev: IntelEvent) => void;
  onCreateTaskFromArbitrage: (arb: PredictionArbitrage) => void;
  onLaunchDeskBrief: (headlines: IntelEvent[]) => void;
  onOpenStreamsModal: () => void;
  onNavigateTasks: () => void;
  onOpenFullWire: () => void;
}

const LENS_ITEMS: ReadonlyArray<{ id: TerminalLens; label: string }> = [
  { id: "all", label: "All" },
  { id: "markets", label: "Markets" },
  { id: "crypto", label: "Crypto" },
  { id: "macro", label: "Macro" },
  { id: "equities", label: "Equities & AI" },
  { id: "commodities", label: "Commodities" },
  { id: "geo", label: "Geo" },
];

const PANEL_LABELS: ReadonlyArray<{ id: TerminalPanelId; label: string }> = [
  { id: "matrix", label: "Asset × Catalyst Matrix" },
  { id: "scatter", label: "Narrative Velocity" },
  { id: "watchlist", label: "Tradable Watchlist" },
  { id: "predictions", label: "Live Predictions" },
  { id: "livetv", label: "Global Live TV" },
  { id: "pulse", label: "4D Pulse & Risk" },
  { id: "calendar", label: "Macro Calendar" },
  { id: "screener", label: "Screener & Seasonality" },
  { id: "workflows", label: "News Workflows" },
];

export function NewsCommandTerminal({
  core,
  t,
  mapSummary,
  events,
  selectedEvent,
  selectedAnalysis,
  analyzingStory,
  matchedMarkets,
  pulseSnapshot,
  sentimentPulse,
  predictions,
  predVenue,
  sentimentText,
  sentimentTone,
  onSelectPredVenue,
  onSelectEventId,
  onOpenTickerChart,
  onQuickTrade,
  onTradeMarket,
  onAskAgent,
  onAnalyzeEvent,
  onCreateAlertFromEvent,
  onCreateTaskFromArbitrage,
  onLaunchDeskBrief,
  onOpenStreamsModal,
  onNavigateTasks,
  onOpenFullWire,
}: NewsCommandTerminalProps) {
  const [lens, setLens] = useState<TerminalLens>("all");
  const [layoutMode, setLayoutMode] = useState<"command" | "freeform">(() =>
    readLayoutMode(),
  );
  const [freeformResetNonce, setFreeformResetNonce] = useState(0);
  const [panels, setPanels] = useState<Record<TerminalPanelId, boolean>>(() =>
    readPanelPrefs(),
  );

  function selectLayoutMode(mode: "command" | "freeform") {
    setLayoutMode(mode);
    setPanelMenuOpen(false);
    try {
      localStorage.setItem(LAYOUT_MODE_KEY, mode);
    } catch {}
  }
  const [panelMenuOpen, setPanelMenuOpen] = useState(false);
  const [readerView, setReaderView] = useState<"summary" | "graph">("summary");
  const [expandedClusterId, setExpandedClusterId] = useState("");
  const [wlSection, setWlSection] = useState("All");
  const [screenerTab, setScreenerTab] = useState<"screener" | "seasonality">(
    "screener",
  );

  const [watchlistItems, setWatchlistItems] = useState<WatchlistItem[]>(() =>
    defaultWatchlistItems(),
  );
  const [instruments, setInstruments] = useState<Instrument[]>([]);
  const [calendar, setCalendar] = useState<EconomicCalendarSnapshot | null>(
    null,
  );
  const [screener, setScreener] = useState<ScreenerHeatmapSnapshot | null>(
    null,
  );
  const [perpsMatrix, setPerpsMatrix] = useState<PerpsMatrixSnapshot | null>(
    null,
  );
  const [seasonality, setSeasonality] = useState<SeasonalitySnapshot | null>(
    null,
  );
  const [newsTasks, setNewsTasks] = useState<UniversalTask[]>([]);
  const [runningTaskId, setRunningTaskId] = useState("");

  function togglePanel(id: TerminalPanelId) {
    setPanels((prev) => {
      const next = { ...prev, [id]: !prev[id] };
      try {
        localStorage.setItem(PANEL_PREFS_KEY, JSON.stringify(next));
      } catch {}
      return next;
    });
  }

  function resetPanels() {
    const next = { ...DEFAULT_PANELS };
    setPanels(next);
    try {
      localStorage.setItem(PANEL_PREFS_KEY, JSON.stringify(next));
    } catch {}
  }

  // Hydrate multi-asset quotes, macro calendar, screener/funding, seasonality, and news workflows.
  useEffect(() => {
    if (core.mode !== "ready") return;
    const controller = new AbortController();
    let active = true;
    void Promise.all([
      fetchInstruments(core, "hyperliquid", controller.signal).catch(() => []),
      fetchInstruments(core, "lighter", controller.signal).catch(() => []),
      fetchWatchlists(core, controller.signal).catch(() => []),
      fetchEconomicCalendar(core, 7, controller.signal).catch(() => null),
      fetchScreenerHeatmap(core, controller.signal).catch(() => null),
      fetchPerpsMatrix(core, 12, controller.signal).catch(() => null),
      fetchSeasonality(core, "hyperliquid", "BTC", controller.signal).catch(
        () => null,
      ),
      listUniversalTasks(core, { goal: "news", limit: 8 }).catch(() => []),
    ]).then(([hlInst, ltInst, wls, cal, scr, perps, seas, tasks]) => {
      if (!active) return;
      setInstruments([...hlInst, ...ltInst]);
      const synced = wls.find((w) => w.items && w.items.length > 0)?.items;
      if (synced && synced.length > 0) {
        setWatchlistItems(
          synced.map((item) => ({
            ...item,
            section: inferWatchlistSection(
              item.venue,
              item.symbol,
              item.section,
            ),
          })),
        );
      }
      if (cal) setCalendar(cal);
      if (scr) setScreener(scr);
      if (perps) setPerpsMatrix(perps);
      if (seas) setSeasonality(seas);
      setNewsTasks(tasks);
    });
    return () => {
      active = false;
      controller.abort();
    };
  }, [core]);

  const lensEvents = useMemo(() => {
    if (lens === "all") return events;
    return events.filter((ev) => eventMatchesTopic(ev, lens));
  }, [events, lens]);

  const lensFilterSymbols = useMemo<Set<string> | undefined>(() => {
    if (lens === "all" || lens === "markets") return undefined;
    const set = new Set<string>();
    for (const item of watchlistItems) {
      const sec = (item.section || "").toLowerCase();
      const base = baseTickerFromSymbol(item.symbol);
      if (!base) continue;
      if (lens === "crypto" && sec === "crypto") set.add(base);
      else if (lens === "equities" && (sec === "stocks" || sec === "indices"))
        set.add(base);
      else if (
        lens === "commodities" &&
        (sec === "commodities" || sec === "forex")
      )
        set.add(base);
      else if (
        lens === "macro" &&
        (sec === "indices" ||
          sec === "forex" ||
          base === "GOLD" ||
          base === "BTC")
      ) {
        set.add(base);
      } else if (
        lens === "geo" &&
        (sec === "commodities" ||
          sec === "forex" ||
          base === "GOLD" ||
          base === "USOIL" ||
          base === "BTC")
      ) {
        set.add(base);
      }
    }
    for (const ev of lensEvents) {
      for (const tk of ev.tickers ?? []) {
        const base = baseTickerFromSymbol(tk);
        if (base) set.add(base);
      }
    }
    return set.size > 0 ? set : undefined;
  }, [lens, watchlistItems, lensEvents]);

  const dedupedHeadlines: DeduplicatedHeadline[] = useMemo(
    () => deduplicateHeadlines(lensEvents, 80),
    [lensEvents],
  );

  const activeEvent = useMemo<IntelEvent | null>(() => {
    if (selectedEvent && lensEvents.some((e) => e.id === selectedEvent.id)) {
      return selectedEvent;
    }
    return dedupedHeadlines[0]?.primary ?? selectedEvent;
  }, [selectedEvent, lensEvents, dedupedHeadlines]);

  // Sync lens -> Watchlist section automatically when user clicks Crypto/Equities/Commodities.
  const effectiveWlSection = useMemo(() => {
    if (wlSection !== "All") return wlSection;
    if (lens === "crypto") return "Crypto";
    if (lens === "equities") return "Stocks";
    if (lens === "commodities") return "Commodities";
    return "All";
  }, [wlSection, lens]);

  const wlSections = useMemo(() => {
    const set = new Set<string>(["All"]);
    for (const item of watchlistItems) {
      if (item.section) set.add(item.section);
    }
    return Array.from(set);
  }, [watchlistItems]);

  const instLookup = useMemo(() => {
    const map = new Map<string, Instrument>();
    for (const inst of instruments) {
      map.set(`${inst.venue.toLowerCase()}:${inst.symbol.toUpperCase()}`, inst);
      const base = baseTickerFromSymbol(inst.base || inst.symbol);
      if (base && !map.has(`*:${base}`)) {
        map.set(`*:${base}`, inst);
      }
    }
    return map;
  }, [instruments]);

  const visibleWatchlist = useMemo(() => {
    const list =
      effectiveWlSection === "All"
        ? watchlistItems
        : watchlistItems.filter((it) => it.section === effectiveWlSection);
    return list.slice(0, 14);
  }, [watchlistItems, effectiveWlSection]);

  const visibleMarkets = useMemo(() => {
    const all = predictions?.markets ?? [];
    if (!predVenue) return all.slice(0, 10);
    return all.filter((m) => m.venue.toLowerCase() === predVenue).slice(0, 10);
  }, [predictions, predVenue]);

  function handleTradeAsset(
    symbol: string,
    venue?: string,
    sentiment?: string,
    label?: string,
    headline?: string,
    publishedAt?: number,
    markPrice?: number,
    change24hPct?: number,
  ) {
    if (onQuickTrade) {
      const base = baseTickerFromSymbol(symbol);
      const cached =
        (venue
          ? instLookup.get(`${venue.toLowerCase()}:${symbol.toUpperCase()}`)
          : undefined) ?? instLookup.get(`*:${base}`);
      onQuickTrade({
        symbol,
        venue,
        sentiment,
        label,
        headline,
        publishedAt,
        markPrice: markPrice ?? cached?.markPrice,
        change24hPct: change24hPct ?? cached?.change24hPct,
      });
      return;
    }
    onOpenTickerChart(symbol, sentiment, venue);
  }

  function createMacroBlackoutTask() {
    try {
      const workflowGraph = buildStrategyWorkflowGraph(
        "wf-news-macro-blackout-sizer",
        { venue: "hyperliquid", symbol: "BTC" },
      );
      sessionStorage.setItem(
        "fased.task.draft.v1",
        JSON.stringify({
          name: "Macro Blackout Regime Sizer",
          goalDomain: "news",
          goalObjective:
            "Tighten stops and scale down exposure around high-impact CPI/FOMC macro releases",
          scheduleKind: "event",
          eventFilter: "world.urgent",
          macroBlackoutMin: 30,
          workflowGraph,
        }),
      );
    } catch {}
    onNavigateTasks();
  }

  async function handleRunTask(taskId: string) {
    if (runningTaskId || core.mode !== "ready") return;
    setRunningTaskId(taskId);
    try {
      await runUniversalTaskNow(core, taskId);
      const refreshed = await listUniversalTasks(core, {
        goal: "news",
        limit: 8,
      }).catch(() => newsTasks);
      setNewsTasks(refreshed);
    } finally {
      setRunningTaskId("");
    }
  }

  const upcomingCalendar = useMemo(() => {
    const nowSec = Math.floor(Date.now() / 1000) - 3600;
    const all = calendar?.events ?? [];
    const future = all.filter((e) => e.time >= nowSec);
    return (future.length > 0 ? future : all).slice(0, 8);
  }, [calendar]);

  const sentiment4D = pulseSnapshot?.sentiment4D;

  const regimeScore = useMemo(() => {
    if (sentiment4D) {
      const blended =
        sentiment4D.toneScore * 0.5 +
        (sentiment4D.hasMarketData ? sentiment4D.marketScore * 0.3 : 0) +
        (sentiment4D.hasOddsData ? sentiment4D.crowdOddsScore * 0.2 : 0);
      return Math.max(0, Math.min(100, Math.round(50 + blended * 50)));
    }
    return Math.max(
      0,
      Math.min(
        100,
        Math.round(
          50 + (sentimentPulse.bullPct - sentimentPulse.bearPct) * 0.5,
        ),
      ),
    );
  }, [sentiment4D, sentimentPulse]);

  const heatmapPane: ReactNode = (
    <MarketSentimentTreemap
      t={t}
      instruments={instruments}
      marketTape={pulseSnapshot?.marketTape}
      events={lensEvents}
      filterSymbols={lensFilterSymbols}
      onQuickTrade={(opts) =>
        handleTradeAsset(
          opts.symbol,
          opts.venue,
          opts.sentiment,
          opts.label,
          undefined,
          undefined,
          opts.markPrice,
          opts.change24hPct,
        )
      }
    />
  );

  const matrixPane: ReactNode = (
    <AssetCatalystMatrix
      t={t}
      instruments={instruments}
      perpsMatrix={perpsMatrix}
      marketTape={pulseSnapshot?.marketTape}
      events={lensEvents}
      filterSymbols={lensFilterSymbols}
      onOpenTickerChart={onOpenTickerChart}
      onQuickTrade={(opts) =>
        handleTradeAsset(
          opts.symbol,
          opts.venue,
          opts.sentiment,
          opts.label,
          undefined,
          undefined,
          opts.markPrice,
          opts.change24hPct,
        )
      }
    />
  );

  const scatterPane: ReactNode = (
    <NarrativeVelocityScatter
      t={t}
      instruments={instruments}
      marketTape={pulseSnapshot?.marketTape}
      events={lensEvents}
      filterSymbols={lensFilterSymbols}
      onQuickTrade={(opts) =>
        handleTradeAsset(
          opts.symbol,
          opts.venue,
          opts.sentiment,
          opts.label,
          undefined,
          undefined,
          opts.markPrice,
          opts.change24hPct,
        )
      }
    />
  );

  const mapPane: ReactNode = (
    <NewsSituationMap
      t={t}
      compact
      mapSummary={mapSummary}
      events={lensEvents}
      predictions={predictions?.markets ?? []}
      onOpenTickerChart={(sym, tone) => handleTradeAsset(sym, undefined, tone)}
      onTradeMarket={onTradeMarket}
      onAskAgent={onAskAgent}
      onCreateAlertFromEvent={onCreateAlertFromEvent}
      onSelectWireEvent={(evId) => onSelectEventId(evId)}
    />
  );

  const wirePane: ReactNode = (
    <section className="f-panel nws-cmd-wire-card" aria-label={t("News Wire")}>
      <div className="nws-cmd-card-head">
        <strong className="nws-cmd-card-title">
          <span>{t("News Wire")}</span>
          <span className="f-mono nws-pill-count">
            {`${dedupedHeadlines.length} ${t("Deduplicated")}`}
          </span>
        </strong>
        <button
          type="button"
          className="nws-cmd-reset-link"
          onClick={onOpenFullWire}
        >
          {t("Open in Wire")}
        </button>
      </div>
      <div className="nws-cmd-wire-list" data-testid="terminal-wire-list">
        {dedupedHeadlines.slice(0, 30).map((item) => {
          const ev = item.primary;
          const isSelected = activeEvent?.id === ev.id;
          const isExpanded = expandedClusterId === ev.id;
          const prio = newsPriorityLabel(ev.urgency);
          return (
            <div
              key={ev.id}
              className={`nws-cmd-wire-row ${isSelected ? "is-selected" : ""}`}
            >
              <button
                type="button"
                className="nws-cmd-wire-main"
                onClick={() => onSelectEventId(ev.id)}
              >
                <span className="nws-card-title">{ev.title}</span>
                <div className="nws-cmd-wire-meta f-mono">
                  {ev.lane === "fast" && (
                    <span className="nws-fast-tag">{t("Fast")}</span>
                  )}
                  {prio && (
                    <span
                      className={`nws-cmd-prio ${prio === "High" ? "is-danger" : ""}`}
                    >
                      {t(prio)}
                    </span>
                  )}
                  <span className={sentimentTone(ev.sentiment)}>
                    {sentimentText(ev.sentiment)}
                  </span>
                  <span>{ev.sourceName}</span>
                  {ev.publishedAt > 0 && (
                    <span>{formatRelativeTime(ev.publishedAt)}</span>
                  )}
                </div>
              </button>
              <div className="nws-cmd-wire-chips">
                {(ev.tickers ?? []).slice(0, 2).map((tk) => (
                  <button
                    key={tk}
                    type="button"
                    className="nws-ticker-chip f-mono"
                    onClick={() =>
                      handleTradeAsset(
                        tk,
                        undefined,
                        ev.sentiment,
                        tk,
                        ev.title,
                        ev.publishedAt,
                      )
                    }
                  >
                    <CandlestickChart size={10} aria-hidden="true" />
                    <span>{tk}</span>
                  </button>
                ))}
                {item.totalSources > 1 && (
                  <button
                    type="button"
                    className="nws-cmd-cluster-pill f-mono"
                    onClick={() =>
                      setExpandedClusterId((prev) =>
                        prev === ev.id ? "" : ev.id,
                      )
                    }
                  >
                    {`+${item.totalSources - 1} ${t("sources")}`}
                  </button>
                )}
              </div>
              {isExpanded && item.corroborating.length > 0 && (
                <div className="nws-cmd-corrob-list">
                  {item.corroborating.slice(0, 4).map((c) => (
                    <button
                      key={c.id}
                      type="button"
                      className="nws-cmd-corrob-row"
                      onClick={() => onSelectEventId(c.id)}
                    >
                      <span className="f-mono">{c.sourceName}</span>
                      <span>{c.title}</span>
                    </button>
                  ))}
                </div>
              )}
            </div>
          );
        })}
      </div>
    </section>
  );

  const storyPane: ReactNode = (
    <article
      className="f-panel nws-cmd-story-card"
      data-testid="intel-inspector"
    >
      {activeEvent ? (
        <>
          <div className="nws-reader-meta">
            <span className="nws-reader-source">
              {activeEvent.verified && (
                <ShieldCheck size={13} aria-hidden="true" />
              )}
              <span>{activeEvent.sourceName}</span>
              {activeEvent.lane === "fast" && (
                <span className="nws-fast-tag f-mono">{t("Fast")}</span>
              )}
            </span>
            <div className="nws-reader-meta-right">
              <div
                className="nws-reader-view-seg"
                role="group"
                data-testid="reader-view-toggle"
                aria-label={t("Impact Graph")}
              >
                <button
                  type="button"
                  data-testid="reader-view-summary"
                  aria-pressed={readerView === "summary"}
                  className={readerView === "summary" ? "is-active" : ""}
                  onClick={() => setReaderView("summary")}
                >
                  {t("Summary")}
                </button>
                <button
                  type="button"
                  data-testid="reader-view-graph"
                  aria-pressed={readerView === "graph"}
                  className={readerView === "graph" ? "is-active" : ""}
                  onClick={() => setReaderView("graph")}
                >
                  {t("Graph")}
                </button>
              </div>
              {activeEvent.publishedAt > 0 && (
                <span className="nws-age f-mono">
                  {formatRelativeTime(activeEvent.publishedAt)}
                </span>
              )}
            </div>
          </div>

          <h2 className="nws-cmd-story-title">{activeEvent.title}</h2>

          {readerView === "graph" ? (
            <StoryImpactGraph
              t={t}
              event={activeEvent}
              matchedMarkets={matchedMarkets}
              marketTape={pulseSnapshot?.marketTape}
              onOpenTickerChart={(sym, sent) =>
                handleTradeAsset(
                  sym,
                  undefined,
                  sent,
                  sym,
                  activeEvent.title,
                  activeEvent.publishedAt,
                )
              }
              onTradeMarket={onTradeMarket}
              onCreateAlertFromEvent={onCreateAlertFromEvent}
            />
          ) : (
            <>
              {activeEvent.summary && (
                <p className="nws-cmd-story-summary">{activeEvent.summary}</p>
              )}
              {selectedAnalysis && (
                <div
                  className="nws-analysis-box"
                  data-testid="intel-story-analysis"
                >
                  <div className="nws-analysis-head f-mono">
                    <span>{`${t("Thesis")} · ${selectedAnalysis.action.toUpperCase()}`}</span>
                    <span>{`Mat ${selectedAnalysis.materiality} · Surp ${selectedAnalysis.surprise}`}</span>
                  </div>
                  <p className="nws-analysis-body">{selectedAnalysis.thesis}</p>
                </div>
              )}
              {activeEvent.tickers?.[0] && (
                <NewsReactionSparkline
                  core={core}
                  symbol={activeEvent.tickers[0]}
                  publishedAt={activeEvent.publishedAt}
                  sentiment={activeEvent.sentiment}
                  t={t}
                  onOpenTickerChart={(sym, sent) =>
                    onOpenTickerChart(sym, sent)
                  }
                />
              )}
            </>
          )}

          {matchedMarkets.length > 0 && (
            <div className="nws-cmd-story-poly">
              {matchedMarkets.slice(0, 1).map((mkt) => (
                <div className="nws-related-row" key={mkt.id}>
                  <span className="nws-related-q">{mkt.question}</span>
                  <span className="f-pill f-mono">
                    {`YES ${formatProbPct(mkt.yesProb)}`}
                  </span>
                  <button
                    type="button"
                    className="wt-btn-soft nws-poly-trade-btn"
                    onClick={() => onTradeMarket(mkt)}
                  >
                    {t("Trade")}
                  </button>
                </div>
              ))}
            </div>
          )}

          <div className="nws-reader-actions">
            <button
              type="button"
              className="wt-btn-rose-sm"
              onClick={() => onAskAgent(activeEvent)}
            >
              <MessageSquare size={12} aria-hidden="true" />
              <span>{t("Ask in Chat")}</span>
            </button>
            {activeEvent.storyId && (
              <button
                type="button"
                className="wt-btn-soft"
                data-testid="news-analyze-story-btn"
                disabled={analyzingStory}
                onClick={() => onAnalyzeEvent(activeEvent)}
              >
                <Sparkles size={12} aria-hidden="true" />
                <span>{analyzingStory ? t("Analyzing…") : t("Analyze")}</span>
              </button>
            )}
            {activeEvent.tickers?.[0] && (
              <button
                type="button"
                className="wt-btn-soft"
                data-testid="story-quick-trade-btn"
                onClick={() =>
                  handleTradeAsset(
                    activeEvent.tickers![0],
                    undefined,
                    activeEvent.sentiment,
                    activeEvent.tickers![0],
                    activeEvent.title,
                    activeEvent.publishedAt,
                  )
                }
              >
                <CandlestickChart size={12} aria-hidden="true" />
                <span>{`${t("Trade")} ${activeEvent.tickers[0]}`}</span>
              </button>
            )}
            <button
              type="button"
              className="wt-btn-soft"
              onClick={() => onCreateAlertFromEvent(activeEvent)}
            >
              <Zap size={12} aria-hidden="true" />
              <span>{t("Create Task")}</span>
            </button>
            {safeHttpsHref(activeEvent.url) && (
              <a
                href={safeHttpsHref(activeEvent.url)}
                target="_blank"
                rel="noopener noreferrer"
                className="f-icon-btn"
                title={t("Open source")}
                aria-label={t("Open source")}
              >
                <ExternalLink size={12} aria-hidden="true" />
              </a>
            )}
          </div>
        </>
      ) : (
        <p className="nws-empty-inline">
          {t("Select a headline to inspect details.")}
        </p>
      )}
    </article>
  );

  const watchlistPane: ReactNode = (
    <article
      className="f-panel nws-cmd-card"
      data-testid="terminal-panel-watchlist"
    >
      <div className="nws-cmd-card-head">
        <strong className="nws-cmd-card-title">
          <CandlestickChart size={13} aria-hidden="true" />
          <span>{t("Tradable Watchlist")}</span>
        </strong>
        <div className="nws-cmd-pills-inline">
          {wlSections.slice(0, 6).map((sec) => (
            <button
              key={sec}
              type="button"
              className={`nws-cat-pill ${effectiveWlSection === sec ? "is-active" : ""}`}
              onClick={() => setWlSection(sec)}
            >
              {sec === "All" ? t("All") : t(sec)}
            </button>
          ))}
        </div>
      </div>
      <div className="nws-cmd-wl-list">
        {visibleWatchlist.map((item) => {
          const symKey = `${item.venue.toLowerCase()}:${item.symbol.toUpperCase()}`;
          const base = baseTickerFromSymbol(item.symbol);
          const live = instLookup.get(symKey) ?? instLookup.get(`*:${base}`);
          const chg = live?.change24hPct;
          const tone =
            typeof chg === "number" && chg > 0
              ? "is-bull"
              : typeof chg === "number" && chg < 0
                ? "is-bear"
                : "";
          return (
            <div
              key={`${item.venue}-${item.symbol}`}
              className="nws-cmd-wl-row"
            >
              <button
                type="button"
                className="nws-cmd-wl-sym"
                onClick={() =>
                  onOpenTickerChart(item.symbol, undefined, item.venue)
                }
              >
                <strong>{item.label || item.symbol}</strong>
                <span className="f-mono nws-pill-count">
                  {item.venue === "hyperliquid"
                    ? "HL"
                    : item.venue === "lighter"
                      ? "LTR"
                      : item.venue.slice(0, 3).toUpperCase()}
                </span>
              </button>
              <span className="f-mono nws-cmd-wl-px">
                {formatPriceSmart(live?.markPrice)}
              </span>
              <span className={`f-mono nws-cmd-wl-chg ${tone}`}>
                {typeof chg === "number" && Number.isFinite(chg)
                  ? formatSignedPct(chg)
                  : "—"}
              </span>
              <button
                type="button"
                className="wt-btn-soft nws-cmd-mini-btn"
                data-testid={`wl-quick-trade-${base}`}
                onClick={() =>
                  handleTradeAsset(
                    item.symbol,
                    item.venue,
                    undefined,
                    item.label || item.symbol,
                    undefined,
                    undefined,
                    live?.markPrice,
                    live?.change24hPct,
                  )
                }
              >
                {t("Trade")}
              </button>
            </div>
          );
        })}
      </div>
    </article>
  );

  const predictionsPane: ReactNode = (
    <article
      className="f-panel nws-cmd-card"
      data-testid="terminal-panel-predictions"
    >
      <div className="nws-cmd-card-head">
        <strong className="nws-cmd-card-title">
          <TrendingUp size={13} aria-hidden="true" />
          <span>{t("Live Predictions")}</span>
        </strong>
        <div
          className="nws-cmd-pills-inline"
          role="group"
          aria-label={t("Prediction venue")}
        >
          {(
            [
              ["", "All"],
              ["polymarket", "Polymarket"],
              ["kalshi", "Kalshi"],
            ] as const
          ).map(([v, label]) => (
            <button
              key={v || "all"}
              type="button"
              className={`nws-cat-pill ${predVenue === v ? "is-active" : ""}`}
              onClick={() => onSelectPredVenue(v)}
            >
              {v ? label : t(label)}
            </button>
          ))}
        </div>
      </div>
      <div className="nws-cmd-pred-list" data-testid="intel-predictions-list">
        {(predictions?.arbitrage ?? []).slice(0, 2).map((arb) => (
          <div key={arb.id} className="nws-cmd-arb-row">
            <div className="nws-cmd-arb-info">
              <span className="nws-cmd-arb-title">{arb.topic}</span>
              <span className="f-mono nws-pill-count">
                {`Polymarket ${formatProbPct(arb.polymarketProb)} · Kalshi ${formatProbPct(arb.kalshiProb)} · Δ${arb.spreadPct.toFixed(1)}%`}
              </span>
            </div>
            <button
              type="button"
              className="wt-btn-soft nws-cmd-mini-btn"
              onClick={() => onCreateTaskFromArbitrage(arb)}
            >
              <Zap size={10} aria-hidden="true" />
              <span>{t("Task")}</span>
            </button>
          </div>
        ))}
        {visibleMarkets.map((mkt) => {
          const yesPct = Math.max(
            1,
            Math.min(99, Math.round(mkt.yesProb * 100)),
          );
          const noPct = 100 - yesPct;
          const isPoly = mkt.venue.toLowerCase() === "polymarket";
          return (
            <div key={mkt.id} className="nws-cmd-pred-row">
              <div className="nws-cmd-pred-top">
                <span className="nws-cmd-pred-q">{mkt.question}</span>
                <div className="nws-cmd-pred-right">
                  <span className="f-mono nws-pill-count">
                    {venueDisplayName(mkt.venue)}
                  </span>
                  {isPoly ? (
                    <button
                      type="button"
                      className="wt-btn-soft nws-cmd-mini-btn"
                      onClick={() => onTradeMarket(mkt)}
                    >
                      {t("Trade")}
                    </button>
                  ) : (
                    <span className="f-mono nws-mkt-readonly">
                      {t("Data only")}
                    </span>
                  )}
                </div>
              </div>
              <div className="nws-prob-split-bar" aria-hidden="true">
                <div className="nws-prob-yes" style={{ width: `${yesPct}%` }} />
                <div className="nws-prob-no" style={{ width: `${noPct}%` }} />
              </div>
              <div className="nws-cmd-pred-foot f-mono">
                <span className="is-bull">{`YES ${yesPct}%`}</span>
                <span className="is-bear">{`NO ${noPct}%`}</span>
                {mkt.volume24h > 0 && (
                  <span>{`Vol ${formatCompactUSD(mkt.volume24h)}`}</span>
                )}
                {mkt.endDate && <span>{formatMarketEndDate(mkt.endDate)}</span>}
              </div>
            </div>
          );
        })}
      </div>
    </article>
  );

  const livetvPane: ReactNode = (
    <NewsLiveTvPanel core={core} t={t} onOpenFullModal={onOpenStreamsModal} />
  );

  const pulsePane: ReactNode = (
    <article
      className="f-panel nws-cmd-card"
      data-testid="news-sentiment-pulse"
    >
      <div className="nws-cmd-card-head">
        <strong className="nws-cmd-card-title">
          <Activity size={13} aria-hidden="true" />
          <span>{t("4D Pulse & Risk")}</span>
        </strong>
        {sentiment4D && (
          <span className="f-pill f-mono">
            {t(
              sentiment4D.alignment === "aligned"
                ? "Aligned"
                : sentiment4D.alignment === "diverging"
                  ? "Diverging"
                  : "Neutral",
            )}
          </span>
        )}
      </div>
      <NewsRegimeGauge score={regimeScore} t={t} />
      <div className="nws-cmd-pulse-bars">
        <div className="nws-pulse-bar" aria-hidden="true">
          <div
            className="nws-pulse-seg is-bull"
            style={{ width: `${sentimentPulse.bullPct}%` }}
          />
          <div
            className="nws-pulse-seg is-neutral"
            style={{ width: `${sentimentPulse.neutPct}%` }}
          />
          <div
            className="nws-pulse-seg is-bear"
            style={{ width: `${sentimentPulse.bearPct}%` }}
          />
        </div>
        <div className="nws-cmd-pulse-nums f-mono">
          <span className="is-bull">{`${t("Bullish")} ${sentimentPulse.bullPct}%`}</span>
          <span>{`${t("Neutral")} ${sentimentPulse.neutPct}%`}</span>
          <span className="is-bear">{`${t("Bearish")} ${sentimentPulse.bearPct}%`}</span>
        </div>
      </div>
      {sentiment4D && (
        <div className="nws-cmd-4d-grid f-mono">
          <div className="nws-cmd-4d-cell">
            <span>{t("Tone")}</span>
            <strong>{sentiment4D.toneScore.toFixed(2)}</strong>
          </div>
          <div className="nws-cmd-4d-cell">
            <span>{t("Market Reaction")}</span>
            <strong>
              {sentiment4D.hasMarketData
                ? formatSignedDeltaPct(sentiment4D.marketScore * 100)
                : "—"}
            </strong>
          </div>
          <div className="nws-cmd-4d-cell">
            <span>{t("Crowd Odds")}</span>
            <strong>
              {sentiment4D.hasOddsData
                ? formatSignedDeltaPct(sentiment4D.crowdOddsScore * 100)
                : "—"}
            </strong>
          </div>
          <div className="nws-cmd-4d-cell">
            <span>{t("Velocity Z")}</span>
            <strong>{`${sentiment4D.velocityZScore.toFixed(1)}σ`}</strong>
          </div>
        </div>
      )}
      {(pulseSnapshot?.catalystHeatmap?.length ?? 0) > 0 && (
        <div className="nws-cmd-catalyst-pills">
          {pulseSnapshot!.catalystHeatmap.slice(0, 6).map((c) => (
            <span key={c.catalyst} className="f-pill f-mono">
              {`${formatCatalystLabel(c.catalyst)} · ${c.count}`}
            </span>
          ))}
        </div>
      )}
    </article>
  );

  const calendarPane: ReactNode = (
    <article
      className="f-panel nws-cmd-card"
      data-testid="terminal-panel-calendar"
    >
      <div className="nws-cmd-card-head">
        <strong className="nws-cmd-card-title">
          <Calendar size={13} aria-hidden="true" />
          <span>{t("Macro Calendar")}</span>
        </strong>
        <button
          type="button"
          className="wt-btn-soft nws-cmd-mini-btn"
          onClick={createMacroBlackoutTask}
        >
          <Zap size={10} aria-hidden="true" />
          <span>{t("Macro Blackout")}</span>
        </button>
      </div>
      <div className="nws-cmd-cal-list">
        {upcomingCalendar.length === 0 ? (
          <p className="nws-empty-inline">{t("No upcoming macro events")}</p>
        ) : (
          upcomingCalendar.map((ev) => (
            <div key={ev.id} className="nws-cmd-cal-row">
              <span
                className={`f-pill f-mono ${ev.impact === "high" ? "is-danger" : ""}`}
              >
                {ev.country || ev.impact.toUpperCase()}
              </span>
              <div className="nws-cmd-cal-info">
                <strong>{ev.shortLabel || ev.title}</strong>
                <span className="f-mono nws-pill-count">
                  {`${formatCalTime(ev.time)}${ev.forecast ? ` · Est ${ev.forecast}` : ""}${ev.previous ? ` · Prev ${ev.previous}` : ""}`}
                </span>
              </div>
            </div>
          ))
        )}
      </div>
    </article>
  );

  const screenerPane: ReactNode = (
    <article
      className="f-panel nws-cmd-card"
      data-testid="terminal-panel-screener"
    >
      <div className="nws-cmd-card-head">
        <strong className="nws-cmd-card-title">
          <BarChart3 size={13} aria-hidden="true" />
          <span>{t("Screener & Seasonality")}</span>
        </strong>
        <div className="nws-cmd-pills-inline">
          <button
            type="button"
            className={`nws-cat-pill ${screenerTab === "screener" ? "is-active" : ""}`}
            onClick={() => setScreenerTab("screener")}
          >
            {t("Screener")}
          </button>
          <button
            type="button"
            className={`nws-cat-pill ${screenerTab === "seasonality" ? "is-active" : ""}`}
            onClick={() => setScreenerTab("seasonality")}
          >
            {t("Seasonality")}
          </button>
        </div>
      </div>
      {screenerTab === "screener" ? (
        <div className="nws-cmd-wl-list">
          {(perpsMatrix?.rows?.length
            ? perpsMatrix.rows.slice(0, 8).map((r) => ({
                key: `${r.venue}-${r.symbol}`,
                symbol: r.symbol,
                venue: r.venue,
                price: r.markPrice,
                chg: r.change24hPct,
                meta: `${r.fundingAprPct >= 0 ? "+" : ""}${r.fundingAprPct.toFixed(0)}% APR`,
              }))
            : (screener?.assets ?? []).slice(0, 8).map((a) => ({
                key: a.symbol,
                symbol: a.chartSymbol || a.symbol,
                venue: a.venue || "hyperliquid",
                price: a.price,
                chg: a.change24hPct,
                meta: a.sector,
              }))
          ).map((row) => (
            <div key={row.key} className="nws-cmd-wl-row">
              <button
                type="button"
                className="nws-cmd-wl-sym"
                onClick={() =>
                  onOpenTickerChart(row.symbol, undefined, row.venue)
                }
              >
                <strong>{row.symbol}</strong>
                <span className="f-mono nws-pill-count">{row.meta}</span>
              </button>
              <span className="f-mono nws-cmd-wl-px">
                {formatPriceSmart(row.price)}
              </span>
              <span
                className={`f-mono nws-cmd-wl-chg ${row.chg >= 0 ? "is-bull" : "is-bear"}`}
              >
                {formatSignedPct(row.chg)}
              </span>
              <button
                type="button"
                className="wt-btn-soft nws-cmd-mini-btn"
                onClick={() =>
                  handleTradeAsset(
                    row.symbol,
                    row.venue,
                    undefined,
                    row.symbol,
                    undefined,
                    undefined,
                    row.price,
                    row.chg,
                  )
                }
              >
                {t("Trade")}
              </button>
            </div>
          ))}
        </div>
      ) : (
        <div className="nws-cmd-seas-grid f-mono">
          {(seasonality?.monthly ?? []).map((m) => (
            <div
              key={m.month}
              className={`nws-cmd-seas-cell ${m.avgRetPct >= 0 ? "is-bull" : "is-bear"}`}
            >
              <span>{m.label}</span>
              <strong>{formatSignedDeltaPct(m.avgRetPct)}</strong>
            </div>
          ))}
        </div>
      )}
    </article>
  );

  const workflowsPane: ReactNode = (
    <article
      className="f-panel nws-cmd-card"
      data-testid="terminal-panel-workflows"
    >
      <div className="nws-cmd-card-head">
        <strong className="nws-cmd-card-title">
          <Layers size={13} aria-hidden="true" />
          <span>{t("News Workflows")}</span>
        </strong>
        <button
          type="button"
          className="wt-btn-soft nws-cmd-mini-btn"
          onClick={onNavigateTasks}
        >
          {t("View Tasks")}
        </button>
      </div>
      <div className="nws-cmd-wf-list">
        {newsTasks.length === 0 ? (
          <div className="nws-cmd-wf-empty">
            <p className="nws-empty-inline">{t("No news workflows yet")}</p>
            <button
              type="button"
              className="wt-btn-soft"
              onClick={onNavigateTasks}
            >
              <Zap size={12} aria-hidden="true" />
              <span>{t("Create Workflow")}</span>
            </button>
          </div>
        ) : (
          newsTasks.map((tk) => (
            <div key={tk.id} className="nws-cmd-wf-row">
              <div className="nws-cmd-cal-info">
                <strong>{tk.name}</strong>
                <span className="f-mono nws-pill-count">
                  {`${tk.status} · ${tk.scheduleSpec?.eventFilter || tk.scheduleKind}`}
                </span>
              </div>
              <button
                type="button"
                className="wt-btn-soft nws-cmd-mini-btn"
                disabled={runningTaskId === tk.id}
                onClick={() => void handleRunTask(tk.id)}
              >
                <Play size={10} aria-hidden="true" />
                <span>{t("Run Now")}</span>
              </button>
            </div>
          ))
        )}
      </div>
    </article>
  );

  const dockTitles: Record<NewsDockPaneId, string> = useMemo(
    () => ({
      heatmap: t("Market & Sentiment Heatmap"),
      matrix: t("Asset × Catalyst Matrix"),
      scatter: t("Narrative Velocity"),
      map: t("Situation Map"),
      wire: t("News Wire"),
      story: t("Story Card"),
      watchlist: t("Tradable Watchlist"),
      predictions: t("Live Predictions"),
      livetv: t("Global Live TV"),
      pulse: t("4D Pulse & Risk"),
      calendar: t("Macro Calendar"),
      screener: t("Screener & Seasonality"),
      workflows: t("News Workflows"),
    }),
    [t],
  );

  const dockPanes: Record<NewsDockPaneId, ReactNode> = {
    heatmap: heatmapPane,
    matrix: matrixPane,
    scatter: scatterPane,
    map: mapPane,
    wire: wirePane,
    story: storyPane,
    watchlist: watchlistPane,
    predictions: predictionsPane,
    livetv: livetvPane,
    pulse: pulsePane,
    calendar: calendarPane,
    screener: screenerPane,
    workflows: workflowsPane,
  };

  const showMapAsHero = lens === "geo" || lens === "commodities";

  return (
    <div
      className={`nws-cmd-root ${layoutMode === "freeform" ? "is-freeform" : ""}`}
      data-testid="news-command-terminal"
    >
      {/* Desk Lens + Layout Switcher + Panel Customizer Strip */}
      <div className="nws-cmd-lensbar">
        <div
          className="nws-cmd-lens-group"
          role="group"
          aria-label={t("Desk Lens")}
        >
          {LENS_ITEMS.map((item) => (
            <button
              key={item.id}
              type="button"
              data-testid={`terminal-lens-${item.id}`}
              aria-pressed={lens === item.id}
              className={`nws-cat-pill ${lens === item.id ? "is-active" : ""}`}
              onClick={() => {
                setLens(item.id);
                setWlSection("All");
              }}
            >
              {t(item.label)}
            </button>
          ))}
        </div>

        <div className="nws-cmd-lens-actions">
          <div
            className="nws-reader-view-seg nws-cmd-layout-seg"
            role="group"
            aria-label={t("Layout")}
          >
            <button
              type="button"
              data-testid="terminal-layout-command"
              aria-pressed={layoutMode === "command"}
              className={layoutMode === "command" ? "is-active" : ""}
              onClick={() => selectLayoutMode("command")}
            >
              {t("Command")}
            </button>
            <button
              type="button"
              data-testid="terminal-layout-freeform"
              aria-pressed={layoutMode === "freeform"}
              className={layoutMode === "freeform" ? "is-active" : ""}
              onClick={() => selectLayoutMode("freeform")}
            >
              {t("Freeform")}
            </button>
          </div>

          {layoutMode === "freeform" && (
            <button
              type="button"
              className="wt-btn-soft nws-cmd-mini-btn"
              data-testid="terminal-freeform-reset-btn"
              onClick={() => setFreeformResetNonce((n) => n + 1)}
            >
              {t("Reset layout")}
            </button>
          )}

          <button
            type="button"
            className="wt-btn-soft nws-cmd-mini-btn"
            data-testid="terminal-ai-brief-btn"
            disabled={lensEvents.length === 0}
            onClick={() =>
              onLaunchDeskBrief(
                dedupedHeadlines.slice(0, 8).map((d) => d.primary),
              )
            }
          >
            <Sparkles size={12} aria-hidden="true" />
            <span>{t("AI Desk Brief")}</span>
          </button>

          {layoutMode === "command" && (
            <div className="nws-cmd-panel-menu-wrap">
              <button
                type="button"
                className={`wt-btn-soft nws-cmd-mini-btn ${panelMenuOpen ? "is-active" : ""}`}
                data-testid="terminal-panels-btn"
                aria-expanded={panelMenuOpen}
                onClick={() => setPanelMenuOpen((v) => !v)}
              >
                <SlidersHorizontal size={12} aria-hidden="true" />
                <span>{t("Panels")}</span>
              </button>
              {panelMenuOpen && (
                <div
                  className="nws-cmd-panel-popover"
                  data-testid="terminal-panels-popover"
                >
                  <div className="nws-cmd-pop-head">
                    <strong>{t("Customize panels")}</strong>
                    <button
                      type="button"
                      className="nws-cmd-reset-link"
                      onClick={resetPanels}
                    >
                      {t("Reset panels")}
                    </button>
                  </div>
                  {PANEL_LABELS.map((p) => (
                    <label key={p.id} className="nws-cmd-pop-row">
                      <input
                        type="checkbox"
                        checked={panels[p.id]}
                        onChange={() => togglePanel(p.id)}
                      />
                      <span>{t(p.label)}</span>
                    </label>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      </div>

      {layoutMode === "freeform" ? (
        <Suspense
          fallback={
            <div className="f-panel nws-pulse-loading">{t("Loading…")}</div>
          }
        >
          <LazyNewsFreeformDock
            panes={dockPanes}
            titles={dockTitles}
            resetNonce={freeformResetNonce}
          />
        </Suspense>
      ) : (
        <>
          {/* Row 1 — Hero Command Deck: Smart Visual (Heatmap on Markets, Situation Map on Geo/Commodities) + Deduplicated Wire & Story Trade Card */}
          <div className="nws-cmd-hero">
            <div className="nws-cmd-hero-map">
              {showMapAsHero ? mapPane : heatmapPane}
            </div>
            <div className="nws-cmd-hero-right">
              {wirePane}
              {storyPane}
            </div>
          </div>

          {/* Row 2 — Modular Tradable Markets & Intelligence Grid */}
          <div className="nws-cmd-grid">
            {panels.matrix && matrixPane}
            {panels.scatter && scatterPane}
            {panels.watchlist && watchlistPane}
            {panels.predictions && predictionsPane}
            {panels.livetv && livetvPane}
            {panels.pulse && pulsePane}
            {panels.calendar && calendarPane}
            {panels.screener && screenerPane}
            {panels.workflows && workflowsPane}
          </div>
        </>
      )}
    </div>
  );
}
