import { formatSolChip, parseDecimalToLamports } from "./mine-format";
import { executionGroups } from "./MineExecutionHistory";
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
