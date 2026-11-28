import { useMemo, useState } from "react";
import { Check, Copy, ExternalLink } from "../../icons";
import type {
  LeaderboardResponse,
  PortfolioResponse,
  ProtocolStats,
  RoundTelemetry,
  StakingOverviewResponse,
} from "../../mining-lv1x";
import { RANGE_LABELS } from "../MineAllocationCurve";
import { formatBtcCompact, formatCompactNum } from "./MineLeftRail";

const SPECTRUM = [
  "#E0566F",
  "#D98466",
  "#6F7889",
  "#2FB88C",
  "#33A9B8",
] as const;

const RANGE_TEXT = [
  "var(--wt-danger)",
  "var(--wt-warn)",
  "var(--wt-muted)",
  "var(--wt-ok)",
  "var(--wt-cyan-text)",
] as const;

type AssetSubTab = "overview" | "miners" | "rounds" | "addresses";
type MinerFilter = "winners" | "active" | "missed";

function shortAddr(addr: string): string {
  if (!addr || addr.length <= 10) return addr || "—";
  return `${addr.slice(0, 4)}…${addr.slice(-4)}`;
}

interface MineAssetsPageProps {
  leaderboard: LeaderboardResponse | null;
  stats: ProtocolStats | null;
  staking?: StakingOverviewResponse | null;
  portfolio?: PortfolioResponse | null;
  round?: RoundTelemetry;
  cluster?: string;
  windowChoice: "24h" | "7d" | "30d" | "all";
  onWindowChange: (w: "24h" | "7d" | "30d" | "all") => void;
  onNavigateMine?: () => void;
  onNavigateStake?: () => void;
}

export function MineAssetsPage({
  leaderboard,
  stats,
  staking = null,
  portfolio = null,
  round,
  cluster = "devnet",
  windowChoice,
  onWindowChange,
  onNavigateMine,
  onNavigateStake,
}: MineAssetsPageProps) {
  const [tab, setTab] = useState<AssetSubTab>("overview");
  const [minerFilter, setMinerFilter] = useState<MinerFilter>("winners");
  const [assetQuery, setAssetQuery] = useState("");
  const [walletQuery, setWalletQuery] = useState("");
  const [copiedKey, setCopiedKey] = useState("");

  const rounds = leaderboard?.rounds ?? [];
  const miners = useMemo(() => {
    const q = walletQuery.trim().toLowerCase();
    return (leaderboard?.miners ?? []).filter((m) => {
      const matchesTab =
        minerFilter === "active"
          ? true
          : minerFilter === "winners"
            ? m.wins > 0
            : m.wins === 0;
      if (!matchesTab) return false;
      if (!q) return true;
      return (
        m.address.toLowerCase().includes(q) ||
        m.shortAddress.toLowerCase().includes(q)
      );
    });
  }, [leaderboard?.miners, minerFilter, walletQuery]);

  function copyAddr(key: string, addr: string) {
    if (!addr) return;
    void navigator.clipboard?.writeText(addr);
    setCopiedKey(key);
    window.setTimeout(() => setCopiedKey((c) => (c === key ? "" : c)), 1400);
  }

  const solscanCluster = cluster === "mainnet-beta" ? "" : "?cluster=devnet";
  const isBootstrap = stats?.phase === 0;
  const phaseLabel = stats?.phaseName
    ? stats.phaseName
    : isBootstrap
      ? "Bootstrap"
      : "Graduated";
  const phaseTone = isBootstrap ? "is-bootstrap" : "is-graduated";

  const mintedSat = stats?.mintedSat ?? 0;
  const maxSupplySat = stats?.maxSupplySat || 30_000_000;
  const mintedPct = Math.min(100, (mintedSat / maxSupplySat) * 100);
  const stakedPct = stats?.stakedPct ?? 0;
  const paidBtc =
    staking?.totalBtcDistributed ?? (stats?.btcTreasurySat ?? 0) / 1e8;
  const streamRemBtc = staking?.streamRemainingBtc ?? 0;

  const avgCrowdWinPct = useMemo(() => {
    if (rounds.length === 0) return 0;
    return (
      rounds.reduce(
        (sum, r) => sum + (r.crowdShares?.[r.winningRange ?? 2] ?? 0.2) * 100,
        0,
      ) / rounds.length
    );
  }, [rounds]);

  // Range Hit vs. Crowd Split comparison data
  const rangeCompare = useMemo(() => {
    const hits = [0, 0, 0, 0, 0];
    const crowdSums = [0, 0, 0, 0, 0];
    for (const r of rounds) {
      const w = r.winningRange ?? 2;
      if (w >= 0 && w <= 4) hits[w]++;
      for (let i = 0; i < 5; i++) {
        crowdSums[i] += (r.crowdShares?.[i] ?? 0.2) * (r.poolSol || 1);
      }
    }
    const hitSum = hits.reduce((a, b) => a + b, 0);
    const crowdSum = crowdSums.reduce((a, b) => a + b, 0);
    const hitPcts = hits.map((v) => (hitSum > 0 ? (v / hitSum) * 100 : 20));
    const crowdPcts = crowdSums.map((v) =>
      crowdSum > 0 ? (v / crowdSum) * 100 : 20,
    );
    const maxPct = Math.max(30, ...hitPcts, ...crowdPcts);
    return { hitPcts, crowdPcts, maxPct };
  }, [rounds]);

  const maxVol = Math.max(5, ...rounds.map((r) => r.poolSol));
  const chartW = 540;
  const chartH = 148;
  const padL = 8;
  const padR = 8;
  const padT = 16;
  const padB = 22;
  const plotW = chartW - padL - padR;
  const plotH = chartH - padT - padB;
  const gateY = padT + plotH - (5 / maxVol) * plotH;
  const chartRounds = useMemo(
    () => [...rounds.slice(0, 24)].reverse(),
    [rounds],
  );
  const barSlot = plotW / Math.max(1, chartRounds.length);
  const barW = Math.max(4, Math.min(18, barSlot * 0.62));
  const hitLinePts = chartRounds.map((r, i) => {
    const pct = Math.min(
      100,
      Math.max(0, (r.crowdShares?.[r.winningRange ?? 2] ?? 0.2) * 100),
    );
    const x = padL + i * barSlot + barSlot / 2;
    const y = padT + plotH - (pct / 100) * plotH;
    return `${x.toFixed(1)},${y.toFixed(1)}`;
  });

  const liveAssets = useMemo(
    () => [
      {
        id: "satcoin",
        name: "Satcoin",
        symbol: "WENSAT",
        oracle: round?.markPriceUsd
          ? `BTC $${Math.round(round.markPriceUsd).toLocaleString("en-US")}`
          : "BTC / USD",
        statusLabel: phaseLabel,
        statusTone: phaseTone,
        volumeLabel: `${formatCompactNum(leaderboard?.volumeSol ?? stats?.volume24hSol ?? 0, 2)} SOL`,
        winRateLabel: `${avgCrowdWinPct.toFixed(1)}%`,
        stakedLabel: `${stakedPct.toFixed(1)}%`,
        mintedLabel: `${formatCompactNum(mintedSat, 1)} / 30M`,
      },
    ],
    [
      round?.markPriceUsd,
      phaseLabel,
      phaseTone,
      leaderboard?.volumeSol,
      stats?.volume24hSol,
      avgCrowdWinPct,
      stakedPct,
      mintedSat,
    ],
  );

  const filteredAssets = useMemo(() => {
    const q = assetQuery.trim().toLowerCase();
    if (!q) return liveAssets;
    return liveAssets.filter(
      (a) =>
        a.name.toLowerCase().includes(q) ||
        a.symbol.toLowerCase().includes(q) ||
        a.oracle.toLowerCase().includes(q),
    );
  }, [liveAssets, assetQuery]);

  const coreContracts = [
    {
      key: "program",
      label: "Program",
      addr: stats?.programId ?? "",
      kind: "account" as const,
    },
    {
      key: "mint",
      label: "WENSAT Mint",
      addr: stats?.mintAddress ?? "",
      kind: "token" as const,
    },
    {
      key: "pool",
      label: "Raydium Pool",
      addr: stats?.poolAddress ?? "",
      kind: "account" as const,
    },
    {
      key: "treasury",
      label: "Treasury",
      addr: stats?.treasuryAddress ?? "",
      kind: "account" as const,
    },
  ];

  const addressGroups = [
    {
      title: "Core Protocol",
      rows: [
        {
          key: "program",
          label: "Mining Program",
          addr: stats?.programId ?? "",
          kind: "account" as const,
        },
        {
          key: "ledger",
          label: "Ledger",
          addr: stats?.ledgerId ?? "",
          kind: "account" as const,
        },
        {
          key: "runtime",
          label: "Protocol State",
          addr: stats?.runtimeAddress ?? "",
          kind: "account" as const,
        },
      ],
    },
    {
      title: "Tokens & Liquidity",
      rows: [
        {
          key: "mint",
          label: "WENSAT Token",
          addr: stats?.mintAddress ?? "",
          kind: "token" as const,
        },
        {
          key: "btcMint",
          label: "BTC Token",
          addr: stats?.btcMintAddress ?? "",
          kind: "token" as const,
        },
        {
          key: "pool",
          label: "Raydium Pool",
          addr: stats?.poolAddress ?? "",
          kind: "account" as const,
        },
      ],
    },
    {
      title: "Vaults & Staking",
      rows: [
        {
          key: "treasury",
          label: "Treasury",
          addr: stats?.treasuryAddress ?? "",
          kind: "account" as const,
        },
        {
          key: "staking",
          label: "Staking Pool",
          addr: stats?.stakingAddress ?? "",
          kind: "account" as const,
        },
      ],
    },
  ];

  return (
    <div
      className="mine-assets-page"
      aria-label="Protocol Assets and Leaderboard"
    >
      {/* 1. Asset Directory Card */}
      <section className="wt-wpanel mine-subpanel" aria-label="Live assets">
        <div className="mine-assets-list-bar">
          <div className="mine-assets-list-bar-left">
            <input
              type="search"
              className="mine-assets-filter-input"
              aria-label="Filter assets"
              placeholder="Filter assets…"
              value={assetQuery}
              onChange={(e) => setAssetQuery(e.target.value)}
            />
            <span className="mine-assets-live-count">
              {filteredAssets.length} live
            </span>
          </div>
          <div
            className="wt-seg"
            role="group"
            aria-label="Leaderboard timeframe"
          >
            {(["24h", "7d", "30d", "all"] as const).map((w) => (
              <button
                key={w}
                type="button"
                aria-pressed={windowChoice === w}
                onClick={() => onWindowChange(w)}
              >
                {w === "all" ? "All" : w}
              </button>
            ))}
          </div>
        </div>

        <div className="mine-table-scroll">
          <table className="mine-table" aria-label="Asset directory">
            <thead>
              <tr>
                <th>Asset</th>
                <th>Oracle</th>
                <th>Status</th>
                <th>SOL Mined</th>
                <th>Win Rate</th>
                <th>Staked</th>
                <th>Minted</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {filteredAssets.length === 0 ? (
                <tr>
                  <td colSpan={8} className="mine-muted-note">
                    No matching assets.
                  </td>
                </tr>
              ) : (
                filteredAssets.map((asset) => (
                  <tr key={asset.id}>
                    <td>
                      <div className="mine-asset-cell">
                        <img
                          src="/wen/sat-icon-small.svg"
                          alt=""
                          width={20}
                          height={20}
                          aria-hidden="true"
                        />
                        <b>{asset.name}</b>
                        <span>{asset.symbol}</span>
                      </div>
                    </td>
                    <td>{asset.oracle}</td>
                    <td>
                      <span className={`mine-rail-phase ${asset.statusTone}`}>
                        <i
                          className="mine-rail-status-dot"
                          aria-hidden="true"
                        />
                        {asset.statusLabel}
                      </span>
                    </td>
                    <td>{asset.volumeLabel}</td>
                    <td className="mine-pnl-pos">{asset.winRateLabel}</td>
                    <td>{asset.stakedLabel}</td>
                    <td>{asset.mintedLabel}</td>
                    <td>
                      {onNavigateMine && (
                        <button
                          type="button"
                          className="wt-btn-rose-sm"
                          onClick={onNavigateMine}
                        >
                          Mine →
                        </button>
                      )}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      {/* 2. Selected Asset Terminal Deck */}
      <div className="mine-assets-deck">
        {/* LEFT COLUMN: Asset Profile, Supply/Fee Split, Contracts */}
        <aside
          className="mine-assets-left"
          aria-label="Asset economics and contracts"
        >
          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <div className="mine-asset-cell">
                <img
                  src="/wen/sat-icon-small.svg"
                  alt=""
                  width={20}
                  height={20}
                  aria-hidden="true"
                />
                <b>Satcoin</b>
                <span>WENSAT</span>
              </div>
              {onNavigateStake && (
                <button
                  type="button"
                  className="mine-link-btn"
                  onClick={onNavigateStake}
                >
                  Stake →
                </button>
              )}
            </div>

            <div className="mine-asset-block">
              <div className="mine-asset-block-head">
                <span>Minted</span>
                <b>{formatCompactNum(mintedSat, 1)} / 30M</b>
              </div>
              <div className="mine-asset-meter-track">
                <i
                  style={{
                    width: `${Math.max(mintedPct > 0 ? 1.5 : 0, mintedPct)}%`,
                    background: "var(--wt-ok-fill)",
                  }}
                />
              </div>
              <dl className="mine-asset-dl">
                <div>
                  <dt>Staked</dt>
                  <dd>
                    {formatCompactNum(stats?.totalStakedSat ?? 0, 1)} (
                    {stakedPct.toFixed(1)}%)
                  </dd>
                </div>
                <div>
                  <dt>BTC Paid</dt>
                  <dd className="mine-pnl-pos">
                    {formatBtcCompact(paidBtc)} BTC
                  </dd>
                </div>
                <div>
                  <dt>24h Stream</dt>
                  <dd>{formatBtcCompact(streamRemBtc)} BTC</dd>
                </div>
                <div>
                  <dt>LP Burned</dt>
                  <dd>{(stats?.lpBurnedSol ?? 0).toFixed(2)} SOL</dd>
                </div>
              </dl>
            </div>

            <div className="mine-asset-block">
              <div className="mine-asset-block-head">
                <span>Fee Flow</span>
                <b>{isBootstrap ? "90 / 10" : "72 / 13 / 10 / 5"}</b>
              </div>
              {isBootstrap ? (
                <div
                  className="mine-fee-flow-bar"
                  role="img"
                  aria-label="90% Burned LP SOL, 10% Operations"
                >
                  <i style={{ width: "90%", background: "var(--wt-coral)" }} />
                  <i style={{ width: "10%", background: "var(--wt-muted)" }} />
                </div>
              ) : (
                <div
                  className="mine-fee-flow-bar"
                  role="img"
                  aria-label="72% Miners BTC, 13% Stakers BTC, 10% Operations, 5% Burned LP"
                >
                  <i
                    style={{ width: "72%", background: "var(--wt-ok-fill)" }}
                  />
                  <i style={{ width: "13%", background: "var(--wt-cyan)" }} />
                  <i style={{ width: "10%", background: "var(--wt-muted)" }} />
                  <i style={{ width: "5%", background: "var(--wt-coral)" }} />
                </div>
              )}
            </div>
          </article>

          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <h2>Contracts</h2>
              <button
                type="button"
                className="mine-link-btn"
                onClick={() => setTab("addresses")}
              >
                All →
              </button>
            </div>
            <div className="mine-addr-list">
              {coreContracts.map((row) => (
                <div key={row.key} className="mine-addr-row">
                  <span className="mine-addr-label">{row.label}</span>
                  {row.addr ? (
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
                        href={`https://solscan.io/${row.kind}/${encodeURIComponent(row.addr)}${solscanCluster}`}
                        target="_blank"
                        rel="noreferrer"
                        aria-label={`Open ${row.label} on Solscan`}
                      >
                        <ExternalLink size={12} aria-hidden="true" />
                      </a>
                    </div>
                  ) : (
                    <span className="mine-muted-note">—</span>
                  )}
                </div>
              ))}
            </div>
          </article>
        </aside>

        {/* MAIN COLUMN: Analytics | Miners | Rounds | Addresses */}
        <div className="mine-assets-mid">
          <div className="mine-subpage-head">
            <div
              className="wt-tabs-underline"
              role="tablist"
              aria-label="Assets views"
            >
              <button
                type="button"
                role="tab"
                aria-selected={tab === "overview"}
                onClick={() => setTab("overview")}
              >
                Analytics
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={tab === "miners"}
                onClick={() => setTab("miners")}
              >
                Miners ({leaderboard?.miners?.length ?? 0})
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={tab === "rounds"}
                onClick={() => setTab("rounds")}
              >
                Rounds ({rounds.length})
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={tab === "addresses"}
                onClick={() => setTab("addresses")}
              >
                Addresses
              </button>
            </div>

            {tab === "miners" && (
              <div className="mine-row-actions">
                <div className="wt-seg" role="group" aria-label="Miner filter">
                  {(
                    [
                      ["winners", "Winners"],
                      ["active", "Active"],
                      ["missed", "Missed"],
                    ] as const
                  ).map(([k, lbl]) => (
                    <button
                      key={k}
                      type="button"
                      aria-pressed={minerFilter === k}
                      onClick={() => setMinerFilter(k)}
                    >
                      {lbl}
                    </button>
                  ))}
                </div>
                <input
                  type="search"
                  className="mine-assets-filter-input"
                  aria-label="Filter wallets"
                  placeholder="Wallet…"
                  value={walletQuery}
                  onChange={(e) => setWalletQuery(e.target.value)}
                />
              </div>
            )}
          </div>

          {tab === "overview" && (
            <div className="mine-assets-overview">
              <div className="mine-kpi-strip">
                <div className="wt-kpi-box">
                  <span>SOL Mined ({windowChoice})</span>
                  <strong>
                    {(leaderboard?.volumeSol ?? 0).toFixed(2)} SOL
                  </strong>
                </div>
                <div className="wt-kpi-box">
                  <span>Crowd Win Rate</span>
                  <strong className="mine-pnl-pos">
                    {avgCrowdWinPct.toFixed(1)}%
                  </strong>
                </div>
                <div className="wt-kpi-box">
                  <span>SAT Awarded</span>
                  <strong>
                    {formatCompactNum(leaderboard?.satAwarded ?? 0, 1)} SAT
                  </strong>
                </div>
                <div className="wt-kpi-box">
                  <span>Active Miners</span>
                  <strong>{leaderboard?.minersCount ?? 0}</strong>
                </div>
              </div>

              <article className="wt-wpanel mine-subpanel">
                <div className="mine-section-head">
                  <h2>Range Hits vs. Crowd Split</h2>
                  <span className="mine-muted-note">
                    ±{((round?.innerBps ?? 5) / 100).toFixed(2)}% / ±
                    {((round?.outerBps ?? 20) / 100).toFixed(2)}%
                  </span>
                </div>
                <div className="mine-range-compare-bars">
                  {RANGE_LABELS.map((letter, i) => (
                    <div
                      key={letter}
                      className="mine-rc-col"
                      title={`${letter}: Actual ${rangeCompare.hitPcts[i].toFixed(1)}% · Crowd ${rangeCompare.crowdPcts[i].toFixed(1)}%`}
                    >
                      <div className="mine-rc-pair">
                        <div className="mine-rc-track">
                          <i
                            style={{
                              height: `${Math.max(4, (rangeCompare.hitPcts[i] / rangeCompare.maxPct) * 100)}%`,
                              background: SPECTRUM[i],
                            }}
                          />
                        </div>
                        <div className="mine-rc-track">
                          <i
                            style={{
                              height: `${Math.max(4, (rangeCompare.crowdPcts[i] / rangeCompare.maxPct) * 100)}%`,
                              background: SPECTRUM[i],
                              opacity: 0.36,
                            }}
                          />
                        </div>
                      </div>
                      <b style={{ color: RANGE_TEXT[i] }}>{letter}</b>
                      <small className="mine-muted-note">
                        {Math.round(rangeCompare.hitPcts[i])}% /{" "}
                        {Math.round(rangeCompare.crowdPcts[i])}%
                      </small>
                    </div>
                  ))}
                </div>
              </article>

              <article className="wt-wpanel mine-vol-chart-panel">
                <div className="mine-section-head">
                  <h2>Volume &amp; Hit Rate</h2>
                  <span className="mine-muted-note">
                    {(leaderboard?.volumeSol ?? 0).toFixed(1)} SOL ·{" "}
                    {avgCrowdWinPct.toFixed(1)}%
                  </span>
                </div>
                <svg
                  className="mine-vol-svg"
                  viewBox={`0 0 ${chartW} ${chartH}`}
                  role="img"
                  aria-label="Volume and hit rate over settled rounds"
                >
                  <line
                    x1={padL}
                    y1={gateY}
                    x2={chartW - padR}
                    y2={gateY}
                    stroke="#D98466"
                    strokeWidth="1"
                    strokeDasharray="4 4"
                  />
                  {chartRounds.map((r, i) => {
                    const h = Math.max(4, (r.poolSol / maxVol) * plotH);
                    const x = padL + i * barSlot + (barSlot - barW) / 2;
                    const y = padT + plotH - h;
                    return (
                      <rect
                        key={r.roundSlot}
                        x={x}
                        y={y}
                        width={barW}
                        height={h}
                        rx="2"
                        fill={r.poolSol >= 5 ? "#2FB88C" : "#33A9B8"}
                        opacity={r.poolSol >= 5 ? 0.68 : 0.45}
                      >
                        <title>
                          #{r.roundSlot}: {r.poolSol.toFixed(2)} SOL ({r.code})
                        </title>
                      </rect>
                    );
                  })}
                  {chartRounds.length > 1 && (
                    <polyline
                      fill="none"
                      stroke="#2FB88C"
                      strokeWidth="2"
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      points={hitLinePts.join(" ")}
                    />
                  )}
                </svg>
              </article>

              <article
                className="wt-wpanel mine-subpanel"
                aria-label="Your benchmark"
              >
                <div className="mine-section-head">
                  <h2>Your Benchmark</h2>
                  <span className="mine-muted-note">
                    {portfolio?.claimItems?.length ?? 0} pending claims
                  </span>
                </div>
                <div className="mine-benchmark-strip">
                  <div className="wt-kpi-box">
                    <span>Commits</span>
                    <strong>{portfolio?.history?.length ?? 0}</strong>
                  </div>
                  <div className="wt-kpi-box">
                    <span>SOL Ready</span>
                    <strong>
                      {(portfolio?.claimableSol ?? 0).toFixed(3)} SOL
                    </strong>
                  </div>
                  <div className="wt-kpi-box">
                    <span>Vested SAT</span>
                    <strong>
                      {(portfolio?.vestedSat ?? 0).toFixed(1)} SAT
                    </strong>
                  </div>
                  <div className="wt-kpi-box">
                    <span>BTC Ready</span>
                    <strong>
                      {formatBtcCompact(portfolio?.claimableBtc ?? 0)} BTC
                    </strong>
                  </div>
                </div>
              </article>
            </div>
          )}

          {tab === "miners" && (
            <div className="wt-wpanel mine-subpanel">
              <div className="mine-table-scroll">
                <table className="mine-table" aria-label="Miners leaderboard">
                  <thead>
                    <tr>
                      <th>Wallet</th>
                      <th>Rounds</th>
                      <th>Wins</th>
                      <th>Committed</th>
                      <th>Net SOL</th>
                      <th>SAT Earned</th>
                    </tr>
                  </thead>
                  <tbody>
                    {miners.length === 0 ? (
                      <tr>
                        <td colSpan={6} className="mine-muted-note">
                          No miners matching {minerFilter} filter yet.
                        </td>
                      </tr>
                    ) : (
                      miners.map((m) => (
                        <tr key={m.address}>
                          <td className="f-mono">{m.shortAddress}</td>
                          <td>{m.rounds}</td>
                          <td>{m.wins}</td>
                          <td>{m.committedSol.toFixed(3)} SOL</td>
                          <td
                            className={
                              m.netSol > 0
                                ? "mine-pnl-pos"
                                : m.netSol < 0
                                  ? "mine-pnl-neg"
                                  : "mine-pnl-flat"
                            }
                          >
                            {m.netSol >= 0 ? "+" : "−"}
                            {Math.abs(m.netSol).toFixed(3)} SOL
                          </td>
                          <td>{m.earnedSat.toFixed(2)} SAT</td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              </div>
            </div>
          )}

          {tab === "rounds" && (
            <div className="wt-wpanel mine-subpanel">
              <div className="mine-table-scroll">
                <table className="mine-table" aria-label="Historical rounds">
                  <thead>
                    <tr>
                      <th>Round</th>
                      <th>Winning</th>
                      <th>Move</th>
                      <th>Pool SOL</th>
                      <th>Crowd Split</th>
                      <th>SAT Awarded</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rounds.map((r) => (
                      <tr key={r.roundSlot}>
                        <td>#{r.roundSlot}</td>
                        <td>
                          <span
                            className="mine-range-pill"
                            style={{
                              color:
                                RANGE_TEXT[r.winningRange ?? 2] ??
                                "var(--wt-muted)",
                            }}
                          >
                            {r.code}
                          </span>
                        </td>
                        <td>
                          {r.moveBps >= 0 ? "+" : ""}
                          {(r.moveBps / 100).toFixed(2)}%
                        </td>
                        <td>{r.poolSol.toFixed(2)} SOL</td>
                        <td>
                          <div className="mine-crowd-bar">
                            {r.crowdShares.map((s, i) => (
                              <i
                                key={i}
                                style={{
                                  width: `${Math.max(2, s * 100)}%`,
                                  background: SPECTRUM[i],
                                }}
                              />
                            ))}
                          </div>
                        </td>
                        <td>{r.minerSat.toFixed(1)} SAT</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          )}

          {tab === "addresses" && (
            <div className="mine-addr-grid">
              {addressGroups.map((group) => (
                <article key={group.title} className="wt-wpanel mine-addr-card">
                  <div className="mine-section-head">
                    <h2>{group.title}</h2>
                  </div>
                  <div className="mine-addr-list">
                    {group.rows.map((row) => (
                      <div key={row.key} className="mine-addr-row">
                        <span className="mine-addr-label">{row.label}</span>
                        {row.addr ? (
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
                              href={`https://solscan.io/${row.kind}/${encodeURIComponent(row.addr)}${solscanCluster}`}
                              target="_blank"
                              rel="noreferrer"
                              aria-label={`Open ${row.label} on Solscan`}
                            >
                              <ExternalLink size={12} aria-hidden="true" />
                            </a>
                          </div>
                        ) : (
                          <span className="mine-muted-note">—</span>
                        )}
                      </div>
                    ))}
                  </div>
                </article>
              ))}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
