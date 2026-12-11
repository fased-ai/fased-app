import { useState, type RefObject } from "react";
import { Check, Copy, Globe2 } from "../../icons";
import { parseFasedVisualSpec, parseSafeVisualHTML } from "../../agent-visuals";
import {
  extractMessageCitations,
  formatToolLabel,
  formatToolSummary,
  parseDelegatedToolSummary,
  parseMarkdownBlocks,
  safeHttpsHref,
  type AgentToolCall,
  type AgentV2Message,
  type AgentV2SecretSubmission,
  type InlineSegment,
  type StreamDraft,
} from "../../agents-v2";
import { useUI } from "../../ui-preferences";
import { AgentVisualBlock } from "../AgentVisualBlock";
import { ChatApprovalCard } from "./ChatApprovalCard";

function displayModelName(value: string, t: (key: string) => string): string {
  return value === "fixture-openai-v1" || value === "OpenAI fixture"
    ? t("OpenAI test")
    : value;
}

function renderInline(segments: InlineSegment[]) {
  return segments.map((seg, i) => {
    if (seg.kind === "bold") return <strong key={i}>{seg.text}</strong>;
    if (seg.kind === "code") {
      return (
        <code key={i} className="cht-inline-code">
          {seg.text}
        </code>
      );
    }
    if (seg.kind === "link") {
      const href = safeHttpsHref(seg.url);
      if (!href) return <span key={i}>{seg.text}</span>;
      let host = "";
      try {
        host = new URL(href).hostname;
      } catch {}
      return (
        <a
          key={i}
          href={href}
          target="_blank"
          rel="noopener noreferrer"
          className="cht-inline-link"
          title={host || href}
        >
          {seg.text}
          {host && !seg.text.includes(host) ? ` (${host})` : ""}
        </a>
      );
    }
    return <span key={i}>{seg.text}</span>;
  });
}

function CodeBlock({ lang, code }: { lang: string; code: string }) {
  const { t } = useUI();
  const [copied, setCopied] = useState(false);
  return (
    <div className="cht-code-block">
      <div className="cht-code-bar">
        <span>{lang || "code"}</span>
        <button
          type="button"
          className="cht-copy-btn"
          aria-label={t("Copy code")}
          onClick={() => {
            void navigator.clipboard?.writeText(code);
            setCopied(true);
            setTimeout(() => setCopied(false), 1200);
          }}
        >
          {copied ? <Check size={13} /> : <Copy size={13} />}
        </button>
      </div>
      <pre>
        <code>{code}</code>
      </pre>
    </div>
  );
}

export function MarkdownMessage({
  text,
  tainted = false,
}: {
  text: string;
  tainted?: boolean;
}) {
  const blocks = parseMarkdownBlocks(text);
  return (
    <div className="cht-markdown">
      {blocks.map((block, idx) => {
        if (block.kind === "code") {
          const lang = block.lang.trim().toLowerCase();
          if (
            lang === "fased-visual" &&
            parseFasedVisualSpec(block.code) !== null
          ) {
            return (
              <AgentVisualBlock
                key={idx}
                lang={lang}
                code={block.code}
                defaultView="preview"
                tainted={tainted}
              />
            );
          }
          if (
            lang === "fased-html" &&
            parseSafeVisualHTML(block.code).length > 0
          ) {
            return (
              <AgentVisualBlock
                key={idx}
                lang={lang}
                code={block.code}
                defaultView="preview"
              />
            );
          }
          if (
            (lang === "html" || lang === "svg") &&
            parseSafeVisualHTML(block.code).length > 0
          ) {
            return (
              <AgentVisualBlock
                key={idx}
                lang={lang}
                code={block.code}
                defaultView="code"
              />
            );
          }
          return <CodeBlock key={idx} lang={block.lang} code={block.code} />;
        }
        if (block.kind === "list") {
          return (
            <ul key={idx} className="cht-list">
              {block.items.map((item, j) => (
                <li key={j}>{renderInline(item)}</li>
              ))}
            </ul>
          );
        }
        return <p key={idx}>{renderInline(block.segments)}</p>;
      })}
    </div>
  );
}

function toolStatusLabel(status: string, t: (s: string) => string) {
  switch (status) {
    case "running":
      return t("Running");
    case "completed":
      return t("Done");
    case "awaiting_approval":
      return t("Pending");
    case "rejected":
      return t("Rejected");
    case "error":
      return t("Error");
    default:
      return t(status);
  }
}

function formatPrettyJSON(raw?: string) {
  if (!raw) return "";
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}

function formatTokenCount(total: number, t: (s: string) => string) {
  const formatted =
    total >= 1000
      ? `${(total / 1000).toFixed(1).replace(/\.0$/, "")}K`
      : String(total);
  return t("{count} tokens").replace("{count}", formatted);
}

function ToolCallRow({ tc }: { tc: AgentToolCall }) {
  const { t } = useUI();
  const summary =
    tc.status === "completed"
      ? formatToolSummary(tc.toolName, tc.resultJson)
      : "";
  const delegated =
    tc.toolName === "delegate_to_agent" && tc.status === "completed"
      ? parseDelegatedToolSummary(tc.resultJson)
      : null;
  return (
    <details className="cht-tool-call" data-status={tc.status}>
      <summary>
        <span className="cht-tool-head">
          <span className="cht-tool-name">{formatToolLabel(tc.toolName)}</span>
          {summary && <span className="cht-tool-summary">{summary}</span>}
        </span>
        <span className={`cht-pill cht-pill-${tc.status}`}>
          {toolStatusLabel(tc.status, t)}
        </span>
      </summary>
      <div className="cht-tool-body">
        {delegated && (
          <div className="cht-delegate-summary">
            <strong>
              {t("Delegated to {agent}").replace(
                "{agent}",
                delegated.agentName,
              )}
            </strong>
            <MarkdownMessage text={delegated.summary} />
          </div>
        )}
        {tc.argsJson && tc.argsJson !== "{}" && (
          <pre className="cht-tool-pre">{formatPrettyJSON(tc.argsJson)}</pre>
        )}
        {tc.resultJson && (
          <pre className="cht-tool-pre">{formatPrettyJSON(tc.resultJson)}</pre>
        )}
        {tc.errorText && <p className="cht-tool-err">{tc.errorText}</p>}
      </div>
    </details>
  );
}

export function ChatMessageList({
  messages,
  lastAssistantId,
  activeThreadId,
  threadTainted = false,
  streaming,
  streamDraft,
  resolvingApprovalId,
  lastRecalled,
  lastHandoff,
  showConnectCard,
  scrollEndRef,
  onConnectProvider,
  onDismissWelcome,
  onDecideApproval,
  onRemember,
}: {
  messages: AgentV2Message[];
  lastAssistantId: string;
  activeThreadId?: string;
  threadTainted?: boolean;
  streaming: boolean;
  streamDraft: StreamDraft | null;
  resolvingApprovalId: string;
  lastRecalled: { threadId: string; count: number; titles: string[] } | null;
  lastHandoff: {
    threadId: string;
    fromModel: string;
    fromProvider: string;
  } | null;
  showConnectCard: boolean;
  scrollEndRef: RefObject<HTMLDivElement | null>;
  onConnectProvider: () => void;
  onDismissWelcome: () => void;
  onDecideApproval: (
    id: string,
    decision: "approve" | "reject",
    note: string,
    secret?: AgentV2SecretSubmission,
  ) => Promise<boolean>;
  onRemember: (initialText: string) => void;
}) {
  const { t } = useUI();

  const formatRecalledLabel = (count: number) =>
    count === 1
      ? t("1 rule recalled")
      : t("{count} rules recalled").replace("{count}", String(count));

  return (
    <div className="cht-messages" aria-live="polite">
      <div className="cht-messages-inner">
        {showConnectCard && (
          <section className="cht-connect-card" aria-label={t("Connect AI")}>
            <h2>{t("Connect AI")}</h2>
            <div className="cht-connect-actions">
              <button
                type="button"
                className="wt-btn-rose-sm"
                onClick={onConnectProvider}
              >
                {t("Connect provider")}
              </button>
              <button
                type="button"
                className="wt-btn-soft"
                onClick={onDismissWelcome}
              >
                {t("Skip")}
              </button>
            </div>
          </section>
        )}

        {messages.map((m) => {
          const citations =
            m.role === "assistant" ? extractMessageCitations(m.toolCalls) : [];
          return (
            <article key={m.id} className={`cht-message cht-message-${m.role}`}>
              {m.role === "user" ? (
                <div className="cht-user-bubble">{m.content}</div>
              ) : (
                <div className="cht-assistant-turn">
                  {m.reasoning && (
                    <details className="cht-thinking">
                      <summary>{t("Thinking")}</summary>
                      <pre>{m.reasoning}</pre>
                    </details>
                  )}
                  {(m.toolCalls?.length ?? 0) > 0 && (
                    <div className="cht-tool-list">
                      {m.toolCalls!.map((tc) => (
                        <ToolCallRow key={tc.id} tc={tc} />
                      ))}
                    </div>
                  )}
                  {m.content && (
                    <MarkdownMessage text={m.content} tainted={threadTainted} />
                  )}
                  {citations.length > 0 && (
                    <div className="cht-citations" aria-label={t("Sources")}>
                      <Globe2 size={13} aria-hidden="true" />
                      {citations.map((c) => (
                        <a
                          key={c.url}
                          href={c.url}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="cht-citation-chip"
                          title={c.title}
                        >
                          <span>{c.title}</span>
                          <small>{c.domain}</small>
                        </a>
                      ))}
                    </div>
                  )}
                  {m.errorText && <p className="cht-tool-err">{m.errorText}</p>}
                  {(m.approvals?.length ?? 0) > 0 && (
                    <div className="cht-approvals-list">
                      {m.approvals!.map((ap) => (
                        <ChatApprovalCard
                          key={ap.id}
                          approval={ap}
                          busy={streaming || resolvingApprovalId === ap.id}
                          onDecide={onDecideApproval}
                        />
                      ))}
                    </div>
                  )}
                  {(() => {
                    const showRecalled =
                      m.id === lastAssistantId &&
                      lastRecalled &&
                      lastRecalled.threadId === activeThreadId &&
                      lastRecalled.count > 0;
                    const showHandoff =
                      m.id === lastAssistantId &&
                      lastHandoff &&
                      lastHandoff.threadId === activeThreadId &&
                      !!(lastHandoff.fromModel || lastHandoff.fromProvider);
                    const canRemember =
                      m.role === "assistant" &&
                      m.status !== "streaming" &&
                      m.content.trim() !== "";
                    const totalTokens =
                      (m.inputTokens ?? 0) + (m.outputTokens ?? 0);
                    const showMeta =
                      canRemember ||
                      ((m.content ||
                        m.errorText ||
                        (m.approvals?.length ?? 0) > 0) &&
                        (m.model ||
                          (m.outputTokens ?? 0) > 0 ||
                          !!showRecalled ||
                          !!showHandoff));
                    if (!showMeta) return null;
                    return (
                      <footer className="cht-msg-meta">
                        {m.model && <span>{displayModelName(m.model, t)}</span>}
                        {(m.outputTokens ?? 0) > 0 && (
                          <span>{formatTokenCount(totalTokens, t)}</span>
                        )}
                        {showRecalled && lastRecalled && (
                          <span
                            className="cht-recalled-pill"
                            title={lastRecalled.titles.join(", ")}
                          >
                            {formatRecalledLabel(lastRecalled.count)}
                          </span>
                        )}
                        {showHandoff && lastHandoff && (
                          <span className="cht-handoff-pill">
                            {t("Handoff from {model}").replace(
                              "{model}",
                              displayModelName(
                                lastHandoff.fromModel ||
                                  lastHandoff.fromProvider,
                                t,
                              ),
                            )}
                          </span>
                        )}
                        {canRemember && (
                          <button
                            type="button"
                            className="cht-msg-remember"
                            onClick={() =>
                              onRemember(m.content.trim().slice(0, 280))
                            }
                          >
                            {t("Remember this")}
                          </button>
                        )}
                      </footer>
                    );
                  })()}
                </div>
              )}
            </article>
          );
        })}

        {streaming && (
          <article
            className="cht-message cht-message-assistant cht-message-live"
            role="status"
          >
            <div className="cht-assistant-turn">
              {lastHandoff &&
                lastHandoff.threadId === activeThreadId &&
                (lastHandoff.fromModel || lastHandoff.fromProvider) && (
                  <span className="cht-handoff-pill">
                    {t("Handoff from {model}").replace(
                      "{model}",
                      displayModelName(
                        lastHandoff.fromModel || lastHandoff.fromProvider,
                        t,
                      ),
                    )}
                  </span>
                )}
              {(streamDraft?.recalledMemories ?? 0) > 0 && (
                <span
                  className="cht-recalled-pill"
                  title={(streamDraft?.recalledMemoryTitles ?? []).join(", ")}
                >
                  {formatRecalledLabel(streamDraft!.recalledMemories!)}
                </span>
              )}
              {streamDraft?.reasoning && (
                <details className="cht-thinking" open>
                  <summary>{t("Thinking")}</summary>
                  <pre>{streamDraft.reasoning}</pre>
                </details>
              )}
              {(streamDraft?.toolCalls.length ?? 0) > 0 && (
                <div className="cht-tool-list">
                  {streamDraft!.toolCalls.map((tc) => (
                    <ToolCallRow key={tc.id} tc={tc} />
                  ))}
                </div>
              )}
              {streamDraft?.content ? (
                <MarkdownMessage
                  text={streamDraft.content}
                  tainted={threadTainted}
                />
              ) : (
                !streamDraft?.toolCalls.length && (
                  <span className="cht-typing-pulse" aria-label={t("Working")}>
                    ···
                  </span>
                )
              )}
              {(streamDraft?.approvals.length ?? 0) > 0 && (
                <div className="cht-approvals-list">
                  {streamDraft!.approvals.map((ap) => (
                    <ChatApprovalCard
                      key={ap.id}
                      approval={ap}
                      busy={true}
                      onDecide={onDecideApproval}
                    />
                  ))}
                </div>
              )}
            </div>
          </article>
        )}

        <div ref={scrollEndRef} />
      </div>
    </div>
  );
}
