import type { ClaimMode } from "./mine-claim-state";
import { MineAccounting } from "./MineAccounting";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Dialog } from "../../components/shared";
import { ShellFooterVersion } from "../../components/ShellFooterVersion";
import { Check, Copy, ExternalLink, Radio } from "../../icons";
import { useUI } from "../../ui-preferences";
import type {
  PortfolioResponse,
  FcodStakingState,
  LeaderboardRound,
  ProtocolStats,
  StakingOverviewResponse,
} from "../../wen-mining";
import { MineFcodStakingPanel } from "./MineFcodStakingPanel";
import {
  computeLiveBtcApyPct,
  formatApyPct,
  projectWensatStreamAt,
} from "./MineShareCardModal";

export { projectWensatStreamAt };
import {
  exactTip,
  formatBtcHuman,
  formatSatHuman,
  formatSolHuman,
  solToLamportsBig,
} from "./mine-format";

const MIN_STAKE_ATOMS_DEFAULT = 1_000_000_000n;

function readStakeAssetFromHash(): "wensat" | "fcod" {
  if (typeof window === "undefined") return "wensat";
  const q = window.location.hash.split("?")[1] ?? "";
  return new URLSearchParams(q).get("asset")?.toLowerCase() === "fcod"
    ? "fcod"
    : "wensat";
}

function shortAddr(addr: string): string {
  if (!addr || addr.length <= 10) return addr || "—";
  return `${addr.slice(0, 4)}…${addr.slice(-4)}`;
}

function parseExactAtoms(raw?: string | null): bigint | null {
  if (typeof raw !== "string" || !/^[0-9]+$/.test(raw.trim())) return null;
  return BigInt(raw.trim());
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
  const stakeBlocked = Boolean(paused || phase === 3 || phase === 255);
  const validStakeAmount =
    hasStakingState &&
    !stakeBlocked &&
    parsedAtoms !== null &&
    parsedAtoms >= minStakeAtoms &&
    (walletSatBig === null || parsedAtoms <= walletSatBig);
  const unstakeRemaining =
    parsedAtoms !== null && totalStakedAtoms >= parsedAtoms
      ? totalStakedAtoms - parsedAtoms
      : -1n;
  const validUnstakeAmount =
    hasStakingState &&
    parsedAtoms !== null &&
    parsedAtoms > 0n &&
    parsedAtoms <= totalStakedAtoms &&
    (unstakeRemaining === 0n || unstakeRemaining >= minStakeAtoms);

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
      const effPending = canActivate ? 0n : pendingBig;
      const effActive = activeBig + autoPromoteBig;
      const effPool = poolActiveBig + autoPromoteBig;
      const fromPending = parsedAtoms <= effPending ? parsedAtoms : effPending;
      const fromActive = parsedAtoms - fromPending;
      const remActive = effActive > fromActive ? effActive - fromActive : 0n;
      const remPool = effPool > fromActive ? effPool - fromActive : 0n;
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
  effectiveDailyPoolBtc: number | null;
  isHistoricalRate: boolean;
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
  btcUsd,
  wensatUsd,
  fallbackDailyBtc = null,
}: {
  rounds: readonly LeaderboardRound[];
  streamRemainingBtcAtoms: bigint;
  streamEndTs: number;
  nowSec: number;
  poolActiveBig: bigint;
  activeBig: bigint;
  addedActiveBig?: bigint;
  btcUsd: number | null;
  wensatUsd: number | null;
  fallbackDailyBtc?: number | null;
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
        : null;

  const effectiveDailyPoolBtc = dailyPoolBtc ?? fallbackDailyBtc ?? null;
  const isHistoricalRate =
    dailyPoolBtc === null && effectiveDailyPoolBtc !== null;

  const activeWensat = Number(poolActiveBig) / 1e9;
  const dailyBtcPer1k =
    effectiveDailyPoolBtc !== null && activeWensat > 0
      ? (effectiveDailyPoolBtc / activeWensat) * 1000
      : null;

  const liveBtcApyPct = computeLiveBtcApyPct({
    dailyPoolBtc: effectiveDailyPoolBtc,
    activeWensat,
    btcUsd,
    wensatUsd,
  });

  let estUser24hBtc: number | null = null;
  if (effectiveDailyPoolBtc !== null && activeBig > 0n && poolActiveBig > 0n) {
    const denom = Number(poolActiveBig) / 1e9;
    const mine = Number(activeBig) / 1e9;
    estUser24hBtc =
      denom > 0 && mine > 0 ? effectiveDailyPoolBtc * (mine / denom) : null;
  }

  return {
    recentStakerRounds,
    trailing24hStakingBtc,
    dailyPoolBtc,
    effectiveDailyPoolBtc,
    isHistoricalRate,
    dailyBtcPer1k,
    liveBtcApyPct,
    estUser24hBtc,
  };
}

export interface MineStakePageProps {
  claimMode?: ClaimMode;
  portfolio?: PortfolioResponse | null;
  staking: StakingOverviewResponse | null;
  fcodState?: FcodStakingState | null;
  stats?: ProtocolStats | null;
  rounds?: LeaderboardRound[];
  btcUsd?: number | null;
  cluster?: string;
  selectedWalletId: string;
  online?: boolean;
  statusRail?: ReactNode;
  mainnetLocked: boolean;
  busy: boolean;
  error?: string;
  unclaimedSatAtoms?: bigint;
  onClaimAndStake?: () => void;
  onStake: (amountSat: number, amountAtoms?: string) => void;
  onUnstake: (amountSat: number, amountAtoms?: string) => void;
  onActivate: () => void;
  onClaimBtc: () => void;
  onRecover?: () => void;
  uncertain?: boolean;
  onFcodDeposit?: (amountFcod: number, amountAtoms?: string) => void;
  onFcodRedeem?: (amountXfcod: number, amountAtoms?: string) => void;
  onRefreshStaking?: () => void;
  onAddWallet?: () => void;
  onNavigateMine?: () => void;
  autoStakeWensat?: boolean;
  onToggleAutoStakeWensat?: (next: boolean) => void;
  activeAsset?: "wensat" | "fcod";
  onAssetChange?: (next: "wensat" | "fcod") => void;
}

export function MineStakePage({
  portfolio: suppliedPortfolio,
  staking: suppliedStaking,
  fcodState = null,
  stats = null,
  rounds = [],
  btcUsd = null,
  cluster = "devnet",
  selectedWalletId,
  online = true,
  statusRail,
  mainnetLocked,
  busy,
  error = "",
  claimMode = "manual",
  unclaimedSatAtoms = 0n,
  onClaimAndStake,
  onStake,
  onUnstake,
  onActivate,
  onClaimBtc,
  onRecover,
  uncertain = false,
  onFcodDeposit,
  onFcodRedeem,
  onRefreshStaking,
  onAddWallet,
  onNavigateMine,
  autoStakeWensat = false,
  onToggleAutoStakeWensat,
  activeAsset: activeAssetProp,
  onAssetChange,
}: MineStakePageProps) {
  const { t } = useUI();
  const [localAsset, setLocalAsset] = useState<"wensat" | "fcod">(
    readStakeAssetFromHash,
  );
  const activeAsset = activeAssetProp ?? localAsset;
  const maturedRefreshedRef = useRef<number | null>(null);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onHash = () => {
      const next = readStakeAssetFromHash();
      setLocalAsset(next);
      onAssetChange?.(next);
    };
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, [onAssetChange]);

  const selectAsset = (next: "wensat" | "fcod") => {
    setLocalAsset(next);
    onAssetChange?.(next);
    if (
      typeof window !== "undefined" &&
      (window.location.hash === "#mine/stake" ||
        window.location.hash.startsWith("#mine/stake?"))
    ) {
      const target = next === "fcod" ? "#mine/stake?asset=fcod" : "#mine/stake";
      if (window.location.hash !== target) {
        window.history.replaceState(null, "", target);
      }
    }
  };
  const [mode, setMode] = useState<"stake" | "unstake">("stake");
  const [midTab, setMidTab] = useState<"inflows" | "contracts">("inflows");
  const [amountSat, setAmountSat] = useState("10");
  const [hoveredInflowIdx, setHoveredInflowIdx] = useState<number | null>(null);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [nowSec, setNowSec] = useState(() => Math.floor(Date.now() / 1000));
  const [pendingOp, setPendingOp] = useState<
    "stake" | "unstake" | "activate" | "claim_btc" | "claim_and_stake" | null
  >(null);

  useEffect(() => {
    if (!busy) setPendingOp(null);
  }, [busy]);

  const solscanCluster = cluster === "mainnet-beta" ? "" : "?cluster=devnet";
  const hasWallet = Boolean(selectedWalletId);

  const portfolio =
    hasWallet &&
    suppliedPortfolio?.walletId === selectedWalletId &&
    suppliedPortfolio.cluster === cluster
      ? suppliedPortfolio
      : null;
  // Keep protocol-wide pool data available for viewers without a wallet.
  const staking =
    suppliedStaking?.cluster === cluster &&
    (suppliedStaking.walletId ?? "") === selectedWalletId
      ? suppliedStaking
      : null;
  const boundPosition = hasWallet && !!staking;
  const positionKnown =
    boundPosition &&
    parseExactAtoms(staking?.userActiveSatAtoms) != null &&
    parseExactAtoms(staking?.userPendingSatAtoms) != null;
  const stakingBtcKnown =
    boundPosition && parseExactAtoms(staking?.claimableBtcAtoms) != null;
  const activeBig =
    parseExactAtoms(staking?.userActiveSatAtoms) ??
    satToAtomsBig(staking?.userActiveSat ?? 0);
  const pendingBig =
    parseExactAtoms(staking?.userPendingSatAtoms) ??
    satToAtomsBig(staking?.userPendingSat ?? 0);
  const totalStakedAtoms = activeBig + pendingBig;
  const hasAnyStake = totalStakedAtoms > 0n;

  const poolActiveBig =
    parseExactAtoms(staking?.totalActiveSatAtoms) ??
    satToAtomsBig(staking?.totalActiveSat ?? 0);
  const poolPendingBig =
    parseExactAtoms(staking?.totalPendingSatAtoms) ??
    satToAtomsBig(staking?.totalPendingSat ?? 0);
  const poolTotalStakedBig = poolActiveBig + poolPendingBig;

  const walletSatBig =
    staking !== null
      ? (parseExactAtoms(staking.walletSatAtoms) ??
        satToAtomsBig(staking.walletSatBalance))
      : null;

  const liveStream = projectWensatStreamAt(staking, nowSec);
  const claimableBtcAtoms = BigInt(liveStream.claimableBtcAtoms);
  const streamRemainingBtcAtoms = BigInt(liveStream.streamRemainingBtc);
  const totalBtcDistributedAtoms =
    parseExactAtoms(staking?.totalBtcDistributedAtoms) ??
    btcToAtomsBig(staking?.totalBtcDistributed ?? 0);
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
    const now = Math.floor(Date.now() / 1000);
    setNowSec(now);
    const remMat =
      isWaitingMaturity && matureAt ? Math.max(0, matureAt - now) : Infinity;
    const remStream = isStreamingBtc
      ? Math.max(0, streamEndTs - now)
      : Infinity;
    const intervalMs = Math.min(remMat, remStream) >= 3600 ? 5000 : 1000;
    const timer = window.setInterval(() => {
      if (typeof document === "undefined" || !document.hidden) {
        setNowSec(Math.floor(Date.now() / 1000));
      }
    }, intervalMs);
    return () => window.clearInterval(timer);
  }, [isWaitingMaturity, isStreamingBtc, matureAt, streamEndTs]);

  useEffect(() => {
    if (!isWaitingMaturity || matureAt === null || nowSec < matureAt || busy) {
      return;
    }
    if (maturedRefreshedRef.current === matureAt) return;
    maturedRefreshedRef.current = matureAt;
    onRefreshStaking?.();
  }, [isWaitingMaturity, matureAt, nowSec, busy, onRefreshStaking]);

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

  const fallbackDailyBtc = (() => {
    const totBtc = Number(totalBtcDistributedAtoms) / 1e8;
    if (totBtc <= 0) return null;
    const gradSec = Number(stats?.graduatedAt || 0);
    const totalRoundCount =
      (stats?.epoch && stats.epoch > 0 ? stats.epoch : rounds.length) || 144;
    const spanDays =
      gradSec > 0 && nowSec > gradSec
        ? Math.max(1, (nowSec - gradSec) / 86400)
        : Math.max(1, totalRoundCount / 144);
    return totBtc / spanDays;
  })();

  const yieldSummary = useMemo(
    () =>
      computeStakingYieldSummary({
        rounds,
        streamRemainingBtcAtoms,
        streamEndTs,
        nowSec,
        poolActiveBig,
        activeBig,
        btcUsd: liveBtcUsd,
        wensatUsd: stats?.lpMarket?.priceUsd ?? null,
        fallbackDailyBtc,
      }),
    [
      rounds,
      streamRemainingBtcAtoms,
      streamEndTs,
      nowSec,
      poolActiveBig,
      activeBig,
      liveBtcUsd,
      stats?.lpMarket?.priceUsd,
      fallbackDailyBtc,
    ],
  );

  const effectiveDailyPool = yieldSummary.effectiveDailyPoolBtc;
  const typedEst24hBtc = (() => {
    if (effectiveDailyPool === null) return null;
    if (mode === "stake" && parsedAtoms !== null && parsedAtoms > 0n) {
      const typedSat = Number(parsedAtoms) / 1e9;
      const denom =
        Number(poolActiveBig) / 1e9 + Number(autoPromoteBig) / 1e9 + typedSat;
      return denom > 0 ? effectiveDailyPool * (typedSat / denom) : null;
    }
    return yieldSummary.estUser24hBtc;
  })();

  const nonNormalPhaseLabel = staking
    ? paused
      ? "Paused"
      : phase === 255 ||
          staking.source === "stopped" ||
          staking.source === "gated"
        ? "Offline"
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

  const canClaimBtc =
    claimableBtcAtoms > 0n &&
    hasWallet &&
    !mainnetLocked &&
    Boolean(staking) &&
    phase !== 255;
  const disabledBase = !positionKnown || busy || mainnetLocked || phase === 255;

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
    : matureAt !== null && nowSec >= matureAt
      ? 99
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
        : 0;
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

  const [showVaultModal, setShowVaultModal] = useState(false);
  const [vaultQuery, setVaultQuery] = useState("");
  const [mobileTab, setMobileTab] = useState<"stake" | "rewards" | "pool">(
    "stake",
  );
  const stakeVaultOptions = useMemo(
    () => [
      {
        id: "wensat" as const,
        name: "Satcoin",
        ticker: "WENSAT",
        subtitle: "BTC Treasury Yield Vault",
        stat:
          totalStakedAtoms > 0n
            ? `${formatSatHuman(totalStakedAtoms.toString())} WENSAT`
            : "—",
        sub:
          yieldSummary.liveBtcApyPct !== null
            ? `${formatApyPct(yieldSummary.liveBtcApyPct)} APY`
            : "BTC yield",
      },
      {
        id: "fcod" as const,
        name: "FCOD",
        ticker: "xFCOD",
        subtitle: "Auto-compounding SPL Share Vault",
        stat: fcodState?.configured
          ? `${(fcodState.exchangeRate ?? 1).toFixed(4)} FCOD`
          : "Preview",
        sub: fcodState?.annualizedApyPct
          ? `${fcodState.annualizedApyPct.toFixed(1)}% APY`
          : "Buyback share",
      },
    ],
    [totalStakedAtoms, yieldSummary.liveBtcApyPct, fcodState],
  );
  const filteredStakeVaults = useMemo(() => {
    const q = vaultQuery.trim().toLowerCase();
    if (!q) return stakeVaultOptions;
    return stakeVaultOptions.filter(
      (v) =>
        v.name.toLowerCase().includes(q) ||
        v.ticker.toLowerCase().includes(q) ||
        v.subtitle.toLowerCase().includes(q),
    );
  }, [vaultQuery, stakeVaultOptions]);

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
        title={
          activeAsset === "wensat"
            ? "Switch staking vault"
            : "Switch to Satcoin staking"
        }
        className={`wrx-stake-switch-tab${activeAsset === "wensat" ? " is-active" : ""}`}
        onClick={() => {
          if (activeAsset !== "wensat") {
            selectAsset("wensat");
          } else {
            setShowVaultModal(true);
          }
        }}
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
        className="wrx-stake-switch-tab wrx-stake-all-btn"
        aria-label="Browse staking vaults"
        title="Browse staking vaults"
        onClick={() => setShowVaultModal(true)}
      >
        <span className="wrx-caret" aria-hidden="true">
          ▾
        </span>
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={activeAsset === "fcod"}
        className={`wrx-stake-switch-tab wrx-stake-fcod-tab${activeAsset === "fcod" ? " is-active" : ""}`}
        onClick={() => selectAsset("fcod")}
      >
        <span className="wrx-stake-asset-monogram" aria-hidden="true">
          F
        </span>
        <span>FCOD</span>
      </button>
    </div>
  );

  const vaultModal = showVaultModal ? (
    <Dialog
      title="Staking Vaults"
      className="mine-dialog"
      onClose={() => setShowVaultModal(false)}
    >
      <section
        className="wrx-markets-drawer wrx-assets-modal-drawer"
        aria-label="Select staking vault"
      >
        <div className="wrx-assets-modal-search-row">
          <input
            type="search"
            name="stake-vault-filter"
            className="wrx-lb-search wrx-assets-modal-search"
            aria-label="Filter staking vaults"
            placeholder="Filter staking assets…"
            value={vaultQuery}
            onChange={(e) => setVaultQuery(e.target.value)}
          />
          <span className="wrx-assets-live-count">
            {filteredStakeVaults.length} vaults
          </span>
        </div>
        {filteredStakeVaults.length === 0 ? (
          <p className="wrx-muted-line">No matching vaults.</p>
        ) : (
          filteredStakeVaults.map((v) => (
            <button
              key={v.id}
              type="button"
              className={`wrx-market-row${activeAsset === v.id ? " is-active" : ""}`}
              onClick={() => {
                selectAsset(v.id);
                setShowVaultModal(false);
              }}
            >
              <span className="wrx-market-id">
                {v.id === "wensat" ? (
                  <img
                    className="wrx-asset-logo"
                    src="/wen/sat-icon-small.svg"
                    alt=""
                    width={22}
                    height={22}
                  />
                ) : (
                  <span className="wrx-market-monogram">F</span>
                )}
                <span>
                  <b>{v.name}</b>
                  <small>
                    {v.ticker} · {v.subtitle}
                  </small>
                </span>
              </span>
              <span className="wrx-market-price">
                <b>{v.stat}</b>
                <small>{v.sub}</small>
              </span>
            </button>
          ))
        )}
      </section>
    </Dialog>
  ) : null;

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
          statusRail={statusRail}
          mainnetLocked={mainnetLocked}
          busy={busy}
          error={error}
          assetSwitcher={assetSwitcher}
          onDeposit={(amt, atoms) => onFcodDeposit?.(amt, atoms)}
          onRedeem={(amt, atoms) => onFcodRedeem?.(amt, atoms)}
          onAddWallet={onAddWallet}
          onNavigateMine={onNavigateMine}
        />
        {vaultModal}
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
        </div>

        <div className="wrx-stake-topbar-kpis" aria-label="Staking summary">
          <span className="wrx-assets-kpi-item">
            <span>Active</span>
            <b
              title={
                positionKnown
                  ? exactTip(activeBig.toString(), 9, "WENSAT")
                  : undefined
              }
            >
              {positionKnown
                ? `${formatSatHuman(activeBig.toString())} WENSAT`
                : "—"}
            </b>
          </span>
          <span className="wrx-assets-kpi-item">
            <span>Pending</span>
            <b
              title={
                positionKnown
                  ? exactTip(pendingBig.toString(), 9, "WENSAT")
                  : undefined
              }
            >
              {positionKnown
                ? `${formatSatHuman(pendingBig.toString())} WENSAT${maturityLabel}`
                : "—"}
            </b>
          </span>
          <span
            className="wrx-assets-kpi-item"
            title={
              yieldSummary.liveBtcApyPct === null
                ? "Live after LP price activates"
                : undefined
            }
          >
            <span>{t("BTC APY")}</span>
            <b
              className={
                yieldSummary.liveBtcApyPct !== null ? "wrx-lb-pos" : undefined
              }
            >
              {formatApyPct(yieldSummary.liveBtcApyPct)}
            </b>
          </span>
          <span
            className="wrx-assets-kpi-item"
            title={
              yieldSummary.isHistoricalRate
                ? "Historical daily average from lifetime BTC distributed"
                : undefined
            }
          >
            <span>{t("Est. 24h")}</span>
            <b
              className={
                yieldSummary.estUser24hBtc !== null ? "wrx-lb-pos" : undefined
              }
            >
              {yieldSummary.estUser24hBtc !== null
                ? `${fmtBtcFloat(yieldSummary.estUser24hBtc)} BTC`
                : "—"}
            </b>
          </span>
          <span className="wrx-assets-kpi-item" title="Pool share">
            <span>Share</span>
            <b>{currentSharePct}%</b>
          </span>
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
          {hasWallet && onNavigateMine && (
            <button
              type="button"
              className="wrx-primary wrx-asset-mine-cta"
              onClick={onNavigateMine}
            >
              {t("Mine →")}
            </button>
          )}
        </div>
      </div>

      <div className="wrx-stake-mobile-tabs-bar">
        <div
          className="wrx-proto-toggle wrx-stake-mobile-tabs"
          role="group"
          aria-label="Staking views"
        >
          <button
            type="button"
            aria-pressed={mobileTab === "stake"}
            onClick={() => setMobileTab("stake")}
          >
            {t("Stake")}
          </button>
          <button
            type="button"
            aria-pressed={mobileTab === "rewards"}
            onClick={() => setMobileTab("rewards")}
          >
            Rewards
          </button>
          <button
            type="button"
            aria-pressed={mobileTab === "pool"}
            onClick={() => setMobileTab("pool")}
          >
            {t("Pool")}
          </button>
        </div>
      </div>

      {/* 2. 3-Column Independently Scrollable Staking Terminal Deck */}
      <div
        className="wrx-stake-deck mine-stake-deck"
        data-mobile-tab={mobileTab}
      >
        {/* LEFT COLUMN: Position + Pool */}
        <aside
          className="wrx-stake-left mine-stake-left"
          aria-label="Your staking position"
        >
          <article className="wrx-card wrx-asset-left-card">
            <header className="wrx-asset-side-head">
              <h2>{t("Position")}</h2>
              {hasWallet && pendingBig > 0n && (
                <button
                  type="button"
                  className={
                    staking?.canActivate
                      ? "wrx-primary wrx-mini-cta"
                      : "wrx-mini-link"
                  }
                  disabled={disabledBase || !staking?.canActivate}
                  onClick={() => {
                    setPendingOp("activate");
                    onActivate();
                  }}
                >
                  {busy && pendingOp === "activate"
                    ? t("Activating…")
                    : t("Activate")}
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
                      ? t("Ready to activate")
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
                  <dt>{t("Active")}</dt>
                  <dd
                    title={
                      positionKnown
                        ? exactTip(activeBig.toString(), 9, "WENSAT")
                        : undefined
                    }
                  >
                    {positionKnown
                      ? `${formatSatHuman(activeBig.toString())} WENSAT`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>Warmup</dt>
                  <dd
                    title={
                      positionKnown
                        ? exactTip(pendingBig.toString(), 9, "WENSAT")
                        : undefined
                    }
                  >
                    {positionKnown
                      ? `${formatSatHuman(pendingBig.toString())} WENSAT${maturityLabel}`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>Total</dt>
                  <dd
                    title={
                      positionKnown
                        ? exactTip(totalStakedAtoms.toString(), 9, "WENSAT")
                        : undefined
                    }
                  >
                    {positionKnown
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
              <h2>{t("Pool")}</h2>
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
                  <dt>{t("Active")}</dt>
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
                  <dt>{t("Pending")}</dt>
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
                  <dt>{t("Paid")}</dt>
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
                    <dt>{t("Queued")}</dt>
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
                    <dt>{t("Deepened")}</dt>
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
                  Program ↗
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
                Security ↗
              </a>
            </div>
          </article>
        </aside>

        {/* MIDDLE COLUMN: BTC Rewards & Real Inflows Chart + Sticky Inflows | Contracts */}
        <div className="wrx-stake-mid mine-stake-mid">
          <section className="wrx-card wrx-chart-card" aria-label="BTC Rewards">
            <header>
              <h2>{t("BTC Rewards")}</h2>
              {isStreamingBtc ? (
                <span
                  className="wrx-stream-pill"
                  title={exactTip(streamRemainingBtcAtoms.toString(), 8, "BTC")}
                >
                  Streaming {formatBtcHuman(streamRemainingBtcAtoms.toString())}{" "}
                  BTC · {formatDuration(streamRemSec)}
                </span>
              ) : (
                <span
                  className="wrx-chart-sub-meta"
                  title={
                    yieldSummary.isHistoricalRate
                      ? "Historical daily average from lifetime BTC distributed"
                      : undefined
                  }
                >
                  Daily / 1k WENSAT:{" "}
                  {yieldSummary.dailyBtcPer1k !== null
                    ? `${fmtBtcFloat(yieldSummary.dailyBtcPer1k)} BTC${yieldSummary.isHistoricalRate ? " (avg)" : ""}`
                    : "—"}
                </span>
              )}
            </header>

            <div className="wrx-reward-row">
              <div>
                <strong
                  className="wrx-big-num"
                  title={
                    stakingBtcKnown
                      ? exactTip(claimableBtcAtoms.toString(), 8, "BTC")
                      : undefined
                  }
                >
                  {stakingBtcKnown
                    ? formatBtcHuman(claimableBtcAtoms.toString())
                    : "—"}{" "}
                  <small>BTC</small>
                </strong>
              </div>
              {hasWallet && claimMode !== "manual" && canClaimBtc && (
                <span role="status">
                  {claimMode === "confirming"
                    ? "Claim confirming…"
                    : "Auto-claim on"}
                </span>
              )}
              {hasWallet && claimMode === "manual" && (
                <button
                  type="button"
                  className={
                    canClaimBtc
                      ? "wrx-primary wrx-stake-claim-btn"
                      : "wrx-stake-claim-btn"
                  }
                  disabled={disabledBase || !stakingBtcKnown || !canClaimBtc}
                  onClick={() => {
                    setPendingOp("claim_btc");
                    onClaimBtc();
                  }}
                >
                  {busy && pendingOp === "claim_btc"
                    ? t("Claiming…")
                    : t("Claim BTC")}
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
                        ? `${stakedSupplyPct < 10 ? stakedSupplyPct.toFixed(1) : stakedSupplyPct.toFixed(0)}%`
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
                          : ` · ${formatBtcHuman(streamRemainingBtcAtoms.toString())} BTC left`}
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
              <div
                className="wrx-portfolio-econ-strip"
                title={
                  yieldSummary.isHistoricalRate
                    ? "Historical daily average from lifetime BTC distributed"
                    : undefined
                }
              >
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
                {t("Inflows")}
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
                {t("Contracts")}
              </button>
            </div>
          </div>

          <MineAccounting
            portfolio={portfolio}
            walletId={selectedWalletId}
            staking={staking}
          />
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
                        <th>{t("Round")}</th>
                        <th>{t("Pool")}</th>
                        <th>{t("Staker share")}</th>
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
                  {t("No staking inflows recorded yet.")}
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
              <p className="wrx-muted-line">
                {t("Contract addresses unavailable.")}
              </p>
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
              {t("Stake")}
            </button>
            <button
              type="button"
              aria-pressed={mode === "unstake"}
              onClick={() => setMode("unstake")}
            >
              {t("Unstake")}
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
                  {t("+ Add Mining Wallet")}
                </button>
              </div>
            ) : (
              <>
                <div className="wrx-amount-meta" role="status">
                  <span>
                    {portfolio?.walletPublicKey
                      ? portfolio.walletPublicKey.slice(0, 4) +
                        "…" +
                        portfolio.walletPublicKey.slice(-4)
                      : "Mining wallet"}
                  </span>
                  <span>
                    {positionKnown ? cluster : "Waiting for this wallet"}
                  </span>
                </div>
                <div className="wrx-amount-meta">
                  <span>{mode === "stake" ? t("Available") : t("Staked")}</span>
                  <b title={exactTip(sourceAtoms.toString(), 9, "WENSAT")}>
                    {positionKnown &&
                    (mode !== "stake" ||
                      parseExactAtoms(staking?.walletSatAtoms) !== null)
                      ? formatExactSatAtoms(sourceAtoms) + " WENSAT"
                      : "Pending"}
                  </b>
                </div>

                <label className="wrx-amount">
                  {t("Amount")}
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
                      {t("Max wallet")}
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
                      {t("Max staked")}
                    </button>
                  )}
                </div>

                {projection.projectedSharePct !== null && (
                  <div
                    className="wrx-stake-preview-box"
                    title="Projected share of the active staking pool after this transaction"
                  >
                    <div className="wrx-stake-preview-head">
                      <span>{t("Pool share")}</span>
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
                    <dt>{t("Minimum")}</dt>
                    <dd>{formatSatHuman(minStakeAtoms.toString())} WENSAT</dd>
                  </div>
                  {typedEst24hBtc !== null && (
                    <>
                      <div>
                        <dt>{t("Est. 24h")}</dt>
                        <dd className="wrx-lb-pos">
                          {fmtBtcFloat(typedEst24hBtc)} BTC
                        </dd>
                      </div>
                      <div>
                        <dt>{t("Est. 7d")}</dt>
                        <dd className="wrx-lb-pos">
                          {fmtBtcFloat(typedEst24hBtc * 7)} BTC
                        </dd>
                      </div>
                      <div>
                        <dt>{t("Est. 30d")}</dt>
                        <dd className="wrx-lb-pos">
                          {fmtBtcFloat(typedEst24hBtc * 30)} BTC
                        </dd>
                      </div>
                    </>
                  )}
                  {projection.warmupResetActive && (
                    <div>
                      <dt>{t("Warmup")}</dt>
                      <dd className="wrx-lb-neg">24h reset</dd>
                    </div>
                  )}
                </dl>
                {hasWallet && mode === "stake" && onToggleAutoStakeWensat && (
                  <button
                    type="button"
                    className="wrx-dp-toggle-row mine-stake-autostake-row"
                    role="switch"
                    aria-checked={Boolean(autoStakeWensat)}
                    disabled={busy}
                    title="Automatically stake claimed WENSAT >= 1.0; unstake stays manual"
                    onClick={() => onToggleAutoStakeWensat(!autoStakeWensat)}
                  >
                    <span>{t("Auto-stake claimed WENSAT")}</span>
                    <span
                      className={`wrx-dp-switch${autoStakeWensat ? " is-on" : ""}`}
                      aria-hidden="true"
                    />
                  </button>
                )}
                {hasWallet &&
                  mode === "stake" &&
                  portfolio &&
                  claimMode === "manual" &&
                  unclaimedSatAtoms >= minStakeAtoms &&
                  !projection.stakeBlocked &&
                  onClaimAndStake && (
                    <div className="wrx-stake-bridge">
                      <span>
                        <b>{formatSatHuman(unclaimedSatAtoms.toString())}</b>{" "}
                        WENSAT ready to claim
                      </span>
                      <button
                        type="button"
                        className="wrx-mini-link"
                        disabled={disabledBase}
                        onClick={() => {
                          setPendingOp("claim_and_stake");
                          onClaimAndStake();
                        }}
                      >
                        {busy && pendingOp === "claim_and_stake"
                          ? "Staking…"
                          : "Claim & Stake →"}
                      </button>
                    </div>
                  )}
                {mode === "stake" && (walletSatBig ?? 0n) < minStakeAtoms && (
                  <p className="wrx-muted-line">
                    {(walletSatBig ?? 0n) === 0n
                      ? "Mine or acquire at least 1 WENSAT to stake."
                      : "Minimum stake is 1 WENSAT."}
                  </p>
                )}
                {error && (
                  <div className="wrx-err" role="alert">
                    {error}
                  </div>
                )}
                {uncertain && onRecover && (
                  <div className="wrx-muted-row">
                    <button
                      type="button"
                      className="wrx-mini-cta"
                      disabled={busy}
                      onClick={onRecover}
                    >
                      {t("Recover")}
                    </button>
                  </div>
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
                  disabled={
                    disabledBase ||
                    parseExactAtoms(staking?.walletSatAtoms) == null ||
                    !projection.validStakeAmount
                  }
                  onClick={() => {
                    setPendingOp("stake");
                    onStake(
                      submitAmountSat,
                      parsedAtoms !== null ? parsedAtoms.toString() : undefined,
                    );
                  }}
                >
                  {busy && pendingOp === "stake"
                    ? t("Staking…")
                    : projection.stakeBlocked
                      ? paused
                        ? t("Paused")
                        : t("Wind-down")
                      : t("Stake WENSAT")}
                </button>
              ) : (
                <button
                  type="button"
                  className="wrx-primary wrx-desktop-review"
                  disabled={disabledBase || !projection.validUnstakeAmount}
                  onClick={() => {
                    setPendingOp("unstake");
                    onUnstake(
                      submitAmountSat,
                      parsedAtoms !== null ? parsedAtoms.toString() : undefined,
                    );
                  }}
                >
                  {busy && pendingOp === "unstake"
                    ? t("Unstaking…")
                    : t("Unstake")}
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
        {statusRail ?? (
          <span
            className="wt-status-dot-item"
            title={online ? t("Connected") : t("Offline")}
          >
            <Radio
              size={12}
              strokeWidth={2}
              className={`wt-status-icon ${online ? "is-ok" : "is-warn"}`}
              aria-hidden="true"
            />
            {!online ? (
              <span className="wt-status-dot-alert">{t("Offline")}</span>
            ) : null}
          </span>
        )}
        <span
          className="wrx-tel-item"
          title={`Active ${formatSatHuman(poolActiveBig.toString())} · Pending ${formatSatHuman(poolPendingBig.toString())} WENSAT`}
        >
          {t("Pool")} {formatSatHuman(poolTotalStakedBig.toString())} WENSAT
        </span>
        {stakedSupplyPct !== null && (
          <span className="wrx-tel-item wrx-tel-hide-md">
            {t("Staked")} {stakedSupplyPct.toFixed(1)}%
          </span>
        )}
        <span className="wrx-tel-group-right">
          {yieldSummary.liveBtcApyPct !== null && (
            <span className="wrx-tel-item wrx-tel-hide-lg">
              {t("BTC APY")} {formatApyPct(yieldSummary.liveBtcApyPct)}
            </span>
          )}
          <span className="wrx-tel-item wrx-tel-hide-md">
            24h stream {formatBtcHuman(streamRemainingBtcAtoms.toString())} BTC
          </span>
          <span className="wrx-tel-item">
            {t("Share")} {currentSharePct}%
          </span>
          <ShellFooterVersion />
        </span>
      </footer>
      {vaultModal}
    </section>
  );
}
