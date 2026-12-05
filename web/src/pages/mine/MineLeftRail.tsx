import { useEffect, useRef, useState } from "react";
import { useUI } from "../../ui-preferences";
import type {
  LeaderboardResponse,
  ProtocolStats,
  RoundTelemetry,
} from "../../wen-mining";
import { RANGE_LABELS } from "../MineAllocationCurve";
import { formatBtcFloat, formatSatFloat, formatSolFloat } from "./mine-format";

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
  leaderboard?: LeaderboardResponse | null;
  change24hPct?: number | null;
  onOpenMarkets: () => void;
  onOpenRules: () => void;
  onNavigateSub: (sub: "assets" | "strategies" | "portfolio" | "stake") => void;
}

export function MineLeftRail({
  round,
  stats,
  leaderboard = null,
  change24hPct = null,
  onOpenMarkets,
  onOpenRules,
  onNavigateSub,
}: MineLeftRailProps) {
  const { t } = useUI();
  const hasRoundPrice =
    round !== undefined &&
    Number.isFinite(round.markPriceUsd) &&
    round.markPriceUsd > 0;
  const moveBps = hasRoundPrice ? round.moveBps : null;
  const innerBps = round?.liveRaceInnerBps ?? round?.innerBps ?? 5;
  const outerBps = round?.liveRaceOuterBps ?? round?.outerBps ?? 20;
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
  const isOffline =
    stats?.source === "stopped" ||
    stats?.source === "gated" ||
    stats?.phase === 255;
  const isBootstrap = !isPaused && !isOffline && stats?.phase === 0;
  const phaseTone: "graduated" | "bootstrap" | "paused" =
    isPaused || isOffline ? "paused" : isBootstrap ? "bootstrap" : "graduated";
  const phaseLabel = stats?.paused
    ? t("Paused")
    : isOffline
      ? t("Offline")
      : stats?.bootstrapWinddown
        ? t("Wind down")
        : isBootstrap
          ? t("Bootstrap")
          : stats?.phaseName
            ? t(stats.phaseName)
            : t("Graduated");
  const phaseTitle =
    phaseTone === "graduated" ? `${phaseLabel} · ${t("Live")}` : phaseLabel;

  const w24 = leaderboard?.windows?.["24h"] ?? null;
  const vol24hSol =
    typeof w24?.volumeSol === "number" && Number.isFinite(w24.volumeSol)
      ? w24.volumeSol
      : typeof stats?.volume24hSol === "number" &&
          Number.isFinite(stats.volume24hSol)
        ? stats.volume24hSol
        : null;
  const win24hBps =
    typeof w24?.avgWinRateBps === "number" && (w24?.roundsCount ?? 0) > 0
      ? w24.avgWinRateBps
      : typeof leaderboard?.avgWinRateBps === "number" &&
          (leaderboard?.roundsCount ?? 0) > 0
        ? leaderboard.avgWinRateBps
        : null;
  const entries24h =
    typeof w24?.entriesCount === "number"
      ? w24.entriesCount
      : typeof leaderboard?.entriesCount === "number"
        ? leaderboard.entriesCount
        : null;
  const miners24h = w24?.minersCount ?? leaderboard?.minersCount ?? 0;
  const rounds24h = w24?.roundsCount ?? leaderboard?.roundsCount ?? 0;

  return (
    <aside className="mine-left-rail" aria-label={t("Asset selection")}>
      <article
        className="mine-rail-article"
        aria-label={t("Selected asset Satcoin")}
      >
        <div className="mine-strip-market">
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
                width={20}
                height={20}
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
        </div>

        {/* Hyperliquid-style Borderless Market Telemetry (clickable to Assets) */}
        <div className="mine-strip-market-stats" aria-label={t("Assets")}>
          <button
            type="button"
            className="mine-strip-stat"
            onClick={() => onNavigateSub("assets")}
            title={t("Pool")}
          >
            <span>Pool</span>
            <b>{round ? `${formatSolFloat(round.totalPoolSol)} SOL` : "—"}</b>
          </button>
          <button
            type="button"
            className="mine-strip-stat"
            onClick={() => onNavigateSub("assets")}
            title="24h volume"
          >
            <span>24h Vol</span>
            <b>
              {vol24hSol !== null ? `${formatSolFloat(vol24hSol)} SOL` : "—"}
            </b>
          </button>
          <button
            type="button"
            className="mine-strip-stat mine-strip-hide-md"
            onClick={() => onNavigateSub("assets")}
            title="24h crowd hit rate"
          >
            <span>24h Win</span>
            <b>
              {win24hBps !== null ? `${(win24hBps / 100).toFixed(1)}%` : "—"}
            </b>
          </button>
          <button
            type="button"
            className="mine-strip-stat mine-strip-hide-md"
            onClick={() => onNavigateSub("assets")}
            title={
              entries24h !== null
                ? `${miners24h} miners · ${rounds24h} rounds`
                : undefined
            }
          >
            <span>24h Entries</span>
            <b>{entries24h !== null ? String(entries24h) : "—"}</b>
          </button>
          <button
            type="button"
            className="mine-strip-stat mine-strip-hide-md"
            onClick={() => onNavigateSub("assets")}
            title="Active move bounds"
          >
            <span>Bounds</span>
            <b>
              ±{(innerBps / 100).toFixed(2)}% / ±{(outerBps / 100).toFixed(2)}%
            </b>
          </button>
        </div>
      </article>
    </aside>
  );
}
