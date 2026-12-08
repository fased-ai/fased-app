import { useEffect, useMemo, useRef, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { useAIConnection } from "../../ai-connection";
import { createThreadV2, type SSEFrame } from "../../agents-v2";
import { Grid2x2, MessageSquare, Send, Sparkles, X, Zap } from "../../icons";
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
}) {
  const { t } = useUI();
  const core = useCore();
  const { view: aiView } = useAIConnection();
  const [question, setQuestion] = useState("");
  const [reply, setReply] = useState("");
  const [statusError, setStatusError] = useState("");
  const [streaming, setStreaming] = useState(false);
  const threadIdRef = useRef<string>("");
  const abortRef = useRef<AbortController | null>(null);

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

  useEffect(() => {
    abortRef.current?.abort();
    abortRef.current = null;
    threadIdRef.current = "";
    setReply("");
    setStatusError("");
    setStreaming(false);
  }, [venue, symbol, interval]);

  useEffect(() => {
    return () => {
      abortRef.current?.abort();
      abortRef.current = null;
    };
  }, []);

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
      }
      await core.stream(
        `agents/v2/threads/${encodeURIComponent(tid)}/messages`,
        {
          content: prompt,
          connectionRef: activeConnection.ref,
          toolsEnabled: true,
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
              if (kind === "error" && ev.error) {
                setStatusError(ev.error);
              } else if (kind === "text_delta" && ev.delta) {
                setReply((prev) => prev + ev.delta);
              }
            } catch {
              /* ignore malformed keepalive */
            }
          },
        },
      );
      if (!rawPrompt && q) setQuestion("");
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
      window.location.hash = "#trade/strategies";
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
            {t("73 tools")}
          </span>
          <span className="subtle mono">{`${symbol} · ${interval}`}</span>
        </div>
        <div className="trd-copilot-head-right">
          <span className={`trd-copilot-bias ${biasClass}`}>{biasLabel}</span>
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

      {statusError && (
        <div className="trd-copilot-error" role="status">
          {statusError}
        </div>
      )}
      {(reply || streaming) && (
        <div className="trd-copilot-reply">
          {reply ? <MarkdownMessage text={reply} /> : t("Thinking")}
        </div>
      )}
    </aside>
  );
}
