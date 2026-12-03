import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  CandlestickChart,
  ExternalLink,
  MessageSquare,
  RefreshCw,
  Search,
  Settings,
  ShieldCheck,
  X,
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
  formatCompactUSD,
  formatMarketEndDate,
  formatProbPct,
  formatRelativeTime,
  formatSignedDeltaPct,
  NEWS_CATEGORIES,
  NEWS_REGIONS,
  newsPriorityLabel,
  setTradeNewsHandoff,
  syncIntelSources,
  venueDisplayName,
  type IntelEvent,
  type IntelMapSummary,
  type PredictionArbitrage,
  type PredictionList,
} from "../news";
import "./NewsWorkspace.css";

type WireTab = "wire" | "macro";
type TimeWindowHours = 24 | 72 | 168;
type SortMode = "latest" | "priority";
type PredictionVenueFilter = "" | "polymarket" | "kalshi";

export function NewsWorkspace() {
  const { t } = useUI();
  const {
    core,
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
  const [wireTab, setWireTab] = useState<WireTab>("wire");
  const [activeCluster, setActiveCluster] = useState("");
  const [predVenue, setPredVenue] = useState<PredictionVenueFilter>("");

  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [activeFeedCount, setActiveFeedCount] = useState<number | null>(null);

  const [mapSummary, setMapSummary] = useState<IntelMapSummary | null>(null);
  const [predictions, setPredictions] = useState<PredictionList | null>(null);
  const [selectedId, setSelectedId] = useState(() => consumeNewsFocusEvent());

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

  const loadMapAndPlugins = useCallback(async () => {
    if (reqCore.mode !== "ready") return;
    setError("");
    setBusy(true);
    try {
      const [mapRes, plugRes] = await Promise.all([
        fetchIntelMap(reqCore, { category, hours }),
        fetchDataPlugins(reqCore),
      ]);
      setMapSummary(mapRes);
      const count =
        (plugRes.summary?.activeNews ?? 0) +
        (plugRes.summary?.activePredictions ?? 0);
      setActiveFeedCount(count);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to load news"));
    } finally {
      setBusy(false);
    }
  }, [reqCore, category, hours, t]);

  const loadPredictions = useCallback(async () => {
    if (reqCore.mode !== "ready") return;
    setError("");
    try {
      const predRes = await fetchPredictions(reqCore, {
        category,
        q: debouncedQuery,
        limit: 60,
      });
      setPredictions(predRes);
    } catch (err) {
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
    window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
    return () =>
      window.removeEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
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

  function openTickerChart(symbol: string, sentiment?: string) {
    try {
      const parsed = parseTradeWorkspaceConfig(
        localStorage.getItem(TRADE_STORAGE_KEY),
      );
      const updated = {
        ...parsed,
        tiles: parsed.tiles.map((tile) =>
          tile.id === parsed.activeTileId ? { ...tile, symbol } : tile,
        ),
      };
      localStorage.setItem(TRADE_STORAGE_KEY, JSON.stringify(updated));
    } catch {}
    setTradeNewsHandoff({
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
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Sync failed"));
    } finally {
      setBusy(false);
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

  const isZeroState =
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
            onClick={() => openSettingsModal("data")}
          >
            <Settings size={14} aria-hidden="true" />
            <span>{t("Enable feeds in Settings")}</span>
          </button>
        </div>
      </section>
    );
  }

  const regionEntries = Object.entries(mapSummary?.regionCounts ?? {});
  const hasFilters = Boolean(category || region || query.trim());

  return (
    <section className="wt-pane-shell nws-shell" aria-label={t("News")}>
      {error && (
        <div className="nws-error" role="alert">
          {error}
        </div>
      )}

      <div className="nws-grid">
        <aside className="f-panel nws-left" aria-label={t("News filters")}>
          <div className="nws-rail-head">
            <h1>{t("News")}</h1>
            <div className="nws-rail-actions">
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
                title={t("Data & Feeds")}
                aria-label={t("Data & Feeds")}
                onClick={() => openSettingsModal("data")}
              >
                <Settings size={14} aria-hidden="true" />
              </button>
            </div>
          </div>

          <div className="f-kpi-grid nws-kpi-block">
            <div className="f-kpi-tile">
              <span>{t("Headlines")}</span>
              <strong className="f-mono">{filteredEvents.length}</strong>
            </div>
            <div className="f-kpi-tile">
              <span>{t("Markets")}</span>
              <strong className="f-mono">
                {predictions?.markets?.length ?? 0}
              </strong>
            </div>
            <div className="f-kpi-tile">
              <span>{t("Feeds")}</span>
              <strong className="f-mono">{activeFeedCount ?? 0}</strong>
            </div>
            <div className="f-kpi-tile">
              <span>{t("Regions")}</span>
              <strong className="f-mono">{regionEntries.length}</strong>
            </div>
          </div>

          <div className="nws-search-wrap">
            <Search size={13} aria-hidden="true" />
            <input
              type="search"
              className="nws-search-input"
              aria-label={t("Search")}
              placeholder={t("Search")}
              value={query}
              onChange={(e) => {
                setActiveCluster("");
                setQuery(e.target.value);
              }}
            />
            {query && (
              <button
                type="button"
                className="nws-search-clear"
                aria-label={t("Clear search")}
                onClick={() => {
                  setActiveCluster("");
                  setQuery("");
                }}
              >
                <X size={12} aria-hidden="true" />
              </button>
            )}
          </div>

          <div className="nws-rail-scroll">
            <div className="nws-control-block">
              <span className="nws-rail-label">{t("Window")}</span>
              <div className="f-seg" role="group" aria-label={t("Time window")}>
                {(
                  [
                    [24, "24h"],
                    [72, "72h"],
                    [168, "7d"],
                  ] as const
                ).map(([h, lbl]) => (
                  <button
                    key={h}
                    type="button"
                    aria-pressed={hours === h}
                    onClick={() => setHours(h)}
                  >
                    {lbl}
                  </button>
                ))}
              </div>
            </div>

            <div className="nws-control-block">
              <span className="nws-rail-label">{t("Sort")}</span>
              <div className="f-seg" role="group" aria-label={t("Sort order")}>
                <button
                  type="button"
                  aria-pressed={sortMode === "latest"}
                  onClick={() => setSortMode("latest")}
                >
                  {t("Latest")}
                </button>
                <button
                  type="button"
                  aria-pressed={sortMode === "priority"}
                  onClick={() => setSortMode("priority")}
                >
                  {t("Priority")}
                </button>
              </div>
            </div>

            <div className="nws-rail-section">
              <span className="nws-rail-label">{t("Category")}</span>
              <div
                className="f-chip-group"
                role="group"
                aria-label={t("Category")}
              >
                {NEWS_CATEGORIES.map((c) => (
                  <button
                    key={c.id || "all"}
                    type="button"
                    className={`nws-chip ${category === c.id ? "is-selected" : ""}`}
                    aria-pressed={category === c.id}
                    onClick={() => setCategory(c.id)}
                  >
                    {t(c.label)}
                  </button>
                ))}
              </div>
            </div>

            <div className="nws-rail-section">
              <span className="nws-rail-label">{t("Regions")}</span>
              <div
                className="f-chip-group"
                role="group"
                aria-label={t("Regions")}
              >
                {NEWS_REGIONS.map((r) => {
                  const count =
                    r.id === ""
                      ? rawEvents.length
                      : (mapSummary?.regionCounts?.[r.id] ?? 0);
                  return (
                    <button
                      key={r.id || "all-regions"}
                      type="button"
                      className={`nws-chip ${region === r.id ? "is-selected" : ""}`}
                      aria-pressed={region === r.id}
                      onClick={() => setRegion(r.id)}
                    >
                      <span>{r.id === "" ? t(r.label) : r.label}</span>
                      {count > 0 && (
                        <span className="nws-pill-count f-mono">{count}</span>
                      )}
                    </button>
                  );
                })}
              </div>
            </div>
          </div>
        </aside>

        <section className="f-panel nws-center" aria-label={t("News Wire")}>
          <div className="nws-center-head">
            <div className="f-tabs nws-tabs" role="tablist">
              <button
                type="button"
                role="tab"
                aria-selected={wireTab === "wire"}
                className={wireTab === "wire" ? "is-selected" : ""}
                onClick={() => setWireTab("wire")}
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
                className={wireTab === "macro" ? "is-selected" : ""}
                onClick={() => setWireTab("macro")}
              >
                <span>{t("Macro & Filings")}</span>
                {macroAndFilings.length > 0 && (
                  <span className="f-tab-count f-mono">
                    {macroAndFilings.length}
                  </span>
                )}
              </button>
            </div>

            {(mapSummary?.clusters?.length ?? 0) > 0 && (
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
            )}
          </div>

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
                      <span className="nws-meta-source">{ev.sourceName}</span>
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
                    onClick={() => openSettingsModal("data")}
                  >
                    {t("Manage sources")}
                  </button>
                </div>
              </div>
            )}
          </div>
        </section>

        <aside className="nws-right" aria-label={t("Reader and markets")}>
          <article className="f-panel nws-reader" data-testid="intel-inspector">
            {selectedEvent ? (
              <>
                <div className="nws-reader-meta">
                  <span className="nws-reader-source">
                    {selectedEvent.verified && (
                      <ShieldCheck size={13} aria-hidden="true" />
                    )}
                    <span>{selectedEvent.sourceName}</span>
                  </span>
                  {selectedEvent.publishedAt > 0 && (
                    <span className="nws-age f-mono">
                      {formatRelativeTime(selectedEvent.publishedAt)}
                    </span>
                  )}
                </div>

                <h2 className="nws-reader-title">{selectedEvent.title}</h2>

                <div className="nws-reader-badges">
                  {newsPriorityLabel(selectedEvent.urgency) && (
                    <span
                      className={`f-pill ${newsPriorityLabel(selectedEvent.urgency) === "High" ? "is-danger" : ""}`}
                    >
                      {t(newsPriorityLabel(selectedEvent.urgency))}
                    </span>
                  )}
                  <span className="f-pill f-mono">
                    {`${t("Urgency")} ${Math.round(selectedEvent.urgency * 100)}%`}
                  </span>
                  {selectedEvent.confidence > 0 && (
                    <span className="f-pill f-mono">
                      {`${t("Confidence")} ${Math.round(selectedEvent.confidence * 100)}%`}
                    </span>
                  )}
                  <span
                    className={`nws-sentiment-text ${sentimentTone(selectedEvent.sentiment)}`}
                  >
                    {sentimentText(selectedEvent.sentiment)}
                  </span>
                  {selectedEvent.region && (
                    <span className="f-pill f-mono">
                      {selectedEvent.region.toUpperCase()}
                    </span>
                  )}
                  {selectedEvent.scoreProvider && (
                    <span className="f-pill f-mono">
                      {selectedEvent.scoreProvider}
                    </span>
                  )}
                </div>

                {selectedEvent.summary && (
                  <p className="nws-reader-summary">{selectedEvent.summary}</p>
                )}

                {(selectedEvent.tickers?.length ?? 0) > 0 && (
                  <div className="f-chip-group">
                    {selectedEvent.tickers!.map((tk) => (
                      <button
                        key={tk}
                        type="button"
                        className="nws-ticker-chip f-mono"
                        onClick={() =>
                          openTickerChart(tk, selectedEvent.sentiment)
                        }
                      >
                        <CandlestickChart size={11} aria-hidden="true" />
                        <span>{tk}</span>
                      </button>
                    ))}
                  </div>
                )}

                <div className="nws-reader-actions">
                  <button
                    type="button"
                    className="wt-btn-rose-sm"
                    onClick={() => askAgent(selectedEvent)}
                  >
                    <MessageSquare size={13} aria-hidden="true" />
                    <span>{t("Ask in Chat")}</span>
                  </button>
                  {selectedEvent.tickers?.[0] && (
                    <button
                      type="button"
                      className="wt-btn-soft"
                      onClick={() =>
                        openTickerChart(
                          selectedEvent.tickers![0],
                          selectedEvent.sentiment,
                        )
                      }
                    >
                      <CandlestickChart size={13} aria-hidden="true" />
                      <span>{`${t("Trade")} ${selectedEvent.tickers[0]}`}</span>
                    </button>
                  )}
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() => createAlertFromEvent(selectedEvent)}
                  >
                    <Zap size={13} aria-hidden="true" />
                    <span>{t("Create Task")}</span>
                  </button>
                  {safeHttpsHref(selectedEvent.url) && (
                    <a
                      href={safeHttpsHref(selectedEvent.url)}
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
              </>
            ) : (
              <p className="nws-empty-inline">
                {t("Select a headline to inspect details.")}
              </p>
            )}
          </article>

          <div className="f-panel nws-pulse" data-testid="news-sentiment-pulse">
            <h2 className="nws-card-heading">{t("Sentiment Pulse")}</h2>
            <div className="nws-sentiment-bars">
              <div className="nws-sentiment-row">
                <span className="nws-sentiment-text is-bull">
                  {t("Bullish")}
                </span>
                <div className="nws-prob-bar">
                  <div
                    className="nws-prob-fill is-bull"
                    style={{ width: `${sentimentPulse.bullPct}%` }}
                  />
                </div>
                <strong className="f-mono">{sentimentPulse.bullish}</strong>
              </div>
              <div className="nws-sentiment-row">
                <span className="nws-sentiment-text is-neutral">
                  {t("Neutral")}
                </span>
                <div className="nws-prob-bar">
                  <div
                    className="nws-prob-fill is-neutral"
                    style={{ width: `${sentimentPulse.neutPct}%` }}
                  />
                </div>
                <strong className="f-mono">{sentimentPulse.neutral}</strong>
              </div>
              <div className="nws-sentiment-row">
                <span className="nws-sentiment-text is-bear">
                  {t("Bearish")}
                </span>
                <div className="nws-prob-bar">
                  <div
                    className="nws-prob-fill is-bear"
                    style={{ width: `${sentimentPulse.bearPct}%` }}
                  />
                </div>
                <strong className="f-mono">{sentimentPulse.bearish}</strong>
              </div>
            </div>
          </div>

          <div className="f-panel nws-markets">
            <div className="nws-markets-head">
              <h2 className="nws-card-heading">{t("Prediction Markets")}</h2>
              <div
                className="f-seg nws-venue-seg"
                role="group"
                aria-label={t("Prediction venue")}
              >
                {(
                  [
                    ["", "All"],
                    ["polymarket", "Polymarket"],
                    ["kalshi", "Kalshi"],
                  ] as const
                ).map(([v, lbl]) => (
                  <button
                    key={v || "all"}
                    type="button"
                    aria-pressed={predVenue === v}
                    onClick={() => setPredVenue(v)}
                  >
                    {v === "" ? t(lbl) : lbl}
                  </button>
                ))}
              </div>
            </div>

            <div
              className="nws-markets-list"
              data-testid="intel-predictions-list"
            >
              {(predictions?.arbitrage ?? []).map((arb) => (
                <article className="nws-arb-card" key={arb.id}>
                  <div className="nws-mkt-top">
                    <strong>{arb.topic}</strong>
                    <span className="f-pill is-warn f-mono">
                      {t("Spread")} {arb.spreadPct.toFixed(1)}%
                    </span>
                  </div>
                  <div className="nws-mkt-meta f-mono">
                    <span className="f-pill">
                      Polymarket {formatProbPct(arb.polymarketProb)}
                    </span>
                    <span className="f-pill">
                      Kalshi {formatProbPct(arb.kalshiProb)}
                    </span>
                    <button
                      type="button"
                      className="wt-btn-soft"
                      onClick={() => createTaskFromArbitrage(arb)}
                    >
                      <Zap size={11} aria-hidden="true" />
                      <span>{t("Create Task")}</span>
                    </button>
                  </div>
                </article>
              ))}

              {visibleMarkets.map((mkt) => {
                const delta = formatSignedDeltaPct(mkt.change24h);
                const end = formatMarketEndDate(mkt.endDate);
                const href = safeHttpsHref(mkt.url);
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
                      <span className="f-pill f-mono">
                        {formatProbPct(mkt.yesProb)}
                      </span>
                    </div>
                    <div className="nws-prob-bar">
                      <div
                        className={`nws-prob-fill ${mkt.venue.toLowerCase() === "kalshi" ? "is-kalshi" : "is-poly"}`}
                        style={{
                          width: `${Math.max(4, Math.min(100, mkt.yesProb * 100))}%`,
                        }}
                      />
                    </div>
                    <div className="nws-mkt-meta">
                      <span className="f-pill">
                        {venueDisplayName(mkt.venue)}
                      </span>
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
                    </div>
                  </article>
                );
              })}

              {visibleMarkets.length === 0 &&
                (predictions?.arbitrage?.length ?? 0) === 0 && (
                  <p className="nws-empty-inline">
                    {t("No active markets for this filter.")}
                  </p>
                )}
            </div>
          </div>
        </aside>
      </div>
    </section>
  );
}
