import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { parseChatSlashCommand } from "./agents/agents-v2-format";
import {
  compactThreadV2,
  createThreadV2,
  deleteThreadV2,
  getThreadV2,
  listThreadsV2,
  streamSideQuestionV2,
  updateThreadV2,
} from "./agents/agents-v2-api";
import type {
  AgentApproval,
  AgentCompactResult,
  AgentStreamEvent,
  AgentThread,
  AgentThreadDetail,
  AgentToolCall,
  AgentV2CoreClient,
  AgentV2Message,
  AgentV2SecretSubmission,
  HandoffInfo,
  RecalledMemoriesInfo,
  SideChatDraft,
  SSEFrame,
  StreamDraft,
} from "./agents/agents-v2-types";

export * from "./agents/agents-v2-types";
export * from "./agents/agents-v2-format";
export * from "./agents/agents-v2-api";
export * from "./agents/useAgentProfilesV2";

function mergeToolCall(list: AgentToolCall[], next: AgentToolCall) {
  const idx = list.findIndex((item) => item.id === next.id);
  if (idx === -1) return [...list, next];
  const copy = [...list];
  copy[idx] = next;
  return copy;
}

function mergeApproval(list: AgentApproval[], next: AgentApproval) {
  const idx = list.findIndex((item) => item.id === next.id);
  if (idx === -1) return [...list, next];
  const copy = [...list];
  copy[idx] = next;
  return copy;
}

export function useAgentsV2(core: AgentV2CoreClient, profileId: string) {
  const [threads, setThreads] = useState<AgentThread[]>([]);
  const [showArchived, setShowArchived] = useState(false);
  const [activeThreadId, setActiveThreadId] = useState("");
  const [detail, setDetail] = useState<AgentThreadDetail | null>(null);
  const [loading, setLoading] = useState(false);
  const [streaming, setStreaming] = useState(false);
  const [streamDraft, setStreamDraft] = useState<StreamDraft | null>(null);
  const [lastRecalled, setLastRecalled] = useState<RecalledMemoriesInfo | null>(
    null,
  );
  const [lastHandoff, setLastHandoff] = useState<HandoffInfo | null>(null);
  const [sideChat, setSideChat] = useState<SideChatDraft | null>(null);
  const [resolvingApprovalId, setResolvingApprovalId] = useState("");
  const [error, setError] = useState("");

  const generation = useRef(0);
  const callerSelectedRef = useRef(false);
  const abortController = useRef<AbortController | null>(null);
  const sideAbortController = useRef<AbortController | null>(null);

  const refreshThreads = useCallback(
    async (archived = showArchived) => {
      if (core.mode !== "ready") return [] as AgentThread[];
      const epoch = generation.current;
      const res = await listThreadsV2(core, profileId, archived);
      if (epoch === generation.current) {
        setThreads(res.threads ?? []);
      }
      return res.threads ?? [];
    },
    [core.mode, core.instanceId, core.request, profileId, showArchived],
  );

  const loadThread = useCallback(
    async (id: string) => {
      if (core.mode !== "ready" || !id) {
        setDetail(null);
        return null;
      }
      const epoch = generation.current;
      setLoading(true);
      try {
        const res = await getThreadV2(core, id);
        if (epoch === generation.current) {
          setDetail(res);
          setError("");
        }
        return res;
      } catch (e) {
        if (epoch === generation.current) {
          setError(e instanceof Error ? e.message : "Thread unavailable");
        }
        return null;
      } finally {
        if (epoch === generation.current) setLoading(false);
      }
    },
    [core.mode, core.request],
  );

  useEffect(() => {
    generation.current++;
    callerSelectedRef.current = false;
    abortController.current?.abort();
    abortController.current = null;
    sideAbortController.current?.abort();
    sideAbortController.current = null;
    setThreads([]);
    setActiveThreadId("");
    setDetail(null);
    setStreamDraft(null);
    setLastRecalled(null);
    setLastHandoff(null);
    setSideChat(null);
    setStreaming(false);
    setError("");
    if (core.mode !== "ready") return;
    const epoch = generation.current;
    void listThreadsV2(core, profileId, showArchived)
      .then((res) => {
        if (epoch !== generation.current) return;
        const items = res.threads ?? [];
        setThreads(items);
        if (items.length > 0 && !callerSelectedRef.current) {
          setActiveThreadId(items[0].id);
          void loadThread(items[0].id);
        }
      })
      .catch((e) => {
        if (epoch === generation.current) {
          setError(e instanceof Error ? e.message : "Threads unavailable");
        }
      });
    return () => {
      generation.current++;
      abortController.current?.abort();
      sideAbortController.current?.abort();
    };
  }, [core.mode, core.instanceId, profileId, showArchived]);

  const selectThread = useCallback(
    async (id: string) => {
      callerSelectedRef.current = true;
      abortController.current?.abort();
      sideAbortController.current?.abort();
      setStreaming(false);
      setStreamDraft(null);
      setLastRecalled(null);
      setLastHandoff(null);
      setSideChat(null);
      setActiveThreadId(id);
      if (!id) {
        setDetail(null);
        return;
      }
      await loadThread(id);
    },
    [loadThread],
  );

  const startNewThread = useCallback(() => {
    callerSelectedRef.current = true;
    abortController.current?.abort();
    sideAbortController.current?.abort();
    setStreaming(false);
    setStreamDraft(null);
    setLastRecalled(null);
    setLastHandoff(null);
    setSideChat(null);
    setActiveThreadId("");
    setDetail(null);
    setError("");
  }, []);

  const stopStreaming = useCallback(() => {
    abortController.current?.abort();
    abortController.current = null;
  }, []);

  const dismissSideChat = useCallback(() => {
    sideAbortController.current?.abort();
    sideAbortController.current = null;
    setSideChat(null);
  }, []);

  const applySSEFrame = useCallback((frame: SSEFrame) => {
    let ev: AgentStreamEvent;
    try {
      ev = JSON.parse(frame.data) as AgentStreamEvent;
    } catch {
      return;
    }
    const kind = ev.type || frame.event;
    if (kind === "error" && ev.error) {
      setError(ev.error);
      return;
    }
    if (kind === "run_started") {
      const recalledCount = ev.recalledMemories ?? 0;
      const recalledTitles = ev.recalledMemoryTitles ?? [];
      setLastRecalled(
        recalledCount > 0 && ev.threadId
          ? {
              threadId: ev.threadId,
              count: recalledCount,
              titles: recalledTitles,
            }
          : null,
      );
      setLastHandoff(
        ev.threadId && (ev.handoffFromModel || ev.handoffFromProvider)
          ? {
              threadId: ev.threadId,
              fromProvider: ev.handoffFromProvider ?? "",
              fromModel: ev.handoffFromModel ?? "",
            }
          : null,
      );
      setStreamDraft({
        messageId: ev.messageId ?? "pending",
        provider: ev.provider,
        model: ev.model,
        content: "",
        reasoning: "",
        toolCalls: [],
        approvals: [],
        recalledMemories: recalledCount,
        recalledMemoryTitles: recalledTitles,
      });
      return;
    }
    if (kind === "thinking_delta" && ev.delta) {
      setStreamDraft((cur) => ({
        messageId: ev.messageId || cur?.messageId || "pending",
        provider: cur?.provider,
        model: cur?.model,
        content: cur?.content ?? "",
        reasoning: (cur?.reasoning ?? "") + ev.delta,
        toolCalls: cur?.toolCalls ?? [],
        approvals: cur?.approvals ?? [],
        recalledMemories: cur?.recalledMemories,
        recalledMemoryTitles: cur?.recalledMemoryTitles,
      }));
      return;
    }
    if (kind === "text_delta" && ev.delta) {
      setStreamDraft((cur) => ({
        messageId: ev.messageId || cur?.messageId || "pending",
        provider: cur?.provider,
        model: cur?.model,
        content: (cur?.content ?? "") + ev.delta,
        reasoning: cur?.reasoning ?? "",
        toolCalls: cur?.toolCalls ?? [],
        approvals: cur?.approvals ?? [],
        recalledMemories: cur?.recalledMemories,
        recalledMemoryTitles: cur?.recalledMemoryTitles,
      }));
      return;
    }
    if ((kind === "tool_call" || kind === "tool_result") && ev.toolCall) {
      const tc = ev.toolCall;
      const updatedAp = ev.approval;
      if (updatedAp) {
        setDetail((cur) => {
          if (!cur || cur.thread.id !== updatedAp.threadId) return cur;
          return {
            ...cur,
            pendingApprovals:
              updatedAp.status === "pending"
                ? mergeApproval(cur.pendingApprovals, updatedAp)
                : cur.pendingApprovals.filter((a) => a.id !== updatedAp.id),
            messages: cur.messages.map((m) =>
              m.id !== updatedAp.messageId
                ? m
                : {
                    ...m,
                    toolCalls: m.toolCalls
                      ? mergeToolCall(m.toolCalls, tc)
                      : [tc],
                    approvals: m.approvals
                      ? mergeApproval(m.approvals, updatedAp)
                      : [updatedAp],
                  },
            ),
          };
        });
      }
      if (!updatedAp || kind === "tool_call") {
        setStreamDraft((cur) => ({
          messageId:
            ev.messageId || cur?.messageId || tc.messageId || "pending",
          provider: cur?.provider,
          model: cur?.model,
          content: cur?.content ?? "",
          reasoning: cur?.reasoning ?? "",
          toolCalls: mergeToolCall(cur?.toolCalls ?? [], tc),
          approvals:
            updatedAp && cur
              ? mergeApproval(cur.approvals, updatedAp)
              : (cur?.approvals ?? []),
          recalledMemories: cur?.recalledMemories,
          recalledMemoryTitles: cur?.recalledMemoryTitles,
        }));
      }
      return;
    }
    if (kind === "approval_required" && ev.approval) {
      const ap = ev.approval;
      setDetail((cur) =>
        cur?.thread.id === ap.threadId
          ? {
              ...cur,
              pendingApprovals: mergeApproval(cur.pendingApprovals, ap),
            }
          : cur,
      );
      setStreamDraft((cur) => ({
        messageId: ev.messageId || cur?.messageId || ap.messageId || "pending",
        provider: cur?.provider,
        model: cur?.model,
        content: cur?.content ?? "",
        reasoning: cur?.reasoning ?? "",
        toolCalls: cur?.toolCalls ?? [],
        approvals: mergeApproval(cur?.approvals ?? [], ap),
        recalledMemories: cur?.recalledMemories,
        recalledMemoryTitles: cur?.recalledMemoryTitles,
      }));
      return;
    }
    if (kind === "message_done" && ev.message) {
      const finished = ev.message;
      setDetail((cur) => {
        if (!cur || cur.thread.id !== finished.threadId) return cur;
        const msgs = cur.messages.filter((m) => m.id !== finished.id);
        return {
          ...cur,
          messages: [...msgs, finished],
        };
      });
      setStreamDraft(null);
    }
  }, []);

  const sendMessage = useCallback(
    async (input: {
      content: string;
      title?: string;
      forceNewThread?: boolean;
      connectionRef?: string;
      model?: string;
      toolsEnabled?: boolean;
    }) => {
      const trimmed = input.content.trim();
      if (!trimmed || core.mode !== "ready") return false;
      callerSelectedRef.current = true;
      setError("");
      setLastRecalled(null);
      setLastHandoff(null);

      let threadId = input.forceNewThread ? "" : activeThreadId;
      let createdFresh = false;
      try {
        if (!threadId) {
          const created = await createThreadV2(core, {
            profileId,
            title: input.title,
            connectionRef: input.connectionRef || undefined,
            model: input.model || undefined,
          });
          threadId = created.thread.id;
          createdFresh = true;
          setActiveThreadId(threadId);
          setThreads((prev) => [created.thread, ...prev]);
          setDetail({
            thread: created.thread,
            messages: [],
            pendingApprovals: [],
          });
        }
      } catch (e) {
        setError(e instanceof Error ? e.message : "Could not start thread");
        return false;
      }

      const optimisticUser: AgentV2Message = {
        id: `local-${Date.now()}`,
        threadId,
        seq: (detail?.messages.at(-1)?.seq ?? 0) + 1,
        role: "user",
        content: trimmed,
        status: "completed",
        createdAt: Math.floor(Date.now() / 1000),
      };
      setDetail((cur) =>
        cur && cur.thread.id === threadId
          ? { ...cur, messages: [...cur.messages, optimisticUser] }
          : cur,
      );

      const ctrl = new AbortController();
      abortController.current = ctrl;
      setStreaming(true);
      setStreamDraft(null);
      try {
        await core.stream(
          `agents/v2/threads/${encodeURIComponent(threadId)}/messages`,
          {
            content: trimmed,
            ...(input.connectionRef
              ? { connectionRef: input.connectionRef }
              : {}),
            ...(input.model ? { model: input.model } : {}),
            ...(input.toolsEnabled !== undefined
              ? { toolsEnabled: input.toolsEnabled }
              : {}),
          },
          { signal: ctrl.signal, onEvent: applySSEFrame },
        );
        return true;
      } catch (e) {
        if (e instanceof Error && e.name === "AbortError") {
          return true;
        }
        setError(e instanceof Error ? e.message : "Message failed");
        if (createdFresh) {
          await refreshThreads();
        }
        return false;
      } finally {
        if (abortController.current === ctrl) {
          abortController.current = null;
        }
        setStreaming(false);
        setStreamDraft(null);
        await Promise.allSettled([loadThread(threadId), refreshThreads()]);
      }
    },
    [
      activeThreadId,
      applySSEFrame,
      core,
      detail,
      loadThread,
      profileId,
      refreshThreads,
    ],
  );

  const decideApproval = useCallback(
    async (
      approvalId: string,
      decision: "approve" | "reject",
      note = "",
      secret?: AgentV2SecretSubmission,
    ): Promise<boolean> => {
      if (core.mode !== "ready") return false;
      setError("");
      setResolvingApprovalId(approvalId);
      const ctrl = new AbortController();
      abortController.current = ctrl;
      setStreaming(true);
      try {
        await core.stream(
          `agents/v2/approvals/${encodeURIComponent(approvalId)}`,
          {
            decision,
            note: note.trim() || undefined,
            ...(secret ? { secret } : {}),
            resume: true,
          },
          { signal: ctrl.signal, onEvent: applySSEFrame },
        );
        return true;
      } catch (e) {
        if (!(e instanceof Error && e.name === "AbortError")) {
          setError(
            e instanceof Error ? e.message : "Could not update approval",
          );
        }
        return false;
      } finally {
        if (abortController.current === ctrl) {
          abortController.current = null;
        }
        setResolvingApprovalId("");
        setStreaming(false);
        setStreamDraft(null);
        if (activeThreadId) {
          await Promise.allSettled([
            loadThread(activeThreadId),
            refreshThreads(),
          ]);
        }
      }
    },
    [activeThreadId, applySSEFrame, core, loadThread, refreshThreads],
  );

  const renameThread = useCallback(
    async (threadId: string, title: string) => {
      const updated = await updateThreadV2(core, threadId, { title });
      setThreads((prev) =>
        prev.map((item) => (item.id === threadId ? updated.thread : item)),
      );
      setDetail((cur) =>
        cur && cur.thread.id === threadId
          ? { ...cur, thread: updated.thread }
          : cur,
      );
      return updated.thread;
    },
    [core],
  );

  const archiveThread = useCallback(
    async (threadId: string, archived: boolean) => {
      await updateThreadV2(core, threadId, { archived });
      if (threadId === activeThreadId && archived && !showArchived) {
        setActiveThreadId("");
        setDetail(null);
      }
      await refreshThreads();
    },
    [activeThreadId, core, refreshThreads, showArchived],
  );

  const compactThread = useCallback(
    async (threadId = activeThreadId): Promise<AgentCompactResult | null> => {
      if (core.mode !== "ready" || !threadId) return null;
      setError("");
      try {
        const res = await compactThreadV2(core, threadId);
        setThreads((prev) =>
          prev.map((item) => (item.id === threadId ? res.thread : item)),
        );
        setDetail((cur) =>
          cur && cur.thread.id === threadId
            ? { ...cur, thread: res.thread }
            : cur,
        );
        return res;
      } catch (e) {
        setError(
          e instanceof Error ? e.message : "Could not compact conversation",
        );
        return null;
      }
    },
    [activeThreadId, core],
  );

  const askSideQuestion = useCallback(
    async (input: {
      threadId?: string;
      content: string;
      connectionRef?: string;
      model?: string;
    }): Promise<boolean> => {
      const targetId = input.threadId || activeThreadId;
      const trimmed = input.content.trim();
      if (core.mode !== "ready" || !targetId || !trimmed) return false;
      sideAbortController.current?.abort();
      const ctrl = new AbortController();
      sideAbortController.current = ctrl;
      setError("");
      setSideChat({
        threadId: targetId,
        question: trimmed,
        content: "",
        reasoning: "",
        loading: true,
      });

      const applySideFrame = (frame: SSEFrame) => {
        let ev: AgentStreamEvent;
        try {
          ev = JSON.parse(frame.data) as AgentStreamEvent;
        } catch {
          return;
        }
        const kind = ev.type || frame.event;
        if (kind === "error" && ev.error) {
          setSideChat((cur) =>
            cur && cur.threadId === targetId
              ? { ...cur, loading: false, error: ev.error }
              : cur,
          );
          return;
        }
        if (kind === "run_started") {
          setSideChat((cur) =>
            cur && cur.threadId === targetId
              ? {
                  ...cur,
                  provider: ev.provider ?? cur.provider,
                  model: ev.model ?? cur.model,
                }
              : cur,
          );
          return;
        }
        if (kind === "thinking_delta" && ev.delta) {
          setSideChat((cur) =>
            cur && cur.threadId === targetId
              ? { ...cur, reasoning: cur.reasoning + ev.delta }
              : cur,
          );
          return;
        }
        if (kind === "text_delta" && ev.delta) {
          setSideChat((cur) =>
            cur && cur.threadId === targetId
              ? { ...cur, content: cur.content + ev.delta }
              : cur,
          );
          return;
        }
        if (kind === "side_done" && ev.sideResult) {
          const done = ev.sideResult;
          setSideChat((cur) =>
            cur && cur.threadId === targetId
              ? {
                  ...cur,
                  provider: done.provider,
                  model: done.model,
                  content: done.content,
                  reasoning: done.reasoning ?? cur.reasoning,
                  loading: false,
                }
              : cur,
          );
        }
      };

      try {
        await streamSideQuestionV2(
          core,
          targetId,
          {
            content: trimmed,
            ...(input.connectionRef
              ? { connectionRef: input.connectionRef }
              : {}),
            ...(input.model ? { model: input.model } : {}),
          },
          { signal: ctrl.signal, onEvent: applySideFrame },
        );
        setSideChat((cur) =>
          cur && cur.threadId === targetId ? { ...cur, loading: false } : cur,
        );
        return true;
      } catch (e) {
        if (e instanceof Error && e.name === "AbortError") {
          setSideChat((cur) =>
            cur && cur.threadId === targetId ? { ...cur, loading: false } : cur,
          );
          return true;
        }
        const msg = e instanceof Error ? e.message : "Side question failed";
        setSideChat((cur) =>
          cur && cur.threadId === targetId
            ? { ...cur, loading: false, error: msg }
            : cur,
        );
        return false;
      } finally {
        if (sideAbortController.current === ctrl) {
          sideAbortController.current = null;
        }
      }
    },
    [activeThreadId, core],
  );

  const removeThread = useCallback(
    async (threadId: string) => {
      await deleteThreadV2(core, threadId);
      if (threadId === activeThreadId) {
        setActiveThreadId("");
        setDetail(null);
      }
      await refreshThreads();
    },
    [activeThreadId, core, refreshThreads],
  );

  // The decision is committed before the model resumes. The thread list
  // won't refresh until that reply finishes, so use the streamed count now.
  const currentId = detail?.thread.id;
  const pending = detail?.pendingApprovals.length;
  const visibleThreads = useMemo(
    () =>
      threads.map((item) =>
        item.id === currentId && pending !== (item.pendingApprovals ?? 0)
          ? { ...item, pendingApprovals: pending }
          : item,
      ),
    [threads, currentId, pending],
  );

  return {
    threads: visibleThreads,
    showArchived,
    setShowArchived,
    activeThreadId,
    detail,
    loading,
    streaming,
    streamDraft,
    lastRecalled,
    lastHandoff,
    sideChat,
    resolvingApprovalId,
    error,
    setError,
    refreshThreads,
    selectThread,
    startNewThread,
    sendMessage,
    stopStreaming,
    compactThread,
    askSideQuestion,
    dismissSideChat,
    decideApproval,
    renameThread,
    archiveThread,
    removeThread,
  };
}

export { parseChatSlashCommand };

// Preserve unavailable pins so that sending fails closed pending an explicit choice.
export function chatRoute(
  accounts: ReadonlyArray<{
    ref: string;
    provider?: string;
    locked?: boolean;
    disabled?: boolean;
    planPaused?: boolean;
  }>,
  selected?: string,
) {
  return (
    selected ||
    accounts.find(
      (a) =>
        a.provider === "local" && !a.locked && !a.disabled && !a.planPaused,
    )?.ref ||
    ""
  );
}
