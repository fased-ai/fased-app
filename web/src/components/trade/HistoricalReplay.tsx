import { useState, useRef } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import "./HistoricalReplay.css";

type Row = {
  time: number;
  side: "long" | "short";
  excluded?: string;
  exit?: "stop" | "target" | "timeout" | "signal";
  exitMs?: number;
  levels?: number;
  entryPrice?: number;
  exitPrice?: number;
  rate: number;
  funding: number;
  fees: number;
  net: number;
  candle: number;
};
type PortfolioEvent = {
  at: number;
  waitUs: number;
  oracleAgeUs: number;
  kind:
    | "entry"
    | "partial"
    | "trail"
    | "stop"
    | "target"
    | "end"
    | "signal"
    | "funding";
  side: "long" | "short";
  qty: number;
  remaining: number;
  price: number;
  fee: number;
  rate: number;
  levels: number;
  cash: number;
  change: number;
};
export type ReplayReport = {
  portfolio?: {
    opening: number;
    cash: number;
    skipped: number;
    events: PortfolioEvent[];
  };
  matched: number;
  days: number;
  dates: string[];
  samples: number;
  rows: Row[];
  net: number;
  candle: number;
  fees: number;
  funding: number;
};
type Inputs = { source: string; params: Record<string, number> };
const clock = (ms: number) => new Date(ms).toISOString().slice(11, 19);
const usd = (n: number) => n.toFixed(4);

export function ReplayResults({ report }: { report: ReplayReport }) {
  const { t } = useUI();
  const { matched, rows, portfolio } = report;
  const [filter, setFilter] = useState("all");
  if (portfolio) {
    const counts = new Map<PortfolioEvent["kind"], number>();
    let maxAge = 0;
    for (const event of portfolio.events) {
      counts.set(event.kind, (counts.get(event.kind) ?? 0) + 1);
      if (event.kind === "funding")
        maxAge = Math.max(maxAge, event.oracleAgeUs);
    }
    const names = {
      entry: t("Entry"),
      partial: t("Partial exit"),
      trail: t("Trailing stop"),
      stop: t("Stop"),
      target: t("Target"),
      end: t("Range end"),
      signal: t("Signal"),
      funding: t("Funding"),
    };
    return (
      <div className="trd-results-block" data-testid="historical-results">
        <div role="status">
          {t("Recorded days")} {report.dates.length} / {report.days} ·{" "}
          {t("Trades")} {matched} · {t("Skipped entries")} {portfolio.skipped}
          <div>{report.dates.join(", ")}</div>
          {!matched && (
            <strong>
              {!report.samples
                ? t("No sample times in this range.")
                : portfolio.skipped
                  ? t("Entry depth unavailable or insufficient.")
                  : t("No entry signals at the sampled times.")}
            </strong>
          )}
        </div>
        {matched > 0 && (
          <>
            <strong className="mono">
              {t("Cash")} · USD {usd(portfolio.opening)} → {usd(portfolio.cash)}
            </strong>
            <div className="trd-kpi-grid">
              {(
                [
                  [t("Tick net"), report.net],
                  [t("Fees"), report.fees],
                  [t("Funding"), report.funding],
                ] as const
              ).map(([k, v]) => (
                <div className="trd-kpi-tile" key={k}>
                  <span>{k} · USD</span>
                  <strong className="mono">{usd(v)}</strong>
                </div>
              ))}
            </div>
            <div className="study-events">
              <label>
                {t("Events")}{" "}
                <select
                  value={filter}
                  onChange={(e) => setFilter(e.target.value)}
                >
                  <option value="all">
                    {t("All")} ({portfolio.events.length})
                  </option>
                  {[...counts].map(([kind, n]) => (
                    <option
                      key={kind}
                      value={kind}
                    >{`${names[kind]} (${n})`}</option>
                  ))}
                </select>
              </label>
              {counts.has("funding") && (
                <span>
                  {t("Funding")} · {t("Oldest sample")}{" "}
                  {Number.isFinite(maxAge)
                    ? (maxAge / 1e6).toFixed(3) + " s"
                    : "—"}
                </span>
              )}
            </div>
            <div className="historical-rows" key={filter} tabIndex={0}>
              {portfolio.events.map((e, i) =>
                filter !== "all" && filter !== e.kind ? null : (
                  <details key={i}>
                    <summary>
                      <span>
                        {new Date(e.at / 1000)
                          .toISOString()
                          .slice(5, 19)
                          .replace("T", " ")}{" "}
                        · {names[e.kind]} · {e.qty} BTC
                      </span>{" "}
                      <b className="mono">{usd(e.change)}</b>
                    </summary>
                    <div className="historical-detail mono">
                      <span>
                        {e.side === "long" ? t("Long") : t("Short")} ·{" "}
                        {e.price.toFixed(4)} USD · {t("Remaining")}{" "}
                        {e.remaining} BTC
                      </span>
                      <span>
                        {e.kind === "funding" ? (
                          <>
                            {(e.rate * 1e4).toFixed(5)} bps · {t("Oracle age")}{" "}
                            {(e.oracleAgeUs / 1e6).toFixed(3)} s
                          </>
                        ) : (
                          <>
                            {t("Levels")} {e.levels} · {t("Fees")} {usd(e.fee)}{" "}
                            USD
                          </>
                        )}
                      </span>
                      {e.waitUs > 0 && (
                        <span>
                          {t("Depth wait")} {e.waitUs / 1000} ms
                        </span>
                      )}
                      <span>
                        {t("Cash")} {usd(e.cash)} USD
                      </span>
                    </div>
                  </details>
                ),
              )}
            </div>
          </>
        )}
      </div>
    );
  }

  return (
    <div className="trd-results-block" data-testid="historical-results">
      <div role="status">
        {t("Recorded days")} {report.dates.length} / {report.days} ·{" "}
        {t("Missing days")} {report.days - report.dates.length}
        {report.dates.length > 0 && <div>{report.dates.join(", ")}</div>}
        {rows.length === 0 ? (
          <strong>
            {!report.dates.length
              ? t("No local recordings in this range.")
              : !report.samples
                ? t("No sample times in this range.")
                : t("No entry signals at the sampled times.")}
          </strong>
        ) : (
          <>
            {t("Trades")} {matched} / {rows.length} · {t("Excluded")}{" "}
            {rows.length - matched}
          </>
        )}
      </div>
      {matched > 0 && (
        <div className="trd-kpi-grid">
          {(
            [
              [t("Tick net"), report.net],
              [t("Candle net"), report.candle],
              [t("Fees"), report.fees],
              [t("Funding"), report.funding],
            ] as const
          ).map(([key, value]) => (
            <div key={key} className="trd-kpi-tile">
              <span>{key} · USD</span>
              <strong className="mono">{usd(value)}</strong>
            </div>
          ))}
        </div>
      )}
      <div className="historical-rows" tabIndex={0}>
        {rows.map((row) => (
          <details key={row.time + row.side}>
            <summary>
              <span>
                {new Date(row.time * 1000)
                  .toISOString()
                  .slice(0, 16)
                  .replace("T", " ")}{" "}
                {row.side === "long" ? t("Long") : t("Short")}
              </span>{" "}
              <b className="mono">
                {row.excluded ? t("Excluded") : usd(row.net)}
              </b>
            </summary>
            {row.excluded ? (
              <p>
                {row.excluded === "missing settlement"
                  ? t("No fresh settlement price.")
                  : row.excluded.startsWith("entry")
                    ? t("Entry depth unavailable or insufficient.")
                    : t("Exit depth unavailable or insufficient.")}
              </p>
            ) : (
              <div className="historical-detail mono">
                <span>
                  {t("Exit")} {clock(row.exitMs!)} ·{" "}
                  {row.exit === "stop"
                    ? t("Stop")
                    : row.exit === "target"
                      ? t("Target")
                      : row.exit === "signal"
                        ? t("Signal")
                        : "60 min"}
                </span>
                <span>
                  {t("Entry price")} {row.entryPrice?.toFixed(2)} →{" "}
                  {row.exitPrice?.toFixed(2)}
                </span>
                <span>
                  {t("Levels")} {row.levels} · {t("Fees")} {usd(row.fees)}
                </span>
                <span>
                  {t("Funding")} {usd(row.funding)} ·{" "}
                  {(row.rate * 10000).toFixed(5)} bps
                </span>
                <span>
                  {t("Candle net")} {usd(row.candle)}
                </span>
              </div>
            )}
          </details>
        ))}
      </div>
    </div>
  );
}

export function HistoricalReplay({ source, params }: Inputs) {
  const core = useCore();
  const { t } = useUI();
  const [sampledOracle, setSampledOracle] = useState(false);
  const [mode, setMode] = useState("reference");
  const [from, setFrom] = useState("2026-07-01T00:00");
  const [through, setThrough] = useState("2026-07-01T23:59");
  const [exits, setExits] = useState(
    "strategy({ exitLong: close > 0, exitShort: close > 0 });",
  );
  const portfolio = mode === "portfolio" || mode === "example";
  const [example, setExample] = useState(
    "strategy({long: close > 0, trailingAtrMult: 0.5, partialTPs: [{pct: 0.08, qtyPct: 50}]});",
  );
  const invalid = !from || !through || from > through;
  const fixed = mode === "entries" || mode === "reference";
  function windowUTC(first: string, last: string) {
    setFrom(first);
    setThrough(last);
    setResult(undefined);
  }
  const [busy, setBusy] = useState(false);
  const pending = useRef(false);
  const [result, setResult] = useState<{
    key: string;
    report?: ReplayReport;
  }>();
  const inputs = {
    from,
    through,
    mode: portfolio ? "portfolio" : mode,
    ...(portfolio && sampledOracle ? { sampledOracle: true } : {}),
    ...(mode === "example"
      ? { source: example }
      : mode === "custom"
        ? { source: exits }
        : mode === "reference"
          ? {}
          : { source, params }),
  };
  const key = JSON.stringify([
    core.instanceId,
    core.request.sessionEpoch(),
    inputs,
  ]);
  async function run() {
    if (invalid || pending.current || core.mode !== "ready") return;
    pending.current = true;
    setBusy(true);
    setResult(undefined);
    try {
      const report = await core.request<ReplayReport>(
        "lab/historical",
        "POST",
        inputs,
      );
      setResult({ key, report });
    } catch {
      setResult({ key });
    } finally {
      pending.current = false;
      setBusy(false);
    }
  }
  return (
    <details className="historical-replay" data-testid="historical-replay">
      <summary>{t("Historical tick replay")}</summary>
      <div className="trd-results-block">
        <strong>
          {t("Simulation only")} · Hyperliquid · BTC · 15 min · UTC
        </strong>
        <div className="historical-presets">
          {portfolio && (
            <button
              type="button"
              disabled={busy}
              className="trade-mini-btn"
              onClick={() => windowUTC("2026-12-03T00:00", "2026-12-04T23:59")}
            >
              2026-12-03 → 12-04
            </button>
          )}
          {["2026-06-01", "2026-07-01"].map((d) => (
            <button
              key={d}
              type="button"
              disabled={busy}
              className="trade-mini-btn"
              onClick={() => windowUTC(d + "T00:00", d + "T23:59")}
            >
              {d}
            </button>
          ))}
          <button
            type="button"
            disabled={busy}
            className="trade-mini-btn"
            onClick={() => windowUTC("2026-06-01T00:00", "2026-07-01T23:59")}
          >
            2026-06-01 → 07-01
          </button>
          <button
            type="button"
            disabled={busy}
            className="trade-mini-btn"
            onClick={() => windowUTC("2026-07-01T00:45", "2026-07-01T00:45")}
          >
            2026-07-01 · 00:45
          </button>
        </div>
        <div className="historical-inputs">
          <label className="wt-field">
            <span>{t("First entry (UTC)")}</span>
            <input
              type="datetime-local"
              disabled={busy}
              value={from}
              onChange={(e) => windowUTC(e.target.value, through)}
            />
          </label>
          <label className="wt-field">
            <span>
              {portfolio ? t("Close by (UTC)") : t("Last entry (UTC)")}
            </span>
            <input
              type="datetime-local"
              disabled={busy}
              value={through}
              onChange={(e) => windowUTC(from, e.target.value)}
            />
          </label>
        </div>
        {invalid && (
          <span role="alert">{t("Enter an ordered UTC range.")}</span>
        )}
        <div className="historical-inputs">
          <label className="wt-field">
            <span>{t("Strategy")}</span>
            <select
              disabled={busy}
              value={mode}
              onChange={(e) => {
                setMode(e.target.value);
                setResult(undefined);
              }}
            >
              <option value="reference">
                {t("Reference")} · {t("Long")} + {t("Short")}
              </option>
              <option value="example">
                {t("Continuous portfolio")} · {t("Example")}
              </option>
              <option value="portfolio">
                {t("Continuous portfolio")} · {t("Editor")}
              </option>
              <option value="entries">{t("Editor entries only")}</option>
              <option value="strategy">{t("Editor entries and exits")}</option>
              <option value="custom">
                {t("Reference entries · custom exits")}
              </option>
            </select>
          </label>
        </div>
        {(mode === "custom" || mode === "example") && (
          <label className="wt-field">
            <span>
              {portfolio ? t("Continuous portfolio") : t("Custom exits")} ·
              FasedScript
            </span>
            <textarea
              disabled={busy}
              spellCheck={false}
              className="mono"
              rows={3}
              value={portfolio ? example : exits}
              onChange={(e) => {
                (portfolio ? setExample : setExits)(e.target.value);
                setResult(undefined);
              }}
            />
          </label>
        )}
        {portfolio ? (
          <>
            <span>
              {t(
                "One position at a time. Signals and ATR(14) update on 15 min closes. Tick exits can wait up to 3 s for depth. All days required.",
              )}
            </span>
            <span>
              10,000 USD · 0.02 BTC · 1× · {t("Fees")} 5 bps · {t("Funding")} 1
              h · {t("Levels")} 5
            </span>
            <label className="wt-field">
              <span>{t("Maximum oracle age for funding")}</span>
              <select
                disabled={busy}
                value={sampledOracle ? "30" : "3"}
                onChange={(e) => {
                  setSampledOracle(e.target.value === "30");
                  setResult(undefined);
                }}
              >
                <option value="3">3 s</option>
                <option value="30">30 s · {t("Sampled oracle")}</option>
              </select>
            </label>
            {from <= "2026-12-09T23:59" && through >= "2026-12-03T00:00" && (
              <span>
                {t(
                  "December 3–9 uses 30 s samples with gaps. Depth still expires after 3 s.",
                )}{" "}
                CryptoHFTData · CC BY-NC 4.0
              </span>
            )}
            <span>trailingAtrMult · partialTPs · pct · qtyPct</span>
          </>
        ) : (
          <>
            {" "}
            <span>
              {fixed
                ? t(
                    "Independent trials every 2 hours from 00:45 UTC. Fixed exits replace script exits.",
                  )
                : t(
                    "Every 2 hours from 00:45 UTC. Signals at 15 min closes. No trailing or partial exits.",
                  )}
            </span>
            {!fixed && (
              <span>exitLong · exitShort · stopLossPct · takeProfitPct</span>
            )}
            <span>
              0.1 BTC ·{" "}
              {fixed && (
                <>
                  {t("Stop")} 0.5% · {t("Target")} 0.5% ·{" "}
                </>
              )}
              60 min max · {t("Fees")} 5 bps
            </span>
            <span>
              {t(
                "Ticks use five levels and hourly funding. Candles use 1 bp per 8 hours. Excluded trials do not count.",
              )}
            </span>
          </>
        )}
        <button
          type="button"
          className="trade-mini-btn"
          data-testid="historical-run"
          disabled={invalid || busy || core.mode !== "ready"}
          onClick={() => void run()}
        >
          {busy ? t("Loading") : t("Run replay")}
        </button>
        {result?.key === key &&
          (result.report ? (
            <ReplayResults key={key} report={result.report} />
          ) : (
            <span role="alert">
              {portfolio
                ? t(
                    "Check the script and continuous coverage of ticks, depth and funding.",
                  )
                : t("Replay unavailable. Check the dataset and strategy.")}
            </span>
          ))}
      </div>
    </details>
  );
}
