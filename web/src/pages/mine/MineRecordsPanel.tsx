import { autoClaimAssets, type ClaimMode } from "./mine-claim-state";
import { ExecutionJournal } from "./MineExecutionHistory";
import { MineAccounting } from "./MineAccounting";
import { receiptVisibility } from "./mine-workspace-helpers";
import { fundingNotice } from "./mine-funding";
import {
  type AggregatedPastRound,
  bigStr,
  claimSummary,
  claimAmounts,
  liveClaims,
  walletRoundHistory,
} from "./mine-round-history";
export {
  aggregatePastRounds,
  type AggregatedPastRound,
} from "./mine-round-history";
import type { UserChartMarker } from "./MineMarketChart";
import {
  livePositionExample,
  priceRange,
} from "../../vendor/wen-mining/retail-priced-round.mjs";
import { Suspense, useEffect, useMemo, useRef, useState } from "react";
import { lazyWithRetry } from "../../lib/chunk-recovery";
import { Dialog } from "../../components/shared";
import { useUI } from "../../ui-preferences";
import type {
  ClaimableRoundItem,
  EntryHistoryItem,
  LeaderboardResponse,
  LeaderboardRound,
  PortfolioResponse,
  ProtocolStats,
  RoundTelemetry,
  SessionRecord,
  StakingOverviewResponse,
  StreakEntry,
} from "../../wen-mining";
import { RANGE_LABELS, RANGE_NAMES } from "../MineAllocationCurve";
import {
  archivePosition,
  exactFloatTip,
  exactTip,
  formatBtcFloat,
  formatBtcHuman,
  formatRetailAmount,
  formatSatFloat,
  formatSatHuman,
  formatSolFloat,
  formatSolHuman,
  solToLamportsBig,
} from "./mine-format";
import {
  loadRoundNotes,
  saveRoundNote,
  journalMetadata,
  journalRoundInputs,
  journalSessionInputs,
} from "./mine-journal-analytics";
import {
  RANGE_SPECTRUM_COLORS,
  type FocusedMarketRound,
} from "./MineMarketChart";
import {
  ActionGlyph,
  resolveOperationMeta,
  resolveSessionStateMeta,
  resolveTxStatusMeta,
} from "./mine-trading-ux";

const MineTradingJournal = lazyWithRetry(() =>
  import("./MineTradingJournal").then((m) => ({
    default: m.MineTradingJournal,
  })),
);

const RANGE_TEXT = [
  "var(--wt-danger)",
  "var(--wt-range-b)",
  "var(--wt-muted)",
  "var(--wt-ok)",
  "var(--wt-cyan-text)",
] as const;

export type RecordsTab =
  "active" | "rounds" | "journal" | "activity" | "market";

function shortSig6(sig?: string): string {
  if (!sig) return "—";
  if (sig.length <= 14) return sig;
  return `${sig.slice(0, 6)}…${sig.slice(-6)}`;
}

function shortSessionRef(id: string, ref?: number): string {
  if (typeof ref === "number" && ref > 0) {
    const s = String(ref);
    return s.length > 6 ? `…${s.slice(-4)}` : s;
  }
  return id.length > 6 ? `…${id.slice(-4)}` : id;
}

function formatHmSec(sec?: number): string {
  if (!sec || !Number.isFinite(sec) || sec <= 0) return "—";
  return new Intl.DateTimeFormat(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(sec * 1000);
}

function formatTxDateTime(sec?: number): string {
  if (!sec || !Number.isFinite(sec) || sec <= 0) return "—";
  return new Date(sec * 1000).toLocaleTimeString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  });
}

export function formatVestingRemaining(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  if (s >= 86400) {
    const d = Math.floor(s / 86400);
    const h = Math.floor((s % 86400) / 3600);
    return h > 0 ? `${d}d ${h}h` : `${d}d`;
  }
  if (s >= 3600) {
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    return m > 0 ? `${h}h ${m}m` : `${h}h`;
  }
  const m = Math.floor(s / 60);
  const rem = s % 60;
  return m > 0 ? `${m}m ${String(rem).padStart(2, "0")}s` : `${rem}s`;
}

function humanizeAction(kind: string): string {
  const k = kind.toLowerCase().replace(/[^a-z0-9]/g, "");
  if (k.includes("sessioninit") || k.includes("sessionstart"))
    return "Start session";
  if (k.includes("sessionstop")) return "Stop session";
  if (k.includes("sessionclose")) return "Close session";
  if (k.includes("sessiondeposit")) return "Session deposit";
  if (k.includes("claimsol")) return "Claim SOL";
  if (k.includes("claimsat") || k.includes("claimwensat"))
    return "Claim WENSAT";
  if (k.includes("claimstaking")) return "Claim staking BTC";
  if (k.includes("claimbtc")) return "Claim BTC";
  if (k.includes("closenonce") || k.includes("reclaim")) return "Reclaim rent";
  if (k.includes("reveal")) return "Reveal";
  if (k.includes("commit") || k.includes("mine")) return "Mine";
  if (k.includes("activatestake")) return "Activate stake";
  if (k.includes("unstake")) return "Unstake";
  if (k.includes("stake")) return "Stake";
  return kind.replace(/[_-]+/g, " ").replace(/^\w/, (c) => c.toUpperCase());
}

function humanizeStatus(status: string): { label: string; isFail: boolean } {
  const s = status.toLowerCase();
  if (s.includes("fail") || s.includes("err") || s.includes("reject")) {
    return { label: "Failed", isFail: true };
  }
  if (s.includes("final")) return { label: "Finalized", isFail: false };
  if (s.includes("confirm") || s.includes("ok") || s.includes("success")) {
    return { label: "Confirmed", isFail: false };
  }
  if (s.includes("pending") || s.includes("submit")) {
    return { label: "Pending", isFail: false };
  }
  if (s.includes("settled") || s.includes("complete")) {
    return { label: "Settled", isFail: false };
  }
  return {
    label: status.replace(/[_-]+/g, " ").replace(/^\w/, (c) => c.toUpperCase()),
    isFail: false,
  };
}

function humanizeSessionState(status: string): {
  label: string;
  cls: string;
} {
  const s = status.toLowerCase();
  if (s === "active" || s === "running") {
    return { label: "Active", cls: "is-active" };
  }
  if (s === "stopping") {
    return { label: "Stopping", cls: "is-stopping" };
  }
  if (s === "stopped" || s === "paused") {
    return { label: "Stopped", cls: "is-stopped" };
  }
  if (s === "pending" || s === "pending_funding") {
    return { label: "Pending", cls: "is-pending-funding" };
  }
  if (s === "closed") {
    return { label: "Closed", cls: "is-closed" };
  }
  return {
    label: status.replace(/[_-]+/g, " ").replace(/^\w/, (c) => c.toUpperCase()),
    cls: "is-stopped",
  };
}

function ExtLinkIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      width="14"
      height="14"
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

function LookupIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <circle cx="11" cy="11" r="7" />
      <path d="m20 20-3.5-3.5" />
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

function BellIcon() {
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
      <path d="M18 8A6 6 0 0 0 6 8c0 7-3 9-3 9h18s-3-2-3-9" />
      <path d="M13.73 21a2 2 0 0 1-3.46 0" />
    </svg>
  );
}

function itemHasUnclaimedSol(item: ClaimableRoundItem) {
  return claimAmounts(item).sol > 0n;
}
function itemHasUnclaimedSat(item: ClaimableRoundItem) {
  return claimAmounts(item).sat > 0n;
}
function itemHasUnclaimedBtc(item: ClaimableRoundItem) {
  const a = claimAmounts(item);
  return a.btc + a.escape > 0n;
}
function itemIsComplete(item: ClaimableRoundItem) {
  const a = claimAmounts(item);
  return (
    a.sol + a.sat + a.escape + a.btc === 0n && bigStr(item.satAtoms) === 0n
  );
}

export interface MineClaimsPanelProps {
  portfolio: PortfolioResponse | null;
  staking: StakingOverviewResponse | null;
  stats?: ProtocolStats | null;
  round?: RoundTelemetry;
  currentSlot: number;
  focusedSlot?: number | null;
  selectedWalletId: string;
  busy: boolean;
  compact?: boolean;
  hideTitle?: boolean;
  claimMode?: ClaimMode;
  claimProgress?: { current: number; total: number } | null;
  onClaimAsset: (
    asset: "sol" | "sat" | "btc",
    item?: ClaimableRoundItem,
  ) => void;
  onClaimAll: (roundSlot?: number, includeStaking?: boolean) => void;
  onClaimAndStake?: () => void;
  onClaimStakingBtc: () => void;
  onCloseNonce?: (item: ClaimableRoundItem) => void;
  onReclaimLp?: (item: ClaimableRoundItem) => void;
  onSelectRound?: (slot: number | null) => void;
  onOpenLookup?: () => void;
  onClaimWinRound?: (slot: number) => void;
  onAddWallet?: () => void;
}

export function MineClaimsPanel({
  portfolio,
  staking,
  stats = null,
  round,
  currentSlot,
  focusedSlot = null,
  selectedWalletId,
  busy,
  compact = false,
  hideTitle = false,
  claimMode = "manual",
  claimProgress = null,
  onClaimAsset,
  onClaimAll,
  onClaimAndStake,
  onClaimStakingBtc,
  onCloseNonce,
  onReclaimLp,
  onSelectRound,
  onOpenLookup,
  onClaimWinRound,
  onAddWallet,
}: MineClaimsPanelProps) {
  const { t } = useUI();
  const [nowSec, setNowSec] = useState(() => Math.floor(Date.now() / 1000));
  const claimItems = useMemo(
    () => liveClaims(portfolio?.claimItems ?? []),
    [portfolio?.claimItems],
  );
  const viewedSlot = focusedSlot ?? currentSlot;

  const pastRounds = useMemo(
    () => walletRoundHistory(portfolio, currentSlot),
    [portfolio, currentSlot],
  );

  const viewedEntries = useMemo(
    () => claimItems.filter((c) => c.roundSlot === viewedSlot),
    [claimItems, viewedSlot],
  );
  const otherUnclaimed = useMemo(
    () =>
      pastRounds.filter((r) => r.hasUnclaimed && r.roundSlot !== viewedSlot),
    [pastRounds, viewedSlot],
  );

  // Live Bootstrap Vesting calculations (1s ticking when actively vesting)
  const vesting = useMemo(() => {
    const phaseNum = typeof stats?.phase === "number" ? stats.phase : null;
    const graduatedAt =
      typeof stats?.graduatedAt === "number" && stats.graduatedAt > 0
        ? stats.graduatedAt
        : 0;
    const tgeBps =
      typeof stats?.tgeBps === "number" &&
      stats.tgeBps >= 0 &&
      stats.tgeBps <= 10000
        ? BigInt(stats.tgeBps)
        : 1000n;
    const vestingDuration =
      typeof stats?.vestingDurationSec === "number" &&
      stats.vestingDurationSec >= 0
        ? stats.vestingDurationSec
        : 2_592_000;
    const isGraduated =
      graduatedAt > 0 &&
      (phaseNum === null || phaseNum === 1 || phaseNum === 2 || phaseNum === 3);

    let totalAwarded = 0n;
    let totalVested = 0n;
    let totalClaimed = 0n;
    let currentRoundClaimable = 0n;
    let firstOtherClaimableSlot: number | null = null;

    for (const c of claimItems) {
      const claimed = bigStr(c.satClaimedAtoms);
      const awarded =
        bigStr(c.satAwardedAtoms) > 0n
          ? bigStr(c.satAwardedAtoms)
          : bigStr(c.satAtoms) + claimed;
      const serverVested = bigStr(c.vestedSatAtoms);
      const isBootstrapRow =
        awarded > 0n &&
        (c.isBootstrap ||
          serverVested + claimed < awarded ||
          phaseNum === 0 ||
          phaseNum === 2);
      if (!isBootstrapRow) continue;

      let liveVestedTotal = serverVested + claimed;
      if (isGraduated && vestingDuration > 0 && awarded > 0n) {
        if (nowSec >= graduatedAt + vestingDuration) {
          liveVestedTotal = awarded;
        } else {
          const elapsed = BigInt(Math.max(0, nowSec - graduatedAt));
          const tge = (awarded * tgeBps) / 10_000n;
          const linear = ((awarded - tge) * elapsed) / BigInt(vestingDuration);
          const computed = tge + linear;
          const bounded = computed > awarded ? awarded : computed;
          if (bounded > liveVestedTotal) liveVestedTotal = bounded;
        }
      }
      if (liveVestedTotal > awarded) liveVestedTotal = awarded;
      const rowClaimable =
        liveVestedTotal > claimed ? liveVestedTotal - claimed : 0n;

      totalAwarded += awarded;
      totalVested += liveVestedTotal;
      totalClaimed += claimed;
      if (rowClaimable > 0n) {
        if (c.roundSlot === viewedSlot) {
          currentRoundClaimable += rowClaimable;
        } else if (firstOtherClaimableSlot === null) {
          firstOtherClaimableSlot = c.roundSlot;
        }
      }
    }

    const totalClaimable =
      totalVested > totalClaimed ? totalVested - totalClaimed : 0n;
    const locked = totalAwarded > totalVested ? totalAwarded - totalVested : 0n;
    const pct = portfolio?.vestingProgressPct ?? 100;
    const unlockedBps =
      totalAwarded > 0n
        ? Math.min(10000, Number((totalVested * 10000n) / totalAwarded))
        : Math.min(10000, Math.max(0, Math.round(pct * 100)));
    const remainingSec =
      isGraduated && vestingDuration > 0
        ? Math.max(0, graduatedAt + vestingDuration - nowSec)
        : typeof portfolio?.vestingEndsAt === "number" &&
            portfolio.vestingEndsAt > nowSec
          ? portfolio.vestingEndsAt - nowSec
          : 0;

    return {
      totalAwarded,
      totalVested,
      totalClaimed,
      claimable: totalClaimable,
      locked,
      unlockedBps,
      isGraduated,
      remainingSec,
      showCard:
        (totalAwarded > 0n && locked > 0n) ||
        (pct < 100 && (portfolio?.claimableSat ?? 0) > 0),
      isActivelyVesting:
        totalAwarded > 0n && locked > 0n && isGraduated && remainingSec > 0,
      currentRoundClaimable,
      firstOtherClaimableSlot,
    };
  }, [claimItems, stats, portfolio, viewedSlot, nowSec]);

  useEffect(() => {
    if (!vesting.isActivelyVesting) return;
    setNowSec(Math.floor(Date.now() / 1000));
    const timer = window.setInterval(() => {
      if (typeof document === "undefined" || !document.hidden) {
        setNowSec(Math.floor(Date.now() / 1000));
      }
    }, 1000);
    return () => window.clearInterval(timer);
  }, [vesting.isActivelyVesting]);

  // Exact BigInt totals across viewed round + all other unclaimed rounds + staking BTC
  const currentReadySol = viewedEntries.filter(itemHasUnclaimedSol);
  const currentReadySat = viewedEntries.filter(itemHasUnclaimedSat);
  const currentReadyBtc = viewedEntries.filter(itemHasUnclaimedBtc);

  const {
    sol: totalSolReadyLamports,
    sat: totalSatReadyAtoms,
    btc: miningBtcAtoms,
    staking: stakingBtcAtoms,
  } = claimSummary(claimItems, staking?.claimableBtc);
  const totalBtcReadyAtoms = miningBtcAtoms + stakingBtcAtoms;
  const hasCurrentReady =
    currentReadySol.length > 0 ||
    currentReadySat.length > 0 ||
    currentReadyBtc.length > 0;
  const canClaimStakingBtc = stakingBtcAtoms > 0n;
  const stakingBlocked = Boolean(staking?.paused || staking?.phase === 3);
  const hasHeaderCta =
    hasCurrentReady || otherUnclaimed.length > 0 || canClaimStakingBtc;

  const readyKindsCount =
    (currentReadySol.length > 0 ? 1 : 0) +
    (currentReadySat.length > 0 ? 1 : 0) +
    (currentReadyBtc.length > 0 ? 1 : 0);
  const allUnclaimedSlots = [
    ...new Set([
      ...(hasCurrentReady && viewedSlot > 0 ? [viewedSlot] : []),
      ...otherUnclaimed.map((r) => r.roundSlot),
    ]),
  ];
  const totalClaimSteps =
    allUnclaimedSlots.length + (canClaimStakingBtc ? 1 : 0);

  const claimAllLabel = claimProgress
    ? `${t("Claiming…")} (${claimProgress.current}/${claimProgress.total})`
    : busy
      ? t("Claiming…")
      : totalClaimSteps >= 2
        ? `${t("Claim all")} (${totalClaimSteps})`
        : readyKindsCount >= 2
          ? t("Claim all")
          : currentReadySol.length > 0
            ? t("Claim SOL")
            : currentReadySat.length > 0
              ? t("Claim WENSAT")
              : currentReadyBtc.length > 0
                ? t("Claim BTC")
                : otherUnclaimed.length > 0
                  ? t("Claim all")
                  : canClaimStakingBtc
                    ? t("Claim BTC")
                    : t("Claim all");

  const triggerClaimAll = () => {
    const readyEntries = viewedEntries.filter(
      (e) =>
        itemHasUnclaimedSol(e) ||
        itemHasUnclaimedSat(e) ||
        itemHasUnclaimedBtc(e),
    );
    if (totalClaimSteps === 1 && readyEntries.length === 1) {
      if (currentReadySol.length > 0) {
        onClaimAsset("sol", currentReadySol[0]);
        return;
      }
      if (currentReadySat.length > 0) {
        onClaimAsset("sat", currentReadySat[0]);
        return;
      }
      if (currentReadyBtc.length > 0) {
        onClaimAsset("btc", currentReadyBtc[0]);
        return;
      }
    }
    if (otherUnclaimed.length > 0 || hasCurrentReady) {
      onClaimAll(undefined, canClaimStakingBtc);
      return;
    }
    if (canClaimStakingBtc) {
      onClaimStakingBtc();
    }
  };

  const viewedIsLive = viewedSlot === currentSlot;
  const viewedSettled = !viewedIsLive || round?.phase === "SETTLED";

  const entrySatText = (e: ClaimableRoundItem) => {
    const claimed = bigStr(e.satClaimedAtoms);
    const awarded =
      bigStr(e.satAwardedAtoms) > 0n
        ? bigStr(e.satAwardedAtoms)
        : bigStr(e.satAtoms) + claimed;
    const rem = bigStr(e.satAtoms);
    const vested =
      bigStr(e.vestedSatAtoms) > rem && rem > 0n
        ? rem
        : bigStr(e.vestedSatAtoms);
    if (rem > 0n && vested < rem) {
      return `${formatSatHuman(vested.toString())} / ${formatSatHuman(awarded.toString())}`;
    }
    return formatSatHuman((awarded > 0n ? awarded : vested).toString());
  };

  const entrySatTitle = (e: ClaimableRoundItem) => {
    const claimed = bigStr(e.satClaimedAtoms);
    const awarded =
      bigStr(e.satAwardedAtoms) > 0n
        ? bigStr(e.satAwardedAtoms)
        : bigStr(e.satAtoms) + claimed;
    const rem = bigStr(e.satAtoms);
    const vested = bigStr(e.vestedSatAtoms);
    if (rem > 0n && vested < rem) {
      const locked = rem - vested;
      return `${formatRetailAmount(vested.toString(), 9) ?? "0"} claimable · ${formatRetailAmount(locked.toString(), 9) ?? "0"} locked / ${formatRetailAmount(awarded.toString(), 9) ?? "0"} WENSAT`;
    }
    return exactTip((awarded > 0n ? awarded : vested).toString(), 9, "WENSAT");
  };

  const entryBtcText = (e: ClaimableRoundItem) => {
    const btc = bigStr(e.btcAtoms);
    const btcAw = bigStr(e.btcAwardedAtoms);
    const esc = bigStr(e.escapeSolLamports);
    const sol = bigStr(e.solLamports);
    if (e.partialDualEscape && btc > 0n && esc > 0n) {
      return `${formatBtcHuman(btc.toString())} BTC + ${formatSolHuman(esc.toString())} SOL`;
    }
    if (esc > 0n && btc === 0n) {
      return `${formatSolHuman(esc.toString())} SOL`;
    }
    if (e.solEscape && sol > 0n && btc === 0n) {
      return `${formatSolHuman(sol.toString())} SOL`;
    }
    if (e.btcClaimed && (btc > 0n || btcAw > 0n)) {
      return `${formatBtcHuman((btc > 0n ? btc : btcAw).toString())} BTC claimed`;
    }
    if (btc === 0n && esc === 0n && !e.btcClaimed && e.exact) {
      return "Converting…";
    }
    return `${formatBtcHuman(btc.toString())} BTC`;
  };

  return (
    <section
      className={`wrx-claims wrx-unified-claims mine-claims-wrap${compact ? " is-compact" : ""}`}
      aria-label="Claims"
    >
      {!hideTitle && (
        <header className="wrx-claims-head">
          <h2>Claims</h2>
          {selectedWalletId && (
            <div className="wrx-claims-head-tools">
              {viewedSlot > 0 && (
                <span className="wrx-pill">Round #{viewedSlot}</span>
              )}
              {focusedSlot !== null &&
                focusedSlot !== currentSlot &&
                onSelectRound && (
                  <button
                    type="button"
                    className="wrx-mini-link"
                    disabled={busy}
                    onClick={() => onSelectRound(null)}
                  >
                    Live
                  </button>
                )}
              {onOpenLookup && (
                <button
                  type="button"
                  className="wrx-lookup-btn"
                  aria-label="Look up a round"
                  onClick={onOpenLookup}
                >
                  <LookupIcon />
                  <span>Lookup</span>
                </button>
              )}
            </div>
          )}
        </header>
      )}

      {!selectedWalletId ? (
        <div className="wrx-claims-empty">
          {onAddWallet ? (
            <button type="button" className="wrx-primary" onClick={onAddWallet}>
              + Add Mining Wallet
            </button>
          ) : (
            <p className="wrx-muted-line">
              Select a mining wallet to inspect claimable rewards.
            </p>
          )}
        </div>
      ) : (
        <>
          <div className="wrx-claims-summary">
            <div>
              <span>SOL</span>
              <b title={exactTip(totalSolReadyLamports.toString(), 9, "SOL")}>
                {formatSolHuman(totalSolReadyLamports.toString())}
              </b>
            </div>
            <div>
              <span>WENSAT</span>
              <b title={exactTip(totalSatReadyAtoms.toString(), 9, "WENSAT")}>
                {formatSatHuman(totalSatReadyAtoms.toString())}
              </b>
            </div>
            <div>
              <span>BTC</span>
              <b title={exactTip(totalBtcReadyAtoms.toString(), 8, "BTC")}>
                {formatBtcHuman(totalBtcReadyAtoms.toString())}
              </b>
            </div>
            {hasHeaderCta && claimMode !== "manual" && (
              <div className="wrx-claim-cta-row" role="status">
                {claimMode === "confirming"
                  ? "Claim confirming…"
                  : "Auto-claim on"}
              </div>
            )}
            {hasHeaderCta && claimMode === "manual" && (
              <div className="wrx-claim-cta-row">
                <button
                  type="button"
                  className="wrx-primary wrx-claim-all-btn"
                  disabled={busy || !selectedWalletId}
                  onClick={triggerClaimAll}
                >
                  {claimAllLabel}
                </button>
                {!stakingBlocked &&
                  onClaimAndStake &&
                  totalSatReadyAtoms >= 1_000_000_000n && (
                    <button
                      type="button"
                      className="wrx-claim-stake-btn"
                      disabled={busy || !selectedWalletId}
                      onClick={onClaimAndStake}
                      title="Claim rewards and automatically stake confirmed WENSAT"
                    >
                      Claim &amp; Stake
                    </button>
                  )}
              </div>
            )}
          </div>

          {vesting.showCard && (
            <div
              className="wrx-vesting-card"
              role="region"
              aria-label="Bootstrap vesting"
            >
              <div className="wrx-vesting-head">
                <strong>Bootstrap vesting</strong>
                <span className="wrx-vesting-time">
                  {!vesting.isGraduated
                    ? "Unlocks at graduation"
                    : vesting.remainingSec > 0
                      ? `${formatVestingRemaining(vesting.remainingSec)} left`
                      : "Fully unlocked"}
                </span>
              </div>
              <progress
                className="wrx-vesting-bar"
                max={10000}
                value={vesting.unlockedBps}
                aria-label="Bootstrap vesting"
              />
              <div className="wrx-vesting-stats">
                <div>
                  <span>Claimable</span>
                  <b
                    title={exactTip(vesting.claimable.toString(), 9, "WENSAT")}
                  >
                    {formatSatHuman(vesting.claimable.toString())}
                  </b>
                </div>
                <div>
                  <span>Locked</span>
                  <b title={exactTip(vesting.locked.toString(), 9, "WENSAT")}>
                    {formatSatHuman(vesting.locked.toString())}
                  </b>
                </div>
                <div>
                  <span>Claimed</span>
                  <b
                    title={exactTip(
                      vesting.totalAwarded.toString(),
                      9,
                      "WENSAT",
                    )}
                  >
                    {formatSatHuman(vesting.totalClaimed.toString())} /{" "}
                    {formatSatHuman(vesting.totalAwarded.toString())}
                  </b>
                </div>
              </div>
              {vesting.claimable > 0n && (
                <div className="wrx-vesting-action">
                  {vesting.currentRoundClaimable > 0n ? (
                    <button
                      type="button"
                      className="wrx-primary"
                      disabled={busy || !selectedWalletId}
                      onClick={() =>
                        onClaimAsset("sat", currentReadySat[0] ?? undefined)
                      }
                    >
                      Claim WENSAT
                    </button>
                  ) : vesting.firstOtherClaimableSlot !== null &&
                    onSelectRound ? (
                    <button
                      type="button"
                      className="wrx-primary"
                      disabled={busy}
                      onClick={() =>
                        onSelectRound(vesting.firstOtherClaimableSlot)
                      }
                    >
                      Open Round #{vesting.firstOtherClaimableSlot}
                    </button>
                  ) : null}
                </div>
              )}
            </div>
          )}

          {!viewedSettled ? (
            otherUnclaimed.length === 0 && !canClaimStakingBtc ? (
              <p className="wrx-muted-line">
                {viewedSlot > 0
                  ? `Round #${viewedSlot} settles before claims open.`
                  : "No unclaimed rewards ready yet."}
              </p>
            ) : null
          ) : viewedEntries.length === 0 ? (
            <p className="wrx-muted-line">
              {otherUnclaimed.length > 0
                ? `Nothing to claim in Round #${viewedSlot}. ${otherUnclaimed.length} other ${otherUnclaimed.length === 1 ? "round is" : "rounds are"} ready below.`
                : viewedSlot > 0
                  ? `No claimable entries in Round #${viewedSlot}.`
                  : "No unclaimed rewards ready yet."}
            </p>
          ) : (
            <div className="wrx-claim-cards">
              {viewedEntries.map((item) => {
                const complete = itemIsComplete(item);
                const solReady = itemHasUnclaimedSol(item);
                const satReady = itemHasUnclaimedSat(item);
                const btcReady = itemHasUnclaimedBtc(item);
                const canReclaimRent =
                  complete && !item.nonceClosed && Boolean(onCloseNonce);
                const rLbl =
                  item.selectionCode || RANGE_LABELS[item.selection] || "C";
                const solReason = solReady
                  ? undefined
                  : item.solClaimed
                    ? "SOL already claimed"
                    : "No SOL return on this entry";
                const satReason = satReady
                  ? undefined
                  : bigStr(item.satAtoms) > 0n
                    ? "WENSAT vesting locked"
                    : "No WENSAT awarded on this entry";
                const btcReason = btcReady
                  ? undefined
                  : item.btcClaimed
                    ? "BTC already claimed"
                    : "No BTC reward on this entry";

                return (
                  <div
                    key={`${item.roundSlot}-${item.shardId}-${item.page}-${item.entryRow}`}
                    className={`wrx-claim-card${complete ? " is-complete" : ""}`}
                    role="group"
                    aria-label={`Range ${rLbl} claims`}
                  >
                    <div className="wrx-claim-card-head">
                      <strong>Range {rLbl}</strong>
                      <span
                        className={`wrx-claim-badge ${complete ? "is-done" : "is-ready"}`}
                      >
                        {complete ? "Complete" : "Settled"}
                      </span>
                    </div>
                    <div className="wrx-claim-amounts">
                      <span title={entrySatTitle(item)}>
                        {formatSolHuman(item.solLamports)} SOL ·{" "}
                        {entrySatText(item)} WENSAT · {entryBtcText(item)}
                      </span>
                    </div>
                    <div className="wrx-round-actions">
                      {claimMode === "manual" && (
                        <>
                          {" "}
                          <button
                            type="button"
                            disabled={busy || !selectedWalletId || !solReady}
                            title={solReason}
                            onClick={() => onClaimAsset("sol", item)}
                          >
                            Claim SOL
                          </button>
                          <button
                            type="button"
                            className={satReady ? "wrx-primary" : ""}
                            disabled={busy || !selectedWalletId || !satReady}
                            title={satReason}
                            onClick={() => onClaimAsset("sat", item)}
                          >
                            Claim WENSAT
                          </button>
                          <button
                            type="button"
                            className={btcReady ? "wrx-primary" : ""}
                            disabled={busy || !selectedWalletId || !btcReady}
                            title={btcReason}
                            onClick={() => onClaimAsset("btc", item)}
                          >
                            {item.solEscape && bigStr(item.btcAtoms) === 0n
                              ? "Claim SOL"
                              : "Claim BTC"}
                          </button>
                        </>
                      )}
                      {claimMode === "manual" &&
                        canReclaimRent &&
                        onCloseNonce && (
                          <button
                            type="button"
                            disabled={busy}
                            onClick={() => onCloseNonce(item)}
                          >
                            Reclaim Rent
                          </button>
                        )}
                      {item.canReclaimLp &&
                        !item.lpReclaimed &&
                        onReclaimLp && (
                          <button
                            type="button"
                            disabled={busy}
                            onClick={() => onReclaimLp(item)}
                          >
                            Reclaim LP
                          </button>
                        )}
                    </div>
                  </div>
                );
              })}
            </div>
          )}

          {claimMode === "manual" && canClaimStakingBtc && (
            <div
              className="wrx-cross-claims wrx-staking-claim-row"
              aria-label="Staking BTC rewards"
            >
              <div className="wrx-cross-claim-row">
                <span>
                  <b>Staking BTC</b> ·{" "}
                  {formatBtcHuman(stakingBtcAtoms.toString())} BTC
                </span>
                <button
                  type="button"
                  className="wrx-primary"
                  disabled={busy || !selectedWalletId}
                  onClick={onClaimStakingBtc}
                >
                  Claim BTC
                </button>
              </div>
            </div>
          )}

          {otherUnclaimed.length > 0 && (
            <div
              className="wrx-cross-claims"
              aria-label="Other rounds ready to claim"
            >
              <h3>Other rounds ready to claim</h3>
              {otherUnclaimed.map((r) => {
                const parts: string[] = [];
                if (r.solUnclaimedLamports > 0n) {
                  parts.push(
                    `${formatSolHuman(r.solUnclaimedLamports.toString())} SOL`,
                  );
                }
                if (r.satUnclaimedAtoms > 0n) {
                  parts.push(
                    `${formatSatHuman(r.satUnclaimedAtoms.toString())} WENSAT`,
                  );
                }
                if (r.btcUnclaimedAtoms > 0n) {
                  parts.push(
                    `${formatBtcHuman(r.btcUnclaimedAtoms.toString())} BTC`,
                  );
                }
                if (r.btcEscapeLamports > 0n) {
                  parts.push(
                    `+${formatSolHuman(r.btcEscapeLamports.toString())} SOL`,
                  );
                }
                return (
                  <div className="wrx-cross-claim-row" key={r.roundSlot}>
                    <span>
                      <b>#{r.roundSlot}</b>
                      {parts.length ? ` · ${parts.join(" · ")}` : ""}
                    </span>
                    {claimMode === "manual" && (
                      <button
                        type="button"
                        disabled={busy || !onClaimWinRound}
                        onClick={() => onClaimWinRound?.(r.roundSlot)}
                      >
                        Claim
                      </button>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </>
      )}
    </section>
  );
}

function MineSessionsTable({
  sessions,
  currentSlot,
  busy,
  depositBlocked = false,
  compact = true,
  hideHeading = false,
  onDepositSession,
  onStopSession,
  onCloseSession,
}: {
  sessions: SessionRecord[];
  currentSlot: number;
  busy: boolean;
  depositBlocked?: boolean;
  compact?: boolean;
  hideHeading?: boolean;
  onDepositSession?: (id: string, amountSol: number) => void;
  onStopSession: (id: string) => void;
  onCloseSession?: (id: string) => void;
}) {
  const [deposits, setDeposits] = useState<Record<string, string>>({});
  const [depositOpenId, setDepositOpenId] = useState<string | null>(null);
  const [showClosedInline, setShowClosedInline] = useState(false);

  const active = useMemo(
    () => sessions.filter((s) => s.status !== "closed"),
    [sessions],
  );
  const closedCount = sessions.length - active.length;
  const visible = showClosedInline ? sessions : active;

  if (!visible.length && closedCount === 0) return null;

  return (
    <section
      className={`wrx-active-sessions${compact ? " is-compact" : ""}`}
      aria-label="Mining sessions"
    >
      {(!hideHeading || closedCount > 0) && (
        <header className="wrx-active-sessions-head">
          <span className="wrx-sessions-subhead">
            Sessions ({active.length})
          </span>
          {closedCount > 0 && (
            <button
              type="button"
              className="wrx-mini-link"
              onClick={() => setShowClosedInline((v) => !v)}
            >
              {showClosedInline ? "Hide closed" : `Closed (${closedCount})`}
            </button>
          )}
        </header>
      )}
      {visible.length > 0 && (
        <div className="wrx-entry-table-scroll" tabIndex={0}>
          <table
            className="wrx-entry-table wrx-jobs-table"
            aria-label="Mining sessions"
          >
            <thead>
              <tr>
                <th>Strategy</th>
                <th>State</th>
                <th>Balance</th>
                <th>Earned</th>
                <th>Next</th>
                <th>Actions</th>
              </tr>
            </thead>
            <tbody>
              {visible.map((sess) => {
                const st = humanizeSessionState(sess.status);
                const isStopped =
                  sess.status === "stopped" ||
                  sess.status === "paused" ||
                  sess.status === "closed";
                const isClosed = sess.status === "closed";
                const held =
                  sess.status === "active" &&
                  sess.fundingHold?.roundSlot === currentSlot;
                const notice = fundingNotice(sess, currentSlot);
                const totalSol = sess.depositSol ?? sess.perRoundSol;
                const inRoundSol =
                  !isStopped &&
                  !held &&
                  sess.lastRoundSlot === currentSlot &&
                  currentSlot > 0
                    ? Math.min(totalSol, sess.perRoundSol)
                    : 0;
                const availSol = Math.max(0, totalSol - inRoundSol);
                const earnedSat = sess.totalClaimedSat ?? 0;
                const nextSlot = isStopped
                  ? null
                  : sess.selectedSlots?.length
                    ? sess.selectedSlots.find(
                        (sl) =>
                          sl >= currentSlot &&
                          sl !== (sess.lastLowSolRound ?? 0) &&
                          sl !== (sess.lastRoundSlot ?? 0),
                      )
                    : currentSlot > 0
                      ? Math.max(currentSlot, (sess.lastRoundSlot ?? 0) + 1)
                      : null;
                const depositValue = deposits[sess.id] ?? "0.05";
                const isDepositOpen = depositOpenId === sess.id;
                const parsedDeposit = Number(depositValue);
                const depositValid =
                  Number.isFinite(parsedDeposit) && parsedDeposit > 0;

                return (
                  <tr
                    key={sess.id}
                    data-session-ref={sess.id}
                    data-session-state={sess.status}
                  >
                    <th scope="row">
                      {sess.strategyId || "Session"} #
                      {shortSessionRef(sess.id, sess.sessionRef)}
                    </th>
                    <td data-label="State">
                      {(() => {
                        const meta = resolveSessionStateMeta(sess.status);
                        return (
                          <span className={`wrx-job-state ${st.cls}`}>
                            <ActionGlyph
                              kind={meta.icon}
                              tone={meta.tone}
                              size={11}
                            />
                            {held ? "Low SOL" : st.label}
                          </span>
                        );
                      })()}
                      {notice && <div role="status">{notice}</div>}
                    </td>
                    <td
                      data-label="Balance"
                      title={`Available: ${formatSolFloat(availSol)} SOL · In round: ${formatSolFloat(inRoundSol)} SOL`}
                    >
                      {formatSolFloat(totalSol)} SOL
                    </td>
                    <td
                      data-label="Earned"
                      title={
                        earnedSat > 0
                          ? exactFloatTip(earnedSat, 9, "WENSAT")
                          : undefined
                      }
                    >
                      {earnedSat > 0
                        ? `+${formatSatFloat(earnedSat)} WENSAT`
                        : "—"}
                    </td>
                    <td data-label="Next">{nextSlot ? `#${nextSlot}` : "—"}</td>
                    <td className="wrx-job-actions" data-label="Actions">
                      {isClosed ? (
                        "—"
                      ) : !isStopped ? (
                        <>
                          <button
                            type="button"
                            disabled={busy}
                            onClick={() => onStopSession(sess.id)}
                          >
                            Stop
                          </button>
                          {onDepositSession &&
                            !held &&
                            (!isDepositOpen ? (
                              <button
                                type="button"
                                disabled={busy || depositBlocked}
                                title={
                                  depositBlocked
                                    ? "Deposits are paused while the protocol is paused, draining, or in wind-down"
                                    : undefined
                                }
                                onClick={() => setDepositOpenId(sess.id)}
                              >
                                +Deposit
                              </button>
                            ) : (
                              <>
                                <input
                                  name={`sessionDeposit-${sess.id}`}
                                  aria-label={`Deposit SOL to session ${sess.id}`}
                                  inputMode="decimal"
                                  value={depositValue}
                                  disabled={busy || depositBlocked}
                                  onChange={(e) =>
                                    setDeposits((prev) => ({
                                      ...prev,
                                      [sess.id]: e.target.value,
                                    }))
                                  }
                                />
                                <button
                                  type="button"
                                  disabled={
                                    busy || depositBlocked || !depositValid
                                  }
                                  onClick={() => {
                                    if (!depositValid) return;
                                    onDepositSession(sess.id, parsedDeposit);
                                    setDepositOpenId(null);
                                  }}
                                >
                                  Deposit
                                </button>
                              </>
                            ))}
                        </>
                      ) : (
                        onCloseSession && (
                          <button
                            type="button"
                            disabled={busy}
                            title="Close stopped session and return remaining SOL"
                            onClick={() => onCloseSession(sess.id)}
                          >
                            Close
                          </button>
                        )
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

export function MineActiveSessionsStrip({
  sessions,
  currentSlot = 0,
  busy,
  depositBlocked = false,
  onDepositSession,
  onStopSession,
  onCloseSession,
  onOpenActive,
}: {
  sessions: SessionRecord[];
  currentSlot?: number;
  busy: boolean;
  depositBlocked?: boolean;
  onDepositSession?: (id: string, amountSol: number) => void;
  onStopSession: (id: string) => void;
  onCloseSession?: (id: string) => void;
  onOpenActive: () => void;
}) {
  const active = sessions.filter((s) => s.status !== "closed");
  if (active.length === 0) return null;
  return (
    <div
      className="mine-floating-sessions wrx-jobs-card"
      role="region"
      aria-label="Active mining sessions"
    >
      <div className="wrx-jobs-card-head">
        <span className="wrx-sessions-subhead">Sessions ({active.length})</span>
        <button type="button" className="wrx-mini-link" onClick={onOpenActive}>
          Manage →
        </button>
      </div>
      <MineSessionsTable
        sessions={active}
        currentSlot={currentSlot}
        busy={busy}
        depositBlocked={depositBlocked}
        compact={true}
        hideHeading={true}
        onDepositSession={onDepositSession}
        onStopSession={onStopSession}
        onCloseSession={onCloseSession}
      />
    </div>
  );
}

interface MineRecordsPanelProps {
  onWalletOverview?: () => void;
  historyReady: boolean;
  walletStatus?: import("react").ReactNode;
  liveMarker?: UserChartMarker;
  liveQuote?: number | null;
  activeTab: RecordsTab;
  onTabChange: (tab: RecordsTab) => void;
  round?: RoundTelemetry;
  stats: ProtocolStats | null;
  staking: StakingOverviewResponse | null;
  leaderboard?: LeaderboardResponse | null;
  sessions: SessionRecord[];
  portfolio: PortfolioResponse | null;
  protocolRounds: LeaderboardRound[];
  streak: StreakEntry[];
  userWeightsBps: number[];
  cluster: string;
  selectedWalletId: string;
  busy: boolean;
  error?: string | null;
  inspectedRoundSlot?: number | null;
  revealAlertEnabled?: boolean;
  onToggleRevealAlert?: () => void;
  onRevealRound?: () => void;
  onRefresh?: () => void;
  onAddWallet?: () => void;
  onInspectMarketRound?: (round: FocusedMarketRound | null) => void;
  onInspectUserRound?: (slot: number) => void;
  onDepositSession: (id: string, amountSol: number) => void;
  onStopSession: (id: string) => void;
  onCloseSession: (id: string) => void;
  onClaimAsset: (
    asset: "sol" | "sat" | "btc",
    item?: ClaimableRoundItem,
  ) => void;
  onClaimAll: (roundSlot?: number, includeStaking?: boolean) => void;
  onClaimWinRound?: (slot: number) => void;
  onLoadCurveFromSlot: (selection: number) => void;
  onLoadCurveWeights?: (weightsBps: number[]) => void;
  onClonePosition?: (weightsBps: number[], amountSol?: string) => void;
  highlightedSlot?: number | null;
  resetFocusSeq?: number;
  walletOwner?: string | null;
  claimMode?: ClaimMode;
  walletLabel?: string;
  onSyncArchive?: () => void;
  syncingArchive?: boolean;
  onPersistJournalNote?: (slot: number, note: string, tags: string[]) => void;
  onNavigateSub: (sub: "assets" | "stake" | "portfolio") => void;
}

export function ActivityAmount({
  entry: h,
}: {
  entry: Pick<EntryHistoryItem, "amountSol" | "amountSat" | "amountBtc">;
}) {
  const label = [
    h.amountSol && exactFloatTip(h.amountSol, 9, "SOL"),
    h.amountSat && exactFloatTip(h.amountSat, 9, "WENSAT"),
    h.amountBtc && exactFloatTip(h.amountBtc, 8, "BTC"),
  ]
    .filter(Boolean)
    .join(" · ");
  return label ? <span className="mine-muted-note">· {label}</span> : null;
}

// A closed page retains wallet totals and range stakes, not individual payouts.
export function MineRoundReceipt({
  round,
  walletId,
  walletLabel,
  portfolio,
}: {
  portfolio?: PortfolioResponse | null;
  round: AggregatedPastRound;
  walletLabel?: string;
  walletId?: string;
}) {
  const archive = round.archive;
  const position = archive && archivePosition(archive);
  const owner = walletLabel || walletId;
  const automatic = autoClaimAssets(
    portfolio?.history ?? [],
    walletId ?? "",
    portfolio?.cluster ?? "",
    round.roundSlot,
  );
  if (!archive || !position)
    return (
      <section
        className="mine-round-receipt"
        aria-label={`Round #${round.roundSlot} details`}
      >
        <header>
          <strong>
            #{round.roundSlot} · {owner}
          </strong>
          Archive pending
        </header>
        <p>
          Rewards · {formatSatHuman(round.satAwardedAtoms)} WENSAT ·{" "}
          {formatBtcHuman(round.btcAcquiredAtoms)} BTC
        </p>
        {automatic && <p>Auto-claimed · {automatic}</p>}
        <MineAccounting
          portfolio={portfolio}
          walletId={walletId}
          slot={round.roundSlot}
        />
      </section>
    );
  const winner = archive.winningRange;
  const winningRange = winner === undefined ? undefined : RANGE_LABELS[winner];
  return (
    <section
      ref={receiptVisibility(archive, "detail", walletId)}
      className="mine-round-receipt"
      aria-label={`Settled round #${round.roundSlot}`}
    >
      <header>
        <strong>
          #{round.roundSlot} · Settled {owner && "· " + owner}
        </strong>
        {winningRange && <span>Winner · {winningRange}</span>}
      </header>
      <dl>
        <div>
          <dt>Committed</dt>
          <dd>{position.committedSol} SOL</dd>
        </div>
        <div>
          <dt>Principal returned</dt>
          <dd>{position.solReturned} SOL</dd>
        </div>
        {position.fallbackSol && (
          <div>
            <dt>Fallback paid</dt>
            <dd>{position.fallbackSol} SOL</dd>
          </div>
        )}
        <div>
          <dt>Total returned</dt>
          <dd>{formatRetailAmount(round.solReturnLamports, 9)} SOL</dd>
        </div>
        <div>
          <dt>Before fees</dt>
          <dd>{position.changeBeforeFees} SOL</dd>
        </div>
      </dl>
      <p>
        Rewards · {formatRetailAmount(round.satAwardedAtoms, 9)} WENSAT ·{" "}
        {formatRetailAmount(round.btcAcquiredAtoms, 8)} BTC
      </p>
      {automatic && <p>Auto-claimed · {automatic}</p>}
      <MineAccounting
        portfolio={portfolio}
        walletId={walletId}
        slot={round.roundSlot}
      />
      <dl aria-label="Committed by range">
        {position.ranges.map((i) => (
          <div key={i}>
            <dt style={{ color: RANGE_TEXT[i] }}>Range {RANGE_LABELS[i]}</dt>
            <dd>{position.rangeSol[i]} SOL</dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

export function MineRecordsPanel({
  onWalletOverview,
  historyReady,
  walletStatus,
  liveMarker,
  liveQuote = null,
  activeTab,
  onTabChange,
  round,
  stats,
  staking: _staking,
  leaderboard = null,
  sessions,
  portfolio,
  protocolRounds,
  streak,
  cluster,
  selectedWalletId,
  busy,
  error = null,
  inspectedRoundSlot = null,
  revealAlertEnabled,
  onToggleRevealAlert,
  onRevealRound,
  onRefresh,
  onAddWallet,
  onInspectMarketRound,
  onInspectUserRound,
  onDepositSession,
  onStopSession,
  onCloseSession,
  onClaimAsset,
  onClaimAll,
  onClaimWinRound,
  onLoadCurveFromSlot,
  onLoadCurveWeights,
  onClonePosition,
  highlightedSlot = null,
  resetFocusSeq = 0,
  walletOwner = null,
  walletLabel,
  claimMode = "manual",
  onSyncArchive,
  syncingArchive = false,
  onPersistJournalNote,
  onNavigateSub,
}: MineRecordsPanelProps) {
  const { t } = useUI();
  const panelRef = useRef<HTMLElement | null>(null);
  const [lookupOpen, setLookupOpen] = useState(false);
  const [lookupInput, setLookupInput] = useState("");
  const [focusedSlot, setFocusedSlot] = useState<number | null>(null);
  const [tickerDepositId, setTickerDepositId] = useState<string | null>(null);
  const [tickerDeposits, setTickerDeposits] = useState<Record<string, string>>(
    {},
  );
  const depositBlocked = Boolean(
    stats?.paused ||
    stats?.bootstrapWinddown ||
    stats?.phase === 2 ||
    stats?.phase === 3,
  );
  const noteOwner = walletOwner || selectedWalletId || "default";
  const [roundNotes, setRoundNotes] = useState<Record<string, string>>(() =>
    loadRoundNotes(noteOwner),
  );
  const [roundTags, setRoundTags] = useState<Record<string, string[]>>({});

  useEffect(() => {
    const localNotes = loadRoundNotes(noteOwner);
    const mergedNotes: Record<string, string> = { ...localNotes };
    const mergedTags: Record<string, string[]> = {};
    if (portfolio?.journalNotes) {
      for (const [k, rec] of Object.entries(portfolio.journalNotes)) {
        if (rec.note) mergedNotes[k] = rec.note;
        else delete mergedNotes[k];
        if (Array.isArray(rec.tags) && rec.tags.length > 0) {
          mergedTags[k] = rec.tags;
        }
      }
    }
    setRoundNotes(mergedNotes);
    setRoundTags(mergedTags);
  }, [noteOwner, portfolio?.journalNotes]);

  const handleSaveRoundNote = (slot: string, text: string, tags?: string[]) => {
    const nextTags = tags ?? roundTags[slot] ?? [];
    setRoundNotes(saveRoundNote(noteOwner, slot, text));
    setRoundTags((prev) => {
      const next = { ...prev };
      if (nextTags.length > 0) next[slot] = nextTags;
      else delete next[slot];
      return next;
    });
    const slotNum = Number(slot);
    if (onPersistJournalNote && Number.isInteger(slotNum) && slotNum > 0) {
      onPersistJournalNote(slotNum, text, nextTags);
    }
  };

  const protoRoundBySlot = useMemo(
    () => journalMetadata(protocolRounds, portfolio?.archivedRounds),
    [protocolRounds, portfolio?.archivedRounds],
  );

  useEffect(() => {
    if (resetFocusSeq > 0) setFocusedSlot(null);
  }, [resetFocusSeq]);

  useEffect(() => {
    if (!highlightedSlot || !panelRef.current) return;
    const target = panelRef.current.querySelector(
      `[data-round-slot="${highlightedSlot}"]`,
    );
    if (
      target &&
      typeof (target as HTMLElement).scrollIntoView === "function"
    ) {
      (target as HTMLElement).scrollIntoView({
        behavior: "smooth",
        block: "nearest",
      });
    }
  }, [highlightedSlot, activeTab]);

  const currentSlot = round?.roundSlot ?? 0;
  const phase = (round?.phase ?? "COMMIT").toUpperCase();
  const moveBps = round?.moveBps ?? 0;
  const innerBps = round?.liveRaceInnerBps || round?.innerBps || 5;
  const outerBps = round?.liveRaceOuterBps || round?.outerBps || 20;
  const liveRange =
    priceRange(round?.liveOracleOpenUsd, liveQuote, innerBps, outerBps) ?? -1;
  const hasLiveMove = liveRange >= 0;

  const claimItems = portfolio?.claimItems ?? [];
  const [logSlot, setLogSlot] = useState("");
  const history = useMemo(
    () =>
      (portfolio?.history ?? []).filter(
        (h) => h.walletId === selectedWalletId && h.cluster === cluster,
      ),
    [portfolio, selectedWalletId, cluster],
  );

  const activeSessions = useMemo(
    () => sessions.filter((s) => s.status !== "closed"),
    [sessions],
  );

  const viewedSlot = focusedSlot ?? currentSlot;
  const isPinnedRound = focusedSlot !== null && focusedSlot !== currentSlot;
  const viewedSettled = isPinnedRound || phase === "SETTLED";

  const pastRounds = useMemo(
    () => walletRoundHistory(portfolio, currentSlot, protoRoundBySlot),
    [portfolio, currentSlot, protoRoundBySlot],
  );

  const [filter, setFilter] = useState("All");
  const [query, setQuery] = useState("");
  const filtered = pastRounds.filter(
    (row) =>
      String(row.roundSlot).includes(query.trim().replace(/^#/, "")) &&
      (filter === "All" ||
        (filter === "Unclaimed"
          ? row.hasUnclaimed
          : row.satAwardedAtoms > 0n || row.exactStakeLamports > 0n)),
  );
  const receipt =
    isPinnedRound &&
    portfolio?.walletId === selectedWalletId &&
    portfolio.cluster === cluster
      ? pastRounds.find((r) => r.roundSlot === viewedSlot)
      : undefined;
  const activeEntries = useMemo(() => {
    if (receipt?.archive && !receipt.hasUnclaimed) return [];
    const live = claimItems.filter((c) => c.roundSlot === viewedSlot);
    const slotClaims = live.length
      ? live
      : (portfolio?.settledItems ?? []).filter(
          (c) => c.roundSlot === viewedSlot,
        );
    if (slotClaims.length > 0) {
      return slotClaims.map((c) => {
        const claimedSat = bigStr(c.satClaimedAtoms);
        const awardedSat =
          bigStr(c.satAwardedAtoms) > 0n
            ? bigStr(c.satAwardedAtoms)
            : bigStr(c.satAtoms) + claimedSat > 0n
              ? bigStr(c.satAtoms) + claimedSat
              : bigStr(c.vestedSatAtoms);
        return {
          key: `${c.roundSlot}-${c.shardId}-${c.page}-${c.entryRow}`,
          selection: c.selection,
          amountLamports: solToLamportsBig(c.stakedSol),
          revealed: c.revealed !== false,
          solReturnLamports: bigStr(c.solLamports),
          satAtoms: awardedSat,
          vestedSatAtoms: bigStr(c.vestedSatAtoms),
          btcAtoms: bigStr(c.btcAtoms),
          escapeSolLamports: bigStr(c.escapeSolLamports),
          partialDualEscape: Boolean(c.partialDualEscape),
          exact: Boolean(c.exact),
          btcClaimed: c.btcClaimed,
          solEscape: Boolean(c.solEscape),
          claimItem: live.length ? c : undefined,
          settled: true,
        };
      });
    }
    if (!viewedSlot) return [];
    const commits = history.filter(
      (h) =>
        h.status === "confirmed" &&
        h.walletId === selectedWalletId &&
        h.roundSlot === viewedSlot &&
        h.kind.toLowerCase().includes("commit"),
    );
    const hasReveal = history.some(
      (h) =>
        h.status === "confirmed" &&
        h.walletId === selectedWalletId &&
        h.roundSlot === viewedSlot &&
        h.kind.toLowerCase().includes("reveal"),
    );
    return commits.map((h) => ({
      key: h.id,
      selection:
        typeof h.selection === "number" && h.selection >= 0 && h.selection < 5
          ? h.selection
          : null,
      amountLamports: solToLamportsBig(h.amountSol),
      revealed: hasReveal,
      solReturnLamports: 0n,
      satAtoms: 0n,
      vestedSatAtoms: 0n,
      btcAtoms: 0n,
      escapeSolLamports: 0n,
      partialDualEscape: false,
      exact: false,
      btcClaimed: false,
      solEscape: false,
      settled: false,
      claimItem: undefined as ClaimableRoundItem | undefined,
    }));
  }, [
    claimItems,
    history,
    viewedSlot,
    selectedWalletId,
    receipt,
    portfolio?.settledItems,
  ]);

  const hasEntryBtc = useMemo(
    () =>
      activeEntries.some(
        (e) =>
          e.btcAtoms > 0n || e.escapeSolLamports > 0n || e.solEscape || e.exact,
      ),
    [activeEntries],
  );

  // User-only win pill (NEVER fall back to global protocolRounds[0]!)
  const latestUnclaimedWin = useMemo(() => {
    const first = pastRounds.find((row) => row.hasUnclaimed);
    if (!first || !first.hasUnclaimed) return null;
    const sat =
      first.satAwardedAtoms > 0n ? first.satAwardedAtoms : first.satVestedAtoms;
    return {
      slot: first.roundSlot,
      satAtoms: sat.toString(),
    };
  }, [pastRounds]);

  const hasUnrevealedDirect =
    !isPinnedRound &&
    phase === "REVEAL" &&
    activeEntries.some((e) => !e.revealed);
  const hasDirectUnrevealedCommitted =
    !isPinnedRound &&
    (phase === "COMMIT" || phase === "REVEAL") &&
    activeEntries.some((e) => !e.revealed);

  const [marketQuery, setMarketQuery] = useState("");
  const [marketRange, setMarketRange] = useState("");
  const visibleTapeRounds = protocolRounds.filter(
    (row) =>
      String(row.roundSlot).includes(marketQuery.trim().replace(/^#/, "")) &&
      (!marketRange ||
        row.code === marketRange ||
        (row.winningRange != null &&
          RANGE_LABELS[row.winningRange] === marketRange)),
  );
  const tapeKpis = useMemo(() => {
    const w24 = leaderboard?.windows?.["24h"];
    const list = protocolRounds;
    const totalSol =
      typeof w24?.volumeSol === "number" && (w24?.roundsCount ?? 0) > 0
        ? w24.volumeSol
        : (stats?.volume24hSol ??
          list.reduce((s, r) => s + (r.poolSol || 0), 0));
    const avgCrowdWin =
      typeof w24?.avgWinRateBps === "number" && (w24?.roundsCount ?? 0) > 0
        ? w24.avgWinRateBps / 100
        : list.length > 0
          ? list.reduce(
              (s, r) => s + (r.crowdShares?.[r.winningRange ?? 2] ?? 0.2) * 100,
              0,
            ) / list.length
          : 0;
    const minerBtc24h =
      typeof w24?.minerBtcTotal === "number"
        ? w24.minerBtcTotal
        : (leaderboard?.minerBtcTotal ?? 0);
    return { totalSol, avgCrowdWin, minerBtc24h };
  }, [protocolRounds, stats, leaderboard]);

  const streakBySlot = useMemo(() => {
    const m = new Map<number, StreakEntry>();
    for (const s of streak) m.set(s.roundSlot, s);
    return m;
  }, [streak]);

  const solscanCluster = cluster === "mainnet-beta" ? "" : "?cluster=devnet";

  // Live In range / Out of range ONLY when viewing the live observing race (#N).
  // Entries in the upcoming entry round (#N+1 during COMMIT/REVEAL) show neutral "Queued · HH:MM → HH:MM"
  // so they are NEVER falsely scored against live-racing #N!
  const liveRaceSlot =
    typeof round?.liveRaceSlot === "number" && round.liveRaceSlot > 0
      ? round.liveRaceSlot
      : currentSlot > 0
        ? currentSlot - 1
        : 0;
  const isViewingLiveRace =
    !viewedSettled && viewedSlot > 0 && viewedSlot === liveRaceSlot;
  const isViewingQueuedEntry =
    !viewedSettled && viewedSlot > 0 && viewedSlot >= currentSlot;

  const activeRangeStatus = useMemo(() => {
    if (activeEntries.length === 0 || viewedSettled) return null;
    if (isViewingQueuedEntry) {
      const startSec =
        round?.endsAt && round.endsAt > 0
          ? round.endsAt + Math.max(0, viewedSlot - currentSlot) * 600
          : 0;
      const windowLabel =
        startSec > 0
          ? `${formatHmSec(startSec)} → ${formatHmSec(startSec + 600)}`
          : "";
      return {
        queued: true,
        hasAnyKnown: false,
        inMoney: false,
        letter: "",
        liveRange,
        moveText: "",
        text: windowLabel ? `Queued · ${windowLabel}` : "Queued",
      };
    }
    if (!isViewingLiveRace || !hasLiveMove) return null;
    const knownSelections = activeEntries
      .map((e) => e.selection)
      .filter((s): s is number => typeof s === "number" && s >= 0 && s <= 4);
    const hasAnyKnown = knownSelections.length > 0;
    const inMoney = hasAnyKnown && knownSelections.includes(liveRange);
    const letter = RANGE_LABELS[liveRange] ?? "C";
    const moveText = `${moveBps >= 0 ? "+" : ""}${(moveBps / 100).toFixed(2)}%`;
    return {
      queued: false,
      hasAnyKnown,
      inMoney,
      letter,
      liveRange,
      moveText,
      text: hasAnyKnown
        ? inMoney
          ? `In range · ${letter}`
          : `Out of range · ${letter}`
        : `Live · ${letter}`,
    };
  }, [
    activeEntries,
    viewedSettled,
    isViewingQueuedEntry,
    isViewingLiveRace,
    hasLiveMove,
    liveRange,
    moveBps,
    round?.endsAt,
    viewedSlot,
    currentSlot,
  ]);

  const trimmedLookup = lookupInput.trim();
  const lookupValid = /^(0|[1-9][0-9]*)$/.test(trimmedLookup);
  const applyLookupSlot = (slotNum: number) => {
    if (!Number.isFinite(slotNum) || slotNum < 0) return;
    setFocusedSlot(Math.floor(slotNum));
    setLookupOpen(false);
    onTabChange("active");
  };

  const canClaimViewedSol =
    viewedSettled &&
    activeEntries.some((e) => e.claimItem && itemHasUnclaimedSol(e.claimItem));
  const canClaimViewedSat =
    viewedSettled &&
    activeEntries.some((e) => e.claimItem && itemHasUnclaimedSat(e.claimItem));
  const canClaimViewedBtc =
    viewedSettled &&
    activeEntries.some((e) => e.claimItem && itemHasUnclaimedBtc(e.claimItem));

  // Hyperliquid-style consolidated live Positions rows: Live Racing + Queued + Unclaimed
  const livePositions = useMemo(() => {
    interface PosRow {
      slot: number;
      kind: "live" | "settling" | "queued" | "unclaimed";
      statusLabel: string;
      tone: "win" | "miss" | "queued" | "claim";
      committedSol: number;
      ranges: number[];
      weightsBps?: number[];
      hitRange: number | null;
      openPrice?: number;
      markPrice?: number;
      moveBps?: number;
      returnSol?: number;
      estimatedReturn?: string;
      satAwarded?: number;
      claimItem?: ClaimableRoundItem;
    }
    const rows: PosRow[] = [];
    const seenSlots = new Set<number>();

    const buildFromCommits = (
      slot: number,
      kind: "live" | "queued",
    ): PosRow | null => {
      const commits = history.filter(
        (h) =>
          h.status === "confirmed" &&
          h.walletId === selectedWalletId &&
          h.roundSlot === slot &&
          h.kind.toLowerCase().includes("commit"),
      );
      if (commits.length === 0) return null;
      const bySel = [0, 0, 0, 0, 0];
      let sum = 0;
      for (const c of commits) {
        const amt = Math.max(0, Number(c.amountSol) || 0);
        sum += amt;
        if (
          typeof c.selection === "number" &&
          c.selection >= 0 &&
          c.selection < 5
        ) {
          bySel[c.selection] += amt;
        }
      }
      const ranges = bySel
        .map((v, i) => (v > 0 ? i : -1))
        .filter((i) => i >= 0);
      const weightsBps =
        sum > 0 && ranges.length > 0
          ? bySel.map((v) => Math.round((v / sum) * 10_000))
          : undefined;
      if (kind === "live") {
        if (liveMarker?.roundSlot === slot && liveMarker.kind === "settling") {
          return {
            slot,
            kind: "settling",
            statusLabel: "Settling",
            tone: "queued",
            committedSol: sum,
            ranges,
            weightsBps,
            hitRange: null,
          };
        }
        const inMoney =
          hasLiveMove && ranges.length > 0 && ranges.includes(liveRange);
        const estimate =
          liveMarker?.roundSlot === slot
            ? livePositionExample(
                liveMarker.pricedEntries,
                innerBps,
                outerBps,
                round?.liveOracleOpenUsd,
                liveQuote,
              )
            : null;
        return {
          slot,
          kind: "live",
          statusLabel: inMoney ? "In range" : "Live",
          tone: inMoney
            ? "win"
            : hasLiveMove && ranges.length > 0
              ? "miss"
              : "queued",
          committedSol: sum,
          ranges,
          weightsBps,
          hitRange: hasLiveMove ? liveRange : null,
          openPrice: round?.liveOracleOpenUsd,
          markPrice: liveQuote ?? undefined,
          moveBps: hasLiveMove ? moveBps : undefined,
          estimatedReturn: estimate?.sol,
          claimItem: undefined,
        };
      }
      return {
        slot,
        kind: "queued",
        statusLabel: "Queued",
        tone: "queued",
        committedSol: sum,
        ranges,
        weightsBps,
        hitRange: null,
      };
    };

    const liveRaceSlot =
      round?.liveRaceSlot && round.liveRaceSlot > 0
        ? round.liveRaceSlot
        : currentSlot > 1
          ? currentSlot - 1
          : 0;
    if (liveRaceSlot > 0) {
      const liveRow = buildFromCommits(liveRaceSlot, "live");
      if (liveRow) {
        rows.push(liveRow);
        seenSlots.add(liveRaceSlot);
      }
    }
    if (currentSlot > 0 && !seenSlots.has(currentSlot)) {
      const curRow = buildFromCommits(currentSlot, "queued");
      if (curRow) {
        rows.push(curRow);
        seenSlots.add(currentSlot);
      }
    }
    // Also surface upcoming scheduled slots from active sessions (up to 2)
    for (const s of activeSessions) {
      for (const sl of s.selectedSlots ?? []) {
        if (sl >= currentSlot && !seenSlots.has(sl) && rows.length < 4) {
          const curveBps =
            Array.isArray(s.curve) && s.curve.length === 80
              ? [0, 1, 2, 3, 4].map((bi) => {
                  let acc = 0;
                  for (let k = bi * 16; k < (bi + 1) * 16; k++)
                    acc += s.curve[k] ?? 0;
                  return Math.round(acc * 10_000);
                })
              : undefined;
          const ranges = curveBps
            ? curveBps.map((v, i) => (v > 0 ? i : -1)).filter((i) => i >= 0)
            : [0, 1, 2, 3, 4];
          rows.push({
            slot: sl,
            kind: "queued",
            statusLabel: "Scheduled",
            tone: "queued",
            committedSol: s.perRoundSol,
            ranges,
            weightsBps: curveBps,
            hitRange: null,
          });
          seenSlots.add(sl);
        }
      }
    }
    // Unclaimed settled rounds
    for (const pr of pastRounds) {
      if (!pr.hasUnclaimed || seenSlots.has(pr.roundSlot)) continue;
      const weights = pr.curveWeights;
      const ranges = weights
        ? weights.map((v, i) => (v > 0 ? i : -1)).filter((i) => i >= 0)
        : [];
      const firstClaim = claimItems.find((c) => c.roundSlot === pr.roundSlot);
      const winFromItems =
        pr.items.find((i) => typeof i.winningRange === "number")
          ?.winningRange ?? null;
      rows.push({
        slot: pr.roundSlot,
        kind: "unclaimed",
        statusLabel:
          claimMode === "manual"
            ? "Claimable"
            : claimMode === "confirming"
              ? "Confirming"
              : "Auto-claim",
        tone: "claim",
        committedSol: Number(pr.committedLamports) / 1e9,
        ranges,
        weightsBps: weights ?? undefined,
        hitRange: winFromItems,
        returnSol: Number(pr.solReturnLamports) / 1e9,
        satAwarded: Number(pr.satAwardedAtoms) / 1e9,
        claimItem: firstClaim,
      });
      seenSlots.add(pr.roundSlot);
    }
    return rows;
  }, [
    history,
    liveQuote,
    liveMarker,
    selectedWalletId,
    round,
    currentSlot,
    hasLiveMove,
    liveRange,
    moveBps,
    activeSessions,
    pastRounds,
    claimItems,
    claimMode,
  ]);

  const activeBadgeCount =
    Math.max(activeEntries.length, livePositions.length) +
    activeSessions.length;

  const hasAnyUnclaimedInPositions = livePositions.some(
    (p) => p.kind === "unclaimed",
  );

  return (
    <section
      ref={panelRef}
      className="wt-wpanel mine-records-panel wrx-round wrx-user-round"
      aria-label="Round details"
    >
      <header className="mine-round-topbar wrx-round-topbar">
        <div
          className="wrx-tabs mine-round-tabs wrx-activity-tabs"
          role="tablist"
          aria-label="Mining records and claims"
        >
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "active"}
            aria-pressed={activeTab === "active"}
            onClick={() => onTabChange("active")}
          >
            <span>{t("Active")}</span>
            {activeBadgeCount > 0 && (
              <em className="wrx-tab-count">{activeBadgeCount}</em>
            )}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "rounds"}
            aria-pressed={activeTab === "rounds"}
            onClick={() => onTabChange("rounds")}
          >
            <span>{t("Rounds")}</span>
            {historyReady && pastRounds.length > 0 && (
              <em className="wrx-tab-count">{pastRounds.length}</em>
            )}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "journal"}
            aria-pressed={activeTab === "journal"}
            onClick={() => onTabChange("journal")}
          >
            <span>{t("Journal")}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "activity"}
            aria-pressed={activeTab === "activity"}
            onClick={() => onTabChange("activity")}
          >
            <span>{t("Wallet log")}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "market"}
            aria-pressed={activeTab === "market"}
            onClick={() => onTabChange("market")}
          >
            <span>{t("Market")}</span>
          </button>
        </div>

        <div className="mine-round-head-tools">
          {claimMode !== "manual" && latestUnclaimedWin && (
            <span role="status">
              {claimMode === "confirming"
                ? "Claim confirming…"
                : "Auto-claim on"}
            </span>
          )}
          {claimMode === "manual" && latestUnclaimedWin && (
            <button
              type="button"
              className="mine-round-win-pill"
              title="View reward details"
              aria-label={`View reward details for #${latestUnclaimedWin.slot} · ${walletLabel || selectedWalletId}`}
              onClick={() => {
                setFocusedSlot(latestUnclaimedWin.slot);
                onTabChange("active");
              }}
            >
              #{latestUnclaimedWin.slot} ·{" "}
              {bigStr(latestUnclaimedWin.satAtoms) > 0n
                ? "+" + formatSatHuman(latestUnclaimedWin.satAtoms) + " WENSAT"
                : "Rewards"}
            </button>
          )}
          {isPinnedRound && (
            <button
              type="button"
              className="mine-live-return-pill"
              disabled={busy}
              onClick={() => setFocusedSlot(null)}
            >
              Live round →
            </button>
          )}
          <span className="mine-round-slot-pill">
            {viewedSlot > 0 ? `Round ${viewedSlot}` : "Awaiting round"}
          </span>
          {selectedWalletId && (
            <button
              type="button"
              className="wrx-icon-btn wrx-round-lookup-icon"
              aria-label="Look up a round"
              title="Look up a round"
              onClick={() => {
                setLookupInput(String(viewedSlot || currentSlot || ""));
                setLookupOpen(true);
              }}
            >
              <LookupIcon />
            </button>
          )}
          {hasDirectUnrevealedCommitted && onToggleRevealAlert && (
            <button
              type="button"
              className={`wrx-icon-btn wrx-alert-toggle${revealAlertEnabled ? " is-active" : ""}`}
              aria-pressed={Boolean(revealAlertEnabled)}
              aria-label={
                revealAlertEnabled ? "Reveal alert on" : "Reveal alert off"
              }
              title={
                revealAlertEnabled ? "Reveal alert on" : "Reveal alert off"
              }
              onClick={onToggleRevealAlert}
            >
              <BellIcon />
            </button>
          )}
          {hasUnrevealedDirect && onRevealRound && (
            <button
              type="button"
              className="wrx-reveal-pill"
              disabled={busy || !selectedWalletId}
              onClick={onRevealRound}
            >
              Reveal Round {currentSlot}
            </button>
          )}
        </div>
      </header>

      {activeTab === "active" && (
        <div className="mine-active-dock" aria-label="Active round entries">
          {walletStatus}
          {(() => {
            const visibleSessions = sessions.filter(
              (s) =>
                s.status !== "closed" &&
                s.status !== "completed" &&
                s.status !== "cancelled",
            );
            if (visibleSessions.length === 0) return null;
            return (
              <div
                className="wrx-session-ticker-stack"
                aria-label="Live session progress"
              >
                {visibleSessions.map((sess) => {
                  const totalRounds = Math.max(
                    1,
                    sess.roundsCount ??
                      (sess.selectedSlots?.length || sess.roundsPlayed || 1),
                  );
                  const doneRounds = Math.min(
                    totalRounds,
                    Math.max(0, sess.roundsPlayed ?? 0),
                  );
                  const pct = Math.min(
                    100,
                    Math.round((doneRounds / totalRounds) * 100),
                  );
                  const remRounds = Math.max(0, totalRounds - doneRounds);
                  const estFinishMs = Date.now() + remRounds * 600_000;
                  const estD = new Date(estFinishMs);
                  const estHm = `${String(estD.getHours()).padStart(2, "0")}:${String(estD.getMinutes()).padStart(2, "0")}`;
                  const unclaimedSessionSol = sess.sessionRef
                    ? claimItems.reduce(
                        (s, c) =>
                          c.sessionRef === sess.sessionRef
                            ? s +
                              (!c.solClaimed
                                ? Number(c.solLamports) / 1e9
                                : 0) +
                              (!c.btcClaimed
                                ? Number(c.escapeSolLamports ?? 0) / 1e9
                                : 0)
                            : s,
                        0,
                      )
                    : 0;
                  const entitledSol =
                    sess.totalClaimedSol + unclaimedSessionSol;
                  const retainedPct =
                    sess.totalCommittedSol > 0
                      ? Math.round(
                          (entitledSol / sess.totalCommittedSol) * 1000,
                        ) / 10
                      : null;
                  const meta = resolveSessionStateMeta(sess.status);
                  const isStopped =
                    sess.status === "stopped" || sess.status === "paused";
                  const fundingMessage = fundingNotice(sess, currentSlot);
                  const held =
                    sess.status === "active" &&
                    sess.fundingHold?.roundSlot === currentSlot;
                  const isTopUpOpen = !held && tickerDepositId === sess.id;
                  const topUpVal = tickerDeposits[sess.id] ?? "0.05";
                  const parsedTopUp = Number(topUpVal);
                  const validTopUp =
                    Number.isFinite(parsedTopUp) && parsedTopUp > 0;
                  return (
                    <div
                      key={sess.id}
                      className="wrx-session-ticker"
                      data-session-ticker={sess.id}
                    >
                      <div className="wrx-session-ticker-top">
                        <span className="wrx-session-ticker-name">
                          <ActionGlyph
                            kind={meta.icon}
                            tone={meta.tone}
                            size={12}
                          />
                          <strong>
                            {sess.strategyId || "Session"} #
                            {shortSessionRef(sess.id, sess.sessionRef)}
                          </strong>
                          {sess.lastPipelineBranch && (
                            <span className="wrx-session-branch-pill">
                              {sess.lastPipelineBranch}
                            </span>
                          )}
                        </span>
                        <span className="wrx-session-ticker-stats">
                          <b>
                            {doneRounds}/{totalRounds} rounds
                          </b>
                          {sess.totalClaimedSat > 0 && (
                            <span className="is-ok">
                              +{formatSatFloat(sess.totalClaimedSat)} WENSAT
                            </span>
                          )}
                          {retainedPct !== null && (
                            <span>{retainedPct.toFixed(1)}% retained</span>
                          )}
                          {!held && (
                            <span title="Estimated session completion time">
                              Est. {estHm}
                            </span>
                          )}
                        </span>
                        <span className="wrx-session-ticker-actions">
                          {isStopped ? (
                            <button
                              type="button"
                              className="wrx-mini-cta"
                              disabled={busy}
                              title="Close stopped session and return remaining SOL"
                              onClick={() => onCloseSession(sess.id)}
                            >
                              Close
                            </button>
                          ) : isTopUpOpen ? (
                            <span className="wrx-session-ticker-topup">
                              <input
                                name={`tickerDeposit-${sess.id}`}
                                aria-label={`Deposit SOL to session ${sess.id}`}
                                inputMode="decimal"
                                value={topUpVal}
                                disabled={busy || depositBlocked}
                                onChange={(e) =>
                                  setTickerDeposits((prev) => ({
                                    ...prev,
                                    [sess.id]: e.target.value,
                                  }))
                                }
                              />
                              <button
                                type="button"
                                className="wrx-mini-cta is-claim"
                                disabled={busy || depositBlocked || !validTopUp}
                                onClick={() => {
                                  if (!validTopUp) return;
                                  onDepositSession(sess.id, parsedTopUp);
                                  setTickerDepositId(null);
                                }}
                              >
                                Deposit
                              </button>
                              <button
                                type="button"
                                className="wrx-mini-cta"
                                aria-label="Close"
                                onClick={() => setTickerDepositId(null)}
                              >
                                ×
                              </button>
                            </span>
                          ) : (
                            <>
                              {!held && (
                                <button
                                  type="button"
                                  className="wrx-mini-cta"
                                  disabled={busy || depositBlocked}
                                  title={
                                    depositBlocked
                                      ? "Deposits are paused while the protocol is paused, draining, or in wind-down"
                                      : undefined
                                  }
                                  onClick={() => setTickerDepositId(sess.id)}
                                >
                                  + Top up
                                </button>
                              )}{" "}
                              <button
                                type="button"
                                className="wrx-mini-cta"
                                disabled={busy}
                                onClick={() => onStopSession(sess.id)}
                              >
                                Stop
                              </button>
                            </>
                          )}
                        </span>
                      </div>
                      {fundingMessage && (
                        <small role="status">
                          {fundingMessage}
                          {held
                            ? " · Auto-recheck until cutoff. Fund this wallet to resume."
                            : ""}
                        </small>
                      )}
                      <div
                        className="wrx-session-ticker-bar"
                        role="progressbar"
                        aria-valuenow={pct}
                        aria-valuemin={0}
                        aria-valuemax={100}
                      >
                        <span style={{ width: `${Math.max(4, pct)}%` }} />
                      </div>
                    </div>
                  );
                })}
              </div>
            );
          })()}
          {livePositions.length > 0 && (
            <div
              className="wrx-positions-box"
              aria-label="Live and pending positions"
            >
              <div className="wrx-positions-head">
                <span className="wrx-positions-title">
                  Positions
                  <em className="wrx-tab-count">{livePositions.length}</em>
                </span>
                {claimMode === "manual" && hasAnyUnclaimedInPositions && (
                  <button
                    type="button"
                    className="wrx-mini-cta is-claim"
                    disabled={busy}
                    onClick={() => onClaimAll()}
                  >
                    Claim all
                  </button>
                )}
              </div>
              <div className="mine-table-scroll">
                <table className="mine-table wrx-entry-table wrx-positions-table">
                  <thead>
                    <tr>
                      <th>Round</th>
                      <th>Open → Mark</th>
                      <th>Size</th>
                      <th>Ranges</th>
                      <th>Return</th>
                      <th>Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {livePositions.map((pos) => (
                      <tr
                        key={pos.slot}
                        data-round-slot={pos.slot}
                        className={
                          highlightedSlot === pos.slot
                            ? "is-highlighted"
                            : viewedSlot === pos.slot
                              ? "is-selected"
                              : undefined
                        }
                      >
                        <th scope="row">
                          <span className="wrx-pos-slot-cell">
                            <i
                              className={`wrx-pos-dot is-${pos.tone}`}
                              aria-hidden="true"
                            />
                            <button
                              type="button"
                              className="wrx-slot-focus-btn"
                              onClick={() => {
                                setFocusedSlot(pos.slot);
                                const pr = protocolRounds.find(
                                  (r) => r.roundSlot === pos.slot,
                                );
                                if (
                                  pr?.winningRange != null &&
                                  RANGE_LABELS[pr.winningRange] &&
                                  pr.openPriceUsd &&
                                  pr.closePriceUsd &&
                                  onInspectMarketRound
                                ) {
                                  onInspectMarketRound({
                                    roundSlot: pr.roundSlot,
                                    startSec: pr.start,
                                    endSec: pr.start
                                      ? pr.start + 600
                                      : undefined,
                                    openPriceUsd: pr.openPriceUsd,
                                    closePriceUsd: pr.closePriceUsd,
                                    moveBps: pr.moveBps,
                                    winningRange: pr.winningRange,
                                    code:
                                      pr.code || RANGE_LABELS[pr.winningRange],
                                    settledAt: pr.settledAt,
                                  });
                                }
                              }}
                              title={`Focus round #${pos.slot} on chart`}
                            >
                              #{pos.slot}
                            </button>
                            <span className={`wrx-pos-status is-${pos.tone}`}>
                              {pos.statusLabel}
                            </span>
                          </span>
                        </th>
                        <td>
                          {pos.openPrice && pos.markPrice ? (
                            <span className="wrx-pos-price-cell">
                              <span>
                                ${pos.openPrice.toFixed(0)} → $
                                {pos.markPrice.toFixed(0)}
                              </span>
                              {typeof pos.moveBps === "number" && (
                                <em
                                  style={{
                                    color:
                                      pos.hitRange !== null
                                        ? RANGE_SPECTRUM_COLORS[pos.hitRange]
                                        : undefined,
                                  }}
                                >
                                  {pos.moveBps >= 0 ? "+" : ""}
                                  {(pos.moveBps / 100).toFixed(2)}%
                                </em>
                              )}
                            </span>
                          ) : (
                            <span className="wrx-pos-clock">
                              {pos.kind === "queued"
                                ? "Awaiting open"
                                : pos.kind === "settling"
                                  ? "Awaiting result"
                                  : pos.kind === "live"
                                    ? "Awaiting price"
                                    : "Settled"}
                            </span>
                          )}
                        </td>
                        <td>{formatSolFloat(pos.committedSol)} SOL</td>
                        <td>
                          <span className="wrx-pos-rng-list">
                            {pos.ranges.map((r) => {
                              const isQueued = pos.kind === "queued";
                              const isLive = pos.kind === "live";
                              const hasOutcome =
                                !isQueued && pos.hitRange !== null;
                              const isWin = hasOutcome && pos.hitRange === r;
                              const isLoss = hasOutcome && pos.hitRange !== r;
                              const pillTitle = !hasOutcome
                                ? isQueued
                                  ? `Range ${RANGE_LABELS[r]} (queued)`
                                  : `Range ${RANGE_LABELS[r]}`
                                : isLive
                                  ? isWin
                                    ? `Range ${RANGE_LABELS[r]} in range (winning)`
                                    : `Range ${RANGE_LABELS[r]} out of range (currently Range ${RANGE_LABELS[pos.hitRange!]})`
                                  : isWin
                                    ? `Range ${RANGE_LABELS[r]} won`
                                    : `Range ${RANGE_LABELS[r]} lost (Range ${RANGE_LABELS[pos.hitRange!]} won)`;
                              return (
                                <span
                                  key={r}
                                  className={`wrx-pos-rng-pill${isWin ? " is-win" : isLoss ? " is-loss" : ""}`}
                                  style={
                                    hasOutcome
                                      ? undefined
                                      : { color: RANGE_SPECTRUM_COLORS[r] }
                                  }
                                  title={pillTitle}
                                  aria-label={pillTitle}
                                >
                                  {RANGE_LABELS[r]}
                                </span>
                              );
                            })}
                          </span>
                        </td>
                        <td>
                          <span className="wrx-pos-ret-cell">
                            <b>
                              {pos.estimatedReturn
                                ? "~" + pos.estimatedReturn + " SOL"
                                : pos.returnSol !== undefined
                                  ? `${formatSolFloat(pos.returnSol)} SOL`
                                  : "—"}
                            </b>
                            {pos.satAwarded !== undefined &&
                              pos.satAwarded > 0 && (
                                <small className="mine-pnl-pos">
                                  +{formatSatFloat(pos.satAwarded)} WENSAT
                                </small>
                              )}
                          </span>
                        </td>
                        <td>
                          <span className="wrx-past-row-actions">
                            <button
                              type="button"
                              className="wrx-icon-btn wrx-focus-btn"
                              aria-label={t("Focus round on chart")}
                              title={t("Focus round on chart")}
                              onClick={() => {
                                setFocusedSlot(pos.slot);
                                const pr = protoRoundBySlot.get(pos.slot);
                                if (
                                  pr?.winningRange != null &&
                                  RANGE_LABELS[pr.winningRange] &&
                                  pr.openPriceUsd &&
                                  pr.closePriceUsd &&
                                  onInspectMarketRound
                                ) {
                                  onInspectMarketRound({
                                    roundSlot: pr.roundSlot,
                                    startSec: pr.start,
                                    endSec: pr.start
                                      ? pr.start + 600
                                      : undefined,
                                    openPriceUsd: pr.openPriceUsd,
                                    closePriceUsd: pr.closePriceUsd,
                                    moveBps: pr.moveBps,
                                    winningRange: pr.winningRange,
                                    code:
                                      pr.code || RANGE_LABELS[pr.winningRange],
                                    settledAt: pr.settledAt,
                                  });
                                } else {
                                  onInspectUserRound?.(pos.slot);
                                }
                              }}
                            >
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
                                <circle cx="12" cy="12" r="7" />
                                <circle cx="12" cy="12" r="2" />
                                <path d="M12 2v3M12 19v3M2 12h3M19 12h3" />
                              </svg>
                            </button>
                            {claimMode === "manual" &&
                              pos.kind === "unclaimed" &&
                              onClaimWinRound && (
                                <button
                                  type="button"
                                  className="wrx-table-cta is-claim"
                                  disabled={busy}
                                  onClick={() => onClaimWinRound(pos.slot)}
                                >
                                  Claim →
                                </button>
                              )}
                            {pos.weightsBps &&
                              (onClonePosition || onLoadCurveWeights) && (
                                <button
                                  type="button"
                                  className="wrx-table-cta"
                                  title="Clone curve and size into composer"
                                  onClick={() => {
                                    if (onClonePosition) {
                                      onClonePosition(
                                        pos.weightsBps!,
                                        pos.committedSol > 0
                                          ? formatSolFloat(pos.committedSol)
                                          : undefined,
                                      );
                                    } else {
                                      onLoadCurveWeights?.(pos.weightsBps!);
                                    }
                                  }}
                                >
                                  ↺
                                </button>
                              )}
                          </span>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          )}
          {activeRangeStatus && (
            <div
              className={`mine-active-live-status${activeRangeStatus.queued ? " is-queued" : activeRangeStatus.inMoney ? " is-winning" : activeRangeStatus.hasAnyKnown ? " is-losing" : ""}`}
            >
              <i
                className="mine-active-live-dot"
                style={{
                  background: activeRangeStatus.queued
                    ? "var(--wt-gold, #D4A24C)"
                    : activeRangeStatus.inMoney
                      ? "var(--wt-ok)"
                      : activeRangeStatus.hasAnyKnown
                        ? "var(--wt-danger)"
                        : RANGE_SPECTRUM_COLORS[activeRangeStatus.liveRange],
                }}
                aria-hidden="true"
              />
              <span>
                {activeRangeStatus.moveText
                  ? `${activeRangeStatus.text} (${activeRangeStatus.moveText})`
                  : activeRangeStatus.text}
              </span>
            </div>
          )}

          {receipt && (
            <MineRoundReceipt
              round={receipt}
              walletLabel={walletLabel}
              walletId={selectedWalletId}
              portfolio={portfolio}
            />
          )}
          {activeEntries.length > 0 && (
            <div className="mine-table-scroll" tabIndex={0}>
              <table className="mine-table" aria-label="Active round entries">
                <thead>
                  <tr>
                    <th>Range</th>
                    <th>Committed (SOL)</th>
                    <th>Stage</th>
                    <th>SOL returned</th>
                    <th>WENSAT</th>
                    {hasEntryBtc && <th>BTC</th>}
                  </tr>
                </thead>
                <tbody>
                  {activeEntries.map((entry) => {
                    const isLiveMatch =
                      isViewingLiveRace &&
                      hasLiveMove &&
                      entry.selection !== null &&
                      entry.selection === liveRange;
                    const rangeLabel =
                      entry.selection !== null
                        ? (RANGE_LABELS[entry.selection] ?? "C")
                        : "Sealed";
                    const stageLabel = entry.settled
                      ? "Settled"
                      : entry.revealed
                        ? "Revealed"
                        : viewedSettled
                          ? "Not revealed"
                          : "Committed";
                    return (
                      <tr
                        key={entry.key}
                        className={isLiveMatch ? "is-live-winning" : undefined}
                      >
                        <th scope="row">
                          {isLiveMatch && (
                            <i
                              className="wrx-active-range-dot"
                              aria-hidden="true"
                            />
                          )}
                          <strong
                            style={{
                              color:
                                entry.selection !== null
                                  ? RANGE_TEXT[entry.selection]
                                  : "var(--wt-text)",
                            }}
                          >
                            {rangeLabel}
                          </strong>
                        </th>
                        <td
                          title={exactTip(
                            entry.amountLamports.toString(),
                            9,
                            "SOL",
                          )}
                        >
                          {formatRetailAmount(entry.amountLamports, 9)}
                        </td>
                        <td>{stageLabel}</td>
                        <td
                          title={
                            entry.settled
                              ? exactTip(
                                  entry.solReturnLamports.toString(),
                                  9,
                                  "SOL",
                                )
                              : undefined
                          }
                        >
                          {entry.settled
                            ? formatSolHuman(entry.solReturnLamports.toString())
                            : "—"}
                        </td>
                        <td
                          title={
                            entry.settled
                              ? exactTip(
                                  (entry.satAtoms > 0n
                                    ? entry.satAtoms
                                    : entry.vestedSatAtoms
                                  ).toString(),
                                  9,
                                  "WENSAT",
                                )
                              : undefined
                          }
                        >
                          {entry.settled
                            ? entry.claimItem &&
                              entry.satAtoms > 0n &&
                              entry.vestedSatAtoms < entry.satAtoms
                              ? `${formatSatHuman(entry.vestedSatAtoms.toString())}/${formatSatHuman(entry.satAtoms.toString())}`
                              : formatSatHuman(
                                  (entry.satAtoms > 0n
                                    ? entry.satAtoms
                                    : entry.vestedSatAtoms
                                  ).toString(),
                                )
                            : "—"}
                        </td>
                        {hasEntryBtc && (
                          <td
                            title={
                              entry.settled
                                ? entry.escapeSolLamports > 0n &&
                                  entry.btcAtoms === 0n
                                  ? exactTip(
                                      entry.escapeSolLamports.toString(),
                                      9,
                                      "SOL",
                                    )
                                  : exactTip(
                                      entry.btcAtoms.toString(),
                                      8,
                                      "BTC",
                                    )
                                : undefined
                            }
                          >
                            {entry.settled
                              ? entry.partialDualEscape &&
                                entry.btcAtoms > 0n &&
                                entry.escapeSolLamports > 0n
                                ? `${formatBtcHuman(entry.btcAtoms.toString())} + ${formatSolHuman(entry.escapeSolLamports.toString())} SOL`
                                : entry.escapeSolLamports > 0n &&
                                    entry.btcAtoms === 0n
                                  ? `${formatSolHuman(entry.escapeSolLamports.toString())} SOL`
                                  : entry.solEscape && entry.btcAtoms === 0n
                                    ? `${formatSolHuman(entry.solReturnLamports.toString())} SOL`
                                    : entry.btcAtoms === 0n &&
                                        !entry.btcClaimed &&
                                        entry.exact
                                      ? "Converting…"
                                      : formatBtcHuman(
                                          entry.btcAtoms.toString(),
                                        )
                              : "—"}
                          </td>
                        )}
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}

          {sessions.length > 0 && (
            <MineSessionsTable
              sessions={sessions}
              currentSlot={currentSlot}
              busy={busy}
              depositBlocked={depositBlocked}
              compact={true}
              hideHeading={true}
              onDepositSession={onDepositSession}
              onStopSession={onStopSession}
              onCloseSession={onCloseSession}
            />
          )}

          {!selectedWalletId ? (
            <div className="mine-empty-row wrx-claims-empty">
              <span>
                {viewedSlot > 0 || currentSlot > 0
                  ? `No entries in Round #${viewedSlot > 0 ? viewedSlot : currentSlot} yet.`
                  : "No entries in the current round yet."}
              </span>
              {onAddWallet && (
                <button
                  type="button"
                  className="mine-link-btn"
                  onClick={onAddWallet}
                >
                  + Add Wallet
                </button>
              )}
            </div>
          ) : !round ? (
            <div className="mine-empty-row">
              <span>Round telemetry unavailable.</span>
              {onRefresh && (
                <button
                  type="button"
                  className="mine-link-btn"
                  disabled={busy}
                  onClick={onRefresh}
                >
                  Load round
                </button>
              )}
            </div>
          ) : receipt && !receipt.hasUnclaimed ? null : activeEntries.length ===
              0 && activeSessions.length === 0 ? (
            <div className="mine-empty-row">
              <span>
                No entries in Round {viewedSlot > 0 ? viewedSlot : "—"} yet.
              </span>
              {pastRounds.length > 0 ? (
                <button
                  type="button"
                  className="mine-link-btn"
                  onClick={() => {
                    setFocusedSlot(pastRounds[0].roundSlot);
                    onTabChange("active");
                  }}
                >
                  Last #{pastRounds[0].roundSlot} →
                </button>
              ) : (
                <button
                  type="button"
                  className="mine-link-btn"
                  onClick={() =>
                    onTabChange(history.length > 0 ? "activity" : "rounds")
                  }
                >
                  View history →
                </button>
              )}
            </div>
          ) : activeEntries.length > 0 ? (
            <div className="wrx-user-actions">
              {phase === "REVEAL" && !isPinnedRound && onRevealRound && (
                <button
                  type="button"
                  className="wrx-primary"
                  disabled={busy || !hasUnrevealedDirect}
                  onClick={onRevealRound}
                >
                  Review reveal
                </button>
              )}
              {phase === "COMMIT" && !isPinnedRound && (
                <span>Entries committed</span>
              )}
              {claimMode === "manual" && viewedSettled && (
                <>
                  <button
                    type="button"
                    disabled={busy || !canClaimViewedSol}
                    onClick={() =>
                      onClaimAsset(
                        "sol",
                        activeEntries.find(
                          (e) =>
                            e.claimItem && itemHasUnclaimedSol(e.claimItem),
                        )?.claimItem,
                      )
                    }
                  >
                    Claim SOL
                  </button>
                  <button
                    type="button"
                    className="wrx-primary"
                    disabled={busy || !canClaimViewedSat}
                    onClick={() =>
                      onClaimAsset(
                        "sat",
                        activeEntries.find(
                          (e) =>
                            e.claimItem && itemHasUnclaimedSat(e.claimItem),
                        )?.claimItem,
                      )
                    }
                  >
                    Claim WENSAT
                  </button>
                  {canClaimViewedBtc &&
                    (() => {
                      const targetBtc = activeEntries.find(
                        (e) => e.claimItem && itemHasUnclaimedBtc(e.claimItem),
                      )?.claimItem;
                      const label =
                        targetBtc?.solEscape &&
                        bigStr(targetBtc.btcAtoms) === 0n
                          ? "Claim SOL"
                          : "Claim BTC";
                      return (
                        <button
                          type="button"
                          className="wrx-primary"
                          disabled={busy}
                          onClick={() => onClaimAsset("btc", targetBtc)}
                        >
                          {label}
                        </button>
                      );
                    })()}
                  <button
                    type="button"
                    className="mine-link-btn"
                    onClick={() => onNavigateSub("portfolio")}
                  >
                    Portfolio
                  </button>
                </>
              )}
            </div>
          ) : null}
        </div>
      )}

      {activeTab === "rounds" && (
        <div className="mine-table-scroll" aria-label="Past rounds">
          <div className="mine-history-tools">
            <strong>{walletLabel}</strong>
            <div
              className="wrx-proto-toggle"
              role="group"
              aria-label="Filter history"
            >
              {["All", "Unclaimed", "Wins"].map((f) => (
                <button
                  key={f}
                  type="button"
                  aria-pressed={filter === f}
                  onClick={() => setFilter(f)}
                >
                  {f}
                </button>
              ))}
            </div>
            <input
              type="search"
              inputMode="numeric"
              placeholder="# Round"
              aria-label="Search wallet rounds"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </div>
          {!selectedWalletId ? (
            <p className="wrx-muted-line">
              Select a wallet to view your settled rounds.
            </p>
          ) : pastRounds.length === 0 ? (
            <p className="wrx-muted-line">
              No settled rounds for this wallet yet.
            </p>
          ) : (
            <table className="mine-table" aria-label="Past rounds">
              {!filtered.length && (
                <caption>No rounds match this filter.</caption>
              )}
              <thead>
                <tr>
                  <th>Round</th>
                  <th>Committed</th>
                  <th>Before fees</th>
                  <th>WENSAT</th>
                  <th>BTC</th>
                  <th>Action</th>
                </tr>
              </thead>
              <tbody>
                {filtered.map((pr) => {
                  const net = pr.solReturnLamports - pr.committedLamports;
                  const netAbs = (net < 0n ? -net : net).toString();
                  const netCls =
                    net > 0n
                      ? "mine-pnl-pos"
                      : net < 0n
                        ? "mine-pnl-neg"
                        : "mine-pnl-flat";
                  const netText =
                    net === 0n
                      ? "0"
                      : `${net > 0n ? "+" : "−"}${formatRetailAmount(netAbs, 9)} SOL`;
                  const isSelected = viewedSlot === pr.roundSlot;
                  return (
                    <tr
                      key={pr.roundSlot}
                      ref={receiptVisibility(
                        pr.archive,
                        "rounds",
                        portfolio?.walletId,
                      )}
                      data-round-slot={pr.roundSlot}
                      className={
                        highlightedSlot === pr.roundSlot
                          ? "is-highlighted"
                          : isSelected
                            ? "is-selected"
                            : undefined
                      }
                    >
                      <th scope="row">
                        <button
                          type="button"
                          className="wrx-slot-focus-btn"
                          title={`Focus round #${pr.roundSlot} on chart`}
                          onClick={() => {
                            setFocusedSlot(pr.roundSlot);
                            const mr = protoRoundBySlot.get(pr.roundSlot);
                            if (
                              mr?.winningRange != null &&
                              RANGE_LABELS[mr.winningRange] &&
                              mr.openPriceUsd &&
                              mr.closePriceUsd &&
                              onInspectMarketRound
                            ) {
                              onInspectMarketRound({
                                roundSlot: mr.roundSlot,
                                startSec: mr.start,
                                endSec: mr.start ? mr.start + 600 : undefined,
                                openPriceUsd: mr.openPriceUsd,
                                closePriceUsd: mr.closePriceUsd,
                                moveBps: mr.moveBps,
                                winningRange: mr.winningRange,
                                code: mr.code || RANGE_LABELS[mr.winningRange],
                                settledAt: mr.settledAt,
                              });
                            } else {
                              onInspectUserRound?.(pr.roundSlot);
                            }
                          }}
                        >
                          #{pr.roundSlot}
                        </button>
                      </th>
                      <td
                        title={exactTip(
                          pr.committedLamports.toString(),
                          9,
                          "SOL",
                        )}
                      >
                        {formatSolHuman(pr.committedLamports.toString())} SOL
                      </td>
                      <td
                        className={netCls}
                        title={`Returned ${formatRetailAmount(pr.solReturnLamports, 9) ?? "0"} SOL${bigStr(pr.archive?.fallbackPaidLamports) > 0n ? " including " + formatRetailAmount(pr.archive!.fallbackPaidLamports!, 9) + " SOL fallback" : ""}`}
                      >
                        {netText}
                      </td>
                      <td
                        title={exactTip(
                          pr.satAwardedAtoms.toString(),
                          9,
                          "WENSAT",
                        )}
                      >
                        {formatSatHuman(pr.satAwardedAtoms.toString())}
                      </td>
                      <td
                        title={exactTip(
                          pr.btcAcquiredAtoms.toString(),
                          8,
                          "BTC",
                        )}
                      >
                        {pr.btcAcquiredAtoms > 0n
                          ? formatBtcHuman(pr.btcAcquiredAtoms.toString())
                          : "—"}
                      </td>
                      <td>
                        <div className="wrx-past-row-actions">
                          <button
                            type="button"
                            className="wrx-table-cta"
                            aria-label={`Details for #${pr.roundSlot}`}
                            onClick={() => {
                              setFocusedSlot(pr.roundSlot);
                              onTabChange("active");
                            }}
                          >
                            Details
                          </button>
                          {claimMode === "manual" &&
                            pr.hasUnclaimed &&
                            onClaimWinRound && (
                              <button
                                type="button"
                                className="wrx-table-cta is-claim"
                                disabled={busy}
                                aria-label={`Claim #${pr.roundSlot} · ${walletLabel || selectedWalletId}`}
                                onClick={() => onClaimWinRound(pr.roundSlot)}
                              >
                                Claim
                              </button>
                            )}
                          <button
                            type="button"
                            className="wrx-icon-btn wrx-replay-btn"
                            title={`Load #${pr.roundSlot} allocation into Mine`}
                            aria-label={`Re-mine Round #${pr.roundSlot} curve`}
                            onClick={() => {
                              const amtStr =
                                pr.committedLamports > 0n
                                  ? formatRetailAmount(
                                      pr.committedLamports,
                                      9,
                                    )?.replaceAll(",", "")
                                  : undefined;
                              if (onClonePosition && pr.curveWeights) {
                                onClonePosition(pr.curveWeights, amtStr);
                              } else if (
                                onLoadCurveWeights &&
                                pr.curveWeights
                              ) {
                                onLoadCurveWeights(pr.curveWeights);
                              } else {
                                onLoadCurveFromSlot(pr.primarySelection);
                              }
                            }}
                          >
                            <ReplayIcon />
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
        </div>
      )}

      {activeTab === "journal" && (
        <div className="mine-round-journal-wrap">
          {!selectedWalletId ? (
            <p className="wrx-muted-line">
              Select a wallet to view your trading journal.
            </p>
          ) : (
            <Suspense fallback={<p className="wrx-muted-line">Loading…</p>}>
              <MineAccounting
                portfolio={portfolio}
                walletId={selectedWalletId}
              />
              {portfolio && (
                <ExecutionJournal
                  key={selectedWalletId}
                  portfolio={portfolio}
                  label={walletLabel || selectedWalletId}
                  open={(slot) => {
                    setLogSlot(String(slot));
                    onTabChange("activity");
                  }}
                />
              )}
              <MineTradingJournal
                key={noteOwner}
                onWalletOverview={onWalletOverview}
                rounds={journalRoundInputs(pastRounds, protoRoundBySlot)}
                epochSec={stats?.epoch ?? null}
                sessions={journalSessionInputs(sessions)}
                notes={roundNotes}
                tagsBySlot={roundTags}
                onSaveNote={handleSaveRoundNote}
                onSyncArchive={onSyncArchive}
                syncingArchive={syncingArchive}
                onOpenRound={(slot) => {
                  onInspectUserRound?.(slot);
                  setFocusedSlot(slot);
                  onTabChange("active");
                }}
              />
            </Suspense>
          )}
        </div>
      )}

      {activeTab === "activity" && (
        <div className="mine-table-scroll" aria-label="Activity">
          <div className="wrx-activity-header">
            <h2>{walletLabel} · Wallet log</h2>
            <input
              aria-label="Filter log by round"
              type="search"
              inputMode="numeric"
              className="mine-log-search"
              placeholder="# Round"
              value={logSlot}
              onChange={(e) => setLogSlot(e.target.value)}
            />
            {portfolio?.walletPublicKey && (
              <a
                className="wrx-icon-btn"
                href={`https://solscan.io/account/${encodeURIComponent(portfolio.walletPublicKey)}${solscanCluster}`}
                target="_blank"
                rel="noreferrer"
                aria-label="Solscan"
                title="Solscan"
              >
                <ExtLinkIcon />
              </a>
            )}
          </div>
          {!selectedWalletId ? (
            <p className="wrx-muted-line">
              Select a wallet to view mining transactions.
            </p>
          ) : history.length === 0 ? (
            <p className="wrx-muted-line">
              No mining transactions recorded yet.
            </p>
          ) : (
            <table className="mine-table" aria-label="Mining activity log">
              <thead>
                <tr>
                  <th>Time</th>
                  <th>Action</th>
                  <th>Round</th>
                  <th>Status</th>
                  <th>Transaction</th>
                </tr>
              </thead>
              <tbody>
                {history
                  .filter(
                    (h) =>
                      !logSlot.trim() ||
                      String(h.roundSlot) === logSlot.trim().replace(/^#/, ""),
                  )
                  .map((h) => {
                    const st = humanizeStatus(h.status);
                    const opMeta = resolveOperationMeta(h.kind);
                    const txMeta = resolveTxStatusMeta(
                      h.status,
                      undefined,
                      st.isFail,
                    );
                    return (
                      <tr key={h.id}>
                        <th scope="row">{formatTxDateTime(h.createdAt)}</th>
                        <td>
                          <span className="wrx-act-cell">
                            <ActionGlyph
                              kind={opMeta.icon}
                              tone={opMeta.tone}
                              size={12}
                            />
                            <span>
                              {h.autoClaim && h.status === "confirmed"
                                ? "Auto-claimed"
                                : humanizeAction(h.kind)}
                            </span>
                            <ActivityAmount entry={h} />
                          </span>
                        </td>
                        <td>
                          {h.roundSlot > 0 ? `#${h.roundSlot}` : "—"}
                          {h.miningTaskId && (
                            <small title={h.miningTaskId}>
                              {" "}
                              · {h.miningTaskId.slice(-10)}
                            </small>
                          )}
                        </td>
                        <td>
                          <span
                            className={`wrx-tx-status ${st.isFail ? "is-fail" : "is-ok"}`}
                          >
                            <ActionGlyph
                              kind={txMeta.icon}
                              tone={txMeta.tone}
                              size={11}
                            />
                            {st.label}
                          </span>
                        </td>
                        <td className="f-mono">
                          {h.txSignature ? (
                            <a
                              href={`https://solscan.io/tx/${encodeURIComponent(h.txSignature)}${solscanCluster}`}
                              target="_blank"
                              rel="noreferrer"
                            >
                              {shortSig6(h.txSignature)} ↗
                            </a>
                          ) : (
                            "—"
                          )}
                        </td>
                      </tr>
                    );
                  })}
              </tbody>
            </table>
          )}
        </div>
      )}

      {activeTab === "market" && (
        <div
          className="mine-proto-wrap wrx-proto-panel is-compact-tape"
          aria-label="Global settled rounds"
        >
          <div className="mine-tape-head wrx-tape-head">
            <span className="mine-tape-summary wrx-tape-summary">
              <span>
                24h{" "}
                <b>
                  {formatSolFloat(tapeKpis.totalSol, { compact: true })} SOL
                </b>
              </span>
              <i aria-hidden="true">·</i>
              <span>
                Win <b>{tapeKpis.avgCrowdWin.toFixed(1)}%</b>
              </span>
              <i aria-hidden="true">·</i>
              <span>
                BTC <b>{formatBtcFloat(tapeKpis.minerBtc24h)}</b>
              </span>
            </span>
            <button
              type="button"
              className="wrx-mini-link mine-link-btn"
              onClick={() => onNavigateSub("assets")}
            >
              Assets &amp; Leaderboard ↗
            </button>
          </div>

          <div className="mine-history-tools">
            <input
              aria-label="Search market rounds"
              type="search"
              inputMode="numeric"
              value={marketQuery}
              placeholder="# Round"
              onChange={(e) => setMarketQuery(e.target.value)}
            />
            <div
              className="wrx-proto-toggle"
              role="group"
              aria-label="Winning range"
            >
              {["", ...RANGE_LABELS].map((code) => (
                <button
                  type="button"
                  key={code}
                  aria-pressed={code === marketRange}
                  onClick={() => setMarketRange(code)}
                >
                  {code || "All"}
                </button>
              ))}
            </div>
          </div>
          {visibleTapeRounds.length === 0 ? (
            <p className="wrx-muted-line">
              {protocolRounds.length
                ? "No matching market rounds."
                : "No settled rounds indexed yet."}
            </p>
          ) : (
            <div className="mine-table-scroll">
              <table
                className="mine-table wrx-tape-table"
                aria-label="Market tape settled rounds"
              >
                <thead>
                  <tr>
                    <th>Round</th>
                    <th>Time</th>
                    <th>Win</th>
                    <th>Move</th>
                    <th>Pool</th>
                    <th>Miners</th>
                    <th>WENSAT</th>
                  </tr>
                </thead>
                <tbody>
                  {visibleTapeRounds.map((r) => {
                    const isSelected = inspectedRoundSlot === r.roundSlot;
                    const streakMatch = streakBySlot.get(r.roundSlot);
                    const winIdx =
                      r.winningRange ?? streakMatch?.winningRange ?? -1;
                    const accent = RANGE_SPECTRUM_COLORS[winIdx] ?? "#6F7889";
                    const textAccent =
                      winIdx === 2 ? "var(--wt-text-2)" : accent;
                    const startSec =
                      r.settledAt > 600 ? r.settledAt - 600 : r.settledAt;
                    return (
                      <tr
                        key={r.roundSlot}
                        className={`mine-tape-row wrx-lb-round-row${isSelected ? " is-selected" : ""}`}
                        title={`Inspect Round #${r.roundSlot} on chart`}
                        onClick={() => {
                          if (!onInspectMarketRound || !RANGE_LABELS[winIdx])
                            return;
                          if (isSelected) {
                            onInspectMarketRound(null);
                            return;
                          }
                          onInspectMarketRound({
                            roundSlot: r.roundSlot,
                            startSec,
                            endSec: r.settledAt || startSec + 600,
                            openPriceUsd: streakMatch?.openPriceUsd,
                            closePriceUsd: streakMatch?.closePriceUsd,
                            moveBps: r.moveBps,
                            winningRange: winIdx,
                            code: r.code || RANGE_LABELS[winIdx],
                            settledAt: r.settledAt || streakMatch?.settledAt,
                          });
                        }}
                      >
                        <th scope="row">
                          <button
                            type="button"
                            className="wrx-slot-focus-btn"
                            disabled={!RANGE_LABELS[winIdx]}
                            aria-pressed={isSelected}
                          >
                            #{r.roundSlot}
                          </button>
                        </th>
                        <td>{formatHmSec(startSec)}</td>
                        <td>
                          <span
                            className="wrx-proto-win-badge"
                            style={{
                              color: textAccent,
                              borderColor: `${accent}55`,
                              background: `${accent}18`,
                            }}
                          >
                            {r.code || RANGE_LABELS[winIdx] || "—"}
                          </span>
                        </td>
                        <td style={{ color: textAccent }}>
                          {r.moveBps >= 0 ? "+" : ""}
                          {(r.moveBps / 100).toFixed(2)}%
                        </td>
                        <td>
                          {formatSolFloat(r.poolSol, { compact: true })} SOL
                        </td>
                        <td>{r.minerCount}</td>
                        <td>{formatSatFloat(r.minerSat, { compact: true })}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      {busy && (
        <p role="status" className="wrx-muted-line">
          Confirming…
        </p>
      )}
      {error && (
        <p role="alert" className="wrx-error">
          {error}
        </p>
      )}

      {lookupOpen && (
        <Dialog
          title="Look up a round"
          className="mine-dialog"
          onClose={() => setLookupOpen(false)}
        >
          <div className="wrx-lookup-modal">
            <div className="wrx-round-stepper">
              <button
                type="button"
                disabled={busy || viewedSlot <= 0}
                onClick={() => {
                  if (viewedSlot > 0) applyLookupSlot(viewedSlot - 1);
                }}
              >
                ← Prev
              </button>
              <span className="wrx-stepper-label">
                {viewedSlot > 0 ? `Round #${viewedSlot}` : "Live round"}
              </span>
              <button
                type="button"
                disabled={busy || viewedSlot <= 0}
                onClick={() => {
                  if (viewedSlot > 0) applyLookupSlot(viewedSlot + 1);
                }}
              >
                Next →
              </button>
              <button
                type="button"
                className="wrx-stepper-live"
                disabled={busy || !isPinnedRound}
                onClick={() => {
                  setFocusedSlot(null);
                  setLookupOpen(false);
                }}
              >
                Live round
              </button>
            </div>

            {pastRounds.length > 0 && (
              <div className="wrx-lookup-recent">
                <span className="wrx-lookup-label">Recent rounds</span>
                <div className="wrx-lookup-chips">
                  {pastRounds.slice(0, 12).map((pr) => (
                    <button
                      key={pr.roundSlot}
                      type="button"
                      className={`wrx-lookup-chip${viewedSlot === pr.roundSlot ? " is-active" : ""}${pr.hasUnclaimed ? " is-unclaimed" : ""}`}
                      disabled={busy}
                      onClick={() => applyLookupSlot(pr.roundSlot)}
                    >
                      #{pr.roundSlot}
                      {pr.hasUnclaimed ? " ★" : ""}
                    </button>
                  ))}
                </div>
              </div>
            )}

            <form
              className="wrx-inline-form"
              onSubmit={(e) => {
                e.preventDefault();
                if (!lookupValid) return;
                applyLookupSlot(Number(trimmedLookup));
              }}
            >
              <label htmlFor="mine-lookup-slot">
                Round{" "}
                <input
                  id="mine-lookup-slot"
                  name="roundSlot"
                  inputMode="numeric"
                  placeholder={String(viewedSlot || currentSlot || 0)}
                  value={lookupInput}
                  onChange={(e) => setLookupInput(e.target.value)}
                />
              </label>
              <button type="submit" disabled={!lookupValid || busy}>
                Open
              </button>
            </form>

            {activeSessions.length > 0 && (
              <div className="wrx-lookup-recent">
                <span className="wrx-lookup-label">Active sessions</span>
                <div className="wrx-lookup-chips">
                  {activeSessions.map((sess) => (
                    <button
                      key={sess.id}
                      type="button"
                      className="wrx-lookup-chip"
                      onClick={() => {
                        setLookupOpen(false);
                        onTabChange("active");
                      }}
                    >
                      {sess.strategyId || "Session"} #
                      {shortSessionRef(sess.id, sess.sessionRef)} (
                      {(() => {
                        if (!Array.isArray(sess.curve) || sess.curve.length < 5)
                          return "Custom";
                        if (sess.curve.length === 80) {
                          const sums = [0, 1, 2, 3, 4].map((r) => {
                            let s = 0;
                            for (let k = r * 16; k < (r + 1) * 16; k++)
                              s += sess.curve[k] ?? 0;
                            return s;
                          });
                          return (
                            RANGE_NAMES[sums.indexOf(Math.max(...sums))] ??
                            "Custom"
                          );
                        }
                        return (
                          RANGE_NAMES[
                            sess.curve.indexOf(Math.max(...sess.curve))
                          ] ?? "Custom"
                        );
                      })()}
                      )
                    </button>
                  ))}
                </div>
              </div>
            )}
          </div>
        </Dialog>
      )}
    </section>
  );
}
