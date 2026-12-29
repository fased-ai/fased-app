import { VisualFlowCanvas } from "../components/tasks/VisualFlowCanvas";
import { ChevronRight, Plus } from "../icons";
import {
  formatTaskSchedule,
  statusPillTone,
  taskDomainLabel,
  taskEdgeConditionLabel,
  taskExecModeLabel,
  taskStatusLabel,
  type TaskEdge,
  type TaskRun,
  type UniversalTask,
  type WorkflowGraph,
} from "../tasks";
import { useUI } from "../ui-preferences";

export function TaskWorkflowView({
  tasks,
  edges,
  selectedId,
  latestRun,
  runningIds = [],
  busyId = "",
  onSelect,
  onNewWorkflow,
  onSaveGraph,
  onRunNow,
}: {
  tasks: UniversalTask[];
  edges: TaskEdge[];
  selectedId: string;
  latestRun?: TaskRun | null;
  runningIds?: string[];
  busyId?: string;
  onSelect: (id: string) => void;
  onNewWorkflow: () => void;
  onSaveGraph: (
    taskId: string,
    graph: WorkflowGraph,
    policyHash: string,
  ) => Promise<void>;
  onRunNow: (task: UniversalTask) => Promise<void> | void;
}) {
  const { t } = useUI();
  const taskMap = new Map(tasks.map((item) => [item.id, item]));
  const activeTask =
    tasks.find((item) => item.id === selectedId) ?? tasks[0] ?? null;

  const incoming = new Map<string, number>();
  const adj = new Map<string, TaskEdge[]>();
  for (const edge of edges) {
    incoming.set(edge.childTaskId, (incoming.get(edge.childTaskId) ?? 0) + 1);
    const list = adj.get(edge.parentTaskId) ?? [];
    list.push(edge);
    adj.set(edge.parentTaskId, list);
  }

  const roots = tasks.filter((item) => (incoming.get(item.id) ?? 0) === 0);
  const layers: UniversalTask[][] = [];
  const placed = new Set<string>();
  let frontier = roots;
  while (frontier.length > 0 && layers.length < 6) {
    layers.push(frontier);
    const next: UniversalTask[] = [];
    for (const node of frontier) {
      placed.add(node.id);
      for (const edge of adj.get(node.id) ?? []) {
        const child = taskMap.get(edge.childTaskId);
        if (
          child &&
          !placed.has(child.id) &&
          !next.some((n) => n.id === child.id)
        ) {
          next.push(child);
        }
      }
    }
    frontier = next;
  }

  const isolated = tasks.filter((item) => !placed.has(item.id));
  if (isolated.length > 0) {
    layers.push(isolated);
  }

  if (tasks.length === 0) {
    return (
      <div className="tsk-empty-panel">
        <p>
          {t("No workflows yet. Connect tasks to run multi-step automations.")}
        </p>
        <button
          type="button"
          className="wt-btn-rose-sm"
          onClick={onNewWorkflow}
        >
          <Plus size={14} aria-hidden="true" />
          <span>{t("New Workflow")}</span>
        </button>
      </div>
    );
  }

  return (
    <div className="tsk-wf-shell" aria-label={t("Workflow graph")}>
      <div className="tsk-wf-bar">
        <span className="tsk-wf-summary">
          {tasks.length} {t("Tasks")} · {edges.length} {t("Links")}
        </span>
        <button type="button" className="wt-btn-soft" onClick={onNewWorkflow}>
          <Plus size={13} aria-hidden="true" />
          <span>{t("New Workflow")}</span>
        </button>
      </div>

      {activeTask && (
        <VisualFlowCanvas
          task={activeTask}
          sources={tasks}
          latestRun={latestRun}
          busy={busyId === activeTask.id || runningIds.includes(activeTask.id)}
          onSaveGraph={onSaveGraph}
          onRunNow={onRunNow}
        />
      )}

      <div className="tsk-wf-steps-section">
        <div className="tsk-wf-stage">{t("Workflow Steps")}</div>
        <div className="tsk-wf-columns">
          {layers.map((layer, depth) => (
            <div key={depth} className="tsk-wf-col">
              <div className="tsk-wf-stage">
                {depth === 0 ? t("Start") : `${t("Step")} ${depth + 1}`}
              </div>
              <div className="tsk-wf-nodes">
                {layer.map((node) => {
                  const parentEdges = edges.filter(
                    (e) => e.childTaskId === node.id,
                  );
                  const selected = node.id === selectedId;
                  return (
                    <button
                      key={node.id}
                      type="button"
                      className={`tsk-wf-node ${selected ? "is-selected" : ""}`}
                      onClick={() => onSelect(node.id)}
                    >
                      <div className="tsk-wf-node-head">
                        <span
                          className={`tsk-dot ${statusPillTone(node.status)}`}
                          aria-hidden="true"
                        />
                        <strong className="tsk-wf-node-title">
                          {node.name}
                        </strong>
                        <span
                          className={`f-pill ${statusPillTone(node.status)}`}
                        >
                          {t(taskStatusLabel(node.status))}
                        </span>
                      </div>
                      <div className="tsk-wf-node-meta">
                        <span>{t(taskDomainLabel(node.goalDomain))}</span>
                        <span>{t(taskExecModeLabel(node.execMode))}</span>
                        <span className="f-mono">
                          {formatTaskSchedule(node)}
                        </span>
                      </div>
                      {parentEdges.length > 0 && (
                        <div className="tsk-wf-edges">
                          {parentEdges.map((edge) => (
                            <span key={edge.id} className="tsk-wf-edge-chip">
                              <ChevronRight size={11} aria-hidden="true" />
                              <span>
                                {taskMap.get(edge.parentTaskId)?.name ??
                                  edge.parentTaskId}
                              </span>
                              <span className="f-pill">
                                {t(taskEdgeConditionLabel(edge.condition))}
                              </span>
                            </span>
                          ))}
                        </div>
                      )}
                    </button>
                  );
                })}
              </div>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}
