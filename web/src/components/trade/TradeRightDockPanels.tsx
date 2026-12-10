import { useEffect, useMemo, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import {
  Activity,
  Bell,
  ChevronDown,
  ChevronRight,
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
  fetchCohorts,
  fetchMacroSeries,
  fetchSECFilings,
  formatCompactMarketCap,
  formatCompactVolume,
  formatHyperliquidDisplayPair,
  formatHyperliquidFunding8h,
  formatMarketPrice,
  isReferenceOnlyVenue,
  matchInstrumentSymbol,
  venueDisplayName,
  type ChartDrawing,
  type ChartIndicatorEntry,
  type ChartTileConfig,
  type CohortSnapshot,
  type Instrument,
  type MacroPoint,
  type SECFiling,
  type TradeLayoutMode,
  type TradeLinkGroup,
  type WatchlistItem,
} from "../../market-data";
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
import { MarketIntelPanel } from "./MarketIntelPanel";
import { WatchlistPanel } from "./WatchlistPanel";
import { TRADFI_INDICES_PRESETS } from "./pr5c2-helpers";

export function RightDockWatchlistPanel({
  activeTile,
  activeInstrument,
  activeSolanaMeta,
  enabledExchanges,
  hlInstruments,
  onSelectItem,
  onSwitchToTrade,
}: {
  activeTile?: ChartTileConfig;
  activeInstrument?: Instrument | null;
  activeSolanaMeta?: SolanaTokenMeta | null;
  enabledExchanges?: string[];
  hlInstruments?: Instrument[];
  onSelectItem: (item: WatchlistItem) => void;
  onSwitchToTrade: () => void;
}) {
  const { t } = useUI();
  const [cryptoOpen, setCryptoOpen] = useState(true);
  const [indicesOpen, setIndicesOpen] = useState(true);

  const venue = activeTile?.venue ?? "hyperliquid";
  const symbol = activeTile?.symbol ?? "BTC";
  const normVenue = venue.trim().toLowerCase();
  const isHl =
    normVenue === "hyperliquid" || normVenue === "hyperliquid_testnet";
  const isSol = normVenue === "solana";
  const displayPrice = isSol
    ? activeSolanaMeta?.priceUsd
    : activeInstrument?.markPrice;
  const changePct = isSol
    ? activeSolanaMeta?.change24hPct
    : activeInstrument?.change24hPct;
  const displayTitle = isHl
    ? formatHyperliquidDisplayPair(activeInstrument || symbol)
    : isSol
      ? activeSolanaMeta?.symbol || symbol.slice(0, 8)
      : activeTile?.label || symbol;

  return (
    <div className="trd-rpanel-scroll" data-testid="right-panel-watchlist">
      <div className="trd-wl-section">
        <button
          type="button"
          className="trd-wl-sec-head"
          aria-expanded={cryptoOpen}
          onClick={() => setCryptoOpen((v) => !v)}
        >
          {cryptoOpen ? (
            <ChevronDown size={13} aria-hidden="true" />
          ) : (
            <ChevronRight size={13} aria-hidden="true" />
          )}
          <span>{t("Crypto")}</span>
        </button>
        {cryptoOpen && (
          <WatchlistPanel
            activeVenue={venue}
            activeSymbol={symbol}
            enabledVenues={enabledExchanges}
            hlInstruments={hlInstruments}
            onSelectItem={onSelectItem}
          />
        )}
      </div>

      <div className="trd-wl-section">
        <button
          type="button"
          className="trd-wl-sec-head"
          aria-expanded={indicesOpen}
          onClick={() => setIndicesOpen((v) => !v)}
        >
          {indicesOpen ? (
            <ChevronDown size={13} aria-hidden="true" />
          ) : (
            <ChevronRight size={13} aria-hidden="true" />
          )}
          <span>{t("Indices & Macro")}</span>
        </button>
        {indicesOpen && (
          <div
            className="wt-hairline-table trd-wl-indices-list"
            data-testid="watchlist-indices-list"
          >
            {TRADFI_INDICES_PRESETS.map((preset) => {
              const liveInst =
                preset.venue === "hyperliquid"
                  ? ((hlInstruments ?? []).find((it) =>
                      matchInstrumentSymbol(
                        "hyperliquid",
                        preset.symbol,
                        it.symbol,
                        undefined,
                        it.coinId,
                      ),
                    ) ?? null)
                  : null;
              const isSelected =
                normVenue === preset.venue &&
                symbol.toLowerCase() === preset.symbol.toLowerCase();
              return (
                <button
                  key={`${preset.venue}:${preset.symbol}`}
                  type="button"
                  className={`wt-hairline-row trd-wl-index-row ${isSelected ? "is-selected" : ""}`}
                  data-testid={`watchlist-index-${preset.symbol}`}
                  onClick={() =>
                    onSelectItem({
                      venue: preset.venue,
                      symbol: preset.symbol,
                      label: preset.label,
                      interval: preset.venue === "fred" ? "1d" : "1h",
                    })
                  }
                >
                  <span className="trd-wl-index-left">
                    <strong>{preset.label}</strong>
                    <span className="trade-source-pill">{preset.tag}</span>
                  </span>
                  <span className="mono trd-wl-index-right">
                    {liveInst?.markPrice ? (
                      <>
                        <span>{formatMarketPrice(liveInst.markPrice)}</span>
                        {typeof liveInst.change24hPct === "number" && (
                          <span
                            className={
                              liveInst.change24hPct >= 0 ? "wt-pos" : "wt-neg"
                            }
                          >
                            {liveInst.change24hPct >= 0 ? "+" : ""}
                            {liveInst.change24hPct.toFixed(2)}%
                          </span>
                        )}
                      </>
                    ) : (
                      <span className="subtle">{preset.symbol}</span>
                    )}
                  </span>
                </button>
              );
            })}
          </div>
        )}
      </div>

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
          <span>
            {displayPrice
              ? `${isSol ? "$" : ""}${formatMarketPrice(displayPrice)}`
              : "—"}
          </span>
          {typeof changePct === "number" && Number.isFinite(changePct) && (
            <span className={changePct >= 0 ? "wt-pos" : "wt-neg"}>
              {changePct >= 0 ? "+" : ""}
              {changePct.toFixed(2)}%
            </span>
          )}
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
  const [busy, setBusy] = useState(false);
  const [statusError, setStatusError] = useState("");

  useEffect(() => {
    setTasksList(tradingTasks);
  }, [tradingTasks]);

  useEffect(() => {
    if (!alertPrice && currentPrice && currentPrice > 0) {
      setAlertPrice(String(currentPrice));
    }
  }, [currentPrice, activeSymbol, alertPrice]);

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
    try {
      await saveEventTrigger(core, {
        id: `alert-${Date.now().toString(36)}`,
        name: `${activeSymbol} ${comparator === "cross_above" || comparator === "above" ? "≥" : "≤"} ${threshold}`,
        kind: "price",
        enabled: true,
        cooldownSeconds: 60,
        condition: {
          venue: activeVenue,
          symbol: activeSymbol,
          interval: activeInterval,
          comparator,
          threshold,
        },
        action: { type: "notify", severity: "info" },
      });
      await loadAlertsAndTasks();
    } catch (err) {
      setStatusError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setBusy(false);
    }
  }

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

      {statusError && (
        <p className="wt-neg trd-rpanel-msg" role="alert">
          {statusError}
        </p>
      )}

      <div className="wt-hairline-table trd-rpanel-list">
        {triggers.slice(0, 12).map((trig) => (
          <div className="wt-hairline-row trd-rpanel-row" key={trig.id}>
            <div className="trd-rpanel-row-main">
              <strong className="mono">{trig.name}</strong>
              <span className="subtle mono">
                {trig.condition.symbol || activeSymbol}
                {trig.lastFiredAt ? ` · ${t("Fired")}` : ""}
              </span>
            </div>
            <div className="trade-desk-actions">
              <button
                type="button"
                className="trade-mini-btn"
                disabled={busy}
                onClick={() =>
                  void runTaskMutation(() =>
                    testEventTrigger(core, trig.id, true),
                  )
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
                  void runTaskMutation(() => deleteEventTrigger(core, trig.id))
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
  indicators,
  drawings,
  labScripts,
  drawingsLocked,
  drawingsHidden,
  onToggleIndicator,
  onRemoveIndicator,
  onClearIndicators,
  onToggleDrawingsLocked,
  onToggleDrawingsHidden,
  onDeleteDrawing,
  onClearDrawings,
  onOpenStudio,
}: {
  indicators: readonly ChartIndicatorEntry[];
  drawings: readonly ChartDrawing[];
  labScripts: readonly LabScript[];
  drawingsLocked: boolean;
  drawingsHidden: boolean;
  onToggleIndicator: (scriptId: string) => void;
  onRemoveIndicator: (scriptId: string) => void;
  onClearIndicators: () => void;
  onToggleDrawingsLocked: () => void;
  onToggleDrawingsHidden: () => void;
  onDeleteDrawing: (drawingId: string) => void;
  onClearDrawings: () => void;
  onOpenStudio: (scriptId?: string) => void;
}) {
  const { t } = useUI();

  return (
    <div className="trd-rpanel-scroll" data-testid="right-panel-objects">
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
          return (
            <div className="wt-hairline-row trd-rpanel-row" key={ind.scriptId}>
              <span className="trd-rpanel-row-main">
                <strong>{sc?.name || ind.scriptId}</strong>
                <span className="subtle">
                  {sc && isIndicatorScript(sc) ? t("Indicator") : t("Strategy")}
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
                  className="icon-button"
                  aria-label={t("Edit")}
                  onClick={() => onOpenStudio(ind.scriptId)}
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
  const [cohorts, setCohorts] = useState<CohortSnapshot | null>(null);
  const [macro, setMacro] = useState<MacroPoint[]>([]);
  const [seriesId, setSeriesId] = useState("CPIAUCSL");
  const [cikDraft, setCikDraft] = useState("0000320193");
  const [cik, setCik] = useState("");
  const [secFilings, setSecFilings] = useState<SECFiling[]>([]);
  const [events, setEvents] = useState<IntelEvent[]>([]);

  useEffect(() => {
    if (core.mode !== "ready") return;
    let active = true;
    void Promise.allSettled([
      fetchCohorts(core, "week"),
      fetchMacroSeries(core, seriesId, 12),
      cik ? fetchSECFilings(core, cik, 10) : Promise.resolve([]),
      fetchIntelEvents(core, { limit: 40 }),
    ]).then(([cRes, mRes, sRes, nRes]) => {
      if (!active) return;
      if (cRes.status === "fulfilled") setCohorts(cRes.value);
      if (mRes.status === "fulfilled") setMacro(mRes.value);
      if (sRes.status === "fulfilled") setSecFilings(sRes.value);
      if (nRes.status === "fulfilled") setEvents(nRes.value.events ?? []);
    });
    return () => {
      active = false;
    };
  }, [core.mode, core.request, seriesId, cik]);

  const matchedNews = useMemo(
    () => matchEventsForSymbol(events, symbol, 6),
    [events, symbol],
  );

  return (
    <div className="trd-rpanel-scroll" data-testid="right-panel-intel">
      <MarketIntelPanel
        venue={venue}
        symbol={symbol}
        cohorts={cohorts}
        macro={macro}
        seriesId={seriesId}
        onSelectSeries={setSeriesId}
        cikDraft={cikDraft}
        onCikDraftChange={setCikDraft}
        onCommitCIK={() => {
          if (/^\d{1,10}$/.test(cikDraft.trim())) setCik(cikDraft.trim());
        }}
        secFilings={secFilings}
        onSelectSymbol={onSelectSymbol}
      />

      <div className="trd-rpanel-section-head">
        <span>
          <Newspaper size={13} aria-hidden="true" /> {t("Symbol News")}
        </span>
        <button type="button" className="trade-mini-btn" onClick={onOpenNews}>
          {t("Open in News")}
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
  syncCrosshair,
  syncSymbol,
  syncInterval,
  linkGroup,
  onSetLayout,
  onSetLayoutPreset,
  onSetFreeform,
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
  syncCrosshair: boolean;
  syncSymbol: boolean;
  syncInterval: boolean;
  linkGroup: TradeLinkGroup;
  onSetLayout: (layout: TradeLayoutMode) => void;
  onSetLayoutPreset: (preset: "default" | "flipped" | "pro") => void;
  onSetFreeform?: (enabled: boolean) => void;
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
        {(["1x1", "1x2", "2x1", "2x2", "3x3", "4x4"] as const).map((g) => (
          <button
            key={g}
            type="button"
            className={`trade-mini-btn ${layout === g ? "is-selected" : ""}`}
            onClick={() => onSetLayout(g)}
          >
            {g}
          </button>
        ))}
      </div>

      <div className="trd-rpanel-section-head">
        <span>{t("Terminal Layout")}</span>
      </div>
      <div className="wt-chip-group">
        {(["default", "flipped", "pro"] as const).map((p) => (
          <button
            key={p}
            type="button"
            className={`trade-mini-btn ${!freeform && layoutPreset === p ? "is-selected" : ""}`}
            onClick={() => {
              onSetFreeform?.(false);
              onSetLayoutPreset(p);
            }}
          >
            {t(
              p === "default" ? "Default" : p === "flipped" ? "Flipped" : "Pro",
            )}
          </button>
        ))}
        {onSetFreeform && (
          <button
            type="button"
            className={`trade-mini-btn ${freeform ? "is-selected" : ""}`}
            onClick={() => onSetFreeform(!freeform)}
          >
            {t("Freeform")}
          </button>
        )}
      </div>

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
