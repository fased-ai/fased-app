import { useChatSession } from "./useChatSession";
import { ChatToolbar } from "./ChatToolbar";
import { useChatComposer } from "./useChatComposer";
import { Suspense, useEffect } from "react";
import { lazyWithRetry } from "../../lib/chunk-recovery";
import { createMemoryV2, type AgentProfileV2 } from "../../agents-v2";
import {
  Clock3,
  History,
  Plus,
  RotateCcw,
  Settings,
  Trash2,
  X,
} from "../../icons";
import { useUI } from "../../ui-preferences";
import { useWorkspace, useOverlayToasts } from "../../workspace";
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
  const session = useChatSession(profile);
  const { undoToast, memoryNoteDraft } = session;
  const chatComposer = useChatComposer(session, profile, profiles);

  const { overlayQueue, dismissOverlay } = useOverlayToasts();
  const messages = session.v2.detail?.messages;
  useEffect(() => {
    for (const alert of overlayQueue) {
      if (
        alert.approvalId &&
        messages?.some((m) =>
          m.approvals?.some(
            (a) =>
              a.id === alert.approvalId &&
              (a.status === "approved" || a.status === "rejected"),
          ),
        )
      )
        dismissOverlay(alert.id);
    }
  }, [messages, overlayQueue, dismissOverlay]);

  const pendingApprovals = session.v2.threads.reduce(
    (sum, item) => sum + (item.pendingApprovals ?? 0),
    0,
  );

  return (
    <section
      className={`wt-pane-shell cht-shell ${session.railOpen ? "rail-open" : ""}`}
      aria-label={session.t("Agent chat workspace")}
    >
      <h1 className="sr-only">{session.t("Chat")}</h1>

      <ChatToolbar
        session={session}
        chatComposer={chatComposer}
        profile={profile}
        profiles={profiles}
      />

      {session.activeChatTab === "agents" ? (
        <div className="cht-agents-body">
          <ConnectAgentModal
            open={session.connectAgentOpen}
            core={session.core}
            onClose={() => session.setConnectAgentOpen(false)}
          />
          <div className="hub-container">
            {session.agents.error && (
              <p className="storage-warning" role="alert">
                {session.agents.error}{" "}
                <button
                  type="button"
                  className="text-button"
                  onClick={() => void session.agents.refresh().catch(() => {})}
                >
                  {session.t("Refresh records")}
                </button>
              </p>
            )}
            <Suspense fallback={<p role="status">{session.t("Loading")}</p>}>
              <AgentProfileSettings key={session.agents.profileId} embedded />
              <LocalMcpAccessSection core={session.core} />
            </Suspense>
          </div>
        </div>
      ) : (
        <div className="cht-body">
          <aside className="cht-rail" aria-label={session.t("Conversations")}>
            <div className="cht-rail-agent">
              <label className="cht-agent-select-wrap">
                <span className="sr-only">{session.t("Agent")}</span>
                <select
                  aria-label={session.t("Agent")}
                  disabled={session.agents.busy}
                  value={profile.id}
                  onChange={(e) => void session.agents.select(e.target.value)}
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
                aria-label={session.t("New agent")}
                title={session.t("New agent")}
                onClick={() => session.setProfileOpen(true)}
              >
                <Plus size={15} aria-hidden="true" />
              </button>
              <button
                type="button"
                className="wt-icon-btn"
                aria-label={session.t("Agent settings")}
                title={session.t("Agent settings")}
                onClick={() => session.navigate("chat/agents")}
              >
                <Settings size={15} aria-hidden="true" />
              </button>
            </div>

            <div className="cht-rail-head">
              <h2>{session.t("Conversations")}</h2>
              <div className="cht-rail-actions">
                <button
                  type="button"
                  className={`wt-icon-btn ${session.v2.showArchived ? "is-active" : ""}`}
                  aria-label={session.t("Archived conversations")}
                  aria-pressed={session.v2.showArchived}
                  title={session.t("Archived conversations")}
                  onClick={() =>
                    session.v2.setShowArchived(!session.v2.showArchived)
                  }
                >
                  <History size={14} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  className="wt-icon-btn"
                  aria-label={session.t("New thread")}
                  title={session.t("New thread")}
                  onClick={() => {
                    session.v2.startNewThread();
                    session.setRailOpen(false);
                  }}
                >
                  <Plus size={14} aria-hidden="true" />
                </button>
              </div>
            </div>

            <label className="cht-rail-search">
              <span className="sr-only">
                {session.t("Search conversations")}
              </span>
              <input
                name="search"
                type="search"
                value={session.search}
                onChange={(e) => session.setSearch(e.target.value)}
                placeholder={session.t("Search conversations")}
              />
            </label>

            <div className="cht-thread-list">
              {chatComposer.visibleThreads.map((item) => (
                <div
                  key={item.id}
                  className={`cht-thread-row ${item.id === session.v2.activeThreadId ? "selected" : ""}`}
                >
                  <button
                    type="button"
                    className={
                      item.id === session.v2.activeThreadId
                        ? "cht-thread-btn selected"
                        : "cht-thread-btn"
                    }
                    onClick={() => {
                      void session.v2.selectThread(item.id);
                      session.setRailOpen(false);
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
                        aria-label={session.t("Pending approval")}
                      />
                    )}
                  </button>
                  <button
                    type="button"
                    className="wt-icon-btn cht-thread-delete"
                    aria-label={`${session.t("Delete")} ${item.title}`}
                    onClick={(e) => {
                      e.stopPropagation();
                      session.handleDeleteThread(item);
                    }}
                  >
                    <Trash2 size={13} aria-hidden="true" />
                  </button>
                </div>
              ))}
              {chatComposer.visibleThreads.length === 0 && (
                <p className="cht-empty-rail">
                  {session.t(
                    chatComposer.q
                      ? "No matching conversations."
                      : "No conversations",
                  )}
                </p>
              )}
            </div>
          </aside>

          <div className="cht-main">
            <ConnectAgentModal
              open={session.connectAgentOpen}
              core={session.core}
              onClose={() => session.setConnectAgentOpen(false)}
            />

            {session.agents.error && (
              <div className="cht-error-banner" role="alert">
                <span>{session.agents.error}</span>
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => void session.agents.refresh().catch(() => {})}
                >
                  {session.t("Refresh records")}
                </button>
              </div>
            )}

            {undoToast && (
              <div className="cht-undo-toast" role="status" aria-live="polite">
                <span>
                  {session.t(
                    undoToast.kind === "archive"
                      ? "Conversation archived"
                      : "Conversation deleted",
                  )}
                </span>
                <div className="cht-undo-actions">
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() => void session.handleUndo()}
                  >
                    <RotateCcw size={13} aria-hidden="true" />
                    <span>{session.t("Undo")}</span>
                  </button>
                  <button
                    type="button"
                    className="wt-icon-btn"
                    aria-label={session.t("Dismiss")}
                    onClick={() => {
                      session.clearUndoTimer();
                      if (undoToast.kind === "delete") {
                        void session.flushPendingDelete();
                      }
                      session.setUndoToast(null);
                    }}
                  >
                    <X size={13} aria-hidden="true" />
                  </button>
                </div>
              </div>
            )}

            {session.compactNotice && (
              <div
                className="cht-compact-notice"
                role="status"
                aria-live="polite"
              >
                <span>{session.compactNotice}</span>
                <button
                  type="button"
                  className="wt-icon-btn"
                  aria-label={session.t("Dismiss")}
                  onClick={() => {
                    session.clearCompactNoticeTimer();
                    session.setCompactNotice("");
                  }}
                >
                  <X size={13} aria-hidden="true" />
                </button>
              </div>
            )}

            {session.v2.detail?.thread.summary?.trim() && (
              <details className="cht-summary-banner">
                <summary>{session.t("Compacted context")}</summary>
                <pre>{session.v2.detail.thread.summary}</pre>
              </details>
            )}

            {session.v2.error && (
              <div className="cht-error-banner" role="alert">
                <span>{session.v2.error}</span>
                <button
                  type="button"
                  className="wt-icon-btn"
                  aria-label={session.t("Dismiss")}
                  onClick={() => session.v2.setError("")}
                >
                  <X size={14} aria-hidden="true" />
                </button>
              </div>
            )}

            <ChatMessageList
              messages={chatComposer.visibleMessages}
              lastAssistantId={chatComposer.lastAssistantId}
              activeThreadId={session.v2.detail?.thread.id}
              threadTainted={
                Boolean(session.v2.detail?.thread.taintedAt) ||
                session.v2.detail?.thread.sourceKind === "automation" ||
                session.v2.detail?.thread.sourceKind === "mcp"
              }
              streaming={session.v2.streaming}
              streamDraft={session.v2.streamDraft}
              resolvingApprovalId={session.v2.resolvingApprovalId}
              lastRecalled={session.v2.lastRecalled}
              lastHandoff={session.v2.lastHandoff}
              showConnectCard={chatComposer.showConnectCard}
              scrollEndRef={session.scrollEndRef}
              onConnectProvider={() => session.navigate("data/ai")}
              onDismissWelcome={chatComposer.dismissWelcome}
              onDecideApproval={session.v2.decideApproval}
              onRemember={(text) =>
                session.setMemoryNoteDraft({ text, error: "", busy: false })
              }
            />

            {session.v2.sideChat &&
              session.v2.sideChat.threadId === session.v2.detail?.thread.id && (
                <aside
                  className="cht-side-card"
                  aria-label={session.t("Side question")}
                >
                  <div className="cht-side-head">
                    <div className="cht-side-title">
                      <strong>{session.t("Side question")}</strong>
                      {(session.v2.sideChat.model ||
                        session.v2.sideChat.provider) && (
                        <span className="cht-pill">
                          {(() => {
                            const raw =
                              session.v2.sideChat.model ||
                              session.v2.sideChat.provider ||
                              "";
                            return raw === "fixture-openai-v1" ||
                              raw === "OpenAI fixture"
                              ? session.t("OpenAI test")
                              : raw;
                          })()}
                        </span>
                      )}
                    </div>
                    <button
                      type="button"
                      className="wt-icon-btn"
                      aria-label={session.t("Dismiss")}
                      onClick={() => session.v2.dismissSideChat()}
                    >
                      <X size={14} aria-hidden="true" />
                    </button>
                  </div>
                  <p className="cht-side-question">
                    {session.v2.sideChat.question}
                  </p>
                  {session.v2.sideChat.error && (
                    <p className="cht-tool-err" role="alert">
                      {session.v2.sideChat.error}
                    </p>
                  )}
                  {session.v2.sideChat.content ? (
                    <div className="cht-side-answer">
                      <MarkdownMessage text={session.v2.sideChat.content} />
                    </div>
                  ) : (
                    session.v2.sideChat.loading && (
                      <span
                        className="cht-typing-pulse"
                        aria-label={session.t("Working")}
                      >
                        ···
                      </span>
                    )
                  )}
                </aside>
              )}

            <ChatComposer
              key={session.threadDraftKey}
              historyCount={session.v2.detail?.messages?.length ?? 0}
              value={session.composerValue}
              loading={session.v2.loading}
              streaming={session.v2.streaming}
              toolsEnabled={session.toolsEnabled}
              modelSummaryLabel={chatComposer.modelSummaryLabel}
              activeConnectionRef={session.activeConnectionRef}
              activeModel={session.activeModel}
              connection={session.connection}
              voiceSupported={session.voice.supported}
              voiceListening={session.voice.listening}
              onChange={chatComposer.setComposerValue}
              onSubmit={(e) => void chatComposer.handleSubmit(e)}
              onToggleTools={() => session.setToolsEnabled((v) => !v)}
              onModelSelect={chatComposer.setModelSelection}
              onOpenProviders={() => session.navigate("data/ai")}
              onToggleVoice={() => session.voice.toggle(session.composerValue)}
              onStopStreaming={() => session.v2.stopStreaming()}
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
                  label: session.t("AI Provider"),
                  tone: session.v2.streaming ? "warn" : "ok",
                  tooltip: `${session.t("AI Provider")} · ${profile.name} (${
                    session.v2.streaming
                      ? session.t("Streaming")
                      : session.t("Ready")
                  })`,
                  onClick: () => session.navigate("data/ai"),
                },
              ]}
            />
            <span className="wt-tbar-item">
              {chatComposer.modelSummaryLabel}
            </span>
            <span className="wt-tbar-item f-mono">
              {session.t("Conversations")} <b>{session.v2.threads.length}</b>
            </span>
            {pendingApprovals > 0 && (
              <span className="wt-tbar-item f-mono">
                <i className="wt-tbar-dot is-warn" aria-hidden="true" />
                {session.t("Pending approval")} <b>{pendingApprovals}</b>
              </span>
            )}
          </>
        }
      />

      {memoryNoteDraft && (
        <Dialog
          title={session.t("Memory")}
          onClose={() => {
            if (!memoryNoteDraft.busy) session.setMemoryNoteDraft(null);
          }}
        >
          <form
            className="dialog-body cht-memory-form"
            onSubmit={async (e) => {
              e.preventDefault();
              const content = memoryNoteDraft.text.trim();
              if (!content || memoryNoteDraft.busy) return;
              session.setMemoryNoteDraft({
                ...memoryNoteDraft,
                busy: true,
                error: "",
              });
              try {
                await createMemoryV2(session.core, {
                  profileId: profile.id,
                  scope: "chat",
                  title: session.v2.detail?.thread.title || "Chat note",
                  content,
                });
                session.setMemoryNoteDraft(null);
              } catch (err) {
                session.setMemoryNoteDraft({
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
              <span>{session.t("Note")}</span>
              <textarea
                aria-label={session.t("Note")}
                rows={4}
                maxLength={2000}
                required
                autoFocus
                value={memoryNoteDraft.text}
                disabled={memoryNoteDraft.busy}
                onChange={(e) =>
                  session.setMemoryNoteDraft({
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
                {session.t("Save memory")}
              </button>
            </div>
          </form>
        </Dialog>
      )}
    </section>
  );
}
