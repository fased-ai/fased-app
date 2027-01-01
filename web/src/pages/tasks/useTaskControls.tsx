import type { TaskSession } from "./useTaskSession";
import type { TaskData } from "./useTaskData";
import { useEffect } from "react";
import { setAutomationState } from "../../automation";
import {
  fetchPortfolioDrawdown,
  resetPortfolioDrawdown,
} from "../../trade-engine";
import {
  addTaskEdge,
  deleteTaskEdge,
  deleteUniversalTask,
  killAllUniversalTasks,
  pauseUniversalTask,
  runUniversalTaskNow,
  isHubDraft,
  replayDraft,
  signalPreviewScript,
  previewHubSignal,
  runReviewedPaper,
  type PaperReview,
  stopUniversalTask,
  type EdgeCondition,
  type UniversalTask,
} from "../../tasks";
export function useTaskControls(session: TaskSession, taskData: TaskData) {
  async function handlePause(task: UniversalTask) {
    session.setBusyId(task.id);
    session.setError("");
    try {
      await pauseUniversalTask(session.reqCore, task.id, "Paused by owner");
      await taskData.loadTasks();
      await taskData.loadSelectedDetail();
    } catch (err) {
      session.setError(
        err instanceof Error ? err.message : session.t("Failed to pause task"),
      );
    } finally {
      session.setBusyId("");
    }
  }

  async function handleStop(task: UniversalTask) {
    session.setBusyId(task.id);
    session.setError("");
    try {
      await stopUniversalTask(session.reqCore, task.id);
      await taskData.loadTasks();
      await taskData.loadSelectedDetail();
    } catch (err) {
      session.setError(
        err instanceof Error ? err.message : session.t("Failed to stop task"),
      );
    } finally {
      session.setBusyId("");
    }
  }

  async function reviewPaper(task: UniversalTask, result?: PaperReview) {
    session.setBusyId(task.id);
    try {
      if (signalPreviewScript(task)) {
        const preview = await previewHubSignal(session.reqCore, task);
        session.setReview((prev) =>
          prev?.task === task ? { task, preview } : prev,
        );
      } else if (!result) {
        const response = await replayDraft(session.reqCore, task);
        session.setReview((prev) =>
          prev?.task === task ? { task, result: response } : prev,
        );
      } else {
        const { run } = await runReviewedPaper(
          session.reqCore,
          task.id,
          result.reviewId,
        );
        session.setReview(null);
        await taskData.loadTasks();
        await taskData.loadSelectedDetail();
        session.setNotice(
          session.t("Paper") +
            " · " +
            run.status +
            " · " +
            (run.decisionSummary || run.id),
        );
      }
    } catch (err) {
      session.setReview((prev) =>
        prev?.task === task
          ? {
              task,
              error: signalPreviewScript(task)
                ? session.t("Signal preview unavailable")
                : err instanceof Error
                  ? err.message
                  : session.t("Run failed"),
            }
          : prev,
      );
    } finally {
      session.setBusyId("");
    }
  }

  async function handleRunNow(task: UniversalTask) {
    if (isHubDraft(task)) {
      session.setReview({ task });
      return;
    }
    session.setRunningIds((ids) => [...ids, task.id]);
    session.setError("");
    try {
      await runUniversalTaskNow(session.reqCore, task.id);
      await taskData.loadTasks();
      await taskData.loadSelectedDetail();
    } catch (err) {
      session.setError(
        err instanceof Error ? err.message : session.t("Run failed"),
      );
    } finally {
      session.setRunningIds((ids) => ids.filter((id) => id !== task.id));
    }
  }

  async function handleDelete(task: UniversalTask) {
    session.setBusyId(task.id);
    session.setError("");
    try {
      await deleteUniversalTask(session.reqCore, task.id);
      if (session.selectedId === task.id) session.setSelectedId("");
      await taskData.loadTasks();
      if (session.activeTab === "workflows") await taskData.loadAllEdges();
    } catch (err) {
      session.setError(
        err instanceof Error ? err.message : session.t("Delete failed"),
      );
    } finally {
      session.setBusyId("");
    }
  }

  async function handleAddEdge(
    parentTaskId: string,
    childTaskId: string,
    condition: EdgeCondition,
  ) {
    session.setError("");
    try {
      await addTaskEdge(session.reqCore, parentTaskId, childTaskId, condition);
      await taskData.loadSelectedDetail();
      if (session.activeTab === "workflows") await taskData.loadAllEdges();
    } catch (err) {
      session.setError(
        err instanceof Error ? err.message : session.t("Failed to link step"),
      );
    }
  }

  async function handleDeleteEdge(taskId: string, edgeId: string) {
    session.setError("");
    try {
      await deleteTaskEdge(session.reqCore, taskId, edgeId);
      await taskData.loadSelectedDetail();
      if (session.activeTab === "workflows") await taskData.loadAllEdges();
    } catch (err) {
      session.setError(
        err instanceof Error ? err.message : session.t("Failed to remove link"),
      );
    }
  }

  useEffect(() => {
    if (session.reqCore.mode !== "ready") return;
    let alive = true;
    const pull = () => {
      fetchPortfolioDrawdown(session.reqCore)
        .then((st) => {
          if (alive) session.setDrawdownStatus(st);
        })
        .catch(() => {
          if (alive) session.setDrawdownStatus(null);
        });
    };
    pull();
    const timer = window.setInterval(pull, 15000);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, [session.reqCore]);

  async function handleResetTasksDrawdown() {
    if (session.reqCore.mode !== "ready") return;
    session.setResettingDd(true);
    try {
      const fresh = await resetPortfolioDrawdown(session.reqCore);
      session.setDrawdownStatus(fresh);
      session.setNotice(session.t("Breaker reset"));
    } catch (err) {
      session.setError(
        err instanceof Error ? err.message : session.t("Reset failed"),
      );
    } finally {
      session.setResettingDd(false);
    }
  }

  async function handleEmergencyStopConfirm() {
    session.setBusyId("__kill_all__");
    session.setError("");
    try {
      await killAllUniversalTasks(session.reqCore);
      session.setKillConfirmOpen(false);
      await Promise.all([
        taskData.loadTasks(),
        taskData.loadSelectedDetail(),
        taskData.loadAutomationMeta(),
      ]);
    } catch (err) {
      session.setError(
        err instanceof Error ? err.message : session.t("Emergency stop failed"),
      );
    } finally {
      session.setBusyId("");
    }
  }

  async function handleResumeAutomation(action: "unkill" | "resume") {
    session.setBusyId("__resume__");
    session.setError("");
    try {
      const next = await setAutomationState(session.reqCore, action);
      session.setAutomationStateLocal(next);
      await taskData.loadTasks();
    } catch (err) {
      session.setError(
        err instanceof Error
          ? err.message
          : session.t("Failed to resume automation"),
      );
    } finally {
      session.setBusyId("");
    }
  }

  async function dismissChatDraft(id: string) {
    try {
      await session.reqCore.request(
        `agents/v2/memories/${encodeURIComponent(id)}`,
        "DELETE",
      );
      session.setChatDrafts((prev) => prev.filter((d) => d.id !== id));
    } catch {}
  }

  return {
    handlePause,
    handleStop,
    reviewPaper,
    handleRunNow,
    handleDelete,
    handleAddEdge,
    handleDeleteEdge,
    handleResetTasksDrawdown,
    handleEmergencyStopConfirm,
    handleResumeAutomation,
    dismissChatDraft,
  };
}
export type TaskControls = ReturnType<typeof useTaskControls>;
