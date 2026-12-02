import { useEffect, useMemo, useState } from "react";
import { ShellFooterVersion } from "../../components/ShellFooterVersion";
import { Check, Copy, ExternalLink } from "../../icons";
import type {
  FcodStakingState,
  LeaderboardRound,
  ProtocolStats,
  StakingOverviewResponse,
} from "../../wen-mining";
import { MineFcodStakingPanel } from "./MineFcodStakingPanel";
import { computeLiveBtcApyPct, formatApyPct } from "./MineShareCardModal";
import {
  exactTip,
  formatBtcHuman,
  formatSatHuman,
  formatSolHuman,
  solToLamportsBig,
} from "./mine-format";

const MIN_STAKE_ATOMS_DEFAULT = 1_000_000_000n;

function shortAddr(addr: string): string {
  if (!addr || addr.length <= 10) return addr || "—";
  return `${addr.slice(0, 4)}…${addr.slice(-4)}`;
}

function satToAtomsBig(sat?: number | null): bigint {
  if (typeof sat !== "number" || !Number.isFinite(sat) || sat <= 0) return 0n;
  return BigInt(Math.round(sat * 1e9));
}

function btcToAtomsBig(btc?: number | null): bigint {
  if (typeof btc !== "number" || !Number.isFinite(btc) || btc <= 0) return 0n;
  return BigInt(Math.round(btc * 1e8));
}

export function formatDuration(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  const m = Math.floor(s / 60);
  const rem = s % 60;
  return m >= 60
    ? `${Math.floor(m / 60)}h ${String(m % 60).padStart(2, "0")}m`
    : `${m}:${String(rem).padStart(2, "0")}`;
}

export function parseSatAtoms(raw: string): bigint | null {
  const trimmed = raw.trim();
  if (!/^(0|[1-9][0-9]*)(\.[0-9]{1,9})?$/.test(trimmed)) return null;
  const [whole, frac = ""] = trimmed.split(".");
  return BigInt(whole) * 1_000_000_000n + BigInt(frac.padEnd(9, "0"));
}

export function formatExactSatAtoms(atoms: bigint): string {
  const whole = atoms / 1_000_000_000n;
  const frac = (atoms % 1_000_000_000n)
    .toString()
    .padStart(9, "0")
    .replace(/0+$/, "");
  return frac ? `${whole}.${frac}` : `${whole}`;
}

/**
 * Computes percentage chip target amount in WENSAT atoms with WEN's exact 1-WENSAT
 * minimum stake and dust-protection unstake rules.
 */
export function applyStakePercent(
  sourceAtoms: bigint,
  pct: number,
  mode: "stake" | "unstake",
  minStakeAtoms: bigint = MIN_STAKE_ATOMS_DEFAULT,
): bigint {
  if (sourceAtoms <= 0n) return 0n;
  let target = (sourceAtoms * BigInt(pct)) / 100n;
  if (mode === "stake") {
    if (sourceAtoms >= minStakeAtoms && target < minStakeAtoms) {
      target = minStakeAtoms;
    }
  } else {
    const rem = sourceAtoms - target;
    if (rem > 0n && rem < minStakeAtoms) {
      target =
        sourceAtoms > minStakeAtoms ? sourceAtoms - minStakeAtoms : sourceAtoms;
    }
  }
  return target > 0n ? target : 0n;
}

export interface StakeProjectionResult {
  stakeBlocked: boolean;
  validStakeAmount: boolean;
  validUnstakeAmount: boolean;
  projectedSharePct: string | null;
  warmupResetActive: boolean;
}

/**
 * Mirrors WEN RetailStakingPanel validation & pool-share projection:
 * - Stake requires >= minStake and <= wallet balance (unless paused/wind-down).
 * - Unstake deducts pending_stake first before active_stake and enforces
 *   either full exit (remaining === 0) or remaining >= minStake (dust protection).
 */
export function computeStakeProjection({
  mode,
  parsedAtoms,
  activeBig,
  pendingBig,
  poolActiveBig,
  canActivate,
  minStakeAtoms = MIN_STAKE_ATOMS_DEFAULT,
  walletSatBig,
  hasStakingState,
  paused,
  phase,
}: {
  mode: "stake" | "unstake";
  parsedAtoms: bigint | null;
  activeBig: bigint;
  pendingBig: bigint;
  poolActiveBig: bigint;
  canActivate: boolean;
  minStakeAtoms?: bigint;
  walletSatBig: bigint | null;
  hasStakingState: boolean;
  paused: boolean;
  phase: number;
}): StakeProjectionResult {
  const totalStakedAtoms = activeBig + pendingBig;
  const stakeBlocked = Boolean(paused || phase === 3);
  const validStakeAmount =
    !stakeBlocked &&
    parsedAtoms !== null &&
    parsedAtoms >= minStakeAtoms &&
    (walletSatBig === null || parsedAtoms <= walletSatBig);
  const unstakeRemaining =
    parsedAtoms !== null && totalStakedAtoms >= parsedAtoms
      ? totalStakedAtoms - parsedAtoms
      : -1n;
  const validUnstakeAmount =
    parsedAtoms !== null &&
    parsedAtoms > 0n &&
    (!hasStakingState ||
      (parsedAtoms <= totalStakedAtoms &&
        (unstakeRemaining === 0n || unstakeRemaining >= minStakeAtoms)));

  const autoPromoteBig = canActivate ? pendingBig : 0n;
  let projectedSharePct: string | null = null;
  if (parsedAtoms && parsedAtoms > 0n) {
    if (mode === "stake") {
      const addedActive = autoPromoteBig + parsedAtoms;
      const denom = poolActiveBig + addedActive;
      projectedSharePct =
        denom > 0n
          ? (
              Number(((activeBig + addedActive) * 10000n) / denom) / 100
            ).toFixed(2)
          : null;
    } else {
      const fromPending = parsedAtoms <= pendingBig ? parsedAtoms : pendingBig;
      const fromActive = parsedAtoms - fromPending;
      const remActive = activeBig > fromActive ? activeBig - fromActive : 0n;
      const remPool =
        poolActiveBig > fromActive ? poolActiveBig - fromActive : 0n;
      projectedSharePct =
        remPool > 0n
          ? (Number((remActive * 10000n) / remPool) / 100).toFixed(2)
          : "0.00";
    }
  }

  const warmupResetActive = mode === "stake" && pendingBig > 0n && !canActivate;
  return {
    stakeBlocked,
    validStakeAmount,
    validUnstakeAmount,
    projectedSharePct,
    warmupResetActive,
  };
}

export interface StakingYieldSummary {
  recentStakerRounds: LeaderboardRound[];
  trailing24hStakingBtc: number;
  dailyPoolBtc: number | null;
  dailyBtcPer1k: number | null;
  liveBtcApyPct: number | null;
  estUser24hBtc: number | null;
}

/**
 * Computes real on-chain staker inflows, trailing 24h BTC rate, live BTC APY,
 * and user 24h projection matching WEN RetailStakingPanel 1:1 (zero fabricated rates).
 */
export function computeStakingYieldSummary({
  rounds,
  streamRemainingBtcAtoms,
  streamEndTs,
  nowSec,
  poolActiveBig,
  activeBig,
  addedActiveBig,
  btcUsd,
  wensatUsd,
}: {
  rounds: readonly LeaderboardRound[];
  streamRemainingBtcAtoms: bigint;
  streamEndTs: number;
  nowSec: number;
  poolActiveBig: bigint;
  activeBig: bigint;
  addedActiveBig: bigint;
  btcUsd: number | null;
  wensatUsd: number | null;
}): StakingYieldSummary {
  const recentStakerRounds = rounds
    .filter((r) => (r.stakingSolSol ?? 0) > 0)
    .slice(0, 16);

  let trailingAtoms = 0n;
  for (const r of rounds) {
    const startTs = r.start ?? (r.settledAt > 0 ? r.settledAt - 600 : 0);
    if (startTs > 0 && nowSec - startTs > 86400) continue;
    const stSol = solToLamportsBig(r.stakingSolSol ?? 0);
    const mSol = solToLamportsBig(r.minerBtcSolSol ?? 0);
    const mBtc = btcToAtomsBig(r.minerBtcTotal ?? 0);
    if (stSol > 0n && mSol > 0n && mBtc > 0n) {
      trailingAtoms += (stSol * mBtc) / mSol;
    }
  }
  const trailing24hStakingBtc = Number(trailingAtoms) / 1e8;

  const isStreamingBtc = streamRemainingBtcAtoms > 0n && streamEndTs > nowSec;
  const streamRemSec = isStreamingBtc ? Math.max(0, streamEndTs - nowSec) : 0;
  const remBtc = Number(streamRemainingBtcAtoms) / 1e8;

  const dailyPoolBtc =
    remBtc > 0 && streamRemSec >= 60
      ? (remBtc * 86400) / streamRemSec
      : trailing24hStakingBtc > 0
        ? trailing24hStakingBtc
        : remBtc > 0
          ? remBtc
          : null;

  const activeWensat = Number(poolActiveBig) / 1e9;
  const dailyBtcPer1k =
    dailyPoolBtc !== null && activeWensat > 0
      ? (dailyPoolBtc / activeWensat) * 1000
      : null;

  const liveBtcApyPct = computeLiveBtcApyPct({
    dailyPoolBtc,
    activeWensat,
    btcUsd,
    wensatUsd,
  });

  let estUser24hBtc: number | null = null;
  if (dailyPoolBtc !== null) {
    if (addedActiveBig > 0n) {
      const denom = Number(poolActiveBig + addedActiveBig) / 1e9;
      const mine = Number(activeBig + addedActiveBig) / 1e9;
      estUser24hBtc =
        denom > 0 && mine > 0 ? dailyPoolBtc * (mine / denom) : null;
    } else {
      const denom = Number(poolActiveBig) / 1e9;
      const mine = Number(activeBig) / 1e9;
      estUser24hBtc =
        denom > 0 && mine > 0 ? dailyPoolBtc * (mine / denom) : null;
    }
  }

  return {
    recentStakerRounds,
    trailing24hStakingBtc,
    dailyPoolBtc,
    dailyBtcPer1k,
    liveBtcApyPct,
    estUser24hBtc,
  };
}

export interface MineStakePageProps {
  staking: StakingOverviewResponse | null;
  fcodState?: FcodStakingState | null;
  stats?: ProtocolStats | null;
  rounds?: LeaderboardRound[];
  btcUsd?: number | null;
  cluster?: string;
  selectedWalletId: string;
  online?: boolean;
  mainnetLocked: boolean;
  busy: boolean;
  onStake: (amountSat: number) => void;
  onUnstake: (amountSat: number) => void;
  onActivate: () => void;
  onClaimBtc: () => void;
  onFcodDeposit?: (amountFcod: number) => void;
  onFcodRedeem?: (amountXfcod: number) => void;
  onAddWallet?: () => void;
  onNavigateMine?: () => void;
}

const SIM_MIN_SAT = 1;
const SIM_MAX_SAT = 50_000;
const SIM_PRESETS = [
  { label: "100", value: 100 },
  { label: "1k", value: 1_000 },
  { label: "5k", value: 5_000 },
  { label: "25k", value: 25_000 },
] as const;

function simSatToSlider(sat: number): number {
  const clamped = Math.max(SIM_MIN_SAT, Math.min(SIM_MAX_SAT, sat));
  return Math.round((Math.log10(clamped) / Math.log10(SIM_MAX_SAT)) * 1000);
}

function sliderToSimSat(slider: number): number {
  const raw = Math.round(10 ** ((slider / 1000) * Math.log10(SIM_MAX_SAT)));
  if (raw <= 100) return Math.max(1, raw);
  if (raw <= 1_000) return Math.round(raw / 10) * 10;
  if (raw <= 10_000) return Math.round(raw / 50) * 50;
  return Math.min(SIM_MAX_SAT, Math.round(raw / 250) * 250);
}

function fmtUsdCompact(usd: number | null): string {
  if (usd === null || !Number.isFinite(usd) || usd <= 0) return "—";
  if (usd >= 1000) {
    return `$${usd.toLocaleString(undefined, { maximumFractionDigits: 0 })}`;
  }
  if (usd >= 1) return `$${usd.toFixed(2)}`;
  return `$${usd.toFixed(4)}`;
}

export function MineStakePage({
  staking,
  fcodState = null,
  stats = null,
  rounds = [],
  btcUsd = null,
  cluster = "devnet",
  selectedWalletId,
  online = true,
  mainnetLocked,
  busy,
  onStake,
  onUnstake,
  onActivate,
  onClaimBtc,
  onFcodDeposit,
  onFcodRedeem,
  onAddWallet,
  onNavigateMine,
}: MineStakePageProps) {
  const [activeAsset, setActiveAsset] = useState<"wensat" | "fcod">("wensat");
  const [mode, setMode] = useState<"stake" | "unstake">("stake");
  const [midTab, setMidTab] = useState<"inflows" | "contracts">("inflows");
  const [amountSat, setAmountSat] = useState("10");
  const [simAmount, setSimAmount] = useState<number>(1_000);
  const [simInput, setSimInput] = useState<string>("1000");
  const [hoveredInflowIdx, setHoveredInflowIdx] = useState<number | null>(null);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [nowSec, setNowSec] = useState(() => Math.floor(Date.now() / 1000));

  const solscanCluster = cluster === "mainnet-beta" ? "" : "?cluster=devnet";
  const hasWallet = Boolean(selectedWalletId);

  const activeBig = satToAtomsBig(staking?.userActiveSat ?? 0);
  const pendingBig = satToAtomsBig(staking?.userPendingSat ?? 0);
  const totalStakedAtoms = activeBig + pendingBig;
  const hasAnyStake = totalStakedAtoms > 0n;

  const poolActiveBig = satToAtomsBig(staking?.totalActiveSat ?? 0);
  const poolPendingBig = satToAtomsBig(staking?.totalPendingSat ?? 0);
  const poolTotalStakedBig = poolActiveBig + poolPendingBig;

  const walletSatBig =
    staking !== null ? satToAtomsBig(staking.walletSatBalance) : null;
  const walletBtcBig =
    staking !== null ? btcToAtomsBig(staking.walletBtcBalance) : null;

  const claimableBtcAtoms = btcToAtomsBig(staking?.claimableBtc ?? 0);
  const streamRemainingBtcAtoms = btcToAtomsBig(
    staking?.streamRemainingBtc ?? 0,
  );
  const totalBtcDistributedAtoms = btcToAtomsBig(
    staking?.totalBtcDistributed ?? 0,
  );
  const pendingSolForBtcLamports = solToLamportsBig(
    staking?.pendingSolForBtc ?? 0,
  );
  const lpBurnedLamports = solToLamportsBig(
    staking?.treasuryLpBurned ?? stats?.lpBurnedLp ?? 0,
  );

  const matureAt =
    staking?.pendingMatureAt && staking.pendingMatureAt > 0
      ? staking.pendingMatureAt
      : null;
  const isWaitingMaturity =
    pendingBig > 0n &&
    !staking?.canActivate &&
    matureAt !== null &&
    Number.isFinite(matureAt);

  const streamEndTs = staking?.streamEndTs ?? 0;
  const streamLastTs = staking?.streamLastTs ?? 0;
  const isStreamingBtc = streamRemainingBtcAtoms > 0n && streamEndTs > nowSec;

  useEffect(() => {
    if (!isWaitingMaturity && !isStreamingBtc) return;
    setNowSec(Math.floor(Date.now() / 1000));
    const timer = window.setInterval(() => {
      if (typeof document === "undefined" || !document.hidden) {
        setNowSec(Math.floor(Date.now() / 1000));
      }
    }, 1000);
    return () => window.clearInterval(timer);
  }, [isWaitingMaturity, isStreamingBtc, matureAt, streamEndTs]);

  const mintedSupplyBig = satToAtomsBig(
    stats?.mintedSat ?? stats?.circulatingSupplySat ?? 0,
  );
  const stakedSupplyPct =
    mintedSupplyBig > 0n
      ? Math.min(
          100,
          (Number(poolTotalStakedBig) / Number(mintedSupplyBig)) * 100,
        )
      : typeof stats?.stakedPct === "number" && stats.stakedPct > 0
        ? stats.stakedPct
        : null;

  const currentSharePct =
    poolActiveBig > 0n && activeBig > 0n
      ? (Number((activeBig * 10000n) / poolActiveBig) / 100).toFixed(2)
      : staking && staking.sharePct > 0
        ? staking.sharePct.toFixed(2)
        : "0.00";

  const minStakeAtoms =
    staking && staking.minStakeSat > 0
      ? satToAtomsBig(staking.minStakeSat)
      : MIN_STAKE_ATOMS_DEFAULT;
  const parsedAtoms = parseSatAtoms(amountSat);
  const phase = staking?.phase ?? stats?.phase ?? 1;
  const paused = Boolean(staking?.paused || stats?.paused);

  const projection = useMemo(
    () =>
      computeStakeProjection({
        mode,
        parsedAtoms,
        activeBig,
        pendingBig,
        poolActiveBig,
        canActivate: Boolean(staking?.canActivate),
        minStakeAtoms,
        walletSatBig,
        hasStakingState: Boolean(staking),
        paused,
        phase,
      }),
    [
      mode,
      parsedAtoms,
      activeBig,
      pendingBig,
      poolActiveBig,
      staking,
      minStakeAtoms,
      walletSatBig,
      paused,
      phase,
    ],
  );

  const autoPromoteBig = staking?.canActivate ? pendingBig : 0n;
  const addedActiveForEst =
    mode === "stake" && parsedAtoms && parsedAtoms > 0n
      ? autoPromoteBig + parsedAtoms
      : 0n;

  const liveBtcUsd = useMemo(() => {
    if (typeof btcUsd === "number" && Number.isFinite(btcUsd) && btcUsd > 0) {
      return btcUsd;
    }
    const latestClose = rounds[0]?.closePriceUsd;
    return typeof latestClose === "number" &&
      Number.isFinite(latestClose) &&
      latestClose > 0
      ? latestClose
      : null;
  }, [btcUsd, rounds]);

  const yieldSummary = useMemo(
    () =>
      computeStakingYieldSummary({
        rounds,
        streamRemainingBtcAtoms,
        streamEndTs,
        nowSec,
        poolActiveBig,
        activeBig,
        addedActiveBig: addedActiveForEst,
        btcUsd: liveBtcUsd,
        wensatUsd: stats?.lpMarket?.priceUsd ?? null,
      }),
    [
      rounds,
      streamRemainingBtcAtoms,
      streamEndTs,
      nowSec,
      poolActiveBig,
      activeBig,
      addedActiveForEst,
      liveBtcUsd,
      stats?.lpMarket?.priceUsd,
    ],
  );

  const nonNormalPhaseLabel = staking
    ? paused
      ? "Paused"
      : phase === 0
        ? "Bootstrap"
        : phase === 2
          ? "Draining"
          : phase === 3
            ? "Wind-down"
            : null
    : null;

  const maturityLabel =
    pendingBig > 0n
      ? staking?.canActivate
        ? " · Ready"
        : matureAt && matureAt > nowSec
          ? ` · ${formatDuration(matureAt - nowSec)}`
          : ""
      : "";

  const activeRatioPct =
    totalStakedAtoms > 0n
      ? Math.round(Number((activeBig * 100n) / totalStakedAtoms))
      : 0;

  const canClaimBtc = claimableBtcAtoms > 0n && hasWallet && !mainnetLocked;
  const disabledBase = !hasWallet || busy || mainnetLocked;

  const streamRemSec = isStreamingBtc ? Math.max(0, streamEndTs - nowSec) : 0;
  const streamSpanSec = Math.max(
    1,
    streamEndTs > streamLastTs
      ? Math.max(86400, streamEndTs - streamLastTs)
      : 86400,
  );
  const streamElapsedPct = isStreamingBtc
    ? Math.min(
        100,
        Math.max(
          4,
          Math.round(((streamSpanSec - streamRemSec) / streamSpanSec) * 100),
        ),
      )
    : 0;
  const userStreamBtcAtoms =
    isStreamingBtc && poolActiveBig > 0n && activeBig > 0n
      ? (streamRemainingBtcAtoms * activeBig) / poolActiveBig
      : 0n;

  const sourceAtoms =
    mode === "stake" ? (walletSatBig ?? 0n) : totalStakedAtoms;
  const handlePercentClick = (pct: number) => {
    const target = applyStakePercent(sourceAtoms, pct, mode, minStakeAtoms);
    if (target > 0n) setAmountSat(formatExactSatAtoms(target));
  };

  const fmtBtcFloat = (v: number) =>
    formatBtcHuman(String(Math.round(Math.max(0, v) * 1e8)));

  const stakingStateAddr =
    stats?.stakingAddress || staking?.stakingAddress || "";
  const poolAddress = stats?.poolAddress || "";
  const programAddress = stats?.programId || "";
  const headerSolscanAddr = poolAddress || stakingStateAddr;

  const stakingContracts = useMemo(
    () =>
      [
        { key: "stakingState", label: "Staking state", addr: stakingStateAddr },
        {
          key: "stakingVault",
          label: "Staking WENSAT vault",
          addr: stats?.stakingVaultAddress || "",
        },
        {
          key: "stakingBtcVault",
          label: "Staking BTC vault",
          addr: stats?.stakingBtcVaultAddress || "",
        },
        { key: "program", label: "Program", addr: programAddress },
        { key: "pool", label: "Raydium LP pool", addr: poolAddress },
      ].filter((row) => Boolean(row.addr)),
    [
      stakingStateAddr,
      stats?.stakingVaultAddress,
      stats?.stakingBtcVaultAddress,
      programAddress,
      poolAddress,
    ],
  );

  const copyAddr = (key: string, addr: string) => {
    if (typeof navigator === "undefined" || !navigator.clipboard?.writeText) {
      return;
    }
    void navigator.clipboard
      .writeText(addr)
      .then(() => {
        setCopiedKey(key);
        window.setTimeout(
          () => setCopiedKey((prev) => (prev === key ? null : prev)),
          1500,
        );
      })
      .catch(() => {});
  };

  const chartRounds = useMemo(
    () => [...yieldSummary.recentStakerRounds].reverse(),
    [yieldSummary.recentStakerRounds],
  );
  const maxInflowSol = Math.max(
    0.001,
    ...chartRounds.map((r) => r.stakingSolSol ?? 0),
  );
  const hoveredInflow =
    hoveredInflowIdx !== null && chartRounds[hoveredInflowIdx]
      ? chartRounds[hoveredInflowIdx]
      : null;

  // Interactive BTC Yield Simulator pace: live 24h stream first, honest historical avg fallback
  const simPace = useMemo(() => {
    if (yieldSummary.dailyPoolBtc !== null && yieldSummary.dailyPoolBtc > 0) {
      return {
        dailyPoolBtc: yieldSummary.dailyPoolBtc,
        source: "Live pace" as const,
      };
    }
    let sumBtc = 0;
    let count = 0;
    for (const r of rounds.slice(0, 144)) {
      const stSol = r.stakingSolSol ?? 0;
      const mSol = r.minerBtcSolSol ?? 0;
      const mBtc = r.minerBtcTotal ?? 0;
      if (stSol > 0 && mSol > 0 && mBtc > 0) {
        sumBtc += (stSol / mSol) * mBtc;
        count++;
      }
    }
    if (count > 0 && sumBtc > 0) {
      return {
        dailyPoolBtc: (sumBtc / count) * 144,
        source: "Avg pace" as const,
      };
    }
    return { dailyPoolBtc: null, source: "Live pace" as const };
  }, [yieldSummary.dailyPoolBtc, rounds]);

  const poolActiveSat = Number(poolActiveBig) / 1e9;
  const simDenomSat = poolActiveSat + Math.max(0, simAmount);
  const simDailyBtc =
    simPace.dailyPoolBtc !== null && simDenomSat > 0 && simAmount > 0
      ? simPace.dailyPoolBtc * (simAmount / simDenomSat)
      : null;
  const simDailyUsd =
    simDailyBtc !== null && liveBtcUsd !== null
      ? simDailyBtc * liveBtcUsd
      : null;

  const submitAmountSat = parsedAtoms !== null ? Number(parsedAtoms) / 1e9 : 0;

  // Warmup countdown ring math (24h warmup window)
  const warmupWindowSec = 86_400;
  const warmupRemSec = staking?.canActivate
    ? 0
    : matureAt && matureAt > nowSec
      ? matureAt - nowSec
      : 0;
  const warmupPct = staking?.canActivate
    ? 100
    : matureAt && matureAt > nowSec
      ? Math.max(
          4,
          Math.min(
            99,
            Math.round(
              ((warmupWindowSec - Math.min(warmupWindowSec, warmupRemSec)) /
                warmupWindowSec) *
                100,
            ),
          ),
        )
      : 50;
  const warmupR = 17;
  const warmupC = 2 * Math.PI * warmupR;
  const warmupArc = (warmupPct / 100) * warmupC;

  // Honest 64x64 pool share ring (user active share when staking, else staked supply %)
  const numericSharePct = Number(currentSharePct) || 0;
  const useUserShareRing = hasWallet && activeBig > 0n;
  const poolRingPct = useUserShareRing
    ? Math.min(100, Math.max(0, numericSharePct))
    : Math.min(100, Math.max(0, stakedSupplyPct ?? 0));
  const poolRingR = 24;
  const poolRingC = 2 * Math.PI * poolRingR;
  const poolRingArc =
    poolRingPct > 0 ? Math.max(3.5, (poolRingPct / 100) * poolRingC) : 0;

  const assetSwitcher = (
    <div
      className="wrx-stake-asset-switch"
      role="tablist"
      aria-label="Select staking vault"
    >
      <button
        type="button"
        role="tab"
        aria-selected={activeAsset === "wensat"}
        className={`wrx-stake-switch-tab${activeAsset === "wensat" ? " is-active" : ""}`}
        onClick={() => setActiveAsset("wensat")}
      >
        <img
          className="wrx-asset-logo"
          src="/wen/sat-icon-small.svg"
          alt=""
          width={18}
          height={18}
        />
        <span>Satcoin</span>
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={activeAsset === "fcod"}
        className={`wrx-stake-switch-tab wrx-stake-fcod-tab${activeAsset === "fcod" ? " is-active" : ""}`}
        onClick={() => setActiveAsset("fcod")}
      >
        <span className="wrx-stake-asset-monogram" aria-hidden="true">
          F
        </span>
        <span>FCOD</span>
      </button>
    </div>
  );

  if (activeAsset === "fcod") {
    return (
      <section
        className="wrx-page wrx-stake-page mine-stake-terminal"
        aria-label="Stake"
      >
        <MineFcodStakingPanel
          fcodState={fcodState}
          cluster={cluster}
          selectedWalletId={selectedWalletId}
          online={online}
          mainnetLocked={mainnetLocked}
          busy={busy}
          assetSwitcher={assetSwitcher}
          onDeposit={(amt) => onFcodDeposit?.(amt)}
          onRedeem={(amt) => onFcodRedeem?.(amt)}
          onAddWallet={onAddWallet}
          onNavigateMine={onNavigateMine}
        />
      </section>
    );
  }

  return (
    <section
      className="wrx-page wrx-stake-page mine-stake-terminal"
      aria-label="Stake"
    >
      {/* 1. Slim Sticky Multi-Asset Staking Top Bar */}
      <div className="wrx-portfolio-topbar wrx-stake-topbar">
        <div className="wrx-portfolio-topbar-left">
          {assetSwitcher}

          {nonNormalPhaseLabel && (
            <span
              className={`wrx-lifecycle-badge is-${paused || phase === 3 ? "paused" : "bootstrap"}`}
            >
              {nonNormalPhaseLabel}
            </span>
          )}

          <div className="wrx-assets-topbar-stats" aria-label="Staking summary">
            <span
              className="wrx-ticker-pair"
              title="Your total staked WENSAT (active + warmup)"
            >
              <b>
                {staking
                  ? `${formatSatHuman(totalStakedAtoms.toString())} WENSAT`
                  : "—"}
              </b>
            </span>
            <span
              className="wrx-ticker-pair wrx-assets-stat-hide-md"
              title="Claimable BTC staking rewards"
            >
              <b className={claimableBtcAtoms > 0n ? "wrx-lb-pos" : undefined}>
                {staking
                  ? `${formatBtcHuman(claimableBtcAtoms.toString())} BTC`
                  : "—"}
              </b>
            </span>
            <span
              className="wrx-ticker-pair wrx-assets-stat-hide-lg"
              title="Pool share"
            >
              <b>{currentSharePct}%</b>
            </span>
          </div>
        </div>

        <div className="wrx-portfolio-topbar-right">
          {headerSolscanAddr && (
            <a
              className="wrx-icon-btn wrx-topbar-ico-btn"
              href={`https://solscan.io/account/${encodeURIComponent(headerSolscanAddr)}${solscanCluster}`}
              target="_blank"
              rel="noreferrer"
              aria-label="Solscan"
              title="Solscan"
            >
              <ExternalLink size={14} aria-hidden="true" />
            </a>
          )}
          {!hasWallet ? (
            <button
              type="button"
              className="wrx-primary wrx-asset-mine-cta"
              onClick={onAddWallet}
            >
              + Add Wallet
            </button>
          ) : (
            onNavigateMine && (
              <button
                type="button"
                className="wrx-primary wrx-asset-mine-cta"
                onClick={onNavigateMine}
              >
                Mine →
              </button>
            )
          )}
        </div>
      </div>

      {/* 2. 3-Column Independently Scrollable Staking Terminal Deck */}
      <div className="wrx-stake-deck mine-stake-deck">
        {/* LEFT COLUMN: Position + Pool + Wallet */}
        <aside
          className="wrx-stake-left mine-stake-left"
          aria-label="Your staking position"
        >
          <article className="wrx-card wrx-asset-left-card">
            <header className="wrx-asset-side-head">
              <h2>Position</h2>
              {hasWallet && (
                <button
                  type="button"
                  className={
                    staking?.canActivate
                      ? "wrx-primary wrx-mini-cta"
                      : "wrx-mini-link"
                  }
                  disabled={disabledBase || !staking?.canActivate}
                  onClick={onActivate}
                >
                  Activate
                </button>
              )}
            </header>
            <div className="wrx-position-bar" aria-hidden="true">
              <i
                className="is-active"
                style={{ width: `${activeRatioPct}%` }}
              />
              <i
                className="is-pending"
                style={{ width: `${hasAnyStake ? 100 - activeRatioPct : 0}%` }}
              />
            </div>
            {pendingBig > 0n && (
              <div
                className={`wrx-warmup-strip${staking?.canActivate ? " is-ready" : ""}`}
                aria-label="Warmup countdown"
              >
                <div className="wrx-warmup-ring">
                  <svg
                    viewBox="0 0 44 44"
                    width={44}
                    height={44}
                    aria-hidden="true"
                  >
                    <circle
                      cx="22"
                      cy="22"
                      r={warmupR}
                      fill="none"
                      stroke="var(--wt-border)"
                      strokeWidth="3.5"
                    />
                    <circle
                      cx="22"
                      cy="22"
                      r={warmupR}
                      fill="none"
                      stroke={
                        staking?.canActivate
                          ? "var(--mine-w2-pos)"
                          : "var(--mine-w2-amber)"
                      }
                      strokeWidth="3.5"
                      strokeLinecap="round"
                      strokeDasharray={`${warmupArc.toFixed(2)} ${warmupC.toFixed(2)}`}
                      transform="rotate(-90 22 22)"
                    />
                  </svg>
                  <span>{staking?.canActivate ? "✓" : `${warmupPct}%`}</span>
                </div>
                <div className="wrx-warmup-meta">
                  <b>{formatSatHuman(pendingBig.toString())} WENSAT</b>
                  <small>
                    {staking?.canActivate
                      ? "Ready to activate"
                      : warmupRemSec > 0
                        ? `Activates in ${formatDuration(warmupRemSec)}`
                        : "24h warmup in progress"}
                  </small>
                </div>
              </div>
            )}
            <div className="wrx-asset-block">
              <dl className="wrx-asset-dl">
                <div>
                  <dt>Active</dt>
                  <dd
                    title={
                      staking
                        ? exactTip(activeBig.toString(), 9, "WENSAT")
                        : undefined
                    }
                  >
                    {staking
                      ? `${formatSatHuman(activeBig.toString())} WENSAT`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>Warmup</dt>
                  <dd
                    title={
                      staking
                        ? exactTip(pendingBig.toString(), 9, "WENSAT")
                        : undefined
                    }
                  >
                    {staking
                      ? `${formatSatHuman(pendingBig.toString())} WENSAT${maturityLabel}`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>Total</dt>
                  <dd
                    title={
                      staking
                        ? exactTip(totalStakedAtoms.toString(), 9, "WENSAT")
                        : undefined
                    }
                  >
                    {staking
                      ? `${formatSatHuman(totalStakedAtoms.toString())} WENSAT`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>Pool share</dt>
                  <dd>{currentSharePct}%</dd>
                </div>
              </dl>
            </div>
          </article>

          <article className="wrx-card wrx-asset-left-card">
            <header className="wrx-asset-side-head">
              <h2>Pool</h2>
              {headerSolscanAddr && (
                <a
                  className="wrx-icon-btn wrx-icon-btn-sm"
                  href={`https://solscan.io/account/${encodeURIComponent(headerSolscanAddr)}${solscanCluster}`}
                  target="_blank"
                  rel="noreferrer"
                  aria-label="Solscan"
                  title="Solscan"
                >
                  <ExternalLink size={13} aria-hidden="true" />
                </a>
              )}
            </header>
            <div className="wrx-asset-block">
              <dl className="wrx-asset-dl">
                <div>
                  <dt>Active</dt>
                  <dd
                    title={
                      staking
                        ? exactTip(poolActiveBig.toString(), 9, "WENSAT")
                        : undefined
                    }
                  >
                    {staking
                      ? `${formatSatHuman(poolActiveBig.toString())} WENSAT`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>Pending</dt>
                  <dd
                    title={
                      staking
                        ? exactTip(poolPendingBig.toString(), 9, "WENSAT")
                        : undefined
                    }
                  >
                    {staking
                      ? `${formatSatHuman(poolPendingBig.toString())} WENSAT`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>Paid</dt>
                  <dd
                    className="wrx-lb-pos"
                    title={
                      staking
                        ? exactTip(
                            totalBtcDistributedAtoms.toString(),
                            8,
                            "BTC",
                          )
                        : undefined
                    }
                  >
                    {staking
                      ? `${formatBtcHuman(totalBtcDistributedAtoms.toString())} BTC`
                      : "—"}
                  </dd>
                </div>
                {pendingSolForBtcLamports > 0n && (
                  <div>
                    <dt>Queued</dt>
                    <dd
                      title={exactTip(
                        pendingSolForBtcLamports.toString(),
                        9,
                        "SOL",
                      )}
                    >
                      {formatSolHuman(pendingSolForBtcLamports.toString())} SOL
                    </dd>
                  </div>
                )}
                {lpBurnedLamports > 0n && (
                  <div>
                    <dt>Deepened</dt>
                    <dd title={exactTip(lpBurnedLamports.toString(), 9, "LP")}>
                      {formatSolHuman(lpBurnedLamports.toString())} LP (5%)
                    </dd>
                  </div>
                )}
              </dl>
            </div>
            <div
              className="wrx-trust-strip"
              aria-label="Verifiable on-chain proof"
            >
              {programAddress && (
                <a
                  href={`https://solscan.io/account/${encodeURIComponent(programAddress)}${solscanCluster}`}
                  target="_blank"
                  rel="noreferrer"
                >
                  Verified Build ↗
                </a>
              )}
              {poolAddress && (
                <a
                  href={`https://solscan.io/account/${encodeURIComponent(poolAddress)}${solscanCluster}`}
                  target="_blank"
                  rel="noreferrer"
                >
                  LP ↗
                </a>
              )}
              <a
                href="https://docs.wen.network/security"
                target="_blank"
                rel="noreferrer"
              >
                Timelock ↗
              </a>
            </div>
          </article>

          <article className="wrx-card wrx-asset-left-card">
            <header className="wrx-asset-side-head">
              <h2>Wallet</h2>
            </header>
            <div className="wrx-asset-block">
              <dl className="wrx-asset-dl">
                <div>
                  <dt>WENSAT</dt>
                  <dd
                    title={
                      walletSatBig !== null
                        ? exactTip(walletSatBig.toString(), 9, "WENSAT")
                        : undefined
                    }
                  >
                    {walletSatBig !== null
                      ? formatSatHuman(walletSatBig.toString())
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>BTC</dt>
                  <dd
                    title={
                      walletBtcBig !== null
                        ? exactTip(walletBtcBig.toString(), 8, "BTC")
                        : undefined
                    }
                  >
                    {walletBtcBig !== null
                      ? formatBtcHuman(walletBtcBig.toString())
                      : "—"}
                  </dd>
                </div>
              </dl>
            </div>
          </article>
        </aside>

        {/* MIDDLE COLUMN: 4 KPIs + BTC Rewards & Real Inflows Chart + Sticky Inflows | Contracts */}
        <div className="wrx-stake-mid mine-stake-mid">
          <div className="wrx-assets-kpis-4">
            <div className="wrx-proto-kpi">
              <span>Active</span>
              <b
                title={
                  staking
                    ? exactTip(activeBig.toString(), 9, "WENSAT")
                    : undefined
                }
              >
                {staking
                  ? `${formatSatHuman(activeBig.toString())} WENSAT`
                  : "—"}
              </b>
            </div>
            <div className="wrx-proto-kpi">
              <span>Pending</span>
              <b
                title={
                  staking
                    ? exactTip(pendingBig.toString(), 9, "WENSAT")
                    : undefined
                }
              >
                {staking
                  ? `${formatSatHuman(pendingBig.toString())} WENSAT${maturityLabel}`
                  : "—"}
              </b>
            </div>
            <div className="wrx-proto-kpi">
              <span>BTC APY</span>
              <b
                className={
                  yieldSummary.liveBtcApyPct !== null ? "wrx-lb-pos" : undefined
                }
              >
                {formatApyPct(yieldSummary.liveBtcApyPct)}
              </b>
            </div>
            <div className="wrx-proto-kpi">
              <span>Est. 24h</span>
              <b
                className={
                  yieldSummary.estUser24hBtc !== null ? "wrx-lb-pos" : undefined
                }
              >
                {yieldSummary.estUser24hBtc !== null
                  ? `${fmtBtcFloat(yieldSummary.estUser24hBtc)} BTC`
                  : "—"}
              </b>
            </div>
          </div>

          <section className="wrx-card wrx-chart-card" aria-label="BTC Rewards">
            <header>
              <div className="wrx-perf-head-l">
                <h2>BTC Rewards</h2>
                {hoveredInflow && (
                  <span className="wrx-perf-hover-readout">
                    #{hoveredInflow.roundSlot} · +
                    {formatSolHuman(
                      solToLamportsBig(
                        hoveredInflow.stakingSolSol ?? 0,
                      ).toString(),
                    )}{" "}
                    SOL
                  </span>
                )}
              </div>
              {isStreamingBtc ? (
                <span
                  className="wrx-stream-pill"
                  title={exactTip(streamRemainingBtcAtoms.toString(), 8, "BTC")}
                >
                  Streaming {formatBtcHuman(streamRemainingBtcAtoms.toString())}{" "}
                  BTC · {formatDuration(streamRemSec)}
                </span>
              ) : (
                <span className="wrx-chart-sub-meta">
                  Daily / 1k WENSAT:{" "}
                  {yieldSummary.dailyBtcPer1k !== null
                    ? `${fmtBtcFloat(yieldSummary.dailyBtcPer1k)} BTC`
                    : "—"}
                </span>
              )}
            </header>

            <div className="wrx-reward-row">
              <div>
                <strong
                  className="wrx-big-num"
                  title={
                    staking
                      ? exactTip(claimableBtcAtoms.toString(), 8, "BTC")
                      : undefined
                  }
                >
                  {staking ? formatBtcHuman(claimableBtcAtoms.toString()) : "—"}{" "}
                  <small>BTC</small>
                </strong>
                <span className="wrx-sub-metric">
                  Pool share {currentSharePct}%
                </span>
              </div>
              {hasWallet && (
                <button
                  type="button"
                  className={
                    canClaimBtc
                      ? "wrx-primary wrx-stake-claim-btn"
                      : "wrx-stake-claim-btn"
                  }
                  disabled={disabledBase || !canClaimBtc}
                  onClick={onClaimBtc}
                >
                  Claim BTC
                </button>
              )}
            </div>

            <div
              className={`wrx-stake-conduit-wrap${isStreamingBtc ? " is-streaming" : ""}`}
            >
              <div
                className="wrx-stake-ring"
                title={
                  useUserShareRing
                    ? `Your share of active staking pool: ${currentSharePct}%`
                    : stakedSupplyPct !== null
                      ? `${stakedSupplyPct.toFixed(1)}% of circulating WENSAT is staked`
                      : "Staking pool share"
                }
              >
                <svg
                  viewBox="0 0 64 64"
                  width={64}
                  height={64}
                  role="img"
                  aria-label={
                    useUserShareRing
                      ? `${currentSharePct}% pool share`
                      : `${poolRingPct.toFixed(1)}% staked supply`
                  }
                >
                  <defs>
                    <linearGradient
                      id="wrxSatStakeRingGrad"
                      x1="0%"
                      y1="0%"
                      x2="100%"
                      y2="100%"
                    >
                      <stop offset="0%" stopColor="var(--mine-w2-violet)" />
                      <stop offset="55%" stopColor="var(--mine-w2-sky)" />
                      <stop offset="100%" stopColor="var(--mine-w2-amber)" />
                    </linearGradient>
                  </defs>
                  <circle
                    cx="32"
                    cy="32"
                    r={poolRingR}
                    fill="none"
                    stroke="var(--wt-border)"
                    strokeWidth="5.5"
                  />
                  {poolRingArc > 0 && (
                    <circle
                      cx="32"
                      cy="32"
                      r={poolRingR}
                      fill="none"
                      stroke="url(#wrxSatStakeRingGrad)"
                      strokeWidth="5.5"
                      strokeLinecap="round"
                      strokeDasharray={`${poolRingArc.toFixed(2)} ${poolRingC.toFixed(2)}`}
                      transform="rotate(-90 32 32)"
                    />
                  )}
                </svg>
                <div className="wrx-stake-ring-val">
                  <b>
                    {useUserShareRing
                      ? `${numericSharePct.toFixed(1)}%`
                      : stakedSupplyPct !== null
                        ? `${stakedSupplyPct.toFixed(0)}%`
                        : "0%"}
                  </b>
                  <span>{useUserShareRing ? "Share" : "Staked"}</span>
                </div>
              </div>

              <div className="wrx-stake-conduit-main">
                <div className="wrx-stake-conduit-head">
                  <span className="wrx-stake-conduit-node">
                    <i className="is-sat" aria-hidden="true" />
                    WENSAT
                  </span>
                  <span className="wrx-stake-conduit-meta">
                    {isStreamingBtc ? (
                      <>
                        <i className="wrx-stake-live-dot" aria-hidden="true" />
                        <b>{formatDuration(streamRemSec)}</b>
                        {userStreamBtcAtoms > 0n
                          ? ` · Your share ${formatBtcHuman(userStreamBtcAtoms.toString())} BTC`
                          : ` · ${formatBtcHuman(streamRemainingBtcAtoms.toString())} BTC`}
                      </>
                    ) : (
                      <span>13% protocol SOL → 24h BTC stream</span>
                    )}
                  </span>
                  <span className="wrx-stake-conduit-node">
                    <i className="is-btc" aria-hidden="true" />
                    BTC
                  </span>
                </div>
                <div
                  className="wrx-stake-conduit-track"
                  role="progressbar"
                  aria-valuenow={streamElapsedPct}
                  aria-valuemin={0}
                  aria-valuemax={100}
                >
                  <div
                    className="wrx-stake-conduit-fill"
                    style={{
                      width: `${Math.max(isStreamingBtc ? 8 : 0, streamElapsedPct)}%`,
                    }}
                  >
                    {isStreamingBtc && (
                      <span
                        className="wrx-stake-conduit-spark"
                        aria-hidden="true"
                      />
                    )}
                  </div>
                </div>
                <div className="wrx-stake-conduit-foot">
                  <span>24h linear BTC release</span>
                  <span>
                    {staking
                      ? `${formatBtcHuman(totalBtcDistributedAtoms.toString())} BTC paid`
                      : "—"}
                  </span>
                </div>
              </div>
            </div>

            {yieldSummary.estUser24hBtc !== null && (
              <div className="wrx-portfolio-econ-strip">
                <span>
                  <em>Est. 24h</em>
                  <b className="wrx-lb-pos">
                    {fmtBtcFloat(yieldSummary.estUser24hBtc)} BTC
                  </b>
                </span>
                <span>
                  <em>Est. 7d</em>
                  <b className="wrx-lb-pos">
                    {fmtBtcFloat(yieldSummary.estUser24hBtc * 7)} BTC
                  </b>
                </span>
                <span>
                  <em>Est. 30d</em>
                  <b className="wrx-lb-pos">
                    {fmtBtcFloat(yieldSummary.estUser24hBtc * 30)} BTC
                  </b>
                </span>
              </div>
            )}

            {chartRounds.length > 0 &&
              (() => {
                const W = 520;
                const H = 96;
                const padL = 6;
                const padR = 6;
                const padT = 8;
                const padB = 18;
                const plotW = W - padL - padR;
                const plotH = H - padT - padB;
                const slotW = plotW / chartRounds.length;
                const barW = Math.max(8, Math.min(28, slotW * 0.6));
                const hovX =
                  hoveredInflowIdx !== null
                    ? padL + hoveredInflowIdx * slotW + slotW / 2
                    : null;
                return (
                  <div className="wrx-stake-inflow-wrap">
                    <div className="wrx-stake-inflow-head">
                      <span className="wrx-proto-muted">
                        Recent staker inflows ({chartRounds.length}r)
                      </span>
                      {hoveredInflow && (
                        <span className="wrx-chart-hover-chip">
                          #{hoveredInflow.roundSlot} · +
                          {formatSolHuman(
                            solToLamportsBig(
                              hoveredInflow.stakingSolSol ?? 0,
                            ).toString(),
                          )}{" "}
                          SOL
                        </span>
                      )}
                    </div>
                    <svg
                      className="wrx-asset-svg wrx-interactive-svg wrx-stake-inflow-svg"
                      viewBox={`0 0 ${W} ${H}`}
                      role="img"
                      aria-label="Recent staker inflows"
                      onMouseMove={(e) => {
                        const rect = e.currentTarget.getBoundingClientRect();
                        if (!rect.width) return;
                        const svgX = ((e.clientX - rect.left) / rect.width) * W;
                        const idx = Math.max(
                          0,
                          Math.min(
                            chartRounds.length - 1,
                            Math.floor((svgX - padL) / slotW),
                          ),
                        );
                        setHoveredInflowIdx(idx);
                      }}
                      onMouseLeave={() => setHoveredInflowIdx(null)}
                    >
                      <defs>
                        <linearGradient
                          id="wrxStakeInflowGrad"
                          x1="0%"
                          y1="0%"
                          x2="0%"
                          y2="100%"
                        >
                          <stop
                            offset="0%"
                            stopColor="var(--mine-w2-pos)"
                            stopOpacity="0.95"
                          />
                          <stop
                            offset="65%"
                            stopColor="var(--mine-w2-sky)"
                            stopOpacity="0.65"
                          />
                          <stop
                            offset="100%"
                            stopColor="var(--mine-w2-violet)"
                            stopOpacity="0.2"
                          />
                        </linearGradient>
                      </defs>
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
                      {chartRounds.map((r, i) => {
                        const v = r.stakingSolSol ?? 0;
                        const h = Math.max(4, (v / maxInflowSol) * plotH);
                        const x = padL + i * slotW + (slotW - barW) / 2;
                        const y = padT + plotH - h;
                        const solStr = formatSolHuman(
                          solToLamportsBig(v).toString(),
                        );
                        const isHov = hoveredInflowIdx === i;
                        return (
                          <g key={r.roundSlot}>
                            <rect
                              x={x}
                              y={y}
                              width={barW}
                              height={h}
                              rx="3"
                              fill="url(#wrxStakeInflowGrad)"
                              opacity={
                                hoveredInflowIdx === null
                                  ? "0.88"
                                  : isHov
                                    ? "1"
                                    : "0.42"
                              }
                            >
                              <title>{`#${r.roundSlot}: +${solStr} SOL routed to stakers`}</title>
                            </rect>
                            <rect
                              x={x + 1}
                              y={y}
                              width={Math.max(2, barW - 2)}
                              height="2"
                              rx="1"
                              fill="var(--mine-w2-pos)"
                              opacity={
                                hoveredInflowIdx === null || isHov
                                  ? "0.95"
                                  : "0.35"
                              }
                            />
                          </g>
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
                        #{chartRounds[0].roundSlot}
                      </text>
                      <text
                        x={W - padR}
                        y={H - 3}
                        textAnchor="end"
                        fill="var(--wt-muted)"
                        fontSize="9.5"
                      >
                        #{chartRounds[chartRounds.length - 1].roundSlot}
                      </text>
                    </svg>
                  </div>
                );
              })()}
          </section>

          <section
            className="wrx-card wrx-yield-sim-card"
            aria-label="BTC Yield Simulator"
          >
            <div className="wrx-yield-sim-head">
              <div>
                <h2>BTC Yield Simulator</h2>
                <span className="wrx-proto-muted">{simPace.source}</span>
              </div>
              <div
                className="wrx-yield-sim-chips"
                role="group"
                aria-label="Simulator WENSAT presets"
              >
                {SIM_PRESETS.map((p) => (
                  <button
                    key={p.label}
                    type="button"
                    aria-pressed={simAmount === p.value}
                    onClick={() => {
                      setSimAmount(p.value);
                      setSimInput(String(p.value));
                    }}
                  >
                    {p.label}
                  </button>
                ))}
                <button
                  type="button"
                  className="wrx-yield-sim-use"
                  onClick={() => {
                    setMode("stake");
                    setAmountSat(String(simAmount));
                  }}
                >
                  Use →
                </button>
              </div>
            </div>

            <div className="wrx-yield-sim-controls">
              <input
                type="range"
                className="wrx-yield-sim-slider"
                aria-label="Simulated stake amount in WENSAT"
                min={0}
                max={1000}
                step={1}
                value={simSatToSlider(simAmount)}
                onChange={(e) => {
                  const next = sliderToSimSat(Number(e.target.value));
                  setSimAmount(next);
                  setSimInput(String(next));
                }}
              />
              <label className="wrx-yield-sim-input-wrap">
                <input
                  type="text"
                  inputMode="numeric"
                  aria-label="Simulated WENSAT amount"
                  value={simInput}
                  onChange={(e) => {
                    const v = e.target.value.replace(/[^0-9.]/g, "");
                    setSimInput(v);
                    const n = Number(v);
                    if (Number.isFinite(n) && n > 0) {
                      setSimAmount(Math.min(1_000_000, n));
                    }
                  }}
                />
                <span>WENSAT</span>
              </label>
            </div>

            <div className="wrx-yield-sim-grid">
              <div>
                <span>Est. Daily</span>
                <b className={simDailyBtc !== null ? "wrx-lb-pos" : undefined}>
                  {simDailyBtc !== null
                    ? `${fmtBtcFloat(simDailyBtc)} BTC`
                    : "—"}
                </b>
                <small>{fmtUsdCompact(simDailyUsd)}</small>
              </div>
              <div>
                <span>Est. Monthly</span>
                <b className={simDailyBtc !== null ? "wrx-lb-pos" : undefined}>
                  {simDailyBtc !== null
                    ? `${fmtBtcFloat(simDailyBtc * 30)} BTC`
                    : "—"}
                </b>
                <small>
                  {fmtUsdCompact(
                    simDailyUsd !== null ? simDailyUsd * 30 : null,
                  )}
                </small>
              </div>
              <div>
                <span>Est. Yearly</span>
                <b className={simDailyBtc !== null ? "wrx-lb-pos" : undefined}>
                  {simDailyBtc !== null
                    ? `${fmtBtcFloat(simDailyBtc * 365)} BTC`
                    : "—"}
                </b>
                <small>
                  {fmtUsdCompact(
                    simDailyUsd !== null ? simDailyUsd * 365 : null,
                  )}
                </small>
              </div>
            </div>
          </section>

          <div className="wrx-portfolio-mid-head">
            <div
              className="wrx-proto-toggle wrx-assets-tabs"
              role="group"
              aria-label="Staking details"
            >
              <button
                type="button"
                aria-pressed={midTab === "inflows"}
                onClick={() => setMidTab("inflows")}
              >
                Inflows
                {yieldSummary.recentStakerRounds.length > 0 && (
                  <span className="wrx-tab-count">
                    {yieldSummary.recentStakerRounds.length}
                  </span>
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

          <div className="wrx-card wrx-portfolio-records">
            {midTab === "inflows" ? (
              yieldSummary.recentStakerRounds.length > 0 ? (
                <div className="wrx-entry-table-scroll">
                  <table
                    className="wrx-entry-table wrx-proto-table"
                    aria-label="Recent staker inflows"
                  >
                    <thead>
                      <tr>
                        <th>Round</th>
                        <th>Pool</th>
                        <th>Staker share</th>
                      </tr>
                    </thead>
                    <tbody>
                      {yieldSummary.recentStakerRounds.map((r) => {
                        const poolLamps = solToLamportsBig(r.poolSol);
                        const stakeLamps = solToLamportsBig(
                          r.stakingSolSol ?? 0,
                        );
                        return (
                          <tr key={r.roundSlot}>
                            <th scope="row">#{r.roundSlot}</th>
                            <td
                              title={exactTip(poolLamps.toString(), 9, "SOL")}
                            >
                              {formatSolHuman(poolLamps.toString())} SOL
                            </td>
                            <td
                              className="wrx-lb-pos"
                              title={exactTip(stakeLamps.toString(), 9, "SOL")}
                            >
                              +{formatSolHuman(stakeLamps.toString())} SOL
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              ) : (
                <p className="wrx-muted-line">
                  No staking inflows recorded yet.
                </p>
              )
            ) : stakingContracts.length > 0 ? (
              <div className="wrx-addr-list">
                {stakingContracts.map((row) => (
                  <div key={row.key} className="wrx-addr-row">
                    <span className="wrx-addr-label">{row.label}</span>
                    <div className="wrx-addr-actions">
                      <code className="wrx-addr-code" title={row.addr}>
                        {shortAddr(row.addr)}
                      </code>
                      <button
                        type="button"
                        className={`wrx-icon-btn wrx-icon-btn-sm${copiedKey === row.key ? " is-copied" : ""}`}
                        aria-label={
                          copiedKey === row.key
                            ? `Copied ${row.label}`
                            : `Copy ${row.label}`
                        }
                        title={copiedKey === row.key ? "Copied" : "Copy"}
                        onClick={() => copyAddr(row.key, row.addr)}
                      >
                        {copiedKey === row.key ? (
                          <Check size={12} aria-hidden="true" />
                        ) : (
                          <Copy size={12} aria-hidden="true" />
                        )}
                      </button>
                      <a
                        className="wrx-icon-btn wrx-icon-btn-sm"
                        href={`https://solscan.io/account/${encodeURIComponent(row.addr)}${solscanCluster}`}
                        target="_blank"
                        rel="noreferrer"
                        aria-label={`Open ${row.label} on Solscan`}
                        title="Solscan"
                      >
                        <ExternalLink size={12} aria-hidden="true" />
                      </a>
                    </div>
                  </div>
                ))}
              </div>
            ) : (
              <p className="wrx-muted-line">Contract addresses unavailable.</p>
            )}
          </div>
        </div>

        {/* RIGHT COLUMN: Sticky Stake | Unstake Composer */}
        <aside
          className="wrx-card wrx-stake-right mine-stake-right"
          aria-label="Stake or unstake composer"
        >
          <div
            className="wrx-composer-tabs"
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

          <div className="wrx-stake-composer-body mine-stake-composer-body">
            {!hasWallet ? (
              <div className="wrx-empty">
                <button
                  type="button"
                  className="wrx-primary"
                  onClick={onAddWallet}
                >
                  + Add Mining Wallet
                </button>
              </div>
            ) : (
              <>
                <div className="wrx-amount-meta">
                  <span>{mode === "stake" ? "Wallet" : "Staked"}</span>
                  <b title={exactTip(sourceAtoms.toString(), 9, "WENSAT")}>
                    {formatSatHuman(sourceAtoms.toString())} WENSAT
                  </b>
                </div>

                <label className="wrx-amount">
                  Amount
                  <input
                    name="stakeAmount"
                    aria-label="Amount in WENSAT"
                    inputMode="decimal"
                    value={amountSat}
                    onChange={(e) => setAmountSat(e.target.value)}
                  />
                  <span>WENSAT</span>
                </label>

                <div
                  className="wrx-pct-chips"
                  role="group"
                  aria-label="Quick stake percentage"
                >
                  {[25, 50, 75].map((pct) => (
                    <button
                      key={pct}
                      type="button"
                      disabled={busy || sourceAtoms <= 0n}
                      onClick={() => handlePercentClick(pct)}
                    >
                      {pct}%
                    </button>
                  ))}
                  {mode === "stake" ? (
                    <button
                      type="button"
                      disabled={busy || (walletSatBig ?? 0n) <= 0n}
                      onClick={() => {
                        if (walletSatBig && walletSatBig > 0n) {
                          setAmountSat(formatExactSatAtoms(walletSatBig));
                        }
                      }}
                    >
                      Max wallet
                    </button>
                  ) : (
                    <button
                      type="button"
                      disabled={busy || totalStakedAtoms <= 0n}
                      onClick={() => {
                        if (totalStakedAtoms > 0n) {
                          setAmountSat(formatExactSatAtoms(totalStakedAtoms));
                        }
                      }}
                    >
                      Max staked
                    </button>
                  )}
                </div>

                {projection.projectedSharePct !== null && (
                  <div
                    className="wrx-stake-preview-box"
                    title="Projected share of the active staking pool after this transaction"
                  >
                    <div className="wrx-stake-preview-head">
                      <span>Pool share</span>
                      <b>
                        {currentSharePct}% →{" "}
                        <span
                          className={
                            Number(projection.projectedSharePct) >=
                            Number(currentSharePct)
                              ? "wrx-lb-pos"
                              : undefined
                          }
                        >
                          {projection.projectedSharePct}%
                        </span>
                      </b>
                    </div>
                    <div className="wrx-stake-preview-track">
                      <i
                        style={{
                          width: `${Math.max(Number(projection.projectedSharePct) > 0 ? 3 : 0, Math.min(100, Number(projection.projectedSharePct) || 0))}%`,
                        }}
                      />
                    </div>
                  </div>
                )}

                <dl className="wrx-dense-dl">
                  <div>
                    <dt>Minimum</dt>
                    <dd>{formatSatHuman(minStakeAtoms.toString())} WENSAT</dd>
                  </div>
                  {projection.projectedSharePct !== null && (
                    <div>
                      <dt>Share</dt>
                      <dd>{projection.projectedSharePct}%</dd>
                    </div>
                  )}
                  {yieldSummary.estUser24hBtc !== null && (
                    <>
                      <div>
                        <dt>Est. 24h</dt>
                        <dd className="wrx-lb-pos">
                          {fmtBtcFloat(yieldSummary.estUser24hBtc)} BTC
                        </dd>
                      </div>
                      <div>
                        <dt>Est. 30d</dt>
                        <dd className="wrx-lb-pos">
                          {fmtBtcFloat(yieldSummary.estUser24hBtc * 30)} BTC
                        </dd>
                      </div>
                    </>
                  )}
                  {projection.warmupResetActive && (
                    <div>
                      <dt>Warmup</dt>
                      <dd className="wrx-lb-neg">24h reset</dd>
                    </div>
                  )}
                </dl>
                {mode === "stake" && (walletSatBig ?? 0n) < minStakeAtoms && (
                  <p className="wrx-muted-line">
                    {(walletSatBig ?? 0n) === 0n
                      ? "Mine or acquire at least 1 WENSAT to stake."
                      : "Minimum stake is 1 WENSAT."}
                  </p>
                )}
              </>
            )}
          </div>

          {hasWallet && (
            <div className="wrx-composer-foot">
              {mode === "stake" ? (
                <button
                  type="button"
                  className="wrx-primary wrx-desktop-review"
                  disabled={disabledBase || !projection.validStakeAmount}
                  onClick={() => onStake(submitAmountSat)}
                >
                  {projection.stakeBlocked
                    ? paused
                      ? "Paused"
                      : "Wind-down"
                    : "Stake WENSAT"}
                </button>
              ) : (
                <button
                  type="button"
                  className="wrx-primary wrx-desktop-review"
                  disabled={disabledBase || !projection.validUnstakeAmount}
                  onClick={() => onUnstake(submitAmountSat)}
                >
                  Unstake
                </button>
              )}
            </div>
          )}
        </aside>
      </div>

      {/* 3. Pinned Bottom Telemetry Bar */}
      <footer
        className="wrx-telemetry-bar wrx-assets-telemetry wrx-stake-telemetry"
        role="region"
        aria-label="Staking status bar"
      >
        <span className="wrx-tel-item">
          <i className={`wrx-tel-dot ${online ? "is-ok" : "is-warn"}`} />
          {online ? "Live" : "Offline"}
        </span>
        <span className="wrx-tel-item">
          Pool {formatSatHuman(poolActiveBig.toString())} WENSAT
        </span>
        {stakedSupplyPct !== null && (
          <span className="wrx-tel-item wrx-tel-hide-md">
            Staked {stakedSupplyPct.toFixed(1)}%
          </span>
        )}
        <span className="wrx-tel-group-right">
          <span className="wrx-tel-item wrx-tel-hide-lg">
            BTC APY {formatApyPct(yieldSummary.liveBtcApyPct)}
          </span>
          <span className="wrx-tel-item wrx-tel-hide-md">
            24h stream {formatBtcHuman(streamRemainingBtcAtoms.toString())} BTC
          </span>
          <span className="wrx-tel-item">Share {currentSharePct}%</span>
          <ShellFooterVersion />
        </span>
      </footer>
    </section>
  );
}
