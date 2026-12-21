import { Check, RotateCcw, ShieldCheck, Sparkles, X } from "../../icons";
import type {
  ReflectionPolicy,
  TaskLesson,
  TaskReflection,
  TaskRevision,
  UniversalTask,
} from "../../tasks";
import { useUI } from "../../ui-preferences";

function fmtUsdSigned(microUsd: number): string {
  const usd = microUsd / 1_000_000;
  const sign = usd > 0 ? "+" : usd < 0 ? "-" : "";
  const abs = Math.abs(usd);
  return `${sign}$${abs.toFixed(abs < 0.01 && abs > 0 ? 4 : 2)}`;
}

function fmtShortTime(epochSec?: number): string {
  if (!epochSec) return "—";
  return new Date(epochSec * 1000).toLocaleTimeString([], {
    hour: "2-digit",
    minute: "2-digit",
  });
}

function revisionStatusLabel(status: string): string {
  switch (status) {
    case "proposed":
      return "Proposed";
    case "active":
      return "Active";
    case "rejected":
      return "Rejected";
    case "rolled_back":
      return "Rolled back";
    case "superseded":
      return "Superseded";
    default:
      return status;
  }
}

function revisionTone(status: string): "is-ok" | "is-warn" | "is-danger" | "" {
  if (status === "active") return "is-ok";
  if (status === "proposed") return "is-warn";
  if (status === "rejected" || status === "rolled_back") return "is-danger";
  return "";
}

function severityTone(
  severity: string,
): "is-ok" | "is-warn" | "is-danger" | "" {
  if (severity === "critical") return "is-danger";
  if (severity === "warn" || severity === "warning") return "is-warn";
  return "";
}

export function ReflectionPanel({
  task,
  revisions,
  reflections,
  lessons,
  busy = false,
  reflectBusy = false,
  onUpdatePolicy,
  onReflectNow,
  onApproveRevision,
  onRejectRevision,
  onRollbackRevision,
}: {
  task: UniversalTask;
  revisions: TaskRevision[];
  reflections: TaskReflection[];
  lessons: TaskLesson[];
  busy?: boolean;
  reflectBusy?: boolean;
  onUpdatePolicy: (
    task: UniversalTask,
    policy: ReflectionPolicy,
  ) => Promise<void>;
  onReflectNow: (task: UniversalTask) => Promise<void>;
  onApproveRevision: (task: UniversalTask, rev: TaskRevision) => Promise<void>;
  onRejectRevision: (task: UniversalTask, rev: TaskRevision) => Promise<void>;
  onRollbackRevision: (task: UniversalTask, rev: TaskRevision) => Promise<void>;
}) {
  const { t } = useUI();

  const policy: ReflectionPolicy = {
    enabled: Boolean(task.reflectionPolicy?.enabled),
    cadenceRuns: task.reflectionPolicy?.cadenceRuns || 5,
    minRunsForEval: task.reflectionPolicy?.minRunsForEval || 3,
    autoPromote:
      task.goalDomain === "mining" &&
      Boolean(task.reflectionPolicy?.autoPromote),
    maxDrawdownPct: task.reflectionPolicy?.maxDrawdownPct || 15,
    validationMode:
      task.reflectionPolicy?.validationMode ||
      (task.goalDomain === "mining" ? "wen_oos_replay" : "quantlab_4gate"),
  };

  const autoPromoteAllowed = task.approvalPolicy === "auto" && !task.tainted;
  const latest = reflections[0] ?? null;

  function patchPolicy(next: Partial<ReflectionPolicy>) {
    void onUpdatePolicy(task, { ...policy, ...next });
  }

  return (
    <div className="tsk-learn-stack" data-testid="task-reflection-panel">
      <div className="tsk-learn-controls">
        <div className="tsk-learn-toggles">
          <label className="tsk-check">
            <input
              type="checkbox"
              checked={policy.enabled}
              disabled={busy}
              onChange={(e) => patchPolicy({ enabled: e.target.checked })}
            />
            <span>{t("Self-learning")}</span>
          </label>

          <label className="tsk-learn-cadence">
            <span>{t("Cadence")}</span>
            <select
              aria-label={t("Cadence")}
              value={String(policy.cadenceRuns || 5)}
              disabled={busy}
              onChange={(e) =>
                patchPolicy({ cadenceRuns: Number(e.target.value) || 5 })
              }
            >
              <option value="3">{t("Every 3 runs")}</option>
              <option value="5">{t("Every 5 runs")}</option>
              <option value="10">{t("Every 10 runs")}</option>
            </select>
          </label>

          {task.goalDomain === "mining" && (
            <label
              className="tsk-check"
              title={
                autoPromoteAllowed
                  ? t("Auto-promote")
                  : t(
                      "Auto-promote requires Automatic approval on untainted tasks",
                    )
              }
            >
              <input
                type="checkbox"
                checked={policy.autoPromote && autoPromoteAllowed}
                disabled={busy || !autoPromoteAllowed}
                onChange={(e) => patchPolicy({ autoPromote: e.target.checked })}
              />
              <span>{t("Auto-promote")}</span>
            </label>
          )}
        </div>

        <button
          type="button"
          className="wt-btn-rose-sm"
          disabled={busy || reflectBusy}
          onClick={() => void onReflectNow(task)}
        >
          <Sparkles size={13} aria-hidden="true" />
          <span>{reflectBusy ? t("Evaluating...") : t("Reflect now")}</span>
        </button>
      </div>

      {latest ? (
        <div className="tsk-section">
          <div className="tsk-kpi-strip">
            <div className="f-kpi-tile">
              <span>{t("Active version")}</span>
              <strong className="f-mono">v{task.activeRevision || 1}</strong>
            </div>
            <div className="f-kpi-tile">
              <span>{t("Runs evaluated")}</span>
              <strong className="f-mono">{latest.runsEvaluated}</strong>
            </div>
            <div className="f-kpi-tile">
              <span>{t("Win rate")}</span>
              <strong className="f-mono">
                {latest.winRatePct.toFixed(1)}%
              </strong>
            </div>
            <div className="f-kpi-tile">
              <span>{t("Net PnL")}</span>
              <strong className="f-mono">
                {fmtUsdSigned(latest.netPnlMicroUsd)}
              </strong>
            </div>
          </div>

          <div className="tsk-learn-summary">
            <div className="tsk-learn-row">
              <span className="tsk-learn-label">{t("Diagnosis")}</span>
              <span className="tsk-learn-val">{latest.diagnosis}</span>
            </div>
            {latest.recommendation && (
              <div className="tsk-learn-row">
                <span className="tsk-learn-label">{t("Recommendation")}</span>
                <span className="tsk-learn-val">{latest.recommendation}</span>
              </div>
            )}
            {latest.avgSlippageBps > 0 && (
              <div className="tsk-learn-row">
                <span className="tsk-learn-label">{t("Avg slippage")}</span>
                <span className="tsk-learn-val f-mono">
                  {latest.avgSlippageBps.toFixed(1)} bps
                </span>
              </div>
            )}
          </div>
        </div>
      ) : (
        <p className="tsk-muted-empty">
          {t(
            "No reflections yet. Run the task and click Reflect now to evaluate performance.",
          )}
        </p>
      )}

      <div className="tsk-section">
        <div className="tsk-section-head">
          <h3>{t("Revisions & Validation")}</h3>
          <span className="f-mono tsk-run-time">
            v{task.activeRevision || 1}
          </span>
        </div>

        {revisions.length === 0 ? (
          <p className="tsk-muted-empty">{t("No proposed revisions yet.")}</p>
        ) : (
          <div className="tsk-rev-list">
            {revisions.map((rev) => {
              const validationLabel = rev.validationPassed
                ? rev.validationKind === "wen_oos_replay"
                  ? t("WEN OOS PASS")
                  : t("4-Gate PASS")
                : t("Needs review");
              return (
                <div key={rev.id} className="tsk-rev-card">
                  <div className="tsk-rev-head">
                    <div className="tsk-rev-meta">
                      <strong className="f-mono">v{rev.version}</strong>
                      <span className={`f-pill ${revisionTone(rev.status)}`}>
                        {t(revisionStatusLabel(rev.status))}
                      </span>
                      <span
                        className={`f-pill ${rev.validationPassed ? "is-ok" : "is-warn"}`}
                      >
                        <ShieldCheck size={11} aria-hidden="true" />{" "}
                        {validationLabel}
                      </span>
                      <span className="f-mono tsk-run-time">
                        {fmtShortTime(rev.createdAt)}
                      </span>
                    </div>

                    <div className="tsk-rev-actions">
                      {rev.status === "proposed" && (
                        <>
                          <button
                            type="button"
                            className="wt-btn-rose-sm"
                            disabled={busy || !rev.validationPassed}
                            onClick={() => void onApproveRevision(task, rev)}
                          >
                            <Check size={12} aria-hidden="true" />
                            <span>{t("Approve")}</span>
                          </button>
                          <button
                            type="button"
                            className="wt-btn-soft"
                            disabled={busy}
                            onClick={() => void onRejectRevision(task, rev)}
                          >
                            <X size={12} aria-hidden="true" />
                            <span>{t("Reject")}</span>
                          </button>
                        </>
                      )}
                      {rev.status === "active" && rev.version > 1 && (
                        <button
                          type="button"
                          className="wt-btn-soft"
                          disabled={busy}
                          onClick={() => void onRollbackRevision(task, rev)}
                        >
                          <RotateCcw size={12} aria-hidden="true" />
                          <span>{t("Rollback")}</span>
                        </button>
                      )}
                      {(rev.status === "superseded" ||
                        rev.status === "rolled_back") && (
                        <button
                          type="button"
                          className="wt-btn-soft"
                          disabled={busy}
                          onClick={() => void onRollbackRevision(task, rev)}
                        >
                          <RotateCcw size={12} aria-hidden="true" />
                          <span>{t("Restore")}</span>
                        </button>
                      )}
                    </div>
                  </div>

                  <p className="tsk-rev-summary">{rev.summary}</p>
                  {rev.validationSummary &&
                    rev.validationSummary !== rev.summary && (
                      <div className="tsk-rev-valid f-mono">
                        {rev.validationSummary}
                      </div>
                    )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      <div className="tsk-section">
        <div className="tsk-section-head">
          <h3>{t("Learned Lessons")}</h3>
          <span className="f-mono tsk-run-time">{lessons.length}</span>
        </div>

        {lessons.length === 0 ? (
          <p className="tsk-muted-empty">{t("No lessons recorded yet.")}</p>
        ) : (
          <div className="f-table">
            {lessons.slice(0, 20).map((lesson) => (
              <div key={lesson.id} className="f-row tsk-lesson-row">
                <div className="tsk-lesson-head">
                  <span className={`f-pill ${severityTone(lesson.severity)}`}>
                    {lesson.category || lesson.severity}
                  </span>
                  <span className="f-mono tsk-run-time">
                    v{lesson.revisionVersion} · {fmtShortTime(lesson.createdAt)}
                  </span>
                </div>
                <p className="tsk-lesson-text">{lesson.lesson}</p>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
