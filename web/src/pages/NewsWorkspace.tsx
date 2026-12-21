import { saveTaskDraft } from "../tasks";
import { useNewsSession } from "./news/useNewsSession";
import { useNewsFeed } from "./news/useNewsFeed";
import { useNewsFilters } from "./news/useNewsFilters";
import { usePredictionMarkets } from "./news/usePredictionMarkets";
import { useNewsActions } from "./news/useNewsActions";
import { NewsToolbar } from "./news/NewsToolbar";
import { NewsPanels } from "./news/NewsPanels";
import { Database, Zap } from "../icons";
import { NewsQuickTradeDrawer } from "../components/news/NewsQuickTradeDrawer";
import { PolymarketTradeModal } from "../components/news/PolymarketTradeModal";
import {
  buildPolymarketWorkflowGraph,
  buildStrategyWorkflowGraph,
} from "../components/trade/strategy-workflow-templates";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { StatusDotRail } from "../components/StatusDotRail";
import "./NewsWorkspace.css";
export function NewsWorkspace() {
  const session = useNewsSession();
  const feed = useNewsFeed(session);
  const newsFilters = useNewsFilters(session, feed);
  const predictionMarkets = usePredictionMarkets(session, newsFilters);
  const newsActions = useNewsActions(session, feed, newsFilters);
  if (session.reqCore.mode !== "ready") {
    return (
      <section
        className="wt-pane-shell nws-shell"
        aria-label={session.t("News")}
      >
        <div className="f-panel nws-zero-state">
          <h1>{session.t("News")}</h1>
          <button
            type="button"
            className="primary"
            onClick={() => session.openSettingsModal("security")}
          >
            {session.t("Connect")}
          </button>
        </div>
      </section>
    );
  }

  const isZeroState =
    session.wireTab !== "calendar" &&
    session.activeFeedCount === 0 &&
    newsFilters.filteredEvents.length === 0 &&
    (session.predictions?.markets?.length ?? 0) === 0;

  if (isZeroState) {
    return (
      <section
        className="wt-pane-shell nws-shell"
        aria-label={session.t("News")}
      >
        <h1 className="sr-only">{session.t("News")}</h1>
        <div className="f-panel nws-zero-state">
          <p>{session.t("No news feeds are currently enabled.")}</p>
          <div className="nws-empty-actions">
            <button
              type="button"
              className="wt-btn-rose-sm"
              data-testid="news-enable-starter-desk-btn"
              disabled={session.busy}
              onClick={() => void newsActions.handleEnableStarterDesk()}
            >
              <Zap size={14} aria-hidden="true" />
              <span>
                {session.busy
                  ? session.t("Loading…")
                  : session.t(
                      "Enable Starter Desk (Macro + Crypto + Telegram)",
                    )}
              </span>
            </button>
            <button
              type="button"
              className="wt-btn-soft"
              onClick={() => session.navigate("data/macro")}
            >
              <Database size={14} aria-hidden="true" />
              <span>{session.t("Enable feeds in Settings")}</span>
            </button>
          </div>
        </div>
      </section>
    );
  }

  const hasFilters = Boolean(
    session.categories.length > 0 ||
    session.region ||
    session.catalyst ||
    session.excludeNoise ||
    session.deskPreset !== "all" ||
    session.query.trim(),
  );

  return (
    <section className="wt-pane-shell nws-shell" aria-label={session.t("News")}>
      <h1 className="sr-only">{session.t("News")}</h1>

      <NewsToolbar
        session={session}
        newsActions={newsActions}
        feed={feed}
        newsFilters={newsFilters}
        predictionMarkets={predictionMarkets}
      />
      <NewsPanels
        session={session}
        newsFilters={newsFilters}
        newsActions={newsActions}
        feed={feed}
        predictionMarkets={predictionMarkets}
        hasFilters={hasFilters}
      />
      <WorkspaceTelemetry
        left={
          <>
            <StatusDotRail
              items={[
                {
                  id: "feeds",
                  label: session.t("Feeds"),
                  tone:
                    session.activeFeedCount === null
                      ? "muted"
                      : session.activeFeedCount > 0
                        ? "ok"
                        : "warn",
                  tooltip:
                    session.activeFeedCount === null
                      ? session.t("Feeds")
                      : session.activeFeedCount > 0
                        ? `${session.t("Feeds")} · ${session.activeFeedCount} ${session.t("Active")}`
                        : `${session.t("Feeds")} · ${session.t("No feeds")}`,
                  alertText:
                    session.activeFeedCount === 0
                      ? session.t("No feeds")
                      : undefined,
                  onClick: () => session.navigate("data/macro"),
                },
              ]}
            />
            <span className="wt-tbar-item f-mono">
              {session.t("Headlines")}{" "}
              <b>{newsFilters.filteredEvents.length}</b>
            </span>
            <span className="wt-tbar-item f-mono">
              {session.t("Markets")}{" "}
              <b>{session.predictions?.markets?.length ?? 0}</b>
            </span>
          </>
        }
      />

      <PolymarketTradeModal
        market={session.tradePolyMarket}
        initialOutcome={session.tradePolyOutcome}
        onClose={() => session.setTradePolyMarket(null)}
        onAutomate={(mkt) => {
          try {
            const workflowGraph = buildPolymarketWorkflowGraph(mkt);
            saveTaskDraft({
              name: `Polymarket · ${mkt.question.slice(0, 42)}`,
              goalDomain: "news",
              goalObjective: `Execute Polymarket YES/NO rule-audited order on: ${mkt.question}`,
              scheduleKind: "event",
              eventFilter: "prediction.odds_shift",
              execMode: "hybrid",
              approvalPolicy: "manual",
              workflowGraph,
            });
          } catch {}
          session.navigate("tasks");
        }}
      />

      <NewsQuickTradeDrawer
        target={session.quickTradeTarget}
        onClose={() => session.setQuickTradeTarget(null)}
        onOpenFullChart={newsActions.openTickerChart}
        onAutomateSymbol={(tgt) => {
          try {
            const workflowGraph = buildStrategyWorkflowGraph(
              "wf-news-macro-geo-leadlag",
              { venue: tgt.venue || "hyperliquid", symbol: tgt.symbol },
            );
            saveTaskDraft({
              name: `${tgt.symbol} News Catalyst`,
              goalDomain: "news",
              goalObjective: tgt.headline
                ? `Automate ${tgt.symbol} setup on: ${tgt.headline.slice(0, 120)}`
                : `Monitor & execute ${tgt.symbol} news catalyst workflow`,
              scheduleKind: "event",
              eventFilter: "news.fast",
              symbol: tgt.symbol,
              workflowGraph,
            });
          } catch {}
          session.navigate("tasks");
        }}
      />
    </section>
  );
}
