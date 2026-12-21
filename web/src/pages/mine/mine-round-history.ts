import type {
  ArchivedWalletRound,
  ClaimableRoundItem,
  EntryHistoryItem,
  LeaderboardRound,
  PortfolioResponse,
} from "../../wen-mining";
import { RANGE_LABELS } from "../MineAllocationCurve";
import { archiveAmounts, solToLamportsBig } from "./mine-format";
export function bigStr(v?: string | null): bigint {
  return typeof v === "string" && /^[0-9]+$/.test(v) ? BigInt(v) : 0n;
}

export function claimKey(c: ClaimableRoundItem) {
  return [c.roundSlot, c.shardId, c.page, c.entryRow, c.nonce ?? ""].join(":");
}
export function liveClaims(items: readonly ClaimableRoundItem[]) {
  return Array.from(new Map(items.map((c) => [claimKey(c), c])).values());
}
export function claimAmounts(c: ClaimableRoundItem) {
  return {
    sol: c.solClaimed ? 0n : bigStr(c.solLamports),
    escape: c.btcClaimed ? 0n : bigStr(c.escapeSolLamports),
    sat: bigStr(c.vestedSatAtoms),
    btc: c.btcClaimed ? 0n : bigStr(c.btcAtoms),
  };
}
export function claimSummary(
  items: readonly ClaimableRoundItem[],
  stakingBtc = 0,
) {
  const slots = new Set<number>();
  let sol = 0n,
    sat = 0n,
    btc = 0n;
  for (const c of liveClaims(items)) {
    const a = claimAmounts(c);
    if (a.sol + a.escape + a.sat + a.btc > 0n) slots.add(c.roundSlot);
    sol += a.sol + a.escape;
    sat += a.sat;
    btc += a.btc;
  }
  const staking = BigInt(Math.max(0, Math.round(stakingBtc * 1e8)));
  return { sol, sat, btc, staking, count: slots.size + Number(staking > 0n) };
}
export function btcToAtomsBig(btc?: number | null): bigint {
  if (typeof btc !== "number" || !Number.isFinite(btc) || btc <= 0) return 0n;
  return BigInt(Math.round(btc * 1e8));
}

export function satToAtomsBig(sat?: number | null): bigint {
  if (typeof sat !== "number" || !Number.isFinite(sat) || sat <= 0) return 0n;
  return BigInt(Math.round(sat * 1e9));
}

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
  // All SOL returned, including an explicit fallback exactly once.
  solReturnLamports: bigint;
  archive?: ArchivedWalletRound;
  items?: ClaimableRoundItem[];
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

export interface AggregatedPastRound extends PortfolioRoundSummary {
  primarySelection: number;
  selectionCode: string;
  items: ClaimableRoundItem[];
}

function rangeWeights(stakes: readonly bigint[]) {
  const sum = stakes.reduce((n, v) => n + v, 0n);
  if (sum <= 0n) return null;
  const weights = stakes.map((n) => Number((n * 10000n + sum / 2n) / sum));
  weights[weights.indexOf(Math.max(...weights))] +=
    10000 - weights.reduce((a, b) => a + b, 0);
  return weights;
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
  const actionable = new Set(claimItems.map(claimKey));
  const sourceItems = liveClaims([...settledItems, ...claimItems]);
  const bySlot = new Map<
    number,
    PortfolioRoundSummary & {
      rangeLamports: bigint[];
      items: ClaimableRoundItem[];
    }
  >();
  function roundFor(slot: number, winningRange?: number | null) {
    let acc = bySlot.get(slot);
    if (!acc) {
      const pr = protoRoundBySlot.get(slot);
      const winR =
        typeof winningRange === "number" &&
        winningRange >= 0 &&
        winningRange < 5
          ? winningRange
          : typeof pr?.winningRange === "number" &&
              pr.winningRange >= 0 &&
              pr.winningRange < 5
            ? pr.winningRange
            : null;
      acc = {
        roundSlot: slot,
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
        items: [],
        hasUnclaimed: false,
        curveWeights: null,
      };
      bySlot.set(slot, acc);
    }

    return acc;
  }
  for (const item of sourceItems) {
    const acc = roundFor(item.roundSlot, item.winningRange);
    acc.items.push(item);
    const comm = solToLamportsBig(item.stakedSol);
    const solRet = bigStr(item.solLamports);
    const satRemaining = bigStr(item.satAtoms);
    const satVested = bigStr(item.vestedSatAtoms);
    const satClaimed = bigStr(item.satClaimedAtoms);
    const satAwardedExplicit = bigStr(item.satAwardedAtoms);
    const satAwarded =
      satAwardedExplicit > 0n
        ? satAwardedExplicit
        : satRemaining + satClaimed > 0n
          ? satRemaining + satClaimed
          : satVested;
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
      item.exact ??
      (acc.winningRange !== null && item.selection === acc.winningRange);
    const isNear = !isExact && satAwarded > 0n;

    acc.entryCount += 1;
    acc.committedLamports += comm;
    if (isExact && comm > 0n) {
      acc.exactStakeLamports += comm;
    }
    if (item.selection >= 0 && item.selection < 5) {
      acc.rangeLamports[item.selection] += comm;
    }

    const escSol = bigStr(item.escapeSolLamports);
    acc.solReturnLamports += solRet + (item.btcClaimed ? escSol : 0n);
    if (item.solClaimed) acc.solClaimedLamports += solRet;
    if (item.btcClaimed) acc.solClaimedLamports += escSol;
    // Settled receipts establish awards. Only the live claim list can authorize payment.
    if (actionable.has(claimKey(item))) {
      const ready = claimAmounts(item);
      acc.solUnclaimedLamports += ready.sol;
      acc.btcEscapeLamports += ready.escape;
      acc.satUnclaimedAtoms += ready.sat;
      acc.btcUnclaimedAtoms += ready.btc;
    }
    acc.satAwardedAtoms += satAwarded;
    acc.satVestedAtoms += satVested;
    acc.satClaimedAtoms += satClaimed;
    acc.btcAcquiredAtoms += btcAcquired;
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
  const seenHistory = new Set<string>();
  for (const h of history) {
    if (h.status !== "confirmed") continue;
    if (h.roundSlot <= 0 || (currentSlot > 0 && h.roundSlot >= currentSlot)) {
      continue;
    }
    // Never deduplicate by signature: one commit may have five different legs.
    if (h.id && seenHistory.has(h.id)) continue;
    if (h.id) seenHistory.add(h.id);
    const kind = h.kind.toLowerCase();
    const isCommit = kind.includes("commit");
    const isClaimSol = kind.includes("claim_sol");
    const isClaimSat = kind.includes("claim_sat");
    const isClaimBtc = kind.includes("claim_btc");
    const isClaim = isClaimSol || isClaimSat || isClaimBtc;
    const fromOnChain = onChainSlots.has(h.roundSlot);
    if (!isCommit && !isClaim) continue;
    const existing = roundFor(h.roundSlot);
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
        existing.rangeLamports[sel] += comm;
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
  }
  return Array.from(bySlot.values(), ({ rangeLamports, ...round }) => ({
    ...round,
    curveWeights: rangeWeights(rangeLamports),
    hasUnclaimed:
      round.solUnclaimedLamports > 0n ||
      round.satUnclaimedAtoms > 0n ||
      round.btcUnclaimedAtoms > 0n ||
      round.btcEscapeLamports > 0n,
  })).sort((a, b) => b.roundSlot - a.roundSlot);
}

// Older archives had only display numbers. Do not infer precision beyond
// the safe integer range when one of those rows is encountered.
export function archiveRewards(ar: ArchivedWalletRound) {
  function amount(raw: string | undefined, human: number, scale: number) {
    if (raw !== undefined)
      return /^(0|[1-9]\d{0,19})$/.test(raw) && BigInt(raw) < 1n << 64n
        ? BigInt(raw)
        : null;
    const units = Math.round(human * scale);
    return Number.isSafeInteger(units) && units >= 0 ? BigInt(units) : null;
  }
  return {
    sat: amount(ar.satAtoms, ar.satAwarded, 1e9),
    btc: amount(ar.btcAtoms, ar.btcAwarded, 1e8),
  };
}

// A later fallback may enrich the exact same receipt. Conflicting payments
// or differing principal evidence are ambiguous, regardless of input order.
export function verifiedArchives(
  rows: readonly ArchivedWalletRound[],
  currentSlot: number,
) {
  const chosen = new Map<number, ArchivedWalletRound>();
  const conflicts = new Set<number>();
  for (const row of rows) {
    const slot = row.roundSlot;
    if (
      !Number.isSafeInteger(slot) ||
      slot <= 0 ||
      slot >= currentSlot ||
      conflicts.has(slot) ||
      !archiveAmounts(row)
    )
      continue;
    const prev = chosen.get(slot);
    if (prev) {
      const oldPaid = bigStr(prev.fallbackPaidLamports),
        newPaid = bigStr(row.fallbackPaidLamports);
      if (
        prev.start !== row.start ||
        prev.entries !== row.entries ||
        prev.stakeLamports !== row.stakeLamports ||
        archiveAmounts(prev)!.principal !== archiveAmounts(row)!.principal ||
        prev.winningRange !== row.winningRange ||
        prev.rangeStakeLamports!.some(
          (v, i) => v !== row.rangeStakeLamports![i],
        ) ||
        archiveRewards(prev).sat !== archiveRewards(row).sat ||
        archiveRewards(prev).btc !== archiveRewards(row).btc ||
        (oldPaid > 0n && newPaid > 0n && oldPaid !== newPaid)
      ) {
        conflicts.add(slot);
        chosen.delete(slot);
        continue;
      }
      if (newPaid <= oldPaid) continue;
    }
    chosen.set(slot, row);
  }
  return chosen.values();
}
// Award totals repair partial pages. Claim status comes only from receipts or live pages.
export function mergePortfolioArchive(
  base: PortfolioRoundSummary[],
  archived: NonNullable<PortfolioResponse["archivedRounds"]>,
  currentSlot: number,
) {
  const bySlot = new Map(base.map((r) => [r.roundSlot, r]));
  for (const ar of verifiedArchives(archived, currentSlot)) {
    const existing = bySlot.get(ar.roundSlot);
    const { sat, btc } = archiveRewards(ar);
    if (sat === null || btc === null) continue;
    const { stake, principal, total, stakes } = archiveAmounts(ar)!;
    if (existing && existing.committedLamports > stake) continue;

    const entries = existing?.entries ?? [];
    // A batch receipt can be attached to a single leg. Show range stakes
    // instead of attributing the whole payout to that leg.
    const detailed =
      entries.length === ar.entries &&
      entries.reduce((n, e) => n + e.committedLamports, 0n) === stake &&
      entries.reduce((n, e) => n + e.returnedLamports, 0n) === principal &&
      entries.reduce((n, e) => n + e.satAwardedAtoms, 0n) === sat &&
      entries.every((e) => e.returnedLamports > 0n);
    const bps = rangeWeights(stakes.map(BigInt));
    bySlot.set(ar.roundSlot, {
      archive: ar,
      items: existing?.items ?? [],
      roundSlot: ar.roundSlot,
      entryCount: ar.entries,
      committedLamports: stake,
      exactStakeLamports:
        ar.exactHits > 0 &&
        ar.winningRange != null &&
        stakes[ar.winningRange] !== undefined
          ? BigInt(stakes[ar.winningRange])
          : solToLamportsBig(ar.exactStakeSol ?? 0),
      solReturnLamports: total,
      solUnclaimedLamports: existing?.solUnclaimedLamports ?? 0n,
      // Auto-paid SOL fallback belongs to the return, not the user's claim total.
      solClaimedLamports: existing?.solClaimedLamports ?? 0n,
      satAwardedAtoms: sat,
      satVestedAtoms: existing?.satVestedAtoms ?? 0n,
      satClaimedAtoms: existing?.satClaimedAtoms ?? 0n,
      satUnclaimedAtoms: existing?.satUnclaimedAtoms ?? 0n,
      btcAcquiredAtoms: btc,
      btcUnclaimedAtoms: existing?.btcUnclaimedAtoms ?? 0n,
      btcClaimedAtoms: existing?.btcClaimedAtoms ?? 0n,
      btcEscapeLamports: existing?.btcEscapeLamports ?? 0n,
      hasUnclaimed: existing?.hasUnclaimed ?? false,
      winningRange: ar.winningRange ?? existing?.winningRange ?? null,
      curveWeights: bps,
      entries: detailed ? entries : [],
    });
  }
  return Array.from(bySlot.values())
    .filter(
      (r) =>
        r.archive !== undefined ||
        r.solReturnLamports > 0n ||
        r.hasUnclaimed ||
        r.satAwardedAtoms > 0n ||
        r.btcAcquiredAtoms > 0n ||
        (r.items?.length ?? 0) > 0,
    )
    .map((r): AggregatedPastRound => {
      const weights = r.curveWeights;
      const primarySelection = weights
        ? weights.indexOf(Math.max(...weights))
        : (r.archive?.favoriteRange ?? r.items?.[0]?.selection ?? 2);
      return {
        ...r,
        items: r.items ?? [],
        primarySelection,
        selectionCode:
          r.entryCount > 1
            ? r.entryCount + " ranges"
            : (RANGE_LABELS[primarySelection] ?? "—"),
      };
    })
    .sort((a, b) => b.roundSlot - a.roundSlot);
}

export function aggregatePastRounds(
  claimItems: readonly ClaimableRoundItem[],
  history: readonly EntryHistoryItem[],
  currentSlot: number,
  archived: PortfolioResponse["archivedRounds"] = [],
  settledItems: readonly ClaimableRoundItem[] = [],
  protocol: ReadonlyMap<number, LeaderboardRound> = new Map(),
): AggregatedPastRound[] {
  return mergePortfolioArchive(
    summarizePortfolioRounds(
      settledItems,
      claimItems,
      currentSlot > 0 ? history : [],
      protocol,
      currentSlot,
    ),
    archived ?? [],
    currentSlot,
  );
}

// Archive rows and live pages are scoped by the backend to one wallet and
// deployment. The individual transaction records also carry their own scope.
export function walletRoundHistory(
  portfolio: PortfolioResponse | undefined | null,
  currentSlot: number,
  protocol?: ReadonlyMap<number, LeaderboardRound>,
) {
  if (!portfolio) return [];
  const history =
    portfolio.history?.filter(
      (h) =>
        h.walletId === portfolio.walletId && h.cluster === portfolio.cluster,
    ) ?? [];
  return aggregatePastRounds(
    portfolio.claimItems ?? [],
    history,
    currentSlot,
    portfolio.archivedRounds,
    portfolio.settledItems,
    protocol,
  );
}
