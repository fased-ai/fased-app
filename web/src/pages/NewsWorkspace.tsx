import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  CandlestickChart,
  Check,
  ChevronDown,
  Database,
  ExternalLink,
  Globe2,
  MessageSquare,
  Monitor,
  RefreshCw,
  Search,
  Sparkles,
  Zap,
} from "../icons";
import { safeHttpsHref } from "../agents-v2";
import { DATA_PLUGINS_CHANGED_EVENT, fetchDataPlugins } from "../data-plugins";
import {
  fetchAllMids,
  parseTradeWorkspaceConfig,
  startCoreMarketFeeds,
  TRADE_STORAGE_KEY,
} from "../market-data";
import { buildAllMidsTopic } from "../stream-store";
import { livePriceStore } from "../live-price-store";
import { cleanDisplayTicker } from "../unified-markets";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import {
  baseTickerFromSymbol,
  buildIntelChatPrompt,
  consumeNewsFocusEvent,
  displayEventTitle,
  fetchIntelMap,
  fetchIntelPulse,
  fetchIntelStories,
  fetchMatchedMarkets,
  fetchPredictions,
  fetchTriageConfig,
  formatCatalystLabel,
  formatCompactUSD,
  formatMarketEndDate,
  formatProbPct,
  formatRelativeTime,
  formatSignedDeltaPct,
  isEnglishHeadline,
  setTradeNewsHandoff,
  syncIntelSources,
  toggleIntelPack,
  translateIntelItem,
  triageIntelStory,
  type IntelEvent,
  type IntelMapSummary,
  type MatchedPredictionMarket,
  type NewsAnalysis,
  type PredictionArbitrage,
  type PredictionList,
  type PredictionMarket,
  type PulseSnapshot,
  type Stage2TriageConfig,
} from "../news";
import {
  NewsFilterRail,
  type DeskPreset,
  type SortMode,
  type TimeWindowHours,
} from "../components/news/NewsFilterRail";
import {
  NewsReaderPane,
  type PredictionVenueFilter,
} from "../components/news/NewsReaderPane";
import { NewsCalendarView } from "../components/news/NewsCalendarView";
import {
  NEWS_SQUAWK_STORAGE_KEY,
  NewsMarketTape,
  playSquawkChime,
  readSquawkEnabled,
} from "../components/news/NewsMarketTape";
import type { NewsTopicKey } from "../components/news/news-desk-templates";
import { NewsLiveStreamsModal } from "../components/news/NewsLiveStreamsModal";
import { NewsCommandTerminal } from "../components/news/NewsCommandTerminal";
import {
  NewsQuickTradeDrawer,
  type NewsQuickTradeTarget,
} from "../components/news/NewsQuickTradeDrawer";
import {
  AssetBadge,
  NewsCategoryIcon,
  SourceMonogramBadge,
} from "../components/news/NewsVisualAtoms";
import { PolymarketPositionsPanel } from "../components/news/PolymarketPositionsPanel";
import { PolymarketTradeModal } from "../components/news/PolymarketTradeModal";
import {
  buildNewsEventWorkflowGraph,
  buildPolymarketWorkflowGraph,
  buildStrategyWorkflowGraph,
} from "../components/trade/strategy-workflow-templates";
import {
  searchPolymarketMarkets,
  type PolymarketSearchMarket,
} from "../predictions";
import type { EconomicCalendarEvent, Instrument } from "../market-data";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { StatusDotRail } from "../components/StatusDotRail";
import "./NewsWorkspace.css";

type WireTab = "terminal" | "wire" | "calendar" | "predictions";

const NEWS_LANG_FILTER_KEY = "fased.news.langFilter.v1";

const NEWS_LANG_DISPLAY: Readonly<Record<string, string>> = {
  all: "All languages",
  en: "English",
  es: "Español",
  ru: "Русский",
  zh: "中文",
  tr: "Türkçe",
  ko: "한국어",
  de: "Deutsch",
  fr: "Français",
  pt: "Português",
  it: "Italiano",
  ar: "العربية",
  ja: "日本語",
  he: "עברית",
};

function readNewsLangFilter(): string {
  try {
    const raw = (localStorage.getItem(NEWS_LANG_FILTER_KEY) || "")
      .trim()
      .toLowerCase();
    if (raw === "all" || /^[a-z]{2}$/.test(raw)) return raw;
    return "en";
  } catch {
    return "en";
  }
}

function wireTabFromRoute(route: string): WireTab {
  if (route === "news/wire" || route === "news/macro") return "wire";
  if (route === "news/calendar" || route === "news/intel") return "calendar";
  if (route === "news/predictions") return "predictions";
  return "terminal";
}

function readPortfolioTickers(): Set<string> {
  const out = new Set<string>(["BTC", "ETH", "SOL", "HYPE", "NVDA", "SPY"]);
  try {
    const parsed = parseTradeWorkspaceConfig(
      localStorage.getItem(TRADE_STORAGE_KEY),
    );
    for (const tile of parsed.tiles ?? []) {
      const base = baseTickerFromSymbol(tile.symbol || "");
      if (base) out.add(base);
    }
  } catch {}
  return out;
}

export function NewsWorkspace() {
  const { t, language } = useUI();
  const {
    core,
    route,
    agents,
    streamClient,
    launchChatPrompt,
    navigate,
    openSettingsModal,
  } = useWorkspace();

  const reqCore = useMemo(
    () => ({
      mode: core.mode,
      instanceId: core.instanceId,
      request: core.request,
      stream: core.stream,
      streamGet: core.streamGet,
    }),
    [core.mode, core.instanceId, core.request, core.stream, core.streamGet],
  );

  const [deskPreset, setDeskPreset] = useState<DeskPreset>(() =>
    route === "news/macro" ? "macro_sec" : "all",
  );
  const [categories, setCategories] = useState<string[]>([]);
  const [region, setRegion] = useState("");
  const [catalyst, setCatalyst] = useState("");
  const [excludeNoise, setExcludeNoise] = useState(false);
  const [langFilter, setLangFilter] = useState<string>(() =>
    readNewsLangFilter(),
  );
  const [langMenuOpen, setLangMenuOpen] = useState(false);
  const langMenuRef = useRef<HTMLDivElement | null>(null);
  const [hours, setHours] = useState<TimeWindowHours>(72);
  const [sortMode, setSortMode] = useState<SortMode>("latest");
  const [query, setQuery] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");
  const [wireTab, setWireTab] = useState<WireTab>(() =>
    wireTabFromRoute(route),
  );
  const [terminalTopic, setTerminalTopic] = useState<NewsTopicKey>("all");
  const [terminalInstruments, setTerminalInstruments] = useState<Instrument[]>(
    [],
  );
  const [subbarCenterEl, setSubbarCenterEl] = useState<HTMLDivElement | null>(
    null,
  );
  const [subbarActionsEl, setSubbarActionsEl] = useState<HTMLDivElement | null>(
    null,
  );
  const [activeCluster, setActiveCluster] = useState("");
  const [predVenue, setPredVenue] = useState<PredictionVenueFilter>("");

  const [busy, setBusy] = useState(false);
  const [analyzingStory, setAnalyzingStory] = useState(false);
  const [error, setError] = useState("");
  const [activeFeedCount, setActiveFeedCount] = useState<number | null>(null);

  const [mapSummary, setMapSummary] = useState<IntelMapSummary | null>(null);
  const [pulseSnapshot, setPulseSnapshot] = useState<PulseSnapshot | null>(
    null,
  );
  const [analysesByStory, setAnalysesByStory] = useState<
    Record<string, NewsAnalysis>
  >({});
  const [triageCfg, setTriageCfg] = useState<Stage2TriageConfig | null>(null);
  const [translatingEventId, setTranslatingEventId] = useState("");
  const effectiveTranslateLang =
    triageCfg?.translateTargetLang || language || "en";
  const [predictions, setPredictions] = useState<PredictionList | null>(null);
  const [tradePolyMarket, setTradePolyMarket] =
    useState<PredictionMarket | null>(null);
  const [tradePolyOutcome, setTradePolyOutcome] = useState<"YES" | "NO">("YES");
  function openPolyTrade(mkt: PredictionMarket, outcome: "YES" | "NO" = "YES") {
    setTradePolyOutcome(outcome);
    setTradePolyMarket(mkt);
  }
  const [quickTradeTarget, setQuickTradeTarget] =
    useState<NewsQuickTradeTarget | null>(null);
  const [polySearchQuery, setPolySearchQuery] = useState("");
  const [polySearchResults, setPolySearchResults] = useState<
    PolymarketSearchMarket[] | null
  >(null);
  const [polySearching, setPolySearching] = useState(false);
  const [matchedMarkets, setMatchedMarkets] = useState<
    MatchedPredictionMarket[]
  >([]);
  const [matchingMarkets, setMatchingMarkets] = useState(false);
  const matchReqRef = useRef(0);
  const [selectedId, setSelectedId] = useState(() => consumeNewsFocusEvent());
  const [squawkEnabled, setSquawkEnabled] = useState(() => readSquawkEnabled());
  const squawkEnabledRef = useRef(squawkEnabled);
  squawkEnabledRef.current = squawkEnabled;
  const [streamsOpen, setStreamsOpen] = useState(false);

  const toggleSquawk = useCallback(() => {
    setSquawkEnabled((prev) => {
      const next = !prev;
      try {
        localStorage.setItem(NEWS_SQUAWK_STORAGE_KEY, next ? "1" : "0");
      } catch {}
      return next;
    });
  }, []);

  const singleCategoryParam = categories.length === 1 ? categories[0] : "";

  useEffect(() => {
    if (route === "news" || route.startsWith("news/")) {
      setWireTab(wireTabFromRoute(route));
      if (route === "news/macro") {
        setDeskPreset("macro_sec");
        setCategories([]);
        setCatalyst("");
      }
    }
  }, [route]);

  useEffect(() => {
    const onHash = () => {
      const focused = consumeNewsFocusEvent();
      if (focused) {
        setSelectedId(focused);
        setDeskPreset("all");
        setCategories([]);
        setCatalyst("");
        setRegion("");
        setQuery("");
        setWireTab("wire");
      }
    };
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  useEffect(() => {
    const timer = window.setTimeout(() => setDebouncedQuery(query.trim()), 250);
    return () => window.clearTimeout(timer);
  }, [query]);

  const mountedRef = useRef(true);
  const mapReqRef = useRef(0);
  const predReqRef = useRef(0);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (!langMenuOpen) return;
    function onDocDown(e: MouseEvent) {
      if (!langMenuRef.current?.contains(e.target as Node)) {
        setLangMenuOpen(false);
      }
    }
    function onKey(e: KeyboardEvent) {
      if (e.key === "Escape") setLangMenuOpen(false);
    }
    window.addEventListener("mousedown", onDocDown);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("mousedown", onDocDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [langMenuOpen]);

  const langOptions = useMemo(() => {
    const counts = mapSummary?.langCounts ?? {};
    const totalCount = Object.values(counts).reduce((a, b) => a + b, 0);
    const extras = Object.entries(counts)
      .filter(([code, n]) => code !== "en" && code !== "all" && n > 0)
      .sort((a, b) => b[1] - a[1]);
    const list: Array<{ code: string; label: string; count: number }> = [
      { code: "en", label: t("English"), count: counts.en ?? 0 },
      { code: "all", label: t("All languages"), count: totalCount },
    ];
    for (const [code, count] of extras) {
      list.push({
        code,
        label: NEWS_LANG_DISPLAY[code] ?? code.toUpperCase(),
        count,
      });
    }
    if (
      langFilter !== "en" &&
      langFilter !== "all" &&
      !list.some((item) => item.code === langFilter)
    ) {
      list.push({
        code: langFilter,
        label: NEWS_LANG_DISPLAY[langFilter] ?? langFilter.toUpperCase(),
        count: counts[langFilter] ?? 0,
      });
    }
    return list;
  }, [mapSummary?.langCounts, langFilter, t]);

  const selectLangFilter = useCallback((next: string) => {
    setLangFilter(next);
    setLangMenuOpen(false);
    try {
      localStorage.setItem(NEWS_LANG_FILTER_KEY, next);
    } catch {}
  }, []);

  const loadMapAndPlugins = useCallback(async () => {
    if (reqCore.mode !== "ready") return;
    const epoch = ++mapReqRef.current;
    setError("");
    setBusy(true);
    try {
      const [mapRes, plugRes, pulseRes, storiesRes] = await Promise.all([
        fetchIntelMap(reqCore, {
          category: singleCategoryParam,
          hours,
          lang: langFilter,
          translateLang: effectiveTranslateLang,
        }),
        fetchDataPlugins(reqCore),
        fetchIntelPulse(reqCore, {
          hours: Math.min(168, Math.max(1, hours)),
          category: singleCategoryParam,
        }).catch(() => null),
        fetchIntelStories(reqCore, {
          category: singleCategoryParam,
          hours,
          lang: langFilter,
          translateLang: effectiveTranslateLang,
          limit: 200,
        }).catch(() => null),
      ]);
      if (!mountedRef.current || epoch !== mapReqRef.current) return;
      setMapSummary(mapRes);
      if (pulseRes) setPulseSnapshot(pulseRes);
      if (storiesRes?.analyses) {
        setAnalysesByStory((prev) => ({ ...prev, ...storiesRes.analyses }));
      }
      const count =
        (plugRes.summary?.activeNews ?? 0) +
        (plugRes.summary?.activePredictions ?? 0);
      setActiveFeedCount(count);
    } catch (err) {
      if (!mountedRef.current || epoch !== mapReqRef.current) return;
      setError(err instanceof Error ? err.message : t("Failed to load news"));
    } finally {
      if (mountedRef.current && epoch === mapReqRef.current) {
        setBusy(false);
      }
    }
  }, [
    reqCore,
    singleCategoryParam,
    hours,
    langFilter,
    effectiveTranslateLang,
    t,
  ]);

  useEffect(() => {
    if (reqCore.mode !== "ready") return;
    let cancelled = false;
    const loadCfg = () => {
      void fetchTriageConfig(reqCore)
        .then((cfg) => {
          if (!cancelled) setTriageCfg(cfg);
        })
        .catch(() => {});
    };
    loadCfg();
    window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, loadCfg);
    return () => {
      cancelled = true;
      window.removeEventListener(DATA_PLUGINS_CHANGED_EVENT, loadCfg);
    };
  }, [reqCore]);

  const loadPredictions = useCallback(async () => {
    if (reqCore.mode !== "ready") return;
    const epoch = ++predReqRef.current;
    setError("");
    try {
      const predRes = await fetchPredictions(reqCore, {
        category: singleCategoryParam,
        q: debouncedQuery,
        limit: 60,
      });
      if (!mountedRef.current || epoch !== predReqRef.current) return;
      setPredictions(predRes);
    } catch (err) {
      if (!mountedRef.current || epoch !== predReqRef.current) return;
      setError(err instanceof Error ? err.message : t("Failed to load news"));
    }
  }, [reqCore, singleCategoryParam, debouncedQuery, t]);

  const loadAll = useCallback(async () => {
    await Promise.all([loadMapAndPlugins(), loadPredictions()]);
  }, [loadMapAndPlugins, loadPredictions]);

  const loadAllRef = useRef(loadAll);
  loadAllRef.current = loadAll;

  useEffect(() => {
    void loadMapAndPlugins();
  }, [loadMapAndPlugins]);

  useEffect(() => {
    void loadPredictions();
  }, [loadPredictions]);

  useEffect(() => {
    const onPluginsChanged = () => void loadAllRef.current();
    const onManualRefresh = () => void loadAllRef.current();
    window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
    window.addEventListener("fased:workspace-refresh", onManualRefresh);
    return () => {
      window.removeEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
      window.removeEventListener("fased:workspace-refresh", onManualRefresh);
    };
  }, []);

  useEffect(() => {
    if (!streamClient || reqCore.mode !== "ready") return;
    let reloadTimer: number | undefined;
    const scheduleReload = (immediate = false) => {
      if (immediate) {
        if (reloadTimer !== undefined) {
          window.clearTimeout(reloadTimer);
          reloadTimer = undefined;
        }
        void loadAllRef.current();
        return;
      }
      if (reloadTimer !== undefined) return;
      reloadTimer = window.setTimeout(() => {
        reloadTimer = undefined;
        void loadAllRef.current();
      }, 3000);
    };
    const unsub = streamClient.subscribe("intel", (frame) => {
      if (typeof document !== "undefined" && document.hidden) return;
      if (frame.event === "sync_complete") {
        scheduleReload(true);
      } else if (frame.event === "prediction") {
        const incoming = (
          frame.payload as
            | {
                prediction?: {
                  id?: string;
                  yesProb?: number;
                  noProb?: number;
                  change24h?: number;
                  updatedAt?: number;
                };
              }
            | undefined
        )?.prediction;
        if (incoming?.id && typeof incoming.yesProb === "number") {
          setPredictions((prev) => {
            if (!prev) return prev;
            const idx = prev.markets.findIndex((m) => m.id === incoming.id);
            if (idx < 0) return prev;
            const nextMarkets = prev.markets.slice();
            nextMarkets[idx] = {
              ...nextMarkets[idx],
              yesProb: incoming.yesProb!,
              noProb:
                typeof incoming.noProb === "number"
                  ? incoming.noProb
                  : Math.max(0, Math.min(1, 1 - incoming.yesProb!)),
              change24h:
                typeof incoming.change24h === "number"
                  ? incoming.change24h
                  : nextMarkets[idx].change24h,
              updatedAt:
                typeof incoming.updatedAt === "number"
                  ? incoming.updatedAt
                  : nextMarkets[idx].updatedAt,
            };
            return { ...prev, markets: nextMarkets };
          });
        }
      } else if (frame.event === "event" || frame.event === "odds_shift") {
        // Incrementally merge pushed SSE event & prediction payloads into React state
        // without triggering a full 5-endpoint REST refetch on every headline.
        const payload = frame.payload as
          | {
              event?: IntelEvent;
              prediction?: PredictionMarket;
            }
          | undefined;
        let merged = false;
        if (payload?.event?.id) {
          const incomingEv = payload.event;
          let isBrandNew = false;
          setMapSummary((prev) => {
            if (!prev) return prev;
            const prevEvents = prev.events ?? [];
            const idx = prevEvents.findIndex((e) => e.id === incomingEv.id);
            let nextEvents: IntelEvent[];
            if (idx >= 0) {
              nextEvents = prevEvents.slice();
              nextEvents[idx] = { ...nextEvents[idx], ...incomingEv };
            } else {
              isBrandNew = true;
              nextEvents = [incomingEv, ...prevEvents].slice(0, 400);
            }
            return { ...prev, events: nextEvents };
          });
          if (
            isBrandNew &&
            squawkEnabledRef.current &&
            (incomingEv.lane === "fast" ||
              incomingEv.urgency >= 0.7 ||
              (incomingEv.importance ?? 0) >= 70)
          ) {
            playSquawkChime();
          }
          merged = true;
        }
        if (payload?.prediction?.id) {
          const incomingPred = payload.prediction;
          setPredictions((prev) => {
            if (!prev) return prev;
            const idx = prev.markets.findIndex((m) => m.id === incomingPred.id);
            if (idx < 0) return prev;
            const nextMarkets = prev.markets.slice();
            nextMarkets[idx] = { ...nextMarkets[idx], ...incomingPred };
            return { ...prev, markets: nextMarkets };
          });
          merged = true;
        }
        if (!merged) {
          scheduleReload(false);
        }
      } else if (frame.event === "analysis") {
        scheduleReload(false);
      }
    });
    return () => {
      if (reloadTimer !== undefined) window.clearTimeout(reloadTimer);
      unsub();
    };
  }, [streamClient, reqCore.mode]);

  const rawEvents = mapSummary?.events ?? [];
  const portfolioTickers = useMemo(() => readPortfolioTickers(), []);

  function sentimentText(sentiment: string): string {
    if (sentiment === "bullish") return t("Bullish");
    if (sentiment === "bearish") return t("Bearish");
    return t("Neutral");
  }

  function sentimentTone(sentiment: string): string {
    if (sentiment === "bullish") return "is-bull";
    if (sentiment === "bearish") return "is-bear";
    return "is-neutral";
  }

  function handleSelectDeskPreset(preset: DeskPreset) {
    setDeskPreset(preset);
    setActiveCluster("");
    switch (preset) {
      case "all":
        setCategories([]);
        setCatalyst("");
        break;
      case "portfolio":
        setCategories([]);
        setCatalyst("");
        break;
      case "macro":
        setCategories(["macro", "policy"]);
        setCatalyst("");
        break;
      case "macro_sec":
        setCategories([]);
        setCatalyst("");
        break;
      case "crypto":
        setCategories(["crypto"]);
        setCatalyst("");
        break;
      case "equities":
        setCategories(["equities"]);
        setCatalyst("");
        break;
      case "geo":
        setCategories(["geopolitics", "conflict", "energy"]);
        setCatalyst("");
        break;
      case "exploits":
        setCategories([]);
        setCatalyst("exploit");
        break;
    }
  }

  function handleToggleCategory(catId: string) {
    setDeskPreset("all");
    if (!catId) {
      setCategories([]);
      return;
    }
    setCategories((prev) =>
      prev.includes(catId) ? prev.filter((c) => c !== catId) : [...prev, catId],
    );
  }

  const filteredEvents = useMemo(() => {
    const qLower = query.trim().toLowerCase();
    const filtered = rawEvents.filter((ev) => {
      if (categories.length > 0 && !categories.includes(ev.category)) {
        return false;
      }
      if (catalyst && ev.catalyst !== catalyst) return false;
      if (excludeNoise && (ev.isOpinion || ev.isHistorical)) return false;
      if (langFilter === "en" && !isEnglishHeadline(ev.title, ev.summary)) {
        return false;
      }
      if (deskPreset === "portfolio") {
        const hasPortfolioTicker = (ev.tickers ?? []).some((tk) =>
          portfolioTickers.has(tk.toUpperCase()),
        );
        if (!hasPortfolioTicker && ev.category !== "macro") return false;
      }
      if (deskPreset === "macro_sec") {
        const isMacroSec =
          ev.category === "macro" ||
          ev.category === "policy" ||
          ev.catalyst === "sec_8k" ||
          ev.catalyst === "central_bank" ||
          ev.catalyst === "macro_print";
        if (!isMacroSec) return false;
      }
      if (region && ev.region !== region) return false;
      if (qLower) {
        const hay =
          `${ev.title} ${ev.summary ?? ""} ${ev.sourceName} ${ev.catalyst ?? ""} ${(ev.tickers ?? []).join(" ")}`.toLowerCase();
        if (!hay.includes(qLower)) return false;
      }
      return true;
    });
    return [...filtered].sort((a, b) => {
      if (sortMode === "priority") {
        const impA = a.importance ?? Math.round(a.urgency * 100);
        const impB = b.importance ?? Math.round(b.urgency * 100);
        if (impB !== impA) return impB - impA;
        if (b.urgency !== a.urgency) return b.urgency - a.urgency;
        return b.publishedAt - a.publishedAt;
      }
      if (b.publishedAt !== a.publishedAt) return b.publishedAt - a.publishedAt;
      return b.urgency - a.urgency;
    });
  }, [
    rawEvents,
    categories,
    catalyst,
    excludeNoise,
    langFilter,
    deskPreset,
    portfolioTickers,
    region,
    query,
    sortMode,
  ]);

  const shownRows = filteredEvents;

  // Auto-select first visible headline so the right reader pane never jumps vertically.
  const selectedEvent = useMemo<IntelEvent | null>(() => {
    if (shownRows.length === 0) return null;
    if (selectedId) {
      const match = shownRows.find(
        (ev) => ev.id === selectedId || ev.storyId === selectedId,
      );
      if (match) return match;
    }
    return shownRows[0] ?? null;
  }, [shownRows, selectedId]);

  const selectedAnalysis = selectedEvent?.storyId
    ? (analysesByStory[selectedEvent.storyId] ?? null)
    : null;

  useEffect(() => {
    if (
      reqCore.mode !== "ready" ||
      !selectedEvent ||
      (wireTab !== "terminal" && wireTab !== "wire")
    ) {
      setMatchedMarkets([]);
      setMatchingMarkets(false);
      return;
    }
    const epoch = ++matchReqRef.current;
    setMatchingMarkets(true);
    const timer = window.setTimeout(() => {
      void fetchMatchedMarkets(reqCore, {
        storyId: selectedEvent.storyId,
        title: selectedEvent.title,
        summary: selectedEvent.summary,
        tickers: selectedEvent.tickers,
        category: selectedEvent.category,
        limit: 2,
        live: true,
      })
        .then((res) => {
          if (!mountedRef.current || epoch !== matchReqRef.current) return;
          setMatchedMarkets(res.markets ?? []);
        })
        .catch(() => {
          if (!mountedRef.current || epoch !== matchReqRef.current) return;
          setMatchedMarkets([]);
        })
        .finally(() => {
          if (mountedRef.current && epoch === matchReqRef.current) {
            setMatchingMarkets(false);
          }
        });
    }, 120);
    return () => window.clearTimeout(timer);
  }, [reqCore, selectedEvent, wireTab]);

  const sentimentPulse = useMemo(() => {
    let bullish = 0;
    let bearish = 0;
    let neutral = 0;
    for (const ev of filteredEvents) {
      if (ev.sentiment === "bullish") bullish += 1;
      else if (ev.sentiment === "bearish") bearish += 1;
      else neutral += 1;
    }
    const total = Math.max(1, filteredEvents.length);
    return {
      bullish,
      neutral,
      bearish,
      bullPct: Math.round((bullish / total) * 100),
      neutPct: Math.round((neutral / total) * 100),
      bearPct: Math.round((bearish / total) * 100),
    };
  }, [filteredEvents]);

  // Seed & stream live Hyperliquid + Lighter + Binance mids into shared livePriceStore so
  // #news Watchlist, Heatmap, Matrix & Screener tick in real time in sync with #trade,
  // re-subscribing immediately when core market feeds are activated in #news, #trade, or #data.
  const [midsSyncNonce, setMidsSyncNonce] = useState(0);
  useEffect(() => {
    const onPluginsChanged = () => setMidsSyncNonce((n) => n + 1);
    window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
    return () => {
      window.removeEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
    };
  }, []);

  useEffect(() => {
    if (reqCore.mode !== "ready") return;
    let alive = true;
    const ctrl = new AbortController();
    const venues = ["hyperliquid", "lighter", "binance"] as const;
    for (const venue of venues) {
      void fetchAllMids(
        reqCore,
        { venue, network: "mainnet", force: midsSyncNonce > 0 },
        ctrl.signal,
      )
        .then((res) => {
          if (!alive || !res?.mids) return;
          livePriceStore.applyAllMids(
            venue,
            res.mids,
            res.timestamp,
            "mainnet",
          );
        })
        .catch(() => {});
    }
    if (!streamClient) {
      return () => {
        alive = false;
        ctrl.abort();
      };
    }
    const unsubs = venues.map((venue) =>
      streamClient.subscribe(buildAllMidsTopic("mainnet", venue), (frame) => {
        const payload = frame.payload as
          { mids?: Record<string, number>; timestamp?: number } | undefined;
        if (payload?.mids) {
          livePriceStore.applyAllMids(
            venue,
            payload.mids,
            payload.timestamp,
            "mainnet",
          );
        }
      }),
    );
    return () => {
      alive = false;
      ctrl.abort();
      for (const unsub of unsubs) unsub();
    };
  }, [reqCore, streamClient, midsSyncNonce]);

  const visibleMarkets = useMemo(() => {
    return (predictions?.markets ?? []).filter(
      (m) => m.venue.toLowerCase() === "polymarket",
    );
  }, [predictions]);

  function openTickerChart(symbol: string, sentiment?: string, venue?: string) {
    try {
      const parsed = parseTradeWorkspaceConfig(
        localStorage.getItem(TRADE_STORAGE_KEY),
      );
      const updated = {
        ...parsed,
        tiles: parsed.tiles.map((tile) =>
          tile.id === parsed.activeTileId
            ? {
                ...tile,
                ...(venue ? { venue } : {}),
                symbol,
                coinId: undefined,
                label: undefined,
              }
            : tile,
        ),
      };
      localStorage.setItem(TRADE_STORAGE_KEY, JSON.stringify(updated));
    } catch {}
    setTradeNewsHandoff({
      venue,
      symbol,
      side:
        sentiment === "bullish"
          ? "buy"
          : sentiment === "bearish"
            ? "sell"
            : undefined,
    });
    navigate("trade");
  }

  function askAgent(ev: IntelEvent) {
    const profileId = agents.profileId || "trading-analyst";
    launchChatPrompt({
      profileId,
      title: ev.title,
      prompt: buildIntelChatPrompt(ev),
    });
  }

  function launchDeskBrief(headlines: IntelEvent[]) {
    const profileId = agents.profileId || "trading-analyst";
    const topLines = headlines
      .slice(0, 8)
      .map(
        (ev, idx) =>
          `${idx + 1}. [${ev.category.toUpperCase()} · ${ev.sourceName}] ${ev.title}${(ev.tickers ?? []).length ? ` (${ev.tickers!.slice(0, 3).join(", ")})` : ""}`,
      )
      .join("\n");
    const topPreds = (predictions?.markets ?? [])
      .slice(0, 4)
      .map((m) => `- ${m.question}: YES ${formatProbPct(m.yesProb)}`)
      .join("\n");
    launchChatPrompt({
      profileId,
      title: t("AI Desk Brief"),
      prompt: [
        "Synthesize an actionable 24h trading desk brief from these live deduplicated wire catalysts and prediction market odds. Highlight: (1) top 3 tradeable setups across Crypto, Equities, Commodities & Polymarket, (2) tail risks / macro blackouts, and (3) invalidation triggers.",
        "",
        "Top Headlines:",
        topLines || "(No headlines)",
        topPreds ? `\nLive Prediction Markets:\n${topPreds}` : "",
      ]
        .filter(Boolean)
        .join("\n"),
    });
  }

  async function handleAnalyzeStoryId(storyId: string) {
    if (!storyId || analyzingStory || reqCore.mode !== "ready") return;
    setAnalyzingStory(true);
    setError("");
    try {
      const analysis = await triageIntelStory(reqCore, storyId, false);
      if (!mountedRef.current) return;
      setAnalysesByStory((prev) => ({ ...prev, [storyId]: analysis }));
    } catch (err) {
      if (!mountedRef.current) return;
      setError(err instanceof Error ? err.message : t("Story analysis failed"));
    } finally {
      if (mountedRef.current) setAnalyzingStory(false);
    }
  }

  async function handleTranslateEvent(ev: IntelEvent) {
    if (!ev?.id || translatingEventId || reqCore.mode !== "ready") return;
    const targetLang = effectiveTranslateLang || "en";
    setTranslatingEventId(ev.id);
    setError("");
    try {
      const tr = await translateIntelItem(reqCore, {
        id: ev.id,
        storyId: ev.storyId,
        targetLang,
      });
      if (!mountedRef.current) return;
      setMapSummary((prev) => {
        if (!prev) return prev;
        return {
          ...prev,
          events: prev.events.map((item) =>
            item.id === ev.id || (ev.storyId && item.storyId === ev.storyId)
              ? {
                  ...item,
                  translatedLang: tr.targetLang,
                  translatedTitle: tr.title,
                  translatedSummary: tr.summary || item.translatedSummary,
                }
              : item,
          ),
        };
      });
    } catch (err) {
      if (!mountedRef.current) return;
      setError(err instanceof Error ? err.message : t("Translation failed"));
    } finally {
      if (mountedRef.current) setTranslatingEventId("");
    }
  }

  function createAlertFromEvent(ev: IntelEvent) {
    try {
      const topMarket =
        selectedEvent?.id === ev.id ? (matchedMarkets[0] ?? null) : null;
      const workflowGraph = buildNewsEventWorkflowGraph(ev, topMarket);
      sessionStorage.setItem(
        "fased.task.draft.v1",
        JSON.stringify({
          name: `${ev.tickers?.[0] || ev.category.toUpperCase()} Catalyst Watch`,
          goalDomain: "news",
          goalObjective: `Monitor & react to ${ev.sentiment} ${ev.category} catalyst: ${ev.title.slice(0, 140)}`,
          scheduleKind: "event",
          eventFilter: ev.lane === "fast" ? "news.fast" : "world.urgent",
          symbol: ev.tickers?.[0] || "",
          workflowGraph,
        }),
      );
    } catch {}
    navigate("tasks");
  }

  function createMacroBlackoutTask(calEv?: EconomicCalendarEvent) {
    try {
      const workflowGraph = buildStrategyWorkflowGraph(
        "wf-news-macro-blackout-sizer",
        { venue: "hyperliquid", symbol: "BTC" },
      );
      sessionStorage.setItem(
        "fased.task.draft.v1",
        JSON.stringify({
          name: calEv
            ? `Macro Blackout: ${calEv.shortLabel || calEv.title}`
            : "Macro Blackout Regime Sizer",
          goalDomain: "news",
          goalObjective: calEv
            ? `Tighten stops and scale down exposure around ${calEv.title} (${calEv.country || "MACRO"})`
            : "Tighten stops and scale down exposure around high-impact CPI/FOMC macro releases",
          scheduleKind: "event",
          eventFilter: "world.urgent",
          macroBlackoutMin: 30,
          workflowGraph,
        }),
      );
    } catch {}
    navigate("tasks");
  }

  function createTaskFromArbitrage(arb: PredictionArbitrage) {
    try {
      const workflowGraph = buildStrategyWorkflowGraph(
        "wf-news-poly-kalshi-spread-guard",
        {
          venue: "hyperliquid",
          symbol: arb.tickers?.[0] || "BTC",
        },
      );
      sessionStorage.setItem(
        "fased.task.draft.v1",
        JSON.stringify({
          name: `Arb Watch: ${arb.topic.slice(0, 48)}`,
          goalDomain: "news",
          goalObjective: `Track Polymarket (${formatProbPct(arb.polymarketProb)}) vs Kalshi (${formatProbPct(arb.kalshiProb)}) ${arb.spreadPct.toFixed(1)}% spread on ${arb.topic}`,
          scheduleKind: "event",
          eventFilter: "prediction.odds_shift",
          symbol: arb.tickers?.[0] || "",
          workflowGraph,
        }),
      );
    } catch {}
    navigate("tasks");
  }

  async function handleEnableStarterDesk() {
    if (busy || reqCore.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      await startCoreMarketFeeds(reqCore, { scope: "news" }).catch(() => {});
      for (const packId of [
        "core-macro",
        "crypto-fast-lane",
        "prediction-odds",
        "telegram-breaking",
      ]) {
        await toggleIntelPack(reqCore, packId, true);
      }
      await syncIntelSources(reqCore);
      if (!mountedRef.current) return;
      await loadAll();
    } catch (err) {
      if (!mountedRef.current) return;
      setError(
        err instanceof Error ? err.message : t("Failed to enable starter desk"),
      );
    } finally {
      if (mountedRef.current) setBusy(false);
    }
  }

  async function handleSync() {
    if (busy || reqCore.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      await syncIntelSources(reqCore);
      if (!mountedRef.current) return;
      await loadAll();
    } catch (err) {
      if (!mountedRef.current) return;
      setError(err instanceof Error ? err.message : t("Sync failed"));
    } finally {
      if (mountedRef.current) {
        setBusy(false);
      }
    }
  }

  function toggleCluster(id: string, term: string) {
    if (activeCluster === id) {
      setActiveCluster("");
      setQuery("");
    } else {
      setActiveCluster(id);
      setQuery(term);
    }
  }

  async function handlePolySearchSubmit(e?: React.FormEvent) {
    if (e) e.preventDefault();
    const q = polySearchQuery.trim();
    if (!q) {
      setPolySearchResults(null);
      return;
    }
    setPolySearching(true);
    try {
      const res = await searchPolymarketMarkets(core, q, 24);
      setPolySearchResults(res.markets ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setPolySearching(false);
    }
  }

  if (reqCore.mode !== "ready") {
    return (
      <section className="wt-pane-shell nws-shell" aria-label={t("News")}>
        <div className="f-panel nws-zero-state">
          <h1>{t("News")}</h1>
          <button
            type="button"
            className="primary"
            onClick={() => openSettingsModal("security")}
          >
            {t("Connect")}
          </button>
        </div>
      </section>
    );
  }

  const isZeroState =
    wireTab !== "calendar" &&
    activeFeedCount === 0 &&
    filteredEvents.length === 0 &&
    (predictions?.markets?.length ?? 0) === 0;

  if (isZeroState) {
    return (
      <section className="wt-pane-shell nws-shell" aria-label={t("News")}>
        <h1 className="sr-only">{t("News")}</h1>
        <div className="f-panel nws-zero-state">
          <p>{t("No news feeds are currently enabled.")}</p>
          <div className="nws-empty-actions">
            <button
              type="button"
              className="wt-btn-rose-sm"
              data-testid="news-enable-starter-desk-btn"
              disabled={busy}
              onClick={() => void handleEnableStarterDesk()}
            >
              <Zap size={14} aria-hidden="true" />
              <span>
                {busy
                  ? t("Loading…")
                  : t("Enable Starter Desk (Macro + Crypto + Telegram)")}
              </span>
            </button>
            <button
              type="button"
              className="wt-btn-soft"
              onClick={() => navigate("data/macro")}
            >
              <Database size={14} aria-hidden="true" />
              <span>{t("Enable feeds in Settings")}</span>
            </button>
          </div>
        </div>
      </section>
    );
  }

  const hasFilters = Boolean(
    categories.length > 0 ||
    region ||
    catalyst ||
    excludeNoise ||
    deskPreset !== "all" ||
    query.trim(),
  );

  return (
    <section className="wt-pane-shell nws-shell" aria-label={t("News")}>
      <h1 className="sr-only">{t("News")}</h1>

      <header className="wt-subbar nws-subbar">
        <div className="wt-subbar-left">
          <div className="wt-subbar-nav" role="tablist" aria-label={t("News")}>
            <button
              type="button"
              role="tab"
              data-testid="news-tab-terminal"
              aria-selected={wireTab === "terminal"}
              className={`wt-subbar-tab ${wireTab === "terminal" ? "is-active" : ""}`}
              onClick={() => {
                setWireTab("terminal");
                if (route !== "news") navigate("news");
              }}
            >
              <span>{t("Terminal")}</span>
            </button>
            <button
              type="button"
              role="tab"
              data-testid="news-tab-wire"
              aria-selected={wireTab === "wire"}
              className={`wt-subbar-tab ${wireTab === "wire" ? "is-active" : ""}`}
              onClick={() => {
                setWireTab("wire");
                if (route !== "news/wire") navigate("news/wire");
              }}
            >
              <span>{t("Wire")}</span>
              {filteredEvents.length > 0 && (
                <span className="f-tab-count f-mono">
                  {filteredEvents.length}
                </span>
              )}
            </button>
            <button
              type="button"
              role="tab"
              data-testid="news-tab-calendar"
              aria-selected={wireTab === "calendar"}
              className={`wt-subbar-tab ${wireTab === "calendar" ? "is-active" : ""}`}
              onClick={() => {
                setWireTab("calendar");
                if (route !== "news/calendar") navigate("news/calendar");
              }}
            >
              <span>{t("Calendar")}</span>
            </button>
            <button
              type="button"
              role="tab"
              data-testid="news-tab-predictions"
              aria-selected={wireTab === "predictions"}
              className={`wt-subbar-tab ${wireTab === "predictions" ? "is-active" : ""}`}
              onClick={() => {
                setWireTab("predictions");
                if (route !== "news/predictions") navigate("news/predictions");
              }}
            >
              <span>{t("Predictions")}</span>
              {visibleMarkets.length > 0 && (
                <span className="f-tab-count f-mono">
                  {visibleMarkets.length}
                </span>
              )}
            </button>
          </div>
        </div>
        {wireTab === "terminal" && (
          <div ref={setSubbarCenterEl} className="nws-subbar-center" />
        )}
        <div className="wt-subbar-actions nws-rail-actions">
          {wireTab === "terminal" && (
            <div
              ref={setSubbarActionsEl}
              className="nws-subbar-terminal-acts"
            />
          )}
          <div ref={langMenuRef} className="nws-subbar-dd-wrap">
            <button
              type="button"
              className={`wt-btn-soft nws-subbar-dd-btn ${langMenuOpen ? "is-active" : ""}`}
              data-testid="news-lang-toggle"
              aria-haspopup="menu"
              aria-expanded={langMenuOpen}
              title={
                langFilter === "all"
                  ? t("All languages")
                  : `${t("Language")}: ${NEWS_LANG_DISPLAY[langFilter] ?? langFilter.toUpperCase()}`
              }
              onClick={() => setLangMenuOpen((v) => !v)}
            >
              <Globe2 size={12} aria-hidden="true" />
              <span className="f-mono">
                {langFilter === "all" ? t("All") : langFilter.toUpperCase()}
              </span>
              <ChevronDown size={10} aria-hidden="true" />
            </button>
            {langMenuOpen && (
              <div
                className="nws-subbar-dd-pop is-align-right"
                data-testid="news-lang-menu"
                role="menu"
              >
                {langOptions.map((opt) => {
                  const active = langFilter === opt.code;
                  return (
                    <button
                      key={opt.code}
                      type="button"
                      role="menuitemradio"
                      aria-checked={active}
                      data-testid={`news-lang-${opt.code}`}
                      className={`nws-subbar-dd-item ${active ? "is-active" : ""}`}
                      onClick={() => selectLangFilter(opt.code)}
                    >
                      <span className="nws-subbar-dd-item-l">
                        <span className="f-mono nws-subbar-dd-code">
                          {opt.code === "all" ? "ALL" : opt.code.toUpperCase()}
                        </span>
                        <span>{opt.label}</span>
                      </span>
                      <span className="nws-subbar-dd-item-r">
                        {opt.count > 0 && (
                          <span className="f-mono nws-pill-count">
                            {opt.count}
                          </span>
                        )}
                        {active && <Check size={11} aria-hidden="true" />}
                      </span>
                    </button>
                  );
                })}
                <button
                  type="button"
                  className="nws-subbar-dd-foot"
                  onClick={() => {
                    setLangMenuOpen(false);
                    navigate("data/macro");
                  }}
                >
                  <span>{t("Manage feeds & languages")}</span>
                </button>
              </div>
            )}
          </div>
          <button
            type="button"
            className="f-icon-btn"
            data-testid="news-live-streams-btn"
            title={t("Live Streams")}
            aria-label={t("Live Streams")}
            onClick={() => setStreamsOpen(true)}
          >
            <Monitor size={14} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="f-icon-btn"
            title={t("Sync")}
            aria-label={t("Sync")}
            disabled={busy || reqCore.mode !== "ready"}
            onClick={() => void handleSync()}
          >
            <RefreshCw
              size={14}
              className={busy ? "spin" : ""}
              aria-hidden="true"
            />
          </button>
          <button
            type="button"
            className="f-icon-btn"
            data-testid="news-data-apis-btn"
            title={t("Data & APIs")}
            aria-label={t("Data & APIs")}
            onClick={() => navigate("data/macro")}
          >
            <Database size={14} aria-hidden="true" />
          </button>
        </div>
      </header>

      <NewsMarketTape
        t={t}
        topic={terminalTopic}
        instruments={terminalInstruments}
        events={rawEvents}
        predictions={predictions}
        pulseSnapshot={pulseSnapshot}
        sentimentPulse={sentimentPulse}
        squawkEnabled={squawkEnabled}
        onToggleSquawk={toggleSquawk}
        onSelectWarning={() => {
          setWireTab("wire");
          if (route !== "news/wire") navigate("news/wire");
        }}
        onSelectEvent={(ev) => {
          setSelectedId(ev.id);
          if (wireTab !== "terminal" && wireTab !== "wire") {
            setWireTab("terminal");
            if (route !== "news") navigate("news");
          }
        }}
        onQuickTrade={(opts) => setQuickTradeTarget(opts)}
        onTradeMarket={openPolyTrade}
      />

      <div
        className={`nws-body ${wireTab === "terminal" ? "is-terminal" : ""}`}
      >
        {error && (
          <div className="nws-error" role="alert">
            {error}
          </div>
        )}

        {wireTab === "terminal" ? (
          <NewsCommandTerminal
            core={reqCore}
            t={t}
            mapSummary={mapSummary}
            events={filteredEvents}
            selectedEvent={selectedEvent}
            selectedAnalysis={selectedAnalysis}
            analyzingStory={analyzingStory}
            translatingEvent={translatingEventId === selectedEvent?.id}
            translateTargetLang={effectiveTranslateLang}
            matchedMarkets={matchedMarkets}
            pulseSnapshot={pulseSnapshot}
            sentimentPulse={sentimentPulse}
            predictions={predictions}
            predVenue={predVenue}
            sentimentText={sentimentText}
            sentimentTone={sentimentTone}
            onSelectPredVenue={setPredVenue}
            onSelectEventId={setSelectedId}
            onOpenTickerChart={openTickerChart}
            onQuickTrade={(opts) => setQuickTradeTarget(opts)}
            onTradeMarket={openPolyTrade}
            onAskAgent={askAgent}
            onAnalyzeEvent={(ev) => {
              if (ev.storyId) void handleAnalyzeStoryId(ev.storyId);
            }}
            onTranslateEvent={(ev) => void handleTranslateEvent(ev)}
            onCreateAlertFromEvent={createAlertFromEvent}
            onCreateTaskFromArbitrage={createTaskFromArbitrage}
            onLaunchDeskBrief={launchDeskBrief}
            onOpenStreamsModal={() => setStreamsOpen(true)}
            onNavigateTasks={() => navigate("tasks")}
            onOpenFullWire={() => {
              setWireTab("wire");
              if (route !== "news/wire") navigate("news/wire");
            }}
            onOpenFullCalendar={() => {
              setWireTab("calendar");
              if (route !== "news/calendar") navigate("news/calendar");
            }}
            onFeedsActivated={() => {
              void loadAll();
            }}
            subbarCenterHost={subbarCenterEl}
            subbarActionsHost={subbarActionsEl}
            onTopicChange={setTerminalTopic}
            onInstrumentsLoaded={setTerminalInstruments}
          />
        ) : wireTab === "calendar" ? (
          <NewsCalendarView
            core={reqCore}
            t={t}
            onCreateMacroBlackout={createMacroBlackoutTask}
          />
        ) : wireTab === "predictions" ? (
          <div
            className="f-panel nws-pred-full"
            data-testid="news-predictions-full"
          >
            <div className="nws-markets-head">
              <h2 className="nws-card-heading">{t("Prediction Markets")}</h2>
              <form
                className="nws-pred-search-form"
                onSubmit={(e) => void handlePolySearchSubmit(e)}
              >
                <div className="nws-pred-search-wrap">
                  <Search size={12} aria-hidden="true" />
                  <input
                    type="search"
                    className="nws-pred-search-input"
                    data-testid="polymarket-search-input"
                    aria-label={t("Search Polymarket…")}
                    placeholder={t("Search Polymarket…")}
                    value={polySearchQuery}
                    onChange={(e) => {
                      const next = e.target.value;
                      setPolySearchQuery(next);
                      if (!next.trim()) setPolySearchResults(null);
                    }}
                  />
                </div>
                <button
                  type="submit"
                  className="wt-btn-soft nws-poly-sync-btn"
                  disabled={polySearching || !polySearchQuery.trim()}
                >
                  {polySearching ? t("Searching…") : t("Search")}
                </button>
                {polySearchResults !== null && (
                  <button
                    type="button"
                    className="wt-btn-soft nws-poly-sync-btn"
                    onClick={() => {
                      setPolySearchQuery("");
                      setPolySearchResults(null);
                    }}
                  >
                    {t("Clear")}
                  </button>
                )}
              </form>
              <span className="f-pill f-mono">Polymarket</span>
            </div>
            <PolymarketPositionsPanel
              onTradePosition={(mkt) => setTradePolyMarket(mkt)}
            />
            {polySearchResults !== null ? (
              polySearchResults.length === 0 ? (
                <p className="nws-study-empty">{t("No matching markets")}</p>
              ) : (
                <div
                  className="nws-pred-grid"
                  data-testid="polymarket-search-results"
                >
                  {polySearchResults.map((sm) => {
                    const mkt: PredictionMarket = {
                      id: sm.id,
                      venue: "polymarket",
                      slug: sm.slug || "",
                      question: sm.question,
                      category: sm.category || "macro",
                      yesProb: sm.yesProb,
                      noProb: sm.noProb,
                      volume24h: sm.volumeUsd,
                      liquidity: sm.liquidityUsd,
                      change24h: 0,
                      endDate: sm.endDateIso,
                      url: sm.url || "",
                      region: "global",
                      lat: 0,
                      lon: 0,
                      updatedAt: 0,
                    };
                    const href = safeHttpsHref(sm.url);
                    const end = formatMarketEndDate(sm.endDateIso);
                    return (
                      <article className="nws-mkt-card" key={sm.id}>
                        <div className="nws-mkt-top">
                          {href ? (
                            <a
                              href={href}
                              target="_blank"
                              rel="noopener noreferrer"
                              className="nws-mkt-link"
                            >
                              {sm.question}
                            </a>
                          ) : (
                            <strong>{sm.question}</strong>
                          )}
                          <span className="f-pill f-mono">
                            {formatProbPct(sm.yesProb)}
                          </span>
                        </div>
                        <div className="nws-prob-bar">
                          <div
                            className="nws-prob-fill is-poly"
                            style={{
                              width: `${Math.max(4, Math.min(100, sm.yesProb * 100))}%`,
                            }}
                          />
                        </div>
                        <div className="nws-mkt-meta">
                          <span className="f-pill">Polymarket</span>
                          <span className="f-mono nws-mkt-stat">
                            {formatCompactUSD(sm.volumeUsd)}
                          </span>
                          {end && (
                            <span className="f-mono nws-mkt-stat">{end}</span>
                          )}
                          <button
                            type="button"
                            className="wt-btn-soft nws-poly-trade-btn"
                            onClick={() => setTradePolyMarket(mkt)}
                          >
                            {t("Trade")}
                          </button>
                        </div>
                      </article>
                    );
                  })}
                </div>
              )
            ) : (
              <>
                <div className="nws-pred-grid">
                  {visibleMarkets.map((mkt) => {
                    const delta = formatSignedDeltaPct(mkt.change24h);
                    const end = formatMarketEndDate(mkt.endDate);
                    const href = safeHttpsHref(mkt.url);
                    const yesPct = Math.max(
                      1,
                      Math.min(99, Math.round(mkt.yesProb * 100)),
                    );
                    const noPct = 100 - yesPct;
                    return (
                      <article className="nws-mkt-card" key={mkt.id}>
                        <div className="nws-mkt-top">
                          {href ? (
                            <a
                              href={href}
                              target="_blank"
                              rel="noopener noreferrer"
                              className="nws-mkt-link"
                            >
                              {mkt.question}
                            </a>
                          ) : (
                            <strong>{mkt.question}</strong>
                          )}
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
                        <div className="nws-mkt-meta">
                          <span className="f-mono nws-mkt-stat">
                            {formatCompactUSD(mkt.volume24h)}
                          </span>
                          {delta && (
                            <span
                              className={`f-mono nws-mkt-delta ${delta.startsWith("+") ? "is-bull" : "is-bear"}`}
                            >
                              {delta}
                            </span>
                          )}
                          {end && (
                            <span className="f-mono nws-mkt-stat">{end}</span>
                          )}
                          <div className="nws-odds-pair nws-odds-pair-end">
                            <button
                              type="button"
                              className="nws-odds-btn is-yes f-mono"
                              title={t("Buy YES")}
                              onClick={() => openPolyTrade(mkt, "YES")}
                            >
                              {`YES ${yesPct}¢`}
                            </button>
                            <button
                              type="button"
                              className="nws-odds-btn is-no f-mono"
                              title={t("Buy NO")}
                              onClick={() => openPolyTrade(mkt, "NO")}
                            >
                              {`NO ${noPct}¢`}
                            </button>
                          </div>
                        </div>
                      </article>
                    );
                  })}
                </div>
              </>
            )}
          </div>
        ) : (
          <div className="nws-grid">
            <NewsFilterRail
              t={t}
              query={query}
              hours={hours}
              sortMode={sortMode}
              deskPreset={deskPreset}
              categories={categories}
              region={region}
              catalyst={catalyst}
              excludeNoise={excludeNoise}
              rawEventsCount={rawEvents.length}
              regionCounts={mapSummary?.regionCounts}
              onChangeQuery={(value) => {
                setActiveCluster("");
                setQuery(value);
              }}
              onClearQuery={() => {
                setActiveCluster("");
                setQuery("");
              }}
              onChangeHours={setHours}
              onChangeSortMode={setSortMode}
              onSelectDeskPreset={handleSelectDeskPreset}
              onToggleCategory={handleToggleCategory}
              onChangeRegion={setRegion}
              onChangeCatalyst={(val) => {
                setDeskPreset("all");
                setCatalyst(val);
              }}
              onToggleExcludeNoise={setExcludeNoise}
            />

            <section className="f-panel nws-center" aria-label={t("News Wire")}>
              {(mapSummary?.clusters?.length ?? 0) > 0 && (
                <div className="nws-center-head">
                  <div className="nws-clusters">
                    {mapSummary!.clusters.slice(0, 6).map((c) => {
                      const active = activeCluster === c.id;
                      return (
                        <button
                          key={c.id}
                          type="button"
                          aria-pressed={active}
                          className={`nws-cluster-chip ${active ? "is-selected" : ""}`}
                          onClick={() =>
                            toggleCluster(c.id, c.tickers?.[0] ?? c.topic)
                          }
                        >
                          <span>{c.topic}</span>
                          <span className="f-mono nws-pill-count">
                            {c.eventCount}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                </div>
              )}

              <div
                className="nws-wire-scroll f-table"
                data-testid="intel-events-list"
              >
                {shownRows.slice(0, 160).map((ev) => {
                  const age = formatRelativeTime(ev.publishedAt);
                  const selected = selectedEvent?.id === ev.id;
                  const sentCls =
                    ev.sentiment === "bullish"
                      ? "is-sent-bull"
                      : ev.sentiment === "bearish"
                        ? "is-sent-bear"
                        : "is-sent-neutral";
                  return (
                    <div
                      key={ev.id}
                      className={`f-row nws-row ${sentCls} ${selected ? "is-selected" : ""}`}
                    >
                      <div className="nws-row-main">
                        <div className="nws-row-title-line">
                          <button
                            type="button"
                            className="nws-card-title"
                            onClick={() => setSelectedId(ev.id)}
                          >
                            {displayEventTitle(ev)}
                          </button>
                          {age && <span className="nws-age f-mono">{age}</span>}
                        </div>
                        <div className="nws-meta-row">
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
                          {ev.catalyst && ev.catalyst !== "general" && (
                            <span className="f-pill f-mono">
                              {formatCatalystLabel(ev.catalyst)}
                            </span>
                          )}
                          {(ev.uniquePublishers ?? 0) >= 2 && (
                            <span className="nws-meta-region f-mono">
                              {`${ev.uniquePublishers}W`}
                            </span>
                          )}
                          {ev.region && (
                            <span className="nws-meta-region f-mono">
                              {ev.region.toUpperCase()}
                            </span>
                          )}
                          {ev.tickers?.slice(0, 4).map((tk) => {
                            const cleanTk = cleanDisplayTicker(tk);
                            return (
                              <button
                                key={tk}
                                type="button"
                                className="nws-ticker-chip f-mono"
                                onClick={() => openTickerChart(tk)}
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
                        </div>
                      </div>

                      <div className="nws-row-actions">
                        {ev.storyId && (
                          <button
                            type="button"
                            className="f-icon-btn"
                            title={t("Analyze Story")}
                            aria-label={t("Analyze Story")}
                            onClick={() => {
                              setSelectedId(ev.id);
                              void handleAnalyzeStoryId(ev.storyId!);
                            }}
                          >
                            <Sparkles size={13} aria-hidden="true" />
                          </button>
                        )}
                        <button
                          type="button"
                          className="f-icon-btn"
                          title={t("Ask in Chat")}
                          aria-label={t("Ask in Chat")}
                          onClick={() => askAgent(ev)}
                        >
                          <MessageSquare size={13} aria-hidden="true" />
                        </button>
                        <button
                          type="button"
                          className="f-icon-btn"
                          title={t("Create Alert")}
                          aria-label={t("Create Alert")}
                          onClick={() => createAlertFromEvent(ev)}
                        >
                          <Zap size={13} aria-hidden="true" />
                        </button>
                        {ev.tickers?.[0] && (
                          <button
                            type="button"
                            className="f-icon-btn"
                            title={t("Open chart")}
                            aria-label={t("Open chart")}
                            onClick={() => openTickerChart(ev.tickers![0])}
                          >
                            <CandlestickChart size={13} aria-hidden="true" />
                          </button>
                        )}
                        {safeHttpsHref(ev.url) && (
                          <a
                            href={safeHttpsHref(ev.url)}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="f-icon-btn"
                            title={t("Open source")}
                            aria-label={t("Open source")}
                          >
                            <ExternalLink size={13} aria-hidden="true" />
                          </a>
                        )}
                      </div>
                    </div>
                  );
                })}

                {shownRows.length === 0 && busy && mapSummary === null && (
                  <div className="nws-empty-wire">
                    <p>{t("Loading…")}</p>
                  </div>
                )}

                {shownRows.length === 0 && !(busy && mapSummary === null) && (
                  <div className="nws-empty-wire">
                    <p>
                      {hasFilters
                        ? t("No headlines matching the active filters.")
                        : t("No headlines synced yet for this window.")}
                    </p>
                    <div className="nws-empty-actions">
                      {hasFilters ? (
                        <button
                          type="button"
                          className="wt-btn-soft"
                          onClick={() => {
                            setDeskPreset("all");
                            setCategories([]);
                            setCatalyst("");
                            setExcludeNoise(false);
                            setRegion("");
                            setActiveCluster("");
                            setQuery("");
                          }}
                        >
                          {t("Clear filters")}
                        </button>
                      ) : (
                        <button
                          type="button"
                          className="wt-btn-rose-sm"
                          disabled={busy}
                          onClick={() => void handleSync()}
                        >
                          <RefreshCw
                            size={13}
                            className={busy ? "spin" : ""}
                            aria-hidden="true"
                          />
                          <span>{t("Sync news now")}</span>
                        </button>
                      )}
                      <button
                        type="button"
                        className="wt-btn-soft"
                        onClick={() => navigate("data/macro")}
                      >
                        {t("Manage sources")}
                      </button>
                    </div>
                  </div>
                )}
              </div>
            </section>

            <NewsReaderPane
              t={t}
              core={reqCore}
              selectedEvent={selectedEvent}
              selectedAnalysis={selectedAnalysis}
              analyzingStory={analyzingStory}
              translatingEvent={translatingEventId === selectedEvent?.id}
              translateTargetLang={effectiveTranslateLang}
              matchedMarkets={matchedMarkets}
              matchingMarkets={matchingMarkets}
              marketTape={pulseSnapshot?.marketTape}
              sentimentPulse={sentimentPulse}
              sentiment4D={pulseSnapshot?.sentiment4D}
              predictions={predictions}
              visibleMarkets={visibleMarkets}
              predVenue={predVenue}
              sentimentText={sentimentText}
              sentimentTone={sentimentTone}
              onSelectPredVenue={setPredVenue}
              onOpenTickerChart={openTickerChart}
              onAskAgent={askAgent}
              onAnalyzeEvent={(ev) => {
                if (ev.storyId) void handleAnalyzeStoryId(ev.storyId);
              }}
              onTranslateEvent={(ev) => void handleTranslateEvent(ev)}
              onCreateAlertFromEvent={createAlertFromEvent}
              onCreateTaskFromArbitrage={createTaskFromArbitrage}
              onTradeMarket={openPolyTrade}
            />
          </div>
        )}
      </div>

      <WorkspaceTelemetry
        left={
          <>
            <StatusDotRail
              items={[
                {
                  id: "feeds",
                  label: t("Feeds"),
                  tone:
                    activeFeedCount === null
                      ? "muted"
                      : activeFeedCount > 0
                        ? "ok"
                        : "warn",
                  tooltip:
                    activeFeedCount === null
                      ? t("Feeds")
                      : activeFeedCount > 0
                        ? `${t("Feeds")} · ${activeFeedCount} ${t("Active")}`
                        : `${t("Feeds")} · ${t("No feeds")}`,
                  alertText: activeFeedCount === 0 ? t("No feeds") : undefined,
                  onClick: () => navigate("data/macro"),
                },
              ]}
            />
            <span className="wt-tbar-item f-mono">
              {t("Headlines")} <b>{filteredEvents.length}</b>
            </span>
            <span className="wt-tbar-item f-mono">
              {t("Markets")} <b>{predictions?.markets?.length ?? 0}</b>
            </span>
          </>
        }
      />

      <PolymarketTradeModal
        market={tradePolyMarket}
        initialOutcome={tradePolyOutcome}
        onClose={() => setTradePolyMarket(null)}
        onAutomate={(mkt) => {
          try {
            const workflowGraph = buildPolymarketWorkflowGraph(mkt);
            window.sessionStorage.setItem(
              "fased.task.draft.v1",
              JSON.stringify({
                name: `Polymarket · ${mkt.question.slice(0, 42)}`,
                goalDomain: "news",
                goalObjective: `Execute Polymarket YES/NO rule-audited order on: ${mkt.question}`,
                scheduleKind: "event",
                eventFilter: "prediction.odds_shift",
                execMode: "hybrid",
                approvalPolicy: "manual",
                workflowGraph,
              }),
            );
          } catch {}
          navigate("tasks");
        }}
      />

      <NewsQuickTradeDrawer
        target={quickTradeTarget}
        onClose={() => setQuickTradeTarget(null)}
        onOpenFullChart={openTickerChart}
        onAutomateSymbol={(tgt) => {
          try {
            const workflowGraph = buildStrategyWorkflowGraph(
              "wf-news-macro-geo-leadlag",
              { venue: tgt.venue || "hyperliquid", symbol: tgt.symbol },
            );
            window.sessionStorage.setItem(
              "fased.task.draft.v1",
              JSON.stringify({
                name: `${tgt.symbol} News Catalyst`,
                goalDomain: "news",
                goalObjective: tgt.headline
                  ? `Automate ${tgt.symbol} setup on: ${tgt.headline.slice(0, 120)}`
                  : `Monitor & execute ${tgt.symbol} news catalyst workflow`,
                scheduleKind: "event",
                eventFilter: "news.fast",
                symbol: tgt.symbol,
                workflowGraph,
              }),
            );
          } catch {}
          navigate("tasks");
        }}
      />

      <NewsLiveStreamsModal
        open={streamsOpen}
        core={reqCore}
        t={t}
        onClose={() => setStreamsOpen(false)}
      />
    </section>
  );
}
