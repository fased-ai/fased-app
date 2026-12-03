import { Search, X } from "../../icons";
import type { ParsedTaskDraft } from "../../agents-v2";
import {
  formatTaskSchedule,
  statusPillTone,
  TASK_GOAL_FILTERS,
  taskDomainLabel,
  type GoalDomain,
  type UniversalTask,
} from "../../tasks";
import type { TaskComposerDraftSeed } from "../../pages/TaskComposerModal";

export interface TaskListSidebarProps {
  t: (key: string) => string;
  searchInput: string;
  onChangeSearch: (value: string) => void;
  goalFilter: "" | GoalDomain;
  onChangeGoalFilter: (value: "" | GoalDomain) => void;
  chatDrafts: ParsedTaskDraft[];
  onScheduleDraft: (draft: {
    name: string;
    goalObjective: string;
    intervalSec: number;
    draftMemoryId: string;
  }) => void;
  onRunDraftInChat: (draft: { title: string; prompt: string }) => void;
  onDismissDraft: (id: string) => void;
  tasks: UniversalTask[];
  selectedId: string;
  onSelectTask: (id: string) => void;
  onOpenTemplates: () => void;
  onOpenNewTask: () => void;
}

export function TaskListSidebar({
  t,
  searchInput,
  onChangeSearch,
  goalFilter,
  onChangeGoalFilter,
  chatDrafts,
  onScheduleDraft,
  onRunDraftInChat,
  onDismissDraft,
  tasks,
  selectedId,
  onSelectTask,
  onOpenTemplates,
  onOpenNewTask,
}: TaskListSidebarProps) {
  return (
    <aside className="f-panel tsk-rail" aria-label={t("Tasks list")}>
      <div className="tsk-rail-controls">
        <div className="tsk-search-wrap">
          <Search size={13} aria-hidden="true" />
          <input
            type="search"
            className="tsk-search-input"
            value={searchInput}
            onChange={(e) => onChangeSearch(e.target.value)}
            placeholder={t("Search tasks…")}
            aria-label={t("Search tasks")}
          />
          {searchInput && (
            <button
              type="button"
              className="tsk-search-clear"
              aria-label={t("Clear search")}
              onClick={() => onChangeSearch("")}
            >
              <X size={12} aria-hidden="true" />
            </button>
          )}
        </div>

        <div
          className="f-chip-group tsk-cat-chips"
          role="group"
          aria-label={t("Category filters")}
        >
          {TASK_GOAL_FILTERS.map((f) => (
            <button
              key={f.id || "all"}
              type="button"
              aria-pressed={goalFilter === f.id}
              className={`tsk-chip ${goalFilter === f.id ? "is-selected" : ""}`}
              onClick={() => onChangeGoalFilter(f.id)}
            >
              {t(f.label)}
            </button>
          ))}
        </div>
      </div>

      <div className="tsk-rail-scroll">
        {chatDrafts.length > 0 && (
          <div
            className="tsk-drafts-block"
            role="region"
            aria-label={t("Drafts from Chat")}
          >
            <div className="tsk-drafts-head">
              <span>{t("Drafts from Chat")}</span>
              <span className="f-pill">{chatDrafts.length}</span>
            </div>
            {chatDrafts.map((d) => (
              <div key={d.id} className="tsk-draft-card">
                <strong>{d.name}</strong>
                {d.description && <p>{d.description}</p>}
                <div className="tsk-draft-actions">
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() =>
                      onScheduleDraft({
                        name: d.name,
                        goalObjective: d.description,
                        intervalSec: d.intervalSeconds,
                        draftMemoryId: d.id,
                      })
                    }
                  >
                    {t("Schedule")}
                  </button>
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() =>
                      onRunDraftInChat({
                        title: d.name,
                        prompt: d.description,
                      })
                    }
                  >
                    {t("Run in Chat")}
                  </button>
                  <button
                    type="button"
                    className="f-icon-btn"
                    aria-label={t("Dismiss")}
                    onClick={() => onDismissDraft(d.id)}
                  >
                    <X size={12} aria-hidden="true" />
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}

        {tasks.length === 0 ? (
          <div className="tsk-rail-empty">
            <p>{t("No tasks matching this filter.")}</p>
            <div className="tsk-empty-actions">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={onOpenTemplates}
              >
                {t("Templates")}
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                onClick={onOpenNewTask}
              >
                {t("New Task")}
              </button>
            </div>
          </div>
        ) : (
          <div className="tsk-list" role="list" aria-label={t("Tasks")}>
            {tasks.map((task) => {
              const selected = task.id === selectedId;
              return (
                <button
                  key={task.id}
                  type="button"
                  role="listitem"
                  className={`tsk-row ${selected ? "is-selected" : ""}`}
                  aria-current={selected ? "true" : undefined}
                  onClick={() => onSelectTask(task.id)}
                >
                  <div className="tsk-row-top">
                    <span className="tsk-row-name">
                      <span
                        className={`tsk-dot ${statusPillTone(task.status)}`}
                        aria-hidden="true"
                      />
                      <span>{task.name}</span>
                    </span>
                    <span className="tsk-row-tag">
                      {t(taskDomainLabel(task.goalDomain))}
                    </span>
                  </div>
                  <div className="tsk-row-meta f-mono">
                    <span>{formatTaskSchedule(task)}</span>
                    <span>
                      {task.runCount}{" "}
                      {task.runCount === 1 ? t("run") : t("runs")}
                    </span>
                  </div>
                </button>
              );
            })}
          </div>
        )}
      </div>
    </aside>
  );
}

export type { TaskComposerDraftSeed };
