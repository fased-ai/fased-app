import type { DashboardData } from "./useDashboardData";
import type { DashboardSession } from "./useDashboardSession";
import type { OverviewLayout } from "./useOverviewLayout";
import {
  LayoutDashboard,
  Plus,
  RefreshCw,
  Shield,
  Wallet,
  X,
  Zap,
} from "../../icons";
import { TerminalTemplatesPopover } from "../../components/terminal/TerminalTemplatesPopover";
import { OverviewPaneIcon } from "../../components/overview/OverviewTerminalGrid";
import {
  OVERVIEW_PANE_CATALOG,
  OVERVIEW_PANE_GROUPS,
  OVERVIEW_TEMPLATES,
} from "../../components/overview/overview-templates";
import { formatCurrencyUSD } from "../../quantlab-desk";
import { formatSol, formatUsdPrice, formatCountdown } from "./view";
export function DashboardToolbar({
  dashboardData,
  session,
  overviewLayout,
}: {
  dashboardData: DashboardData;
  session: DashboardSession;
  overviewLayout: OverviewLayout;
}) {
  return (
    <>
      <header className="wt-subbar dash-topbar">
        <div className="wt-subbar-left dash-subbar-left">
          {dashboardData.emergencyTripped && (
            <button
              type="button"
              className="dash-alert-pill"
              disabled={dashboardData.controlDisabled}
              onClick={() => void dashboardData.toggleAutomationState()}
            >
              <Shield size={12} aria-hidden="true" />
              <span>{session.t("Emergency Stop")}</span>
              <strong>{session.t("Resume")}</strong>
            </button>
          )}

          <section className="dash-kpis" aria-label={session.t("Status")}>
            <button
              type="button"
              className="dash-kpi"
              data-kpi="portfolio"
              onClick={() => session.navigate("wallets/overview")}
            >
              <span className="dash-kpi-label">{session.t("Portfolio")}</span>
              <strong className="dash-kpi-value mono">
                {dashboardData.totalSol == null
                  ? "—"
                  : formatSol(dashboardData.totalSol)}
              </strong>
              <small className="dash-kpi-sub mono">
                {session.t("Live")} · {dashboardData.liveWalletCount}
              </small>
            </button>

            <button
              type="button"
              className="dash-kpi"
              data-kpi="mining"
              onClick={() => session.navigate("mine")}
            >
              <span className="dash-kpi-label">{session.t("WEN Mining")}</span>
              <strong className="dash-kpi-value mono">
                {dashboardData.round
                  ? dashboardData.round.markPriceUsd > 0
                    ? formatUsdPrice(dashboardData.round.markPriceUsd)
                    : `#${dashboardData.round.roundSlot}`
                  : "—"}
              </strong>
              {dashboardData.round && (
                <small className="dash-kpi-sub mono">
                  {dashboardData.round.markPriceUsd > 0
                    ? `#${dashboardData.round.roundSlot} · ${formatCountdown(dashboardData.round.remainingSec)}`
                    : `${formatCountdown(dashboardData.round.remainingSec)} · ${formatSol(dashboardData.round.totalPoolSol)}`}
                </small>
              )}
            </button>

            <button
              type="button"
              className="dash-kpi"
              data-kpi="trading"
              onClick={() => session.navigate("trade")}
            >
              <span className="dash-kpi-label">{session.t("Trading")}</span>
              <strong className="dash-kpi-value mono">
                {session.tradeSnap?.activeCount ?? "—"}
              </strong>
              {(dashboardData.runningBotsCount > 0 ||
                dashboardData.totalUnrealizedPnl != null) && (
                <small className="dash-kpi-sub mono">
                  {dashboardData.runningBotsCount > 0
                    ? `${session.t("Running strategies")} · ${dashboardData.runningBotsCount}`
                    : dashboardData.totalUnrealizedPnl == null
                      ? "—"
                      : formatCurrencyUSD(dashboardData.totalUnrealizedPnl)}
                </small>
              )}
            </button>

            <button
              type="button"
              className="dash-kpi"
              data-kpi="automation"
              onClick={() => session.navigate("tasks")}
            >
              <span className="dash-kpi-label">{session.t("Tasks")}</span>
              <strong className="dash-kpi-value mono">
                {`${dashboardData.activeTasksCount}/${session.tasks.length}`}
              </strong>
              {session.unreadAlerts > 0 && (
                <small className="dash-kpi-sub mono">
                  {session.t("{count} unread", {
                    count: session.unreadAlerts,
                  })}
                </small>
              )}
            </button>
          </section>
        </div>

        <div className="wt-subbar-actions dash-head-actions">
          <div ref={overviewLayout.templatesMenuRef} className="ov-menu-wrap">
            <button
              type="button"
              className={`wt-icon-btn ${overviewLayout.templatesOpen ? "is-active" : ""}`}
              data-testid="overview-templates-btn"
              title={`${session.t("Templates")}: ${session.t(overviewLayout.activeTemplate.name)}`}
              aria-label={`${session.t("Templates")}: ${session.t(overviewLayout.activeTemplate.name)}`}
              aria-expanded={overviewLayout.templatesOpen}
              onClick={() => {
                overviewLayout.setTemplatesOpen((v) => !v);
                overviewLayout.setAddPaneOpen(false);
              }}
            >
              <LayoutDashboard size={14} aria-hidden="true" />
            </button>
            {overviewLayout.templatesOpen && (
              <TerminalTemplatesPopover
                t={session.t}
                menuTestId="overview-templates-menu"
                resetTestId="overview-reset-layout-btn"
                customListTestId="overview-custom-templates-list"
                saveBtnTestId="overview-save-template-btn"
                saveInputTestId="overview-save-template-input"
                saveSubmitTestId="overview-save-template-submit"
                defaultCustomName={`${session.t(overviewLayout.activeTemplate.name)} Custom`}
                builtIn={OVERVIEW_TEMPLATES.map((tpl) => ({
                  id: tpl.id,
                  label: session.t(tpl.name),
                  description: session.t(tpl.description),
                  active: overviewLayout.wsState.activeTemplateId === tpl.id,
                  testId: `overview-template-${tpl.id}`,
                }))}
                customTemplates={overviewLayout.wsState.customTemplates.map(
                  (tpl) => ({
                    id: tpl.id,
                    name: tpl.name,
                    meta: `${tpl.panes.length} ${session.t("panes")}`,
                    testId: `overview-custom-template-${tpl.id}`,
                    deleteTestId: `overview-delete-template-${tpl.id}`,
                  }),
                )}
                onSelectBuiltIn={overviewLayout.handleSelectBuiltInTemplate}
                onResetLayout={overviewLayout.handleResetLayout}
                onApplyCustomTemplate={overviewLayout.handleApplyCustomTemplate}
                onDeleteCustomTemplate={
                  overviewLayout.handleDeleteCustomTemplate
                }
                onSaveCustomTemplate={overviewLayout.handleSaveCustomTemplate}
              />
            )}
          </div>

          <div ref={overviewLayout.addPaneMenuRef} className="ov-menu-wrap">
            <button
              type="button"
              className={`wt-icon-btn ${overviewLayout.addPaneOpen ? "is-active" : ""}`}
              data-testid="overview-add-pane-btn"
              title={session.t("Add Pane")}
              aria-label={session.t("Add Pane")}
              aria-expanded={overviewLayout.addPaneOpen}
              onClick={() => {
                overviewLayout.setAddPaneOpen((v) => !v);
                overviewLayout.setTemplatesOpen(false);
              }}
            >
              <Plus size={14} aria-hidden="true" />
            </button>
            {overviewLayout.addPaneOpen && (
              <div
                className="ov-addpane-drawer"
                data-testid="overview-add-pane-drawer"
              >
                <div className="ov-pop-head">
                  <strong>{session.t("Add Pane")}</strong>
                  <button
                    type="button"
                    className="fased-tg-ico-btn"
                    aria-label={session.t("Close")}
                    onClick={() => overviewLayout.setAddPaneOpen(false)}
                  >
                    <X size={11} aria-hidden="true" />
                  </button>
                </div>
                <div className="ov-addpane-groups">
                  {OVERVIEW_PANE_GROUPS.map((grp) => (
                    <div key={grp.id} className="ov-addpane-grp">
                      <span className="ov-addpane-lbl">
                        {session.t(grp.label)}
                      </span>
                      <div className="ov-addpane-grid">
                        {OVERVIEW_PANE_CATALOG.filter(
                          (e) => e.group === grp.id,
                        ).map((entry) => (
                          <button
                            key={entry.kind}
                            type="button"
                            className="ov-addpane-item"
                            data-testid={`overview-add-pane-${entry.kind}`}
                            onClick={() =>
                              overviewLayout.handleAddPane(entry.kind)
                            }
                          >
                            <OverviewPaneIcon kind={entry.kind} size={12} />
                            <span>{session.t(entry.label)}</span>
                          </button>
                        ))}
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>

          <button
            type="button"
            className="wt-icon-btn"
            aria-label={session.t("Refresh")}
            title={session.t("Refresh")}
            onClick={() => {
              session.lastBalanceFetchRef.current = 0;
              dashboardData.reload();
            }}
          >
            <RefreshCw size={13} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="wt-btn-soft dash-action-btn"
            aria-label={session.t("New task")}
            title={session.t("New task")}
            onClick={() => session.navigate("tasks")}
          >
            <Zap size={13} aria-hidden="true" />
            <span>{session.t("New task")}</span>
          </button>
          <button
            type="button"
            className="wt-btn-soft dash-action-btn"
            aria-label={session.t("Add wallet")}
            title={session.t("Add wallet")}
            onClick={() => session.navigate("wallets/overview")}
          >
            <Wallet size={13} aria-hidden="true" />
            <span>{session.t("Add wallet")}</span>
          </button>
        </div>
      </header>
    </>
  );
}
