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
  type JournalRoundInput,
  type JournalSessionInput,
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

function bigStr(v?: string | null): bigint {
  return typeof v === "string" && /^[0-9]+$/.test(v) ? BigInt(v) : 0n;
}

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

export interface AggregatedPastRound {
  roundSlot: number;
  entryCount: number;
  primarySelection: number;
  selectionCode: string;
  committedLamports: bigint;
  exactStakeLamports?: bigint;
  solReturnLamports: bigint;
  solUnclaimedLamports: bigint;
  satAwardedAtoms: bigint;
  satVestedAtoms: bigint;
  satUnclaimedAtoms: bigint;
  btcAcquiredAtoms: bigint;
  btcUnclaimedAtoms: bigint;
  btcEscapeLamports: bigint;
  hasUnclaimed: boolean;
  curveWeights: number[] | null;
  items: ClaimableRoundItem[];
}

export function aggregatePastRounds(
  claimItems: readonly ClaimableRoundItem[],
  history: readonly EntryHistoryItem[],
  currentSlot: number,
): AggregatedPastRound[] {
  const bySlot = new Map<
    number,
    {
      roundSlot: number;
      entryCount: number;
      rangeLamports: [bigint, bigint, bigint, bigint, bigint];
      primarySelection: number;
      primaryCode: string;
      committedLamports: bigint;
      solReturnLamports: bigint;
      solUnclaimedLamports: bigint;
      satAwardedAtoms: bigint;
      satVestedAtoms: bigint;
      satUnclaimedAtoms: bigint;
      btcAcquiredAtoms: bigint;
      btcUnclaimedAtoms: bigint;
      btcEscapeLamports: bigint;
      items: ClaimableRoundItem[];
    }
  >();

  for (const c of claimItems) {
    let acc = bySlot.get(c.roundSlot);
    if (!acc) {
      acc = {
        roundSlot: c.roundSlot,
        entryCount: 0,
        rangeLamports: [0n, 0n, 0n, 0n, 0n],
        primarySelection: c.selection,
        primaryCode: c.selectionCode || RANGE_LABELS[c.selection] || "C",
        committedLamports: 0n,
        solReturnLamports: 0n,
        solUnclaimedLamports: 0n,
        satAwardedAtoms: 0n,
        satVestedAtoms: 0n,
        satUnclaimedAtoms: 0n,
        btcAcquiredAtoms: 0n,
        btcUnclaimedAtoms: 0n,
        btcEscapeLamports: 0n,
        items: [],
      };
      bySlot.set(c.roundSlot, acc);
    }
    const committed = solToLamportsBig(c.stakedSol);
    const solRet = bigStr(c.solLamports);
    const escSol = bigStr(c.escapeSolLamports);
    const satAwarded =
      bigStr(c.satAwardedAtoms) > 0n
        ? bigStr(c.satAwardedAtoms)
        : bigStr(c.satAtoms) + bigStr(c.satClaimedAtoms) > 0n
          ? bigStr(c.satAtoms) + bigStr(c.satClaimedAtoms)
          : bigStr(c.vestedSatAtoms);
    const satVested = bigStr(c.vestedSatAtoms);
    const btcAwarded =
      bigStr(c.btcAwardedAtoms) > 0n
        ? bigStr(c.btcAwardedAtoms)
        : bigStr(c.btcAtoms);
    const btcUnclaimed = bigStr(c.btcAtoms);

    acc.entryCount += 1;
    acc.items.push(c);
    acc.committedLamports += committed;
    if (c.selection >= 0 && c.selection < 5) {
      acc.rangeLamports[c.selection] += committed > 0n ? committed : 1n;
    }
    acc.solReturnLamports += solRet + escSol;
    if (!c.solClaimed && solRet > 0n) acc.solUnclaimedLamports += solRet;
    if (!c.btcClaimed && escSol > 0n) {
      acc.btcEscapeLamports += escSol;
    } else if (
      c.solEscape &&
      solRet > 0n &&
      btcUnclaimed === 0n &&
      escSol === 0n
    ) {
      if (!c.solClaimed) acc.btcEscapeLamports += solRet;
    }
    acc.satAwardedAtoms += satAwarded > 0n ? satAwarded : satVested;
    acc.satVestedAtoms += satVested;
    if (satVested > 0n) acc.satUnclaimedAtoms += satVested;
    acc.btcAcquiredAtoms += btcAwarded;
    if (!c.btcClaimed && btcUnclaimed > 0n)
      acc.btcUnclaimedAtoms += btcUnclaimed;
  }

  // Merge history-only rounds (unsettled multi-range commits or already-closed rounds not in claimItems)
  const claimSlots = new Set(bySlot.keys());
  for (const h of history) {
    if (String(h.status ?? "").toLowerCase() === "failed") continue;
    if (h.roundSlot <= 0 || h.roundSlot === currentSlot) continue;
    const kind = h.kind.toLowerCase();
    const isCommit = kind.includes("commit");
    const isClaimSol = kind.includes("claim_sol");
    const isClaimSat = kind.includes("claim_sat");
    const isClaimBtc = kind.includes("claim_btc");
    const fromOnChain = claimSlots.has(h.roundSlot);
    const existing = bySlot.get(h.roundSlot);
    if (existing) {
      if (isCommit && !fromOnChain && (h.amountSol ?? 0) > 0) {
        const comm = solToLamportsBig(h.amountSol);
        existing.committedLamports += comm;
        existing.entryCount += 1;
        if (
          typeof h.selection === "number" &&
          h.selection >= 0 &&
          h.selection < 5
        ) {
          existing.rangeLamports[h.selection] += comm;
        }
      }
      if (isClaimSol && (h.amountSol ?? 0) > 0) {
        if (!fromOnChain || existing.solReturnLamports === 0n) {
          existing.solReturnLamports += solToLamportsBig(h.amountSol);
        }
      }
      if (isClaimSat && (h.amountSat ?? 0) > 0) {
        if (!fromOnChain || existing.satAwardedAtoms === 0n) {
          const sat = solToLamportsBig(h.amountSat);
          existing.satAwardedAtoms += sat;
          existing.satVestedAtoms += sat;
        }
      }
      if (isClaimBtc && (h.amountBtc ?? 0) > 0) {
        if (!fromOnChain || existing.btcAcquiredAtoms === 0n) {
          existing.btcAcquiredAtoms += BigInt(
            Math.max(0, Math.round((h.amountBtc ?? 0) * 1e8)),
          );
        }
      }
      continue;
    }
    if (!isCommit && !isClaimSol && !isClaimSat && !isClaimBtc) continue;
    const comm = isCommit ? solToLamportsBig(h.amountSol) : 0n;
    const solRet = isClaimSol ? solToLamportsBig(h.amountSol) : 0n;
    const sat = solToLamportsBig(h.amountSat);
    const btc = BigInt(Math.max(0, Math.round((h.amountBtc ?? 0) * 1e8)));
    const sel =
      typeof h.selection === "number" && h.selection >= 0 && h.selection < 5
        ? h.selection
        : 2;
    const rangeLamports: [bigint, bigint, bigint, bigint, bigint] = [
      0n,
      0n,
      0n,
      0n,
      0n,
    ];
    if (
      typeof h.selection === "number" &&
      h.selection >= 0 &&
      h.selection < 5
    ) {
      rangeLamports[h.selection] = comm > 0n ? comm : 1n;
    }
    bySlot.set(h.roundSlot, {
      roundSlot: h.roundSlot,
      entryCount: isCommit ? 1 : 0,
      rangeLamports,
      primarySelection: sel,
      primaryCode:
        typeof h.selection === "number" ? (RANGE_LABELS[sel] ?? "C") : "—",
      committedLamports: comm,
      solReturnLamports: solRet,
      solUnclaimedLamports: 0n,
      satAwardedAtoms: sat,
      satVestedAtoms: sat,
      satUnclaimedAtoms: 0n,
      btcAcquiredAtoms: btc,
      btcUnclaimedAtoms: 0n,
      btcEscapeLamports: 0n,
      items: [],
    });
  }

  return Array.from(bySlot.values())
    .map((acc): AggregatedPastRound => {
      const rSum = acc.rangeLamports.reduce((a, b) => a + b, 0n);
      let curveWeights: number[] | null = null;
      let primarySel = acc.primarySelection;
      if (rSum > 0n) {
        const bps = acc.rangeLamports.map((v) =>
          Math.round((Number(v) / Number(rSum)) * 10000),
        );
        const diff = 10000 - bps.reduce((a, b) => a + b, 0);
        let maxI = 0;
        for (let i = 1; i < 5; i++) {
          if (bps[i] > bps[maxI]) maxI = i;
        }
        if (diff !== 0) bps[maxI] = Math.max(0, bps[maxI] + diff);
        if (bps.reduce((a, b) => a + b, 0) === 10000) {
          curveWeights = bps;
          primarySel = maxI;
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
        primarySelection: primarySel,
        selectionCode:
          acc.entryCount > 1
            ? `${acc.entryCount} ranges`
            : (RANGE_LABELS[primarySel] ?? acc.primaryCode),
        committedLamports: acc.committedLamports,
        solReturnLamports: acc.solReturnLamports,
        solUnclaimedLamports: acc.solUnclaimedLamports,
        satAwardedAtoms: acc.satAwardedAtoms,
        satVestedAtoms: acc.satVestedAtoms,
        satUnclaimedAtoms: acc.satUnclaimedAtoms,
        btcAcquiredAtoms: acc.btcAcquiredAtoms,
        btcUnclaimedAtoms: acc.btcUnclaimedAtoms,
        btcEscapeLamports: acc.btcEscapeLamports,
        hasUnclaimed,
        curveWeights,
        items: acc.items,
      };
    })
    .sort((a, b) => b.roundSlot - a.roundSlot);
}

function itemHasUnclaimedSol(item: ClaimableRoundItem): boolean {
  return !item.solClaimed && bigStr(item.solLamports) > 0n;
}

function itemHasUnclaimedSat(item: ClaimableRoundItem): boolean {
  return bigStr(item.vestedSatAtoms) > 0n;
}

function itemHasUnclaimedBtc(item: ClaimableRoundItem): boolean {
  return (
    !item.btcClaimed &&
    (bigStr(item.btcAtoms) > 0n || bigStr(item.escapeSolLamports) > 0n)
  );
}

function itemIsComplete(item: ClaimableRoundItem): boolean {
  const solDone = item.solClaimed || bigStr(item.solLamports) === 0n;
  const satDone =
    bigStr(item.vestedSatAtoms) === 0n && bigStr(item.satAtoms) === 0n;
  const btcDone =
    item.btcClaimed ||
    (bigStr(item.btcAtoms) === 0n && bigStr(item.escapeSolLamports) === 0n);
  return solDone && satDone && btcDone;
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
  const claimItems = portfolio?.claimItems ?? [];
  const history = portfolio?.history ?? [];
  const viewedSlot = focusedSlot ?? currentSlot;

  const pastRounds = useMemo(() => {
    const base = aggregatePastRounds(claimItems, history, currentSlot);
    const archived = portfolio?.archivedRounds ?? [];
    if (archived.length === 0) return base;
    const bySlotMap = new Map(base.map((r) => [r.roundSlot, r]));
    const merged = [...base];
    for (const ar of archived) {
      if (ar.roundSlot === currentSlot) continue;
      const comm = solToLamportsBig(ar.stakeSol);
      const ret = solToLamportsBig(ar.returnedSol);
      const exactStake = solToLamportsBig(ar.exactStakeSol ?? 0);
      const satAtoms = solToLamportsBig(ar.satAwarded);
      const btcAtoms = BigInt(
        Math.max(0, Math.round((ar.btcAwarded ?? 0) * 1e8)),
      );
      let curveWeights: number[] | null = null;
      let primarySel =
        typeof ar.favoriteRange === "number" &&
        ar.favoriteRange >= 0 &&
        ar.favoriteRange < 5
          ? ar.favoriteRange
          : 2;
      if (
        Array.isArray(ar.rangeStakeSol) &&
        ar.rangeStakeSol.length === 5 &&
        ar.stakeSol > 0
      ) {
        const bps = ar.rangeStakeSol.map((v) =>
          Math.max(0, Math.round((v / ar.stakeSol) * 10000)),
        );
        const diff = 10000 - bps.reduce((a, b) => a + b, 0);
        let maxI = 0;
        for (let i = 1; i < 5; i++) if (bps[i] > bps[maxI]) maxI = i;
        if (diff !== 0) bps[maxI] = Math.max(0, bps[maxI] + diff);
        if (bps.reduce((a, b) => a + b, 0) === 10000) {
          curveWeights = bps;
          primarySel = maxI;
        }
      } else if (
        typeof ar.favoriteRange === "number" &&
        ar.favoriteRange >= 0 &&
        ar.favoriteRange < 5
      ) {
        curveWeights = [0, 1, 2, 3, 4].map((i) =>
          i === ar.favoriteRange ? 10000 : 0,
        );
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
          existing.exactStakeLamports = exactStake;
          existing.satAwardedAtoms = satAtoms;
          existing.satVestedAtoms = satAtoms;
          existing.btcAcquiredAtoms = btcAtoms;
          if (!existing.curveWeights && curveWeights) {
            existing.curveWeights = curveWeights;
            existing.primarySelection = primarySel;
          }
        }
        continue;
      }
      const entryCount = Math.max(1, ar.entries || 1);
      merged.push({
        roundSlot: ar.roundSlot,
        entryCount,
        primarySelection: primarySel,
        selectionCode:
          entryCount > 1
            ? `${entryCount} ranges`
            : (RANGE_LABELS[primarySel] ?? "C"),
        committedLamports: comm,
        exactStakeLamports: exactStake,
        solReturnLamports: ret,
        solUnclaimedLamports: 0n,
        satAwardedAtoms: satAtoms,
        satVestedAtoms: satAtoms,
        satUnclaimedAtoms: 0n,
        btcAcquiredAtoms: btcAtoms,
        btcUnclaimedAtoms: 0n,
        btcEscapeLamports: 0n,
        hasUnclaimed: false,
        curveWeights,
        items: [],
      });
    }
    return merged.sort((a, b) => b.roundSlot - a.roundSlot);
  }, [claimItems, history, currentSlot, portfolio?.archivedRounds]);

  // ALL entries for the viewed round (fixes single-entry .find() bug!)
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

  const totalSolReadyLamports =
    currentReadySol.reduce((acc, e) => acc + bigStr(e.solLamports), 0n) +
    currentReadyBtc.reduce(
      (acc, e) => acc + (!e.btcClaimed ? bigStr(e.escapeSolLamports) : 0n),
      0n,
    ) +
    otherUnclaimed.reduce(
      (acc, r) => acc + r.solUnclaimedLamports + r.btcEscapeLamports,
      0n,
    );
  const staticSatReadyAtoms =
    currentReadySat.reduce((acc, e) => acc + bigStr(e.vestedSatAtoms), 0n) +
    otherUnclaimed.reduce((acc, r) => acc + r.satUnclaimedAtoms, 0n);
  const totalSatReadyAtoms =
    vesting.totalAwarded > 0n && vesting.claimable > staticSatReadyAtoms
      ? vesting.claimable
      : staticSatReadyAtoms;
  const stakingBtcAtoms = BigInt(
    Math.max(0, Math.round((staking?.claimableBtc ?? 0) * 1e8)),
  );
  const totalBtcReadyAtoms =
    currentReadyBtc.reduce((acc, e) => acc + bigStr(e.btcAtoms), 0n) +
    otherUnclaimed.reduce((acc, r) => acc + r.btcUnclaimedAtoms, 0n) +
    stakingBtcAtoms;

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
            {hasHeaderCta && (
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
                      {canReclaimRent && onCloseNonce && (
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

          {canClaimStakingBtc && (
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
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => {
                        const slotItems = claimItems.filter(
                          (c) => c.roundSlot === r.roundSlot,
                        );
                        const readySol = slotItems.find(itemHasUnclaimedSol);
                        const readySat = slotItems.find(itemHasUnclaimedSat);
                        const readyBtc = slotItems.find(itemHasUnclaimedBtc);
                        const readyCount =
                          (readySol ? 1 : 0) +
                          (readySat ? 1 : 0) +
                          (readyBtc ? 1 : 0);
                        if (readyCount === 1) {
                          if (readySol) onClaimAsset("sol", readySol);
                          else if (readySat) onClaimAsset("sat", readySat);
                          else if (readyBtc) onClaimAsset("btc", readyBtc);
                        } else if (onClaimWinRound) {
                          onClaimWinRound(r.roundSlot);
                        } else {
                          onClaimAll();
                        }
                      }}
                    >
                      Claim
                    </button>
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
                const totalSol = sess.depositSol ?? sess.perRoundSol;
                const inRoundSol = !isStopped
                  ? Math.min(totalSol, sess.perRoundSol)
                  : 0;
                const availSol = Math.max(0, totalSol - inRoundSol);
                const earnedSat = sess.totalClaimedSat ?? 0;
                const nextSlot =
                  sess.selectedSlots?.find((sl) => sl >= currentSlot) ??
                  (sess.lastRoundSlot && !isStopped
                    ? sess.lastRoundSlot + 1
                    : currentSlot > 0 && !isStopped
                      ? currentSlot + 1
                      : null);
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
                            {st.label}
                          </span>
                        );
                      })()}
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
  onOpenClaim?: () => void;
  onSyncArchive?: () => void;
  syncingArchive?: boolean;
  onPersistJournalNote?: (slot: number, note: string, tags: string[]) => void;
  onNavigateSub: (sub: "assets" | "stake" | "portfolio") => void;
}

export function MineRecordsPanel({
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
  onOpenClaim,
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

  const protoRoundBySlot = useMemo(() => {
    const m = new Map<string, LeaderboardRound>();
    for (const ar of portfolio?.archivedRounds ?? []) {
      const slotKey = String(ar.roundSlot);
      if (m.has(slotKey)) continue;
      m.set(slotKey, {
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
    for (const r of protocolRounds) m.set(String(r.roundSlot), r);
    return m;
  }, [protocolRounds, portfolio?.archivedRounds]);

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

  const claimItems = portfolio?.claimItems ?? [];
  const history: EntryHistoryItem[] = portfolio?.history ?? [];

  const activeSessions = useMemo(
    () => sessions.filter((s) => s.status !== "closed"),
    [sessions],
  );

  const viewedSlot = focusedSlot ?? currentSlot;
  const isPinnedRound = focusedSlot !== null && focusedSlot !== currentSlot;
  const viewedSettled = isPinnedRound || phase === "SETTLED";

  // Build Active tab entries from claimItems (for settled/viewed) OR commit history for live round
  const activeEntries = useMemo(() => {
    const slotClaims = claimItems.filter((c) => c.roundSlot === viewedSlot);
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
          claimItem: c,
        };
      });
    }
    if (!viewedSlot) return [];
    const commits = history.filter(
      (h) =>
        h.roundSlot === viewedSlot && h.kind.toLowerCase().includes("commit"),
    );
    const hasReveal = history.some(
      (h) =>
        h.roundSlot === viewedSlot && h.kind.toLowerCase().includes("reveal"),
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
      claimItem: undefined as ClaimableRoundItem | undefined,
    }));
  }, [claimItems, history, viewedSlot]);

  const hasEntryBtc = useMemo(
    () =>
      activeEntries.some(
        (e) =>
          e.btcAtoms > 0n || e.escapeSolLamports > 0n || e.solEscape || e.exact,
      ),
    [activeEntries],
  );

  const pastRounds = useMemo(() => {
    const base = aggregatePastRounds(claimItems, history, currentSlot);
    const archived = portfolio?.archivedRounds ?? [];
    if (archived.length === 0) return base;
    const bySlotMap = new Map(base.map((r) => [r.roundSlot, r]));
    const merged = [...base];
    for (const ar of archived) {
      if (ar.roundSlot === currentSlot) continue;
      const comm = solToLamportsBig(ar.stakeSol);
      const ret = solToLamportsBig(ar.returnedSol);
      const exactStake = solToLamportsBig(ar.exactStakeSol ?? 0);
      const satAtoms = solToLamportsBig(ar.satAwarded);
      const btcAtoms = BigInt(
        Math.max(0, Math.round((ar.btcAwarded ?? 0) * 1e8)),
      );
      let curveWeights: number[] | null = null;
      let primarySel =
        typeof ar.favoriteRange === "number" &&
        ar.favoriteRange >= 0 &&
        ar.favoriteRange < 5
          ? ar.favoriteRange
          : 2;
      if (
        Array.isArray(ar.rangeStakeSol) &&
        ar.rangeStakeSol.length === 5 &&
        ar.stakeSol > 0
      ) {
        const bps = ar.rangeStakeSol.map((v) =>
          Math.max(0, Math.round((v / ar.stakeSol) * 10000)),
        );
        const diff = 10000 - bps.reduce((a, b) => a + b, 0);
        let maxI = 0;
        for (let i = 1; i < 5; i++) if (bps[i] > bps[maxI]) maxI = i;
        if (diff !== 0) bps[maxI] = Math.max(0, bps[maxI] + diff);
        if (bps.reduce((a, b) => a + b, 0) === 10000) {
          curveWeights = bps;
          primarySel = maxI;
        }
      } else if (
        typeof ar.favoriteRange === "number" &&
        ar.favoriteRange >= 0 &&
        ar.favoriteRange < 5
      ) {
        curveWeights = [0, 1, 2, 3, 4].map((i) =>
          i === ar.favoriteRange ? 10000 : 0,
        );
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
          existing.exactStakeLamports = exactStake;
          existing.satAwardedAtoms = satAtoms;
          existing.satVestedAtoms = satAtoms;
          existing.btcAcquiredAtoms = btcAtoms;
          if (!existing.curveWeights && curveWeights) {
            existing.curveWeights = curveWeights;
            existing.primarySelection = primarySel;
          }
        }
        continue;
      }
      const entryCount = Math.max(1, ar.entries || 1);
      merged.push({
        roundSlot: ar.roundSlot,
        entryCount,
        primarySelection: primarySel,
        selectionCode:
          entryCount > 1
            ? `${entryCount} ranges`
            : (RANGE_LABELS[primarySel] ?? "C"),
        committedLamports: comm,
        exactStakeLamports: exactStake,
        solReturnLamports: ret,
        solUnclaimedLamports: 0n,
        satAwardedAtoms: satAtoms,
        satVestedAtoms: satAtoms,
        satUnclaimedAtoms: 0n,
        btcAcquiredAtoms: btcAtoms,
        btcUnclaimedAtoms: 0n,
        btcEscapeLamports: 0n,
        hasUnclaimed: false,
        curveWeights,
        items: [],
      });
    }
    return merged.sort((a, b) => b.roundSlot - a.roundSlot);
  }, [claimItems, history, currentSlot, portfolio?.archivedRounds]);

  // User-only win pill (NEVER fall back to global protocolRounds[0]!)
  const latestUnclaimedWin = useMemo(() => {
    const first = pastRounds[0];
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

  const visibleTapeRounds = protocolRounds.slice(0, 12);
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
      kind: "live" | "queued" | "unclaimed";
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
        (h) => h.roundSlot === slot && h.kind.toLowerCase().includes("commit"),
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
        const inMoney =
          hasLiveMove && ranges.length > 0 && ranges.includes(liveRange);
        let estReturnSol: number | undefined;
        if (hasLiveMove && sum > 0) {
          estReturnSol = 0;
          for (let i = 0; i < 5; i++) {
            if (bySel[i] <= 0) continue;
            const dist = Math.abs(i - liveRange);
            estReturnSol +=
              bySel[i] * (dist === 0 ? 0.995 : dist === 1 ? 0.925 : 0.9);
          }
        }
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
          openPrice: round?.liveOracleOpenUsd || round?.openPriceUsd,
          markPrice: round?.markPriceUsd,
          moveBps,
          returnSol: estReturnSol,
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
        statusLabel: "Claimable",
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
    round,
    currentSlot,
    hasLiveMove,
    liveRange,
    moveBps,
    activeSessions,
    pastRounds,
    claimItems,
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
          className="wt-tabs-underline mine-round-tabs wrx-activity-tabs"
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
              <em className="mine-tab-badge">{activeBadgeCount}</em>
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
            {pastRounds.length > 0 && (
              <em className="mine-tab-badge">{pastRounds.length}</em>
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
            <span>{t("Activity")}</span>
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
          {latestUnclaimedWin && (
            <button
              type="button"
              className="mine-round-win-pill"
              title="Claim latest unclaimed round reward"
              disabled={busy}
              onClick={() => {
                if (onClaimWinRound) {
                  onClaimWinRound(latestUnclaimedWin.slot);
                } else {
                  setFocusedSlot(latestUnclaimedWin.slot);
                  if (onOpenClaim) {
                    onOpenClaim();
                  } else {
                    onTabChange("active");
                  }
                }
              }}
            >
              #{latestUnclaimedWin.slot} · +
              {formatSatHuman(latestUnclaimedWin.satAtoms)} WENSAT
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
                  const isTopUpOpen = tickerDepositId === sess.id;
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
                          <span title="Estimated session completion time">
                            Est. {estHm}
                          </span>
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
                  <em className="mine-tab-badge">{livePositions.length}</em>
                </span>
                {hasAnyUnclaimedInPositions && (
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
                                if (pr && onInspectMarketRound) {
                                  onInspectMarketRound({
                                    roundSlot: pr.roundSlot,
                                    startSec: pr.start,
                                    endSec: pr.start
                                      ? pr.start + 600
                                      : undefined,
                                    openPriceUsd: pr.openPriceUsd,
                                    closePriceUsd: pr.closePriceUsd,
                                    moveBps: pr.moveBps,
                                    winningRange: pr.winningRange ?? 2,
                                    code: pr.code || "C",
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
                              {pos.returnSol !== undefined
                                ? `${pos.kind === "live" ? "~" : ""}${formatSolFloat(pos.returnSol)} SOL`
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
                                const pr = protoRoundBySlot.get(
                                  String(pos.slot),
                                );
                                if (pr && onInspectMarketRound) {
                                  onInspectMarketRound({
                                    roundSlot: pr.roundSlot,
                                    startSec: pr.start,
                                    endSec: pr.start
                                      ? pr.start + 600
                                      : undefined,
                                    openPriceUsd: pr.openPriceUsd,
                                    closePriceUsd: pr.closePriceUsd,
                                    moveBps: pr.moveBps,
                                    winningRange: pr.winningRange ?? 2,
                                    code: pr.code || "C",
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
                            {pos.kind === "unclaimed" && (
                              <button
                                type="button"
                                className="wrx-table-cta is-claim"
                                disabled={busy}
                                onClick={() => {
                                  if (onClaimWinRound) {
                                    onClaimWinRound(pos.slot);
                                  } else if (pos.claimItem) {
                                    onClaimAsset("sol", pos.claimItem);
                                  } else {
                                    onClaimAll();
                                  }
                                }}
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
                    const stageLabel = entry.revealed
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
                          {formatSolHuman(entry.amountLamports.toString())}
                        </td>
                        <td>{stageLabel}</td>
                        <td
                          title={
                            viewedSettled
                              ? exactTip(
                                  entry.solReturnLamports.toString(),
                                  9,
                                  "SOL",
                                )
                              : undefined
                          }
                        >
                          {viewedSettled
                            ? formatSolHuman(entry.solReturnLamports.toString())
                            : "—"}
                        </td>
                        <td
                          title={
                            viewedSettled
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
                          {viewedSettled
                            ? entry.satAtoms > 0n &&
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
                              viewedSettled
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
                            {viewedSettled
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
          ) : activeEntries.length === 0 && activeSessions.length === 0 ? (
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
                    if (pastRounds[0].hasUnclaimed && onOpenClaim) {
                      onOpenClaim();
                    } else {
                      onTabChange("active");
                    }
                  }}
                >
                  {pastRounds[0].hasUnclaimed
                    ? `Claim #${pastRounds[0].roundSlot} →`
                    : `Last #${pastRounds[0].roundSlot} →`}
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
              {viewedSettled && (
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
              <thead>
                <tr>
                  <th>Round</th>
                  <th>Committed</th>
                  <th>Net</th>
                  <th>WENSAT</th>
                  <th>BTC</th>
                  <th>Action</th>
                </tr>
              </thead>
              <tbody>
                {pastRounds.map((pr) => {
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
                      : `${net > 0n ? "+" : "−"}${formatSolHuman(netAbs)} SOL`;
                  const isSelected = viewedSlot === pr.roundSlot;
                  return (
                    <tr
                      key={pr.roundSlot}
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
                            const mr = protoRoundBySlot.get(
                              String(pr.roundSlot),
                            );
                            if (mr && onInspectMarketRound) {
                              onInspectMarketRound({
                                roundSlot: mr.roundSlot,
                                startSec: mr.start,
                                endSec: mr.start ? mr.start + 600 : undefined,
                                openPriceUsd: mr.openPriceUsd,
                                closePriceUsd: mr.closePriceUsd,
                                moveBps: mr.moveBps,
                                winningRange: mr.winningRange ?? 2,
                                code: mr.code || "C",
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
                        title={`Returned ${formatRetailAmount(pr.solReturnLamports.toString(), 9) ?? "0"} SOL`}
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
                            className={`wrx-table-cta${pr.hasUnclaimed ? " is-claim" : ""}`}
                            disabled={busy}
                            onClick={() => {
                              setFocusedSlot(pr.roundSlot);
                              if (pr.hasUnclaimed && onClaimWinRound) {
                                onClaimWinRound(pr.roundSlot);
                              } else if (pr.hasUnclaimed && onOpenClaim) {
                                onOpenClaim();
                              } else {
                                onTabChange("active");
                              }
                            }}
                          >
                            {pr.hasUnclaimed ? "Claim" : "Open"}
                          </button>
                          <button
                            type="button"
                            className="wrx-icon-btn wrx-replay-btn"
                            title={`Load #${pr.roundSlot} allocation into Mine`}
                            aria-label={`Re-mine Round #${pr.roundSlot} curve`}
                            onClick={() => {
                              const amtStr =
                                pr.committedLamports > 0n
                                  ? formatSolFloat(
                                      Number(pr.committedLamports) / 1e9,
                                    )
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
              <MineTradingJournal
                rounds={pastRounds.map<JournalRoundInput>((r) => {
                  const pr = protoRoundBySlot.get(String(r.roundSlot));
                  const itemWin = r.items.find(
                    (it) => typeof it.winningRange === "number",
                  )?.winningRange;
                  const exactStakeSol =
                    r.exactStakeLamports != null
                      ? Number(r.exactStakeLamports) / 1e9
                      : r.items.reduce(
                          (sum, it) =>
                            sum + (it.exact ? Number(it.stakedSol || 0) : 0),
                          0,
                        );
                  return {
                    roundSlot: r.roundSlot,
                    committedSol: Number(r.committedLamports) / 1e9,
                    returnedSol: Number(r.solReturnLamports) / 1e9,
                    exactStakeSol,
                    satAwarded: Number(r.satAwardedAtoms) / 1e9,
                    btcAwarded: Number(r.btcAcquiredAtoms) / 1e8,
                    curveWeightsBps: r.curveWeights,
                    startSec:
                      pr?.start ?? (pr?.settledAt ? pr.settledAt - 600 : null),
                    winningRange: pr?.winningRange ?? itemWin ?? null,
                    innerBps: pr?.innerBps ?? null,
                    outerBps: pr?.outerBps ?? null,
                  };
                })}
                epochSec={stats?.epoch ?? null}
                sessions={sessions.map<JournalSessionInput>((s) => {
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
            <h2>On-chain activity</h2>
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
                {history.slice(0, 16).map((h) => {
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
                          <span>{humanizeAction(h.kind)}</span>
                          {h.amountSol ? (
                            <span className="mine-muted-note">
                              · {formatSolFloat(h.amountSol)} SOL
                            </span>
                          ) : h.amountSat ? (
                            <span className="mine-muted-note">
                              · {formatSatFloat(h.amountSat)} WENSAT
                            </span>
                          ) : h.amountBtc ? (
                            <span className="mine-muted-note">
                              · {formatBtcFloat(h.amountBtc)} BTC
                            </span>
                          ) : null}
                        </span>
                      </td>
                      <td>{h.roundSlot > 0 ? `#${h.roundSlot}` : "—"}</td>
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

          {visibleTapeRounds.length === 0 ? (
            <p className="wrx-muted-line">No settled rounds indexed yet.</p>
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
                    const winIdx = r.winningRange ?? 2;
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
                          if (!onInspectMarketRound) return;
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
                            code: r.code || RANGE_LABELS[winIdx] || "C",
                            settledAt: r.settledAt || streakMatch?.settledAt,
                          });
                        }}
                      >
                        <th scope="row">#{r.roundSlot}</th>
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
                            {r.code || RANGE_LABELS[winIdx]}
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
