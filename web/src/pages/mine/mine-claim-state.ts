import type { EntryHistoryItem, SelfKeeperStatus } from "../../wen-mining";

export type ClaimMode = "manual" | "automatic" | "confirming";

export function miningClaimMode(
  history: readonly EntryHistoryItem[],
  walletId: string,
  cluster: string,
  enabled: boolean,
  keeper: SelfKeeperStatus | null,
  now: number,
): ClaimMode {
  if (!walletId) return "manual";
  if (
    history.some(
      (r) =>
        r.walletId === walletId &&
        r.cluster === cluster &&
        r.kind.startsWith("claim_") &&
        ["reserved", "broadcast", "broadcasting", "unknown"].includes(r.status),
    )
  )
    return "confirming";
  const age = now - (keeper?.lastSweepAt ?? 0);
  return enabled &&
    keeper?.running &&
    keeper.cluster === cluster &&
    !keeper.lastError &&
    age >= -5 &&
    age <= 90
    ? "automatic"
    : "manual";
}

// A current preference says nothing about who submitted an older claim.
export function autoClaimAssets(
  history: readonly EntryHistoryItem[],
  walletId: string,
  cluster: string,
  slot: number,
) {
  const assets = new Set<string>();
  for (const row of history) {
    if (
      !row.autoClaim ||
      row.status !== "confirmed" ||
      !row.txSignature ||
      row.walletId !== walletId ||
      row.cluster !== cluster ||
      row.roundSlot !== slot
    )
      continue;
    if (row.kind === "claim_sat") assets.add("WENSAT");
    if (
      row.kind === "claim_sol" ||
      (row.kind === "claim_btc" && Number(row.amountSol) > 0)
    )
      assets.add("SOL");
    if (row.kind === "claim_btc" && Number(row.amountBtc) > 0)
      assets.add("BTC");
  }
  return [...assets].join(" · ");
}
