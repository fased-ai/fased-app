import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  CandlestickChart,
  Database,
  ExternalLink,
  MessageSquare,
  RefreshCw,
  Zap,
} from "../icons";
import { safeHttpsHref } from "../agents-v2";
import { DATA_PLUGINS_CHANGED_EVENT, fetchDataPlugins } from "../data-plugins";
import { parseTradeWorkspaceConfig, TRADE_STORAGE_KEY } from "../market-data";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import {
  buildIntelChatPrompt,
  consumeNewsFocusEvent,
  fetchIntelMap,
  fetchPredictions,
  formatProbPct,
  formatRelativeTime,
  newsPriorityLabel,
  setTradeNewsHandoff,
  syncIntelSources,
  type IntelEvent,
  type IntelMapSummary,
  type PredictionArbitrage,
  type PredictionList,
} from "../news";
import {
  NewsFilterRail,
  type SortMode,
  type TimeWindowHours,
} from "../components/news/NewsFilterRail";
import {
  NewsReaderPane,
  type PredictionVenueFilter,
} from "../components/news/NewsReaderPane";
import { MarketIntelPanel } from "../components/trade/MarketIntelPanel";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { StatusDotRail } from "../components/StatusDotRail";
import "./NewsWorkspace.css";

type WireTab = "wire" | "macro" | "intel";

export function NewsWorkspace() {
  const { t } = useUI();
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
    }),
    [core.mode, core.instanceId, core.request, core.stream],
  );

  const [category, setCategory] = useState("");
  const [region, setRegion] = useState("");
  const [hours, setHours] = useState<TimeWindowHours>(72);
  const [sortMode, setSortMode] = useState<SortMode>("latest");
  const [query, setQuery] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");
  const [wireTab, setWireTab] = useState<WireTab>(() =>
    route === "news/intel"
      ? "intel"
      : route === "news/macro"
        ? "macro"
        : "wire",
  );
  const [activeCluster, setActiveCluster] = useState("");
  const [predVenue, setPredVenue] = useState<PredictionVenueFilter>("");

  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [activeFeedCount, setActiveFeedCount] = useState<number | null>(null);

  const [mapSummary, setMapSummary] = useState<IntelMapSummary | null>(null);
  const [predictions, setPredictions] = useState<PredictionList | null>(null);
  const [selectedId, setSelectedId] = useState(() => consumeNewsFocusEvent());

  useEffect(() => {
    if (route === "news/intel") {
      setWireTab("intel");
    } else if (route === "news/macro") {
      setWireTab("macro");
    }
  }, [route]);

  useEffect(() => {
    const onHash = () => {
      const focused = consumeNewsFocusEvent();
      if (focused) {
        setSelectedId(focused);
        setCategory("");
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

  const loadMapAndPlugins = useCallback(async () => {
    if (reqCore.mode !== "ready") return;
    const epoch = ++mapReqRef.current;
    setError("");
    setBusy(true);
    try {
      const [mapRes, plugRes] = await Promise.all([
        fetchIntelMap(reqCore, { category, hours }),
        fetchDataPlugins(reqCore),
      ]);
      if (!mountedRef.current || epoch !== mapReqRef.current) return;
      setMapSummary(mapRes);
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
  }, [reqCore, category, hours, t]);

  const loadPredictions = useCallback(async () => {
    if (reqCore.mode !== "ready") return;
    const epoch = ++predReqRef.current;
    setError("");
    try {
      const predRes = await fetchPredictions(reqCore, {
        category,
        q: debouncedQuery,
        limit: 60,
      });
      if (!mountedRef.current || epoch !== predReqRef.current) return;
      setPredictions(predRes);
    } catch (err) {
      if (!mountedRef.current || epoch !== predReqRef.current) return;
      setError(err instanceof Error ? err.message : t("Failed to load news"));
    }
  }, [reqCore, category, debouncedQuery, t]);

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
      if (reloadTimer !== undefined) {
        window.clearTimeout(reloadTimer);
        reloadTimer = undefined;
      }
      if (immediate) {
        void loadAllRef.current();
        return;
      }
      reloadTimer = window.setTimeout(() => {
        reloadTimer = undefined;
        void loadAllRef.current();
      }, 500);
    };
    const unsub = streamClient.subscribe("intel", (frame) => {
      if (typeof document !== "undefined" && document.hidden) return;
      if (frame.event === "sync_complete") {
        scheduleReload(true);
      } else if (frame.event === "event" || frame.event === "prediction") {
        scheduleReload(false);
      }
    });
    return () => {
      if (reloadTimer !== undefined) window.clearTimeout(reloadTimer);
      unsub();
    };
  }, [streamClient, reqCore.mode]);

  const rawEvents = mapSummary?.events ?? [];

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

  const filteredEvents = useMemo(() => {
    const qLower = query.trim().toLowerCase();
    const filtered = rawEvents.filter((ev) => {
      if (region && ev.region !== region) return false;
      if (qLower) {
        const hay =
          `${ev.title} ${ev.summary ?? ""} ${ev.sourceName} ${(ev.tickers ?? []).join(" ")}`.toLowerCase();
        if (!hay.includes(qLower)) return false;
      }
      return true;
    });
    return [...filtered].sort((a, b) => {
      if (sortMode === "priority") {
        if (b.urgency !== a.urgency) return b.urgency - a.urgency;
        return b.publishedAt - a.publishedAt;
      }
      if (b.publishedAt !== a.publishedAt) return b.publishedAt - a.publishedAt;
      return b.urgency - a.urgency;
    });
  }, [rawEvents, region, query, sortMode]);

  const macroAndFilings = useMemo(
    () =>
      filteredEvents.filter(
        (ev) => ev.category === "macro" || ev.category === "policy",
      ),
    [filteredEvents],
  );

  const shownRows = wireTab === "wire" ? filteredEvents : macroAndFilings;

  // Auto-select first visible headline so the right reader pane never jumps vertically.
  const selectedEvent = useMemo<IntelEvent | null>(() => {
    if (shownRows.length === 0) return null;
    if (selectedId) {
      const match = shownRows.find((ev) => ev.id === selectedId);
      if (match) return match;
    }
    return shownRows[0] ?? null;
  }, [shownRows, selectedId]);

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

  const visibleMarkets = useMemo(() => {
    const list = predictions?.markets ?? [];
    if (!predVenue) return list;
    return list.filter((m) => m.venue.toLowerCase() === predVenue);
  }, [predictions, predVenue]);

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

  function createAlertFromEvent(ev: IntelEvent) {
    try {
      sessionStorage.setItem(
        "fased.task.draft.v1",
        JSON.stringify({
          name: `${ev.tickers?.[0] || ev.category.toUpperCase()} Catalyst Watch`,
          goalDomain: "news",
          goalObjective: `Monitor & react to ${ev.sentiment} ${ev.category} catalyst: ${ev.title.slice(0, 140)}`,
          scheduleKind: "event",
          eventFilter: "world.urgent",
          symbol: ev.tickers?.[0] || "",
        }),
      );
    } catch {}
    navigate("tasks");
  }

  function createTaskFromArbitrage(arb: PredictionArbitrage) {
    try {
      sessionStorage.setItem(
        "fased.task.draft.v1",
        JSON.stringify({
          name: `Arb Watch: ${arb.topic.slice(0, 48)}`,
          goalDomain: "trading",
          goalObjective: `Track Polymarket (${formatProbPct(arb.polymarketProb)}) vs Kalshi (${formatProbPct(arb.kalshiProb)}) ${arb.spreadPct.toFixed(1)}% spread on ${arb.topic}`,
          scheduleKind: "event",
          eventFilter: "world.prediction",
          symbol: arb.tickers?.[0] || "",
        }),
      );
    } catch {}
    navigate("tasks");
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
    wireTab !== "intel" &&
    activeFeedCount === 0 &&
    filteredEvents.length === 0 &&
    (predictions?.markets?.length ?? 0) === 0;

  if (isZeroState) {
    return (
      <section className="wt-pane-shell nws-shell" aria-label={t("News")}>
        <h1 className="sr-only">{t("News")}</h1>
        <div className="f-panel nws-zero-state">
          <p>{t("No news feeds are currently enabled.")}</p>
          <button
            type="button"
            className="wt-btn-rose-sm"
            onClick={() => navigate("data/macro")}
          >
            <Database size={14} aria-hidden="true" />
            <span>{t("Enable feeds in Settings")}</span>
          </button>
        </div>
      </section>
    );
  }

  const hasFilters = Boolean(category || region || query.trim());

  return (
    <section className="wt-pane-shell nws-shell" aria-label={t("News")}>
      <h1 className="sr-only">{t("News")}</h1>

      <header className="wt-subbar nws-subbar">
        <div className="wt-subbar-left">
          <div className="wt-subbar-nav" role="tablist" aria-label={t("News")}>
            <button
              type="button"
              role="tab"
              aria-selected={wireTab === "wire"}
              className={`wt-subbar-tab ${wireTab === "wire" ? "is-active" : ""}`}
              onClick={() => {
                setWireTab("wire");
                if (route !== "news") navigate("news");
              }}
            >
              <span>{t("News Wire")}</span>
              {filteredEvents.length > 0 && (
                <span className="f-tab-count f-mono">
                  {filteredEvents.length}
                </span>
              )}
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={wireTab === "macro"}
              className={`wt-subbar-tab ${wireTab === "macro" ? "is-active" : ""}`}
              onClick={() => {
                setWireTab("macro");
                if (route !== "news") navigate("news");
              }}
            >
              <span>{t("Macro & Filings")}</span>
              {macroAndFilings.length > 0 && (
                <span className="f-tab-count f-mono">
                  {macroAndFilings.length}
                </span>
              )}
            </button>
            <button
              type="button"
              role="tab"
              data-testid="news-tab-intel"
              aria-selected={wireTab === "intel"}
              className={`wt-subbar-tab ${wireTab === "intel" ? "is-active" : ""}`}
              onClick={() => {
                setWireTab("intel");
                if (route !== "news/intel") navigate("news/intel");
              }}
            >
              <span>{t("Market Intel")}</span>
            </button>
          </div>
        </div>
        <div className="wt-subbar-actions nws-rail-actions">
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

      <div className="nws-body">
        {error && (
          <div className="nws-error" role="alert">
            {error}
          </div>
        )}

        {wireTab === "intel" ? (
          <div className="f-panel nws-intel-full" data-testid="news-intel-full">
            <MarketIntelPanel
              venue="hyperliquid"
              symbol="BTC"
              layout="full"
              allowedTabs={[
                "perps",
                "calendar",
                "screener",
                "seasonality",
                "defi",
                "hl",
                "macro",
              ]}
              defaultSubTab="perps"
              onSelectSymbol={(v, sym) => openTickerChart(sym, undefined, v)}
            />
          </div>
        ) : (
          <div className="nws-grid">
            <NewsFilterRail
              t={t}
              query={query}
              hours={hours}
              sortMode={sortMode}
              category={category}
              region={region}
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
              onChangeCategory={setCategory}
              onChangeRegion={setRegion}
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
                {shownRows.slice(0, 60).map((ev) => {
                  const priority = newsPriorityLabel(ev.urgency);
                  const age = formatRelativeTime(ev.publishedAt);
                  const selected = selectedEvent?.id === ev.id;
                  return (
                    <div
                      key={ev.id}
                      className={`f-row nws-row ${selected ? "is-selected" : ""}`}
                    >
                      <div className="nws-row-main">
                        <div className="nws-row-title-line">
                          <button
                            type="button"
                            className="nws-card-title"
                            onClick={() => setSelectedId(ev.id)}
                          >
                            {ev.title}
                          </button>
                          {age && <span className="nws-age f-mono">{age}</span>}
                        </div>
                        <div className="nws-meta-row">
                          {priority && (
                            <span
                              className={`f-pill ${priority === "High" ? "is-danger" : ""}`}
                            >
                              {t(priority)}
                            </span>
                          )}
                          <span
                            className={`nws-sentiment-text ${sentimentTone(ev.sentiment)}`}
                          >
                            {sentimentText(ev.sentiment)}
                          </span>
                          <span className="nws-meta-source">
                            {ev.sourceName}
                          </span>
                          {ev.region && (
                            <span className="nws-meta-region f-mono">
                              {ev.region.toUpperCase()}
                            </span>
                          )}
                          {ev.tickers?.slice(0, 4).map((tk) => (
                            <button
                              key={tk}
                              type="button"
                              className="nws-ticker-chip f-mono"
                              onClick={() => openTickerChart(tk)}
                            >
                              {tk}
                            </button>
                          ))}
                        </div>
                      </div>

                      <div className="nws-row-actions">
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
                            setCategory("");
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
              selectedEvent={selectedEvent}
              sentimentPulse={sentimentPulse}
              predictions={predictions}
              visibleMarkets={visibleMarkets}
              predVenue={predVenue}
              sentimentText={sentimentText}
              sentimentTone={sentimentTone}
              onSelectPredVenue={setPredVenue}
              onOpenTickerChart={openTickerChart}
              onAskAgent={askAgent}
              onCreateAlertFromEvent={createAlertFromEvent}
              onCreateTaskFromArbitrage={createTaskFromArbitrage}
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
    </section>
  );
}
