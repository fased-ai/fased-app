import { it, expect } from "vitest";
import type { EntryHistoryItem, SelfKeeperStatus } from "../../wen-mining";
import { miningClaimMode, autoClaimAssets } from "./mine-claim-state";
const healthy = {
  running: true,
  lastSweepAt: 100,
  cluster: "devnet",
} as SelfKeeperStatus;
const entry = {
  walletId: "A",
  roundSlot: 2734,
  cluster: "devnet",
  kind: "claim_sat",
  autoClaim: true,
  txSignature: "tx",
  status: "confirmed",
} as EntryHistoryItem;
it("keeps stale or stopped automatic wallets actionable and pending signatures read-only", () => {
  const state = (k: SelfKeeperStatus | null, enabled = true) =>
    miningClaimMode([], "A", "devnet", enabled, k, 115);
  expect(state(healthy)).toBe("automatic");
  expect(state(healthy, false)).toBe("manual");
  for (const k of [
    null,
    { ...healthy, lastError: "policy" },
    { ...healthy, running: false },
    { ...healthy, lastSweepAt: 1 },
    { ...healthy, cluster: "mainnet-beta" },
  ])
    expect(state(k)).toBe("manual");
  const pending = [{ ...entry, status: "unknown" }];
  expect(miningClaimMode(pending, "A", "devnet", false, null, 115)).toBe(
    "confirming",
  );
  expect(miningClaimMode(pending, "B", "devnet", false, null, 115)).toBe(
    "manual",
  );
});
it("attributes confirmed automatic claims to the specific wallet and round only", () => {
  const label = (r: EntryHistoryItem) =>
    autoClaimAssets([r], "A", "devnet", 2734);
  expect(label(entry)).toBe("WENSAT");
  for (const patch of [
    { status: "unknown" },
    { status: "failed" },
    { walletId: "B" },
    { autoClaim: false },
    { cluster: "mainnet-beta" },
    { roundSlot: 2730 },
    { txSignature: "" },
  ])
    expect(label({ ...entry, ...patch })).toBe("");
});
