import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
} from "react";
import {
  getAutomationState,
  listNotifications,
  setAutomationState,
  TRIGGER_DRAFT_KEY,
  type AutomationControlState,
} from "../automation";
import {
  parseTaskDraftMemory,
  type AgentV2Memory,
  type ParsedTaskDraft,
} from "../agents-v2";
import {
  exportTaskToHub,
  installHubPackage,
  listHubPackages,
  syncLiveHub,
  type HubPackage,
} from "../cloud";
import { forkHubPackage } from "../hub-library";
import { EventTriggersPanel } from "../components/automation/EventTriggersPanel";
import { Dialog } from "../components/shared";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { StatusDotRail } from "../components/StatusDotRail";
import { mapWithConcurrency } from "../lib/rpc-pace";
import { StepUpModal } from "../components/wallets/StepUpModal";
import { Layers, Plus, Settings, Shield } from "../icons";
import {
  fetchPortfolioDrawdown,
  resetPortfolioDrawdown,
  type PortfolioDrawdownStatus,
} from "../trade-engine";
import {
  activateUniversalTask,
  addTaskEdge,
  approveTaskRevision,
  createTaskSwarm,
  createUniversalTask,
  deleteTaskEdge,
  deleteUniversalTask,
  getTaskDetail,
  instantiateTaskTemplate,
  killAllUniversalTasks,
  listAllTaskEdges,
  listTaskLibraries,
  listUniversalTasks,
  needsStepUpToActivate,
  pauseUniversalTask,
  reflectTaskNow,
  rejectTaskRevision,
  requestTaskStepUpToken,
  rollbackTaskRevision,
  runUniversalTaskNow,
  saveTaskGraph,
  stopUniversalTask,
  updateUniversalTask,
  type EdgeCondition,
  type GoalDomain,
  type ReflectionPolicy,
  type SwarmRequest,
  type TaskDetail,
  type TaskEdge,
  type TaskLibraries,
  type TaskRevision,
  type TaskTemplate,
  type UniversalTask,
  type WorkflowGraph,
} from "../tasks";
import { useUI } from "../ui-preferences";
import { listEVMWallets, type EVMWallet } from "../evm-wallets";
import {
  fetchWalletBalance,
  listVenueAccounts,
  listWalletClusters,
  listWallets,
  requestPasskeyStepUpToken,
  type SolanaWallet,
  type VenueAccountPublic,
  type WalletBalanceResult,
  type WalletCluster,
  type WalletSecurityPosture,
} from "../wallets";
import { useWorkspace } from "../workspace";
import {
  TaskComposerModal,
  type ComposerMode,
  type TaskComposerDraftSeed,
} from "./TaskComposerModal";
import { TaskLibraryModal } from "./TaskLibraryModal";
import { TaskRunInspector } from "./TaskRunInspector";
import { TaskWorkflowView } from "./TaskWorkflowView";
import { TaskListSidebar } from "../components/tasks/TaskListSidebar";
import "./TasksWorkspace.css";

type TasksTab = "tasks" | "triggers" | "alerts" | "workflows";

function hasPendingTriggerDraft(): boolean {
  try {
    return Boolean(
      typeof sessionStorage !== "undefined" &&
      sessionStorage.getItem(TRIGGER_DRAFT_KEY),
    );
  } catch {
    return false;
  }
}

export function TasksWorkspace() {
  const { t } = useUI();
  const {
    core,
    streamClient,
    navigate,
    openSettingsModal,
    pushNotification,
    setNoticesOpen,
    agents,
    launchChatPrompt,
  } = useWorkspace();

  const reqCore = useMemo(
    () => ({
      mode: core.mode,
      instanceId: core.instanceId,
      request: core.request,
      stream: core.stream,
    }),
    [core.mode, core.instanceId, core.request, core.stream],
  );

  const [activeTab, setActiveTab] = useState<TasksTab>(() =>
    hasPendingTriggerDraft() ? "triggers" : "tasks",
  );
  const [tasks, setTasks] = useState<UniversalTask[]>([]);
  const [edges, setEdges] = useState<TaskEdge[]>([]);
  const [libraries, setLibraries] = useState<TaskLibraries | null>(null);
  const [hubPackages, setHubPackages] = useState<HubPackage[]>([]);
  const [busyHubId, setBusyHubId] = useState("");
  const [syncingHub, setSyncingHub] = useState(false);
  const setNotice = useCallback(
    (msg: string) => {
      const clean = msg.trim();
      if (!clean) return;
      pushNotification({
        source: "tasks",
        tone: "success",
        styleOverride: "toast",
        title: clean,
        dedupeKey: `tasks-notice:${clean}`,
        durationMs: 3800,
      });
    },
    [pushNotification],
  );
  const [wallets, setWallets] = useState<SolanaWallet[]>([]);
  const [clusters, setClusters] = useState<WalletCluster[]>([]);
  const [evmWallets, setEvmWallets] = useState<EVMWallet[]>([]);
  const [venueAccounts, setVenueAccounts] = useState<VenueAccountPublic[]>([]);
  const [securityPosture, setSecurityPosture] =
    useState<WalletSecurityPosture | null>(null);
  const [selectedId, setSelectedId] = useState("");
  const [detail, setDetail] = useState<TaskDetail | null>(null);
  const [automationState, setAutomationStateLocal] =
    useState<AutomationControlState | null>(null);
  const [unreadAlerts, setUnreadAlerts] = useState(0);
  const [chatDrafts, setChatDrafts] = useState<ParsedTaskDraft[]>([]);

  const [goalFilter, setGoalFilter] = useState<"" | GoalDomain>("");
  const [searchInput, setSearchInput] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");

  const [composerState, setComposerState] = useState<{
    mode: ComposerMode;
    editTask?: UniversalTask | null;
    draft?: TaskComposerDraftSeed | null;
    draftMemoryId?: string;
  } | null>(null);
  const [libraryOpen, setLibraryOpen] = useState(false);
  const [triggerCreateOpen, setTriggerCreateOpen] = useState(false);
  const [killConfirmOpen, setKillConfirmOpen] = useState(false);
  const [drawdownStatus, setDrawdownStatus] =
    useState<PortfolioDrawdownStatus | null>(null);
  const [resettingDd, setResettingDd] = useState(false);

  const [busyId, setBusyId] = useState("");
  const [reflectBusyId, setReflectBusyId] = useState("");
  const [busyTemplateId, setBusyTemplateId] = useState("");
  const setError = useCallback(
    (msg: string) => {
      const clean = msg.trim();
      if (!clean) return;
      pushNotification({
        source: "tasks",
        tone: "error",
        styleOverride: "toast",
        sound: "error",
        title: clean,
        dedupeKey: `tasks-err:${clean}`,
        durationMs: 5500,
      });
    },
    [pushNotification],
  );

  const [stepUpTarget, setStepUpTarget] = useState<
    | { kind: "activate"; task: UniversalTask }
    | { kind: "approve_revision"; task: UniversalTask; revision: TaskRevision }
    | null
  >(null);
  const [stepUpPassword, setStepUpPassword] = useState("");
  const [stepUpError, setStepUpError] = useState("");
  const [stepUpBusy, setStepUpBusy] = useState(false);

  // Debounce search input by 250ms to prevent rapid query bursts.
  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedSearch(searchInput.trim());
    }, 250);
    return () => window.clearTimeout(timer);
  }, [searchInput]);

  // Pick up cross-page TRIGGER_DRAFT_KEY or fased.task.draft.v1 handoff from News / Trade / DeFi Pools.
  useEffect(() => {
    const consumeDraftHandoffs = () => {
      if (hasPendingTriggerDraft()) {
        setActiveTab("triggers");
      }
      try {
        const raw = sessionStorage.getItem("fased.task.draft.v1");
        if (raw) {
          sessionStorage.removeItem("fased.task.draft.v1");
          const parsed = JSON.parse(raw) as TaskComposerDraftSeed;
          if (parsed && typeof parsed === "object") {
            setActiveTab("tasks");
            setComposerState({ mode: "single", draft: parsed });
          }
        }
      } catch {}
    };
    consumeDraftHandoffs();
    window.addEventListener("hashchange", consumeDraftHandoffs);
    return () => {
      window.removeEventListener("hashchange", consumeDraftHandoffs);
    };
  }, []);

  const mountedRef = useRef(true);
  const tasksReqRef = useRef(0);
  const autoMetaReqRef = useRef(0);
  const draftsReqRef = useRef(0);
  const detailReqRef = useRef(0);
  const edgesReqRef = useRef(0);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const loadTasks = useCallback(async () => {
    if (reqCore.mode !== "ready") return;
    const epoch = ++tasksReqRef.current;
    setError("");
    try {
      const taskList = await listUniversalTasks(reqCore, {
        goal: goalFilter,
        q: debouncedSearch,
        limit: 200,
      });
      if (!mountedRef.current || epoch !== tasksReqRef.current) return;
      setTasks(taskList);
      setSelectedId((prev) => {
        if (prev && taskList.some((item) => item.id === prev)) return prev;
        return taskList[0]?.id ?? "";
      });
    } catch (err) {
      if (!mountedRef.current || epoch !== tasksReqRef.current) return;
      setError(err instanceof Error ? err.message : t("Failed to load tasks"));
    }
  }, [reqCore, goalFilter, debouncedSearch, t]);

  const loadAutomationMeta = useCallback(async () => {
    if (reqCore.mode !== "ready") return;
    const epoch = ++autoMetaReqRef.current;
    try {
      const [st, ntfs] = await Promise.all([
        getAutomationState(reqCore).catch(() => null),
        listNotifications(reqCore, { unreadOnly: true, limit: 1 }).catch(
          () => null,
        ),
      ]);
      if (!mountedRef.current || epoch !== autoMetaReqRef.current) return;
      if (st) setAutomationStateLocal(st);
      if (ntfs) setUnreadAlerts(ntfs.unreadCount ?? 0);
    } catch {}
  }, [reqCore]);

  const loadChatDrafts = useCallback(async () => {
    if (reqCore.mode !== "ready") return;
    const epoch = ++draftsReqRef.current;
    const profileId = agents.profileId || "trading-analyst";
    try {
      const res = await reqCore.request<{ memories?: AgentV2Memory[] }>(
        `agents/v2/memories?profileId=${encodeURIComponent(profileId)}&scope=task_draft&limit=20`,
      );
      if (!mountedRef.current || epoch !== draftsReqRef.current) return;
      const parsed = (res.memories ?? [])
        .map(parseTaskDraftMemory)
        .filter((d): d is ParsedTaskDraft => d !== null);
      setChatDrafts(parsed);
    } catch {
      if (!mountedRef.current || epoch !== draftsReqRef.current) return;
      setChatDrafts([]);
    }
  }, [reqCore, agents.profileId]);

  useEffect(() => {
    if (reqCore.mode !== "ready") return;
    let cancelled = false;
    void Promise.all([
      listTaskLibraries(reqCore)
        .then((libs) => {
          if (!cancelled) setLibraries(libs);
        })
        .catch(() => {}),
      listHubPackages(reqCore)
        .then((view) => {
          if (!cancelled) setHubPackages(view.packages ?? []);
        })
        .catch(() => {}),
      listWallets(reqCore)
        .then((res) => {
          if (cancelled) return;
          setWallets(res.wallets ?? []);
          if (res.security) setSecurityPosture(res.security);
        })
        .catch(() => {}),
      listWalletClusters(reqCore)
        .then((res) => {
          if (!cancelled) setClusters(res.clusters ?? []);
        })
        .catch(() => {}),
      listEVMWallets(reqCore)
        .then((res) => {
          if (!cancelled) setEvmWallets(res.wallets ?? []);
        })
        .catch(() => {}),
      listVenueAccounts(reqCore)
        .then((res) => {
          if (!cancelled) setVenueAccounts(res.accounts ?? []);
        })
        .catch(() => {}),
      loadAutomationMeta(),
      loadChatDrafts(),
    ]);
    return () => {
      cancelled = true;
    };
  }, [reqCore, loadAutomationMeta, loadChatDrafts]);

  const loadSelectedDetail = useCallback(async () => {
    const epoch = ++detailReqRef.current;
    if (reqCore.mode !== "ready" || !selectedId) {
      setDetail(null);
      return;
    }
    try {
      const res = await getTaskDetail(reqCore, selectedId);
      if (!mountedRef.current || epoch !== detailReqRef.current) return;
      setDetail(res);
    } catch {
      // Task may have been deleted; list reload resolves cleanly.
    }
  }, [reqCore, selectedId]);

  const loadAllEdges = useCallback(async () => {
    const epoch = ++edgesReqRef.current;
    if (reqCore.mode !== "ready") {
      setEdges([]);
      return;
    }
    try {
      const list = await listAllTaskEdges(reqCore);
      if (!mountedRef.current || epoch !== edgesReqRef.current) return;
      setEdges(list);
    } catch {
      if (!mountedRef.current || epoch !== edgesReqRef.current) return;
      setEdges([]);
    }
  }, [reqCore]);

  useEffect(() => {
    void loadTasks();
  }, [loadTasks]);

  useEffect(() => {
    void loadSelectedDetail();
  }, [loadSelectedDetail]);

  useEffect(() => {
    if (activeTab === "workflows") void loadAllEdges();
  }, [activeTab, loadAllEdges, tasks.length]);

  const reloadRef = useRef({
    loadTasks,
    loadSelectedDetail,
    loadAutomationMeta,
    loadAllEdges,
    activeTab,
  });
  reloadRef.current = {
    loadTasks,
    loadSelectedDetail,
    loadAutomationMeta,
    loadAllEdges,
    activeTab,
  };

  useEffect(() => {
    if (!streamClient || reqCore.mode !== "ready") return;
    let timer: number | undefined;
    const schedule = () => {
      if (typeof document !== "undefined" && document.hidden) return;
      if (timer !== undefined) window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        timer = undefined;
        void reloadRef.current.loadTasks();
        void reloadRef.current.loadSelectedDetail();
        if (
          reloadRef.current.activeTab !== "triggers" &&
          reloadRef.current.activeTab !== "alerts"
        ) {
          void reloadRef.current.loadAutomationMeta();
        }
        if (reloadRef.current.activeTab === "workflows") {
          void reloadRef.current.loadAllEdges();
        }
      }, 200);
    };
    const onManualRefresh = () => {
      void reloadRef.current.loadTasks();
      void reloadRef.current.loadSelectedDetail();
      void reloadRef.current.loadAutomationMeta();
      if (reloadRef.current.activeTab === "workflows") {
        void reloadRef.current.loadAllEdges();
      }
    };
    window.addEventListener("fased:workspace-refresh", onManualRefresh);
    const unsubTasks = streamClient.subscribe("tasks", schedule);
    const unsubAuto = streamClient.subscribe("automation", schedule);
    return () => {
      if (timer !== undefined) window.clearTimeout(timer);
      window.removeEventListener("fased:workspace-refresh", onManualRefresh);
      unsubTasks();
      unsubAuto();
    };
  }, [streamClient, reqCore.mode]);

  const internalWallets = useMemo(
    () =>
      wallets.filter(
        (w) =>
          w.custody === "native_signer" &&
          w.role !== "vault" &&
          w.role !== "watch" &&
          !w.policy.frozen,
      ),
    [wallets],
  );
  const [walletBalances, setWalletBalances] = useState<
    Record<string, WalletBalanceResult>
  >({});

  useEffect(() => {
    if (
      !composerState ||
      reqCore.mode !== "ready" ||
      internalWallets.length === 0
    )
      return;
    let cancelled = false;
    void mapWithConcurrency(
      internalWallets.slice(0, 8),
      2,
      async (w) => {
        try {
          const bal = await fetchWalletBalance(reqCore, w.id);
          if (!cancelled) {
            setWalletBalances((prev) => ({ ...prev, [w.id]: bal }));
          }
        } catch {}
      },
      { minWaveDelayMs: 550, isCancelled: () => cancelled },
    );
    return () => {
      cancelled = true;
    };
  }, [composerState, internalWallets, reqCore]);

  const selectedTask = useMemo(
    () => tasks.find((item) => item.id === selectedId) ?? detail?.task ?? null,
    [tasks, selectedId, detail],
  );

  const metrics = useMemo(() => {
    let active = 0;
    for (const item of tasks) {
      if (item.status === "active") active++;
    }
    return { total: tasks.length, active };
  }, [tasks]);

  async function handleCreateTask(input: Partial<UniversalTask>) {
    const { workflowGraph, ...createPayload } = input;
    const created = await createUniversalTask(reqCore, createPayload);
    if (workflowGraph && workflowGraph.nodes.length > 0) {
      await saveTaskGraph(reqCore, created.id, workflowGraph);
    }
    if (composerState?.draftMemoryId) {
      await reqCore
        .request(
          `agents/v2/memories/${encodeURIComponent(composerState.draftMemoryId)}`,
          "DELETE",
        )
        .catch(() => {});
      void loadChatDrafts();
    }
    await loadTasks();
    setSelectedId(created.id);
    setActiveTab(
      workflowGraph && workflowGraph.nodes.length > 0 ? "workflows" : "tasks",
    );
  }

  async function handleUpdateTask(id: string, input: Partial<UniversalTask>) {
    await updateUniversalTask(reqCore, id, input);
    await loadTasks();
    await loadSelectedDetail();
  }

  async function handleCreateWorkflow(req: SwarmRequest) {
    const res = await createTaskSwarm(reqCore, req);
    await loadTasks();
    await loadAllEdges();
    setSelectedId(res.rootTask.id);
    setActiveTab("workflows");
  }

  async function handleUseTemplate(tpl: TaskTemplate) {
    setBusyTemplateId(tpl.id);
    setError("");
    setNotice("");
    try {
      const created = await instantiateTaskTemplate(reqCore, tpl.id, {
        status: "draft",
      });
      await loadTasks();
      setSelectedId(created.id);
      setLibraryOpen(false);
      setActiveTab("tasks");
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to use template"),
      );
    } finally {
      setBusyTemplateId("");
    }
  }

  async function handleInstallHubPackage(pkg: HubPackage) {
    setBusyHubId(pkg.id);
    setError("");
    setNotice("");
    try {
      const installed = await installHubPackage(reqCore, pkg.id, {
        version: pkg.version,
        payloadSha256: pkg.payloadSha256,
      });
      const view = await listHubPackages(reqCore).catch(() => null);
      if (view) setHubPackages(view.packages ?? []);
      if (installed.deployedTarget === "tasks") {
        await loadTasks();
        setLibraryOpen(false);
        setActiveTab("workflows");
      }
      setNotice(
        installed.deployedSummary || `${t("Installed")}: ${installed.name}`,
      );
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to install Hub package"),
      );
    } finally {
      setBusyHubId("");
    }
  }

  async function handleForkHubPackage(pkg: HubPackage) {
    setBusyHubId(pkg.id);
    setError("");
    setNotice("");
    try {
      const forked = await forkHubPackage(reqCore, { packageId: pkg.id });
      const view = await listHubPackages(reqCore).catch(() => null);
      if (view) setHubPackages(view.packages ?? []);
      await loadTasks();
      setLibraryOpen(false);
      setActiveTab("workflows");
      setNotice(`${t("Forked")}: ${forked.task?.name || pkg.name}`);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to fork package"),
      );
    } finally {
      setBusyHubId("");
    }
  }

  async function handleSyncLiveHub() {
    setSyncingHub(true);
    setError("");
    setNotice("");
    try {
      const res = await syncLiveHub(reqCore);
      setHubPackages(res.packages ?? []);
      setNotice(
        `${t("Live Hub synced")}: ${res.synced} ${t("new")} · ${res.packages.length} ${t("total")}`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Live Hub sync failed"));
    } finally {
      setSyncingHub(false);
    }
  }

  async function handlePublishTaskToHub(task: UniversalTask) {
    setBusyId(task.id);
    setError("");
    setNotice("");
    try {
      const pub = await exportTaskToHub(reqCore, {
        taskId: task.id,
        description: task.goalObjective,
      });
      const view = await listHubPackages(reqCore).catch(() => null);
      if (view) setHubPackages(view.packages ?? []);
      setNotice(`${t("Published to Hub")}: ${pub.name} (${pub.version})`);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to publish to Hub"),
      );
    } finally {
      setBusyId("");
    }
  }

  async function handleActivate(task: UniversalTask, token?: string) {
    setBusyId(task.id);
    setError("");
    try {
      await activateUniversalTask(reqCore, task.id, token);
      await loadTasks();
      await loadSelectedDetail();
      setStepUpTarget(null);
      setStepUpPassword("");
      setStepUpError("");
    } catch (err) {
      if (token) throw err;
      const msg = err instanceof Error ? err.message : t("Activation refused");
      if (
        needsStepUpToActivate(task) ||
        msg.toLowerCase().includes("step-up") ||
        msg.toLowerCase().includes("step_up")
      ) {
        setStepUpError("");
        setStepUpTarget({ kind: "activate", task });
      } else {
        setError(msg);
      }
    } finally {
      setBusyId("");
    }
  }

  async function handleSaveGraph(taskId: string, graph: WorkflowGraph) {
    setError("");
    try {
      const res = await saveTaskGraph(reqCore, taskId, graph);
      setTasks((prev) =>
        prev.map((item) => (item.id === res.task.id ? res.task : item)),
      );
      await loadSelectedDetail();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to save workflow graph"),
      );
    }
  }

  async function handleUpdateReflectionPolicy(
    task: UniversalTask,
    policy: ReflectionPolicy,
  ) {
    setBusyId(task.id);
    setError("");
    try {
      await updateUniversalTask(reqCore, task.id, {
        reflectionPolicy: policy,
      });
      await loadTasks();
      await loadSelectedDetail();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to update task"));
    } finally {
      setBusyId("");
    }
  }

  async function handleReflectNow(task: UniversalTask) {
    setReflectBusyId(task.id);
    setError("");
    try {
      await reflectTaskNow(reqCore, task.id);
      await loadTasks();
      await loadSelectedDetail();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Reflection failed"));
    } finally {
      setReflectBusyId("");
    }
  }

  async function handleApproveRevision(
    task: UniversalTask,
    revision: TaskRevision,
    token?: string,
  ) {
    setBusyId(task.id);
    setError("");
    try {
      await approveTaskRevision(reqCore, task.id, revision.id, token);
      await loadTasks();
      await loadSelectedDetail();
      setStepUpTarget(null);
      setStepUpPassword("");
      setStepUpError("");
    } catch (err) {
      if (token) throw err;
      const msg =
        err instanceof Error ? err.message : t("Revision approval refused");
      if (
        needsStepUpToActivate(task) ||
        msg.toLowerCase().includes("step-up") ||
        msg.toLowerCase().includes("step_up")
      ) {
        setStepUpError("");
        setStepUpTarget({ kind: "approve_revision", task, revision });
      } else {
        setError(msg);
      }
    } finally {
      setBusyId("");
    }
  }

  async function handleRejectRevision(
    task: UniversalTask,
    revision: TaskRevision,
  ) {
    setBusyId(task.id);
    setError("");
    try {
      await rejectTaskRevision(reqCore, task.id, revision.id);
      await loadSelectedDetail();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to reject revision"),
      );
    } finally {
      setBusyId("");
    }
  }

  async function handleRollbackRevision(
    task: UniversalTask,
    revision: TaskRevision,
  ) {
    setBusyId(task.id);
    setError("");
    try {
      await rollbackTaskRevision(reqCore, task.id, revision.id);
      await loadTasks();
      await loadSelectedDetail();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to rollback revision"),
      );
    } finally {
      setBusyId("");
    }
  }

  async function submitStepUpPassword(e: FormEvent) {
    e.preventDefault();
    if (!stepUpTarget || !stepUpPassword.trim()) {
      setStepUpError(t("Owner password is required."));
      return;
    }
    setStepUpBusy(true);
    setStepUpError("");
    try {
      const token = await requestTaskStepUpToken(
        reqCore,
        stepUpPassword,
        stepUpTarget.task.id,
      );
      if (stepUpTarget.kind === "approve_revision") {
        await handleApproveRevision(
          stepUpTarget.task,
          stepUpTarget.revision,
          token,
        );
      } else {
        await handleActivate(stepUpTarget.task, token);
      }
    } catch (err) {
      setStepUpError(
        err instanceof Error ? err.message : t("Confirmation failed"),
      );
    } finally {
      setStepUpBusy(false);
    }
  }

  async function submitStepUpPasskey() {
    if (!stepUpTarget) return;
    setStepUpBusy(true);
    setStepUpError("");
    try {
      const res = await requestPasskeyStepUpToken(
        reqCore,
        "task-activate",
        stepUpTarget.task.id,
      );
      if (stepUpTarget.kind === "approve_revision") {
        await handleApproveRevision(
          stepUpTarget.task,
          stepUpTarget.revision,
          res.stepUpToken,
        );
      } else {
        await handleActivate(stepUpTarget.task, res.stepUpToken);
      }
    } catch (err) {
      setStepUpError(
        err instanceof Error ? err.message : t("Passkey verification failed"),
      );
    } finally {
      setStepUpBusy(false);
    }
  }

  async function handlePause(task: UniversalTask) {
    setBusyId(task.id);
    setError("");
    try {
      await pauseUniversalTask(reqCore, task.id, "Paused by owner");
      await loadTasks();
      await loadSelectedDetail();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to pause task"));
    } finally {
      setBusyId("");
    }
  }

  async function handleStop(task: UniversalTask) {
    setBusyId(task.id);
    setError("");
    try {
      await stopUniversalTask(reqCore, task.id);
      await loadTasks();
      await loadSelectedDetail();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to stop task"));
    } finally {
      setBusyId("");
    }
  }

  async function handleRunNow(task: UniversalTask) {
    setBusyId(task.id);
    setError("");
    try {
      await runUniversalTaskNow(reqCore, task.id);
      await loadTasks();
      await loadSelectedDetail();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Run failed"));
    } finally {
      setBusyId("");
    }
  }

  async function handleDelete(task: UniversalTask) {
    setBusyId(task.id);
    setError("");
    try {
      await deleteUniversalTask(reqCore, task.id);
      if (selectedId === task.id) setSelectedId("");
      await loadTasks();
      if (activeTab === "workflows") await loadAllEdges();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Delete failed"));
    } finally {
      setBusyId("");
    }
  }

  async function handleAddEdge(
    parentTaskId: string,
    childTaskId: string,
    condition: EdgeCondition,
  ) {
    setError("");
    try {
      await addTaskEdge(reqCore, parentTaskId, childTaskId, condition);
      await loadSelectedDetail();
      if (activeTab === "workflows") await loadAllEdges();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to link step"));
    }
  }

  async function handleDeleteEdge(taskId: string, edgeId: string) {
    setError("");
    try {
      await deleteTaskEdge(reqCore, taskId, edgeId);
      await loadSelectedDetail();
      if (activeTab === "workflows") await loadAllEdges();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to remove link"));
    }
  }

  useEffect(() => {
    if (reqCore.mode !== "ready") return;
    let alive = true;
    const pull = () => {
      fetchPortfolioDrawdown(reqCore)
        .then((st) => {
          if (alive) setDrawdownStatus(st);
        })
        .catch(() => {});
    };
    pull();
    const timer = window.setInterval(pull, 15000);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, [reqCore]);

  async function handleResetTasksDrawdown() {
    if (reqCore.mode !== "ready") return;
    setResettingDd(true);
    try {
      const fresh = await resetPortfolioDrawdown(reqCore);
      setDrawdownStatus(fresh);
      setNotice(t("Breaker reset"));
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Reset failed"));
    } finally {
      setResettingDd(false);
    }
  }

  async function handleEmergencyStopConfirm() {
    setBusyId("__kill_all__");
    setError("");
    try {
      await killAllUniversalTasks(reqCore);
      setKillConfirmOpen(false);
      await Promise.all([
        loadTasks(),
        loadSelectedDetail(),
        loadAutomationMeta(),
      ]);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Emergency stop failed"));
    } finally {
      setBusyId("");
    }
  }

  async function handleResumeAutomation(action: "unkill" | "resume") {
    setBusyId("__resume__");
    setError("");
    try {
      const next = await setAutomationState(reqCore, action);
      setAutomationStateLocal(next);
      await loadTasks();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to resume automation"),
      );
    } finally {
      setBusyId("");
    }
  }

  async function dismissChatDraft(id: string) {
    try {
      await reqCore.request(
        `agents/v2/memories/${encodeURIComponent(id)}`,
        "DELETE",
      );
      setChatDrafts((prev) => prev.filter((d) => d.id !== id));
    } catch {}
  }

  if (reqCore.mode !== "ready") {
    return (
      <section className="wt-pane-shell tsk-shell" aria-label={t("Tasks")}>
        <div className="f-panel tsk-empty-panel">
          <h1>{t("Tasks")}</h1>
          <button
            type="button"
            className="primary"
            onClick={() => openSettingsModal("security")}
          >
            {t("Connect")}
          </button>
        </div>
      </section>
    );
  }

  const profileId = agents.profileId || "trading-analyst";

  const autoHalted = Boolean(automationState?.killSwitchActive);
  const autoPaused = Boolean(automationState?.paused);

  return (
    <section className="wt-pane-shell tsk-shell" aria-label={t("Tasks")}>
      <h1 className="sr-only">{t("Tasks")}</h1>

      <header className="wt-subbar tsk-subbar">
        <div className="wt-subbar-left">
          <div
            className="wt-subbar-nav"
            role="tablist"
            aria-label={t("Tasks sections")}
          >
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === "tasks"}
              className={`wt-subbar-tab ${activeTab === "tasks" ? "is-active" : ""}`}
              onClick={() => setActiveTab("tasks")}
            >
              {t("Tasks")}
              <span className="f-tab-count">{tasks.length}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === "triggers"}
              className={`wt-subbar-tab ${activeTab === "triggers" ? "is-active" : ""}`}
              onClick={() => setActiveTab("triggers")}
            >
              {t("Triggers")}
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === "alerts"}
              className={`wt-subbar-tab ${activeTab === "alerts" ? "is-active" : ""}`}
              onClick={() => setActiveTab("alerts")}
            >
              {t("Alerts")}
              {unreadAlerts > 0 && (
                <span className="f-tab-count is-alert">{unreadAlerts}</span>
              )}
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === "workflows"}
              className={`wt-subbar-tab ${activeTab === "workflows" ? "is-active" : ""}`}
              onClick={() => setActiveTab("workflows")}
            >
              {t("Workflows")}
            </button>
          </div>
        </div>

        <div className="wt-subbar-actions tsk-subbar-actions">
          {drawdownStatus &&
            (drawdownStatus.enabled || drawdownStatus.tripped) && (
              <div
                className={`tsk-dd-pill ${drawdownStatus.tripped ? "is-tripped" : ""}`}
                data-testid="tasks-drawdown-badge"
                title={
                  drawdownStatus.trippedReason ||
                  `${t("Portfolio drawdown")}: -${drawdownStatus.drawdownPct.toFixed(2)}%`
                }
              >
                <span className="mono">
                  {drawdownStatus.tripped
                    ? `${t("Breaker tripped")} (-${drawdownStatus.drawdownPct.toFixed(1)}%)`
                    : `${t("DD")} -${drawdownStatus.drawdownPct.toFixed(1)}% / ${drawdownStatus.maxDailyDrawdownPct.toFixed(0)}%`}
                </span>
                {drawdownStatus.tripped && (
                  <button
                    type="button"
                    className="trade-mini-btn"
                    data-testid="tasks-drawdown-reset-btn"
                    disabled={resettingDd}
                    onClick={() => void handleResetTasksDrawdown()}
                  >
                    {t("Reset")}
                  </button>
                )}
              </div>
            )}
          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Templates")}
            title={t("Templates, Roles & Skills")}
            onClick={() => setLibraryOpen(true)}
          >
            <Layers size={14} aria-hidden="true" />
          </button>

          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Notification settings")}
            title={t("Notification settings")}
            onClick={() => navigate("notifications/rules")}
          >
            <Settings size={14} aria-hidden="true" />
          </button>

          {activeTab !== "triggers" && activeTab !== "alerts" && (
            <button
              type="button"
              className="wt-btn-soft tsk-stop-btn"
              disabled={busyId === "__kill_all__"}
              onClick={() => setKillConfirmOpen(true)}
            >
              <Shield size={13} aria-hidden="true" />
              <span>{t("Emergency Stop")}</span>
            </button>
          )}

          <button
            type="button"
            className="wt-btn-rose-sm"
            onClick={() => {
              if (activeTab === "triggers") {
                setTriggerCreateOpen(true);
              } else if (activeTab === "workflows") {
                setComposerState({ mode: "workflow" });
              } else {
                setComposerState({ mode: "single" });
              }
            }}
          >
            <Plus size={14} aria-hidden="true" />
            <span>
              {activeTab === "triggers"
                ? t("New Trigger")
                : activeTab === "workflows"
                  ? t("New Workflow")
                  : t("New Task")}
            </span>
          </button>
        </div>
      </header>

      <div className="tsk-body">
        {automationState?.killSwitchActive ? (
          <div className="tsk-banner is-danger" role="status">
            <div className="tsk-banner-text">
              <Shield size={14} aria-hidden="true" />
              <span>
                {t(
                  "Emergency stop active — automated tasks and triggers are halted.",
                )}
              </span>
            </div>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busyId === "__resume__"}
              onClick={() => void handleResumeAutomation("unkill")}
            >
              {t("Resume automation")}
            </button>
          </div>
        ) : automationState?.paused ? (
          <div className="tsk-banner is-warn" role="status">
            <div className="tsk-banner-text">
              <Shield size={14} aria-hidden="true" />
              <span>{t("Automation paused")}</span>
            </div>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busyId === "__resume__"}
              onClick={() => void handleResumeAutomation("resume")}
            >
              {t("Resume")}
            </button>
          </div>
        ) : null}

        {activeTab === "tasks" && (
          <div className="tsk-master-detail">
            <TaskListSidebar
              t={t}
              searchInput={searchInput}
              onChangeSearch={setSearchInput}
              goalFilter={goalFilter}
              onChangeGoalFilter={setGoalFilter}
              chatDrafts={chatDrafts}
              onScheduleDraft={(draft) =>
                setComposerState({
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
                launchChatPrompt({
                  profileId,
                  title: draft.title,
                  prompt: draft.prompt,
                })
              }
              onDismissDraft={(id) => void dismissChatDraft(id)}
              tasks={tasks}
              selectedId={selectedId}
              onSelectTask={setSelectedId}
              onOpenTemplates={() => setLibraryOpen(true)}
            />

            <div className="tsk-detail-wrap">
              <TaskRunInspector
                task={selectedTask}
                allTasks={tasks}
                wallets={wallets}
                personas={libraries?.personas ?? []}
                detail={detail}
                busyId={busyId}
                reflectBusyId={reflectBusyId}
                onActivate={(item) => void handleActivate(item)}
                onPause={(item) => void handlePause(item)}
                onStop={(item) => void handleStop(item)}
                onRunNow={(item) => void handleRunNow(item)}
                onEdit={(item) =>
                  setComposerState({ mode: "single", editTask: item })
                }
                onDelete={(item) => void handleDelete(item)}
                onRefresh={() => void loadSelectedDetail()}
                onSelectTask={(id) => setSelectedId(id)}
                onAddEdge={handleAddEdge}
                onDeleteEdge={handleDeleteEdge}
                onUpdateReflectionPolicy={handleUpdateReflectionPolicy}
                onReflectNow={handleReflectNow}
                onApproveRevision={(item, rev) =>
                  handleApproveRevision(item, rev)
                }
                onRejectRevision={handleRejectRevision}
                onRollbackRevision={handleRollbackRevision}
                onPublishToHub={handlePublishTaskToHub}
              />
            </div>
          </div>
        )}

        {activeTab === "triggers" && (
          <div className="tsk-tab-pane">
            <EventTriggersPanel
              section="triggers"
              embedded
              createOpen={triggerCreateOpen}
              onCreateOpenChange={setTriggerCreateOpen}
              onStateChange={(st, unread) => {
                if (st) setAutomationStateLocal(st);
                if (typeof unread === "number") setUnreadAlerts(unread);
              }}
            />
          </div>
        )}

        {activeTab === "alerts" && (
          <div className="tsk-tab-pane">
            <EventTriggersPanel
              section="alerts"
              embedded
              onStateChange={(st, unread) => {
                if (st) setAutomationStateLocal(st);
                if (typeof unread === "number") setUnreadAlerts(unread);
              }}
            />
          </div>
        )}

        {activeTab === "workflows" && (
          <div className="tsk-wf-layout">
            <div className="f-panel tsk-wf-main">
              <TaskWorkflowView
                tasks={tasks}
                edges={edges}
                selectedId={selectedId}
                latestRun={detail?.runs?.[0] ?? null}
                busyId={busyId}
                onSelect={(id) => setSelectedId(id)}
                onNewWorkflow={() => setComposerState({ mode: "workflow" })}
                onSaveGraph={handleSaveGraph}
                onRunNow={(item) => handleRunNow(item)}
              />
            </div>
            <div className="tsk-detail-wrap">
              <TaskRunInspector
                task={selectedTask}
                allTasks={tasks}
                wallets={wallets}
                personas={libraries?.personas ?? []}
                detail={detail}
                busyId={busyId}
                reflectBusyId={reflectBusyId}
                onActivate={(item) => void handleActivate(item)}
                onPause={(item) => void handlePause(item)}
                onStop={(item) => void handleStop(item)}
                onRunNow={(item) => void handleRunNow(item)}
                onEdit={(item) =>
                  setComposerState({ mode: "single", editTask: item })
                }
                onDelete={(item) => void handleDelete(item)}
                onRefresh={() => {
                  void loadSelectedDetail();
                  void loadAllEdges();
                }}
                onSelectTask={(id) => setSelectedId(id)}
                onAddEdge={handleAddEdge}
                onDeleteEdge={handleDeleteEdge}
                onUpdateReflectionPolicy={handleUpdateReflectionPolicy}
                onReflectNow={handleReflectNow}
                onApproveRevision={(item, rev) =>
                  handleApproveRevision(item, rev)
                }
                onRejectRevision={handleRejectRevision}
                onRollbackRevision={handleRollbackRevision}
                onPublishToHub={handlePublishTaskToHub}
              />
            </div>
          </div>
        )}
      </div>

      <WorkspaceTelemetry
        left={
          <>
            <StatusDotRail
              items={[
                {
                  id: "automation",
                  label: t("Automation"),
                  tone: autoHalted ? "danger" : autoPaused ? "warn" : "ok",
                  tooltip: `${t("Automation")} · ${
                    autoHalted
                      ? t("Halted")
                      : autoPaused
                        ? t("Paused")
                        : t("Active")
                  }`,
                  alertText: autoHalted
                    ? t("Halted")
                    : autoPaused
                      ? t("Paused")
                      : undefined,
                  onClick: () => navigate("notifications/rules"),
                },
              ]}
            />
            <span className="wt-tbar-item f-mono">
              <b>
                {metrics.active}/{metrics.total}
              </b>{" "}
              {t("Active")}
            </span>
          </>
        }
        right={
          <button
            type="button"
            className="wt-tbar-btn f-mono"
            onClick={() => setNoticesOpen(true)}
            title={t("Notifications")}
          >
            {t("Alerts")} <b>{unreadAlerts}</b>
          </button>
        }
      />

      {composerState && (
        <TaskComposerModal
          initialMode={composerState.mode}
          initialTask={composerState.editTask ?? null}
          initialDraft={composerState.draft ?? null}
          libraries={libraries}
          internalWallets={internalWallets}
          walletClusters={clusters}
          evmWallets={evmWallets}
          venueAccounts={venueAccounts}
          walletBalances={walletBalances}
          onClose={() => setComposerState(null)}
          onCreateTask={handleCreateTask}
          onUpdateTask={handleUpdateTask}
          onCreateWorkflow={handleCreateWorkflow}
        />
      )}

      {libraryOpen && (
        <TaskLibraryModal
          libraries={libraries}
          hubPackages={hubPackages}
          busyTemplateId={busyTemplateId}
          busyHubId={busyHubId}
          syncingHub={syncingHub}
          onUseTemplate={handleUseTemplate}
          onInstallHubPackage={handleInstallHubPackage}
          onForkHubPackage={handleForkHubPackage}
          onSyncLiveHub={handleSyncLiveHub}
          onClose={() => setLibraryOpen(false)}
        />
      )}

      {killConfirmOpen && (
        <Dialog
          title={t("Emergency Stop")}
          onClose={() => setKillConfirmOpen(false)}
        >
          <div className="wt-form-stack">
            <p className="tsk-confirm-copy">
              {t(
                "This immediately halts all active tasks, trading bots, and event triggers until you manually resume automation.",
              )}
            </p>
            <div className="tsk-modal-foot">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => setKillConfirmOpen(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busyId === "__kill_all__"}
                onClick={() => void handleEmergencyStopConfirm()}
              >
                {t("Stop all automation")}
              </button>
            </div>
          </div>
        </Dialog>
      )}

      {stepUpTarget && (
        <StepUpModal
          mode="step_up"
          summary={[
            { label: t("Task"), value: stepUpTarget.task.name },
            {
              label: t("Action"),
              value:
                stepUpTarget.kind === "approve_revision"
                  ? `${t("Approve revision")} v${stepUpTarget.revision.version}`
                  : t("Confirm activation"),
            },
          ]}
          error={stepUpError}
          password={stepUpPassword}
          confirmPassword=""
          securityPosture={securityPosture}
          busy={stepUpBusy}
          t={t}
          onPasswordChange={(val) => {
            setStepUpPassword(val);
            if (stepUpError) setStepUpError("");
          }}
          onConfirmPasswordChange={() => {}}
          onSubmit={(e) => void submitStepUpPassword(e)}
          onSubmitPasskey={() => void submitStepUpPasskey()}
          onClose={() => {
            setStepUpTarget(null);
            setStepUpPassword("");
            setStepUpError("");
          }}
        />
      )}
    </section>
  );
}
