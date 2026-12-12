import { useEffect, useState } from "react";
import { ChevronDown, CircleHelp, RefreshCw } from "../../icons";
import { safeHttpsHref } from "../../agents-v2";
import {
  formatCompactVolume,
  formatMarketPrice,
  venueDisplayName,
  type BTCOnchainStatsSnapshot,
  type CFTCCOTSnapshot,
  type CohortSnapshot,
  type CompositeSnapshot,
  type Instrument,
  type MacroPoint,
  type OptionsGEXSnapshot,
  type SECFiling,
  type SolanaPoolInfo,
  type SpotETFFlowsSnapshot,
  type TreasuryYieldCurveSnapshot,
} from "../../market-data";
import { BASE58_MINT_RE, type SolanaTokenMeta } from "../../wallets";
import { shortAddress } from "../wallets/wallet-helpers";

function formatPoolAge(pairCreatedAt?: number): string {
  if (!pairCreatedAt || pairCreatedAt <= 0) return "";
  const createdMs =
    pairCreatedAt > 1_000_000_000_000 ? pairCreatedAt : pairCreatedAt * 1000;
  const ageSec = Math.max(0, Math.floor((Date.now() - createdMs) / 1000));
  if (ageSec < 3600) return `${Math.max(1, Math.floor(ageSec / 60))}m`;
  if (ageSec < 86400) return `${Math.floor(ageSec / 3600)}h`;
  if (ageSec < 86400 * 30) return `${Math.floor(ageSec / 86400)}d`;
  return `${Math.floor(ageSec / (86400 * 30))}mo`;
}

function formatWholeUsd(val: number): string {
  if (!Number.isFinite(val) || val <= 0) return "—";
  if (val >= 10_000_000_000) return `$${formatCompactVolume(val)}`;
  return Math.round(val).toLocaleString("en-US");
}

function formatFundingCountdown(
  nowMs: number,
  venue: string,
): {
  periodLabel: string;
  countdown: string;
} {
  const v = venue.trim().toLowerCase();
  const isHourly =
    v === "hyperliquid" ||
    v === "hyperliquid_testnet" ||
    v === "lighter" ||
    v === "lighter_testnet" ||
    v === "kraken";
  const periodMs = (isHourly ? 1 : 8) * 3600 * 1000;
  const remMs = Math.max(0, periodMs - (nowMs % periodMs));
  const totalSec = Math.floor(remMs / 1000);
  const h = Math.floor(totalSec / 3600);
  const m = Math.floor((totalSec % 3600) / 60);
  const s = totalSec % 60;
  const pad = (n: number) => String(n).padStart(2, "0");
  return {
    periodLabel: isHourly ? "1h" : "8h",
    countdown: `${h}h ${pad(m)}m ${pad(s)}s`,
  };
}

export function CompositeTabView({
  t,
  venue = "",
  symbol = "",
  livePrice = 0,
  activeInstrument = null,
  activeSolanaMeta = null,
  solanaPools = [],
  activePool = "",
  poolsLoading = false,
  onSelectPool,
  onRefreshPools,
  liveLiqsDelta,
  composite,
  loading = false,
  error = "",
  offline = false,
}: {
  t: (key: string) => string;
  venue?: string;
  symbol?: string;
  livePrice?: number;
  activeInstrument?: Instrument | null;
  activeSolanaMeta?: SolanaTokenMeta | null;
  solanaPools?: SolanaPoolInfo[];
  activePool?: string;
  poolsLoading?: boolean;
  onSelectPool?: (poolAddress: string) => void;
  onRefreshPools?: () => void;
  liveLiqsDelta?: { longUsd: number; shortUsd: number };
  composite: CompositeSnapshot | null;
  loading?: boolean;
  error?: string;
  offline?: boolean;
}) {
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [showRestricted, setShowRestricted] = useState(false);

  useEffect(() => {
    const id = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, []);

  const venueNorm = venue.trim().toLowerCase();
  const isSolana = venueNorm === "solana";
  const activeLegs = (composite?.venues ?? []).filter((v) => v.status === "ok");
  const restrictedLegs = (composite?.venues ?? []).filter(
    (v) => v.status !== "ok",
  );

  const matchingLeg =
    activeLegs.find(
      (l) =>
        l.venue.toLowerCase() === venueNorm.replace(/_testnet$/, "") &&
        l.marketType !== "spot",
    ) ??
    activeLegs.find((l) => l.marketType !== "spot") ??
    activeLegs[0];

  const displaySymbol = isSolana
    ? activeSolanaMeta?.symbol ||
      (BASE58_MINT_RE.test(symbol.trim())
        ? shortAddress(symbol.trim())
        : symbol.trim()) ||
      "—"
    : symbol.trim() ||
      activeInstrument?.symbol ||
      activeSolanaMeta?.symbol ||
      composite?.base ||
      "—";
  const heroPrice =
    livePrice > 0
      ? livePrice
      : (activeInstrument?.markPrice ?? 0) > 0
        ? activeInstrument!.markPrice!
        : (activeSolanaMeta?.priceUsd ?? 0) > 0
          ? activeSolanaMeta!.priceUsd!
          : (matchingLeg?.markPrice ?? 0);

  const change24hPct =
    typeof activeInstrument?.change24hPct === "number" &&
    Number.isFinite(activeInstrument.change24hPct)
      ? activeInstrument.change24hPct
      : typeof activeSolanaMeta?.change24hPct === "number" &&
          Number.isFinite(activeSolanaMeta.change24hPct)
        ? activeSolanaMeta.change24hPct
        : null;

  const isUp = (change24hPct ?? 0) >= 0;
  const openInterestUsd =
    (activeInstrument?.openInterestUsd ?? 0) > 0
      ? activeInstrument!.openInterestUsd!
      : (matchingLeg?.openInterestUsd ?? 0);
  const volume24hUsd =
    (activeInstrument?.volume24hUsd ?? 0) > 0
      ? activeInstrument!.volume24hUsd!
      : (activeSolanaMeta?.volume24hUsd ?? 0) > 0
        ? activeSolanaMeta!.volume24hUsd!
        : (matchingLeg?.volume24hUsd ?? 0);
  const indexPrice = activeInstrument?.oraclePrice ?? 0;
  const markPrice =
    (activeInstrument?.markPrice ?? 0) > 0
      ? activeInstrument!.markPrice!
      : (matchingLeg?.markPrice ?? 0);
  const maxLeverage = activeInstrument?.maxLeverage ?? 0;

  const fundingInfo = formatFundingCountdown(nowMs, venueNorm);
  const rawFundingRate =
    fundingInfo.periodLabel === "1h" &&
    typeof activeInstrument?.fundingRate === "number" &&
    activeInstrument.fundingRate !== 0
      ? activeInstrument.fundingRate
      : typeof activeInstrument?.funding8hRate === "number" &&
          activeInstrument.funding8hRate !== 0
        ? activeInstrument.funding8hRate
        : (matchingLeg?.fundingRate ?? composite?.fundingWeighted ?? 0);
  const fundingAprPct =
    fundingInfo.periodLabel === "1h" &&
    typeof activeInstrument?.fundingRate === "number" &&
    activeInstrument.fundingRate !== 0
      ? rawFundingRate * 24 * 365 * 100
      : rawFundingRate * 3 * 365 * 100;

  const longLiqUsd =
    (composite?.longLiqUsd ?? 0) + (liveLiqsDelta?.longUsd ?? 0);
  const shortLiqUsd =
    (composite?.shortLiqUsd ?? 0) + (liveLiqsDelta?.shortUsd ?? 0);
  const totalLiqUsd = longLiqUsd + shortLiqUsd;
  const longLiqPct =
    totalLiqUsd > 0 ? Math.round((longLiqUsd / totalLiqUsd) * 100) : 50;

  const hasHeroOrStats =
    heroPrice > 0 ||
    openInterestUsd > 0 ||
    volume24hUsd > 0 ||
    (isSolana && (Boolean(activeSolanaMeta) || solanaPools.length > 0)) ||
    Boolean(composite);

  return (
    <div
      className="trade-pane-body trd-mkt-pane"
      data-testid="orderflow-composite-pane"
    >
      {hasHeroOrStats ? (
        <>
          <div
            className={`trd-mkt-hero ${isUp ? "is-up" : "is-down"}`}
            data-testid="market-stats-hero"
          >
            <div className="trd-mkt-hero-sym">
              <strong className="mono">{displaySymbol}</strong>
              {venue && (
                <span className="subtle">{venueDisplayName(venue)}</span>
              )}
            </div>
            <strong
              className={`trd-mkt-hero-px mono ${isUp ? "is-ok" : "is-danger"}`}
            >
              {heroPrice > 0
                ? `${isSolana ? "$" : ""}${formatMarketPrice(heroPrice)}`
                : "—"}
            </strong>
          </div>

          <div className="trd-mkt-ledger" data-testid="market-stats-ledger">
            {isSolana ? (
              <>
                <div className="trd-mkt-row">
                  <span className="subtle">{t("Market Cap")}</span>
                  <span className="mono">
                    {activeSolanaMeta?.marketCapUsd
                      ? `$${formatCompactVolume(activeSolanaMeta.marketCapUsd)}`
                      : "—"}
                  </span>
                </div>
                <div className="trd-mkt-row">
                  <span className="subtle">{`${t("Volume")} · 24h`}</span>
                  <span className="mono">
                    {volume24hUsd > 0
                      ? `$${formatCompactVolume(volume24hUsd)}`
                      : "—"}
                  </span>
                </div>
                <div className="trd-mkt-row">
                  <span className="subtle">{t("Liquidity")}</span>
                  <span className="mono">
                    {activeSolanaMeta?.liquidityUsd
                      ? `$${formatCompactVolume(activeSolanaMeta.liquidityUsd)}`
                      : "—"}
                  </span>
                </div>
                <div className="trd-mkt-row">
                  <span className="subtle">{`${t("Price")} · 24h`}</span>
                  <span
                    className={`mono ${change24hPct === null ? "" : change24hPct >= 0 ? "is-ok" : "is-danger"}`}
                  >
                    {change24hPct === null
                      ? "—"
                      : `${change24hPct >= 0 ? "+" : ""}${change24hPct.toFixed(2)}%`}
                  </span>
                </div>
              </>
            ) : (
              <>
                <div className="trd-mkt-row">
                  <span className="subtle">{t("Open Interest")}</span>
                  <span className="mono">
                    {openInterestUsd > 0
                      ? formatWholeUsd(openInterestUsd)
                      : "—"}
                  </span>
                </div>
                <div className="trd-mkt-row">
                  <span className="subtle">{`${t("Volume")} · 24h`}</span>
                  <span className="mono">
                    {volume24hUsd > 0 ? formatWholeUsd(volume24hUsd) : "—"}
                  </span>
                </div>
                <div className="trd-mkt-row">
                  <span className="subtle">{`${t("Price")} · 24h`}</span>
                  <span
                    className={`mono ${change24hPct === null ? "" : change24hPct >= 0 ? "is-ok" : "is-danger"}`}
                  >
                    {change24hPct === null
                      ? "—"
                      : `${change24hPct >= 0 ? "+" : ""}${change24hPct.toFixed(3)}%`}
                  </span>
                </div>
                {!activeInstrument?.isSpot && (
                  <div className="trd-mkt-row">
                    <span className="subtle trd-mkt-funding-lbl">
                      {`${t("Funding")} (${fundingInfo.periodLabel}) · `}
                      <em className="mono">{fundingInfo.countdown}</em>
                      <span
                        className="trd-mkt-info-tip"
                        title={`${t("Annualized")}: ${fundingAprPct >= 0 ? "+" : ""}${fundingAprPct.toFixed(2)}%`}
                      >
                        <CircleHelp size={11} aria-hidden="true" />
                      </span>
                    </span>
                    <span
                      className={`mono ${rawFundingRate >= 0 ? "is-ok" : "is-danger"}`}
                    >
                      {`${(rawFundingRate * 100).toFixed(5)}%`}
                    </span>
                  </div>
                )}
                {indexPrice > 0 && (
                  <div className="trd-mkt-row">
                    <span className="subtle">{t("Index")}</span>
                    <span className="mono">
                      {formatMarketPrice(indexPrice)}
                    </span>
                  </div>
                )}
                {markPrice > 0 && (
                  <div className="trd-mkt-row">
                    <span className="subtle">{t("Mark")}</span>
                    <span className="mono">{formatMarketPrice(markPrice)}</span>
                  </div>
                )}
                {maxLeverage > 1 && (
                  <div className="trd-mkt-row">
                    <span className="subtle">{t("Max Leverage")}</span>
                    <span className="mono">{`${Math.round(maxLeverage)}x`}</span>
                  </div>
                )}
              </>
            )}
          </div>

          {isSolana && (
            <div
              className="trd-sol-pools-section"
              data-testid="solana-pools-list"
            >
              <div className="trd-mkt-xvenue-head">
                <strong>{t("DEX Liquidity Pools")}</strong>
                <div className="trd-sol-audit-head-right">
                  <span className="subtle mono">{`${solanaPools.length}`}</span>
                  {onRefreshPools && (
                    <button
                      type="button"
                      className="f-icon-btn"
                      data-testid="solana-pools-refresh-btn"
                      aria-label={t("Refresh")}
                      title={t("Refresh")}
                      disabled={poolsLoading}
                      onClick={onRefreshPools}
                    >
                      <RefreshCw
                        size={11}
                        className={poolsLoading ? "is-spinning" : ""}
                        aria-hidden="true"
                      />
                    </button>
                  )}
                </div>
              </div>
              {solanaPools.length === 0 ? (
                <div className="trade-pane-empty">
                  {poolsLoading ? t("Loading…") : t("No DEX pools found")}
                </div>
              ) : (
                <div className="trd-sol-pools-rows">
                  {solanaPools.slice(0, 14).map((pool, idx) => {
                    const isSelected = activePool
                      ? pool.address === activePool
                      : idx === 0;
                    const pairLabel =
                      pool.baseSymbol && pool.quoteSymbol
                        ? `${pool.baseSymbol}/${pool.quoteSymbol}`
                        : shortAddress(pool.address);
                    const buys = pool.txns24hBuys ?? 0;
                    const sells = pool.txns24hSells ?? 0;
                    const totTx = buys + sells;
                    const buyPct =
                      totTx > 0 ? Math.round((buys / totTx) * 100) : 50;
                    const age = formatPoolAge(pool.pairCreatedAt);
                    const labelTag = (pool.labels ?? [])[0];
                    return (
                      <button
                        key={pool.address}
                        type="button"
                        data-testid={`solana-pool-row-${pool.address}`}
                        className={`trd-sol-pool-row mono${isSelected ? " is-selected" : ""}`}
                        onClick={() => onSelectPool?.(pool.address)}
                      >
                        <div className="trd-sol-pool-top">
                          <span className="trd-sol-pool-id">
                            <strong>{pairLabel}</strong>
                            <em className="trd-mkt-venue-kind">
                              {pool.dex.toUpperCase()}
                            </em>
                            {labelTag && (
                              <span className="subtle">{labelTag}</span>
                            )}
                          </span>
                          <span className="subtle">
                            {age || shortAddress(pool.address, 4, 4)}
                          </span>
                        </div>
                        <div className="trd-sol-pool-nums">
                          <span>
                            <em className="subtle">{t("Liq")} </em>
                            <b>
                              {pool.liquidityUsd && pool.liquidityUsd > 0
                                ? `$${formatCompactVolume(pool.liquidityUsd)}`
                                : "—"}
                            </b>
                          </span>
                          <span>
                            <em className="subtle">{t("Vol")} </em>
                            <b>
                              {pool.volume24hUsd && pool.volume24hUsd > 0
                                ? `$${formatCompactVolume(pool.volume24hUsd)}`
                                : "—"}
                            </b>
                          </span>
                          {totTx > 0 && (
                            <span className="trd-sol-pool-txns">
                              <em className="wt-pos">{buys}B</em>
                              <em className="subtle">/</em>
                              <em className="wt-neg">{sells}S</em>
                            </span>
                          )}
                        </div>
                        {totTx > 0 && (
                          <div className="trd-mkt-liq-bar" aria-hidden="true">
                            <span
                              className="is-long"
                              style={{ width: `${buyPct}%` }}
                            />
                            <span
                              className="is-short"
                              style={{ width: `${100 - buyPct}%` }}
                            />
                          </div>
                        )}
                      </button>
                    );
                  })}
                </div>
              )}
            </div>
          )}

          {!isSolana && composite && (
            <div className="trd-mkt-xvenue" data-testid="market-xvenue-section">
              <div className="trd-mkt-xvenue-head">
                <strong>{t("Cross-Venue")}</strong>
                <span className="subtle mono">
                  {`${activeLegs.length} ${t("Live")}`}
                </span>
              </div>

              <div className="trd-mkt-summary-grid">
                <div className="trd-mkt-summary-cell">
                  <small>{t("Total OI")}</small>
                  <strong className="mono">
                    ${formatCompactVolume(composite.totalOiUsd)}
                  </strong>
                </div>
                <div className="trd-mkt-summary-cell">
                  <small>{`${t("Funding")} (8h)`}</small>
                  <strong
                    className={`mono ${composite.fundingWeighted >= 0 ? "is-ok" : "is-danger"}`}
                  >
                    {(composite.fundingWeighted * 100).toFixed(4)}%
                  </strong>
                </div>
                <div className="trd-mkt-summary-cell">
                  <small>{`${t("Spot")} / ${t("Perp")} CVD`}</small>
                  <strong className="mono trd-mkt-cvd-pair">
                    <span
                      className={
                        composite.spotCvdUsd >= 0 ? "is-ok" : "is-danger"
                      }
                    >
                      {composite.spotCvdUsd >= 0 ? "+" : "-"}$
                      {formatCompactVolume(Math.abs(composite.spotCvdUsd))}
                    </span>
                    <span className="subtle">/</span>
                    <span
                      className={
                        composite.perpCvdUsd >= 0 ? "is-ok" : "is-danger"
                      }
                    >
                      {composite.perpCvdUsd >= 0 ? "+" : "-"}$
                      {formatCompactVolume(Math.abs(composite.perpCvdUsd))}
                    </span>
                  </strong>
                </div>
                <div className="trd-mkt-summary-cell">
                  <small>{`${t("Liquidations")} (1h)`}</small>
                  <strong className="mono">
                    ${formatCompactVolume(totalLiqUsd)}
                  </strong>
                  {totalLiqUsd > 0 && (
                    <div
                      className="trd-mkt-liq-bar"
                      title={`L $${formatCompactVolume(longLiqUsd)} · S $${formatCompactVolume(shortLiqUsd)}`}
                    >
                      <span
                        className="is-long"
                        style={{ width: `${longLiqPct}%` }}
                      />
                      <span
                        className="is-short"
                        style={{ width: `${100 - longLiqPct}%` }}
                      />
                    </div>
                  )}
                </div>
              </div>

              {activeLegs.length > 0 && (
                <div className="trd-mkt-venues-table">
                  <div className="trd-mkt-venues-head mono subtle">
                    <span>{t("Venue")}</span>
                    <span>OI</span>
                    <span>8h</span>
                    <span>CVD</span>
                  </div>
                  {activeLegs.map((leg) => (
                    <div
                      key={`${leg.venue}:${leg.symbol}:${leg.marketType ?? "perp"}`}
                      className="trd-mkt-venue-row mono"
                    >
                      <span className="trd-mkt-venue-name">
                        <strong>{venueDisplayName(leg.venue)}</strong>
                        <em className="trd-mkt-venue-kind">
                          {leg.marketType === "spot" ? "S" : "P"}
                        </em>
                      </span>
                      <span>
                        {leg.marketType === "spot"
                          ? "—"
                          : `$${formatCompactVolume(leg.openInterestUsd)}`}
                      </span>
                      <span
                        className={
                          leg.marketType === "spot"
                            ? "subtle"
                            : leg.fundingRate >= 0
                              ? "is-ok"
                              : "is-danger"
                        }
                      >
                        {leg.marketType === "spot"
                          ? "—"
                          : `${(leg.fundingRate * 100).toFixed(3)}%`}
                      </span>
                      <span className={leg.cvdUsd >= 0 ? "is-ok" : "is-danger"}>
                        {leg.cvdUsd === 0
                          ? "—"
                          : `${leg.cvdUsd > 0 ? "+" : "-"}$${formatCompactVolume(Math.abs(leg.cvdUsd))}`}
                      </span>
                    </div>
                  ))}
                </div>
              )}

              {restrictedLegs.length > 0 && (
                <div className="trd-mkt-restricted">
                  <button
                    type="button"
                    className="trd-mkt-restricted-btn subtle"
                    data-testid="market-restricted-toggle"
                    aria-expanded={showRestricted}
                    onClick={() => setShowRestricted((v) => !v)}
                  >
                    <span>
                      {`${restrictedLegs.length} ${t("Region-restricted")} (${Array.from(new Set(restrictedLegs.map((r) => venueDisplayName(r.venue)))).join(", ")})`}
                    </span>
                    <ChevronDown
                      size={11}
                      className={showRestricted ? "is-open" : ""}
                      aria-hidden="true"
                    />
                  </button>
                  {showRestricted && (
                    <div className="trd-mkt-restricted-list">
                      {restrictedLegs.map((leg) => (
                        <div
                          key={`r:${leg.venue}:${leg.marketType ?? "perp"}`}
                          className="trd-mkt-restricted-item subtle mono"
                        >
                          <span>
                            {`${venueDisplayName(leg.venue)} ${leg.marketType === "spot" ? t("Spot") : t("Perp")}`}
                          </span>
                          <span>
                            {leg.status === "geoblocked"
                              ? t("Region-restricted")
                              : t("Unavailable")}
                          </span>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              )}
            </div>
          )}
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
