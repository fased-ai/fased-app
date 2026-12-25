import { accountLabel } from "../../provider-signin-ui";
import type { ChatSession } from "./useChatSession";
import { useEffect, type FormEvent } from "react";
import {
  parseChatSlashCommand,
  type AgentProfileV2,
  type AgentV2Message,
} from "../../agents-v2";
import { type ChatModelDraft } from "../../workspace";
import { ChatComposer } from "./ChatComposer";
export function useChatComposer(
  session: ChatSession,
  profile: AgentProfileV2,
  profiles: AgentProfileV2[],
) {
  const { pendingChatPrompt, pendingChatThread, activeAccount } = session;
  function setComposerValue(nextText: string) {
    session.setChatDrafts((cur) => {
      const next = new Map(cur);
      if (nextText) next.set(session.threadDraftKey, nextText);
      else next.delete(session.threadDraftKey);
      return next;
    });
  }

  function setModelSelection(sel?: ChatModelDraft) {
    session.setChatModelDrafts((cur) => {
      const next = new Map(cur);
      if (sel) next.set(session.threadDraftKey, sel);
      else next.delete(session.threadDraftKey);
      return next;
    });
  }

  function dismissWelcome() {
    session.setWelcomeDismissed(true);
    try {
      sessionStorage.setItem("fased.welcome.dismissed", "1");
    } catch {}
  }

  useEffect(() => {
    session.setEditingTitle(false);
    session.setTitleDraft(session.v2.detail?.thread.title ?? "");
  }, [session.v2.detail?.thread.id, session.v2.detail?.thread.title]);

  useEffect(() => {
    if (
      !pendingChatPrompt ||
      session.v2.streaming ||
      session.consumedPromptIds.current.has(pendingChatPrompt.id)
    ) {
      return;
    }
    if (
      pendingChatPrompt.profileId !== profile.id &&
      profiles.some((p) => p.id === pendingChatPrompt.profileId)
    ) {
      session.agents.select(pendingChatPrompt.profileId);
      return;
    }
    session.consumedPromptIds.current.add(pendingChatPrompt.id);
    const next = pendingChatPrompt;
    session.clearChatPrompt(next.id);
    if (next.draftOnly) {
      session.v2.startNewThread();
      session.setChatDrafts((cur) => {
        const copy = new Map(cur);
        copy.set(
          `${session.core.instanceId}:${profile.id}:v2:new`,
          next.prompt,
        );
        return copy;
      });
      return;
    }
    void session.v2.sendMessage({
      content: next.prompt,
      title: next.title,
      forceNewThread: true,
      connectionRef: session.activeConnectionRef || undefined,
      model: session.activeModel || undefined,
      toolsEnabled: true,
    });
  }, [
    pendingChatPrompt,
    profile.id,
    profiles,
    session.agents,
    session.core.instanceId,
    session.v2.streaming,
    session.v2.startNewThread,
    session.v2.sendMessage,
    session.setChatDrafts,
    session.clearChatPrompt,
    session.activeConnectionRef,
    session.activeModel,
  ]);

  useEffect(() => {
    if (
      !pendingChatThread ||
      session.v2.streaming ||
      session.consumedThreadIds.current.has(pendingChatThread.id)
    ) {
      return;
    }
    if (
      pendingChatThread.profileId !== profile.id &&
      profiles.some((p) => p.id === pendingChatThread.profileId)
    ) {
      session.agents.select(pendingChatThread.profileId);
      return;
    }
    session.consumedThreadIds.current.add(pendingChatThread.id);
    const next = pendingChatThread;
    session.clearChatThread(next.id);
    void session.v2.selectThread(next.threadId);
    void session.v2.refreshThreads();
  }, [
    pendingChatThread,
    profile.id,
    profiles,
    session.agents,
    session.v2.streaming,
    session.v2.selectThread,
    session.v2.refreshThreads,
    session.clearChatThread,
  ]);

  useEffect(() => {
    session.scrollEndRef.current?.scrollIntoView({ block: "end" });
  }, [
    session.v2.detail?.messages.length,
    session.v2.streamDraft?.content,
    session.v2.streamDraft?.toolCalls.length,
    session.v2.streamDraft?.approvals.length,
  ]);

  const q = session.search.trim().toLowerCase();
  const visibleThreads = session.v2.threads.filter(
    (item) =>
      !session.pendingDeleteIds.has(item.id) &&
      (!q || item.title.toLowerCase().includes(q)),
  );

  const visibleMessages: AgentV2Message[] = (
    session.v2.detail?.messages ?? []
  ).filter((m) => m.role !== "tool");
  const lastAssistantId =
    [...visibleMessages].reverse().find((m) => m.role === "assistant")?.id ??
    "";

  async function handleCompact() {
    if (session.v2.streaming || session.compactBusy) return;
    const threadId = session.v2.detail?.thread.id || session.v2.activeThreadId;
    if (!threadId) {
      session.showCompactNotice(session.t("Nothing to compact"));
      return;
    }
    session.setCompactBusy(true);
    try {
      const res = await session.v2.compactThread(threadId);
      if (res) {
        session.showCompactNotice(
          session.t(res.compacted ? "Context compacted" : "Nothing to compact"),
        );
      }
    } finally {
      session.setCompactBusy(false);
    }
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    session.voice.stop();
    if (session.v2.streaming || !session.composerValue.trim()) return;
    if (session.modelMenuRef.current) session.modelMenuRef.current.open = false;
    const text = session.composerValue;
    const cmd = parseChatSlashCommand(text);
    if (cmd.kind === "compact") {
      setComposerValue("");
      await handleCompact();
      return;
    }
    if (cmd.kind === "side") {
      const threadId =
        session.v2.detail?.thread.id || session.v2.activeThreadId;
      if (!cmd.question || !threadId) {
        session.v2.setError(session.t("Ask a side question"));
        return;
      }
      setComposerValue("");
      const ok = await session.v2.askSideQuestion({
        threadId,
        content: cmd.question,
        connectionRef: session.activeConnectionRef || undefined,
        model: session.activeModel || undefined,
      });
      if (!ok) {
        setComposerValue(text);
      }
      return;
    }
    setComposerValue("");
    const ok = await session.v2.sendMessage({
      content: text,
      connectionRef: session.activeConnectionRef || undefined,
      model: session.activeModel || undefined,
      toolsEnabled: session.toolsEnabled,
    });
    if (!ok) {
      setComposerValue(text);
    }
  }

  const showConnectCard =
    session.core.mode === "ready" &&
    !!session.connection &&
    !session.hasConnectedProvider &&
    !session.core.aiFixture &&
    session.v2.threads.length === 0 &&
    !session.v2.detail &&
    !session.welcomeDismissed;

  const activeProviderName = activeAccount?.provider
    ? session.connection?.catalog?.providers.find(
        (p) => p.id === activeAccount.provider,
      )?.name || activeAccount.provider
    : "";
  const modelSummaryLabel =
    (session.activeModel === "fixture-openai-v1" ||
    session.activeModel === "OpenAI fixture"
      ? session.t("OpenAI test")
      : session.activeModel) ||
    (activeAccount && accountLabel(activeAccount)) ||
    activeProviderName ||
    session.t("Local only · choose a provider");

  return {
    setComposerValue,
    setModelSelection,
    dismissWelcome,
    handleCompact,
    handleSubmit,
    q,
    visibleThreads,
    visibleMessages,
    lastAssistantId,
    showConnectCard,
    modelSummaryLabel,
  };
}
export type ChatComposer = ReturnType<typeof useChatComposer>;
