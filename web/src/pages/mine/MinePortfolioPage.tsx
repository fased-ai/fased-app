import React, { useEffect, useMemo, useState } from "react";
import { Dialog } from "../../components/shared";
import { ShellFooterVersion } from "../../components/ShellFooterVersion";
import { ExternalLink, Radio, SlidersHorizontal } from "../../icons";
import { useUI } from "../../ui-preferences";
import type {
  ClaimableRoundItem,
  EntryHistoryItem,
  LeaderboardMiner,
  LeaderboardResponse,
  LeaderboardRound,
  PortfolioResponse,
  ProtocolStats,
  RoundTelemetry,
  SessionRecord,
  StakingOverviewResponse,
} from "../../wen-mining";
import type { SolanaWallet } from "../../wallets";
import { RANGE_LABELS } from "../MineAllocationCurve";
import { RANGE_SPECTRUM_COLORS } from "./MineMarketChart";
import { MineClaimsPanel } from "./MineRecordsPanel";
import {
  MineShareCardModal,
  ShareNetworkIcon,
  type ShareCardPayload,
} from "./MineShareCardModal";
import {
  exactFloatTip,
  exactTip,
  formatBtcHuman,
  formatRetailAmount,
  formatSatHuman,
  formatSolFloat,
  formatSolHuman,
  solToLamportsBig,
} from "./mine-format";
import {
  loadRoundNotes,
  saveRoundNote,
  type JournalRoundInput,
  type JournalSessionInput,
} from "./mine-journal-analytics";
import { MineTradingJournal } from "./MineTradingJournal";
import {
  ActionGlyph,
  resolveOperationMeta,
  resolveSessionStateMeta,
  resolveTxStatusMeta,
} from "./mine-trading-ux";

type PortfolioMidTab =
  "journal" | "wallet" | "claim" | "history" | "sessions" | "activity";
type PerfMode = "sat" | "btc" | "sol" | "bars";
type HistoryFilter = "all" | "unclaimed" | "wins";
type SessionsFilter = "all" | "active" | "closed";

export interface PortfolioRoundEntry {
  key: string;
  selection: number;
  committedLamports: bigint;
  returnedLamports: bigint;
  satAwardedAtoms: bigint;
  exact: boolean;
  near: boolean;
}

export interface PortfolioRoundSummary {
  roundSlot: number;
  entryCount: number;
  committedLamports: bigint;
  exactStakeLamports: bigint;
  solReturnLamports: bigint;
  solUnclaimedLamports: bigint;
  solClaimedLamports: bigint;
  satAwardedAtoms: bigint;
  satVestedAtoms: bigint;
  satClaimedAtoms: bigint;
  satUnclaimedAtoms: bigint;
  btcAcquiredAtoms: bigint;
  btcUnclaimedAtoms: bigint;
  btcClaimedAtoms: bigint;
  btcEscapeLamports: bigint;
  hasUnclaimed: boolean;
  winningRange: number | null;
  curveWeights: number[] | null;
  entries: PortfolioRoundEntry[];
}

export interface PortfolioPerfPoint {
  slot: number;
  cumSat: number;
  cumBtc: number;
  cumNetSol: number;
  roundNetSol: number;
  isHit: boolean;
}

export interface PortfolioPerformanceSummary {
  pts: PortfolioPerfPoint[];
  totCommitted: bigint;
  totExactStake: bigint;
  totReturned: bigint;
  totSat: bigint;
  totBtc: bigint;
  totalBtcEarned: bigint;
  netSolTotal: bigint;
  retentionPct: number | null;
  wensatPer001Sol: number | null;
  bestRange: {
    index: number;
    letter: "A" | "B" | "C" | "D" | "E";
    hits: number;
    ratePct: number;
  } | null;
  rank: number | null;
  lbRow: LeaderboardMiner | null;
  hitNum: number | null;
  crowdHit: number | null;
  hitDelta: number | null;
  rangeAvgPcts: number[] | null;
  costSolPerSat: number | null;
  bestStreak: number;
  winRounds: number;
}

export interface MinePortfolioPageProps {
  portfolio: PortfolioResponse | null;
  staking?: StakingOverviewResponse | null;
  stats?: ProtocolStats | null;
  leaderboard?: LeaderboardResponse | null;
  sessions?: SessionRecord[];
  round?: RoundTelemetry;
  wallet: SolanaWallet | undefined;
  cluster?: string;
  online?: boolean;
  statusRail?: React.ReactNode;
  busy: boolean;
  claimProgress?: { current: number; total: number } | null;
  onClaimAsset?: (
    asset: "sol" | "sat" | "btc",
    item?: ClaimableRoundItem,
  ) => void;
  onClaimAll: (roundSlot?: number, includeStaking?: boolean) => void;
  onClaimAndStake?: () => void;
  onSyncArchive?: () => void;
  syncingArchive?: boolean;
  onPersistJournalNote?: (slot: number, note: string, tags: string[]) => void;
  onClaimStakingBtc?: () => void;
  onCloseNonce?: (item: ClaimableRoundItem) => void;
  onReclaimLp?: (item: ClaimableRoundItem) => void;
  onDepositSession?: (id: string, amountSol: number) => void;
  onStopSession?: (id: string) => void;
  onCloseSession?: (id: string) => void;
  onOpenPolicy: () => void;
  onAddWallet?: () => void;
  onRefresh?: () => void;
  onNavigateMine?: () => void;
  onNavigateStake?: () => void;
  onReplayCurve?: (weightsBps: number[]) => void;
  onOpenRound?: (slot: number) => void;
}

function bigStr(v?: string | null): bigint {
  return typeof v === "string" && /^[0-9]+$/.test(v) ? BigInt(v) : 0n;
}

function btcToAtomsBig(btc?: number | null): bigint {
  if (typeof btc !== "number" || !Number.isFinite(btc) || btc <= 0) return 0n;
  return BigInt(Math.round(btc * 1e8));
}

function satToAtomsBig(sat?: number | null): bigint {
  if (typeof sat !== "number" || !Number.isFinite(sat) || sat <= 0) return 0n;
  return BigInt(Math.round(sat * 1e9));
}

function formatSignedSolLamports(netLamports: bigint): string {
  if (netLamports === 0n) return "0";
  const sign = netLamports > 0n ? "+" : "−";
  const abs = netLamports < 0n ? -netLamports : netLamports;
  return `${sign}${formatSolHuman(abs.toString())} SOL`;
}

function formatSignedSolWithUnit(netLamports: bigint): string {
  const sign = netLamports >= 0n ? "+" : "−";
  const abs = netLamports < 0n ? -netLamports : netLamports;
  return `${sign}${formatSolHuman(abs.toString())} SOL`;
}

function humanizeApprovalMode(mode?: string): string {
  const m = (mode || "").toLowerCase();
  if (m === "bounded_auto") return "Bounded auto";
  if (m === "auto" || m === "autonomous") return "Autonomous";
  if (m === "semi_auto" || m === "semi-auto") return "Semi-auto";
  if (m === "manual_review" || m === "manual") return "Manual review";
  return m ? m.replace(/[_-]+/g, " ") : "Manual review";
}

function humanizeActivityKind(kind: string): string {
  const k = kind.toLowerCase().replace(/[^a-z0-9]/g, "");
  if (k.includes("sessioninit") || k.includes("sessionstart")) {
    return "Start session";
  }
  if (k.includes("sessionstop")) return "Stop session";
  if (k.includes("sessionclose")) return "Close session";
  if (k.includes("sessiondeposit")) return "Session deposit";
  if (k.includes("claimsol")) return "Claim SOL";
  if (k.includes("claimsat") || k.includes("claimwensat")) {
    return "Claim WENSAT";
  }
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

function humanizeTxStatus(status: string): { label: string; isFail: boolean } {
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
  return {
    label: status.replace(/[_-]+/g, " ").replace(/^\w/, (c) => c.toUpperCase()),
    isFail: false,
  };
}

function humanizeSessionState(status: string): { label: string; cls: string } {
  const s = status.toLowerCase();
  if (s === "active" || s === "running") {
    return { label: "Active", cls: "is-active" };
  }
  if (s === "stopping") return { label: "Stopping", cls: "is-stopping" };
  if (s === "stopped" || s === "paused") {
    return { label: "Stopped", cls: "is-stopped" };
  }
  if (s === "pending" || s === "pending_funding") {
    return { label: "Pending", cls: "is-pending-funding" };
  }
  if (s === "closed") return { label: "Closed", cls: "is-closed" };
  return {
    label: status.replace(/[_-]+/g, " ").replace(/^\w/, (c) => c.toUpperCase()),
    cls: "is-stopped",
  };
}

function formatTxTime(sec?: number): string {
  if (!sec || !Number.isFinite(sec) || sec <= 0) return "—";
  return new Date(sec * 1000).toLocaleTimeString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  });
}

function shortRef(id: string, ref?: number): string {
  if (typeof ref === "number" && ref > 0) {
    const s = String(ref);
    return s.length > 6 ? `…${s.slice(-4)}` : s;
  }
  return id.length > 6 ? `…${id.slice(-4)}` : id;
}

function shortSig(sig: string): string {
  if (sig.length <= 14) return sig;
  return `${sig.slice(0, 6)}…${sig.slice(-6)}`;
}

/**
 * Aggregates settled round items + claimable items + history into per-round summaries
 * matching WEN RetailWalletRound.summarizeHistoryItems without fabricating committed SOL.
 */
export function summarizePortfolioRounds(
  settledItems: readonly ClaimableRoundItem[],
  claimItems: readonly ClaimableRoundItem[],
  history: readonly EntryHistoryItem[],
  protoRoundBySlot: ReadonlyMap<number, LeaderboardRound>,
  currentSlot = 0,
): PortfolioRoundSummary[] {
  const sourceMap = new Map<string, ClaimableRoundItem>();
  const itemKey = (it: ClaimableRoundItem) =>
    `${it.roundSlot}:${it.shardId}:${it.page}:${it.entryRow}:${it.nonce ?? ""}`;
  for (const it of settledItems) sourceMap.set(itemKey(it), it);
  for (const it of claimItems) {
    const k = itemKey(it);
    if (!sourceMap.has(k)) sourceMap.set(k, it);
  }
  const sourceItems = Array.from(sourceMap.values());
  const bySlot = new Map<
    number,
    {
      roundSlot: number;
      entryCount: number;
      rangeLamports: [bigint, bigint, bigint, bigint, bigint];
      committedLamports: bigint;
      exactStakeLamports: bigint;
      solReturnLamports: bigint;
      solUnclaimedLamports: bigint;
      solClaimedLamports: bigint;
      satAwardedAtoms: bigint;
      satVestedAtoms: bigint;
      satClaimedAtoms: bigint;
      satUnclaimedAtoms: bigint;
      btcAcquiredAtoms: bigint;
      btcUnclaimedAtoms: bigint;
      btcClaimedAtoms: bigint;
      btcEscapeLamports: bigint;
      winningRange: number | null;
      entries: PortfolioRoundEntry[];
    }
  >();

  for (const item of sourceItems) {
    let acc = bySlot.get(item.roundSlot);
    if (!acc) {
      const pr = protoRoundBySlot.get(item.roundSlot);
      const winR =
        typeof item.winningRange === "number" &&
        item.winningRange >= 0 &&
        item.winningRange < 5
          ? item.winningRange
          : typeof pr?.winningRange === "number" &&
              pr.winningRange >= 0 &&
              pr.winningRange < 5
            ? pr.winningRange
            : null;
      acc = {
        roundSlot: item.roundSlot,
        entryCount: 0,
        rangeLamports: [0n, 0n, 0n, 0n, 0n],
        committedLamports: 0n,
        exactStakeLamports: 0n,
        solReturnLamports: 0n,
        solUnclaimedLamports: 0n,
        solClaimedLamports: 0n,
        satAwardedAtoms: 0n,
        satVestedAtoms: 0n,
        satClaimedAtoms: 0n,
        satUnclaimedAtoms: 0n,
        btcAcquiredAtoms: 0n,
        btcUnclaimedAtoms: 0n,
        btcClaimedAtoms: 0n,
        btcEscapeLamports: 0n,
        winningRange: winR,
        entries: [],
      };
      bySlot.set(item.roundSlot, acc);
    }

    const comm = solToLamportsBig(item.stakedSol);
    const solRet = bigStr(item.solLamports);
    const satRemaining = bigStr(item.satAtoms);
    const satVested = bigStr(item.vestedSatAtoms);
    const satClaimed = bigStr(item.satClaimedAtoms);
    const satAwardedExplicit = bigStr(item.satAwardedAtoms);
    const satAwarded =
      satAwardedExplicit > 0n ? satAwardedExplicit : satRemaining + satClaimed;
    const btcUnclaimed = item.btcClaimed ? 0n : bigStr(item.btcAtoms);
    const btcAwardedExplicit = bigStr(item.btcAwardedAtoms);
    const btcAcquired =
      btcAwardedExplicit > 0n ? btcAwardedExplicit : bigStr(item.btcAtoms);
    const btcClaimed =
      item.btcClaimed && btcAcquired > 0n
        ? btcAcquired
        : btcAcquired > btcUnclaimed
          ? btcAcquired - btcUnclaimed
          : 0n;

    const isExact =
      item.exact === true ||
      (acc.winningRange !== null && item.selection === acc.winningRange) ||
      (satAwarded > 0n && comm > 0n && solRet * 1000n >= comm * 994n);
    const isNear = !isExact && satAwarded > 0n;

    acc.entryCount += 1;
    acc.committedLamports += comm;
    if (isExact && comm > 0n) {
      acc.exactStakeLamports += comm;
    }
    if (item.selection >= 0 && item.selection < 5) {
      acc.rangeLamports[item.selection] += comm > 0n ? comm : 1n;
    }

    const escSol = bigStr(item.escapeSolLamports);
    acc.solReturnLamports += solRet + escSol;
    if (item.solClaimed) {
      acc.solClaimedLamports += solRet;
    } else if (solRet > 0n) {
      if (item.solEscape && btcAcquired === 0n && escSol === 0n) {
        acc.btcEscapeLamports += solRet;
      } else {
        acc.solUnclaimedLamports += solRet;
      }
    }
    if (escSol > 0n) {
      if (item.btcClaimed) {
        acc.solClaimedLamports += escSol;
      } else {
        acc.btcEscapeLamports += escSol;
      }
    }

    acc.satAwardedAtoms += satAwarded;
    acc.satVestedAtoms += satVested;
    acc.satClaimedAtoms += satClaimed;
    if (satVested > 0n) {
      acc.satUnclaimedAtoms += satVested;
    }

    acc.btcAcquiredAtoms += btcAcquired;
    acc.btcUnclaimedAtoms += btcUnclaimed;
    acc.btcClaimedAtoms += btcClaimed;

    acc.entries.push({
      key: `${item.roundSlot}-${item.shardId}-${item.page}-${item.entryRow}-${acc.entryCount}`,
      selection: item.selection,
      committedLamports: comm,
      returnedLamports: solRet,
      satAwardedAtoms: satAwarded,
      exact: isExact,
      near: isNear,
    });
  }

  // Merge history-only settled rounds (never include active currentSlot; never fabricate 0.05 SOL)
  const onChainSlots = new Set(bySlot.keys());
  for (const h of history) {
    if (String(h.status ?? "").toLowerCase() === "failed") continue;
    if (h.roundSlot <= 0 || (currentSlot > 0 && h.roundSlot === currentSlot)) {
      continue;
    }
    const kind = h.kind.toLowerCase();
    const isCommit = kind.includes("commit");
    const isClaimSol = kind.includes("claim_sol");
    const isClaimSat = kind.includes("claim_sat");
    const isClaimBtc = kind.includes("claim_btc");
    const isClaim = isClaimSol || isClaimSat || isClaimBtc;
    const fromOnChain = onChainSlots.has(h.roundSlot);
    const existing = bySlot.get(h.roundSlot);
    if (existing) {
      if (isCommit && !fromOnChain) {
        const comm = solToLamportsBig(h.amountSol);
        const sel =
          typeof h.selection === "number" && h.selection >= 0 && h.selection < 5
            ? h.selection
            : -1;
        const isExact =
          sel >= 0 &&
          existing.winningRange !== null &&
          sel === existing.winningRange;
        existing.entryCount += 1;
        existing.committedLamports += comm;
        if (isExact && comm > 0n) {
          existing.exactStakeLamports += comm;
        }
        if (sel >= 0) {
          existing.rangeLamports[sel] += comm > 0n ? comm : 1n;
          existing.entries.push({
            key: `hist-${h.id}-${existing.entries.length}`,
            selection: sel,
            committedLamports: comm,
            returnedLamports: 0n,
            satAwardedAtoms: 0n,
            exact: isExact,
            near: false,
          });
        }
      }
      // If local history recorded claims that weren't reflected in settledItems, populate both claimed and returned/awarded totals.
      if (isClaimSol && (h.amountSol ?? 0) > 0) {
        const amt = solToLamportsBig(h.amountSol);
        if (!fromOnChain || existing.solClaimedLamports === 0n) {
          existing.solClaimedLamports += amt;
        }
        if (!fromOnChain || existing.solReturnLamports === 0n) {
          existing.solReturnLamports += amt;
        }
      }
      if (isClaimSat && (h.amountSat ?? 0) > 0) {
        const amt = satToAtomsBig(h.amountSat);
        if (!fromOnChain || existing.satClaimedAtoms === 0n) {
          existing.satClaimedAtoms += amt;
        }
        if (!fromOnChain || existing.satAwardedAtoms === 0n) {
          existing.satAwardedAtoms += amt;
          existing.satVestedAtoms += amt;
        }
      }
      if (isClaimBtc && (h.amountBtc ?? 0) > 0) {
        const amt = btcToAtomsBig(h.amountBtc);
        if (!fromOnChain || existing.btcClaimedAtoms === 0n) {
          existing.btcClaimedAtoms += amt;
        }
        if (!fromOnChain || existing.btcAcquiredAtoms === 0n) {
          existing.btcAcquiredAtoms += amt;
        }
      }
      continue;
    }

    if (!isCommit && !isClaim) continue;

    const comm = isCommit ? solToLamportsBig(h.amountSol) : 0n;
    const solClaimed = isClaimSol ? solToLamportsBig(h.amountSol) : 0n;
    const satAmt = satToAtomsBig(h.amountSat);
    const btcAmt = btcToAtomsBig(h.amountBtc);
    const pr = protoRoundBySlot.get(h.roundSlot);
    const winR =
      typeof pr?.winningRange === "number" &&
      pr.winningRange >= 0 &&
      pr.winningRange < 5
        ? pr.winningRange
        : null;
    const sel =
      typeof h.selection === "number" && h.selection >= 0 && h.selection < 5
        ? h.selection
        : -1;
    const isExact = sel >= 0 && winR !== null && sel === winR;
    const rangeLamports: [bigint, bigint, bigint, bigint, bigint] = [
      0n,
      0n,
      0n,
      0n,
      0n,
    ];
    if (sel >= 0) {
      rangeLamports[sel] = comm > 0n ? comm : 1n;
    }

    bySlot.set(h.roundSlot, {
      roundSlot: h.roundSlot,
      entryCount: isCommit ? 1 : 0,
      rangeLamports,
      committedLamports: comm,
      exactStakeLamports: isExact ? comm : 0n,
      solReturnLamports: solClaimed,
      solUnclaimedLamports: 0n,
      solClaimedLamports: solClaimed,
      satAwardedAtoms: satAmt,
      satVestedAtoms: satAmt,
      satClaimedAtoms: isClaimSat ? satAmt : 0n,
      satUnclaimedAtoms: 0n,
      btcAcquiredAtoms: btcAmt,
      btcUnclaimedAtoms: 0n,
      btcClaimedAtoms: isClaimBtc ? btcAmt : 0n,
      btcEscapeLamports: 0n,
      winningRange: winR,
      entries:
        isCommit && sel >= 0
          ? [
              {
                key: `hist-${h.id}`,
                selection: sel,
                committedLamports: comm,
                returnedLamports: solClaimed,
                satAwardedAtoms: satAmt,
                exact: isExact,
                near: !isExact && satAmt > 0n,
              },
            ]
          : [],
    });
  }

  return Array.from(bySlot.values())
    .map((acc): PortfolioRoundSummary => {
      const rSum = acc.rangeLamports.reduce((a, b) => a + b, 0n);
      let curveWeights: number[] | null = null;
      if (rSum > 0n) {
        const bps = acc.rangeLamports.map((v) =>
          Math.round((Number(v) / Number(rSum)) * 10000),
        );
        const diff = 10000 - bps.reduce((a, b) => a + b, 0);
        if (diff !== 0) {
          let maxI = 0;
          for (let i = 1; i < 5; i++) {
            if (bps[i] > bps[maxI]) maxI = i;
          }
          bps[maxI] = Math.max(0, bps[maxI] + diff);
        }
        if (bps.reduce((a, b) => a + b, 0) === 10000) {
          curveWeights = bps;
        }
      }
      const hasUnclaimed =
        acc.solUnclaimedLamports > 0n ||
        acc.satUnclaimedAtoms > 0n ||
        acc.btcUnclaimedAtoms > 0n ||
        acc.btcEscapeLamports > 0n;
      return {
        roundSlot: acc.roundSlot,
        entryCount: acc.entryCount,
        committedLamports: acc.committedLamports,
        exactStakeLamports: acc.exactStakeLamports,
        solReturnLamports: acc.solReturnLamports,
        solUnclaimedLamports: acc.solUnclaimedLamports,
        solClaimedLamports: acc.solClaimedLamports,
        satAwardedAtoms: acc.satAwardedAtoms,
        satVestedAtoms: acc.satVestedAtoms,
        satClaimedAtoms: acc.satClaimedAtoms,
        satUnclaimedAtoms: acc.satUnclaimedAtoms,
        btcAcquiredAtoms: acc.btcAcquiredAtoms,
        btcUnclaimedAtoms: acc.btcUnclaimedAtoms,
        btcClaimedAtoms: acc.btcClaimedAtoms,
        btcEscapeLamports: acc.btcEscapeLamports,
        hasUnclaimed,
        winningRange: acc.winningRange,
        curveWeights,
        entries: acc.entries,
      };
    })
    .sort((a, b) => b.roundSlot - a.roundSlot);
}

/**
 * Computes portfolio performance KPIs, cumulative series, crowd hit delta, rank,
 * effective Cost/WENSAT, and average A–E allocation weights matching WEN 1:1.
 */
export function computePortfolioPerformance(
  pastRounds: readonly PortfolioRoundSummary[],
  leaderboard: LeaderboardResponse | null | undefined,
  walletPublicKey: string | undefined,
  claimableStakingBtcAtoms: bigint,
  protoRoundBySlot?: ReadonlyMap<number, LeaderboardRound>,
): PortfolioPerformanceSummary {
  const asc = [...pastRounds].reverse();
  let cumSat = 0;
  let cumBtc = 0;
  let cumNetSol = 0;
  let totCommitted = 0n;
  let totExactStake = 0n;
  let totReturned = 0n;
  let totSat = 0n;
  let totBtc = 0n;
  let winRounds = 0;
  const rangeWeightSum = [0, 0, 0, 0, 0];
  const rangePlayed = [0, 0, 0, 0, 0];
  const rangeWins = [0, 0, 0, 0, 0];
  let rangeWeightCount = 0;

  const pts: PortfolioPerfPoint[] = asc.map((r) => {
    const sat = Number(r.satAwardedAtoms) / 1e9;
    const btc = Number(r.btcAcquiredAtoms) / 1e8;
    const comm = r.committedLamports;
    const ret = r.solReturnLamports;
    totCommitted += comm;
    totExactStake += r.exactStakeLamports;
    totReturned += ret;
    totSat += r.satAwardedAtoms;
    totBtc += r.btcAcquiredAtoms;
    cumSat += sat;
    cumBtc += btc;
    const roundNetSol = Number(ret - comm) / 1e9;
    cumNetSol += roundNetSol;
    if (Array.isArray(r.curveWeights) && r.curveWeights.length === 5) {
      for (let i = 0; i < 5; i++) {
        const w = Number(r.curveWeights[i] || 0);
        rangeWeightSum[i] += w;
        if (w > 0) rangePlayed[i] += 1;
      }
      rangeWeightCount += 1;
      const rawWinIdx =
        r.winningRange ?? protoRoundBySlot?.get(r.roundSlot)?.winningRange;
      if (
        typeof rawWinIdx === "number" &&
        Number.isInteger(rawWinIdx) &&
        rawWinIdx >= 0 &&
        rawWinIdx < 5 &&
        Number(r.curveWeights[rawWinIdx] || 0) > 0
      ) {
        rangeWins[rawWinIdx] += 1;
      }
    }
    const isHit =
      comm > 0n && (r.exactStakeLamports > 0n || r.satAwardedAtoms > 0n);
    if (isHit) winRounds += 1;
    return {
      slot: r.roundSlot,
      cumSat,
      cumBtc,
      cumNetSol,
      roundNetSol,
      isHit,
    };
  });

  const netSolTotal = totReturned - totCommitted;
  const retentionPct =
    totCommitted > 0n
      ? Number((totReturned * 1000n) / totCommitted) / 10
      : null;
  const allWindow = leaderboard?.windows?.all;
  const winnersList: LeaderboardMiner[] =
    allWindow?.winners ?? leaderboard?.winners ?? leaderboard?.miners ?? [];
  const activeList: LeaderboardMiner[] =
    allWindow?.active ?? leaderboard?.active ?? [];
  const missedList: LeaderboardMiner[] =
    allWindow?.missed ?? leaderboard?.missed ?? [];

  const owner = walletPublicKey?.trim() || "";
  const lbIdx = owner ? winnersList.findIndex((m) => m.address === owner) : -1;
  const lbRow: LeaderboardMiner | null =
    lbIdx >= 0
      ? winnersList[lbIdx]
      : owner
        ? (activeList.find((m) => m.address === owner) ??
          missedList.find((m) => m.address === owner) ??
          null)
        : null;
  const rank = lbIdx >= 0 ? lbIdx + 1 : null;

  const hitNum =
    totCommitted > 0n
      ? Number((totExactStake * 1000n) / totCommitted) / 10
      : lbRow && typeof lbRow.hitRateBps === "number"
        ? lbRow.hitRateBps / 100
        : null;
  const avgWinBps = allWindow?.avgWinRateBps ?? leaderboard?.avgWinRateBps;
  const crowdHit =
    typeof avgWinBps === "number" && avgWinBps > 0 ? avgWinBps / 100 : null;
  const hitDelta =
    hitNum !== null && crowdHit !== null ? hitNum - crowdHit : null;

  const rangeAvgPcts =
    rangeWeightCount > 0
      ? rangeWeightSum.map((v) => Math.round(v / rangeWeightCount / 100))
      : null;

  const satNum = Number(totSat) / 1e9;
  const costSolPerSat =
    satNum > 0 && netSolTotal < 0n ? Number(-netSolTotal) / 1e9 / satNum : null;
  const wensatPer001Sol =
    totSat > 0n && netSolTotal < 0n
      ? satNum / (Number(-netSolTotal) / 1e9 / 0.01)
      : null;
  let bestRangeIdx = -1;
  let bestRangeRate = -1;
  for (let i = 0; i < 5; i++) {
    if (rangeWins[i] <= 0) continue;
    const rate = rangeWins[i] / Math.max(1, rangePlayed[i]);
    if (
      rate > bestRangeRate ||
      (rate === bestRangeRate &&
        bestRangeIdx >= 0 &&
        rangeWins[i] > rangeWins[bestRangeIdx])
    ) {
      bestRangeRate = rate;
      bestRangeIdx = i;
    }
  }
  const bestRange =
    bestRangeIdx >= 0
      ? {
          index: bestRangeIdx,
          letter: (["A", "B", "C", "D", "E"] as const)[bestRangeIdx],
          hits: rangeWins[bestRangeIdx],
          ratePct: Math.round(
            (rangeWins[bestRangeIdx] / Math.max(1, rangePlayed[bestRangeIdx])) *
              100,
          ),
        }
      : null;

  let localBestStreak = 0;
  let curStreak = 0;
  for (const p of pts) {
    if (p.isHit) {
      curStreak += 1;
      if (curStreak > localBestStreak) localBestStreak = curStreak;
    } else {
      curStreak = 0;
    }
  }
  const bestStreak = Math.max(localBestStreak, Number(lbRow?.bestStreak ?? 0));
  const totalBtcEarned = totBtc + claimableStakingBtcAtoms;

  return {
    pts,
    totCommitted,
    totExactStake,
    totReturned,
    totSat,
    totBtc,
    totalBtcEarned,
    netSolTotal,
    retentionPct,
    wensatPer001Sol,
    bestRange,
    rank,
    lbRow,
    hitNum,
    crowdHit,
    hitDelta,
    rangeAvgPcts,
    costSolPerSat,
    bestStreak,
    winRounds,
  };
}

/**
 * Generates WEN-compatible CSV export for settled portfolio rounds.
 */
export function buildPortfolioCsv(
  pastRounds: readonly PortfolioRoundSummary[],
  protoRoundBySlot: ReadonlyMap<number, LeaderboardRound>,
  notes: Record<string, string> = {},
): string {
  const header =
    "asset,round,start_utc,entries,committed_sol,returned_sol,net_sol,wensat_awarded,btc_acquired,unclaimed,note";
  const fSol = (v: bigint) => (Number(v) / 1e9).toFixed(6);
  const fBtc = (v: bigint) => (Number(v) / 1e8).toFixed(8);
  const escCsv = (val: string) => {
    const safe = /^[=+\-@\t\r]/.test(val) ? `'${val}` : val;
    return /[",\n\r]/.test(safe) ? `"${safe.replace(/"/g, '""')}"` : safe;
  };
  const rows = pastRounds.map((s) => {
    const pr = protoRoundBySlot.get(s.roundSlot);
    const startSec = pr?.start ?? (pr?.settledAt ? pr.settledAt - 600 : 0);
    const startIso =
      startSec > 0 ? new Date(startSec * 1000).toISOString() : "";
    const net = s.solReturnLamports - s.committedLamports;
    const note = notes[String(s.roundSlot)] ?? "";
    return [
      "Satcoin",
      String(s.roundSlot),
      startIso,
      String(s.entryCount),
      fSol(s.committedLamports),
      fSol(s.solReturnLamports),
      fSol(net),
      fSol(s.satAwardedAtoms),
      fBtc(s.btcAcquiredAtoms),
      s.hasUnclaimed ? "yes" : "no",
      escCsv(note),
    ].join(",");
  });
  return [header, ...rows].join("\n");
}

function AllAssetsGridIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      width="16"
      height="16"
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

function RecoverIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.9"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M3 12a9 9 0 1 0 3-6.7L3 8" />
      <path d="M3 3v5h5" />
      <path d="M12 7v5l3 2" />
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
  stats = null,
  leaderboard = null,
  sessions = [],
  round,
  wallet,
  cluster = "devnet",
  online = true,
  statusRail,
  busy,
  claimProgress = null,
  onClaimAsset,
  onClaimAll,
  onClaimAndStake,
  onSyncArchive,
  syncingArchive = false,
  onPersistJournalNote,
  onClaimStakingBtc,
  onCloseNonce,
  onReclaimLp,
  onDepositSession,
  onStopSession,
  onCloseSession,
  onOpenPolicy,
  onAddWallet,
  onRefresh,
  onNavigateMine,
  onNavigateStake,
  onReplayCurve,
  onOpenRound,
}: MinePortfolioPageProps) {
  const { t } = useUI();
  const [assetScope, setAssetScope] = useState<"all" | "satcoin">("all");
  const [showAssetModal, setShowAssetModal] = useState(false);
  const [assetQuery, setAssetQuery] = useState("");
  const [perfMode, setPerfMode] = useState<PerfMode>("sat");
  const [hoveredPerfIdx, setHoveredPerfIdx] = useState<number | null>(null);
  const [midTab, setMidTab] = useState<PortfolioMidTab>("journal");
  const [historyFilter, setHistoryFilter] = useState<HistoryFilter>("all");
  const [sessionsFilter, setSessionsFilter] = useState<SessionsFilter>("all");
  const [sessionDeposits, setSessionDeposits] = useState<
    Record<string, string>
  >({});
  const [expandedSlot, setExpandedSlot] = useState<number | null>(null);
  const [roundLookupInput, setRoundLookupInput] = useState("");
  const [sharePayload, setSharePayload] = useState<ShareCardPayload | null>(
    null,
  );
  const noteOwner = wallet?.publicKey || wallet?.id || "default";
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
  const handleSaveRoundNote = (
    slot: string | number,
    text: string,
    tags?: string[],
  ) => {
    const key = String(slot);
    const nextTags = tags ?? roundTags[key] ?? [];
    setRoundNotes(saveRoundNote(noteOwner, key, text));
    setRoundTags((prev) => {
      const next = { ...prev };
      if (nextTags.length > 0) next[key] = nextTags;
      else delete next[key];
      return next;
    });
    const numSlot = Number(slot);
    if (Number.isFinite(numSlot) && numSlot >= 0) {
      onPersistJournalNote?.(numSlot, text, nextTags);
    }
  };

  const solscanCluster = cluster === "mainnet-beta" ? "" : "?cluster=devnet";
  const clusterShort = cluster === "mainnet-beta" ? "Solana" : "Devnet";
  const currentSlot = round?.roundSlot ?? 0;

  const claimItems = portfolio?.claimItems ?? [];
  const settledItems = portfolio?.settledItems ?? [];
  const history = portfolio?.history ?? [];
  const allSessions =
    sessions.length > 0 ? sessions : (portfolio?.sessions ?? []);
  const activeSessions = useMemo(
    () => allSessions.filter((s) => s.status !== "closed"),
    [allSessions],
  );
  const closedSessionsCount = allSessions.length - activeSessions.length;

  const protoRoundBySlot = useMemo(() => {
    const map = new Map<number, LeaderboardRound>();
    for (const ar of portfolio?.archivedRounds ?? []) {
      map.set(ar.roundSlot, {
        roundSlot: ar.roundSlot,
        start: ar.start,
        settledAt: ar.start > 0 ? ar.start + 600 : 0,
        winningRange: ar.winningRange,
        code:
          ar.winningLetter ??
          (typeof ar.winningRange === "number"
            ? (RANGE_LABELS[ar.winningRange] ?? "C")
            : "—"),
        moveBps: ar.moveBps,
        innerBps: ar.rangeInnerBps ?? 5,
        outerBps: ar.rangeOuterBps ?? 20,
        poolSol: 0,
        minerCount: 0,
        minerSat: 0,
        crowdShares: [],
        phase: ar.phase ?? "normal",
      });
    }
    for (const r of leaderboard?.rounds ?? []) map.set(r.roundSlot, r);
    for (const r of leaderboard?.roundsArchive ?? []) {
      if (!map.has(r.roundSlot)) map.set(r.roundSlot, r);
    }
    return map;
  }, [
    leaderboard?.rounds,
    leaderboard?.roundsArchive,
    portfolio?.archivedRounds,
  ]);

  const pastRounds = useMemo(() => {
    const base = summarizePortfolioRounds(
      settledItems,
      claimItems,
      history,
      protoRoundBySlot,
      currentSlot,
    );
    const archived = portfolio?.archivedRounds ?? [];
    if (archived.length === 0) return base;
    const bySlotMap = new Map(base.map((r) => [r.roundSlot, r]));
    const merged = [...base];
    for (const ar of archived) {
      const comm = solToLamportsBig(ar.stakeSol);
      const ret = solToLamportsBig(ar.returnedSol);
      const exactStake = solToLamportsBig(ar.exactStakeSol ?? 0);
      const satAtoms = satToAtomsBig(ar.satAwarded);
      const btcAtoms = btcToAtomsBig(ar.btcAwarded);
      let curveWeights: number[] | null = null;
      if (
        Array.isArray(ar.rangeStakeSol) &&
        ar.rangeStakeSol.length === 5 &&
        ar.stakeSol > 0
      ) {
        const bps = ar.rangeStakeSol.map((v) =>
          Math.max(0, Math.round((v / ar.stakeSol) * 10000)),
        );
        const diff = 10000 - bps.reduce((a, b) => a + b, 0);
        if (diff !== 0) {
          let maxI = 0;
          for (let i = 1; i < 5; i++) if (bps[i] > bps[maxI]) maxI = i;
          bps[maxI] = Math.max(0, bps[maxI] + diff);
        }
        if (bps.reduce((a, b) => a + b, 0) === 10000) curveWeights = bps;
      }
      const existing = bySlotMap.get(ar.roundSlot);
      if (existing) {
        if (
          existing.solReturnLamports === 0n &&
          existing.satAwardedAtoms === 0n &&
          existing.btcAcquiredAtoms === 0n &&
          (ret > 0n || satAtoms > 0n || btcAtoms > 0n)
        ) {
          existing.solReturnLamports = ret;
          existing.solClaimedLamports = ret;
          existing.exactStakeLamports = exactStake;
          existing.satAwardedAtoms = satAtoms;
          existing.satVestedAtoms = satAtoms;
          existing.satClaimedAtoms = satAtoms;
          existing.btcAcquiredAtoms = btcAtoms;
          existing.btcClaimedAtoms = btcAtoms;
          if (
            existing.winningRange === null &&
            typeof ar.winningRange === "number"
          ) {
            existing.winningRange = ar.winningRange;
          }
          if (!existing.curveWeights && curveWeights) {
            existing.curveWeights = curveWeights;
          }
        }
        continue;
      }
      merged.push({
        roundSlot: ar.roundSlot,
        entryCount: Math.max(1, ar.entries || 1),
        committedLamports: comm,
        exactStakeLamports: exactStake,
        solReturnLamports: ret,
        solUnclaimedLamports: 0n,
        solClaimedLamports: ret,
        satAwardedAtoms: satAtoms,
        satVestedAtoms: satAtoms,
        satClaimedAtoms: satAtoms,
        satUnclaimedAtoms: 0n,
        btcAcquiredAtoms: btcAtoms,
        btcUnclaimedAtoms: 0n,
        btcClaimedAtoms: btcAtoms,
        btcEscapeLamports: 0n,
        hasUnclaimed: false,
        winningRange:
          typeof ar.winningRange === "number" ? ar.winningRange : null,
        curveWeights,
        entries: [],
      });
    }
    return merged.sort((a, b) => b.roundSlot - a.roundSlot);
  }, [
    settledItems,
    claimItems,
    history,
    protoRoundBySlot,
    currentSlot,
    portfolio?.archivedRounds,
  ]);

  const currentSettledClaims = useMemo(() => {
    if (!currentSlot || round?.phase !== "SETTLED") return [];
    if (pastRounds.some((r) => r.roundSlot === currentSlot)) return [];
    return claimItems.filter(
      (c) =>
        c.roundSlot === currentSlot &&
        ((!c.solClaimed && bigStr(c.solLamports) > 0n) ||
          bigStr(c.vestedSatAtoms) > 0n ||
          (!c.btcClaimed &&
            (bigStr(c.btcAtoms) > 0n || bigStr(c.escapeSolLamports) > 0n))),
    );
  }, [currentSlot, round?.phase, pastRounds, claimItems]);

  const unclaimedRoundsCount = useMemo(
    () =>
      pastRounds.filter((r) => r.hasUnclaimed).length +
      (currentSettledClaims.length > 0 ? 1 : 0),
    [pastRounds, currentSettledClaims.length],
  );
  const unclaimedSolTotal = useMemo(
    () =>
      pastRounds.reduce(
        (acc, r) => acc + r.solUnclaimedLamports + r.btcEscapeLamports,
        0n,
      ) +
      currentSettledClaims.reduce(
        (acc, c) =>
          acc +
          (!c.solClaimed ? bigStr(c.solLamports) : 0n) +
          (!c.btcClaimed ? bigStr(c.escapeSolLamports) : 0n),
        0n,
      ),
    [pastRounds, currentSettledClaims],
  );
  const unclaimedSatTotal = useMemo(
    () =>
      pastRounds.reduce((acc, r) => acc + r.satUnclaimedAtoms, 0n) +
      currentSettledClaims.reduce(
        (acc, c) => acc + bigStr(c.vestedSatAtoms),
        0n,
      ),
    [pastRounds, currentSettledClaims],
  );
  const unclaimedMiningBtcTotal = useMemo(
    () =>
      pastRounds.reduce((acc, r) => acc + r.btcUnclaimedAtoms, 0n) +
      currentSettledClaims.reduce(
        (acc, c) => acc + (!c.btcClaimed ? bigStr(c.btcAtoms) : 0n),
        0n,
      ),
    [pastRounds, currentSettledClaims],
  );

  // Active escrow sessions only (virtual custody sessions commit directly from wallet balance)
  const { sessionAvailLamports, sessionInRoundLamports } = useMemo(() => {
    let avail = 0n;
    let inRound = 0n;
    for (const s of activeSessions) {
      if (!s.sessionRef || s.sessionRef <= 0) continue;
      const remainingSol = Math.max(
        0,
        (s.depositSol ?? s.perRoundSol) - (s.totalCommittedSol ?? 0),
      );
      const total = solToLamportsBig(remainingSol);
      const isStopped = s.status === "stopped" || s.status === "paused";
      const activeCommit = !isStopped
        ? solToLamportsBig(Math.min(remainingSol, s.perRoundSol))
        : 0n;
      inRound += activeCommit;
      avail += total > activeCommit ? total - activeCommit : 0n;
    }
    return { sessionAvailLamports: avail, sessionInRoundLamports: inRound };
  }, [activeSessions]);

  // Wallet & Staking balances in exact atomic units
  const hasBalances = Boolean(portfolio);
  const liquidSolLamports = portfolio?.solBalanceLamports
    ? bigStr(portfolio.solBalanceLamports)
    : solToLamportsBig(portfolio?.solBalanceSol ?? 0);
  const liquidSatAtoms = portfolio?.satBalanceAtoms
    ? bigStr(portfolio.satBalanceAtoms)
    : satToAtomsBig(portfolio?.satBalance ?? 0);
  const liquidBtcAtoms = portfolio?.btcBalanceAtoms
    ? bigStr(portfolio.btcBalanceAtoms)
    : btcToAtomsBig(portfolio?.btcBalance ?? 0);

  const activeStakedSatAtoms = satToAtomsBig(staking?.userActiveSat ?? 0);
  const pendingStakedSatAtoms = satToAtomsBig(staking?.userPendingSat ?? 0);
  const totalStakedSatAtoms = activeStakedSatAtoms + pendingStakedSatAtoms;
  const poolActiveSatAtoms = satToAtomsBig(staking?.totalActiveSat ?? 0);
  const stakingSharePct =
    poolActiveSatAtoms > 0n && activeStakedSatAtoms > 0n
      ? (
          (Number(activeStakedSatAtoms) / Number(poolActiveSatAtoms)) *
          100
        ).toFixed(1)
      : staking && staking.sharePct > 0
        ? staking.sharePct.toFixed(1)
        : null;
  const claimableStakingBtcAtoms = btcToAtomsBig(staking?.claimableBtc ?? 0);

  const estDailyBtcAtoms = useMemo(() => {
    const streamRem = btcToAtomsBig(staking?.streamRemainingBtc ?? 0);
    if (
      streamRem <= 0n ||
      poolActiveSatAtoms <= 0n ||
      activeStakedSatAtoms <= 0n
    ) {
      return 0n;
    }
    const endTs = Number(staking?.streamEndTs ?? 0);
    const rawObs = Number(staking?.observedAt ?? 0);
    const obsSec =
      rawObs > 1e12
        ? Math.floor(rawObs / 1000)
        : rawObs > 0
          ? Math.floor(rawObs)
          : Math.floor(Date.now() / 1000);
    const nowSec = Math.floor(Date.now() / 1000);
    if (endTs <= nowSec) return 0n;
    const snapRemSec = endTs > obsSec ? endTs - obsSec : 0;
    if (snapRemSec < 60) return 0n;
    const dailyPool = (streamRem * 86400n) / BigInt(snapRemSec);
    return (dailyPool * activeStakedSatAtoms) / poolActiveSatAtoms;
  }, [
    staking?.streamRemainingBtc,
    staking?.streamEndTs,
    staking?.observedAt,
    poolActiveSatAtoms,
    activeStakedSatAtoms,
  ]);

  const unclaimedBadgeCount =
    unclaimedRoundsCount + (claimableStakingBtcAtoms > 0n ? 1 : 0);

  const totalSolAllLamports =
    liquidSolLamports +
    sessionAvailLamports +
    sessionInRoundLamports +
    unclaimedSolTotal;
  const totalSatAllAtoms =
    liquidSatAtoms + totalStakedSatAtoms + unclaimedSatTotal;
  const totalBtcAllAtoms =
    liquidBtcAtoms + unclaimedMiningBtcTotal + claimableStakingBtcAtoms;

  // Lifetime claimed across settled rounds
  const lifetimeClaimed = useMemo(() => {
    let sol = 0n;
    let sat = 0n;
    let btc = 0n;
    for (const r of pastRounds) {
      sol += r.solClaimedLamports;
      sat += r.satClaimedAtoms;
      btc += r.btcClaimedAtoms;
    }
    return { sol, sat, btc };
  }, [pastRounds]);

  const perfData = useMemo(
    () =>
      computePortfolioPerformance(
        pastRounds,
        leaderboard,
        wallet?.publicKey,
        claimableStakingBtcAtoms,
        protoRoundBySlot,
      ),
    [
      pastRounds,
      leaderboard,
      wallet?.publicKey,
      claimableStakingBtcAtoms,
      protoRoundBySlot,
    ],
  );

  const activityFeed = useMemo(() => {
    const bySig = new Map<
      string,
      {
        key: string;
        label: string;
        subLabel?: string;
        roundSlot: number;
        createdAt: number;
        statusLabel: string;
        isFail: boolean;
        opMeta: ReturnType<typeof resolveOperationMeta>;
        txMeta: ReturnType<typeof resolveTxStatusMeta>;
        signature?: string;
      }
    >();
    const noSig: Array<{
      key: string;
      label: string;
      subLabel?: string;
      roundSlot: number;
      createdAt: number;
      statusLabel: string;
      isFail: boolean;
      opMeta: ReturnType<typeof resolveOperationMeta>;
      txMeta: ReturnType<typeof resolveTxStatusMeta>;
      signature?: string;
    }> = [];
    for (const h of history) {
      const st = humanizeTxStatus(h.status);
      const opMeta = resolveOperationMeta(h.kind);
      const txMeta = resolveTxStatusMeta(h.status, undefined, st.isFail);
      const parts: string[] = [];
      if (typeof h.amountSol === "number" && h.amountSol > 0) {
        parts.push(`${formatSolFloat(h.amountSol, { compact: true })} SOL`);
      }
      if (typeof h.amountSat === "number" && h.amountSat > 0) {
        parts.push(
          `${formatSatHuman(satToAtomsBig(h.amountSat).toString())} WENSAT`,
        );
      }
      if (typeof h.amountBtc === "number" && h.amountBtc > 0) {
        parts.push(
          `${formatBtcHuman(btcToAtomsBig(h.amountBtc).toString())} BTC`,
        );
      }
      const sig = h.txSignature?.trim() || undefined;
      const row = {
        key: sig || h.id,
        label: humanizeActivityKind(h.kind),
        subLabel: parts.length > 0 ? parts.join(" · ") : undefined,
        roundSlot: h.roundSlot,
        createdAt: h.createdAt,
        statusLabel: st.label,
        isFail: st.isFail,
        opMeta,
        txMeta,
        signature: sig,
      };
      if (sig) {
        const prev = bySig.get(sig);
        if (!prev || h.createdAt >= prev.createdAt) bySig.set(sig, row);
      } else {
        noSig.push(row);
      }
    }
    return [...noSig, ...bySig.values()].sort(
      (a, b) => b.createdAt - a.createdAt,
    );
  }, [history]);
  const activityCount = activityFeed.length;

  // Current round entries for Left Rail card
  const currentRoundEntries = useMemo(() => {
    if (!currentSlot) return [];
    const pool = settledItems.length > 0 ? settledItems : claimItems;
    const fromClaims = pool
      .filter((c) => c.roundSlot === currentSlot)
      .map((c) => ({
        key: `c-${c.shardId}-${c.page}-${c.entryRow}`,
        rangeLabel: c.selectionCode || RANGE_LABELS[c.selection] || "—",
        statusLabel: c.solClaimed
          ? "SOL returned"
          : round?.phase === "SETTLED"
            ? "Return claimable"
            : "Awaiting settlement",
        lamports: solToLamportsBig(c.stakedSol),
      }));
    if (fromClaims.length > 0) return fromClaims;
    return history
      .filter(
        (h) =>
          h.roundSlot === currentSlot &&
          String(h.status ?? "").toLowerCase() !== "failed" &&
          h.kind.toLowerCase().includes("commit"),
      )
      .map((h) => ({
        key: `h-${h.id}`,
        rangeLabel:
          typeof h.selection === "number" && h.selection >= 0 && h.selection < 5
            ? (RANGE_LABELS[h.selection] ?? "—")
            : "Sealed",
        statusLabel:
          round?.phase === "SETTLED"
            ? "Return claimable"
            : "Awaiting settlement",
        lamports: solToLamportsBig(h.amountSol),
      }));
  }, [currentSlot, settledItems, claimItems, history, round?.phase]);

  // Multi-asset registry (scales as additional WEN assets launch)
  const portfolioAssets = useMemo(
    () => [
      {
        id: "satcoin" as const,
        name: "Satcoin",
        symbol: "WENSAT",
        pair: "BTC / USD · 10m",
        icon: "/wen/sat-icon-small.svg",
        liquidNum: hasBalances
          ? formatSatHuman(liquidSatAtoms.toString())
          : "—",
        liquidTitle: exactTip(liquidSatAtoms.toString(), 9, "WENSAT"),
        stakedNum: staking
          ? formatSatHuman(totalStakedSatAtoms.toString())
          : "—",
        totalLabel: hasBalances
          ? `${formatSatHuman(totalSatAllAtoms.toString())} WENSAT`
          : "—",
        totalTitle: exactTip(totalSatAllAtoms.toString(), 9, "WENSAT"),
        netSolLabel: formatSignedSolWithUnit(perfData.netSolTotal),
        hitLabel:
          perfData.hitNum !== null ? `${perfData.hitNum.toFixed(1)}%` : "—",
      },
    ],
    [
      hasBalances,
      liquidSatAtoms,
      staking,
      totalStakedSatAtoms,
      totalSatAllAtoms,
      perfData.netSolTotal,
      perfData.hitNum,
    ],
  );

  const filteredPortfolioAssets = useMemo(() => {
    const q = assetQuery.trim().toLowerCase();
    if (!q) return portfolioAssets;
    return portfolioAssets.filter(
      (a) =>
        a.name.toLowerCase().includes(q) ||
        a.symbol.toLowerCase().includes(q) ||
        a.pair.toLowerCase().includes(q),
    );
  }, [portfolioAssets, assetQuery]);

  const isAllScope = assetScope === "all";
  // Unlock all 4 performance modes (WENSAT, BTC, Net SOL, Per-Round) in BOTH scopes!
  const effectivePerfMode: PerfMode = perfMode;

  const filteredRounds = useMemo(() => {
    if (historyFilter === "all") return pastRounds;
    if (historyFilter === "unclaimed") {
      return pastRounds.filter((r) => r.hasUnclaimed);
    }
    return pastRounds.filter(
      (r) => r.satAwardedAtoms > 0n || r.exactStakeLamports > 0n,
    );
  }, [pastRounds, historyFilter]);

  const visibleSessions = useMemo(() => {
    if (sessionsFilter === "active") return activeSessions;
    if (sessionsFilter === "closed") {
      return allSessions.filter((s) => s.status === "closed");
    }
    return allSessions;
  }, [allSessions, activeSessions, sessionsFilter]);

  const exportHistoryCsv = () => {
    if (!pastRounds.length || typeof document === "undefined") return;
    const csv = buildPortfolioCsv(pastRounds, protoRoundBySlot, roundNotes);
    const blob = new Blob([csv], { type: "text/csv;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `wen-portfolio-${assetScope}-${new Date().toISOString().slice(0, 10)}.csv`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  const openShareModal = () => {
    if (!wallet?.publicKey || !pastRounds.length) return;
    setSharePayload({
      title: isAllScope ? "Fased · All Assets" : "Fased · Satcoin",
      walletShort: `${wallet.publicKey.slice(0, 4)}…${wallet.publicKey.slice(-4)}`,
      rank: perfData.rank,
      rounds: pastRounds.length,
      hitPct: perfData.hitNum !== null ? `${perfData.hitNum.toFixed(1)}%` : "—",
      netSolLabel: formatSignedSolWithUnit(perfData.netSolTotal),
      satLabel: formatSatHuman(perfData.totSat.toString()),
      btcLabel: `${formatBtcHuman(perfData.totalBtcEarned.toString())} BTC`,
      bestStreak: perfData.bestStreak,
      clusterLabel: clusterShort,
      curvePoints: perfData.pts.map((p) => ({
        value: p.cumSat,
        isHit: p.isHit,
      })),
    });
  };

  const trimmedLookup = roundLookupInput.trim();
  const validLookup = /^(0|[1-9][0-9]*)$/.test(trimmedLookup);
  const handleLookupSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!validLookup) return;
    const targetSlot = Number(trimmedLookup);
    const existsInHistory = pastRounds.some((r) => r.roundSlot === targetSlot);
    if (existsInHistory) {
      setHistoryFilter("all");
      setExpandedSlot(targetSlot);
    } else if (onOpenRound) {
      onOpenRound(targetSlot);
    } else if (onNavigateMine) {
      onNavigateMine();
    }
    setRoundLookupInput("");
  };

  return (
    <section
      className="wrx-page wrx-portfolio-page mine-portfolio-terminal"
      aria-label="Portfolio"
    >
      {/* 1. Slim Pinned Multi-Asset Top Bar */}
      <div className="wrx-portfolio-topbar">
        <div className="wrx-portfolio-topbar-left">
          <button
            type="button"
            className="wrx-asset-select wrx-assets-picker-btn"
            aria-label={`${isAllScope ? "All Assets" : "Satcoin"} — Select portfolio asset scope`}
            aria-haspopup="dialog"
            onClick={() => setShowAssetModal(true)}
          >
            {isAllScope ? (
              <AllAssetsGridIcon />
            ) : (
              <img
                className="wrx-asset-logo"
                src="/wen/sat-icon-small.svg"
                alt=""
                width={20}
                height={20}
              />
            )}
            <span>{isAllScope ? "All Assets" : "Satcoin"}</span>
            <span className="wrx-caret" aria-hidden="true">
              ▾
            </span>
          </button>

          <div
            className="wrx-assets-topbar-stats"
            aria-label={
              isAllScope ? "Total wallet holdings" : "Satcoin summary"
            }
          >
            {isAllScope ? (
              <>
                <span
                  className="wrx-ticker-pair"
                  title="Total SOL (wallet + sessions + unclaimed)"
                >
                  <b>
                    {hasBalances
                      ? `${formatSolHuman(totalSolAllLamports.toString())} SOL`
                      : "—"}
                  </b>
                </span>
                <span
                  className="wrx-ticker-pair wrx-assets-stat-hide-md"
                  title="Total BTC (wallet + unclaimed mining & staking)"
                >
                  <b>
                    {hasBalances
                      ? `${formatBtcHuman(totalBtcAllAtoms.toString())} BTC`
                      : "—"}
                  </b>
                </span>
                <span
                  className="wrx-ticker-pair wrx-assets-stat-hide-lg"
                  title="Active WEN assets in portfolio"
                >
                  <b>
                    {portfolioAssets.length}{" "}
                    {portfolioAssets.length === 1 ? "asset" : "assets"}
                  </b>
                </span>
              </>
            ) : (
              <>
                <span
                  className="wrx-ticker-pair"
                  title="Total Satcoin (wallet + staked + unclaimed)"
                >
                  <b>
                    {hasBalances
                      ? `${formatSatHuman(totalSatAllAtoms.toString())} WENSAT`
                      : "—"}
                  </b>
                </span>
                <span
                  className="wrx-ticker-pair wrx-assets-stat-hide-md"
                  title="Satcoin Net SOL"
                >
                  <b
                    className={
                      perfData.netSolTotal >= 0n ? "wrx-lb-pos" : "wrx-lb-neg"
                    }
                  >
                    {formatSignedSolWithUnit(perfData.netSolTotal)}
                  </b>
                </span>
                {perfData.rank !== null && (
                  <span
                    className="wrx-ticker-pair wrx-assets-stat-hide-lg"
                    title="Satcoin global miner rank"
                  >
                    <b className="wrx-lb-pos">#{perfData.rank}</b>
                  </span>
                )}
              </>
            )}
          </div>
        </div>

        {wallet && pastRounds.length > 0 && (
          <div
            className="wrx-portfolio-topbar-kpis"
            aria-label="Portfolio performance KPIs"
          >
            <span className="wrx-assets-kpi-item">
              <em>{isAllScope ? t("Total rounds") : t("Rounds")}</em>
              <b>{pastRounds.length}</b>
            </span>
            {isAllScope ? (
              <span className="wrx-assets-kpi-item">
                <em>{t("Earned")}</em>
                <b
                  style={{ color: "var(--mine-w2-amber)" }}
                  title={exactTip(perfData.totalBtcEarned.toString(), 8, "BTC")}
                >
                  {formatBtcHuman(perfData.totalBtcEarned.toString())} BTC
                </b>
              </span>
            ) : (
              <span className="wrx-assets-kpi-item">
                <em>Mined</em>
                <b
                  className="wrx-lb-pos"
                  title={exactTip(perfData.totSat.toString(), 9, "WENSAT")}
                >
                  {formatSatHuman(perfData.totSat.toString())} WENSAT
                </b>
              </span>
            )}
            {perfData.retentionPct !== null ? (
              <span
                className="wrx-assets-kpi-item"
                title="Share of committed SOL returned after settlement (miss fees fund WENSAT & BTC rewards)"
              >
                <em>{t("SOL retained")}</em>
                <b
                  className={
                    perfData.retentionPct >= 95 ? "wrx-lb-pos" : undefined
                  }
                >
                  {perfData.retentionPct.toFixed(1)}%
                  <small
                    className="wrx-kpi-delta"
                    title={exactTip(perfData.netSolTotal.toString(), 9, "SOL")}
                  >
                    {formatSignedSolWithUnit(perfData.netSolTotal)}
                  </small>
                </b>
              </span>
            ) : (
              <span className="wrx-assets-kpi-item">
                <em>{isAllScope ? t("Net P&L") : t("Net SOL")}</em>
                <b
                  className={
                    perfData.netSolTotal >= 0n ? "wrx-lb-pos" : "wrx-lb-neg"
                  }
                  title={exactTip(perfData.netSolTotal.toString(), 9, "SOL")}
                >
                  {formatSignedSolWithUnit(perfData.netSolTotal)}
                </b>
              </span>
            )}
            <span
              className="wrx-assets-kpi-item"
              title="Share of committed SOL that landed directly on the winning range (99.5% return). Compare with Round Hit % in Insights, which counts any round with a winning range."
            >
              <em>{t("Exact hit %")}</em>
              <b>
                {perfData.hitNum !== null
                  ? `${perfData.hitNum.toFixed(1)}%`
                  : "—"}
                {!isAllScope &&
                  perfData.hitDelta !== null &&
                  Math.abs(perfData.hitDelta) >= 0.5 && (
                    <small
                      className={`wrx-kpi-delta ${perfData.hitDelta >= 0 ? "wrx-lb-pos" : "wrx-lb-neg"}`}
                      title="Compared to Satcoin global crowd win rate"
                    >
                      {perfData.hitDelta >= 0 ? "+" : "−"}
                      {Math.abs(perfData.hitDelta).toFixed(1)}%
                    </small>
                  )}
              </b>
            </span>
          </div>
        )}

        <div className="wrx-portfolio-topbar-right">
          {wallet && unclaimedBadgeCount > 0 && (
            <button
              type="button"
              className="wrx-primary wrx-asset-mine-cta wrx-portfolio-mobile-claim"
              disabled={busy}
              onClick={() =>
                onClaimAll(undefined, claimableStakingBtcAtoms > 0n)
              }
            >
              {t("Claim all")} ({unclaimedBadgeCount})
            </button>
          )}
          {wallet && pastRounds.length > 0 && (
            <button
              type="button"
              className="wrx-icon-btn wrx-topbar-ico-btn"
              aria-label="Share performance card"
              title="Share performance card"
              onClick={openShareModal}
            >
              <ShareNetworkIcon />
            </button>
          )}
          {wallet && (
            <button
              type="button"
              className="wrx-icon-btn wrx-topbar-ico-btn"
              aria-label="Wallet limits and policy"
              title="Wallet limits & policy"
              onClick={onOpenPolicy}
            >
              <SlidersHorizontal size={14} aria-hidden="true" />
            </button>
          )}
          {wallet?.publicKey && (
            <a
              className="wrx-icon-btn wrx-topbar-ico-btn"
              href={`https://solscan.io/account/${wallet.publicKey}${solscanCluster}`}
              target="_blank"
              rel="noreferrer"
              aria-label="Solscan"
              title="View on Solscan"
            >
              <ExternalLink size={14} aria-hidden="true" />
            </a>
          )}
          {wallet && (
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

      {/* 2. 3-Column Independently Scrollable Portfolio Terminal Deck */}
      <div
        className="wrx-portfolio-deck mine-portfolio-deck"
        data-mobile-tab={midTab}
      >
        {/* LEFT COLUMN: Wallet-Wide Capital OR Selected Asset Holdings */}
        <aside
          className="wrx-portfolio-left mine-portfolio-left"
          aria-label="Wallet balances and active positions"
        >
          {isAllScope ? (
            <>
              <article className="wrx-card wrx-asset-left-card">
                <header className="wrx-asset-side-head">
                  <h2>{t("Wallet")}</h2>
                </header>
                <div className="wrx-asset-block">
                  <dl className="wrx-asset-dl">
                    <div>
                      <dt>SOL</dt>
                      <dd
                        title={exactTip(liquidSolLamports.toString(), 9, "SOL")}
                      >
                        {hasBalances
                          ? formatSolHuman(liquidSolLamports.toString())
                          : "—"}
                      </dd>
                    </div>
                    <div>
                      <dt>BTC</dt>
                      <dd title={exactTip(liquidBtcAtoms.toString(), 8, "BTC")}>
                        {hasBalances
                          ? formatBtcHuman(liquidBtcAtoms.toString())
                          : "—"}
                      </dd>
                    </div>
                  </dl>
                </div>
              </article>

              <article className="wrx-card wrx-asset-left-card">
                <header className="wrx-asset-side-head">
                  <h2>
                    Assets{" "}
                    <span className="wrx-asset-head-val">
                      {portfolioAssets.length}
                    </span>
                  </h2>
                </header>
                <div className="wrx-side-list">
                  {portfolioAssets.map((asset) => {
                    const totSatHold = liquidSatAtoms + totalStakedSatAtoms;
                    const stakedFrac =
                      totSatHold > 0n
                        ? Math.min(
                            1,
                            Number((totalStakedSatAtoms * 1000n) / totSatHold) /
                              1000,
                          )
                        : 0;
                    const ringR = 15;
                    const ringCirc = 2 * Math.PI * ringR;
                    return (
                      <button
                        key={asset.id}
                        type="button"
                        className="wrx-portfolio-asset-row"
                        onClick={() => setAssetScope(asset.id)}
                        title={`Filter portfolio to ${asset.name} · ${Math.round(stakedFrac * 100)}% staked${unclaimedSatTotal > 0n ? ` · ${formatSatHuman(unclaimedSatTotal.toString())} unclaimed` : ""}`}
                      >
                        <span className="wrx-portfolio-asset-top">
                          <span className="wrx-portfolio-asset-id">
                            <span
                              className="wrx-pf-hold-ring"
                              aria-hidden="true"
                            >
                              <svg viewBox="0 0 38 38">
                                <circle
                                  cx="19"
                                  cy="19"
                                  r={ringR}
                                  fill="none"
                                  stroke="color-mix(in srgb, var(--mine-w2-pos) 35%, var(--wt-surface))"
                                  strokeWidth="3.2"
                                />
                                {stakedFrac > 0 && (
                                  <circle
                                    cx="19"
                                    cy="19"
                                    r={ringR}
                                    fill="none"
                                    stroke="var(--mine-w2-indigo)"
                                    strokeWidth="3.2"
                                    strokeLinecap="round"
                                    strokeDasharray={`${Math.max(2, ringCirc * stakedFrac).toFixed(2)} ${ringCirc.toFixed(2)}`}
                                    transform="rotate(-90 19 19)"
                                  />
                                )}
                              </svg>
                              <img
                                src={asset.icon}
                                alt=""
                                width={18}
                                height={18}
                              />
                            </span>
                            <b>{asset.name}</b>
                          </span>
                          <b
                            className="wrx-portfolio-asset-total"
                            title={asset.totalTitle}
                          >
                            {asset.totalLabel}
                          </b>
                        </span>
                        <span className="wrx-portfolio-asset-sub">
                          <small>
                            {asset.stakedNum} staked
                            {totSatHold > 0n
                              ? ` (${Math.round(stakedFrac * 100)}%)`
                              : ""}
                          </small>
                          <small title={asset.liquidTitle}>
                            {asset.liquidNum !== "—"
                              ? `${asset.liquidNum} liq`
                              : "—"}
                          </small>
                        </span>
                      </button>
                    );
                  })}
                </div>
              </article>
            </>
          ) : (
            <>
              <article className="wrx-card wrx-asset-left-card">
                <header className="wrx-asset-side-head">
                  <h2>Satcoin</h2>
                  {liquidSatAtoms > 0n && onNavigateStake && (
                    <button
                      type="button"
                      className="wrx-mini-link"
                      onClick={onNavigateStake}
                      title="Stake idle wallet Satcoin for BTC rewards"
                    >
                      Stake {formatSatHuman(liquidSatAtoms.toString())} →
                    </button>
                  )}
                </header>
                <div className="wrx-asset-block">
                  <dl className="wrx-asset-dl">
                    <div>
                      <dt>{t("Liquid")}</dt>
                      <dd
                        title={exactTip(liquidSatAtoms.toString(), 9, "WENSAT")}
                      >
                        {hasBalances
                          ? `${formatSatHuman(liquidSatAtoms.toString())} WENSAT`
                          : "—"}
                      </dd>
                    </div>
                    <div>
                      <dt>{t("Staked")}</dt>
                      <dd
                        title={exactTip(
                          totalStakedSatAtoms.toString(),
                          9,
                          "WENSAT",
                        )}
                      >
                        {staking
                          ? `${formatSatHuman(totalStakedSatAtoms.toString())} WENSAT`
                          : "—"}
                      </dd>
                    </div>
                    <div>
                      <dt>{t("Unclaimed")}</dt>
                      <dd
                        title={exactTip(
                          unclaimedSatTotal.toString(),
                          9,
                          "WENSAT",
                        )}
                      >
                        {formatSatHuman(unclaimedSatTotal.toString())} WENSAT
                      </dd>
                    </div>
                    <div>
                      <dt>{t("Total")}</dt>
                      <dd
                        className="wrx-lb-pos"
                        title={exactTip(
                          totalSatAllAtoms.toString(),
                          9,
                          "WENSAT",
                        )}
                      >
                        {hasBalances
                          ? `${formatSatHuman(totalSatAllAtoms.toString())} WENSAT`
                          : "—"}
                      </dd>
                    </div>
                  </dl>
                </div>
              </article>

              <article className="wrx-card wrx-asset-left-card">
                <header className="wrx-asset-side-head">
                  <h2>{t("Staking position")}</h2>
                  {onNavigateStake && (
                    <button
                      type="button"
                      className="wrx-mini-link"
                      onClick={onNavigateStake}
                    >
                      {t("Manage →")}
                    </button>
                  )}
                </header>
                <div className="wrx-asset-block">
                  <dl className="wrx-asset-dl">
                    <div>
                      <dt>{t("Active")}</dt>
                      <dd
                        title={exactTip(
                          activeStakedSatAtoms.toString(),
                          9,
                          "WENSAT",
                        )}
                      >
                        {staking
                          ? `${formatSatHuman(activeStakedSatAtoms.toString())} WENSAT`
                          : "—"}
                      </dd>
                    </div>
                    {pendingStakedSatAtoms > 0n && (
                      <div>
                        <dt>{t("Pending")}</dt>
                        <dd
                          title={exactTip(
                            pendingStakedSatAtoms.toString(),
                            9,
                            "WENSAT",
                          )}
                        >
                          {formatSatHuman(pendingStakedSatAtoms.toString())}{" "}
                          WENSAT
                        </dd>
                      </div>
                    )}
                    {stakingSharePct !== null && (
                      <div>
                        <dt>{t("Pool share")}</dt>
                        <dd>{stakingSharePct}%</dd>
                      </div>
                    )}
                    <div>
                      <dt>{t("Est. 24h")}</dt>
                      <dd>
                        {estDailyBtcAtoms > 0n
                          ? `${formatBtcHuman(estDailyBtcAtoms.toString())} BTC`
                          : "—"}
                      </dd>
                    </div>
                    <div>
                      <dt>Claimable</dt>
                      <dd
                        className={
                          claimableStakingBtcAtoms > 0n
                            ? "wrx-lb-pos"
                            : undefined
                        }
                        title={exactTip(
                          claimableStakingBtcAtoms.toString(),
                          8,
                          "BTC",
                        )}
                      >
                        {formatBtcHuman(claimableStakingBtcAtoms.toString())}{" "}
                        BTC
                      </dd>
                    </div>
                  </dl>
                </div>
              </article>
            </>
          )}

          <article className="wrx-card wrx-asset-left-card">
            <header className="wrx-asset-side-head">
              <h2>
                Sessions{" "}
                {activeSessions.length > 0 && (
                  <span className="wrx-tab-count">{activeSessions.length}</span>
                )}
              </h2>
              <div className="wrx-side-head-actions">
                {wallet && onRefresh && (
                  <button
                    type="button"
                    className="wrx-icon-btn wrx-icon-btn-sm"
                    aria-label="Refresh sessions"
                    title="Refresh sessions"
                    disabled={busy}
                    onClick={onRefresh}
                  >
                    <RecoverIcon />
                  </button>
                )}
                <button
                  type="button"
                  className="wrx-mini-link"
                  onClick={() => setMidTab("sessions")}
                >
                  All →
                </button>
              </div>
            </header>
            <div className="wrx-asset-block">
              <dl className="wrx-asset-dl">
                <div>
                  <dt>Available</dt>
                  <dd
                    title={exactTip(sessionAvailLamports.toString(), 9, "SOL")}
                  >
                    {formatSolHuman(sessionAvailLamports.toString())} SOL
                  </dd>
                </div>
                <div>
                  <dt>In round</dt>
                  <dd
                    title={exactTip(
                      sessionInRoundLamports.toString(),
                      9,
                      "SOL",
                    )}
                  >
                    {formatSolHuman(sessionInRoundLamports.toString())} SOL
                  </dd>
                </div>
              </dl>
            </div>
          </article>

          <article className="wrx-card wrx-asset-left-card">
            <header className="wrx-asset-side-head">
              <h2>Current round #{currentSlot > 0 ? currentSlot : "—"}</h2>
              {onNavigateMine && (
                <button
                  type="button"
                  className="wrx-mini-link"
                  onClick={onNavigateMine}
                >
                  Open Mine →
                </button>
              )}
            </header>
            {currentRoundEntries.length > 0 ? (
              <div className="wrx-side-list">
                {currentRoundEntries.map((entry) => (
                  <div className="wrx-side-row" key={entry.key}>
                    <span className="wrx-side-rank">{entry.rangeLabel}</span>
                    <span className="wrx-side-hit">{entry.statusLabel}</span>
                    <span />
                    <b title={exactTip(entry.lamports.toString(), 9, "SOL")}>
                      {formatSolHuman(entry.lamports.toString())} SOL
                    </b>
                  </div>
                ))}
              </div>
            ) : (
              <p className="wrx-muted-line">No active entries in this round.</p>
            )}
          </article>

          {wallet &&
            (() => {
              const perRoundLamports =
                wallet.policy.mining?.maxSolPerRoundLamports ??
                wallet.policy.solCap?.maxPerTxRaw ??
                "0";
              const dailyLamports =
                wallet.policy.mining?.maxDailySolLamports ??
                wallet.policy.solCap?.maxDailyRaw ??
                "0";
              const autoClaimOn = Boolean(wallet.policy.mining?.autoClaim);
              return (
                <article className="wrx-card wrx-asset-left-card">
                  <header className="wrx-asset-side-head">
                    <h2>Wallet limits</h2>
                    <button
                      type="button"
                      className="wrx-mini-link"
                      onClick={onOpenPolicy}
                    >
                      Edit →
                    </button>
                  </header>
                  <div className="wrx-asset-block">
                    <dl className="wrx-asset-dl">
                      <div>
                        <dt>Approval</dt>
                        <dd>
                          {humanizeApprovalMode(wallet.policy.approvalMode)}
                        </dd>
                      </div>
                      <div>
                        <dt>Per round</dt>
                        <dd title={exactTip(perRoundLamports, 9, "SOL")}>
                          {formatSolHuman(perRoundLamports)} SOL
                        </dd>
                      </div>
                      <div>
                        <dt>Daily</dt>
                        <dd title={exactTip(dailyLamports, 9, "SOL")}>
                          {formatSolHuman(dailyLamports)} SOL
                        </dd>
                      </div>
                      <div>
                        <dt>Auto-claim</dt>
                        <dd>{autoClaimOn ? "On" : "Off"}</dd>
                      </div>
                    </dl>
                  </div>
                </article>
              );
            })()}
        </aside>

        {/* MIDDLE COLUMN: Wallet-Wide OR Per-Asset Analytics + Sticky History | Sessions | Activity */}
        <div className="wrx-portfolio-mid mine-portfolio-mid">
          {wallet &&
            pastRounds.length > 0 &&
            (() => {
              const {
                pts,
                totSat,
                totalBtcEarned,
                netSolTotal,
                wensatPer001Sol,
                bestRange,
                rangeAvgPcts,
                costSolPerSat,
                bestStreak,
                winRounds,
              } = perfData;
              const W = 520;
              const H = 132;
              const padL = 8;
              const padR = 8;
              const padT = 14;
              const padB = 24;
              const plotW = W - padL - padR;
              const plotH = H - padT - padB;
              const stepX = pts.length > 1 ? plotW / (pts.length - 1) : 0;
              const vals = pts.map((p) =>
                effectivePerfMode === "sat"
                  ? p.cumSat
                  : effectivePerfMode === "btc"
                    ? p.cumBtc
                    : effectivePerfMode === "sol"
                      ? p.cumNetSol
                      : p.roundNetSol,
              );
              const isNonNegMode =
                effectivePerfMode === "sat" || effectivePerfMode === "btc";
              const minVal = isNonNegMode ? 0 : Math.min(0, ...vals);
              const maxVal =
                effectivePerfMode === "btc"
                  ? Math.max(0.000001, ...vals)
                  : Math.max(0.01, ...vals);
              const span = Math.max(
                effectivePerfMode === "btc" ? 1e-8 : 0.0001,
                maxVal - minVal,
              );
              const toY = (v: number) =>
                padT + plotH - 8 - ((v - minVal) / span) * (plotH - 8);
              const zeroY = toY(0);
              const svgPts = pts.map((p, i) => ({
                x: padL + (pts.length > 1 ? i * stepX : plotW / 2),
                y: toY(
                  effectivePerfMode === "sat"
                    ? p.cumSat
                    : effectivePerfMode === "btc"
                      ? p.cumBtc
                      : p.cumNetSol,
                ),
                p,
              }));
              const clampY = (v: number) =>
                Math.max(padT, Math.min(padT + plotH - 8, v));
              const smoothCurveD = (() => {
                if (svgPts.length === 0) return "";
                if (svgPts.length === 1) {
                  return `M ${svgPts[0].x.toFixed(1)} ${svgPts[0].y.toFixed(1)}`;
                }
                let d = `M ${svgPts[0].x.toFixed(1)} ${svgPts[0].y.toFixed(1)}`;
                for (let i = 0; i < svgPts.length - 1; i++) {
                  const p0 = svgPts[Math.max(0, i - 1)];
                  const p1 = svgPts[i];
                  const p2 = svgPts[i + 1];
                  const p3 = svgPts[Math.min(svgPts.length - 1, i + 2)];
                  const c1x = p1.x + (p2.x - p0.x) / 6;
                  const c1y = clampY(p1.y + (p2.y - p0.y) / 6);
                  const c2x = p2.x - (p3.x - p1.x) / 6;
                  const c2y = clampY(p2.y - (p3.y - p1.y) / 6);
                  d += ` C ${c1x.toFixed(1)} ${c1y.toFixed(1)}, ${c2x.toFixed(1)} ${c2y.toFixed(1)}, ${p2.x.toFixed(1)} ${p2.y.toFixed(1)}`;
                }
                return d;
              })();
              const baseLineY = padT + plotH - 8;
              const areaFillD =
                svgPts.length > 1
                  ? `${smoothCurveD} L ${svgPts[svgPts.length - 1].x.toFixed(1)} ${baseLineY.toFixed(1)} L ${svgPts[0].x.toFixed(1)} ${baseLineY.toFixed(1)} Z`
                  : "";
              const isBtcMode = effectivePerfMode === "btc";
              const isPositiveTone =
                effectivePerfMode === "sat" || netSolTotal >= 0n;
              const strokeColor = isBtcMode
                ? "url(#wrxPfStrokeBtc)"
                : isPositiveTone
                  ? "url(#wrxPfStrokePos)"
                  : "url(#wrxPfStrokeNeg)";
              const areaUrl = isBtcMode
                ? "url(#wrxPfAreaBtc)"
                : isPositiveTone
                  ? "url(#wrxPfAreaPos)"
                  : "url(#wrxPfAreaNeg)";
              const glowColor = isBtcMode
                ? "var(--mine-w2-amber)"
                : isPositiveTone
                  ? "var(--mine-w2-sky)"
                  : "var(--mine-w2-neg)";
              const lossRounds = Math.max(0, pastRounds.length - winRounds);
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
                  : effectivePerfMode === "btc"
                    ? hoveredPt.cumBtc
                    : effectivePerfMode === "sol"
                      ? hoveredPt.cumNetSol
                      : hoveredPt.roundNetSol
                : null;

              const onPerfSvgMove = (e: React.MouseEvent<SVGSVGElement>) => {
                if (!pts.length) return;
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
              };

              return (
                <>
                  <article className="wrx-card wrx-chart-card">
                    <header>
                      <div className="wrx-perf-head-l">
                        <h2>
                          {isAllScope
                            ? t("Wallet performance")
                            : t("Satcoin performance")}
                        </h2>
                        {hoveredPt && hoveredVal !== null && (
                          <span className="wrx-perf-hover-readout">
                            #{hoveredPt.slot} ·{" "}
                            {effectivePerfMode === "sat"
                              ? `${hoveredVal.toFixed(2)} WENSAT`
                              : effectivePerfMode === "btc"
                                ? `${hoveredVal.toFixed(6)} BTC`
                                : `${hoveredVal >= 0 ? "+" : "−"}${Math.abs(hoveredVal).toFixed(4)} SOL`}
                          </span>
                        )}
                      </div>
                      <div
                        className="wrx-proto-toggle wrx-side-mini-toggle"
                        role="group"
                        aria-label="Performance metric"
                      >
                        <button
                          type="button"
                          aria-pressed={effectivePerfMode === "sat"}
                          onClick={() => setPerfMode("sat")}
                        >
                          WENSAT
                        </button>
                        <button
                          type="button"
                          aria-pressed={effectivePerfMode === "btc"}
                          onClick={() => setPerfMode("btc")}
                        >
                          BTC
                        </button>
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
                    </header>

                    <div className="wrx-portfolio-econ-strip">
                      {isAllScope ? (
                        <>
                          <span title="Mining efficiency: WENSAT earned per 0.01 net SOL spent">
                            <em>WENSAT / 0.01 SOL</em>
                            <b
                              className={
                                wensatPer001Sol === null && totSat > 0n
                                  ? "wrx-lb-pos"
                                  : undefined
                              }
                            >
                              {totSat > 0n
                                ? wensatPer001Sol !== null
                                  ? wensatPer001Sol.toFixed(1)
                                  : "Net +SOL"
                                : "—"}
                            </b>
                          </span>
                          <span
                            title={
                              bestRange
                                ? `Range ${bestRange.letter}: ${bestRange.hits} wins (${bestRange.ratePct}% hit rate when played)`
                                : "Winning range breakdown once settled rounds match"
                            }
                          >
                            <em>Best range</em>
                            <b
                              style={
                                bestRange
                                  ? {
                                      color:
                                        RANGE_SPECTRUM_COLORS[bestRange.index],
                                    }
                                  : undefined
                              }
                            >
                              {bestRange
                                ? `Range ${bestRange.letter} (${bestRange.hits}W)`
                                : "—"}
                            </b>
                          </span>
                          <span>
                            <em>Hit rounds</em>
                            <b>
                              {winRounds} / {pastRounds.length}
                            </b>
                          </span>
                          <span>
                            <em>Best streak</em>
                            <b>{bestStreak}</b>
                          </span>
                        </>
                      ) : (
                        <>
                          <span
                            title={
                              costSolPerSat !== null
                                ? `Mining efficiency (${costSolPerSat.toFixed(4)} SOL / WENSAT)`
                                : "Mining efficiency: WENSAT earned per 0.01 net SOL spent"
                            }
                          >
                            <em>WENSAT / 0.01 SOL</em>
                            <b
                              className={
                                wensatPer001Sol === null && totSat > 0n
                                  ? "wrx-lb-pos"
                                  : undefined
                              }
                            >
                              {totSat > 0n
                                ? wensatPer001Sol !== null
                                  ? wensatPer001Sol.toFixed(1)
                                  : "Net +SOL"
                                : "—"}
                            </b>
                          </span>
                          <span
                            title={
                              bestRange
                                ? `Range ${bestRange.letter}: ${bestRange.hits} wins (${bestRange.ratePct}% hit rate when played)`
                                : "Winning range breakdown once settled rounds match"
                            }
                          >
                            <em>Best range</em>
                            <b
                              style={
                                bestRange
                                  ? {
                                      color:
                                        RANGE_SPECTRUM_COLORS[bestRange.index],
                                    }
                                  : undefined
                              }
                            >
                              {bestRange
                                ? `Range ${bestRange.letter} (${bestRange.hits}W)`
                                : "—"}
                            </b>
                          </span>
                          <span title="Total BTC earned from Satcoin mining + staking">
                            <em>Earned</em>
                            <b style={{ color: "var(--mine-w2-amber)" }}>
                              {formatBtcHuman(totalBtcEarned.toString())} BTC
                            </b>
                          </span>
                          <span>
                            <em>
                              {bestStreak > 0 ? "Best streak" : "Hit rounds"}
                            </em>
                            <b>
                              {bestStreak > 0
                                ? bestStreak
                                : `${winRounds} / ${pastRounds.length}`}
                            </b>
                          </span>
                        </>
                      )}
                    </div>

                    <svg
                      className="wrx-asset-svg wrx-interactive-svg"
                      viewBox={`0 0 ${W} ${H}`}
                      role="img"
                      aria-label={
                        isAllScope
                          ? "Wallet performance chart"
                          : "Satcoin performance chart"
                      }
                      onMouseMove={onPerfSvgMove}
                      onMouseLeave={() => setHoveredPerfIdx(null)}
                    >
                      <defs>
                        <linearGradient
                          id="wrxPfStrokePos"
                          x1="0%"
                          y1="0%"
                          x2="100%"
                          y2="0%"
                        >
                          <stop offset="0%" stopColor="var(--mine-w2-indigo)" />
                          <stop offset="52%" stopColor="var(--mine-w2-sky)" />
                          <stop offset="100%" stopColor="var(--mine-w2-pos)" />
                        </linearGradient>
                        <linearGradient
                          id="wrxPfStrokeNeg"
                          x1="0%"
                          y1="0%"
                          x2="100%"
                          y2="0%"
                        >
                          <stop offset="0%" stopColor="var(--mine-w2-indigo)" />
                          <stop offset="55%" stopColor="var(--mine-w2-neg)" />
                          <stop offset="100%" stopColor="var(--mine-w2-neg)" />
                        </linearGradient>
                        <linearGradient
                          id="wrxPfAreaPos"
                          x1="0%"
                          y1="0%"
                          x2="0%"
                          y2="100%"
                        >
                          <stop
                            offset="0%"
                            stopColor="var(--mine-w2-pos)"
                            stopOpacity="0.28"
                          />
                          <stop
                            offset="55%"
                            stopColor="var(--mine-w2-sky)"
                            stopOpacity="0.10"
                          />
                          <stop
                            offset="100%"
                            stopColor="var(--mine-w2-indigo)"
                            stopOpacity="0"
                          />
                        </linearGradient>
                        <linearGradient
                          id="wrxPfAreaNeg"
                          x1="0%"
                          y1="0%"
                          x2="0%"
                          y2="100%"
                        >
                          <stop
                            offset="0%"
                            stopColor="var(--mine-w2-neg)"
                            stopOpacity="0.22"
                          />
                          <stop
                            offset="65%"
                            stopColor="var(--mine-w2-indigo)"
                            stopOpacity="0.06"
                          />
                          <stop
                            offset="100%"
                            stopColor="var(--mine-w2-indigo)"
                            stopOpacity="0"
                          />
                        </linearGradient>
                        <linearGradient
                          id="wrxPfStrokeBtc"
                          x1="0%"
                          y1="0%"
                          x2="100%"
                          y2="0%"
                        >
                          <stop offset="0%" stopColor="var(--mine-w2-amber)" />
                          <stop offset="55%" stopColor="var(--mine-w2-amber)" />
                          <stop offset="100%" stopColor="var(--mine-w2-sky)" />
                        </linearGradient>
                        <linearGradient
                          id="wrxPfAreaBtc"
                          x1="0%"
                          y1="0%"
                          x2="0%"
                          y2="100%"
                        >
                          <stop
                            offset="0%"
                            stopColor="var(--mine-w2-amber)"
                            stopOpacity="0.28"
                          />
                          <stop
                            offset="60%"
                            stopColor="var(--mine-w2-amber)"
                            stopOpacity="0.10"
                          />
                          <stop
                            offset="100%"
                            stopColor="var(--mine-w2-amber)"
                            stopOpacity="0"
                          />
                        </linearGradient>
                        <linearGradient
                          id="wrxPfBarPos"
                          x1="0%"
                          y1="0%"
                          x2="0%"
                          y2="100%"
                        >
                          <stop offset="0%" stopColor="var(--mine-w2-pos)" />
                          <stop
                            offset="100%"
                            stopColor="var(--mine-w2-sky)"
                            stopOpacity="0.55"
                          />
                        </linearGradient>
                        <linearGradient
                          id="wrxPfBarNeg"
                          x1="0%"
                          y1="0%"
                          x2="0%"
                          y2="100%"
                        >
                          <stop offset="0%" stopColor="var(--mine-w2-neg)" />
                          <stop
                            offset="100%"
                            stopColor="var(--mine-w2-neg)"
                            stopOpacity="0.45"
                          />
                        </linearGradient>
                      </defs>
                      {!isNonNegMode && (
                        <line
                          x1={padL}
                          y1={zeroY}
                          x2={W - padR}
                          y2={zeroY}
                          stroke="var(--wt-muted)"
                          strokeWidth="1"
                          strokeDasharray="3 3"
                          opacity="0.42"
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
                          opacity="0.35"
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
                              rx="3"
                              fill={
                                v >= 0
                                  ? "url(#wrxPfBarPos)"
                                  : "url(#wrxPfBarNeg)"
                              }
                              opacity={
                                hoveredPerfIdx === null || hoveredPerfIdx === i
                                  ? "1"
                                  : "0.58"
                              }
                            >
                              <title>{`#${p.slot}: ${v >= 0 ? "+" : "−"}${Math.abs(v).toFixed(4)} SOL`}</title>
                            </rect>
                          );
                        })
                      ) : (
                        <>
                          {areaFillD && <path d={areaFillD} fill={areaUrl} />}
                          {svgPts.length > 1 && smoothCurveD && (
                            <>
                              <path
                                fill="none"
                                stroke={glowColor}
                                strokeWidth="5"
                                strokeLinecap="round"
                                opacity="0.14"
                                d={smoothCurveD}
                              />
                              <path
                                fill="none"
                                stroke={strokeColor}
                                strokeWidth="2.2"
                                strokeLinecap="round"
                                strokeLinejoin="round"
                                d={smoothCurveD}
                              />
                            </>
                          )}
                          {svgPts.map((pt, i) => {
                            const isHov = hoveredPerfIdx === i;
                            const isLast = i === svgPts.length - 1;
                            const dotColor = isBtcMode
                              ? "var(--mine-w2-amber)"
                              : pt.p.isHit
                                ? "var(--mine-w2-pos)"
                                : "var(--mine-w2-neg)";
                            return (
                              <g key={pt.p.slot}>
                                {(isHov || isLast) && (
                                  <circle
                                    cx={pt.x}
                                    cy={pt.y}
                                    r={isHov ? "8" : "6.5"}
                                    fill={dotColor}
                                    opacity={isHov ? "0.24" : "0.18"}
                                  />
                                )}
                                <circle
                                  cx={pt.x}
                                  cy={pt.y}
                                  r={isHov ? "4.2" : isLast ? "3.4" : "2.1"}
                                  fill={dotColor}
                                  stroke="var(--wt-surface)"
                                  strokeWidth={isHov || isLast ? "1.3" : "0.8"}
                                  opacity={
                                    isHov || isLast || hoveredPerfIdx === null
                                      ? "1"
                                      : "0.55"
                                  }
                                >
                                  <title>{`#${pt.p.slot}: ${pt.p.cumSat.toFixed(2)} WENSAT · ${pt.p.cumBtc.toFixed(6)} BTC · ${pt.p.cumNetSol >= 0 ? "+" : "−"}${Math.abs(pt.p.cumNetSol).toFixed(4)} SOL · ${pt.p.isHit ? "Hit" : "Miss"}`}</title>
                                </circle>
                              </g>
                            );
                          })}
                        </>
                      )}
                      {/* Baseline win/loss micro-ticks across all modes */}
                      <line
                        x1={padL}
                        y1={padT + plotH}
                        x2={W - padR}
                        y2={padT + plotH}
                        stroke="var(--wt-border)"
                        strokeWidth="1"
                      />
                      {svgPts.map((pt, i) => {
                        const tx =
                          effectivePerfMode === "bars"
                            ? padL + i * barSlot + barSlot / 2
                            : pt.x;
                        const isHov = hoveredPerfIdx === i;
                        return (
                          <rect
                            key={`tick-${pt.p.slot}`}
                            x={tx - 1.4}
                            y={padT + plotH - (isHov ? 6.5 : 4.5)}
                            width="2.8"
                            height={isHov ? 6.5 : 4.5}
                            rx="1.4"
                            fill={
                              pt.p.isHit
                                ? "var(--mine-w2-pos)"
                                : "var(--mine-w2-neg)"
                            }
                            opacity={isHov ? "1" : "0.82"}
                          >
                            <title>{`#${pt.p.slot} · ${pt.p.isHit ? "Win" : "Miss"}`}</title>
                          </rect>
                        );
                      })}
                      <text
                        x={padL}
                        y={H - 6}
                        fill="var(--wt-muted)"
                        fontSize="9.5"
                      >
                        #{pts[0].slot}
                      </text>
                      <text
                        x={W / 2}
                        y={H - 6}
                        textAnchor="middle"
                        fill="var(--wt-text-2)"
                        fontSize="9.5"
                        fontWeight="600"
                      >
                        {winRounds}W · {lossRounds}L
                      </text>
                      <text
                        x={W - padR}
                        y={H - 6}
                        textAnchor="end"
                        fill="var(--wt-muted)"
                        fontSize="9.5"
                      >
                        #{pts[pts.length - 1].slot}
                      </text>
                    </svg>

                    {!isAllScope && rangeAvgPcts && (
                      <div
                        className="wrx-portfolio-range-strip"
                        aria-label="Your average allocation A through E"
                      >
                        {(["A", "B", "C", "D", "E"] as const).map(
                          (letter, i) => (
                            <div
                              key={letter}
                              className="wrx-portfolio-range-cell"
                              title={`Avg allocation ${letter}: ${rangeAvgPcts[i]}%`}
                            >
                              <span style={{ color: RANGE_SPECTRUM_COLORS[i] }}>
                                {letter}
                              </span>
                              <div className="wrx-portfolio-range-bar">
                                <i
                                  style={{
                                    width: `${Math.max(rangeAvgPcts[i] > 0 ? 6 : 0, rangeAvgPcts[i])}%`,
                                    background: RANGE_SPECTRUM_COLORS[i],
                                  }}
                                />
                              </div>
                              <b>{rangeAvgPcts[i]}%</b>
                            </div>
                          ),
                        )}
                      </div>
                    )}
                  </article>
                </>
              );
            })()}

          {/* Sticky Middle Navigation Toolbar */}
          <div className="wrx-portfolio-mid-head">
            <div
              className="wrx-proto-toggle wrx-assets-tabs"
              role="group"
              aria-label="Portfolio sections"
            >
              {(
                [
                  "journal",
                  "wallet",
                  "claim",
                  "history",
                  "sessions",
                  "activity",
                ] as const
              ).map((tabId) => (
                <button
                  key={tabId}
                  type="button"
                  className={
                    tabId === "wallet" || tabId === "claim"
                      ? "wrx-assets-mobile-only-tab"
                      : undefined
                  }
                  aria-pressed={midTab === tabId}
                  onClick={() => setMidTab(tabId)}
                >
                  {tabId === "journal"
                    ? t("Insights")
                    : tabId === "wallet"
                      ? "Wallet"
                      : tabId === "claim"
                        ? t("Claim")
                        : tabId === "history"
                          ? t("History")
                          : tabId === "sessions"
                            ? t("Sessions")
                            : t("Activity")}
                  {tabId === "claim" && unclaimedBadgeCount > 0 && (
                    <span className="wrx-tab-count is-alert">
                      {unclaimedBadgeCount}
                    </span>
                  )}
                  {tabId === "history" && pastRounds.length > 0 && (
                    <span className="wrx-tab-count">{pastRounds.length}</span>
                  )}
                  {tabId === "sessions" && activeSessions.length > 0 && (
                    <span className="wrx-tab-count">
                      {activeSessions.length}
                    </span>
                  )}
                  {tabId === "activity" && activityCount > 0 && (
                    <span className="wrx-tab-count">{activityCount}</span>
                  )}
                </button>
              ))}
            </div>

            {midTab === "history" && wallet && (
              <div className="wrx-portfolio-hist-tools">
                <div
                  className="wrx-proto-toggle wrx-side-mini-toggle"
                  role="group"
                  aria-label="Filter history"
                >
                  <button
                    type="button"
                    aria-pressed={historyFilter === "all"}
                    onClick={() => setHistoryFilter("all")}
                  >
                    {t("All")}
                  </button>
                  <button
                    type="button"
                    aria-pressed={historyFilter === "unclaimed"}
                    onClick={() => setHistoryFilter("unclaimed")}
                  >
                    {t("Unclaimed")}
                  </button>
                  <button
                    type="button"
                    aria-pressed={historyFilter === "wins"}
                    onClick={() => setHistoryFilter("wins")}
                  >
                    {t("Wins")}
                  </button>
                </div>
                {pastRounds.length > 0 && (
                  <button
                    type="button"
                    className="wrx-share-card-btn"
                    onClick={exportHistoryCsv}
                    title="Download settled rounds as CSV"
                  >
                    CSV ↓
                  </button>
                )}
                <form className="wrx-inline-form" onSubmit={handleLookupSubmit}>
                  <label>
                    {t("Round #")}
                    <input
                      name="roundSlot"
                      inputMode="numeric"
                      value={roundLookupInput}
                      placeholder={currentSlot > 0 ? String(currentSlot) : "0"}
                      onChange={(e) => setRoundLookupInput(e.target.value)}
                    />
                  </label>
                  <button type="submit" disabled={!validLookup || busy}>
                    {t("Open round #")}
                  </button>
                </form>
              </div>
            )}

            {midTab === "sessions" && wallet && onRefresh && (
              <button
                type="button"
                className="wrx-icon-btn wrx-topbar-ico-btn"
                aria-label="Refresh sessions"
                title="Refresh sessions"
                disabled={busy}
                onClick={onRefresh}
              >
                <RecoverIcon />
              </button>
            )}
          </div>

          {/* Records Container Card */}
          <div className="wrx-card wrx-portfolio-records">
            {!wallet ? (
              <div className="wrx-empty">
                <h2>{t("No mining wallet selected")}</h2>
                <button
                  type="button"
                  className="wrx-primary"
                  onClick={onAddWallet ?? onOpenPolicy}
                >
                  {t("+ Add Mining Wallet")}
                </button>
              </div>
            ) : midTab === "history" ? (
              <section className="wrx-history-section">
                {filteredRounds.length > 0 ? (
                  <div className="wrx-entry-table-scroll">
                    <table
                      className="wrx-entry-table wrx-proto-table"
                      aria-label="Mining history"
                    >
                      <thead>
                        <tr>
                          {isAllScope && <th>Asset</th>}
                          <th>{t("Round")}</th>
                          <th>{t("Entries")}</th>
                          <th>{t("Committed")}</th>
                          <th>{t("Net SOL")}</th>
                          <th>{t("WENSAT")}</th>
                          <th>{t("BTC")}</th>
                          <th>{t("Action")}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {filteredRounds.map((r) => {
                          const isExpanded = expandedSlot === r.roundSlot;
                          const net = r.solReturnLamports - r.committedLamports;
                          const netCls =
                            net > 0n
                              ? "wrx-pnl-pos"
                              : net < 0n
                                ? "wrx-pnl-neg"
                                : "wrx-pnl-flat";
                          const winR = r.winningRange;
                          return (
                            <React.Fragment key={r.roundSlot}>
                              <tr
                                tabIndex={0}
                                className={`wrx-lb-round-row${isExpanded ? " is-selected" : ""}`}
                                onClick={() =>
                                  setExpandedSlot((prev) =>
                                    prev === r.roundSlot ? null : r.roundSlot,
                                  )
                                }
                                onKeyDown={(ev) => {
                                  if (ev.key === "Enter" || ev.key === " ") {
                                    ev.preventDefault();
                                    setExpandedSlot((prev) =>
                                      prev === r.roundSlot ? null : r.roundSlot,
                                    );
                                  }
                                }}
                                title="Click to expand round entries"
                              >
                                {isAllScope && (
                                  <td>
                                    <span className="wrx-hist-asset-cell">
                                      <img
                                        src="/wen/sat-icon-small.svg"
                                        alt=""
                                        width={14}
                                        height={14}
                                      />
                                      <span>Satcoin</span>
                                    </span>
                                  </td>
                                )}
                                <th scope="row">
                                  <span className="wrx-hist-slot-cell">
                                    <span>#{r.roundSlot}</span>
                                    {roundNotes[String(r.roundSlot)] && (
                                      <i
                                        className="wrx-note-dot"
                                        title={roundNotes[String(r.roundSlot)]}
                                        aria-label="Has note"
                                      />
                                    )}
                                    {winR !== null && winR >= 0 && winR < 5 && (
                                      <span
                                        className="wrx-lb-range-pill"
                                        style={{
                                          color: RANGE_SPECTRUM_COLORS[winR],
                                          borderColor: `color-mix(in srgb, ${RANGE_SPECTRUM_COLORS[winR]} 35%, transparent)`,
                                        }}
                                      >
                                        {RANGE_LABELS[winR]}
                                      </span>
                                    )}
                                  </span>
                                </th>
                                <td>{r.entryCount}</td>
                                <td
                                  title={exactTip(
                                    r.committedLamports.toString(),
                                    9,
                                    "SOL",
                                  )}
                                >
                                  {r.committedLamports > 0n
                                    ? `${formatSolHuman(r.committedLamports.toString())} SOL`
                                    : "—"}
                                </td>
                                <td
                                  className={netCls}
                                  title={`Returned ${formatRetailAmount(r.solReturnLamports.toString(), 9) ?? "0"} SOL`}
                                >
                                  {formatSignedSolLamports(net)}
                                </td>
                                <td
                                  title={exactTip(
                                    r.satAwardedAtoms.toString(),
                                    9,
                                    "WENSAT",
                                  )}
                                >
                                  {formatSatHuman(r.satAwardedAtoms.toString())}
                                </td>
                                <td
                                  title={exactTip(
                                    r.btcAcquiredAtoms.toString(),
                                    8,
                                    "BTC",
                                  )}
                                >
                                  {r.btcAcquiredAtoms > 0n
                                    ? formatBtcHuman(
                                        r.btcAcquiredAtoms.toString(),
                                      )
                                    : "—"}
                                </td>
                                <td onClick={(ev) => ev.stopPropagation()}>
                                  <div className="wrx-past-row-actions">
                                    {r.hasUnclaimed && (
                                      <button
                                        type="button"
                                        className="wrx-table-cta is-claim"
                                        disabled={busy}
                                        onClick={() => {
                                          const slotItems = claimItems.filter(
                                            (c) => c.roundSlot === r.roundSlot,
                                          );
                                          const readySol = slotItems.find(
                                            (c) =>
                                              !c.solClaimed &&
                                              bigStr(c.solLamports) > 0n,
                                          );
                                          const readySat = slotItems.find(
                                            (c) =>
                                              bigStr(c.vestedSatAtoms) > 0n,
                                          );
                                          const readyBtc = slotItems.find(
                                            (c) =>
                                              !c.btcClaimed &&
                                              bigStr(c.btcAtoms) > 0n,
                                          );
                                          const readyCount =
                                            (readySol ? 1 : 0) +
                                            (readySat ? 1 : 0) +
                                            (readyBtc ? 1 : 0);
                                          if (
                                            readyCount === 1 &&
                                            onClaimAsset
                                          ) {
                                            if (readySol) {
                                              onClaimAsset("sol", readySol);
                                            } else if (readySat) {
                                              onClaimAsset("sat", readySat);
                                            } else if (readyBtc) {
                                              onClaimAsset("btc", readyBtc);
                                            }
                                          } else {
                                            onClaimAll(r.roundSlot, false);
                                          }
                                        }}
                                      >
                                        {t("Claim")}
                                      </button>
                                    )}
                                    <button
                                      type="button"
                                      className="wrx-table-cta"
                                      disabled={busy}
                                      onClick={() => {
                                        if (onOpenRound) {
                                          onOpenRound(r.roundSlot);
                                        } else if (onNavigateMine) {
                                          onNavigateMine();
                                        }
                                      }}
                                    >
                                      {t("Open round")}
                                    </button>
                                    {onReplayCurve && r.curveWeights && (
                                      <button
                                        type="button"
                                        className="wrx-icon-btn wrx-icon-btn-sm"
                                        title={`Replay #${r.roundSlot} allocation in Mine`}
                                        aria-label={`Replay #${r.roundSlot}`}
                                        onClick={() =>
                                          onReplayCurve(r.curveWeights!)
                                        }
                                      >
                                        <ReplayIcon />
                                      </button>
                                    )}
                                  </div>
                                </td>
                              </tr>
                              {isExpanded && (
                                <tr className="wrx-history-expand-row">
                                  <td colSpan={isAllScope ? 8 : 7}>
                                    <div className="wrx-history-entries-sub">
                                      {r.entries.map((entry) => {
                                        const validR =
                                          entry.selection >= 0 &&
                                          entry.selection < 5;
                                        return (
                                          <div
                                            key={entry.key}
                                            className="wrx-history-sub-row"
                                          >
                                            <span
                                              className="wrx-lb-range-pill"
                                              style={
                                                validR
                                                  ? {
                                                      color:
                                                        RANGE_SPECTRUM_COLORS[
                                                          entry.selection
                                                        ],
                                                      borderColor: `color-mix(in srgb, ${RANGE_SPECTRUM_COLORS[entry.selection]} 35%, transparent)`,
                                                    }
                                                  : undefined
                                              }
                                            >
                                              {validR
                                                ? RANGE_LABELS[entry.selection]
                                                : "—"}
                                            </span>
                                            <span
                                              className={
                                                entry.exact
                                                  ? "wrx-lb-pos"
                                                  : entry.near
                                                    ? "wrx-near-label"
                                                    : "wrx-proto-muted"
                                              }
                                            >
                                              {entry.exact
                                                ? "Hit"
                                                : entry.near
                                                  ? "Near"
                                                  : "Miss"}
                                            </span>
                                            <span>
                                              {formatSolHuman(
                                                entry.committedLamports.toString(),
                                              )}{" "}
                                              SOL
                                            </span>
                                            <span>
                                              →{" "}
                                              {formatSolHuman(
                                                entry.returnedLamports.toString(),
                                              )}{" "}
                                              SOL
                                            </span>
                                            <b>
                                              {entry.satAwardedAtoms > 0n
                                                ? `${formatSatHuman(entry.satAwardedAtoms.toString())} WENSAT`
                                                : "—"}
                                            </b>
                                          </div>
                                        );
                                      })}
                                      <div
                                        className="wrx-history-note-bar"
                                        onClick={(ev) => ev.stopPropagation()}
                                      >
                                        <input
                                          type="text"
                                          className="wrx-history-note-input"
                                          maxLength={120}
                                          placeholder="Add round note or strategy tag…"
                                          aria-label={`Round #${r.roundSlot} note`}
                                          key={`${r.roundSlot}:${roundNotes[String(r.roundSlot)] ?? ""}`}
                                          defaultValue={
                                            roundNotes[String(r.roundSlot)] ??
                                            ""
                                          }
                                          onBlur={(ev) => {
                                            const next = ev.target.value;
                                            const prev =
                                              roundNotes[String(r.roundSlot)] ??
                                              "";
                                            if (next !== prev) {
                                              handleSaveRoundNote(
                                                r.roundSlot,
                                                next,
                                              );
                                            }
                                          }}
                                          onKeyDown={(ev) => {
                                            if (ev.key === "Enter") {
                                              (
                                                ev.target as HTMLInputElement
                                              ).blur();
                                            }
                                          }}
                                        />
                                      </div>
                                    </div>
                                  </td>
                                </tr>
                              )}
                            </React.Fragment>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                ) : (
                  <p className="wrx-muted-line">
                    {!portfolio && pastRounds.length === 0
                      ? t("Loading mining portfolio…")
                      : historyFilter === "all"
                        ? "No mining history yet."
                        : "No rounds match this filter."}
                  </p>
                )}
              </section>
            ) : midTab === "journal" ||
              midTab === "wallet" ||
              midTab === "claim" ? (
              <MineTradingJournal
                rounds={pastRounds.map<JournalRoundInput>((r) => {
                  const pr = protoRoundBySlot.get(r.roundSlot);
                  return {
                    roundSlot: r.roundSlot,
                    committedSol: Number(r.committedLamports) / 1e9,
                    returnedSol: Number(r.solReturnLamports) / 1e9,
                    exactStakeSol: Number(r.exactStakeLamports) / 1e9,
                    satAwarded: Number(r.satAwardedAtoms) / 1e9,
                    btcAwarded: Number(r.btcAcquiredAtoms) / 1e8,
                    curveWeightsBps: r.curveWeights,
                    startSec:
                      pr?.start ?? (pr?.settledAt ? pr.settledAt - 600 : null),
                    winningRange: r.winningRange ?? pr?.winningRange ?? null,
                    innerBps: pr?.innerBps ?? null,
                    outerBps: pr?.outerBps ?? null,
                  };
                })}
                epochSec={stats?.epoch ?? null}
                sessions={allSessions.map<JournalSessionInput>((s) => {
                  const curveBps =
                    Array.isArray(s.curve) && s.curve.length === 80
                      ? [0, 1, 2, 3, 4].map((bi) => {
                          let sum = 0;
                          for (let k = bi * 16; k < (bi + 1) * 16; k++) {
                            sum += s.curve[k] ?? 0;
                          }
                          return Math.round(sum * 10_000);
                        })
                      : null;
                  return {
                    id: s.id,
                    name: s.strategyId || s.id,
                    status: s.status,
                    roundsPlayed: s.roundsPlayed ?? 0,
                    roundsCount: s.roundsCount ?? 0,
                    committedSol: s.totalCommittedSol ?? s.depositSol ?? 0,
                    returnedSol: s.totalClaimedSol ?? 0,
                    curveWeightsBps: curveBps,
                  };
                })}
                notes={roundNotes}
                tagsBySlot={roundTags}
                onSaveNote={handleSaveRoundNote}
                onSyncArchive={onSyncArchive}
                syncingArchive={syncingArchive}
                onOpenRound={onOpenRound}
              />
            ) : midTab === "sessions" ? (
              <div className="wrx-portfolio-sessions">
                <section
                  className="wrx-active-sessions"
                  aria-label="Mining sessions"
                >
                  {activeSessions.length > 0 && closedSessionsCount > 0 && (
                    <header className="wrx-active-sessions-head">
                      <h3>{t("Sessions")}</h3>
                      <div
                        className="wrx-proto-toggle wrx-side-mini-toggle"
                        role="group"
                        aria-label="Filter sessions"
                      >
                        <button
                          type="button"
                          aria-pressed={sessionsFilter === "all"}
                          onClick={() => setSessionsFilter("all")}
                        >
                          {t("All")} ({allSessions.length})
                        </button>
                        <button
                          type="button"
                          aria-pressed={sessionsFilter === "active"}
                          onClick={() => setSessionsFilter("active")}
                        >
                          {t("Active")} ({activeSessions.length})
                        </button>
                        <button
                          type="button"
                          aria-pressed={sessionsFilter === "closed"}
                          onClick={() => setSessionsFilter("closed")}
                        >
                          {t("Closed")} ({closedSessionsCount})
                        </button>
                      </div>
                    </header>
                  )}

                  {visibleSessions.length === 0 ? (
                    <p className="wrx-active-sessions-empty">
                      {t("No mining sessions yet.")}
                    </p>
                  ) : (
                    <div className="wrx-entry-table-scroll" tabIndex={0}>
                      <table
                        className="wrx-entry-table wrx-jobs-table"
                        aria-label="Mining sessions"
                      >
                        <thead>
                          <tr>
                            <th>{t("Strategy")}</th>
                            <th>{t("State")}</th>
                            <th>{t("Available")}</th>
                            <th>{t("Committed")}</th>
                            <th>{t("Earned")}</th>
                            <th>{t("Next")}</th>
                            <th>{t("Actions")}</th>
                          </tr>
                        </thead>
                        <tbody>
                          {visibleSessions.map((sess) => {
                            const st = humanizeSessionState(sess.status);
                            const stMeta = resolveSessionStateMeta(sess.status);
                            const isStopped =
                              sess.status === "stopped" ||
                              sess.status === "paused" ||
                              sess.status === "closed";
                            const isClosed = sess.status === "closed";
                            const totalSol =
                              sess.depositSol ?? sess.perRoundSol;
                            const inRoundSol = !isStopped
                              ? Math.min(totalSol, sess.perRoundSol)
                              : 0;
                            const availSol = Math.max(0, totalSol - inRoundSol);
                            const earnedSat = sess.totalClaimedSat ?? 0;
                            const nextSlot =
                              sess.selectedSlots?.find(
                                (sl) => sl >= currentSlot,
                              ) ??
                              (sess.lastRoundSlot && !isStopped
                                ? sess.lastRoundSlot + 1
                                : currentSlot > 0 && !isStopped
                                  ? currentSlot
                                  : null);
                            const depositVal =
                              sessionDeposits[sess.id] ?? "0.05";
                            const parsedDep = Number(depositVal);
                            return (
                              <tr key={sess.id}>
                                <th scope="row" data-label="Strategy">
                                  {sess.strategyId || "Session"} #
                                  {shortRef(sess.id, sess.sessionRef)}
                                </th>
                                <td data-label="State">
                                  <span className={`wrx-job-state ${st.cls}`}>
                                    <ActionGlyph
                                      kind={stMeta.icon}
                                      tone={stMeta.tone}
                                      size={11}
                                    />
                                    {st.label}
                                  </span>
                                </td>
                                <td
                                  data-label="Available"
                                  title={exactFloatTip(availSol, 9, "SOL")}
                                >
                                  {formatSolFloat(availSol)} SOL
                                </td>
                                <td
                                  data-label="Committed"
                                  title={exactFloatTip(inRoundSol, 9, "SOL")}
                                >
                                  {formatSolFloat(inRoundSol)} SOL
                                </td>
                                <td data-label="Earned">
                                  {earnedSat > 0
                                    ? `+${formatSatHuman(satToAtomsBig(earnedSat).toString())} WENSAT`
                                    : "—"}
                                </td>
                                <td data-label="Next">
                                  {nextSlot ? `#${nextSlot}` : "—"}
                                </td>
                                <td
                                  data-label="Actions"
                                  className="wrx-job-actions"
                                >
                                  {isClosed ? (
                                    "—"
                                  ) : !isStopped ? (
                                    <>
                                      {onStopSession && (
                                        <button
                                          type="button"
                                          disabled={busy}
                                          onClick={() => onStopSession(sess.id)}
                                        >
                                          {t("Stop")}
                                        </button>
                                      )}
                                      {onDepositSession && (
                                        <>
                                          <input
                                            name={`sessionDeposit-${sess.id}`}
                                            aria-label={`Deposit SOL into session ${shortRef(sess.id, sess.sessionRef)}`}
                                            inputMode="decimal"
                                            value={depositVal}
                                            disabled={busy}
                                            onChange={(e) =>
                                              setSessionDeposits((prev) => ({
                                                ...prev,
                                                [sess.id]: e.target.value,
                                              }))
                                            }
                                          />
                                          <button
                                            type="button"
                                            disabled={
                                              busy ||
                                              !Number.isFinite(parsedDep) ||
                                              parsedDep <= 0
                                            }
                                            onClick={() =>
                                              onDepositSession(
                                                sess.id,
                                                parsedDep,
                                              )
                                            }
                                          >
                                            {t("Deposit")}
                                          </button>
                                        </>
                                      )}
                                    </>
                                  ) : onCloseSession ? (
                                    <button
                                      type="button"
                                      disabled={busy}
                                      onClick={() => onCloseSession(sess.id)}
                                    >
                                      {t("Close")}
                                    </button>
                                  ) : (
                                    "—"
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
              </div>
            ) : (
              <section className="wrx-history-section">
                {activityFeed.length > 0 ? (
                  <div className="wrx-verified-ops">
                    <div className="wrx-activity-header">
                      <h3>{t("Activity")}</h3>
                      {wallet.publicKey && (
                        <a
                          className="wrx-icon-btn wrx-icon-btn-sm"
                          href={`https://solscan.io/account/${wallet.publicKey}${solscanCluster}`}
                          target="_blank"
                          rel="noreferrer"
                          aria-label="Solscan"
                          title="View wallet on Solscan"
                        >
                          <ExternalLink size={13} aria-hidden="true" />
                        </a>
                      )}
                    </div>
                    <div className="wrx-entry-table-scroll">
                      <table
                        className="wrx-entry-table"
                        aria-label="Portfolio activity"
                      >
                        <thead>
                          <tr>
                            <th>{t("Action")}</th>
                            <th>{t("Round")}</th>
                            <th>{t("Status")}</th>
                            <th>{t("Transaction")}</th>
                          </tr>
                        </thead>
                        <tbody>
                          {activityFeed.map((row) => (
                            <tr key={row.key}>
                              <th scope="row">
                                <span className="wrx-act-cell">
                                  <ActionGlyph
                                    kind={row.opMeta.icon}
                                    tone={row.opMeta.tone}
                                    size={12}
                                  />
                                  <span>{row.label}</span>
                                </span>
                                {row.subLabel && (
                                  <small
                                    className="wrx-proto-muted"
                                    style={{
                                      display: "block",
                                      fontWeight: 400,
                                      marginTop: 2,
                                    }}
                                  >
                                    {row.subLabel}
                                  </small>
                                )}
                              </th>
                              <td>
                                {row.roundSlot > 0
                                  ? `#${row.roundSlot}`
                                  : formatTxTime(row.createdAt)}
                              </td>
                              <td>
                                <span
                                  className={`wrx-act-cell wrx-act-label is-${row.txMeta.tone}`}
                                >
                                  <ActionGlyph
                                    kind={row.txMeta.icon}
                                    tone={row.txMeta.tone}
                                    size={11}
                                  />
                                  <span>{row.statusLabel}</span>
                                </span>
                              </td>
                              <td>
                                {row.signature ? (
                                  <a
                                    href={`https://solscan.io/tx/${row.signature}${solscanCluster}`}
                                    target="_blank"
                                    rel="noreferrer"
                                  >
                                    {shortSig(row.signature)} ↗
                                  </a>
                                ) : (
                                  formatTxTime(row.createdAt)
                                )}
                              </td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  </div>
                ) : (
                  <p className="wrx-muted-line">
                    {t("No recent activity yet.")}
                  </p>
                )}
              </section>
            )}
          </div>
        </div>

        {/* RIGHT COLUMN: Always-Visible Dedicated Claims Desk + Lifetime Claimed Summary */}
        <aside
          className={`wrx-portfolio-right mine-portfolio-right${unclaimedBadgeCount > 0 ? " has-unclaimed" : ""}`}
          aria-label="Claimable rewards desk"
        >
          <article className="wrx-card wrx-portfolio-claims-card">
            <header className="wrx-asset-side-head">
              <h2>
                {t("Claim")}
                {unclaimedBadgeCount > 0 && (
                  <span className="wrx-tab-count is-alert">
                    {unclaimedBadgeCount}
                  </span>
                )}
              </h2>
              <span className="wrx-asset-head-val">
                {isAllScope ? t("All") : "Satcoin"}
              </span>
            </header>
            {wallet ? (
              <MineClaimsPanel
                portfolio={portfolio}
                staking={staking}
                stats={stats}
                round={round}
                currentSlot={currentSlot}
                selectedWalletId={wallet?.id ?? ""}
                busy={busy}
                compact={true}
                hideTitle={true}
                claimProgress={claimProgress}
                onClaimAsset={(asset, item) => onClaimAsset?.(asset, item)}
                onClaimAll={onClaimAll}
                onClaimAndStake={onClaimAndStake}
                onClaimStakingBtc={() => onClaimStakingBtc?.()}
                onCloseNonce={onCloseNonce}
                onReclaimLp={onReclaimLp}
                onSelectRound={(slot) => {
                  if (slot !== null) {
                    if (onOpenRound) onOpenRound(slot);
                    else onNavigateMine?.();
                  }
                }}
                onAddWallet={onAddWallet}
              />
            ) : (
              <p className="wrx-muted-line">No claimable rewards yet.</p>
            )}
          </article>

          {wallet && (
            <article className="wrx-card wrx-asset-left-card">
              <header className="wrx-asset-side-head">
                <h2>{t("Lifetime claimed")}</h2>
                <span className="wrx-asset-head-val">
                  {isAllScope ? t("All") : "Satcoin"} · {pastRounds.length}r
                </span>
              </header>
              <div className="wrx-asset-block">
                <dl className="wrx-asset-dl">
                  <div>
                    <dt>{t("SOL")}</dt>
                    <dd
                      title={exactTip(lifetimeClaimed.sol.toString(), 9, "SOL")}
                    >
                      {formatSolHuman(lifetimeClaimed.sol.toString())}
                    </dd>
                  </div>
                  <div>
                    <dt>WENSAT</dt>
                    <dd
                      title={exactTip(
                        lifetimeClaimed.sat.toString(),
                        9,
                        "WENSAT",
                      )}
                    >
                      {formatSatHuman(lifetimeClaimed.sat.toString())}
                    </dd>
                  </div>
                  <div>
                    <dt>BTC</dt>
                    <dd
                      title={exactTip(lifetimeClaimed.btc.toString(), 8, "BTC")}
                    >
                      {formatBtcHuman(lifetimeClaimed.btc.toString())}
                    </dd>
                  </div>
                </dl>
              </div>
            </article>
          )}
        </aside>
      </div>

      {/* 3. Pinned Bottom Telemetry Bar */}
      <footer
        className="wrx-telemetry-bar wrx-assets-telemetry wrx-portfolio-telemetry"
        role="region"
        aria-label="Portfolio status bar"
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
        <span className="wrx-tel-item">
          {pastRounds.length} {pastRounds.length === 1 ? "round" : "rounds"}
        </span>
        {unclaimedBadgeCount > 0 && (
          <span className="wrx-tel-item wrx-tel-hide-md">
            {unclaimedBadgeCount} unclaimed
          </span>
        )}
        {sessionAvailLamports + sessionInRoundLamports > 0n && (
          <span className="wrx-tel-item wrx-tel-hide-lg">
            {t("Sessions")}{" "}
            {formatSolHuman(
              (sessionAvailLamports + sessionInRoundLamports).toString(),
            )}{" "}
            SOL
          </span>
        )}
        <span className="wrx-tel-group-right">
          {perfData.rank !== null && (
            <span className="wrx-tel-item wrx-tel-hide-md">
              Rank #{perfData.rank}
            </span>
          )}
          {perfData.hitNum !== null && (
            <span className="wrx-tel-item wrx-tel-hide-lg">
              Hit {perfData.hitNum.toFixed(1)}%
            </span>
          )}
          {pastRounds.length > 0 && (
            <span
              className={`wrx-tel-item ${perfData.netSolTotal >= 0n ? "wrx-lb-pos" : "wrx-lb-neg"}`}
            >
              Net {formatSignedSolWithUnit(perfData.netSolTotal)}
            </span>
          )}
          <ShellFooterVersion />
        </span>
      </footer>

      {/* Searchable Multi-Asset Portfolio Scope Modal */}
      {showAssetModal && (
        <Dialog
          title={t("Portfolio Scope")}
          className="mine-dialog"
          onClose={() => setShowAssetModal(false)}
        >
          <section
            className="wrx-markets-drawer wrx-assets-modal-drawer"
            aria-label="Select portfolio asset scope"
          >
            <div className="wrx-assets-modal-search-row">
              <input
                type="search"
                name="portfolio-asset-filter"
                className="wrx-lb-search wrx-assets-modal-search"
                aria-label="Filter portfolio assets"
                placeholder={t("Filter assets…")}
                value={assetQuery}
                onChange={(e) => setAssetQuery(e.target.value)}
              />
              <span className="wrx-assets-live-count">
                {filteredPortfolioAssets.length} live
              </span>
            </div>

            {!assetQuery.trim() && (
              <button
                type="button"
                className={`wrx-market-row${isAllScope ? " is-active" : ""}`}
                onClick={() => {
                  setAssetScope("all");
                  setShowAssetModal(false);
                }}
              >
                <span className="wrx-market-id">
                  <span className="wrx-portfolio-all-badge" aria-hidden="true">
                    <AllAssetsGridIcon />
                  </span>
                  <span>
                    <b>{t("All Assets")}</b>
                    <small>
                      Total wallet · SOL + BTC + {portfolioAssets.length}{" "}
                      {portfolioAssets.length === 1 ? "asset" : "assets"}
                    </small>
                  </span>
                </span>
                <span className="wrx-market-price">
                  <b>
                    {hasBalances
                      ? `${formatSolHuman(totalSolAllLamports.toString())} SOL`
                      : "—"}
                  </b>
                  <small>
                    {hasBalances
                      ? `${formatBtcHuman(totalBtcAllAtoms.toString())} BTC`
                      : "—"}
                  </small>
                </span>
              </button>
            )}

            {filteredPortfolioAssets.length === 0 ? (
              <p className="wrx-muted-line">No matching assets.</p>
            ) : (
              filteredPortfolioAssets.map((asset) => (
                <button
                  key={asset.id}
                  type="button"
                  className={`wrx-market-row${assetScope === asset.id ? " is-active" : ""}`}
                  onClick={() => {
                    setAssetScope(asset.id);
                    setShowAssetModal(false);
                  }}
                >
                  <span className="wrx-market-id">
                    <img src={asset.icon} width={22} height={22} alt="" />
                    <span>
                      <b>{asset.name}</b>
                      <small>{asset.pair}</small>
                    </span>
                  </span>
                  <span className="wrx-market-price">
                    <b>{asset.totalLabel}</b>
                    <small>
                      {asset.netSolLabel} · {asset.hitLabel}
                    </small>
                  </span>
                </button>
              ))
            )}
          </section>
        </Dialog>
      )}

      {/* Share Performance Preview Modal */}
      {sharePayload && (
        <MineShareCardModal
          payload={sharePayload}
          onClose={() => setSharePayload(null)}
        />
      )}
    </section>
  );
}
