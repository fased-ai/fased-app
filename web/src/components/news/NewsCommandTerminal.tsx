import { ResearchPane } from "./NewsResearchPane";
import { NewsPaneControls } from "./NewsPaneControls";
import { BreadthPane, PredictionsPane, PulsePane } from "./NewsSignalPanes";
import { resolveActivePaneTab } from "./news-desk-templates";

import { lazy, Suspense, useMemo, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { type AgentV2CoreClient } from "../../agents-v2";

import { type Instrument, type MarketRequestClient } from "../../market-data";
import {
  eventMatchesTopic,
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
import { MarketSentimentTreemap } from "./MarketSentimentTreemap";
import { NarrativeVelocityScatter } from "./NarrativeVelocityScatter";
import { NewsTerminalGrid } from "./NewsTerminalGrid";
import { NewsCalendarView } from "./NewsCalendarView";
import {
  isNewsTradeBridgeKind,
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

import type {
  PredictionVenueFilter,
  SentimentPulseSummary,
} from "./NewsReaderPane";
import { NewsSituationMap } from "./NewsSituationMap";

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
    viewFor,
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
    perpsMatrix,
    handleTradeAsset,
    tradeBridgeSymReq,
  } = markets;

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

  function showMap(pane: NewsPaneInstance) {
    const topic = resolveEffectiveTopic(activeDesk.topic, pane);
    return (
      pane.kind === "map" ||
      (pane.kind === "heatmap" &&
        !hasDedicatedMapPane &&
        pane.scopeMode === "desk" &&
        (topic === "geo" || topic === "commodities"))
    );
  }
  function quickTrade(
    opts: Parameters<NonNullable<NewsCommandTerminalProps["onQuickTrade"]>>[0],
  ) {
    handleTradeAsset(
      opts.symbol,
      opts.venue,
      opts.sentiment,
      opts.label,
      undefined,
      undefined,
      opts.markPrice,
      opts.change24hPct,
    );
  }
  function renderBentoPane(pane: NewsPaneInstance): ReactNode {
    const view = viewFor(pane);
    const {
      key,
      heatmapMode,
      velocityView,
      wireQualityMode,
      calCompactView,
      calCompactImpact,
      set,
    } = view;
    const isPrimary = firstInstanceByKind.get(pane.kind) === pane.instanceId;
    const effTopic = resolveEffectiveTopic(activeDesk.topic, pane);
    const paneEvents = computeEventsForPane(pane);
    const filterSymbols = filterSymbolsForTopic(
      watchlistItems,
      paneEvents,
      effTopic,
    );

    switch (showMap(pane) ? "map" : pane.kind) {
      case "heatmap":
        return (
          <MarketSentimentTreemap
            t={t}
            instruments={scopedInstruments}
            marketTape={pulseSnapshot?.marketTape}
            events={paneEvents}
            filterSymbols={filterSymbols}
            colorMode={heatmapMode}
            onColorModeChange={set("heatmapMode")}
            hideHeader
            onQuickTrade={quickTrade}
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
            onQuickTrade={quickTrade}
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
            onQuickTrade={quickTrade}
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
            key={key}
            {...reader}
            rawPaneEvents={paneEvents}
            pane={pane}
            isPrimary={isPrimary}
            hasStoryPane={hasStoryPane}
            wireQualityMode={wireQualityMode}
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
        return (
          <PredictionsPane
            t={t}
            pane={pane}
            topic={activeDesk.topic}
            isPrimary={isPrimary}
            predictions={predictions}
            onTradeMarket={onTradeMarket}
          />
        );
      case "pulse":
        return (
          <PulsePane
            t={t}
            pane={pane}
            topic={activeDesk.topic}
            isPrimary={isPrimary}
            pulseSnapshot={pulseSnapshot}
            paneEvents={paneEvents}
            sentimentPulse={sentimentPulse}
          />
        );
      case "breadth":
        return <BreadthPane t={t} pulseSnapshot={pulseSnapshot} />;
      case "calendar":
        return (
          <NewsCalendarView
            core={core}
            t={t}
            compact
            hideCompactToolbar
            viewModeOverride={calCompactView}
            onViewModeChange={set("calCompactView")}
            impactOverride={calCompactImpact}
            onImpactChange={set("calCompactImpact")}
            calendarOverride={calendar}
            onCreateMacroBlackout={() => createMacroBlackoutTask()}
            onOpenFullCalendar={onOpenFullCalendar}
          />
        );

      case "screener":
      case "seasonality":
      case "defi":
      case "workflows":
        return (
          <ResearchPane
            key={key}
            kind={pane.kind}
            t={t}
            core={core}
            onNavigateTasks={onNavigateTasks}
            onOpenTickerChart={onOpenTickerChart}
            markets={markets}
            view={view}
          />
        );
      case "study":
        return <NewsEventStudyPanel core={core} t={t} />;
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
  const terminalGridNode = (
    <NewsTerminalGrid
      t={t}
      desk={activeDesk}
      watchlistSections={wlSections}
      renderPaneBody={renderBentoPane}
      renderPaneControls={(pane) =>
        showMap(pane) ? null : (
          <NewsPaneControls
            t={t}
            pane={pane}
            view={viewFor(pane)}
            isPrimary={firstInstanceByKind.get(pane.kind) === pane.instanceId}
            onOpenFullWire={onOpenFullWire}
            onOpenFullCalendar={onOpenFullCalendar}
          />
        )
      }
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
            displayActive={Array.from(firstInstanceByKind.keys()).some(
              isNewsTradeBridgeKind,
            )}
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
