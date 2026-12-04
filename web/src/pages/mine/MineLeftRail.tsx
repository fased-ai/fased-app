import { useEffect, useRef, useState } from "react";
import { useUI } from "../../ui-preferences";
import type {
  PortfolioResponse,
  ProtocolStats,
  RoundTelemetry,
  StakingOverviewResponse,
} from "../../wen-mining";
import { RANGE_LABELS } from "../MineAllocationCurve";
import {
  exactFloatTip,
  formatBtcFloat,
  formatSatFloat,
  formatSolFloat,
} from "./mine-format";

export function LivePriceTick({
  value,
  className = "",
}: {
  value: number | null | undefined;
  className?: string;
}) {
  const prevRef = useRef<number | null>(null);
  const lastValidRef = useRef<number | null>(null);
  const [dir, setDir] = useState<"up" | "down" | null>(null);
  const hasLive =
    typeof value === "number" && Number.isFinite(value) && value > 0;

  useEffect(() => {
    if (!hasLive) return;
    lastValidRef.current = value;
    const prev = prevRef.current;
    prevRef.current = value;
    if (prev !== null && value !== prev) {
      setDir(value > prev ? "up" : "down");
      const id = window.setTimeout(() => setDir(null), 320);
      return () => window.clearTimeout(id);
    }
  }, [hasLive, value]);

  const displayVal = hasLive ? value : lastValidRef.current;
  const isStale = !hasLive && lastValidRef.current !== null;
  const text =
    typeof displayVal === "number" &&
    Number.isFinite(displayVal) &&
    displayVal > 0
      ? `$${displayVal.toLocaleString("en-US", {
          minimumFractionDigits: 2,
          maximumFractionDigits: 2,
        })}`
      : "—";

  return (
    <span
      className={`mine-tick-price${dir === "up" ? " is-tick-up" : dir === "down" ? " is-tick-down" : ""}${isStale ? " is-stale" : ""}${className ? ` ${className}` : ""}`}
    >
      {text}
    </span>
  );
}

const RANGE_TEXT = [
  "var(--wt-range-a)",
  "var(--mine-range-b-text, var(--wt-range-b))",
  "var(--wt-text-2)",
  "var(--wt-range-d)",
  "var(--wt-range-e)",
] as const;

export function formatCompactNum(v: number, _dp = 2): string {
  return formatSatFloat(v, { compact: true });
}

export function formatBtcCompact(btc: number): string {
  return formatBtcFloat(btc);
}

function PhaseIcon({ tone }: { tone: "graduated" | "bootstrap" | "paused" }) {
  const d =
    tone === "graduated"
      ? "M9 12l2 2 4-4 M12 3l7 4v5c0 4.5-3 7.5-7 9-4-1.5-7-4.5-7-9V7l7-4z"
      : tone === "bootstrap"
        ? "M13 2L4 14h7l-1 8 9-12h-7l1-8z"
        : "M8 5v14 M16 5v14";
  return (
    <svg
      viewBox="0 0 24 24"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.65"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d={d} />
    </svg>
  );
}

function AnalyticsIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.65"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M3 3v18h18" />
      <path d="M6 16l4-5 4 2 6-8" />
    </svg>
  );
}

function RulesInfoIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.65"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <circle cx="12" cy="12" r="9" />
      <path d="M12 11v5" />
      <circle cx="12" cy="8" r="0.8" fill="currentColor" stroke="none" />
    </svg>
  );
}

interface MineLeftRailProps {
  round?: RoundTelemetry;
  stats: ProtocolStats | null;
  staking?: StakingOverviewResponse | null;
  portfolio: PortfolioResponse | null;
  stakedSat: number;
  userPoolSharePct?: number | null;
  change24hPct?: number | null;
  claimBadgeCount: number;
  selectedWalletId: string;
  onOpenMarkets: () => void;
  onOpenRules: () => void;
  onOpenClaim: () => void;
  onNavigateSub: (sub: "assets" | "strategies" | "portfolio" | "stake") => void;
}

export function MineLeftRail({
  round,
  stats,
  staking = null,
  portfolio,
  stakedSat,
  userPoolSharePct = null,
  change24hPct = null,
  claimBadgeCount,
  selectedWalletId,
  onOpenMarkets,
  onOpenRules,
  onOpenClaim,
  onNavigateSub,
}: MineLeftRailProps) {
  const { t } = useUI();
  const hasRoundPrice =
    round !== undefined &&
    Number.isFinite(round.markPriceUsd) &&
    round.markPriceUsd > 0;
  const moveBps = hasRoundPrice ? round.moveBps : null;
  const innerBps = round?.innerBps ?? 5;
  const outerBps = round?.outerBps ?? 20;
  const winIdx =
    moveBps === null
      ? null
      : moveBps < -outerBps
        ? 0
        : moveBps < -innerBps
          ? 1
          : moveBps < innerBps
            ? 2
            : moveBps < outerBps
              ? 3
              : 4;

  const isPaused = Boolean(stats?.paused || stats?.bootstrapWinddown);
  const isBootstrap = !isPaused && stats?.phase === 0;
  const phaseTone: "graduated" | "bootstrap" | "paused" = isPaused
    ? "paused"
    : isBootstrap
      ? "bootstrap"
      : "graduated";
  const phaseLabel = stats?.paused
    ? t("Paused")
    : stats?.bootstrapWinddown
      ? t("Wind down")
      : isBootstrap
        ? t("Bootstrap")
        : stats?.phaseName
          ? t(stats.phaseName)
          : t("Graduated");
  const phaseTitle =
    phaseTone === "graduated" ? `${phaseLabel} · ${t("Live")}` : phaseLabel;

  const lpSolPct =
    stats && stats.lpSolMin > 0
      ? Math.min(100, (stats.lpSol / stats.lpSolMin) * 100)
      : 0;
  const lpSatPct =
    stats && stats.lpSatMin > 0
      ? Math.min(100, (stats.lpSat / stats.lpSatMin) * 100)
      : 0;
  const boostLeft =
    stats && stats.boostBudgetSat > 0
      ? Math.max(0, stats.boostBudgetSat - stats.boostAwardedSat)
      : null;
  const vestDays =
    stats && stats.vestingDurationSec > 0
      ? Math.max(1, Math.round(stats.vestingDurationSec / 86400))
      : 30;
  const tgePct =
    stats && stats.tgeBps > 0 ? Math.round(stats.tgeBps / 100) : 10;

  const paidBtc = staking?.totalBtcDistributed ?? 0;
  const claimSol = portfolio?.claimableSol ?? 0;
  const claimSat = portfolio?.vestedSat ?? 0;
  const claimBtc =
    (portfolio?.claimableBtc ?? 0) + (staking?.claimableBtc ?? 0);
  const hasClaimable =
    Boolean(selectedWalletId) &&
    (claimSol > 0 || claimSat > 0 || claimBtc > 0 || claimBadgeCount > 0);
  const walletSat = portfolio?.satBalance ?? 0;

  return (
    <aside className="mine-left-rail" aria-label={t("Asset selection")}>
      <article
        className="mine-rail-article"
        aria-label={t("Selected asset Satcoin")}
      >
        {/* Compact Asset Selector + Lifecycle / Analytics / Rules Icons */}
        <div className="mine-rail-header">
          <button
            type="button"
            className="mine-rail-asset-select"
            onClick={onOpenMarkets}
            aria-label="Select WEN Satcoin or browse markets"
            aria-pressed="true"
          >
            <img
              src="/wen/sat-icon-small.svg"
              alt=""
              width={28}
              height={28}
              className="mine-rail-asset-logo"
              aria-hidden="true"
            />
            <span>Satcoin</span>
            <span className="mine-rail-caret" aria-hidden="true">
              ▾
            </span>
          </button>

          <div className="mine-rail-header-tools">
            <button
              type="button"
              className={`mine-rail-head-ico is-${phaseTone}`}
              aria-label={phaseLabel}
              title={phaseTitle}
              onClick={() => onNavigateSub("assets")}
            >
              <PhaseIcon tone={phaseTone} />
            </button>
            <button
              type="button"
              className="mine-rail-head-ico"
              aria-label={t("Analytics →")}
              title={t("Analytics →")}
              onClick={() => onNavigateSub("assets")}
            >
              <AnalyticsIcon />
            </button>
            <button
              type="button"
              className="mine-rail-head-ico"
              aria-label={t("Mining rules")}
              title={t("Mining rules")}
              onClick={onOpenRules}
            >
              <RulesInfoIcon />
            </button>
          </div>
        </div>

        {/* BTC / USD Live Price + 10m Move + 24h Change */}
        <dl className="mine-rail-price-dl">
          <div>
            <dt>
              <span>BTC / USD</span>
              {moveBps !== null && winIdx !== null && (
                <em
                  className="mine-rail-move10m"
                  style={{ color: RANGE_TEXT[winIdx] }}
                  title={`Current 10m move (${RANGE_LABELS[winIdx]})`}
                >
                  10m {moveBps >= 0 ? "+" : ""}
                  {(moveBps / 100).toFixed(2)}% · {RANGE_LABELS[winIdx]}
                </em>
              )}
            </dt>
            <dd className="mine-rail-price-dd">
              <LivePriceTick
                value={hasRoundPrice ? round.markPriceUsd : null}
              />
              {change24hPct !== null && Number.isFinite(change24hPct) && (
                <span
                  className={`mine-price-chg24 ${change24hPct >= 0 ? "is-up" : "is-down"}`}
                  title="24h change"
                >
                  {change24hPct >= 0 ? "+" : ""}
                  {change24hPct.toFixed(2)}%
                </span>
              )}
            </dd>
          </div>
        </dl>

        {/* Bootstrap mode replaces global 2x2 protocol card; personal stake (if funded) & claim stay accessible */}
        {isBootstrap && stats ? (
          <div className="mine-rail-protocol">
            <section
              className="mine-rail-box-card mine-rail-bootstrap-card"
              aria-label="Bootstrap graduation progress"
            >
              <dl className="mine-asset-dl">
                <div>
                  <dt>{t("Status")}</dt>
                  <dd>{phaseLabel}</dd>
                </div>
              </dl>
              <div className="mine-rail-prog-row">
                <span>{t("SOL")}</span>
                <b>
                  {formatSolFloat(stats.lpSol)} /{" "}
                  {formatSolFloat(stats.lpSolMin)}
                </b>
              </div>
              <progress
                className="mine-bootstrap-progress"
                max={10000}
                value={Math.round(lpSolPct * 100)}
                aria-label={t("SOL bootstrap target")}
              />
              <div className="mine-rail-prog-row">
                <span>{t("WENSAT")}</span>
                <b>
                  {formatSatFloat(stats.lpSat, { compact: true })} /{" "}
                  {formatSatFloat(stats.lpSatMin, { compact: true })}
                </b>
              </div>
              <progress
                className="mine-bootstrap-progress"
                max={10000}
                value={Math.round(lpSatPct * 100)}
                aria-label={t("WENSAT bootstrap target")}
              />
              <dl className="mine-asset-dl">
                {boostLeft !== null && (
                  <div>
                    <dt>
                      {t("{mult}× Boost left", {
                        mult: stats.boostMultiplier || 24,
                      })}
                    </dt>
                    <dd>
                      {boostLeft <= 0
                        ? t("Retired")
                        : `${formatSatFloat(boostLeft, { compact: true })} WENSAT`}
                    </dd>
                  </div>
                )}
                <div>
                  <dt>{t("Vesting")}</dt>
                  <dd>
                    {tgePct}% TGE · {vestDays}d
                  </dd>
                </div>
              </dl>
            </section>

            {selectedWalletId && (walletSat > 0 || stakedSat > 0) && (
              <div className="mine-rail-box-card mine-rail-stake-card">
                <dl className="mine-rail-stats-grid">
                  <div>
                    <dt>WENSAT</dt>
                    <dd title={exactFloatTip(walletSat, 9, "WENSAT")}>
                      {formatSatFloat(walletSat, { compact: true })}
                    </dd>
                  </div>
                  <div>
                    <dt>Staked</dt>
                    <dd
                      title={
                        userPoolSharePct !== null && userPoolSharePct > 0
                          ? `Pool share: ${userPoolSharePct.toFixed(1)}%`
                          : exactFloatTip(stakedSat, 9, "WENSAT")
                      }
                    >
                      {formatSatFloat(stakedSat, { compact: true })}
                    </dd>
                  </div>
                </dl>
                <button
                  type="button"
                  className="mine-rail-card-btn"
                  onClick={() => onNavigateSub("stake")}
                >
                  Stake
                </button>
              </div>
            )}
          </div>
        ) : (
          <div className="mine-rail-protocol">
            {/* Card 1: Global Protocol 2x2 Stats */}
            <div className="mine-rail-box-card mine-rail-global-card">
              <dl className="mine-rail-stats-grid">
                <div>
                  <dt>{t("24H")}</dt>
                  <dd title={exactFloatTip(stats?.volume24hSol ?? 0, 9, "SOL")}>
                    {formatSolFloat(stats?.volume24hSol ?? 0, {
                      compact: true,
                    })}{" "}
                    <small>SOL</small>
                  </dd>
                </div>
                <div>
                  <dt>{t("Paid")}</dt>
                  <dd title={exactFloatTip(paidBtc, 8, "BTC")}>
                    {formatBtcFloat(paidBtc)} <small>BTC</small>
                  </dd>
                </div>
                <div>
                  <dt>{t("Staked")}</dt>
                  <dd
                    title={exactFloatTip(
                      stats?.totalStakedSat ?? 0,
                      9,
                      "WENSAT",
                    )}
                  >
                    {(stats?.stakedPct ?? 0).toFixed(1)}%
                  </dd>
                </div>
                <div>
                  <dt>{t("Minted")}</dt>
                  <dd title={exactFloatTip(stats?.mintedSat ?? 0, 9, "WENSAT")}>
                    {formatSatFloat(stats?.mintedSat ?? 0, { compact: true })}
                  </dd>
                </div>
              </dl>
            </div>

            {/* Card 2: Personal Staking */}
            <div className="mine-rail-box-card mine-rail-stake-card">
              <dl className="mine-rail-stats-grid">
                <div>
                  <dt>{t("WENSAT")}</dt>
                  <dd
                    title={
                      selectedWalletId
                        ? exactFloatTip(walletSat, 9, "WENSAT")
                        : t("Connect wallet")
                    }
                  >
                    {selectedWalletId
                      ? formatSatFloat(walletSat, { compact: true })
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>{t("Staked")}</dt>
                  <dd
                    title={
                      !selectedWalletId
                        ? t("Connect wallet")
                        : userPoolSharePct !== null && userPoolSharePct > 0
                          ? `Pool share: ${userPoolSharePct.toFixed(1)}%`
                          : exactFloatTip(stakedSat, 9, "WENSAT")
                    }
                  >
                    {selectedWalletId
                      ? formatSatFloat(stakedSat, { compact: true })
                      : "—"}
                  </dd>
                </div>
              </dl>
              <button
                type="button"
                className="mine-rail-card-btn"
                onClick={() => onNavigateSub("stake")}
              >
                {t("Stake")}
              </button>
            </div>
          </div>
        )}

        {/* Claimable Rewards — always accessible in both Bootstrap and Graduated phases */}
        {hasClaimable && (
          <div
            className="mine-rail-box-card mine-rail-claim-card"
            aria-label={t("Claim")}
          >
            <div className="mine-rail-claim-head">
              <span>
                {t("Claim")}
                {claimBadgeCount > 0 && (
                  <em className="mine-tab-badge is-alert">{claimBadgeCount}</em>
                )}
              </span>
            </div>
            <div className="mine-rail-claim-vals">
              {claimSol > 0 && (
                <b title={exactFloatTip(claimSol, 9, "SOL")}>
                  {formatSolFloat(claimSol, { compact: true })}{" "}
                  <small>SOL</small>
                </b>
              )}
              {claimSol > 0 && claimSat > 0 && (
                <i className="mine-rail-claim-dot" aria-hidden="true">
                  ·
                </i>
              )}
              {claimSat > 0 && (
                <b title={exactFloatTip(claimSat, 9, "WENSAT")}>
                  {formatSatFloat(claimSat, { compact: true })}{" "}
                  <small>WENSAT</small>
                </b>
              )}
              {(claimSol > 0 || claimSat > 0) && claimBtc > 0 && (
                <i className="mine-rail-claim-dot" aria-hidden="true">
                  ·
                </i>
              )}
              {claimBtc > 0 && (
                <b title={exactFloatTip(claimBtc, 8, "BTC")}>
                  {formatBtcFloat(claimBtc)} <small>BTC</small>
                </b>
              )}
            </div>
            <button
              type="button"
              className="mine-rail-card-btn is-claim"
              onClick={onOpenClaim}
            >
              {t("Claim")}
            </button>
          </div>
        )}
      </article>
    </aside>
  );
}
