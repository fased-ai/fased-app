import { useState, type ReactNode } from "react";
import { safeHttpsHref } from "../../agents-v2";
import { cleanDisplayTicker } from "../../unified-markets";
import {
  AlignJustify,
  CandlestickChart,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  GitFork,
  Globe2,
  MessageSquare,
  ShieldCheck,
  Sparkles,
  Zap,
} from "../../icons";
import {
  displayEventSummary,
  displayEventTitle,
  formatRelativeTime,
  type IntelEvent,
} from "../../news";
import { type NewsPaneInstance } from "./news-desk-templates";
import { deduplicateHeadlines } from "./NewsHeadlineDedupe";
import { NewsReactionSparkline } from "./NewsReactionSparkline";
import {
  AssetBadge,
  NewsCategoryIcon,
  SourceMonogramBadge,
} from "./NewsVisualAtoms";
import { StoryImpactGraph } from "./StoryImpactGraph";

import type { NewsCommandTerminalProps } from "./NewsCommandTerminal";
const CLICKBAIT_TITLE_RE =
  /\b(price\s+prediction|could\s+(?:rise|surge|soar|rally|jump|crash|plunge|hit\s+\$?\d)|might\s+(?:rise|hit|reach|soar)|here'?s\s+why|what\s+you\s+need\s+to\s+know|should\s+you\s+buy|is\s+it\s+too\s+late\s+to\s+buy|analyst\s+predicts)\b/i;

function isSignalHeadline(ev: IntelEvent): boolean {
  if (ev.isOpinion || ev.isHistorical) return false;
  if (CLICKBAIT_TITLE_RE.test(ev.title)) return false;
  if (
    (ev.importance ?? 0) >= 45 ||
    ev.urgency >= 0.45 ||
    (ev.uniquePublishers ?? 1) >= 2 ||
    ev.lane === "fast"
  ) {
    return true;
  }
  return Boolean(
    ev.catalyst && ev.catalyst !== "general" && ev.catalyst !== "rumor",
  );
}

import type { useNewsMarkets } from "./useNewsMarkets";
type ReaderProps = Pick<
  NewsCommandTerminalProps,
  | "core"
  | "t"
  | "selectedAnalysis"
  | "matchedMarkets"
  | "analyzingStory"
  | "translatingEvent"
  | "translateTargetLang"
  | "pulseSnapshot"
  | "onOpenTickerChart"
  | "onTradeMarket"
  | "onAskAgent"
  | "onAnalyzeEvent"
  | "onTranslateEvent"
  | "onCreateAlertFromEvent"
  | "onSelectEventId"
  | "sentimentText"
> & {
  activeEvent: IntelEvent | null;
  handleTradeAsset: ReturnType<typeof useNewsMarkets>["handleTradeAsset"];
};
export function NewsWirePane(
  props: ReaderProps & {
    rawPaneEvents: IntelEvent[];
    isPrimary: boolean;
    pane: NewsPaneInstance;
    hasStoryPane: boolean;
    wireQualityMode: "all" | "signal";
  },
) {
  const {
    core,
    t,
    activeEvent,
    selectedAnalysis,
    matchedMarkets,
    translateTargetLang,
    pulseSnapshot,
    onOpenTickerChart,
    onTradeMarket,
    onCreateAlertFromEvent,
    handleTradeAsset,
    onSelectEventId,
    sentimentText,
    rawPaneEvents,
    isPrimary,
    pane,
    hasStoryPane,
    wireQualityMode,
  } = props;

  const [showOriginalById, setShowOriginalById] = useState<
    Record<string, boolean>
  >({});
  const [readerView, setReaderView] = useState<"summary" | "graph">("summary");
  const [collapsedInlineId, setCollapsedInlineId] = useState("");
  const [userPickedWireId, setUserPickedWireId] = useState("");
  const [expandedClusterId, setExpandedClusterId] = useState("");
  function renderStoryBodyControls(
    ev: IntelEvent,
    ownsTestIds: boolean,
  ): ReactNode {
    const showOrig = Boolean(showOriginalById[ev.id]);
    const hasTr = Boolean(
      ev.translatedTitle && ev.translatedTitle !== ev.title,
    );
    const summaryText = displayEventSummary(ev, showOrig);
    const evAnalysis = activeEvent?.id === ev.id ? selectedAnalysis : undefined;
    const evMarkets = activeEvent?.id === ev.id ? matchedMarkets : [];

    return (
      <div className="nws-wire-inline-drawer">
        <div className="nws-wire-inline-head">
          <span className="nws-wire-inline-src f-mono" title={ev.sourceName}>
            {ev.sourceName}
          </span>
          <div className="nws-reader-meta-right">
            {hasTr && (
              <div
                className="nws-translate-bar is-inline"
                data-testid={ownsTestIds ? "news-translation-bar" : undefined}
              >
                <span className="f-mono nws-pill-count">
                  {showOrig
                    ? t("Original")
                    : `${t("Translated")} (${(ev.translatedLang || translateTargetLang || "").toUpperCase()})`}
                </span>
                <button
                  type="button"
                  className="nws-translate-toggle"
                  data-testid={
                    ownsTestIds ? "news-translation-toggle" : undefined
                  }
                  onClick={() =>
                    setShowOriginalById((prev) => ({
                      ...prev,
                      [ev.id]: !showOrig,
                    }))
                  }
                >
                  {showOrig ? t("Show translated") : t("Show original")}
                </button>
              </div>
            )}
            <div
              className="nws-reader-view-seg is-icon-seg"
              role="group"
              data-testid={ownsTestIds ? "reader-view-toggle" : undefined}
              aria-label={t("Impact Graph")}
            >
              <button
                type="button"
                data-testid={ownsTestIds ? "reader-view-summary" : undefined}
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
                data-testid={ownsTestIds ? "reader-view-graph" : undefined}
                title={t("Graph")}
                aria-label={t("Graph")}
                aria-pressed={readerView === "graph"}
                className={readerView === "graph" ? "is-active" : ""}
                onClick={() => setReaderView("graph")}
              >
                <GitFork size={11} aria-hidden="true" />
              </button>
            </div>
          </div>
        </div>

        {readerView === "graph" ? (
          <StoryImpactGraph
            t={t}
            event={ev}
            matchedMarkets={evMarkets}
            marketTape={pulseSnapshot?.marketTape}
            onOpenTickerChart={(sym, sent) =>
              handleTradeAsset(
                sym,
                undefined,
                sent,
                sym,
                ev.title,
                ev.publishedAt,
              )
            }
            onTradeMarket={onTradeMarket}
            onCreateAlertFromEvent={onCreateAlertFromEvent}
          />
        ) : (
          <>
            {summaryText && (
              <p className="nws-cmd-story-summary">{summaryText}</p>
            )}
            {evAnalysis && (
              <div
                className="nws-analysis-box"
                data-testid={ownsTestIds ? "intel-story-analysis" : undefined}
              >
                <div className="nws-analysis-head f-mono">
                  <span>{`${t("Thesis")} · ${evAnalysis.action.toUpperCase()}`}</span>
                  <span>{`Mat ${evAnalysis.materiality} · Surp ${evAnalysis.surprise}`}</span>
                </div>
                <p className="nws-analysis-body">{evAnalysis.thesis}</p>
              </div>
            )}
            {ev.tickers?.[0] && (
              <NewsReactionSparkline
                core={core}
                symbol={ev.tickers[0]}
                publishedAt={ev.publishedAt}
                sentiment={ev.sentiment}
                t={t}
                onOpenTickerChart={(sym, sent) => onOpenTickerChart(sym, sent)}
              />
            )}
          </>
        )}

        {evMarkets.length > 0 && (
          <div className="nws-cmd-story-poly">
            {evMarkets.slice(0, 1).map((mkt) => {
              const yesCents = Math.max(
                1,
                Math.min(99, Math.round(mkt.yesProb * 100)),
              );
              const noCents = 100 - yesCents;
              return (
                <div className="nws-related-row" key={mkt.id}>
                  <span className="nws-related-q">{mkt.question}</span>
                  <div className="nws-odds-pair">
                    <button
                      type="button"
                      className="nws-odds-btn is-yes f-mono"
                      title={t("Buy YES")}
                      onClick={() => onTradeMarket(mkt, "YES")}
                    >
                      {`YES ${yesCents}¢`}
                    </button>
                    <button
                      type="button"
                      className="nws-odds-btn is-no f-mono"
                      title={t("Buy NO")}
                      onClick={() => onTradeMarket(mkt, "NO")}
                    >
                      {`NO ${noCents}¢`}
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}

        <StoryActions reader={props} ev={ev} ownsTestIds={ownsTestIds} />
      </div>
    );
  }

  const paneEvents =
    wireQualityMode === "signal"
      ? rawPaneEvents.filter(isSignalHeadline)
      : rawPaneEvents;
  const deduped = deduplicateHeadlines(paneEvents, 160);
  const fallbackActiveId =
    activeEvent && deduped.some((d) => d.primary.id === activeEvent.id)
      ? activeEvent.id
      : (deduped[0]?.primary.id ?? "");

  return (
    <section className="f-panel nws-cmd-wire-card" aria-label={t("News Wire")}>
      <div
        className="nws-cmd-wire-list"
        data-testid={
          isPrimary ? "terminal-wire-list" : `terminal-wire-${pane.instanceId}`
        }
      >
        {deduped.length === 0 ? (
          <p className="nws-empty-inline">
            {t("No stories synced yet for this window.")}
          </p>
        ) : (
          deduped.map((item) => {
            const ev = item.primary;
            const isSelected = fallbackActiveId === ev.id;
            const isStoryOpen =
              !hasStoryPane && isSelected && collapsedInlineId !== ev.id;
            const isClusterExpanded = expandedClusterId === ev.id;
            const showOrig = Boolean(showOriginalById[ev.id]);
            const sentCls =
              ev.sentiment === "bullish"
                ? "is-sent-bull"
                : ev.sentiment === "bearish"
                  ? "is-sent-bear"
                  : "is-sent-neutral";
            return (
              <div
                key={ev.id}
                data-testid={
                  isStoryOpen && isPrimary ? "intel-inspector" : undefined
                }
                className={`nws-cmd-wire-row ${sentCls} ${isSelected ? "is-selected" : ""} ${isStoryOpen ? "is-expanded" : ""}`}
              >
                <button
                  type="button"
                  className="nws-cmd-wire-main"
                  aria-expanded={!hasStoryPane ? isStoryOpen : undefined}
                  onClick={() => {
                    if (
                      !hasStoryPane &&
                      isSelected &&
                      userPickedWireId === ev.id
                    ) {
                      setCollapsedInlineId((prev) =>
                        prev === ev.id ? "" : ev.id,
                      );
                    } else {
                      setCollapsedInlineId("");
                      setUserPickedWireId(ev.id);
                      onSelectEventId(ev.id);
                    }
                  }}
                >
                  <div className="nws-wire-title-line">
                    <span className="nws-card-title">
                      {displayEventTitle(ev, showOrig)}
                    </span>
                    {!hasStoryPane && (
                      <span
                        className="nws-wire-expand-chev"
                        title={
                          isStoryOpen ? t("Collapse story") : t("Expand story")
                        }
                        aria-hidden="true"
                      >
                        {isStoryOpen ? (
                          <ChevronDown size={11} />
                        ) : (
                          <ChevronRight size={11} />
                        )}
                      </span>
                    )}
                  </div>
                </button>
                <div className="nws-wire-subline">
                  <div className="nws-cmd-wire-meta f-mono">
                    <span
                      className={`nws-wire-sent-bar ${sentCls}`}
                      title={sentimentText(ev.sentiment)}
                      aria-hidden="true"
                    />
                    {ev.publishedAt > 0 && (
                      <span className="nws-wire-age">
                        {formatRelativeTime(ev.publishedAt)}
                      </span>
                    )}
                    <NewsCategoryIcon category={ev.category} size={10} t={t} />
                    {ev.lane === "fast" && (
                      <span
                        className="nws-fast-ico"
                        title={t("Fast lane")}
                        aria-hidden="true"
                      >
                        <Zap size={9} />
                      </span>
                    )}
                    <SourceMonogramBadge
                      sourceName={ev.sourceName}
                      verified={ev.verified}
                    />
                  </div>
                  {((ev.tickers?.length ?? 0) > 0 || item.totalSources > 1) && (
                    <div className="nws-cmd-wire-chips">
                      {(ev.tickers ?? []).slice(0, 2).map((tk) => {
                        const cleanTk = cleanDisplayTicker(tk);
                        return (
                          <button
                            key={tk}
                            type="button"
                            className="nws-ticker-chip f-mono"
                            title={`${t("Trade")} ${cleanTk}`}
                            onClick={() =>
                              handleTradeAsset(
                                tk,
                                undefined,
                                ev.sentiment,
                                cleanTk,
                                ev.title,
                                ev.publishedAt,
                              )
                            }
                          >
                            <AssetBadge symbol={tk} label={cleanTk} size="xs" />
                            <span>{cleanTk}</span>
                          </button>
                        );
                      })}
                      {item.totalSources > 1 && (
                        <button
                          type="button"
                          className="nws-cmd-cluster-pill f-mono"
                          title={`${item.totalSources} ${t("sources")}`}
                          onClick={() =>
                            setExpandedClusterId((prev) =>
                              prev === ev.id ? "" : ev.id,
                            )
                          }
                        >
                          {`+${item.totalSources - 1}`}
                        </button>
                      )}
                    </div>
                  )}
                </div>
                {isStoryOpen && renderStoryBodyControls(ev, isPrimary)}
                {isClusterExpanded && item.corroborating.length > 0 && (
                  <div className="nws-cmd-corrob-list">
                    {item.corroborating.slice(0, 4).map((c) => (
                      <button
                        key={c.id}
                        type="button"
                        className="nws-cmd-corrob-row"
                        onClick={() => {
                          setCollapsedInlineId("");
                          onSelectEventId(c.id);
                        }}
                      >
                        <SourceMonogramBadge
                          sourceName={c.sourceName}
                          verified={c.verified}
                        />
                        <span>{c.title}</span>
                      </button>
                    ))}
                  </div>
                )}
              </div>
            );
          })
        )}
      </div>
    </section>
  );
}

export function NewsStoryPane(props: ReaderProps) {
  const {
    core,
    t,
    activeEvent,
    selectedAnalysis,
    matchedMarkets,
    translateTargetLang,
    pulseSnapshot,
    onOpenTickerChart,
    onTradeMarket,
    onCreateAlertFromEvent,
    handleTradeAsset,
  } = props;

  const [showOriginalById, setShowOriginalById] = useState<
    Record<string, boolean>
  >({});
  const [readerView, setReaderView] = useState<"summary" | "graph">("summary");
  return (
    <article
      className="f-panel nws-cmd-story-card"
      data-testid="intel-inspector"
    >
      {activeEvent ? (
        <>
          <div className="nws-reader-meta">
            <span className="nws-reader-source" title={activeEvent.sourceName}>
              <NewsCategoryIcon
                category={activeEvent.category}
                size={12}
                t={t}
              />
              {activeEvent.verified && (
                <ShieldCheck size={12} aria-hidden="true" />
              )}
              <SourceMonogramBadge
                sourceName={activeEvent.sourceName}
                verified={activeEvent.verified}
              />
              {activeEvent.lane === "fast" && (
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
              {activeEvent.publishedAt > 0 && (
                <span className="nws-age f-mono">
                  {formatRelativeTime(activeEvent.publishedAt)}
                </span>
              )}
            </div>
          </div>

          {(() => {
            const showOrig = Boolean(showOriginalById[activeEvent.id]);
            const hasTr = Boolean(
              activeEvent.translatedTitle &&
              activeEvent.translatedTitle !== activeEvent.title,
            );
            return (
              <>
                <h2 className="nws-cmd-story-title">
                  {displayEventTitle(activeEvent, showOrig)}
                </h2>
                {hasTr && (
                  <div
                    className="nws-translate-bar"
                    data-testid="news-translation-bar"
                  >
                    <span className="f-mono nws-pill-count">
                      {showOrig
                        ? t("Original")
                        : `${t("Translated")} (${(activeEvent.translatedLang || translateTargetLang || "").toUpperCase()})`}
                    </span>
                    <button
                      type="button"
                      className="nws-translate-toggle"
                      data-testid="news-translation-toggle"
                      onClick={() =>
                        setShowOriginalById((prev) => ({
                          ...prev,
                          [activeEvent.id]: !showOrig,
                        }))
                      }
                    >
                      {showOrig ? t("Show translated") : t("Show original")}
                    </button>
                  </div>
                )}
              </>
            );
          })()}

          {readerView === "graph" ? (
            <StoryImpactGraph
              t={t}
              event={activeEvent}
              matchedMarkets={matchedMarkets}
              marketTape={pulseSnapshot?.marketTape}
              onOpenTickerChart={(sym, sent) =>
                handleTradeAsset(
                  sym,
                  undefined,
                  sent,
                  sym,
                  activeEvent.title,
                  activeEvent.publishedAt,
                )
              }
              onTradeMarket={onTradeMarket}
              onCreateAlertFromEvent={onCreateAlertFromEvent}
            />
          ) : (
            <>
              {displayEventSummary(
                activeEvent,
                Boolean(showOriginalById[activeEvent.id]),
              ) && (
                <p className="nws-cmd-story-summary">
                  {displayEventSummary(
                    activeEvent,
                    Boolean(showOriginalById[activeEvent.id]),
                  )}
                </p>
              )}
              {selectedAnalysis && (
                <div
                  className="nws-analysis-box"
                  data-testid="intel-story-analysis"
                >
                  <div className="nws-analysis-head f-mono">
                    <span>{`${t("Thesis")} · ${selectedAnalysis.action.toUpperCase()}`}</span>
                    <span>{`Mat ${selectedAnalysis.materiality} · Surp ${selectedAnalysis.surprise}`}</span>
                  </div>
                  <p className="nws-analysis-body">{selectedAnalysis.thesis}</p>
                </div>
              )}
              {activeEvent.tickers?.[0] && (
                <NewsReactionSparkline
                  core={core}
                  symbol={activeEvent.tickers[0]}
                  publishedAt={activeEvent.publishedAt}
                  sentiment={activeEvent.sentiment}
                  t={t}
                  onOpenTickerChart={(sym, sent) =>
                    onOpenTickerChart(sym, sent)
                  }
                />
              )}
            </>
          )}

          {matchedMarkets.length > 0 && (
            <div className="nws-cmd-story-poly">
              {matchedMarkets.slice(0, 1).map((mkt) => {
                const yesCents = Math.max(
                  1,
                  Math.min(99, Math.round(mkt.yesProb * 100)),
                );
                const noCents = 100 - yesCents;
                return (
                  <div className="nws-related-row" key={mkt.id}>
                    <span className="nws-related-q">{mkt.question}</span>
                    <div className="nws-odds-pair">
                      <button
                        type="button"
                        className="nws-odds-btn is-yes f-mono"
                        title={t("Buy YES")}
                        onClick={() => onTradeMarket(mkt, "YES")}
                      >
                        {`YES ${yesCents}¢`}
                      </button>
                      <button
                        type="button"
                        className="nws-odds-btn is-no f-mono"
                        title={t("Buy NO")}
                        onClick={() => onTradeMarket(mkt, "NO")}
                      >
                        {`NO ${noCents}¢`}
                      </button>
                    </div>
                  </div>
                );
              })}
            </div>
          )}

          <StoryActions reader={props} ev={activeEvent} ownsTestIds />
        </>
      ) : (
        <p className="nws-empty-inline">
          {t("Select a headline to inspect details.")}
        </p>
      )}
    </article>
  );
}

function StoryActions({
  reader,
  ev,
  ownsTestIds,
}: {
  reader: ReaderProps;
  ev: IntelEvent;
  ownsTestIds: boolean;
}) {
  const {
    t,
    onAskAgent,
    handleTradeAsset,
    analyzingStory,
    translatingEvent,
    onAnalyzeEvent,
    onTranslateEvent,
    translateTargetLang,
    onCreateAlertFromEvent,
  } = reader;
  return (
    <div className="nws-reader-actions is-compact-row">
      <button
        type="button"
        className="wt-btn-rose-sm"
        data-testid={ownsTestIds ? "story-ask-chat-btn" : undefined}
        title={t("Ask in Chat")}
        onClick={() => onAskAgent(ev)}
      >
        <MessageSquare size={12} aria-hidden="true" />
        <span>{t("Chat")}</span>
      </button>
      {ev.tickers?.[0] && (
        <button
          type="button"
          className="wt-btn-soft"
          data-testid={ownsTestIds ? "story-quick-trade-btn" : undefined}
          title={`${t("Trade")} ${ev.tickers[0]}`}
          onClick={() =>
            handleTradeAsset(
              ev.tickers![0],
              undefined,
              ev.sentiment,
              ev.tickers![0],
              ev.title,
              ev.publishedAt,
            )
          }
        >
          <CandlestickChart size={12} aria-hidden="true" />
          <span>{cleanDisplayTicker(ev.tickers[0])}</span>
        </button>
      )}
      {ev.storyId && (
        <button
          type="button"
          className="f-icon-btn"
          data-testid={ownsTestIds ? "news-analyze-story-btn" : undefined}
          title={t("Analyze")}
          aria-label={t("Analyze")}
          disabled={analyzingStory}
          onClick={() => onAnalyzeEvent(ev)}
        >
          <Sparkles size={12} aria-hidden="true" />
        </button>
      )}
      {onTranslateEvent && (
        <button
          type="button"
          className="f-icon-btn"
          data-testid={ownsTestIds ? "news-translate-btn" : undefined}
          title={`${t("Translate")} (${(translateTargetLang || "en").toUpperCase()})`}
          aria-label={t("Translate")}
          disabled={translatingEvent}
          onClick={() => onTranslateEvent(ev)}
        >
          <Globe2 size={12} aria-hidden="true" />
        </button>
      )}
      <button
        type="button"
        className="f-icon-btn"
        data-testid={ownsTestIds ? "story-create-task-btn" : undefined}
        title={t("Create Task")}
        aria-label={t("Create Task")}
        onClick={() => onCreateAlertFromEvent(ev)}
      >
        <Zap size={12} aria-hidden="true" />
      </button>
      {safeHttpsHref(ev.url) && (
        <a
          href={safeHttpsHref(ev.url)}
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
  );
}
