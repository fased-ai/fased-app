import { formatSolChip, parseDecimalToLamports } from "./mine-format";
import { executionGroups, MineReadiness } from "./MineExecutionHistory";
import { formatBtcHuman, formatSolHuman, formatSatHuman } from "./mine-format";
import { createElement } from "react";
import { expect, it, vi } from "vitest";
vi.mock("../../components/ShellFooterVersion", () => ({
  ShellFooterVersion: () => null,
}));
import { archiveAmounts } from "./mine-format";
import { walletRoundHistory } from "./mine-round-history";
import type { ArchivedWalletRound, PortfolioResponse } from "../../wen-mining";

const archive = {
  roundSlot: 2504,
  start: 1797297000,
  entries: 5,
  completePrincipal: true,
  stakeLamports: "60000000",
  returnedLamports: "55451789",
  fallbackPaidLamports: "3238704",
  rangeStakeLamports: [
    "10002000",
    "10002000",
    "10002000",
    "19284000",
    "10710000",
  ],
  satAtoms: "9007199254740993",
  btcAtoms: "0",
  satAwarded: 9007199.254740993,
  btcAwarded: 0,
} as ArchivedWalletRound;
it("counts a fallback included in the gross return exactly once", () => {
  const gross = {
    ...archive,
    returnedLamports: "58690493",
    returnedIncludesFallback: true,
  };
  expect(archiveAmounts(gross)).toMatchObject({
    principal: 55451789n,
    total: 58690493n,
  });
  expect(archiveAmounts({ ...gross, returnedLamports: "1" })).toBeNull();
});
it("preserves the original atom amount through page closure", () => {
  const p = {
    walletId: "one",
    cluster: "devnet",
    archivedRounds: [archive],
  } as PortfolioResponse;
  expect(walletRoundHistory(p, 2506)[0].satAwardedAtoms).toBe(
    9007199254740993n,
  );
});

import { renderToReadableStream } from "react-dom/server";
import { UIProvider } from "../../ui-preferences";
import type { ReactElement } from "react";
import type {
  ExecutionReceipt,
  SelfKeeperStatus,
  RoundTelemetry,
  StakingOverviewResponse,
} from "../../wen-mining";
import type { SolanaWallet } from "../../wallets";
import { MineRoundReceipt } from "./MineRecordsPanel";
import { MineJournalPane } from "./MineJournalPane";
import { MineStakePage } from "./MineStakePage";
import { MinePortfolioPage } from "./MinePortfolioPage";
import { MineAccounting } from "./MineAccounting";
import { walletStatement } from "./mine-accounting";

const noop = () => {};
function portfolioFor(walletId: string) {
  const first = walletId === "one";
  const tx = (
    signature: string,
    kind: string,
    other: Partial<ExecutionReceipt> = {},
  ): ExecutionReceipt => ({
    walletId,
    cluster: "devnet",
    signature,
    kind,
    roundSlot: 2504,
    status: "confirmed",
    slot: 123,
    feeLamports: "5000",
    rentDepositedLamports: "0",
    rentRefundedLamports: "0",
    satDeltaAtoms: "0",
    btcDeltaAtoms: "0",
    committedLamports: "0",
    ...other,
  });
  const commit = tx("commit", "commit", {
    committedLamports: "60000000",
    feeLamports: "32500",
    rentDepositedLamports: "1000000",
  });
  const executions = [
    commit,
    commit,
    tx("rent", "close_nonce", { rentRefundedLamports: "1000000" }),
    tx("claim", "claim_sat", { satDeltaAtoms: "342195534" }),
    tx("stake", "stake", { roundSlot: 0, satDeltaAtoms: "-300000000" }),
    tx("unstake", "unstake", { roundSlot: 0, satDeltaAtoms: "1" }),
    tx("btc", "claim_staking", { roundSlot: 0, btcDeltaAtoms: "123" }),
    tx("other", "claim_sat", {
      walletId: "different",
      feeLamports: "100000000",
    }),
  ];
  if (first)
    executions.push(
      tx("fail", "commit", { status: "failed", feeLamports: "32500" }),
    );
  return {
    walletId,
    walletPublicKey: "test" + walletId + "address" + walletId,
    cluster: "devnet",
    executions,
    archivedRounds: [
      {
        ...archive,
        satAwarded: 0.342195534,
        satAtoms: "342195534",
        winningRange: 2,
        moveBps: 2,
        rangeInnerBps: 5,
        rangeOuterBps: 20,
        exactHits: 1,
        stakeSol: 0.06,
        returnedSol: 0.055451789,
        fallbackPaidLamports: first ? "3238704" : "3238705",
      },
    ],
    history: [],
    claimItems: [],
    sessions: [],
    settledItems: [],
    solBalanceLamports: "1300000000",
    satBalanceAtoms: "42195535",
    btcBalanceAtoms: "123",
  } as unknown as PortfolioResponse;
}
async function render(el: ReactElement) {
  const stream = await renderToReadableStream(
    createElement(UIProvider, { children: el }),
  );
  await stream.allReady;
  return new Response(stream).text();
}
it.each(["one", "two", "btc"])(
  "renders the same exact statement for %s on all four screens",
  async (walletId) => {
    const p = portfolioFor(walletId);
    if (walletId === "btc") {
      Object.assign(p.archivedRounds![0], {
        btcAtoms: "1234",
        btcAwarded: 0.00001234,
      });
      p.executions!.push({
        ...p.executions![3],
        signature: "btc-payment",
        kind: "claim_btc",
        feeLamports: "0",
        satDeltaAtoms: "0",
        btcDeltaAtoms: "1234",
      });
    }
    const [round] = walletRoundHistory(p, 2506);
    const telemetry = { roundSlot: 2506 } as RoundTelemetry;
    const staking = {
      walletId,
      cluster: "devnet",
      userActiveSatAtoms: "299999999",
      userPendingSatAtoms: "1",
      claimableBtcAtoms: "1",
      walletSatAtoms: "42195535",
      walletBtcAtoms: "123",
    } as StakingOverviewResponse;
    const views = [
      createElement(MineRoundReceipt, {
        key: "mine",
        round,
        walletId,
        portfolio: p,
      }),
      createElement(MineJournalPane, {
        key: "journal",
        selectedWalletId: walletId,
        portfolio: p,
        stats: null,
        protocolRounds: [],
        sessions: [],
        round: telemetry,
      }),
      createElement(MinePortfolioPage, {
        key: "portfolio",
        wallet: {
          id: walletId,
          publicKey: p.walletPublicKey,
          policy: { approvalMode: "manual_review" },
        } as SolanaWallet,
        portfolio: p,
        round: telemetry,
        busy: false,
        onClaimAll: noop,
        onOpenPolicy: noop,
      }),
      createElement(MineStakePage, {
        key: "stake",
        selectedWalletId: walletId,
        portfolio: p,
        staking,
        activeAsset: "wensat",
        busy: false,
        mainnetLocked: false,
        onStake: noop,
        onUnstake: noop,
        onActivate: noop,
        onClaimBtc: noop,
      }),
    ];
    for (const view of views) {
      const html = await render(view);
      const statement =
        html.match(/<details class="mine-accounting[\s\S]*?<\/details>/)?.[0] ??
        "";
      for (const value of [
        "0.055451789 SOL",
        "0.342195534 WENSAT",
        "0.001 SOL",
        walletId === "btc" ? "0.00001234 BTC" : "0 BTC",
        ...(walletId === "one"
          ? ["0.003238704 SOL", "0.000075 SOL", "−0.001384507 SOL"]
          : ["0.003238705 SOL", "0.0000425 SOL", "−0.001352006 SOL"]),
      ])
        expect(statement, view.key ?? "view").toContain(value);
      if (view.key === "stake")
        expect(statement).toContain("0.299999999 WENSAT");
    }
  },
);
it("separates credited, staked, withdrawn and claimable assets", () => {
  const [round, stake] = walletStatement(portfolioFor("one"));
  expect(round).toMatchObject({
    satCredited: 342195534n,
    btcCredited: 0n,
    failed: 1,
    fees: 75000n,
    committed: 60000000n,
    deposited: 1000000n,
    refunded: 1000000n,
  });
  expect(stake).toMatchObject({
    staked: 300000000n,
    withdrawn: 1n,
    stakingBtc: 123n,
    fees: 15000n,
  });
});
it("withholds net on missing fees, ambiguous credit, late fallback and wallet changes", async () => {
  const p = portfolioFor("one");
  const [a] = p.archivedRounds!;
  expect(
    walletStatement({
      ...p,
      archivedRounds: [{ ...a, fallbackPaidLamports: undefined }],
    })[0].net,
  ).toBeNull();
  expect(
    walletStatement({
      ...p,
      archivedRounds: [a, { ...a, fallbackPaidLamports: "43" }],
    })[0].net,
  ).toBeNull();
  p.executions![2].slot = undefined;
  expect(walletStatement(p)[0].net).toBeNull();
  expect(
    await render(
      createElement(MineAccounting, { walletId: "two", portfolio: p }),
    ),
  ).toBe("");
});

it("distinguishes no position from an unavailable wallet read", async () => {
  const p = portfolioFor("one");
  const staking = {
    walletId: "one",
    cluster: "devnet",
    userActiveSatAtoms: "0",
    userPendingSatAtoms: "0",
    claimableBtcAtoms: "0",
  } as StakingOverviewResponse;
  const display = () =>
    render(
      createElement(MineAccounting, { portfolio: p, walletId: "one", staking }),
    );
  const empty = await display();
  expect(empty).toContain("Active stake</dt><dd>0 WENSAT");
  expect(empty).toContain("Staking claimable</dt><dd>0 BTC");
  delete staking.userActiveSatAtoms;
  delete staking.claimableBtcAtoms;
  p.balancesReady = false;
  const unknown = await display();
  expect(unknown).toContain("Active stake</dt><dd>Pending");
  expect(unknown).toContain("Staking claimable</dt><dd>Pending");
  expect(unknown).not.toContain("1.3 SOL");
});

it("keeps journal attribution within a wallet, network, task and round", () => {
  const h = {
    id: "a",
    roundSlot: 2668,
    kind: "commit",
    amountSol: 0.010002,
    status: "confirmed",
    walletId: "one",
    cluster: "devnet",
    miningTaskId: "t",
    strategyId: "trend-up",
  };
  const rows = executionGroups({
    walletId: "one",
    cluster: "devnet",
    history: [
      h,
      { ...h, status: "failed", id: "b" },
      { ...h, status: "broadcasting", id: "c" },
      { ...h, walletId: "two" },
      { ...h, cluster: "mainnet-beta" },
      { ...h, kind: "claim" },
      { ...h, miningTaskId: "other" },
      { ...h, roundSlot: 2669 },
    ],
  } as unknown as PortfolioResponse);
  expect(rows).toHaveLength(3);
  expect(rows.find((r) => r.task === "t" && r.round === 2668)).toMatchObject({
    confirmed: 10002000n,
    failed: 1,
    pending: 1,
    legs: 1,
  });
  expect(formatSolHuman(10002000n)).toBe("0.010002");
  expect(formatBtcHuman(1n)).toBe("0.00000001");
  expect(formatSatHuman(342195534n)).toBe("0.342195534");
});

it("round trips exact minimum deposits through the SOL input", () => {
  for (const n of [60000001n, 1200000001n, 1000000000001n])
    expect(parseDecimalToLamports(formatSolChip(n))).toBe(n);
});

import { comparisonStatement, combineStatements } from "./mine-accounting";
it("matches the exact replay slots, counts each wallet and separates rent, credits and failed fees", () => {
  const p = portfolioFor("one"),
    q = portfolioFor("two");
  const replay = new Map([[2504, 95]]);
  const a = comparisonStatement(p, 2506, replay);
  const b = comparisonStatement(q, 2506, replay);
  expect(combineStatements([a, b])).toMatchObject({
    matched: 2,
    principal: 120000000n,
    returned: 117380987n,
    estimated: 114000000n,
    fees: 117500n,
    deposited: 2000000n,
    refunded: 2000000n,
    net: -2736513n,
    failed: 1,
    unresolved: 0,
    sat: 684391068n,
    btc: 0n,
    allocations: [20004000n, 20004000n, 20004000n, 38568000n, 21420000n],
  });
  expect(comparisonStatement(p, 2504)).toMatchObject({ matched: 0, fees: 0n });
  expect(comparisonStatement(p, 2506, new Map([[2503, 90]]))).toMatchObject({
    matched: 0,
    fees: 0n,
  });
  p.executions!.push({
    ...p.executions![0],
    roundSlot: 2503,
    feeLamports: "32500",
    status: "failed",
    signature: "failed-only",
    committedLamports: "0",
    rentDepositedLamports: "0",
  });
  expect(comparisonStatement(p, 2506)).toMatchObject({
    failed: 2,
    net: -1417007n,
    matched: 1,
  });
  delete q.archivedRounds![0].fallbackPaidLamports;
  expect(comparisonStatement(q, 2506)).toMatchObject({
    unresolved: 1,
    matched: 0,
    net: 0n,
  });
});

it("does not present another network's staking balance as ready for this wallet", async () => {
  const p = portfolioFor("one");
  const html = await render(
    createElement(MineStakePage, {
      selectedWalletId: "one",
      cluster: "devnet",
      portfolio: p,
      staking: {
        walletId: "one",
        cluster: "mainnet-beta",
        userActiveSatAtoms: "987654321000000000",
        userPendingSatAtoms: "0",
        walletSatAtoms: "999999999999",
        claimableBtcAtoms: "99999999",
        phase: 1,
      } as StakingOverviewResponse,
      activeAsset: "wensat",
      busy: false,
      mainnetLocked: false,
      onStake: noop,
      onUnstake: noop,
      onActivate: noop,
      onClaimBtc: noop,
    }),
  );
  expect(html).not.toContain("987,654,321");
  expect(html).toContain("Waiting for this wallet");
});

import { newlyClaimedStake } from "./mine-accounting";
it("only stakes a fresh same-wallet balance increase up to the vested claim", () => {
  const before = {
    ...portfolioFor("one"),
    balancesReady: true,
    satBalanceAtoms: "20000000000",
  };
  const after = { ...before, satBalanceAtoms: "21111111111" };
  for (const other of [
    null,
    before,
    { ...after, walletId: "two" },
    { ...after, cluster: "mainnet-beta" },
    { ...after, walletPublicKey: "wrong" },
    { ...after, balancesReady: false },
    { ...after, satBalanceAtoms: undefined },
  ])
    expect(newlyClaimedStake(before, other, 2000000000n)).toBe(0n);
  expect(newlyClaimedStake(before, after, 2000000000n)).toBe(1111111111n);
  expect(newlyClaimedStake(before, after, 1000000000n)).toBe(1000000000n);
});

it("separates engine traffic from the selected wallet and app quota", async () => {
  const html = await render(
    createElement(MineReadiness, {
      wallet: { id: "two", name: "Second" } as SolanaWallet,
      portfolio: null,
      signer: "ready",
      age: null,
      stale: false,
      feed: "",
      ends: 0,
      historyOK: false,
      refreshing: false,
      tasksOK: true,
      quota: { creditsToday: 200 },
      keeper: {
        traffic: {
          since: 1797369000,
          attempts: 30,
          heliusAttempts: 19,
          unattributed: 4,
          retries: 3,
          credits: 48,
          heliusCredits: 37,
          wsIn: 10,
          wsBytesIn: 1200,
          wsOut: 2,
          wsBytesOut: 40,
        },
      } as SelfKeeperStatus,
    }),
  );
  const text = html.replace(/<[^>]+>/g, "").replace(/\s+/g, " ");
  expect(text).toContain("All mining wallets · 30 RPC attempts");
  expect(text).toContain(
    "Helius 19 · Other providers 7 · Unknown provider 4 · 3 recorded retries",
  );
  expect(text).toContain("Estimated credits 48 · Helius 37 · Other 11");
  expect(text).toContain("Received 10 (1200 bytes) · Sent 2 (40 bytes)");
  expect(text).toContain("WebSocket billing is unknown.");
});

import { MineComposer, type MineComposerProps } from "./MineComposer";
import { resolveRoundPhaseStage } from "./RoundCountdown";
it.each([
  ["next", 91, 2738, 2739],
  ["next", 90, 2739, 2740],
  ["plus2", 75, 2739, 2741],
  ["now", 75, 2738, 2738],
  ["now", 60, 2739, 2739],
] as const)(
  "shows the reviewed %s start with %i seconds left",
  async (startMode, seconds, entrySlot, target) => {
    const props = {
      composerTab: "mine",
      cluster: "devnet",
      presets: [],
      amountStr: "0.06",
      selectedWalletId: "one",
      weightsBps: [1667, 1667, 1667, 3214, 1785],
      roundsCount: 1,
      startMode,
      round: {
        roundSlot: 2738,
        phase: "COMMIT",
        remainingSec: seconds,
        source: "rpc",
      },
      roundPhaseStage: resolveRoundPhaseStage("COMMIT", seconds),
      effectiveEntrySlot: entrySlot,
      funding: {
        balance: 1000000000n,
        overhead: 0n,
        short: 0n,
        minimum: 60000000n,
        blocked: false,
        label: "",
      },
    } as unknown as MineComposerProps;
    const html = await render(createElement(MineComposer, props));
    // Every choice must show the slot that selecting that mode would submit.
    const first = seconds <= 60 ? 2739 : 2738;
    const scheduled = seconds <= 90 ? 2739 : 2738;
    expect(
      [...html.matchAll(/title="Start entering at #(\d+)"/g)].map((m) =>
        Number(m[1]),
      ),
    ).toEqual([first, scheduled + 1, scheduled + 2]);
    expect(
      html.match(/aria-pressed="true"[^>]*>#[0-9]+<\/button>/g),
    ).toHaveLength(1);
    expect(
      html.match(/aria-pressed="true"[^>]*>#[0-9]+<\/button>/)?.[0],
    ).toContain("#" + target + "<");
  },
);

import { MineRecordsPanel } from "./MineRecordsPanel";
it.each([
  ["manual", "Claimable"],
  ["confirming", "Confirming"],
  ["automatic", "Auto-claim"],
] as const)(
  "labels a settled Active row for %s handling",
  async (claimMode, label) => {
    const portfolio = portfolioFor("one");
    portfolio.claimItems = [
      {
        roundSlot: 2739,
        shardId: 0,
        page: 0,
        entryRow: 0,
        entriesMask: 1,
        selection: 0,
        selectionCode: "A",
        solLamports: "0",
        satAtoms: "342195534",
        vestedSatAtoms: "342195534",
        btcAtoms: "0",
        solClaimed: true,
        btcClaimed: true,
        stakedSol: 0.010002,
        winningRange: 0,
        revealed: true,
      },
    ];
    const html = await render(
      createElement(MineRecordsPanel, {
        activeTab: "active",
        historyReady: true,
        selectedWalletId: "one",
        cluster: "devnet",
        claimMode,
        portfolio,
        sessions: [],
        protocolRounds: [],
        streak: [],
        userWeightsBps: [],
        busy: false,
        stats: null,
        staking: null,
        round: { roundSlot: 2741 } as RoundTelemetry,
        onTabChange: vi.fn(),
        onDepositSession: vi.fn(),
        onStopSession: vi.fn(),
        onCloseSession: vi.fn(),
        onClaimAsset: vi.fn(),
        onClaimAll: vi.fn(),
        onLoadCurveFromSlot: vi.fn(),
        onNavigateSub: vi.fn(),
      }),
    );
    expect(html).toContain(">" + label + "<");
    if (claimMode !== "manual") {
      expect(html).not.toContain(">Claimable<");
      expect(html).not.toContain(">Claim all<");
    }
  },
);

it.each(["manual", "automatic", "confirming"] as const)(
  "keeps Stake BTC actions consistent for %s mining",
  async (claimMode) => {
    const html = await render(
      createElement(MineStakePage, {
        claimMode,
        selectedWalletId: "one",
        cluster: "devnet",
        portfolio: portfolioFor("one"),
        staking: {
          walletId: "one",
          cluster: "devnet",
          phase: 1,
          userActiveSatAtoms: "1000000000",
          userPendingSatAtoms: "0",
          walletSatAtoms: "42000000",
          claimableBtcAtoms: "42",
        } as StakingOverviewResponse,
        activeAsset: "wensat",
        busy: false,
        mainnetLocked: false,
        onStake: vi.fn(),
        onUnstake: vi.fn(),
        onActivate: vi.fn(),
        onClaimBtc: vi.fn(),
      }),
    );
    expect(html.includes(">Claim BTC<")).toBe(claimMode === "manual");
    if (claimMode !== "manual")
      expect(html).toContain(
        claimMode === "automatic" ? "Auto-claim on" : "Claim confirming…",
      );
  },
);
