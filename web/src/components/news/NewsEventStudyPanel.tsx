import { useCallback, useEffect, useState } from "react";
import {
  fetchNewsOutcomes,
  formatCatalystLabel,
  runNewsEventStudy,
  type CoreRequestOnly,
  type NewsEventStudyReport,
  type NewsOutcomeCheckpoint,
} from "../../news";
import { Play, RefreshCw, ShieldCheck } from "../../icons";

function formatSignedBps(v: number | undefined): string {
  if (v === undefined || !Number.isFinite(v)) return "—";
  const sign = v > 0 ? "+" : "";
  return `${sign}${v.toFixed(1)} bps`;
}

function bpsClass(v: number | undefined): string {
  if (v === undefined || !Number.isFinite(v) || v === 0) return "";
  return v > 0 ? "wt-pos" : "wt-neg";
}

export function NewsEventStudyPanel({
  core,
  t,
}: {
  core: CoreRequestOnly & { mode: string };
  t: (key: string) => string;
}) {
  const [symbol, setSymbol] = useState("BTC");
  const [interval, setInterval] = useState("5m");
  const [category, setCategory] = useState("");
  const [catalyst, setCatalyst] = useState("");
  const [slippageBps, setSlippageBps] = useState("5");
  const [feeBps, setFeeBps] = useState("5");
  const [running, setRunning] = useState(false);
  const [error, setError] = useState("");
  const [report, setReport] = useState<NewsEventStudyReport | null>(null);
  const [outcomes, setOutcomes] = useState<NewsOutcomeCheckpoint[]>([]);
  const [loadingOutcomes, setLoadingOutcomes] = useState(false);

  const loadOutcomes = useCallback(async () => {
    if (core.mode !== "ready") return;
    setLoadingOutcomes(true);
    try {
      const res = await fetchNewsOutcomes(core, 30);
      setOutcomes(res.outcomes ?? []);
    } catch {
      setOutcomes([]);
    } finally {
      setLoadingOutcomes(false);
    }
  }, [core]);

  const handleRunStudy = useCallback(
    async (e?: React.FormEvent) => {
      if (e) e.preventDefault();
      if (core.mode !== "ready") return;
      const cleanSym = symbol.trim().toUpperCase() || "BTC";
      setRunning(true);
      setError("");
      try {
        const slip = Number.parseFloat(slippageBps);
        const fee = Number.parseFloat(feeBps);
        const res = await runNewsEventStudy(core, {
          venue: "hyperliquid",
          symbol: cleanSym,
          interval,
          category: category || undefined,
          catalyst: catalyst || undefined,
          limit: 50,
          slippageBps: Number.isFinite(slip) && slip >= 0 ? slip : 5,
          feeBps: Number.isFinite(fee) && fee >= 0 ? fee : 5,
        });
        setReport(res);
      } catch (err) {
        setError(err instanceof Error ? err.message : t("Event study failed"));
      } finally {
        setRunning(false);
      }
    },
    [core, symbol, interval, category, catalyst, slippageBps, feeBps, t],
  );

  useEffect(() => {
    void loadOutcomes();
  }, [loadOutcomes]);

  return (
    <div className="nws-study-wrap" data-testid="news-event-study-panel">
      <form className="nws-study-bar" onSubmit={(e) => void handleRunStudy(e)}>
        <label className="nws-study-field">
          <span>{t("Symbol")}</span>
          <input
            type="text"
            data-testid="news-study-symbol"
            value={symbol}
            placeholder="BTC"
            onChange={(e) => setSymbol(e.target.value.toUpperCase())}
          />
        </label>
        <label className="nws-study-field">
          <span>{t("Interval")}</span>
          <select
            data-testid="news-study-interval"
            value={interval}
            onChange={(e) => setInterval(e.target.value)}
          >
            <option value="5m">5m</option>
            <option value="15m">15m</option>
            <option value="1h">1h</option>
          </select>
        </label>
        <label className="nws-study-field">
          <span>{t("Category")}</span>
          <select
            value={category}
            onChange={(e) => setCategory(e.target.value)}
          >
            <option value="">{t("All")}</option>
            <option value="macro">{t("Macro")}</option>
            <option value="crypto">{t("Crypto")}</option>
            <option value="equities">{t("Equities")}</option>
            <option value="policy">{t("Policy")}</option>
            <option value="geo">{t("Geo")}</option>
          </select>
        </label>
        <label className="nws-study-field">
          <span>{t("Catalyst")}</span>
          <select
            value={catalyst}
            onChange={(e) => setCatalyst(e.target.value)}
          >
            <option value="">{t("All")}</option>
            <option value="exploit">{t("Exploit")}</option>
            <option value="sec_8k">{t("SEC 8-K")}</option>
            <option value="halt">{t("Halt")}</option>
            <option value="listing">{t("Listing")}</option>
            <option value="central_bank">{t("Central Bank")}</option>
          </select>
        </label>
        <label className="nws-study-field nws-study-num">
          <span>{t("Slip bps")}</span>
          <input
            type="number"
            min={0}
            step="any"
            value={slippageBps}
            onChange={(e) => setSlippageBps(e.target.value)}
          />
        </label>
        <label className="nws-study-field nws-study-num">
          <span>{t("Fee bps")}</span>
          <input
            type="number"
            min={0}
            step="any"
            value={feeBps}
            onChange={(e) => setFeeBps(e.target.value)}
          />
        </label>
        <button
          type="submit"
          className="primary nws-study-run-btn"
          data-testid="news-study-run-btn"
          disabled={running || core.mode !== "ready"}
        >
          <Play size={12} aria-hidden="true" />
          <span>{running ? t("Running...") : t("Run Study")}</span>
        </button>
      </form>

      {error && (
        <div className="nws-error" role="alert">
          {error}
        </div>
      )}

      {report ? (
        <div className="nws-study-results" data-testid="news-study-results">
          <div className="nws-study-kpis f-mono">
            {report.zeroLookaheadVerified && (
              <span className="f-pill is-ok">
                <ShieldCheck size={11} aria-hidden="true" />
                <span>{t("Zero-Lookahead")}</span>
              </span>
            )}
            <span>
              {`${t("Evaluated")}: ${report.evaluatedEvents} / ${report.totalEvents}`}
            </span>
            {report.skippedNoTimestampCount > 0 && (
              <span>
                {`${t("Skipped (no received_at)")}: ${report.skippedNoTimestampCount}`}
              </span>
            )}
            <span>{`${t("Cost")}: ${report.roundTripCostBps.toFixed(1)} bps`}</span>
            {report.brierScore !== undefined &&
              (report.brierSamples ?? 0) > 0 && (
                <span>
                  {`${t("Brier")}: ${report.brierScore.toFixed(4)} (${report.brierSamples})`}
                </span>
              )}
          </div>

          <div className="nws-study-card">
            <h2 className="nws-study-heading">
              {`${t("Forward Returns")} · ${report.symbol} (${report.interval})`}
            </h2>
            <div className="nws-study-table-wrap">
              <table className="nws-study-table f-mono">
                <thead>
                  <tr>
                    <th>{t("Horizon")}</th>
                    <th>{t("Samples")}</th>
                    <th>{t("Hit Rate")}</th>
                    <th>{t("Avg Return")}</th>
                    <th>{t("Net Return")}</th>
                    <th>{t("Avg MAE")}</th>
                    <th>{t("Avg MFE")}</th>
                  </tr>
                </thead>
                <tbody>
                  {report.horizons.map((h) => (
                    <tr key={h.horizon}>
                      <td>{h.horizon}</td>
                      <td>{h.samples}</td>
                      <td className={h.hitRatePct >= 50 ? "wt-pos" : "wt-neg"}>
                        {h.samples > 0 ? `${h.hitRatePct.toFixed(1)}%` : "—"}
                      </td>
                      <td className={bpsClass(h.avgReturnBps)}>
                        {h.samples > 0 ? formatSignedBps(h.avgReturnBps) : "—"}
                      </td>
                      <td className={bpsClass(h.avgNetReturnBps)}>
                        {h.samples > 0
                          ? formatSignedBps(h.avgNetReturnBps)
                          : "—"}
                      </td>
                      <td className="wt-neg">
                        {h.samples > 0 ? formatSignedBps(h.avgMaeBps) : "—"}
                      </td>
                      <td className="wt-pos">
                        {h.samples > 0 ? formatSignedBps(h.avgMfeBps) : "—"}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>

          {report.samples.length > 0 && (
            <div className="nws-study-card">
              <h2 className="nws-study-heading">{t("Story Samples")}</h2>
              <div className="nws-study-table-wrap">
                <table className="nws-study-table f-mono">
                  <thead>
                    <tr>
                      <th>{t("Story")}</th>
                      <th>{t("Catalyst")}</th>
                      <th>{t("Entry")}</th>
                      <th>+15m</th>
                      <th>+1h</th>
                      <th>+4h</th>
                      <th>+24h</th>
                    </tr>
                  </thead>
                  <tbody>
                    {report.samples.slice(0, 25).map((s) => (
                      <tr key={s.storyId}>
                        <td className="nws-study-title-cell">
                          {s.title || s.storyId}
                        </td>
                        <td>{formatCatalystLabel(s.catalyst || "") || "—"}</td>
                        <td>{s.entryPrice.toFixed(2)}</td>
                        <td className={bpsClass(s.netReturnsBps["+15m"])}>
                          {formatSignedBps(s.netReturnsBps["+15m"])}
                        </td>
                        <td className={bpsClass(s.netReturnsBps["+1h"])}>
                          {formatSignedBps(s.netReturnsBps["+1h"])}
                        </td>
                        <td className={bpsClass(s.netReturnsBps["+4h"])}>
                          {formatSignedBps(s.netReturnsBps["+4h"])}
                        </td>
                        <td className={bpsClass(s.netReturnsBps["+24h"])}>
                          {formatSignedBps(s.netReturnsBps["+24h"])}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          )}
        </div>
      ) : (
        <div className="nws-study-empty">
          <p>
            {t(
              "Run a strict post-received_at event study against recorded candles.",
            )}
          </p>
        </div>
      )}

      <div className="nws-study-card">
        <div className="nws-study-card-head">
          <h2 className="nws-study-heading">
            {t("Live Delayed Outcome Checkpoints")}
          </h2>
          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Refresh")}
            title={t("Refresh")}
            disabled={loadingOutcomes}
            onClick={() => void loadOutcomes()}
          >
            <RefreshCw
              size={13}
              className={loadingOutcomes ? "spin" : ""}
              aria-hidden="true"
            />
          </button>
        </div>
        {outcomes.length === 0 ? (
          <p className="nws-study-muted">
            {t("No delayed outcome checkpoints recorded yet.")}
          </p>
        ) : (
          <div className="nws-study-table-wrap">
            <table className="nws-study-table f-mono">
              <thead>
                <tr>
                  <th>{t("Story")}</th>
                  <th>{t("Symbol")}</th>
                  <th>{t("Entry")}</th>
                  <th>+15m</th>
                  <th>+4h</th>
                  <th>+24h</th>
                  <th>{t("Brier")}</th>
                </tr>
              </thead>
              <tbody>
                {outcomes.map((o) => (
                  <tr key={`${o.storyId}-${o.symbol}`}>
                    <td className="nws-study-title-cell">{o.storyId}</td>
                    <td>{o.symbol}</td>
                    <td>{o.entryPrice.toFixed(2)}</td>
                    <td className={bpsClass(o.ret15mBps)}>
                      {o.eval15mDone ? formatSignedBps(o.ret15mBps) : "…"}
                    </td>
                    <td className={bpsClass(o.ret4hBps)}>
                      {o.eval4hDone ? formatSignedBps(o.ret4hBps) : "…"}
                    </td>
                    <td className={bpsClass(o.ret24hBps)}>
                      {o.eval24hDone ? formatSignedBps(o.ret24hBps) : "…"}
                    </td>
                    <td>
                      {o.brierScore !== undefined
                        ? o.brierScore.toFixed(4)
                        : "—"}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  );
}
