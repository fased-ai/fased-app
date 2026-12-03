import { useCallback, useEffect, useRef, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { CandlestickChart, Play, Plus, Shield, Trash2, Zap } from "../../icons";
import {
  buildEquityPolyline,
  deleteLabScript,
  formatScriptCategory,
  formatSignedPct,
  getLabRun,
  listLabRuns,
  listLabScripts,
  normalizeHistogramHeights,
  runLabBacktest,
  runLabValidation,
  saveLabScript,
  slugifyScriptId,
  type BacktestResult,
  type LabScript,
  type ValidationRunRecord,
  type ValidationRunSummary,
} from "../../quantlab-desk";
import { venueDisplayName } from "../../market-data";
import { TRIGGER_DRAFT_KEY, type TriggerDraftSeed } from "../../automation";

const SCRIPT_CATEGORIES = [
  "trend",
  "mean_reversion",
  "breakout",
  "volatility",
  "indicator",
] as const;

const STRATEGY_VENUES = [
  "hyperliquid",
  "binance",
  "bybit",
  "kraken",
  "solana",
] as const;

const DEFAULT_SCRIPT_SOURCE =
  'const ef = ema(close, 8);\nconst es = ema(close, 21);\nplot("EF", ef, "accent", "overlay");\nstrategy({ long: crossover(ef, es), exitLong: crossunder(ef, es), stopLossPct: 2.0 });';

export function TradeStrategiesTab({
  defaultVenue,
  defaultSymbol,
  defaultInterval,
  onScriptsChanged,
  onPlotOnChart,
  onOpenTasksTrigger,
}: {
  defaultVenue: string;
  defaultSymbol: string;
  defaultInterval: string;
  onScriptsChanged?: (scripts: LabScript[]) => void;
  onPlotOnChart: (
    venue: string,
    symbol: string,
    interval: string,
    scriptId: string,
  ) => void;
  onOpenTasksTrigger: () => void;
}) {
  const core = useCore();
  const { t } = useUI();

  const [scripts, setScripts] = useState<LabScript[]>([]);
  const [selectedScriptId, setSelectedScriptId] = useState("");
  const [scriptIdInput, setScriptIdInput] = useState("custom-ema-rsi");
  const [scriptNameInput, setScriptNameInput] = useState("Custom Strategy");
  const [scriptCatInput, setScriptCatInput] = useState("trend");
  const [scriptSourceInput, setScriptSourceInput] = useState(
    DEFAULT_SCRIPT_SOURCE,
  );

  const [venue, setVenue] = useState(defaultVenue || "hyperliquid");
  const [symbol, setSymbol] = useState(defaultSymbol || "BTC");
  const [interval, setInterval] = useState(defaultInterval || "1h");

  const [backtest, setBacktest] = useState<BacktestResult | null>(null);
  const [validationRun, setValidationRun] =
    useState<ValidationRunRecord | null>(null);
  const [recentRuns, setRecentRuns] = useState<ValidationRunSummary[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const selectScriptRecord = useCallback((s: LabScript) => {
    setSelectedScriptId(s.id);
    setScriptIdInput(s.id);
    setScriptNameInput(s.name);
    setScriptCatInput(s.category || "trend");
    setScriptSourceInput(s.source);
  }, []);

  const coreRef = useRef(core);
  coreRef.current = core;
  const selectedScriptIdRef = useRef(selectedScriptId);
  selectedScriptIdRef.current = selectedScriptId;
  const onScriptsChangedRef = useRef(onScriptsChanged);
  onScriptsChangedRef.current = onScriptsChanged;

  const loadLab = useCallback(async () => {
    const curCore = coreRef.current;
    if (curCore.mode !== "ready") return;
    try {
      const [scRes, runsRes] = await Promise.all([
        listLabScripts(curCore),
        listLabRuns(curCore, 12),
      ]);
      const list = scRes.scripts ?? [];
      setScripts(list);
      onScriptsChangedRef.current?.(list);
      setRecentRuns(runsRes.runs ?? []);
      if (list.length > 0 && !selectedScriptIdRef.current) {
        selectScriptRecord(
          list.find((s) => s.id === "ema-rsi-trend") ?? list[0],
        );
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load strategies"),
      );
    }
  }, [core.mode, core.request, selectScriptRecord, t]);

  useEffect(() => {
    void loadLab();
  }, [loadLab]);

  async function onSaveScript() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      const saved = await saveLabScript(core, {
        id: slugifyScriptId(scriptIdInput || scriptNameInput),
        name: scriptNameInput.trim() || "Custom Strategy",
        category: scriptCatInput,
        source: scriptSourceInput,
      });
      await loadLab();
      selectScriptRecord(saved);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to save script"));
    } finally {
      setBusy(false);
    }
  }

  async function onDeleteScript(id: string) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      await deleteLabScript(core, id);
      if (selectedScriptId === id) setSelectedScriptId("");
      await loadLab();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to delete script"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onRunBacktest() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      const report = await runLabBacktest(core, {
        source: scriptSourceInput,
        config: {
          venue,
          symbol,
          interval,
          limit: 120,
          initialCapital: 10000,
          feeBps: 5,
          slippageBps: 5,
        },
      });
      setBacktest(report);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Backtest failed"));
    } finally {
      setBusy(false);
    }
  }

  async function onRunValidation() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      const rec = await runLabValidation(core, {
        scriptId: selectedScriptId || slugifyScriptId(scriptIdInput),
        source: scriptSourceInput,
        config: {
          venue,
          symbol,
          interval,
          limit: 120,
          initialCapital: 10000,
          feeBps: 5,
          slippageBps: 5,
        },
      });
      setValidationRun(rec);
      const runsRes = await listLabRuns(core, 12);
      setRecentRuns(runsRes.runs ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Validation failed"));
    } finally {
      setBusy(false);
    }
  }

  async function onOpenRun(id: string) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      const rec = await getLabRun(core, id);
      setValidationRun(rec);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to open run"));
    } finally {
      setBusy(false);
    }
  }

  function handlePlot() {
    const activeScript =
      selectedScriptId || scriptIdInput.trim() || "ema-rsi-trend";
    onPlotOnChart(venue, symbol, interval, activeScript);
  }

  function handleCreateTrigger() {
    const activeScript =
      selectedScriptId || scriptIdInput.trim() || "ema-rsi-trend";
    const seed: TriggerDraftSeed = {
      kind: "fasedscript",
      name: `${scriptNameInput || activeScript} (${symbol})`.slice(0, 64),
      venue,
      symbol,
      interval,
      scriptId: activeScript,
    };
    try {
      sessionStorage.setItem(TRIGGER_DRAFT_KEY, JSON.stringify(seed));
    } catch {}
    onOpenTasksTrigger();
  }

  const equityPolyline = buildEquityPolyline(backtest?.equity ?? [], 360, 84);
  const g2Heights = normalizeHistogramHeights(
    validationRun?.report.gate2.histogram ?? [],
  );
  const g4Heights = normalizeHistogramHeights(
    validationRun?.report.gate4.histogram ?? [],
  );

  return (
    <div className="trd-subview-wrap">
      {error && (
        <div className="trd-banner-error" role="alert">
          {error}
        </div>
      )}

      <div className="trd-strat-shell">
        <aside className="trd-pane-card trd-strat-rail">
          <div className="trd-pane-head">
            <div className="trd-pane-title-row">
              <h2>{t("Strategies")}</h2>
              <span className="f-tab-count mono">{scripts.length}</span>
            </div>
            <button
              type="button"
              className="icon-button"
              aria-label={t("New script")}
              title={t("New script")}
              disabled={busy}
              onClick={() => {
                setSelectedScriptId("");
                setScriptIdInput("custom-script");
                setScriptNameInput("Custom Strategy");
                setScriptCatInput("trend");
                setScriptSourceInput(DEFAULT_SCRIPT_SOURCE);
              }}
            >
              <Plus size={14} aria-hidden="true" />
            </button>
          </div>

          <div className="trd-scroll-list">
            {scripts.map((s) => (
              <div
                key={s.id}
                className={`trd-list-row ${selectedScriptId === s.id ? "is-selected" : ""}`}
              >
                <button
                  type="button"
                  className="trd-row-title lab-row-title"
                  title={s.description || s.name}
                  onClick={() => selectScriptRecord(s)}
                >
                  {s.name}
                </button>
                <div className="trd-row-meta">
                  <span className="trade-source-pill">
                    {s.builtIn
                      ? t("Built-in")
                      : t(formatScriptCategory(s.category))}
                  </span>
                  {!s.builtIn && (
                    <button
                      type="button"
                      className="icon-button"
                      aria-label={`${t("Delete")} ${s.name}`}
                      disabled={busy}
                      onClick={() => void onDeleteScript(s.id)}
                    >
                      <Trash2 size={13} aria-hidden="true" />
                    </button>
                  )}
                </div>
              </div>
            ))}
          </div>
        </aside>

        <section className="trd-pane-card trd-strat-editor">
          <div className="trd-pane-head">
            <h2>{t("Script editor")}</h2>
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={busy || core.mode !== "ready"}
              onClick={() => void onSaveScript()}
            >
              {t("Save script")}
            </button>
          </div>

          <div className="trd-field-grid">
            <label className="wt-field">
              <span>{t("Script ID")}</span>
              <input
                aria-label={t("Script ID")}
                value={scriptIdInput}
                onChange={(e) => setScriptIdInput(e.target.value)}
              />
            </label>
            <label className="wt-field">
              <span>{t("Name")}</span>
              <input
                aria-label={t("Name")}
                value={scriptNameInput}
                onChange={(e) => setScriptNameInput(e.target.value)}
              />
            </label>
            <label className="wt-field">
              <span>{t("Category")}</span>
              <select
                aria-label={t("Category")}
                value={scriptCatInput}
                onChange={(e) => setScriptCatInput(e.target.value)}
              >
                {SCRIPT_CATEGORIES.map((cat) => (
                  <option key={cat} value={cat}>
                    {t(formatScriptCategory(cat))}
                  </option>
                ))}
              </select>
            </label>
          </div>

          <label className="wt-field trd-code-field">
            <span>{t("Source code")}</span>
            <textarea
              aria-label={t("Source code")}
              className="trd-code-editor"
              value={scriptSourceInput}
              onChange={(e) => setScriptSourceInput(e.target.value)}
            />
          </label>
        </section>

        <section className="trd-pane-card trd-strat-validation">
          <div className="trd-pane-head">
            <h2>{t("Validation")}</h2>
            <div className="trd-inline-actions">
              <button
                type="button"
                className="trade-mini-btn"
                disabled={busy || core.mode !== "ready"}
                onClick={() => void onRunBacktest()}
              >
                <Play size={13} aria-hidden="true" />
                <span>{t("Run backtest")}</span>
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy || core.mode !== "ready"}
                onClick={() => void onRunValidation()}
              >
                <Shield size={13} aria-hidden="true" />
                <span>{t("Validate strategy")}</span>
              </button>
            </div>
          </div>

          <div className="trd-field-grid">
            <label className="wt-field">
              <span>{t("Venue")}</span>
              <select
                aria-label={t("Venue")}
                value={venue}
                onChange={(e) => setVenue(e.target.value)}
              >
                {STRATEGY_VENUES.map((v) => (
                  <option key={v} value={v}>
                    {venueDisplayName(v)}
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
            <label className="wt-field">
              <span>{t("Interval")}</span>
              <select
                aria-label={t("Interval")}
                value={interval}
                onChange={(e) => setInterval(e.target.value)}
              >
                {["1m", "5m", "15m", "1h", "4h", "1d"].map((iv) => (
                  <option key={iv} value={iv}>
                    {iv}
                  </option>
                ))}
              </select>
            </label>
          </div>

          <div className="trd-inline-actions">
            <button
              type="button"
              className="trade-mini-btn"
              onClick={handlePlot}
            >
              <CandlestickChart size={13} aria-hidden="true" />
              <span>{t("Plot on chart")}</span>
            </button>
            <button
              type="button"
              className="trade-mini-btn"
              onClick={handleCreateTrigger}
            >
              <Zap size={13} aria-hidden="true" />
              <span>{t("Create trigger")}</span>
            </button>
          </div>

          {backtest && (
            <div
              className="trd-results-block"
              data-testid="lab-backtest-metrics"
            >
              <div className="trd-kpi-grid">
                <div className="trd-kpi-tile">
                  <span>{t("Return")}</span>
                  <strong
                    className={`mono ${backtest.metrics.totalReturnPct >= 0 ? "wt-pos" : "wt-neg"}`}
                  >
                    {formatSignedPct(backtest.metrics.totalReturnPct)}
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("Sharpe")}</span>
                  <strong className="mono">
                    {backtest.metrics.annualizedSharpe.toFixed(2)}
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("Max DD")}</span>
                  <strong className="mono">
                    {backtest.metrics.maxDrawdownPct.toFixed(2)}%
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("Win rate")}</span>
                  <strong className="mono">
                    {backtest.metrics.winRatePct.toFixed(1)}%
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("Trades")}</span>
                  <strong className="mono">
                    {backtest.metrics.tradeCount}
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("Profit factor")}</span>
                  <strong className="mono">
                    {backtest.metrics.profitFactor.toFixed(2)}
                  </strong>
                </div>
              </div>
              {equityPolyline && (
                <div className="trd-chart-frame">
                  <svg
                    className="trd-equity-svg"
                    viewBox="0 0 360 84"
                    role="img"
                    aria-label={t("Equity curve")}
                  >
                    <polyline
                      className="lab-equity-line trd-equity-line"
                      points={equityPolyline}
                    />
                  </svg>
                </div>
              )}
            </div>
          )}

          {validationRun && (
            <div className="trd-results-block" data-testid="lab-four-gate">
              <div className="trd-pane-head">
                <strong>
                  {`${t("Grade")} ${validationRun.report.grade} (${validationRun.report.gatesPassed}/4)`}
                </strong>
                <span
                  className={`trd-status-text ${validationRun.report.promotionReady ? "wt-pos" : "subtle"}`}
                >
                  {validationRun.report.promotionReady
                    ? t("Paper ready")
                    : t("Needs review")}
                </span>
              </div>

              <div className="trd-gates-grid">
                <div className="trd-gate-card">
                  <div className="trd-pane-head">
                    <strong>{t("Gate 1: Plateau")}</strong>
                    <span
                      className={`mono ${validationRun.report.gate1.passed ? "wt-pos" : "wt-neg"}`}
                    >
                      {`${validationRun.report.gate1.passingCells}/${validationRun.report.gate1.testedCells}`}
                    </span>
                  </div>
                  <div className="trd-plateau-grid">
                    {validationRun.report.gate1.cells
                      .slice(0, 12)
                      .map((cell, i) => (
                        <span
                          key={i}
                          className={`trd-plateau-cell mono ${cell.passed ? "is-pass" : "is-fail"}`}
                        >
                          {cell.sharpe.toFixed(1)}
                        </span>
                      ))}
                  </div>
                </div>

                <div className="trd-gate-card">
                  <div className="trd-pane-head">
                    <strong>{t("Gate 2: Permutation")}</strong>
                    <span
                      className={`mono ${validationRun.report.gate2.passed ? "wt-pos" : "wt-neg"}`}
                    >
                      {`p=${validationRun.report.gate2.pValue.toFixed(3)}`}
                    </span>
                  </div>
                  <div className="subtle mono">
                    {`${validationRun.report.gate2.iterations}x · beat=${validationRun.report.gate2.beatCount}`}
                  </div>
                  <div className="lab-histogram trd-histogram">
                    {g2Heights.map((h, i) => (
                      <div
                        key={i}
                        className="trd-hist-bar"
                        style={{ height: `${Math.max(4, h)}%` }}
                      />
                    ))}
                  </div>
                </div>

                <div className="trd-gate-card">
                  <div className="trd-pane-head">
                    <strong>{t("Gate 3: Walk-Forward")}</strong>
                    <span
                      className={`mono ${validationRun.report.gate3.passed ? "wt-pos" : "wt-neg"}`}
                    >
                      {`OOS ${validationRun.report.gate3.oosSharpe.toFixed(2)}`}
                    </span>
                  </div>
                  <div className="subtle mono">
                    {`Holdout ${validationRun.report.gate3.holdoutSharpe.toFixed(2)} · ${validationRun.report.gate3.holdoutTrades} ${t("Trades")}`}
                  </div>
                </div>

                <div className="trd-gate-card">
                  <div className="trd-pane-head">
                    <strong>{t("Gate 4: WF Permutation")}</strong>
                    <span
                      className={`mono ${validationRun.report.gate4.passed ? "wt-pos" : "wt-neg"}`}
                    >
                      {`p=${validationRun.report.gate4.pValue.toFixed(3)}`}
                    </span>
                  </div>
                  <div className="subtle mono">
                    {`${validationRun.report.gate4.iterations}x · beat=${validationRun.report.gate4.beatCount}`}
                  </div>
                  <div className="lab-histogram trd-histogram">
                    {g4Heights.map((h, i) => (
                      <div
                        key={i}
                        className="trd-hist-bar"
                        style={{ height: `${Math.max(4, h)}%` }}
                      />
                    ))}
                  </div>
                </div>
              </div>
            </div>
          )}

          {recentRuns.length > 0 && (
            <div className="trd-results-block">
              <span className="trd-section-label">{t("Recent runs")}</span>
              <div className="wt-hairline-table">
                {recentRuns.slice(0, 5).map((r) => (
                  <button
                    key={r.id}
                    type="button"
                    className="wt-hairline-row trd-run-btn"
                    onClick={() => void onOpenRun(r.id)}
                  >
                    <strong>{`${r.scriptName} · ${r.symbol} ${r.interval}`}</strong>
                    <span className="trade-source-pill mono">
                      {`${r.grade} (${r.gatesPassed}/4)`}
                    </span>
                  </button>
                ))}
              </div>
            </div>
          )}
        </section>
      </div>
    </div>
  );
}
