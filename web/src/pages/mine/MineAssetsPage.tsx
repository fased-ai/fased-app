import { useMemo, useState } from "react";
import { Dialog } from "../../components/shared";
import { Check, Copy, ExternalLink } from "../../icons";
import type {
  LeaderboardMiner,
  LeaderboardResponse,
  PortfolioResponse,
  ProtocolStats,
  RoundTelemetry,
  StakingOverviewResponse,
} from "../../mining-lv1x";
import { RANGE_LABELS, RANGE_SPECTRUM_COLORS } from "../MineAllocationCurve";
import { formatBtcCompact, formatCompactNum } from "./MineLeftRail";

const RANGE_TEXT = [
  "var(--wt-danger)",
  "var(--wt-warn)",
  "var(--wt-muted)",
  "var(--wt-ok)",
  "var(--wt-cyan-text)",
] as const;

type AssetSubTab = "overview" | "miners" | "rounds";
type MinerFilter = "winners" | "active" | "missed";
type SideMinerMode = "winners" | "active";

function shortAddr(addr: string): string {
  if (!addr || addr.length <= 10) return addr || "—";
  return `${addr.slice(0, 4)}…${addr.slice(-4)}`;
}

function formatCountdown(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  const m = Math.floor(s / 60);
  const rem = s % 60;
  return `${String(m).padStart(2, "0")}:${String(rem).padStart(2, "0")}`;
}

function normalizeCountsToWeightsBps(counts: readonly number[]): number[] {
  const nums = [0, 1, 2, 3, 4].map((i) => Math.max(0, Number(counts[i] ?? 0)));
  const sum = nums.reduce((a, b) => a + b, 0);
  if (sum <= 0) return [2000, 2000, 2000, 2000, 2000];
  const raw = nums.map((v) => Math.round((v / sum) * 100) * 100);
  let diff = 10000 - raw.reduce((a, b) => a + b, 0);
  let bestIdx = 0;
  for (let i = 1; i < 5; i++) if (nums[i] > nums[bestIdx]) bestIdx = i;
  raw[bestIdx] = Math.max(0, raw[bestIdx] + diff);
  diff = 10000 - raw.reduce((a, b) => a + b, 0);
  if (diff !== 0) raw[2] = Math.max(0, raw[2] + diff);
  return raw;
}

function PhaseShieldIcon({ isBootstrap }: { isBootstrap: boolean }) {
  return (
    <svg
      viewBox="0 0 24 24"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.85"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {isBootstrap ? (
        <path d="M13 2L4 14h7l-1 8 9-12h-7l1-8z" />
      ) : (
        <path d="M9 12l2 2 4-4 M12 3l7 4v5c0 4.5-3 7.5-7 9-4-1.5-7-4.5-7-9V7l7-4z" />
      )}
    </svg>
  );
}

interface MineAssetsPageProps {
  leaderboard: LeaderboardResponse | null;
  stats: ProtocolStats | null;
  staking?: StakingOverviewResponse | null;
  portfolio?: PortfolioResponse | null;
  round?: RoundTelemetry;
  countdownSec?: number;
  cluster?: string;
  windowChoice: "24h" | "7d" | "30d" | "all";
  onWindowChange: (w: "24h" | "7d" | "30d" | "all") => void;
  onNavigateMine?: () => void;
  onNavigateStake?: () => void;
  onUseCurve?: (weightsBps: number[]) => void;
}

export function MineAssetsPage({
  leaderboard,
  stats,
  staking = null,
  portfolio = null,
  round,
  countdownSec = 0,
  cluster = "devnet",
  windowChoice,
  onWindowChange,
  onNavigateMine,
  onNavigateStake,
  onUseCurve,
}: MineAssetsPageProps) {
  const [tab, setTab] = useState<AssetSubTab>("overview");
  const [minerFilter, setMinerFilter] = useState<MinerFilter>("winners");
  const [sideMinerMode, setSideMinerMode] = useState<SideMinerMode>("winners");
  const [roundRangeFilter, setRoundRangeFilter] = useState<number | null>(null);
  const [selectedRoundSlot, setSelectedRoundSlot] = useState<number | null>(
    null,
  );
  const [hoveredVolIdx, setHoveredVolIdx] = useState<number | null>(null);
  const [showAssetModal, setShowAssetModal] = useState(false);
  const [showAllContracts, setShowAllContracts] = useState(false);
  const [inspectedMiner, setInspectedMiner] = useState<{
    miner: LeaderboardMiner;
    rank: number;
  } | null>(null);
  const [assetQuery, setAssetQuery] = useState("");
  const [walletQuery, setWalletQuery] = useState("");
  const [copiedKey, setCopiedKey] = useState("");

  const rounds = leaderboard?.rounds ?? [];
  const allMiners = leaderboard?.miners ?? [];

  const miners = useMemo(() => {
    const q = walletQuery.trim().toLowerCase();
    return allMiners.filter((m) => {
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
  }, [allMiners, minerFilter, walletQuery]);

  const ownerAddr = portfolio?.walletPublicKey ?? "";
  const userRankInfo = useMemo(() => {
    if (!ownerAddr) return null;
    const idx = allMiners.findIndex((m) => m.address === ownerAddr);
    return idx >= 0 ? { rank: idx + 1, row: allMiners[idx] } : null;
  }, [ownerAddr, allMiners]);

  const sideMiners = useMemo(() => {
    const copy = [...allMiners];
    if (sideMinerMode === "winners") {
      copy.sort((a, b) => b.netSol - a.netSol || b.wins - a.wins);
    } else {
      copy.sort(
        (a, b) => b.committedSol - a.committedSol || b.rounds - a.rounds,
      );
    }
    return copy.slice(0, 10);
  }, [allMiners, sideMinerMode]);

  const filteredRounds = useMemo(() => {
    if (roundRangeFilter === null) return rounds;
    return rounds.filter((r) => r.winningRange === roundRangeFilter);
  }, [rounds, roundRangeFilter]);

  const activeRound = useMemo(() => {
    if (!rounds.length) return null;
    if (selectedRoundSlot !== null) {
      const found = rounds.find((r) => r.roundSlot === selectedRoundSlot);
      if (found) return found;
    }
    return rounds[0];
  }, [rounds, selectedRoundSlot]);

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
  const remainingSat = Math.max(0, maxSupplySat - mintedSat);
  const mintedPct = Math.min(100, (mintedSat / maxSupplySat) * 100);
  const stakedPct = stats?.stakedPct ?? 0;
  const paidBtc =
    staking?.totalBtcDistributed ?? (stats?.btcTreasurySat ?? 0) / 1e8;
  const streamRemBtc = staking?.streamRemainingBtc ?? 0;
  const lpPriceSol =
    (stats?.lpSat ?? 0) > 0 && (stats?.lpSol ?? 0) > 0
      ? (stats?.lpSol ?? 0) / (stats?.lpSat ?? 1)
      : 0;
  const liveApyPct = useMemo(() => {
    const activeWensat = staking?.totalActiveSat ?? stats?.totalStakedSat ?? 0;
    if (activeWensat <= 0 || streamRemBtc <= 0) return null;
    const btcUsd = round?.markPriceUsd ?? 0;
    const wensatUsd = lpPriceSol > 0 ? lpPriceSol * 150 : 0;
    if (btcUsd <= 0 || wensatUsd <= 0) return null;
    const annualUsd = streamRemBtc * 365 * btcUsd;
    const stakedUsd = activeWensat * wensatUsd;
    return stakedUsd > 0 ? (annualUsd / stakedUsd) * 100 : null;
  }, [
    staking?.totalActiveSat,
    stats?.totalStakedSat,
    streamRemBtc,
    round?.markPriceUsd,
    lpPriceSol,
  ]);

  const avgCrowdWinPct = useMemo(() => {
    if (rounds.length === 0) return 0;
    return (
      rounds.reduce(
        (sum, r) => sum + (r.crowdShares?.[r.winningRange ?? 2] ?? 0.2) * 100,
        0,
      ) / rounds.length
    );
  }, [rounds]);

  const avgPoolSol = useMemo(() => {
    if (!rounds.length) return 0;
    return rounds.reduce((s, r) => s + r.poolSol, 0) / rounds.length;
  }, [rounds]);

  // Range Hit vs. Crowd Split + Edge delta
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
    const hitWeightsBps = normalizeCountsToWeightsBps(hits);
    return { hits, hitPcts, crowdPcts, maxPct, hitSum, hitWeightsBps };
  }, [rounds]);

  // Market Regime & Last-24 Ribbon
  const regimeStats = useMemo(() => {
    const sample = rounds.slice(0, 144);
    const total = sample.length;
    const avgAbsBps =
      total > 0
        ? sample.reduce((s, r) => s + Math.abs(r.moveBps ?? 0), 0) / total
        : 0;
    const outerBps = round?.outerBps ?? 20;
    const ratio = outerBps > 0 ? avgAbsBps / outerBps : 0;
    const label =
      total === 0
        ? "—"
        : ratio < 0.35
          ? "Calm"
          : ratio > 0.85
            ? "Volatile"
            : "Normal";
    const tone =
      ratio < 0.35 ? "is-calm" : ratio > 0.85 ? "is-volatile" : "is-normal";
    const tailHits = rangeCompare.hits[0] + rangeCompare.hits[4];
    const tailPct =
      rangeCompare.hitSum > 0 ? (tailHits / rangeCompare.hitSum) * 100 : 0;
    const gateHits = sample.filter((r) => r.poolSol >= 5).length;
    return {
      avgAbsPct: (avgAbsBps / 100).toFixed(2),
      tailPct: tailPct.toFixed(0),
      gateHits,
      gateTotal: total,
      label,
      tone,
      ribbon: rounds.slice(0, 24),
    };
  }, [rounds, round?.outerBps, rangeCompare.hits, rangeCompare.hitSum]);

  // Volume & Hit Rate SVG with instant hover crosshair
  const chartRounds = useMemo(
    () => [...rounds.slice(0, 24)].reverse(),
    [rounds],
  );
  const maxVol = Math.max(5, ...chartRounds.map((r) => r.poolSol));
  const chartW = 540;
  const chartH = 148;
  const padL = 8;
  const padR = 8;
  const padT = 16;
  const padB = 22;
  const plotW = chartW - padL - padR;
  const plotH = chartH - padT - padB;
  const gateY = padT + plotH - (5 / maxVol) * plotH;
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
  const hoveredVolRound =
    hoveredVolIdx !== null && chartRounds[hoveredVolIdx]
      ? chartRounds[hoveredVolIdx]
      : null;
  const hoveredVolX =
    hoveredVolIdx !== null
      ? padL + hoveredVolIdx * barSlot + barSlot / 2
      : null;

  const liveAssets = useMemo(
    () => [
      {
        id: "satcoin",
        name: "Satcoin",
        symbol: "WENSAT",
        oracle: round?.markPriceUsd
          ? `BTC $${Math.round(round.markPriceUsd).toLocaleString("en-US")}`
          : "BTC / USD · 10m",
        statusLabel: phaseLabel,
        statusTone: phaseTone,
        volumeLabel: `${formatCompactNum(leaderboard?.volumeSol ?? stats?.volume24hSol ?? 0, 2)} SOL`,
        winRateLabel: `${avgCrowdWinPct.toFixed(1)}%`,
      },
    ],
    [
      round?.markPriceUsd,
      phaseLabel,
      phaseTone,
      leaderboard?.volumeSol,
      stats?.volume24hSol,
      avgCrowdWinPct,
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
      label: "LP",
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
          label: "LP Pool",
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

  const exportRoundsCsv = () => {
    if (!rounds.length || typeof document === "undefined") return;
    const header = "round,winning_range,move_bps,pool_sol,miners,wensat_issued";
    const rows = rounds.map((r) =>
      [
        r.roundSlot,
        r.code,
        r.moveBps,
        r.poolSol.toFixed(6),
        r.minerCount,
        r.minerSat.toFixed(6),
      ].join(","),
    );
    const blob = new Blob([[header, ...rows].join("\n")], {
      type: "text/csv;charset=utf-8",
    });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `fased-satcoin-rounds-${windowChoice}.csv`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  // Observed allocation curve for inspected miner (derived from crowd / hit profile)
  const inspectedCurveWeights = useMemo(() => {
    if (!inspectedMiner) return [2000, 2000, 2000, 2000, 2000];
    return rangeCompare.hitWeightsBps;
  }, [inspectedMiner, rangeCompare.hitWeightsBps]);

  const btcFormatted =
    round?.markPriceUsd && round.markPriceUsd > 0
      ? `$${Math.round(round.markPriceUsd).toLocaleString("en-US")}`
      : null;

  return (
    <div
      className="mine-assets-terminal"
      aria-label="Protocol Assets and Leaderboard"
    >
      {/* 1. Slim Pinned Asset Topbar (1:1 WEN) */}
      <div className="mine-sub-topbar">
        <div className="mine-sub-topbar-left">
          <button
            type="button"
            className="mine-asset-picker-btn"
            aria-label="Select asset"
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
          <span
            className={`mine-phase-ico ${phaseTone}`}
            aria-label={phaseLabel}
            title={isBootstrap ? phaseLabel : `${phaseLabel} · LP Live`}
          >
            <PhaseShieldIcon isBootstrap={isBootstrap} />
          </span>
          {btcFormatted && (
            <div className="mine-sub-topbar-stats" aria-label="Live oracle">
              <span title="Oracle BTC / USD">
                <b>{btcFormatted}</b>
              </span>
            </div>
          )}
        </div>

        <div className="mine-sub-topbar-right">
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

      {/* 2. 3-Column Independently Scrollable Terminal Deck */}
      <div className="mine-assets-deck mine-assets-deck-3col">
        {/* LEFT COLUMN: Supply, Staking, LP, Contracts */}
        <aside
          className="mine-assets-left"
          aria-label="Asset economics and contracts"
        >
          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <h2>Supply</h2>
              <span className="mine-muted-note">{mintedPct.toFixed(2)}%</span>
            </div>
            <div className="mine-asset-block">
              <div className="mine-asset-block-head">
                <span>Minted</span>
                <b>{formatCompactNum(mintedSat, 1)} / 30M WENSAT</b>
              </div>
              <div className="mine-asset-meter-track">
                <i
                  style={{
                    width: `${Math.max(mintedPct > 0 ? 1.5 : 0, mintedPct)}%`,
                    background: "var(--wt-ok-fill)",
                  }}
                />
                <i
                  className="is-overlay"
                  style={{
                    width: `${Math.min(mintedPct, (mintedPct * stakedPct) / 100)}%`,
                    background: "var(--wt-cyan)",
                  }}
                />
              </div>
              <dl className="mine-asset-dl">
                <div>
                  <dt>Remaining</dt>
                  <dd>{formatCompactNum(remainingSat, 1)} WENSAT</dd>
                </div>
              </dl>
              <div className="mine-asset-split-row">
                <div className="mine-asset-block-head">
                  <span>Fee Flow</span>
                  <b>{isBootstrap ? "90 / 10" : "72 / 13 / 10 / 5"}</b>
                </div>
                {isBootstrap ? (
                  <div
                    className="mine-fee-flow-bar"
                    role="img"
                    aria-label="90% LP SOL, 10% Operations"
                  >
                    <i
                      style={{ width: "90%", background: "var(--wt-coral)" }}
                    />
                    <i
                      style={{ width: "10%", background: "var(--wt-muted)" }}
                    />
                  </div>
                ) : (
                  <div
                    className="mine-fee-flow-bar"
                    role="img"
                    aria-label="72% Miners BTC, 13% Stakers BTC, 10% Operations, 5% LP"
                  >
                    <i
                      style={{ width: "72%", background: "var(--wt-ok-fill)" }}
                    />
                    <i style={{ width: "13%", background: "var(--wt-cyan)" }} />
                    <i
                      style={{ width: "10%", background: "var(--wt-muted)" }}
                    />
                    <i style={{ width: "5%", background: "var(--wt-coral)" }} />
                  </div>
                )}
              </div>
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
                  Stake →
                </button>
              )}
            </div>
            <div className="mine-asset-block">
              <dl className="mine-asset-dl">
                <div>
                  <dt>BTC APY</dt>
                  <dd className={liveApyPct !== null ? "mine-pnl-pos" : ""}>
                    {liveApyPct !== null ? `${liveApyPct.toFixed(1)}%` : "—"}
                  </dd>
                </div>
                <div>
                  <dt>Staked</dt>
                  <dd>
                    {formatCompactNum(stats?.totalStakedSat ?? 0, 1)} WENSAT (
                    {stakedPct.toFixed(1)}%)
                  </dd>
                </div>
                <div>
                  <dt>Paid</dt>
                  <dd className="mine-pnl-pos">
                    {formatBtcCompact(paidBtc)} BTC
                  </dd>
                </div>
                <div>
                  <dt>24h Stream</dt>
                  <dd>{formatBtcCompact(streamRemBtc)} BTC</dd>
                </div>
                <div>
                  <dt>Queued</dt>
                  <dd>{(stats?.treasuryBtcSolPending ?? 0).toFixed(3)} SOL</dd>
                </div>
              </dl>
            </div>
          </article>

          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <h2>LP</h2>
              {stats?.poolAddress && (
                <a
                  className="icon-btn"
                  href={`https://solscan.io/account/${encodeURIComponent(stats.poolAddress)}${solscanCluster}`}
                  target="_blank"
                  rel="noreferrer"
                  aria-label="Open LP on Solscan"
                  title="Solscan"
                >
                  <ExternalLink size={12} aria-hidden="true" />
                </a>
              )}
            </div>
            <div className="mine-asset-block">
              <dl className="mine-asset-dl mine-asset-dl-2col">
                <div>
                  <dt>Price</dt>
                  <dd>
                    {lpPriceSol > 0 ? `${lpPriceSol.toFixed(5)} SOL` : "—"}
                  </dd>
                </div>
                <div>
                  <dt>Pool TVL</dt>
                  <dd>{(stats?.lpSol ?? 0).toFixed(2)} SOL</dd>
                </div>
                <div>
                  <dt>LP WENSAT</dt>
                  <dd>{formatCompactNum(stats?.lpSat ?? 0, 1)}</dd>
                </div>
                <div>
                  <dt>LP Deepened</dt>
                  <dd>{(stats?.lpBurnedSol ?? 0).toFixed(2)} SOL</dd>
                </div>
              </dl>
            </div>
          </article>

          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <h2>Contracts</h2>
              <button
                type="button"
                className="mine-link-btn"
                onClick={() => setShowAllContracts(true)}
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

        {/* MIDDLE COLUMN: Sticky Tab Header + Analytics | Miners | Rounds */}
        <div className="mine-assets-mid">
          <div className="mine-assets-mid-head">
            <div className="wt-seg" role="tablist" aria-label="Assets views">
              <button
                type="button"
                role="tab"
                aria-selected={tab === "overview"}
                aria-pressed={tab === "overview"}
                onClick={() => setTab("overview")}
              >
                Analytics
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={tab === "miners"}
                aria-pressed={tab === "miners"}
                onClick={() => setTab("miners")}
              >
                Miners ({allMiners.length})
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={tab === "rounds"}
                aria-pressed={tab === "rounds"}
                onClick={() => setTab("rounds")}
              >
                Rounds ({rounds.length})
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

            {tab === "rounds" && rounds.length > 0 && (
              <button
                type="button"
                className="mine-link-btn"
                onClick={exportRoundsCsv}
                title="Export settled rounds as CSV"
              >
                CSV ↓
              </button>
            )}
          </div>

          {tab === "overview" && (
            <div className="mine-assets-overview">
              <div className="mine-kpi-strip">
                <div className="wt-kpi-box">
                  <span>Mined ({windowChoice})</span>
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
                  <span>Awarded</span>
                  <strong>
                    {formatCompactNum(leaderboard?.satAwarded ?? 0, 1)} WENSAT
                  </strong>
                </div>
                <div className="wt-kpi-box">
                  <span>Earned</span>
                  <strong className="mine-cyan-text">
                    {formatBtcCompact(paidBtc)} BTC
                  </strong>
                </div>
              </div>

              <article className="wt-wpanel mine-subpanel">
                <div className="mine-section-head">
                  <h2>Range Hits vs. Crowd Split</h2>
                  {onUseCurve ? (
                    <button
                      type="button"
                      className="mine-link-btn"
                      onClick={() => onUseCurve(rangeCompare.hitWeightsBps)}
                      title="Load historical A–E hit distribution into Mine composer"
                    >
                      Mine hit curve →
                    </button>
                  ) : (
                    <span className="mine-muted-note">
                      ±{((round?.innerBps ?? 5) / 100).toFixed(2)}% / ±
                      {((round?.outerBps ?? 20) / 100).toFixed(2)}%
                    </span>
                  )}
                </div>
                <div className="mine-chart-legend">
                  <span>
                    <i style={{ background: "var(--wt-ok-fill)" }} />
                    Actual Hits
                  </span>
                  <span>
                    <i
                      style={{
                        background: "var(--wt-ok-fill)",
                        opacity: 0.36,
                      }}
                    />
                    Crowd Split
                  </span>
                  <span className="mine-chart-legend-right">
                    Edge = Hits − Crowd
                  </span>
                </div>
                <div className="mine-range-compare-bars">
                  {RANGE_LABELS.map((letter, i) => {
                    const edge = Math.round(
                      rangeCompare.hitPcts[i] - rangeCompare.crowdPcts[i],
                    );
                    const edgeClass =
                      edge >= 2
                        ? "mine-pnl-pos"
                        : edge <= -2
                          ? "mine-pnl-neg"
                          : "mine-muted-note";
                    return (
                      <div
                        key={letter}
                        className="mine-rc-col"
                        title={`${letter}: Actual ${rangeCompare.hitPcts[i].toFixed(1)}% · Crowd ${rangeCompare.crowdPcts[i].toFixed(1)}% · Edge ${edge >= 0 ? "+" : ""}${edge}%`}
                      >
                        <div className="mine-rc-pair">
                          <div className="mine-rc-track">
                            <i
                              style={{
                                height: `${Math.max(4, (rangeCompare.hitPcts[i] / rangeCompare.maxPct) * 100)}%`,
                                background: RANGE_SPECTRUM_COLORS[i],
                              }}
                            />
                          </div>
                          <div className="mine-rc-track">
                            <i
                              style={{
                                height: `${Math.max(4, (rangeCompare.crowdPcts[i] / rangeCompare.maxPct) * 100)}%`,
                                background: RANGE_SPECTRUM_COLORS[i],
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
                        <em className={`mine-rc-edge ${edgeClass}`}>
                          {edge > 0 ? `+${edge}%` : `${edge}%`}
                        </em>
                      </div>
                    );
                  })}
                </div>
              </article>

              <article className="wt-wpanel mine-vol-chart-panel">
                <div className="mine-section-head">
                  <div className="mine-perf-head-l">
                    <h2>Volume &amp; Hit Rate</h2>
                    {hoveredVolRound && (
                      <span className="mine-perf-hover-readout">
                        #{hoveredVolRound.roundSlot} ·{" "}
                        {hoveredVolRound.poolSol.toFixed(2)} SOL ·{" "}
                        {hoveredVolRound.code} · Hit{" "}
                        {(
                          (hoveredVolRound.crowdShares?.[
                            hoveredVolRound.winningRange ?? 2
                          ] ?? 0.2) * 100
                        ).toFixed(0)}
                        %
                      </span>
                    )}
                  </div>
                  <span className="mine-muted-note">
                    avg {avgPoolSol > 0 ? avgPoolSol.toFixed(2) : "0"} SOL/r
                  </span>
                </div>
                <div className="mine-chart-legend">
                  <span>
                    <i
                      style={{ background: "var(--wt-cyan)", opacity: 0.72 }}
                    />
                    SOL / round
                  </span>
                  <span>
                    <i style={{ background: "var(--wt-ok-fill)" }} />
                    Crowd Win Rate
                  </span>
                  <span>
                    <i style={{ background: "var(--wt-warn)", opacity: 0.7 }} />
                    5 SOL gate
                  </span>
                </div>
                <svg
                  className="mine-vol-svg mine-interactive-svg"
                  viewBox={`0 0 ${chartW} ${chartH}`}
                  role="img"
                  aria-label="Volume and hit rate over settled rounds"
                  onMouseMove={(e) => {
                    if (!chartRounds.length) return;
                    const rect = e.currentTarget.getBoundingClientRect();
                    if (!rect.width) return;
                    const svgX =
                      ((e.clientX - rect.left) / rect.width) * chartW;
                    const idx = Math.max(
                      0,
                      Math.min(
                        chartRounds.length - 1,
                        Math.floor((svgX - padL) / barSlot),
                      ),
                    );
                    setHoveredVolIdx(idx);
                  }}
                  onMouseLeave={() => setHoveredVolIdx(null)}
                >
                  <line
                    x1={padL}
                    y1={gateY}
                    x2={chartW - padR}
                    y2={gateY}
                    stroke="var(--wt-warn)"
                    strokeWidth="1"
                    strokeDasharray="3 3"
                    opacity="0.65"
                  />
                  {hoveredVolX !== null && (
                    <line
                      x1={hoveredVolX}
                      y1={padT}
                      x2={hoveredVolX}
                      y2={padT + plotH}
                      stroke="var(--wt-text)"
                      strokeWidth="1"
                      strokeDasharray="2 2"
                      opacity="0.4"
                    />
                  )}
                  {chartRounds.map((r, i) => {
                    const h = Math.max(3, (r.poolSol / maxVol) * plotH);
                    const x = padL + i * barSlot + (barSlot - barW) / 2;
                    const y = padT + plotH - h;
                    const hitGate = r.poolSol >= 5;
                    const isHov = hoveredVolIdx === i;
                    return (
                      <rect
                        key={r.roundSlot}
                        x={x}
                        y={y}
                        width={barW}
                        height={h}
                        rx="2.5"
                        fill={hitGate ? "var(--wt-ok-fill)" : "var(--wt-cyan)"}
                        opacity={isHov ? 1 : hitGate ? 0.68 : 0.46}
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
                      stroke="var(--wt-ok-fill)"
                      strokeWidth="2"
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      points={hitLinePts.join(" ")}
                    />
                  )}
                  {chartRounds.map((r, i) => {
                    const pct = Math.min(
                      100,
                      Math.max(
                        0,
                        (r.crowdShares?.[r.winningRange ?? 2] ?? 0.2) * 100,
                      ),
                    );
                    const x = padL + i * barSlot + barSlot / 2;
                    const y = padT + plotH - (pct / 100) * plotH;
                    return (
                      <circle
                        key={`pt-${r.roundSlot}`}
                        cx={x}
                        cy={y}
                        r={hoveredVolIdx === i ? "4" : "2.4"}
                        fill="var(--wt-ok-fill)"
                      />
                    );
                  })}
                  <line
                    x1={padL}
                    y1={padT + plotH}
                    x2={chartW - padR}
                    y2={padT + plotH}
                    stroke="var(--wt-border)"
                    strokeWidth="1"
                  />
                  {chartRounds.length > 0 && (
                    <>
                      <text
                        x={padL}
                        y={chartH - 5}
                        fill="var(--wt-muted)"
                        fontSize="9.5"
                      >
                        #{chartRounds[0].roundSlot}
                      </text>
                      <text
                        x={chartW - padR}
                        y={chartH - 5}
                        textAnchor="end"
                        fill="var(--wt-muted)"
                        fontSize="9.5"
                      >
                        #{chartRounds[chartRounds.length - 1].roundSlot}
                      </text>
                    </>
                  )}
                </svg>
              </article>

              <article className="wt-wpanel mine-subpanel">
                <div className="mine-section-head">
                  <h2>Market Regime</h2>
                  <span className={`mine-regime-tag ${regimeStats.tone}`}>
                    {regimeStats.label}
                  </span>
                </div>
                <div className="mine-regime-stats">
                  <div>
                    <span>Avg |10m move|</span>
                    <b>{regimeStats.avgAbsPct}%</b>
                  </div>
                  <div>
                    <span>Tail rate (A+E)</span>
                    <b>{regimeStats.tailPct}%</b>
                  </div>
                  <div>
                    <span>5 SOL gate</span>
                    <b>
                      {regimeStats.gateHits} / {regimeStats.gateTotal}
                    </b>
                  </div>
                  <div>
                    <span>Active Miners</span>
                    <b>{leaderboard?.minersCount ?? 0}</b>
                  </div>
                </div>
                {regimeStats.ribbon.length > 0 && (
                  <div
                    className="mine-outcome-ribbon"
                    role="list"
                    aria-label="Recent settled outcomes"
                  >
                    {regimeStats.ribbon.map((r) => {
                      const idx = r.winningRange ?? 2;
                      const letter = RANGE_LABELS[idx] ?? r.code ?? "—";
                      const color = RANGE_SPECTRUM_COLORS[idx] ?? "#6F7889";
                      return (
                        <button
                          key={r.roundSlot}
                          type="button"
                          role="listitem"
                          className="mine-outcome-chip"
                          style={{
                            color,
                            background: `${color}1f`,
                          }}
                          title={`#${r.roundSlot} · ${letter} (${r.moveBps >= 0 ? "+" : ""}${(r.moveBps / 100).toFixed(2)}%) · ${r.poolSol.toFixed(2)} SOL`}
                          onClick={() => {
                            setSelectedRoundSlot(r.roundSlot);
                            setTab("rounds");
                          }}
                        >
                          {letter}
                        </button>
                      );
                    })}
                  </div>
                )}
              </article>
            </div>
          )}

          {tab === "miners" && (
            <div className="mine-assets-overview">
              {userRankInfo && (
                <div
                  className="wt-wpanel mine-subpanel mine-you-rank-strip"
                  aria-label="Your rank"
                >
                  <span>
                    <b>#{userRankInfo.rank}</b>{" "}
                    <span className="mine-tab-badge">You</span>{" "}
                    <code>{userRankInfo.row.shortAddress}</code>
                  </span>
                  <span>
                    {userRankInfo.row.rounds > 0
                      ? (
                          (userRankInfo.row.wins / userRankInfo.row.rounds) *
                          100
                        ).toFixed(1)
                      : "0.0"}
                    % hit ·{" "}
                    <b
                      className={
                        userRankInfo.row.netSol >= 0
                          ? "mine-pnl-pos"
                          : "mine-pnl-neg"
                      }
                    >
                      {userRankInfo.row.netSol >= 0 ? "+" : ""}
                      {userRankInfo.row.netSol.toFixed(3)} SOL
                    </b>{" "}
                    · {userRankInfo.row.earnedSat.toFixed(1)} WENSAT
                  </span>
                </div>
              )}
              <div className="wt-wpanel mine-subpanel">
                <div className="mine-table-scroll">
                  <table className="mine-table" aria-label="Miners leaderboard">
                    <thead>
                      <tr>
                        <th>#</th>
                        <th>Miner</th>
                        <th>Status</th>
                        <th>Rounds</th>
                        <th>Hit %</th>
                        <th>Committed</th>
                        <th>Net SOL</th>
                        <th>WENSAT</th>
                        <th>BTC</th>
                      </tr>
                    </thead>
                    <tbody>
                      {miners.length === 0 ? (
                        <tr>
                          <td colSpan={9} className="mine-muted-note">
                            No matching miners in this window.
                          </td>
                        </tr>
                      ) : (
                        miners.map((m, idx) => {
                          const hitPct =
                            m.rounds > 0 ? (m.wins / m.rounds) * 100 : 0;
                          return (
                            <tr key={m.address}>
                              <td>{idx + 1}</td>
                              <td>
                                <button
                                  type="button"
                                  className="mine-wallet-link-btn"
                                  onClick={() =>
                                    setInspectedMiner({
                                      miner: m,
                                      rank: idx + 1,
                                    })
                                  }
                                  title={m.address}
                                >
                                  <code>{m.shortAddress}</code>
                                </button>
                              </td>
                              <td>{m.status}</td>
                              <td>{m.rounds}</td>
                              <td
                                className={hitPct >= 35 ? "mine-pnl-pos" : ""}
                              >
                                {hitPct.toFixed(1)}%
                              </td>
                              <td>{m.committedSol.toFixed(3)} SOL</td>
                              <td
                                className={
                                  m.netSol >= 0
                                    ? "mine-pnl-pos"
                                    : "mine-pnl-neg"
                                }
                              >
                                {m.netSol >= 0 ? "+" : ""}
                                {m.netSol.toFixed(3)} SOL
                              </td>
                              <td>{m.earnedSat.toFixed(1)}</td>
                              <td>{formatBtcCompact(m.earnedBtc)}</td>
                            </tr>
                          );
                        })
                      )}
                    </tbody>
                  </table>
                </div>
              </div>
            </div>
          )}

          {tab === "rounds" && (
            <div className="mine-assets-overview">
              {activeRound && (
                <article className="wt-wpanel mine-subpanel">
                  <div className="mine-section-head">
                    <div>
                      <h2>Round #{activeRound.roundSlot}</h2>
                      <span className="mine-muted-note">
                        Win {activeRound.code} ·{" "}
                        {activeRound.moveBps >= 0 ? "+" : ""}
                        {(activeRound.moveBps / 100).toFixed(2)}%
                      </span>
                    </div>
                    <div
                      className="mine-crowd-bar"
                      title={RANGE_LABELS.map(
                        (l, i) =>
                          `${l} ${Math.round((activeRound.crowdShares?.[i] ?? 0.2) * 100)}%`,
                      ).join(" · ")}
                    >
                      {(
                        activeRound.crowdShares ?? [0.2, 0.2, 0.2, 0.2, 0.2]
                      ).map((sh, i) => (
                        <i
                          key={i}
                          style={{
                            width: `${Math.max(2, sh * 100)}%`,
                            background: RANGE_SPECTRUM_COLORS[i],
                          }}
                        />
                      ))}
                    </div>
                  </div>
                  <div className="mine-kpi-strip">
                    <div className="wt-kpi-box">
                      <span>Pool</span>
                      <strong>{activeRound.poolSol.toFixed(2)} SOL</strong>
                    </div>
                    <div className="wt-kpi-box">
                      <span>Miners</span>
                      <strong>{activeRound.minerCount}</strong>
                    </div>
                    <div className="wt-kpi-box">
                      <span>Mined</span>
                      <strong>{activeRound.minerSat.toFixed(1)} WENSAT</strong>
                    </div>
                    <div className="wt-kpi-box">
                      <span>Win Share</span>
                      <strong className="mine-pnl-pos">
                        {(
                          (activeRound.crowdShares?.[
                            activeRound.winningRange ?? 2
                          ] ?? 0.2) * 100
                        ).toFixed(0)}
                        %
                      </strong>
                    </div>
                  </div>
                </article>
              )}

              <div className="wt-wpanel mine-subpanel">
                <div className="mine-section-head">
                  <h2>
                    Settled Rounds{" "}
                    <span className="mine-muted-note">
                      ({filteredRounds.length})
                    </span>
                  </h2>
                  <div
                    className="wt-seg"
                    role="group"
                    aria-label="Filter rounds by winning range"
                  >
                    <button
                      type="button"
                      aria-pressed={roundRangeFilter === null}
                      onClick={() => setRoundRangeFilter(null)}
                    >
                      All
                    </button>
                    {RANGE_LABELS.map((l, idx) => (
                      <button
                        key={l}
                        type="button"
                        aria-pressed={roundRangeFilter === idx}
                        style={
                          roundRangeFilter === idx
                            ? { color: RANGE_SPECTRUM_COLORS[idx] }
                            : undefined
                        }
                        onClick={() => setRoundRangeFilter(idx)}
                      >
                        {l}
                      </button>
                    ))}
                  </div>
                </div>
                <div className="mine-table-scroll">
                  <table className="mine-table" aria-label="Settled rounds">
                    <thead>
                      <tr>
                        <th>Round</th>
                        <th>Win</th>
                        <th>Move</th>
                        <th>Pool</th>
                        <th>Entries</th>
                        <th>WENSAT</th>
                      </tr>
                    </thead>
                    <tbody>
                      {round && roundRangeFilter === null && (
                        <tr
                          className="mine-live-round-row"
                          onClick={() => onNavigateMine?.()}
                        >
                          <td>#{round.roundSlot}</td>
                          <td>
                            <span className="mine-live-badge">
                              <i aria-hidden="true" />
                              Live
                            </span>
                          </td>
                          <td className="mine-muted-note">
                            {formatCountdown(countdownSec)}
                          </td>
                          <td>{round.totalPoolSol.toFixed(2)} SOL</td>
                          <td>{round.minerCount}</td>
                          <td className="mine-muted-note">—</td>
                        </tr>
                      )}
                      {filteredRounds.length === 0 ? (
                        <tr>
                          <td colSpan={6} className="mine-muted-note">
                            No settled rounds match this filter.
                          </td>
                        </tr>
                      ) : (
                        filteredRounds.map((r) => {
                          const isSel = activeRound?.roundSlot === r.roundSlot;
                          const wIdx = r.winningRange ?? 2;
                          return (
                            <tr
                              key={r.roundSlot}
                              className={`mine-clickable-row${isSel ? " is-selected" : ""}`}
                              onClick={() => setSelectedRoundSlot(r.roundSlot)}
                            >
                              <td>#{r.roundSlot}</td>
                              <td>
                                <span
                                  className="mine-range-pill"
                                  style={{
                                    color:
                                      RANGE_SPECTRUM_COLORS[wIdx] ?? "#6F7889",
                                    borderColor: `${RANGE_SPECTRUM_COLORS[wIdx] ?? "#6F7889"}55`,
                                  }}
                                >
                                  {r.code}
                                </span>
                              </td>
                              <td
                                className={
                                  r.moveBps >= 0
                                    ? "mine-pnl-pos"
                                    : "mine-pnl-neg"
                                }
                              >
                                {r.moveBps >= 0 ? "+" : ""}
                                {(r.moveBps / 100).toFixed(2)}%
                              </td>
                              <td>{r.poolSol.toFixed(2)} SOL</td>
                              <td>{r.minerCount}</td>
                              <td>{r.minerSat.toFixed(1)}</td>
                            </tr>
                          );
                        })
                      )}
                    </tbody>
                  </table>
                </div>
              </div>
            </div>
          )}
        </div>

        {/* RIGHT COLUMN: Top Miners (Win|Vol) + Recent Rounds */}
        <aside
          className="mine-assets-right"
          aria-label="Live miners and recent rounds"
        >
          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <h2>
                Top Miners{" "}
                <span className="mine-muted-note">
                  {leaderboard?.minersCount ?? allMiners.length}
                </span>
              </h2>
              <div className="mine-side-head-actions">
                <div
                  className="wt-seg mine-seg-mini"
                  role="group"
                  aria-label="Sort top miners"
                >
                  <button
                    type="button"
                    aria-pressed={sideMinerMode === "winners"}
                    onClick={() => setSideMinerMode("winners")}
                  >
                    Win
                  </button>
                  <button
                    type="button"
                    aria-pressed={sideMinerMode === "active"}
                    onClick={() => setSideMinerMode("active")}
                  >
                    Vol
                  </button>
                </div>
                <button
                  type="button"
                  className="mine-link-btn"
                  onClick={() => setTab("miners")}
                >
                  All →
                </button>
              </div>
            </div>
            {sideMiners.length === 0 ? (
              <p className="mine-muted-note">No miners in this window.</p>
            ) : (
              <div className="mine-side-list">
                {sideMiners.map((m, idx) => {
                  const hitPct = m.rounds > 0 ? (m.wins / m.rounds) * 100 : 0;
                  return (
                    <div key={m.address} className="mine-side-row">
                      <span className="mine-side-rank">#{idx + 1}</span>
                      <button
                        type="button"
                        className="mine-wallet-link-btn mine-side-wallet"
                        onClick={() =>
                          setInspectedMiner({ miner: m, rank: idx + 1 })
                        }
                        title={m.address}
                      >
                        <code>{m.shortAddress}</code>
                      </button>
                      {sideMinerMode === "winners" ? (
                        <>
                          <span className="mine-side-hit">
                            {hitPct.toFixed(0)}%
                          </span>
                          <b
                            className={
                              m.netSol >= 0 ? "mine-pnl-pos" : "mine-pnl-neg"
                            }
                          >
                            {m.netSol >= 0 ? "+" : ""}
                            {m.netSol.toFixed(2)} SOL
                          </b>
                        </>
                      ) : (
                        <>
                          <span className="mine-side-hit">{m.rounds}r</span>
                          <b>{m.committedSol.toFixed(2)} SOL</b>
                        </>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </article>

          <article className="wt-wpanel mine-subpanel">
            <div className="mine-section-head">
              <h2>Recent Rounds</h2>
              <button
                type="button"
                className="mine-link-btn"
                onClick={() => setTab("rounds")}
              >
                All →
              </button>
            </div>
            <div className="mine-side-list">
              {round && (
                <button
                  type="button"
                  className="mine-side-round-btn is-live"
                  onClick={() => onNavigateMine?.()}
                >
                  <span className="mine-side-slot">#{round.roundSlot}</span>
                  <span className="mine-live-badge">
                    <i aria-hidden="true" />
                    Live
                  </span>
                  <span className="mine-muted-note">
                    {formatCountdown(countdownSec)}
                  </span>
                  <b>{round.totalPoolSol.toFixed(2)} SOL</b>
                </button>
              )}
              {rounds.slice(0, 15).map((r) => {
                const isSel =
                  tab === "rounds" && activeRound?.roundSlot === r.roundSlot;
                const wIdx = r.winningRange ?? 2;
                return (
                  <button
                    key={r.roundSlot}
                    type="button"
                    className={`mine-side-round-btn${isSel ? " is-selected" : ""}`}
                    onClick={() => {
                      setSelectedRoundSlot(r.roundSlot);
                      setTab("rounds");
                    }}
                  >
                    <span className="mine-side-slot">#{r.roundSlot}</span>
                    <span
                      className="mine-range-pill"
                      style={{
                        color: RANGE_SPECTRUM_COLORS[wIdx] ?? "#6F7889",
                        borderColor: `${RANGE_SPECTRUM_COLORS[wIdx] ?? "#6F7889"}55`,
                      }}
                    >
                      {r.code}
                    </span>
                    <span
                      className={
                        r.moveBps >= 0 ? "mine-pnl-pos" : "mine-pnl-neg"
                      }
                    >
                      {r.moveBps >= 0 ? "+" : ""}
                      {(r.moveBps / 100).toFixed(2)}%
                    </span>
                    <b>{r.poolSol.toFixed(2)} SOL</b>
                  </button>
                );
              })}
              {!round && rounds.length === 0 && (
                <p className="mine-muted-note">No settled rounds yet.</p>
              )}
            </div>
          </article>
        </aside>
      </div>

      {/* Searchable Asset Selector Modal */}
      {showAssetModal && (
        <Dialog title="Assets" onClose={() => setShowAssetModal(false)}>
          <div className="mine-modal-form">
            <div className="mine-assets-list-bar">
              <input
                type="search"
                className="mine-assets-filter-input"
                aria-label="Filter assets"
                placeholder="Search Satcoin, WENSAT, BTC…"
                value={assetQuery}
                onChange={(e) => setAssetQuery(e.target.value)}
                autoFocus
              />
              <span className="mine-assets-live-count">
                {filteredAssets.length} live
              </span>
            </div>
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
                      <small className="mine-muted-note">
                        {" "}
                        {a.symbol} · {a.oracle}
                      </small>
                    </span>
                  </span>
                  <span className="mine-asset-modal-vals">
                    <b>{a.volumeLabel}</b>
                    <small className="mine-pnl-pos">{a.winRateLabel}</small>
                  </span>
                </button>
              ))}
            </div>
          </div>
        </Dialog>
      )}

      {/* All Protocol Contracts Modal */}
      {showAllContracts && (
        <Dialog
          title="Protocol Contracts"
          onClose={() => setShowAllContracts(false)}
        >
          <div className="mine-addresses-grid">
            {addressGroups.map((group) => (
              <div key={group.title} className="mine-asset-block">
                <div className="mine-asset-block-head">
                  <b>{group.title}</b>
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
              </div>
            ))}
          </div>
        </Dialog>
      )}

      {/* Miner Inspector Modal with Copy Curve */}
      {inspectedMiner && (
        <Dialog
          title={`Miner ${inspectedMiner.miner.shortAddress}`}
          onClose={() => setInspectedMiner(null)}
        >
          <div className="mine-modal-form">
            <div className="mine-kpi-strip">
              <div className="wt-kpi-box">
                <span>Rank</span>
                <strong>#{inspectedMiner.rank}</strong>
              </div>
              <div className="wt-kpi-box">
                <span>Hit %</span>
                <strong className="mine-pnl-pos">
                  {inspectedMiner.miner.rounds > 0
                    ? (
                        (inspectedMiner.miner.wins /
                          inspectedMiner.miner.rounds) *
                        100
                      ).toFixed(1)
                    : "0.0"}
                  %
                </strong>
              </div>
              <div className="wt-kpi-box">
                <span>Net SOL</span>
                <strong
                  className={
                    inspectedMiner.miner.netSol >= 0
                      ? "mine-pnl-pos"
                      : "mine-pnl-neg"
                  }
                >
                  {inspectedMiner.miner.netSol >= 0 ? "+" : ""}
                  {inspectedMiner.miner.netSol.toFixed(3)} SOL
                </strong>
              </div>
              <div className="wt-kpi-box">
                <span>Mined</span>
                <strong>
                  {inspectedMiner.miner.earnedSat.toFixed(1)} WENSAT
                </strong>
              </div>
            </div>

            <div className="mine-inspector-curve">
              <div className="mine-inspector-curve-head">
                <span>Empirical Hit Curve (A–E)</span>
                {onUseCurve && (
                  <button
                    type="button"
                    className="wt-btn-rose-sm"
                    onClick={() => {
                      onUseCurve(inspectedCurveWeights);
                      setInspectedMiner(null);
                    }}
                  >
                    Copy curve →
                  </button>
                )}
              </div>
              <div className="mine-portfolio-range-strip">
                {RANGE_LABELS.map((letter, i) => {
                  const pct = Math.round((inspectedCurveWeights[i] ?? 0) / 100);
                  return (
                    <div key={letter} className="mine-portfolio-range-cell">
                      <span style={{ color: RANGE_SPECTRUM_COLORS[i] }}>
                        {letter}
                      </span>
                      <div className="mine-portfolio-range-bar">
                        <i
                          style={{
                            width: `${Math.max(pct > 0 ? 6 : 0, pct)}%`,
                            background: RANGE_SPECTRUM_COLORS[i],
                          }}
                        />
                      </div>
                      <b>{pct}%</b>
                    </div>
                  );
                })}
              </div>
            </div>

            <div className="mine-modal-actions">
              <a
                className="wt-btn-soft"
                href={`https://solscan.io/account/${encodeURIComponent(inspectedMiner.miner.address)}${solscanCluster}`}
                target="_blank"
                rel="noreferrer"
              >
                Solscan ↗
              </a>
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => setInspectedMiner(null)}
              >
                Close
              </button>
            </div>
          </div>
        </Dialog>
      )}
    </div>
  );
}
