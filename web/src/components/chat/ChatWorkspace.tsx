import { Suspense, useEffect, useRef, useState, type FormEvent } from "react";
import { lazyWithRetry } from "../../lib/chunk-recovery";
import {
  createMemoryV2,
  deleteThreadV2,
  parseChatSlashCommand,
  useAgentsV2,
  type AgentProfileV2,
  type AgentThread,
  type AgentV2Message,
} from "../../agents-v2";
import { useCore } from "../../core";
import {
  Bot,
  Check,
  Clock3,
  History,
  MessageSquare,
  PanelLeftOpen,
  Pencil,
  Plug,
  Plus,
  RotateCcw,
  Settings,
  Trash2,
  X,
} from "../../icons";
import { useAIConnection } from "../../ai-connection";
import { useUI } from "../../ui-preferences";
import { useVoiceInput } from "../../voice-input";
import {
  useWorkspace,
  useWorkspaceDrafts,
  type ChatModelDraft,
} from "../../workspace";
import { ConnectAgentModal } from "../ConnectAgentModal";
import { Dialog } from "../shared";
import { WorkspaceTelemetry } from "../WorkspaceTelemetry";
import { StatusDotRail } from "../StatusDotRail";
import { ChatComposer } from "./ChatComposer";
import { ChatMessageList, MarkdownMessage } from "./ChatMessageList";
import "../settings-modal.css";
import "../../pages/HubWorkspaces.css";
import "./chat.css";

const AgentProfileSettings = lazyWithRetry(() =>
  import("../../pages/AgentProfileSettings").then((m) => ({
    default: m.AgentProfileSettings,
  })),
);
const LocalMcpAccessSection = lazyWithRetry(() =>
  import("../LocalMcpAccessSection").then((m) => ({
    default: m.LocalMcpAccessSection,
  })),
);

export function ChatWorkspace() {
  const { t } = useUI();
  const { agents } = useWorkspace();

  if (!agents.activeProfile) {
    return (
      <section className="wt-pane-shell cht-shell" aria-label={t("Chat")}>
        <div className="cht-loading-panel">
          {agents.error ? (
            <p className="cht-error-inline" role="alert">
              <span>{agents.error}</span>
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => void agents.refresh().catch(() => {})}
              >
                {t("Refresh records")}
              </button>
            </p>
          ) : (
            <p role="status">{t("Loading local agent records…")}</p>
          )}
        </div>
      </section>
    );
  }

  return (
    <ChatWorkspaceInner
      key={agents.activeProfile.id}
      profile={agents.activeProfile}
      profiles={agents.profiles}
    />
  );
}

function ChatWorkspaceInner({
  profile,
  profiles,
}: {
  profile: AgentProfileV2;
  profiles: AgentProfileV2[];
}) {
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
  const [toolsEnabled, setToolsEnabled] = useState(true);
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
  const modelMenuRef = useRef<HTMLDetailsElement>(null);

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
  const defaultUnlocked =
    allConnections.find(
      (a) => a.ref === connection?.ref && !a.locked && !a.planPaused,
    ) ??
    allConnections.find((a) => !a.locked && !a.planPaused) ??
    null;

  const activeConnectionRef =
    modelSelection?.connectionRef ??
    v2.detail?.thread.connectionRef ??
    (profile.provider === "none"
      ? defaultUnlocked?.ref || ""
      : profile.connectionRef || defaultUnlocked?.ref || "");
  const activeAccount = activeConnectionRef
    ? (allConnections.find((a) => a.ref === activeConnectionRef) ?? null)
    : null;
  const activeModel =
    (modelSelection?.model ??
      v2.detail?.thread.model ??
      (profile.provider !== "none" && profile.model ? profile.model : "")) ||
    activeAccount?.catalog?.models.find(
      (m) =>
        m.connectionRef === activeAccount.ref && m.selectable && m.recommended,
    )?.id ||
    activeAccount?.catalog?.models.find(
      (m) => m.connectionRef === activeAccount.ref && m.selectable,
    )?.id ||
    "";

  function setComposerValue(nextText: string) {
    setChatDrafts((cur) => {
      const next = new Map(cur);
      if (nextText) next.set(threadDraftKey, nextText);
      else next.delete(threadDraftKey);
      return next;
    });
  }

  function setModelSelection(sel?: ChatModelDraft) {
    setChatModelDrafts((cur) => {
      const next = new Map(cur);
      if (sel) next.set(threadDraftKey, sel);
      else next.delete(threadDraftKey);
      return next;
    });
  }

  function dismissWelcome() {
    setWelcomeDismissed(true);
    try {
      sessionStorage.setItem("fased.welcome.dismissed", "1");
    } catch {}
  }

  useEffect(() => {
    setEditingTitle(false);
    setTitleDraft(v2.detail?.thread.title ?? "");
  }, [v2.detail?.thread.id, v2.detail?.thread.title]);

  useEffect(() => {
    if (
      !pendingChatPrompt ||
      v2.streaming ||
      consumedPromptIds.current.has(pendingChatPrompt.id)
    ) {
      return;
    }
    if (
      pendingChatPrompt.profileId !== profile.id &&
      profiles.some((p) => p.id === pendingChatPrompt.profileId)
    ) {
      agents.select(pendingChatPrompt.profileId);
      return;
    }
    consumedPromptIds.current.add(pendingChatPrompt.id);
    const next = pendingChatPrompt;
    clearChatPrompt(next.id);
    if (next.draftOnly) {
      v2.startNewThread();
      setChatDrafts((cur) => {
        const copy = new Map(cur);
        copy.set(`${core.instanceId}:${profile.id}:v2:new`, next.prompt);
        return copy;
      });
      return;
    }
    void v2.sendMessage({
      content: next.prompt,
      title: next.title,
      forceNewThread: true,
      connectionRef: activeConnectionRef || undefined,
      model: activeModel || undefined,
      toolsEnabled: true,
    });
  }, [
    pendingChatPrompt,
    profile.id,
    profiles,
    agents,
    core.instanceId,
    v2.streaming,
    v2.startNewThread,
    v2.sendMessage,
    setChatDrafts,
    clearChatPrompt,
    activeConnectionRef,
    activeModel,
  ]);

  useEffect(() => {
    if (
      !pendingChatThread ||
      v2.streaming ||
      consumedThreadIds.current.has(pendingChatThread.id)
    ) {
      return;
    }
    if (
      pendingChatThread.profileId !== profile.id &&
      profiles.some((p) => p.id === pendingChatThread.profileId)
    ) {
      agents.select(pendingChatThread.profileId);
      return;
    }
    consumedThreadIds.current.add(pendingChatThread.id);
    const next = pendingChatThread;
    clearChatThread(next.id);
    void v2.selectThread(next.threadId);
    void v2.refreshThreads();
  }, [
    pendingChatThread,
    profile.id,
    profiles,
    agents,
    v2.streaming,
    v2.selectThread,
    v2.refreshThreads,
    clearChatThread,
  ]);

  useEffect(() => {
    scrollEndRef.current?.scrollIntoView({ block: "end" });
  }, [
    v2.detail?.messages.length,
    v2.streamDraft?.content,
    v2.streamDraft?.toolCalls.length,
    v2.streamDraft?.approvals.length,
  ]);

  const q = search.trim().toLowerCase();
  const visibleThreads = v2.threads.filter(
    (item) =>
      !pendingDeleteIds.has(item.id) &&
      (!q || item.title.toLowerCase().includes(q)),
  );

  const visibleMessages: AgentV2Message[] = (v2.detail?.messages ?? []).filter(
    (m) => m.role !== "tool",
  );
  const lastAssistantId =
    [...visibleMessages].reverse().find((m) => m.role === "assistant")?.id ??
    "";

  async function handleCompact() {
    if (v2.streaming || compactBusy) return;
    const threadId = v2.detail?.thread.id || v2.activeThreadId;
    if (!threadId) {
      showCompactNotice(t("Nothing to compact"));
      return;
    }
    setCompactBusy(true);
    try {
      const res = await v2.compactThread(threadId);
      if (res) {
        showCompactNotice(
          t(res.compacted ? "Context compacted" : "Nothing to compact"),
        );
      }
    } finally {
      setCompactBusy(false);
    }
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    voice.stop();
    if (v2.streaming || !composerValue.trim()) return;
    if (modelMenuRef.current) modelMenuRef.current.open = false;
    const text = composerValue;
    const cmd = parseChatSlashCommand(text);
    if (cmd.kind === "compact") {
      setComposerValue("");
      await handleCompact();
      return;
    }
    if (cmd.kind === "side") {
      const threadId = v2.detail?.thread.id || v2.activeThreadId;
      if (!cmd.question || !threadId) {
        v2.setError(t("Ask a side question"));
        return;
      }
      setComposerValue("");
      const ok = await v2.askSideQuestion({
        threadId,
        content: cmd.question,
        connectionRef: activeConnectionRef || undefined,
        model: activeModel || undefined,
      });
      if (!ok) {
        setComposerValue(text);
      }
      return;
    }
    setComposerValue("");
    const ok = await v2.sendMessage({
      content: text,
      connectionRef: activeConnectionRef || undefined,
      model: activeModel || undefined,
      toolsEnabled,
    });
    if (!ok) {
      setComposerValue(text);
    }
  }

  const showConnectCard =
    core.mode === "ready" &&
    !!connection &&
    !hasConnectedProvider &&
    !core.aiFixture &&
    v2.threads.length === 0 &&
    !v2.detail &&
    !welcomeDismissed;

  const activeProviderName = activeAccount?.provider
    ? connection?.catalog?.providers.find(
        (p) => p.id === activeAccount.provider,
      )?.name || activeAccount.provider
    : "";
  const modelSummaryLabel =
    (activeModel === "fixture-openai-v1" || activeModel === "OpenAI fixture"
      ? t("OpenAI test")
      : activeModel) ||
    activeAccount?.name ||
    activeProviderName ||
    t("Auto model");

  const pendingApprovals = v2.threads.reduce(
    (sum, item) => sum + (item.pendingApprovals ?? 0),
    0,
  );

  return (
    <section
      className={`wt-pane-shell cht-shell ${railOpen ? "rail-open" : ""}`}
      aria-label={t("Agent chat workspace")}
    >
      <h1 className="sr-only">{t("Chat")}</h1>

      <header className="wt-subbar cht-subbar">
        <div className="wt-subbar-left cht-subbar-left">
          <div
            className="hub-subbar-tabs"
            role="tablist"
            aria-label={t("Chat")}
          >
            <button
              type="button"
              role="tab"
              data-testid="chat-tab-chat"
              aria-selected={activeChatTab === "chat"}
              className={`hub-subbar-tab${activeChatTab === "chat" ? " is-active" : ""}`}
              onClick={() => navigate("chat")}
            >
              <MessageSquare size={13} aria-hidden="true" />
              <span>{t("Chat")}</span>
            </button>
            <button
              type="button"
              role="tab"
              data-testid="chat-tab-agents"
              aria-selected={activeChatTab === "agents"}
              className={`hub-subbar-tab${activeChatTab === "agents" ? " is-active" : ""}`}
              onClick={() => navigate("chat/agents")}
            >
              <Bot size={13} aria-hidden="true" />
              <span>{t("Agents")}</span>
              {profiles.length > 0 && (
                <span className="hub-tab-badge">{profiles.length}</span>
              )}
            </button>
          </div>

          {activeChatTab === "chat" && (
            <>
              <button
                type="button"
                className="wt-btn-soft cht-mobile-rail-btn"
                aria-expanded={railOpen}
                onClick={() => setRailOpen((v) => !v)}
              >
                <PanelLeftOpen size={14} aria-hidden="true" />
                <span>{t("Conversations")}</span>
              </button>

              {v2.detail ? (
                editingTitle ? (
                  <form
                    className="cht-rename-form"
                    onSubmit={(e) => {
                      e.preventDefault();
                      const trimmed = titleDraft.trim();
                      if (!trimmed || !v2.detail) return;
                      void v2
                        .renameThread(v2.detail.thread.id, trimmed)
                        .then(() => setEditingTitle(false));
                    }}
                  >
                    <input
                      aria-label={t("Thread title")}
                      value={titleDraft}
                      maxLength={80}
                      autoFocus
                      onChange={(e) => setTitleDraft(e.target.value)}
                    />
                    <button
                      type="submit"
                      className="wt-icon-btn"
                      aria-label={t("Save")}
                      title={t("Save")}
                    >
                      <Check size={14} aria-hidden="true" />
                    </button>
                    <button
                      type="button"
                      className="wt-icon-btn"
                      aria-label={t("Cancel")}
                      title={t("Cancel")}
                      onClick={() => setEditingTitle(false)}
                    >
                      <X size={14} aria-hidden="true" />
                    </button>
                  </form>
                ) : (
                  <div className="cht-thread-heading-group">
                    <h2
                      className="cht-thread-heading-title"
                      onDoubleClick={() => setEditingTitle(true)}
                      title={v2.detail.thread.title}
                    >
                      {v2.detail.thread.title}
                    </h2>
                    <button
                      type="button"
                      className="wt-icon-btn"
                      aria-label={t("Rename thread")}
                      title={t("Rename thread")}
                      disabled={v2.streaming}
                      onClick={() => setEditingTitle(true)}
                    >
                      <Pencil size={13} aria-hidden="true" />
                    </button>
                    {v2.detail.thread.sourceKind === "task" && (
                      <span className="cht-pill cht-thread-source-pill">
                        {t("Task")}
                      </span>
                    )}
                  </div>
                )
              ) : (
                <span className="cht-thread-heading-idle">{profile.name}</span>
              )}
            </>
          )}
        </div>

        <div className="wt-subbar-actions cht-header-actions">
          {activeChatTab === "chat" && v2.detail && (
            <>
              <button
                type="button"
                className="wt-btn-soft cht-compact-btn"
                title={t("Compact conversation")}
                disabled={v2.streaming || compactBusy}
                onClick={() => void handleCompact()}
              >
                {t("Compact")}
              </button>
              <button
                type="button"
                className="wt-icon-btn"
                aria-label={
                  v2.detail.thread.archived
                    ? t("Unarchive conversation")
                    : t("Archive conversation")
                }
                title={
                  v2.detail.thread.archived
                    ? t("Unarchive conversation")
                    : t("Archive conversation")
                }
                disabled={v2.streaming}
                onClick={() => handleArchiveThread(v2.detail!.thread)}
              >
                <History size={14} aria-hidden="true" />
              </button>
              <button
                type="button"
                className="wt-icon-btn"
                aria-label={t("Delete conversation")}
                title={t("Delete conversation")}
                disabled={v2.streaming}
                onClick={() => handleDeleteThread(v2.detail!.thread)}
              >
                <Trash2 size={14} aria-hidden="true" />
              </button>
            </>
          )}
          <button
            type="button"
            className="wt-btn-soft cht-compact-btn"
            data-testid="chat-connect-agent-btn"
            title={t("Connect External Agent")}
            onClick={() => setConnectAgentOpen(true)}
          >
            <Plug size={13} aria-hidden="true" />
            <span>{t("Connect Agent")}</span>
          </button>
        </div>
      </header>

      {activeChatTab === "agents" ? (
        <div className="cht-agents-body">
          <ConnectAgentModal
            open={connectAgentOpen}
            core={core}
            onClose={() => setConnectAgentOpen(false)}
          />
          <div className="hub-container">
            {agents.error && (
              <p className="storage-warning" role="alert">
                {agents.error}{" "}
                <button
                  type="button"
                  className="text-button"
                  onClick={() => void agents.refresh().catch(() => {})}
                >
                  {t("Refresh records")}
                </button>
              </p>
            )}
            <Suspense fallback={<p role="status">{t("Loading")}</p>}>
              <AgentProfileSettings key={agents.profileId} embedded />
              <LocalMcpAccessSection core={core} />
            </Suspense>
          </div>
        </div>
      ) : (
        <div className="cht-body">
          <aside className="cht-rail" aria-label={t("Conversations")}>
            <div className="cht-rail-agent">
              <label className="cht-agent-select-wrap">
                <span className="sr-only">{t("Agent")}</span>
                <select
                  aria-label={t("Agent")}
                  disabled={agents.busy}
                  value={profile.id}
                  onChange={(e) => void agents.select(e.target.value)}
                >
                  {profiles.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </select>
              </label>
              <button
                type="button"
                className="wt-icon-btn"
                aria-label={t("New agent")}
                title={t("New agent")}
                onClick={() => setProfileOpen(true)}
              >
                <Plus size={15} aria-hidden="true" />
              </button>
              <button
                type="button"
                className="wt-icon-btn"
                aria-label={t("Agent settings")}
                title={t("Agent settings")}
                onClick={() => navigate("chat/agents")}
              >
                <Settings size={15} aria-hidden="true" />
              </button>
            </div>

            <div className="cht-rail-head">
              <h2>{t("Conversations")}</h2>
              <div className="cht-rail-actions">
                <button
                  type="button"
                  className={`wt-icon-btn ${v2.showArchived ? "is-active" : ""}`}
                  aria-label={t("Archived conversations")}
                  aria-pressed={v2.showArchived}
                  title={t("Archived conversations")}
                  onClick={() => v2.setShowArchived(!v2.showArchived)}
                >
                  <History size={14} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  className="wt-icon-btn"
                  aria-label={t("New thread")}
                  title={t("New thread")}
                  onClick={() => {
                    v2.startNewThread();
                    setRailOpen(false);
                  }}
                >
                  <Plus size={14} aria-hidden="true" />
                </button>
              </div>
            </div>

            <label className="cht-rail-search">
              <span className="sr-only">{t("Search conversations")}</span>
              <input
                name="search"
                type="search"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={t("Search conversations")}
              />
            </label>

            <div className="cht-thread-list">
              {visibleThreads.map((item) => (
                <div
                  key={item.id}
                  className={`cht-thread-row ${item.id === v2.activeThreadId ? "selected" : ""}`}
                >
                  <button
                    type="button"
                    className={
                      item.id === v2.activeThreadId
                        ? "cht-thread-btn selected"
                        : "cht-thread-btn"
                    }
                    onClick={() => {
                      void v2.selectThread(item.id);
                      setRailOpen(false);
                    }}
                  >
                    <span className="cht-thread-main">
                      {item.sourceKind === "task" && (
                        <Clock3
                          size={12}
                          className="cht-thread-source-icon"
                          aria-hidden="true"
                        />
                      )}
                      <span className="cht-thread-title">{item.title}</span>
                    </span>
                    {(item.pendingApprovals ?? 0) > 0 && (
                      <span
                        className="cht-pending-dot"
                        aria-label={t("Pending approval")}
                      />
                    )}
                  </button>
                  <button
                    type="button"
                    className="wt-icon-btn cht-thread-delete"
                    aria-label={`${t("Delete")} ${item.title}`}
                    onClick={(e) => {
                      e.stopPropagation();
                      handleDeleteThread(item);
                    }}
                  >
                    <Trash2 size={13} aria-hidden="true" />
                  </button>
                </div>
              ))}
              {visibleThreads.length === 0 && (
                <p className="cht-empty-rail">
                  {t(q ? "No matching conversations." : "No conversations")}
                </p>
              )}
            </div>
          </aside>

          <div className="cht-main">
            <ConnectAgentModal
              open={connectAgentOpen}
              core={core}
              onClose={() => setConnectAgentOpen(false)}
            />

            {agents.error && (
              <div className="cht-error-banner" role="alert">
                <span>{agents.error}</span>
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => void agents.refresh().catch(() => {})}
                >
                  {t("Refresh records")}
                </button>
              </div>
            )}

            {undoToast && (
              <div className="cht-undo-toast" role="status" aria-live="polite">
                <span>
                  {t(
                    undoToast.kind === "archive"
                      ? "Conversation archived"
                      : "Conversation deleted",
                  )}
                </span>
                <div className="cht-undo-actions">
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() => void handleUndo()}
                  >
                    <RotateCcw size={13} aria-hidden="true" />
                    <span>{t("Undo")}</span>
                  </button>
                  <button
                    type="button"
                    className="wt-icon-btn"
                    aria-label={t("Dismiss")}
                    onClick={() => {
                      clearUndoTimer();
                      if (undoToast.kind === "delete") {
                        void flushPendingDelete();
                      }
                      setUndoToast(null);
                    }}
                  >
                    <X size={13} aria-hidden="true" />
                  </button>
                </div>
              </div>
            )}

            {compactNotice && (
              <div
                className="cht-compact-notice"
                role="status"
                aria-live="polite"
              >
                <span>{compactNotice}</span>
                <button
                  type="button"
                  className="wt-icon-btn"
                  aria-label={t("Dismiss")}
                  onClick={() => {
                    clearCompactNoticeTimer();
                    setCompactNotice("");
                  }}
                >
                  <X size={13} aria-hidden="true" />
                </button>
              </div>
            )}

            {v2.detail?.thread.summary?.trim() && (
              <details className="cht-summary-banner">
                <summary>{t("Compacted context")}</summary>
                <pre>{v2.detail.thread.summary}</pre>
              </details>
            )}

            {v2.error && (
              <div className="cht-error-banner" role="alert">
                <span>{v2.error}</span>
                <button
                  type="button"
                  className="wt-icon-btn"
                  aria-label={t("Dismiss")}
                  onClick={() => v2.setError("")}
                >
                  <X size={14} aria-hidden="true" />
                </button>
              </div>
            )}

            <ChatMessageList
              messages={visibleMessages}
              lastAssistantId={lastAssistantId}
              activeThreadId={v2.detail?.thread.id}
              threadTainted={
                Boolean(v2.detail?.thread.taintedAt) ||
                v2.detail?.thread.sourceKind === "automation" ||
                v2.detail?.thread.sourceKind === "mcp"
              }
              streaming={v2.streaming}
              streamDraft={v2.streamDraft}
              resolvingApprovalId={v2.resolvingApprovalId}
              lastRecalled={v2.lastRecalled}
              lastHandoff={v2.lastHandoff}
              showConnectCard={showConnectCard}
              scrollEndRef={scrollEndRef}
              onConnectProvider={() => navigate("data/ai")}
              onDismissWelcome={dismissWelcome}
              onDecideApproval={v2.decideApproval}
              onRemember={(text) =>
                setMemoryNoteDraft({ text, error: "", busy: false })
              }
            />

            {v2.sideChat && v2.sideChat.threadId === v2.detail?.thread.id && (
              <aside className="cht-side-card" aria-label={t("Side question")}>
                <div className="cht-side-head">
                  <div className="cht-side-title">
                    <strong>{t("Side question")}</strong>
                    {(v2.sideChat.model || v2.sideChat.provider) && (
                      <span className="cht-pill">
                        {(() => {
                          const raw =
                            v2.sideChat.model || v2.sideChat.provider || "";
                          return raw === "fixture-openai-v1" ||
                            raw === "OpenAI fixture"
                            ? t("OpenAI test")
                            : raw;
                        })()}
                      </span>
                    )}
                  </div>
                  <button
                    type="button"
                    className="wt-icon-btn"
                    aria-label={t("Dismiss")}
                    onClick={() => v2.dismissSideChat()}
                  >
                    <X size={14} aria-hidden="true" />
                  </button>
                </div>
                <p className="cht-side-question">{v2.sideChat.question}</p>
                {v2.sideChat.error && (
                  <p className="cht-tool-err" role="alert">
                    {v2.sideChat.error}
                  </p>
                )}
                {v2.sideChat.content ? (
                  <div className="cht-side-answer">
                    <MarkdownMessage text={v2.sideChat.content} />
                  </div>
                ) : (
                  v2.sideChat.loading && (
                    <span
                      className="cht-typing-pulse"
                      aria-label={t("Working")}
                    >
                      ···
                    </span>
                  )
                )}
              </aside>
            )}

            <ChatComposer
              value={composerValue}
              loading={v2.loading}
              streaming={v2.streaming}
              toolsEnabled={toolsEnabled}
              modelMenuRef={modelMenuRef}
              modelSummaryLabel={modelSummaryLabel}
              activeConnectionRef={activeConnectionRef}
              activeModel={activeModel}
              connection={connection}
              voiceSupported={voice.supported}
              voiceListening={voice.listening}
              onChange={setComposerValue}
              onSubmit={(e) => void handleSubmit(e)}
              onToggleTools={() => setToolsEnabled((v) => !v)}
              onModelSelect={setModelSelection}
              onOpenProviders={() => navigate("data/ai")}
              onToggleVoice={() => voice.toggle(composerValue)}
              onStopStreaming={() => v2.stopStreaming()}
            />
          </div>
        </div>
      )}

      <WorkspaceTelemetry
        left={
          <>
            <StatusDotRail
              items={[
                {
                  id: "ai",
                  label: t("AI Provider"),
                  tone: v2.streaming ? "warn" : "ok",
                  tooltip: `${t("AI Provider")} · ${profile.name} (${
                    v2.streaming ? t("Streaming") : t("Ready")
                  })`,
                  onClick: () => navigate("data/ai"),
                },
              ]}
            />
            <span className="wt-tbar-item">{modelSummaryLabel}</span>
            <span className="wt-tbar-item f-mono">
              {t("Conversations")} <b>{v2.threads.length}</b>
            </span>
            {pendingApprovals > 0 && (
              <span className="wt-tbar-item f-mono">
                <i className="wt-tbar-dot is-warn" aria-hidden="true" />
                {t("Pending approval")} <b>{pendingApprovals}</b>
              </span>
            )}
          </>
        }
      />

      {memoryNoteDraft && (
        <Dialog
          title={t("Memory")}
          onClose={() => {
            if (!memoryNoteDraft.busy) setMemoryNoteDraft(null);
          }}
        >
          <form
            className="dialog-body cht-memory-form"
            onSubmit={async (e) => {
              e.preventDefault();
              const content = memoryNoteDraft.text.trim();
              if (!content || memoryNoteDraft.busy) return;
              setMemoryNoteDraft({
                ...memoryNoteDraft,
                busy: true,
                error: "",
              });
              try {
                await createMemoryV2(core, {
                  profileId: profile.id,
                  scope: "chat",
                  title: v2.detail?.thread.title || "Chat note",
                  content,
                });
                setMemoryNoteDraft(null);
              } catch (err) {
                setMemoryNoteDraft({
                  ...memoryNoteDraft,
                  busy: false,
                  error:
                    err instanceof Error
                      ? err.message
                      : "Could not save memory",
                });
              }
            }}
          >
            {memoryNoteDraft.error && (
              <p className="cht-tool-err" role="alert">
                {memoryNoteDraft.error}
              </p>
            )}
            <label>
              <span>{t("Note")}</span>
              <textarea
                aria-label={t("Note")}
                rows={4}
                maxLength={2000}
                required
                autoFocus
                value={memoryNoteDraft.text}
                disabled={memoryNoteDraft.busy}
                onChange={(e) =>
                  setMemoryNoteDraft({
                    ...memoryNoteDraft,
                    text: e.target.value,
                    error: "",
                  })
                }
              />
            </label>
            <div className="cht-memory-actions">
              <button
                type="submit"
                className="wt-btn-rose-sm"
                disabled={memoryNoteDraft.busy || !memoryNoteDraft.text.trim()}
              >
                {t("Save memory")}
              </button>
            </div>
          </form>
        </Dialog>
      )}
    </section>
  );
}
