import { useState } from "react";
import type { TaskSession } from "./useTaskSession";
import type { TaskData } from "./useTaskData";
import { type FormEvent } from "react";
import {
  activateUniversalTask,
  approveTaskRevision,
  needsStepUpToActivate,
  researchNode,
  reflectTaskNow,
  rejectTaskRevision,
  requestTaskStepUpToken,
  rollbackTaskRevision,
  isHubDraft,
  saveTaskGraph,
  updateUniversalTask,
  type ReflectionPolicy,
  type TaskRevision,
  type UniversalTask,
  type WorkflowGraph,
} from "../../tasks";
import { requestPasskeyStepUpToken } from "../../wallets";
export function useTaskApprovals(session: TaskSession, taskData: TaskData) {
  const [routeReview, setRouteReview] = useState<UniversalTask | null>(null);
  async function handleActivate(
    task: UniversalTask,
    token?: string,
    reviewed = false,
  ) {
    if (isHubDraft(task)) {
      session.setReview({ task });
      return;
    }
    if (
      !token &&
      !reviewed &&
      task.goalDomain !== "mining" &&
      task.execMode !== "standalone" &&
      (task.workflowGraph?.nodes.some(researchNode) ||
        task.attachments?.aiProvider ||
        task.workflowGraph?.nodes.some(
          (n) =>
            n.kind === "ai_governor" &&
            n.config?.provider &&
            n.config.provider !== "auto",
        ))
    ) {
      setRouteReview(task);
      return;
    }
    session.setBusyId(task.id);
    session.setError("");
    try {
      await activateUniversalTask(
        session.reqCore,
        task.id,
        token,
        task.goalDomain !== "mining" && task.execMode !== "standalone"
          ? task.policyHash
          : undefined,
      );
      await taskData.loadTasks();
      await taskData.loadSelectedDetail();
      session.setStepUpTarget(null);
      session.setStepUpPassword("");
      session.setStepUpError("");
    } catch (err) {
      if (token) throw err;
      const msg =
        err instanceof Error ? err.message : session.t("Activation refused");
      if (
        needsStepUpToActivate(task) ||
        msg.toLowerCase().includes("step-up") ||
        msg.toLowerCase().includes("step_up")
      ) {
        session.setStepUpError("");
        session.setStepUpTarget({ kind: "activate", task });
      } else {
        session.setError(msg);
      }
    } finally {
      session.setBusyId("");
    }
  }

  async function handleSaveGraph(
    taskId: string,
    graph: WorkflowGraph,
    policyHash: string,
  ) {
    session.setError("");
    try {
      const res = await saveTaskGraph(
        session.reqCore,
        taskId,
        graph,
        policyHash,
      );
      session.setTasks((prev) =>
        prev.map((item) => (item.id === res.task.id ? res.task : item)),
      );
      await taskData.loadSelectedDetail();
    } catch (err) {
      session.setError(
        err instanceof Error
          ? err.message
          : session.t("Failed to save workflow graph"),
      );
      throw err;
    }
  }

  async function handleUpdateReflectionPolicy(
    task: UniversalTask,
    policy: ReflectionPolicy,
  ) {
    session.setBusyId(task.id);
    session.setError("");
    try {
      await updateUniversalTask(session.reqCore, task.id, {
        reflectionPolicy: policy,
      });
      await taskData.loadTasks();
      await taskData.loadSelectedDetail();
    } catch (err) {
      session.setError(
        err instanceof Error ? err.message : session.t("Failed to update task"),
      );
    } finally {
      session.setBusyId("");
    }
  }

  async function handleReflectNow(task: UniversalTask) {
    session.setReflectBusyId(task.id);
    session.setError("");
    try {
      await reflectTaskNow(session.reqCore, task.id);
      await taskData.loadTasks();
      await taskData.loadSelectedDetail();
    } catch (err) {
      session.setError(
        err instanceof Error ? err.message : session.t("Reflection failed"),
      );
    } finally {
      session.setReflectBusyId("");
    }
  }

  async function handleApproveRevision(
    task: UniversalTask,
    revision: TaskRevision,
    token?: string,
  ) {
    session.setBusyId(task.id);
    session.setError("");
    try {
      await approveTaskRevision(session.reqCore, task.id, revision.id, token);
      await taskData.loadTasks();
      await taskData.loadSelectedDetail();
      session.setStepUpTarget(null);
      session.setStepUpPassword("");
      session.setStepUpError("");
    } catch (err) {
      if (token) throw err;
      const msg =
        err instanceof Error
          ? err.message
          : session.t("Revision approval refused");
      if (
        needsStepUpToActivate(task) ||
        msg.toLowerCase().includes("step-up") ||
        msg.toLowerCase().includes("step_up")
      ) {
        session.setStepUpError("");
        session.setStepUpTarget({
          kind: "approve_revision",
          task,
          revision,
        });
      } else {
        session.setError(msg);
      }
    } finally {
      session.setBusyId("");
    }
  }

  async function handleRejectRevision(
    task: UniversalTask,
    revision: TaskRevision,
  ) {
    session.setBusyId(task.id);
    session.setError("");
    try {
      await rejectTaskRevision(session.reqCore, task.id, revision.id);
      await taskData.loadSelectedDetail();
    } catch (err) {
      session.setError(
        err instanceof Error
          ? err.message
          : session.t("Failed to reject revision"),
      );
    } finally {
      session.setBusyId("");
    }
  }

  async function handleRollbackRevision(
    task: UniversalTask,
    revision: TaskRevision,
  ) {
    session.setBusyId(task.id);
    session.setError("");
    try {
      await rollbackTaskRevision(session.reqCore, task.id, revision.id);
      await taskData.loadTasks();
      await taskData.loadSelectedDetail();
    } catch (err) {
      session.setError(
        err instanceof Error
          ? err.message
          : session.t("Failed to rollback revision"),
      );
    } finally {
      session.setBusyId("");
    }
  }

  async function submitStepUpPassword(e: FormEvent) {
    e.preventDefault();
    if (!session.stepUpTarget || !session.stepUpPassword.trim()) {
      session.setStepUpError(session.t("Owner password is required."));
      return;
    }
    session.setStepUpBusy(true);
    session.setStepUpError("");
    try {
      const token = await requestTaskStepUpToken(
        session.reqCore,
        session.stepUpPassword,
        session.stepUpTarget.task.id,
      );
      if (session.stepUpTarget.kind === "approve_revision") {
        await handleApproveRevision(
          session.stepUpTarget.task,
          session.stepUpTarget.revision,
          token,
        );
      } else {
        await handleActivate(session.stepUpTarget.task, token);
      }
    } catch (err) {
      session.setStepUpError(
        err instanceof Error ? err.message : session.t("Confirmation failed"),
      );
    } finally {
      session.setStepUpBusy(false);
    }
  }

  async function submitStepUpPasskey() {
    if (!session.stepUpTarget) return;
    session.setStepUpBusy(true);
    session.setStepUpError("");
    try {
      const res = await requestPasskeyStepUpToken(
        session.reqCore,
        "task-activate",
        session.stepUpTarget.task.id,
      );
      if (session.stepUpTarget.kind === "approve_revision") {
        await handleApproveRevision(
          session.stepUpTarget.task,
          session.stepUpTarget.revision,
          res.stepUpToken,
        );
      } else {
        await handleActivate(session.stepUpTarget.task, res.stepUpToken);
      }
    } catch (err) {
      session.setStepUpError(
        err instanceof Error
          ? err.message
          : session.t("Passkey verification failed"),
      );
    } finally {
      session.setStepUpBusy(false);
    }
  }

  return {
    routeReview,
    setRouteReview,
    handleActivate,
    handleSaveGraph,
    handleUpdateReflectionPolicy,
    handleReflectNow,
    handleApproveRevision,
    handleRejectRevision,
    handleRollbackRevision,
    submitStepUpPassword,
    submitStepUpPasskey,
  };
}
export type TaskApprovals = ReturnType<typeof useTaskApprovals>;
