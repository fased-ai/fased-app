import { useMemo, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { Check, Play } from "../../icons";

import {
  buildEquityPolyline,
  formatSignedPct,
  normalizeHistogramHeights,
  runLabMonteCarlo,
  runLabWalkForward,
  type MonteCarloFanPoint,
  type MonteCarloMethod,
  type MonteCarloResult,
  type ValidationRunRecord,
  type WalkForwardMode,
  type WalkForwardObjective,
  type WalkForwardResult,
} from "../../quantlab-desk";

import type { BacktestConfig } from "../../quantlab-desk";
function formatDateShort(sec: number): string {
  if (!Number.isFinite(sec) || sec <= 0) return "—";
  return new Date(sec * 1000).toISOString().slice(5, 10);
}

type MonteCarloFanGeometry = {
  outerBand: string;
  innerBand: string;
  medianLine: string;
  actualLine: string;
  capitalY: number;
  ruinY: number;
  minEq: number;
  maxEq: number;
};

function buildMonteCarloFanGeometry(
  bands: MonteCarloFanPoint[],
  initialCapital: number,
  ruinThresholdPct: number,
  width = 360,
  height = 124,
): MonteCarloFanGeometry | null {
  if (!bands || bands.length < 2) return null;
  const padX = 6;
  const padY = 8;
  const ruinEq = initialCapital * Math.max(0, 1 - ruinThresholdPct / 100);
  let minEq = initialCapital;
  let maxEq = initialCapital;
  for (const pt of bands) {
    for (const v of [pt.p5, pt.p25, pt.p50, pt.p75, pt.p95, pt.actual]) {
      if (Number.isFinite(v)) {
        if (v < minEq) minEq = v;
        if (v > maxEq) maxEq = v;
      }
    }
  }
  const padVal = Math.max(initialCapital * 0.005, (maxEq - minEq) * 0.08);
  minEq -= padVal;
  maxEq += padVal;
  const span = Math.max(1e-6, maxEq - minEq);
  const toX = (idx: number) =>
    padX + (idx / Math.max(1, bands.length - 1)) * (width - padX * 2);
  const toY = (val: number) =>
    padY + (1 - (val - minEq) / span) * (height - padY * 2);

  const outerTop = bands.map(
    (pt, i) => `${toX(i).toFixed(1)},${toY(pt.p95).toFixed(1)}`,
  );
  const outerBot = [...bands].reverse().map((pt, revIdx) => {
    const i = bands.length - 1 - revIdx;
    return `${toX(i).toFixed(1)},${toY(pt.p5).toFixed(1)}`;
  });
  const innerTop = bands.map(
    (pt, i) => `${toX(i).toFixed(1)},${toY(pt.p75).toFixed(1)}`,
  );
  const innerBot = [...bands].reverse().map((pt, revIdx) => {
    const i = bands.length - 1 - revIdx;
    return `${toX(i).toFixed(1)},${toY(pt.p25).toFixed(1)}`;
  });

  return {
    outerBand: [...outerTop, ...outerBot].join(" "),
    innerBand: [...innerTop, ...innerBot].join(" "),
    medianLine: bands
      .map((pt, i) => `${toX(i).toFixed(1)},${toY(pt.p50).toFixed(1)}`)
      .join(" "),
    actualLine: bands
      .map((pt, i) => `${toX(i).toFixed(1)},${toY(pt.actual).toFixed(1)}`)
      .join(" "),
    capitalY: toY(initialCapital),
    ruinY: ruinEq >= minEq ? toY(ruinEq) : -1,
    minEq,
    maxEq,
  };
}

export function StrategyStudies({
  valTab,
  validationRun,
  busy,
  setBusy,
  setError,
  request,
  initialCapital,
  handleApplyParams,
}: {
  valTab: "backtest" | "four_gate" | "walk_forward" | "monte_carlo";
  validationRun: ValidationRunRecord | null;
  busy: boolean;
  setBusy: (busy: boolean) => void;
  setError: (error: string) => void;
  request: () => { scriptId: string; source: string; config: BacktestConfig };
  initialCapital: number;
  handleApplyParams: (params: Record<string, number>) => void;
}) {
  const core = useCore();
  const { t } = useUI();
  const [wfFolds, setWfFolds] = useState(5);
  const [wfTrainRatio, setWfTrainRatio] = useState(70);
  const [wfMode, setWfMode] = useState<WalkForwardMode>("expanding");
  const [wfObjective, setWfObjective] =
    useState<WalkForwardObjective>("sharpe");
  const [wfResult, setWfResult] = useState<WalkForwardResult | null>(null);
  const [mcIters, setMcIters] = useState(1000);
  const [mcMethod, setMcMethod] = useState<MonteCarloMethod>("iid_bootstrap");
  const [mcBlockSize, setMcBlockSize] = useState(4);
  const [mcRuinPct, setMcRuinPct] = useState(50);
  const [mcSeed, setMcSeed] = useState(42);
  const [mcResult, setMcResult] = useState<MonteCarloResult | null>(null);
  async function onRunWalkForward() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");

    try {
      const res = await runLabWalkForward(core, {
        ...request(),
        folds: wfFolds,
        trainRatio: wfTrainRatio / 100,
        mode: wfMode,
        objective: wfObjective,
      });
      setWfResult(res);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Walk-forward study failed"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onRunMonteCarlo() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");

    try {
      const res = await runLabMonteCarlo(core, {
        ...request(),
        iterations: mcIters,
        method: mcMethod,
        blockSize: mcBlockSize,
        ruinThresholdPct: mcRuinPct,
        seed: mcSeed,
      });
      setMcResult(res);
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("Monte Carlo stress test failed"),
      );
    } finally {
      setBusy(false);
    }
  }

  const wfEquityPolyline = buildEquityPolyline(
    wfResult?.stitchedEquity ?? [],
    360,
    84,
  );
  const mcFan = useMemo(
    () =>
      mcResult
        ? buildMonteCarloFanGeometry(
            mcResult.equityBands ?? [],
            mcResult.initialCapital || initialCapital,
            mcResult.ruinThresholdPct || mcRuinPct,
            360,
            124,
          )
        : null,
    [mcResult, initialCapital, mcRuinPct],
  );
  const mcHistHeights = normalizeHistogramHeights(
    mcResult?.returnHistogram ?? [],
  );
  const g2Heights = normalizeHistogramHeights(
    validationRun?.report.gate2.histogram ?? [],
  );
  const g4Heights = normalizeHistogramHeights(
    validationRun?.report.gate4.histogram ?? [],
  );

  return (
    <>
      {valTab === "four_gate" && validationRun && (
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
                <div className="trd-inline-actions">
                  <span
                    className={`mono ${validationRun.report.gate1.passed ? "wt-pos" : "wt-neg"}`}
                  >
                    {`${validationRun.report.gate1.passingCells}/${validationRun.report.gate1.testedCells}`}
                  </span>
                  {Object.keys(validationRun.report.gate1.bestParams ?? {})
                    .length > 0 && (
                    <button
                      type="button"
                      className="trade-mini-btn"
                      data-testid="lab-apply-best-params"
                      onClick={() =>
                        handleApplyParams(validationRun.report.gate1.bestParams)
                      }
                    >
                      {t("Apply best params")}
                    </button>
                  )}
                </div>
              </div>
              {validationRun.report.gate1.axisX &&
              validationRun.report.gate1.axisY &&
              validationRun.report.gate1.xValues &&
              validationRun.report.gate1.yValues ? (
                <div
                  className="trd-heatmap-wrap"
                  data-testid="lab-gate1-heatmap"
                >
                  <table className="trd-heatmap-table">
                    <thead>
                      <tr>
                        <th className="mono">{`${validationRun.report.gate1.axisY}\\${validationRun.report.gate1.axisX}`}</th>
                        {validationRun.report.gate1.xValues.map((x) => (
                          <th key={x} className="mono">
                            {x}
                          </th>
                        ))}
                      </tr>
                    </thead>
                    <tbody>
                      {validationRun.report.gate1.yValues.map((y) => (
                        <tr key={y}>
                          <th className="mono">{y}</th>
                          {validationRun.report.gate1.xValues!.map((x) => {
                            const ax = validationRun.report.gate1.axisX!;
                            const ay = validationRun.report.gate1.axisY!;
                            const cell = validationRun.report.gate1.cells.find(
                              (c) => c.params[ax] === x && c.params[ay] === y,
                            );
                            if (!cell) {
                              return (
                                <td key={x} className="mono subtle">
                                  —
                                </td>
                              );
                            }
                            return (
                              <td key={x}>
                                <button
                                  type="button"
                                  className={`trd-plateau-cell trd-heatmap-btn mono ${cell.passed ? "is-pass" : "is-fail"}`}
                                  title={Object.entries(cell.params)
                                    .map(([k, v]) => `${k}=${v}`)
                                    .join(", ")}
                                  onClick={() => handleApplyParams(cell.params)}
                                >
                                  {cell.sharpe.toFixed(1)}
                                </button>
                              </td>
                            );
                          })}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              ) : (
                <div
                  className="trd-plateau-grid"
                  data-testid="lab-gate1-heatmap"
                >
                  {validationRun.report.gate1.cells.map((cell, i) => (
                    <button
                      key={i}
                      type="button"
                      className={`trd-plateau-cell trd-heatmap-btn mono ${cell.passed ? "is-pass" : "is-fail"}`}
                      title={Object.entries(cell.params)
                        .map(([k, v]) => `${k}=${v}`)
                        .join(", ")}
                      onClick={() => handleApplyParams(cell.params)}
                    >
                      {cell.sharpe.toFixed(1)}
                    </button>
                  ))}
                </div>
              )}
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

      {valTab === "walk_forward" && (
        <div className="trd-results-block" data-testid="lab-walk-forward-pane">
          <div className="trd-config-grid">
            <label className="wt-field">
              <span>{t("Folds")}</span>
              <input
                type="number"
                min={2}
                max={12}
                step={1}
                aria-label={t("Folds")}
                data-testid="wf-folds-input"
                value={wfFolds}
                onChange={(e) =>
                  setWfFolds(
                    Math.min(12, Math.max(2, Number(e.target.value) || 5)),
                  )
                }
              />
            </label>
            <label className="wt-field">
              <span>{t("Train %")}</span>
              <input
                type="number"
                min={40}
                max={85}
                step={5}
                aria-label={t("Train %")}
                data-testid="wf-train-ratio-input"
                value={wfTrainRatio}
                onChange={(e) =>
                  setWfTrainRatio(
                    Math.min(85, Math.max(40, Number(e.target.value) || 70)),
                  )
                }
              />
            </label>
            <label className="wt-field">
              <span>{t("Window")}</span>
              <select
                aria-label={t("Window")}
                data-testid="wf-mode-select"
                value={wfMode}
                onChange={(e) => setWfMode(e.target.value as WalkForwardMode)}
              >
                <option value="expanding">{t("Expanding")}</option>
                <option value="rolling">{t("Rolling")}</option>
              </select>
            </label>
            <label className="wt-field">
              <span>{t("Objective")}</span>
              <select
                aria-label={t("Objective")}
                data-testid="wf-objective-select"
                value={wfObjective}
                onChange={(e) =>
                  setWfObjective(e.target.value as WalkForwardObjective)
                }
              >
                <option value="sharpe">{t("Sharpe")}</option>
                <option value="return">{t("Return")}</option>
                <option value="profit_factor">{t("Profit factor")}</option>
                <option value="calmar">{t("Calmar")}</option>
              </select>
            </label>
          </div>

          <div className="trd-inline-actions">
            <button
              type="button"
              className="wt-btn-rose-sm"
              data-testid="wf-run-btn"
              disabled={busy || core.mode !== "ready"}
              onClick={() => void onRunWalkForward()}
            >
              <Play size={13} aria-hidden="true" />
              <span>{t("Run Walk-Forward")}</span>
            </button>
            {wfResult &&
              Object.keys(wfResult.recommendedParams ?? {}).length > 0 && (
                <button
                  type="button"
                  className="trade-mini-btn"
                  data-testid="wf-apply-params-btn"
                  onClick={() => handleApplyParams(wfResult.recommendedParams)}
                >
                  <Check size={13} aria-hidden="true" />
                  <span>{t("Apply params")}</span>
                </button>
              )}
          </div>

          {wfResult && (
            <div
              className="trd-results-block"
              data-testid="lab-walk-forward-results"
            >
              <div className="trd-pane-head">
                <strong
                  className={
                    wfResult.verdict === "ROBUST"
                      ? "wt-pos"
                      : wfResult.verdict === "OVERFIT"
                        ? "wt-neg"
                        : ""
                  }
                >
                  {`${t("Verdict")}: ${wfResult.verdict}`}
                </strong>
                <span className="subtle mono">
                  {`${wfResult.foldsCount} ${t("Folds")} · ${wfResult.durationMs}ms`}
                </span>
              </div>

              <div className="trd-kpi-grid">
                <div className="trd-kpi-tile">
                  <span>{t("Stability")}</span>
                  <strong className="mono">
                    {`${wfResult.stabilityScore.toFixed(0)}/100`}
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("OOS Efficiency")}</span>
                  <strong className="mono">
                    {`${(wfResult.oosEfficiencyRatio * 100).toFixed(0)}%`}
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("Positive folds")}</span>
                  <strong className="mono">
                    {`${wfResult.positiveFoldsPct.toFixed(0)}%`}
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("Stitched return")}</span>
                  <strong
                    className={`mono ${wfResult.stitchedMetrics.totalReturnPct >= 0 ? "wt-pos" : "wt-neg"}`}
                  >
                    {formatSignedPct(wfResult.stitchedMetrics.totalReturnPct)}
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("OOS Sharpe")}</span>
                  <strong className="mono">
                    {wfResult.stitchedMetrics.annualizedSharpe.toFixed(2)}
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("Max DD")}</span>
                  <strong className="mono">
                    {`${wfResult.stitchedMetrics.maxDrawdownPct.toFixed(2)}%`}
                  </strong>
                </div>
              </div>

              {wfEquityPolyline && (
                <div className="trd-chart-frame">
                  <div className="trd-pane-head">
                    <span className="subtle mono">
                      {`${t("Stitched OOS equity")} · IS ${wfResult.avgIsSharpe.toFixed(2)} → OOS ${wfResult.avgOosSharpe.toFixed(2)}`}
                    </span>
                  </div>
                  <svg
                    className="trd-equity-svg"
                    viewBox="0 0 360 84"
                    role="img"
                    aria-label={t("Stitched OOS equity")}
                  >
                    <polyline
                      className="lab-equity-line trd-equity-line"
                      points={wfEquityPolyline}
                    />
                  </svg>
                </div>
              )}

              {wfResult.warnings && wfResult.warnings.length > 0 && (
                <div className="trd-stress-warnings subtle">
                  {wfResult.warnings.map((w, i) => (
                    <div key={i}>{w}</div>
                  ))}
                </div>
              )}

              {wfResult.folds.length > 0 && (
                <div
                  className="trd-trades-wrap"
                  data-testid="lab-wf-folds-table"
                >
                  <table className="trd-trades-table">
                    <thead>
                      <tr>
                        <th>{t("Fold")}</th>
                        <th>{t("OOS window")}</th>
                        <th>{t("IS Sharpe")}</th>
                        <th>{t("OOS Sharpe")}</th>
                        <th>{t("OOS Return")}</th>
                        <th>{t("Max DD")}</th>
                        <th>{t("Trades")}</th>
                        <th>{t("Params")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {wfResult.folds.map((f) => {
                        const paramText = Object.entries(f.bestParams ?? {})
                          .map(([k, v]) => `${k}=${v}`)
                          .join(" ");
                        return (
                          <tr key={f.fold}>
                            <td className="mono">{`#${f.fold}`}</td>
                            <td className="mono">
                              {`${formatDateShort(f.testStartSec)}–${formatDateShort(f.testEndSec)}`}
                            </td>
                            <td className="mono">
                              {f.trainMetrics.annualizedSharpe.toFixed(2)}
                            </td>
                            <td
                              className={`mono ${f.oosSharpe >= 0 ? "wt-pos" : "wt-neg"}`}
                            >
                              {f.oosSharpe.toFixed(2)}
                            </td>
                            <td
                              className={`mono ${f.oosReturnPct >= 0 ? "wt-pos" : "wt-neg"}`}
                            >
                              {formatSignedPct(f.oosReturnPct)}
                            </td>
                            <td className="mono">
                              {`${f.oosMaxDrawdownPct.toFixed(1)}%`}
                            </td>
                            <td className="mono">{f.oosTrades}</td>
                            <td className="mono">{paramText || "—"}</td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          )}
        </div>
      )}

      {valTab === "monte_carlo" && (
        <div className="trd-results-block" data-testid="lab-monte-carlo-pane">
          <div className="trd-config-grid">
            <label className="wt-field">
              <span>{t("Iterations")}</span>
              <select
                aria-label={t("Iterations")}
                data-testid="mc-iters-select"
                value={mcIters}
                onChange={(e) => setMcIters(Number(e.target.value) || 1000)}
              >
                {[250, 500, 1000, 2000, 5000].map((n) => (
                  <option key={n} value={n}>
                    {n}
                  </option>
                ))}
              </select>
            </label>
            <label className="wt-field">
              <span>{t("Resampling")}</span>
              <select
                aria-label={t("Resampling")}
                data-testid="mc-method-select"
                value={mcMethod}
                onChange={(e) =>
                  setMcMethod(e.target.value as MonteCarloMethod)
                }
              >
                <option value="iid_bootstrap">{t("IID Bootstrap")}</option>
                <option value="block_bootstrap">{t("Block Bootstrap")}</option>
                <option value="shuffle">{t("Trade Shuffle")}</option>
              </select>
            </label>
            {mcMethod === "block_bootstrap" && (
              <label className="wt-field">
                <span>{t("Block size")}</span>
                <input
                  type="number"
                  min={2}
                  max={20}
                  step={1}
                  aria-label={t("Block size")}
                  value={mcBlockSize}
                  onChange={(e) =>
                    setMcBlockSize(
                      Math.min(20, Math.max(2, Number(e.target.value) || 4)),
                    )
                  }
                />
              </label>
            )}
            <label className="wt-field">
              <span>{t("Ruin DD %")}</span>
              <input
                type="number"
                min={10}
                max={95}
                step={5}
                aria-label={t("Ruin DD %")}
                data-testid="mc-ruin-input"
                value={mcRuinPct}
                onChange={(e) =>
                  setMcRuinPct(
                    Math.min(95, Math.max(10, Number(e.target.value) || 50)),
                  )
                }
              />
            </label>
            <label className="wt-field">
              <span>{t("Seed")}</span>
              <input
                type="number"
                min={1}
                step={1}
                aria-label={t("Seed")}
                value={mcSeed}
                onChange={(e) =>
                  setMcSeed(Math.max(1, Number(e.target.value) || 42))
                }
              />
            </label>
          </div>

          <div className="trd-inline-actions">
            <button
              type="button"
              className="wt-btn-rose-sm"
              data-testid="mc-run-btn"
              disabled={busy || core.mode !== "ready"}
              onClick={() => void onRunMonteCarlo()}
            >
              <Play size={13} aria-hidden="true" />
              <span>{t("Run Monte Carlo")}</span>
            </button>
          </div>

          {mcResult && (
            <div
              className="trd-results-block"
              data-testid="lab-monte-carlo-results"
            >
              <div className="trd-pane-head">
                <strong
                  className={
                    mcResult.verdict === "RESILIENT"
                      ? "wt-pos"
                      : mcResult.verdict === "FRAGILE"
                        ? "wt-neg"
                        : ""
                  }
                >
                  {`${t("Verdict")}: ${mcResult.verdict}`}
                </strong>
                <span className="subtle mono">
                  {`${mcResult.iterations}x · ${mcResult.tradeCount} ${t("Trades")} · ${mcResult.durationMs}ms`}
                </span>
              </div>

              <div className="trd-kpi-grid">
                <div className="trd-kpi-tile">
                  <span>{t("Median return")}</span>
                  <strong
                    className={`mono ${mcResult.totalReturnPct.p50 >= 0 ? "wt-pos" : "wt-neg"}`}
                  >
                    {formatSignedPct(mcResult.totalReturnPct.p50)}
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("P5 tail")}</span>
                  <strong
                    className={`mono ${mcResult.totalReturnPct.p5 >= 0 ? "wt-pos" : "wt-neg"}`}
                  >
                    {formatSignedPct(mcResult.totalReturnPct.p5)}
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("Median DD")}</span>
                  <strong className="mono">
                    {`${mcResult.maxDrawdownPct.p50.toFixed(1)}%`}
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("P95 DD")}</span>
                  <strong className="mono wt-neg">
                    {`${mcResult.maxDrawdownPct.p95.toFixed(1)}%`}
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("Profitable paths")}</span>
                  <strong className="mono">
                    {`${mcResult.profitablePathsPct.toFixed(1)}%`}
                  </strong>
                </div>
                <div className="trd-kpi-tile">
                  <span>{t("Prob. of ruin")}</span>
                  <strong
                    className={`mono ${mcResult.probabilityOfRuinPct >= 10 ? "wt-neg" : "wt-pos"}`}
                  >
                    {`${mcResult.probabilityOfRuinPct.toFixed(1)}%`}
                  </strong>
                </div>
              </div>

              {mcFan && (
                <div className="trd-chart-frame">
                  <div className="trd-pane-head">
                    <span className="subtle mono">
                      {t("Equity fan chart (P5–P95 / P25–P75 / P50)")}
                    </span>
                    <span className="subtle mono">
                      {`$${Math.round(mcResult.finalEquity.p5).toLocaleString()} – $${Math.round(mcResult.finalEquity.p95).toLocaleString()}`}
                    </span>
                  </div>
                  <svg
                    className="trd-mc-fan-svg"
                    viewBox="0 0 360 124"
                    preserveAspectRatio="none"
                    role="img"
                    aria-label={t("Monte Carlo equity fan")}
                    data-testid="lab-mc-fan-svg"
                  >
                    <line
                      x1="6"
                      x2="354"
                      y1={mcFan.capitalY}
                      y2={mcFan.capitalY}
                      className="trd-mc-ref-line"
                    />
                    {mcFan.ruinY >= 0 && (
                      <line
                        x1="6"
                        x2="354"
                        y1={mcFan.ruinY}
                        y2={mcFan.ruinY}
                        className="trd-mc-ruin-line"
                      />
                    )}
                    <polygon
                      points={mcFan.outerBand}
                      className="trd-mc-band-outer"
                    />
                    <polygon
                      points={mcFan.innerBand}
                      className="trd-mc-band-inner"
                    />
                    <polyline
                      points={mcFan.medianLine}
                      className="trd-mc-median-line"
                    />
                    <polyline
                      points={mcFan.actualLine}
                      className="trd-mc-actual-line"
                    />
                  </svg>
                </div>
              )}

              {mcResult.warnings && mcResult.warnings.length > 0 && (
                <div className="trd-stress-warnings subtle">
                  {mcResult.warnings.map((w, i) => (
                    <div key={i}>{w}</div>
                  ))}
                </div>
              )}

              <div className="trd-gates-grid">
                {mcResult.drawdownBreaches &&
                  mcResult.drawdownBreaches.length > 0 && (
                    <div className="trd-gate-card">
                      <div className="trd-pane-head">
                        <strong>{t("Drawdown breach odds")}</strong>
                      </div>
                      <div
                        className="trd-dd-breach-list"
                        data-testid="lab-mc-dd-breaches"
                      >
                        {mcResult.drawdownBreaches.map((b) => (
                          <div
                            key={b.thresholdPct}
                            className="trd-dd-breach-row"
                          >
                            <span className="mono">
                              {`>= ${b.thresholdPct.toFixed(0)}%`}
                            </span>
                            <div className="trd-dd-breach-track">
                              <div
                                className="trd-dd-breach-bar"
                                style={{
                                  width: `${Math.min(100, Math.max(0, b.probabilityPct))}%`,
                                }}
                              />
                            </div>
                            <span className="mono">
                              {`${b.probabilityPct.toFixed(1)}%`}
                            </span>
                          </div>
                        ))}
                      </div>
                    </div>
                  )}

                {mcHistHeights.length > 0 && (
                  <div className="trd-gate-card">
                    <div className="trd-pane-head">
                      <strong>{t("Return distribution")}</strong>
                      <span className="subtle mono">
                        {`P95 ${formatSignedPct(mcResult.totalReturnPct.p95)}`}
                      </span>
                    </div>
                    <div className="lab-histogram trd-histogram">
                      {mcHistHeights.map((h, i) => (
                        <div
                          key={i}
                          className="trd-hist-bar"
                          style={{ height: `${Math.max(4, h)}%` }}
                        />
                      ))}
                    </div>
                  </div>
                )}
              </div>
            </div>
          )}
        </div>
      )}
    </>
  );
}
