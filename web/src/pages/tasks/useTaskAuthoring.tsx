import type { TaskSession } from "./useTaskSession";
import type { TaskData } from "./useTaskData";
import {
  forkHubPackage,
  exportTaskToHub,
  installHubPackage,
  listHubPackages,
  syncHubCatalog,
  hubSyncNotice,
  type HubPackage,
} from "../../hub-library";
import {
  createTaskWorkflow,
  createUniversalTask,
  instantiateTaskTemplate,
  isHubDraft,
  saveTaskGraph,
  updateUniversalTask,
  type TaskWorkflowRequest,
  type TaskTemplate,
  type UniversalTask,
} from "../../tasks";
export function useTaskAuthoring(session: TaskSession, taskData: TaskData) {
  async function handleCreateTask(input: Partial<UniversalTask>) {
    const { workflowGraph, ...createPayload } = input;
    let created = await createUniversalTask(session.reqCore, createPayload);
    if (workflowGraph && workflowGraph.nodes.length > 0) {
      created = (
        await saveTaskGraph(
          session.reqCore,
          created.id,
          workflowGraph,
          created.policyHash,
        )
      ).task;
    }
    if (session.composerState?.draftMemoryId) {
      await session.reqCore
        .request(
          `agents/v2/memories/${encodeURIComponent(session.composerState.draftMemoryId)}`,
          "DELETE",
        )
        .catch(() => {});
      void taskData.loadChatDrafts();
    }
    await taskData.loadTasks();
    session.setSelectedId(created.id);
    session.setActiveTab(
      workflowGraph && workflowGraph.nodes.length > 0 ? "workflows" : "tasks",
    );
    return created;
  }

  async function handleUpdateTask(id: string, input: Partial<UniversalTask>) {
    await updateUniversalTask(session.reqCore, id, input);
    await taskData.loadTasks();
    await taskData.loadSelectedDetail();
  }

  async function handleCreateWorkflow(req: TaskWorkflowRequest) {
    const res = await createTaskWorkflow(session.reqCore, req);
    await taskData.loadTasks();
    await taskData.loadAllEdges();
    session.setSelectedId(res.rootTask.id);
    session.setActiveTab("workflows");
  }

  async function handleUseTemplate(tpl: TaskTemplate) {
    session.setBusyTemplateId(tpl.id);
    session.setError("");
    session.setNotice("");
    try {
      const created = await instantiateTaskTemplate(session.reqCore, tpl.id, {
        status: "draft",
      });
      await taskData.loadTasks();
      session.setSelectedId(created.id);
      session.setLibraryOpen(false);
      session.setActiveTab("tasks");
    } catch (err) {
      session.setError(
        err instanceof Error
          ? err.message
          : session.t("Failed to use template"),
      );
    } finally {
      session.setBusyTemplateId("");
    }
  }

  async function handleInstallHubPackage(pkg: HubPackage) {
    session.setBusyHubId(pkg.id);
    session.setError("");
    session.setNotice("");
    try {
      const installed = await installHubPackage(session.reqCore, pkg.id, {
        version: pkg.version,
        payloadSha256: pkg.payloadSha256,
      });
      const view = await listHubPackages(session.reqCore).catch(() => null);
      if (view) session.setHubPackages(view.packages ?? []);
      if (installed.deployedTarget === "tasks") {
        const apps = await taskData.loadTasks();
        const imported = apps?.find(
          (a) =>
            isHubDraft(a) &&
            a.templateId === installed.id &&
            !session.tasks.some((old) => old.id === a.id),
        );
        if (imported) {
          session.setSelectedId(imported.id);
          session.setReview({ task: imported });
        }
        session.setLibraryOpen(false);
        session.setActiveTab("workflows");
      }
      session.setNotice(
        installed.deployedSummary ||
          `${session.t("Installed")}: ${installed.name}`,
      );
    } catch (err) {
      session.setError(
        err instanceof Error
          ? err.message
          : session.t("Failed to install Hub package"),
      );
    } finally {
      session.setBusyHubId("");
    }
  }

  async function handleForkHubPackage(pkg: HubPackage) {
    session.setBusyHubId(pkg.id);
    session.setError("");
    session.setNotice("");
    try {
      const forked = await forkHubPackage(session.reqCore, {
        packageId: pkg.id,
      });
      const view = await listHubPackages(session.reqCore).catch(() => null);
      if (view) session.setHubPackages(view.packages ?? []);
      await taskData.loadTasks();
      session.setLibraryOpen(false);
      session.setActiveTab("workflows");
      if (forked.task?.id) session.setSelectedId(forked.task.id);
      session.setNotice(
        `${session.t("Forked")}: ${forked.task?.name || pkg.name}`,
      );
    } catch (err) {
      session.setError(
        err instanceof Error
          ? err.message
          : session.t("Failed to fork package"),
      );
    } finally {
      session.setBusyHubId("");
    }
  }

  async function handleSyncLiveHub() {
    session.setSyncingHub(true);
    session.setError("");
    session.setNotice("");
    try {
      const res = await syncHubCatalog(session.reqCore);
      session.setHubPackages(res.packages ?? []);
      return hubSyncNotice(res, session.t);
    } catch (err) {
      session.setError(
        err instanceof Error ? err.message : session.t("Live Hub sync failed"),
      );
    } finally {
      session.setSyncingHub(false);
    }
  }

  async function handlePublishTaskToHub(task: UniversalTask) {
    session.setBusyId(task.id);
    session.setError("");
    session.setNotice("");
    try {
      const pub = await exportTaskToHub(session.reqCore, {
        taskId: task.id,
        description: task.goalObjective,
      });
      const view = await listHubPackages(session.reqCore).catch(() => null);
      if (view) session.setHubPackages(view.packages ?? []);
      session.setNotice(
        `${session.t("Published to Hub")}: ${pub.name} (${pub.version})`,
      );
    } catch (err) {
      session.setError(
        err instanceof Error
          ? err.message
          : session.t("Failed to publish to Hub"),
      );
    } finally {
      session.setBusyId("");
    }
  }

  return {
    handleCreateTask,
    handleUpdateTask,
    handleCreateWorkflow,
    handleUseTemplate,
    handleInstallHubPackage,
    handleForkHubPackage,
    handleSyncLiveHub,
    handlePublishTaskToHub,
  };
}
export type TaskAuthoring = ReturnType<typeof useTaskAuthoring>;
