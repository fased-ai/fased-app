import { useTradeIntel } from "./useTradeIntel";

import { lazy, Suspense, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { useWorkspace } from "../../workspace";
import { ExternalLink } from "../../icons";
import {
  formatCatalystLabel,
  formatCompactUSD,
  formatProbPct,
  setNewsFocusEvent,
  type PredictionMarket,
} from "../../news";

import { handoffTaskDraftToTasks } from "../../tasks";
import { MarketSentimentTreemap } from "../news/MarketSentimentTreemap";
import { NarrativeVelocityScatter } from "../news/NarrativeVelocityScatter";
import { AssetCatalystMatrix } from "../news/AssetCatalystMatrix";
import { NewsRegimeGauge } from "../news/NewsRegimeGauge";
import { NewsCalendarView } from "../news/NewsCalendarView";
import { NewsSituationMap } from "../news/NewsSituationMap";
import type { TradeNewsBridgePaneProps } from "./TradeNewsBridgePane";
type OpenTicker = { onTicker: (symbol: string, venue?: string) => void };
const PolymarketTradeModal = lazy(() =>
  import("../news/PolymarketTradeModal").then((m) => ({
    default: m.PolymarketTradeModal,
  })),
);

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
  const [tradeMarket, setTradeMarket] = useState<PredictionMarket | null>(null);
  const [tradeInitialSide, setTradeInitialSide] = useState<"YES" | "NO">("YES");

  const { paneRef, wireEvents, perpsMatrix, pulse, mapSummary, predictions } =
    useTradeIntel(kind, intelEvents);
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
              handoffTaskDraftToTasks(
                {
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
                },
                () => navigate("tasks"),
              );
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
        ref={paneRef}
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
        ref={paneRef}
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
        ref={paneRef}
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
        ref={paneRef}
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
        ref={paneRef}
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
        ref={paneRef}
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
