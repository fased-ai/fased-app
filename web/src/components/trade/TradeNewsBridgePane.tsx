import { readWire } from "../terminal/pane-registry";
import {
  journalModes,
  classifyJournalEntryMode,
  type JournalScopeMode,
} from "./trade-journal-analytics";
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useMemo,
  useState,
  useRef,
} from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { useWorkspace } from "../../workspace";
import { ExternalLink, Pause, Play, RefreshCw, Square, Zap } from "../../icons";
import {
  fetchPerpsMatrix,
  formatCompactVolume,
  type EconomicCalendarEvent,
  type Instrument,
  type PerpsMatrixSnapshot,
} from "../../market-data";
import {
  cleanWireHeadline,
  fetchIntelEvents,
  fetchIntelMap,
  fetchIntelPulse,
  fetchPredictions,
  formatCatalystLabel,
  formatCompactUSD,
  formatProbPct,
  formatRelativeTime,
  setNewsFocusEvent,
  type IntelEvent,
  type IntelMapSummary,
  type PredictionMarket,
  type PulseSnapshot,
} from "../../news";
import { listDeskJournal, type JournalEntry } from "../../quantlab-desk";
import {
  saveTaskDraft,
  activateUniversalTask,
  isHubDraft,
  listUniversalTasks,
  pauseUniversalTask,
  runUniversalTaskNow,
  type UniversalTask,
} from "../../tasks";
import { MarketSentimentTreemap } from "../news/MarketSentimentTreemap";
import { NarrativeVelocityScatter } from "../news/NarrativeVelocityScatter";
import { AssetCatalystMatrix } from "../news/AssetCatalystMatrix";
import { NewsRegimeGauge } from "../news/NewsRegimeGauge";
import { NewsCalendarView } from "../news/NewsCalendarView";
import { NewsSituationMap } from "../news/NewsSituationMap";
import { deduplicateHeadlines } from "../news/NewsHeadlineDedupe";
import "../../pages/TradeWorkspace.css";
import "../../pages/NewsWorkspace.css";

const PolymarketTradeModal = lazy(() =>
  import("../news/PolymarketTradeModal").then((m) => ({
    default: m.PolymarketTradeModal,
  })),
);

export type TradeBridgePaneKind =
  | "news_wire"
  | "calendar"
  | "news_heatmap"
  | "news_velocity"
  | "news_matrix"
  | "news_pulse"
  | "news_map"
  | "predictions"
  | "journal"
  | "tasks";

export interface TradeNewsBridgePaneProps {
  kind: TradeBridgePaneKind;
  hlInstruments: Instrument[];
  intelEvents: IntelEvent[];
  activeSymbol: string;
  onSelectSymbol: (venue: string, symbol: string) => void;
  onReplayJournalEntry?: (entry: JournalEntry) => void;
  onCreateMacroBlackout?: (ev?: EconomicCalendarEvent) => void;
}

export function TradeNewsBridgePane({
  kind,
  hlInstruments,
  intelEvents,
  activeSymbol,
  onSelectSymbol,
  onReplayJournalEntry,
  onCreateMacroBlackout,
}: TradeNewsBridgePaneProps) {
  const core = useCore();
  const { t } = useUI();
  const { navigate } = useWorkspace();

  const wireRef = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(false);
  const [unavailable, setUnavailable] = useState(false);
  const [wireEvents, setWireEvents] = useState<IntelEvent[]>(intelEvents);
  const [perpsMatrix, setPerpsMatrix] = useState<PerpsMatrixSnapshot | null>(
    null,
  );
  const [pulse, setPulse] = useState<PulseSnapshot | null>(null);
  const [mapSummary, setMapSummary] = useState<IntelMapSummary | null>(null);
  const [predictions, setPredictions] = useState<PredictionMarket[]>([]);
  const [tradeMarket, setTradeMarket] = useState<PredictionMarket | null>(null);
  const [tradeInitialSide, setTradeInitialSide] = useState<"YES" | "NO">("YES");
  const [journalEntries, setJournalEntries] = useState<JournalEntry[]>([]);
  const [journalFilter, setJournalFilter] = useState<JournalScopeMode>("all");
  const [tasks, setTasks] = useState<UniversalTask[]>([]);
  const [taskBusyId, setTaskBusyId] = useState<string>("");
  const [wireOnlySignal, setWireOnlySignal] = useState(false);

  useEffect(() => {
    if (intelEvents.length > 0) {
      setWireEvents(intelEvents);
    }
  }, [intelEvents]);

  useEffect(() => {
    const el = wireRef.current;
    if (kind !== "news_wire" || !el) return;
    let shown = typeof IntersectionObserver === "undefined";
    const sync = () => setVisible(shown && !document.hidden);
    const observer = shown
      ? null
      : new IntersectionObserver(([entry]) => {
          shown = entry.isIntersecting;
          sync();
        });
    observer?.observe(el);
    document.addEventListener("visibilitychange", sync);
    sync();
    return () => {
      observer?.disconnect();
      document.removeEventListener("visibilitychange", sync);
    };
  }, [kind]);

  useEffect(() => {
    if (kind !== "news_wire") return;
    setWireEvents(intelEvents);
    setUnavailable(false);
    if (core.mode !== "ready" || !visible || intelEvents.length) return;
    let active = true;
    void readWire(core).then(
      (res) => {
        if (active) setWireEvents(res.events ?? []);
      },
      () => {
        if (active) setUnavailable(true);
      },
    );
    return () => {
      active = false;
    };
  }, [core, visible, kind, intelEvents]);

  const loadKindData = useCallback(async () => {
    if (core.mode !== "ready") return;
    try {
      if (
        kind === "news_heatmap" ||
        kind === "news_velocity" ||
        kind === "news_matrix" ||
        kind === "news_map"
      ) {
        if (intelEvents.length === 0) {
          const res = await fetchIntelEvents(core, { limit: 80 });
          setWireEvents(res.events ?? []);
        }
      }
      if (kind === "news_matrix") {
        const pm = await fetchPerpsMatrix(core, 24);
        setPerpsMatrix(pm);
      }
      if (kind === "news_pulse") {
        const ps = await fetchIntelPulse(core, { hours: 24 });
        setPulse(ps);
      }
      if (kind === "news_map") {
        const [ms, pr] = await Promise.all([
          fetchIntelMap(core, { hours: 48 }),
          fetchPredictions(core, { venue: "polymarket", limit: 24 }),
        ]);
        setMapSummary(ms);
        setPredictions(pr.markets ?? []);
      }
      if (kind === "predictions") {
        const pr = await fetchPredictions(core, {
          venue: "polymarket",
          limit: 30,
        });
        setPredictions(pr.markets ?? []);
      }
      if (kind === "journal") {
        const res = await listDeskJournal(core, { limit: 60 });
        setJournalEntries(res.journal ?? []);
      }
      if (kind === "tasks") {
        const res = await listUniversalTasks(core, {
          goal: "trading",
          limit: 30,
        });
        setTasks(Array.isArray(res) ? res : []);
      }
    } catch {
      /* fail gracefully without noisy console errors */
    }
  }, [core, intelEvents.length, kind]);

  useEffect(() => {
    void loadKindData();
  }, [loadKindData]);

  const dedupedWire = useMemo(() => {
    const items = deduplicateHeadlines(wireEvents);
    if (!wireOnlySignal) return items.slice(0, 60);
    return items
      .filter((row) => {
        const ev = row.primary;
        return (
          ev.lane === "fast" ||
          (typeof ev.urgency === "number" && ev.urgency >= 0.7) ||
          (ev.importance ?? 0) >= 65
        );
      })
      .slice(0, 60);
  }, [wireEvents, wireOnlySignal]);

  const filteredJournal = useMemo(() => {
    if (journalFilter === "all") return journalEntries;
    return journalEntries.filter(
      (e) => classifyJournalEntryMode(e) === journalFilter,
    );
  }, [journalEntries, journalFilter]);

  const handleOpenTicker = useCallback(
    (sym: string, venueHint?: string) => {
      const clean = sym.trim();
      if (!clean) return;
      onSelectSymbol(venueHint || "hyperliquid", clean);
    },
    [onSelectSymbol],
  );

  if (kind === "calendar") {
    return (
      <div className="trd-bridge-pane" data-testid="trade-bridge-pane-calendar">
        <NewsCalendarView
          core={core}
          t={t}
          compact
          onCreateMacroBlackout={(ev) => {
            if (onCreateMacroBlackout) {
              onCreateMacroBlackout(ev);
            } else {
              try {
                saveTaskDraft({
                  name: `${ev?.shortLabel || "Macro"} Auto-Guard`,
                  goalDomain: "trading",
                  goalObjective: `Protect open risk around ${ev?.title || "high-impact macro event"} (${ev?.impact || "high"} impact macro catalyst)`,
                  scheduleKind: "interval",
                  intervalSec: 300,
                  macroBlackoutMin: 15,
                  macroGuard: {
                    enabled: true,
                    preEventMin: 15,
                    postEventMin: 15,
                    impacts: [ev?.impact === "medium" ? "medium" : "high"],
                    action: "pause",
                  },
                });
              } catch {
                /* ignore storage quota */
              }
              navigate("tasks");
            }
          }}
          onOpenFullCalendar={() => navigate("news/calendar")}
        />
      </div>
    );
  }

  if (kind === "news_heatmap") {
    return (
      <div
        className="trd-bridge-pane is-flush"
        data-testid="trade-bridge-pane-news_heatmap"
      >
        <MarketSentimentTreemap
          t={t}
          instruments={hlInstruments}
          events={wireEvents}
          onQuickTrade={(opts) =>
            handleOpenTicker(opts.symbol, opts.venue || "hyperliquid")
          }
          onSelectTicker={(sym, v) => handleOpenTicker(sym, v)}
        />
      </div>
    );
  }

  if (kind === "news_velocity") {
    return (
      <div
        className="trd-bridge-pane is-flush"
        data-testid="trade-bridge-pane-news_velocity"
      >
        <NarrativeVelocityScatter
          t={t}
          instruments={hlInstruments}
          events={wireEvents}
          viewMode="bars"
          hideHeader
          onQuickTrade={(opts) =>
            handleOpenTicker(opts.symbol, opts.venue || "hyperliquid")
          }
        />
      </div>
    );
  }

  if (kind === "news_matrix") {
    return (
      <div
        className="trd-bridge-pane"
        data-testid="trade-bridge-pane-news_matrix"
      >
        <AssetCatalystMatrix
          t={t}
          instruments={hlInstruments}
          perpsMatrix={perpsMatrix}
          events={wireEvents}
          onOpenTickerChart={(sym) => handleOpenTicker(sym)}
          onQuickTrade={(opts) =>
            handleOpenTicker(opts.symbol, opts.venue || "hyperliquid")
          }
        />
      </div>
    );
  }

  if (kind === "news_pulse") {
    const s4 = pulse?.sentiment4D;
    const regimeScore = s4 ? Math.round((s4.toneScore + 1) * 50) : 50;
    const topCats = pulse?.catalystHeatmap ?? [];
    return (
      <div
        className="trd-bridge-pane trd-bridge-stack"
        data-testid="trade-bridge-pane-news_pulse"
      >
        <NewsRegimeGauge
          score={regimeScore}
          t={t}
          alignmentLabel={s4?.alignment}
        />
        <div className="trd-bridge-kpis f-mono">
          <span>
            <small className="subtle">{t("Headlines")}</small>
            <strong>{pulse?.storyCount ?? wireEvents.length}</strong>
          </span>
          <span>
            <small className="subtle">{t("Sentiment")}</small>
            <strong>
              {typeof s4?.toneScore === "number"
                ? `${s4.toneScore >= 0 ? "+" : ""}${Math.round(s4.toneScore * 100)}`
                : "0"}
            </strong>
          </span>
          <span>
            <small className="subtle">{t("Velocity")}</small>
            <strong>
              {typeof s4?.velocityZScore === "number"
                ? `${s4.velocityZScore.toFixed(1)}σ`
                : "0.0σ"}
            </strong>
          </span>
        </div>
        {topCats.length > 0 && (
          <div className="trd-bridge-list">
            {topCats.slice(0, 6).map((cat) => (
              <div key={cat.catalyst} className="trd-bridge-row">
                <span>{formatCatalystLabel(cat.catalyst)}</span>
                <span className="f-mono subtle">{cat.count}</span>
              </div>
            ))}
          </div>
        )}
        <button
          type="button"
          className="trade-mini-btn"
          onClick={() => navigate("news")}
        >
          <span>{t("Open in News")}</span>
          <ExternalLink size={11} aria-hidden="true" />
        </button>
      </div>
    );
  }

  if (kind === "news_map") {
    return (
      <div
        className="trd-bridge-pane is-flush"
        data-testid="trade-bridge-pane-news_map"
      >
        <NewsSituationMap
          t={t}
          compact
          mapSummary={mapSummary}
          events={wireEvents}
          predictions={predictions}
          onOpenTickerChart={(sym) => handleOpenTicker(sym)}
          onTradeMarket={(mkt) => {
            setTradeInitialSide("YES");
            setTradeMarket(mkt);
          }}
          onAskAgent={(ev) => {
            setNewsFocusEvent(ev.id);
            navigate("news");
          }}
          onCreateAlertFromEvent={() => navigate("tasks")}
          onSelectWireEvent={(evId) => {
            setNewsFocusEvent(evId);
            navigate("news");
          }}
        />
        {tradeMarket && (
          <Suspense fallback={null}>
            <PolymarketTradeModal
              market={tradeMarket}
              initialOutcome={tradeInitialSide}
              onClose={() => setTradeMarket(null)}
            />
          </Suspense>
        )}
      </div>
    );
  }

  if (kind === "predictions") {
    return (
      <div
        className="trd-bridge-pane trd-bridge-stack"
        data-testid="trade-bridge-pane-predictions"
      >
        <div className="trd-bridge-bar">
          <span className="subtle f-mono">
            {predictions.length} {t("Markets")}
          </span>
          <button
            type="button"
            className="trade-mini-btn"
            onClick={() => navigate("news/predictions")}
          >
            {t("Open in News")}
          </button>
        </div>
        <div className="trd-bridge-list">
          {predictions.slice(0, 14).map((mkt) => {
            const yesPct = Math.max(
              0,
              Math.min(100, Math.round(mkt.yesProb * 100)),
            );
            return (
              <div key={mkt.id} className="trd-bridge-pred-row">
                <div className="trd-bridge-pred-title" title={mkt.question}>
                  {mkt.question}
                </div>
                <div className="trd-bridge-pred-meta">
                  <span className="subtle f-mono">
                    {formatCompactUSD(mkt.volume24h ?? 0)}
                  </span>
                  <div className="trd-bridge-pred-btns">
                    <button
                      type="button"
                      className="trd-bridge-odds-btn is-yes f-mono"
                      onClick={() => {
                        setTradeInitialSide("YES");
                        setTradeMarket(mkt);
                      }}
                    >
                      YES {formatProbPct(mkt.yesProb)}
                    </button>
                    <button
                      type="button"
                      className="trd-bridge-odds-btn is-no f-mono"
                      onClick={() => {
                        setTradeInitialSide("NO");
                        setTradeMarket(mkt);
                      }}
                    >
                      NO {100 - yesPct}¢
                    </button>
                  </div>
                </div>
              </div>
            );
          })}
          {predictions.length === 0 && (
            <p className="subtle trd-rpanel-msg">{t("None")}</p>
          )}
        </div>
        {tradeMarket && (
          <Suspense fallback={null}>
            <PolymarketTradeModal
              market={tradeMarket}
              initialOutcome={tradeInitialSide}
              onClose={() => setTradeMarket(null)}
            />
          </Suspense>
        )}
      </div>
    );
  }

  if (kind === "journal") {
    return (
      <div
        className="trd-bridge-pane trd-bridge-stack"
        data-testid="trade-bridge-pane-journal"
      >
        <div className="trd-bridge-bar">
          <div className="trd-bridge-seg" role="group" aria-label={t("Filter")}>
            {(Object.keys(journalModes) as JournalScopeMode[]).map((f) => (
              <button
                key={f}
                type="button"
                className={journalFilter === f ? "is-active" : ""}
                onClick={() => setJournalFilter(f)}
              >
                {t(journalModes[f])}
              </button>
            ))}
          </div>
          <div className="trd-bridge-bar-right">
            <button
              type="button"
              className="icon-button"
              aria-label={t("Refresh")}
              onClick={() => void loadKindData()}
            >
              <RefreshCw size={12} aria-hidden="true" />
            </button>
            <button
              type="button"
              className="trade-mini-btn"
              onClick={() => navigate("journal")}
            >
              {t("Journal")}
            </button>
          </div>
        </div>
        <div className="trd-bridge-list">
          {filteredJournal.slice(0, 20).map((entry) => {
            const pnl = entry.pnlUsd ?? 0;
            return (
              <button
                key={entry.id}
                type="button"
                className="trd-bridge-row is-clickable"
                onClick={() => {
                  if (onReplayJournalEntry) {
                    onReplayJournalEntry(entry);
                  } else {
                    handleOpenTicker(entry.symbol, entry.venue);
                  }
                }}
              >
                <span className="trd-bridge-row-main">
                  <strong className="f-mono">{entry.symbol}</strong>
                  <span
                    className={`trd-bridge-tag ${entry.side === "short" || entry.side === "sell" ? "is-bear" : "is-bull"}`}
                  >
                    {entry.side.toUpperCase()}
                  </span>
                  <span className="trd-bridge-tag">
                    {t(journalModes[classifyJournalEntryMode(entry)])}
                  </span>
                </span>
                <span className={`f-mono ${pnl >= 0 ? "wt-pos" : "wt-neg"}`}>
                  {pnl >= 0 ? "+" : "-"}${Math.abs(pnl).toFixed(2)}
                </span>
              </button>
            );
          })}
          {filteredJournal.length === 0 && (
            <p className="subtle trd-rpanel-msg">{t("None")}</p>
          )}
        </div>
      </div>
    );
  }

  if (kind === "tasks") {
    return (
      <div
        className="trd-bridge-pane trd-bridge-stack"
        data-testid="trade-bridge-pane-tasks"
      >
        <div className="trd-bridge-bar">
          <span className="subtle f-mono">
            {tasks.filter((tk) => tk.status === "active").length}/{tasks.length}{" "}
            {t("Active")}
          </span>
          <div className="trd-bridge-bar-right">
            <button
              type="button"
              className="icon-button"
              aria-label={t("Refresh")}
              onClick={() => void loadKindData()}
            >
              <RefreshCw size={12} aria-hidden="true" />
            </button>
            <button
              type="button"
              className="trade-mini-btn"
              onClick={() => navigate("tasks")}
            >
              {t("Tasks")}
            </button>
          </div>
        </div>
        <div className="trd-bridge-list">
          {tasks.slice(0, 16).map((tk) => {
            if (isHubDraft(tk))
              return (
                <button
                  key={tk.id}
                  className="trd-bridge-row"
                  onClick={() => navigate("tasks")}
                >
                  {tk.name} · {t("Review in Tasks")}
                </button>
              );
            const isActive = tk.status === "active";
            const busy = taskBusyId === tk.id;
            return (
              <div key={tk.id} className="trd-bridge-row">
                <div className="trd-bridge-row-col">
                  <strong>{tk.name}</strong>
                  <small className="subtle f-mono">
                    {tk.status} · {tk.scheduleKind ?? "event"}
                  </small>
                </div>
                <div className="trd-bridge-bar-right">
                  <button
                    type="button"
                    className="icon-button"
                    disabled={busy}
                    title={t("Run now")}
                    aria-label={t("Run now")}
                    onClick={async () => {
                      setTaskBusyId(tk.id);
                      try {
                        await runUniversalTaskNow(core, tk.id);
                        await loadKindData();
                      } finally {
                        setTaskBusyId("");
                      }
                    }}
                  >
                    <Zap size={12} aria-hidden="true" />
                  </button>
                  <button
                    type="button"
                    className="icon-button"
                    disabled={busy}
                    title={isActive ? t("Pause") : t("Resume")}
                    aria-label={isActive ? t("Pause") : t("Resume")}
                    onClick={async () => {
                      setTaskBusyId(tk.id);
                      try {
                        if (isActive) {
                          await pauseUniversalTask(core, tk.id);
                        } else {
                          await activateUniversalTask(core, tk.id);
                        }
                        await loadKindData();
                      } finally {
                        setTaskBusyId("");
                      }
                    }}
                  >
                    {isActive ? (
                      <Pause size={12} aria-hidden="true" />
                    ) : (
                      <Play size={12} aria-hidden="true" />
                    )}
                  </button>
                </div>
              </div>
            );
          })}
          {tasks.length === 0 && (
            <p className="subtle trd-rpanel-msg">
              {t("No trading tasks yet")} ·{" "}
              <button
                type="button"
                className="trade-mini-btn"
                onClick={() => navigate("tasks")}
              >
                {t("Tasks")}
              </button>
            </p>
          )}
        </div>
      </div>
    );
  }

  // Default: kind === "news_wire"
  return (
    <div
      className="trd-bridge-pane is-flush"
      ref={wireRef}
      data-testid="trade-bridge-pane-news_wire"
    >
      <div className="trd-bridge-bar is-padded">
        <div className="trd-bridge-seg" role="group" aria-label={t("Filter")}>
          <button
            type="button"
            className={!wireOnlySignal ? "is-active" : ""}
            onClick={() => setWireOnlySignal(false)}
          >
            {t("All")}
          </button>
          <button
            type="button"
            className={wireOnlySignal ? "is-active" : ""}
            onClick={() => setWireOnlySignal(true)}
          >
            {t("Signal")}
          </button>
        </div>
        <button
          type="button"
          className="trade-mini-btn"
          onClick={() => navigate("news")}
        >
          {t("Open in News")}
        </button>
      </div>
      <div className="trd-bridge-wire-list">
        {dedupedWire.map(({ primary: ev, corroborating }) => {
          const sent = (ev.sentiment ?? "").toLowerCase();
          const barCls =
            sent === "bullish"
              ? "is-sent-bull"
              : sent === "bearish"
                ? "is-sent-bear"
                : "is-sent-neutral";
          const tickers = (ev.tickers ?? []).slice(0, 3);
          return (
            <div key={ev.id} className="trd-bridge-wire-item">
              <button
                type="button"
                className="trd-bridge-wire-title"
                onClick={() => {
                  setNewsFocusEvent(ev.id);
                  navigate("news");
                }}
              >
                {cleanWireHeadline(ev.title)}
              </button>
              <div className="trd-bridge-wire-meta">
                <span className="trd-bridge-wire-meta-left subtle">
                  <span
                    className={`nws-wire-sent-bar ${barCls}`}
                    aria-hidden="true"
                  />
                  <span>
                    {ev.sourceName} · {formatRelativeTime(ev.publishedAt)}
                    {corroborating.length > 0
                      ? ` · +${corroborating.length}`
                      : ""}
                  </span>
                </span>
                <span className="trd-bridge-wire-tickers">
                  {tickers.map((sym) => (
                    <button
                      key={sym}
                      type="button"
                      className={`trd-bridge-ticker-btn f-mono ${sym.toUpperCase() === activeSymbol.toUpperCase() ? "is-current" : ""}`}
                      onClick={() => handleOpenTicker(sym)}
                    >
                      {sym}
                    </button>
                  ))}
                </span>
              </div>
            </div>
          );
        })}
        {dedupedWire.length === 0 && (
          <p className="subtle trd-rpanel-msg">
            {unavailable ? t("News unavailable") : t("No recent headlines")}
          </p>
        )}
      </div>
    </div>
  );
}

// Keep unused imports clean for future extensions
void formatCompactVolume;
void Square;
