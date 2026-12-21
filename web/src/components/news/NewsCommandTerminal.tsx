import { resolveActivePaneTab } from "./news-desk-templates";
import { formatPriceSmart } from "../../unified-markets";
import { lazy, Suspense, useMemo, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { type AgentV2CoreClient } from "../../agents-v2";
import { cleanDisplayTicker } from "../../unified-markets";
import {
  Activity,
  BarChart3,
  CandlestickChart,
  ExternalLink,
  LayoutGrid,
  List,
  Play,
  Zap,
} from "../../icons";
import { type Instrument, type MarketRequestClient } from "../../market-data";
import {
  eventMatchesTopic,
  formatCatalystLabel,
  formatCompactUSD,
  formatMarketEndDate,
  formatSignedDeltaPct,
  formatSignedPct,
  venueDisplayName,
  type IntelEvent,
  type IntelMapSummary,
  type MatchedPredictionMarket,
  type NewsAnalysis,
  type PredictionList,
  type PredictionMarket,
  type PulseSnapshot,
} from "../../news";
import { saveTaskDraft } from "../../tasks";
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
  addTabToPane,
  filterSymbolsForTopic,
  removePaneInstance,
  removePaneTab,
  resolveEffectiveTopic,
  selectPaneTab,
  updatePaneConfig,
  type NewsPaneInstance,
  type NewsPaneKind,
  type NewsTopicKey,
} from "./news-desk-templates";
import { NewsEventStudyPanel } from "./NewsEventStudyPanel";
import {
  deduplicateHeadlines,
  type DeduplicatedHeadline,
} from "./NewsHeadlineDedupe";
import { NewsRegimeGauge } from "./NewsRegimeGauge";
import type {
  PredictionVenueFilter,
  SentimentPulseSummary,
} from "./NewsReaderPane";
import { NewsSituationMap } from "./NewsSituationMap";
import { AssetBadge } from "./NewsVisualAtoms";
import type { NewsTradeBridgeKind } from "./NewsTradeBridgePane";

import { useNewsDesk } from "./useNewsDesk";
import { useNewsMarkets } from "./useNewsMarkets";
import { NewsStoryPane, NewsWirePane } from "./NewsWirePane";
import { NewsWatchlistPane } from "./NewsWatchlistPane";
const LazyNewsTradeBridgeProvider = lazy(() =>
  import("./NewsTradeBridgePane").then((m) => ({
    default: m.NewsTradeBridgeProvider,
  })),
);

const LazyNewsTradeBridgePane = lazy(() =>
  import("./NewsTradeBridgePane").then((m) => ({
    default: m.NewsTradeBridgePane,
  })),
);

export type TerminalLens =
  "all" | "markets" | "crypto" | "macro" | "commodities" | "geo";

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
  onNavigateTasks: () => void;
  onOpenFullWire: () => void;
  onOpenFullCalendar?: () => void;
  onFeedsActivated?: () => void;
  subbarActionsHost?: HTMLElement | null;
  onTopicChange?: (topic: NewsTopicKey) => void;
  onInstrumentsLoaded?: (instruments: Instrument[]) => void;
}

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
  onNavigateTasks,
  onOpenFullWire,
  onOpenFullCalendar,
  onFeedsActivated,
  subbarActionsHost,
  onTopicChange,
  onInstrumentsLoaded,
}: NewsCommandTerminalProps) {
  const desk = useNewsDesk({ core, t, onFeedsActivated, onTopicChange });
  const {
    activeDesk,
    updateActiveDesk,
    hasTradeBridgePane,
    lens,
    rightToolbarContent,
  } = desk;
  const markets = useNewsMarkets(
    { core, onInstrumentsLoaded, onQuickTrade, onOpenTickerChart },
    hasTradeBridgePane,
  );
  const {
    instruments,
    scopedInstruments,
    watchlistItems,
    wlSections,
    calendar,
    screener,
    perpsMatrix,
    seasonality,
    defiIntel,
    seasonSymbol,
    setSeasonSymbol,
    newsTasks,
    runningTaskId,
    handleRunTask,
    handleTradeAsset,
    tradeBridgeSymReq,
  } = markets;
  const [wireModes, setWireModes] = useState<Record<string, "all" | "signal">>(
    {},
  );
  const [heatmapMode, setHeatmapMode] = useState<TreemapColorMode>("price");
  const [velocityView, setVelocityView] = useState<"bars" | "plot">("bars");
  const [calCompactView, setCalCompactView] =
    useState<CalendarViewMode>("list");
  const [calCompactImpact, setCalCompactImpact] =
    useState<CalendarImpactFilter>("all");
  const [screenerTab, setScreenerTab] = useState<"screener" | "seasonality">(
    "screener",
  );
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

  function createMacroBlackoutTask() {
    try {
      const workflowGraph = buildStrategyWorkflowGraph(
        "wf-news-macro-blackout-sizer",
        { venue: "hyperliquid", symbol: "BTC" },
      );
      saveTaskDraft({
        name: "Macro Blackout Regime Sizer",
        goalDomain: "news",
        goalObjective:
          "Tighten stops and scale down exposure around high-impact CPI/FOMC macro releases",
        scheduleKind: "event",
        eventFilter: "world.urgent",
        macroBlackoutMin: 30,
        workflowGraph,
      });
    } catch {}
    onNavigateTasks();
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

  const reader = {
    core,
    t,
    activeEvent,
    selectedAnalysis,
    matchedMarkets,
    analyzingStory,
    translatingEvent,
    translateTargetLang,
    pulseSnapshot,
    onOpenTickerChart,
    onTradeMarket,
    onAskAgent,
    onAnalyzeEvent,
    onTranslateEvent,
    onCreateAlertFromEvent,
    handleTradeAsset,
    onSelectEventId,
    sentimentText,
  };
  const wireKey = (pane: NewsPaneInstance) =>
    JSON.stringify([activeDesk.id, pane.instanceId, pane.activeTabId]);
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

  // Track first instance of each pane kind so stable data-testids never duplicate on multi-instance desks.
  const firstInstanceByKind = useMemo(() => {
    const map = new Map<NewsPaneKind, string>();
    for (const tile of activeDesk.panes) {
      const p = resolveActivePaneTab(tile);
      if (!map.has(p.kind)) map.set(p.kind, p.instanceId);
    }
    return map;
  }, [activeDesk.panes]);

  const hasStoryPane = firstInstanceByKind.has("story");
  const hasDedicatedMapPane = firstInstanceByKind.has("map");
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
        return (
          <NewsWirePane
            key={wireKey(pane)}
            {...reader}
            rawPaneEvents={paneEvents}
            pane={pane}
            isPrimary={isPrimary}
            hasStoryPane={hasStoryPane}
            wireQualityMode={wireModes[wireKey(pane)] ?? "all"}
          />
        );
      case "story":
        return <NewsStoryPane {...reader} />;
      case "watchlist":
        return (
          <NewsWatchlistPane
            pane={pane}
            isPrimary={isPrimary}
            t={t}
            onOpenTickerChart={onOpenTickerChart}
            desk={desk}
            markets={markets}
          />
        );
      case "predictions":
        return renderPredictionsPane(pane, isPrimary);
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
      case "trade_chart":
      case "trade_ticket":
      case "trade_positions":
      case "trade_orderbook":
      case "trade_tape":
      case "trade_alerts":
      case "trade_copilot":
        return (
          <Suspense
            fallback={<div className="nws-cmd-empty">{t("Loading")}</div>}
          >
            <LazyNewsTradeBridgePane
              kind={pane.kind as NewsTradeBridgeKind}
              instanceId={pane.instanceId}
            />
          </Suspense>
        );
      default:
        return null;
    }
  }

  function renderBentoPaneControls(pane: NewsPaneInstance): ReactNode {
    const isPrimary = firstInstanceByKind.get(pane.kind) === pane.instanceId;
    const effTopic = resolveEffectiveTopic(activeDesk.topic, pane);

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
      const id = wireKey(pane);
      const wireQualityMode = wireModes[id] ?? "all";
      const setWireQualityMode = (mode: "all" | "signal") =>
        setWireModes((prev) => ({ ...prev, [id]: mode }));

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

  const terminalGridNode = (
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
  );

  return (
    <div
      className="nws-cmd-root is-cockpit"
      data-testid="news-command-terminal"
    >
      {subbarActionsHost ? (
        createPortal(rightToolbarContent, subbarActionsHost)
      ) : (
        <div className="nws-cmd-lensbar">
          <div className="nws-cmd-lens-actions">{rightToolbarContent}</div>
        </div>
      )}

      {hasTradeBridgePane ? (
        <Suspense
          fallback={<div className="nws-cmd-empty">{t("Loading")}</div>}
        >
          <LazyNewsTradeBridgeProvider
            instruments={instruments}
            externalSymbolRequest={tradeBridgeSymReq}
            onOpenTickerChart={onOpenTickerChart}
          >
            {terminalGridNode}
          </LazyNewsTradeBridgeProvider>
        </Suspense>
      ) : (
        terminalGridNode
      )}
    </div>
  );
}
