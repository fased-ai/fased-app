import { Fragment, useEffect, useRef, useState } from "react";
import type {
  PortfolioResponse,
  ProtocolStats,
  RoundTelemetry,
} from "../../mining-lv1x";
import { RANGE_LABELS } from "../MineAllocationCurve";

export function LivePriceTick({
  value,
  className = "",
}: {
  value?: number | null;
  className?: string;
}) {
  const prevRef = useRef<number | null>(null);
  const [dir, setDir] = useState<"up" | "down" | null>(null);

  useEffect(() => {
    if (typeof value !== "number" || !Number.isFinite(value) || value <= 0) {
      return;
    }
    const prev = prevRef.current;
    prevRef.current = value;
    if (prev === null || prev === value) return;
    setDir(value > prev ? "up" : "down");
    const timer = window.setTimeout(() => setDir(null), 650);
    return () => window.clearTimeout(timer);
  }, [value]);

  const formatted =
    typeof value === "number" && Number.isFinite(value) && value > 0
      ? `$${value.toLocaleString("en-US", {
          minimumFractionDigits: 2,
          maximumFractionDigits: 2,
        })}`
      : "$94,265.00";

  return (
    <span
      className={`mine-price-tick${dir ? ` is-tick-${dir}` : ""}${className ? ` ${className}` : ""}`}
    >
      {formatted}
    </span>
  );
}

const RANGE_TEXT = [
  "var(--wt-danger)",
  "var(--wt-warn)",
  "var(--wt-muted)",
  "var(--wt-ok)",
  "var(--wt-cyan-text)",
] as const;

const SUB_DIGITS = ["₀", "₁", "₂", "₃", "₄", "₅", "₆", "₇", "₈", "₉"] as const;

export function formatCompactNum(v: number, dp = 2): string {
  if (!Number.isFinite(v) || v <= 0) return "0";
  if (v >= 1_000_000)
    return `${(v / 1_000_000).toFixed(2).replace(/\.?0+$/, "")}M`;
  if (v >= 1_000) return `${(v / 1_000).toFixed(1).replace(/\.0$/, "")}k`;
  return v.toLocaleString("en-US", { maximumFractionDigits: dp });
}

export function formatBtcCompact(btc: number): string {
  if (!Number.isFinite(btc) || btc <= 0) return "0";
  if (btc >= 0.01) return btc.toFixed(4).replace(/\.?0+$/, "");
  const s = btc.toFixed(8);
  const dot = s.indexOf(".");
  if (dot < 0) return s;
  const frac = s.slice(dot + 1);
  let zeros = 0;
  while (zeros < frac.length && frac[zeros] === "0") zeros++;
  if (zeros >= 3 && zeros < frac.length) {
    const sig = frac.slice(zeros, zeros + 2).replace(/0+$/, "") || "1";
    const sub = String(zeros)
      .split("")
      .map((d) => SUB_DIGITS[Number(d)] ?? d)
      .join("");
    return `0.0${sub}${sig}`;
  }
  return btc.toFixed(6).replace(/\.?0+$/, "");
}

function StatusIcon({ isBootstrap }: { isBootstrap: boolean }) {
  return isBootstrap ? (
    <svg
      width="14"
      height="14"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M8 2.2v11.6M2.2 8h11.6M4.2 4.2l7.6 7.6M11.8 4.2l-7.6 7.6" />
    </svg>
  ) : (
    <svg
      width="14"
      height="14"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.6"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <circle cx="8" cy="8" r="6" />
      <path d="M5.4 8.2l1.8 1.8 3.6-3.8" />
    </svg>
  );
}

function AnalyticsIcon() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M3 13V8M8 13V4M13 13V6.5" />
    </svg>
  );
}

function InfoCircleIcon() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <circle cx="8" cy="8" r="6.25" />
      <path d="M8 7.2v3.6" />
      <circle cx="8" cy="4.9" r="0.6" fill="currentColor" stroke="none" />
    </svg>
  );
}

interface MineLeftRailProps {
  round?: RoundTelemetry;
  stats: ProtocolStats | null;
  portfolio: PortfolioResponse | null;
  stakedSat?: number;
  userPoolSharePct?: number | null;
  change24hPct?: number | null;
  claimBadgeCount?: number;
  selectedWalletId: string;
  onOpenMarkets: () => void;
  onOpenRules: () => void;
  onOpenClaim: () => void;
  onNavigateSub: (sub: "assets" | "stake" | "portfolio") => void;
}

export function MineLeftRail({
  round,
  stats,
  portfolio,
  stakedSat = 0,
  userPoolSharePct = null,
  change24hPct = null,
  claimBadgeCount = 0,
  selectedWalletId,
  onOpenMarkets,
  onOpenRules,
  onOpenClaim,
  onNavigateSub,
}: MineLeftRailProps) {
  const moveBps = round?.moveBps ?? 0;
  const innerBps = round?.innerBps ?? 5;
  const outerBps = round?.outerBps ?? 20;
  const winIdx =
    moveBps < -outerBps
      ? 0
      : moveBps < -innerBps
        ? 1
        : moveBps < innerBps
          ? 2
          : moveBps < outerBps
            ? 3
            : 4;

  const claimSol = portfolio?.claimableSol ?? 0;
  const claimSat = portfolio?.vestedSat ?? portfolio?.claimableSat ?? 0;
  const claimBtc = portfolio?.claimableBtc ?? 0;
  const hasClaimable = claimSol > 0 || claimSat > 0 || claimBtc > 0;
  const walletSat = portfolio?.satBalance ?? 0;

  const isBootstrap = stats?.phase === 0;
  const phaseLabel = stats?.phaseName
    ? stats.phaseName
    : isBootstrap
      ? "Bootstrap"
      : "Graduated";
  const phaseTone = isBootstrap ? "is-bootstrap" : "is-graduated";

  const lpSolPct = stats?.lpSolMin
    ? Math.min(100, (stats.lpSol / stats.lpSolMin) * 100)
    : 0;
  const lpSatPct = stats?.lpSatMin
    ? Math.min(100, (stats.lpSat / stats.lpSatMin) * 100)
    : 0;

  const paidBtc = (stats?.btcTreasurySat ?? 0) / 1e8;

  const claimParts: Array<{ key: string; val: string; unit: string }> = [];
  if (claimSol > 0) {
    claimParts.push({
      key: "sol",
      val: claimSol.toFixed(3).replace(/\.?0+$/, ""),
      unit: "SOL",
    });
  }
  if (claimSat > 0) {
    claimParts.push({
      key: "sat",
      val: formatCompactNum(claimSat, 1),
      unit: "WENSAT",
    });
  }
  if (claimBtc > 0) {
    claimParts.push({
      key: "btc",
      val: formatBtcCompact(claimBtc),
      unit: "BTC",
    });
  }

  return (
    <aside
      className="mine-left-rail"
      aria-label="Protocol and position sidebar"
    >
      <div className="mine-rail-head">
        <button
          type="button"
          className="mine-rail-asset-select"
          aria-label="Select mining market"
          onClick={onOpenMarkets}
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

        <div className="mine-rail-head-end">
          <button
            type="button"
            className={`mine-rail-head-ico ${phaseTone}`}
            aria-label={phaseLabel}
            title={isBootstrap ? phaseLabel : `${phaseLabel} · LP Live`}
            onClick={() => onNavigateSub("assets")}
          >
            <StatusIcon isBootstrap={isBootstrap} />
          </button>
          <button
            type="button"
            className="mine-rail-head-ico"
            aria-label="Analytics"
            title="Analytics"
            onClick={() => onNavigateSub("assets")}
          >
            <AnalyticsIcon />
          </button>
          <button
            type="button"
            className="mine-rail-head-ico"
            aria-label="Mining rules"
            title="Mining rules"
            onClick={onOpenRules}
          >
            <InfoCircleIcon />
          </button>
        </div>
      </div>

      <dl className="mine-rail-price-dl">
        <div>
          <dt className="mine-rail-price-dt">
            <span>BTC / USD</span>
            <em
              className="mine-rail-move10m"
              style={{ color: RANGE_TEXT[winIdx] }}
              title={`10m round move (${RANGE_LABELS[winIdx]})`}
            >
              10m {moveBps >= 0 ? "+" : ""}
              {(moveBps / 100).toFixed(2)}% · {RANGE_LABELS[winIdx]}
            </em>
          </dt>
          <dd className="mine-rail-price-dd">
            <LivePriceTick value={round?.markPriceUsd ?? 94265} />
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

      {isBootstrap && (stats?.lpSolMin ?? 0) > 0 && (
        <div className="mine-rail-bootstrap-card">
          <div className="mine-rail-prog-line">
            <span>SOL</span>
            <b>
              {formatCompactNum(stats?.lpSol ?? 0, 2)} /{" "}
              {formatCompactNum(stats?.lpSolMin ?? 0, 0)}
            </b>
          </div>
          <div className="mine-prog-track">
            <div
              className="mine-prog-fill"
              style={{ width: `${lpSolPct.toFixed(1)}%` }}
            />
          </div>
          <div className="mine-rail-prog-line">
            <span>WENSAT</span>
            <b>
              {formatCompactNum(stats?.lpSat ?? 0, 0)} /{" "}
              {formatCompactNum(stats?.lpSatMin ?? 0, 0)}
            </b>
          </div>
          <div className="mine-prog-track">
            <div
              className="mine-prog-fill"
              style={{ width: `${lpSatPct.toFixed(1)}%` }}
            />
          </div>
        </div>
      )}

      <section
        className="mine-rail-box-card"
        aria-label="Global protocol stats"
      >
        <dl className="mine-rail-stats-grid">
          <div>
            <dt>24H</dt>
            <dd>
              {formatCompactNum(stats?.volume24hSol ?? 0, 1)}
              <small>SOL</small>
            </dd>
          </div>
          <div title={`${paidBtc.toFixed(8)} BTC`}>
            <dt>Paid</dt>
            <dd>
              {formatBtcCompact(paidBtc)}
              <small>BTC</small>
            </dd>
          </div>
          <div>
            <dt>Staked</dt>
            <dd>{(stats?.stakedPct ?? 0).toFixed(1)}%</dd>
          </div>
          <div
            title={`${formatCompactNum(stats?.mintedSat ?? 0, 0)} / 30M WENSAT`}
          >
            <dt>Minted</dt>
            <dd>{formatCompactNum(stats?.mintedSat ?? 0, 1)}</dd>
          </div>
        </dl>
      </section>

      <section className="mine-rail-box-card" aria-label="Staking position">
        <dl className="mine-rail-stats-grid">
          <div>
            <dt>WENSAT</dt>
            <dd>{selectedWalletId ? formatCompactNum(walletSat, 1) : "—"}</dd>
          </div>
          <div>
            <dt>Staked</dt>
            <dd>
              {selectedWalletId ? formatCompactNum(stakedSat, 1) : "—"}
              {selectedWalletId &&
                userPoolSharePct !== null &&
                userPoolSharePct > 0 && (
                  <small className="mine-rail-share">
                    {" "}
                    · {userPoolSharePct.toFixed(1)}%
                  </small>
                )}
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
      </section>

      <section className="mine-rail-box-card" aria-label="Claimable rewards">
        <div className="mine-rail-claim-single">
          <span className="mine-rail-claim-lbl">
            Claimable
            {selectedWalletId && claimBadgeCount > 0 && (
              <span className="mine-tab-badge is-alert">{claimBadgeCount}</span>
            )}
          </span>
          <div className="mine-rail-claimable-inline">
            {!selectedWalletId ? (
              <span>—</span>
            ) : claimParts.length > 0 ? (
              claimParts.map((part, idx) => (
                <Fragment key={part.key}>
                  {idx > 0 && (
                    <i className="mine-rail-dot-sep" aria-hidden="true">
                      ·
                    </i>
                  )}
                  <span>
                    {part.val}
                    <small>{part.unit}</small>
                  </span>
                </Fragment>
              ))
            ) : (
              <span>0</span>
            )}
          </div>
        </div>
        <button
          type="button"
          className={`mine-rail-card-btn${selectedWalletId && hasClaimable ? " is-claim" : ""}`}
          onClick={onOpenClaim}
        >
          Claim
        </button>
      </section>
    </aside>
  );
}
