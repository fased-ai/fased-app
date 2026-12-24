import { portfolioHoldings } from "../../components/wallets/wallet-helpers";
import type { DashboardData } from "./useDashboardData";
import type { DashboardSession } from "./useDashboardSession";
import type { OverviewLayout } from "./useOverviewLayout";
import { Suspense, type ReactNode } from "react";
import { ArrowRight, Bell, ExternalLink } from "../../icons";
import {
  isOverviewMineBridgeKind,
  isOverviewTradeBridgeKind,
  toTradeNewsBridgeKind,
  type OverviewPaneInstance,
  type OverviewPaneKind,
  type OverviewPaneTab,
} from "../../components/overview/overview-templates";
import { formatCurrencyUSD } from "../../quantlab-desk";
import {
  LazyTradeBridgePane,
  LazyNewsBridgePane,
  LazyMineBridgePane,
  ROLE_LABELS,
  DOMAIN_LABELS,
  shortAddress,
  formatSol,
  formatUsdPrice,
  formatCountdown,
  formatTaskCadence,
  formatAge,
} from "./view";
export function useDashboardPanes(
  dashboardData: DashboardData,
  session: DashboardSession,
  overviewLayout: OverviewLayout,
) {
  function renderPaneControls(
    _pane: OverviewPaneInstance,
    activeTab: OverviewPaneTab,
  ): ReactNode {
    const jumpMap: Partial<
      Record<OverviewPaneKind, { route: string; label: string }>
    > = {
      wallets: {
        route: "wallets/overview",
        label: session.t("Manage"),
      },
      mining: { route: "mine", label: session.t("Open Mine") },
      trading: { route: "trade", label: session.t("Open Trade") },
      tasks: { route: "tasks", label: session.t("Tasks") },
      news: { route: "news", label: session.t("News") },
      journal: { route: "journal", label: session.t("Journal") },
    };
    const jump = jumpMap[activeTab.kind];
    if (!jump) return null;
    return (
      <button
        type="button"
        className="ov-pane-jump-btn"
        title={jump.label}
        aria-label={jump.label}
        onClick={() => session.navigate(jump.route)}
      >
        <ExternalLink size={11} aria-hidden="true" />
      </button>
    );
  }

  function renderPaneBody(
    pane: OverviewPaneInstance,
    activeTab: OverviewPaneTab,
  ): ReactNode {
    const kind = activeTab.kind;

    if (isOverviewMineBridgeKind(kind)) {
      return (
        <Suspense
          fallback={
            <div className="ov-bridge-loading">{session.t("Loading...")}</div>
          }
        >
          <LazyMineBridgePane kind={kind} />
        </Suspense>
      );
    }

    if (isOverviewTradeBridgeKind(kind)) {
      return (
        <Suspense
          fallback={
            <div className="ov-bridge-loading">{session.t("Loading...")}</div>
          }
        >
          <LazyTradeBridgePane kind={kind} instanceId={pane.instanceId} />
        </Suspense>
      );
    }

    const newsBridgeKind = toTradeNewsBridgeKind(kind);
    if (newsBridgeKind) {
      return (
        <Suspense
          fallback={
            <div className="ov-bridge-loading">{session.t("Loading...")}</div>
          }
        >
          <LazyNewsBridgePane
            kind={newsBridgeKind}
            hlInstruments={overviewLayout.hlInstruments}
            intelEvents={session.headlines}
            activeSymbol={overviewLayout.bridgeSymbolReq?.symbol ?? "BTC"}
            onSelectSymbol={dashboardData.handleBridgeSelectSymbol}
          />
        </Suspense>
      );
    }

    if (kind === "wallets") {
      return (
        <div className="dash-card-body">
          {session.wallets.length > 0 ? (
            session.wallets.slice(0, 8).map((wallet) => {
              const bal = portfolioHoldings(
                [],
                [wallet],
                session.balances,
              ).liveSol;
              const solText =
                bal != null
                  ? formatSol(bal)
                  : wallet.rpc?.configured
                    ? "—"
                    : session.t("Set up RPC");
              return (
                <button
                  key={wallet.id}
                  type="button"
                  className="dash-row"
                  onClick={() => session.navigate("wallets/overview")}
                >
                  <span className="dash-row-main">
                    <span className="dash-row-title-line">
                      <strong>{wallet.name}</strong>
                      <span className="f-pill">
                        {session.t(ROLE_LABELS[wallet.role] ?? wallet.role)}
                      </span>
                      {wallet.policy?.frozen && (
                        <span className="f-pill is-danger">
                          {session.t("Frozen")}
                        </span>
                      )}
                    </span>
                    <small className="mono">
                      {shortAddress(wallet.publicKey)}
                    </small>
                  </span>
                  <span className="dash-row-right mono">{solText}</span>
                </button>
              );
            })
          ) : (
            <div className="dash-empty">
              <span>{session.t("No wallets")}</span>
              <button
                type="button"
                className="text-button"
                onClick={() => session.navigate("wallets/overview")}
              >
                <span>{session.t("Add wallet")}</span>
                <ArrowRight size={13} aria-hidden="true" />
              </button>
            </div>
          )}
        </div>
      );
    }

    if (kind === "mining") {
      return (
        <div className="dash-card-body">
          {dashboardData.round ? (
            <div className="dash-mining-grid">
              <div className="dash-mini-stat">
                <span>{session.t("Round")}</span>
                <strong className="mono">{`#${dashboardData.round.roundSlot}`}</strong>
                <small className="mono">
                  {formatCountdown(dashboardData.round.remainingSec)}
                </small>
              </div>
              <div className="dash-mini-stat">
                <span>{session.t("Pool")}</span>
                <strong className="mono">
                  {formatSol(dashboardData.round.totalPoolSol)}
                </strong>
                <small className="mono">
                  {`${dashboardData.round.minerCount} ${session.t("Miners")}`}
                </small>
              </div>
              <div className="dash-mini-stat">
                <span>{session.t("Claimable")}</span>
                <strong className="mono">
                  {session.miningPortfolio
                    ? formatSol(session.miningPortfolio.claimableSol)
                    : "0 SOL"}
                </strong>
                <small className="mono">
                  {session.miningPortfolio &&
                  session.miningPortfolio.claimableSat > 0
                    ? `${session.miningPortfolio.claimableSat.toFixed(2)} SAT`
                    : dashboardData.round.markPriceUsd > 0
                      ? formatUsdPrice(dashboardData.round.markPriceUsd)
                      : "0 SAT"}
                </small>
              </div>
            </div>
          ) : (
            <div className="dash-empty">
              <span>{session.t("WEN Mining")}</span>
            </div>
          )}
        </div>
      );
    }

    if (kind === "trading") {
      return (
        <div className="dash-card-body">
          {session.tradeSnap?.paperAccount && (
            <button
              type="button"
              className="dash-row"
              onClick={() => session.navigate("trade")}
            >
              <span className="dash-row-main">
                <span className="dash-row-title-line">
                  <strong>
                    {session.t(
                      session.tradeSnap.killSwitchActive
                        ? "Emergency stop"
                        : "Active",
                    )}
                  </strong>
                  <span className="f-pill">{session.t("Paper")}</span>
                </span>
                <small>{`${session.tradeSnap.paperAccount.openPositionsCount} ${session.t("Positions")}`}</small>
              </span>
              <span className="dash-row-right mono">
                {formatCurrencyUSD(session.tradeSnap.paperAccount.equityUsd)}
              </span>
            </button>
          )}
          {dashboardData.activePlans.slice(0, 6).map((plan) => (
            <button
              key={plan.id}
              type="button"
              className="dash-row"
              onClick={() => session.navigate("trade")}
            >
              <span className="dash-row-main">
                <span className="dash-row-title-line">
                  <strong>{plan.symbol}</strong>
                  <span
                    className={`f-pill ${plan.side === "buy" ? "is-ok" : "is-danger"}`}
                  >
                    {plan.side.toUpperCase()}
                  </span>
                  <span className="f-pill">{plan.strategy}</span>
                </span>
                <small>{`${plan.venue} · ${plan.quantity}`}</small>
              </span>
              <span
                className={`dash-row-right mono ${plan.unrealizedPnlUsd > 0 ? "is-pos" : plan.unrealizedPnlUsd < 0 ? "is-neg" : ""}`}
              >
                {formatCurrencyUSD(plan.unrealizedPnlUsd)}
              </span>
            </button>
          ))}
          {!session.tradeSnap?.paperAccount &&
            dashboardData.activePlans.length === 0 && (
              <div className="dash-empty">
                <span>{session.t("No active orders")}</span>
              </div>
            )}
        </div>
      );
    }

    if (kind === "tasks") {
      return (
        <div className="dash-card-body">
          {session.isReady && (
            <div className="dash-auto-strip">
              <span className="dash-auto-meta">
                <Bell size={13} aria-hidden="true" />
                <strong>{session.t(dashboardData.automationLabel)}</strong>
                <button
                  type="button"
                  className="text-button"
                  onClick={() => session.setNoticesOpen(true)}
                >
                  <small>
                    {session.t("{count} unread", {
                      count: session.unreadAlerts,
                    })}
                  </small>
                </button>
              </span>
              <button
                type="button"
                className="secondary"
                disabled={dashboardData.controlDisabled}
                onClick={() => void dashboardData.toggleAutomationState()}
              >
                {session.t(
                  session.autoState?.killSwitchActive
                    ? "Clear kill switch"
                    : session.autoState?.paused
                      ? "Resume"
                      : "Pause",
                )}
              </button>
            </div>
          )}
          {session.tasks.length > 0 ? (
            session.tasks.slice(0, 8).map((task) => (
              <button
                key={task.id}
                type="button"
                className="dash-row"
                onClick={() => session.navigate("tasks")}
              >
                <span
                  className={`dash-dot ${task.status === "active" ? "is-ok" : task.status === "error" || task.status === "killed" ? "is-danger" : ""}`}
                  aria-hidden="true"
                />
                <span className="dash-row-main">
                  <span className="dash-row-title-line">
                    <strong>{task.name}</strong>
                    <span className="f-pill">
                      {session.t(
                        DOMAIN_LABELS[task.goalDomain] ?? task.goalDomain,
                      )}
                    </span>
                  </span>
                  <small>{`${formatTaskCadence(task)} · ${task.runCount} ${session.t("Runs")}`}</small>
                </span>
                <ArrowRight size={13} aria-hidden="true" />
              </button>
            ))
          ) : (
            <div className="dash-empty">
              <span>{session.t("No tasks")}</span>
            </div>
          )}
        </div>
      );
    }

    // Default command pane: "news"
    return (
      <div className="dash-card-body">
        {session.headlines.length > 0 ? (
          session.headlines.slice(0, 8).map((ev) => (
            <button
              key={ev.id}
              type="button"
              className="dash-row is-headline"
              onClick={() => session.navigate("news")}
            >
              <span
                className={`dash-dot ${ev.urgency >= 0.75 ? "is-danger" : ev.urgency >= 0.5 ? "is-warn" : ""}`}
                aria-hidden="true"
              />
              <span className="dash-row-main">
                <strong>{ev.title}</strong>
                <small>
                  {`${ev.sourceName} · ${ev.region.toUpperCase()}${ev.publishedAt ? ` · ${formatAge(ev.publishedAt)}` : ""}`}
                </small>
              </span>
            </button>
          ))
        ) : (
          <div className="dash-empty">
            <span>{session.t("No headlines")}</span>
            <button
              type="button"
              className="text-button"
              onClick={() => session.navigate("data/macro")}
            >
              <span>{session.t("Data & APIs")}</span>
              <ArrowRight size={13} aria-hidden="true" />
            </button>
          </div>
        )}
      </div>
    );
  }

  return { renderPaneControls, renderPaneBody };
}
