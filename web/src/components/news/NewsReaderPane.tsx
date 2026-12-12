import { useState } from "react";
import { safeHttpsHref } from "../../agents-v2";
import {
  AlignJustify,
  CandlestickChart,
  ExternalLink,
  GitFork,
  Globe2,
  MessageSquare,
  ShieldCheck,
  Sparkles,
  Zap,
} from "../../icons";
import type { MarketRequestClient } from "../../market-data";
import {
  displayEventSummary,
  displayEventTitle,
  formatCatalystLabel,
  formatCompactUSD,
  formatMarketEndDate,
  formatProbPct,
  formatRelativeTime,
  formatSignedDeltaPct,
  newsPriorityLabel,
  type FourDSentiment,
  type IntelEvent,
  type MatchedPredictionMarket,
  type NewsAnalysis,
  type PredictionArbitrage,
  type PredictionList,
  type PredictionMarket,
  type TapeTickerPulse,
} from "../../news";
import { NewsReactionSparkline } from "./NewsReactionSparkline";
import {
  AssetBadge,
  NewsCategoryIcon,
  SourceMonogramBadge,
} from "./NewsVisualAtoms";
import { StoryImpactGraph } from "./StoryImpactGraph";

export type PredictionVenueFilter = "" | "polymarket";

export interface SentimentPulseSummary {
  bullish: number;
  neutral: number;
  bearish: number;
  bullPct: number;
  neutPct: number;
  bearPct: number;
}

export interface NewsReaderPaneProps {
  t: (key: string) => string;
  core?: MarketRequestClient;
  selectedEvent: IntelEvent | null;
  selectedAnalysis?: NewsAnalysis | null;
  analyzingStory?: boolean;
  translatingEvent?: boolean;
  translateTargetLang?: string;
  matchedMarkets?: MatchedPredictionMarket[];
  matchingMarkets?: boolean;
  marketTape?: TapeTickerPulse[];
  sentimentPulse: SentimentPulseSummary;
  sentiment4D?: FourDSentiment | null;
  predictions: PredictionList | null;
  visibleMarkets: PredictionMarket[];
  predVenue: PredictionVenueFilter;
  sentimentText: (sentiment: string) => string;
  sentimentTone: (sentiment: string) => string;
  onSelectPredVenue: (venue: PredictionVenueFilter) => void;
  onOpenTickerChart: (symbol: string, sentiment?: string) => void;
  onAskAgent: (ev: IntelEvent) => void;
  onAnalyzeEvent: (ev: IntelEvent) => void;
  onTranslateEvent?: (ev: IntelEvent) => void;
  onCreateAlertFromEvent: (ev: IntelEvent) => void;
  onCreateTaskFromArbitrage: (arb: PredictionArbitrage) => void;
  onTradeMarket?: (
    market: PredictionMarket,
    initialOutcome?: "YES" | "NO",
  ) => void;
}

export function NewsReaderPane({
  t,
  core,
  selectedEvent,
  selectedAnalysis,
  analyzingStory,
  translatingEvent,
  translateTargetLang,
  matchedMarkets,
  matchingMarkets,
  marketTape,
  sentimentPulse,
  sentiment4D,
  predictions: _predictions,
  visibleMarkets,
  predVenue: _predVenue,
  sentimentText,
  sentimentTone,
  onSelectPredVenue: _onSelectPredVenue,
  onOpenTickerChart,
  onAskAgent,
  onAnalyzeEvent,
  onTranslateEvent,
  onCreateAlertFromEvent,
  onCreateTaskFromArbitrage: _onCreateTaskFromArbitrage,
  onTradeMarket,
}: NewsReaderPaneProps) {
  const [readerView, setReaderView] = useState<"summary" | "graph">("summary");
  const [showOriginalById, setShowOriginalById] = useState<
    Record<string, boolean>
  >({});
  const showOriginal = selectedEvent
    ? Boolean(showOriginalById[selectedEvent.id])
    : false;
  const hasTranslation = Boolean(
    selectedEvent?.translatedTitle &&
    selectedEvent.translatedTitle !== selectedEvent.title,
  );
  const shownTitle = selectedEvent
    ? displayEventTitle(selectedEvent, showOriginal)
    : "";
  const shownSummary = selectedEvent
    ? displayEventSummary(selectedEvent, showOriginal)
    : "";

  return (
    <aside className="nws-right" aria-label={t("Reader and markets")}>
      <article className="f-panel nws-reader" data-testid="intel-inspector">
        {selectedEvent ? (
          <>
            <div className="nws-reader-meta">
              <span
                className="nws-reader-source"
                title={selectedEvent.sourceName}
              >
                <NewsCategoryIcon
                  category={selectedEvent.category}
                  size={12}
                  t={t}
                />
                {selectedEvent.verified && (
                  <ShieldCheck size={12} aria-hidden="true" />
                )}
                <SourceMonogramBadge
                  sourceName={selectedEvent.sourceName}
                  verified={selectedEvent.verified}
                />
                <span className="nws-reader-src-name">
                  {selectedEvent.sourceName}
                </span>
                {selectedEvent.lane === "fast" && (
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
                {selectedEvent.publishedAt > 0 && (
                  <span className="nws-age f-mono">
                    {formatRelativeTime(selectedEvent.publishedAt)}
                  </span>
                )}
              </div>
            </div>

            <h2 className="nws-reader-title">{shownTitle}</h2>
            {hasTranslation && (
              <div
                className="nws-translate-bar"
                data-testid="news-translation-bar"
              >
                <span className="f-mono nws-pill-count">
                  {showOriginal
                    ? t("Original")
                    : `${t("Translated")} (${(selectedEvent.translatedLang || translateTargetLang || "").toUpperCase()})`}
                </span>
                <button
                  type="button"
                  className="nws-translate-toggle"
                  data-testid="news-translation-toggle"
                  onClick={() =>
                    setShowOriginalById((prev) => ({
                      ...prev,
                      [selectedEvent.id]: !showOriginal,
                    }))
                  }
                >
                  {showOriginal ? t("Show translated") : t("Show original")}
                </button>
              </div>
            )}

            <div className="nws-reader-badges">
              {newsPriorityLabel(selectedEvent.urgency) && (
                <span
                  className={`f-pill ${newsPriorityLabel(selectedEvent.urgency) === "High" ? "is-danger" : ""}`}
                >
                  {t(newsPriorityLabel(selectedEvent.urgency))}
                </span>
              )}
              {selectedEvent.catalyst &&
                selectedEvent.catalyst !== "general" && (
                  <span className="f-pill f-mono">
                    {formatCatalystLabel(selectedEvent.catalyst)}
                  </span>
                )}
              {selectedEvent.importance !== undefined &&
                selectedEvent.importance > 0 && (
                  <span className="f-pill f-mono">
                    {`Imp ${selectedEvent.importance}`}
                  </span>
                )}
              {selectedEvent.credibility !== undefined &&
                selectedEvent.credibility > 0 && (
                  <span className="f-pill f-mono">
                    {`Cred ${selectedEvent.credibility}`}
                  </span>
                )}
              {(selectedEvent.uniquePublishers ?? 0) >= 2 && (
                <span className="f-pill f-mono">
                  {`${selectedEvent.uniquePublishers} ${t("wires")}`}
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
            </div>

            {readerView === "graph" ? (
              <StoryImpactGraph
                t={t}
                event={selectedEvent}
                matchedMarkets={matchedMarkets}
                marketTape={marketTape}
                onOpenTickerChart={onOpenTickerChart}
                onTradeMarket={onTradeMarket}
                onCreateAlertFromEvent={onCreateAlertFromEvent}
              />
            ) : (
              <>
                {shownSummary && (
                  <p className="nws-reader-summary">{shownSummary}</p>
                )}

                {selectedAnalysis && (
                  <div
                    className="nws-analysis-box"
                    data-testid="intel-story-analysis"
                  >
                    <div className="nws-analysis-head f-mono">
                      <span>{`${t("Thesis")} · ${selectedAnalysis.action.toUpperCase()}`}</span>
                      <span>
                        {`Mat ${selectedAnalysis.materiality} · Surp ${selectedAnalysis.surprise} · ${selectedAnalysis.horizon}`}
                      </span>
                      <span className="nws-pill-count">
                        {selectedAnalysis.provider}
                      </span>
                    </div>
                    <p className="nws-analysis-body">
                      {selectedAnalysis.thesis}
                    </p>
                    {selectedAnalysis.invalidation && (
                      <p className="nws-analysis-inv">
                        {selectedAnalysis.invalidation}
                      </p>
                    )}
                  </div>
                )}

                {core && selectedEvent.tickers?.[0] && (
                  <NewsReactionSparkline
                    core={core}
                    symbol={selectedEvent.tickers[0]}
                    publishedAt={selectedEvent.publishedAt}
                    sentiment={selectedEvent.sentiment}
                    t={t}
                    onOpenTickerChart={onOpenTickerChart}
                  />
                )}
              </>
            )}

            {(selectedEvent.tickers?.length ?? 0) > 0 && (
              <div className="f-chip-group">
                {selectedEvent.tickers!.map((tk) => (
                  <button
                    key={tk}
                    type="button"
                    className="nws-ticker-chip f-mono"
                    onClick={() =>
                      onOpenTickerChart(tk, selectedEvent.sentiment)
                    }
                  >
                    <AssetBadge symbol={tk} size="xs" />
                    <span>{tk}</span>
                  </button>
                ))}
              </div>
            )}

            {(matchedMarkets?.length ?? 0) > 0 && (
              <div
                className="nws-related-markets"
                data-testid="reader-related-markets"
              >
                <div className="nws-related-head">
                  <span className="nws-related-label">
                    {t("Related Polymarket")}
                  </span>
                  {matchingMarkets && (
                    <span className="nws-age f-mono">{t("Loading…")}</span>
                  )}
                </div>
                {matchedMarkets!.slice(0, 2).map((mkt) => (
                  <div className="nws-related-row" key={mkt.id}>
                    <div className="nws-related-info">
                      <span className="nws-related-q">{mkt.question}</span>
                      <div className="nws-related-meta f-mono">
                        <span className="f-pill">
                          {`YES ${formatProbPct(mkt.yesProb)}`}
                        </span>
                        {(mkt.matchReasons ?? []).slice(0, 2).map((r) => (
                          <span key={r} className="nws-pill-count">
                            {r}
                          </span>
                        ))}
                      </div>
                    </div>
                    {onTradeMarket && (
                      <button
                        type="button"
                        className="wt-btn-soft nws-poly-trade-btn"
                        data-testid={`reader-trade-market-${mkt.id}`}
                        onClick={() => onTradeMarket(mkt)}
                      >
                        {t("Trade")}
                      </button>
                    )}
                  </div>
                ))}
              </div>
            )}

            <div className="nws-reader-actions is-compact-row">
              <button
                type="button"
                className="wt-btn-rose-sm"
                data-testid="story-ask-chat-btn"
                title={t("Ask in Chat")}
                onClick={() => onAskAgent(selectedEvent)}
              >
                <MessageSquare size={12} aria-hidden="true" />
                <span>{t("Chat")}</span>
              </button>
              {selectedEvent.tickers?.[0] && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  title={`${t("Trade")} ${selectedEvent.tickers[0]}`}
                  onClick={() =>
                    onOpenTickerChart(
                      selectedEvent.tickers![0],
                      selectedEvent.sentiment,
                    )
                  }
                >
                  <CandlestickChart size={12} aria-hidden="true" />
                  <span>{selectedEvent.tickers[0]}</span>
                </button>
              )}
              {selectedEvent.storyId && (
                <button
                  type="button"
                  className="f-icon-btn"
                  data-testid="news-analyze-story-btn"
                  title={t("Analyze")}
                  aria-label={t("Analyze")}
                  disabled={analyzingStory}
                  onClick={() => onAnalyzeEvent(selectedEvent)}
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
                  onClick={() => onTranslateEvent(selectedEvent)}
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
                onClick={() => onCreateAlertFromEvent(selectedEvent)}
              >
                <Zap size={12} aria-hidden="true" />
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

      <div className="f-panel nws-pulse" data-testid="news-sentiment-pulse">
        <div className="nws-markets-head">
          <h2 className="nws-card-heading">{t("Sentiment Pulse")}</h2>
          {sentiment4D && (
            <span
              className={`nws-sentiment-text ${sentiment4D.alignment === "aligned" ? "is-bull" : sentiment4D.alignment === "diverging" ? "is-bear" : "is-neutral"}`}
            >
              {sentiment4D.alignment === "aligned"
                ? t("Aligned")
                : sentiment4D.alignment === "diverging"
                  ? t("Diverging")
                  : t("Unverified")}
            </span>
          )}
        </div>
        <div className="nws-sentiment-bars">
          <div className="nws-sentiment-row">
            <span className="nws-sentiment-text is-bull">{t("Bullish")}</span>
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
            <span className="nws-sentiment-text is-bear">{t("Bearish")}</span>
            <div className="nws-prob-bar">
              <div
                className="nws-prob-fill is-bear"
                style={{ width: `${sentimentPulse.bearPct}%` }}
              />
            </div>
            <strong className="f-mono">{sentimentPulse.bearish}</strong>
          </div>
        </div>
        {sentiment4D && (
          <div className="nws-4d-mini f-mono">
            <span>
              {`${t("Wires")} ${sentiment4D.verifiedWireBullPct}% (${sentiment4D.verifiedWireCount})`}
            </span>
            <span>
              {`${t("Social")} ${sentiment4D.socialBullPct}% (${sentiment4D.socialCount})`}
            </span>
            <span>{`${sentiment4D.velocityZScore.toFixed(1)}σ`}</span>
          </div>
        )}
      </div>

      <div className="f-panel nws-markets">
        <div className="nws-markets-head">
          <h2 className="nws-card-heading">{t("Prediction Markets")}</h2>
          <span className="f-pill f-mono">Polymarket</span>
        </div>

        <div className="nws-markets-list" data-testid="intel-predictions-list">
          {visibleMarkets
            .filter((mkt) => mkt.venue.toLowerCase() === "polymarket")
            .map((mkt) => {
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
                      className="nws-prob-fill is-poly"
                      style={{
                        width: `${Math.max(4, Math.min(100, mkt.yesProb * 100))}%`,
                      }}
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
                    {end && <span className="f-mono nws-mkt-stat">{end}</span>}
                    {onTradeMarket && (
                      <button
                        type="button"
                        className="wt-btn-soft nws-poly-trade-btn"
                        onClick={() => onTradeMarket(mkt)}
                      >
                        {t("Trade")}
                      </button>
                    )}
                  </div>
                </article>
              );
            })}

          {visibleMarkets.filter(
            (mkt) => mkt.venue.toLowerCase() === "polymarket",
          ).length === 0 && (
            <p className="nws-empty-inline">
              {t("No active markets for this filter.")}
            </p>
          )}
        </div>
      </div>
    </aside>
  );
}
