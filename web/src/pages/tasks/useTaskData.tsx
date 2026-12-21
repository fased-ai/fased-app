import { subscribeWorkspaceRefresh } from "../../stream-store";
import type { TaskSession } from "./useTaskSession";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { getAutomationState, listNotifications } from "../../automation";
import {
  parseTaskDraftMemory,
  type AgentV2Memory,
  type ParsedTaskDraft,
} from "../../agents-v2";
import { listHubPackages } from "../../hub-library";
import { mapWithConcurrency } from "../../lib/rpc-pace";
import {
  getTaskDetail,
  type TaskDetail,
  listAllTaskEdges,
  listTaskLibraries,
  listUniversalTasks,
} from "../../tasks";
import { listEVMWallets } from "../../evm-wallets";
import {
  fetchWalletBalance,
  listVenueAccounts,
  listWalletClusters,
  listWallets,
  type WalletBalanceResult,
} from "../../wallets";
export function useTaskData(session: TaskSession) {
  const loadTasks = useCallback(async () => {
    if (session.reqCore.mode !== "ready") return;
    const epoch = ++session.tasksReqRef.current;
    session.setError("");
    try {
      const taskList = await listUniversalTasks(session.reqCore, {
        goal: session.goalFilter,
        q: session.debouncedSearch,
        limit: 200,
      });
      if (!session.mountedRef.current || epoch !== session.tasksReqRef.current)
        return;
      session.setTasks(taskList);
      session.setSelectedId((prev) => {
        if (prev && taskList.some((item) => item.id === prev)) return prev;
        return taskList[0]?.id ?? "";
      });
      return taskList;
    } catch (err) {
      if (!session.mountedRef.current || epoch !== session.tasksReqRef.current)
        return;
      session.setError(
        err instanceof Error ? err.message : session.t("Failed to load tasks"),
      );
    }
  }, [session.reqCore, session.goalFilter, session.debouncedSearch, session.t]);

  const loadAutomationMeta = useCallback(async () => {
    if (session.reqCore.mode !== "ready") return;
    const epoch = ++session.autoMetaReqRef.current;
    try {
      const [st, ntfs] = await Promise.all([
        getAutomationState(session.reqCore).catch(() => null),
        listNotifications(session.reqCore, {
          unreadOnly: true,
          limit: 1,
        }).catch(() => null),
      ]);
      if (
        !session.mountedRef.current ||
        epoch !== session.autoMetaReqRef.current
      )
        return;
      if (st) session.setAutomationStateLocal(st);
      if (ntfs) session.setUnreadAlerts(ntfs.unreadCount ?? 0);
    } catch {}
  }, [session.reqCore]);

  const loadChatDrafts = useCallback(async () => {
    if (session.reqCore.mode !== "ready") return;
    const epoch = ++session.draftsReqRef.current;
    const profileId = session.agents.profileId || "trading-analyst";
    try {
      const res = await session.reqCore.request<{
        memories?: AgentV2Memory[];
      }>(
        `agents/v2/memories?profileId=${encodeURIComponent(profileId)}&scope=task_draft&limit=20`,
      );
      if (!session.mountedRef.current || epoch !== session.draftsReqRef.current)
        return;
      const parsed = (res.memories ?? [])
        .map(parseTaskDraftMemory)
        .filter((d): d is ParsedTaskDraft => d !== null);
      session.setChatDrafts(parsed);
    } catch {
      if (!session.mountedRef.current || epoch !== session.draftsReqRef.current)
        return;
      session.setChatDrafts([]);
    }
  }, [session.reqCore, session.agents.profileId]);

  useEffect(() => {
    if (session.reqCore.mode !== "ready") return;
    let cancelled = false;
    void Promise.all([
      listTaskLibraries(session.reqCore)
        .then((libs) => {
          if (!cancelled) session.setLibraries(libs);
        })
        .catch(() => {}),
      listHubPackages(session.reqCore)
        .then((view) => {
          if (!cancelled) session.setHubPackages(view.packages ?? []);
        })
        .catch(() => {}),
      listWallets(session.reqCore)
        .then((res) => {
          if (cancelled) return;
          session.setWallets(res.wallets ?? []);
          if (res.security) session.setSecurityPosture(res.security);
        })
        .catch(() => {}),
      listWalletClusters(session.reqCore)
        .then((res) => {
          if (!cancelled) session.setClusters(res.clusters ?? []);
        })
        .catch(() => {}),
      listEVMWallets(session.reqCore)
        .then((res) => {
          if (!cancelled) session.setEvmWallets(res.wallets ?? []);
        })
        .catch(() => {}),
      listVenueAccounts(session.reqCore)
        .then((res) => {
          if (!cancelled) session.setVenueAccounts(res.accounts ?? []);
        })
        .catch(() => {}),
      loadAutomationMeta(),
      loadChatDrafts(),
    ]);
    return () => {
      cancelled = true;
    };
  }, [session.reqCore, loadAutomationMeta, loadChatDrafts]);

  const detailReqRef = useRef(0);
  const [detailResult, setDetailResult] = useState<{
    id: string;
    detail: TaskDetail | null;
  } | null>(null);
  const selectedResult =
    detailResult?.id === session.selectedId ? detailResult : null;
  const detail = selectedResult?.detail ?? null;
  const loadSelectedDetail = useCallback(async () => {
    const epoch = ++detailReqRef.current;
    const id = session.selectedId;
    if (session.reqCore.mode !== "ready" || !id) {
      setDetailResult(null);
      return;
    }
    const result = await getTaskDetail(session.reqCore, id).catch(() => null);
    if (!session.mountedRef.current || epoch !== detailReqRef.current) return;
    setDetailResult({ id, detail: result?.task?.id === id ? result : null });
  }, [session.reqCore, session.selectedId]);

  const loadAllEdges = useCallback(async () => {
    const epoch = ++session.edgesReqRef.current;
    if (session.reqCore.mode !== "ready") {
      session.setEdges([]);
      return;
    }
    try {
      const list = await listAllTaskEdges(session.reqCore);
      if (!session.mountedRef.current || epoch !== session.edgesReqRef.current)
        return;
      session.setEdges(list);
    } catch {
      if (!session.mountedRef.current || epoch !== session.edgesReqRef.current)
        return;
      session.setEdges([]);
    }
  }, [session.reqCore]);

  useEffect(() => {
    void loadTasks();
  }, [loadTasks]);

  useEffect(() => {
    void loadSelectedDetail();
  }, [loadSelectedDetail]);

  useEffect(() => {
    if (session.activeTab === "workflows") void loadAllEdges();
  }, [session.activeTab, loadAllEdges, session.tasks.length]);

  const reloadRef = useRef({
    loadTasks,
    loadSelectedDetail,
    loadAutomationMeta,
    loadAllEdges,
    activeTab: session.activeTab,
  });
  reloadRef.current = {
    loadTasks,
    loadSelectedDetail,
    loadAutomationMeta,
    loadAllEdges,
    activeTab: session.activeTab,
  };

  useEffect(() => {
    if (!session.streamClient || session.reqCore.mode !== "ready") return;
    return subscribeWorkspaceRefresh(
      session.streamClient,
      ["tasks", "automation"],
      200,
      (full) => {
        const data = reloadRef.current;
        void data.loadTasks();
        void data.loadSelectedDetail();
        if (
          full ||
          (data.activeTab !== "triggers" && data.activeTab !== "alerts")
        )
          void data.loadAutomationMeta();
        if (data.activeTab === "workflows") void data.loadAllEdges();
      },
    );
  }, [session.streamClient, session.reqCore.mode]);

  const internalWallets = useMemo(
    () =>
      session.wallets.filter(
        (w) =>
          w.custody === "native_signer" &&
          w.role !== "vault" &&
          w.role !== "watch" &&
          !w.policy.frozen,
      ),
    [session.wallets],
  );
  const [walletBalances, setWalletBalances] = useState<
    Record<string, WalletBalanceResult>
  >({});

  useEffect(() => {
    if (
      !session.composerState ||
      session.reqCore.mode !== "ready" ||
      internalWallets.length === 0
    )
      return;
    let cancelled = false;
    void mapWithConcurrency(
      internalWallets.slice(0, 8),
      2,
      async (w) => {
        try {
          const bal = await fetchWalletBalance(session.reqCore, w.id);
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
  }, [session.composerState, internalWallets, session.reqCore]);

  const selectedTask = useMemo(
    () =>
      session.tasks.find((item) => item.id === session.selectedId) ??
      detail?.task ??
      null,
    [session.tasks, session.selectedId, detail],
  );

  const metrics = useMemo(() => {
    let active = 0;
    for (const item of session.tasks) {
      if (item.status === "active") active++;
    }
    return { total: session.tasks.length, active };
  }, [session.tasks]);

  return {
    loadTasks,
    loadAutomationMeta,
    loadChatDrafts,
    loadSelectedDetail,
    loadAllEdges,
    internalWallets,
    walletBalances,
    selectedTask,
    detail,
    detailFailed: selectedResult?.detail === null,
    metrics,
  };
}
export type TaskData = ReturnType<typeof useTaskData>;
