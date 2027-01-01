import { useDashboardSession } from "./overview/useDashboardSession";
import { useOverviewLayout } from "./overview/useOverviewLayout";
import { useDashboardData } from "./overview/useDashboardData";
import { DashboardToolbar } from "./overview/DashboardToolbar";
import { useDashboardPanes } from "./overview/useDashboardPanes";
import { Suspense, type ReactNode } from "react";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { StatusDotRail } from "../components/StatusDotRail";
import { OverviewTerminalGrid } from "../components/overview/OverviewTerminalGrid";
import {
  LazyTradeBridgeProvider,
  LazyMineBridgeProvider,
  formatSol,
} from "./overview/view";
export function Overview() {
  const session = useDashboardSession();
  const overviewLayout = useOverviewLayout();
  const dashboardData = useDashboardData(session, overviewLayout);
  const dashboardPanes = useDashboardPanes(
    dashboardData,
    session,
    overviewLayout,
  );

  if (!session.isReady) {
    return (
      <div className="wt-pane-shell dash-screen">
        <div className="dash-body">
          <section className="dash-disconnected">
            <h1>{session.t("Dashboard")}</h1>
            <button
              type="button"
              className="wt-btn-rose-sm"
              onClick={() => session.openSettingsModal("security")}
            >
              {session.t("Connection")}
            </button>
          </section>
        </div>
      </div>
    );
  }

  let composedGrid: ReactNode = (
    <OverviewTerminalGrid
      t={session.t}
      panes={overviewLayout.activePanes}
      renderPaneBody={dashboardPanes.renderPaneBody}
      renderPaneControls={dashboardPanes.renderPaneControls}
      onCommitPanes={overviewLayout.commitActivePanes}
      onRemovePane={overviewLayout.handleRemovePane}
      onAddPaneTab={overviewLayout.handleAddPaneTab}
      onSelectPaneTab={overviewLayout.handleSelectPaneTab}
      onRemovePaneTab={overviewLayout.handleRemovePaneTab}
    />
  );

  if (overviewLayout.hasTradeBridgePanes) {
    composedGrid = (
      <Suspense
        fallback={
          <div className="ov-bridge-loading">{session.t("Loading...")}</div>
        }
      >
        <LazyTradeBridgeProvider
          initialVenue="hyperliquid"
          initialSymbol="BTC"
          externalSymbolRequest={overviewLayout.bridgeSymbolReq}
          instruments={overviewLayout.hlInstruments}
          onOpenTickerChart={() => session.navigate("trade")}
        >
          {composedGrid}
        </LazyTradeBridgeProvider>
      </Suspense>
    );
  }

  if (overviewLayout.hasMineBridgePanes) {
    composedGrid = (
      <Suspense
        fallback={
          <div className="ov-bridge-loading">{session.t("Loading...")}</div>
        }
      >
        <LazyMineBridgeProvider>{composedGrid}</LazyMineBridgeProvider>
      </Suspense>
    );
  }

  return (
    <div className="wt-pane-shell dash-screen">
      <h1 className="sr-only">{session.t("Dashboard")}</h1>

      <DashboardToolbar
        dashboardData={dashboardData}
        session={session}
        overviewLayout={overviewLayout}
      />
      <div className="dash-terminal-stage">{composedGrid}</div>

      <WorkspaceTelemetry
        left={
          <>
            <StatusDotRail
              items={[
                {
                  id: "automation",
                  label: session.t("Automation"),
                  tone:
                    dashboardData.automationAction === "unkill"
                      ? "danger"
                      : dashboardData.automationAction !== "pause"
                        ? "warn"
                        : "ok",
                  tooltip: `${session.t("Automation")} · ${session.t(dashboardData.automationLabel)}`,
                  alertText:
                    dashboardData.automationAction !== "pause"
                      ? session.t(dashboardData.automationLabel)
                      : undefined,
                  onClick: () => session.navigate("tasks"),
                },
              ]}
            />
            <button
              type="button"
              className="wt-tbar-btn f-mono"
              onClick={() => session.navigate("wallets/overview")}
            >
              {session.t("Wallets")} <b>{session.wallets.length}</b>
            </button>
            <button
              type="button"
              className="wt-tbar-btn f-mono"
              onClick={() => session.navigate("tasks")}
            >
              {session.t("Tasks")}{" "}
              <b>{`${dashboardData.activeTasksCount}/${session.tasks.length}`}</b>
            </button>
            <button
              type="button"
              className="wt-tbar-btn f-mono"
              onClick={() => session.navigate("news")}
            >
              {session.t("News")} <b>{session.headlines.length}</b>
            </button>
          </>
        }
        right={
          <>
            <button
              type="button"
              className="wt-tbar-btn f-mono"
              onClick={() => session.navigate("wallets/overview")}
            >
              {session.t("Portfolio")}{" "}
              <b>
                {dashboardData.totalSol == null
                  ? "—"
                  : formatSol(dashboardData.totalSol)}
              </b>
            </button>
            {dashboardData.round && (
              <button
                type="button"
                className="wt-tbar-btn f-mono"
                onClick={() => session.navigate("mine")}
              >
                <b>#{dashboardData.round.roundSlot}</b>
              </button>
            )}
          </>
        }
      />
    </div>
  );
}
