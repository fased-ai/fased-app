import { useEffect, useState } from "react";
import { WorkflowOrderReview } from "../components/tasks/WorkflowOrderReview";
import { PaperExit } from "../components/tasks/PaperExit";
import { ReflectionPanel } from "../components/tasks/ReflectionPanel";
import {
  ChevronDown,
  ChevronRight,
  Globe2,
  Link2,
  Pause,
  Pencil,
  Play,
  RefreshCw,
  Square,
  Trash2,
  X,
  Zap,
} from "../icons";
import {
  formatTaskSchedule,
  needsStepUpToActivate,
  researchNode,
  parseNodeTraces,
  parseRunRejection,
  statusPillTone,
  taskApprovalLabel,
  taskDomainLabel,
  taskEdgeConditionLabel,
  taskExecModeLabel,
  taskStatusLabel,
  type EdgeCondition,
  type ReflectionPolicy,
  type TaskDetail,
  type TaskPersona,
  type TaskRevision,
  type TaskRun,
  type UniversalTask,
} from "../tasks";
import { useUI } from "../ui-preferences";
import type { SolanaWallet } from "../wallets";

type DetailTab = "overview" | "runs" | "learning" | "logs";
type LogFilter = "all" | "warn" | "error";

function fmtTime(epochSec?: number): string {
  if (!epochSec) return "—";
  return new Date(epochSec * 1000).toLocaleTimeString([], {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

function formatCost(cost?: number) {
  return cost && Number.isSafeInteger(cost) && cost > 0
    ? "$" + (cost / 1_000_000).toFixed(cost % 10000 ? 6 : 2)
    : "";
}

function fmtUsd(microUsd?: number): string {
  if (!microUsd) return "";
  const usd = microUsd / 1_000_000;
  return `$${usd.toFixed(Math.abs(usd) < 0.01 ? 4 : 2)}`;
}

function prettyJson(raw?: string): string {
  if (!raw) return "";
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}

export function TaskRunInspector({
  task,
  allTasks,
  wallets,
  personas,
  detail,
  detailFailed,
  runningIds,
  busyId,
  reflectBusyId = "",
  onActivate,
  onPause,
  onStop,
  onRunNow,
  onEdit,
  onDelete,
  onRefresh,
  onSelectTask,
  onAddEdge,
  onDeleteEdge,
  onUpdateReflectionPolicy,
  onReflectNow,
  onApproveRevision,
  onRejectRevision,
  onRollbackRevision,
  onPublishToHub,
}: {
  task: UniversalTask | null;
  allTasks: UniversalTask[];
  wallets: SolanaWallet[];
  personas: TaskPersona[];
  detail: TaskDetail | null;
  detailFailed: boolean;
  runningIds: string[];
  busyId: string;
  reflectBusyId?: string;
  onActivate: (task: UniversalTask) => void;
  onPause: (task: UniversalTask) => void;
  onStop: (task: UniversalTask) => void;
  onRunNow: (task: UniversalTask) => void;
  onEdit: (task: UniversalTask) => void;
  onDelete: (task: UniversalTask) => void;
  onRefresh: () => void;
  onSelectTask: (id: string) => void;
  onAddEdge: (
    parentTaskId: string,
    childTaskId: string,
    condition: EdgeCondition,
  ) => Promise<void>;
  onDeleteEdge: (taskId: string, edgeId: string) => Promise<void>;
  onUpdateReflectionPolicy: (
    task: UniversalTask,
    policy: ReflectionPolicy,
  ) => Promise<void>;
  onReflectNow: (task: UniversalTask) => Promise<void>;
  onApproveRevision: (task: UniversalTask, rev: TaskRevision) => Promise<void>;
  onRejectRevision: (task: UniversalTask, rev: TaskRevision) => Promise<void>;
  onRollbackRevision: (task: UniversalTask, rev: TaskRevision) => Promise<void>;
  onPublishToHub?: (task: UniversalTask) => Promise<void>;
}) {
  const { t } = useUI();
  const [tab, setTab] = useState<DetailTab>("overview");
  const [logFilter, setLogFilter] = useState<LogFilter>("all");
  const [expandedRunId, setExpandedRunId] = useState("");
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [linking, setLinking] = useState(false);
  const [linkTargetId, setLinkTargetId] = useState("");
  const [linkCondition, setLinkCondition] =
    useState<EdgeCondition>("on_signal");
  const [linkBusy, setLinkBusy] = useState(false);

  useEffect(() => {
    setConfirmDelete(false);
    setLinking(false);
    setExpandedRunId("");
  }, [task?.id]);

  if (!task || detailFailed) {
    return (
      <section
        className="f-panel tsk-detail tsk-detail-empty"
        aria-label={t("Task details")}
      >
        {detailFailed ? (
          <>
            <p role="alert">{t("Task details unavailable")}</p>
            <button type="button" className="wt-btn-soft" onClick={onRefresh}>
              {t("Retry")}
            </button>
          </>
        ) : (
          <p>
            {t(
              "Select a task to view details, run history, and activity logs.",
            )}
          </p>
        )}
      </section>
    );
  }

  const busy = busyId === task.id || runningIds.includes(task.id);
  const runs = detail?.runs ?? [];
  function unconfirmedCost(run: TaskRun) {
    if (run.status !== "uncertain") return null;
    const amount = formatCost(run.costMicroUsd);
    return (
      <strong className="f-pill is-warn">
        {t("Cost unconfirmed")}
        {amount && (
          <>
            {" "}
            · {t("Recorded amount")} {amount}
          </>
        )}
      </strong>
    );
  }
  const logs = detail?.logs ?? [];
  const edges = detail?.edges ?? [];
  const revisions = detail?.revisions ?? [];
  const reflections = detail?.reflections ?? [];
  const lessons = detail?.lessons ?? [];
  const learningCount =
    revisions.filter((r) => r.status === "proposed").length + lessons.length;

  const filteredLogs = logs.filter((entry) => {
    const lvl = (entry.level || "").toLowerCase();
    if (logFilter === "warn") return lvl === "warn" || lvl === "warning";
    if (logFilter === "error") return lvl === "error";
    return true;
  });

  const taskMap = new Map(allTasks.map((item) => [item.id, item]));
  const otherTasks = allTasks.filter((item) => item.id !== task.id);

  const walletMatch = task.executionBinding?.walletHandle
    ? wallets.find(
        (w) =>
          w.handle === task.executionBinding.walletHandle ||
          `@wallet:${w.id}` === task.executionBinding.walletHandle ||
          w.id === task.executionBinding.walletHandle,
      )
    : undefined;
  const bindingDisplay =
    walletMatch?.name ||
    [task.executionBinding?.venue, task.executionBinding?.symbol]
      .filter(Boolean)
      .join(" · ") ||
    task.executionBinding?.walletHandle;

  const personaMatch = task.attachments?.personaId
    ? personas.find((p) => p.id === task.attachments.personaId)
    : undefined;
  const roleStrategyDisplay = [
    personaMatch?.name || task.attachments?.personaId,
    task.attachments?.strategyId,
  ]
    .filter(Boolean)
    .join(" · ");

  async function submitLink() {
    if (!task || !linkTargetId) return;
    setLinkBusy(true);
    try {
      await onAddEdge(task.id, linkTargetId, linkCondition);
      setLinking(false);
      setLinkTargetId("");
    } finally {
      setLinkBusy(false);
    }
  }

  return (
    <section className="f-panel tsk-detail" aria-label={t("Task details")}>
      <header className="tsk-hero">
        <div className="tsk-hero-main">
          <div className="tsk-hero-title-row">
            <span
              className={`tsk-dot ${statusPillTone(task.status)}`}
              aria-hidden="true"
            />
            <h2>{task.name}</h2>
          </div>
          <div className="tsk-hero-pills">
            <span className={`f-pill ${statusPillTone(task.status)}`}>
              {t(taskStatusLabel(task.status))}
            </span>
            <span className="f-pill">
              {t(taskDomainLabel(task.goalDomain))}
            </span>
            <span className="f-pill">
              {t(taskExecModeLabel(task.execMode))}
            </span>
            <span className="f-pill">
              {t(taskApprovalLabel(task.approvalPolicy))}
            </span>
            {task.tainted && (
              <span className="f-pill is-warn">{t("External input")}</span>
            )}
          </div>
        </div>

        <div className="tsk-hero-actions">
          <button
            type="button"
            className="wt-btn-soft"
            aria-label={t("Run now")}
            disabled={
              busy ||
              task.status === "killed" ||
              (task.status !== "draft" &&
                task.workflowGraph?.nodes.some(researchNode))
            }
            onClick={() => onRunNow(task)}
          >
            <Zap size={13} aria-hidden="true" />
            <span>{t("Run now")}</span>
          </button>

          {task.status === "active" ? (
            <button
              type="button"
              className="f-icon-btn"
              aria-label={t("Pause")}
              title={t("Pause")}
              disabled={busy}
              onClick={() => onPause(task)}
            >
              <Pause size={14} aria-hidden="true" />
            </button>
          ) : (
            <button
              type="button"
              className="f-icon-btn"
              aria-label={t("Activate")}
              title={
                needsStepUpToActivate(task)
                  ? t("Activate (requires confirmation)")
                  : t("Activate")
              }
              disabled={busy}
              onClick={() => onActivate(task)}
            >
              <Play size={14} aria-hidden="true" />
            </button>
          )}

          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Edit task")}
            title={t("Edit task")}
            disabled={busy}
            onClick={() => onEdit(task)}
          >
            <Pencil size={13} aria-hidden="true" />
          </button>

          {onPublishToHub && (
            <button
              type="button"
              className="f-icon-btn"
              aria-label={t("Publish to Hub")}
              title={t("Publish to Hub")}
              disabled={busy}
              onClick={() => void onPublishToHub(task)}
            >
              <Globe2 size={13} aria-hidden="true" />
            </button>
          )}

          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Stop")}
            title={t("Stop")}
            disabled={busyId === task.id || task.status === "stopped"}
            onClick={() => onStop(task)}
          >
            <Square size={13} aria-hidden="true" />
          </button>

          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Refresh")}
            title={t("Refresh")}
            disabled={busy}
            onClick={onRefresh}
          >
            <RefreshCw size={14} aria-hidden="true" />
          </button>

          {confirmDelete ? (
            <span className="tsk-inline-confirm">
              <button
                type="button"
                className="wt-btn-soft is-danger"
                disabled={busy}
                onClick={() => {
                  setConfirmDelete(false);
                  onDelete(task);
                }}
              >
                {t("Confirm delete")}
              </button>
              <button
                type="button"
                className="f-icon-btn"
                aria-label={t("Cancel")}
                onClick={() => setConfirmDelete(false)}
              >
                <X size={13} aria-hidden="true" />
              </button>
            </span>
          ) : (
            <button
              type="button"
              className="f-icon-btn"
              aria-label={t("Delete task")}
              title={t("Delete task")}
              disabled={busy}
              onClick={() => setConfirmDelete(true)}
            >
              <Trash2 size={14} aria-hidden="true" />
            </button>
          )}
        </div>
      </header>

      {task.executionBinding?.cluster === "testnet" &&
        task.status === "active" &&
        runs[0]?.status === "pending_approval" &&
        runs[0].taskId === task.id &&
        task.workflowGraph?.nodes.some(
          (n) => n.subtype === "trade_order" && n.config?.evidenceTask,
        ) && (
          <WorkflowOrderReview
            key={runs[0].id}
            task={task}
            run={runs[0]}
            refresh={onRefresh}
          />
        )}
      <div className="f-tabs tsk-detail-tabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={tab === "overview"}
          onClick={() => setTab("overview")}
        >
          {t("Overview")}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={tab === "runs"}
          onClick={() => setTab("runs")}
        >
          {t("Runs")} <span className="f-tab-count">{runs.length}</span>
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={tab === "learning"}
          onClick={() => setTab("learning")}
        >
          {t("Learning")}{" "}
          {learningCount > 0 && (
            <span className="f-tab-count">{learningCount}</span>
          )}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={tab === "logs"}
          onClick={() => setTab("logs")}
        >
          {t("Activity Log")} <span className="f-tab-count">{logs.length}</span>
        </button>
      </div>

      <div className="tsk-detail-body">
        {tab === "overview" && (
          <div className="tsk-overview-stack">
            <div className="tsk-kpi-strip">
              <div className="f-kpi-tile">
                <span>{t("Schedule")}</span>
                <strong className="f-mono">{formatTaskSchedule(task)}</strong>
              </div>
              <div className="f-kpi-tile">
                <span>{t("Runs / Errors")}</span>
                <strong className="f-mono">
                  {task.runCount} / {task.errorCount}
                </strong>
              </div>
              {bindingDisplay && (
                <div className="f-kpi-tile">
                  <span>{t("Wallet / Market")}</span>
                  <strong>{bindingDisplay}</strong>
                </div>
              )}
              {roleStrategyDisplay && (
                <div className="f-kpi-tile">
                  <span>{t("Role / Strategy")}</span>
                  <strong>{roleStrategyDisplay}</strong>
                </div>
              )}
            </div>

            {task.lastError && (
              <div
                className={
                  task.status === "paused" || task.status === "stopped"
                    ? "tsk-note"
                    : "tsk-error"
                }
                role="status"
              >
                {task.lastError}
              </div>
            )}

            {(edges.length > 0 || otherTasks.length > 0) && (
              <div className="tsk-section">
                <div className="tsk-section-head">
                  <h3>{t("Connected Steps")}</h3>
                  {otherTasks.length > 0 && !linking && (
                    <button
                      type="button"
                      className="tsk-chip"
                      onClick={() => {
                        setLinkTargetId(otherTasks[0]?.id ?? "");
                        setLinking(true);
                      }}
                    >
                      <Link2 size={12} aria-hidden="true" />
                      <span>{t("Link step")}</span>
                    </button>
                  )}
                </div>

                {linking && (
                  <div className="tsk-link-form">
                    <select
                      aria-label={t("Next task")}
                      value={linkTargetId}
                      onChange={(e) => setLinkTargetId(e.target.value)}
                    >
                      {otherTasks.map((item) => (
                        <option key={item.id} value={item.id}>
                          {item.name}
                        </option>
                      ))}
                    </select>
                    <select
                      aria-label={t("Trigger condition")}
                      value={linkCondition}
                      onChange={(e) =>
                        setLinkCondition(e.target.value as EdgeCondition)
                      }
                    >
                      <option value="on_signal">
                        {t("When signal fires")}
                      </option>
                      <option value="on_success">{t("On success")}</option>
                      <option value="on_threshold">{t("On threshold")}</option>
                      <option value="on_failure">{t("On failure")}</option>
                      <option value="always">{t("Always")}</option>
                    </select>
                    <button
                      type="button"
                      className="wt-btn-rose-sm"
                      disabled={linkBusy || !linkTargetId}
                      onClick={() => void submitLink()}
                    >
                      {t("Add")}
                    </button>
                    <button
                      type="button"
                      className="f-icon-btn"
                      aria-label={t("Cancel")}
                      onClick={() => setLinking(false)}
                    >
                      <X size={13} aria-hidden="true" />
                    </button>
                  </div>
                )}

                {edges.length > 0 && (
                  <div className="f-table">
                    {edges.map((edge) => {
                      const isOutgoing = edge.parentTaskId === task.id;
                      const peerId = isOutgoing
                        ? edge.childTaskId
                        : edge.parentTaskId;
                      const peerName = taskMap.get(peerId)?.name ?? peerId;
                      return (
                        <div key={edge.id} className="f-row tsk-edge-row">
                          <button
                            type="button"
                            className="tsk-edge-jump"
                            onClick={() => onSelectTask(peerId)}
                          >
                            <span className="tsk-edge-dir">
                              {isOutgoing ? "→" : "←"}
                            </span>
                            <strong>{peerName}</strong>
                          </button>
                          <div className="tsk-edge-meta">
                            <span className="f-pill">
                              {t(taskEdgeConditionLabel(edge.condition))}
                            </span>
                            <button
                              type="button"
                              className="f-icon-btn"
                              aria-label={`${t("Remove link")}: ${peerName}`}
                              onClick={() =>
                                void onDeleteEdge(task.id, edge.id)
                              }
                            >
                              <X size={12} aria-hidden="true" />
                            </button>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            )}

            {runs.length > 0 && (
              <div className="tsk-section">
                <div className="tsk-section-head">
                  <h3>{t("Latest Run")}</h3>
                  <button
                    type="button"
                    className="tsk-text-link"
                    onClick={() => setTab("runs")}
                  >
                    {t("View all")}
                  </button>
                </div>
                <div className="tsk-latest-run">
                  <span className={`f-pill ${statusPillTone(runs[0].status)}`}>
                    {t(taskStatusLabel(runs[0].status))}
                  </span>
                  {(() => {
                    const rej = parseRunRejection(runs[0].resultJson);
                    if (!rej) return null;
                    return (
                      <span className="f-pill is-warn f-mono">{rej.code}</span>
                    );
                  })()}
                  {unconfirmedCost(runs[0])}
                  {runs[0].status !== "completed" && (
                    <span className="tsk-run-summary">
                      {runs[0].decisionSummary || runs[0].actionTaken}
                    </span>
                  )}
                  <span className="f-mono tsk-run-time">
                    {fmtTime(runs[0].finishedAt || runs[0].startedAt)}
                  </span>
                </div>
              </div>
            )}
            <details key={task.id} className="tsk-section">
              <summary>{t("Details")}</summary>
              <span>
                {t("Revision")} {task.activeRevision ?? 1}
              </span>
              {task.goalObjective && (
                <p className="tsk-hero-objective">{task.goalObjective}</p>
              )}
            </details>
          </div>
        )}

        {tab === "runs" && (
          <div className="tsk-runs-pane">
            {runs.length === 0 ? (
              <p className="tsk-muted-empty">{t("No executions yet.")}</p>
            ) : (
              <div className="f-table">
                {runs.slice(0, 25).map((run) => {
                  const open = expandedRunId === run.id;
                  const costLabel =
                    run.status === "uncertain"
                      ? ""
                      : formatCost(run.costMicroUsd);
                  const pnlLabel = fmtUsd(run.pnlMicroUsd);
                  const rejection = parseRunRejection(run.resultJson);
                  return (
                    <div key={run.id} className="f-row tsk-run-item">
                      <button
                        type="button"
                        className="tsk-run-toggle"
                        aria-expanded={open}
                        onClick={() => setExpandedRunId(open ? "" : run.id)}
                      >
                        <div className="tsk-run-top">
                          {open ? (
                            <ChevronDown size={13} aria-hidden="true" />
                          ) : (
                            <ChevronRight size={13} aria-hidden="true" />
                          )}
                          <span
                            className={`f-pill ${statusPillTone(run.status)}`}
                          >
                            {t(taskStatusLabel(run.status))}
                          </span>
                          {rejection && (
                            <span className="f-pill is-warn f-mono">
                              {rejection.code}
                            </span>
                          )}
                          <span className="tsk-run-summary">
                            {unconfirmedCost(run)}
                            {run.decisionSummary ||
                              run.actionTaken ||
                              run.triggerSource}
                          </span>
                          <span className="f-mono tsk-run-time">
                            {run.durationMs}ms ·{" "}
                            {fmtTime(run.finishedAt || run.startedAt)}
                          </span>
                        </div>
                      </button>

                      {open && (
                        <div className="tsk-run-expand">
                          {rejection && (
                            <div className="tsk-rejection-banner">
                              <span className="f-pill is-warn f-mono">
                                {rejection.code}
                              </span>
                              <span className="tsk-rejection-text">
                                {rejection.reason}
                              </span>
                            </div>
                          )}
                          {run.decisionSummary &&
                            run.decisionSummary !== rejection?.reason && (
                              <p className="tsk-run-full-summary">
                                {run.decisionSummary}
                              </p>
                            )}
                          {run.error && (
                            <div className="tsk-error">{run.error}</div>
                          )}
                          <div className="tsk-run-metrics f-mono">
                            <span>
                              {t("Trigger")}: {run.triggerSource}
                            </span>
                            {(run.tokensIn || run.tokensOut) && (
                              <span>
                                {t("Tokens")}: {run.tokensIn ?? 0} in /{" "}
                                {run.tokensOut ?? 0} out
                              </span>
                            )}
                            {costLabel && (
                              <span>
                                {t("Cost")}: {costLabel}
                              </span>
                            )}
                            {pnlLabel && (
                              <span>
                                {t("PnL")}: {pnlLabel}
                              </span>
                            )}
                          </div>
                          {(() => {
                            const traces = parseNodeTraces(run.resultJson);
                            if (traces.length === 0) return null;
                            return (
                              <div className="tsk-run-traces">
                                <span className="tsk-learn-label">
                                  {t("Node traces")}
                                </span>
                                <div className="tsk-trace-list">
                                  {traces.map((tr) => (
                                    <div
                                      key={tr.nodeId}
                                      className="tsk-trace-row"
                                    >
                                      <span
                                        className={`f-pill ${tr.status === "completed" ? "is-ok" : tr.status === "failed" ? "is-danger" : "is-warn"}`}
                                      >
                                        {tr.label} · {tr.durationMs}ms
                                      </span>
                                      {tr.summary && (
                                        <span className="tsk-trace-summary">
                                          {tr.summary}
                                        </span>
                                      )}
                                    </div>
                                  ))}
                                </div>
                              </div>
                            );
                          })()}
                          {run.resultJson && (
                            <ResearchResults run={run} raw={run.resultJson} />
                          )}
                          {run.resultJson && (
                            <pre className="tsk-run-json f-mono">
                              {prettyJson(run.resultJson)}
                            </pre>
                          )}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        )}

        {tab === "learning" && (
          <ReflectionPanel
            task={task}
            revisions={revisions}
            reflections={reflections}
            lessons={lessons}
            busy={busy}
            reflectBusy={reflectBusyId === task.id}
            onUpdatePolicy={onUpdateReflectionPolicy}
            onReflectNow={onReflectNow}
            onApproveRevision={onApproveRevision}
            onRejectRevision={onRejectRevision}
            onRollbackRevision={onRollbackRevision}
          />
        )}

        {tab === "logs" && (
          <div className="tsk-logs-pane">
            <div
              className="f-chip-group tsk-log-filters"
              role="group"
              aria-label={t("Log level")}
            >
              {(["all", "warn", "error"] as LogFilter[]).map((lvl) => (
                <button
                  key={lvl}
                  type="button"
                  aria-pressed={logFilter === lvl}
                  className={`tsk-chip ${logFilter === lvl ? "is-selected" : ""}`}
                  onClick={() => setLogFilter(lvl)}
                >
                  {t(
                    lvl === "all"
                      ? "All"
                      : lvl === "warn"
                        ? "Warnings"
                        : "Errors",
                  )}
                </button>
              ))}
            </div>

            {filteredLogs.length === 0 ? (
              <p className="tsk-muted-empty">{t("No log entries yet.")}</p>
            ) : (
              <div className="tsk-log-stream f-mono">
                {filteredLogs.slice(0, 60).map((entry) => (
                  <div key={entry.id} className="tsk-log-line">
                    <span className="tsk-log-ts">
                      {fmtTime(entry.timestamp)}
                    </span>
                    <span className={`tsk-log-lvl is-${entry.level}`}>
                      {entry.level}
                    </span>
                    <span className="tsk-log-stage">{entry.stage}</span>
                    <span className="tsk-log-msg">{entry.message}</span>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
      </div>
    </section>
  );
}

function ResearchResults({ raw, run }: { raw: string; run: TaskRun }) {
  const { t } = useUI();
  let data;
  try {
    data = JSON.parse(raw)?.research;
  } catch {
    return null;
  }
  if (!data || typeof data !== "object") return null;
  return (
    <>
      {Object.keys(data).map((id) => {
        const row = data[id],
          r = row?.result;
        if (
          typeof r?.text !== "string" ||
          !Array.isArray(r.sources) ||
          !Array.isArray(row.evidence)
        )
          return null;
        return (
          <section key={id}>
            <strong>
              {String(row.kind)} · {String(row.model)} ·{" "}
              {r.abstain ? t("Abstained") : t("Research only")}
            </strong>
            <p>{r.text}</p>
            {row.kind === "classification" && !r.abstain && (
              <PaperExit key={run.id} run={run} direction={r.signal} />
            )}
            {typeof r.alternative === "string" && (
              <p>
                {t("Alternative")} · {r.alternative}
              </p>
            )}
            {typeof r.uncertainty === "string" && (
              <p>
                {t("Uncertainty")} · {r.uncertainty}
              </p>
            )}
            {typeof r.confidence === "number" && (
              <p>
                {String(r.signal)} · {Math.round(100 * r.confidence)}%{" "}
                {t("confidence")}
              </p>
            )}
            <small>
              {t("Valid until")}{" "}
              {new Date(Number(row.expiresAt) * 1000).toLocaleString()}
            </small>
            <ul>
              {r.sources.map((index: number) => {
                const source = row.evidence[index - 1];
                return (
                  source && (
                    <li key={index}>
                      {String(source.source)} · {String(source.text)} ·{" "}
                      {new Date(
                        Number(source.observedAt) * 1000,
                      ).toLocaleString()}
                    </li>
                  )
                );
              })}
            </ul>
          </section>
        );
      })}
    </>
  );
}
