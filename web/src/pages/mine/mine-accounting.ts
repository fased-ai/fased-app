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
