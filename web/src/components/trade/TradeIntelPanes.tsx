import { readWire } from "../terminal/pane-registry";

import { lazy, Suspense, useEffect, useMemo, useState, useRef } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { useWorkspace } from "../../workspace";
import { ExternalLink } from "../../icons";
import { fetchPerpsMatrix, type PerpsMatrixSnapshot } from "../../market-data";
import {
  cleanWireHeadline,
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

import { saveTaskDraft } from "../../tasks";
import { MarketSentimentTreemap } from "../news/MarketSentimentTreemap";
import { NarrativeVelocityScatter } from "../news/NarrativeVelocityScatter";
import { AssetCatalystMatrix } from "../news/AssetCatalystMatrix";
import { NewsRegimeGauge } from "../news/NewsRegimeGauge";
import { NewsCalendarView } from "../news/NewsCalendarView";
import { NewsSituationMap } from "../news/NewsSituationMap";
import { deduplicateHeadlines } from "../news/NewsHeadlineDedupe";
import { useMarketPaneVisible } from "../../stream-store";
import type { TradeNewsBridgePaneProps } from "./TradeNewsBridgePane";
type OpenTicker = { onTicker: (symbol: string, venue?: string) => void };
const PolymarketTradeModal = lazy(() =>
  import("../news/PolymarketTradeModal").then((m) => ({
    default: m.PolymarketTradeModal,
  })),
);

export function TradeWirePane({
  intelEvents,
  activeSymbol,
  onTicker: handleOpenTicker,
}: Pick<TradeNewsBridgePaneProps, "intelEvents" | "activeSymbol"> &
  OpenTicker) {
  const core = useCore();
  const { t } = useUI();
  const { navigate } = useWorkspace();
  const wireRef = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(false);
  const [unavailable, setUnavailable] = useState(false);
  const [wireEvents, setWireEvents] = useState<IntelEvent[]>(intelEvents);
  const [wireOnlySignal, setWireOnlySignal] = useState(false);
  useEffect(() => {
    const el = wireRef.current;
    if (!el) return;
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
  }, []);

  useEffect(() => {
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
  }, [core, visible, intelEvents]);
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
export function TradeIntelPane({
  kind,
  hlInstruments,
  intelEvents,
  onTicker: handleOpenTicker,
  onCreateMacroBlackout,
}: Pick<
  TradeNewsBridgePaneProps,
  "kind" | "hlInstruments" | "intelEvents" | "onCreateMacroBlackout"
> &
  OpenTicker) {
  const core = useCore();
  const { t } = useUI();
  const { navigate } = useWorkspace();
  const [perpsMatrix, setPerpsMatrix] = useState<PerpsMatrixSnapshot | null>(
    null,
  );
  const [pulse, setPulse] = useState<PulseSnapshot | null>(null);
  const [mapSummary, setMapSummary] = useState<IntelMapSummary | null>(null);
  const [predictions, setPredictions] = useState<PredictionMarket[]>([]);
  const [tradeMarket, setTradeMarket] = useState<PredictionMarket | null>(null);
  const [tradeInitialSide, setTradeInitialSide] = useState<"YES" | "NO">("YES");

  const visible = useMarketPaneVisible();
  const [fallback, setFallback] = useState<IntelEvent[]>([]);
  const wireEvents = intelEvents.length ? intelEvents : fallback;
  const needsWire =
    !intelEvents.length &&
    ["news_heatmap", "news_velocity", "news_matrix", "news_map"].includes(kind);
  useEffect(() => {
    if (!visible || core.mode !== "ready" || !needsWire) return;
    let active = true;
    void readWire(core)
      .then((res) => {
        if (active) setFallback(res.events ?? []);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [core, visible, needsWire]);
  useEffect(() => {
    if (!visible || core.mode !== "ready") return;
    const ctrl = new AbortController();
    const { signal } = ctrl;
    async function load() {
      if (kind === "news_matrix") {
        const matrix = await fetchPerpsMatrix(core, 24, signal);
        if (!signal.aborted) setPerpsMatrix(matrix);
      } else if (kind === "news_pulse") {
        const result = await fetchIntelPulse(core, { hours: 24 });
        if (!signal.aborted) setPulse(result);
      } else if (kind === "news_map" || kind === "predictions") {
        const [ms, pr] = await Promise.all([
          kind === "news_map" ? fetchIntelMap(core, { hours: 48 }) : null,
          fetchPredictions(core, {
            venue: "polymarket",
            limit: kind === "news_map" ? 24 : 30,
          }),
        ]);
        if (!signal.aborted) {
          setMapSummary(ms);
          setPredictions(pr.markets ?? []);
        }
      }
    }
    void load().catch(() => {});
    return () => ctrl.abort();
  }, [core, visible, kind]);
  function quickTrade(opts: { symbol: string; venue?: string }) {
    handleOpenTicker(opts.symbol, opts.venue);
  }
  const modal = tradeMarket && (
    <Suspense fallback={null}>
      <PolymarketTradeModal
        market={tradeMarket}
        initialOutcome={tradeInitialSide}
        onClose={() => setTradeMarket(null)}
      />
    </Suspense>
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
          onQuickTrade={quickTrade}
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
          onQuickTrade={quickTrade}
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
          onQuickTrade={quickTrade}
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
        {modal}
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
        {modal}
      </div>
    );
  }

  return null;
}
