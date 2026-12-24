import type { NewsSession } from "./useNewsSession";
import type { NewsFilters } from "./useNewsFilters";
import type { NewsActions } from "./useNewsActions";
import type { NewsFeed } from "./useNewsFeed";
import type { PredictionMarkets } from "./usePredictionMarkets";
import {
  CandlestickChart,
  ExternalLink,
  MessageSquare,
  RefreshCw,
  Search,
  Sparkles,
  Zap,
} from "../../icons";
import { safeHttpsHref } from "../../agents-v2";
import { cleanDisplayTicker } from "../../unified-markets";
import {
  displayEventTitle,
  formatCatalystLabel,
  formatCompactUSD,
  formatMarketEndDate,
  formatProbPct,
  formatRelativeTime,
  formatSignedDeltaPct,
  type PredictionMarket,
} from "../../news";
import { NewsFilterRail } from "../../components/news/NewsFilterRail";
import { NewsReaderPane } from "../../components/news/NewsReaderPane";
import { NewsCalendarView } from "../../components/news/NewsCalendarView";
import { NewsCommandTerminal } from "../../components/news/NewsCommandTerminal";
import {
  AssetBadge,
  NewsCategoryIcon,
  SourceMonogramBadge,
} from "../../components/news/NewsVisualAtoms";
import { PolymarketPositionsPanel } from "../../components/news/PolymarketPositionsPanel";
export function NewsPanels({
  session,
  newsFilters,
  newsActions,
  feed,
  predictionMarkets,
  hasFilters,
}: {
  session: NewsSession;
  newsFilters: NewsFilters;
  newsActions: NewsActions;
  feed: NewsFeed;
  predictionMarkets: PredictionMarkets;
  hasFilters: boolean;
}) {
  return (
    <>
      <div
        className={`nws-body ${session.wireTab === "terminal" ? "is-terminal" : ""}`}
      >
        {session.wireTab === "terminal" ? (
          <NewsCommandTerminal
            core={session.reqCore}
            t={session.t}
            mapSummary={session.mapSummary}
            events={newsFilters.filteredEvents}
            selectedEvent={newsFilters.selectedEvent}
            selectedAnalysis={newsFilters.selectedAnalysis}
            analyzingStory={session.analyzingStory}
            translatingEvent={
              session.translatingEventId === newsFilters.selectedEvent?.id
            }
            translateTargetLang={session.effectiveTranslateLang}
            matchedMarkets={session.matchedMarkets}
            pulseSnapshot={session.pulseSnapshot}
            sentimentPulse={newsFilters.sentimentPulse}
            predictions={session.predictions}
            predVenue={session.predVenue}
            sentimentText={newsFilters.sentimentText}
            sentimentTone={newsFilters.sentimentTone}
            onSelectPredVenue={session.setPredVenue}
            onSelectEventId={session.setSelectedId}
            onOpenTickerChart={newsActions.openTickerChart}
            onQuickTrade={(opts) => session.setQuickTradeTarget(opts)}
            onTradeMarket={session.openPolyTrade}
            onAskAgent={newsActions.askAgent}
            onAnalyzeEvent={(ev) => {
              if (ev.storyId) void newsActions.handleAnalyzeStoryId(ev.storyId);
            }}
            onTranslateEvent={(ev) => void newsActions.handleTranslateEvent(ev)}
            onCreateAlertFromEvent={newsActions.createAlertFromEvent}
            onCreateMacroBlackout={newsActions.createMacroBlackoutTask}
            onNavigateTasks={() => session.navigate("tasks")}
            onOpenFullWire={() => {
              session.setWireTab("wire");
              if (session.route !== "news/wire") session.navigate("news/wire");
            }}
            onOpenFullCalendar={() => {
              session.setWireTab("calendar");
              if (session.route !== "news/calendar")
                session.navigate("news/calendar");
            }}
            onFeedsActivated={() => {
              void feed.loadAll();
            }}
            subbarActionsHost={session.subbarActionsEl}
            onTopicChange={session.setTerminalTopic}
            onInstrumentsLoaded={session.setTerminalInstruments}
          />
        ) : session.wireTab === "calendar" ? (
          <NewsCalendarView
            core={session.reqCore}
            t={session.t}
            onCreateMacroBlackout={newsActions.createMacroBlackoutTask}
          />
        ) : session.wireTab === "predictions" ? (
          <div
            className="f-panel nws-pred-full"
            data-testid="news-predictions-full"
          >
            <div className="nws-markets-head">
              <h2 className="nws-card-heading">
                {session.t("Prediction Markets")}
              </h2>
              <form
                className="nws-pred-search-form"
                onSubmit={(e) => void newsActions.handlePolySearchSubmit(e)}
              >
                <div className="nws-pred-search-wrap">
                  <Search size={12} aria-hidden="true" />
                  <input
                    type="search"
                    className="nws-pred-search-input"
                    data-testid="polymarket-search-input"
                    aria-label={session.t("Search Polymarket…")}
                    placeholder={session.t("Search Polymarket…")}
                    value={session.polySearchQuery}
                    onChange={(e) => {
                      const next = e.target.value;
                      session.setPolySearchQuery(next);
                      if (!next.trim()) session.setPolySearchResults(null);
                    }}
                  />
                </div>
                <button
                  type="submit"
                  className="wt-btn-soft nws-poly-sync-btn"
                  disabled={
                    session.polySearching || !session.polySearchQuery.trim()
                  }
                >
                  {session.polySearching
                    ? session.t("Searching…")
                    : session.t("Search")}
                </button>
                {session.polySearchResults !== null && (
                  <button
                    type="button"
                    className="wt-btn-soft nws-poly-sync-btn"
                    onClick={() => {
                      session.setPolySearchQuery("");
                      session.setPolySearchResults(null);
                    }}
                  >
                    {session.t("Clear")}
                  </button>
                )}
              </form>
              <span className="f-pill f-mono">Polymarket</span>
            </div>
            <PolymarketPositionsPanel
              onTradePosition={(mkt) => session.setTradePolyMarket(mkt)}
            />
            {session.polySearchResults !== null ? (
              session.polySearchResults.length === 0 ? (
                <p className="nws-study-empty">
                  {session.t("No matching markets")}
                </p>
              ) : (
                <div
                  className="nws-pred-grid"
                  data-testid="polymarket-search-results"
                >
                  {session.polySearchResults.map((sm) => {
                    const mkt: PredictionMarket = {
                      id: sm.id,
                      venue: "polymarket",
                      slug: sm.slug || "",
                      question: sm.question,
                      category: sm.category || "macro",
                      yesProb: sm.yesProb,
                      noProb: sm.noProb,
                      volume24h: sm.volumeUsd,
                      liquidity: sm.liquidityUsd,
                      change24h: 0,
                      endDate: sm.endDateIso,
                      url: sm.url || "",
                      region: "global",
                      lat: 0,
                      lon: 0,
                      updatedAt: 0,
                    };
                    const href = safeHttpsHref(sm.url);
                    const end = formatMarketEndDate(sm.endDateIso);
                    return (
                      <article className="nws-mkt-card" key={sm.id}>
                        <div className="nws-mkt-top">
                          {href ? (
                            <a
                              href={href}
                              target="_blank"
                              rel="noopener noreferrer"
                              className="nws-mkt-link"
                            >
                              {sm.question}
                            </a>
                          ) : (
                            <strong>{sm.question}</strong>
                          )}
                          <span className="f-pill f-mono">
                            {formatProbPct(sm.yesProb)}
                          </span>
                        </div>
                        <div className="nws-prob-bar">
                          <div
                            className="nws-prob-fill is-poly"
                            style={{
                              width: `${Math.max(4, Math.min(100, sm.yesProb * 100))}%`,
                            }}
                          />
                        </div>
                        <div className="nws-mkt-meta">
                          <span className="f-pill">Polymarket</span>
                          <span className="f-mono nws-mkt-stat">
                            {formatCompactUSD(sm.volumeUsd)}
                          </span>
                          {end && (
                            <span className="f-mono nws-mkt-stat">{end}</span>
                          )}
                          <button
                            type="button"
                            className="wt-btn-soft nws-poly-trade-btn"
                            onClick={() => session.setTradePolyMarket(mkt)}
                          >
                            {session.t("Trade")}
                          </button>
                        </div>
                      </article>
                    );
                  })}
                </div>
              )
            ) : (
              <>
                <div className="nws-pred-grid">
                  {predictionMarkets.visibleMarkets.map((mkt) => {
                    const delta = formatSignedDeltaPct(mkt.change24h);
                    const end = formatMarketEndDate(mkt.endDate);
                    const href = safeHttpsHref(mkt.url);
                    const yesPct = Math.max(
                      1,
                      Math.min(99, Math.round(mkt.yesProb * 100)),
                    );
                    const noPct = 100 - yesPct;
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
                          {end && (
                            <span className="f-mono nws-mkt-stat">{end}</span>
                          )}
                          <div className="nws-odds-pair nws-odds-pair-end">
                            <button
                              type="button"
                              className="nws-odds-btn is-yes f-mono"
                              title={session.t("Buy YES")}
                              onClick={() => session.openPolyTrade(mkt, "YES")}
                            >
                              {`YES ${yesPct}¢`}
                            </button>
                            <button
                              type="button"
                              className="nws-odds-btn is-no f-mono"
                              title={session.t("Buy NO")}
                              onClick={() => session.openPolyTrade(mkt, "NO")}
                            >
                              {`NO ${noPct}¢`}
                            </button>
                          </div>
                        </div>
                      </article>
                    );
                  })}
                </div>
              </>
            )}
          </div>
        ) : (
          <div className="nws-grid">
            <NewsFilterRail
              t={session.t}
              query={session.query}
              hours={session.hours}
              sortMode={session.sortMode}
              deskPreset={session.deskPreset}
              categories={session.categories}
              region={session.region}
              catalyst={session.catalyst}
              excludeNoise={session.excludeNoise}
              rawEventsCount={feed.rawEvents.length}
              regionCounts={session.mapSummary?.regionCounts}
              onChangeQuery={(value) => {
                session.setActiveCluster("");
                session.setQuery(value);
              }}
              onClearQuery={() => {
                session.setActiveCluster("");
                session.setQuery("");
              }}
              onChangeHours={session.setHours}
              onChangeSortMode={session.setSortMode}
              onSelectDeskPreset={newsFilters.handleSelectDeskPreset}
              onToggleCategory={newsFilters.handleToggleCategory}
              onChangeRegion={session.setRegion}
              onChangeCatalyst={(val) => {
                session.setDeskPreset("all");
                session.setCatalyst(val);
              }}
              onToggleExcludeNoise={session.setExcludeNoise}
            />

            <section
              className="f-panel nws-center"
              aria-label={session.t("News Wire")}
            >
              {(session.mapSummary?.clusters?.length ?? 0) > 0 && (
                <div className="nws-center-head">
                  <div className="nws-clusters">
                    {session.mapSummary!.clusters.slice(0, 6).map((c) => {
                      const active = session.activeCluster === c.id;
                      return (
                        <button
                          key={c.id}
                          type="button"
                          aria-pressed={active}
                          className={`nws-cluster-chip ${active ? "is-selected" : ""}`}
                          onClick={() =>
                            newsActions.toggleCluster(
                              c.id,
                              c.tickers?.[0] ?? c.topic,
                            )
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
                {newsFilters.shownRows.slice(0, 160).map((ev) => {
                  const age = formatRelativeTime(ev.publishedAt);
                  const selected = newsFilters.selectedEvent?.id === ev.id;
                  const sentCls =
                    ev.sentiment === "bullish"
                      ? "is-sent-bull"
                      : ev.sentiment === "bearish"
                        ? "is-sent-bear"
                        : "is-sent-neutral";
                  return (
                    <div
                      key={ev.id}
                      className={`f-row nws-row ${sentCls} ${selected ? "is-selected" : ""}`}
                    >
                      <div className="nws-row-main">
                        <div className="nws-row-title-line">
                          <button
                            type="button"
                            className="nws-card-title"
                            onClick={() => session.setSelectedId(ev.id)}
                          >
                            {displayEventTitle(ev)}
                          </button>
                          {age && <span className="nws-age f-mono">{age}</span>}
                        </div>
                        <div className="nws-meta-row">
                          <NewsCategoryIcon
                            category={ev.category}
                            size={11}
                            t={session.t}
                          />
                          <span
                            className={`nws-sent-dot ${newsFilters.sentimentTone(ev.sentiment)}`}
                            title={newsFilters.sentimentText(ev.sentiment)}
                            aria-hidden="true"
                          />
                          {ev.lane === "fast" && (
                            <span
                              className="nws-fast-ico"
                              title={session.t("Fast lane")}
                              aria-hidden="true"
                            >
                              <Zap size={10} />
                            </span>
                          )}
                          <SourceMonogramBadge
                            sourceName={ev.sourceName}
                            verified={ev.verified}
                          />
                          {ev.catalyst && ev.catalyst !== "general" && (
                            <span className="f-pill f-mono">
                              {formatCatalystLabel(ev.catalyst)}
                            </span>
                          )}
                          {(ev.uniquePublishers ?? 0) >= 2 && (
                            <span className="nws-meta-region f-mono">
                              {`${ev.uniquePublishers}W`}
                            </span>
                          )}
                          {ev.region && (
                            <span className="nws-meta-region f-mono">
                              {ev.region.toUpperCase()}
                            </span>
                          )}
                          {ev.tickers?.slice(0, 4).map((tk) => {
                            const cleanTk = cleanDisplayTicker(tk);
                            return (
                              <button
                                key={tk}
                                type="button"
                                className="nws-ticker-chip f-mono"
                                onClick={() => newsActions.openTickerChart(tk)}
                              >
                                <AssetBadge
                                  symbol={tk}
                                  label={cleanTk}
                                  size="xs"
                                />
                                <span>{cleanTk}</span>
                              </button>
                            );
                          })}
                        </div>
                      </div>

                      <div className="nws-row-actions">
                        {ev.storyId && (
                          <button
                            type="button"
                            className="f-icon-btn"
                            title={session.t("Analyze Story")}
                            aria-label={session.t("Analyze Story")}
                            onClick={() => {
                              session.setSelectedId(ev.id);
                              void newsActions.handleAnalyzeStoryId(
                                ev.storyId!,
                              );
                            }}
                          >
                            <Sparkles size={13} aria-hidden="true" />
                          </button>
                        )}
                        <button
                          type="button"
                          className="f-icon-btn"
                          title={session.t("Ask in Chat")}
                          aria-label={session.t("Ask in Chat")}
                          onClick={() => newsActions.askAgent(ev)}
                        >
                          <MessageSquare size={13} aria-hidden="true" />
                        </button>
                        <button
                          type="button"
                          className="f-icon-btn"
                          title={session.t("Create Alert")}
                          aria-label={session.t("Create Alert")}
                          onClick={() => newsActions.createAlertFromEvent(ev)}
                        >
                          <Zap size={13} aria-hidden="true" />
                        </button>
                        {ev.tickers?.[0] && (
                          <button
                            type="button"
                            className="f-icon-btn"
                            title={session.t("Open chart")}
                            aria-label={session.t("Open chart")}
                            onClick={() =>
                              newsActions.openTickerChart(ev.tickers![0])
                            }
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
                            title={session.t("Open source")}
                            aria-label={session.t("Open source")}
                          >
                            <ExternalLink size={13} aria-hidden="true" />
                          </a>
                        )}
                      </div>
                    </div>
                  );
                })}

                {newsFilters.shownRows.length === 0 &&
                  session.busy &&
                  session.mapSummary === null && (
                    <div className="nws-empty-wire">
                      <p>{session.t("Loading…")}</p>
                    </div>
                  )}

                {newsFilters.shownRows.length === 0 &&
                  !(session.busy && session.mapSummary === null) && (
                    <div className="nws-empty-wire">
                      <p>
                        {hasFilters
                          ? session.t(
                              "No headlines matching the active filters.",
                            )
                          : session.t(
                              "No headlines synced yet for this window.",
                            )}
                      </p>
                      <div className="nws-empty-actions">
                        {hasFilters ? (
                          <button
                            type="button"
                            className="wt-btn-soft"
                            onClick={() => {
                              session.setDeskPreset("all");
                              session.setCategories([]);
                              session.setCatalyst("");
                              session.setExcludeNoise(false);
                              session.setRegion("");
                              session.setActiveCluster("");
                              session.setQuery("");
                            }}
                          >
                            {session.t("Clear filters")}
                          </button>
                        ) : (
                          <button
                            type="button"
                            className="wt-btn-rose-sm"
                            disabled={session.busy}
                            onClick={() => void newsActions.handleSync()}
                          >
                            <RefreshCw
                              size={13}
                              className={session.busy ? "spin" : ""}
                              aria-hidden="true"
                            />
                            <span>{session.t("Sync news now")}</span>
                          </button>
                        )}
                        <button
                          type="button"
                          className="wt-btn-soft"
                          onClick={() => session.navigate("data/macro")}
                        >
                          {session.t("Manage sources")}
                        </button>
                      </div>
                    </div>
                  )}
              </div>
            </section>

            <NewsReaderPane
              t={session.t}
              core={session.reqCore}
              selectedEvent={newsFilters.selectedEvent}
              selectedAnalysis={newsFilters.selectedAnalysis}
              analyzingStory={session.analyzingStory}
              translatingEvent={
                session.translatingEventId === newsFilters.selectedEvent?.id
              }
              translateTargetLang={session.effectiveTranslateLang}
              matchedMarkets={session.matchedMarkets}
              matchingMarkets={session.matchingMarkets}
              marketTape={session.pulseSnapshot?.marketTape}
              sentimentPulse={newsFilters.sentimentPulse}
              sentiment4D={session.pulseSnapshot?.sentiment4D}
              predictions={session.predictions}
              visibleMarkets={predictionMarkets.visibleMarkets}
              predVenue={session.predVenue}
              sentimentText={newsFilters.sentimentText}
              sentimentTone={newsFilters.sentimentTone}
              onSelectPredVenue={session.setPredVenue}
              onOpenTickerChart={newsActions.openTickerChart}
              onAskAgent={newsActions.askAgent}
              onAnalyzeEvent={(ev) => {
                if (ev.storyId)
                  void newsActions.handleAnalyzeStoryId(ev.storyId);
              }}
              onTranslateEvent={(ev) =>
                void newsActions.handleTranslateEvent(ev)
              }
              onCreateAlertFromEvent={newsActions.createAlertFromEvent}
              onTradeMarket={session.openPolyTrade}
            />
          </div>
        )}
      </div>
    </>
  );
}
