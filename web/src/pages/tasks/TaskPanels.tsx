import type { TaskAuthoring } from "./useTaskAuthoring";
import type { TaskApprovals } from "./useTaskApprovals";
import type { TaskControls } from "./useTaskControls";
import type { TaskSession } from "./useTaskSession";
import type { TaskData } from "./useTaskData";
import { EventTriggersPanel } from "../../components/automation/EventTriggersPanel";
import { Shield } from "../../icons";
import { isHubDraft } from "../../tasks";
import { TaskRunInspector } from "../TaskRunInspector";
import { TaskWorkflowView } from "../TaskWorkflowView";
import { TaskListSidebar } from "../../components/tasks/TaskListSidebar";
export function TaskPanels({
  taskAuthoring,
  taskApprovals,
  controls,
  session,
  taskData,
  profileId,
}: {
  taskAuthoring: TaskAuthoring;
  taskApprovals: TaskApprovals;
  controls: TaskControls;
  session: TaskSession;
  taskData: TaskData;
  profileId: string;
}) {
  const { selectedTask } = taskData;
  return (
    <>
      <div className="tsk-body">
        {session.automationState?.killSwitchActive ? (
          <div className="tsk-banner is-danger" role="status">
            <div className="tsk-banner-text">
              <Shield size={14} aria-hidden="true" />
              <span>
                {session.t(
                  "Emergency stop active — automated tasks and triggers are halted.",
                )}
              </span>
            </div>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={session.busyId === "__resume__"}
              onClick={() => void controls.handleResumeAutomation("unkill")}
            >
              {session.t("Resume automation")}
            </button>
          </div>
        ) : session.automationState?.paused ? (
          <div className="tsk-banner is-warn" role="status">
            <div className="tsk-banner-text">
              <Shield size={14} aria-hidden="true" />
              <span>{session.t("Automation paused")}</span>
            </div>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={session.busyId === "__resume__"}
              onClick={() => void controls.handleResumeAutomation("resume")}
            >
              {session.t("Resume")}
            </button>
          </div>
        ) : null}

        {selectedTask &&
          isHubDraft(selectedTask) &&
          (session.activeTab === "tasks" ||
            session.activeTab === "workflows") && (
            <div className="tsk-banner">
              <span>
                {selectedTask.name} · {session.t("Imported draft")}
              </span>
              <button
                className="wt-btn-soft"
                type="button"
                onClick={() => session.setReview({ task: selectedTask })}
              >
                {session.t("Review and replay")}
              </button>
            </div>
          )}
        {session.activeTab === "tasks" && (
          <div className="tsk-master-detail">
            <TaskListSidebar
              t={session.t}
              searchInput={session.searchInput}
              onChangeSearch={session.setSearchInput}
              goalFilter={session.goalFilter}
              onChangeGoalFilter={session.setGoalFilter}
              chatDrafts={session.chatDrafts}
              onScheduleDraft={(draft) =>
                session.setComposerState({
                  mode: "single",
                  draft: {
                    name: draft.name,
                    goalObjective: draft.goalObjective,
                    intervalSec: draft.intervalSec,
                  },
                  draftMemoryId: draft.draftMemoryId,
                })
              }
              onRunDraftInChat={(draft) =>
                session.launchChatPrompt({
                  profileId,
                  title: draft.title,
                  prompt: draft.prompt,
                })
              }
              onDismissDraft={(id) => void controls.dismissChatDraft(id)}
              tasks={session.tasks}
              selectedId={session.selectedId}
              onSelectTask={session.setSelectedId}
              onOpenTemplates={() => session.setLibraryOpen(true)}
            />

            <div className="tsk-detail-wrap">
              <TaskRunInspector
                task={selectedTask}
                allTasks={session.tasks}
                wallets={session.wallets}
                personas={session.libraries?.personas ?? []}
                detail={taskData.detail}
                detailFailed={taskData.detailFailed}
                runningIds={session.runningIds}
                busyId={session.busyId}
                reflectBusyId={session.reflectBusyId}
                onActivate={(item) => void taskApprovals.handleActivate(item)}
                onPause={(item) => void controls.handlePause(item)}
                onStop={(item) => void controls.handleStop(item)}
                onRunNow={(item) => void controls.handleRunNow(item)}
                onEdit={(item) =>
                  session.setComposerState({
                    mode: "single",
                    editTask: item,
                  })
                }
                onDelete={(item) => void controls.handleDelete(item)}
                onRefresh={() => void taskData.loadSelectedDetail()}
                onSelectTask={(id) => session.setSelectedId(id)}
                onAddEdge={controls.handleAddEdge}
                onDeleteEdge={controls.handleDeleteEdge}
                onUpdateReflectionPolicy={
                  taskApprovals.handleUpdateReflectionPolicy
                }
                onReflectNow={taskApprovals.handleReflectNow}
                onApproveRevision={(item, rev) =>
                  taskApprovals.handleApproveRevision(item, rev)
                }
                onRejectRevision={taskApprovals.handleRejectRevision}
                onRollbackRevision={taskApprovals.handleRollbackRevision}
                onPublishToHub={taskAuthoring.handlePublishTaskToHub}
              />
            </div>
          </div>
        )}

        {session.activeTab === "triggers" && (
          <div className="tsk-tab-pane">
            <EventTriggersPanel
              section="triggers"
              embedded
              createOpen={session.triggerCreateOpen}
              onCreateOpenChange={session.setTriggerCreateOpen}
              onStateChange={(st, unread) => {
                if (st) session.setAutomationStateLocal(st);
                if (typeof unread === "number") session.setUnreadAlerts(unread);
              }}
            />
          </div>
        )}

        {session.activeTab === "alerts" && (
          <div className="tsk-tab-pane">
            <EventTriggersPanel
              section="alerts"
              embedded
              onStateChange={(st, unread) => {
                if (st) session.setAutomationStateLocal(st);
                if (typeof unread === "number") session.setUnreadAlerts(unread);
              }}
            />
          </div>
        )}

        {session.activeTab === "workflows" && (
          <div className="tsk-wf-layout">
            <div className="f-panel tsk-wf-main">
              <TaskWorkflowView
                tasks={session.tasks}
                edges={session.edges}
                selectedId={session.selectedId}
                latestRun={taskData.detail?.runs?.[0] ?? null}
                runningIds={session.runningIds}
                busyId={session.busyId}
                onSelect={(id) => session.setSelectedId(id)}
                onNewWorkflow={() =>
                  session.setComposerState({ mode: "workflow" })
                }
                onSaveGraph={taskApprovals.handleSaveGraph}
                onRunNow={(item) => controls.handleRunNow(item)}
              />
            </div>
            <div className="tsk-detail-wrap">
              <TaskRunInspector
                task={selectedTask}
                allTasks={session.tasks}
                wallets={session.wallets}
                personas={session.libraries?.personas ?? []}
                detail={taskData.detail}
                detailFailed={taskData.detailFailed}
                runningIds={session.runningIds}
                busyId={session.busyId}
                reflectBusyId={session.reflectBusyId}
                onActivate={(item) => void taskApprovals.handleActivate(item)}
                onPause={(item) => void controls.handlePause(item)}
                onStop={(item) => void controls.handleStop(item)}
                onRunNow={(item) => void controls.handleRunNow(item)}
                onEdit={(item) =>
                  session.setComposerState({
                    mode: "single",
                    editTask: item,
                  })
                }
                onDelete={(item) => void controls.handleDelete(item)}
                onRefresh={() => {
                  void taskData.loadSelectedDetail();
                  void taskData.loadAllEdges();
                }}
                onSelectTask={(id) => session.setSelectedId(id)}
                onAddEdge={controls.handleAddEdge}
                onDeleteEdge={controls.handleDeleteEdge}
                onUpdateReflectionPolicy={
                  taskApprovals.handleUpdateReflectionPolicy
                }
                onReflectNow={taskApprovals.handleReflectNow}
                onApproveRevision={(item, rev) =>
                  taskApprovals.handleApproveRevision(item, rev)
                }
                onRejectRevision={taskApprovals.handleRejectRevision}
                onRollbackRevision={taskApprovals.handleRollbackRevision}
                onPublishToHub={taskAuthoring.handlePublishTaskToHub}
              />
            </div>
          </div>
        )}
      </div>
    </>
  );
}
