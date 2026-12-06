import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { filterRoleMiningWallets } from "./wen-mining";
import type { SolanaWallet } from "./wallets";

function makeMiningWallet(
  id: string,
  overrides: Partial<SolanaWallet["policy"]> = {},
): SolanaWallet {
  return {
    id,
    handle: id,
    name: id,
    custody: "native_signer",
    role: "mining",
    publicKey: `Pubkey_${id}`,
    policy: {
      version: 1,
      policyHash: "h1",
      role: "mining",
      frozen: false,
      approvalMode: "bounded_auto",
      operations: [],
      programs: [],
      destinations: [],
      solCap: {
        asset: "SOL",
        decimals: 9,
        maxPerTxRaw: "500000000",
        maxDailyRaw: "5000000000",
      },
      tokenCaps: [],
      maxSlippageBps: 100,
      mining: {
        cluster: "devnet",
        maxSolPerRoundLamports: "500000000",
        maxDailySolLamports: "5000000000",
        allowedStrategies: ["wide"],
        autoClaim: true,
      },
      ...overrides,
    },
    policyAcknowledged: true,
    connections: {
      agentIds: [],
      defaultAgentWallet: false,
      allowTradeManual: false,
      allowTradeBots: false,
      allowedVenues: [],
      skillGrants: [],
    },
    rpc: { configured: true, cluster: "devnet", version: 1 },
    dailySpentLamports: "0",
    dailyReservedLamports: "0",
    createdAt: 1,
    updatedAt: 1,
  };
}

describe("Wave B: #mine wallet UX and multi-wallet safety contracts", () => {
  it("excludes archived mining wallets while keeping active and draining wallets", () => {
    const filtered = filterRoleMiningWallets(
      [
        makeMiningWallet("active-1"),
        makeMiningWallet("draining-1", { draining: true }),
        makeMiningWallet("archived-1", { archived: true }),
      ],
      "devnet",
    );
    expect(filtered.map((w) => w.id)).toEqual(["active-1", "draining-1"]);
  });

  it("removes internal flags, RPC form, and wallet switcher from #mine Limits modal while keeping Stake auto-stake toggle", () => {
    const mineSrc = readFileSync(
      new URL("./pages/MineWorkspace.tsx", import.meta.url),
      "utf8",
    );
    const stakeSrc = readFileSync(
      new URL("./pages/mine/MineStakePage.tsx", import.meta.url),
      "utf8",
    );

    expect(mineSrc).not.toContain("Active Mining Wallet");
    expect(mineSrc).not.toContain("Devnet Program Profile");
    expect(mineSrc).not.toContain("Backup round settlement");
    expect(mineSrc).not.toContain("Enable Mainnet mining");
    expect(mineSrc).toContain('approvalMode: "bounded_auto"');
    expect(mineSrc).toContain("autoConfirmManual: true");
    expect(mineSrc).toContain("autoClaim: true");
    expect(mineSrc).toContain('fetchMiningStopPreflight(core, cluster, "")');
    expect(stakeSrc).toContain("Auto-stake claimed WENSAT");
  });

  it("dispatches multi-round and scheduled composer sessions with mode auto so SelfKeeper executes them", () => {
    const mineSrc = readFileSync(
      new URL("./pages/MineWorkspace.tsx", import.meta.url),
      "utf8",
    );
    const matches = [
      ...mineSrc.matchAll(
        /createMiningSession\([\s\S]{0,450}?mode:\s*"([^"]+)"/g,
      ),
    ].map((m) => m[1]);
    expect(matches.length).toBeGreaterThanOrEqual(2);
    expect(matches.every((mode) => mode === "auto")).toBe(true);
  });
});
