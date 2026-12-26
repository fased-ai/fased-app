import { SchedulePrompt } from "../chat/SchedulePrompt";
import { Dialog } from "../shared";
import { RouteFields } from "../../pages/AIRoles";
import { conversationScope, type Pin } from "../../ai-routes";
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
  ArrowUp,
  Camera,
  ExternalLink,
  MessageSquare,
  PanelRightOpen,
  RotateCcw,
  Sparkles,
  X,
} from "../../icons";
import { ChatApprovalCard } from "../chat/ChatApprovalCard";
import { MarkdownMessage } from "../chat/ChatMessageList";
import type {
  Candle,
  ChartDrawing,
  ChartTaskOverlay,
  CompositePoint,
  EconomicCalendarEvent,
  EstimatedLiqMapSnapshot,
} from "../../market-data";
import type { ChartEventPin } from "../../news";
import type { ScriptPlotSeries, ScriptSignalMarker } from "../../quantlab-desk";
import type { ChartAiRangeSelection } from "./chart-drawings-primitive";
import type { VolumeProfileMode } from "./volume-profile";
import {
  buildRangeChartContext,
  type ChartCopilotPendingQuery,
  type ChartCopilotTelemetryPacket,
} from "./chart-copilot";

const COPILOT_THREADS_STORAGE_KEY = "fased.trade.copilot.threads.v1";

const EMPTY_STARTERS = [
  {
    id: "explain-move",
    label: "Explain this price move",
  },
  {
    id: "analyze-technicals",
    label: "Analyze technicals in this area",
  },
] as const;

function loadCopilotThreadMap(): Record<string, string> {
  try {
    const raw = sessionStorage.getItem(COPILOT_THREADS_STORAGE_KEY);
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
    sessionStorage.setItem(COPILOT_THREADS_STORAGE_KEY, JSON.stringify(map));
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
  aiRange = null,
  markPrice,
  drawings,
  scriptName,
  activeIndicatorNames,
  scriptTimes,
  scriptPlots,
  scriptSignals,
  eventPins,
  calendarEvents,
  volumeProfileMode,
  showSmcStructure,
  showFvgZones,
  showSessionSweeps,
  showHeatmap,
  showTPO,
  showOnCandleFootprint,
  showOiFundingPane,
  showCompositePane,
  compositeHistory,
  estimatedLiqMap,
  replayActive,
  livePositionSummary,
  openOrdersSummary,
  taskOverlays,
  floating = false,
  pendingQuery = null,
  activeContext = null,
  onClearRange,
  onToggleRangeSelect,
  onDockToTrade,
  onClose,
  onOpenInChat,
  onCaptureChartImage,
}: {
  tileId: string;
  venue: string;
  symbol: string;
  interval: string;
  candles: readonly Candle[];
  aiRange?: ChartAiRangeSelection | null;
  markPrice?: number;
  drawings?: readonly ChartDrawing[];
  scriptName?: string;
  activeIndicatorNames?: readonly string[];
  scriptTimes?: readonly number[];
  scriptPlots?: readonly ScriptPlotSeries[];
  scriptSignals?: readonly ScriptSignalMarker[];
  eventPins?: readonly ChartEventPin[];
  calendarEvents?: readonly EconomicCalendarEvent[];
  volumeProfileMode?: VolumeProfileMode;
  showSmcStructure?: boolean;
  showFvgZones?: boolean;
  showSessionSweeps?: boolean;
  showHeatmap?: boolean;
  showTPO?: boolean;
  showOnCandleFootprint?: boolean;
  showOiFundingPane?: boolean;
  showCompositePane?: boolean;
  compositeHistory?: readonly CompositePoint[];
  estimatedLiqMap?: EstimatedLiqMapSnapshot | null;
  replayActive?: boolean;
  accountEquityUsd?: number;
  livePositionSummary?: string;
  openOrdersSummary?: string;
  taskOverlays?: readonly ChartTaskOverlay[];
  floating?: boolean;
  pendingQuery?: ChartCopilotPendingQuery | null;
  activeContext?: ChartCopilotTelemetryPacket | null;
  onClearRange?: () => void;
  onToggleRangeSelect?: () => void;
  onDockToTrade?: () => void;
  onClose?: () => void;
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
  const [preview, setPreview] = useState(false);
  const [question, setQuestion] = useState("");
  const [messages, setMessages] = useState<AgentV2Message[]>([]);
  const [pendingApprovals, setPendingApprovals] = useState<AgentApproval[]>([]);
  const [threadTainted, setThreadTainted] = useState(false);
  const [resolvingApprovalId, setResolvingApprovalId] = useState("");
  const [attachChart, setAttachChart] = useState(false);
  const [lastChartLabel, setLastChartLabel] = useState("");
  const [reply, setReply] = useState("");
  const [optimisticQuestion, setOptimisticQuestion] = useState("");
  const [statusError, setStatusError] = useState("");
  const [streaming, setStreaming] = useState(false);
  const [restoring, setRestoring] = useState(false);
  const threadIdRef = useRef<string>("");
  const abortRef = useRef<AbortController | null>(null);
  const lastHandledQueryIdRef = useRef<string>("");
  const threadScrollRef = useRef<HTMLDivElement>(null);
  const [route, selectRoute] = useState<Pin>();
  const chat = aiView?.roles?.chat;
  const pin =
    route ??
    (chat && "model" in chat ? chat : { connectionRef: "", model: "" });
  const [selection, select] = useState("");
  const scope = JSON.stringify([
    core.instanceId,
    venue,
    symbol,
    interval,
    aiRange,
  ]);
  const threadKey = conversationScope(
    core.instanceId,
    JSON.stringify([tileId, venue, symbol, interval]),
    pin,
  );
  useEffect(() => {
    select("");
    setAttachChart(false);
    setLastChartLabel("");
    setQuestion("");
    abortRef.current?.abort();
  }, [scope]);
  const derivedTelemetry = useMemo<ChartCopilotTelemetryPacket>(
    () =>
      activeContext ??
      buildRangeChartContext({
        venue,
        symbol,
        interval,
        candles,
        aiRange,
        replayActive,
        markPrice,
        scriptName,
        activeIndicatorNames,
        scriptTimes,
        scriptPlots,
        scriptSignals,
        drawings,
        eventPins,
        calendarEvents,
        volumeProfileMode,
        showSmcStructure,
        showFvgZones,
        showSessionSweeps,
        showHeatmap,
        showTPO,
        showOnCandleFootprint,
        showOiFundingPane,
        showCompositePane,
        compositeHistory,
        estimatedLiqMap,
        livePositionSummary,
        openOrdersSummary,
        taskOverlays,
      }),
    [
      activeContext,
      venue,
      symbol,
      interval,
      candles,
      aiRange,
      replayActive,
      markPrice,
      scriptName,
      activeIndicatorNames,
      scriptTimes,
      scriptPlots,
      scriptSignals,
      drawings,
      eventPins,
      calendarEvents,
      volumeProfileMode,
      showSmcStructure,
      showFvgZones,
      showSessionSweeps,
      showHeatmap,
      showTPO,
      showOnCandleFootprint,
      showOiFundingPane,
      showCompositePane,
      compositeHistory,
      estimatedLiqMap,
      livePositionSummary,
      openOrdersSummary,
      taskOverlays,
    ],
  );

  const activeConnection = aiView?.connections?.find(
    (c) =>
      !c.disabled &&
      !c.locked &&
      !c.planPaused &&
      c.ref === pin.connectionRef &&
      c.catalog?.models.some(
        (m) =>
          m.connectionRef === pin.connectionRef &&
          !m.disabled &&
          m.id === pin.model &&
          m.selectable &&
          m.availability === "available",
      ),
  );
  const refreshThreadDetail = useCallback(
    async (tid: string) => {
      if (core.mode !== "ready" || !tid) return;
      try {
        const detail = await getThreadV2(core, tid);
        if (threadIdRef.current !== tid) return;
        if (
          detail.thread.id !== tid ||
          detail.thread.profileId !== "trading-analyst" ||
          detail.thread.connectionRef !== pin.connectionRef ||
          detail.thread.model !== pin.model
        )
          throw Error("Review the selected model");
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
    [core, threadKey, pin.connectionRef, pin.model],
  );

  useEffect(() => {
    abortRef.current?.abort();
    abortRef.current = null;
    select("");
    setPreview(false);
    setAttachChart(false);
    setLastChartLabel("");
    setMessages([]);
    setPendingApprovals([]);
    setThreadTainted(false);
    setReply("");
    setOptimisticQuestion("");
    setStatusError("");
    setStreaming(false);
    const saved = loadCopilotThreadMap()[threadKey] || "";
    threadIdRef.current = saved;
    let current = true;
    setRestoring(!!saved && core.mode === "ready");
    if (saved && core.mode === "ready") {
      void refreshThreadDetail(saved).finally(() => {
        if (current) setRestoring(false);
      });
    }
    return () => {
      current = false;
    };
  }, [core.mode, refreshThreadDetail, threadKey]);

  useEffect(() => {
    return () => {
      abortRef.current?.abort();
      abortRef.current = null;
    };
  }, []);

  useEffect(() => {
    const el = threadScrollRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [messages.length, reply, optimisticQuestion]);

  function handleNewChat() {
    setRestoring(false);
    setPreview(false);
    select("");
    setAttachChart(false);
    setQuestion("");
    setLastChartLabel("");
    abortRef.current?.abort();
    abortRef.current = null;
    saveCopilotThreadId(threadKey, "");
    threadIdRef.current = "";
    setMessages([]);
    setPendingApprovals([]);
    setThreadTainted(false);
    setReply("");
    setOptimisticQuestion("");
    setStatusError("");
    setStreaming(false);
  }

  function handleConnectProvider() {
    window.location.hash = "#data/ai";
    window.dispatchEvent(new HashChangeEvent("hashchange"));
  }

  const runCopilotAsk = useCallback(async () => {
    if (streaming || restoring) return;
    setStatusError("");
    const q = question.trim();
    if (!q) return;
    if (core.mode !== "ready" || !activeConnection?.ref) {
      setStatusError(t("Connect an AI provider in Data & APIs first"));
      return;
    }

    const ctrl = new AbortController();
    abortRef.current = ctrl;
    setStreaming(true);
    let images: AgentV2ImageAttachment[] | undefined;
    if (attachChart && onCaptureChartImage) {
      try {
        const shot = await onCaptureChartImage();
        if (ctrl.signal.aborted) return;
        if (shot) {
          images = [shot];
          setLastChartLabel(shot.label || `${symbol} ${interval}`);
        }
      } catch {
        /* fallback to text-only */
      }
    }

    if (ctrl.signal.aborted) return;
    setOptimisticQuestion(q);
    setReply("");
    setQuestion("");
    select("");
    setAttachChart(false);

    try {
      let tid = threadIdRef.current;
      if (!tid) {
        const created = await createThreadV2(core, {
          profileId: "trading-analyst",
          title: `${symbol} ${interval} Copilot`,
          model: pin.model,
          connectionRef: activeConnection.ref,
        });
        if (ctrl.signal.aborted) return;
        tid = created.thread.id;
        threadIdRef.current = tid;
        saveCopilotThreadId(threadKey, tid);
      }
      await core.stream(
        `agents/v2/threads/${encodeURIComponent(tid)}/messages`,
        {
          content: q,
          hiddenContext: selection,
          model: pin.model,
          connectionRef: activeConnection.ref,
          toolsEnabled: false,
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
              /* ignore keepalive */
            }
          },
        },
      );
      if (tid) {
        await refreshThreadDetail(tid);
        setReply("");
        setOptimisticQuestion("");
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
        setStreaming(false);
      }
    }
  }, [
    streaming,
    restoring,
    question,
    core,
    activeConnection,
    selection,
    pin.model,
    attachChart,
    onCaptureChartImage,
    symbol,
    interval,
    threadKey,
    refreshThreadDetail,
    t,
  ]);

  // Incoming range requests are editable drafts, never automatic sends.
  useEffect(() => {
    if (!pendingQuery?.id || lastHandledQueryIdRef.current === pendingQuery.id)
      return;
    lastHandledQueryIdRef.current = pendingQuery.id;
    setQuestion(pendingQuery.question);
    select(pendingQuery.telemetry?.chartOnly ?? "");
    setAttachChart(false);
  }, [pendingQuery]);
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
          resume: false,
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

  const visibleMessages = useMemo(
    () =>
      messages.filter(
        (m) =>
          (m.role === "user" || m.role === "assistant") &&
          m.content.trim().length > 0,
      ),
    [messages],
  );

  return (
    <aside
      className={`trd-copilot-panel${floating ? " is-floating" : ""}`}
      data-testid={`chart-copilot-panel-${tileId}`}
      aria-label={t("AI Copilot")}
    >
      <div className="trd-copilot-head">
        <div className="trd-copilot-title">
          <Sparkles size={13} aria-hidden="true" />
          <strong>{t("AI Copilot")}</strong>
          <span className="subtle mono">{`${symbol} · ${interval}`}</span>
        </div>
        <div className="trd-copilot-head-right">
          {floating && onDockToTrade && (
            <button
              type="button"
              className="trade-mini-btn"
              data-testid={`chart-copilot-dock-${tileId}`}
              title={t("Dock beside Trade")}
              onClick={onDockToTrade}
            >
              <PanelRightOpen size={12} aria-hidden="true" />
              <span>{t("Dock")}</span>
            </button>
          )}
          {onOpenInChat && (
            <button
              type="button"
              className="icon-button"
              data-testid={`chart-copilot-open-chat-${tileId}`}
              aria-label={t("Open in Chat")}
              title={t("Open in Chat")}
              onClick={() =>
                onOpenInChat(
                  `${symbol} ${interval} Copilot`,
                  [question.trim() || t("Explain this price move"), selection]
                    .filter(Boolean)
                    .join("\n\n"),
                )
              }
            >
              <MessageSquare size={12} aria-hidden="true" />
            </button>
          )}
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
          {floating && onClose && (
            <button
              type="button"
              className="icon-button"
              data-testid={`chart-copilot-close-${tileId}`}
              aria-label={t("Close")}
              title={t("Close")}
              onClick={onClose}
            >
              <X size={13} aria-hidden="true" />
            </button>
          )}
        </div>
      </div>

      <div
        className={`trd-copilot-context-chip${derivedTelemetry.hasRange ? " is-range" : ""}`}
        data-testid={`chart-copilot-context-${tileId}`}
      >
        <label>
          <input
            type="checkbox"
            checked={!!selection}
            disabled={!derivedTelemetry.chartOnly || streaming}
            onChange={(e) =>
              select(e.target.checked ? (derivedTelemetry.chartOnly ?? "") : "")
            }
          />
          {t("Include bars")} · {derivedTelemetry.badgeLabel}
        </label>
        {derivedTelemetry.hasRange && onClearRange ? (
          <button
            type="button"
            className="trd-copilot-chip-action"
            aria-label={t("Clear range")}
            title={t("Clear range")}
            onClick={() => {
              select("");
              onClearRange();
            }}
          >
            <X size={11} aria-hidden="true" />
          </button>
        ) : (
          onToggleRangeSelect && (
            <button
              type="button"
              className="trd-copilot-chip-action"
              onClick={onToggleRangeSelect}
            >
              {t("Select range")}
            </button>
          )
        )}
      </div>

      <div className="trd-copilot-body" ref={threadScrollRef}>
        {!aiView?.connections?.length ? (
          <div
            className="trd-copilot-connect"
            data-testid={`chart-copilot-connect-${tileId}`}
          >
            <Sparkles size={18} aria-hidden="true" />
            <strong>{t("Connect an AI provider")}</strong>
            <p className="subtle">{t("Choose reply model")}</p>
            <button
              type="button"
              className="trd-copilot-connect-btn"
              onClick={handleConnectProvider}
            >
              <span>{t("Connect AI Provider")}</span>
              <ExternalLink size={12} aria-hidden="true" />
            </button>
          </div>
        ) : visibleMessages.length === 0 &&
          !optimisticQuestion &&
          !streaming ? (
          <div className="trd-copilot-empty">
            <p className="subtle">
              {derivedTelemetry.hasRange
                ? t("Ask anything about the highlighted chart range:")
                : t("Select range")}
            </p>
            <div className="trd-copilot-starters">
              {EMPTY_STARTERS.map((st) => (
                <button
                  key={st.id}
                  type="button"
                  className="trd-copilot-starter-btn"
                  disabled={streaming}
                  onClick={() => setQuestion(t(st.label))}
                >
                  <Sparkles size={11} aria-hidden="true" />
                  <span>{t(st.label)}</span>
                </button>
              ))}
            </div>
          </div>
        ) : (
          <div className="trd-copilot-thread">
            {visibleMessages.map((m) => (
              <div
                key={m.id}
                className={`trd-copilot-msg trd-copilot-msg-${m.role}`}
              >
                {m.role === "user" ? (
                  <span>{m.content}</span>
                ) : (
                  <MarkdownMessage text={m.content} tainted={threadTainted} />
                )}
              </div>
            ))}
            {optimisticQuestion && (
              <div className="trd-copilot-msg trd-copilot-msg-user">
                <span>{optimisticQuestion}</span>
              </div>
            )}
            {(reply || streaming) && (
              <div className="trd-copilot-reply">
                {reply ? (
                  <MarkdownMessage text={reply} tainted={threadTainted} />
                ) : (
                  <span className="subtle">{t("Thinking")}</span>
                )}
              </div>
            )}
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

        {statusError && (
          <div className="trd-copilot-error" role="status">
            {statusError}
          </div>
        )}
      </div>

      <div style={{ maxHeight: "35%", overflow: "auto", padding: "4px 10px" }}>
        <RouteFields
          context={{
            message: question,
            bars: selection,
            chart: attachChart,
            historyCount: messages.length,
            toolsEnabled: false,
          }}
          pin={pin}
          onPick={selectRoute}
          empty={t("Choose account")}
        />
        {selection && (
          <>
            <button type="button" onClick={() => setPreview(true)}>
              {t("Preview selected chart data")}
            </button>
            {preview && (
              <Dialog
                title={t("Preview selected chart data")}
                onClose={() => setPreview(false)}
              >
                <pre className="dialog-body" style={{ whiteSpace: "pre-wrap" }}>
                  {selection}
                </pre>
              </Dialog>
            )}
          </>
        )}
        <button
          type="button"
          disabled={streaming}
          onClick={() => {
            select(derivedTelemetry.chartOnly ?? "");
            setQuestion((q) =>
              [
                q,
                t(
                  "Challenge my trade. Cite opposing evidence from the selected bars, identify a price or condition that invalidates the thesis, and flag missing evidence. Do not place orders.",
                ),
              ]
                .filter(Boolean)
                .join("\n"),
            );
          }}
        >
          {t("Challenge my trade")}
        </button>
        <SchedulePrompt key={threadKey} value={question} />
      </div>
      {(attachChart || lastChartLabel) && (
        <div className="trd-copilot-vision-bar">
          <span className="subtle mono">
            {attachChart
              ? `${t("Attach chart")}: ${symbol} ${interval}`
              : `${t("Chart attached")}: ${lastChartLabel}`}
          </span>
        </div>
      )}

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
          placeholder={t("Ask about this range...")}
          value={question}
          onChange={(e) => setQuestion(e.target.value)}
        />
        <button
          type="submit"
          className="icon-button trd-copilot-send"
          data-testid={`chart-copilot-ask-${tileId}`}
          aria-label={t("Send")}
          disabled={
            streaming || restoring || !activeConnection || !question.trim()
          }
        >
          <ArrowUp size={13} aria-hidden="true" />
        </button>
      </form>
    </aside>
  );
}
