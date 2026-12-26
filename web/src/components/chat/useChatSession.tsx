import { conversationScope, pickRoute } from "../../ai-routes";
import { useEffect, useRef, useState } from "react";
import {
  chatRoute,
  deleteThreadV2,
  useAgentsV2,
  type AgentProfileV2,
  type AgentThread,
} from "../../agents-v2";
import { useCore } from "../../core";
import { useAIConnection } from "../../ai-connection";
import { useUI } from "../../ui-preferences";
import { useVoiceInput } from "../../voice-input";
import { useWorkspace, useWorkspaceDrafts } from "../../workspace";
export function useChatSession(profile: AgentProfileV2) {
  const { t, language } = useUI();
  const core = useCore();
  const {
    agents,
    tab,
    navigate,
    setProfileOpen,
    pendingChatPrompt,
    clearChatPrompt,
    pendingChatThread,
    clearChatThread,
  } = useWorkspace();
  const activeChatTab: "chat" | "agents" = tab === "agents" ? "agents" : "chat";
  const { chatDrafts, setChatDrafts, chatModelDrafts, setChatModelDrafts } =
    useWorkspaceDrafts();
  const v2 = useAgentsV2(core, profile.id);
  const { view: connection } = useAIConnection();

  function setComposerValueForVoice(nextText: string) {
    setChatDrafts((cur) => {
      const next = new Map(cur);
      const key = `${core.instanceId}:${profile.id}:v2:${v2.activeThreadId || "new"}`;
      if (nextText) next.set(key, nextText);
      else next.delete(key);
      return next;
    });
  }

  const voice = useVoiceInput({
    language,
    onTranscript: setComposerValueForVoice,
    onError: (key) => v2.setError(t(key)),
  });

  useEffect(() => {
    voice.stop();
  }, [profile.id, v2.activeThreadId, voice.stop]);

  const consumedPromptIds = useRef(new Set<string>());
  const consumedThreadIds = useRef(new Set<string>());
  const [railOpen, setRailOpen] = useState(false);
  const [connectAgentOpen, setConnectAgentOpen] = useState(false);
  const [search, setSearch] = useState("");
  const [toolChoice, setToolChoice] = useState<{
    route: string;
    enabled: boolean;
  } | null>(null);
  const [compactBusy, setCompactBusy] = useState(false);
  const [compactNotice, setCompactNotice] = useState("");
  const compactNoticeTimerRef = useRef<number | null>(null);
  const [editingTitle, setEditingTitle] = useState(false);
  const [titleDraft, setTitleDraft] = useState("");
  const [memoryNoteDraft, setMemoryNoteDraft] = useState<{
    text: string;
    error: string;
    busy: boolean;
  } | null>(null);
  const [undoToast, setUndoToast] = useState<{
    kind: "archive" | "delete";
    thread: AgentThread;
    prevActiveId: string;
  } | null>(null);
  const [pendingDeleteIds, setPendingDeleteIds] = useState<Set<string>>(
    () => new Set(),
  );
  const undoTimerRef = useRef<number | null>(null);
  const pendingDeleteRef = useRef<AgentThread | null>(null);
  const undoToastRef = useRef(undoToast);
  undoToastRef.current = undoToast;
  const coreRef = useRef(core);
  coreRef.current = core;
  const [welcomeDismissed, setWelcomeDismissed] = useState(() => {
    try {
      return sessionStorage.getItem("fased.welcome.dismissed") === "1";
    } catch {
      return false;
    }
  });

  function clearCompactNoticeTimer() {
    if (compactNoticeTimerRef.current !== null) {
      window.clearTimeout(compactNoticeTimerRef.current);
      compactNoticeTimerRef.current = null;
    }
  }

  function showCompactNotice(msg: string) {
    clearCompactNoticeTimer();
    setCompactNotice(msg);
    compactNoticeTimerRef.current = window.setTimeout(() => {
      compactNoticeTimerRef.current = null;
      setCompactNotice("");
    }, 4000);
  }

  function clearUndoTimer() {
    if (undoTimerRef.current !== null) {
      window.clearTimeout(undoTimerRef.current);
      undoTimerRef.current = null;
    }
  }

  async function flushPendingDelete() {
    const queued = pendingDeleteRef.current;
    if (!queued) return;
    pendingDeleteRef.current = null;
    clearUndoTimer();
    setPendingDeleteIds((prev) => {
      if (!prev.has(queued.id)) return prev;
      const next = new Set(prev);
      next.delete(queued.id);
      return next;
    });
    await v2.removeThread(queued.id);
  }

  function handleArchiveThread(thread: AgentThread) {
    if (thread.archived) {
      void v2.archiveThread(thread.id, false);
      return;
    }
    void (async () => {
      await flushPendingDelete();
      clearUndoTimer();
      const prevActiveId = v2.activeThreadId;
      await v2.archiveThread(thread.id, true);
      setUndoToast({ kind: "archive", thread, prevActiveId });
      undoTimerRef.current = window.setTimeout(() => {
        undoTimerRef.current = null;
        setUndoToast(null);
      }, 5000);
    })();
  }

  function handleDeleteThread(thread: AgentThread) {
    void (async () => {
      await flushPendingDelete();
      clearUndoTimer();
      const prevActiveId = v2.activeThreadId;
      pendingDeleteRef.current = thread;
      setPendingDeleteIds((prev) => new Set(prev).add(thread.id));
      if (v2.activeThreadId === thread.id) {
        v2.startNewThread();
      }
      setUndoToast({ kind: "delete", thread, prevActiveId });
      undoTimerRef.current = window.setTimeout(() => {
        undoTimerRef.current = null;
        setUndoToast(null);
        const queued = pendingDeleteRef.current;
        if (!queued || queued.id !== thread.id) return;
        pendingDeleteRef.current = null;
        setPendingDeleteIds((prev) => {
          if (!prev.has(queued.id)) return prev;
          const next = new Set(prev);
          next.delete(queued.id);
          return next;
        });
        void v2.removeThread(queued.id);
      }, 5000);
    })();
  }

  async function handleUndo() {
    const active = undoToastRef.current;
    if (!active) return;
    clearUndoTimer();
    setUndoToast(null);
    if (active.kind === "archive") {
      await v2.archiveThread(active.thread.id, false);
      await v2.selectThread(active.prevActiveId || active.thread.id);
      return;
    }
    if (pendingDeleteRef.current?.id === active.thread.id) {
      pendingDeleteRef.current = null;
      setPendingDeleteIds((prev) => {
        if (!prev.has(active.thread.id)) return prev;
        const next = new Set(prev);
        next.delete(active.thread.id);
        return next;
      });
      if (!active.prevActiveId || active.prevActiveId === active.thread.id) {
        await v2.selectThread(active.thread.id);
      }
    }
  }

  useEffect(() => {
    const flushOnLeave = () => {
      clearUndoTimer();
      const queued = pendingDeleteRef.current;
      if (queued) {
        pendingDeleteRef.current = null;
        if (coreRef.current.mode === "ready") {
          void deleteThreadV2(coreRef.current, queued.id);
        }
      }
    };
    window.addEventListener("pagehide", flushOnLeave);
    return () => {
      window.removeEventListener("pagehide", flushOnLeave);
      clearCompactNoticeTimer();
      flushOnLeave();
      setUndoToast(null);
      setCompactNotice("");
      setPendingDeleteIds(new Set());
    };
  }, [core.instanceId, profile.id]);

  useEffect(() => {
    if (!undoToast) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey) || e.shiftKey || e.altKey) return;
      if (e.key.toLowerCase() !== "z") return;
      const target = e.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.isContentEditable)
      ) {
        return;
      }
      e.preventDefault();
      void handleUndo();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [undoToast]);

  const scrollEndRef = useRef<HTMLDivElement>(null);

  const hasConnectedProvider = !!(
    connection?.ref || connection?.connections?.length
  );
  const profileDraftKey = `${core.instanceId}:${profile.id}`;
  const threadDraftKey = `${profileDraftKey}:v2:${v2.activeThreadId || "new"}`;
  const composerValue = chatDrafts.get(threadDraftKey) ?? "";
  const modelSelection = chatModelDrafts.get(threadDraftKey);

  const allConnections = connection?.connections?.length
    ? connection.connections
    : connection?.ref
      ? [connection]
      : [];
  const thread = v2.detail?.thread;
  const choice = pickRoute(
    connection?.roles,
    "chat",
    modelSelection,
    thread?.connectionRef
      ? { connectionRef: thread.connectionRef, model: thread.model || "" }
      : undefined,
    profile.provider !== "none" && profile.connectionRef
      ? { connectionRef: profile.connectionRef, model: profile.model || "" }
      : undefined,
  );
  const activeConnectionRef = choice
    ? "connectionRef" in choice
      ? choice.connectionRef
      : ""
    : connection?.roleError
      ? ""
      : chatRoute(allConnections);
  const activeAccount = activeConnectionRef
    ? (allConnections.find((a) => a.ref === activeConnectionRef) ?? null)
    : null;
  const activeModel =
    (choice && "model" in choice ? choice.model : "") ||
    activeAccount?.catalog?.models.find(
      (m) =>
        m.connectionRef === activeAccount.ref && m.selectable && m.recommended,
    )?.id ||
    activeAccount?.catalog?.models.find(
      (m) => m.connectionRef === activeAccount.ref && m.selectable,
    )?.id ||
    "";

  // Local servers can support plain chat without accepting tool schemas.
  const toolRoute = conversationScope(core.instanceId, threadDraftKey, {
    connectionRef: activeConnectionRef,
    model: activeModel,
  });
  const toolsEnabled =
    toolChoice?.route === toolRoute
      ? toolChoice.enabled
      : activeAccount?.provider !== "local";
  function setToolsEnabled(update: (enabled: boolean) => boolean) {
    setToolChoice({ route: toolRoute, enabled: update(toolsEnabled) });
  }

  return {
    clearCompactNoticeTimer,
    showCompactNotice,
    clearUndoTimer,
    flushPendingDelete,
    handleArchiveThread,
    handleDeleteThread,
    handleUndo,
    t,
    core,
    agents,
    navigate,
    setProfileOpen,
    pendingChatPrompt,
    clearChatPrompt,
    pendingChatThread,
    clearChatThread,
    activeChatTab,
    setChatDrafts,
    setChatModelDrafts,
    v2,
    connection,
    voice,
    consumedPromptIds,
    consumedThreadIds,
    railOpen,
    setRailOpen,
    connectAgentOpen,
    setConnectAgentOpen,
    search,
    setSearch,
    toolsEnabled,
    setToolsEnabled,
    compactBusy,
    setCompactBusy,
    compactNotice,
    setCompactNotice,
    editingTitle,
    setEditingTitle,
    titleDraft,
    setTitleDraft,
    memoryNoteDraft,
    setMemoryNoteDraft,
    undoToast,
    setUndoToast,
    pendingDeleteIds,
    welcomeDismissed,
    setWelcomeDismissed,
    scrollEndRef,
    hasConnectedProvider,
    threadDraftKey,
    composerValue,
    activeConnectionRef,
    activeAccount,
    activeModel,
  };
}
export type ChatSession = ReturnType<typeof useChatSession>;
