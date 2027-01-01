import { signalPreviewScript } from "../tasks";
import { ReviewRoutes } from "./AIRoles";
import { useTaskSession } from "./tasks/useTaskSession";
import { useTaskData } from "./tasks/useTaskData";
import { useTaskAuthoring } from "./tasks/useTaskAuthoring";
import { useTaskApprovals } from "./tasks/useTaskApprovals";
import { useTaskControls } from "./tasks/useTaskControls";
import { TaskLookupWarning, TaskToolbar } from "./tasks/TaskToolbar";
import { TaskPanels } from "./tasks/TaskPanels";
import { Dialog } from "../components/shared";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { StatusDotRail } from "../components/StatusDotRail";
import { StepUpModal } from "../components/wallets/StepUpModal";
import { TaskComposerModal } from "./TaskComposerModal";
import { TaskLibraryModal } from "./TaskLibraryModal";
import "./TasksWorkspace.css";
const signalLabels = {
  long: "Long",
  short: "Short",
  exit: "Exit",
  exit_long: "Exit long",
  exit_short: "Exit short",
  hold: "No signal",
} as const;

export function TasksWorkspace() {
  const session = useTaskSession();
  const { review } = session;
  const previewScript = review && signalPreviewScript(review.task);
  const taskData = useTaskData(session);
  const taskAuthoring = useTaskAuthoring(session, taskData);
  const taskApprovals = useTaskApprovals(session, taskData);
  const controls = useTaskControls(session, taskData);
  if (session.reqCore.mode !== "ready") {
    return (
      <section
        className="wt-pane-shell tsk-shell"
        aria-label={session.t("Tasks")}
      >
        <div className="f-panel tsk-empty-panel">
          <h1>{session.t("Tasks")}</h1>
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

  const profileId = session.agents.profileId || "trading-analyst";

  const autoHalted = Boolean(session.automationState?.killSwitchActive);
  const autoPaused = Boolean(session.automationState?.paused);

  return (
    <section
      className="wt-pane-shell tsk-shell"
      aria-label={session.t("Tasks")}
    >
      <h1 className="sr-only">{session.t("Tasks")}</h1>

      <TaskToolbar controls={controls} session={session} />
      <TaskLookupWarning client={session.streamClient} />
      {taskApprovals.routeReview && (
        <ReviewRoutes
          task={taskApprovals.routeReview}
          preapprove={
            taskApprovals.strict
              ? undefined
              : () => {
                  const task = taskApprovals.routeReview;
                  if (!task) return;
                  taskApprovals.setRouteReview(null);
                  session.setStepUpError("");
                  session.setStepUpTarget({ kind: "preapprove", task });
                }
          }
          close={() => taskApprovals.setRouteReview(null)}
          approve={() => {
            const task = taskApprovals.routeReview;
            taskApprovals.setRouteReview(null);
            if (task) void taskApprovals.handleActivate(task, undefined, true);
          }}
        />
      )}
      {session.stepUpTarget && (
        <StepUpModal
          inline
          mode="step_up"
          summary={[
            {
              label: session.t("Task"),
              value: session.stepUpTarget.task.name,
            },
            {
              label: session.t("Action"),
              value:
                session.stepUpTarget.kind === "approve_revision"
                  ? `${session.t("Approve revision")} v${session.stepUpTarget.revision.version}`
                  : session.stepUpTarget.kind === "preapprove"
                    ? session.t("Approve one start · up to 1 hour")
                    : session.t("Confirm activation"),
            },
          ]}
          error={session.stepUpError}
          password={session.stepUpPassword}
          confirmPassword=""
          securityPosture={session.securityPosture}
          busy={session.stepUpBusy}
          t={session.t}
          onPasswordChange={(val) => {
            session.setStepUpPassword(val);
            if (session.stepUpError) session.setStepUpError("");
          }}
          onConfirmPasswordChange={() => {}}
          onSubmit={(e) => void taskApprovals.submitStepUpPassword(e)}
          onSubmitPasskey={() => void taskApprovals.submitStepUpPasskey()}
          onClose={() => {
            session.setStepUpTarget(null);
            session.setStepUpPassword("");
            session.setStepUpError("");
          }}
        />
      )}
      {!taskApprovals.routeReview && !session.stepUpTarget && (
        <TaskPanels
          taskAuthoring={taskAuthoring}
          taskApprovals={taskApprovals}
          controls={controls}
          session={session}
          taskData={taskData}
          profileId={profileId}
        />
      )}
      <WorkspaceTelemetry
        left={
          <>
            <StatusDotRail
              items={[
                {
                  id: "automation",
                  label: session.t("Automation"),
                  tone: autoHalted ? "danger" : autoPaused ? "warn" : "ok",
                  tooltip: `${session.t("Automation")} · ${
                    autoHalted
                      ? session.t("Halted")
                      : autoPaused
                        ? session.t("Paused")
                        : session.t("Active")
                  }`,
                  alertText: autoHalted
                    ? session.t("Halted")
                    : autoPaused
                      ? session.t("Paused")
                      : undefined,
                  onClick: () => session.navigate("notifications/rules"),
                },
              ]}
            />
            <span className="wt-tbar-item f-mono">
              <b>
                {taskData.metrics.active}/{taskData.metrics.total}
              </b>{" "}
              {session.t("Active")}
            </span>
          </>
        }
        right={
          <button
            type="button"
            className="wt-tbar-btn f-mono"
            onClick={() => session.setNoticesOpen(true)}
            title={session.t("Notifications")}
          >
            {session.t("Alerts")} <b>{session.unreadAlerts}</b>
          </button>
        }
      />

      {session.composerState && (
        <TaskComposerModal
          initialMode={session.composerState.mode}
          initialTask={session.composerState.editTask ?? null}
          initialDraft={session.composerState.draft ?? null}
          libraries={session.libraries}
          internalWallets={taskData.internalWallets}
          walletClusters={session.clusters}
          evmWallets={session.evmWallets}
          venueAccounts={session.venueAccounts}
          walletBalances={taskData.walletBalances}
          onClose={() => session.setComposerState(null)}
          onCreateTask={async (input) => {
            const review =
              input.status === "active" && input.goalDomain !== "mining";
            const saved = await taskAuthoring.handleCreateTask(
              review ? { ...input, status: "draft" } : input,
            );
            if (review) await taskApprovals.handleActivate(saved);
          }}
          onUpdateTask={taskAuthoring.handleUpdateTask}
          onCreateWorkflow={taskAuthoring.handleCreateWorkflow}
        />
      )}

      {session.libraryOpen && (
        <TaskLibraryModal
          libraries={session.libraries}
          hubPackages={session.hubPackages}
          busyTemplateId={session.busyTemplateId}
          busyHubId={session.busyHubId}
          syncingHub={session.syncingHub}
          onUseTemplate={taskAuthoring.handleUseTemplate}
          onInstallHubPackage={taskAuthoring.handleInstallHubPackage}
          onForkHubPackage={taskAuthoring.handleForkHubPackage}
          onSyncLiveHub={taskAuthoring.handleSyncLiveHub}
          onClose={() => session.setLibraryOpen(false)}
        />
      )}

      {review && (
        <Dialog
          title={session.t("Review imported workflow")}
          onClose={() => session.setReview(null)}
        >
          <div className="wt-form-stack">
            <strong>{review.task.name}</strong>
            <p className="tsk-confirm-copy">{review.task.goalObjective}</p>
            <p>
              {review.task.executionBinding?.venue} ·{" "}
              {review.task.executionBinding?.symbol} · {review.task.execMode}
            </p>
            <ol>
              {review.task.workflowGraph?.nodes.map((node) => (
                <li key={node.id}>
                  {node.label} · {node.subtype}
                  {node.kind === "action" && (
                    <code> {JSON.stringify(node.config)}</code>
                  )}
                </li>
              ))}
            </ol>
            {review.error && <p role="alert">{review.error}</p>}
            {previewScript ? (
              <>
                <p id="hub-preview-scope">
                  {session.t(
                    "Signal only. Orders, notifications and reflection are skipped. This does not approve a Paper run.",
                  )}
                </p>
                <p>
                  {session.t(
                    "Install the matching Hub script and open the chart first.",
                  )}{" "}
                  <code>{previewScript}</code> ·{" "}
                  {String(
                    review.task.workflowGraph?.nodes[1].config?.interval ?? "",
                  )}
                </p>
                {review.preview && (
                  <p role="status">
                    <strong>
                      {session.t(signalLabels[review.preview.signal])}
                    </strong>{" "}
                    · {review.preview.symbol} · {review.preview.bars} ×{" "}
                    {review.preview.interval}
                  </p>
                )}
              </>
            ) : review.result ? (
              <div role="status">
                <strong>
                  {session.t("Replay")} · v{review.result.revision} ·{" "}
                  {review.result.bars} × {review.result.evidence.interval}
                </strong>
                <p>{review.result.summary}</p>
                <p>
                  {session.t(
                    "Paper uses fresh market data. This review expires in five minutes and allows one run.",
                  )}
                </p>
              </div>
            ) : (
              <p>
                {session.t(
                  "Replay uses closed candles. It cannot place orders, contact a model or activate a schedule.",
                )}
              </p>
            )}
            <div className="tsk-modal-foot">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => session.setReview(null)}
              >
                {session.t("Cancel")}
              </button>
              <button
                type="button"
                className="wt-btn-soft"
                disabled={!!session.busyId}
                aria-describedby={
                  previewScript ? "hub-preview-scope" : undefined
                }
                onClick={() =>
                  void controls.reviewPaper(review.task, review.result)
                }
              >
                {previewScript
                  ? session.t("Preview signal")
                  : review.result
                    ? session.t("Run once in Paper")
                    : session.t("Replay draft")}
              </button>
            </div>
          </div>
        </Dialog>
      )}
      {session.killConfirmOpen && (
        <Dialog
          title={session.t("Emergency Stop")}
          onClose={() => session.setKillConfirmOpen(false)}
        >
          <div className="wt-form-stack">
            <p className="tsk-confirm-copy">
              {session.t(
                "This immediately halts all active tasks, trading bots, and event triggers until you manually resume automation.",
              )}
            </p>
            <div className="tsk-modal-foot">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => session.setKillConfirmOpen(false)}
              >
                {session.t("Cancel")}
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={session.busyId === "__kill_all__"}
                onClick={() => void controls.handleEmergencyStopConfirm()}
              >
                {session.t("Stop all automation")}
              </button>
            </div>
          </div>
        </Dialog>
      )}
    </section>
  );
}
