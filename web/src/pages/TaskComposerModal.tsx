import { RouteFields } from "./AIRoles";
import { Dialog } from "../components/shared";
import { Plus, Trash2 } from "../icons";
import {
  TASK_CRON_PRESETS,
  TASK_EVENT_TOPICS,
  type EdgeCondition,
  type ExecMode,
  type GoalDomain,
  type ScheduleKind,
} from "../tasks";

import {
  useTaskComposer,
  type TaskComposerProps,
  type IntervalUnit,
} from "./tasks/useTaskComposer";
import { ComposerWallet, ComposerExecution } from "./tasks/ComposerExecution";
export type { ComposerMode } from "./tasks/useTaskComposer";
export type { TaskComposerDraftSeed } from "../tasks";
export function TaskComposerModal(props: TaskComposerProps) {
  const form = useTaskComposer(props);
  const { t } = form;
  const dialogTitle = form.isEdit
    ? t("Edit Task")
    : form.composerMode === "workflow"
      ? t("New Workflow")
      : t("New Task");

  return (
    <Dialog
      title={dialogTitle}
      onClose={form.onClose}
      wide
      className="tsk-modal"
    >
      <form className="tsk-form" onSubmit={(e) => void form.handleSubmit(e)}>
        {!form.isEdit && (
          <div className="f-seg" role="group" aria-label={t("Task kind")}>
            <button
              type="button"
              aria-pressed={form.composerMode === "single"}
              onClick={() => form.setComposerMode("single")}
            >
              {t("Single Task")}
            </button>
            <button
              type="button"
              aria-pressed={form.composerMode === "workflow"}
              onClick={() => form.setComposerMode("workflow")}
            >
              {t("Workflow")}
            </button>
          </div>
        )}

        {!form.isEdit &&
          (form.initialDraft?.workflowGraph?.nodes?.length ?? 0) > 0 && (
            <div className="f-pill f-mono" data-testid="composer-attached-dag">
              {`${t("Visual DAG attached")} · ${form.initialDraft!.workflowGraph!.nodes.length} ${t("nodes")}`}
            </div>
          )}

        <div className="tsk-form-grid">
          <label className="tsk-field tsk-span-2">
            <span>{t("Task name")}</span>
            <input
              type="text"
              value={form.name}
              onChange={(e) => form.setName(e.target.value)}
              placeholder={
                form.composerMode === "workflow"
                  ? "Macro News → Risk Guard"
                  : "WEN EV Contrarian Loop"
              }
              required
            />
          </label>

          <label className="tsk-field">
            <span>{t("Category")}</span>
            <select
              value={form.goalDomain}
              onChange={(e) =>
                form.handleGoalChange(e.target.value as GoalDomain)
              }
            >
              <option value="mining">{t("Mining")}</option>
              <option value="trading">{t("Trading")}</option>
              <option value="news">{t("News")}</option>
              <option value="monitoring">{t("Monitoring")}</option>
              <option value="portfolio">{t("Portfolio")}</option>
              <option value="research">{t("Research")}</option>
              <option value="notifications">{t("Alerts")}</option>
              <option value="custom">{t("Custom")}</option>
            </select>
          </label>

          <label className="tsk-field">
            <span>{t("Mode")}</span>
            <select
              value={form.execMode}
              onChange={(e) => form.setExecMode(e.target.value as ExecMode)}
              disabled={form.composerMode === "workflow"}
            >
              <option value="standalone">{t("Rules (No AI)")}</option>
              <option value="hybrid">{t("Rules + AI")}</option>
              <option value="ai">{t("AI Agent")}</option>
            </select>
          </label>

          {form.goalDomain !== "mining" &&
            form.execMode !== "standalone" &&
            form.composerMode !== "workflow" && (
              <fieldset className="tsk-field tsk-span-2">
                <legend>{t("Task AI")}</legend>

                <RouteFields
                  scheduled
                  pin={form.route}
                  onPick={form.setAIPin}
                  empty="Select before activation"
                />
              </fieldset>
            )}
          <label className="tsk-field tsk-span-2">
            <span>{t("Objective")}</span>
            <input
              type="text"
              value={form.goalObjective}
              onChange={(e) => form.setGoalObjective(e.target.value)}
              placeholder={t(
                "Describe what this task should monitor or execute",
              )}
            />
          </label>

          {form.promoteWalletPicker && (
            <ComposerWallet
              form={form}
              spanTwo={form.goalDomain === "mining"}
            />
          )}

          {(form.goalDomain === "portfolio" ||
            form.goalDomain === "trading") && (
            <label className="tsk-field">
              <span>{t("Action preset")}</span>
              <select
                value={form.strategyId === "auto-sweep" ? "auto-sweep" : ""}
                onChange={(e) => {
                  form.setStrategyTouched(true);
                  form.setStrategyId(e.target.value);
                }}
              >
                <option value="">
                  {form.goalDomain === "trading"
                    ? t("Trade / Solana triggers")
                    : t("Portfolio watchdog")}
                </option>
                <option value="auto-sweep">{t("Vault Auto-Sweep")}</option>
              </select>
            </label>
          )}

          {form.goalDomain === "mining" && (
            <div className="tsk-field tsk-span-2">
              <span>{t("Mining Trigger")}</span>
              <div
                className="f-seg"
                role="group"
                aria-label={t("Mining Trigger")}
              >
                {(
                  [
                    { label: "Every round", topic: "mining.round.opened" },
                    { label: "Round settled", topic: "mining.round.settled" },
                    { label: "Price move", topic: "market.tick" },
                    { label: "Watched wallet", topic: "wallet.watch.activity" },
                  ] as const
                ).map((preset) => {
                  const active =
                    form.scheduleKind === "event" &&
                    form.eventFilter === preset.topic;
                  return (
                    <button
                      key={preset.topic}
                      type="button"
                      aria-pressed={active}
                      onClick={() => {
                        form.setScheduleKind("event");
                        form.setEventFilter(preset.topic);
                      }}
                    >
                      {t(preset.label)}
                    </button>
                  );
                })}
              </div>
            </div>
          )}

          <label className="tsk-field">
            <span>{t("Schedule")}</span>
            <select
              value={form.scheduleKind}
              onChange={(e) =>
                form.setScheduleKind(e.target.value as ScheduleKind)
              }
            >
              <option value="interval">{t("Interval")}</option>
              <option value="continuous">{t("Continuous")}</option>
              <option value="cron">{t("Scheduled")}</option>
              <option value="event">{t("On Event")}</option>
              <option value="once">{t("Run once")}</option>
            </select>
          </label>

          {form.scheduleKind === "cron" ? (
            <label className="tsk-field">
              <span>{t("Frequency")}</span>
              <div className="tsk-dual-inputs">
                <select
                  aria-label={t("Schedule preset")}
                  value={form.cronPreset}
                  onChange={(e) => {
                    const next = e.target.value;
                    form.setCronPreset(next);
                    if (next !== "__custom__") form.setCronExpr(next);
                  }}
                >
                  {TASK_CRON_PRESETS.map((p) => (
                    <option key={p.value} value={p.value}>
                      {p.label}
                    </option>
                  ))}
                  <option value="__custom__">{t("Custom")}</option>
                </select>
                {form.cronPreset === "__custom__" && (
                  <input
                    type="text"
                    aria-label={t("Cron expression")}
                    value={form.cronExpr}
                    onChange={(e) => form.setCronExpr(e.target.value)}
                    placeholder="0 */4 * * *"
                  />
                )}
              </div>
            </label>
          ) : form.scheduleKind === "event" ? (
            <label className="tsk-field">
              <span>{t("Event topic")}</span>
              <select
                value={form.eventFilter}
                onChange={(e) => form.setEventFilter(e.target.value)}
              >
                {TASK_EVENT_TOPICS.map((topic) => (
                  <option key={topic.value} value={topic.value}>
                    {t(topic.label)}
                  </option>
                ))}
              </select>
            </label>
          ) : (
            <label className="tsk-field">
              <span>{t("Every")}</span>
              <div className="tsk-dual-inputs">
                <input
                  type="number"
                  min={1}
                  aria-label={t("Interval value")}
                  value={form.intervalVal}
                  onChange={(e) => form.setIntervalVal(e.target.value)}
                  disabled={form.scheduleKind === "once"}
                />
                <select
                  aria-label={t("Interval unit")}
                  value={form.intervalUnit}
                  onChange={(e) =>
                    form.setIntervalUnit(e.target.value as IntervalUnit)
                  }
                  disabled={form.scheduleKind === "once"}
                >
                  <option value="sec">{t("Seconds")}</option>
                  <option value="min">{t("Minutes")}</option>
                  <option value="hr">{t("Hours")}</option>
                </select>
              </div>
            </label>
          )}
        </div>

        {form.goalDomain === "research" && form.scheduleKind === "interval" && (
          <label className="tsk-options">
            <input
              type="checkbox"
              checked={form.waitFirstInterval}
              onChange={(e) => form.setWaitFirstInterval(e.target.checked)}
            />
            {t("Wait one interval before starting")}
          </label>
        )}
        <ComposerExecution form={form} />
        {form.composerMode === "workflow" && !form.isEdit && (
          <div className="tsk-wf-builder">
            <div className="tsk-wf-builder-head">
              <span className="tsk-field-label">
                {t("Downstream steps")} ({form.children.length})
              </span>
              <button
                type="button"
                className="tsk-chip"
                onClick={form.addChild}
              >
                <Plus size={12} aria-hidden="true" />
                {t("Add step")}
              </button>
            </div>
            {form.children.map((child, idx) => (
              <div key={idx} className="tsk-wf-child-row">
                <input
                  type="text"
                  aria-label={t("Step name")}
                  value={child.name}
                  onChange={(e) =>
                    form.updateChild(idx, { name: e.target.value })
                  }
                  placeholder={t("Step name")}
                />
                <select
                  aria-label={t("Step category")}
                  value={child.goalDomain ?? "monitoring"}
                  onChange={(e) =>
                    form.updateChild(idx, {
                      goalDomain: e.target.value as GoalDomain,
                    })
                  }
                >
                  <option value="monitoring">{t("Monitoring")}</option>
                  <option value="mining">{t("Mining")}</option>
                  <option value="trading">{t("Trading")}</option>
                  <option value="notifications">{t("Alerts")}</option>
                  <option value="research">{t("Research")}</option>
                </select>
                <select
                  aria-label={t("Step condition")}
                  value={child.condition ?? "on_signal"}
                  onChange={(e) =>
                    form.updateChild(idx, {
                      condition: e.target.value as EdgeCondition,
                    })
                  }
                >
                  <option value="on_signal">{t("When signal fires")}</option>
                  <option value="on_success">{t("On success")}</option>
                  <option value="on_threshold">{t("On threshold")}</option>
                  <option value="on_failure">{t("On failure")}</option>
                  <option value="always">{t("Always")}</option>
                </select>
                <button
                  type="button"
                  className="f-icon-btn"
                  aria-label={t("Remove step")}
                  disabled={form.children.length <= 1}
                  onClick={() => form.removeChild(idx)}
                >
                  <Trash2 size={13} aria-hidden="true" />
                </button>
              </div>
            ))}
          </div>
        )}

        {!form.isEdit && form.composerMode === "single" && (
          <label className="tsk-check">
            <input
              type="checkbox"
              checked={form.activateNow}
              onChange={(e) => form.setActivateNow(e.target.checked)}
            />
            <span>
              {t(
                form.goalDomain === "mining"
                  ? "Activate immediately"
                  : "Review after saving",
              )}
            </span>
          </label>
        )}

        {form.error && (
          <div className="tsk-error" role="alert">
            {form.error}
          </div>
        )}

        <div className="tsk-modal-foot">
          <button type="button" className="wt-btn-soft" onClick={form.onClose}>
            {t("Cancel")}
          </button>
          <button
            type="submit"
            className="wt-btn-rose-sm"
            disabled={form.submitting || form.unavailable}
          >
            {form.submitting
              ? t("Saving…")
              : form.isEdit
                ? t("Save changes")
                : form.composerMode === "workflow"
                  ? t("Create Workflow")
                  : form.activateNow
                    ? t(
                        form.goalDomain === "mining"
                          ? "Create & Activate"
                          : "Save & review",
                      )
                    : t("Save Draft")}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
