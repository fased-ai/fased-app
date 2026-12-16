import type { ExecutionReceipt, PortfolioResponse } from "../../wen-mining";
import { archiveAmounts } from "./mine-format";
import { archiveRewards, verifiedArchives } from "./mine-round-history";

export function units(value?: string, signed = false) {
  if (typeof value !== "string" || !/^(?:0|-?[1-9]\d{0,19})$/.test(value))
    return null;
  const n = BigInt(value),
    limit = 1n << 64n;
  return n >= limit || n <= -limit || (!signed && n < 0n) ? null : n;
}

// Only the payer's finalized transaction contributes fees or token moves.
// Award amounts and later credits describe the same lifecycle. Never sum them.
export function walletStatement(p: PortfolioResponse) {
  function blank(roundSlot: number) {
    return {
      roundSlot,
      fees: 0n,
      deposited: 0n,
      refunded: 0n,
      committed: 0n,
      failed: 0,
      satCredited: 0n,
      btcCredited: 0n,
      staked: 0n,
      withdrawn: 0n,
      stakingBtc: 0n,
      pending: false,
      signatures: new Set<string>(),
    };
  }
  const rows = new Map<number, ReturnType<typeof blank>>();
  function row(slot: number) {
    let r = rows.get(slot);
    if (!r) {
      r = blank(slot);
      rows.set(slot, r);
    }
    return r;
  }
  const seen = new Map<string, ExecutionReceipt>();
  for (const tx of p.executions ?? []) {
    if (tx.walletId !== p.walletId || tx.cluster !== p.cluster) continue;
    const r = row(tx.roundSlot);
    const old = seen.get(tx.signature);
    if (old) {
      if (JSON.stringify(old) !== JSON.stringify(tx)) {
        r.pending = true;
        row(old.roundSlot).pending = true;
      }
      continue;
    }
    seen.set(tx.signature, tx);
    const fee = units(tx.feeLamports),
      deposit = units(tx.rentDepositedLamports),
      refund = units(tx.rentRefundedLamports),
      commit = units(tx.committedLamports),
      sat = units(tx.satDeltaAtoms, true),
      btc = units(tx.btcDeltaAtoms, true);
    if (
      !tx.signature ||
      !Number.isSafeInteger(tx.slot) ||
      !tx.slot ||
      tx.slot < 0 ||
      fee === null ||
      deposit === null ||
      refund === null ||
      commit === null ||
      sat === null ||
      btc === null ||
      (tx.status !== "confirmed" && tx.status !== "failed") ||
      (tx.status === "failed" && (deposit || refund || commit || sat || btc))
    ) {
      r.pending = true;
      continue;
    }
    r.signatures.add(tx.signature);
    r.fees += fee;
    r.deposited += deposit;
    r.refunded += refund;
    r.committed += commit;
    if (tx.status === "failed") {
      r.failed++;
      continue;
    }
    if (tx.kind === "stake" && sat < 0n) r.staked -= sat;
    else if (tx.kind === "unstake" && sat > 0n) r.withdrawn += sat;
    else if (sat > 0n) r.satCredited += sat;
    else if (sat < 0n) r.pending = true;
    if (tx.kind === "claim_staking" && btc > 0n) r.stakingBtc += btc;
    else if (btc > 0n) r.btcCredited += btc;
    else if (btc < 0n) r.pending = true;
  }
  for (const h of p.history ?? []) {
    if (h.walletId !== p.walletId || h.cluster !== p.cluster) continue;
    const tx = h.txSignature ? seen.get(h.txSignature) : undefined;
    if (
      !tx ||
      tx.roundSlot !== h.roundSlot ||
      tx.kind !== h.kind ||
      tx.status !== h.status
    )
      row(h.roundSlot).pending = true;
  }
  const archives = new Map(
    Array.from(
      verifiedArchives(p.archivedRounds ?? [], Number.MAX_SAFE_INTEGER),
      (ar) => [ar.roundSlot, ar],
    ),
  );
  for (const ar of p.archivedRounds ?? []) row(ar.roundSlot);
  return Array.from(rows.values(), (r) => {
    const ar = archives.get(r.roundSlot);
    const amounts = ar && archiveAmounts(ar);
    const awards = ar && archiveRewards(ar);
    if (!r.signatures.size || (ar && amounts?.stake !== r.committed))
      r.pending = true;
    const failedOnly =
      !ar &&
      r.failed > 0 &&
      r.failed === r.signatures.size &&
      !(p.archivedRounds ?? []).some((a) => a.roundSlot === r.roundSlot);
    const complete = !!(
      amounts &&
      ar &&
      (ar.returnComplete || amounts.fallback > 0n) &&
      amounts.stake === r.committed
    );
    const net = r.pending
      ? null
      : complete && amounts
        ? amounts.total - amounts.stake - r.fees
        : failedOnly
          ? -r.fees
          : null;
    return { ...r, amounts, awards, net, failedOnly };
  }).sort((a, b) => b.roundSlot - a.roundSlot);
}

// A replay supplies the simulated return percentage by eligible round.
// Weight it by each wallet's actual principal. Never scale observed receipts.
function blankComparison() {
  return {
    matched: 0,
    failed: 0,
    unresolved: 0,
    principal: 0n,
    returned: 0n,
    estimated: 0n,
    fallback: 0n,
    fees: 0n,
    deposited: 0n,
    refunded: 0n,
    net: 0n,
    sat: 0n,
    btc: 0n,
    allocations: Array<bigint>(5).fill(0n),
  };
}

export type ComparisonStatement = ReturnType<typeof blankComparison>;

export function comparisonStatement(
  p: PortfolioResponse,
  beforeSlot: number,
  replay?: ReadonlyMap<number, number>,
) {
  const total = blankComparison();
  for (const r of walletStatement(p)) {
    if (r.roundSlot <= 0 || r.roundSlot >= beforeSlot) continue;
    const pct = replay?.get(r.roundSlot);
    if (
      replay &&
      (pct === undefined || !Number.isFinite(pct) || pct < 0 || pct > 100)
    )
      continue;
    if (r.net === null) {
      total.unresolved++;
      continue;
    }
    total.failed += r.failed;
    total.fees += r.fees;
    total.net += r.net;
    total.deposited += r.deposited;
    total.refunded += r.refunded;
    total.sat += r.satCredited;
    total.btc += r.btcCredited;
    if (!r.amounts) continue; // A failed-only commit still costs its network fee.
    total.matched++;
    total.principal += r.amounts.stake;
    total.returned += r.amounts.total;
    total.fallback += r.amounts.fallback;
    r.amounts.stakes.forEach(
      (amount, i) => (total.allocations[i] += BigInt(amount)),
    );
    if (pct !== undefined) {
      const rate = BigInt(Math.round(pct * 1e7));
      total.estimated += (r.amounts.stake * rate + 500000000n) / 1000000000n;
    }
  }
  return total;
}

export function combineStatements(rows: ComparisonStatement[]) {
  const total = blankComparison();
  for (const row of rows) {
    for (const k of ["matched", "failed", "unresolved"] as const)
      total[k] += row[k];
    for (const k of [
      "principal",
      "returned",
      "estimated",
      "fallback",
      "fees",
      "deposited",
      "refunded",
      "net",
      "sat",
      "btc",
    ] as const)
      total[k] += row[k];
    row.allocations.forEach((amount, i) => (total.allocations[i] += amount));
  }
  return total;
}

// Claim & Stake must not consume a pre-existing balance when a refresh is
// missing, reflects a different account, or precedes the credit.
export function newlyClaimedStake(
  before: PortfolioResponse,
  after: PortfolioResponse | null,
  expected: bigint,
) {
  if (
    !after ||
    !before.walletId ||
    !before.walletPublicKey ||
    after.walletId !== before.walletId ||
    after.cluster !== before.cluster ||
    after.walletPublicKey !== before.walletPublicKey ||
    !before.balancesReady ||
    !after.balancesReady ||
    expected <= 0n
  )
    return 0n;
  const old = units(before.satBalanceAtoms),
    current = units(after.satBalanceAtoms);
  if (old === null || current === null || current <= old) return 0n;
  return current - old < expected ? current - old : expected;
}
