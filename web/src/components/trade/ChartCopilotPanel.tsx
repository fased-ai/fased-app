import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { useAIConnection } from "../../ai-connection";
import {
  createThreadV2,
  getThreadV2,
  type AgentApproval,
  type AgentV2ImageAttachment,
  type AgentV2Message,
  type AgentV2SecretSubmission,
  type SSEFrame,
} from "../../agents-v2";
import {
  Camera,
  Grid2x2,
  MessageSquare,
  RotateCcw,
  Send,
  Sparkles,
  X,
  Zap,
} from "../../icons";
import { ChatApprovalCard } from "../chat/ChatApprovalCard";
import { MarkdownMessage } from "../chat/ChatMessageList";
import { TRADE_WORKFLOW_SEED_KEY } from "./strategy-workflow-templates";
import {
  formatMarketPrice,
  type Candle,
  type ChartDrawing,
} from "../../market-data";
import type { ScriptSignalMarker } from "../../quantlab-desk";
import { computeRiskRewardPlan } from "./drawing-tools";
import { analyzeChartContext, buildChartCopilotPrompt } from "./chart-copilot";

const QUICK_PROMPTS = [
  {
    id: "structure",
    label: "Structure",
    question: "Assess trend structure, momentum, and invalidation.",
  },
  {
    id: "levels",
    label: "Key levels",
    question: "Which key levels matter most right now?",
  },
  {
    id: "risk",
    label: "Risk plan",
    question: "Outline entry trigger, stop invalidation, and 2R target.",
  },
] as const;

const COPILOT_THREADS_STORAGE_KEY = "fased.trade.copilot.threads.v1";

function loadCopilotThreadMap(): Record<string, string> {
  try {
    const raw = localStorage.getItem(COPILOT_THREADS_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as unknown;
    return parsed && typeof parsed === "object" && !Array.isArray(parsed)
      ? (parsed as Record<string, string>)
      : {};
  } catch {
    return {};
  }
}

function saveCopilotThreadId(threadKey: string, threadId: string) {
  try {
    const map = loadCopilotThreadMap();
    if (threadId) {
      map[threadKey] = threadId;
    } else {
      delete map[threadKey];
    }
    localStorage.setItem(COPILOT_THREADS_STORAGE_KEY, JSON.stringify(map));
  } catch {
    /* ignore storage errors */
  }
}

export function ChartCopilotPanel({
  tileId,
  venue,
  symbol,
  interval,
  candles,
  drawings,
  scriptName,
  scriptSignals,
  replayActive,
  accountEquityUsd = 10000,
  livePositionSummary,
  onClose,
  onPickPrice,
  onPrefillBracketOrder,
  onOpenInChat,
  onOpenWorkflowGrid,
  onCaptureChartImage,
}: {
  tileId: string;
  venue: string;
  symbol: string;
  interval: string;
  candles: readonly Candle[];
  drawings?: readonly ChartDrawing[];
  scriptName?: string;
  scriptSignals?: readonly ScriptSignalMarker[];
  replayActive?: boolean;
  accountEquityUsd?: number;
  livePositionSummary?: string;
  onClose: () => void;
  onPickPrice?: (price: number) => void;
  onPrefillBracketOrder?: (req: {
    side: "buy" | "sell";
    entry: number;
    stop: number;
    target: number;
    quantity: number;
  }) => void;
  onOpenInChat?: (title: string, prompt: string) => void;
  onOpenWorkflowGrid?: () => void;
  onCaptureChartImage?: () => Promise<AgentV2ImageAttachment | null>;
}) {
  const { t } = useUI();
  const core = useCore();
  const { view: aiView } = useAIConnection();
  const [question, setQuestion] = useState("");
  const [messages, setMessages] = useState<AgentV2Message[]>([]);
  const [pendingApprovals, setPendingApprovals] = useState<AgentApproval[]>([]);
  const [threadTainted, setThreadTainted] = useState(false);
  const [resolvingApprovalId, setResolvingApprovalId] = useState("");
  const [attachChart, setAttachChart] = useState(false);
  const [lastChartLabel, setLastChartLabel] = useState("");
  const [reply, setReply] = useState("");
  const [statusError, setStatusError] = useState("");
  const [streaming, setStreaming] = useState(false);
  const threadIdRef = useRef<string>("");
  const abortRef = useRef<AbortController | null>(null);
  const threadKey = `${(venue || "hyperliquid").toLowerCase()}:${(symbol || "BTC").toUpperCase()}`;

  const ctx = useMemo(
    () =>
      analyzeChartContext({
        venue,
        symbol,
        interval,
        candles,
        drawings,
        scriptSignals,
        replayActive,
      }),
    [venue, symbol, interval, candles, drawings, scriptSignals, replayActive],
  );

  const activeConnection = useMemo(() => {
    const listed = (aiView?.connections ?? []).find(
      (c) => !c.disabled && Boolean(c.ref),
    );
    if (listed) return listed;
    if (aiView && !aiView.disabled && aiView.ref) return aiView;
    return null;
  }, [aiView]);

  const refreshThreadDetail = useCallback(
    async (tid: string) => {
      if (core.mode !== "ready" || !tid) return;
      try {
        const detail = await getThreadV2(core, tid);
        if (threadIdRef.current !== tid) return;
        setMessages(detail.messages ?? []);
        setPendingApprovals(detail.pendingApprovals ?? []);
        setThreadTainted(Boolean(detail.thread?.taintedAt));
      } catch {
        if (threadIdRef.current === tid) {
          saveCopilotThreadId(threadKey, "");
          threadIdRef.current = "";
          setMessages([]);
          setPendingApprovals([]);
          setThreadTainted(false);
        }
      }
    },
    [core, threadKey],
  );

  useEffect(() => {
    abortRef.current?.abort();
    abortRef.current = null;
    setReply("");
    setStatusError("");
    setStreaming(false);
    const saved = loadCopilotThreadMap()[threadKey] || "";
    threadIdRef.current = saved;
    if (saved && core.mode === "ready") {
      void refreshThreadDetail(saved);
    } else {
      setMessages([]);
      setPendingApprovals([]);
    }
  }, [core.mode, refreshThreadDetail, threadKey]);

  useEffect(() => {
    return () => {
      abortRef.current?.abort();
      abortRef.current = null;
    };
  }, []);

  function handleNewChat() {
    abortRef.current?.abort();
    abortRef.current = null;
    saveCopilotThreadId(threadKey, "");
    threadIdRef.current = "";
    setMessages([]);
    setPendingApprovals([]);
    setThreadTainted(false);
    setReply("");
    setStatusError("");
    setStreaming(false);
  }

  async function runCopilotAsk(rawPrompt?: string) {
    if (streaming) return;
    setStatusError("");
    if (core.mode !== "ready" || !activeConnection?.ref) {
      setStatusError(t("Connect AI provider in Settings"));
      return;
    }
    const q = (rawPrompt ?? question).trim();
    const prompt = buildChartCopilotPrompt(ctx, q || undefined, {
      scriptName,
      livePositionSummary,
    });
    let images: AgentV2ImageAttachment[] | undefined;
    if (attachChart && onCaptureChartImage) {
      try {
        const shot = await onCaptureChartImage();
        if (shot) {
          images = [shot];
          setLastChartLabel(shot.label || `${symbol} ${interval}`);
        }
      } catch {
        /* fallback to text-only if canvas screenshot unavailable */
      }
    }
    const ctrl = new AbortController();
    abortRef.current = ctrl;
    setStreaming(true);
    setReply("");

    try {
      let tid = threadIdRef.current;
      if (!tid) {
        const created = await createThreadV2(core, {
          profileId: "trading-analyst",
          title: `${symbol} ${interval} Copilot`,
          connectionRef: activeConnection.ref,
        });
        tid = created.thread.id;
        threadIdRef.current = tid;
        saveCopilotThreadId(threadKey, tid);
      }
      await core.stream(
        `agents/v2/threads/${encodeURIComponent(tid)}/messages`,
        {
          content: prompt,
          connectionRef: activeConnection.ref,
          toolsEnabled: true,
          ...(images ? { images } : {}),
        },
        {
          signal: ctrl.signal,
          onEvent: (frame: SSEFrame) => {
            try {
              const ev = JSON.parse(frame.data) as {
                type?: string;
                delta?: string;
                error?: string;
                approval?: AgentApproval;
              };
              const kind = ev.type || frame.event;
              if (kind === "error" && ev.error) {
                setStatusError(ev.error);
              } else if (kind === "text_delta" && ev.delta) {
                setReply((prev) => prev + ev.delta);
              } else if (kind === "approval_required" && ev.approval) {
                const nextAp = ev.approval;
                setPendingApprovals((prev) =>
                  prev.some((a) => a.id === nextAp.id)
                    ? prev
                    : [...prev, nextAp],
                );
              }
            } catch {
              /* ignore malformed keepalive */
            }
          },
        },
      );
      if (!rawPrompt && q) setQuestion("");
      if (tid) {
        await refreshThreadDetail(tid);
        setReply("");
      }
    } catch (err) {
      if (!ctrl.signal.aborted) {
        setStatusError(
          err instanceof Error ? err.message : t("AI Copilot unavailable"),
        );
      }
    } finally {
      if (abortRef.current === ctrl) {
        abortRef.current = null;
      }
      setStreaming(false);
    }
  }

  async function handleDecideApproval(
    approvalId: string,
    decision: "approve" | "reject",
    note: string,
    secret?: AgentV2SecretSubmission,
  ): Promise<boolean> {
    if (core.mode !== "ready" || !threadIdRef.current) return false;
    setResolvingApprovalId(approvalId);
    setStatusError("");
    const ctrl = new AbortController();
    abortRef.current = ctrl;
    setStreaming(true);
    setReply("");
    try {
      await core.stream(
        `agents/v2/approvals/${encodeURIComponent(approvalId)}`,
        {
          decision,
          ...(note.trim() ? { note: note.trim() } : {}),
          ...(secret ? { secret } : {}),
          resume: true,
        },
        {
          signal: ctrl.signal,
          onEvent: (frame: SSEFrame) => {
            try {
              const ev = JSON.parse(frame.data) as {
                type?: string;
                delta?: string;
                error?: string;
              };
              const kind = ev.type || frame.event;
              if (kind === "error" && ev.error) setStatusError(ev.error);
              else if (kind === "text_delta" && ev.delta)
                setReply((prev) => prev + ev.delta);
            } catch {
              /* ignore */
            }
          },
        },
      );
      await refreshThreadDetail(threadIdRef.current);
      setReply("");
      return true;
    } catch (err) {
      if (!ctrl.signal.aborted) {
        setStatusError(
          err instanceof Error ? err.message : t("AI Copilot unavailable"),
        );
      }
      return false;
    } finally {
      if (abortRef.current === ctrl) {
        abortRef.current = null;
      }
      setResolvingApprovalId("");
      setStreaming(false);
    }
  }

  function applySuggestedBracket() {
    if (!ctx.suggestedPlan || !onPrefillBracketOrder) return;
    const plan = computeRiskRewardPlan({
      side: ctx.suggestedPlan.side,
      entry: ctx.suggestedPlan.entry,
      stop: ctx.suggestedPlan.stop,
      target: ctx.suggestedPlan.target,
      equityUsd: accountEquityUsd,
      riskPct: 1,
    });
    onPrefillBracketOrder({
      side: ctx.suggestedPlan.side,
      entry: ctx.suggestedPlan.entry,
      stop: ctx.suggestedPlan.stop,
      target: ctx.suggestedPlan.target,
      quantity: plan.quantity,
    });
  }

  function handleAutomateTask() {
    try {
      const planDesc = ctx.suggestedPlan
        ? `${ctx.suggestedPlan.side.toUpperCase()} entry ${formatMarketPrice(ctx.suggestedPlan.entry)} SL ${formatMarketPrice(ctx.suggestedPlan.stop)} TP ${formatMarketPrice(ctx.suggestedPlan.target)}`
        : `${symbol} (${interval}) trend setup on ${venue}`;
      sessionStorage.setItem(
        "fased.task.draft.v1",
        JSON.stringify({
          name: `${symbol} ${interval} Agent`.slice(0, 48),
          goalDomain: "trading",
          goalObjective: `Monitor ${symbol} on ${venue} (${interval}): ${planDesc}`,
          scheduleKind: "interval",
          intervalSec: 300,
          venue,
          symbol,
        }),
      );
      window.location.hash = "#tasks";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    } catch {
      /* ignore storage errors */
    }
  }

  function handleOpenGridWorkflow() {
    const lastPrice = candles[candles.length - 1]?.close ?? 0;
    const lowerPrice =
      lastPrice > 0 ? Number((lastPrice * 0.96).toPrecision(6)) : 0;
    const upperPrice =
      lastPrice > 0 ? Number((lastPrice * 1.04).toPrecision(6)) : 0;
    try {
      sessionStorage.setItem(
        TRADE_WORKFLOW_SEED_KEY,
        JSON.stringify({
          templateId: "wf-grid-mm",
          venue,
          symbol,
          interval,
          lowerPrice,
          upperPrice,
        }),
      );
    } catch {
      /* ignore */
    }
    if (onOpenWorkflowGrid) {
      onOpenWorkflowGrid();
    } else {
      window.location.hash = "#strategies";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    }
  }

  const biasLabel =
    ctx.bias === "bullish"
      ? t("Bullish")
      : ctx.bias === "bearish"
        ? t("Bearish")
        : t("Neutral");
  const biasClass =
    ctx.bias === "bullish"
      ? "wt-pos"
      : ctx.bias === "bearish"
        ? "wt-neg"
        : "subtle";

  return (
    <aside
      className="trd-copilot-panel"
      data-testid={`chart-copilot-panel-${tileId}`}
      aria-label={t("AI Copilot")}
    >
      <div className="trd-copilot-head">
        <div className="trd-copilot-title">
          <Sparkles size={13} aria-hidden="true" />
          <strong>{t("AI Copilot")}</strong>
          <span
            className="trade-source-pill mono"
            data-testid={`chart-copilot-tools-${tileId}`}
          >
            {t("80 tools")}
          </span>
          <span className="subtle mono">{`${symbol} · ${interval}`}</span>
        </div>
        <div className="trd-copilot-head-right">
          <span className={`trd-copilot-bias ${biasClass}`}>{biasLabel}</span>
          <button
            type="button"
            className="icon-button"
            data-testid={`chart-copilot-new-${tileId}`}
            aria-label={t("New chat")}
            title={t("New chat")}
            onClick={handleNewChat}
          >
            <RotateCcw size={12} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="icon-button"
            aria-label={t("Close")}
            title={t("Close")}
            onClick={onClose}
          >
            <X size={13} aria-hidden="true" />
          </button>
        </div>
      </div>

      <div className="trd-copilot-kpis mono">
        <div>
          <span className="subtle">RSI 14</span>
          <strong>{ctx.rsi14.toFixed(1)}</strong>
        </div>
        <div>
          <span className="subtle">ATR</span>
          <strong>{formatMarketPrice(ctx.atr14)}</strong>
        </div>
        <div>
          <span className="subtle">POC</span>
          <strong>{ctx.vp ? formatMarketPrice(ctx.vp.poc) : "—"}</strong>
        </div>
      </div>

      {ctx.levels.length > 0 && (
        <div className="trd-copilot-levels">
          {ctx.levels.map((lv) => (
            <button
              key={`${lv.label}-${lv.price}`}
              type="button"
              className="trade-mini-btn mono"
              onClick={() => onPickPrice?.(lv.price)}
            >
              <span>{lv.label}</span>
              <span>{formatMarketPrice(lv.price)}</span>
            </button>
          ))}
        </div>
      )}

      {ctx.suggestedPlan && (
        <div className="trd-copilot-plan">
          <div className="trd-copilot-plan-meta mono">
            <strong
              className={ctx.suggestedPlan.side === "buy" ? "wt-pos" : "wt-neg"}
            >
              {ctx.suggestedPlan.side === "buy" ? t("Long") : t("Short")}
            </strong>
            <span>{`SL ${formatMarketPrice(ctx.suggestedPlan.stop)}`}</span>
            <span>{`TP ${formatMarketPrice(ctx.suggestedPlan.target)}`}</span>
            <span className="subtle">{`${ctx.suggestedPlan.rrRatio.toFixed(1)}R`}</span>
          </div>
          {onPrefillBracketOrder && (
            <button
              type="button"
              className="trade-mini-btn"
              data-testid={`chart-copilot-apply-${tileId}`}
              onClick={applySuggestedBracket}
            >
              {t("Size to ticket")}
            </button>
          )}
        </div>
      )}

      <div className="trd-copilot-chips">
        {QUICK_PROMPTS.map((qp) => (
          <button
            key={qp.id}
            type="button"
            className="trade-mini-btn"
            disabled={streaming}
            onClick={() => void runCopilotAsk(qp.question)}
          >
            {t(qp.label)}
          </button>
        ))}
        {onOpenInChat && (
          <button
            type="button"
            className="trade-mini-btn"
            onClick={() =>
              onOpenInChat(
                `${symbol} ${interval} Copilot`,
                buildChartCopilotPrompt(ctx, question || undefined, {
                  scriptName,
                  livePositionSummary,
                }),
              )
            }
          >
            <MessageSquare size={11} aria-hidden="true" />
            <span>{t("Open in Chat")}</span>
          </button>
        )}
        <button
          type="button"
          className="trade-mini-btn"
          data-testid={`chart-copilot-automate-${tileId}`}
          onClick={handleAutomateTask}
        >
          <Zap size={11} aria-hidden="true" />
          <span>{t("Automate task")}</span>
        </button>
        <button
          type="button"
          className="trade-mini-btn"
          data-testid={`chart-copilot-grid-${tileId}`}
          onClick={handleOpenGridWorkflow}
        >
          <Grid2x2 size={11} aria-hidden="true" />
          <span>{t("Grid workflow")}</span>
        </button>
      </div>

      <form
        className="trd-copilot-ask"
        onSubmit={(e) => {
          e.preventDefault();
          void runCopilotAsk();
        }}
      >
        {onCaptureChartImage && (
          <button
            type="button"
            className={`icon-button${attachChart ? " is-active" : ""}`}
            data-testid={`chart-copilot-vision-${tileId}`}
            aria-label={t("Attach chart")}
            aria-pressed={attachChart}
            title={t("Attach chart")}
            onClick={() => setAttachChart((v) => !v)}
          >
            <Camera size={13} aria-hidden="true" />
          </button>
        )}
        <input
          type="text"
          aria-label={t("AI Copilot")}
          placeholder={t("Ask copilot")}
          value={question}
          onChange={(e) => setQuestion(e.target.value)}
        />
        <button
          type="submit"
          className="icon-button"
          data-testid={`chart-copilot-ask-${tileId}`}
          aria-label={t("Send")}
          disabled={streaming}
        >
          <Send size={13} aria-hidden="true" />
        </button>
      </form>

      {(attachChart || lastChartLabel) && (
        <div className="trd-copilot-vision-bar">
          <span className="subtle mono">
            {attachChart
              ? `${t("Attach chart")}: ${symbol} ${interval}`
              : `${t("Chart attached")}: ${lastChartLabel}`}
          </span>
        </div>
      )}

      {statusError && (
        <div className="trd-copilot-error" role="status">
          {statusError}
        </div>
      )}

      {pendingApprovals.length > 0 && (
        <div className="trd-copilot-approvals">
          {pendingApprovals.map((ap) => (
            <ChatApprovalCard
              key={ap.id}
              approval={ap}
              busy={resolvingApprovalId === ap.id}
              onDecide={handleDecideApproval}
            />
          ))}
        </div>
      )}

      {(messages.length > 0 || reply || streaming) && (
        <div className="trd-copilot-thread">
          {messages
            .filter(
              (m) =>
                (m.role === "user" || m.role === "assistant") &&
                m.content.trim().length > 0,
            )
            .slice(-6)
            .map((m) => (
              <div
                key={m.id}
                className={`trd-copilot-msg trd-copilot-msg-${m.role}`}
              >
                {m.role === "user" ? (
                  <span className="mono">
                    {m.content.length > 140
                      ? `${m.content.slice(0, 140)}…`
                      : m.content}
                  </span>
                ) : (
                  <MarkdownMessage text={m.content} tainted={threadTainted} />
                )}
              </div>
            ))}
          {(reply || streaming) && (
            <div className="trd-copilot-reply">
              {reply ? (
                <MarkdownMessage text={reply} tainted={threadTainted} />
              ) : (
                t("Thinking")
              )}
            </div>
          )}
        </div>
      )}
    </aside>
  );
}
