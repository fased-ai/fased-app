import type { SolanaWallet } from "../../wallets";
import type {
  EntryHistoryItem,
  PortfolioResponse,
  SelfKeeperStatus,
} from "../../wen-mining";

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

export function walletClaimMode(
  wallet: SolanaWallet | null | undefined,
  portfolio: PortfolioResponse | null,
  walletId: string,
  cluster: string,
  signerReady: boolean,
  keeper: SelfKeeperStatus | null,
  now: number,
): ClaimMode {
  const bound =
    portfolio?.walletId === walletId && portfolio.cluster === cluster;
  return miningClaimMode(
    bound ? (portfolio.history ?? []) : [],
    walletId,
    cluster,
    bound &&
      signerReady &&
      wallet?.id === walletId &&
      wallet.role === "mining" &&
      wallet.custody === "native_signer" &&
      !!wallet.rpc?.configured &&
      (wallet.rpc.cluster === "mainnet"
        ? "mainnet-beta"
        : wallet.rpc.cluster) === cluster &&
      !!wallet.policy.mining?.autoClaim &&
      wallet.policy.mining.cluster === cluster &&
      !wallet.policy.frozen &&
      !wallet.policy.archived,
    keeper,
    now,
  );
}
