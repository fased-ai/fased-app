import { useEffect, useMemo, useState } from "react";
import { Dialog } from "../../components/shared";
import { Check, Copy, ExternalLink } from "../../icons";
import type {
  LeaderboardRound,
  ProtocolStats,
  StakingOverviewResponse,
} from "../../mining-lv1x";
import { formatBtcCompact, formatCompactNum } from "./MineLeftRail";

function shortAddr(addr: string): string {
  if (!addr || addr.length <= 10) return addr || "—";
  return `${addr.slice(0, 4)}…${addr.slice(-4)}`;
}

function formatDuration(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const rem = s % 60;
  if (h > 0) {
    return `${h}h ${String(m).padStart(2, "0")}m`;
  }
  return `${String(m).padStart(2, "0")}:${String(rem).padStart(2, "0")}`;
}

interface MineStakePageProps {
  staking: StakingOverviewResponse | null;
  stats?: ProtocolStats | null;
  rounds?: LeaderboardRound[];
  btcUsd?: number;
  cluster?: string;
  selectedWalletId: string;
  mainnetLocked: boolean;
  busy: boolean;
  onStake: (amountSat: number) => void;
  onUnstake: (amountSat: number) => void;
  onActivate: () => void;
  onClaimBtc: () => void;
  onNavigateMine?: () => void;
}

export function MineStakePage({
  staking,
  stats = null,
  rounds = [],
  btcUsd = 94250,
  cluster = "devnet",
  selectedWalletId,
  mainnetLocked,
  busy,
  onStake,
  onUnstake,
  onActivate,
  onClaimBtc,
  onNavigateMine,
}: MineStakePageProps) {
  const [mode, setMode] = useState<"stake" | "unstake">("stake");
  const [midTab, setMidTab] = useState<"inflows" | "contracts">("inflows");
  const [amountStr, setAmountStr] = useState("10");
  const [hoveredInflowIdx, setHoveredInflowIdx] = useState<number | null>(null);
  const [showAssetModal, setShowAssetModal] = useState(false);
  const [assetQuery, setAssetQuery] = useState("");
  const [copiedKey, setCopiedKey] = useState("");
  const [nowSec, setNowSec] = useState(() => Math.floor(Date.now() / 1000));

  useEffect(() => {
    const id = window.setInterval(
      () => setNowSec(Math.floor(Date.now() / 1000)),
      1000,
    );
    return () => window.clearInterval(id);
  }, []);

  const solscanCluster = cluster === "mainnet-beta" ? "" : "?cluster=devnet";
  const parsedSat = Math.max(0, Number(amountStr) || 0);
  const userActive = staking?.userActiveSat ?? 0;
  const userPending = staking?.userPendingSat ?? 0;
  const userTotalStaked = userActive + userPending;
  const poolActive = staking?.totalActiveSat ?? 0;
  const poolPending = staking?.totalPendingSat ?? 0;
  const walletSat = staking?.walletSatBalance ?? 0;
  const minStake = staking?.minStakeSat ?? 1;
  const claimableBtc = staking?.claimableBtc ?? 0;
  const streamRemBtc = staking?.streamRemainingBtc ?? 0;

  const currentSharePct =
    poolActive > 0 && userActive > 0
      ? ((userActive / poolActive) * 100).toFixed(2)
      : (staking?.sharePct ?? 0).toFixed(2);

  const projectedShare =
    mode === "stake"
      ? poolActive + parsedSat > 0
        ? (((userActive + parsedSat) / (poolActive + parsedSat)) * 100).toFixed(
            2,
          )
        : "0.00"
      : poolActive - parsedSat > 0
        ? (
            (Math.max(0, userActive - parsedSat) / (poolActive - parsedSat)) *
            100
          ).toFixed(2)
        : "0.00";

  const sourceMax = mode === "stake" ? walletSat : userTotalStaked;
  const streamEndTs = staking?.streamEndTs ?? 0;
  const remStreamSec = streamEndTs > nowSec ? streamEndTs - nowSec : 0;
  const streamElapsedPct =
    remStreamSec > 0
      ? Math.max(
          2,
          Math.min(
            100,
            ((86400 - Math.min(86400, remStreamSec)) / 86400) * 100,
          ),
        )
      : 0;
  const dailyPoolBtc =
    streamRemBtc > 0
      ? (streamRemBtc * 86400) / Math.max(3600, remStreamSec || 86400)
      : 0;
  const btcPer1kWensat =
    poolActive > 0 ? (dailyPoolBtc / poolActive) * 1000 : 0;
  const effectiveUserSat =
    mode === "stake"
      ? userActive + parsedSat
      : Math.max(0, userActive - parsedSat);
  const effectivePoolSat =
    mode === "stake"
      ? poolActive + parsedSat
      : Math.max(0, poolActive - parsedSat);
  const estUser24hBtc =
    poolActive > 0 && userActive > 0
      ? dailyPoolBtc * (userActive / poolActive)
      : 0;
  const estProj24hBtc =
    effectivePoolSat > 0 && effectiveUserSat > 0
      ? dailyPoolBtc * (effectiveUserSat / effectivePoolSat)
      : 0;
  const userStreamShareBtc =
    poolActive > 0 && userActive > 0
      ? streamRemBtc * (userActive / poolActive)
      : 0;
  const estAnnualUsdPerSat = btcPer1kWensat * 365 * btcUsd;
  const estApyPct =
    poolActive > 0 && estAnnualUsdPerSat > 0
      ? Math.min(999, (estAnnualUsdPerSat / 100) * 100)
      : 0;

  const userActiveRatio =
    userTotalStaked > 0 ? (userActive / userTotalStaked) * 100 : 0;

  // Interactive Inflows chart (last 18 rounds, oldest -> newest)
  const inflowRounds = useMemo(
    () => [...rounds.slice(0, 18)].reverse(),
    [rounds],
  );
  const maxInflowSol = Math.max(
    0.01,
    ...inflowRounds.map((r) => r.poolSol * 0.013),
  );
  const hoveredInflow =
    hoveredInflowIdx !== null && inflowRounds[hoveredInflowIdx]
      ? inflowRounds[hoveredInflowIdx]
      : null;

  const stakingContracts = useMemo(
    () =>
      [
        {
          key: "staking",
          label: "Staking Pool",
          addr: stats?.stakingAddress ?? "",
        },
        { key: "mint", label: "WENSAT Mint", addr: stats?.mintAddress ?? "" },
        {
          key: "btcMint",
          label: "BTC Mint",
          addr: stats?.btcMintAddress ?? "",
        },
        {
          key: "treasury",
          label: "Treasury",
          addr: stats?.treasuryAddress ?? "",
        },
      ].filter((r) => Boolean(r.addr)),
    [stats],
  );

  function copyAddr(key: string, addr: string) {
    if (!addr) return;
    void navigator.clipboard?.writeText(addr);
    setCopiedKey(key);
    window.setTimeout(() => setCopiedKey((c) => (c === key ? "" : c)), 1400);
  }

  const assets = useMemo(
    () => [
      {
        id: "satcoin",
        name: "Satcoin",
        symbol: "WENSAT",
        poolLabel: `${formatCompactNum(poolActive, 1)} WENSAT`,
        apyLabel: estApyPct > 0 ? `${estApyPct.toFixed(1)}% APY` : "BTC Yield",
      },
    ],
    [poolActive, estApyPct],
  );
  const filteredAssets = useMemo(() => {
    const q = assetQuery.trim().toLowerCase();
    if (!q) return assets;
    return assets.filter(
      (a) =>
        a.name.toLowerCase().includes(q) || a.symbol.toLowerCase().includes(q),
    );
  }, [assets, assetQuery]);

  return (
    <div
      className="mine-stake-terminal"
      aria-label="WENSAT Staking and BTC Yield"
    >
      {/* 1. Slim Sticky Topbar (1:1 WEN) */}
      <div className="mine-sub-topbar">
        <div className="mine-sub-topbar-left">
          <button
            type="button"
            className="mine-asset-picker-btn"
            aria-label="Select staking asset"
            aria-haspopup="dialog"
            onClick={() => setShowAssetModal(true)}
          >
            <img
              src="/wen/sat-icon-small.svg"
              alt=""
              width={20}
              height={20}
              aria-hidden="true"
            />
            <span>Satcoin</span>
            <span className="mine-rail-caret" aria-hidden="true">
              ▾
            </span>
          </button>
          <div className="mine-sub-topbar-stats" aria-label="Staking summary">
            <span title="Active Staked Pool">
              <b>{formatCompactNum(poolActive, 1)} WENSAT</b>
            </span>
            <span className="mine-hide-md" title="24h BTC stream remaining">
              <b>{formatBtcCompact(streamRemBtc)} BTC</b>
            </span>
            {estApyPct > 0 && (
              <span className="mine-hide-lg" title="Estimated BTC stream APY">
                <b className="mine-pnl-pos">{estApyPct.toFixed(1)}% APY</b>
              </span>
            )}
          </div>
        </div>

        <div className="mine-sub-topbar-right">
          {stats?.stakingAddress && (
            <a
              className="icon-btn"
              href={`https://solscan.io/account/${encodeURIComponent(stats.stakingAddress)}${solscanCluster}`}
              target="_blank"
              rel="noreferrer"
              aria-label="Open Staking Pool on Solscan"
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

      {/* 2. 3-Column Independently Scrollable Staking Deck */}
      <div className="mine-stake-deck">
        {/* LEFT COLUMN: Your Position + Protocol Pool + Wallet */}
        <aside className="mine-stake-left" aria-label="Your staking position">
          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <h2>Your Position</h2>
              <span className="mine-muted-note">{currentSharePct}%</span>
            </div>
            <div className="mine-asset-block">
              <div className="mine-asset-block-head">
                <span>Staked</span>
                <b>{formatCompactNum(userTotalStaked, 2)} WENSAT</b>
              </div>
              <div className="mine-asset-meter-track">
                <i
                  style={{
                    width: `${Math.max(userActiveRatio > 0 ? 3 : 0, userActiveRatio)}%`,
                    background: "var(--wt-ok-fill)",
                  }}
                />
              </div>
              <dl className="mine-asset-dl">
                <div>
                  <dt>Active</dt>
                  <dd>{userActive.toFixed(2)} WENSAT</dd>
                </div>
                <div>
                  <dt>Pending Warmup</dt>
                  <dd>{userPending.toFixed(2)} WENSAT</dd>
                </div>
                <div>
                  <dt>Claimable BTC</dt>
                  <dd className={claimableBtc > 0 ? "mine-pnl-pos" : ""}>
                    {formatBtcCompact(claimableBtc)} BTC
                  </dd>
                </div>
              </dl>
              {staking?.canActivate && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy || mainnetLocked || !selectedWalletId}
                  onClick={onActivate}
                >
                  Activate Mature Stake
                </button>
              )}
            </div>
          </article>

          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <h2>Protocol Pool</h2>
              <span className="mine-muted-note">13% fee share</span>
            </div>
            <div className="mine-asset-block">
              <dl className="mine-asset-dl">
                <div>
                  <dt>Active Pool</dt>
                  <dd>{formatCompactNum(poolActive, 1)} WENSAT</dd>
                </div>
                <div>
                  <dt>Pending</dt>
                  <dd>{formatCompactNum(poolPending, 1)} WENSAT</dd>
                </div>
                <div>
                  <dt>Queued SOL</dt>
                  <dd>{(stats?.treasuryBtcSolPending ?? 0).toFixed(3)} SOL</dd>
                </div>
                <div>
                  <dt>Paid Total</dt>
                  <dd className="mine-pnl-pos">
                    {formatBtcCompact(staking?.totalBtcDistributed ?? 0)} BTC
                  </dd>
                </div>
              </dl>
            </div>
          </article>

          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <h2>Wallet</h2>
            </div>
            <div className="mine-asset-block">
              <dl className="mine-asset-dl">
                <div>
                  <dt>Liquid</dt>
                  <dd>{walletSat.toFixed(2)} WENSAT</dd>
                </div>
                <div>
                  <dt>Min Stake</dt>
                  <dd>{minStake} WENSAT</dd>
                </div>
                <div>
                  <dt>Warmup</dt>
                  <dd>24h</dd>
                </div>
              </dl>
            </div>
          </article>
        </aside>

        {/* MIDDLE COLUMN: 4 KPIs + Rewards/Stream/Projections/Inflows SVG + Inflows|Contracts Tabs */}
        <div className="mine-stake-mid">
          <div className="mine-kpi-strip">
            <div className="wt-kpi-box">
              <span>Active Staked Pool</span>
              <strong>
                {poolActive.toLocaleString("en-US", {
                  maximumFractionDigits: 1,
                })}{" "}
                WENSAT
              </strong>
            </div>
            <div className="wt-kpi-box">
              <span>Pending Maturity</span>
              <strong>
                {poolPending.toLocaleString("en-US", {
                  maximumFractionDigits: 1,
                })}{" "}
                WENSAT
              </strong>
            </div>
            <div className="wt-kpi-box">
              <span>Total Distributed</span>
              <strong className="mine-pnl-pos">
                {(staking?.totalBtcDistributed ?? 0).toFixed(6)} BTC
              </strong>
            </div>
            <div className="wt-kpi-box">
              <span>Stream Remaining</span>
              <strong className="mine-cyan-text">
                {streamRemBtc.toFixed(6)} BTC
              </strong>
            </div>
          </div>

          <section className="wt-wpanel mine-subpanel" aria-label="BTC Rewards">
            <div className="mine-section-head">
              <div className="mine-perf-head-l">
                <h2>Rewards</h2>
                {hoveredInflow && (
                  <span className="mine-perf-hover-readout">
                    #{hoveredInflow.roundSlot} · +
                    {(hoveredInflow.poolSol * 0.013).toFixed(4)} SOL routed
                  </span>
                )}
              </div>
              <span className="mine-muted-note">
                Yield / 1k: {btcPer1kWensat.toFixed(6)} BTC
              </span>
            </div>

            <div className="mine-stake-reward-row">
              <div>
                <strong className="mine-big-num">
                  {claimableBtc.toFixed(6)} <small>BTC</small>
                </strong>
                <span className="mine-muted-note">
                  Pool share {currentSharePct}%
                </span>
              </div>
              <div className="mine-row-actions">
                {!staking?.canActivate && userPending > 0 && (
                  <button
                    type="button"
                    className="wt-btn-soft"
                    disabled
                    title="Warming up (24h maturity)"
                  >
                    Warming up
                  </button>
                )}
                <button
                  type="button"
                  className={
                    claimableBtc > 0 ? "wt-btn-rose-sm" : "wt-btn-soft"
                  }
                  disabled={
                    busy ||
                    mainnetLocked ||
                    !selectedWalletId ||
                    claimableBtc <= 0
                  }
                  onClick={onClaimBtc}
                >
                  Claim BTC Yield
                </button>
              </div>
            </div>

            {streamRemBtc > 0 && (
              <div className="mine-stream-progress">
                <div className="mine-stream-progress-head">
                  <span>24h BTC Stream</span>
                  <b>
                    {remStreamSec > 0 ? formatDuration(remStreamSec) : "Active"}
                    {userStreamShareBtc > 0
                      ? ` · Your share ${formatBtcCompact(userStreamShareBtc)} BTC`
                      : ""}
                  </b>
                </div>
                <div className="mine-asset-meter-track">
                  <i
                    style={{
                      width: `${Math.max(4, streamElapsedPct)}%`,
                      background: "var(--wt-ok-fill)",
                    }}
                  />
                </div>
              </div>
            )}

            <div className="mine-econ-strip" aria-label="BTC Yield Projections">
              <span>
                <em>Est. 24h</em>
                <b className="mine-pnl-pos">{estUser24hBtc.toFixed(6)} BTC</b>
              </span>
              <span>
                <em>Est. 7d</em>
                <b className="mine-pnl-pos">
                  {(estUser24hBtc * 7).toFixed(6)} BTC
                </b>
              </span>
              <span>
                <em>Est. 30d</em>
                <b className="mine-pnl-pos">
                  {(estUser24hBtc * 30).toFixed(6)} BTC
                </b>
              </span>
            </div>

            {inflowRounds.length > 0 &&
              (() => {
                const W = 520;
                const H = 96;
                const padL = 6;
                const padR = 6;
                const padT = 8;
                const padB = 18;
                const plotW = W - padL - padR;
                const plotH = H - padT - padB;
                const slotW = plotW / inflowRounds.length;
                const barW = Math.max(8, Math.min(28, slotW * 0.6));
                const hovX =
                  hoveredInflowIdx !== null
                    ? padL + hoveredInflowIdx * slotW + slotW / 2
                    : null;
                return (
                  <svg
                    className="mine-vol-svg mine-interactive-svg"
                    viewBox={`0 0 ${W} ${H}`}
                    role="img"
                    aria-label="Recent staker SOL inflows"
                    onMouseMove={(e) => {
                      const rect = e.currentTarget.getBoundingClientRect();
                      if (!rect.width) return;
                      const svgX = ((e.clientX - rect.left) / rect.width) * W;
                      const idx = Math.max(
                        0,
                        Math.min(
                          inflowRounds.length - 1,
                          Math.floor((svgX - padL) / slotW),
                        ),
                      );
                      setHoveredInflowIdx(idx);
                    }}
                    onMouseLeave={() => setHoveredInflowIdx(null)}
                  >
                    {hovX !== null && (
                      <line
                        x1={hovX}
                        y1={padT}
                        x2={hovX}
                        y2={padT + plotH}
                        stroke="var(--wt-text)"
                        strokeWidth="1"
                        strokeDasharray="2 2"
                        opacity="0.4"
                      />
                    )}
                    {inflowRounds.map((r, i) => {
                      const v = r.poolSol * 0.013;
                      const h = Math.max(3, (v / maxInflowSol) * plotH);
                      const x = padL + i * slotW + (slotW - barW) / 2;
                      const y = padT + plotH - h;
                      return (
                        <rect
                          key={r.roundSlot}
                          x={x}
                          y={y}
                          width={barW}
                          height={h}
                          rx="2.5"
                          fill="var(--wt-cyan)"
                          opacity={hoveredInflowIdx === i ? 1 : 0.8}
                        >
                          <title>
                            #{r.roundSlot}: +{v.toFixed(4)} SOL routed to
                            stakers
                          </title>
                        </rect>
                      );
                    })}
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
                      y={H - 3}
                      fill="var(--wt-muted)"
                      fontSize="9.5"
                    >
                      #{inflowRounds[0].roundSlot}
                    </text>
                    <text
                      x={W - padR}
                      y={H - 3}
                      textAnchor="end"
                      fill="var(--wt-muted)"
                      fontSize="9.5"
                    >
                      #{inflowRounds[inflowRounds.length - 1].roundSlot}
                    </text>
                  </svg>
                );
              })()}
          </section>

          <div className="mine-assets-mid-head">
            <div className="wt-seg" role="group" aria-label="Staking records">
              <button
                type="button"
                aria-pressed={midTab === "inflows"}
                onClick={() => setMidTab("inflows")}
              >
                Inflows{" "}
                {rounds.length > 0 && (
                  <span className="mine-tab-badge">{rounds.length}</span>
                )}
              </button>
              <button
                type="button"
                aria-pressed={midTab === "contracts"}
                onClick={() => setMidTab("contracts")}
              >
                Contracts
              </button>
            </div>
          </div>

          <div className="wt-wpanel mine-subpanel">
            {midTab === "inflows" ? (
              rounds.length > 0 ? (
                <div className="mine-table-scroll">
                  <table
                    className="mine-table"
                    aria-label="Recent staker flows"
                  >
                    <thead>
                      <tr>
                        <th>Round</th>
                        <th>Win</th>
                        <th>Pool</th>
                        <th>Miners</th>
                        <th>Est. Staker Share</th>
                      </tr>
                    </thead>
                    <tbody>
                      {rounds.slice(0, 14).map((r) => (
                        <tr key={r.roundSlot}>
                          <td>#{r.roundSlot}</td>
                          <td>{r.code}</td>
                          <td>{r.poolSol.toFixed(3)} SOL</td>
                          <td>{r.minerCount}</td>
                          <td className="mine-pnl-pos">
                            +{(r.poolSol * 0.013).toFixed(4)} SOL
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              ) : (
                <p className="mine-muted-note">
                  No staking inflows recorded yet.
                </p>
              )
            ) : stakingContracts.length > 0 ? (
              <div className="mine-addr-list">
                {stakingContracts.map((row) => (
                  <div key={row.key} className="mine-addr-row">
                    <span className="mine-addr-label">{row.label}</span>
                    <div className="mine-lp-row">
                      <code title={row.addr}>{shortAddr(row.addr)}</code>
                      <button
                        type="button"
                        className="icon-btn"
                        aria-label={`Copy ${row.label}`}
                        onClick={() => copyAddr(row.key, row.addr)}
                      >
                        {copiedKey === row.key ? (
                          <Check size={12} aria-hidden="true" />
                        ) : (
                          <Copy size={12} aria-hidden="true" />
                        )}
                      </button>
                      <a
                        className="icon-btn"
                        href={`https://solscan.io/account/${encodeURIComponent(row.addr)}${solscanCluster}`}
                        target="_blank"
                        rel="noreferrer"
                        aria-label={`Open ${row.label} on Solscan`}
                      >
                        <ExternalLink size={12} aria-hidden="true" />
                      </a>
                    </div>
                  </div>
                ))}
              </div>
            ) : (
              <p className="mine-muted-note">Contract addresses unavailable.</p>
            )}
          </div>
        </div>

        {/* RIGHT COLUMN: Sticky Stake | Unstake Composer (1:1 WEN) */}
        <aside
          className="wt-wpanel mine-stake-right"
          aria-label="Stake or unstake composer"
        >
          <div
            className="mine-composer-tabs"
            role="group"
            aria-label="Staking mode"
          >
            <button
              type="button"
              aria-pressed={mode === "stake"}
              onClick={() => setMode("stake")}
            >
              Stake
            </button>
            <button
              type="button"
              aria-pressed={mode === "unstake"}
              onClick={() => setMode("unstake")}
            >
              Unstake
            </button>
          </div>

          <div className="mine-stake-composer-body">
            <div className="mine-kv-row">
              <span>{mode === "stake" ? "Wallet" : "Staked"}</span>
              <strong>{sourceMax.toFixed(2)} WENSAT</strong>
            </div>

            <div className="mine-field">
              <label htmlFor="mine-stake-amount">Amount</label>
              <div className="mine-input-unit-wrap">
                <input
                  id="mine-stake-amount"
                  className="mine-amount-input"
                  inputMode="decimal"
                  value={amountStr}
                  onChange={(e) => setAmountStr(e.target.value)}
                />
                <span className="mine-input-unit">WENSAT</span>
              </div>
              <div className="mine-quick-chips">
                {[25, 50, 75, 100].map((pct) => (
                  <button
                    key={pct}
                    type="button"
                    className="mine-chip"
                    disabled={sourceMax <= 0}
                    onClick={() =>
                      setAmountStr(((sourceMax * pct) / 100).toFixed(2))
                    }
                  >
                    {pct === 100 ? "Max" : `${pct}%`}
                  </button>
                ))}
              </div>
            </div>

            <dl className="mine-asset-dl mine-stake-summary-dl">
              <div>
                <dt>Min Stake</dt>
                <dd>{minStake} WENSAT</dd>
              </div>
              <div>
                <dt>Projected Pool Share</dt>
                <dd>{projectedShare}%</dd>
              </div>
              <div>
                <dt>Est. 24h</dt>
                <dd className="mine-pnl-pos">{estProj24hBtc.toFixed(6)} BTC</dd>
              </div>
              <div>
                <dt>Est. 30d</dt>
                <dd className="mine-pnl-pos">
                  {(estProj24hBtc * 30).toFixed(6)} BTC
                </dd>
              </div>
              {mode === "stake" && userPending > 0 && (
                <div>
                  <dt>Pending Warmup</dt>
                  <dd className="mine-pnl-neg">24h reset</dd>
                </div>
              )}
            </dl>
          </div>

          <div className="mine-composer-foot">
            <button
              type="button"
              className="wt-btn-rose"
              disabled={
                busy ||
                mainnetLocked ||
                !selectedWalletId ||
                parsedSat <= 0 ||
                (mode === "stake" && parsedSat < minStake)
              }
              onClick={() =>
                mode === "stake" ? onStake(parsedSat) : onUnstake(parsedSat)
              }
            >
              {mode === "stake" ? "Stake WENSAT" : "Unstake WENSAT"}
            </button>
          </div>
        </aside>
      </div>

      {/* Asset Picker Modal */}
      {showAssetModal && (
        <Dialog title="Stake Asset" onClose={() => setShowAssetModal(false)}>
          <div className="mine-modal-form">
            <input
              type="search"
              className="mine-assets-filter-input"
              aria-label="Filter staking assets"
              placeholder="Search Satcoin, WENSAT…"
              value={assetQuery}
              onChange={(e) => setAssetQuery(e.target.value)}
              autoFocus
            />
            <div className="mine-side-list">
              {filteredAssets.map((a) => (
                <button
                  key={a.id}
                  type="button"
                  className="mine-asset-modal-row is-selected"
                  onClick={() => setShowAssetModal(false)}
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
                    <b>{a.poolLabel}</b>
                    <small className="mine-pnl-pos">{a.apyLabel}</small>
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
