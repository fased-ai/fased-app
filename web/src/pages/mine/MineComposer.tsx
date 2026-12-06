import { useMemo, useState } from "react";
import { Check, Clock3, Copy, Layers, SlidersHorizontal } from "../../icons";
import { useUI } from "../../ui-preferences";
import type {
  ClaimableRoundItem,
  PortfolioResponse,
  ProtocolStats,
  RoundTelemetry,
  StakingOverviewResponse,
  StrategyPreset,
} from "../../wen-mining";
import {
  MineAllocationCurve,
  MinePresetIcon,
  RANGE_LABELS,
  RANGE_NAMES,
} from "../MineAllocationCurve";
import {
  computeMiningBudget,
  computeQuickSolChips,
  hasConsecutiveSlots,
  parseDecimalToLamports,
} from "./mine-budget";
import {
  exactFloatTip,
  exactTip,
  formatRetailAmount,
  formatSatFloat,
  formatSolChip,
  formatSolFloat,
  formatSolHuman,
  solToLamportsBig,
} from "./mine-format";
import {
  formatBarCountdown,
  resolveRoundPhaseCountdown,
} from "./MineMarketChart";
import { MineClaimsPanel } from "./MineRecordsPanel";

export type ComposerTab = "mine" | "claim" | "swap";

const POOL_GATE_SOL = 5;
const BASE_ROUND_SAT = 1_500_000 / 52_560;

function shortAddr(addr: string): string {
  if (!addr || addr.length <= 10) return addr;
  return `${addr.slice(0, 4)}…${addr.slice(-4)}`;
}

function formatHm(ms: number): string {
  return new Intl.DateTimeFormat(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(ms);
}

function formatDateHm(ms: number): string {
  return new Intl.DateTimeFormat(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(ms);
}

function fmtSwapUsd(v: unknown, digits = 4): string {
  if (typeof v !== "number" || !Number.isFinite(v) || v <= 0) return "—";
  if (v >= 1_000_000) return `$${(v / 1_000_000).toFixed(2)}M`;
  if (v >= 1_000) return `$${(v / 1_000).toFixed(1)}k`;
  return `$${v.toFixed(digits)}`;
}

function ShareNetworkIcon() {
  return (
    <svg
      width="13"
      height="13"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <circle cx="12.2" cy="3.5" r="1.7" />
      <circle cx="3.8" cy="8" r="1.7" />
      <circle cx="12.2" cy="12.5" r="1.7" />
      <path d="M5.3 7.2l5.4-2.9M5.3 8.8l5.4 2.9" />
    </svg>
  );
}

function InfoCircleIcon() {
  return (
    <svg
      width="13"
      height="13"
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

function ExtLinkSmIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      width="13"
      height="13"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M14 4h6v6" />
      <path d="M10 14L20 4" />
      <path d="M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5" />
    </svg>
  );
}

export interface MineComposerProps {
  composerTab: ComposerTab;
  onComposerTabChange: (tab: ComposerTab) => void;
  presets: StrategyPreset[];
  presetId: string;
  weightsBps: number[];
  selectedBucket: number | null;
  highlightRange?: number | null;
  round?: RoundTelemetry;
  stats?: ProtocolStats | null;
  roundsCount: number;
  schedulePatternLabel?: string | null;
  isCustomSchedule?: boolean;
  selectedSlotOffsets?: readonly number[];
  startMode: "now" | "next" | "plus2";
  onStartModeChange: (m: "now" | "next" | "plus2") => void;
  onQuickRounds: (n: number) => void;
  onOpenScheduleGrid: () => void;
  amountStr: string;
  onAmountChange: (v: string) => void;
  walletSolBalance: number;
  selectedWalletId: string;
  onSelectPreset: (p: StrategyPreset) => void;
  onCurveRebalance: (idx: number, bps: number) => void;
  onOpenAllocationModal: (focusBucket?: number) => void;
  onShareCurve: () => void;
  onOpenSaveStrategy: () => void;
  onOpenStrategies?: () => void;
  onOpenCurveInfo?: () => void;
  smartActive?: boolean;
  smartTooltip?: string;
  onApplySmart?: () => void;
  hoveredEdgeStats?: readonly {
    poolSharePct: number;
    hitPct: number;
    edgePct: number;
    expectedRetX?: number;
  }[];
  onOpenRules: () => void;
  onPrimarySubmit: () => void;
  onAddWallet?: () => void;
  hasUnrevealedEntries?: boolean;
  onRevealRound?: () => void;
  onClaimAsset: (
    asset: "sol" | "sat" | "btc",
    item?: ClaimableRoundItem,
  ) => void;
  onClaimAll: () => void;
  onClaimAndStake?: () => void;
  onClaimStakingBtc: () => void;
  onCloseNonce?: (item: ClaimableRoundItem) => void;
  onReclaimLp?: (item: ClaimableRoundItem) => void;
  onCopyAddress: (label: string, addr: string) => void;
  onOpenJupiter: () => void;
  portfolio: PortfolioResponse | null;
  staking: StakingOverviewResponse | null;
  claimBadgeCount: number;
  countdownSec: number;
  cluster: string;
  mainnetLocked: boolean;
  mainnetGateNote?: string;
  mintAddress: string;
  poolAddress?: string;
  lpPriceNative?: number | null;
  lpPriceUsd?: number | null;
  lpTvlUsd?: number | null;
  lpSol?: number;
  lpSat?: number;
  busy: boolean;
  notice: string;
  error: string;
  claimProgress?: { current: number; total: number } | null;
  pulseHitRates?: number[];
  pinnedRoundSlot?: number | null;
  onReturnLive?: () => void;
  onSelectRound?: (slot: number | null) => void;
  onOpenLookup?: () => void;
  onClaimWinRound?: (slot: number) => void;
  activeSessionsCount?: number;
  onOpenMobileActivity?: () => void;
  walletDraining?: boolean;
}

export function MineComposer({
  composerTab,
  onComposerTabChange,
  presets,
  weightsBps,
  selectedBucket,
  highlightRange = null,
  round,
  stats = null,
  roundsCount,
  schedulePatternLabel = null,
  isCustomSchedule = false,
  selectedSlotOffsets,
  startMode,
  onStartModeChange,
  onQuickRounds,
  onOpenScheduleGrid,
  amountStr,
  onAmountChange,
  walletSolBalance,
  selectedWalletId,
  onSelectPreset,
  onCurveRebalance,
  onOpenAllocationModal,
  onShareCurve,
  onOpenSaveStrategy,
  onOpenStrategies,
  onOpenCurveInfo,
  smartActive = false,
  smartTooltip,
  onApplySmart,
  hoveredEdgeStats,
  onOpenRules,
  onPrimarySubmit,
  onAddWallet,
  hasUnrevealedEntries = false,
  onRevealRound,
  onClaimAsset,
  onClaimAll,
  onClaimAndStake,
  onClaimStakingBtc,
  onCloseNonce,
  onReclaimLp,
  onCopyAddress,
  onOpenJupiter: _onOpenJupiter,
  portfolio,
  staking,
  claimBadgeCount,
  countdownSec,
  cluster,
  mainnetLocked,
  mainnetGateNote,
  mintAddress,
  poolAddress = "",
  lpPriceNative = null,
  lpPriceUsd = null,
  lpTvlUsd = null,
  busy,
  error,
  claimProgress = null,
  pulseHitRates: _pulseHitRates = [],
  pinnedRoundSlot = null,
  onReturnLive,
  onSelectRound,
  onOpenLookup,
  onClaimWinRound,
  activeSessionsCount = 0,
  onOpenMobileActivity,
  walletDraining = false,
}: MineComposerProps) {
  const { t } = useUI();
  const [hoveredRange, setHoveredRange] = useState<number | null>(null);
  const [copiedKey, setCopiedKey] = useState("");
  const [swapDir, setSwapDir] = useState<"sol-to-sat" | "sat-to-sol">(
    "sol-to-sat",
  );
  const [swapAmount, setSwapAmount] = useState("1");

  const safeRounds = Math.max(0, roundsCount);
  const effectiveRounds = Math.max(1, safeRounds);
  const hasConsecutive = useMemo(() => {
    if (selectedSlotOffsets && selectedSlotOffsets.length > 1) {
      return hasConsecutiveSlots(selectedSlotOffsets);
    }
    return effectiveRounds > 1 && !schedulePatternLabel?.startsWith("Every ");
  }, [selectedSlotOffsets, effectiveRounds, schedulePatternLabel]);

  const budget = useMemo(
    () =>
      computeMiningBudget({
        depositInput: amountStr,
        weightsBps,
        roundsCount: effectiveRounds,
        consecutive: hasConsecutive,
      }),
    [amountStr, weightsBps, effectiveRounds, hasConsecutive],
  );

  const depositLamports = useMemo(
    () => parseDecimalToLamports(amountStr),
    [amountStr],
  );
  const balanceLamports = solToLamportsBig(walletSolBalance);
  const activeRangeCount = useMemo(
    () => Math.max(1, weightsBps.filter((w) => w > 0).length),
    [weightsBps],
  );
  const feeReserveLamports =
    effectiveRounds === 1 && startMode === "now"
      ? BigInt(activeRangeCount) * 12_000_000n + 5_000_000n
      : 10_000_000n;
  const fundingInsufficient =
    Boolean(selectedWalletId) &&
    depositLamports !== null &&
    depositLamports > 0n &&
    depositLamports + feeReserveLamports > balanceLamports;
  const shortfallLamports = fundingInsufficient
    ? depositLamports! + feeReserveLamports - balanceLamports
    : 0n;

  const allocError = budget.error;
  const quickSolChips = useMemo(
    () => computeQuickSolChips(weightsBps, effectiveRounds, hasConsecutive),
    [weightsBps, effectiveRounds, hasConsecutive],
  );

  // Dynamic preset matching (first 5 built-in presets vs Custom)
  const standardPresets = useMemo(
    () => presets.filter((p) => p.id !== "custom").slice(0, 5),
    [presets],
  );
  const matchedPresetId = useMemo(() => {
    const found = standardPresets.find(
      (p) =>
        p.bucketsBps.length === 5 &&
        p.bucketsBps.every((w, i) => w === weightsBps[i]),
    );
    return found ? found.id : "custom";
  }, [standardPresets, weightsBps]);

  const moveBps = round?.moveBps ?? 0;
  const innerBps = round?.liveRaceInnerBps || round?.innerBps || 5;
  const outerBps = round?.liveRaceOuterBps || round?.outerBps || 20;
  const hasLiveMove =
    typeof round?.openPriceUsd === "number" && round.openPriceUsd > 0;
  const liveRange =
    moveBps < -outerBps
      ? 0
      : moveBps < -innerBps
        ? 1
        : moveBps < innerBps
          ? 2
          : moveBps < outerBps
            ? 3
            : 4;

  const focusedRange = hoveredRange ?? highlightRange;

  // Cutoff-aware schedule timestamps (60s commit cutoff before round end)
  const roundPeriodMs = (stats?.roundIntervalSec ?? 600) * 1000;
  const nowMs = Date.now();
  const {
    phase: phaseUpper,
    label: phaseLabel,
    phaseSec: phaseCountdownSec,
  } = resolveRoundPhaseCountdown(round?.phase, countdownSec);
  const pastCommitCutoff = phaseUpper !== "COMMIT";
  const isSessionSchedule = effectiveRounds > 1 || isCustomSchedule;
  const rolledSessionCutoff =
    isSessionSchedule && phaseUpper === "COMMIT" && phaseCountdownSec <= 30;
  const effectivePastCutoff = pastCommitCutoff || rolledSessionCutoff;
  const isOffline = round?.source === "stopped" || stats?.source === "stopped";
  const isLiveRound = Boolean(
    round &&
    round.source !== "simulation" &&
    round.source !== "fixture" &&
    round.source !== "gated" &&
    round.source !== "stopped",
  );
  const baseFloorMs = Math.floor(nowMs / roundPeriodMs) * roundPeriodMs;
  const effectiveNowFloorMs = effectivePastCutoff
    ? baseFloorMs + roundPeriodMs
    : baseFloorMs;
  const startOffset = startMode === "now" ? 0 : startMode === "next" ? 1 : 2;
  // Exact 10-minute BTC race observation window (start -> end):
  // Entry closes at T-60s (with 30s lead roll for sessions); observation always runs [T, T+10m].
  const liveEndsAtMs =
    round?.endsAt && round.endsAt > 0
      ? round.endsAt * 1000
      : effectiveNowFloorMs + roundPeriodMs;
  const baseRaceStartMs = effectivePastCutoff
    ? liveEndsAtMs + roundPeriodMs
    : liveEndsAtMs;
  const schedStartMs = baseRaceStartMs + startOffset * roundPeriodMs;
  const lastSlotOffset =
    selectedSlotOffsets && selectedSlotOffsets.length > 0
      ? Math.max(...selectedSlotOffsets)
      : Math.max(0, effectiveRounds - 1);
  // End of observation window for the last scheduled round (+1 full 10m race window, including 1r!)
  const schedEndMs = schedStartMs + (lastSlotOffset + 1) * roundPeriodMs;
  const sameDaySpan =
    new Date(schedStartMs).toDateString() ===
    new Date(schedEndMs).toDateString();

  const liveEntrySlot =
    round?.roundSlot && round.roundSlot > 0
      ? effectivePastCutoff
        ? round.roundSlot + 1
        : round.roundSlot
      : 0;
  const targetFirstSlot = liveEntrySlot > 0 ? liveEntrySlot + startOffset : 0;
  const targetLastSlot =
    targetFirstSlot > 0 ? targetFirstSlot + lastSlotOffset : 0;
  const useRevealSlot =
    startMode === "now" && phaseUpper === "REVEAL" && Boolean(round?.roundSlot);
  const isRolledNext = Boolean(
    targetFirstSlot > 0 &&
    round?.roundSlot &&
    !useRevealSlot &&
    targetFirstSlot !== round.roundSlot,
  );
  const showFutureStart = startMode !== "now" || isRolledNext;
  const rollingNow = isLiveRound && phaseCountdownSec <= 0;

  // Live 5 SOL issuance gate & WENSAT/round estimate
  const poolSol = round?.totalPoolSol ?? 0;
  const boostMult =
    stats &&
    stats.phase === 0 &&
    stats.source !== "stopped" &&
    stats.source !== "gated" &&
    stats.boostMultiplier > 1 &&
    stats.boostAwardedSat < stats.boostBudgetSat
      ? stats.boostMultiplier
      : 1;
  const capitalGateSol =
    Number((stats as { capitalGateSol?: number } | null)?.capitalGateSol) > 0
      ? Number((stats as { capitalGateSol?: number }).capitalGateSol)
      : POOL_GATE_SOL;
  const fullRoundSat = BASE_ROUND_SAT * boostMult;
  const estRoundSat =
    poolSol > 0
      ? fullRoundSat * Math.min(1, poolSol / capitalGateSol)
      : fullRoundSat;
  const estSatText =
    estRoundSat > 0 ? formatSatFloat(estRoundSat, { compact: true }) : null;
  const poolTitle = `Pool ${formatSolFloat(poolSol, { compact: true })} SOL${
    (round?.minerCount ?? 0) > 0 ? ` · ${round!.minerCount}m` : ""
  }${estSatText ? ` · ~${estSatText} WENSAT` : ""}`;

  const isMainnet = cluster === "mainnet-beta";
  const isBootstrap =
    stats?.phase === 0 &&
    stats.source !== "stopped" &&
    stats.source !== "gated";
  const isDraining = stats?.phase === 2 || round?.phase === "draining";
  const isWindDown = stats?.phase === 3;
  const isPaused = Boolean(stats?.paused);
  const isSolIn = swapDir === "sol-to-sat";
  const jupiterUrl = mintAddress
    ? `https://jup.ag/swap/${isSolIn ? `SOL-${encodeURIComponent(mintAddress)}` : `${encodeURIComponent(mintAddress)}-SOL`}`
    : "https://jup.ag/";
  const parsedSwapIn = Number(swapAmount);
  const validSwapIn =
    Number.isFinite(parsedSwapIn) && parsedSwapIn > 0 ? parsedSwapIn : 0;
  const priceSolPerSat =
    typeof lpPriceNative === "number" &&
    Number.isFinite(lpPriceNative) &&
    lpPriceNative > 0
      ? lpPriceNative
      : null;
  const estSwapOut =
    validSwapIn > 0 && priceSolPerSat !== null
      ? isSolIn
        ? validSwapIn / priceSolPerSat
        : validSwapIn * priceSolPerSat
      : null;
  const solscanCluster = isMainnet ? "" : "?cluster=devnet";
  const raydiumUrl = mintAddress
    ? isSolIn
      ? `https://raydium.io/swap/?inputMint=sol&outputMint=${encodeURIComponent(mintAddress)}`
      : `https://raydium.io/swap/?inputMint=${encodeURIComponent(mintAddress)}&outputMint=sol`
    : "https://raydium.io/swap/";

  const triggerCopy = (key: string, label: string, addr: string) => {
    onCopyAddress(label, addr);
    setCopiedKey(key);
    window.setTimeout(() => setCopiedKey((c) => (c === key ? "" : c)), 1400);
  };

  // Complete primary CTA state machine
  const inUnrevealedReveal = phaseUpper === "REVEAL" && hasUnrevealedEntries;
  const needsWallet = !selectedWalletId && (isLiveRound || safeRounds <= 1);
  const drainingBlocked =
    Boolean(walletDraining) && !inUnrevealedReveal && !needsWallet;
  const roundNotOpenedYet =
    isLiveRound &&
    safeRounds <= 1 &&
    round?.roundAvailable === false &&
    !round?.canOpenRound &&
    !inUnrevealedReveal;
  const publicOpenWaitSec = round?.publicOpenInSec ?? 0;
  const entryClosedForSingle =
    isLiveRound && safeRounds <= 1 && pastCommitCutoff && !inUnrevealedReveal;
  const ctaDisabled =
    busy ||
    isOffline ||
    isPaused ||
    mainnetLocked ||
    drainingBlocked ||
    entryClosedForSingle ||
    roundNotOpenedYet ||
    (!needsWallet &&
      !inUnrevealedReveal &&
      (safeRounds === 0 ||
        !budget.valid ||
        fundingInsufficient ||
        !depositLamports ||
        depositLamports <= 0n));

  const ctaLabel = busy
    ? "Confirming…"
    : isOffline
      ? "Mining offline"
      : isPaused
        ? t("Protocol paused")
        : mainnetLocked
          ? "Mainnet Gated"
          : needsWallet
            ? "+ Add Mining Wallet"
            : inUnrevealedReveal
              ? "Review reveal →"
              : drainingBlocked
                ? "Wallet Draining"
                : entryClosedForSingle
                  ? phaseUpper === "REVEAL"
                    ? "Entry closed · Reveal"
                    : "Entry closed · Observe"
                  : roundNotOpenedYet
                    ? publicOpenWaitSec > 0
                      ? `Opens in ${publicOpenWaitSec}s`
                      : "Round not opened"
                    : fundingInsufficient
                      ? t("Insufficient SOL")
                      : safeRounds > 1
                        ? `${t("Mine")} · ${safeRounds}r · ${depositLamports ? formatSolHuman(depositLamports.toString()) : amountStr || "0"} SOL →`
                        : `${t("Mine")} · ${depositLamports ? formatSolHuman(depositLamports.toString()) : amountStr || "0"} SOL →`;

  const handlePrimaryClick = () => {
    if (needsWallet && onAddWallet) {
      onAddWallet();
      return;
    }
    if (inUnrevealedReveal && onRevealRound) {
      onRevealRound();
      return;
    }
    onPrimarySubmit();
  };

  const solBalStr =
    typeof portfolio?.solBalanceSol === "number"
      ? formatSolFloat(portfolio.solBalanceSol)
      : "—";
  const satBalStr =
    typeof portfolio?.satBalance === "number"
      ? formatSatFloat(portfolio.satBalance, { compact: true })
      : "—";

  return (
    <aside
      className="wt-wpanel mine-composer wrx-card wrx-composer"
      aria-label="Mining composer"
    >
      <h2 className="sr-only">Mining composer</h2>
      <div
        className="wt-tabs-underline mine-composer-tabs wrx-composer-tabs"
        role="tablist"
        aria-label="Composer mode"
      >
        <button
          type="button"
          role="tab"
          aria-selected={composerTab === "mine"}
          aria-pressed={composerTab === "mine"}
          onClick={() => onComposerTabChange("mine")}
        >
          {t("Mine")}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={composerTab === "claim"}
          aria-pressed={composerTab === "claim"}
          onClick={() => onComposerTabChange("claim")}
        >
          <span>{t("Claim")}</span>
          {claimBadgeCount > 0 && (
            <em className="mine-tab-badge is-alert">{claimBadgeCount}</em>
          )}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={composerTab === "swap"}
          aria-pressed={composerTab === "swap"}
          onClick={() => onComposerTabChange("swap")}
        >
          {t("Swap")}
        </button>
      </div>

      {composerTab === "mine" && (
        <>
          <div className="mine-composer-body">
            {activeSessionsCount > 0 && onOpenMobileActivity && (
              <button
                type="button"
                className="wrx-mobile-session-banner"
                onClick={onOpenMobileActivity}
              >
                <span className="wrx-msb-left">
                  <i className="wrx-msb-dot" aria-hidden="true" />
                  <b>{activeSessionsCount} Active</b>
                  {round?.roundSlot ? (
                    <span className="wrx-msb-slot">#{round.roundSlot}</span>
                  ) : null}
                </span>
                <span className="wrx-msb-cta">Activity →</span>
              </button>
            )}
            {/* 1. Compact 6-preset icon bar: 5 built-ins + Custom (opens Allocation modal without wiping!) */}
            <div
              className="mine-presets-grid wrx-shapes"
              role="group"
              aria-label="Strategy presets"
            >
              {standardPresets.map((p) => {
                const displayName =
                  p.id === "trend-up" || /^trend\s+up$/i.test(p.name)
                    ? t("Trend ↑")
                    : p.id === "trend-down" || /^trend\s+down$/i.test(p.name)
                      ? t("Trend ↓")
                      : t(p.name);
                return (
                  <button
                    key={p.id}
                    type="button"
                    className="mine-preset-btn"
                    data-preset={p.id}
                    aria-label={displayName}
                    title={displayName}
                    aria-pressed={matchedPresetId === p.id}
                    onClick={() => onSelectPreset(p)}
                  >
                    <MinePresetIcon weights={p.bucketsBps} />
                  </button>
                );
              })}
              <button
                type="button"
                className="mine-preset-btn"
                data-preset="custom"
                aria-label={t("Custom allocation")}
                title={t("Custom")}
                aria-pressed={matchedPresetId === "custom"}
                onClick={() => onOpenAllocationModal()}
              >
                <MinePresetIcon weights={weightsBps} />
              </button>
            </div>

            {/* 2. Single 28px utility bar: Smart / live hover edge LEFT, Sliders + Share + Saved + Info RIGHT */}
            <div className="wrx-allocation-title mine-sec-head mine-alloc-head">
              <div className="wrx-alloc-lead">
                {hoveredRange !== null && hoveredEdgeStats?.[hoveredRange] ? (
                  <span
                    className="wrx-alloc-edge-tip"
                    title={`${RANGE_LABELS[hoveredRange]} ${RANGE_NAMES[hoveredRange]} · Pool ~${hoveredEdgeStats[hoveredRange].poolSharePct.toFixed(0)}% vs Hit ${hoveredEdgeStats[hoveredRange].hitPct.toFixed(0)}%${hoveredEdgeStats[hoveredRange].expectedRetX ? ` · ~${(hoveredEdgeStats[hoveredRange].expectedRetX! * 100).toFixed(1)}% ret` : ""}`}
                  >
                    <b>{RANGE_LABELS[hoveredRange]}</b>
                    <span>
                      ~{Math.round(hoveredEdgeStats[hoveredRange].poolSharePct)}
                      % pool
                    </span>
                    <em
                      className={
                        hoveredEdgeStats[hoveredRange].edgePct >= 0
                          ? "is-pos"
                          : "is-neg"
                      }
                    >
                      {hoveredEdgeStats[hoveredRange].edgePct >= 0 ? "+" : ""}
                      {Math.round(hoveredEdgeStats[hoveredRange].edgePct)}% edge
                    </em>
                  </span>
                ) : onApplySmart ? (
                  <button
                    type="button"
                    className="wrx-smart-chip"
                    aria-pressed={smartActive}
                    title={
                      smartTooltip ||
                      "Load Top 10 ROI Smart Money A–E skew (Shift+S)"
                    }
                    onClick={onApplySmart}
                  >
                    {t("Smart")}
                  </button>
                ) : null}
              </div>
              <div className="wrx-strategy-tools">
                <button
                  type="button"
                  className="mine-inline-icon"
                  title={t("Fine-tune allocation")}
                  aria-label={t("Edit allocation")}
                  onClick={() => onOpenAllocationModal()}
                >
                  <SlidersHorizontal size={14} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  className="mine-inline-icon"
                  title="Copy share curve link"
                  aria-label="Share curve link"
                  onClick={onShareCurve}
                >
                  <ShareNetworkIcon />
                </button>
                <button
                  type="button"
                  className="mine-inline-icon"
                  title={t("Saved strategies")}
                  aria-label={t("Saved strategies")}
                  onClick={() => {
                    if (onOpenStrategies) onOpenStrategies();
                    else onOpenSaveStrategy();
                  }}
                >
                  <Layers size={13} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  className="mine-inline-icon"
                  title={t("About curve strategies")}
                  aria-label={t("About curve strategies")}
                  onClick={() => {
                    if (onOpenCurveInfo) onOpenCurveInfo();
                    else onOpenRules();
                  }}
                >
                  <InfoCircleIcon />
                </button>
              </div>
            </div>

            <MineAllocationCurve
              weightsBps={weightsBps}
              innerBps={innerBps}
              outerBps={outerBps}
              hideLabels
              activeRange={hasLiveMove ? liveRange : null}
              focusedRange={focusedRange}
              onRebalance={onCurveRebalance}
              onHoverRange={setHoveredRange}
            />

            {/* 4. 5-bucket strip with range-colored live dot, decimal %, exact SOL tooltip */}
            <div
              className="mine-bucket-strip wrx-allocation-cards"
              role="group"
              aria-label="Range buckets"
            >
              {RANGE_LABELS.map((code, i) => {
                const pctVal = (weightsBps[i] ?? 0) / 100;
                const pctText = `${Number(pctVal.toFixed(2))}%`;
                const bucketLamports = budget.allocationsLamports
                  ? budget.allocationsLamports[i]
                  : null;
                const bucketSolShort =
                  bucketLamports !== null
                    ? (Number(bucketLamports) / 1e9)
                        .toFixed(3)
                        .replace(/\.?0+$/, "") || "0"
                    : "—";
                const bucketSolTip =
                  bucketLamports !== null
                    ? exactTip(bucketLamports.toString(), 9, "SOL")
                    : "Unavailable";
                const isFocused = focusedRange === i;
                const isLive = hasLiveMove && liveRange === i;
                return (
                  <button
                    key={code}
                    type="button"
                    className={`mine-bucket-cell range-${i}${selectedBucket === i ? " is-selected" : ""}${isLive ? " is-live-range" : ""}${isFocused ? " is-focused-range" : ""}`}
                    onMouseEnter={() => setHoveredRange(i)}
                    onMouseLeave={() => setHoveredRange(null)}
                    onFocus={() => setHoveredRange(i)}
                    onBlur={() => setHoveredRange(null)}
                    onClick={() => onOpenAllocationModal(i)}
                    aria-label={`${code} ${RANGE_NAMES[i]} ${pctText}`}
                  >
                    <span className="mine-bucket-code">
                      {code}
                      {isLive && (
                        <i className="mine-bar-live-dot" aria-hidden="true" />
                      )}
                    </span>
                    <strong className="mine-bucket-pct">{pctText}</strong>
                    <small className="mine-bucket-sol" title={bucketSolTip}>
                      <span>{bucketSolShort}</span>
                    </small>
                  </button>
                );
              })}
            </div>

            {allocError && (
              <p
                id="retail-allocation-error"
                className="mine-error"
                role="alert"
              >
                {allocError}
              </p>
            )}

            {/* 5. Schedule section (Rounds + Start + pattern tag + cutoff-aware time) */}
            <section
              className="wrx-round-schedule"
              aria-label={t("Round schedule")}
            >
              <div className="mine-rounds-row">
                <div
                  className="mine-rounds-chips"
                  role="group"
                  aria-label="Round count"
                >
                  {[1, 2, 6, 12].map((n) => (
                    <button
                      key={n}
                      type="button"
                      className="mine-chip"
                      aria-pressed={!isCustomSchedule && safeRounds === n}
                      onClick={() => onQuickRounds(n)}
                    >
                      {n}r
                    </button>
                  ))}
                  <button
                    type="button"
                    className="mine-chip mine-edit-sched-chip"
                    aria-pressed={isCustomSchedule}
                    title={t("Schedule")}
                    onClick={onOpenScheduleGrid}
                  >
                    <Clock3 size={11} aria-hidden="true" />
                    <span>
                      {isCustomSchedule
                        ? `${t("Edit")} · ${safeRounds}r`
                        : t("Edit")}
                    </span>
                  </button>
                </div>
              </div>

              <div
                className="mine-start-row"
                role="group"
                aria-label="Target start round"
              >
                <div
                  className="mine-start-left"
                  title="Choose which upcoming 10-minute round to start entering"
                >
                  {(
                    [
                      [
                        "now",
                        liveEntrySlot > 0 ? `#${liveEntrySlot}` : t("Now"),
                      ],
                      [
                        "next",
                        liveEntrySlot > 0 ? `#${liveEntrySlot + 1}` : t("Next"),
                      ],
                      [
                        "plus2",
                        liveEntrySlot > 0 ? `#${liveEntrySlot + 2}` : "+2",
                      ],
                    ] as const
                  ).map(([k, lbl]) => (
                    <button
                      key={k}
                      type="button"
                      className="mine-chip"
                      aria-pressed={startMode === k}
                      title={`Start entering at ${lbl}`}
                      onClick={() => onStartModeChange(k)}
                    >
                      {lbl}
                    </button>
                  ))}
                  {schedulePatternLabel && (
                    <em className="wrx-schedule-pattern-tag">
                      {schedulePatternLabel}
                    </em>
                  )}
                </div>
                <time
                  className="mine-start-clock"
                  dateTime={new Date(schedStartMs).toISOString()}
                  title="Exact 10m BTC/USD price observation window"
                >
                  {sameDaySpan
                    ? `${formatHm(schedStartMs)} → ${formatHm(schedEndMs)}`
                    : `${formatDateHm(schedStartMs)} → ${formatDateHm(schedEndMs)}`}
                </time>
              </div>

              {safeRounds === 0 && (
                <p className="mine-error" role="alert">
                  Select at least one round.
                </p>
              )}
            </section>

            {/* 6. Deposit input, quick chips, rolling budget & 2.005x skip-risk */}
            <div className="mine-deposit-sec">
              {((effectiveRounds > 1 && budget.perRoundLamports > 0n) ||
                balanceLamports > 0n) && (
                <div
                  className="mine-deposit-head"
                  title="Total SOL deposit for this round or multi-round session"
                >
                  <span className="wrx-deposit-split-wrap">
                    {effectiveRounds > 1 && budget.perRoundLamports > 0n ? (
                      <em className="wrx-deposit-split">
                        {effectiveRounds}r ×{" "}
                        {formatSolHuman(budget.perRoundLamports.toString())} SOL
                      </em>
                    ) : null}
                  </span>
                  {balanceLamports > 0n && (
                    <button
                      type="button"
                      className="mine-bal-btn"
                      disabled={balanceLamports <= feeReserveLamports}
                      title={exactTip(balanceLamports.toString(), 9, "SOL")}
                      onClick={() => {
                        if (balanceLamports > feeReserveLamports) {
                          onAmountChange(
                            formatSolChip(balanceLamports - feeReserveLamports),
                          );
                        }
                      }}
                    >
                      Bal {formatSolHuman(balanceLamports.toString())} SOL
                    </button>
                  )}
                </div>
              )}

              <div className="mine-amount-box">
                <input
                  id="mine-amount-input"
                  name="depositSol"
                  className="mine-amount-input"
                  inputMode="decimal"
                  aria-label="Deposit amount in SOL"
                  aria-invalid={Boolean(allocError || fundingInsufficient)}
                  aria-describedby={
                    allocError ? "retail-allocation-error" : undefined
                  }
                  value={amountStr}
                  onChange={(e) => onAmountChange(e.target.value)}
                />
                <span className="mine-amount-unit">
                  <img
                    src="/wen/sol-icon.svg"
                    alt=""
                    width={16}
                    height={16}
                    aria-hidden="true"
                  />
                  <span>SOL</span>
                </span>
              </div>

              <div
                className="mine-quick-grid"
                role="group"
                aria-label="Quick deposit amounts"
              >
                {quickSolChips.map((chip) => (
                  <button
                    key={chip}
                    type="button"
                    className="mine-chip"
                    aria-pressed={amountStr === chip}
                    onClick={() => onAmountChange(chip)}
                  >
                    {chip}
                  </button>
                ))}
                {balanceLamports > 30_000_000n &&
                  ([25, 50] as const).map((pct) => {
                    const spendable = balanceLamports - 20_000_000n;
                    const sol = (Number((spendable * BigInt(pct)) / 100n) / 1e9)
                      .toFixed(3)
                      .replace(/\.?0+$/, "");
                    return (
                      <button
                        key={pct}
                        type="button"
                        className="mine-chip"
                        aria-pressed={amountStr === sol}
                        onClick={() => onAmountChange(sol)}
                      >
                        {pct}%
                      </button>
                    );
                  })}
              </div>

              {effectiveRounds > 1 &&
                (budget.splitFloored || budget.consecutiveShortfall) && (
                  <div
                    className="wrx-budget-summary"
                    aria-label="Session budget summary"
                  >
                    {budget.splitFloored && (
                      <div className="wrx-budget-summary-row">
                        <span>
                          Rolling budget · ~
                          {formatSolHuman(
                            budget.totalTurnoverLamports.toString(),
                          )}{" "}
                          SOL total across {effectiveRounds}r
                        </span>
                      </div>
                    )}
                    {budget.consecutiveShortfall && (
                      <div className="mine-skip-warn" role="status">
                        <span>
                          Min{" "}
                          {formatSolChip(budget.consecutiveMinDepositLamports)}{" "}
                          SOL to avoid skipping consecutive rounds
                        </span>
                        <div className="mine-skip-warn-actions">
                          <button
                            type="button"
                            className="mine-skip-fix-btn"
                            onClick={() =>
                              onAmountChange(
                                formatSolChip(
                                  budget.consecutiveMinDepositLamports,
                                ),
                              )
                            }
                          >
                            {formatSolChip(
                              budget.consecutiveMinDepositLamports,
                            )}{" "}
                            SOL
                          </button>
                          {budget.fullUpfrontDepositLamports >
                            budget.consecutiveMinDepositLamports && (
                            <button
                              type="button"
                              className="mine-skip-fix-btn"
                              onClick={() =>
                                onAmountChange(
                                  formatSolChip(
                                    budget.fullUpfrontDepositLamports,
                                  ),
                                )
                              }
                            >
                              Full{" "}
                              {formatSolChip(budget.fullUpfrontDepositLamports)}{" "}
                              SOL ({effectiveRounds}r)
                            </button>
                          )}
                        </div>
                      </div>
                    )}
                  </div>
                )}

              {fundingInsufficient && (
                <p className="mine-error" role="alert">
                  Need +{formatSolHuman(shortfallLamports.toString())} SOL more
                  (leave ~0.01 SOL for fees){" "}
                  <a
                    className="wrx-inline-swap-link"
                    href="https://jup.ag/swap/USDC-SOL"
                    target="_blank"
                    rel="noreferrer"
                  >
                    Swap USDC → SOL ↗
                  </a>
                </p>
              )}

              {mainnetLocked && (
                <div className="mine-gate-note" role="status">
                  {mainnetGateNote || t("Mainnet mining is not enabled yet.")}
                </div>
              )}
            </div>

            {error && (
              <p className="mine-error mine-desktop-only-err" role="alert">
                {error}
              </p>
            )}
          </div>

          {/* 7. Sticky Composer Footer — crisp single-line Round #slot + Cutoff/Reveal timer + CTA (1:1 WEN) */}
          <div className="mine-composer-foot wrx-composer-foot">
            <div className="wrx-round-status-wrap">
              <div className="mine-foot-meta wrx-round-status" role="timer">
                <span className="mine-foot-round-label" title={poolTitle}>
                  {isOffline
                    ? "Mining offline"
                    : startMode === "now" &&
                        phaseUpper === "REVEAL" &&
                        round?.roundSlot
                      ? `${t("Round")} #${round.roundSlot}`
                      : targetFirstSlot > 0
                        ? effectiveRounds > 1 &&
                          targetLastSlot > targetFirstSlot
                          ? `${t("Rounds")} #${targetFirstSlot}–#${targetLastSlot}`
                          : `${t("Round")} #${targetFirstSlot}`
                        : effectiveRounds > 1
                          ? `${effectiveRounds} rounds`
                          : t("Next round")}
                </span>
                <b
                  title={
                    !isOffline && !showFutureStart && phaseUpper === "COMMIT"
                      ? "Entry cutoff closes 60s before the 10-minute BTC race opens. The chart header shows the live observing race countdown."
                      : undefined
                  }
                >
                  {isOffline
                    ? t("Paused")
                    : showFutureStart
                      ? `${t("Start")} · ${formatHm(schedStartMs)}`
                      : rollingNow
                        ? t("Rolling…")
                        : `${phaseUpper === "COMMIT" ? t("Cutoff") : phaseLabel} · ${formatBarCountdown(phaseCountdownSec)}`}
                </b>
              </div>
            </div>
            <button
              type="button"
              className="wrx-primary mine-cta-btn"
              disabled={ctaDisabled}
              onClick={handlePrimaryClick}
            >
              {ctaLabel}
            </button>
          </div>
        </>
      )}

      {composerTab === "claim" && (
        <div className="mine-composer-body mine-composer-sub">
          {pinnedRoundSlot !== null &&
            pinnedRoundSlot !== (round?.roundSlot ?? 0) &&
            onReturnLive && (
              <div className="wrx-claim-pin-bar">
                <span>
                  {t("Round")} #{pinnedRoundSlot}
                </span>
                <button
                  type="button"
                  className="mine-link-btn"
                  onClick={onReturnLive}
                >
                  {t("Live round →")}
                </button>
              </div>
            )}
          <MineClaimsPanel
            portfolio={portfolio}
            staking={staking}
            stats={stats}
            round={round}
            currentSlot={round?.roundSlot ?? 0}
            focusedSlot={pinnedRoundSlot}
            selectedWalletId={selectedWalletId}
            busy={busy}
            compact={true}
            hideTitle={true}
            claimProgress={claimProgress}
            onClaimAsset={onClaimAsset}
            onClaimAll={onClaimAll}
            onClaimAndStake={onClaimAndStake}
            onClaimStakingBtc={onClaimStakingBtc}
            onCloseNonce={onCloseNonce}
            onReclaimLp={onReclaimLp}
            onSelectRound={onSelectRound}
            onOpenLookup={onOpenLookup}
            onClaimWinRound={onClaimWinRound}
            onAddWallet={onAddWallet}
          />
        </div>
      )}

      {composerTab === "swap" && (
        <div className="mine-composer-body mine-composer-sub">
          <section className="wrx-swap-panel" aria-label="Swap WENSAT">
            <div className="wrx-swap-balances">
              <div>
                <span>SOL</span>
                <b
                  title={
                    portfolio
                      ? exactFloatTip(portfolio.solBalanceSol, 9, "SOL")
                      : undefined
                  }
                >
                  {solBalStr}
                </b>
              </div>
              <div>
                <span>WENSAT</span>
                <b
                  title={
                    portfolio
                      ? exactFloatTip(portfolio.satBalance, 9, "WENSAT")
                      : undefined
                  }
                >
                  {satBalStr}
                </b>
              </div>
              <div className="wrx-swap-balances-market">
                <span>Price</span>
                <b>{fmtSwapUsd(lpPriceUsd, 4)}</b>
              </div>
              <div className="wrx-swap-balances-market">
                <span>Pool TVL</span>
                <b>{fmtSwapUsd(lpTvlUsd, 0)}</b>
              </div>
            </div>

            <div className="wrx-swap-quote-box">
              <div className="wrx-swap-quote-row">
                <label className="wrx-swap-quote-in">
                  <span>{isSolIn ? "SOL" : "WENSAT"}</span>
                  <input
                    type="text"
                    inputMode="decimal"
                    name="swapAmount"
                    aria-label={
                      isSolIn ? "SOL input amount" : "WENSAT input amount"
                    }
                    value={swapAmount}
                    onChange={(e) => {
                      const cleaned = e.target.value.replace(/[^0-9.]/g, "");
                      const dotIdx = cleaned.indexOf(".");
                      const normalized =
                        dotIdx >= 0
                          ? `${cleaned.slice(0, dotIdx + 1)}${cleaned.slice(dotIdx + 1).replace(/\./g, "")}`
                          : cleaned;
                      setSwapAmount(normalized.slice(0, 14));
                    }}
                  />
                </label>
                <button
                  type="button"
                  className="wrx-icon wrx-swap-flip-btn"
                  aria-label="Flip swap direction"
                  title="Flip SOL ↔ WENSAT"
                  onClick={() =>
                    setSwapDir((d) =>
                      d === "sol-to-sat" ? "sat-to-sol" : "sol-to-sat",
                    )
                  }
                >
                  ⇄
                </button>
                <div
                  className="wrx-swap-quote-out"
                  title="Indicative pool quote"
                >
                  <span>{isSolIn ? "WENSAT" : "SOL"}</span>
                  <b>
                    {estSwapOut !== null
                      ? `~${estSwapOut >= 100 ? estSwapOut.toFixed(1) : estSwapOut >= 1 ? estSwapOut.toFixed(3) : estSwapOut.toFixed(5)}`
                      : "—"}
                  </b>
                </div>
              </div>
            </div>

            {(mintAddress || poolAddress) && (
              <dl className="mine-swap-proof wrx-swap-proof">
                {mintAddress && (
                  <div>
                    <dt>WENSAT Mint</dt>
                    <dd className="mine-lp-row">
                      <code title={mintAddress}>{shortAddr(mintAddress)}</code>
                      <button
                        type="button"
                        className="wrx-swap-ico"
                        aria-label="Copy WENSAT mint"
                        title="Copy WENSAT mint"
                        onClick={() =>
                          triggerCopy("mint", "WENSAT mint", mintAddress)
                        }
                      >
                        {copiedKey === "mint" ? (
                          <Check size={12} aria-hidden="true" />
                        ) : (
                          <Copy size={12} aria-hidden="true" />
                        )}
                      </button>
                      <a
                        className="wrx-swap-ico"
                        href={`https://solscan.io/token/${encodeURIComponent(mintAddress)}${solscanCluster}`}
                        target="_blank"
                        rel="noreferrer"
                        aria-label="Solscan"
                        title="Solscan"
                      >
                        <ExtLinkSmIcon />
                      </a>
                    </dd>
                  </div>
                )}
                {poolAddress && (
                  <div>
                    <dt>LP</dt>
                    <dd className="mine-lp-row">
                      <code title={poolAddress}>{shortAddr(poolAddress)}</code>
                      <button
                        type="button"
                        className="wrx-swap-ico"
                        aria-label="Copy pool address"
                        title="Copy pool address"
                        onClick={() =>
                          triggerCopy("pool", "Pool address", poolAddress)
                        }
                      >
                        {copiedKey === "pool" ? (
                          <Check size={12} aria-hidden="true" />
                        ) : (
                          <Copy size={12} aria-hidden="true" />
                        )}
                      </button>
                      <a
                        className="wrx-swap-ico"
                        href={`https://solscan.io/account/${encodeURIComponent(poolAddress)}${solscanCluster}`}
                        target="_blank"
                        rel="noreferrer"
                        aria-label="Solscan"
                        title="Solscan"
                      >
                        <ExtLinkSmIcon />
                      </a>
                    </dd>
                  </div>
                )}
              </dl>
            )}

            {isBootstrap ? (
              <p className="wrx-muted-line">
                WENSAT trading opens automatically when bootstrap reaches{" "}
                {formatSolFloat(stats?.lpSolMin ?? 100)} SOL &amp;{" "}
                {formatSatFloat(stats?.lpSatMin ?? 200000, { compact: true })}{" "}
                WENSAT.
              </p>
            ) : isWindDown ? (
              <p className="wrx-muted-line">
                Protocol is in Wind down mode. LP swapping is disabled while
                rounds settle.
              </p>
            ) : isDraining ? (
              <p className="wrx-muted-line">
                Graduating LP liquidity — swap links activate once live.
              </p>
            ) : !isMainnet || !poolAddress ? (
              <div className="wrx-swap-foot">
                <div className="wrx-swap-actions-grid">
                  <button
                    type="button"
                    className="wrx-swap-btn is-disabled"
                    disabled
                    title={!isMainnet ? "Mainnet only" : "Pool unavailable"}
                  >
                    Swap on Jupiter ↗
                  </button>
                  <button
                    type="button"
                    className="wrx-swap-btn is-disabled"
                    disabled
                    title={!isMainnet ? "Mainnet only" : "Pool unavailable"}
                  >
                    LP ↗
                  </button>
                </div>
                <span className="wrx-swap-cluster-note">
                  {!isMainnet ? "Mainnet only" : "Pool unavailable"}
                </span>
                {poolAddress && (
                  <a
                    className="wrx-swap-solscan-btn"
                    href={`https://solscan.io/account/${encodeURIComponent(poolAddress)}${solscanCluster}`}
                    target="_blank"
                    rel="noreferrer"
                    title="Solscan"
                  >
                    Explore LP <ExtLinkSmIcon />
                  </a>
                )}
              </div>
            ) : (
              <div className="wrx-swap-actions-grid">
                <a
                  className="wrx-primary wrx-swap-btn"
                  href={jupiterUrl}
                  target="_blank"
                  rel="noreferrer"
                >
                  Swap on Jupiter ↗
                </a>
                <a
                  className="wrx-swap-btn is-secondary"
                  href={raydiumUrl}
                  target="_blank"
                  rel="noreferrer"
                >
                  LP ↗
                </a>
              </div>
            )}
          </section>
        </div>
      )}
    </aside>
  );
}

export function formatMobilePerRound(
  amountStr: string,
  weightsBps: readonly number[],
  roundsCount: number,
  hasConsecutive: boolean,
): string {
  const b = computeMiningBudget({
    depositInput: amountStr,
    weightsBps,
    roundsCount: Math.max(1, roundsCount),
    consecutive: hasConsecutive,
  });
  if (!b.valid || b.perRoundLamports <= 0n) return "—";
  return formatRetailAmount(b.perRoundLamports.toString(), 9)
    ? formatSolHuman(b.perRoundLamports.toString())
    : "—";
}
