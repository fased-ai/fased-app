import type { NewsSession } from "./useNewsSession";
import type { NewsActions } from "./useNewsActions";
import type { NewsFeed } from "./useNewsFeed";
import type { NewsFilters } from "./useNewsFilters";
import type { PredictionMarkets } from "./usePredictionMarkets";
import { Check, ChevronDown, Globe2, RefreshCw } from "../../icons";
import { NewsMarketTape } from "../../components/news/NewsMarketTape";
import { NEWS_LANG_DISPLAY } from "./view";
export function NewsToolbar({
  session,
  newsActions,
  feed,
  newsFilters,
  predictionMarkets,
}: {
  session: NewsSession;
  newsActions: NewsActions;
  feed: NewsFeed;
  newsFilters: NewsFilters;
  predictionMarkets: PredictionMarkets;
}) {
  return (
    <>
      <header className="wt-subbar nws-subbar">
        <div className="wt-subbar-left">
          <div
            className="wt-subbar-nav"
            role="tablist"
            aria-label={session.t("News")}
          >
            <button
              type="button"
              role="tab"
              data-testid="news-tab-terminal"
              aria-selected={session.wireTab === "terminal"}
              className={`wt-subbar-tab ${session.wireTab === "terminal" ? "is-active" : ""}`}
              onClick={() => {
                session.setWireTab("terminal");
                if (session.route !== "news") session.navigate("news");
              }}
            >
              <span>{session.t("Terminal")}</span>
            </button>
            <button
              type="button"
              role="tab"
              data-testid="news-tab-wire"
              aria-selected={session.wireTab === "wire"}
              className={`wt-subbar-tab ${session.wireTab === "wire" ? "is-active" : ""}`}
              onClick={() => {
                session.setWireTab("wire");
                if (session.route !== "news/wire")
                  session.navigate("news/wire");
              }}
            >
              <span>{session.t("Wire")}</span>
              {newsFilters.filteredEvents.length > 0 && (
                <span className="f-tab-count f-mono">
                  {newsFilters.filteredEvents.length}
                </span>
              )}
            </button>
            <button
              type="button"
              role="tab"
              data-testid="news-tab-calendar"
              aria-selected={session.wireTab === "calendar"}
              className={`wt-subbar-tab ${session.wireTab === "calendar" ? "is-active" : ""}`}
              onClick={() => {
                session.setWireTab("calendar");
                if (session.route !== "news/calendar")
                  session.navigate("news/calendar");
              }}
            >
              <span>{session.t("Calendar")}</span>
            </button>
            <button
              type="button"
              role="tab"
              data-testid="news-tab-predictions"
              aria-selected={session.wireTab === "predictions"}
              className={`wt-subbar-tab ${session.wireTab === "predictions" ? "is-active" : ""}`}
              onClick={() => {
                session.setWireTab("predictions");
                if (session.route !== "news/predictions")
                  session.navigate("news/predictions");
              }}
            >
              <span>{session.t("Predictions")}</span>
              {predictionMarkets.visibleMarkets.length > 0 && (
                <span className="f-tab-count f-mono">
                  {predictionMarkets.visibleMarkets.length}
                </span>
              )}
            </button>
          </div>
        </div>
        <div className="wt-subbar-actions nws-rail-actions">
          {session.wireTab === "terminal" && (
            <div
              ref={session.setSubbarActionsEl}
              className="nws-subbar-terminal-acts"
            />
          )}
          <div ref={session.langMenuRef} className="nws-subbar-dd-wrap">
            <button
              type="button"
              className={`wt-btn-soft nws-subbar-dd-btn ${session.langMenuOpen ? "is-active" : ""}`}
              data-testid="news-lang-toggle"
              aria-haspopup="menu"
              aria-expanded={session.langMenuOpen}
              title={
                session.langFilter === "all"
                  ? session.t("All languages")
                  : `${session.t("Language")}: ${NEWS_LANG_DISPLAY[session.langFilter] ?? session.langFilter.toUpperCase()}`
              }
              onClick={() => session.setLangMenuOpen((v) => !v)}
            >
              <Globe2 size={12} aria-hidden="true" />
              <span className="f-mono">
                {session.langFilter === "all"
                  ? session.t("All")
                  : session.langFilter.toUpperCase()}
              </span>
              <ChevronDown size={10} aria-hidden="true" />
            </button>
            {session.langMenuOpen && (
              <div
                className="nws-subbar-dd-pop is-align-right"
                data-testid="news-lang-menu"
                role="menu"
              >
                {session.langOptions.map((opt) => {
                  const active = session.langFilter === opt.code;
                  return (
                    <button
                      key={opt.code}
                      type="button"
                      role="menuitemradio"
                      aria-checked={active}
                      data-testid={`news-lang-${opt.code}`}
                      className={`nws-subbar-dd-item ${active ? "is-active" : ""}`}
                      onClick={() => session.selectLangFilter(opt.code)}
                    >
                      <span className="nws-subbar-dd-item-l">
                        <span className="f-mono nws-subbar-dd-code">
                          {opt.code === "all" ? "ALL" : opt.code.toUpperCase()}
                        </span>
                        <span>{opt.label}</span>
                      </span>
                      <span className="nws-subbar-dd-item-r">
                        {opt.count > 0 && (
                          <span className="f-mono nws-pill-count">
                            {opt.count}
                          </span>
                        )}
                        {active && <Check size={11} aria-hidden="true" />}
                      </span>
                    </button>
                  );
                })}
                <button
                  type="button"
                  className="nws-subbar-dd-foot"
                  onClick={() => {
                    session.setLangMenuOpen(false);
                    session.navigate("data/macro");
                  }}
                >
                  <span>{session.t("Manage feeds & languages")}</span>
                </button>
              </div>
            )}
          </div>
          <button
            type="button"
            className="f-icon-btn"
            title={session.t("Sync")}
            aria-label={session.t("Sync")}
            disabled={session.busy || session.reqCore.mode !== "ready"}
            onClick={() => void newsActions.handleSync()}
          >
            <RefreshCw
              size={14}
              className={session.busy ? "spin" : ""}
              aria-hidden="true"
            />
          </button>
        </div>
      </header>

      <NewsMarketTape
        t={session.t}
        topic={session.terminalTopic}
        instruments={session.terminalInstruments}
        events={feed.rawEvents}
        predictions={session.predictions}
        pulseSnapshot={session.pulseSnapshot}
        sentimentPulse={newsFilters.sentimentPulse}
        squawkEnabled={session.squawkEnabled}
        onToggleSquawk={session.toggleSquawk}
        onSelectWarning={() => {
          session.setWireTab("wire");
          if (session.route !== "news/wire") session.navigate("news/wire");
        }}
        onSelectEvent={(ev) => {
          session.setSelectedId(ev.id);
          if (session.wireTab !== "terminal" && session.wireTab !== "wire") {
            session.setWireTab("terminal");
            if (session.route !== "news") session.navigate("news");
          }
        }}
        onQuickTrade={(opts) => session.setQuickTradeTarget(opts)}
        onTradeMarket={session.openPolyTrade}
      />
    </>
  );
}
