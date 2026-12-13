import {
  memo,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { safeHttpsHref, type AgentV2CoreClient } from "../../agents-v2";
import { DATA_PLUGINS_CHANGED_EVENT } from "../../data-plugins";
import { useLivePrice } from "../../live-price-store";
import {
  cleanDisplayTicker,
  loadSharedWatchlistItems,
  loadUnifiedMarketSnapshot,
  readNewsVenueScope,
  venueMatchesScope,
  writeNewsVenueScope,
  type NewsVenueScope,
} from "../../unified-markets";
import {
  Activity,
  AlignJustify,
  BarChart3,
  CandlestickChart,
  Check,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  GitFork,
  Globe2,
  LayoutDashboard,
  LayoutGrid,
  List,
  MessageSquare,
  Monitor,
  Play,
  Plus,
  RotateCcw,
  ShieldCheck,
  SlidersHorizontal,
  Sparkles,
  Trash2,
  X,
  Zap,
} from "../../icons";
import {
  DEFAULT_WATCHLIST_ITEMS,
  fetchDeFiLlamaIntel,
  fetchEconomicCalendar,
  fetchPerpsMatrix,
  fetchScreenerHeatmap,
  fetchSeasonality,
  inferWatchlistSection,
  startCoreMarketFeeds,
  type DeFiLlamaIntelSnapshot,
  type EconomicCalendarSnapshot,
  type Instrument,
  type MarketRequestClient,
  type PerpsMatrixSnapshot,
  type ScreenerHeatmapSnapshot,
  type SeasonalitySnapshot,
  type WatchlistItem,
} from "../../market-data";
import { BASE58_MINT_RE, lookupSolanaTokenMeta } from "../../wallets";
import {
  activateIntelPacks,
  baseTickerFromSymbol,
  displayEventSummary,
  displayEventTitle,
  eventMatchesTopic,
  formatCatalystLabel,
  formatCompactUSD,
  formatMarketEndDate,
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
import {
  MarketSentimentTreemap,
  type TreemapColorMode,
} from "./MarketSentimentTreemap";
import { NarrativeVelocityScatter } from "./NarrativeVelocityScatter";
import { NewsTerminalGrid } from "./NewsTerminalGrid";
import {
  NewsCalendarView,
  type CalendarImpactFilter,
  type CalendarViewMode,
} from "./NewsCalendarView";
import {
  addPaneInstance,
  addTabToPane,
  createCustomNewsTemplate,
  createWorkspaceFromTemplate,
  filterSymbolsForTopic,
  filterWatchlistForTopic,
  loadCustomNewsTemplates,
  loadDeskStore,
  NEWS_DESK_TEMPLATES,
  NEWS_PANE_CATALOG,
  NEWS_TOPIC_OPTIONS,
  readAutoPacksPref,
  removePaneInstance,
  removePaneTab,
  resolveEffectiveTopic,
  saveCustomNewsTemplates,
  saveDeskStore,
  selectPaneTab,
  updatePaneConfig,
  writeAutoPacksPref,
  type NewsDeskStore,
  type NewsDeskTemplate,
  type NewsDeskWorkspace,
  type NewsPaneInstance,
  type NewsPaneKind,
  type NewsTopicKey,
} from "./news-desk-templates";
import { NewsEventStudyPanel } from "./NewsEventStudyPanel";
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

export interface NewsCommandTerminalProps {
  core: MarketRequestClient & AgentV2CoreClient;
  t: (key: string) => string;
  mapSummary: IntelMapSummary | null;
  events: IntelEvent[];
  selectedEvent: IntelEvent | null;
  selectedAnalysis: NewsAnalysis | null;
  analyzingStory: boolean;
  translatingEvent?: boolean;
  translateTargetLang?: string;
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
  onTranslateEvent?: (ev: IntelEvent) => void;
  onCreateAlertFromEvent: (ev: IntelEvent) => void;
  onCreateTaskFromArbitrage: (arb: PredictionArbitrage) => void;
  onLaunchDeskBrief: (headlines: IntelEvent[]) => void;
  liveTvChannelId?: string;
  onSelectLiveTvChannel?: (channelId: string) => void;
  onOpenStreamsModal: () => void;
  onNavigateTasks: () => void;
  onOpenFullWire: () => void;
  onOpenFullCalendar?: () => void;
  onFeedsActivated?: () => void;
  subbarCenterHost?: HTMLElement | null;
  subbarActionsHost?: HTMLElement | null;
  onTopicChange?: (topic: NewsTopicKey) => void;
  onInstrumentsLoaded?: (instruments: Instrument[]) => void;
}

const LENS_ITEMS: ReadonlyArray<{ id: TerminalLens; label: string }> = [
  { id: "all", label: "All" },
  { id: "markets", label: "Markets" },
  { id: "crypto", label: "Crypto" },
  { id: "macro", label: "Macro" },
  { id: "equities", label: "Equities" },
  { id: "commodities", label: "Commodities" },
  { id: "geo", label: "Geo" },
];

const CLICKBAIT_TITLE_RE =
  /\b(price\s+prediction|could\s+(?:rise|surge|soar|rally|jump|crash|plunge|hit\s+\$?\d)|might\s+(?:rise|hit|reach|soar)|here'?s\s+why|what\s+you\s+need\s+to\s+know|should\s+you\s+buy|is\s+it\s+too\s+late\s+to\s+buy|analyst\s+predicts)\b/i;

function isSignalHeadline(ev: IntelEvent): boolean {
  if (ev.isOpinion || ev.isHistorical) return false;
  if (CLICKBAIT_TITLE_RE.test(ev.title)) return false;
  if (
    (ev.importance ?? 0) >= 45 ||
    ev.urgency >= 0.45 ||
    (ev.uniquePublishers ?? 1) >= 2 ||
    ev.lane === "fast"
  ) {
    return true;
  }
  return Boolean(
    ev.catalyst && ev.catalyst !== "general" && ev.catalyst !== "rumor",
  );
}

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
  translatingEvent,
  translateTargetLang,
  matchedMarkets,
  pulseSnapshot,
  sentimentPulse,
  predictions,
  predVenue: _predVenue,
  sentimentText,
  sentimentTone: _sentimentTone,
  onSelectPredVenue: _onSelectPredVenue,
  onSelectEventId,
  onOpenTickerChart,
  onQuickTrade,
  onTradeMarket,
  onAskAgent,
  onAnalyzeEvent,
  onTranslateEvent,
  onCreateAlertFromEvent,
  onCreateTaskFromArbitrage: _onCreateTaskFromArbitrage,
  onLaunchDeskBrief,
  liveTvChannelId,
  onSelectLiveTvChannel,
  onOpenStreamsModal,
  onNavigateTasks,
  onOpenFullWire,
  onOpenFullCalendar,
  onFeedsActivated,
  subbarCenterHost,
  subbarActionsHost,
  onTopicChange,
  onInstrumentsLoaded,
}: NewsCommandTerminalProps) {
  const [deskStore, setDeskStore] = useState<NewsDeskStore>(() =>
    loadDeskStore(),
  );
  const [showOriginalById, setShowOriginalById] = useState<
    Record<string, boolean>
  >({});
  const [autoEnableFeeds, setAutoEnableFeeds] = useState<boolean>(() =>
    readAutoPacksPref(),
  );
  const [packBanner, setPackBanner] = useState<{
    message: string;
    pendingPacks?: string[];
  } | null>(null);
  const [activatingPacks, setActivatingPacks] = useState(false);

  const [templatesOpen, setTemplatesOpen] = useState(false);
  const [customTemplates, setCustomTemplates] = useState<NewsDeskTemplate[]>(
    () => loadCustomNewsTemplates(),
  );
  const [saveTplOpen, setSaveTplOpen] = useState(false);
  const [saveTplDraft, setSaveTplDraft] = useState("");
  const [topicMenuOpen, setTopicMenuOpen] = useState(false);
  const [addPaneOpen, setAddPaneOpen] = useState(false);
  const [addPaneScope, setAddPaneScope] = useState<"desk" | "pinned">("desk");
  const [addPaneTopic, setAddPaneTopic] = useState<NewsTopicKey>("crypto");
  const templatesMenuRef = useRef<HTMLDivElement | null>(null);
  const topicMenuRef = useRef<HTMLDivElement | null>(null);
  const addPaneMenuRef = useRef<HTMLDivElement | null>(null);

  const [readerView, setReaderView] = useState<"summary" | "graph">("summary");
  const [heatmapMode, setHeatmapMode] = useState<TreemapColorMode>("price");
  const [velocityView, setVelocityView] = useState<"bars" | "plot">("bars");
  const [wireQualityMode, setWireQualityMode] = useState<"all" | "signal">(
    "all",
  );
  const [collapsedInlineId, setCollapsedInlineId] = useState("");
  const [userPickedWireId, setUserPickedWireId] = useState("");
  const [calCompactView, setCalCompactView] =
    useState<CalendarViewMode>("list");
  const [calCompactImpact, setCalCompactImpact] =
    useState<CalendarImpactFilter>("all");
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

  const [watchlistItems, setWatchlistItems] = useState<WatchlistItem[]>(() =>
    defaultWatchlistItems(),
  );
  const [instruments, setInstruments] = useState<Instrument[]>([]);
  const [venueScope, setVenueScope] = useState<NewsVenueScope>(() =>
    readNewsVenueScope(),
  );
  const [marketRefreshNonce, setMarketRefreshNonce] = useState(0);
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

  useEffect(() => {
    onTopicChange?.(activeDesk.topic);
  }, [activeDesk.topic, onTopicChange]);

  useEffect(() => {
    if (instruments.length > 0) {
      onInstrumentsLoaded?.(instruments);
    }
  }, [instruments, onInstrumentsLoaded]);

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
      await startCoreMarketFeeds(core, { scope: "news" }).catch(() => {});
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

  function handleSaveCustomTemplate(name: string) {
    const created = createCustomNewsTemplate(name, activeDesk);
    setCustomTemplates((prev) => {
      const next = [created, ...prev].slice(0, 24);
      saveCustomNewsTemplates(next);
      return next;
    });
  }

  function handleApplyCustomTemplate(tpl: NewsDeskTemplate) {
    setTemplatesOpen(false);
    setWlManualOverrides({});
    updateStore((prev) => ({
      ...prev,
      activeDeskId: tpl.id,
      desks: {
        ...prev.desks,
        [tpl.id]: {
          id: tpl.id,
          name: tpl.name,
          templateId: tpl.id,
          topic: tpl.topic,
          autoPacks: [...tpl.autoPacks],
          panes: tpl.panes.map((p, idx) => ({
            ...p,
            instanceId: `${tpl.id}-${p.kind}-${idx + 1}`,
          })),
        },
      },
    }));
  }

  function handleDeleteCustomTemplate(tplId: string) {
    setCustomTemplates((prev) => {
      const next = prev.filter((item) => item.id !== tplId);
      saveCustomNewsTemplates(next);
      return next;
    });
  }

  function toggleAutoEnableFeeds() {
    setAutoEnableFeeds((prev) => {
      const next = !prev;
      writeAutoPacksPref(next);
      return next;
    });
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

  // Refresh unified markets & watchlist when #trade or #data mutates them.
  useEffect(() => {
    const bump = () => setMarketRefreshNonce((n) => n + 1);
    window.addEventListener("fased:watchlists-updated", bump);
    window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, bump);
    return () => {
      window.removeEventListener("fased:watchlists-updated", bump);
      window.removeEventListener(DATA_PLUGINS_CHANGED_EVENT, bump);
    };
  }, []);

  // Hydrate unified multi-asset quotes (shared with #trade), macro calendar, screener/funding, seasonality, DeFi, and news workflows.
  useEffect(() => {
    if (core.mode !== "ready") return;
    const controller = new AbortController();
    let active = true;
    void Promise.all([
      loadUnifiedMarketSnapshot(core, { signal: controller.signal }).catch(
        () => null,
      ),
      loadSharedWatchlistItems(core, { signal: controller.signal }).catch(
        () => null,
      ),
      fetchEconomicCalendar(core, 30, controller.signal).catch(() => null),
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
    ]).then(([marketSnap, wlSnap, cal, scr, perps, seas, defi, tasks]) => {
      if (!active) return;
      if (marketSnap) setInstruments(marketSnap.instruments);
      if (wlSnap && wlSnap.items.length > 0) {
        setWatchlistItems(wlSnap.items);
        const solMints = Array.from(
          new Set(
            wlSnap.items
              .filter(
                (it) =>
                  it.venue.toLowerCase() === "solana" &&
                  BASE58_MINT_RE.test(it.symbol.trim()),
              )
              .map((it) => it.symbol.trim()),
          ),
        ).slice(0, 30);
        if (solMints.length > 0) {
          void lookupSolanaTokenMeta(core, solMints)
            .then((metaRes) => {
              if (!active || !metaRes?.tokens) return;
              const solInstruments: Instrument[] = [];
              for (const [mint, meta] of Object.entries(metaRes.tokens)) {
                if (!meta) continue;
                solInstruments.push({
                  venue: "solana",
                  symbol: mint,
                  base: meta.symbol || mint.slice(0, 6),
                  quote: "USD",
                  assetClass: "solana_spl",
                  markPrice: meta.priceUsd ?? 0,
                  change24hPct: meta.change24hPct ?? undefined,
                  volume24hUsd: meta.volume24hUsd,
                  updatedAt: Math.floor(Date.now() / 1000),
                });
              }
              if (solInstruments.length > 0) {
                setInstruments((prev) => {
                  const existing = new Set(
                    prev.map(
                      (i) =>
                        `${i.venue.toLowerCase()}:${i.symbol.toUpperCase()}`,
                    ),
                  );
                  const merged = [...prev];
                  for (const si of solInstruments) {
                    const k = `solana:${si.symbol.toUpperCase()}`;
                    if (!existing.has(k)) merged.push(si);
                  }
                  return merged;
                });
              }
            })
            .catch(() => {});
        }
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
  }, [core, seasonSymbol, marketRefreshNonce]);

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

  const scopedInstruments = useMemo(() => {
    if (venueScope === "all") return instruments;
    return instruments.filter((inst) =>
      venueMatchesScope(inst.venue, venueScope),
    );
  }, [instruments, venueScope]);

  const scopedWatchlistItems = useMemo(() => {
    if (venueScope === "all") return watchlistItems;
    return watchlistItems.filter((item) =>
      venueMatchesScope(item.venue, venueScope),
    );
  }, [watchlistItems, venueScope]);

  const wlSections = useMemo(() => {
    const set = new Set<string>(["All"]);
    for (const item of scopedWatchlistItems) {
      if (item.section) set.add(item.section);
    }
    return Array.from(set);
  }, [scopedWatchlistItems]);

  const instLookup = useMemo(() => {
    const map = new Map<string, Instrument>();
    for (const inst of instruments) {
      map.set(`${inst.venue.toLowerCase()}:${inst.symbol.toUpperCase()}`, inst);
      const clean = cleanDisplayTicker(inst.symbol, inst.base);
      if (clean && !map.has(`*:${clean}`)) {
        map.set(`*:${clean}`, inst);
      }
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

  const hasStoryPane = useMemo(
    () => activeDesk.panes.some((p) => p.kind === "story"),
    [activeDesk.panes],
  );

  function renderStoryBodyControls(
    ev: IntelEvent,
    ownsTestIds: boolean,
  ): ReactNode {
    const showOrig = Boolean(showOriginalById[ev.id]);
    const hasTr = Boolean(
      ev.translatedTitle && ev.translatedTitle !== ev.title,
    );
    const summaryText = displayEventSummary(ev, showOrig);
    const evAnalysis = activeEvent?.id === ev.id ? selectedAnalysis : undefined;
    const evMarkets = activeEvent?.id === ev.id ? matchedMarkets : [];

    return (
      <div className="nws-wire-inline-drawer">
        <div className="nws-wire-inline-head">
          <span className="nws-wire-inline-src f-mono" title={ev.sourceName}>
            {ev.sourceName}
          </span>
          <div className="nws-reader-meta-right">
            {hasTr && (
              <div
                className="nws-translate-bar is-inline"
                data-testid={ownsTestIds ? "news-translation-bar" : undefined}
              >
                <span className="f-mono nws-pill-count">
                  {showOrig
                    ? t("Original")
                    : `${t("Translated")} (${(ev.translatedLang || translateTargetLang || "").toUpperCase()})`}
                </span>
                <button
                  type="button"
                  className="nws-translate-toggle"
                  data-testid={
                    ownsTestIds ? "news-translation-toggle" : undefined
                  }
                  onClick={() =>
                    setShowOriginalById((prev) => ({
                      ...prev,
                      [ev.id]: !showOrig,
                    }))
                  }
                >
                  {showOrig ? t("Show translated") : t("Show original")}
                </button>
              </div>
            )}
            <div
              className="nws-reader-view-seg is-icon-seg"
              role="group"
              data-testid={ownsTestIds ? "reader-view-toggle" : undefined}
              aria-label={t("Impact Graph")}
            >
              <button
                type="button"
                data-testid={ownsTestIds ? "reader-view-summary" : undefined}
                title={t("Summary")}
                aria-label={t("Summary")}
                aria-pressed={readerView === "summary"}
                className={readerView === "summary" ? "is-active" : ""}
                onClick={() => setReaderView("summary")}
              >
                <AlignJustify size={11} aria-hidden="true" />
              </button>
              <button
                type="button"
                data-testid={ownsTestIds ? "reader-view-graph" : undefined}
                title={t("Graph")}
                aria-label={t("Graph")}
                aria-pressed={readerView === "graph"}
                className={readerView === "graph" ? "is-active" : ""}
                onClick={() => setReaderView("graph")}
              >
                <GitFork size={11} aria-hidden="true" />
              </button>
            </div>
          </div>
        </div>

        {readerView === "graph" ? (
          <StoryImpactGraph
            t={t}
            event={ev}
            matchedMarkets={evMarkets}
            marketTape={pulseSnapshot?.marketTape}
            onOpenTickerChart={(sym, sent) =>
              handleTradeAsset(
                sym,
                undefined,
                sent,
                sym,
                ev.title,
                ev.publishedAt,
              )
            }
            onTradeMarket={onTradeMarket}
            onCreateAlertFromEvent={onCreateAlertFromEvent}
          />
        ) : (
          <>
            {summaryText && (
              <p className="nws-cmd-story-summary">{summaryText}</p>
            )}
            {evAnalysis && (
              <div
                className="nws-analysis-box"
                data-testid={ownsTestIds ? "intel-story-analysis" : undefined}
              >
                <div className="nws-analysis-head f-mono">
                  <span>{`${t("Thesis")} · ${evAnalysis.action.toUpperCase()}`}</span>
                  <span>{`Mat ${evAnalysis.materiality} · Surp ${evAnalysis.surprise}`}</span>
                </div>
                <p className="nws-analysis-body">{evAnalysis.thesis}</p>
              </div>
            )}
            {ev.tickers?.[0] && (
              <NewsReactionSparkline
                core={core}
                symbol={ev.tickers[0]}
                publishedAt={ev.publishedAt}
                sentiment={ev.sentiment}
                t={t}
                onOpenTickerChart={(sym, sent) => onOpenTickerChart(sym, sent)}
              />
            )}
          </>
        )}

        {evMarkets.length > 0 && (
          <div className="nws-cmd-story-poly">
            {evMarkets.slice(0, 1).map((mkt) => {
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

        <div className="nws-reader-actions is-compact-row">
          <button
            type="button"
            className="wt-btn-rose-sm"
            data-testid={ownsTestIds ? "story-ask-chat-btn" : undefined}
            title={t("Ask in Chat")}
            onClick={() => onAskAgent(ev)}
          >
            <MessageSquare size={12} aria-hidden="true" />
            <span>{t("Chat")}</span>
          </button>
          {ev.tickers?.[0] && (
            <button
              type="button"
              className="wt-btn-soft"
              data-testid={ownsTestIds ? "story-quick-trade-btn" : undefined}
              title={`${t("Trade")} ${ev.tickers[0]}`}
              onClick={() =>
                handleTradeAsset(
                  ev.tickers![0],
                  undefined,
                  ev.sentiment,
                  ev.tickers![0],
                  ev.title,
                  ev.publishedAt,
                )
              }
            >
              <CandlestickChart size={12} aria-hidden="true" />
              <span>{cleanDisplayTicker(ev.tickers[0])}</span>
            </button>
          )}
          {ev.storyId && (
            <button
              type="button"
              className="f-icon-btn"
              data-testid={ownsTestIds ? "news-analyze-story-btn" : undefined}
              title={t("Analyze")}
              aria-label={t("Analyze")}
              disabled={analyzingStory}
              onClick={() => onAnalyzeEvent(ev)}
            >
              <Sparkles size={12} aria-hidden="true" />
            </button>
          )}
          {onTranslateEvent && (
            <button
              type="button"
              className="f-icon-btn"
              data-testid={ownsTestIds ? "news-translate-btn" : undefined}
              title={`${t("Translate")} (${(translateTargetLang || "en").toUpperCase()})`}
              aria-label={t("Translate")}
              disabled={translatingEvent}
              onClick={() => onTranslateEvent(ev)}
            >
              <Globe2 size={12} aria-hidden="true" />
            </button>
          )}
          <button
            type="button"
            className="f-icon-btn"
            data-testid={ownsTestIds ? "story-create-task-btn" : undefined}
            title={t("Create Task")}
            aria-label={t("Create Task")}
            onClick={() => onCreateAlertFromEvent(ev)}
          >
            <Zap size={12} aria-hidden="true" />
          </button>
          {safeHttpsHref(ev.url) && (
            <a
              href={safeHttpsHref(ev.url)}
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
      </div>
    );
  }

  function renderWirePane(
    pane: NewsPaneInstance,
    isPrimary: boolean,
  ): ReactNode {
    const rawPaneEvents = computeEventsForPane(pane);
    const paneEvents =
      wireQualityMode === "signal"
        ? rawPaneEvents.filter(isSignalHeadline)
        : rawPaneEvents;
    const deduped = deduplicateHeadlines(paneEvents, 160);
    const fallbackActiveId =
      activeEvent && deduped.some((d) => d.primary.id === activeEvent.id)
        ? activeEvent.id
        : (deduped[0]?.primary.id ?? "");

    return (
      <section
        className="f-panel nws-cmd-wire-card"
        aria-label={t("News Wire")}
      >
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
              const isSelected = fallbackActiveId === ev.id;
              const isStoryOpen =
                !hasStoryPane && isSelected && collapsedInlineId !== ev.id;
              const isClusterExpanded = expandedClusterId === ev.id;
              const showOrig = Boolean(showOriginalById[ev.id]);
              const sentCls =
                ev.sentiment === "bullish"
                  ? "is-sent-bull"
                  : ev.sentiment === "bearish"
                    ? "is-sent-bear"
                    : "is-sent-neutral";
              const impVal = ev.importance ?? Math.round(ev.urgency * 100);
              const sigDots =
                ev.lane === "fast" || impVal >= 70
                  ? 3
                  : impVal >= 45 || item.totalSources >= 2
                    ? 2
                    : 1;
              return (
                <div
                  key={ev.id}
                  data-testid={
                    isStoryOpen && isPrimary ? "intel-inspector" : undefined
                  }
                  className={`nws-cmd-wire-row ${sentCls} ${sigDots === 3 ? "is-high-impact" : ""} ${isSelected ? "is-selected" : ""} ${isStoryOpen ? "is-expanded" : ""}`}
                >
                  <button
                    type="button"
                    className="nws-cmd-wire-main"
                    aria-expanded={!hasStoryPane ? isStoryOpen : undefined}
                    onClick={() => {
                      if (
                        !hasStoryPane &&
                        isSelected &&
                        userPickedWireId === ev.id
                      ) {
                        setCollapsedInlineId((prev) =>
                          prev === ev.id ? "" : ev.id,
                        );
                      } else {
                        setCollapsedInlineId("");
                        setUserPickedWireId(ev.id);
                        onSelectEventId(ev.id);
                      }
                    }}
                  >
                    <div className="nws-wire-title-line">
                      <span className="nws-card-title">
                        {displayEventTitle(ev, showOrig)}
                      </span>
                      {!hasStoryPane && (
                        <span
                          className="nws-wire-expand-chev"
                          title={
                            isStoryOpen
                              ? t("Collapse story")
                              : t("Expand story")
                          }
                          aria-hidden="true"
                        >
                          {isStoryOpen ? (
                            <ChevronDown size={11} />
                          ) : (
                            <ChevronRight size={11} />
                          )}
                        </span>
                      )}
                    </div>
                  </button>
                  <div className="nws-wire-subline">
                    <div className="nws-cmd-wire-meta f-mono">
                      {ev.publishedAt > 0 && (
                        <span className="nws-wire-age">
                          {formatRelativeTime(ev.publishedAt)}
                        </span>
                      )}
                      <span
                        className={`nws-sig-dots ${sentCls}`}
                        title={`${sentimentText(ev.sentiment)} · ${impVal}`}
                        aria-hidden="true"
                      >
                        <i className="is-on" />
                        <i className={sigDots >= 2 ? "is-on" : ""} />
                        <i className={sigDots >= 3 ? "is-on" : ""} />
                      </span>
                      <NewsCategoryIcon
                        category={ev.category}
                        size={10}
                        t={t}
                      />
                      {ev.lane === "fast" && (
                        <span
                          className="nws-fast-ico"
                          title={t("Fast lane")}
                          aria-hidden="true"
                        >
                          <Zap size={9} />
                        </span>
                      )}
                      <SourceMonogramBadge
                        sourceName={ev.sourceName}
                        verified={ev.verified}
                      />
                    </div>
                    {((ev.tickers?.length ?? 0) > 0 ||
                      item.totalSources > 1) && (
                      <div className="nws-cmd-wire-chips">
                        {(ev.tickers ?? []).slice(0, 2).map((tk) => {
                          const cleanTk = cleanDisplayTicker(tk);
                          return (
                            <button
                              key={tk}
                              type="button"
                              className="nws-ticker-chip f-mono"
                              title={`${t("Trade")} ${cleanTk}`}
                              onClick={() =>
                                handleTradeAsset(
                                  tk,
                                  undefined,
                                  ev.sentiment,
                                  cleanTk,
                                  ev.title,
                                  ev.publishedAt,
                                )
                              }
                            >
                              <AssetBadge
                                symbol={tk}
                                label={cleanTk}
                                size="xs"
                              />
                              <span>{cleanTk}</span>
                            </button>
                          );
                        })}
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
                  </div>
                  {isStoryOpen && renderStoryBodyControls(ev, isPrimary)}
                  {isClusterExpanded && item.corroborating.length > 0 && (
                    <div className="nws-cmd-corrob-list">
                      {item.corroborating.slice(0, 4).map((c) => (
                        <button
                          key={c.id}
                          type="button"
                          className="nws-cmd-corrob-row"
                          onClick={() => {
                            setCollapsedInlineId("");
                            onSelectEventId(c.id);
                          }}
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
                className="nws-reader-view-seg is-icon-seg"
                role="group"
                data-testid="reader-view-toggle"
                aria-label={t("Impact Graph")}
              >
                <button
                  type="button"
                  data-testid="reader-view-summary"
                  title={t("Summary")}
                  aria-label={t("Summary")}
                  aria-pressed={readerView === "summary"}
                  className={readerView === "summary" ? "is-active" : ""}
                  onClick={() => setReaderView("summary")}
                >
                  <AlignJustify size={11} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  data-testid="reader-view-graph"
                  title={t("Graph")}
                  aria-label={t("Graph")}
                  aria-pressed={readerView === "graph"}
                  className={readerView === "graph" ? "is-active" : ""}
                  onClick={() => setReaderView("graph")}
                >
                  <GitFork size={11} aria-hidden="true" />
                </button>
              </div>
              {activeEvent.publishedAt > 0 && (
                <span className="nws-age f-mono">
                  {formatRelativeTime(activeEvent.publishedAt)}
                </span>
              )}
            </div>
          </div>

          {(() => {
            const showOrig = Boolean(showOriginalById[activeEvent.id]);
            const hasTr = Boolean(
              activeEvent.translatedTitle &&
              activeEvent.translatedTitle !== activeEvent.title,
            );
            return (
              <>
                <h2 className="nws-cmd-story-title">
                  {displayEventTitle(activeEvent, showOrig)}
                </h2>
                {hasTr && (
                  <div
                    className="nws-translate-bar"
                    data-testid="news-translation-bar"
                  >
                    <span className="f-mono nws-pill-count">
                      {showOrig
                        ? t("Original")
                        : `${t("Translated")} (${(activeEvent.translatedLang || translateTargetLang || "").toUpperCase()})`}
                    </span>
                    <button
                      type="button"
                      className="nws-translate-toggle"
                      data-testid="news-translation-toggle"
                      onClick={() =>
                        setShowOriginalById((prev) => ({
                          ...prev,
                          [activeEvent.id]: !showOrig,
                        }))
                      }
                    >
                      {showOrig ? t("Show translated") : t("Show original")}
                    </button>
                  </div>
                )}
              </>
            );
          })()}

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
              {displayEventSummary(
                activeEvent,
                Boolean(showOriginalById[activeEvent.id]),
              ) && (
                <p className="nws-cmd-story-summary">
                  {displayEventSummary(
                    activeEvent,
                    Boolean(showOriginalById[activeEvent.id]),
                  )}
                </p>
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

          <div className="nws-reader-actions is-compact-row">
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
                <span>{cleanDisplayTicker(activeEvent.tickers[0])}</span>
              </button>
            )}
            {activeEvent.storyId && (
              <button
                type="button"
                className="f-icon-btn"
                data-testid="news-analyze-story-btn"
                title={t("Analyze")}
                aria-label={t("Analyze")}
                disabled={analyzingStory}
                onClick={() => onAnalyzeEvent(activeEvent)}
              >
                <Sparkles size={12} aria-hidden="true" />
              </button>
            )}
            {onTranslateEvent && (
              <button
                type="button"
                className="f-icon-btn"
                data-testid="news-translate-btn"
                title={`${t("Translate")} (${(translateTargetLang || "en").toUpperCase()})`}
                aria-label={t("Translate")}
                disabled={translatingEvent}
                onClick={() => onTranslateEvent(activeEvent)}
              >
                <Globe2 size={12} aria-hidden="true" />
              </button>
            )}
            <button
              type="button"
              className="f-icon-btn"
              data-testid="story-create-task-btn"
              title={t("Create Task")}
              aria-label={t("Create Task")}
              onClick={() => onCreateAlertFromEvent(activeEvent)}
            >
              <Zap size={12} aria-hidden="true" />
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
      scopedWatchlistItems,
      effTopic,
      explicitSec,
    ).slice(0, 18);
    return (
      <article
        className="f-panel nws-cmd-card"
        data-testid={
          isPrimary
            ? "terminal-panel-watchlist"
            : `terminal-wl-${pane.instanceId}`
        }
      >
        <div className="nws-cmd-card-head nws-wl-head-strip">
          <div className="nws-cmd-pills-inline nws-wl-pills-row">
            {wlSections.slice(0, 5).map((sec) => (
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
          <select
            className="nws-cmd-mini-select nws-wl-venue-select"
            data-testid={isPrimary ? "wl-venue-scope-select" : undefined}
            aria-label={t("Venue")}
            title={t("Venue")}
            value={venueScope}
            onChange={(e) => {
              const next = e.target.value as NewsVenueScope;
              setVenueScope(next);
              writeNewsVenueScope(next);
            }}
          >
            <option value="all">{t("All")}</option>
            <option value="hyperliquid">Hyperliquid</option>
            <option value="lighter">Lighter</option>
            <option value="solana">Solana</option>
            <option value="paper">{t("Paper")}</option>
          </select>
        </div>
        <div className="nws-cmd-wl-list">
          {list.length === 0 ? (
            <p className="nws-empty-inline">{t("No market data yet")}</p>
          ) : (
            list.map((item) => {
              const symKey = `${item.venue.toLowerCase()}:${item.symbol.toUpperCase()}`;
              const cleanSym = cleanDisplayTicker(item.symbol, item.label);
              const base = baseTickerFromSymbol(item.symbol);
              const cached =
                instLookup.get(symKey) ??
                instLookup.get(`*:${cleanSym}`) ??
                instLookup.get(`*:${base}`);
              return (
                <LiveNewsWatchlistRow
                  key={`${item.venue}-${item.symbol}`}
                  item={item}
                  displayTicker={cleanSym}
                  base={base}
                  fallbackInstrument={cached}
                  isPrimary={isPrimary}
                  t={t}
                  onOpenTickerChart={onOpenTickerChart}
                  onQuickTrade={handleTradeAsset}
                />
              );
            })
          )}
        </div>
      </article>
    );
  }

  function renderPredictionsPane(
    pane: NewsPaneInstance,
    isPrimary: boolean,
  ): ReactNode {
    const effTopic = resolveEffectiveTopic(activeDesk.topic, pane);
    let list = (predictions?.markets ?? []).filter(
      (m) => m.venue.toLowerCase() === "polymarket",
    );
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
        <div
          className="nws-cmd-pred-list"
          data-testid={isPrimary ? "intel-predictions-list" : undefined}
        >
          {visible.length === 0 ? (
            <p className="nws-empty-inline">
              {t("No active markets for this filter.")}
            </p>
          ) : (
            visible.map((mkt) => {
              const yesPct = Math.max(
                1,
                Math.min(99, Math.round(mkt.yesProb * 100)),
              );
              const noPct = 100 - yesPct;
              return (
                <div key={mkt.id} className="nws-cmd-pred-row">
                  <div className="nws-cmd-pred-top">
                    <span className="nws-cmd-pred-q">
                      <span>{mkt.question}</span>
                    </span>
                    <div className="nws-cmd-pred-right">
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
                    </div>
                  </div>
                  <div className="nws-prob-split-bar" aria-hidden="true">
                    <div
                      className="nws-prob-yes"
                      style={{ width: `${yesPct}%` }}
                    />
                    <div
                      className="nws-prob-no"
                      style={{ width: `${noPct}%` }}
                    />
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
            })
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

    const alignLabel = sentiment4D
      ? t(
          sentiment4D.alignment === "aligned"
            ? "Aligned"
            : sentiment4D.alignment === "diverging"
              ? "Diverging"
              : "Neutral",
        )
      : undefined;

    const fourDRows = sentiment4D
      ? [
          {
            label: t("Tone"),
            val: `${sentiment4D.toneScore >= 0 ? "+" : ""}${sentiment4D.toneScore.toFixed(2)}`,
            pct: Math.min(
              100,
              Math.round(Math.abs(sentiment4D.toneScore) * 100),
            ),
            tone:
              sentiment4D.toneScore > 0.08
                ? "is-bull"
                : sentiment4D.toneScore < -0.08
                  ? "is-bear"
                  : "is-neutral",
          },
          {
            label: t("Market Reaction"),
            val: sentiment4D.hasMarketData
              ? formatSignedDeltaPct(sentiment4D.marketScore * 100)
              : "—",
            pct: sentiment4D.hasMarketData
              ? Math.min(
                  100,
                  Math.round(Math.abs(sentiment4D.marketScore) * 100),
                )
              : 0,
            tone: !sentiment4D.hasMarketData
              ? "is-neutral"
              : sentiment4D.marketScore > 0.05
                ? "is-bull"
                : sentiment4D.marketScore < -0.05
                  ? "is-bear"
                  : "is-neutral",
          },
          {
            label: t("Crowd Odds"),
            val: sentiment4D.hasOddsData
              ? formatSignedDeltaPct(sentiment4D.crowdOddsScore * 100)
              : "—",
            pct: sentiment4D.hasOddsData
              ? Math.min(
                  100,
                  Math.round(Math.abs(sentiment4D.crowdOddsScore) * 100),
                )
              : 0,
            tone: !sentiment4D.hasOddsData
              ? "is-neutral"
              : sentiment4D.crowdOddsScore > 0.05
                ? "is-bull"
                : sentiment4D.crowdOddsScore < -0.05
                  ? "is-bear"
                  : "is-neutral",
          },
          {
            label: t("Velocity Z"),
            val: `${sentiment4D.velocityZScore.toFixed(1)}σ`,
            pct: Math.min(
              100,
              Math.round((Math.abs(sentiment4D.velocityZScore) / 3) * 100),
            ),
            tone:
              Math.abs(sentiment4D.velocityZScore) >= 1.5
                ? "is-accent"
                : "is-neutral",
          },
        ]
      : [];

    return (
      <article
        className="f-panel nws-cmd-card nws-pulse-compact"
        data-testid={
          isPrimary
            ? "news-sentiment-pulse"
            : `terminal-pulse-${pane.instanceId}`
        }
      >
        <NewsRegimeGauge score={score} t={t} alignmentLabel={alignLabel} />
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
        {fourDRows.length > 0 && (
          <div className="nws-4d-micro-list f-mono">
            {fourDRows.map((row) => (
              <div key={row.label} className="nws-4d-micro-row">
                <span className="nws-4d-micro-lbl">{row.label}</span>
                <span className="nws-4d-micro-track" aria-hidden="true">
                  <span
                    className={`nws-4d-micro-fill ${row.tone}`}
                    style={{
                      width: `${Math.max(row.pct > 0 ? 8 : 0, row.pct)}%`,
                    }}
                  />
                </span>
                <strong className={`nws-4d-micro-val ${row.tone}`}>
                  {row.val}
                </strong>
              </div>
            ))}
          </div>
        )}
        {(pulseSnapshot?.catalystHeatmap?.length ?? 0) > 0 && (
          <div className="nws-cmd-catalyst-pills">
            {pulseSnapshot!.catalystHeatmap.slice(0, 5).map((c) => (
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
    <NewsCalendarView
      core={core}
      t={t}
      compact
      hideCompactToolbar
      viewModeOverride={calCompactView}
      onViewModeChange={setCalCompactView}
      impactOverride={calCompactImpact}
      onImpactChange={setCalCompactImpact}
      calendarOverride={calendar}
      onCreateMacroBlackout={() => createMacroBlackoutTask()}
      onOpenFullCalendar={onOpenFullCalendar}
    />
  );

  const screenerPane: ReactNode = (
    <article
      className="f-panel nws-cmd-card"
      data-testid="terminal-panel-screener"
    >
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
            const cleanSym = cleanDisplayTicker(row.symbol);
            const barPct = Number.isFinite(row.chg)
              ? Math.min(100, Math.round(Math.abs(row.chg) * 9))
              : 0;
            return (
              <div key={row.key} className="nws-cmd-wl-row">
                <button
                  type="button"
                  className="nws-cmd-wl-sym"
                  title={`${cleanSym} · ${venueDisplayName(row.venue)}`}
                  onClick={() =>
                    onOpenTickerChart(row.symbol, undefined, row.venue)
                  }
                >
                  <AssetBadge
                    symbol={row.symbol}
                    venue={row.venue}
                    label={cleanSym}
                    size="sm"
                  />
                  <strong>{cleanSym}</strong>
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
                  title={`${t("Trade")} ${cleanSym}`}
                  aria-label={`${t("Trade")} ${cleanSym}`}
                  onClick={() =>
                    handleTradeAsset(
                      row.symbol,
                      row.venue,
                      undefined,
                      cleanSym,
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
      selectedChannelId={liveTvChannelId}
      onSelectChannel={onSelectLiveTvChannel}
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

    const hasDedicatedMapPane = activeDesk.panes.some((p) => p.kind === "map");

    switch (pane.kind) {
      case "heatmap":
        // Smart desk lens swap when a desk doesn't already have its own Map tab.
        if (
          !hasDedicatedMapPane &&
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
            instruments={scopedInstruments}
            marketTape={pulseSnapshot?.marketTape}
            events={paneEvents}
            filterSymbols={filterSymbols}
            colorMode={heatmapMode}
            onColorModeChange={setHeatmapMode}
            hideHeader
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
            instruments={scopedInstruments}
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
            instruments={scopedInstruments}
            marketTape={pulseSnapshot?.marketTape}
            events={paneEvents}
            filterSymbols={filterSymbols}
            viewMode={velocityView}
            hideHeader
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
        return renderPredictionsPane(pane, isPrimary);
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

  function renderBentoPaneControls(pane: NewsPaneInstance): ReactNode {
    const isPrimary = firstInstanceByKind.get(pane.kind) === pane.instanceId;
    const effTopic = resolveEffectiveTopic(activeDesk.topic, pane);
    const hasDedicatedMapPane = activeDesk.panes.some((p) => p.kind === "map");
    const swappedToMap =
      !hasDedicatedMapPane &&
      pane.kind === "heatmap" &&
      pane.scopeMode === "desk" &&
      (effTopic === "geo" || effTopic === "commodities");
    if (pane.kind === "heatmap" && !swappedToMap) {
      return (
        <div
          className="nws-reader-view-seg is-bento-seg"
          role="group"
          aria-label={t("Market & Sentiment Heatmap")}
        >
          <button
            type="button"
            data-testid={isPrimary ? "heatmap-mode-price" : undefined}
            title={t("Price 24h")}
            aria-pressed={heatmapMode === "price"}
            className={heatmapMode === "price" ? "is-active" : ""}
            onClick={() => setHeatmapMode("price")}
          >
            24h
          </button>
          <button
            type="button"
            data-testid={isPrimary ? "heatmap-mode-sentiment" : undefined}
            title={t("Sentiment")}
            aria-pressed={heatmapMode === "sentiment"}
            className={heatmapMode === "sentiment" ? "is-active" : ""}
            onClick={() => setHeatmapMode("sentiment")}
          >
            {t("Mood")}
          </button>
        </div>
      );
    }
    if (pane.kind === "scatter") {
      return (
        <div
          className="nws-reader-view-seg is-bento-seg is-icon-seg"
          role="group"
          aria-label={t("Velocity")}
        >
          <button
            type="button"
            data-testid={isPrimary ? "velocity-view-bars" : undefined}
            title={t("Bars")}
            aria-label={t("Bars")}
            aria-pressed={velocityView === "bars"}
            className={velocityView === "bars" ? "is-active" : ""}
            onClick={() => setVelocityView("bars")}
          >
            <BarChart3 size={11} aria-hidden="true" />
          </button>
          <button
            type="button"
            data-testid={isPrimary ? "velocity-view-plot" : undefined}
            title={t("Scatter")}
            aria-label={t("Scatter")}
            aria-pressed={velocityView === "plot"}
            className={velocityView === "plot" ? "is-active" : ""}
            onClick={() => setVelocityView("plot")}
          >
            <Activity size={11} aria-hidden="true" />
          </button>
        </div>
      );
    }
    if (pane.kind === "wire") {
      return (
        <>
          <div
            className="nws-reader-view-seg is-bento-seg"
            role="group"
            aria-label={t("News Wire")}
          >
            <button
              type="button"
              data-testid={isPrimary ? "wire-mode-all" : undefined}
              aria-pressed={wireQualityMode === "all"}
              className={wireQualityMode === "all" ? "is-active" : ""}
              onClick={() => setWireQualityMode("all")}
            >
              {t("All")}
            </button>
            <button
              type="button"
              data-testid={isPrimary ? "wire-mode-signal" : undefined}
              aria-pressed={wireQualityMode === "signal"}
              className={wireQualityMode === "signal" ? "is-active" : ""}
              onClick={() => setWireQualityMode("signal")}
            >
              {t("Signal")}
            </button>
          </div>
          <button
            type="button"
            className="nws-bento-act-btn"
            title={t("Open full wire")}
            aria-label={t("Open full wire")}
            onClick={onOpenFullWire}
          >
            <ExternalLink size={11} aria-hidden="true" />
          </button>
        </>
      );
    }
    if (pane.kind === "calendar") {
      return (
        <>
          <div
            className="nws-reader-view-seg is-bento-seg"
            role="group"
            aria-label={t("Calendar")}
          >
            <button
              type="button"
              data-testid={isPrimary ? "cal-impact-all" : undefined}
              aria-pressed={calCompactImpact === "all"}
              className={calCompactImpact === "all" ? "is-active" : ""}
              onClick={() => setCalCompactImpact("all")}
            >
              {t("All")}
            </button>
            <button
              type="button"
              data-testid={isPrimary ? "cal-impact-high" : undefined}
              aria-pressed={calCompactImpact === "high"}
              className={calCompactImpact === "high" ? "is-active" : ""}
              onClick={() => setCalCompactImpact("high")}
            >
              {t("High")}
            </button>
          </div>
          <div
            className="nws-reader-view-seg is-bento-seg is-icon-seg"
            role="group"
            aria-label={t("Calendar")}
          >
            <button
              type="button"
              data-testid={isPrimary ? "cal-compact-list" : undefined}
              title={t("Agenda")}
              aria-label={t("Agenda")}
              aria-pressed={calCompactView === "list"}
              className={calCompactView === "list" ? "is-active" : ""}
              onClick={() => setCalCompactView("list")}
            >
              <List size={11} aria-hidden="true" />
            </button>
            <button
              type="button"
              data-testid={isPrimary ? "cal-compact-grid" : undefined}
              title={t("Grid")}
              aria-label={t("Grid")}
              aria-pressed={calCompactView === "grid"}
              className={calCompactView === "grid" ? "is-active" : ""}
              onClick={() => setCalCompactView("grid")}
            >
              <LayoutGrid size={11} aria-hidden="true" />
            </button>
          </div>
          {onOpenFullCalendar && (
            <button
              type="button"
              className="nws-bento-act-btn"
              title={t("Calendar")}
              aria-label={t("Calendar")}
              onClick={onOpenFullCalendar}
            >
              <ExternalLink size={11} aria-hidden="true" />
            </button>
          )}
        </>
      );
    }
    if (pane.kind === "livetv") {
      return (
        <button
          type="button"
          className="nws-bento-act-btn"
          data-testid={isPrimary ? "livetv-channels-btn" : undefined}
          title={t("Live Streams")}
          aria-label={t("Live Streams")}
          onClick={onOpenStreamsModal}
        >
          <Monitor size={11} aria-hidden="true" />
        </button>
      );
    }
    if (pane.kind === "screener") {
      return (
        <div
          className="nws-reader-view-seg is-bento-seg"
          role="group"
          aria-label={t("Screener")}
        >
          <button
            type="button"
            aria-pressed={screenerTab === "screener"}
            className={screenerTab === "screener" ? "is-active" : ""}
            onClick={() => setScreenerTab("screener")}
          >
            {t("Screener")}
          </button>
          <button
            type="button"
            aria-pressed={screenerTab === "seasonality"}
            className={screenerTab === "seasonality" ? "is-active" : ""}
            onClick={() => setScreenerTab("seasonality")}
          >
            {t("Seasonality")}
          </button>
        </div>
      );
    }
    return null;
  }

  useEffect(() => {
    if (!templatesOpen && !topicMenuOpen && !addPaneOpen) return;
    function onDocDown(e: MouseEvent) {
      const target = e.target as Node | null;
      if (templatesOpen && !templatesMenuRef.current?.contains(target)) {
        setTemplatesOpen(false);
      }
      if (topicMenuOpen && !topicMenuRef.current?.contains(target)) {
        setTopicMenuOpen(false);
      }
      if (addPaneOpen && !addPaneMenuRef.current?.contains(target)) {
        setAddPaneOpen(false);
      }
    }
    function onKey(e: KeyboardEvent) {
      if (e.key === "Escape") {
        setTemplatesOpen(false);
        setTopicMenuOpen(false);
        setAddPaneOpen(false);
      }
    }
    window.addEventListener("mousedown", onDocDown);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("mousedown", onDocDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [templatesOpen, topicMenuOpen, addPaneOpen]);

  const activeLensLabel =
    LENS_ITEMS.find((it) => it.id === lens)?.label ?? "All";

  const centerToolbarContent = (
    <div className="nws-subbar-desk-controls">
      <div ref={templatesMenuRef} className="nws-cmd-panel-menu-wrap">
        <button
          type="button"
          className={`f-icon-btn ${templatesOpen ? "is-active" : ""}`}
          data-testid="terminal-templates-btn"
          title={`${t("Templates")}: ${t(activeDesk.name)}`}
          aria-label={`${t("Templates")}: ${t(activeDesk.name)}`}
          aria-expanded={templatesOpen}
          onClick={() => {
            setTemplatesOpen((v) => !v);
            setSaveTplOpen(false);
            setTopicMenuOpen(false);
            setAddPaneOpen(false);
          }}
        >
          <LayoutDashboard size={14} aria-hidden="true" />
        </button>
        {templatesOpen && (
          <div
            className="nws-tpl-popover"
            data-testid="terminal-templates-modal"
          >
            <div className="nws-cmd-pop-head">
              <strong>{t("Templates")}</strong>
              <button
                type="button"
                className="nws-cmd-reset-link"
                data-testid="terminal-reset-desk-btn"
                onClick={resetActiveDesk}
              >
                <RotateCcw size={10} aria-hidden="true" />
                <span>{t("Reset layout")}</span>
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
                      {`${tpl.panes.length} ${t("panes")}${tpl.autoPacks.length > 0 ? ` · ${tpl.autoPacks.length} ${t("packs")}` : ""}`}
                    </span>
                  </button>
                );
              })}
            </div>
            <div className="nws-tpl-custom-sec">
              <div className="nws-cmd-pop-head">
                <span className="nws-bento-pop-lbl">{t("Custom")}</span>
                {customTemplates.length > 0 && (
                  <span className="f-mono nws-pill-count">
                    {customTemplates.length}
                  </span>
                )}
              </div>
              {customTemplates.length === 0 ? (
                <div className="nws-tpl-empty">{t("No saved templates")}</div>
              ) : (
                <div
                  className="nws-tpl-custom-list"
                  data-testid="news-custom-templates-list"
                >
                  {customTemplates.map((tpl) => (
                    <div key={tpl.id} className="nws-tpl-custom-row">
                      <button
                        type="button"
                        className="nws-tpl-custom-pick"
                        data-testid={`news-custom-template-${tpl.id}`}
                        onClick={() => handleApplyCustomTemplate(tpl)}
                      >
                        <span>{tpl.name}</span>
                        <span className="f-mono nws-pill-count">
                          {`${tpl.panes.length} ${t("panes")}`}
                        </span>
                      </button>
                      <button
                        type="button"
                        className="nws-grid-ico-btn"
                        data-testid={`news-delete-template-${tpl.id}`}
                        aria-label={`${t("Delete")} ${tpl.name}`}
                        title={t("Delete")}
                        onClick={() => handleDeleteCustomTemplate(tpl.id)}
                      >
                        <Trash2 size={11} aria-hidden="true" />
                      </button>
                    </div>
                  ))}
                </div>
              )}
              {!saveTplOpen ? (
                <button
                  type="button"
                  className="nws-tpl-save-btn"
                  data-testid="news-save-template-btn"
                  onClick={() => {
                    setSaveTplDraft(`${t(activeDesk.name)} Custom`);
                    setSaveTplOpen(true);
                  }}
                >
                  <Plus size={12} aria-hidden="true" />
                  <span>{t("Save as template...")}</span>
                </button>
              ) : (
                <form
                  className="nws-tpl-save-form"
                  onSubmit={(e) => {
                    e.preventDefault();
                    if (saveTplDraft.trim()) {
                      handleSaveCustomTemplate(saveTplDraft.trim());
                    }
                    setSaveTplDraft("");
                    setSaveTplOpen(false);
                  }}
                >
                  <input
                    value={saveTplDraft}
                    onChange={(e) => setSaveTplDraft(e.target.value)}
                    maxLength={48}
                    autoFocus
                    data-testid="news-save-template-input"
                    aria-label={t("Save as template...")}
                  />
                  <button
                    type="submit"
                    className="wt-btn-ghost"
                    data-testid="news-save-template-submit"
                    aria-label={t("Save")}
                  >
                    <Check size={12} aria-hidden="true" />
                  </button>
                </form>
              )}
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

      <div ref={topicMenuRef} className="nws-subbar-dd-wrap">
        <button
          type="button"
          className={`wt-btn-soft nws-subbar-dd-btn ${topicMenuOpen ? "is-active" : ""}`}
          data-testid="terminal-topic-btn"
          aria-haspopup="menu"
          aria-expanded={topicMenuOpen}
          title={`${t("Desk Lens")}: ${t(activeLensLabel)}`}
          onClick={() => {
            setTopicMenuOpen((v) => !v);
            setTemplatesOpen(false);
            setAddPaneOpen(false);
          }}
        >
          <SlidersHorizontal size={11} aria-hidden="true" />
          <span>{t(activeLensLabel)}</span>
          <ChevronDown size={10} aria-hidden="true" />
        </button>
        {topicMenuOpen && (
          <div
            className="nws-subbar-dd-pop"
            data-testid="terminal-topic-menu"
            role="menu"
          >
            {LENS_ITEMS.map((item) => {
              const active = lens === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  role="menuitemradio"
                  aria-checked={active}
                  data-testid={`terminal-lens-${item.id}`}
                  className={`nws-subbar-dd-item ${active ? "is-active" : ""}`}
                  onClick={() => {
                    setDeskTopic(item.id);
                    setTopicMenuOpen(false);
                  }}
                >
                  <span>{t(item.label)}</span>
                  {active && <Check size={11} aria-hidden="true" />}
                </button>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );

  const rightToolbarContent = (
    <>
      {packBanner && (
        <div className="nws-pack-banner f-mono" data-testid="desk-pack-banner">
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

      <div ref={addPaneMenuRef} className="nws-cmd-panel-menu-wrap">
        <button
          type="button"
          className={`f-icon-btn ${addPaneOpen ? "is-active" : ""}`}
          data-testid="terminal-add-pane-btn"
          title={t("Add Pane")}
          aria-label={t("Add Pane")}
          aria-expanded={addPaneOpen}
          onClick={() => {
            setAddPaneOpen((v) => !v);
            setTemplatesOpen(false);
            setTopicMenuOpen(false);
          }}
        >
          <Plus size={14} aria-hidden="true" />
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
                  <span className="nws-bento-pop-lbl">{t(grp.label)}</span>
                  <div className="nws-add-pane-grid">
                    {NEWS_PANE_CATALOG.filter((e) => e.group === grp.id).map(
                      (entry) => (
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
                      ),
                    )}
                  </div>
                </div>
              ))}
            </div>
          </div>
        )}
      </div>

      <button
        type="button"
        className="f-icon-btn"
        data-testid="terminal-reset-layout-btn"
        title={t("Reset layout")}
        aria-label={t("Reset layout")}
        onClick={resetActiveDesk}
      >
        <RotateCcw size={13} aria-hidden="true" />
      </button>

      <button
        type="button"
        className="f-icon-btn"
        data-testid="terminal-ai-brief-btn"
        title={t("AI Desk Brief")}
        aria-label={t("AI Desk Brief")}
        disabled={lensEvents.length === 0}
        onClick={() =>
          onLaunchDeskBrief(dedupedHeadlines.slice(0, 8).map((d) => d.primary))
        }
      >
        <Sparkles size={13} aria-hidden="true" />
      </button>
    </>
  );

  return (
    <div
      className="nws-cmd-root is-cockpit"
      data-testid="news-command-terminal"
    >
      {subbarCenterHost && subbarActionsHost ? (
        <>
          {createPortal(centerToolbarContent, subbarCenterHost)}
          {createPortal(rightToolbarContent, subbarActionsHost)}
        </>
      ) : (
        <div className="nws-cmd-lensbar">
          {centerToolbarContent}
          <div className="nws-cmd-lens-actions">{rightToolbarContent}</div>
        </div>
      )}

      <NewsTerminalGrid
        t={t}
        desk={activeDesk}
        watchlistSections={wlSections}
        renderPaneBody={renderBentoPane}
        renderPaneControls={renderBentoPaneControls}
        onUpdatePanes={(nextPanes) =>
          updateActiveDesk((d) => ({
            ...d,
            panes: nextPanes,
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
        onAddPaneTab={(instanceId, kind) =>
          updateActiveDesk((d) => ({
            ...d,
            panes: addTabToPane(d.panes, instanceId, kind),
          }))
        }
        onSelectPaneTab={(instanceId, tabId) =>
          updateActiveDesk((d) => ({
            ...d,
            panes: selectPaneTab(d.panes, instanceId, tabId),
          }))
        }
        onRemovePaneTab={(instanceId, tabId) =>
          updateActiveDesk((d) => ({
            ...d,
            panes: removePaneTab(d.panes, instanceId, tabId),
          }))
        }
      />
    </div>
  );
}

const LiveNewsWatchlistRow = memo(function LiveNewsWatchlistRow({
  item,
  displayTicker,
  base,
  fallbackInstrument,
  isPrimary,
  t,
  onOpenTickerChart,
  onQuickTrade,
}: {
  item: WatchlistItem;
  displayTicker: string;
  base: string;
  fallbackInstrument?: Instrument;
  isPrimary: boolean;
  t: (k: string) => string;
  onOpenTickerChart: (
    symbol: string,
    sentiment?: string,
    venue?: string,
  ) => void;
  onQuickTrade: (
    symbol: string,
    venue?: string,
    sentiment?: string,
    label?: string,
    headline?: string,
    publishedAt?: number,
    markPrice?: number,
    change24hPct?: number,
  ) => void;
}) {
  const quote = useLivePrice(item.venue, item.symbol, {
    coinId: fallbackInstrument?.coinId,
  });
  const markPrice = quote?.price ?? fallbackInstrument?.markPrice;
  const chg = quote?.change24hPct ?? fallbackInstrument?.change24hPct;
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
  const venueLabel = venueDisplayName(item.venue);
  return (
    <div className="nws-cmd-wl-row">
      <button
        type="button"
        className="nws-cmd-wl-sym"
        title={`${displayTicker} · ${venueLabel}`}
        onClick={() => onOpenTickerChart(item.symbol, undefined, item.venue)}
      >
        <AssetBadge
          symbol={item.symbol}
          venue={item.venue}
          label={displayTicker}
          size="sm"
        />
        <strong>{displayTicker}</strong>
      </button>
      <span className="f-mono nws-cmd-wl-px">
        {formatPriceSmart(markPrice)}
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
        data-testid={
          isPrimary ? `wl-quick-trade-${displayTicker || base}` : undefined
        }
        title={`${t("Trade")} ${displayTicker} (${venueLabel})`}
        aria-label={`${t("Trade")} ${displayTicker}`}
        onClick={() =>
          onQuickTrade(
            item.symbol,
            item.venue,
            undefined,
            displayTicker,
            undefined,
            undefined,
            markPrice,
            chg,
          )
        }
      >
        <CandlestickChart size={12} aria-hidden="true" />
      </button>
    </div>
  );
});
