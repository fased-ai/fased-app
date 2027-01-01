import { describe, expect, it } from "vitest";
import {
  canRemoveWallet,
  solscanTxUrl,
  solscanAddressUrl,
  solscanTokenUrl,
  evmExplorerUrl,
  lighterExplorerUrl,
  approvalModeLabel,
  auditActionLabel,
  buildTradingActivationConnections,
  buildTradingActivationPolicy,
  defaultRpcState,
  clearRpcSecrets,
  rpcBackupError,
  detectClusterFromUrl,
  encodeQrMatrix,
  isMiningWalletReady,
  isTradingWalletReady,
  ledgerStateLabel,
  resolveRpcUrl,
  reviewStatusLabel,
  roleLabel,
  rpcProviderLabel,
  validateRpcClusterMatch,
  walletActivityVisual,
  walletStatusBadge,
} from "./wallet-helpers";
import { isVaultLockedError, type SolanaWallet } from "../../wallets";

function sampleWallet(overrides: Partial<SolanaWallet> = {}): SolanaWallet {
  return {
    id: "miner-1",
    handle: "@wallet:miner-1",
    name: "Devnet Miner",
    custody: "native_signer",
    role: "mining",
    publicKey: "7SZLdVwW2V8y9n2E6mX4q3P5tK1uR8sL9vN2bC4dFzp",
    policy: {
      version: 1,
      policyHash: "abcdef1234567890",
      role: "mining",
      frozen: false,
      approvalMode: "manual_review",
      operations: [],
      programs: [],
      destinations: [],
      solCap: {
        asset: "solana:native",
        symbol: "SOL",
        decimals: 9,
        maxPerTxRaw: "0",
        maxDailyRaw: "0",
      },
      tokenCaps: [],
      maxSlippageBps: 50,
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
    rpc: {
      configured: true,
      host: "https://devnet.helius-rpc.com",
      cluster: "devnet",
      version: 1,
    },
    dailySpentLamports: "0",
    dailyReservedLamports: "0",
    createdAt: 1700000000,
    updatedAt: 1700000000,
    ...overrides,
  };
}

describe("wallet-helpers", () => {
  it("maps internal developer enums to plain human labels", () => {
    expect(roleLabel("agent")).toBe("Automation");
    expect(roleLabel("mining")).toBe("Mining");
    expect(approvalModeLabel("manual_review")).toBe("Manual");
    expect(approvalModeLabel("semi_auto", "mining")).toBe("Auto-claim");
    expect(approvalModeLabel("bounded_auto")).toBe("Auto");
    expect(reviewStatusLabel("prepared", true)).toBe("Waiting for approval");
    expect(reviewStatusLabel("prepared", false)).toBe("Simulation failed");
    expect(ledgerStateLabel("broadcast")).toBe("Submitted");
    expect(auditActionLabel("policy_updated")).toBe("Limits updated");
    expect(rpcProviderLabel("https://devnet.helius-rpc.com")).toBe(
      "devnet.helius-rpc.com",
    );
    expect(rpcProviderLabel("https://api.devnet.solana.com")).toBe(
      "api.devnet.solana.com",
    );
    expect(rpcProviderLabel("https://rpc.example.com")).toBe("rpc.example.com");
  });

  it("builds Helius RPC URLs and blocks cross-cluster mismatches", () => {
    const devHelius = resolveRpcUrl({
      ...defaultRpcState("devnet", "helius"),
      heliusInput: "test-key-123",
    });
    expect(devHelius).toBe(
      "https://devnet.helius-rpc.com/?api-key=test-key-123",
    );
    expect(validateRpcClusterMatch(devHelius, "devnet")).toBeNull();
    expect(validateRpcClusterMatch(devHelius, "mainnet-beta")).toContain(
      "Solana Mainnet",
    );
  });

  it("detects mining/trading readiness and builds safe trading defaults", () => {
    const freshMiner = sampleWallet();
    expect(isMiningWalletReady(freshMiner)).toBe(false);

    const readyMiner = sampleWallet({
      policy: {
        ...freshMiner.policy,
        operations: ["mining.wen.commit"],
        mining: {
          cluster: "devnet",
          maxSolPerRoundLamports: "500000000",
          maxDailySolLamports: "5000000000",
          allowedStrategies: [],
          autoClaim: true,
        },
      },
    });
    expect(isMiningWalletReady(readyMiner)).toBe(true);
    const main = {
      ...readyMiner,
      rpc: { ...readyMiner.rpc, cluster: "mainnet-beta" },
      policy: {
        ...readyMiner.policy,
        mining: { ...readyMiner.policy.mining!, cluster: "mainnet-beta" },
      },
    };
    expect(isMiningWalletReady(main)).toBe(false);
    expect(walletStatusBadge(main)).toMatchObject({
      label: "Setup needed",
      reason: expect.stringContaining("verified deployment"),
    });
    expect(isMiningWalletReady({ ...main, rpc: readyMiner.rpc })).toBe(false);
    expect(
      isMiningWalletReady({
        ...readyMiner,
        policy: {
          ...readyMiner.policy,
          operations: ["solana.nativeTransfer"],
        },
      }),
    ).toBe(false);

    const trader = sampleWallet({
      role: "trading",
      connections: {
        ...freshMiner.connections,
        allowedVenues: ["solana", "hyperliquid"],
      },
    });
    expect(isTradingWalletReady(trader)).toBe(false);
    const actPol = buildTradingActivationPolicy(trader, "1", "5");
    const actConn = buildTradingActivationConnections(trader);
    expect(actPol.operations).toContain("jupiter.swap");
    expect(actPol.operations).toContain("jupiter.triggerV1");
    expect(actPol.operations).toContain("jupiter.recurringV1");
    expect(actPol.operations).toContain("solana.nativeTransfer");
    expect(actPol.allowBridgeDeposits).toBe(true);
    expect(actPol.allowOwnerAnyDestination).toBe(true);
    expect(actPol.allowOwnerCapOverride).toBe(true);
    expect(actPol.autoApproveMaxUsd).toBe(0);
    expect(actPol.minReserveLamports).toBe("0");
    expect(actPol.blockFreezeAuthority).toBe(false);
    expect(actPol.maxSlippageBps).toBeGreaterThanOrEqual(2500);
    expect(actConn.allowTradeManual).toBe(true);
    expect(actConn.allowTradeBots).toBe(false);
    expect(actConn.allowedVenues).toEqual(["solana"]);
    expect(
      isTradingWalletReady({ ...trader, policy: actPol, connections: actConn }),
    ).toBe(true);

    const agentW = sampleWallet({ role: "agent" });
    const agentPol = buildTradingActivationPolicy(agentW);
    const agentConn = buildTradingActivationConnections(agentW);
    expect(agentPol.solCap.maxPerTxRaw).toBe("250000000");
    expect(agentPol.solCap.maxDailyRaw).toBe("1000000000");
    expect(agentPol.operations).toContain("jupiter.triggerV1");
    expect(agentPol.operations).toContain("jupiter.recurringV1");
    expect(agentPol.operations).not.toContain("solana.nativeTransfer");
    expect(agentPol.operations).not.toContain("solana.splTransferChecked");
    expect(agentPol.allowBridgeDeposits).toBe(false);
    expect(agentConn.allowTradeManual).toBe(true);
    expect(agentConn.allowTradeBots).toBe(true);
    expect(agentConn.allowedVenues).toEqual(["solana"]);
    expect(
      isTradingWalletReady({
        ...agentW,
        policy: agentPol,
        connections: agentConn,
      }),
    ).toBe(true);
  });

  it("encodes valid local QR matrices for Solana Base58 addresses", () => {
    const qr = encodeQrMatrix("7SZLdVwW2V8y9n2E6mX4q3P5tK1uR8sL9vN2bC4dFzp");
    expect(qr.size).toBe(29);
    expect(qr.modules).toHaveLength(29 * 29);
    // Top-left finder pattern corner (0,0) and inner 3x3 center (3,3) must be dark.
    expect(qr.modules[0]).toBe(true);
    expect(qr.modules[3 * qr.size + 3]).toBe(true);
    // Quiet ring around top-left finder (0,7) must be light.
    expect(qr.modules[7]).toBe(false);
  });

  it("resolves cluster-aware Helius/Public URLs and detects 423 vault_locked errors", () => {
    expect(
      resolveRpcUrl({
        ...defaultRpcState("mainnet-beta", "helius"),
        heliusInput: "abc-key",
      }),
    ).toBe("https://mainnet.helius-rpc.com/?api-key=abc-key");
    expect(
      resolveRpcUrl({
        ...defaultRpcState("devnet", "public"),
      }),
    ).toBe("https://api.devnet.solana.com");
    expect(
      resolveRpcUrl({
        ...defaultRpcState("mainnet-beta", "public"),
      }),
    ).toBe("https://api.mainnet-beta.solana.com");

    expect(isVaultLockedError({ status: 423, code: "vault_locked" })).toBe(
      true,
    );
    expect(isVaultLockedError({ status: 423, message: "locked" })).toBe(true);
    expect(
      isVaultLockedError(new Error("signer RPC returned vault_locked")),
    ).toBe(true);
    expect(isVaultLockedError({ status: 403, code: "step_up_required" })).toBe(
      false,
    );
  });

  it("auto-detects cluster from RPC URLs cleanly", () => {
    expect(
      detectClusterFromUrl("https://devnet.helius-rpc.com/?api-key=abc"),
    ).toBe("devnet");
    expect(detectClusterFromUrl("https://api.devnet.solana.com")).toBe(
      "devnet",
    );
    expect(
      detectClusterFromUrl("https://mainnet.helius-rpc.com/?api-key=abc"),
    ).toBe("mainnet-beta");
    expect(detectClusterFromUrl("https://api.mainnet-beta.solana.com")).toBe(
      "mainnet-beta",
    );
    expect(detectClusterFromUrl("http://127.0.0.1:8899")).toBeNull();
  });

  it("computes clear human wallet status badges and activity visuals", () => {
    const base = sampleWallet();
    expect(walletStatusBadge(base, false)).toMatchObject({
      label: "Setup needed",
      tone: "warn",
    });
    expect(
      walletStatusBadge({
        ...base,
        policy: { ...base.policy, archived: true },
      }),
    ).toMatchObject({ label: "Archived", tone: "muted" });
    expect(
      walletStatusBadge({
        ...base,
        policy: { ...base.policy, frozen: true },
      }),
    ).toMatchObject({ label: "Frozen", tone: "danger" });
    expect(
      walletStatusBadge({
        ...base,
        policy: { ...base.policy, draining: true },
      }),
    ).toMatchObject({ label: "Draining", tone: "warn" });
    expect(
      walletStatusBadge({ ...base, custody: "watch_only", role: "watch" }),
    ).toMatchObject({ label: "Read-Only", tone: "muted" });
    expect(
      walletStatusBadge({ ...base, custody: "hardware_standard" }),
    ).toMatchObject({ label: "Hardware", tone: "muted" });
    expect(walletStatusBadge(base, true)).toMatchObject({
      label: "Vault Locked",
      tone: "warn",
    });

    const readyMiner = sampleWallet({
      policy: {
        ...base.policy,
        approvalMode: "bounded_auto",
        operations: ["mining.wen.commit"],
        mining: {
          cluster: "devnet",
          maxSolPerRoundLamports: "500000000",
          maxDailySolLamports: "5000000000",
          allowedStrategies: [],
          autoClaim: true,
        },
      },
    });
    expect(walletStatusBadge(readyMiner, false)).toMatchObject({
      label: "Active",
      tone: "ok",
    });
    expect(
      walletStatusBadge({
        ...readyMiner,
        dailySpentLamports: "5000000000",
      }),
    ).toMatchObject({ label: "Cap reached", tone: "warn" });
    expect(
      walletStatusBadge(readyMiner, false, {
        balanceError: "429 Too Many Requests",
      }),
    ).toMatchObject({ label: "RPC error", tone: "danger" });
    expect(
      walletStatusBadge(
        {
          ...readyMiner,
          policy: { ...readyMiner.policy, minReserveLamports: "50000000" },
        },
        false,
        { balance: { lamports: "10000000" } },
      ),
    ).toMatchObject({ label: "Active", tone: "ok" });
    expect(
      walletStatusBadge(sampleWallet({ role: "vault" }), false),
    ).toMatchObject({
      label: "Manual",
      tone: "muted",
    });

    expect(
      walletActivityVisual("ledger", "mining.wen.claim", "confirmed"),
    ).toEqual({ icon: "claim", tone: "claim" });
    expect(
      walletActivityVisual("ledger", "mining.wen.commit", "failed"),
    ).toEqual({ icon: "fail", tone: "fail" });
    expect(
      walletActivityVisual("review", "solana.nativeTransfer", "prepared"),
    ).toEqual({ icon: "scheduled", tone: "warn" });
    expect(walletActivityVisual("audit", "wallet_frozen", "ok")).toEqual({
      icon: "session-stop",
      tone: "stop",
    });
    expect(walletActivityVisual("audit", "freeze_policy", "ok")).toEqual({
      icon: "alert",
      tone: "info",
    });
  });
});

it("keeps Solana backup settings explicit and clears both endpoint secrets", () => {
  const primary = {
    ...defaultRpcState("devnet"),
    customUrl: "https://devnet.a.invalid/key",
  };
  const saved = "https://devnet.b.invalid";
  expect(rpcBackupError(primary)).toBeNull();
  expect(rpcBackupError(primary, saved)).toMatch(/confirm removal/);
  expect(rpcBackupError({ ...primary, removeBackup: true }, saved)).toBeNull();
  expect(
    rpcBackupError({ ...primary, backupUrl: "https://devnet.a.invalid/other" }),
  ).toMatch(/different host/);
  expect(
    rpcBackupError({ ...primary, backupUrl: "https://mainnet.b.invalid/" }),
  ).toMatch(/same network/);
  const backupOnly = { ...defaultRpcState("devnet"), backupUrl: saved };
  expect(rpcBackupError(backupOnly, "", primary.customUrl)).toBeNull();
  expect(rpcBackupError(backupOnly, "", saved)).toMatch(/different host/);
  expect(rpcBackupError(backupOnly, "", "https://mainnet.a.invalid")).toMatch(
    /same network/,
  );
  const pair = { ...primary, backupUrl: saved + "/private" };
  expect(rpcBackupError(pair, saved)).toBeNull();
  expect(clearRpcSecrets(pair)).toEqual(defaultRpcState("devnet"));
});

it("requires matching removal evidence even after acknowledging a balance", () => {
  const wallet = { id: "a", custody: "native_signer" } as const;
  const check = {
    walletId: "a",
    canDelete: false,
    canArchive: true,
    balanceVerified: true,
    recoveryExported: true,
    removalDigest: "fresh",
  };
  const ack = { backupConfirmed: true, ackFundedDelete: true };
  expect(canRemoveWallet(wallet, check, ack)).toBe(true);
  for (const change of [
    { walletId: "b" },
    { canArchive: false },
    { balanceVerified: false },
    { recoveryExported: false },
    { removalDigest: "" },
  ]) {
    expect(canRemoveWallet(wallet, { ...check, ...change }, ack)).toBe(false);
  }
  expect(
    canRemoveWallet(wallet, check, { ...ack, ackFundedDelete: false }),
  ).toBe(false);
  expect(
    canRemoveWallet(
      wallet,
      { ...check, canDelete: true },
      { ...ack, backupConfirmed: false },
    ),
  ).toBe(false);
  expect(
    canRemoveWallet(
      { ...wallet, custody: "watch_only" },
      { ...check, canDelete: true, removalDigest: "" },
      { backupConfirmed: false, ackFundedDelete: false },
    ),
  ).toBe(true);
});

it("counts a production account once and separates test, watch and partial balances", async () => {
  const { portfolioHoldings } = await import("./wallet-helpers");
  const h = {
    id: "a",
    venue: "hyperliquid",
    mainAddress: "0xabc",
    network: "mainnet",
    accountValueUsd: 100,
    balanceFetchedAt: Date.now(),
    hasCredentials: true,
  };
  const w = {
    id: "sol",
    role: "trading",
    publicKey: "Key",
    rpc: { cluster: "mainnet-beta" },
  };
  const bal = {
    walletId: "sol",
    publicKey: "Key",
    cluster: "mainnet-beta",
    totalUsd: 10,
    lamports: "1",
    solPriceUsd: 100,
  };
  const s = portfolioHoldings(
    [
      h,
      { ...h, id: "alias", mainAddress: "0xABC" },
      { ...h, id: "t", network: "testnet" },
      { ...h, id: "watch", hasCredentials: false, mainAddress: "0xdef" },
      {
        ...h,
        venue: "lighter",
        id: "b",
        lighterAccountIndex: 7,
        accountValueUsd: -5,
      },
    ],
    [w, { ...w, id: "watch", role: "watch" }, { ...w, id: "alias" }],
    { sol: bal },
  );
  expect(s.live).toBe(105);
  expect(s.liveSol).toBe(1e-9);
  expect(s.liveWalletCount).toBe(1);
  expect(portfolioHoldings([], [w], {}).liveSol).toBeUndefined();
  expect(
    portfolioHoldings([{ ...h, balanceFetchedAt: undefined }], [], {}).live,
  ).toBeUndefined();
  const old = { ...h, balanceFetchedAt: Math.floor(Date.now() / 1000) - 3600 };
  expect(portfolioHoldings([old], [], {}).live).toBeUndefined();
  expect(
    portfolioHoldings([{ ...h, network: "testnet" }], [], {}).live,
  ).toBeUndefined();
  expect(
    portfolioHoldings([], [w], {
      sol: {
        ...bal,
        totalUsd: undefined,
        solValueUsd: 10,
        tokens: [
          {
            mint: "USDC",
            amountHuman: "1",
            amountRaw: "1000000",
            decimals: 6,
            valueUsd: 2,
          },
        ],
      },
    }).live,
  ).toBe(12);
  expect(s.test).toBe(100);
  expect(s.accounts.map((a) => a.id)).toEqual(["a", "b"]);
  expect(
    portfolioHoldings([], [w], { sol: { ...bal, cluster: "devnet" } }).live,
  ).toBeUndefined();
  expect(
    portfolioHoldings(
      [h, { ...h, id: "b", mainAddress: "0xdef", accountValueUsd: undefined }],
      [],
      {},
    ).live,
  ).toBeUndefined();
});

it("keeps an explicit watch selection separate from check-all", async () => {
  const { checkWatchedWallets } = await import("../../wallets");
  const bodies: unknown[] = [];
  const core = {
    async request<T>(route: string, method?: string, body?: unknown) {
      expect([route, method]).toEqual(["wallets/watch/check", "POST"]);
      bodies.push(body);
      return {} as T;
    },
  };
  await checkWatchedWallets(core);
  await checkWatchedWallets(core, ["one"]);
  await checkWatchedWallets(core, []);
  expect(bodies).toEqual([{}, { ids: ["one"] }, { ids: [] }]);
});

it("shows unified USDC separately from perps without changing equity", async () => {
  const { unifiedUSDC } = await import("../../wallets");
  const account = {
    accountMode: "unifiedAccount",
    spotBalances: [{ coin: "USDC", total: "42.55", hold: "2" }],
  };
  expect(unifiedUSDC(account)).toBe(42.55);
  expect(unifiedUSDC({ ...account, accountMode: "default" })).toBeNull();
  expect(unifiedUSDC({ ...account, spotBalances: [] })).toBeNull();
  expect(
    unifiedUSDC({
      ...account,
      spotBalances: [{ coin: "USDC", total: "", hold: "0" }],
    }),
  ).toBeNull();
});

it("distinguishes shared and separate Hyperliquid USDC without adding collateral", async () => {
  const { hyperliquidFunds } = await import("../../wallets");
  for (const network of ["testnet", "mainnet"]) {
    const a = {
      network,
      accountMode: "default",
      spotBalances: [{ coin: "USDC", total: "42", hold: "2" }],
      accountValueUsd: 33,
      withdrawableUsd: 31,
    };
    expect(hyperliquidFunds(a)).toMatchObject({
      shared: false,
      transfer: true,
      total: 42,
      free: 40,
    });
    for (const accountMode of ["unifiedAccount", "portfolioMargin"]) {
      expect(hyperliquidFunds({ ...a, accountMode })).toMatchObject({
        shared: true,
        transfer: false,
        total: 42,
        free: 40,
      });
    }
    expect(
      hyperliquidFunds({ ...a, accountMode: "", spotBalances: [] }),
    ).toMatchObject({ transfer: false, total: null, free: null });
  }
});

it("offers owner funding only for a distinct main address and known network", async () => {
  const { hyperliquidOwnerFunding } = await import("../../wallets");
  const mainAddress = "0x" + "ab".repeat(20),
    agentAddress = "0x" + "12".repeat(20);
  const account = { mainAddress, agentAddress, network: "testnet" };
  expect(hyperliquidOwnerFunding(account)?.url).toBe(
    "https://app.hyperliquid-testnet.xyz/drip",
  );
  expect(hyperliquidOwnerFunding({ ...account, network: "mainnet" })?.url).toBe(
    "https://app.hyperliquid.xyz/trade",
  );
  for (const change of [
    { network: "" },
    { mainAddress: "" },
    { mainAddress: "0x" + "0".repeat(40) },
    { agentAddress: "0x" + "AB".repeat(20) },
  ]) {
    expect(hyperliquidOwnerFunding({ ...account, ...change })).toBeNull();
  }
});

it("limits Hyperliquid bridges to a Mainnet owner and keeps the approval slot on rotation", async () => {
  const { hyperliquidOwnerFunding, hyperliquidAgentName } =
    await import("../../wallets");
  const a = {
    mainAddress: "0x" + "ab".repeat(20),
    network: "testnet",
    agentAddress: "0x" + "12".repeat(20),
    name: "A very long account name",
  };
  expect(hyperliquidOwnerFunding(a)?.bridges).toBe(false);
  expect(hyperliquidOwnerFunding({ ...a, network: "mainnet" })?.bridges).toBe(
    true,
  );
  expect(
    hyperliquidOwnerFunding({
      ...a,
      network: "mainnet",
      vaultAddress: "0x" + "34".repeat(20),
    }),
  ).toBeNull();
  expect(hyperliquidAgentName({ ...a, agentName: "Fased-1111111111" })).toBe(
    "Fased-1111111111",
  );
});

it("keeps explorer destinations tied to the recorded chain", () => {
  for (const url of [solscanAddressUrl, solscanTokenUrl, solscanTxUrl]) {
    expect(url("abc", "testnet")).toContain("?cluster=testnet");
    expect(url("abc", "devnet")).toContain("?cluster=devnet");
    expect(url("abc", "mainnet-beta")).not.toContain("?cluster=");
  }
  expect(evmExplorerUrl(80002, "tx", "test")).toBe(
    "https://amoy.polygonscan.com/tx/test",
  );
  expect(evmExplorerUrl(137, "token", "asset")).toBe(
    "https://polygonscan.com/token/asset",
  );
  expect(evmExplorerUrl(421614, "address", "test")).toContain(
    "sepolia.arbiscan.io",
  );
  expect(evmExplorerUrl(999999, "tx", "missing")).toBeUndefined();
  expect(lighterExplorerUrl("abc", "testnet")).toBeUndefined();
  expect(lighterExplorerUrl("abc", "")).toBeUndefined();
  expect(lighterExplorerUrl("abc", "mainnet")).toContain(
    "https://app.lighter.xyz/explorer/",
  );
});

it("scopes venue reads to the encoded account and optional vault only", async () => {
  const api = await import("../../wallets");
  const calls: unknown[][] = [];
  const core = {
    request: async <T>(...args: unknown[]) => {
      calls.push(args);
      return {} as T;
    },
  };
  for (const [read, path] of [
    [api.fetchVenueAccountBalance, "balance"],
    [api.fetchVenueAccountPositions, "positions"],
    [api.fetchVenueAccountOpenOrders, "orders"],
    [api.fetchVenueAccountOrderHistory, "order-history"],
    [api.fetchVenueAccountFills, "fills"],
    [api.fetchVenueAccountFunding, "funding"],
    [api.fetchVenueAccountPortfolio, "portfolio"],
    [api.fetchVenueAccountSpotBalances, "spot-balances"],
    [api.fetchVenueAccountTwapSliceFills, "twap/fills"],
    [api.fetchVenueAccountTwapStates, "twap/states"],
  ] as const) {
    for (const vault of [undefined, "  ", " a/b&x=2 "]) {
      await read(core, "acct/a?", vault);
      expect(calls.pop()).toEqual([
        "wallets/venues/acct%2Fa%3F/" +
          path +
          (vault?.trim() ? "?vaultAddress=a%2Fb%26x%3D2" : ""),
        "GET",
      ]);
    }
  }
  await api.fetchVenueAccountSubAccounts(core, "acct/a?");
  expect(calls).toEqual([["wallets/venues/acct%2Fa%3F/subaccounts", "GET"]]);
});

describe("A8 venue read projection", () => {
  const now = 1798500551000;
  const a = {
    id: "a",
    venue: "hyperliquid",
    network: "mainnet",
    mainAddress: "0xabc",
    hasCredentials: true,
    balanceFetchedAt: now / 1000,
    accountValueUsd: 100,
    withdrawableUsd: 55,
    openPositions: 2,
  };
  it("expires Testnet shared USDC independently of Lighter available funds", async () => {
    const { portfolioHoldings, nextBalanceExpiry } =
      await import("./wallet-helpers");
    const hl = {
      ...a,
      network: "testnet",
      accountMode: "unifiedAccount",
      spotBalances: [{ coin: "USDC", total: "12.345678", hold: "2" }],
    };
    const lt = {
      ...a,
      id: "b",
      network: "testnet",
      venue: "lighter",
      lighterAccountIndex: 7,
      balanceFetchedAt: now + 500,
      accountValueUsd: 300,
      withdrawableUsd: 250.654321,
    };
    const venues = [hl, lt];
    const read = (age: number) => portfolioHoldings(venues, [], {}, now + age);
    const both = read(120000);
    expect(both.hasLive).toBe(false);
    expect(both.test).toBe(400);
    expect(both.readings.get(hl)?.label).toBe("12.345678 USDC");
    expect(nextBalanceExpiry(venues, now + 120000)).toBe(now + 120001);
    const partial = read(120001);
    expect(partial.test).toBeUndefined();
    expect(partial.readings.get(hl)?.label).toBe("—");
    expect(partial.readings.get(lt)?.availableLabel).toBe("$250.654321");
    expect(nextBalanceExpiry(venues, now + 120001)).toBe(now + 120501);
    expect(read(120501).readings.get(lt)?.availableLabel).toBe("—");
  });
  it("compares aliases on the same clock and counts one receipt per network", async () => {
    const { portfolioHoldings } = await import("./wallet-helpers");
    const prior = {
      ...a,
      id: "old",
      balanceFetchedAt: now - 1000,
      accountValueUsd: 200,
    };
    const result = portfolioHoldings(
      [prior, a, { ...a, id: "test", network: "testnet", accountValueUsd: -1 }],
      [],
      {},
      now,
    );
    expect(result.live).toBe(100);
    expect(result.test).toBe(-1);
    expect(result.accounts).toEqual([a]);
    expect(result.liveAvailable).toBe(55);
    expect(result.livePositions).toBe(2);
    expect(
      portfolioHoldings([prior, a], [], {}, now + 120001).liveAvailable,
    ).toBeUndefined();
  });
  it("distinguishes stale, failed, missing and exact zero with signed tiny receipts", async () => {
    const { venueBalance } = await import("./wallet-helpers");
    expect(
      venueBalance({ ...a, accountValueUsd: -0.00000001 }, now + 120000),
    ).toMatchObject({
      source: "hyperliquid",
      ageMs: 120000,
      status: "current",
      label: "-$0.00000001",
    });
    expect(
      venueBalance(
        { ...a, venue: "lighter", accountValueUsd: 0, withdrawableUsd: 0 },
        now,
      ),
    ).toMatchObject({ label: "$0.00", availableLabel: "$0.00" });
    expect(venueBalance({ ...a, accountValueUsd: undefined }, now).label).toBe(
      "—",
    );
    expect(
      venueBalance({ ...a, lastConnectionOk: false, lastTestedAt: now }, now)
        .status,
    ).toBe("failed");
    for (const at of [undefined, NaN, now + 1, now - 120001]) {
      expect(venueBalance({ ...a, balanceFetchedAt: at }, now)).toMatchObject({
        label: "—",
        availableLabel: "—",
      });
    }
  });
  it("keeps shared USDC separate from equity and never substitutes a missing shared receipt", async () => {
    const { venueBalance, portfolioHoldings } =
      await import("./wallet-helpers");
    const shared = {
      ...a,
      accountMode: "unifiedAccount",
      spotBalances: [{ coin: "USDC", total: "9.123456", hold: "2" }],
    };
    expect(venueBalance(shared, now).label).toBe("9.123456 USDC");
    expect(venueBalance({ ...shared, spotBalances: [] }, now).label).toBe("—");
    expect(portfolioHoldings([shared], [], {}, now).live).toBe(100);
  });
});

it("A8 schedules expiry from the original observation and preserves reported margin", async () => {
  const { venueBalance, nextBalanceExpiry } = await import("./wallet-helpers");
  const now = 1798500551000;
  const a = {
    venue: "lighter",
    balanceFetchedAt: now / 1000,
    accountValueUsd: 100,
    withdrawableUsd: 50,
    marginUsedUsd: 3.01234567,
  };
  const b = { ...a, balanceFetchedAt: now - 1000 };
  expect(venueBalance(a, now).marginLabel).toBe("$3.01234567");
  expect(
    venueBalance({ ...a, marginUsedUsd: undefined }, now).marginLabel,
  ).toBe("—");
  const first = nextBalanceExpiry([a, b], now);
  expect(first).toBe(now + 119001);
  expect(venueBalance(b, first).marginLabel).toBe("—");
  expect(nextBalanceExpiry([a, b], first)).toBe(now + 120001);
  expect(nextBalanceExpiry([a, b], now + 120001)).toBe(Infinity);
});

it("renders the selected receipt consistently with the wallet list and invalidates a quiet feed", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  const { useVenueBalance, portfolioHoldings } =
    await import("./wallet-helpers");
  const now = Date.now();
  const account = {
    id: "test",
    name: "Test",
    network: "testnet",
    venue: "lighter",
    accountType: "lighter_api",
    lighterAccountIndex: 530,
    hasCredentials: true,
    accountValueUsd: 9999.999999,
    withdrawableUsd: 0,
    balanceFetchedAt: now,
  } as import("../../wallets").VenueAccountPublic;
  function Read() {
    const v = useVenueBalance(account);
    return createElement("span", null, v?.label, " / ", v?.availableLabel);
  }
  const render = () => renderToStaticMarkup(createElement(Read));
  const summary = portfolioHoldings([account], [], {}, now);
  expect(render()).toBe("<span>$9,999.999999 / $0.00</span>");
  expect(summary.readings.get(account)?.label).toBe("$9,999.999999");
  account.balanceFetchedAt = now - 120001;
  expect(render()).toBe("<span>— / —</span>");
});

it("withholds conflicting same-time venue totals until a newer verified zero arrives", async () => {
  const { portfolioHoldings, venueBalance } = await import("./wallet-helpers");
  const now = 1798500551000;
  const zero = {
    id: "zero",
    venue: "lighter",
    lighterAccountIndex: 530,
    network: "mainnet",
    hasCredentials: true,
    balanceFetchedAt: now / 1000,
    accountValueUsd: 0,
    withdrawableUsd: 0,
  };
  const positive = {
    ...zero,
    id: "positive",
    balanceFetchedAt: now,
    accountValueUsd: 0.00000001,
    withdrawableUsd: 0.00000001,
  };
  const newer = { ...zero, id: "new", balanceFetchedAt: now + 1 };
  const partial = portfolioHoldings(
    [zero, { ...positive, accountValueUsd: 0 }],
    [],
    {},
    now,
  );
  expect(partial.live).toBe(0);
  expect(partial.liveAvailable).toBeUndefined();
  for (const rows of [
    [positive, zero],
    [zero, positive],
  ]) {
    const conflict = portfolioHoldings(rows, [], {}, now);
    expect(conflict.live).toBeUndefined();
    expect(conflict.liveAvailable).toBeUndefined();
    expect(conflict.readings.get(zero)?.label).toBe("$0.00");
    expect(conflict.readings.get(positive)?.label).toBe("$0.00000001");
    for (const refreshed of [
      [...rows, newer],
      [newer, ...rows],
    ]) {
      const atExpiry = portfolioHoldings(refreshed, [], {}, now + 120001);
      expect(atExpiry.live).toBe(0);
      expect(atExpiry.liveAvailable).toBe(0);
      expect(venueBalance(newer, now + 120001).label).toBe("$0.00");
      expect(
        portfolioHoldings(refreshed, [], {}, now + 120002).live,
      ).toBeUndefined();
      expect(venueBalance(newer, now + 120002).label).toBe("—");
    }
  }
});
