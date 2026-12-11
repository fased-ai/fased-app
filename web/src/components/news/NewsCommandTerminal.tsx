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
  Calendar,
  CandlestickChart,
  Check,
  ChevronDown,
  ExternalLink,
  LayoutDashboard,
  Maximize2,
  MessageSquare,
  Play,
  Plus,
  RotateCcw,
  ShieldCheck,
  Sparkles,
  X,
  Zap,
} from "../../icons";
import {
  DEFAULT_WATCHLIST_ITEMS,
  fetchDeFiLlamaIntel,
  fetchEconomicCalendar,
  fetchInstruments,
  fetchPerpsMatrix,
  fetchScreenerHeatmap,
  fetchSeasonality,
  fetchWatchlists,
  inferWatchlistSection,
  type DeFiLlamaIntelSnapshot,
  type EconomicCalendarSnapshot,
  type Instrument,
  type MarketRequestClient,
  type PerpsMatrixSnapshot,
  type ScreenerHeatmapSnapshot,
  type SeasonalitySnapshot,
  type WatchlistItem,
} from "../../market-data";
import {
  activateIntelPacks,
  baseTickerFromSymbol,
  eventMatchesTopic,
  formatCatalystLabel,
  formatCompactUSD,
  formatMarketEndDate,
  formatProbPct,
  formatRelativeTime,
  formatSignedDeltaPct,
  formatSignedPct,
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
import { NewsBentoGrid } from "./NewsBentoGrid";
import {
  addPaneInstance,
  createWorkspaceFromTemplate,
  filterSymbolsForTopic,
  filterWatchlistForTopic,
  loadDeskStore,
  NEWS_DESK_TEMPLATES,
  NEWS_PANE_CATALOG,
  NEWS_TOPIC_OPTIONS,
  readAutoPacksPref,
  removePaneInstance,
  reorderPanes,
  resizePane,
  resolveEffectiveTopic,
  saveDeskStore,
  topicLabelKey,
  updatePaneConfig,
  writeAutoPacksPref,
  type NewsDeskStore,
  type NewsDeskWorkspace,
  type NewsPaneInstance,
  type NewsPaneKind,
  type NewsTopicKey,
  type PaneColSpan,
  type PaneRowSpan,
} from "./news-desk-templates";
import { NewsEventStudyPanel } from "./NewsEventStudyPanel";
import type { NewsDockPaneId } from "./NewsFreeformDock";
import {
  deduplicateHeadlines,
  type DeduplicatedHeadline,
} from "./NewsHeadlineDedupe";
import { NewsLiveTvPanel } from "./NewsLiveTvPanel";
import { NewsReactionSparkline } from "./NewsReactionSparkline";
import { NewsRegimeGauge } from "./NewsRegimeGauge";
import type {
  PredictionVenueFilter,
  SentimentPulseSummary,
} from "./NewsReaderPane";
import { NewsSituationMap } from "./NewsSituationMap";
import {
  AssetBadge,
  NewsCategoryIcon,
  PaneKindIcon,
  SourceMonogramBadge,
} from "./NewsVisualAtoms";
import { StoryImpactGraph } from "./StoryImpactGraph";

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
  onTradeMarket: (
    market: PredictionMarket,
    initialOutcome?: "YES" | "NO",
  ) => void;
  onAskAgent: (ev: IntelEvent) => void;
  onAnalyzeEvent: (ev: IntelEvent) => void;
  onCreateAlertFromEvent: (ev: IntelEvent) => void;
  onCreateTaskFromArbitrage: (arb: PredictionArbitrage) => void;
  onLaunchDeskBrief: (headlines: IntelEvent[]) => void;
  onOpenStreamsModal: () => void;
  onNavigateTasks: () => void;
  onOpenFullWire: () => void;
  onFeedsActivated?: () => void;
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

const ADD_PANE_GROUPS: ReadonlyArray<{
  id: "visuals" | "streams" | "markets" | "automation";
  label: string;
}> = [
  { id: "visuals", label: "Visuals & Heatmaps" },
  { id: "streams", label: "News & Streams" },
  { id: "markets", label: "Markets & Intel" },
  { id: "automation", label: "Automation" },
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
  onFeedsActivated,
}: NewsCommandTerminalProps) {
  const [deskStore, setDeskStore] = useState<NewsDeskStore>(() =>
    loadDeskStore(),
  );
  const [autoEnableFeeds, setAutoEnableFeeds] = useState<boolean>(() =>
    readAutoPacksPref(),
  );
  const [packBanner, setPackBanner] = useState<{
    message: string;
    pendingPacks?: string[];
  } | null>(null);
  const [activatingPacks, setActivatingPacks] = useState(false);

  const [templatesOpen, setTemplatesOpen] = useState(false);
  const [addPaneOpen, setAddPaneOpen] = useState(false);
  const [addPaneScope, setAddPaneScope] = useState<"desk" | "pinned">("desk");
  const [addPaneTopic, setAddPaneTopic] = useState<NewsTopicKey>("crypto");

  const [layoutMode, setLayoutMode] = useState<"command" | "freeform">(() =>
    readLayoutMode(),
  );
  const [freeformResetNonce, setFreeformResetNonce] = useState(0);
  const [readerView, setReaderView] = useState<"summary" | "graph">("summary");
  const [expandedClusterId, setExpandedClusterId] = useState("");
  const [wlManualOverrides, setWlManualOverrides] = useState<
    Record<string, string>
  >({});
  const [screenerTab, setScreenerTab] = useState<"screener" | "seasonality">(
    "screener",
  );
  const [seasonSymbol, setSeasonSymbol] = useState<"BTC" | "ETH" | "SOL">(
    "BTC",
  );
  const [calImpact, setCalImpact] = useState<"all" | "high" | "medium" | "low">(
    "all",
  );
  const [calCategory, setCalCategory] = useState("all");
  const [calRegion, setCalRegion] = useState("all");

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
  const [defiIntel, setDefiIntel] = useState<DeFiLlamaIntelSnapshot | null>(
    null,
  );
  const [newsTasks, setNewsTasks] = useState<UniversalTask[]>([]);
  const [runningTaskId, setRunningTaskId] = useState("");

  const activeDesk: NewsDeskWorkspace = useMemo(() => {
    return (
      deskStore.desks[deskStore.activeDeskId] ??
      Object.values(deskStore.desks)[0] ??
      createWorkspaceFromTemplate("markets-command")
    );
  }, [deskStore]);

  const lens: NewsTopicKey = activeDesk.topic;

  function updateStore(updater: (prev: NewsDeskStore) => NewsDeskStore) {
    setDeskStore((prev) => {
      const next = updater(prev);
      saveDeskStore(next);
      return next;
    });
  }

  function updateActiveDesk(
    updater: (desk: NewsDeskWorkspace) => NewsDeskWorkspace,
  ) {
    updateStore((prev) => {
      const cur = prev.desks[prev.activeDeskId] ?? activeDesk;
      const updated = updater(cur);
      return {
        ...prev,
        desks: {
          ...prev.desks,
          [updated.id]: updated,
        },
      };
    });
  }

  function setDeskTopic(topic: NewsTopicKey) {
    setWlManualOverrides({});
    updateActiveDesk((d) => ({ ...d, topic }));
  }

  async function triggerPackActivation(packIds: string[]) {
    if (!packIds.length || core.mode !== "ready" || activatingPacks) return;
    setActivatingPacks(true);
    try {
      const res = await activateIntelPacks(core, packIds, true);
      if (res.activated > 0) {
        setPackBanner({
          message: `${t("Activated")} ${res.activated} ${t("feeds")}`,
        });
        onFeedsActivated?.();
      } else {
        setPackBanner(null);
      }
    } catch {
      setPackBanner(null);
    } finally {
      setActivatingPacks(false);
    }
  }

  function selectDeskTemplate(templateId: string) {
    setTemplatesOpen(false);
    setWlManualOverrides({});
    const tpl =
      NEWS_DESK_TEMPLATES.find((item) => item.id === templateId) ??
      NEWS_DESK_TEMPLATES[0];
    updateStore((prev) => ({
      ...prev,
      activeDeskId: tpl.id,
      desks: prev.desks[tpl.id]
        ? prev.desks
        : { ...prev.desks, [tpl.id]: createWorkspaceFromTemplate(tpl.id) },
    }));
    if (tpl.autoPacks.length > 0) {
      if (autoEnableFeeds) {
        void triggerPackActivation(tpl.autoPacks);
      } else {
        setPackBanner({
          message: `${tpl.autoPacks.length} ${t("template packs")}`,
          pendingPacks: tpl.autoPacks,
        });
      }
    } else {
      setPackBanner(null);
    }
  }

  function resetActiveDesk() {
    const fresh = createWorkspaceFromTemplate(activeDesk.templateId);
    updateStore((prev) => ({
      ...prev,
      desks: {
        ...prev.desks,
        [activeDesk.id]: { ...fresh, id: activeDesk.id },
      },
    }));
    setTemplatesOpen(false);
  }

  function toggleAutoEnableFeeds() {
    setAutoEnableFeeds((prev) => {
      const next = !prev;
      writeAutoPacksPref(next);
      return next;
    });
  }

  function selectLayoutMode(mode: "command" | "freeform") {
    setLayoutMode(mode);
    setTemplatesOpen(false);
    setAddPaneOpen(false);
    try {
      localStorage.setItem(LAYOUT_MODE_KEY, mode);
    } catch {}
  }

  function handleAddPane(kind: NewsPaneKind) {
    const overrides: Partial<Omit<NewsPaneInstance, "instanceId" | "kind">> =
      addPaneScope === "pinned"
        ? { scopeMode: "pinned", pinnedTopic: addPaneTopic }
        : { scopeMode: "desk" };
    updateActiveDesk((d) => ({
      ...d,
      panes: addPaneInstance(d.panes, kind, overrides),
    }));
    setAddPaneOpen(false);
  }

  // Close popovers on Escape.
  useEffect(() => {
    if (!templatesOpen && !addPaneOpen) return;
    function onKey(e: KeyboardEvent) {
      if (e.key === "Escape") {
        setTemplatesOpen(false);
        setAddPaneOpen(false);
      }
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [templatesOpen, addPaneOpen]);

  // Hydrate multi-asset quotes, macro calendar, screener/funding, seasonality, DeFi, and news workflows.
  useEffect(() => {
    if (core.mode !== "ready") return;
    const controller = new AbortController();
    let active = true;
    void Promise.all([
      fetchInstruments(core, "hyperliquid", controller.signal).catch(() => []),
      fetchInstruments(core, "lighter", controller.signal).catch(() => []),
      fetchWatchlists(core, controller.signal).catch(() => []),
      fetchEconomicCalendar(core, 14, controller.signal).catch(() => null),
      fetchScreenerHeatmap(core, controller.signal).catch(() => null),
      fetchPerpsMatrix(core, 12, controller.signal).catch(() => null),
      fetchSeasonality(
        core,
        "hyperliquid",
        seasonSymbol,
        controller.signal,
      ).catch(() => null),
      fetchDeFiLlamaIntel(core, controller.signal).catch(() => null),
      listUniversalTasks(core, { goal: "news", limit: 8 }).catch(() => []),
    ]).then(([hlInst, ltInst, wls, cal, scr, perps, seas, defi, tasks]) => {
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
      if (defi) setDefiIntel(defi);
      setNewsTasks(tasks);
    });
    return () => {
      active = false;
      controller.abort();
    };
  }, [core, seasonSymbol]);

  const lensEvents = useMemo(() => {
    if (lens === "all") return events;
    return events.filter((ev) => eventMatchesTopic(ev, lens));
  }, [events, lens]);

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

  const calendarCategories = useMemo(() => {
    const set = new Set<string>();
    for (const ev of calendar?.events ?? []) {
      if (ev.category) set.add(ev.category);
    }
    return Array.from(set).sort();
  }, [calendar]);

  const calendarRegions = useMemo(() => {
    const set = new Set<string>();
    for (const ev of calendar?.events ?? []) {
      const c = (ev.country || "").trim().toUpperCase();
      if (c) set.add(c);
    }
    return Array.from(set).sort();
  }, [calendar]);

  const nextHighImpact = useMemo(() => {
    const nowSec = Math.floor(Date.now() / 1000);
    const hit = (calendar?.events ?? []).find(
      (ev) => ev.impact === "high" && ev.time >= nowSec,
    );
    if (!hit) return null;
    const diffMin = Math.max(1, Math.round((hit.time - nowSec) / 60));
    const countdown =
      diffMin < 60
        ? `${diffMin}m`
        : diffMin < 1440
          ? `${Math.floor(diffMin / 60)}h ${diffMin % 60}m`
          : `${Math.floor(diffMin / 1440)}d ${Math.floor((diffMin % 1440) / 60)}h`;
    return { label: hit.shortLabel || hit.title, countdown };
  }, [calendar]);

  const upcomingCalendar = useMemo(() => {
    const nowSec = Math.floor(Date.now() / 1000) - 3600;
    const all = calendar?.events ?? [];
    const base = all.filter((e) => e.time >= nowSec);
    // On Friday afternoon/weekends only 0-5 events remain in thisweek; show full week with past rows muted.
    const pool = base.length >= 6 ? base : all;
    return pool.filter((ev) => {
      if (calImpact !== "all" && ev.impact !== calImpact) return false;
      if (calCategory !== "all" && ev.category !== calCategory) return false;
      if (
        calRegion !== "all" &&
        (ev.country || "").trim().toUpperCase() !== calRegion
      ) {
        return false;
      }
      return true;
    });
  }, [calendar, calImpact, calCategory, calRegion]);

  const sentiment4D = pulseSnapshot?.sentiment4D;

  function computeEventsForPane(pane: NewsPaneInstance): IntelEvent[] {
    const effTopic = resolveEffectiveTopic(activeDesk.topic, pane);
    let out =
      effTopic === "all"
        ? events
        : events.filter((ev) => eventMatchesTopic(ev, effTopic));
    if (pane.scopeMode === "pinned") {
      if (pane.pinnedRegion) {
        const reg = pane.pinnedRegion.toLowerCase();
        out = out.filter((ev) => (ev.region || "").toLowerCase() === reg);
      }
      if (pane.pinnedLane) {
        out = out.filter((ev) => (ev.lane || "broad") === pane.pinnedLane);
      }
    }
    return out;
  }

  function renderWirePane(
    pane: NewsPaneInstance,
    isPrimary: boolean,
  ): ReactNode {
    const paneEvents = computeEventsForPane(pane);
    const deduped = deduplicateHeadlines(paneEvents, 160);
    return (
      <section
        className="f-panel nws-cmd-wire-card"
        aria-label={t("News Wire")}
      >
        <div className="nws-cmd-card-head is-compact-end">
          <button
            type="button"
            className="f-icon-btn nws-wire-expand-ico"
            title={t("Open full wire")}
            aria-label={t("Open full wire")}
            onClick={onOpenFullWire}
          >
            <Maximize2 size={11} aria-hidden="true" />
          </button>
        </div>
        <div
          className="nws-cmd-wire-list"
          data-testid={
            isPrimary
              ? "terminal-wire-list"
              : `terminal-wire-${pane.instanceId}`
          }
        >
          {deduped.length === 0 ? (
            <p className="nws-empty-inline">
              {t("No stories synced yet for this window.")}
            </p>
          ) : (
            deduped.map((item) => {
              const ev = item.primary;
              const isSelected = activeEvent?.id === ev.id;
              const isExpanded = expandedClusterId === ev.id;
              const sentCls =
                ev.sentiment === "bullish"
                  ? "is-sent-bull"
                  : ev.sentiment === "bearish"
                    ? "is-sent-bear"
                    : "is-sent-neutral";
              return (
                <div
                  key={ev.id}
                  className={`nws-cmd-wire-row ${sentCls} ${isSelected ? "is-selected" : ""}`}
                >
                  <button
                    type="button"
                    className="nws-cmd-wire-main"
                    onClick={() => onSelectEventId(ev.id)}
                  >
                    <span className="nws-card-title">{ev.title}</span>
                    <div className="nws-cmd-wire-meta f-mono">
                      <NewsCategoryIcon
                        category={ev.category}
                        size={11}
                        t={t}
                      />
                      <span
                        className={`nws-sent-dot ${sentimentTone(ev.sentiment)}`}
                        title={sentimentText(ev.sentiment)}
                        aria-hidden="true"
                      />
                      {ev.lane === "fast" && (
                        <span
                          className="nws-fast-ico"
                          title={t("Fast lane")}
                          aria-hidden="true"
                        >
                          <Zap size={10} />
                        </span>
                      )}
                      <SourceMonogramBadge
                        sourceName={ev.sourceName}
                        verified={ev.verified}
                      />
                      {ev.publishedAt > 0 && (
                        <span>{formatRelativeTime(ev.publishedAt)}</span>
                      )}
                    </div>
                  </button>
                  {((ev.tickers?.length ?? 0) > 0 || item.totalSources > 1) && (
                    <div className="nws-cmd-wire-chips">
                      {(ev.tickers ?? []).slice(0, 2).map((tk) => (
                        <button
                          key={tk}
                          type="button"
                          className="nws-ticker-chip f-mono"
                          title={`${t("Trade")} ${tk}`}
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
                          <AssetBadge symbol={tk} size="xs" />
                          <span>{tk}</span>
                        </button>
                      ))}
                      {item.totalSources > 1 && (
                        <button
                          type="button"
                          className="nws-cmd-cluster-pill f-mono"
                          title={`${item.totalSources} ${t("sources")}`}
                          onClick={() =>
                            setExpandedClusterId((prev) =>
                              prev === ev.id ? "" : ev.id,
                            )
                          }
                        >
                          {`+${item.totalSources - 1}`}
                        </button>
                      )}
                    </div>
                  )}
                  {isExpanded && item.corroborating.length > 0 && (
                    <div className="nws-cmd-corrob-list">
                      {item.corroborating.slice(0, 4).map((c) => (
                        <button
                          key={c.id}
                          type="button"
                          className="nws-cmd-corrob-row"
                          onClick={() => onSelectEventId(c.id)}
                        >
                          <SourceMonogramBadge
                            sourceName={c.sourceName}
                            verified={c.verified}
                          />
                          <span>{c.title}</span>
                        </button>
                      ))}
                    </div>
                  )}
                </div>
              );
            })
          )}
        </div>
      </section>
    );
  }

  const storyPane: ReactNode = (
    <article
      className="f-panel nws-cmd-story-card"
      data-testid="intel-inspector"
    >
      {activeEvent ? (
        <>
          <div className="nws-reader-meta">
            <span className="nws-reader-source" title={activeEvent.sourceName}>
              <NewsCategoryIcon
                category={activeEvent.category}
                size={12}
                t={t}
              />
              {activeEvent.verified && (
                <ShieldCheck size={12} aria-hidden="true" />
              )}
              <SourceMonogramBadge
                sourceName={activeEvent.sourceName}
                verified={activeEvent.verified}
              />
              {activeEvent.lane === "fast" && (
                <span
                  className="nws-fast-ico"
                  title={t("Fast lane")}
                  aria-label={t("Fast lane")}
                >
                  <Zap size={11} aria-hidden="true" />
                </span>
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
              {matchedMarkets.slice(0, 1).map((mkt) => {
                const yesCents = Math.max(
                  1,
                  Math.min(99, Math.round(mkt.yesProb * 100)),
                );
                const noCents = 100 - yesCents;
                return (
                  <div className="nws-related-row" key={mkt.id}>
                    <span className="nws-related-q">{mkt.question}</span>
                    <div className="nws-odds-pair">
                      <button
                        type="button"
                        className="nws-odds-btn is-yes f-mono"
                        title={t("Buy YES")}
                        onClick={() => onTradeMarket(mkt, "YES")}
                      >
                        {`YES ${yesCents}¢`}
                      </button>
                      <button
                        type="button"
                        className="nws-odds-btn is-no f-mono"
                        title={t("Buy NO")}
                        onClick={() => onTradeMarket(mkt, "NO")}
                      >
                        {`NO ${noCents}¢`}
                      </button>
                    </div>
                  </div>
                );
              })}
            </div>
          )}

          <div className="nws-reader-actions">
            <button
              type="button"
              className="wt-btn-rose-sm"
              data-testid="story-ask-chat-btn"
              title={t("Ask in Chat")}
              onClick={() => onAskAgent(activeEvent)}
            >
              <MessageSquare size={12} aria-hidden="true" />
              <span>{t("Chat")}</span>
            </button>
            {activeEvent.storyId && (
              <button
                type="button"
                className="wt-btn-soft"
                data-testid="news-analyze-story-btn"
                title={t("Analyze")}
                disabled={analyzingStory}
                onClick={() => onAnalyzeEvent(activeEvent)}
              >
                <Sparkles size={12} aria-hidden="true" />
                <span>{analyzingStory ? "…" : t("AI")}</span>
              </button>
            )}
            {activeEvent.tickers?.[0] && (
              <button
                type="button"
                className="wt-btn-soft"
                data-testid="story-quick-trade-btn"
                title={`${t("Trade")} ${activeEvent.tickers[0]}`}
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
                <span>{activeEvent.tickers[0]}</span>
              </button>
            )}
            <button
              type="button"
              className="wt-btn-soft"
              data-testid="story-create-task-btn"
              title={t("Create Task")}
              onClick={() => onCreateAlertFromEvent(activeEvent)}
            >
              <Zap size={12} aria-hidden="true" />
              <span>{t("Task")}</span>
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

  function renderWatchlistPane(
    pane: NewsPaneInstance,
    isPrimary: boolean,
  ): ReactNode {
    const effTopic = resolveEffectiveTopic(activeDesk.topic, pane);
    const manualSec = wlManualOverrides[pane.instanceId];
    const explicitSec =
      manualSec ??
      (pane.scopeMode === "pinned" ? pane.pinnedWatchlistSection : undefined);
    const activeSec =
      explicitSec ??
      (effTopic === "crypto"
        ? "Crypto"
        : effTopic === "equities"
          ? "Stocks"
          : effTopic === "commodities"
            ? "Commodities"
            : "All");
    const list = filterWatchlistForTopic(
      watchlistItems,
      effTopic,
      explicitSec,
    ).slice(0, 14);
    return (
      <article
        className="f-panel nws-cmd-card"
        data-testid={
          isPrimary
            ? "terminal-panel-watchlist"
            : `terminal-wl-${pane.instanceId}`
        }
      >
        <div className="nws-cmd-card-head">
          <div className="nws-cmd-pills-inline">
            {wlSections.slice(0, 6).map((sec) => (
              <button
                key={sec}
                type="button"
                className={`nws-cat-pill ${activeSec === sec ? "is-active" : ""}`}
                onClick={() =>
                  setWlManualOverrides((prev) => ({
                    ...prev,
                    [pane.instanceId]: sec,
                  }))
                }
              >
                {sec === "All" ? t("All") : t(sec)}
              </button>
            ))}
          </div>
        </div>
        <div className="nws-cmd-wl-list">
          {list.map((item) => {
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
            const barPct =
              typeof chg === "number" && Number.isFinite(chg)
                ? Math.min(100, Math.round(Math.abs(chg) * 9))
                : 0;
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
                  <AssetBadge symbol={base} size="sm" />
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
                  {barPct > 0 && (
                    <span
                      className="nws-chg-fill"
                      style={{ width: `${barPct}%` }}
                      aria-hidden="true"
                    />
                  )}
                  <span className="nws-chg-val">
                    {typeof chg === "number" && Number.isFinite(chg)
                      ? formatSignedPct(chg)
                      : "—"}
                  </span>
                </span>
                <button
                  type="button"
                  className="f-icon-btn nws-row-trade-ico"
                  data-testid={isPrimary ? `wl-quick-trade-${base}` : undefined}
                  title={`${t("Trade")} ${item.label || item.symbol}`}
                  aria-label={`${t("Trade")} ${item.label || item.symbol}`}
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
                  <CandlestickChart size={12} aria-hidden="true" />
                </button>
              </div>
            );
          })}
        </div>
      </article>
    );
  }

  function renderPredictionsPane(
    pane: NewsPaneInstance,
    isPrimary: boolean,
  ): ReactNode {
    const effTopic = resolveEffectiveTopic(activeDesk.topic, pane);
    const activeVenue: PredictionVenueFilter =
      pane.scopeMode === "pinned" && pane.pinnedPredVenue !== undefined
        ? pane.pinnedPredVenue
        : predVenue;
    const allMarkets = predictions?.markets ?? [];
    const hasKalshi = allMarkets.some(
      (m) => m.venue.toLowerCase() === "kalshi",
    );
    let list = allMarkets;
    if (activeVenue && hasKalshi) {
      list = list.filter((m) => m.venue.toLowerCase() === activeVenue);
    }
    if (
      effTopic !== "all" &&
      effTopic !== "markets" &&
      effTopic !== "predictions"
    ) {
      const matched = list.filter((m) => {
        const c = (m.category || "").toLowerCase();
        if (effTopic === "geo") {
          return c === "geopolitics" || c === "conflict" || c === "policy";
        }
        if (effTopic === "commodities") {
          return c === "energy" || c === "commodities" || c === "geopolitics";
        }
        return c === effTopic;
      });
      if (matched.length > 0) list = matched;
    }
    const visible = list.slice(0, 20);

    return (
      <article
        className="f-panel nws-cmd-card"
        data-testid={
          isPrimary
            ? "terminal-panel-predictions"
            : `terminal-pred-${pane.instanceId}`
        }
      >
        {hasKalshi && (
          <div className="nws-cmd-card-head">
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
                  className={`nws-cat-pill ${activeVenue === v ? "is-active" : ""}`}
                  onClick={() => {
                    if (pane.scopeMode === "pinned") {
                      updateActiveDesk((d) => ({
                        ...d,
                        panes: updatePaneConfig(d.panes, pane.instanceId, {
                          pinnedPredVenue: v,
                        }),
                      }));
                    } else {
                      onSelectPredVenue(v);
                    }
                  }}
                >
                  {v ? label : t(label)}
                </button>
              ))}
            </div>
          </div>
        )}
        <div
          className="nws-cmd-pred-list"
          data-testid={isPrimary ? "intel-predictions-list" : undefined}
        >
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
          {visible.map((mkt) => {
            const yesPct = Math.max(
              1,
              Math.min(99, Math.round(mkt.yesProb * 100)),
            );
            const noPct = 100 - yesPct;
            const isPoly = mkt.venue.toLowerCase() === "polymarket";
            return (
              <div key={mkt.id} className="nws-cmd-pred-row">
                <div className="nws-cmd-pred-top">
                  <span className="nws-cmd-pred-q">
                    {hasKalshi && (
                      <SourceMonogramBadge
                        sourceName={venueDisplayName(mkt.venue)}
                      />
                    )}
                    <span>{mkt.question}</span>
                  </span>
                  <div className="nws-cmd-pred-right">
                    {isPoly ? (
                      <div className="nws-odds-pair">
                        <button
                          type="button"
                          className="nws-odds-btn is-yes f-mono"
                          title={t("Buy YES")}
                          onClick={() => onTradeMarket(mkt, "YES")}
                        >
                          {`YES ${yesPct}¢`}
                        </button>
                        <button
                          type="button"
                          className="nws-odds-btn is-no f-mono"
                          title={t("Buy NO")}
                          onClick={() => onTradeMarket(mkt, "NO")}
                        >
                          {`NO ${noPct}¢`}
                        </button>
                      </div>
                    ) : (
                      <span className="f-mono nws-mkt-readonly">
                        {`${yesPct}¢ · ${t("Data only")}`}
                      </span>
                    )}
                  </div>
                </div>
                <div className="nws-prob-split-bar" aria-hidden="true">
                  <div
                    className="nws-prob-yes"
                    style={{ width: `${yesPct}%` }}
                  />
                  <div className="nws-prob-no" style={{ width: `${noPct}%` }} />
                </div>
                {(mkt.volume24h > 0 || mkt.endDate) && (
                  <div className="nws-cmd-pred-foot f-mono">
                    {mkt.volume24h > 0 && (
                      <span>{`Vol ${formatCompactUSD(mkt.volume24h)}`}</span>
                    )}
                    {mkt.endDate && (
                      <span>{formatMarketEndDate(mkt.endDate)}</span>
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      </article>
    );
  }

  function renderArbitragePane(): ReactNode {
    const arbs = predictions?.arbitrage ?? [];
    return (
      <article
        className="f-panel nws-cmd-card"
        data-testid="terminal-panel-arbitrage"
      >
        <div className="nws-cmd-pred-list">
          {arbs.length === 0 ? (
            <p className="nws-empty-inline">
              {t("No cross-venue spreads detected")}
            </p>
          ) : (
            arbs.map((arb) => (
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
            ))
          )}
        </div>
      </article>
    );
  }

  function renderPulsePane(
    pane: NewsPaneInstance,
    isPrimary: boolean,
  ): ReactNode {
    const paneEvents = computeEventsForPane(pane);
    let bull = 0;
    let bear = 0;
    let neut = 0;
    for (const ev of paneEvents) {
      if (ev.sentiment === "bullish") bull += 1;
      else if (ev.sentiment === "bearish") bear += 1;
      else neut += 1;
    }
    const tot = Math.max(1, paneEvents.length);
    const localPulse =
      paneEvents.length > 0
        ? {
            bullPct: Math.round((bull / tot) * 100),
            neutPct: Math.round((neut / tot) * 100),
            bearPct: Math.round((bear / tot) * 100),
          }
        : sentimentPulse;

    const score =
      sentiment4D && pane.scopeMode === "desk" && activeDesk.topic === "all"
        ? Math.max(
            0,
            Math.min(
              100,
              Math.round(
                50 +
                  (sentiment4D.toneScore * 0.5 +
                    (sentiment4D.hasMarketData
                      ? sentiment4D.marketScore * 0.3
                      : 0) +
                    (sentiment4D.hasOddsData
                      ? sentiment4D.crowdOddsScore * 0.2
                      : 0)) *
                    50,
              ),
            ),
          )
        : Math.max(
            0,
            Math.min(
              100,
              Math.round(50 + (localPulse.bullPct - localPulse.bearPct) * 0.5),
            ),
          );

    return (
      <article
        className="f-panel nws-cmd-card"
        data-testid={
          isPrimary
            ? "news-sentiment-pulse"
            : `terminal-pulse-${pane.instanceId}`
        }
      >
        {sentiment4D && (
          <div className="nws-cmd-card-head is-compact-end">
            <span className="f-pill f-mono">
              {t(
                sentiment4D.alignment === "aligned"
                  ? "Aligned"
                  : sentiment4D.alignment === "diverging"
                    ? "Diverging"
                    : "Neutral",
              )}
            </span>
          </div>
        )}
        <NewsRegimeGauge score={score} t={t} />
        <div className="nws-cmd-pulse-bars">
          <div className="nws-pulse-bar" aria-hidden="true">
            <div
              className="nws-pulse-seg is-bull"
              style={{ width: `${localPulse.bullPct}%` }}
            />
            <div
              className="nws-pulse-seg is-neutral"
              style={{ width: `${localPulse.neutPct}%` }}
            />
            <div
              className="nws-pulse-seg is-bear"
              style={{ width: `${localPulse.bearPct}%` }}
            />
          </div>
          <div className="nws-cmd-pulse-nums f-mono">
            <span className="is-bull">{`${t("Bullish")} ${localPulse.bullPct}%`}</span>
            <span>{`${t("Neutral")} ${localPulse.neutPct}%`}</span>
            <span className="is-bear">{`${t("Bearish")} ${localPulse.bearPct}%`}</span>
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
  }

  function renderBreadthPane(): ReactNode {
    const items = pulseSnapshot?.narrativeBreadth ?? [];
    return (
      <article
        className="f-panel nws-cmd-card"
        data-testid="terminal-panel-breadth"
      >
        {items.length === 0 ? (
          <p className="nws-empty-inline">
            {t("No stories synced yet for this window.")}
          </p>
        ) : (
          <div className="nws-breadth-list">
            {items.slice(0, 7).map((row) => {
              const total = Math.max(1, row.storyCount);
              const bPct = Math.round((row.bullish / total) * 100);
              const nPct = Math.round((row.neutral / total) * 100);
              const rPct = Math.max(0, 100 - bPct - nPct);
              return (
                <div key={row.category} className="nws-breadth-row">
                  <div className="nws-breadth-head f-mono">
                    <span className="nws-breadth-cat">{row.category}</span>
                    <span className="nws-pill-count">{`${row.storyCount} ${t("stories")}`}</span>
                  </div>
                  <div className="nws-pulse-bar" aria-hidden="true">
                    <div
                      className="nws-pulse-seg is-bull"
                      style={{ width: `${bPct}%` }}
                    />
                    <div
                      className="nws-pulse-seg is-neutral"
                      style={{ width: `${nPct}%` }}
                    />
                    <div
                      className="nws-pulse-seg is-bear"
                      style={{ width: `${rPct}%` }}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </article>
    );
  }

  const calendarPane: ReactNode = (
    <article
      className="f-panel nws-cmd-card"
      data-testid="terminal-panel-calendar"
    >
      <div className="nws-cmd-card-head nws-cal-toolbar">
        <div className="nws-cmd-pills-inline">
          {(
            [
              ["all", "All"],
              ["high", "High"],
              ["medium", "Med"],
              ["low", "Low"],
            ] as const
          ).map(([imp, lbl]) => (
            <button
              key={imp}
              type="button"
              data-testid={`cal-impact-${imp}`}
              className={`nws-cat-pill ${calImpact === imp ? "is-active" : ""}`}
              onClick={() => setCalImpact(imp)}
            >
              {t(lbl)}
            </button>
          ))}
        </div>
        <div className="nws-cal-controls">
          {calendarCategories.length > 1 && (
            <select
              className="nws-cmd-mini-select"
              data-testid="cal-category-select"
              aria-label={t("Category")}
              value={calCategory}
              onChange={(e) => setCalCategory(e.target.value)}
            >
              <option value="all">{t("All")}</option>
              {calendarCategories.map((cat) => (
                <option key={cat} value={cat}>
                  {cat}
                </option>
              ))}
            </select>
          )}
          {calendarRegions.length > 1 && (
            <select
              className="nws-cmd-mini-select"
              data-testid="cal-region-select"
              aria-label={t("Region")}
              value={calRegion}
              onChange={(e) => setCalRegion(e.target.value)}
            >
              <option value="all">{t("All")}</option>
              {calendarRegions.map((reg) => (
                <option key={reg} value={reg}>
                  {reg}
                </option>
              ))}
            </select>
          )}
          <button
            type="button"
            className="f-icon-btn"
            title={t("Macro Blackout")}
            aria-label={t("Macro Blackout")}
            onClick={createMacroBlackoutTask}
          >
            <Zap size={12} aria-hidden="true" />
          </button>
        </div>
      </div>
      {nextHighImpact && (
        <div className="nws-cal-next f-mono" data-testid="cal-next-high">
          <Calendar size={11} aria-hidden="true" />
          <span>{`${nextHighImpact.label} · ${nextHighImpact.countdown}`}</span>
        </div>
      )}
      <div className="nws-cmd-cal-list">
        {upcomingCalendar.length === 0 ? (
          <p className="nws-empty-inline">{t("No upcoming macro events")}</p>
        ) : (
          upcomingCalendar.map((ev) => {
            const isPast =
              ev.time > 0 && ev.time < Math.floor(Date.now() / 1000) - 3600;
            return (
              <div
                key={ev.id}
                className={`nws-cmd-cal-row is-imp-${ev.impact || "low"} ${isPast ? "is-past" : ""}`}
              >
                <span
                  className={`f-pill f-mono ${ev.impact === "high" ? "is-danger" : ""}`}
                >
                  {ev.country || ev.impact.toUpperCase()}
                </span>
                <div className="nws-cmd-cal-info">
                  <strong>{ev.title}</strong>
                  <span className="f-mono nws-pill-count">
                    {`${formatCalTime(ev.time)} · ${ev.category}${ev.forecast ? ` · Est ${ev.forecast}` : ""}${ev.previous ? ` · Prev ${ev.previous}` : ""}`}
                  </span>
                </div>
              </div>
            );
          })
        )}
      </div>
    </article>
  );

  const screenerPane: ReactNode = (
    <article
      className="f-panel nws-cmd-card"
      data-testid="terminal-panel-screener"
    >
      <div className="nws-cmd-card-head is-compact-end">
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
          ).map((row) => {
            const barPct = Number.isFinite(row.chg)
              ? Math.min(100, Math.round(Math.abs(row.chg) * 9))
              : 0;
            return (
              <div key={row.key} className="nws-cmd-wl-row">
                <button
                  type="button"
                  className="nws-cmd-wl-sym"
                  onClick={() =>
                    onOpenTickerChart(row.symbol, undefined, row.venue)
                  }
                >
                  <AssetBadge symbol={row.symbol} size="sm" />
                  <strong>{row.symbol}</strong>
                  <span className="f-mono nws-pill-count">{row.meta}</span>
                </button>
                <span className="f-mono nws-cmd-wl-px">
                  {formatPriceSmart(row.price)}
                </span>
                <span
                  className={`f-mono nws-cmd-wl-chg ${row.chg >= 0 ? "is-bull" : "is-bear"}`}
                >
                  {barPct > 0 && (
                    <span
                      className="nws-chg-fill"
                      style={{ width: `${barPct}%` }}
                      aria-hidden="true"
                    />
                  )}
                  <span className="nws-chg-val">
                    {formatSignedPct(row.chg)}
                  </span>
                </span>
                <button
                  type="button"
                  className="f-icon-btn nws-row-trade-ico"
                  title={`${t("Trade")} ${row.symbol}`}
                  aria-label={`${t("Trade")} ${row.symbol}`}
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
                  <CandlestickChart size={12} aria-hidden="true" />
                </button>
              </div>
            );
          })}
        </div>
      ) : (
        <div className="nws-cmd-seas-grid f-mono">
          {(seasonality?.monthly ?? []).map((m) => (
            <div
              key={m.month}
              className={`nws-cmd-seas-cell ${m.avgRetPct >= 0 ? "is-bull" : "is-bear"}`}
            >
              <span>{m.label}</span>
              <strong>{formatSignedPct(m.avgRetPct)}</strong>
            </div>
          ))}
        </div>
      )}
    </article>
  );

  const seasonalityPane: ReactNode = (
    <article
      className="f-panel nws-cmd-card"
      data-testid="terminal-panel-seasonality"
    >
      <div className="nws-cmd-card-head">
        <div className="nws-cmd-pills-inline">
          {(["BTC", "ETH", "SOL"] as const).map((sym) => (
            <button
              key={sym}
              type="button"
              className={`nws-cat-pill f-mono ${seasonSymbol === sym ? "is-active" : ""}`}
              onClick={() => setSeasonSymbol(sym)}
            >
              {sym}
            </button>
          ))}
        </div>
      </div>
      <div className="nws-cmd-seas-grid f-mono">
        {(seasonality?.monthly ?? []).map((m) => (
          <div
            key={m.month}
            className={`nws-cmd-seas-cell ${m.avgRetPct >= 0 ? "is-bull" : "is-bear"}`}
          >
            <span>{m.label}</span>
            <strong>{formatSignedPct(m.avgRetPct)}</strong>
          </div>
        ))}
      </div>
    </article>
  );

  const defiPane: ReactNode = (
    <article className="f-panel nws-cmd-card" data-testid="terminal-panel-defi">
      {defiIntel && defiIntel.totalTvlUsd > 0 && (
        <div className="nws-cmd-card-head is-compact-end">
          <span className="f-mono nws-pill-count">
            {`TVL ${formatCompactUSD(defiIntel.totalTvlUsd)}`}
          </span>
        </div>
      )}
      <div className="nws-cmd-wl-list">
        {(defiIntel?.protocols ?? []).slice(0, 8).map((p) => (
          <div key={p.name} className="nws-cmd-wl-row">
            <span className="nws-cmd-wl-sym">
              <strong>{p.name}</strong>
              {p.chain && (
                <span className="f-mono nws-pill-count">{p.chain}</span>
              )}
            </span>
            <span className="f-mono nws-cmd-wl-px">
              {formatCompactUSD(p.tvlUsd)}
            </span>
            <span
              className={`f-mono nws-cmd-wl-chg ${p.change1dPct >= 0 ? "is-bull" : "is-bear"}`}
            >
              {formatSignedPct(p.change1dPct)}
            </span>
            <span className="f-mono nws-pill-count">
              {p.category || "DeFi"}
            </span>
          </div>
        ))}
        {(!defiIntel || defiIntel.protocols.length === 0) && (
          <p className="nws-empty-inline">{t("No market data yet")}</p>
        )}
      </div>
    </article>
  );

  const workflowsPane: ReactNode = (
    <article
      className="f-panel nws-cmd-card"
      data-testid="terminal-panel-workflows"
    >
      <div className="nws-cmd-card-head is-compact-end">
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

  const livetvPane: ReactNode = (
    <NewsLiveTvPanel
      core={core}
      t={t}
      compact
      onOpenFullModal={onOpenStreamsModal}
    />
  );

  // Track first instance of each pane kind so stable data-testids never duplicate on multi-instance desks.
  const firstInstanceByKind = useMemo(() => {
    const map = new Map<NewsPaneKind, string>();
    for (const p of activeDesk.panes) {
      if (!map.has(p.kind)) map.set(p.kind, p.instanceId);
    }
    return map;
  }, [activeDesk.panes]);

  function renderBentoPane(pane: NewsPaneInstance): ReactNode {
    const isPrimary = firstInstanceByKind.get(pane.kind) === pane.instanceId;
    const effTopic = resolveEffectiveTopic(activeDesk.topic, pane);
    const paneEvents = computeEventsForPane(pane);
    const filterSymbols = filterSymbolsForTopic(
      watchlistItems,
      paneEvents,
      effTopic,
    );

    switch (pane.kind) {
      case "heatmap":
        // Smart desk lens swap: when following Desk and user picks Geo/Commodities, surface Situation Map automatically.
        if (
          pane.scopeMode === "desk" &&
          (effTopic === "geo" || effTopic === "commodities")
        ) {
          return (
            <NewsSituationMap
              t={t}
              compact
              mapSummary={mapSummary}
              events={paneEvents}
              predictions={predictions?.markets ?? []}
              onOpenTickerChart={(sym, tone) =>
                handleTradeAsset(sym, undefined, tone)
              }
              onTradeMarket={onTradeMarket}
              onAskAgent={onAskAgent}
              onCreateAlertFromEvent={onCreateAlertFromEvent}
              onSelectWireEvent={(evId) => onSelectEventId(evId)}
            />
          );
        }
        return (
          <MarketSentimentTreemap
            t={t}
            instruments={instruments}
            marketTape={pulseSnapshot?.marketTape}
            events={paneEvents}
            filterSymbols={filterSymbols}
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
      case "matrix":
        return (
          <AssetCatalystMatrix
            t={t}
            instruments={instruments}
            perpsMatrix={perpsMatrix}
            marketTape={pulseSnapshot?.marketTape}
            events={paneEvents}
            filterSymbols={filterSymbols}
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
      case "scatter":
        return (
          <NarrativeVelocityScatter
            t={t}
            instruments={instruments}
            marketTape={pulseSnapshot?.marketTape}
            events={paneEvents}
            filterSymbols={filterSymbols}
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
      case "map":
        return (
          <NewsSituationMap
            t={t}
            compact
            mapSummary={mapSummary}
            events={paneEvents}
            predictions={predictions?.markets ?? []}
            onOpenTickerChart={(sym, tone) =>
              handleTradeAsset(sym, undefined, tone)
            }
            onTradeMarket={onTradeMarket}
            onAskAgent={onAskAgent}
            onCreateAlertFromEvent={onCreateAlertFromEvent}
            onSelectWireEvent={(evId) => onSelectEventId(evId)}
          />
        );
      case "wire":
        return renderWirePane(pane, isPrimary);
      case "story":
        return storyPane;
      case "watchlist":
        return renderWatchlistPane(pane, isPrimary);
      case "predictions":
        return renderPredictionsPane(pane, isPrimary);
      case "arbitrage":
        return renderArbitragePane();
      case "livetv":
        return livetvPane;
      case "pulse":
        return renderPulsePane(pane, isPrimary);
      case "breadth":
        return renderBreadthPane();
      case "calendar":
        return calendarPane;
      case "screener":
        return screenerPane;
      case "seasonality":
        return seasonalityPane;
      case "defi":
        return defiPane;
      case "study":
        return <NewsEventStudyPanel core={core} t={t} />;
      case "workflows":
        return workflowsPane;
      default:
        return null;
    }
  }

  // Freeform Dockview panes (preserved alongside Bento Command mode).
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

  const syntheticDeskPane = (kind: NewsPaneKind): NewsPaneInstance => ({
    instanceId: `dock-${kind}`,
    kind,
    colSpan: 6,
    rowSpan: 1,
    scopeMode: "desk",
  });

  const dockPanes: Record<NewsDockPaneId, ReactNode> = {
    heatmap: renderBentoPane(syntheticDeskPane("heatmap")),
    matrix: renderBentoPane(syntheticDeskPane("matrix")),
    scatter: renderBentoPane(syntheticDeskPane("scatter")),
    map: renderBentoPane(syntheticDeskPane("map")),
    wire: renderWirePane(syntheticDeskPane("wire"), true),
    story: storyPane,
    watchlist: renderWatchlistPane(syntheticDeskPane("watchlist"), true),
    predictions: renderPredictionsPane(syntheticDeskPane("predictions"), true),
    livetv: livetvPane,
    pulse: renderPulsePane(syntheticDeskPane("pulse"), true),
    calendar: calendarPane,
    screener: screenerPane,
    workflows: workflowsPane,
  };

  return (
    <div
      className={`nws-cmd-root ${layoutMode === "freeform" ? "is-freeform" : ""}`}
      data-testid="news-command-terminal"
    >
      {/* Unified Desk Template + Topic Lens + Add Pane + Layout Bar */}
      <div className="nws-cmd-lensbar">
        <div className="nws-cmd-desk-left">
          <div className="nws-cmd-panel-menu-wrap">
            <button
              type="button"
              className={`wt-btn-soft nws-cmd-mini-btn nws-desk-picker-btn ${templatesOpen ? "is-active" : ""}`}
              data-testid="terminal-templates-btn"
              aria-expanded={templatesOpen}
              onClick={() => {
                setTemplatesOpen((v) => !v);
                setAddPaneOpen(false);
              }}
            >
              <LayoutDashboard size={12} aria-hidden="true" />
              <span>{t(activeDesk.name)}</span>
              <ChevronDown size={11} aria-hidden="true" />
            </button>
            {templatesOpen && (
              <div
                className="nws-tpl-popover"
                data-testid="terminal-templates-modal"
              >
                <div className="nws-cmd-pop-head">
                  <strong>{t("Desk Templates")}</strong>
                  <button
                    type="button"
                    className="nws-cmd-reset-link"
                    data-testid="terminal-reset-desk-btn"
                    onClick={resetActiveDesk}
                  >
                    <RotateCcw size={10} aria-hidden="true" />
                    <span>{t("Reset desk")}</span>
                  </button>
                </div>
                <div className="nws-tpl-grid">
                  {NEWS_DESK_TEMPLATES.map((tpl) => {
                    const active = activeDesk.templateId === tpl.id;
                    return (
                      <button
                        key={tpl.id}
                        type="button"
                        data-testid={`template-card-${tpl.id}`}
                        className={`nws-tpl-item ${active ? "is-active" : ""}`}
                        onClick={() => selectDeskTemplate(tpl.id)}
                      >
                        <div className="nws-tpl-item-top">
                          <strong>{t(tpl.name)}</strong>
                          {active && <Check size={12} aria-hidden="true" />}
                        </div>
                        <span className="f-mono nws-pill-count">
                          {`${t(topicLabelKey(tpl.topic))} · ${tpl.panes.length} ${t("panes")}${tpl.autoPacks.length > 0 ? ` · ${tpl.autoPacks.length} ${t("packs")}` : ""}`}
                        </span>
                      </button>
                    );
                  })}
                </div>
                <label className="nws-tpl-auto-row">
                  <input
                    type="checkbox"
                    data-testid="terminal-auto-packs-toggle"
                    checked={autoEnableFeeds}
                    onChange={toggleAutoEnableFeeds}
                  />
                  <span>{t("Auto-enable matching feeds")}</span>
                </label>
              </div>
            )}
          </div>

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
                onClick={() => setDeskTopic(item.id)}
              >
                {t(item.label)}
              </button>
            ))}
          </div>
        </div>

        <div className="nws-cmd-lens-actions">
          {packBanner && (
            <div
              className="nws-pack-banner f-mono"
              data-testid="desk-pack-banner"
            >
              <span>{packBanner.message}</span>
              {packBanner.pendingPacks && (
                <button
                  type="button"
                  className="nws-cmd-reset-link"
                  disabled={activatingPacks}
                  onClick={() =>
                    void triggerPackActivation(packBanner.pendingPacks!)
                  }
                >
                  {t("Enable")}
                </button>
              )}
              <button
                type="button"
                className="nws-bento-act-btn"
                aria-label={t("Close")}
                onClick={() => setPackBanner(null)}
              >
                <X size={10} aria-hidden="true" />
              </button>
            </div>
          )}

          {layoutMode === "command" && (
            <div className="nws-cmd-panel-menu-wrap">
              <button
                type="button"
                className={`wt-btn-soft nws-cmd-mini-btn ${addPaneOpen ? "is-active" : ""}`}
                data-testid="terminal-add-pane-btn"
                aria-expanded={addPaneOpen}
                onClick={() => {
                  setAddPaneOpen((v) => !v);
                  setTemplatesOpen(false);
                }}
              >
                <Plus size={12} aria-hidden="true" />
                <span>{t("Add Pane")}</span>
              </button>
              {addPaneOpen && (
                <div
                  className="nws-add-pane-drawer"
                  data-testid="terminal-add-pane-drawer"
                >
                  <div className="nws-cmd-pop-head">
                    <strong>{t("Add Pane")}</strong>
                    <div className="nws-reader-view-seg" role="group">
                      <button
                        type="button"
                        aria-pressed={addPaneScope === "desk"}
                        className={addPaneScope === "desk" ? "is-active" : ""}
                        onClick={() => setAddPaneScope("desk")}
                      >
                        {t("Follow Desk")}
                      </button>
                      <button
                        type="button"
                        aria-pressed={addPaneScope === "pinned"}
                        className={addPaneScope === "pinned" ? "is-active" : ""}
                        onClick={() => setAddPaneScope("pinned")}
                      >
                        {t("Pin Filter")}
                      </button>
                    </div>
                  </div>
                  {addPaneScope === "pinned" && (
                    <div className="nws-bento-pop-pills">
                      {NEWS_TOPIC_OPTIONS.map((opt) => (
                        <button
                          key={opt.id}
                          type="button"
                          className={`nws-cat-pill ${addPaneTopic === opt.id ? "is-active" : ""}`}
                          onClick={() => setAddPaneTopic(opt.id)}
                        >
                          {t(opt.label)}
                        </button>
                      ))}
                    </div>
                  )}
                  <div className="nws-add-pane-groups">
                    {ADD_PANE_GROUPS.map((grp) => (
                      <div key={grp.id} className="nws-add-pane-grp">
                        <span className="nws-bento-pop-lbl">
                          {t(grp.label)}
                        </span>
                        <div className="nws-add-pane-grid">
                          {NEWS_PANE_CATALOG.filter(
                            (e) => e.group === grp.id,
                          ).map((entry) => (
                            <button
                              key={entry.kind}
                              type="button"
                              data-testid={`add-pane-kind-${entry.kind}`}
                              className="nws-add-pane-item"
                              onClick={() => handleAddPane(entry.kind)}
                            >
                              <PaneKindIcon kind={entry.kind} size={12} />
                              <span>{t(entry.label)}</span>
                            </button>
                          ))}
                        </div>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </div>
          )}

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
        <NewsBentoGrid
          t={t}
          deskTopic={activeDesk.topic}
          panes={activeDesk.panes}
          watchlistSections={wlSections}
          renderPaneBody={renderBentoPane}
          onReorder={(fromId, toId) =>
            updateActiveDesk((d) => ({
              ...d,
              panes: reorderPanes(d.panes, fromId, toId),
            }))
          }
          onResize={(
            instanceId: string,
            colSpan: PaneColSpan,
            rowSpan: PaneRowSpan,
          ) =>
            updateActiveDesk((d) => ({
              ...d,
              panes: resizePane(d.panes, instanceId, colSpan, rowSpan),
            }))
          }
          onUpdatePane={(instanceId, patch) =>
            updateActiveDesk((d) => ({
              ...d,
              panes: updatePaneConfig(d.panes, instanceId, patch),
            }))
          }
          onRemovePane={(instanceId) =>
            updateActiveDesk((d) => ({
              ...d,
              panes: removePaneInstance(d.panes, instanceId),
            }))
          }
        />
      )}
    </div>
  );
}
