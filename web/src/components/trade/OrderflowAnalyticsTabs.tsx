import { safeHttpsHref } from "../../agents-v2";
import {
  formatCompactVolume,
  formatMarketPrice,
  venueDisplayName,
  type BTCOnchainStatsSnapshot,
  type CFTCCOTSnapshot,
  type CohortSnapshot,
  type CompositeSnapshot,
  type MacroPoint,
  type OptionsGEXSnapshot,
  type SECFiling,
  type SpotETFFlowsSnapshot,
  type TreasuryYieldCurveSnapshot,
} from "../../market-data";

export function CompositeTabView({
  t,
  composite,
  loading = false,
  error = "",
  offline = false,
}: {
  t: (key: string) => string;
  composite: CompositeSnapshot | null;
  loading?: boolean;
  error?: string;
  offline?: boolean;
}) {
  return (
    <div
      className="trade-pane-body trade-composite-stack"
      data-testid="orderflow-composite-pane"
    >
      {composite ? (
        <>
          <div className="trade-composite-kpis">
            <div className="trade-composite-kpi">
              <small>{t("Total OI")}</small>
              <strong className="mono">
                ${formatCompactVolume(composite.totalOiUsd)}
              </strong>
            </div>
            <div className="trade-composite-kpi">
              <small>{t("Funding")}</small>
              <strong
                className={`mono ${composite.fundingWeighted >= 0 ? "is-ok" : "is-danger"}`}
              >
                {(composite.fundingWeighted * 100).toFixed(4)}%
              </strong>
            </div>
            <div className="trade-composite-kpi">
              <small>{t("Spot CVD")}</small>
              <strong
                className={`mono ${composite.spotCvdUsd >= 0 ? "is-ok" : "is-danger"}`}
              >
                {composite.spotCvdUsd >= 0 ? "+" : "-"}$
                {formatCompactVolume(Math.abs(composite.spotCvdUsd))}
              </strong>
            </div>
            <div className="trade-composite-kpi">
              <small>{t("Perp CVD")}</small>
              <strong
                className={`mono ${composite.perpCvdUsd >= 0 ? "is-ok" : "is-danger"}`}
              >
                {composite.perpCvdUsd >= 0 ? "+" : "-"}$
                {formatCompactVolume(Math.abs(composite.perpCvdUsd))}
              </strong>
            </div>
            <div className="trade-composite-kpi">
              <small>{t("Liquidations")}</small>
              <strong className="mono">
                ${formatCompactVolume(composite.totalLiqUsd)}
              </strong>
            </div>
          </div>
          <div className="trade-composite-head">
            <span className="subtle">
              {composite.base} · {t("Active venues")}: {composite.activeVenues}/
              {composite.venues.length}
            </span>
            <span className="subtle mono">
              L ${formatCompactVolume(composite.longLiqUsd)} · S $
              {formatCompactVolume(composite.shortLiqUsd)}
            </span>
          </div>
          <div className="trade-composite-table">
            {composite.venues.map((leg) => (
              <div
                key={`${leg.venue}:${leg.symbol}:${leg.marketType ?? "perp"}`}
                className={`trade-composite-row ${leg.status !== "ok" ? "is-muted" : ""}`}
              >
                <div className="trade-composite-venue">
                  <strong>
                    {venueDisplayName(leg.venue)}
                    <span className="trade-composite-type-tag">
                      {leg.marketType === "spot" ? t("Spot") : t("Perp")}
                    </span>
                  </strong>
                  {leg.status === "geoblocked" ? (
                    <span className="trade-source-pill">
                      {t("Geo-blocked")}
                    </span>
                  ) : leg.status !== "ok" ? (
                    <span className="trade-source-pill">{leg.status}</span>
                  ) : (
                    <small className="subtle mono">{leg.symbol}</small>
                  )}
                </div>
                <div className="trade-composite-metrics mono">
                  <span>
                    {leg.marketType === "spot"
                      ? "—"
                      : `$${formatCompactVolume(leg.openInterestUsd)}`}
                  </span>
                  <span
                    className={leg.fundingRate >= 0 ? "is-ok" : "is-danger"}
                  >
                    {leg.marketType === "spot"
                      ? "—"
                      : `${(leg.fundingRate * 100).toFixed(3)}%`}
                  </span>
                  <span className={leg.cvdUsd >= 0 ? "is-ok" : "is-danger"}>
                    {leg.cvdUsd >= 0 ? "+" : "-"}$
                    {formatCompactVolume(Math.abs(leg.cvdUsd))}
                  </span>
                </div>
              </div>
            ))}
          </div>
        </>
      ) : (
        <div className="trade-pane-empty">
          {error
            ? error
            : loading
              ? t("Loading")
              : offline
                ? t("Offline")
                : t("Unavailable")}
        </div>
      )}
    </div>
  );
}

export function OptionsGexTabView({
  t,
  optionsGex,
  loading = false,
  error = "",
  offline = false,
  optionsExpiry,
  onSelectExpiry,
  onPickPrice,
}: {
  t: (key: string) => string;
  optionsGex: OptionsGEXSnapshot | null;
  loading?: boolean;
  error?: string;
  offline?: boolean;
  optionsExpiry: string;
  onSelectExpiry: (exp: string) => void;
  onPickPrice?: (price: number, side: "buy" | "sell") => void;
}) {
  return (
    <div
      className="trade-pane-body trade-composite-stack"
      data-testid="orderflow-options-pane"
    >
      {optionsGex ? (
        !optionsGex.supported ? (
          <div className="trade-pane-empty">
            {optionsGex.message ||
              t("Deribit options GEX supports BTC, ETH, and SOL.")}
          </div>
        ) : (
          <>
            <div
              className="trade-options-expiries"
              role="group"
              aria-label={t("Expiry")}
            >
              <button
                type="button"
                className={`trade-venue-filter-btn ${optionsExpiry === "all" ? "is-selected" : ""}`}
                onClick={() => onSelectExpiry("all")}
              >
                {t("All")}
              </button>
              {optionsGex.expiries.slice(0, 5).map((exp) => (
                <button
                  key={exp}
                  type="button"
                  className={`trade-venue-filter-btn ${optionsExpiry === exp ? "is-selected" : ""}`}
                  onClick={() => onSelectExpiry(exp)}
                >
                  {exp}
                </button>
              ))}
            </div>

            <div className="trade-composite-kpis">
              <div className="trade-composite-kpi">
                <small>{t("Call Wall")}</small>
                <strong className="mono is-ok">
                  {formatMarketPrice(optionsGex.callWall)}
                </strong>
              </div>
              <div className="trade-composite-kpi">
                <small>{t("Put Wall")}</small>
                <strong className="mono is-danger">
                  {formatMarketPrice(optionsGex.putWall)}
                </strong>
              </div>
              <div className="trade-composite-kpi">
                <small>{t("Gamma Flip")}</small>
                <strong className="mono">
                  {formatMarketPrice(optionsGex.gammaFlip)}
                </strong>
              </div>
              <div className="trade-composite-kpi">
                <small>{t("Max Pain")}</small>
                <strong className="mono">
                  {formatMarketPrice(optionsGex.maxPain)}
                </strong>
              </div>
              <div className="trade-composite-kpi">
                <small>{t("ATM IV / Skew")}</small>
                <strong className="mono">
                  {optionsGex.atmIv.toFixed(1)}% ·{" "}
                  {optionsGex.skew25d >= 0 ? "+" : ""}
                  {optionsGex.skew25d.toFixed(1)}
                </strong>
              </div>
              <div className="trade-composite-kpi">
                <small>{t("Implied Move")}</small>
                <strong className="mono">
                  ±{optionsGex.expectedMove1dPct.toFixed(1)}% 1d · ±
                  {optionsGex.expectedMove7dPct.toFixed(1)}% 7d
                </strong>
              </div>
            </div>

            <div className="trade-composite-head">
              <span className="subtle mono">
                {optionsGex.base} · {t("Net GEX")}{" "}
                {optionsGex.totalNetGexUsd >= 0 ? "+" : "-"}$
                {formatCompactVolume(Math.abs(optionsGex.totalNetGexUsd))}
              </span>
              <span className="subtle mono">
                P/C {optionsGex.putCallRatio.toFixed(2)} ·{" "}
                {optionsGex.contractCount}
              </span>
            </div>

            {optionsGex.strikes.length > 0 && (
              <div className="trade-options-strikes">
                {(() => {
                  const near = [...optionsGex.strikes]
                    .sort(
                      (a, b) =>
                        Math.abs(a.strike - optionsGex.spot) -
                        Math.abs(b.strike - optionsGex.spot),
                    )
                    .slice(0, 10)
                    .sort((a, b) => b.strike - a.strike);
                  const maxAbs = Math.max(
                    1,
                    ...near.map((s) => Math.abs(s.netGexUsd)),
                  );
                  return near.map((st) => {
                    const pct = Math.min(
                      100,
                      Math.max(4, (Math.abs(st.netGexUsd) / maxAbs) * 100),
                    );
                    const isPos = st.netGexUsd >= 0;
                    return (
                      <button
                        key={st.strike}
                        type="button"
                        className="trade-options-strike-row"
                        title={t("Prefill limit price in ticket")}
                        onClick={() =>
                          onPickPrice?.(st.strike, isPos ? "sell" : "buy")
                        }
                      >
                        <span className="mono trade-options-strike-px">
                          {formatMarketPrice(st.strike)}
                        </span>
                        <span className="trade-options-bar-track">
                          <span
                            className={`trade-options-bar-fill ${isPos ? "is-ok" : "is-danger"}`}
                            style={{ width: `${pct}%` }}
                          />
                        </span>
                        <span
                          className={`mono trade-options-gex-val ${isPos ? "is-ok" : "is-danger"}`}
                        >
                          {isPos ? "+" : "-"}$
                          {formatCompactVolume(Math.abs(st.netGexUsd))}
                        </span>
                      </button>
                    );
                  });
                })()}
              </div>
            )}

            {optionsGex.termStructure.length > 0 && (
              <div className="trade-options-term">
                <div className="trade-composite-head">
                  <span className="subtle">{t("IV Term Structure")}</span>
                  <span className="subtle mono">Deribit</span>
                </div>
                {optionsGex.termStructure.slice(0, 5).map((ts) => (
                  <div key={ts.expiry} className="trade-composite-row">
                    <span className="mono">
                      {ts.expiry}{" "}
                      <small className="subtle">({ts.dte.toFixed(0)}d)</small>
                    </span>
                    <span className="trade-composite-metrics mono">
                      <span>IV {ts.atmIv.toFixed(1)}%</span>
                      <span>±{ts.expectedMovePct.toFixed(1)}%</span>
                      <span>MP {formatMarketPrice(ts.maxPain)}</span>
                    </span>
                  </div>
                ))}
              </div>
            )}
          </>
        )
      ) : (
        <div className="trade-pane-empty">
          {error
            ? error
            : loading
              ? t("Loading")
              : offline
                ? t("Offline")
                : t("Unavailable")}
        </div>
      )}
    </div>
  );
}

export function MacroIntelTabView({
  t,
  cohorts,
  macro,
  seriesId,
  onSelectSeries,
  cikDraft,
  onCikDraftChange,
  onCommitCIK,
  secFilings,
  treasury,
  etfFlows,
  cot,
  btcOnchain,
}: {
  t: (key: string) => string;
  cohorts: CohortSnapshot | null;
  macro: MacroPoint[];
  seriesId: string;
  onSelectSeries: (sid: string) => void;
  cikDraft: string;
  onCikDraftChange: (next: string) => void;
  onCommitCIK: () => void;
  secFilings: SECFiling[];
  treasury?: TreasuryYieldCurveSnapshot | null;
  etfFlows?: SpotETFFlowsSnapshot | null;
  cot?: CFTCCOTSnapshot | null;
  btcOnchain?: BTCOnchainStatsSnapshot | null;
}) {
  const spread2s10sBps =
    treasury?.latest?.spread2s10sBps ?? treasury?.latest?.spread2s10s ?? 0;
  const spread3m10sBps =
    treasury?.latest?.spread3m10sBps ?? treasury?.latest?.spread3m10s ?? 0;
  return (
    <div className="trade-pane-body trade-intel-stack">
      {treasury?.latest?.date && (
        <section data-testid="intel-treasury-section">
          <div className="trade-intel-rowhead">
            <h3>{t("U.S. Treasury Yield Curve")}</h3>
            <span className="subtle mono">{treasury.latest.date}</span>
          </div>
          <ul className="trade-intel-list mono">
            <li>
              <span>2Y / 10Y / 30Y</span>
              <span>
                {(treasury.latest.y2y ?? 0).toFixed(2)}% /{" "}
                {(treasury.latest.y10y ?? 0).toFixed(2)}% /{" "}
                {(treasury.latest.y30y ?? 0).toFixed(2)}%
              </span>
            </li>
            <li>
              <span>2s10s Spread</span>
              <span className={spread2s10sBps < 0 ? "wt-neg" : "wt-pos"}>
                {spread2s10sBps >= 0 ? "+" : ""}
                {spread2s10sBps.toFixed(0)} bps
              </span>
            </li>
            <li>
              <span>3m10s Spread</span>
              <span className={spread3m10sBps < 0 ? "wt-neg" : "wt-pos"}>
                {spread3m10sBps >= 0 ? "+" : ""}
                {spread3m10sBps.toFixed(0)} bps
              </span>
            </li>
          </ul>
        </section>
      )}

      {(etfFlows?.btc ||
        etfFlows?.eth ||
        (etfFlows?.tickers?.length ?? 0) > 0) && (
        <section data-testid="intel-etf-section">
          <h3>
            {etfFlows?.btc || etfFlows?.eth
              ? t("Spot ETF Net Flows")
              : t("Spot ETF Activity")}
          </h3>
          <ul className="trade-intel-list mono">
            {etfFlows?.btc && (
              <li>
                <span>BTC ({etfFlows.btc.latestDate})</span>
                <span
                  className={
                    etfFlows.btc.latestTotalM >= 0 ? "wt-pos" : "wt-neg"
                  }
                >
                  {etfFlows.btc.latestTotalM >= 0 ? "+" : ""}$
                  {etfFlows.btc.latestTotalM.toFixed(1)}M · 5D{" "}
                  {etfFlows.btc.flow5dM >= 0 ? "+" : ""}$
                  {etfFlows.btc.flow5dM.toFixed(1)}M
                </span>
              </li>
            )}
            {etfFlows?.eth && (
              <li>
                <span>ETH ({etfFlows.eth.latestDate})</span>
                <span
                  className={
                    etfFlows.eth.latestTotalM >= 0 ? "wt-pos" : "wt-neg"
                  }
                >
                  {etfFlows.eth.latestTotalM >= 0 ? "+" : ""}$
                  {etfFlows.eth.latestTotalM.toFixed(1)}M · 5D{" "}
                  {etfFlows.eth.flow5dM >= 0 ? "+" : ""}$
                  {etfFlows.eth.flow5dM.toFixed(1)}M
                </span>
              </li>
            )}
            {!etfFlows?.btc &&
              !etfFlows?.eth &&
              (etfFlows?.tickers ?? []).slice(0, 6).map((tk) => (
                <li key={tk.symbol}>
                  <span>
                    {tk.symbol} <small className="subtle">{tk.asset}</small>
                  </span>
                  <span className={tk.changePct >= 0 ? "wt-pos" : "wt-neg"}>
                    ${tk.price.toFixed(2)} ({tk.changePct >= 0 ? "+" : ""}
                    {tk.changePct.toFixed(2)}%)
                    {tk.volumeUsd > 0
                      ? ` · $${formatCompactVolume(tk.volumeUsd)}`
                      : ""}
                  </span>
                </li>
              ))}
          </ul>
        </section>
      )}

      {(cot?.contracts?.length ?? 0) > 0 && (
        <section data-testid="intel-cot-section">
          <h3>{t("CFTC COT Positioning")}</h3>
          <ul className="trade-intel-list mono">
            {cot!.contracts.slice(0, 6).map((c) => (
              <li key={c.code}>
                <span>
                  {c.symbol} <small className="subtle">{c.reportDate}</small>
                </span>
                <span className={c.netContracts >= 0 ? "wt-pos" : "wt-neg"}>
                  {c.netContracts >= 0 ? "+" : ""}
                  {Math.round(c.netContracts).toLocaleString()} (
                  {c.netPctOi >= 0 ? "+" : ""}
                  {c.netPctOi.toFixed(1)}% OI)
                </span>
              </li>
            ))}
          </ul>
        </section>
      )}

      {btcOnchain && btcOnchain.hashrateEh > 0 && (
        <section data-testid="intel-btc-onchain-section">
          <h3>{t("Bitcoin On-Chain")}</h3>
          <ul className="trade-intel-list mono">
            <li>
              <span>{t("Mempool Fees")}</span>
              <span>
                {btcOnchain.fastestFeeSatVb} / {btcOnchain.hourFeeSatVb} sat/vB
              </span>
            </li>
            <li>
              <span>{t("Hashrate")}</span>
              <span>{btcOnchain.hashrateEh.toFixed(1)} EH/s</span>
            </li>
            <li>
              <span>{t("Difficulty Retarget")}</span>
              <span
                className={
                  btcOnchain.difficultyChangePct >= 0 ? "wt-pos" : "wt-neg"
                }
              >
                {btcOnchain.difficultyChangePct >= 0 ? "+" : ""}
                {btcOnchain.difficultyChangePct.toFixed(2)}% (
                {btcOnchain.difficultyProgressPct.toFixed(0)}%)
              </span>
            </li>
          </ul>
        </section>
      )}

      <section>
        <h3>{t("Cohorts")}</h3>
        <ul className="trade-intel-list">
          {(cohorts?.entries ?? []).slice(0, 4).map((c) => (
            <li key={c.address}>
              <span>
                #{c.rank} {c.displayName || c.address.slice(0, 10)}
              </span>
              <span>{(c.weekRoi * 100).toFixed(1)}%</span>
            </li>
          ))}
        </ul>
      </section>

      <section>
        <div className="trade-intel-rowhead">
          <h3>{t("Macro")}</h3>
          <div
            className="trade-venue-filter-row"
            role="group"
            aria-label={t("FRED series")}
          >
            {["CPIAUCSL", "UNRATE", "DFF", "DGS10"].map((sid) => (
              <button
                key={sid}
                type="button"
                className={`trade-venue-filter-btn ${seriesId === sid ? "is-selected" : ""}`}
                onClick={() => onSelectSeries(sid)}
              >
                {sid}
              </button>
            ))}
          </div>
        </div>
        <ul className="trade-intel-list">
          {macro
            .slice(-4)
            .reverse()
            .map((pt) => (
              <li key={pt.date}>
                <span>{pt.date}</span>
                <span>{pt.value.toFixed(2)}</span>
              </li>
            ))}
        </ul>
      </section>

      <section>
        <div className="trade-intel-rowhead">
          <h3>{t("Filings")}</h3>
          <input
            aria-label={t("SEC CIK")}
            className="trade-cik-input"
            maxLength={10}
            value={cikDraft}
            onChange={(e) => onCikDraftChange(e.target.value)}
            onBlur={onCommitCIK}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                onCommitCIK();
              }
            }}
          />
        </div>
        <ul className="trade-intel-list">
          {secFilings.slice(0, 4).map((f) => (
            <li key={f.accessionNumber}>
              <span>
                {f.form} · {f.filingDate}
              </span>
              {safeHttpsHref(f.url) ? (
                <a
                  href={safeHttpsHref(f.url)}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  EDGAR
                </a>
              ) : null}
            </li>
          ))}
        </ul>
      </section>
    </div>
  );
}
