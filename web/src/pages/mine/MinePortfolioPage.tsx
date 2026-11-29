import React, { useMemo, useState } from "react";
import { Dialog } from "../../components/shared";
import { ExternalLink, SlidersHorizontal } from "../../icons";
import type {
  ClaimableRoundItem,
  LeaderboardRound,
  PortfolioResponse,
  RoundTelemetry,
  SessionRecord,
  StakingOverviewResponse,
} from "../../mining-lv1x";
import type { WalletV2 } from "../../wallets-v2";
import { RANGE_LABELS, RANGE_SPECTRUM_COLORS } from "../MineAllocationCurve";
import { formatBtcCompact, formatCompactNum } from "./MineLeftRail";
import { MineClaimsPanel } from "./MineRecordsPanel";

type PortfolioMidTab = "history" | "sessions" | "activity";
type PerfMode = "sat" | "sol" | "bars";
type HistoryFilter = "all" | "unclaimed" | "wins";

interface MinePortfolioPageProps {
  portfolio: PortfolioResponse | null;
  staking?: StakingOverviewResponse | null;
  sessions?: SessionRecord[];
  round?: RoundTelemetry;
  protocolRounds?: LeaderboardRound[];
  wallet: WalletV2 | undefined;
  cluster?: string;
  busy: boolean;
  onClaimAsset?: (
    asset: "sol" | "sat" | "btc",
    item?: ClaimableRoundItem,
  ) => void;
  onClaimAll: () => void;
  onClaimStakingBtc?: () => void;
  onCloseNonce?: (item: ClaimableRoundItem) => void;
  onStopSession?: (id: string) => void;
  onCloseSession?: (id: string) => void;
  onOpenPolicy: () => void;
  onNavigateMine?: () => void;
  onNavigateStake?: () => void;
  onReplayCurve?: (weightsBps: number[]) => void;
}

function AllAssetsGridIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      width="15"
      height="15"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.9"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <rect x="3" y="3" width="7" height="7" rx="1.5" />
      <rect x="14" y="3" width="7" height="7" rx="1.5" />
      <rect x="3" y="14" width="7" height="7" rx="1.5" />
      <rect x="14" y="14" width="7" height="7" rx="1.5" />
    </svg>
  );
}

function ReplayIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      width="13"
      height="13"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.9"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M4 10a8 8 0 1 1 2 8" />
      <path d="M4 4v6h6" />
    </svg>
  );
}

export function MinePortfolioPage({
  portfolio,
  staking = null,
  sessions = [],
  round,
  protocolRounds = [],
  wallet,
  cluster = "devnet",
  busy,
  onClaimAsset,
  onClaimAll,
  onClaimStakingBtc,
  onCloseNonce,
  onStopSession,
  onCloseSession,
  onOpenPolicy,
  onNavigateMine,
  onNavigateStake,
  onReplayCurve,
}: MinePortfolioPageProps) {
  const [assetScope, setAssetScope] = useState<"all" | "satcoin">("all");
  const [showAssetModal, setShowAssetModal] = useState(false);
  const [assetQuery, setAssetQuery] = useState("");
  const [perfMode, setPerfMode] = useState<PerfMode>("sat");
  const [hoveredPerfIdx, setHoveredPerfIdx] = useState<number | null>(null);
  const [midTab, setMidTab] = useState<PortfolioMidTab>("history");
  const [historyFilter, setHistoryFilter] = useState<HistoryFilter>("all");
  const [expandedSlot, setExpandedSlot] = useState<number | null>(null);

  const solscanCluster = cluster === "mainnet-beta" ? "" : "?cluster=devnet";
  const claimItems = portfolio?.claimItems ?? [];
  const history = portfolio?.history ?? [];
  const allSessions =
    sessions.length > 0 ? sessions : (portfolio?.sessions ?? []);
  const activeSessions = allSessions.filter(
    (s) => s.status === "active" || s.status === "running",
  );

  const liquidSol = portfolio?.solBalanceSol ?? 0;
  const liquidSat = portfolio?.satBalance ?? 0;
  const liquidBtc = portfolio?.btcBalance ?? 0;
  const activeStakedSat = staking?.userActiveSat ?? 0;
  const pendingStakedSat = staking?.userPendingSat ?? 0;
  const totalStakedSat = activeStakedSat + pendingStakedSat;
  const unclaimedSol = portfolio?.claimableSol ?? 0;
  const unclaimedSat = portfolio?.vestedSat ?? 0;
  const unclaimedMiningBtc = portfolio?.claimableBtc ?? 0;
  const stakingClaimableBtc = staking?.claimableBtc ?? 0;

  const sessionAvailSol = activeSessions.reduce(
    (s, it) => s + (it.depositSol || 0),
    0,
  );
  const totalSolAll = liquidSol + sessionAvailSol + unclaimedSol;
  const totalSatAll = liquidSat + totalStakedSat + unclaimedSat;
  const totalBtcAll = liquidBtc + unclaimedMiningBtc + stakingClaimableBtc;

  const protoRoundBySlot = useMemo(() => {
    const map = new Map<number, LeaderboardRound>();
    for (const r of protocolRounds) map.set(r.roundSlot, r);
    return map;
  }, [protocolRounds]);

  // Aggregate claimItems by roundSlot for rich round history + performance chart
  const roundSummaries = useMemo(() => {
    const map = new Map<
      number,
      {
        roundSlot: number;
        entries: ClaimableRoundItem[];
        committedSol: number;
        returnedSol: number;
        satAwarded: number;
        btcAwarded: number;
        hasUnclaimed: boolean;
        rangeCounts: number[];
      }
    >();
    for (const item of claimItems) {
      const slot = item.roundSlot;
      const cur = map.get(slot) ?? {
        roundSlot: slot,
        entries: [],
        committedSol: 0,
        returnedSol: 0,
        satAwarded: 0,
        btcAwarded: 0,
        hasUnclaimed: false,
        rangeCounts: [0, 0, 0, 0, 0],
      };
      const solRet = Number(item.solLamports || 0) / 1e9;
      const satTotal = Number(item.satAtoms || item.vestedSatAtoms || 0) / 1e9;
      const btcAmt = Number(item.btcAtoms || 0) / 1e8;
      cur.entries.push(item);
      cur.returnedSol += solRet;
      cur.committedSol +=
        item.stakedSol > 0 ? item.stakedSol : Math.max(solRet, 0.05);
      cur.satAwarded += satTotal;
      cur.btcAwarded += btcAmt;
      const isUncl =
        (!item.solClaimed && Number(item.solLamports) > 0) ||
        Number(item.vestedSatAtoms) > 0 ||
        (!item.btcClaimed && Number(item.btcAtoms) > 0);
      if (isUncl) cur.hasUnclaimed = true;
      if (item.selection >= 0 && item.selection < 5) {
        cur.rangeCounts[item.selection] += 1;
      }
      map.set(slot, cur);
    }
    return [...map.values()].sort((a, b) => b.roundSlot - a.roundSlot);
  }, [claimItems]);

  const perfData = useMemo(() => {
    const asc = [...roundSummaries].reverse();
    let cumSat = 0;
    let cumNetSol = 0;
    let totSat = 0;
    let totBtc = 0;
    let totNetSol = 0;
    let winRounds = 0;
    const rangeCounts = [0, 0, 0, 0, 0];
    const pts = asc.map((r) => {
      const roundNetSol = r.returnedSol - r.committedSol;
      cumSat += r.satAwarded;
      cumNetSol += roundNetSol;
      totSat += r.satAwarded;
      totBtc += r.btcAwarded;
      totNetSol += roundNetSol;
      const isHit = r.satAwarded > 0 || r.returnedSol >= r.committedSol * 0.99;
      if (isHit) winRounds += 1;
      for (let i = 0; i < 5; i++) rangeCounts[i] += r.rangeCounts[i];
      return {
        slot: r.roundSlot,
        cumSat,
        cumNetSol,
        roundNetSol,
        isHit,
      };
    });
    const rangeSum = rangeCounts.reduce((a, b) => a + b, 0);
    const rangeAvgPcts =
      rangeSum > 0
        ? rangeCounts.map((c) => Math.round((c / rangeSum) * 100))
        : null;
    const hitPct =
      roundSummaries.length > 0
        ? (winRounds / roundSummaries.length) * 100
        : null;
    const costSolPerSat =
      totSat > 0 && totNetSol < 0 ? Math.abs(totNetSol) / totSat : null;
    return {
      pts,
      totSat,
      totalBtcEarned: totBtc + stakingClaimableBtc,
      totNetSol,
      winRounds,
      hitPct,
      rangeAvgPcts,
      costSolPerSat,
    };
  }, [roundSummaries, stakingClaimableBtc]);

  const lifetimeClaimed = useMemo(() => {
    let sol = 0;
    let sat = 0;
    let btc = 0;
    for (const c of claimItems) {
      if (c.solClaimed) sol += Number(c.solLamports || 0) / 1e9;
      const totalAtoms = Number(c.satAtoms || 0);
      const vestedAtoms = Number(c.vestedSatAtoms || 0);
      if (totalAtoms > vestedAtoms) sat += (totalAtoms - vestedAtoms) / 1e9;
      if (c.btcClaimed) btc += Number(c.btcAtoms || 0) / 1e8;
    }
    return { sol, sat, btc };
  }, [claimItems]);

  const filteredRounds = useMemo(() => {
    if (historyFilter === "all") return roundSummaries;
    if (historyFilter === "unclaimed") {
      return roundSummaries.filter((r) => r.hasUnclaimed);
    }
    return roundSummaries.filter((r) => r.satAwarded > 0);
  }, [roundSummaries, historyFilter]);

  const unclaimedBadgeCount =
    claimItems.filter(
      (c) =>
        (!c.solClaimed && Number(c.solLamports) > 0) ||
        Number(c.vestedSatAtoms) > 0 ||
        (!c.btcClaimed && Number(c.btcAtoms) > 0),
    ).length + (stakingClaimableBtc > 0 ? 1 : 0);

  const isAllScope = assetScope === "all";
  const effectivePerfMode: PerfMode =
    isAllScope && perfMode === "sat" ? "sol" : perfMode;

  const portfolioAssets = useMemo(
    () => [
      {
        id: "satcoin" as const,
        name: "Satcoin",
        symbol: "WENSAT",
        pair: "BTC / USD · 10m",
        liquidNum: formatCompactNum(liquidSat, 2),
        stakedNum: formatCompactNum(totalStakedSat, 2),
        totalLabel: `${formatCompactNum(totalSatAll, 2)} WENSAT`,
      },
    ],
    [liquidSat, totalStakedSat, totalSatAll],
  );

  const filteredAssets = useMemo(() => {
    const q = assetQuery.trim().toLowerCase();
    if (!q) return portfolioAssets;
    return portfolioAssets.filter(
      (a) =>
        a.name.toLowerCase().includes(q) ||
        a.symbol.toLowerCase().includes(q) ||
        a.pair.toLowerCase().includes(q),
    );
  }, [portfolioAssets, assetQuery]);

  function exportHistoryCsv() {
    if (typeof document === "undefined") return;
    const header =
      "asset,round,entries,committed_sol,returned_sol,net_sol,wensat_awarded,btc_awarded,unclaimed";
    const rows = roundSummaries.map((r) =>
      [
        "Satcoin",
        r.roundSlot,
        r.entries.length,
        r.committedSol.toFixed(6),
        r.returnedSol.toFixed(6),
        (r.returnedSol - r.committedSol).toFixed(6),
        r.satAwarded.toFixed(6),
        r.btcAwarded.toFixed(8),
        r.hasUnclaimed ? "yes" : "no",
      ].join(","),
    );
    const blob = new Blob([[header, ...rows].join("\n")], {
      type: "text/csv;charset=utf-8",
    });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `fased-portfolio-${assetScope}.csv`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  function curveFromRangeCounts(counts: readonly number[]): number[] {
    const sum = counts.reduce((a, b) => a + b, 0);
    if (sum <= 0) return [2000, 2000, 2000, 2000, 2000];
    const raw = counts.map((c) => Math.round((c / sum) * 100) * 100);
    const diff = 10000 - raw.reduce((a, b) => a + b, 0);
    raw[2] = Math.max(0, raw[2] + diff);
    return raw;
  }

  return (
    <div className="mine-portfolio-terminal" aria-label="Mining Portfolio">
      {/* 1. Slim Pinned Multi-Asset Topbar (1:1 WEN) */}
      <div className="mine-sub-topbar">
        <div className="mine-sub-topbar-left">
          <button
            type="button"
            className="mine-asset-picker-btn"
            aria-label="Select portfolio asset scope"
            aria-haspopup="dialog"
            onClick={() => setShowAssetModal(true)}
          >
            {isAllScope ? (
              <AllAssetsGridIcon />
            ) : (
              <img
                src="/wen/sat-icon-small.svg"
                alt=""
                width={20}
                height={20}
                aria-hidden="true"
              />
            )}
            <span>{isAllScope ? "All Assets" : "Satcoin"}</span>
            <span className="mine-rail-caret" aria-hidden="true">
              ▾
            </span>
          </button>

          <div
            className="mine-sub-topbar-stats"
            aria-label={
              isAllScope ? "Total wallet holdings" : "Satcoin summary"
            }
          >
            {isAllScope ? (
              <>
                <span title="Total SOL (wallet + sessions + unclaimed)">
                  <b>{totalSolAll.toFixed(3)} SOL</b>
                </span>
                <span
                  className="mine-hide-md"
                  title="Total BTC (wallet + unclaimed)"
                >
                  <b>{formatBtcCompact(totalBtcAll)} BTC</b>
                </span>
                <span className="mine-hide-lg">
                  <b>{portfolioAssets.length} asset</b>
                </span>
              </>
            ) : (
              <>
                <span title="Total WENSAT (liquid + staked + unclaimed)">
                  <b>{formatCompactNum(totalSatAll, 2)} WENSAT</b>
                </span>
                <span className="mine-hide-md" title="Satcoin Net SOL">
                  <b
                    className={
                      perfData.totNetSol >= 0 ? "mine-pnl-pos" : "mine-pnl-neg"
                    }
                  >
                    {perfData.totNetSol >= 0 ? "+" : "−"}
                    {Math.abs(perfData.totNetSol).toFixed(3)} SOL
                  </b>
                </span>
              </>
            )}
          </div>
        </div>

        <div className="mine-sub-topbar-right">
          <button
            type="button"
            className="icon-btn"
            disabled={!wallet}
            aria-label="Edit Wallet Policy"
            title="Edit Policy"
            onClick={onOpenPolicy}
          >
            <SlidersHorizontal size={14} aria-hidden="true" />
          </button>
          {wallet?.publicKey && (
            <a
              className="icon-btn"
              href={`https://solscan.io/account/${encodeURIComponent(wallet.publicKey)}${solscanCluster}`}
              target="_blank"
              rel="noreferrer"
              aria-label="Open wallet on Solscan"
              title="Solscan"
            >
              <ExternalLink size={14} aria-hidden="true" />
            </a>
          )}
          {onNavigateMine && (
            <button
              type="button"
              className="wt-btn-rose-sm"
              onClick={onNavigateMine}
            >
              Mine →
            </button>
          )}
        </div>
      </div>

      {/* 2. 3-Column Independently Scrollable Portfolio Deck */}
      <div className="mine-portfolio-deck">
        {/* LEFT COLUMN: Wallet / Satcoin Holdings + Sessions + Policy */}
        <aside
          className="mine-portfolio-left"
          aria-label="Wallet balances and positions"
        >
          {isAllScope ? (
            <>
              <article className="wt-wpanel mine-subpanel">
                <div className="mine-section-head">
                  <h2>Wallet</h2>
                </div>
                <div className="mine-asset-block">
                  <dl className="mine-asset-dl">
                    <div>
                      <dt>Wallet SOL</dt>
                      <dd>{liquidSol.toFixed(4)} SOL</dd>
                    </div>
                    <div>
                      <dt>Wallet WENSAT</dt>
                      <dd>{liquidSat.toFixed(2)} WENSAT</dd>
                    </div>
                    <div>
                      <dt>Wallet BTC</dt>
                      <dd>{formatBtcCompact(liquidBtc)} BTC</dd>
                    </div>
                  </dl>
                </div>
              </article>

              <article className="wt-wpanel mine-subpanel">
                <div className="mine-section-head">
                  <h2>
                    Assets{" "}
                    <span className="mine-muted-note">
                      {portfolioAssets.length}
                    </span>
                  </h2>
                </div>
                <div className="mine-side-list">
                  {portfolioAssets.map((a) => (
                    <button
                      key={a.id}
                      type="button"
                      className="mine-portfolio-asset-row"
                      onClick={() => setAssetScope("satcoin")}
                      title={`Filter portfolio to ${a.name}`}
                    >
                      <span className="mine-portfolio-asset-id">
                        <img
                          src="/wen/sat-icon-small.svg"
                          alt=""
                          width={18}
                          height={18}
                          aria-hidden="true"
                        />
                        <span>
                          <b>{a.name}</b>
                          <small>{a.stakedNum} staked</small>
                        </span>
                      </span>
                      <span className="mine-portfolio-asset-vals">
                        <b>{a.totalLabel}</b>
                        <small>{a.liquidNum} liquid</small>
                      </span>
                    </button>
                  ))}
                </div>
              </article>
            </>
          ) : (
            <>
              <article className="wt-wpanel mine-subpanel">
                <div className="mine-section-head">
                  <h2>Satcoin</h2>
                  {liquidSat > 0 && onNavigateStake && (
                    <button
                      type="button"
                      className="mine-link-btn"
                      onClick={onNavigateStake}
                    >
                      Stake {formatCompactNum(liquidSat, 1)} →
                    </button>
                  )}
                </div>
                <div className="mine-asset-block">
                  <dl className="mine-asset-dl">
                    <div>
                      <dt>Wallet WENSAT</dt>
                      <dd>{liquidSat.toFixed(2)} WENSAT</dd>
                    </div>
                    <div>
                      <dt>Staked</dt>
                      <dd>{totalStakedSat.toFixed(2)} WENSAT</dd>
                    </div>
                    <div>
                      <dt>Unclaimed</dt>
                      <dd>{unclaimedSat.toFixed(2)} WENSAT</dd>
                    </div>
                    <div>
                      <dt>Total</dt>
                      <dd className="mine-pnl-pos">
                        {totalSatAll.toFixed(2)} WENSAT
                      </dd>
                    </div>
                  </dl>
                </div>
              </article>

              <article className="wt-wpanel mine-subpanel">
                <div className="mine-section-head">
                  <h2>Staking</h2>
                  {onNavigateStake && (
                    <button
                      type="button"
                      className="mine-link-btn"
                      onClick={onNavigateStake}
                    >
                      Manage →
                    </button>
                  )}
                </div>
                <div className="mine-asset-block">
                  <dl className="mine-asset-dl">
                    <div>
                      <dt>Active</dt>
                      <dd>{activeStakedSat.toFixed(2)} WENSAT</dd>
                    </div>
                    {pendingStakedSat > 0 && (
                      <div>
                        <dt>Pending</dt>
                        <dd>{pendingStakedSat.toFixed(2)} WENSAT</dd>
                      </div>
                    )}
                    <div>
                      <dt>Pool Share</dt>
                      <dd>{(staking?.sharePct ?? 0).toFixed(2)}%</dd>
                    </div>
                    <div>
                      <dt>Claimable</dt>
                      <dd
                        className={
                          stakingClaimableBtc > 0 ? "mine-pnl-pos" : ""
                        }
                      >
                        {formatBtcCompact(stakingClaimableBtc)} BTC
                      </dd>
                    </div>
                  </dl>
                </div>
              </article>
            </>
          )}

          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <h2>
                Active Sessions{" "}
                {activeSessions.length > 0 && (
                  <span className="mine-tab-badge">
                    {activeSessions.length}
                  </span>
                )}
              </h2>
              <button
                type="button"
                className="mine-link-btn"
                onClick={() => setMidTab("sessions")}
              >
                All →
              </button>
            </div>
            <div className="mine-asset-block">
              <dl className="mine-asset-dl">
                <div>
                  <dt>Budget</dt>
                  <dd>{sessionAvailSol.toFixed(3)} SOL</dd>
                </div>
                <div>
                  <dt>Vesting</dt>
                  <dd>
                    {(portfolio?.vestingProgressPct ?? 100).toFixed(0)}%
                    unlocked
                  </dd>
                </div>
              </dl>
            </div>
          </article>

          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <h2>Wallet Limits</h2>
              <button
                type="button"
                className="mine-link-btn"
                disabled={!wallet}
                onClick={onOpenPolicy}
              >
                Edit →
              </button>
            </div>
            <div className="mine-asset-block">
              <dl className="mine-asset-dl">
                <div>
                  <dt>Approval</dt>
                  <dd>{wallet?.policy.approvalMode ?? "—"}</dd>
                </div>
                <div>
                  <dt>Per-Round</dt>
                  <dd>
                    {wallet
                      ? `${(Number(wallet.policy.solCap.maxPerTxRaw) / 1e9).toFixed(2)} SOL`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>Daily Cap</dt>
                  <dd>
                    {wallet
                      ? `${(Number(wallet.policy.solCap.maxDailyRaw) / 1e9).toFixed(2)} SOL`
                      : "—"}
                  </dd>
                </div>
              </dl>
            </div>
          </article>
        </aside>

        {/* MIDDLE COLUMN: KPIs + Performance Chart w/ Crosshair + Sticky History | Sessions | Activity */}
        <div className="mine-portfolio-mid">
          <div className="mine-kpi-strip">
            <div className="wt-kpi-box">
              <span>{isAllScope ? "Total Rounds" : "Rounds"}</span>
              <strong>{roundSummaries.length}</strong>
            </div>
            {isAllScope ? (
              <div className="wt-kpi-box">
                <span>Earned</span>
                <strong className="mine-cyan-text">
                  {formatBtcCompact(perfData.totalBtcEarned)} BTC
                </strong>
              </div>
            ) : (
              <div className="wt-kpi-box">
                <span>Mined</span>
                <strong className="mine-pnl-pos">
                  {formatCompactNum(perfData.totSat, 2)} WENSAT
                </strong>
              </div>
            )}
            <div className="wt-kpi-box">
              <span>Net SOL</span>
              <strong
                className={
                  perfData.totNetSol >= 0 ? "mine-pnl-pos" : "mine-pnl-neg"
                }
              >
                {perfData.totNetSol >= 0 ? "+" : "−"}
                {Math.abs(perfData.totNetSol).toFixed(3)} SOL
              </strong>
            </div>
            <div className="wt-kpi-box">
              <span>Hit %</span>
              <strong>
                {perfData.hitPct !== null
                  ? `${perfData.hitPct.toFixed(1)}%`
                  : "—"}
              </strong>
            </div>
          </div>

          {perfData.pts.length > 0 &&
            (() => {
              const {
                pts,
                totSat,
                totalBtcEarned,
                totNetSol,
                costSolPerSat,
                winRounds,
                rangeAvgPcts,
              } = perfData;
              const W = 520;
              const H = 124;
              const padL = 8;
              const padR = 8;
              const padT = 14;
              const padB = 20;
              const plotW = W - padL - padR;
              const plotH = H - padT - padB;
              const stepX = pts.length > 1 ? plotW / (pts.length - 1) : 0;
              const vals = pts.map((p) =>
                effectivePerfMode === "sat"
                  ? p.cumSat
                  : effectivePerfMode === "sol"
                    ? p.cumNetSol
                    : p.roundNetSol,
              );
              const minVal =
                effectivePerfMode === "sat" ? 0 : Math.min(0, ...vals);
              const maxVal = Math.max(0.01, ...vals);
              const span = Math.max(0.0001, maxVal - minVal);
              const toY = (v: number) =>
                padT + plotH - ((v - minVal) / span) * plotH;
              const zeroY = toY(0);
              const linePts = pts.map(
                (p, i) =>
                  `${(padL + (pts.length > 1 ? i * stepX : plotW / 2)).toFixed(1)},${toY(effectivePerfMode === "sat" ? p.cumSat : p.cumNetSol).toFixed(1)}`,
              );
              const strokeColor =
                effectivePerfMode === "sat" || totNetSol >= 0
                  ? "var(--wt-ok-fill)"
                  : "var(--wt-danger)";
              const barSlot = plotW / Math.max(1, pts.length);
              const barW = Math.max(6, Math.min(26, barSlot * 0.58));
              const hoveredPt =
                hoveredPerfIdx !== null && pts[hoveredPerfIdx]
                  ? pts[hoveredPerfIdx]
                  : null;
              const hoveredX = hoveredPt
                ? effectivePerfMode === "bars"
                  ? padL + hoveredPerfIdx! * barSlot + barSlot / 2
                  : padL +
                    (pts.length > 1 ? hoveredPerfIdx! * stepX : plotW / 2)
                : null;
              const hoveredVal = hoveredPt
                ? effectivePerfMode === "sat"
                  ? hoveredPt.cumSat
                  : effectivePerfMode === "sol"
                    ? hoveredPt.cumNetSol
                    : hoveredPt.roundNetSol
                : null;

              return (
                <article className="wt-wpanel mine-subpanel">
                  <div className="mine-section-head">
                    <div className="mine-perf-head-l">
                      <h2>
                        {isAllScope
                          ? "Wallet Performance"
                          : "Satcoin Performance"}
                      </h2>
                      {hoveredPt && hoveredVal !== null && (
                        <span className="mine-perf-hover-readout">
                          #{hoveredPt.slot} ·{" "}
                          {effectivePerfMode === "sat"
                            ? `${hoveredVal.toFixed(2)} WENSAT`
                            : `${hoveredVal >= 0 ? "+" : "−"}${Math.abs(hoveredVal).toFixed(4)} SOL`}
                        </span>
                      )}
                    </div>
                    <div
                      className="wt-seg mine-seg-mini"
                      role="group"
                      aria-label="Performance metric"
                    >
                      {!isAllScope && (
                        <button
                          type="button"
                          aria-pressed={effectivePerfMode === "sat"}
                          onClick={() => setPerfMode("sat")}
                        >
                          WENSAT
                        </button>
                      )}
                      <button
                        type="button"
                        aria-pressed={effectivePerfMode === "sol"}
                        onClick={() => setPerfMode("sol")}
                      >
                        Net SOL
                      </button>
                      <button
                        type="button"
                        aria-pressed={effectivePerfMode === "bars"}
                        onClick={() => setPerfMode("bars")}
                      >
                        Per-Round
                      </button>
                    </div>
                  </div>

                  <div className="mine-econ-strip">
                    <span>
                      <em>Cost / WENSAT</em>
                      <b
                        className={
                          costSolPerSat === null && totSat > 0
                            ? "mine-pnl-pos"
                            : ""
                        }
                      >
                        {totSat > 0
                          ? costSolPerSat !== null
                            ? `${costSolPerSat.toFixed(4)} SOL`
                            : "Net +SOL"
                          : "—"}
                      </b>
                    </span>
                    <span>
                      <em>Earned</em>
                      <b className="mine-cyan-text">
                        {formatBtcCompact(totalBtcEarned)} BTC
                      </b>
                    </span>
                    <span>
                      <em>Hit Rounds</em>
                      <b>
                        {winRounds} / {roundSummaries.length}
                      </b>
                    </span>
                  </div>

                  <svg
                    className="mine-vol-svg mine-interactive-svg"
                    viewBox={`0 0 ${W} ${H}`}
                    role="img"
                    aria-label="Mining performance over rounds"
                    onMouseMove={(e) => {
                      const rect = e.currentTarget.getBoundingClientRect();
                      if (!rect.width) return;
                      const svgX = ((e.clientX - rect.left) / rect.width) * W;
                      const idx =
                        effectivePerfMode === "bars"
                          ? Math.max(
                              0,
                              Math.min(
                                pts.length - 1,
                                Math.floor((svgX - padL) / barSlot),
                              ),
                            )
                          : pts.length > 1
                            ? Math.max(
                                0,
                                Math.min(
                                  pts.length - 1,
                                  Math.round((svgX - padL) / stepX),
                                ),
                              )
                            : 0;
                      setHoveredPerfIdx(idx);
                    }}
                    onMouseLeave={() => setHoveredPerfIdx(null)}
                  >
                    {effectivePerfMode !== "sat" && (
                      <line
                        x1={padL}
                        y1={zeroY}
                        x2={W - padR}
                        y2={zeroY}
                        stroke="var(--wt-muted)"
                        strokeWidth="1"
                        strokeDasharray="3 3"
                        opacity="0.5"
                      />
                    )}
                    {hoveredX !== null && (
                      <line
                        x1={hoveredX}
                        y1={padT}
                        x2={hoveredX}
                        y2={padT + plotH}
                        stroke="var(--wt-text)"
                        strokeWidth="1"
                        strokeDasharray="2 2"
                        opacity="0.4"
                      />
                    )}
                    {effectivePerfMode === "bars" ? (
                      pts.map((p, i) => {
                        const v = p.roundNetSol;
                        const x = padL + i * barSlot + (barSlot - barW) / 2;
                        const yVal = toY(v);
                        const y = Math.min(zeroY, yVal);
                        const h = Math.max(2, Math.abs(yVal - zeroY));
                        return (
                          <rect
                            key={p.slot}
                            x={x}
                            y={y}
                            width={barW}
                            height={h}
                            rx="2.5"
                            fill={
                              v >= 0 ? "var(--wt-ok-fill)" : "var(--wt-danger)"
                            }
                            opacity={hoveredPerfIdx === i ? 1 : 0.82}
                          />
                        );
                      })
                    ) : (
                      <>
                        {pts.length > 1 && (
                          <polyline
                            fill="none"
                            stroke={strokeColor}
                            strokeWidth="2"
                            strokeLinecap="round"
                            strokeLinejoin="round"
                            points={linePts.join(" ")}
                          />
                        )}
                        {pts.map((p, i) => {
                          const cx =
                            padL + (pts.length > 1 ? i * stepX : plotW / 2);
                          const cy = toY(
                            effectivePerfMode === "sat"
                              ? p.cumSat
                              : p.cumNetSol,
                          );
                          return (
                            <circle
                              key={p.slot}
                              cx={cx}
                              cy={cy}
                              r={hoveredPerfIdx === i ? "4.5" : "2.8"}
                              fill={
                                p.isHit ? "var(--wt-ok-fill)" : "var(--wt-warn)"
                              }
                            />
                          );
                        })}
                      </>
                    )}
                    <line
                      x1={padL}
                      y1={padT + plotH}
                      x2={W - padR}
                      y2={padT + plotH}
                      stroke="var(--wt-border)"
                      strokeWidth="1"
                    />
                    <text
                      x={padL}
                      y={H - 4}
                      fill="var(--wt-muted)"
                      fontSize="9.5"
                    >
                      #{pts[0].slot}
                    </text>
                    <text
                      x={W - padR}
                      y={H - 4}
                      textAnchor="end"
                      fill="var(--wt-muted)"
                      fontSize="9.5"
                    >
                      #{pts[pts.length - 1].slot}
                    </text>
                  </svg>

                  {!isAllScope && rangeAvgPcts && (
                    <div
                      className="mine-portfolio-range-strip"
                      aria-label="Average allocation A through E"
                    >
                      {RANGE_LABELS.map((letter, i) => (
                        <div key={letter} className="mine-portfolio-range-cell">
                          <span style={{ color: RANGE_SPECTRUM_COLORS[i] }}>
                            {letter}
                          </span>
                          <div className="mine-portfolio-range-bar">
                            <i
                              style={{
                                width: `${Math.max(rangeAvgPcts[i] > 0 ? 6 : 0, rangeAvgPcts[i])}%`,
                                background: RANGE_SPECTRUM_COLORS[i],
                              }}
                            />
                          </div>
                          <b>{rangeAvgPcts[i]}%</b>
                        </div>
                      ))}
                    </div>
                  )}
                </article>
              );
            })()}

          <div className="mine-assets-mid-head">
            <div className="wt-seg" role="tablist" aria-label="Portfolio tabs">
              <button
                type="button"
                role="tab"
                aria-selected={midTab === "history"}
                aria-pressed={midTab === "history"}
                onClick={() => setMidTab("history")}
              >
                History{" "}
                {roundSummaries.length > 0 && (
                  <span className="mine-tab-badge">
                    {roundSummaries.length}
                  </span>
                )}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={midTab === "sessions"}
                aria-pressed={midTab === "sessions"}
                onClick={() => setMidTab("sessions")}
              >
                Sessions{" "}
                {allSessions.length > 0 && (
                  <span className="mine-tab-badge">{allSessions.length}</span>
                )}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={midTab === "activity"}
                aria-pressed={midTab === "activity"}
                onClick={() => setMidTab("activity")}
              >
                Activity{" "}
                {history.length > 0 && (
                  <span className="mine-tab-badge">{history.length}</span>
                )}
              </button>
            </div>

            {midTab === "history" && (
              <div className="mine-row-actions">
                <div
                  className="wt-seg mine-seg-mini"
                  role="group"
                  aria-label="Filter history"
                >
                  {(
                    [
                      ["all", "All"],
                      ["unclaimed", "Unclaimed"],
                      ["wins", "Wins"],
                    ] as const
                  ).map(([k, lbl]) => (
                    <button
                      key={k}
                      type="button"
                      aria-pressed={historyFilter === k}
                      onClick={() => setHistoryFilter(k)}
                    >
                      {lbl}
                    </button>
                  ))}
                </div>
                {roundSummaries.length > 0 && (
                  <button
                    type="button"
                    className="mine-link-btn"
                    onClick={exportHistoryCsv}
                    title="Download rounds as CSV"
                  >
                    CSV ↓
                  </button>
                )}
              </div>
            )}
          </div>

          <div className="wt-wpanel mine-subpanel">
            {midTab === "history" && (
              <div className="mine-table-scroll">
                {filteredRounds.length === 0 ? (
                  <p className="mine-muted-note">
                    {historyFilter === "all"
                      ? "No settled rounds yet."
                      : "No rounds match this filter."}
                  </p>
                ) : (
                  <table className="mine-table" aria-label="Round history">
                    <thead>
                      <tr>
                        {isAllScope && <th>Asset</th>}
                        <th>Round</th>
                        <th>Entries</th>
                        <th>Returned</th>
                        <th>Net SOL</th>
                        <th>WENSAT</th>
                        <th>BTC</th>
                        <th />
                      </tr>
                    </thead>
                    <tbody>
                      {filteredRounds.map((r) => {
                        const isExp = expandedSlot === r.roundSlot;
                        const net = r.returnedSol - r.committedSol;
                        const pr = protoRoundBySlot.get(r.roundSlot);
                        return (
                          <React.Fragment key={r.roundSlot}>
                            <tr
                              className={`mine-clickable-row${isExp ? " is-selected" : ""}`}
                              onClick={() =>
                                setExpandedSlot((cur) =>
                                  cur === r.roundSlot ? null : r.roundSlot,
                                )
                              }
                              title="Click to expand round entries"
                            >
                              {isAllScope && (
                                <td>
                                  <span className="mine-asset-cell">
                                    <img
                                      src="/wen/sat-icon-small.svg"
                                      alt=""
                                      width={14}
                                      height={14}
                                      aria-hidden="true"
                                    />
                                    <span>Satcoin</span>
                                  </span>
                                </td>
                              )}
                              <td>
                                <span className="mine-hist-slot-cell">
                                  <span>#{r.roundSlot}</span>
                                  {pr && (
                                    <span
                                      className="mine-range-pill"
                                      style={{
                                        color:
                                          RANGE_SPECTRUM_COLORS[
                                            pr.winningRange ?? 2
                                          ] ?? "#6F7889",
                                        borderColor: `${RANGE_SPECTRUM_COLORS[pr.winningRange ?? 2] ?? "#6F7889"}55`,
                                      }}
                                    >
                                      {pr.code}
                                    </span>
                                  )}
                                </span>
                              </td>
                              <td>{r.entries.length}</td>
                              <td>{r.returnedSol.toFixed(3)} SOL</td>
                              <td
                                className={
                                  net >= 0 ? "mine-pnl-pos" : "mine-pnl-neg"
                                }
                              >
                                {net >= 0 ? "+" : "−"}
                                {Math.abs(net).toFixed(3)} SOL
                              </td>
                              <td>{r.satAwarded.toFixed(2)}</td>
                              <td>
                                {r.btcAwarded > 0
                                  ? formatBtcCompact(r.btcAwarded)
                                  : "—"}
                              </td>
                              <td onClick={(e) => e.stopPropagation()}>
                                {onReplayCurve && (
                                  <button
                                    type="button"
                                    className="icon-btn"
                                    aria-label={`Replay #${r.roundSlot}`}
                                    title={`Replay #${r.roundSlot} allocation in Mine`}
                                    onClick={() =>
                                      onReplayCurve(
                                        curveFromRangeCounts(r.rangeCounts),
                                      )
                                    }
                                  >
                                    <ReplayIcon />
                                  </button>
                                )}
                              </td>
                            </tr>
                            {isExp && (
                              <tr className="mine-history-expand-row">
                                <td colSpan={isAllScope ? 8 : 7}>
                                  <div className="mine-history-entries-sub">
                                    {r.entries.map((e) => {
                                      const sel = Math.max(
                                        0,
                                        Math.min(4, e.selection),
                                      );
                                      const sat =
                                        Number(
                                          e.satAtoms || e.vestedSatAtoms || 0,
                                        ) / 1e9;
                                      const solRet =
                                        Number(e.solLamports || 0) / 1e9;
                                      return (
                                        <div
                                          key={`${e.roundSlot}-${e.entryRow}`}
                                          className="mine-history-sub-row"
                                        >
                                          <span
                                            className="mine-range-pill"
                                            style={{
                                              color: RANGE_SPECTRUM_COLORS[sel],
                                              borderColor: `${RANGE_SPECTRUM_COLORS[sel]}55`,
                                            }}
                                          >
                                            {e.selectionCode ||
                                              RANGE_LABELS[sel]}
                                          </span>
                                          <span
                                            className={
                                              sat > 0
                                                ? "mine-pnl-pos"
                                                : "mine-muted-note"
                                            }
                                          >
                                            {sat > 0 ? "Hit" : "Settled"}
                                          </span>
                                          <span>→ {solRet.toFixed(4)} SOL</span>
                                          <b>
                                            {sat > 0
                                              ? `${sat.toFixed(2)} WENSAT`
                                              : "—"}
                                          </b>
                                        </div>
                                      );
                                    })}
                                  </div>
                                </td>
                              </tr>
                            )}
                          </React.Fragment>
                        );
                      })}
                    </tbody>
                  </table>
                )}
              </div>
            )}

            {midTab === "sessions" && (
              <div className="mine-table-scroll">
                {allSessions.length === 0 ? (
                  <p className="mine-muted-note">No mining sessions yet.</p>
                ) : (
                  <table className="mine-table" aria-label="Mining sessions">
                    <thead>
                      <tr>
                        <th>ID</th>
                        <th>Strategy</th>
                        <th>Mode</th>
                        <th>Per Round</th>
                        <th>Status</th>
                        <th />
                      </tr>
                    </thead>
                    <tbody>
                      {allSessions.map((s) => (
                        <tr key={s.id}>
                          <td className="f-mono">{s.id.slice(0, 8)}</td>
                          <td>{s.strategyId}</td>
                          <td>{s.mode}</td>
                          <td>{s.perRoundSol.toFixed(2)} SOL</td>
                          <td>{s.status}</td>
                          <td>
                            <div className="mine-row-actions">
                              {s.status === "active" && onStopSession && (
                                <button
                                  type="button"
                                  className="mine-chip"
                                  disabled={busy}
                                  onClick={() => onStopSession(s.id)}
                                >
                                  Stop
                                </button>
                              )}
                              {s.status === "stopped" && onCloseSession && (
                                <button
                                  type="button"
                                  className="mine-chip"
                                  disabled={busy}
                                  onClick={() => onCloseSession(s.id)}
                                >
                                  Close
                                </button>
                              )}
                            </div>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                )}
              </div>
            )}

            {midTab === "activity" && (
              <div className="mine-table-scroll">
                {history.length === 0 ? (
                  <p className="mine-muted-note">No receipts recorded yet.</p>
                ) : (
                  <table className="mine-table" aria-label="Activity receipts">
                    <thead>
                      <tr>
                        <th>Action</th>
                        <th>Round</th>
                        <th>Status</th>
                        <th>Transaction</th>
                      </tr>
                    </thead>
                    <tbody>
                      {history.map((h) => (
                        <tr key={h.id}>
                          <td>{h.kind}</td>
                          <td>
                            {h.roundSlot > 0 ? `#${h.roundSlot}` : "Staking"}
                          </td>
                          <td>{h.status}</td>
                          <td className="f-mono">
                            {h.txSignature ? (
                              <a
                                href={`https://solscan.io/tx/${encodeURIComponent(h.txSignature)}${solscanCluster}`}
                                target="_blank"
                                rel="noreferrer"
                                className="mine-link-btn"
                              >
                                {h.txSignature.slice(0, 6)}…
                                {h.txSignature.slice(-6)} ↗
                              </a>
                            ) : (
                              "—"
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                )}
              </div>
            )}
          </div>
        </div>

        {/* RIGHT COLUMN: Dedicated Claims Desk + Lifetime Claimed */}
        <aside
          className="mine-portfolio-right"
          aria-label="Claimable rewards desk"
        >
          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <h2>
                Claims{" "}
                {unclaimedBadgeCount > 0 && (
                  <span className="mine-tab-badge is-alert">
                    {unclaimedBadgeCount}
                  </span>
                )}
              </h2>
              <span className="mine-muted-note">
                {isAllScope ? "All" : "Satcoin"}
              </span>
            </div>
            <MineClaimsPanel
              portfolio={portfolio}
              staking={staking}
              currentSlot={round?.roundSlot ?? 0}
              selectedWalletId={wallet?.id ?? ""}
              busy={busy}
              compact={true}
              onClaimAsset={(asset, item) => onClaimAsset?.(asset, item)}
              onClaimAll={onClaimAll}
              onClaimStakingBtc={() => onClaimStakingBtc?.()}
              onCloseNonce={onCloseNonce}
            />
          </article>

          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <h2>Lifetime Claimed</h2>
              <span className="mine-muted-note">{roundSummaries.length}r</span>
            </div>
            <div className="mine-asset-block">
              <dl className="mine-asset-dl">
                <div>
                  <dt>SOL</dt>
                  <dd>{lifetimeClaimed.sol.toFixed(4)} SOL</dd>
                </div>
                <div>
                  <dt>WENSAT</dt>
                  <dd>{lifetimeClaimed.sat.toFixed(2)} WENSAT</dd>
                </div>
                <div>
                  <dt>BTC</dt>
                  <dd>{formatBtcCompact(lifetimeClaimed.btc)} BTC</dd>
                </div>
              </dl>
            </div>
          </article>
        </aside>
      </div>

      {/* Multi-Asset Scope Modal */}
      {showAssetModal && (
        <Dialog
          title="Portfolio Scope"
          onClose={() => setShowAssetModal(false)}
        >
          <div className="mine-modal-form">
            <input
              type="search"
              className="mine-assets-filter-input"
              aria-label="Filter portfolio assets"
              placeholder="Search assets…"
              value={assetQuery}
              onChange={(e) => setAssetQuery(e.target.value)}
              autoFocus
            />
            <div className="mine-side-list">
              <button
                type="button"
                className={`mine-asset-modal-row${isAllScope ? " is-selected" : ""}`}
                onClick={() => {
                  setAssetScope("all");
                  setShowAssetModal(false);
                }}
              >
                <span className="mine-asset-cell">
                  <AllAssetsGridIcon />
                  <b>All Assets</b>
                </span>
                <span className="mine-asset-modal-vals">
                  <b>{totalSolAll.toFixed(3)} SOL</b>
                  <small className="mine-muted-note">
                    {portfolioAssets.length} asset
                  </small>
                </span>
              </button>
              {filteredAssets.map((a) => (
                <button
                  key={a.id}
                  type="button"
                  className={`mine-asset-modal-row${!isAllScope ? " is-selected" : ""}`}
                  onClick={() => {
                    setAssetScope("satcoin");
                    setShowAssetModal(false);
                  }}
                >
                  <span className="mine-asset-cell">
                    <img
                      src="/wen/sat-icon-small.svg"
                      alt=""
                      width={20}
                      height={20}
                      aria-hidden="true"
                    />
                    <span>
                      <b>{a.name}</b>
                      <small className="mine-muted-note"> {a.symbol}</small>
                    </span>
                  </span>
                  <span className="mine-asset-modal-vals">
                    <b>{a.totalLabel}</b>
                    <small className="mine-muted-note">
                      {a.stakedNum} staked
                    </small>
                  </span>
                </button>
              ))}
            </div>
          </div>
        </Dialog>
      )}
    </div>
  );
}
