import { useCallback, useEffect, useRef, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { Check, Pause, Play, RefreshCw, RotateCcw, X } from "../../icons";
import {
  approveDeskTicket,
  closeDeskPosition,
  deskStatusLabel,
  formatCurrencyUSD,
  formatDecayStatus,
  formatDeskOutcome,
  formatPrice,
  getDeskState,
  markDeskPositions,
  rejectDeskTicket,
  runDeskCycle,
  setDeskControl,
  updateDeskLimits,
  type CycleResult,
  type DeskMode,
  type DeskRiskLimits,
  type DeskSnapshot,
  type LabScript,
} from "../../quantlab-desk";

const DEFAULT_LIMITS: DeskRiskLimits = {
  mode: "shadow",
  initialCapitalUsd: 100000,
  riskPerTradePct: 1,
  maxPositionPct: 20,
  maxOpenPositions: 3,
  maxDailyLossPct: 3,
  maxConsecutiveLosses: 3,
  cooldownHours: 4,
  maxSlippageBps: 5,
  feeBps: 5,
  minChartScore: 70,
  minRiskReward: 2,
  staleDataMaxAgeSec: 900,
  requirePmTap: true,
  requireFourGatePass: false,
};

export function TradeDeskTab({
  defaultVenue,
  defaultSymbol,
  defaultInterval,
  scripts,
  onDeskChanged,
}: {
  defaultVenue: string;
  defaultSymbol: string;
  defaultInterval: string;
  scripts: LabScript[];
  onDeskChanged?: (snap: DeskSnapshot) => void;
}) {
  const core = useCore();
  const { t } = useUI();

  const [desk, setDesk] = useState<DeskSnapshot | null>(null);
  const [limitsDraft, setLimitsDraft] =
    useState<DeskRiskLimits>(DEFAULT_LIMITS);
  const limitsDirtyRef = useRef(false);
  const [cycleMode, setCycleMode] = useState<DeskMode>("shadow");
  const [selectedScriptId, setSelectedScriptId] = useState(
    () =>
      scripts.find((s) => s.id === "ema-rsi-trend")?.id ??
      scripts[0]?.id ??
      "ema-rsi-trend",
  );
  const [symbol, setSymbol] = useState(defaultSymbol || "BTC");
  const [latestCycle, setLatestCycle] = useState<CycleResult | null>(null);
  const [confirmUnkill, setConfirmUnkill] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (scripts.length > 0 && !scripts.some((s) => s.id === selectedScriptId)) {
      setSelectedScriptId(
        scripts.find((s) => s.id === "ema-rsi-trend")?.id ?? scripts[0].id,
      );
    }
  }, [scripts, selectedScriptId]);

  const coreRef = useRef(core);
  coreRef.current = core;
  const onDeskChangedRef = useRef(onDeskChanged);
  onDeskChangedRef.current = onDeskChanged;

  const loadDesk = useCallback(async () => {
    const curCore = coreRef.current;
    if (curCore.mode !== "ready") return;
    try {
      const snap = await getDeskState(curCore);
      setDesk(snap);
      onDeskChangedRef.current?.(snap);
      if (!limitsDirtyRef.current) {
        setLimitsDraft(snap.limits);
        setCycleMode(snap.limits.mode === "paper" ? "paper" : "shadow");
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load paper desk"),
      );
    }
  }, [core.mode, core.request, t]);

  useEffect(() => {
    void loadDesk();
  }, [loadDesk]);

  async function onDeskControl(
    action: "pause" | "resume" | "kill" | "unkill" | "reset_paper",
  ) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      await setDeskControl(core, {
        action,
        confirm: action === "unkill" ? confirmUnkill : undefined,
        reason: `UI ${action}`,
      });
      if (action === "unkill") setConfirmUnkill("");
      if (action === "reset_paper") limitsDirtyRef.current = false;
      await loadDesk();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Desk control failed"));
    } finally {
      setBusy(false);
    }
  }

  async function onSaveLimits() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      const saved = await updateDeskLimits(core, limitsDraft);
      limitsDirtyRef.current = false;
      setLimitsDraft(saved);
      setCycleMode(saved.mode === "paper" ? "paper" : "shadow");
      await loadDesk();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to save limits"));
    } finally {
      setBusy(false);
    }
  }

  async function onRunCycle() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      const res = await runDeskCycle(core, {
        venue: defaultVenue || "hyperliquid",
        symbol,
        interval: defaultInterval || "1h",
        scriptId: selectedScriptId || "ema-rsi-trend",
        mode: cycleMode,
        limit: 120,
      });
      setLatestCycle(res);
      await loadDesk();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Desk cycle failed"));
    } finally {
      setBusy(false);
    }
  }

  async function onTicketDecision(id: string, approve: boolean) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      if (approve) {
        await approveDeskTicket(core, id);
      } else {
        await rejectDeskTicket(core, id, "Rejected in UI");
      }
      await loadDesk();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Ticket decision failed"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onMarkPositions() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      await markDeskPositions(core);
      await loadDesk();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Mark positions failed"));
    } finally {
      setBusy(false);
    }
  }

  async function onClosePosition(id: string) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      await closeDeskPosition(core, id, { reason: "MANUAL_CLOSE" });
      await loadDesk();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Close position failed"));
    } finally {
      setBusy(false);
    }
  }

  const pendingTickets = (desk?.tickets ?? []).filter(
    (tk) => tk.status === "PENDING_PM",
  );
  const openPositions = (desk?.positions ?? []).filter(
    (p) => p.status === "OPEN",
  );
  const halted = desk?.control.effectiveHalted ?? false;
  const killed =
    (desk?.control.killSwitchActive ?? false) ||
    (desk?.control.externalKillActive ?? false);

  return (
    <div className="trd-subview-scroll">
      {error && (
        <div className="trd-banner-error" role="alert">
          {error}
        </div>
      )}

      <div className="trd-kpi-grid">
        <div className="trd-kpi-tile">
          <span>{t("Equity")}</span>
          <strong className="mono">
            {desk ? formatCurrencyUSD(desk.account.equityUsd) : "—"}
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Cash")}</span>
          <strong className="mono">
            {desk ? formatCurrencyUSD(desk.account.cashUsd) : "—"}
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Realized PnL")}</span>
          <strong
            className={`mono ${(desk?.account.realizedPnlUsd ?? 0) >= 0 ? "wt-pos" : "wt-neg"}`}
          >
            {desk ? formatCurrencyUSD(desk.account.realizedPnlUsd) : "—"}
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Daily loss")}</span>
          <strong className="mono">
            {desk ? `${desk.account.dailyLossPct.toFixed(2)}%` : "—"}
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Open positions")}</span>
          <strong className="mono">{desk?.account.openPositions ?? 0}</strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Status")}</span>
          <strong>{t(formatDecayStatus(desk?.decay.status))}</strong>
        </div>
      </div>

      <div
        className={`trd-control-bar ${halted ? "is-halted" : ""}`}
        data-testid="desk-kill-bar"
      >
        <div className="trd-pane-title-row">
          <span
            className={`trd-status-text ${killed ? "wt-neg" : desk?.control.paused ? "subtle" : "wt-pos"}`}
          >
            {t(deskStatusLabel(desk?.control))}
          </span>
          {desk?.control.reason && (
            <span className="subtle">{desk.control.reason}</span>
          )}
        </div>

        <div className="trd-inline-actions">
          {!killed && (
            <>
              <button
                type="button"
                className="trade-mini-btn"
                disabled={busy || core.mode !== "ready"}
                onClick={() =>
                  void onDeskControl(desk?.control.paused ? "resume" : "pause")
                }
              >
                {desk?.control.paused ? (
                  <Play size={13} aria-hidden="true" />
                ) : (
                  <Pause size={13} aria-hidden="true" />
                )}
                <span>{t(desk?.control.paused ? "Resume" : "Pause")}</span>
              </button>
              <button
                type="button"
                className="trade-mini-btn trade-danger-btn"
                disabled={busy || core.mode !== "ready"}
                onClick={() => void onDeskControl("kill")}
              >
                <span>{t("Emergency stop")}</span>
              </button>
            </>
          )}

          {killed && (
            <>
              <input
                aria-label={t("Confirm")}
                className="trd-confirm-input"
                placeholder="CONFIRM"
                value={confirmUnkill}
                onChange={(e) => setConfirmUnkill(e.target.value)}
              />
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy}
                onClick={() => void onDeskControl("unkill")}
              >
                <span>{t("Resume trading")}</span>
              </button>
            </>
          )}

          <button
            type="button"
            className="trade-mini-btn"
            disabled={busy || core.mode !== "ready"}
            onClick={() => void onDeskControl("reset_paper")}
          >
            <RotateCcw size={13} aria-hidden="true" />
            <span>{t("Reset paper")}</span>
          </button>
        </div>
      </div>

      <section className="trd-pane-card" data-testid="desk-seat-roster">
        <div className="trd-pane-head">
          <div className="trd-pane-title-row">
            <h2>{t("Desk seats")}</h2>
            <span className="f-tab-count mono">{desk?.seats.length ?? 8}</span>
          </div>
        </div>
        <div className="trd-seats-grid">
          {(desk?.seats ?? []).map((seat) => {
            const art = latestCycle?.artifacts.find((a) => a.seat === seat.id);
            return (
              <article
                className={`trd-seat-card ${art ? "has-artifact" : ""}`}
                key={seat.id}
              >
                <div className="trd-pane-head">
                  <strong>{seat.title}</strong>
                  <span className="trade-source-pill">
                    {seat.canExecutePaper ? t("Paper only") : t("Read only")}
                  </span>
                </div>
                {art && (
                  <div className="subtle">
                    {`${t(formatDeskOutcome(art.verdict))}: ${art.summary}`}
                  </div>
                )}
              </article>
            );
          })}
        </div>
      </section>

      <div className="trd-two-col">
        <div className="trd-col-stack">
          <section className="trd-pane-card">
            <div className="trd-pane-head">
              <h2>{t("Risk limits")}</h2>
              <button
                type="button"
                className="trade-mini-btn"
                disabled={busy || core.mode !== "ready"}
                onClick={() => void onSaveLimits()}
              >
                {t("Save limits")}
              </button>
            </div>

            <div className="trd-field-grid">
              <label className="wt-field">
                <span>{t("Mode")}</span>
                <select
                  aria-label={t("Mode")}
                  value={limitsDraft.mode}
                  onChange={(e) => {
                    limitsDirtyRef.current = true;
                    setLimitsDraft((cur) => ({
                      ...cur,
                      mode: e.target.value as DeskMode,
                    }));
                  }}
                >
                  <option value="shadow">{t("Shadow")}</option>
                  <option value="paper">{t("Paper")}</option>
                </select>
              </label>
              <label className="wt-field">
                <span>{t("Risk per trade (%)")}</span>
                <input
                  aria-label={t("Risk per trade (%)")}
                  type="number"
                  step="0.1"
                  value={limitsDraft.riskPerTradePct}
                  onChange={(e) => {
                    limitsDirtyRef.current = true;
                    setLimitsDraft((cur) => ({
                      ...cur,
                      riskPerTradePct: Number(e.target.value) || 0,
                    }));
                  }}
                />
              </label>
              <label className="wt-field">
                <span>{t("Max daily loss (%)")}</span>
                <input
                  aria-label={t("Max daily loss (%)")}
                  type="number"
                  step="0.5"
                  value={limitsDraft.maxDailyLossPct}
                  onChange={(e) => {
                    limitsDirtyRef.current = true;
                    setLimitsDraft((cur) => ({
                      ...cur,
                      maxDailyLossPct: Number(e.target.value) || 0,
                    }));
                  }}
                />
              </label>
            </div>

            <div className="trd-inline-actions">
              <label className="trd-checkbox-inline">
                <input
                  type="checkbox"
                  checked={limitsDraft.requirePmTap}
                  onChange={(e) => {
                    limitsDirtyRef.current = true;
                    setLimitsDraft((cur) => ({
                      ...cur,
                      requirePmTap: e.target.checked,
                    }));
                  }}
                />
                <span>{t("Require approval")}</span>
              </label>
              <label className="trd-checkbox-inline">
                <input
                  type="checkbox"
                  checked={limitsDraft.requireFourGatePass}
                  onChange={(e) => {
                    limitsDirtyRef.current = true;
                    setLimitsDraft((cur) => ({
                      ...cur,
                      requireFourGatePass: e.target.checked,
                    }));
                  }}
                />
                <span>{t("Require validation")}</span>
              </label>
            </div>
          </section>

          <section className="trd-pane-card" data-testid="desk-tickets-list">
            <div className="trd-pane-head">
              <div className="trd-pane-title-row">
                <h2>{t("Pending tickets")}</h2>
                <span className="f-tab-count mono">
                  {pendingTickets.length}
                </span>
              </div>
            </div>
            {pendingTickets.length === 0 ? (
              <p className="subtle">{t("No pending tickets")}</p>
            ) : (
              <div className="wt-hairline-table">
                {pendingTickets.map((tk) => (
                  <div className="wt-hairline-row" key={tk.id}>
                    <div>
                      <strong className="mono">
                        {`${tk.symbol} ${t(tk.side === "buy" ? "Buy" : "Sell")} · ${tk.quantity} @ ${formatPrice(tk.entryPrice)}`}
                      </strong>
                      <div className="subtle mono">
                        {`${t("Stop")} ${formatPrice(tk.stopPrice)} · ${t("Target")} ${formatPrice(tk.targetPrice)} · ${t("Risk/Reward")} ${tk.riskReward.toFixed(2)}x`}
                      </div>
                    </div>
                    <div className="trd-inline-actions">
                      <button
                        type="button"
                        className="wt-btn-rose-sm"
                        disabled={busy}
                        onClick={() => void onTicketDecision(tk.id, true)}
                      >
                        <Check size={13} aria-hidden="true" />
                        <span>{t("Approve")}</span>
                      </button>
                      <button
                        type="button"
                        className="trade-mini-btn"
                        disabled={busy}
                        onClick={() => void onTicketDecision(tk.id, false)}
                      >
                        <X size={13} aria-hidden="true" />
                        <span>{t("Reject")}</span>
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </section>

          <section className="trd-pane-card" data-testid="desk-positions-list">
            <div className="trd-pane-head">
              <h2>{t("Open positions")}</h2>
              <button
                type="button"
                className="icon-button"
                aria-label={t("Mark")}
                title={t("Mark")}
                disabled={busy || core.mode !== "ready"}
                onClick={() => void onMarkPositions()}
              >
                <RefreshCw size={14} aria-hidden="true" />
              </button>
            </div>
            {openPositions.length === 0 ? (
              <p className="subtle">{t("No open positions")}</p>
            ) : (
              <div className="wt-hairline-table">
                {openPositions.map((p) => (
                  <div className="wt-hairline-row" key={p.id}>
                    <strong className="mono">
                      {`${p.symbol} ${t(p.side === "buy" ? "Buy" : "Sell")} · ${p.quantity} @ ${formatPrice(p.entryPrice)}`}
                    </strong>
                    <div className="trd-inline-actions">
                      <span
                        className={`mono ${p.unrealizedPnlUsd >= 0 ? "wt-pos" : "wt-neg"}`}
                      >
                        {formatCurrencyUSD(p.unrealizedPnlUsd)}
                      </span>
                      <button
                        type="button"
                        className="trade-mini-btn"
                        disabled={busy}
                        onClick={() => void onClosePosition(p.id)}
                      >
                        {t("Close")}
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </section>
        </div>

        <div className="trd-col-stack">
          <section className="trd-pane-card">
            <div className="trd-pane-head">
              <h2>{t("Cycle runner")}</h2>
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy || core.mode !== "ready"}
                onClick={() => void onRunCycle()}
              >
                <Play size={13} aria-hidden="true" />
                <span>{t("Run 8-Seat Cycle")}</span>
              </button>
            </div>
            <div className="trd-field-grid">
              <label className="wt-field">
                <span>{t("Cycle mode")}</span>
                <select
                  aria-label={t("Cycle mode")}
                  value={cycleMode}
                  onChange={(e) => setCycleMode(e.target.value as DeskMode)}
                >
                  <option value="shadow">{t("Shadow")}</option>
                  <option value="paper">{t("Paper")}</option>
                </select>
              </label>
              <label className="wt-field">
                <span>{t("Strategy")}</span>
                <select
                  aria-label={t("Strategy")}
                  value={selectedScriptId || "ema-rsi-trend"}
                  onChange={(e) => setSelectedScriptId(e.target.value)}
                >
                  {scripts.map((s) => (
                    <option key={s.id} value={s.id}>
                      {s.name}
                    </option>
                  ))}
                </select>
              </label>
              <label className="wt-field">
                <span>{t("Symbol")}</span>
                <input
                  aria-label={t("Symbol")}
                  value={symbol}
                  onChange={(e) => setSymbol(e.target.value.toUpperCase())}
                />
              </label>
            </div>

            {latestCycle && (
              <div className="trd-gate-card">
                <div className="trd-pane-head">
                  <strong>
                    {`${latestCycle.symbol} · ${t(latestCycle.mode === "paper" ? "Paper" : "Shadow")}`}
                  </strong>
                  <span className="trade-source-pill">
                    {t(formatDeskOutcome(latestCycle.finalStatus))}
                  </span>
                </div>
                <div className="subtle">{latestCycle.riskCheck.summary}</div>
              </div>
            )}
          </section>
        </div>
      </div>
    </div>
  );
}
