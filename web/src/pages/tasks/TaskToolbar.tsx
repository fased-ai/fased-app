import { useEffect, useState } from "react";
import { useUI } from "../../ui-preferences";
import type { TaskControls } from "./useTaskControls";
import type { TaskSession } from "./useTaskSession";
import { Layers, Plus, Settings, Shield } from "../../icons";
export function TaskToolbar({
  controls,
  session,
}: {
  controls: TaskControls;
  session: TaskSession;
}) {
  return (
    <>
      <header className="wt-subbar tsk-subbar">
        <div className="wt-subbar-left">
          <div
            className="wt-subbar-nav"
            role="tablist"
            aria-label={session.t("Tasks sections")}
          >
            <button
              type="button"
              role="tab"
              aria-selected={session.activeTab === "tasks"}
              className={`wt-subbar-tab ${session.activeTab === "tasks" ? "is-active" : ""}`}
              onClick={() => session.setActiveTab("tasks")}
            >
              {session.t("Tasks")}
              <span className="f-tab-count">{session.tasks.length}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={session.activeTab === "triggers"}
              className={`wt-subbar-tab ${session.activeTab === "triggers" ? "is-active" : ""}`}
              onClick={() => session.setActiveTab("triggers")}
            >
              {session.t("Triggers")}
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={session.activeTab === "alerts"}
              className={`wt-subbar-tab ${session.activeTab === "alerts" ? "is-active" : ""}`}
              onClick={() => session.setActiveTab("alerts")}
            >
              {session.t("Alerts")}
              {session.unreadAlerts > 0 && (
                <span className="f-tab-count is-alert">
                  {session.unreadAlerts}
                </span>
              )}
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={session.activeTab === "workflows"}
              className={`wt-subbar-tab ${session.activeTab === "workflows" ? "is-active" : ""}`}
              onClick={() => session.setActiveTab("workflows")}
            >
              {session.t("Workflows")}
            </button>
          </div>
        </div>

        <div className="wt-subbar-actions tsk-subbar-actions">
          {session.drawdownStatus &&
            (session.drawdownStatus.enabled ||
              session.drawdownStatus.tripped) && (
              <div
                className={`tsk-dd-pill ${session.drawdownStatus.tripped ? "is-tripped" : ""}`}
                data-testid="tasks-drawdown-badge"
                title={
                  session.drawdownStatus.trippedReason ||
                  `${session.t("Portfolio drawdown")}: -${session.drawdownStatus.drawdownPct.toFixed(2)}%`
                }
              >
                <span className="mono">
                  {session.drawdownStatus.tripped
                    ? `${session.t("Breaker tripped")} (-${session.drawdownStatus.drawdownPct.toFixed(1)}%)`
                    : `${session.t("DD")} -${session.drawdownStatus.drawdownPct.toFixed(1)}% / ${session.drawdownStatus.maxDailyDrawdownPct.toFixed(0)}%`}
                </span>
                {session.drawdownStatus.tripped && (
                  <button
                    type="button"
                    className="trade-mini-btn"
                    data-testid="tasks-drawdown-reset-btn"
                    disabled={session.resettingDd}
                    onClick={() => void controls.handleResetTasksDrawdown()}
                  >
                    {session.t("Reset")}
                  </button>
                )}
              </div>
            )}
          <button
            type="button"
            className="f-icon-btn"
            aria-label={session.t("Templates")}
            title={session.t("Templates, Roles & Skills")}
            onClick={() => session.setLibraryOpen(true)}
          >
            <Layers size={14} aria-hidden="true" />
          </button>

          <button
            type="button"
            className="f-icon-btn"
            aria-label={session.t("Notification settings")}
            title={session.t("Notification settings")}
            onClick={() => session.navigate("notifications/rules")}
          >
            <Settings size={14} aria-hidden="true" />
          </button>

          {session.activeTab !== "triggers" &&
            session.activeTab !== "alerts" && (
              <button
                type="button"
                className="wt-btn-soft tsk-stop-btn"
                disabled={session.busyId === "__kill_all__"}
                onClick={() => session.setKillConfirmOpen(true)}
              >
                <Shield size={13} aria-hidden="true" />
                <span>{session.t("Emergency Stop")}</span>
              </button>
            )}

          <button
            type="button"
            className="wt-btn-rose-sm"
            onClick={() => {
              if (session.activeTab === "triggers") {
                session.setTriggerCreateOpen(true);
              } else if (session.activeTab === "workflows") {
                session.setComposerState({ mode: "workflow" });
              } else {
                session.setComposerState({ mode: "single" });
              }
            }}
          >
            <Plus size={14} aria-hidden="true" />
            <span>
              {session.activeTab === "triggers"
                ? session.t("New Trigger")
                : session.activeTab === "workflows"
                  ? session.t("New Workflow")
                  : session.t("New Task")}
            </span>
          </button>
        </div>
      </header>
    </>
  );
}

type LookupGap = "limited" | "withheld" | null;
export function lookupWarning(previous: LookupGap, detail: unknown): LookupGap {
  if (!detail || typeof detail !== "object" || !("taskLookupGap" in detail))
    return previous;
  if (detail.taskLookupGap === "limited") return "limited";
  return detail.taskLookupGap === "withheld"
    ? (previous ?? "withheld")
    : previous;
}
export function TaskGapAlert({
  gap,
  dismiss,
}: {
  gap: LookupGap;
  dismiss: () => void;
}) {
  const { t } = useUI();
  if (!gap) return null;
  return (
    <div role="alert" className="wt-subbar">
      <span>
        {gap === "limited"
          ? t(
              "A task event was missed. Replay protection is limited. Check activity before retrying.",
            )
          : t("A task event was missed. Refresh the source before acting.")}
      </span>
      <button type="button" onClick={dismiss}>
        {t("Dismiss")}
      </button>
    </div>
  );
}

export function TaskLookupWarning({
  client,
}: {
  client: TaskSession["streamClient"];
}) {
  const [gap, setGap] = useState<LookupGap>(null);
  useEffect(() => {
    setGap(null);
    const receive = (event: Event) => {
      const detail = (event as CustomEvent<unknown>).detail;
      setGap((previous) => lookupWarning(previous, detail));
    };
    window.addEventListener("fased:workspace-refresh", receive);
    return () => window.removeEventListener("fased:workspace-refresh", receive);
  }, [client]);
  return <TaskGapAlert gap={gap} dismiss={() => setGap(null)} />;
}
