import type { ChatSession } from "./useChatSession";
import type { ChatComposer } from "./useChatComposer";
import { type AgentProfileV2 } from "../../agents-v2";
import {
  Bot,
  Check,
  History,
  MessageSquare,
  PanelLeftOpen,
  Pencil,
  Plug,
  Trash2,
  X,
} from "../../icons";

export function ChatToolbar({
  session,
  chatComposer,
  profile,
  profiles,
}: {
  session: ChatSession;
  chatComposer: ChatComposer;
  profile: AgentProfileV2;
  profiles: AgentProfileV2[];
}) {
  return (
    <>
      <header className="wt-subbar cht-subbar">
        <div className="wt-subbar-left cht-subbar-left">
          <div
            className="hub-subbar-tabs"
            role="tablist"
            aria-label={session.t("Chat")}
          >
            <button
              type="button"
              role="tab"
              data-testid="chat-tab-chat"
              aria-selected={session.activeChatTab === "chat"}
              className={`hub-subbar-tab${session.activeChatTab === "chat" ? " is-active" : ""}`}
              onClick={() => session.navigate("chat")}
            >
              <MessageSquare size={13} aria-hidden="true" />
              <span>{session.t("Chat")}</span>
            </button>
            <button
              type="button"
              role="tab"
              data-testid="chat-tab-agents"
              aria-selected={session.activeChatTab === "agents"}
              className={`hub-subbar-tab${session.activeChatTab === "agents" ? " is-active" : ""}`}
              onClick={() => session.navigate("chat/agents")}
            >
              <Bot size={13} aria-hidden="true" />
              <span>{session.t("Agents")}</span>
              {profiles.length > 0 && (
                <span className="hub-tab-badge">{profiles.length}</span>
              )}
            </button>
          </div>

          {session.activeChatTab === "chat" && (
            <>
              <button
                type="button"
                className="wt-btn-soft cht-mobile-rail-btn"
                aria-expanded={session.railOpen}
                onClick={() => session.setRailOpen((v) => !v)}
              >
                <PanelLeftOpen size={14} aria-hidden="true" />
                <span>{session.t("Conversations")}</span>
              </button>

              {session.v2.detail ? (
                session.editingTitle ? (
                  <form
                    className="cht-rename-form"
                    onSubmit={(e) => {
                      e.preventDefault();
                      const trimmed = session.titleDraft.trim();
                      if (!trimmed || !session.v2.detail) return;
                      void session.v2
                        .renameThread(session.v2.detail.thread.id, trimmed)
                        .then(() => session.setEditingTitle(false));
                    }}
                  >
                    <input
                      aria-label={session.t("Thread title")}
                      value={session.titleDraft}
                      maxLength={80}
                      autoFocus
                      onChange={(e) => session.setTitleDraft(e.target.value)}
                    />
                    <button
                      type="submit"
                      className="wt-icon-btn"
                      aria-label={session.t("Save")}
                      title={session.t("Save")}
                    >
                      <Check size={14} aria-hidden="true" />
                    </button>
                    <button
                      type="button"
                      className="wt-icon-btn"
                      aria-label={session.t("Cancel")}
                      title={session.t("Cancel")}
                      onClick={() => session.setEditingTitle(false)}
                    >
                      <X size={14} aria-hidden="true" />
                    </button>
                  </form>
                ) : (
                  <div className="cht-thread-heading-group">
                    <h2
                      className="cht-thread-heading-title"
                      onDoubleClick={() => session.setEditingTitle(true)}
                      title={session.v2.detail.thread.title}
                    >
                      {session.v2.detail.thread.title}
                    </h2>
                    <button
                      type="button"
                      className="wt-icon-btn"
                      aria-label={session.t("Rename thread")}
                      title={session.t("Rename thread")}
                      disabled={session.v2.streaming}
                      onClick={() => session.setEditingTitle(true)}
                    >
                      <Pencil size={13} aria-hidden="true" />
                    </button>
                    {session.v2.detail.thread.sourceKind === "task" && (
                      <span className="cht-pill cht-thread-source-pill">
                        {session.t("Task")}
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
          {session.activeChatTab === "chat" && session.v2.detail && (
            <>
              <button
                type="button"
                className="wt-btn-soft cht-compact-btn"
                title={session.t("Compact conversation")}
                disabled={session.v2.streaming || session.compactBusy}
                onClick={() => void chatComposer.handleCompact()}
              >
                {session.t("Compact")}
              </button>
              <button
                type="button"
                className="wt-icon-btn"
                aria-label={
                  session.v2.detail.thread.archived
                    ? session.t("Unarchive conversation")
                    : session.t("Archive conversation")
                }
                title={
                  session.v2.detail.thread.archived
                    ? session.t("Unarchive conversation")
                    : session.t("Archive conversation")
                }
                disabled={session.v2.streaming}
                onClick={() =>
                  session.handleArchiveThread(session.v2.detail!.thread)
                }
              >
                <History size={14} aria-hidden="true" />
              </button>
              <button
                type="button"
                className="wt-icon-btn"
                aria-label={session.t("Delete conversation")}
                title={session.t("Delete conversation")}
                disabled={session.v2.streaming}
                onClick={() =>
                  session.handleDeleteThread(session.v2.detail!.thread)
                }
              >
                <Trash2 size={14} aria-hidden="true" />
              </button>
            </>
          )}
          <button
            type="button"
            className="wt-btn-soft cht-compact-btn"
            data-testid="chat-connect-agent-btn"
            title={session.t("Connect External Agent")}
            onClick={() => session.setConnectAgentOpen(true)}
          >
            <Plug size={13} aria-hidden="true" />
            <span>{session.t("Connect Agent")}</span>
          </button>
        </div>
      </header>
    </>
  );
}
