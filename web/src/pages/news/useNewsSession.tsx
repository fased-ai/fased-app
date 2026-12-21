import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useUI } from "../../ui-preferences";
import { useWorkspace } from "../../workspace";
import {
  consumeNewsFocusEvent,
  type IntelMapSummary,
  type MatchedPredictionMarket,
  type NewsAnalysis,
  type PredictionList,
  type PredictionMarket,
  type PulseSnapshot,
  type Stage2TriageConfig,
} from "../../news";
import {
  type DeskPreset,
  type SortMode,
  type TimeWindowHours,
} from "../../components/news/NewsFilterRail";
import { type PredictionVenueFilter } from "../../components/news/NewsReaderPane";
import {
  NEWS_SQUAWK_STORAGE_KEY,
  readSquawkEnabled,
} from "../../components/news/NewsMarketTape";
import type { NewsTopicKey } from "../../components/news/news-desk-templates";
import { type NewsQuickTradeTarget } from "../../components/news/NewsQuickTradeDrawer";
import { type PolymarketSearchMarket } from "../../predictions";
import type { Instrument } from "../../market-data";
import {
  WireTab,
  NEWS_LANG_FILTER_KEY,
  NEWS_LANG_DISPLAY,
  readNewsLangFilter,
  wireTabFromRoute,
} from "./view";
export function useNewsSession() {
  const { t, language } = useUI();
  const {
    core,
    route,
    agents,
    streamClient,
    launchChatPrompt,
    navigate,
    openSettingsModal,
    pushNotification,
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
    route === "news/macro" ? "macro" : "all",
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
  const [subbarActionsEl, setSubbarActionsEl] = useState<HTMLDivElement | null>(
    null,
  );
  const [activeCluster, setActiveCluster] = useState("");
  const [predVenue, setPredVenue] = useState<PredictionVenueFilter>("");

  const [busy, setBusy] = useState(false);
  const [analyzingStory, setAnalyzingStory] = useState(false);
  const setError = useCallback(
    (msg: string) => {
      const clean = msg.trim();
      if (!clean) return;
      pushNotification({
        source: "news",
        tone: "error",
        styleOverride: "toast",
        sound: "error",
        title: clean,
        dedupeKey: `news-err:${clean}`,
        durationMs: 5500,
      });
    },
    [pushNotification],
  );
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
        setDeskPreset("macro");
        setCategories(["macro", "policy"]);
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

  return {
    openPolyTrade,
    t,
    core,
    route,
    agents,
    streamClient,
    launchChatPrompt,
    navigate,
    openSettingsModal,
    reqCore,
    deskPreset,
    setDeskPreset,
    categories,
    setCategories,
    region,
    setRegion,
    catalyst,
    setCatalyst,
    excludeNoise,
    setExcludeNoise,
    langFilter,
    langMenuOpen,
    setLangMenuOpen,
    langMenuRef,
    hours,
    setHours,
    sortMode,
    setSortMode,
    query,
    setQuery,
    debouncedQuery,
    wireTab,
    setWireTab,
    terminalTopic,
    setTerminalTopic,
    terminalInstruments,
    setTerminalInstruments,
    subbarActionsEl,
    setSubbarActionsEl,
    activeCluster,
    setActiveCluster,
    predVenue,
    setPredVenue,
    busy,
    setBusy,
    analyzingStory,
    setAnalyzingStory,
    setError,
    activeFeedCount,
    setActiveFeedCount,
    mapSummary,
    setMapSummary,
    pulseSnapshot,
    setPulseSnapshot,
    analysesByStory,
    setAnalysesByStory,
    setTriageCfg,
    translatingEventId,
    setTranslatingEventId,
    effectiveTranslateLang,
    predictions,
    setPredictions,
    tradePolyMarket,
    setTradePolyMarket,
    tradePolyOutcome,
    quickTradeTarget,
    setQuickTradeTarget,
    polySearchQuery,
    setPolySearchQuery,
    polySearchResults,
    setPolySearchResults,
    polySearching,
    setPolySearching,
    matchedMarkets,
    setMatchedMarkets,
    matchingMarkets,
    setMatchingMarkets,
    matchReqRef,
    selectedId,
    setSelectedId,
    squawkEnabled,
    squawkEnabledRef,
    toggleSquawk,
    singleCategoryParam,
    mountedRef,
    mapReqRef,
    predReqRef,
    langOptions,
    selectLangFilter,
  };
}
export type NewsSession = ReturnType<typeof useNewsSession>;
