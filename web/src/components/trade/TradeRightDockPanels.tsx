import { Suspense, useEffect, useMemo, useRef, useState } from "react";
import { lazyWithRetry } from "../../lib/chunk-recovery";
import { useCore } from "../../core";
import { useLivePrice } from "../../live-price-store";
import { useUI } from "../../ui-preferences";
import {
  Activity,
  Bell,
  Database,
  Eye,
  EyeOff,
  LockKeyhole,
  Newspaper,
  Pause,
  Play,
  Plus,
  RefreshCw,
  Settings,
  SlidersHorizontal,
  Square,
  Trash2,
  X,
  Zap,
} from "../../icons";
import {
  deleteDrawing,
  formatCompactMarketCap,
  formatCompactVolume,
  formatHyperliquidDisplayPair,
  formatHyperliquidFunding8h,
  formatMarketPrice,
  isReferenceOnlyVenue,
  PERP_ONLY_CHART_OVERLAYS,
  saveDrawing,
  SOL_NATIVE_MINT,
  venueDisplayName,
  type ChartDrawing,
  type ChartIndicatorEntry,
  type ChartTileConfig,
  type ChartTileOverlays,
  type Instrument,
  type TradeLayoutMode,
  type TradeLinkGroup,
  type TradeTerminalTemplateId,
  type WatchlistItem,
} from "../../market-data";
import {
  TRADE_GRID_LAYOUTS,
  TRADE_TERMINAL_TEMPLATES,
} from "./trade-terminal-templates";
import { BASE58_MINT_RE, type SolanaTokenMeta } from "../../wallets";
import type { TradeWorkspaceStore } from "../../trade-workspaces";
import {
  deleteEventTrigger,
  listEventTriggers,
  saveEventTrigger,
  testEventTrigger,
  type EventTrigger,
  type TriggerComparator,
} from "../../automation";
import {
  activateUniversalTask,
  approveTaskRevision,
  getTaskDetail,
  listTaskPulses,
  listUniversalTasks,
  pauseUniversalTask,
  rejectTaskRevision,
  runUniversalTaskNow,
  stopUniversalTask,
  type TaskDetail,
  type TaskPulse,
  type UniversalTask,
} from "../../tasks";
import {
  listAgentApprovals,
  resolveAgentApproval,
  type AgentApproval,
} from "../../agents-v2";
import {
  fetchIntelEvents,
  formatRelativeTime,
  matchEventsForSymbol,
  type IntelEvent,
} from "../../news";
import {
  formatCurrencyUSD,
  formatPrice,
  listDeskJournal,
  type JournalEntry,
  type LabScript,
} from "../../quantlab-desk";
import { isIndicatorScript } from "../../hub-library";
import { WatchlistPanel } from "./WatchlistPanel";

const MarketIntelPanel = lazyWithRetry(() =>
  import("./MarketIntelPanel").then((m) => ({ default: m.MarketIntelPanel })),
);

export function RightDockWatchlistPanel({
  activeTile,
  activeInstrument,
  activeSolanaMeta,
  enabledExchanges,
  hlNetwork = "mainnet",
  hlInstruments,
  onSelectItem,
  onSwitchToTrade,
  onCollapse,
}: {
  activeTile?: ChartTileConfig;
  activeInstrument?: Instrument | null;
  activeSolanaMeta?: SolanaTokenMeta | null;
  enabledExchanges?: string[];
  hlNetwork?: "mainnet" | "testnet";
  hlInstruments?: Instrument[];
  onSelectItem: (item: WatchlistItem) => void;
  onSwitchToTrade: () => void;
  onCollapse?: () => void;
}) {
  const { t } = useUI();

  const venue = activeTile?.venue ?? "hyperliquid";
  const symbol = activeTile?.symbol ?? "BTC";
  const normVenue = venue.trim().toLowerCase();
  const isHl =
    normVenue === "hyperliquid" || normVenue === "hyperliquid_testnet";
  const isLighter = normVenue === "lighter" || normVenue === "lighter_testnet";
  const isSol = normVenue === "solana";
  const activeLiveQuote = useLivePrice(venue, symbol, {
    coinId: activeInstrument?.coinId,
    network: isHl || isLighter ? hlNetwork : undefined,
  });
  const displayPrice =
    activeLiveQuote?.price ??
    (isSol ? activeSolanaMeta?.priceUsd : activeInstrument?.markPrice);
  const changePct =
    activeLiveQuote?.change24hPct ??
    (isSol ? activeSolanaMeta?.change24hPct : activeInstrument?.change24hPct);
  const prevDay =
    activeLiveQuote?.prevDayPrice ?? activeInstrument?.prevDayPrice;
  const absDelta =
    displayPrice && displayPrice > 0 && prevDay && prevDay > 0
      ? displayPrice - prevDay
      : null;
  const volUsd =
    activeLiveQuote?.volume24hUsd ??
    (isSol ? activeSolanaMeta?.volume24hUsd : activeInstrument?.volume24hUsd);
  const displayTitle = isHl
    ? formatHyperliquidDisplayPair(activeInstrument || symbol)
    : isSol
      ? activeSolanaMeta?.symbol || symbol.slice(0, 8)
      : activeTile?.label || symbol;

  return (
    <div
      className="trd-rpanel-scroll trd-rpanel-watchlist"
      data-testid="right-panel-watchlist"
    >
      <WatchlistPanel
        activeVenue={venue}
        activeSymbol={symbol}
        enabledVenues={enabledExchanges}
        hlNetwork={hlNetwork}
        hlInstruments={hlInstruments}
        onSelectItem={onSelectItem}
        onCollapse={onCollapse}
      />

      <div className="trd-wl-detail-card" data-testid="watchlist-symbol-detail">
        <div className="trd-wl-detail-top">
          <div>
            <strong className="mono">{displayTitle}</strong>
            <span className="subtle">
              {" · "}
              {venueDisplayName(venue)}
              {isReferenceOnlyVenue(venue) ? ` (${t("Ref")})` : ""}
            </span>
          </div>
          <button
            type="button"
            className="trade-mini-btn"
            onClick={onSwitchToTrade}
          >
            {t("Trade")}
          </button>
        </div>
        <div className="trd-wl-detail-metrics mono">
          <strong className="trd-wl-detail-price">
            {displayPrice
              ? `${isSol ? "$" : ""}${formatMarketPrice(displayPrice)}`
              : "—"}
          </strong>
          {absDelta !== null && (
            <span className={absDelta >= 0 ? "wt-pos" : "wt-neg"}>
              {absDelta >= 0 ? "+" : "-"}
              {formatMarketPrice(Math.abs(absDelta))}
            </span>
          )}
          {typeof changePct === "number" && Number.isFinite(changePct) && (
            <span className={changePct >= 0 ? "wt-pos" : "wt-neg"}>
              {changePct >= 0 ? "+" : ""}
              {changePct.toFixed(2)}%
            </span>
          )}
          {volUsd && volUsd > 0 ? (
            <span className="subtle">
              {t("Vol")} ${formatCompactVolume(volUsd)}
            </span>
          ) : null}
          {isHl && activeInstrument && !activeInstrument.isSpot && (
            <span className="subtle">
              {t("8h")}: {formatHyperliquidFunding8h(activeInstrument)}
              {activeInstrument.openInterestUsd
                ? ` · OI $${formatCompactVolume(activeInstrument.openInterestUsd)}`
                : ""}
            </span>
          )}
          {isSol && activeSolanaMeta?.marketCapUsd ? (
            <span className="subtle">
              MCap {formatCompactMarketCap(activeSolanaMeta.marketCapUsd)}
            </span>
          ) : null}
        </div>
      </div>
    </div>
  );
}

export function RightDockAlertsPanel({
  activeVenue,
  activeSymbol,
  activeInterval,
  currentPrice,
  tradingTasks,
  pulseNonce = 0,
  onRefreshTasks,
  onSelectTaskChart,
  onOpenTasksWorkspace,
}: {
  activeVenue: string;
  activeSymbol: string;
  activeInterval: string;
  currentPrice?: number;
  tradingTasks: UniversalTask[];
  pulseNonce?: number;
  onRefreshTasks: () => void;
  onSelectTaskChart?: (venue: string, symbol: string) => void;
  onOpenTasksWorkspace: () => void;
}) {
  const core = useCore();
  const { t } = useUI();
  const [triggers, setTriggers] = useState<EventTrigger[]>([]);
  const [taskDetails, setTaskDetails] = useState<Record<string, TaskDetail>>(
    {},
  );
  const [pulses, setPulses] = useState<TaskPulse[]>([]);
  const [pendingApprovals, setPendingApprovals] = useState<AgentApproval[]>([]);
  const [tasksList, setTasksList] = useState<UniversalTask[]>(tradingTasks);
  const [alertPrice, setAlertPrice] = useState(
    currentPrice && currentPrice > 0 ? String(currentPrice) : "",
  );
  const [comparator, setComparator] =
    useState<TriggerComparator>("cross_above");
  const [oneShot, setOneShot] = useState(false);
  const [busy, setBusy] = useState(false);
  const [statusError, setStatusError] = useState("");
  const [statusNotice, setStatusNotice] = useState("");
  const seededSymbolRef = useRef<string>(
    currentPrice && currentPrice > 0 ? activeSymbol : "",
  );

  useEffect(() => {
    setTasksList(tradingTasks);
  }, [tradingTasks]);

  useEffect(() => {
    if (seededSymbolRef.current !== activeSymbol) {
      if (currentPrice && currentPrice > 0) {
        seededSymbolRef.current = activeSymbol;
        setAlertPrice(String(currentPrice));
      } else if (seededSymbolRef.current !== "") {
        seededSymbolRef.current = activeSymbol;
        setAlertPrice("");
      }
    }
  }, [currentPrice, activeSymbol]);

  async function loadAlertsAndTasks() {
    if (core.mode !== "ready") return;
    setStatusError("");
    try {
      const [trigRes, taskRes, pulseRes, approvalRes] = await Promise.all([
        listEventTriggers(core),
        listUniversalTasks(core, { goal: "trading", limit: 30 }),
        listTaskPulses(core, { goal: "trading", limit: 20 }).catch(
          () => [] as TaskPulse[],
        ),
        listAgentApprovals(core, "pending", 20).catch(
          () => [] as AgentApproval[],
        ),
      ]);
      setTriggers(trigRes.triggers ?? []);
      setTasksList(taskRes);
      setPulses(pulseRes);
      setPendingApprovals(approvalRes);
      const activeSubset = taskRes
        .filter((tk) => tk.status === "active" || tk.status === "paused")
        .slice(0, 6);
      const details = await Promise.allSettled(
        activeSubset.map((tk) => getTaskDetail(core, tk.id)),
      );
      const nextMap: Record<string, TaskDetail> = {};
      for (const res of details) {
        if (res.status === "fulfilled" && res.value?.task) {
          nextMap[res.value.task.id] = res.value;
        }
      }
      setTaskDetails(nextMap);
    } catch (err) {
      setStatusError(err instanceof Error ? err.message : t("Load failed"));
    }
  }

  useEffect(() => {
    void loadAlertsAndTasks();
  }, [core.mode, core.request, activeSymbol, pulseNonce]);

  async function handleCreateQuickAlert(e: React.FormEvent) {
    e.preventDefault();
    const threshold = Number(alertPrice);
    if (
      core.mode !== "ready" ||
      !Number.isFinite(threshold) ||
      threshold <= 0
    ) {
      return;
    }
    setBusy(true);
    setStatusError("");
    setStatusNotice("");
    try {
      const drawId = `draw-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`;
      await saveEventTrigger(core, {
        id: `alert-${drawId}`.slice(0, 64),
        name: `${activeSymbol} @ ${formatMarketPrice(threshold)}`.slice(0, 64),
        kind: "price",
        enabled: true,
        oneShot,
        cooldownSeconds: 60,
        condition: {
          venue: activeVenue,
          symbol: activeSymbol,
          interval: activeInterval,
          drawingId: drawId,
          comparator,
          threshold,
        },
        action: { type: "notify", sendTelegram: true, severity: "warn" },
      });
      await saveDrawing(core, {
        id: drawId,
        venue: activeVenue,
        symbol: activeSymbol,
        interval: activeInterval,
        kind: "alert_line",
        p1: { time: Math.floor(Date.now() / 1000), price: threshold },
        label: `ALERT ${formatMarketPrice(threshold)}`,
      }).catch(() => {});
      setStatusNotice(
        `${t("Alert armed")}: ${activeSymbol} @ ${formatMarketPrice(threshold)}`,
      );
      await loadAlertsAndTasks();
    } catch (err) {
      setStatusError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setBusy(false);
    }
  }

  const sortedTriggers = useMemo(() => {
    const activeSymUpper = activeSymbol.toUpperCase();
    return [...triggers].sort((a, b) => {
      const aMatch =
        (a.condition.symbol || "").toUpperCase() === activeSymUpper ? 0 : 1;
      const bMatch =
        (b.condition.symbol || "").toUpperCase() === activeSymUpper ? 0 : 1;
      if (aMatch !== bMatch) return aMatch - bMatch;
      if (a.enabled !== b.enabled) return a.enabled ? -1 : 1;
      return (b.updatedAt ?? 0) - (a.updatedAt ?? 0);
    });
  }, [triggers, activeSymbol]);

  async function runTaskMutation(fn: () => Promise<unknown>) {
    if (core.mode !== "ready" || busy) return;
    setBusy(true);
    setStatusError("");
    try {
      await fn();
      await loadAlertsAndTasks();
      onRefreshTasks();
    } catch (err) {
      setStatusError(err instanceof Error ? err.message : t("Action failed"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="trd-rpanel-scroll" data-testid="right-panel-alerts">
      <div className="trd-rpanel-section-head">
        <span>
          <Bell size={13} aria-hidden="true" /> {t("Price Alerts")}
        </span>
        <button
          type="button"
          className="icon-button"
          aria-label={t("Refresh")}
          onClick={() => void loadAlertsAndTasks()}
        >
          <RefreshCw size={12} aria-hidden="true" />
        </button>
      </div>

      <form
        className="trd-alert-quick-form"
        onSubmit={(e) => void handleCreateQuickAlert(e)}
      >
        <select
          aria-label={t("Alert condition")}
          value={comparator}
          onChange={(e) => setComparator(e.target.value as TriggerComparator)}
        >
          <option value="cross_above">{t("Cross Above")}</option>
          <option value="cross_below">{t("Cross Below")}</option>
        </select>
        <input
          type="number"
          step="any"
          min="0"
          aria-label={t("Target price")}
          placeholder={t("Price")}
          value={alertPrice}
          onChange={(e) => setAlertPrice(e.target.value)}
        />
        <button
          type="submit"
          className="trade-mini-btn"
          data-testid="right-alert-create-btn"
          disabled={busy || core.mode !== "ready"}
        >
          <Plus size={12} aria-hidden="true" />
          <span>{t("Add")}</span>
        </button>
      </form>
      <label className="trd-alert-oneshot-row">
        <input
          type="checkbox"
          checked={oneShot}
          onChange={(e) => setOneShot(e.target.checked)}
        />
        <span>One-shot</span>
      </label>

      {statusError && (
        <p className="wt-neg trd-rpanel-msg" role="alert">
          {statusError}
        </p>
      )}
      {statusNotice && !statusError && (
        <p className="subtle mono trd-rpanel-msg" role="status">
          {statusNotice}
        </p>
      )}

      <div className="wt-hairline-table trd-rpanel-list">
        {sortedTriggers.slice(0, 16).map((trig) => (
          <div className="wt-hairline-row trd-rpanel-row" key={trig.id}>
            <div className="trd-rpanel-row-main">
              <button
                type="button"
                className="trd-rpanel-link mono"
                onClick={() =>
                  onSelectTaskChart?.(
                    trig.condition.venue || activeVenue,
                    trig.condition.symbol || activeSymbol,
                  )
                }
              >
                <strong>{trig.name}</strong>
              </button>
              <span className="subtle mono">
                {trig.condition.symbol || activeSymbol}
                {!trig.enabled ? " · Paused" : ""}
                {trig.oneShot ? " · 1×" : ""}
                {trig.lastFiredAt ? ` · ${t("Fired")}` : ""}
              </span>
            </div>
            <div className="trade-desk-actions">
              <button
                type="button"
                className="icon-button"
                aria-label={trig.enabled ? "Pause" : "Resume"}
                disabled={busy}
                onClick={() =>
                  void runTaskMutation(() =>
                    saveEventTrigger(core, {
                      id: trig.id,
                      name: trig.name,
                      kind: trig.kind,
                      enabled: !trig.enabled,
                      oneShot: trig.oneShot,
                      cooldownSeconds: trig.cooldownSeconds,
                      condition: trig.condition,
                      action: trig.action,
                    }),
                  )
                }
              >
                {trig.enabled ? (
                  <Pause size={12} aria-hidden="true" />
                ) : (
                  <Play size={12} aria-hidden="true" />
                )}
              </button>
              <button
                type="button"
                className="trade-mini-btn"
                disabled={busy}
                onClick={() =>
                  void runTaskMutation(async () => {
                    const res = await testEventTrigger(core, trig.id, true);
                    setStatusNotice(
                      res.summary ||
                        `${trig.name}: ${res.matched ? "Matched" : "Not met"}`,
                    );
                  })
                }
              >
                {t("Test")}
              </button>
              <button
                type="button"
                className="icon-button"
                aria-label={t("Delete alert")}
                disabled={busy}
                onClick={() =>
                  void runTaskMutation(async () => {
                    await deleteEventTrigger(core, trig.id);
                    const dId =
                      trig.condition.drawingId ||
                      (trig.id.startsWith("alert-") ? trig.id.slice(6) : "");
                    if (dId) {
                      await deleteDrawing(core, dId).catch(() => {});
                    }
                  })
                }
              >
                <Trash2 size={12} aria-hidden="true" />
              </button>
            </div>
          </div>
        ))}
        {triggers.length === 0 && (
          <p className="subtle trd-rpanel-msg">{t("No active alerts")}</p>
        )}
      </div>

      <div className="trd-rpanel-section-head">
        <span>
          <Zap size={13} aria-hidden="true" /> {t("Pending Approvals")}
        </span>
        <span className="pill mono">{pendingApprovals.length}</span>
      </div>

      <div
        className="wt-hairline-table trd-rpanel-list"
        data-testid="right-pending-approvals"
      >
        {pendingApprovals.map((ap) => (
          <div
            className="wt-hairline-row trd-rpanel-task-card"
            key={ap.id}
            data-testid={`right-approval-${ap.id}`}
          >
            <div className="trd-rpanel-task-top">
              <strong>{ap.title}</strong>
              <span className="trade-source-pill">{ap.toolName}</span>
            </div>
            <div className="trd-rpanel-task-meta mono subtle">
              <span>{ap.summary}</span>
            </div>
            <div className="trade-desk-actions">
              <button
                type="button"
                className="wt-btn-rose-sm"
                data-testid={`right-approve-${ap.id}`}
                disabled={busy}
                onClick={() =>
                  void runTaskMutation(() =>
                    resolveAgentApproval(core, ap.id, "approve"),
                  )
                }
              >
                {t("Approve")}
              </button>
              <button
                type="button"
                className="trade-mini-btn"
                data-testid={`right-reject-${ap.id}`}
                disabled={busy}
                onClick={() =>
                  void runTaskMutation(() =>
                    resolveAgentApproval(core, ap.id, "reject"),
                  )
                }
              >
                {t("Reject")}
              </button>
            </div>
          </div>
        ))}
        {pendingApprovals.length === 0 && (
          <p className="subtle trd-rpanel-msg">{t("No pending approvals")}</p>
        )}
      </div>

      <div className="trd-rpanel-section-head">
        <span>
          <Activity size={13} aria-hidden="true" /> {t("Task Pulses")}
        </span>
        <button
          type="button"
          className="trade-mini-btn"
          onClick={onOpenTasksWorkspace}
        >
          {t("All Tasks")}
        </button>
      </div>

      <div
        className="wt-hairline-table trd-rpanel-list"
        data-testid="right-task-pulses-list"
      >
        {tasksList.map((tk) => {
          const detail = taskDetails[tk.id];
          const pulse = pulses.find((p) => p.taskId === tk.id);
          const latestRun = detail?.runs?.[0];
          const proposedRevs = (detail?.revisions ?? []).filter(
            (r) => r.status === "proposed",
          );
          const sym = pulse?.symbol || tk.executionBinding?.symbol || "";
          const ven =
            pulse?.venue || tk.executionBinding?.venue || "hyperliquid";
          const runStatus = pulse?.lastStatus || latestRun?.status || "";
          const summaryText =
            pulse?.lastTrace?.summary ||
            pulse?.lastSummary ||
            latestRun?.decisionSummary ||
            "";
          return (
            <div
              className="wt-hairline-row trd-rpanel-task-card"
              key={tk.id}
              data-testid={`task-pulse-${tk.id}`}
            >
              <div className="trd-rpanel-task-top">
                <button
                  type="button"
                  className="trd-link-btn"
                  onClick={() => {
                    if (sym && onSelectTaskChart) onSelectTaskChart(ven, sym);
                    else onOpenTasksWorkspace();
                  }}
                >
                  <strong>{tk.name}</strong>
                </button>
                <span
                  className={`trade-source-pill ${
                    tk.status === "active"
                      ? "wt-pos"
                      : tk.status === "paused"
                        ? ""
                        : "subtle"
                  }`}
                >
                  {t(tk.status)}
                </span>
              </div>
              <div className="trd-rpanel-task-meta mono subtle">
                <span>
                  {sym
                    ? `${venueDisplayName(ven)} ${sym}`
                    : venueDisplayName(ven)}
                  {pulse?.waitingOn ? ` · ${pulse.waitingOn}` : ""}
                  {runStatus ? ` · ${runStatus}` : ""}
                </span>
                {summaryText ? (
                  <span title={summaryText}>{summaryText.slice(0, 64)}</span>
                ) : tk.lastRunAt ? (
                  <span>{formatRelativeTime(tk.lastRunAt)}</span>
                ) : null}
              </div>
              <div className="trade-desk-actions">
                {tk.status !== "active" ? (
                  <button
                    type="button"
                    className="trade-mini-btn"
                    disabled={busy}
                    onClick={() =>
                      void runTaskMutation(() =>
                        activateUniversalTask(core, tk.id),
                      )
                    }
                  >
                    <Play size={11} aria-hidden="true" />
                    <span>{t("Start")}</span>
                  </button>
                ) : (
                  <button
                    type="button"
                    className="trade-mini-btn"
                    disabled={busy}
                    onClick={() =>
                      void runTaskMutation(() =>
                        pauseUniversalTask(core, tk.id),
                      )
                    }
                  >
                    <Pause size={11} aria-hidden="true" />
                    <span>{t("Pause")}</span>
                  </button>
                )}
                <button
                  type="button"
                  className="trade-mini-btn"
                  disabled={busy}
                  onClick={() =>
                    void runTaskMutation(() => runUniversalTaskNow(core, tk.id))
                  }
                >
                  {t("Run")}
                </button>
                {tk.status !== "stopped" && (
                  <button
                    type="button"
                    className="trade-mini-btn"
                    disabled={busy}
                    onClick={() =>
                      void runTaskMutation(() => stopUniversalTask(core, tk.id))
                    }
                  >
                    <Square size={10} aria-hidden="true" />
                  </button>
                )}
              </div>
              {proposedRevs.map((rev) => (
                <div className="trd-rpanel-approval" key={rev.id}>
                  <span className="mono">{rev.summary}</span>
                  <div className="trade-desk-actions">
                    <button
                      type="button"
                      className="wt-btn-rose-sm"
                      disabled={busy}
                      onClick={() =>
                        void runTaskMutation(() =>
                          approveTaskRevision(core, tk.id, rev.id),
                        )
                      }
                    >
                      {t("Approve")}
                    </button>
                    <button
                      type="button"
                      className="trade-mini-btn"
                      disabled={busy}
                      onClick={() =>
                        void runTaskMutation(() =>
                          rejectTaskRevision(core, tk.id, rev.id),
                        )
                      }
                    >
                      {t("Reject")}
                    </button>
                  </div>
                </div>
              ))}
            </div>
          );
        })}
        {tasksList.length === 0 && (
          <p className="subtle trd-rpanel-msg">
            {t("No active trading tasks")}
          </p>
        )}
      </div>
    </div>
  );
}

export function RightDockObjectsPanel({
  venue = "",
  symbol = "",
  indicators,
  drawings,
  labScripts,
  overlays,
  drawingsLocked,
  drawingsHidden,
  onToggleIndicator,
  onRemoveIndicator,
  onClearIndicators,
  onUpdateIndicatorParams,
  onToggleOverlay,
  onToggleDrawingsLocked,
  onToggleDrawingsHidden,
  onDeleteDrawing,
  onClearDrawings,
  onOpenStudio,
}: {
  venue?: string;
  symbol?: string;
  indicators: readonly ChartIndicatorEntry[];
  drawings: readonly ChartDrawing[];
  labScripts: readonly LabScript[];
  overlays?: ChartTileOverlays;
  drawingsLocked: boolean;
  drawingsHidden: boolean;
  onToggleIndicator: (scriptId: string) => void;
  onRemoveIndicator: (scriptId: string) => void;
  onClearIndicators: () => void;
  onUpdateIndicatorParams?: (
    scriptId: string,
    params: Record<string, number>,
  ) => void;
  onToggleOverlay?: (key: keyof ChartTileOverlays) => void;
  onToggleDrawingsLocked: () => void;
  onToggleDrawingsHidden: () => void;
  onDeleteDrawing: (drawingId: string) => void;
  onClearDrawings: () => void;
  onOpenStudio: (scriptId?: string) => void;
}) {
  const { t } = useUI();
  const [editingScriptId, setEditingScriptId] = useState<string | null>(null);

  const overlayLayers: ReadonlyArray<{
    key: keyof ChartTileOverlays;
    label: string;
    active: boolean;
  }> = [
    {
      key: "positions",
      label: "Positions",
      active: overlays?.positions !== false,
    },
    {
      key: "openOrders",
      label: "Orders",
      active: overlays?.openOrders !== false,
    },
    {
      key: "tpSl",
      label: "TP / SL",
      active: overlays?.tpSl !== false,
    },
    {
      key: "closedTrades",
      label: "Closed Trades",
      active: Boolean(overlays?.closedTrades),
    },
    {
      key: "taskOverlays",
      label: "Task Signals",
      active: overlays?.taskOverlays !== false,
    },
    {
      key: "volumeProfile",
      label: "Volume Profile",
      active: Boolean(
        overlays?.volumeProfile && overlays.volumeProfile !== "off",
      ),
    },
    {
      key: "heatmap",
      label: "Liquidity Heatmap",
      active: Boolean(overlays?.heatmap),
    },
    {
      key: "liquidations",
      label: "Liquidations",
      active: Boolean(overlays?.liquidations),
    },
    {
      key: "oiFundingPane",
      label: "OI & Funding",
      active: Boolean(overlays?.oiFundingPane),
    },
    {
      key: "estimatedLiqMap",
      label: "Liq Heatmap",
      active: Boolean(overlays?.estimatedLiqMap),
    },
    {
      key: "onCandleFootprint",
      label: "On-Candle Footprint",
      active: Boolean(overlays?.onCandleFootprint),
    },
    {
      key: "tpo",
      label: "Market Profile (TPO)",
      active: Boolean(overlays?.tpo),
    },
    {
      key: "smcStructure",
      label: "Structure (SMC)",
      active: Boolean(overlays?.smcStructure),
    },
    {
      key: "fvgZones",
      label: "Fair Value Gaps (FVG)",
      active: Boolean(overlays?.fvgZones),
    },
    {
      key: "sessionSweeps",
      label: "Session Sweeps",
      active: Boolean(overlays?.sessionSweeps),
    },
    {
      key: "economicCalendar",
      label: "Calendar",
      active: Boolean(overlays?.economicCalendar),
    },
  ];

  const isSolanaVenue = venue.trim().toLowerCase() === "solana";
  const visibleOverlayLayers = isSolanaVenue
    ? overlayLayers.filter(
        (layer) =>
          !PERP_ONLY_CHART_OVERLAYS.has(layer.key) &&
          (layer.key !== "optionsGex" || symbol.trim() === SOL_NATIVE_MINT),
      )
    : overlayLayers;

  return (
    <div className="trd-rpanel-scroll" data-testid="right-panel-objects">
      {onToggleOverlay && (
        <>
          <div className="trd-rpanel-section-head">
            <span>{t("Orderflow & Layers")}</span>
          </div>
          <div
            className="wt-hairline-table trd-rpanel-list"
            data-testid="objects-layers-list"
          >
            {visibleOverlayLayers.map((layer) => (
              <div
                className="wt-hairline-row trd-rpanel-row"
                key={`layer-${layer.key}`}
              >
                <span className="trd-rpanel-row-main">
                  <strong>{t(layer.label)}</strong>
                </span>
                <button
                  type="button"
                  className={`icon-button ${layer.active ? "is-selected" : ""}`}
                  data-testid={`objects-layer-${layer.key}`}
                  aria-label={layer.active ? t("Hide") : t("Show")}
                  aria-pressed={layer.active}
                  onClick={() => onToggleOverlay(layer.key)}
                >
                  {layer.active ? (
                    <Eye size={12} aria-hidden="true" />
                  ) : (
                    <EyeOff size={12} aria-hidden="true" />
                  )}
                </button>
              </div>
            ))}
          </div>
        </>
      )}

      <div className="trd-rpanel-section-head">
        <span>
          <SlidersHorizontal size={13} aria-hidden="true" /> {t("Indicators")} (
          {indicators.length})
        </span>
        {indicators.length > 0 && (
          <button
            type="button"
            className="trade-mini-btn"
            data-testid="objects-clear-indicators-btn"
            onClick={onClearIndicators}
          >
            {t("Clear all")}
          </button>
        )}
      </div>
      <div className="wt-hairline-table trd-rpanel-list">
        {indicators.map((ind) => {
          const sc = labScripts.find((s) => s.id === ind.scriptId);
          const isEditing = editingScriptId === ind.scriptId;
          const defaultsFromInputs: Record<string, number> = {};
          const inputMeta = new Map<
            string,
            { min?: number; max?: number; step?: number }
          >();
          for (const spec of sc?.inputs ?? []) {
            defaultsFromInputs[spec.name] = spec.default;
            inputMeta.set(spec.name, {
              min: spec.min,
              max: spec.max,
              step: spec.step,
            });
          }
          const mergedParams: Record<string, number> = {
            ...defaultsFromInputs,
            ...(ind.params ?? {}),
          };
          const paramEntries = Object.entries(mergedParams);
          return (
            <div
              key={ind.scriptId}
              className="wt-hairline-row trd-rpanel-col-row"
            >
              <div className="trd-rpanel-row">
                <span className="trd-rpanel-row-main">
                  <strong>{sc?.name || ind.scriptId}</strong>
                  <span className="subtle">
                    {sc && isIndicatorScript(sc)
                      ? t("Indicator")
                      : t("Strategy")}
                  </span>
                </span>
                <div className="trade-desk-actions">
                  <button
                    type="button"
                    className="icon-button"
                    aria-label={ind.visible ? t("Hide") : t("Show")}
                    onClick={() => onToggleIndicator(ind.scriptId)}
                  >
                    {ind.visible ? (
                      <Eye size={12} aria-hidden="true" />
                    ) : (
                      <EyeOff size={12} aria-hidden="true" />
                    )}
                  </button>
                  <button
                    type="button"
                    className={`icon-button ${isEditing ? "is-selected" : ""}`}
                    data-testid={`objects-ind-gear-${ind.scriptId}`}
                    aria-label={t("Settings")}
                    aria-expanded={isEditing}
                    onClick={() =>
                      setEditingScriptId((cur) =>
                        cur === ind.scriptId ? null : ind.scriptId,
                      )
                    }
                  >
                    <Settings size={12} aria-hidden="true" />
                  </button>
                  <button
                    type="button"
                    className="icon-button"
                    aria-label={t("Remove")}
                    onClick={() => onRemoveIndicator(ind.scriptId)}
                  >
                    <X size={12} aria-hidden="true" />
                  </button>
                </div>
              </div>
              {isEditing && (
                <div
                  className="trd-rpanel-ind-params"
                  data-testid={`objects-ind-params-${ind.scriptId}`}
                >
                  {paramEntries.length > 0 && onUpdateIndicatorParams ? (
                    paramEntries.map(([k, val]) => {
                      const spec = inputMeta.get(k);
                      return (
                        <label key={k} className="trd-rpanel-param-field">
                          <span className="subtle mono">{k}</span>
                          <input
                            type="number"
                            min={spec?.min}
                            max={spec?.max}
                            step={spec?.step ?? "any"}
                            value={val}
                            onChange={(e) => {
                              const n = Number(e.target.value);
                              if (Number.isFinite(n)) {
                                onUpdateIndicatorParams(ind.scriptId, {
                                  ...mergedParams,
                                  [k]: n,
                                });
                              }
                            }}
                          />
                        </label>
                      );
                    })
                  ) : (
                    <span className="subtle">
                      {t("No editable parameters")}
                    </span>
                  )}
                  <button
                    type="button"
                    className="trade-mini-btn"
                    onClick={() => onOpenStudio(ind.scriptId)}
                  >
                    {t("Open in Studio")}
                  </button>
                </div>
              )}
            </div>
          );
        })}
        {indicators.length === 0 && (
          <p className="subtle trd-rpanel-msg">{t("No active indicators")}</p>
        )}
      </div>

      <div className="trd-rpanel-section-head">
        <span>
          {t("Drawings")} ({drawings.length})
        </span>
        <div className="trade-desk-actions">
          <button
            type="button"
            className={`icon-button ${drawingsLocked ? "is-selected" : ""}`}
            aria-label={t("Lock drawings")}
            aria-pressed={drawingsLocked}
            onClick={onToggleDrawingsLocked}
          >
            <LockKeyhole size={12} aria-hidden="true" />
          </button>
          <button
            type="button"
            className={`icon-button ${drawingsHidden ? "is-selected" : ""}`}
            aria-label={t("Hide drawings")}
            aria-pressed={drawingsHidden}
            onClick={onToggleDrawingsHidden}
          >
            {drawingsHidden ? (
              <EyeOff size={12} aria-hidden="true" />
            ) : (
              <Eye size={12} aria-hidden="true" />
            )}
          </button>
          {drawings.length > 0 && (
            <button
              type="button"
              className="trade-mini-btn"
              data-testid="objects-clear-drawings-btn"
              onClick={onClearDrawings}
            >
              {t("Clear all")}
            </button>
          )}
        </div>
      </div>

      <div className="wt-hairline-table trd-rpanel-list">
        {drawings.map((dr) => (
          <div className="wt-hairline-row trd-rpanel-row" key={dr.id}>
            <div className="trd-rpanel-row-main">
              <strong className="mono">{dr.kind}</strong>
              <span className="subtle mono">
                {dr.label?.trim() ||
                  (dr.p1?.price ? formatPrice(dr.p1.price) : dr.id.slice(0, 8))}
              </span>
            </div>
            <button
              type="button"
              className="icon-button"
              aria-label={t("Delete drawing")}
              onClick={() => onDeleteDrawing(dr.id)}
            >
              <Trash2 size={12} aria-hidden="true" />
            </button>
          </div>
        ))}
        {drawings.length === 0 && (
          <p className="subtle trd-rpanel-msg">{t("No drawings")}</p>
        )}
      </div>
    </div>
  );
}

export function RightDockIntelPanel({
  venue,
  symbol,
  onSelectSymbol,
  onOpenNews,
}: {
  venue: string;
  symbol: string;
  onSelectSymbol: (venue: string, symbol: string) => void;
  onOpenNews: () => void;
}) {
  const core = useCore();
  const { t } = useUI();
  const [events, setEvents] = useState<IntelEvent[]>([]);

  useEffect(() => {
    if (core.mode !== "ready") return;
    let active = true;
    fetchIntelEvents(core, { limit: 40 })
      .then((nRes) => {
        if (active) setEvents(nRes.events ?? []);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [core.mode, core.request]);

  const matchedNews = useMemo(
    () => matchEventsForSymbol(events, symbol, 8),
    [events, symbol],
  );

  return (
    <div className="trd-rpanel-scroll" data-testid="right-panel-intel">
      <div className="trd-rpanel-section-head">
        <span>
          <Newspaper size={13} aria-hidden="true" /> {t("Symbol News")}
        </span>
        <button
          type="button"
          className="trade-mini-btn"
          data-testid="right-panel-open-intel-btn"
          onClick={onOpenNews}
        >
          {t("Market Intel")} →
        </button>
      </div>
      <div className="wt-hairline-table trd-rpanel-list">
        {matchedNews.map((ev) => (
          <div className="wt-hairline-row trd-rpanel-news-row" key={ev.id}>
            <strong>{ev.title}</strong>
            <span className="subtle mono">
              {ev.sourceName}
              {ev.publishedAt ? ` · ${formatRelativeTime(ev.publishedAt)}` : ""}
            </span>
          </div>
        ))}
        {matchedNews.length === 0 && (
          <p className="subtle trd-rpanel-msg">{t("No recent headlines")}</p>
        )}
      </div>

      <div className="trd-rpanel-section-head">
        <span>{t("Calendar & Macro")}</span>
        <button type="button" className="trade-mini-btn" onClick={onOpenNews}>
          {t("Open in News")}
        </button>
      </div>
      <Suspense
        fallback={<div className="subtle trd-rpanel-msg">{t("Loading…")}</div>}
      >
        <MarketIntelPanel
          venue={venue}
          symbol={symbol}
          allowedTabs={["calendar", "macro", "defi"]}
          defaultSubTab="calendar"
          layout="dock"
          onSelectSymbol={onSelectSymbol}
        />
      </Suspense>
    </div>
  );
}

export function RightDockStudioPreviewPanel({
  symbol,
  activeIndicators,
  labScripts,
  onToggleIndicator,
  onOpenStrategies,
  onOpenJournal,
}: {
  symbol: string;
  activeIndicators: readonly ChartIndicatorEntry[];
  labScripts: readonly LabScript[];
  onToggleIndicator: (scriptId: string) => void;
  onOpenStrategies: () => void;
  onOpenJournal: () => void;
}) {
  const core = useCore();
  const { t } = useUI();
  const [entries, setEntries] = useState<JournalEntry[]>([]);

  useEffect(() => {
    if (core.mode !== "ready") return;
    let active = true;
    void listDeskJournal(core, { limit: 40 })
      .then((res) => {
        if (!active) return;
        const list = res.journal ?? [];
        const base = BASE58_MINT_RE.test(symbol)
          ? symbol
          : symbol.split(/[-:/]/)[0]?.toUpperCase() || symbol.toUpperCase();
        const filtered = list.filter(
          (e) =>
            !base ||
            e.symbol.toUpperCase().includes(base) ||
            symbol.toUpperCase().includes(e.symbol.toUpperCase()),
        );
        setEntries((filtered.length > 0 ? filtered : list).slice(0, 8));
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [core.mode, core.request, symbol]);

  return (
    <div className="trd-rpanel-scroll" data-testid="right-panel-studio">
      <div className="trd-rpanel-section-head">
        <span>
          <Zap size={13} aria-hidden="true" /> {t("Strategies")}
        </span>
        <button
          type="button"
          className="trade-mini-btn"
          onClick={onOpenStrategies}
        >
          {t("Open Studio")}
        </button>
      </div>
      <div className="wt-hairline-table trd-rpanel-list">
        {labScripts
          .filter((sc) => !isIndicatorScript(sc))
          .slice(0, 10)
          .map((sc) => {
            const plotted = activeIndicators.some((i) => i.scriptId === sc.id);
            return (
              <div className="wt-hairline-row trd-rpanel-row" key={sc.id}>
                <span className="trd-rpanel-row-main">
                  <strong>{sc.name}</strong>
                  <span className="subtle">{sc.category || t("Strategy")}</span>
                </span>
                <button
                  type="button"
                  className={`trade-mini-btn ${plotted ? "is-selected" : ""}`}
                  onClick={() => onToggleIndicator(sc.id)}
                >
                  {plotted ? t("Plotted") : t("Plot")}
                </button>
              </div>
            );
          })}
      </div>

      <div className="trd-rpanel-section-head">
        <span>{t("Journal Preview")}</span>
        <button
          type="button"
          className="trade-mini-btn"
          onClick={onOpenJournal}
        >
          {t("Open Journal")}
        </button>
      </div>
      <div className="wt-hairline-table trd-rpanel-list">
        {entries.map((entry) => (
          <div className="wt-hairline-row trd-rpanel-row" key={entry.id}>
            <div className="trd-rpanel-row-main">
              <strong className="mono">
                {entry.symbol} · {entry.side.toUpperCase()}
              </strong>
              <span className="subtle mono">
                {entry.setupTag || entry.outcome}
                {entry.pnlR ? ` · ${entry.pnlR.toFixed(2)}R` : ""}
              </span>
            </div>
            <span className={`mono ${entry.pnlUsd >= 0 ? "wt-pos" : "wt-neg"}`}>
              {formatCurrencyUSD(entry.pnlUsd)}
            </span>
          </div>
        ))}
        {entries.length === 0 && (
          <p className="subtle trd-rpanel-msg">{t("No journal entries")}</p>
        )}
      </div>
    </div>
  );
}

export function RightDockSettingsPanel({
  wsStore,
  layout,
  layoutPreset,
  freeform,
  terminalTemplate = "compact",
  syncCrosshair,
  syncSymbol,
  syncInterval,
  linkGroup,
  onSetLayout,
  onSetLayoutPreset,
  onSetFreeform,
  onSelectTerminalTemplate,
  onToggleCrosshair,
  onToggleSyncSymbol,
  onToggleSyncInterval,
  onSetLinkGroup,
  onApplyTemplate,
  onOpenDataApis,
}: {
  wsStore: TradeWorkspaceStore;
  layout: TradeLayoutMode;
  layoutPreset: "default" | "flipped" | "pro";
  freeform: boolean;
  terminalTemplate?: TradeTerminalTemplateId;
  syncCrosshair: boolean;
  syncSymbol: boolean;
  syncInterval: boolean;
  linkGroup: TradeLinkGroup;
  onSetLayout: (layout: TradeLayoutMode) => void;
  onSetLayoutPreset: (preset: "default" | "flipped" | "pro") => void;
  onSetFreeform?: (enabled: boolean) => void;
  onSelectTerminalTemplate?: (tpl: TradeTerminalTemplateId) => void;
  onToggleCrosshair: () => void;
  onToggleSyncSymbol: () => void;
  onToggleSyncInterval: () => void;
  onSetLinkGroup: (group: TradeLinkGroup) => void;
  onApplyTemplate: (templateId: string) => void;
  onOpenDataApis?: () => void;
}) {
  const { t } = useUI();

  return (
    <div
      className="trd-rpanel-scroll trd-rpanel-settings"
      data-testid="right-panel-settings"
    >
      <div className="trd-rpanel-section-head">
        <span>{t("Chart Grid")}</span>
      </div>
      <div className="wt-chip-group">
        {TRADE_GRID_LAYOUTS.map((g) => (
          <button
            key={g.id}
            type="button"
            className={`trade-mini-btn ${layout === g.id ? "is-selected" : ""}`}
            onClick={() => onSetLayout(g.id)}
          >
            {g.label}
          </button>
        ))}
      </div>

      <div className="trd-rpanel-section-head">
        <span>{t("Templates")}</span>
      </div>
      <div className="wt-chip-group">
        {TRADE_TERMINAL_TEMPLATES.map((tpl) => {
          const isCurrent =
            (tpl.modular && freeform && terminalTemplate === tpl.id) ||
            (!tpl.modular && !freeform);
          return (
            <button
              key={tpl.id}
              type="button"
              className={`trade-mini-btn ${isCurrent ? "is-selected" : ""}`}
              onClick={() => {
                if (onSelectTerminalTemplate) {
                  onSelectTerminalTemplate(tpl.id);
                } else {
                  onSetFreeform?.(tpl.modular);
                }
              }}
            >
              {t(tpl.labelKey)}
            </button>
          );
        })}
      </div>

      {!freeform && (
        <>
          <div className="trd-rpanel-section-head">
            <span>{t("Dock")}</span>
          </div>
          <div className="wt-chip-group">
            {(["default", "flipped", "pro"] as const).map((p) => (
              <button
                key={p}
                type="button"
                className={`trade-mini-btn ${layoutPreset === p ? "is-selected" : ""}`}
                onClick={() => {
                  onSetFreeform?.(false);
                  onSetLayoutPreset(p);
                }}
              >
                {t(
                  p === "default"
                    ? "Default"
                    : p === "flipped"
                      ? "Flipped"
                      : "Pro",
                )}
              </button>
            ))}
          </div>
        </>
      )}

      <div className="trd-rpanel-section-head">
        <span>{t("Multi-Chart Sync")}</span>
      </div>
      <div className="wt-chip-group">
        <button
          type="button"
          className={`trade-mini-btn ${syncCrosshair ? "is-selected" : ""}`}
          onClick={onToggleCrosshair}
        >
          {t("Crosshair")}
        </button>
        <button
          type="button"
          className={`trade-mini-btn ${syncSymbol ? "is-selected" : ""}`}
          onClick={onToggleSyncSymbol}
        >
          {t("Symbol")}
        </button>
        <button
          type="button"
          className={`trade-mini-btn ${syncInterval ? "is-selected" : ""}`}
          onClick={onToggleSyncInterval}
        >
          {t("Interval")}
        </button>
      </div>

      <div className="trd-rpanel-section-head">
        <span>{t("Link Group")}</span>
      </div>
      <div className="wt-chip-group">
        {(["none", "red", "blue", "green"] as const).map((grp) => (
          <button
            key={grp}
            type="button"
            className={`trade-mini-btn ${linkGroup === grp ? "is-selected" : ""}`}
            onClick={() => onSetLinkGroup(grp)}
          >
            {t(
              grp === "none"
                ? "None"
                : grp === "red"
                  ? "Red"
                  : grp === "blue"
                    ? "Blue"
                    : "Green",
            )}
          </button>
        ))}
      </div>

      {wsStore.templates.length > 0 && (
        <>
          <div className="trd-rpanel-section-head">
            <span>{t("Templates")}</span>
          </div>
          <div className="wt-hairline-table trd-rpanel-list">
            {wsStore.templates.map((tpl) => (
              <div className="wt-hairline-row trd-rpanel-row" key={tpl.id}>
                <strong>{tpl.name}</strong>
                <button
                  type="button"
                  className="trade-mini-btn"
                  onClick={() => onApplyTemplate(tpl.id)}
                >
                  {t("Apply")}
                </button>
              </div>
            ))}
          </div>
        </>
      )}

      {onOpenDataApis && (
        <div className="trd-rpanel-footer-act">
          <button
            type="button"
            className="trade-mini-btn"
            onClick={onOpenDataApis}
          >
            <Database size={12} aria-hidden="true" />
            <span>{t("Data & APIs")}</span>
          </button>
        </div>
      )}
    </div>
  );
}
